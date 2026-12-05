//go:build integration

// Anlage selbst an Anlagen im Bau (Projektmodus B1, Aufgabe 5): Nicht-Mitglieder sehen statt der
// Anlage eine Hinweisseite (QR-Code und Unteranlagen leiten auf den obersten Knoten im Bau), alle
// anderen Wege der Anlage sind gesperrt, und niemand außer den Mitgliedern hängt etwas an eine
// solche Anlage (Schreibnetz, Prüfung nach ParseMultipartForm, Etiketten, Wartungsauftrag).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestConstruction(InfraPaths|WriteGuard|MaintTaskInfra)' ./internal/web/
package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/it"
	"pdh/internal/modules/tickets"
)

// b5Env: Halle (Abteilung A) › Linie (im Bau, Projekt P) › Presse.
type b5Env struct {
	*atEnv
	deptA, halle, linie, presse, project, projectName, creator string
}

func newB5Env(t *testing.T) *b5Env {
	e := &b5Env{atEnv: newATEnv(t)}
	e.deptA = e.dept("B5A")
	e.halle = e.infra("B5 Halle ", e.deptA, "")
	e.linie = e.infra("B5 Linie ", "", e.halle)
	e.presse = e.infra("B5 Presse ", "", e.linie)
	e.creator = e.user("b5cr", "b5x"+e.sfx, false)
	e.exec(`UPDATE users SET first_name = 'Bea', last_name = 'Bauleitung' WHERE id = $1::uuid`, e.creator)
	e.projectName = "B5 Projekt " + e.sfx
	e.project = e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, e.projectName, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.linie)
		_, _ = e.pool.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid`, e.project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, e.project)
	})
	return e
}

func (e *b5Env) build() {
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, e.project, e.linie)
}

func (e *b5Env) member(uid string) {
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, e.project, uid)
}

func (e *b5Env) token(uid string) string {
	e.t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(cpSecret))
	e.must(err)
	return tok
}

// b5Through: Antwort der Platzhalter-Handler – kommt sie, hat die Sperre durchgelassen.
const b5Through = "B5-DURCHGELASSEN"

func TestConstructionInfraPaths(t *testing.T) {
	e := newB5Env(t)
	tmpl := loadTestTemplates(t) // vor dem Wechsel des Arbeitsverzeichnisses
	roleX := "b5x" + e.sfx
	x := e.user("b5xx", roleX, false) // Anlagen sehen und bearbeiten überall, kein Mitglied
	e.grant(x, "infrastructure.view", "", true)
	e.grant(x, "infrastructure.edit", "", true)
	xp := e.user("b5xp", roleX, false) // dazu Projekte sehen, neuer Rahmen
	e.grant(xp, "infrastructure.view", "", true)
	e.grant(xp, "projects.view", "", true)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, xp)
	xi := e.user("b5xi", roleX, false) // dazu IT und Energie sehen
	e.grant(xi, "infrastructure.view", "", true)
	e.grant(xi, "it.view", "", true)
	e.grant(xi, permEnergyView, "", true)
	nv := e.user("b5nv", roleX, false) // ohne Recht an Anlagen
	m := e.user("b5mm", roleX, false)  // Mitglied
	e.grant(m, "infrastructure.view", "", true)
	e.grant(m, "infrastructure.edit", "", true)
	g := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"B5 IT "+e.sfx, e.creator, e.presse)
	meter := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id) VALUES ($1, $2, $3::uuid) RETURNING id::text`, "B5M-"+e.sfx, "B5 Zähler "+e.sfx, e.presse)
	att := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
		VALUES ('infrastructure', $1::uuid, 'plan.pdf', '/tmp/b5-plan.pdf', 'application/pdf', 1, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE id = $1::uuid`, att)
		_, _ = e.pool.Exec(bg, `DELETE FROM energy_meters WHERE id = $1::uuid`, meter)
		_, _ = e.pool.Exec(bg, `DELETE FROM it_assets WHERE id = $1::uuid`, g)
	})
	e.member(m)
	e.build()
	e.warm()
	t.Chdir("../..") // Vorlagen per ParseFiles wie InfraDetail

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret, tmpl: tmpl}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}

	durch := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(b5Through)) }
	web := chi.NewRouter()
	web.Get("/infrastructure/{id}", durch)
	web.Get("/infrastructure/{id}/history.csv", durch)
	web.Post("/infrastructure/{id}/edit", func(w http.ResponseWriter, r *http.Request) {
		_, _ = e.pool.Exec(r.Context(), `UPDATE infrastructure SET name = name || ' geändert' WHERE id = $1::uuid`, chi.URLParam(r, "id"))
		durch(w, r)
	})
	web.Get("/a/{id}", durch)
	web.Get("/records/history/{module}/{id}", durch)
	web.Post("/records/{refType}/{id}/people", durch)
	api := chi.NewRouter()
	api.HandleFunc("/infrastructure/{id}", durch)
	api.HandleFunc("/attachments/{refType}/{refID}", durch)
	api.Delete("/attachments/{id}", durch)
	apiScoped := h.APIDepartmentScope(http.StripPrefix("/api/v1", api))
	webScoped := h.DepartmentScopeMiddleware(h.ConstructionInfraMiddleware(web))
	root := h.PermissionGateMiddleware(h.ConstructionWriteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			apiScoped.ServeHTTP(w, r)
			return
		}
		uid, _ := h.requestCredentials(r)
		u, err := h.users.GetByID(r.Context(), uid)
		if err != nil || u == nil {
			http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
			return
		}
		webScoped.ServeHTTP(w, withUser(r, u))
	})))
	do := func(uid, method, path string) *httptest.ResponseRecorder {
		t.Helper()
		tok := e.token(uid)
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		if strings.HasPrefix(path, "/api/") {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	expect := func(name string, rec *httptest.ResponseRecorder, code int, text string) {
		t.Helper()
		if rec.Code != code || (text != "" && !strings.Contains(rec.Body.String(), text)) {
			body := rec.Body.String()
			if len(body) > 300 {
				body = body[:300] + " …"
			}
			t.Errorf("%s: HTTP %d %q, erwartet %d mit %q", name, rec.Code, strings.TrimSpace(body), code, text)
		}
	}
	lacks := func(name string, rec *httptest.ResponseRecorder, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if i := strings.Index(rec.Body.String(), s); i >= 0 {
				b := rec.Body.String()
				t.Errorf("%s: enthält %q (…%s…)", name, s, b[max(0, i-80):min(len(b), i+len(s)+40)])
			}
		}
	}
	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	presseName, linieName := name(e.presse), name(e.linie)

	// Hinweisseite statt der Anlage
	page := do(x, http.MethodGet, "/infrastructure/"+e.linie)
	expect("X Linie", page, http.StatusOK, "Diese Anlage ist im Bau")
	expect("X Linie Ansprechperson", page, http.StatusOK, "Bea Bauleitung")
	expect("X Linie Name", page, http.StatusOK, linieName)
	expect("X Linie Wasserzeichen", page, http.StatusOK, `aria-hidden="true"`)
	lacks("X Linie", page, b5Through, "Stammdaten", e.projectName, presseName, "IT-Geräte", "Messstellen", `class="ft-top"`)
	page = do(xp, http.MethodGet, "/infrastructure/"+e.linie)
	expect("XP Linie (Projekte sehen, neuer Rahmen)", page, http.StatusOK, e.projectName)
	expect("XP Linie neuer Rahmen", page, http.StatusOK, `class="ft-top"`)
	page = do(xi, http.MethodGet, "/infrastructure/"+e.linie)
	expect("XI Linie IT", page, http.StatusOK, "1 IT-Geräte")
	expect("XI Linie Messstellen", page, http.StatusOK, "1 Messstellen")
	expect("XI Linie Verweis IT", page, http.StatusOK, `href="/it"`)
	expect("XI Linie Verweis Energie", page, http.StatusOK, `href="/energy/meters"`)
	lacks("XI Linie", page, presseName, "B5 IT "+e.sfx, "B5 Zähler "+e.sfx, e.projectName)

	// Unteranlagen und QR-Code: zum obersten Knoten im Bau, ohne Abfrage-Teil
	rec := do(x, http.MethodGet, "/infrastructure/"+e.presse+"?tab=master")
	expect("X Presse", rec, http.StatusFound, "")
	if loc := rec.Header().Get("Location"); loc != "/infrastructure/"+e.linie {
		t.Errorf("X Presse: Weiterleitung %q", loc)
	}
	rec = do(x, http.MethodGet, "/a/"+e.presse)
	expect("X QR Presse", rec, http.StatusFound, "")
	if loc := rec.Header().Get("Location"); loc != "/a/"+e.linie {
		t.Errorf("X QR Presse: Weiterleitung %q", loc)
	}
	expect("X QR Linie", do(x, http.MethodGet, "/a/"+e.linie), http.StatusOK, "Diese Anlage ist im Bau")
	expect("X QR IT-Gerät an Presse", do(x, http.MethodGet, "/a/"+g), http.StatusOK, b5Through)

	// alle anderen Wege der Anlage: gesperrt
	expect("X Verlauf CSV", do(x, http.MethodGet, "/infrastructure/"+e.linie+"/history.csv"), http.StatusForbidden, msgConstructionLocked)
	expect("X Verlauf Datensatz", do(x, http.MethodGet, "/records/history/infrastructure/"+e.presse), http.StatusForbidden, msgConstructionLocked)
	expect("X Beteiligte", do(x, http.MethodPost, "/records/infrastructure/"+e.presse+"/people"), http.StatusForbidden, msgConstructionLocked)
	expect("X bearbeiten", do(x, http.MethodPost, "/infrastructure/"+e.linie+"/edit"), http.StatusForbidden, msgConstructionLocked)
	if got := name(e.linie); got != linieName {
		t.Errorf("X bearbeiten: Name %q statt unverändert", got)
	}
	expect("X Schnittstelle schreiben", do(x, http.MethodPost, "/api/v1/infrastructure/"+e.linie), http.StatusForbidden, msgConstructionLocked)
	expect("X Schnittstelle lesen", do(x, http.MethodGet, "/api/v1/infrastructure/"+e.presse), http.StatusForbidden, msgConstructionLocked)
	expect("X Anhänge lesen", do(x, http.MethodGet, "/api/v1/attachments/infrastructure/"+e.presse), http.StatusForbidden, msgConstructionLocked)
	expect("X Anhang hochladen", do(x, http.MethodPost, "/api/v1/attachments/infrastructure/"+e.presse), http.StatusForbidden, msgConstructionLocked)
	expect("X Anhang löschen", do(x, http.MethodDelete, "/api/v1/attachments/"+att), http.StatusForbidden, msgConstructionLocked)
	expect("X Halle", do(x, http.MethodGet, "/infrastructure/"+e.halle), http.StatusOK, b5Through)
	expect("X Anhänge Halle", do(x, http.MethodGet, "/api/v1/attachments/infrastructure/"+e.halle), http.StatusOK, b5Through)

	// ohne Recht an Anlagen: der Handler antwortet wie bisher
	expect("NV Linie", do(nv, http.MethodGet, "/infrastructure/"+e.linie), http.StatusOK, b5Through)

	// Mitglied: wie ohne Projektmodus
	expect("M Linie", do(m, http.MethodGet, "/infrastructure/"+e.linie), http.StatusOK, b5Through)
	expect("M Presse", do(m, http.MethodGet, "/infrastructure/"+e.presse+"?tab=master"), http.StatusOK, b5Through)
	expect("M QR Presse", do(m, http.MethodGet, "/a/"+e.presse), http.StatusOK, b5Through)
	expect("M Verlauf CSV", do(m, http.MethodGet, "/infrastructure/"+e.linie+"/history.csv"), http.StatusOK, b5Through)
	expect("M Verlauf Datensatz", do(m, http.MethodGet, "/records/history/infrastructure/"+e.presse), http.StatusOK, b5Through)
	expect("M Anhänge lesen", do(m, http.MethodGet, "/api/v1/attachments/infrastructure/"+e.presse), http.StatusOK, b5Through)
	expect("M Anhang löschen", do(m, http.MethodDelete, "/api/v1/attachments/"+att), http.StatusOK, b5Through)
	expect("M bearbeiten", do(m, http.MethodPost, "/infrastructure/"+e.linie+"/edit"), http.StatusOK, b5Through)
	if got := name(e.linie); got == linieName {
		t.Error("M bearbeiten: Name unverändert")
	}

	// QR-Etiketten: gesperrte Anlagen fehlen
	xu := &users.User{ID: x, Role: users.Role(roleX)}
	items, err := h.assetLabelItems(withUser(httptest.NewRequest(http.MethodGet, "/a/labels", nil), xu), url.Values{"infra": {e.halle}, "sub": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.PartID == e.linie || item.PartID == e.presse {
			t.Errorf("Etiketten: gesperrte Anlage %s dabei", item.LocationLeaf)
		}
	}
	if len(items) != 1 {
		t.Errorf("Etiketten: %d statt 1 (Halle)", len(items))
	}
	mu := &users.User{ID: m, Role: users.Role(roleX)}
	if items, err := h.assetLabelItems(withUser(httptest.NewRequest(http.MethodGet, "/a/labels", nil), mu), url.Values{"infra": {e.halle}, "sub": {"1"}}); err != nil || len(items) != 3 {
		t.Errorf("Etiketten Mitglied: %d (%v), erwartet 3", len(items), err)
	}
}

func TestConstructionWriteGuard(t *testing.T) {
	e := newB5Env(t)
	tmpl := loadTestTemplates(t)
	roleX := "b5w" + e.sfx
	perms := func(uid string) {
		for _, p := range []string{"faults.view", "faults.create", "it.view", "it.edit", "infrastructure.view"} {
			e.grant(uid, p, "", true)
		}
	}
	x := e.user("b5wx", roleX, false) // kein Mitglied
	perms(x)
	m := e.user("b5wm", roleX, false) // Mitglied
	perms(m)
	term := e.user("b5wt", "terminal", true) // Terminal an der Halle, zunächst kein Mitglied
	e.exec(`UPDATE users SET terminal_infrastructure_id = $2::uuid WHERE id = $1::uuid`, term, e.halle)
	gHalle := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"B5W IT Halle "+e.sfx, e.creator, e.halle)
	gPresse := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"B5W IT Presse "+e.sfx, e.creator, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		ids := []string{e.halle, e.linie, e.presse}
		_, _ = e.pool.Exec(bg, `DELETE FROM it_assets WHERE infrastructure_id = ANY($1::uuid[])`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE infrastructure_id = ANY($1::uuid[])`, ids)
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)
	})
	e.member(m)
	e.build()
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret, tmpl: tmpl,
		faults: faults.NewService(faults.NewRepository(e.pool), nil), tickets: tickets.NewService(tickets.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	terminalTemplatePath = "../../web/templates/terminal.gohtml"

	api := chi.NewRouter()
	api.Mount("/faults", faults.NewHandler(faults.NewService(faults.NewRepository(e.pool), nil)).Routes(cpSecret))
	api.Mount("/it", it.NewHandler(it.NewService(it.NewRepository(e.pool))).Routes(cpSecret))
	apiScoped := h.APIDepartmentScope(http.StripPrefix("/api/v1", api))
	web := chi.NewRouter()
	h.terminalRoutes(web)
	durch := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(b5Through)) }
	web.Post("/it", durch)
	web.Post("/it/{id}/edit-web", durch)
	root := h.PermissionGateMiddleware(h.ConstructionWriteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			apiScoped.ServeHTTP(w, r)
			return
		}
		web.ServeHTTP(w, r)
	})))
	send := func(uid, path, ctype string, body []byte, ctxUser *users.User) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", ctype)
		if ctxUser != nil { // Terminal: Gerätesitzung, Benutzer wie nach der Anmeldung im Kontext
			req.AddCookie(testDeviceCookie(h, uid))
			req = withUser(req, ctxUser)
		} else {
			tok := e.token(uid)
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	count := func(infra string) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM faults WHERE infrastructure_id = $1::uuid`, infra).Scan(&n))
		return n
	}
	expect := func(name string, rec *httptest.ResponseRecorder, code int, text string) {
		t.Helper()
		if rec.Code != code || (text != "" && !strings.Contains(rec.Body.String(), text) && !strings.Contains(rec.Header().Get("Location"), text)) {
			t.Errorf("%s: HTTP %d %q (%s), erwartet %d mit %q", name, rec.Code, strings.TrimSpace(rec.Body.String()), rec.Header().Get("Location"), code, text)
		}
	}
	faultJSON := func(infra string) []byte {
		return []byte(`{"title":"B5W Störung","description":"Förderband steht still","severity":"low","infrastructure_id":"` + infra + `"}`)
	}
	terminalForm := func(infra string) []byte {
		return []byte(url.Values{"infra": {infra}, "text": {"Förderband steht still"}, "kind": {"mechanical"}, "state": {"stopped"}, "name": {"B5"}}.Encode())
	}
	terminalMultipart := func(infra string, photo int) ([]byte, string) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		fw, _ := mw.CreateFormFile("files", "foto.jpg")
		_, _ = fw.Write(bytes.Repeat([]byte{0xff}, photo))
		for k, v := range map[string]string{"infra": infra, "text": "Förderband steht still", "kind": "mechanical", "state": "stopped", "name": "B5"} {
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		return b.Bytes(), mw.FormDataContentType()
	}
	const formCT = "application/x-www-form-urlencoded"
	tu := &users.User{ID: term, Role: users.Role("terminal"), IsSystemUser: true}

	// Nicht-Mitglied: keine neue Störung an der Anlage im Bau – auf keinem Weg
	expect("X JSON Presse", send(x, "/api/v1/faults", "application/json", faultJSON(e.presse), nil), http.StatusForbidden, msgConstructionLocked)
	expect("X JSON Linie (andere Schreibweise)", send(x, "/api/v1/faults", "application/json", faultJSON(strings.ToUpper(e.linie)), nil), http.StatusForbidden, msgConstructionLocked)
	expect("Terminal Formular Presse", send(term, "/terminal/stoerung", formCT, terminalForm(e.presse), tu), http.StatusForbidden, msgConstructionLocked)
	small, ct := terminalMultipart(e.presse, 10)
	expect("Terminal multipart (klein) Presse", send(term, "/terminal/stoerung", ct, small, tu), http.StatusForbidden, msgConstructionLocked)
	big, ct := terminalMultipart(e.presse, constructionGuardMaxBody+100) // Foto: das Netz liest nicht, der Handler prüft
	expect("Terminal multipart mit Foto Presse", send(term, "/terminal/stoerung", ct, big, tu), http.StatusForbidden, msgConstructionLocked)
	if n := count(e.presse) + count(e.linie); n != 0 {
		t.Fatalf("Nicht-Mitglied: %d Störung(en) an der Anlage im Bau angelegt", n)
	}

	// an der Halle (nicht im Bau): angelegt
	expect("X JSON Halle", send(x, "/api/v1/faults", "application/json", faultJSON(e.halle), nil), http.StatusCreated, "")
	expect("Terminal Formular Halle", send(term, "/terminal/stoerung", formCT, terminalForm(e.halle), tu), http.StatusSeeOther, "done=fault")
	small, ct = terminalMultipart(e.halle, 10)
	expect("Terminal multipart Halle", send(term, "/terminal/stoerung", ct, small, tu), http.StatusSeeOther, "")
	if n := count(e.halle); n < 2 {
		t.Errorf("Halle: %d Störung(en) statt mindestens 2", n)
	}

	// Mitglied: angelegt (auch das Terminal, sobald sein Benutzer Mitglied ist)
	expect("M JSON Presse", send(m, "/api/v1/faults", "application/json", faultJSON(e.presse), nil), http.StatusCreated, "")
	e.member(term)
	h.forgetConstruction()
	expect("Terminal (Mitglied) Formular Presse", send(term, "/terminal/stoerung", formCT, terminalForm(e.presse), tu), http.StatusSeeOther, "done=fault")
	if n := count(e.presse); n != 2 {
		t.Errorf("Mitglied: %d Störung(en) an der Presse statt 2", n)
	}

	// IT-Geräte: kein neues Gerät an der Anlage im Bau; Speichern ohne Anlagenwechsel geht
	expect("X IT-Gerät anlegen Presse (Schnittstelle)", send(x, "/api/v1/it", "application/json", []byte(`{"name":"B5W neu","type":"server","infrastructure_id":"`+e.presse+`"}`), nil), http.StatusForbidden, msgConstructionLocked)
	expect("X IT-Gerät anlegen Presse (Formular)", send(x, "/it", formCT, []byte("name=B5W+neu&type=server&infrastructure_id="+e.presse), nil), http.StatusForbidden, msgConstructionLocked)
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM it_assets WHERE infrastructure_id = $1::uuid`, e.presse).Scan(&n))
	if n != 1 {
		t.Errorf("IT-Geräte an der Presse: %d statt 1", n)
	}
	expect("X IT-Gerät anlegen Halle", send(x, "/api/v1/it", "application/json", []byte(`{"name":"B5W neu","type":"server","infrastructure_id":"`+e.halle+`"}`), nil), http.StatusCreated, "")
	expect("X IT-Gerät an der Presse speichern (Anlage gleich)", send(x, "/it/"+gPresse+"/edit-web", formCT, []byte("name=B5W&infrastructure_id="+e.presse), nil), http.StatusOK, b5Through)
	expect("X IT-Gerät von der Halle an die Presse", send(x, "/it/"+gHalle+"/edit-web", formCT, []byte("name=B5W&infrastructure_id="+e.presse), nil), http.StatusForbidden, msgConstructionLocked)
	expect("M IT-Gerät von der Halle an die Presse", send(m, "/it/"+gHalle+"/edit-web", formCT, []byte("name=B5W&infrastructure_id="+e.presse), nil), http.StatusOK, b5Through)

	// Stand nicht ladbar: jede Anlage gilt als gesperrt (verschließend)
	h.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, context.DeadlineExceeded }}
	expect("Stand kaputt: Halle", send(m, "/api/v1/faults", "application/json", faultJSON(e.halle), nil), http.StatusForbidden, msgConstructionLocked)
	expect("Stand kaputt: ohne Anlage", send(m, "/api/v1/faults", "application/json", []byte(`{"title":"B5W ohne","description":"x y z w","severity":"low"}`), nil), http.StatusCreated, "")
	_, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE title = 'B5W ohne' AND created_by = $1::uuid`, m)
}

// Abnahme (b): Beteiligte hängen einen Wartungsauftrag nicht über die Abteilungsregel an eine
// Anlage im Bau.
func TestConstructionMaintTaskInfra(t *testing.T) {
	e := newB5Env(t)
	roleX := "b5t" + e.sfx
	x := e.user("b5tx", roleX, false) // zugewiesen, kein Mitglied, kein Wartungsrecht
	m := e.user("b5tm", roleX, false) // zugewiesen, Mitglied
	halle2 := e.infra("B5 Halle2 ", e.deptA, "")
	task := func(uid string) string {
		id := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, created_by, assigned_to)
			VALUES ($1, $2::uuid, 'low', 'open', now() + interval '1 day', $3::uuid, $4::uuid) RETURNING id::text`, "B5 Wartung "+e.sfx, e.halle, e.creator, uid)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, id)
		})
		return id
	}
	tx, tm := task(x), task(m)
	e.member(m)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	req := func(uid string) *http.Request {
		return withUser(httptest.NewRequest(http.MethodPost, "/", nil), &users.User{ID: uid, Role: users.Role(roleX)})
	}
	if !h.maintTaskInfraAllowed(req(x), tx, e.halle, e.presse) {
		t.Fatal("vorher: Beteiligter darf nicht an die Presse (gleiche Abteilung) – Test greift nicht")
	}
	e.build()
	h.forgetConstruction()
	if h.maintTaskInfraAllowed(req(x), tx, e.halle, e.presse) {
		t.Error("Beteiligter (kein Mitglied) hängt den Auftrag an die Anlage im Bau")
	}
	if !h.maintTaskInfraAllowed(req(x), tx, e.halle, halle2) {
		t.Error("Beteiligter darf nicht mehr an eine andere Anlage derselben Abteilung")
	}
	if !h.maintTaskInfraAllowed(req(m), tm, e.halle, e.presse) {
		t.Error("Mitglied darf den Auftrag nicht an die Anlage im Bau hängen")
	}
}
