package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

// Personalstamm: Abteilungen (Stammdaten statt Freitext am Benutzer) und
// Gruppen mit Mitgliedern (migrations/084). Pflegen darf, wer Benutzer
// verwalten darf (system.manage_users).

type deptView struct {
	ID, Name, Description, ManagerID, ManagerName string
	ParentID, ParentName                          string
	IsGlobal                                      bool   // uebergeordnet: Rollen sehen alle Vorgaenge
	StartPage, IdleTarget                         string // Startseite und Rücksprung (start_page.go): default|dashboard|leitstand, Rücksprung auch off
	ShiftModelID, ShiftModel                      string // Schichten der Abteilung (leer = wie übergeordnet), heute für „zu jedem Schichtbeginn“ im Labor (lab_trigger.go)
	MemberCount, RoleCount                        int
	Depth                                         int // Ebene im Baum (0 = oberste)

	IsTestLab    bool            // interne Prüfstelle (Messmittel-Kalibrierung)
	Officers     map[string]bool // Prüfverantwortliche (Benutzer-ID)
	OfficerNames []string
}

// Indent: Einrueckung fuer Auswahllisten und Baumansicht.
func (d deptView) Indent() string { return strings.Repeat("— ", d.Depth) }

// sortDeptTree ordnet Abteilungen als Baum (Eltern vor Kindern, je Ebene nach Name).
func sortDeptTree(list []deptView) []deptView {
	byParent := map[string][]deptView{}
	ids := map[string]bool{}
	for _, d := range list {
		ids[d.ID] = true
	}
	for _, d := range list {
		p := d.ParentID
		if !ids[p] {
			p = ""
		}
		byParent[p] = append(byParent[p], d)
	}
	var out []deptView
	seen := map[string]bool{}
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, d := range byParent[parent] {
			if seen[d.ID] || depth > 50 {
				continue
			}
			seen[d.ID] = true
			d.Depth = depth
			out = append(out, d)
			walk(d.ID, depth+1)
		}
	}
	walk("", 0)
	for _, d := range list { // Reste (Zyklen) unten anhaengen
		if !seen[d.ID] {
			out = append(out, d)
		}
	}
	return out
}

type groupView struct {
	ID, Name, Description, DepartmentID, DepartmentName, LeadID, LeadName string
	MemberIDs                                                             map[string]bool
	MemberNames                                                           []string
}

// UserGroupRef: Gruppe, in der eine Person Mitglied ist.
type UserGroupRef struct{ ID, Name string }

type OrgUnitsData struct {
	BaseData
	Departments []deptView
	Groups      []groupView
	Users       []UserOption
	ShiftModels []UserOption // aktive Schichtmodelle (ID, Name)
	Message     string
	Error       string
	DutyDept    string // Abteilung mit betrieblichen Pflichten: Links zur Meldung
	HomeReauth  bool   // Modus "on": Kennwortfeld beim Umhängen/Löschen im Bereich einer Stammabteilung (admin_home_gate.go)
}

func (h *Handler) loadDepartments(ctx context.Context) []deptView {
	rows, err := h.db.Query(ctx, `
		SELECT d.id::text, d.name, d.description, COALESCE(d.manager_id::text, ''),
		       COALESCE(m.first_name || ' ' || m.last_name, ''),
		       COALESCE(d.parent_id::text, ''), COALESCE(p.name, ''), d.is_global, d.is_test_lab, d.start_page, d.idle_target,
		       COALESCE(d.shift_model_id::text, ''), COALESCE(sm.name, ''),
		       (SELECT COUNT(*) FROM users u WHERE u.department_id = d.id AND u.active),
		       (SELECT COUNT(*) FROM roles r WHERE r.department_id = d.id)
		  FROM departments d
		  LEFT JOIN users m ON m.id = d.manager_id
		  LEFT JOIN departments p ON p.id = d.parent_id
		  LEFT JOIN shift_models sm ON sm.id = d.shift_model_id
		 WHERE d.active
		 ORDER BY lower(d.name)`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []deptView
	for rows.Next() {
		var d deptView
		if rows.Scan(&d.ID, &d.Name, &d.Description, &d.ManagerID, &d.ManagerName, &d.ParentID, &d.ParentName, &d.IsGlobal, &d.IsTestLab, &d.StartPage, &d.IdleTarget, &d.ShiftModelID, &d.ShiftModel, &d.MemberCount, &d.RoleCount) == nil {
			out = append(out, d)
		}
	}
	rows.Close()
	h.loadTestOfficers(ctx, out)
	return sortDeptTree(out)
}

// loadTestOfficers: Prüfverantwortliche je Abteilung.
func (h *Handler) loadTestOfficers(ctx context.Context, list []deptView) {
	idx := map[string]int{}
	for i := range list {
		idx[list[i].ID] = i
		list[i].Officers = map[string]bool{}
	}
	rows, err := h.db.Query(ctx, `SELECT o.department_id::text, u.id::text, TRIM(u.first_name || ' ' || u.last_name)
		FROM department_test_officers o JOIN users u ON u.id = o.user_id WHERE u.active ORDER BY u.last_name, u.first_name`)
	if err != nil {
		componentLog("messmittel").Warn().Err(err).Msg("prüfverantwortliche laden")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var did, uid, name string
		if rows.Scan(&did, &uid, &name) != nil {
			continue
		}
		if i, ok := idx[did]; ok {
			list[i].Officers[uid] = true
			list[i].OfficerNames = append(list[i].OfficerNames, name)
		}
	}
}

// departmentNames: Auswahlliste fuer das Abteilungsfeld am Benutzer.
func (h *Handler) departmentNames(ctx context.Context) []string {
	var out []string
	for _, d := range h.loadDepartments(ctx) {
		out = append(out, d.Name)
	}
	return out
}

func (h *Handler) loadGroups(ctx context.Context) []groupView {
	rows, err := h.db.Query(ctx, `
		SELECT g.id::text, g.name, g.description, COALESCE(g.department_id::text, ''), COALESCE(d.name, ''),
		       COALESCE(g.lead_id::text, ''), COALESCE(l.first_name || ' ' || l.last_name, '')
		  FROM user_groups g
		  LEFT JOIN departments d ON d.id = g.department_id
		  LEFT JOIN users l ON l.id = g.lead_id
		 WHERE g.active
		 ORDER BY lower(g.name)`)
	if err != nil {
		return nil
	}
	var out []groupView
	idx := map[string]int{}
	for rows.Next() {
		g := groupView{MemberIDs: map[string]bool{}}
		if rows.Scan(&g.ID, &g.Name, &g.Description, &g.DepartmentID, &g.DepartmentName, &g.LeadID, &g.LeadName) == nil {
			idx[g.ID] = len(out)
			out = append(out, g)
		}
	}
	rows.Close()
	mrows, err := h.db.Query(ctx, `
		SELECT m.group_id::text, u.id::text, u.first_name || ' ' || u.last_name
		  FROM user_group_members m JOIN users u ON u.id = m.user_id
		 WHERE u.active
		 ORDER BY u.last_name, u.first_name`)
	if err != nil {
		return out
	}
	defer mrows.Close()
	for mrows.Next() {
		var gid, uid, name string
		if mrows.Scan(&gid, &uid, &name) != nil {
			continue
		}
		if i, ok := idx[gid]; ok {
			out[i].MemberIDs[uid] = true
			out[i].MemberNames = append(out[i].MemberNames, name)
		}
	}
	return out
}

// userGroups: Gruppen einer Person (Benutzer-Detailseite).
func (h *Handler) userGroups(ctx context.Context, userID string) []UserGroupRef {
	rows, err := h.db.Query(ctx, `
		SELECT g.id::text, g.name FROM user_group_members m JOIN user_groups g ON g.id = m.group_id
		 WHERE m.user_id = $1::uuid AND g.active ORDER BY lower(g.name)`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []UserGroupRef
	for rows.Next() {
		var g UserGroupRef
		if rows.Scan(&g.ID, &g.Name) == nil {
			out = append(out, g)
		}
	}
	return out
}

// OrgUnitsPage: GET /admin/org-units – Abteilungen & Gruppen.
func (h *Handler) OrgUnitsPage(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	ctx := r.Context()
	duties := r.URL.Query().Get("pflichten")
	if !bareUUIDRe.MatchString(duties) {
		duties = ""
	}
	h.render(w, "org_units", OrgUnitsData{
		DutyDept:    duties,
		BaseData:    h.baseData(r, "org_units", "Abteilungen & Gruppen", "Personalstamm"),
		Departments: h.loadDepartments(ctx),
		Groups:      h.loadGroups(ctx),
		Users:       h.userOptions(ctx),
		ShiftModels: h.shiftModelOptions(ctx),
		Message:     r.URL.Query().Get("msg"),
		Error:       r.URL.Query().Get("err"),
		HomeReauth:  h.adminHomeMode(ctx) == "on",
	})
}

// shiftModelOptions: aktive Schichtmodelle zur Auswahl.
func (h *Handler) shiftModelOptions(ctx context.Context) []UserOption {
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM shift_models WHERE active ORDER BY lower(name), id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []UserOption
	for rows.Next() {
		var o UserOption
		if rows.Scan(&o.ID, &o.Name) == nil {
			out = append(out, o)
		}
	}
	return out
}

// deptDutiesError: An der Abteilung hängen betriebliche Pflichten des Rechtskatasters; die Seite verlinkt sie.
type deptDutiesError struct {
	dept     string
	n, ended int
}

func (e *deptDutiesError) Error() string {
	s := "Zu dieser Abteilung gehört noch 1 betriebliche Pflicht des Rechtskatasters"
	if e.n != 1 {
		s = fmt.Sprintf("Zu dieser Abteilung gehören noch %d betriebliche Pflichten des Rechtskatasters", e.n)
	}
	if e.ended > 0 {
		s += fmt.Sprintf(" (davon %d beendet)", e.ended)
	}
	s += ". Bitte dort zuerst eine andere Abteilung oder „Ganzer Betrieb“ eintragen."
	if e.ended > 0 {
		s += " Eine beendete Pflicht dafür wieder aufnehmen, umhängen und erneut beenden."
	}
	return s
}

// deptDuties sperrt die Abteilung und zählt ihre betrieblichen Pflichten (nil = keine). Eine Pflicht, die gerade
// dazukommt, wartet auf das Löschen und wird dann abgelehnt.
func deptDuties(ctx context.Context, tx pgx.Tx, id string) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM departments WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
		return err
	}
	e := &deptDutiesError{dept: id}
	if err := tx.QueryRow(ctx, `SELECT count(*), count(ended_at) FROM legal_duties WHERE department_id = $1::uuid`, id).Scan(&e.n, &e.ended); err != nil {
		return err
	}
	if e.n > 0 {
		return e
	}
	return nil
}

func orgRedirect(w http.ResponseWriter, r *http.Request, anchor, msg string, err error) {
	target := "/admin/org-units?"
	if err != nil {
		s := err.Error()
		if strings.Contains(s, "idx_departments_name") || strings.Contains(s, "idx_user_groups_name") {
			s = "Dieser Name ist bereits vergeben"
		} else {
			s = database.UserError(err).Error()
		}
		target += "err=" + url.QueryEscape(s)
		var du *deptDutiesError
		if errors.As(err, &du) {
			target += "&pflichten=" + url.QueryEscape(du.dept)
		}
	} else {
		target += "msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, target+"#"+anchor, http.StatusSeeOther)
}

// DepartmentSaveWeb: POST /admin/departments – anlegen oder (mit id) aendern.
func (h *Handler) DepartmentSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len([]rune(name)) > 100 {
		orgRedirect(w, r, "departments", "", errors.New("Name ist Pflicht (höchstens 100 Zeichen)"))
		return
	}
	desc := strings.TrimSpace(r.FormValue("description"))
	manager := nullID(r.FormValue("manager_id"))
	parent := strings.TrimSpace(r.FormValue("parent_id"))
	global := r.FormValue("is_global") != ""
	lab := r.FormValue("is_test_lab") != ""
	startPage, idleTarget := strings.TrimSpace(r.FormValue("start_page")), strings.TrimSpace(r.FormValue("idle_target"))
	if startPage == "" { // alte Formulare ohne die Felder: nichts ändern, neue Abteilung wie bisher
		startPage = startChoiceInherit
	}
	if idleTarget == "" {
		idleTarget = startChoiceInherit
	}
	if startPage != startChoiceInherit && !startChoiceOK(startPage) || idleTarget != startChoiceInherit && !idleChoiceOK(idleTarget) {
		orgRedirect(w, r, "departments", "", errors.New("Startseite oder Rücksprung ist unbekannt"))
		return
	}
	id :=strings.TrimSpace(r.FormValue("id"))
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		orgRedirect(w, r, "departments", "", err)
		return
	}
	defer tx.Rollback(ctx)
	// Alle Änderungen am Abteilungsbaum und an Stammabteilungen laufen unter einer Sperre: Prüfung und Schreiben sehen
	// denselben Stand (admin_home_gate.go).
	if err := adminHomeLockTx(ctx, tx); err != nil {
		orgRedirect(w, r, "departments", "", err)
		return
	}
	// keine Zyklen: die uebergeordnete Abteilung darf nicht darunter liegen (unter der Sperre, im selben Stand wie das Schreiben)
	if id != "" && parent != "" {
		var cycle bool
		if err := tx.QueryRow(ctx, `
			WITH RECURSIVE up AS (
				SELECT id, parent_id, 0 AS depth FROM departments WHERE id = $1::uuid
				UNION ALL SELECT d.id, d.parent_id, up.depth + 1 FROM up JOIN departments d ON d.id = up.parent_id WHERE up.depth < 50)
			SELECT EXISTS (SELECT 1 FROM up WHERE id = $2::uuid)`, parent, id).Scan(&cycle); err != nil {
			orgRedirect(w, r, "departments", "", err)
			return
		}
		if cycle {
			orgRedirect(w, r, "departments", "", errors.New("Eine Abteilung kann nicht unter sich selbst oder einer ihrer Unterabteilungen liegen"))
			return
		}
	}
	// Zusatz-Administrator: nur unterhalb der eigenen Stammabteilung, nie mit Kennwort (extra_role_guard.go).
	if h.extraActor(r) != nil {
		t, k := id, "save"
		if t == "" {
			k = "create"
			if err := tx.QueryRow(ctx, `SELECT id::text FROM departments WHERE lower(name) = lower($1)`, name).Scan(&t); err != nil && !isNoRows(err) {
				orgRedirect(w, r, "departments", "", err)
				return
			} else if t != "" {
				k = "revive"
			}
		}
		if msg := h.extraTreeCheck(r, k, t, parent, global, strings.TrimSpace(r.FormValue("manager_id"))); msg != "" {
			orgRedirect(w, r, "departments", "", errors.New(msg))
			return
		}
	}
	// Der Vorgesetzte einer Abteilung ernennt Keyuser (extra_role.go): ihn setzen oder wechseln nur Administratoren ohne
	// Stammabteilung (sonst könnte sich jeder mit „Benutzer verwalten“ selbst zum Vorgesetzten machen).
	{
		t := id
		if t == "" {
			_ = tx.QueryRow(ctx, `SELECT id::text FROM departments WHERE lower(name) = lower($1)`, name).Scan(&t)
		}
		curManager := ""
		if t != "" {
			if err := tx.QueryRow(ctx, `SELECT COALESCE(manager_id::text, '') FROM departments WHERE id = $1::uuid`, t).Scan(&curManager); err != nil && !isNoRows(err) {
				orgRedirect(w, r, "departments", "", err)
				return
			}
		}
		if !strings.EqualFold(strings.TrimSpace(r.FormValue("manager_id")), curManager) && !h.extraActorFull(ctx, getUser(r)) {
			orgRedirect(w, r, "departments", "", errors.New("Den Vorgesetzten einer Abteilung setzt oder wechselt nur ein Administrator ohne Stammabteilung. Es wurde nichts geändert."))
			return
		}
	}
	// Abteilungsbaum im Bereich der Stammabteilung eines Administrators: Umhängen und Wiederbeleben nur mit frischer
	// Kennwort-Bestätigung (sonst ließe sich die Abteilungsgrenze ohne Kennwort verschieben). Lesefehler lehnen ab.
	if h.adminHomeModeFor(ctx, getUser(r).ID) != "off" {
		target, kind := id, "move"
		if target == "" { // „anlegen“ mit vorhandenem Namen belebt eine frühere Abteilung wieder
			if err := tx.QueryRow(ctx, `SELECT id::text FROM departments WHERE lower(name) = lower($1)`, name).Scan(&target); err != nil && !isNoRows(err) {
				orgRedirect(w, r, "departments", "", err)
				return
			}
			if target != "" {
				kind = "revive"
			}
		}
		if target != "" {
			var oldParent *string
			if err := tx.QueryRow(ctx, `SELECT parent_id::text FROM departments WHERE id = $1::uuid`, target).Scan(&oldParent); err != nil && !isNoRows(err) {
				orgRedirect(w, r, "departments", "", err)
				return
			}
			if kind == "revive" || (oldParent == nil && parent != "") || (oldParent != nil && !strings.EqualFold(*oldParent, parent)) {
				if ok, msg := h.adminHomeDeptTreeGuard(r, tx, adminHomeTreeOp{kind: kind, target: target, newParent: parent}); !ok {
					orgRedirect(w, r, "departments", "", errors.New(msg))
					return
				}
			}
		}
	}
	if id != "" {
		_, err = tx.Exec(ctx, `UPDATE departments SET name=$1, description=$2, manager_id=$3, parent_id=$4, is_global=$5, is_test_lab=$6, start_page=$8, idle_target=$9 WHERE id=$7::uuid`,
			name, desc, manager, nullID(parent), global, lab, id, startPage, idleTarget)
	} else {
		// eine frueher geloeschte Abteilung gleichen Namens wird wiederbelebt
		err = tx.QueryRow(ctx, `
			INSERT INTO departments (name, description, manager_id, parent_id, is_global, is_test_lab, start_page, idle_target) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT ((lower(name))) DO UPDATE SET active = true, description = EXCLUDED.description, manager_id = EXCLUDED.manager_id,
			       parent_id = EXCLUDED.parent_id, is_global = EXCLUDED.is_global, is_test_lab = EXCLUDED.is_test_lab,
			       start_page = EXCLUDED.start_page, idle_target = EXCLUDED.idle_target
			RETURNING id::text`,
			name, desc, manager, nullID(parent), global, lab, startPage, idleTarget).Scan(&id)
	}
	// Schichtmodell: nur, wenn das Formular das Feld kennt (alte offene Seiten ändern nichts)
	if model, ok := r.Form["shift_model_id"]; ok && err == nil {
		m := strings.TrimSpace(model[0])
		if m != "" {
			var known bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM shift_models WHERE id::text = lower($1))`, m).Scan(&known); err == nil && !known {
				err = errors.New("Das gewählte Schichtmodell gibt es nicht mehr. Bitte die Seite neu laden.")
			}
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE departments SET shift_model_id = $2 WHERE id = $1::uuid`, id, nullID(m))
		}
	}
	// Prüfverantwortliche wie angekreuzt (Recht, an die Abteilung gebunden: system.manage_users)
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM department_test_officers WHERE department_id = $1::uuid`, id)
	}
	for _, uid := range r.Form["officer_ids"] {
		if err != nil {
			break
		}
		if uid = strings.TrimSpace(uid); uid != "" {
			_, err = tx.Exec(ctx, `INSERT INTO department_test_officers (department_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, id, uid)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err == nil {
		h.extraRefresh(ctx) // erst nach dem Commit: Zwischenspeicher der Grenze und der Zusatzrollen lesen den neuen Stand
		startChoiceRefresh() // Startseite/Rücksprung der Abteilung (start_page.go)
	}
	orgRedirect(w, r, "departments", "Abteilung gespeichert", err)
}

// DepartmentDeleteWeb: Abteilung entfernen; Mitarbeitende, Rollen und Gruppen
// verlieren nur die Zuordnung.
func (h *Handler) DepartmentDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	// Eine Prüfstelle, bei der gerade Messmittel liegen, bleibt: sonst stünden sie als „extern“ ohne
	// Kalibrierstelle da.
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		orgRedirect(w, r, "departments", "", err)
		return
	}
	defer tx.Rollback(ctx)
	if err := adminHomeLockTx(ctx, tx); err != nil {
		orgRedirect(w, r, "departments", "", err)
		return
	}
	if msg := h.extraTreeCheck(r, "delete", id, "", false, ""); msg != "" { // Zusatz-Administrator: nur unterhalb der Stammabteilung
		orgRedirect(w, r, "departments", "", errors.New(msg))
		return
	}
	if ok, msg := h.adminHomeDeptTreeGuard(r, tx, adminHomeTreeOp{kind: "delete", target: id}); !ok {
		orgRedirect(w, r, "departments", "", errors.New(msg))
		return
	}
	if err := deptDuties(ctx, tx, id); err != nil {
		orgRedirect(w, r, "departments", "", err)
		return
	}
	// Einsätze der Abteilung verschwinden mit ihr (Migration 484) – im Projektverlauf festhalten
	planned, err := resourceDeptProjects(ctx, tx, id)
	if err != nil {
		orgRedirect(w, r, "departments", "", err)
		return
	}
	tag, err := tx.Exec(ctx, `DELETE FROM departments WHERE id = $1::uuid
		AND NOT EXISTS (SELECT 1 FROM gauges WHERE calib_department_id = $1::uuid AND status = 'external' AND hidden_at IS NULL)`, id)
	if err == nil {
		err = tx.Commit(ctx)
		if err == nil {
			h.extraRefresh(ctx) // Zusatzrollen der Personen dieser Abteilung entfallen mit ihr (Migration 430)
			if u := getUser(r); u != nil && tag.RowsAffected() > 0 {
				for _, project := range planned {
					h.addHistory(ctx, "project", project, "update", "resources", "", "", "Ressource entfernt: Abteilung gelöscht", u.ID)
				}
			}
		}
	}
	if err == nil && tag.RowsAffected() == 0 {
		var busy bool
		err = h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM departments WHERE id = $1::uuid)`, id).Scan(&busy)
		if err == nil && busy {
			err = errors.New("Bei dieser Prüfstelle liegen noch Messmittel. Bitte erst zurückerfassen oder kalibrieren")
		}
	}
	orgRedirect(w, r, "departments", "Abteilung entfernt", err)
}

// GroupSaveWeb: POST /admin/groups – anlegen oder aendern, inkl. Mitglieder.
func (h *Handler) GroupSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len([]rune(name)) > 100 {
		orgRedirect(w, r, "groups", "", errors.New("Name ist Pflicht (höchstens 100 Zeichen)"))
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		orgRedirect(w, r, "groups", "", err)
		return
	}
	defer tx.Rollback(ctx)
	id := strings.TrimSpace(r.FormValue("id"))
	desc := strings.TrimSpace(r.FormValue("description"))
	// Zusatz-Administrator: Gruppe, Abteilung, Leiter und Mitglieder nur aus dem eigenen Abteilungsbaum
	extraTree := []string(nil)
	if actor := h.extraActor(r); actor != nil {
		dept := strings.TrimSpace(r.FormValue("department_id"))
		persons := append([]string{r.FormValue("lead_id")}, r.Form["member_ids"]...)
		if h.extraGroupGuard(w, r, id, &dept, persons) {
			return
		}
		for d := range h.extraTreeIDs(ctx, actor.ID) {
			extraTree = append(extraTree, d)
		}
	}
	if id != "" {
		_, err = tx.Exec(ctx, `UPDATE user_groups SET name=$1, description=$2, department_id=$3, lead_id=$4 WHERE id=$5::uuid`,
			name, desc, nullID(r.FormValue("department_id")), nullID(r.FormValue("lead_id")), id)
	} else {
		err = tx.QueryRow(ctx, `INSERT INTO user_groups (name, description, department_id, lead_id) VALUES ($1, $2, $3, $4) RETURNING id::text`,
			name, desc, nullID(r.FormValue("department_id")), nullID(r.FormValue("lead_id"))).Scan(&id)
	}
	if err == nil && extraTree != nil {
		// nur Mitglieder aus dem eigenen Baum ersetzen; Mitglieder anderer Abteilungen bleiben unberührt
		_, err = tx.Exec(ctx, `DELETE FROM user_group_members m USING users u
			WHERE m.group_id = $1::uuid AND u.id = m.user_id AND u.department_id::text = ANY($2::text[])
			AND NOT u.directory_copy AND u.directory_lock = ''`, id, extraTree)
	} else if err == nil {
		// Kopien und über domainctl Gesperrte stehen nicht im Formular: ihre Mitgliedschaft bleibt
		_, err = tx.Exec(ctx, `DELETE FROM user_group_members m USING users u
			WHERE m.group_id = $1::uuid AND u.id = m.user_id AND NOT u.directory_copy AND u.directory_lock = ''`, id)
	}
	for _, uid := range r.Form["member_ids"] {
		if err != nil {
			break
		}
		if uid = strings.TrimSpace(uid); uid != "" {
			_, err = tx.Exec(ctx, `INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, id, uid)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err == nil { // Gruppenmitglieder gehören zu den Personen der Anlagen im Bau
		h.forgetConstruction()
	}
	orgRedirect(w, r, "groups", "Gruppe gespeichert", err)
}

func (h *Handler) GroupDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if h.extraGroupGuard(w, r, chi.URLParam(r, "id"), nil, nil) { // Zusatz-Administrator: nur Gruppen des eigenen Baums
		return
	}
	_, err := h.db.Exec(r.Context(), `DELETE FROM user_groups WHERE id = $1::uuid`, chi.URLParam(r, "id"))
	if err == nil {
		h.forgetConstruction()
	}
	orgRedirect(w, r, "groups", "Gruppe entfernt", err)
}

// UserGroupsSaveWeb: POST /users/{id}/groups – Gruppen einer Person setzen
// (Benutzer-Detailseite, Reiter Stammdaten).
func (h *Handler) UserGroupsSaveWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	u, err := h.loadAccount(ctx, id)
	if err != nil || u == nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	// Mitglied einer Gruppe = beteiligt an deren Vorgängen (dept_scope.go): nur die Verwaltung des Kontos
	if !h.mayManageAccount(r, id, string(u.Role)) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		userRedirect(w, r, id, "master", "", err)
		return
	}
	defer tx.Rollback(ctx)
	// Zusatz-Administrator: nur Gruppen des eigenen Abteilungsbaums wählen und entfernen (Mitgliedschaften in anderen bleiben)
	var extraTree []string
	if actor := h.extraActor(r); actor != nil {
		tree := h.extraTreeIDs(ctx, actor.ID)
		if len(tree) == 0 {
			http.Error(w, tr(h.requestLang(r), msgExtraGroup), http.StatusForbidden)
			return
		}
		for d := range tree {
			extraTree = append(extraTree, d)
		}
		for _, gid := range r.Form["group_ids"] {
			if gid = strings.TrimSpace(gid); gid == "" {
				continue
			}
			var d string
			if e := tx.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM user_groups WHERE id = $1::uuid`, gid).Scan(&d); e != nil || !tree[strings.ToLower(d)] {
				http.Error(w, tr(h.requestLang(r), msgExtraGroup), http.StatusForbidden)
				return
			}
		}
	}
	if extraTree != nil {
		_, err = tx.Exec(ctx, `DELETE FROM user_group_members m USING user_groups g
			WHERE m.user_id = $1::uuid AND g.id = m.group_id AND g.department_id::text = ANY($2::text[])`, id, extraTree)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM user_group_members WHERE user_id = $1::uuid`, id)
	}
	for _, gid := range r.Form["group_ids"] {
		if err != nil {
			break
		}
		if gid = strings.TrimSpace(gid); gid != "" {
			_, err = tx.Exec(ctx, `INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, gid, id)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err == nil {
		h.forgetConstruction() // Gruppen der Person: Personen der Anlagen im Bau
		h.addHistory(ctx, "user", id, "update", "Gruppen", "", "", "Gruppen geändert", getUser(r).ID)
	}
	userRedirect(w, r, id, "master", "Gruppen gespeichert", err)
}

// RoleDepartmentWeb: POST /admin/roles/{id}/department-web – Abteilung einer Rolle.
func (h *Handler) RoleDepartmentWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	role, err := h.rbac.GetRoleByID(r.Context(), id)
	if err != nil {
		http.Error(w, "Rolle nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.outranksRole(r, role.Key) {
		http.Error(w, "keine berechtigung, diese Rolle zu bearbeiten", http.StatusForbidden)
		return
	}
	r.ParseForm()
	if _, err := h.db.Exec(r.Context(), `UPDATE roles SET department_id = $1 WHERE id = $2::uuid`, nullID(r.FormValue("department_id")), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// roleDepartments: Rolle-ID -> Abteilungs-ID (Rollenseite).
func (h *Handler) roleDepartments(ctx context.Context) map[string]string {
	out := map[string]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(department_id::text, '') FROM roles`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, dep string
		if rows.Scan(&id, &dep) == nil {
			out[id] = dep
		}
	}
	return out
}
