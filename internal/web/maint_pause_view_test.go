package web

import (
	"strings"
	"testing"

	"pdh/internal/modules/maintenance"
)

func TestMaintPauseText(t *testing.T) {
	p := maintenance.PauseInfo{Paused: true, By: "Max", Note: "geheim", StationNo: 1, StationCount: 2}
	if got := maintPauseText("de", p); got != "unterbrochen · Station 1/2" {
		t.Error(got)
	}
	p.Auto, p.StationNo = true, 0
	if got := maintPauseText("de", p); got != "unterbrochen (automatisch)" {
		t.Error(got)
	}
}

// „Unterbrechen“ im Menüband: nur an offenen Wartungen mit Checkliste, ohne eigenen Abschnitt grau.
func TestRibbonPauseGrey(t *testing.T) {
	in := func(kind string) workRecInput {
		all := func(string) bool { return true }
		return workRecInput{Kind: workKinds[kind], ID: "m1", Open: true, Lang: "de", BookOK: true, HasChecklist: true, Can: all, Anywhere: all}
	}
	a := buildWorkRecActs(in("maintenance"))
	if a.Pause.OK || a.Pause.Why != "Du hast an diesem Auftrag noch nichts erfasst." {
		t.Errorf("ohne Abschnitt: %+v", a.Pause)
	}
	x := in("maintenance")
	x.OwnSession = true
	if a = buildWorkRecActs(x); !a.Pause.OK || a.Pause.Arg != "maintenance:m1" {
		t.Errorf("mit Abschnitt: %+v", a.Pause)
	}
	b := &BaseData{Lang: "de", NewFrame: true}
	find := func(a workRecActs) *ribbonItem {
		for _, it := range workEditItems(b, workKinds["maintenance"], "m1", &a, func(it ribbonItem, x workAct) ribbonItem { it.Why = x.Why; return it }) {
			if it.Key == "rec-pause" {
				return &it
			}
		}
		return nil
	}
	if it := find(a); it == nil || it.Action != "rec-pause" || it.Arg != "maintenance:m1" || it.Why != "" {
		t.Errorf("Taste: %+v", it)
	}
	x.Archived = true
	if a = buildWorkRecActs(x); a.Pause.OK || !strings.Contains(a.Pause.Why, "Archiviert") {
		t.Errorf("archiviert: %+v", a.Pause)
	}
	x = in("maintenance")
	x.Can, x.Anywhere, x.OwnSession = nil, nil, true
	if a = buildWorkRecActs(x); a.Pause.OK || !strings.Contains(a.Pause.Why, "Recht") {
		t.Errorf("ohne Recht: %+v", a.Pause)
	}
	for name, x := range map[string]workRecInput{"Störung": in("fault"), "ohne Checkliste": {Kind: workKinds["maintenance"], ID: "m1", Open: true}, "erledigt": {Kind: workKinds["maintenance"], ID: "m1", HasChecklist: true}} {
		if a := buildWorkRecActs(x); a.Pause != (workAct{}) || find(a) != nil {
			t.Errorf("%s hat kein „Unterbrechen“: %+v", name, a.Pause)
		}
	}
}
