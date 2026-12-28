package integrations

import (
	"database/sql"
	"sync"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"

	"traces/internal/audit"
	"traces/internal/logging"
	"traces/internal/push"
)

// Service owns all provider integrations and their mutable configuration.
type Service struct {
	db  *sql.DB
	log *logging.LogService

	gotifyURL     string
	gotifyToken   string
	gotifyEnabled bool

	immichURL     string
	immichAPIKey  string
	immichEnabled bool

	umamiURL     string
	umamiSiteID  string
	umamiEnabled bool

	bggUsername string
	bggEnabled  bool
	bggLastSync string

	otelEndpoint       string
	otelTracesEnabled  bool
	otelMetricsEnabled bool
	otelLogsEnabled    bool

	// FCM sender, rebuilt only when the stored credentials change.
	pushMu        sync.Mutex
	pushSender    *push.FCM
	pushSenderKey string

	tracer     trace.Tracer
	publicMode func() bool

	onOtelConfigChange func(traces, metrics, logs bool)
}

// New creates a Service. onOtelConfigChange is called when OTEL settings are saved
// so the composition root can update its globals that feed logging/telemetry.
func New(db *sql.DB, log *logging.LogService, onOtelConfigChange func(traces, metrics, logs bool)) *Service {
	return &Service{db: db, log: log, onOtelConfigChange: onOtelConfigChange}
}

// SetGotify seeds gotify state (from env / DB at startup).
func (s *Service) SetGotify(url, token string, enabled bool) {
	s.gotifyURL = url
	s.gotifyToken = token
	s.gotifyEnabled = enabled
}

// SetImmich seeds immich state.
func (s *Service) SetImmich(url, apiKey string, enabled bool) {
	s.immichURL = url
	s.immichAPIKey = apiKey
	s.immichEnabled = enabled
}

// SetUmami seeds umami state.
func (s *Service) SetUmami(url, siteID string, enabled bool) {
	s.umamiURL = url
	s.umamiSiteID = siteID
	s.umamiEnabled = enabled
}

// SetBGG seeds BGG state.
func (s *Service) SetBGG(username, lastSync string, enabled bool) {
	s.bggUsername = username
	s.bggEnabled = enabled
	s.bggLastSync = lastSync
}

// SetOtel seeds OTEL state.
func (s *Service) SetOtel(endpoint string, traces, metrics, logs bool) {
	s.otelEndpoint = endpoint
	s.otelTracesEnabled = traces
	s.otelMetricsEnabled = metrics
	s.otelLogsEnabled = logs
}

// SetTracer sets the OTEL tracer used for spans inside integrations.
func (s *Service) SetTracer(t trace.Tracer) { s.tracer = t }

// SetPublicMode sets a callback that reports whether public mode is enabled.
func (s *Service) SetPublicMode(fn func() bool) { s.publicMode = fn }

// UmamiSettings returns umami config for getPublicConfig callers in main.
func (s *Service) UmamiSettings() (url, siteID string, enabled bool) {
	return s.umamiURL, s.umamiSiteID, s.umamiEnabled
}

// currentTracer returns s.tracer (may be nil).
func (s *Service) currentTracer() trace.Tracer { return s.tracer }

// audit records an explicit audit entry for an integration action. The shared
// audit helper fills actor, auth method, IP, user agent and response status.
func (s *Service) audit(c *gin.Context, e audit.Entry) {
	audit.Log(c, s.db, e)
}

// auditActorName returns the current actor name for audit summaries without
// importing the auth package (which depends on integrations).
func auditActorName(c *gin.Context) string {
	if v, ok := c.Get("current_user_name"); ok {
		if name, ok := v.(string); ok && name != "" {
			return name
		}
	}
	return "unknown"
}

// auditConfigSave records an admin settings save with allow-listed metadata.
func (s *Service) auditConfigSave(c *gin.Context, provider string, enabled bool, meta map[string]any) {
	if meta == nil {
		meta = audit.Meta()
	}
	meta["enabled"] = enabled
	state := "disabled"
	if enabled {
		state = "enabled"
	}
	s.audit(c, audit.Entry{
		Action: "settings." + provider + ".save", EntityType: "settings", EntityID: provider,
		Summary:  auditActorName(c) + " saved " + provider + " settings (" + state + ")",
		Metadata: meta, Outcome: audit.OutcomeSuccess,
	})
}

// auditIntegrationTest records a manual connection/test action.
func (s *Service) auditTest(c *gin.Context, provider, outcome, summary string, meta map[string]any) {
	if meta == nil {
		meta = audit.Meta()
	}
	s.audit(c, audit.Entry{
		Action: "integration." + provider + ".test", EntityType: "settings", EntityID: provider,
		Summary:  auditActorName(c) + " " + summary,
		Metadata: meta, Outcome: outcome,
	})
}
