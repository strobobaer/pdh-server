package archive

import (
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/database"
)

// copyMigrationsUpTo kopiert die Migrationen bis einschließlich maxVersion.
func copyMigrationsUpTo(t *testing.T, dst string, maxVersion int) {
	t.Helper()
	src := filepath.Join("..", "..", "..", "migrations")
	entries, err := os.ReadDir(src)
	must(t, err)
	for _, e := range entries {
		name := e.Name()
		num, _, _ := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		if !strings.HasSuffix(name, ".up.sql") || err != nil || v > maxVersion {
			continue
		}
		in, err := os.Open(filepath.Join(src, name))
		must(t, err)
		out, err := os.Create(filepath.Join(dst, name))
		must(t, err)
		_, err = io.Copy(out, in)
		must(t, err)
		in.Close()
		must(t, out.Close())
	}
}

// Migration 251 auf dem Stand von 0.82.103: die Lage vom 03.12.2026 (importierte, längst
// beendete Vorgänge im Archiv) und alles, was nicht angefasst werden darf.
func TestClosedSeenMigration(t *testing.T) {
	admin := testPool(t)
	ctx := context.Background()
	dbName := "pdh_mig_arch_" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	_, err := admin.Exec(ctx, "CREATE DATABASE "+dbName)
	must(t, err)
	u, err := url.Parse(os.Getenv("PDH_TEST_DSN"))
	must(t, err)
	u.Path = "/" + dbName
	pool, err := pgxpool.New(ctx, u.String())
	must(t, err)
	defer func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	}()
	dir := t.TempDir()
	copyMigrationsUpTo(t, dir, 250)
	must(t, database.RunMigrations(ctx, pool, dir))

	now := time.Now().Truncate(time.Microsecond)
	day := func(n float64) time.Time { return now.Add(-time.Duration(n * 24 * float64(time.Hour))) }
	var person, infra, profile string
	must(t, pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name)
		VALUES ('maier', 'maier@x', 'x', 'Max', 'Maier') RETURNING id::text`).Scan(&person))
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Presse', 'plant') RETURNING id::text`).Scan(&infra))
	var conn string
	must(t, pool.QueryRow(ctx, `INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mssql', 'Fremd') RETURNING id::text`).Scan(&conn))
	must(t, pool.QueryRow(ctx, `INSERT INTO sync_profiles (name, connection_id, target_type, source_schema, source_table, key_columns, change_kind, notify_from)
		VALUES ('P', $1::uuid, 'ticket', 'dbo', 'M', ARRAY['Nr'], 'none', $2) RETURNING id::text`, conn, day(30)).Scan(&profile))
	_, err = pool.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ('archive_days_ticket', '10'), ('archive_days_fault', '0')
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`)
	must(t, err)

	type hist struct {
		action, field, newV, msg string
		by                       string
		days                     float64
	}
	origin := func(days float64) hist {
		return hist{"sync_origin", "", "", "x|[\"1\"]|Aus P, Nummer 1", systemUser, days}
	}
	auto := hist{"archive", "archived_at", "x", HistoryMessage, systemUser, 1}
	type rec struct {
		name, kind  string
		open        bool
		archived    float64 // Tage her; 0 = nicht archiviert
		archivedBy  string
		resolution  string
		ended       float64 // Ende, Tage her (0 = 150)
		created     float64 // created_at (Fremddatum), nur Stillstand der Störmeldung anders
		hist        []hist
		faultHist   []hist // Stillstand einer Störmeldung: Verlauf der Störmeldung
		withFault   bool
		seen        string // sync_links.seen_values; "-" = keine Verknüpfung (Profil gelöscht)
		wantBack    bool
		wantSeen    float64 // Tage her; 0 = leer
		id, faultID string
	}
	recs := []*rec{
		{name: "Import vor 5 Tagen, Nachtlauf gestern", kind: "ticket", archived: 1, archivedBy: systemUser,
			hist: []hist{origin(5), auto}, wantBack: true, wantSeen: 5},
		{name: "Enddatum vom rückwirkenden Anwenden", kind: "ticket", archived: 1, archivedBy: systemUser,
			hist:     []hist{origin(40), {"sync", "status", "resolved", "", systemUser, 2}, {"sync", "closed_at", "2026-01-01T00:00:00Z", "", systemUser, 2}, auto},
			wantBack: true, wantSeen: 2},
		{name: "abgelehntes Ende zählt nicht", kind: "ticket", archived: 1, archivedBy: systemUser,
			hist:     []hist{origin(40), {"sync", "closed_at", "2026-01-01T00:00:00Z", "Beendet am nicht übernommen: liegt nicht nach dem Beginn", systemUser, 2}, auto},
			wantSeen: 40},
		{name: "Import vor 20 Tagen", kind: "ticket", archived: 1, archivedBy: systemUser, hist: []hist{origin(20), auto}, wantSeen: 20},
		{name: "von Hand archiviert (archived_by)", kind: "ticket", archived: 1, archivedBy: "person", hist: []hist{origin(5)}, wantSeen: 5},
		{name: "von Hand archiviert (Verlauf)", kind: "ticket", archived: 1, archivedBy: systemUser,
			hist: []hist{origin(5), {"archive", "archived_at", "x", "Datensatz archiviert", "person", 1}}, wantSeen: 5},
		{name: "im Leitstand verworfen", kind: "ticket", archived: 1, archivedBy: systemUser, resolution: "Verworfen: doppelt",
			hist: []hist{origin(5)}, wantSeen: 5},
		{name: "vor 0.82.102 beim Abschluss archiviert", kind: "ticket", archived: 4, archivedBy: systemUser,
			hist: []hist{origin(4)}, wantBack: true, wantSeen: 4},
		{name: "ohne archived_by, vom Abgleich erledigt", kind: "ticket", archived: 4,
			hist: []hist{origin(30), {"resolved", "status", "resolved", "Ticket gelöst und archiviert", systemUser, 4}}, wantBack: true, wantSeen: 4},
		{name: "ohne archived_by, von Person erledigt", kind: "ticket", archived: 4,
			hist: []hist{origin(30), {"status", "status", "closed", "Status geändert", "person", 4}}, wantSeen: 4},
		{name: "kein Import, im Archiv", kind: "ticket", archived: 1, archivedBy: systemUser, hist: []hist{auto}},
		{name: "kein Import, erledigt", kind: "ticket"},
		{name: "Import erledigt, nicht im Archiv", kind: "ticket", hist: []hist{origin(6)}, wantSeen: 6},
		{name: "Import offen", kind: "ticket", open: true, hist: []hist{origin(6)}},
		// Historie: vor dem Stichtag (30 Tage) beendet und im Fremdsystem erledigt.
		{name: "Historie, Status erledigt", kind: "ticket", archived: 1, archivedBy: systemUser, seen: `{"status":"resolved","closed_at":"2026-01-01T00:00:00Z"}`,
			hist: []hist{origin(5), {"sync", "closed_at", "2026-01-01T00:00:00Z", "", systemUser, 2}, auto}, wantSeen: 2},
		{name: "Historie, ohne Status", kind: "ticket", archived: 1, archivedBy: systemUser, seen: `{"closed_at":"2026-01-01T00:00:00Z"}`,
			hist: []hist{origin(5), auto}, wantSeen: 5},
		{name: "Beendet am gewinnt gegen den Status", kind: "ticket", archived: 1, archivedBy: systemUser, seen: `{"status":"open","closed_at":"2026-01-01T00:00:00Z"}`,
			hist: []hist{origin(5), auto}, wantSeen: 5},
		{name: "im Fremdsystem offen", kind: "ticket", archived: 1, archivedBy: systemUser, seen: `{"status":"open","closed_at":""}`,
			hist: []hist{origin(5), {"sync", "status", "resolved", "", systemUser, 2}, {"sync", "closed_at", "2026-01-01T00:00:00Z", "", systemUser, 2}, auto}, wantBack: true, wantSeen: 2},
		{name: "erledigt ab dem Stichtag", kind: "ticket", ended: 20, archived: 1, archivedBy: systemUser, seen: `{"status":"resolved"}`,
			hist: []hist{origin(5), auto}, wantBack: true, wantSeen: 5},
		{name: "Profil gelöscht, vor der Übernahme beendet", kind: "ticket", archived: 1, archivedBy: systemUser, seen: "-",
			hist: []hist{origin(5), auto}, wantSeen: 5},
		{name: "Historie auch bei Frist 0", kind: "fault", archived: 100, archivedBy: systemUser, seen: `{"status":"resolved"}`,
			hist: []hist{origin(200)}, wantSeen: 200},
		{name: "Rüstzeit, Historie", kind: "setup", archived: 1, archivedBy: systemUser, seen: `{"status":"open","closed_at":"2026-01-01T00:00:00Z"}`,
			hist: []hist{origin(3), auto}, wantSeen: 3},
		{name: "Stillstand zur Störmeldung, von Hand archiviert (Verlauf)", kind: "downtime", withFault: true, ended: 20, seen: `{"downtime_end":"x"}`, created: 3,
			archived: 1, archivedBy: systemUser, hist: []hist{{"archive", "archived_at", "x", "Datensatz archiviert", "person", 1}}, wantSeen: 3},
		// Das Ende im Fremdsystem zählt, nicht ein im PDH berichtigtes (hier 150 bzw. 20 Tage her).
		{name: "Ende im PDH berichtigt, im Fremdsystem nach dem Stichtag", kind: "ticket", archived: 1, archivedBy: systemUser,
			seen: `{"closed_at":"` + day(20).UTC().Format("2006-01-02T15:04:05Z") + `"}`, hist: []hist{origin(5), auto}, wantBack: true, wantSeen: 5},
		{name: "Ende im PDH berichtigt, im Fremdsystem vor dem Stichtag", kind: "ticket", ended: 20, archived: 1, archivedBy: systemUser,
			seen: `{"closed_at":"` + day(40).UTC().Format("2006-01-02T15:04:05Z") + `"}`, hist: []hist{origin(5), auto}, wantSeen: 5},
		{name: "Stillstand zur Störmeldung, Historie", kind: "downtime", withFault: true, created: 3, archived: 1, archivedBy: systemUser,
			seen: `{"downtime_end":"2026-01-01T00:00:00Z"}`, hist: []hist{auto}, wantSeen: 3},
		{name: "Frist 0: alle zurück", kind: "fault", archived: 100, archivedBy: systemUser, hist: []hist{origin(200)}, wantBack: true, wantSeen: 200},
		{name: "Frist 0: von Hand bleibt", kind: "fault", archived: 100, archivedBy: "person", hist: []hist{origin(200)}, wantSeen: 200},
		{name: "Rüstzeit, Vorgabe 10 Tage", kind: "setup", archived: 1, archivedBy: systemUser,
			hist: []hist{origin(3), auto}, wantBack: true, wantSeen: 3},
		{name: "Rüstzeit, Ende erst beim Umwandeln", kind: "setup", archived: 1, archivedBy: systemUser,
			hist: []hist{origin(30), {"moved", "kind", "setup", "Aus Ticket umgestellt", systemUser, 2}, auto}, wantBack: true, wantSeen: 2},
		{name: "Stillstand eigener Import, alt", kind: "downtime", archived: 1, archivedBy: systemUser,
			hist: []hist{origin(30), auto}, wantSeen: 30},
		{name: "Stillstand zur Störmeldung, ab dem Stichtag", kind: "downtime", withFault: true, ended: 20, seen: `{"downtime_end":"x"}`, created: 3, archived: 1, archivedBy: systemUser,
			hist: []hist{auto}, wantBack: true, wantSeen: 3},
		{name: "Stillstand zur Störmeldung, Ende später", kind: "downtime", withFault: true, ended: 20, seen: `{"downtime_end":"x"}`, created: 30, archived: 1, archivedBy: systemUser,
			hist: []hist{auto}, faultHist: []hist{{"sync", "downtime_end", "2026-01-01T00:00:00Z", "", systemUser, 2}}, wantBack: true, wantSeen: 2},
	}
	uid := func(v string) any {
		switch v {
		case "":
			return nil
		case "person":
			return person
		}
		return v
	}
	oldEnd, oldStart := day(150), day(151)
	addHist := func(ref, id string, hs []hist) {
		t.Helper()
		for _, h := range hs {
			_, err := pool.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message, created_by, created_at)
				VALUES ($1, $2::uuid, $3, NULLIF($4, ''), $5, $6, $7::uuid, $8)`, ref, id, h.action, h.field, h.newV, h.msg, uid(h.by), day(h.days))
			must(t, err)
		}
	}
	for i, r := range recs {
		var archivedAt any
		if r.archived > 0 {
			archivedAt = day(r.archived)
		}
		status, end := "resolved", any(oldEnd)
		if r.ended > 0 {
			end = day(r.ended)
		}
		if r.open {
			status, end = "open", nil
		}
		// Die Störmeldung zum Stillstand ist selbst kein Import dieses Tests.
		switch r.kind {
		case "ticket":
			err = pool.QueryRow(ctx, `INSERT INTO tickets (title, status, infrastructure_id, created_by, created_at, resolved_at, updated_at, archived_at, archived_by, resolution)
				VALUES ($1, $2::ticket_status, $3::uuid, $4::uuid, $5, $6, $5, $7, $8::uuid, NULLIF($9, '')) RETURNING id::text`,
				r.name, status, infra, systemUser, oldStart, end, archivedAt, uid(r.archivedBy), r.resolution).Scan(&r.id)
		case "fault":
			err = pool.QueryRow(ctx, `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, created_at, detected_at, resolved_at, updated_at, archived_at, archived_by)
				VALUES ($1, 'x', 'medium', 'resolved', $2::uuid, $3::uuid, $4, $4, $5, $4, $6, $7::uuid) RETURNING id::text`,
				r.name, infra, systemUser, oldStart, oldEnd, archivedAt, uid(r.archivedBy)).Scan(&r.id)
		case "setup":
			err = pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, created_at, updated_at, archived_at, archived_by)
				VALUES ($1::uuid, $2, $3, (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'sync', 'done', 120, 15, $4::uuid, $2, $2, $5, $6::uuid) RETURNING id::text`,
				infra, oldStart, oldEnd, systemUser, archivedAt, uid(r.archivedBy)).Scan(&r.id)
		case "downtime":
			created := oldStart
			var fault any
			if r.withFault {
				must(t, pool.QueryRow(ctx, `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
					VALUES ('Störung', 'x', 'medium', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, infra, systemUser).Scan(&r.faultID))
				fault, created = r.faultID, day(r.created)
				addHist("fault", r.faultID, r.faultHist)
			}
			err = pool.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by, created_at, archived_at, archived_by, fault_id)
				VALUES ($1::uuid, $2, $3, 'sync', $4::uuid, $5, $6, $7::uuid, $8::uuid) RETURNING id::text`,
				infra, oldStart, end, systemUser, created, archivedAt, uid(r.archivedBy), fault).Scan(&r.id)
		}
		must(t, err)
		addHist(Kinds[r.kind].HistoryRef, r.id, r.hist)
		if r.seen == "-" {
			continue
		}
		// Der Stillstand einer Störmeldung hängt an deren Verknüpfung.
		ref, id, seen := r.kind, r.id, r.seen
		if r.withFault {
			ref, id = "fault", r.faultID
		}
		if seen == "" {
			seen = `{"status":"open"}`
		}
		_, err = pool.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id, seen_values) VALUES ($1::uuid, $2, $3, $4::uuid, $5::jsonb)`,
			profile, `["`+strconv.Itoa(i)+`"]`, ref, id, seen)
		must(t, err)
	}
	// Verknüpfungen mit falscher Art: der Herkunftseintrag sagt, was der Datensatz ist.
	type badLink struct{ key, table, hist, want, id string }
	bad := []*badLink{{key: `["13164"]`, table: "downtimes", hist: "downtime", want: "downtime"}, {key: `["13180"]`, table: "setup_times", hist: "setup", want: "clean"}}
	for _, b := range bad {
		if b.want == "downtime" {
			err = pool.QueryRow(ctx, `INSERT INTO downtimes (infrastructure_id, started_at, origin, created_by) VALUES ($1::uuid, now(), 'sync', $2::uuid) RETURNING id::text`,
				infra, systemUser).Scan(&b.id)
		} else {
			err = pool.QueryRow(ctx, `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, kind)
				VALUES ($1::uuid, now(), (SELECT id FROM setup_reasons WHERE key = 'clean_default'), 'sync', 'running', 120, 15, $2::uuid, 'clean') RETURNING id::text`,
				infra, systemUser).Scan(&b.id)
		}
		must(t, err)
		addHist(b.hist, b.id, []hist{{"sync_origin", "", "", profile + "|" + b.key + "|Aus P", systemUser, 3}})
		_, err = pool.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id, seen_mark, last_error)
			VALUES ($1::uuid, $2, 'fault', $3::uuid, 'm', 'Datensatz im PDH nicht mehr vorhanden')`, profile, b.key, b.id)
		must(t, err)
	}
	_, err = pool.Exec(ctx, `TRUNCATE record_change_queue`)
	must(t, err)

	copyMigrationsUpTo(t, dir, 251)
	must(t, database.RunMigrations(ctx, pool, dir))

	check := func(phase string) {
		t.Helper()
		for _, r := range recs {
			k := Kinds[r.kind]
			upd := "updated_at"
			if r.kind == "downtime" {
				upd = "NULL::timestamptz"
			}
			var archived, seen, unarchived, updated *time.Time
			var by *string
			must(t, pool.QueryRow(ctx, `SELECT archived_at, archived_by::text, closed_seen_at, unarchived_at, `+upd+` FROM `+k.Table+` WHERE id = $1::uuid`, r.id).
				Scan(&archived, &by, &seen, &unarchived, &updated))
			if back := r.archived > 0 && archived == nil; back != r.wantBack {
				t.Errorf("%s: %s: zurück = %v, erwartet %v", phase, r.name, back, r.wantBack)
			}
			if r.wantBack && by != nil {
				t.Errorf("%s: %s: archived_by noch gesetzt", phase, r.name)
			}
			if (seen != nil) != (r.wantSeen > 0) || seen != nil && !seen.Equal(day(r.wantSeen)) {
				t.Errorf("%s: %s: closed_seen_at = %v, erwartet vor %v Tagen", phase, r.name, seen, r.wantSeen)
			}
			if unarchived != nil {
				t.Errorf("%s: %s: unarchived_at gesetzt", phase, r.name)
			}
			if updated != nil && !updated.Equal(oldStart) {
				t.Errorf("%s: %s: updated_at geändert", phase, r.name)
			}
			var notes int
			must(t, pool.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND action = 'unarchive'`, k.HistoryRef, r.id).Scan(&notes))
			if want := map[bool]int{true: 1, false: 0}[r.wantBack]; notes != want {
				t.Errorf("%s: %s: %d Verlaufseinträge, erwartet %d", phase, r.name, notes, want)
			}
		}
		for _, q := range []string{"record_change_queue", "sync_outbox"} {
			var n int
			must(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+q).Scan(&n))
			if n != 0 {
				t.Errorf("%s: %d Einträge in %s", phase, n, q)
			}
		}
	}
	check("Migration")
	for _, b := range bad {
		var kind, mark, lastErr string
		must(t, pool.QueryRow(ctx, `SELECT ref_type, seen_mark, last_error FROM sync_links WHERE profile_id = $1::uuid AND foreign_key = $2`, profile, b.key).
			Scan(&kind, &mark, &lastErr))
		if kind != b.want || mark != "" || lastErr != "Übernahme unterbrochen" {
			t.Errorf("Verknüpfung %s: Art %s (erwartet %s), Marke %q, Fehler %q", b.key, kind, b.want, mark, lastErr)
		}
	}
	if n := 0; pool.QueryRow(ctx, `SELECT count(*) FROM sync_links WHERE ref_type = 'fault' AND seen_mark = 'm'`).Scan(&n) != nil || n != 0 {
		t.Errorf("%d Verknüpfungen nicht richtiggestellt", n)
	}

	// Wiederholbar: noch einmal ausgeführt ändert sich nichts.
	sql, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "251_archive_closed_seen.up.sql"))
	must(t, err)
	tx, err := pool.Begin(ctx)
	must(t, err)
	_, err = tx.Exec(ctx, string(sql))
	must(t, err)
	must(t, tx.Commit(ctx))
	check("noch einmal")

	// Was zurückkam, archiviert der nächste Nachtlauf nicht wieder – nur die Tickets und
	// Rüstzeiten, deren Frist um ist.
	for kind, days := range map[string]int{"ticket": 10, "setup": 10, "downtime": 10} {
		tx, err := pool.Begin(ctx)
		must(t, err)
		_, err = Due(ctx, tx, kind, days, time.Now(), systemUser)
		must(t, err)
		for _, r := range recs {
			if r.kind != kind || !r.wantBack {
				continue
			}
			if a, err := Archived(ctx, tx, kind, r.id); err != nil || a {
				t.Errorf("%s: vom nächsten Nachtlauf wieder archiviert (%v)", r.name, err)
			}
		}
		must(t, tx.Rollback(ctx))
	}
}
