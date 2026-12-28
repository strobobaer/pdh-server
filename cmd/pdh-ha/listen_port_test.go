package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"pdh/internal/core/listenport"
)

// Wie beim Update-Agenten: nach einem Ausweichen steht der benutzte Port in logs/listen-port.
func TestPDHHealthAfterPortFallback(t *testing.T) {
	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	pdh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok","version":"0.82.468","migrations_ok":true}`)
	}))
	t.Cleanup(pdh.Close)
	ou, _ := url.Parse(other.URL)
	pu, _ := url.Parse(pdh.URL)
	writeEnvFile(t, "PDH_SERVER_PORT="+ou.Port())
	repo := t.TempDir()
	t.Setenv("PDH_REPO", repo)
	ctx := context.Background()
	if pdhHealthOK(ctx, "0.82.468") {
		t.Fatal("ohne Port-Datei darf nichts gefunden werden")
	}
	n, _ := strconv.Atoi(pu.Port())
	if err := listenport.WriteRuntimePort(repo, n); err != nil {
		t.Fatal(err)
	}
	if !pdhHealthOK(ctx, "0.82.468") {
		t.Fatal("ausgewichener Port nicht gefunden")
	}
}
