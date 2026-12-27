package web

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// Wächter (Entwurf Paket 3, Regel 1): Kein angemeldeter Bereich liest oder schreibt ein
// geheimes Feld, und es gibt kein Werkzeug für beliebige Einstellungen.
var setupSecretRe = regexp.MustCompile(`(?i)pass|kennw|secret|geheim|token|schl(ü|ue)ssel|api_?key|credential|zugangs|dsn|pin$|hash`)

func TestMCPSetupAreasNoSecrets(t *testing.T) {
	want := []string{"checklisten", "wartungsplaene", "kategorien", "ruestgruende", "stillstandsgruende", "ruesttasten", "meldetexte", "fristen", "archivtage",
		"etiketten", "exportvorlagen", "exportzuordnungen", "folien", "leitstaende", "startseite", "schnellstart", "menue",
		"exportverbindungen", "einkaufsbericht", "signaturen", "firma", "erscheinungsbild", "benachrichtigungen"}
	areas := setupAreas()
	if len(areas) != len(want) {
		t.Fatalf("Bereiche: %d statt %d", len(areas), len(want))
	}
	for i, a := range areas {
		if a.Key != want[i] {
			t.Errorf("Bereich %d: %q statt %q", i, a.Key, want[i])
		}
		if a.Label == "" || a.Right == "" || len(a.Fields) == 0 || a.Can == nil || a.Load == nil || a.List == nil {
			t.Errorf("%s: unvollständig angemeldet", a.Key)
		}
		var check func(prefix string, fs []setupField)
		check = func(prefix string, fs []setupField) {
			for _, f := range fs {
				if setupSecretRe.MatchString(f.Key) || setupSecretRe.MatchString(f.Label) {
					t.Errorf("%s: geheimes Feld %s%s", a.Key, prefix, f.Key)
				}
				check(prefix+f.Key+".", f.Items)
			}
		}
		check("", a.Fields)
	}
}

func TestMCPSetupToolsNeedOwnFlag(t *testing.T) {
	seen := 0
	for _, tl := range mcpRegistered() {
		if !strings.HasPrefix(tl.Name, "setup_") {
			continue
		}
		seen++
		if !tl.Setup || tl.Needs == nil {
			t.Errorf("%s: braucht den Haken „Einrichten“ und eigene Rechte", tl.Name)
		}
		if mcpToolTitles[tl.Name] == "" {
			t.Errorf("%s: ohne Titel", tl.Name)
		}
		if (tl.Name == "setup_change" || tl.Name == "setup_propose") != tl.Write {
			t.Errorf("%s: Write = %v", tl.Name, tl.Write)
		}
	}
	if seen != 4 {
		t.Errorf("%d Einrichten-Werkzeuge", seen)
	}
}

func TestMCPSetupValidateValues(t *testing.T) {
	a := setupArea{Fields: []setupField{
		{Key: "name", Type: "text", Max: 5}, {Key: "n", Type: "int", Min: 1, Max: 10}, {Key: "on", Type: "bool"},
		{Key: "art", Type: "enum", Options: []string{"a", "b"}}, {Key: "tag", Type: "date"},
		{Key: "info", Type: "text", ReadOnly: true}, {Key: "go", Type: "bool", Propose: true},
	}}
	ok := map[string]any{"name": "abc", "n": float64(3), "on": true, "art": "a", "tag": "2027-01-02"}
	if err := a.check(ok, false); err != nil {
		t.Errorf("gültig: %v", err)
	}
	for k, v := range map[string]any{"name": "zulang", "n": float64(11), "on": "ja", "art": "c", "tag": "morgen", "info": "x", "go": true, "password": "x"} {
		if err := a.check(map[string]any{k: v}, false); err == nil {
			t.Errorf("%s=%v angenommen", k, v)
		}
	}
	if err := a.check(map[string]any{"go": true}, true); err != nil {
		t.Errorf("Vorschlag: %v", err)
	}
	if err := a.check(map[string]any{"name": "abc"}, true); err == nil {
		t.Error("direktes Feld als Vorschlag angenommen")
	}
}

// Beide neuen Ansichten mit Daten darstellen: der Abschnitt „KI-Änderungen“ steht nur im neuen
// Rahmen und fiele sonst erst im Betrieb auf.
func TestMCPSetupPagesRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	now := time.Now()
	lines := []setupDiffLine{{Label: "Name", Old: "alt", New: "neu"}}
	d := MCPAccessData{BaseData: BaseData{NewFrame: true, Page: "mcp"}, Section: "aenderungen",
		Changes: []setupChangeView{{ID: "c1", AreaLabel: "Kategorie", Title: "Offen", Created: now, Lines: lines},
			{ID: "c2", AreaLabel: "Kategorie", Title: "Erledigt", Created: now, New: true, UndoneAt: &now}}}
	out := renderPage(t, tmpl, "mcp_access", d)
	for _, want := range []string{"/mcp-zugang/aenderung/c1/zuruecknehmen", "Vorher", "alt", "neu", "Erledigt"} {
		if !strings.Contains(out, want) {
			t.Errorf("KI-Änderungen ohne %q", want)
		}
	}
	if strings.Contains(out, "/mcp-zugang/aenderung/c2/") {
		t.Error("Zurückgenommenes lässt sich noch einmal zurücknehmen")
	}
	p := MCPSetupProposalData{BaseData: BaseData{Page: "mcp-proposals"}, Pending: true, CanApply: true,
		P:    &mcpProposalRow{ID: "p1", Summary: "Wartungsplan", OwnerName: "Test", Created: now, Expires: now.Add(time.Hour)},
		Rows: []setupProposalRowView{{Field: "active", Label: "Eingeschaltet", Old: "nein", New: "ja", Allowed: true}}}
	out = renderPage(t, tmpl, "mcp_setup_proposal", p)
	for _, want := range []string{"/ki-vorschlag/p1/einrichten", `name="field" value="active"`, "/ki-vorschlag/p1/verwerfen"} {
		if !strings.Contains(out, want) {
			t.Errorf("Vorschlag ohne %q", want)
		}
	}
}
