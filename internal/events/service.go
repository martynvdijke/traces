package events

import (
	"database/sql"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"

	"traces/internal/audit"
	"traces/internal/auth"
	"traces/internal/httpx"
	"traces/internal/integrations"
	"traces/internal/logging"
	"traces/internal/media"
)

type Deps struct {
	DB           *sql.DB
	Log          *logging.LogService
	Renderer     *httpx.Renderer
	Integrations *integrations.Service
	Media        *media.Media
	PublicMode   func() bool
	Tracer       func() trace.Tracer
}

type Service struct{ Deps }

func New(d Deps) *Service { return &Service{Deps: d} }

// tracer returns the configured tracer or nil.
func (s *Service) tracer() trace.Tracer {
	if s.Deps.Tracer != nil {
		return s.Deps.Tracer()
	}
	return nil
}

func (s *Service) isPublicMode() bool {
	if s.Deps.PublicMode != nil {
		return s.Deps.PublicMode()
	}
	return false
}

// audit records an explicit audit entry for a mutating event operation. The
// request actor, IP, user agent and status are filled by the audit helper.
func (s *Service) audit(c *gin.Context, e audit.Entry) {
	audit.Log(c, s.DB, e)
}

// actorName returns the current actor's display name for summaries.
func actorName(c *gin.Context) string {
	if cu := auth.GetCurrentUser(c); cu.Name != "" {
		return cu.Name
	}
	return "unknown"
}
