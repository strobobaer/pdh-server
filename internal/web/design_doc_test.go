package web

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// docSampleDefs: die mitgelieferten Definitionen der Arten dieses Pakets (Protokolle, Scheine) samt einer „reichen“ Definition mit allen
// Objektarten, zwei Seiten, Dokumentenkopf, bedingten Objekten und den Stilfeldern des PDF-Zeichners.
func docSampleDefs() map[document.Kind]document.Definition {
	out := map[document.Kind]document.Definition{}
	for _, k := range []document.Kind{document.KindProtocolMaintenance, document.KindProtocolTime} {
		info, _ := document.Info(k)
		out[k] = document.FromProtocolTemplate(protocol.Builtin(info.Protocol))
	}
	for _, k := range document.FormKinds() {
		info, _ := document.Info(k)
		out[k] = document.FromProtocolTemplate(info.Builtin())
	}
	rich := document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	m := &rich.Masters[0]
	m.Header = []protocol.Element{{Type: protocol.ElText, Text: "{company_line}", X: 0, Y: 0, W: 120, H: 6, Style: protocol.Style{Size: 9, Bold: true, Gray: 90}}}
	m.Footer = []protocol.Element{{Type: protocol.ElPageNumber, X: 0, Y: 0, W: 40, H: 5, Style: protocol.Style{Size: 8.5}}, {Type: protocol.ElDate, X: 120, Y: 0, W: 40, H: 5}}
	m.HeaderH, m.FooterH = 12, 10
	rich.Header = document.HeaderSpec{Style: document.HeaderISO}
	rich.Pages = []document.Page{{Master: m.Key, Body: []protocol.Element{
		{Type: protocol.ElText, Text: "{doc_name}", X: 0, Y: 0, W: 180, H: 8, Style: protocol.Style{Size: 14, Bold: true, Underline: true, KeepWithNext: true}},
		{Type: protocol.ElField, Text: "Nummer", Field: "doc_number", X: 105, Y: 20, W: 70, H: 6, Style: protocol.Style{Size: 10.25, Italic: true, Align: "right"}, When: "doc_number", HideEmpty: true},
		{Type: protocol.ElKPI, Field: "doc_number", Text: "Nummer", X: 0, Y: 30, W: 60, H: 16},
		{Type: protocol.ElImage, Field: "logo", X: 0, Y: 50, W: 40, H: 16},
		{Type: protocol.ElLine, X: 0, Y: 70, W: 180, H: 0.5},
		{Type: protocol.ElBox, X: 0, Y: 74, W: 100, H: 10},
		{Type: protocol.ElSignature, Text: "Erstellt|Geprüft", X: 0, Y: 90, W: 180, H: 18},
		{Type: protocol.ElHistory, X: 0, Y: 112, W: 180, H: 20},
	}}, {Master: m.Key, Body: []protocol.Element{{Type: protocol.ElText, Text: "Seite zwei", X: 0, Y: 0, W: 100, H: 6}}}}
	out["rich"] = rich
	return out
}

func docRoundTrip(t *testing.T, def document.Definition) docSaveIn {
	t.Helper()
	pages, header, footer := formBody(def)
	body := map[string]any{"header": kernRound(header), "footer": kernRound(footer)}
	var ps []map[string]any
	for _, p := range pages {
		ps = append(ps, map[string]any{"body": kernRound(p)})
	}
	body["pages"] = ps
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var in docSaveIn
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

// Gleichheitsnachweis: Öffnen und Speichern ohne Änderung ändert an der Definition nichts außer den Kennungen der Objekte.
func TestDocMergeIdentity(t *testing.T) {
	for name, old := range docSampleDefs() {
		kind := document.KindProtocolMaintenance
		if name != "rich" {
			kind = name
		}
		merged, err := mergeDocCanvas(old, docRoundTrip(t, old))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a, _ := document.Canonical(old)
		b, _ := document.Canonical(stripFormIDs(merged))
		if !bytes.Equal(a, b) {
			t.Fatalf("%s: Definition verändert:\nalt  %s\nneu  %s", name, a, b)
		}
		if len(document.Validate(kind, old)) != len(document.Validate(kind, merged)) {
			t.Errorf("%s: die Prüfung meldet nach dem Speichern anderes: %v / %v", name, document.Validate(kind, old), document.Validate(kind, merged))
		}
		again, err := mergeDocCanvas(merged, docRoundTrip(t, merged))
		if err != nil {
			t.Fatal(err)
		}
		c, _ := document.Canonical(merged)
		d, _ := document.Canonical(again)
		if !bytes.Equal(c, d) {
			t.Errorf("%s: zweites Speichern verändert:\n%s\n%s", name, c, d)
		}
		if !document.UsesDesignerFields(merged) || document.UsesDesignerFields(old) {
			t.Errorf("%s: Zähler „im neuen Format“: alt darf nicht zählen, neu muss zählen", name)
		}
	}
}

// PDF-Gleichheit: Die Vorlage nach dem Speichern erzeugt dieselben PDF (Seitenzahl, Länge) wie vorher – bei Daten über mehrere Seiten.
// Byte für Byte ist mit dem PDF-Zeichner nicht zu haben (fpdf ordnet Schriftobjekte je Lauf anders); die Vorlage selbst ist gleich.
func TestDocPDFEqual(t *testing.T) {
	for name, old := range docSampleDefs() {
		if name == "rich" {
			continue
		}
		info, _ := document.Info(name)
		var tpl protocol.Template
		var datas []protocol.Data
		if info.Builtin != nil {
			tpl = info.Builtin()
			for _, rows := range []int{0, 3, 80} {
				datas = append(datas, info.Sample(rows))
			}
		} else {
			tpl = protocol.Builtin(info.Protocol)
			src := "checklist"
			if info.Protocol == protocol.KindTime {
				src = "times"
			}
			for _, rows := range []int{0, 3, 120} {
				data := protocol.Data{Fields: map[string]string{"title": "Presse 1", "date": "01.02.2027", "infra": "Halle › Presse", "executor": "Tim Technik"}, Tables: map[string]protocol.Table{}}
				tb := protocol.Table{Empty: "Nichts erfasst."}
				for i := 0; i < rows; i++ {
					tb.Rows = append(tb.Rows, protocol.Row{Cells: map[string]string{"nr": "1", "label": "Ölstand prüfen", "result": "erledigt", "rating": "i. O.", "date": "01.02.", "ref": "Wartung"}, Tone: "ok"})
				}
				data.Tables[src] = tb
				datas = append(datas, data)
			}
		}
		merged, err := mergeDocCanvas(old, docRoundTrip(t, old))
		if err != nil {
			t.Fatal(err)
		}
		a, err := old.ProtocolTemplate(tpl.Key, tpl.Kind, tpl.Name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := merged.ProtocolTemplate(tpl.Key, tpl.Kind, tpl.Name)
		if err != nil {
			t.Fatal(err)
		}
		// die Kennungen sind das Einzige, was neu ist: ohne sie ist die Vorlage gleich
		bs, _ := json.Marshal(stripTplIDs(b))
		as, _ := json.Marshal(a)
		if !bytes.Equal(as, bs) {
			t.Fatalf("%s: Vorlage verändert:\n%s\n%s", name, as, bs)
		}
		for _, d := range datas {
			for _, s := range []protocol.Stamp{{Draft: true, Number: "X-1", Version: 1}, {Number: "X-1", Version: 2, ReleasedBy: "Max Muster", ReleasedAt: time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)}} {
				pa, err := protocol.Render(a, d, s)
				if err != nil {
					t.Fatal(err)
				}
				pb, err := protocol.Render(b, d, s)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Count(pa, []byte("/Type /Page\n")) != bytes.Count(pb, []byte("/Type /Page\n")) || abs(len(pa)-len(pb)) > 64 {
					t.Fatalf("%s: PDF weicht ab (%d / %d Byte)", name, len(pa), len(pb))
				}
			}
		}
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func stripTplIDs(t protocol.Template) protocol.Template {
	for _, l := range [][]protocol.Element{t.Header, t.Body, t.Footer} {
		for i := range l {
			l[i].ID = ""
		}
	}
	return t
}

func TestDocMergeHeaderReflowAndPages(t *testing.T) {
	old := docSampleDefs()["rich"]
	in := docRoundTrip(t, old)
	st := document.HeaderCompact
	in.DocHeader = &st
	m, err := mergeDocCanvas(old, in)
	if err != nil || m.Header.Style != document.HeaderCompact {
		t.Fatalf("Dokumentenkopf: %v %+v", err, m.Header)
	}
	bad := "wild"
	in.DocHeader = &bad
	if _, err := mergeDocCanvas(old, in); err == nil {
		t.Error("ein unbekannter Dokumentenkopf darf nicht gespeichert werden")
	}
	in = docRoundTrip(t, old)
	in.Pages = nil
	if _, err := mergeDocCanvas(old, in); err == nil {
		t.Error("ohne Seite darf nichts gespeichert werden")
	}
	in = docRoundTrip(t, old)
	b := in.Pages[0].Body
	b[0], b[2] = b[2], b[0]
	in.Reflow = true
	m, err = mergeDocCanvas(old, in)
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
	if len(m.Pages) != 2 || m.Pages[1].Body[0].Text != "Seite zwei" {
		t.Errorf("Seiten: %+v", m.Pages)
	}
}

func TestDocDesignable(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance)}
	def := docSampleDefs()["rich"]
	if docDesignable(doc, def) != "" {
		t.Error("ein Protokoll mit einem Master ist bearbeitbar")
	}
	doc.BaseID = "x"
	if docDesignable(doc, def) == "" {
		t.Error("eine Ableitung bearbeitet der alte Editor")
	}
	doc.BaseID = ""
	d2 := def
	d2.Masters = append(append([]document.Master(nil), def.Masters...), document.Master{Key: "zweit"})
	if docDesignable(doc, d2) != "" {
		t.Error("ein zweiter, von keiner Seite genutzter Master bleibt unberührt und stört nicht")
	}
	d2b := d2
	d2b.Pages = append(append([]document.Page(nil), d2.Pages...), document.Page{Master: "zweit", Body: []protocol.Element{}})
	if docDesignable(doc, d2b) == "" {
		t.Error("Seiten mit verschiedenen Mastern bearbeitet der alte Editor")
	}
	d3 := docSampleDefs()["rich"]
	d3.Locked = []string{"header"}
	d4 := docSampleDefs()["rich"]
	d4.Pages[0].Body[0].Lock = true
	if docDesignable(doc, d3) != "" || docDesignable(doc, d4) != "" || !docHasLocks(d3) || !docHasLocks(d4) || docHasLocks(def) {
		t.Error("gesperrte Teile erkennt docHasLocks; ob der Designer die Firmenvorlage ändert, entscheidet docLockGuard (mit den Ableitungen)")
	}
	if docDesignable(&document.Document{Kind: string(document.KindFormFill)}, def) == "" || docDesignable(&document.Document{Kind: string(document.KindSlide)}, def) == "" {
		t.Error("Formulare, Etiketten und Folien gestaltet ein anderes Profil")
	}
	plan, _ := document.DefaultDefinition(document.KindScheduleShift)
	if docDesignable(&document.Document{Kind: string(document.KindScheduleShift)}, plan) != "" {
		t.Error("der mitgelieferte Schichtplan ist bearbeitbar")
	}
	plan.Plan = nil
	if docDesignable(&document.Document{Kind: string(document.KindScheduleShift)}, plan) == "" {
		t.Error("ein Schichtplan ohne Einstellungen bearbeitet der alte Editor")
	}
}

// Schichtplan und Mail: Öffnen und Speichern ohne Änderung ändert die Definition nicht.
func TestDocMergePlanAndMailIdentity(t *testing.T) {
	plan, _ := document.DefaultDefinition(document.KindScheduleShift)
	in := docSaveIn{Plan: plan.Plan, Size: "a4"}
	raw, _ := json.Marshal(in)
	_ = json.Unmarshal(raw, &in)
	m, err := mergeDocPlan(plan, in)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := document.Canonical(plan)
	b, _ := document.Canonical(m)
	if !bytes.Equal(a, b) {
		t.Errorf("Schichtplan verändert:\n%s\n%s", a, b)
	}
	if shiftDocTemplateFromPlan(*plan.Plan) != shiftDocTemplateFromPlan(*m.Plan) {
		t.Error("die Vorlage des Schichtplan-PDF hat sich verändert")
	}
	// Format, Legende in fester Reihenfolge, Überschrift
	p := *plan.Plan
	p.Legend = []string{document.LegendVacation, "unfug", document.LegendUnder}
	p.Title = "  Plan Halle "
	m, err = mergeDocPlan(plan, docSaveIn{Plan: &p, Size: "a3"})
	if err != nil || m.Format != document.FormatA3Landscape || m.Plan.Title != "Plan Halle" ||
		strings.Join(m.Plan.Legend, ",") != document.LegendUnder+","+document.LegendVacation {
		t.Errorf("Schichtplan ändern: %v %+v %+v", err, m.Format, m.Plan)
	}
	p.Title = strings.Repeat("x", 81)
	if _, err = mergeDocPlan(plan, docSaveIn{Plan: &p}); err == nil {
		t.Error("zu lange Überschrift")
	}
	if _, err = mergeDocPlan(plan, docSaveIn{}); err == nil {
		t.Error("ohne Einstellungen darf nichts gespeichert werden")
	}
	if _, err = mergeDocPlan(plan, docSaveIn{Plan: plan.Plan, Size: "a0"}); err == nil {
		t.Error("unbekanntes Format")
	}
	if ps := document.Validate(document.KindScheduleShift, m); len(ps) > 0 {
		t.Errorf("gespeicherter Plan ungültig: %v", ps)
	}
	for _, k := range []document.Kind{document.KindMailProtocol, document.KindMailGeneral, document.KindMailNotify, document.KindMailReset, document.KindMailTest} {
		def, _ := document.DefaultDefinition(k)
		mi := *def.Mail
		mi.Paragraphs = append([]string(nil), mi.Paragraphs...)
		got, err := mergeDocMail(def, k, docSaveIn{Mail: &mi})
		if err != nil {
			t.Fatal(err)
		}
		a, _ := document.Canonical(def)
		b, _ := document.Canonical(got)
		if !bytes.Equal(a, b) {
			t.Errorf("%s verändert:\n%s\n%s", k, a, b)
		}
		sa, ba := document.RenderMail(*def.Mail, map[string]string{"Art": "A", "Nummer": "N", "Titel": "T", "Freigabe": "F", "Firma": "X", "App": "PDH", "Name": "Y", "Link": "L", "Knopf": "<p>K</p>", "Zeit": "Z", "Von": "V", "Betreff": "B", "BetreffApp": "BA", "Meldung": "M"})
		sb, bb := document.RenderMail(*got.Mail, map[string]string{"Art": "A", "Nummer": "N", "Titel": "T", "Freigabe": "F", "Firma": "X", "App": "PDH", "Name": "Y", "Link": "L", "Knopf": "<p>K</p>", "Zeit": "Z", "Von": "V", "Betreff": "B", "BetreffApp": "BA", "Meldung": "M"})
		if sa != sb || ba != bb {
			t.Errorf("%s: die Mail sieht anders aus", k)
		}
		if ps := document.Validate(k, got); len(ps) > 0 {
			t.Errorf("%s: gespeicherte Mail ungültig: %v", k, ps)
		}
	}
	// Absätze: Zeilenumbrüche werden getrennt, leere entfallen; „Absender und Fußzeile“ hat keinen Text
	def, _ := document.DefaultDefinition(document.KindMailTest)
	got, err := mergeDocMail(def, document.KindMailTest, docSaveIn{Mail: &document.MailSpec{Subject: " Hallo ", Paragraphs: []string{"a\r\n\nb", "  ", " c "}, Footer: true}})
	if err != nil || got.Mail.Subject != "Hallo" || strings.Join(got.Mail.Paragraphs, "|") != "a|b|c" || got.Mail.Sender {
		t.Errorf("Mail ändern: %v %+v", err, got.Mail)
	}
	def, _ = document.DefaultDefinition(document.KindMailGeneral)
	got, err = mergeDocMail(def, document.KindMailGeneral, docSaveIn{Mail: &document.MailSpec{Subject: "x", Paragraphs: []string{"y"}, Footer: true}})
	if err != nil || got.Mail.Subject != "" || len(got.Mail.Paragraphs) != 0 {
		t.Errorf("Absender und Fußzeile tragen keinen Text: %v %+v", err, got.Mail)
	}
	if _, err = mergeDocMail(def, document.KindMailGeneral, docSaveIn{}); err == nil {
		t.Error("ohne Einstellungen darf nichts gespeichert werden")
	}
}

func TestDocKindsAndProfiles(t *testing.T) {
	want := map[document.Kind]string{
		document.KindProtocolMaintenance: document.DesignCanvas, document.KindProtocolTime: document.DesignCanvas,
		document.KindFormIssue: document.DesignCanvas, document.KindFormWork: document.DesignCanvas, document.KindFormInspection: document.DesignCanvas,
		document.KindScheduleShift: document.DesignPlan,
		document.KindMailProtocol:  document.DesignMail, document.KindMailGeneral: document.DesignMail, document.KindMailNotify: document.DesignMail,
		document.KindMailReset: document.DesignMail, document.KindMailTest: document.DesignMail,
		document.KindFormFill: "", document.KindSlide: "", document.KindLabelPart: "",
	}
	for k, w := range want {
		if got := document.DesignKind(k); got != w {
			t.Errorf("DesignKind(%s) = %q, erwartet %q", k, got, w)
		}
	}
	for _, k := range document.Kinds() {
		if document.DesignKind(k) == "" && !document.IsFill(k) && !document.IsLabel(k) {
			t.Errorf("Art %s wird von keinem Profil gestaltet", k)
		}
	}
}

func TestDesignDocNodeLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden – Logiktests (pdh-designer-special.test.mjs) übersprungen")
	}
	out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-designer-special.test.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// Die Seiten rendern mit allen Teilen (Kern, Skript, Datenblock, Texte) und tragen keine Vorlagen-Syntax im Skript.
func TestDesignDocPagesRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	def := docSampleDefs()["rich"]
	pages, header, footer := formBody(def)
	boot := map[string]any{"doc": "00000000-0000-0000-0000-000000000001", "profile": "doc", "pages": pages, "header": header, "footer": footer, "elements": document.ElementsFor(document.KindProtocolMaintenance),
		"urls": map[string]string{"save": "/design/d/x/doc-save", "preview": "/documents/x/revisions/1/preview.pdf"}}
	out := renderPage(t, tmpl, "design_form", designDocData{BaseData: BaseData{Lang: "de"}, Boot: boot, Name: "Wartung", Number: "FB-1", Rev: 1, Alt: "/documents/x/revisions/1/edit?alt=1", Detail: "/documents/x", Title: "Protokoll gestalten"})
	for _, want := range []string{`id="df-boot"`, `id="df-canvas"`, "Protokoll gestalten", "pdh-designer-form.js", "FB-1 Wartung", "?alt=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite des Protokolls enthält %q nicht", want)
		}
	}
	plan, _ := document.DefaultDefinition(document.KindScheduleShift)
	sb := map[string]any{"doc": "00000000-0000-0000-0000-000000000001", "kind": "schedule.shift", "plan": plan.Plan, "size": "a4",
		"urls": map[string]string{"save": "/design/d/x/doc-save", "preview": "/documents/x/revisions/1/preview.pdf"}}
	out = renderPage(t, tmpl, "design_special", designDocData{BaseData: BaseData{Lang: "de"}, Boot: sb, Name: "Plan", Number: "FB-2", Rev: 1, Alt: "/documents/x/revisions/1/edit?alt=1", Detail: "/documents/x", Title: "Schichtplan gestalten", Plan: true})
	for _, want := range []string{`id="ds-boot"`, `id="ds-preview"`, `id="ds-save"`, "pdh-designer-special.js", "pdh-design-special.css", "FB-2 Plan", "Schichtplan gestalten"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite des Schichtplans enthält %q nicht", want)
		}
	}
	for _, f := range []string{"pdh-designer-special.js", "pdh-designer-form.js"} {
		js := readStatic(t, "../../web/static/ui/"+f)
		if strings.Contains(js, "{{") || strings.Contains(js, "}}") {
			t.Errorf("%s darf keine Vorlagen-Syntax tragen", f)
		}
	}
}

// „Alle Seiten drucken“: ohne Angabe bleibt die Wahl, mit Angabe gilt sie; die Objekte eines Wiederholbereichs behalten Spalten und Abstand.
func TestDocMergeAllPagesAndRepeat(t *testing.T) {
	old := docSampleDefs()["rich"]
	old.AllPages = true
	in := docRoundTrip(t, old)
	m, err := mergeDocCanvas(old, in)
	if err != nil || !m.AllPages {
		t.Fatalf("ohne Angabe: %v %v", err, m.AllPages)
	}
	off := false
	in.AllPages = &off
	in.Pages[0].Body = append(in.Pages[0].Body, protocol.Element{Type: protocol.ElRepeat, Source: "parts", W: 80, H: 20, Cols: 2, Gap: 3},
		protocol.Element{Type: protocol.ElText, Text: "x", W: 40, H: 6, Cols: 2, Gap: 3})
	m, err = mergeDocCanvas(old, in)
	if err != nil || m.AllPages {
		t.Fatalf("mit Angabe: %v %v", err, m.AllPages)
	}
	b := m.Pages[0].Body
	rep, other := b[len(b)-2], b[len(b)-1]
	if rep.Cols != 2 || rep.Gap != 3 || other.Cols != 0 || other.Gap != 0 {
		t.Errorf("Spalten/Abstand: %+v / %+v", rep, other)
	}
}

// Seitenbedingung und Gruppierung: Speichern übernimmt sie, ohne Angabe bleibt die Bedingung; die erste Seite hat keine.
func TestDocMergePageConditionAndGroup(t *testing.T) {
	old := docSampleDefs()["rich"]
	old.Pages[1].When = "notes"
	in := docRoundTrip(t, old)
	m, err := mergeDocCanvas(old, in)
	if err != nil || m.Pages[1].When != "notes" {
		t.Fatalf("ohne Angabe: %v %q", err, m.Pages[1].When)
	}
	when, none := "parts", ""
	in.Pages[0].When, in.Pages[1].When = &when, &when
	in.Pages[0].Body = append(in.Pages[0].Body, protocol.Element{Type: protocol.ElTable, Source: "parts", W: 80, H: 20, GroupBy: "name", GroupSum: "qty"},
		protocol.Element{Type: protocol.ElText, Text: "x", W: 40, H: 6, GroupBy: "name", GroupSum: "qty"})
	m, err = mergeDocCanvas(old, in)
	if err != nil || m.Pages[0].When != "" || m.Pages[1].When != "parts" {
		t.Fatalf("mit Angabe: %v %q %q", err, m.Pages[0].When, m.Pages[1].When)
	}
	b := m.Pages[0].Body
	table, other := b[len(b)-2], b[len(b)-1]
	if table.GroupBy != "name" || table.GroupSum != "qty" || other.GroupBy != "" || other.GroupSum != "" {
		t.Errorf("Gruppierung: %+v / %+v", table, other)
	}
	in.Pages[1].When = &none
	if m, err = mergeDocCanvas(old, in); err != nil || m.Pages[1].When != "" {
		t.Errorf("Bedingung entfernen: %v %q", err, m.Pages[1].When)
	}
}
