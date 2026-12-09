package web

// Anmeldung per SSO: Mein Konto (verbinden, Bindung lösen) und die Benutzerverwaltung (Bindung lösen, Ausnahme).

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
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
	if rows, err := h.db.Query(ctx, `SELECT provider_id::text, display_name, email_at_bind, bound_via, created_at, last_login_at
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
	h.ssoBegin(w, r, r.FormValue("provider"), "link", u.ID, "")
}

// SSOAccountUnlink: POST /account/sso/unlink – die eigene Bindung lösen.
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
	h.ssoUnbind(r, u.ID, r.FormValue("provider"), u.ID)
	http.Redirect(w, r, "/account?sso=entbunden", http.StatusSeeOther)
}

func (h *Handler) ssoUnbind(r *http.Request, userID, providerID, actor string) bool {
	if !ssoGUIDRe.MatchString(providerID) {
		return false
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM sso_identities WHERE user_id = $1::uuid AND provider_id = $2::uuid`, userID, providerID)
	if err != nil || tag.RowsAffected() == 0 {
		return false
	}
	authLog(r, true, "sso-bindung", providerID, userID, "", fmt.Sprintf("bindung gelöst durch %s", actor))
	return true
}

// SSOUserUnlink: POST /users/{id}/sso/unlink – Bindung einer anderen Person lösen: mit dem Recht „Anmeldung per SSO
// einrichten“ (überall) oder wer das Konto verwalten darf (Rang über dem Konto, wie mayGrant).
func (h *Handler) SSOUserUnlink(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	target, err := h.users.GetByID(r.Context(), id)
	if err != nil || target == nil || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_, _, manage, self := h.userAccess(r, id, string(target.Role))
	if !self && !manage && !h.ssoAdminAll(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.Mirror().On {
		http.Redirect(w, r, "/users/"+id+"?msg="+url.QueryEscape("Am Spiegelserver nur lesbar."), http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	msg := "Bindung gelöst."
	if !h.ssoUnbind(r, id, r.FormValue("provider"), getUser(r).ID) {
		msg = "Keine Bindung gefunden."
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
	d.SSOCanExempt = h.ssoAdminAll(r)
	d.SSOCanUnlink = manage || d.SSOCanExempt
	d.SSOExempt = h.ssoExempt(ctx, u)
	d.SSOOnly = h.ssoOnlyFlag(ctx)
	d.ShowSSO = len(bound) > 0 || d.SSOCanExempt || d.SSOOnly
	_ = strings.TrimSpace
}

func (h *Handler) ssoAccountMessage(r *http.Request) string {
	switch c := r.URL.Query().Get("sso"); c {
	case "verbunden":
		return "Das Konto ist jetzt mit dem Anbieter verbunden."
	case "entbunden":
		return "Die Verbindung wurde gelöst."
	case "":
		return ""
	default:
		return ssoMessages[c]
	}
}
