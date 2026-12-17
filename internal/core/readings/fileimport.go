package readings

// Messwerte aus einer Datei (CSV oder Excel): Spalten erkennen, Zeitpunkt lesen, Werte prüfen.
// Die Zuordnung zu Anlagen, die Rechte und das Speichern liegen in internal/web/readings_file.go.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// FileCols: Spalten der Importdatei (-1 = fehlt).
type FileCols struct {
	Anlage, Field, When, Value, Note int
}

var fileAliases = map[string]string{
	"anlage": "anlage", "infrastruktur": "anlage", "asset": "anlage",
	"messgröße": "field", "messgroesse": "field", "messgrösse": "field", "messgroße": "field", "messwert": "field", "messart": "field",
	"datum/zeit": "when", "datum": "when", "zeit": "when", "zeitpunkt": "when", "datum zeit": "when", "datum / zeit": "when", "gemessen am": "when",
	"wert": "value", "stand": "value",
	"vermerk": "note", "bemerkung": "note", "notiz": "note", "kommentar": "note",
}

// FileColumns erkennt die Spalten an der Kopfzeile (Groß-/Kleinschreibung egal). Messgröße, Datum/Zeit
// und Wert sind Pflicht; die Anlage nur, wenn needAnlage gesetzt ist (Seite „für viele Anlagen“).
func FileColumns(header []string, needAnlage bool) (FileCols, error) {
	c := FileCols{-1, -1, -1, -1, -1}
	for i, h := range header {
		key := fileAliases[strings.ToLower(strings.TrimSpace(h))]
		dst := map[string]*int{"anlage": &c.Anlage, "field": &c.Field, "when": &c.When, "value": &c.Value, "note": &c.Note}[key]
		if dst != nil && *dst < 0 {
			*dst = i
		}
	}
	var missing []string
	if c.Field < 0 {
		missing = append(missing, "Messgröße")
	}
	if c.When < 0 {
		missing = append(missing, "Datum/Zeit")
	}
	if c.Value < 0 {
		missing = append(missing, "Wert")
	}
	if needAnlage && c.Anlage < 0 {
		missing = append(missing, "Anlage")
	}
	if len(missing) > 0 {
		return c, fmt.Errorf("In der Kopfzeile fehlt die Spalte: %s. Erwartet: Anlage; Messgröße; Datum/Zeit; Wert; Vermerk", strings.Join(missing, ", "))
	}
	return c, nil
}

var whenLayouts = []string{
	"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02",
	"2.1.2006 15:04:05", "2.1.2006 15:04", "2.1.2006",
}

// ParseWhen liest einen Zeitpunkt: ISO (JJJJ-MM-TT [HH:MM[:SS]]), TT.MM.JJJJ [HH:MM[:SS]], RFC 3339 mit
// Zone oder die Zahl, die Excel für ein Datum speichert. Ein Datum ohne Uhrzeit gilt als 00:00 Uhr.
func ParseWhen(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, errors.New("Datum/Zeit fehlt")
	}
	if loc == nil {
		loc = time.Local
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, l := range whenLayouts {
		if t, err := time.ParseInLocation(l, s, loc); err == nil {
			return t, nil
		}
	}
	if f, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64); err == nil && f >= 20000 && f < 80000 {
		days := int(f)
		secs := int(((f-float64(days))*86400 + 0.5)) // auf die Sekunde gerundet
		// Kalendertag plus Uhrzeit als Wanduhr der Ortszeit (nicht ab Mitternacht gezählte Stunden): an Tagen der
		// Zeitumstellung stimmt so die Uhrzeit, die in Excel steht.
		return time.Date(1899, 12, 30+days, 0, 0, secs, 0, loc), nil
	}
	return time.Time{}, fmt.Errorf("„%s“ ist kein Datum (erlaubt: TT.MM.JJJJ HH:MM oder JJJJ-MM-TT HH:MM)", s)
}

// CheckValue prüft einen Wert wie die Handeingabe (Zahl, Auswahl, Datum) – ohne etwas zu speichern.
func CheckValue(c Config, raw string) error {
	v, _, err := normalize(c, raw)
	if err != nil {
		return err
	}
	if v == "" {
		return errors.New("Wert fehlt")
	}
	return nil
}

// SameValue: Gleicht der Wert aus der Datei einem gespeicherten (Zahl: gleiche Zahl, sonst gleicher Text)?
func SameValue(c Config, raw string, storedNum *float64, storedText string) bool {
	raw = strings.TrimSpace(raw)
	if c.Numeric() {
		n, ok := ParseNumber(raw)
		return ok && storedNum != nil && n == *storedNum
	}
	return strings.EqualFold(raw, strings.TrimSpace(storedText))
}

// MatchField sucht die Messgröße nach Namen (Groß-/Kleinschreibung egal). n = Zahl der Treffer.
func MatchField(cs []Config, name string) (Config, int) {
	var found Config
	n := 0
	name = strings.TrimSpace(name)
	for _, c := range cs {
		if strings.EqualFold(strings.TrimSpace(c.Name), name) {
			found = c
			n++
		}
	}
	return found, n
}
