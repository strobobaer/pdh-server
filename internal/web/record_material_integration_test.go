//go:build integration

// Material am Vorgang (0.82.106, record_material.go): Auswahl, Reservieren und Entfernen über die
// Kette der Schnittstelle wie in main.go – Pfadprüfung, Rechte-Sperre, Archivsperre,
// APIDepartmentScope, middleware.Auth, Modul.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestMaterial(Pick|Departments|Actors|System|State|Token|FailClosed|Path|Close|Reserve)|TestPendingPart' ./internal/web/
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"pdh/pkg/testdb"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/pkg/middleware"
)

const matSecret = "test-secret"

// Texte der Vorgaben (wörtlich).
const (
	matTextPlace  = "Aus diesem Lagerort darfst du für diesen Vorgang kein Material nehmen."
	matTextClosed = "Der Vorgang ist schon erledigt. Zum Nachtragen von Material bitte wieder öffnen."
)

// matKind: eine Vorgangsart an Schnittstelle und Datenbank.
type matKind struct{ typ, inv, api, table, pending, ref, closed string }

var matKinds = []matKind{
	{"fault", "fault", "/api/v1/faults/", "faults", "fault_pending_parts", "fault_id", "resolved"},
	{"ticket", "ticket", "/api/v1/tickets/", "tickets", "ticket_pending_parts", "ticket_id", "resolved"},
	{"task", "task", "/api/v1/tasks/", "tasks", "task_pending_parts", "task_id", "resolved"},
	{"maintenance", "maintenance_task", "/api/v1/maintenance/tasks/", "maintenance_tasks", "maintenance_task_pending_parts", "task_id", "done"},
}

// matServer: Schnittstelle in der Reihenfolge von main.go; allowed = Prüffunktion je Art (nil: nicht verdrahtet).
func matServer(t *testing.T, h *Handler, secret string, allowed func(typ string) func(*http.Request, string, string, string) (int, string)) http.Handler {
	fh, th, kh, mh := faults.NewHandler(h.faults), tickets.NewHandler(h.tickets), tasks.NewHandler(h.tasks), maintenance.NewHandler(h.maint)
	if allowed != nil {
		fh.PendingPartAllowed, th.PendingPartAllowed = allowed("fault"), allowed("ticket")
		kh.PendingPartAllowed, mh.PendingPartAllowed = allowed("task"), allowed("maintenance")
	}
	faults.SetInventoryService(h.inv)
	tickets.SetInventoryService(h.inv)
	tasks.SetInventoryService(h.inv)
	maintenance.SetInventoryService(h.inv)
	t.Cleanup(func() {
		faults.SetInventoryService(nil)
		tickets.SetInventoryService(nil)
		tasks.SetInventoryService(nil)
		maintenance.SetInventoryService(nil)
	})
	rt := chi.NewRouter()
	rt.Use(NonCanonicalUUIDPathMiddleware, h.PermissionGateMiddleware, h.ArchivedWriteGuard)
	rt.Route("/api/v1", func(r chi.Router) {
		r.Use(h.APIDepartmentScope)
		r.Mount("/faults", fh.Routes(secret))
		r.Mount("/tickets", th.Routes(secret))
		r.Mount("/tasks", kh.Routes(secret))
		r.Mount("/maintenance", mh.Routes(secret))
		r.With(middleware.Auth(secret)).Get("/material/{type}/{id}", h.MaterialPickAPI)
	})
	rt.With(h.authMiddleware).Post("/reservations/{kind}/{ref}/{id}/return", h.ReservationReturnWeb)
	return rt
}

type matEnv struct {
	*srEnv
	srv   http.Handler
	admin string // legt Vorgänge an (nie die handelnde Person)
	plain string // Anlage ohne Abteilung
}

func newMatEnv(t *testing.T) *matEnv {
	e := &matEnv{srEnv: newSREnv(t)}
	h := e.h
	h.users, h.jwtSecret = users.NewService(users.NewRepository(e.pool), matSecret, 1), matSecret
	h.faults, h.tickets = faults.NewService(faults.NewRepository(e.pool), nil), tickets.NewService(tickets.NewRepository(e.pool))
	h.tasks, h.maint = tasks.NewService(tasks.NewRepository(e.pool)), maintenance.NewService(maintenance.NewRepository(e.pool))
	e.srv = matServer(t, h, matSecret, h.MaterialAllowed)
	e.admin = e.person("matadm")
	e.plain = e.plant("MAT-Anlage ", "")
	return e
}

// record: offener Vorgang an infra ("" = Anlage ohne Abteilung), zugewiesen an assignee ("" = niemand).
// allView: die Testpersonen dürfen alle Vorgänge ansehen (die Testrolle steht sonst nicht in
// roles) – für Prüfungen, die das Recht zu buchen meinen, nicht das Ansehen.
func (e *matEnv) allView() {
	e.t.Helper()
	e.exec(`INSERT INTO roles (key, label) VALUES ($1, 'Material-Test') ON CONFLICT (key) DO NOTHING`, e.role)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, e.role) })
	grantViewsRole(e.t, e.pool, e.rb, e.role)
}

func (e *matEnv) record(k matKind, infra, assignee string) string {
	e.t.Helper()
	return e.recordBy(k, infra, assignee, e.admin)
}

func (e *matEnv) recordBy(k matKind, infra, assignee, by string) string {
	e.t.Helper()
	if infra == "" {
		infra = e.plain
	}
	q := map[string]string{
		"fault":  `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ('MAT', '', 'medium', 'detected', $1::uuid, $2::uuid) RETURNING id::text`,
		"ticket": `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('MAT', '', $1::uuid, $2::uuid) RETURNING id::text`,
		"task":   `INSERT INTO tasks (title, description, priority, status, infrastructure_id, created_by) VALUES ('MAT', 'x', 'medium', 'open', $1::uuid, $2::uuid) RETURNING id::text`,
		"maintenance": `INSERT INTO maintenance_tasks (title, type, priority, status, due_date, infrastructure_id, created_by)
			VALUES ('MAT', 'preventive', 'medium', 'open', NOW(), $1::uuid, $2::uuid) RETURNING id::text`}[k.typ]
	id := e.id(q, infra, by)
	e.t.Cleanup(func() { // vor Teilen, Orten und Personen
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE `+k.pending+` SET reserved = false WHERE `+k.ref+` = $1::uuid`, id)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: e.parts})
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM `+k.table+` WHERE id = $1::uuid`, id)
	})
	if assignee != "" {
		if k.typ == "task" {
			e.exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, id, assignee)
		} else {
			e.exec(`UPDATE `+k.table+` SET assigned_to = $2::uuid WHERE id = $1::uuid`, id, assignee)
		}
	}
	return id
}

func matSign(t *testing.T, secret string, claims jwt.MapClaims) string {
	t.Helper()
	if _, ok := claims["exp"]; !ok {
		claims["exp"] = time.Now().Add(time.Hour).Unix()
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// send: Anfrage mit einem Token im Kopf; cookies z. B. für die Gerätesitzung des Terminals.
func matSend(srv http.Handler, tok, method, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	return w
}

// as: Anfrage mit der Sitzung der Person (Cookie wie im Browser, gilt auch für die Seiten).
func (e *matEnv) as(uid, method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	return matSend(e.srv, "", method, path, body, e.cookie(uid))
}

// cookie: Sitzung der Person wie im Browser.
func (e *matEnv) cookie(uid string) *http.Cookie {
	e.t.Helper()
	return &http.Cookie{Name: "pdh_token", Value: matSign(e.t, matSecret, jwt.MapClaims{"sub": uid})}
}

func (e *matEnv) want(name string, w *httptest.ResponseRecorder, code int, text string) {
	e.t.Helper()
	if w.Code != code || !strings.Contains(w.Body.String(), text) {
		e.t.Errorf("%s: HTTP %d %s, erwartet %d %q", name, w.Code, strings.TrimSpace(w.Body.String()), code, text)
	}
}

type matHit struct {
	ID, Number, Name, Unit, Loc string
	Locs                        []struct {
		ID, Path string
		Qty      float64
	}
}

func matHits(t *testing.T, w *httptest.ResponseRecorder) []matHit {
	t.Helper()
	var res struct {
		Success bool
		Data    []matHit
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.Success || !strings.Contains(w.Body.String(), `"data":[`) {
		t.Fatalf("Auswahl: HTTP %d %s", w.Code, w.Body.String())
	}
	return res.Data
}

func matLocs(hs []matHit) string {
	var out []string
	for _, h := range hs {
		for _, l := range h.Locs {
			out = append(out, l.ID)
		}
	}
	return stockIDSet(out...)
}

func matPick(k matKind, id, query string) string {
	return "/api/v1/material/" + k.typ + "/" + id + "?" + query
}

func matBody(part, node string, qty float64) map[string]any {
	return map[string]any{"part_id": part, "storage_node_id": node, "qty": qty}
}

// pendingID: Kennung aus der Antwort auf das Reservieren.
func pendingID(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var res struct {
		Data struct {
			ID       string `json:"id"`
			Reserved bool   `json:"reserved"`
		} `json:"data"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Data.ID == "" || !res.Data.Reserved {
		t.Fatalf("Reservieren: HTTP %d %s", w.Code, w.Body.String())
	}
	return res.Data.ID
}

func (e *matEnv) pendingCount(k matKind, id string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM `+k.pending+` WHERE `+k.ref+` = $1::uuid`, id).Scan(&n))
	return n
}

// rawReservation: Reservierung an den Rechten vorbei (z. B. an einem erledigten Vorgang).
func (e *matEnv) rawReservation(k matKind, id, part, node string) string {
	e.t.Helper()
	return e.id(`INSERT INTO `+k.pending+` (`+k.ref+`, part_id, storage_node_id, qty, created_by, reserved)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid, true) RETURNING id::text`, id, part, node, e.admin)
}

func TestMaterialPickWithoutStockRight(t *testing.T) {
	e := newMatEnv(t)
	tech := e.person("mptech")
	root := e.node("MP-Lager ", "lagerort", "", "")
	fach := e.node("MP-Fach ", "fach", root, "")
	empty := e.node("MP-Leer ", "fach", root, "")
	p := e.part("MP-Teil ", "")
	e.exec(`UPDATE spare_parts SET price = 77.5, description = 'geheim', min_qty = 3 WHERE id = $1::uuid`, p)
	e.stock(p, fach, 10)
	e.stock(p, empty, 0)
	e.warm()
	number := e.id(`SELECT part_number FROM spare_parts WHERE id = $1::uuid`, p)
	for _, k := range matKinds {
		id := e.record(k, "", tech)
		w := e.as(tech, "GET", matPick(k, id, "part="+p), nil)
		hits := matHits(t, w)
		if len(hits) != 1 || hits[0].ID != p || hits[0].Number != number || hits[0].Unit != "Stk" || len(hits[0].Locs) != 1 ||
			hits[0].Locs[0].ID != fach || hits[0].Locs[0].Qty != 10 || hits[0].Locs[0].Path != "MP-Lager "+e.sfx+" › MP-Fach "+e.sfx {
			t.Fatalf("%s: %s", k.typ, w.Body.String())
		}
		// genau die Felder der Vorgaben – keine Preise, Beschreibung, Mindestbestand
		var raw struct{ Data []map[string]any }
		e.must(json.Unmarshal(w.Body.Bytes(), &raw))
		keys := func(m map[string]any) string {
			var ks []string
			for x := range m {
				ks = append(ks, x)
			}
			sort.Strings(ks)
			return strings.Join(ks, ",")
		}
		if got := keys(raw.Data[0]); got != "id,locs,name,number,unit" {
			t.Errorf("%s: Felder %s", k.typ, got)
		}
		if got := keys(raw.Data[0]["locs"].([]any)[0].(map[string]any)); got != "id,path,qty" {
			t.Errorf("%s: Felder je Ort %s", k.typ, got)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Auswahl darf nicht zwischengespeichert werden", k.typ)
		}
		res := pendingID(t, e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, fach, 2)))
		if q := e.stockAt(p, fach); q != 8 {
			t.Errorf("%s: Bestand nach dem Reservieren %v", k.typ, q)
		}
		e.want(k.typ+" zu viel", e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, fach, 99)), 400, "nicht genug Bestand")
		e.want(k.typ+" ohne Ort", e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, "", 1)), 400, "Pflicht")
		e.want(k.typ+" Liste", e.as(tech, "GET", k.api+id+"/pending-parts", nil), 200, res)
		e.want(k.typ+" entfernen", e.as(tech, "DELETE", k.api+id+"/pending-parts/"+res, nil), 200, "entfernt")
		if q := e.stockAt(p, fach); q != 10 || e.pendingCount(k, id) != 0 {
			t.Errorf("%s: Bestand nach dem Entfernen %v", k.typ, q)
		}
		// Zurückbuchen über die Seite folgt derselben Regel (bis 0.82.103 nur mit Bearbeiten-Recht)
		res = pendingID(t, e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, fach, 2)))
		e.want(k.typ+" zurückbuchen", e.as(tech, "POST", "/reservations/"+k.inv+"/"+id+"/"+res+"/return", map[string]any{"qty": 1}), 200, `"returned":1`)
		e.want(k.typ+" zurückbuchen Rest", e.as(tech, "POST", "/reservations/"+k.typ+"/"+id+"/"+res+"/return", nil), 200, `"returned":1`)
	}
}

func TestMaterialPickSearch(t *testing.T) {
	e := newMatEnv(t)
	tech := e.person("mstech")
	node, other := e.node("MS-Ort ", "lagerort", "", ""), e.node("MS-Ort2 ", "lagerort", "", "")
	off := e.node("MS-Aus ", "lagerort", "", "")
	e.exec(`UPDATE storage_nodes SET active = false WHERE id = $1::uuid`, off)
	p := e.part("MS-Teil ", "")
	ean, man := "40"+e.sfx, "HN%_"+e.sfx
	e.exec(`UPDATE spare_parts SET ean = $2, manufacturer_part = $3 WHERE id = $1::uuid`, p, ean, man)
	e.stock(p, node, 4)
	e.stock(p, other, 9)
	e.stock(p, off, 5)
	gone := e.part("MS-Alt ", "")
	e.stock(gone, node, 4)
	e.exec(`UPDATE spare_parts SET active = false WHERE id = $1::uuid`, gone)
	none := e.part("MS-Ohne ", "") // kein Bestand
	e.stock(none, node, 0)
	for i := 0; i < 22; i++ {
		e.stock(e.part(fmt.Sprintf("MSV%02d ", i), ""), node, 1)
	}
	e.warm()
	k := matKinds[0]
	id := e.record(k, "", tech)
	pick := func(q string) []matHit { t.Helper(); return matHits(t, e.as(tech, "GET", matPick(k, id, q), nil)) }
	for name, q := range map[string]string{"Nummer": "q=ms-teil+" + e.sfx, "EAN": "q=" + ean, "Herstellernummer": "q=HN%25_" + e.sfx,
		"Scan EAN": "code=" + ean, "Teil der EAN": "q=" + ean[1:], "Scan Etikett": "code=/inventory/" + p, "Kennung groß": "part=" + strings.ToUpper(p)} {
		if hs := pick(q); len(hs) != 1 || hs[0].ID != p || matLocs(hs) != stockIDSet(node, other) || hs[0].Loc != "" {
			t.Errorf("%s: %+v", name, hs)
		}
	}
	for name, q := range map[string]string{"ein Zeichen": "q=M", "ohne Angabe": "", "Platzhalter": "q=HN__" + e.sfx, "inaktiv": "q=MS-Alt+" + e.sfx,
		"ohne Bestand": "q=MS-Ohne+" + e.sfx, "inaktiv per Kennung": "part=" + gone, "keine Kennung": "part=xyz", "Nullzeichen": "q=%00%00", "kaputtes UTF-8": "q=%ff%fe"} {
		if hs := pick(q); len(hs) != 0 {
			t.Errorf("%s: %+v", name, hs)
		}
	}
	if hs := pick("q=MSV"); len(hs) != 20 {
		t.Errorf("höchstens 20 Treffer: %d", len(hs))
	}
	// Etikett mit Lagerort: vorgewählt nur, wenn er zur Wahl steht
	if hs := pick("code=https%3A%2F%2Fpdh.test%2Finventory%2F" + p + "%2Fbooking%3Floc%3D" + other); len(hs) != 1 || hs[0].Loc != other {
		t.Errorf("Etikett mit Lagerort: %+v", hs)
	}
	if hs := pick("code=/inventory/" + p + "%3Floc%3D" + off); len(hs) != 1 || hs[0].Loc != "" {
		t.Errorf("Etikett mit Ort, der nicht zur Wahl steht: %+v", hs)
	}
	// Reservieren prüft dasselbe wie die Auswahl
	e.want("inaktiver Ort", e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, off, 1)), 403, matTextPlace)
	e.want("unbekannter Ort", e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, p, 1)), 403, matTextPlace)
	e.want("Unsinn als Ort", e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, "{"+node+"}", 1)), 403, matTextPlace)
}

func TestMaterialDepartments(t *testing.T) {
	e := newMatEnv(t)
	inst, prod := e.dept("MDInst"), e.dept("MDProd")
	elek, schl, mont := e.dept("MDElek"), e.dept("MDSchl"), e.dept("MDMont")
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = ANY($2::uuid[])`, inst, []string{elek, schl})
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = $2::uuid`, prod, mont)
	plantMont, plantSchl := e.plant("MD-Montage ", mont), e.plant("MD-Schlosserei ", schl)
	nFree, nInst := e.node("MD-Frei ", "lagerort", "", ""), e.node("MD-Inst ", "lagerort", "", inst)
	nElek, nSchl := e.node("MD-Elek ", "lagerort", "", elek), e.node("MD-Schl ", "lagerort", "", schl)
	nProd, nMont := e.node("MD-Prod ", "lagerort", "", prod), e.node("MD-Mont ", "lagerort", "", mont)
	nUnder := e.node("MD-Drunter ", "regal", nSchl, elek) // eigener Ort unter einem fremden
	p := e.part("MD-Teil ", "")
	for _, n := range []string{nFree, nInst, nElek, nSchl, nProd, nMont, nUnder} {
		e.stock(p, n, 5)
	}
	pSchl := e.part("MD-SchlTeil ", plantSchl) // gehört zur Anlage der Schlosserei, liegt am Ort ohne Abteilung
	e.stock(pSchl, nFree, 5)
	only := e.part("MD-NurSchl ", "")
	e.stock(only, nSchl, 5)
	person := e.person("mdelek")
	booker := e.person("mdbook", "inventory.book@"+schl)
	loner := e.person("mdlone")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = ANY($1::uuid[])`, []string{person, booker}, elek)
	e.warm()

	for _, k := range matKinds {
		id := e.record(k, plantMont, person)
		w := e.as(person, "GET", matPick(k, id, "part="+p), nil)
		if got, want := matLocs(matHits(t, w)), stockIDSet(nFree, nInst, nElek, nProd, nMont, nUnder); got != want {
			t.Errorf("%s: Orte %s, erwartet %s", k.typ, got, want)
		}
		if strings.Contains(w.Body.String(), "MD-Schl") || strings.Contains(w.Body.String(), nSchl) {
			t.Errorf("%s: fremder Ort in der Antwort: %s", k.typ, w.Body.String())
		}
		if hs := matHits(t, e.as(person, "GET", matPick(k, id, "part="+pSchl), nil)); matLocs(hs) != nFree {
			t.Errorf("%s: Teil der Schlosserei am Ort ohne Abteilung: %+v", k.typ, hs)
		}
		if hs := matHits(t, e.as(person, "GET", matPick(k, id, "q=MD-NurSchl"), nil)); len(hs) != 0 {
			t.Errorf("%s: Teil nur in der Schlosserei: %+v", k.typ, hs)
		}
		for _, n := range []string{nFree, nInst, nElek, nProd, nMont, nUnder} {
			res := pendingID(t, e.as(person, "POST", k.api+id+"/pending-parts", matBody(p, n, 1)))
			e.want(k.typ+" entfernen", e.as(person, "DELETE", k.api+id+"/pending-parts/"+res, nil), 200, "")
		}
		e.want(k.typ+" Schlosserei", e.as(person, "POST", k.api+id+"/pending-parts", matBody(p, nSchl, 1)), 403, matTextPlace)
		e.want(k.typ+" Schlosserei groß", e.as(person, "POST", k.api+id+"/pending-parts", matBody(p, " "+strings.ToUpper(nSchl)+" ", 1)), 403, matTextPlace)
		if n := e.pendingCount(k, id); n != 0 || e.stockAt(p, nSchl) != 5 {
			t.Errorf("%s: trotz Ablehnung reserviert (%d)", k.typ, n)
		}
	}
	k := matKinds[0]
	// inventory.book in der Schlosserei öffnet deren Lager zusätzlich
	id := e.record(k, plantMont, booker)
	if got := matLocs(matHits(t, e.as(booker, "GET", matPick(k, id, "part="+p), nil))); got != stockIDSet(nFree, nInst, nElek, nSchl, nProd, nMont, nUnder) {
		t.Errorf("mit inventory.book in der Schlosserei: %s", got)
	}
	pendingID(t, e.as(booker, "POST", k.api+id+"/pending-parts", matBody(p, nSchl, 1)))
	// weder Person noch Vorgang mit Abteilung: nur Orte ohne Abteilung
	id = e.record(k, "", loner)
	if got := matLocs(matHits(t, e.as(loner, "GET", matPick(k, id, "part="+p), nil))); got != nFree {
		t.Errorf("ohne jede Abteilung: %s", got)
	}
}

func TestMaterialActors(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	plantA, plantB := e.plant("MA-A ", e.dA), e.plant("MA-B ", e.dB)
	node := e.node("MA-Ort ", "lagerort", "", "")
	p := e.part("MA-Teil ", "")
	e.stock(p, node, 100)
	plain := e.person("maplain")
	other := e.person("maother")
	elsewhere := e.person("maelse", "faults.edit@"+e.dB, "tickets.edit@"+e.dB, "tasks.edit@"+e.dB, "maintenance.edit@"+e.dB)
	viewer := e.user("maview", "viewer", false)
	for _, perm := range []string{"faults.edit", "tickets.edit", "tasks.edit", "maintenance.edit"} {
		e.grant(viewer, perm, "", true)
	}
	gone := e.person("magone")
	// Rolle in Abteilung A: sieht Vorgänge in B nicht
	role := "masc" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'MA', $2::uuid)`, role, e.dA)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	blind := e.user("mablind", role, false)
	for _, perm := range []string{"faults.edit", "tickets.edit", "tasks.edit", "maintenance.edit"} {
		e.grant(blind, perm, "", true)
	}
	e.warm()

	for _, k := range matKinds {
		parts := func(id string) string { return k.api + id + "/pending-parts" }
		yes := func(name, uid, id string) {
			t.Helper()
			if hs := matHits(t, e.as(uid, "GET", matPick(k, id, "part="+p), nil)); len(hs) != 1 {
				t.Errorf("%s %s: Auswahl %+v", k.typ, name, hs)
			}
			res := pendingID(t, e.as(uid, "POST", parts(id), matBody(p, node, 1)))
			e.want(k.typ+" "+name+" entfernen", e.as(uid, "DELETE", parts(id)+"/"+res, nil), 200, "entfernt")
		}
		no := func(name, uid, id string, code int) (bodies []string) {
			t.Helper()
			res := ""
			if e.id(`SELECT COUNT(*)::text FROM `+k.table+` WHERE id = $1::uuid`, id) == "1" {
				res = e.rawReservation(k, id, p, node)
			} else {
				res = id
			}
			before, stock := e.pendingCount(k, id), e.stockAt(p, node)
			for _, w := range []*httptest.ResponseRecorder{e.as(uid, "GET", matPick(k, id, "part="+p), nil), e.as(uid, "POST", parts(id), matBody(p, node, 1)),
				e.as(uid, "DELETE", parts(id)+"/"+res, nil), e.as(uid, "POST", "/reservations/"+k.inv+"/"+id+"/"+res+"/return", nil)} {
				if w.Code != code || strings.Contains(w.Body.String(), node) || strings.Contains(w.Body.String(), "MA") {
					t.Errorf("%s %s: HTTP %d %s, erwartet %d", k.typ, name, w.Code, w.Body.String(), code)
				}
				bodies = append(bodies, fmt.Sprint(w.Code, w.Header().Get("Content-Type"), w.Body.String()))
			}
			if e.pendingCount(k, id) != before || e.stockAt(p, node) != stock {
				t.Errorf("%s %s: trotz Ablehnung gebucht", k.typ, name)
			}
			return bodies
		}
		yes("herrenlos ohne Bearbeiten-Recht", plain, e.record(k, plantA, ""))
		yes("zugewiesen, Recht nur in anderer Abteilung", elsewhere, e.record(k, plantA, elsewhere))
		yes("Recht in der Abteilung des Vorgangs", elsewhere, e.record(k, plantB, other))
		yes("Melder", plain, e.recordBy(k, plantA, other, plain))
		no("Recht nur in anderer Abteilung", elsewhere, e.record(k, plantA, other), 403)
		no("Unbeteiligter ohne Recht", plain, e.record(k, plantA, other), 403)
		no("Betrachter als Melder mit Bearbeiten-Recht", viewer, e.recordBy(k, plantA, "", viewer), 403)
		hidden := no("nicht sichtbar", blind, e.record(k, plantB, other), 404)
		unknown := no("unbekannt", blind, newRefUUID(), 404)
		if strings.Join(hidden, "|") != strings.Join(unknown, "|") {
			t.Errorf("%s: nicht sichtbar %v, unbekannt %v", k.typ, hidden, unknown)
		}
		old := e.record(k, plantB, other) // archiviert und nicht sichtbar: auch nicht „archiviert“
		e.exec(`UPDATE `+k.table+` SET status = '`+k.closed+`', archived_at = NOW() WHERE id = $1::uuid`, old)
		if got := no("archiviert, nicht sichtbar", blind, old, 404); strings.Join(got, "|") != strings.Join(unknown, "|") {
			t.Errorf("%s: archiviert und nicht sichtbar %v", k.typ, got)
		}
	}
	// deaktivierte Person mit noch gültiger Anmeldung
	k := matKinds[1]
	id := e.record(k, plantA, gone)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, gone)
	for _, w := range []*httptest.ResponseRecorder{e.as(gone, "GET", matPick(k, id, "part="+p), nil), e.as(gone, "POST", k.api+id+"/pending-parts", matBody(p, node, 1))} {
		e.want("deaktiviert", w, 403, "")
	}
	for _, path := range []string{"/api/v1/material/" + k.typ + "/xyz", "/api/v1/material/project/" + id, "/api/v1/material/maintenance_task/" + id} {
		e.want(path, e.as(plain, "GET", path+"?part="+p, nil), 404, "")
	}
	e.want("ohne Anmeldung", matSend(e.srv, "", "GET", matPick(k, id, "part="+p), nil), 401, "")
}

// Systembenutzer (Anlagenterminal, Anzeigekonto) ohne Token: nur mit Bearbeiten-Recht in der Abteilung
// des Vorgangs oder beteiligt – ein herrenloser Vorgang steht ihnen nicht offen. Kennwort-Sitzung an
// Schnittstelle und Seite, Gerätesitzung an der Seite (die Schnittstelle weist Geräte immer ab).
func TestMaterialSystemUser(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	plantA := e.plant("MY-A ", e.dA)
	node := e.node("MY-Ort ", "lagerort", "", "")
	p := e.part("MY-Teil ", "")
	e.stock(p, node, 100)
	perms := []string{"faults.edit", "tickets.edit", "tasks.edit", "maintenance.edit"}
	system := func(name, dept string) (uid string, device *http.Cookie) {
		t.Helper()
		uid = e.user(name, e.role, true)
		if dept != "" {
			for _, perm := range perms {
				e.grant(uid, perm, dept, true)
			}
		}
		dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'MY', $2) RETURNING id::text`, uid, hashDeviceSecret(name+e.sfx))
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, dev)
		})
		return uid, &http.Cookie{Name: "pdh_token", Value: matSign(t, matSecret, jwt.MapClaims{"sub": uid, "device": dev})}
	}
	bare, bareDev := system("mybare", "")
	elsewhere, elseDev := system("myelse", e.dB)
	editor, editDev := system("myedit", e.dA)
	human := e.person("myhuman")
	e.warm()

	for _, k := range matKinds {
		ret := func(id, res string) string { return "/reservations/" + k.inv + "/" + id + "/" + res + "/return" }
		check := func(name, uid string, dev *http.Cookie, id string, ok bool) {
			t.Helper()
			parts := k.api + id + "/pending-parts"
			code := map[bool]int{true: 200, false: 403}[ok]
			a, b, c := e.rawReservation(k, id, p, node), e.rawReservation(k, id, p, node), e.rawReservation(k, id, p, node)
			before := e.pendingCount(k, id)
			e.want(k.typ+" "+name+" Auswahl", e.as(uid, "GET", matPick(k, id, "part="+p), nil), code, "")
			e.want(k.typ+" "+name+" Entfernen", e.as(uid, "DELETE", parts+"/"+a, nil), code, "")
			e.want(k.typ+" "+name+" Zurückbuchen", e.as(uid, "POST", ret(id, b), nil), code, "")
			e.want(k.typ+" "+name+" Zurückbuchen am Gerät", matSend(e.srv, "", "POST", ret(id, c), nil, dev), code, "")
			e.want(k.typ+" "+name+" Gerät an der Schnittstelle", matSend(e.srv, "", "POST", parts, matBody(p, node, 1), dev), 401, "")
			w := e.as(uid, "POST", parts, matBody(p, node, 1))
			if want := map[bool]int{true: 201, false: 403}[ok]; w.Code != want {
				t.Errorf("%s %s Reservieren: %d %s, erwartet %d", k.typ, name, w.Code, w.Body.String(), want)
			}
			if want := map[bool]int{true: before - 2, false: before}[ok]; e.pendingCount(k, id) != want {
				t.Errorf("%s %s: %d Einträge, erwartet %d", k.typ, name, e.pendingCount(k, id), want)
			}
		}
		check("herrenlos ohne Recht", bare, bareDev, e.record(k, plantA, ""), false)
		check("herrenlos, Recht nur in anderer Abteilung", elsewhere, elseDev, e.record(k, plantA, ""), false)
		check("herrenlos mit Recht", editor, editDev, e.record(k, plantA, ""), true)
		check("selbst gemeldet", bare, bareDev, e.recordBy(k, plantA, "", bare), true)
		// Personen bleiben an herrenlosen Vorgängen berechtigt
		pendingID(t, e.as(human, "POST", k.api+e.record(k, plantA, "")+"/pending-parts", matBody(p, node, 1)))
	}
}

func TestMaterialState(t *testing.T) {
	e := newMatEnv(t)
	tech := e.person("mztech")
	node := e.node("MZ-Ort ", "lagerort", "", "")
	p := e.part("MZ-Teil ", "")
	e.stock(p, node, 10)
	e.warm()
	for _, k := range matKinds {
		id := e.record(k, "", tech)
		parts := k.api + id + "/pending-parts"
		e.exec(`UPDATE `+k.table+` SET status = '`+k.closed+`' WHERE id = $1::uuid`, id)
		e.want(k.typ+" erledigt, Auswahl", e.as(tech, "GET", matPick(k, id, "part="+p), nil), 409, matTextClosed)
		e.want(k.typ+" erledigt, Reservieren", e.as(tech, "POST", parts, matBody(p, node, 1)), 409, matTextClosed)
		if e.pendingCount(k, id) != 0 {
			t.Errorf("%s: an einem erledigten Vorgang reserviert", k.typ)
		}
		a, b := e.rawReservation(k, id, p, node), e.rawReservation(k, id, p, node)
		e.want(k.typ+" erledigt, entfernen", e.as(tech, "DELETE", parts+"/"+a, nil), 200, "entfernt")
		e.want(k.typ+" erledigt, zurückbuchen", e.as(tech, "POST", "/reservations/"+k.inv+"/"+id+"/"+b+"/return", nil), 200, `"success":true`)
		c := e.rawReservation(k, id, p, node)
		e.exec(`UPDATE `+k.table+` SET archived_at = NOW() WHERE id = $1::uuid`, id)
		const block = "Archiviert – zuerst aus dem Archiv zurückholen."
		e.want(k.typ+" archiviert, Auswahl", e.as(tech, "GET", matPick(k, id, "part="+p), nil), 423, block)
		e.want(k.typ+" archiviert, Reservieren", e.as(tech, "POST", parts, matBody(p, node, 1)), 423, block)
		e.want(k.typ+" archiviert, entfernen", e.as(tech, "DELETE", parts+"/"+c, nil), 423, block)
		e.want(k.typ+" archiviert, zurückbuchen", e.as(tech, "POST", "/reservations/"+k.inv+"/"+id+"/"+c+"/return", nil), 423, block)
		if e.pendingCount(k, id) != 1 {
			t.Errorf("%s: an einem archivierten Vorgang geändert", k.typ)
		}
	}
}

// Leitstand: Karte und Namensauswahl. Die Person hat kein Recht, ist nicht beteiligt und sähe den
// Vorgang ohne das Token nicht – im Assistenten kann sie ihn dort trotzdem fertig melden.
func TestMaterialToken(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	plantB := e.plant("MT-B ", e.dB)
	node, foreign := e.node("MT-Ort ", "lagerort", "", ""), e.node("MT-Fremd ", "lagerort", "", e.dA)
	own := e.node("MT-Eigen ", "lagerort", "", e.dB) // Abteilung des Vorgangs
	dC := e.dept("Instandhaltung MTC ")              // die Textspalte users.department folgt department_id
	mine := e.node("MT-Person ", "lagerort", "", dC) // Abteilung der Person
	p := e.part("MT-Teil ", "")
	for _, n := range []string{node, foreign, own, mine} {
		e.stock(p, n, 50)
	}
	role := "mtsc" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'MT', $2::uuid)`, role, e.dB) // Sicht auf den Vorgang: die Fertigmeldung am Leitstand verlangt sie
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	worker, other := e.user("mtwork", role, false), e.person("mtother")
	card := "MT" + e.sfx
	e.exec(`UPDATE users SET department = 'Instandhaltung', department_id = $2::uuid WHERE id = $1::uuid`, worker, dC)
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2))`, worker, card)
	viewer := e.user("mtview", "viewer", false)
	grantViewsRole(t, e.pool, e.rb, role)
	e.warm()
	e.h.boardPickFn = func(context.Context) bool { return true } // privates Netz zählt nur mit dem Rückfall als Kartennetz
	start := func(k matKind, id string, who map[string]string) string {
		t.Helper()
		who["type"], who["id"] = k.typ, id
		b, _ := json.Marshal(who)
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/global/complete-start", strings.NewReader(string(b)))
		req.RemoteAddr = "10.10.20.5:4000" // Leitstand im Firmennetz: Karte und Auswahl gelten nur an erlaubten Orten (0.82.112)
		e.h.GlobalDashboardCompleteStart(w, req)
		var res struct{ Token string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Token == "" {
			t.Fatalf("Token %s: %d %s", k.typ, w.Code, w.Body.String())
		}
		return res.Token
	}
	for _, k := range matKinds {
		id, next := e.record(k, plantB, other), e.record(k, plantB, other)
		parts := k.api + id + "/pending-parts"
		e.want(k.typ+" ohne Token", e.as(worker, "GET", matPick(k, id, "part="+p), nil), 403, "") // Sicht ja, Recht nein (die Fertigmeldung am Leitstand verlangt die Sicht)
		for how, who := range map[string]map[string]string{"Karte": {"rfid_uid": card}, "Auswahl": {"user_id": worker}} {
			tok := start(k, id, who)
			send := func(method, path string, body any) *httptest.ResponseRecorder {
				return matSend(e.srv, tok, method, path, body)
			}
			if got := matLocs(matHits(t, send("GET", matPick(k, id, "part="+p), nil))); got != stockIDSet(node, own, mine) {
				t.Errorf("%s %s: Orte %s", k.typ, how, got)
			}
			res := pendingID(t, send("POST", parts, matBody(p, node, 1)))
			if by := e.id(`SELECT created_by::text FROM `+k.pending+` WHERE id = $1::uuid`, res); by != worker {
				t.Errorf("%s %s: reserviert von %s", k.typ, how, by)
			}
			e.want(k.typ+" "+how+" fremder Ort", send("POST", parts, matBody(p, foreign, 1)), 403, matTextPlace)
			e.want(k.typ+" "+how+" Liste", send("GET", parts, nil), 200, res)
			e.want(k.typ+" "+how+" entfernen", send("DELETE", parts+"/"+res, nil), 200, "entfernt")
			// ein anderer Vorgang, eine andere Art, die Seiten
			nres := e.rawReservation(k, next, p, node)
			e.want(k.typ+" "+how+" andere Auswahl", send("GET", matPick(k, next, "part="+p), nil), 403, "")
			e.want(k.typ+" "+how+" anderer Vorgang", send("POST", k.api+next+"/pending-parts", matBody(p, node, 1)), 403, "")
			e.want(k.typ+" "+how+" andere Reservierung", send("DELETE", k.api+next+"/pending-parts/"+nres, nil), 403, "")
			e.want(k.typ+" "+how+" andere Reservierung über den eigenen Vorgang", send("DELETE", parts+"/"+nres, nil), 404, "nicht gefunden")
			if w := send("POST", "/reservations/"+k.inv+"/"+next+"/"+nres+"/return", nil); w.Code == 200 {
				t.Errorf("%s %s: Zurückbuchen mit dem Token", k.typ, how)
			}
			e.want(k.typ+" "+how+" Vorgang lesen", send("GET", k.api+id, nil), 403, "")
			if n := e.pendingCount(k, next); n == 0 {
				t.Errorf("%s %s: fremde Reservierung entfernt", k.typ, how)
			}
		}
		// nur ein geprüftes Token zählt
		ref := jwt.MapClaims{"sub": worker, "scope": boardCompleteScope, "ref": k.typ + ":" + id}
		e.want(k.typ+" falsche Signatur", matSend(e.srv, matSign(t, "anderes-geheimnis", ref), "POST", parts, matBody(p, node, 1)), 401, "")
		e.want(k.typ+" abgelaufen", matSend(e.srv, matSign(t, matSecret, jwt.MapClaims{"sub": worker, "scope": boardCompleteScope, "ref": k.typ + ":" + id,
			"exp": time.Now().Add(-time.Minute).Unix()}), "POST", parts, matBody(p, node, 1)), 401, "")
		e.want(k.typ+" anderer Zweck", matSend(e.srv, matSign(t, matSecret, jwt.MapClaims{"sub": worker, "scope": "x", "ref": k.typ + ":" + id}), "POST", parts, matBody(p, node, 1)), 403, "")
		e.want(k.typ+" Betrachter", matSend(e.srv, matSign(t, matSecret, jwt.MapClaims{"sub": viewer, "scope": boardCompleteScope, "ref": k.typ + ":" + id}), "POST", parts, matBody(p, node, 1)), 403, "")
		if e.pendingCount(k, id) != 0 {
			t.Errorf("%s: mit ungültigem Token reserviert", k.typ)
		}
		tok := start(k, id, map[string]string{"user_id": worker})
		e.exec(`UPDATE `+k.table+` SET status = '`+k.closed+`' WHERE id = $1::uuid`, id)
		e.want(k.typ+" inzwischen erledigt", matSend(e.srv, tok, "POST", parts, matBody(p, node, 1)), 409, matTextClosed)
		e.exec(`UPDATE `+k.table+` SET archived_at = NOW() WHERE id = $1::uuid`, id)
		e.want(k.typ+" inzwischen archiviert", matSend(e.srv, tok, "POST", parts, matBody(p, node, 1)), 423, "Archiviert")
	}
}

// Anlagenterminal: gewählte Person und Karte, nur mit der Gerätesitzung des Terminals.
func TestMaterialTokenTerminal(t *testing.T) {
	v := newVgEnv(t, true)
	s := &stockEnv{atEnv: v.e, by: v.anna}
	v.h.inv, v.h.maint = inventory.NewService(inventory.NewRepository(v.e.pool)), maintenance.NewService(maintenance.NewRepository(v.e.pool))
	srv := matServer(t, v.h, "test-geheim", v.h.MaterialAllowed)
	node, p := s.node("TT-Ort ", "lagerort", "", ""), s.part("TT-Teil ", "")
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, v.e.pool, testdb.Scope{Parts: []string{p}})
		_, _ = v.e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, p)
		_, _ = v.e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	s.stock(p, node, 9)
	for _, who := range []string{"gewählt", "Karte"} {
		if who == "Karte" {
			v.pdhEnv.card(v.card)
		} else if rec := v.post("/terminal/vorgaenge/start", "ticket", v.ticket, v.anna); rec.Code != http.StatusSeeOther {
			t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
		}
		k := matKinds[1]
		v.e.exec(`UPDATE tickets SET assigned_to = NULL WHERE id = $1::uuid`, v.ticket) // herrenlos
		tok := v.issue(t, "ticket", v.ticket)
		// der Assistent öffnet mit dem Token und nennt den Weg für das Material
		var info struct {
			Data struct {
				PartsURL string `json:"parts_url"`
			} `json:"data"`
		}
		rec := v.req("GET", "/complete/ticket/"+v.ticket, nil, v.devCookie, map[string]string{"Authorization": "Bearer " + tok})
		parts := k.api + v.ticket + "/pending-parts"
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &info) != nil || info.Data.PartsURL != parts {
			t.Fatalf("%s: Assistent %d %s", who, rec.Code, rec.Body.String())
		}
		send := func(method, path string, body any) *httptest.ResponseRecorder {
			return matSend(srv, tok, method, path, body, v.devCookie)
		}
		if hs := matHits(t, send("GET", matPick(k, v.ticket, "part="+p), nil)); matLocs(hs) != node {
			t.Errorf("%s: Auswahl %+v", who, hs)
		}
		res := pendingID(t, send("POST", parts, matBody(p, node, 1)))
		if by, want := v.e.id(`SELECT created_by::text FROM ticket_pending_parts WHERE id = $1::uuid`, res), map[string]string{"gewählt": v.anna, "Karte": v.card}[who]; by != want {
			t.Errorf("%s: reserviert von %s, erwartet die Person %s", who, by, want)
		}
		if w := send("DELETE", parts+"/"+res, nil); w.Code != 200 {
			t.Errorf("%s: entfernen %d %s", who, w.Code, w.Body.String())
		}
		if w := send("GET", matPick(matKinds[0], v.foreignFault, "part="+p), nil); w.Code != 403 {
			t.Errorf("%s: Auswahl eines anderen Vorgangs %d", who, w.Code)
		}
		for name, c := range map[string][]*http.Cookie{"ohne Gerät": nil, "anderes Gerät ohne Sitzung": {v.plainCookie}} {
			if w := matSend(srv, tok, "POST", parts, matBody(p, node, 1), c...); w.Code != 401 {
				t.Errorf("%s, %s: %d %s", who, name, w.Code, w.Body.String())
			}
		}
		// die Gerätesitzung allein gilt an der Schnittstelle nicht
		if w := matSend(srv, "", "POST", parts, matBody(p, node, 1), v.devCookie); w.Code < 400 {
			t.Errorf("%s: Gerät ohne Token %d", who, w.Code)
		}
	}
	if q := v.e.id(`SELECT qty::float8::text FROM spare_part_stock WHERE part_id = $1::uuid`, p); q != "9" {
		t.Errorf("Bestand %s", q)
	}
}

func TestPendingPartForeignRecord(t *testing.T) {
	e := newMatEnv(t)
	tech, other := e.person("pftech"), e.person("pfother")
	node := e.node("PF-Ort ", "lagerort", "", "")
	p := e.part("PF-Teil ", "")
	e.stock(p, node, 10)
	e.warm()
	for _, k := range matKinds {
		mine, foreign := e.record(k, "", tech), e.record(k, "", other)
		item := pendingID(t, e.as(other, "POST", k.api+foreign+"/pending-parts", matBody(p, node, 2)))
		for _, x := range []string{item, newRefUUID(), "xyz", "'"} {
			e.want(k.typ+" "+x, e.as(tech, "DELETE", k.api+mine+"/pending-parts/"+x, nil), 404, "nicht gefunden")
		}
		if w := e.as(tech, "POST", "/reservations/"+k.inv+"/"+mine+"/"+item+"/return", nil); w.Code != 400 && w.Code != 404 {
			t.Errorf("%s: fremde Reservierung zurückgebucht: %d", k.typ, w.Code)
		}
		if e.pendingCount(k, foreign) != 1 || e.stockAt(p, node) != 8 {
			t.Errorf("%s: fremde Reservierung verändert (Bestand %v)", k.typ, e.stockAt(p, node))
		}
		e.want(k.typ+" eigene", e.as(other, "DELETE", k.api+foreign+"/pending-parts/"+item, nil), 200, "entfernt")
	}
}

func TestMaterialFailClosed(t *testing.T) {
	e := newMatEnv(t)
	tech := e.person("mftech")
	plant := e.plant("MF-A ", e.dA)
	node := e.node("MF-Ort ", "lagerort", "", e.dA)
	p := e.part("MF-Teil ", "")
	e.stock(p, node, 10)
	e.warm()
	good := e.srv
	ids := map[string]string{}
	for _, k := range matKinds {
		ids[k.typ] = e.record(k, plant, tech)
	}
	// Prüffunktion nicht verdrahtet
	e.srv = matServer(t, e.h, matSecret, nil)
	for _, k := range matKinds {
		res := e.rawReservation(k, ids[k.typ], p, node)
		parts := k.api + ids[k.typ] + "/pending-parts"
		e.want(k.typ+" nicht verdrahtet", e.as(tech, "POST", parts, matBody(p, node, 1)), 503, "")
		e.want(k.typ+" nicht verdrahtet, entfernen", e.as(tech, "DELETE", parts+"/"+res, nil), 503, "")
		if e.pendingCount(k, ids[k.typ]) != 1 {
			t.Errorf("%s: ohne Prüfung geändert", k.typ)
		}
	}
	e.srv = good
	// Abteilungen nicht ladbar: eine leere Tabelle im vorderen Schema verdeckt die echte
	// user_group_members: Beteiligung nicht lesbar – ohne Bearbeiten-Recht wäre „keine Berechtigung“ falsch
	for _, broken := range []string{"infrastructure_department", "departments", "storage_department", "user_group_members"} {
		schema := "mf" + e.sfx + broken[:3]
		e.exec(`CREATE SCHEMA ` + schema)
		e.exec(`CREATE TABLE ` + schema + `.` + broken + ` (kaputt int)`)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) })
		cfg := e.pool.Config().Copy()
		cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
		pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
		e.must(err)
		t.Cleanup(pool.Close)
		h := &Handler{db: pool, rbac: e.rb, users: e.h.users, jwtSecret: matSecret}
		for _, k := range matKinds {
			id := ids[k.typ]
			r := e.req("POST", k.api+id+"/pending-parts", tech, nil)
			// Anlagenstand nicht ladbar (Projektmodus): alles gesperrt – der Vorgang ist „nicht gefunden“ (404), nie erlaubt
			code, msg := h.MaterialAllowed(k.typ)(r, id, p, node)
			if okCode := code == 500 || (broken == "infrastructure_department" && code == 404); !okCode || msg == "" {
				t.Errorf("%s: %s nicht lesbar, reservieren: %d %q", k.typ, broken, code, msg)
			}
			w := e.serve("/api/v1/material/{type}/{id}", h.MaterialPickAPI, e.req("GET", matPick(k, id, "part="+p), tech, nil))
			if okCode := w.Code == 500 || (broken == "infrastructure_department" && w.Code == 404); !okCode || strings.Contains(w.Body.String(), node) {
				t.Errorf("%s: %s nicht lesbar, Auswahl: %d %s", k.typ, broken, w.Code, w.Body.String())
			}
		}
	}
}

// Seit 0.82.106 prüft pending-parts das Modul statt der Rechte-Sperre: Keine Schreibweise des Pfads
// und keine andere Methode kommt ohne Prüfung durch.
func TestMaterialPathVariants(t *testing.T) {
	e := newMatEnv(t)
	plain, other := e.person("mvplain"), e.person("mvother")
	node := e.node("MV-Ort ", "lagerort", "", "")
	p := e.part("MV-Teil ", "")
	e.stock(p, node, 10)
	e.warm()
	for _, k := range matKinds {
		id := e.record(k, "", other)
		item := e.rawReservation(k, id, p, node)
		parts := k.api + id + "/pending-parts"
		upper := k.api + strings.ToUpper(id) + "/pending-parts"
		enc := fmt.Sprintf("%%%02x", id[0]) + id[1:]
		for _, c := range [][2]string{{"POST", parts}, {"POST", parts + "/"}, {"POST", parts + "//"}, {"POST", upper}, {"POST", k.api + id + "/pending%2Dparts"},
			{"POST", k.api + id + "/%70ending-parts"}, {"POST", k.api + enc + "/pending-parts"}, {"POST", k.api + id + "/Pending-Parts"}, {"POST", k.api + id + "//pending-parts"},
			{"POST", "/" + parts}, {"POST", k.api + "{" + id + "}/pending-parts"}, {"POST", k.api + strings.ReplaceAll(id, "-", "") + "/pending-parts"},
			{"POST", parts + "/" + item}, {"PUT", parts}, {"PATCH", parts}, {"PUT", parts + "/" + item}, {"PATCH", parts + "/" + item}, {"DELETE", parts},
			{"DELETE", parts + "/" + item}, {"DELETE", parts + "/" + item + "/"}, {"DELETE", parts + "/" + strings.ToUpper(item)}, {"DELETE", upper + "/" + item},
			{"DELETE", k.api + enc + "/pending-parts/" + item}, {"DELETE", parts + "/%" + fmt.Sprintf("%02x", item[0]) + item[1:]}, {"DELETE", parts + "/{" + item + "}"}} {
			w := e.as(plain, c[0], c[1], matBody(p, node, 1))
			if w.Code < 300 {
				t.Errorf("%s %s: %d %s", c[0], c[1], w.Code, w.Body.String())
			}
		}
		if e.pendingCount(k, id) != 1 || e.stockAt(p, node) != 10 {
			t.Errorf("%s: ohne Recht geändert", k.typ)
		}
	}
}

// Schließt jemand den Vorgang zwischen Prüfung und Reservierung, wartet die Reservierung auf den
// Abschluss und wird abgelehnt – sonst bliebe sie am erledigten Vorgang liegen.
func TestMaterialCloseRace(t *testing.T) {
	e := newMatEnv(t)
	tech := e.person("mrtech")
	node := e.node("MR-Ort ", "lagerort", "", "")
	p := e.part("MR-Teil ", "")
	e.stock(p, node, 10)
	e.warm()
	for _, k := range matKinds {
		id := e.record(k, "", tech)
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		_, err = tx.Exec(e.ctx, `UPDATE `+k.table+` SET status = '`+k.closed+`' WHERE id = $1::uuid`, id)
		e.must(err)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, node, 1)) }()
		select {
		case w := <-done:
			t.Errorf("%s: nicht auf den Abschluss gewartet: %d %s", k.typ, w.Code, w.Body.String())
			e.must(tx.Commit(e.ctx))
		case <-time.After(300 * time.Millisecond):
			e.must(tx.Commit(e.ctx))
			e.want(k.typ+" während des Abschlusses", <-done, 409, matTextClosed)
		}
		if e.pendingCount(k, id) != 0 || e.stockAt(p, node) != 10 {
			t.Errorf("%s: Reservierung am erledigten Vorgang (Bestand %v)", k.typ, e.stockAt(p, node))
		}
	}
}

// Abschluss mit einer alten, nicht abgebuchten Vormerkung (bucht im Abschluss) und Reservieren
// desselben Teils zur selben Zeit: keine Verklemmung.
func TestMaterialReserveResolveNoDeadlock(t *testing.T) {
	e := newMatEnv(t)
	tech := e.person("mdltech")
	node := e.node("ML-Ort ", "lagerort", "", "")
	p := e.part("ML-Teil ", "")
	e.stock(p, node, 10000)
	e.warm()
	resolve := map[string]func(id string) error{
		"fault":  func(id string) error { return e.h.faults.Resolve(e.ctx, id, "fertig", "x", tech, false) },
		"ticket": func(id string) error { return e.h.tickets.Resolve(e.ctx, id, "fertig", "x", tech, false) },
		"task":   func(id string) error { return e.h.tasks.Resolve(e.ctx, id, "fertig", "x", tech, false) },
	}
	for _, k := range matKinds[:3] {
		for round := 0; round < 8; round++ {
			id := e.record(k, "", tech)
			ck := completionKinds[k.typ]
			e.must(e.h.completionAddAction(e.ctx, ck, id, "gemacht", tech))
			e.exec(`INSERT INTO `+k.pending+` (`+k.ref+`, part_id, storage_node_id, qty, created_by, reserved) VALUES ($1::uuid, $2::uuid, $3::uuid, 1, $4::uuid, false)`, id, p, node, tech)
			var wg sync.WaitGroup
			errs := make(chan string, 8)
			for i := 0; i < 6; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if w := e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, node, 1)); w.Code != 201 && w.Code != 409 {
						errs <- fmt.Sprintf("reservieren: %d %s", w.Code, w.Body.String())
					}
				}()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := resolve[k.typ](id); err != nil {
					errs <- "abschließen: " + err.Error()
				}
			}()
			wg.Wait()
			close(errs)
			for msg := range errs {
				t.Errorf("%s Runde %d: %s", k.typ, round, msg)
			}
			if n := e.pendingCount(k, id); n != 0 {
				t.Errorf("%s Runde %d: %d Einträge am erledigten Vorgang", k.typ, round, n)
			}
			e.exec(`DELETE FROM `+k.typ+`_actions WHERE `+k.ref+` = $1::uuid`, id)
		}
	}
}

// Was die Oberfläche zeigt, folgt derselben Regel: Detailseite, Assistent (auch mit dem Token des
// Leitstands) und Teileseite.
func TestMaterialView(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	h := e.h
	tech, viewer, other := e.person("mvtech"), e.person("mvview"), e.person("mvother")
	e.exec(`UPDATE users SET role = 'viewer' WHERE id = $1::uuid`, viewer)
	for _, p := range testViewPerms {
		e.grant(viewer, p, "", true)
	}
	node := e.node("MV-Ort ", "lagerort", "", "")
	p := e.part("MV-Teil ", "")
	e.stock(p, node, 10)
	e.warm()
	info := func(k matKind, id, uid string, token bool) completionInfo {
		t.Helper()
		r := httptest.NewRequest("GET", "/complete/"+k.typ+"/"+id, nil)
		claims := jwt.MapClaims{"sub": uid}
		if token {
			claims["scope"], claims["ref"] = boardCompleteScope, k.typ+":"+id
			r.Header.Set("Authorization", "Bearer "+matSign(t, matSecret, claims))
		} else {
			r.AddCookie(&http.Cookie{Name: "pdh_token", Value: matSign(t, matSecret, claims)})
		}
		rt := chi.NewRouter()
		rt.With(h.authMiddleware).Get("/complete/{type}/{id}", h.CompletionInfoWeb)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		var res struct{ Data completionInfo }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%s Assistent: HTTP %d %s", k.typ, w.Code, w.Body.String())
		}
		return res.Data
	}
	view := func(k matKind, id, uid string) materialView {
		u, err := h.users.GetByID(e.ctx, uid)
		e.must(err)
		r := httptest.NewRequest("GET", "/", nil)
		return h.materialView(r.WithContext(context.WithValue(r.Context(), "user", u)), k.typ, id)
	}
	check := func(name string, reserve, remove, wantRes, wantRem bool, note, wantNote string) {
		t.Helper()
		if reserve != wantRes || remove != wantRem || note != wantNote {
			t.Errorf("%s: reservieren %v, entfernen %v, %q – erwartet %v, %v, %q", name, reserve, remove, note, wantRes, wantRem, wantNote)
		}
	}
	for _, k := range matKinds {
		id := e.record(k, "", tech)
		res := e.rawReservation(k, id, p, node)
		v := view(k, id, tech)
		check(k.typ+" offen", v.Reserve, v.Remove, true, true, v.Note, "")
		v = view(k, id, other)
		check(k.typ+" offen, unbeteiligt", v.Reserve, v.Remove, false, false, v.Note, materialNoPerm)
		v = view(k, id, viewer)
		check(k.typ+" Betrachter", v.Reserve, v.Remove, false, false, v.Note, materialNoPerm)
		i := info(k, id, tech, false)
		check(k.typ+" Assistent", i.CanReserve, i.CanRemove, true, true, i.MaterialNote, "")
		i = info(k, id, other, true) // Leitstand: die Person im Token, auch unbeteiligt
		check(k.typ+" Assistent mit Token", i.CanReserve, i.CanRemove, true, true, i.MaterialNote, "")
		part := func(uid string) PartReservationRow {
			t.Helper()
			u, err := h.users.GetByID(e.ctx, uid)
			e.must(err)
			r := httptest.NewRequest("GET", "/inventory/"+p, nil)
			rows := h.partReservations(r.WithContext(context.WithValue(r.Context(), "user", u)), movesRefSight{}, p, map[string]string{})
			for _, row := range rows {
				if row.ID == res {
					return row
				}
			}
			t.Fatalf("%s: Reservierung fehlt auf der Teileseite", k.typ)
			return PartReservationRow{}
		}
		if r := part(tech); !r.CanReturn || r.Archived {
			t.Errorf("%s Teileseite offen: %+v", k.typ, r)
		}
		if r := part(other); r.CanReturn || r.Archived {
			t.Errorf("%s Teileseite, unbeteiligt: %+v", k.typ, r)
		}
		e.exec(`UPDATE `+k.table+` SET status = $2 WHERE id = $1::uuid`, id, k.closed)
		if e.pendingCount(k, id) == 0 { // der Wechsel bucht zurück: Altbestand, am erledigten Vorgang liegen geblieben
			res = e.rawReservation(k, id, p, node)
		}
		v = view(k, id, tech)
		check(k.typ+" erledigt", v.Reserve, v.Remove, false, true, v.Note, matTextClosed)
		if r := part(tech); !r.CanReturn {
			t.Errorf("%s Teileseite erledigt: %+v", k.typ, r)
		}
		e.exec(`UPDATE `+k.table+` SET archived_at = NOW() WHERE id = $1::uuid`, id)
		v = view(k, id, tech)
		check(k.typ+" archiviert", v.Reserve, v.Remove, false, false, v.Note, "Archiviert – zuerst aus dem Archiv zurückholen.")
		if r := part(tech); r.CanReturn || !r.Archived {
			t.Errorf("%s Teileseite archiviert: %+v", k.typ, r)
		}
	}
}

// Ein Teil, das es nicht (mehr) gibt, klingt nicht nach dem Lagerort – und ein fremdes Teil nicht
// anders als ein unbekanntes.
func TestMaterialPartGone(t *testing.T) {
	e := newMatEnv(t)
	e.allView()
	tech := e.person("mgtech")
	mine, theirs := e.node("MG-Ort ", "lagerort", "", ""), e.node("MG-Fremd ", "lagerort", "", e.dB)
	p, gone, foreign := e.part("MG-Teil ", ""), e.part("MG-Alt ", ""), e.part("MG-Fremdteil ", "")
	e.stock(p, mine, 1)
	e.stock(gone, mine, 4)
	e.stock(foreign, theirs, 4)
	e.exec(`UPDATE spare_parts SET active = false WHERE id = $1::uuid`, gone)
	e.warm()
	const text = "Dieses Ersatzteil gibt es nicht mehr. Bitte neu suchen."
	// Ablehnungen stehen mit Person, Art und Vorgang im Protokoll, das Anzeigen der Knöpfe nicht
	certQuietLog(t)
	var buf bytes.Buffer
	log.Logger = zerolog.New(&buf).Level(zerolog.InfoLevel)
	stranger := e.person("mgfremd")
	for _, k := range matKinds {
		id := e.record(k, "", tech)
		e.h.materialView(e.req("GET", "/", stranger, nil), k.typ, id)
		if buf.Len() != 0 {
			t.Errorf("%s: Anzeigen protokolliert: %s", k.typ, buf.String())
		}
		e.as(stranger, "GET", matPick(k, id, "q=MG"), nil)
		e.as(stranger, "POST", k.api+id+"/pending-parts", matBody(p, mine, 1))
		e.as(tech, "POST", k.api+id+"/pending-parts", matBody(p, theirs, 1))
		for uid, n := range map[string]int{stranger: 2, tech: 1} {
			if got := strings.Count(buf.String(), `"level":"info","bereich":"rechte","user":"`+uid+`","art":"`+k.typ+`","vorgang":"`+id+`"`); got != n {
				t.Errorf("%s: %d Zeilen für %s, erwartet %d: %s", k.typ, got, uid, n, buf.String())
			}
		}
		buf.Reset()
	}
	for _, k := range matKinds {
		id := e.record(k, "", tech)
		post := func(part, node string) *httptest.ResponseRecorder {
			return e.as(tech, "POST", k.api+id+"/pending-parts", matBody(part, node, 2))
		}
		want := post("aaaaaaaa-0000-7000-8000-00000000dead", mine)
		e.want(k.typ+" unbekannt", want, 404, text)
		for name, w := range map[string]*httptest.ResponseRecorder{"inaktiv": post(gone, mine), "fremd": post(foreign, mine)} {
			if w.Code != want.Code || w.Body.String() != want.Body.String() {
				t.Errorf("%s %s: HTTP %d %s, erwartet %s", k.typ, name, w.Code, w.Body.String(), want.Body.String())
			}
		}
		e.want(k.typ+" fremder Ort", post(foreign, theirs), 403, matTextPlace)
		e.want(k.typ+" zu wenig", post(p, mine), 400, "nicht genug Bestand")
	}
}
