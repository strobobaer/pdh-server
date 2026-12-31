package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Wege und Felder wie in der Dokumentation von Cloudflare (Plan 2026-12-31-warp-etappe2.md).
func TestServiceTokens(t *testing.T) {
	var calls []string
	var body map[string]any
	exp := time.Date(2027, 3, 31, 10, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		var res any
		switch {
		case r.Method == http.MethodGet:
			res = []map[string]any{{"id": "t1", "name": "N", "client_id": "c1.access", "enabled": false, "leak_reported_at": exp}}
		case strings.HasSuffix(r.URL.Path, "/refresh"):
			res = map[string]any{"id": "t1", "client_id": "c1.access", "expires_at": exp}
		case r.Method == http.MethodPost:
			res = map[string]any{"id": "t1", "name": "N", "client_id": "c1.access", "client_secret": "s"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": res})
	}))
	t.Cleanup(srv.Close)
	c := New("t")
	c.Base = srv.URL
	ctx := context.Background()

	x, err := c.CreateServiceToken(ctx, "acc", "N", 2160*time.Hour)
	if err != nil || x.ID != "t1" || x.ClientID != "c1.access" || x.ClientSecret != "s" || body["name"] != "N" || body["duration"] != "2160h" {
		t.Fatalf("anlegen: %+v %v %v", x, err, body)
	}
	if x, err = c.RefreshServiceToken(ctx, "acc", "t1"); err != nil || !x.ExpiresAt.Equal(exp) || body != nil {
		t.Fatalf("verlängern: %+v %v %v", x, err, body)
	}
	if x, err = c.RotateServiceToken(ctx, "acc", "t1", exp); err != nil || x.ClientSecret != "s" || body["previous_client_secret_expires_at"] != "2027-03-31T10:00:00Z" {
		t.Fatalf("erneuern: %+v %v %v", x, err, body)
	}
	all, err := c.ServiceTokens(ctx, "acc")
	if err != nil || len(all) != 1 || !all[0].Off() || !all[0].Leaked() {
		t.Fatalf("liste: %+v %v", all, err)
	}
	if err := c.DeleteServiceToken(ctx, "acc", "t1"); err != nil {
		t.Fatal(err)
	}
	want := "POST /accounts/acc/access/service_tokens|POST /accounts/acc/access/service_tokens/t1/refresh|POST /accounts/acc/access/service_tokens/t1/rotate|GET /accounts/acc/access/service_tokens|DELETE /accounts/acc/access/service_tokens/t1"
	if got := strings.Join(calls, "|"); got != want {
		t.Errorf("Wege %s", got)
	}
	if (ServiceToken{}).Off() {
		t.Error("fehlende Angabe gilt als abgeschaltet")
	}
}

// Ohne Kennung oder Geheimnis ist die Antwort ein Fehler.
func TestServiceTokenIncomplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": map[string]string{"id": "t1", "client_id": "c"}})
	}))
	t.Cleanup(srv.Close)
	c := New("t")
	c.Base = srv.URL
	if _, err := c.CreateServiceToken(context.Background(), "acc", "N", time.Hour); err == nil {
		t.Error("Antwort ohne Geheimnis angenommen")
	}
	if _, err := c.RotateServiceToken(context.Background(), "acc", "t1", time.Now()); err == nil {
		t.Error("Erneuerung ohne Geheimnis angenommen")
	}
}

func TestServiceTokenRule(t *testing.T) {
	r := ServiceTokenRule("t1")
	raw, _ := json.Marshal(r)
	if string(raw) != `{"service_token":{"token_id":"t1"}}` || r.ServiceTokenOf() != "t1" {
		t.Errorf("%s %q", raw, r.ServiceTokenOf())
	}
	if (AccessRule{"any_valid_service_token": json.RawMessage("{}")}).ServiceTokenOf() != "" || EmailRule("a@b.de").ServiceTokenOf() != "" {
		t.Error("andere Regel als Dienst-Token gelesen")
	}
}
