package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPrioritySymbolsDistinct(t *testing.T) {
	seen := map[string]string{}
	for _, p := range []string{"critical", "high", "medium", "low"} {
		s := prioritySymbol("de", p)
		if s.Icon == "" || s.Label == "" {
			t.Errorf("%s: Symbol oder Text fehlt: %+v", p, s)
		}
		if s.Tone != "err" && s.Tone != "warn" && s.Tone != "muted" {
			t.Errorf("%s: Ton %q nicht aus {err, warn, muted}", p, s.Tone)
		}
		if other, dup := seen[s.Icon]; dup {
			t.Errorf("%s und %s teilen das Symbol %s", p, other, s.Icon)
		}
		seen[s.Icon] = p
	}
	if len(seen) != 4 {
		t.Errorf("%d verschiedene Symbole, erwartet 4", len(seen))
	}
	if got := prioritySymbol("de", "high").Label; got != "Priorität: Hoch" {
		t.Errorf("Text %q", got)
	}
	for _, p := range []string{"", "urgent", "HIGH"} {
		if s := prioritySymbol("de", p); s != (symbol{}) {
			t.Errorf("%q: erwartet leeres Symbol, bekam %+v", p, s)
		}
	}
}

var openedKindRe = regexp.MustCompile(`{ re: .*kind: '([a-z_]+)'`)

func TestRecordKindDefsComplete(t *testing.T) {
	defs := map[string]recordKindDef{}
	for _, d := range recordKindDefs {
		defs[d.Module] = d
		if iconDefault(d.IconKey) == "" {
			t.Errorf("%s: IconKey %s steht nicht im Register", d.Module, d.IconKey)
		}
	}
	for key, k := range workKinds {
		if _, ok := defs[k.Module]; !ok {
			t.Errorf("workKinds[%s]: Modul %s fehlt in recordKindDefs", key, k.Module)
		}
	}
	for _, m := range infraRecordKinds {
		if _, ok := defs[m]; !ok {
			t.Errorf("infraRecordKinds: %s fehlt in recordKindDefs", m)
		}
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-frame.js"))
	if err != nil {
		t.Fatal(err)
	}
	opened := openedKindRe.FindAllStringSubmatch(string(b), -1)
	if len(opened) < 7 {
		t.Fatalf("OPENED_KINDS: nur %d Arten gefunden", len(opened))
	}
	for _, m := range opened {
		if _, ok := defs[m[1]]; !ok {
			t.Errorf("OPENED_KINDS: Art %s steht nicht in recordKindDefs", m[1])
		}
	}
	for _, d := range recordKindDefs {
		if got := kindSymbol("de", d.Module, "", true).Icon; got != recordIcon(d.Module) {
			t.Errorf("%s: kindSymbol %q, recordIcon %q", d.Module, got, recordIcon(d.Module))
		}
	}
}

func TestKindSymbolTone(t *testing.T) {
	cases := []struct {
		module, prio string
		open         bool
		tone         string
	}{
		{"fault", "high", true, "err"},
		{"fault", "critical", true, "err"},
		{"ticket", "medium", true, "warn"},
		{"ticket", "low", true, "muted"},
		{"fault", "high", false, "muted"},
		{"setup", "high", true, "muted"},
		{"setup", "", true, "muted"},
		{"downtime", "high", true, "muted"},
	}
	for _, c := range cases {
		if got := kindSymbol("de", c.module, c.prio, c.open).Tone; got != c.tone {
			t.Errorf("%s/%s/offen=%v: Ton %q, erwartet %q", c.module, c.prio, c.open, got, c.tone)
		}
	}
	if got := kindSymbol("de", "fault", "high", true).Label; got != "Störung, Priorität: Hoch" {
		t.Errorf("Text %q", got)
	}
}

func TestSingleKindSymbol(t *testing.T) {
	s := singleKindSymbol("de", "fault", "critical")
	if s.Icon != "ti-alert-octagon" || s.Tone != "err" {
		t.Errorf("Störung kritisch: %+v", s)
	}
	r := singleKindSymbol("de", "setup", "")
	if r.Icon != recordIcon("setup") || r.Tone != "muted" {
		t.Errorf("Rüstzeit: %+v", r)
	}
}

func TestStatusToneCoversWorkStatuses(t *testing.T) {
	want := map[string]string{
		"open": "", "detected": "", "analyzing": "accent", "in_progress": "accent", "pending": "warn",
		"running": "accent", "fault": "err", "resolved": "ok", "closed": "ok", "done": "ok", "completed": "ok",
	}
	for st, tone := range want {
		if got := statusTone(st); got != tone {
			t.Errorf("statusTone(%q) = %q, erwartet %q", st, got, tone)
		}
	}
	for key, k := range workKinds {
		var all []string
		all = append(all, k.OpenStatuses...)
		all = append(all, k.DoneStatuses...)
		for _, f := range k.Flow {
			all = append(all, f.Key)
		}
		for _, st := range all {
			if _, ok := want[st]; !ok {
				t.Errorf("workKinds[%s]: Status %q hat keinen Eintrag in diesem Test", key, st)
			}
		}
	}
	if statusTone("unbekannt") != "" {
		t.Error("unbekannter Status muss neutral sein")
	}
}

func TestNodeTier(t *testing.T) {
	for _, c := range []struct {
		group, typ string
		want       int
	}{
		{"infra", "building", 1}, {"infra", "line", 1}, {"infra", "plant", 2}, {"infra", "drying_chamber", 2}, {"infra", "device", 0},
		{"infra", "group", 1}, {"infra", "vehicle", 2}, {"infra", "hose", 0}, {"infra", "building_part", 1}, {"infra", "building_system", 2},
		{"storage", "lagerort", 1}, {"storage", "regal", 2}, {"storage", "fach", 0}, {"storage", "platz", 0}, {"infra", "", 0},
	} {
		if got := nodeTier(c.group, c.typ); got != c.want {
			t.Errorf("nodeTier(%s, %s) = %d, erwartet %d", c.group, c.typ, got, c.want)
		}
	}
}

func TestIconRegisterHasPriorityAndDowntime(t *testing.T) {
	var keys []string
	for _, g := range iconGroups() {
		for _, it := range g.Items {
			keys = append(keys, g.Key+":"+it.Key)
		}
	}
	all := strings.Join(keys, " ")
	for _, k := range []string{"priority:priority.critical", "priority:priority.high", "priority:priority.medium", "priority:priority.low", "record:record.downtime"} {
		if !strings.Contains(all, k) {
			t.Errorf("Register ohne %s", k)
		}
	}
}

// Die Seite /admin/icons zeigt die neuen Gruppen und Schlüssel.
func TestIconsPageShowsPriorityGroup(t *testing.T) {
	var groups []iconRowGroup
	for _, g := range iconGroups() {
		rg := iconRowGroup{Key: g.Key, Label: g.Label}
		for _, it := range g.Items {
			rg.Rows = append(rg.Rows, iconRow{iconDef: it, Current: iconClass(it.Key)})
		}
		groups = append(groups, rg)
	}
	out := renderPage(t, loadTestTemplates(t), "icons", IconsPageData{Groups: groups})
	for _, want := range []string{"Prioritäten", `name="icon.priority.critical"`, `name="icon.priority.low"`, `name="icon.record.downtime"`, "Stillstand"} {
		if !strings.Contains(out, want) {
			t.Errorf("Symbol-Seite ohne %q", want)
		}
	}
}
