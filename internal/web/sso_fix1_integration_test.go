//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
)

// routeSSO: der echte Router (Handler.Routes) – die Anmeldung über Kennwort geht durch dieselben Wege wie im Programm.
func routeSSO(s *ssoEnv) http.Handler {
	// Die Anmeldeseite lädt ihre Vorlage über einen Pfad ab dem Programmordner.
	wd, err := os.Getwd()
	s.must(err)
	s.must(os.Chdir("../.."))
	s.t.Cleanup(func() { _ = os.Chdir(wd) })
	s.h.users = users.NewService(users.NewRepository(s.pool), "test-geheim", 1)
	return s.h.Routes()
}

func (s *ssoEnv) postForm(h http.Handler, path string, f url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://localhost"+path, strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "127.0.0.1:5555"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func (s *ssoEnv) pwUser(name, role string) (uid, login string) {
	uid = s.person(name, role, name+s.sfx+"@firma.test")
	hash, err := bcrypt.GenerateFromPassword([]byte("Geheim-12345"), bcrypt.MinCost)
	s.must(err)
	s.exec(`UPDATE users SET password_hash = $2, must_change_password = false WHERE id = $1::uuid`, uid, string(hash))
	return uid, name + s.sfx + "@firma.test"
}

// Muss 5: Kennwort-Anmeldung über /login ist bei „Nur SSO“ gesperrt, für Ausnahmen offen.
func TestSSORouteLoginOnlySSO(t *testing.T) {
	s := newSSOEnv(t)
	rt := routeSSO(s)
	uid, login := s.pwUser("ssoRt", "viewer")
	form := url.Values{"email": {login}, "password": {"Geheim-12345"}}
	if !hasSession(s.postForm(rt, "/login", form)) {
		t.Fatal("ohne Nur SSO muss die Kennwort-Anmeldung gehen")
	}
	s.exec(`DELETE FROM auth_throttle`)
	s.setting(ssoSettingOnly, "1")
	if hasSession(s.postForm(rt, "/login", form)) {
		t.Fatal("/login gibt bei Nur SSO eine Sitzung")
	}
	s.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	s.exec(`DELETE FROM auth_throttle`)
	if !hasSession(s.postForm(rt, "/login", form)) {
		t.Fatal("Ausnahme muss sich mit Kennwort anmelden können")
	}
}

// Muss 5: Pflichtwechsel und Rücksetz-Link geben bei „Nur SSO“ keine Sitzung.
func TestSSORouteChangeAndReset(t *testing.T) {
	s := newSSOEnv(t)
	rt := routeSSO(s)
	uid, _ := s.pwUser("ssoCh", "viewer")
	s.setting(ssoSettingOnly, "1")
	if !s.h.ssoResetDenied(s.ctx, uid) {
		t.Fatal("Rücksetz-Link müsste bei Nur SSO für Nicht-Ausnahmen gesperrt sein")
	}
	w := s.postForm(rt, "/login/change", url.Values{"password": {"Neu-Geheim-123456"}, "password2": {"Neu-Geheim-123456"}})
	if hasSession(w) {
		t.Fatal("/login/change gibt ohne gültigen Vorgang eine Sitzung")
	}
	s.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	if s.h.ssoResetDenied(s.ctx, uid) {
		t.Fatal("Ausnahme darf ihr Kennwort zurücksetzen")
	}
}

// Muss 5: eine Terminal-Sitzung aus einer Kennwort-Anmeldung öffnet das PDH bei „Nur SSO“ nicht.
func TestSSOTerminalViaPassword(t *testing.T) {
	s := newSSOEnv(t)
	uid := s.person("ssoTm", "viewer", "tm"+s.sfx+"@firma.test")
	tid := s.user("ssoTmT", "terminal", true)
	s.must(s.h.cardSessionStartVia(s.ctx, tid, uid, true))
	var via bool
	s.must(s.pool.QueryRow(s.ctx, `SELECT via_password FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid AND person_id = $2::uuid`, tid, uid).Scan(&via))
	if !via {
		t.Fatal("via_password nicht gespeichert")
	}
	s.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, tid)
	s.must(s.h.cardSessionStartVia(s.ctx, tid, uid, false))
	s.must(s.pool.QueryRow(s.ctx, `SELECT via_password FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid AND person_id = $2::uuid`, tid, uid).Scan(&via))
	if via {
		t.Fatal("Kartenanmeldung darf nicht als Kennwort gelten")
	}
	s.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, tid)
}

// Muss 3: Nur SSO ist fail-closed – ein Lesefehler am Anbieter öffnet nichts.
func TestSSOOnlyFailClosed(t *testing.T) {
	s := newSSOEnv(t)
	s.setting(ssoSettingOnly, "1")
	if !s.h.ssoOnly(s.ctx) {
		t.Fatal("Nur SSO müsste gelten")
	}
	// Anbieter nicht entschlüsselbar: Nur SSO gilt trotzdem weiter.
	s.exec(`UPDATE sso_providers SET client_secret = 'kaputt' WHERE id = $1::uuid`, s.pid)
	if !s.h.ssoOnly(s.ctx) {
		t.Fatal("bei nicht entschlüsselbarem Anbieter muss Nur SSO weiter gelten (fail-closed)")
	}
	// Alle Anbieter abgeschaltet: ebenso.
	s.exec(`UPDATE sso_providers SET enabled = false`)
	if !s.h.ssoOnly(s.ctx) {
		t.Fatal("ohne Anbieter muss Nur SSO weiter gelten (fail-closed)")
	}
}

// Muss 4: zwei Fehlversuche öffnen nichts, auch nicht nach Stunden; ein erreichbarer Lauf setzt die Zählung zurück.
func TestSSOOutageNeedsRepeatedFailures(t *testing.T) {
	s := newSSOEnv(t)
	s.setting(ssoSettingOnly, "1")
	s.setting(ssoSettingOutageSince, "")
	s.setting(ssoSettingOutageOpen, "")
	s.setting(ssoSettingOutageFails, "")
	s.h.ssoNoticeFn = func(string) {}
	down := true
	s.h.ssoProbeFn = func(context.Context, ssoProvider) error {
		if down {
			return &ssoFetchError{Outage: true, Msg: "weg"}
		}
		return nil
	}
	t0 := time.Now()
	s.h.ssoWatchOnce(s.ctx, t0)
	s.h.ssoWatchOnce(s.ctx, t0.Add(10*time.Minute))
	if s.h.ssoOutageOpen(s.ctx) {
		t.Fatal("zwei Fehlversuche öffnen nicht")
	}
	down = false
	s.h.ssoWatchOnce(s.ctx, t0.Add(11*time.Minute))
	down = true
	s.h.ssoWatchOnce(s.ctx, t0.Add(12*time.Minute))
	s.h.ssoWatchOnce(s.ctx, t0.Add(20*time.Minute))
	if s.h.ssoOutageOpen(s.ctx) {
		t.Fatal("Zählung nach einem erreichbaren Lauf nicht zurückgesetzt")
	}
}

// Muss 6: Systembenutzer-Sperre gilt nur bei „Nur SSO“; letzte Ausnahme ist geschützt.
func TestSSOSystemUserAndLastHolder(t *testing.T) {
	s := newSSOEnv(t)
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if !s.h.ssoSystemUserMayChange(r) {
		t.Fatal("ohne Nur SSO darf die Eigenschaft wie bisher geändert werden")
	}
	s.setting(ssoSettingOnly, "1")
	if s.h.ssoSystemUserMayChange(r) {
		t.Fatal("bei Nur SSO ohne system.sso überall muss die Änderung abgelehnt werden")
	}
	uid := s.person("ssoLast", "admin", "last"+s.sfx+"@firma.test")
	s.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	s.must(s.rb.RefreshCache(s.ctx)) // Rechte der Rollen laden (sonst kennt Scope kein system.sso und der Test fiele aus)
	holders := s.h.ssoHolders(s.ctx)
	found := false
	for _, id := range holders {
		if id == uid {
			found = true
		}
	}
	if !found {
		t.Skip("Testrolle hat kein system.sso überall")
	}
	// Korrekturrunde 2: gezählt werden die anmeldbaren Inhaber nach der Änderung. Das Konto hat (Testkonto) ein
	// Kennwort und ist Ausnahme – jeder der folgenden Schritte nimmt genau diesen einen Inhaber weg.
	s.exec(`UPDATE users SET password_hash = 'x' WHERE id = $1::uuid AND coalesce(password_hash, '') = ''`, uid)
	before := s.h.ssoHoldersAfter(s.ctx, ssoMod{})
	if before < 1 {
		t.Fatalf("Inhaber nicht gezählt: %d", before)
	}
	for name, mod := range map[string]ssoMod{
		"deaktiviert":    {DropUser: uid},
		"keine Ausnahme": {NotExempt: uid},
		"andere Rolle":   {NewRole: map[string]string{uid: "viewer"}},
		"Recht verboten": {UserDropSSO: uid, UserDeny: true},
		"Rolle gelöscht": {RoleKey: "admin", RoleDropAll: true},
	} {
		if after := s.h.ssoHoldersAfter(s.ctx, mod); after > before-1 {
			t.Errorf("%s: Inhaber nicht abgezogen (%d → %d)", name, before, after)
		}
	}
	// Eine Bindung an einen angebotenen Anbieter macht ihn auch ohne Ausnahme anmeldbar (Login); fällt der Anbieter
	// weg, nicht mehr. Als Notzugang (Break) zählt eine Bindung nie – fiele der Anbieter aus, käme niemand mehr hinein.
	s.exec(`INSERT INTO sso_identities (provider_id, issuer, subject, user_id, bound_via) SELECT id, issuer, 'u-last-'||$2, $1::uuid, 'self' FROM sso_providers WHERE id = $3::uuid`, uid, s.sfx, s.pid)
	if a, b := s.h.ssoHolderCounts(s.ctx, ssoMod{NotExempt: uid}).Login, s.h.ssoHolderCounts(s.ctx, ssoMod{NotExempt: uid, DropProv: s.pid}).Login; a != b+1 {
		t.Errorf("Bindung zählt nicht oder fällt mit dem Anbieter nicht weg: %d / %d", a, b)
	}
	if a, b := s.h.ssoHolderCounts(s.ctx, ssoMod{NotExempt: uid}).Login, s.h.ssoHolderCounts(s.ctx, ssoMod{NotExempt: uid, Unbind: uid, UnbindProv: s.pid}).Login; a != b+1 {
		t.Errorf("Lösen der Bindung nicht abgezogen: %d / %d", a, b)
	}
	if a, b := s.h.ssoHoldersAfter(s.ctx, ssoMod{}), s.h.ssoHoldersAfter(s.ctx, ssoMod{NotExempt: uid}); a != b+1 {
		t.Errorf("Bindung zählt als Notzugang: %d / %d", a, b)
	}
	// Ohne Kennwort ist eine Ausnahme kein Notzugang.
	if a, b := s.h.ssoHoldersAfter(s.ctx, ssoMod{}), func() int {
		s.exec(`UPDATE users SET password_hash = '' WHERE id = $1::uuid`, uid)
		defer s.exec(`UPDATE users SET password_hash = 'x' WHERE id = $1::uuid`, uid)
		return s.h.ssoHoldersAfter(s.ctx, ssoMod{})
	}(); a != b+1 {
		t.Errorf("Ausnahme ohne Kennwort zählt als Notzugang: %d / %d", a, b)
	}
	// Ein abgeschalteter Anbieter wird nicht angeboten – seine Bindung zählt nicht als anmeldbar.
	if a, b := s.h.ssoHolderCounts(s.ctx, ssoMod{NotExempt: uid}).Login, func() int {
		s.exec(`UPDATE sso_providers SET enabled = false WHERE id = $1::uuid`, s.pid)
		defer s.exec(`UPDATE sso_providers SET enabled = true WHERE id = $1::uuid`, s.pid)
		return s.h.ssoHolderCounts(s.ctx, ssoMod{NotExempt: uid}).Login
	}(); a != b+1 {
		t.Errorf("Bindung an einen nicht angebotenen Anbieter zählt: %d / %d", a, b)
	}
	// Bleibt niemand, lehnt der Wächter mit 409 ab – nur prüfbar, wenn das Testkonto der einzige Inhaber ist.
	if before == 1 {
		s.setting(ssoSettingOnly, "1")
		w := httptest.NewRecorder()
		if _, ok := s.h.ssoHolderGuard(w, s.ctx, ssoMod{DropUser: uid}); ok || w.Code != http.StatusConflict {
			t.Fatal("der letzte anmeldbare Inhaber darf nicht wegfallen")
		}
	}
}

func TestSSOHoldsAll(t *testing.T) {
	for _, c := range []struct {
		ov, adm   string
		role, rad bool
		want      bool
	}{
		{"", "", true, false, true},
		{"", "", false, true, true},
		{"deny", "", true, true, false},
		{"other", "", true, false, false},
		{"other", "all", false, false, true},
		{"all", "", false, false, true},
		{"", "other", false, true, false},
	} {
		if got := ssoHoldsAll(c.ov, c.adm, c.role, c.rad); got != c.want {
			t.Errorf("ssoHoldsAll(%q,%q,%v,%v) = %v", c.ov, c.adm, c.role, c.rad, got)
		}
	}
}

// Muss 10/9: Anbieter-Version – eine Bindung mit alter Version wird abgewiesen.
func TestSSOBindingRevConflict(t *testing.T) {
	s := newSSOEnv(t)
	uid := s.person("ssoRev", "viewer", "rev"+s.sfx+"@firma.test")
	u, err := s.h.users.GetByID(s.ctx, uid)
	s.must(err)
	p, err := s.h.ssoProviderByID(s.ctx, s.pid)
	s.must(err)
	s.exec(`UPDATE sso_providers SET rev = rev + 1 WHERE id = $1::uuid`, s.pid)
	err = s.h.ssoSaveBinding(s.ctx, p, &ssoClaims{Issuer: p.Issuer, Subject: "u-rev-" + s.sfx, Acct: -1}, u, "self", p.Rev, "")
	if err == nil {
		t.Fatal("Bindung mit veralteter Anbieter-Version wurde gespeichert")
	}
}

// Muss 11: Nextcloud-Kennung ist eindeutig.
func TestSSONextcloudIDUnique(t *testing.T) {
	s := newSSOEnv(t)
	a := s.person("ssoNa", "viewer", "na"+s.sfx+"@firma.test")
	b := s.person("ssoNb", "viewer", "nb"+s.sfx+"@firma.test")
	id := "nc-dup-" + s.sfx
	s.exec(`UPDATE users SET nextcloud_user_id = $2 WHERE id = $1::uuid`, a, id)
	if _, err := s.pool.Exec(s.ctx, `UPDATE users SET nextcloud_user_id = $2 WHERE id = $1::uuid`, b, id); err == nil {
		t.Fatal("zweites Konto mit derselben Nextcloud-Kennung wurde zugelassen")
	}
}
