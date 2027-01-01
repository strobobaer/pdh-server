//go:build integration

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
	"pdh/internal/core/vaultpeople"
	"pdh/internal/modules/tasks"
)

// Kennwort-Tresor, Etappe 3: Abgleich gegen einen nachgestellten Update-Agenten. Aufruf wie vault_integration_test.go.

const (
	vpOrg = "aaaaaaaa-0000-4000-8000-00000000000a"
	vpKey = "ProbeSchluesselDerOrganisation"
)

// vpAgent: der Tresor im Speicher, mit denselben Regeln wie der Update-Agent.
type vpAgent struct {
	mu      sync.Mutex
	s       vaultpeople.Snapshot
	n       int
	log     []string
	down    bool
	onStand func() // nach dem Lesen des Standes, vor der Antwort
	owner   string // Ausgang von „besitzer“: "" = gelingt, sonst die Art des Fehlers
}

func (a *vpAgent) acc(id string) *vaultpeople.Account {
	for i := range a.s.Accounts {
		if a.s.Accounts[i].ID == id {
			return &a.s.Accounts[i]
		}
	}
	return nil
}

func (a *vpAgent) mail(m string) *vaultpeople.Account {
	for i := range a.s.Accounts {
		if a.s.Accounts[i].Email == m {
			return &a.s.Accounts[i]
		}
	}
	return nil
}

func (a *vpAgent) mem(id string) *vaultpeople.Member {
	for i := range a.s.Members {
		if a.s.Members[i].Account == id {
			return &a.s.Members[i]
		}
	}
	return nil
}

func (a *vpAgent) add(mail string) *vaultpeople.Account {
	a.n++
	a.s.Accounts = append(a.s.Accounts, vaultpeople.Account{ID: fmt.Sprintf("bbbbbbbb-0000-4000-8000-%012d", a.n), Email: mail, Enabled: true})
	return &a.s.Accounts[len(a.s.Accounts)-1]
}

// settle: Die Person hat ihr Konto angelegt und ist bestätigt.
func (a *vpAgent) settle(mail string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	x := a.mail(mail)
	x.Registered, x.TwoFA = true, true
	if m := a.mem(x.ID); m != nil {
		m.Status, m.Recovery = vaultpeople.StatusConfirmed, true
	}
}

func (a *vpAgent) with(f func()) { a.mu.Lock(); defer a.mu.Unlock(); f() }

func (a *vpAgent) handle(path string, q map[string]json.RawMessage) (int, any) {
	str := func(k string) (s string) { _ = json.Unmarshal(q[k], &s); return s }
	fail := func(m string) (int, any) { return http.StatusConflict, map[string]any{"ok": false, "error": m} }
	if a.down {
		return fail("Der Tresor antwortet nicht")
	}
	switch path {
	case "/v1/vault/people":
		s := a.s
		if str("org") == "" {
			s.Members, s.OrgGroup, s.Policies = nil, nil, nil
		}
		return 200, map[string]any{"ok": true, "stand": s, "checked": str("admin_token") != ""}
	case "/v1/vault/people/first":
		a.log = append(a.log, "erste "+str("email"))
		return 200, map[string]any{"ok": true, "account": a.add(str("email")).ID}
	case "/v1/vault/people/account":
		x := a.acc(str("account"))
		if x == nil || str("admin_token") == "" {
			return fail("Dieses Konto gibt es im Tresor nicht mehr")
		}
		a.log = append(a.log, str("action")+" "+x.Email)
		switch str("action") {
		case "sperren":
			x.Enabled = false
		case "entsperren":
			x.Enabled = true
		case "zweiter-faktor":
			x.TwoFA = false
		case "erneut":
			if x.Registered {
				return fail("Das Konto ist inzwischen eingerichtet")
			}
		case "besitzer":
			m := a.mem(x.ID)
			if str("org") != vpOrg || m == nil || m.Status != vaultpeople.StatusConfirmed || !x.TwoFA {
				return fail("Besitzer wird nur, wer bestätigt ist")
			}
			if a.owner != "" {
				return 502, map[string]any{"ok": false, "error": "Fehler im Tresor", "kind": strings.TrimSpace(a.owner)}
			}
			m.Role = vaultpeople.RoleOwner
		case "loeschen":
			if x.Enabled {
				return fail("Gelöscht wird nur ein gesperrtes Konto")
			}
			id := x.ID
			a.s.Accounts = slices.DeleteFunc(a.s.Accounts, func(x vaultpeople.Account) bool { return x.ID == id })
			a.s.Members = slices.DeleteFunc(a.s.Members, func(m vaultpeople.Member) bool { return m.Account == id })
		}
		return 200, map[string]any{"ok": true}
	case "/v1/vault/people/import":
		if str("org_key") != vpKey {
			return fail("Der Tresor nimmt den Schlüssel der Organisation nicht an")
		}
		var ms []vaultpeople.ImportMember
		var gs []vaultpeople.ImportGroup
		_ = json.Unmarshal(q["members"], &ms)
		_ = json.Unmarshal(q["groups"], &gs)
		if len(ms)+len(gs) > 0 {
			if err := vaultpeople.CheckImport(ms, gs); err != nil {
				return fail(err.Error())
			}
		}
		for _, x := range ms {
			acc := a.mail(x.Email)
			if acc == nil {
				acc = a.add(x.Email)
			}
			m := a.mem(acc.ID)
			switch {
			case m == nil:
				a.s.Members = append(a.s.Members, vaultpeople.Member{Account: acc.ID, Role: vaultpeople.RoleUser, External: x.External})
				a.log = append(a.log, "einladen "+x.Email)
			case x.Revoke && m.Status >= 0:
				m.Status -= 128
				a.log = append(a.log, "entziehen "+x.Email)
			case !x.Revoke && m.Status < 0:
				m.Status += 128
				a.log = append(a.log, "zurueck "+x.Email)
			}
			if m := a.mem(acc.ID); m != nil {
				m.External = x.External
			}
		}
		for _, g := range gs {
			ng := vaultpeople.Group{External: g.External, Name: g.Name}
			for _, e := range g.Members {
				for _, m := range a.s.Members {
					if m.External == e {
						ng.Accounts = append(ng.Accounts, m.Account)
					}
				}
			}
			a.s.OrgGroup = append(slices.DeleteFunc(a.s.OrgGroup, func(x vaultpeople.Group) bool { return x.External == g.External }), ng)
		}
		return 200, map[string]any{"ok": true}
	case "/v1/vault/restore":
		return 200, map[string]any{"ok": true}
	case "/v1/vault/setup":
		a.log = append(a.log, "setup "+string(q["owners"]))
		a.s.Groups = true
		return 200, map[string]any{"ok": true}
	}
	return http.StatusNotFound, nil
}

type vpEnv struct {
	*atEnv
	h  *Handler
	ag *vpAgent
}

func newVPEnv(t *testing.T) *vpEnv {
	e, h := loadEnv(t)
	esppdhTestEnv(t, false)
	h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	h.vaultKickHook = func() {}
	v := &vpEnv{e, h, &vpAgent{s: vaultpeople.Snapshot{Version: "1.38.0", Live: true, MailOK: true}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&q)
		v.ag.mu.Lock()
		code, out := v.ag.handle(r.URL.Path, q)
		b, _ := json.Marshal(out)
		f := v.ag.onStand
		v.ag.mu.Unlock()
		if f != nil && r.URL.Path == "/v1/vault/people" {
			f()
		}
		w.WriteHeader(code)
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	h.updateAgentURL, h.updateAgentToken = srv.URL, "agent-token"
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE 'vault.%'`)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM vault_people`)
	}
	clean()
	t.Cleanup(clean)
	e.must(h.vaultSave(e.ctx, vaultRecord{Name: "tresor.example.org", Host: "smtp.example.org", Port: 587, Security: "starttls", User: "t", From: "t@example.org", Bind: vaultBind("smtp.example.org", "t")}, "Probe-Kennwort"))
	e.must(h.vaultMark(e.ctx, true, false))
	_, err := h.vaultToken(e.ctx)
	e.must(err)
	return v
}

func (e *vpEnv) person(name, role, dept string) *users.User {
	id := e.user(name, role, false)
	mail := name + e.sfx + "@example.org"
	e.exec(`UPDATE users SET email = $2, first_name = $3, last_name = 'Probe', department_id = NULLIF($4, '')::uuid WHERE id = $1::uuid`, id, mail, name, dept)
	return &users.User{ID: id, Role: users.Role(role), Email: mail, FirstName: name, LastName: "Probe", Active: true}
}

func (e *vpEnv) get(f http.HandlerFunc, u *users.User, path string, params ...string) (int, string) {
	return e.do(f, sessionReq(http.MethodGet, path, u, nil), params)
}

func (e *vpEnv) post(f http.HandlerFunc, u *users.User, form url.Values, params ...string) (int, string) {
	if form == nil {
		form = url.Values{}
	}
	code, body := e.do(f, sessionReq(http.MethodPost, "/kennwoerter/x", u, form), params)
	return code, body
}

func (e *vpEnv) do(f http.HandlerFunc, r *http.Request, params []string) (int, string) {
	rc := chi.NewRouteContext()
	for i := 0; i+1 < len(params); i += 2 {
		rc.URLParams.Add(params[i], params[i+1])
	}
	w := httptest.NewRecorder()
	f(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)))
	loc, _ := url.QueryUnescape(w.Header().Get("Location"))
	return w.Code, loc + w.Body.String()
}

func (e *vpEnv) consent(u *users.User) {
	e.t.Helper()
	if code, b := e.post(e.h.VaultConsentWeb, u, url.Values{"gelesen": {"1"}, "fassung": {vaultConsentRev}}); code != http.StatusSeeOther || !strings.Contains(b, "msg=") {
		e.t.Fatalf("Aufklärung: %d %s", code, b)
	}
}

func (e *vpEnv) run() {
	e.t.Helper()
	e.must(e.h.vaultPeopleRun(e.ctx, time.Now()))
}

func (e *vpEnv) row(u *users.User) vaultPerson {
	e.t.Helper()
	ps, err := e.h.vaultPersons(e.ctx, " AND person = $4", u.ID)
	e.must(err)
	if len(ps) != 1 {
		e.t.Fatalf("%d Zeilen", len(ps))
	}
	return ps[0]
}

func (e *vpEnv) logged(want string) bool {
	e.ag.mu.Lock()
	defer e.ag.mu.Unlock()
	return slices.Contains(e.ag.log, want)
}

func TestVaultPeopleMigrationTwice(t *testing.T) {
	e := newATEnv(t)
	b, err := os.ReadFile("../../migrations/660_vault_people.up.sql")
	e.must(err)
	b2, err := os.ReadFile("../../migrations/661_vault_people_leave.up.sql")
	e.must(err)
	for range 2 {
		e.exec(string(b))
		e.exec(string(b2))
	}
}

func TestVaultPeopleFlow(t *testing.T) {
	e := newVPEnv(t)
	d1, d2 := e.dept("Werkstatt "), e.dept("Büro ")
	admin, boss, anna := e.person("zvadmin", "admin", ""), e.person("zvboss", "worker", d1), e.person("zvanna", "worker", d1)
	for _, u := range []*users.User{boss, anna} {
		e.grant(u.ID, permVaultUse, "", true)
	}
	e.warm()

	// Ohne Recht und ohne Aufklärung geschieht nichts
	if code, _ := e.get(e.h.VaultOwnPage, e.person("zvfremd", "worker", d1), "/kennwoerter"); code != http.StatusForbidden {
		t.Errorf("Seite ohne Recht: %d", code)
	}
	if code, b := e.post(e.h.VaultConsentWeb, anna, url.Values{"gelesen": {"1"}, "fassung": {"alt"}}); code != http.StatusSeeOther || !strings.Contains(b, "err=") {
		t.Errorf("alte Fassung angenommen: %s", b)
	}
	_, b := e.get(e.h.VaultOwnPage, anna, "/kennwoerter")
	loadWant(t, b, "Die Hauptverwalter können dein Konto zurücksetzen", "https://tresor.example.org", "<svg", "nicht begonnen", `aria-current="step"`)
	e.run()
	if len(e.ag.s.Accounts) != 0 {
		t.Fatal("ohne Aufklärung eingeladen")
	}

	// Hauptverwalter: nur sie werden ohne Organisation eingeladen
	act := func(u *users.User, a string, form url.Values) (int, string) {
		return e.post(e.h.VaultPeopleActionWeb, u, form, "aktion", a)
	}
	if code, _ := act(boss, "hauptverwalter", url.Values{"person": {boss.ID}}); code != http.StatusForbidden {
		t.Errorf("Hauptverwalter ohne Recht gewählt: %d", code)
	}
	if _, b := act(admin, "hauptverwalter", url.Values{"person": {admin.ID}}); !strings.Contains(b, "darf den Tresor nicht nutzen") {
		t.Errorf("ohne vault.use gewählt: %s", b)
	}
	if _, b := act(admin, "hauptverwalter", url.Values{"person": {boss.ID}}); !strings.Contains(b, "msg=") || !e.logged(`setup ["`+boss.Email+`"]`) {
		t.Fatalf("Hauptverwalter: %s %v", b, e.ag.log)
	}
	// … und bleiben beim Speichern der Karte erhalten
	rec := e.h.vaultRecordLoad(e.ctx)
	rec.Owners, rec.FromName = nil, "Tresor"
	e.must(e.h.vaultSave(e.ctx, rec, ""))
	if v := e.h.vaultRecordLoad(e.ctx); len(v.Owners) != 1 || v.FromName != "Tresor" || !v.Setup {
		t.Fatalf("Angaben: %+v", v)
	}
	e.consent(boss)
	e.consent(anna)
	e.run()
	if !e.logged("erste "+boss.Email) || e.row(anna).Account != "" || e.row(boss).Account == "" {
		t.Fatalf("erste Einladung: %v", e.ag.log)
	}
	if _, b := e.get(e.h.VaultOwnPage, anna, "/kennwoerter"); !strings.Contains(b, "Einladungen ruhen gerade") {
		t.Error("Anna erfährt nicht, warum nichts kommt")
	}

	// Organisation verbinden
	e.ag.settle(boss.Email)
	e.ag.with(func() {
		e.ag.s.Orgs = []vaultpeople.Org{{ID: vpOrg, Name: "Betrieb", HasKey: true}}
		e.ag.s.Members = []vaultpeople.Member{{Account: e.ag.mail(boss.Email).ID, Status: 2, Role: vaultpeople.RoleOwner, Recovery: true}}
	})
	if _, b := act(admin, "organisation", url.Values{"client_id": {"organization." + vpOrg}, "client_secret": {"falsch"}}); !strings.Contains(b, "nimmt den Schlüssel der Organisation nicht an") {
		t.Errorf("falscher Schlüssel: %s", b)
	}
	if _, b := act(admin, "organisation", url.Values{"client_id": {"organization." + vpOrg}, "client_secret": {vpKey}}); !strings.Contains(b, "msg=") {
		t.Fatalf("verbinden: %s", b)
	}
	if n := e.count(`SELECT count(*) FROM app_settings WHERE value LIKE '%` + vpKey + `%'`); n != 0 {
		t.Fatal("Schlüssel im Klartext gespeichert")
	}
	e.run()
	if e.logged("einladen " + anna.Email) {
		t.Fatal("ohne Richtlinien eingeladen")
	}
	_, b = e.get(e.h.VaultPeoplePage, admin, vaultAdminURL)
	loadWant(t, b, "Diese Richtlinien fehlen im Tresor", "Einzelne Organisation", "zvanna Probe", "zvboss Probe", "Hauptverwalter (Besitzer)", "Betrieb")
	if strings.Contains(b, vpKey) {
		t.Fatal("Schlüssel auf der Seite")
	}
	e.ag.with(func() {
		e.ag.s.Policies = []vaultpeople.Policy{{Type: 0, Enabled: true}, {Type: 1, Enabled: true, Data: `{"minLength":14}`}, {Type: 3, Enabled: true}, {Type: 8, Enabled: true, Data: `{"autoEnrollEnabled":true}`}}
	})
	e.run()
	if p := e.row(anna); !e.logged("einladen "+anna.Email) || p.Account == "" || p.StateLabel() != "eingeladen" {
		t.Fatalf("einladen: %+v %v", p, e.ag.log)
	}
	e.ag.settle(anna.Email)
	e.run()
	group := func(dept string) (n int) {
		e.ag.with(func() {
			for _, g := range e.ag.s.OrgGroup {
				if g.External == vaultpeople.GroupPrefix+dept {
					n = len(g.Accounts)
				}
			}
		})
		return n
	}
	if p := e.row(anna); !p.Confirmed() || group(d1) != 2 {
		t.Fatalf("bestätigt: %+v, Gruppe %d", p, group(d1))
	}
	_, b = e.get(e.h.VaultPersonPage, admin, vaultAdminURL+"/"+anna.ID, "id", anna.ID)
	loadWant(t, b, "eingerichtet", "Überall abmelden", "Konto sperren", "Zweiten Faktor zurücksetzen")

	// Ruhe: Ein weiterer Durchgang tut nichts
	before := len(e.ag.log)
	e.run()
	if len(e.ag.log) != before {
		t.Errorf("ohne Anlass gehandelt: %v", e.ag.log[before:])
	}

	// Abteilungswechsel
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, anna.ID, d2)
	e.h.vaultPeopleStep(e.ctx, time.Now())
	if group(d1) != 1 || group(d2) != 1 {
		t.Errorf("Gruppen nach dem Wechsel: %d, %d", group(d1), group(d2))
	}
	e.run()

	// Recht entzogen: nur der Zugang, nicht das Konto
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, anna.ID)
	e.h.vaultPeopleStep(e.ctx, time.Now())
	if p := e.row(anna); !e.logged("entziehen "+anna.Email) || !p.Enabled || p.LockedAt != nil || p.Revoked != "pdh" {
		t.Errorf("Recht entzogen: %+v", p)
	}
	e.grant(anna.ID, permVaultUse, "", true)
	e.warm()
	e.h.vaultPeopleStep(e.ctx, time.Now())
	if p := e.row(anna); !p.Confirmed() || p.Revoked != "" {
		t.Errorf("Recht zurück: %+v", p)
	}

	// Ausscheiden: auch wenn der Tresor gerade nicht antwortet, merkt sich das PDH den Auftrag
	e.ag.with(func() { e.ag.down = true })
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, anna.ID)
	e.h.vaultPeopleStep(e.ctx, time.Now())
	if p := e.row(anna); !p.LockPending() || p.LockReason != "im PDH deaktiviert" {
		t.Fatalf("Auftrag nicht gemerkt: %+v", p)
	}
	e.h.vaultPeopleStep(e.ctx, time.Now().Add(16*time.Minute))
	if w, _ := e.h.vaultPeopleWarn.Load().(string); !strings.Contains(w, "noch nicht gesperrt") {
		t.Errorf("kein Alarm: %q", w)
	}
	e.ag.with(func() { e.ag.down = false })
	e.run()
	if p := e.row(anna); !e.logged("sperren "+anna.Email) || p.LockedAt == nil || p.Enabled {
		t.Fatalf("nicht gesperrt: %+v", p)
	}
	if n := e.count(`SELECT count(*) FROM tasks WHERE title LIKE 'Gemeinsame Kennwörter der Abteilung Büro ` + e.sfx + `%' AND description NOT LIKE '%zvanna%'`); n != 1 {
		t.Errorf("Aufgaben: %d", n)
	}
	e.run()
	if n := e.count(`SELECT count(*) FROM tasks WHERE title LIKE 'Gemeinsame Kennwörter der Abteilung Büro ` + e.sfx + `%'`); n != 1 {
		t.Errorf("Aufgabe doppelt: %d", n)
	}
	if w, _ := e.h.vaultPeopleWarn.Load().(string); w != "" {
		t.Errorf("Warnung bleibt: %s", w)
	}

	// Zurück: Das PDH entsperrt nie von selbst; danach gibt der Abgleich den Zugang zurück
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, anna.ID)
	e.run()
	if p := e.row(anna); p.Enabled || !p.has(vaultpeople.NoteLocked) {
		t.Errorf("von selbst entsperrt: %+v", p)
	}
	if code, b := e.act(admin, anna, "entsperren", nil); code != http.StatusSeeOther {
		t.Fatalf("entsperren: %d %s", code, b)
	}
	e.run()
	if p := e.row(anna); !p.Confirmed() || p.LockSince != nil {
		t.Errorf("nach dem Entsperren: %+v", p)
	}

	// Im PDH gelöscht: Die Zeile bleibt, das Konto wird gesperrt
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, anna.ID)
	e.exec(`DELETE FROM users WHERE id = $1::uuid`, anna.ID)
	e.run()
	if p := e.row(anna); p.LockedAt == nil || p.Name != "zvanna Probe" || p.LockReason != "im PDH gelöscht" {
		t.Errorf("nach dem Löschen: %+v", p)
	}
}

func TestVaultPeopleRights(t *testing.T) {
	e := newVPEnv(t)
	d1, d2 := e.dept("Eins "), e.dept("Zwei ")
	admin, near, one, two := e.person("zwadmin", "admin", ""), e.person("zwnah", "worker", d1), e.person("zweins", "worker", d1), e.person("zwzwei", "worker", d2)
	e.grant(near.ID, permVaultManage, d1, true)
	e.grant(near.ID, permVaultView, d1, true)
	const pw = "Probe-Kennwort-9q"
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	e.must(err)
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, admin.ID, string(hash))
	admin.PasswordHash = string(hash)
	e.ag.with(func() {
		e.ag.s.Groups, e.ag.s.Orgs = true, []vaultpeople.Org{{ID: vpOrg, Name: "Betrieb", HasKey: true}}
		for _, u := range []*users.User{one, two} {
			x := e.ag.add(u.Email)
			x.Registered, x.TwoFA = true, true
		}
	})
	for _, u := range []*users.User{one, two} {
		e.grant(u.ID, permVaultUse, "", true)
	}
	e.warm()
	e.consent(one)
	e.consent(two)
	e.must(e.h.vaultPeopleSave(e.ctx, vaultPeopleState{Org: vpOrg}))
	e.run()

	// Fremde Konten rührt das PDH nicht an, bis jemand sie zuordnet
	if p := e.row(one); p.Account != "" || !p.has(vaultpeople.NoteForeign) {
		t.Fatalf("fremdes Konto übernommen: %+v", p)
	}
	do := func(u, p *users.User, act string, form url.Values) (int, string) {
		return e.act(u, p, act, form)
	}
	if code, _ := do(one, one, "zuordnen", nil); code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", code)
	}
	if code, _ := do(near, two, "zuordnen", nil); code != http.StatusNotFound {
		t.Errorf("fremde Abteilung: %d", code)
	}
	if code, b := do(near, one, "zuordnen", nil); code != http.StatusSeeOther || e.row(one).Origin != "zugeordnet" {
		t.Fatalf("eigene Abteilung: %d %s", code, b)
	}
	e.run()

	// Liste: nur die eigene Abteilung, keine Einrichtung, keine Meldungen zum ganzen Tresor
	_, b := e.get(e.h.VaultPeoplePage, near, vaultAdminURL)
	loadWant(t, b, "zweins Probe")
	for _, no := range []string{"zwzwei", "client_secret", "Einladungen ruhen:"} {
		if strings.Contains(b, no) {
			t.Errorf("Abteilungsverwalter sieht %q", no)
		}
	}
	if code, _ := e.get(e.h.VaultPersonPage, near, vaultAdminURL+"/"+two.ID, "id", two.ID); code != http.StatusNotFound {
		t.Errorf("Person einer fremden Abteilung: %d", code)
	}

	if code, b := do(near, one, "sperren", nil); code != http.StatusSeeOther || e.row(one).LockedAt == nil {
		t.Fatalf("sperren: %d %s", code, b)
	}
	e.run()
	for _, a := range []string{"entsperren", "loeschen"} {
		if code, _ := do(near, one, a, url.Values{"password": {pw}}); code != http.StatusForbidden {
			t.Errorf("%s ohne vault.admin: %d", a, code)
		}
	}
	if code, b := do(admin, one, "loeschen", url.Values{"password": {"falsch"}}); code != http.StatusUnprocessableEntity || !strings.Contains(b, "Das Kennwort stimmt nicht") {
		t.Errorf("Löschen mit falschem Kennwort: %d", code)
	}
	if e.logged("loeschen " + one.Email) {
		t.Fatal("ohne Kennwort gelöscht")
	}
	if code, b := do(admin, one, "loeschen", url.Values{"password": {pw}}); code != http.StatusSeeOther || !e.logged("loeschen "+one.Email) {
		t.Fatalf("löschen: %d %s", code, b)
	}
	if p := e.row(one); p.Account != "" || p.ConsentAt != nil || p.LockedAt != nil {
		t.Errorf("nach dem Löschen: %+v", p)
	}
	if code, _ := do(admin, one, "gibtsnicht", nil); code != http.StatusConflict {
		t.Errorf("unbekannte Handlung: %d", code)
	}

	// Widget: dieselben Personen wie die Seite
	ctx := func(u *users.User) context.Context { return context.WithValue(e.ctx, "user", u) }
	items := func(u *users.User) []listItem {
		x, err := loadListVault(e.h, ctx(u), u.ID, WidgetInstance{}, nil)
		e.must(err)
		return x.([]listItem)
	}
	if l := items(one); len(l) != 1 || l[0].URL != vaultOwnURL || !strings.Contains(l[0].Sub, "Aufklärung") {
		t.Errorf("Widget der Person: %+v", l)
	}
	for _, x := range items(near) {
		if x.URL == vaultOwnURL {
			t.Error("eigener Zugang ohne vault.use")
		}
	}
	if l := items(admin); len(l) == 0 {
		t.Error("Widget des Administrators leer")
	}
	// Ausgeschaltet: alles weg
	e.must(e.h.vaultMark(e.ctx, true, true))
	if code, _ := e.get(e.h.VaultPeoplePage, admin, vaultAdminURL); code != http.StatusNotFound || len(items(admin)) != 0 {
		t.Errorf("abgeschaltet: %d", code)
	}
}

func TestVaultPeopleMassLock(t *testing.T) {
	e := newVPEnv(t)
	admin := e.person("zxadmin", "admin", "")
	var all []*users.User
	for i := range 7 {
		u := e.person(fmt.Sprintf("zx%d", i), "worker", "")
		e.grant(u.ID, permVaultUse, "", true)
		all = append(all, u)
		e.ag.with(func() { e.ag.add(u.Email).Registered = true })
		e.exec(`INSERT INTO vault_people (person_id, user_id, consent_at, account_id, origin) VALUES ($1::uuid, $1::uuid, now(), $2, 'eingeladen')`, u.ID, e.ag.mail(u.Email).ID)
	}
	e.warm()
	for _, u := range all[:6] {
		e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, u.ID)
	}
	e.run()
	if st := e.h.vaultPeopleLoad(e.ctx); st.HeldLock != 6 || len(e.ag.log) != 0 {
		t.Fatalf("Bremse: %+v %v", st, e.ag.log)
	}
	_, b := e.get(e.h.VaultPeoplePage, admin, vaultAdminURL)
	loadWant(t, b, "6 Personen den Zugang nehmen", "zx0 Probe")
	ok := func(n string) string {
		_, b := e.post(e.h.VaultPeopleActionWeb, admin, url.Values{"stand": {n}}, "aktion", "massensperre")
		return b
	}
	if b := ok("5"); !strings.Contains(b, "err=") {
		t.Errorf("veralteter Stand angenommen: %s", b)
	}
	if b := ok(vaultHeldSum(e.h.vaultPeopleLoad(e.ctx))); !strings.Contains(b, "msg=") {
		t.Fatalf("Bestätigung: %s", b)
	}
	e.run()
	if n := e.count(`SELECT count(*) FROM vault_people WHERE locked_at IS NOT NULL`); n != 6 || !e.row(all[6]).Enabled {
		t.Errorf("%d gesperrt", n)
	}
	if st := e.h.vaultPeopleLoad(e.ctx); st.HeldLock != 0 || st.LocksOK != nil {
		t.Errorf("Bestätigung gilt weiter: %+v", st)
	}
}
