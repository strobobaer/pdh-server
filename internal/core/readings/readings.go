// Package readings: Anlagenwerte – Messgrößen der Anlage (Felder eines Feldsatzes mit
// Messangaben), ihr Verlauf, Plausibilität und Fälligkeit. Gemeinsam für Wartungsauftrag,
// Anlagenstamm und automatische Tickets. Entwurf
// docs/superpowers/specs/2026-12-16-anlagenwerte-wartung-design.md.
package readings

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Arten einer Messgröße.
const (
	KindCounter     = "counter"
	KindMeasure     = "measure"
	KindState       = "state"
	KindConsumption = "consumption"
	KindText        = "text"
)

// Zyklusarten.
const (
	CycleEach    = "each"
	CycleTime    = "time"
	CycleCounter = "counter"
)

// sameVisit: Zählerstände, die so kurz nach einem Wert erfasst wurden, gehören zum selben Besuch.
const sameVisit = 4 * time.Hour

// Querier: Pool oder Transaktion.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// InputError: Fehler zum Anzeigen (Eingabe).
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

func inputf(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// LowerError: Zählerstand kleiner als der Vorwert – nur als Zählertausch/Rücksetzen speichern.
type LowerError struct{ Msg string }

func (e *LowerError) Error() string { return e.Msg }

// RiseError: Anstieg über dem Höchstwert – nach Rückfrage speichern.
type RiseError struct{ Msg string }

func (e *RiseError) Error() string { return e.Msg }

// Config: wirksame Angaben einer Messgröße an einer Anlage.
type Config struct {
	InfraID, InfraName       string
	FieldID, Name, SetName   string
	FieldType, Unit          string
	Options                  []string
	Kind                     string
	Min, Max, MaxRise        *float64
	Bad                      []string
	CycleType, CycleUnit     string
	CycleCount               float64
	CycleFieldID, CycleName  string
	CycleFieldUnit           string
	Required, Ticket, Active bool
	TicketGroupID            string
}

// Numeric: Wert ist eine Zahl.
func (c Config) Numeric() bool {
	return c.FieldType == "number"
}

// StepType: Art des Prüfpunkts am Wartungsauftrag.
func (c Config) StepType() string {
	if c.Numeric() {
		return "number"
	}
	return "text"
}

// Choices: zulässige Werte eines Zustands (leer = freie Eingabe).
func (c Config) Choices() []string {
	switch c.FieldType {
	case "checkbox":
		return []string{"Ja", "Nein"}
	case "select":
		return c.Options
	}
	return nil
}

// CycleLabel: Zyklus in Worten.
func (c Config) CycleLabel() string {
	switch c.CycleType {
	case CycleTime:
		one := map[string]string{"day": "Täglich", "week": "Wöchentlich", "month": "Monatlich", "year": "Jährlich"}[c.CycleUnit]
		if c.CycleCount == 1 {
			return one
		}
		many := map[string]string{"day": "Tage", "week": "Wochen", "month": "Monate", "year": "Jahre"}[c.CycleUnit]
		return "Alle " + Format(c.CycleCount) + " " + many
	case CycleCounter:
		if c.CycleName == "" {
			return "Nach Zähler"
		}
		return strings.TrimSpace("Alle "+Format(c.CycleCount)+" "+c.CycleFieldUnit) + " " + c.CycleName
	}
	return "Bei jeder Wartung"
}

// Rank: Sortierung der Punkte – Zähler zuerst, dann von kurzem zu langem Zyklus.
func (c Config) Rank() float64 {
	if c.Kind == KindCounter {
		return 0
	}
	switch c.CycleType {
	case CycleTime:
		days := map[string]float64{"day": 1, "week": 7, "month": 30, "year": 365}[c.CycleUnit]
		return 2 + days*c.CycleCount
	case CycleCounter:
		return 1e6 + c.CycleCount
	}
	return 1
}

// Format: Zahl in deutscher Schreibweise ohne unnötige Nachkommastellen.
func Format(v float64) string {
	return strings.Replace(strconv.FormatFloat(math.Round(v*1000)/1000, 'f', -1, 64), ".", ",", 1)
}

// ParseNumber: „1.234,5“, „1234.5“.
func ParseNumber(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if strings.Contains(s, ",") {
		s = strings.ReplaceAll(strings.ReplaceAll(s, ".", ""), ",", ".")
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

// configSQL: alle Messgrößen, deren Feldsatz an der Anlage $1 gilt (zugewiesen oder automatisch).
const configSQL = `SELECT i.id::text, i.name, f.id::text, f.name, fs.name, f.field_type, f.unit,
		COALESCE((SELECT string_agg(o.value, E'\n' ORDER BY o.sort_order, lower(o.value)) FROM field_options o WHERE o.field_id = f.id AND o.active), ''),
		m.kind, COALESCE(o.min_value, m.min_value), COALESCE(o.max_value, m.max_value), m.max_rise_per_day, m.bad_values,
		COALESCE(o.cycle_type, m.cycle_type),
		CASE WHEN o.cycle_type IS NULL THEN m.cycle_unit ELSE COALESCE(o.cycle_unit, m.cycle_unit) END,
		CASE WHEN o.cycle_type IS NULL THEN m.cycle_count ELSE COALESCE(o.cycle_count, 1) END,
		COALESCE(cf.id::text, ''), COALESCE(cf.name, ''), COALESCE(cf.unit, ''),
		COALESCE(o.required, m.required), COALESCE(o.ticket, m.ticket), COALESCE(o.active, true),
		COALESCE(o.ticket_group_id::text, m.ticket_group_id::text, '')
	FROM infrastructure i
	JOIN field_sets fs ON fs.module = 'infrastructure' AND fs.active
		AND (fs.auto_match = '*' OR (fs.auto_match <> '' AND lower(fs.auto_match) = lower(i.type::text))
			OR EXISTS (SELECT 1 FROM record_field_sets r WHERE r.field_set_id = fs.id AND r.module = 'infrastructure' AND r.record_id = i.id))
	JOIN field_defs f ON f.field_set_id = fs.id AND f.active
	JOIN field_measures m ON m.field_id = f.id AND m.active
	LEFT JOIN infra_measures o ON o.infrastructure_id = i.id AND o.field_id = f.id
	LEFT JOIN field_defs cf ON cf.id = CASE WHEN o.cycle_type IS NULL THEN m.cycle_field_id ELSE o.cycle_field_id END
	WHERE i.id = $1::uuid AND ($2 = '' OR f.id::text = $2)`

// Configs: Messgrößen der Anlage; all = auch an der Anlage abgeschaltete.
func Configs(ctx context.Context, q Querier, infraID string, all bool) ([]Config, error) {
	return configs(ctx, q, infraID, "", all)
}

func configs(ctx context.Context, q Querier, infraID, fieldID string, all bool) ([]Config, error) {
	rows, err := q.Query(ctx, configSQL, infraID, strings.ToLower(fieldID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Config{}
	for rows.Next() {
		var c Config
		var opts, bad string
		if err := rows.Scan(&c.InfraID, &c.InfraName, &c.FieldID, &c.Name, &c.SetName, &c.FieldType, &c.Unit, &opts,
			&c.Kind, &c.Min, &c.Max, &c.MaxRise, &bad, &c.CycleType, &c.CycleUnit, &c.CycleCount,
			&c.CycleFieldID, &c.CycleName, &c.CycleFieldUnit, &c.Required, &c.Ticket, &c.Active, &c.TicketGroupID); err != nil {
			return nil, err
		}
		c.Options, c.Bad = lines(opts), lines(bad)
		if c.Active || all {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i].Rank(), out[j].Rank(); a != b {
			return a < b
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, rows.Err()
}

// ErrNoMeasure: Das Feld ist an dieser Anlage keine (aktive) Messgröße.
var ErrNoMeasure = &InputError{Msg: "Diese Messgröße gibt es an der Anlage nicht."}

// Get: eine Messgröße der Anlage (auch abgeschaltet).
func Get(ctx context.Context, q Querier, infraID, fieldID string) (Config, error) {
	cs, err := configs(ctx, q, infraID, fieldID, true)
	if err != nil {
		return Config{}, err
	}
	if len(cs) == 0 || fieldID == "" {
		return Config{}, ErrNoMeasure
	}
	return cs[0], nil
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Reading: ein Eintrag im Verlauf.
type Reading struct {
	ID, InfraID, FieldID string
	Value                string
	Num                  *float64
	Unit                 string
	MeasuredAt           time.Time
	By, ByName           string
	Source               string
	TaskID, TaskTitle    string
	StepID               string
	InRange              *bool
	Reset, Voided        bool
	Note, VoidReason     string
	Diff                 *float64 // zum vorherigen gültigen Wert (Zähler, Messwert)
}

// Out: außerhalb der Grenzen.
func (r Reading) Out() bool { return r.InRange != nil && !*r.InRange }

const readingSQL = `SELECT r.id::text, r.infrastructure_id::text, r.field_id::text, r.value, r.value_num, r.unit, r.measured_at,
		COALESCE(r.entered_by::text, ''), COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username, ''),
		r.source, COALESCE(r.task_id::text, ''), COALESCE(t.title, ''), COALESCE(r.step_id::text, ''), r.in_range, r.meter_reset,
		r.voided_at IS NOT NULL, r.note, r.void_reason
	FROM asset_readings r LEFT JOIN users u ON u.id = r.entered_by LEFT JOIN maintenance_tasks t ON t.id = r.task_id `

func query(ctx context.Context, q Querier, where string, args ...any) ([]Reading, error) {
	rows, err := q.Query(ctx, readingSQL+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Reading{}
	for rows.Next() {
		var r Reading
		if err := rows.Scan(&r.ID, &r.InfraID, &r.FieldID, &r.Value, &r.Num, &r.Unit, &r.MeasuredAt, &r.By, &r.ByName,
			&r.Source, &r.TaskID, &r.TaskTitle, &r.StepID, &r.InRange, &r.Reset, &r.Voided, &r.Note, &r.VoidReason); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ByID: ein Eintrag (nil = unbekannt).
func ByID(ctx context.Context, q Querier, id string) (*Reading, error) {
	rs, err := query(ctx, q, `WHERE r.id = $1::uuid`, id)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return &rs[0], nil
}

// Last: jüngster gültiger Wert (nil = noch keiner). exceptStep: den Eintrag dieses Punkts auslassen.
func Last(ctx context.Context, q Querier, infraID, fieldID, exceptStep string) (*Reading, error) {
	rs, err := query(ctx, q, `WHERE r.infrastructure_id = $1::uuid AND r.field_id = $2::uuid AND r.voided_at IS NULL
		AND ($3 = '' OR r.step_id IS DISTINCT FROM NULLIF($3, '')::uuid)
		ORDER BY r.measured_at DESC, r.entered_at DESC LIMIT 1`, infraID, fieldID, exceptStep)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return &rs[0], nil
}

// History: Verlauf, neueste zuerst, mit Differenz zum vorherigen gültigen Wert.
func History(ctx context.Context, q Querier, infraID, fieldID string, limit int) ([]Reading, error) {
	rs, err := query(ctx, q, `WHERE r.infrastructure_id = $1::uuid AND r.field_id = $2::uuid
		ORDER BY r.measured_at DESC, r.entered_at DESC LIMIT $3`, infraID, fieldID, limit)
	if err != nil {
		return nil, err
	}
	var newer *Reading
	for i := range rs {
		if rs[i].Voided {
			continue
		}
		if newer != nil && !newer.Reset && newer.Num != nil && rs[i].Num != nil {
			d := *newer.Num - *rs[i].Num
			newer.Diff = &d
		}
		newer = &rs[i]
	}
	return rs, nil
}

// CounterUsage: Zuwachs eines Zählers seit einem Zeitpunkt; Rücksetzungen zählen nicht.
// ok = false, wenn es zu diesem Zähler keinen Wert gibt.
func CounterUsage(ctx context.Context, q Querier, infraID, fieldID string, since time.Time) (float64, bool, error) {
	var usage float64
	var n int
	err := q.QueryRow(ctx, `WITH s AS (
			SELECT value_num, meter_reset, measured_at,
				LAG(value_num) OVER (ORDER BY measured_at, entered_at) AS prev
			FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL AND value_num IS NOT NULL)
		SELECT COALESCE(SUM(value_num - prev) FILTER (WHERE measured_at > $3 AND NOT meter_reset AND prev IS NOT NULL), 0), COUNT(*) FROM s`,
		infraID, fieldID, since.Add(sameVisit)).Scan(&usage, &n)
	return usage, n > 0, err
}

func dayOf(t time.Time) time.Time {
	t = t.In(time.Local)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// NextDay: nächster Abfragetag beim Zeitintervall.
func NextDay(c Config, last time.Time) time.Time {
	n := int(c.CycleCount)
	if n < 1 {
		n = 1
	}
	d := dayOf(last)
	switch c.CycleUnit {
	case "day":
		return d.AddDate(0, 0, n)
	case "week":
		return d.AddDate(0, 0, 7*n)
	case "year":
		return d.AddDate(n, 0, 0)
	}
	return d.AddDate(0, n, 0)
}

// Due: Ist die Messgröße zum Tag at fällig? last ist der jüngste Wert (nil = noch keiner).
func Due(ctx context.Context, q Querier, c Config, last *Reading, at time.Time) (bool, error) {
	if last == nil {
		return true, nil
	}
	switch c.CycleType {
	case CycleTime:
		return !NextDay(c, last.MeasuredAt).After(dayOf(at)), nil
	case CycleCounter:
		if c.CycleFieldID == "" {
			return true, nil
		}
		usage, ok, err := CounterUsage(ctx, q, c.InfraID, c.CycleFieldID, last.MeasuredAt)
		return ok && usage >= c.CycleCount, err
	}
	return true, nil
}

// Entry: ein neuer oder geänderter Wert.
type Entry struct {
	InfraID, FieldID, Value string
	MeasuredAt              time.Time // leer = jetzt
	By                      string
	Source                  string
	TaskID, StepID          string // StepID: je Punkt genau ein Eintrag
	Note                    string
	Reset                   bool // Zähler getauscht oder zurückgesetzt (Grund in Note)
	ConfirmRise             bool
}

// Lock sperrt eine Messgröße bis zum Ende der Transaktion (auf beiden Servern).
func Lock(ctx context.Context, tx pgx.Tx, infraID, fieldID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('wert:' || $1::uuid::text || $2::uuid::text, 0))`, infraID, fieldID)
	return err
}

// normalize: Wert je Feldart prüfen und vereinheitlichen.
func normalize(c Config, raw string) (value string, num *float64, err error) {
	v := strings.TrimSpace(raw)
	if len([]rune(v)) > 4000 {
		return "", nil, inputf("%s: zu lang", c.Name)
	}
	if v == "" {
		return "", nil, nil
	}
	if c.Numeric() {
		n, ok := ParseNumber(v)
		if !ok {
			return "", nil, inputf("%s: keine gültige Zahl", c.Name)
		}
		if (c.Kind == KindCounter || c.Kind == KindConsumption) && n < 0 {
			return "", nil, inputf("%s: darf nicht negativ sein", c.Name)
		}
		return strconv.FormatFloat(n, 'f', -1, 64), &n, nil
	}
	if ch := c.Choices(); len(ch) > 0 {
		for _, o := range ch {
			if strings.EqualFold(o, v) {
				return o, nil, nil
			}
		}
		return "", nil, inputf("%s: „%s“ ist kein zulässiger Wert", c.Name, v)
	}
	if c.FieldType == "date" {
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "", nil, inputf("%s: ungültiges Datum (JJJJ-MM-TT)", c.Name)
		}
	}
	return v, nil, nil
}

// InRange: Bewertung eines Werts (nil = keine Grenzen).
func InRange(c Config, value string, num *float64) *bool {
	if num != nil {
		if c.Min == nil && c.Max == nil {
			return nil
		}
		ok := (c.Min == nil || *num >= *c.Min) && (c.Max == nil || *num <= *c.Max)
		return &ok
	}
	if len(c.Bad) == 0 {
		return nil
	}
	ok := true
	for _, b := range c.Bad {
		if strings.EqualFold(b, value) {
			ok = false
		}
	}
	return &ok
}

func withUnit(v float64, unit string) string { return strings.TrimSpace(Format(v) + " " + unit) }

// Write speichert einen Wert in der Transaktion des Aufrufers und führt den aktuellen Wert im Feldsatz
// nach. Ein leerer Wert setzt den Eintrag des Punkts (StepID) ungültig. Liefert die Kennung des
// Eintrags, wenn etwas Neues oder Geändertes gespeichert wurde (sonst "").
func Write(ctx context.Context, tx pgx.Tx, e Entry) (string, error) {
	if err := Lock(ctx, tx, e.InfraID, e.FieldID); err != nil {
		return "", err
	}
	var oldID, oldValue string
	var oldNum *float64
	var oldReset bool
	var oldAt time.Time
	if e.StepID != "" {
		err := tx.QueryRow(ctx, `SELECT id::text, value, value_num, meter_reset, measured_at FROM asset_readings
			WHERE step_id = $1::uuid AND voided_at IS NULL`, e.StepID).Scan(&oldID, &oldValue, &oldNum, &oldReset, &oldAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	if strings.TrimSpace(e.Value) == "" {
		if oldID == "" {
			return "", nil
		}
		return "", voidTx(ctx, tx, oldID, e.InfraID, e.FieldID, e.By, "Punkt zurückgesetzt")
	}
	c, err := Get(ctx, tx, e.InfraID, e.FieldID)
	if err != nil {
		return "", err
	}
	value, num, err := normalize(c, e.Value)
	if err != nil {
		return "", err
	}
	if oldID != "" && value == oldValue && e.Reset == oldReset {
		return "", nil
	}
	at := e.MeasuredAt
	if at.IsZero() {
		at = time.Now()
		if oldID != "" {
			at = oldAt // Berichtigung: der Zeitpunkt der Messung bleibt
		}
	}
	reset := e.Reset && c.Kind == KindCounter
	if reset && strings.TrimSpace(e.Note) == "" {
		return "", inputf("Bitte den Grund für den Zählertausch angeben.")
	}
	var prevNum *float64
	if c.Kind == KindCounter && num != nil {
		var pn float64
		var pAt time.Time
		err := tx.QueryRow(ctx, `SELECT value_num, measured_at FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid
			AND voided_at IS NULL AND value_num IS NOT NULL AND measured_at <= $3 AND id IS DISTINCT FROM NULLIF($4, '')::uuid
			ORDER BY measured_at DESC, entered_at DESC LIMIT 1`, e.InfraID, e.FieldID, at, oldID).Scan(&pn, &pAt)
		switch {
		case err == nil:
			prevNum = &pn
			if !reset && *num < pn {
				return "", &LowerError{Msg: fmt.Sprintf("%s: %s ist kleiner als der letzte Stand %s. Zähler getauscht oder zurückgesetzt?",
					c.Name, withUnit(*num, c.Unit), withUnit(pn, c.Unit))}
			}
			if !reset && !e.ConfirmRise && c.MaxRise != nil {
				days := math.Max(1, math.Ceil(at.Sub(pAt).Hours()/24))
				if *num-pn > *c.MaxRise*days {
					return "", &RiseError{Msg: fmt.Sprintf("%s: Anstieg um %s in %s Tagen ist ungewöhnlich hoch. Trotzdem speichern?",
						c.Name, withUnit(*num-pn, c.Unit), Format(days))}
				}
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return "", err
		}
		var nn float64
		var nReset bool
		err = tx.QueryRow(ctx, `SELECT value_num, meter_reset FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid
			AND voided_at IS NULL AND value_num IS NOT NULL AND measured_at > $3 AND id IS DISTINCT FROM NULLIF($4, '')::uuid
			ORDER BY measured_at, entered_at LIMIT 1`, e.InfraID, e.FieldID, at, oldID).Scan(&nn, &nReset)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err == nil && !nReset && *num > nn {
			return "", inputf("%s: %s ist größer als ein später erfasster Stand (%s).", c.Name, withUnit(*num, c.Unit), withUnit(nn, c.Unit))
		}
	}
	inRange := InRange(c, value, num)
	id := oldID
	if oldID != "" {
		if _, err := tx.Exec(ctx, `UPDATE asset_readings SET value = $2, value_num = $3, unit = $4, in_range = $5, meter_reset = $6,
			entered_at = now(), entered_by = NULLIF($7, '')::uuid, note = $8, measured_at = $9 WHERE id = $1::uuid`,
			oldID, value, num, c.Unit, inRange, reset, e.By, e.Note, at); err != nil {
			return "", err
		}
	} else {
		source := e.Source
		if source == "" {
			source = "manual"
		}
		if err := tx.QueryRow(ctx, `INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at,
				entered_by, source, task_id, step_id, in_range, meter_reset, note)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8, NULLIF($9, '')::uuid, NULLIF($10, '')::uuid, $11, $12, $13)
			RETURNING id::text`, e.InfraID, e.FieldID, value, num, c.Unit, at, e.By, source, e.TaskID, e.StepID, inRange, reset, e.Note).Scan(&id); err != nil {
			return "", err
		}
	}
	if c.Kind == KindCounter && num != nil {
		if err := planBaseTx(ctx, tx, e.InfraID, e.FieldID, *num, reset, prevNum, oldNum, oldReset); err != nil {
			return "", err
		}
	}
	return id, syncCurrent(ctx, tx, e.InfraID, e.FieldID, e.By)
}

// planBaseTx führt die Ausgangswerte der Zählerpläne nach: Beim Zählertausch bleibt der schon
// gelaufene Anteil erhalten; „ab Wert“-Pläne werden wieder scharf, sobald der Wert darunter liegt.
func planBaseTx(ctx context.Context, tx pgx.Tx, infraID, fieldID string, num float64, reset bool, prev, oldNum *float64, oldReset bool) error {
	var shift *float64
	switch {
	case reset && oldReset && oldNum != nil:
		d := num - *oldNum
		shift = &d
	case reset && prev != nil:
		d := num - *prev
		shift = &d
	}
	if shift != nil {
		if _, err := tx.Exec(ctx, `UPDATE maintenance_plans SET counter_base = counter_base + $3
			WHERE infrastructure_id = $1::uuid AND counter_field_id = $2::uuid AND counter_mode = 'every' AND counter_base IS NOT NULL`,
			infraID, fieldID, *shift); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE maintenance_plans SET counter_base = $3
		WHERE infrastructure_id = $1::uuid AND counter_field_id = $2::uuid AND counter_mode = 'reach' AND $3 < counter_every`,
		infraID, fieldID, num)
	return err
}

// Void setzt einen Eintrag ungültig (nichts wird gelöscht).
func Void(ctx context.Context, tx pgx.Tx, id, by, reason string) error {
	var infraID, fieldID string
	if err := tx.QueryRow(ctx, `SELECT infrastructure_id::text, field_id::text FROM asset_readings WHERE id = $1::uuid AND voided_at IS NULL`,
		id).Scan(&infraID, &fieldID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return inputf("Der Eintrag ist schon ungültig.")
		}
		return err
	}
	if err := Lock(ctx, tx, infraID, fieldID); err != nil {
		return err
	}
	return voidTx(ctx, tx, id, infraID, fieldID, by, reason)
}

func voidTx(ctx context.Context, tx pgx.Tx, id, infraID, fieldID, by, reason string) error {
	if _, err := tx.Exec(ctx, `UPDATE asset_readings SET voided_at = now(), voided_by = NULLIF($2, '')::uuid, void_reason = $3
		WHERE id = $1::uuid AND voided_at IS NULL`, id, by, reason); err != nil {
		return err
	}
	return syncCurrent(ctx, tx, infraID, fieldID, by)
}

// syncCurrent: der aktuelle Wert im Feldsatz ist der jüngste gültige Eintrag.
func syncCurrent(ctx context.Context, tx pgx.Tx, infraID, fieldID, by string) error {
	var ftype string
	if err := tx.QueryRow(ctx, `SELECT field_type FROM field_defs WHERE id = $1::uuid`, fieldID).Scan(&ftype); err != nil {
		return err
	}
	last, err := Last(ctx, tx, infraID, fieldID, "")
	if err != nil {
		return err
	}
	value := ""
	if last != nil {
		value = last.Value
		if ftype == "checkbox" {
			value = ""
			if strings.EqualFold(last.Value, "Ja") {
				value = "1"
			}
		}
	}
	if value == "" {
		_, err = tx.Exec(ctx, `DELETE FROM record_field_values WHERE module = 'infrastructure' AND record_id = $1::uuid AND field_id = $2::uuid`,
			infraID, fieldID)
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO record_field_values (module, record_id, field_id, value, updated_by, updated_at)
		VALUES ('infrastructure', $1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, now())
		ON CONFLICT (module, record_id, field_id) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		infraID, fieldID, value, by)
	return err
}

// Adopt: vorhandene Werte im Feldsatz werden beim Einschalten der Abfrage der erste Eintrag.
func Adopt(ctx context.Context, q Querier, fieldID string) error {
	_, err := q.Exec(ctx, `INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at, entered_by, source)
		SELECT v.record_id, f.id,
			CASE WHEN f.field_type = 'checkbox' THEN 'Ja' ELSE v.value END,
			CASE WHEN f.field_type = 'number' AND v.value ~ '^-?[0-9]+(\.[0-9]+)?$' THEN v.value::double precision END,
			f.unit, v.updated_at, v.updated_by, 'initial'
		FROM record_field_values v
		JOIN field_defs f ON f.id = v.field_id
		JOIN infrastructure i ON i.id = v.record_id
		WHERE v.module = 'infrastructure' AND f.id = $1::uuid AND v.value <> ''
		  AND NOT EXISTS (SELECT 1 FROM asset_readings r WHERE r.infrastructure_id = v.record_id AND r.field_id = f.id)`, fieldID)
	return err
}
