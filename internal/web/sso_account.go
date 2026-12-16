package web

// Anmeldung per SSO: Mein Konto (verbinden, Bindung lösen) und die Benutzerverwaltung (Bindung lösen, Ausnahme).

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// ssoAccountRow: eine Zeile der Karte „Anmeldung per SSO“ – ein Anbieter mit oder ohne Bindung der Person.
type ssoAccountRow struct {
	ProviderID, Label, Kind string
	Bound, Offered          bool
	Identity, Since, Last   string
	Via                     string
}

// ssoAccountRows: die Bindungen der Person und die angebotenen Anbieter, an die sie noch nicht gebunden ist.
func (h *Handler) ssoAccountRows(ctx context.Context, uid string) []ssoAccountRow {
	if h.db == nil {
		return nil
	}
	all, err := h.ssoProviders(ctx)
	if err != nil {
		return nil
	}
	offered := map[string]bool{}
	for _, o := range h.ssoOffered(ctx) {
		offered[o.ID] = true
	}
	type bind struct {
		name, mail, via string
		at              time.Time
		last            *time.Time
	}
	binds := map[string]bind{}
	if rows, err := h.db.Query(ctx, `SELECT provider_id::text, display_name, ''::text, bound_via, created_at, last_login_at
		FROM sso_identities WHERE user_id = $1::uuid`, uid); err == nil {
		for rows.Next() {
			var pid string
			var b bind
			if rows.Scan(&pid, &b.name, &b.mail, &b.via, &b.at, &b.last) == nil {
				binds[pid] = b
			}
		}
		rows.Close()
	}
	var out []ssoAccountRow
	for _, p := range all {
		b, bound := binds[p.ID]
		if !bound && !offered[p.ID] {
			continue
		}
		row := ssoAccountRow{ProviderID: p.ID, Label: p.Label, Kind: p.Kind, Bound: bound, Offered: offered[p.ID]}
		if bound {
			row.Identity = firstNonEmpty(b.mail, b.name)
			if b.name != "" && b.mail != "" && b.name != b.mail {
				row.Identity = b.name + " – " + b.mail
			}
			row.Since = b.at.Local().Format("02.01.2006")
			if b.last != nil {
				row.Last = b.last.Local().Format("02.01.2006 15:04")
			}
			row.Via = b.via
		}
		out = append(out, row)
	}
	return out
}

// SSOAccountLink: POST /account/sso/link – das eigene Konto mit dem Anbieter verbinden (nur für sich selbst).
// Nur aus einer frischen Sitzung mit Kennwort oder SSO oder nach erneuter Kennworteingabe (sso_reauth.go).
func (h *Handler) SSOAccountLink(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if foreignSite(r) || u == nil || u.ID == "" || u.IsSystemUser {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Redirect(w, r, "/account?sso=spiegel", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	if !h.ssoReauth(r, u) {
		http.Redirect(w, r, "/account?sso=bestaetigen", http.StatusSeeOther)
		return
	}
	h.ssoBegin(w, r, r.FormValue("provider"), "link", u.ID, "")
}

// SSOAccountUnlink: POST /account/sso/unlink – die eigene Bindung lösen (Bestätigung wie beim Verbinden).
func (h *Handler) SSOAccountUnlink(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if foreignSite(r) || u == nil || u.ID == "" {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Redirect(w, r, "/account?sso=spiegel", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	if !h.ssoReauth(r, u) {
		http.Redirect(w, r, "/account?sso=bestaetigen", http.StatusSeeOther)
		return
	}
	code := "entbunden"
	switch h.ssoUnbind(r, u.ID, r.FormValue("provider"), u) {
	case ssoUnbindLast:
		code = "letzte"
	case ssoUnbindNone:
		code = "keinebindung"
	}
	http.Redirect(w, r, "/account?sso="+code, http.StatusSeeOther)
}

// Ergebnis von ssoUnbind.
const (
	ssoUnbindDone = iota
	ssoUnbindNone // keine Bindung gefunden (oder Fehler)
	ssoUnbindLast // abgelehnt: „Nur SSO“, sonst bliebe niemand, der die Anmeldung per SSO einrichten darf
)

// ssoUnbind löst die Bindung. Unter der Sperre der Inhaber (sso_holders.go) wird vorher geprüft, dass bei „Nur SSO“
// danach noch jemand mit dem Recht „Anmeldung per SSO einrichten“ hereinkommt.
func (h *Handler) ssoUnbind(r *http.Request, userID, providerID string, actor *users.User) int {
	if !ssoGUIDRe.MatchString(providerID) {
		return ssoUnbindNone
	}
	ctx := r.Context()
	release, err := h.holdSSOHolders(ctx)
	if err != nil {
		return ssoUnbindNone
	}
	defer release()
	if !h.ssoHoldersOK(ctx, ssoMod{Unbind: userID, UnbindProv: providerID}) {
		return ssoUnbindLast
	}
	tag, err := h.db.Exec(ctx, `DELETE FROM sso_identities WHERE user_id = $1::uuid AND provider_id = $2::uuid`, userID, providerID)
	if err != nil || tag.RowsAffected() == 0 {
		return ssoUnbindNone
	}
	actorID := ""
	if actor != nil {
		actorID = actor.ID
	}
	authLog(r, true, "sso-bindung", providerID, userID, "", fmt.Sprintf("bindung gelöst durch %s", actorID))
	label := providerID
	if p, err := h.ssoProviderByID(ctx, providerID); err == nil {
		label = p.Label
	}
	h.ssoNotifyPerson(ctx, userID, ssoNoticeUnbound(label, ssoActorName(actor)))
	return ssoUnbindDone
}

// SSOUserUnlink: POST /users/{id}/sso/unlink – Bindung lösen. Die eigene: mit Bestätigung wie unter „Mein Konto“.
// Die einer anderen Person: wer das Konto verwalten darf oder „Anmeldung per SSO einrichten“ (überall) hat – in
// beiden Fällen nur bei niedrigerem Rang (wie mayManageAccount).
func (h *Handler) SSOUserUnlink(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, err := h.users.GetByID(r.Context(), id)
	if err != nil || target == nil || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_, _, manage, self := h.userAccess(r, id, string(target.Role))
	if !self && !manage && !(h.ssoAdminAll(r) && h.ssoMayActOn(r, target)) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Redirect(w, r, "/users/"+id+"?msg="+url.QueryEscape("Am Spiegelserver nur lesbar."), http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	if self && !h.ssoReauth(r, target) {
		http.Redirect(w, r, "/users/"+id+"?msg="+url.QueryEscape(ssoAdminMsgs["reauth"])+"#user-sso", http.StatusSeeOther)
		return
	}
	msg := "Bindung gelöst."
	switch h.ssoUnbind(r, id, r.FormValue("provider"), getUser(r)) {
	case ssoUnbindNone:
		msg = "Keine Bindung gefunden."
	case ssoUnbindLast:
		msg = ssoAdminMsgs["lastexempt"]
	}
	http.Redirect(w, r, "/users/"+id+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// ssoUserCard: Daten für den Abschnitt „Anmeldung per SSO“ in der Benutzerverwaltung.
func (h *Handler) ssoUserCard(r *http.Request, d *UserDetailData, u string, manage bool) {
	if h.db == nil {
		return
	}
	ctx := r.Context()
	rows := h.ssoAccountRows(ctx, u)
	var bound []ssoAccountRow
	for _, row := range rows {
		if row.Bound {
			bound = append(bound, row)
		}
	}
	d.SSORows = bound
	self := getUser(r).ID == u
	outranks := self
	if !self {
		if t, err := h.userByID(ctx, u); err == nil && t != nil {
			outranks = h.ssoMayActOn(r, t)
		}
	}
	// Ausnahme setzen und fremde Bindungen lösen nur bei niedrigerem Rang (wie mayManageAccount)
	d.SSOCanExempt = h.ssoAdminAll(r) && outranks
	d.SSOCanUnlink = manage || self || d.SSOCanExempt
	d.SSOSelf = self
	d.SSOFresh = h.freshLogin(r, getUser(r))
	d.SSOExempt = h.ssoExempt(ctx, u)
	d.SSOOnly = h.ssoOnlyFlag(ctx)
	d.ShowSSO = len(bound) > 0 || d.SSOCanExempt || d.SSOOnly
	if d.SSOCanExempt && (manage || getUser(r).ID == u) && !d.User.IsSystemUser {
		d.SSOExpect = h.ssoExpectRows(ctx, u, bound)
	}
}

// ssoExpectRow: ein Anbieter, an den die Person noch nicht gebunden ist, mit ihrer Vormerkung (falls vorhanden).
type ssoExpectRow struct {
	ProviderID, Label string
	Kinds             []ssoKindOpt
	Kind, Value       string // vorhandene Vormerkung
}

type ssoKindOpt struct{ Key, Label string }

var ssoExpectedLabels = map[string]string{
	ssoExpOID:   "Objekt-ID (Entra)",
	ssoExpUPN:   "Benutzerprinzipalname (UPN)",
	ssoExpSub:   "Kennung beim Anbieter (sub)",
	ssoExpEmail: "bestätigte E-Mail-Adresse",
}

// ssoExpectRows: alle Anbieter ohne Bindung dieser Person, mit der vorhandenen Vormerkung.
func (h *Handler) ssoExpectRows(ctx context.Context, uid string, bound []ssoAccountRow) []ssoExpectRow {
	all, err := h.ssoProviders(ctx)
	if err != nil {
		return nil
	}
	isBound := map[string]bool{}
	for _, b := range bound {
		isBound[b.ProviderID] = true
	}
	have := map[string][2]string{}
	if rows, err := h.db.Query(ctx, `SELECT provider_id::text, kind, value FROM sso_expected WHERE user_id = $1::uuid
		AND created_at >= now() - $2::interval`, uid, ssoExpectedTTLSQL); err == nil {
		for rows.Next() {
			var pid, k, v string
			if rows.Scan(&pid, &k, &v) == nil {
				have[pid] = [2]string{k, v}
			}
		}
		rows.Close()
	}
	var out []ssoExpectRow
	for _, p := range all {
		if isBound[p.ID] {
			continue
		}
		row := ssoExpectRow{ProviderID: p.ID, Label: p.Label, Kind: have[p.ID][0], Value: have[p.ID][1]}
		for _, k := range ssoExpectedKinds(p) {
			row.Kinds = append(row.Kinds, ssoKindOpt{Key: k, Label: ssoExpectedLabels[k]})
		}
		out = append(out, row)
	}
	return out
}

// SSOUserExpected: POST /users/{id}/sso/expected – eine erwartete Kennung vormerken oder die Vormerkung entfernen.
// Nur mit „Anmeldung per SSO einrichten“ (überall) und nur für Konten, die man verwalten darf (Rang wie mayGrant).
// Die erste Anmeldung mit genau dieser Kennung verbindet das Konto einmal; danach zählt nur die Bindung.
func (h *Handler) SSOUserExpected(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, err := h.users.GetByID(r.Context(), id)
	if err != nil || target == nil || foreignSite(r) || !h.ssoAdminAll(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if _, _, manage, self := h.userAccess(r, id, string(target.Role)); !manage && !self {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := func(code string) {
		http.Redirect(w, r, "/users/"+id+"?msg="+url.QueryEscape(ssoAdminMsgs[code])+"#user-sso", http.StatusSeeOther)
	}
	if h.Mirror().On {
		back("mirror")
		return
	}
	if target.IsSystemUser {
		back("invalid")
		return
	}
	_ = r.ParseForm()
	ctx := r.Context()
	p, err := h.ssoProviderByID(ctx, r.FormValue("provider"))
	if err != nil {
		back("invalid")
		return
	}
	actor := getUser(r).ID
	if r.FormValue("delete") == "1" {
		if _, err := h.db.Exec(ctx, `DELETE FROM sso_expected WHERE provider_id = $1::uuid AND user_id = $2::uuid`, p.ID, id); err != nil {
			back("invalid")
			return
		}
		authLog(r, true, "sso-vormerkung", p.Label, id, "", "vormerkung entfernt durch "+actor)
		back("expdel")
		return
	}
	// Eine Vormerkung öffnet einen Anmeldeweg: wie Verbinden nur mit Bestätigung (frische Sitzung oder Kennwort).
	if !h.ssoReauth(r, getUser(r)) {
		back("reauth")
		return
	}
	// Abgelaufene Vormerkungen (ssoExpectedTTL) gelten nicht mehr und blockieren keine Kennung.
	if _, err := h.db.Exec(ctx, `DELETE FROM sso_expected WHERE created_at < now() - $1::interval`, ssoExpectedTTLSQL); err != nil {
		back("invalid")
		return
	}
	kind := r.FormValue("kind")
	allowed := false
	for _, k := range ssoExpectedKinds(p) {
		allowed = allowed || k == kind
	}
	value, ok := ssoNormExpected(kind, r.FormValue("value"))
	if !allowed || !ok {
		back("invalid")
		return
	}
	// Schon gebunden? Dann bräuchte es keine Vormerkung; eine schon fremd gebundene Kennung wird nie vorgemerkt.
	var n int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid AND user_id = $2::uuid`, p.ID, id).Scan(&n); err != nil {
		back("invalid")
		return
	}
	if n > 0 {
		back("expbound")
		return
	}
	if kind == ssoExpOID || kind == ssoExpSub {
		if err := h.db.QueryRow(ctx, `SELECT count(*) FROM sso_identities WHERE provider_id = $1::uuid AND lower(subject) = lower($2)`, p.ID, value).Scan(&n); err != nil {
			back("invalid")
			return
		}
		if n > 0 {
			back("exptaken")
			return
		}
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO sso_expected (provider_id, user_id, kind, value, created_by) VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid)
		ON CONFLICT (provider_id, user_id) DO UPDATE SET kind = EXCLUDED.kind, value = EXCLUDED.value, created_by = EXCLUDED.created_by, created_at = now()
		WHERE NOT EXISTS (SELECT 1 FROM sso_expected o WHERE o.provider_id = EXCLUDED.provider_id AND o.kind = EXCLUDED.kind AND o.value = EXCLUDED.value AND o.user_id <> EXCLUDED.user_id)`,
		p.ID, id, kind, value, actor)
	if err != nil {
		if assetLinkIsUnique(err) { // Eindeutigkeit (Anbieter, Art, Kennung)
			back("exptaken")
			return
		}
		back("invalid")
		return
	}
	if tag.RowsAffected() == 0 {
		back("exptaken")
		return
	}
	authLog(r, true, "sso-vormerkung", p.Label, id, "", fmt.Sprintf("kennung (%s) vorgemerkt durch %s", kind, actor))
	back("expected")
}

func (h *Handler) ssoAccountMessage(r *http.Request) string {
	switch c := r.URL.Query().Get("sso"); c {
	case "verbunden":
		return "Das Konto ist jetzt mit dem Anbieter verbunden."
	case "entbunden":
		return "Die Verbindung wurde gelöst."
	case "keinebindung":
		return "Keine Bindung gefunden."
	case "letzte":
		return ssoAdminMsgs["lastexempt"]
	case "bestaetigen":
		return ssoAdminMsgs["reauth"]
	case "":
		return ""
	default:
		return ssoMessages[c]
	}
}
