package web

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestTerminalOriginValue(t *testing.T) {
	cases := []struct {
		o    requestOrigin
		want string
	}{
		{requestOrigin{Tailnet: true}, "tailnet"},
		{requestOrigin{Tailnet: true, Inside: true}, "tailnet"},
		{requestOrigin{Inside: true}, "innen"},
		{requestOrigin{}, "aussen"},
		{requestOrigin{CardNet: true}, "aussen"}, // ein Kartennetz allein ist nicht „innen“
	}
	for _, c := range cases {
		if got := terminalOriginValue(c.o); got != c.want {
			t.Errorf("%+v: %q, erwartet %q", c.o, got, c.want)
		}
	}
	// Loopback ohne Weiterleitung (dieser Server) zählt als innen, sonst außen
	if got := terminalOriginValue(classifyOrigin(netip.MustParseAddr("127.0.0.1"), viaServer, authNetConfig{})); got != "innen" {
		t.Errorf("dieser Server: %q", got)
	}
	if got := terminalOriginValue(classifyOrigin(netip.Addr{}, viaUnknown, authNetConfig{})); got != "aussen" {
		t.Errorf("unbekannt: %q", got)
	}
}

func TestOriginHintRendered(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const origin = "Firmennetz „Büro“ (10.10.20.5)"
	pages := map[string]any{
		"network":       NetworkPageData{Origin: origin},
		"server_config": ServerConfigData{Origin: origin},
		"core_settings": CoreSettingsPageData{Origin: origin},
	}
	for page, d := range pages {
		out := renderPage(t, tmpl, page, d)
		if !strings.Contains(out, "Du kommst gerade aus") || !strings.Contains(out, origin) {
			t.Errorf("%s: Hinweis „Du kommst gerade aus“ mit der Herkunft fehlt", page)
		}
	}
	// ohne Herkunft kein Hinweis
	if out := renderPage(t, tmpl, "network", NetworkPageData{}); strings.Contains(out, "Du kommst gerade aus") {
		t.Error("ohne Herkunft darf kein Hinweis stehen")
	}
}

// Der Kartenschalter steht seit 0.82.128 auf der Seite Tailnet; die Seite Netzwerk verweist nur dorthin.
func TestNetworkCardModeRendered(t *testing.T) {
	tmpl := loadTestTemplates(t)
	seen := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	via := []tailnetTerminal{{Name: "Terminal A", Origin: "tailnet", SeenAt: seen}}
	other := []tailnetTerminal{{Name: "Terminal B", Origin: "innen", SeenAt: seen}}
	out := renderPage(t, tmpl, "tailnet", tailnetPageData{CanNet: true, CanTerms: true, CardMode: cardModeView{State: "ZUSTAND", CanSet: true, CanOn: true, Via: via, Other: other, Lang: "de"}})
	for _, want := range []string{"Anmeldung mit Karte", "ZUSTAND", "Terminal A", "Terminal B", "kommt über das Tailnet", "kommt über das Firmennetz", `action="/admin/network/card-mode"`, `name="on" value="1"`, `name="back" value="tailnet"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Karte enthält %q nicht", want)
		}
	}
	// ohne Terminal im Tailnet: Grund statt Schalter; ohne Recht kein Schalter
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{CanNet: true, CanTerms: true, CardMode: cardModeView{State: "Z", CanSet: true, Reason: "GRUND-X", Lang: "de"}})
	if !strings.Contains(out, "GRUND-X") || strings.Contains(out, `name="on" value="1"`) {
		t.Error("ohne Tailnet-Terminal muss der Grund statt des Schalters stehen")
	}
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{CanNet: true, CanTerms: true, CardMode: cardModeView{State: "Z", CanOn: true, Via: via, Other: other, Lang: "de"}})
	if strings.Contains(out, `action="/admin/network/card-mode"`) {
		t.Error("ohne Recht darf kein Schalter erscheinen")
	}
	if strings.Contains(out, "Terminal A") || strings.Contains(out, "Terminal B") {
		t.Error("ohne Server-Einstellungen darf die Liste der Terminals nicht erscheinen")
	}
	// Schalter schon an: eigener Satz für die übrigen Terminals
	out = renderPage(t, tmpl, "tailnet", tailnetPageData{CanNet: true, CanTerms: true, CardMode: cardModeView{State: "Z", CanSet: true, TailnetOnly: true, Other: other, Lang: "de"}})
	if !strings.Contains(out, "können sich deshalb nicht mehr mit Karte anmelden") || strings.Contains(out, "Mit dem Schalter") {
		t.Error("bei eingeschaltetem Schalter muss der Satz für „an“ stehen")
	}
}

func TestNetworkPageLinksToTailnet(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "network", NetworkPageData{CardMode: cardModeView{State: "Z", CanSet: true, CanOn: true, Lang: "de"}})
	if !strings.Contains(out, `href="/admin/network/tailnet"`) || strings.Contains(out, `action="/admin/network/card-mode"`) {
		t.Error("Netzwerk: Verweis auf Tailnet fehlt oder der Schalter steht noch dort")
	}
}
