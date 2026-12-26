package web

import (
	"regexp"
	"strings"
	"testing"
)

// Vorgangs-Detailseiten haben „Speichern“ im Menüband (recSaveItems, ohne Standardgruppe): jede braucht ein Formular,
// das diese Taste erfasst (POST bzw. hx-post ohne data-band-action oder Zeilen .rec-edit), und pdh-std.js darf dafür
// nicht die Standardgruppe verlangen (Wartung meldete sonst „Keine Änderung zu speichern“).
func TestRibbonSaveHasForm(t *testing.T) {
	re := regexp.MustCompile(`<form[^>]*(hx-post=|method="(post|POST)")[^>]*>`)
	for _, f := range []string{"fault_detail.gohtml", "ticket_detail.gohtml", "task_detail.gohtml", "maintenance_detail.gohtml"} {
		src := readTemplate(t, f)
		ok := strings.Contains(src, `class="rec-edit"`)
		for _, form := range re.FindAllString(src, -1) {
			ok = ok || !strings.Contains(form, "data-band-action")
		}
		if !ok {
			t.Errorf("%s: „Speichern“ im Menüband ohne passendes Formular", f)
		}
	}
	if js := uiFile(t, "pdh-std.js"); !strings.Contains(js, "!saveKey()") {
		t.Error("pdh-std.js: Formulare müssen auch ohne Standardgruppe erfasst werden")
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
