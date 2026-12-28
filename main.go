// TRACES API
//
// A timeline API for managing events with multimedia (images, videos, audio) throughout the year.
//
//	Schemes: http
//	Host: localhost:6270
//	BasePath: /api
//	Version: 1.8.12
//	Contact: API Support
//
//	Consumes:
//	- application/json
//	- multipart/form-data
//
//	Produces:
//	- application/json
//
//	SecurityDefinitions:
//	SessionCookie:
//	  type: apiKey
//	  in: cookie
//	  name: session
//
// swagger:meta
package main

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel/trace"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"traces/internal/audit"
	"traces/internal/auth"
	"traces/internal/database"
	"traces/internal/demo"
	"traces/internal/events"
	"traces/internal/httpx"
	"traces/internal/integrations"
	"traces/internal/logging"
	"traces/internal/mcp"
	"traces/internal/media"
	"traces/internal/models"
	"traces/internal/telemetry"
	"traces/internal/web"
)

func init() {
	image.RegisterFormat("png", "png", png.Decode, png.DecodeConfig)
	image.RegisterFormat("jpeg", "\xff\xd8", jpeg.Decode, jpeg.DecodeConfig)
}

var (
	publicMode bool = false
)

var (
	db                 *sql.DB
	basePath           = "/app"
	dbPath             = "/db/traces.db"
	mediaPath          = "/app/media"
	backupPath         = "/db/backups"
	otelEndpoint       = ""
	otelTracesEnabled  bool
	otelMetricsEnabled bool
	otelLogsEnabled    bool
	otelServiceName    = "traces"
	logService         *logging.LogService
	tel                *telemetry.Telemetry
	mediaSvc           *media.Media
	htmxRenderer       *httpx.Renderer
	integrationsSvc    *integrations.Service
	eventsSvc          *events.Service
	authSvc            *auth.Service
	authSessions       *auth.SessionStore
	webSvc             *web.Service
)

func currentTracer() trace.Tracer {
	if tel != nil {
		return tel.Tracer()
	}
	return nil
}

func main() {
	if os.Getenv("DOCKER") != "true" {
		basePath = "."
		dbPath = "./traces.db"
		mediaPath = filepath.Join(basePath, "media")
		backupPath = filepath.Join(basePath, "backups")
	}

	// Capture provider env so composition root can seed integrations.Service after DB init.
	envGotifyURL := os.Getenv("GOTIFY_URL")
	envGotifyToken := os.Getenv("GOTIFY_TOKEN")
	envGotifyEnabled := os.Getenv("GOTIFY_ENABLED") == "true"
	envUmamiURL := os.Getenv("UMAMI_URL")
	envUmamiSiteID := os.Getenv("UMAMI_SITE_ID")
	envImmichURL := os.Getenv("IMMICH_URL")
	envImmichAPIKey := os.Getenv("IMMICH_API_KEY")
	envImmichEnabled := os.Getenv("IMMICH_ENABLED") == "true"
	envBGGUsername := os.Getenv("BGG_USERNAME")
	envBGGEnabled := os.Getenv("BGG_ENABLED") == "true"

	if err := os.MkdirAll(mediaPath, 0755); err != nil {
		log.Printf("Warning: could not create media directory: %v", err)
	}
	if err := os.MkdirAll(backupPath, 0755); err != nil {
		log.Printf("Warning: could not create backup directory: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		log.Printf("Warning: could not create database directory: %v", err)
	}

	mediaSvc = media.New(media.LoadConfig(mediaPath))

	var err error
	db, err = database.Init(database.Config{DBPath: dbPath, MediaPath: mediaPath})
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := database.Migrate(db); err != nil {
		log.Fatalf("database migration failed: %v", err)
	}
	publicMode = os.Getenv("PUBLIC_MODE") == "true"
	database.SeedEvents(db, basePath)
	var err2 error
	htmxRenderer, err2 = httpx.NewRenderer()
	if err2 != nil {
		log.Fatalf("[HTML] Failed to parse templates: %v", err2)
	}

	// Initialize the logging service
	logService = logging.New(db, func() bool { return otelLogsEnabled })
	if err := logService.Init(); err != nil {
		log.Printf("[LogService] Failed to initialize: %v", err)
	}

	// Seed/reconcile the optional demo reviewer account. A failure here is
	// never fatal: production instances must still start without a demo user.
	demoCfg := demo.LoadConfigFromEnv()
	if err := demo.Ensure(db, demoCfg, log.Printf); err != nil {
		log.Printf("[Demo] Warning: could not ensure demo account: %v", err)
	}

	integrationsSvc = integrations.New(db, logService, func(t, m, l bool) { otelTracesEnabled, otelMetricsEnabled, otelLogsEnabled = t, m, l })
	integrationsSvc.SetGotify(envGotifyURL, envGotifyToken, envGotifyEnabled)
	integrationsSvc.SetUmami(envUmamiURL, envUmamiSiteID, false)
	integrationsSvc.SetImmich(envImmichURL, envImmichAPIKey, envImmichEnabled)
	integrationsSvc.SetBGG(envBGGUsername, "", envBGGEnabled)
	integrationsSvc.SetPublicMode(func() bool { return publicMode })
	eventsSvc = events.New(events.Deps{DB: db, Log: logService, Renderer: htmxRenderer, Integrations: integrationsSvc, Media: mediaSvc, PublicMode: func() bool { return publicMode }, Tracer: currentTracer})

	if envImmichURL == "" {
		var cfg models.ImmichConfig
		var enabledInt int
		if err := db.QueryRow("SELECT url, api_key, enabled FROM immich_settings WHERE id = 1").Scan(&cfg.URL, &cfg.APIKey, &enabledInt); err == nil {
			integrationsSvc.SetImmich(cfg.URL, cfg.APIKey, enabledInt == 1)
		}
	}

	{
		var cfg models.BGGConfig
		var enabledInt int
		if err := db.QueryRow("SELECT username, enabled, last_sync FROM bgg_settings WHERE id = 1").Scan(&cfg.Username, &enabledInt, &cfg.LastSync); err == nil {
			integrationsSvc.SetBGG(cfg.Username, cfg.LastSync, enabledInt == 1)
		}
	}

	if envUmamiURL == "" {
		var cfg models.UmamiConfig
		var enabledInt int
		if err := db.QueryRow("SELECT url, site_id, enabled FROM umami_settings WHERE id = 1").Scan(&cfg.URL, &cfg.SiteID, &enabledInt); err == nil {
			integrationsSvc.SetUmami(cfg.URL, cfg.SiteID, enabledInt == 1)
		}
	}

	// Load OTel settings from DB, then let standard OTel env vars take
	// precedence (OTEL_EXPORTER_OTLP_ENDPOINT / *_EXPORTER=none).
	var tEnabled, mEnabled, lEnabled int
	if err := db.QueryRow("SELECT endpoint, traces_enabled, metrics_enabled, logs_enabled FROM otel_settings WHERE id = 1").Scan(&otelEndpoint, &tEnabled, &mEnabled, &lEnabled); err == nil {
		otelTracesEnabled = tEnabled == 1
		otelMetricsEnabled = mEnabled == 1
		otelLogsEnabled = lEnabled == 1
	}
	if envEndpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); envEndpoint != "" {
		otelEndpoint = envEndpoint
		otelTracesEnabled = os.Getenv("OTEL_TRACES_EXPORTER") != "none"
		otelMetricsEnabled = os.Getenv("OTEL_METRICS_EXPORTER") != "none"
		otelLogsEnabled = os.Getenv("OTEL_LOGS_EXPORTER") != "none"
	}

	if os.Getenv("BACKUP_RETENTION_DAYS") != "" {
		if days, err := strconv.Atoi(os.Getenv("BACKUP_RETENTION_DAYS")); err == nil && days > 0 {
			db.Exec("UPDATE backup_settings SET retention_days=? WHERE id=1", days)
		}
	}

	authSessions = auth.NewSessionStore()
	authSessions.SetDB(db)
	authSvc = auth.New(auth.Deps{DB: db, Log: logService, Renderer: htmxRenderer, Sessions: authSessions, Integrations: integrationsSvc, PublicMode: func() bool { return publicMode }, MediaPath: func() string { return mediaPath }})
	authSvc.InitOIDCFromEnv()

	webSvc = web.New(web.Deps{
		DB:         db,
		Log:        logService,
		Sessions:   authSessions,
		BasePath:   basePath,
		DBPath:     dbPath,
		BackupPath: backupPath,
		Umami:      integrationsSvc.UmamiSettings,
		OIDCReady:  authSvc.OIDCReady,
		Legal:      web.LoadLegalConfigFromEnv(),
		Demo: web.DemoInfo{
			Enabled:  demoCfg.Enabled,
			Username: demoCfg.Username,
			Password: demoCfg.Password,
		},
	})

	r := gin.Default()
	r.MaxMultipartMemory = 32 << 20
	// Only trust forwarding headers from configured proxies (default: loopback
	// and private ranges, where the bundled nginx reverse proxy lives). Set
	// TRUSTED_PROXIES=none to disable XFF handling entirely.
	if err := r.SetTrustedProxies(parseTrustedProxies(os.Getenv("TRUSTED_PROXIES"))); err != nil {
		log.Printf("Warning: invalid TRUSTED_PROXIES, falling back to loopback only: %v", err)
		_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	}
	// Audit context + safe fallback for any mutating request not explicitly
	// audited by its handler.
	r.Use(audit.RequestMiddleware(db))

	var tpErr error
	tel, tpErr = telemetry.New(telemetry.Config{Endpoint: otelEndpoint, ServiceName: otelServiceName, TracesEnabled: otelTracesEnabled, MetricsEnabled: otelMetricsEnabled, LogsEnabled: otelLogsEnabled})
	if tpErr != nil {
		log.Printf("Failed to initialize telemetry: %v", tpErr)
	} else {
		r.Use(otelgin.Middleware(tel.ServiceName()))
		r.Use(tel.MetricsMiddleware())
	}
	integrationsSvc.SetTracer(currentTracer())
	integrationsSvc.SetOtel(otelEndpoint, otelTracesEnabled, otelMetricsEnabled, otelLogsEnabled)
	shutdownTelemetry := func() {
		if tel != nil {
			tel.Shutdown()
		}
	}

	r.Use(func(c *gin.Context) {
		c.Header("X-Frame-Options", "DENY")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "same-origin")
		c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=(self)")
		if c.Request.TLS != nil {
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if (c.Request.Method == "POST" || c.Request.Method == "PUT") && c.Request.URL.Path != "/api/mcp" {
			if !strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
			}
		}
		c.Next()
	})

	api := r.Group("/api")
	{
		api.GET("/version", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"version": models.CurrentVersion})
		})
		api.GET("/check-setup", webSvc.CheckSetup)
		api.POST("/login", authSvc.HandleLogin)
		api.POST("/logout", authSvc.HandleLogout)
		api.POST("/request-password-reset", authSvc.HandleRequestPasswordReset)
		api.POST("/reset-password", authSvc.HandleResetPassword)
		api.GET("/reset-password/validate", authSvc.HandleValidateResetToken)
		api.GET("/auth/oidc/login", authSvc.HandleOIDCLogin)
		api.GET("/auth/oidc/callback", authSvc.HandleOIDCCallback)
		api.GET("/auth/oidc/logout", authSvc.HandleOIDCLogout)
		api.POST("/auth/mobile/exchange", authSvc.HandleMobileAuthExchange)
		api.GET("/public", eventsSvc.GetPublicEvents)
		api.GET("/share", eventsSvc.GetShareLink)
		api.GET("/config", webSvc.PublicConfig)
		// Public read-only OTLP settings for the mobile clients. The admin
		// variant (/api/otel/config) stays authenticated and admin-only.
		api.GET("/otel-settings", integrationsSvc.GetOtelSettings)
		api.GET("/manifest.json", webSvc.Manifest)
		api.GET("/health", webSvc.Health)
		api.GET("/trmnl/summary", integrationsSvc.GetTRMNLSummary)
		r.GET("/metrics", gin.WrapH(promhttp.Handler()))
		api.GET("/sw.js", webSvc.ServiceWorker)

		auth := api.Group("")
		auth.Use(authSvc.AuthMiddlewareGin(), authSvc.CSRFMiddleware())
		{
			auth.GET("/events", eventsSvc.GetEvents)
			auth.GET("/capsules", eventsSvc.GetCapsules)
			auth.POST("/capsules/unseal", eventsSvc.UnsealCapsule)
			auth.GET("/events/full", eventsSvc.GetEventsFull)
			auth.GET("/events/search", eventsSvc.SearchEvents)
			auth.GET("/events/search/global", eventsSvc.GlobalSearchEvents)
			auth.GET("/events/export", authSvc.RequireAdmin(), eventsSvc.ExportEvents)
			auth.GET("/events/ics", eventsSvc.GetEventsICS)
			auth.GET("/contributions", eventsSvc.GetContributions)
			auth.GET("/stats", eventsSvc.GetEventStats)
			auth.GET("/stats/distribution", eventsSvc.GetStatsDistribution)
			auth.GET("/tags", eventsSvc.GetTags)
			auth.POST("/tags/rename", authSvc.RequireAdmin(), eventsSvc.RenameTag)
			auth.POST("/tags/delete", authSvc.RequireAdmin(), eventsSvc.DeleteTag)
			auth.POST("/tags/merge", authSvc.RequireAdmin(), eventsSvc.MergeTags)
			auth.GET("/map", eventsSvc.GetMapData)
			auth.GET("/persons", eventsSvc.GetPersons)
			auth.GET("/autocomplete", eventsSvc.GetAutocomplete)
			auth.GET("/calendar", eventsSvc.GetCalendar)
			// The shared admin UI uses this directory for attributions and
			// person filters for every signed-in family member. Mutations and
			// per-user event listings remain admin-only below.
			auth.GET("/users", authSvc.GetUsers)
			auth.POST("/events", eventsSvc.SaveEvent)
			auth.DELETE("/events", eventsSvc.DeleteEvent)
			auth.POST("/upload", eventsSvc.HandleUpload)
			auth.POST("/events/clone", eventsSvc.CloneEvent)
			auth.POST("/events/import", eventsSvc.ImportEvents)
			auth.POST("/share/create", eventsSvc.CreateShareLink)
			auth.POST("/persons", eventsSvc.SavePerson)
			auth.DELETE("/persons", eventsSvc.DeletePerson)
			auth.GET("/persons/:id/events", eventsSvc.GetPersonEvents)
			auth.GET("/gotify/config", authSvc.RequireAdmin(), integrationsSvc.GetGotifyConfig)
			auth.POST("/gotify/config", authSvc.RequireAdmin(), integrationsSvc.SaveGotifyConfig)
			auth.POST("/gotify/test", authSvc.RequireAdmin(), integrationsSvc.TestGotify)
			// FCM push: the app reads FirebaseOptions after login, registers
			// its own device token, and administrators configure delivery.
			auth.GET("/push/config", integrationsSvc.GetPushClientConfig)
			auth.POST("/push/devices", integrationsSvc.RegisterPushDevice)
			auth.DELETE("/push/devices", integrationsSvc.UnregisterPushDevice)
			auth.GET("/push/settings", authSvc.RequireAdmin(), integrationsSvc.GetPushConfig)
			auth.POST("/push/settings", authSvc.RequireAdmin(), integrationsSvc.SavePushConfig)
			auth.POST("/push/test", authSvc.RequireAdmin(), integrationsSvc.TestPush)
			auth.GET("/memories", integrationsSvc.GetMemories)
			auth.GET("/memories/config", authSvc.RequireAdmin(), integrationsSvc.GetMemoriesConfig)
			auth.POST("/memories/config", authSvc.RequireAdmin(), integrationsSvc.SaveMemoriesConfig)
			auth.POST("/memories/send", authSvc.RequireAdmin(), integrationsSvc.SendMemoriesEmailHandler)
			auth.GET("/email/config", authSvc.RequireAdmin(), integrationsSvc.GetEmailConfig)
			auth.POST("/email/config", authSvc.RequireAdmin(), integrationsSvc.SaveEmailConfig)
			auth.POST("/email/test", authSvc.RequireAdmin(), integrationsSvc.TestEmail)
			auth.POST("/weather/fetch", eventsSvc.FetchWeather)
			auth.POST("/auto-tag", integrationsSvc.AutoTagEvent)
			auth.POST("/users", authSvc.RequireAdmin(), authSvc.SaveUser)
			auth.DELETE("/users", authSvc.RequireAdmin(), authSvc.DeleteUser)
			auth.GET("/users/:id/events", authSvc.RequireAdmin(), authSvc.GetUserEvents)
			auth.GET("/me/export", authSvc.ExportOwnAccount)
			auth.GET("/me/privacy", authSvc.GetPrivacySettings)
			auth.PATCH("/me/privacy", authSvc.CSRFMiddleware(), authSvc.UpdatePrivacySettings)
			auth.DELETE("/me", authSvc.CSRFMiddleware(), authSvc.DeleteOwnAccount)
			auth.POST("/events/recurring/generate", eventsSvc.GenerateRecurringEvents)
			auth.GET("/ollama/config", authSvc.RequireAdmin(), integrationsSvc.GetOllamaConfig)
			auth.POST("/ollama/config", authSvc.RequireAdmin(), integrationsSvc.SaveOllamaConfig)
			auth.GET("/immich/config", authSvc.RequireAdmin(), integrationsSvc.GetImmichConfig)
			auth.POST("/immich/config", authSvc.RequireAdmin(), integrationsSvc.SaveImmichConfig)
			auth.POST("/immich/test", authSvc.RequireAdmin(), integrationsSvc.TestImmich)
			auth.GET("/immich/memories", authSvc.RequireAdmin(), integrationsSvc.FetchImmichMemories)
			auth.POST("/immich/import", authSvc.RequireAdmin(), integrationsSvc.ImportImmichMemories)
			auth.GET("/bgg/config", authSvc.RequireAdmin(), integrationsSvc.GetBGGConfig)
			auth.POST("/bgg/config", authSvc.RequireAdmin(), integrationsSvc.SaveBGGConfig)
			auth.POST("/bgg/test", authSvc.RequireAdmin(), integrationsSvc.TestBGG)
			auth.POST("/bgg/sync", authSvc.RequireAdmin(), integrationsSvc.SyncBGGHandler)
			auth.POST("/bgg/seed", authSvc.RequireAdmin(), integrationsSvc.SeedBGGForTest)
			auth.GET("/umami/config", authSvc.RequireAdmin(), integrationsSvc.GetUmamiConfig)
			auth.POST("/umami/config", authSvc.RequireAdmin(), integrationsSvc.SaveUmamiConfig)
			auth.GET("/otel/config", authSvc.RequireAdmin(), integrationsSvc.GetOtelConfig)
			auth.POST("/otel/config", authSvc.RequireAdmin(), integrationsSvc.SaveOtelConfig)
			auth.POST("/backup", authSvc.RequireAdmin(), webSvc.HandleBackup)
			auth.GET("/backups", authSvc.RequireAdmin(), webSvc.HandleListBackups)
			auth.GET("/backup/config", authSvc.RequireAdmin(), webSvc.GetBackupConfig)
			auth.POST("/backup/config", authSvc.RequireAdmin(), webSvc.SaveBackupConfig)
			auth.GET("/events/trash", eventsSvc.GetTrashEvents)
			auth.POST("/events/restore", eventsSvc.RestoreEvents)
			auth.POST("/events/empty-trash", authSvc.RequireAdmin(), eventsSvc.EmptyTrash)
			auth.POST("/events/favorite", eventsSvc.ToggleFavorite)
			auth.POST("/events/batch", eventsSvc.BatchEvents)
			auth.GET("/collections", eventsSvc.GetCollections)
			auth.POST("/collections", eventsSvc.SaveCollection)
			auth.DELETE("/collections", eventsSvc.DeleteCollection)
			auth.GET("/collections/:id/events", eventsSvc.GetCollectionEvents)
			auth.POST("/collections/:id/events", eventsSvc.AddEventToCollection)
			auth.DELETE("/collections/:id/events", eventsSvc.RemoveEventFromCollection)
			auth.GET("/templates", eventsSvc.GetTemplates)
			auth.POST("/templates", eventsSvc.SaveTemplate)
			auth.DELETE("/templates", eventsSvc.DeleteTemplate)
			auth.POST("/templates/apply", eventsSvc.ApplyTemplate)
			auth.GET("/wrapped", eventsSvc.GetWrapped)
			auth.GET("/csrf-token", authSvc.GetCSRFToken)
			// Log endpoints
			auth.GET("/logs", authSvc.RequireAdmin(), logService.HandleGetLogs)
			auth.GET("/logs/count", authSvc.RequireAdmin(), logService.HandleGetLogCount)
			auth.DELETE("/logs", authSvc.RequireAdmin(), logService.HandleClearLogs)
			auth.GET("/logs/settings", authSvc.RequireAdmin(), logService.HandleGetLogSettings)
			auth.POST("/logs/settings", authSvc.RequireAdmin(), logService.HandleUpdateLogSettings)
			auth.GET("/logs/sources", authSvc.RequireAdmin(), logService.HandleGetLogSources)
			// Append-only audit trail (admin-only, newest first, filterable).
			auth.GET("/audit", authSvc.RequireAdmin(), audit.HandleList(db))
		}
	}

	// Device pairing login (Device Pairing v1). Public JSON endpoints and the
	// signed-in browser approval page; registered before SPA/static fallbacks
	// and outside the session/CSRF JSON group. The approval handlers validate
	// the browser session and form CSRF token themselves.
	r.POST("/auth/device/start", authSvc.HandleDeviceStart)
	r.POST("/auth/device/poll", authSvc.HandleDevicePoll)
	r.GET("/auth/device", authSvc.HandleDevicePage)
	r.POST("/auth/device/approve", authSvc.HandleDeviceApprove)
	r.POST("/auth/device/deny", authSvc.HandleDeviceDeny)

	// MCP server (Streamable HTTP, JSON-RPC 2.0). Registered outside
	// the session/CSRF group before static SPA routes; bearer-only auth.
	mcpSvc := mcp.New(db)
	mcpSvc.SetIntegrations(integrationsSvc)
	r.Any("/api/mcp", mcpSvc.AuthMiddleware(), mcpSvc.Handle)

	adminHTMX := r.Group("/api/admin")
	adminHTMX.Use(authSvc.AuthMiddlewareGin(), authSvc.CSRFMiddleware())
	eventsSvc.RegisterHTMXRoutes(adminHTMX)

	r.GET("/sw.js", webSvc.ServiceWorker)

	r.GET("/admin.html", webSvc.AdminPage)
	r.GET("/login.html", webSvc.LoginPage)
	r.GET("/setup.html", webSvc.SetupPage)
	r.GET("/reset.html", webSvc.ResetPage)
	r.GET("/api-docs", webSvc.APIDocs)

	r.Static("/static", filepath.Join(basePath, "static"))
	r.Static("/media", mediaPath)

	r.GET("/map.html", webSvc.MapPage)
	r.GET("/", webSvc.IndexPage)

	// Public legal / account pages. These never require authentication.
	r.GET("/privacy", webSvc.PrivacyPage)
	r.GET("/terms", webSvc.TermsPage)
	r.GET("/account/delete", webSvc.AccountDeletePage)
	// HTML-facing account deletion entry point used by /account/delete.
	r.POST("/settings/account/delete", authSvc.AuthMiddlewareGin(), authSvc.CSRFMiddleware(), authSvc.DeleteOwnAccount)

	// Session cleanup goroutine
	go func() {
		for {
			time.Sleep(10 * time.Minute)
			authSessions.CleanupExpired(time.Now().Unix())
		}
	}()

	// Weekly backup goroutine
	go func() {
		for {
			now := time.Now()
			next := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
			weekday := next.Weekday()
			if weekday != time.Sunday {
				next = next.Add(time.Duration((7-weekday)%7) * 24 * time.Hour)
			}
			next = next.Add(3 * time.Hour)
			time.Sleep(time.Until(next))
			ticker := time.NewTicker(7 * 24 * time.Hour)
			defer ticker.Stop()
			for {
				webSvc.BackupDatabase()
				webSvc.PruneBackups()
				<-ticker.C
			}
		}
	}()

	port := os.Getenv("PORT")
	if port == "" {
		port = "6270"
	}

	log.Printf("Server starting on port %s...", port)
	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	// Run until interrupted, then flush telemetry before exiting.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Reveal due time capsules once a minute, catching up after downtime.
	go eventsSvc.StartCapsuleRevealWorker(ctx)

	srvErr := make(chan error, 1)
	go func() { srvErr <- srv.ListenAndServe() }()

	select {
	case err := <-srvErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("Server error: %v", err)
		}
	case <-ctx.Done():
		log.Println("Shutdown signal received, draining...")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP server shutdown error: %v", err)
	}
	shutdownTelemetry()
}

// parseTrustedProxies resolves the CIDR/IP list of reverse proxies whose
// X-Forwarded-For headers may be trusted. Empty input defaults to loopback and
// private ranges; "none" disables proxy trust.
func parseTrustedProxies(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{"127.0.0.1", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
	}
	if strings.EqualFold(raw, "none") {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}
