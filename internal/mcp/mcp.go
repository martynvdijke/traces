package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traces/internal/audit"
	"traces/internal/auth"
	"traces/internal/integrations"
	"traces/internal/models"
)

const (
	// mcpServerName and mcpServerVersion are reported by initialize.
	mcpServerName    = "traces"
	mcpServerVersion = "1.0.0"
	// mcpLegacyProtocol is the fallback for unknown or absent protocol versions.
	mcpLegacyProtocol = "2025-11-25"
	mcpMaxRequestBody = 4 << 20
)

// mcpSupportedProtocols lists the MCP revisions this server negotiates.
var mcpSupportedProtocols = []string{
	"2024-11-05",
	"2025-03-26",
	"2025-06-18",
	"2025-11-25",
}

// Service serves the MCP endpoint and its bearer middleware.
type Service struct {
	db           *sql.DB
	integrations *integrations.Service
}

func New(db *sql.DB) *Service { return &Service{db: db} }

// SetIntegrations wires optional best-effort notifications into write tools.
func (s *Service) SetIntegrations(i *integrations.Service) { s.integrations = i }

// scope is the authenticated identity a tool call is executed as.
type scope struct {
	userID  int64
	isAdmin bool
}

// scopeFrom reads the identity placed in the Gin context by AuthMiddleware.
// An unauthenticated request is rejected.
func scopeFrom(c *gin.Context) (scope, bool) {
	cu := auth.GetCurrentUser(c)
	if cu.IsAdmin {
		return scope{userID: cu.ID, isAdmin: true}, true
	}
	if cu.ID <= 0 {
		return scope{}, false
	}
	return scope{userID: cu.ID}, true
}

func (s scope) visibilityUserID() *int64 {
	if s.isAdmin {
		return nil
	}
	id := s.userID
	return &id
}

// clause returns the SQL visibility predicate for a non-admin identity:
// their own events (public or private) plus other users' public events.
func (s scope) clause(alias string) (string, []any) {
	if s.isAdmin {
		return "", nil
	}
	return fmt.Sprintf(" AND (%s.is_public = 1 OR COALESCE(%s.user_id, 0) = ?)", alias, alias), []any{s.userID}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var rpcNullID = json.RawMessage("null")

// Handle implements the MCP Streamable HTTP POST transport using JSON-RPC 2.0.
// GET and other methods return 405 with Allow: POST. Request bodies are capped
// at 4 MiB and batches are rejected.
func (s *Service) Handle(c *gin.Context) {
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST")
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusMethodNotAllowed, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "method not allowed; use POST"},
		})
		return
	}

	sc, ok := scopeFrom(c)
	if !ok {
		abortUnauthorized(c)
		return
	}

	if ct := c.GetHeader("Content-Type"); ct != "" {
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || mediaType != "application/json" {
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusUnsupportedMediaType, rpcResponse{
				JSONRPC: "2.0",
				ID:      rpcNullID,
				Error:   &rpcError{Code: -32600, Message: "unsupported media type; use application/json"},
			})
			return
		}
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, mcpMaxRequestBody+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > mcpMaxRequestBody {
		c.JSON(http.StatusRequestEntityTooLarge, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "request body too large"},
		})
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		c.JSON(http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "JSON-RPC batch requests are not supported"},
		})
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		id := req.ID
		if len(id) == 0 {
			id = rpcNullID
		}
		c.JSON(http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32600, Message: "invalid JSON-RPC request"},
		})
		return
	}

	// JSON-RPC notifications carry no id and expect no response body.
	if len(req.ID) == 0 {
		c.Status(http.StatusAccepted)
		c.Writer.WriteHeaderNow()
		return
	}

	c.Header("MCP-Protocol-Version", negotiateProtocol(req))
	c.Header("Cache-Control", "no-store")

	result, rpcErr := s.dispatch(c, c.Request.Context(), sc, req)
	if req.Method != "tools/call" {
		// Read-only / protocol traffic is not a mutation; keep it out of the
		// generic request audit fallback.
		audit.MarkAudited(c)
	}
	if rpcErr != nil {
		c.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
		return
	}
	c.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func supportedProtocol(version string) bool {
	for _, v := range mcpSupportedProtocols {
		if version == v {
			return true
		}
	}
	return false
}

func negotiateProtocol(req rpcRequest) string {
	if req.Method == "initialize" && len(req.Params) > 0 {
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) == nil && supportedProtocol(params.ProtocolVersion) {
			return params.ProtocolVersion
		}
	}
	return mcpLegacyProtocol
}

func (s *Service) dispatch(c *gin.Context, ctx context.Context, sc scope, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		version := mcpLegacyProtocol
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &params) == nil && supportedProtocol(params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    mcpServerName,
				"version": mcpServerVersion,
			},
			"instructions": "Access to TRACES timeline events, people, tags, templates, collections and yearly statistics. Reads are scoped to the bearer token's owner: private events are visible only to their owner, while public events are visible to everyone; the operator token has admin scope across users. Write tools enforce the same ownership, visibility and capsule rules as the web API; destructive system, account, secret and configuration operations are not exposed.",
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": toolDefinitions()}, nil

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			return nil, &rpcError{Code: -32602, Message: "tools/call requires a tool name"}
		}
		if !toolExists(params.Name) {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", params.Name)}
		}
		result, err := s.callTool(ctx, sc, params.Name, params.Arguments)
		if isWriteTool(params.Name) {
			s.auditMCPTool(c, params.Name, params.Arguments, result, err)
		} else {
			audit.MarkAudited(c)
		}
		if err != nil {
			return toolErrorResult(err.Error()), nil
		}
		return toolResult(result), nil

	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil

	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return map[string]any{}, nil
		}
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func toolErrorResult(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

func toolResult(v any) map[string]any {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErrorResult("failed to encode tool result")
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": v,
	}
}

func inputSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func limitSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     1,
		"maximum":     maxListLimit,
		"default":     defaultListLimit,
		"description": "Maximum number of items to return (default 50, max 200).",
	}
}

func offsetSchema() map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     0,
		"maximum":     maxListOffset,
		"default":     0,
		"description": "Number of matching items to skip (default 0).",
	}
}

func decodeArgs(raw json.RawMessage, dst any) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("invalid tool arguments: unexpected trailing data")
	}
	return nil
}

// parseDateParam validates an optional YYYY-MM-DD date filter.
func parseDateParam(name, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return "", fmt.Errorf("%s must be YYYY-MM-DD", name)
	}
	return t.Format("2006-01-02"), nil
}

// normalizeYear validates an optional four-digit year between 1900 and 2100.
func normalizeYear(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) != 4 {
		return "", fmt.Errorf("year must be a four-digit year between 1900 and 2100")
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1900 || n > 2100 {
		return "", fmt.Errorf("year must be a four-digit year between 1900 and 2100")
	}
	return raw, nil
}

// writeToolNames lists the MCP tools that mutate data.
var writeToolNames = map[string]bool{
	"create_event": true, "update_event": true, "delete_event": true,
	"restore_events": true, "toggle_favorite": true, "batch_update_events": true,
	"save_person": true, "delete_person": true,
	"save_collection": true, "delete_collection": true,
	"add_event_to_collection": true, "remove_event_from_collection": true,
	"save_template": true, "delete_template": true, "apply_template": true,
	"unseal_capsule": true, "create_share_link": true,
}

func isWriteTool(name string) bool { return writeToolNames[name] }

// auditMCPTool records an explicit audit entry for an MCP write tool call,
// with safe allow-listed metadata extracted from the arguments and outcome.
func (s *Service) auditMCPTool(c *gin.Context, name string, raw json.RawMessage, result any, callErr error) {
	var args map[string]any
	_ = json.Unmarshal(raw, &args)
	entityType := "mcp"
	switch {
	case strings.Contains(name, "event") && name != "create_share_link" && name != "apply_template":
		entityType = "event"
	case strings.Contains(name, "person"):
		entityType = "person"
	case strings.Contains(name, "collection"):
		entityType = "collection"
	case strings.Contains(name, "template"):
		entityType = "template"
	case strings.Contains(name, "capsule"):
		entityType = "event"
	case strings.Contains(name, "share_link"):
		entityType = "share_link"
	}
	meta := audit.Meta("tool", name)
	entityID := ""
	if args != nil {
		for _, key := range []string{"id", "event_id", "collection_id", "template_id"} {
			if v, ok := args[key]; ok {
				if n, ok := v.(float64); ok && n > 0 && entityID == "" {
					entityID = strconv.Itoa(int(n))
					meta[key] = int(n)
				}
			}
		}
		if ids, ok := args["ids"].([]any); ok && len(ids) > 0 {
			safeIDs := make([]int, 0, len(ids))
			for _, id := range ids {
				if n, ok := id.(float64); ok && n > 0 {
					safeIDs = append(safeIDs, int(n))
				}
			}
			if len(safeIDs) > 0 {
				meta["ids"] = safeIDs
				if entityID == "" {
					entityID = strconv.Itoa(safeIDs[0])
				}
			}
		}
		for _, key := range []string{"title", "name", "date", "action", "year", "days"} {
			if v, ok := args[key]; ok {
				switch tv := v.(type) {
				case string:
					meta[key] = tv
				case float64:
					meta[key] = int(tv)
				}
			}
		}
	}

	if entityID == "" && result != nil {
		if id := extractMCPResultID(result); id != "" {
			entityID = id
			meta["result_id"] = id
		}
	}

	actor := "unknown"
	if cu := auth.GetCurrentUser(c); cu.Name != "" {
		actor = cu.Name
	}
	outcome := audit.OutcomeSuccess
	summary := fmt.Sprintf("%s ran MCP tool %s", actor, name)
	if callErr != nil {
		outcome = audit.OutcomeFailure
		meta["reason"] = callErr.Error()
		summary = fmt.Sprintf("%s MCP tool %s failed: %s", actor, name, callErr.Error())
	} else if entityID != "" {
		summary = fmt.Sprintf("%s ran MCP tool %s on %s #%s", actor, name, entityType, entityID)
	}

	audit.Log(c, s.db, audit.Entry{
		Action:     "mcp." + name,
		EntityType: entityType,
		EntityID:   entityID,
		Summary:    summary,
		Metadata:   meta,
		Outcome:    outcome,
		HTTPStatus: http.StatusOK,
	})
}

// extractMCPResultID looks for the affected record id in a tool result map.
func extractMCPResultID(v any) string {
	switch m := v.(type) {
	case map[string]any:
		for _, key := range []string{"id", "event_id", "collection_id", "template_id"} {
			if raw, ok := m[key]; ok {
				if n, ok := raw.(int); ok && n > 0 {
					return strconv.Itoa(n)
				}
				if n, ok := raw.(int64); ok && n > 0 {
					return strconv.FormatInt(n, 10)
				}
				if n, ok := raw.(float64); ok && n > 0 {
					return strconv.Itoa(int(n))
				}
			}
		}
		for _, key := range []string{"event", "person", "collection", "template"} {
			if nested, ok := m[key]; ok {
				if id := extractMCPResultID(nested); id != "" {
					return id
				}
			}
		}
	case models.TimelineEvent:
		if m.ID > 0 {
			return strconv.Itoa(m.ID)
		}
	case *models.TimelineEvent:
		if m != nil && m.ID > 0 {
			return strconv.Itoa(m.ID)
		}
	}
	return ""
}
