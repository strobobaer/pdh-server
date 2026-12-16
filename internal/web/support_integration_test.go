//go:build integration

// Verwaltung → Support: Recht, Speichern der Anfrage, Stand des Versands und Grenze je Stunde.
// Es wird nie echte Post verschickt: SMTP wird über mailRawSMTPFn abgefangen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Support ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/pkg/config"
)

type supportEnv struct {
	*atEnv
	h     *Handler
	admin string
	mails []string // abgefangene Rohnachrichten
	fail  error
}

func newSupportEnv(t *testing.T) *supportEnv {
	t.Helper()
	e := &supportEnv{atEnv: newATEnv(t)}
	e.h = e.saverH()
	e.admin = e.user("supadm", "admin", false)
	e.warm()
	e.useMail(true)
	t.Chdir("../..")   // h.render lädt die Vorlagen relativ zum Projektordner
	t.Cleanup(func() { // nur die Zeilen dieses Tests, nie fremde Anfragen
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM support_requests WHERE created_by = $1::uuid`, e.admin)
	})
	if n := e.id(`SELECT count(*)::text FROM support_requests WHERE created_at > now() - interval '1 hour'`); n != "0" {
		t.Skip("fremde Anfragen der letzten Stunde in der Testdatenbank")
	}
	return e
}

func (e *supportEnv) useMail(on bool) {
	cfg := config.MailConfig{Transport: "smtp"}
	if on {
		cfg.Host, cfg.From = "smtp.invalid", "pdh@muster.example"
	}
	e.h.ConfigureMail(cfg)
	e.h.mailRawSMTPFn = func(_ string, _ []string, raw []byte) error {
		e.mails = append(e.mails, string(raw))
		return e.fail
	}
}

func (e *supportEnv) call(method, path string, form url.Values, fn http.HandlerFunc) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withUser(req, &users.User{ID: e.admin, Role: users.RoleAdmin, FirstName: "T", LastName: "U"})
	rec := httptest.NewRecorder()
	fn(rec, req)
	return rec
}

func (e *supportEnv) send() *httptest.ResponseRecorder {
	return e.call("POST", "/admin/support/anfrage", url.Values{"firma": {"Muster GmbH"}, "person": {"Erika Muster"},
		"email": {"erika@muster.example"}, "stufe": {"klein"}, "einfuehrung": {"1"}, "gelesen": {"1"}, "vpn": {"1"},
		"nachricht": {"Hallo"}}, e.h.SupportRequestWeb)
}

// last: Stand der jüngsten Anfrage.
func (e *supportEnv) last() (sent bool, msg string, count int) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT sent_at IS NOT NULL, error, COALESCE(active_users, -1)
		FROM support_requests ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&sent, &msg, &count))
	return
}

func (e *supportEnv) rows() int {
	e.t.Helper()
	n, err := strconv.Atoi(e.id(`SELECT count(*)::text FROM support_requests WHERE created_by = $1::uuid`, e.admin))
	e.must(err)
	return n
}

// result prüft die Weiterleitung nach dem Absenden und liefert die Adresse.
func (e *supportEnv) result(rec *httptest.ResponseRecorder, want string) string {
	e.t.Helper()
	loc := rec.Header().Get("Location")
	id := e.id(`SELECT id::text FROM support_requests ORDER BY created_at DESC, id DESC LIMIT 1`)
	if rec.Code != http.StatusSeeOther || loc != "/admin/support?ergebnis="+want+"&anfrage="+id {
		e.t.Fatalf("%d %s %s", rec.Code, loc, rec.Body.String())
	}
	return loc
}

func (e *supportEnv) page(path string) string {
	e.t.Helper()
	rec := e.call("GET", path, url.Values{}, e.h.SupportPage)
	if rec.Code != 200 {
		e.t.Fatalf("Seite %d", rec.Code)
	}
	return rec.Body.String()
}

// Nur die Rolle admin bekommt das Recht.
func TestSupportPermissionOnlyAdmin(t *testing.T) {
	e := newATEnv(t)
	roles := e.id(`SELECT COALESCE(string_agg(r.key, ',' ORDER BY r.key), '') FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id WHERE p.key = $1`, permSupport)
	if roles != "admin" {
		t.Fatalf("support.manage haben: %q", roles)
	}
}

// Gezählt werden aktive Personen, keine System-, Terminal- oder Bildschirmschoner-Konten.
func TestSupportUserCountDB(t *testing.T) {
	e := newSupportEnv(t)
	before, ok := e.h.supportUserCount(e.ctx)
	if !ok {
		t.Fatal("nicht lesbar")
	}
	e.user("supperson", "viewer", false)
	e.user("supsystem", "viewer", true)
	e.user("supterm", "terminal", false)
	off := e.user("supoff", "viewer", false)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, off)
	if after, _ := e.h.supportUserCount(e.ctx); after != before+1 {
		t.Errorf("vorher %d, nachher %d, erwartet +1", before, after)
	}
}

func TestSupportRequestSentDB(t *testing.T) {
	e := newSupportEnv(t)
	loc := e.result(e.send(), "gesendet")
	sent, msg, count := e.last()
	users, _ := e.h.supportUserCount(e.ctx)
	if !sent || msg != "" || count != users {
		t.Errorf("gesendet=%v fehler=%q benutzer=%d/%d", sent, msg, count, users)
	}
	if len(e.mails) != 1 || !strings.Contains(e.mails[0], "To: "+supportMailTo) ||
		!strings.Contains(e.mails[0], "Reply-To: erika@muster.example") {
		t.Errorf("Mails: %q", e.mails)
	}
	page := e.page(loc)
	for _, want := range []string{"Die Anfrage ist verschickt", "Muster GmbH", "gesendet"} {
		if !strings.Contains(page, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	// ohne passende Anfrage keine Erfolgsmeldung – der Adresszeile allein wird nicht geglaubt
	for _, path := range []string{"/admin/support?ergebnis=gesendet", "/admin/support?ergebnis=gesendet&anfrage=x"} {
		if strings.Contains(e.page(path), "Die Anfrage ist verschickt") {
			t.Errorf("%s meldet Erfolg", path)
		}
	}
}

// Der Stand konnte nicht gespeichert werden: unklar, kein vorausgefülltes zweites Verschicken.
func TestSupportRequestUnknownDB(t *testing.T) {
	e := newSupportEnv(t)
	loc := e.result(e.send(), "gesendet")
	e.exec(`UPDATE support_requests SET sent_at = NULL, error = $1 WHERE created_by = $2::uuid`, supportUnfinished, e.admin)
	page := e.page(loc)
	for _, want := range []string{"Versandstand unklar", "nachfragen"} {
		if !strings.Contains(page, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	for _, not := range []string{"Versand fehlgeschlagen", "Die Anfrage ist verschickt", "Muster%20GmbH"} {
		if strings.Contains(page, not) {
			t.Errorf("Seite mit %q", not)
		}
	}
}

func TestSupportRequestFailedDB(t *testing.T) {
	e := newSupportEnv(t)
	e.fail = errors.New("554 abgelehnt")
	loc := e.result(e.send(), "fehler")
	if sent, msg, _ := e.last(); sent || msg == "" {
		t.Errorf("gesendet=%v fehler=%q", sent, msg)
	}
	body := e.page(loc)
	for _, want := range []string{"Versand fehlgeschlagen", "nicht verschickt", "mailto:" + supportMailTo, "Muster%20GmbH"} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
}

func TestSupportRequestNoMailDB(t *testing.T) {
	e := newSupportEnv(t)
	e.useMail(false)
	e.result(e.send(), "fehler")
	if sent, msg, _ := e.last(); sent || msg != supportNoMail || len(e.mails) != 0 {
		t.Errorf("gesendet=%v fehler=%q mails=%d", sent, msg, len(e.mails))
	}
	body := e.call("GET", "/admin/support", url.Values{}, e.h.SupportPage).Body.String()
	if !strings.Contains(body, "Es ist kein Mailversand eingerichtet") {
		t.Error("Hinweis fehlt")
	}
}

// Höchstens 3 Anfragen je Stunde; das Öffnen der Seite verschickt nichts.
func TestSupportRequestLimitDB(t *testing.T) {
	e := newSupportEnv(t)
	e.call("GET", "/admin/support", url.Values{}, e.h.SupportPage)
	if len(e.mails) != 0 || e.rows() != 0 {
		t.Fatal("Seitenaufruf hat etwas verschickt")
	}
	for range supportPerHour {
		if rec := e.send(); rec.Code != http.StatusSeeOther {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
	}
	rec := e.send()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Höchstens 3 Anfragen je Stunde") {
		t.Errorf("4. Anfrage: %d", rec.Code)
	}
	if len(e.mails) != supportPerHour || e.rows() != supportPerHour {
		t.Errorf("mails=%d zeilen=%d", len(e.mails), e.rows())
	}
	// nach einer Stunde geht es wieder
	e.exec(`UPDATE support_requests SET created_at = now() - interval '61 minutes' WHERE created_by = $1::uuid`, e.admin)
	if rec := e.send(); rec.Code != http.StatusSeeOther {
		t.Errorf("nach einer Stunde: %d", rec.Code)
	}
}
