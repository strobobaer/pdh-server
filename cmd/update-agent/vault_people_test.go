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
	dbErr   error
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
