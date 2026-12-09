//go:build integration

// Messmittel (0.82.135): Rechte je Abteilung (Liste, Kurzansicht, Detail, Reiter an der Anlage,
// Strg+K, Schreibwege), Nummernvergabe und die Rechte aus der Migration.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/middleware"
)

// gaugeEnv: zwei Abteilungen, eine Rolle ohne eigene Rechte (Rechte je Person) und ein Handler.
type gaugeEnv struct {
	*atEnv
	role   string
	dA, dB string
	h      *Handler
}

func newGaugeEnv(t *testing.T) *gaugeEnv {
	e := &gaugeEnv{atEnv: newATEnv(t)}
	e.role = "gtest" + e.sfx
	e.dA, e.dB = e.dept("GA"), e.dept("GB")
	e.h = &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t),
		storage: storage.NewService(storage.NewRepository(e.pool)),
		inv:     inventory.NewService(inventory.NewRepository(e.pool)),
		infra:   infrastructure.NewService(infrastructure.NewRepository(e.pool))}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM tasks WHERE title LIKE '%' || $1 || '%'`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM gauges WHERE name LIKE '%' || $1`, e.sfx)
	})
	return e
}

// person: Benutzer der Testrolle mit Einzelrechten ("perm@dept", dept leer = überall).
func (e *gaugeEnv) person(name string, grants ...string) string {
	e.t.Helper()
	uid := e.user(name, e.role, false)
	for _, g := range grants {
		perm, dept, _ := strings.Cut(g, "@")
		e.grant(uid, perm, dept, true)
	}
	e.warm()
	return uid
}

// gauge: Messmittel; dept = eigene Abteilung, infra = Einsatzort.
func (e *gaugeEnv) gauge(name, dept, infra string) string {
	e.t.Helper()
	return e.id(`INSERT INTO gauges (name, department_id, infrastructure_id) VALUES ($1 || $2::text, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		name, e.sfx, dept, infra)
}

func (e *gaugeEnv) req(method, path, uid string, form url.Values) *http.Request {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	ctx := context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(e.role)})
	return r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid))
}

func (e *gaugeEnv) serve(pattern string, fn http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	rt := chi.NewRouter()
	rt.Method(r.Method, pattern, fn)
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	return w
}

// inRepoRoot: render liest web/templates relativ zum Arbeitsordner.
func (e *gaugeEnv) inRepoRoot() {
	e.t.Helper()
	wd, err := os.Getwd()
	e.must(err)
	e.must(os.Chdir("../.."))
	e.t.Cleanup(func() { _ = os.Chdir(wd) })
}

func (e *gaugeEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func TestGaugeRightsPerDepartment(t *testing.T) {
	e := newGaugeEnv(t)
	plantA := e.infra("GP-A", e.dA, "")
	gA := e.gauge("Messschieber A ", "", plantA) // Abteilung aus dem Einsatzort
	gB := e.gauge("Messschieber B ", e.dB, "")   // eigene Abteilung B
	gFree := e.gauge("Messschieber frei ", "", "")
	viewer := e.person("gview", "gauges.view@"+e.dA)
	e.inRepoRoot()

	// Liste: A und „ohne Abteilung“, nicht B
	w := e.serve("/gauges", e.h.GaugesPage, e.req("GET", "/gauges?q="+e.sfx, viewer, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "Messschieber A ") || !strings.Contains(body, "Messschieber frei ") || strings.Contains(body, "Messschieber B ") {
		t.Errorf("Liste zeigt falsche Messmittel: A=%v frei=%v B=%v", strings.Contains(body, "Messschieber A "),
			strings.Contains(body, "Messschieber frei "), strings.Contains(body, "Messschieber B "))
	}
	// Kurzansicht und Detail
	for id, want := range map[string]int{gA: 200, gFree: 200, gB: 404} {
		if w := e.serve("/gauges/{id}/brief", e.h.GaugeBrief, e.req("GET", "/gauges/"+id+"/brief", viewer, nil)); w.Code != want {
			t.Errorf("Kurzansicht %s: %d, erwartet %d", id, w.Code, want)
		}
	}
	for id, want := range map[string]int{gA: 200, gB: 403} {
		if w := e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+id, viewer, nil)); w.Code != want {
			t.Errorf("Detail %s: %d, erwartet %d", id, w.Code, want)
		}
	}
	// Strg+K
	items := e.h.paletteGauges(e.req("GET", "/", viewer, nil), "Messschieber", "de")
	var hrefs []string
	for _, it := range items {
		hrefs = append(hrefs, it.Href)
	}
	if got := strings.Join(hrefs, " "); !strings.Contains(got, gA) || strings.Contains(got, gB) {
		t.Errorf("Strg+K: %v", hrefs)
	}
	// Reiter an der Anlage
	if !e.h.infraGaugeTab(e.req("GET", "/", viewer, nil), plantA) {
		t.Error("Reiter Messmittel fehlt mit gauges.view in der Abteilung der Anlage")
	}
	if e.h.infraGaugeTab(e.req("GET", "/", e.person("gnone"), nil), plantA) {
		t.Error("Reiter Messmittel ohne Recht sichtbar")
	}
	// Schreibwege: ohne gauges.edit nichts; mit gauges.edit nur in der eigenen Abteilung
	form := url.Values{"name": {"Neu " + e.sfx}, "infrastructure_id": {plantA}}
	if w := e.serve("/gauges", e.h.GaugeSaveWeb, e.req("POST", "/gauges", viewer, form)); w.Code != http.StatusForbidden {
		t.Errorf("Anlegen ohne Recht: %d", w.Code)
	}
	editor := e.person("gedit", "gauges.view@"+e.dA, "gauges.edit@"+e.dA)
	if w := e.serve("/gauges", e.h.GaugeSaveWeb, e.req("POST", "/gauges", editor, form)); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Errorf("Anlegen in der eigenen Abteilung: %d %s", w.Code, w.Header().Get("Location"))
	}
	formB := url.Values{"name": {"Fremd " + e.sfx}, "department_id": {e.dB}}
	if w := e.serve("/gauges", e.h.GaugeSaveWeb, e.req("POST", "/gauges", editor, formB)); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Errorf("Anlegen in fremder Abteilung nicht abgewiesen: %d %s", w.Code, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM gauges WHERE name = $1`, "Fremd "+e.sfx); n != 0 {
		t.Errorf("Messmittel in fremder Abteilung angelegt: %d", n)
	}
	// Ändern: fremdes Messmittel 403, eigenes darf; Ziel in fremder Abteilung wird abgewiesen
	if w := e.serve("/gauges/{id}/edit", e.h.GaugeSaveWeb, e.req("POST", "/gauges/"+gB+"/edit", editor, url.Values{"name": {"X " + e.sfx}})); w.Code != http.StatusForbidden {
		t.Errorf("Ändern fremd: %d", w.Code)
	}
	move := url.Values{"name": {"Messschieber A " + e.sfx}, "department_id": {e.dB}}
	if w := e.serve("/gauges/{id}/edit", e.h.GaugeSaveWeb, e.req("POST", "/gauges/"+gA+"/edit", editor, move)); !strings.Contains(w.Header().Get("Location"), "fehler=") {
		t.Errorf("Verschieben in fremde Abteilung nicht abgewiesen: %s", w.Header().Get("Location"))
	}
	// Löschen: nur Bereichsadministrator
	if w := e.serve("/gauges/{id}/delete", e.h.GaugeDeleteWeb, e.req("POST", "/gauges/"+gA+"/delete", editor, url.Values{})); w.Code != http.StatusForbidden {
		t.Errorf("Löschen ohne Admin: %d", w.Code)
	}
	admin := e.person("gadmin", "gauges.view@"+e.dA, "gauges.admin@"+e.dA)
	if w := e.serve("/gauges/{id}/delete", e.h.GaugeDeleteWeb, e.req("POST", "/gauges/"+gA+"/delete", admin, url.Values{})); w.Code != http.StatusSeeOther {
		t.Errorf("Löschen als Admin: %d", w.Code)
	}
	if n := e.count(`SELECT COUNT(*) FROM gauges WHERE id = $1::uuid`, gA); n != 0 {
		t.Error("Messmittel nach dem Löschen noch da")
	}
	if w := e.serve("/gauges/{id}/delete", e.h.GaugeDeleteWeb, e.req("POST", "/gauges/"+gB+"/delete", admin, url.Values{})); w.Code != http.StatusForbidden {
		t.Errorf("Löschen fremd: %d", w.Code)
	}
}

func TestGaugeNumbers(t *testing.T) {
	e := newGaugeEnv(t)
	var last int
	for i := 0; i < 3; i++ {
		id := e.gauge("Nr ", "", "")
		var num string
		e.must(e.pool.QueryRow(e.ctx, `SELECT number FROM gauges WHERE id = $1::uuid`, id).Scan(&num))
		if !strings.HasPrefix(num, "MM-") || len(num) < 8 {
			t.Fatalf("Nummer %q", num)
		}
		n := 0
		for _, c := range num[3:] {
			n = n*10 + int(c-'0')
		}
		if n <= last {
			t.Errorf("Nummer %q nicht aufsteigend (vorher %d)", num, last)
		}
		last = n
	}
	if err := func() error {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO gauges (number, name) VALUES ((SELECT number FROM gauges ORDER BY created_at DESC LIMIT 1), 'Doppelt '||$1)`, e.sfx)
		return err
	}(); err == nil {
		t.Error("doppelte Nummer wurde angenommen")
	}
}

// Die Migration gibt die Messmittel-Rechte allen Rollen, die Ersatzteile sehen oder bearbeiten durften –
// mit derselben Abteilungsebene.
func TestGaugeMigrationGrants(t *testing.T) {
	e := newGaugeEnv(t)
	for _, k := range []string{"gauges.view", "gauges.edit", "gauges.issue", "gauges.calibrate", "gauges.admin"} {
		if e.count(`SELECT COUNT(*) FROM permissions WHERE key = $1 AND category = 'Messmittel'`, k) != 1 {
			t.Errorf("Recht %s fehlt", k)
		}
	}
	pairs := map[string]string{"gauges.view": "inventory.view", "gauges.edit": "inventory.edit", "gauges.issue": "inventory.edit",
		"gauges.calibrate": "inventory.edit", "gauges.admin": "inventory.admin"}
	for gp, ip := range pairs {
		n := e.count(`SELECT COUNT(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id AND p.key = $2
			WHERE NOT EXISTS (SELECT 1 FROM role_permissions g JOIN permissions gp ON gp.id = g.permission_id AND gp.key = $1
			                  WHERE g.role_id = rp.role_id AND g.department_id IS NOT DISTINCT FROM rp.department_id)
			  AND NOT EXISTS (SELECT 1 FROM role_permissions g JOIN permissions gp ON gp.id = g.permission_id AND gp.key = $1
			                  WHERE g.role_id = rp.role_id AND g.department_id IS NULL)`, gp, ip)
		if n != 0 {
			t.Errorf("%d Rolle(n) mit %s ohne %s", n, ip, gp)
		}
	}
}
