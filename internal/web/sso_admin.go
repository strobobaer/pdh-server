package web

// Seite „Anmeldung per SSO“ (Verwaltung → /admin/sso, Recht system.sso): Anbieter, Prüfen, Anmeldung testen,
// „Nur SSO“, Ausnahmen, weitere Adressen (Entwurf 4.2).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/pkg/config"
)

const permSSO = "system.sso"

var ssoAdminMsgs = map[string]string{
	"saved":      "Gespeichert.",
	"deleted":    "Anbieter gelöscht.",
	"mirror":     "Am Spiegelserver ist das nur lesbar – bitte am aktiven Server ändern.",
	"invalid":    "Die Angaben sind nicht gültig.",
	"needcheck":  "Erst „Prüfen“ – der Anbieter lässt sich nur einschalten, wenn die Prüfung grün war.",
	"needreset":  "Aussteller oder Tenant haben gewechselt: Alle Verbindungen dieses Anbieters würden gelöscht. Bitte den Haken zum Bestätigen setzen.",
	"onlycond":   "„Nur SSO“ lässt sich noch nicht einschalten – siehe die Bedingungen darunter.",
	"onlyon":     "„Nur SSO“ ist eingeschaltet.",
	"onlyoff":    "„Nur SSO“ ist ausgeschaltet.",
	"lastexempt": "Das geht nicht, solange „Nur SSO“ an ist: Mindestens eine Person, die die Anmeldung per SSO einrichten darf, muss Ausnahme von „Nur SSO“ bleiben und ein Kennwort haben.",
	"newsecret":  "Der Aussteller hat sich geändert: Bitte das Client-Secret für den neuen Aussteller neu eingeben. Das alte Secret wird nicht weiterverwendet.",
	"reauth":     "Bitte zur Bestätigung dein Kennwort eingeben – oder dich neu anmelden und es innerhalb von 10 Minuten noch einmal versuchen.",
	"rank":       "Keine Berechtigung: Das Konto hat einen gleichen oder höheren Rang als deins.",
	"expected":   "Kennung vorgemerkt. Die erste Anmeldung mit genau dieser Kennung verbindet das Konto.",
	"expdel":     "Vormerkung entfernt.",
	"exptaken":   "Diese Kennung ist schon bei einer anderen Person vorgemerkt oder verbunden.",
	"expbound":   "Das Konto ist mit diesem Anbieter schon verbunden.",
	"lastprov":   "Der letzte angebotene Anbieter lässt sich nicht löschen oder abschalten, solange „Nur SSO“ an ist.",
	"nosecret":   "Für diesen Anbieter fehlt das Client-Secret.",
	"envoff":     "„Nur SSO“ ist durch den Server abgeschaltet (PDH_AUTH_SSO_ONLY=off).",
	"nokey":      "Das Client-Secret lässt sich nicht verschlüsseln (PDH_SETTINGS_KEY fehlt).",
}

// ssoAdminAll: system.sso überall.
func (h *Handler) ssoAdminAll(r *http.Request) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, permSSO)
	}
	if h.rbac == nil {
		return false
	}
	u := getUser(r)
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permSSO)
	return all
}

// ssoSystemUserMayChange: die Eigenschaft „Systembenutzer“ (eines Kontos) ändern oder beim Anlegen setzen.
// Solange „Nur SSO“ an ist, nur mit system.sso überall – sonst wie bisher für alle, die Benutzer verwalten
// (kein Aussperren von Benutzerverwaltern). Gilt für Oberfläche und Schnittstelle.
func (h *Handler) ssoSystemUserMayChange(r *http.Request) bool {
	return !h.ssoOnlyFlag(r.Context()) || h.ssoAdminAll(r)
}

type ssoProviderView struct {
	ssoProvider
	Complete, Checked, SecretSet, Stale bool
	Bindings                            int
	CheckedText                         string
	URIs                                []string
}

type ssoCheckItem struct {
	OK    bool
	Warn  bool
	Label string
	Note  string
}

type ssoUserRow struct {
	ID, Name, Email string
	Holder          bool // hat system.sso
	HasPass         bool // hat ein Kennwort (nur dann ist eine Ausnahme ein Notzugang)
}

// SSOAdminData: Daten der Seite.
type SSOAdminData struct {
	BaseData
	Entra                             *ssoProviderView
	OIDC                              []ssoProviderView
	EntraTenantSet, EntraClientSet    bool
	EntraSecretSet                    bool
	ExtraURLs                         string
	Bases                             []string
	NoBase                            bool
	OnlyFlag, OnlyOn, EnvOff          bool
	OutageEnabled, OutageOpen         bool
	NCAllowed                         bool
	Exempt, Candidates                []ssoUserRow
	MaintNotExempt                    []string
	Msg                               string
	CheckFor                          string
	Checks                            []ssoCheckItem
	Test                              *ssoTestResult
	Mirror                            bool
	CondOffered, CondSelf, CondExempt bool
	ResetFor                          string // Anbieter, dessen Mandantenwechsel bestätigt werden muss
	ResetN                            int    // so viele Verbindungen würden gelöscht
}

func (h *Handler) ssoView(ctx context.Context, p ssoProvider) ssoProviderView {
	v := ssoProviderView{ssoProvider: p, Complete: h.ssoComplete(p), Checked: h.ssoChecked(p), SecretSet: p.ClientSecret != ""}
	v.Stale = p.CheckedAt != nil && !v.Checked
	if p.CheckedAt != nil {
		v.CheckedText = p.CheckedAt.Local().Format("02.01.2006 15:04")
	}
	_ = h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid`, p.ID).Scan(&v.Bindings)
	for _, b := range h.ssoBases(ctx) {
		v.URIs = append(v.URIs, ssoCallbackURL(b, p.ID))
	}
	if p.isEntra() {
		v.SecretSet = strings.TrimSpace(h.microsoftCfg().ClientSecret) != ""
	}
	return v
}

func (h *Handler) ssoAdminData(r *http.Request) SSOAdminData {
	ctx := r.Context()
	d := SSOAdminData{BaseData: h.baseData(r, "sso", "Anmeldung per SSO", "Anmeldung per SSO")}
	m := h.microsoftCfg()
	d.EntraTenantSet, d.EntraClientSet, d.EntraSecretSet = strings.TrimSpace(m.TenantID) != "", strings.TrimSpace(m.ClientID) != "", strings.TrimSpace(m.ClientSecret) != ""
	all, err := h.ssoProviders(ctx)
	if err != nil {
		componentLog("sso").Error().Err(err).Msg("sso: anbieter lesen")
	}
	for _, p := range all {
		v := h.ssoView(ctx, p)
		if p.isEntra() {
			vv := v
			d.Entra = &vv
		} else {
			d.OIDC = append(d.OIDC, v)
		}
	}
	d.Bases = h.ssoBases(ctx)
	d.NoBase = len(d.Bases) == 0
	d.ExtraURLs = h.appSetting(ctx, ssoSettingExtra, "")
	d.OnlyFlag, d.EnvOff = h.ssoOnlyFlag(ctx), ssoEnvOff()
	d.OnlyOn = h.ssoOnly(ctx)
	d.OutageEnabled, d.OutageOpen = h.ssoOutageEnabled(ctx), h.ssoOutageOpen(ctx)
	d.NCAllowed = h.appSetting(ctx, ssoSettingNCOK, "0") == "1"
	d.Mirror = h.Mirror().On
	holders := map[string]bool{}
	for _, id := range h.ssoHolders(ctx) {
		holders[id] = true
	}
	d.Exempt, d.Candidates = h.ssoUserLists(ctx, holders)
	exempt := map[string]bool{}
	for _, e := range d.Exempt {
		exempt[e.ID] = true
	}
	for _, id := range h.usersWithPerm(ctx, permMaintAbort, "") {
		if !exempt[id] {
			d.MaintNotExempt = append(d.MaintNotExempt, h.cachedUserName(ctx, id))
		}
	}
	for _, p := range append(append([]ssoProviderView{}, d.OIDC...), ssoDeref(d.Entra)...) {
		if p.Enabled && p.Complete && p.Checked {
			d.CondOffered = true
		}
	}
	u := getUser(r)
	n := 0 // eigene Bindungen an angebotene Anbieter
	for _, o := range h.ssoOffered(ctx) {
		var c int
		if h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE user_id = $1::uuid AND provider_id = $2::uuid`, u.ID, o.ID).Scan(&c) == nil {
			n += c
		}
	}
	selfPass := false
	for _, e := range d.Exempt {
		if e.Holder && e.HasPass {
			d.CondExempt = true // Notzugang: Ausnahme mit Kennwort und system.sso überall
		}
		if e.ID == u.ID && e.HasPass {
			selfPass = true
		}
	}
	d.CondSelf = n > 0 || selfPass
	d.Msg = ssoAdminMsgs[r.URL.Query().Get("msg")]
	if code := r.URL.Query().Get("sso"); code != "" && d.Msg == "" {
		d.Msg = ssoMessages[code]
	}
	return d
}

func ssoDeref(v *ssoProviderView) []ssoProviderView {
	if v == nil {
		return nil
	}
	return []ssoProviderView{*v}
}

// ssoUserLists: aktive Personen mit Ausnahme von „Nur SSO“ und Kandidaten für eine neue Ausnahme.
func (h *Handler) ssoUserLists(ctx context.Context, holders map[string]bool) (exempt, cands []ssoUserRow) {
	rows, err := h.db.Query(ctx, `SELECT id::text, trim(first_name || ' ' || last_name), email, sso_password_exempt, coalesce(password_hash, '') <> '' FROM users
		WHERE active AND NOT is_system_user AND NOT is_bot ORDER BY last_name, first_name LIMIT 1000`)
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	for rows.Next() {
		var u ssoUserRow
		var ex bool
		if rows.Scan(&u.ID, &u.Name, &u.Email, &ex, &u.HasPass) != nil {
			continue
		}
		u.Holder = holders[u.ID]
		if ex {
			exempt = append(exempt, u)
		} else {
			cands = append(cands, u)
		}
	}
	return exempt, cands
}

// SSOAdminPage: GET /admin/sso.
func (h *Handler) SSOAdminPage(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminAll(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d := h.ssoAdminData(r)
	d.Test = h.ssoTakeTestResult(w, r, getUser(r).ID)
	h.render(w, "sso_admin", d)
}

func ssoAdminRedirect(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/admin/sso?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// ssoAdminGuard: Recht, Seite und Spiegel für alle schreibenden Wege.
func (h *Handler) ssoAdminGuard(w http.ResponseWriter, r *http.Request) bool {
	if !h.ssoAdminAll(r) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	if h.Mirror().On {
		ssoAdminRedirect(w, r, "mirror")
		return false
	}
	_ = r.ParseForm()
	return true
}

var ssoLabelRe = regexp.MustCompile(`^[\p{L}\p{N} ._()-]{1,40}$`)

// SSOProviderSave: POST /admin/sso/provider – Anbieter anlegen oder ändern.
func (h *Handler) SSOProviderSave(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminGuard(w, r) {
		return
	}
	ctx := r.Context()
	kind := r.FormValue("kind")
	id := strings.TrimSpace(r.FormValue("id"))
	var cur ssoProvider
	have := false
	if id != "" {
		p, err := h.ssoProviderByID(ctx, id)
		if err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
		cur, have, kind = p, true, p.Kind
	}
	enabled := r.FormValue("enabled") == "on"
	uid := getUser(r).ID
	if kind == ssoKindEntra {
		if !have {
			if p, err := h.ssoScan(h.db.QueryRow(ctx, `SELECT `+ssoProviderCols+` FROM sso_providers WHERE kind = 'entra'`)); err == nil {
				cur, have = p, true
			}
		}
		if !have {
			err := h.db.QueryRow(ctx, `INSERT INTO sso_providers (kind, label, enabled, updated_by) VALUES ('entra', 'Microsoft', false, $1::uuid)
				ON CONFLICT (kind) WHERE kind = 'entra' DO UPDATE SET updated_at = now() RETURNING id::text`, uid).Scan(&cur.ID)
			if err != nil {
				ssoAdminRedirect(w, r, "invalid")
				return
			}
			cur.Kind, cur.Label = ssoKindEntra, "Microsoft"
		}
		if enabled && !h.ssoChecked(cur) {
			ssoAdminRedirect(w, r, "needcheck")
			return
		}
		if !enabled && cur.Enabled && h.ssoLastProviderBlocks(ctx, cur.ID) {
			ssoAdminRedirect(w, r, "lastprov")
			return
		}
		if !enabled && cur.Enabled { // „Nur SSO“: wer nur über Microsoft hereinkommt, fällt weg
			release, ok := h.ssoHolderAdminGuard(w, r, ssoMod{DropProv: cur.ID})
			if !ok {
				return
			}
			defer release()
		}
		_, err := h.db.Exec(ctx, `UPDATE sso_providers SET enabled = $2, updated_at = now(), updated_by = $3::uuid WHERE id = $1::uuid`, cur.ID, enabled, uid)
		if err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
		ssoForgetCache(cur.ID)
		authLog(r, true, "sso-einstellung", "entra", uid, "", fmt.Sprintf("microsoft eingeschaltet=%v", enabled))
		ssoAdminRedirect(w, r, "saved")
		return
	}
	// weiterer Anbieter (OpenID Connect)
	label := strings.TrimSpace(r.FormValue("label"))
	issuer := strings.TrimRight(strings.TrimSpace(r.FormValue("issuer")), "/")
	clientID := strings.TrimSpace(r.FormValue("client_id"))
	secret := r.FormValue("client_secret")
	if !ssoLabelRe.MatchString(label) || !ssoIssuerOK(issuer) || clientID == "" || len(clientID) > 200 || len(secret) > 500 {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	prompt := r.FormValue("prompt_login") == "on"
	issuerChanged := have && cur.Issuer != issuer
	if issuerChanged && secret == "" {
		// Neuer Aussteller: das alte Secret geht nie an einen anderen Server – es wird geleert und neu verlangt.
		ssoAdminRedirect(w, r, "newsecret")
		return
	}
	encSecret := ""
	if secret != "" {
		enc, err := config.EncryptSecret(secret)
		if err != nil {
			ssoAdminRedirect(w, r, "nokey")
			return
		}
		encSecret = enc
	} else if have {
		// unverändert: den gespeicherten (verschlüsselten) Wert unangetastet lassen
		if err := h.db.QueryRow(ctx, `SELECT client_secret FROM sso_providers WHERE id = $1::uuid`, cur.ID).Scan(&encSecret); err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
	}
	// Ein neues Secret allein verlangt kein neues „Prüfen“: Der Anbieter bleibt dabei eingeschaltet.
	changedIdentity := !have || issuerChanged || cur.ClientID != clientID
	nBound := 0
	if enabled && (changedIdentity || !h.ssoChecked(cur)) {
		ssoAdminRedirect(w, r, "needcheck")
		return
	}
	if enabled && encSecret == "" {
		ssoAdminRedirect(w, r, "nosecret")
		return
	}
	if !enabled && have && cur.Enabled && h.ssoLastProviderBlocks(ctx, cur.ID) {
		ssoAdminRedirect(w, r, "lastprov")
		return
	}
	if have && cur.Enabled && (!enabled || issuerChanged) { // „Nur SSO“: Verbindungen dieses Anbieters fallen weg
		release, ok := h.ssoHolderAdminGuard(w, r, ssoMod{DropProv: cur.ID})
		if !ok {
			return
		}
		defer release()
	}
	if have {
		// Löschen der Bindungen und Speichern in einer Transaktion mit gesperrter Zeile; der Stand (rev) zählt bei
		// einem Wechsel des Ausstellers hoch – ein laufender Rückruf schreibt dann keine Bindung mehr (ssoSaveBinding).
		tx, err := h.db.Begin(ctx)
		if err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		var lockedIssuer string
		if err := tx.QueryRow(ctx, `SELECT issuer FROM sso_providers WHERE id = $1::uuid FOR UPDATE`, cur.ID).Scan(&lockedIssuer); err != nil || lockedIssuer != cur.Issuer {
			ssoAdminRedirect(w, r, "invalid") // inzwischen von anderer Seite geändert
			return
		}
		if issuerChanged { // Zählen und Löschen unter der Zeilensperre: die Bindungen des alten Ausstellers fallen immer weg
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid`, cur.ID).Scan(&nBound); err != nil {
				ssoAdminRedirect(w, r, "invalid")
				return
			}
			if nBound > 0 && r.FormValue("confirm_reset") != "1" {
				ssoAdminRedirect(w, r, "needreset")
				return
			}
			if _, err := tx.Exec(ctx, `DELETE FROM sso_identities WHERE provider_id = $1::uuid`, cur.ID); err != nil {
				ssoAdminRedirect(w, r, "invalid")
				return
			}
			if _, err := tx.Exec(ctx, `DELETE FROM sso_expected WHERE provider_id = $1::uuid`, cur.ID); err != nil {
				ssoAdminRedirect(w, r, "invalid")
				return
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE sso_providers SET label=$2, issuer=$3, client_id=$4, client_secret=$5,
			prompt_login=$6, enabled=$7, updated_at=now(), updated_by=$8::uuid,
			checked_at = CASE WHEN $9 THEN NULL ELSE checked_at END, checked_fp = CASE WHEN $9 THEN '' ELSE checked_fp END,
			rev = CASE WHEN $10 THEN rev + 1 ELSE rev END
			WHERE id = $1::uuid`, cur.ID, label, issuer, clientID, encSecret, prompt, enabled, uid, changedIdentity, issuerChanged); err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
		if err := tx.Commit(ctx); err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
		if issuerChanged && nBound > 0 {
			authLog(r, true, "sso-einstellung", label, uid, "", fmt.Sprintf("issuer gewechselt: %d verbindungen gelöscht", nBound))
		}
	} else {
		if _, err := h.db.Exec(ctx, `INSERT INTO sso_providers (kind, label, issuer, client_id, client_secret, prompt_login, enabled, updated_by)
			VALUES ('oidc', $1, $2, $3, $4, $5, false, $6::uuid)`, label, issuer, clientID, encSecret, prompt, uid); err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
	}
	if have {
		ssoForgetCache(cur.ID)
	}
	authLog(r, true, "sso-einstellung", label, uid, "", "anbieter gespeichert")
	ssoAdminRedirect(w, r, "saved")
}

// ssoIssuerOK: Aussteller-Adresse – https, oder http im Firmennetz; ohne Pfadanhang außer dem Aussteller selbst.
func ssoIssuerOK(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && ssoPrivateHost(u.Hostname()))
}

// ssoLastProviderBlocks: Bei „Nur SSO“ darf der letzte angebotene Anbieter nicht abgeschaltet oder gelöscht werden.
func (h *Handler) ssoLastProviderBlocks(ctx context.Context, id string) bool {
	if !h.ssoOnlyFlag(ctx) {
		return false
	}
	offered := h.ssoOffered(ctx)
	for _, p := range offered {
		if p.ID != id {
			return false
		}
	}
	return len(offered) > 0
}

// SSOProviderDelete: POST /admin/sso/provider/{id}/delete.
func (h *Handler) SSOProviderDelete(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminGuard(w, r) {
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	p, err := h.ssoProviderByID(ctx, id)
	if err != nil || r.FormValue("confirm") != "1" {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	if h.ssoLastProviderBlocks(ctx, p.ID) {
		ssoAdminRedirect(w, r, "lastprov")
		return
	}
	release, ok := h.ssoHolderAdminGuard(w, r, ssoMod{DropProv: p.ID}) // „Nur SSO“: der letzte anmeldbare Inhaber bleibt
	if !ok {
		return
	}
	defer release()
	var n int
	_ = h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid`, p.ID).Scan(&n)
	if _, err := h.db.Exec(ctx, `DELETE FROM sso_providers WHERE id = $1::uuid`, p.ID); err != nil {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	ssoForgetCache(p.ID)
	authLog(r, true, "sso-einstellung", p.Label, getUser(r).ID, "", fmt.Sprintf("anbieter gelöscht (%d verbindungen)", n))
	ssoAdminRedirect(w, r, "deleted")
}

// SSOProviderTest: POST /admin/sso/provider/{id}/test – echter Ablauf im Testmodus (keine Sitzung, keine Verbindung).
func (h *Handler) SSOProviderTest(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminAll(r) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	h.ssoBegin(w, r, chi.URLParam(r, "id"), "test", getUser(r).ID, "")
}

// SSOSettingsSave: POST /admin/sso/settings – weitere Adressen, Ausfall-Schalter, Start aus Nextcloud.
func (h *Handler) SSOSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminGuard(w, r) {
		return
	}
	ctx := r.Context()
	var urls []string
	for _, l := range strings.Split(r.FormValue("extra_urls"), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		b := ssoCleanBase(l)
		if b == "" {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
		urls = append(urls, b)
	}
	flag := func(on bool) string {
		if on {
			return "1"
		}
		return "0"
	}
	for k, v := range map[string]string{ssoSettingExtra: strings.Join(urls, "\n"), ssoSettingOutage: flag(r.FormValue("outage_open") == "on"),
		ssoSettingNCOK: flag(r.FormValue("nextcloud") == "on")} {
		if err := h.setAppSetting(ctx, k, v); err != nil {
			ssoAdminRedirect(w, r, "invalid")
			return
		}
	}
	authLog(r, true, "sso-einstellung", "adressen", getUser(r).ID, "", "weitere adressen und schalter gespeichert")
	ssoAdminRedirect(w, r, "saved")
}

// SSOOnlySave: POST /admin/sso/only – „Nur SSO“ ein- oder ausschalten.
func (h *Handler) SSOOnlySave(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminGuard(w, r) {
		return
	}
	ctx := r.Context()
	uid := getUser(r).ID
	if r.FormValue("on") != "1" {
		_ = h.setAppSetting(ctx, ssoSettingOnly, "0")
		_ = h.setAppSetting(ctx, ssoSettingOutageSince, "")
		_ = h.setAppSetting(ctx, ssoSettingOutageFails, "")
		_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "")
		authLog(r, true, "sso-einstellung", "nur-sso", uid, "", "ausgeschaltet")
		ssoAdminRedirect(w, r, "onlyoff")
		return
	}
	if ssoEnvOff() {
		ssoAdminRedirect(w, r, "envoff")
		return
	}
	d := h.ssoAdminData(r)
	if !d.CondOffered || !d.CondSelf || !d.CondExempt {
		ssoAdminRedirect(w, r, "onlycond")
		return
	}
	_ = h.setAppSetting(ctx, ssoSettingOnly, "1")
	authLog(r, true, "sso-einstellung", "nur-sso", uid, "", "eingeschaltet")
	ssoAdminRedirect(w, r, "onlyon")
}

// ssoHolders: aktive Personen mit dem Recht system.sso in allen Abteilungen („überall“).
func (h *Handler) ssoHolders(ctx context.Context) []string {
	var out []string
	if h.rbac == nil {
		return nil
	}
	for _, id := range h.usersWithPerm(ctx, permSSO, "") {
		u, err := h.userByID(ctx, id)
		if err != nil || u == nil {
			continue
		}
		if all, _ := h.rbac.Scope(id, string(u.Role), permSSO); all {
			out = append(out, id)
		}
	}
	return out
}

// SSOExemptSave: POST /admin/sso/exempt – Ausnahme von „Nur SSO“ setzen oder entfernen.
func (h *Handler) SSOExemptSave(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminGuard(w, r) {
		return
	}
	ctx := r.Context()
	id := strings.TrimSpace(r.FormValue("user_id"))
	on := r.FormValue("on") == "1"
	if !ssoGUIDRe.MatchString(id) {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	// Rang wie mayManageAccount: Ausnahmen nur für das eigene Konto oder Konten mit niedrigerem Rang.
	target, terr := h.userByID(ctx, id)
	if target != nil {
		target.Role = target.Role.Base() // Ziel, nicht handelnde Person
	}
	if terr != nil || target == nil {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	if !h.ssoMayActOn(r, target) {
		ssoAdminRedirect(w, r, "rank")
		return
	}
	release, hok := h.holdSSOHolders(ctx)
	if hok != nil {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	defer release()
	if !on && !h.ssoHoldersOK(ctx, ssoMod{NotExempt: id}) {
		ssoAdminRedirect(w, r, "lastexempt")
		return
	}
	tag, err := h.db.Exec(ctx, `UPDATE users SET sso_password_exempt = $2 WHERE id = $1::uuid AND active AND NOT is_system_user`, id, on)
	if err != nil || tag.RowsAffected() == 0 {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	authLog(r, true, "sso-einstellung", "ausnahme", getUser(r).ID, "", fmt.Sprintf("ausnahme für %s: %v", id, on))
	if back := r.FormValue("back"); back == "/users/"+id {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	ssoAdminRedirect(w, r, "saved")
}

// ── Prüfen ───────────────────────────────────────────────────

var ssoTenantRe = regexp.MustCompile(`/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})/v2\.0$`)

// SSOProviderCheck: POST /admin/sso/provider/{id}/check – Discovery, Schlüssel, Aussteller, S256, Uhrzeit.
func (h *Handler) SSOProviderCheck(w http.ResponseWriter, r *http.Request) {
	if !h.ssoAdminGuard(w, r) {
		return
	}
	ctx := r.Context()
	p, err := h.ssoProviderByID(ctx, chi.URLParam(r, "id"))
	if err != nil {
		ssoAdminRedirect(w, r, "invalid")
		return
	}
	var items []ssoCheckItem
	ok := true
	add := func(good bool, label, note string) {
		items = append(items, ssoCheckItem{OK: good, Label: label, Note: note})
		if !good {
			ok = false
		}
	}
	e := h.ssoEffective(p)
	issuer := e.Issuer
	newGUID := p.TenantGUID
	if p.isEntra() {
		m := h.microsoftCfg()
		tenant := strings.TrimSpace(m.TenantID)
		low := strings.ToLower(tenant)
		tenantOK := tenant != "" && low != "common" && low != "organizations" && low != "consumers" && !strings.Contains(tenant, "{")
		tenantNote := ""
		if !tenantOK {
			tenantNote = "Fehlt oder ist common/organizations/consumers – bitte die Tenant-ID oder den Domänennamen der Firma eintragen."
		}
		add(tenantOK, "Tenant in den Server-Einstellungen", tenantNote)
		add(strings.TrimSpace(m.ClientID) != "", "Client-ID in den Server-Einstellungen", "")
		add(strings.TrimSpace(m.ClientSecret) != "", "Client-Secret in den Server-Einstellungen", "")
		if !ok {
			h.ssoRenderCheck(w, r, p.ID, items)
			return
		}
		d, err := ssoFetchDiscovery(ctx, strings.TrimRight(ssoEntraBase, "/")+"/"+url.PathEscape(tenant)+"/v2.0")
		if err != nil {
			add(false, "Anmeldeserver erreichbar", "Nicht erreichbar oder Tenant unbekannt.")
			h.ssoRenderCheck(w, r, p.ID, items)
			return
		}
		mm := ssoTenantRe.FindStringSubmatch(d.Issuer)
		if mm == nil || strings.Contains(d.Issuer, "{") {
			add(false, "Tenant-GUID aus der Discovery", "Die Discovery nennt keine Tenant-GUID.")
			h.ssoRenderCheck(w, r, p.ID, items)
			return
		}
		newGUID = strings.ToLower(mm[1])
		add(true, "Tenant-GUID ermittelt", newGUID)
		issuer = ssoEntraIssuer(newGUID)
		e.TenantGUID, e.Issuer = newGUID, issuer
	} else {
		add(ssoIssuerOK(issuer), "Aussteller-Adresse (https)", "")
		add(e.ClientID != "" && e.ClientSecret != "", "Client-ID und Client-Secret", "")
		if !ok {
			h.ssoRenderCheck(w, r, p.ID, items)
			return
		}
	}
	// Discovery am Aussteller selbst: genau gleicher Aussteller, S256, Schlüssel
	ctx2, cancel := context.WithTimeout(ctx, 3*ssoHTTPTimeout)
	defer cancel()
	d, err := ssoFetchDiscovery(ctx2, issuer)
	if err != nil {
		add(false, "Discovery (.well-known/openid-configuration)", "Nicht erreichbar oder nicht lesbar.")
		h.ssoRenderCheck(w, r, p.ID, items)
		return
	}
	add(true, "Discovery erreichbar", "")
	add(d.Issuer == issuer, "Aussteller stimmt genau überein", "")
	add(d.AuthURL != "" && d.TokenURL != "" && d.JWKSURI != "", "Endpunkte vollständig", "")
	add(ssoEndpointOK(issuer, d.AuthURL) && ssoEndpointOK(issuer, d.TokenURL) && ssoEndpointOK(issuer, d.JWKSURI),
		"Endpunkte nur über https und auf dem Host des Ausstellers", "")
	if len(d.CodeChallengeMethods) > 0 {
		s256 := false
		for _, m := range d.CodeChallengeMethods {
			if m == "S256" {
				s256 = true
			}
		}
		add(s256, "PKCE mit S256 wird unterstützt", "")
	} else {
		items = append(items, ssoCheckItem{OK: true, Warn: true, Label: "PKCE", Note: "Der Anbieter nennt keine Verfahren – S256 wird trotzdem verwendet."})
	}
	items = append(items, ssoCheckItem{OK: true, Warn: !d.IssParamSupported, Label: "Aussteller in der Antwort (RFC 9207)", Note: map[bool]string{true: "unterstützt – wird geprüft", false: "nicht angeboten (nur Hinweis)"}[d.IssParamSupported]})
	if d.JWKSURI != "" {
		// Ein unzulässiger Endpunkt (kein https, fremder Host) wird gar nicht erst abgerufen.
		if ssoEndpointOK(issuer, d.JWKSURI) {
			add(h.ssoCheckKeys(ctx2, d.JWKSURI), "Schlüsselsatz (JWKS) lesbar", "")
		} else {
			add(false, "Schlüsselsatz (JWKS) lesbar", "Nicht abgerufen: Die Adresse ist nicht zulässig.")
		}
	}
	if !d.Date.IsZero() {
		skew := time.Since(d.Date)
		if skew < 0 {
			skew = -skew
		}
		add(skew < ssoExpSkew, "Uhrzeit dieses Servers", fmt.Sprintf("Abweichung zum Anbieter: %d Sekunden.", int(skew.Seconds())))
	}
	add(len(h.ssoBases(ctx)) > 0, "Öffentliche Adresse eingetragen", "Ohne PDH_PUBLIC_URL (oder weitere Adresse) gibt es keine Rückkehradresse.")
	if !ok {
		h.ssoRenderCheck(w, r, p.ID, items)
		return
	}
	// Grün: Tenant-Wechsel braucht Bestätigung, dann Ergebnis speichern. Zählen und Löschen der Bindungen, das
	// Ändern des Mandanten und das Hochzählen des Stands (rev) laufen unter der Zeilensperre in einer Transaktion;
	// hat ein anderer Weg den Anbieter inzwischen geändert (rev), wird nichts gespeichert.
	tenantChanged := p.isEntra() && p.TenantGUID != "" && !strings.EqualFold(p.TenantGUID, newGUID)
	nBound := 0
	needReset := false
	if tenantChanged && r.FormValue("confirm_reset") == "1" { // „Nur SSO“: die Verbindungen dieses Anbieters fallen weg
		release, ok := h.ssoHolderAdminGuard(w, r, ssoMod{DropProv: p.ID})
		if !ok {
			return
		}
		defer release()
	}
	p.TenantGUID = newGUID
	fp := h.ssoFingerprint(p)
	if err := func() error {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		var rev int
		if err := tx.QueryRow(ctx, `SELECT rev FROM sso_providers WHERE id = $1::uuid FOR UPDATE`, p.ID).Scan(&rev); err != nil {
			return err
		}
		if rev != p.Rev {
			return errSSOProviderChanged
		}
		if tenantChanged {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid`, p.ID).Scan(&nBound); err != nil {
				return err
			}
			if nBound > 0 && r.FormValue("confirm_reset") != "1" {
				needReset = true
				return nil // zurückrollen: nichts wird gelöscht oder gespeichert
			}
			if _, err := tx.Exec(ctx, `DELETE FROM sso_identities WHERE provider_id = $1::uuid`, p.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM sso_expected WHERE provider_id = $1::uuid`, p.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE sso_providers SET tenant_guid = $2, checked_at = now(), checked_fp = $3, updated_at = now(),
			rev = CASE WHEN $4 THEN rev + 1 ELSE rev END WHERE id = $1::uuid`, p.ID, newGUID, fp, tenantChanged); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}(); err != nil {
		add(false, "Ergebnis speichern", "")
	} else if needReset {
		h.ssoRenderCheckReset(w, r, p.ID, items, nBound)
		return
	} else if tenantChanged && nBound > 0 {
		authLog(r, true, "sso-einstellung", p.Label, getUser(r).ID, "", fmt.Sprintf("tenant gewechselt: %d verbindungen gelöscht", nBound))
	}
	ssoForgetCache(p.ID)
	h.ssoRenderCheck(w, r, p.ID, items)
}

func (h *Handler) ssoCheckKeys(ctx context.Context, jwks string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwks, nil)
	if err != nil {
		return false
	}
	resp, err := ssoClient().Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var k struct {
		Keys []json.RawMessage `json:"keys"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&k) == nil && len(k.Keys) > 0
}

// ssoRenderCheckReset: Mandantenwechsel mit Verbindungen – die Seite zeigt die Prüfung und fragt nach (Haken im Prüfen-Formular).
func (h *Handler) ssoRenderCheckReset(w http.ResponseWriter, r *http.Request, id string, items []ssoCheckItem, n int) {
	d := h.ssoAdminData(r)
	d.CheckFor, d.Checks, d.ResetFor, d.ResetN = id, items, id, n
	d.Msg = ssoAdminMsgs["needreset"]
	h.render(w, "sso_admin", d)
}

func (h *Handler) ssoRenderCheck(w http.ResponseWriter, r *http.Request, id string, items []ssoCheckItem) {
	d := h.ssoAdminData(r)
	d.CheckFor, d.Checks = id, items
	h.render(w, "sso_admin", d)
}
