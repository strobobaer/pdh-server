package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPlanWindowAndTaskState(t *testing.T) {
	d := func(s string) time.Time { v, _ := parseISODay(s); return v }
	from, to := planWindow(d("2026-12-16"), nil)
	if from.Format(msDateLayout) != "2026-12-01" || to.Format(msDateLayout) != "2027-03-01" {
		t.Errorf("leer: %s – %s", from, to)
	}
	from, to = planWindow(d("2026-12-16"), []time.Time{d("2026-10-05"), d("2027-04-20")})
	if from.Format(msDateLayout) != "2026-09-01" || to.Format(msDateLayout) != "2027-07-01" {
		t.Errorf("Spanne: %s – %s", from, to)
	}
	from, to = planWindow(d("2026-12-16"), []time.Time{d("2001-01-01"), d("2099-01-01")})
	if !to.Equal(from.AddDate(0, planMaxMonths, 0)) || from.After(d("2026-12-16")) || to.Before(d("2026-12-16")) {
		t.Errorf("sehr lang: %s – %s", from, to)
	}
	for _, c := range []struct{ status, due, want string }{
		{"resolved", "2026-01-01", "done"}, {"closed", "", "done"}, {"pending", "2026-01-01", "waiting"},
		{"open", "2026-12-15", "overdue"}, {"in_progress", "2026-12-16", "running"}, {"open", "", "open"},
	} {
		if got, _ := planTaskState(c.status, c.due, "2026-12-16"); got != c.want {
			t.Errorf("%s/%s: %s statt %s", c.status, c.due, got, c.want)
		}
	}
}

// Das Erreichtdatum setzen nur der Statusweg (milestones.go, von Hand) und die Datenbankregel
// (Migration 357); die Verknüpfungen schreibt nur project_plan.go.
func TestMilestoneSingleWriter(t *testing.T) {
	files, err := filepath.Glob("../*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	more, _ := filepath.Glob("../modules/*/*.go")
	core, _ := filepath.Glob("../core/*/*.go")
	files = append(append(files, more...), core...)
	reached := regexp.MustCompile(`(?s)(UPDATE\s+project_milestones\s+SET[^` + "`" + `]*reached_date|INSERT INTO project_milestones[^)]*reached_date)`)
	links := regexp.MustCompile(`(INSERT INTO|DELETE FROM|UPDATE)\s+project_milestone_tasks`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(f)
		if reached.Match(b) && name != "milestones.go" {
			t.Errorf("%s schreibt reached_date", f)
		}
		if links.Match(b) && name != "project_plan.go" {
			t.Errorf("%s schreibt project_milestone_tasks", f)
		}
	}
}

const msPlanScript = `
require(process.argv[2]);
const log = [];
const ui = {preview:(id,d)=>log.push('p '+d), restore:(id,d)=>log.push('r '+d), save:(m,d)=>log.push('s '+d), deny:t=>log.push('d '+t)};
const c = globalThis.pdhMsPlanController(ui);
const mark = {id:'a', date:'2027-01-31', url:'/u', from:'2027-01-01', days:100, width:1000};
const no = {id:'b', date:'2027-01-10', url:'', deny:'nein', from:'2027-01-01', days:100, width:1000};
function want(name, got) { const s = log.splice(0).join(','); if (s !== got) { console.log(name + ': ' + s + ' statt ' + got); process.exitCode = 1; } }
c.start(mark, 100); c.move(102); if (c.end() !== false) console.log('Tippen als Ziehen'); want('tippen', '');
c.start(mark, 100); c.move(200); if (c.end() !== true) console.log('Ziehen nicht erkannt'); want('ziehen', 'p 2027-02-10,s 2027-02-10');
c.start(mark, 100); c.move(-5000); c.cancel(); want('abbrechen und Rand', 'p 2027-01-01,r 2027-01-31');
c.start(no, 0); c.move(50); c.end(); want('ohne Recht', 'd nein');
c.key(mark, 'ArrowRight', false); c.key(mark, 'ArrowRight', true); c.key(mark, 'Enter', false); want('Tastatur', 'p 2027-02-01,p 2027-02-08,s 2027-02-08');
c.key(mark, 'ArrowLeft', false); c.key(mark, 'Escape', false); want('Esc', 'p 2027-01-30,r 2027-01-31');
c.key(mark, 'ArrowLeft', false); c.blur('a'); want('Fokus weg', 'p 2027-01-30,r 2027-01-31');
c.key(mark, 'ArrowLeft', false); c.key(mark, 'ArrowRight', false); c.key(mark, 'Enter', false); want('zurück auf alt', 'p 2027-01-30,p 2027-01-31,r 2027-01-31');
if (c.key(mark, 'Enter', false) !== false) console.log('Enter ohne Verschiebung abgefangen');
c.key(no, 'ArrowLeft', false); want('Tastatur ohne Recht', 'd nein');
`

func TestMsPlanScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node fehlt")
	}
	script, err := filepath.Abs("../../web/static/ui/pdh-milestones.js")
	if err != nil {
		t.Fatal(err)
	}
	runner := filepath.Join(t.TempDir(), "run.js")
	if err := os.WriteFile(runner, []byte(msPlanScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, runner, script).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("Zeitplan-Skript: %v\n%s", err, out)
	}
}
