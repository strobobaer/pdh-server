package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// Richtlinien werden über alle Seiten gelesen – eine „bypass“-Regel auf Seite 2 bleibt nicht unerkannt.
func TestAccessAppPoliciesAllPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decision := "allow"
		if r.URL.Query().Get("page") == "2" {
			decision = "bypass"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []AccessPolicy{{Decision: decision}}, "result_info": map[string]int{"total_pages": 2}})
	}))
	t.Cleanup(srv.Close)
	c := New("t")
	c.Base = srv.URL
	ps, err := c.AccessAppPolicies(context.Background(), "acc", "app")
	if err != nil || len(ps) != 2 || ps[1].Decision != "bypass" {
		t.Fatalf("%v %+v", err, ps)
	}
}

// Ein PUT ersetzt die ganze Anwendung: Beim Abnehmen der Regeln geht alles andere so zurück, wie es gelesen wurde.
func TestDetachAccessAppKeepsRest(t *testing.T) {
	const app = `{"id":"a1","aud":"x","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","name":"N","domain":"intern.firma.de","type":"self_hosted",` +
		`"destinations":[{"type":"public","uri":"intern.firma.de"}],"allowed_idps":["idp1"],"http_only_cookie_attribute":true,"neu":{"tief":[1]},"policies":[{"id":"p1","precedence":1}]}`
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/accounts/acc/access/apps/a1" {
			w.WriteHeader(404)
			return
		}
		if r.Method == http.MethodPut {
			_ = json.NewDecoder(r.Body).Decode(&sent)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": json.RawMessage(app)})
	}))
	t.Cleanup(srv.Close)
	c := New("t")
	c.Base = srv.URL
	if err := c.DetachAccessApp(context.Background(), "acc", "a1"); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	_ = json.Unmarshal([]byte(app), &want)
	for _, k := range []string{"id", "aud", "created_at", "updated_at"} { // vergibt Cloudflare
		delete(want, k)
	}
	want["policies"] = []any{}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("gesendet %v\nstatt %v", sent, want)
	}
}
