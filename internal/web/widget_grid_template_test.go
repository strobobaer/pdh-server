package web

import (
	"bytes"
	"html/template"
	"strings"
	"testing"
)

// renderFragment führt ein benanntes Fragment aus (z. B. "dw-card") – renderPage
// rendert immer die Basisseite.
func renderFragment(t *testing.T, tmpl *template.Template, name string, data interface{}) string {
	t.Helper()
	c, err := tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatalf("%s render: %v", name, err)
	}
	return buf.String()
}

// Die Kachel trägt ihre Rasterlage als Stil und den Griff zum Verschieben
// (dashboard_widgets.gohtml, dw-card).
func TestWidgetCardRendersGrid(t *testing.T) {
	v := DashboardWidgetView{
		WidgetInstance: WidgetInstance{ID: "a", Type: "stat_tickets", Size: 2, Col: 4, Row: 3, Span: 6, Height: 2},
		Def:            WidgetDef{Type: "stat_tickets", Name: "Offene Tickets", Icon: "ti-ticket"},
		Title:          "Offene Tickets",
	}
	html := renderFragment(t, loadTestTemplates(t), "dw-card", v)

	for _, want := range []string{
		`grid-column:4 / span 6`,
		`grid-row:3 / span 2`,
		`data-col="4"`, `data-row="3"`, `data-span="6"`, `data-height="2"`,
		`data-dw-grip`,
		`data-dw-resize`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der Kachel", want)
		}
	}
	if strings.Contains(html, "ZgotmplZ") {
		t.Error("Stilangabe von html/template verworfen (ZgotmplZ)")
	}
}

// Die leere Vorlage im Browser (dw-tpl) hat eine gültige Lage – sonst wäre der
// Stil beim Klonen unsinnig.
func TestGridCardTemplate(t *testing.T) {
	v := gridTemplateCard()
	if v.Col < 1 || v.Row < 1 || v.Span < 1 || v.Height < 1 {
		t.Errorf("Vorlagenkachel ohne gültige Lage: %+v", v.WidgetInstance)
	}
	html := renderFragment(t, loadTestTemplates(t), "dw-card", v)
	if !strings.Contains(html, "grid-column:") || !strings.Contains(html, "grid-row:") {
		t.Error("Vorlagenkachel ohne Rasterstil")
	}
}
