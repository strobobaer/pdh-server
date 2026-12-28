package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"pdh/internal/core/assignees"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/integrations/nextcloud"
	"pdh/internal/modules/inventory"
)

// Benutzer-Detailseite (/users/{id}) mit Reitern: Uebersicht, Stammdaten,
// Privat, Zustaendigkeiten, Feldsaetze, Historie.
// Zugriff: Benutzerverwaltung (system.manage_users), Vorgesetzte fuer ihre
// (in)direkten Mitarbeiter (nur die Felder aus user_team.go) und jede Person fuer sich selbst.
// Private Daten: Berechtigung users.private_data (Standard Admin/Manager)
// oder die Person selbst.

type userMaster struct {
	PersonnelNo, JobTitle, CostCenterID, CostCenterName string
	WorkLocation, PhoneInternal, PhoneMobile, Language  string
	EntryDate, ExitDate, Notes                          string
	BrokerTickets, BrokerFaults                         bool
	BrokerTasks, BrokerMaintenance                      bool
	BrokerMail                                          bool              // Haken „Broker für E-Mail-Eingang“ (mailin.go, Migration 446)
	TerminalInfraID, TerminalInfraPath                  string            // Standort des Terminals (Systembenutzer)
	LeitstandID, LeitstandName                          string            // direkt gewählter Leitstand des Terminals
	LiveTranslate                                       bool              // Live-Übersetzung (live_translate.go)
	TerminalIdle                                        string            // eigene Rückkehrzeit des Terminals in Sekunden, "" = globaler Wert
	TranslateLang                                       string            // Zielsprache, "" = Sprache der Oberfläche
	TerminalManualLogin                                 string            // Anmeldeart ohne Kartenleser (Systembenutzer)
	TerminalPasswordButton                              bool              // Knopf „Mit Benutzer und Passwort“
	TerminalCardNotify                                  map[string]bool   // gespeicherte Benachrichtigungsarten (leer = Vorgabe)
	TerminalGlobalScreen                                bool              // globales Terminal (Infobildschirm)
	TerminalSaverSlides                                 bool              // Folienschau als Bildschirmschoner
	TerminalFn                                          map[string]bool   // Funktionen-Schalter (terminal_functions.go)
	TerminalScheme                                      string            // Farbschema der Terminalseiten: dark | light
	TerminalDepts                                       terminalDeptsView // Abteilungen des Terminals (terminal_departments.go)
	TerminalVorgModus                                   string            // Bearbeiten am Terminal: ohne_karte | nur_karte
	TerminalShiftPlan                                   string            // Schichtplan beim Öffnen: Plan-ID, "" = alle (terminal_shiftplan.go)
	TerminalShiftPlans                                  []shiftPlanChoice // Pläne zur Auswahl
	TerminalFree                                        bool              // Freier Terminal-Benutzer (terminal_free.go)
	TerminalPick                                        terminalPickView  // zusätzliche Quellen der Personenauswahl (terminal_pick.go)
	TerminalIsTerminal                                  bool              // Standort gesetzt oder Gerät gekoppelt: Schalter anbieten
}

type userPrivate struct {
	BirthDate, Street, PostalCode, City, Country            string
	PrivatePhone, PrivateMobile, PrivateEmail               string
	EmergencyName, EmergencyRelation, EmergencyPhone, Notes string
	UpdatedAt, UpdatedBy                                    string
	Exists                                                  bool
}

type userResponsibility struct {
	Module, Title, URL, Role, StatusLabel, StatusClass, Due string
}

type UserDetailData struct {
	BaseData
	SSORows                                                 []ssoAccountRow // Anmeldung per SSO (sso_account.go)
	SSOCanExempt, SSOCanUnlink, SSOExempt, SSOOnly, ShowSSO bool
	SSOSelf, SSOFresh                                       bool           // eigenes Konto; Sitzung frisch genug ohne Kennwortabfrage (sso_reauth.go)
	SSOExpect                                               []ssoExpectRow // Vormerkungen je Anbieter (nur mit system.sso)
	Tab, Message, Error                                     string
	LoanSum                                                 string // offene Leihen (Betriebsmittel)
	Loans                                                   []bmLoanRow
	User                                                    UserView
	Master                                                  userMaster
	Private                                                 userPrivate
	IsSelf                                                  bool
	HasPassword                                             bool                // eigenes Konto hat ein Passwort (Passwort ändern fragt das aktuelle ab)
	PasswordHint                                            string              // Richtlinie fuer das eigene Passwort
	AdminPasswordHint                                       string              // Richtlinie + Wechselzwang beim Setzen durch die Verwaltung
	Password                                                users.PasswordState // Wechsel faellig? (Benutzerstamm)
	CanEditMaster                                           bool                // Reiter Stammdaten: Verwaltung des Kontos oder Vorgesetzte (wenige Felder)
	CanFields                                               bool                // Zusatzfelder dürfen angefragt werden (canViewRecord); sonst Reiter ohne Abruf
	CanAccount                                              bool                // darf das Konto verwalten (mayManageAccount): Anmeldedaten, Rolle, Gruppen, Broker, Terminal
	PINSet                                                  bool                // Benutzer hat eine Terminal-PIN (die PIN selbst ist nie lesbar)
	PINLockedUntil                                          string              // "HH:MM", wenn die PIN gesperrt ist
	CanSetPIN                                               bool                // PIN setzen/entfernen (Benutzerverwaltung, Rang über dem Ziel)
	CanDevices                                              bool                // Terminal-Geräte koppeln (System-Benutzer, Benutzerverwaltung, höherer Rang)
	Devices                                                 []terminalDeviceRow // gekoppelte Terminal-Geräte (nur bei CanDevices)
	TestLink                                                bool                // Terminal per Direktlink ausprobieren (Karte „Testzugriff“, bei CanDevices)
	TestURL                                                 string
	TestQR                                                  template.HTML
	ShowAppDevices                                          bool           // Abschnitt „App-Geräte“ (app.admin in der Abteilung des Benutzers)
	AppDevices                                              []appDeviceRow // App-Geräte des Benutzers
	Boards                                                  []*leitstand   // Auswahl „Leitstand“ für Terminals
	CanAvatar                                               bool           // Profilbild ändern (selbst oder Benutzerverwaltung)
	CanPrivate                                              bool
	CanPermissions                                          bool
	Team                                                    []UserOption
	Responsibilities                                        []userResponsibility
	BrokerWaiting                                           []unassignedGroup // „Wartet auf Zuweisung (als Broker)“ – wie /assignments
	BrokerWaitingCount                                      int
	CreatedAt                                               string
	Roles                                                   []*rbac.Role // zuweisbare Rollen (inkl. aktueller)
	CanChangeRole                                           bool
	ManagerOptions                                          []UserOption
	Quals                                                   []qualGroup
	QualWarn                                                int
	QualKinds                                               interface{}
	CanMakeAdmin                                            bool
	Extra                                                   ExtraCard // Reiter „Zusatzrolle“ (extra_role.go)
	HomeDeptReauth                                          bool      // Stammabteilung eines Administrators: Kennwort-Bestätigung nötig (admin_home_gate.go)
	CanDeactivate                                           bool
	CanNextcloud                                            bool           // Knopf „Nextcloud-Konto anlegen“ (nextcloud_account.go)
	NextcloudAdmin                                          bool           // Kennzeichen „Administrator in Nextcloud“ (nextcloud_sync.go)
	CanNextcloudAdmin                                       bool           // nur Administratoren setzen es
	CanNextcloudPW                                          bool           // Knopf „Neues Startpasswort“ für das Nextcloud-Konto
	ChangeNotifications                                     bool           // Chat-Hinweise zu Aenderungen an eigenen Vorgaengen
	CanMailSettings                                         bool           // Testmail und E-Mail-Statusmeldungen (selbst oder Benutzerverwaltung)
	CanSelfCert                                             bool           // eigenes Zertifikat für die Nextcloud-App ausstellen (pki_web.go)
	MyCerts                                                 []pkiCertRow   // eigene Zertifikate (Konto & Dienste)
	MailNotifications                                       bool           // Statusmeldungen zusaetzlich per E-Mail (user_mail.go)
	MailReady                                               bool           // E-Mail-Versand eingerichtet
	Departments                                             []string       // Auswahl fuer das Feld Abteilung
	Groups                                                  []UserGroupRef // Gruppen der Person
	AllGroups                                               []groupView    // Auswahl (nur mit Bearbeitungsrecht)

	SitePlan *terminalSitePlanView // Lageplan am Terminal (terminal_siteplan.go); nil = kein Terminal oder nicht lesbar
}

// userAccess ermittelt die Rechte des angemeldeten Benutzers auf targetID. editMaster: Stammdaten
// öffnen und speichern (Verwaltung oder Vorgesetzte); manage: das Konto verwalten. Ohne manage gelten
// nur die Felder aus user_team.go.
func (h *Handler) userAccess(r *http.Request, targetID, targetRole string) (view, editMaster, manage, self bool) {
	actor := getUser(r)
	self = actor.ID == targetID
	sub, _ := h.users.IsSubordinate(r.Context(), actor.ID, targetID)
	manage = h.mayManageAccount(r, targetID, targetRole)
	editMaster = manage || sub
	view = self || h.canManageUsers(r) || sub
	return
}

func (h *Handler) canPrivateData(r *http.Request, targetID string) bool {
	return getUser(r).ID == targetID || h.hasPerm(r, "users.private_data")
}

func (h *Handler) UserDetailPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if id == "me" { // "Mein Konto"
		target := "/users/" + getUser(r).ID
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	u, err := h.loadAccount(ctx, id)
	if err != nil || u == nil {
		// Kopie aus domainctl: sie ist nicht aktiv; wer Benutzer verwalten darf, kommt zum „Freischalten“
		if _, _, ok := h.directoryCopyOf(ctx, id); ok && h.rbac != nil && h.hasPermEverywhere(r, permManageUsers) {
			http.Redirect(w, r, "/users/"+id+"/freischalten", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/users", http.StatusFound)
		return
	}
	view, editMaster, manage, self := h.userAccess(r, id, string(u.Role))
	if !view {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	userNames := map[string]string{}
	for _, o := range h.userOptions(ctx) {
		userNames[o.ID] = o.Name
	}
	q := r.URL.Query()
	d := UserDetailData{
		BaseData: h.baseData(r, "users", strings.TrimSpace(u.FirstName+" "+u.LastName), "Team"),
		Tab:      q.Get("tab"), Message: q.Get("msg"), Error: q.Get("err"), // msg/err: freier Text (Bestand)
		User:   h.userView(r, u, h.roleLabelMap(ctx), userNames, map[string]bool{}),
		IsSelf: self, HasPassword: self && u.PasswordHash != "", CanEditMaster: editMaster, CanAccount: manage, CanFields: h.userFieldsViewable(r, id),
		CanSetPIN:      h.mayManageUser(r, u),
		CanDevices:     u.IsSystemUser && h.canManageUsers(r) && h.outranksRole(r, string(u.Role)) && h.mayManageSystemUsers(r),
		Boards:         h.listLeitstaende(ctx),
		CanAvatar:      self || h.canManageUsers(r),
		CanPrivate:     h.canPrivateData(r, id) && !u.IsExternal, // Zeitarbeitskräfte haben keine Privatdaten
		CanPermissions: !self && h.canEditUserPermissions(r, u),
		CanMakeAdmin:   !self && h.actorIsAdmin(r) && u.Role != users.RoleAdmin && u.Active,
		HomeDeptReauth: manage && u.Role == users.RoleAdmin && strings.TrimSpace(u.Department) != "" && h.adminHomeMode(ctx) == "on",
		CanDeactivate:  !self && u.Active && h.canManageUsers(r) && h.outranksRole(r, string(u.Role)) && h.mayTouchSystemUser(r, u),
		CanNextcloud:   h.mayManageUser(r, u) && nextcloudAccountReady(u.NextcloudUserID),
		NextcloudAdmin: h.userNextcloudAdmin(ctx, id), CanNextcloudAdmin: h.actorIsAdmin(r),
		CanNextcloudPW: u.NextcloudUserID != "" && h.mayManageUser(r, u) && nextcloud.UserClientFromEnv().Enabled(),
		CreatedAt:      u.CreatedAt.Local().Format("02.01.2006"),
	}
	if n := userNote(h.requestLang(r), q.Get("note")); n != "" { // feste Meldung, z. B. nach masterRefused
		d.Error = n
	}
	if h.db != nil {
		d.PasswordHint = h.passwordHint(r, false, false)
		d.AdminPasswordHint = h.passwordHint(r, true, false)
		d.Password = h.users.PasswordState(ctx, u.ID)
	}
	if self {
		_ = h.db.QueryRow(ctx, `SELECT change_notifications FROM users WHERE id = $1::uuid`, id).Scan(&d.ChangeNotifications)
		if !u.IsSystemUser {
			d.CanSelfCert = h.pkiSelfService(ctx) || h.canPKI(r)
			d.MyCerts = h.pkiList(ctx, id)
			h.pkiRevealNew(ctx, d.MyCerts, q.Get("new"))
		}
	}
	if d.CanMailSettings = (self || manage) && !u.IsExternal; d.CanMailSettings && h.db != nil { // ohne E-Mail keine Mail-Einstellungen
		_ = h.db.QueryRow(ctx, `SELECT mail_notifications FROM users WHERE id = $1::uuid`, id).Scan(&d.MailNotifications)
		d.MailReady = h.mailConfigured()
	}
	h.ssoUserCard(r, &d, id, manage)
	if d.CanSetPIN {
		d.PINSet, d.PINLockedUntil = h.terminalPINView(ctx, id)
	}
	if m, err := h.loadUserMasterErr(ctx, id); err != nil {
		d.Error = "Die erweiterten Stammdaten sind noch nicht verfügbar – bitte den Server neu starten, damit Migration 070 ausgeführt wird (" + err.Error() + ")"
	} else {
		d.Master = m
	}
	if d.CanPrivate {
		d.Private = h.loadUserPrivate(ctx, id)
	}
	if rows, err := h.db.Query(ctx, `
		SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users
		WHERE manager_id = $1::uuid AND active ORDER BY first_name, last_name`, id); err == nil {
		for rows.Next() {
			var o UserOption
			if rows.Scan(&o.ID, &o.Name) == nil {
				d.Team = append(d.Team, o)
			}
		}
		rows.Close()
	}
	if d.CanDevices {
		var derr error
		if d.Devices, derr = h.loadTerminalDevices(ctx, id); derr != nil {
			componentLog("terminal").Error().Err(derr).Str("user", id).Msg("geräteliste laden fehlgeschlagen")
			d.Error = "Die gekoppelten Geräte konnten nicht geladen werden"
		}
		h.terminalTestCard(r, &d, id)
	}
	if d.Master.TerminalIsTerminal {
		mode, plan, above, err := h.terminalSitePlanSetting(ctx, id)
		var opts []termPlanOption
		if err == nil {
			opts, err = h.terminalSitePlanOptions(r, d.Master.TerminalInfraID, plan, above)
		}
		if err != nil { // ohne Abschnitt bleibt die Einstellung beim Speichern unverändert
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("lageplan am terminal lesen")
		} else {
			d.SitePlan = &terminalSitePlanView{Mode: mode, For: d.Master.TerminalInfraID, Options: opts}
		}
	}
	h.loadUserAppDevices(r, &d, id)
	d.Responsibilities = h.userResponsibilities(r, id)
	// Broker: offene Vorgänge seiner Arten ohne Zuweisung (Sichtbarkeit des Betrachters)
	for _, g := range h.brokerUnassigned(ctx, r, id, 50, false, false) {
		if len(g.Items) > 0 {
			d.BrokerWaiting = append(d.BrokerWaiting, g)
			d.BrokerWaitingCount += len(g.Items) + g.More
		}
	}
	d.Quals, d.QualWarn = h.loadUserQualifications(ctx, id, d.CanPrivate)
	d.QualKinds = qualKinds
	if editMaster {
		d.ManagerOptions = h.userOptions(ctx)
	}
	if manage {
		d.CanChangeRole = true
		if roles, err := h.rbac.ListRoles(ctx); err == nil {
			for _, ro := range roles {
				// Admin-Rolle nur fuer Admins waehlbar
				if ro.Key == string(u.Role) || (h.outranksRole(r, ro.Key) && (ro.Key != string(users.RoleAdmin) || h.actorIsAdmin(r))) {
					d.Roles = append(d.Roles, ro)
				}
			}
		}
	}
	d.Departments = h.departmentNames(ctx)
	d.Extra = h.extraCard(r, id)
	d.LoanSum, d.Loans = h.bmLoanCard(r, inventory.BMLoanFilter{Person: id})
	d.Groups = h.userGroups(ctx, d.User.ID)
	d.User.AvatarURL = h.userAvatarURL(ctx, d.User.ID)
	if d.CanAccount {
		d.AllGroups = h.loadGroups(ctx)
	}
	h.render(w, "user_detail", d)
}

func (h *Handler) loadUserMaster(ctx context.Context, id string) userMaster {
	m, _ := h.loadUserMasterErr(ctx, id)
	return m
}

func (h *Handler) loadUserMasterErr(ctx context.Context, id string) (userMaster, error) {
	var m userMaster
	err := h.db.QueryRow(ctx, `
		SELECT u.personnel_no, u.job_title, COALESCE(u.cost_center_id::text, ''),
		       COALESCE(cc.number || ' – ' || cc.name, ''), u.work_location, u.phone_internal, u.phone_mobile, u.language,
		       COALESCE(to_char(u.entry_date, 'YYYY-MM-DD'), ''), COALESCE(to_char(u.exit_date, 'YYYY-MM-DD'), ''),
		       u.master_notes, u.broker_tickets, u.broker_faults, u.broker_tasks, u.broker_maintenance, u.broker_mail
		FROM users u LEFT JOIN cost_centers cc ON cc.id = u.cost_center_id
		WHERE u.id = $1::uuid`, id).Scan(&m.PersonnelNo, &m.JobTitle, &m.CostCenterID, &m.CostCenterName,
		&m.WorkLocation, &m.PhoneInternal, &m.PhoneMobile, &m.Language, &m.EntryDate, &m.ExitDate,
		&m.Notes, &m.BrokerTickets, &m.BrokerFaults, &m.BrokerTasks, &m.BrokerMaintenance, &m.BrokerMail)
	if err == nil {
		_ = h.db.QueryRow(ctx, `SELECT COALESCE(u.terminal_infrastructure_id::text, ''), u.live_translate, u.translate_lang,
			COALESCE(u.leitstand_id::text, ''), COALESCE(l.name, '')
			FROM users u LEFT JOIN leitstaende l ON l.id = u.leitstand_id WHERE u.id = $1::uuid`, id).Scan(&m.TerminalInfraID, &m.LiveTranslate, &m.TranslateLang, &m.LeitstandID, &m.LeitstandName)
		m.TerminalInfraPath = h.infraPath(ctx, m.TerminalInfraID)
		m.TerminalIdle = h.terminalIdleField(ctx, id)
		m.TerminalManualLogin, m.TerminalPasswordButton = loginCardPIN, true
		if ls, err := h.terminalLoginSettings(ctx, id); err == nil {
			m.TerminalManualLogin, m.TerminalPasswordButton = ls.ManualLogin, ls.PasswordButton
			m.TerminalGlobalScreen = ls.GlobalScreen
			m.TerminalSaverSlides = ls.SaverSlides
			if set, scheme, ferr := h.terminalFunctions(ctx, id); ferr == nil {
				m.TerminalFn = map[string]bool{}
				for k, v := range set {
					m.TerminalFn[k] = v.Enabled
				}
				m.TerminalScheme = scheme
			}
			m.TerminalDepts = h.loadTerminalDeptsView(ctx, id)
			m.TerminalVorgModus = h.terminalVorgaengeModus(ctx, id)
			m.TerminalShiftPlan = h.terminalShiftPlan(ctx, id)
			m.TerminalShiftPlans = h.shiftPlanOptions(ctx, m.TerminalShiftPlan)
			m.TerminalFree = h.terminalFree(ctx, id)
			m.TerminalPick = h.loadTerminalPickView(ctx, id)
			m.TerminalIsTerminal, _ = h.isTerminalUser(ctx, id)
			for _, k := range ls.CardNotify {
				if m.TerminalCardNotify == nil {
					m.TerminalCardNotify = map[string]bool{}
				}
				m.TerminalCardNotify[k] = true
			}
		} else {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("anmeldeart (formular)")
		}
	}
	return m, err
}

func (h *Handler) loadUserPrivate(ctx context.Context, id string) userPrivate {
	var p userPrivate
	var at *time.Time
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(to_char(p.birth_date, 'YYYY-MM-DD'), ''), p.street, p.postal_code, p.city, p.country,
		       p.private_phone, p.private_mobile, p.private_email,
		       p.emergency_contact_name, p.emergency_contact_relation, p.emergency_contact_phone, p.notes,
		       p.updated_at, COALESCE(TRIM(u.first_name || ' ' || u.last_name), '')
		FROM user_private_data p LEFT JOIN users u ON u.id = p.updated_by
		WHERE p.user_id = $1::uuid`, id).Scan(&p.BirthDate, &p.Street, &p.PostalCode, &p.City, &p.Country,
		&p.PrivatePhone, &p.PrivateMobile, &p.PrivateEmail, &p.EmergencyName, &p.EmergencyRelation,
		&p.EmergencyPhone, &p.Notes, &at, &p.UpdatedBy)
	if err == nil {
		p.Exists = true
		if at != nil {
			p.UpdatedAt = at.Local().Format("02.01.2006 15:04")
		}
	}
	return p
}

// userResponsibilityRole: Rolle der Person im Vorgang (Alias der Tabelle).
func userResponsibilityRole(alias string) string {
	return `CASE WHEN ` + alias + `.assigned_to = $1::uuid` + userExtraAssignee(alias) + ` THEN 'Zuständig' WHEN ` + alias + `.responsible_to = $1::uuid THEN 'Verantwortlich' ELSE 'Gruppe' END`
}

// userResponsibilityWho: Person ist zugewiesen, verantwortlich oder Mitglied
// der zugewiesenen Gruppe (Zuweisung, Leitstand, Broker).
func userResponsibilityWho(alias string) string {
	return `($1::uuid IN (` + alias + `.assigned_to, ` + alias + `.responsible_to)` + userExtraAssignee(alias) + ` OR ` + alias + `.assigned_group_id IN (SELECT gm.group_id FROM user_group_members gm WHERE gm.user_id = $1::uuid))`
}

// userExtraAssignee: weitere Zuständige (Alias f = Störung, t = Ticket, m = Wartung, p = Projekt; andere Arten haben eine Person).
func userExtraAssignee(alias string) string {
	ref := map[string]string{"f": assignees.Fault, "t": assignees.Ticket, "m": assignees.Maintenance, "p": assignees.Project}[alias]
	if ref == "" {
		return ""
	}
	return ` OR ` + assignees.Cond(ref, alias, "$1::uuid")
}

// userResponsibilities: offene Vorgaenge, fuer die der Benutzer zustaendig,
// verantwortlich oder ueber eine Gruppe zugewiesen ist.
// Projekte erscheinen nur, wenn die betrachtende Person sie sehen darf. Die
// eigenen Zuständigkeiten bleiben immer sichtbar: Wer zuständig oder
// verantwortlich ist, ist am Projekt beteiligt.
func (h *Handler) userResponsibilities(r *http.Request, id string) []userResponsibility {
	ctx := r.Context()
	canViewProject := h.viewFilter(r, "project")
	// Abteilung und Bau-Sperre der betrachtenden Person (Projekte: canViewProject); $1 ist die
	// betrachtete Person. Vor dem Aufruf berechnen: args wird dabei länger.
	sc := h.partnerScope(ctx)
	args := []any{id}
	vis := func(kind, alias string) string {
		cond, a := sightCond(sc, kind, alias, len(args))
		if cond == "" {
			return ""
		}
		args = append(args, a...)
		return " AND " + cond
	}
	fv, tv, av, mv := vis("fault", "f"), vis("ticket", "t"), vis("task", "a"), vis("maintenance_task", "m")
	rows, err := h.db.Query(ctx, `
		SELECT * FROM (
			SELECT 'Störung' AS m, f.title::text AS t, '/faults/' || f.id AS u, `+userResponsibilityRole("f")+` AS r, f.status::text AS s,
			       COALESCE(to_char(f.due_date, 'DD.MM.YYYY'), '') AS d, f.created_at AS c
			FROM faults f WHERE `+userResponsibilityWho("f")+` AND f.status::text NOT IN ('resolved', 'closed') AND f.archived_at IS NULL`+fv+`
			UNION ALL
			SELECT 'Ticket', t.title::text, '/tickets/' || t.id, `+userResponsibilityRole("t")+`,
			       t.status::text, COALESCE(to_char(t.due_date, 'DD.MM.YYYY'), ''), t.created_at
			FROM tickets t WHERE `+userResponsibilityWho("t")+` AND t.status::text NOT IN ('resolved', 'closed') AND t.archived_at IS NULL`+tv+`
			UNION ALL
			SELECT 'Aufgabe', a.title::text, '/tasks/' || a.id,
			       CASE WHEN a.responsible_to = $1::uuid THEN 'Verantwortlich'
			            WHEN EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = a.id AND ta.user_id = $1::uuid) THEN 'Zuständig'
			            ELSE 'Gruppe' END,
			       a.status::text, COALESCE(to_char(a.due_date, 'DD.MM.YYYY'), ''), a.created_at
			FROM tasks a WHERE (a.responsible_to = $1::uuid OR a.assigned_group_id IN (SELECT gm.group_id FROM user_group_members gm WHERE gm.user_id = $1::uuid)
			                    OR EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = a.id AND ta.user_id = $1::uuid))
			  AND a.status NOT IN ('resolved', 'closed', 'done', 'skipped') AND a.archived_at IS NULL`+av+`
			UNION ALL
			SELECT 'Wartung', m.title::text, '/maintenance/tasks/' || m.id, `+userResponsibilityRole("m")+`,
			       m.status::text, COALESCE(to_char(m.due_date, 'DD.MM.YYYY'), ''), m.created_at
			FROM maintenance_tasks m WHERE `+userResponsibilityWho("m")+` AND m.status::text IN ('open', 'in_progress', 'pending') AND m.archived_at IS NULL`+mv+`
			UNION ALL
			SELECT 'Projekt', p.name::text, '/projects/' || p.id, `+userResponsibilityRole("p")+`,
			       p.status::text, COALESCE(to_char(p.end_date, 'DD.MM.YYYY'), ''), p.created_at
			FROM projects p WHERE `+userResponsibilityWho("p")+` AND p.status NOT IN ('completed', 'cancelled')
		) x ORDER BY c DESC LIMIT 200`, args...)
	if err != nil {
		componentLog("benutzer").Error().Err(err).Str("user", id).Msg("zuständigkeiten laden")
		return nil
	}
	defer rows.Close()
	var list []userResponsibility
	for rows.Next() {
		var it userResponsibility
		var status string
		var created time.Time
		if rows.Scan(&it.Module, &it.Title, &it.URL, &it.Role, &status, &it.Due, &created) == nil {
			if pid, ok := strings.CutPrefix(it.URL, "/projects/"); ok && !canViewProject(pid) {
				continue
			}
			it.StatusLabel, it.StatusClass = statusLabel(status), statusClass(status)
			list = append(list, it)
		}
	}
	return list
}

func userRedirect(w http.ResponseWriter, r *http.Request, id, tab, msg string, err error) {
	target := "/users/" + id + "?tab=" + url.QueryEscape(tab)
	if err != nil {
		s := err.Error()
		if strings.Contains(s, "idx_users_personnel_no") {
			s = "Diese Personalnummer ist bereits vergeben"
		}
		target += "&err=" + url.QueryEscape(s)
	} else if msg != "" {
		target += "&msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func optDate(v string) (interface{}, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return nil, fmt.Errorf("ungültiges Datum: %s", v)
	}
	return v, nil
}

// masterRefused: Rücksprung, wenn die Stammdaten einer Person nicht (mehr) geändert werden dürfen – nicht
// auf den Reiter Stammdaten (der gäbe nur 403), sondern auf ihre Seite, wenn man sie noch sieht, sonst zur
// Benutzerliste; beide zeigen die Meldung.
// Ist das Konto weg, immer zur Liste – nie auf die Seite des gelöschten oder stillgelegten Kontos.
func (h *Handler) masterRefused(w http.ResponseWriter, r *http.Request, id, role, note string) {
	if note == noteAccountGone {
		http.Redirect(w, r, "/users?note="+noteAccountGone, http.StatusSeeOther)
		return
	}
	if view, _, _, _ := h.userAccess(r, id, role); view {
		http.Redirect(w, r, "/users/"+id+"?tab=overview&note="+url.QueryEscape(note), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/users?note="+url.QueryEscape(note), http.StatusSeeOther)
}

// UserMasterSaveWeb speichert die Stammdaten. Vorgesetzte ohne Verwaltungsrecht an diesem Konto
// aendern nur die Felder aus user_team.go.
func (h *Handler) UserMasterSaveWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	u, err := h.loadAccount(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) { // Konto seit dem Öffnen gelöscht oder stillgelegt
		h.masterRefused(w, r, id, "", noteAccountGone)
		return
	}
	if err != nil || u == nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	_, editMaster, manage, _ := h.userAccess(r, id, string(u.Role))
	if !editMaster {
		h.masterRefused(w, r, id, string(u.Role), noteNoMaster)
		return
	}
	if u.IsExternal { // Zeitarbeitskraft: eigenes, schlankes Formular (external_users.go)
		userRedirect(w, r, id, "master", "", errors.New("Zeitarbeitskräfte werden mit dem Formular auf dieser Seite geändert."))
		return
	}
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		userRedirect(w, r, id, "master", "", errors.New("Formular konnte nicht gelesen werden"))
		return
	}
	if err := h.constructionGuardForm(r); err != nil { // Terminal-Anlage im Bau (Projektmodus)
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	// Vorgesetzte: nur die Felder aus user_team.go, in einem Schritt; eine Ablehnung steht im Formular
	if !manage {
		old := h.loadUserMaster(ctx, id)
		if err := h.saveTeamProfile(r, u); err != nil {
			if note := teamNote(err); note != "" { // beim Speichern nicht mehr unterstellt oder Konto weg
				h.masterRefused(w, r, id, string(u.Role), note)
				return
			}
			userRedirect(w, r, id, "master", "", err)
			return
		}
		h.logMasterChanges(r, id, old)
		userRedirect(w, r, id, "overview", "Stammdaten gespeichert", nil)
		return
	}
	// Grunddaten (Name, E-Mail, Rolle, Passwort, Vorgesetzte/r, Qualifikationen)
	// ueber die bestehende Speicherlogik inkl. Rollen-Hierarchie.
	if r.FormValue("core_submitted") == "1" {
		r.Form.Set("user_id", id)
		rec := &captureWriter{header: http.Header{}}
		h.UserSaveWeb(rec, r)
		if rec.status >= 400 {
			userRedirect(w, r, id, "master", "", errors.New(strings.TrimSpace(rec.body.String())))
			return
		}
	}
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	entry, err := optDate(v("entry_date"))
	var exit interface{}
	if err == nil {
		exit, err = optDate(v("exit_date"))
	}
	if err != nil {
		userRedirect(w, r, id, "master", "", err)
		return
	}
	// Rückkehrzeit des Terminals vorab prüfen (nur Benutzerverwaltung, nur System-Benutzer)
	idleSent := false
	if _, sent := r.Form["terminal_idle_seconds"]; sent {
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalIdleSave)
			return
		}
		idleSent = sys
	}
	if idleSent {
		if raw := v("terminal_idle_seconds"); raw != "" {
			if _, err := parseTerminalIdle(raw); err != nil {
				userRedirect(w, r, id, "master", "", err)
				return
			}
		}
	}
	// Anmeldeart des Terminals vorab prüfen (nur Benutzerverwaltung, nur System-Benutzer, nur wenn das Feld gesendet wurde)
	loginSent := false
	if _, sent := r.Form["terminal_manual_login"]; sent {
		if !validLoginKind(v("terminal_manual_login")) {
			userRedirect(w, r, id, "master", "", errTerminalLoginKind)
			return
		}
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		loginSent = sys
	}
	// Benachrichtigung beim Kartenlesen (nur Benutzerverwaltung, nur System-Benutzer; ältere Formulare senden den Marker nicht)
	notifySent := false
	var notifyKinds []string
	if _, sent := r.Form["terminal_card_notify_sent"]; sent {
		var err error
		if notifyKinds, err = normalizeCardNotify(r.Form["terminal_card_notify"]); err != nil {
			userRedirect(w, r, id, "master", "", err)
			return
		}
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		notifySent = sys
	}
	// Globales Terminal (Infobildschirm): nur Benutzerverwaltung, nur System-Benutzer, nur mit Marker
	globalSent := false
	if _, sent := r.Form["terminal_global_screen_sent"]; sent {
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		globalSent = sys
	}
	// Folienschau als Bildschirmschoner: eigener Marker, damit ein Formular ohne das Feld den Wert nicht zurücksetzt
	saverSent := false
	if _, sent := r.Form["terminal_saver_slides_sent"]; sent {
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		saverSent = sys
	}
	// Funktionen-Schalter und Farbschema (eigener Marker: ein Formular ohne die Felder ändert nichts)
	fnSent := false
	if _, sent := r.Form["terminal_fn_sent"]; sent {
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		fnSent = sys
	}
	// Schichtplan beim Öffnen: eigener Marker, nur Benutzerverwaltung, nur Systembenutzer; der Plan wird geprüft,
	// bevor irgendein Feld gespeichert wird (kein Teilstand)
	shiftPlanSent := false
	if _, sent := r.Form["terminal_shift_plan_sent"]; sent {
		sys, err := h.isSystemUser(ctx, id)
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("systembenutzer prüfen")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		shiftPlanSent = sys
		if sys {
			if raw := strings.TrimSpace(r.FormValue("terminal_shift_plan")); raw != "" {
				ok := false
				if pid := normShiftPlanID(raw); pid != "" {
					var err error
					if ok, err = h.shiftPlanExists(ctx, pid); err != nil {
						componentLog("terminal").Error().Err(err).Str("user", id).Msg("schichtplan prüfen")
						userRedirect(w, r, id, "master", "", errTerminalLoginSave)
						return
					}
				}
				if !ok {
					userRedirect(w, r, id, "master", "", errShiftPlanGone)
					return
				}
			}
		}
	}
	old := h.loadUserMaster(ctx, id)
	brokerT, brokerF := r.FormValue("broker_tickets") == "on", r.FormValue("broker_faults") == "on"
	brokerA, brokerM := r.FormValue("broker_tasks") == "on", r.FormValue("broker_maintenance") == "on"
	brokerMail := r.FormValue("broker_mail") == "on"
	if _, err := h.db.Exec(ctx, `
		UPDATE users SET personnel_no=$1, job_title=$2, cost_center_id=NULLIF($3, '')::uuid, work_location=$4,
		       phone_internal=$5, phone_mobile=$6, entry_date=$7::date, exit_date=$8::date, language=$9, master_notes=$10,
		       broker_tickets=$11, broker_faults=$12, broker_tasks=$14, broker_maintenance=$15, broker_mail=$16, updated_at=NOW()
		WHERE id=$13::uuid`,
		v("personnel_no"), v("job_title"), v("cost_center_id"), v("work_location"), v("phone_internal"), v("phone_mobile"),
		entry, exit, v("language"), v("notes"), brokerT, brokerF, id, brokerA, brokerM, brokerMail); err != nil {
		userRedirect(w, r, id, "master", "", err)
		return
	}
	// Live-Übersetzung: an/aus und Zielsprache (leer = Sprache der Oberfläche)
	if r.FormValue("lt_submitted") == "1" {
		target := v("translate_lang")
		if _, ok := translateLangByCode(target); !ok {
			target = ""
		}
		if _, err := h.db.Exec(ctx, `UPDATE users SET live_translate = $1, translate_lang = $2 WHERE id = $3::uuid`,
			r.FormValue("live_translate") == "on", target, id); err != nil {
			userRedirect(w, r, id, "master", "", err)
			return
		}
	}
	// Terminal-Standort: nur Benutzerverwaltung, nur fuer Systembenutzer
	if _, sent := r.Form["terminal_infrastructure_id"]; sent {
		if _, err := h.db.Exec(ctx, `
			UPDATE users SET terminal_infrastructure_id = CASE WHEN is_system_user THEN NULLIF($1, '')::uuid END
			WHERE id = $2::uuid`, v("terminal_infrastructure_id"), id); err != nil {
			userRedirect(w, r, id, "master", "", err)
			return
		}
	}
	if idleSent {
		if err := h.saveTerminalIdle(ctx, id, v("terminal_idle_seconds")); err != nil {
			if !errors.Is(err, errTerminalIdle) {
				componentLog("terminal").Error().Err(err).Str("user", id).Msg("rückkehrzeit speichern")
				err = errTerminalIdleSave
			}
			userRedirect(w, r, id, "master", "", err)
			return
		}
		h.notifyTerminalSettings(id)
	}
	if loginSent {
		oldLS, _ := h.terminalLoginSettings(ctx, id)
		ls := terminalLoginSettings{ManualLogin: v("terminal_manual_login"), PasswordButton: r.FormValue("terminal_password_button") == "on", CardNotify: oldLS.CardNotify}
		if err := h.saveTerminalLoginSettings(ctx, id, ls); err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("anmeldeart speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		if oldLS.ManualLogin != ls.ManualLogin || oldLS.PasswordButton != ls.PasswordButton {
			h.addHistory(ctx, "user", id, "update", "Anmeldung ohne Kartenleser", loginSummary(oldLS), loginSummary(ls),
				"Anmeldung ohne Kartenleser: "+loginKindLabel(ls.ManualLogin), getUser(r).ID)
		}
		h.notifyTerminalSettings(id)
	}
	if notifySent {
		oldLS, _ := h.terminalLoginSettings(ctx, id)
		if err := h.saveTerminalCardNotify(ctx, id, notifyKinds); err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("benachrichtigung speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		if o, n := cardNotifySummary(oldLS.CardNotify), cardNotifySummary(notifyKinds); o != n {
			h.addHistory(ctx, "user", id, "update", "Benachrichtigung beim Kartenlesen", o, n,
				"Benachrichtigung beim Kartenlesen: "+n, getUser(r).ID)
		}
		h.notifyTerminalSettings(id)
	}
	if globalSent {
		oldLS, _ := h.terminalLoginSettings(ctx, id)
		on := r.FormValue("terminal_global_screen") == "on"
		if err := h.saveTerminalGlobalScreen(ctx, id, on); err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("globales terminal speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		if oldLS.GlobalScreen != on {
			yn := map[bool]string{true: "an", false: "aus"}
			h.addHistory(ctx, "user", id, "update", "Globales Terminal (Infobildschirm)", yn[oldLS.GlobalScreen], yn[on],
				"Globales Terminal (Infobildschirm): "+yn[on], getUser(r).ID)
		}
		h.notifyTerminalSettings(id)
	}
	if saverSent {
		on := r.FormValue("terminal_saver_slides") == "on"
		// nur ändern, wenn die Person den Schalter gegenüber dem angezeigten Stand (orig_saver_slides) geändert hat:
		// sonst würde ein Speichern des Formulars eine zwischenzeitliche Änderung des Terminals überschreiben
		if fnUnchangedByForm(r, "saver_slides", on) {
			// nichts zu tun
		} else {
			cs, err := h.setTerminalFunctionsDetail(ctx, id, map[string]bool{"saver_slides": on})
			if err != nil {
				componentLog("terminal").Error().Err(err).Str("user", id).Msg("folienschau-schoner speichern")
				userRedirect(w, r, id, "master", "", errTerminalLoginSave)
				return
			}
			yn := map[bool]string{true: "an", false: "aus"}
			for _, c := range cs {
				h.addHistory(ctx, "user", id, "update", "Folienschau als Bildschirmschoner", yn[c.Old], yn[c.New],
					"Folienschau als Bildschirmschoner: "+yn[c.New], getUser(r).ID)
			}
			if len(cs) > 0 {
				h.notifyTerminalSettings(id)
			}
		}
	}
	if fnSent {
		if err := h.saveTerminalFunctionsForm(ctx, r, id); err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("funktionen speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
		// Abteilungen und Bearbeiten am Terminal (eigene Marker, damit ältere Formulare nichts zurücksetzen)
		if _, sent := r.Form["terminal_depts_sent"]; sent {
			if err := h.saveTerminalDepartmentsForm(ctx, r.Form["terminal_depts"], id, getUser(r).ID); err != nil {
				componentLog("terminal").Error().Err(err).Str("user", id).Msg("abteilungen des terminals speichern")
				userRedirect(w, r, id, "master", "", errTerminalLoginSave)
				return
			}
		}
		if _, sent := r.Form["terminal_vorg_modus"]; sent {
			if err := h.saveTerminalVorgaengeModus(ctx, id, r.FormValue("terminal_vorg_modus"), getUser(r).ID); err != nil {
				componentLog("terminal").Error().Err(err).Str("user", id).Msg("bearbeiten am terminal speichern")
				userRedirect(w, r, id, "master", "", errTerminalLoginSave)
				return
			}
		}
		h.notifyTerminalSettings(id)
	}
	if shiftPlanSent {
		if err := h.saveTerminalShiftPlan(ctx, id, r.FormValue("terminal_shift_plan"), getUser(r).ID); err != nil {
			if errors.Is(err, errShiftPlanGone) {
				userRedirect(w, r, id, "master", "", err)
				return
			}
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("schichtplan beim öffnen speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
	}
	// Freier Terminal-Benutzer: eigener Marker, nur Benutzerverwaltung, nur Systembenutzer
	if _, sent := r.Form["terminal_free_sent"]; sent {
		sys, err := h.isTerminalUser(ctx, id)
		if err == nil && sys {
			err = h.saveTerminalFree(ctx, id, r.FormValue("terminal_free") == "on", getUser(r).ID)
		}
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("freien terminal-benutzer speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
	}
	// Personenauswahl am Terminal (zusätzliche Quellen): eigener Marker, nur Benutzerverwaltung, nur Terminals
	if _, sent := r.Form["terminal_pick_sent"]; sent {
		sys, err := h.isTerminalUser(ctx, id)
		if err == nil && sys {
			err = h.saveTerminalPickSources(ctx, id, r.Form["terminal_pick_groups"], r.Form["terminal_pick_depts"], r.Form["terminal_pick_people"], getUser(r).ID)
			if err == nil {
				h.notifyTerminalSettings(id)
			}
		}
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("auswahl am terminal speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
	}
	// Lageplan am Terminal: eigener Marker, nur Benutzerverwaltung, nur Terminals
	if _, sent := r.Form["terminal_site_plan_sent"]; sent {
		sys, err := h.isTerminalUser(ctx, id)
		if err == nil && sys {
			err = h.saveTerminalSitePlan(r, id, v("terminal_site_plan_mode"), v("terminal_site_plan"), v("terminal_site_plan_for"), getUser(r).ID)
			if err == nil {
				h.notifyTerminalSettings(id)
			}
		}
		if err != nil {
			componentLog("terminal").Error().Err(err).Str("user", id).Msg("lageplan am terminal speichern")
			userRedirect(w, r, id, "master", "", errTerminalLoginSave)
			return
		}
	}
	// Leitstand des Terminals: direkt gewählt geht vor Gruppe/Abteilung
	if _, sent := r.Form["leitstand_id"]; sent {
		if _, err := h.db.Exec(ctx, `
			UPDATE users SET leitstand_id = CASE WHEN is_system_user THEN NULLIF($1, '')::uuid END
			WHERE id = $2::uuid`, v("leitstand_id"), id); err != nil {
			userRedirect(w, r, id, "master", "", err)
			return
		}
	}
	h.logMasterChanges(r, id, old)
	userRedirect(w, r, id, "overview", "Stammdaten gespeichert", nil)
}

// logMasterChanges vermerkt geänderte Stammdaten in der Historie der Person.
func (h *Handler) logMasterChanges(r *http.Request, id string, old userMaster) {
	ctx := r.Context()
	n := h.loadUserMaster(ctx, id)
	yes := func(b bool) string {
		if b {
			return "ja"
		}
		return "nein"
	}
	changes := [][3]string{
		{"Personalnummer", old.PersonnelNo, n.PersonnelNo}, {"Funktion", old.JobTitle, n.JobTitle},
		{"Kostenstelle", old.CostCenterName, n.CostCenterName}, {"Standort", old.WorkLocation, n.WorkLocation},
		{"Durchwahl", old.PhoneInternal, n.PhoneInternal}, {"Mobil (dienstlich)", old.PhoneMobile, n.PhoneMobile},
		{"Eintritt", old.EntryDate, n.EntryDate}, {"Austritt", old.ExitDate, n.ExitDate}, {"Sprache", old.Language, n.Language},
		{"Broker Tickets", yes(old.BrokerTickets), yes(n.BrokerTickets)}, {"Broker Störungen", yes(old.BrokerFaults), yes(n.BrokerFaults)},
		{"Broker Aufgaben", yes(old.BrokerTasks), yes(n.BrokerTasks)}, {"Broker Wartungen", yes(old.BrokerMaintenance), yes(n.BrokerMaintenance)},
		{"Broker E-Mail-Eingang", yes(old.BrokerMail), yes(n.BrokerMail)},
		{"Terminal-Standort", old.TerminalInfraPath, n.TerminalInfraPath},
		{"Leitstand", old.LeitstandName, n.LeitstandName},
	}
	actor := getUser(r)
	for _, c := range changes {
		if c[1] != c[2] {
			_, _ = h.db.Exec(ctx, `
				INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, created_by, message)
				VALUES ('user', $1::uuid, 'update', $2, $3, $4, $5, 'Stammdaten geändert')`, id, c[0], c[1], c[2], nullID(actor.ID))
		}
	}
}

// UserPrivateSaveWeb speichert private Daten. In der Historie wird nur
// vermerkt, DASS sie geaendert wurden - nie die Werte.
func (h *Handler) UserPrivateSaveWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !h.canPrivateData(r, id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if t, err := h.loadAccount(ctx, id); err == nil && t != nil && t.IsExternal { // keine Privatdaten bei Zeitarbeitskräften
		http.Error(w, "Zeitarbeitskräfte haben keine Privatdaten", http.StatusForbidden)
		return
	}
	r.ParseForm()
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	birth, err := optDate(v("birth_date"))
	if err != nil {
		userRedirect(w, r, id, "private", "", err)
		return
	}
	if e := v("private_email"); e != "" && !strings.Contains(e, "@") {
		userRedirect(w, r, id, "private", "", errors.New("ungültige private E-Mail-Adresse"))
		return
	}
	actor := getUser(r)
	if _, err := h.db.Exec(ctx, `
		INSERT INTO user_private_data (user_id, birth_date, street, postal_code, city, country, private_phone, private_mobile,
		       private_email, emergency_contact_name, emergency_contact_relation, emergency_contact_phone, notes, updated_by, updated_at)
		VALUES ($1::uuid, $2::date, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NOW())
		ON CONFLICT (user_id) DO UPDATE SET birth_date=EXCLUDED.birth_date, street=EXCLUDED.street, postal_code=EXCLUDED.postal_code,
		       city=EXCLUDED.city, country=EXCLUDED.country, private_phone=EXCLUDED.private_phone, private_mobile=EXCLUDED.private_mobile,
		       private_email=EXCLUDED.private_email, emergency_contact_name=EXCLUDED.emergency_contact_name,
		       emergency_contact_relation=EXCLUDED.emergency_contact_relation, emergency_contact_phone=EXCLUDED.emergency_contact_phone,
		       notes=EXCLUDED.notes, updated_by=EXCLUDED.updated_by, updated_at=NOW()`,
		id, birth, v("street"), v("postal_code"), v("city"), v("country"), v("private_phone"), v("private_mobile"),
		v("private_email"), v("emergency_name"), v("emergency_relation"), v("emergency_phone"), v("private_notes"), nullID(actor.ID)); err != nil {
		userRedirect(w, r, id, "private", "", err)
		return
	}
	_, _ = h.db.Exec(ctx, `
		INSERT INTO record_history (ref_type, ref_id, action, created_by, message)
		VALUES ('user', $1::uuid, 'update', $2, 'Private Daten geändert')`, id, nullID(actor.ID))
	userRedirect(w, r, id, "private", "Private Daten gespeichert", nil)
}

// captureWriter nimmt die Antwort eines intern aufgerufenen Handlers auf.
type captureWriter struct {
	header http.Header
	status int
	body   strings.Builder
}

func (c *captureWriter) Header() http.Header { return c.header }
func (c *captureWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(b)
}
func (c *captureWriter) WriteHeader(status int) { c.status = status }

// UserChangeNotificationsWeb: POST /users/me/change-notifications (on=1|0) -
// Chat-Hinweise von PDH-System zu Aenderungen an eigenen Vorgaengen.
func (h *Handler) UserChangeNotificationsWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	on := r.FormValue("on") == "1"
	if _, err := h.db.Exec(r.Context(), `UPDATE users SET change_notifications = $2 WHERE id = $1::uuid`, u.ID, on); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if on {
		fmt.Fprint(w, `<span style="color:var(--green)"><i class="ti ti-check"></i> Hinweise eingeschaltet</span>`)
	} else {
		fmt.Fprint(w, `<span style="color:var(--muted)"><i class="ti ti-bell-off"></i> Hinweise ausgeschaltet</span>`)
	}
}
