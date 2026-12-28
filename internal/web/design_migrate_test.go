package web

import (
	"context"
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
	// Seiten mit verschiedenen Gestaltungen gehen seit 0.82.465: beide bleiben erhalten.
	mixed := def
	mixed.Masters = append(append([]document.Master(nil), def.Masters...), document.Master{Key: "zweit", Margin: 7, Header: []protocol.Element{{Type: protocol.ElText, Text: "Kopf zwei", W: 50, H: 5}}, Footer: []protocol.Element{}})
	mixed.Pages = append(append([]document.Page(nil), def.Pages...), document.Page{Master: "zweit", Body: []protocol.Element{}})
	got, why := designMigrateDef(&document.Document{Kind: string(document.KindProtocolMaintenance)}, mixed)
	if why != "" {
		t.Fatalf("verschiedene Gestaltungen: %q", why)
	}
	if len(got.Masters) != 2 || got.Masters[1].Margin != 7 || len(got.Masters[1].Header) != 1 || got.Masters[1].Header[0].Text != "Kopf zwei" || got.Pages[len(got.Pages)-1].Master != "zweit" {
		t.Errorf("Gestaltungen verändert: %+v", got.Masters)
	}
}

// Gesperrte Teile einer Firmenvorlage (ohne Ableitungen) lassen sich umwandeln; sie bleiben dabei erhalten. Mit Ableitungen prüft es der
// Datenbankprüfung (Integrationstest).
func TestDesignMigrateKeepsLocks(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance)}
	def := docSampleDefs()["rich"]
	def.Locked = []string{document.LockHeader}
	def.Pages[0].Body[0].Lock = true
	merged, why := designMigrateDef(doc, def)
	if why != "" {
		t.Fatalf("Firmenvorlage mit gesperrten Teilen: %s", why)
	}
	if len(merged.Locked) != 1 || merged.Locked[0] != document.LockHeader || !merged.Pages[0].Body[0].Lock {
		t.Errorf("die Sperren gingen verloren: %v lock=%v", merged.Locked, merged.Pages[0].Body[0].Lock)
	}
}

// Mehrere Master: Nutzen alle Seiten denselben, wird er bearbeitet; die übrigen bleiben Byte für Byte unberührt.
func TestDesignMigrateUnusedMasterUntouched(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance)}
	def := docSampleDefs()["rich"]
	extra := document.Master{Key: "zweit", Margin: 7, Header: []protocol.Element{{Type: protocol.ElText, Text: "Kopf zwei", W: 50, H: 5}}, Footer: []protocol.Element{}}
	def.Masters = append(append([]document.Master(nil), def.Masters...), extra)
	merged, why := designMigrateDef(doc, def)
	if why != "" {
		t.Fatalf("zwei Master, eine Seitenart: %s", why)
	}
	if len(merged.Masters) != 2 || merged.Masters[1].Header[0].ID != "" || merged.Masters[1].Header[0].Text != "Kopf zwei" || merged.Masters[1].Margin != 7 {
		t.Errorf("der ungenutzte Master wurde verändert: %+v", merged.Masters[1])
	}
	if !document.UsesDesignerFields(merged) || merged.Pages[0].Body[0].ID == "" {
		t.Error("die genutzte Seite trägt keine Kennungen")
	}
	if designMasterIdx(merged) != 0 {
		t.Errorf("Master der Zeichenfläche: %d", designMasterIdx(merged))
	}
	// der zweite Master ist der genutzte
	swapped := def
	swapped.Masters = []document.Master{extra, def.Masters[0]}
	if designMasterIdx(swapped) != 1 {
		t.Errorf("genutzter Master an zweiter Stelle: %d", designMasterIdx(swapped))
	}
	m2, why := designMigrateDef(doc, swapped)
	if why != "" || m2.Masters[0].Header[0].ID != "" || m2.Masters[1].Header == nil {
		t.Errorf("Umwandlung mit genutztem zweiten Master: %q %+v", why, m2.Masters)
	}
	// derselbe Schlüssel zweimal: nicht eindeutig
	dup := def
	dup.Masters = []document.Master{def.Masters[0], def.Masters[0]}
	if designMasterIdx(dup) != -1 {
		t.Error("doppelter Schlüssel ist nicht eindeutig")
	}
}

// Gleichheitsnachweis negativ: Was das Speichern des neuen Editors verändern würde (hier ausgeblendete Objekte, die die Fläche nicht kennt),
// wird nicht stillschweigend umgewandelt, sondern mit den Abweichungen gemeldet.
func TestDesignMigrateProofNegativeListsDiffs(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance)}
	def := docSampleDefs()["rich"]
	def.Pages[0].Body[0].Hidden = true
	merged, why := designMigrateDef(doc, def)
	if why != designMigProofFailed {
		t.Fatalf("Grund: %q", why)
	}
	if document.UsesDesignerFields(merged) && designFormatDone(merged) && merged.Pages[0].Body[0].ID != "" {
		t.Error("ohne Bestätigung darf nichts umgewandelt zurückkommen")
	}
	res := designMigrateTry(doc, def)
	if res.Why != "" || len(res.Diffs) == 0 || res.ProofOnlyCheck() {
		t.Fatalf("Abweichungen: %+v", res)
	}
	d := res.Diffs[0]
	if d.Part != "page" || d.Page != 1 || d.Obj != 1 || d.Field != "hidden" || d.Before != "true" {
		t.Errorf("erste Abweichung: %+v", d)
	}
	if line := designMigText("de", d); !strings.Contains(line, "Seite 1, Objekt 1") || !strings.Contains(line, "hidden") || !strings.Contains(line, "true") {
		t.Errorf("Zeile: %q", line)
	}
	// die Umwandlung nach Bestätigung (Merged) trägt Kennungen und lässt die Drehung weg – genau das zeigt die Vorschau
	if !designFormatDone(res.Merged) || res.Merged.Pages[0].Body[0].Hidden {
		t.Errorf("Ergebnis nach Bestätigung: hidden=%v", res.Merged.Pages[0].Body[0].Hidden)
	}
	// ohne Abweichung gibt es keine Vorschau
	if t2 := designMigrateTry(doc, docSampleDefs()["rich"]); len(t2.Diffs) != 0 {
		t.Errorf("unveränderte Vorlage: %+v", t2.Diffs)
	}
}

// Ein Dokument ohne Revision hat nichts zu übernehmen und nichts zu drucken: Es hält die Übernahme nicht auf.
func TestDesignMigrateClassifyWithoutRevision(t *testing.T) {
	h := &Handler{}
	for _, k := range []document.Kind{document.KindProtocolMaintenance, document.KindFormIssue, document.KindScheduleShift, document.KindMailNotify} {
		if c := h.designMigClassify(context.Background(), nil, &document.Document{Kind: string(k)}); c.State != "done" || c.Why != "" {
			t.Errorf("%s ohne Revision: %+v", k, c)
		}
	}
}

func TestDesignMigDiffsGeneric(t *testing.T) {
	a := []byte(`{"a":1,"b":[1,2,3],"c":{"d":"x"},"pages":[{"body":[{"text":"alt"}]}]}`)
	b := []byte(`{"a":2,"b":[1,2],"c":{"d":"x","e":true},"pages":[{"body":[{"text":"neu"}]}]}`)
	got := designMigDiffs(a, b)
	fields := map[string]bool{}
	for _, d := range got {
		fields[d.Field] = true
	}
	for _, want := range []string{"a", "b[2]", "c.e", "text"} {
		if !fields[want] {
			t.Errorf("Abweichung %q fehlt: %+v", want, got)
		}
	}
	if len(designMigDiffs(a, a)) != 0 {
		t.Error("gleiche Dokumente haben keine Abweichung")
	}
	many := `{"x":[`
	other := `{"x":[`
	for i := 0; i < 100; i++ {
		if i > 0 {
			many, other = many+",", other+","
		}
		many += "1"
		other += "2"
	}
	if n := len(designMigDiffs([]byte(many+"]}"), []byte(other+"]}"))); n != designMigMaxDiffs {
		t.Errorf("Zahl der Abweichungen begrenzt auf %d, gefunden %d", designMigMaxDiffs, n)
	}
}

// Schichtplan und Mail ohne Angaben: Die mitgelieferten werden ergänzt (Ausgabe wie bisher); Ableitungen und andere Arten nicht.
func TestDesignMigrateSpecialFillsDefaults(t *testing.T) {
	plan, _ := document.DefaultDefinition(document.KindScheduleShift)
	plan.Plan = nil
	doc := &document.Document{Kind: string(document.KindScheduleShift)}
	if !designMigSpecialNeeded(document.KindScheduleShift, plan) {
		t.Fatal("ein Schichtplan ohne Angaben braucht die Ergänzung")
	}
	got, why := designMigrateSpecial(doc, plan)
	if why != "" || got.Plan == nil || got.Plan.Title != document.DefaultPlanSpec().Title || len(got.Plan.Legend) != len(document.LegendKeys) {
		t.Fatalf("Plan: %q %+v", why, got.Plan)
	}
	if designMigSpecialNeeded(document.KindScheduleShift, got) || docDesignable(doc) != "" {
		t.Error("danach ist der Plan fertig und bearbeitbar")
	}
	for _, k := range []document.Kind{document.KindMailNotify, document.KindMailProtocol, document.KindMailGeneral} {
		def, _ := document.DefaultDefinition(k)
		def.Mail = nil
		d := &document.Document{Kind: string(k)}
		out, why := designMigrateSpecial(d, def)
		if why != "" || out.Mail == nil || !out.Mail.Equal(document.DefaultMailSpec(k)) {
			t.Errorf("%s: %q %+v", k, why, out.Mail)
		}
	}
	if _, why := designMigrateSpecial(&document.Document{Kind: string(document.KindScheduleShift), BaseID: "x"}, plan); why == "" {
		t.Error("eine Ableitung bleibt im alten Weg")
	}
	if designMigSpecialNeeded(document.KindProtocolMaintenance, plan) {
		t.Error("Protokolle haben keine Plan- oder Mail-Angabe")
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
			Todo: []designMigIssue{{ID: "1", Number: "PR-1", Name: "Alt", Reason: ""}},
			Blocked: []designMigIssue{{ID: "2", Number: "PR-2", Name: "Abgeleitet", Reason: "Ableitung"},
				{ID: "3", Number: "PR-3", Name: "Ausgeblendet", Reason: designMigProofFailed, Force: true, Lines: []string{"Seite 1, Objekt 1 · hidden: true → –"}}}}}}
	out := renderPage(t, tmpl, "design", designPageData{BaseData: BaseData{Lang: "de"}, Mig: v, Manage: true,
		Kinds: []designKindRow{{Key: "protocol.maintenance", Label: "Wartungsprotokoll", Old: "/documents", OldLabel: "Formulare", Total: 3, Migrated: 1, Active: true}}})
	for _, want := range []string{`id="migrate"`, "Alle übernehmen", `action="/design/migrate"`, `action="/design/migrate/hide"`, "PR-2 Abgeleitet", "Neue Editoren aktiv", "Alter Editor"} {
		if !strings.Contains(out, want) {
			t.Errorf("Arbeitsplatz enthält %q nicht", want)
		}
	}
	// nur der Fall mit gescheitertem Gleichheitsnachweis bietet „Trotzdem umwandeln“, mit Vorschau und Pflicht-Bestätigung
	for _, want := range []string{`action="/design/migrate/force"`, "Trotzdem umwandeln (Vorschau)", "Seite 1, Objekt 1 · hidden: true", `name="confirm" value="1" required`, `name="id" value="3"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Arbeitsplatz enthält %q nicht", want)
		}
	}
	if strings.Count(out, `action="/design/migrate/force"`) != 1 {
		t.Error("nur die Vorlage mit gescheitertem Nachweis bekommt den Knopf")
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
