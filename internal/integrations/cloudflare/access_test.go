package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
