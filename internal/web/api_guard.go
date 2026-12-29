package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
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
// einen begründeten Eintrag in apiV1OpenWrites (TestAPIV1WritesAreGuarded).

// GuardAPI hängt die Prüfer in die Module ein (main.go, vor Routes()). Ohne sie lehnen die Module ab.
func (h *Handler) GuardAPI(u *users.Handler, i *infrastructure.Handler, t *timetracking.Handler, a *attachments.Handler) {
	u.ReadAllowed, u.RegisterAllowed, u.DeactivateAllowed = h.apiUserRead, h.apiUserRegister, h.apiUserDeactivate
	u.LoginCheck = h.apiLoginCheck // Anmeldung an der Schnittstelle: dieselbe Prüfung mit Bremse (auth_check.go)
	u.LoginLog = h.apiLoginLog     // Erfolg und Passwortwechsel ins Anmeldeprotokoll
	i.ParentAllowed, i.LockParent = h.apiInfraParent, h.apiInfraLock
	i.TreeFor = h.InfraAPITree // Anlagen im Bau in der Anlagen-Auswahl (construction_tree.go)
	i.ListFor, i.StatsFor = h.APIInfraList, h.APIInfraStats
	t.ExportName = h.constructionExportName
	t.MaskEntries = h.apiTimeMask
	t.DeleteOther = h.apiTimeDeleteOther
	t.DeleteOwnAllowed, t.StartAllowed = h.apiTimeOwnDelete, h.apiTimeStart
	t.RefAllowed = h.apiTimeRef // Vorgang nur, wenn die Person ihn sehen darf (time_refs.go)
	a.WriteAllowed, a.ListAllowed, a.DeleteAllowed = h.apiAttachmentWrite, h.apiAttachmentList, h.apiAttachmentDelete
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

// apiTimeMask: eigene Buchungen der Schnittstelle wie in der Oberfläche (time_titles.go). Ohne
// lesbare Person bleiben die Texte der unbestätigten Vorschläge weg.
func (h *Handler) apiTimeMask(r *http.Request, entries []*timetracking.TimeEntry) {
	req, code, _ := h.apiReq(r, apiNoPerm)
	if code != 0 {
		for _, e := range entries {
			if e != nil && e.Pending {
				e.Description, e.Gone = "", ""
			}
		}
		return
	}
	h.maskTimeEntries(req, entries)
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
	if in.IsSystemUser && (!h.mayManageSystemUsers(req) || !h.ssoSystemUserMayChange(req)) { // wie das Formular: nur mit users.system, bei „Nur SSO“ zusätzlich system.sso
		return http.StatusForbidden, apiNoPerm
	}
	if in.Username == "" || in.FirstName == "" || in.LastName == "" {
		return http.StatusBadRequest, "vorname, nachname und benutzername sind pflichtfelder"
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
	if code, msg := h.apiExtraUserGuard(req, "", &in.Department, string(in.Role)); code != 0 {
		return code, msg
	}
	in.ManagerID = optionalID(derefOr(in.ManagerID, ""))
	if in.ManagerID != nil && !bareUUIDRe.MatchString(*in.ManagerID) {
		return http.StatusBadRequest, "ungültiger vorgesetzter"
	}
	return 0, ""
}

// apiExtraUserGuard: Zusatz-Administrator an der Schnittstelle – Personen nur in der eigenen Stammabteilung samt
// Unterabteilungen, nie ein Kennwort-Fenster (Bearer hat keine Sitzung): außerhalb nur 403. Für andere: 0.
func (h *Handler) apiExtraUserGuard(req *http.Request, targetID string, newDept *string, newRole string) (int, string) {
	actor := h.extraActor(req)
	if actor == nil || h.db == nil {
		return 0, ""
	}
	status, msg, unlock := h.extraUserDecide(req.Context(), actor.ID, "", targetID, newDept, newRole)
	if unlock != "" {
		return http.StatusForbidden, msgAdminHomeBearer
	}
	if status != 0 {
		return status, msg
	}
	return 0, ""
}

// apiUserDeactivate: nur mit „Benutzer verwalten“ und nur Konten mit niedrigerem Rang. Die geprüfte
// Rolle geht mit ins Schreiben (users.ErrRoleChanged). Bei Erfolg hält release die Sperre der SSO-Inhaber
// (sso_holders.go), bis das Deaktivieren geschrieben ist – Prüfung und Änderung unter derselben Sperre.
func (h *Handler) apiUserDeactivate(r *http.Request, id string) (users.Role, func(), int, string) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return "", nil, code, msg
	}
	if !h.canManageUsers(req) {
		return "", nil, http.StatusForbidden, apiNoPerm
	}
	if !bareUUIDRe.MatchString(id) {
		return "", nil, http.StatusNotFound, "benutzer nicht gefunden"
	}
	target, locked, err := h.deactivateTarget(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, http.StatusNotFound, "benutzer nicht gefunden"
	}
	if err != nil || target == nil {
		componentLog("rechte").Error().Err(err).Msg("konto zum deaktivieren laden")
		return "", nil, http.StatusInternalServerError, "benutzer nicht lesbar"
	}
	if !h.outranksRole(req, string(target.Role)) || (target.IsSystemUser && !h.mayManageSystemUsers(req)) {
		return "", nil, http.StatusForbidden, "keine berechtigung, diesen benutzer zu deaktivieren"
	}
	if code, msg := h.apiExtraUserGuard(req, id, nil, ""); code != 0 {
		return "", nil, code, msg
	}
	if h.db == nil {
		return target.Role, func() {}, 0, ""
	}
	release, err := h.holdSSOHolders(r.Context())
	if err != nil {
		return "", nil, http.StatusServiceUnavailable, "bitte noch einmal versuchen"
	}
	if !h.ssoHoldersOK(r.Context(), ssoMod{DropUser: id}) { // „Nur SSO“: der letzte Notzugang bleibt aktiv
		release()
		return "", nil, http.StatusConflict, ssoAdminMsgs["lastexempt"]
	}
	if locked {
		done := release
		release = func() {
			done()
			h.directoryKeptHistory(context.WithoutCancel(r.Context()), id, getUser(req).ID)
		}
	}
	return target.Role, release, 0, ""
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

// apiInfraLock: Bau-Sperre für das Anlegen nehmen und unter der Sperre erneut prüfen (wie InfraCreate,
// K4) – sonst schaltet jemand das Ziel zwischen Prüfung und Schreiben in den Bau.
func (h *Handler) apiInfraLock(r *http.Request, parentID string) (func(), int, string) {
	status := 0
	release, err := h.infraWriteLock(r, func() error {
		if code, msg := h.apiInfraParent(r, parentID); code != 0 {
			status = code
			return errors.New(msg)
		}
		return nil
	})
	if err != nil {
		if status == 0 {
			status = http.StatusServiceUnavailable
		}
		return nil, status, err.Error()
	}
	return release, 0, ""
}

// apiTimeDeleteOther: fremde Zeitbuchung löschen wie TimeDeleteWeb – „Zeiten aller sehen“ in der
// Abteilung der Buchung, gelöscht nur im geprüften Stand (deleteTimeEntry). Eigene Buchungen löscht das
// Modul selbst. status 0 = gelöscht.
func (h *Handler) apiTimeDeleteOther(r *http.Request, id string) (status int, err error) {
	req, code, msg := h.apiReq(r, apiNoPerm)
	if code != 0 {
		return code, errors.New(msg)
	}
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		return http.StatusNotFound, timetracking.ErrEntryNotFound
	}
	cur, err := readTimeEntryCur(r.Context(), h.db, id, false)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return http.StatusInternalServerError, err
	}
	if err != nil {
		return http.StatusNotFound, timetracking.ErrEntryNotFound
	}
	depts, need, ok := h.timeDeleteScope(req, cur)
	if !ok {
		return http.StatusNotFound, timetracking.ErrEntryNotFound
	}
	// Archiv: Vorgesetzte ohne „Zeiten aller sehen“ löschen dort nur in der Oberfläche (mit Grund)
	if cur.RefID != "" && zeitTargetKind(cur.RefType) == "" && !h.hasPerm(req, "timetracking.view_all") && h.recordArchived(r.Context(), cur.RefType, cur.RefID) {
		return http.StatusLocked, errors.New("Archiviert – bitte in der Oberfläche mit Grund löschen.")
	}
	var gone bool
	tw := h.timeWriter()
	err = tw.InTx(r.Context(), func(tx pgx.Tx) error {
		var derr error
		gone, derr = deleteTimeEntry(r.Context(), tw, tx, id, cur, depts, need)
		return derr
	})
	switch {
	case err != nil:
		return timeWriteStatus(err), err
	case !gone:
		return http.StatusConflict, errors.New(errTimeEntryMoved)
	}
	return 0, nil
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
	case toolingRef: // Foto beim Wechsel oder Dokument in der Akte
		ok = h.toolingCan(req, permToolingEdit, refID) || h.toolingCan(req, permToolingChange, refID)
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

// apiAttachmentList: die Anhänge der Einträge einer Anlage (Dokumente, Nachweise) liefert nur der
// Weg an der Anlage mit dem Recht des Eintrags (infra_obligation_files.go) – hier immer „nicht
// gefunden“, auch in anderer Schreibweise der Art.
func (h *Handler) apiAttachmentList(r *http.Request, refType, refID string) (int, string) {
	if attachmentRefPrivate(refType) {
		return http.StatusNotFound, "nicht gefunden"
	}
	// Die Sichtprüfung der Liste steht in apiReadGuard/apiAttachmentView (immer, unabhängig vom Schalter für
	// /uploads); die Datei unter /uploads nutzt dieselbe Regel (uploads_sight.go).
	return 0, ""
}

// apiAttachmentDelete: Anhänge der Einträge einer Anlage löscht nur der Weg an der Anlage (mit den
// Sperren des Pflichtenhefts). Ein Datenbankfehler beim Nachsehen verweigert das Löschen.
func (h *Handler) apiAttachmentDelete(r *http.Request, id string) (int, string) {
	if _, err := uuid.Parse(id); err != nil || h.db == nil {
		return 0, "" // keine gültige Kennung: die Abfrage findet nichts
	}
	var refType string
	switch err := h.db.QueryRow(r.Context(), `SELECT ref_type FROM attachments WHERE id = $1::uuid`, id).Scan(&refType); {
	case errors.Is(err, pgx.ErrNoRows):
		return 0, ""
	case err != nil:
		componentLog("pruefpflichten").Error().Err(err).Msg("anhang vor dem löschen lesen")
		return http.StatusInternalServerError, "Der Anhang konnte gerade nicht geprüft werden"
	case attachmentRefPrivate(refType):
		return http.StatusNotFound, "nicht gefunden"
	}
	return 0, ""
}

// apiV1OpenWrites: schreibende Wege der Schnittstelle ohne Regel in gateRules – mit dem Grund, warum
// sie keine brauchen. Neue Wege gehören in gateRules; hierher nur, wenn der Handler selbst prüft oder
// die Oberfläche den Weg allen Angemeldeten anbietet. Was weder hier noch in gateRules passt, weist
// PermissionGateMiddleware mit 404 ab (apiV1WriteOpen) – auch jede andere Schreibweise eines Wegs.
var apiV1OpenWrites = map[string]string{
	"POST /users/login": "Anmeldung, öffentlich",

	// Melden und Mitreden steht in der Oberfläche jedem offen; fremde Abteilungen sperrt APIDepartmentScope
	"POST /faults":                "Störung melden: jede angemeldete Person",
	"POST /tickets":               "Ticket melden: jede angemeldete Person",
	"POST /tickets/{id}/comments": "Ticket kommentieren: jeder, der es sieht",
	"POST /faults/{id}/chat":      "Frage an den Copilot zur Störung (wie /faults/{id}/chat-web): ändert keinen Datensatz",

	// Material am Vorgang: eigene Regel mit Person, Sicht, Zustand und Lagerort (record_material.go); ohne sie 503
	"POST /tickets/{id}/pending-parts":                          "PendingPartAllowed",
	"DELETE /tickets/{id}/pending-parts/{partItemID}":           "PendingPartAllowed",
	"POST /faults/{id}/pending-parts":                           "PendingPartAllowed",
	"DELETE /faults/{id}/pending-parts/{partItemID}":            "PendingPartAllowed",
	"POST /tasks/{id}/pending-parts":                            "PendingPartAllowed",
	"DELETE /tasks/{id}/pending-parts/{partItemID}":             "PendingPartAllowed",
	"POST /maintenance/tasks/{id}/pending-parts":                "PendingPartAllowed",
	"DELETE /maintenance/tasks/{id}/pending-parts/{partItemID}": "PendingPartAllowed",

	// Meilensteine: mit projects.edit am Projekt oder als verantwortliche Person des Meilensteins, wie auf der Seite
	"POST /milestones/{id}/reach":  "msSees (Ansichtsrecht und Abteilung der Rolle), dann msSetStatus: projects.edit oder verantwortliche Person",
	"POST /milestones/{id}/status": "msSees (Ansichtsrecht und Abteilung der Rolle), dann msSetStatus: projects.edit oder verantwortliche Person",

	// Eigene Zeiten, Anhänge und Abwesenheiten
	"POST /time":                          "eigene Zeit starten; Vorgang nur, wenn sichtbar (apiTimeRef)",
	"POST /time/{id}/stop":                "nur eigene Zeit (user_id in der Abfrage)",
	"DELETE /time/{id}":                   "eigene Zeit; fremde nur mit Recht in der Abteilung der Buchung (DeleteOther)",
	"POST /shifts/absences":               "eigene mit absences.request, fremde mit absences.approve – prüft der Handler",
	"POST /attachments/{refType}/{refID}": "Recht je Art des Datensatzes (WriteAllowed, api_guard.go)",
	"POST /attachments/{refType}/{refID}/{id}/record-image": "Recht je Art des Datensatzes (WriteAllowed, api_guard.go)",
	"DELETE /attachments/{id}":                              "nur selbst hochgeladene Dateien (created_by in der Abfrage), nie die der Einträge einer Anlage (DeleteAllowed)",

	// Add-ins: nur die Rolle admin (middleware.RequireRole), kein eigenes Recht
	"POST /addins":           "RequireRole(admin)",
	"POST /addins/{id}":      "RequireRole(admin)",
	"POST /addins/{id}/test": "RequireRole(admin)",
	"DELETE /addins/{id}":    "RequireRole(admin)",
}

// apiV1OpenRes: apiV1OpenWrites als Muster; Platzhalter sind Kennungen in der üblichen Schreibweise,
// refType die Art eines Datensatzes.
var apiV1OpenRes = sync.OnceValue(func() map[string][]*regexp.Regexp {
	out := map[string][]*regexp.Regexp{}
	param := regexp.MustCompile(`\{[^}]+\}`)
	for key := range apiV1OpenWrites {
		method, pattern, _ := strings.Cut(key, " ")
		re := param.ReplaceAllStringFunc(pattern, func(p string) string {
			if p == "{refType}" {
				return `[a-z_]+`
			}
			return uuidRe
		})
		out[method] = append(out[method], regexp.MustCompile(`^/api/v1`+re+`/?$`))
	}
	return out
})

// apiV1WriteOpen: schreibender Aufruf ohne Regel – steht sein Weg in apiV1OpenWrites? Wege außerhalb
// der Schnittstelle prüft diese Funktion nicht.
func apiV1WriteOpen(method, path string) bool {
	if path != "/api/v1" && !strings.HasPrefix(path, "/api/v1/") {
		return true
	}
	for _, re := range apiV1OpenRes()[method] {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

// ── Konto hinter einem Token ─────────────────────────────────

// apiAccountRecheck: so lange gilt das Ergebnis im Zwischenspeicher. Ein deaktiviertes Konto und eine
// geänderte Rolle wirken an der Schnittstelle spätestens danach (auch vom anderen Server aus).
const apiAccountRecheck = 30 * time.Second

// apiAccountCacheMax: so viele Konten höchstens; darüber wird der Zwischenspeicher geleert.
const apiAccountCacheMax = 5000

type apiAccountEntry struct {
	role       string // "" = unbekannt oder nicht aktiv
	validAfter int64  // users.tokens_valid_after (Unix-Sekunden, 0 = nie gesetzt)
	checked    time.Time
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

// forget verwirft den Eintrag eines Kontos (nach einem Kennwort-, Rollen- oder Sperrwechsel auf diesem Server).
func (c *apiAccounts) forget(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, id)
}

// set merkt das Ergebnis und liefert das geltende: checked ist der Beginn der Abfrage, eine ältere
// Abfrage ersetzt keine frischere.
func (c *apiAccounts) set(id string, e apiAccountEntry) apiAccountEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.m[id]; ok && old.checked.After(e.checked) {
		return old
	}
	if c.m == nil || len(c.m) >= apiAccountCacheMax {
		c.m = map[string]apiAccountEntry{}
	}
	c.m[id] = e
	return e
}

// apiAccount: Gibt es das Konto des Tokens noch und ist es aktiv (middleware.Auth)? Die Oberfläche lädt
// dafür bei jeder Anfrage den Benutzer (sessionUser); die Schnittstelle fragt höchstens alle
// apiAccountRecheck. Liefert die jetzige Rolle – ein Token behält sonst bis zum Ablauf die alte.
// Ist die Datenbank nicht erreichbar, wird nicht durchgelassen (503).
//
// iat: Ausstellungszeit des Tokens (Unix-Sekunden). Wurden Kennwort, Rolle oder Sperre des Kontos danach
// geändert (users.tokens_valid_after, Migration 404), gilt das Token nicht mehr – wie in der Oberfläche
// (User.TokenStale), hier mit der Verzögerung des Zwischenspeichers.
func (h *Handler) apiAccount(r *http.Request, sub string, iat int64) (role string, status int) {
	if h.db == nil { // nur Tests
		return "", 0
	}
	if !bareUUIDRe.MatchString(sub) {
		return "", http.StatusUnauthorized
	}
	e, ok := h.apiAcc.get(sub)
	if !ok {
		e = apiAccountEntry{checked: time.Now()}
		err := h.db.QueryRow(r.Context(), `SELECT role, COALESCE(floor(extract(epoch FROM tokens_valid_after))::bigint, 0) FROM users WHERE id = $1::uuid AND active
			AND NOT (is_external AND valid_until IS NOT NULL AND valid_until < $2::date)`, sub, users.Today()).Scan(&e.role, &e.validAfter)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			if !errors.Is(err, context.Canceled) {
				componentLog("auth").Error().Err(err).Msg("schnittstelle: konto nicht prüfbar")
			}
			return "", http.StatusServiceUnavailable
		}
		e = h.apiAcc.set(sub, e)
	}
	if e.role == "" || iat < e.validAfter {
		return "", http.StatusUnauthorized
	}
	return h.limitRole(r.Context(), sub, e.role), 0
}
