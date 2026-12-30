package tooling

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/duedate"
)

// Laufleistung und Wechselintervalle (Paket 2, Migration 550). Regelfall ist die Eingabe von Hand; der Zähler der
// Anlage liefert nur einen Vorschlag (tooling_meter), der erst nach ausdrücklicher Übernahme zählt. Geschätzt wird nie, ein
// fehlender Wert bleibt leer. Sperrreihenfolge siehe tooling.go.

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
	PriorKnown          int      // davon mit Wert (auch 0)
	PriorMissing        int      // davon ohne Wert oder nur mit Zwischenstand
	Hand                *float64 // Zwischenstand von Hand
	HandAt              *time.Time
	FieldID             string
	Meter               *float64 // Zuwachs laut Zähler seit HandAt bzw. seit dem Einbau (nur Vorschlag)
	MeterExact          bool     // Zum Anfang gibt es einen Stand; sonst zählt erst der nächste – der Zuwachs ist „mindestens“
	MeterStart          string
	MeterStartAt        *time.Time
	MeterEnd            string
	MeterEndAt          *time.Time
}

// Suggest: Leistung dieses Einsatzes laut Zähler – der Zwischenstand von Hand und was der Zähler danach gezählt hat.
// Nur ein Vorschlag; ohne MeterExact ist es ein Mindestwert.
func (u UnitState) Suggest() *float64 {
	if u.Meter == nil {
		return nil
	}
	v := *u.Meter
	if u.Hand != nil {
		v += *u.Hand
	}
	v = round3(v)
	return &v
}

// Total: eingetragene Leistung seit dem letzten Schärfen; ok = false, solange nichts eingetragen ist. Auch 0 ist ein Wert.
// Der Zähler zählt hier nicht mit.
func (u UnitState) Total() (float64, bool) {
	if u.Hand == nil {
		return round3(u.Prior), u.PriorKnown > 0
	}
	return round3(u.Prior + *u.Hand), true
}

// Likely: Leistung seit dem letzten Schärfen, wenn der Vorschlag des Zählers stimmt (ein Mindestwert).
func (u UnitState) Likely() (float64, bool) {
	c := u.Suggest()
	if c == nil {
		return 0, false
	}
	return round3(u.Prior + *c), true
}

// UseState: ein laufender Einsatz mit Laufleistung und Frist.
type UseState struct {
	UseID, ItemID, PartID, PlaceID, InfraID string // ItemID oder PartID (Kleinteil als Menge)
	StartedAt                               time.Time
	Units                                   []UnitState
	EveryDays                               *int
	DaysUsed                                int        // Einsatztage seit dem letzten Schärfen
	DueOn                                   *time.Time // Arbeitstag, an dem gewechselt werden soll
	Warn                                    int
	MakeTask                                bool
	TaskID, Resp, Group                     string // Zuständige der Einsatzstelle, sonst die der Art
}

// LikelyDue: Nach den eingetragenen Werten noch nicht fällig, aber laut Zähler ist ein Intervall schon erreicht.
func (s UseState) LikelyDue(today time.Time) bool {
	if level, _ := s.Level(today); level == LevelDue {
		return false
	}
	for _, u := range s.Units {
		if t, ok := u.Likely(); ok && u.Every != nil && t >= *u.Every {
			return true
		}
	}
	return false
}

// Level: Stufe und Ausschöpfung in Prozent (das am weitesten ausgeschöpfte Intervall). Es zählen nur eingetragene Werte.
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

// Missing: Für eine Einheit mit Intervall ist seit MissingDays kein Stand eingetragen. Der Zähler zählt nicht.
func (s UseState) Missing(now time.Time) bool {
	for _, u := range s.Units {
		if u.Every == nil {
			continue
		}
		at := s.StartedAt
		if t := u.HandAt; t != nil && t.After(at) {
			at = *t
		}
		if now.Sub(at) > MissingDays*24*time.Hour {
			return true
		}
	}
	return false
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

const openUse = `u.ended_at IS NULL AND u.voided_at IS NULL`

// useKind: Werkzeug i oder Kleinteil tp eines Einsatzes u und seine Art k. Eine Menge hat keine Schärfungen je Stück: An einer
// Einsatzstelle zählt nur der laufende Einsatz, im Kopf alles seit dem Einsetzen (sinceSharp; i ist leer).
const useKind = `LEFT JOIN tooling_items i ON i.id = u.item_id LEFT JOIN tooling_parts tp ON tp.part_id = u.part_id JOIN tooling_kinds k ON k.id = COALESCE(i.kind_id, tp.kind_id)`

// sinceSharp: beendete Einsätze x desselben Werkzeugs seit dem letzten Schärfen. Lose Messer bleiben beim Ausbau im Kopf und können scharf
// weiterlaufen: Bei ihnen zählen die Einsätze in diesem Kopf seit dem Einsetzen.
const sinceSharp = `(x.item_id = u.item_id OR (x.part_id = u.part_id AND u.parent_use_id IS NOT NULL AND EXISTS (SELECT 1 FROM tooling_uses hu
	JOIN tooling_uses hx ON hx.item_id = hu.item_id JOIN tooling_head_parts hp ON hp.head_id = hu.item_id AND hp.part_id = u.part_id
	WHERE hu.id = u.parent_use_id AND hx.id = x.parent_use_id AND x.started_at >= hp.loaded_at))) AND x.id <> u.id AND x.voided_at IS NULL AND x.ended_at IS NOT NULL AND (i.sharp_since IS NULL OR x.started_at >= i.sharp_since)`

// finalValue: Wert des beendeten Einsatzes x, der für den Ausbau eingetragen wurde (auch als Nachtrag: noted_at ist dann das
// Ende). Ein bloßer Zwischenstand zählt mit, gilt aber als „mindestens“ – auch einer, der erst nach dem Ausbau entstand.
const finalValue = `SELECT 1 FROM tooling_use_values v WHERE v.use_id = x.id AND v.unit_id = n.id AND v.noted_at = x.ended_at`

const localDay = ` AT TIME ZONE 'Europe/Berlin')::date`

// OpenStates: laufende Einsätze mit ihren Einheiten; to = Zeitpunkt, bis zu dem der Zähler zählt. cond gilt über u
// (tooling_uses) und p (tooling_places), Platzhalter ab $2.
func OpenStates(ctx context.Context, q Querier, to time.Time, cond string, args ...any) ([]UseState, error) {
	args = append([]any{to}, args...)
	rows, err := q.Query(ctx, `SELECT u.id::text, COALESCE(u.item_id::text, ''), COALESCE(u.part_id::text, ''), u.place_id::text, u.infrastructure_id::text, u.started_at, COALESCE(i.every_days, k.every_days),
			GREATEST(0, ($1::timestamptz`+localDay+` - (u.started_at`+localDay+`)
				+ COALESCE((SELECT SUM((x.ended_at`+localDay+` - (x.started_at`+localDay+`) FROM tooling_uses x WHERE `+sinceSharp+`), 0)::int,
			COALESCE(s.set_day, u.due_on), k.warn_percent, k.make_task, COALESCE(u.change_task_id::text, ''),
			COALESCE(CASE WHEN p.responsible_to IS NULL AND p.responsible_group_id IS NULL THEN k.responsible_to ELSE p.responsible_to END::text, ''),
			COALESCE(CASE WHEN p.responsible_to IS NULL AND p.responsible_group_id IS NULL THEN k.responsible_group_id ELSE p.responsible_group_id END::text, '')
		FROM tooling_uses u `+useKind+` JOIN tooling_places p ON p.id = u.place_id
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
		if err := rows.Scan(&s.UseID, &s.ItemID, &s.PartID, &s.PlaceID, &s.InfraID, &s.StartedAt, &s.EveryDays, &s.DaysUsed, &s.DueOn, &s.Warn, &s.MakeTask,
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
			(SELECT COUNT(*) FROM tooling_uses x JOIN tooling_use_values v ON v.use_id = x.id AND v.unit_id = n.id WHERE `+sinceSharp+`),
			(SELECT COUNT(*) FROM tooling_uses x WHERE `+sinceSharp+` AND NOT EXISTS (`+finalValue+`)),
			hv.value::float8, hv.noted_at, COALESCE(ps.field_id::text, ''), COALESCE(fd.unit, ''), m.used, COALESCE(m.exact, false), COALESCE(m.start_id::text, ''), m.start_at, COALESCE(m.end_id::text, ''), m.end_at
		FROM tooling_uses u `+useKind+` JOIN tooling_places p ON p.id = u.place_id
		JOIN tooling_kind_units ku ON ku.kind_id = k.id JOIN tooling_units n ON n.id = ku.unit_id
		LEFT JOIN tooling_item_units iu ON iu.item_id = i.id AND iu.unit_id = n.id
		LEFT JOIN tooling_use_values hv ON hv.use_id = u.id AND hv.unit_id = n.id
		LEFT JOIN tooling_place_sources ps ON ps.place_id = p.id AND ps.unit_id = n.id
		LEFT JOIN field_defs fd ON fd.id = ps.field_id
		LEFT JOIN LATERAL tooling_meter(u.infrastructure_id, ps.field_id, COALESCE(hv.noted_at, u.started_at), $1) m ON ps.field_id IS NOT NULL
		WHERE `+openUse+` AND (`+cond+`) ORDER BY ku.main DESC, n.sort, lower(n.name)`, args...)
	if err != nil {
		return nil, err
	}
	defer units.Close()
	for units.Next() {
		var use string
		var n UnitState
		var unit string
		if err := units.Scan(&use, &n.UnitID, &n.Name, &n.Short, &n.Main, &n.Every, &n.Prior, &n.PriorKnown, &n.PriorMissing, &n.Hand, &n.HandAt, &n.FieldID,
			&unit, &n.Meter, &n.MeterExact, &n.MeterStart, &n.MeterStartAt, &n.MeterEnd, &n.MeterEndAt); err != nil {
			return nil, err
		}
		if !UnitFits(unit, n.Name, n.Short) { // Einheit am Zähler inzwischen geändert
			n.Meter = nil
		}
		if i, ok := at[use]; ok {
			out[i].Units = append(out[i].Units, n)
		}
	}
	return out, units.Err()
}

// unitNames: gleichbedeutende Schreibweisen. Umgerechnet wird nicht (Minuten sind keine Stunden).
var unitNames = [][]string{
	{"h", "std", "stunde", "stunden", "betriebsstunde", "betriebsstunden", "bh", "hour", "hours"},
	{"m", "lfm", "lm", "meter", "laufmeter"},
	{"m3", "cbm", "kubikmeter"},
	{"stk", "stck", "st", "stück", "stueck", "pcs"},
	{"schn", "schnitt", "schnitte"},
}

// UnitFits: Zählt ein Zähler mit der Einheit meter dasselbe wie die Einheit name/short? Ohne Angabe am Zähler: nein.
func UnitFits(meter, name, short string) bool {
	norm := func(s string) string {
		s = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "³", "3")
		s = strings.TrimRight(s, ".")
		for _, l := range unitNames {
			if slices.Contains(l, s) {
				return l[0]
			}
		}
		return s
	}
	m := norm(meter)
	return m != "" && (m == norm(name) || m == norm(short))
}

// Pieces: Zählt die Einheit Stück? Dann gibt es nur ganze Zahlen.
func Pieces(unit string) bool { return UnitFits(unit, "stk", "") }

// Values: Laufleistung je Einheit aus dem Formular; nil = leer (unbekannt). Einheiten, die fehlen, bleiben unverändert.
type Values map[string]*float64

// Taken: Einheiten, bei denen die Person den Vorschlag des Zählers ausdrücklich übernommen hat.
type Taken map[string]bool

// savedValue: ein gespeicherter Wert, wie ihn das Zurücknehmen des Ausbaus wiederherstellt.
type savedValue struct {
	Unit    string    `json:"unit"`
	Value   float64   `json:"value"`
	Source  string    `json:"source"`
	Start   string    `json:"start"`
	End     string    `json:"end"`
	NotedAt time.Time `json:"noted_at"`
	NotedBy string    `json:"noted_by"`
}

func useValues(ctx context.Context, tx pgx.Tx, use string) ([]savedValue, error) {
	rows, err := tx.Query(ctx, `SELECT unit_id::text, value::float8, source, COALESCE(start_reading_id::text, ''), COALESCE(end_reading_id::text, ''), noted_at,
		COALESCE(noted_by::text, '') FROM tooling_use_values WHERE use_id = $1::uuid ORDER BY unit_id`, use)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[savedValue])
}

// untouched: Steht am Einsatz noch, was der Ausbau hinterlassen hat (ended = Zeitpunkt des Ausbaus)? Derselbe Wert als Endstand
// nachgetragen ist eine neue Angabe, auch wenn vorher derselbe Zwischenstand dastand. Ein geleertes Feld zählt nur dann als
// unverändert, wenn dort bloß ein Zwischenstand war; der steht im gemerkten Stand und kommt zurück.
func untouched(now, left []savedValue, ended time.Time) bool {
	byUnit := map[string]savedValue{}
	for _, v := range now {
		byUnit[v.Unit] = v
	}
	for _, e := range left {
		n, ok := byUnit[e.Unit]
		delete(byUnit, e.Unit)
		final := e.NotedAt.Equal(ended)
		switch {
		case !ok && final:
			return false
		case !ok:
		case !sameValue(&n.Value, &e.Value):
			return false
		case final && n.NotedAt.Equal(ended): // wieder die Angabe vom Ausbau
		case !n.NotedAt.Equal(e.NotedAt) || n.Source != e.Source:
			return false
		}
	}
	return len(byUnit) == 0
}

func restoreValues(ctx context.Context, tx pgx.Tx, use string, list []savedValue) error {
	if _, err := tx.Exec(ctx, `DELETE FROM tooling_use_values WHERE use_id = $1::uuid`, use); err != nil {
		return err
	}
	for _, v := range list { // Stände und Personen können inzwischen gelöscht sein
		if _, err := tx.Exec(ctx, `INSERT INTO tooling_use_values (use_id, unit_id, value, source, start_reading_id, end_reading_id, noted_at, noted_by)
			SELECT $1::uuid, id, $3, $4, (SELECT id FROM asset_readings WHERE id::text = $5), (SELECT id FROM asset_readings WHERE id::text = $6), $7,
				(SELECT id FROM users WHERE id::text = $8) FROM tooling_units WHERE id = $2::uuid`,
			use, v.Unit, v.Value, v.Source, v.Start, v.End, v.NotedAt, v.NotedBy); err != nil {
			return err
		}
	}
	return nil
}

// UseStamp: Stand eines Einsatzes – offen oder beendet, jeder Wert mit seiner Änderungszeit. Formulare schicken ihn mit;
// weicht er unter der Sperre ab, hat inzwischen jemand anderes gebucht. Leer = Einsatz gibt es nicht.
func UseStamp(ctx context.Context, q Querier, use string) (string, error) {
	var s string
	err := q.QueryRow(ctx, `SELECT md5(concat_ws('|', u.id, extract(epoch FROM u.ended_at), extract(epoch FROM u.voided_at),
			(SELECT string_agg(concat_ws('=', v.unit_id, v.value, v.source, extract(epoch FROM v.noted_at), extract(epoch FROM v.updated_at)), ',' ORDER BY v.unit_id)
				FROM tooling_use_values v WHERE v.use_id = u.id)))
		FROM tooling_uses u WHERE u.id = $1::uuid`, use).Scan(&s)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return s, err
}

// lockUse sperrt den Einsatz und vergleicht den gesehenen Stand.
func lockUse(ctx context.Context, tx pgx.Tx, use, stamp string) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_uses WHERE id = $1::uuid FOR UPDATE`, use); err != nil {
		return err
	}
	now, err := UseStamp(ctx, tx, use)
	if err == nil && (now == "" || now != stamp) {
		return ErrStale
	}
	return err
}

const unitGone = "Eine Einheit wird bei dieser Art nicht mehr gezählt. Es wurde nichts gespeichert – bitte die Seite neu laden."

func sameValue(a, b *float64) bool {
	return a == nil && b == nil || a != nil && b != nil && math.Abs(*a-*b) < 0.0005
}

// source: Herkunft eines Werts. „Zähler“ nur, wenn die Person den Vorschlag übernommen und nicht mehr geändert hat.
func (u UnitState) source(v *float64, taken bool) (source, from, to string) {
	if taken && v != nil && sameValue(u.Suggest(), v) {
		return "meter", u.MeterStart, u.MeterEnd
	}
	return "hand", "", ""
}

// Later: Wurde der Stand erst nach at eingetragen? Eine Angabe auf die volle Minute steht für die ganze Minute.
func Later(noted, at time.Time) bool {
	if at.Equal(at.Truncate(time.Minute)) {
		return !noted.Before(at.Add(time.Minute))
	}
	return noted.After(at)
}

// laterValues: Liegt ein Zwischenstand nach dem Ausbau (rückdatiert), sagt er nichts über den Endstand. Dann muss die Person
// ihn angeben.
func laterValues(ctx context.Context, tx pgx.Tx, use string, at time.Time, vals Values) error {
	rows, err := tx.Query(ctx, `SELECT v.unit_id::text, v.noted_at FROM tooling_use_values v JOIN tooling_uses u ON u.id = v.use_id `+useKind+`
		JOIN tooling_kind_units ku ON ku.kind_id = k.id AND ku.unit_id = v.unit_id WHERE v.use_id = $1::uuid`, use)
	if err != nil {
		return err
	}
	type stand struct {
		Unit string
		At   time.Time
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stand])
	if err != nil {
		return err
	}
	for _, s := range list {
		if Later(s.At, at) && vals[s.Unit] == nil {
			return refuse("Der letzte Zwischenstand wurde erst nach diesem Ausbau eingetragen. Bitte die Laufleistung bis zum Ausbau angeben.")
		}
	}
	return nil
}

// endValues schreibt die Laufleistung beim Ausbau.
func endValues(ctx context.Context, tx pgx.Tx, use string, at time.Time, vals Values, taken Taken, by string) error {
	if len(vals) == 0 {
		return nil
	}
	st, err := OpenStates(ctx, tx, at, `u.id = $2::uuid`, use)
	if err != nil {
		return err
	}
	units := map[string]UnitState{}
	for _, s := range st {
		for _, u := range s.Units {
			units[u.UnitID] = u
		}
	}
	for id, v := range vals {
		u, known := units[id]
		if !known {
			if v == nil {
				continue
			}
			return refuse(unitGone)
		}
		source, from, to := u.source(v, taken[id])
		if err := putValue(ctx, tx, use, id, v, source, from, to, at, by); err != nil {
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

// NoteInput: Laufleistung eines Einsatzes nachtragen oder als Zwischenstand eintragen.
type NoteInput struct {
	UseID, Stamp, By string // Stamp: Stand, den die Person gesehen hat (UseStamp)
	Values           Values
	Taken            Taken
}

// NoteValues trägt die Laufleistung eines Einsatzes ein: ein Zwischenstand, solange er läuft, sonst ein Nachtrag.
// Unveränderte Werte behalten Herkunft und Zeitpunkt.
func NoteValues(ctx context.Context, tx pgx.Tx, in NoteInput) error {
	var ended *time.Time
	err := tx.QueryRow(ctx, `SELECT ended_at FROM tooling_uses WHERE id = $1::uuid AND voided_at IS NULL FOR UPDATE`, in.UseID).Scan(&ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuse("Diesen Einsatz gibt es nicht mehr.")
	}
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT ku.unit_id::text, v.value::float8, v.noted_at FROM tooling_uses u `+useKind+` JOIN tooling_kind_units ku ON ku.kind_id = k.id
		LEFT JOIN tooling_use_values v ON v.use_id = u.id AND v.unit_id = ku.unit_id WHERE u.id = $1::uuid`, in.UseID)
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
	now, err := UseStamp(ctx, tx, in.UseID)
	if err != nil {
		return err
	}
	if now != in.Stamp {
		for unit, v := range in.Values {
			if s, known := old[unit]; !known || !sameValue(s.v, v) {
				return ErrStale
			}
		}
		return nil // doppelt abgesendet: Genau diese Werte stehen schon da
	}
	at := time.Now()
	meters := map[string]UnitState{}
	if ended != nil {
		at = *ended
	} else if len(in.Taken) > 0 {
		st, err := OpenStates(ctx, tx, at, `u.id = $2::uuid`, in.UseID)
		if err != nil {
			return err
		}
		for _, s := range st {
			for _, u := range s.Units {
				meters[u.UnitID] = u
			}
		}
	}
	for unit, v := range in.Values {
		was, known := old[unit]
		if !known {
			return refuse(unitGone)
		}
		if sameValue(v, was.v) && (v == nil || ended == nil || was.at.Equal(*ended)) {
			continue
		}
		u, when := meters[unit], at
		source, from, to := u.source(v, in.Taken[unit])
		if source == "meter" && u.MeterEndAt != nil { // Der Zwischenstand gilt für den Zeitpunkt des Zählerstands
			when = *u.MeterEndAt
		}
		if err := putValue(ctx, tx, in.UseID, unit, v, source, from, to, when, in.By); err != nil {
			return err
		}
	}
	return nil
}

// RefreshDue rechnet die Frist in Tagen neu: Einbau plus die Tage, die seit dem letzten Schärfen noch übrig sind.
// Gewechselt wird am Arbeitstag davor (duedate). cond gilt über u, i und k, Platzhalter ab $1.
func RefreshDue(ctx context.Context, tx pgx.Tx, cond string, args ...any) error {
	rows, err := tx.Query(ctx, `WITH o AS (SELECT u.id, (u.started_at`+localDay+` + COALESCE(i.every_days, k.every_days)
				- COALESCE((SELECT SUM((x.ended_at`+localDay+` - (x.started_at`+localDay+`) FROM tooling_uses x WHERE `+sinceSharp+`), 0)::int AS due
			FROM tooling_uses u `+useKind+` WHERE `+openUse+` AND (`+cond+`))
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
	SharpKnown, Known    int      // Einsätze mit Wert (auch 0) seit dem Schärfen bzw. insgesamt
	Old                  bool     // wird bei der Art nicht mehr gezählt; frühere Werte bleiben sichtbar
}

// ItemTotals: Einheiten der Art mit der bisherigen Laufleistung des Werkzeugs (ohne den laufenden Einsatz), dazu entfernte
// Einheiten, zu denen es noch Werte gibt.
func ItemTotals(ctx context.Context, q Querier, item string) ([]UnitTotal, error) {
	rows, err := q.Query(ctx, `SELECT n.id::text, n.name, n.short, COALESCE(ku.main, false), CASE WHEN ku.unit_id IS NOT NULL THEN COALESCE(iu.every, ku.every) END::float8, iu.every::float8, iu.start_value::float8,
			COALESCE(s.sharp, 0)::float8, (COALESCE(s.total, 0) + COALESCE(iu.start_value, 0))::float8, s.sharp_missing, s.missing, s.sharp_known, s.known, ku.unit_id IS NULL
		FROM tooling_items i CROSS JOIN tooling_units n LEFT JOIN tooling_kind_units ku ON ku.kind_id = i.kind_id AND ku.unit_id = n.id
		LEFT JOIN tooling_item_units iu ON iu.item_id = i.id AND iu.unit_id = n.id
		CROSS JOIN LATERAL (SELECT SUM(w.value) FILTER (WHERE i.sharp_since IS NULL OR x.started_at >= i.sharp_since) AS sharp, SUM(w.value) AS total,
				COUNT(*) FILTER (WHERE (i.sharp_since IS NULL OR x.started_at >= i.sharp_since) AND NOT EXISTS (`+finalValue+`)) AS sharp_missing,
				COUNT(*) FILTER (WHERE NOT EXISTS (`+finalValue+`)) AS missing,
				COUNT(w.value) FILTER (WHERE i.sharp_since IS NULL OR x.started_at >= i.sharp_since) AS sharp_known, COUNT(w.value) AS known
			FROM tooling_uses x LEFT JOIN tooling_use_values w ON w.use_id = x.id AND w.unit_id = n.id
			WHERE x.item_id = i.id AND x.voided_at IS NULL AND x.ended_at IS NOT NULL) s
		WHERE i.id = $1::uuid AND (ku.unit_id IS NOT NULL OR iu.start_value IS NOT NULL OR s.known > 0)
		ORDER BY ku.unit_id IS NULL, ku.main DESC, n.sort, lower(n.name)`, item)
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
