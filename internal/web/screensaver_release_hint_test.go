package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestSaverReleaseHint(t *testing.T) {
	tmpl := loadTestTemplates(t)
	// Entwurf 5.7: „solange keine Folie freigegeben ist“ – unabhängig vom Schalter der Firmeneinstellung
	// (die Vorlage liest ihn nicht; auch bei ausgeschaltetem Schoner, Vorgabe nach dem Update)
	out := renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 0, "CanRelease": true})
	if !strings.Contains(out, `<div class="hint" data-saver-hint`) {
		t.Fatal("Hinweis „keine Folie für den Bildschirmschoner freigegeben“ fehlt")
	}
	out = renderPage(t, tmpl, "terminal_slides", map[string]any{"SaverReleased": 2, "CanRelease": true})
	if strings.Contains(out, `<div class="hint" data-saver-hint`) { // (die Formatvorlage nennt das Merkmal ebenfalls)
		t.Fatal("Hinweis erscheint trotz freigegebener Folien")
	}
}

// F1: Eine Grafana-Folie lässt sich für den Schoner nicht freigeben – statt des Schalters steht der Hinweis; eine
// alte Freigabe lässt sich noch zurücknehmen (der Schalter schickt dann nur on=0). Andere Folien wie bisher.
func TestSaverReleaseGrafanaHint(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const hint = "Grafana-Folien zeigt der Bildschirmschoner nicht."
	page := func(released bool) string {
		return renderPage(t, tmpl, "terminal_slides", TerminalSlidesPageData{CanRelease: true, SaverReleased: 1, Slides: []terminalSlideView{
			{terminalSlide: terminalSlide{ID: "g1", Kind: slideKindGrafana, Title: "Dashboard", Active: true, DurationSeconds: 15, SaverRelease: released}, KindLabel: "Grafana"},
			{terminalSlide: terminalSlide{ID: "t1", Kind: slideKindText, Title: "Text", Active: true, DurationSeconds: 15}, KindLabel: "Text"},
		}})
	}
	out := page(false)
	if !strings.Contains(out, hint) {
		t.Error("Hinweis an der Grafana-Folie fehlt")
	}
	if strings.Contains(out, `action="/terminal-slides/g1/schoner"`) {
		t.Error("Grafana-Folie hat einen Schalter zum Freigeben")
	}
	if !strings.Contains(out, `action="/terminal-slides/t1/schoner"`) {
		t.Error("Textfolie ohne Schalter")
	}
	out = page(true)
	i := strings.Index(out, `action="/terminal-slides/g1/schoner"`)
	if i < 0 || !strings.Contains(out[i:i+400], `name="on" value="0"`) || !strings.Contains(out, hint) {
		t.Error("alte Freigabe einer Grafana-Folie: Zurücknehmen oder Hinweis fehlt")
	}
}

// F1 zweite Linie (C-D2): Der Player setzt die Adresse einer Grafana-Folie nur nach Prüfung mit new URL – Pfad unter
// /grafana/ auf dem PDH, https oder http nur für localhost, keine Benutzerangabe.
func TestSlidesGrafanaFrameURL(t *testing.T) {
	src := readStatic(t, "../../web/static/ui/pdh-slides.js")
	runNode(t, extractJSFuncs(t, []byte(src), "grafanaFrameUrl")+`
const out = [], o = 'https://pdh.example';
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
eq(grafanaFrameUrl('/grafana/d/x?kiosk', o), 'https://pdh.example/grafana/d/x?kiosk', 'Pfad unter /grafana/');
eq(grafanaFrameUrl('https://g.example.com/d/x', o), 'https://g.example.com/d/x', 'https');
eq(grafanaFrameUrl('http://localhost:3000/d/x', o), 'http://localhost:3000/d/x', 'localhost');
eq(grafanaFrameUrl('http://localhost:123@fremd.example/', o), '', 'Benutzerangabe');
eq(grafanaFrameUrl('https://a:b@g.example.com/', o), '', 'Zugangsdaten');
eq(grafanaFrameUrl('http://g.example.com/d/x', o), '', 'http fremd');
eq(grafanaFrameUrl('/grafana/../tickets', o), '', 'Pfad aus /grafana/ heraus');
eq(grafanaFrameUrl('/tickets', o), '', 'anderer Pfad');
eq(grafanaFrameUrl('javascript:alert(1)', o), '', 'javascript');
eq(grafanaFrameUrl('//fremd.example/grafana/', o), '', 'ohne Protokoll');
eq(grafanaFrameUrl(null, o), '', 'leer');
if (out.length) console.log(out.join('\n'));`)
}

// Ohne Rechte-Dienst gibt es kein „Recht überall“ – nur der Prüfhaken der Tests entscheidet allein.
func TestMayReleaseSaverWithoutRBAC(t *testing.T) {
	r := httptest.NewRequest("GET", "/terminal-slides", nil)
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u1", Role: users.RoleAdmin}))
	if (&Handler{}).mayReleaseSaver(r) {
		t.Error("ohne Rechte-Dienst: mayReleaseSaver = true, want false")
	}
	if (&Handler{}).hasPermEverywhere(r, permUIDefaults) {
		t.Error("ohne Rechte-Dienst: hasPermEverywhere = true, want false")
	}
	yes := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	no := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	if !yes.mayReleaseSaver(r) || no.mayReleaseSaver(r) {
		t.Error("Prüfhaken der Tests wird nicht befolgt")
	}
}
