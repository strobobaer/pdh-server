package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContainersList(t *testing.T) {
	a, calls := logTestAgent(t, map[string]string{
		"docker ps": "0123456789abcdef0123\tpdh-grafana\nfedcba9876543210ffff\tn8n\nkaputt\n",
	})
	w := httptest.NewRecorder()
	a.containersHandler(w, httptest.NewRequest(http.MethodGet, "/v1/containers", nil))
	var r struct {
		OK         bool              `json:"ok"`
		Containers map[string]string `json:"containers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || !r.OK {
		t.Fatalf("%s %v", w.Body.String(), err)
	}
	if len(r.Containers) != 2 || r.Containers["0123456789ab"] != "pdh-grafana" || r.Containers["fedcba987654"] != "n8n" {
		t.Fatalf("%v", r.Containers)
	}
	// nur lesen
	if len(*calls) != 1 || !strings.HasPrefix((*calls)[0], "docker ps ") {
		t.Fatalf("%q", *calls)
	}
}
