//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"pdh/internal/core/infrastructure"
)

// Befunde der Nachprüfungen: herrenlos = auch ohne weitere Zuständige, gesperrte Sicht ohne Ausnahmen,
// Analysetext, gelöschte Vorgänge, Anlagenreiter, dieselbe Regel für Zeit, Palette, Chat und Schreiben.

func codexToken(uid string) string {
	tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
	return tok
}

// Ein nur in record_assignees eingetragener Vorgang ist nicht herrenlos.
func TestViewScopeOwnerlessExtraAssignee(t *testing.T) {
	e := newViewScopeEnv(t)
	other := e.user("nurtab", e.role("nurtabr", ""))
	for kind, table := range map[string]string{"fault": "faults", "ticket": "tickets"} {
		recs := e.records(kind)
		tx, err := e.pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(e.ctx, `SELECT set_config('pdh.assignee_sync', '1', true)`); err == nil {
			_, err = tx.Exec(e.ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position) VALUES ($1, $2::uuid, $3::uuid, 1)`, kind, recs["frei"], other)
		}
		if err == nil {
			err = tx.Commit(e.ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := e.one(`SELECT COALESCE(assigned_to::text, '') FROM `+table+` WHERE id = $1::uuid`, recs["frei"]); got != "" {
			t.Fatalf("%s: Spalte gefüllt", kind)
		}
		role := e.role("brx"+kind, "")
		uid := e.user("brxu"+kind, role)
		e.exec(`UPDATE users SET broker_faults = true, broker_tickets = true WHERE id = $1::uuid`, uid)
		if got := e.seen(uid, role, kind, recs); strings.Contains(got, "frei") {
			t.Errorf("%s Broker: %q", kind, got)
		}
		req := e.request(uid, role, http.MethodGet, "/x")
		if e.h.completionInvolved(req, completionKinds[kind], recs["frei"]) {
			t.Errorf("%s: zugewiesen nur über die Tabelle gilt als herrenlos", kind)
		}
	}
}

// Nicht ladbare oder gelöschte Person: nichts, auch keine Ausnahmen.
func TestViewScopeUnknownUserLocked(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	e.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('rights.unassigned_open', 'on', NOW()) ON CONFLICT (key) DO UPDATE SET value = 'on'`)
	unassignedCacheClear()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE app_settings SET value = 'off' WHERE key = 'rights.unassigned_open'`)
		unassignedCacheClear()
	})
	s := e.h.scopeForUserID(e.ctx, uuid.NewString())
	if s == nil {
		t.Fatal("keine Sperre")
	}
	if len(s.Member)+len(s.Broker)+len(s.Ownerless) > 0 {
		t.Errorf("Ausnahmen gefüllt: %v %v %v", s.Member, s.Broker, s.Ownerless)
	}
	for name, id := range f {
		if e.h.recordInScope(e.ctx, s, "fault", id) {
			t.Errorf("recordInScope %s", name)
		}
		if e.h.allowedIDsFor(e.ctx, s, "fault").OK(id) {
			t.Errorf("Liste %s", name)
		}
	}
	cond, args := sightSQL(s, "fault", "r", 0)
	if got := e.one(`SELECT count(*)::text FROM faults r WHERE TRUE`+cond, args...); got != "0" {
		t.Errorf("sightSQL: %s", got)
	}
}

// Gespeicherte Analyse: ihr Text stammt auch aus den ähnlichen Störungen.
func TestViewScopeAnalysisText(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	role := e.role("atext", "", "faults.view@"+e.depA)
	uid := e.user("atext", role)
	tok := codexToken(uid)
	ask := func(ids ...string) string {
		list := []map[string]any{}
		for _, id := range ids {
			list = append(list, map[string]any{"id": id, "title": "ähnlich"})
		}
		api := e.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"summary": "GEHEIM-S",
				"possible_causes": []string{"GEHEIM-U"}, "steps": []map[string]any{{"title": "GEHEIM-T"}}, "similar_faults": list}})
		}))
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/faults/"+f["A"]+"/analysis", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		api.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	if body := ask(f["ohne"]); !strings.Contains(body, "GEHEIM-S") || !strings.Contains(body, "GEHEIM-T") {
		t.Errorf("alle Quellen sichtbar: %s", body)
	}
	for name, body := range map[string]string{"unsichtbar": ask(f["ohne"], f["B"]), "gelöscht": ask(f["ohne"], uuid.NewString())} {
		if strings.Contains(body, "GEHEIM") {
			t.Errorf("%s: %s", name, body)
		}
		if !strings.Contains(body, msgAnalysisHidden) {
			t.Errorf("%s: Hinweis fehlt: %s", name, body)
		}
	}
}

// Gelöschter Vorgang: nur noch Recht überall.
func TestViewScopeDeletedRecord(t *testing.T) {
	e := newViewScopeEnv(t)
	gone := uuid.NewString()
	for name, c := range map[string]struct {
		perm string
		want bool
	}{"abt": {"faults.view@" + e.depA, false}, "abtadm": {"faults.admin@" + e.depA, false},
		"ueberall": {"faults.view", true}, "admin": {"faults.admin", true}, "nur": {"faults.edit", false}} {
		role := e.role("weg"+name, "", c.perm)
		uid := e.user("weg"+name, role)
		if got := e.h.canViewExisting(e.request(uid, role, http.MethodGet, "/x"), "fault", gone); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Anlagenreiter: eine Art erscheint ohne Recht nur, wenn an dieser Anlage (samt darunter) etwas sichtbar ist.
func TestViewScopeInfraKindsPerAsset(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	role := e.role("anl2", "")
	uid := e.user("anl2", role)
	child := e.one(`INSERT INTO infrastructure (name, type, parent_id) VALUES ('Kind '||$1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, e.infraA)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid, infrastructure_id = $2::uuid WHERE id = $3::uuid`, uid, child, f["B"])
	req := e.request(uid, role, http.MethodGet, "/x")
	for infra, want := range map[string]bool{e.infraA: true, child: true, e.infraB: false} {
		if got := e.h.infraRecordKindsVisible(req, infra)["fault"]; got != want {
			t.Errorf("%s: %v", infra, got)
		}
	}
}

// Zeit, Strg+K, Chat und API-Zeiten: dieselbe Regel (Broker, Schalter, Projektmitglied).
func TestViewScopeTimePaletteChat(t *testing.T) {
	e := newViewScopeEnv(t)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	f := e.records("fault")
	title := e.one(`SELECT title FROM faults WHERE id = $1::uuid`, f["frei"])
	check := func(who, uid, role, id, name string, want bool) {
		t.Helper()
		req := e.request(uid, role, http.MethodGet, "/x")
		if got := e.h.canViewRec(req, "fault", id); got != want {
			t.Fatalf("%s: canViewRec %v", who, got)
		}
		if got := e.h.timeRefCanSee(req, "fault", id); got != want {
			t.Errorf("%s: Zeit %v", who, got)
		}
		found := false
		for _, rec := range e.h.paletteRecords(req, name) {
			found = found || rec.ID == id
		}
		if found != want {
			t.Errorf("%s: Strg+K %v", who, found)
		}
		if got := e.h.msgrMayComment(e.ctx, uid, role, "fault", id); got != want {
			t.Errorf("%s: Chat %v", who, got)
		}
		api := e.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"success":true,"data":[]}`))
		}))
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/time/ref/fault/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+codexToken(uid))
		api.ServeHTTP(rec, r)
		if (rec.Code == http.StatusOK) != want {
			t.Errorf("%s: API-Zeiten %d", who, rec.Code)
		}
	}
	role := e.role("tpb", "", msgrReportPerm)
	broker := e.user("tpb", role)
	e.exec(`UPDATE users SET broker_faults = true WHERE id = $1::uuid`, broker)
	check("Broker", broker, role, f["frei"], title, true)
	plain := e.user("tpp", role)
	check("ohne alles", plain, role, f["frei"], title, false)
	e.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('rights.unassigned_open', 'on', NOW()) ON CONFLICT (key) DO UPDATE SET value = 'on'`)
	unassignedCacheClear()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE app_settings SET value = 'off' WHERE key = 'rights.unassigned_open'`)
		unassignedCacheClear()
	})
	check("Schalter an", plain, role, f["frei"], title, true)
	member := e.user("tpm", role)
	project := e.one(`INSERT INTO projects (name, created_by) VALUES ('TPM '||$1::text, $2::uuid) RETURNING id::text`, e.sfx, e.creator)
	e.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, e.infraB)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.infraB)
	})
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	titleB := e.one(`SELECT title FROM faults WHERE id = $1::uuid`, f["B"])
	check("Projektmitglied", member, role, f["B"], titleB, true)
	check("kein Mitglied", plain, role, f["B"], titleB, false)
}

// Schreiben an einem Vorgang braucht Sicht; Beteiligte bleiben.
func TestViewScopeWriteNeedsSight(t *testing.T) {
	e := newViewScopeEnv(t)
	f := e.records("fault")
	post := func(uid, path string) int {
		h := e.h.PermissionGateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: codexToken(uid)})
		h.ServeHTTP(rec, r)
		return rec.Code
	}
	only := e.user("nurplan", e.role("nurplan", "", "faults.planned"))
	if code := post(only, "/records/fault/"+f["A"]+"/planned"); code != http.StatusForbidden {
		t.Errorf("ohne Sicht: %d", code)
	}
	both := e.user("plansieht", e.role("plansieht", "", "faults.planned", "faults.view"))
	if code := post(both, "/records/fault/"+f["A"]+"/planned"); code != http.StatusOK {
		t.Errorf("mit Sicht: %d", code)
	}
	reporter := e.user("melder", e.role("melder", ""))
	e.exec(`UPDATE faults SET created_by = $1::uuid WHERE id = $2::uuid`, reporter, f["A"])
	if code := post(reporter, "/faults/"+f["A"]+"/infrastructure-web"); code != http.StatusOK {
		t.Errorf("Melder: %d", code)
	}
}

// Anlagen-Übersicht und Trockenkammer-Statistik zählen dasselbe wie die Liste – auch bei eingeschränktem
// Ansichtsrecht und für Beteiligte ohne Recht.
func TestViewScopePlantCountsMatchList(t *testing.T) {
	e := newViewScopeEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	f, tk := e.records("fault"), e.records("ticket")
	role := e.role("zahl", "", "infrastructure.view", "faults.view@"+e.depA)
	uid := e.user("zahl", role)
	e.exec(`UPDATE faults SET assigned_to = $1::uuid WHERE id = $2::uuid`, uid, f["B"])
	e.exec(`UPDATE tickets SET assigned_to = $1::uuid WHERE id = $2::uuid`, uid, tk["B"])
	req := e.request(uid, role, http.MethodGet, "/infrastructure")
	o, err := e.h.plantOverviewFor(req)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]int{}
	for _, u := range o.Units {
		got[u.ID] = [2]int{u.Faults, u.Tickets}
	}
	for infra, want := range map[string][2]int{e.infraA: {1, 0}, e.infraB: {1, 1}, e.infraNo: {1, 0}} {
		if got[infra] != want {
			t.Errorf("%s: Störungen/Tickets %v, will %v", infra, got[infra], want)
		}
	}
	for kind, recs := range map[string]map[string]string{"fault": f, "ticket": tk} {
		ids := []string{}
		for _, id := range recs {
			ids = append(ids, id)
		}
		may := e.h.recordRights(req, kind, ids, plantSources[kind].perms...)
		list := e.h.scopeAllowedIDs(req, kind)
		for name, id := range recs {
			if may[id] != list.OK(id) {
				t.Errorf("%s %s: Zahl %v, Liste %v", kind, name, may[id], list.OK(id))
			}
		}
	}
}
