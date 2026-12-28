package web

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// Wartungsplan speichern: Auch wenn pdh-assignees.js nicht geladen wurde, bleiben die Zuständigen, die
// der Server in die versteckte Auswahl geschrieben hat.
func TestPlanSaveKeepsPeopleWithoutScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	b, err := os.ReadFile("../../web/templates/maintenance_plan.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?s)function mpPeople\(\)\{.*?\n\}`).FindString(strings.ReplaceAll(string(b), "\r", ""))
	if fn == "" {
		t.Fatal("mpPeople nicht gefunden")
	}
	js := fn + `
const opts = [{value: 'a'}, {value: 'b'}];
const box = {querySelector: () => ({options: opts}), querySelectorAll: () => opts};
let single = null;
const doc = {querySelector: () => single ? null : box, getElementById: () => single};
globalThis.document = doc;
const out = [];
globalThis.window = {};
out.push(JSON.stringify(mpPeople()));
globalThis.window = {pdhAssignees: {get: () => ['b', 'c']}};
out.push(JSON.stringify(mpPeople()));
single = {value: 'x'};
out.push(JSON.stringify(mpPeople()));
console.log(out.join('\n'));`
	got, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	want := `{"assigned_to":"a","assignees":["a","b"]}
{"assigned_to":"b","assignees":["b","c"]}
{"assigned_to":"x"}`
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("mpPeople:\n%s\nerwartet:\n%s", got, want)
	}
}
