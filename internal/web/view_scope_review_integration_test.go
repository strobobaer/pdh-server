//go:build integration

// Nachprüfung zur Ansichtsrecht-Regel (view_scope.go): Ladefehler, Beteiligte, Alarmseite, Broker,
// ähnliche Störungen, Administrator mit Stammabteilung, Tafeln und Terminal.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ViewScope ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
)

// Lässt sich die Abteilung der Rolle nicht lesen, ist die Sicht gesperrt – nie „alles“.
func TestViewScopeRoleLoadErrorBlocks(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	uid := e.user("ladefehler", e.role("lf", ""))
	broken := "x\x00y" // PostgreSQL lehnt das Zeichen ab: die Abfrage der Abteilungen schlägt fehl
	s, err := e.h.roleScopeForErr(e.ctx, uid, broken)
	if err == nil {
		t.Fatal("kein Fehler")
	}
	if s == nil || e.h.recordInScope(e.ctx, s, "fault", f["B"]) || e.h.recordInScope(e.ctx, s, "fault", f["A"]) {
		t.Error("roleScopeForErr: fremde Störung nach Ladefehler sichtbar")
	}
	for name, sc := range map[string]*deptScope{
		"deptScopeFor":     e.h.deptScopeFor(e.ctx, uid, broken),
		"requestRoleScope": e.h.requestRoleScope(e.request(uid, broken, http.MethodGet, "/x")),
	} {
		if sc == nil || e.h.allowedIDsFor(e.ctx, sc, "fault").OK(f["B"]) {
			t.Errorf("%s: Liste zeigt die fremde Störung", name)
		}
	}
}

// Beteiligte ohne Ansichtsrecht sehen ihren Vorgang auch an der Anlage (Reiter, Historie).
func TestViewScopeInfraParticipant(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	tk := e.records("ticket")
	role := e.role("anl", "")
	uid := e.user("anlbet", role)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = $2::uuid`, uid, f["B"])
	req := e.request(uid, role, http.MethodGet, "/infrastructure/"+e.infraB+"/records")
	vis := e.h.infraRecordKindsVisible(req, e.infraB)
	if !vis["fault"] || vis["ticket"] || vis["task"] {
		t.Errorf("Arten: %v", vis)
	}
	recs, err := e.h.loadInfraRecords(e.ctx, req, e.infraB)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(recs)
	if !strings.Contains(string(b), f["B"]) || strings.Contains(string(b), tk["B"]) {
		t.Errorf("Reiter Vorgänge: %s", b)
	}
	hreq := e.request(uid, role, http.MethodGet, "/infrastructure/"+e.infraB+"/history")
	hist, err := e.h.loadInfraHistory(e.ctx, hreq, e.infraB, parseInfraHistoryFilter(hreq), 50)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(hist); !strings.Contains(string(b), f["B"]) || strings.Contains(string(b), tk["B"]) {
		t.Errorf("Historie: eigene Störung fehlt oder fremdes Ticket da")
	}
}

// Alarm-Empfänger sehen den Alarm und nehmen ihn an – auch ohne Ansichtsrecht; der Vorgang selbst
// bleibt an seiner Sicht. Wer nicht Empfänger ist und keine Sicht hat: nichts.
func TestViewScopePushRecipient(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	role := e.role("push", "", "faults.view@"+e.depA)
	uid := e.user("push", role)
	aB := e.one(`INSERT INTO push_alerts (ref_type, ref_id, title, body, urgent, recipients)
		VALUES ('fault', $1::uuid, 'Alarm '||$1::text, 'Band steht', true, ARRAY[$2::uuid]) RETURNING id::text`, f["B"], uid)
	as := func(u, r, method, path string) *http.Request {
		req := e.request(u, r, method, path)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", aB)
		return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	}
	call := func(h http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h(rec, req)
		return rec
	}
	fremd := e.user("pushfremd", e.role("pushf", ""))
	other := "pushf" + e.sfx
	if rec := call(e.h.PushAlertStateWeb, as(fremd, other, http.MethodGet, "/x")); rec.Code != http.StatusNotFound {
		t.Errorf("Nichtempfänger Stand: %d", rec.Code)
	}
	if rec := call(e.h.PushAlertAcceptWeb, as(fremd, other, http.MethodPost, "/x")); rec.Code != http.StatusForbidden {
		t.Errorf("Nichtempfänger Annehmen: %d", rec.Code)
	}
	if rec := call(e.h.PushAlertsOpenWeb, as(fremd, other, http.MethodGet, "/x")); strings.Contains(rec.Body.String(), aB) {
		t.Errorf("Nichtempfänger sieht den Alarm in der Liste")
	}

	req := as(uid, role, http.MethodGet, "/push/alerts/open")
	v, err := e.h.loadPushAlert(e.ctx, aB, uid)
	if err != nil || !e.h.pushMayView(req, v) {
		t.Errorf("Empfänger ausgesperrt (%v)", err)
	}
	if e.h.pushLink(req, v) != "" {
		t.Error("Verweis auf den fremden Vorgang")
	}
	if e.h.canViewRec(req, "fault", f["B"]) || e.h.apiAttachmentView(req, "fault", f["B"]) {
		t.Error("Empfänger sieht den Vorgang oder seine Anhänge")
	}
	if rec := call(e.h.PushAlertsOpenWeb, req); !strings.Contains(rec.Body.String(), aB) || !strings.Contains(rec.Body.String(), "Band steht") {
		t.Errorf("offene Alarme: %s", rec.Body)
	}
	if rec := call(e.h.PushAlertStateWeb, as(uid, role, http.MethodGet, "/x")); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), f["B"]) {
		t.Errorf("Stand: %d %s", rec.Code, rec.Body)
	}
	leer := e.request(fremd, other, http.MethodGet, "/x")
	gone := pushAlertView{RefType: "fault", RefID: "01a2b000-0000-7000-8000-000000000001"}
	if e.h.pushMayView(leer, gone) {
		t.Error("Alarm eines gelöschten Vorgangs für Nichtempfänger sichtbar")
	}
	rec := call(e.h.PushAlertAcceptWeb, as(uid, role, http.MethodPost, "/x"))
	if rec.Code != http.StatusOK {
		t.Fatalf("Annehmen: %d %s", rec.Code, rec.Body)
	}
	if got := e.one(`SELECT COALESCE(assigned_to::text,'') FROM faults WHERE id = $1::uuid`, f["B"]); got != uid {
		t.Error("nicht zugewiesen")
	}
	// ein zweiter ohne Sicht erfährt nichts davon
	if rec := call(e.h.PushAlertAcceptWeb, as(fremd, other, http.MethodPost, "/x")); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), f["B"]) {
		t.Errorf("Nichtempfänger nach Annahme: %d %s", rec.Code, rec.Body)
	}
}

// Broker sehen die nicht zugewiesenen Vorgänge ihrer Arten; Abteilung der Rolle gilt weiter.
func TestViewScopeBroker(t *testing.T) {
	e := newViewScopeEnv(t)
	other := e.user("belegt", e.role("belegtr", ""))
	broker := func(name, col, roleDept string) (string, string) {
		role := e.role(name, roleDept)
		uid := e.user(name+"u", role)
		e.exec(`UPDATE users SET `+col+` = true WHERE id = $1::uuid`, uid)
		return uid, role
	}
	f := e.records("fault")
	tk := e.records("ticket")
	uid, role := broker("brf", "broker_faults", "")
	if got := e.seen(uid, role, "fault", f); got != "A,B,frei,ohne" {
		t.Errorf("Broker: %q", got)
	}
	if got := e.seen(uid, role, "ticket", tk); got != "" {
		t.Errorf("Broker sieht andere Art: %q", got)
	}
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = $2::uuid`, other, f["B"])
	e.exec(`UPDATE faults SET status = 'closed' WHERE id = $1::uuid`, f["ohne"])
	if got := e.seen(uid, role, "fault", f); got != "A,frei" {
		t.Errorf("Broker nach Zuweisen und Abschluss: %q", got)
	}
	req := e.request(uid, role, http.MethodGet, "/x")
	if !e.h.pushMayView(req, pushAlertView{RefType: "fault", RefID: f["A"]}) {
		t.Error("Broker: Alarmseite gesperrt")
	}
	if !e.h.apiAttachmentView(req, "fault", f["A"]) {
		t.Error("Broker: Anhänge gesperrt")
	}
	if p, err := e.h.workCan(req, "fault", f["A"]); err != nil || p.Access != appWorkOK {
		t.Errorf("Broker: App %v %v", p.Access, err)
	}
	if e.h.apiAttachmentView(req, "fault", f["B"]) {
		t.Error("Broker: Anhänge einer zugewiesenen fremden Störung")
	}
	// Abteilung der Rolle begrenzt auch den Broker
	ua, ra := broker("bra", "broker_faults", e.depA)
	g := e.records("fault")
	if got := e.seen(ua, ra, "fault", g); got != "A,frei,ohne" {
		t.Errorf("Broker mit Rollen-Abteilung: %q", got)
	}
	// Aufgaben: ohne Gruppe und ohne Zugewiesene; Wartung: Checkliste
	ta := e.records("task")
	ut, rt := broker("brt", "broker_tasks", "")
	e.exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, ta["B"], other)
	if got := e.seen(ut, rt, "task", ta); got != "A,frei,ohne" {
		t.Errorf("Aufgaben-Broker: %q", got)
	}
	m := e.records("maintenance_task")
	um, rm := broker("brm", "broker_maintenance", "")
	if got := e.seen(um, rm, "maintenance_task", m); got != "A,B,ohne" {
		t.Errorf("Wartungs-Broker: %q", got)
	}
	if why := e.h.checklistReadDenied(e.request(um, rm, http.MethodGet, "/x"), "/checklists/task/"+m["A"]); why != "" {
		t.Errorf("Wartungs-Broker: Checkliste %q", why)
	}
}

// Ähnliche Störungen: nur sichtbare, auch in der gespeicherten Analyse der Schnittstelle.
func TestViewScopeSimilarFaultsAPI(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	role := e.role("aehn", "", "faults.view@"+e.depA)
	uid := e.user("aehn", role)
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	api := e.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"summary": "s",
			"similar_faults": []map[string]any{{"id": f["B"], "title": "fremd"}, {"id": f["ohne"], "title": "eigen"}}}})
	}))
	for _, c := range [][2]string{{http.MethodGet, "/api/v1/faults/" + f["A"] + "/analysis"}, {http.MethodPost, "/api/v1/faults/" + f["A"] + "/analyze"}} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(c[0], c[1], nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		api.ServeHTTP(rec, r)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, f["B"]) || !strings.Contains(body, f["ohne"]) || !strings.Contains(body, `"summary"`) {
			t.Errorf("%s %s: %d %s", c[0], c[1], rec.Code, body)
		}
	}
}

// Administrator mit Stammabteilung: Liste und Einzelprüfung antworten gleich (strengere Fassung).
func TestViewScopeAdminHome(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	admin := e.user("heim", "admin")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, admin, e.depA)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = ANY($2::uuid[])`, admin, []string{f["B"], f["grpB"]})
	clear := func() {
		adminHomeCacheClear()
		adminHomeModeCache.Lock()
		adminHomeModeCache.val = ""
		adminHomeModeCache.Unlock()
	}
	e.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('rights.admin_home', 'on', NOW()) ON CONFLICT (key) DO UPDATE SET value = 'on'`)
	clear()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = 'rights.admin_home'`)
		clear()
	})
	req := e.request(admin, "admin", http.MethodGet, "/x")
	req = req.WithContext(adminActorCtx(req, getUser(req)))
	list := e.h.scopeAllowedIDs(req, "fault")
	for name, want := range map[string]bool{"A": true, "ohne": true, "frei": true, "B": false, "grpB": false} {
		if got := list.OK(f[name]); got != want {
			t.Errorf("Liste %s: %v", name, got)
		}
		if got := e.h.canViewRec(req, "fault", f[name]); got != want {
			t.Errorf("canViewRec %s: %v", name, got)
		}
	}
	rreq := req.Clone(req.Context())
	recs, err := e.h.loadInfraRecords(rreq.Context(), rreq, e.infraB)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(recs); strings.Contains(string(b), f["B"]) {
		t.Error("Reiter Vorgänge zeigt die fremde Störung trotz Stammabteilung")
	}
}

// Tafel ohne Anmeldung und Terminal mit Bildschirmschoner: wie bisher, ohne Ansichtsregel.
func TestViewScopeBoardsUnchanged(t *testing.T) {
	g := newGTEnv(t)
	cN := g.cookie(g.termNormal, g.devN)
	g.e.must(g.h.saveTerminalSaverSlides(g.e.ctx, g.termNormal, true))
	g.slide(terminalSlide{Kind: "vorgaenge", InfraIDs: []string{g.infraA}, ShowFaults: true, ShowTickets: true, Active: true})
	title := func(id string) string {
		var s string
		g.e.must(g.e.pool.QueryRow(g.e.ctx, `SELECT title FROM faults WHERE id = $1::uuid`, id).Scan(&s))
		return s
	}
	rec := g.do("GET", "/terminal/vorgang/fault/"+g.fA, cN, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), title(g.fA)) {
		t.Errorf("Terminal mit Schoner: Vorgang %d", rec.Code)
	}
	// ohne angemeldete Person wirkt die Regel nicht
	if s := g.h.deptScopeFor(g.e.ctx, "", ""); s != nil && s.Views != nil {
		t.Error("Tafel ohne Anmeldung: Ansichtsregel")
	}
}

// Schalter „Vorgänge ohne Zuständigen für alle sichtbar“: aus (Vorgabe) wie das Ansichtsrecht, an für alle.
func TestViewScopeUnassignedSwitch(t *testing.T) {
	e := newViewScopeEnv(t)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	f := e.records("fault")
	set := func(v string) {
		e.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('rights.unassigned_open', $1, NOW()) ON CONFLICT (key) DO UPDATE SET value = $1`, v)
		unassignedCacheClear()
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = 'rights.unassigned_open'`)
		unassignedCacheClear()
	})
	role := e.role("frei", "")
	uid := e.user("frei", role)
	roleA := e.role("freiA", e.depA)
	uidA := e.user("freiA", roleA)
	roleV := e.role("freiV", "", "faults.view@"+e.depA)
	uidV := e.user("freiV", roleV)
	denied := e.user("freiD", e.role("freiD", ""))
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key = 'faults.view'`, denied)
	if err := e.rb.RefreshCache(e.ctx); err != nil {
		t.Fatal(err)
	}
	k := completionKinds["fault"]
	may := func(u, r, id string) bool {
		t.Helper()
		req := e.request(u, r, http.MethodGet, "/x")
		done := e.h.completionInvolved(req, k, id)
		if fin := e.h.canFinish(req, k, id); fin != done {
			t.Errorf("Abschließen %v, beteiligt %v", fin, done)
		}
		_, code, _ := e.h.materialGate(req, "fault", id, MaterialReserve)
		if (code == 0) != done {
			t.Errorf("Material %d, beteiligt %v", code, done)
		}
		p, err := e.h.workCan(req, "fault", id)
		if err != nil || (p.Access == appWorkOK) != done {
			t.Errorf("App %v %v, beteiligt %v", p.Access, err, done)
		}
		return done
	}
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	api := e.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	apiCode := func(id string) int {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/faults/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		api.ServeHTTP(rec, r)
		return rec.Code
	}

	// aus (Vorgabe, Zeile fehlt)
	unassignedCacheClear()
	if got := e.seen(uid, role, "fault", f); got != "" {
		t.Errorf("aus: %q", got)
	}
	if may(uid, role, f["A"]) || apiCode(f["A"]) != http.StatusForbidden {
		t.Error("aus: ohne Ansichtsrecht darf abschließen oder lesen")
	}
	if !may(uidV, roleV, f["A"]) || may(uidV, roleV, f["B"]) {
		t.Error("aus: Ansichtsrecht in der Abteilung zählt nicht richtig")
	}

	set("on")
	if got := e.seen(uid, role, "fault", f); got != "A,B,frei,ohne" {
		t.Errorf("an: %q", got)
	}
	if !may(uid, role, f["B"]) || apiCode(f["B"]) != http.StatusTeapot {
		t.Error("an: herrenlose Störung nicht zugänglich")
	}
	if got := e.seen(uidA, roleA, "fault", f); got != "A,frei,ohne" {
		t.Errorf("an, Rollen-Abteilung: %q", got)
	}
	if may(uidA, roleA, f["B"]) {
		t.Error("an: Rollen-Abteilung umgangen")
	}
	if got := e.seen(denied, "freiD"+e.sfx, "fault", f); got != "" {
		t.Errorf("an, Verbot: %q", got)
	}
	// Bau-Sperre gilt auch mit Schalter
	project := e.one(`INSERT INTO projects (name, created_by) VALUES ('Bau '||$1::text, $2::uuid) RETURNING id::text`, e.sfx, e.creator)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.infraB)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, e.infraB)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	if got := e.seen(uid, role, "fault", f); got != "A,frei,ohne" {
		t.Errorf("an, Anlage im Bau: %q", got)
	}
	if may(uid, role, f["B"]) {
		t.Error("an: Bau-Sperre umgangen")
	}
}
