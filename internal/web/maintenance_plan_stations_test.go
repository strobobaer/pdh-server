package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/maintenance"
)

// Rundgang-Editor: Die Anlage einer Station kommt aus dem Infra-Picker (Baum mit
// Pfad, Anlage oder Anlagenteil) statt aus einer flachen Auswahlliste; vorhandene
// Stationen lassen sich über „Anlage ändern“ umhängen und werden weiter über
// checklists[].infrastructure_id gespeichert.
func TestRoundEditorStationPicker(t *testing.T) {
	tmpl := loadTestTemplates(t)
	plan := &maintenance.MaintenancePlan{ID: "p1", Name: "Schichtrundgang", Active: true, IsRound: true,
		IntervalUnit: "week", IntervalCount: 1, InfrastructureID: "area-1", InfraName: "Halle 2"}
	data := MaintenancePlanPageData{Plan: plan, Templates: "[]", TypeLabels: maintTypeShort, CanEdit: true,
		PlanJSON: `{"id":"p1","checklists":[{"template_id":"tpl-1","infrastructure_id":"st-1","infra_name":"Presse 3"}]}`,
		Infras:   `[{"id":"area-1","name":"Halle 2","parent_id":"","path":"Halle 2"},{"id":"st-1","name":"Presse 3","parent_id":"area-1","path":"Halle 2 › Presse 3"}]`}
	out := renderPage(t, tmpl, "maintenance_plan", data)
	for _, want := range []string{
		// Bereich des Rundgangs bleibt ein Picker
		`data-target="mp-infra"`, `id="mp-infra"`, `value="area-1"`,
		// Station: Picker statt Auswahlliste
		`data-selected-label="mp-add-infra-label"`, `type="hidden" id="mp-add-infra"`, `id="mp-add-infra-label"`, "Anlage oder Anlagenteil der Station",
		// Ändern vorhandener Stationen, Pfad ohne Bereich, Speichern wie bisher
		"function mpEditStation", "function mpChangeStation", "function mpStationPath", `id="mp-edit-note"`,
		"infrastructure_id: c.infrastructure_id",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Rundgang-Editor ohne %q", want)
		}
	}
	for _, gone := range []string{`<select id="mp-add-infra"`, "mpStationOpts"} {
		if strings.Contains(out, gone) {
			t.Errorf("Rundgang-Editor enthält noch die flache Auswahl %q", gone)
		}
	}
	if strings.Count(out, "data-infra-picker") < 2 {
		t.Error("Rundgang-Editor: Bereich und Station brauchen je einen Picker")
	}

	// Wartungsplan (kein Rundgang): nur der Picker „Anlage“, kein Stations-Picker
	plan2 := &maintenance.MaintenancePlan{ID: "p2", Name: "Presse 3", Active: true, IntervalUnit: "month", IntervalCount: 1,
		InfrastructureID: "st-1", InfraName: "Presse 3"}
	out2 := renderPage(t, tmpl, "maintenance_plan", MaintenancePlanPageData{Plan: plan2, PlanJSON: "{}", Templates: "[]", Infras: "[]", TypeLabels: maintTypeShort})
	if !strings.Contains(out2, `data-target="mp-infra"`) || !strings.Contains(out2, `value="st-1"`) {
		t.Error("Wartungsplan: Picker „Anlage“ fehlt oder ist nicht vorbelegt")
	}
	if strings.Contains(out2, `data-selected-label="mp-add-infra-label"`) {
		t.Error("Wartungsplan: Stations-Picker gehört nur in den Rundgang")
	}
}

// Änderungsmodus im Rundgang-Editor: „Station hinzufügen“ ist gesperrt, solange
// eine Station markiert ist (der Baum hält deren Anlage). Scheitert die
// Änderung (Station gibt es schon), bleibt der Modus bestehen und die nächste
// Wahl im Baum ändert weiter die markierte Station.
func TestRoundEditorChangeModeBlocksAdd(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	tmpl := loadTestTemplates(t)
	plan := &maintenance.MaintenancePlan{ID: "p1", Name: "Schichtrundgang", Active: true, IsRound: true,
		IntervalUnit: "week", IntervalCount: 1, InfrastructureID: "area-1", InfraName: "Halle 2"}
	data := MaintenancePlanPageData{Plan: plan, TypeLabels: maintTypeShort, CanEdit: true,
		Templates: `[{"id":"tpl-1","name":"Sichtprüfung","item_count":3}]`,
		PlanJSON:  `{"id":"p1","checklists":[{"template_id":"tpl-1","infrastructure_id":"st-1","infra_name":"Presse 3"},{"template_id":"tpl-1","infrastructure_id":"st-2","infra_name":"Säge"}]}`,
		Infras: `[{"id":"area-1","name":"Halle 2","parent_id":"","path":"Halle 2"},{"id":"st-1","name":"Presse 3","parent_id":"area-1","path":"Halle 2 › Presse 3"},` +
			`{"id":"st-2","name":"Säge","parent_id":"area-1","path":"Halle 2 › Säge"},{"id":"st-3","name":"Bohrer","parent_id":"area-1","path":"Halle 2 › Bohrer"},{"id":"st-4","name":"Fräse","parent_id":"area-1","path":"Halle 2 › Fräse"}]`}
	out := renderPage(t, tmpl, "maintenance_plan", data)
	for _, want := range []string{`id="mp-add-btn"`, `id="mp-add-all"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("Rundgang-Editor ohne %q", want)
		}
	}
	start := strings.Index(out, "const MP_PLAN")
	end := strings.Index(out, "async function mpSave(")
	if start < 0 || end < start {
		t.Fatal("Skript des Rundgang-Editors nicht gefunden")
	}
	harness := `
const els = {};
const mk = id => ({id, value: '', textContent: '', innerHTML: '', hidden: false, disabled: false, handlers: {},
  addEventListener(type, fn){ this.handlers[type] = fn; }, removeAttribute(){}, scrollIntoView(){}});
const document = {getElementById: id => els[id] || (els[id] = mk(id)), querySelector: () => null};
document.getElementById('mp-infra').value = 'area-1';
document.getElementById('mp-add-tpl').value = 'tpl-1';
const fail = m => { console.error(m); process.exit(1); };
` + out[start:end] + `
const $ = id => document.getElementById(id);
const pick = id => { $('mp-add-infra').value = id; $('mp-add-infra').handlers.change({target: $('mp-add-infra')}); };
mpRenderLists();
$('mp-add-tpl').value = 'tpl-1';
if($('mp-add-btn').disabled || !$('mp-edit-note').hidden) fail('ohne Änderungsmodus muss Hinzufügen gehen');
mpEditStation(0);
if(!$('mp-add-btn').disabled || !$('mp-add-all').disabled) fail('Änderungsmodus: Hinzufügen nicht gesperrt');
if($('mp-edit-note').hidden) fail('Änderungsmodus: Hinweis fehlt');
mpAddList();
mpAddAll();
if(mpLists.length !== 2) fail('Änderungsmodus: Station wurde trotzdem hinzugefügt: ' + mpLists.length);
if(mpEdit !== 0) fail('Änderungsmodus nach gesperrtem Hinzufügen verloren');
pick('st-2'); // gibt es schon
if(mpEdit !== 0 || $('mp-edit-note').hidden || !$('mp-add-btn').disabled) fail('fehlgeschlagene Änderung beendet den Modus');
if($('mp-add-infra').value !== 'st-1') fail('Baum nicht auf die Anlage der Station zurückgesetzt: ' + $('mp-add-infra').value);
if(!$('mp-msg').innerHTML.includes('gibt es schon')) fail('Meldung fehlt');
pick('st-3');
if(mpLists[0].infrastructure_id !== 'st-3') fail('nächste Wahl ändert die markierte Station nicht');
if(mpEdit !== -1 || !$('mp-edit-note').hidden || $('mp-add-btn').disabled || $('mp-add-all').disabled) fail('nach der Änderung muss der Modus enden');
$('mp-add-infra').value = 'st-4';
$('mp-add-tpl').value = 'tpl-1';
mpAddList();
if(mpLists.length !== 3 || mpLists[2].infrastructure_id !== 'st-4') fail('Hinzufügen nach dem Modus geht nicht');
`
	f := filepath.Join(t.TempDir(), "mp.js")
	if err := os.WriteFile(f, []byte(harness), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(node, f).CombinedOutput(); err != nil {
		t.Fatalf("Rundgang-Editor Änderungsmodus: %v\n%s", err, b)
	}
}
