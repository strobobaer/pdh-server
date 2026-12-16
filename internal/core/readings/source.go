package readings

// Quelle an der Messgröße: eine Import-Zuordnung liefert die Werte. Hier stehen die Regeln ohne
// Oberfläche – Umrechnung, Abstände, „liefert die Quelle noch?“. Übernahme und Prüffälle:
// internal/web/measure_sources.go. Entwurf docs/superpowers/specs/2026-12-16-messwert-import-design.md.

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"
)

// Abstände der Übernahme.
const (
	EveryHour  = "hour"
	EveryDay   = "day"
	EveryWeek  = "week"
	EveryMonth = "month"
)

// Arten eines Prüffalls.
const (
	HoldLower   = "lower"
	HoldRise    = "rise"
	HoldInvalid = "invalid"
)

// ValidEvery: bekannter Abstand.
func ValidEvery(s string) bool {
	return s == EveryHour || s == EveryDay || s == EveryWeek || s == EveryMonth
}

// PeriodStart: Beginn der laufenden Stunde, des Tages, der Woche (Montag) bzw. des Monats in Ortszeit.
// Ein Wert je Abschnitt – so wandert die Uhrzeit der Übernahme nicht von Mal zu Mal nach hinten.
func PeriodStart(now time.Time, every string) time.Time {
	now = now.In(time.Local)
	day := dayOf(now)
	switch every {
	case EveryHour:
		return now.Add(-time.Duration(now.Minute())*time.Minute - time.Duration(now.Second())*time.Second - time.Duration(now.Nanosecond()))
	case EveryWeek:
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	case EveryMonth:
		return day.AddDate(0, 0, 1-day.Day())
	}
	return day
}

// SilentAfter: ab so langem Schweigen der Zuordnung gilt die Quelle als still.
func SilentAfter(every string) time.Duration {
	const day = 24 * time.Hour
	switch every {
	case EveryHour:
		return day
	case EveryWeek:
		return 14 * day
	case EveryMonth:
		return 62 * day
	}
	return 3 * day
}

// SourceValue rechnet den Rohwert einer Zuordnung um. german = Datei-Quelle (Excel, CSV): deutsche
// Schreibweise, mehrdeutige Zahlen werden abgelehnt; sonst Dezimalpunkt. value ist so geschrieben,
// dass Write ihn eindeutig liest; num nur bei Zahlenfeldern (auf drei Nachkommastellen).
func SourceValue(c Config, german bool, raw string, factor, offset float64) (value string, num *float64, err error) {
	raw = strings.TrimSpace(raw)
	if !c.Numeric() {
		if c.FieldType == "checkbox" {
			switch strings.ToLower(raw) {
			case "true", "1", "on", "ja", "yes":
				return "Ja", nil, nil
			case "false", "0", "off", "nein", "no":
				return "Nein", nil, nil
			}
		}
		v, _, err := normalize(c, raw)
		return v, nil, err
	}
	var n float64
	var ok bool
	if german || strings.Contains(raw, ",") {
		n, ok = ParseNumber(raw)
	} else {
		var e error
		n, e = strconv.ParseFloat(raw, 64)
		ok = e == nil
	}
	if !ok {
		if german || strings.Contains(raw, ",") {
			return "", nil, inputf("%s: %s", c.Name, NumberError(raw))
		}
		return "", nil, inputf("%s: %q ist keine Zahl", c.Name, raw)
	}
	n = math.Round((n*factor+offset)*1000) / 1000
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return "", nil, inputf("%s: %q ist keine Zahl", c.Name, raw)
	}
	if (c.Kind == KindCounter || c.Kind == KindConsumption) && n < 0 {
		return "", nil, inputf("%s: darf nicht negativ sein", c.Name)
	}
	return Format(n), &n, nil
}

// SourceRestingSQL: die Anlage (Ausdruck) ruht – inaktiv oder im Bau, auch über eine übergeordnete.
func SourceRestingSQL(expr string) string {
	return `EXISTS (WITH RECURSIVE up AS (
		SELECT id, parent_id, construction_project_id, active, 0 AS depth FROM infrastructure WHERE id = ` + expr + `
		UNION ALL SELECT p.id, p.parent_id, p.construction_project_id, p.active, u.depth + 1
		  FROM up u JOIN infrastructure p ON p.id = u.parent_id WHERE u.depth < 50)
		SELECT 1 FROM up WHERE construction_project_id IS NOT NULL OR NOT active)`
}

// SourceWithinSQL: die Anlage child gehört zur Anlage root (sie selbst oder eine Unteranlage).
func SourceWithinSQL(child, root string) string {
	return `EXISTS (WITH RECURSIVE up AS (
		SELECT id, parent_id, 0 AS depth FROM infrastructure WHERE id = ` + child + `
		UNION ALL SELECT p.id, p.parent_id, u.depth + 1 FROM up u JOIN infrastructure p ON p.id = u.parent_id WHERE u.depth < 50)
		SELECT 1 FROM up WHERE id = ` + root + `)`
}

// Supplied: Messgrößen der Anlage, die ihre Quelle gerade versorgt (kein Prüffall, Zuordnung gehört
// noch zur Anlage und hat vor Kurzem geliefert, Anlage ruht nicht). Der Wartungsauftrag fragt sie nicht ab.
func Supplied(ctx context.Context, q Querier, infraID string, now time.Time) (map[string]bool, error) {
	rows, err := q.Query(ctx, `SELECT s.field_id::text, s.every, m.last_received_at
		FROM measure_sources s JOIN import_mappings m ON m.id = s.mapping_id
		WHERE s.infrastructure_id = $1::uuid AND s.hold_kind IS NULL AND m.last_received_at IS NOT NULL
		  AND COALESCE(m.last_value, '') <> ''
		  AND `+SourceWithinSQL("m.infrastructure_id", "s.infrastructure_id")+`
		  AND NOT `+SourceRestingSQL("s.infrastructure_id")+`
		  AND NOT `+SourceRestingSQL("m.infrastructure_id"), infraID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var field, every string
		var at time.Time
		if err := rows.Scan(&field, &every, &at); err != nil {
			return nil, err
		}
		if now.Sub(at) <= SilentAfter(every) {
			out[field] = true
		}
	}
	return out, rows.Err()
}
