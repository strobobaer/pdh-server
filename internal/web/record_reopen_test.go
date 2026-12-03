package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

// Zurückholen aus dem Archiv (0.82.102, record_reopen.go): Fenster und Ausführung,
// Recht der Art in der Abteilung des Vorgangs (Bereichsadministrator darf es ohnehin),
// Taste im Menüband nur an archivierten Vorgängen mit Recht.

type reopenOut struct {
	Success bool
	URL     string
	Error   string
}

// reopenCall ruft GET bzw. POST /records/{art}/{id}/reopen als u (JSON-Antwort beim POST).
func reopenCall(t *testing.T, h *Handler, u *users.User, method, kind, id string, form url.Values) (*httptest.ResponseRecorder, reopenOut) {
	t.Helper()
	path := "/records/" + kind + "/" + id + "/reopen"
	var req *http.Request
	if method == http.MethodPost {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
		req.Header.Set("HX-Request", "true")
	}
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", kind)
	rc.URLParams.Add("id", id)
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	ctx = context.WithValue(ctx, "user", u)
	ctx = context.WithValue(ctx, middleware.UserIDKey, u.ID)
	w := httptest.NewRecorder()
	if method == http.MethodPost {
		h.RecordReopenWeb(w, req.WithContext(ctx))
	} else {
		h.RecordReopenFormWeb(w, req.WithContext(ctx))
	}
	var out reopenOut
	if method == http.MethodPost {
		_ = json.Unmarshal(w.Body.Bytes(), &out)
	}
	return w, out
}

func reopenForm(mode, status, reason string) url.Values {
	return url.Values{"mode": {mode}, "status": {status}, "reason": {reason}}
}

func (g *guardFx) archivedNow(kind, id string) bool {
	g.t.Helper()
	var a bool
	g.must(g.pool.QueryRow(g.ctx, `SELECT archived_at IS NOT NULL FROM `+map[string]string{"ticket": "tickets", "fault": "faults", "task": "tasks",
		"maintenance_task": "maintenance_tasks", "setup": "setup_times", "downtime": "downtimes"}[kind]+` WHERE id = $1::uuid`, id).Scan(&a))
	return a
}

func TestReopenWebKeepAndOpen(t *testing.T) {
	g := newGuardFx(t)
	u := g.actor()
	// nur nachbearbeiten: Status bleibt, Schreibschutz weg, Antwort führt zur Detailseite
	w, out := reopenCall(t, g.h, u, http.MethodPost, "ticket", g.arch["ticket"], reopenForm("keep", "", "Messwert nachtragen"))
	if w.Code != http.StatusOK || !out.Success || out.URL != "/tickets/"+g.arch["ticket"] {
		t.Fatalf("keep: %d %+v %s", w.Code, out, w.Body.String())
	}
	var st string
	g.must(g.pool.QueryRow(g.ctx, `SELECT status::text FROM tickets WHERE id = $1::uuid`, g.arch["ticket"]).Scan(&st))
	if g.archivedNow("ticket", g.arch["ticket"]) || st != "resolved" {
		t.Fatalf("keep: archiviert=%v Status %q", g.archivedNow("ticket", g.arch["ticket"]), st)
	}
	// Ziel je Art; Stillstand hat keine Detailseite (Seite neu laden)
	wantURL := map[string]string{"fault": "/faults/", "task": "/tasks/", "maintenance_task": "/maintenance/tasks/", "setup": "/setup/", "downtime": ""}
	for kind, prefix := range wantURL {
		w, out := reopenCall(t, g.h, u, http.MethodPost, kind, g.arch[kind], reopenForm("open", "", "Wieder aufgetreten"))
		want := ""
		if prefix != "" {
			want = prefix + g.arch[kind]
		}
		if w.Code != http.StatusOK || !out.Success || out.URL != want {
			t.Errorf("%s öffnen: %d %+v", kind, w.Code, out)
		}
		if g.archivedNow(kind, g.arch[kind]) {
			t.Errorf("%s: noch archiviert", kind)
		}
	}
	// Formular ohne JavaScript: Weiterleitung zur Detailseite
	g.exec(`UPDATE faults SET archived_at = now() WHERE id = $1::uuid`, g.done["fault"])
	req := httptest.NewRequest(http.MethodPost, "/records/fault/"+g.done["fault"]+"/reopen", strings.NewReader(reopenForm("keep", "", "x").Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rc := chi.NewRouteContext()
	rc.URLParams.Add("refType", "fault")
	rc.URLParams.Add("id", g.done["fault"])
	ctx := context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rc), "user", u)
	w = httptest.NewRecorder()
	g.h.RecordReopenWeb(w, req.WithContext(ctx))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/faults/"+g.done["fault"] {
		t.Errorf("ohne JSON: %d %q", w.Code, w.Header().Get("Location"))
	}
}

func (g *guardFx) exec(q string, args ...any) {
	g.t.Helper()
	_, err := g.pool.Exec(g.ctx, q, args...)
	g.must(err)
}

func TestReopenReasonRequired(t *testing.T) {
	g := newGuardFx(t)
	for _, reason := range []string{"", "  ", strings.Repeat("x", 1001)} {
		w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "fault", g.arch["fault"], reopenForm("keep", "", reason))
		if w.Code != http.StatusBadRequest || out.Success || out.Error == "" {
			t.Errorf("Grund mit %d Zeichen: %d %+v", len(reason), w.Code, out)
		}
	}
	if !g.archivedNow("fault", g.arch["fault"]) {
		t.Fatal("ohne Grund zurückgeholt")
	}
}

func TestReopenOnlyOpenStatuses(t *testing.T) {
	g := newGuardFx(t)
	w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "ticket", g.arch["ticket"], reopenForm("open", "closed", "x"))
	if w.Code != http.StatusBadRequest || out.Success {
		t.Fatalf("Status closed: %d %+v", w.Code, out)
	}
	// Das Fenster bietet nur die offenen Status der Art an
	w, _ = reopenCall(t, g.h, g.actor(), http.MethodGet, "fault", g.arch["fault"], nil)
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("Fenster: %d %s", w.Code, body)
	}
	for _, st := range []string{"detected", "analyzing", "in_progress", "pending"} {
		if !strings.Contains(body, `value="`+st+`"`) {
			t.Errorf("Fenster ohne Status %s", st)
		}
	}
	for _, st := range []string{"resolved", "closed"} {
		if strings.Contains(body, `value="`+st+`"`) {
			t.Errorf("Fenster bietet %s an", st)
		}
	}
	for _, txt := range []string{"Erledigt lassen, nur nachbearbeiten", "Wieder öffnen", `name="reason"`, `maxlength="1000"`, "data-reopen-dlg"} {
		if !strings.Contains(body, txt) {
			t.Errorf("Fenster ohne %q", txt)
		}
	}
	// Rüstzeit: kein Status, „läuft wieder“
	w, _ = reopenCall(t, g.h, g.actor(), http.MethodGet, "setup", g.arch["setup"], nil)
	if strings.Contains(w.Body.String(), `name="status"`) {
		t.Error("Rüstzeit-Fenster mit Statusauswahl")
	}
	// nicht archiviert: kein Fenster
	if w, _ := reopenCall(t, g.h, g.actor(), http.MethodGet, "fault", g.done["fault"], nil); w.Code != http.StatusConflict {
		t.Errorf("Fenster an nicht archiviertem Vorgang: %d", w.Code)
	}
}

func TestReopenWritesHistory(t *testing.T) {
	g := newGuardFx(t)
	if w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "task", g.arch["task"], reopenForm("open", "in_progress", "Nacharbeit nötig")); !out.Success {
		t.Fatalf("%d %+v", w.Code, out)
	}
	var action, field, oldV, newV, msg, by string
	g.must(g.pool.QueryRow(g.ctx, `SELECT action, field_name, old_value, new_value, message, created_by::text FROM record_history
		WHERE ref_type = 'task' AND ref_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, g.arch["task"]).Scan(&action, &field, &oldV, &newV, &msg, &by))
	if action != "unarchive" || field != "status" || oldV != "resolved" || newV != "in_progress" || msg != "Aus dem Archiv zurückgeholt: Nacharbeit nötig" || by != g.uid {
		t.Fatalf("Verlauf %s/%s %q→%q %q von %s", action, field, oldV, newV, msg, by)
	}
	if l := historyLabel(action, field); l != "Aus dem Archiv zurückgeholt" {
		t.Errorf("Beschriftung %q", l)
	}
}

func TestReopenSetupRunningConflict(t *testing.T) {
	g := newGuardFx(t)
	g.exec(`INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, created_by)
		VALUES ($1::uuid, now() - interval '5 minutes', (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'running', 120, 15, $2::uuid)`, g.infra, g.uid)
	w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "setup", g.arch["setup"], reopenForm("open", "", "x"))
	if w.Code != http.StatusConflict || out.Success || !strings.Contains(out.Error, "Rüstzeit") {
		t.Fatalf("Konflikt: %d %+v", w.Code, out)
	}
	if !g.archivedNow("setup", g.arch["setup"]) {
		t.Fatal("trotz Konflikt zurückgeholt")
	}
	// Das Fenster bietet „Wieder öffnen“ dann gar nicht erst an
	w, _ = reopenCall(t, g.h, g.actor(), http.MethodGet, "setup", g.arch["setup"], nil)
	if !strings.Contains(w.Body.String(), `value="open" disabled`) {
		t.Errorf("Fenster lässt Wieder öffnen zu: %s", w.Body.String())
	}
	if w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "setup", g.arch["setup"], reopenForm("keep", "", "x")); !out.Success {
		t.Fatalf("nachbearbeiten: %d %+v", w.Code, out)
	}
}

// Nicht am Spiegel und nicht in der Wartung (die Middlewares sperren ohnehin; der Handler
// prüft selbst, weil Administratoren in der Wartung angemeldet bleiben).
func TestReopenBlockedMirrorAndMaintenance(t *testing.T) {
	g := newGuardFx(t)
	g.h.mirror = MirrorInfo{On: true}
	if w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "ticket", g.arch["ticket"], reopenForm("keep", "", "x")); w.Code != http.StatusConflict || out.Success {
		t.Errorf("Spiegel: %d %+v", w.Code, out)
	}
	g.h.mirror = MirrorInfo{}
	g.h.mlock.locked = true
	if w, out := reopenCall(t, g.h, g.actor(), http.MethodPost, "ticket", g.arch["ticket"], reopenForm("keep", "", "x")); w.Code != http.StatusServiceUnavailable || out.Success {
		t.Errorf("Wartung: %d %+v", w.Code, out)
	}
	g.h.mlock.locked = false
	if !g.archivedNow("ticket", g.arch["ticket"]) {
		t.Fatal("am Spiegel bzw. in der Wartung zurückgeholt")
	}
	if mirrorAllowedWrite("/records/ticket/" + g.arch["ticket"] + "/reopen") {
		t.Error("Spiegel lässt Zurückholen durch")
	}
}

// Recht der Art in der Abteilung des Vorgangs: ohne Recht 403, mit Recht in der Abteilung
// erlaubt, in einer anderen Abteilung 403, als Bereichsadministrator erlaubt.
func TestReopenNeedsRightInDept(t *testing.T) {
	g := newGuardFx(t)
	sfx := g.sfx
	var deptA, deptB, infraB string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "Reopen A "+sfx).Scan(&deptA))
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "Reopen B "+sfx).Scan(&deptB))
	infraB = g.setupFx.infra("RB")
	g.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, g.infra, deptA)
	g.exec(`UPDATE infrastructure SET department_id = $2::uuid WHERE id = $1::uuid`, infraB, deptB)
	var ticketB string
	g.must(g.pool.QueryRow(g.ctx, `INSERT INTO tickets (title, status, infrastructure_id, created_by, resolved_at, archived_at)
		VALUES ('Reopen B', 'resolved', $1::uuid, $2::uuid, now() - interval '20 days', now() - interval '5 days') RETURNING id::text`, infraB, g.uid).Scan(&ticketB))
	newUser := func(name string) *users.User {
		var id string
		g.must(g.pool.QueryRow(g.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@example.invalid', 'x', 'Rea', 'Open', 'viewer', '', '') RETURNING id::text`, "reo"+name+sfx).Scan(&id))
		return &users.User{ID: id, FirstName: "Rea", Role: "viewer", Active: true}
	}
	none, inA, admA := newUser("n"), newUser("a"), newUser("d")
	grant := func(u *users.User, perm, dept string) {
		g.exec(`INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
			SELECT $1::uuid, p.id, true, NULLIF($2, '')::uuid FROM permissions p WHERE p.key = $3`, u.ID, dept, perm)
	}
	grant(inA, "tickets.reopen", deptA)
	grant(admA, "tickets.admin", deptA)
	g.t.Cleanup(func() {
		c := context.Background()
		g.pool.Exec(c, `DELETE FROM record_history WHERE ref_id = $1::uuid`, ticketB)
		g.pool.Exec(c, `DELETE FROM tickets WHERE id = $1::uuid`, ticketB)
		for _, u := range []*users.User{none, inA, admA} {
			g.pool.Exec(c, `DELETE FROM record_history WHERE created_by = $1::uuid`, u.ID)
			g.pool.Exec(c, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, u.ID)
			g.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, u.ID)
		}
		g.pool.Exec(c, `UPDATE infrastructure SET department_id = NULL WHERE id IN ($1::uuid, $2::uuid)`, g.infra, infraB)
		g.pool.Exec(c, `DELETE FROM departments WHERE id IN ($1::uuid, $2::uuid)`, deptA, deptB)
	})
	rb := rbac.NewService(rbac.NewRepository(g.pool))
	g.must(rb.Warm(g.ctx))
	g.h.rbac = rb
	g.h.hasPermHook = nil

	form := reopenForm("keep", "", "Prüfung Rechte")
	if w, out := reopenCall(t, g.h, none, http.MethodPost, "ticket", g.arch["ticket"], form); w.Code != http.StatusForbidden || out.Success {
		t.Errorf("ohne Recht: %d %+v", w.Code, out)
	}
	if w, _ := reopenCall(t, g.h, none, http.MethodGet, "ticket", g.arch["ticket"], nil); w.Code != http.StatusForbidden {
		t.Errorf("Fenster ohne Recht: %d", w.Code)
	}
	if w, out := reopenCall(t, g.h, inA, http.MethodPost, "ticket", ticketB, form); w.Code != http.StatusForbidden || out.Success {
		t.Errorf("Recht nur in Abteilung A, Ticket in B: %d %+v", w.Code, out)
	}
	if w, out := reopenCall(t, g.h, inA, http.MethodPost, "ticket", g.arch["ticket"], form); w.Code != http.StatusOK || !out.Success {
		t.Errorf("Recht in Abteilung A: %d %+v", w.Code, out)
	}
	// Bereichsadministrator in A: an einer Störung in A (eigenes Recht faults.* fehlt, tickets.admin reicht nicht)
	if w, out := reopenCall(t, g.h, admA, http.MethodPost, "fault", g.arch["fault"], form); w.Code != http.StatusForbidden || out.Success {
		t.Errorf("tickets.admin an Störung: %d %+v", w.Code, out)
	}
	g.exec(`UPDATE tickets SET archived_at = now() WHERE id = $1::uuid`, g.arch["ticket"])
	if w, out := reopenCall(t, g.h, admA, http.MethodPost, "ticket", g.arch["ticket"], form); w.Code != http.StatusOK || !out.Success {
		t.Errorf("Bereichsadministrator in A: %d %+v", w.Code, out)
	}
	if w, out := reopenCall(t, g.h, admA, http.MethodPost, "ticket", ticketB, form); w.Code != http.StatusForbidden || out.Success {
		t.Errorf("Bereichsadministrator in A, Ticket in B: %d %+v", w.Code, out)
	}

	// Rechte-Sperre: je Art das eigene Recht am Datensatz
	for kind, perm := range map[string]string{"ticket": "tickets.reopen", "fault": "faults.reopen", "task": "tasks.reopen",
		"maintenance_task": "maintenance.reopen", "setup": "setup.reopen", "downtime": "downtime.reopen"} {
		_, p, rt, id, hit := matchGate(http.MethodPost, "/records/"+kind+"/"+g.arch[kind]+"/reopen")
		if !hit || p != perm || rt != kind || id != g.arch[kind] {
			t.Errorf("Rechte-Sperre %s: hit=%v %q %q %q", kind, hit, p, rt, id)
		}
	}
}

// Taste „Aus dem Archiv zurückholen“ nur an archivierten Vorgängen und nur mit Recht.
func TestReopenButtonOnlyArchivedWithRight(t *testing.T) {
	all := func(string) bool { return true }
	id := "00000000-0000-4000-8000-000000000001"
	url := "/records/ticket/" + id + "/reopen"
	k := workKinds["ticket"]
	b := &BaseData{Lang: "de"}
	keys := func(rec workRecActs) map[string]ribbonItem {
		out := map[string]ribbonItem{}
		for _, it := range workEditItems(b, k, id, &rec, func(it ribbonItem, a workAct) ribbonItem {
			if !a.OK {
				it.Why = a.Why
			}
			return it
		}) {
			out[it.Key] = it
		}
		return out
	}
	for _, c := range []struct {
		archived bool
		url      string
		want     bool
	}{{true, url, true}, {true, "", false}, {false, url, false}} {
		acts := buildWorkRecActs(workRecInput{Kind: k, ID: id, Archived: c.archived, ReopenURL: c.url, Can: all, Anywhere: all})
		if acts.Reopen.OK != c.want {
			t.Errorf("archiviert=%v Recht=%v: Reopen %+v", c.archived, c.url != "", acts.Reopen)
		}
		it, ok := keys(acts)["rec-reopen"]
		if ok != c.want {
			t.Errorf("archiviert=%v Recht=%v: Taste da=%v", c.archived, c.url != "", ok)
		}
		if ok && (it.Action != "rec-reopen" || it.Arg != url || it.Why != "") {
			t.Errorf("Taste %+v", it)
		}
	}
	// klassischer Rahmen: Knopf am Sperrhinweis der Detailseite
	tmpl := loadTestTemplates(t)
	render := func(d BaseData) string {
		var buf bytes.Buffer
		if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "rec-archived", d); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if s := render(BaseData{RecArchived: true, RecReopen: url}); !strings.Contains(s, `data-reopen="`+url+`"`) || !strings.Contains(s, "data-archive-keep") {
		t.Errorf("Hinweis ohne Knopf: %s", s)
	}
	if s := render(BaseData{RecArchived: true}); strings.Contains(s, "data-reopen") {
		t.Errorf("Knopf ohne Recht: %s", s)
	}
}

// Reiter „Vorgänge“ der Anlage: Knopf an archivierten Zeilen mit Recht – der einzige Weg
// für Stillstände (keine Detailseite).
func TestReopenButtonInfraRecords(t *testing.T) {
	g := newGuardFx(t)
	rows := []InfraRecordRow{{Kind: "downtime", ID: g.arch["downtime"], State: "archiviert"}, {Kind: "downtime", ID: g.done["downtime"], State: "erledigt"},
		{Kind: "ticket", ID: g.arch["ticket"], State: "archiviert"}}
	req := httptest.NewRequest(http.MethodGet, "/infrastructure/"+g.infra+"/records", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", g.actor()))
	g.h.hasPermHook = func(_ *http.Request, p string) bool { return p == "downtime.reopen" }
	g.h.fillInfraReopen(req, rows)
	if rows[0].Reopen != "/records/downtime/"+g.arch["downtime"]+"/reopen" || rows[1].Reopen != "" || rows[2].Reopen != "" {
		t.Fatalf("Knöpfe: %q %q %q", rows[0].Reopen, rows[1].Reopen, rows[2].Reopen)
	}
	var buf bytes.Buffer
	if err := bindLang(g.h.tmpl, "de").ExecuteTemplate(&buf, "infra-records-results", &InfraRecordsResult{Lang: "de", Rows: rows}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "data-reopen="); n != 1 {
		t.Fatalf("%d Knöpfe im Reiter, erwartet 1", n)
	}
}

// Reiter „Vorgänge“ am Handy: Zeilen untereinander (Muster .st-tbl/.mb-tbl), jedes Feld mit Namen, nichts
// seitlich abgeschnitten. Die Regel steht in pdh.css, die Klassen und Namen im Fragment.
func TestInfraRecordsNarrow(t *testing.T) {
	var buf bytes.Buffer
	rows := []InfraRecordRow{{Kind: "fault", ID: "f1", Title: "Hydraulik undicht", State: "archiviert", Who: "Anna Muster", URL: "/faults/f1", ClosedLabel: "01.12.2026"},
		{Kind: "ticket", ID: "t1", Title: "Offen", State: "offen"}}
	if err := bindLang(loadTestTemplates(t), "de").ExecuteTemplate(&buf, "infra-records-results", &InfraRecordsResult{Lang: "de", Rows: rows}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`class="ih-parts ir-tbl"`, `<td class="ir-title"><a href="/faults/f1">Hydraulik undicht</a>`,
		`<td><span class="ir-l">Abschluss: </span>01.12.2026</td>`, `<td><span class="ir-l">Zuständig: </span>Anna Muster</td>`} {
		if !strings.Contains(out, want) {
			t.Errorf("Fragment ohne %q", want)
		}
	}
	if n := strings.Count(out, "<td></td>"); n != 2 { // leere Felder fallen am Handy weg (td:empty)
		t.Errorf("%d leere Felder, erwartet 2", n)
	}
	if strings.Contains(out, "overflow-x:auto") {
		t.Error("Tabelle rollt noch seitlich")
	}
	css := uiFile(t, "pdh.css")
	i := strings.Index(css, "@media (max-width:760px){.ir-tbl")
	if i < 0 || !strings.Contains(css[i:], ".ir-tbl td:empty{display:none}") {
		t.Error("pdh.css ohne Regel für schmale Breite")
	}
}
