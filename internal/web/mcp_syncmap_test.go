package web

import (
	"errors"
	"testing"
)

// Auswahl auf der Seite „KI-Vorschlag“ (syncMapPlan.check und choose) ohne Datenbank.

func kizuPlan() *syncMapPlan {
	return &syncMapPlan{
		Assets: []syncPlanAsset{
			{Idx: 0, ParentID: "h"},              // Linie
			{Idx: 1, ParentNew: 1},               // Modul unter der Linie
			{Idx: 2, ParentID: "h", Why: "nein"}, // nicht erlaubt
			{Idx: 3, ParentID: "h", ExistsID: "x"},
		},
		Entries: []syncPlanEntry{
			{Idx: 0, Asset: 1, Stand: "s0"},
			{Idx: 1, Asset: 2, Stand: "s1"},
			{Idx: 2, Asset: 3, Stand: "s2", Why: "nein"},
			{Idx: 3, Asset: 4, Target: "x", Stand: "s3", Changed: true},
			{Idx: 4, Target: "y", Old: "y", Stand: "s4", Done: true},
			{Idx: 5, Target: "y", Stand: "s5"},
		},
	}
}

func kizuSel(assets, entries []int) *syncMapSel {
	sel := &syncMapSel{Assets: map[int]bool{}, Entries: map[int]bool{}, Stand: map[int]string{}}
	for _, i := range assets {
		sel.Assets[i] = true
	}
	for _, i := range entries {
		sel.Entries[i] = true
		sel.Stand[i] = "s" + string(rune('0'+i))
	}
	return sel
}

func TestSyncMapChoose(t *testing.T) {
	for _, c := range []struct {
		name            string
		assets, entries []int
		todo, dropped   int
		err             error
	}{
		{"alles Erlaubte", []int{0, 1, 3}, []int{0, 1, 3, 5}, 4, 0, nil},
		{"Linie abgewählt", []int{1}, []int{0, 1, 5}, 1, 2, nil},
		{"nur Anlage", []int{0}, nil, 0, 0, nil},
		{"schon so zugeordnet", []int{0}, []int{4}, 0, 0, nil},
		{"nicht erlaubte Anlage", []int{0, 2}, []int{0}, 0, 0, errSyncMapForbidden},
		{"nicht erlaubte Nummer", []int{0}, []int{2}, 0, 0, errSyncMapForbidden},
		{"Platz gibt es nicht", []int{9}, []int{5}, 0, 0, errSyncMapForbidden},
		{"Nummer gibt es nicht", nil, []int{9}, 0, 0, errSyncMapForbidden},
		{"nichts", nil, nil, 0, 0, errSyncMapNothing},
		{"nur Vorhandenes", []int{3}, []int{4}, 0, 0, errSyncMapNothing},
		{"nur Entfallenes", nil, []int{0}, 0, 0, errSyncMapNothing},
	} {
		_, todo, dropped, err := kizuPlan().choose(kizuSel(c.assets, c.entries))
		if !errors.Is(err, c.err) || len(todo) != c.todo || dropped != c.dropped {
			t.Errorf("%s: %v, %d entfallen, %v", c.name, todo, dropped, err)
		}
	}
	// anderer Stand: nur an gewählten Nummern ein Konflikt
	sel := kizuSel([]int{0}, []int{0, 5})
	sel.Stand[5] = "alt"
	if _, _, _, err := kizuPlan().choose(sel); !errors.Is(err, errSyncMapConflict) {
		t.Errorf("Konflikt: %v", err)
	}
}

// Eine Anlage, die es schon gibt, braucht ihren Elternknoten im Vorschlag nicht mehr – auch
// wenn der nicht wählbar ist (fehlendes Recht) und deshalb nicht mitkommt.
func TestSyncMapChooseExistingChild(t *testing.T) {
	pl := &syncMapPlan{
		Assets:  []syncPlanAsset{{Idx: 0, ParentID: "h", ExistsID: "x", Why: "nein"}, {Idx: 1, ParentNew: 1, ParentID: "x", ExistsID: "y"}},
		Entries: []syncPlanEntry{{Idx: 0, Asset: 2, Target: "y", Stand: "s0"}},
	}
	use, todo, dropped, err := pl.choose(kizuSel([]int{1}, []int{0}))
	if err != nil || len(todo) != 1 || dropped != 0 || !use[1] {
		t.Errorf("%v %v %d %v", use, todo, dropped, err)
	}
	// neu unter einem abgewählten neuen Elternknoten entfällt weiter
	if _, _, dropped, _ = kizuPlan().choose(kizuSel([]int{1}, []int{1, 5})); dropped != 1 {
		t.Errorf("entfallen: %d", dropped)
	}
}

func TestSyncMapCheck(t *testing.T) {
	pl := kizuPlan()
	pl.check(nil)
	if !pl.Entries[0].Checked || !pl.Entries[1].Checked || pl.Entries[2].Checked || pl.Entries[3].Checked || pl.Entries[4].Checked || !pl.Entries[5].Checked {
		t.Errorf("Nummern: %+v", pl.Entries)
	}
	if !pl.Assets[0].Checked || !pl.Assets[1].Checked || pl.Assets[2].Checked || !pl.Assets[3].Checked {
		t.Errorf("Anlagen: %+v", pl.Assets)
	}
	// braucht eine neue Anlage nur eine inzwischen geänderte Nummer, ist auch sie nicht angehakt
	pl = kizuPlan()
	pl.Entries[1].Changed = true
	pl.check(nil)
	if !pl.Assets[0].Checked || pl.Assets[1].Checked {
		t.Errorf("Anlage ohne Nummer angehakt: %+v", pl.Assets)
	}
	// nach einer Meldung bleibt die Auswahl, außer bei neuem Stand
	pl = kizuPlan()
	sel := kizuSel([]int{0}, []int{0, 5})
	sel.Stand[5] = "alt"
	pl.check(sel)
	if !pl.Entries[0].Checked || pl.Entries[1].Checked || pl.Entries[5].Checked || !pl.Assets[0].Checked || pl.Assets[1].Checked {
		t.Errorf("Auswahl nach einer Meldung: %+v %+v", pl.Assets, pl.Entries)
	}
}
