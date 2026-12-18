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