package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/middleware"
)

// Schnittstelle /api/v1: Was die Oberfläche nur mit einem Recht anbietet, verlangt dasselbe Recht
// auch dort. Die Regeln je Weg stehen in gateRules (perm_gate.go); hier stehen die Prüfungen, die
// den Inhalt der Anfrage oder den Datensatz brauchen. Jeder schreibende Weg hat eine Regel oder
// einen begründeten Eintrag in apiV1OpenWrites (api_v1_routes_test.go).

// GuardAPI hängt die Prüfer in die Module ein (main.go, vor Routes()). Ohne sie lehnen die Module ab.
func (h *Handler) GuardAPI(u *users.Handler, i *infrastructure.Handler, t *timetracking.Handler, a *attachments.Handler) {
	u.ReadAllowed, u.RegisterAllowed, u.DeactivateAllowed = h.apiUserRead, h.apiUserRegister, h.apiUserDeactivate
	i.ParentAllowed = h.apiInfraParent
	t.DeleteOtherAllowed = h.apiTimeDeleteOther
	a.WriteAllowed = h.apiAttachmentWrite
	middleware.SetAccountCheck(h.apiAccount)
}

const apiNoPerm = "keine berechtigung"

// apiReq: Anfrage mit der angemeldeten Person für getUser, hasPerm und hasPermRec. Auf den Seiten
// steht sie schon im Kontext; an der Schnittstelle kennt middleware.Auth nur die Kennung. Geladen
// wird der aktive Benutzer aus der Datenbank – Rolle und Rechte gelten nach seinem jetzigen Stand.
// code 0 = gefunden, sonst Code und Text (noPerm bei unbekannt oder nicht aktiv).
func (h *Handler) apiReq(r *http.Request, noPerm string) (req *http.Request, code int, msg string) {
	if _, ok := r.Context().Value("user").(*users.User); ok {
		return r, 0, ""
	}
	uid, _ := r.Context().Value(middleware.UserIDKey).(string)
	if uid == "" || (h.users == nil && h.userByIDFn == nil) {
		return nil, http.StatusForbidden, noPerm
	}
	u, err := h.userByID(r.Context(), uid)
	switch {
	case errors.Is(err, pgx.ErrNoRows): // unbekannt oder nicht mehr aktiv
		return nil, http.StatusForbidden, noPerm
	case err != nil || u == nil:
		componentLog("rechte").Error().Err(err).Msg("person der anfrage laden")
		return nil, http.StatusInternalServerError, "angemeldete person nicht lesbar"
	}
	return r.WithContext(context.WithValue(r.Context(), "user", u)), 0, ""
}

// ── Benutzer: dieselben Regeln wie in der Benutzerverwaltung (UserSaveWeb, UserDeactivateWeb) ──

// apiUserRead: alle Konten und fremde Konten nur mit „Benutzer verwalten“, das eigene immer.
func (h *Handler) apiUserRead(r *http.Request, id string) (int, string) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, msg
	}
	if (id != "" && id == getUser(req).ID) || h.canManageUsers(req) {
		return 0, ""
	}
	return http.StatusForbidden, apiNoPerm
}

// apiUserRegister: neues Konto nur mit „Benutzer verwalten“ und einer Rolle unter der eigenen; die
// Admin-Rolle vergeben nur Administratoren. Anders als im Formular ist das Passwort freiwillig.
func (h *Handler) apiUserRegister(r *http.Request, in *users.CreateUserInput) (int, string) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, msg
	}
	if !h.canManageUsers(req) {
		return http.StatusForbidden, apiNoPerm
	}
	for _, s := range []*string{&in.Username, &in.Email, &in.FirstName, &in.LastName, &in.NextcloudUserID, &in.Department, &in.Phone} {
		*s = strings.TrimSpace(*s)
	}
	in.Role = users.Role(strings.TrimSpace(string(in.Role)))
	if in.Username == "" || in.Email == "" || in.FirstName == "" || in.LastName == "" {
		return http.StatusBadRequest, "vorname, nachname, benutzername und e-mail sind pflichtfelder"
	}
	if in.Role == "" {
		return http.StatusBadRequest, "bitte eine rolle angeben"
	}
	if !h.outranksRole(req, string(in.Role)) {
		return http.StatusForbidden, "keine berechtigung für diese rolle"
	}
	if in.Role == users.RoleAdmin && !h.actorIsAdmin(req) {
		return http.StatusForbidden, "nur administratoren dürfen die admin-rolle vergeben"
	}
	in.RFIDUID = optionalID(derefOr(in.RFIDUID, ""))
	in.ManagerID = optionalID(derefOr(in.ManagerID, ""))
	if in.ManagerID != nil && !bareUUIDRe.MatchString(*in.ManagerID) {
		return http.StatusBadRequest, "ungültiger vorgesetzter"
	}
	return 0, ""
}

// apiUserDeactivate: nur mit „Benutzer verwalten“ und nur Konten mit niedrigerem Rang.
func (h *Handler) apiUserDeactivate(r *http.Request, id string) (int, string) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, msg
	}
	if !h.canManageUsers(req) {
		return http.StatusForbidden, apiNoPerm
	}
	if !bareUUIDRe.MatchString(id) {
		return http.StatusNotFound, "benutzer nicht gefunden"
	}
	target, err := h.userByID(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return http.StatusNotFound, "benutzer nicht gefunden"
	}
	if err != nil || target == nil {
		componentLog("rechte").Error().Err(err).Msg("konto zum deaktivieren laden")
		return http.StatusInternalServerError, "benutzer nicht lesbar"
	}
	if !h.outranksRole(req, string(target.Role)) {
		return http.StatusForbidden, "keine berechtigung, diesen benutzer zu deaktivieren"
	}
	return 0, ""
}

// ── Infrastruktur, Zeiten, Anhänge ──

// apiInfraParent: Element anlegen wie InfraCreate – Recht am übergeordneten Element, ganz oben nur
// mit dem Recht überall.
func (h *Handler) apiInfraParent(r *http.Request, parentID string) (int, string) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, msg
	}
	if parentID != "" && !bareUUIDRe.MatchString(parentID) {
		return http.StatusBadRequest, "ungültiges übergeordnetes element"
	}
	if err := h.infraParentAllowed(req, parentID); err != nil {
		return http.StatusForbidden, err.Error()
	}
	return 0, ""
}

// apiTimeDeleteOther: fremde Zeitbuchung löschen wie TimeDeleteWeb – „Zeiten aller sehen“ in der
// Abteilung der Buchung. Eigene Buchungen fragt das Modul nicht.
func (h *Handler) apiTimeDeleteOther(r *http.Request, id string) bool {
	req, code, _ := h.apiReq(r, apiNoPerm)
	if code != 0 || h.db == nil || !bareUUIDRe.MatchString(id) {
		return false
	}
	cur, err := readTimeEntryCur(r.Context(), h.db, id, false)
	return err == nil && h.mayEditOtherTime(req, cur)
}

// apiAttachmentWrite: Datei an einen Datensatz hängen und Datensatzbild setzen – wer es auf der Seite
// des Datensatzes darf. Nur Arten, die eine solche Seite haben, und nur Kennungen in der üblichen
// Schreibweise (beides wird Teil des Dateipfads).
func (h *Handler) apiAttachmentWrite(r *http.Request, refType, refID string) (int, string) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, msg
	}
	if !bareUUIDRe.MatchString(refID) {
		return http.StatusBadRequest, "ungültiger datensatz"
	}
	ok := false
	switch refType {
	case "ticket", "fault", "task", "maintenance_task", "project", "kvp":
		ok = true // wer den Vorgang sieht; die Sicht prüft APIDepartmentScope
	case setupRef:
		ok = h.setupCan(req, permSetupEdit, refID)
	case "infrastructure":
		ok = h.canViewInfra(req)
	case "inventory":
		ok = h.canSeePart(req, refID)
	case "storage":
		ok = h.canSeeStorage(req, refID)
	case "business_partner":
		ok = h.canEditPartners(req)
	case "ms_document":
		ok = h.canMSEdit(req)
	case refPurchase:
		ok = h.hasPermRec(req, permPurchaseEdit, refPurchase, refID) || h.hasPermRec(req, permPurchaseReceive, refPurchase, refID)
	case "maint_check_item":
		ok = h.hasPerm(req, "maintenance.edit")
	case "help":
		ok = h.canManageFieldSets(req) || h.canManageRoles(req)
	default:
		return http.StatusBadRequest, "unbekannte art von datensatz"
	}
	if !ok {
		return http.StatusForbidden, apiNoPerm
	}
	return 0, ""
}

// ── Konto hinter einem Token ─────────────────────────────────

// apiAccountRecheck: so lange gilt das Ergebnis im Zwischenspeicher. Ein deaktiviertes Konto und eine
// geänderte Rolle wirken an der Schnittstelle spätestens danach (auch vom anderen Server aus).
const apiAccountRecheck = 30 * time.Second

// apiAccountCacheMax: so viele Konten höchstens; darüber wird der Zwischenspeicher geleert.
const apiAccountCacheMax = 5000

type apiAccountEntry struct {
	role    string // "" = unbekannt oder nicht aktiv
	checked time.Time
}

type apiAccounts struct {
	mu sync.Mutex
	m  map[string]apiAccountEntry
}

func (c *apiAccounts) get(id string) (apiAccountEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[id]
	return e, ok && time.Since(e.checked) < apiAccountRecheck
}

func (c *apiAccounts) set(id string, e apiAccountEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= apiAccountCacheMax {
		c.m = map[string]apiAccountEntry{}
	}
	c.m[id] = e
}

// apiAccount: Gibt es das Konto des Tokens noch und ist es aktiv (middleware.Auth)? Die Oberfläche lädt
// dafür bei jeder Anfrage den Benutzer (sessionUser); die Schnittstelle fragt höchstens alle
// apiAccountRecheck. Liefert die jetzige Rolle – ein Token behält sonst bis zum Ablauf die alte.
// Ist die Datenbank nicht erreichbar, wird nicht durchgelassen (503).
func (h *Handler) apiAccount(r *http.Request, sub string) (role string, status int) {
	if h.db == nil { // nur Tests
		return "", 0
	}
	if !bareUUIDRe.MatchString(sub) {
		return "", http.StatusUnauthorized
	}
	e, ok := h.apiAcc.get(sub)
	if !ok {
		e = apiAccountEntry{checked: time.Now()}
		err := h.db.QueryRow(r.Context(), `SELECT role FROM users WHERE id = $1::uuid AND active`, sub).Scan(&e.role)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			if !errors.Is(err, context.Canceled) {
				componentLog("auth").Error().Err(err).Msg("schnittstelle: konto nicht prüfbar")
			}
			return "", http.StatusServiceUnavailable
		}
		h.apiAcc.set(sub, e)
	}
	if e.role == "" {
		return "", http.StatusUnauthorized
	}
	return e.role, 0
}
