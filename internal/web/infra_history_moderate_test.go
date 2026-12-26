package web

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
	"pdh/pkg/database"
)

// 0.82.114, Korrekturrunde 2: Projektname an Aufgaben, Kommentare ändern nur mit Sicht auf den
// Bezug, Speichern meldet Fehler, abgelehnte Bezüge laufen gleich durch den Handler.

// Der Projektname an einer sichtbaren Aufgabe erscheint nur mit Sicht auf das Projekt – nicht in
// Liste und CSV, und die Aufgabe lässt sich über den Namen nicht finden.
func TestInfraHistoryTaskProjectNameNeedsSight(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Projektanlage", "", "")
	pid := e.row("projects", `INSERT INTO projects (name, created_by) VALUES ('HPN-Geheimprojekt', $1::uuid) RETURNING id::text`, maker.ID)
	e.row("tasks", `INSERT INTO tasks (title, status, infrastructure_id, project_id, created_by) VALUES ('HPN-Aufgabe', 'open', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, root, pid, maker.ID)
	check := func(name string, u *users.User, want bool) {
		t.Helper()
		body := e.getInfra(u, root, "").Body.String()
		if !strings.Contains(body, "HPN-Aufgabe") {
			t.Errorf("%s: Aufgabe fehlt", name)
		}
		if strings.Contains(body, "HPN-Geheimprojekt") != want {
			t.Errorf("%s: Projektname in der Liste sichtbar=%v, erwartet %v", name, !want, want)
		}
		if strings.Contains(histCSV(t, e, u, root, ""), "HPN-Geheimprojekt") != want {
			t.Errorf("%s: Projektname im CSV sichtbar=%v, erwartet %v", name, !want, want)
		}
		if strings.Contains(e.getInfra(u, root, "q=Geheimprojekt").Body.String(), "HPN-Aufgabe") != want {
			t.Errorf("%s: Suche nach dem Projektnamen findet die Aufgabe=%v, erwartet %v", name, !want, want)
		}
	}
	check("ohne Projektsicht", e.recordsViewer("Tina", "tasks.view"), false)
	check("mit projects.view", e.recordsViewer("Paul", "tasks.view", permProjectsView), true)
	involved := e.recordsViewer("Ines", "tasks.view")
	e.exec(`UPDATE projects SET responsible_to = $2::uuid WHERE id = $1::uuid`, pid, involved.ID)
	check("beteiligt", involved, true)
}

// histModEnv: Wurzel mit Halle A (Abteilung A) und Halle B (Abteilung B); an der Wurzel ein
// Kommentar mit Bezug auf eine Störung in B (verfasst von der auf A begrenzten Person) und einer mit
// Bezug auf eine Störung in A.
type histModEnv struct {
	e                    *histEnv
	root, faultA, faultB string
	inA, deptA           string
	comB, comA           string
	scoped, noKind, full *users.User
}

func newHistModEnv(t *testing.T) *histModEnv {
	t.Helper()
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	fa := e.fault("HM-Fault-A", "", inA, maker)
	fb := e.fault("HM-Fault-B", "", inB, maker)
	role := "deptmod" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.user("Dirk", "Dept")
	scoped.Role = users.Role(role)
	e.grant(scoped, "infrastructure.view", "")
	e.grant(scoped, "faults.view", a)
	e.grant(scoped, "system.manage_users", "")
	noKind := e.infraSight("Mo", "Ohne")
	e.grant(noKind, "system.manage_users", "")
	full := e.infraViewer("Fritz", "Voll")
	e.grant(full, "system.manage_users", "")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure_comments WHERE infrastructure_id = $1::uuid`, root)
	})
	com := func(text, ref string, by *users.User) string {
		return e.id(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, 'fault', $2::uuid, $3, false, $4::uuid) RETURNING id::text`, root, ref, text, by.ID)
	}
	return &histModEnv{e: e, root: root, faultA: fa, faultB: fb, inA: inA, deptA: a, comB: com("HM-Kom-B", fb, scoped), comA: com("HM-Kom-A", fa, maker),
		scoped: scoped, noKind: noKind, full: full}
}

type histResp struct {
	code          int
	body, trigger string
}

// do: Bearbeiten, Anheften oder Löschen eines Kommentars über den Router.
func (m *histModEnv) do(u *users.User, action, comment string) histResp {
	m.e.t.Helper()
	return histModDo(m.e, m.root, u, action, comment)
}

// histModDo: Bearbeiten, Anheften oder Löschen eines Kommentars an der Anlage infra über den Router.
func histModDo(e *histEnv, infra string, u *users.User, action, comment string) histResp {
	e.t.Helper()
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/comments/{commentId}/edit", e.h.InfraCommentEditWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/pin", e.h.InfraCommentPinWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/delete", e.h.InfraCommentDeleteWeb)
	form := url.Values{"text": {"HM-geaendert"}}
	req := httptest.NewRequest("POST", "/infrastructure/"+infra+"/comments/"+comment+"/"+action, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return histResp{w.Code, w.Body.String(), w.Header().Get("HX-Trigger")}
}

// state: Text und Anheftung eines Kommentars ("" = gelöscht).
func (m *histModEnv) state(comment string) string {
	return histComState(m.e, comment)
}

func histComState(e *histEnv, comment string) string {
	var text string
	var pinned bool
	if err := e.pool.QueryRow(e.ctx, `SELECT text, pinned FROM infrastructure_comments WHERE id = $1::uuid`, comment).Scan(&text, &pinned); err != nil {
		return ""
	}
	return fmt.Sprintf("%s/%v", text, pinned)
}

// Bearbeiten, Anheften und Löschen eines Kommentars nur mit Sicht auf dessen Bezug (Art und
// Abteilung) – auch für den Verfasser. Nicht sichtbar antwortet genau wie eine unbekannte Kennung;
// der Kommentar bleibt unverändert. Mit Sicht wie bisher.
func TestInfraCommentModerateNeedsSight(t *testing.T) {
	m := newHistModEnv(t)
	unknown := "01a2479f-0000-7000-8000-00000000abcd"
	for _, action := range []string{"edit", "pin", "delete"} {
		want := m.do(m.noKind, action, unknown)
		if want.code == 200 || want.trigger != "" {
			t.Fatalf("%s unbekannt: %+v", action, want)
		}
		before := m.state(m.comB)
		for _, c := range []struct {
			name string
			u    *users.User
		}{{"Moderator ohne Art-Recht", m.noKind}, {"Verfasser und Moderator, fremde Abteilung", m.scoped}} {
			if got := m.do(c.u, action, m.comB); got != want {
				t.Errorf("%s, %s: %+v, erwartet %+v", action, c.name, got, want)
			}
			if m.state(m.comB) != before {
				t.Errorf("%s, %s: Kommentar verändert", action, c.name)
			}
		}
	}
	// Mit Sicht wie bisher: begrenzte Rolle am Bezug aus A, volle Sicht am Bezug aus B.
	for _, c := range []struct {
		u       *users.User
		comment string
	}{{m.scoped, m.comA}, {m.full, m.comB}} {
		if got := m.do(c.u, "edit", c.comment); got.code != 200 || got.trigger == "" || m.state(c.comment) != "HM-geaendert/false" {
			t.Errorf("Bearbeiten mit Sicht: %+v, Stand %q", got, m.state(c.comment))
		}
		if got := m.do(c.u, "pin", c.comment); got.code != 200 || m.state(c.comment) != "HM-geaendert/true" {
			t.Errorf("Anheften mit Sicht: %+v, Stand %q", got, m.state(c.comment))
		}
		if got := m.do(c.u, "delete", c.comment); got.code != 200 || m.state(c.comment) != "" {
			t.Errorf("Löschen mit Sicht: %+v, Stand %q", got, m.state(c.comment))
		}
	}
}

// Scheitert das Speichern in der Datenbank, meldet das Formular einen allgemeinen Fehler
// (HX-Retarget – das Formular leert das Textfeld dann nicht) statt einer leeren Antwort; der
// Wortlaut der Datenbank erscheint nicht.
func TestInfraCommentAddReportsDBError(t *testing.T) {
	e, root, _ := histViewEnv(t)
	fn := "zz_hn1_fail_" + e.sfx
	e.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $f$
		BEGIN IF NEW.text LIKE 'HN1-%' THEN RAISE EXCEPTION USING ERRCODE = '22000', MESSAGE = 'DB-Interna-HN1'; END IF; RETURN NEW; END $f$`)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`() CASCADE`) })
	e.exec(`CREATE TRIGGER ` + fn + ` BEFORE INSERT ON infrastructure_comments FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/comments", e.h.InfraCommentAddWeb)
	form := url.Values{"text": {"HN1-" + e.sfx}}
	req := httptest.NewRequest("POST", "/infrastructure/"+root+"/comments", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", e.infraViewer("Nina", "Netz")))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Header().Get("HX-Retarget") == "" || !strings.Contains(w.Body.String(), database.GeneralText) {
		t.Errorf("Datenbankfehler ohne Meldung: %d, Retarget %q, Inhalt %q", w.Code, w.Header().Get("HX-Retarget"), w.Body.String())
	}
	if strings.Contains(w.Body.String(), "DB-Interna") || w.Header().Get("HX-Trigger") != "" {
		t.Errorf("Antwort zeigt Datenbanktext oder lädt neu: %q", w.Body.String())
	}
}

// histQueryCount zählt die Datenbankabfragen eines Pools (pgx-Tracer).
type histQueryCount struct{ n atomic.Int64 }

func (c *histQueryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *histQueryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Ein vorhandener, aber nicht sichtbarer Bezug und eine unbekannte Kennung laufen gleich durch den
// Handler: dieselbe Zahl an Datenbankabfragen und dieselbe Antwort.
func TestInfraCommentRefSameQueries(t *testing.T) {
	m := newHistModEnv(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	c := &histQueryCount{}
	cfg.ConnConfig.Tracer = c
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	h := &Handler{db: pool, rbac: m.e.rb, tmpl: m.e.h.tmpl}
	type answer struct {
		code                    int
		body, trigger, retarget string
	}
	post := func(ref string) (int64, answer) {
		r := chi.NewRouter()
		r.Post("/infrastructure/{id}/comments", h.InfraCommentAddWeb)
		form := url.Values{"text": {"HW4-" + m.e.sfx}, "ref": {ref}}
		req := httptest.NewRequest("POST", "/infrastructure/"+m.root+"/comments", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = req.WithContext(context.WithValue(req.Context(), "user", m.scoped))
		unassignedCacheClear() // der Zwischenstand (10 s) zählte sonst nur beim ersten Speichern mit
		before := c.n.Load()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return c.n.Load() - before, answer{w.Code, w.Body.String(), w.Header().Get("HX-Trigger"), w.Header().Get("HX-Retarget")}
	}
	nForeign, aForeign := post("fault:" + m.faultB)
	nUnknown, aUnknown := post("fault:01a2479f-0000-7000-8000-00000000abcd")
	if nForeign != nUnknown || aForeign != aUnknown || !strings.Contains(aForeign.body, msgInfraRefRejected) ||
		aForeign.trigger != "" || aForeign.retarget == "" {
		t.Errorf("fremd: %d Abfragen %+v; unbekannt: %d Abfragen %+v", nForeign, aForeign, nUnknown, aUnknown)
	}
	// Gegenprobe: ein erlaubter Bezug aus A geht durch und wird gespeichert.
	if _, ok := post("fault:" + m.faultA); ok.trigger == "" {
		t.Errorf("erlaubter Bezug aus A abgelehnt: %+v", ok)
	}
	var stored int
	_ = m.e.pool.QueryRow(m.e.ctx, `SELECT count(*) FROM infrastructure_comments WHERE text = $1`, "HW4-"+m.e.sfx).Scan(&stored)
	if stored != 1 {
		t.Errorf("gespeicherte Kommentare mit Bezug: %d, erwartet 1 (nur der erlaubte)", stored)
	}
	t.Logf("Abfragen je Speichern mit abgelehntem Bezug: fremd %d, unbekannt %d", nForeign, nUnknown)
}

// Freie Kommentare (ohne Bezug) bleiben änderbar, auch wenn es ein für die Person verborgenes
// Projekt gibt: Verfasser nur mit infrastructure.view, Moderator ohne Art-Recht, Moderator mit allen
// Art-Rechten ohne projects.view. Gegenproben: Kommentar mit Bezug auf das verborgene Projekt und
// reiner Verfasser ohne Sicht auf den Bezug bzw. an fremdem Kommentar → wie unbekannt.
func TestInfraCommentFreeEditableWithHiddenProject(t *testing.T) {
	m := newHistModEnv(t)
	e := m.e
	maker := e.user("Pia", "Projekt")
	hiddenProj := e.row("projects", `INSERT INTO projects (name, created_by) VALUES ('HFP-Verborgen', $1::uuid) RETURNING id::text`, maker.ID)
	author := e.infraSight("Ali", "Autor")
	com := func(text, refType, refID string, by *users.User) string {
		return e.id(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, NULLIF($2, ''), NULLIF($3, '')::uuid, $4, false, $5::uuid) RETURNING id::text`, m.root, refType, refID, text, by.ID)
	}
	for _, c := range []struct {
		name string
		u    *users.User
		by   *users.User
	}{{"Verfasser nur mit Anlagen-Sicht", author, author}, {"Moderator ohne Art-Recht", m.noKind, maker},
		{"Moderator mit Art-Rechten ohne projects.view", m.full, maker}} {
		if !containsStr(e.h.infraHistorySightOf(histReq(c.u, m.root), m.root).hidden, hiddenProj) {
			t.Fatalf("%s: Projekt nicht verborgen – Test wirkungslos", c.name)
		}
		free := com("HFP-frei", "", "", c.by)
		if got := m.do(c.u, "edit", free); got.code != 200 || got.trigger == "" || m.state(free) != "HM-geaendert/false" {
			t.Errorf("%s, bearbeiten: %+v, Stand %q", c.name, got, m.state(free))
		}
		if got := m.do(c.u, "pin", free); got.code != 200 || got.trigger == "" || m.state(free) != "HM-geaendert/true" {
			t.Errorf("%s, anheften: %+v, Stand %q", c.name, got, m.state(free))
		}
		if got := m.do(c.u, "delete", free); got.code != 200 || got.trigger == "" || m.state(free) != "" {
			t.Errorf("%s, löschen: %+v, Stand %q", c.name, got, m.state(free))
		}
	}
	unknown := m.do(m.full, "edit", "01a2479f-0000-7000-8000-00000000abcd")
	if unknown.code != 403 || unknown.trigger != "" {
		t.Fatalf("unbekannt: %+v", unknown)
	}
	// Gegenproben: verborgenes Projekt als Bezug; reiner Verfasser ohne faults.view am eigenen
	// Kommentar mit Bezug; reiner Verfasser an einem fremden freien Kommentar.
	projCom := com("HFP-Projekt", "project", hiddenProj, m.full)
	faultCom := com("HFP-Stoerung", "fault", m.faultA, author)
	foreignFree := com("HFP-fremd", "", "", maker)
	for _, c := range []struct {
		name    string
		u       *users.User
		comment string
	}{{"Bezug auf verborgenes Projekt", m.full, projCom}, {"reiner Verfasser ohne Sicht auf den Bezug", author, faultCom},
		{"reiner Verfasser am fremden freien Kommentar", author, foreignFree}} {
		before := m.state(c.comment)
		for _, action := range []string{"edit", "pin", "delete"} {
			if got := m.do(c.u, action, c.comment); got != unknown {
				t.Errorf("%s, %s: %+v, erwartet %+v", c.name, action, got, unknown)
			}
		}
		if m.state(c.comment) != before {
			t.Errorf("%s: Kommentar verändert", c.name)
		}
	}
}

// histCommentIDs: die Kennungen der Kommentare, die die Historie der Anlage der Person zeigt.
func histCommentIDs(t *testing.T, e *histEnv, u *users.User, infra string) map[string]bool {
	t.Helper()
	res, err := e.h.loadInfraHistory(context.Background(), histReq(u, infra), infra, parseInfraHistoryFilter(histReq(u, infra)), infraHistoryPageLimit)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, en := range res.Entries {
		if en.Module == "comment" {
			ids[en.ID] = true
		}
	}
	return ids
}

// Wird der Vorgang eines Kommentars nach dem Kommentieren an eine Anlage außerhalb des Teilbaums
// verschoben (gleiche Abteilung), zeigt die Historie der alten Anlage den Kommentar der begrenzten
// Rolle nicht mehr – und ändern lässt er sich dann auch nicht (wie eine unbekannte Kennung). Die
// unbegrenzte Rolle sieht und ändert ihn.
func TestInfraCommentMovedRefHiddenAndLocked(t *testing.T) {
	m := newHistModEnv(t)
	e := m.e
	elsewhere := e.infra("Anderswo", "", m.deptA)
	maker := e.user("Max", "Macher")
	f := e.fault("HMV-Stoerung", "", m.inA, maker)
	mk := func() string {
		return e.id(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, 'fault', $2::uuid, 'HMV-Kommentar', false, $3::uuid) RETURNING id::text`, m.root, f, m.scoped.ID)
	}
	before := mk()
	if !histCommentIDs(t, e, m.scoped, m.root)[before] {
		t.Fatal("vor dem Verschieben: Kommentar für die begrenzte Rolle nicht sichtbar – Test wirkungslos")
	}
	e.exec(`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f, elsewhere)
	unknown := m.do(m.scoped, "edit", "01a2479f-0000-7000-8000-00000000abcd")
	if histCommentIDs(t, e, m.scoped, m.root)[before] {
		t.Error("begrenzte Rolle sieht den Kommentar zum verschobenen Vorgang")
	}
	state := m.state(before)
	for _, action := range []string{"edit", "pin", "delete"} {
		if got := m.do(m.scoped, action, before); got != unknown || got.code != 403 || got.trigger != "" {
			t.Errorf("begrenzte Rolle (Verfasser und Moderator), %s: %+v, erwartet %+v", action, got, unknown)
		}
	}
	if m.state(before) != state {
		t.Error("Kommentar zum verschobenen Vorgang verändert")
	}
	if !histCommentIDs(t, e, m.full, m.root)[before] {
		t.Error("unbegrenzte Rolle sieht den Kommentar nicht")
	}
	if got := m.do(m.full, "edit", before); got.code != 200 || got.trigger == "" || m.state(before) != "HM-geaendert/false" {
		t.Errorf("unbegrenzte Rolle, bearbeiten: %+v, Stand %q", got, m.state(before))
	}
	if got := m.do(m.full, "pin", before); got.code != 200 || m.state(before) != "HM-geaendert/true" {
		t.Errorf("unbegrenzte Rolle, anheften: %+v", got)
	}
	if got := m.do(m.full, "delete", before); got.code != 200 || m.state(before) != "" {
		t.Errorf("unbegrenzte Rolle, löschen: %+v", got)
	}
}

// Anzeige und Änderbarkeit an denselben Daten: Jeder Kommentar, den die Historie der Person zeigt,
// lässt sich bearbeiten; jeder andere antwortet wie eine unbekannte Kennung. Kommentare: frei, Bezug
// in A, in B, verschobener Vorgang, gelöschter Vorgang, sichtbares und verborgenes Projekt.
func TestInfraCommentVisibleEqualsEditable(t *testing.T) {
	m := newHistModEnv(t)
	e := m.e
	maker := e.user("Vera", "Vergleich")
	elsewhere := e.infra("Fern", "", m.deptA)
	moved := e.fault("HVE-verschoben", "", elsewhere, maker)
	gone := e.fault("HVE-geloescht", "", elsewhere, maker)
	projHidden := e.row("projects", `INSERT INTO projects (name, created_by) VALUES ('HVE-Verborgen', $1::uuid) RETURNING id::text`, maker.ID)
	projMine := e.row("projects", `INSERT INTO projects (name, created_by) VALUES ('HVE-Beteiligt', $1::uuid) RETURNING id::text`, maker.ID)
	com := func(refType, refID string) string {
		return e.id(`INSERT INTO infrastructure_comments (infrastructure_id, ref_type, ref_id, text, pinned, created_by)
			VALUES ($1::uuid, NULLIF($2, ''), NULLIF($3, '')::uuid, 'HVE', false, $4::uuid) RETURNING id::text`, m.root, refType, refID, maker.ID)
	}
	comments := map[string]string{
		"frei": com("", ""), "Bezug A": m.comA, "Bezug B": m.comB, "verschoben": com("fault", moved),
		"gelöscht": com("fault", gone), "Projekt verborgen": com("project", projHidden), "Projekt beteiligt": com("project", projMine),
	}
	e.exec(`DELETE FROM faults WHERE id = $1::uuid`, gone)
	withProj := e.infraViewer("Wanda", "Projekte")
	e.grant(withProj, "system.manage_users", "")
	e.grant(withProj, permProjectsView, "")
	for _, u := range []*users.User{m.scoped, m.noKind, m.full, withProj} {
		e.exec(`UPDATE projects SET responsible_to = $2::uuid WHERE id = $1::uuid`, projMine, u.ID)
		visible := histCommentIDs(t, e, u, m.root)
		unknown := m.do(u, "edit", "01a2479f-0000-7000-8000-00000000abcd")
		seen := 0
		for name, id := range comments {
			got := m.do(u, "edit", id)
			if visible[id] {
				seen++
				if got.code != 200 || got.trigger == "" {
					t.Errorf("%s, %s: sichtbar, aber nicht änderbar: %+v", u.FirstName, name, got)
				}
			} else if got != unknown {
				t.Errorf("%s, %s: nicht sichtbar, aber %+v (unbekannt: %+v)", u.FirstName, name, got, unknown)
			}
		}
		t.Logf("%s: %d von %d Kommentaren sichtbar und änderbar", u.FirstName, seen, len(comments))
	}
}

// Eine sichtbare Aufgabe mit einem Projekt in einer fremden Abteilung zeigt der auf eine Abteilung
// begrenzten Rolle keinen Projektnamen (auch mit projects.view überall); liegt das Projekt in der
// eigenen Abteilung, erscheint er.
func TestInfraHistoryTaskProjectForeignDept(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	role := "projdept" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.user("Dora", "Dept")
	scoped.Role = users.Role(role)
	e.grant(scoped, "infrastructure.view", "")
	e.grant(scoped, "tasks.view", "")
	e.grant(scoped, permProjectsView, "")
	pB := e.row("projects", `INSERT INTO projects (name, infrastructure_id, created_by) VALUES ('HPF-FremdProjekt', $1::uuid, $2::uuid) RETURNING id::text`, inB, maker.ID)
	pA := e.row("projects", `INSERT INTO projects (name, infrastructure_id, created_by) VALUES ('HPF-EigenProjekt', $1::uuid, $2::uuid) RETURNING id::text`, inA, maker.ID)
	e.row("tasks", `INSERT INTO tasks (title, status, infrastructure_id, project_id, created_by) VALUES ('HPF-AufgabeB', 'open', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, inA, pB, maker.ID)
	e.row("tasks", `INSERT INTO tasks (title, status, infrastructure_id, project_id, created_by) VALUES ('HPF-AufgabeA', 'open', $1::uuid, $2::uuid, $3::uuid) RETURNING id::text`, inA, pA, maker.ID)
	body := e.getInfra(scoped, root, "")
	text := body.Body.String()
	if !strings.Contains(text, "HPF-AufgabeB") || !strings.Contains(text, "HPF-AufgabeA") {
		t.Fatal("Aufgaben fehlen – Test wirkungslos")
	}
	if strings.Contains(text, "HPF-FremdProjekt") || strings.Contains(histCSV(t, e, scoped, root, ""), "HPF-FremdProjekt") {
		t.Error("Projektname aus fremder Abteilung sichtbar")
	}
	if strings.Contains(e.getInfra(scoped, root, "q=FremdProjekt").Body.String(), "HPF-AufgabeB") {
		t.Error("Suche nach dem fremden Projektnamen findet die Aufgabe")
	}
	if !strings.Contains(text, "HPF-EigenProjekt") {
		t.Error("Projektname aus eigener Abteilung fehlt")
	}
}
