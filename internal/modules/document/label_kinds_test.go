package document

import (
	"testing"

	"pdh/internal/modules/protocol"
)

// QR-Codes und freie Etikettengrößen gibt es nur bei den Etikettenarten, nie bei Protokollen.
func TestLabelKindsOnlyGetQRAndFreeSize(t *testing.T) {
	def := Definition{Schema: 1, Format: Format{Size: "custom", Orientation: "P", W: 62, H: 29}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: "standard"}},
		Pages:   []Page{{Master: "standard", Body: []protocol.Element{{Type: protocol.ElQR, X: 1, Y: 1, W: 20, H: 20}}}}}
	if p := Validate(KindLabelPart, def); len(p) > 0 {
		t.Fatalf("Etikett abgelehnt: %v", p[0])
	}
	if len(Validate(KindProtocolMaintenance, def)) == 0 {
		t.Error("ein Protokoll nimmt QR-Code und Etikettengröße an")
	}
	def.Format.W = 400
	if len(Validate(KindLabelPart, def)) == 0 {
		t.Error("zu breites Etikett angenommen")
	}
	if !IsLabel(KindLabelKanban) || IsLabel(KindProtocolTime) {
		t.Error("IsLabel")
	}
}
