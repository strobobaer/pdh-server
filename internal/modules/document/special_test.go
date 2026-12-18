package document

import (
	"reflect"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

func textsOf(els []protocol.Element) []string {
	var out []string
	for _, e := range els {
		if e.Text != "" {
			out = append(out, e.Text)
		}
	}
	return out
}

func TestDefaultDefinitionsAreValid(t *testing.T) {
	for _, k := range []Kind{KindScheduleShift, KindMailProtocol, KindMailGeneral} {
		def, ok := DefaultDefinition(k)
		if !ok {
			t.Fatalf("%s: keine mitgelieferte Definition", k)
		}
		if p := Validate(k, def); len(p) != 0 {
			t.Errorf("%s: %v", k, p)
		}
		if err := CheckLimits(def); err != nil {
			t.Errorf("%s: %v", k, err)
		}
		// Speichern und Lesen ändert nichts (Fingerabdruck stabil)
		raw, err := Canonical(def)
		if err != nil {
			t.Fatal(err)
		}
		back, err := Decode(raw)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if !reflect.DeepEqual(def, back) {
			t.Errorf("%s: Hin und zurück ergibt etwas anderes", k)
		}
	}
}

func TestShiftValidation(t *testing.T) {
	def := DefaultShiftDefinition()
	def.Plan.Legend = []string{"under", "gibt-es-nicht"}
	if len(Validate(KindScheduleShift, def)) == 0 {
		t.Error("unbekannter Legendeneintrag angenommen")
	}
	def = DefaultShiftDefinition()
	def.Pages[0].Body = nil
	if len(Validate(KindScheduleShift, def)) == 0 {
		t.Error("ohne Planraster angenommen")
	}
	def = DefaultShiftDefinition()
	def.Pages[0].Body = append(def.Pages[0].Body, def.Pages[0].Body[0])
	if len(Validate(KindScheduleShift, def)) == 0 {
		t.Error("zwei Planraster angenommen")
	}
	def = DefaultShiftDefinition()
	def.Plan.Title = "A\nB"
	if len(Validate(KindScheduleShift, def)) == 0 {
		t.Error("Zeilenumbruch im Titel angenommen")
	}
	def = DefaultShiftDefinition()
	def.Format = A4Portrait
	if len(Validate(KindScheduleShift, def)) == 0 {
		t.Error("Hochformat angenommen")
	}
	def = DefaultShiftDefinition()
	def.Format = FormatA3Landscape
	if p := Validate(KindScheduleShift, def); len(p) != 0 {
		t.Errorf("A3 quer abgelehnt: %v", p)
	}
	// das Planraster gibt es nur beim Schichtplan
	if p := Validate(KindProtocolTime, Definition{Schema: 1, Format: A4Portrait, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: "standard", Margin: 15}}, Pages: []Page{{Master: "standard", Body: DefaultShiftDefinition().Pages[0].Body}}}); len(p) == 0 {
		t.Error("Planraster im Protokoll angenommen")
	}
}

func TestMailValidationAndRender(t *testing.T) {
	def, _ := DefaultDefinition(KindMailProtocol)
	def.Mail.Paragraphs = append(def.Mail.Paragraphs, "{Unbekannt}")
	if len(Validate(KindMailProtocol, def)) == 0 {
		t.Error("unbekannte Variable angenommen")
	}
	def, _ = DefaultDefinition(KindMailProtocol)
	def.Mail.Subject = "A\r\nBcc: x@example.com"
	if len(Validate(KindMailProtocol, def)) == 0 {
		t.Error("Zeilenumbruch im Betreff angenommen")
	}
	def, _ = DefaultDefinition(KindMailGeneral)
	def.Mail.Subject = "x"
	if len(Validate(KindMailGeneral, def)) == 0 {
		t.Error("Text in der allgemeinen Vorlage angenommen")
	}
	// Werte werden maskiert und nicht erneut ausgewertet
	s, b := RenderMail(MailSpec{Subject: "{Titel}", Paragraphs: []string{"<{Titel}>"}}, map[string]string{"Titel": "A & {Nummer} <b>"})
	if s != "A & {Nummer} <b>" || b != "<p>&lt;A &amp; {Nummer} &lt;b&gt;&gt;</p>" {
		t.Errorf("%q / %q", s, b)
	}
}

func TestFirmenkopfMasterHasLetterhead(t *testing.T) {
	m := FirmenkopfMaster()
	if m.Key != MasterFirmenkopf || m.HeaderH != 29 || len(m.Header) == 0 || len(m.Footer) == 0 {
		t.Fatalf("%+v", m)
	}
	all := strings.Join(append(textsOf(m.Header), textsOf(m.Footer)...), " ")
	for _, want := range []string{"{company_line}", "{company_address}", "{legal_line}", "{doc_name}"} {
		if !strings.Contains(all, want) {
			t.Errorf("%s fehlt im Firmenkopf", want)
		}
	}
	// als Master eines Protokolls gültig
	def := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	def.Masters = append(def.Masters, m)
	def.Pages[0].Master = MasterFirmenkopf
	if p := Validate(KindProtocolMaintenance, def); len(p) != 0 {
		t.Errorf("Firmenkopf im Wartungsprotokoll: %v", p)
	}
}
