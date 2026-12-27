package document

// Prüfung der Wiederholbereiche (Entwurf Dokumenten-Designer 5.5).

import (
	"fmt"
	"maps"
	"slices"

	"pdh/internal/modules/protocol"
)

const (
	maxRepeats    = 10
	maxRepeatCols = 10
	maxRepeatGap  = 30
	maxRepeatKids = 30
)

// SourceColumns: die Spalten einer Quelle über alle Arten.
func SourceColumns(source string) []string {
	var out []string
	for _, info := range kinds {
		out = append(out, info.Catalog.Tables[source]...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// withColumns: der Katalog samt den Spalten der Quelle als Felder.
func withColumns(cat Catalog, source string) Catalog {
	fields := maps.Clone(cat.Fields)
	if fields == nil {
		fields = map[string]string{}
	}
	for _, c := range cat.Tables[source] {
		fields[c] = c
	}
	cat.Fields = fields
	return cat
}

// checkRepeats: Quelle, Größe und was in den Rahmen liegt. Objekte liegen ganz darin oder ganz außerhalb.
func checkRepeats(info KindInfo, d Definition, pg Page, path string, add func(string, string, ...any)) {
	var m Master
	for _, mm := range d.Masters {
		if mm.Key == pg.Master {
			m = mm
		}
	}
	// wie beim Zeichnen: unter dem Dokumentenkopf liegen noch 2 mm (pageTemplate)
	docH := 0.0
	if h, ok := docHeaderHeight[d.Header.Style]; ok {
		docH = h + 2
	}
	contentW, contentH := d.Format.W-2*m.Margin, d.Format.H-21-m.HeaderH-m.FooterH-docH
	owner := protocol.RepeatOf(pg.Body)
	kids := map[int]int{}
	for i, f := range pg.Body {
		if f.Type != protocol.ElRepeat {
			continue
		}
		p := fmt.Sprintf("%s[%d]", path, i)
		if _, ok := info.Catalog.Tables[f.Source]; !ok {
			add(p+".source", "Die Tabelle „%s“ gibt es nicht.", f.Source)
		}
		if f.W < 5 || f.H < 3 {
			add(p, "Ein Wiederholbereich ist mindestens 5 mm breit und 3 mm hoch.")
		}
		cols := float64(max(f.Cols, 1))
		if f.X+cols*f.W+(cols-1)*f.Gap > contentW+0.01 {
			add(p+".cols", "Die Spalten des Wiederholbereichs passen nicht nebeneinander auf die Seite.")
		}
		if f.H > contentH+0.01 {
			add(p, "Der Wiederholbereich ist höher als eine Seite.")
		}
		for j, e := range pg.Body {
			if i == j || owner[j] == i || e.X >= f.X+f.W-0.01 || e.X+e.W <= f.X+0.01 || e.Y >= f.Y+f.H-0.01 || e.Y+e.H <= f.Y+0.01 {
				continue
			}
			ep := fmt.Sprintf("%s[%d]", path, j)
			switch {
			case e.Type == protocol.ElRepeat || owner[j] >= 0: // ein zweiter Rahmen oder ein Objekt eines anderen Rahmens, der sich mit diesem überschneidet
				add(ep, "Zwei Wiederholbereiche überschneiden sich.")
			case f.Contains(e):
				add(ep+".type", "Dieses Objekt kann nicht in einem Wiederholbereich stehen.")
			default:
				add(ep, "Das Objekt ragt nur teilweise in den Wiederholbereich. Lege es ganz hinein oder daneben.")
			}
		}
	}
	for _, j := range owner {
		if j >= 0 {
			kids[j]++
		}
	}
	for j, n := range kids {
		if n > maxRepeatKids {
			add(fmt.Sprintf("%s[%d]", path, j), "Zu viele Objekte im Wiederholbereich (höchstens %d).", maxRepeatKids)
		}
	}
}
