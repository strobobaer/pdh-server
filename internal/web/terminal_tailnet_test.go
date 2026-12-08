package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestValidTailnetURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://pdh.t-1.ts.net":    "https://pdh.t-1.ts.net",
		" HTTPS://PDH.T-1.ts.net/ ": "https://pdh.t-1.ts.net",
		"https://x.ts.net:443":      "https://x.ts.net",
		"https://x.ts.net.":         "https://x.ts.net",
		"https://X.Ts.NET:443/":     "https://x.ts.net",
		"":                          "",
		"   ":                       "",
	} {
		got, err := validTailnetURL(in)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v; erwartet %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"http://x.ts.net", "https://1.2.3.4", "https://[fd7a:115c:a1e0::1]", "https://x.ts.net/pfad",
		"https://x.example.com", "https://x.ts.net:8443", "https://u@x.ts.net", "https://x.ts.net?a=b",
		"https://x.ts.net#f", "x.ts.net", "https://.ts.net", "https://ts.net", "https://-a.ts.net",
		"https://a_b.ts.net", "https://bücher.ts.net", "https://xn--bcher-kva.ts.net/x", "https://x .ts.net", "https://x.ts.net:", "https://x.ts.net:0443", "https://a..b.ts.net", "https://x.ts.net%2e", "  https://x.ts.net/a b", "https://x.ts.net.evil.com", "ftp://x.ts.net",
	} {
		if got, err := validTailnetURL(in); err == nil {
			t.Errorf("%q wurde angenommen: %q", in, got)
		}
	}
}

func TestTerminalTailnetSaveLoad(t *testing.T) {
	h := &Handler{}
	ctx := context.Background()
	self := h.dataNetServerName()
	if got := h.terminalTailnetURL(ctx); got != "" {
		t.Fatalf("vorher: %q", got)
	}
	known := tailnetTopology{Self: self, Servers: []string{self, "anderer"}}
	form := url.Values{"tailnet." + self: {"HTTPS://Pdh.T-1.ts.net/"}, "tailnet.anderer": {"https://zwei.t-1.ts.net"}}
	if err := h.saveTailnetValues(ctx, form, known); err != nil {
		t.Fatal(err)
	}
	if got := h.terminalTailnetURL(ctx); got != "https://pdh.t-1.ts.net" {
		t.Errorf("eigener: %q", got)
	}
	if got := h.terminalTailnetURLOf(ctx, "anderer"); got != "https://zwei.t-1.ts.net" {
		t.Errorf("anderer: %q", got)
	}
	if got := h.terminalTailnetURLOf(ctx, "fremd"); got != "" {
		t.Errorf("unbekannter Server gespeichert: %q", got)
	}
	// Ein ungültiger Wert verhindert das Speichern aller.
	bad := url.Values{"tailnet." + self: {"https://neu.t-1.ts.net"}, "tailnet.anderer": {"http://x.ts.net"}}
	if err := h.saveTailnetValues(ctx, bad, known); err == nil || !strings.Contains(err.Error(), ".ts.net") {
		t.Errorf("Fehler: %v", err)
	}
	if got := h.terminalTailnetURL(ctx); got != "https://pdh.t-1.ts.net" {
		t.Errorf("trotz Fehler überschrieben: %q", got)
	}
	// Leer löscht; fehlendes Feld lässt den Wert stehen.
	if err := h.saveTailnetValues(ctx, url.Values{"tailnet." + self: {""}}, known); err != nil {
		t.Fatal(err)
	}
	if got := h.terminalTailnetURL(ctx); got != "" {
		t.Errorf("nach Löschen: %q", got)
	}
	if got := h.terminalTailnetURLOf(ctx, "anderer"); got == "" {
		t.Error("anderer Server ohne Feld gelöscht")
	}
	// Ein von Hand in die Einstellungen geschriebener ungültiger Wert wird nie ausgeliefert.
	_ = h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+self, "http://evil.example.com")
	if got := h.terminalTailnetURL(ctx); got != "" {
		t.Errorf("ungültiger Wert ausgeliefert: %q", got)
	}
}

// Die Karte in den Core-Einstellungen ist nur noch ein Verweis auf die Seite Tailnet (0.82.127);
// ohne Recht „Netzwerk“ fehlt er, Felder gibt es dort nie mehr.
func TestCoreSettingsTailnetCard(t *testing.T) {
	tmpl := loadTestTemplates(t)
	if page := renderPage(t, tmpl, "core_settings", CoreSettingsPageData{CanTerminalSettings: true, TerminalIdle: 120}); strings.Contains(page, "terminal-tailnet") {
		t.Error("Verweis ohne Recht sichtbar")
	}
	page := renderPage(t, tmpl, "core_settings", CoreSettingsPageData{CanTerminalSettings: true, TerminalIdle: 120, CanTailnetPage: true})
	if !strings.Contains(page, `href="/admin/network/tailnet"`) {
		t.Error("Verweis auf die Seite Tailnet fehlt")
	}
	if strings.Contains(page, "name=\"tailnet.") || strings.Contains(page, "action=\"/core/settings/terminal/tailnet\"") {
		t.Error("Formular der Tailnet-Namen noch in den Core-Einstellungen")
	}
}
