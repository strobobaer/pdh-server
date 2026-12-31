//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'WarpTermDB' ./internal/web/

func TestWarpTermDBMigration(t *testing.T) {
	e := newATEnv(t)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	for range 2 {
		for _, f := range []string{"730_warp_terminals", "731_warp_right_label"} {
			sql, err := os.ReadFile("../../migrations/" + f + ".up.sql")
			e.must(err)
			_, err = tx.Exec(e.ctx, string(sql))
			e.must(err)
		}
	}
	if got := e.id(`SELECT label FROM permissions WHERE key = 'system.warp'`); !strings.Contains(got, "Terminals") {
		t.Errorf("Recht heißt %q", got)
	}
}

type termDB struct {
	*termLab
	e     *atEnv
	admin *users.User
}

// newTermDB: das nachgestellte Cloudflare, aber mit echter Tabelle warp_terminals.
func newTermDB(t *testing.T) *termDB {
	l := newTermLab(t) // vor loadEnv: Das wechselt den Ordner
	e, h := loadEnv(t)
	l.h.db, l.h.rbac = e.pool, h.rbac
	l.h.users = users.NewService(users.NewRepository(e.pool), "test-geheim", 1)
	l.h.warpTerms.rows = nil
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM warp_terminals`)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key IN ($1, $2)`, keyAuthCardsTailnetOnly, keyAuthCardsCFTerminals)
	}
	clean()
	t.Cleanup(clean)
	return &termDB{termLab: l, e: e, admin: &users.User{ID: e.user("zterm", "admin", false), Role: "admin", Active: true}}
}

// device: ein gekoppeltes Terminal mit Geheimnis.
func (d *termDB) device(name, secret string) string {
	u := d.e.user(name, "viewer", true)
	return d.e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, $2, $3) RETURNING id::text`, u, name, hashDeviceSecret(secret))
}

func (d *termDB) give(t *testing.T, dev string) error {
	t.Helper()
	return d.h.warpTerm().warpTermGive(context.Background(), d.admin.ID, dev, func() error { return nil })
}

func (d *termDB) row(t *testing.T, dev string) warpTermRow {
	t.Helper()
	rows, err := d.h.warpTermRows(context.Background())
	d.e.must(err)
	i := slices.IndexFunc(rows, func(r warpTermRow) bool { return r.Device == dev && r.Blocked.IsZero() })
	if i < 0 {
		return warpTermRow{}
	}
	return rows[i]
}

// api: POST /api/terminal/v1/cloudflare aus dem Haus über https.
func (d *termDB) api(secret, body string, change func(r *http.Request)) (int, map[string]any) {
	r := httptest.NewRequest("POST", "https://pdh.firma.de/api/terminal/v1/cloudflare", strings.NewReader(body))
	r.RemoteAddr = "192.168.1.30:4000"
	r.Header.Set("Authorization", "Bearer "+secret)
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	d.h.TerminalCloudflareAPI(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (d *termDB) keep(now time.Time) {
	d.h.warpTerms.sweep.Store(0)
	d.h.warpTerm().warpTermOnce(context.Background(), now)
	d.twait()
}

func TestWarpTermDBGiveFetchBlock(t *testing.T) {
	d := newTermDB(t)
	a, b := d.device("zta", "geheim-a"), d.device("ztb", "geheim-b")
	d.e.must(d.give(t, a))
	r := d.row(t, a)
	if !r.OK(time.Now()) || !r.Waiting || time.Until(r.Expires) > warpTokenLife {
		t.Fatalf("Zeile %+v", r)
	}
	if err := d.give(t, a); err == nil {
		t.Error("zweiter Zugang für dasselbe Terminal")
	}
	if n := d.e.count(`SELECT count(*) FROM warp_terminals WHERE secret_enc LIKE '%geheim%'`); n != 0 {
		t.Error("Geheimnis unverschlüsselt gespeichert")
	}

	// Abholen: nur verschlüsselt, nur mit eigenem Geheimnis, nie über den gewöhnlichen Namen.
	visit := func(v warpVisit) func(r *http.Request) {
		return func(r *http.Request) { *r = *r.WithContext(context.WithValue(r.Context(), warpCtxKey{}, v)) }
	}
	for name, change := range map[string]func(r *http.Request){
		"ohne https": func(r *http.Request) { r.TLS = nil },
		"über Cloudflare": func(r *http.Request) {
			r.RemoteAddr = "127.0.0.1:1"
			r.Header.Set("Cf-Connecting-Ip", "203.0.113.9")
		},
		"von außen":         func(r *http.Request) { r.RemoteAddr = "203.0.113.9:1" },
		"Zugang für Person": visit(warpVisit{Host: "intern.firma.de"}),
		"fremder Token":     visit(warpVisit{Host: "terminal.firma.de", Device: b}),
	} {
		if code, out := d.api("geheim-a", "", change); code != http.StatusForbidden || out["client_secret"] != nil {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if code, _ := d.api("falsch", "", nil); code != http.StatusUnauthorized {
		t.Error("falsches Geheimnis:", code)
	}
	if code, _ := d.api("geheim-b", "", nil); code != http.StatusNotFound {
		t.Error("Terminal ohne Zugang:", code)
	}
	if code, _ := d.api("geheim-a", `{"confirmed":1}`, nil); code != http.StatusConflict {
		t.Error("bestätigt, ohne abzuholen:", code)
	}
	code, out := d.api("geheim-a", "", nil)
	secret, _ := out["client_secret"].(string)
	if code != 200 || out["client_id"] != r.Client || secret != d.f.secrets[r.TokenID] {
		t.Fatalf("abholen: %d %v", code, out)
	}
	if code, again := d.api("geheim-a", "{}", nil); code != 200 || again["client_secret"] != secret { // Antwort verloren: noch einmal
		t.Error("zweites Abholen")
	}
	if code, _ := d.api("geheim-a", `{"confirmed":2}`, nil); code != http.StatusConflict {
		t.Error("falsche Version bestätigt")
	}
	if code, out := d.api("geheim-a", `{"confirmed":1}`, nil); code != 200 || out["state"] != "fertig" || out["client_secret"] != nil {
		t.Errorf("bestätigen: %d %v", code, out)
	}
	if n := d.e.count(`SELECT count(*) FROM warp_terminals WHERE secret_enc <> ''`); n != 0 {
		t.Error("Geheimnis nach der Bestätigung noch da")
	}

	// Offen: Sperren nimmt den Token aus der Regel und löscht ihn; das andere Terminal bleibt.
	d.e.must(d.give(t, b))
	d.e.must(d.topen(t))
	tokB := d.row(t, b).TokenID
	d.e.must(d.h.warpTerm().warpTermBlock(context.Background(), r.ID))
	d.keep(time.Now())
	if got := d.ruleTokens(); !slices.Equal(got, []string{tokB}) || len(d.f.tokens) != 1 || !d.tnow().Open() {
		t.Errorf("nach dem Sperren: Regel %v, Token %+v", got, d.f.tokens)
	}
	if n := d.e.count(`SELECT count(*) FROM warp_terminals`); n != 1 {
		t.Errorf("%d Zeilen", n)
	}
	// Entkoppeln des letzten Terminals schließt den Zugang.
	d.e.exec(`UPDATE terminal_devices SET revoked_at = NOW() WHERE id = $1::uuid`, b)
	d.h.warpTermForget()
	if v := d.h.warpTerm().warpGateNow(context.Background()); len(v.Terms) != 0 {
		t.Error("entkoppeltes Terminal kommt noch herein")
	}
	d.keep(time.Now())
	d.keep(time.Now().Add(2 * warpTokenRetry))
	// Die Regel bleibt nach dem Schließen als Schutz stehen; bis zum Freigeben hält Cloudflare den Token fest.
	if d.tnow().Active() || d.e.count(`SELECT count(*) FROM warp_terminals WHERE err = $1`, warpTermKept) != 1 {
		t.Errorf("nach dem Entkoppeln: %+v", d.tnow())
	}
	d.e.must(d.h.warpTerm().warpRelease(context.Background(), func() error { return nil }))
	d.keep(time.Now().Add(4 * warpTokenRetry))
	if len(d.f.tokens) != 0 || d.e.count(`SELECT count(*) FROM warp_terminals`) != 0 {
		t.Errorf("Rest: %+v %+v", d.tnow(), d.f.tokens)
	}
}

func TestWarpTermDBGiveFails(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztf", "geheim-f")
	if err := d.h.warpTerm().warpTermGive(context.Background(), d.admin.ID, a, func() error { return errWarpBusy }); err == nil || len(d.f.tokens) != 0 {
		t.Error("ohne Bestätigung angelegt")
	}
	d.f.fail["POST token"] = true
	if err := d.give(t, a); err == nil || d.row(t, a).ID != "" {
		t.Error("gescheitertes Anlegen gilt")
	}
	d.f.fail["POST token"] = false
	d.e.must(d.give(t, a)) // sofort noch einmal möglich
	d.keep(time.Now().Add(time.Hour))
	if n := d.e.count(`SELECT count(*) FROM warp_terminals`); n != 1 || len(d.f.tokens) != 1 {
		t.Errorf("%d Zeilen, %d Token", n, len(d.f.tokens))
	}
	// Umbenannter Token gehört nicht mehr eindeutig dem PDH: melden, nicht löschen.
	d.f.tokens[0].Name = "anders"
	d.e.must(d.h.warpTerm().warpTermBlock(context.Background(), d.row(t, a).ID))
	if len(d.f.tokens) != 1 || d.e.count(`SELECT count(*) FROM warp_terminals WHERE err <> ''`) != 1 {
		t.Error("fremden Token gelöscht oder nicht gemeldet")
	}
}

func TestWarpTermDBRenew(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztr", "geheim-r")
	d.e.must(d.give(t, a))
	now := time.Now()
	young := func() {
		d.e.exec(`UPDATE warp_terminals SET expires_at = NOW() + interval '40 days', seen_at = NOW(), tried_at = NULL`)
	}
	young()
	d.keep(now) // noch nicht abgeholt: nie erneuern
	if r := d.row(t, a); r.Version != 1 || len(d.f.oldUntil) != 0 {
		t.Fatalf("vor der Bestätigung erneuert: %+v", r)
	}
	_, _ = d.api("geheim-r", "", nil)
	_, _ = d.api("geheim-r", `{"confirmed":1}`, nil)
	d.e.exec(`UPDATE warp_terminals SET seen_at = NOW() - interval '40 days'`)
	d.keep(now)
	if r := d.row(t, a); r.Version != 1 {
		t.Error("lange abwesendes Terminal erneuert")
	}
	young()
	d.keep(now)
	r := d.row(t, a)
	old, _ := time.Parse(time.RFC3339, d.f.oldUntil[r.TokenID])
	if r.Version != 2 || !r.Waiting || !r.Rotating.IsZero() || r.Expires.Sub(now) < 80*24*time.Hour || old.Sub(now) > 30*24*time.Hour || old.Sub(now) < 29*24*time.Hour {
		t.Fatalf("nach dem Erneuern: %+v, alt bis %v", r, old)
	}
	if !r.OK(now) || !r.Ends().Before(now.Add(31*24*time.Hour)) {
		t.Error("während des Übergangs")
	}
	if code, out := d.api("geheim-r", "", nil); code != 200 || out["version"] != float64(2) || out["client_secret"] != d.f.secrets[r.TokenID] {
		t.Errorf("neues Geheimnis: %d %v", code, out)
	}
	if code, _ := d.api("geheim-r", `{"confirmed":1}`, nil); code != http.StatusConflict {
		t.Error("alte Version bestätigt")
	}
	_, _ = d.api("geheim-r", `{"confirmed":2}`, nil)

	// Unklarer Ausgang: nicht blind wiederholen, einmal melden.
	young()
	d.f.fail["rotate token"] = true
	d.keep(now)
	r = d.row(t, a)
	if r.Rotating.IsZero() || r.Err != warpTermUnsure || !strings.Contains(d.say(), "blieb unklar") {
		t.Fatalf("unklar: %+v", r)
	}
	d.f.fail["rotate token"] = false
	d.keep(now.Add(3 * time.Hour))
	if r := d.row(t, a); r.Version != 2 {
		t.Error("nach unklarem Ausgang noch einmal erneuert")
	}
	if w, _ := d.h.warpTerms.due.Load().(string); w != warpTermErrText {
		t.Errorf("Statusleiste %q", w)
	}
}

func TestWarpTermDBWarnAndLost(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztw", "geheim-w")
	d.e.must(d.give(t, a))
	d.e.exec(`UPDATE warp_terminals SET expires_at = NOW() + interval '20 days'`)
	d.keep(time.Now())
	d.keep(time.Now())
	if n := strings.Count(d.say(), "läuft in 19 Tagen ab"); n != 1 {
		t.Errorf("%d Warnungen: %s", n, d.say())
	}
	if w, _ := d.h.warpTerms.due.Load().(string); w != warpTermDueText {
		t.Errorf("Statusleiste %q", w)
	}
	off := false
	d.f.tokens[0].Enabled = &off
	d.keep(time.Now())
	if r := d.row(t, a); !r.Off || r.OK(time.Now()) {
		t.Error("bei Cloudflare abgeschalteter Token gilt noch")
	}
	d.f.tokens[0].Enabled = nil
	leaked := time.Now()
	d.f.tokens[0].LeakedAt = &leaked
	d.keep(time.Now())
	if d.row(t, a).ID != "" || !strings.Contains(d.say(), warpTermLeaked) || len(d.f.tokens) != 0 {
		t.Errorf("öffentlich gewordenes Geheimnis: %s", d.say())
	}
	d.e.must(d.give(t, a))
	d.f.tokens = nil
	d.keep(time.Now())
	if d.row(t, a).ID != "" || !strings.Contains(d.say(), warpTermLost) {
		t.Error("gelöschter Token gilt noch")
	}
	// Gescheiterte Abfrage sperrt nichts.
	d.e.must(d.give(t, a))
	d.f.fail["GET tokens"] = true
	d.keep(time.Now())
	if !d.row(t, a).OK(time.Now()) {
		t.Error("Lesefehler sperrt das Terminal")
	}
}

func TestWarpTermDBCards(t *testing.T) {
	d := newTermDB(t)
	d.h.osAllHook = func(*http.Request, string) bool { return true }
	a := d.device("ztc", "geheim-c")
	d.e.must(d.give(t, a))
	mode := func(v string) string {
		r := httptest.NewRequest("POST", "/admin/network/card-mode", strings.NewReader(url.Values{"on": {v}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		d.h.NetworkCardModeWeb(w, withUser(r, d.admin))
		return w.Header().Get("Location")
	}
	cfg := func() authNetConfig { d.h.forgetAuthNets(); return d.h.authNets(context.Background()) }
	if loc := mode("2"); !strings.Contains(loc, "e=card-none-cf") || cfg().TailnetOnly {
		t.Errorf("ohne Besuch freigegeben: %s", loc)
	}
	d.e.must(d.topen(t))
	visit := func(dev string) *http.Request {
		r := httptest.NewRequest("GET", "/api/terminal/v1/device", nil)
		r.Header.Set("Authorization", "Bearer geheim-c")
		return r.WithContext(context.WithValue(r.Context(), warpCtxKey{}, warpVisit{Host: "terminal.firma.de", Device: dev}))
	}
	w := httptest.NewRecorder()
	d.h.TerminalDeviceAPI(w, visit(a))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"cloudflare"`) || strings.Contains(w.Body.String(), "secret") || d.row(t, a).Seen.IsZero() {
		t.Errorf("Statusabfrage: %d %s", w.Code, w.Body.String())
	}
	if loc := mode("2"); !strings.Contains(loc, "n=card-cf") || !cfg().CFTerminals {
		t.Errorf("Freigabe: %s", loc)
	}
	b := d.device("ztd", "geheim-d")
	w = httptest.NewRecorder()
	d.h.TerminalDeviceAPI(w, visit(b))
	if w.Code != http.StatusForbidden || !strings.Contains(d.say(), "🚨") {
		t.Errorf("vertauscht: %d %s", w.Code, d.say())
	}
	if loc := mode("1"); !strings.Contains(loc, "n=card-on") || cfg().CFTerminals || !cfg().TailnetOnly {
		t.Errorf("zurück auf Nur Tailnet: %s", loc)
	}
	if mode("0"); cfg().TailnetOnly || cfg().CFTerminals {
		t.Error("aus")
	}
	has := func(ps []warpPick, id string) bool {
		return slices.ContainsFunc(ps, func(p warpPick) bool { return p.ID == id })
	}
	if picks, err := d.h.warpTermPick(context.Background()); err != nil || !has(picks, b) || has(picks, a) {
		t.Errorf("Auswahl %+v %v", picks, err)
	}
}
