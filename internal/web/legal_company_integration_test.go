//go:build integration

// Betriebliche Pflichten (Migration 562): Migration, Rechte und Sicht, Speichern, Beenden, Löschen, „Erledigt“ mit
// Nachweis, gleichzeitige Vorgänge, Dateien, Erinnerung und Übersichten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LegalCompany ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
)

func (e *legalRegEnv) companyRoutes(rt chi.Router) {
	h := e.h
	rt.Get("/rechtsquellen/betrieb", h.LegalCompanyListPage)
	rt.Post("/rechtsquellen/betrieb", h.LegalCompanySaveWeb)
	rt.Get("/rechtsquellen/betrieb/neu", h.LegalCompanyNewPage)
	rt.Get("/rechtsquellen/betrieb/{id}", h.LegalCompanyPage)
	rt.Post("/rechtsquellen/betrieb/{id}", h.LegalCompanySaveWeb)
	rt.Post("/rechtsquellen/betrieb/{id}/bestaetigen", h.LegalCompanyConfirmWeb)
	rt.Post("/rechtsquellen/betrieb/{id}/erledigt", h.LegalCompanyDoneWeb)
	rt.Post("/rechtsquellen/betrieb/{id}/nachweis/{log}", h.LegalCompanyProofFileWeb)
	rt.Get("/rechtsquellen/betrieb/{id}/datei/{aid}", h.LegalCompanyFileWeb)
	rt.Post("/rechtsquellen/betrieb/{id}/beenden", h.LegalCompanyEndWeb)
	rt.Post("/rechtsquellen/betrieb/{id}/wieder", h.LegalCompanyResumeWeb)
	rt.Post("/rechtsquellen/betrieb/{id}/delete", h.LegalCompanyDeleteWeb)
}

type companyEnv struct {
	*legalRegEnv
	helper string          // zuständig, ohne Recht am Kataster
	deptA  string          // legal.edit nur in A: erledigt dort, ändert nichts
	viewB  string          // legal.view nur in B
	before map[string]bool // Dateien von vorher: gehören nicht dem Test
}

func newCompanyEnv(t *testing.T) *companyEnv {
	e := &companyEnv{legalRegEnv: newLegalRegEnv(t)}
	e.helper = e.newFrameUser("lche")
	e.deptA = e.newFrameUser("lcda", "legal.edit@"+e.dA)
	e.viewB = e.newFrameUser("lcvb", "legal.view@"+e.dB)
	e.warm()
	_, had := os.Stat("uploads")
	e.before = map[string]bool{}
	for _, p := range e.newFiles() {
		e.before[p] = true
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE ref_type = 'legal_duty_log' AND ref_id IN (SELECT l.id FROM legal_duty_log l JOIN legal_duties d ON d.id = l.duty_id WHERE d.source_id = $1::uuid)`, e.src)
		for _, p := range e.newFiles() {
			_ = os.Remove(p)
			_ = os.Remove(filepath.Dir(p)) // nur, wenn leer
		}
		_ = os.Remove(filepath.Join("uploads", refCompanyLog))
		if had != nil {
			_ = os.Remove("uploads")
		}
	})
	return e
}

// make: betriebliche Pflicht direkt in der Datenbank; due leer = ohne Frist.
func (e *companyEnv) make(title, dept, due string, needsFile bool, people ...string) string {
	e.t.Helper()
	id := e.str(`INSERT INTO legal_duties (scope, source_id, title, paragraph, binding, kind, interval_months, department_id, next_due, needs_file, confirmed_state)
		SELECT 'company', s.id, $2, '§ 1', 'required', 'instruction', 12, NULLIF($3, '')::uuid, NULLIF($4, '')::date, $5, `+legalStateSQL+` FROM legal_sources s WHERE s.id = $1::uuid RETURNING id::text`,
		e.src, title+" "+e.sfx, dept, due, needsFile)
	for i, p := range people {
		e.exec(`INSERT INTO record_assignees (ref_type, ref_id, user_id, position) VALUES ('legal_duty', $1::uuid, $2::uuid, $3)`, id, p, i+1)
	}
	return id
}

func (e *companyEnv) rev(id string) string {
	return e.str(`SELECT rev::text FROM legal_duties WHERE id = $1::uuid`, id)
}
func (e *companyEnv) due(id string) string {
	return e.str(`SELECT COALESCE(next_due::text, '') FROM legal_duties WHERE id = $1::uuid`, id)
}
func (e *companyEnv) logs(id string) int {
	return e.n(`SELECT count(*) FROM legal_duty_log WHERE duty_id = $1::uuid`, id)
}
func (e *companyEnv) files(id string) int {
	return e.n(`SELECT count(*) FROM attachments a JOIN legal_duty_log l ON l.id = a.ref_id WHERE a.ref_type = 'legal_duty_log' AND l.duty_id = $1::uuid`, id)
}
func (e *companyEnv) newFiles() (out []string) {
	_ = filepath.Walk(filepath.Join("uploads", refCompanyLog), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() && !e.before[p] {
			out = append(out, p)
		}
		return nil
	})
	return out
}
func (e *companyEnv) onDisk() int { return len(e.newFiles()) }

// send: Formular mit Dateien (Name, Inhalt, …).
func (e *companyEnv) send(uid, path string, f url.Values, files ...string) (int, string, string) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, vs := range f {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	for i := 0; i+1 < len(files); i += 2 {
		fw, _ := mw.CreateFormFile("file", files[i])
		_, _ = fw.Write([]byte(files[i+1]))
	}
	_ = mw.Close()
	r := e.req("POST", path, uid, nil)
	r2 := httptest.NewRequest("POST", path, &b).WithContext(r.Context())
	r2.Header.Set("Content-Type", mw.FormDataContentType())
	rt := chi.NewRouter()
	e.companyRoutes(rt)
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r2)
	return w.Code, w.Header().Get("Location"), w.Body.String()
}

func (e *companyEnv) doneForm(id, day, result string) url.Values {
	return url.Values{"rev": {e.rev(id)}, "stand": {e.stand(e.boss, id, "erledigt")}, "token": {uuid.NewString()}, "done_on": {day}, "result": {result}, "note": {"12 Personen"}}
}

func (e *companyEnv) form(title string, kv ...string) url.Values {
	f := url.Values{"source_id": {e.src}, "title": {title + " " + e.sfx}, "paragraph": {"§ 1"}, "binding": {"required"}, "kind": {"instruction"},
		"interval_months": {"12"}, "remind_days": {"30"}, "needs_file": {"1"}, "assignees_sent": {"1"}, "token": {uuid.NewString()}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Add(kv[i], kv[i+1])
	}
	return f
}

func companyDay(add int) string { return listToday().AddDate(0, 0, add).Format(dayISO) }

func TestLegalCompanyMigration(t *testing.T) {
	e := newCompanyEnv(t)
	perms := func() string {
		return e.str(`SELECT md5(COALESCE((SELECT string_agg(rp::text, '|' ORDER BY rp::text) FROM role_permissions rp), '') || COALESCE((SELECT string_agg(up::text, '|' ORDER BY up::text) FROM user_permissions up), '')
			|| (SELECT count(*) FROM permissions)::text)`)
	}
	before := perms()
	raw, err := os.ReadFile("migrations/562_legal_company_duties.up.sql")
	e.must(err)
	id := e.make("Bleibt", e.dA, companyDay(10), true, e.helper)
	for range 2 {
		e.exec(string(raw))
	}
	if perms() != before {
		t.Error("die Migration ändert Rechte")
	}
	if got := e.str(`SELECT COALESCE(assigned_to::text, '') || needs_file::text || scope FROM legal_duties WHERE id = $1::uuid`, id); got != e.helper+"truecompany" {
		t.Errorf("nach erneutem Lauf: %s", got)
	}
	fails := func(what, sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(e.ctx, sql, args...); err == nil {
			t.Errorf("%s: angenommen", what)
		}
	}
	fails("Anlagenart betrieblich", `UPDATE legal_duties SET kind = 'inspection' WHERE id = $1::uuid`, id)
	fails("Frist an einer Pflicht für Anlagen", `INSERT INTO legal_duties (source_id, title, paragraph, binding, kind, next_due) VALUES ($1::uuid, 'x', 'x', 'required', 'inspection', '2027-01-01')`, e.src)
	fails("Abteilung mit Pflicht löschen", `DELETE FROM departments WHERE id = $1::uuid`, e.dA)
	log := e.str(`INSERT INTO legal_duty_log (duty_id, done_on, result, done_by, token) VALUES ($1::uuid, '2026-01-01', 'done', $2::uuid, pdh_uuid_v7()) RETURNING id::text`, id, e.helper)
	fails("Pflicht mit Nachweis löschen", `DELETE FROM legal_duties WHERE id = $1::uuid`, id)
	fails("Vorschrift mit Nachweis löschen", `DELETE FROM legal_sources WHERE id = $1::uuid`, e.src)
	e.exec(`DELETE FROM legal_duty_log WHERE id = $1::uuid`, log)
	e.exec(`DELETE FROM legal_duties WHERE id = $1::uuid`, id)
	if e.n(`SELECT count(*) FROM record_assignees WHERE ref_type = 'legal_duty' AND ref_id = $1::uuid`, id) != 0 {
		t.Error("Zuständige bleiben nach dem Löschen stehen")
	}
}

func TestLegalCompanyRightsAndSight(t *testing.T) {
	e := newCompanyEnv(t)
	inA, inB := e.make("NurA", e.dA, companyDay(-3), false, e.helper), e.make("NurB", e.dB, companyDay(5), false)
	all := e.make("Alle", "", companyDay(90), false)
	deptOnly := e.newFrameUser("lcvo", "legal.view@"+e.dA)
	e.warm()
	for _, c := range []struct {
		name, uid string
		a, b, all bool
	}{{"Leser überall", e.reader, true, true, true}, {"Pflege überall", e.editor, true, true, true}, {"nur A", e.deptA, true, false, true}, {"lesen nur A", deptOnly, true, false, true},
		{"nur B", e.viewB, false, true, true}, {"zuständig ohne Recht", e.helper, true, false, false}, {"fremd", e.nobody, false, false, false}} {
		for id, want := range map[string]bool{inA: c.a, inB: c.b, all: c.all} {
			code, _, body := e.call("GET", c.uid, "/rechtsquellen/betrieb/"+id, nil)
			if (code == 200) != want || !want && code != 404 {
				t.Errorf("%s, %s: HTTP %d, sichtbar %v erwartet: %.200s", c.name, id, code, want, body)
			}
		}
		code, _, list := e.call("GET", c.uid, "/rechtsquellen/betrieb", nil)
		if c.uid == e.nobody {
			e.want("Liste ohne Recht", code, 403, list)
			continue
		}
		e.want("Liste "+c.name, code, 200, list)
		for title, want := range map[string]bool{"NurA ": c.a, "NurB ": c.b, "Alle ": c.all} {
			if strings.Contains(list, title+e.sfx) != want {
				t.Errorf("Liste %s: %q sichtbar=%v erwartet", c.name, title, want)
			}
		}
	}
	// an der Vorschrift und in CSV und Druck gilt dieselbe Sicht; dass es weitere gibt, steht dabei
	for _, p := range []string{"/rechtsquellen?id=" + e.src, "/rechtsquellen?export=csv", "/rechtsquellen/druck"} {
		_, _, body := e.call("GET", e.viewB, p, nil)
		if strings.Contains(body, "NurA "+e.sfx) || !strings.Contains(body, "NurB "+e.sfx) {
			t.Errorf("%s: falsche Sicht", p)
		}
		if !strings.Contains(p, "csv") && !strings.Contains(body, "Weitere betriebliche Pflichten gibt es in anderen Abteilungen.") {
			t.Errorf("%s: Hinweis auf weitere fehlt", p)
		}
	}
	// ändern, beenden, löschen: wer nur in der Abteilung oder als Zuständige(r) handelt, darf es nicht
	for _, uid := range []string{e.deptA, e.helper, e.reader} {
		for _, act := range []string{"", "/beenden", "/wieder", "/bestaetigen", "/delete"} {
			f := e.form("Neu")
			f.Set("rev", e.rev(inA))
			f.Set("grund", "x")
			if code, _, _ := e.call("POST", uid, "/rechtsquellen/betrieb/"+inA+act, f); code != 403 {
				t.Errorf("%s %q: HTTP %d statt 403", uid, act, code)
			}
		}
	}
	if code, _, _ := e.call("POST", e.editor, "/rechtsquellen/betrieb/"+inA+"/delete", url.Values{"rev": {e.rev(inA)}}); code != 403 {
		t.Errorf("löschen ohne legal.admin: %d", code)
	}
	// erledigen: Abteilung A, Zuständige und überall – nicht Leser, nicht B
	for uid, want := range map[string]int{e.reader: 403, e.viewB: 404, e.nobody: 404, e.deptA: 303, e.helper: 303, e.editor: 303} {
		if code, _, body := e.send(uid, "/rechtsquellen/betrieb/"+inA+"/erledigt", e.doneForm(inA, companyDay(0), "partial")); code != want {
			t.Errorf("erledigen %s: %d statt %d: %.300s", uid, code, want, body)
		}
	}
	if code, _, _ := e.send(e.deptA, "/rechtsquellen/betrieb/"+all+"/erledigt", e.doneForm(all, companyDay(0), "done")); code != 403 {
		t.Errorf("Pflicht des ganzen Betriebs mit Recht nur in A erledigt: %d", code)
	}
	if code, _, _ := e.call("GET", e.helper, "/rechtsquellen", nil); code != 403 {
		t.Errorf("Zuständige ohne Recht sieht das Kataster: %d", code)
	}
}

// Die Stammabteilung eines Administrators ist eine Grenze, auch wenn er zuständig ist.
func TestLegalCompanyAdminHome(t *testing.T) {
	e := newCompanyEnv(t)
	bound := e.user("lcad", "admin", false)
	e.exec(`UPDATE users SET department_id = $2::uuid, ui_frame = 'new' WHERE id = $1::uuid`, bound, e.dB)
	inA, inB := e.make("NurA", e.dA, companyDay(5), false, bound), e.make("NurB", e.dB, companyDay(5), false)
	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, 'on') ON CONFLICT (key) DO UPDATE SET value = 'on'`, adminHomeSetting)
	clear := func() {
		adminHomeCacheClear()
		adminHomeModeCache.Lock()
		adminHomeModeCache.val = ""
		adminHomeModeCache.Unlock()
	}
	clear()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE app_settings SET value = 'off' WHERE key = $1`, adminHomeSetting)
		clear()
	})
	e.warm()
	get := func(method, path string, f url.Values) int {
		r := e.req(method, path, bound, f)
		u := &users.User{ID: bound, Role: "admin"}
		r = r.WithContext(context.WithValue(r.Context(), "user", u))
		rt := chi.NewRouter()
		e.companyRoutes(rt)
		rt.Post("/rechtsquellen/{id}/delete", e.h.LegalDeleteWeb)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r.WithContext(adminActorCtx(r, u)))
		return w.Code
	}
	if c := get("GET", "/rechtsquellen/betrieb/"+inA, nil); c != 404 {
		t.Errorf("fremde Abteilung: %d", c)
	}
	if c := get("GET", "/rechtsquellen/betrieb/"+inB, nil); c != 200 {
		t.Errorf("eigene Abteilung: %d", c)
	}
	f := e.form("NurB", "department_id", e.dA, "rev", e.rev(inB))
	if c := get("POST", "/rechtsquellen/betrieb/"+inB, f); c != 403 || e.str(`SELECT department_id::text FROM legal_duties WHERE id = $1::uuid`, inB) != e.dB {
		t.Errorf("in fremde Abteilung verschoben: %d", c)
	}
	// Die Vorschrift nimmt ihre Pflichten mit: nicht über die Grenze hinweg
	if c := get("POST", "/rechtsquellen/"+e.src+"/delete", url.Values{}); c != 409 || e.n(`SELECT count(*) FROM legal_duties WHERE id = $1::uuid`, inA) != 1 {
		t.Errorf("Vorschrift samt Pflicht einer fremden Abteilung gelöscht: %d", c)
	}
}

func TestLegalCompanySaveEndDelete(t *testing.T) {
	e := newCompanyEnv(t)
	due := companyDay(400)
	code, loc, body := e.call("POST", e.editor, "/rechtsquellen/betrieb", e.form("Unterweisung", "next_due", due, "department_id", e.dA, "assignees", e.helper, "assignees", e.deptA, "confirm_due", "1")) // auch an einem freien Tag
	e.want("anlegen", code, 303, body)
	id := strings.TrimSuffix(strings.TrimPrefix(loc, companyURL+"/"), "?ok=saved")
	if got := e.str(`SELECT string_agg(user_id::text, ',' ORDER BY position) FROM record_assignees WHERE ref_type = 'legal_duty' AND ref_id = $1::uuid`, id); got != e.helper+","+e.deptA {
		t.Errorf("Zuständige: %s", got)
	}
	if e.str(`SELECT assigned_to::text FROM legal_duties WHERE id = $1::uuid`, id) != e.helper {
		t.Error("hauptzuständig fehlt")
	}
	f := e.form("Unterweisung neu", "next_due", due, "department_id", e.dA, "assignees", e.helper, "rev", "1", "confirm_due", "1")
	code, loc, body = e.call("POST", e.editor, "/rechtsquellen/betrieb/"+id, f)
	e.want("ändern", code, 303, body)
	if !strings.Contains(loc, "bearbeiten=1") {
		t.Errorf("nach dem Speichern nicht im Formular: %s", loc)
	}
	// veralteter Stand: abgelehnt, Eingaben bleiben
	f.Set("title", "Überschrieben")
	code, _, body = e.call("POST", e.boss, "/rechtsquellen/betrieb/"+id, f)
	if code != 409 || !strings.Contains(body, "Überschrieben") || e.n(`SELECT count(*) FROM legal_duties WHERE id = $1::uuid AND title LIKE 'Unterweisung neu%'`, id) != 1 {
		t.Errorf("veralteter Stand: HTTP %d", code)
	}
	if e.head == "" {
		t.Error("veralteter Stand: ohne X-PDH-Error zeigt die Statusleiste keinen Grund")
	}
	// beenden braucht einen Grund und den gezeigten Stand
	for _, bad := range []url.Values{{"rev": {e.rev(id)}}, {"rev": {"1"}, "grund": {"x"}}} {
		if code, _, _ := e.call("POST", e.editor, "/rechtsquellen/betrieb/"+id+"/beenden", bad); code != 409 {
			t.Errorf("beenden %v: %d", bad, code)
		}
	}
	code, _, body = e.call("POST", e.editor, "/rechtsquellen/betrieb/"+id+"/beenden", url.Values{"rev": {e.rev(id)}, "grund": {"entfällt"}})
	e.want("beenden", code, 303, body)
	if code, _, _ := e.send(e.helper, "/rechtsquellen/betrieb/"+id+"/erledigt", e.doneForm(id, companyDay(0), "done"), "a.txt", "x"); code != 409 || e.logs(id) != 0 || e.onDisk() != 0 {
		t.Errorf("beendete Pflicht erledigt: %d", code)
	}
	code, _, body = e.call("POST", e.editor, "/rechtsquellen/betrieb/"+id+"/wieder", url.Values{"rev": {e.rev(id)}})
	e.want("wieder aufnehmen", code, 303, body)
	if n := e.n(`SELECT count(*) FROM record_history WHERE ref_type = 'legal_duty' AND ref_id = $1::uuid`, id); n < 4 {
		t.Errorf("Verlauf: %d Zeilen", n)
	}
	// mit Nachweis nicht löschbar, auch nicht über die Vorschrift
	code, _, body = e.send(e.helper, "/rechtsquellen/betrieb/"+id+"/erledigt", e.doneForm(id, companyDay(0), "done"), "liste.txt", "Namen")
	e.want("erledigen", code, 303, body)
	if code, _, body := e.call("POST", e.boss, "/rechtsquellen/betrieb/"+id+"/delete", url.Values{"rev": {e.rev(id)}}); code != 409 || !strings.Contains(body, "Bitte die Pflicht beenden statt löschen") {
		t.Errorf("Pflicht mit Nachweis gelöscht: %d", code)
	}
	_, _, body = e.call("POST", e.boss, "/rechtsquellen/"+e.src+"/delete", url.Values{})
	if !strings.Contains(body, "betriebliche Pflichten mit Nachweisen") || e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid`, e.src) != 1 || e.logs(id) != 1 {
		t.Error("Vorschrift samt Nachweis gelöscht")
	}
	leer := e.make("Leer", "", "", false)
	code, _, body = e.call("POST", e.boss, "/rechtsquellen/betrieb/"+leer+"/delete", url.Values{"rev": {e.rev(leer)}})
	e.want("ohne Nachweis löschen", code, 303, body)
}

func TestLegalCompanyDone(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Jährlich", e.dA, companyDay(3), true, e.helper)
	path := "/rechtsquellen/betrieb/" + id + "/erledigt"
	start := e.due(id)
	nothing := func(what string, code, want int) {
		t.Helper()
		if code != want || e.logs(id) != 0 || e.files(id) != 0 || e.onDisk() != 0 || e.due(id) != start {
			t.Errorf("%s: HTTP %d, %d Nachweise, %d Dateien, %d auf der Platte, Frist %s", what, code, e.logs(id), e.files(id), e.onDisk(), e.due(id))
		}
	}
	code, _, _ := e.send(e.helper, path, e.doneForm(id, companyDay(0), "done"))
	nothing("ohne Datei", code, 409)
	code, _, _ = e.send(e.helper, path, e.doneForm(id, companyDay(0), "done"), "gut.txt", "x", "schlecht.exe", "MZ")
	nothing("eine abgelehnte Datei", code, 409)
	code, _, _ = e.send(e.helper, path, e.doneForm(id, companyDay(1), "done"), "a.txt", "x")
	nothing("in der Zukunft", code, 409)
	f := e.doneForm(id, companyDay(0), "done")
	f.Set("rev", "0")
	code, _, _ = e.send(e.helper, path, f, "a.txt", "x")
	nothing("veralteter Stand", code, 409)

	// teilweise: Nachweis steht, Frist bleibt
	code, _, body := e.send(e.helper, path, e.doneForm(id, companyDay(0), "partial"))
	e.want("teilweise", code, 303, body)
	if e.logs(id) != 1 || e.due(id) != start {
		t.Errorf("teilweise erledigt verschiebt die Frist: %s", e.due(id))
	}
	// vollständig; dasselbe Formular noch einmal bucht nichts
	f = e.doneForm(id, companyDay(0), "done")
	for range 2 {
		code, _, body = e.send(e.helper, path, f, "liste.txt", "Namen")
		e.want("vollständig", code, 303, body)
	}
	next := e.due(id)
	if e.logs(id) != 2 || e.files(id) != 1 || e.onDisk() != 1 || next <= companyDay(350) {
		t.Errorf("Doppelklick: %d Nachweise, %d Dateien, %d auf der Platte, Frist %s", e.logs(id), e.files(id), e.onDisk(), next)
	}
	if got := e.str(`SELECT done_by::text || '|' || duty_title || '|' || due_before::text || '|' || due_after::text FROM legal_duty_log WHERE token = $1::uuid`, f.Get("token")); got != e.helper+"|Jährlich "+e.sfx+"|"+start+"|"+next {
		t.Errorf("Nachweis: %s", got)
	}
	// nachgetragener älterer Nachweis lässt die Frist stehen
	code, _, body = e.send(e.editor, path, e.doneForm(id, companyDay(-200), "done"), "alt.txt", "alt")
	e.want("Nachtrag", code, 303, body)
	if e.due(id) != next || e.str(`SELECT last_done::text FROM legal_duties WHERE id = $1::uuid`, id) != companyDay(0) {
		t.Errorf("Nachtrag ändert die Frist: %s", e.due(id))
	}
	_, _, page := e.call("GET", e.helper, "/rechtsquellen/betrieb/"+id, nil)
	if !strings.Contains(page, "liste.txt") || !strings.Contains(page, "12 Personen") {
		t.Error("Nachweis steht nicht auf der Seite")
	}
}

// Zwei Personen, zwei Formulare, zugleich: genau eine Buchung, die andere erfährt vom geänderten Stand.
func TestLegalCompanyDoneTogether(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Zugleich", e.dA, companyDay(3), true, e.helper)
	path := "/rechtsquellen/betrieb/" + id + "/erledigt"
	run := func(forms [2]url.Values, uids [2]string) (codes [2]int) {
		t.Helper()
		tx := e.begin()
		_, err := tx.Exec(e.ctx, `SELECT 1 FROM legal_duties WHERE id = $1::uuid FOR UPDATE`, id)
		e.must(err)
		var wg sync.WaitGroup
		for i := range forms {
			wg.Go(func() { codes[i], _, _ = e.send(uids[i], path, forms[i], "liste.txt", "Namen") })
		}
		for range 400 {
			if e.n(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) >= 2 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		e.must(tx.Rollback(e.ctx))
		wg.Wait()
		return codes
	}
	codes := run([2]url.Values{e.doneForm(id, companyDay(0), "done"), e.doneForm(id, companyDay(0), "done")}, [2]string{e.helper, e.deptA})
	if codes[0]+codes[1] != 303+409 || e.logs(id) != 1 || e.files(id) != 1 || e.onDisk() != 1 {
		t.Errorf("zwei Personen: %v, %d Nachweise, %d Dateien, %d auf der Platte", codes, e.logs(id), e.files(id), e.onDisk())
	}
	f := e.doneForm(id, companyDay(0), "done")
	codes = run([2]url.Values{f, f}, [2]string{e.helper, e.helper})
	if codes != [2]int{303, 303} || e.logs(id) != 2 || e.files(id) != 2 || e.onDisk() != 2 {
		t.Errorf("Doppelklick: %v, %d Nachweise, %d Dateien, %d auf der Platte", codes, e.logs(id), e.files(id), e.onDisk())
	}
}

// Löschen und Beenden warten auf ein laufendes „Erledigt“ und sehen dessen Ergebnis.
func TestLegalCompanyDeleteAgainstDone(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Wettlauf", "", companyDay(3), false)
	for _, act := range []string{"/delete", "/beenden"} {
		rev := e.rev(id)
		tx := e.begin()
		_, err := tx.Exec(e.ctx, `UPDATE legal_duties SET rev = rev + 1, last_done = CURRENT_DATE WHERE id = $1::uuid`, id)
		e.must(err)
		_, err = tx.Exec(e.ctx, `INSERT INTO legal_duty_log (duty_id, done_on, result, token) VALUES ($1::uuid, CURRENT_DATE, 'done', pdh_uuid_v7())`, id)
		e.must(err)
		done := make(chan int, 1)
		go func() {
			c, _, _ := e.call("POST", e.boss, "/rechtsquellen/betrieb/"+id+act, url.Values{"rev": {rev}, "grund": {"x"}})
			done <- c
		}()
		e.waitBlocked()
		e.must(tx.Commit(e.ctx))
		if c := <-done; c != 409 {
			t.Errorf("%s: HTTP %d", act, c)
		}
	}
	if e.logs(id) != 2 || e.n(`SELECT count(*) FROM legal_duties WHERE id = $1::uuid AND ended_at IS NULL`, id) != 1 {
		t.Error("Pflicht oder Nachweis verloren")
	}
}

// Die Vorschrift wird gelöscht, während jemand erledigt: Der Nachweis gewinnt.
func TestLegalCompanySourceDeleteAgainstDone(t *testing.T) {
	e := newCompanyEnv(t)
	id := e.make("Vorschrift", "", companyDay(3), false)
	tx := e.begin()
	_, err := tx.Exec(e.ctx, `SELECT 1 FROM legal_duties WHERE id = $1::uuid FOR UPDATE`, id)
	e.must(err)
	_, err = tx.Exec(e.ctx, `INSERT INTO legal_duty_log (duty_id, done_on, result, token) VALUES ($1::uuid, CURRENT_DATE, 'done', pdh_uuid_v7())`, id)
	e.must(err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.call("POST", e.boss, "/rechtsquellen/"+e.src+"/delete", url.Values{})
	}()
	e.waitBlocked()
	e.must(tx.Commit(e.ctx))
	<-done
	if e.logs(id) != 1 || e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid`, e.src) != 1 {
		t.Error("Vorschrift samt Nachweis gelöscht")
	}
}

func TestLegalCompanyFiles(t *testing.T) {
	e := newCompanyEnv(t)
	id, other := e.make("Datei", e.dA, companyDay(3), false, e.helper), e.make("Andere", e.dB, companyDay(3), false)
	code, _, body := e.send(e.helper, "/rechtsquellen/betrieb/"+id+"/erledigt", e.doneForm(id, companyDay(0), "done"))
	e.want("erledigen", code, 303, body)
	log := e.str(`SELECT id::text FROM legal_duty_log WHERE duty_id = $1::uuid`, id)
	up := "/rechtsquellen/betrieb/" + id + "/nachweis/" + log
	for range 2 { // Doppelklick
		code, _, body = e.send(e.helper, up, url.Values{}, "nach.txt", "Nachtrag")
		e.want("nachreichen", code, 303, body)
	}
	if e.files(id) != 1 || e.onDisk() != 1 {
		t.Errorf("Doppelklick: %d Zeilen, %d Dateien", e.files(id), e.onDisk())
	}
	if code, _, _ := e.send(e.reader, up, url.Values{}, "x.txt", "x"); code != 403 {
		t.Errorf("Leser reicht nach: %d", code)
	}
	if code, _, _ := e.send(e.editor, "/rechtsquellen/betrieb/"+other+"/nachweis/"+log, url.Values{}, "x.txt", "x"); code != 409 || e.files(id) != 1 {
		t.Errorf("Nachweis einer anderen Pflicht: %d", code)
	}
	aid := e.str(`SELECT id::text FROM attachments WHERE ref_type = 'legal_duty_log' AND ref_id = $1::uuid`, log)
	file := "/rechtsquellen/betrieb/" + id + "/datei/" + aid
	for uid, want := range map[string]int{e.helper: 200, e.reader: 200, e.viewB: 404, e.nobody: 404} {
		code, _, body := e.call("GET", uid, file, nil)
		if code != want || want == 200 && body != "Nachtrag" {
			t.Errorf("Datei %s: HTTP %d %.80q", uid, code, body)
		}
	}
	if code, _, _ := e.call("GET", e.editor, "/rechtsquellen/betrieb/"+other+"/datei/"+aid, nil); code != 404 {
		t.Errorf("Datei über eine fremde Pflicht: %d", code)
	}
	// nur über diesen Weg: Anhangs-Schnittstelle und /uploads sperren, „Anhänge aufräumen“ zählt sie nie als verwaist
	fp := e.str(`SELECT filepath FROM attachments WHERE id = $1::uuid`, aid)
	if _, ok := obligationFilePath(fp); !attachmentRefPrivate(refCompanyLog) || !ok {
		t.Errorf("Nachweis nicht als geschützt erkannt: %s", fp)
	}
	e.exec(`UPDATE attachments SET created_at = now() - interval '9 days' WHERE id = $1::uuid`, aid)
	if e.n(attachCleanupSQL(true)+`SELECT count(*) FROM orphan`, []string{aid}) != 0 {
		t.Error("Nachweisdatei gilt als verwaist")
	}
}

func TestLegalCompanyReminders(t *testing.T) {
	e := newCompanyEnv(t)
	soon, late := e.make("Bald", e.dA, companyDay(10), false, e.helper), e.make("Spaet", e.dA, companyDay(-2), false, e.helper)
	far, ended := e.make("Fern", e.dA, companyDay(200), false, e.helper), e.make("Aus", e.dA, companyDay(-2), false, e.helper)
	open := e.make("Offen", e.dA, "", false, e.helper)
	e.exec(`UPDATE legal_duties SET ended_at = now(), end_reason = 'x' WHERE id = $1::uuid`, ended)
	msgs := func(title string) int {
		return e.n(`SELECT count(*) FROM chat_messages WHERE body LIKE '%' || $1 || '%'`, title+" "+e.sfx)
	}
	for range 2 {
		var wg sync.WaitGroup
		for range 2 { // zwei Server zugleich
			wg.Go(func() {
				if _, err := e.h.runCompanyReminders(e.ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	for title, want := range map[string]int{"Bald": 1, "Spaet": 1, "Fern": 0, "Aus": 0, "Offen": 0} {
		if n := msgs(title); n != want {
			t.Errorf("%s: %d Erinnerungen statt %d", title, n, want)
		}
	}
	e.exec(`UPDATE legal_duties SET next_due = $2::date WHERE id = $1::uuid`, soon, companyDay(-1))
	_, err := e.h.runCompanyReminders(e.ctx)
	e.must(err)
	if msgs("Bald") != 2 {
		t.Error("zweite Stufe nach Ablauf fehlt")
	}
	// Übersicht: überfällig und ohne Frist, nicht Fernes und Beendetes
	items, err := e.h.companyDueItems(e.req("GET", "/", e.helper, nil), "de")
	e.must(err)
	var titles []string
	for _, it := range mergeDue(items) {
		titles = append(titles, it.Title)
	}
	if got := strings.Join(titles, "|"); got != "Spaet "+e.sfx+"|Bald "+e.sfx+"|Offen "+e.sfx {
		t.Errorf("Übersicht: %s", got)
	}
	_, _, _ = late, far, open
}

// Fällt die Frist auf einen freien Tag, steht der Arbeitstag davor in due_shifts; die Frist selbst bleibt.
func TestLegalCompanyWorkday(t *testing.T) {
	e := newCompanyEnv(t)
	day := listToday().AddDate(0, 0, 20)
	for day.Weekday() != time.Sunday {
		day = day.AddDate(0, 0, 1)
	}
	id := e.make("Sonntag", "", day.Format(dayISO), false)
	duedate.Apply(e.ctx, e.pool, duedate.LegalDuty, id, true)
	if e.due(id) != day.Format(dayISO) {
		t.Errorf("Frist verlegt: %s", e.due(id))
	}
	if got := e.str(`SELECT COALESCE((SELECT set_day::text FROM due_shifts WHERE ref_type = 'legal_duty' AND ref_id = $1::uuid), '')`, id); got == "" || got >= day.Format(dayISO) {
		t.Errorf("Arbeitstag davor: %q", got)
	}
	// Übersicht „Fälligkeiten“: mit derselben Sicht wie die Pflicht selbst
	hidden := e.make("Sonntag in A", e.dA, day.Format(dayISO), false)
	duedate.Apply(e.ctx, e.pool, duedate.LegalDuty, hidden, true)
	for _, c := range []struct {
		uid       string
		open, inA bool
	}{{e.reader, true, true}, {e.viewB, true, false}, {e.nobody, false, false}} {
		items, err := e.h.dueItems(e.req("GET", "/faelligkeiten", c.uid, nil), duedate.LegalDuty, []string{id, hidden})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := items[id]; ok != c.open {
			t.Errorf("ganzer Betrieb für %s sichtbar: %v", c.uid, ok)
		}
		if _, ok := items[hidden]; ok != c.inA {
			t.Errorf("Abteilung A für %s sichtbar: %v", c.uid, ok)
		}
	}
}

func TestLegalCompanySuggestion(t *testing.T) {
	e := newCompanyEnv(t)
	x := e.h.legalDutyShippedList[0]
	x.Key, x.Title, x.Kind, x.Company = x.Key+"-b", "LR Unterweisung "+e.sfx, "instruction", true
	e.h.legalDutyShippedList = append(e.h.legalDutyShippedList, x)
	_, _, page := e.call("GET", e.editor, "/rechtsquellen?id="+e.src, nil)
	if !strings.Contains(page, x.Title) || e.n(`SELECT count(*) FROM legal_duties WHERE key = $1`, x.Key) != 0 {
		t.Fatal("Vorschlag fehlt oder ist ohne Bestätigung übernommen")
	}
	code, loc, body := e.call("POST", e.editor, "/rechtsquellen/pflichtvorschlag/uebernehmen", url.Values{"vorschlag": {x.Key}, "fassung": {x.version()}})
	e.want("übernehmen", code, http.StatusSeeOther, body)
	if !strings.HasPrefix(loc, companyURL+"/") || e.n(`SELECT count(*) FROM legal_duties WHERE key = $1 AND scope = 'company' AND needs_file AND next_due IS NULL`, x.Key) != 1 {
		t.Errorf("übernommen: %s", loc)
	}
	code, _, body = e.call("GET", e.editor, loc, nil)
	e.want("Formular danach", code, 200, body)
}
