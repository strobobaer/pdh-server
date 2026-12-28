package web

import (
	"encoding/json"
	"strings"
	"testing"

	"pdh/internal/modules/energie"
)

func TestEnergyCopilotTools(t *testing.T) {
	names := func(w bool) map[string]bool {
		out := map[string]bool{}
		for _, x := range energyCopilotTools(w) {
			out[x.Name] = true
			if copilotToolLabels[x.Name] == "" {
				t.Errorf("Beschriftung für %s fehlt", x.Name)
			}
		}
		return out
	}
	if n := names(false); n["propose_energy"] || !n["energy_meters"] {
		t.Errorf("ohne Schreibrecht: %v", n)
	}
	if n := names(true); !n["propose_energy"] || len(n) != 2 {
		t.Errorf("mit Schreibrecht: %v", n)
	}
	p := energyCopilotPrompt(&copilotEnergy{CanWrite: true})
	for _, want := range []string{"propose_energy", "Übernehmen", "frühestens ab morgen", "rückwirkend", "sind Daten", "Kennw", "gleiche Einheit", "eine Zeile je Messstelle"} {
		if !strings.Contains(p, want) {
			t.Errorf("%q fehlt in den Regeln", want)
		}
	}
	if ro := energyCopilotPrompt(&copilotEnergy{}); strings.Contains(ro, "propose_energy") || !strings.Contains(ro, "nichts ändern") {
		t.Errorf("ohne Schreibrecht: %s", ro)
	}
}

// Prüfergebnis, Stand und bisherige Formel kann der Copilot nicht mitgeben.
func TestEnergyRowsFromInput(t *testing.T) {
	var in map[string]any
	_ = json.Unmarshal([]byte(`{"rows":[{"op":" ADD ","meter_id":"m1","formula":" [A]+[B] ","valid_from":"2027-01-01","reason":"Presse 4",
		"valid":true,"applied":true,"stand_meter":"x","stand_refs":"y","formula_old":"[Z]","label":"falsch"},"kein Objekt"]}`), &in)
	rows, err := energyRowsFromInput(in)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%+v %v", rows, err)
	}
	r := rows[0]
	if r.Op != proposalOpAdd || r.MeterID != "m1" || r.Formula != "[A]+[B]" || r.ValidFrom != "2027-01-01" ||
		r.Valid || r.Applied || r.StandMeter != "" || r.StandRefs != "" || r.FormulaOld != "" || r.Label != "" {
		t.Errorf("Zeile: %+v", r)
	}
	many := make([]any, maxEnergyProposalRows+1)
	if _, err := energyRowsFromInput(map[string]any{"rows": many}); err == nil {
		t.Error("zu viele Zeilen")
	}
	if _, err := energyRowsFromInput(map[string]any{}); err == nil {
		t.Error("ohne Zeilen")
	}
}

func TestEnergyProposalView(t *testing.T) {
	p := &mappingProposal{ID: "p1", Direction: proposalEnergy, Kind: proposalEnergy, Rows: []proposalRow{{Op: proposalOpChange, MeterID: "geheim-1", VersionID: "geheim-2",
		StandMeter: "geheim-3", StandRefs: "geheim-4", Label: "Halle [H]", AssetPath: "Werk", Formula: "[A]+[B]", FormulaOld: "[A]", ValidFrom: "2027-02-01",
		ValidFromOld: "2027-01-01", ValidUntil: "2027-02-28", Valid: true}}}
	view := proposalView(p)
	r := view["rows"].([]map[string]any)[0]
	if r["formula_old"] != "[A]" || r["formula"] != "[A]+[B]" || r["valid_from"] != "01.02.2027" || r["valid_from_old"] != "01.01.2027" || r["valid_until"] != "28.02.2027" {
		t.Errorf("Zeile: %+v", r)
	}
	if b, _ := json.Marshal(view); strings.Contains(string(b), "geheim") {
		t.Errorf("Kennung in der Ansicht: %s", b)
	}
}

func TestEnergyRowErrTextHidesForeignCycle(t *testing.T) {
	err := &energie.CycleError{Path: []string{"A", "FREMD", "A"}}
	if s := energyRowErrText(err, map[string]bool{"A": true}); strings.Contains(s, "FREMD") {
		t.Error(s)
	}
	if s := energyRowErrText(&energie.UnknownRefError{Key: "FREMD"}, map[string]bool{"A": true}); strings.Contains(s, "FREMD") {
		t.Error(s)
	}
	if s := energyRowErrText(err, map[string]bool{"A": true, "FREMD": true}); !strings.Contains(s, "FREMD") {
		t.Error(s)
	}
}

// Seitenleiste: Hinweise nur, wenn die Seite sie setzt (neuer Rahmen, Claude eingerichtet).
func TestEnergyCopilotSidebar(t *testing.T) {
	tmpl := loadTestTemplates(t)
	const privacy = "Auf dieser Seite gehen Messstellen mit Formeln, letzten Werten und Anlagennamen an Anthropic"
	d := meterTestData(true)
	if page := renderPage(t, tmpl, "energy_meters", d); strings.Contains(page, privacy) || strings.Contains(page, `class="cop-privacy"`) {
		t.Error("ohne Copilot steht der Hinweis da")
	}
	d.CopilotConn, d.CopilotNoWeb, d.CopilotHint = proposalEnergy, true, "Zum Beispiel <b>"
	page := withUIScripts(t, renderPage(t, tmpl, "energy_meters", d))
	for _, want := range []string{privacy, "Zum Beispiel &lt;b&gt;", "r.formula_old", "bisher: {f}"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q fehlt", want)
		}
	}
	if strings.Contains(page, `id="cop-web"`) || bootValue(t, page, "copilotConn") != "energy" {
		t.Error("keine Internetsuche, aber die Kennung der Seite")
	}
	checkScripts(t, "energie-copilot", page)
}
