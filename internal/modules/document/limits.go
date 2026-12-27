package document

import (
	"fmt"
	"math"

	"pdh/internal/modules/protocol"
)

// LimitError: die Definition überschreitet eine Größen- oder Wertegrenze (wird dem Anwender im Klartext gezeigt).
type LimitError struct{ Text string }

func (e LimitError) Error() string { return e.Text }

const (
	maxPages    = 20
	maxMasters  = 20
	maxCoord    = 1000.0 // Millimeter
	maxDefBytes = 1 << 20
)

// CheckLimits prüft Größenregeln, die jede Speicherung einhalten muss (auch Entwürfe mit offenen Punkten):
// Anzahl von Seiten, Mastern und Objekten, Textlänge, endliche Zahlen von 0 bis 1000 mm, Schriftgröße 4 bis 72
// (0 = Standard), Gesamtgröße höchstens 1 MB.
func CheckLimits(d Definition) error {
	if len(d.Pages) > maxPages || len(d.Masters) > maxMasters {
		return LimitError{fmt.Sprintf("Höchstens %d Seitenarten und %d Master je Dokument.", maxPages, maxMasters)}
	}
	n, repeats := 0, 0
	var bad error
	check := func(els []protocol.Element) {
		for _, e := range els {
			n++
			if len(e.Text) > maxTextLen {
				bad = LimitError{fmt.Sprintf("Ein Text ist zu lang (höchstens %d Zeichen).", maxTextLen)}
			}
			if e.Cols < 0 || e.Cols > maxRepeatCols || !(e.Gap >= 0 && e.Gap <= maxRepeatGap) {
				bad = LimitError{fmt.Sprintf("Ein Wiederholbereich hat höchstens %d Spalten und %d mm Abstand.", maxRepeatCols, maxRepeatGap)}
			}
			if e.Type == protocol.ElRepeat {
				repeats++
			}
			for _, v := range []float64{e.X, e.Y, e.W, e.H} {
				if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > maxCoord {
					bad = LimitError{"Lage und Größe müssen zwischen 0 und 1000 mm liegen."}
				}
			}
			if s := e.Style.Size; math.IsNaN(s) || s < 0 || s > 72 || (s > 0 && s < 4) {
				bad = LimitError{"Die Schriftgröße muss zwischen 4 und 72 liegen."}
			}
			for _, c := range e.Columns {
				if math.IsNaN(c.W) || math.IsInf(c.W, 0) || c.W < 0 || c.W > maxCoord {
					bad = LimitError{"Spaltenbreiten müssen zwischen 0 und 1000 mm liegen."}
				}
			}
		}
	}
	for _, m := range d.Masters {
		check(m.Header)
		check(m.Footer)
		if math.IsNaN(m.Margin) || m.Margin < 0 || m.Margin > maxCoord || m.HeaderH < 0 || m.HeaderH > maxCoord || m.FooterH < 0 || m.FooterH > maxCoord {
			bad = LimitError{"Rand und Höhen müssen zwischen 0 und 1000 mm liegen."}
		}
	}
	for _, p := range d.Pages {
		check(p.Body)
	}
	if bad != nil {
		return bad
	}
	if repeats > maxRepeats {
		return LimitError{fmt.Sprintf("Höchstens %d Wiederholbereiche je Dokument.", maxRepeats)}
	}
	if n > maxObjects {
		return LimitError{fmt.Sprintf("Zu viele Objekte (höchstens %d).", maxObjects)}
	}
	if b, err := Canonical(d); err != nil {
		return err
	} else if len(b) > maxDefBytes {
		return LimitError{"Das Dokument ist zu groß (höchstens 1 MB)."}
	}
	return nil
}
