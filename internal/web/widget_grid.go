package web

import "html/template"

// Raster des Cockpits (0.90.0 Paket B, Entwurf 13.1): zwölf Spalten, Zeilen à
// 88 px. Ein Widget belegt Spalte und Zeile mit einer Breite von 1–12 Spalten
// und einer Höhe von 1–6 Zeilen. Was eingerastet ist, bleibt; was keine gültige
// Lage hat oder überlappt, wird gepackt – ohne Lücke, ohne Überlappung und nie
// über den Rand. Size (1–4) bleibt als alte Angabe gültig.

const (
	gridCols     = 12
	gridMaxRows  = 40
	gridMaxTiles = 40
	// gridDefaultHeight: Höhe einer Kachel in Zeilen, wenn nichts anderes gesagt ist.
	gridDefaultHeight = 2
	gridMaxHeight     = 6
)

// tallWidgets: Kacheln, die von Haus aus höher sind (Tabelle und Zeitstrahl
// brauchen den Platz).
var tallWidgets = map[string]int{"vg_table": 4, "vg_timeline": 4}

// widgetSpan: Breite in Rasterspalten – eigene Angabe, sonst aus Size.
func widgetSpan(inst WidgetInstance) int {
	if inst.Span >= 1 && inst.Span <= gridCols {
		return inst.Span
	}
	size := inst.Size
	if size < 1 || size > 4 {
		size = 1
	}
	return size * 3
}

// widgetHeight: Höhe in Zeilen – eigene Angabe, sonst nach Widget-Art.
func widgetHeight(inst WidgetInstance) int {
	if inst.Height >= 1 && inst.Height <= gridMaxHeight {
		return inst.Height
	}
	if h, ok := tallWidgets[inst.Type]; ok {
		return h
	}
	return gridDefaultHeight
}

// gridPos: belegte Zellen (Zeile, Spalte) des Rasters.
type gridPos map[[2]int]bool

func (g gridPos) fits(row, col, span, height int) bool {
	if row < 1 || col < 1 || span < 1 || height < 1 {
		return false
	}
	if col+span-1 > gridCols || row+height-1 > gridMaxRows {
		return false
	}
	for r := row; r < row+height; r++ {
		for c := col; c < col+span; c++ {
			if g[[2]int{r, c}] {
				return false
			}
		}
	}
	return true
}

func (g gridPos) take(row, col, span, height int) {
	for r := row; r < row+height; r++ {
		for c := col; c < col+span; c++ {
			g[[2]int{r, c}] = true
		}
	}
}

// firstFree: der erste freie Platz im Raster, von oben links; 0,0 = voll.
func (g gridPos) firstFree(span, height int) (row, col int) {
	for r := 1; r+height-1 <= gridMaxRows; r++ {
		for c := 1; c+span-1 <= gridCols; c++ {
			if g.fits(r, c, span, height) {
				return r, c
			}
		}
	}
	return 0, 0
}

// layoutWidgets: setzt Breite, Höhe und Lage jeder Kachel und schiebt
// überlappende nach unten. Eine gültige, freie Lage bleibt unangetastet.
// Reihenfolge und Anzahl bleiben; über den Rand oder unter Zeile 40 rutscht
// keine Kachel.
func layoutWidgets(list []WidgetInstance) []WidgetInstance {
	if len(list) == 0 {
		return list
	}
	out := make([]WidgetInstance, len(list))
	copy(out, list)
	g := gridPos{}
	for i := range out {
		span, height := widgetSpan(out[i]), widgetHeight(out[i])
		out[i].Span, out[i].Height = span, height
		col, row := out[i].Col, out[i].Row
		if row < 1 || row > gridMaxRows || col < 1 || col > gridCols || !g.fits(row, col, span, height) {
			row, col = g.firstFree(span, height)
			if row == 0 { // Raster voll: nicht über den Rand hinaus
				row, col = 1, 1
			}
			out[i].Row, out[i].Col = row, col
		}
		g.take(row, col, span, height)
	}
	return out
}

// swapWidgets: zwei Kacheln tauschen ihre Plätze. Passen die Größen nicht
// ineinander, wird nach dem Tausch neu gepackt, damit nichts überlappt.
func swapWidgets(list []WidgetInstance, a, b int) []WidgetInstance {
	if a < 0 || b < 0 || a >= len(list) || b >= len(list) || a == b {
		return layoutWidgets(list)
	}
	out := make([]WidgetInstance, len(list))
	copy(out, list)
	out[a].Col, out[a].Row, out[b].Col, out[b].Row = list[b].Col, list[b].Row, list[a].Col, list[a].Row
	return layoutWidgets(out)
}

// GridStyle: Lage einer Kachel als CSS für das Raster. Nur Zahlen aus dem
// geprüften Modell, deshalb ein fester, vertrauenswürdiger Stil.
func (v DashboardWidgetView) GridStyle() template.CSS {
	return template.CSS(gridStyle(v.Col, v.Row, v.Span, v.Height))
}

// gridTemplateCard: leere Kachel für die Vorlage im Browser (dw-tpl). Sie hat
// eine gültige Lage, damit der Stil im Raster nicht unsinnig ist; die echte
// Kachel setzt ihre Werte beim Klonen.
func gridTemplateCard() DashboardWidgetView {
	return DashboardWidgetView{
		WidgetInstance: WidgetInstance{Size: 1, Col: 1, Row: 1, Span: 3, Height: gridDefaultHeight},
	}
}

func gridStyle(col, row, span, height int) string {
	return "grid-column:" + itoa(col) + " / span " + itoa(span) +
		";grid-row:" + itoa(row) + " / span " + itoa(height)
}

// itoa: kleine Ganzzahl als Text (kein fmt nötig, immer positiv).
func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	var b [4]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
