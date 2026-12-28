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
	"regexp"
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
	CycleEvent   = "event" // nur bei einem Ereignis (Tankung, Handeintrag, Datei): wird in der Wartung nicht abgefragt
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
type InputError struct {
	Msg string
	// InfraID/Hidden: Msg nennt einen Stand dieser Anlage; wer ihn nicht sehen darf, bekommt Hidden.
	InfraID, Hidden string
}

func (e *InputError) Error() string { return e.Msg }

func inputf(format string, args ...any) error { return &InputError{Msg: fmt.Sprintf(format, args...)} }

// LowerError: Zählerstand kleiner als der Vorwert – nur als Zählertausch/Rücksetzen speichern.
type LowerError struct{ Msg, InfraID string }

func (e *LowerError) Error() string { return e.Msg }

// RiseError: Anstieg über dem Höchstwert – nach Rückfrage speichern.
// Implausible: Der Wert ist unplausibel (Plausibilitätsprüfung) – nach Bestätigung „Wert stimmt“ mit Grund speichern.
type RiseError struct {
	Msg, InfraID string
	Implausible  bool
}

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
	Auto                     bool // fällige Messung löst allein einen Auftrag aus
	Backward                 bool // Zähler darf rückwärts laufen: kleinere Stände ohne Tausch und Rückfrage
	TicketGroupID            string
	// Plausibilität: ab dem zweiten Wert Abweichung zum Vorwert (Prozent, absolut) und Min/Max prüfen.
	Plausible          bool
	PlausPct, PlausAbs *float64
	// Beschreibung/Info zum Messwert an dieser Anlage (was, wo, Hinweise zur Messung); leer = keine.
	Description string
}

// MaxDescription: längste Beschreibung eines Messwerts (Zeichen).
const MaxDescription = 2000

// CleanDescription: Beschreibung vereinheitlichen (Zeilenenden, Ränder) und auf die Grenze prüfen.
func CleanDescription(s string) (string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	return s, len([]rune(s)) <= MaxDescription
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
	case CycleEvent:
		return "Nur bei Ereignis"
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

var (
	germanRe    = regexp.MustCompile(`^-?\d{1,3}(\.\d{3})+,\d*$`)
	groupedRe   = regexp.MustCompile(`^-?[1-9]\d{0,2}(\.\d{3}){2,}$`)
	ambiguousRe = regexp.MustCompile(`^-?[1-9]\d{0,2}\.\d{3}$`)
)

func compact(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), " ", "") }

// Ambiguous: „1.234“ kann 1234 oder 1,234 heißen und wird deshalb nicht angenommen.
func Ambiguous(s string) bool { return ambiguousRe.MatchString(compact(s)) }

// NumberError: Meldung zu einer Eingabe, die ParseNumber ablehnt.
func NumberError(s string) string {
	s = compact(s)
	if Ambiguous(s) {
		return fmt.Sprintf("„%s“ ist mehrdeutig – bitte %s oder %s schreiben", s,
			strings.Replace(s, ".", "", 1), strings.Replace(s, ".", ",", 1))
	}
	return fmt.Sprintf("%q ist keine Zahl", s)
}

// ParseNumber liest eine eingetippte Zahl: „1.234,5“, „1234,5“, „1234.5“, „1.234.567“; „1.234“ nicht.
func ParseNumber(s string) (float64, bool) {
	s = compact(s)
	switch {
	case strings.Contains(s, ",") && strings.Contains(s, "."):
		if !germanRe.MatchString(s) {
			return 0, false
		}
		s = strings.ReplaceAll(strings.ReplaceAll(s, ".", ""), ",", ".")
	case strings.Contains(s, ","):
		s = strings.Replace(s, ",", ".", 1)
	case groupedRe.MatchString(s):
		s = strings.ReplaceAll(s, ".", "")
	case ambiguousRe.MatchString(s):
		return 0, false
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

// typedMax: größter Betrag einer von Hand eingetippten Zahl.
const typedMax = 1e12

var typedRe = regexp.MustCompile(`^[+-]?[\d.,]*\d[\d.,]*$`)

// typedNumber: Handeingaben sind Ziffern mit Komma oder Punkt – kein „1e300“, „0x10“ oder „1_000“, das
// ParseNumber aus Quellen und Dateien annimmt.
func typedNumber(c Config, raw string) error {
	s := compact(raw)
	if !c.Numeric() || s == "" {
		return nil
	}
	n, ok := ParseNumber(s)
	if !ok || !typedRe.MatchString(s) {
		return inputf("%s: %s", c.Name, NumberError(s))
	}
	if math.Abs(n) > typedMax {
		return inputf("%s: Die Zahl ist zu groß.", c.Name)
	}
	return nil
}

// configSQL: alle Messgrößen, deren Feldsatz an den Anlagen $1 gilt (zugewiesen oder automatisch).
const configSQL = `SELECT i.id::text, i.name, f.id::text, f.name, fs.name, f.field_type, f.unit,
		COALESCE((SELECT string_agg(o.value, E'\n' ORDER BY o.sort_order, lower(o.value)) FROM field_options o WHERE o.field_id = f.id AND o.active), ''),
		m.kind, COALESCE(o.min_value, m.min_value), COALESCE(o.max_value, m.max_value), m.max_rise_per_day, m.bad_values,
		COALESCE(o.cycle_type, m.cycle_type),
		CASE WHEN o.cycle_type IS NULL THEN m.cycle_unit ELSE COALESCE(o.cycle_unit, m.cycle_unit) END,
		CASE WHEN o.cycle_type IS NULL THEN m.cycle_count ELSE COALESCE(o.cycle_count, 1) END,
		COALESCE(cf.id::text, ''), COALESCE(cf.name, ''), COALESCE(cf.unit, ''),
		COALESCE(o.required, m.required), COALESCE(o.ticket, m.ticket), COALESCE(o.active, true),
		COALESCE(m.ticket_group_id::text, o.ticket_group_id::text, ''), COALESCE(o.auto_task, m.auto_task),
		COALESCE(o.allow_backward, m.allow_backward),
		COALESCE(o.plausible, m.plausible), COALESCE(o.plausible_pct, m.plausible_pct), COALESCE(o.plausible_abs, m.plausible_abs),
		COALESCE(o.description, '')` + configFrom + `
	WHERE i.id = ANY($1::uuid[]) AND ($2 = '' OR f.id::text = $2)`

// configFrom: Anlagen und ihre aktiven Messgrößen (i, f, m, Abweichung o).
const configFrom = `
	FROM infrastructure i
	JOIN field_sets fs ON fs.module = 'infrastructure' AND fs.active
		AND (fs.auto_match = '*' OR (fs.auto_match <> '' AND lower(fs.auto_match) = lower(i.type::text))
			OR EXISTS (SELECT 1 FROM record_field_sets r WHERE r.field_set_id = fs.id AND r.module = 'infrastructure' AND r.record_id = i.id))
	JOIN field_defs f ON f.field_set_id = fs.id AND f.active
	LEFT JOIN infra_measures o ON o.infrastructure_id = i.id AND o.field_id = f.id
	JOIN field_measures m ON m.field_id = f.id AND m.active AND (NOT m.opt_in OR COALESCE(o.picked, false))
	LEFT JOIN field_defs cf ON cf.id = CASE WHEN o.cycle_type IS NULL THEN m.cycle_field_id ELSE o.cycle_field_id END`

// Configs: Messgrößen der Anlage; all = auch an der Anlage abgeschaltete.
func Configs(ctx context.Context, q Querier, infraID string, all bool) ([]Config, error) {
	return configs(ctx, q, infraID, "", all)
}

// ConfigsOf: eingeschaltete Messgrößen mehrerer Anlagen mit einer Abfrage, nach Anlage.
func ConfigsOf(ctx context.Context, q Querier, infraIDs []string) (map[string][]Config, error) {
	list, err := configsOf(ctx, q, infraIDs, "", false)
	out := map[string][]Config{}
	for _, c := range list {
		out[c.InfraID] = append(out[c.InfraID], c)
	}
	return out, err
}

func configs(ctx context.Context, q Querier, infraID, fieldID string, all bool) ([]Config, error) {
	return configsOf(ctx, q, []string{infraID}, fieldID, all)
}

func configsOf(ctx context.Context, q Querier, infraIDs []string, fieldID string, all bool) ([]Config, error) {
	rows, err := q.Query(ctx, configSQL, infraIDs, strings.ToLower(fieldID))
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
			&c.CycleFieldID, &c.CycleName, &c.CycleFieldUnit, &c.Required, &c.Ticket, &c.Active, &c.TicketGroupID, &c.Auto, &c.Backward,
			&c.Plausible, &c.PlausPct, &c.PlausAbs, &c.Description); err != nil {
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

// AutoAssets: aktive Anlagen mit mindestens einer Messgröße, die allein einen Auftrag auslöst.
func AutoAssets(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT i.id::text`+configFrom+`
		WHERE i.active AND COALESCE(o.active, true) AND COALESCE(o.auto_task, m.auto_task) ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// SettingTicketGroup: app_settings-Schlüssel der Vorgabe-Gruppe.
const SettingTicketGroup = "readings_ticket_group"

// TicketGroup: zuständige Gruppe – die an der Messgröße (bzw. ohne sie die an der Anlage) gewählte,
// sonst die Vorgabe, sonst eine „Instandhaltung“ (leer = keine).
func TicketGroup(ctx context.Context, q Querier, c Config) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id::text FROM user_groups g, (SELECT COALESCE((SELECT value FROM app_settings WHERE key = $2), '') AS def) s
		WHERE g.active AND (g.id::text = $1 OR g.id::text = s.def OR g.name ILIKE '%instandhalt%')
		ORDER BY CASE WHEN g.id::text = $1 THEN 0 WHEN g.id::text = s.def THEN 1 ELSE 2 END, lower(g.name) LIMIT 1`,
		c.TicketGroupID, SettingTicketGroup).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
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
	VoidByName           string   // wer den Eintrag ungültig gesetzt hat
	Diff                 *float64 // zum vorherigen gültigen Wert (Zähler, Messwert)
	PlausState           string   // "", PlausBad oder PlausUnchecked
	PlausText            string   // z. B. „Vorwert 4,1 bar (17.12.), erlaubt ±20 %“
}

// Out: außerhalb der Grenzen.
func (r Reading) Out() bool { return r.InRange != nil && !*r.InRange }

// Implausible: Der Wert hat die Plausibilitätsprüfung nicht bestanden.
func (r Reading) Implausible() bool { return r.PlausState == PlausBad }

// Unchecked: Die Plausibilität ließ sich nicht prüfen (Vorwert nicht lesbar).
func (r Reading) Unchecked() bool { return r.PlausState == PlausUnchecked }

const readingSQL = `SELECT r.id::text, r.infrastructure_id::text, r.field_id::text, r.value, r.value_num, r.unit, r.measured_at,
		COALESCE(r.entered_by::text, ''), COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username, ''),
		r.source, COALESCE(r.task_id::text, ''), COALESCE(t.title, ''), COALESCE(r.step_id::text, ''), r.in_range, r.meter_reset,
		r.voided_at IS NOT NULL, r.note, r.void_reason, COALESCE(NULLIF(TRIM(v.first_name || ' ' || v.last_name), ''), v.username, ''),
		r.plaus_state, r.plaus_text
	FROM asset_readings r LEFT JOIN users u ON u.id = r.entered_by LEFT JOIN users v ON v.id = r.voided_by
	LEFT JOIN maintenance_tasks t ON t.id = r.task_id `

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
			&r.Source, &r.TaskID, &r.TaskTitle, &r.StepID, &r.InRange, &r.Reset, &r.Voided, &r.Note, &r.VoidReason,
			&r.VoidByName, &r.PlausState, &r.PlausText); err != nil {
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

// Recent: Einträge der Anlagen im Zeitraum [from, to), auch ungültige, neueste zuerst (ohne Differenz).
func Recent(ctx context.Context, q Querier, infraIDs []string, from, to time.Time, limit int) ([]Reading, error) {
	return query(ctx, q, `WHERE r.infrastructure_id = ANY($1::uuid[]) AND r.measured_at >= $2 AND r.measured_at < $3
		ORDER BY r.measured_at DESC, r.entered_at DESC, r.id LIMIT $4`, infraIDs, from, to, limit)
}

// CountRecent: Anzahl der Einträge, die Recent ohne Obergrenze lieferte.
func CountRecent(ctx context.Context, q Querier, infraIDs []string, from, to time.Time) (n int, err error) {
	err = q.QueryRow(ctx, `SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = ANY($1::uuid[]) AND measured_at >= $2 AND measured_at < $3`,
		infraIDs, from, to).Scan(&n)
	return n, err
}

// WithMeasures: welche der Anlagen haben mindestens eine eingeschaltete Messgröße?
func WithMeasures(ctx context.Context, q Querier, infraIDs []string) (map[string]bool, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT i.id::text`+configFrom+`
		WHERE i.id = ANY($1::uuid[]) AND COALESCE(o.active, true)`, infraIDs)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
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
	if c.CycleType == CycleEvent { // nur bei einem Ereignis (z. B. Tankung): nie in der Wartung abfragen
		return false, nil
	}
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
	ConfirmRise             bool // ungewöhnlicher Anstieg bestätigt
	ConfirmPlausible        bool // unplausibler Wert bestätigt („Wert stimmt“, der Grund steht in Note)
	// PlausMarkOnly: Unplausibles nur kennzeichnen, nie nachfragen (Werte aus Quellen, Dateien, Formularen ohne Rückfrage).
	PlausMarkOnly bool
	// Typed: von Hand ins Formular getippt – nur übliche Dezimalzahlen bis typedMax (typedNumber).
	Typed bool
	// Config: schon geladene Messgröße (nur für viele Werte hintereinander, etwa aus einer Datei); leer = Write lädt sie.
	Config *Config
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
			return "", nil, inputf("%s: %s", c.Name, NumberError(v))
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
// Eintrags, wenn etwas Neues, Geändertes oder ungültig Gesetztes gespeichert wurde (sonst "").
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
		if err := voidTx(ctx, tx, oldID, e.InfraID, e.FieldID, e.By, "Punkt zurückgesetzt"); err != nil {
			return "", err
		}
		return oldID, nil
	}
	var c Config
	var err error
	if e.Config != nil && e.Config.InfraID == e.InfraID && e.Config.FieldID == e.FieldID {
		c = *e.Config
	} else if c, err = Get(ctx, tx, e.InfraID, e.FieldID); err != nil {
		return "", err
	}
	if e.Typed {
		if err := typedNumber(c, e.Value); err != nil {
			return "", err
		}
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
			if !reset && !c.Backward && *num < pn {
				return "", &LowerError{InfraID: e.InfraID, Msg: fmt.Sprintf("%s: %s ist kleiner als der letzte Stand %s. Zähler getauscht oder zurückgesetzt?",
					c.Name, withUnit(*num, c.Unit), withUnit(pn, c.Unit))}
			}
			if !reset && !e.ConfirmRise && c.MaxRise != nil {
				days := math.Max(1, math.Ceil(at.Sub(pAt).Hours()/24))
				if *num-pn > *c.MaxRise*days {
					return "", &RiseError{InfraID: e.InfraID, Msg: fmt.Sprintf("%s: Anstieg um %s in %s Tagen ist ungewöhnlich hoch. Trotzdem speichern?",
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
		if err == nil && !nReset && !c.Backward && *num > nn {
			return "", &InputError{InfraID: e.InfraID, Hidden: fmt.Sprintf("%s: %s ist größer als ein später erfasster Stand.", c.Name, withUnit(*num, c.Unit)),
				Msg: fmt.Sprintf("%s: %s ist größer als ein später erfasster Stand (%s).", c.Name, withUnit(*num, c.Unit), withUnit(nn, c.Unit))}
		}
	}
	inRange := InRange(c, value, num)
	var plausState, plausText string
	if c.Plausible && c.Numeric() && c.Kind != KindCounter && num != nil && !reset {
		plausState, plausText = plausibility(ctx, tx, c, e, *num, at, oldID)
		// Von Hand nur nach Bestätigung mit Grund; Werte aus Quellen und Dateien werden nur gekennzeichnet.
		markOnly := e.PlausMarkOnly || e.Source == "import"
		if plausState == PlausBad && !markOnly && !(e.ConfirmPlausible && strings.TrimSpace(e.Note) != "") {
			return "", plausibleError(c, *num, plausText, e.InfraID)
		}
		if plausState == PlausBad && !markOnly { // bestätigt: der Grund steht am Wert
			if len([]rune(strings.TrimSpace(e.Note))) > 450 {
				return "", fmt.Errorf("Der Grund ist zu lang (höchstens 450 Zeichen).")
			}
			e.Note = plausNote(e.Note)
		}
	}
	id := oldID
	if oldID != "" {
		if _, err := tx.Exec(ctx, `UPDATE asset_readings SET value = $2, value_num = $3, unit = $4, in_range = $5, meter_reset = $6,
			entered_at = now(), entered_by = NULLIF($7, '')::uuid, note = $8, measured_at = $9, plaus_state = $10, plaus_text = $11 WHERE id = $1::uuid`,
			oldID, value, num, c.Unit, inRange, reset, e.By, e.Note, at, plausState, plausText); err != nil {
			return "", err
		}
	} else {
		source := e.Source
		if source == "" {
			source = "manual"
		}
		if err := tx.QueryRow(ctx, `INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at,
				entered_by, source, task_id, step_id, in_range, meter_reset, note, plaus_state, plaus_text)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8, NULLIF($9, '')::uuid, NULLIF($10, '')::uuid, $11, $12, $13, $14, $15)
			RETURNING id::text`, e.InfraID, e.FieldID, value, num, c.Unit, at, e.By, source, e.TaskID, e.StepID, inRange, reset, e.Note,
			plausState, plausText).Scan(&id); err != nil {
			return "", err
		}
	}
	if c.Numeric() {
		if err := planBaseTx(ctx, tx, e.InfraID, e.FieldID, id, num, reset, prevNum, oldID != "" && oldReset); err != nil {
			return "", err
		}
	}
	return id, syncCurrent(ctx, tx, e.InfraID, e.FieldID, e.By)
}

// Zählerpläne: Jede Änderung eines Ausgangswerts durch einen Eintrag steht in asset_reading_shifts und
// wird zurückgenommen, wenn der Eintrag ungültig oder berichtigt wird. Abschluss eines Auftrags und
// eine Änderung am Plan setzen den Ausgangswert neu und verwerfen diese Vermerke.

// revertShiftsTx nimmt die Wirkung eines Eintrags auf die Zählerpläne zurück; liefert die Pläne.
func revertShiftsTx(ctx context.Context, tx pgx.Tx, readingID string) ([]string, error) {
	if _, err := tx.Exec(ctx, `UPDATE maintenance_plans p SET counter_base = CASE
			WHEN p.counter_base IS NOT DISTINCT FROM s.new_base THEN s.old_base
			WHEN p.counter_mode = 'every' THEN p.counter_base - s.shift
			ELSE p.counter_base END
		FROM asset_reading_shifts s WHERE s.plan_id = p.id AND s.reading_id = $1::uuid`, readingID); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `DELETE FROM asset_reading_shifts WHERE reading_id = $1::uuid RETURNING plan_id::text`, readingID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// planBaseTx: Beim Zählertausch bleibt der schon gelaufene Anteil erhalten. wasReset: Der Eintrag war
// schon ein Tausch – dann trifft die Berichtigung nur die Pläne, die der Tausch damals verschoben hat.
func planBaseTx(ctx context.Context, tx pgx.Tx, infraID, fieldID, readingID string, num *float64, reset bool, prev *float64, wasReset bool) error {
	had, err := revertShiftsTx(ctx, tx, readingID)
	if err != nil {
		return err
	}
	if reset && num != nil && prev != nil {
		var only []string // nil = alle
		if wasReset {
			only = append([]string{}, had...)
		}
		// Ohne Ausgangswert gilt der erste Stand des Zählers; er wird hier festgeschrieben.
		if _, err := tx.Exec(ctx, `WITH x AS (SELECT p.id, p.counter_base AS old_base, COALESCE(p.counter_base,
					(SELECT r.value_num FROM asset_readings r WHERE r.infrastructure_id = $1::uuid AND r.field_id = $2::uuid
						AND r.voided_at IS NULL AND r.value_num IS NOT NULL AND r.id <> $4::uuid
						ORDER BY r.measured_at, r.entered_at LIMIT 1)) + $3::float8 AS new_base
				FROM maintenance_plans p WHERE p.infrastructure_id = $1::uuid AND p.counter_field_id = $2::uuid
					AND p.counter_mode = 'every' AND ($5::text[] IS NULL OR p.id::text = ANY($5::text[]))),
			u AS (UPDATE maintenance_plans p SET counter_base = x.new_base FROM x WHERE p.id = x.id AND x.new_base IS NOT NULL)
			INSERT INTO asset_reading_shifts (reading_id, plan_id, old_base, new_base, shift)
			SELECT $4::uuid, x.id, x.old_base, x.new_base, $3::float8 FROM x WHERE x.new_base IS NOT NULL`,
			infraID, fieldID, *num-*prev, readingID, only); err != nil {
			return err
		}
	}
	return rearmTx(ctx, tx, infraID, fieldID)
}

// rearmTx: „ab Wert“-Pläne werden wieder scharf, sobald der jüngste gültige Wert darunter liegt – ein
// rückdatierter Wert allein genügt nicht.
func rearmTx(ctx context.Context, tx pgx.Tx, infraID, fieldID string) error {
	_, err := tx.Exec(ctx, `WITH last AS (SELECT id, value_num FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid
				AND voided_at IS NULL AND value_num IS NOT NULL ORDER BY measured_at DESC, entered_at DESC LIMIT 1),
		x AS (SELECT p.id, p.counter_base AS old_base, l.id AS reading_id, l.value_num AS new_base
			FROM maintenance_plans p, last l WHERE p.infrastructure_id = $1::uuid AND p.counter_field_id = $2::uuid
				AND p.counter_mode = 'reach' AND p.counter_base >= p.counter_every AND l.value_num < p.counter_every),
		u AS (UPDATE maintenance_plans p SET counter_base = x.new_base FROM x WHERE p.id = x.id)
		INSERT INTO asset_reading_shifts (reading_id, plan_id, old_base, new_base, shift)
		SELECT x.reading_id, x.id, x.old_base, x.new_base, 0 FROM x
		ON CONFLICT (reading_id, plan_id) DO UPDATE SET old_base = EXCLUDED.old_base, new_base = EXCLUDED.new_base, shift = 0`,
		infraID, fieldID)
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
	// Ein Tausch lässt sich nicht zurücknehmen, solange spätere Stände auf ihm aufbauen.
	var builtOn bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM asset_readings r
		CROSS JOIN LATERAL (SELECT value_num FROM asset_readings WHERE infrastructure_id = r.infrastructure_id AND field_id = r.field_id
			AND voided_at IS NULL AND value_num IS NOT NULL AND (measured_at, entered_at) < (r.measured_at, r.entered_at)
			ORDER BY measured_at DESC, entered_at DESC LIMIT 1) p
		CROSS JOIN LATERAL (SELECT value_num, meter_reset FROM asset_readings WHERE infrastructure_id = r.infrastructure_id AND field_id = r.field_id
			AND voided_at IS NULL AND value_num IS NOT NULL AND (measured_at, entered_at) > (r.measured_at, r.entered_at)
			ORDER BY measured_at, entered_at LIMIT 1) n
		WHERE r.id = $1::uuid AND r.meter_reset AND NOT n.meter_reset AND n.value_num < p.value_num)`, id).Scan(&builtOn); err != nil {
		return err
	}
	if builtOn {
		// Darf der Zähler rückwärts laufen, sind kleinere spätere Stände ohnehin zulässig.
		c, err := Get(ctx, tx, infraID, fieldID)
		if err != nil && !errors.Is(err, ErrNoMeasure) {
			return err
		}
		builtOn = !c.Backward
	}
	if builtOn {
		return inputf("Spätere Stände bauen auf diesem Zählertausch auf. Bitte zuerst diese ungültig setzen.")
	}
	if _, err := tx.Exec(ctx, `UPDATE asset_readings SET voided_at = now(), voided_by = NULLIF($2, '')::uuid, void_reason = $3
		WHERE id = $1::uuid AND voided_at IS NULL`, id, by, reason); err != nil {
		return err
	}
	if _, err := revertShiftsTx(ctx, tx, id); err != nil {
		return err
	}
	if err := rearmTx(ctx, tx, infraID, fieldID); err != nil {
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
