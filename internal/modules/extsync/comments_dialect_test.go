package extsync

import (
	"strings"
	"testing"
)

// SelectComments: eine Abfrage für alle Nummern, Schlüsselspalten mitgelesen,
// sortiert nach Zeit.
func TestSelectCommentsForm(t *testing.T) {
	d := &mssqlDialect{}
	ct := kommentarTabelle()
	st, err := d.SelectComments(kommentarInfo(true), ct, []string{"17", "18"}, nil)
	if err != nil {
		t.Fatalf("SelectComments: %v", err)
	}
	for _, want := range []string{
		"[dbo].[MeldungKommentare]",
		"[MeldungNr]", "[Text]", "[Verfasser]", "[Zeit]", "[Id]",
		"ORDER BY [Zeit]",
	} {
		if !strings.Contains(st.SQL, want) {
			t.Errorf("SQL ohne %q: %s", want, st.SQL)
		}
	}
	// Zahlenspalte und Zahlen: ohne CAST, damit ein Index greift (der Lauf
	// fragt alle Verknüpfungen ab).
	if !strings.Contains(st.SQL, "WHERE [MeldungNr] IN (@p1,@p2)") {
		t.Errorf("Fremdschlüssel nicht als Zahl verglichen: %s", st.SQL)
	}
	if len(st.Args) != 2 || st.Args[0] != int32(17) || st.Args[1] != int32(18) {
		t.Errorf("Parameter %v, erwartet die beiden Zahlen", st.Args)
	}
}

// Passt eine Nummer nicht zur Zahlenspalte, wird als Text verglichen.
func TestSelectCommentsAlsText(t *testing.T) {
	d := &mssqlDialect{}
	for _, key := range []string{"A-17", "017", ""} {
		st, err := d.SelectComments(kommentarInfo(true), kommentarTabelle(), []string{"18", key}, nil)
		if err != nil {
			t.Fatalf("SelectComments: %v", err)
		}
		if !strings.Contains(st.SQL, "CAST([MeldungNr] AS nvarchar(4000))") || len(st.Args) != 2 || st.Args[1] != key {
			t.Errorf("%q: %s %v", key, st.SQL, st.Args)
		}
	}
	info := kommentarInfo(true)
	info.Columns[0].Type = "nvarchar"
	st, err := d.SelectComments(info, kommentarTabelle(), []string{"A-17"}, nil)
	if err != nil {
		t.Fatalf("SelectComments: %v", err)
	}
	if !strings.Contains(st.SQL, "WHERE [MeldungNr] IN (@p1)") || st.Args[0] != "A-17" {
		t.Errorf("Textspalte: %s %v", st.SQL, st.Args)
	}
}

func TestSelectCommentsOhneNummern(t *testing.T) {
	if _, err := (&mssqlDialect{}).SelectComments(kommentarInfo(true), kommentarTabelle(), nil, nil); err == nil {
		t.Error("ohne Nummern kein Fehler")
	}
}

func TestSelectCommentsUnbekannteSpalte(t *testing.T) {
	ct := &CommentTable{Schema: "dbo", Table: "MeldungKommentare", FKColumn: "MeldungNr", TextColumn: "GibtEsNicht"}
	if _, err := (&mssqlDialect{}).SelectComments(kommentarInfo(true), ct, []string{"1"}, nil); err == nil {
		t.Error("unbekannte Textspalte kein Fehler")
	}
}
