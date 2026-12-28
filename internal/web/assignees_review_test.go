package web

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/assignees"
	"pdh/internal/modules/maintenance"
)

// visitDialogScript: das Skript der ganzen Kalenderseite, mit nachgebautem Fenster in node ausgeführt.
func visitDialogScript(t *testing.T, page, checks string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	i := strings.Index(page, "window.pdhCalInit = function")
	if i < 0 {
		t.Fatal("Seite ohne pdhCalInit")
	}
	js := page[i : i+strings.Index(page[i:], "</script>")]
	script := `
var window = {}, sent = null;
function pdhGridDrag() { return { setCopy: function () {} }; }
async function pdhGridPost(url, body) { sent = JSON.parse(JSON.stringify(body)); return true; }
function Option(text, value) { this.value = value; }
function sel(opts) { var v = opts[0]; return { dataset: {}, add: function (o) { opts.push(o.value); }, get options() { return opts.map(function (_, i) { return { remove: function () { opts.splice(i, 1); } }; }); }, get value() { return v; }, set value(x) { v = opts.indexOf(x) < 0 ? '' : x; } }; }
var names = { textContent: '' };
var parts = { more: { hidden: true, querySelector: function () { return names; } }, title: {}, msg: {}, plan: { setAttribute: function () {} } };
function btn(act) { return { act: act, addEventListener: function (_, fn) { this.click = fn; } }; }
var staff = btn('staff'), reset = btn('reset');
var person = sel(['', '-', 'anna', 'bert']), group = sel(['', 'g1', 'g2']);
var dlg = { dataset: { base: '/v/' }, showModal: function () {}, close: function () {}, querySelectorAll: function () { return [staff, reset]; },
  querySelector: function (s) {
    if (s === '#cal-visit-user') return person;
    if (s === '#cal-visit-group') return group;
    if (s.indexOf('data-act="staff"') > 0) return staff;
    if (s.indexOf('data-act="reset"') > 0) return reset;
    return parts[s.replace(/.*data-f="(\w+)".*/, '$1')] || null;
  } };
var gridClick, grid = { addEventListener: function (_, fn) { gridClick = fn; } };
var box = { querySelector: function (s) { return s === '.cal-grid' ? grid : s === '#cal-visit-dlg' ? dlg : null; } };
function open(data) { data.id = 'v1'; gridClick({ preventDefault: function () {}, target: { closest: function () { return { dataset: data }; } } }); }
async function save() { sent = null; await staff.click(); return JSON.stringify(sent); }
function want(got, exp, what) { if (got !== exp) throw new Error(what + ': ' + got + ' statt ' + exp); }
` + js + `
window.pdhCalInit(box);
(async function () {
` + checks + `
})().catch(function (e) { console.error(e.message); process.exit(1); });
`
	p := filepath.Join(t.TempDir(), "visit.js")
	if err := os.WriteFile(p, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, p).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// calendarPage: die ganze Kalenderseite (klassisch oder neuer Rahmen).
func calendarPage(t *testing.T, newFrame bool) string {
	d := CalendarData{BaseData: BaseData{NewFrame: newFrame}, Show: map[string]bool{}, Counts: map[string]int{}}
	return renderArea5bContent(t, "calendar", d)
}

// W1: Wer im Fenster „niemand“ wählt, entfernt alle Zuständigen – der Hinweis auf die weiteren steht in
// beiden Rahmen und im Leitstand.
func TestVisitDialogNamesOthers(t *testing.T) {
	for _, newFrame := range []bool{true, false} {
		page := calendarPage(t, newFrame)
		if !strings.Contains(page, `data-f="more"`) || !strings.Contains(page, "„niemand“ entfernt alle") {
			t.Errorf("NewFrame=%v: Hinweis „Weitere Zuständige“ fehlt im Fenster", newFrame)
		}
		visitDialogScript(t, page, `
open({ assignee: 'anna', more: 'Bea Zweit, Cem Dritt' });
want(String(parts.more.hidden), 'false', 'Hinweis verborgen');
want(names.textContent, 'Bea Zweit, Cem Dritt', 'Namen');
open({ assignee: 'anna' });
want(String(parts.more.hidden), 'true', 'Hinweis ohne weitere sichtbar');`)
	}
	// Leitstand: dieselben Bausteine
	var b bytes.Buffer
	if err := loadTestTemplates(t).ExecuteTemplate(&b, "calendar-js", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "more.hidden") {
		t.Error("Skript des Leitstands setzt den Hinweis nicht")
	}
}

// W2: „unverändert“ und „niemand“ sind verschieden; nur was geändert wurde, geht an den Server.
func TestVisitDialogSendsOnlyChanges(t *testing.T) {
	page := calendarPage(t, true)
	if !strings.Contains(page, `<option value="">– unverändert –</option><option value="-">– niemand –</option>`) {
		t.Error("Auswahl trennt „unverändert“ und „niemand“ nicht")
	}
	visitDialogScript(t, page, `
open({ assignee: 'weg', group: 'g1' });            // Hauptperson inaktiv, steht nicht zur Wahl
want(await save(), '{}', 'inaktive Hauptperson, nur Speichern');
group.value = 'g2';
want(await save(), '{"group_id":"g2"}', 'nur die Gruppe');
open({ assignee: 'anna', group: 'g1' });
want(await save(), '{}', 'nichts geändert');
group.value = '';
want(await save(), '{"group_id":""}', 'Gruppe entfernt');
open({ assignee: 'anna', group: 'g1' });
open({ assignee: 'anna', group: 'alt' });            // Gruppe steht nicht mehr zur Wahl
want(await save(), '{}', 'alte Gruppe, nur Speichern');
group.value = '';
want(await save(), '{"group_id":""}', 'alte Gruppe entfernt');
open({ assignee: 'anna', group: 'g1' });
group.value = 'alt';
want(group.value, '', 'alte Gruppe bleibt nicht in der Liste');
open({ assignee: 'anna', group: 'g1' });
person.value = '-';
want(await save(), '{"assigned_to":"-"}', 'niemand');
person.value = 'bert';
want(await save(), '{"assigned_to":"bert"}', 'andere Person');
open({});
want(person.value, '-', 'ohne Zuständige');
want(await save(), '{}', 'ohne Zuständige, nur Speichern');`)
}

// K2: Gäste am Leitstand sehen am Termin keine Namen.
func TestVisitChipGuestNoNames(t *testing.T) {
	v := maintenance.Visit{PlanName: "Pumpe", InfraName: "Halle", Assignees: []assignees.Person{{ID: "a", Name: "Anna Eins"}, {ID: "b", Name: "Bea Zwei"}}}
	if ch := calVisitChip(v, true); strings.Contains(ch.Tip+ch.More, "Anna") || strings.Contains(ch.Tip+ch.More, "Bea") {
		t.Errorf("Gast sieht Namen: %q %q", ch.Tip, ch.More)
	}
	if ch := calVisitChip(v, false); !strings.Contains(ch.Tip, "Bea Zwei") || ch.More != "Bea Zwei" {
		t.Errorf("angemeldet ohne Namen: %q %q", ch.Tip, ch.More)
	}
}
