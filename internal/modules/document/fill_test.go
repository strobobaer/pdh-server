package document

import (
	"bytes"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

func fillDef(els ...protocol.Element) Definition {
	d := DefaultFillDefinition()
	d.Pages[0].Body = els
	return d
}

func inEl(t string, in protocol.Input) protocol.Element {
	return protocol.Element{Type: t, X: 0, Y: 0, W: 100, H: 10, Input: &in}
}

func problemTexts(k Kind, d Definition) string {
	var b strings.Builder
	for _, p := range Validate(k, d) {
		b.WriteString(p.Path + ": " + p.Text + "\n")
	}
	return b.String()
}

func TestFillDefaultValid(t *testing.T) {
	if p := Validate(KindFormFill, DefaultFillDefinition()); len(p) > 0 {
		t.Fatalf("Vorgabe unzulässig: %v", p)
	}
	if info, ok := Info(KindFormFill); !ok || info.Label != "Ausfüllformular" || !IsFill(KindFormFill) {
		t.Fatal("Art fehlt")
	}
	found := false
	for _, k := range Kinds() {
		found = found || k == KindFormFill
	}
	if !found {
		t.Fatal("Kinds() enthält die Art nicht")
	}
	for _, k := range FormKinds() {
		if k == KindFormFill {
			t.Fatal("Ausfüllformular ist keine Scheinart (kein mitgelieferter Schein)")
		}
	}
}

func TestFillAllInputKindsValid(t *testing.T) {
	one, ten := 1.0, 10.0
	d := fillDef(
		inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "Text", Multiline: true, Required: true}),
		inEl(protocol.ElInNumber, protocol.Input{Key: "b", Label: "Zahl", Unit: "bar", Min: &one, Max: &ten}),
		inEl(protocol.ElInDate, protocol.Input{Key: "c", Label: "Datum"}),
		inEl(protocol.ElInChoice, protocol.Input{Key: "d", Label: "Auswahl", Options: []string{"Ja", "Nein"}, Multi: false}),
		inEl(protocol.ElInCheck, protocol.Input{Key: "e", Label: "Haken", ShowIf: &protocol.ShowIf{Key: "d", Op: "eq", Value: "Ja"}}),
		inEl(protocol.ElInPhoto, protocol.Input{Key: "f", Label: "Foto", MaxPhotos: 3}),
		inEl(protocol.ElInSign, protocol.Input{Key: "g", Label: "Unterschrift", Counter: true}),
		inEl(protocol.ElInRef, protocol.Input{Key: "h", Label: "Anlage", Ref: "asset"}),
	)
	d.Fill = &FillSpec{Refs: map[string]string{RefAsset: RefRequired, RefPerson: RefAllowed}}
	if p := problemTexts(KindFormFill, d); p != "" {
		t.Fatalf("unerwartet:\n%s", p)
	}
	s := SchemaOf(d)
	if len(s.Inputs) != 8 || s.Inputs[0].Key != "a" || s.Inputs[7].Type != protocol.ElInRef {
		t.Fatalf("Schema falsch: %+v", s.Inputs)
	}
	if s.Refs[RefAsset] != RefRequired || s.Refs[RefGauge] != RefNone || s.Refs[RefPerson] != RefAllowed {
		t.Fatalf("Bezüge falsch: %v", s.Refs)
	}
	if b, err := SchemaJSON(d); err != nil || !bytes.Contains(b, []byte(`"key":"h"`)) {
		t.Fatalf("SchemaJSON: %v %s", err, b)
	}
}

func TestFillValidationRejects(t *testing.T) {
	five, one := 5.0, 1.0
	cases := []struct {
		name string
		def  Definition
		want string
	}{
		{"Schlüssel ungültig", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "Ab c", Label: "x"})), "ungültig"},
		{"Schlüssel leer", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "", Label: "x"})), "ungültig"},
		{"Schlüssel doppelt", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "x"}), inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "y"})), "gibt es schon"},
		{"Beschriftung fehlt", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "a"})), "Beschriftung"},
		{"Auswahl ohne Einträge", fillDef(inEl(protocol.ElInChoice, protocol.Input{Key: "a", Label: "x"})), "braucht 1 bis"},
		{"Auswahl doppelt", fillDef(inEl(protocol.ElInChoice, protocol.Input{Key: "a", Label: "x", Options: []string{"a", "a"}})), "doppelt"},
		{"Min größer Max", fillDef(inEl(protocol.ElInNumber, protocol.Input{Key: "a", Label: "x", Min: &five, Max: &one})), "Minimum"},
		{"Fotos 0", fillDef(inEl(protocol.ElInPhoto, protocol.Input{Key: "a", Label: "x"})), "Zahl der Fotos"},
		{"Fotos 11", fillDef(inEl(protocol.ElInPhoto, protocol.Input{Key: "a", Label: "x", MaxPhotos: 11})), "Zahl der Fotos"},
		{"Bezugsziel unbekannt", fillDef(inEl(protocol.ElInRef, protocol.Input{Key: "a", Label: "x", Ref: "kuh"})), "Bezugsziel"},
		{"Einheit an Text", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "x", Unit: "kg"})), "passt nicht"},
		{"Bedingung nach vorn", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "x", ShowIf: &protocol.ShowIf{Key: "b", Op: "set"}}), inEl(protocol.ElInText, protocol.Input{Key: "b", Label: "y"})), "weiter oben"},
		{"Bedingung auf sich selbst", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "x", ShowIf: &protocol.ShowIf{Key: "a", Op: "set"}})), "weiter oben"},
		{"Bedingung auf Foto", fillDef(inEl(protocol.ElInPhoto, protocol.Input{Key: "p", Label: "x", MaxPhotos: 1}), inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "y", ShowIf: &protocol.ShowIf{Key: "p", Op: "set"}})), "Foto"},
		{"Bedingung Vergleich", fillDef(inEl(protocol.ElInText, protocol.Input{Key: "b", Label: "y"}), inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "x", ShowIf: &protocol.ShowIf{Key: "b", Op: "like"}})), "gibt es nicht"},
		{"Eingabefeld ohne Beschreibung", fillDef(protocol.Element{Type: protocol.ElInText, W: 10, H: 5}), "fehlt seine Beschreibung"},
		{"Beschreibung an Text", fillDef(protocol.Element{Type: protocol.ElText, Text: "x", W: 10, H: 5, Input: &protocol.Input{Key: "a", Label: "x"}}), "trägt eine Beschreibung"},
	}
	for _, c := range cases {
		if got := problemTexts(KindFormFill, c.def); !strings.Contains(got, c.want) {
			t.Errorf("%s: erwartet „%s“, bekam:\n%s", c.name, c.want, got)
		}
	}
	// Bezüge
	d := DefaultFillDefinition()
	d.Fill = &FillSpec{Refs: map[string]string{"zimmer": RefRequired, RefAsset: "vielleicht"}}
	if got := problemTexts(KindFormFill, d); !strings.Contains(got, "gibt es nicht") || !strings.Contains(got, "unbekannt") {
		t.Errorf("Bezüge:\n%s", got)
	}
	// zu viele
	var many []protocol.Element
	for i := 0; i <= MaxInputs; i++ {
		many = append(many, inEl(protocol.ElInCheck, protocol.Input{Key: "k" + strings.Repeat("x", i%30) + string(rune('a'+i%26)) + strings.Repeat("1", i/30), Label: "x"}))
	}
	if got := problemTexts(KindFormFill, fillDef(many...)); !strings.Contains(got, "Zu viele") {
		t.Errorf("Obergrenze fehlt:\n%.300s", got)
	}
}

func TestFillOnlyInFillKind(t *testing.T) {
	// in.* ist in anderen Arten nicht erlaubt, Master tragen keine, andere Arten haben kein Fill
	d := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	d.Pages[0].Body = append(d.Pages[0].Body, inEl(protocol.ElInText, protocol.Input{Key: "a", Label: "x"}))
	if got := problemTexts(KindProtocolMaintenance, d); !strings.Contains(got, "nicht erlaubt") || !strings.Contains(got, "nur in Ausfüllformularen") {
		t.Errorf("Wartungsprotokoll:\n%s", got)
	}
	d2 := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	d2.Fill = &FillSpec{}
	if got := problemTexts(KindProtocolMaintenance, d2); !strings.Contains(got, "fill:") {
		t.Errorf("Fill an Protokoll:\n%s", got)
	}
	d3 := DefaultFillDefinition()
	d3.Masters[0].Header = []protocol.Element{inEl(protocol.ElInText, protocol.Input{Key: "k", Label: "x"})}
	if got := problemTexts(KindFormFill, d3); !strings.Contains(got, "gehören in den Inhalt") {
		t.Errorf("Master:\n%s", got)
	}
}

// Das Eingabeschema steckt in der Definition und damit im Fingerabdruck der Revision; ohne Eingabefelder und Bezug
// ändert sich der Fingerabdruck bestehender Dokumente nicht (omitempty).
func TestFillFingerprint(t *testing.T) {
	d := DefaultFillDefinition()
	f1, err := Fingerprint(d)
	if err != nil {
		t.Fatal(err)
	}
	d.Pages[0].Body[1].Input.Required = true
	f2, _ := Fingerprint(d)
	if f1 == f2 {
		t.Fatal("Pflicht-Haken ändert den Fingerabdruck nicht")
	}
	d.Fill.Refs[RefAsset] = RefRequired
	f3, _ := Fingerprint(d)
	if f3 == f2 {
		t.Fatal("Bezug ändert den Fingerabdruck nicht")
	}
	// Rundlauf über Canonical und Decode
	raw, _ := Canonical(d)
	back, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f4, _ := Fingerprint(back); f4 != f3 {
		t.Fatal("Rundlauf ändert den Fingerabdruck")
	}
	// bestehende Arten: kein neuer Schlüssel im kanonischen JSON
	old := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	b, _ := Canonical(old)
	if bytes.Contains(b, []byte(`"fill"`)) || bytes.Contains(b, []byte(`"input"`)) {
		t.Fatal("neue Schlüssel im kanonischen JSON bestehender Dokumente")
	}
}

func TestNewInputUniqueKeys(t *testing.T) {
	taken := map[string]bool{}
	for i := 0; i < 5; i++ {
		in := NewInput(protocol.ElInText, taken)
		if taken[in.Key] {
			t.Fatalf("Kennung %s doppelt", in.Key)
		}
		taken[in.Key] = true
		if !inputKeyRe.MatchString(in.Key) {
			t.Fatalf("Kennung %s ungültig", in.Key)
		}
	}
	for _, ty := range protocol.InputTypes {
		in := NewInput(ty, nil)
		if p := problemTexts(KindFormFill, fillDef(inEl(ty, in))); p != "" {
			t.Errorf("%s: Vorgabe unzulässig:\n%s", ty, p)
		}
	}
}

func TestFillRefMode(t *testing.T) {
	var nilSpec *FillSpec
	if nilSpec.RefMode(RefAsset) != RefNone {
		t.Fatal("nil = none")
	}
	f := &FillSpec{Refs: map[string]string{RefGauge: RefAllowed, RefAsset: "x"}}
	if f.RefMode(RefGauge) != RefAllowed || f.RefMode(RefAsset) != RefNone || f.RefMode(RefPerson) != RefNone {
		t.Fatal("RefMode")
	}
}