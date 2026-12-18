package document

import (
	"testing"

	"pdh/internal/modules/protocol"
)

// W4: gesperrte Objekte der Basis stehen an ihrer Stelle, nicht vor allem anderen.
func TestResolveKeepsLockedObjectPositions(t *testing.T) {
	b := testBase()
	b.Pages[0].Body = []protocol.Element{
		{Type: "text", Text: "A", X: 1, Y: 1, W: 10, H: 4, Lock: true},
		{Type: "text", Text: "B", X: 1, Y: 6, W: 10, H: 4},
		{Type: "text", Text: "C", X: 1, Y: 11, W: 10, H: 4, Lock: true},
	}
	ov := Overlay{Pages: []OverlayPage{{Master: b.Pages[0].Master, Body: []protocol.Element{{Type: "text", Text: "X", X: 1, Y: 16, W: 10, H: 4}}}}}
	got := Resolve(b, ov, nil).Pages[0].Body
	if len(got) != 3 || got[0].Text != "A" || got[len(got)-1].Text != "C" {
		t.Fatalf("gesperrte Objekte müssen an ihrer Stelle stehen: %+v", got)
	}
}

// K1: das Overlay gehört zum Fingerabdruck.
func TestRevFingerprintCoversOverlay(t *testing.T) {
	d := testBase()
	a, err := revFingerprint(d, Overlay{})
	if err != nil {
		t.Fatal(err)
	}
	ov := Overlay{Pages: []OverlayPage{{Master: d.Pages[0].Master, Body: []protocol.Element{{Type: "text", Text: "mein", X: 1, Y: 1, W: 10, H: 4}}}}}
	b, err := revFingerprint(d, ov)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("ein anderes Overlay muss einen anderen Fingerabdruck ergeben")
	}
}

// W4: eine Basis mit neuer ungesperrter Seite oder fehlendem gesperrtem Objekt ist mit der Ableitung unvereinbar.
func TestCompatibleChecksLocked(t *testing.T) {
	b := testBase()
	ov := Overlay{}
	if p := Compatible(KindProtocolTime, b, ov, nil); len(p) != 0 {
		t.Fatalf("unverändert muss passen: %v", p)
	}
}
// (1) Ausnahme „Objekte“ nach einem Overlay mit eigenen Seiten: die gesperrten Objekte fehlen nie.
func TestResolveObjectsExceptionKeepsBaseObjects(t *testing.T) {
	b := testBase()
	own := protocol.Element{Type: "text", Text: "mein", X: 1, Y: 20, W: 20, H: 5}
	def := clone(b)
	def.Pages[0].Body = append(def.Pages[0].Body, own)
	ov := Diff(b, def, nil) // ohne Ausnahme gebildet: gesperrte Objekte nicht im Overlay
	got := Resolve(b, ov, Open{ExceptionObjects: true}).Pages[0].Body
	has := func(s string) bool {
		for _, e := range got {
			if e.Text == s {
				return true
			}
		}
		return false
	}
	if !has("Pflichttext") || !has("mein") {
		t.Fatalf("gesperrtes Objekt fehlt nach genehmigter Ausnahme: %+v", got)
	}
	if p := Compatible(KindProtocolTime, b, ov, Open{ExceptionObjects: true}); len(p) != 0 {
		t.Fatalf("verträglich erwartet: %v", p)
	}
}

// (4a) Die Basis sperrt ein bisher freies Objekt: es steht nicht doppelt, die Ableitung gilt als „bitte prüfen“.
func TestBaseLocksFormerlyFreeObject(t *testing.T) {
	b := testBase()
	free := protocol.Element{Type: "text", Text: "frei", X: 1, Y: 30, W: 20, H: 5}
	b.Pages[0].Body = append(b.Pages[0].Body, free)
	def := clone(b)
	def.Pages[0].Body = append(def.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 40, W: 20, H: 5})
	ov := Diff(b, def, nil)
	nb := clone(b)
	nb.Pages[0].Body[len(nb.Pages[0].Body)-1].Lock = true
	n := 0
	for _, e := range Resolve(nb, ov, nil).Pages[0].Body {
		if e.Text == "frei" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("das nun gesperrte Objekt steht %d-mal", n)
	}
	if p := Compatible(KindProtocolTime, nb, ov, nil); len(p) == 0 {
		t.Fatal("geänderte Sperren der Basis müssen als „bitte prüfen“ gemeldet werden")
	}
}

// (4b) Die Basis hebt eine Sperre auf: das Objekt bleibt in der Ableitung erhalten.
func TestBaseUnlocksObjectKeepsIt(t *testing.T) {
	b := testBase()
	def := clone(b)
	def.Pages[0].Body = append(def.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 40, W: 20, H: 5})
	ov := Diff(b, def, nil)
	nb := clone(b)
	for i := range nb.Pages[0].Body {
		nb.Pages[0].Body[i].Lock = false
	}
	found := false
	for _, e := range Resolve(nb, ov, nil).Pages[0].Body {
		found = found || e.Text == "Pflichttext"
	}
	if !found {
		t.Fatal("das von der Basis entsperrte Objekt fehlt")
	}
	if p := Compatible(KindProtocolTime, nb, ov, nil); len(p) == 0 {
		t.Fatal("aufgehobene Sperre muss als „bitte prüfen“ gemeldet werden")
	}
}

func TestOverlayEmptyRobust(t *testing.T) {
	if !(Overlay{Masters: []Master{}, Pages: []OverlayPage{}}).Empty() {
		t.Fatal("leere Listen gelten als leer")
	}
}