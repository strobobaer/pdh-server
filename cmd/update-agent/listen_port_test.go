package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"pdh/internal/core/listenport"
)

// Das PDH ist vom belegten Port ausgewichen: unter dem eingestellten antwortet ein anderes
// Programm, der benutzte Port steht in logs/listen-port.
func TestPDHHealthyAfterPortFallback(t *testing.T) {
	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	pdh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok","version":"0.82.468","migrations_ok":true}`)
	}))
	t.Cleanup(pdh.Close)
	ou, _ := url.Parse(other.URL)
	pu, _ := url.Parse(pdh.URL)
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("PDH_SERVER_PORT="+ou.Port()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &updateAgent{mode: "systemd", repoDir: repo}
	if err := a.pdhHealthy(context.Background(), "0.82.468", ""); err == nil {
		t.Fatal("ohne Port-Datei darf nichts gefunden werden")
	}
	n, _ := strconv.Atoi(pu.Port())
	if err := listenport.WriteRuntimePort(repo, n); err != nil {
		t.Fatal(err)
	}
	if err := a.pdhHealthy(context.Background(), "0.82.468", ""); err != nil {
		t.Fatalf("ausgewichener Port: %v", err)
	}
	if err := a.pdhHealthy(context.Background(), "0.82.469", ""); err == nil {
		t.Fatal("falsche Version nicht erkannt")
	}
}
