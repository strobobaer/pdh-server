package web

// Schutz vor dem Aussperren bei „Nur SSO“ (Korrekturrunde 2, Muss 2; Sicherheitsprüfung Punkt 3): Jede Änderung,
// die das Recht system.sso (überall) oder die Anmeldefähigkeit eines Inhabers wegnehmen kann, wird vorher gegen den
// Stand NACH der Änderung geprüft. Bei „Nur SSO“ muss danach immer mindestens ein Notzugang bleiben: aktiv, kein
// Systembenutzer, system.sso überall, Ausnahme von „Nur SSO“ UND ein Kennwort. Eine Bindung allein reicht dafür
// nicht – fällt der Anbieter aus, käme sonst niemand mehr an die Einstellungen. Als „per SSO anmeldbar“ (Login)
// zählen nur Bindungen an Anbieter, die wirklich angeboten werden (eingeschaltet, vollständig, geprüft).
// Prüfung und Änderung laufen unter einer gemeinsamen Sitzungssperre (pg_advisory_lock), damit zwei gleichzeitige
// Änderungen nicht beide „es bleibt noch einer“ sehen.

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// ssoMod beschreibt eine geplante Änderung.
type ssoMod struct {
	DropUser     string            // dieses Konto fällt weg (deaktiviert, gelöscht, Systembenutzer)
	NotExempt    string            // dieses Konto verliert die Ausnahme von „Nur SSO“
	Unbind       string            // dieses Konto verliert die Bindung an UnbindProvider
	UnbindProv   string            // … an diesen Anbieter ("" = alle)
	DropProv     string            // dieser Anbieter fällt für alle weg (gelöscht, abgeschaltet, Aussteller gewechselt)
	NewRole      map[string]string // Konto → neue Rolle (Schlüssel)
	RoleKey      string            // Rolle, die Rechte verliert
	RoleDropSSO  bool              // … nur system.sso
	RoleDropAdm  bool              // … nur system.admin (Bereichsadministrator)
	RoleDropAll  bool              // … alle Rechte (Rolle gelöscht oder Abteilung gesetzt)
	UserDropSSO  string            // Konto, dessen Einzelrecht system.sso verloren geht (Entzug, Verbot, Abteilung)
	UserDeny     bool              // … als ausdrückliches Verbot (gilt auch gegen den Bereichsadministrator)
	UserDropAdm  string            // Konto, dessen Einzelrecht system.admin (Bereichsadministrator) verloren geht
	ignoreOnlyOn bool              // nur Tests: auch prüfen, wenn „Nur SSO“ aus ist
}

type ssoHolderRow struct {
	ID, Role          string
	OvSSO, OvAdm      string // "" kein Einzelrecht, "all" überall erlaubt, "other" Verbot oder nur eine Abteilung, "deny" Verbot
	Exempt, HasPass   bool
	Bindings          int
	BoundToUnbindProv int
}

// ssoHoldsAll: system.sso überall – wie rbac.Scope (Einzelrecht vor Rolle, Bereichsadministrator kommt hinzu).
func ssoHoldsAll(ovSSO, ovAdm string, roleSSO, roleAdm bool) bool {
	all := false
	switch ovSSO {
	case "all":
		all = true
	case "":
		all = roleSSO
	}
	if all || ovSSO == "deny" {
		return all
	}
	switch ovAdm {
	case "all":
		return true
	case "":
		return roleAdm
	}
	return false
}

// ssoHolderCount: Inhaber von system.sso (überall) nach einer Änderung.
type ssoHolderCount struct {
	Break int // Notzugang: Ausnahme von „Nur SSO“ mit Kennwort
	Login int // anmeldbar: Notzugang oder an einen angebotenen Anbieter gebunden
}

// ssoHoldersAfter zählt die Notzugänge nach der Änderung mod. Bei einem Lesefehler: -1 (gilt als „keiner“).
func (h *Handler) ssoHoldersAfter(ctx context.Context, mod ssoMod) int {
	return h.ssoHolderCounts(ctx, mod).Break
}

// ssoHolderCounts zählt Notzugänge und anmeldbare Inhaber nach der Änderung mod. Bei einem Lesefehler: beide -1.
func (h *Handler) ssoHolderCounts(ctx context.Context, mod ssoMod) ssoHolderCount {
	fail := ssoHolderCount{Break: -1, Login: -1}
	// Nur Bindungen an angebotene Anbieter zählen (eingeschaltet, vollständig, bei Microsoft geprüft).
	var offered []string
	for _, p := range h.ssoOffered(ctx) {
		if p.ID != mod.DropProv {
			offered = append(offered, p.ID)
		}
	}
	if offered == nil {
		offered = []string{}
	}
	type roleHas struct{ sso, adm bool }
	roles := map[string]roleHas{}
	rr, err := h.db.Query(ctx, `SELECT r.key, bool_or(p.key = 'system.sso'), bool_or(p.key = 'system.admin')
		FROM roles r JOIN role_permissions rp ON rp.role_id = r.id AND rp.department_id IS NULL
		JOIN permissions p ON p.id = rp.permission_id AND p.key IN ('system.sso', 'system.admin') GROUP BY r.key`)
	if err != nil {
		return fail
	}
	for rr.Next() {
		var k string
		var a, b bool
		if rr.Scan(&k, &a, &b) == nil {
			roles[k] = roleHas{a, b}
		}
	}
	rr.Close()
	rows, err := h.db.Query(ctx, `
		SELECT u.id::text, u.role, u.sso_password_exempt, coalesce(u.password_hash, '') <> '',
		       (SELECT count(*) FROM sso_identities si WHERE si.user_id = u.id AND si.provider_id::text = ANY($2::text[])),
		       (SELECT count(*) FROM sso_identities si WHERE si.user_id = u.id AND si.provider_id::text = ANY($2::text[]) AND si.provider_id::text = $1),
		       coalesce((SELECT CASE WHEN up.granted AND up.department_id IS NULL THEN 'all' WHEN NOT up.granted THEN 'deny' ELSE 'other' END
		                 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id WHERE up.user_id = u.id AND p.key = 'system.sso' LIMIT 1), ''),
		       coalesce((SELECT CASE WHEN up.granted AND up.department_id IS NULL THEN 'all' ELSE 'other' END
		                 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id WHERE up.user_id = u.id AND p.key = 'system.admin' LIMIT 1), '')
		FROM users u WHERE u.active AND NOT u.is_system_user`, mod.UnbindProv, offered)
	if err != nil {
		return fail
	}
	defer rows.Close()
	var n ssoHolderCount
	for rows.Next() {
		var u ssoHolderRow
		if rows.Scan(&u.ID, &u.Role, &u.Exempt, &u.HasPass, &u.Bindings, &u.BoundToUnbindProv, &u.OvSSO, &u.OvAdm) != nil {
			return fail
		}
		if u.ID == mod.DropUser {
			continue
		}
		role := u.Role
		if nr, ok := mod.NewRole[u.ID]; ok {
			role = nr
		}
		rh := roles[role]
		if mod.RoleKey != "" && role == mod.RoleKey {
			if mod.RoleDropAll {
				rh = roleHas{}
			} else {
				if mod.RoleDropSSO {
					rh.sso = false
				}
				if mod.RoleDropAdm {
					rh.adm = false
				}
			}
		}
		ovSSO, ovAdm := u.OvSSO, u.OvAdm
		if mod.UserDropSSO == u.ID {
			ovSSO = "other"
			if mod.UserDeny {
				ovSSO = "deny"
			}
		}
		if mod.UserDropAdm == u.ID {
			ovAdm = "other"
		}
		if !ssoHoldsAll(ovSSO, ovAdm, rh.sso, rh.adm) {
			continue
		}
		exempt, bound := u.Exempt, u.Bindings // Bindungen des weggefallenen Anbieters (DropProv) sind schon nicht gezählt
		if mod.NotExempt == u.ID {
			exempt = false
		}
		if mod.Unbind == u.ID {
			if mod.UnbindProv == "" {
				bound = 0
			} else {
				bound -= u.BoundToUnbindProv
			}
		}
		if exempt && u.HasPass {
			n.Break++
		}
		if (exempt && u.HasPass) || bound > 0 {
			n.Login++
		}
	}
	if rows.Err() != nil {
		return fail
	}
	return n
}

// ssoHolderHold: ein Halter je Prozess (wie holdConstruction), die Sitzungssperre gilt für alle Server der Datenbank.
var ssoHolderHold = make(chan struct{}, 1)

// holdSSOHolders nimmt die Sperre und gibt die Freigabe zurück; sie ist bis zum Ende der Änderung zu halten.
func (h *Handler) holdSSOHolders(ctx context.Context) (func(), error) {
	select {
	case ssoHolderHold <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		<-ssoHolderHold
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('pdh_sso_holders'))`); err != nil {
		_ = conn.Conn().Close(context.Background())
		conn.Release()
		<-ssoHolderHold
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtext('pdh_sso_holders'))`); err != nil {
				_ = conn.Conn().Close(uctx)
			}
			conn.Release()
			<-ssoHolderHold
		})
	}, nil
}

// ssoHolderGuard: Vor einer Änderung, die Inhaber betreffen kann. Nimmt die Sperre, prüft den Stand danach und
// antwortet bei Ablehnung selbst (409). ok=true: weitermachen und release() nach dem Schreiben aufrufen
// (am einfachsten per defer). Bei „Nur SSO“ aus wird nur gesperrt, nicht gezählt.
func (h *Handler) ssoHolderGuard(w http.ResponseWriter, ctx context.Context, mod ssoMod) (release func(), ok bool) {
	if h.db == nil {
		return func() {}, true
	}
	release, err := h.holdSSOHolders(ctx)
	if err != nil {
		http.Error(w, "bitte noch einmal versuchen", http.StatusServiceUnavailable)
		return func() {}, false
	}
	if !h.ssoHoldersOK(ctx, mod) {
		release()
		http.Error(w, ssoAdminMsgs["lastexempt"], http.StatusConflict)
		return func() {}, false
	}
	return release, true
}

// ssoHolderAdminGuard: wie ssoHolderGuard, antwortet aber für die Seite /admin/sso mit einer Weiterleitung samt Meldung.
func (h *Handler) ssoHolderAdminGuard(w http.ResponseWriter, r *http.Request, mod ssoMod) (release func(), ok bool) {
	if h.db == nil {
		return func() {}, true
	}
	release, err := h.holdSSOHolders(r.Context())
	if err != nil {
		ssoAdminRedirect(w, r, "invalid")
		return func() {}, false
	}
	if !h.ssoHoldersOK(r.Context(), mod) {
		release()
		ssoAdminRedirect(w, r, "lastexempt")
		return func() {}, false
	}
	return release, true
}

// ssoHoldersOK: „Nur SSO“ aus, oder nach der Änderung bleibt mindestens ein Notzugang (Ausnahme mit Kennwort und
// system.sso überall). War vorher schon keiner da, macht die Änderung es nicht schlimmer und wird nicht blockiert
// (sonst ließe sich nichts mehr ändern – „Nur SSO“ lässt sich dann aber auch nicht einschalten, CondExempt).
// Nur unter der Sperre (holdSSOHolders) aufrufen, die bis nach dem Schreiben gehalten wird.
func (h *Handler) ssoHoldersOK(ctx context.Context, mod ssoMod) bool {
	if !(h.ssoOnlyFlag(ctx) || mod.ignoreOnlyOn) {
		return true
	}
	after := h.ssoHoldersAfter(ctx, mod)
	if after >= 1 {
		return true
	}
	return h.ssoHoldersAfter(ctx, ssoMod{}) == 0
}
