package addins

import (
	"encoding/json"
	"strings"
	"testing"
)

// Das Webhook-Geheimnis verlässt den Server nie im JSON, nur der Hinweis „gesetzt“.
func TestAddinJSONHidesSecret(t *testing.T) {
	a := &Addin{Name: "x", WebhookURL: "https://example.org/h", WebhookSecret: "topsecret-123", WebhookSecretSet: true}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "topsecret-123") || strings.Contains(s, `"webhook_secret"`) {
		t.Fatalf("Geheimnis im JSON: %s", s)
	}
	if !strings.Contains(s, `"webhook_secret_set":true`) {
		t.Fatalf("Hinweis „gesetzt“ fehlt: %s", s)
	}
}
