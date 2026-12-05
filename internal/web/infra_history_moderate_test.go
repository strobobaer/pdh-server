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
	root, faultB         string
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
	return &histModEnv{e: e, root: root, faultB: fb, comB: com("HM-Kom-B", fb, scoped), comA: com("HM-Kom-A", fa, maker),
		scoped: scoped, noKind: noKind, full: full}
}

type histResp struct {
	code          int
	body, trigger string
}

// do: Bearbeiten, Anheften oder Löschen eines Kommentars über den Router.
func (m *histModEnv) do(u *users.User, action, comment string) histResp {
	m.e.t.Helper()
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/comments/{commentId}/edit", m.e.h.InfraCommentEditWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/pin", m.e.h.InfraCommentPinWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/delete", m.e.h.InfraCommentDeleteWeb)
	form := url.Values{"text": {"HM-geaendert"}}
	req := httptest.NewRequest("POST", "/infrastructure/"+m.root+"/comments/"+comment+"/"+action, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return histResp{w.Code, w.Body.String(), w.Header().Get("HX-Trigger")}
}

// state: Text und Anheftung eines Kommentars ("" = gelöscht).
func (m *histModEnv) state(comment string) string {
	var text string
	var pinned bool
	if err := m.e.pool.QueryRow(m.e.ctx, `SELECT text, pinned FROM infrastructure_comments WHERE id = $1::uuid`, comment).Scan(&text, &pinned); err != nil {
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
	post := func(ref string) (int64, string) {
		r := chi.NewRouter()
		r.Post("/infrastructure/{id}/comments", h.InfraCommentAddWeb)
		form := url.Values{"text": {"HW4-" + m.e.sfx}, "ref": {ref}}
		req := httptest.NewRequest("POST", "/infrastructure/"+m.root+"/comments", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = req.WithContext(context.WithValue(req.Context(), "user", m.scoped))
		before := c.n.Load()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return c.n.Load() - before, w.Body.String()
	}
	nForeign, bForeign := post("fault:" + m.faultB)
	nUnknown, bUnknown := post("fault:01a2479f-0000-7000-8000-00000000abcd")
	if nForeign != nUnknown || bForeign != bUnknown || !strings.Contains(bForeign, msgInfraRefRejected) {
		t.Errorf("fremd: %d Abfragen %q; unbekannt: %d Abfragen %q", nForeign, bForeign, nUnknown, bUnknown)
	}
	t.Logf("Abfragen je Speichern mit abgelehntem Bezug: fremd %d, unbekannt %d", nForeign, nUnknown)
}
