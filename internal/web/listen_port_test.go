package web

import (
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"pdh/internal/core/listenport"
)

func busyPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

func TestCheckListenSettings(t *testing.T) {
	used := busyPort(t)
	t.Setenv("PDH_SERVER_HOST", "127.0.0.1")
	t.Setenv("PDH_SERVER_PORT", "8090")
	listenport.SetActive(listenport.Result{})
	t.Cleanup(func() { listenport.SetActive(listenport.Result{}) })

	err := checkListenSettings("de", map[string]string{"PDH_SERVER_PORT": used})
	if err == nil || !strings.Contains(err.Error(), used) || !strings.Contains(err.Error(), "belegt") || !strings.Contains(err.Error(), "Nicht gespeichert") {
		t.Fatalf("belegter Port: %v", err)
	}
	// ohne Änderung an Port oder Adresse wird nichts geprüft
	t.Setenv("PDH_SERVER_PORT", used)
	if err := checkListenSettings("de", map[string]string{"PDH_PUBLIC_URL": "https://x"}); err != nil {
		t.Fatalf("andere Felder: %v", err)
	}
	// nur „Lauscht auf“ geändert: der eingestellte (belegte) Port zählt mit
	if err := checkListenSettings("de", map[string]string{"PDH_SERVER_HOST": "127.0.0.1"}); err == nil {
		t.Fatal("Adresse geändert, Port belegt")
	}
	// der eigene laufende Port gilt als frei
	n, _ := strconv.Atoi(used)
	listenport.SetActive(listenport.Result{Port: n})
	if err := checkListenSettings("de", map[string]string{"PDH_SERVER_PORT": used}); err != nil {
		t.Fatalf("eigener Port: %v", err)
	}
	err = checkListenSettings("de", map[string]string{"PDH_SERVER_HOST": "192.0.2.1"})
	if err == nil || !strings.Contains(err.Error(), "192.0.2.1") {
		t.Fatalf("fremde Adresse: %v", err)
	}
}

func TestPortRange(t *testing.T) {
	f, _ := envFieldByKey("PDH_SERVER_PORT")
	for _, v := range []string{"0", "65536", "-1", "x"} {
		if validateEnvValue(f, v) == nil {
			t.Errorf("%q angenommen", v)
		}
	}
	for _, v := range []string{"1", "65535"} {
		if err := validateEnvValue(f, v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
}

func TestPortFallbackHint(t *testing.T) {
	t.Setenv("PDH_SERVER_PORT", "443")
	listenport.SetActive(listenport.Result{Port: 8090, Failed: 443, Reason: listenport.ErrInUse})
	t.Cleanup(func() { listenport.SetActive(listenport.Result{}) })

	v := portFallbackHint()
	if v == nil || v.Failed != 443 || v.Active != 8090 {
		t.Fatalf("%+v", v)
	}
	if pdhServerPort() != "8090" {
		t.Errorf("laufender Port: %s", pdhServerPort())
	}
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "server_config", ServerConfigData{PortFallback: v})
	if !strings.Contains(out, `id="port-fallback"`) || !strings.Contains(out, "8090") || !strings.Contains(out, "443") {
		t.Error("Hinweis fehlt")
	}
	if out := renderPage(t, tmpl, "server_config", ServerConfigData{}); strings.Contains(out, `id="port-fallback"`) {
		t.Error("Hinweis ohne Anlass")
	}
	// korrigiert: Hinweis verschwindet
	t.Setenv("PDH_SERVER_PORT", "8090")
	if portFallbackHint() != nil {
		t.Error("Hinweis bleibt trotz Korrektur")
	}
}
