package protocol

// Gruppierung mit Zwischensummen (Entwurf Dokumenten-Designer 5.5) für Tabellen und Wiederholbereiche: Die Datensätze
// werden nach einer Spalte zusammengefasst, je Gruppe eine Überschrift (Row.Group) und auf Wunsch eine Summenzeile
// (Row.Sum). Überschriften und Summen der Quelle entfallen dabei, sie gelten nur für deren Reihenfolge.

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// DurationText: eine Dauer in Minuten, wie sie in Listen und Protokollen steht.
func DurationText(min int) string {
	h := min / 60
	m := min % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dmin", h, m)
	}
	return fmt.Sprintf("%dmin", m)
}

var (
	durationRe = regexp.MustCompile(`^(?:(\d{1,9})h )?(\d{1,9})min$`)
	quantityRe = regexp.MustCompile(`^(-?\d{1,12}(?:[.,]\d{1,6})?)(?: +(.+))?$`)
)

// subtotal: die Summe gedruckter Werte – Dauern („1h 05min“) oder Mengen mit Einheit („2 Stk.“, je Einheit getrennt).
// Gerechnet wird mit Brüchen (exakt, ohne Rundung). Leere Werte zählen nicht. Lässt sich ein Wert nicht lesen, steht „–“ da statt einer falschen Summe.
func subtotal(values []string) string {
	const none = "–"
	minutes, durations := 0, 0
	sums := map[string]*big.Rat{}
	var units []string
	comma := false
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || v == none {
			continue
		}
		if m := durationRe.FindStringSubmatch(v); m != nil {
			h, _ := strconv.Atoi(m[1]) // ohne Stunden: 0
			min, _ := strconv.Atoi(m[2])
			minutes += h*60 + min
			durations++
			continue
		}
		m := quantityRe.FindStringSubmatch(v)
		if m == nil {
			return none
		}
		comma = comma || strings.Contains(m[1], ",")
		n, ok := new(big.Rat).SetString(strings.Replace(m[1], ",", ".", 1))
		if !ok {
			return none
		}
		if sums[m[2]] == nil {
			sums[m[2]] = new(big.Rat)
			units = append(units, m[2])
		}
		sums[m[2]].Add(sums[m[2]], n)
	}
	switch {
	case durations > 0 && len(units) == 0:
		return DurationText(minutes)
	case durations > 0 || len(units) == 0:
		return none
	}
	parts := make([]string, len(units))
	for i, u := range units {
		// höchstens 6 Nachkommastellen je Wert (quantityRe), so ist auch die Summe genau
		n := strings.TrimRight(strings.TrimRight(sums[u].FloatString(6), "0"), ".")
		if comma {
			n = strings.Replace(n, ".", ",", 1)
		}
		parts[i] = strings.TrimSpace(n + " " + u)
	}
	return strings.Join(parts, " + ")
}

// labelColumn: in der breitesten Spalte, die nicht summiert wird, steht „Summe <Gruppe>“.
func labelColumn(cols []Column, sum string) (key string) {
	width := -1.0
	for _, c := range cols {
		if c.Key != sum && c.W > width {
			key, width = c.Key, c.W
		}
	}
	return key
}

// tableFor: die Zeilen der Quelle, wie das Objekt e sie druckt (gruppiert, wenn GroupBy gesetzt ist).
func (r *renderer) tableFor(e Element) Table {
	t := r.d.Tables[e.Source]
	if e.GroupBy == "" {
		return t
	}
	var order []string
	groups := map[string][]Row{}
	for _, row := range t.Rows {
		if row.Group != "" || row.Sum {
			continue
		}
		g := strings.TrimSpace(row.Cells[e.GroupBy])
		if g == "" {
			g = "–"
		}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], row)
	}
	out := Table{Empty: t.Empty}
	label := labelColumn(e.Columns, e.GroupSum)
	for _, g := range order {
		out.Rows = append(out.Rows, Row{Group: g})
		out.Rows = append(out.Rows, groups[g]...)
		if e.GroupSum == "" {
			continue
		}
		values := make([]string, 0, len(groups[g]))
		for _, row := range groups[g] {
			if !row.Muted { // gedämpfte Zeilen (unbestätigt) zählen nicht
				values = append(values, row.Cells[e.GroupSum])
			}
		}
		total := subtotal(values)
		foot := Row{Sum: true, Cells: map[string]string{e.GroupSum: total}, footer: "Summe " + g + ": " + total}
		if label != "" {
			foot.Cells[label] = "Summe " + g
		}
		out.Rows = append(out.Rows, foot)
	}
	return out
}
