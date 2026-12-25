//go:build integration

// Zweite Sicherheitsprüfung KI-Zugang: Freigabeseite bei Loopback, Kulanzfrist beim Erneuern, zweites
// Einlösen eines Codes, Stand und Sperre beim Schreiben, Schalter „aus“, Obergrenze je Absender.
package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/pkg/config"
)

// mcpSecEnv: Umgebung mit eingeschalteter Verbindung und einer Administratorperson.
func mcpSecEnv(t *testing.T, name string) (*atEnv, *Handler, string) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	h.mailCfg = config.MailConfig{PublicURL: "https://pdh.example"}
	uid := e.user(name, "admin", false)
	e.warm()
	e.setting(keyMCPConnector, "1")
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_oauth_requests`) })
	return e, h, uid
}

func (e *atEnv) count(q string, args ...any) (n int) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

var mcpTestVerifier = strings.Repeat("abcdefgh", 6)

func mcpTestChallenge() string {
	sum := sha256.Sum256([]byte(mcpTestVerifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestMCPConsentLoopbackIntegration(t *testing.T) {
	e, h, uid := mcpSecEnv(t, "mcp-loop")
	u, err := h.userByID(e.ctx, uid)
	e.must(err)
	e.exec(`INSERT INTO mcp_connect_windows (user_id, expires_at) VALUES ($1::uuid, now() + interval '10 minutes')`, uid)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_connect_windows WHERE user_id = $1::uuid`, uid)
	})
	t.Chdir("../..")
	page := func(redirect string) string {
		mcpResetRate()
		rec := httptest.NewRecorder()
		h.MCPOAuthPublic(rec, httptest.NewRequest("GET", "/oauth/authorize?"+url.Values{"response_type": {"code"}, "client_id": {"pdh-claude"},
			"redirect_uri": {redirect}, "code_challenge": {mcpTestChallenge()}, "code_challenge_method": {"S256"}}.Encode(), nil))
		loc, _ := url.Parse(rec.Header().Get("Location"))
		if rec.Code != http.StatusFound || len(rec.Result().Cookies()) != 1 {
			t.Fatalf("authorize: %d %s", rec.Code, rec.Body.String())
		}
		req := httptest.NewRequest("GET", "/oauth/consent?anfrage="+loc.Query().Get("anfrage"), nil)
		req.AddCookie(rec.Result().Cookies()[0])
		out := httptest.NewRecorder()
		h.MCPConsentPage(out, withUser(req, u))
		return out.Body.String()
	}
	local := page("http://127.0.0.1:53123/callback")
	for _, want := range []string{"auf diesem Rechner", "127.0.0.1:53123", "selbst gerade"} {
		if !strings.Contains(local, want) {
			t.Errorf("Loopback: %q fehlt", want)
		}
	}
	for _, not := range []string{"Claude mit dem PDH verbinden", "Claude sieht", "Claude abfragt", "in Claude gestartet"} {
		if strings.Contains(local, not) {
			t.Errorf("Loopback stellt das Programm als Claude dar: %q", not)
		}
	}
	if web := page(mcpTestRedirect); !strings.Contains(web, "Claude mit dem PDH verbinden") || strings.Contains(web, "auf diesem Rechner") {
		t.Error("claude.ai: Seite wie bisher erwartet")
	}
	if n := mcpClientName("http://localhost:5000/callback"); strings.Contains(n, "Claude") {
		t.Errorf("Name der Verbindung: %q", n)
	}
}

func TestMCPRefreshGraceOneChainIntegration(t *testing.T) {
	e, h, uid := mcpSecEnv(t, "mcp-chain")
	id, access := e.mcpTestConnection(uid)
	renew := func(tok string) (map[string]any, error) {
		return h.mcpRefresh(e.ctx, url.Values{"refresh_token": {tok}, "client_id": {"pdh-claude"}})
	}
	first, err := renew("r" + access)
	e.must(err)
	second, err := renew("r" + access) // innerhalb der Frist: verlorene Antwort oder gleichzeitig
	e.must(err)
	if n := e.count(`SELECT count(*) FROM mcp_oauth_pairs WHERE token_id = $1::uuid AND rotated_at IS NULL`, id); n != 1 {
		t.Errorf("%d lebende Ketten", n)
	}
	auth := func(tok any) bool {
		req := httptest.NewRequest("POST", "/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+tok.(string))
		_, _, ok := h.mcpAuth(req)
		return ok
	}
	if auth(first["access_token"]) {
		t.Error("abgelöster Nachfolger gilt noch")
	}
	if !auth(second["access_token"]) {
		t.Fatal("neuer Nachfolger gilt nicht")
	}
	// Der abgelöste Nachfolger nach der Frist: Wiederverwendung, Verbindung endet.
	e.exec(`UPDATE mcp_oauth_pairs SET rotated_at = rotated_at - interval '5 minutes' WHERE token_id = $1::uuid AND rotated_at IS NOT NULL`, id)
	if _, err := renew(first["refresh_token"].(string)); err == nil {
		t.Error("abgelöster Nachfolger erneuert")
	}
	if auth(second["access_token"]) {
		t.Error("Wiederverwendung nicht erkannt")
	}
}

func TestMCPUsedCodeNeedsProofIntegration(t *testing.T) {
	e, h, uid := mcpSecEnv(t, "mcp-code")
	id, _ := e.mcpTestConnection(uid)
	e.exec(`INSERT INTO mcp_oauth_codes (code_hash, token_id, client_id, redirect_uri, code_challenge, expires_at, used_at)
		VALUES ($1, $2::uuid, 'pdh-claude', $3, $4, now() + interval '1 minute', now())`, mcpHash("code-"+id), id, mcpTestRedirect, mcpTestChallenge())
	redeem := func(field, value string) {
		f := url.Values{"code": {"code-" + id}, "client_id": {"pdh-claude"}, "redirect_uri": {mcpTestRedirect}, "code_verifier": {mcpTestVerifier}}
		if field != "" {
			f.Set(field, value)
		}
		if _, err := h.mcpExchangeCode(e.ctx, f); err == nil {
			t.Errorf("%s: Code noch einmal eingelöst", field)
		}
	}
	revoked := func() int {
		return e.count(`SELECT count(*) FROM mcp_tokens WHERE id = $1::uuid AND revoked_at IS NOT NULL`, id)
	}
	redeem("code_verifier", strings.Repeat("x", 48))
	redeem("client_id", "fremd")
	redeem("redirect_uri", "http://localhost:1/callback")
	if revoked() != 0 {
		t.Error("ohne Nachweis widerrufen")
	}
	redeem("", "")
	if revoked() != 1 {
		t.Error("zweites Einlösen mit Nachweis muss widerrufen")
	}
}

func TestMCPSwitchOffInTransactionIntegration(t *testing.T) {
	e, h, uid := mcpSecEnv(t, "mcp-off")
	id, access := e.mcpTestConnection(uid)
	e.exec(`INSERT INTO mcp_oauth_codes (code_hash, token_id, client_id, redirect_uri, code_challenge, expires_at)
		VALUES ($1, $2::uuid, 'pdh-claude', $3, $4, now() + interval '1 minute')`, mcpHash("code-"+id), id, mcpTestRedirect, mcpTestChallenge())
	e.exec(`INSERT INTO mcp_connect_windows (user_id, expires_at) VALUES ($1::uuid, now() + interval '10 minutes')`, uid)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_connect_windows WHERE user_id = $1::uuid`, uid)
	})
	req := e.id(`INSERT INTO mcp_oauth_requests (ref_hash, cookie_hash, client_id, redirect_uri, code_challenge, expires_at)
		VALUES ($1, $1, 'pdh-claude', $2, $3, now() + interval '5 minutes') RETURNING id::text`, mcpHash("ref"+id), mcpTestRedirect, mcpTestChallenge())
	e.exec(`UPDATE app_settings SET value = '0' WHERE key = $1`, keyMCPConnector) // nach der Vorprüfung ausgeschaltet
	if _, err := h.mcpGrant(e.ctx, uid, mcpAuthReq{ID: req, Client: "pdh-claude", Redirect: mcpTestRedirect, Challenge: mcpTestChallenge()}, mcpScopeRead); err == nil {
		t.Error("Code trotz Schalter aus gespeichert")
	}
	if _, err := h.mcpExchangeCode(e.ctx, url.Values{"code": {"code-" + id}, "client_id": {"pdh-claude"}, "redirect_uri": {mcpTestRedirect},
		"code_verifier": {mcpTestVerifier}}); err == nil {
		t.Error("Token trotz Schalter aus (Code)")
	}
	if _, err := h.mcpRefresh(e.ctx, url.Values{"refresh_token": {"r" + access}, "client_id": {"pdh-claude"}}); err == nil {
		t.Error("Token trotz Schalter aus (Erneuern)")
	}
	if n := e.count(`SELECT count(*) FROM mcp_oauth_pairs WHERE token_id = $1::uuid`, id); n != 1 {
		t.Errorf("%d Paare", n)
	}
}

func TestMCPPendingLimitParallelIntegration(t *testing.T) {
	e, h, _ := mcpSecEnv(t, "mcp-par")
	e.exec(`DELETE FROM mcp_oauth_requests`)
	t.Chdir("../..")
	authorize := "/oauth/authorize?" + url.Values{"response_type": {"code"}, "client_id": {"pdh-claude"}, "redirect_uri": {mcpTestRedirect},
		"code_challenge": {mcpTestChallenge()}, "code_challenge_method": {"S256"}}.Encode()
	for round := 0; round < 5; round++ {
		e.exec(`DELETE FROM mcp_oauth_requests`)
		mcpResetRate()
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				h.MCPOAuthPublic(httptest.NewRecorder(), httptest.NewRequest("GET", authorize, nil))
			}()
		}
		close(start)
		wg.Wait()
		if n := e.count(`SELECT count(*) FROM mcp_oauth_requests`); n != mcpMaxPendingSender {
			t.Fatalf("Runde %d: %d offene Anfragen", round, n)
		}
	}
}

// Ändert jemand den Vorgang, während die KI schreibt, wird nichts geschrieben: Die Zeile ist fremd
// gesperrt, der Aufruf läuft an, die fremde Änderung wird gespeichert.
func TestMCPWorkStandUnderLockIntegration(t *testing.T) {
	e, h, uid := mcpSecEnv(t, "mcp-stand")
	h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	task := e.id(`INSERT INTO tasks (title, created_by) VALUES ('KI Stand', $1::uuid) RETURNING id::text`, uid)
	fault := e.id(`INSERT INTO faults (title, created_by, status) VALUES ('KI Stand', $1::uuid, 'resolved') RETURNING id::text`, uid)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM tasks WHERE id = $1::uuid`, task)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, fault)
	})
	key := e.mcpTestKey(uid)
	t.Chdir("../..")
	race := func(table, kind, id, tool string, args map[string]any) {
		t.Helper()
		stand, err := h.mcpWorkStand(e.ctx, kind, id)
		e.must(err)
		args["type"], args["id"], args["stand"] = kind, id, stand
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer tx.Rollback(e.ctx) //nolint:errcheck
		_, err = tx.Exec(e.ctx, `UPDATE `+table+` SET title = 'fremd geändert' WHERE id = $1::uuid`, id)
		e.must(err)
		type res struct {
			out   string
			isErr bool
		}
		done := make(chan res, 1)
		go func() {
			out, isErr := mcpToolCall(t, h, key, tool, args)
			done <- res{out, isErr}
		}()
		time.Sleep(1500 * time.Millisecond)
		e.must(tx.Commit(e.ctx))
		if r := <-done; !r.isErr || !strings.Contains(r.out, "inzwischen geändert") {
			t.Errorf("%s: %s", tool, r.out)
		}
	}
	race("tasks", "task", task, "work_update", map[string]any{"due_date": "2027-03-01", "status": "in_progress"})
	if n := e.count(`SELECT count(*) FROM tasks WHERE id = $1::uuid AND status = 'open' AND due_date IS NULL`, task); n != 1 {
		t.Error("work_update hat trotzdem geschrieben")
	}
	race("faults", "fault", fault, "work_reopen", map[string]any{})
	if n := e.count(`SELECT count(*) FROM faults WHERE id = $1::uuid AND status = 'resolved'`, fault); n != 1 {
		t.Error("work_reopen hat trotzdem geschrieben")
	}
	// Ohne fremde Änderung geht es wie bisher.
	for _, c := range []struct {
		kind, id, tool string
		args           map[string]any
	}{
		{"task", task, "work_update", map[string]any{"due_date": "2027-03-01", "status": "in_progress", "priority": "high", "title": "neu", "assignees": []string{uid}, "responsible_id": uid}},
		{"fault", fault, "work_reopen", map[string]any{}},
	} {
		stand, err := h.mcpWorkStand(e.ctx, c.kind, c.id)
		e.must(err)
		c.args["type"], c.args["id"], c.args["stand"] = c.kind, c.id, stand
		if out, isErr := mcpToolCall(t, h, key, c.tool, c.args); isErr {
			t.Errorf("%s: %s", c.tool, out)
		}
	}
	if n := e.count(`SELECT count(*) FROM tasks WHERE id = $1::uuid AND status = 'in_progress' AND due_date IS NOT NULL AND title = 'neu' AND priority = 'high' AND responsible_to = $2::uuid`, task, uid); n != 1 {
		t.Error("work_update unvollständig")
	}
}
