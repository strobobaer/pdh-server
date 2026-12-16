package extsync

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Aufbau einer Kommentartabelle im Fremdsystem: Nummer, Text, Verfasser, Zeit,
// dazu ein eigener Schlüssel (Id).
func kommentarInfo(withKey bool) *TableInfo {
	t := &TableInfo{Schema: "dbo", Name: "MeldungKommentare", Columns: []Column{
		{Name: "MeldungNr", Type: "int"},
		{Name: "Text", Type: "nvarchar"},
		{Name: "Verfasser", Type: "nvarchar", Nullable: true},
		{Name: "Zeit", Type: "datetime2", Nullable: true},
	}}
	if withKey {
		t.Columns = append(t.Columns, Column{Name: "Id", Type: "int", IsKey: true})
		t.UniqueKeys = [][]string{{"Id"}}
	}
	return t
}

func kommentarTabelle() *CommentTable {
	return &CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr",
		TextColumn: "Text", AuthorColumn: "Verfasser", TimeColumn: "Zeit"}
}

func TestCommentRowsLiestTextVerfasserUndZeit(t *testing.T) {
	at := time.Date(2026, 11, 28, 9, 30, 0, 0, time.UTC)
	rows := []map[string]any{
		{"MeldungNr": int64(17), "Text": "  Lager geprüft  ", "Verfasser": " Weber ", "Zeit": at, "Id": int64(1)},
		{"MeldungNr": int64(17), "Text": "   ", "Verfasser": "Weber", "Zeit": at, "Id": int64(2)}, // leer
	}
	got := CommentRows(kommentarInfo(true), kommentarTabelle(), time.UTC, rows)
	if len(got) != 1 {
		t.Fatalf("%d Kommentare, erwartet 1 (leerer Text entfällt): %+v", len(got), got)
	}
	c := got[0]
	if c.Text != "Lager geprüft" || c.Author != "Weber" || c.ForeignKey != "17" {
		t.Errorf("Kommentar %+v, erwartet Text „Lager geprüft“, Verfasser „Weber“, Nummer 17", c)
	}
	if !c.AtOK || !c.At.Equal(at) {
		t.Errorf("Zeit %v (ok=%v), erwartet %v", c.At, c.AtOK, at)
	}
	if c.Key != `["1"]` {
		t.Errorf("Schlüssel %q, erwartet den Zeilenschlüssel [\"1\"]", c.Key)
	}
}

func TestCommentRowsOhneZeitUndVerfasser(t *testing.T) {
	ct := &CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "Text"}
	rows := []map[string]any{{"MeldungNr": int64(5), "Text": "nur Text"}}
	got := CommentRows(kommentarInfo(true), ct, time.UTC, rows)
	if len(got) != 1 {
		t.Fatalf("%d Kommentare, erwartet 1", len(got))
	}
	if got[0].Author != "" || got[0].AtOK {
		t.Errorf("Verfasser/Zeit gesetzt (%q/%v), erwartet leer", got[0].Author, got[0].AtOK)
	}
}

// Ohne eindeutigen Schlüssel bildet ein Prüfwert den Schlüssel: gleicher Inhalt
// ergibt denselben Schlüssel, anderer Inhalt einen anderen.
func TestCommentKeyPruefwertOhneSchluessel(t *testing.T) {
	info := kommentarInfo(false)
	at := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	rows := []map[string]any{
		{"MeldungNr": int64(1), "Text": "gleich", "Verfasser": "A", "Zeit": at},
		{"MeldungNr": int64(1), "Text": "gleich", "Verfasser": "A", "Zeit": at},
		{"MeldungNr": int64(1), "Text": "anders", "Verfasser": "A", "Zeit": at},
	}
	got := CommentRows(info, kommentarTabelle(), time.UTC, rows)
	if len(got) != 3 {
		t.Fatalf("%d Kommentare, erwartet 3", len(got))
	}
	if got[0].Key != got[1].Key {
		t.Errorf("gleicher Inhalt ergibt verschiedene Schlüssel: %q / %q", got[0].Key, got[1].Key)
	}
	if got[0].Key == got[2].Key {
		t.Errorf("anderer Text ergibt denselben Schlüssel: %q", got[0].Key)
	}
	if !strings.HasPrefix(got[0].Key, "pruefwert:") {
		t.Errorf("Schlüssel %q, erwartet Prüfwert", got[0].Key)
	}
}

// Eine Seite Kommentare kostet EINE Abfrage, egal wie viele Nummern.
func TestReadCommentsEineAbfrageJeSeite(t *testing.T) {
	info := kommentarInfo(true)
	f := newFakeForeign(fakeMeldungenInfo(false))
	f.addChild(info)
	at := time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC)
	for _, r := range []map[string]any{
		{"MeldungNr": int64(1), "Text": "erste", "Verfasser": "A", "Zeit": at, "Id": int64(10)},
		{"MeldungNr": int64(2), "Text": "zweite", "Verfasser": "B", "Zeit": at, "Id": int64(11)},
		{"MeldungNr": int64(3), "Text": "fremde", "Verfasser": "C", "Zeit": at, "Id": int64(12)},
	} {
		f.children["dbo.meldungkommentare"].rows = append(f.children["dbo.meldungkommentare"].rows, r)
	}
	before := f.queryCount()
	got, err := ReadComments(context.Background(), f, fakeDialect{}, info, kommentarTabelle(), []string{"1", "2"}, time.UTC, nil)
	if err != nil {
		t.Fatalf("ReadComments: %v", err)
	}
	if used := f.queryCount() - before; used != 1 {
		t.Errorf("%d Abfragen für eine Seite, erwartet 1", used)
	}
	if len(got) != 2 {
		t.Fatalf("%d Kommentare, erwartet 2 (nur die Nummern der Seite): %+v", len(got), got)
	}
}

func TestReadCommentsOhneKommentartabelleNichts(t *testing.T) {
	f := newFakeForeign(fakeMeldungenInfo(false))
	if got, err := ReadComments(context.Background(), f, fakeDialect{}, nil, nil, []string{"1"}, time.UTC, nil); err != nil || got != nil {
		t.Fatalf("ohne Kommentartabelle: %v / %+v, erwartet nichts", err, got)
	}
}

// Die Nummern einer Seite werden je einmal gesammelt und in der Form der
// Verknüpfung zurückgegeben.
func TestPageCommentKeysSammeltEinmal(t *testing.T) {
	r := &inboundRun{
		p: &Profile{KeyColumns: []string{"Nr"}},
		t: fakeMeldungenInfo(false),
		d: fakeDialect{},
	}
	rows := []map[string]any{
		{"Nr": int64(3)}, {"Nr": int64(1)}, {"Nr": int64(3)}, {"Nr": int64(2)},
	}
	got := r.pageCommentKeys(rows)
	want := []string{"3", "1", "2"}
	if len(got) != len(want) {
		t.Fatalf("%d Nummern, erwartet %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Nummer %d ist %q, erwartet %q", i, got[i], want[i])
		}
	}
	if encodeSingle("7") != `["7"]` {
		t.Errorf("encodeSingle(7) = %q, erwartet [\"7\"]", encodeSingle("7"))
	}
}

// Ohne Kommentartabelle am Profil tut der Lauf nichts (kein Fehler).
func TestImportCommentsOhneTabelleNichts(t *testing.T) {
	r := &inboundRun{p: &Profile{KeyColumns: []string{"Nr"}}}
	if err := r.importAllComments(context.Background(), nil); err != nil {
		t.Fatalf("importAllComments ohne Tabelle: %v", err)
	}
	if r.commentsIn != 0 {
		t.Errorf("%d Kommentare übernommen, erwartet 0", r.commentsIn)
	}
}

// Zusammengesetzter Schlüssel: keine Kommentare (wie beim Hinausschreiben).
func TestImportCommentsNurBeiEinemSchluessel(t *testing.T) {
	r := &inboundRun{p: &Profile{KeyColumns: []string{"A", "B"},
		CommentTable: kommentarTabelle()}}
	if err := r.importAllComments(context.Background(), nil); err != nil {
		t.Fatalf("importAllComments: %v", err)
	}
}
