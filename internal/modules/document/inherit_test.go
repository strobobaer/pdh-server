package document

import (
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

// testBase: Firmenvorlage mit gesperrtem Format, Master und einem gesperrten Objekt im Inhalt.
func testBase() Definition {
	b := clone(FromProtocolTemplate(protocol.Builtin(protocol.KindTime)))
	b.Locked = []string{LockFormat, LockMasters}
	if len(b.Pages) == 0 {
		b.Pages = []Page{{Master: b.Masters[0].Key}}
	}
	b.Pages[0].Body = append(b.Pages[0].Body, protocol.Element{Type: "text", Text: "Pflichttext", X: 10, Y: 10, W: 60, H: 6, Lock: true})
	return b
}

func TestCheckLockedUnchanged(t *testing.T) {
	b := testBase()
	if p := CheckLocked(b, clone(b), nil); len(p) != 0 {
		t.Fatalf("unverändert muss passen: %v", p)
	}
}

func TestCheckLockedFormatAndMasters(t *testing.T) {
	b := testBase()
	d := clone(b)
	d.Format.W += 10
	if p := CheckLocked(b, d, nil); len(p) == 0 {
		t.Fatal("geändertes Format wurde nicht abgelehnt")
	}
	if p := CheckLocked(b, d, Open{LockFormat: true}); len(p) != 0 {
		t.Fatalf("mit Ausnahme muss das Format frei sein: %v", p)
	}
	d = clone(b)
	d.Masters[0].Margin += 3
	if p := CheckLocked(b, d, nil); len(p) == 0 {
		t.Fatal("geänderter Master wurde nicht abgelehnt")
	}
	if p := CheckLocked(b, d, OpenAll()); len(p) != 0 {
		t.Fatalf("mit Abweichen erlaubt muss der Master frei sein: %v", p)
	}
}

func TestCheckLockedObjects(t *testing.T) {
	b := testBase()
	// eigenes Objekt dazu: erlaubt
	d := clone(b)
	d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 1, W: 20, H: 5})
	if p := CheckLocked(b, d, nil); len(p) != 0 {
		t.Fatalf("eigenes Objekt muss erlaubt sein: %v", p)
	}
	// gesperrtes Objekt ändern: abgelehnt
	d = clone(b)
	n := len(d.Pages[0].Body) - 1
	d.Pages[0].Body[n].Text = "geändert"
	if p := CheckLocked(b, d, nil); len(p) == 0 {
		t.Fatal("geändertes gesperrtes Objekt wurde nicht abgelehnt")
	}
	// gesperrtes Objekt entfernen: abgelehnt
	d = clone(b)
	d.Pages[0].Body = d.Pages[0].Body[:n]
	if p := CheckLocked(b, d, nil); len(p) == 0 {
		t.Fatal("entferntes gesperrtes Objekt wurde nicht abgelehnt")
	}
	// Auch mit der Ausnahme bleiben die Objekte der Basis die Untergrenze: ändern ja, entfernen nein.
	if p := CheckLocked(b, d, Open{ExceptionObjects: true}); len(p) == 0 {
		t.Fatal("mit Ausnahme für Objekte darf ein gesperrtes Objekt nicht entfernt werden")
	}
	d = clone(b)
	d.Pages[0].Body[n].Text = "geändert"
	if p := CheckLocked(b, d, Open{ExceptionObjects: true}); len(p) != 0 {
		t.Fatalf("mit Ausnahme für Objekte darf ein gesperrtes Objekt geändert werden: %v", p)
	}
	// eigenes Objekt darf sich nicht selbst sperren
	d = clone(b)
	d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: "text", Text: "x", W: 10, H: 5, Lock: true})
	if p := CheckLocked(b, d, nil); len(p) == 0 {
		t.Fatal("eigenes gesperrtes Objekt wurde nicht abgelehnt")
	}
}

func TestDiffResolveRoundtrip(t *testing.T) {
	b := testBase()
	d := clone(b)
	d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 1, W: 20, H: 5})
	if p := CheckLocked(b, d, nil); len(p) != 0 {
		t.Fatal(p)
	}
	ov := Diff(b, d, nil)
	if ov.Empty() {
		t.Fatal("das Overlay ist leer, obwohl ein Objekt dazukam")
	}
	got := Resolve(b, ov, nil)
	// Gesperrte Objekte stehen im Ergebnis vorn; danach muss die Auflösung stabil sein.
	if len(got.Pages[0].Body) != len(d.Pages[0].Body) {
		t.Fatalf("Zahl der Objekte weicht ab: %d statt %d", len(got.Pages[0].Body), len(d.Pages[0].Body))
	}
	if again := Resolve(b, Diff(b, got, nil), nil); !sameJSON(again, got) {
		t.Fatal("Resolve(Diff(Resolve)) ist nicht stabil")
	}
	// Änderung der Basis wirkt auf gesperrte Teile sofort
	b2 := clone(b)
	b2.Masters[0].Margin += 7
	got = Resolve(b2, ov, nil)
	if got.Masters[0].Margin != b2.Masters[0].Margin {
		t.Fatal("gesperrter Master kommt nicht aus der neuen Basis")
	}
	if len(got.Pages[0].Body) != len(d.Pages[0].Body) {
		t.Fatal("eigenes Objekt ging bei der Basisänderung verloren")
	}
}

func TestDocumentHeaderMandatoryNeverExempt(t *testing.T) {
	b := testBase()
	b.Header = HeaderSpec{Style: HeaderISO, Fields: append([]string(nil), MandatoryHeaderFields...)}
	d := clone(b)
	d.Header = HeaderSpec{Style: HeaderOff}
	if p := CheckLocked(b, d, OpenAll()); len(p) == 0 {
		t.Fatal("der Pflichtteil des Dokumentenkopfs wurde bei voller Ausnahme abgelehnt nicht")
	}
	for _, p := range CheckLocked(b, d, OpenAll()) {
		if !strings.Contains(p.Path, "doc_header") {
			t.Fatalf("falscher Pfad: %v", p)
		}
	}
}

func TestLockTokensKnown(t *testing.T) {
	for _, tk := range LockTokens {
		if TokenLabel(tk) == tk {
			t.Errorf("Token %q ohne Beschriftung", tk)
		}
	}
	for _, tk := range []string{ExceptionObjects, ExceptionStandalone} {
		if TokenLabel(tk) == tk {
			t.Errorf("Ausnahme-Token %q ohne Beschriftung", tk)
		}
	}
}

// Der Designer vergibt beim Speichern Kennungen an freie Objekte. Sperrt oder entsperrt die Firmenvorlage dabei ein Objekt, ist es
// für die Ableitung weiter dasselbe: Es steht nicht doppelt und verschwindet nicht.
func TestResolveIgnoresDesignerIDs(t *testing.T) {
	x := protocol.Element{Type: protocol.ElText, Text: "X", W: 50, H: 5}
	y := protocol.Element{Type: protocol.ElText, Text: "Y", Y: 10, W: 50, H: 5}
	mine := protocol.Element{Type: protocol.ElText, Text: "eigen", Y: 20, W: 50, H: 5}
	count := func(d Definition, text string) (n int) {
		for _, e := range d.Pages[0].Body {
			if e.Text == text {
				n++
			}
		}
		return n
	}
	def := func(els ...protocol.Element) Definition { return Definition{Pages: []Page{{Body: els}}} }
	named := func(e protocol.Element, lock bool) protocol.Element { e.ID, e.Lock = "e"+e.Text, lock; return e }

	ov := Diff(def(x, y), def(x, y, mine), nil)
	if got := Resolve(def(named(x, true), named(y, false)), ov, nil); count(got, "X") != 1 || count(got, "eigen") != 1 {
		t.Errorf("neu gesperrt: %+v", got.Pages[0].Body)
	}
	lx := x
	lx.Lock = true
	ov = Diff(def(lx, y), def(lx, y, mine), nil)
	if got := Resolve(def(named(x, false), named(y, false)), ov, nil); count(got, "X") != 1 || count(got, "eigen") != 1 {
		t.Errorf("entsperrt: %+v", got.Pages[0].Body)
	}
}
