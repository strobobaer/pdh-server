//go:build integration

package maintenance

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/pkg/database"
)

// migNumber liest die Nummer der Migration mit diesem Namensteil aus dem
// Dateinamen in migrations/ (z. B. "maintenance_steps_stable" → 260). So bleibt
// der Test richtig, wenn die Nummer beim Merge noch einmal wechselt.
func migNumber(t *testing.T, suffix string) int {
	t.Helper()
	src := filepath.Join("..", "..", "..", "migrations")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, "_"+suffix+".up.sql") {
			continue
		}
		prefix, _, _ := strings.Cut(name, "_")
		v := 0
		for _, c := range prefix {
			if c < '0' || c > '9' {
				t.Fatalf("Migration %s: Nummer nicht lesbar", name)
			}
			v = v*10 + int(c-'0')
		}
		return v
	}
	t.Fatalf("Migration *_%s.up.sql fehlt", suffix)
	return 0
}

// Doppelte Prüfpunkte (zwei Geräte haben gleichzeitig geöffnet) werden beim
// Einspielen zusammengeführt: Es bleibt der Punkt mit Wert, sonst der mit Foto,
// sonst der zuletzt erfasste, sonst der älteste. Fotos und Merker der
// entfernten Punkte hängen danach am verbleibenden, ein nicht übernommener Wert
// steht im Verlauf. Danach verhindern zwei eindeutige Indizes neue Doppel.
// Punkte ohne Vorlagenpunkt und Punkte verschiedener Stationen eines Rundgangs
// sind keine Doppel und bleiben.
func TestMigrationStepsStable(t *testing.T) {
	admin := testPool(t)
	ctx := context.Background()
	must := mustT(t)
	mig := migNumber(t, "maintenance_steps_stable")

	dbName := "pdh_mig_steps_" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	_, err := admin.Exec(ctx, "CREATE DATABASE "+dbName)
	must(err)
	u, _ := url.Parse(os.Getenv("PDH_TEST_DSN"))
	u.Path = "/" + dbName
	pool, err := pgxpool.New(ctx, u.String())
	must(err)
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	})

	dir := t.TempDir()
	copyMigrations(t, dir, mig-1)
	must(database.RunMigrations(ctx, pool, dir))

	id := func(q string, args ...interface{}) string {
		t.Helper()
		var v string
		must(pool.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	count := func(q string, args ...interface{}) int {
		t.Helper()
		var n int
		must(pool.QueryRow(ctx, q, args...).Scan(&n))
		return n
	}

	// ── Stammdaten ──
	user := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ('doppel', 'doppel@x', 'x', 'Doris', 'Doppel', '', '') RETURNING id::text`)
	plant := id(`INSERT INTO infrastructure (name, type) VALUES ('Halle', 'building') RETURNING id::text`)
	st1 := id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Presse', 'device', $1::uuid) RETURNING id::text`, plant)
	st2 := id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Säge', 'device', $1::uuid) RETURNING id::text`, plant)
	st3 := id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Kran', 'device', $1::uuid) RETURNING id::text`, plant)
	plan := id(`INSERT INTO maintenance_plans (name, infrastructure_id, created_by, is_round)
		VALUES ('Rundgang', $1::uuid, $2::uuid, true) RETURNING id::text`, plant, user)
	tpl := id(`INSERT INTO maintenance_checklist_templates (name, created_by) VALUES ('Sichtkontrolle', $1::uuid) RETURNING id::text`, user)
	item := map[string]string{}
	for i, name := range []string{"A", "A2", "B", "C", "C2", "D", "DN", "T3", "K", "H"} {
		typ := "text"
		if name == "K" {
			typ = "checkbox"
		}
		item[name] = id(`INSERT INTO maintenance_checklist_template_items (template_id, label, item_type, required, sort_order)
			VALUES ($1::uuid, $2, $3, true, $4) RETURNING id::text`, tpl, "Punkt "+name, typ, i+1)
	}
	pcl := id(`INSERT INTO maintenance_plan_checklists (plan_id, template_id) VALUES ($1::uuid, $2::uuid) RETURNING id::text`, plan, tpl)
	pcl1 := id(`INSERT INTO maintenance_plan_checklists (plan_id, template_id, infrastructure_id) VALUES ($1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, plan, tpl, st1)
	pcl2 := id(`INSERT INTO maintenance_plan_checklists (plan_id, template_id, infrastructure_id) VALUES ($1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, plan, tpl, st2)
	task := func(title string) string {
		return id(`INSERT INTO maintenance_tasks (plan_id, title, type, infrastructure_id, status, due_date, created_by)
			VALUES ($1::uuid, $2, 'inspection', $3::uuid, 'in_progress', NOW(), $4::uuid) RETURNING id::text`, plan, title, plant, user)
	}
	planTask, extraTask, orphanTask, guardTask := task("Plan-Punkte"), task("Zusatz-Checkliste"), task("Stationen ohne Plan"), task("Stationen am Plan")

	// step legt einen Punkt an; pc leer = Zusatz-Checkliste (plan_checklist_id NULL).
	step := func(taskID, pc, itemKey, value string, created, checked string) string {
		t.Helper()
		var checkedAt interface{}
		if checked != "" {
			checkedAt = checked
		}
		return id(`INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id, checklist_name,
				label, item_type, value, done, checked_by, checked_at, created_at)
			VALUES ($1::uuid, NULLIF($2,'')::uuid, $3::uuid, $4::uuid, 'Sichtkontrolle', $5, 'text', $6, $6 <> '',
				CASE WHEN $6 <> '' THEN $7::uuid END, NOW() - $8::interval, NOW() - $9::interval) RETURNING id::text`,
			taskID, pc, tpl, item[itemKey], "Punkt "+itemKey, value, user, checkedAt, created)
	}
	photo := func(stepID string) string {
		return id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, created_by)
			VALUES ('maint_check_result', $1::uuid, 'f.jpg', 'maint_check_result/x/f.jpg', 'image/jpeg', $2::uuid) RETURNING id::text`, stepID, user)
	}

	type caseRows struct {
		winner, loser string
		loser2        string   // dritte Zeile desselben Schlüssels (leer = keine)
		photos        []string // Fotos, die danach am Gewinner hängen müssen
	}
	cases := map[string]map[string]*caseRows{} // Auftrag → Fall → Zeilen
	for _, tk := range []struct{ task, pc string }{{planTask, pcl}, {extraTask, ""}} {
		c := map[string]*caseRows{}
		// Fall A: die jüngere Zeile hat einen Wert → sie bleibt.
		oldA := step(tk.task, tk.pc, "A", "", "2 hours", "")
		newA := step(tk.task, tk.pc, "A", "7,8", "1 hour", "1 hour")
		c["A"] = &caseRows{winner: newA, loser: oldA}
		// Wert vor Foto: ältere Zeile nur mit Foto, jüngere mit Wert → Wert bleibt, Foto wandert mit.
		oldA2 := step(tk.task, tk.pc, "A2", "", "2 hours", "")
		pA2 := photo(oldA2)
		newA2 := step(tk.task, tk.pc, "A2", "ok", "1 hour", "1 hour")
		c["A2"] = &caseRows{winner: newA2, loser: oldA2, photos: []string{pA2}}
		// Fall B: beide leer, an der jüngeren ein Foto → sie bleibt.
		oldB := step(tk.task, tk.pc, "B", "", "2 hours", "")
		newB := step(tk.task, tk.pc, "B", "", "1 hour", "")
		pB := photo(newB)
		c["B"] = &caseRows{winner: newB, loser: oldB, photos: []string{pB}}
		// Fall C: beide leer, ohne Foto → die älteste bleibt.
		oldC := step(tk.task, tk.pc, "C", "", "2 hours", "")
		newC := step(tk.task, tk.pc, "C", "", "1 hour", "")
		c["C"] = &caseRows{winner: oldC, loser: newC}
		// Fall C mit gleicher Anlagezeit → die kleinere Kennung bleibt.
		c2a := step(tk.task, tk.pc, "C2", "", "3 hours", "")
		c2b := step(tk.task, tk.pc, "C2", "", "3 hours", "")
		_, err := pool.Exec(ctx, `UPDATE maintenance_task_steps SET created_at = (SELECT created_at FROM maintenance_task_steps WHERE id=$1::uuid)
			WHERE id=$2::uuid`, c2a, c2b)
		must(err)
		smaller := id(`SELECT id::text FROM maintenance_task_steps WHERE id IN ($1::uuid, $2::uuid) ORDER BY id LIMIT 1`, c2a, c2b)
		other := c2a
		if smaller == c2a {
			other = c2b
		}
		c["C2"] = &caseRows{winner: smaller, loser: other}
		// Fall D: beide mit Wert und Foto → die zuletzt erfasste bleibt (auch wenn
		// sie jünger angelegt ist), das Foto der anderen hängt danach an ihr.
		lateD := step(tk.task, tk.pc, "D", "6", "1 hour", "30 minutes")
		earlyD := step(tk.task, tk.pc, "D", "5", "3 hours", "2 hours")
		pLate, pEarly := photo(lateD), photo(earlyD)
		c["D"] = &caseRows{winner: lateD, loser: earlyD, photos: []string{pLate, pEarly}}
		// Fall D ohne erfassende Person (Benutzer gelöscht, checked_by NULL): der Verlauf
		// entsteht trotzdem, ohne Urheber – die Migration darf daran nicht scheitern.
		lateDN := step(tk.task, tk.pc, "DN", "9", "1 hour", "30 minutes")
		earlyDN := step(tk.task, tk.pc, "DN", "8", "3 hours", "2 hours")
		_, err = pool.Exec(ctx, `UPDATE maintenance_task_steps SET checked_by = NULL WHERE id=$1::uuid`, earlyDN)
		must(err)
		c["DN"] = &caseRows{winner: lateDN, loser: earlyDN}
		// Drei Zeilen eines Schlüssels, zwei Verlierer mit Wert und je einem Foto → beide
		// Fotos am Gewinner, zwei Verlaufseinträge, beide Aliase auf denselben Gewinner.
		t3a := step(tk.task, tk.pc, "T3", "1", "3 hours", "3 hours")
		t3b := step(tk.task, tk.pc, "T3", "2", "2 hours", "2 hours")
		t3c := step(tk.task, tk.pc, "T3", "3", "1 hour", "1 hour")
		// alle drei mit Foto, damit der Zeitpunkt der Erfassung entscheidet (Foto geht vor checked_at)
		pT3a, pT3b, pT3c := photo(t3a), photo(t3b), photo(t3c)
		c["T3"] = &caseRows{winner: t3c, loser: t3a, loser2: t3b, photos: []string{pT3a, pT3b, pT3c}}
		// Abhaken (so speichert SaveStep: value 'erledigt', done): gleicher Haken → kein Verlauf.
		kOld := step(tk.task, tk.pc, "K", "erledigt", "2 hours", "2 hours")
		kNew := step(tk.task, tk.pc, "K", "erledigt", "1 hour", "1 hour")
		_, err = pool.Exec(ctx, `UPDATE maintenance_task_steps SET item_type = 'checkbox' WHERE id IN ($1::uuid, $2::uuid)`, kOld, kNew)
		must(err)
		c["K"] = &caseRows{winner: kNew, loser: kOld}
		// Gleicher Wert, abweichender Haken (Altbestand): Der Verlauf nennt auf beiden Seiten Haken und Wert.
		hOld := step(tk.task, tk.pc, "H", "5", "2 hours", "")
		hNew := step(tk.task, tk.pc, "H", "5", "1 hour", "1 hour")
		_, err = pool.Exec(ctx, `UPDATE maintenance_task_steps SET done = false WHERE id = $1::uuid`, hOld)
		must(err)
		c["H"] = &caseRows{winner: hNew, loser: hOld}
		cases[tk.task] = c
	}
	// App-Merker (app_steps.result_id) eines entfernten Punkts zeigt danach auf den verbleibenden.
	appStep := id(`INSERT INTO app_steps (user_id, path, result_type, result_id) VALUES ($1::uuid, '/x', 'step_skipped', $2::uuid) RETURNING id::text`,
		user, cases[planTask]["D"].loser)

	// Frei angelegte Punkte (ohne Vorlagenpunkt) sind keine Doppel.
	free1 := id(`INSERT INTO maintenance_task_steps (task_id, label, item_type) VALUES ($1::uuid, 'Frei', 'text') RETURNING id::text`, planTask)
	free2 := id(`INSERT INTO maintenance_task_steps (task_id, label, item_type) VALUES ($1::uuid, 'Frei', 'text') RETURNING id::text`, planTask)

	// Rundgang: dieselbe Checkliste an zwei Stationen, die Stationen wurden aus dem
	// Plan entfernt (plan_checklist_id NULL) – zwei verschiedene Punkte, beide bleiben.
	orphan := func(st, name, value string) string {
		return id(`INSERT INTO maintenance_task_steps (task_id, template_id, template_item_id, checklist_name, station_infra_id, station_name,
				label, item_type, value, done, checked_by, checked_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'Sichtkontrolle', $4::uuid, $5, 'Punkt A', 'text', $6, true, $7::uuid, NOW()) RETURNING id::text`,
			orphanTask, tpl, item["A"], st, name, value, user)
	}
	orphan1, orphan2 := orphan(st1, "Presse", "1"), orphan(st2, "Säge", "2")
	orphanState := func(stepID string) string {
		return id(`SELECT COALESCE(station_infra_id::text,'')||'|'||station_name||'|'||value||'|'||done::text||'|'||COALESCE(checked_at::text,'')
			FROM maintenance_task_steps WHERE id=$1::uuid`, stepID)
	}
	orphan1Before, orphan2Before := orphanState(orphan1), orphanState(orphan2)
	// Rundgang mit beiden Stationen noch am Plan (für das Entfernen nach der Migration).
	guard := func(pc, st, name string) string {
		return id(`INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id, checklist_name, station_infra_id, station_name,
				label, item_type, value, done, checked_by, checked_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'Sichtkontrolle', $5::uuid, $6, 'Punkt A', 'text', 'x', true, $7::uuid, NOW()) RETURNING id::text`,
			guardTask, pc, tpl, item["A"], st, name, user)
	}
	guard1, guard2 := guard(pcl1, st1, "Presse"), guard(pcl2, st2, "Säge")
	// Doppel an einer Rundgang-Station mit Plan-Checkliste (fällt unter idx_mts_plan_item):
	// leere zweite Zeile zu guard1 → guard1 mit Wert bleibt.
	guard1Dup := id(`INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id, checklist_name, station_infra_id, station_name,
			label, item_type)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'Sichtkontrolle', $5::uuid, 'Presse', 'Punkt A', 'text') RETURNING id::text`,
		guardTask, pcl1, tpl, item["A"], st1)

	// Lange Beschriftung (über 100 Zeichen, mit Mehrbyte-Zeichen; record_history.field_name ist
	// VARCHAR(100)) an einem Doppel mit abweichendem Wert: die Migration darf nicht abbrechen.
	longLabel := strings.Repeat("Ölstand am Getriebe prüfen – ", 5) + "Ende" // 149 Zeichen, mehr Bytes
	if n := len([]rune(longLabel)); n <= 100 || len(longLabel) <= n {
		t.Fatalf("Testbeschriftung: %d Zeichen, %d Bytes", n, len(longLabel))
	}
	longTask := task("Lange Beschriftung")
	longItem := id(`INSERT INTO maintenance_checklist_template_items (template_id, label, item_type, required, sort_order)
		VALUES ($1::uuid, $2, 'text', true, 99) RETURNING id::text`, tpl, longLabel)
	longStep := func(value, ago string) string {
		return id(`INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id, checklist_name,
				label, item_type, value, done, checked_by, checked_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'Sichtkontrolle', $5, 'text', $6, true, $7::uuid, NOW() - $8::interval) RETURNING id::text`,
			longTask, pcl, tpl, longItem, longLabel, value, user, ago)
	}
	longLoser, longWinner := longStep("alt", "2 hours"), longStep("neu", "1 hour")

	photosBefore := count(`SELECT COUNT(*) FROM attachments WHERE ref_type='maint_check_result'`)

	// ── neue Migration ──
	copyMigrations(t, dir, mig)
	must(database.RunMigrations(ctx, pool, dir))

	exists := func(stepID string) bool {
		return count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE id=$1::uuid`, stepID) == 1
	}
	// alias: Ziel des Alias der Kennung (leer = kein Alias); genau einer je Kennung.
	alias := func(stepID string) string {
		t.Helper()
		if n := count(`SELECT COUNT(*) FROM app_id_aliases WHERE id=$1::uuid`, stepID); n == 0 {
			return ""
		}
		return id(`SELECT target_id::text FROM app_id_aliases WHERE id=$1::uuid AND target_type='maintenance_step' AND created_by IS NULL`, stepID)
	}
	losers := 0
	for taskID, c := range cases {
		for name, rows := range c {
			n := count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id=$1::uuid AND template_item_id=$2::uuid`, taskID, item[name])
			if n != 1 {
				t.Errorf("Auftrag %s Fall %s: %d Zeilen, erwartet 1", taskID, name, n)
			}
			if !exists(rows.winner) || exists(rows.loser) || (rows.loser2 != "" && exists(rows.loser2)) {
				t.Errorf("Auftrag %s Fall %s: falsche Zeile geblieben (Gewinner da: %v, Verlierer da: %v)",
					taskID, name, exists(rows.winner), exists(rows.loser))
			}
			// Jede entfernte Kennung zeigt über genau einen Alias auf den Gewinner, der Gewinner hat keinen.
			for _, l := range []string{rows.loser, rows.loser2} {
				if l == "" {
					continue
				}
				losers++
				if got := alias(l); got != rows.winner {
					t.Errorf("Auftrag %s Fall %s: Alias von %s zeigt auf %q, erwartet %s", taskID, name, l, got, rows.winner)
				}
			}
			if got := alias(rows.winner); got != "" {
				t.Errorf("Auftrag %s Fall %s: Gewinner hat einen Alias auf %s", taskID, name, got)
			}
			for _, p := range rows.photos {
				var ref string
				must(pool.QueryRow(ctx, `SELECT ref_id::text FROM attachments WHERE id=$1::uuid`, p).Scan(&ref))
				if ref != rows.winner {
					t.Errorf("Auftrag %s Fall %s: Foto %s hängt an %s, erwartet %s", taskID, name, p, ref, rows.winner)
				}
			}
		}
		if v := id(`SELECT value FROM maintenance_task_steps WHERE id=$1::uuid`, c["A"].winner); v != "7,8" {
			t.Errorf("Fall A: Wert %q", v)
		}
		if v := id(`SELECT value FROM maintenance_task_steps WHERE id=$1::uuid`, c["D"].winner); v != "6" {
			t.Errorf("Fall D: Wert %q", v)
		}
		// Der nicht übernommene Wert aus Fall D steht im Verlauf des Auftrags: Handlung des
		// Systems (created_by leer), Feld = Punkt, die erfassende Person steht im Text.
		if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid
				AND action='update' AND field_name='Punkt D' AND old_value='☑ 5' AND new_value='☑ 6' AND created_by IS NULL
				AND message LIKE 'Doppelter Prüfpunkt „Punkt D“ zusammengeführt: Wert „☑ 5“ (erfasst __.__.____ __:__ von Doris Doppel) nicht übernommen, es gilt „☑ 6“.'`,
			taskID); n != 1 {
			t.Errorf("Auftrag %s: Verlaufseintrag zum nicht übernommenen Wert: %d", taskID, n)
		}
		// Fall D ohne erfassende Person: Eintrag ohne Namen im Text.
		if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid
				AND action='update' AND field_name='Punkt DN' AND old_value='☑ 8' AND new_value='☑ 9' AND created_by IS NULL
				AND message LIKE 'Doppelter Prüfpunkt „Punkt DN“ zusammengeführt: Wert „☑ 8“ (erfasst __.__.____ __:__) nicht übernommen, es gilt „☑ 9“.'`,
			taskID); n != 1 {
			t.Errorf("Auftrag %s: Verlaufseintrag ohne erfassende Person: %d", taskID, n)
		}
		// Drei Zeilen: beide Verlierer mit Wert → zwei Einträge.
		if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid
				AND field_name='Punkt T3' AND old_value IN ('☑ 1','☑ 2') AND new_value='☑ 3'`, taskID); n != 2 {
			t.Errorf("Auftrag %s Fall T3: %d Verlaufseinträge, erwartet 2", taskID, n)
		}
		// Gleicher Wert, anderer Haken: beide Seiten nennen den Haken, der Unterschied bleibt erkennbar.
		if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid
				AND field_name='Punkt H' AND old_value='☐ 5' AND new_value='☑ 5'
				AND message = 'Doppelter Prüfpunkt „Punkt H“ zusammengeführt: Wert „☐ 5“ (erfasst von Doris Doppel) nicht übernommen, es gilt „☑ 5“.'`,
			taskID); n != 1 {
			t.Errorf("Auftrag %s Fall H: Verlaufseintrag mit Haken: %d", taskID, n)
		}
		// Leere Verlierer und gleicher Haken schreiben keinen Verlauf.
		for _, name := range []string{"A", "A2", "B", "C", "C2", "K"} {
			if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid
					AND (field_name = 'Punkt '||$2::text OR message LIKE '%„Punkt '||$2::text||'“%')`, taskID, name); n != 0 {
				t.Errorf("Auftrag %s Fall %s: %d Verlaufseinträge, erwartet keinen", taskID, name, n)
			}
		}
		if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid`, taskID); n != 5 {
			t.Errorf("Auftrag %s: %d Verlaufseinträge, erwartet 5 (D, DN, 2× T3, H)", taskID, n)
		}
	}
	// Kein Verlaufstext beginnt mit „ – sonst hielte appReplayHint ihn für einen Hinweis der App.
	if n := count(`SELECT COUNT(*) FROM record_history WHERE message LIKE '„%'`); n != 0 {
		t.Errorf("%d Verlaufseinträge beginnen mit „", n)
	}
	// Doppel an der Rundgang-Station mit Plan-Checkliste: guard1 mit Wert bleibt.
	if exists(guard1Dup) || alias(guard1Dup) != guard1 {
		t.Errorf("Station mit Plan-Checkliste: Doppel noch da (%v) oder Alias %q statt %s", exists(guard1Dup), alias(guard1Dup), guard1)
	}
	losers++
	// Lange Beschriftung: Feld auf 100 Zeichen gekürzt (nach Zeichen, nicht Bytes), im Text vollständig.
	if exists(longLoser) || !exists(longWinner) || alias(longLoser) != longWinner {
		t.Errorf("Lange Beschriftung: Verlierer da %v, Gewinner da %v, Alias %q", exists(longLoser), exists(longWinner), alias(longLoser))
	}
	losers++
	if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_type='maintenance_task' AND ref_id=$1::uuid
			AND field_name = left($2::text, 100) AND char_length(field_name) = 100
			AND old_value = '☑ alt' AND new_value = '☑ neu' AND position('„'||$2::text||'“' IN message) > 0`, longTask, longLabel); n != 1 {
		t.Errorf("Lange Beschriftung: %d passende Verlaufseinträge, erwartet 1", n)
	}
	// Aliase nur für entfernte Punkte: genau so viele wie Verlierer.
	if n := count(`SELECT COUNT(*) FROM app_id_aliases WHERE target_type='maintenance_step'`); n != losers {
		t.Errorf("%d Aliase, erwartet %d", n, losers)
	}
	for _, s := range []string{free1, free2, orphan1, orphan2, guard2} {
		if got := alias(s); got != "" {
			t.Errorf("Punkt %s ist kein Doppel und hat einen Alias auf %s", s, got)
		}
	}
	if after := count(`SELECT COUNT(*) FROM attachments WHERE ref_type='maint_check_result'`); after != photosBefore {
		t.Errorf("Fotos: vorher %d, nachher %d", photosBefore, after)
	}
	if n := count(`SELECT COUNT(*) FROM attachments a WHERE a.ref_type='maint_check_result'
			AND NOT EXISTS (SELECT 1 FROM maintenance_task_steps s WHERE s.id = a.ref_id)`); n != 0 {
		t.Errorf("%d Fotos zeigen auf keinen Punkt", n)
	}
	if ref := id(`SELECT result_id::text FROM app_steps WHERE id=$1::uuid`, appStep); ref != cases[planTask]["D"].winner {
		t.Errorf("App-Merker zeigt auf %s, erwartet %s", ref, cases[planTask]["D"].winner)
	}
	for _, s := range []string{free1, free2, orphan1, orphan2, guard1, guard2} {
		if !exists(s) {
			t.Errorf("Punkt %s ist kein Doppel und fehlt", s)
		}
	}
	// Stations-Punkte ohne Plan-Checkliste bleiben unverändert (Station, Wert, Haken, Zeit).
	if got := orphanState(orphan1); got != orphan1Before {
		t.Errorf("Station Presse verändert: %q, vorher %q", got, orphan1Before)
	}
	if got := orphanState(orphan2); got != orphan2Before {
		t.Errorf("Station Säge verändert: %q, vorher %q", got, orphan2Before)
	}
	if n := count(`SELECT COUNT(*) FROM record_history WHERE ref_id=$1::uuid`, orphanTask); n != 0 {
		t.Errorf("Stationen ohne Plan: %d Verlaufseinträge, erwartet keinen", n)
	}
	// Ein weiterer Punkt derselben Checkliste an einer dritten Station lässt sich anlegen (kein 23505).
	orphan3 := orphan(st3, "Kran", "3")
	if n := count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id=$1::uuid AND plan_checklist_id IS NULL
			AND template_item_id=$2::uuid`, orphanTask, item["A"]); n != 3 || !exists(orphan3) {
		t.Errorf("Stationen ohne Plan: %d Punkte, erwartet 3", n)
	}
	if n := count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE version <> 0 OR updated_by IS NOT NULL`); n != 0 {
		t.Errorf("%d Punkte mit Version ≠ 0 oder updated_by", n)
	}
	for _, ix := range []string{"idx_mts_plan_item", "idx_mts_extra_item"} {
		if n := count(`SELECT COUNT(*) FROM pg_indexes i JOIN pg_class c ON c.relname = i.indexname JOIN pg_index x ON x.indexrelid = c.oid
				WHERE i.tablename='maintenance_task_steps' AND i.indexname=$1 AND x.indisunique`, ix); n != 1 {
			t.Errorf("eindeutiger Index %s fehlt", ix)
		}
	}

	// Ein zweiter Punkt mit demselben Schlüssel scheitert mit 23505.
	dupErr := func(label, taskID, pc string) {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO maintenance_task_steps (task_id, plan_checklist_id, template_id, template_item_id, label)
			VALUES ($1::uuid, NULLIF($2,'')::uuid, $3::uuid, $4::uuid, 'Punkt A')`, taskID, pc, tpl, item["A"])
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "23505" {
			t.Errorf("%s: zweites INSERT: %v, erwartet 23505", label, err)
		}
	}
	dupErr("Plan-Punkt", planTask, pcl)
	dupErr("Zusatz-Checkliste", extraTask, "")

	// Stationen aus dem Plan entfernen bleibt möglich (plan_checklist_id wird NULL),
	// beide Punkte bleiben erhalten.
	_, err = pool.Exec(ctx, `DELETE FROM maintenance_plan_checklists WHERE id IN ($1::uuid, $2::uuid)`, pcl1, pcl2)
	if err != nil {
		t.Fatalf("Stationen entfernen: %v", err)
	}
	if n := count(`SELECT COUNT(*) FROM maintenance_task_steps WHERE task_id=$1::uuid AND plan_checklist_id IS NULL`, guardTask); n != 2 {
		t.Errorf("Stationen ohne Plan: %d Punkte, erwartet 2", n)
	}
}
