package main

// Kennwort-Tresor, Etappe 3: Personen und Abteilungen. Was zu tun ist, entscheidet das PDH; hier liegen nur die Wege in den
// Tresor, alle über 127.0.0.1 und nur am aktiven Server. Sie laufen gleich in der Anfrage und nie neben einem Auftrag.
//
//	POST /v1/vault/people          {org, admin_token?}          Stand (nur lesend); mit Schlüssel zusätzlich Vergleich mit
//	                                                            der Verwaltungsschnittstelle, je Version einmal
//	POST /v1/vault/people/first    {admin_token, email}         Hauptverwalter einladen, solange es keine Organisation gibt
//	POST /v1/vault/people/import   {org, org_key, members, groups}
//	POST /v1/vault/people/account  {admin_token, account, action}
//
// Weitergegeben werden nur feste Texte, nie Antworten des Tresors: Sie können Adressen und Geheimnisse enthalten.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/vaultnode"
	"pdh/internal/core/vaultpeople"
)

// vaultOrgLogin hält die Anmeldung für die Verzeichnis-Schnittstelle fest (der Tresor bremst Anmeldungen).
type vaultOrgLogin struct {
	mu         sync.Mutex
	token, key string
	until      time.Time
}

type vaultPeopleRequest struct {
	Org        string                     `json:"org"`
	OrgKey     string                     `json:"org_key"`
	AdminToken string                     `json:"admin_token"`
	Email      string                     `json:"email"`
	Account    string                     `json:"account"`
	Action     string                     `json:"action"`
	Members    []vaultpeople.ImportMember `json:"members"`
	Groups     []vaultpeople.ImportGroup  `json:"groups"`
}

var vaultOrgKeyRe = regexp.MustCompile(`^[A-Za-z0-9]{20,128}$`)

const vaultPeopleBusy = "Am Tresor läuft gerade ein Auftrag. Das PDH versucht es danach wieder."

// vaultPeople: gemeinsamer Anfang – eingerichtet, aktiver Server, kein Auftrag, immer nur einer.
func (a *updateAgent) vaultPeople(f func(ctx context.Context, req vaultPeopleRequest) (int, any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req vaultPeopleRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
			vaultBad(w, http.StatusBadRequest, "ungültige Anfrage")
			return
		}
		if !a.vaultNeed(w) {
			return
		}
		if req.Org != "" && !vaultpeople.ValidID(req.Org) || req.AdminToken != "" && !vaultTokenRe.MatchString(req.AdminToken) {
			vaultBad(w, http.StatusBadRequest, "ungültige Anfrage")
			return
		}
		if !a.vault.people.TryLock() {
			vaultBad(w, http.StatusConflict, vaultPeopleBusy)
			return
		}
		defer a.vault.people.Unlock()
		if a.vault.job.status().Running || a.vaultPending() {
			vaultBad(w, http.StatusConflict, vaultPeopleBusy)
			return
		}
		if err := a.vaultMay(r.Context()); err != nil {
			vaultBad(w, http.StatusConflict, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		code, out, err := f(ctx, req)
		if err != nil {
			vaultBad(w, code, err.Error())
			return
		}
		writeMountJSON(w, http.StatusOK, out)
	}
}

func (a *updateAgent) vaultPeopleRoutes(h func(string, http.HandlerFunc)) {
	h("POST /v1/vault/people", a.vaultPeople(a.vaultPeopleRead))
	h("POST /v1/vault/people/first", a.vaultPeople(a.vaultPeopleFirst))
	h("POST /v1/vault/people/import", a.vaultPeople(a.vaultPeopleImport))
	h("POST /v1/vault/people/account", a.vaultPeople(a.vaultPeopleAccount))
}

// vaultPeopleSQL liest nur benannte, unverfängliche Spalten; %ORG% ist geprüft (vaultpeople.ValidID) oder leer. „Hat ein
// Master-Kennwort“ ist nur ja oder nein. Zweiter Faktor: 5 = gemerktes Gerät und 8 = Wiederherstellungscode zählen nicht,
// ab 1000 sind es Zwischenschritte.
const vaultPeopleSQL = `SELECT jsonb_build_object(
 'orgs', (SELECT COALESCE(jsonb_agg(jsonb_build_object('id', o.uuid, 'name', o.name,
   'has_key', EXISTS (SELECT 1 FROM organization_api_key k WHERE k.org_uuid = o.uuid)) ORDER BY o.uuid), '[]') FROM organizations o),
 'accounts', (SELECT COALESCE(jsonb_agg(jsonb_build_object('id', u.uuid, 'email', u.email, 'enabled', u.enabled,
   'registered', octet_length(u.password_hash) > 0,
   'twofa', EXISTS (SELECT 1 FROM twofactor t WHERE t.user_uuid = u.uuid AND t.enabled AND t.atype < 1000 AND t.atype NOT IN (5, 8)),
   'app', EXISTS (SELECT 1 FROM devices d WHERE d.user_uuid = u.uuid AND (d.atype BETWEEN 0 AND 8 OR d.atype IN (15, 16, 19, 20))),
   'last_seen', (SELECT to_char(max(d.updated_at), 'YYYY-MM-DD"T"HH24:MI:SS"Z"') FROM devices d WHERE d.user_uuid = u.uuid))), '[]') FROM users u),
 'members', (SELECT COALESCE(jsonb_agg(jsonb_build_object('account', m.user_uuid, 'status', m.status, 'role', m.atype,
   'external', COALESCE(m.external_id, ''), 'recovery', m.reset_password_key IS NOT NULL)), '[]') FROM users_organizations m WHERE m.org_uuid = '%ORG%'),
 'groups', (SELECT COALESCE(jsonb_agg(jsonb_build_object('external', g.external_id, 'name', g.name,
   'accounts', (SELECT COALESCE(jsonb_agg(m.user_uuid), '[]') FROM groups_users gu JOIN users_organizations m ON m.uuid = gu.users_organizations_uuid WHERE gu.groups_uuid = g.uuid),
   'collections', (SELECT count(*) FROM collections_groups c WHERE c.groups_uuid = g.uuid),
   'managers', (SELECT COALESCE(jsonb_agg(DISTINCT uc.user_uuid), '[]') FROM collections_groups c JOIN users_collections uc ON uc.collection_uuid = c.collections_uuid WHERE c.groups_uuid = g.uuid AND uc.manage))), '[]')
   FROM groups g WHERE g.organizations_uuid = '%ORG%' AND g.external_id LIKE 'pdh-abt-%'),
 'policies', (SELECT COALESCE(jsonb_agg(jsonb_build_object('type', p.atype, 'enabled', p.enabled,
   'data', CASE WHEN p.atype IN (1, 8) THEN p.data ELSE '' END)), '[]') FROM org_policies p WHERE p.org_uuid = '%ORG%')
)::text`

var errVaultPeopleRead = errors.New("Wer den Tresor nutzt, ließ sich nicht lesen")

func (a *updateAgent) vaultSnapshot(ctx context.Context, org string) (s vaultpeople.Snapshot, err error) {
	qctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Nur lesend und mit den Rechten des Tresors: Was in seiner Datenbank steht, kommt nicht vom PDH
	out, err := a.certRun(qctx, "runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-d", vaultnode.User,
		"-c", "SET default_transaction_read_only = on", "-c", "SET ROLE "+vaultnode.User, "-c", strings.ReplaceAll(vaultPeopleSQL, "%ORG%", org))
	if err != nil {
		return s, errVaultPeopleRead
	}
	ok := false
	for _, l := range strings.Split(out, "\n") { // daneben können Warnungen stehen
		if strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), &s) == nil {
			ok = true
			break
		}
	}
	if !ok {
		return vaultpeople.Snapshot{}, errVaultPeopleRead
	}
	st := a.vaultLoad()
	env, _ := os.ReadFile(a.vaultPath(vaultEnvPath))
	s.Version, s.Live, s.MailOK = a.vaultCurrent(), st.Live, st.mailOK()
	s.Groups = strings.Contains(string(env), "\n"+`ORG_GROUPS_ENABLED="true"`)
	return s, nil
}

func (a *updateAgent) vaultPeopleRead(ctx context.Context, req vaultPeopleRequest) (int, any, error) {
	s, err := a.vaultSnapshot(ctx, req.Org)
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	checked := false
	if req.AdminToken != "" {
		if err := a.vaultCompare(ctx, req.AdminToken, s); err != nil {
			return http.StatusConflict, nil, err
		}
		checked = true
	}
	return 0, map[string]any{"ok": true, "stand": s, "checked": checked}, nil
}

var errVaultCompare = errors.New("Diese Version des Tresors beschreibt ihre Konten anders als erwartet. Das PDH ändert deshalb nichts an Personen, bis ein PDH-Update das klärt.")

// vaultCompare: Zeigt die Datenbank dieselben Konten wie die Verwaltungsschnittstelle? Sonst hat eine neue Version den Aufbau
// geändert, und auf den Stand ist kein Verlass.
func (a *updateAgent) vaultCompare(ctx context.Context, token string, s vaultpeople.Snapshot) error {
	code, b, err := a.vaultAdmin(ctx, token, http.MethodGet, "/admin/users", "")
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		a.vault.cookie.drop()
		return errVaultCompare
	}
	var us []struct {
		ID      string `json:"id"`
		Email   string `json:"email"`
		Enabled *bool  `json:"userEnabled"`
		TwoFA   *bool  `json:"twoFactorEnabled"`
	}
	if json.Unmarshal(b, &us) != nil || len(us) != len(s.Accounts) {
		return errVaultCompare
	}
	have := map[string]vaultpeople.Account{}
	for _, x := range s.Accounts {
		have[x.ID] = x
	}
	for _, u := range us {
		x, ok := have[u.ID]
		if !ok || !strings.EqualFold(x.Email, u.Email) || u.Enabled == nil || *u.Enabled != x.Enabled || u.TwoFA == nil || *u.TwoFA != x.TwoFA {
			return errVaultCompare
		}
	}
	return nil
}

var errVaultInvite = errors.New("Der Tresor hat die Einladung nicht verschickt. Bitte Postfach und Adresse prüfen.")

func (a *updateAgent) vaultPeopleFirst(ctx context.Context, req vaultPeopleRequest) (int, any, error) {
	if req.AdminToken == "" || req.Email == "" || vaultpeople.Email(req.Email) != req.Email {
		return http.StatusBadRequest, nil, errors.New("Die Adresse ist ungültig")
	}
	s, err := a.vaultSnapshot(ctx, "")
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	if len(s.Orgs) > 0 {
		return http.StatusConflict, nil, errors.New("Im Tresor gibt es schon eine Organisation. Bitte zuerst ihren Schlüssel eintragen.")
	}
	body, _ := json.Marshal(map[string]string{"email": req.Email})
	code, b, err := a.vaultAdmin(ctx, req.AdminToken, http.MethodPost, "/admin/invite", string(body))
	switch {
	case err != nil:
		return http.StatusBadGateway, nil, err
	case code == http.StatusConflict:
		return http.StatusConflict, nil, errors.New("Diese Adresse hat im Tresor schon ein Konto")
	case code != http.StatusOK:
		a.vaultDropOn(code)
		return http.StatusBadGateway, nil, errVaultInvite
	}
	var u struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &u) != nil || !vaultpeople.ValidID(u.ID) {
		return http.StatusBadGateway, nil, errVaultCompare
	}
	return 0, map[string]any{"ok": true, "account": u.ID}, nil
}

func (a *updateAgent) vaultDropOn(code int) {
	if code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusSeeOther {
		a.vault.cookie.drop()
	}
}

var errVaultSetUp = errors.New("Das Konto ist inzwischen eingerichtet. Eine neue Einladung ist nicht nötig.")

// vaultAccountActions: Weg in der Verwaltungsschnittstelle.
var vaultAccountActions = map[string]string{"sperren": "disable", "entsperren": "enable", "abmelden": "deauth", "zweiter-faktor": "remove-2fa",
	"erneut": "invite/resend", "loeschen": "delete"}

// vaultPeopleAccount: eine Handlung an einem Konto. „loeschen“ gilt nur für gesperrte Konten. „erneut“ schickt die Einladung noch
// einmal; ist das Konto inzwischen eingerichtet, lehnt der Tresor selbst ab. Gelöscht wird dafür nie etwas: Ob jemand sein Konto
// gerade einrichtet, ließe sich beim Löschen nicht sicher prüfen.
func (a *updateAgent) vaultPeopleAccount(ctx context.Context, req vaultPeopleRequest) (int, any, error) {
	act, ok := vaultAccountActions[req.Action]
	if !ok || !vaultpeople.ValidID(req.Account) || req.AdminToken == "" {
		return http.StatusBadRequest, nil, errors.New("ungültige Anfrage")
	}
	find := func() (vaultpeople.Account, bool, error) {
		s, err := a.vaultSnapshot(ctx, "")
		for _, x := range s.Accounts {
			if x.ID == req.Account {
				return x, true, err
			}
		}
		return vaultpeople.Account{}, false, err
	}
	x, ok, err := find()
	switch {
	case err != nil:
		return http.StatusBadGateway, nil, err
	case !ok:
		return http.StatusNotFound, nil, errors.New("Dieses Konto gibt es im Tresor nicht mehr")
	case req.Action == "loeschen" && x.Enabled:
		return http.StatusConflict, nil, errors.New("Gelöscht wird nur ein gesperrtes Konto")
	case req.Action == "erneut" && x.Registered:
		return http.StatusConflict, nil, errVaultSetUp
	}
	code, _, err := a.vaultAdmin(ctx, req.AdminToken, http.MethodPost, "/admin/users/"+req.Account+"/"+act, "{}")
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	a.vaultDropOn(code)
	if code == http.StatusBadRequest && req.Action == "erneut" {
		return http.StatusConflict, nil, errVaultSetUp
	}
	if code != http.StatusOK {
		return http.StatusBadGateway, nil, errors.New("Der Tresor hat das nicht angenommen")
	}
	x, ok, err = find() // gemessen, nicht geglaubt
	bad := false
	switch req.Action {
	case "sperren":
		bad = !ok || x.Enabled
	case "entsperren":
		bad = !ok || !x.Enabled
	case "zweiter-faktor":
		bad = !ok || x.TwoFA
	case "loeschen":
		bad = ok
	}
	if err != nil || bad {
		return http.StatusBadGateway, nil, errors.New("Der Tresor hat es angenommen, geändert hat sich aber nichts")
	}
	return 0, map[string]any{"ok": true}, nil
}

func (a *updateAgent) vaultPeopleImport(ctx context.Context, req vaultPeopleRequest) (int, any, error) {
	if req.Org == "" || !vaultOrgKeyRe.MatchString(req.OrgKey) {
		return http.StatusBadRequest, nil, errors.New("Der Schlüssel der Organisation fehlt oder ist ungültig")
	}
	if len(req.Members)+len(req.Groups) == 0 { // nur prüfen, ob der Schlüssel stimmt
		_, code, err := a.vaultOrgToken(ctx, req.Org, req.OrgKey, true)
		return code, map[string]any{"ok": true}, err
	}
	if err := vaultpeople.CheckImport(req.Members, req.Groups); err != nil {
		return http.StatusBadRequest, nil, err
	}
	type member struct {
		Email   string `json:"email"`
		Ext     string `json:"externalId"`
		Deleted bool   `json:"deleted"`
	}
	type group struct {
		Name string   `json:"name"`
		Ext  string   `json:"externalId"`
		Mem  []string `json:"memberExternalIds"`
	}
	body := struct {
		Members   []member `json:"members"`
		Groups    []group  `json:"groups"`
		Overwrite bool     `json:"overwriteExisting"` // immer aus: Es würde alle entfernen, die nicht in der Liste stehen
	}{Members: []member{}, Groups: []group{}}
	for _, m := range req.Members {
		body.Members = append(body.Members, member{m.Email, m.External, m.Revoke})
	}
	for _, g := range req.Groups {
		body.Groups = append(body.Groups, group{g.Name, g.External, append([]string{}, g.Members...)})
	}
	b, _ := json.Marshal(body)
	base, err := a.vaultAPI()
	if err != nil {
		return http.StatusBadGateway, nil, err
	}
	for try := 0; ; try++ {
		token, code, err := a.vaultOrgToken(ctx, req.Org, req.OrgKey, try > 0)
		if err != nil {
			return code, nil, err
		}
		hr, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/public/organization/import", strings.NewReader(string(b)))
		if err != nil {
			return http.StatusBadGateway, nil, errVaultNoLogin
		}
		hr.Header.Set("Content-Type", "application/json")
		hr.Header.Set("Authorization", "Bearer "+token)
		resp, err := vaultAPIClient.Do(hr)
		if err != nil {
			return http.StatusBadGateway, nil, errVaultNoAnswer
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusOK:
			return 0, map[string]any{"ok": true}, nil
		case resp.StatusCode == http.StatusUnauthorized && try == 0: // Anmeldung abgelaufen
			continue
		case len(req.Members) > 0 && !req.Members[0].Revoke:
			return http.StatusBadGateway, nil, errVaultInvite
		}
		return http.StatusBadGateway, nil, errors.New("Der Tresor hat die Änderung nicht angenommen")
	}
}

// vaultOrgToken meldet sich mit dem Schlüssel der Organisation an.
func (a *updateAgent) vaultOrgToken(ctx context.Context, org, key string, fresh bool) (string, int, error) {
	c := &a.vault.org
	c.mu.Lock()
	defer c.mu.Unlock()
	if !fresh && c.token != "" && c.key == org+key && time.Now().Before(c.until) {
		return c.token, 0, nil
	}
	c.token = ""
	base, err := a.vaultAPI()
	if err == nil {
		err = a.vaultOwnListener(a.vaultPort())
	}
	if err != nil {
		return "", http.StatusBadGateway, err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"api.organization"}, "client_id": {"organization." + org}, "client_secret": {key},
		"device_identifier": {org}, "device_name": {"PDH"}, "device_type": {"22"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/identity/connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", http.StatusBadGateway, errVaultNoLogin
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := vaultAPIClient.Do(req)
	if err != nil {
		return "", http.StatusBadGateway, errVaultNoLogin
	}
	defer resp.Body.Close()
	var out struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
	}
	switch b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10)); {
	case resp.StatusCode == http.StatusTooManyRequests:
		return "", http.StatusBadGateway, errors.New("Der Tresor bremst Anmeldungen gerade. Bitte in einer Minute erneut versuchen.")
	case resp.StatusCode == http.StatusBadRequest:
		return "", http.StatusConflict, errors.New("Der Tresor nimmt den Schlüssel der Organisation nicht an")
	case resp.StatusCode != http.StatusOK || err != nil || json.Unmarshal(b, &out) != nil || out.Token == "":
		return "", http.StatusBadGateway, errVaultNoLogin
	}
	c.token, c.key, c.until = out.Token, org+key, time.Now().Add(min(time.Duration(out.Expires)*time.Second/2, 20*time.Minute))
	return c.token, 0, nil
}
