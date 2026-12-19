package document

import (
	"testing"

	"pdh/internal/modules/protocol"
)

func fillTestSchema() FillSchema {
	mn, mx := 1.0, 10.0
	return FillSchema{Inputs: []InputEntry{
		{Type: protocol.ElInCheck, Input: protocol.Input{Key: "mangel", Label: "Mangel"}},
		{Type: protocol.ElInText, Input: protocol.Input{Key: "beschr", Label: "Beschreibung", Required: true,
			ShowIf: &protocol.ShowIf{Key: "mangel", Op: "eq", Value: "true"}}},
		{Type: protocol.ElInNumber, Input: protocol.Input{Key: "anz", Label: "Anzahl", Required: true, Min: &mn, Max: &mx}},
		{Type: protocol.ElInChoice, Input: protocol.Input{Key: "art", Label: "Art", Options: []string{"a", "b"}}},
		{Type: protocol.ElInSign, Input: protocol.Input{Key: "sig", Label: "Unterschrift", Required: true}},
	}}
}

func getter(m map[string][]string) func(string) []string { return func(k string) []string { return m[k] } }

func TestParseFormDropsUnknownAndBadValues(t *testing.T) {
	s := fillTestSchema()
	a, probs := ParseForm(s, getter(map[string][]string{
		"f_anz": {"abc"}, "f_art": {"zzz"}, "f_fremd": {"x"}, "f_mangel": {"1"},
	}))
	if len(probs) != 2 {
		t.Fatalf("zwei Beanstandungen erwartet, bekam %v", probs)
	}
	if _, ok := a["anz"]; ok {
		t.Error("ungueltige Zahl darf nicht uebernommen werden")
	}
	if _, ok := a["fremd"]; ok {
		t.Error("unbekannter Schluessel darf nicht uebernommen werden")
	}
	if a["mangel"] != true {
		t.Error("Haken fehlt")
	}
}

func TestCheckAnswersRequiredAndRange(t *testing.T) {
	s := fillTestSchema()
	// Entwurf: nur Grenzen
	a := map[string]any{"anz": 50.0}
	if p := CheckAnswers(s, a, Extra{}, false); len(p) != 1 || p[0].Key != "anz" {
		t.Fatalf("Entwurf: nur die Grenze erwartet, bekam %v", p)
	}
	// Abgabe: Pflicht (anz ok, sig fehlt, beschr nicht sichtbar)
	a = map[string]any{"anz": 5.0}
	p := CheckAnswers(s, a, Extra{}, true)
	if len(p) != 1 || p[0].Key != "sig" {
		t.Fatalf("nur Unterschrift fehlt, bekam %v", p)
	}
	// Mangel angehakt: Beschreibung wird Pflicht
	a = map[string]any{"anz": 5.0, "mangel": true}
	p = CheckAnswers(s, a, Extra{Signed: map[string]bool{"sig": true}}, true)
	if len(p) != 1 || p[0].Key != "beschr" {
		t.Fatalf("Beschreibung fehlt, bekam %v", p)
	}
}

func TestVisibleOnlyDropsHidden(t *testing.T) {
	s := fillTestSchema()
	a := map[string]any{"beschr": "alt", "anz": 3.0}
	got := VisibleOnly(s, a, Extra{})
	if _, ok := got["beschr"]; ok {
		t.Error("verstecktes Feld muss entfallen")
	}
	if got["anz"] != 3.0 {
		t.Error("sichtbares Feld muss bleiben")
	}
	done, total := Progress(s, a, Extra{})
	if total != 2 || done != 1 {
		t.Errorf("Fortschritt %d/%d, erwartet 1/2", done, total)
	}
}

func TestAnswersFingerprintStable(t *testing.T) {
	a := map[string]any{"x": 1.0, "y": "z"}
	f1, err := AnswersFingerprint("doc", a, []AttachmentRef{{Key: "p", SHA256: "aa"}})
	if err != nil {
		t.Fatal(err)
	}
	f2, _ := AnswersFingerprint("doc", map[string]any{"y": "z", "x": 1.0}, []AttachmentRef{{Key: "p", SHA256: "aa"}})
	if f1 != f2 {
		t.Error("Reihenfolge darf den Fingerabdruck nicht aendern")
	}
	f3, _ := AnswersFingerprint("doc", a, []AttachmentRef{{Key: "p", SHA256: "bb"}})
	if f1 == f3 {
		t.Error("anderes Foto muss anderen Fingerabdruck ergeben")
	}
}
