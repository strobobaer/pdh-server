//go:build integration

// KI-Zugang (MCP, 0.82.94) gegen die Labor-Datenbank: Art des Schlüssels, Protokoll
// mcp_calls, einmalige Ausführung per request_id (auch nach Fehlschlag nie wieder frei).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPWrite ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestMCPWriteAuditIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	admin := e.user("mcp-wadmin", "admin", false)
	e.warm()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, admin)
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_tokens WHERE user_id = $1::uuid`, admin)
	})
	// Rolle admin hat system.manage_roles → per Migration mcp.write und mcp.read_external.
	u, err := h.userByID(e.ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	ru := httptest.NewRequest("POST", "/mcp", nil)
	ru = ru.WithContext(context.WithValue(ru.Context(), "user", u))
	if !h.hasPerm(ru, permMCPWrite) || !h.hasPerm(ru, permMCPReadExternal) {
		t.Fatal("admin ohne mcp.write/mcp.read_external")
	}

	runs, fails := 0, 0
	mcpTestRegister(t, mcpTool{Name: "zz_it_write", Write: true, Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
		runs++
		mcpAddRef(r, "test:"+strconv.Itoa(runs))
		return "angelegt " + strconv.Itoa(runs), nil
	}})
	mcpTestRegister(t, mcpTool{Name: "zz_it_fail", Write: true, Run: func(*Handler, *http.Request, json.RawMessage) (string, error) {
		fails++
		return "", errors.New("klappt nicht")
	}})

	rkey, _ := mcpNewSecret()
	wkey, _ := mcpNewSecret()
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, expires_at) VALUES ($1::uuid, 'r', $2, 'pdhmcp_r', now() + interval '1 day')`, admin, mcpHash(rkey))
	e.exec(`INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at) VALUES ($1::uuid, 'w', $2, 'pdhmcp_w', 'write', now() + interval '1 day')`, admin, mcpHash(wkey))
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO mcp_tokens (user_id, name, token_hash, prefix, scope, expires_at) VALUES ($1::uuid, 'x', $2, 'pdhmcp_x', 'alles', now() + interval '1 day')`, admin, strings.Repeat("0", 64)); err == nil {
		t.Error("unbekannte Art angenommen")
	}

	if body := mcpCall(h, rkey, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String(); strings.Contains(body, "zz_it_write") {
		t.Error("Nur-lesen-Schlüssel sieht schreibendes Werkzeug")
	}
	if body := mcpCall(h, wkey, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String(); !strings.Contains(body, "zz_it_write") || !strings.Contains(body, `"request_id"`) {
		t.Errorf("Schreib-Schlüssel: %s", body)
	}

	text := func(rec *httptest.ResponseRecorder) (string, bool) {
		var resp struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Result.Content) == 0 {
			t.Fatalf("Antwort: %s", rec.Body.String())
		}
		return resp.Result.Content[0].Text, resp.Result.IsError
	}
	call := func(key, tool, args string) (string, bool) {
		return text(mcpCall(h, key, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`))
	}
	if out, isErr := call(rkey, "zz_it_write", `{}`); !isErr || runs != 0 {
		t.Errorf("Nur-lesen-Schlüssel schreibt: %q", out)
	}
	rid := "it-" + e.sfx
	out1, isErr := call(wkey, "zz_it_write", `{"request_id":"`+rid+`","values":["Zellwert geheim"]}`)
	out2, _ := call(wkey, "zz_it_write", `{"values":["Zellwert geheim"],"request_id":"`+rid+`"}`) // andere Reihenfolge, gleiche Angaben
	if isErr || out1 != "angelegt 1" || out2 != out1 || runs != 1 {
		t.Errorf("einmalige Ausführung: %q %q runs=%d", out1, out2, runs)
	}
	// Dieselbe request_id für einen anderen Auftrag: Fehler statt des alten Ergebnisses.
	if out, isErr := call(wkey, "zz_it_write", `{"request_id":"`+rid+`","values":["anderer Auftrag"]}`); !isErr || !strings.Contains(out, "anderen Auftrag") || runs != 1 {
		t.Errorf("wiederverwendete request_id: %q %v runs=%d", out, isErr, runs)
	}
	var n int
	var ref, args string
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*), COALESCE(max(result_ref), ''), COALESCE(max(args::text), '') FROM mcp_calls
		WHERE user_id = $1::uuid AND tool = 'zz_it_write' AND ok`, admin).Scan(&n, &ref, &args))
	if n != 1 || ref != "test:1" || strings.Contains(args, "geheim") || strings.Contains(args, rid) {
		t.Errorf("Protokoll: %d %q %s", n, ref, args)
	}
	// Ohne request_id: jedes Mal neu.
	if out, _ := call(wkey, "zz_it_write", `{}`); out != "angelegt 2" {
		t.Errorf("ohne request_id: %q", out)
	}
	// Fehlschlag gibt die request_id nie frei (Codex Runde 2): Der Auftrag kann vor dem
	// Fehler geschrieben haben – auch Wochen später läuft er mit derselben Kennung nicht.
	rid2 := "it2-" + e.sfx
	if out, isErr := call(wkey, "zz_it_fail", `{"request_id":"`+rid2+`"}`); !isErr || !strings.Contains(out, "klappt nicht") {
		t.Errorf("Fehler: %q", out)
	}
	if out, isErr := call(wkey, "zz_it_fail", `{"request_id":"`+rid2+`"}`); !isErr || !strings.Contains(out, "nicht erfolgreich") || !strings.Contains(out, "neuen request_id") {
		t.Errorf("Wiederholung nach Fehlschlag: %q", out)
	}
	e.exec(`UPDATE mcp_calls SET created_at = now() - interval '80 days' WHERE user_id = $1::uuid AND request_id = $2`, admin, rid2)
	if out, isErr := call(wkey, "zz_it_fail", `{"request_id":"`+rid2+`"}`); !isErr || !strings.Contains(out, "nicht erfolgreich") {
		t.Errorf("Wiederholung nach 80 Tagen: %q", out)
	}
	if fails != 1 {
		t.Errorf("Fehlschlag wiederholt: %d", fails)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND tool = 'zz_it_fail' AND ok = false AND error <> '' AND request_id = $2`, admin, rid2).Scan(&n))
	if n != 1 {
		t.Errorf("Fehlschläge im Protokoll: %d", n)
	}
	// Erfolgreich, aber älter als 24 Stunden: kein Ergebnis mehr, aber auch nicht noch einmal.
	e.exec(`UPDATE mcp_calls SET created_at = now() - interval '25 hours' WHERE user_id = $1::uuid AND request_id = $2`, admin, rid)
	if out, isErr := call(wkey, "zz_it_write", `{"request_id":"`+rid+`","values":["Zellwert geheim"]}`); !isErr || !strings.Contains(out, "24 Stunden") || runs != 2 {
		t.Errorf("nach 24 h: %q runs=%d", out, runs)
	}
	// Hängengebliebener Auftrag: „läuft noch“; nach 10 Minuten ist der Ausgang unklar –
	// er wird nicht noch einmal ausgeführt (Codex Runde 1), eine neue request_id geht.
	mcpRate.mu.Lock() // Takt zurücksetzen (10 schreibende je Minute)
	mcpRate.win = map[string]*mcpWindow{}
	mcpRate.mu.Unlock()
	rid3 := "it3-" + e.sfx
	e.exec(`INSERT INTO mcp_calls (user_id, tool, request_id) VALUES ($1::uuid, 'zz_it_write', $2)`, admin, rid3)
	if out, isErr := call(wkey, "zz_it_write", `{"request_id":"`+rid3+`"}`); !isErr || !strings.Contains(out, "läuft noch") {
		t.Errorf("läuft noch: %q", out)
	}
	e.exec(`UPDATE mcp_calls SET created_at = now() - interval '11 minutes' WHERE user_id = $1::uuid AND request_id = $2`, admin, rid3)
	if out, isErr := call(wkey, "zz_it_write", `{"request_id":"`+rid3+`"}`); !isErr || !strings.Contains(out, "unklar") || runs != 2 {
		t.Errorf("nach Abbruch: %q runs=%d", out, runs)
	}
	// Auch nach Tagen bleibt die Kennung belegt (früher nach 24 h wieder frei).
	e.exec(`UPDATE mcp_calls SET created_at = now() - interval '30 days' WHERE user_id = $1::uuid AND request_id = $2`, admin, rid3)
	if out, isErr := call(wkey, "zz_it_write", `{"request_id":"`+rid3+`"}`); !isErr || !strings.Contains(out, "unklar") || runs != 2 {
		t.Errorf("unklar nach 30 Tagen: %q runs=%d", out, runs)
	}
	if out, _ := call(wkey, "zz_it_write", `{"request_id":"`+rid3+`-neu"}`); out != "angelegt 3" {
		t.Errorf("neue request_id nach unklarem Ausgang: %q", out)
	}

	// Aufrufe an Fremddatenbanken: im Protokoll steht der Aufruf, nie das Ergebnis.
	mcpTestRegister(t, mcpTool{Name: "zz_it_ext", ReadOnly: true, RateClass: mcpRateExternal, Run: func(h *Handler, r *http.Request, _ json.RawMessage) (string, error) {
		mcpAddRef(r, "connection:x")
		return `{"rows":[["Zeile geheim"]]}`, nil
	}})
	// Schreibend mit Quelldaten im Ergebnis (NoReplay): gespeichert wird nur der Hinweis.
	nr := 0
	mcpTestRegister(t, mcpTool{Name: "zz_it_noreplay", Write: true, NoReplay: true, Run: func(*Handler, *http.Request, json.RawMessage) (string, error) {
		nr++
		return "Probezeile geheim", nil
	}})
	mcpRate.mu.Lock() // Takt der vorigen Schritte zurücksetzen (10 schreibende je Minute)
	mcpRate.win = map[string]*mcpWindow{}
	mcpRate.mu.Unlock()
	if out, isErr := call(wkey, "zz_it_ext", `{"connection_id":"x"}`); isErr || !strings.Contains(out, "Zeile geheim") {
		t.Errorf("extern: %q", out)
	}
	rid4 := "it4-" + e.sfx
	if out, _ := call(wkey, "zz_it_noreplay", `{"request_id":"`+rid4+`"}`); out != "Probezeile geheim" {
		t.Errorf("NoReplay erster Aufruf: %q", out)
	}
	if out, isErr := call(wkey, "zz_it_noreplay", `{"request_id":"`+rid4+`"}`); isErr || out != mcpReplayNote || nr != 1 {
		t.Errorf("NoReplay wiederholt: %q runs=%d", out, nr)
	}
	var leaked int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND result LIKE '%geheim%'`, admin).Scan(&leaked))
	if leaked != 0 {
		t.Errorf("Daten aus dem Fremdsystem im Protokoll: %d Zeilen", leaked)
	}
	// Fehler an einer Fremddatenbank: im Protokoll nur ein allgemeiner Text (Codex Runde 1).
	mcpTestRegister(t, mcpTool{Name: "zz_it_exterr", ReadOnly: true, RateClass: mcpRateExternal, Run: func(*Handler, *http.Request, json.RawMessage) (string, error) {
		return "", errors.New("Konvertierung des Werts 'Zelle geheim' fehlgeschlagen")
	}})
	if _, isErr := call(wkey, "zz_it_exterr", `{"connection_id":"x","filter":"Name = 'Kunde geheim'"}`); !isErr {
		t.Error("Fehler an der Fremddatenbank nicht gemeldet")
	}
	var extErr, extArgs string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(error, ''), args::text FROM mcp_calls WHERE user_id = $1::uuid AND tool = 'zz_it_exterr'`, admin).Scan(&extErr, &extArgs))
	if extErr != mcpExternalErrText || strings.Contains(extArgs, "geheim") {
		t.Errorf("Fremddatenbank im Protokoll: %q %s", extErr, extArgs)
	}

	// Wiederholte request_id: das gespeicherte Ergebnis nur mit den Rechten von jetzt.
	allowed := true
	nruns := 0
	mcpTestRegister(t, mcpTool{Name: "zz_it_needs", Write: true, Needs: func(*Handler, *http.Request) bool { return allowed },
		Run: func(*Handler, *http.Request, json.RawMessage) (string, error) {
			nruns++
			return "Ergebnis vertraulich", nil
		}})
	rid5 := "it5-" + e.sfx
	if out, _ := call(wkey, "zz_it_needs", `{"request_id":"`+rid5+`"}`); out != "Ergebnis vertraulich" {
		t.Errorf("erster Aufruf: %q", out)
	}
	var wtokID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mcp_tokens WHERE token_hash = $1`, mcpHash(wkey)).Scan(&wtokID))
	allowed = false
	tl, _ := mcpLookup("zz_it_needs")
	if out, isErr := h.mcpCallTool(ru, mcpToken{ID: wtokID, UserID: admin, Scope: mcpScopeWrite}, tl, json.RawMessage(`{"request_id":"`+rid5+`"}`)); !isErr || strings.Contains(out, "vertraulich") || nruns != 1 {
		t.Errorf("Wiederholung ohne Recht: %q %v runs=%d", out, isErr, nruns)
	}
	allowed = true
	if out, isErr := h.mcpCallTool(ru, mcpToken{ID: wtokID, UserID: admin, Scope: mcpScopeWrite}, tl, json.RawMessage(`{"request_id":"`+rid5+`"}`)); isErr || out != "Ergebnis vertraulich" || nruns != 1 {
		t.Errorf("Wiederholung mit Recht: %q %v runs=%d", out, isErr, nruns)
	}
	if out, isErr := h.mcpCallTool(ru, mcpToken{ID: wtokID, UserID: admin, Scope: mcpScopeRead}, tl, json.RawMessage(`{"request_id":"`+rid5+`"}`)); !isErr || strings.Contains(out, "vertraulich") {
		t.Errorf("Wiederholung mit Nur-lesen-Schlüssel: %q", out)
	}

	var extRef, extRes string
	e.must(e.pool.QueryRow(e.ctx, `SELECT result_ref, result FROM mcp_calls WHERE user_id = $1::uuid AND tool = 'zz_it_ext'`, admin).Scan(&extRef, &extRes))
	if extRef != "connection:x" || extRes != "" {
		t.Errorf("extern im Protokoll: %q %q", extRef, extRes)
	}

	// Anlegen über die Seite mit Art „lesen und schreiben“.
	t.Chdir("../..")
	form := url.Values{"name": {"Schreiber"}, "days": {"30"}, "scope": {"write"}}
	req := httptest.NewRequest("POST", "/mcp-zugang", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	rec := httptest.NewRecorder()
	h.MCPTokenCreateWeb(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "lesen und schreiben") {
		t.Fatalf("Anlegen: %d", rec.Code)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_tokens WHERE user_id = $1::uuid AND name = 'Schreiber' AND scope = 'write'`, admin).Scan(&n))
	if n != 1 {
		t.Errorf("Art nicht gespeichert: %d", n)
	}
}

// Codex Runde 2 (0.82.94): Migration 239 – eine Vorlage gehört zu ihrer Abteilung. Wird die
// Abteilung gelöscht, geht die Vorlage mit, statt für alle sichtbar zu werden (NULL).
// Und eine request_id ist je Person und Werkzeug eindeutig, auch nach einem Fehlschlag.
func TestMCPMigration239Integration(t *testing.T) {
	e := newATEnv(t)
	dept := e.id(`INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, "zz-mcp-vorlage "+e.sfx)
	tpl := e.id(`INSERT INTO sync_templates (name, department_id, payload) VALUES ($1, $2::uuid, '{}'::jsonb) RETURNING id::text`, "zz-mcp-tpl "+e.sfx, dept)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM sync_templates WHERE id = $1::uuid`, tpl)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM departments WHERE id = $1::uuid`, dept)
	})
	e.exec(`DELETE FROM departments WHERE id = $1::uuid`, dept)
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM sync_templates WHERE id = $1::uuid`, tpl).Scan(&n))
	if n != 0 {
		t.Error("Vorlage der gelöschten Abteilung ist noch da (und wäre für alle sichtbar)")
	}

	user := e.user("mcp-m239", "admin", false)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, user)
	})
	rid := "m239-" + e.sfx
	e.exec(`INSERT INTO mcp_calls (user_id, tool, request_id, ok, error) VALUES ($1::uuid, 'zz_m239', $2, false, 'x')`, user, rid)
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO mcp_calls (user_id, tool, request_id) VALUES ($1::uuid, 'zz_m239', $2)`, user, rid); err == nil {
		t.Error("request_id nach Fehlschlag ein zweites Mal angenommen")
	}
}
