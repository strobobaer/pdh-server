//go:build integration

package energie

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// dailyEnv: ein Export „Fuhrpark“ mit einem Gerät; Ortszeit Europe/Berlin.
type dailyEnv struct {
	*expEnv
	t              *testing.T
	loc            *time.Location
	set            string
	km, hours, fue string
	meters         []DailyMeter
	tg             *probeTarget
}

func newDailyEnv(t *testing.T, now string) *dailyEnv {
	env := &dailyEnv{expEnv: exportEnv(t), t: t, tg: &probeTarget{}}
	var err error
	env.loc, err = time.LoadLocation("Europe/Berlin")
	must(t, err)
	env.clock(now)
	ctx := context.Background()
	must(t, env.pool.QueryRow(ctx, `INSERT INTO field_sets (name, module) VALUES ($1, 'infrastructure') RETURNING id::text`, uniq("tagesdatei")).Scan(&env.set))
	env.km, env.hours, env.fue = env.field("km"), env.field("h"), env.field("l")
	t.Cleanup(func() {
		c := context.Background()
		_, _ = env.pool.Exec(c, `DELETE FROM asset_readings WHERE field_id IN (SELECT id FROM field_defs WHERE field_set_id = $1::uuid)`, env.set)
		_, _ = env.pool.Exec(c, `DELETE FROM field_sets WHERE id = $1::uuid`, env.set)
	})
	env.meters = []DailyMeter{
		{InfraID: env.infra, Name: "Stapler Süd", Size: SizeHours, FieldID: env.hours},
		{InfraID: env.infra, Name: "Stapler Süd", Size: SizeKm, FieldID: env.km},
		{InfraID: env.infra, Name: "Stapler Süd", Size: SizeFuel, FieldID: env.fue},
	}
	env.cfg = ExportConfig{ConnectionID: env.conn, Prefix: "fuhrpark", RetentionDays: 90, Target: env.tg,
		CSV:   CSVOptions{TimeFormat: "dmy", DecimalComma: true, Encoding: "utf-8", Loc: env.loc},
		Daily: env.source}
	return env
}

func (e *dailyEnv) source(context.Context, Querier) ([]DailyMeter, error) { return e.meters, nil }

func (e *dailyEnv) field(name string) (id string) {
	e.t.Helper()
	must(e.t, e.pool.QueryRow(context.Background(), `INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1::uuid, $2, 'number') RETURNING id::text`, e.set, name).Scan(&id))
	return id
}

func (e *dailyEnv) at(s string) time.Time {
	e.t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", s, e.loc)
	must(e.t, err)
	return at
}

func (e *dailyEnv) clock(s string) { e.now = e.at(s) }

func (e *dailyEnv) read(field, at string, v float64) (id string) {
	e.t.Helper()
	must(e.t, e.pool.QueryRow(context.Background(), `INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at)
		VALUES ($1::uuid, $2::uuid, $3::float8::text, $3::float8, $4) RETURNING id::text`, e.infra, field, v, e.at(at)).Scan(&id))
	return id
}

func (e *dailyEnv) saveKeys(k map[string]string) error {
	_, err := e.s.SaveDailyKeys(context.Background(), e.source, k, "")
	return err
}

func (e *dailyEnv) void(id string) {
	e.t.Helper()
	_, err := e.pool.Exec(context.Background(), `UPDATE asset_readings SET voided_at = now() WHERE id = $1::uuid`, id)
	must(e.t, err)
}

// tick: ein Lauf im Takt, wie er jede Minute kommt.
func (e *dailyEnv) tick() RunResult {
	e.t.Helper()
	r, err := e.e.run(context.Background(), e.cfg, false)
	must(e.t, err)
	return r
}

// day: Inhalt der Datei eines Tages ohne Zeitstempel, Zeilen mit „ | “ getrennt; „-“ = keine Datei.
func (e *dailyEnv) day(d string) string {
	e.t.Helper()
	for _, f := range e.files(e.t) {
		if f.name != "fuhrpark_"+strings.ReplaceAll(d, "-", "")+".csv" {
			continue
		}
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(f.content), "\r\n") {
			if l == "" {
				continue
			}
			ts, rest, _ := strings.Cut(l, ";")
			if want := d[8:] + "." + d[5:7] + "." + d[:4] + " 23:59"; ts != want {
				e.t.Errorf("%s: Zeitstempel %q", d, ts)
			}
			out = append(out, rest)
		}
		return strings.Join(out, " | ")
	}
	return "-"
}

func (e *dailyEnv) want(d, lines string) {
	e.t.Helper()
	if got := e.day(d); got != lines {
		e.t.Errorf("%s: %q, erwartet %q", d, got, lines)
	}
}

// begin richtet den Export ein: Der erste Lauf im Takt merkt sich den Tag, noch ohne Datei.
func (e *dailyEnv) begin() {
	e.t.Helper()
	if r := e.tick(); r.Result != "nothing" || len(e.files(e.t)) != 0 {
		e.t.Fatalf("erster Lauf: %+v", r)
	}
}

func TestDailyValuesOfDay(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	e.read(e.km, "2026-06-01 12:00", 100) // letzter Stand vor dem ersten Tag
	e.read(e.hours, "2026-06-10 07:00", 10)
	e.read(e.hours, "2026-06-10 23:59", 12.5)
	e.read(e.hours, "2026-06-11 00:00", 13) // gehört zum nächsten Tag
	e.read(e.fue, "2026-06-10 09:00", 20.1)
	e.read(e.fue, "2026-06-10 18:00", 30.2)
	e.void(e.read(e.km, "2026-06-10 10:00", 9999))
	e.clock("2026-06-11 00:01")
	if r := e.tick(); r.Result != "nothing" {
		t.Errorf("vor Ablauf der Wartezeit: %+v", r)
	}
	e.clock("2026-06-11 00:03")
	if r := e.tick(); r.Result != "ok" || r.Delivered != 10 {
		t.Errorf("%+v", r)
	}
	e.want("2026-06-10", "Stapler-Sued-BH;12,5 | Stapler-Sued-KM;100 | Stapler-Sued-TANK;50,3")
	e.want("2026-06-09", "Stapler-Sued-KM;100") // vorhandene Werte des Fensters kommen mit
	e.want("2026-05-31", "-")

	// Tag ohne Eintrag: die Stände bleiben, ohne Tankung keine Zeile.
	e.clock("2026-06-12 00:03")
	e.tick()
	e.clock("2026-06-13 00:03")
	e.tick()
	e.want("2026-06-12", "Stapler-Sued-BH;13 | Stapler-Sued-KM;100")

	// Zählertausch: Der neue Zähler zählt, auch wenn er kleiner ist.
	_, err := e.pool.Exec(context.Background(), `INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, measured_at, meter_reset)
		VALUES ($1::uuid, $2::uuid, '3', 3, $3, true)`, e.infra, e.km, e.at("2026-06-13 10:00"))
	must(t, err)
	e.clock("2026-06-14 00:03")
	e.tick()
	e.want("2026-06-13", "Stapler-Sued-BH;13 | Stapler-Sued-KM;3")
}

func TestDailySummerTimeDays(t *testing.T) {
	e := newDailyEnv(t, "2026-03-28 12:00")
	e.begin()
	e.read(e.fue, "2026-03-28 23:30", 1)
	e.read(e.fue, "2026-03-29 00:10", 2) // 23-Stunden-Tag
	e.read(e.fue, "2026-03-29 23:50", 4)
	e.read(e.fue, "2026-03-30 00:10", 8)
	e.clock("2026-03-31 00:03")
	e.tick()
	e.want("2026-03-28", "Stapler-Sued-TANK;1")
	e.want("2026-03-29", "Stapler-Sued-TANK;6")
	e.want("2026-03-30", "Stapler-Sued-TANK;8")
}

func TestDailyWinterTimeDays(t *testing.T) {
	e := newDailyEnv(t, "2026-10-24 12:00")
	e.begin()
	e.read(e.fue, "2026-10-25 00:10", 1) // 25-Stunden-Tag
	e.read(e.fue, "2026-10-25 23:50", 2)
	e.read(e.fue, "2026-10-26 00:10", 4)
	e.clock("2026-10-27 00:03")
	e.tick()
	e.want("2026-10-25", "Stapler-Sued-TANK;3")
	e.want("2026-10-26", "Stapler-Sued-TANK;4")
}

// Ein Nachtrag wirkt auf alle folgenden Tage bis zum nächsten Eintrag; Ungültigsetzen nimmt ihn zurück.
func TestDailyLateEntryAndVoid(t *testing.T) {
	e := newDailyEnv(t, "2026-06-01 08:00")
	e.begin()
	e.read(e.km, "2026-06-01 09:00", 100)
	e.read(e.km, "2026-06-05 09:00", 500)
	fuel := e.read(e.fue, "2026-06-03 09:00", 40)
	e.clock("2026-06-07 00:03")
	if r := e.tick(); r.Delivered != 6 {
		t.Fatalf("%+v", r)
	}
	if r := e.tick(); r.Result != "nothing" || r.Delivered != 0 || e.tg.calls() != 6 {
		t.Errorf("ohne Änderung erneut zugestellt: %+v, %d Zustellungen", r, e.tg.calls())
	}
	late := e.read(e.km, "2026-06-02 15:00", 200)
	r := e.tick()
	if r.Delivered != 3 || strings.Join(r.Files, " ") != "fuhrpark_20260602.csv fuhrpark_20260603.csv fuhrpark_20260604.csv" {
		t.Errorf("Nachtrag: %+v", r)
	}
	e.want("2026-06-01", "Stapler-Sued-KM;100")
	e.want("2026-06-03", "Stapler-Sued-KM;200 | Stapler-Sued-TANK;40")
	e.want("2026-06-05", "Stapler-Sued-KM;500")
	if got := e.tg.content("fuhrpark_20260604.csv"); !strings.Contains(got, "KM;200") {
		t.Errorf("am Ziel: %q", got)
	}
	e.void(late)
	e.void(fuel)
	if r := e.tick(); r.Delivered != 3 {
		t.Errorf("ungültig: %+v", r)
	}
	e.want("2026-06-03", "Stapler-Sued-KM;100")
}

// Letzte Zeile weg: Die Datei bleibt, leer, und geht so noch einmal hinaus.
func TestDailyLastLineVoided(t *testing.T) {
	e := newDailyEnv(t, "2026-06-07 08:00")
	e.begin()
	one := e.read(e.fue, "2026-06-07 09:00", 5)
	e.clock("2026-06-08 00:03")
	e.tick()
	e.want("2026-06-07", "Stapler-Sued-TANK;5")
	e.void(one)
	if r := e.tick(); r.Delivered != 1 {
		t.Errorf("leer: %+v", r)
	}
	e.want("2026-06-07", "")
	if r := e.tick(); r.Result != "nothing" {
		t.Errorf("leere Datei erneut: %+v", r)
	}
}

func TestDailyLimit31Days(t *testing.T) {
	e := newDailyEnv(t, "2026-05-01 08:00")
	e.begin()
	e.read(e.km, "2026-05-01 09:00", 1)
	e.clock("2026-05-10 00:03")
	e.tick()
	e.clock("2026-06-10 00:03") // 31 Tage zurück: ab 10.05.
	e.tick()
	if n := len(e.files(t)); n != 40 { // 01.05. bis 09.06., lückenlos
		t.Errorf("%d Dateien", n)
	}
	e.read(e.km, "2026-05-02 09:00", 7)
	if r := e.tick(); len(r.Files) != 31 {
		t.Errorf("%d Dateien neu: %v", len(r.Files), r.Files)
	}
	e.want("2026-05-09", "Stapler-Sued-KM;1")
	e.want("2026-05-10", "Stapler-Sued-KM;7")

	// Länger als 31 Tage gestanden: die Lücke steht im Protokoll.
	e.clock("2026-08-01 00:03")
	if r := e.tick(); len(r.Files) != 31 || !strings.Contains(strings.Join(r.Notes, "\n"), "10.06.2026 bis 30.06.2026") {
		t.Errorf("%d Dateien, %q", len(r.Files), r.Notes)
	}
}

// Die erste Nacht liefert das ganze Fenster, soweit es Werte gibt.
func TestDailyFirstNightFillsWindow(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.read(e.km, "2026-04-01 09:00", 50)
	e.read(e.km, "2026-06-05 09:00", 80)
	e.begin()
	e.clock("2026-06-11 00:03")
	if r := e.tick(); len(r.Files) != 31 || r.Delivered != 31 {
		t.Errorf("%+v", r)
	}
	e.want("2026-05-10", "-")
	e.want("2026-05-11", "Stapler-Sued-KM;50")
	e.want("2026-06-05", "Stapler-Sued-KM;80")
	e.want("2026-06-10", "Stapler-Sued-KM;80")
}

// Von Hand gleich nach dem Einrichten: sofort, bis zum Vortag.
func TestDailyManualFirstRun(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	e.read(e.km, "2026-06-08 09:00", 5)
	r, err := e.e.Run(context.Background(), e.cfg)
	must(t, err)
	if strings.Join(r.Files, " ") != "fuhrpark_20260608.csv fuhrpark_20260609.csv" {
		t.Errorf("%+v", r)
	}
	e.read(e.km, "2026-06-09 09:00", 6)
	if r := e.tick(); strings.Join(r.Files, " ") != "fuhrpark_20260609.csv" {
		t.Errorf("Takt nach dem Lauf von Hand: %+v", r)
	}
}

// Anderes Format: Alle Dateien des Fensters entstehen neu, damit am Ziel nichts gemischt liegt.
func TestDailyFormatChange(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	e.read(e.km, "2026-06-08 09:00", 5.5)
	e.clock("2026-06-11 00:03")
	e.tick()
	for name, set := range map[string]func(){
		"UTC mit Kopfzeile": func() { e.cfg.CSV.TimeBase, e.cfg.CSV.Header = TimeBaseUTC, true },
		"Dezimalpunkt":      func() { e.cfg.CSV.DecimalComma = false },
	} {
		set()
		if r := e.tick(); len(r.Files) != 3 || r.Delivered != 3 {
			t.Errorf("%s: %+v", name, r)
		}
		if r := e.tick(); r.Result != "nothing" {
			t.Errorf("%s, noch einmal: %+v", name, r)
		}
	}
	for _, d := range []string{"08", "10"} { // Zeitstempel in UTC, der Tag bleibt der Ortstag
		if got := e.tg.content("fuhrpark_202606" + d + ".csv"); !strings.HasPrefix(got, "Zeitstempel") || !strings.Contains(got, "\r\n"+d+".06.2026 21:59;Stapler-Sued-KM;5.5") {
			t.Errorf("%s: %q", d, got)
		}
	}
}

// Die Messgröße wechselt (anderes Feld): Tage vor dem ersten Eintrag im neuen Feld behalten den alten Stand.
func TestDailyFieldReplaced(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	old := e.read(e.km, "2026-06-10 09:00", 100)
	e.clock("2026-06-12 00:03")
	e.tick()
	km2 := e.field("km neu")
	e.meters[1].FieldID = km2
	if r := e.tick(); r.Result != "nothing" {
		t.Errorf("Feldwechsel ändert alte Dateien: %+v", r)
	}
	e.read(km2, "2026-06-12 09:00", 5)
	e.clock("2026-06-13 00:03")
	e.tick()
	e.want("2026-06-10", "Stapler-Sued-KM;100")
	e.want("2026-06-11", "Stapler-Sued-KM;100")
	e.want("2026-06-12", "Stapler-Sued-KM;5")
	e.void(old)
	e.tick()
	e.want("2026-06-11", "")
	e.want("2026-06-12", "Stapler-Sued-KM;5")
}

// Gerät nicht mehr im Export: Seine Zeilen bleiben und folgen Berichtigungen; ohne Gerät bleiben sie, wie sie sind.
func TestDailyRetiredLines(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	e.read(e.km, "2026-06-10 09:00", 100)
	wrong := e.read(e.km, "2026-06-10 12:00", 150)
	e.clock("2026-06-11 00:03")
	e.tick()
	e.meters = nil
	if r := e.tick(); r.Result != "nothing" {
		t.Errorf("%+v", r)
	}
	e.void(wrong)
	e.tick()
	e.want("2026-06-10", "Stapler-Sued-KM;100")
	_, err := e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, e.infra)
	must(t, err)
	if r := e.tick(); r.Result != "nothing" {
		t.Errorf("gelöschtes Gerät: %+v", r)
	}
	e.want("2026-06-10", "Stapler-Sued-KM;100")
	e.cfg.CSV.Header = true // die Datei entsteht neu, die Zeile bleibt
	if r := e.tick(); r.Result == "nothing" || r.Result == "error" {
		t.Errorf("neues Format bei gelöschtem Gerät: %+v", r)
	}
	if got := e.tg.content("fuhrpark_20260610.csv"); !strings.HasPrefix(got, "Zeitstempel") || !strings.Contains(got, "KM;100") {
		t.Errorf("neues Format bei gelöschtem Gerät: %q", got)
	}
}

func TestDailyZeroFuel(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	e.read(e.fue, "2026-06-10 09:00", 0)
	e.read(e.fue, "2026-06-10 10:00", 0.00001)
	e.clock("2026-06-11 00:03")
	e.tick()
	e.want("2026-06-10", "Stapler-Sued-TANK;0")
}

// Der Takt rechnet nur alle 15 Minuten neu, auch wenn das Ziel nicht erreichbar ist; von Hand geht es sofort.
func TestDailyPassRhythm(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	ctx := context.Background()
	e.begin()
	e.read(e.km, "2026-06-10 09:00", 1)
	pass := func(at string, calls int) {
		t.Helper()
		e.clock(at)
		_ = e.e.Pass(ctx)
		if n := e.tg.calls(); n != calls {
			t.Errorf("%s: %d Zustellungen, erwartet %d", at, n, calls)
		}
	}
	pass("2026-06-11 00:03", 1)
	e.read(e.km, "2026-06-10 10:00", 2)
	pass("2026-06-11 00:04", 1)
	pass("2026-06-11 00:18", 2)
	e.tg.put = func(context.Context, string) error { return errors.New("Ziel nicht erreichbar") }
	e.read(e.km, "2026-06-10 11:00", 3)
	pass("2026-06-11 00:33", 3)
	pass("2026-06-11 00:34", 3)
	if _, err := e.e.Run(ctx, e.cfg); err == nil || e.tg.calls() != 4 {
		t.Errorf("von Hand: %v, %d Zustellungen", err, e.tg.calls())
	}
}

// Während ein Lauf wartet, wandert die Kennung zu einem anderen Gerät: Der Lauf schreibt mit der neuen.
func TestDailyKeysReadUnderLock(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	ctx := context.Background()
	e.begin()
	e.read(e.km, "2026-06-10 09:00", 5)
	e.read(e.hours, "2026-06-10 09:00", 7)
	e.clock("2026-06-11 00:03")
	tx, err := e.pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SELECT 1 FROM energy_export_state WHERE connection_id = $1::uuid FOR UPDATE`, e.conn)
	must(t, err)
	done := make(chan error, 1)
	go func() { _, err := e.e.run(ctx, e.cfg, false); done <- err }()
	for i := 0; ; i++ {
		var n int
		must(t, e.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%energy_export_state%'`).Scan(&n))
		if n > 0 {
			break
		}
		if i > 200 {
			t.Fatal("Lauf wartet nicht auf die Sperre")
		}
		time.Sleep(20 * time.Millisecond)
	}
	must(t, e.saveKeys(map[string]string{e.meters[0].Owner(): "Stapler-Sued-KM", e.meters[1].Owner(): "Stapler-Sued-BH"}))
	must(t, tx.Commit(ctx))
	must(t, <-done)
	e.want("2026-06-10", "Stapler-Sued-BH;5 | Stapler-Sued-KM;7")
}

// Rollentausch: Bei A fällt das Ziel aus, B stellt zu; danach geht nichts doppelt hinaus.
func TestDailyRoleChange(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	e.begin()
	e.read(e.km, "2026-06-10 09:00", 5)
	e.clock("2026-06-11 00:03")
	ctx := context.Background()
	a := &probeTarget{put: func(context.Context, string) error { return errors.New("Ziel nicht erreichbar") }}
	e.cfg.Target = a
	if _, err := e.e.run(ctx, e.cfg, false); err == nil {
		t.Fatal("Fehler erwartet")
	}
	standby := &Exporter{Store: e.s, Skip: func() bool { return true }}
	if _, err := standby.Run(ctx, e.cfg); !errors.Is(err, ErrStandby) {
		t.Errorf("Bereitschaft: %v", err)
	}
	b := &Exporter{Store: e.s}
	cfgB := e.cfg
	cfgB.Target = e.tg
	r, err := b.run(ctx, cfgB, false)
	must(t, err)
	if r.Delivered != 1 || e.tg.calls() != 1 {
		t.Errorf("B: %+v, %d", r, e.tg.calls())
	}
	n := a.calls()
	r, err = e.e.run(ctx, e.cfg, false)
	must(t, err)
	if r.Delivered != 0 || a.calls() != n || len(e.files(t)) != 1 {
		t.Errorf("A danach: %+v", r)
	}

	// Ein Server mit nur lesbarer Datenbank (Spiegel) stellt nichts zu.
	e.read(e.km, "2026-06-10 10:00", 6)
	pc, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	must(t, err)
	pc.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	ro, err := pgxpool.NewWithConfig(ctx, pc)
	must(t, err)
	defer ro.Close()
	st := NewStore(ro)
	st.Now = e.s.Now
	if _, err := (&Exporter{Store: st}).run(ctx, cfgB, false); err == nil || e.tg.calls() != 1 {
		t.Errorf("Spiegel: err=%v, %d Zustellungen", err, e.tg.calls())
	}
	r, err = b.run(ctx, cfgB, false)
	must(t, err)
	if r.Delivered != 1 || !strings.Contains(e.tg.content("fuhrpark_20260610.csv"), "KM;6") {
		t.Errorf("nach dem Tausch: %+v", r)
	}
}

// Ändert jemand die Einrichtung während der Zustellung, geht mit der alten nichts mehr hinaus.
func TestDailyStopsOnConfigChange(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	ctx := context.Background()
	e.begin()
	e.read(e.km, "2026-06-08 09:00", 5)
	e.clock("2026-06-11 00:03")
	changed := false
	e.cfg.Check = func(context.Context, Querier) error {
		if changed {
			return ErrConfigChanged
		}
		return nil
	}
	e.tg.put = func(context.Context, string) error { changed = true; return nil }
	if r := e.tick(); r.Result != "nothing" || e.tg.calls() != 1 {
		t.Errorf("Zustellung nach der Änderung: %+v, %d", r, e.tg.calls())
	}
	n := len(e.files(t))
	e.read(e.km, "2026-06-01 09:00", 4)
	if _, err := e.e.Run(ctx, e.cfg); !errors.Is(err, ErrConfigChanged) || len(e.files(t)) != n || e.tg.calls() != 1 {
		t.Errorf("Lauf mit alten Einstellungen: %v", err)
	}
	var runs int
	must(t, e.pool.QueryRow(ctx, `SELECT count(*) FROM energy_export_runs WHERE connection_id = $1::uuid`, e.conn).Scan(&runs))
	if runs != 1 { // nur der von Hand
		t.Errorf("%d Läufe im Protokoll", runs)
	}
}

func TestDailyKeysStable(t *testing.T) {
	e := newDailyEnv(t, "2026-06-10 08:00")
	ctx := context.Background()
	e.begin() // vergibt die Kennungen
	e.read(e.km, "2026-06-10 09:00", 5)
	for i := range e.meters {
		e.meters[i].Name = "Umbenannt"
	}
	e.clock("2026-06-11 00:03")
	e.tick()
	e.want("2026-06-10", "Stapler-Sued-KM;5")

	hours, km, fuel := e.meters[0].Owner(), e.meters[1].Owner(), e.meters[2].Owner()
	saveKeys := e.saveKeys
	must(t, saveKeys(map[string]string{km: "KM-neu"}))
	e.clock("2026-06-12 00:03")
	if r := e.tick(); len(r.Files) != 1 {
		t.Errorf("Kennung ändern erzeugt alte Dateien neu: %v", r.Files)
	}
	e.want("2026-06-10", "Stapler-Sued-KM;5")
	e.want("2026-06-11", "KM-neu;5")

	var ke *DailyKeyError
	for name, k := range map[string]map[string]string{
		"vergeben":       {hours: "km-NEU"},
		"in alter Datei": {hours: "stapler-sued-km"},
		"ungültig":       {hours: "a;b"},
		"leer":           {hours: " "},
		"Formel =":       {hours: "=1+1"},
		"Formel +":       {hours: "+BH"},
		"Formel -":       {hours: " -BH"},
		"Formel @":       {hours: "@BH"},
		"fremd":          {"00000000-0000-0000-0000-000000000001|km": "x"},
		"doppelt":        {hours: "Gleich", fuel: "gleich"},
	} {
		if err := saveKeys(k); !errors.As(err, &ke) {
			t.Errorf("%s: %v", name, err)
		}
	}
	must(t, saveKeys(map[string]string{hours: "Stapler-Sued-TANK", fuel: "Stapler-Sued-BH"})) // Tausch

	m := &Meter{Key: "KM-NEU", Name: "x", InfraID: e.infra, Kind: KindCounter, Active: true}
	if _, err := e.s.Save(ctx, m, ""); !errors.Is(err, ErrKeyTaken) {
		t.Errorf("Messstelle mit Kennung eines Geräts: %v", err)
	}
	mk := uniq("MESS")
	save(t, e.s, &Meter{Key: mk, Name: "y", InfraID: e.infra})
	if err := saveKeys(map[string]string{hours: strings.ToLower(mk)}); !errors.As(err, &ke) {
		t.Errorf("Kennung einer Messstelle: %v", err)
	}

	// Gerät gehört nicht mehr dazu: seine Zeilen bleiben in den alten Dateien.
	e.meters = nil
	if r := e.tick(); r.Result != "nothing" {
		t.Errorf("%+v", r)
	}
	e.want("2026-06-11", "KM-neu;5")
}
