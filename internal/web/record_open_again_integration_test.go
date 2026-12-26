//go:build integration

// „Wieder öffnen“ an erledigten, nicht archivierten Störungen und Aufgaben (record_open_again.go)
// über die Kette wie im Programm: Rechte-Sperre, Archivsperre, Anmeldung, Abteilung, Handler.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestOpenAgain ./internal/web/
package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/synclink"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
)

type oaEnv struct {
	*matEnv
	web http.Handler
}

func newOAEnv(t *testing.T) *oaEnv {
	e := &oaEnv{matEnv: newMatEnv(t)}
	e.h.projects = projects.NewService(projects.NewRepository(e.pool))
	e.h.time = timetracking.NewService(timetracking.NewRepository(e.pool))
	r := chi.NewRouter()
	r.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	r.With(e.h.authMiddleware, e.h.DepartmentScopeMiddleware).Post("/records/{refType}/{id}/open-again", e.h.RecordOpenAgainWeb)
	e.web = r
	return e
}

// closed: erledigter, nicht archivierter Vorgang.
func (e *oaEnv) closed(k matKind, infra, assignee string) string {
	e.t.Helper()
	id := e.record(k, infra, assignee)
	e.exec(`UPDATE `+k.table+` SET status = 'resolved', resolved_at = now() - interval '1 day', resolution = 'Getauscht' WHERE id = $1::uuid`, id)
	return id
}

// state: Status, „gelöst am“ gesetzt, archiviert.
func (e *oaEnv) state(k matKind, id string) (status string, resolved, archived bool) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT status::text, resolved_at IS NOT NULL, archived_at IS NOT NULL FROM `+k.table+` WHERE id = $1::uuid`, id).Scan(&status, &resolved, &archived))
	return
}

func (e *oaEnv) open(uid string, k matKind, id string) (*httptest.ResponseRecorder, reopenOut) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/records/"+k.typ+"/"+id+"/open-again", nil)
	req.Header.Set("Accept", "application/json")
	if uid != "" {
		req.AddCookie(e.cookie(uid))
	}
	w := httptest.NewRecorder()
	e.web.ServeHTTP(w, req)
	var out reopenOut
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func TestOpenAgain(t *testing.T) {
	e := newOAEnv(t)
	plantA := e.plant("OA-A ", e.dA)
	want := map[string]string{"fault": "detected", "task": "open"}
	for _, k := range []matKind{matKinds[0], matKinds[2]} {
		none := e.person("oan" + k.typ)
		foreign := e.person("oaf"+k.typ, k.typ+"s.edit@"+e.dB)
		archiveOnly := e.person("oar"+k.typ, k.typ+"s.reopen@"+e.dA)
		editor := e.person("oae"+k.typ, k.typ+"s.edit@"+e.dA)
		helper := e.person("oah" + k.typ)
		e.warm()
		id := e.closed(k, plantA, "")
		for name, uid := range map[string]string{"ohne Recht": none, "fremde Abteilung": foreign, "nur Zurückholen": archiveOnly} {
			if w, _ := e.open(uid, k, id); w.Code != http.StatusForbidden {
				t.Errorf("%s/%s: HTTP %d %s", k.typ, name, w.Code, w.Body.String())
			}
		}
		if w, _ := e.open("", k, id); w.Code == http.StatusOK {
			t.Errorf("%s: ohne Anmeldung geöffnet", k.typ)
		}
		if st, res, _ := e.state(k, id); st != "resolved" || !res {
			t.Fatalf("%s: trotz Ablehnung %q gelöst=%v", k.typ, st, res)
		}
		// mit dem Bearbeiten-Recht in der Abteilung
		w, out := e.open(editor, k, id)
		if w.Code != http.StatusOK || !out.Success || out.URL != "/"+k.typ+"s/"+id {
			t.Fatalf("%s: HTTP %d %s", k.typ, w.Code, w.Body.String())
		}
		if st, res, arch := e.state(k, id); st != want[k.typ] || res || arch {
			t.Errorf("%s: Status %q gelöst=%v archiviert=%v", k.typ, st, res, arch)
		}
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND action = 'status'
			AND old_value = 'resolved' AND new_value = $3 AND created_by = $4::uuid`, k.typ, id, want[k.typ], editor).Scan(&n))
		if n != 1 {
			t.Errorf("%s: %d Verlaufseinträge, erwartet 1", k.typ, n)
		}
		// schon offen: nichts zu tun
		if w, out := e.open(editor, k, id); w.Code != http.StatusConflict || out.Error != "Der Vorgang ist nicht erledigt." {
			t.Errorf("%s offen: HTTP %d %s", k.typ, w.Code, w.Body.String())
		}
		// Beteiligte wie beim Bearbeiten
		if w, _ := e.open(helper, k, e.closed(k, plantA, helper)); w.Code != http.StatusOK {
			t.Errorf("%s beteiligt: HTTP %d %s", k.typ, w.Code, w.Body.String())
		}
		// archiviert bleibt zu: an der Sperre, im Handler (erst danach archiviert) und im Statusweg
		arch := e.closed(k, plantA, "")
		e.exec(`UPDATE `+k.table+` SET archived_at = now() WHERE id = $1::uuid`, arch)
		if w, _ := e.open(editor, k, arch); w.Code != http.StatusLocked {
			t.Errorf("%s archiviert: HTTP %d %s", k.typ, w.Code, w.Body.String())
		}
		direct := func(id string) int { // nur der Handler, ohne die Sperren davor
			return e.serve("/records/{refType}/{id}/open-again", e.h.RecordOpenAgainWeb, e.req("POST", "/records/"+k.typ+"/"+id+"/open-again", editor, nil)).Code
		}
		if code := direct(arch); code != http.StatusLocked {
			t.Errorf("%s archiviert am Handler: HTTP %d", k.typ, code)
		}
		if err := e.h.workSetStatusFrom(e.ctx, k.typ, arch, "resolved", want[k.typ], editor, "x"); err == nil {
			t.Errorf("%s: Statusweg öffnet Archiviertes", k.typ)
		}
		if st, _, a := e.state(k, arch); st != "resolved" || !a {
			t.Errorf("%s: archivierter Vorgang ging auf (%q, archiviert=%v)", k.typ, st, a)
		}
		// Spiegel und Wartung: nur lesen
		shut := e.closed(k, plantA, "")
		e.h.mirror = MirrorInfo{On: true}
		if code := direct(shut); code != http.StatusConflict {
			t.Errorf("%s am Spiegel: HTTP %d", k.typ, code)
		}
		e.h.mirror = MirrorInfo{}
		e.h.mlock.locked = true
		if code := direct(shut); code != http.StatusServiceUnavailable {
			t.Errorf("%s in der Wartung: HTTP %d", k.typ, code)
		}
		e.h.mlock.locked = false
		if st, _, _ := e.state(k, shut); st != "resolved" {
			t.Errorf("%s am Spiegel bzw. in der Wartung geöffnet", k.typ)
		}
	}
	// nur Störung und Aufgabe: Tickets haben die Status-Auswahl, die übrigen Arten keinen solchen Weg
	boss := e.person("oaboss", "tickets.edit", "maintenance.edit", "faults.edit")
	e.warm()
	for _, k := range []matKind{matKinds[1], {typ: "maintenance_task"}, {typ: "setup"}} {
		if w, _ := e.open(boss, k, "00000000-0000-4000-8000-000000000001"); w.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d", k.typ, w.Code)
		}
	}
}

// Ein verknüpfter Vorgang geht mit auf – außer er ist archiviert: der bleibt im Archiv.
func TestOpenAgainLinkedArchived(t *testing.T) {
	e := newOAEnv(t)
	l := synclink.New()
	faults.SetLinker(l)
	tickets.SetLinker(l)
	t.Cleanup(func() { faults.SetLinker(synclink.New()); tickets.SetLinker(synclink.New()) })
	editor := e.person("oalink", "faults.edit")
	e.warm()
	fk, tk := matKinds[0], matKinds[1]
	for _, archived := range []bool{false, true} {
		f, tid := e.closed(fk, "", ""), e.closed(tk, "", "")
		e.exec(`UPDATE faults SET linked_ticket_id = $2::uuid WHERE id = $1::uuid`, f, tid)
		if archived {
			e.exec(`UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, tid)
		}
		if w, _ := e.open(editor, fk, f); w.Code != http.StatusOK {
			t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
		}
		st, _, arch := e.state(tk, tid)
		if want := map[bool]string{false: "open", true: "resolved"}[archived]; st != want || arch != archived {
			t.Errorf("verknüpftes Ticket archiviert=%v: Status %q, archiviert=%v", archived, st, arch)
		}
	}
}

// Taste: klassische Detailseite, Menüband und Kurzansicht; ohne Recht im Menüband grau mit Grund.
func TestOpenAgainButton(t *testing.T) {
	e := newOAEnv(t)
	plantA := e.plant("OA-T ", e.dA)
	e.inRepoRoot()
	for _, k := range []matKind{matKinds[0], matKinds[2]} {
		may, not := e.person("oab"+k.typ, k.typ+"s.edit@"+e.dA, k.typ+"s.view"), e.person("oac"+k.typ, k.typ+"s.view")
		e.warm()
		shut, open := e.closed(k, plantA, ""), e.record(k, plantA, "")
		fn := map[string]http.HandlerFunc{"fault": e.h.FaultDetail, "task": e.h.TaskDetail}[k.typ]
		page := func(uid, id string) string {
			t.Helper()
			w := e.serve("/"+k.typ+"s/{id}", fn, e.req("GET", "/"+k.typ+"s/"+id, uid, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("%s: HTTP %d", k.typ, w.Code)
			}
			return html.UnescapeString(w.Body.String())
		}
		addr := "/records/" + k.typ + "/" + shut + "/open-again"
		classic, band := `data-open-again="`+addr+`"`, `data-ribbon-action="rec-open-again" data-ribbon-arg="`+addr+`"`
		for _, frame := range []string{"classic", "new"} {
			e.exec(`UPDATE users SET ui_frame = $2 WHERE id = ANY($1::uuid[])`, []string{may, not}, frame)
			isNew := frame == "new"
			if s := page(may, shut); !strings.Contains(s, classic) || strings.Contains(s, band) != isNew {
				t.Errorf("%s/%s mit Recht: Seite %v, Menüband %v", k.typ, frame, strings.Contains(s, classic), strings.Contains(s, band))
			}
			s := page(not, shut)
			if grey := strings.Contains(s, `aria-label="Wieder öffnen – Dafür fehlt das Recht`); strings.Contains(s, addr) || grey != isNew {
				t.Errorf("%s/%s ohne Recht: Adresse %v, grau mit Grund %v", k.typ, frame, strings.Contains(s, addr), grey)
			}
			if s := page(may, open); strings.Contains(s, `/open-again"`) || strings.Contains(s, `aria-label="Wieder öffnen`) {
				t.Errorf("%s/%s: Taste am offenen Vorgang", k.typ, frame)
			}
		}
		// Kurzansicht unter der Zeile bringt dieselbe Taste
		w := e.serve("/work/{kind}/{id}/brief", e.h.WorkBrief, e.req("GET", "/work/"+k.typ+"/"+shut+"/brief", may, nil))
		if !strings.Contains(html.UnescapeString(w.Body.String()), band) {
			t.Errorf("%s: Kurzansicht ohne Taste (HTTP %d)", k.typ, w.Code)
		}
		// archiviert: nur „Aus dem Archiv zurückholen“
		e.exec(`UPDATE `+k.table+` SET archived_at = now() WHERE id = $1::uuid`, shut)
		if s := page(may, shut); strings.Contains(s, addr) || strings.Contains(s, `aria-label="Wieder öffnen`) {
			t.Errorf("%s: Taste am archivierten Vorgang", k.typ)
		}
	}
}

// „Material buchen“ zu einem erledigten Vorgang sagt, warum der Bezug fehlt – nur, wenn ihn die Person sehen darf.
func TestOpenAgainMaterialHint(t *testing.T) {
	e := newOAEnv(t)
	plantA, plantB := e.plant("OA-MA ", e.dA), e.plant("OA-MB ", e.dB)
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, $1, 10, $2::uuid)`, e.role, e.dA) // sieht nur Abteilung A
	t.Cleanup(func() { e.exec(`DELETE FROM roles WHERE key = $1`, e.role) })
	grantViewsRole(t, e.pool, e.rb, e.role)
	uid := e.person("oamat", "inventory.book")
	e.warm()
	e.inRepoRoot()
	page := func(kind, id, art string) string {
		t.Helper()
		w := e.serve("/inventory/book", e.h.MaterialBookPage, e.req("GET", "/inventory/book?"+url.Values{"ref": {kind + ":" + id}, "art": {art}}.Encode(), uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d", w.Code)
		}
		return html.UnescapeString(w.Body.String())
	}
	const box = `id="mb-refnote"`
	for _, k := range matKinds {
		note, shutSQL := "Der Vorgang ist erledigt – zum Nachtragen erst wieder öffnen.", `SET status = 'resolved', resolved_at = now()`
		if k.typ == "maintenance" { // ein Auftrag geht nur aus dem Archiv wieder auf
			note, shutSQL = "Der Auftrag ist erledigt – dafür lässt sich nur noch Material zurückgeben.", `SET status = 'done', completed_at = now()`
		}
		shut, foreign := e.record(k, plantA, ""), e.record(k, plantB, "")
		e.exec(`UPDATE `+k.table+` `+shutSQL+` WHERE id = ANY($1::uuid[])`, []string{shut, foreign})
		s, back := page(k.inv, shut, "out"), `href="/inventory/book?`+url.Values{"art": {"return"}, "ref": {k.inv + ":" + shut}}.Encode()+`"`
		if !strings.Contains(s, box) || !strings.Contains(s, note) {
			t.Errorf("%s: kein Hinweis", k.typ)
		}
		if got := strings.Contains(s, back); got != (k.typ == "maintenance") { // nur dort ist die Rückgabe der einzige Weg
			t.Errorf("%s: Verweis auf die Rückgabe %v", k.typ, got)
		}
		if s := page(k.inv, shut, "return"); strings.Contains(s, box) || !strings.Contains(s, `value="`+k.inv+":"+shut+`"`) {
			t.Errorf("%s: Rückgabe ohne Bezug oder mit Hinweis", k.typ)
		}
		if s := page(k.inv, foreign, "out"); strings.Contains(s, box) {
			t.Errorf("%s: Hinweis verrät den Stand eines fremden Vorgangs", k.typ)
		}
		if s := page(k.inv, e.record(k, plantA, ""), "out"); strings.Contains(s, box) {
			t.Errorf("%s: Hinweis am offenen Vorgang", k.typ)
		}
		e.exec(`UPDATE `+k.table+` SET archived_at = now() WHERE id = $1::uuid`, shut)
		if s := page(k.inv, shut, "out"); !strings.Contains(s, box) || !strings.Contains(s, "Archiviert – zuerst aus dem Archiv zurückholen.") {
			t.Errorf("%s archiviert: falscher Hinweis", k.typ)
		}
	}
}
