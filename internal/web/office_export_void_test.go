package web

import (
	"strings"
	"testing"

	"pdh/internal/core/office"
)

// STORNIERT steht auch in Kopf jeder weiteren Seitenart, nicht nur in dem der ersten.
func TestMarkVoidEverySection(t *testing.T) {
	doc := &office.Doc{Body: []office.Block{office.P(office.Para{Text: "eins"}),
		{Sheet: "Seite 2", Frame: &office.Frame{Header: []office.Block{office.P(office.Para{Text: "Kopf zwei"})}}}}}
	markVoid(doc, nil)
	head := doc.Body[len(doc.Body)-1].Frame.Header
	if len(head) != 2 || !strings.Contains(head[0].Para.Text, "STORNIERT") {
		t.Fatalf("Vermerk fehlt ab der zweiten Seitenart: %d Blöcke", len(head))
	}
}
