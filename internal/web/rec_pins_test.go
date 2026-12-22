package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Kombinationsansicht der Detailansichten (0.82.324): Haken „Dauerhaft anzeigen“ an den Reitern,
// Meldungen als fester Block der Übersicht, persönlicher Standard im Menüband.

func recSrc(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Seiten der Gruppe A: Art -> Vorlage; alle rufen den Baustein mit ihrer Art auf.
var pinPages = map[string]string{
	"fault": "fault_detail", "ticket": "ticket_detail", "task": "task_detail", "maintenance": "maintenance_detail",
	"setup": "setup_detail", "kvp": "kvp_detail", "project": "project_detail", "infra": "infra_detail",
	"part": "inventory_detail", "storage": "storage_detail", "user": "user_detail", "partner": "partner_detail",
	"gauge": "gauge_detail", "lab": "lab_detail",
}

// Seiten mit Meldungen als festem Block der Übersicht
var pinMsgPages = []string{"fault", "ticket", "task", "maintenance", "setup", "kvp", "project"}

func TestRecPinsOnAllDetailPages(t *testing.T) {
	for kind, page := range pinPages {
		src := recSrc(t, "web", "templates", page+".gohtml")
		if !strings.Contains(src, `{{template "rec-pins" "`+kind+`"}}`) {
			t.Errorf("%s: Baustein rec-pins mit Art %q fehlt", page, kind)
		}
		if n := strings.Count(src, `<div class="rec-panes"`); n != 1 {
			t.Errorf("%s: %d Behälter .rec-panes, will genau 1", page, n)
		}
		if kind == "gauge" || kind == "lab" {
			for _, w := range []string{"data-pins-fetch", "data-pin-tab=", "data-pins-body"} {
				if !strings.Contains(src, w) {
					t.Errorf("%s: %q fehlt (Reiter laden die Seite neu)", page, w)
				}
			}
			continue
		}
		if !strings.Contains(src, "data-pin-dock") {
			t.Errorf("%s: Andockfläche data-pin-dock fehlt", page)
		}
		if strings.Contains(src, "wt-tabsel") {
			t.Errorf("%s: Reiter-Auswahlliste statt Browser-Reiter", page)
		}
	}
	for _, kind := range pinMsgPages {
		src := recSrc(t, "web", "templates", pinPages[kind]+".gohtml")
		if !strings.Contains(src, `data-pane="msgs"`) || !strings.Contains(src, `record-msgs-slot`) {
			t.Errorf("%s: Fläche msgs mit Meldungen fehlt", kind)
		}
	}
	for _, old := range []string{"rec-side", "wa-side", "view=side"} {
		for _, page := range pinPages {
			if strings.Contains(recSrc(t, "web", "templates", page+".gohtml"), old) {
				t.Errorf("%s: alter Rest %q der Kartenreihe", page, old)
			}
		}
	}
}

func TestRecPinsScriptAndStyle(t *testing.T) {
	js := recSrc(t, "web", "static", "ui", "pdh-pins.js")
	if strings.Contains(js, "{{") {
		t.Error("pdh-pins.js enthält Vorlagen-Syntax")
	}
	for _, w := range []string{"pdh.pins.", "localStorage", "rec-pin", "pin-left", "has-pins", "stopPropagation", "pin-docked",
		"data-pin-dock", "PDH_BOOT.pinDefault", "pdhPins", "current", "clear"} {
		if !strings.Contains(js, w) {
			t.Errorf("pdh-pins.js: %q fehlt", w)
		}
	}
	if !strings.Contains(js, "NOPIN = ['overview', 'edit', 'master', 'msgs']") {
		t.Error("Meldungen dürfen keinen Haken bekommen (NOPIN)")
	}
	css := recSrc(t, "web", "static", "ui", "pdh.css")
	for _, w := range []string{".rec-panes.has-pins", ".rec-pin", ".rec-tabs-pin>.rec-tab", ".rec-pin-dock", ".rec-pin-clear"} {
		if !strings.Contains(css, w) {
			t.Errorf("pdh.css: %q fehlt", w)
		}
	}
	if !strings.Contains(recSrc(t, "web", "static", "ui", "pdh-tree.js"), "!wt.querySelector('[data-pins]')") {
		t.Error("pdh-tree.js: Auswahlliste der Reiter muss bei Seiten mit Haken entfallen")
	}
	if !strings.Contains(recSrc(t, "web", "static", "ui", "worktree.css"), ".wt-main .rec-tabs.rec-tabs-pin{display:flex}") {
		t.Error("worktree.css: Reiterleiste mit Haken muss im Baum-Modus sichtbar bleiben")
	}
	fr := recSrc(t, "web", "static", "ui", "pdh-frame.js")
	for _, w := range []string{"'pins-default'", "'pins-clear'", "/account/pin-default"} {
		if !strings.Contains(fr, w) {
			t.Errorf("pdh-frame.js: %q fehlt", w)
		}
	}
	if !strings.Contains(recSrc(t, "web", "templates", "widgets", "frame_shared.gohtml"), `"pinDefault" .PinDefault`) {
		t.Error("pdh-boot ohne pinDefault")
	}
}

func TestPinKeysSanitized(t *testing.T) {
	got := sanitizePinKeys([]string{"docs", "docs", "msgs", "overview", "edit", "master", "", "a b", "x<y", "history", strings.Repeat("z", 30)})
	if strings.Join(got, ",") != "docs,history" {
		t.Errorf("sanitizePinKeys: %v", got)
	}
	var many []string
	for i := 0; i < 40; i++ {
		many = append(many, "t"+strings.Repeat("a", i%5)+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	if n := len(sanitizePinKeys(many)); n > 12 {
		t.Errorf("zu viele Reiter erlaubt: %d", n)
	}
}

func TestPinDefaultPerUser(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	if rec := jsonPost(t, h.PinDefaultSaveWeb, "/account/pin-default", `{"tabs":["docs","links","msgs"]}`, true); rec.Code != http.StatusOK {
		t.Fatalf("speichern: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if p := h.ownAreaPrefs(ctx, "u1"); strings.Join(p.PinDefault, ",") != "docs,links" {
		t.Errorf("gespeichert (ohne Meldungen): %v", p.PinDefault)
	}
	// andere Einstellungen speichern lässt den Standard stehen
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"fav":"tickets"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("Favorit: HTTP %d", rec.Code)
	}
	if p := h.ownAreaPrefs(ctx, "u1"); len(p.PinDefault) != 2 {
		t.Errorf("nach Favorit: %v", p.PinDefault)
	}
	if rec := jsonPost(t, h.PinDefaultSaveWeb, "/account/pin-default", `{"tabs":[]}`, true); rec.Code != http.StatusOK {
		t.Fatalf("löschen: HTTP %d", rec.Code)
	}
	if p := h.ownAreaPrefs(ctx, "u1"); len(p.PinDefault) != 0 {
		t.Errorf("nach Löschen: %v", p.PinDefault)
	}
	if rec := jsonPost(t, h.PinDefaultSaveWeb, "/account/pin-default", `{}`, false); rec.Code != http.StatusUnauthorized {
		t.Errorf("ohne Anmeldung: HTTP %d, will 401", rec.Code)
	}
	if rec := jsonPost(t, h.PinDefaultSaveWeb, "/account/pin-default", `kaputt`, true); rec.Code != http.StatusBadRequest {
		t.Errorf("kaputt: HTTP %d, will 400", rec.Code)
	}
}

// Verschiebbarer Trenner (0.82.343): Skript, Stil und Texte hängen zusammen.
func TestRecPinsSplitter(t *testing.T) {
	js := recSrc(t, "web", "static", "ui", "pdh-pins.js")
	css := recSrc(t, "web", "static", "ui", "pdh.css")
	tpl := recSrc(t, "web", "templates", "widgets", "rec_pins.gohtml")
	for _, s := range []string{"rec-pin-split", "--pin-w", "pdh.pinw", "ArrowLeft", "dblclick"} {
		if !strings.Contains(js, s) {
			t.Errorf("pdh-pins.js: %q fehlt", s)
		}
	}
	if !strings.Contains(css, ".rec-pin-split") || !strings.Contains(css, "var(--pin-w") {
		t.Error("pdh.css: Trenner oder --pin-w fehlt")
	}
	if !strings.Contains(tpl, "data-split-tip=") {
		t.Error("rec_pins.gohtml: Text für den Trenner fehlt")
	}
}
