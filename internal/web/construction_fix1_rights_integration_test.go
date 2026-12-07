//go:build integration

// Projektmodus B1, Korrekturrunde nach Aufgabe 10: Selbstaufnahme in ein fremdes Bauprojekt (W2) und
// die Ablehnungsfälle der Schaltwege (W3).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionFix1Rights
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

type b10Rights struct {
	e      *b5Env
	h      *Handler
	router chi.Router
	role   string
}

func newB10Rights(t *testing.T) *b10Rights {
	e := newB5Env(t)
	b10Cleanup(e)
	h := newB6Handler(e)
	h.tmpl = loadTestTemplates(t)
	h.constructionSwitch = true
	router := chi.NewRouter()
	router.Get("/infrastructure/{id}/construction/preview", h.InfraConstructionPreviewWeb)
	router.Post("/infrastructure/{id}/construction", h.InfraConstructionOnWeb)
	router.Post("/infrastructure/{id}/construction/off", h.InfraConstructionOffWeb)
	router.Post("/infrastructure", h.InfraCreate)
	return &b10Rights{e: e, h: h, router: router, role: "b10r" + e.sfx}
}

func (b *b10Rights) do(uid, role, method, path string, form url.Values) *httptest.ResponseRecorder {
	if role == "" {
		role = b.role
	}
	var body *strings.Reader
	if method == http.MethodGet {
		path += "?" + form.Encode()
		body = strings.NewReader("")
	} else {
		body = strings.NewReader(form.Encode())
	}
	req := withUser(httptest.NewRequest(method, path, body), &users.User{ID: uid, Role: users.Role(role)})
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	b.router.ServeHTTP(rec, req)
	return rec
}

func (b *b10Rights) mark(id string) string {
	return b.e.id(`SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id)
}

func (b *b10Rights) member(project, uid string) bool {
	var ok bool
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT EXISTS (SELECT 1 FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid)`, project, uid).Scan(&ok))
	return ok
}

// W2: Sonderrecht nur in Abteilung A, das Projekt hat schon einen Bau in Abteilung B – Einschalten mit
// diesem Projekt (und Anlegen im Bau) ist abgelehnt; Gegenproben: Projektleitung und Projekt ohne Bau.
func TestConstructionFix1RightsSelfJoin(t *testing.T) {
	b := newB10Rights(t)
	e := b.e
	deptB := e.dept("B10B")
	y := e.infra("B10 Fremdbau ", deptB, "")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL WHERE id = $1::uuid`, y)
	})
	s := e.user("b10s", b.role, false)
	e.grant(s, "infrastructure.construction", e.deptA, true)
	for _, p := range []string{"infrastructure.view", "infrastructure.edit", "projects.view", "projects.edit"} {
		e.grant(s, p, "", true)
	}
	e.warm()
	e.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW() WHERE id = $1::uuid`, y, e.project)
	p3 := e.otherProject() // ohne Bau

	pf := url.Values{"project_id": {e.project}}
	if rec := b.do(s, "", http.MethodPost, "/infrastructure/"+e.halle+"/construction", pf); rec.Code != http.StatusForbidden || b.mark(e.halle) != "" || b.member(e.project, s) {
		t.Fatalf("Selbstaufnahme über das Einschalten: HTTP %d, Kennzeichen %q, Mitglied %v", rec.Code, b.mark(e.halle), b.member(e.project, s))
	}
	if rec := b.do(s, "", http.MethodGet, "/infrastructure/"+e.halle+"/construction/preview", pf); rec.Code != http.StatusForbidden {
		t.Errorf("Vorschau mit fremdem Bauprojekt: HTTP %d statt 403", rec.Code)
	}
	cf := url.Values{"name": {"B10 Neu S " + e.sfx}, "type": {"plant"}, "parent_id": {e.halle}, "construction": {"1"}, "construction_project_id": {e.project}}
	if rec := b.do(s, "", http.MethodPost, "/infrastructure", cf); rec.Code != http.StatusForbidden || b.member(e.project, s) {
		t.Errorf("Anlegen im Bau mit fremdem Bauprojekt: HTTP %d, Mitglied %v", rec.Code, b.member(e.project, s))
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM infrastructure WHERE name = $1`, "B10 Neu S "+e.sfx).Scan(&n))
	if n != 0 {
		t.Error("Anlegen im Bau: Anlage trotz Ablehnung angelegt")
	}

	// Gegenprobe 1: Projekt ohne Bau – das Einschalten geht
	if rec := b.do(s, "", http.MethodPost, "/infrastructure/"+e.halle+"/construction", url.Values{"project_id": {p3}}); !redirectOK(rec) || b.mark(e.halle) != p3 || !b.member(p3, s) {
		t.Fatalf("Gegenprobe Projekt ohne Bau: HTTP %d %s, Kennzeichen %q", rec.Code, rec.Header().Get("Location"), b.mark(e.halle))
	}
	if rec := b.do(s, "", http.MethodPost, "/infrastructure/"+e.halle+"/construction/off", nil); !redirectOK(rec) {
		t.Fatalf("Beenden: HTTP %d", rec.Code)
	}
	// Gegenprobe 2: s ist Projektleitung des Bauprojekts – das Einschalten geht
	e.exec(`UPDATE projects SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.project, s)
	if rec := b.do(s, "", http.MethodPost, "/infrastructure/"+e.halle+"/construction", pf); !redirectOK(rec) || b.mark(e.halle) != e.project {
		t.Fatalf("Gegenprobe Projektleitung: HTTP %d %s, Kennzeichen %q", rec.Code, rec.Header().Get("Location"), b.mark(e.halle))
	}
}

// W3 (b)–(d): unbekanntes oder nicht sichtbares Projekt, neues Projekt ohne Recht, Sonderrecht nur in
// einer anderen Abteilung – auf allen Wegen 403, nichts geändert, nichts angelegt.
func TestConstructionFix1RightsRefusals(t *testing.T) {
	b := newB10Rights(t)
	e := b.e
	deptB := e.dept("B10B")
	y := e.infra("B10 Anlage B ", deptB, "")
	// n: Sonderrecht überall, aber keine Projektrechte
	n := e.user("b10n", b.role, false)
	e.grant(n, "infrastructure.construction", "", true)
	e.grant(n, "infrastructure.view", "", true)
	e.grant(n, "infrastructure.edit", "", true)
	// s: Sonderrecht nur in Abteilung A, alle Projektrechte
	s := e.user("b10s", b.role, false)
	e.grant(s, "infrastructure.construction", e.deptA, true)
	for _, p := range []string{"infrastructure.view", "infrastructure.edit", "projects.view", "projects.edit"} {
		e.grant(s, p, "", true)
	}
	e.warm()
	p3 := e.otherProject()
	unknown := "00000000-0000-4000-8000-000000000001"

	expect403 := func(what string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: HTTP %d statt 403", what, rec.Code)
		}
	}
	// (b) Projekt, das die Person nicht sehen darf, und unbekannte Kennung
	for _, pid := range []string{e.project, unknown} {
		pf := url.Values{"project_id": {pid}}
		expect403("n Vorschau "+pid, b.do(n, "", http.MethodGet, "/infrastructure/"+e.halle+"/construction/preview", pf))
		expect403("n Einschalten "+pid, b.do(n, "", http.MethodPost, "/infrastructure/"+e.halle+"/construction", pf))
		expect403("n Anlegen "+pid, b.do(n, "", http.MethodPost, "/infrastructure", url.Values{"name": {"B10 Neu N " + e.sfx}, "type": {"plant"},
			"parent_id": {e.halle}, "construction": {"1"}, "construction_project_id": {pid}}))
	}
	if b.mark(e.halle) != "" {
		t.Errorf("Halle trägt nach den Ablehnungen das Kennzeichen %q", b.mark(e.halle))
	}
	// (c) neues Projekt ohne projects.edit
	name := "B10 Projekt ohne Recht " + e.sfx
	expect403("n neues Projekt", b.do(n, "", http.MethodPost, "/infrastructure/"+e.halle+"/construction", url.Values{"new_project_name": {name}}))
	var cnt int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM projects WHERE name = $1`, name).Scan(&cnt))
	if cnt != 0 {
		t.Error("Projekt trotz fehlendem Recht angelegt")
	}
	// (d) Sonderrecht nur in A, Anlage in B: alle drei Wege; oberste Ebene nur mit dem Recht überall
	pf := url.Values{"project_id": {p3}}
	expect403("s Vorschau Anlage B", b.do(s, "", http.MethodGet, "/infrastructure/"+y+"/construction/preview", pf))
	expect403("s Einschalten Anlage B", b.do(s, "", http.MethodPost, "/infrastructure/"+y+"/construction", pf))
	expect403("s Beenden Anlage B", b.do(s, "", http.MethodPost, "/infrastructure/"+y+"/construction/off", nil))
	expect403("s Anlegen unter Anlage B", b.do(s, "", http.MethodPost, "/infrastructure", url.Values{"name": {"B10 Neu S " + e.sfx}, "type": {"plant"},
		"parent_id": {y}, "construction": {"1"}, "construction_project_id": {p3}}))
	expect403("s Anlegen oberste Ebene", b.do(s, "", http.MethodPost, "/infrastructure", url.Values{"name": {"B10 Neu S " + e.sfx}, "type": {"plant"},
		"parent_id": {""}, "construction": {"1"}, "construction_project_id": {p3}}))
	if b.mark(y) != "" {
		t.Errorf("Anlage B trägt das Kennzeichen %q", b.mark(y))
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM infrastructure WHERE name LIKE 'B10 Neu%' || $1`, e.sfx).Scan(&cnt))
	if cnt != 0 {
		t.Errorf("%d Anlagen trotz Ablehnung angelegt", cnt)
	}
}

// W3 (a): Aufnehmen nur wählbarer Personen. Über den Weg (nur die Vorschau-Liste) und in
// setConstruction selbst: Systembenutzer, Bots und inaktive Personen werden nie Mitglied.
func TestConstructionFix1RightsAddMember(t *testing.T) {
	b := newB10Rights(t)
	e := b.e
	admin := e.user("b10ad", "admin", false)
	sys := e.user("b10sys", b.role, true)
	bot := e.user("b10bot", b.role, false)
	e.exec(`UPDATE users SET is_bot = true WHERE id = $1::uuid`, bot)
	off := e.user("b10off", b.role, false)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, off)
	p3 := e.otherProject()
	e.warm()
	unknown := "00000000-0000-4000-8000-000000000002"

	for _, who := range []string{sys, bot, off, unknown} {
		rec := b.do(admin, "admin", http.MethodPost, "/infrastructure/"+e.halle+"/construction", url.Values{"project_id": {p3}, "add_member": {who}})
		loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
		if !redirectErr(rec) || !strings.Contains(loc, msgConstructionOutsider) || b.mark(e.halle) != "" {
			t.Errorf("add_member %s: HTTP %d %s, Kennzeichen %q", who, rec.Code, loc, b.mark(e.halle))
		}
	}
	// setConstruction selbst filtert (die Liste wird vorher, außerhalb der Transaktion, berechnet)
	req := withUser(httptest.NewRequest(http.MethodPost, "/", nil), &users.User{ID: admin, Role: "admin"})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	e.must(b.h.setConstruction(e.ctx, tx, req, e.halle, p3, admin, []string{sys, bot, off}))
	e.must(tx.Commit(e.ctx))
	for _, who := range []string{sys, bot, off} {
		if b.member(p3, who) {
			t.Errorf("%s wurde Mitglied, obwohl nicht wählbar", who)
		}
	}
	if !b.member(p3, admin) {
		t.Error("die einschaltende Person ist nicht Mitglied")
	}
	// die einschaltende Person selbst nicht wählbar: abgelehnt, nichts geändert
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL WHERE id = $1::uuid`, e.halle)
	tx2, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx2.Rollback(context.Background())
	if err := b.h.setConstruction(e.ctx, tx2, req, e.halle, p3, off, nil); err == nil {
		t.Error("Einschalten mit inaktiver Person als Handelnder nicht abgelehnt")
	}
}
