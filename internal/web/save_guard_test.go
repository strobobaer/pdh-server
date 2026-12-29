package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Wächter „Speichern im Menüband“ (0.82.408): Auf den Einstellseiten sendet das Band nur Formulare, die es
// kennt. Jedes POST-Formular mit sichtbarem Feld muss deshalb data-settings-form oder data-settings-watch
// tragen, in einem überwachten Bereich liegen (Liste unten) oder ausdrücklich data-band-action sein
// (Befehl, der nichts speichert). Sonst tut „Speichern“ dort still nichts.
func TestSettingsFormsReachableFromBand(t *testing.T) {
	// Vorlagen, deren Formulare die Seite in einem Bereich mit data-settings-watch zeigt (server_config.gohtml)
	watched := map[string]bool{"cloudflare": true, "ssh_card": true, "cloudflared_card": true, "pgadmin_sso_card": true,
		"unifi": true, "omada": true, "snmp": true, "cache_settings": true, "esppdh_settings": true}
	files := []string{"server_config", "core_settings", "security"}
	for _, w := range []string{"cloudflare", "cloudflared_card", "ssh_card", "pgadmin_sso_card", "dr", "ha", "ha_mirror", "vpn",
		"unifi", "omada", "snmp", "cache_settings", "internet_access"} { // os_update_card: das Häkchen speichert beim Anklicken
		files = append(files, "widgets/"+w)
	}
	form := regexp.MustCompile(`(?s)<form\b.*?</form>`)
	head := regexp.MustCompile(`(?s)^<form\b(?:\{\{.*?\}\}|"[^"]*"|[^>"{])*>`)
	field := regexp.MustCompile(`<(?:input|select|textarea)\b[^<]*`)
	silent := regexp.MustCompile(`type="(hidden|submit|button)"`)
	seen := 0
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", filepath.FromSlash(f)+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		if watched[strings.TrimPrefix(f, "widgets/")] {
			continue
		}
		for _, m := range form.FindAllString(string(raw), -1) {
			h := head.FindString(m)
			if h == "" || !strings.Contains(strings.ToLower(h), `"post"`) && !strings.Contains(h, "hx-post") {
				continue
			}
			visible := false
			for _, in := range field.FindAllString(m, -1) {
				visible = visible || !silent.MatchString(in)
			}
			if !visible {
				continue
			}
			seen++
			if !strings.Contains(h, "data-settings-form") && !strings.Contains(h, "data-settings-watch") && !strings.Contains(h, "data-band-action") {
				t.Errorf("%s: Formular ist über das Menüband nicht speicherbar (data-settings-form, data-settings-watch oder data-band-action fehlt): %s", f, h)
			}
		}
	}
	if seen < 30 {
		t.Fatalf("nur %d Formulare gefunden – Muster passt nicht mehr", seen)
	}
}

// Die Engine wird im neuen Rahmen vor ihren Nutzern geladen, und eine abgebrochene Rückfrage gibt sie frei.
func TestSaveEngineLoaded(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "frame.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	i, j := strings.Index(s, `"pdh-save.js"`), strings.Index(s, `"pdh-std.js"`)
	if i < 0 || j < i {
		t.Fatal("frame.gohtml: pdh-save.js fehlt oder steht nach pdh-std.js")
	}
	if !strings.Contains(uiFile(t, "pdh-dialog.js"), "pdh:confirm-cancel") {
		t.Error("pdh-dialog.js meldet eine abgebrochene Rückfrage nicht")
	}
}

// Kein Baum stellt „Speichern“ dauerhaft grau, nur weil ein Formular eigene Knöpfe hat.
func TestStdSaveNeverGreyForForms(t *testing.T) {
	b := &BaseData{Lang: "de"}
	for _, why := range stdSaveElsewhere {
		std := defaultStd(b, tplListe)
		std.Item[stdSave] = stdItem{Why: why}
		withStd(b, std, nil)
		if got := std.Item[stdSave]; got.Why != "" || got.Idle == "" {
			t.Errorf("%q: Speichern bleibt grau (%+v)", why, got)
		}
	}
	std := defaultStd(b, tplListe)
	std.Item[stdSave] = stdItem{Why: "Kein Recht."}
	withStd(b, std, nil)
	if std.Item[stdSave].Why != "Kein Recht." {
		t.Error("andere Gründe (Rechte) bleiben")
	}
}
