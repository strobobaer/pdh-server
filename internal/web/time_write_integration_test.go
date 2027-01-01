//go:build integration

// Zeiterfassung in der Oberfläche (Zeit 1): Ablehnungen kommen mit dem Satz und passendem Status, beendete
// und vergessene Zeiten werden gemeldet (Kopfzeile X-PDH-Notice), nie der Wortlaut der Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestTime|TestFaultStartTime' ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/appsettings"
)

// twEnv: Handler mit Datenbank und den Wegen der Zeiterfassung.
type twEnv struct {
	*atEnv
	h    *Handler
	mux  chi.Router
	role string
}

func newTWEnv(t *testing.T) *twEnv {
	e := newATEnv(t)
	t.Chdir("../..")
	w := &twEnv{atEnv: e, role: "twtest" + e.sfx, h: &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool))}}
	w.h.time.SetWorkStopper(w.h.workStopForStart) // wie NewHandler: Start einer Zeit beendet die Arbeit am Terminal
	r := chi.NewRouter()
	r.Post("/time/start-web", w.h.TimeStartWeb)
	r.Post("/time/manual-web", w.h.TimeManualWeb)
	r.Get("/time/day", w.h.TimeDayWeb)
	r.Get("/time/refs", w.h.TimeRefsWeb)
	r.Post("/time/{id}/stop-web", w.h.TimeStopWeb)
	r.Post("/time/{id}/edit-web", w.h.TimeEditWeb)
	r.Delete("/time/{id}/delete-web", w.h.TimeDeleteWeb)
	r.Post("/time/{id}/confirm", w.h.TimeConfirmWeb)
	r.Post("/faults/{id}/time/start", w.h.FaultStartTime)
	r.Post("/tickets/{id}/time/start", w.h.TicketStartTime)
	r.Post("/tasks/{id}/time/start", w.h.TaskStartTime)
	w.mux = r
	return w
}

// person: Benutzer (Name „T U“) ohne eigene Rechte; seine Zeiten und Terminal-Arbeit räumt der Test auf.
func (w *twEnv) person(name string) string {
	w.t.Helper()
	uid := w.user(name, w.role, false)
	w.t.Cleanup(func() {
		bg := context.Background()
		_, _ = w.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
		_, _ = w.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, uid)
	})
	return uid
}

func (w *twEnv) req(uid, method, target string, form url.Values) *httptest.ResponseRecorder {
	w.t.Helper()
	return w.reqH(uid, method, target, form, nil)
}

// reqH: wie req, mit zusätzlichen Kopfzeilen (z. B. HX-Request wie htmx).
func (w *twEnv) reqH(uid, method, target string, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
	w.t.Helper()
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, withUser(r, &users.User{ID: uid, Role: users.Role(w.role)}))
	return rec
}

// ticketFor: ein Ticket, das u angelegt hat (beteiligt) – Zeit auf Vorgänge bucht nur, wer sie sehen darf.
func (w *twEnv) ticketFor(uid string) string {
	w.t.Helper()
	id := w.id(`INSERT INTO tickets (title, description, created_by) VALUES ($1, '', $2::uuid) RETURNING id::text`, "Zeit-Ticket "+w.sfx, uid)
	w.t.Cleanup(func() { _, _ = w.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, id) })
	return id
}

// target: Vorgang zum Weg /faults/, /tickets/ oder /tasks/ – auf einen, den es nicht gibt, wird nicht gebucht.
func (w *twEnv) target(p, uid string) string {
	w.t.Helper()
	table := strings.Trim(p, "/")
	id := w.id(`INSERT INTO `+table+` (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Zeit-Ziel "+w.sfx, uid)
	w.t.Cleanup(func() { _, _ = w.pool.Exec(context.Background(), `DELETE FROM `+table+` WHERE id = $1::uuid`, id) })
	return id
}

// entry legt eine Buchung direkt an (end nil = läuft).
func (w *twEnv) entry(uid, desc string, start time.Time, end *time.Time) string {
	w.t.Helper()
	return w.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, $3, $4, CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE EXTRACT(EPOCH FROM ($4::timestamptz - $3::timestamptz))::int / 60 END)
		RETURNING id::text`, uid, desc, start, end)
}

// legacy: Altzeile, die der Auslöser heute ablehnt – Auslöser nur innerhalb der eigenen Transaktion aus
// (SET LOCAL session_replication_role = replica, P4: keine Tabellensperre, andere Sitzungen sehen ihn nie aus).
func (w *twEnv) legacy(uid, desc string, start time.Time, end *time.Time) string {
	w.t.Helper()
	tx, err := w.pool.Begin(w.ctx)
	w.must(err)
	defer tx.Rollback(w.ctx) //nolint:errcheck
	_, err = tx.Exec(w.ctx, `SET LOCAL session_replication_role = replica`)
	w.must(err)
	var id string
	w.must(tx.QueryRow(w.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, $3, $4, CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE 0 END) RETURNING id::text`, uid, desc, start, end).Scan(&id))
	w.must(tx.Commit(w.ctx))
	return id
}

type twRow struct {
	start   time.Time
	end     *time.Time
	dur     *int
	desc    string
	running bool
}

func (w *twEnv) row(id string) twRow {
	w.t.Helper()
	var r twRow
	w.must(w.pool.QueryRow(w.ctx, `SELECT started_at, ended_at, duration_min, COALESCE(description,'') FROM time_entries WHERE id = $1::uuid`, id).
		Scan(&r.start, &r.end, &r.dur, &r.desc))
	r.running = r.end == nil
	return r
}

func (w *twEnv) n(q string, args ...any) int {
	w.t.Helper()
	var n int
	w.must(w.pool.QueryRow(w.ctx, `SELECT COUNT(*) FROM `+q, args...).Scan(&n))
	return n
}

func notice(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	s, err := url.PathUnescape(rec.Header().Get("X-PDH-Notice"))
	if err != nil {
		t.Fatalf("Kopfzeile nicht lesbar: %v", err)
	}
	return s
}

func local(t time.Time) string { return t.In(time.Local).Format("2006-01-02T15:04") }

// base: volle Stunde vor drei Tagen – Platz für Buchungen ohne Überschneidung mit „jetzt“.
func twBase() time.Time { return time.Now().Add(-72 * time.Hour).Truncate(time.Hour) }

// monthSlot: Beginn einer Buchung von einer Minute, die sicher im laufenden Monat liegt – auch am Monatsersten um
// 00:00 (Beginn und Ende dürfen bis zu 5 Minuten in der Zukunft liegen). i von 0 bis 3, ohne Überschneidung.
func monthSlot(i int) time.Time {
	return time.Now().Truncate(time.Minute).Add(time.Duration(i) * time.Minute)
}

// anyMonth: Die Person darf eigene Zeiten auch vor dem laufenden Monat ändern („Zeiten aller sehen“). Für Tests,
// die Tage oder Stunden in der Vergangenheit brauchen und nicht dieses Recht prüfen – sonst wären sie am Monatsanfang rot.
func (w *twEnv) anyMonth(uid string) {
	w.t.Helper()
	w.grant(uid, "timetracking.view_all", "", true)
	w.warm()
}

func tptr(t time.Time) *time.Time { return &t }

func TestTimeStartWebStopsRunning(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twsr")
	old := w.entry(u, "Montage", time.Now().Add(-30*time.Minute), nil)
	rec := w.req(u, "POST", "/time/start-web", url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}, "description": {"Neu"}})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("Start: %d %s", rec.Code, rec.Body.String())
	}
	if got := notice(t, rec); got != "Die laufende Zeit „Montage“ wurde beendet." {
		t.Errorf("Hinweis: %q", got)
	}
	if w.row(old).running {
		t.Error("alte Zeit läuft noch")
	}
	if n := w.n(`time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, u); n != 1 {
		t.Errorf("laufende Zeiten: %d", n)
	}
}

func TestTimeStartWebStaleRegular(t *testing.T) {
	w := newTWEnv(t)
	w.keepTimeRegular()
	w.setting(appsettings.KeyTimeRegularDayMinutes, "480")
	u := w.person("twst")
	old := w.entry(u, "Montage", time.Now().Add(-72*time.Hour), nil)
	rec := w.req(u, "POST", "/time/start-web", url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("Start: %d %s", rec.Code, rec.Body.String())
	}
	if got := notice(t, rec); !strings.Contains(got, "gebucht wurden nur 8:00 h bis zur Regelarbeitszeit") || !strings.HasPrefix(got, "Die Zeit „Montage“ lief seit ") {
		t.Errorf("Hinweis: %q", got)
	}
	r := w.row(old)
	if r.dur == nil || *r.dur != 480 || !strings.Contains(r.desc, timecheck.StaleNote) {
		t.Errorf("alte Zeile: %+v", r)
	}
}

func TestTimeStartWebTwice(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twtw")
	form := url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}}
	if rec := w.req(u, "POST", "/time/start-web", form); rec.Code != http.StatusNoContent || notice(t, rec) != "" {
		t.Fatalf("erster Start: %d %q", rec.Code, notice(t, rec))
	}
	rec := w.req(u, "POST", "/time/start-web", form)
	if rec.Code != http.StatusNoContent || notice(t, rec) != "Die Zeit läuft schon." {
		t.Errorf("zweiter Start: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
	if n := w.n(`time_entries WHERE user_id = $1::uuid`, u); n != 1 {
		t.Errorf("Zeilen: %d", n)
	}
	// Störung, Ticket, Aufgabe: dasselbe – der Hinweis steht im Baustein und in der Kopfzeile
	for _, p := range []string{"/faults/", "/tickets/", "/tasks/"} {
		ref := w.target(p, u)
		if rec := w.req(u, "POST", p+ref+"/time/start", nil); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
		rec := w.req(u, "POST", p+ref+"/time/start", nil)
		if rec.Code != http.StatusOK || notice(t, rec) != "Die Zeit läuft schon." || !strings.Contains(rec.Body.String(), "Die Zeit läuft schon.") {
			t.Errorf("%s zweimal: %d %q %s", p, rec.Code, notice(t, rec), rec.Body.String())
		}
	}
	// ein Start an anderer Stelle beendet die laufende Aufgabenzeit und sagt es
	rec = w.req(u, "POST", "/tickets/"+w.ticketFor(u)+"/time/start", nil)
	if rec.Code != http.StatusOK || notice(t, rec) != "Die laufende Zeit „Bearbeitung“ wurde beendet." || !strings.Contains(rec.Body.String(), "„Bearbeitung“ wurde beendet") {
		t.Errorf("Wechsel: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
}

func TestTimeManualWebOverlap(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twmo")
	w.anyMonth(u)
	b := twBase()
	w.entry(u, "Vorher", b, tptr(b.Add(time.Hour)))
	form := func(s, e time.Time) url.Values {
		return url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}, "started_at": {local(s)}, "ended_at": {local(e)}}
	}
	rec := w.req(u, "POST", "/time/manual-web", form(b.Add(30*time.Minute), b.Add(90*time.Minute)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Die Zeit überschneidet sich mit deiner Buchung von ") {
		t.Errorf("Überschneidung: %d %s", rec.Code, rec.Body.String())
	}
	rec = w.req(u, "POST", "/time/manual-web", form(time.Now().Add(time.Hour), time.Now().Add(2*time.Hour)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "höchstens 5 Minuten in der Zukunft") {
		t.Errorf("Zukunft: %d %s", rec.Code, rec.Body.String())
	}
	if n := w.n(`time_entries WHERE user_id = $1::uuid`, u); n != 1 {
		t.Errorf("Zeilen: %d", n)
	}
	if rec := w.req(u, "POST", "/time/manual-web", form(b.Add(time.Hour), b.Add(2*time.Hour))); rec.Code != http.StatusNoContent {
		t.Errorf("anschließend: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeEditWebOverlap(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twed")
	w.anyMonth(u)
	b := twBase()
	a := w.entry(u, "A", b, tptr(b.Add(time.Hour)))
	w.entry(u, "B", b.Add(2*time.Hour), tptr(b.Add(3*time.Hour)))
	before := w.row(a)
	// Zeit 1 (7b): eine Überschneidung wird eingepasst – abgelehnt wird nur, wenn nichts frei ist
	rec := w.req(u, "POST", "/time/"+a+"/edit-web", url.Values{"description": {"A2"}, "started_at": {local(b.Add(2 * time.Hour))}, "ended_at": {local(b.Add(3 * time.Hour))}})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Die Zeit überschneidet sich mit deiner Buchung von ") {
		t.Errorf("Überschneidung: %d %s", rec.Code, rec.Body.String())
	}
	if after := w.row(a); !after.start.Equal(before.start) || !after.end.Equal(*before.end) || after.desc != "A" {
		t.Errorf("Zeile geändert: %+v", after)
	}
	// Altzeile mit Ende vor Beginn: nur den Text ändern geht
	old := w.legacy(u, "alt", b.Add(6*time.Hour), tptr(b.Add(5*time.Hour)))
	rec = w.req(u, "POST", "/time/"+old+"/edit-web", url.Values{"description": {"alt, berichtigt"}, "started_at": {local(b.Add(6 * time.Hour))}, "ended_at": {local(b.Add(5 * time.Hour))}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Gespeichert") || w.row(old).desc != "alt, berichtigt" {
		t.Errorf("Altzeile Text: %d %s", rec.Code, rec.Body.String())
	}
	// eine gültige Änderung geht weiter
	rec = w.req(u, "POST", "/time/"+a+"/edit-web", url.Values{"description": {"A3"}, "started_at": {local(b)}, "ended_at": {local(b.Add(110 * time.Minute))}})
	if rec.Code != http.StatusOK || w.row(a).desc != "A3" {
		t.Errorf("gültig: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeEditWebOtherPersonText(t *testing.T) {
	w := newTWEnv(t)
	o := w.person("twop")
	boss := w.person("twbo")
	w.grant(boss, "timetracking.view_all", "", true)
	w.warm()
	b := twBase()
	a := w.entry(o, "A", b, tptr(b.Add(time.Hour)))
	w.entry(o, "B", b.Add(2*time.Hour), tptr(b.Add(3*time.Hour)))
	rec := w.req(boss, "POST", "/time/"+a+"/edit-web", url.Values{"started_at": {local(b.Add(2 * time.Hour))}, "ended_at": {local(b.Add(3 * time.Hour))}}) // nichts frei (7b)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Bei T U überschneidet sich die Zeit mit einer Buchung von ") {
		t.Errorf("fremde Zeit: %d %s", rec.Code, rec.Body.String())
	}
}

// Das Formular kennt nur Minuten: Nur den Text ändern verschiebt eine Zeit mit Sekunden nicht – sonst stieße
// sie an die direkt davor endende Buchung (Start mit Beenden der laufenden Zeit endet auf die Sekunde).
func TestTimeEditWebKeepsSeconds(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twks")
	w.anyMonth(u)
	b := twBase()
	cut := b.Add(time.Hour + 30*time.Second)
	w.entry(u, "davor", b, tptr(cut))
	a := w.entry(u, "danach", cut, tptr(b.Add(2*time.Hour+15*time.Second)))
	rec := w.req(u, "POST", "/time/"+a+"/edit-web", url.Values{"description": {"danach, berichtigt"}, "started_at": {local(cut)}, "ended_at": {local(b.Add(2 * time.Hour))}})
	if rec.Code != http.StatusOK {
		t.Fatalf("nur Text: %d %s", rec.Code, rec.Body.String())
	}
	if r := w.row(a); !r.start.Equal(cut) || !r.end.Equal(b.Add(2*time.Hour+15*time.Second)) || r.desc != "danach, berichtigt" {
		t.Errorf("Zeiten verschoben: %+v", r)
	}
}

// Bestätigen läuft über die Schreibstelle: nur die eigene, unbestätigte Buchung, sonst „Eintrag nicht gefunden“.
func TestTimeConfirmWeb(t *testing.T) {
	w := newTWEnv(t)
	u, other := w.person("twcf"), w.person("twcx")
	b := twBase()
	id := w.entry(u, "gelb", b, tptr(b.Add(time.Hour)))
	w.exec(`UPDATE time_entries SET pending = true WHERE id = $1::uuid`, id)
	if rec := w.req(other, "POST", "/time/"+id+"/confirm", nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Eintrag nicht gefunden") {
		t.Errorf("fremd: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.req(u, "POST", "/time/"+id+"/confirm", nil); rec.Code != http.StatusOK || w.n(`time_entries WHERE id = $1::uuid AND NOT pending`, id) != 1 {
		t.Errorf("eigene: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.req(u, "POST", "/time/"+id+"/confirm", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("zweimal: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTimeStopWebReportsError(t *testing.T) {
	w := newTWEnv(t)
	o, other := w.person("twso"), w.person("twsx")
	run := w.entry(o, "Montage", time.Now().Add(-20*time.Minute), nil)
	rec := w.req(other, "POST", "/time/"+run+"/stop-web", nil)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Zeit gestoppt") || !w.row(run).running {
		t.Errorf("fremde Zeit: %d %s", rec.Code, rec.Body.String())
	}
	// fremd, unbekannt und ungültig: derselbe Satz wie beim Ändern und Löschen (errTimeEntryHidden), 404
	for what, id := range map[string]string{"fremd": run, "unbekannt": newRefUUID(), "ungültig": "kaputt"} {
		rec := w.req(other, "POST", "/time/"+id+"/stop-web", nil)
		head, _ := url.PathUnescape(rec.Header().Get("X-PDH-Error"))
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), errTimeEntryHidden) || head != errTimeEntryHidden {
			t.Errorf("%s: %d %q %s", what, rec.Code, head, rec.Body.String())
		}
	}
	if rec := w.req(o, "POST", "/time/"+run+"/stop-web", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Zeit gestoppt") || w.row(run).running {
		t.Errorf("eigene Zeit: %d %s", rec.Code, rec.Body.String())
	}
	rec = w.req(o, "POST", "/time/"+run+"/stop-web", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Die Zeit läuft nicht mehr.") {
		t.Errorf("zweimal: %d %s", rec.Code, rec.Body.String())
	}
	// gekürzt: die laufende Zeit begann vor einer schon gebuchten Strecke
	b := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)
	w.entry(o, "davor", b, tptr(b.Add(time.Hour)))
	run2 := w.legacy(o, "Lauf", b.Add(30*time.Minute), nil) // läuft seit einer Zeit, die schon gebucht ist (Altbestand)
	rec = w.req(o, "POST", "/time/"+run2+"/stop-web", nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(notice(t, rec), "Gebucht wurden nur ") {
		t.Errorf("gekürzt: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
}

// Zeit 1 (Aufgabe 6): Start an Störung, Ticket oder Aufgabe beendet die laufende Arbeit am Terminal – gebucht
// bis jetzt, der Hinweis nennt sie (vorher: Ablehnung „überschneidet sich mit deiner laufenden Arbeit“).
func TestFaultStartTimeShowsSentence(t *testing.T) {
	w := newTWEnv(t)
	plant := w.infra("TW-Anlage ", "", "")
	for i, p := range []string{"/faults/", "/tickets/", "/tasks/"} {
		u := w.person("twfs" + strconv.Itoa(i))
		w.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, infrastructure_id, title, started_at) VALUES ($1::uuid, 'plant', $2::uuid, $2::uuid, 'Rüsten', now() - interval '10 minutes')`, u, plant)
		ref := w.target(p, u)
		rec := w.req(u, "POST", p+ref+"/time/start", nil)
		body := rec.Body.String()
		note, _ := url.PathUnescape(rec.Header().Get("X-PDH-Notice"))
		if rec.Code != http.StatusOK || rec.Header().Get("X-PDH-Error") != "" || !strings.Contains(body, "Zeit gestartet") ||
			!strings.Contains(note, "Die laufende Arbeit am Terminal „Rüsten“ wurde beendet.") || !strings.Contains(body, "Die laufende Arbeit am Terminal") {
			t.Errorf("%s: %d Hinweis %q %s", p, rec.Code, note, body)
		}
		if w.n(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, u) != 0 {
			t.Errorf("%s: Arbeit läuft weiter", p)
		}
		var mins int
		if err := w.pool.QueryRow(w.ctx, `SELECT t.duration_min FROM work_sessions s JOIN time_entries t ON t.id = s.time_entry_id WHERE s.user_id = $1::uuid`, u).Scan(&mins); err != nil || mins < 9 || mins > 11 {
			t.Errorf("%s: Arbeit gebucht %d min (%v)", p, mins, err)
		}
		if n := w.n(`time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, u); n != 1 {
			t.Errorf("%s: neue Zeit läuft nicht (%d)", p, n)
		}
	}
}

// Unter htmx (HX-Request) kommt eine Ablehnung mit 200, damit htmx den Baustein mit dem Satz einsetzt; die
// Kopfzeile X-PDH-Error macht sie für die Statusleiste zur Ablehnung. Ohne htmx bleibt der Status.
func TestTimeRefusalHtmxReadable(t *testing.T) {
	w := newTWEnv(t)
	u, other := w.person("twhx"), w.person("twhy")
	now := time.Now()
	w.entry(u, "belegt", now.Add(-10*time.Minute), tptr(now.Add(4*time.Minute))) // jeder Start jetzt überschneidet sich
	hx := map[string]string{"HX-Request": "true"}
	for _, p := range []string{"/faults/", "/tickets/", "/tasks/"} {
		target := p + newRefUUID() + "/time/start"
		rec := w.reqH(u, "POST", target, nil, hx)
		head, _ := url.PathUnescape(rec.Header().Get("X-PDH-Error"))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Die Zeit überschneidet sich mit deiner Buchung") || !strings.Contains(head, "überschneidet sich") {
			t.Errorf("%s htmx: %d %q %s", p, rec.Code, head, rec.Body.String())
		}
		if rec := w.req(u, "POST", target, nil); rec.Code != http.StatusConflict {
			t.Errorf("%s ohne htmx: %d", p, rec.Code)
		}
	}
	run := w.entry(other, "Montage", now.Add(-20*time.Minute), nil)
	rec := w.reqH(u, "POST", "/time/"+run+"/stop-web", nil, hx)
	head, _ := url.PathUnescape(rec.Header().Get("X-PDH-Error"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), errTimeEntryHidden) || head != errTimeEntryHidden || !w.row(run).running {
		t.Errorf("Stopp fremd htmx: %d %q %s", rec.Code, head, rec.Body.String())
	}
	if n := w.n(`time_entries WHERE user_id = $1::uuid`, u); n != 1 {
		t.Errorf("trotz Ablehnung gebucht: %d", n)
	}
}

// Kein Weg zeigt den Wortlaut der Datenbank – weder im Text noch in den Kopfzeilen.
func TestTimeRefusalNeverDatabaseText(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twnd")
	w.anyMonth(u)
	b := twBase()
	a := w.entry(u, "A", b, tptr(b.Add(time.Hour)))
	w.entry(u, "B", b.Add(2*time.Hour), tptr(b.Add(3*time.Hour)))
	bad := "kaputt"
	cases := []struct {
		name, method, target string
		form                 url.Values
	}{
		{"Start ungültiger Bezug", "POST", "/time/start-web", url.Values{"ref_type": {"ticket"}, "ref_id": {bad}}},
		{"Start unbekannte Art", "POST", "/time/start-web", url.Values{"ref_type": {"quatsch"}, "ref_id": {newRefUUID()}}},
		{"manuell ungültiger Bezug", "POST", "/time/manual-web", url.Values{"ref_type": {"ticket"}, "ref_id": {bad}, "started_at": {local(b.Add(5 * time.Hour))}, "ended_at": {local(b.Add(6 * time.Hour))}}},
		{"manuell Überschneidung", "POST", "/time/manual-web", url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}, "started_at": {local(b)}, "ended_at": {local(b.Add(30 * time.Minute))}}},
		{"Stopp ungültig", "POST", "/time/" + bad + "/stop-web", nil},
		{"Stopp beendet", "POST", "/time/" + a + "/stop-web", nil},
		{"Ändern ungültig", "POST", "/time/" + bad + "/edit-web", url.Values{"started_at": {local(b)}}},
		{"Ändern ohne freie Lücke", "POST", "/time/" + a + "/edit-web", url.Values{"started_at": {local(b.Add(2 * time.Hour))}, "ended_at": {local(b.Add(3 * time.Hour))}}},
		{"Löschen ungültig", "DELETE", "/time/" + bad + "/delete-web", nil},
		{"Bestätigen ungültig", "POST", "/time/" + bad + "/confirm", nil},
		{"Störung", "POST", "/faults/" + bad + "/time/start", nil},
		{"Ticket", "POST", "/tickets/" + bad + "/time/start", nil},
		{"Aufgabe", "POST", "/tasks/" + bad + "/time/start", nil},
	}
	for _, c := range cases {
		rec := w.req(u, c.method, c.target, c.form)
		head, _ := url.PathUnescape(rec.Header().Get("X-PDH-Error"))
		note, _ := url.PathUnescape(rec.Header().Get("X-PDH-Notice"))
		all := rec.Body.String() + "\n" + head + "\n" + note
		if rec.Code < 400 {
			t.Errorf("%s: keine Ablehnung (%d) %s", c.name, rec.Code, all)
		}
		for _, bad := range []string{"SQLSTATE", "ERROR:", "FEHLER:", "pdh_time_hard_rules", "invalid input syntax"} {
			if strings.Contains(all, bad) {
				t.Errorf("%s: %q in der Antwort: %s", c.name, bad, all)
			}
		}
	}
}

// Zeit 1 (7b): Eine Korrektur, die sich überschneidet, wird in die längste freie Strecke eingepasst; der Hinweis
// nennt die gebuchte Strecke.
func TestTimeEditWebFits(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twfit")
	w.anyMonth(u)
	b := twBase()
	w.entry(u, "A", b.Add(2*time.Hour), tptr(b.Add(210*time.Minute)))
	bid := w.entry(u, "B", b, tptr(b.Add(time.Hour)))
	rec := w.req(u, "POST", "/time/"+bid+"/edit-web", url.Values{"description": {"B2"}, "started_at": {local(b)}, "ended_at": {local(b.Add(4 * time.Hour))}})
	span := timeSpanText("de", b, tptr(b.Add(2*time.Hour)))
	if rec.Code != http.StatusOK || rec.Header().Get("X-PDH-Error") != "" {
		t.Fatalf("eingepasst: %d %s", rec.Code, rec.Body.String())
	}
	if got := notice(t, rec); got != "Die Zeit wurde in die freie Lücke eingepasst: gebucht ist "+span+"." {
		t.Errorf("Hinweis: %q", got)
	}
	if body := rec.Body.String(); !strings.Contains(body, "Gespeichert – eingepasst: "+span) {
		t.Errorf("Baustein: %s", body)
	}
	if r := w.row(bid); !r.start.Equal(b) || r.end == nil || !r.end.Equal(b.Add(2*time.Hour)) || r.dur == nil || *r.dur != 120 || r.desc != "B2" {
		t.Errorf("Zeile: %+v", r)
	}
	// ohne Überschneidung: kein Hinweis, Baustein „Gespeichert“
	rec = w.req(u, "POST", "/time/"+bid+"/edit-web", url.Values{"started_at": {local(b)}, "ended_at": {local(b.Add(90 * time.Minute))}})
	if rec.Code != http.StatusOK || notice(t, rec) != "" || !strings.Contains(rec.Body.String(), ">Gespeichert<") {
		t.Errorf("frei: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
}

// Nichts frei: Ablehnung mit dem Satz (unter htmx 200 mit X-PDH-Error, sonst 409), nichts geändert, nie der Name
// des Auslösers.
func TestTimeEditWebNoGap(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twnog")
	w.anyMonth(u)
	b := twBase()
	a := w.entry(u, "A", b, tptr(b.Add(time.Hour)))
	w.entry(u, "B", b.Add(2*time.Hour), tptr(b.Add(3*time.Hour)))
	form := url.Values{"description": {"A2"}, "started_at": {local(b.Add(2 * time.Hour))}, "ended_at": {local(b.Add(3 * time.Hour))}}
	rec := w.reqH(u, "POST", "/time/"+a+"/edit-web", form, map[string]string{"HX-Request": "true"})
	head, _ := url.PathUnescape(rec.Header().Get("X-PDH-Error"))
	if rec.Code != http.StatusOK || !strings.HasPrefix(head, "Keine freie Lücke – im gewünschten Zeitraum ist schon alles gebucht. ") ||
		!strings.Contains(rec.Body.String(), "Keine freie Lücke") || notice(t, rec) != "" {
		t.Errorf("htmx: %d %q %s", rec.Code, head, rec.Body.String())
	}
	rec2 := w.req(u, "POST", "/time/"+a+"/edit-web", form)
	if rec2.Code != http.StatusConflict || !strings.Contains(rec2.Body.String(), "Keine freie Lücke") {
		t.Errorf("ohne htmx: %d %s", rec2.Code, rec2.Body.String())
	}
	for _, all := range []string{rec.Body.String() + head, rec2.Body.String()} {
		if strings.Contains(all, "pdh_time_hard_rules") || strings.Contains(all, "SQLSTATE") {
			t.Errorf("Wortlaut der Datenbank: %s", all)
		}
	}
	if r := w.row(a); !r.start.Equal(b) || !r.end.Equal(b.Add(time.Hour)) || r.desc != "A" {
		t.Errorf("Zeile geändert: %+v", r)
	}
}

// Unter htmx wird nur eine Ablehnung (database.Refusal) zu 200 mit X-PDH-Error; ein echter Fehler der
// Schreibstelle bleibt 500, und die Zeile bleibt.
func TestTimeEditWebHtmxErrorStays500(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("tw500")
	w.anyMonth(u)
	b := twBase()
	a := w.entry(u, "A", b, tptr(b.Add(time.Hour)))
	w.h.time.Writer().SetAfterWrite(func(context.Context, pgx.Tx, string, time.Time, time.Time) error {
		return errors.New("kaputt intern")
	})
	form := url.Values{"started_at": {local(b)}, "ended_at": {local(b.Add(30 * time.Minute))}}
	rec := w.reqH(u, "POST", "/time/"+a+"/edit-web", form, map[string]string{"HX-Request": "true"})
	head, _ := url.PathUnescape(rec.Header().Get("X-PDH-Error"))
	// F15 (C5.w5): weder der Datenbanktext noch der Text des inneren Fehlers erscheint (Körper und Kopfzeile)
	if all := strings.ToLower(rec.Body.String() + head); rec.Code != http.StatusInternalServerError ||
		strings.Contains(all, "sqlstate") || strings.Contains(all, "kaputt intern") {
		t.Errorf("htmx, echter Fehler: %d %q %s", rec.Code, head, rec.Body.String())
	}
	if r := w.row(a); !r.start.Equal(b) || r.end == nil || !r.end.Equal(b.Add(time.Hour)) {
		t.Errorf("Zeile geändert: %+v", r)
	}
}

// Archivierter Vorgang (mit Recht und Grund): Der Verlauf nennt die gebuchten, nicht die eingegebenen Zeiten.
func TestTimeEditWebArchivedHistoryFitted(t *testing.T) {
	g := newGuardFx(t)
	g.h.hasPermHook = func(_ *http.Request, p string) bool { return true }
	a := g.arch["ticket"]
	entry := g.timeEntry("ticket", a) // 02.11.2026 08:00–09:00
	g.must2(g.pool.Exec(g.ctx, `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', $2::uuid, '2026-11-02 09:15+01', '2026-11-02 09:30+01', 15)`, g.uid, g.done["ticket"]))
	f := url.Values{"started_at": {"2026-11-02T08:00"}, "ended_at": {"2026-11-02T11:00"}, "reason": {"Stempeluhr falsch"}}
	rec := g.call(g.h.TimeEditWeb, "POST", "/time/"+entry+"/edit-web", map[string]string{"id": entry}, f, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "eingepasst") {
		t.Fatalf("Ändern: %d %s", rec.Code, rec.Body.String())
	}
	var oldV, newV string
	g.must(g.pool.QueryRow(g.ctx, `SELECT old_value, new_value FROM record_history WHERE ref_type = 'ticket' AND ref_id = $1::uuid
		AND message = 'Zeitbuchung geändert: Stempeluhr falsch' ORDER BY created_at DESC LIMIT 1`, a).Scan(&oldV, &newV))
	if newV != "02.11.2026 09:30–11:00" || oldV != "02.11.2026 08:00–09:00" {
		t.Errorf("Verlauf: %q → %q", oldV, newV)
	}
	var dur int
	g.must(g.pool.QueryRow(g.ctx, `SELECT duration_min FROM time_entries WHERE id = $1::uuid`, entry).Scan(&dur))
	if dur != 90 {
		t.Errorf("Dauer: %d", dur)
	}
}

// F11: Nach dem Festschreiben der Buchung nie 500. Ein erneuter Start auf dieselbe laufende Zeit setzt die Tätigkeit
// nach; scheitert das Setzen der Tätigkeit, kommt Erfolg mit dem Hinweis „Tätigkeit nicht gespeichert“.
func TestTimeStartWebActivityAfterCommit(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("twact")
	w.anyMonth(u)
	act := w.id(`INSERT INTO cost_activities (number, name, created_by) VALUES ('F11', 'Nachsetzen', $1::uuid) RETURNING id::text`, u)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = w.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, u)
		_, _ = w.pool.Exec(bg, `DELETE FROM cost_activities WHERE id = $1::uuid`, act)
	})
	ref := w.ticketFor(u)
	form := url.Values{"ref_type": {"ticket"}, "ref_id": {ref}}
	if rec := w.req(u, "POST", "/time/start-web", form); rec.Code != http.StatusNoContent {
		t.Fatalf("erster Start: %d %s", rec.Code, rec.Body.String())
	}
	form.Set("activity_id", act)
	rec := w.req(u, "POST", "/time/start-web", form)
	if rec.Code != http.StatusNoContent || notice(t, rec) != "Die Zeit läuft schon." {
		t.Fatalf("zweiter Start mit Tätigkeit: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
	if n := w.n(`time_entries WHERE user_id = $1::uuid AND ended_at IS NULL AND activity_id = $2::uuid`, u, act); n != 1 {
		t.Errorf("Tätigkeit an der laufenden Zeit nicht nachgesetzt (%d)", n)
	}

	// Setzen der Tätigkeit scheitert nach dem Festschreiben: Erfolg mit Hinweis, Buchung bleibt
	old := setTimeActivityAfter
	setTimeActivityAfter = func(*Handler, context.Context, string, string) error { return errors.New("kaputt intern") }
	t.Cleanup(func() { setTimeActivityAfter = old })
	b := twBase()
	man := url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}, "activity_id": {act},
		"started_at": {b.Add(-5 * time.Hour).Format("2006-01-02T15:04")}, "ended_at": {b.Add(-4 * time.Hour).Format("2006-01-02T15:04")}}
	rec = w.req(u, "POST", "/time/manual-web", man)
	if rec.Code != http.StatusNoContent || !strings.Contains(notice(t, rec), "Tätigkeit nicht gespeichert") ||
		strings.Contains(rec.Body.String()+notice(t, rec), "kaputt intern") {
		t.Errorf("manuell, Tätigkeit scheitert: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
	if n := w.n(`time_entries WHERE user_id = $1::uuid AND ended_at IS NOT NULL AND ref_id = $2::uuid`, u, man.Get("ref_id")); n != 1 {
		t.Errorf("manuelle Buchung fehlt (%d)", n)
	}
	rec = w.req(u, "POST", "/time/start-web", url.Values{"ref_type": {"ticket"}, "ref_id": {w.ticketFor(u)}, "activity_id": {act}})
	if rec.Code != http.StatusNoContent || !strings.Contains(notice(t, rec), "Tätigkeit nicht gespeichert") ||
		!strings.Contains(notice(t, rec), "wurde beendet") {
		t.Errorf("Start, Tätigkeit scheitert: %d %q %s", rec.Code, notice(t, rec), rec.Body.String())
	}
}
