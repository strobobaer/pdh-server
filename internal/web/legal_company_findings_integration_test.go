//go:build integration

package web

// Betriebliche Pflichten: Befunde der Prüfung vom 29.12.2026.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// stand: der Stand der Vorschrift, den das Formular action zeigt ("" = kein Formular).
func (e *companyEnv) stand(uid, id, action string) string {
	_, _, page := e.call("GET", uid, companyURL+"/"+id, nil)
	_, form, _ := strings.Cut(page, `action="`+companyURL+"/"+id+"/"+action+`"`)
	form, _, _ = strings.Cut(form, "</form>")
	if m := regexp.MustCompile(`name="stand" value="([^"]*)"`).FindStringSubmatch(form); m != nil {
		return m[1]
	}
	return ""
}

func (e *companyEnv) done(uid, id string, f url.Values, files ...string) (int, string, string) {
	e.t.Helper()
	return e.send(uid, companyURL+"/"+id+"/erledigt", f, files...)
}

// Ein alter Nachweis zieht die gesetzte Frist nicht zurück; die Seite sagt es.
func TestLegalCompanyOldProofKeepsDue(t *testing.T) {
	e := newCompanyEnv(t)
	due := companyDay(200)
	id := e.make("Altnachweis", e.dA, due, false, e.helper)
	code, loc, body := e.done(e.helper, id, e.doneForm(id, companyDay(-700), "done"))
	e.want("alter Nachweis", code, 303, body)
	if e.logs(id) != 1 || e.due(id) != due {
		t.Errorf("%d Nachweise, Frist %s statt %s", e.logs(id), e.due(id), due)
	}
	_, _, page := e.call("GET", e.helper, strings.TrimSuffix(loc, "#nachweise"), nil)
	if !strings.Contains(page, "Die Frist bleibt stehen") {
		t.Errorf("Hinweis fehlt nach %s", loc)
	}
	// danach normal erledigt: die Frist rückt weiter, ohne Hinweis
	code, loc, body = e.done(e.helper, id, e.doneForm(id, companyDay(0), "done"))
	e.want("erledigt", code, 303, body)
	if e.due(id) <= due || !strings.Contains(loc, "ok=done#") {
		t.Errorf("Frist %s, %s", e.due(id), loc)
	}
}

// Dasselbe Formular mit anderem Inhalt ist kein Doppelklick.
func TestLegalCompanyDoneTokenContent(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Kennung", e.dA, companyDay(3), false, e.helper)
	f := e.doneForm(id, companyDay(0), "partial")
	code, _, body := e.done(e.helper, id, f, "liste.txt", "Namen")
	e.want("speichern", code, 303, body)
	code, _, body = e.done(e.helper, id, f, "liste.txt", "Namen")
	e.want("Doppelklick", code, 303, body)
	for what, x := range map[string]struct {
		field, val string
		files      []string
	}{
		"Tag": {"done_on", companyDay(-1), []string{"liste.txt", "Namen"}}, "Ergebnis": {"result", "done", []string{"liste.txt", "Namen"}},
		"Notiz": {"note", "andere Notiz", []string{"liste.txt", "Namen"}}, "Dateiinhalt": {"note", "12 Personen", []string{"liste.txt", "nameN"}},
		"Dateiname": {"note", "12 Personen", []string{"liste2.txt", "Namen"}}, "ohne Datei": {"note", "12 Personen", nil},
	} {
		g := url.Values{}
		for k, v := range f {
			g[k] = v
		}
		g.Set(x.field, x.val)
		code, _, body := e.done(e.helper, id, g, x.files...)
		if code != 409 || !strings.Contains(body, "schon gespeichert") || e.logs(id) != 1 || e.files(id) != 1 || e.onDisk() != 1 {
			t.Errorf("%s geändert: HTTP %d, %d Nachweise, %d Dateien", what, code, e.logs(id), e.files(id))
		}
		if what == "Notiz" && (!strings.Contains(body, "andere Notiz") || strings.Contains(body, f.Get("token"))) {
			t.Error("Eingaben verloren oder alte Kennung noch im Formular")
		}
	}
}

// Abteilung mit betrieblicher Pflicht löschen: Klartext mit Zahl und Weg, auch bei einer beendeten Pflicht.
func TestLegalCompanyDepartmentDelete(t *testing.T) {
	e := newCompanyEnv(t)
	admin := e.user("lcdd", "admin", false)
	e.warm()
	asAdmin := func(method, path string) *http.Request {
		r := e.req(method, path, admin, url.Values{})
		return r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: admin, Role: "admin"}))
	}
	del := func(dept string) string {
		rt := chi.NewRouter()
		rt.Post("/admin/departments/{id}/delete", e.h.DepartmentDeleteWeb)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, asAdmin("POST", "/admin/departments/"+dept+"/delete"))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("löschen: HTTP %d %.200s", w.Code, w.Body.String())
		}
		return w.Header().Get("Location")
	}
	e.make("Offen", e.dA, "", false)
	ended := e.make("Beendet", e.dA, "", false)
	e.exec(`UPDATE legal_duties SET ended_at = now(), end_reason = 'x' WHERE id = $1::uuid`, ended)
	loc, err := url.Parse(del(e.dA))
	e.must(err)
	msg := loc.Query().Get("err")
	if !strings.Contains(msg, "2 betriebliche Pflichten") || !strings.Contains(msg, "1 beendet") || !strings.Contains(msg, "wieder aufnehmen") || strings.Contains(msg, "SQLSTATE") {
		t.Errorf("Meldung: %q", msg)
	}
	w := httptest.NewRecorder()
	e.h.OrgUnitsPage(w, asAdmin("GET", loc.RequestURI()))
	for _, want := range []string{companyURL + "?abt=" + e.dA, companyURL + "?filter=beendet&amp;abt=" + e.dA} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("Link fehlt: %s", want)
		}
	}
	// andere Datenbankfehler bleiben ebenfalls unter Verschluss
	if s := del("kein-uuid"); strings.Contains(s, "SQLSTATE") {
		t.Errorf("Datenbanktext: %s", s)
	}
	if e.n(`SELECT count(*) FROM departments WHERE id = $1::uuid`, e.dA) != 1 {
		t.Error("Abteilung gelöscht")
	}
}

// Zwei gleiche Formulare legen eine Pflicht an; dieselbe Kennung mit anderem Inhalt wird gemeldet.
func TestLegalCompanyCreateOnce(t *testing.T) {
	e := newCompanyEnv(t)
	_, _, page := e.call("GET", e.editor, companyURL+"/neu?vorschrift="+e.src, nil)
	if !regexp.MustCompile(`name="token" value="[0-9a-f-]{36}"`).MatchString(page) {
		t.Error("Formular ohne Kennung")
	}
	f := e.form("Einmal", "assignees", e.helper)
	count := func() int {
		return e.n(`SELECT count(*) FROM legal_duties WHERE source_id = $1::uuid AND title LIKE 'Einmal%'`, e.src)
	}
	var wg sync.WaitGroup
	var codes [3]int
	var locs [3]string
	for i := range codes {
		wg.Go(func() {
			rt := chi.NewRouter()
			e.companyRoutes(rt)
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, e.req("POST", companyURL, e.editor, f))
			codes[i], locs[i] = w.Code, w.Header().Get("Location")
		})
	}
	wg.Wait()
	if codes != [3]int{303, 303, 303} || locs[0] != locs[1] || locs[1] != locs[2] || count() != 1 {
		t.Errorf("gleich: %v %v, %d Pflichten", codes, locs, count())
	}
	f.Set("title", "Einmal anders "+e.sfx)
	code, _, body := e.call("POST", e.editor, companyURL, f)
	if code != 409 || !strings.Contains(body, "schon gespeichert") || !strings.Contains(body, "Einmal anders") || strings.Contains(body, f.Get("token")) || count() != 1 {
		t.Errorf("anderer Inhalt: HTTP %d, %d Pflichten", code, count())
	}
	f.Del("token")
	if code, _, _ := e.call("POST", e.editor, companyURL, f); code != 409 || count() != 1 {
		t.Errorf("ohne Kennung: HTTP %d, %d Pflichten", code, count())
	}
}

// Nachreichen: gleicher Name und gleiche Größe, anderer Inhalt ist eine andere Datei.
func TestLegalCompanyProofFileContent(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Nachreichen", e.dA, companyDay(3), false, e.helper)
	code, _, body := e.done(e.helper, id, e.doneForm(id, companyDay(0), "partial"))
	e.want("erledigen", code, 303, body)
	up := companyURL + "/" + id + "/nachweis/" + e.str(`SELECT id::text FROM legal_duty_log WHERE duty_id = $1::uuid`, id)
	for i, c := range []struct {
		body string
		want int
	}{{"Seite 1", 1}, {"Seite 1", 1}, {"Seite 2", 2}, {"Seite 2", 2}} {
		code, _, body := e.send(e.helper, up, url.Values{}, "scan.txt", c.body)
		e.want("nachreichen", code, 303, body)
		if e.files(id) != c.want || e.onDisk() != c.want {
			t.Errorf("Schritt %d: %d Zeilen, %d Dateien statt %d", i, e.files(id), e.onDisk(), c.want)
		}
	}
}

// Ändert sich die Vorschrift nach der Anzeige, wird nichts gebucht; danach steht der neue Stand im Nachweis.
func TestLegalCompanyDoneSourceChanged(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Ausgabe", e.dA, companyDay(3), false, e.helper)
	f := e.doneForm(id, companyDay(0), "done")
	e.exec(`UPDATE legal_sources SET edition = 'LR-Ausgabe 2' WHERE id = $1::uuid`, e.src)
	code, _, body := e.done(e.helper, id, f)
	if code != 409 || !strings.Contains(body, "Vorschrift wurde inzwischen geändert") || !strings.Contains(body, "12 Personen") || e.logs(id) != 0 {
		t.Errorf("vor dem Absenden geändert: HTTP %d, %d Nachweise", code, e.logs(id))
	}
	// während des Hochladens: die Änderung ist noch nicht gespeichert, das Formular wartet auf sie
	f = e.doneForm(id, companyDay(0), "done")
	tx := e.begin()
	_, err := tx.Exec(e.ctx, `UPDATE legal_sources SET title = title || ' neu' WHERE id = $1::uuid`, e.src)
	e.must(err)
	got := make(chan int, 1)
	go func() {
		c, _, _ := e.done(e.helper, id, f)
		got <- c
	}()
	time.Sleep(700 * time.Millisecond)
	e.must(tx.Commit(e.ctx))
	if c := <-got; c != 409 || e.logs(id) != 0 {
		t.Errorf("beim Hochladen geändert: HTTP %d, %d Nachweise", c, e.logs(id))
	}
	code, _, body = e.done(e.helper, id, e.doneForm(id, companyDay(0), "done"))
	e.want("neuer Stand", code, 303, body)
	if b := e.str(`SELECT duty_basis FROM legal_duty_log WHERE duty_id = $1::uuid`, id); !strings.Contains(b, " neu") || !strings.Contains(b, "LR-Ausgabe 2") {
		t.Errorf("Nachweis: %s", b)
	}
}

// „Geprüft, passt“ verlangt den gezeigten Stand der Pflicht, zählt ihn hoch und geht nicht bei einer beendeten.
func TestLegalCompanyConfirmStand(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Bestaetigen", "", companyDay(3), false)
	e.exec(`UPDATE legal_sources SET edition = 'LR-Ausgabe 2' WHERE id = $1::uuid`, e.src)
	path := companyURL + "/" + id + "/bestaetigen"
	f := url.Values{"stand": {e.stand(e.editor, id, "bestaetigen")}, "rev": {e.rev(id)}}
	if f.Get("stand") == "" {
		t.Fatal("Formular fehlt")
	}
	state := func() string {
		return e.str(`SELECT confirmed_state FROM legal_duties WHERE id = $1::uuid`, id)
	}
	was := state()
	e.exec(`UPDATE legal_duties SET title = title || ' neu', rev = rev + 1 WHERE id = $1::uuid`, id)
	if code, _, _ := e.call("POST", e.editor, path, f); code != 409 || state() != was {
		t.Errorf("veralteter Stand bestätigt: %d", code)
	}
	f.Set("rev", e.rev(id))
	e.exec(`UPDATE legal_duties SET ended_at = now(), end_reason = 'x' WHERE id = $1::uuid`, id)
	if code, _, _ := e.call("POST", e.editor, path, f); code != 409 || state() != was {
		t.Errorf("beendete Pflicht bestätigt: %d", code)
	}
	e.exec(`UPDATE legal_duties SET ended_at = NULL, end_reason = '' WHERE id = $1::uuid`, id)
	code, _, body := e.call("POST", e.editor, path, f)
	e.want("bestätigen", code, 303, body)
	if state() == was || e.rev(id) == f.Get("rev") {
		t.Errorf("Stand %s, rev %s", state(), e.rev(id))
	}
}

func (e *companyEnv) reminded(id string) int {
	return e.n(`SELECT (reminded_due IS NOT NULL)::int + (overdue_reminded_due IS NOT NULL)::int FROM legal_duties WHERE id = $1::uuid`, id)
}

// Jede Änderung der Frist und das Wiederaufnehmen leeren die Merker; eine Änderung ohne neue Frist nicht.
func TestLegalCompanyReminderMarkers(t *testing.T) {
	e := newCompanyEnv(t)
	due := companyDay(5)
	mark := func(id string) {
		e.exec(`UPDATE legal_duties SET reminded_due = next_due, overdue_reminded_due = next_due WHERE id = $1::uuid`, id)
	}
	id := e.make("Merker", "", due, false, e.helper)
	save := func(day string) {
		t.Helper()
		code, _, body := e.call("POST", e.editor, companyURL+"/"+id, e.form("Merker", "rev", e.rev(id), "next_due", day, "confirm_due", "1", "assignees", e.helper))
		e.want("ändern", code, 303, body)
	}
	mark(id)
	save(due)
	if e.reminded(id) != 2 {
		t.Error("gleiche Frist: Merker verloren, die Erinnerung käme doppelt")
	}
	save(companyDay(6))
	if e.reminded(id) != 0 {
		t.Error("neue Frist: Merker bleibt")
	}
	mark(id)
	code, _, body := e.done(e.editor, id, e.doneForm(id, companyDay(0), "done"), "a.txt", "x")
	e.want("erledigen", code, 303, body)
	if e.reminded(id) != 0 {
		t.Error("erledigt: Merker bleibt")
	}
	mark(id)
	code, _, body = e.call("POST", e.editor, companyURL+"/"+id+"/beenden", url.Values{"rev": {e.rev(id)}, "grund": {"x"}})
	e.want("beenden", code, 303, body)
	code, _, body = e.call("POST", e.editor, companyURL+"/"+id+"/wieder", url.Values{"rev": {e.rev(id)}})
	e.want("wieder aufnehmen", code, 303, body)
	if e.reminded(id) != 0 {
		t.Error("wieder aufgenommen: Merker bleibt")
	}
}

// Wechselt die zuständige Person, während die Erinnerung läuft, bekommt sie die neue und nicht die alte.
func TestLegalCompanyReminderNewPerson(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Wechsel", "", companyDay(2), false, e.helper)
	msgs := func(uid string) int {
		return e.n(`SELECT count(*) FROM chat_messages m JOIN chat_members p ON p.conversation_id = m.conversation_id AND p.user_id = $1::uuid
			WHERE m.body LIKE '%Wechsel ' || $2 || '%'`, uid, e.sfx)
	}
	tx := e.begin()
	_, err := tx.Exec(e.ctx, `SELECT 1 FROM legal_duties WHERE id = $1::uuid FOR UPDATE`, id)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE record_assignees SET user_id = $2::uuid WHERE ref_type = 'legal_duty' AND ref_id = $1::uuid`, id, e.deptA)
	e.must(err)
	got := make(chan error, 1)
	go func() {
		_, err := e.h.runCompanyReminders(e.ctx)
		got <- err
	}()
	e.waitBlocked()
	e.must(tx.Commit(e.ctx))
	e.must(<-got)
	if msgs(e.helper) != 0 || msgs(e.deptA) != 1 {
		t.Errorf("alte Person %d, neue Person %d Erinnerungen", msgs(e.helper), msgs(e.deptA))
	}
}

// Verliert jemand die Sicht, während der Abruf läuft, bekommt er die Datei nicht mehr.
func TestLegalCompanyFileSightTogether(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Abruf", e.dA, companyDay(3), false, e.helper)
	code, _, body := e.done(e.helper, id, e.doneForm(id, companyDay(0), "partial"), "a.txt", "geheim")
	e.want("erledigen", code, 303, body)
	path := companyURL + "/" + id + "/datei/" + e.str(`SELECT a.id::text FROM attachments a JOIN legal_duty_log l ON l.id = a.ref_id WHERE l.duty_id = $1::uuid`, id)
	if code, _, body := e.call("GET", e.helper, path, nil); code != 200 || body != "geheim" {
		t.Fatalf("Abruf: %d", code)
	}
	tx := e.begin()
	_, err := tx.Exec(e.ctx, `LOCK TABLE attachments IN ACCESS EXCLUSIVE MODE`)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE record_assignees SET user_id = $2::uuid WHERE ref_type = 'legal_duty' AND ref_id = $1::uuid`, id, e.nobody)
	e.must(err)
	got := make(chan int, 1)
	go func() {
		c, _, _ := e.call("GET", e.helper, path, nil)
		got <- c
	}()
	e.waitBlocked()
	e.must(tx.Commit(e.ctx))
	if c := <-got; c != http.StatusNotFound {
		t.Errorf("Datei nach dem Entzug: HTTP %d", c)
	}
}

// Eine beendete Pflicht trägt „Vorschrift geändert“ nicht mehr: Liste, Vorschrift, Druck.
func TestLegalCompanyEndedNotChanged(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Vorbei", "", "", false)
	e.exec(`UPDATE legal_sources SET edition = 'LR-Ausgabe 2' WHERE id = $1::uuid`, e.src)
	const flag = "Vorschrift geändert – bitte prüfen"
	seen := func(path string) bool {
		_, _, page := e.call("GET", e.editor, path, nil)
		parts := strings.Split(page, "Vorbei "+e.sfx) // steht auch im Baum
		if len(parts) < 2 {
			t.Fatalf("%s: Pflicht fehlt", path)
		}
		for _, p := range parts[1:] {
			if strings.Contains(p[:min(len(p), 1500)], flag) {
				return true
			}
		}
		return false
	}
	paths := []string{companyURL + "?filter=beendet", "/rechtsquellen?id=" + e.src, "/rechtsquellen/druck"}
	for _, p := range append([]string{companyURL + "?liste=1"}, paths[1:]...) {
		if !seen(p) {
			t.Errorf("%s: Hinweis an der laufenden Pflicht fehlt", p)
		}
	}
	e.exec(`UPDATE legal_duties SET ended_at = now(), end_reason = 'x' WHERE id = $1::uuid`, id)
	for _, p := range paths {
		if seen(p) {
			t.Errorf("%s: Hinweis an der beendeten Pflicht", p)
		}
	}
}

// Höchstfrist: ab dem Tag der Erledigung, auch wenn der Termin auf den Arbeitstag davor verlegt war, und nie bis zum Monatsende.
func TestLegalCompanyTermMax(t *testing.T) {
	e := newCompanyEnv(t)
	set, planned := companyDay(-3), companyDay(1)
	for _, c := range []struct {
		max, end bool
		want     string
	}{
		{false, false, companyDate(planned, 12)}, {true, false, companyDate(set, 12)}, {true, true, companyDate(set, 12)},
	} {
		id := e.make("Hoechst", "", planned, false)
		e.exec(`UPDATE legal_duties SET term_max = $2, month_end = $3 WHERE id = $1::uuid`, id, c.max, c.end)
		e.exec(`INSERT INTO due_shifts (ref_type, ref_id, planned_day, set_day) VALUES ('legal_duty', $1::uuid, $2::date, $3::date)
			ON CONFLICT (ref_type, ref_id) DO UPDATE SET planned_day = EXCLUDED.planned_day, set_day = EXCLUDED.set_day`, id, planned, set)
		code, _, body := e.done(e.editor, id, e.doneForm(id, set, "done"))
		e.want("erledigen", code, 303, body)
		if e.due(id) != c.want {
			t.Errorf("Höchstfrist %v, Monatsende %v: %s statt %s", c.max, c.end, e.due(id), c.want)
		}
	}
}

// companyDate: day plus Monate, am Monatsende gekappt.
func companyDate(day string, months int) string {
	d, _ := time.Parse(dayISO, day)
	return obligationNextDue(d, months).Format(dayISO)
}

// Eine gesperrte zuständige Person ist in Liste und Pflicht gekennzeichnet.
func TestLegalCompanyResponsibleGone(t *testing.T) {
	e := newCompanyEnv(t)
	gone := e.user("lcgo", "viewer", false)
	id := e.make("Gesperrt", "", companyDay(2), false, e.helper, gone)
	seen := func() (n int) {
		for _, p := range []string{companyURL + "?liste=1", companyURL + "/" + id} {
			_, _, page := e.call("GET", e.editor, p, nil)
			if strings.Contains(page, "nicht mehr aktiv") {
				n++
			}
		}
		return n
	}
	if n := seen(); n != 0 {
		t.Errorf("Hinweis ohne Grund auf %d Seiten", n)
	}
	e.exec(`UPDATE users SET active = FALSE WHERE id = $1::uuid`, gone)
	if n := seen(); n != 2 {
		t.Errorf("Hinweis auf %d von 2 Seiten", n)
	}
}

// Widget „Rechtskataster“: Prüfpflichten und betriebliche Pflichten nach Frist gemischt, ohne Frist zuletzt.
func TestLegalCompanyWidgetOrder(t *testing.T) {
	e := newCompanyEnv(t)
	duty := e.str(`INSERT INTO legal_duties (source_id, title, paragraph, binding, kind, interval_months, confirmed_state)
		SELECT id, 'LR-Vorlage', '§ 1', 'required', 'inspection', 12, `+legalStateSQL+` FROM legal_sources s WHERE id = $1::uuid RETURNING id::text`, e.src)
	e.make("W3", "", companyDay(-2000), false)
	e.make("W5", "", "", false)
	e.make("W1", "", companyDay(-2002), false)
	for day, title := range map[int]string{-2001: "W2 ", -1999: "W4 "} {
		id := e.obligation(e.pA, title+e.sfx, "inspection", duty)
		e.exec(`UPDATE infra_obligations SET next_due = $2::date WHERE id = $1::uuid`, id, companyDay(day))
	}
	got, err := loadListLegal(e.h, e.req("GET", "/", e.editor, nil).Context(), e.editor, WidgetInstance{}, nil)
	e.must(err)
	order := ""
	for _, it := range got.([]listItem) {
		if strings.HasSuffix(it.Title, " "+e.sfx) {
			order += it.Title[:2]
		}
	}
	if order != "W1W2W3W4W5" {
		t.Errorf("Reihenfolge: %s", order)
	}
}
