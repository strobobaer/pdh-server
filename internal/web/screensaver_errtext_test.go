package web

import (
	"os"
	"strings"
	"testing"
)

// G8 (Codex F1): Der Satz einer Ablehnung aus der Kopfzeile X-PDH-Error geht durch pdhT – der Hinweis „Grafana-Folien
// zeigt der Bildschirmschoner nicht“ (409 beim Freigeben) erscheint in der Sprache der Oberfläche. pdhT kennt ihn aus
// dem Teil "t" von pdh-boot (frame_shared.gohtml; Übersetzungen in web/i18n/*.json).
func TestRefusalTextIsTranslated(t *testing.T) {
	app := uiFile(t, "pdh-app.js")
	from, to := strings.Index(app, "function pdhErrText("), strings.Index(app, "// pdhLoggedOut")
	if from < 0 || to < from {
		t.Fatal("pdhErrText nicht in pdh-app.js")
	}
	const key = "Grafana-Folien zeigt der Bildschirmschoner nicht."
	runNode(t, `const window = { pdhT: s => (s === `+jsLit(key)+` ? 'The screen saver does not show Grafana slides.' : s) };
`+app[from:to]+`
const got = pdhErrText(409, 'text/plain', '', encodeURIComponent(`+jsLit(key)+`));
if (got !== 'The screen saver does not show Grafana slides.') console.log('Ablehnung nicht übersetzt: ' + got);`)
	shared, err := os.ReadFile("../../web/templates/widgets/frame_shared.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shared), `"`+key+`" (t "`+key+`")`) {
		t.Errorf("Eintrag %q fehlt im Teil \"t\" von pdh-boot", key)
	}
	for _, lang := range []string{"en", "ro", "tr", "mk"} {
		b, err := os.ReadFile("../../web/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"`+key+`"`) {
			t.Errorf("Übersetzung %s fehlt für %q", lang, key)
		}
	}
}
