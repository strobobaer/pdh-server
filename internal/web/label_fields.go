package web

// Etiketten-Vorlagen: Arten, Felder je Art, Ausgangslayouts („Nachbildung“ der mitgelieferten
// Gestaltung), eigene Größen und maßstäbliches Umrechnen.

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type labelField struct{ Key, Label, Sample string }

// labelKinds: die Arten von Vorlagen in der Reihenfolge der Liste.
var labelKinds = []struct{ Key, Label string }{
	{"part", "Lagerplatz"},
	{"asset", "Anlage"},
	{"it", "IT"},
	{"kanban", "Kanban-Karte"},
	{"tool", "Werkzeug"},
}

// assetLike: Etiketten mit dem Aufbau „Name, Typ, Pfad, Nummer, Hinweis“ (Anlage, IT, Werkzeug).
func assetLike(kind string) bool { return kind == "asset" || kind == "it" || kind == "tool" }

const kanbanEmptyHint = "Behälter leer? QR-Code scannen und „Karte leer melden“. Bei Wareneingang erneut scannen."

var assetLabelFields = []labelField{
	{"qr", "QR-Code (Infoseite)", ""},
	{"logo", "Logo", ""},
	{"name", "Name", "Presse 3"},
	{"type", "Typ/Modell", "Maschine TSP 400"},
	{"path", "Anlagenpfad", "Halle 1-Linie 2"},
	{"anlage", "Anlagenname", "Presse 3"},
	{"linie", "Linienname", "Linie 2"},
	{"geraet", "Gerätename", "Hydraulikpumpe P1"},
	{"numkey", "Beschriftung der Nummer", "Serien-Nr."},
	{"num", "Serien-Nr.", "SN 2024-00817"},
	{"hintkey", "Hinweisfrage", "Störung?"},
	{"hint", "Hinweistext", "QR scannen"},
	{"text", "Freitext", "Freitext"},
}

var itLabelFields = []labelField{
	{"qr", "QR-Code (Infoseite)", ""},
	{"logo", "Logo", ""},
	{"name", "Bezeichnung", "SPS Linie 2"},
	{"type", "Typ/Hersteller/Modell", "Steuerung Siemens S7-1500"},
	{"path", "Anlagenpfad bzw. Standort", "Halle 1-Linie 2"},
	{"numkey", "Beschriftung der Nummer", "Serien-Nr."},
	{"num", "Inventar-/Serien-Nr.", "S Q4K-12345"},
	{"ip", "IP-Adresse", "192.168.10.20"},
	{"hintkey", "Hinweisfrage", "Problem?"},
	{"hint", "Hinweistext", "QR scannen"},
	{"text", "Freitext", "Freitext"},
}

var toolLabelFields = []labelField{
	{"qr", "QR-Code (Akte des Werkzeugs)", ""},
	{"logo", "Logo", ""},
	{"name", "Bezeichnung", "Sägeband 260 x 1,4"},
	{"type", "Art, Typ und Maße", "Sägeband 9400 × 260 × 1,4"},
	{"path", "Stammplatz", "Schärferei-Regal 2"},
	{"numkey", "Beschriftung der Nummer", "Werkzeug-Nr."},
	{"num", "Werkzeug-Nr.", "WZ-00012"},
	{"dims", "Maße", "9400 × 260 × 1,4"},
	{"maker", "Hersteller", "Muster GmbH"},
	{"hintkey", "Beschriftung der Gravur", "Gravur"},
	{"hint", "Eingravierte Nummer", "A 12"},
	{"text", "Freitext", "Freitext"},
}

var kanbanLabelFields = []labelField{
	{"qr", "QR-Code (Karte)", ""},
	{"logo", "Logo", ""},
	{"no", "Kartennummer", "2/3"},
	{"name", "Bezeichnung", "Rillenkugellager 6205-2RSH"},
	{"pn", "Teilenummer", "4711-6205-2RSH-C3"},
	{"qty", "Menge je Behälter", "50 Stück"},
	{"path", "Lagerpfad", "Lager-Regal A-Fach 3"},
	{"infra", "Anlage (Zugehörigkeit)", "Halle 1-Linie 2-Presse 3"},
	{"supplier", "Lieferant", "Muster GmbH"},
	{"contract", "Rahmenvertrag", "RV 2026-004"},
	{"lead", "Lieferzeit", "5 Tage"},
	{"notes", "Hinweis des Regelkreises", "Nur Originalteile"},
	{"empty", "Text „Behälter leer? …“", kanbanEmptyHint},
	{"text", "Freitext", "Freitext"},
}

// labelFieldsFor: Felder der Art (nil = unbekannte Art).
func labelFieldsFor(kind string) []labelField {
	switch kind {
	case "part":
		out := make([]labelField, 0, len(labelFields))
		for _, f := range labelFields {
			out = append(out, labelField(f))
		}
		return out
	case "asset":
		return assetLabelFields
	case "it":
		return itLabelFields
	case "kanban":
		return kanbanLabelFields
	case "tool":
		return toolLabelFields
	}
	return nil
}

func labelKindLabel(kind string) string {
	for _, k := range labelKinds {
		if k.Key == kind {
			return k.Label
		}
	}
	return ""
}

// Grenzen eigener Etikettengrößen in mm.
const (
	labelMinW, labelMaxW = 20.0, 297.0
	labelMinH, labelMaxH = 10.0, 420.0
)

// labelSizeFor: festes Format (key) oder eigene Größe (key leer). false = ungültig.
func labelSizeFor(key string, w, h float64) (labelSize, bool) {
	if key != "" {
		s := labelSizeByKey(key)
		return s, s.Key == key
	}
	w, h = math.Round(w*10)/10, math.Round(h*10)/10
	if !(w >= labelMinW && w <= labelMaxW && h >= labelMinH && h <= labelMaxH) {
		return labelSize{}, false
	}
	mm := func(v float64) string { return strings.Replace(strconv.FormatFloat(v, 'f', -1, 64), ".", ",", 1) }
	return labelSize{Label: mm(w) + " × " + mm(h) + " mm", W: w, H: h, Compact: h < 34}, true
}

// stacked: zu schmal für „QR links, Text rechts“ – dann Text oben, QR-Code unten.
func stacked(s labelSize) bool { return s.W < s.H*1.2 }

// defaultKindLayout: Ausgangslayout einer neuen Vorlage der Art, zugleich die mitgelieferte Gestaltung (label_rows.go). Größen, die
// dafür zu klein sind, bekommen die einfache Aufteilung (classicKindLayout).
func defaultKindLayout(kind string, s labelSize) labelLayout {
	var l labelLayout
	ok := false
	switch {
	case kind == "asset" && s.poster():
		l, ok = posterLayout(s), true
	case kind != "kanban":
		l, ok = fitLabelLayout(kind, s)
	case math.Min(s.W, s.H) >= kanbanCardW && math.Max(s.W, s.H) >= kanbanCardH:
		l, ok = kanbanCardLayout(s), true
	}
	if !ok {
		l = classicKindLayout(kind, s)
		fitOldRows(&l)
		return l
	}
	l.fill(labelFieldsFor(kind), s, func(key string) labelElement {
		return labelElement{Key: key, X: 1, Y: 1, W: math.Max(1, s.W-2), H: 2.5, Size: 6, Min: labelMinSide, Lines: 1}
	})
	return l
}

// classicKindLayout: QR-Code neben oder unter den Zeilen, jede in fester Höhe und bei Bedarf gestaucht.
func classicKindLayout(kind string, s labelSize) labelLayout {
	var l labelLayout
	switch {
	case kind == "part":
		rows := append([]stackRow(nil), partStack...)
		if s.W < 40 { // schmal: „Min 4 Stück“ in eigener Zeile, die Nummer kleiner – sonst schneidet der Druck beides ab
			for i := range rows {
				switch r := &rows[i]; r.key {
				case "min":
					r.rightOfPrev = false
				case "pn":
					r.pt = math.Min(r.pt, math.Floor((s.W-3)/partNumberMMPerPt*10)/10)
				}
			}
		}
		l = stackedLayout(s, rows)
	case assetLike(kind) && !stacked(s):
		l = assetColumnLayout(kind, s)
	case assetLike(kind):
		l = stackedLayout(s, assetStack)
		addNameLogo(&l, s)
	case kind == "kanban" && !stacked(s):
		l = kanbanColumnLayout(s)
	case kind == "kanban":
		card := kanbanLabelSize()
		k := math.Min(s.W/card.W, s.H/card.H)
		l = kanbanCardLayout(card)
		for i := range l.Elements { // die kleinste Schrift schrumpft mit der Karte
			l.Elements[i].Min = math.Max(4, l.Elements[i].Min*k)
		}
		l = scaleLayout(l, card, s)
	}
	// begrenzen und die fehlenden Felder der Art ausgeblendet ergänzen
	l.fill(labelFieldsFor(kind), s, func(key string) labelElement {
		return labelElement{Key: key, X: 1, Y: 1, W: math.Max(1, s.W-2), H: 2.5, Size: 6, Lines: 1}
	})
	asset := assetLike(kind)
	if kind == "part" { // kleine Überschneidungen beseitigen
		trimOverlaps(&l)
	}
	// Passt das nicht auf die Größe (oder die Nummer nicht in ihr Feld), die Zeilen neu verteilen
	if kind == "part" && !stacked(s) || !usableLayout(l) || asset && numberCut(l) {
		l = rowFitLayout(kind, s)
		l.fill(labelFieldsFor(kind), s, func(key string) labelElement {
			return labelElement{Key: key, X: 0, Y: 0, W: s.W, H: 2.5, Size: 6, Lines: 1}
		})
	}
	if kind == "kanban" && s.W <= 40 { // schmal: lieber der Wert als der Vorsatz (etwa 0,19 mm je Zeichen und Punkt)
		for i := range l.Elements {
			if e := &l.Elements[i]; float64(len([]rune(e.Prefix)))*0.19*e.Size > e.W/2 {
				e.Prefix = ""
			}
		}
	}
	if asset { // die Nummer kleiner setzen statt abschneiden
		for i := range l.Elements {
			if e := &l.Elements[i]; e.Key == "num" {
				e.Size = math.Max(4, math.Min(e.Size, math.Floor(e.W/numberMMPerPt*10)/10))
			}
		}
	}
	return l
}

// numberMMPerPt: Breite einer 13-stelligen Nummer in Courier je Punkt Schriftgröße.
const numberMMPerPt = 13 * 0.212

// partNumberMMPerPt: ebenso für eine 17-stellige Teilenummer (so lang wie das Beispiel im Designer).
const partNumberMMPerPt = 17 * 0.212

// numberCut: Die Nummer passt auch in der kleinsten Schrift nicht in ihr Feld.
func numberCut(l labelLayout) bool {
	for _, e := range l.Elements {
		if e.Key == "num" && e.Visible && e.W < 4*numberMMPerPt {
			return true
		}
	}
	return false
}

// logoNameW: ab dieser Breite der Namenszeile passen Name (12 mm) und Logo nebeneinander.
const logoNameW = 24.5

// addNameLogo setzt das Logo rechts in die Namenszeile, wenn sie breit genug ist.
func addNameLogo(l *labelLayout, s labelSize) {
	if s.Compact {
		return
	}
	for i := range l.Elements {
		if e := &l.Elements[i]; e.Key == "name" && e.W >= logoNameW {
			lw := 12.0
			if s.W < 40 { // schmal: der Name braucht den Platz, das Logo wird kleiner
				lw = 8
			}
			logo := labelElement{Key: "logo", X: e.X + e.W - lw, Y: e.Y, W: lw, H: math.Min(3.6, e.H), Visible: true}
			e.W -= lw + 0.5
			if s.W < 40 { // Namen wie „SPS Linie 2“ sollen ganz dastehen
				e.Size = math.Min(e.Size, math.Floor(e.W*4.7)/10)
			}
			l.Elements = append(l.Elements, logo)
			return
		}
	}
}

// trimOverlaps: überschneidet sich etwas, endet der Text vor dem Logo bzw. das obere Feld
// vor dem unteren. Reicht das nicht, meldet usableLayout das.
func trimOverlaps(l *labelLayout) {
	for i := range l.Elements {
		for j := range l.Elements {
			a, b := &l.Elements[i], &l.Elements[j]
			if i == j || !a.Visible || !b.Visible || a.Key == "qr" || a.Key == "logo" ||
				a.X+a.W <= b.X+0.05 || b.X+b.W <= a.X+0.05 || a.Y+a.H <= b.Y+0.05 || b.Y+b.H <= a.Y+0.05 {
				continue
			}
			if b.Key == "logo" {
				a.W = math.Max(1, math.Floor((b.X-0.5-a.X)*10)/10)
			} else if a.Y < b.Y {
				a.H = math.Floor((b.Y-a.Y)*10+0.001) / 10
			}
		}
	}
}

// usableLayout: keine sichtbaren Felder übereinander, keine zu schmalen oder zu flachen.
func usableLayout(l labelLayout) bool {
	for i, a := range l.Elements {
		if !a.Visible {
			continue
		}
		if a.Key != "qr" && a.Key != "logo" && (a.W < 4 || a.H < 1.5 || a.Key == "name" && a.W < 12) {
			return false
		}
		for _, b := range l.Elements[i+1:] {
			if b.Visible && a.X+a.W > b.X+0.05 && b.X+b.W > a.X+0.05 && a.Y+a.H > b.Y+0.05 && b.Y+b.H > a.Y+0.05 {
				return false
			}
		}
	}
	return true
}

// fitRows: Zeilen der Art in Anzeigereihenfolge und ihre Schlüssel nach Wichtigkeit.
func fitRows(kind string, s labelSize) ([]stackRow, []string) {
	if kind == "kanban" {
		return kanbanColumn, []string{"no", "name", "qty", "pn", "path", "supplier", "empty", "contract", "lead", "notes"}
	}
	if kind == "part" {
		return partStack, []string{"loc", "name", "pn", "min", "mf", "path"}
	}
	rows := append([]stackRow(nil), assetStack...)
	if kind == "it" { // IP wie in der Nachbildung ausgeblendet
		rows = append(rows, stackRow{key: "ip", h: 2.2, pt: 6, mono: true, prefix: "IP ", hidden: true})
	}
	order := []string{"name", "num", "type", "hint", "path", "numkey", "hintkey"}
	if s.Compact { // kompakt ohne Anlagenpfad, wie das mitgelieferte Etikett
		order = []string{"name", "num", "type", "hint", "numkey", "hintkey"}
	}
	return rows, order
}

// rowFitLayout: Ausgangslayout für Größen, auf die die Nachbildung nicht passt. QR-Code links
// (quer) oder unten (hoch), die Zeilen nach Wichtigkeit, so viele wie Platz haben.
func rowFitLayout(kind string, s labelSize) labelLayout {
	const gap, minH, logoH = 0.2, 1.5, 3.9
	rows, order := fitRows(kind, s)
	pad := math.Max(0.5, math.Min(1.5, 0.1*math.Min(s.W, s.H)))
	var qr labelElement
	var x, y, w, height float64
	// Hochkant nur, wenn unter dem Text genug Zeilen bleiben: ein höheres Etikett zeigt nie weniger.
	lines := func(h float64) int { return min(len(order), int((h+gap)/(minH+gap))) }
	sideQ, stackQ := math.Min(s.H-2*pad, s.W*0.45), math.Min(s.W-2*pad, s.H*0.55)
	if s.W-s.H >= 6 || lines(s.H-stackQ-3*pad) < lines(s.H-2*pad) {
		q := sideQ
		qr = labelElement{Key: "qr", X: pad, Y: pad, W: q, H: q, Visible: true}
		x, y = pad+q+1, pad
		w, height = s.W-x-pad, s.H-2*pad
	} else {
		q := stackQ
		qr = labelElement{Key: "qr", X: (s.W - q) / 2, Y: s.H - pad - q, W: q, H: q, Visible: true}
		x, y, w, height = pad, pad, s.W-2*pad, s.H-q-3*pad
	}
	take := map[string]bool{}
	n, nominal := 0, 0.0
	for _, key := range order {
		for _, r := range rows {
			if r.key == key && float64(n+1)*minH+float64(n)*gap <= height {
				take[key], n, nominal = true, n+1, nominal+r.h
			}
		}
	}
	el := []labelElement{qr}
	// Logo in eigener Zeile: beim Kanban, sonst nur in schmalen Spalten (breite tragen es in der Namenszeile)
	logoRoom := nominal // Kanban: nur, wenn die Zeilen nicht gestaucht werden müssen
	if kind != "kanban" {
		logoRoom = float64(n) * minH
	}
	if !s.Compact && w >= 16 && (kind == "kanban" || w < logoNameW) && height-logoH >= logoRoom+float64(n-1)*gap {
		el = append(el, labelElement{Key: "logo", X: x + w - 12, Y: y, W: 12, H: 3.6, Visible: true})
		y, height = y+logoH, height-logoH
	}
	// passt nicht alles in voller Höhe: jede Zeile zwischen Mindest- und Wunschhöhe stauchen
	k, avail := 1.0, height-float64(n-1)*gap
	if nominal > avail {
		k = (avail - float64(n)*minH) / (nominal - float64(n)*minH)
	}
	rowH := func(r stackRow) float64 {
		if k < 1 {
			return minH + (r.h-minH)*k
		}
		return r.h
	}
	place := func(r stackRow, x, w float64) {
		h := rowH(r)
		size := math.Max(4, math.Min(r.pt, h*2.6))
		lines := 1
		if r.lines > 1 && h >= size*0.8 {
			lines = r.lines
		}
		el = append(el, labelElement{Key: r.key, X: x, Y: y, W: w, H: h, Size: size, Bold: r.bold, Mono: r.mono,
			Line: r.line, Lines: lines, Prefix: r.prefix, Visible: true})
		y += h + gap
	}
	// Schmale Spalte neben dem QR-Code: Name (und wenn möglich die Nummer) über die ganze Breite,
	// der QR-Code rückt darunter neben die übrigen Zeilen.
	var top []string
	if qr.X == pad && qr.Y == pad && w < 16 {
		for _, keys := range [][]string{{"no", "loc", "name", "numkey", "num"}, {"name", "num"}, {"name"}} {
			used := 0.0
			for _, r := range rows {
				if take[r.key] && slices.Contains(keys, r.key) {
					used += rowH(r) + gap
				}
			}
			if used > 0 && used+math.Min(qr.H, 8) <= height { // der QR-Code darf dafür kleiner werden
				top = keys
				break
			}
		}
	}
	for _, r := range rows {
		if take[r.key] && slices.Contains(top, r.key) {
			place(r, pad, s.W-2*pad)
		}
	}
	if top != nil {
		q := math.Min(qr.H, pad+height-y)
		el[0].Y, el[0].W, el[0].H = y, q, q
	}
	for _, r := range rows {
		if take[r.key] && !slices.Contains(top, r.key) {
			place(r, x, w)
		}
	}
	l := labelLayout{Size: s.Key, Elements: el}
	if kind != "kanban" {
		addNameLogo(&l, s)
	}
	return l
}

// stackRow: eine Zeile im Text-Bereich; h in mm, pt Schriftgröße.
type stackRow struct {
	key         string
	h, pt       float64
	bold, mono  bool
	line        bool
	lines       int
	prefix      string
	hidden      bool
	rightOfPrev bool // gleiche Zeile wie die vorige, rechtes Drittel
}

var partStack = []stackRow{
	{key: "loc", h: 4.4, pt: 11, bold: true, line: true},
	{key: "path", h: 2.6, pt: 5.5},
	{key: "name", h: 6.8, pt: 8.5, bold: true, lines: 2},
	{key: "pn", h: 3.6, pt: 10, bold: true, mono: true},
	{key: "mf", h: 3.4, pt: 7, bold: true},
	{key: "min", h: 3.4, pt: 7.5, bold: true, prefix: "Min ", rightOfPrev: true},
}

var assetStack = []stackRow{
	{key: "name", h: 4.4, pt: 11, bold: true, line: true},
	{key: "type", h: 6.8, pt: 8.5, bold: true, lines: 2},
	{key: "path", h: 2.6, pt: 5.5},
	{key: "numkey", h: 2.2, pt: 5},
	{key: "num", h: 3.6, pt: 10, bold: true, mono: true},
	{key: "hintkey", h: 2.2, pt: 5},
	{key: "hint", h: 3.6, pt: 9, bold: true},
}

// placeRows setzt die Zeilen untereinander in das Feld (x, y, w) und staucht sie, bis sie in
// die Höhe passen.
func placeRows(rows []stackRow, x, y, w, height float64) []labelElement {
	total := 0.0
	for _, r := range rows {
		if !r.rightOfPrev {
			total += r.h + 0.3
		}
	}
	k := 1.0
	if total > height && total > 0 {
		k = height / total
	}
	var out []labelElement
	prevY := y
	for _, r := range rows {
		e := labelElement{Key: r.key, X: x, Y: y, W: w, H: r.h * k, Size: math.Max(4, r.pt*k), Bold: r.bold, Mono: r.mono,
			Line: r.line, Lines: max(1, r.lines), Prefix: r.prefix, Visible: !r.hidden}
		if r.rightOfPrev && len(out) > 0 {
			p := &out[len(out)-1]
			p.W = w * 0.62
			e.X, e.Y, e.W, e.Align = x+w*0.62, prevY, w*0.38, "right"
		} else {
			prevY = y
			y += (r.h + 0.3) * k
		}
		out = append(out, e)
	}
	return out
}

func stackedLayout(s labelSize, rows []stackRow) labelLayout {
	const pad = 1.5
	q := math.Min(s.W-2*pad, s.H*0.45)
	el := []labelElement{{Key: "qr", X: (s.W - q) / 2, Y: s.H - pad - q, W: q, H: q, Visible: true}}
	el = append(el, placeRows(rows, pad, pad, s.W-2*pad, s.H-q-3*pad)...)
	return labelLayout{Size: s.Key, Elements: el}
}

// assetColumnLayout: wie das mitgelieferte Anlagen-/IT-Etikett (QR links, Texte rechts).
func assetColumnLayout(kind string, s labelSize) labelLayout {
	const pad = 1.5
	q := s.H - 2*pad
	tx := pad + q + 1.5
	tw := s.W - tx - 2
	fs := func(c, n float64) float64 {
		if s.Compact {
			return c
		}
		return n
	}
	locH, nameH, rowH := fs(3.6, 4.4), fs(5.6, 6.8), fs(3.2, 3.8)
	typeY := pad + locH + fs(0.6, 2.8)
	numY := s.H - pad - rowH
	logoX, nameW := s.W-13.5, tw
	if !s.Compact {
		nameW = math.Min(tw, logoX-0.5-tx) // der Name endet vor dem Logo
	}
	el := []labelElement{
		{Key: "qr", X: pad, Y: pad, W: q, H: q, Visible: true},
		{Key: "logo", X: logoX, Y: 1.2, W: 12, H: 3.6, Visible: !s.Compact},
		{Key: "name", X: tx, Y: pad, W: nameW, H: locH, Size: fs(9, 11), Bold: true, Lines: 1, Line: true, Visible: true},
		{Key: "type", X: tx, Y: typeY, W: tw, H: nameH, Size: fs(7, 8.5), Bold: true, Lines: 2, Visible: true},
		{Key: "path", X: tx, Y: typeY + nameH + 0.2, W: tw, H: 2.2, Size: 5.5, Lines: 1, Visible: !s.Compact},
		{Key: "numkey", X: tx, Y: numY - 2.2, W: tw * 0.62, H: 2.2, Size: 5, Lines: 1, Visible: true},
		{Key: "num", X: tx, Y: numY, W: tw * 0.62, H: rowH, Size: fs(8, 10), Bold: true, Mono: true, Lines: 1, Visible: true},
		{Key: "hintkey", X: tx + tw*0.62, Y: numY - 2.2, W: tw * 0.38, H: 2.2, Size: 5, Align: "right", Lines: 1, Visible: true},
		{Key: "hint", X: tx + tw*0.62, Y: numY, W: tw * 0.38, H: rowH, Size: fs(6.5, 7.5), Bold: true, Align: "right", Lines: 1, Visible: true},
	}
	if kind == "it" {
		el = append(el, labelElement{Key: "ip", X: tx, Y: numY - 4.6, W: tw, H: 2.2, Size: 6, Mono: true, Lines: 1, Prefix: "IP "})
	}
	return labelLayout{Size: s.Key, Elements: el}
}

var kanbanColumn = []stackRow{
	{key: "no", h: 5, pt: 12, bold: true, line: true, prefix: "Kanban-Karte "},
	{key: "name", h: 7, pt: 9, bold: true, lines: 2},
	{key: "pn", h: 3.6, pt: 9, mono: true},
	{key: "qty", h: 3.8, pt: 9, bold: true, prefix: "Menge je Behälter: "},
	{key: "path", h: 2.8, pt: 6, prefix: "Lagerplatz: "},
	{key: "supplier", h: 2.8, pt: 6, prefix: "Lieferant: "},
	{key: "contract", h: 2.8, pt: 6, prefix: "Rahmenvertrag: "},
	{key: "lead", h: 2.8, pt: 6, prefix: "Lieferzeit: "},
	{key: "notes", h: 4.8, pt: 6, lines: 2, prefix: "Hinweis: "},
	{key: "empty", h: 4.8, pt: 5.5, lines: 2},
}

func kanbanColumnLayout(s labelSize) labelLayout {
	const pad = 1.5
	q := math.Min(s.H-2*pad, s.W*0.38)
	tx := pad + q + 1.5
	el := []labelElement{{Key: "qr", X: pad, Y: pad, W: q, H: q, Visible: true}}
	el = append(el, placeRows(kanbanColumn, tx, pad, s.W-tx-pad, s.H-2*pad)...)
	return labelLayout{Size: s.Key, Elements: el}
}

// scaleLayout rechnet ein Layout maßstäblich auf eine andere Größe um; die Schrift mit dem
// kleineren Faktor. Ein eingepasstes Bild behält sein Seitenverhältnis (mittig in seiner Fläche); was darauf
// liegt, wandert mit, damit der QR-Code auf dem Schild bleibt. Das Ausgangslayout bleibt unverändert.
func scaleLayout(l labelLayout, from, to labelSize) labelLayout {
	sx, sy := to.W/from.W, to.H/from.H
	k := math.Min(sx, sy)
	out := labelLayout{Size: to.Key, Elements: make([]labelElement, len(l.Elements))}
	for i, e := range l.Elements {
		if m := l.imageUnder(i); m != nil {
			x, y := (m.X+m.W/2)*sx, (m.Y+m.H/2)*sy
			e.X, e.Y = x+(e.X-m.X-m.W/2)*k, y+(e.Y-m.Y-m.H/2)*k
			e.W, e.H = e.W*k, e.H*k
			out.Elements[i] = scaleStyle(e, k, to)
			continue
		}
		e.X, e.W = e.X*sx, e.W*sx
		e.Y, e.H = e.Y*sy, e.H*sy
		if e.Rot == 90 || e.Rot == 270 { // gedreht: Länge läuft entlang der anderen Achse
			cx, cy := e.X+e.W/2, e.Y+e.H/2
			e.W, e.H = e.W/sx*sy, e.H/sy*sx
			e.X, e.Y = cx-e.W/2, cy-e.H/2
		}
		out.Elements[i] = scaleStyle(e, k, to)
	}
	return out
}

func scaleStyle(e labelElement, k float64, to labelSize) labelElement {
	if e.Th > 0 {
		e.Th = math.Round(e.Th*k*10) / 10
	}
	if size := e.Size; size > 0 {
		e.Size = math.Max(4, math.Min(labelMaxPt(to), math.Round(size*k*10)/10))
		if e.Min > 0 { // die kleinste Schrift gilt auch auf dem kleineren Etikett; reicht der Platz nicht, wird der Text gekürzt
			e.Min = math.Min(e.Min, size)
			e.Size = math.Max(e.Size, e.Min)
		}
	}
	return roundElement(e)
}

// sanitizeFor: Werte begrenzen, Felder anderer Arten verwerfen, fehlende ausgeblendet ergänzen.
func (l *labelLayout) sanitizeFor(kind string, s labelSize) {
	defaults := defaultKindLayout(kind, s)
	if !labelImages(kind) {
		l.Elements = slices.DeleteFunc(slices.Clone(l.Elements), func(e labelElement) bool { return e.Key == labelKeyImage })
	}
	l.fill(labelFieldsFor(kind), s, func(key string) labelElement {
		for _, d := range defaults.Elements {
			if d.Key == key {
				return d
			}
		}
		return labelElement{Key: key, X: 1, Y: 1, W: 10, H: 2.5, Size: 6}
	})
}

func (l *labelLayout) fill(fields []labelField, s labelSize, missing func(key string) labelElement) {
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Key] = true
	}
	clamp := func(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
	seen := map[string]bool{}
	ids := map[string]bool{}
	extras := 0
	var out []labelElement
	for _, e := range l.Elements {
		e.cleanImage()
		if isLabelExtraKey(e.Key) { // Zusatzelement: beliebig oft, aber mit eigener Kennung
			if extras >= labelMaxExtras || !labelIDRe.MatchString(e.ID) || ids[e.ID] {
				continue
			}
			ids[e.ID], extras = true, extras+1
			if e.Key == labelKeyBarcode {
				e.Src = strings.TrimSpace(e.Src)
				if e.Src != "" && (!known[e.Src] || e.Src == "qr" || e.Src == "logo") {
					e.Src = ""
				}
				e.Rot = labelRot(e.Rot)
			}
			e.Th = labelThickness(e.Th, e.Key)
			e.Name = truncateRunes(printSafe(e.Name), 60)
			e.Max, e.Prefix = 0, ""
			if e.Key != labelKeyXText || !(e.Min > 0) || e.Lines < 1 || e.Lines > labelMaxLines { // mehrere Zeilen nur mit kleinster Schrift
				e.Lines = 1
			}
			if e.Key != labelKeyXText && e.Key != labelKeyBarcode {
				e.Text = ""
			}
			if e.Key == labelKeyXText && strings.ContainsAny(e.Text, "\r\n") {
				e.Text = truncateRunes(printSafeNL(e.Text), 120) // fester Zeilenumbruch (Alt+Enter)
			}
			e = clampLabelElement(e, s)
			out = append(out, roundElement(e))
			continue
		}
		if !known[e.Key] || seen[e.Key] {
			continue
		}
		seen[e.Key] = true
		e.ID, e.Src, e.Hri, e.Th, e.Name = "", "", false, 0, ""
		e.Rot = labelRot(e.Rot)
		if e.Key == "qr" || e.Key == "logo" {
			e.Rot = 0
		}
		e.X, e.Y = clamp(e.X, 0, s.W-1), clamp(e.Y, 0, s.H-1)
		e.W, e.H = clamp(e.W, 1, s.W-e.X), clamp(e.H, 1, s.H-e.Y)
		e.Size = clamp(e.Size, 4, labelMaxPt(s))
		e.Min = labelMinSize(e)
		if e.Align != "center" && e.Align != "right" {
			e.Align = "left"
		}
		if e.Max < 0 || e.Max > 200 {
			e.Max = 0
		}
		if e.Lines < 1 || e.Lines > labelMaxLines {
			e.Lines = 1
		}
		// Präfix nicht beschneiden: das Leerzeichen am Ende trennt es vom Wert („Min 5“)
		if p := []rune(printSafe(e.Prefix)); len(p) > 30 {
			e.Prefix = string(p[:30])
		} else {
			e.Prefix = string(p)
		}
		e.Text = truncateRunes(labelTextSafe(e.Text), 120)
		out = append(out, roundElement(e))
	}
	for _, f := range fields {
		if !seen[f.Key] {
			d := missing(f.Key)
			d.Visible = false
			out = append(out, roundElement(d))
		}
	}
	l.Size, l.Elements = s.Key, out
}

const labelMaxExtras = 40

// labelMinSize: kleinste Schrift 3 pt bis zur Schriftgröße, 0 = aus; nur bei Texten.
func labelMinSize(e labelElement) float64 {
	if !(e.Min > 0) || e.Key == "qr" || e.Key == "logo" || isLabelExtraKey(e.Key) && e.Key != labelKeyXText {
		return 0
	}
	return math.Max(3, math.Min(e.Min, e.Size))
}

var labelIDRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// labelRot: nur 0/90/180/270.
func labelRot(r int) int {
	r = ((r % 360) + 360) % 360
	if r%90 != 0 {
		return 0
	}
	return r
}

// labelThickness: Strichstärke in mm (0,1–5; Vorgabe 0,3) – nur für Linie und Kasten.
func labelThickness(t float64, key string) float64 {
	if key != labelKeyLine && key != labelKeyBox {
		return 0
	}
	if t <= 0 {
		return 0.3
	}
	return math.Max(0.1, math.Min(5, math.Round(t*10)/10))
}

func clampLabelElement(e labelElement, s labelSize) labelElement {
	clamp := func(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
	e.X, e.Y = clamp(e.X, 0, s.W-1), clamp(e.Y, 0, s.H-1)
	e.W, e.H = clamp(e.W, 1, s.W-e.X), clamp(e.H, 1, s.H-e.Y)
	e.Size = clamp(e.Size, 4, labelMaxPt(s))
	e.Min = labelMinSize(e)
	if e.Align != "center" && e.Align != "right" {
		e.Align = "left"
	}
	return e
}

// isPathKey: Felder mit Pfad, lange werden kleiner gesetzt statt abgeschnitten.
func isPathKey(key string) bool { return key == "path" || key == "infra" }

// labelMaxBreaks: mehr feste Zeilenumbrüche als Zeilen (höchstens 4) hat ein Freitext nicht.
const labelMaxBreaks = 3

// printSafeNL wie printSafe, behält aber feste Zeilenumbrüche (Alt+Enter im Designer): „\r\n“ und „\r“ werden zu „\n“, jede Zeile wird
// am Rand beschnitten, am Anfang und Ende entfallen leere Zeilen, es bleiben höchstens labelMaxBreaks Umbrüche (der Rest wird angehängt).
func printSafeNL(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	parts := strings.Split(s, "\n")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(printSafe(p))
	}
	for len(parts) > 0 && parts[0] == "" {
		parts = parts[1:]
	}
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > labelMaxBreaks+1 {
		parts = append(parts[:labelMaxBreaks], strings.Join(parts[labelMaxBreaks:], " "))
	}
	return strings.Join(parts, "\n")
}

// labelTextSafe: Freitext eines Etiketts. Ohne Umbruch genau wie printSafe (bestehende Vorlagen bleiben gleich), mit Umbruch printSafeNL.
func labelTextSafe(s string) string {
	if strings.ContainsAny(s, "\r\n") {
		return printSafeNL(s)
	}
	return printSafe(s)
}

// printSafe entfernt Steuerzeichen (Zeilenumbruch und Tabulator werden zum Leerzeichen).
func printSafe(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || r == 0xFFFE || r == 0xFFFF:
			return -1
		}
		return r
	}, s)
}
