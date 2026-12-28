package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traces/internal/audit"
	"traces/internal/httpx"
	"traces/internal/models"
	"traces/internal/push"
)

// ctxKeyUserID mirrors auth.CtxKeyUserID. Integrations is imported by auth,
// so it cannot import auth back (import cycle); the middleware contract is the
// string key itself.
const ctxKeyUserID = "current_user_id"

// loadPushConfig reads the singleton FCM settings row.
func (s *Service) loadPushConfig() (models.PushConfig, error) {
	var cfg models.PushConfig
	var enabledInt int
	err := s.db.QueryRow(`SELECT enabled, project_id, api_key, app_id, messaging_sender_id, service_account_json
		FROM push_settings WHERE id = 1`).Scan(
		&enabledInt, &cfg.ProjectID, &cfg.APIKey, &cfg.AppID,
		&cfg.MessagingSenderID, &cfg.ServiceAccountJSON,
	)
	cfg.Enabled = enabledInt == 1
	return cfg, err
}

// pushClientReady reports whether the app-facing FirebaseOptions are complete.
func pushClientReady(c models.PushConfig) bool {
	return c.ProjectID != "" && c.APIKey != "" && c.AppID != "" && c.MessagingSenderID != ""
}

// GetPushConfig returns the admin FCM settings. The service account is masked;
// clients treat the mask or an empty value as "keep the stored secret".
func (s *Service) GetPushConfig(c *gin.Context) {
	cfg, err := s.loadPushConfig()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpx.ServerError(c, err)
		return
	}
	cfg.ServiceAccountJSON = MaskSecret(cfg.ServiceAccountJSON)
	c.JSON(http.StatusOK, cfg)
}

// SavePushConfig persists FCM settings and drops the cached sender so the next
// notification uses the new credentials.
func (s *Service) SavePushConfig(c *gin.Context) {
	var cfg models.PushConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	cfg.ProjectID = strings.TrimSpace(cfg.ProjectID)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.MessagingSenderID = strings.TrimSpace(cfg.MessagingSenderID)

	if secretUnchanged(cfg.ServiceAccountJSON) {
		cfg.ServiceAccountJSON = s.existingSecret("SELECT COALESCE(service_account_json, '') FROM push_settings WHERE id = 1")
	} else {
		cfg.ServiceAccountJSON = strings.TrimSpace(cfg.ServiceAccountJSON)
	}

	if cfg.Enabled {
		if !pushClientReady(cfg) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Project ID, API key, app ID and messaging sender ID are required to enable push"})
			return
		}
		if _, err := push.NewFCMFromServiceAccountJSON(cfg.ServiceAccountJSON, cfg.ProjectID, nil); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Service account JSON is not usable: " + err.Error()})
			return
		}
	}

	enabledInt := 0
	if cfg.Enabled {
		enabledInt = 1
	}
	_, err := s.db.Exec(`UPDATE push_settings SET enabled=?, project_id=?, api_key=?, app_id=?, messaging_sender_id=?, service_account_json=? WHERE id=1`,
		enabledInt, cfg.ProjectID, cfg.APIKey, cfg.AppID, cfg.MessagingSenderID, cfg.ServiceAccountJSON)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	s.invalidatePushSender()
	if s.log != nil {
		s.log.Log("info", "push", "Push settings saved", nil)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	s.auditConfigSave(c, "push", cfg.Enabled, audit.Meta("project_id", cfg.ProjectID, "app_id", cfg.AppID, "sender_id", cfg.MessagingSenderID))
}

// GetPushClientConfig is the app-facing endpoint. It returns the FirebaseOptions
// needed to initialize Firebase at runtime, or enabled=false when the
// administrator has not configured push for this instance.
func (s *Service) GetPushClientConfig(c *gin.Context) {
	cfg, err := s.loadPushConfig()
	if err != nil || !cfg.Enabled || !pushClientReady(cfg) {
		c.JSON(http.StatusOK, models.PushClientConfig{
			Enabled:  false,
			Firebase: models.PushFirebaseOptions{},
		})
		return
	}
	c.JSON(http.StatusOK, models.PushClientConfig{
		Enabled: true,
		Firebase: models.PushFirebaseOptions{
			APIKey:            cfg.APIKey,
			AppID:             cfg.AppID,
			MessagingSenderID: cfg.MessagingSenderID,
			ProjectID:         cfg.ProjectID,
		},
	})
}

// RegisterPushDevice stores or refreshes one FCM token for the signed-in user.
func (s *Service) RegisterPushDevice(c *gin.Context) {
	var device models.PushDevice
	if err := c.ShouldBindJSON(&device); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	device.Token = strings.TrimSpace(device.Token)
	if device.Token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "token is required"})
		return
	}
	userID := 0
	if v, ok := c.Get(ctxKeyUserID); ok {
		if id, ok := v.(int64); ok {
			userID = int(id)
		}
	}
	_, err := s.db.Exec(`INSERT INTO push_devices (token, platform, device_name, app_version, user_id, last_seen)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(token) DO UPDATE SET
			platform=excluded.platform,
			device_name=excluded.device_name,
			app_version=excluded.app_version,
			user_id=excluded.user_id,
			last_seen=CURRENT_TIMESTAMP`,
		device.Token, device.Platform, device.DeviceName, device.AppVersion, userID)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"status": "ok"})
	s.audit(c, audit.Entry{
		Action: "device.push.register", EntityType: "push_device", EntityID: device.DeviceName,
		Summary:  auditActorName(c) + " registered a push device",
		Metadata: audit.Meta("platform", device.Platform, "device_name", device.DeviceName, "app_version", device.AppVersion),
		Outcome:  audit.OutcomeSuccess,
	})
}

// UnregisterPushDevice removes a token (called on sign-out or when the user
// switches notifications off).
func (s *Service) UnregisterPushDevice(c *gin.Context) {
	var body struct {
		Token string `json:"token"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	token := strings.TrimSpace(body.Token)
	if token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "token is required"})
		return
	}
	if _, err := s.db.Exec(`DELETE FROM push_devices WHERE token = ?`, token); err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	s.audit(c, audit.Entry{
		Action: "device.push.unregister", EntityType: "push_device",
		Summary: auditActorName(c) + " unregistered a push device",
		Outcome: audit.OutcomeSuccess,
	})
}

// TestPush delivers a test notification to every registered device.
func (s *Service) TestPush(c *gin.Context) {
	cfg, err := s.loadPushConfig()
	if err != nil || !cfg.Enabled || !pushClientReady(cfg) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Push is not enabled or not configured"})
		return
	}
	tokens := s.pushTokens()
	if len(tokens) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No devices registered yet"})
		return
	}

	sender, err := s.pushSenderFor(cfg)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "FCM credentials are not usable: " + err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	results := sender.Send(ctx, tokens, push.Notification{
		Title: "TRACES test",
		Body:  "Push notifications are working.",
	})

	sent, failed := 0, 0
	var removed []string
	for _, res := range results {
		if res.OK() {
			sent++
			continue
		}
		failed++
		if res.Permanent {
			removed = append(removed, res.Target)
		}
	}
	s.deletePushTokens(removed)
	c.JSON(http.StatusOK, gin.H{
		"status":       "ok",
		"sent":         sent,
		"failed":       failed,
		"unregistered": len(removed),
	})
	outcome := audit.OutcomeSuccess
	if sent == 0 && failed > 0 {
		outcome = audit.OutcomeFailure
	}
	s.audit(c, audit.Entry{
		Action: "integration.push.test", EntityType: "settings", EntityID: "push",
		Summary:  fmt.Sprintf("%s sent a test push (%d sent, %d failed)", auditActorName(c), sent, failed),
		Metadata: audit.Meta("sent", sent, "failed", failed, "unregistered", len(removed)), Outcome: outcome,
	})
}

// SendPushNotification delivers an admin notification to every registered
// device, asynchronously, and prunes tokens FCM reports as gone. It is a no-op
// when push is disabled or misconfigured, so existing callers never fail
// because of it.
func (s *Service) SendPushNotification(title, body string) {
	if s == nil || s.db == nil {
		return
	}
	cfg, err := s.loadPushConfig()
	if err != nil || !cfg.Enabled || !pushClientReady(cfg) || cfg.ServiceAccountJSON == "" {
		return
	}
	tokens := s.pushTokens()
	if len(tokens) == 0 {
		return
	}

	go func() {
		sender, err := s.pushSenderFor(cfg)
		if err != nil {
			if s.log != nil {
				s.log.Log("warn", "push", "Push skipped: FCM credentials unusable", map[string]any{"error": err.Error()})
			}
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		results := sender.Send(ctx, tokens, push.Notification{Title: title, Body: body})

		sent, failed := 0, 0
		var removed []string
		for _, res := range results {
			if res.OK() {
				sent++
				continue
			}
			failed++
			if res.Permanent {
				removed = append(removed, res.Target)
			}
		}
		s.deletePushTokens(removed)
		if s.log != nil && (sent > 0 || failed > 0) {
			s.log.Log("info", "push", "Push notification delivered", map[string]any{
				"title": title, "sent": sent, "failed": failed, "unregistered": len(removed),
			})
		}
	}()
}

// pushTokens returns every registered FCM registration token.
func (s *Service) pushTokens() []string {
	rows, err := s.db.Query(`SELECT token FROM push_devices ORDER BY id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var tokens []string
	for rows.Next() {
		var token string
		if err := rows.Scan(&token); err == nil && token != "" {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

func (s *Service) deletePushTokens(tokens []string) {
	for _, token := range tokens {
		if token == "" {
			continue
		}
		_, _ = s.db.Exec(`DELETE FROM push_devices WHERE token = ?`, token)
	}
}

// pushSenderFor returns a sender for cfg, reusing one built for the same
// credentials so the OAuth token survives between notifications.
func (s *Service) pushSenderFor(cfg models.PushConfig) (*push.FCM, error) {
	key := cfg.ProjectID + "\x00" + cfg.ServiceAccountJSON
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	if s.pushSender != nil && s.pushSenderKey == key {
		return s.pushSender, nil
	}
	sender, err := push.NewFCMFromServiceAccountJSON(cfg.ServiceAccountJSON, cfg.ProjectID, nil)
	if err != nil {
		return nil, err
	}
	s.pushSender = sender
	s.pushSenderKey = key
	return sender, nil
}

func (s *Service) invalidatePushSender() {
	s.pushMu.Lock()
	s.pushSender = nil
	s.pushSenderKey = ""
	s.pushMu.Unlock()
}
