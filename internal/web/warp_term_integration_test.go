//go:build integration

package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'WarpTermDB' ./internal/web/

func TestWarpTermDBMigration(t *testing.T) {
	e := newATEnv(t)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	for range 2 {
		for _, f := range []string{"730_warp_terminals", "731_warp_right_label", "732_terminal_route_cloudflare"} {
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
	// Umbenannter Token gehört nicht mehr eindeutig dem PDH: melden, nicht löschen, nicht erneuern.
	id := d.row(t, a).ID
	d.e.exec(`UPDATE warp_terminals SET expires_at = NOW() + interval '40 days', secret_enc = '', confirmed_at = NOW(), seen_at = NOW()`)
	d.f.tokens[0].Name = "anders"
	d.f.calls = nil
	d.keep(time.Now())
	if r := d.row(t, a); r.Err != warpTermNotOurs || r.Version != 1 || len(d.f.calls) != 0 {
		t.Errorf("umbenannten Token angefasst: %+v %v", r, d.f.calls)
	}
	d.e.must(d.h.warpTerm().warpTermBlock(context.Background(), id))
	if len(d.f.tokens) != 1 || d.e.count(`SELECT count(*) FROM warp_terminals WHERE err = $1`, warpTermRenamed) != 1 {
		t.Error("fremden Token gelöscht oder nicht gemeldet")
	}
	d.e.must(d.h.warpTerm().warpTermUnlist(context.Background(), id))
	if len(d.f.tokens) != 1 || d.e.count(`SELECT count(*) FROM warp_terminals`) != 0 {
		t.Error("aus der Liste nehmen")
	}

	// Unterbrochenes Anlegen ohne gemerkte Kennung: nur nennen, was unter dem Namen dort steht.
	lost := func() string {
		return d.e.id(`INSERT INTO warp_terminals (device_id, device_name, account, token_name, given_by, expires_at, blocked_at)
			VALUES ($1::uuid, 'x', 'acc1', 'anders', $2::uuid, NOW() + interval '90 days', NOW() - interval '1 hour') RETURNING id::text`, a, d.admin.ID)
	}
	id = lost()
	d.keep(time.Now())
	if len(d.f.tokens) != 1 || d.e.count(`SELECT count(*) FROM warp_terminals WHERE err = $1`, warpTermFound) != 1 {
		t.Error("Fund ohne Kennung gelöscht oder nicht genannt")
	}
	d.f.tokens = nil
	d.keep(time.Now())
	if d.e.count(`SELECT count(*) FROM warp_terminals`) != 0 {
		t.Error("Zeile ohne Token bleibt")
	}
	// Anderes Konto: nichts anfassen, von Hand aus der Liste.
	id = lost()
	d.e.exec(`UPDATE warp_terminals SET account = 'frueher', token_id = 'weg'`)
	d.keep(time.Now())
	d.e.must(d.h.warpTerm().warpTermUnlist(context.Background(), id))
	d.e.must(d.give(t, a))
	if err := d.h.warpTerm().warpTermUnlist(context.Background(), d.row(t, a).ID); err == nil {
		t.Error("gültigen Zugang aus der Liste genommen")
	}
	// Während des Anlegens gesperrt: Die Kennung ist gemerkt, der Lauf löscht den Token.
	d.f.tokens = nil
	d.e.exec(`UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = '', token_id = 'fort'`)
	d.keep(time.Now())
	d.f.hook = func(key string) {
		if key == "POST token" {
			d.e.exec(`UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = ''`)
		}
	}
	err := d.give(t, a)
	d.f.hook = nil
	if err == nil || len(d.f.tokens) != 1 || d.e.count(`SELECT count(*) FROM warp_terminals WHERE token_id <> '' AND secret_enc = ''`) != 1 {
		t.Errorf("während des Anlegens gesperrt: %v", err)
	}
	d.keep(time.Now().Add(2 * warpTokenRetry))
	if len(d.f.tokens) != 0 || d.e.count(`SELECT count(*) FROM warp_terminals`) != 0 {
		t.Error("halber Zugang nicht aufgeräumt")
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
	d.e.exec(`UPDATE warp_terminals SET seen_at = NOW() - interval '40 days', fetched_at = NOW() - interval '40 days'`)
	d.e.exec(`UPDATE terminal_devices SET last_seen_at = NOW() - interval '40 days' WHERE id = $1::uuid`, a)
	d.keep(now)
	if r := d.row(t, a); r.Version != 1 {
		t.Error("lange abwesendes Terminal erneuert")
	}
	// Im Haus da gewesen genügt. Für Karten zählt das nicht.
	d.e.exec(`UPDATE terminal_devices SET last_seen_at = NOW() WHERE id = $1::uuid`, a)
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
	// Ersetzen in einem Schritt: Scheitert das Anlegen, gilt der alte weiter.
	if err := d.h.warpTerm().warpTermReplace(context.Background(), "00000000-0000-7000-8000-0000000000ff", r.ID, func() error { return nil }); err == nil || d.row(t, a).ID != r.ID {
		t.Error("alter Zugang gesperrt, obwohl kein neuer angelegt ist")
	}
	if err := d.h.warpTerm().warpTermReplace(context.Background(), d.admin.ID, r.ID, func() error { return errWarpBusy }); err == nil || d.row(t, a).ID != r.ID {
		t.Error("ohne Bestätigung ersetzt")
	}
	d.e.must(d.h.warpTerm().warpTermReplace(context.Background(), d.admin.ID, r.ID, func() error { return nil }))
	if n := d.row(t, a); n.ID == r.ID || n.TokenID == r.TokenID || !n.Waiting || d.e.count(`SELECT count(*) FROM warp_terminals WHERE id = $1::uuid AND blocked_at IS NOT NULL`, r.ID) != 1 {
		t.Errorf("ersetzt: %+v", n)
	}
	d.keep(now.Add(5 * time.Hour))
	if len(d.f.tokens) != 1 || d.e.count(`SELECT count(*) FROM warp_terminals`) != 1 {
		t.Error("alter Token bleibt bei Cloudflare")
	}
}

// ready: abgeholt, bestätigt, bald zu erneuern.
func (d *termDB) ready() {
	d.e.exec(`UPDATE warp_terminals SET secret_enc = '', fetched_at = NOW(), confirmed_at = NOW(), seen_at = NOW(), rotating_at = NULL, err = '', tried_at = NULL,
		expires_at = NOW() + interval '40 days' WHERE blocked_at IS NULL`)
}

// Sperren während des Erneuerns: kein weiterer Schritt, kein neues Geheimnis, der Token wird aufgeräumt.
func TestWarpTermDBRenewBlocked(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztrb", "geheim-rb")
	for _, step := range []string{"refresh token", "rotate token"} {
		d.e.must(d.give(t, a))
		d.ready()
		d.f.calls = nil
		d.f.hook = func(key string) {
			if key == step {
				d.e.exec(`UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = '', err = '', tried_at = NULL`)
			}
		}
		_ = d.h.warpTerm().warpTermRenewNow(context.Background(), d.row(t, a).ID)
		d.f.hook = nil
		if d.e.count(`SELECT count(*) FROM warp_terminals WHERE secret_enc <> '' OR blocked_at IS NULL OR err <> '' OR version <> 1`) != 0 {
			t.Errorf("gesperrt während „%s“: Geheimnis gespeichert oder Sperre verändert", step)
		}
		if step == "refresh token" && slices.Contains(d.f.calls, "rotate token") {
			t.Error("nach der Sperre noch ein neues Geheimnis verlangt")
		}
		d.keep(time.Now())
		if len(d.f.tokens) != 0 || d.e.count(`SELECT count(*) FROM warp_terminals`) != 0 {
			t.Errorf("nach „%s“ nicht aufgeräumt", step)
		}
	}
	// Veralteter Stand: Die Vormerkung gilt nur für die gesehene Version.
	d.e.must(d.give(t, a))
	d.ready()
	r := d.row(t, a)
	d.e.exec(`UPDATE warp_terminals SET version = 5`)
	acc, err := d.h.warpAccess(context.Background())
	d.e.must(err)
	d.f.calls = nil
	if err := d.h.warpTerm().warpTermRenew(context.Background(), acc, r, time.Now()); err == nil || len(d.f.calls) != 0 {
		t.Errorf("mit altem Stand erneuert: %v %v", err, d.f.calls)
	}
	// Mittendrin abgebrochen (Neustart): einmal als unklar melden, nicht wiederholen.
	d.e.exec(`UPDATE warp_terminals SET rotating_at = NOW() - interval '20 minutes'`)
	d.keep(time.Now())
	d.keep(time.Now())
	if r := d.row(t, a); r.Err != warpTermUnsure || strings.Count(d.say(), "blieb unklar") != 1 || len(d.f.calls) != 0 {
		t.Errorf("abgebrochenes Erneuern: %+v %s", r, d.say())
	}
	// Behobener Fehler verschwindet sofort.
	d.ready()
	d.e.exec(`UPDATE warp_terminals SET err = 'gestört', tried_at = NOW(), expires_at = NOW() + interval '80 days'`)
	d.keep(time.Now())
	if r := d.row(t, a); r.Err != "" {
		t.Errorf("behobener Fehler steht noch da: %q", r.Err)
	}
	d.ready()
	d.e.exec(`UPDATE warp_terminals SET err = 'gestört', tried_at = NOW()`)
	d.e.must(d.h.warpTerm().warpCheckNow(context.Background()))
	if r := d.row(t, a); r.Err != "" || r.Version != 6 {
		t.Errorf("„Terminals prüfen“ wartet: %+v", r)
	}
}

// slowBody ruft beim Lesen etwas auf: zwischen der Prüfung der Kopplung und dem Abholen.
type slowBody struct {
	io.Reader
	do func()
}

func (b *slowBody) Read(p []byte) (int, error) {
	if b.do != nil {
		b.do()
		b.do = nil
	}
	return b.Reader.Read(p)
}

// Wer nach der Prüfung der Kopplung und vor dem Abholen entkoppelt, sperrt, löscht oder das Konto stilllegt, bekommt recht.
func TestWarpTermDBFetchAfterRevoke(t *testing.T) {
	d := newTermDB(t)
	for name, change := range map[string]func(dev string){
		"entkoppelt": func(dev string) { d.e.exec(`UPDATE terminal_devices SET revoked_at = NOW() WHERE id = $1::uuid`, dev) },
		"gesperrt": func(dev string) {
			d.e.must(d.h.warpTerm().warpTermMark(context.Background(), d.row(t, dev).ID, warpTermByHand))
		},
		"abgelaufen": func(dev string) {
			d.e.exec(`UPDATE warp_terminals SET expires_at = NOW() WHERE device_id = $1::uuid`, dev)
		},
		"Konto aus": func(dev string) {
			d.e.exec(`UPDATE users SET active = false WHERE id = (SELECT user_id FROM terminal_devices WHERE id = $1::uuid)`, dev)
		},
		"gelöscht": func(dev string) {
			tx, err := d.e.pool.Begin(context.Background())
			d.e.must(err)
			d.e.must(deleteTerminalDeviceTx(context.Background(), tx, dev))
			d.e.must(tx.Commit(context.Background()))
		},
		"abgeschaltet": func(dev string) { d.e.exec(`UPDATE warp_terminals SET cf_off = true WHERE device_id = $1::uuid`, dev) },
	} {
		dev := d.device("zt-"+name, "g-"+name)
		d.e.must(d.give(t, dev))
		do := func() { change(dev) } // beim ersten Lesen, danach bleibt es dabei
		for _, body := range []string{"{}", `{"confirmed":1}`} {
			code, out := d.api("g-"+name, "", func(r *http.Request) {
				r.Body = io.NopCloser(&slowBody{Reader: strings.NewReader(body), do: do})
			})
			do = nil
			if out["client_secret"] != nil || name != "abgeschaltet" && code == 200 {
				t.Errorf("%s, %s: %d %v", name, body, code, out)
			}
			if name == "abgeschaltet" && body == "{}" && out["state"] != "pausiert" {
				t.Errorf("abgeschaltet: %v", out)
			}
		}
	}
}

// Abholen und Entkoppeln schließen sich aus: Ist entkoppelt, gibt es kein Geheimnis mehr, und beide warten auf dieselbe Sperre.
func TestWarpTermDBFetchLocks(t *testing.T) {
	d := newTermDB(t)
	ctx := context.Background()
	dev := d.device("ztl", "geheim-l")
	d.e.must(d.give(t, dev))
	tx, err := d.e.pool.Begin(ctx)
	d.e.must(err)
	_, err = tx.Exec(ctx, `UPDATE terminal_devices SET revoked_at = NOW() WHERE id = $1::uuid`, dev)
	d.e.must(err)
	d.e.must(warpTermRevoke(ctx, tx, dev))
	type res struct {
		secret string
		err    error
	}
	got := make(chan res, 1)
	go func() {
		_, s, err := d.h.warpTermHand(ctx, dev, 0)
		got <- res{s, err}
	}()
	select {
	case r := <-got:
		t.Fatalf("Abholen wartet nicht auf das Entkoppeln: %v", r.err)
	case <-time.After(300 * time.Millisecond):
	}
	d.e.must(tx.Commit(ctx))
	if r := <-got; r.err == nil || r.secret != "" {
		t.Error("nach dem Entkoppeln noch ein Geheimnis")
	}
	if d.e.count(`SELECT count(*) FROM warp_terminals WHERE blocked_at IS NOT NULL AND secret_enc = '' AND why = $1`, warpTermGone) != 1 {
		t.Error("Zugang nicht mit dem Gerät gesperrt")
	}
	// Entkoppeln über die Oberfläche
	dev = d.device("ztl2", "geheim-l2")
	d.e.must(d.give(t, dev))
	uid := d.e.id(`SELECT user_id::text FROM terminal_devices WHERE id = $1::uuid`, dev)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", uid)
	rc.URLParams.Add("dev", dev)
	rc.URLParams.Add("device", dev)
	r := httptest.NewRequest("POST", "/admin/users/"+uid+"/terminal-devices/"+dev+"/revoke", nil)
	r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)), d.admin)
	w := httptest.NewRecorder()
	d.h.TerminalDeviceRevokeWeb(w, r)
	if d.e.count(`SELECT count(*) FROM warp_terminals WHERE device_id = $1::uuid AND blocked_at IS NOT NULL AND secret_enc = ''`, dev) != 1 {
		t.Errorf("Entkoppeln über die Seite: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// Jede Anfrage prüft den jetzigen Stand, auch wenn der Eingang seinen noch bis zu fünf Sekunden gemerkt hat.
func TestWarpTermDBCurrent(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztn", "geheim-n")
	d.e.must(d.give(t, a))
	d.e.must(d.topen(t))
	r, v := d.row(t, a), d.h.warpTerm().warpGateNow(context.Background())
	ok := func() bool { return d.h.warpTerm().warpTermCurrent(context.Background(), v, a, r.Client) }
	if !ok() || d.h.warpTerm().warpTermCurrent(context.Background(), v, a, "fremd") {
		t.Fatal("gültiger Zugang")
	}
	for name, sql := range map[string][2]string{
		"gesperrt":     {`UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = ''`, `UPDATE warp_terminals SET blocked_at = NULL`},
		"abgeschaltet": {`UPDATE warp_terminals SET cf_off = true`, `UPDATE warp_terminals SET cf_off = false`},
		"entkoppelt":   {`UPDATE terminal_devices SET revoked_at = NOW() WHERE name = 'ztn'`, `UPDATE terminal_devices SET revoked_at = NULL WHERE name = 'ztn'`},
	} {
		d.e.exec(sql[0])
		if ok() {
			t.Errorf("%s: gilt noch", name)
		}
		d.e.exec(sql[1])
		if !ok() {
			t.Errorf("nach %s: gilt nicht mehr", name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if d.h.warpTerm().warpTermCurrent(ctx, v, a, r.Client) {
		t.Error("nicht lesbar gilt als ja")
	}
}

// Eine Testkopie mit offenem Stand ändert bei Cloudflare nichts.
func TestWarpTermDBTestCopy(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztt", "geheim-t")
	d.e.must(d.give(t, a))
	d.e.must(d.open(t))
	d.e.must(d.topen(t))
	put := func(key string, c warpState) {
		raw, err := json.Marshal(c)
		d.e.must(err)
		d.e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, string(raw))
	}
	t.Cleanup(func() {
		_, _ = d.e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key IN ('warp.access', 'warp.terminals')`)
	})
	put("warp.access", d.now())
	put("warp.terminals", d.tnow())
	d.e.exec(`INSERT INTO warp_people (user_id, email) VALUES ($1::uuid, 'x@firma.de') ON CONFLICT DO NOTHING`, d.admin.ID)
	n := 0
	for _, q := range testCopyStatements { // nur diese: Der Rest beträfe die Daten anderer Tests
		if strings.Contains(q, "warp") {
			d.e.exec(q)
			n++
		}
	}
	d.h.warpStore, d.h.warpTerms.store, d.h.warpPeopleHook = nil, nil, nil // ab hier zählt die Datenbank
	d.h.warpGateForget()
	d.h.warpTermForget()
	d.f.calls = nil
	for _, l := range []*warpLane{d.h.warpDev(), d.h.warpTerm()} {
		if c, err := l.warpLoadE(context.Background()); err != nil || c.Active() || len(c.Kept) != 0 || c.Host != "" {
			t.Errorf("Stand blieb in der Kopie: %+v %v", c, err)
		}
		l.warpOnce(context.Background(), time.Now().Add(time.Hour))
	}
	d.h.warpTerms.sweep.Store(0)
	d.h.warpTerm().warpTermOnce(context.Background(), time.Now().Add(time.Hour))
	d.wait()
	d.twait()
	if n < 3 || len(d.f.calls) != 0 || len(d.f.tokens) != 1 || d.e.count(`SELECT (SELECT count(*) FROM warp_people) + (SELECT count(*) FROM warp_terminals)`) != 0 {
		t.Errorf("Testkopie: %d Anweisungen, Aufrufe %v", n, d.f.calls)
	}
}

func TestWarpTermDBWarnAndLost(t *testing.T) {
	d := newTermDB(t)
	a := d.device("ztw", "geheim-w")
	d.e.must(d.give(t, a))
	d.e.exec(`UPDATE warp_terminals SET expires_at = NOW() + interval '19 days 12 hours'`)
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
	d.keep(time.Now())
	if n := strings.Count(d.say(), warpTermSwitched); n != 1 {
		t.Errorf("abgeschaltet %d-mal gemeldet", n)
	}
	yes := func() error { return nil }
	again := func() error { return d.h.warpTerm().warpTermAgain(context.Background(), d.row(t, a).ID, yes) }
	if err := again(); err == nil {
		t.Error("freigegeben, obwohl bei Cloudflare noch abgeschaltet")
	}
	d.f.tokens[0].Enabled = nil
	d.keep(time.Now())
	if r := d.row(t, a); !r.Off {
		t.Error("von selbst wieder zugelassen")
	}
	if err := d.h.warpTerm().warpTermAgain(context.Background(), d.row(t, a).ID, func() error { return errWarpBusy }); err == nil {
		t.Error("ohne Bestätigung wieder freigegeben")
	}
	// Bei offenem Zugang erst nach Regel und Probe.
	b := d.device("ztw2", "geheim-w2")
	d.e.must(d.give(t, b))
	d.e.must(d.topen(t))
	tok := d.row(t, a).TokenID
	d.mu.Lock()
	d.out = func(int, warpState) warpOutside { return warpOutside{Err: "gestört"} }
	d.mu.Unlock()
	if err := again(); err == nil || !d.row(t, a).Off || slices.Contains(d.tnow().Proven, tok) {
		t.Errorf("trotz gescheiterter Probe freigegeben: %v", err)
	}
	d.mu.Lock()
	d.out = nil
	d.mu.Unlock()
	d.e.must(again())
	if d.row(t, a).Off || !slices.Contains(d.tnow().Proven, tok) || len(d.h.warpTerm().warpGateNow(context.Background()).Terms) != 2 {
		t.Errorf("wieder freigegeben: %+v %+v", d.row(t, a), d.tnow())
	}
	_ = d.h.warpTerm().warpCloseStart(context.Background(), "")
	d.twait()
	d.e.must(d.h.warpTerm().warpRelease(context.Background(), yes))
	d.e.must(d.h.warpTerm().warpTermBlock(context.Background(), d.row(t, b).ID))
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

// 401 über Cloudflare mit echter Tabelle: nach dem Sperren und nach dem Löschen des Terminals, nicht mit dem Geheimnis eines anderen
// gekoppelten Terminals und nicht, solange ein neuer Zugang gilt.
func TestWarpTermDBTellsBlocked(t *testing.T) {
	d := newTermDB(t)
	sign := warpSigner(t, d.warpLab)
	d.h.warpTerms.gate.client = d.h.warpGate.client
	a, b := d.device("zto", "geheim-o"), d.device("ztp", "geheim-p")
	d.e.must(d.give(t, a))
	d.e.must(d.give(t, b))
	d.e.must(d.topen(t))
	old := d.row(t, a)
	ask := func(client, secret string) int {
		r := termReq("GET", "/api/terminal/v1/device", sign("", func(c jwt.MapClaims) {
			delete(c, "email")
			c["aud"], c["sub"], c["common_name"] = []string{d.tnow().AUD}, "", client
		}))
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		d.h.WarpMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, r)
		return w.Code
	}
	want := func(name string, got, code int) {
		t.Helper()
		if got != code {
			t.Errorf("%s: %d statt %d", name, got, code)
		}
	}
	want("gültig", ask(old.Client, "geheim-o"), 204)
	// Unbekanntes Geheimnis bei gültigem Zugang: auch 401, aber ohne den Code der Sperre
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/terminal/v1/device", nil)
	r.Header.Set("Authorization", "Bearer unbekannt")
	d.h.TerminalDeviceAPI(w, r.WithContext(context.WithValue(r.Context(), warpCtxKey{}, warpVisit{Host: "terminal.firma.de", Device: a})))
	if w.Code != 401 || !strings.Contains(w.Body.String(), msgDeviceInvalid) || strings.Contains(w.Body.String(), "code") {
		t.Errorf("unbekanntes Geheimnis: %d %s", w.Code, w.Body)
	}
	d.e.exec(`UPDATE warp_terminals SET blocked_at = NOW(), secret_enc = '', why = '` + warpTermByHand + `' WHERE device_id = '` + a + `'`)
	d.h.warpTermForget()
	want("Zugang gesperrt, noch gekoppelt", ask(old.Client, "geheim-o"), 401)
	want("Geheimnis eines anderen Terminals", ask(old.Client, "geheim-p"), 403)
	d.e.exec(`INSERT INTO warp_terminals (device_id, device_name, account, token_name, expires_at) VALUES ('` + a + `', 'neu', 'acc1', 'zz-neu', NOW() + interval '1 day')`)
	want("neuer Zugang gilt", ask(old.Client, "geheim-o"), 403)
	d.e.exec(`UPDATE warp_terminals SET why = $1 WHERE client_id = $2`, warpTermExpired, old.Client)
	d.e.exec(`UPDATE warp_terminals SET blocked_at = NOW() WHERE token_name = 'zz-neu'`)
	want("abgelaufen und ersetzt, der neue ist auch weg", ask(old.Client, "geheim-o"), 403)
	d.e.exec(`UPDATE warp_terminals SET why = $1 WHERE client_id = $2`, warpTermGone, old.Client)
	d.e.exec(`DELETE FROM warp_terminals WHERE token_name = 'zz-neu'`)
	tx, err := d.e.pool.Begin(d.e.ctx)
	d.e.must(err)
	d.e.must(deleteTerminalDeviceTx(d.e.ctx, tx, a))
	d.e.must(tx.Commit(d.e.ctx))
	d.h.warpTermForget()
	want("Terminal gelöscht", ask(old.Client, "geheim-o"), 401)
	d.e.exec(`DELETE FROM warp_terminals WHERE blocked_at IS NOT NULL`)
	want("Zeile weggeräumt", ask(old.Client, "geheim-o"), 403)
}
