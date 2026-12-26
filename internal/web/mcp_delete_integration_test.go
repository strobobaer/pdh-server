//go:build integration

// KI-Zugang: Löschen nur mit Bestätigung (mcp_delete.go). Je Sperre ein Fall.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "MCPDelete" ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
	"pdh/internal/modules/tasks"
)

type mcpDelEnv struct {
	*atEnv
	h    *Handler
	addr runAddr
}

func newMCPDelEnv(t *testing.T) *mcpDelEnv {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	// Absender nur dieses Laufs: die Anmeldebremse zählt je Adresse.
	h.authNetsFn = func(context.Context) authNetConfig { return authNetConfig{} }
	a := runAddrs(e)
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle WHERE key = ANY($1)`, a.keys())
	}
	clean()
	t.Cleanup(clean)
	return &mcpDelEnv{e, h, a}
}

const mcpDelPW = "Richtig-123"

func (e *mcpDelEnv) person(uid string) *users.User {
	hash, err := bcrypt.GenerateFromPassword([]byte(mcpDelPW), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, string(hash))
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle WHERE key LIKE 'konto:%:'||$1`, uid)
	})
	e.warm()
	u, err := e.h.userByID(e.ctx, uid)
	e.must(err)
	return u
}

func (e *mcpDelEnv) task(title, by, infra string) string {
	id := e.id(`INSERT INTO tasks (title, created_by, infrastructure_id) VALUES ($1, $2::uuid, NULLIF($3,'')::uuid) RETURNING id::text`, title, by, infra)
	e.t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{`DELETE FROM mcp_delete_requests WHERE record_id = $1::uuid`, `DELETE FROM attachments WHERE ref_id = $1::uuid`,
			`DELETE FROM time_entries WHERE ref_id = $1::uuid`, `DELETE FROM record_history WHERE ref_id = $1::uuid`, `DELETE FROM tasks WHERE id = $1::uuid`} {
			_, _ = e.pool.Exec(bg, q, id)
		}
	})
	return id
}

func (e *mcpDelEnv) exists(task string) bool {
	return e.id(`SELECT count(*)::text FROM tasks WHERE id = $1::uuid`, task) == "1"
}

func (e *mcpDelEnv) request(key, task string) (string, bool) {
	return mcpToolCall(e.t, e.h, key, "work_delete_request", map[string]any{"type": "task", "id": task, "reason": "doppelt angelegt"})
}

// open: der offene Antrag ("" = keiner).
func (e *mcpDelEnv) open(uid, task string) string {
	var id string
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM mcp_delete_requests WHERE user_id = $1::uuid AND record_id = $2::uuid AND decided_at IS NULL`, uid, task).Scan(&id)
	return id
}

func (e *mcpDelEnv) attach(task, uid, name string) {
	e.exec(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
		VALUES ('task', $1::uuid, $2::text, 'x/' || $2::text, 'image/png', 1, $3::uuid)`, task, name, uid)
}

func (e *mcpDelEnv) cookie(uid string, extra jwt.MapClaims) *http.Cookie {
	c := jwt.MapClaims{"sub": uid, "amr": "pwd", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range extra {
		c[k] = v
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(e.h.jwtSecret))
	e.must(err)
	return &http.Cookie{Name: "pdh_token", Value: s}
}

// decide: Bestätigen oder Ablehnen wie aus dem Browser; change verändert die Anfrage.
func (e *mcpDelEnv) decide(u *users.User, reqID string, form url.Values, change func(*http.Request)) (int, string) {
	req := httptest.NewRequest("POST", "/mcp-zugang/loeschen/"+reqID, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.RemoteAddr = e.addr.inR(1) + ":5000"
	req.AddCookie(e.cookie(u.ID, nil))
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", reqID)
	req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
	if change != nil {
		change(req)
	}
	rec := httptest.NewRecorder()
	e.h.MCPDeleteDecideWeb(rec, withSessionFingerprint(req))
	loc, _ := url.Parse(rec.Header().Get("Location"))
	return rec.Code, loc.Query().Get("msg")
}

func mcpDelYes() url.Values {
	return url.Values{"decision": {"delete"}, "sure": {"1"}, "password": {mcpDelPW}}
}

func TestMCPDeleteConfirmIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-del", "admin", false)
	other := e.user("mcp-delx", "admin", false)
	u, x := e.person(boss), e.person(other)
	key := e.mcpTestKey(boss)
	task := e.task("KI löschen", boss, "")
	e.attach(task, boss, "skizze.png")
	tmpl, err := loadTestTemplates(t).ParseFiles("../../web/templates/mcp_access.gohtml")
	e.must(err)
	t.Chdir("../..")

	tl, ok := mcpLookup("work_delete_request")
	if !ok || !tl.Write || !tl.Destructive || tl.listEntry()["annotations"].(map[string]any)["destructiveHint"] != true {
		t.Fatalf("Werkzeug: %+v", tl)
	}
	// Störung und Ticket haben keinen Löschweg.
	for _, k := range []string{"fault", "ticket"} {
		if out, isErr := mcpToolCall(t, e.h, key, "work_delete_request", map[string]any{"type": k, "id": task}); !isErr || !strings.Contains(out, "nicht löschen") {
			t.Errorf("%s: %s", k, out)
		}
	}
	out, isErr := e.request(key, task)
	if isErr || !strings.Contains(out, `"deleted":false`) {
		t.Fatalf("beantragen: %s", out)
	}
	// Ohne Bestätigung passiert nichts, auch nicht durch erneutes Beantragen (ein offener Antrag).
	if out, isErr := e.request(key, task); isErr || !e.exists(task) {
		t.Fatalf("ohne Bestätigung darf nichts gelöscht sein: %s", out)
	}
	id := e.open(boss, task)
	if id == "" || e.id(`SELECT count(*)::text FROM mcp_delete_requests WHERE record_id = $1::uuid`, task) != "1" {
		t.Fatal("genau ein offener Antrag erwartet")
	}

	// Seite: Antrag mit dem, was daran hängt; Kachel zählt ihn.
	views, err := e.h.listMCPDeletes(withUser(httptest.NewRequest("GET", "/mcp-zugang?bereich=loeschen", nil), u))
	e.must(err)
	if len(views) != 1 || !views[0].Confirmable() || len(views[0].Loss.Files) != 1 {
		t.Fatalf("Ansicht: %+v", views)
	}
	d := MCPAccessData{Section: "loeschen", Deletes: views, DeletesOpen: 1}
	d.NewFrame = true
	var b bytes.Buffer
	e.must(tmpl.ExecuteTemplate(&b, "content", d))
	for _, want := range []string{"/mcp-zugang/loeschen/" + id, "skizze.png", `name="sure"`, "KI löschen"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("Seite: %q fehlt", want)
		}
	}
	d.NewFrame = false
	b.Reset()
	e.must(tmpl.ExecuteTemplate(&b, "content", d))
	if strings.Contains(b.String(), "/mcp-zugang/loeschen/") {
		t.Error("klassischer Rahmen bleibt ohne Löschanträge")
	}
	st, err := loadStatMCP(e.h, e.ctx, boss, WidgetInstance{}, nil)
	e.must(err)
	if s := st.(statData); !s.Alert || s.URL != "/mcp-zugang?bereich=loeschen" {
		t.Errorf("Kachel: %+v", s)
	}

	// Fremde Person (auch Bereichsadministrator).
	if _, msg := e.decide(x, id, mcpDelYes(), nil); msg != "del_gone" || !e.exists(task) {
		t.Errorf("fremde Person: %q", msg)
	}
	// Schlüssel, Token, App, Terminal, Leitstand, Karte, ohne Sitzung, fremde Seite.
	cookie := func(c *http.Cookie) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Del("Cookie")
			if c != nil {
				r.AddCookie(c)
			}
		}
	}
	for name, change := range map[string]func(*http.Request){
		"Schlüssel":     func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key) },
		"ohne Sitzung":  cookie(nil),
		"Terminal":      cookie(e.cookie(boss, jwt.MapClaims{"device": "d1"})),
		"Terminal-PDH":  cookie(e.cookie(boss, jwt.MapClaims{"tsess": "s1"})),
		"Override":      cookie(e.cookie(boss, jwt.MapClaims{"override": true})),
		"Leitstand":     cookie(e.cookie(boss, jwt.MapClaims{"board_visit": true})),
		"Karte":         cookie(e.cookie(boss, jwt.MapClaims{"amr": "card"})),
		"Zweck-Token":   cookie(e.cookie(boss, jwt.MapClaims{"scope": "app"})),
		"andere Person": cookie(e.cookie(other, nil)),
		"fremde Seite":  func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		if code, _ := e.decide(u, id, mcpDelYes(), change); code != http.StatusForbidden || !e.exists(task) {
			t.Errorf("%s: %d", name, code)
		}
	}
	// Ohne Haken.
	if _, msg := e.decide(u, id, url.Values{"decision": {"delete"}}, nil); msg != "del_sure" || !e.exists(task) {
		t.Errorf("ohne Haken: %q", msg)
	}
	// Abgelaufen.
	e.exec(`UPDATE mcp_delete_requests SET expires_at = now() - interval '1 minute' WHERE id = $1::uuid`, id)
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_gone" || !e.exists(task) {
		t.Errorf("abgelaufen: %q", msg)
	}
	again := func(what string) string {
		if out, isErr := e.request(key, task); isErr {
			t.Fatalf("%s: %s", what, out)
		}
		return e.open(boss, task)
	}
	// Seit dem Antrag geändert (schon ein neuer Anhang zählt).
	id = again("geändert")
	e.attach(task, boss, "neu.png")
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_changed" || !e.exists(task) {
		t.Errorf("geändert: %q", msg)
	}
	// Gebuchte Zeit blockiert.
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'task', $2::uuid, now() - interval '1 hour', now(), 60)`, boss, task)
	id = again("mit Zeit")
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_blocked" || !e.exists(task) {
		t.Errorf("Zeit gebucht: %q", msg)
	}
	e.exec(`DELETE FROM time_entries WHERE ref_id = $1::uuid`, task)
	// Zugang inzwischen zurückgezogen.
	id = again("zurückgezogen")
	e.exec(`UPDATE mcp_tokens SET revoked_at = now() WHERE user_id = $1::uuid`, boss)
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_gone" || !e.exists(task) {
		t.Errorf("zurückgezogen: %q", msg)
	}
	e.exec(`UPDATE mcp_tokens SET revoked_at = NULL WHERE user_id = $1::uuid`, boss)
	// Bestätigt: weg. Ein zweites Mal tut nichts.
	if code, msg := e.decide(u, id, mcpDelYes(), nil); code != http.StatusSeeOther || msg != "del_done" || e.exists(task) {
		t.Fatalf("bestätigen: %d %q", code, msg)
	}
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_gone" {
		t.Errorf("doppelt: %q", msg)
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_id = $1::uuid AND message LIKE '%über den KI-Zugang%'`, task); n == "0" {
		t.Error("Verlauf ohne „über den KI-Zugang“")
	}

	// Ablehnen.
	keep := e.task("KI behalten", boss, "")
	if out, isErr := e.request(key, keep); isErr {
		t.Fatal(out)
	}
	id = e.open(boss, keep)
	if _, msg := e.decide(u, id, url.Values{"decision": {"reject"}}, nil); msg != "del_rejected" {
		t.Errorf("ablehnen: %q", msg)
	}
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_gone" || !e.exists(keep) {
		t.Errorf("nach dem Ablehnen: %q", msg)
	}
	// Nach dem Antrag archiviert.
	if out, isErr := e.request(key, keep); isErr {
		t.Fatal(out)
	}
	id = e.open(boss, keep)
	e.exec(`UPDATE tasks SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, keep)
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_denied" || !e.exists(keep) {
		t.Errorf("archiviert: %q", msg)
	}
}

func TestMCPDeleteRightsIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	dA, dB := e.dept("MDA"), e.dept("MDB")
	infA, infB := e.infra("MD-A ", dA, ""), e.infra("MD-B ", dB, "")
	boss := e.user("mcp-dboss", "admin", false)
	uid := e.user("mcp-dwork", "worker", false)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, uid, dA)
	e.grant(uid, "mcp.use", "", true)
	e.grant(uid, "mcp.work", "", true)
	e.warm()
	a, b := e.task("MD eigene", boss, infA), e.task("MD fremde", boss, infB)
	e.exec(`UPDATE tasks SET responsible_to = $2::uuid WHERE id = $1::uuid`, b, uid) // beteiligt genügt nicht
	key := e.mcpTestKey(uid)
	t.Chdir("../..")

	// Ohne Löschrecht: Werkzeug nicht da.
	if out, isErr := e.request(key, a); !isErr || e.open(uid, a) != "" {
		t.Errorf("ohne Recht beantragt: %s", out)
	}
	// Recht nur in Abteilung A.
	e.grant(uid, "tasks.admin", dA, true)
	u := e.person(uid)
	if out, isErr := e.request(key, b); !isErr || e.open(uid, b) != "" {
		t.Errorf("fremde Abteilung beantragt: %s", out)
	}
	if out, isErr := e.request(key, a); isErr {
		t.Fatalf("eigene Abteilung: %s", out)
	}
	id := e.open(uid, a)
	// Aufgabe wandert nach dem Antrag in die fremde Abteilung.
	e.exec(`UPDATE tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, a, infB)
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_denied" || !e.exists(a) {
		t.Errorf("fremde Abteilung bestätigt: %q", msg)
	}
	e.exec(`UPDATE tasks SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, a, infA)
	// Recht nach dem Antrag entzogen.
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'tasks.admin')`, uid)
	u = e.person(uid)
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_denied" || !e.exists(a) {
		t.Errorf("Recht entzogen: %q", msg)
	}
}

// Anlage im Bau und Stammabteilung eines Administrators sperren auch das Löschen.
func TestMCPDeleteLocksIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	_, admin, _, _, infA, infB := e.adminHome(t)
	own, foreign := e.task("MD Heim", admin.ID, infA), e.task("MD Fremdheim", admin.ID, infB)
	key := e.mcpTestKey(admin.ID)
	uid := e.user("mcp-dbau", "worker", false)
	for _, p := range []string{"mcp.use", "mcp.work", "tasks.admin"} {
		e.grant(uid, p, "", true)
	}
	infra := e.infra("MD-Bau ", "", "")
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "MD Bau "+e.sfx, admin.ID)
	task := e.task("MD im Bau", admin.ID, infra)
	worker := e.person(uid)
	wkey := e.mcpTestKey(uid)
	t.Chdir("../..")

	if out, isErr := e.request(key, foreign); !isErr || e.open(admin.ID, foreign) != "" {
		t.Errorf("außerhalb der Stammabteilung beantragt: %s", out)
	}
	if out, isErr := e.request(key, own); isErr {
		t.Errorf("Stammabteilung: %s", out)
	}
	// erst beantragen, dann Projektmodus: auch die Bestätigung scheitert
	if out, isErr := e.request(wkey, task); isErr {
		t.Fatal(out)
	}
	id := e.open(uid, task)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, infra)
	if _, msg := e.decide(worker, id, mcpDelYes(), nil); msg != "del_denied" || !e.exists(task) {
		t.Errorf("Anlage im Bau bestätigt: %q", msg)
	}
	if out, isErr := e.request(wkey, task); !isErr {
		t.Errorf("Anlage im Bau beantragt: %s", out)
	}
}
