//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/middleware"
)

// Korrekturrunde nach der Schlussprüfung (Bildschirmschoner Weg 1): Integrationstests.

// saverFailRevocations: Schreiben in session_revocations scheitert für die Person uid (Trigger), bis zum Aufräumen.
func (e *atEnv) saverFailRevocations(uid string) (drop func()) {
	e.t.Helper()
	name := "pdh_test_rev_fail_" + regexp.MustCompile(`[^a-z0-9]`).ReplaceAllString(strings.ToLower(e.sfx), "")
	e.exec(`CREATE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $f$
		BEGIN
			IF NEW.user_id = '` + uid + `'::uuid THEN RAISE EXCEPTION 'Prüfung: Rückzug scheitert'; END IF;
			RETURN NEW;
		END $f$`)
	e.exec(`CREATE TRIGGER ` + name + ` BEFORE INSERT ON session_revocations FOR EACH ROW EXECUTE FUNCTION ` + name + `()`)
	done := false
	drop = func() {
		if done {
			return
		}
		done = true
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DROP TRIGGER IF EXISTS `+name+` ON session_revocations`)
		_, _ = e.pool.Exec(bg, `DROP FUNCTION IF EXISTS `+name+`()`)
	}
	e.t.Cleanup(drop)
	return drop
}

// F4 (N7, C-A1): Der Start gelingt nur mit gespeichertem Rückzug. Scheitert das Speichern, antwortet er 503 –
// ohne Cookies, ohne Ausweis, und das Token gilt weiter (auch nicht nur im Speicher dieses Servers zurückgezogen).
func TestSaverStartNeedsStoredRevocation(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssRevFail", "viewer", false)
	drop := e.saverFailRevocations(uid)
	tok := e.saverLogin(h, uid)
	for _, body := range []string{`{"gesperrt":true}`, `{"gesperrt":false}`} {
		w := httptest.NewRecorder()
		h.SaverStart(w, saverHTTP("POST", "/schoner/start", body, &http.Cookie{Name: "pdh_token", Value: tok}))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d %s, want 503", body, w.Code, w.Body)
		}
		if n := len(w.Result().Cookies()); n != 0 {
			t.Errorf("%s: %d Cookies gesetzt bzw. gelöscht", body, n)
		}
		if strings.Contains(w.Body.String(), "Prüfung") {
			t.Errorf("%s: Text der Datenbank in der Antwort: %s", body, w.Body)
		}
		if h.sessionUser(saverHTTP("GET", "/tickets", "", &http.Cookie{Name: "pdh_token", Value: tok})) == nil {
			t.Fatalf("%s: Sitzung nach gescheitertem Start nicht mehr gültig", body)
		}
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM session_revocations WHERE token_hash = $1`, tokenFingerprint(tok)).Scan(&n))
	if n != 0 {
		t.Fatalf("Rückzug trotzdem gespeichert: %d", n)
	}
	// Datenbank wieder in Ordnung: der nächste Versuch gelingt, der Rückzug steht in der Datenbank.
	drop()
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	if w.Code != http.StatusOK || cookieOf(w, "pdh_saver") == nil {
		t.Fatalf("Start danach: %d", w.Code)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM session_revocations WHERE token_hash = $1`, tokenFingerprint(tok)).Scan(&n))
	if n != 1 {
		t.Fatalf("Rückzug nicht gespeichert: %d", n)
	}
}

// F5 (C-A2): Ein Sperr-Ausweis wird nie durch einen ohne Sperre ersetzt. Zwei Fenster starten fast gleichzeitig
// (beide mit noch gültiger Sitzung): Was immer zuerst ankommt – am Ende gilt die Sperre.
func TestSaverStartNeverDropsLock(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssKeepLock", "viewer", false)
	start := func(body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.SaverStart(w, saverHTTP("POST", "/schoner/start", body, append([]*http.Cookie{{Name: "pdh_token", Value: e.saverLogin(h, uid)}}, cookies...)...))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		return w
	}
	locked := func(what string, w *httptest.ResponseRecorder, prev *http.Cookie) {
		t.Helper()
		if !strings.Contains(w.Body.String(), `"gesperrt":true`) {
			t.Errorf("%s: Antwort %s, want gesperrt", what, w.Body)
		}
		c := cookieOf(w, "pdh_saver")
		if c == nil {
			c = prev // Ausweis unverändert
		}
		if p, ok, _ := h.saverPassFrom(saverHTTP("GET", "/schoner", "", c)); !ok || p.LockUser != uid || !p.Locked(time.Now()) {
			t.Errorf("%s: Ausweis ohne Sperre: %+v", what, p)
		}
	}
	// erst sperren, dann (anderes Fenster, Sitzung noch gültig) abmelden
	w1 := start(`{"gesperrt":true}`)
	lockPass := cookieOf(w1, "pdh_saver")
	w2 := start(`{"gesperrt":false}`, lockPass)
	locked("sperren, dann abmelden", w2, lockPass)
	// erst abmelden, dann sperren
	w3 := start(`{"gesperrt":false}`)
	w4 := start(`{"gesperrt":true}`, cookieOf(w3, "pdh_saver"))
	locked("abmelden, dann sperren", w4, nil)
}

// F10 (N6): Nach dem Start des Schoners gilt das alte Token auch an der Schnittstelle nicht mehr (Bearer und Cookie)
// – an diesem Server und am anderen des Verbunds (eigener Speicher, Rückzug aus der Datenbank). Verdrahtet wie im
// Betrieb und wie die Abmelde-Tests (TestLogoutRevokesTokenForAPI).
func TestSaverStartRevokesTokenForAPI(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	h.terminalRoutes(chi.NewRouter()) // meldet die Prüfung bei middleware.Auth an
	e.setting("screensaver.on", "true")
	uid := e.user("ssApi", "viewer", false)
	tok := e.saverLogin(h, uid)
	call := func(srv *Handler, bearer bool) int {
		middleware.SetSessionRevokedCheck(func(r *http.Request, raw string) bool { return srv.sessionTokenRevoked(r.Context(), raw) })
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tickets/", nil)
		if bearer {
			req.Header.Set("Authorization", "Bearer "+tok)
		} else {
			req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		}
		rec := httptest.NewRecorder()
		middleware.Auth(h.jwtSecret)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })).ServeHTTP(rec, req)
		return rec.Code
	}
	other := e.saverH() // zweiter Server: eigener Speicher der Rückzüge
	t.Cleanup(func() { h.terminalRoutes(chi.NewRouter()) })
	for _, bearer := range []bool{true, false} {
		if c := call(h, bearer); c != http.StatusNoContent {
			t.Fatalf("Gegenprobe vor dem Start (bearer=%v): %d", bearer, c)
		}
	}
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	for name, srv := range map[string]*Handler{"dieser Server": h, "anderer Server": other} {
		for _, bearer := range []bool{true, false} {
			if c := call(srv, bearer); c != http.StatusUnauthorized {
				t.Errorf("%s, altes Token (bearer=%v) nach dem Start: %d, want 401", name, bearer, c)
			}
		}
	}
}

// F11 (N8, C-B2): Nach dem Speichern zählt der Stand der Datenbank, nicht der dieses Aufrufs. Speichern zwei Personen
// fast gleichzeitig, setzte der langsamere Aufruf sonst seinen älteren Stand in den Zwischenspeicher. Hier steht in
// der Datenbank – wie nach einem späteren zweiten Speichern – schon ein anderer Wert (saverReadFn).
func TestSaverSettingsSaveRereadsAfterCommit(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	saverSettingsCleanup(e)
	admin, _, _ := saverAdmins(e)
	later := parseSaverSettings(func(string) string { return "" })
	later.On, later.IdleMin = true, 33
	reads := 0
	h.saverReadFn = func(context.Context) (saverSettings, error) { reads++; return later, nil }
	if c, body := saverAdminPost(e, h, admin, h.SaverSettingsSave, "/admin/gestaltung/schoner", "", url.Values{"on": {"1"}, "idle_minutes": {"15"}}); c != http.StatusSeeOther && c != http.StatusOK {
		t.Fatalf("Speichern: HTTP %d %s", c, body)
	}
	if got := h.currentSaverSettings(e.ctx); got.IdleMin != 33 || reads != 1 {
		t.Fatalf("nach dem Speichern: Wartezeit %d (gelesen %d×), want 33 aus der Datenbank", got.IdleMin, reads)
	}
}

// F12 (N9, C-B3): Beim Umhängen eines Profils liest die Prüfung der Abteilung über dieselbe Transaktion – keine
// zweite Verbindung, solange die Zeile gesperrt ist. Mit nur einer Verbindung im Pool hinge sie sonst bis zur Frist.
func TestSaverProfileMoveSingleConnection(t *testing.T) {
	e := newATEnv(t)
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(one.Close)
	h := e.saverH()
	admin := e.user("ssMoveAdm", "admin", false)
	saverProfilesCleanup(e) // läuft vor dem Löschen der Person (Verlauf des Profils)
	e.warm()
	p, err := h.createSaverProfile(e.ctx, "Umhängen "+e.sfx, "", admin)
	e.must(err)
	d := e.dept("ssMoveDept")
	u, err := h.users.GetByID(e.ctx, admin)
	e.must(err)
	h.db = one // ab hier nur eine Verbindung (RBAC bleibt am großen Pool)
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	r := withUser(httptest.NewRequest("POST", "/admin/gestaltung/schoner/profil", nil).WithContext(ctx), u)
	if err := h.updateSaverProfileChecked(ctx, p.ID, p.Name, d, admin, h.saverDeptAllowed(r)); err != nil {
		t.Fatalf("Umhängen mit einer Verbindung: %v", err)
	}
	if got := e.id(`SELECT COALESCE(department_id::text, '') FROM screensaver_profiles WHERE id = $1::uuid`, p.ID); got != d {
		t.Fatalf("Abteilung %q, want %q", got, d)
	}
}
