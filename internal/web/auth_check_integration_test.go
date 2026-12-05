//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
	"pdh/internal/ha"
)

// authDBHandler: Handler mit Datenbank und echtem Benutzerdienst.
func authDBHandler(e *atEnv) *Handler {
	h := newCardHandler(e)
	h.jwtSecret = "test-geheim"
	return h
}

// authAccount legt ein Konto mit bekanntem Passwort an und räumt die Zähler der Bremse mit auf.
func authAccount(e *atEnv, name, role, pw string, system bool) (uid, login string) {
	e.t.Helper()
	uid = e.user(name, role, system)
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2, first_name = $3, last_name = 'Brems' WHERE id = $1::uuid`, uid, string(hash), "ZZ"+name+e.sfx)
	login = name + e.sfx
	clean := func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM auth_throttle WHERE key LIKE 'konto:%:'||$1 OR key LIKE 'konto:%:n:zz%'||$2 OR key LIKE 'absender:203.0.113.%' OR key LIKE 'absender:192.0.2.%' OR key LIKE 'absender:10.10.20.%'`, uid, e.sfx)
	}
	clean()
	e.t.Cleanup(clean)
	return uid, login
}

func authCountMessages(e *atEnv, adminID, needle string) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM chat_messages m
		JOIN chat_members cm ON cm.conversation_id = m.conversation_id AND cm.user_id = $1::uuid
		WHERE m.user_id = $2::uuid AND m.body LIKE '%'||$3||'%'`, adminID, pdhSystemUserID, needle).Scan(&n))
	return n
}

func authCleanChat(e *atEnv, adminID string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM chat_messages WHERE conversation_id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, adminID)
		_, _ = e.pool.Exec(bg, `DELETE FROM chat_members WHERE conversation_id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, adminID)
		_, _ = e.pool.Exec(bg, `DELETE FROM chat_conversations WHERE id NOT IN (SELECT conversation_id FROM chat_members)`)
	})
}

func TestCheckPasswordBrakeDB(t *testing.T) {
	e := newATEnv(t)
	h := authDBHandler(e)
	admin := e.user("brAdm", "admin", false)
	authCleanChat(e, admin)
	uid, login := authAccount(e, "zz-brems", "user", "richtig", false)
	_ = uid

	out := authOutcome{}
	for i := 1; i <= 5; i++ {
		out = h.checkPassword(outsideReq("203.0.113.7"), login, "falsch", "passwort")
		if out.OK || out.Msg != msgAuthBad {
			t.Fatalf("Versuch %d: %+v", i, out)
		}
	}
	out = h.checkPassword(outsideReq("203.0.113.7"), login, "richtig", "passwort")
	if out.OK || out.Wait <= 0 || !strings.HasPrefix(out.Msg, "Zu viele Fehlversuche") {
		t.Fatalf("6. Versuch mit richtigem Passwort: %+v", out)
	}
	wait := out.Msg
	// derselbe Benutzer von innen: frei (Zonen getrennt)
	in := h.checkPassword(insideReq("10.10.20.5"), login, "richtig", "passwort")
	if !in.OK || in.User == nil || in.User.ID != uid {
		t.Fatalf("innen: %+v", in)
	}
	// E-Mail und Benutzername zählen in denselben Zähler (Konto, nicht Eingabe). Die Suche ist
	// genau: Eine Schreibweise in Großschrift findet kein Konto, kann sich also nicht anmelden.
	if o := h.checkPassword(outsideReq("203.0.113.8"), login+"@x", "richtig", "passwort"); o.OK || !strings.HasPrefix(o.Msg, "Zu viele Fehlversuche") {
		t.Errorf("E-Mail: %+v", o)
	}
	if o := h.checkPassword(outsideReq("203.0.113.8"), strings.ToUpper(login), "richtig", "passwort"); o.OK {
		t.Errorf("Großschrift darf kein Konto finden: %+v", o)
	}
	// unbekanntes Konto: gleicher Ablauf, gleicher Text
	var unk authOutcome
	for i := 0; i < 6; i++ {
		unk = h.checkPassword(outsideReq("203.0.113.9"), "zz-gibtsnicht"+e.sfx, "falsch", "passwort")
	}
	if unk.Msg != wait {
		t.Errorf("unbekanntes Konto %q, bekanntes %q", unk.Msg, wait)
	}
	// Reset durch richtige Anmeldung von innen: Zähler innen 0
	for i := 0; i < 2; i++ {
		h.checkPassword(insideReq("10.10.20.5"), login, "falsch", "passwort")
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM auth_throttle WHERE key = $1`, accountKey("innen", uid, "")).Scan(&n))
	if n != 1 {
		t.Fatalf("Zähler innen fehlt (%d)", n)
	}
	if o := h.checkPassword(insideReq("10.10.20.5"), login, "richtig", "passwort"); !o.OK {
		t.Fatalf("innen nach Fehlversuchen: %+v", o)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM auth_throttle WHERE key = $1`, accountKey("innen", uid, "")).Scan(&n))
	if n != 0 {
		t.Errorf("Zähler innen nach der Anmeldung: %d Zeilen", n)
	}
	// genau eine Systemnachricht an die Administratoren für das Konto
	if got := authCountMessages(e, admin, "ZZzz-brems"+e.sfx); got != 1 {
		t.Errorf("Nachrichten an den Administrator: %d, erwartet genau 1", got)
	}
}

func TestLoginPathsUseBrake(t *testing.T) {
	e := newATEnv(t)
	h := authDBHandler(e)
	h.tmpl = loadTestTemplates(t)
	terminalTemplatePath = "../../web/templates/terminal.gohtml"
	cardFailLimit = newFailLimiter(10, time.Minute)
	t.Cleanup(func() { cardFailLimit = newFailLimiter(10, time.Minute) })
	uid, login := authAccount(e, "zz-gebremst", "admin", "richtig", false)
	sysUID := e.user("zz-gsys", "user", true)
	hashBefore := e.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, uid)

	// 5 Fehlversuche von außen: das Konto ist gesperrt, auch für das richtige Passwort
	for i := 0; i < 5; i++ {
		if o := h.checkPassword(outsideReq("203.0.113.7"), login, "falsch", "passwort"); o.OK {
			t.Fatal("Vorbereitung")
		}
	}
	hasToken := func(rec *httptest.ResponseRecorder) bool {
		for _, c := range rec.Result().Cookies() {
			if c.Name == "pdh_token" && c.Value != "" {
				return true
			}
		}
		return false
	}
	form := func(path string, vals url.Values) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		return r
	}
	creds := url.Values{"email": {login}, "password": {"richtig"}}

	t.Run("login", func(t *testing.T) {
		t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
		rec := httptest.NewRecorder()
		h.LoginPost(rec, form("/login", creds))
		if hasToken(rec) || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Zu viele Fehlversuche") {
			t.Fatalf("%d %q", rec.Code, rec.Body.String())
		}
	})
	t.Run("wartung", func(t *testing.T) {
		t.Chdir("../..")
		rec := httptest.NewRecorder()
		h.maintLoginPost(rec, form("/wartung/anmelden", creds), ha.UpdateView{})
		if hasToken(rec) || !strings.Contains(rec.Body.String(), "Zu viele Fehlversuche") {
			t.Fatalf("%d %q", rec.Code, rec.Body.String())
		}
	})
	t.Run("override", func(t *testing.T) {
		r := form("/override-login", creds)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "systemsitzung"})
		sys, err := h.userByID(e.ctx, sysUID)
		e.must(err)
		r = withUser(r, sys)
		rec := httptest.NewRecorder()
		h.OverrideLoginWeb(rec, r)
		if hasToken(rec) || rec.Header().Get("Location") != "/?override_error=gebremst" {
			t.Fatalf("%d %q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("api", func(t *testing.T) {
		uh := users.NewHandler(h.users, nil)
		uh.LoginCheck = h.apiLoginCheck
		body, _ := json.Marshal(map[string]string{"email": login, "password": "richtig"})
		r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(string(body)))
		r.RemoteAddr = "127.0.0.1:5000"
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		rec := httptest.NewRecorder()
		uh.Login(rec, r)
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || strings.Contains(rec.Body.String(), `"token"`) {
			t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body.String())
		}
	})
	t.Run("terminal", func(t *testing.T) {
		term := e.user("zz-gterm", "user", true)
		t.Cleanup(func() { e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term) })
		e.must(h.saveTerminalLoginSettings(e.ctx, term, terminalLoginSettings{ManualLogin: loginPassword, PasswordButton: true}))
		b, _ := json.Marshal(map[string]string{"kind": "password", "user": login, "password": "richtig"})
		rec := cardHTTP(e, h, term, "/terminal/login", string(b))
		if rec.Code != http.StatusTooManyRequests || cardRows(e, term) != 0 {
			t.Fatalf("%d %s (Sitzungen: %d)", rec.Code, rec.Body.String(), cardRows(e, term))
		}
	})
	t.Run("mein-konto", func(t *testing.T) {
		u, err := h.userByID(e.ctx, uid)
		e.must(err)
		r := form("/users/me/password", url.Values{"current": {"richtig"}, "password": {"Neu-Passwort-2026!x"}, "password2": {"Neu-Passwort-2026!x"}})
		r = withUser(r, u)
		rec := httptest.NewRecorder()
		h.AccountPasswordWeb(rec, r)
		if !strings.Contains(rec.Body.String(), "Zu viele Fehlversuche") {
			t.Fatalf("%d %q", rec.Code, rec.Body.String())
		}
		if after := e.id(`SELECT password_hash FROM users WHERE id = $1::uuid`, uid); after != hashBefore {
			t.Error("Passwort wurde trotz Sperre geändert")
		}
	})
}
