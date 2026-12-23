// Package push delivers notifications to the TRACES Android app through
// Firebase Cloud Messaging (HTTP v1).
//
// A notification is a single message rendered by FCM; Result.Permanent
// distinguishes "this registration token is gone and must be deleted" from an
// ordinary, usually transient, error. The package performs no retries:
// callers decide when a failure is worth another attempt.
//
// The OAuth2 service-account exchange is implemented with the standard library
// (RS256-signed JWT) so the server needs no Google SDK dependency.
package push

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// fcmScope is the only OAuth2 scope FCM HTTP v1 needs.
const fcmScope = "https://www.googleapis.com/auth/firebase.messaging"

const (
	fcmEndpointFormat = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	fcmTokenURI       = "https://oauth2.googleapis.com/token"
	// Refresh a little before the documented expiry so a token near its end
	// is never used for an in-flight request.
	tokenExpirySkew = 60 * time.Second
)

// Notification is a single push message.
type Notification struct {
	Title string
	Body  string
	URL   string // click-through URL handed to the app as data
	Data  map[string]string
}

// Result reports the outcome of a delivery attempt to one token.
type Result struct {
	Target    string // FCM registration token
	Err       error
	Permanent bool // true => caller must delete the registration
}

// OK reports whether the delivery succeeded.
func (r Result) OK() bool { return r.Err == nil }

// FCMConfig holds the service-account fields needed to mint OAuth2 tokens.
type FCMConfig struct {
	ProjectID   string
	ClientEmail string
	PrivateKey  string // PEM service-account private key
}

// serviceAccount mirrors the fields of a Google service-account JSON file that
// FCM needs. Unknown keys are ignored by encoding/json.
type serviceAccount struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// tokenSource mints and caches an OAuth2 access token from a service account.
type tokenSource struct {
	clientEmail string
	key         *rsa.PrivateKey
	tokenURI    string
	client      *http.Client

	mu      sync.Mutex
	access  string
	expires time.Time
}

// NewFCMFromServiceAccountJSON builds an FCM sender from the raw
// service-account JSON an operator pasted into admin settings.
// projectIDOverride wins over the value inside the JSON so the client-facing
// project ID and the sender agree.
func NewFCMFromServiceAccountJSON(raw, projectIDOverride string, httpClient *http.Client) (*FCM, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("push: service account JSON is required")
	}
	var sa serviceAccount
	if err := json.Unmarshal([]byte(raw), &sa); err != nil {
		return nil, fmt.Errorf("push: parse service account JSON: %w", err)
	}
	// The admin-supplied project ID wins over the JSON so the options the app
	// receives and the endpoint the server posts to cannot disagree.
	projectID := strings.TrimSpace(projectIDOverride)
	if projectID == "" {
		projectID = sa.ProjectID
	}
	if projectID == "" {
		return nil, errors.New("push: service account JSON has no project_id")
	}
	cfg := FCMConfig{ProjectID: projectID, ClientEmail: sa.ClientEmail, PrivateKey: sa.PrivateKey}
	return NewFCM(cfg, httpClient)
}

// NewFCM builds an FCM sender that mints OAuth2 access tokens from the
// service-account fields. It returns an error if the credentials cannot be
// parsed. httpClient may be nil (http.DefaultClient).
func NewFCM(cfg FCMConfig, httpClient *http.Client) (*FCM, error) {
	if cfg.ProjectID == "" {
		return nil, errors.New("push: FCM project ID is required")
	}
	if cfg.ClientEmail == "" || cfg.PrivateKey == "" {
		return nil, errors.New("push: FCM client email and private key are required")
	}
	key, err := parseServiceAccountKey(cfg.PrivateKey)
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &FCM{
		projectID: cfg.ProjectID,
		tokens: &tokenSource{
			clientEmail: cfg.ClientEmail,
			key:         key,
			tokenURI:    fcmTokenURI,
			client:      httpClient,
		},
		client:   httpClient,
		endpoint: fmt.Sprintf(fcmEndpointFormat, cfg.ProjectID),
	}, nil
}

// FCM sends notifications through Firebase Cloud Messaging HTTP v1.
type FCM struct {
	projectID string
	tokens    *tokenSource
	client    *http.Client
	endpoint  string
}

// SetEndpoint overrides the FCM send URL. It exists for tests that point the
// sender at a local httptest server; production callers never need it.
func (f *FCM) SetEndpoint(endpoint string) {
	if endpoint != "" {
		f.endpoint = endpoint
	}
}

// parseServiceAccountKey validates and decodes the PEM private key. Google
// service accounts use RSA keys only.
func parseServiceAccountKey(pemKey string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return nil, errors.New("push: FCM private key is not valid PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("push: parse FCM private key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("push: FCM private key is not an RSA key")
	}
	return key, nil
}

// token returns a cached access token, minting a new one when it is missing or
// close to expiry.
func (t *tokenSource) token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.access != "" && time.Now().Before(t.expires) {
		return t.access, nil
	}
	access, expiresIn, err := t.mint(ctx)
	if err != nil {
		return "", err
	}
	t.access = access
	ttl := time.Duration(expiresIn) * time.Second
	if ttl > tokenExpirySkew {
		ttl -= tokenExpirySkew
	}
	t.expires = time.Now().Add(ttl)
	return access, nil
}

// mint signs a JWT assertion and exchanges it for an access token.
func (t *tokenSource) mint(ctx context.Context) (string, int, error) {
	now := time.Now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iss":   t.clientEmail,
		"scope": fcmScope,
		"aud":   t.tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", 0, fmt.Errorf("push: marshal JWT claims: %w", err)
	}
	signingInput := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, t.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", 0, fmt.Errorf("push: sign JWT: %w", err)
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)

	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("push: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := t.client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("push: token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   any    `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", 0, fmt.Errorf("push: parse token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || payload.AccessToken == "" {
		msg := payload.Description
		if msg == "" {
			msg = payload.Error
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return "", 0, fmt.Errorf("push: token endpoint returned %d: %s", resp.StatusCode, msg)
	}
	expiresIn := 3600
	switch v := payload.ExpiresIn.(type) {
	case float64:
		expiresIn = int(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			expiresIn = n
		}
	}
	return payload.AccessToken, expiresIn, nil
}

type fcmNotification struct {
	Title string `json:"title,omitempty"`
	Body  string `json:"body,omitempty"`
}

// fcmAndroidChannelID must match the notification channel the Android app
// creates in MainActivity and names in its manifest.
const fcmAndroidChannelID = "traces_default"

type fcmAndroidNotification struct {
	ChannelID string `json:"channel_id,omitempty"`
}

type fcmAndroid struct {
	Priority     string                  `json:"priority,omitempty"`
	Notification *fcmAndroidNotification `json:"notification,omitempty"`
}

type fcmMessageBody struct {
	Token        string            `json:"token"`
	Notification *fcmNotification  `json:"notification,omitempty"`
	Data         map[string]string `json:"data,omitempty"`
	Android      *fcmAndroid       `json:"android,omitempty"`
}

type fcmRequest struct {
	Message fcmMessageBody `json:"message"`
}

// Send delivers n to each token, sequentially, and returns one Result per
// token in input order. It never retries.
func (f *FCM) Send(ctx context.Context, tokens []string, n Notification) []Result {
	results := make([]Result, 0, len(tokens))
	for _, token := range tokens {
		results = append(results, f.sendOne(ctx, token, n))
	}
	return results
}

func (f *FCM) sendOne(ctx context.Context, token string, n Notification) Result {
	res := Result{Target: token}
	if token == "" {
		res.Err = errors.New("push: empty FCM token")
		return res
	}

	body, err := json.Marshal(fcmRequest{Message: buildFCMMessage(token, n)})
	if err != nil {
		res.Err = errors.New("push: marshal FCM request: " + err.Error())
		return res
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint, bytes.NewReader(body))
	if err != nil {
		res.Err = errors.New("push: build FCM request: " + err.Error())
		return res
	}
	req.Header.Set("Content-Type", "application/json")

	access, err := f.tokens.token(ctx)
	if err != nil {
		res.Err = err
		return res
	}
	req.Header.Set("Authorization", "Bearer "+access)

	resp, err := f.client.Do(req)
	if err != nil {
		res.Err = sanitizeErr(fmt.Errorf("push: FCM request failed: %w", err), token)
		return res
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	permanent, msg := classifyFCM(resp.StatusCode, raw)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return res
	}
	msg = strings.ReplaceAll(msg, token, "[token]")
	res.Err = fmt.Errorf("push: FCM returned %d: %s", resp.StatusCode, msg)
	res.Permanent = permanent
	return res
}

func buildFCMMessage(token string, n Notification) fcmMessageBody {
	data := make(map[string]string, len(n.Data)+1)
	for k, v := range n.Data {
		data[k] = v
	}
	// url is always present so the app can route a tap even when the
	// notification carries no explicit data payload.
	data["url"] = n.URL

	return fcmMessageBody{
		Token:        token,
		Notification: &fcmNotification{Title: n.Title, Body: n.Body},
		Data:         data,
		Android: &fcmAndroid{
			Priority:     "high",
			Notification: &fcmAndroidNotification{ChannelID: fcmAndroidChannelID},
		},
	}
}

type fcmErrorEnvelope struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// classifyFCM maps an FCM response to (permanent, readable message).
func classifyFCM(status int, body []byte) (permanent bool, message string) {
	message = http.StatusText(status)
	if message == "" {
		message = "unexpected response"
	}

	var env fcmErrorEnvelope
	if err := json.Unmarshal(body, &env); err == nil && env.Error.Message != "" {
		message = env.Error.Message
	}

	if status < 200 || status >= 300 {
		switch {
		case status == http.StatusNotFound:
			return true, message
		case env.Error.Status == "NOT_FOUND" || env.Error.Status == "UNREGISTERED":
			return true, message
		case env.Error.Status == "INVALID_ARGUMENT" &&
			strings.Contains(strings.ToLower(message), "registration token"):
			return true, message
		}
	}
	return false, message
}

func sanitizeErr(err error, token string) error {
	if token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), token, "[token]"))
}
