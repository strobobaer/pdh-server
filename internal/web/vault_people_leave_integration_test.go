//go:build integration

package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
	"pdh/internal/core/vaultpeople"
)

// Abgleich des Kennwort-Tresors, wenn etwas dazwischenkommt: verlorene Zuordnung, Änderungen während des Laufs, viele auf
// einmal, Handgriffe im Tresor.

// org: verbundene Organisation, us sind bestätigte Mitglieder und zugeordnet.
func (e *vpEnv) org(us ...*users.User) {
	e.t.Helper()
	enc, err := encryptSecret(e.h.vaultKey(), vpKey)
	e.must(err)
	e.must(e.h.setAppSetting(e.ctx, vaultSetOrgKey, enc))
	e.must(e.h.vaultPeopleSave(e.ctx, vaultPeopleState{Org: vpOrg}))
	e.ag.with(func() {
		e.ag.s.Groups, e.ag.s.Orgs = true, []vaultpeople.Org{{ID: vpOrg, Name: "Betrieb", HasKey: true}}
		e.ag.s.Policies = []vaultpeople.Policy{{Type: 0, Enabled: true}, {Type: 1, Enabled: true, Data: `{"minLength":14}`}, {Type: 3, Enabled: true}, {Type: 8, Enabled: true, Data: `{"autoEnrollEnabled":true}`}}
	})
	for _, u := range us {
		e.grant(u.ID, permVaultUse, "", true)
		var id string
		e.ag.with(func() {
			x := e.ag.add(u.Email)
			x.Registered, x.TwoFA, id = true, true, x.ID
			e.ag.s.Members = append(e.ag.s.Members, vaultpeople.Member{Account: id, Status: 2, Role: vaultpeople.RoleUser, External: u.ID, Recovery: true})
		})
		e.exec(`INSERT INTO vault_people (person_id, user_id, consent_at, account_id, origin, email, member_seen) VALUES ($1::uuid, $1::uuid, now(), $2, 'eingeladen', $3, true)`, u.ID, id, u.Email)
	}
	e.warm()
	e.run()
}

func (e *vpEnv) enabled(u *users.User) (on bool) {
	e.ag.with(func() {
		if x := e.ag.mail(u.Email); x != nil {
			on = x.Enabled
		}
	})
	return on
}

func (e *vpEnv) group(dept string) (n int) {
	e.ag.with(func() {
		for _, g := range e.ag.s.OrgGroup {
			if g.External == vaultpeople.GroupPrefix+dept {
				n = len(g.Accounts)
			}
		}
	})
	return n
}

func (e *vpEnv) leave(u *users.User) {
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, u.ID)
}

func (e *vpEnv) act(u, p *users.User, act string, form url.Values) (int, string) {
	konto := e.row(p).Account
	if konto == "" {
		konto = e.h.vaultPeopleLoad(e.ctx).Cands[p.ID].Account
	}
	return e.actOn(u, p, act, konto, form)
}

func (e *vpEnv) actOn(u, p *users.User, act, konto string, form url.Values) (int, string) {
	return e.do(e.h.VaultPersonActionWeb, sessionReq(http.MethodPost, "/kennwoerter/x?konto="+konto, u, form), []string{"id", p.ID, "aktion", act})
}

func (e *vpEnv) password(u *users.User, pw string) {
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, u.ID, string(hash))
	u.PasswordHash = string(hash)
}

// Ging die Zuordnung verloren, erkennt das PDH seine Mitglieder an der Kennung – auch Ausgeschiedene.
func TestVaultPeopleLostLink(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Verlust ")
	admin := e.person("vladmin", "admin", "")
	a, b, c := e.person("vla", "worker", d), e.person("vlb", "worker", d), e.person("vlc", "worker", d)
	e.org(a, b, c)
	if e.group(d) != 3 {
		t.Fatal("Aufbau")
	}
	e.exec(`UPDATE vault_people SET account_id = NULL, origin = '' WHERE person_id = $1::uuid`, a.ID)
	e.exec(`DELETE FROM vault_people WHERE person_id = $1::uuid`, b.ID)
	e.exec(`UPDATE vault_people SET account_id = NULL, origin = '' WHERE person_id = $1::uuid`, c.ID)
	e.exec(`UPDATE users SET email = 'neu-' || email WHERE id = $1::uuid`, c.ID)
	e.leave(a)
	e.leave(b)
	e.run()
	if e.enabled(a) || e.enabled(b) {
		t.Errorf("Ausgeschiedene ohne Zuordnung bleiben offen: %v %v", e.enabled(a), e.enabled(b))
	}
	if n := len(e.ag.s.Members); n != 3 || e.group(d) != 1 {
		t.Errorf("geänderte Adresse: %d Mitglieder, Gruppe %d", n, e.group(d))
	}

	// Eine Kennung, zu der es keine Person mehr gibt: melden und ausdrücklich übernehmen lassen
	const gone = "cccccccc-0000-4000-8000-00000000000c"
	var acc string
	e.ag.with(func() {
		x := e.ag.add("weg@example.org")
		x.Registered, acc = true, x.ID
		e.ag.s.Members = append(e.ag.s.Members, vaultpeople.Member{Account: acc, Status: 2, Role: vaultpeople.RoleUser, External: gone})
	})
	e.run()
	if !e.ag.mail("weg@example.org").Enabled {
		t.Error("ohne Zuordnung gesperrt")
	}
	_, page := e.get(e.h.VaultPeoplePage, admin, vaultAdminURL)
	loadWant(t, page, "weg@example.org")
	if w, _ := e.h.vaultPeopleWarn.Load().(string); !strings.Contains(w, "zuordnen") {
		t.Errorf("keine Warnung: %q", w)
	}
	if _, s := e.post(e.h.VaultPeopleActionWeb, admin, url.Values{"konto": {acc}}, "aktion", "verwaist"); !strings.Contains(s, "msg=") {
		t.Fatalf("übernehmen: %s", s)
	}
	e.run()
	if e.ag.mail("weg@example.org").Enabled {
		t.Error("nach dem Übernehmen nicht gesperrt")
	}
}

// Trägt der Tresor eine Kennung doppelt, rät das PDH nicht und lässt die Gruppe stehen.
func TestVaultPeopleTwiceKnown(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Doppelt ")
	a, b := e.person("vda", "worker", d), e.person("vdb", "worker", d)
	e.org(a, b)
	e.ag.with(func() {
		x := e.ag.add("zweit@example.org")
		x.Registered = true
		e.ag.s.Members = append(e.ag.s.Members, vaultpeople.Member{Account: x.ID, Status: 2, Role: vaultpeople.RoleUser, External: a.ID})
	})
	e.run()
	if e.group(d) != 2 || len(e.row(a).Notes) == 0 {
		t.Errorf("Gruppe %d, Hinweise %v", e.group(d), e.row(a).Notes)
	}
}

// Die erste Einladung kam an, die Antwort nicht: Scheidet die Person aus, wird sie gemeldet und lässt sich zuordnen.
func TestVaultPeopleFirstLost(t *testing.T) {
	e := newVPEnv(t)
	admin, a := e.person("vfadmin", "admin", ""), e.person("vfa", "worker", "")
	e.org()
	e.ag.with(func() { e.ag.add(a.Email).Registered = true })
	e.exec(`INSERT INTO vault_people (person_id, user_id, consent_at, invited_at, email) VALUES ($1::uuid, $1::uuid, now(), now(), $2)`, a.ID, a.Email)
	e.leave(a)
	e.run()
	if !e.enabled(a) || len(e.row(a).Notes) == 0 {
		t.Fatalf("geraten oder nicht gemeldet: %+v", e.row(a))
	}
	if w, _ := e.h.vaultPeopleWarn.Load().(string); !strings.Contains(w, "zuordnen") {
		t.Errorf("keine Warnung: %q", w)
	}
	if code, s := e.act(admin, a, "zuordnen", nil); code != http.StatusSeeOther {
		t.Fatalf("zuordnen: %d %s", code, s)
	}
	e.run()
	if e.enabled(a) {
		t.Error("danach nicht gesperrt")
	}
}

// Was während eines Durchgangs geschieht, löst den nächsten aus.
func TestVaultPeopleDuringRun(t *testing.T) {
	e := newVPEnv(t)
	a := e.person("vwa", "worker", e.dept("Lauf "))
	e.org(a)
	done := false
	e.ag.onStand = func() {
		if !done {
			done = true
			e.leave(a)
		}
	}
	now := time.Now()
	e.must(e.h.vaultPeopleRun(e.ctx, now))
	if !e.enabled(a) {
		t.Fatal("Aufbau: schon gesperrt")
	}
	e.h.vaultPeopleStep(e.ctx, now.Add(vaultPeopleTick))
	if e.enabled(a) {
		t.Error("erst eine Viertelstunde später gesperrt")
	}
	// Ruhe danach
	n := len(e.ag.log)
	reads := 0
	e.ag.onStand = func() { reads++ }
	e.h.vaultPeopleStep(e.ctx, now.Add(2*vaultPeopleTick))
	e.h.vaultPeopleStep(e.ctx, now.Add(3*vaultPeopleTick))
	if len(e.ag.log) != n || reads != 0 {
		t.Errorf("ohne Anlass gelaufen: %d Lesezugriffe, %v", reads, e.ag.log[n:])
	}
	e.h.vaultPeopleAgain.Store(true)
	e.h.vaultPeopleStep(e.ctx, now.Add(4*vaultPeopleTick))
	if reads == 0 {
		t.Error("ein Anstoß während des Laufs ging verloren")
	}
}

// Die Bremse hält Sperren, Entziehen und Gruppen gemeinsam an.
func TestVaultPeopleBrakeWhole(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Bremse ")
	admin := e.person("vbadmin", "admin", "")
	var us []*users.User
	for i := range 7 {
		us = append(us, e.person(fmt.Sprintf("vb%d", i), "worker", d))
	}
	e.org(us...)
	for _, u := range us[:6] {
		e.leave(u)
	}
	e.run()
	if st := e.h.vaultPeopleLoad(e.ctx); st.HeldLock != 6 || e.group(d) != 7 || !e.enabled(us[0]) {
		t.Errorf("Sperren: wartet %d, Gruppe %d", st.HeldLock, e.group(d))
	}
	e.exec(`UPDATE users SET active = true WHERE id = ANY($1::uuid[])`, []string{us[0].ID, us[1].ID, us[2].ID, us[3].ID, us[4].ID, us[5].ID})
	e.run()
	for _, u := range us[:6] {
		e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, u.ID)
	}
	e.warm()
	e.run()
	if st := e.h.vaultPeopleLoad(e.ctx); st.HeldLock != 6 || e.group(d) != 7 || e.logged("entziehen "+us[0].Email) {
		t.Errorf("Rechte: wartet %d, Gruppe %d", st.HeldLock, e.group(d))
	}
	_, page := e.get(e.h.VaultPeoplePage, admin, vaultAdminURL)
	loadWant(t, page, "vb0 Probe", `name="stand"`)
}

// Bestätigt ist nur, wer gezeigt wurde.
func TestVaultPeopleBrakeNamed(t *testing.T) {
	e := newVPEnv(t)
	admin := e.person("vnadmin", "admin", "")
	var us []*users.User
	for i := range 14 {
		us = append(us, e.person(fmt.Sprintf("vn%02d", i), "worker", ""))
	}
	e.org(us...)
	for _, u := range us[:6] {
		e.leave(u)
	}
	e.run()
	_, page := e.get(e.h.VaultPeoplePage, admin, vaultAdminURL)
	form := url.Values{"anzahl": {"6"}}
	if _, s, ok := strings.Cut(page, `name="stand" value="`); ok {
		s, _, _ = strings.Cut(s, `"`)
		form.Set("stand", s)
	}
	if _, s := e.post(e.h.VaultPeopleActionWeb, admin, form, "aktion", "massensperre"); !strings.Contains(s, "msg=") {
		t.Fatalf("bestätigen: %s", s)
	}
	for i, u := range us[:12] {
		e.exec(`UPDATE users SET active = $2 WHERE id = $1::uuid`, u.ID, i < 6)
	}
	e.run()
	if n := e.count(`SELECT count(*) FROM vault_people WHERE locked_at IS NOT NULL`); n != 0 {
		t.Errorf("%d andere gesperrt", n)
	}
	if st := e.h.vaultPeopleLoad(e.ctx); st.HeldLock != 6 {
		t.Errorf("wartet: %d", st.HeldLock)
	}
	if _, s := e.post(e.h.VaultPeopleActionWeb, admin, form, "aktion", "massensperre"); !strings.Contains(s, "err=") {
		t.Errorf("alter Stand noch einmal angenommen: %s", s)
	}
}

// In Schüben: Was heute schon gesperrt wurde, zählt mit.
func TestVaultPeopleBrakeWaves(t *testing.T) {
	e := newVPEnv(t)
	var us []*users.User
	for i := range 12 {
		us = append(us, e.person(fmt.Sprintf("vw%02d", i), "worker", ""))
	}
	e.org(us...)
	for i, u := range us[:8] {
		if e.leave(u); i%4 == 3 {
			e.run()
		}
	}
	if n := e.count(`SELECT count(*) FROM vault_people WHERE locked_at IS NOT NULL`); n != 4 {
		t.Errorf("%d ohne Rückfrage gesperrt", n)
	}
}

// Die Aufgabe „Gemeinsame Kennwörter ändern“ entsteht auch, wenn das Konto schon vorher von Hand gesperrt war – einmal.
func TestVaultPeopleTaskAfterHandLock(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Aufgabe ")
	admin, a := e.person("vtadmin", "admin", ""), e.person("vta", "worker", d)
	e.org(a)
	if code, s := e.act(admin, a, "sperren", nil); code != http.StatusSeeOther {
		t.Fatalf("sperren: %d %s", code, s)
	}
	e.run()
	tasks := func() int {
		return e.count(`SELECT count(*) FROM tasks WHERE title LIKE 'Gemeinsame Kennwörter der Abteilung Aufgabe ` + e.sfx + `%'`)
	}
	if n := tasks(); n != 0 {
		t.Errorf("vor dem Ausscheiden: %d", n)
	}
	e.leave(a)
	e.run()
	e.run()
	if n := tasks(); n != 1 {
		t.Errorf("Aufgaben: %d", n)
	}
}

// „Erneut einladen“ löscht nie ein Konto. Ein Mitglied der Organisation lädt nur der Tresor selbst neu ein.
func TestVaultPeopleAgainKeepsVault(t *testing.T) {
	e := newVPEnv(t)
	admin, a := e.person("veadmin", "admin", ""), e.person("vea", "worker", "")
	e.org(a)
	e.ag.with(func() { x := e.ag.mail(a.Email); x.Registered, x.TwoFA = false, false; e.ag.mem(x.ID).Status = 0 })
	e.run()
	acc := e.row(a).Account
	if code, s := e.act(admin, a, "erneut", nil); code != http.StatusForbidden || !strings.Contains(s, "Einladung erneut senden") {
		t.Errorf("Mitglied: %d", code)
	}
	// noch nicht in der Organisation (erster Hauptverwalter)
	e.ag.with(func() { e.ag.s.Members, e.ag.s.Policies = nil, nil })
	e.exec(`UPDATE vault_people SET member_seen = false WHERE person_id = $1::uuid`, a.ID)
	e.run()
	if code, s := e.act(admin, a, "erneut", nil); code != http.StatusSeeOther || !e.logged("erneut "+a.Email) {
		t.Fatalf("nie eingerichtet: %d %s", code, s)
	}
	e.run()
	e.ag.with(func() { e.ag.mail(a.Email).Registered = true })
	code, _ := e.act(admin, a, "erneut", nil)
	if code != http.StatusConflict || e.ag.mail(a.Email) == nil || e.row(a).Account != acc {
		t.Errorf("inzwischen eingerichtet: %d %+v", code, e.row(a))
	}
}

func TestVaultPeopleOwnersCounted(t *testing.T) {
	e := newVPEnv(t)
	admin, a, b, n := e.person("voadmin", "admin", ""), e.person("voa", "worker", ""), e.person("vob", "worker", ""), e.person("von", "worker", "")
	d := e.dept("Besitzer ")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, a.ID, d)
	e.grant(n.ID, permVaultManage, d, true)
	e.grant(n.ID, permVaultView, d, true)
	e.org(a, b)
	e.ag.with(func() {
		for _, u := range []*users.User{a, b} {
			e.ag.mem(e.ag.mail(u.Email).ID).Role = vaultpeople.RoleOwner
		}
	})
	e.run()
	if st := e.h.vaultPeopleLoad(e.ctx); st.Owners != 2 {
		t.Fatalf("Aufbau: %d", st.Owners)
	}
	if code, _ := e.act(n, a, "sperren", nil); code != http.StatusForbidden {
		t.Errorf("Abteilungsverwalter sperrt einen Besitzer: %d", code)
	}
	e.ag.with(func() { e.ag.mail(b.Email).Enabled = false })
	e.run()
	st := e.h.vaultPeopleLoad(e.ctx)
	if st.Owners != 1 || !slices.ContainsFunc(vaultPeopleDue(st, nil, time.Now()), func(m vaultPeopleMsg) bool { return m.Key == "einer" }) {
		t.Errorf("gesperrter Besitzer zählt mit: %d", st.Owners)
	}
	_, page := e.get(e.h.VaultPersonPage, admin, vaultAdminURL+"/"+a.ID, "id", a.ID)
	loadWant(t, page, "letzte Hauptverwalter")
	e.ag.with(func() { e.ag.mail(a.Email).Enabled = false })
	e.run()
	st = e.h.vaultPeopleLoad(e.ctx)
	if st.Owners != 0 || !slices.ContainsFunc(vaultPeopleDue(st, nil, time.Now()), func(m vaultPeopleMsg) bool { return m.Key == "keiner" }) {
		t.Errorf("ohne Besitzer: %d", st.Owners)
	}
}

// Wieder eingestellt mit neuem PDH-Konto: Der Bereichsadministrator übergibt das alte Konto samt persönlichem Tresor.
func TestVaultPeopleRehired(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Zurück ")
	const pw = "Probe-Kennwort-9q"
	admin, a := e.person("vradmin", "admin", ""), e.person("vra", "worker", d)
	e.password(admin, pw)
	e.org(a)
	acc := e.row(a).Account
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, a.ID)
	e.exec(`DELETE FROM users WHERE id = $1::uuid`, a.ID)
	e.run()
	b := e.person("vrb", "worker", d)
	e.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, b.ID, a.Email)
	b.Email = a.Email
	e.grant(b.ID, permVaultUse, "", true)
	e.warm()
	e.consent(b)
	e.run()
	if p := e.row(b); p.has(vaultpeople.NoteForeign) || len(p.Notes) != 1 {
		t.Errorf("Hinweis: %v", p.Notes)
	}
	if code, _ := e.act(admin, b, "uebernehmen", url.Values{"password": {"falsch"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("ohne Kennwort: %d", code)
	}
	if code, s := e.act(admin, b, "uebernehmen", url.Values{"password": {pw}}); code != http.StatusSeeOther {
		t.Fatalf("übernehmen: %d %s", code, s)
	}
	e.run()
	if p := e.row(b); p.Account != acc || !p.Confirmed() || e.group(d) != 1 || e.ag.mem(acc).External != b.ID {
		t.Errorf("danach: %+v, Gruppe %d", p, e.group(d))
	}
	if n := e.count(`SELECT count(*) FROM vault_people WHERE person_id = '` + a.ID + `'`); n != 0 {
		t.Error("alte Zeile steht noch")
	}
}

// Von Hand Entzogenes gibt nur ein Mensch zurück, auch wenn dabei der zweite Faktor fehlte.
func TestVaultPeopleHandRevokedStays(t *testing.T) {
	e := newVPEnv(t)
	a, b := e.person("vha", "worker", ""), e.person("vhb", "worker", "")
	e.org(a, b)
	both := func(f func(x *vaultpeople.Account, m *vaultpeople.Member)) {
		e.ag.with(func() {
			for _, u := range []*users.User{a, b} {
				x := e.ag.mail(u.Email)
				f(x, e.ag.mem(x.ID))
			}
		})
	}
	// b war vorher ohne zweiten Faktor zu sehen: Dann hat ihn der Tresor entzogen
	e.ag.with(func() { e.ag.mail(b.Email).TwoFA = false })
	e.run()
	both(func(x *vaultpeople.Account, m *vaultpeople.Member) { x.TwoFA, m.Status = false, -126 })
	e.run()
	both(func(x *vaultpeople.Account, _ *vaultpeople.Member) { x.TwoFA = true })
	e.run()
	if e.row(a).Confirmed() || !e.row(a).has(vaultpeople.NoteHand) {
		t.Errorf("ohne Beleg zurückgegeben: %+v", e.row(a))
	}
	if !e.row(b).Confirmed() {
		t.Errorf("belegt, aber nicht zurückgegeben: %+v", e.row(b))
	}
}

// Rechte und Stand gelten in dem Augenblick, in dem gehandelt wird.
func TestVaultPeopleRightsAfterWait(t *testing.T) {
	e := newVPEnv(t)
	d1, d2 := e.dept("Warten A "), e.dept("Warten B ")
	near, a := e.person("vznah", "worker", d1), e.person("vza", "worker", d1)
	e.grant(near.ID, permVaultManage, d1, true)
	e.grant(near.ID, permVaultView, d1, true)
	e.org(a)
	e.h.vaultPeopleMu.Lock()
	res := make(chan int, 1)
	go func() { code, _ := e.act(near, a, "sperren", nil); res <- code }()
	time.Sleep(400 * time.Millisecond)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, a.ID, d2)
	e.h.vaultPeopleMu.Unlock()
	if code := <-res; code == http.StatusSeeOther || !e.enabled(a) {
		t.Errorf("mit altem Recht gehandelt: %d", code)
	}
}

// Die Stammabteilung eines Administrators gilt auch für Personen ohne Abteilung und für die Bestätigung vieler auf einmal.
func TestVaultPeopleAdminHome(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Heim ")
	admin, a, b := e.person("vyadmin", "admin", d), e.person("vya", "worker", ""), e.person("vyb", "worker", d)
	e.org(a, b)
	e.adminMode("on")
	if code, _ := e.get(e.h.VaultPersonPage, admin, vaultAdminURL+"/"+a.ID, "id", a.ID); code != http.StatusNotFound {
		t.Errorf("Person ohne Abteilung: %d", code)
	}
	if code, _ := e.act(admin, a, "sperren", nil); code != http.StatusNotFound || !e.enabled(a) {
		t.Errorf("gesperrt trotz Grenze: %d", code)
	}
	if code, _ := e.post(e.h.VaultPeopleActionWeb, admin, nil, "aktion", "massensperre"); code != http.StatusForbidden {
		t.Errorf("Bestätigung trotz Grenze: %d", code)
	}
	if code, _ := e.act(admin, b, "sperren", nil); code != http.StatusSeeOther {
		t.Errorf("eigene Abteilung: %d", code)
	}
}

// Nach dem Zurückspielen einer Sicherung des Tresors wird gleich abgeglichen.
func TestVaultPeopleAfterRestore(t *testing.T) {
	e := newVPEnv(t)
	a := e.person("vsa", "worker", "")
	e.org(a)
	e.leave(a)
	now := time.Now()
	e.must(e.h.vaultPeopleRun(e.ctx, now))
	if e.enabled(a) {
		t.Fatal("Aufbau")
	}
	if _, err := e.h.vaultOrder(sessionReq(http.MethodPost, "/x", a, url.Values{"backup": {"b1"}}), "restore"); err != nil {
		t.Fatal(err)
	}
	e.ag.with(func() { e.ag.mail(a.Email).Enabled = true })
	e.h.vaultPeopleStep(e.ctx, now.Add(vaultPeopleTick))
	if e.enabled(a) {
		t.Error("erst beim nächsten Rundgang gesperrt")
	}
}

// Eine Gruppe, die sich nicht abgleichen lässt, hält die anderen Abteilungen nicht auf.
func TestVaultPeopleOneBadGroup(t *testing.T) {
	e := newVPEnv(t)
	d1, d2, d3 := e.dept("Gut "), e.dept("Neu "), e.dept("Fremd ")
	a, b := e.person("vga", "worker", d1), e.person("vgb", "worker", d3)
	e.org(a, b)
	e.ag.with(func() {
		for i := range e.ag.s.OrgGroup {
			if g := &e.ag.s.OrgGroup[i]; g.External == vaultpeople.GroupPrefix+d3 {
				g.Accounts = append(g.Accounts, "bbbbbbbb-0000-4000-8000-000000009999")
			}
		}
	})
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, a.ID, d2)
	e.run()
	if st := e.h.vaultPeopleLoad(e.ctx); len(st.GroupBad) != 1 || e.group(d2) != 1 || e.row(a).OldDeptID != d2 {
		t.Errorf("%v, Gruppe %d, gemerkt %q", st.GroupBad, e.group(d2), e.row(a).OldDept)
	}
}

// Übernehmen gibt nur zurück, was das PDH beim Ausscheiden genommen hat, und braucht das Recht auch an der früheren Person.
func TestVaultPeopleTakeOverLimits(t *testing.T) {
	e := newVPEnv(t)
	d1, d2 := e.dept("Früher "), e.dept("Jetzt ")
	const pw = "Probe-Kennwort-9q"
	admin, near := e.person("vuadmin", "admin", ""), e.person("vunah", "worker", d2)
	for _, p := range []string{permVaultView, permVaultManage, permVaultAdmin} {
		e.grant(near.ID, p, d2, true)
	}
	e.password(admin, pw)
	e.password(near, pw)
	a, b, c := e.person("vua", "worker", d1), e.person("vub", "worker", d1), e.person("vuc", "worker", d1)
	e.org(a, b, c)
	// a: Zugang von Hand entzogen, b: Konto von Hand gesperrt, c: nur ausgeschieden
	e.ag.with(func() { e.ag.mem(e.ag.mail(a.Email).ID).Status = -126 })
	if code, s := e.act(admin, b, "sperren", nil); code != http.StatusSeeOther {
		t.Fatalf("sperren: %d %s", code, s)
	}
	e.run()
	form := url.Values{"password": {pw}}
	back := map[string]*users.User{}
	for _, u := range []*users.User{a, b, c} {
		e.leave(u)
		e.exec(`UPDATE users SET email = 'alt-' || email WHERE id = $1::uuid`, u.ID)
		n := e.person("neu"+u.FirstName, "worker", d2)
		e.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, n.ID, u.Email)
		n.Email = u.Email
		e.grant(n.ID, permVaultUse, "", true)
		back[u.FirstName] = n
	}
	e.warm()
	for _, n := range back {
		e.consent(n)
	}
	e.run()
	if e.enabled(c) {
		t.Fatal("Aufbau: nicht gesperrt")
	}
	if code, _ := e.act(near, back["vuc"], "uebernehmen", form); code == http.StatusSeeOther || e.row(back["vuc"]).Account != "" || e.enabled(c) {
		t.Errorf("ohne Recht an der früheren Person übernommen: %d", code)
	}
	for _, n := range back {
		if code, s := e.act(admin, n, "uebernehmen", form); code != http.StatusSeeOther {
			t.Fatalf("übernehmen: %d %s", code, s)
		}
	}
	e.run()
	if p := e.row(back["vua"]); p.Confirmed() || !p.has(vaultpeople.NoteHand) || !p.Enabled {
		t.Errorf("von Hand entzogen, jetzt wieder offen: %+v", p)
	}
	if p := e.row(back["vub"]); p.Enabled || p.LockReason != vaultLockHand || p.LockedAt == nil {
		t.Errorf("von Hand gesperrt, jetzt wieder offen: %+v", p)
	}
	if p := e.row(back["vuc"]); !p.Confirmed() {
		t.Errorf("nur ausgeschieden, aber nicht zurück: %+v", p)
	}
}

// Gruppenentzug in kleinen Schüben zählt mit.
func TestVaultPeopleBrakeGroupWaves(t *testing.T) {
	e := newVPEnv(t)
	d := e.dept("Schub ")
	var us []*users.User
	for i := range 12 {
		us = append(us, e.person(fmt.Sprintf("vs%02d", i), "worker", d))
	}
	e.org(us...)
	for i, u := range us[:8] {
		e.exec(`UPDATE users SET department_id = NULL WHERE id = $1::uuid`, u.ID)
		if i%4 == 3 {
			e.run()
		}
	}
	if n := e.group(d); n != 8 {
		t.Errorf("Gruppe hat noch %d", n)
	}
	if st := e.h.vaultPeopleLoad(e.ctx); st.HeldLock != 4 {
		t.Errorf("wartet: %d", st.HeldLock)
	}
}

// Was dieser Durchgang schon genommen hat, zählt in seinen späteren Runden mit.
func TestVaultPeopleBrakeSameRun(t *testing.T) {
	e := newVPEnv(t)
	var us []*users.User
	for i := range 12 {
		us = append(us, e.person(fmt.Sprintf("vx%02d", i), "worker", ""))
	}
	e.org(us...)
	for _, u := range us[:4] {
		e.leave(u)
	}
	n := 0
	e.ag.onStand = func() {
		if n++; n == 1 {
			for _, u := range us[4:8] {
				e.leave(u)
			}
		}
	}
	e.run()
	if n := e.count(`SELECT count(*) FROM vault_people WHERE locked_at IS NOT NULL`); n != 4 {
		t.Errorf("%d ohne Rückfrage gesperrt", n)
	}
}

// Eine Handlung gilt nur dem Konto, das die Seite gezeigt hat.
func TestVaultPeopleActOnShown(t *testing.T) {
	e := newVPEnv(t)
	const pw = "Probe-Kennwort-9q"
	admin, a := e.person("vqadmin", "admin", ""), e.person("vqa", "worker", "")
	e.password(admin, pw)
	e.org(a)
	old := e.row(a).Account
	e.leave(a)
	e.run()
	e.exec(`UPDATE vault_people SET account_id = 'bbbbbbbb-0000-4000-8000-00000000abcd' WHERE person_id = $1::uuid`, a.ID)
	for _, konto := range []string{old, ""} {
		if code, _ := e.actOn(admin, a, "loeschen", konto, url.Values{"password": {pw}}); code != http.StatusConflict {
			t.Errorf("anderes Konto %q: %d", konto, code)
		}
	}
	if e.logged("loeschen " + a.Email) {
		t.Error("gelöscht")
	}
}

// Den letzten Besitzer mit Zugang sperrt der Abgleich nicht; ein Mensch kann es.
func TestVaultPeopleLastOwner(t *testing.T) {
	e := newVPEnv(t)
	admin, a := e.person("vladm", "admin", ""), e.person("vlast", "worker", "")
	e.org(a)
	e.ag.with(func() { e.ag.mem(e.ag.mail(a.Email).ID).Role = vaultpeople.RoleOwner })
	e.run()
	e.leave(a)
	e.run()
	if p := e.row(a); !e.enabled(a) || !p.has(vaultpeople.NoteLastOwner) {
		t.Fatalf("letzter Besitzer gesperrt: %+v", p)
	}
	if w, _ := e.h.vaultPeopleWarn.Load().(string); !strings.Contains(w, "letzte Hauptverwalter") || strings.Contains(w, "versucht es weiter") {
		t.Errorf("Warnung: %q", w)
	}
	st := e.h.vaultPeopleLoad(e.ctx)
	if _, told := st.Told["besitzer"]; st.Kept != 1 || !told || !strings.Contains(vaultCFPeopleBad(st), "ausgeschieden") {
		t.Errorf("Zugang von außen bliebe offen: %+v", st)
	}
	if code, s := e.act(admin, a, "sperren", nil); code != http.StatusSeeOther || e.enabled(a) {
		t.Errorf("von Hand: %d %s", code, s)
	}
	e.run()
	if st := e.h.vaultPeopleLoad(e.ctx); st.Kept != 0 || st.Owners != 0 || vaultCFPeopleBad(st) == "" {
		t.Errorf("nach dem Sperren: %+v", st)
	}
}

// „Zum Besitzer machen“ löst den Fall, dass der letzte Besitzer ausscheidet: danach sperrt der Abgleich ihn von selbst.
func TestVaultPeopleMakeOwner(t *testing.T) {
	e := newVPEnv(t)
	admin, last, n, dep := e.person("vmadm", "admin", ""), e.person("vmlast", "worker", ""), e.person("vmneu", "worker", ""), e.person("vmdep", "worker", "")
	d := e.dept("Nachfolge ")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, n.ID, d)
	for _, p := range []string{permVaultView, permVaultManage, permVaultAdmin} {
		e.grant(dep.ID, p, d, true)
	}
	e.org(admin, last, n)
	e.ag.with(func() { e.ag.mem(e.ag.mail(last.Email).ID).Role = vaultpeople.RoleOwner })
	e.run()
	e.leave(last)
	e.run()
	if !e.row(last).has(vaultpeople.NoteLastOwner) {
		t.Fatalf("Aufbau: %+v", e.row(last))
	}
	e.password(admin, "Probe-Kennwort-1")
	e.password(dep, "Probe-Kennwort-1")
	pw := url.Values{"password": {"Probe-Kennwort-1"}}
	role := func(u *users.User) (r int) {
		e.ag.with(func() { r = e.ag.mem(e.ag.mail(u.Email).ID).Role })
		return r
	}
	if code, _ := e.act(dep, n, "besitzer", pw); code != http.StatusForbidden {
		t.Errorf("Recht nur in der Abteilung: %d", code)
	}
	if code, b := e.act(admin, admin, "besitzer", pw); code != http.StatusForbidden || !strings.Contains(b, "Dich selbst") {
		t.Errorf("sich selbst: %d", code)
	}
	if code, _ := e.act(admin, n, "besitzer", url.Values{"password": {"falsch"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("falsches Kennwort: %d", code)
	}
	if code, _ := e.actOn(admin, n, "besitzer", "anderes", pw); code != http.StatusConflict {
		t.Errorf("anderes Konto: %d", code)
	}
	if code, _ := e.act(admin, last, "besitzer", pw); code != http.StatusConflict {
		t.Errorf("ausgeschiedene Person: %d", code)
	}
	if role(n) == vaultpeople.RoleOwner || role(admin) == vaultpeople.RoleOwner {
		t.Fatal("trotz Ablehnung Besitzer")
	}
	_, page := e.get(e.h.VaultPersonPage, admin, vaultAdminURL+"/"+n.ID, "id", n.ID)
	loadWant(t, page, "Zum Besitzer machen", "Dein Kennwort")
	// Ungewisser Ausgang: Die Verwalter erfahren es; bei einer klaren Ablehnung nicht.
	notes := func(part string) (c int) {
		if err := e.h.db.QueryRow(e.ctx, `SELECT COUNT(*) FROM chat_messages WHERE body LIKE '%' || $1 || '%'`, part).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	told := func() int { return notes("ist ungewiss") + notes("Rolle und Sperre dieses Kontos prüfen") }
	before := told()
	for kind, more := range map[string]bool{" ": false, "ungewiss": true, "nachsehen": true} {
		e.ag.with(func() { e.ag.owner = kind })
		if code, _ := e.act(admin, n, "besitzer", pw); code != http.StatusConflict {
			t.Errorf("Fehler %q: %d", kind, code)
		}
		if got := told(); got > before != more {
			t.Errorf("Fehler %q: %d statt %d Nachrichten", kind, got, before)
		}
		before = told()
	}
	e.ag.with(func() { e.ag.owner = "" })
	if code, b := e.act(admin, n, "besitzer", pw); code != http.StatusSeeOther || role(n) != vaultpeople.RoleOwner {
		t.Fatalf("Besitzer: %d %s", code, b)
	}
	e.run()
	if p := e.row(last); e.enabled(last) || p.has(vaultpeople.NoteLastOwner) {
		t.Errorf("der Ausgeschiedene behält den Zugang: %+v", p)
	}
	if st := e.h.vaultPeopleLoad(e.ctx); st.Owners != 1 || st.Kept != 0 {
		t.Errorf("Stand: %+v", st)
	}
	if code, _ := e.act(admin, n, "besitzer", pw); code != http.StatusConflict {
		t.Errorf("schon Besitzer: %d", code)
	}
}
