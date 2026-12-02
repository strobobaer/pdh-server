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
	// Der Fremdschlüsselvergleich läuft über Text, damit Zahl und Text passen.
	if !strings.Contains(st.SQL, "CAST([MeldungNr] AS nvarchar(4000))") {
		t.Errorf("Fremdschlüssel wird nicht als Text verglichen: %s", st.SQL)
	}
	if len(st.Args) != 2 || st.Args[0] != "17" || st.Args[1] != "18" {
		t.Errorf("Parameter %v, erwartet die beiden Nummern", st.Args)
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
