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
	for _, k := range []Kind{KindScheduleShift, KindMailProtocol, KindMailGeneral, KindMailNotify, KindMailReset, KindMailTest} {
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
	def.Format = Format{Size: "A3", Orientation: "P", W: 297, H: 420}
	if len(Validate(KindScheduleShift, def)) == 0 {
		t.Error("A3 hoch angenommen")
	}
	if p := Validate(KindScheduleShift, Reformat(DefaultShiftDefinition(), A4Portrait)); len(p) != 0 {
		t.Errorf("A4 hoch abgelehnt: %v", p)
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

func TestMailNotifyKinds(t *testing.T) {
	for _, k := range []Kind{KindMailNotify, KindMailReset, KindMailTest} {
		if !IsMailText(k) || !IsSpecial(k) {
			t.Errorf("%s: kein Mail-Text", k)
		}
		def, _ := DefaultDefinition(k)
		if !def.Mail.Equal(DefaultMailSpec(k)) {
			t.Errorf("%s: Vorgabe weicht ab", k)
		}
		// jede Variable der Vorgabe gibt es
		for _, p := range append([]string{def.Mail.Subject}, def.Mail.Paragraphs...) {
			for _, v := range mailVarRe.FindAllStringSubmatch(p, -1) {
				if _, ok := MailVars(k)[v[1]]; !ok {
					t.Errorf("%s: Variable %s fehlt", k, v[1])
				}
			}
		}
		// ohne Betreff abgelehnt
		def.Mail.Subject = " "
		if len(Validate(k, def)) == 0 {
			t.Errorf("%s: ohne Betreff angenommen", k)
		}
	}
	if IsMailText(KindMailGeneral) {
		t.Error("allgemeine Vorlage hat keinen Text")
	}
	// fertiges HTML nur allein in einem Absatz
	def, _ := DefaultDefinition(KindMailNotify)
	def.Mail.Paragraphs = []string{"vorher {Meldung}"}
	if len(Validate(KindMailNotify, def)) == 0 {
		t.Error("{Meldung} mitten im Text angenommen")
	}
	def.Mail.Paragraphs = []string{"{Meldung}"}
	def.Mail.Subject = "{Meldung}"
	if len(Validate(KindMailNotify, def)) == 0 {
		t.Error("{Meldung} im Betreff angenommen")
	}
	// Werte anderer Variablen werden maskiert, das fertige HTML nicht
	s, b := RenderMail(MailSpec{Subject: "{Betreff}", Paragraphs: []string{"{Meldung}", "{Link}"}},
		map[string]string{"Betreff": "<x>", "Meldung": "<b>fett</b><br>", "Link": "https://a/?b=1&c=<2>"})
	if s != "<x>" || b != "<b>fett</b><br><p>https://a/?b=1&amp;c=&lt;2&gt;</p>" {
		t.Errorf("%q / %q", s, b)
	}
	// {Meldung} der Protokoll-Mail ist nur Text (es gibt sie dort nicht)
	def, _ = DefaultDefinition(KindMailProtocol)
	def.Mail.Paragraphs = []string{"{Meldung}"}
	if len(Validate(KindMailProtocol, def)) == 0 {
		t.Error("{Meldung} in der Protokoll-Mail angenommen")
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
