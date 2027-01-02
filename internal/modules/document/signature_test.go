package document

import (
	"encoding/json"
	"strings"
	"testing"
)

func sigDoc(s *SignatureSpec) Definition {
	def, _ := DefaultDefinition(KindMailGeneral)
	m := *def.Mail
	m.Signature = s
	def.Mail = &m
	return def
}

// Ohne eigene Signatur ändert sich an gespeicherten Dokumenten nichts, auch nicht ihr Inhalt als JSON.
func TestSignatureAbsentKeepsDefinition(t *testing.T) {
	raw, err := json.Marshal(sigDoc(nil))
	if err != nil || strings.Contains(string(raw), "signature") {
		t.Fatalf("Definition ohne Signatur trägt das neue Feld: %v %s", err, raw)
	}
	s := DefaultSignature()
	if ps := Validate(KindMailGeneral, sigDoc(&s)); len(ps) > 0 {
		t.Errorf("Ausgangspunkt ungültig: %v", ps)
	}
	a, b := *sigDoc(&s).Mail, *sigDoc(nil).Mail
	if a.Equal(b) || b.Equal(a) || !a.Equal(a) {
		t.Error("Vergleich übersieht die Signatur")
	}
}

func TestSignatureValidate(t *testing.T) {
	bad := map[string]SignatureSpec{
		"leer":       {},
		"Schrift":    {Font: "comic", Blocks: []SignatureBlock{{Type: SigCompany}}},
		"Art":        {Blocks: []SignatureBlock{{Type: "html"}}},
		"Text leer":  {Blocks: []SignatureBlock{{Type: SigText, Text: " "}}},
		"Text lang":  {Blocks: []SignatureBlock{{Type: SigText, Text: strings.Repeat("ä", maxSigText+1)}}},
		"Variable":   {Blocks: []SignatureBlock{{Type: SigText, Text: "{Kennwort}"}}},
		"Angabe":     {Blocks: []SignatureBlock{{Type: SigContact, Fields: []string{"salary"}}}},
		"Farbe":      {Blocks: []SignatureBlock{{Type: SigLine, Color: "red;x:y"}}},
		"Richtung":   {Blocks: []SignatureBlock{{Type: SigCompany, Align: "X"}}},
		"Größe":      {Blocks: []SignatureBlock{{Type: SigCompany, Size: 99}}},
		"Breite":     {Blocks: []SignatureBlock{{Type: SigLogo, Width: 4000}}},
		"zwei Logos": {Blocks: []SignatureBlock{{Type: SigLogo}, {Type: SigLogo}}},
		"zu viele":   {Blocks: make([]SignatureBlock, maxSigBlocks+1)},
	}
	for name, s := range bad {
		if len(Validate(KindMailGeneral, sigDoc(&s))) == 0 {
			t.Errorf("%s: wird angenommen", name)
		}
	}
	def, _ := DefaultDefinition(KindMailTest)
	s := DefaultSignature()
	def.Mail.Signature = &s
	if len(Validate(KindMailTest, def)) == 0 {
		t.Error("eine Signatur gehört nur ins Dokument „Absender und Fußzeile“")
	}
}

func TestSignatureNormalized(t *testing.T) {
	got := SignatureSpec{Blocks: []SignatureBlock{
		{Type: SigLogo, Text: "weg", Color: "#FFFFFF", Width: 100, Bold: true},
		{Type: SigContact, Text: " Von: \r\n", Fields: []string{"email", "phone"}, Width: 9, Color: "#ABCDEF"},
	}}.Normalized()
	if b := got.Blocks[0]; b.Text != "" || b.Color != "" || b.Bold || b.Width != 100 {
		t.Errorf("Logo: %+v", b)
	}
	if b := got.Blocks[1]; b.Text != "Von:" || strings.Join(b.Fields, ",") != "phone,email" || b.Width != 0 || b.Color != "#abcdef" {
		t.Errorf("Ansprechpartner: %+v", b)
	}
}

func TestRenderSignature(t *testing.T) {
	d := SignatureData{Company: `A & <b>B</b>`, Address: "Weg 1", Phone: "1", LogoSrc: `cid:x"y`,
		Person: &SignaturePerson{Name: "<script>", Phone: "42", Email: "a@b.de"}}
	s := SignatureSpec{Font: "arial", Blocks: []SignatureBlock{
		{Type: SigContact, Text: "Kontakt:", Fields: []string{"phone"}},
		{Type: SigCompany, Color: "red;background:url(x)", Size: 9000},
		{Type: SigText, Text: "Besuch: {Firmenanschrift}\n{Firma}"},
		{Type: SigLegal}, {Type: SigLogo, Width: 9000},
	}}
	got := RenderSignature(s, d)
	for _, want := range []string{"Kontakt: &lt;script&gt; · Tel. 42", "A &amp; &lt;b&gt;B&lt;/b&gt;", "Besuch: Weg 1<br>A &amp;", "font-family:Arial", `width="400"`, "font-size:24px", "cid:x&#34;y"} {
		if !strings.Contains(got, want) {
			t.Errorf("fehlt: %s\n%s", want, got)
		}
	}
	for _, no := range []string{"<script>", "<b>", "url(", "a@b.de"} {
		if strings.Contains(got, no) {
			t.Errorf("darf nicht vorkommen: %s\n%s", no, got)
		}
	}
	// automatische Mail ohne Ansprechpartner; ohne Werte bleibt nichts, auch keine einzelne Linie
	d.Person = nil
	if strings.Contains(RenderSignature(s, d), "Kontakt:") {
		t.Error("Vorsatz steht ohne Ansprechpartner")
	}
	if got := RenderSignature(DefaultSignature(), SignatureData{}); got != "" {
		t.Errorf("leere Stammdaten: %q", got)
	}
}
