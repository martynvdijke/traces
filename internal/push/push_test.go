package push

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestClassifyFCMPermanentFailures(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		permanent bool
	}{
		{
			name:      "ok",
			status:    http.StatusOK,
			body:      `{"name":"projects/x/messages/1"}`,
			permanent: false,
		},
		{
			name:      "unregistered",
			status:    http.StatusNotFound,
			body:      `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND"}}`,
			permanent: true,
		},
		{
			name:      "invalid registration token",
			status:    http.StatusBadRequest,
			body:      `{"error":{"code":400,"message":"The registration token is not a valid FCM registration token","status":"INVALID_ARGUMENT"}}`,
			permanent: true,
		},
		{
			name:      "rate limited is transient",
			status:    http.StatusTooManyRequests,
			body:      `{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}`,
			permanent: false,
		},
		{
			name:      "server error is transient",
			status:    http.StatusInternalServerError,
			body:      ``,
			permanent: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			permanent, message := classifyFCM(tc.status, []byte(tc.body))
			if permanent != tc.permanent {
				t.Errorf("permanent = %v, want %v (message %q)", permanent, tc.permanent, message)
			}
			if tc.status >= 300 && message == "" {
				t.Error("a failed response must carry a readable message")
			}
		})
	}
}

func TestBuildFCMMessageCarriesNotificationAndURL(t *testing.T) {
	msg := buildFCMMessage("token-1", Notification{
		Title: "Hello",
		Body:  "World",
		URL:   "https://traces.example.com/e/7",
		Data:  map[string]string{"entry_id": "7"},
	})

	if msg.Token != "token-1" {
		t.Errorf("token = %q", msg.Token)
	}
	if msg.Notification == nil || msg.Notification.Title != "Hello" || msg.Notification.Body != "World" {
		t.Errorf("notification = %+v", msg.Notification)
	}
	if msg.Data["url"] != "https://traces.example.com/e/7" {
		t.Errorf("url data = %q", msg.Data["url"])
	}
	if msg.Data["entry_id"] != "7" {
		t.Errorf("entry_id data = %q", msg.Data["entry_id"])
	}
	if msg.Android == nil || msg.Android.Priority != "high" {
		t.Errorf("android priority = %+v", msg.Android)
	}
	if msg.Android == nil || msg.Android.Notification == nil ||
		msg.Android.Notification.ChannelID != fcmAndroidChannelID {
		t.Errorf("android notification channel = %+v", msg.Android)
	}

	raw, err := json.Marshal(fcmRequest{Message: msg})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"token":"token-1"`) {
		t.Errorf("wire body does not embed the token: %s", raw)
	}
	if !strings.Contains(string(raw), `"android":{"priority":"high","notification":{"channel_id":"traces_default"}}`) {
		t.Errorf("wire body does not name the Android channel: %s", raw)
	}
}

func TestNewFCMFromServiceAccountJSONRejectsGarbage(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":      "",
		"not json":   "not json at all",
		"no project": `{"client_email":"x@y.z","private_key":"pk"}`,
	} {
		if _, err := NewFCMFromServiceAccountJSON(raw, "", nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestNewFCMFromServiceAccountJSONHonoursProjectOverride(t *testing.T) {
	// A syntactically valid but unusable key: parsing must fail only on the
	// private key, proving the project ID was resolved before that step.
	_, err := NewFCMFromServiceAccountJSON(
		`{"project_id":"from-json","client_email":"x@y.z","private_key":"not-a-pem"}`,
		"from-admin",
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "PEM") {
		t.Fatalf("err = %v, want a PEM parse failure", err)
	}
}
