package datanet

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"tailscale.com/envknob"

	"pdh/internal/datanet/nodetest"
)

func TestHasState(t *testing.T) {
	d := t.TempDir()
	if HasState(d) {
		t.Fatal("leeres Verzeichnis hat keinen Zustand")
	}
	if err := os.WriteFile(filepath.Join(d, "tailscaled.state"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasState(d) {
		t.Fatal("Zustand nicht erkannt")
	}
}

func TestFakeIsNode(t *testing.T) { var _ Node = &nodetest.Fake{} }

func TestNewTSNodeDisablesLogUpload(t *testing.T) {
	if _, err := NewTSNode(NodeConfig{Dir: t.TempDir(), Hostname: "pdh-test"}); err != nil {
		t.Fatal(err)
	}
	if !envknob.NoLogsNoSupport() {
		t.Fatal("Protokollübertragung an log.tailscale.com ist nicht abgeschaltet")
	}
}

// Der Anmeldelink von tsnet steht nie im Protokoll, und die Meldung kommt nicht alle 5 Sekunden wieder.
func TestLoginLinkNotLogged(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = old }()
	n := &tsNode{login: make(chan struct{})}
	for range 3 {
		n.userLog("To start this tsnet server, restart with TS_AUTHKEY set, or go to: %s", "https://login.tailscale.com/a/geheim")
	}
	select {
	case <-n.login:
	default:
		t.Fatal("fehlende Anmeldung nicht erkannt")
	}
	if buf.Len() != 0 {
		t.Fatalf("Protokoll: %s", buf.String())
	}
	n.userLog("andere Meldung %d", 7)
	if !strings.Contains(buf.String(), "datennetz: andere Meldung 7") {
		t.Fatalf("andere Meldung fehlt: %s", buf.String())
	}
}
