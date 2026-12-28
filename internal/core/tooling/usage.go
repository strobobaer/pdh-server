package tooling

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/duedate"
)

// Laufleistung und Wechselintervalle (Paket 2, Migration 550). Regelfall ist die Eingabe von Hand; der Zähler der
// Anlage liefert nur einen Vorschlag (tooling_meter). Geschätzt wird nie, ein fehlender Wert bleibt leer.

// Querier: Pool oder Transaktion.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// MissingDays: So lange darf der letzte bekannte Stand zurückliegen, bevor „Stand fehlt“ gemeldet wird.
const MissingDays = 7

// Stufen eines laufenden Einsatzes.
const (
	LevelNone = ""     // kein Intervall oder noch kein Stand
	LevelOK   = "ok"   // Stand unter der Warnschwelle
	LevelSoon = "soon" // ab der Warnschwelle der Art
	LevelDue  = "due"  // Intervall erreicht
)

// UnitState: eine Einheit eines laufenden Einsatzes.
type UnitState struct {
	UnitID, Name, Short string
	Main                bool
	Every               *float64 // Intervall; leer = keines
	Prior               float64  // frühere Einsätze seit dem letzten Schärfen
	PriorMissing        int      // davon ohne Wert oder nur mit Zwischenstand
	Hand                *float64 // Zwischenstand von Hand
	HandAt              *time.Time
	FieldID             string
	Meter               *float64 // Zuwachs laut Zähler seit HandAt bzw. seit dem Einbau
	MeterStart          string
	MeterStartAt        *time.Time
	MeterEnd            string
	MeterEndAt          *time.Time
}

// Current: Leistung dieses Einsatzes, soweit bekannt – der Zwischenstand von Hand geht vor, der Zähler zählt danach weiter.
func (u UnitState) Current() *float64 {
	if u.Hand == nil && u.Meter == nil {
		return nil
	}
	v := 0.0
	for _, p := range []*float64{u.Hand, u.Meter} {
		if p != nil {
			v += *p
		}
	}
	v = round3(v)
	return &v
}

// At: von wann der bekannte Stand ist (nil = keiner).
func (u UnitState) At() *time.Time {
	if u.Meter != nil {
		return u.MeterEndAt
	}
	return u.HandAt
}

// Total: Leistung seit dem letzten Schärfen; ok = false, solange nichts bekannt ist.
func (u UnitState) Total() (float64, bool) {
	c := u.Current()
	if c == nil {
		return round3(u.Prior), u.Prior > 0
	}
	return round3(u.Prior + *c), true
}

// UseState: ein laufender Einsatz mit Laufleistung und Frist.
type UseState struct {
	UseID, ItemID, PlaceID, InfraID string
	StartedAt                       time.Time
	Units                           []UnitState
	EveryDays                       *int
	DaysUsed                        int        // Einsatztage seit dem letzten Schärfen
	DueOn                           *time.Time // Arbeitstag, an dem gewechselt werden soll
	Warn                            int
	MakeTask                        bool
	TaskID, Resp, Group             string // Zuständige der Einsatzstelle, sonst die der Art
}

// Level: Stufe und Ausschöpfung in Prozent (das am weitesten ausgeschöpfte Intervall).
func (s UseState) Level(today time.Time) (level string, percent float64) {
	known := false
	for _, u := range s.Units {
		if t, ok := u.Total(); ok && u.Every != nil {
			known, percent = true, max(percent, t / *u.Every * 100)
		}
	}
	if s.EveryDays != nil && s.DueOn != nil {
		known, percent = true, max(percent, float64(s.DaysUsed)/float64(*s.EveryDays)*100)
		if !today.Before(duedate.Day(*s.DueOn)) {
			percent = max(percent, 100)
		}
	}
	switch {
	case !known:
		return LevelNone, 0
	case percent >= 100:
		return LevelDue, percent
	case percent >= float64(s.Warn):
		return LevelSoon, percent
	}
	return LevelOK, percent
}

// Missing: Für eine Einheit mit Intervall gibt es seit MissingDays keinen Stand.
func (s UseState) Missing(now time.Time) bool {
	for _, u := range s.Units {
		if u.Every == nil {
			continue
		}
		at := s.StartedAt
		if t := u.At(); t != nil && t.After(at) {
			at = *t
		}
		if now.Sub(at) > MissingDays*24*time.Hour {
			return true
		}
	}
	return false
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

const openUse = `u.ended_at IS NULL AND u.voided_at IS NULL AND u.item_id IS NOT NULL`

// sinceSharp: beendete Einsätze x desselben Werkzeugs seit dem letzten Schärfen.
const sinceSharp = `x.item_id = u.item_id AND x.id <> u.id AND x.voided_at IS NULL AND x.ended_at IS NOT NULL AND (i.sharp_since IS NULL OR x.started_at >= i.sharp_since)`

// finalValue: Wert des beendeten Einsatzes x, der beim Ausbau oder danach eingetragen wurde. Ein bloßer Zwischenstand zählt
// mit, gilt aber als „mindestens“.
const finalValue = `SELECT 1 FROM tooling_use_values v WHERE v.use_id = x.id AND v.unit_id = n.id AND v.noted_at >= x.ended_at`

const localDay = ` AT TIME ZONE 'Europe/Berlin')::date`

// OpenStates: laufende Einsätze mit ihren Einheiten; to = Zeitpunkt, bis zu dem der Zähler zählt. cond gilt über u
// (tooling_uses) und p (tooling_places), Platzhalter ab $2.
func OpenStates(ctx context.Context, q Querier, to time.Time, cond string, args ...any) ([]UseState, error) {
	args = append([]any{to}, args...)
	rows, err := q.Query(ctx, `SELECT u.id::text, u.item_id::text, u.place_id::text, u.infrastructure_id::text, u.started_at, COALESCE(i.every_days, k.every_days),
			GREATEST(0, ($1::timestamptz`+localDay+` - (u.started_at`+localDay+`)
				+ COALESCE((SELECT SUM((x.ended_at`+localDay+` - (x.started_at`+localDay+`) FROM tooling_uses x WHERE `+sinceSharp+`), 0)::int,
			COALESCE(s.set_day, u.due_on), k.warn_percent, k.make_task, COALESCE(u.change_task_id::text, ''),
			COALESCE(CASE WHEN p.responsible_to IS NULL AND p.responsible_group_id IS NULL THEN k.responsible_to ELSE p.responsible_to END::text, ''),
			COALESCE(CASE WHEN p.responsible_to IS NULL AND p.responsible_group_id IS NULL THEN k.responsible_group_id ELSE p.responsible_group_id END::text, '')
		FROM tooling_uses u JOIN tooling_items i ON i.id = u.item_id JOIN tooling_places p ON p.id = u.place_id JOIN tooling_kinds k ON k.id = i.kind_id
		LEFT JOIN due_shifts s ON s.ref_type = '`+duedate.Tooling+`' AND s.ref_id = u.id AND s.planned_day = u.due_on
		WHERE `+openUse+` AND (`+cond+`) ORDER BY u.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UseState
	at := map[string]int{}
	for rows.Next() {
		var s UseState
		if err := rows.Scan(&s.UseID, &s.ItemID, &s.PlaceID, &s.InfraID, &s.StartedAt, &s.EveryDays, &s.DaysUsed, &s.DueOn, &s.Warn, &s.MakeTask,
			&s.TaskID, &s.Resp, &s.Group); err != nil {
			return nil, err
		}
		at[s.UseID] = len(out)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	units, err := q.Query(ctx, `SELECT u.id::text, n.id::text, n.name, n.short, ku.main, COALESCE(iu.every, ku.every)::float8,
			COALESCE((SELECT SUM(v.value) FROM tooling_uses x JOIN tooling_use_values v ON v.use_id = x.id AND v.unit_id = n.id WHERE `+sinceSharp+`), 0)::float8,
			(SELECT COUNT(*) FROM tooling_uses x WHERE `+sinceSharp+` AND NOT EXISTS (`+finalValue+`)),
			hv.value::float8, hv.noted_at, COALESCE(ps.field_id::text, ''), m.used, COALESCE(m.start_id::text, ''), m.start_at, COALESCE(m.end_id::text, ''), m.end_at
		FROM tooling_uses u JOIN tooling_items i ON i.id = u.item_id JOIN tooling_places p ON p.id = u.place_id
		JOIN tooling_kind_units ku ON ku.kind_id = i.kind_id JOIN tooling_units n ON n.id = ku.unit_id
		LEFT JOIN tooling_item_units iu ON iu.item_id = i.id AND iu.unit_id = n.id
		LEFT JOIN tooling_use_values hv ON hv.use_id = u.id AND hv.unit_id = n.id
		LEFT JOIN tooling_place_sources ps ON ps.place_id = p.id AND ps.unit_id = n.id
		LEFT JOIN LATERAL tooling_meter(u.infrastructure_id, ps.field_id, COALESCE(hv.noted_at, u.started_at), $1) m ON ps.field_id IS NOT NULL
		WHERE `+openUse+` AND (`+cond+`) ORDER BY ku.main DESC, n.sort, lower(n.name)`, args...)
	if err != nil {
		return nil, err
	}
	defer units.Close()
	for units.Next() {
		var use string
		var n UnitState
		if err := units.Scan(&use, &n.UnitID, &n.Name, &n.Short, &n.Main, &n.Every, &n.Prior, &n.PriorMissing, &n.Hand, &n.HandAt, &n.FieldID,
			&n.Meter, &n.MeterStart, &n.MeterStartAt, &n.MeterEnd, &n.MeterEndAt); err != nil {
			return nil, err
		}
		if i, ok := at[use]; ok {
			out[i].Units = append(out[i].Units, n)
		}
	}
	return out, units.Err()
}

// Values: Laufleistung je Einheit aus dem Formular; nil = leer (unbekannt). Einheiten, die fehlen, bleiben unverändert.
type Values map[string]*float64

// endValues schreibt die Laufleistung beim Ausbau. Entspricht sie genau dem Vorschlag, gilt der Zähler als Herkunft.
func endValues(ctx context.Context, tx pgx.Tx, use string, at time.Time, vals Values, by string) error {
	if len(vals) == 0 {
		return nil
	}
	st, err := OpenStates(ctx, tx, at, `u.id = $2::uuid`, use)
	if err != nil || len(st) == 0 {
		return err
	}
	for _, u := range st[0].Units {
		v, has := vals[u.UnitID]
		if !has {
			continue
		}
		source, from, to := "hand", "", ""
		if c := u.Current(); v != nil && c != nil && u.Meter != nil && math.Abs(*c-*v) < 0.0005 {
			source, from, to = "meter", u.MeterStart, u.MeterEnd
		}
		if err := putValue(ctx, tx, use, u.UnitID, v, source, from, to, at, by); err != nil {
			return err
		}
	}
	return nil
}

func putValue(ctx context.Context, tx pgx.Tx, use, unit string, v *float64, source, from, to string, at time.Time, by string) error {
	if v == nil {
		_, err := tx.Exec(ctx, `DELETE FROM tooling_use_values WHERE use_id = $1::uuid AND unit_id = $2::uuid`, use, unit)
		return err
	}
	if *v < 0 || *v > 1e9 || *v != *v {
		return refuse("Die Laufleistung ist keine gültige Zahl.")
	}
	_, err := tx.Exec(ctx, `INSERT INTO tooling_use_values (use_id, unit_id, value, source, start_reading_id, end_reading_id, noted_at, noted_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, NULLIF($5, '')::uuid, NULLIF($6, '')::uuid, $7, NULLIF($8, '')::uuid)
		ON CONFLICT (use_id, unit_id) DO UPDATE SET value = excluded.value, source = excluded.source, start_reading_id = excluded.start_reading_id,
			end_reading_id = excluded.end_reading_id, noted_at = excluded.noted_at, noted_by = excluded.noted_by, updated_at = NOW()`,
		use, unit, round3(*v), source, from, to, at, by)
	return err
}

// NoteValues trägt die Laufleistung eines Einsatzes von Hand ein: ein Zwischenstand, solange er läuft, sonst ein
// Nachtrag. Unveränderte Werte behalten Herkunft und Zeitpunkt.
func NoteValues(ctx context.Context, tx pgx.Tx, use string, vals Values, by string) error {
	var item string
	var ended *time.Time
	err := tx.QueryRow(ctx, `SELECT COALESCE(item_id::text, ''), ended_at FROM tooling_uses WHERE id = $1::uuid AND voided_at IS NULL FOR UPDATE`, use).Scan(&item, &ended)
	if err == pgx.ErrNoRows {
		return refuse("Diesen Einsatz gibt es nicht mehr.")
	}
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT ku.unit_id::text, v.value::float8, v.noted_at FROM tooling_items i JOIN tooling_kind_units ku ON ku.kind_id = i.kind_id
		LEFT JOIN tooling_use_values v ON v.use_id = $1::uuid AND v.unit_id = ku.unit_id WHERE i.id = NULLIF($2, '')::uuid`, use, item)
	if err != nil {
		return err
	}
	type stand struct {
		v  *float64
		at *time.Time
	}
	old := map[string]stand{}
	for rows.Next() {
		var unit string
		var s stand
		if err := rows.Scan(&unit, &s.v, &s.at); err != nil {
			rows.Close()
			return err
		}
		old[unit] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	at := time.Now()
	if ended != nil {
		at = *ended
	}
	for unit, v := range vals {
		was, known := old[unit]
		if !known {
			return refuse("Diese Einheit gehört nicht zur Art des Werkzeugs.")
		}
		same := (v == nil && was.v == nil) || (v != nil && was.v != nil && math.Abs(*v-*was.v) < 0.0005)
		if same && (v == nil || ended == nil || !was.at.Before(*ended)) {
			continue
		}
		if err := putValue(ctx, tx, use, unit, v, "hand", "", "", at, by); err != nil {
			return err
		}
	}
	return nil
}

// RefreshDue rechnet die Frist in Tagen neu: Einbau plus die Tage, die seit dem letzten Schärfen noch übrig sind.
// Gewechselt wird am Arbeitstag davor (duedate). cond gilt über u und i, Platzhalter ab $1.
func RefreshDue(ctx context.Context, tx pgx.Tx, cond string, args ...any) error {
	rows, err := tx.Query(ctx, `WITH o AS (SELECT u.id, (u.started_at`+localDay+` + COALESCE(i.every_days, k.every_days)
				- COALESCE((SELECT SUM((x.ended_at`+localDay+` - (x.started_at`+localDay+`) FROM tooling_uses x WHERE `+sinceSharp+`), 0)::int AS due
			FROM tooling_uses u JOIN tooling_items i ON i.id = u.item_id JOIN tooling_kinds k ON k.id = i.kind_id WHERE `+openUse+` AND (`+cond+`))
		UPDATE tooling_uses u SET due_on = o.due FROM o WHERE u.id = o.id AND u.due_on IS DISTINCT FROM o.due RETURNING u.id::text`, args...)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		duedate.Apply(ctx, tx, duedate.Tooling, id, true)
	}
	return nil
}

// KindUnit: eine Einheit einer Art.
type KindUnit struct {
	UnitID string
	Main   bool
	Every  *float64
}

// SetKindUnits ersetzt die Einheiten einer Art. Schon eingetragene Werte bleiben erhalten.
func SetKindUnits(ctx context.Context, tx pgx.Tx, kind string, list []KindUnit) error {
	if _, err := tx.Exec(ctx, `DELETE FROM tooling_kind_units WHERE kind_id = $1::uuid`, kind); err != nil {
		return err
	}
	for i, u := range list {
		if u.Every != nil && *u.Every <= 0 {
			return refuse("Zeile " + strconv.Itoa(i+1) + ": Das Intervall muss größer als 0 sein.")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tooling_kind_units (kind_id, unit_id, main, every) VALUES ($1::uuid, $2::uuid, $3, $4)`, kind, u.UnitID, u.Main, u.Every); err != nil {
			return err
		}
	}
	return nil
}

// UnitTotal: Laufleistung eines Werkzeugs in einer Einheit aus seinen beendeten Einsätzen.
type UnitTotal struct {
	UnitID, Name, Short  string
	Main                 bool
	Every, Own, Start    *float64 // geltendes Intervall, eigenes Intervall, Laufleistung vor dem PDH
	SinceSharp, All      float64  // seit dem letzten Schärfen; insgesamt samt Start
	SharpMissing, NoData int      // Einsätze ohne Wert seit dem Schärfen bzw. insgesamt
	Uses                 int
}

// ItemTotals: Einheiten der Art mit der bisherigen Laufleistung des Werkzeugs (ohne den laufenden Einsatz).
func ItemTotals(ctx context.Context, q Querier, item string) ([]UnitTotal, error) {
	rows, err := q.Query(ctx, `SELECT n.id::text, n.name, n.short, ku.main, COALESCE(iu.every, ku.every)::float8, iu.every::float8, iu.start_value::float8,
			COALESCE(s.sharp, 0)::float8, (COALESCE(s.total, 0) + COALESCE(iu.start_value, 0))::float8, s.sharp_missing, s.missing, s.uses
		FROM tooling_items i JOIN tooling_kind_units ku ON ku.kind_id = i.kind_id JOIN tooling_units n ON n.id = ku.unit_id
		LEFT JOIN tooling_item_units iu ON iu.item_id = i.id AND iu.unit_id = n.id
		CROSS JOIN LATERAL (SELECT SUM(w.value) FILTER (WHERE i.sharp_since IS NULL OR x.started_at >= i.sharp_since) AS sharp, SUM(w.value) AS total,
				COUNT(*) FILTER (WHERE (i.sharp_since IS NULL OR x.started_at >= i.sharp_since) AND NOT EXISTS (`+finalValue+`)) AS sharp_missing,
				COUNT(*) FILTER (WHERE NOT EXISTS (`+finalValue+`)) AS missing, COUNT(*) AS uses
			FROM tooling_uses x LEFT JOIN tooling_use_values w ON w.use_id = x.id AND w.unit_id = n.id
			WHERE x.item_id = i.id AND x.voided_at IS NULL AND x.ended_at IS NOT NULL) s
		WHERE i.id = $1::uuid ORDER BY ku.main DESC, n.sort, lower(n.name)`, item)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[UnitTotal])
}

// closeTask: Mit dem Ausbau ist die Aufgabe „Werkzeugwechsel fällig“ erledigt.
func closeTask(ctx context.Context, tx pgx.Tx, use, text string) error {
	_, err := tx.Exec(ctx, `UPDATE tasks t SET status = 'resolved', resolution = $2, resolved_at = NOW(), updated_at = NOW()
		FROM tooling_uses u WHERE u.id = $1::uuid AND t.id = u.change_task_id AND t.status NOT IN ('resolved', 'closed')`, use, text)
	return err
}

// reopenTask: Wird der Ausbau zurückgenommen, legt der Lauf bei Bedarf eine neue Aufgabe an.
func reopenTask(ctx context.Context, tx pgx.Tx, use string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM tooling_alerts WHERE use_id = $1::uuid AND kind = 'task'`, use); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE tooling_uses SET change_task_id = NULL WHERE id = $1::uuid`, use)
	return err
}
