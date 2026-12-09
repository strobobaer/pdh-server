package web

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/lab"

	"github.com/jackc/pgx/v5"
)

func labTestFeats() []lab.Feature {
	return []lab.Feature{{Key: "d", Name: "Durchmesser", Kind: lab.KindMeasure}, {Key: "h", Name: "Höhe", Kind: lab.KindMeasure}}
}

// Stück- und Messmittelspalte zählen bei der Kollisionsprüfung mit; eine leere Stücknummer ist ein Fehler
// mit Zeilennummer; doppelte Stücke und zu kurze Zeilen meldet die Prüfung.
func TestLabImportItemsMapping(t *testing.T) {
	feats := labTestFeats()
	table := [][]string{{"Stück", "Durchmesser", "Höhe"}, {"1", "10", "1"}, {"2", "11", "2"}}
	m := labImportMap{Piece: 0, Gauge: -1, Features: map[string]int{"d": 0, "h": 2}}
	if _, _, errs := labImportItems(table, feats, m, 5, ""); len(errs) == 0 || !strings.Contains(errs[0], "Spalte 1") {
		t.Errorf("Stückspalte als Merkmalspalte: %v", errs)
	}
	m = labImportMap{Piece: 0, Gauge: 0, Features: map[string]int{"d": 1}}
	if _, _, errs := labImportItems(table, feats, m, 5, ""); len(errs) == 0 {
		t.Errorf("Stück- und Messmittelspalte gleich: %v", errs)
	}
	m = labImportMap{Piece: 0, Gauge: -1, Features: map[string]int{"d": 1, "h": 2}}
	if items, _, errs := labImportItems(table, feats, m, 5, ""); len(errs) != 0 || len(items) != 4 {
		t.Errorf("gültig: %d Werte, %v", len(items), errs)
	}
	// leere Stücknummer bei gewählter Spalte
	empty := [][]string{{"Stück", "Durchmesser", "Höhe"}, {"1", "10", "1"}, {"", "11", "2"}}
	if _, _, errs := labImportItems(empty, feats, m, 5, ""); len(errs) != 1 || !strings.Contains(errs[0], "Zeile 3") {
		t.Errorf("leere Stücknummer: %v", errs)
	}
	// ohne Stückspalte zählt die Reihenfolge
	m2 := labImportMap{Piece: -1, Gauge: -1, Features: map[string]int{"d": 1}}
	if items, _, errs := labImportItems(empty, feats, m2, 5, ""); len(errs) != 0 || len(items) != 2 {
		t.Errorf("ohne Stückspalte: %d Werte, %v", len(items), errs)
	}
	// doppelte Stücknummer und zu kurze Zeile
	dup := [][]string{{"Stück", "Durchmesser", "Höhe"}, {"1", "10", "1"}, {"1", "11"}}
	if _, _, errs := labImportItems(dup, feats, m, 5, ""); len(errs) != 1 || !strings.Contains(errs[0], "schon in Zeile 2") {
		t.Errorf("doppelte Stücknummer: %v", errs)
	}
	short := [][]string{{"Stück", "Durchmesser", "Höhe"}, {"1", "10", "1"}, {"2", "11"}}
	if _, warns, errs := labImportItems(short, feats, m, 5, ""); len(errs) != 0 || len(warns) != 1 {
		t.Errorf("zu kurze Zeile: %v %v", warns, errs)
	}
}

// Der Zwischenspeicher gehört einer Person und einem Auftrag, verfällt nach 30 Minuten und hat Grenzen.
func TestLabImportStore(t *testing.T) {
	s := &labImportStore{entries: map[string]labImportEntry{}}
	now := time.Now()
	tbl := [][]string{{"a"}, {"1"}}
	id := s.put(now, "u1", "o1", tbl)
	if _, ok := s.get(now, id, "u1", "o1"); !ok {
		t.Fatal("Eintrag fehlt")
	}
	if _, ok := s.get(now, id, "u2", "o1"); ok {
		t.Error("andere Person bekommt die Tabelle")
	}
	if _, ok := s.get(now, id, "u1", "o2"); ok {
		t.Error("anderer Auftrag bekommt die Tabelle")
	}
	if _, ok := s.get(now.Add(labImportCacheTTL+time.Second), id, "u1", "o1"); ok {
		t.Error("abgelaufener Eintrag")
	}
	s.drop(id)
	if _, ok := s.get(now, id, "u1", "o1"); ok {
		t.Error("Eintrag nach drop noch da")
	}
	for i := 0; i < labImportCachePerUser+3; i++ {
		s.put(now.Add(time.Duration(i)*time.Second), "u3", "o", tbl)
	}
	n := 0
	for _, e := range s.entries {
		if e.userID == "u3" {
			n++
		}
	}
	if n > labImportCachePerUser {
		t.Errorf("je Person %d Einträge", n)
	}
}

// Wer vor dem Festschreiben scheitert, legt die entnommene Tabelle zurück; danach geht ein neuer Versuch.
func TestLabImportTakeRestore(t *testing.T) {
	now := time.Now()
	id := labImports.put(now, "u", "o", [][]string{{"a"}, {"1"}})
	_, e, st := labImports.take(now, id, "u", "o")
	if st != labTakeOK {
		t.Fatal("erste Entnahme")
	}
	if _, _, st := labImports.take(now, id, "u", "o"); st != labTakeUsed {
		t.Errorf("zweite Entnahme: %d", st)
	}
	labImports.restore(id, e)
	if _, _, st := labImports.take(now, id, "u", "o"); st != labTakeOK {
		t.Errorf("nach restore: %d", st)
	}
}
func TestLabImportRestoreOnCommitErr(t *testing.T) {
	if !labImportRestoreOnCommitErr(pgx.ErrTxCommitRollback) || !labImportRestoreOnCommitErr(fmt.Errorf("x: %w", pgx.ErrTxCommitRollback)) {
		t.Error("Rollback beim Commit muss zurücklegen")
	}
	if labImportRestoreOnCommitErr(io.ErrUnexpectedEOF) || labImportRestoreOnCommitErr(errors.New("conn closed")) {
		t.Error("unklarer Commit-Fehler darf nicht zurücklegen")
	}
}