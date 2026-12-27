package web

import (
	"regexp"
	"strings"
	"testing"
)

// Vorgangs-Detailseiten haben „Speichern“ im Menüband (recSaveItems, ohne Standardgruppe). Dort sendet es nur
// ausdrücklich markierte Formulare (data-band-save) und die Zeilen .rec-edit – nie eines, das beendet, bucht,
// anlegt oder löscht (sonst beendete „Speichern“ die laufende Rüstzeit).
func TestRibbonSaveHasForm(t *testing.T) {
	re := regexp.MustCompile(`(?s)<form\b(?:\{\{[^}]*\}\}|[^>{])*>`)
	for page, files := range map[string][]string{"fault": {"fault_detail.gohtml"}, "ticket": {"ticket_detail.gohtml"},
		"task": {"task_detail.gohtml"}, "maintenance": {"maintenance_detail.gohtml"}, "setup": {"setup_detail.gohtml", "widgets/setup_form.gohtml"}} {
		ok := false
		for _, f := range files {
			src := readTemplate(t, f)
			ok = ok || strings.Contains(src, `class="rec-edit"`)
			for _, form := range re.FindAllString(src, -1) {
				if !strings.Contains(form, "data-band-save") {
					continue
				}
				ok = true
				for _, never := range []string{"finish", "delete", "/end", "/start", "/parties", "/period", "time", "feed", "chat", "reopen"} {
					if strings.Contains(strings.ToLower(form), never) {
						t.Errorf("%s: dieses Formular darf „Speichern“ nicht senden: %s", f, form)
					}
				}
			}
		}
		if !ok {
			t.Errorf("%s: „Speichern“ im Menüband ohne passendes Formular", page)
		}
	}
	if js := uiFile(t, "pdh-std.js"); !strings.Contains(js, "!group() && !f.hasAttribute('data-band-save')") {
		t.Error("pdh-std.js: ohne Standardgruppe nur markierte Formulare senden")
	}
}

// Einstellseiten: „Speichern“ im Menüband sendet nur markierte Formulare. Jedes Formular mit eigenem
// Speichern-Knopf braucht die Markierung (Cloudflare-Tunnel und Syslog meldeten „Keine Änderungen zu speichern“).
func TestSettingsSaveFormsAreMarked(t *testing.T) {
	re := regexp.MustCompile(`(?s)(<form\b(?:\{\{[^}]*\}\}|[^>{])*>)(.*?)</form>`)
	btn := regexp.MustCompile(`(?s)<button[^>]*type="submit".*?</button>`)
	for _, f := range []string{"server_config.gohtml", "core_settings.gohtml", "widgets/syslog.gohtml", "widgets/cloudflare.gohtml",
		"widgets/unifi.gohtml", "widgets/omada.gohtml", "widgets/vpn.gohtml", "widgets/dr.gohtml", "widgets/ha.gohtml", "widgets/ha_mirror.gohtml"} {
		for _, m := range re.FindAllStringSubmatch(readTemplate(t, f), -1) {
			tag := m[1]
			// Ausnahme: die Verschlüsselung der Domain behält bewusst nur ihren Knopf (TestSettingsCloudflareFragments)
			if strings.Contains(tag, "data-settings-") || strings.Contains(tag, "data-band-action") || strings.Contains(tag, "/cloudflare/zone") {
				continue
			}
			for _, b := range btn.FindAllString(m[2], -1) {
				if strings.Contains(b, "peichern") {
					t.Errorf("%s: Formular ohne data-settings-form: %.110s", f, tag)
				}
			}
		}
	}
}
