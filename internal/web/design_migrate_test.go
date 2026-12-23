package web

import (
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Der Gleichheitsnachweis der Bestandsmigration: alle mitgelieferten Protokolle, Scheine, die reiche Definition und das Beispielformular
// lassen sich umrechnen; das Ergebnis trägt Kennungen (neues Format), eine zweite Übernahme ist nicht mehr nötig.
func TestDesignMigrateDefProof(t *testing.T) {
	docs := docSampleDefs()
	docs[document.KindFormFill] = formSampleDef()
	for name, def := range docs {
		kind := document.KindProtocolMaintenance
		if name != "rich" {
			kind = name
		}
		doc := &document.Document{Kind: string(kind)}
		if designFormatDone(def) {
			t.Fatalf("%s: die Ausgangsdefinition darf noch nicht im neuen Format sein", name)
		}
		merged, why := designMigrateDef(doc, def)
		if why != "" {
			t.Fatalf("%s: %s", name, why)
		}
		if !designFormatDone(merged) || !document.UsesDesignerFields(merged) {
			t.Errorf("%s: das Ergebnis trägt keine Kennungen", name)
		}
		if _, why := designMigrateDef(doc, merged); why != "" {
			t.Errorf("%s: zweite Übernahme meldet %q", name, why)
		}
	}
}

// Nicht übernehmbare Dokumente werden nicht angefasst, sondern mit Grund gemeldet.
func TestDesignMigrateDefBlocked(t *testing.T) {
	def := docSampleDefs()["rich"]
	if _, why := designMigrateDef(&document.Document{Kind: string(document.KindProtocolMaintenance), BaseID: "x"}, def); !strings.Contains(why, "Ableitung") {
		t.Errorf("Ableitung: %q", why)
	}
	two := def
	two.Masters = append(append([]document.Master(nil), def.Masters...), def.Masters[0])
	if _, why := designMigrateDef(&document.Document{Kind: string(document.KindProtocolMaintenance)}, two); !strings.Contains(why, "mehrere Master") {
		t.Errorf("Mehr-Master: %q", why)
	}
	locked := def
	locked.Locked = []string{"x"}
	if _, why := designMigrateDef(&document.Document{Kind: string(document.KindProtocolMaintenance)}, locked); !strings.Contains(why, "gesperrte") {
		t.Errorf("gesperrt: %q", why)
	}
}

// Eine Definition ohne Objekte hat nichts zu übernehmen; eine mit Objekten ohne Kennung schon.
func TestDesignFormatDone(t *testing.T) {
	empty := document.Definition{}
	if !designFormatDone(empty) {
		t.Error("leer gilt als übernommen")
	}
	def := docSampleDefs()["rich"]
	if designFormatDone(def) {
		t.Error("Objekte ohne Kennung sind noch nicht im neuen Format")
	}
	def.Pages[0].Body[0] = protocol.Element{Type: protocol.ElText, ID: "e1_1", Text: "x"}
	if !designFormatDone(def) {
		t.Error("Kennung = neues Format")
	}
}

// Die Seite des Arbeitsplatzes zeigt Zähler, Vorschau, nicht Übernehmbares und den Schalter; ausgeblendet fehlen die Verweise.
func TestDesignWorkplaceMigrationRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	v := &designMigView{Complete: false, Active: true, CanSwitch: true, SomethingToDo: true, HasResult: true, OK: 2, Skip: 1,
		Rows: []designMigRow{{Key: "protocol.maintenance", Label: "Wartungsprotokoll", Total: 3, Done: 1, TodoN: 1, BlockedN: 1, Migratable: true, Pending: true,
			Todo:    []designMigIssue{{ID: "1", Number: "PR-1", Name: "Alt", Reason: ""}},
			Blocked: []designMigIssue{{ID: "2", Number: "PR-2", Name: "Abgeleitet", Reason: "Ableitung"}}}}}
	out := renderPage(t, tmpl, "design", designPageData{BaseData: BaseData{Lang: "de"}, Mig: v, Manage: true,
		Kinds: []designKindRow{{Key: "protocol.maintenance", Label: "Wartungsprotokoll", Old: "/documents", OldLabel: "Formulare", Total: 3, Migrated: 1, Active: true}}})
	for _, want := range []string{`id="migrate"`, "Alle übernehmen", `action="/design/migrate"`, `action="/design/migrate/hide"`, "PR-2 Abgeleitet", "Neue Editoren aktiv", "Alter Editor"} {
		if !strings.Contains(out, want) {
			t.Errorf("Arbeitsplatz enthält %q nicht", want)
		}
	}
	if !strings.Contains(out, "disabled") {
		t.Error("der Schalter muss gesperrt sein, solange nicht alles migriert ist")
	}
	out = renderPage(t, tmpl, "design", designPageData{BaseData: BaseData{Lang: "de"}, HideOld: true,
		Kinds: []designKindRow{{Key: "protocol.maintenance", Label: "Wartungsprotokoll", Old: "/documents", OldLabel: "Formulare", Total: 3, Migrated: 3, Active: true}}})
	if strings.Contains(out, `<th>Alter Editor</th>`) || strings.Contains(out, ">Formulare</a>") {
		t.Error("ausgeblendet: keine Spalte „Alter Editor“")
	}
}
