package web

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	hxRelAttrRe = regexp.MustCompile(`(?:data-)?hx-(?:disabled-elt|indicator)="\s*(?:find|closest|next|previous)\s[^"]*"`)
	formBlockRe = regexp.MustCompile(`(?s)<form\b[^>]*>.*?</form>`)
)

// formsWithoutTarget: <form>-Blöcke, deren relativer hx-disabled-elt/hx-indicator (find/closest/next/
// previous) ins Leere läuft. htmx 1.9.12 greift dann auf null zu und sendet nichts (W1). Formulare
// werden nicht verschachtelt; „find button“ braucht einen <button> im Formular. Vererbung von einem
// Vorfahren gibt es in den geprüften Bereichen nicht (der Wächter unten prüft das über die Vorlagen).
func formsWithoutTarget(out string) []string {
	var bad []string
	for _, f := range formBlockRe.FindAllString(out, -1) {
		open := f[:strings.Index(f, ">")+1]
		for _, a := range hxRelAttrRe.FindAllString(open, -1) {
			if strings.Contains(a, "button") && !strings.Contains(f, "<button") {
				bad = append(bad, a+" in "+open)
			}
		}
	}
	return bad
}

// Im neuen Rahmen lassen UniFi, Omada, Zertifikate und SNMP-Profil den Knopf „Speichern“ weg (das
// Menüband speichert); dann darf auch kein hx-disabled-elt="find button" am Formular stehen. Im
// klassischen Rahmen bleiben Knopf und Attribut zusammen.
func TestSettingsFormsNoDanglingHxSelector(t *testing.T) {
	tmpl := loadTestTemplates(t)
	for _, nf := range []bool{true, false} {
		cases := map[string]any{
			"unifi-panel": unifiTab{Can: true, NewFrame: nf},
			"omada-panel": omadaTab{Can: true, NewFrame: nf},
			"snmp-panel": snmpTab{Can: true, NewFrame: nf,
				Profiles: []snmpProfileRow{{SNMPProfile: SNMPProfile{ID: "p1", Name: "Drucker"}}}},
			"cert-panel": certPanel{CanManage: true, NewFrame: nf},
		}
		for name, data := range cases {
			var buf bytes.Buffer
			if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
				t.Fatalf("%s (neu=%v): %v", name, nf, err)
			}
			out := buf.String()
			for _, b := range formsWithoutTarget(out) {
				t.Errorf("%s (neuer Rahmen %v): %s", name, nf, b)
			}
			if !nf && !strings.Contains(out, `hx-disabled-elt="find button"`) {
				t.Errorf("%s klassisch: hx-disabled-elt am Formular fehlt", name)
			}
			if nf && !strings.Contains(out, "data-settings-form=") {
				t.Errorf("%s neuer Rahmen: kein Einstellformular gerendert", name)
			}
		}
	}
}

// Statisch über alle Vorlagen: eine Zeile mit hx-disabled-elt="find button…" an einem <form>, dessen
// Knopf nur unter {{if not .NewFrame}} steht, ist verboten – der Attributwert muss dann ebenfalls
// unter derselben Bedingung stehen. Gemessen wird: Formular-Öffnungs-Tag mit data-settings-form
// (= Einstellformular ohne eigenen Knopf im neuen Rahmen) darf kein unbedingtes find-button tragen.
func TestSettingsFormTemplatesConditionalDisabledElt(t *testing.T) {
	files := templateFilesForTest(t)
	unconditional := regexp.MustCompile(`<form\b[^>]*data-settings-form=[^>]*>`)
	for path, src := range files {
		for _, m := range unconditional.FindAllString(src, -1) {
			stripped := regexp.MustCompile(`\{\{if not \$?\.NewFrame\}\}[^{]*\{\{end\}\}`).ReplaceAllString(m, "")
			if hxRelAttrRe.MatchString(stripped) {
				t.Errorf("%s: Einstellformular mit unbedingtem relativem hx-disabled-elt: %s", path, m)
			}
		}
	}
}

func templateFilesForTest(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	root := filepath.Join("..", "..", "web", "templates")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".gohtml") {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
