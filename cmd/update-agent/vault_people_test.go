package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pdh/internal/core/vaultpeople"
)

const (
	vaultTestOrg    = "aaaaaaaa-0000-4000-8000-000000000001"
	vaultTestAcc    = "bbbbbbbb-0000-4000-8000-000000000001"
	vaultTestPerson = "cccccccc-0000-4000-8000-000000000001"
	vaultTestKey    = "OrgSchluesselOrgSchluessel1234"
)

// vaultPeopleFake: Tresor mit einem Konto; die „Datenbank“ und die Schnittstelle zeigen denselben Stand.
type vaultPeopleFake struct {
	*vaultFixture
	snap    vaultpeople.Snapshot
	sql     []string
	calls   []string
	imports []string
	logins  int
	reject  int  // so viele Übergaben zuerst mit 401
	refuse  bool // Übergabe scheitert (Mail)
	lame    bool // angenommen, aber nichts geändert
	late    bool // das Konto wurde gerade eingerichtet
	policy  bool // Richtlinie „zweiter Faktor Pflicht“
	dbErr   error
	body    string                             // letzte Rollenänderung
	onRole  func(n int, w http.ResponseWriter) // nach der n-ten Rollenänderung
	roles   int
}

func newVaultPeopleFake(t *testing.T) *vaultPeopleFake {
	f := &vaultPeopleFake{vaultFixture: newVaultFixture(t, true)}
	f.write(t, vaultEnvPath, "ROCKET_PORT=\"8222\"\nORG_GROUPS_ENABLED=\"true\"\n")
	f.state(t, func(s *vaultState) { s.Name, s.MailRev, s.TestRev, s.Live = "tresor.example.org", "h", "h", true })
	f.snap = vaultpeople.Snapshot{Orgs: []vaultpeople.Org{{ID: vaultTestOrg, HasKey: true}},
		Accounts: []vaultpeople.Account{{ID: vaultTestAcc, Email: "a@example.org", Enabled: true, Registered: true, TwoFA: true}}}
	run := f.agent.certs.run
	f.agent.certs.run = func(ctx context.Context, name string, args ...string) (string, error) {
		if name != "runuser" {
			return run(ctx, name, args...)
		}
		f.sql = append(f.sql, strings.Join(args, " "))
		b, _ := json.Marshal(f.snap)
		return "WARNING: irgendetwas\n" + string(b) + "\n", f.dbErr
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		acc := &f.snap.Accounts[0]
		switch p := r.URL.Path; {
		case p == "/admin":
			http.SetCookie(w, &http.Cookie{Name: "VW_ADMIN", Value: "c"})
			w.WriteHeader(http.StatusSeeOther)
		case p == "/admin/users":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": vaultTestAcc, "email": "a@example.org", "userEnabled": true, "twoFactorEnabled": true}})
		case p == "/admin/users/org_type":
			f.body = string(b)
			var q struct {
				Type int `json:"user_type"`
			}
			_ = json.Unmarshal(b, &q)
			// wie change_type in Vaultwarden 1.38.0: nie den letzten bestätigten „Owner“ zurückstufen; danach gilt die Pflicht-Richtlinie
			// zum zweiten Faktor, außer für „Owner“ und „Admin“. Ob das Konto gesperrt ist, zählt beides Mal nicht.
			m, owners := &f.snap.Members[0], 0
			for _, x := range f.snap.Members {
				if x.Role == vaultpeople.RoleOwner && x.Status == vaultpeople.StatusConfirmed {
					owners++
				}
			}
			switch {
			case f.lame:
			case m.Role == vaultpeople.RoleOwner && q.Type != vaultpeople.RoleOwner && owners <= 1,
				q.Type > vaultpeople.RoleAdmin && !acc.TwoFA && f.policy:
				w.WriteHeader(http.StatusBadRequest)
			default:
				m.Role = q.Type
			}
			if f.roles++; f.onRole != nil {
				f.onRole(f.roles, w)
			}
		case p == "/admin/invite":
			_, _ = io.WriteString(w, `{"id":"dddddddd-0000-4000-8000-000000000001","email":"b@example.org"}`)
		case strings.HasPrefix(p, "/admin/users/"+vaultTestAcc+"/"):
			if f.lame {
				return
			}
			switch strings.TrimPrefix(p, "/admin/users/"+vaultTestAcc+"/") {
			case "disable":
				acc.Enabled = false
			case "enable":
				acc.Enabled = true
			case "remove-2fa":
				acc.TwoFA = false
			case "delete":
				acc.ID = "weg"
			case "invite/resend":
				if f.late || acc.Registered {
					w.WriteHeader(http.StatusBadRequest)
				}
			}
		case p == "/identity/connect/token":
			f.logins++
			if !strings.Contains(string(b), "client_secret="+vaultTestKey) || !strings.Contains(string(b), "client_id=organization."+vaultTestOrg) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"geheim"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"jwt","expires_in":3600}`)
		case p == "/api/public/organization/import":
			if f.reject > 0 {
				f.reject--
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if f.refuse {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"message":"Error sending invite: geheim@example.org"}`)
				return
			}
			f.imports = append(f.imports, r.Header.Get("Authorization")+" "+string(b))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	f.agent.vault.api = func(int) string { return srv.URL }
	return f
}

func (f *vaultPeopleFake) post(t *testing.T, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	return f.call(t, "POST", "/v1/vault/people"+path, string(b))
}

func TestVaultPeopleRead(t *testing.T) {
	f := newVaultPeopleFake(t)
	code, m := f.post(t, "", map[string]any{"org": vaultTestOrg, "admin_token": vaultTestToken})
	if code != 200 || m["checked"] != true {
		t.Fatal(code, m)
	}
	st := m["stand"].(map[string]any)
	if st["live"] != true || st["mail_ok"] != true || st["groups_on"] != true || len(st["accounts"].([]any)) != 1 {
		t.Errorf("%v", st)
	}
	q := f.sql[0]
	if !strings.Contains(q, "default_transaction_read_only = on") || !strings.Contains(q, "SET ROLE pdh_tresor") || !strings.Contains(q, vaultTestOrg) || strings.Contains(q, "%ORG%") {
		t.Error(q)
	}
	for _, no := range []string{"akey", "private_key", "api_key,", "ciphers", "totp", "security_stamp", "c.name", "u.name", "ip_address"} {
		if strings.Contains(vaultPeopleSQL, no) {
			t.Errorf("die Abfrage liest %s", no)
		}
	}
	// Kennung der Organisation geht in die Abfrage: nur eine echte
	if code, _ := f.post(t, "", map[string]any{"org": "x' OR '1'='1"}); code != 400 {
		t.Error(code)
	}
	// Neue Version, anderer Aufbau: Datenbank und Schnittstelle widersprechen sich
	f.snap.Accounts[0].TwoFA = false
	if code, m := f.post(t, "", map[string]any{"admin_token": vaultTestToken}); code != 409 || !strings.Contains(m["error"].(string), "Version") {
		t.Error(code, m)
	}
	f.dbErr = errors.New("psql: geheim")
	if code, m := f.post(t, "", map[string]any{}); code != 502 || strings.Contains(m["error"].(string), "geheim") {
		t.Error(code, m)
	}
}

func TestVaultPeopleOnlyActiveAndFree(t *testing.T) {
	f := newVaultPeopleFake(t)
	body := map[string]any{"admin_token": vaultTestToken, "account": vaultTestAcc, "action": "sperren"}
	f.role = vaultThere
	if code, _ := f.post(t, "/account", body); code != 409 {
		t.Error("passiver Server handelt", code)
	}
	f.role = vaultBetween
	if code, _ := f.post(t, "/account", body); code != 409 {
		t.Error("unklare Rolle handelt", code)
	}
	f.role = vaultAlone
	f.write(t, vaultMetaDir+"/update.pending", "x")
	if code, _ := f.post(t, "/account", body); code != 409 {
		t.Error("während eines offenen Vorgangs", code)
	}
	if len(f.calls) != 0 {
		t.Error(f.calls)
	}
}

func TestVaultPeopleAccount(t *testing.T) {
	f := newVaultPeopleFake(t)
	do := func(action string) (int, map[string]any) {
		return f.post(t, "/account", map[string]any{"admin_token": vaultTestToken, "account": vaultTestAcc, "action": action})
	}
	if code, m := do("loeschen"); code != 409 {
		t.Fatal("aktives Konto gelöscht", code, m)
	}
	f.lame = true
	if code, m := do("sperren"); code != 502 || !strings.Contains(m["error"].(string), "nichts") {
		t.Fatal("nicht nachgemessen", code, m)
	}
	f.lame = false
	for _, act := range []string{"sperren", "entsperren", "zweiter-faktor", "abmelden", "sperren", "loeschen"} {
		if code, m := do(act); code != 200 {
			t.Errorf("%s: %d %v", act, code, m)
		}
	}
	if code, _ := do("sperren"); code != 404 {
		t.Error("gelöschtes Konto", code)
	}
	if code, _ := do("delete"); code != 400 {
		t.Error("unbekannte Handlung", code)
	}
}

// „Erneut“ verschickt nur die Einladung noch einmal: Gelöscht wird dafür nie etwas, auch wenn die Person ihr Konto gerade einrichtet.
func TestVaultPeopleInviteAgain(t *testing.T) {
	f := newVaultPeopleFake(t)
	do := func(action string) int {
		code, _ := f.post(t, "/account", map[string]any{"admin_token": vaultTestToken, "account": vaultTestAcc, "action": action})
		return code
	}
	acc := &f.snap.Accounts[0]
	if do("erneut") != 409 || do("einladung-weg") != 400 {
		t.Error("eingerichtetes Konto")
	}
	acc.Registered = false
	if code := do("erneut"); code != 200 || !slices.Contains(f.calls, "POST /admin/users/"+vaultTestAcc+"/invite/resend") {
		t.Errorf("nie eingerichtet: %d %v", code, f.calls)
	}
	f.late = true // zwischen dem Nachsehen und dem Auftrag eingerichtet: Der Tresor lehnt ab
	if code := do("erneut"); code != 409 {
		t.Errorf("gerade eingerichtet: %d", code)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasSuffix(c, "/delete") }) || acc.ID != vaultTestAcc {
		t.Errorf("gelöscht: %v", f.calls)
	}
}

func TestVaultPeopleFirst(t *testing.T) {
	f := newVaultPeopleFake(t)
	body := map[string]any{"admin_token": vaultTestToken, "email": "b@example.org"}
	if code, _ := f.post(t, "/first", body); code != 409 {
		t.Fatal("trotz Organisation", code)
	}
	f.snap.Orgs = nil
	if code, m := f.post(t, "/first", body); code != 200 || m["account"] != "dddddddd-0000-4000-8000-000000000001" {
		t.Fatal(code, m)
	}
	body["email"] = "B@example.org x"
	if code, _ := f.post(t, "/first", body); code != 400 {
		t.Error(code)
	}
}

func TestVaultPeopleImport(t *testing.T) {
	f := newVaultPeopleFake(t)
	body := map[string]any{"org": vaultTestOrg, "org_key": vaultTestKey,
		"members": []vaultpeople.ImportMember{{Email: "a@example.org", External: vaultTestPerson}},
		"groups":  []vaultpeople.ImportGroup{{External: "pdh-abt-" + vaultTestPerson, Name: "Werkstatt", Members: nil}}}
	f.reject = 1 // Anmeldung abgelaufen: neu anmelden, einmal wiederholen
	if code, m := f.post(t, "/import", body); code != 200 || f.logins != 2 {
		t.Fatal(code, m, f.logins)
	}
	want := `Bearer jwt {"members":[{"email":"a@example.org","externalId":"` + vaultTestPerson + `","deleted":false}],"groups":[{"name":"Werkstatt","externalId":"pdh-abt-` +
		vaultTestPerson + `","memberExternalIds":[]}],"overwriteExisting":false}`
	if len(f.imports) != 1 || f.imports[0] != want {
		t.Errorf("%v", f.imports)
	}
	if _, _ = f.post(t, "/import", body); f.logins != 2 {
		t.Error("Anmeldung nicht gemerkt")
	}
	f.refuse = true
	if code, m := f.post(t, "/import", body); code != 502 || strings.Contains(m["error"].(string), "geheim") {
		t.Error(code, m)
	}
	f.refuse = false
	// Falscher Schlüssel, auch als reine Prüfung
	body["org_key"] = "FalschFalschFalschFalsch12"
	delete(body, "members")
	delete(body, "groups")
	if code, m := f.post(t, "/import", body); code != 409 || strings.Contains(m["error"].(string), "geheim") {
		t.Error(code, m)
	}
	body["org_key"] = vaultTestKey
	if code, _ := f.post(t, "/import", body); code != 200 || len(f.imports) != 2 {
		t.Error("Prüfung des Schlüssels", code, len(f.imports))
	}
	body["members"] = []map[string]any{{"email": "a@example.org", "external": "x"}}
	if code, _ := f.post(t, "/import", body); code != 400 {
		t.Error(code)
	}
}

func TestVaultSetupOwners(t *testing.T) {
	f := newVaultFixture(t, false)
	var req vaultRequest
	_ = json.Unmarshal([]byte(vaultSetupBody("tresor.example.org")), &req)
	for _, bad := range []string{"all", "a@example.org,b@example.org", "", "A@example.org"} {
		req.Owners = []string{bad}
		b, _ := json.Marshal(req)
		if code, _ := f.call(t, "POST", "/v1/vault/setup", string(b)); code != 400 {
			t.Errorf("%q: %d", bad, code)
		}
	}
	req.Owners = []string{"a@example.org", "b@example.org"}
	b, _ := json.Marshal(req)
	if code, m := f.call(t, "POST", "/v1/vault/setup", string(b)); code != 202 || f.jobErr() != "" {
		t.Fatal(code, m, f.jobErr())
	}
	for _, want := range []string{`ORG_CREATION_USERS="a@example.org,b@example.org"`, `ORG_GROUPS_ENABLED="true"`} {
		if !strings.Contains(f.stdin, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
}

// Der Tresor machte auch ein unbestätigtes Mitglied zum „Owner“; der Agent prüft deshalb selbst und misst nach.
func TestVaultPeopleOwner(t *testing.T) {
	f := newVaultPeopleFake(t)
	do := func(org string) (int, map[string]any) {
		return f.post(t, "/account", map[string]any{"admin_token": vaultTestToken, "org": org, "account": vaultTestAcc, "action": "besitzer"})
	}
	if code, m := do(vaultTestOrg); code != 409 {
		t.Errorf("kein Mitglied: %d %v", code, m)
	}
	good := vaultpeople.Member{Account: vaultTestAcc, Status: vaultpeople.StatusConfirmed, Role: vaultpeople.RoleUser}
	f.snap.Members = []vaultpeople.Member{good}
	if code, _ := do(""); code != 400 {
		t.Errorf("ohne Organisation: %d", code)
	}
	acc, mem := &f.snap.Accounts[0], &f.snap.Members[0]
	for name, set := range map[string]func(){
		"wartet":              func() { mem.Status = vaultpeople.StatusAccepted },
		"entzogen":            func() { mem.Status = vaultpeople.StatusConfirmed - 128 },
		"schon Besitzer":      func() { mem.Role = vaultpeople.RoleOwner },
		"ohne zweiten Faktor": func() { acc.TwoFA = false },
		"gesperrt":            func() { acc.Enabled = false },
		"nie eingerichtet":    func() { acc.Registered = false },
	} {
		was := *acc
		set()
		if code, m := do(vaultTestOrg); code != 409 {
			t.Errorf("%s: %d %v", name, code, m)
		}
		*acc, *mem = was, good
	}
	if slices.Contains(f.calls, "POST /admin/users/org_type") {
		t.Fatal("trotz Ablehnung gesendet")
	}
	f.lame = true
	if code, m := do(vaultTestOrg); code != 502 || !strings.Contains(m["error"].(string), "nichts") {
		t.Errorf("nicht nachgemessen: %d %v", code, m)
	}
	f.lame = false
	if code, m := do(vaultTestOrg); code != 200 || mem.Role != vaultpeople.RoleOwner {
		t.Errorf("%d %v", code, m)
	}
	drop := func(w http.ResponseWriter) { panic(http.ErrAbortHandler) }
	fail := func(code int) func(int, http.ResponseWriter) {
		return func(_ int, w http.ResponseWriter) { w.WriteHeader(code) }
	}
	no2FA := func(n int, _ http.ResponseWriter) { acc.TwoFA = false }
	const u, adm, own = vaultpeople.RoleUser, vaultpeople.RoleAdmin, vaultpeople.RoleOwner
	second := vaultpeople.Member{Account: "zweiter", Status: vaultpeople.StatusConfirmed, Role: own}
	for _, tc := range []struct {
		name         string
		lame, policy bool
		alone        bool // kein anderer Besitzer
		prev         int
		on           func(n int, w http.ResponseWriter)
		code         int
		kind         string
		role         int
		enabled      bool
	}{
		{"zweiter Faktor fällt weg, ohne Richtlinie", false, false, false, u, no2FA, 409, "", u, true},
		{"mit Richtlinie: Administrator und gesperrt", false, true, false, u, no2FA, 409, "nachsehen", adm, false},
		{"war schon Administrator", false, true, false, adm, no2FA, 409, "", adm, true},
		{"einziger Besitzer: nie selbst sperren", false, true, true, u, no2FA, 409, "nachsehen", own, true},
		{"gesperrt worden", false, true, false, u, func(int, http.ResponseWriter) { acc.Enabled = false }, 409, "", u, false},
		{"nicht nachlesbar", false, true, false, u, func(int, http.ResponseWriter) { f.dbErr = errors.New("weg") }, 502, "ungewiss", own, true},
		{"Zurücknehmen nicht nachlesbar", false, true, false, u, func(n int, _ http.ResponseWriter) {
			if acc.TwoFA = false; n == 2 {
				f.dbErr = errors.New("weg")
			}
		}, 502, "ungewiss", own, true},
		{"keine Antwort, aber geschehen", false, true, false, u, func(_ int, w http.ResponseWriter) { drop(w) }, 200, "", own, true},
		{"502, aber geschehen", false, true, false, u, fail(502), 200, "", own, true},
		{"502, geschehen, ohne zweiten Faktor", false, true, false, u, func(n int, w http.ResponseWriter) {
			if acc.TwoFA = false; n == 1 {
				w.WriteHeader(502)
			}
		}, 409, "nachsehen", adm, false},
		{"502, nichts geschehen", true, true, false, u, fail(502), 502, "ungewiss", u, true},
		{"keine Antwort, nichts geschehen", true, true, false, u, func(_ int, w http.ResponseWriter) { drop(w) }, 502, "ungewiss", u, true},
		{"abgelehnt", true, true, false, u, fail(400), 502, "", u, true},
	} {
		was := *acc
		f.snap.Members = []vaultpeople.Member{good, second}
		f.snap.Accounts = []vaultpeople.Account{was, {ID: "zweiter", Enabled: !tc.alone, Registered: true, TwoFA: true}}
		if tc.alone {
			f.snap.Members = f.snap.Members[:1]
		}
		acc, mem = &f.snap.Accounts[0], &f.snap.Members[0]
		mem.Role = tc.prev
		f.lame, f.policy, f.onRole, f.roles = tc.lame, tc.policy, tc.on, 0
		code, m := do(vaultTestOrg)
		kind, _ := m["kind"].(string)
		if code != tc.code || kind != tc.kind || mem.Role != tc.role || acc.Enabled != tc.enabled {
			t.Errorf("%s: %d %v, Rolle %d, an %v", tc.name, code, m, mem.Role, acc.Enabled)
		}
		*acc, f.dbErr = was, nil
	}
	*mem, f.lame, f.onRole = good, false, nil
	if code, m := do(vaultTestOrg); code != 200 {
		t.Errorf("%d %v", code, m)
	}
	if want := `{"org_uuid":"` + vaultTestOrg + `","user_type":0,"user_uuid":"` + vaultTestAcc + `"}`; f.body != want {
		t.Errorf("%s statt %s", f.body, want)
	}
}
