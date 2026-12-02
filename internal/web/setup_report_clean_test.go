package web

import (
	"os"
	"strings"
	"testing"

	"pdh/internal/modules/ruesten"
)

// Letzte Runde (Browser): die Auswertung „Ordnung & Sauberkeit“ spricht nicht
// von Rüstzeiten, Rüstdauer und Rüstvorgängen und klappt keine Gründe auf
// (es gibt nur einen); die Rüstzeiten-Auswertung bleibt wie sie war.
func TestSetupReportCleanTexts(t *testing.T) {
	tmpl := loadTestTemplates(t)
	clean := renderPage(t, tmpl, "setup_report", SetupReportData{Art: ruesten.KindClean, PiesJSON: "[]"})
	for _, want := range []string{"keine abgeschlossenen Einträge Ordnung &amp; Sauberkeit erfasst", "Anteil der Anlagen an der Dauer",
		"Keine abgeschlossenen Einträge Ordnung &amp; Sauberkeit", "noReasons: true"} {
		if !strings.Contains(clean, want) {
			t.Errorf("Ordnung & Sauberkeit: %q fehlt", want)
		}
	}
	for _, not := range []string{"Rüstzeiten erfasst", "an der Rüstdauer</h2>", ">Keine abgeschlossenen Rüstzeiten<"} {
		if strings.Contains(clean, not) {
			t.Errorf("Ordnung & Sauberkeit: %q steht noch da", not)
		}
	}
	setup := renderPage(t, tmpl, "setup_report", SetupReportData{Art: ruesten.KindSetup, PiesJSON: "[]"})
	for _, want := range []string{"keine abgeschlossenen Rüstzeiten erfasst", "Anteil der Anlagen an der Rüstdauer", "var PIE_TX = null"} {
		if !strings.Contains(setup, want) {
			t.Errorf("Rüsten: %q fehlt", want)
		}
	}
}

// Das Kreisdiagramm nimmt die Texte aus PIE_TX; ohne (Folie, Rüsten) bleiben
// die der Rüstzeiten, mit noReasons ist nichts antippbar.
func TestPieTextsByKind(t *testing.T) {
	tpl, err := os.ReadFile("../../web/templates/setup_report.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractJSFuncs(t, tpl, "pieGeometry", "pieText", "pieColor", "pieTextColor", "pieLine", "pieBindPick", "drawPie", "drawPieReasons", "drawPieSet")
	check := `
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
const s = { label: 'A', value: 1, count: 1, percent: 100, duration: '5 Min.', reasons: [{ label: 'x', value: 1, count: 1, percent: 100 }] };
`
	body := `var pieSeq = 0;
` + funcs + check + `
eq(pieLine({ label: 'A', percent: 50, count: 1 }), 'A – 50 % – 1 %ONE%', 'eins');
eq(pieLine({ label: 'A', percent: 50, count: 3 }), 'A – 50 % – 3 %MANY%', 'mehrere');
eq(drawPieSet([{ title: 'Alle', slices: [s] }]).children.length, %KIDS%, 'Aufklappen');
if (out.length) { console.error(out.join('\n')); process.exit(1); }
`
	runNode(t, pieHarness+strings.NewReplacer("%ONE%", "Rüstvorgang", "%MANY%", "Rüstvorgänge", "%KIDS%", "3").Replace(body))
	runNode(t, pieHarness+"var PIE_TX = { one: 'Eintrag', many: 'Einträge', noReasons: true };\n"+
		strings.NewReplacer("%ONE%", "Eintrag", "%MANY%", "Einträge", "%KIDS%", "1").Replace(body))
}
