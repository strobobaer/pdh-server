package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Docker Hub gibt ohne Anmeldung nur die ersten Seiten heraus (code-server: über 1000 Tags, ab Seite 11 „403“). Die
// Namen kommen dann vollständig aus der Registry; Datum und Digest bleiben die von Docker Hub.
func TestSvcHubTruncatedUsesRegistryList(t *testing.T) {
	var regStatus int
	var regTags string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			if regStatus != 0 {
				w.WriteHeader(regStatus)
				return
			}
			_, _ = w.Write([]byte(`{"tags":[` + regTags + `]}`))
			return
		}
		// Docker Hub: es gibt immer noch eine weitere Seite
		_, _ = w.Write([]byte(`{"next":"http://` + r.Host + r.URL.Path + `?page=x","results":[{"name":"4.150.0","digest":"sha256:x","last_updated":"2026-12-01T00:00:00Z"}]}`))
	}))
	defer srv.Close()
	src := svcTestSource(srv.URL)
	ref := svcImageRef{"docker.io", "codercom/code-server", "4.151.0"}

	regTags = `"4.99.0","4.150.0","4.151.0"`
	tags, complete, err := src.Tags(context.Background(), ref)
	if err != nil || !complete {
		t.Fatalf("Registry ergänzt: complete=%v err=%v", complete, err)
	}
	n := map[string]int{}
	dated := false
	for _, tg := range tags {
		n[tg.Name]++
		dated = dated || (tg.Name == "4.150.0" && !tg.Updated.IsZero() && tg.Digest != "")
	}
	if len(n) != 3 || n["4.150.0"] == 0 || !dated {
		t.Errorf("Liste: %v, Datum erhalten=%v", n, dated)
	}

	// Eine Liste ohne den laufenden Tag belegt nichts.
	regTags = `"4.99.0"`
	if _, complete, err = src.Tags(context.Background(), ref); err != nil || complete {
		t.Errorf("ohne laufenden Tag: complete=%v err=%v", complete, err)
	}
	// Antwortet die Registry nicht, bleibt es bei der gekürzten Liste von Docker Hub (nie ein neuer Fehler).
	regStatus = http.StatusInternalServerError
	tags, complete, err = src.Tags(context.Background(), ref)
	if err != nil || complete || len(tags) == 0 {
		t.Errorf("Registry gestört: %d complete=%v err=%v", len(tags), complete, err)
	}
}
