package web

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// formSampleDef: ein Formular mit allen Arten von Objekten, Kopf und Fuß, zwei Seiten und Bezug.
func formSampleDef() document.Definition {
	def := document.DefaultFillDefinition()
	min, max := 1.5, 99.0
	m := &def.Masters[0]
	m.Header = []protocol.Element{{Type: protocol.ElText, Text: "{company_line}", X: 0, Y: 0, W: 120, H: 6, Style: protocol.Style{Size: 9, Bold: true}}}
	m.Footer = []protocol.Element{{Type: protocol.ElPageNumber, X: 0, Y: 0, W: 40, H: 5, Style: protocol.Style{Size: 8.5}}}
	m.HeaderH, m.FooterH = 12, 10
	body := []protocol.Element{
		{Type: protocol.ElText, Text: "{doc_name}", X: 0, Y: 0, W: 180, H: 8, Style: protocol.Style{Size: 14, Bold: true}},
		{Type: protocol.ElLine, X: 0, Y: 9, W: 180, H: 0.5},
		{Type: protocol.ElInText, X: 0, Y: 14, W: 180, H: 11, Input: &protocol.Input{Key: "bemerkung", Label: "Bemerkung", Required: true, Help: "kurz"}},
		{Type: protocol.ElInNumber, X: 0, Y: 28, W: 90, H: 11, Input: &protocol.Input{Key: "druck", Label: "Druck", Unit: "bar", Min: &min, Max: &max}},
		{Type: protocol.ElInDate, X: 95, Y: 28, W: 85, H: 11, Input: &protocol.Input{Key: "datum", Label: "Datum"}},
		{Type: protocol.ElInChoice, X: 0, Y: 42, W: 180, H: 17, Input: &protocol.Input{Key: "mangel", Label: "Mangel", Options: []string{"Ja", "Nein"}, Multi: false}},
		{Type: protocol.ElInCheck, X: 0, Y: 62, W: 180, H: 8, Input: &protocol.Input{Key: "ok", Label: "In Ordnung"}},
		{Type: protocol.ElInPhoto, X: 0, Y: 72, W: 180, H: 32, Input: &protocol.Input{Key: "foto", Label: "Foto", MaxPhotos: 3,
			ShowIf: &protocol.ShowIf{Key: "mangel", Op: "eq", Value: "Ja"}}},
		{Type: protocol.ElInSign, X: 0, Y: 106, W: 180, H: 24, Input: &protocol.Input{Key: "unterschrift", Label: "Unterschrift", Counter: true}},
		{Type: protocol.ElInRef, X: 0, Y: 132, W: 180, H: 11, Input: &protocol.Input{Key: "bezug", Label: "Anlage", Ref: "asset"}},
		{Type: protocol.ElBox, X: 0, Y: 146, W: 100, H: 10},
		{Type: protocol.ElField, Text: "Nummer", Field: "doc_number", X: 105, Y: 146, W: 70, H: 6, Style: protocol.Style{Size: 10.25, Italic: true, Align: "right"}},
		{Type: protocol.ElSignature, Text: "Erstellt|Geprüft", X: 0, Y: 160, W: 180, H: 18},
	}
	def.Pages = []document.Page{{Master: m.Key, Body: body}, {Master: m.Key, Body: []protocol.Element{
		{Type: protocol.ElInText, X: 0, Y: 0, W: 180, H: 22, Input: &protocol.Input{Key: "notiz", Label: "Notiz", Multiline: true}},
	}}}
	def.Fill = &document.FillSpec{Refs: map[string]string{document.RefAsset: document.RefRequired, document.RefPerson: document.RefAllowed}}
	return def
}

// kernRound: wie die Zeichenfläche (Maße und Schriftgröße auf drei Stellen).
func kernRound(els []protocol.Element) []protocol.Element {
	out := make([]protocol.Element, len(els))
	for i, e := range els {
		e.X, e.Y, e.W, e.H = fround(e.X, 3), fround(e.Y, 3), fround(e.W, 3), fround(e.H, 3)
		e.Style.Size = fround(e.Style.Size, 3)
		out[i] = e
	}
	return out
}

// formRoundTrip: Definition -> Objekte der Fläche -> (Rundung der Fläche, JSON) -> Speicheranfrage.
func formRoundTrip(t *testing.T, def document.Definition) formSaveIn {
	t.Helper()
	pages, header, footer := formBody(def)
	var in formSaveIn
	body := map[string]any{"header": kernRound(header), "footer": kernRound(footer), "refs": map[string]string{}}
	var ps []map[string]any
	for _, p := range pages {
		ps = append(ps, map[string]any{"body": kernRound(p)})
	}
	body["pages"] = ps
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	in.Refs = nil
	return in
}

// Gleichheitsnachweis: Öffnen und Speichern im Designer ohne Änderung ändert an der Definition nichts außer den Kennungen der
// Objekte – damit ist auch alles gleich, was daraus entsteht (Ausfüllseite, Schema und Antworten, PDF, Ablage, Terminal).
func TestFormMergeIdentity(t *testing.T) {
	old := formSampleDef()
	if ps := document.Validate(document.KindFormFill, old); len(ps) > 0 {
		t.Fatalf("Beispiel ungültig: %v", ps)
	}
	merged, err := mergeFormDefinition(old, formRoundTrip(t, old), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := document.Canonical(old)
	b, _ := document.Canonical(stripFormIDs(merged))
	if !bytes.Equal(a, b) {
		t.Fatalf("Definition verändert:\nalt  %s\nneu  %s", a, b)
	}
	sa, _ := document.SchemaJSON(old)
	sb, _ := document.SchemaJSON(merged)
	if !bytes.Equal(sa, sb) {
		t.Errorf("Eingabeschema verändert:\n%s\n%s", sa, sb)
	}
	if ps := document.Validate(document.KindFormFill, merged); len(ps) > 0 {
		t.Errorf("gespeicherte Fassung ungültig: %v", ps)
	}
	// die Kennungen sind eindeutig und gültig
	seen := map[string]bool{}
	for _, pg := range merged.Pages {
		for _, e := range pg.Body {
			if e.ID == "" || seen[e.ID] {
				t.Errorf("Kennung %q leer oder doppelt", e.ID)
			}
			seen[e.ID] = true
		}
	}
	// ein zweites Mal ändert nichts mehr (jetzt mit den Kennungen)
	again, err := mergeFormDefinition(merged, formRoundTrip(t, merged), nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := document.Canonical(merged)
	d, _ := document.Canonical(again)
	if !bytes.Equal(c, d) {
		t.Errorf("zweites Speichern verändert:\n%s\n%s", c, d)
	}
	if !document.UsesDesignerFields(merged) || document.UsesDesignerFields(old) {
		t.Error("Zähler „im neuen Format“: alt darf nicht zählen, neu muss zählen")
	}
}

func TestFormMergeFontSize(t *testing.T) {
	for _, pt := range []float64{8, 8.5, 9, 10, 10.25, 11, 12, 14, 18, 24, 36} {
		e := protocol.Element{Type: protocol.ElText, Style: protocol.Style{Size: pt}}
		k := formToKern(e, "x")
		k.Style.Size = fround(k.Style.Size, 3)
		if got := formFromKern(k).Style.Size; got != pt {
			t.Errorf("Schriftgröße %v pt kommt als %v zurück", pt, got)
		}
	}
}

func TestFormMergeKeyLockedAndNew(t *testing.T) {
	old := formSampleDef()
	in := formRoundTrip(t, old)
	for i := range in.Pages[0].Body {
		if in.Pages[0].Body[i].Input != nil && in.Pages[0].Body[i].Input.Key == "druck" {
			in.Pages[0].Body[i].Input.Key = "druck_neu"
		}
	}
	if _, err := mergeFormDefinition(old, in, map[string]bool{"druck": true}); err == nil || !strings.Contains(err.Error(), "druck") {
		t.Errorf("freigegebene Kennung geändert: %v", err)
	}
	if _, err := mergeFormDefinition(old, in, map[string]bool{"anderes": true}); err != nil {
		t.Errorf("nicht freigegebene Kennung darf sich ändern: %v", err)
	}
	// ein neues Eingabefeld ohne Kennung bekommt eine eindeutige; Eingabefeld ohne Beschreibung bekommt die Vorgabe
	in = formRoundTrip(t, old)
	in.Pages[0].Body = append(in.Pages[0].Body,
		protocol.Element{ID: "neu1", Type: protocol.ElInText, X: 0, Y: 200, W: 180, H: 11, Input: &protocol.Input{Label: "Neu"}},
		protocol.Element{ID: "neu2", Type: protocol.ElInText, X: 0, Y: 215, W: 180, H: 11})
	m, err := mergeFormDefinition(old, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, in := range document.FillInputs(m) {
		if in.Key == "" || keys[in.Key] {
			t.Errorf("Kennung leer oder doppelt: %q", in.Key)
		}
		keys[in.Key] = true
	}
}

func TestFormMergeReflowAndPages(t *testing.T) {
	old := formSampleDef()
	in := formRoundTrip(t, old)
	b := in.Pages[0].Body
	b[2], b[3] = b[3], b[2] // Reihenfolge durcheinander
	in.Reflow = true
	m, err := mergeFormDefinition(old, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	last := -1.0
	for _, e := range m.Pages[0].Body {
		if e.Y+0.0001 < last-2 {
			t.Errorf("Reihenfolge folgt der Lage nicht: y=%v nach %v", e.Y, last)
		}
		last = e.Y
	}
	in = formRoundTrip(t, old)
	in.Pages = in.Pages[:1]
	if m, err = mergeFormDefinition(old, in, nil); err != nil || len(m.Pages) != 1 {
		t.Errorf("Seite entfernen: %v %d", err, len(m.Pages))
	}
	in.Pages = nil
	if _, err = mergeFormDefinition(old, in, nil); err == nil {
		t.Error("ohne Seite darf nichts gespeichert werden")
	}
	in = formRoundTrip(t, old)
	mg, hh := 12.5, 14.0
	in.Margin, in.HeaderH = &mg, &hh
	if m, err = mergeFormDefinition(old, in, nil); err != nil || m.Masters[0].Margin != 12.5 || m.Masters[0].HeaderH != 14 || m.Masters[0].FooterH != 10 {
		t.Errorf("Maße des Masters: %v %+v", err, m.Masters[0])
	}
	in = formRoundTrip(t, old)
	in.Refs = map[string]string{document.RefGauge: document.RefRequired, document.RefAsset: "unfug"}
	if m, err = mergeFormDefinition(old, in, nil); err != nil || m.Fill.RefMode(document.RefGauge) != document.RefRequired || m.Fill.RefMode(document.RefAsset) != document.RefNone {
		t.Errorf("Bezug: %v %+v", err, m.Fill)
	}
}

func TestFormProblemsAndDesignable(t *testing.T) {
	def := formSampleDef()
	def.Pages[0].Body[2].Input.Label = ""
	def.Pages[0].Body[2].ID = "e1_3"
	ps := formProblems("de", def)
	found := false
	for _, p := range ps {
		if p.ID == "e1_3" && strings.Contains(p.Path, "label") {
			found = true
		}
	}
	if !found {
		t.Errorf("fehlende Beschriftung nicht dem Objekt zugeordnet: %+v", ps)
	}
	doc := &document.Document{Kind: string(document.KindFormFill)}
	if formDesignable(doc, formSampleDef()) != "" {
		t.Error("ein Formular mit einem Master ist bearbeitbar")
	}
	doc.BaseID = "x"
	if formDesignable(doc, formSampleDef()) == "" {
		t.Error("eine Ableitung bearbeitet der alte Editor")
	}
	doc.BaseID = ""
	d2 := formSampleDef()
	d2.Masters = append(d2.Masters, document.Master{Key: "zweit"})
	if formDesignable(doc, d2) != "" {
		t.Error("ein zweiter, von keiner Seite genutzter Master stört nicht")
	}
	d2.Pages = append(append([]document.Page(nil), d2.Pages...), document.Page{Master: "zweit", Body: []protocol.Element{}})
	if formDesignable(doc, d2) == "" {
		t.Error("Seiten mit verschiedenen Mastern bearbeitet der alte Editor")
	}
}

func TestDesignFormNodeLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden – Logiktests (pdh-designer-form.test.mjs) übersprungen")
	}
	out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-designer-form.test.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// Die Seite der Zeichenfläche rendert mit allen Teilen (Kern, Skript, Datenblock, Texte) und trägt keine Vorlagen-Syntax im Skript.
func TestDesignFormPageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	def := formSampleDef()
	pages, header, footer := formBody(def)
	boot := map[string]any{"doc": "00000000-0000-0000-0000-000000000001", "pages": pages, "header": header, "footer": footer,
		"urls": map[string]string{"save": "/design/d/x/form-save", "preview": "/documents/x/revisions/1/preview.pdf"}}
	out := renderPage(t, tmpl, "design_form", designFormData{BaseData: BaseData{Lang: "de"}, Boot: boot, Name: "Prüfung", Number: "FA-1", Rev: 1, Alt: "/documents/x/revisions/1/edit?alt=1", Detail: "/documents/x"})
	for _, want := range []string{`id="df-boot"`, `id="df-canvas"`, `id="df-save"`, "pdh-designer-form.js", "pdh-designer.js", "pdh-design-form.css", "FA-1 Prüfung", "in.sign", "?alt=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	js := readStatic(t, "../../web/static/ui/pdh-designer-form.js")
	if strings.Contains(js, "{{") || strings.Contains(js, "}}") {
		t.Error("pdh-designer-form.js darf keine Vorlagen-Syntax tragen")
	}
}

func TestFormIDsStable(t *testing.T) {
	def := formSampleDef()
	def.Pages[0].Body[1].ID = "e1_3" // eigene Kennung, die einer festen gleicht: die feste weicht aus
	pages, _, _ := formBody(def)
	seen := map[string]bool{}
	for _, p := range pages {
		for _, e := range p {
			if seen[e.ID] {
				t.Errorf("Kennung %q doppelt", e.ID)
			}
			seen[e.ID] = true
		}
	}
	if formOldIDs(def)["e1_3"].Type != protocol.ElLine {
		t.Error("die eigene Kennung gehört dem Objekt, das sie trägt")
	}
}

// Der Dokumentenkopf des Ausfüllformulars: gewählt wird gesetzt, ohne Angabe (alte offene Seite) bleibt er, Unsinn wird abgelehnt.
func TestMergeFormDocHeader(t *testing.T) {
	old := formSampleDef()
	old.Header.Style = document.HeaderCompact
	in := formRoundTrip(t, old)
	if m, err := mergeFormDefinition(old, in, nil); err != nil || m.Header.Style != document.HeaderCompact {
		t.Fatalf("ohne Angabe unverändert: %v %+v", err, m.Header)
	}
	st := document.HeaderISO
	in.DocHeader = &st
	if m, err := mergeFormDefinition(old, in, nil); err != nil || m.Header.Style != document.HeaderISO {
		t.Fatalf("ISO-Kopf: %v %+v", err, m.Header)
	}
	bad := "x"
	in.DocHeader = &bad
	if _, err := mergeFormDefinition(old, in, nil); err == nil {
		t.Error("ein unbekannter Dokumentenkopf darf nicht gespeichert werden")
	}
}

// Seitenzahl und Datum dürfen auch im Inhalt stehen.
func TestValidatePageNumberInBody(t *testing.T) {
	for k, def := range map[document.Kind]document.Definition{
		document.KindProtocolMaintenance: document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance)),
		document.KindFormFill:            formSampleDef(),
	} {
		def.Pages[0].Body = append(def.Pages[0].Body, protocol.Element{Type: protocol.ElPageNumber, X: 0, Y: 250, W: 40, H: 5},
			protocol.Element{Type: protocol.ElDate, X: 45, Y: 250, W: 40, H: 5})
		if p := document.Validate(k, def); len(p) != 0 {
			t.Errorf("%s: %v", k, p)
		}
	}
}
