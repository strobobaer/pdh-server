package web

import (
	"context"
	"testing"

	"pdh/internal/modules/extsync"
)

// quelleMitNummern: kleine Quelltabelle für die Karte „Nachschlagen“.
func quelleMitNummern() *extsync.TableInfo {
	return &extsync.TableInfo{Schema: "dbo", Name: "Meldungen", Columns: []extsync.Column{
		{Name: "Nr", Type: "int", IsKey: true},
		{Name: "AnlageNr", Type: "int"},
		{Name: "TeilNr", Type: "int"},
	}}
}

// Vorlage (Entwurf 3.8): Sie bereitet die vier üblichen Nachschlagetabellen mit
// ihrer Bezeichnung vor – Anlage, Anlagenteil, Grund, Art –, ohne Datenbankzeilen
// anzulegen. Gewählt werden nur noch Tabelle und Spalten.
func TestSyncLookupsVorlageBereitetZeilenVor(t *testing.T) {
	rows := syncLookupsView(context.Background(), nil, quelleMitNummern(), nil, nil, extsync.TemplateFault)
	if len(rows) < len(extsync.TemplateLookupLabels) {
		t.Fatalf("%d Zeilen, erwartet mindestens %d", len(rows), len(extsync.TemplateLookupLabels))
	}
	for i, want := range extsync.TemplateLookupLabels {
		if rows[i].Label != want {
			t.Errorf("Zeile %d ist %q, erwartet %q", i+1, rows[i].Label, want)
		}
		if rows[i].Column != "" || rows[i].Table != "" || rows[i].Key != "" || rows[i].Text != "" {
			t.Errorf("Zeile %d ist schon gefüllt: %+v", i+1, rows[i])
		}
	}
	// Auch die Spalten der Quelle stehen zur Wahl.
	if len(rows[0].Columns) != 3 {
		t.Errorf("Spalten der Quelle: %v", rows[0].Columns)
	}
}

func TestSyncLookupsOhneVorlageLeereZeilen(t *testing.T) {
	rows := syncLookupsView(context.Background(), nil, quelleMitNummern(), nil, nil, "")
	for _, r := range rows {
		if r.Label != "" {
			t.Errorf("ohne Vorlage Bezeichnung %q gesetzt", r.Label)
		}
	}
}

// Sind schon Nachschlagetabellen gespeichert, wird nichts mehr vorbereitet.
func TestSyncLookupsVorlageNurOhneGespeicherte(t *testing.T) {
	saved := []extsync.Lookup{{Label: "Halle", ForeignColumn: "AnlageNr", Schema: "dbo",
		Table: "Anlagen", KeyColumn: "Nr", TextColumn: "Name"}}
	rows := syncLookupsView(context.Background(), nil, quelleMitNummern(), nil, saved, extsync.TemplateFault)
	if len(rows) == 0 {
		t.Fatal("keine Zeilen")
	}
	if rows[0].Label != "Halle" {
		t.Errorf("erste Zeile %q, erwartet die gespeicherte", rows[0].Label)
	}
	if len(rows) > 1 {
		for _, want := range extsync.TemplateLookupLabels {
			for _, r := range rows[1:] {
				if r.Label == want {
					t.Errorf("gespeicherte Zeilen vorhanden, aber %q vorbereitet", want)
				}
			}
		}
	}
}
