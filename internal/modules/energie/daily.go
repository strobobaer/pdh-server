package energie

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Tagesdateien (Export „Fuhrpark“, 0.82.470): eine Datei je Ortstag, eine Zeile je Gerät und Größe. Die Werte
// kommen aus den Anlagenwerten (asset_readings), nicht aus Minutenwerten. Jeder Lauf rechnet die letzten
// dailyBackDays Tage neu und vergleicht sie mit dem, was in der Datei steht (energy_export_lines). So wirkt jeder
// Nachtrag und jedes Ungültigsetzen, gleich über welchen Weg – auch auf die folgenden Tage. Zustellung, Sperren,
// Protokoll und Aufräumen sind dieselben wie bei den Dateien der Messstellen (exporter.go).
//
// Sperrreihenfolge: Verbindung (ExportConfig.Check) → Zustand → Kennungen.

// Größen eines Geräts.
const (
	SizeHours = "hours"
	SizeKm    = "km"
	SizeFuel  = "fuel"
)

// DailySizes: Größen in Anzeigereihenfolge mit der Endung der vorgeschlagenen Kennung.
var DailySizes = []struct{ Key, Suffix, Label string }{
	{SizeHours, "-BH", "Betriebsstunden"},
	{SizeKm, "-KM", "Kilometerstand"},
	{SizeFuel, "-TANK", "Tankmenge"},
}

const (
	dailyBackDays = 31 // so viele abgeschlossene Tage zurück entstehen Dateien neu
	// MinDailyRetention: kürzere Aufbewahrung ließe das Neuerzeugen auf schon gelöschte Dateien treffen.
	MinDailyRetention = dailyBackDays + 1
	dailyEvery        = 15 * time.Minute // Takt der Neurechnung
	dayLayout         = "2006-01-02"
	dayLabel          = "02.01.2006"
)

// DailyMeter ist eine Größe eines Geräts.
type DailyMeter struct {
	InfraID, Name, Size, FieldID string
	Key                          string
	Proposed                     bool // Key ist nur ein Vorschlag und noch nicht vergeben
}

// Owner: Gerät und Größe als Schlüssel („<Anlage>|<Größe>“).
func (m DailyMeter) Owner() string { return strings.ToLower(m.InfraID) + "|" + m.Size }

// source: Gerät, Größe und Feld – daraus kommt ein Wert.
func (m DailyMeter) source() string { return m.Owner() + "|" + strings.ToLower(m.FieldID) }

// DailySource liefert die Geräte eines Exports; sie wird bei jedem Lauf neu gefragt, in dessen Transaktion q.
type DailySource func(ctx context.Context, q Querier) ([]DailyMeter, error)

// ErrConfigChanged: Die Einrichtung wurde seit dem Laden geändert – der Lauf hört auf, statt mit alter Abteilung
// oder Ablage weiterzumachen.
var ErrConfigChanged = errors.New("Die Einstellungen wurden gerade geändert. Bitte noch einmal starten.")

type exportDay struct {
	date       string // JJJJ-MM-TT
	start, end time.Time
}

// exportDayOf: der Ortstag von t, um add Tage verschoben. Auch Tage mit 23 oder 25 Stunden stimmen.
func exportDayOf(t time.Time, loc *time.Location, add int) exportDay {
	y, m, d := t.In(loc).Date()
	return exportDay{date: time.Date(y, m, d+add, 0, 0, 0, 0, time.UTC).Format(dayLayout),
		start: time.Date(y, m, d+add, 0, 0, 0, 0, loc), end: time.Date(y, m, d+add+1, 0, 0, 0, 0, loc)}
}

type dailyLine struct {
	infra, size, field, key string
	value                   float64
	gone                    bool // Gerät gelöscht: Die Zeile bleibt, wie sie ist
}

func (l dailyLine) meter() DailyMeter {
	return DailyMeter{InfraID: l.infra, Size: l.size, FieldID: l.field}
}

type dailyFile struct {
	id, name, format string
	lines            []dailyLine
}

// format: das CSV-Format als Merkmal der Datei. Ändert es sich, entstehen die Dateien neu.
func (o CSVOptions) format() string {
	return fmt.Sprintf("%s|%s|%t|%t|%s", o.TimeFormat, o.TimeBase, o.DecimalComma, o.Header, o.Encoding)
}

// dailyDue: höchstens ein Lauf je dailyEvery und Verbindung im Takt, gleich nach Mitternacht beginnend.
func (e *Exporter) dailyDue(id string) bool {
	slot := e.Store.now().Add(-e.delay()).Truncate(dailyEvery)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.daily[id].Equal(slot) {
		return false
	}
	if e.daily == nil {
		e.daily = map[string]time.Time{}
	}
	e.daily[id] = slot
	return true
}

// dayLoc: Tagesgrenzen sind immer Ortstage, auch wenn die Zeitstempel in UTC stehen.
func (o CSVOptions) dayLoc() *time.Location {
	if o.Loc != nil {
		return o.Loc
	}
	return time.Local
}

// generateDaily erzeugt fehlende und geänderte Tagesdateien in einer Transaktion unter der Sperre des Zustands.
// Ein neuer Export wartet die erste Nacht ab (Zeit, die Kennungen zu prüfen) und liefert dann alle Tage des
// Fensters, für die es Werte gibt; manual: Lauf von Hand, liefert sofort.
func (e *Exporter) generateDaily(ctx context.Context, c ExportConfig, manual bool, res *RunResult) error {
	loc := c.CSV.dayLoc()
	ref := e.Store.now().Add(-e.delay())
	today := exportDayOf(ref, loc, 0)

	tx, err := e.Store.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if c.Check != nil {
		if err := c.Check(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO energy_export_state (connection_id, last_interval_end, first_day)
		VALUES ($1::uuid, $2, $3::text::date) ON CONFLICT (connection_id) DO NOTHING`, c.ConnectionID, today.start, today.date); err != nil {
		return err
	}
	var last time.Time
	var first string
	if err := tx.QueryRow(ctx, `SELECT last_interval_end, COALESCE(first_day::text, $2::text) FROM energy_export_state
		WHERE connection_id = $1::uuid FOR UPDATE`, c.ConnectionID, today.date).Scan(&last, &first); err != nil {
		return err
	}
	meters, err := c.Daily(ctx, tx)
	if err != nil {
		return err
	}
	if first == today.date {
		if !manual {
			if _, err := assignDailyKeys(ctx, tx, meters); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		if _, err := tx.Exec(ctx, `UPDATE energy_export_state SET first_day = $2::text::date WHERE connection_id = $1::uuid`,
			c.ConnectionID, exportDayOf(ref, loc, -1).date); err != nil {
			return err
		}
	}
	var days []exportDay
	for i := dailyBackDays; i >= 1; i-- {
		days = append(days, exportDayOf(ref, loc, -i))
	}
	if next := exportDayOf(last, loc, 0); next.date < days[0].date {
		res.Notes = append(res.Notes, fmt.Sprintf("Zu lange her: Die Tage %s bis %s wurden nicht mehr nachgeholt",
			next.start.Format(dayLabel), days[0].start.AddDate(0, 0, -1).Format(dayLabel)))
	}
	files, err := dailyFiles(ctx, tx, c.ConnectionID, days[0].date)
	if err != nil {
		return err
	}
	// Auch Zeilen, deren Gerät oder Feld nicht mehr zum Export gehört, folgen einer Berichtigung.
	all, err := withFormerMeters(ctx, tx, meters, files)
	if err != nil {
		return err
	}
	values, err := dailyValues(ctx, tx, all, days)
	if err != nil {
		return err
	}
	// Die Sperre der Kennungen gilt bis zum Schreiben: Sonst könnte eine Kennung inzwischen einem anderen Gerät gehören.
	if meters, err = assignDailyKeys(ctx, tx, meters); err != nil {
		return err
	}
	for i, d := range days {
		f := files[d.date]
		var old []dailyLine
		if f != nil {
			old = f.lines
		}
		lines, changed, skipped := mergeDaily(old, meters, values[i])
		if changed == 0 && (f == nil || f.format == c.CSV.format()) {
			continue
		}
		for _, k := range skipped {
			res.Notes = append(res.Notes, fmt.Sprintf("[%s] am %s ausgelassen: Die Kennung gehört in dieser Datei schon zu einem anderen Gerät", k, d.start.Format(dayLabel)))
		}
		name, err := writeDaily(ctx, tx, c, d, f, lines)
		if err != nil {
			return err
		}
		res.Intervals++
		res.Rows += len(lines)
		res.Files = append(res.Files, name)
		switch {
		case f == nil:
		case changed == 0:
			res.Notes = append(res.Notes, name+" neu erzeugt: anderes Format")
		default:
			res.Notes = append(res.Notes, fmt.Sprintf("%s neu erzeugt: %d geänderte Zeile(n)", name, changed))
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE energy_export_state SET last_interval_end = $2
		WHERE connection_id = $1::uuid AND last_interval_end < $2`, c.ConnectionID, today.start); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// withFormerMeters ergänzt meters um Gerät, Größe und Feld aller Zeilen in files, die nicht (mehr) dazugehören.
// Zeilen gelöschter Geräte bekommen keine Quelle (field = "") und bleiben, wie sie sind.
func withFormerMeters(ctx context.Context, q Querier, meters []DailyMeter, files map[string]*dailyFile) ([]DailyMeter, error) {
	seen, former := map[string]bool{}, map[string]DailyMeter{}
	for _, m := range meters {
		seen[m.source()] = true
	}
	var ids []string
	for _, f := range files {
		for _, l := range f.lines {
			if m := l.meter(); !seen[m.source()] {
				seen[m.source()] = true
				former[m.source()] = m
				ids = append(ids, m.InfraID)
			}
		}
	}
	if len(ids) == 0 {
		return meters, nil
	}
	rows, err := q.Query(ctx, `SELECT id::text FROM infrastructure WHERE id = ANY($1::text[]::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	known, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		for i, l := range f.lines {
			if _, ok := former[l.meter().source()]; ok && !slices.Contains(known, l.infra) {
				f.lines[i].gone = true
			}
		}
	}
	out := slices.Clone(meters)
	for _, m := range former {
		if slices.Contains(known, m.InfraID) {
			out = append(out, m)
		}
	}
	return out, nil
}

// mergeDaily stellt die Zeilen eines Tages zusammen und zählt die Änderungen gegenüber old. Eine schon
// ausgegebene Zeile behält ihre Kennung. Hat das Gerät für die Größe inzwischen ein anderes Feld ohne Wert an
// diesem Tag, gilt weiter das Feld, aus dem die Zeile kam. Zeilen von Geräten, die nicht mehr zum Export gehören,
// bleiben und folgen Berichtigungen.
func mergeDaily(old []dailyLine, meters []DailyMeter, values map[string]float64) (lines []dailyLine, changed int, skipped []string) {
	rest := map[string]dailyLine{}
	for _, l := range old {
		rest[l.meter().Owner()] = l
	}
	// keep: Zeile l mit dem Wert aus ihrem Feld; ohne gültigen Wert entfällt sie.
	keep := func(l dailyLine) {
		v, ok := values[l.meter().source()]
		switch {
		case l.gone:
		case !ok:
			changed++
			return
		case l.value != v:
			l.value = v
			changed++
		}
		lines = append(lines, l)
	}
	for _, m := range meters {
		o := m.Owner()
		l, was := rest[o]
		delete(rest, o)
		v, ok := values[m.source()]
		switch {
		case !ok && was:
			keep(l)
			continue
		case !ok:
			continue
		case !was:
			if slices.ContainsFunc(old, func(x dailyLine) bool { return strings.EqualFold(x.key, m.Key) }) {
				skipped = append(skipped, m.Key)
				continue
			}
			l = dailyLine{infra: m.InfraID, size: m.Size, field: m.FieldID, key: m.Key, value: v}
			changed++
		case l.value != v:
			l.field, l.value = m.FieldID, v
			changed++
		}
		lines = append(lines, l)
	}
	for _, l := range old {
		if _, ok := rest[l.meter().Owner()]; ok {
			keep(l)
		}
	}
	return lines, changed, skipped
}

// writeDaily schreibt die Datei eines Tages (f == nil: legt sie an). Eine geänderte Datei gilt als nicht zugestellt
// und nicht abgeholt.
func writeDaily(ctx context.Context, tx pgx.Tx, c ExportConfig, d exportDay, f *dailyFile, lines []dailyLine) (string, error) {
	at := d.end.Add(-time.Minute) // 23:59: Ende dieses Tages, 00:00 zählte schon zum nächsten
	n := len(lines)
	pts, value := make([]Point, n), make([]float64, n)
	infra, size, field, key := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i, l := range lines {
		pts[i] = Point{Key: l.key, At: at, Value: l.value}
		infra[i], size[i], field[i], key[i], value[i] = l.infra, l.size, l.field, l.key, l.value
	}
	content, err := FormatRows(pts, c.CSV)
	if err != nil {
		return "", err
	}
	if c.CSV.Header {
		content = joinCSV(HeaderLine(c.CSV), content)
	}
	if content == nil {
		content = []byte{}
	}
	if f == nil {
		f = &dailyFile{}
		if f.name, err = freeName(ctx, tx, c.ConnectionID, c.Prefix+"_"+strings.ReplaceAll(d.date, "-", "")+".csv", c.CSV.TimeBase); err != nil {
			return "", err
		}
		err = tx.QueryRow(ctx, `INSERT INTO energy_export_files (connection_id, name, day, period_start, period_end, content, rows, time_base, csv_format)
			VALUES ($1::uuid, $2, $3::text::date, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
			c.ConnectionID, f.name, d.date, d.start, d.end, content, n, c.CSV.TimeBase, c.CSV.format()).Scan(&f.id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE energy_export_files SET content = $2, rows = $3, time_base = $4, csv_format = $5, version = version + 1,
			last_error = '', fetched_at = NULL, updated_at = now() WHERE id = $1::uuid`, f.id, content, n, c.CSV.TimeBase, c.CSV.format())
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM energy_export_lines WHERE file_id = $1::uuid`, f.id); err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO energy_export_lines (file_id, infrastructure_id, size, field_id, export_key, value)
		SELECT $1::uuid, x.i, x.s, x.f, x.k, x.v
		FROM unnest($2::text[]::uuid[], $3::text[], $4::text[]::uuid[], $5::text[], $6::float8[]) AS x(i, s, f, k, v)`,
		f.id, infra, size, field, key, value)
	return f.name, err
}

// dailyFiles: vorhandene Dateien ab dem Tag from samt Zeilen, nach Tag.
func dailyFiles(ctx context.Context, q Querier, connID, from string) (map[string]*dailyFile, error) {
	rows, err := q.Query(ctx, `SELECT f.id::text, f.name, f.day::text, f.csv_format, COALESCE(l.infrastructure_id::text, ''), COALESCE(l.size, ''),
			COALESCE(l.field_id::text, ''), COALESCE(l.export_key, ''), COALESCE(l.value, 0)
		FROM energy_export_files f LEFT JOIN energy_export_lines l ON l.file_id = f.id
		WHERE f.connection_id = $1::uuid AND f.day >= $2::text::date ORDER BY f.day, lower(l.export_key)`, connID, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*dailyFile{}
	for rows.Next() {
		var id, name, day, format string
		var l dailyLine
		if err := rows.Scan(&id, &name, &day, &format, &l.infra, &l.size, &l.field, &l.key, &l.value); err != nil {
			return nil, err
		}
		if out[day] == nil {
			out[day] = &dailyFile{id: id, name: name, format: format}
		}
		if l.infra != "" {
			out[day].lines = append(out[day].lines, l)
		}
	}
	return out, rows.Err()
}

// dailyValues: Werte je Tag und Quelle (DailyMeter.source). Zähler: jüngster gültiger Stand vor dem Tagesende (Reihenfolge wie
// readings.Last, also nach einem Tausch der neue Zähler), auch von einem früheren Tag. Tankmenge: Summe des Tages;
// ohne Tankung kein Wert.
func dailyValues(ctx context.Context, q Querier, meters []DailyMeter, days []exportDay) ([]map[string]float64, error) {
	out := make([]map[string]float64, len(days))
	for i := range out {
		out[i] = map[string]float64{}
	}
	if len(meters) == 0 {
		return out, nil
	}
	starts, ends := make([]time.Time, len(days)), make([]time.Time, len(days))
	for i, d := range days {
		starts[i], ends[i] = d.start, d.end
	}
	infra, field, size := make([]string, len(meters)), make([]string, len(meters)), make([]string, len(meters))
	for i, m := range meters {
		infra[i], field[i], size[i] = m.InfraID, m.FieldID, m.Size
	}
	rows, err := q.Query(ctx, `SELECT d.n::int, m.n::int, v.value
		FROM unnest($1::timestamptz[], $2::timestamptz[]) WITH ORDINALITY AS d(s, e, n)
		CROSS JOIN unnest($3::text[]::uuid[], $4::text[]::uuid[], $5::text[]) WITH ORDINALITY AS m(infra, field, size, n)
		CROSS JOIN LATERAL (SELECT CASE WHEN m.size = 'fuel' THEN
				(SELECT SUM(r.value_num) FROM asset_readings r WHERE r.infrastructure_id = m.infra AND r.field_id = m.field
					AND r.voided_at IS NULL AND r.measured_at >= d.s AND r.measured_at < d.e)
			ELSE
				(SELECT r.value_num FROM asset_readings r WHERE r.infrastructure_id = m.infra AND r.field_id = m.field
					AND r.voided_at IS NULL AND r.value_num IS NOT NULL AND r.measured_at < d.e
					ORDER BY r.measured_at DESC, r.entered_at DESC, r.id DESC LIMIT 1)
			END AS value) v
		WHERE v.value IS NOT NULL`, starts, ends, infra, field, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d, m int
		var v float64
		if err := rows.Scan(&d, &m, &v); err != nil {
			return nil, err
		}
		v = math.Round(v*1e4) / 1e4 // so genau wie die Datei: Summen in anderer Reihenfolge sind keine Änderung
		out[d-1][meters[m-1].source()] = v
	}
	return out, rows.Err()
}

// CheckDailyRetention prüft die Aufbewahrung der Tagesdateien.
func CheckDailyRetention(n int) error {
	if n < MinDailyRetention || CheckRetentionDays(n) != nil {
		return errors.New("„Aufbewahrung in Tagen“ muss zwischen 32 und 3650 liegen, damit das PDH Dateien nach einem Nachtrag neu erzeugen kann.")
	}
	return nil
}
