package web

import (
	"bytes"
	"strings"
	"testing"
)

// Jedes Widget aus widgetDefs braucht eine Darstellung in dw-body – sonst bleibt die Karte leer (KI-Zugang und
// Tailnet-Zugang fehlten in der Liste der Kennzahlen).
func TestEveryWidgetHasBody(t *testing.T) {
	tmpl := loadTestTemplates(t)
	for _, d := range widgetDefs {
		var data any
		want := ""
		if strings.HasPrefix(d.Type, "stat_") && d.Type != "stat_plant_state" && d.Type != "stat_equipment_state" {
			data, want = statData{Value: "4711", URL: "/x", Color: "green"}, ">4711<"
		}
		if d.Type == "stat_due_shifts" { // eigene Darstellung mit zwei Zahlen
			data = struct{ Shifted, Ask int }{4711, 1}
		}
		c, err := tmpl.Clone()
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err = c.ExecuteTemplate(&buf, "dw-body", widgetBody{Def: d, Inst: WidgetInstance{ID: "x", Type: d.Type}, Data: data})
		out := buf.String()
		// Nachgeladene Skripte tragen eine fremde Nonce (Sicherheitsbericht): data-dw-run statt <script>, siehe pdh-app.js
		if strings.Contains(out, "<script") {
			t.Errorf("Widget %s bringt ein eigenes Skript mit", d.Type)
		}
		if strings.Contains(out, "data-dw-ohne-darstellung") {
			t.Errorf("Widget %s hat keine Darstellung in dw-body", d.Type)
		}
		if want != "" && !strings.Contains(out, want) {
			t.Errorf("Widget %s zeigt seine Kennzahl nicht (%v)", d.Type, err)
		}
	}
}
