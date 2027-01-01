//go:build integration

// Zeit 1 (Aufgabe 7): Der Fertigstellen-Assistent prüft die Zeiten vorab (eigene und die der Mitwirkenden) und
// schreibt nur über timecheck. Eine Überschneidung ist eine Ablehnung mit dem Satz (409) – nichts gespeichert, der
// Vorgang bleibt, wo er war. Eine laufende Uhr endet über die Schreibstelle, zuerst mit der Sperre der Person.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Completion' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/timetracking"
)

// tcMate legt eine Kollegin an (mit Aufräumen ihrer Zeiten).
func (e *rcWeb) tcMate(first, last string) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role)
		VALUES ($1::text, $1::text || '@x', 'x', $2, $3, 'technician') RETURNING id::text`, "tcm"+first+e.sfx, first, last).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
	return id
}

// tcBooked legt eine abgeschlossene Buchung an einem anderen Vorgang an.
func (e *rcWeb) tcBooked(uid string, s, end time.Time) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', gen_random_uuid(), 'vorher gebucht', $2, $3, 60)`, uid, s, end); err != nil {
		e.t.Fatal(err)
	}
}

// tcTicket: offenes Ticket, der Person am Assistenten zugewiesen, samt Aufräumen.
func (e *rcWeb) tcTicket() string {
	e.t.Helper()
	tk := e.ticket(false)
	if _, err := e.pool.Exec(e.ctx, `UPDATE tickets SET assigned_to = $2::uuid WHERE id = $1::uuid`, tk, e.uid); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid OR user_id = $2::uuid`, tk, e.uid)
		_, _ = e.pool.Exec(bg, `DELETE FROM ticket_actions WHERE ticket_id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	return tk
}

// recentSlot: Beginn der i-ten Buchung im Assistenten (i von 0 bis 40) – alle 30 Minuten eine, die jüngste vor
// anderthalb Stunden, alle in den letzten 24 Stunden. So weit zurück bucht der Assistent auch am Monatsersten für
// den Vormonat; „gestern um neun“ läge am Ersten ab neun Uhr davor. Uhrzeiten, die der Assistent in der doppelten
// Stunde der Zeitumstellung anders läse, fallen aus.
func recentSlot(i int) time.Time {
	const form = "2006-01-02T15:04"
	for t := time.Now().Truncate(time.Minute).Add(-90 * time.Minute); ; t = t.Add(-30 * time.Minute) {
		if p, err := time.ParseInLocation(form, t.In(time.Local).Format(form), time.Local); err != nil || !p.Equal(t) {
			continue
		}
		if i--; i < 0 {
			return t
		}
	}
}

func completionBody(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Die Kollegin hat in dieser Stunde schon gebucht: Der Assistent lehnt mit dem Satz ab (409) und schreibt nichts –
// keine Zeit, keine Maßnahme, der Vorgang bleibt in seiner Spalte. Ohne die Kollegin gelingt derselbe Schritt.
func TestCompletionColleagueOverlapWaits(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	mate := e.tcMate("Kora", "Kollegin")
	at := recentSlot(1)
	e.tcBooked(mate, at, at.Add(time.Hour))
	body := map[string]any{"comment": "Auf Teile gewartet", "minutes": 60, "start": at.Format("2006-01-02T15:04"),
		"colleagues": []string{mate}, "target": "pending", "wait_until": "2099-01-02"}
	w := e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Bei Kora Kollegin überschneidet sich die Zeit mit einer Buchung von") {
		t.Fatalf("Kollegin belegt: %d %s, erwartet 409 mit dem Satz", w.Code, w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid`, tk); n != 0 {
		t.Errorf("%d Zeitbuchungen trotz Ablehnung", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, tk); n != 0 {
		t.Errorf("%d Maßnahmen trotz Ablehnung", n)
	}
	var st string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, tk).Scan(&st); err != nil || st != "open" {
		t.Errorf("Status %q (%v), erwartet open – Board-Spalte unverändert", st, err)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM record_history WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND action = 'status'`, tk); n != 0 {
		t.Errorf("%d Statuseinträge im Verlauf trotz Ablehnung", n)
	}
	// ohne die Kollegin: gelingt
	delete(body, "colleagues")
	w = e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"moved":true`) {
		t.Fatalf("ohne Kollegin: %d %s", w.Code, w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND user_id = '`+e.uid+`'::uuid AND duration_min = 60`, tk); n != 1 {
		t.Errorf("%d eigene Buchungen mit 60 min, erwartet 1", n)
	}
}

// Eigene Minuten über eine eigene Buchung: 409 „… mit deiner Buchung …“, nichts gespeichert.
func TestCompletionOwnOverlap(t *testing.T) {
	e := rcWebSetup(t)
	tk := e.tcTicket()
	at := recentSlot(1)
	e.tcBooked(e.uid, at, at.Add(time.Hour))
	body := map[string]any{"comment": "gemacht", "minutes": 30, "start": at.Add(30 * time.Minute).Format("2006-01-02T15:04"), "finish": false}
	w := e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Die Zeit überschneidet sich mit deiner Buchung von") {
		t.Fatalf("eigene Überschneidung: %d %s, erwartet 409 mit dem Satz", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "SQLSTATE") || strings.Contains(w.Body.String(), "derselben Person") {
		t.Errorf("Wortlaut der Datenbank statt der Vorprüfung: %s", w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid`, tk); n != 0 {
		t.Errorf("%d Zeitbuchungen trotz Ablehnung", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, tk); n != 0 {
		t.Errorf("%d Maßnahmen trotz Ablehnung", n)
	}
	var st string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, tk).Scan(&st); err != nil || st != "open" {
		t.Errorf("Status %q (%v), erwartet open", st, err)
	}
}

// Laufende Uhr auf dem Vorgang: Der Assistent beendet sie über die Schreibstelle (volle Dauer) und schließt ab; die
// Kollegin bekommt genau die gebuchte Zeit der Uhr.
func TestCompletionStopsRunningClock(t *testing.T) {
	e := rcWebSetup(t)
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	var calls []string
	var mu sync.Mutex
	e.h.time.Writer().SetAfterWrite(func(_ context.Context, _ pgx.Tx, uid string, _, _ time.Time) error {
		mu.Lock()
		calls = append(calls, uid)
		mu.Unlock()
		return nil
	})
	tk := e.tcTicket()
	mate := e.tcMate("Mia", "Mit")
	var runID string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', NOW() - INTERVAL '20 minutes') RETURNING id::text`, e.uid, tk).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"comment": "erledigt", "no_parts": true, "finish": true, "colleagues": []string{mate}}
	w := e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"closed":true`) {
		t.Fatalf("Abschluss: %d %s", w.Code, w.Body.String())
	}
	var runStart, runEnd time.Time
	var mins int
	if err := e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at, duration_min FROM time_entries WHERE id = $1::uuid`, runID).Scan(&runStart, &runEnd, &mins); err != nil {
		t.Fatalf("Uhr nicht beendet: %v", err)
	}
	if mins < 19 || mins > 21 {
		t.Errorf("Uhr: %d min, erwartet 20", mins)
	}
	var ms, me time.Time
	var pending bool
	if err := e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at, pending FROM time_entries WHERE user_id = $1::uuid AND ref_id = $2::uuid`, mate, tk).Scan(&ms, &me, &pending); err != nil {
		t.Fatalf("Buchung der Kollegin: %v", err)
	}
	if !ms.Equal(runStart) || !me.Equal(runEnd) || !pending {
		t.Errorf("Kollegin %v–%v (unbestätigt %v), erwartet die Zeit der Uhr %v–%v", ms, me, pending, runStart, runEnd)
	}
	var st string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, tk).Scan(&st); err != nil || st != "resolved" {
		t.Errorf("Status %q (%v), erwartet resolved", st, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Count(strings.Join(calls, ","), e.uid) < 1 || strings.Count(strings.Join(calls, ","), mate) != 1 {
		t.Errorf("Schreibstelle nicht benutzt: %v", calls)
	}
}

// Scheitert die Maßnahme nach dem Buchen, nimmt der Assistent über die Schreibstelle zurück: die Buchung der
// Kollegin gelöscht (Delete), die eigene Uhr läuft wieder (Reopen).
func TestCompletionUndoUsesWriter(t *testing.T) {
	e := rcWebSetup(t)
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	var mu sync.Mutex
	count := map[string]int{}
	e.h.time.Writer().SetAfterWrite(func(_ context.Context, _ pgx.Tx, uid string, _, _ time.Time) error {
		mu.Lock()
		count[uid]++
		mu.Unlock()
		return nil
	})
	tk := e.tcTicket()
	mate := e.tcMate("Mia", "Undo")
	fn := "pdh_test_tc_fail_action_" + strings.ReplaceAll(e.sfx, "-", "_")
	if _, err := e.pool.Exec(e.ctx, `CREATE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.ticket_id = '`+tk+`'::uuid THEN RAISE EXCEPTION 'Testfehler'; END IF; RETURN NEW; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(e.ctx, `CREATE TRIGGER `+fn+` BEFORE INSERT ON ticket_actions FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		_, _ = e.pool.Exec(e.ctx, `DROP FUNCTION IF EXISTS `+fn+`()`)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DROP TRIGGER IF EXISTS `+fn+` ON ticket_actions`)
		_, _ = e.pool.Exec(bg, `DROP FUNCTION IF EXISTS `+fn+`()`)
	})
	var runID string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', NOW() - INTERVAL '20 minutes') RETURNING id::text`, e.uid, tk).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"comment": "Auf Teile gewartet", "colleagues": []string{mate}, "target": "pending", "wait_until": "2099-01-02"}
	w := e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code == http.StatusOK {
		t.Fatalf("Maßnahme gescheitert, trotzdem 200: %s", w.Body.String())
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND ended_at IS NOT NULL`, tk); n != 0 {
		t.Errorf("nach dem Fehler %d gebuchte Zeiten, erwartet 0", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE id = $1::uuid AND ended_at IS NULL AND duration_min IS NULL`, runID); n != 1 {
		t.Error("die Uhr läuft nach dem Fehler nicht wieder")
	}
	mu.Lock()
	defer mu.Unlock()
	// eigene: Stop + Reopen, Kollegin: Create + Delete – alles über die Schreibstelle
	if count[e.uid] != 2 || count[mate] != 2 {
		t.Errorf("Schreibstelle: eigene %d, Kollegin %d Aufrufe, erwartet je 2", count[e.uid], count[mate])
	}
}

// completionJSONReq: JSON an den Assistenten über den Router (mit Anmeldung per Cookie).
func (z *zeitEnv) completionJSONReq(path, body string, c *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	z.mux2.ServeHTTP(rec, req)
	return rec
}

// lockWaiters: Anfragen, die auf eine Zeile von time_entries oder die Sperre einer Person warten.
func (z *zeitEnv) lockWaiters() int {
	var n int
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT COUNT(*)::int FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock' AND pid <> pg_backend_pid()
		  AND (query LIKE '%time_entries%' OR query LIKE '%pg_advisory_xact_lock%')`).Scan(&n))
	return n
}

func (z *zeitEnv) waitLockWaiters(t *testing.T, what string, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for z.lockWaiters() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%s wartet nicht", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// lockOrderRound: eine Runde – laufende Uhr der Person anlegen, ihre Zeile festhalten, Weg a (Assistent bzw. Board)
// starten, warten, bis er wartet, dann den Start am Terminal; erst wenn beide warten, die Zeile freigeben.
func (z *zeitEnv) lockOrderRound(t *testing.T, i int, ref string, a func() *httptest.ResponseRecorder) (ra, rb *httptest.ResponseRecorder) {
	t.Helper()
	ctx := z.e.ctx
	runID := z.e.id(`INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', now() - interval '20 minutes') RETURNING id::text`, z.anna, ref)
	hold, err := z.e.pool.Begin(ctx)
	z.e.must(err)
	defer hold.Rollback(ctx) //nolint:errcheck // ein Abbruch lässt keine Sperre stehen (nach Commit wirkungslos)
	if _, err := hold.Exec(ctx, `SELECT 1 FROM time_entries WHERE id = $1::uuid FOR UPDATE`, runID); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); ra = a() }()
	z.waitLockWaiters(t, "Assistent/Board", 1)
	go func() { defer wg.Done(); rb = z.zeitStart(z.anna, "fault", z.fault) }()
	z.waitLockWaiters(t, "Terminal", 2)
	z.e.must(hold.Commit(ctx))
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("%d: hängt", i)
	}
	if rb.Code != http.StatusSeeOther {
		t.Fatalf("%d Terminal: %d %s", i, rb.Code, rb.Body.String())
	}
	if n := z.count(`time_entries WHERE id = $1::uuid AND ended_at IS NOT NULL`, runID); n != "1" {
		t.Fatalf("%d: Uhr nicht beendet", i)
	}
	// F15 (C7.w2): der Start am Terminal hat wirklich eine Arbeit an der Störung begonnen (nicht nur 303)
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ref_type = 'fault' AND ref_id = $2::uuid AND ended_at IS NULL`, z.anna, z.fault); n != "1" {
		t.Fatalf("%d: keine laufende Arbeit am Terminal an der gestarteten Störung (%s)", i, n)
	}
	// nächste Runde: Arbeit am Terminal weg, gebuchte Zeit einen Tag je Runde zurück (keine Überschneidung)
	z.e.exec(`DELETE FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
	z.e.exec(`UPDATE time_entries SET started_at = started_at - make_interval(days => $2), ended_at = ended_at - make_interval(days => $2)
		WHERE user_id = $1::uuid AND ended_at > now() - interval '2 hours'`, z.anna, i+1)
	return ra, rb
}

// Sperrreihenfolge: Der Assistent beendet die laufende Uhr, während am Terminal für dieselbe Person Arbeit beginnt
// (die die laufende Zeit beendet). Erst die Sperre der Person, dann die Zeile – sonst verklemmen sie sich (40P01).
func TestCompletionLockOrder(t *testing.T) {
	z := newZeitEnv(t, true)
	z.e.warm()
	c := z.pdhCookie(z.anna, "technician")
	t.Cleanup(func() {
		_, _ = z.e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
	})
	for i := 0; i < 10; i++ {
		a, _ := z.lockOrderRound(t, i, z.ticket, func() *httptest.ResponseRecorder {
			return z.completionJSONReq("/complete/ticket/"+z.ticket, `{"comment":"weiter","finish":false}`, c)
		})
		if a.Code != http.StatusOK || !strings.Contains(a.Body.String(), `"success":true`) {
			t.Fatalf("%d Assistent: %d %s", i, a.Code, a.Body.String())
		}
	}
}

// P2: Die eigene Uhr lief seit 3 h, eine alte eigene Buchung liegt aber in ihrer Mitte (Altbestand). Gebucht wird beim
// Beenden nur die freie Lücke (die letzte Stunde). Die Kollegin hat nur im weggefallenen Teil eine Buchung – sie
// bekommt die gekürzte Zeit der Uhr, der Assistent lehnt nicht mit der ganzen Laufzeit der Uhr ab.
func TestCompletionColleagueCheckUsesShortenedClock(t *testing.T) {
	e := rcWebSetup(t)
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	tk := e.tcTicket()
	mate := e.tcMate("Kai", "Kürzer")
	now := time.Now()
	e.tcBooked(e.uid, now.Add(-2*time.Hour), now.Add(-time.Hour))
	// Die Uhr ab vor 3 h widerspricht der Buchung oben – nur als Altzeile anlegbar (Auslöser nur in der eigenen
	// Transaktion aus: session_replication_role = replica).
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx) //nolint:errcheck
	var runID string
	if _, err := tx.Exec(e.ctx, `SET LOCAL session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', $3) RETURNING id::text`, e.uid, tk, now.Add(-3*time.Hour)).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.tcBooked(mate, now.Add(-3*time.Hour), now.Add(-150*time.Minute))
	body := map[string]any{"comment": "erledigt", "no_parts": true, "finish": true, "colleagues": []string{mate}}
	w := e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"closed":true`) {
		t.Fatalf("Abschluss: %d %s, erwartet 200 – die Kollegin ist nur im weggefallenen Teil belegt", w.Code, w.Body.String())
	}
	var rs, re time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, runID).Scan(&rs, &re); err != nil {
		t.Fatal(err)
	}
	if d := rs.Sub(now.Add(-time.Hour)); d < -time.Second || d > time.Second {
		t.Errorf("Uhr ab %v, erwartet gekürzt auf das Ende der alten Buchung %v", rs, now.Add(-time.Hour))
	}
	var ms, me time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE user_id = $1::uuid AND ref_id = $2::uuid`, mate, tk).Scan(&ms, &me); err != nil {
		t.Fatalf("Buchung der Kollegin: %v", err)
	}
	if !ms.Equal(rs) || !me.Equal(re) {
		t.Errorf("Kollegin %v–%v, erwartet die gekürzte Zeit der Uhr %v–%v", ms, me, rs, re)
	}
}

// P2, Gegenfall: Die Kollegin ist in der Zeit der Uhr belegt. Ohne Vorprüfung lehnt die Schreibstelle ab – 409 mit
// dem Satz samt Namen, die Uhr läuft wieder (Reopen), der Vorgang bleibt in seiner Spalte, keine Maßnahme.
func TestCompletionColleagueOverlapRunningClockReopens(t *testing.T) {
	e := rcWebSetup(t)
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	// G7: Zähl-Haken an der Schreibstelle – jedes Schreiben für die eigene Person (Stopp, Wiederöffnen) zählt
	var mu sync.Mutex
	var own []string
	e.h.time.Writer().SetAfterWrite(func(_ context.Context, _ pgx.Tx, uid string, _, to time.Time) error {
		if uid == e.uid {
			mu.Lock()
			own = append(own, to.Format(time.RFC3339Nano))
			mu.Unlock()
		}
		return nil
	})
	tk := e.tcTicket()
	mate := e.tcMate("Lea", "Belegt")
	now := time.Now()
	var runID string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO time_entries (id, user_id, ref_type, ref_id, description, started_at)
		VALUES (pdh_uuid_v7(), $1::uuid, 'ticket', $2::uuid, 'Uhr', $3) RETURNING id::text`, e.uid, tk, now.Add(-time.Hour)).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	e.tcBooked(mate, now.Add(-30*time.Minute), now.Add(-10*time.Minute))
	body := map[string]any{"comment": "erledigt", "no_parts": true, "target": "pending", "wait_until": "2099-01-02", "colleagues": []string{mate}}
	w := e.call(e.h.CompletionWeb, completionBody(body), "application/json", map[string]string{"type": "ticket", "id": tk})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Bei Lea Belegt überschneidet sich die Zeit mit einer Buchung von") {
		t.Fatalf("Kollegin belegt: %d %s, erwartet 409 mit dem Satz", w.Code, w.Body.String())
	}
	var end *time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT ended_at FROM time_entries WHERE id = $1::uuid`, runID).Scan(&end); err != nil || end != nil {
		t.Errorf("Uhr nicht wieder laufend: Ende %v (%v)", end, err)
	}
	// die Uhr wurde wirklich gestoppt und wieder geöffnet: genau zwei Schreibvorgänge der eigenen Person
	mu.Lock()
	writes := append([]string(nil), own...)
	mu.Unlock()
	if len(writes) != 2 {
		t.Errorf("%d Schreibvorgänge der eigenen Person an der Schreibstelle, erwartet 2 (Stopp, Wiederöffnen): %v", len(writes), writes)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM time_entries WHERE ref_id = $1::uuid AND user_id = '`+mate+`'::uuid`, tk); n != 0 {
		t.Errorf("%d Buchungen der Kollegin trotz Ablehnung", n)
	}
	if n := e.count(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, tk); n != 0 {
		t.Errorf("%d Maßnahmen trotz Ablehnung", n)
	}
	var st string
	if err := e.pool.QueryRow(e.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, tk).Scan(&st); err != nil || st != "open" {
		t.Errorf("Status %q (%v), erwartet open – Verschieben zurückgenommen", st, err)
	}
}
