package web

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Merkliste der zuletzt geöffneten Seiten (0.82.379): Pfeile neben dem Logo in beiden Rahmen, Gruppe „Verlauf“ im Menüband
// des neuen Rahmens, Skript nur im Browser (kein Netz, kein innerHTML, keine festen Farben).
func TestPageHistoryWiring(t *testing.T) {
	shared := readTemplate(t, "widgets/frame_shared.gohtml")
	for _, s := range []string{`uiURL "pdh-history.js"`, `{{define "ui-history"}}`, `data-hist="back"`, `data-hist="fwd"`, `data-hist="list"`, `data-tb-hide="7"`, `{{template "ui-history" .}}`} {
		if !strings.Contains(shared, s) {
			t.Errorf("frame_shared.gohtml ohne %q", s)
		}
	}
	top := between(shared, `{{define "ui-topbar"}}`, `topbar-path`)
	if !strings.Contains(top, `{{template "ui-history" .}}`) {
		t.Error("klassische Kopfleiste ohne Verlaufspfeile vor dem Pfad")
	}
	nf := readTemplate(t, "widgets/frame_new.gohtml")
	ft := between(nf, `{{define "frame-top"}}`, `</header>`)
	iLogo, iHist, iTitle := strings.Index(ft, `class="ft-logo"`), strings.Index(ft, `{{template "ui-history" .}}`), strings.Index(ft, `class="ft-title"`)
	if iLogo < 0 || iHist < iLogo || iTitle < iHist {
		t.Errorf("frame-top: Reihenfolge Logo (%d), Verlauf (%d), Titel (%d) stimmt nicht", iLogo, iHist, iTitle)
	}
	frame := uiFile(t, "pdh-frame.js")
	for _, s := range []string{"'hist-back'", "'hist-fwd'", "pdhHistory.renderMenu"} {
		if !strings.Contains(frame, s) {
			t.Errorf("pdh-frame.js ohne %q", s)
		}
	}
	out := renderFrameForTest(t, "server_config", frameData(t, nil))
	for _, s := range []string{`data-ribbon-action="hist-back"`, `data-ribbon-action="hist-fwd"`, `aria-label="Verlauf"`, `data-history`} {
		if !strings.Contains(out, s) {
			t.Errorf("neuer Rahmen ohne %q", s)
		}
	}
	if !strings.Contains(between(out, `<header class="ft-top"`, `</header>`), `data-hist="back"`) {
		t.Error("neue Kopfzeile ohne Zurück-Pfeil")
	}
	cl := renderFrameForTest(t, "server_config", frameTestData(false))
	if !strings.Contains(between(cl, `<div class="topbar">`, `<div class="status-dot"`), `data-hist="back"`) {
		t.Error("klassische Kopfleiste ohne Zurück-Pfeil")
	}
}

func TestPageHistoryScriptSafe(t *testing.T) {
	js := uiFile(t, "pdh-history.js")
	for _, bad := range []string{"innerHTML", "fetch(", "XMLHttpRequest", "sendBeacon", "localStorage", "{{"} {
		if strings.Contains(js, bad) {
			t.Errorf("pdh-history.js enthält %q (nur sessionStorage im Browser, nichts an den Server)", bad)
		}
	}
	for _, s := range []string{"sessionStorage", "var MAX = 20", "textContent", "AltGraph", "altKey"} {
		if !strings.Contains(js, s) {
			t.Errorf("pdh-history.js ohne %q", s)
		}
	}
	css := uiFile(t, "pdh.css")
	i := strings.Index(css, ".pdh-hist{")
	if i < 0 {
		t.Fatal("pdh.css ohne .pdh-hist")
	}
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`).MatchString(css[i:]) {
		t.Error("pdh.css (Merkliste): feste Farbwerte, bitte Variablen aus tokens.css")
	}
}

// Logiktest der Merkliste ohne Browser (nur wenn node vorhanden ist).
func TestPageHistoryNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-history.test.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
