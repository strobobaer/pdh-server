package web

import (
	"context"
	"strings"
	"testing"
)

// Kopie: Der Abgleich legt für sie nichts an, sperrt ihr Konto nicht und lässt ihre Gruppen in Ruhe.
func TestNCSyncLeavesCopyUntouched(t *testing.T) {
	f := newFakeNC()
	// Konto der Kopie: eigene Gruppen, eine davon gibt es im PDH nicht (mehr)
	f.add("anna", "Anna Alt", "alt@firma.test", true, "pdh", "pdh-rolle-worker", "pdh-abt-weg", "admin")
	f.add("boss", "Boss", "b@firma.test", true, "pdh", "admin")
	people := []ncPerson{
		{ID: "1", Username: "anna", First: "Anna", Last: "Neu", Email: "neu@firma.test", Role: "worker", NCID: "anna", Copy: true},
		{ID: "2", Username: "ohne", First: "Ohne", Last: "Konto", Role: "worker", Copy: true},
		{ID: "3", Username: "boss", First: "Boss", Role: "admin", NCID: "boss", Active: true, NCAdmin: true},
	}
	groups := []ncGroupDef{{ncGroupAll, "PDH"}, {"pdh-rolle-worker", "PDH-Rolle: Werker"}}
	res := ncSyncDirectory(context.Background(), f, people, groups, "", func(ncPerson, string) error {
		t.Error("für eine Kopie wird kein Konto verknüpft")
		return nil
	})
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	for _, l := range f.log {
		if strings.Contains(l, "anna") || strings.Contains(l, "ohne") {
			t.Errorf("Konto einer Kopie angefasst: %s", l)
		}
	}
	a := f.users["anna"]
	if !a.Enabled || strings.Join(a.Groups, ",") != "pdh,pdh-rolle-worker,pdh-abt-weg,admin" || a.DisplayName != "Anna Alt" || a.Email != "alt@firma.test" {
		t.Errorf("Konto der Kopie verändert: %+v", a)
	}
	if _, ok := f.users["ohne"]; ok {
		t.Error("für die Kopie wurde ein Konto angelegt")
	}
	if _, ok := f.groups["pdh-abt-weg"]; !ok {
		t.Error("Gruppe mit einem Kopie-Konto als Mitglied gelöscht")
	}
}

// Eine Kopie ohne eingetragenes Konto: ein gleichnamiges Nextcloud-Konto ist vermutlich ihres und bleibt.
func TestNCSyncLeavesSameNamedAccountOfCopy(t *testing.T) {
	f := newFakeNC()
	f.add("carl", "Carl", "", true, "pdh")
	people := []ncPerson{{ID: "1", Username: "carl", Role: "worker", Copy: true, WantID: "carl"}}
	res := ncSyncDirectory(context.Background(), f, people, []ncGroupDef{{ncGroupAll, "PDH"}}, "", nil)
	if len(res.Errors) > 0 || strings.Contains(strings.Join(f.log, ";"), "carl") || !f.users["carl"].Enabled || !hasFold(f.users["carl"].Groups, "pdh") {
		t.Errorf("gleichnamiges Konto angefasst: %v %v", res.Errors, f.log)
	}
}

// Dasselbe Konto doppelt eingetragen (gesperrte Person und Kopie): die Kopie gewinnt, nichts wird gesperrt.
func TestNCSyncCopyProtectsSharedAccount(t *testing.T) {
	f := newFakeNC()
	f.add("dora", "Dora", "", true, "pdh")
	people := []ncPerson{
		{ID: "1", Username: "dora-alt", Role: "worker", NCID: "dora"},
		{ID: "2", Username: "dora", Role: "worker", NCID: "dora", Copy: true},
	}
	ncSyncDirectory(context.Background(), f, people, []ncGroupDef{{ncGroupAll, "PDH"}}, "", nil)
	if !f.users["dora"].Enabled || !hasFold(f.users["dora"].Groups, "pdh") {
		t.Errorf("Konto der Kopie angefasst: %v", f.log)
	}
}

// Gesperrte Kopie: ihr Konto wird gesperrt. Nach dem Aufheben wird es genau einmal wieder freigegeben.
func TestNCSyncLockedAndReleasedCopy(t *testing.T) {
	f := newFakeNC()
	f.add("emil", "Emil", "", true, "pdh", "pdh-rolle-worker")
	groups := []ncGroupDef{{ncGroupAll, "PDH"}}
	locked := []ncPerson{{ID: "1", Username: "emil", Role: "worker", NCID: "emil"}}
	ncSyncDirectory(context.Background(), f, locked, groups, "", nil)
	if f.users["emil"].Enabled {
		t.Fatal("gesperrte Kopie: Konto muss gesperrt werden")
	}
	released := []ncPerson{{ID: "1", Username: "emil", Role: "worker", NCID: "emil", Copy: true, Release: true}}
	res := ncSyncDirectory(context.Background(), f, released, groups, "", nil)
	if !f.users["emil"].Enabled || len(res.Released) != 1 || res.Released[0] != "1" {
		t.Fatalf("nach Aufheben nicht freigegeben: %+v", res)
	}
	// ohne den Merker bleibt ein in Nextcloud von Hand gesperrtes Konto gesperrt
	f.users["emil"].Enabled = false
	released[0].Release = false
	ncSyncDirectory(context.Background(), f, released, groups, "", nil)
	if f.users["emil"].Enabled {
		t.Error("Konto einer Kopie ohne Merker freigegeben")
	}
}
