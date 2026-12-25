package document

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

func builtins() map[Kind]protocol.Template {
	return map[Kind]protocol.Template{
		KindProtocolMaintenance: protocol.Builtin(protocol.KindMaintenance),
		KindProtocolTime:        protocol.Builtin(protocol.KindTime),
	}
}

func TestLegacyRoundTrip(t *testing.T) {
	for k, tpl := range builtins() {
		d := FromProtocolTemplate(tpl)
		back, err := d.ProtocolTemplate(tpl.Key, tpl.Kind, tpl.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(back, tpl) {
			t.Fatalf("%s: Rückwandlung ungleich", k)
		}
		// über JSON und das alte Template-Format hin und zurück
		raw, _ := json.Marshal(tpl)
		d2, err := Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		f1, _ := Fingerprint(d)
		f2, _ := Fingerprint(d2)
		if f1 != f2 {
			t.Fatalf("%s: altes JSON ergibt anderen Fingerabdruck", k)
		}
		canon, _ := Canonical(d)
		d3, err := Decode(canon)
		if err != nil {
			t.Fatal(err)
		}
		back3, _ := d3.ProtocolTemplate(tpl.Key, tpl.Kind, tpl.Name)
		if !reflect.DeepEqual(back3, tpl) {
			t.Fatalf("%s: nach JSON ungleich", k)
		}
	}
}

func TestFingerprintStable(t *testing.T) {
	d := FromProtocolTemplate(protocol.Builtin(protocol.KindTime))
	a, err := Fingerprint(d)
	if err != nil || len(a) != 64 {
		t.Fatalf("Fingerabdruck: %q %v", a, err)
	}
	// Schlüssel vertauschen (wie jsonb): derselbe Wert nach dem Dekodieren
	var m map[string]json.RawMessage
	canon, _ := Canonical(d)
	_ = json.Unmarshal(canon, &m)
	swapped, _ := json.Marshal(m) // alphabetische Reihenfolge
	if string(swapped) == string(canon) {
		t.Fatal("Test braucht eine andere Reihenfolge")
	}
	d2, err := Decode(swapped)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Fingerprint(d2)
	if a != b {
		t.Fatal("Schlüsselreihenfolge ändert den Fingerabdruck")
	}
	d2.Masters[0].Margin++
	c, _ := Fingerprint(d2)
	if c == a {
		t.Fatal("geänderte Zahl, gleicher Fingerabdruck")
	}
}

func TestDecodeRejectsUnknownFields(t *testing.T) {
	if _, err := Decode([]byte(`{"schema":1,"masters":[],"pages":[],"hacker":true}`)); err == nil {
		t.Fatal("unbekanntes Feld angenommen")
	}
	if _, err := Decode([]byte(`nicht json`)); err == nil {
		t.Fatal("Unsinn angenommen")
	}
}

func TestValidateBuiltinsClean(t *testing.T) {
	for k, tpl := range builtins() {
		if p := Validate(k, FromProtocolTemplate(tpl)); len(p) > 0 {
			t.Fatalf("%s: %v", k, p)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	base := func() Definition { return FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance)) }
	cases := map[string]func(*Definition){
		"Objekttyp":   func(d *Definition) { d.Pages[0].Body[0].Type = "script" },
		"außerhalb":   func(d *Definition) { d.Pages[0].Body[0].X, d.Pages[0].Body[0].W = 170, 50 },
		"Platzhalter": func(d *Definition) { d.Pages[0].Body[0].Text = "{gibtsnicht}" },
		"Tabelle": func(d *Definition) {
			for i, e := range d.Pages[0].Body {
				if e.Type == protocol.ElTable {
					d.Pages[0].Body[i].Source = "fremd"
				}
			}
		},
		"Format A3":    func(d *Definition) { d.Format = Format{Size: "A3", Orientation: "P", W: 297, H: 420} },
		"Ausgabeart":   func(d *Definition) { d.Outputs = []string{"zpl"} },
		"Kopfstil":     func(d *Definition) { d.Header.Style = "bunt" },
		"Master fehlt": func(d *Definition) { d.Pages[0].Master = "weg" },
		"Nullzeichen":  func(d *Definition) { d.Pages[0].Body[0].Text = "a\x00b" },
		"Text zu lang": func(d *Definition) { d.Pages[0].Body[0].Text = strings.Repeat("x", maxTextLen+1) },
		"zu viele Objekte": func(d *Definition) {
			d.Pages[0].Body = append(d.Pages[0].Body, make([]protocol.Element, maxObjects)...)
		},
		"Bedingung": func(d *Definition) { d.Pages[0].Body[0].When = "unbekannt" },
	}
	for name, f := range cases {
		d := base()
		f(&d)
		if len(Validate(KindProtocolMaintenance, d)) == 0 {
			t.Errorf("%s: nicht abgelehnt", name)
		}
	}
	// Zeitprotokoll hat keine Wartungstabelle
	d := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	if len(Validate(KindProtocolTime, d)) == 0 {
		t.Error("Wartungstabelle im Zeitprotokoll angenommen")
	}
	if len(Validate("gibt.es.nicht", base())) == 0 {
		t.Error("unbekannte Art angenommen")
	}
}

func TestFormatNumber(t *testing.T) {
	for _, c := range []struct {
		p    string
		n    int
		want string
	}{{"FB-{0000}", 1, "FB-0001"}, {"FB-{0000}", 12345, "FB-12345"}, {"QM{00000}", 7, "QM00007"}, {"{000}", 5, "005"}} {
		got, err := FormatNumber(c.p, c.n)
		if err != nil || got != c.want {
			t.Errorf("%s/%d: %q %v", c.p, c.n, got, err)
		}
	}
	for _, bad := range []string{"", "fb-{0000}", "FB-{00}", "FB-{0000000}", "FB-{0000}x", "FB-%d", "FB {0000}"} {
		if _, err := FormatNumber(bad, 1); err == nil || ValidPattern(bad) {
			t.Errorf("%q angenommen", bad)
		}
	}
	if Series("FB-{0000}") != "FB" || Series("{0000}") != "FB" || Series("QM{0000}") != "QM" {
		t.Error("Reihe")
	}
}

func TestKinds(t *testing.T) {
	ks := Kinds()
	if len(ks) != 8+len(FormKinds())+len(fillKindOrder)+len(LabelKinds)+len(LetterheadKinds) || ks[0] != KindProtocolMaintenance || ks[1] != KindProtocolTime || ks[2] != KindScheduleShift || IsLabel(ks[0]) {
		t.Fatal(ks)
	}
	if KindOfProtocol(protocol.KindTime) != KindProtocolTime {
		t.Fatal("Zuordnung der Protokollart")
	}
}

func BenchmarkFingerprint100Objects(b *testing.B) {
	d := FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	for len(d.Pages[0].Body) < 100 {
		d.Pages[0].Body = append(d.Pages[0].Body, d.Pages[0].Body[0])
	}
	b.ResetTimer()
	for range b.N {
		if _, err := Fingerprint(d); err != nil {
			b.Fatal(err)
		}
	}
}
