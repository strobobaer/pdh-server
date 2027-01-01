//go:build integration

// Nachprüfung zum Unterbrechen: keine Zeit geht verloren, Sicht am Terminal und am Leitstand, Wettläufe.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TestPauseFix" ./internal/web/
package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/modules/maintenance"
)

// other: ein zweiter Auftrag in derselben Anlage.
func (e *pauseEnv) other() string {
	e.t.Helper()
	id := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, status, created_by) SELECT 'Geheimer Nachbar ' || $2::text, infrastructure_id, due_date, 'open', created_by
		FROM maintenance_tasks WHERE id = $1::uuid RETURNING id::text`, e.task, e.sfx)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id)
	})
	return id
}

func (e *pauseEnv) clock(uid, task string, ago time.Duration) string {
	return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, description) VALUES ($1::uuid, 'maintenance', $2::uuid, $3, 'Geheimer Nachbar') RETURNING id::text`,
		uid, task, time.Now().Add(-ago))
}

func (e *pauseEnv) work(uid, task string, ago time.Duration) {
	e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, title, started_at, origin_via) VALUES ($1::uuid, 'maintenance', $2::uuid, 'Geheimer Nachbar', $3, 'terminal_karte')`,
		uid, task, time.Now().Add(-ago))
}

func (e *pauseEnv) session(uid string, start, last time.Duration) {
	e.exec(`UPDATE maintenance_task_sessions SET started_at = $3, last_step_at = $4 WHERE task_id = $1::uuid AND user_id = $2::uuid AND ended_at IS NULL`,
		e.task, uid, time.Now().Add(-start), time.Now().Add(-last))
}

func (e *pauseEnv) booked(uid, start string, min int, pending bool) {
	e.t.Helper()
	if n := e.num(`SELECT COALESCE(SUM(duration_min), 0)::int FROM time_entries WHERE user_id = $1::uuid AND ref_id = $2::uuid AND pending = $3 AND ended_at IS NOT NULL`, uid, start, pending); n < min-1 || n > min+1 {
		e.t.Fatalf("gebucht (Vorschlag %v): %d min statt %d", pending, n, min)
	}
}

func (e *pauseEnv) box(uid string) map[string]any {
	return e.info(uid, "/pause", "/complete/{type}/{id}/pause", e.h.MaintPauseInfoWeb)
}

func pauseAgo(ago time.Duration) string {
	return time.Now().Add(-ago).Format("2006-01-02T15:04")
}

// 1, 6: Uhr bzw. Terminal-Arbeit an einem anderen Vorgang, nach dem Beginn gestartet: volle Dauer, hier nur davor.
func TestPauseFixLaterTimeElsewhere(t *testing.T) {
	for _, work := range []bool{false, true} {
		e := newPauseEnv(t)
		other := e.other()
		e.step(e.max, 0)
		e.session(e.max, 60*time.Minute, 0)
		if work {
			e.work(e.max, other, 20*time.Minute)
		} else {
			e.clock(e.max, other, 20*time.Minute)
		}
		d := e.box(e.max)
		if min, _ := d["suggest_min"].(float64); min < 39 || min > 41 || !strings.Contains(fmt.Sprint(d["other"]), "bis jetzt gebucht") {
			t.Fatalf("Vorschlag: %v", d)
		}
		code, out := e.pause(e.max, map[string]any{"start": pauseAgo(60 * time.Minute), "minutes": 60})
		if code != 200 || !strings.Contains(fmt.Sprint(dataOf(out)["note_text"]), "Hier gebucht bis") {
			t.Fatalf("%d %v", code, out)
		}
		e.booked(e.max, other, 20, false)
		e.booked(e.max, e.task, 40, false)
	}
}

// Bleibt vor der anderen Zeit nichts übrig, geht das Unterbrechen trotzdem; die andere Zeit bleibt ganz.
func TestPauseFixNothingLeftHere(t *testing.T) {
	e := newPauseEnv(t)
	other := e.other()
	e.step(e.max, 0)
	e.clock(e.max, other, 30*time.Minute)
	code, out := e.pause(e.max, map[string]any{"start": pauseAgo(30 * time.Minute), "minutes": 30, "colleagues": []string{e.eva}})
	if code != 200 || !strings.Contains(fmt.Sprint(dataOf(out)["note_text"]), "keine Zeit gebucht") || e.last(e.max).EndKind != maintenance.EndPaused {
		t.Fatalf("%d %v", code, out)
	}
	e.booked(e.max, other, 30, false)
	if e.entries(e.max) != 0 || e.entries(e.eva) != 0 {
		t.Fatal("hier darf nichts gebucht sein")
	}
}

// Früher gestartete Zeit endet beim Beginn; was nach dieser Zeit offen bleibt, wird genannt.
func TestPauseFixEarlierTimeElsewhere(t *testing.T) {
	e := newPauseEnv(t)
	other := e.other()
	e.step(e.max, 0)
	e.work(e.max, other, 90*time.Minute)
	code, out := e.pause(e.max, map[string]any{"start": pauseAgo(60 * time.Minute), "minutes": 20})
	if code != 200 || !strings.Contains(fmt.Sprint(dataOf(out)["note_text"]), "Die Zeit danach") {
		t.Fatalf("%d %v", code, out)
	}
	e.booked(e.max, other, 30, false)
	e.booked(e.max, e.task, 20, false)
}

// 2: Nach dem Lauf „2 Stunden ohne Punkt“ geht Unterbrechen normal weiter und stoppt die Uhr.
func TestPauseFixAfterAutoClose(t *testing.T) {
	e := newPauseEnv(t)
	opened := time.Now().Add(-4 * time.Hour).Format(time.RFC3339)
	e.step(e.max, 0)
	e.session(e.max, 4*time.Hour, 3*time.Hour)
	if _, err := e.h.maintSessionTick(e.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if s := e.last(e.max); s.EndKind != maintenance.EndAuto {
		t.Fatalf("%+v", s)
	}
	run := e.clock(e.max, e.task, 30*time.Minute)
	code, out := e.pause(e.max, map[string]any{"opened_at": opened})
	if code != 200 || dataOf(out)["stopped"] != "clock" || e.num(`SELECT COUNT(*) FROM time_entries WHERE id = $1::uuid AND ended_at IS NULL`, run) != 0 {
		t.Fatalf("%d %v", code, out)
	}
	e.booked(e.max, e.task, 30, false)
}

// Nach dem Lauf beginnt der Vorschlag hinter dem gelben Eintrag und lässt sich buchen.
func TestPauseFixSuggestAfterAuto(t *testing.T) {
	e := newPauseEnv(t)
	opened := time.Now().Add(-4 * time.Hour)
	e.step(e.max, 0)
	e.session(e.max, 4*time.Hour, 3*time.Hour)
	if _, err := e.h.maintSessionTick(e.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	info, _, err := e.h.maintPauseInfo(e.req("GET", "/complete/maintenance/"+e.task+"/pause", e.max, nil), completionKinds["maintenance"], e.task, &opened, time.Now())
	e.must(err)
	if info.SuggestMin < 177 || info.SuggestMin > 181 {
		t.Fatalf("Vorschlag: %+v", info)
	}
	if code, out := e.pause(e.max, map[string]any{"opened_at": opened.Format(time.RFC3339), "start": info.SuggestStart, "minutes": info.SuggestMin}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
}

func (e *pauseEnv) allSteps(uid string, from int) {
	for i := from; i < 6; i++ {
		e.step(uid, i)
	}
}

// 3: Abschluss nach früherer Unterbrechung ohne neue Zeit: der letzte Abschnitt kommt als Vorschlag.
func TestPauseFixFinishWithoutTime(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"start": pauseAgo(3 * time.Hour), "minutes": 30}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	e.exec(`UPDATE maintenance_task_sessions SET started_at = now() - interval '3 hours', last_step_at = now() - interval '150 minutes', ended_at = now() - interval '150 minutes' WHERE task_id = $1::uuid`, e.task)
	e.allSteps(e.max, 1)
	e.session(e.max, 50*time.Minute, 10*time.Minute)
	code, out := e.finish(e.max, map[string]any{"finish": true, "comment": "Alles geprüft", "no_parts": true})
	if code != 200 || out["closed"] != true || !strings.Contains(fmt.Sprint(out["message"]), "als Vorschlag") {
		t.Fatalf("%d %v", code, out)
	}
	if s := e.last(e.max); s.EndKind != maintenance.EndFinished || s.TimeEntryID == "" {
		t.Fatalf("%+v", s)
	}
	e.booked(e.max, e.task, 50, true)
}

// 3, 6: Die erst später gestartete Uhr verdeckt die Zeit davor nicht – beim Abschluss und beim Unterbrechen.
func TestPauseFixBeforeClock(t *testing.T) {
	for _, mode := range []string{"fertig", "uhr", "arbeit"} {
		e := newPauseEnv(t)
		e.allSteps(e.max, 0)
		e.session(e.max, 60*time.Minute, 0)
		if mode == "arbeit" {
			e.work(e.max, e.task, 15*time.Minute)
		} else {
			e.clock(e.max, e.task, 15*time.Minute)
		}
		var code int
		var out map[string]any
		if mode == "fertig" {
			code, out = e.finish(e.max, map[string]any{"finish": true, "comment": "Alles geprüft", "no_parts": true})
		} else {
			if d := e.box(e.max); !strings.Contains(fmt.Sprint(d["other"]), "Die Zeit davor") {
				t.Fatalf("Fenster: %v", d)
			}
			code, out = e.pause(e.max, map[string]any{})
		}
		if code != 200 {
			t.Fatalf("%s: %d %v", mode, code, out)
		}
		e.booked(e.max, e.task, 15, false)
		e.booked(e.max, e.task, 45, true)
	}
}

// 4: Laufende Uhr und Terminal-Arbeit zählen als „arbeitet daran“.
func TestPauseFixRunningCounts(t *testing.T) {
	for _, work := range []bool{false, true} {
		e := newPauseEnv(t)
		e.step(e.max, 0)
		e.step(e.eva, 3)
		e.session(e.eva, 4*time.Hour, 3*time.Hour)
		if work {
			e.work(e.eva, e.task, 3*time.Hour)
		} else {
			e.clock(e.eva, e.task, 3*time.Hour)
		}
		if _, err := e.h.maintSessionTick(e.ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		if e.last(e.eva).EndedAt != nil {
			t.Fatal("Eva arbeitet noch: nicht von selbst schließen")
		}
		// auch ohne eigenen Abschnitt hält die laufende Zeit den Auftrag in Arbeit
		e.exec(`DELETE FROM maintenance_task_sessions WHERE task_id = $1::uuid AND user_id = $2::uuid`, e.task, e.eva)
		if code, out := e.pause(e.max, map[string]any{"minutes": 5}); code != 200 || dataOf(out)["waiting"] != false || e.taskStatus() != "in_progress" {
			t.Fatalf("%d %v %s", code, out, e.taskStatus())
		}
		e.exec(`UPDATE maintenance_tasks SET status = 'pending' WHERE id = $1::uuid`, e.task)
		info, err := e.h.maint.Repo().PauseInfos(e.ctx, []string{e.task})
		e.must(err)
		if info[e.task].Paused {
			t.Fatal("kein Schild „unterbrochen“, solange jemand daran arbeitet")
		}
	}
}

// 5: Vergessene Zeit mit Buchungen dazwischen: jede freie Lücke, Kürzung genannt.
func TestPauseFixGaps(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	now := time.Now()
	e.session(e.max, 5*time.Hour, 150*time.Minute)
	ins := func(from, to time.Duration) {
		e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min) VALUES ($1::uuid, 'maintenance', gen_random_uuid(), $2, $3, $4)`,
			e.max, now.Add(-from), now.Add(-to), int((from - to).Minutes()))
	}
	ins(200*time.Minute, 160*time.Minute) // Lücken: 300–200 = 100 min, 160–150 = 10 min
	if _, err := e.h.maintSessionTick(e.ctx, now); err != nil {
		t.Fatal(err)
	}
	e.booked(e.max, e.task, 110, true)
	if e.entries(e.max) != 2 {
		t.Fatalf("%d Vorschläge", e.entries(e.max))
	}
	if n := e.num(`SELECT duration_min FROM time_entries WHERE id = $1::uuid AND description LIKE '%nur die freie Zeit%'`, e.last(e.max).TimeEntryID); n < 99 || n > 101 {
		t.Fatalf("am Abschnitt steht der längste Vorschlag: %d", n)
	}
	if msg := e.id(`SELECT message FROM record_history WHERE ref_id = $1::uuid AND action = 'session_closed'`, e.task); !strings.Contains(msg, "der Rest war schon gebucht") {
		t.Fatalf("Verlauf: %q", msg)
	}
}

// 7: am Terminal nur gewählt: die andere Uhr bleibt unberührt und ungenannt.
func TestPauseFixPickedKeepsOtherClock(t *testing.T) {
	e := newPauseEnv(t)
	e.h.jwtSecret = boardTestSecret
	other := e.other()
	e.step(e.max, 0)
	e.session(e.max, 60*time.Minute, 0)
	run := e.clock(e.max, other, 20*time.Minute)
	tok := boardTestToken(t, jwt.MapClaims{"sub": e.max, "scope": boardCompleteScope, "ref": "maintenance:" + e.task, "picked": true, "exp": time.Now().Add(time.Minute).Unix()})
	r := e.req("GET", "/complete/maintenance/"+e.task+"/pause", e.max, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	if !e.h.completionPicked(r) {
		t.Fatal("Token ohne Nachweis")
	}
	k := completionKinds["maintenance"]
	info, _, err := e.h.maintPauseInfo(r, k, e.task, nil, time.Now())
	e.must(err)
	if info.SuggestMin < 59 || !strings.Contains(info.Other, "bleibt sie bestehen") {
		t.Fatalf("das Fenster verrät die andere Zeit: %+v", info)
	}
	_, _, code, err := e.h.maintPause(r, k, e.task, maintPauseRequest{Once: "gewaehlt-1-" + e.sfx, Start: pauseAgo(60 * time.Minute), Minutes: 60})
	if err == nil || code != 409 || strings.Contains(err.Error(), "Geheimer") {
		t.Fatalf("Überschneidung: %d %v", code, err)
	}
	res, _, code, err := e.h.maintPause(r, k, e.task, maintPauseRequest{Once: "gewaehlt-2-" + e.sfx, Start: pauseAgo(60 * time.Minute), Minutes: 30})
	if err != nil || strings.Contains(res.Note, "Geheimer") {
		t.Fatalf("davor: %d %v %q", code, err, res.Note)
	}
	if n := e.num(`SELECT COUNT(*) FROM time_entries WHERE id = $1::uuid AND ended_at IS NULL`, run); n != 1 {
		t.Fatal("die andere Uhr muss weiterlaufen")
	}
}

// 9: nur mit dem Token des Leitstands: keine Namen, keine Notiz.
func TestPauseFixBoardTokenNamesNobody(t *testing.T) {
	e := newPauseEnv(t)
	e.h.jwtSecret = boardTestSecret
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5, "note": "Kran gesperrt"}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	e.step(e.eva, 3)
	r := e.req("GET", "/complete/maintenance/"+e.task, e.uid, nil)
	if p, w, err := e.h.maintHandover(r, e.task, e.uid); err != nil || p.By != "Max Muster" || p.Note == "" || len(w) != 1 {
		t.Fatalf("im PDH mit Namen: %+v %v %v", p, w, err)
	}
	r.Header.Set("Authorization", "Bearer "+boardTestToken(t, jwt.MapClaims{"sub": e.uid, "scope": boardCompleteScope, "ref": "maintenance:" + e.task, "exp": time.Now().Add(time.Minute).Unix()}))
	p, w, err := e.h.maintHandover(r, e.task, e.uid)
	if err != nil || p == nil || p.By != "" || p.Note != "" || p.NoteBy != "" || p.StationNo != 1 || len(w) != 0 {
		t.Fatalf("am Leitstand: %+v %v %v", p, w, err)
	}
	if o, err := e.h.maintOthersWorking(r, e.task, e.uid); err != nil || len(o) != 1 || o[0] != "Eine andere Person (Station 2)" {
		t.Fatalf("Rückfrage: %v %v", o, err)
	}
}

// 10: Der Abschluss selbst prüft unter der Sperre, nicht nur die Vorprüfung.
func TestPauseFixRefuseOthersInTx(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.eva, 0)
	e.allSteps(e.max, 1)
	_, err := e.h.maint.AddAction(e.ctx, e.task, "Alles geprüft", e.max)
	e.must(err)
	in := &maintenance.CompleteTaskInput{Notes: "Fertig", RefuseOthers: true}
	if err := e.h.maint.CompleteTaskValidated(e.ctx, e.task, e.max, in, true); !errors.Is(err, maintenance.ErrOthersWorking) || e.taskStatus() != "in_progress" {
		t.Fatalf("%v %s", err, e.taskStatus())
	}
	if code, _ := e.pause(e.eva, map[string]any{"minutes": 1}); code != 200 {
		t.Fatal("Eva unterbricht")
	}
	e.must(e.h.maint.CompleteTaskValidated(e.ctx, e.task, e.max, in, true))
}

// 11: derselbe Punkt noch einmal (Warteschlange der App) beginnt keinen neuen Abschnitt.
func TestPauseFixRepeatedStep(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	e.step(e.max, 0)
	if s := e.last(e.max); s.EndedAt == nil || e.taskStatus() != "pending" {
		t.Fatalf("Wiederholung: %+v %s", s, e.taskStatus())
	}
	e.step(e.max, 1)
	if s := e.last(e.max); s.EndedAt != nil || e.taskStatus() != "in_progress" {
		t.Fatalf("neuer Punkt: %+v %s", s, e.taskStatus())
	}
}

// 12: Die Notiz bleibt sichtbar, auch wenn danach ein Abschnitt von selbst schließt.
func TestPauseFixNoteStays(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"minutes": 5, "note": "Kran gesperrt"}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	e.step(e.eva, 3)
	e.session(e.eva, 3*time.Hour, 150*time.Minute)
	// der Abschnitt von Eva endet im Lauf mit dem letzten Punkt: für die Reihenfolge den von Max davor legen
	e.exec(`UPDATE maintenance_task_sessions SET started_at = now() - interval '5 hours', last_step_at = now() - interval '4 hours', ended_at = now() - interval '4 hours' WHERE task_id = $1::uuid AND user_id = $2::uuid`, e.task, e.max)
	if _, err := e.h.maintSessionTick(e.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	info, err := e.h.maint.Repo().PauseInfos(e.ctx, []string{e.task})
	e.must(err)
	if p := info[e.task]; !p.Auto || p.By != "Eva Muster" || p.Note != "Kran gesperrt" || p.NoteBy != "Max Muster" {
		t.Fatalf("%+v", p)
	}
}
