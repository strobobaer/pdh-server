package document

import (
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

func twoPageDef() Definition {
	return Definition{Schema: 1, Format: A4Portrait, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: "standard", Margin: 15}, {Key: "anhang", Margin: 25, HeaderH: 10}},
		Pages: []Page{{Master: "standard", Body: []protocol.Element{{Type: protocol.ElText, Text: "eins", W: 50, H: 5}}},
			{Master: "anhang", Body: []protocol.Element{{Type: protocol.ElText, Text: "zwei", W: 50, H: 5}}}}}
}

func TestProtocolTemplatePages(t *testing.T) {
	d := twoPageDef()
	tpl, err := d.ProtocolTemplate("k", protocol.KindMaintenance, "n")
	if err != nil || len(tpl.More) != 0 || tpl.Body[0].Text != "eins" {
		t.Fatalf("ohne „alle Seiten“ druckt nur die erste: %v %+v", err, tpl)
	}
	d.AllPages = true
	tpl, _ = d.ProtocolTemplate("k", protocol.KindMaintenance, "n")
	if len(tpl.More) != 1 || tpl.More[0].Margin != 25 || tpl.More[0].HeaderH != 10 || tpl.More[0].Body[0].Text != "zwei" {
		t.Fatalf("zweite Seitenart fehlt: %+v", tpl.More)
	}
	d.AllPages = false
	d.Pages = append(d.Pages, Page{Master: "standard", Body: []protocol.Element{}})
	tpl, _ = d.ProtocolTemplate("k", protocol.Kind(KindFormFill), "n")
	if len(tpl.More) != 1 {
		t.Fatalf("Ausfüllformular: alle Seiten mit Inhalt, war %d", len(tpl.More))
	}
}

func TestPrintFieldsDoNotChangeOldFingerprint(t *testing.T) {
	b, err := Canonical(twoPageDef())
	if err != nil || strings.Contains(string(b), "all_pages") || strings.Contains(string(b), `"cols"`) || strings.Contains(string(b), `"gap"`) {
		t.Fatalf("neue Angaben ändern alte Fingerabdrücke: %s %v", b, err)
	}
}

func repeatDef(els ...protocol.Element) Definition {
	d := twoPageDef()
	d.Pages = []Page{{Master: "standard", Body: els}}
	return d
}

func TestValidateRepeat(t *testing.T) {
	frame := protocol.Element{Type: protocol.ElRepeat, Source: "checklist", W: 85, H: 20, Cols: 2, Gap: 5}
	inside := protocol.Element{Type: protocol.ElText, Text: "{label}: {result}", W: 60, H: 5}
	field := protocol.Element{Type: protocol.ElField, Field: "rating", Y: 6, W: 60, H: 5}
	if p := Validate(KindProtocolMaintenance, repeatDef(frame, inside, field)); len(p) != 0 {
		t.Fatalf("gültig: %v", p)
	}
	bad := func(want string, els ...protocol.Element) {
		t.Helper()
		for _, p := range Validate(KindProtocolMaintenance, repeatDef(els...)) {
			if strings.Contains(p.Text, want) {
				return
			}
		}
		t.Fatalf("%q fehlt: %v", want, Validate(KindProtocolMaintenance, repeatDef(els...)))
	}
	bad("gibt es nicht", protocol.Element{Type: protocol.ElRepeat, Source: "nix", W: 80, H: 20})
	bad("Platzhalter {label}", inside)
	bad("teilweise", frame, protocol.Element{Type: protocol.ElText, Text: "x", Y: 18, W: 50, H: 5})
	bad("nicht in einem Wiederholbereich", frame, protocol.Element{Type: protocol.ElTable, Source: "actions", W: 50, H: 5})
	bad("nebeneinander", protocol.Element{Type: protocol.ElRepeat, Source: "checklist", W: 100, H: 20, Cols: 2})
	bad("höher als eine Seite", protocol.Element{Type: protocol.ElRepeat, Source: "checklist", W: 100, H: 290})
	bad("überschneiden", frame, protocol.Element{Type: protocol.ElRepeat, Source: "actions", Y: 10, W: 80, H: 20}, inside)
	var many []protocol.Element
	for i := 0; i <= maxRepeats; i++ {
		many = append(many, protocol.Element{Type: protocol.ElRepeat, Source: "checklist", Y: float64(i * 10), W: 50, H: 8})
	}
	if CheckLimits(repeatDef(many...)) == nil {
		t.Fatal("Grenze der Wiederholbereiche fehlt")
	}
	if CheckLimits(repeatDef(protocol.Element{Type: protocol.ElRepeat, W: 50, H: 8, Cols: 11})) == nil {
		t.Fatal("Spaltengrenze fehlt")
	}
}

func TestRepeatColumnsReachRenderer(t *testing.T) {
	d := repeatDef(protocol.Element{Type: protocol.ElRepeat, Source: "times", W: 80, H: 10})
	tpl, _ := d.ProtocolTemplate("k", protocol.KindTime, "n")
	if len(tpl.Body[0].Columns) == 0 || len(d.Pages[0].Body[0].Columns) != 0 {
		t.Fatalf("Spalten: %+v / Definition unverändert: %+v", tpl.Body[0].Columns, d.Pages[0].Body[0].Columns)
	}
}

func TestInheritAllPages(t *testing.T) {
	base := twoPageDef()
	def := twoPageDef()
	def.AllPages = true
	ov := Diff(base, def, Open{})
	if ov.Empty() || !Resolve(base, ov, Open{}).AllPages {
		t.Fatalf("Abweichung geht verloren: %+v", ov)
	}
	base.Locked = []string{LockPages}
	if len(CheckLocked(base, def, Open{})) == 0 || Resolve(base, ov, Open{}).AllPages {
		t.Fatal("gesperrter Seitenaufbau lässt sich umgehen")
	}
}

// Die Höhe zählt wie beim Zeichnen: mit Dokumentenkopf gehen auch die 2 mm darunter ab.
func TestValidateRepeatHeightWithDocHeader(t *testing.T) {
	d := repeatDef(protocol.Element{Type: protocol.ElRepeat, Source: "checklist", W: 80, H: 297 - 21 - docHeaderHeight[HeaderISO] - 1})
	d.Header.Style = HeaderISO
	for _, p := range Validate(KindProtocolMaintenance, d) {
		if strings.Contains(p.Text, "höher als eine Seite") {
			return
		}
	}
	t.Fatal("zu hoher Rahmen angenommen")
}

// „Alle Seiten drucken“ wird nur angeboten, wo es wirkt.
func TestPagesChoice(t *testing.T) {
	for k, want := range map[Kind]bool{KindProtocolMaintenance: true, KindProtocolTime: true, formKindOrder[0]: true,
		KindFormFill: false, KindScheduleShift: false, KindMailTest: false, KindSlide: false, KindLetterheadPortrait: false, KindLabelPart: false} {
		if got := PagesChoice(k); got != want {
			t.Errorf("%s: %v", k, got)
		}
	}
}
