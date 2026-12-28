package web

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/pkg/database"
)

// Projektmitglieder (Projektmodus B1, Aufgabe 9; Migration 259, Tabelle project_members).
//
// Die Personen eines Projekts sind die Mitgliederliste, die Projektleitung (responsible_to), die
// zuständigen Personen (record_assignees), wer es angelegt hat, und die Mitglieder der zugewiesenen Gruppe –
// dieselbe Menge wie die Sicht project_people (Anlagen im Bau) und die Beteiligung in scopeTables
// (Sicht auf das Projekt). Gepflegt wird hier nur die Mitgliederliste; die übrigen Quellen ändern
// sich über „Beteiligte“. Mitglieder pflegen darf die Projektleitung oder wer das Sonderrecht
// „Anlagen im Bau“ hat (mayManageMembers). Die Liste ist sofort sichtbar und nutzbar, auch ohne
// den Schalter des Projektmodus (Entscheidung des Anwenders 05.12.2026, Antwort 1: A).

// Quellen einer Person am Projekt (Anzeige auf der Karte „Mitglieder“).
const (
	projectSourceLead     = "Projektleitung"
	projectSourceAssigned = "Zuständig"
	projectSourceCreated  = "Angelegt"
	projectSourceMember   = "Mitglied"

	msgMembersNoRight  = "Keine Berechtigung: Mitglieder pflegt die Projektleitung oder wer das Sonderrecht „Anlagen im Bau“ hat."
	msgMemberNotInList = "Diese Person steht nicht in der Mitgliederliste. Projektleitung, Zuständige und Gruppe änderst du unter „Beteiligte“."
	// Systembenutzer (Terminals, Fremdprogramme) und Bots sind keine Mitglieder (Entwurf 4.3)
	msgMemberNotEligible = "Diese Person kann nicht Mitglied werden: Es gibt sie nicht, sie ist nicht aktiv oder sie ist ein Systembenutzer (Terminal, Fremdprogramm)."
)

// projectPerson: eine Person des Projekts mit ihrer stärksten Quelle. Removable: steht in der
// Mitgliederliste (auch wenn eine stärkere Quelle angezeigt wird – dann mit Schild „Mitglied“).
type projectPerson struct {
	UserID, Name, Source string
	Removable            bool
}

// projectConstruction: eine Anlage im Bau des Projekts (oberster Knoten, trägt das Kennzeichen).
type projectConstruction struct {
	ID, Path string
}

// projectSourceRank: Reihenfolge der Quellen (Leitung zuerst, Mitglied zuletzt).
func projectSourceRank(source string) int {
	switch {
	case source == projectSourceLead:
		return 1
	case source == projectSourceAssigned:
		return 2
	case source == projectSourceCreated:
		return 3
	case strings.HasPrefix(source, "Gruppe "):
		return 4
	}
	return 5
}

// sortProjectPeople: nach Quelle, dann Name; Quelle „Mitglied“ ist immer entfernbar.
func sortProjectPeople(in []projectPerson) []projectPerson {
	for i := range in {
		if in[i].Source == projectSourceMember {
			in[i].Removable = true
		}
	}
	sort.SliceStable(in, func(a, b int) bool {
		ra, rb := projectSourceRank(in[a].Source), projectSourceRank(in[b].Source)
		if ra != rb {
			return ra < rb
		}
		return strings.ToLower(in[a].Name) < strings.ToLower(in[b].Name)
	})
	return in
}

// projectPeople: alle Personen des Projekts, je Person einmal mit ihrer stärksten Quelle. Steht
// jemand zusätzlich in der Mitgliederliste, zeigt die Karte die stärkere Quelle und das Schild
// „Mitglied“ samt Entfernen (Korrektur A9 K2: sonst bliebe die Zeile nach dem Entzug der
// Zuständigkeit unsichtbar bestehen). Deaktivierte Personen tragen „(inaktiv)“ am Namen.
func (h *Handler) projectPeople(ctx context.Context, projectID string) ([]projectPerson, error) {
	if h.db == nil {
		return nil, errViewNoDB
	}
	rows, err := h.db.Query(ctx, `
		WITH p AS (SELECT id, responsible_to, assigned_to, created_by, assigned_group_id FROM projects WHERE id = $1::uuid),
		src AS (
			SELECT responsible_to AS uid, 1 AS rank, $2::text AS source FROM p WHERE responsible_to IS NOT NULL
			UNION ALL SELECT assigned_to, 2, $3::text FROM p WHERE assigned_to IS NOT NULL
			UNION ALL SELECT ra.user_id, 2, $3::text FROM record_assignees ra WHERE ra.ref_type = 'project' AND ra.ref_id = $1::uuid
			UNION ALL SELECT created_by, 3, $4::text FROM p WHERE created_by IS NOT NULL
			UNION ALL SELECT gm.user_id, 4, 'Gruppe „' || g.name || '“'
			  FROM p JOIN user_groups g ON g.id = p.assigned_group_id JOIN user_group_members gm ON gm.group_id = g.id
			UNION ALL SELECT pm.user_id, 5, $5::text FROM project_members pm WHERE pm.project_id = $1::uuid
		)
		SELECT DISTINCT ON (s.uid) s.uid::text,
		       COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), u.username)
		         || CASE WHEN u.active THEN '' ELSE ' (inaktiv)' END,
		       s.source,
		       EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = $1::uuid AND pm.user_id = s.uid)
		  FROM src s JOIN users u ON u.id = s.uid
		 ORDER BY s.uid, s.rank`,
		projectID, projectSourceLead, projectSourceAssigned, projectSourceCreated, projectSourceMember)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []projectPerson
	for rows.Next() {
		var p projectPerson
		if err := rows.Scan(&p.UserID, &p.Name, &p.Source, &p.Removable); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sortProjectPeople(out), nil
}

// projectConstructionRoots: die Anlagen im Bau des Projekts (oberste Knoten) mit Pfad.
func (h *Handler) projectConstructionRoots(ctx context.Context, projectID string) ([]projectConstruction, error) {
	if h.db == nil {
		return nil, errViewNoDB
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM infrastructure WHERE construction_project_id = $1::uuid ORDER BY name, id`, projectID)
	if err != nil {
		return nil, err
	}
	var out []projectConstruction
	for rows.Next() {
		var c projectConstruction
		if err := rows.Scan(&c.ID, &c.Path); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out { // Pfad erst nach dem Schließen der Abfrage (eine Verbindung je Anfrage)
		if p := h.infraPath(ctx, out[i].ID); p != "" {
			out[i].Path = p
		}
	}
	return out, nil
}

// fillProjectMembers: Karten „Mitglieder“ und „Anlagen im Bau“ der Projektseite. Fehler: Liste
// leer mit Hinweis (MembersErr), nie Knöpfe ohne geprüftes Recht.
func (h *Handler) fillProjectMembers(r *http.Request, projectID string, data *ProjectDetailData) {
	ctx := r.Context()
	people, err := h.projectPeople(ctx, projectID)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("mitglieder laden")
		data.MembersErr = true
		return
	}
	data.Members = people
	if roots, err := h.projectConstructionRoots(ctx, projectID); err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("anlagen im bau laden")
	} else {
		data.Construction = roots
	}
	data.CanManageMembers = h.mayManageMembers(r, projectID)
	if !data.CanManageMembers {
		return
	}
	known := make(map[string]bool, len(people))
	for _, p := range people { // wer schon dazugehört, steht nicht zur Auswahl
		known[strings.ToLower(p.UserID)] = true
	}
	opts, err := h.memberCandidates(ctx)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("personen zur auswahl laden")
		return
	}
	for _, o := range opts {
		if !known[strings.ToLower(o.ID)] {
			data.MemberOptions = append(data.MemberOptions, o)
		}
	}
}

// memberEligibleSQL: wer Mitglied werden kann – aktive Personen, keine Bots und keine
// Systembenutzer (Terminals, Fremdprogramme; Entwurf 4.3, Korrektur A9 W2). Alias u.
const memberEligibleSQL = `u.active AND NOT u.is_bot AND NOT u.is_system_user`

// memberCandidates: Personen zur Auswahl „Aufnehmen“ (memberEligibleSQL), nach Name.
func (h *Handler) memberCandidates(ctx context.Context) ([]UserOption, error) {
	rows, err := h.db.Query(ctx, `SELECT u.id::text,
	       COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), u.username) AS n
	  FROM users u WHERE `+memberEligibleSQL+` ORDER BY lower(COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), u.username)), u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserOption
	for rows.Next() {
		var o UserOption
		if err := rows.Scan(&o.ID, &o.Name); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// mayManageMembers: darf die angemeldete Person die Mitgliederliste des Projekts pflegen? Die
// Projektleitung (responsible_to) oder wer das Sonderrecht für eine Anlage im Bau des Projekts hat
// (am Datensatz, hasPermRec) und das Projekt sehen darf (canViewRec, wie beim Einschalten –
// Korrektur A9 K7); hat das Projekt keine Anlage im Bau, zählt seine Anlage, ohne Anlage das
// Sonderrecht überall. Jeder Fehler: nein.
func (h *Handler) mayManageMembers(r *http.Request, projectID string) bool {
	u := getUser(r)
	if u == nil || u.ID == "" || h.db == nil || !bareUUIDRe.MatchString(projectID) {
		return false
	}
	var lead, infra string
	var roots []string
	if err := h.db.QueryRow(r.Context(), `
		SELECT COALESCE(p.responsible_to::text, ''), COALESCE(p.infrastructure_id::text, ''),
		       ARRAY(SELECT i.id::text FROM infrastructure i WHERE i.construction_project_id = p.id ORDER BY i.id)
		  FROM projects p WHERE p.id = $1::uuid`, projectID).Scan(&lead, &infra, &roots); err != nil {
		return false
	}
	if lead != "" && strings.EqualFold(lead, u.ID) {
		return true
	}
	if h.rbac == nil || !h.hasPerm(r, permConstruction) || !h.canViewRec(r, "project", projectID) {
		return false
	}
	switch {
	case len(roots) > 0:
		for _, a := range roots {
			if h.hasPermRec(r, permConstruction, "infrastructure", a) {
				return true
			}
		}
		return false
	case infra != "":
		return h.hasPermRec(r, permConstruction, "infrastructure", infra)
	}
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permConstruction)
	return all
}

// memberWriteGate: gemeinsame Prüfungen beider Wege. true → beantwortet. Nur am aktiven Server
// (Spiegel: Sperrmeldung), gültige Kennung, Recht mayManageMembers.
func (h *Handler) memberWriteGate(w http.ResponseWriter, r *http.Request, projectID string) bool {
	if h.mirrorGate(w, r) {
		return true
	}
	if h.Mirror().On {
		h.mirrorRefuse(w, r)
		return true
	}
	lang := h.requestLang(r)
	if !bareUUIDRe.MatchString(projectID) {
		projectInfraMsg(w, r, http.StatusBadRequest, false, tr(lang, "Vorgang nicht gefunden"))
		return true
	}
	if !h.mayManageMembers(r, projectID) {
		projectInfraMsg(w, r, http.StatusForbidden, false, msgMembersNoRight)
		return true
	}
	return false
}

// memberDone: Antwort nach dem Speichern – htmx lädt die Seite neu, sonst zurück zur Projektseite.
func memberDone(w http.ResponseWriter, r *http.Request, projectID, msg string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Refresh", "true")
		projectInfraMsg(w, r, http.StatusOK, true, msg)
		return
	}
	http.Redirect(w, r, projectKeepFilters(r, "/projects/"+projectID), http.StatusSeeOther)
}

// memberHistory: Eintrag in der Historie des Projekts und jeder seiner Anlagen im Bau.
func (h *Handler) memberHistory(ctx context.Context, projectID, oldV, newV, msg, actor string) {
	h.addHistory(ctx, "project", projectID, "update", "members", oldV, newV, msg, actor)
	roots, err := h.projectConstructionRoots(ctx, projectID)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("anlagen im bau für die historie")
		return
	}
	for _, c := range roots {
		h.addHistory(ctx, "infrastructure", c.ID, "update", "members", oldV, newV, msg, actor)
	}
}

// memberName: Anzeigename einer Person. active: nur Personen, die Mitglied werden können
// (memberEligibleSQL: aktiv, kein Bot, kein Systembenutzer); ok = false: gibt es nicht (bzw. nicht so).
func (h *Handler) memberName(ctx context.Context, uid string, active bool) (name string, ok bool) {
	if !bareUUIDRe.MatchString(uid) || h.db == nil {
		return "", false
	}
	err := h.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')), ''), username)
		  FROM users u WHERE u.id = $1::uuid AND (NOT $2 OR (`+memberEligibleSQL+`))`, uid, active).Scan(&name)
	return name, err == nil
}

// ProjectMemberAddWeb: POST /projects/{id}/members (Feld user_id) – Person in die Mitgliederliste.
func (h *Handler) ProjectMemberAddWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if h.memberWriteGate(w, r, id) {
		return
	}
	_ = r.ParseForm()
	uid := strings.TrimSpace(r.FormValue("user_id"))
	name, ok := h.memberName(r.Context(), uid, true)
	if !ok {
		projectInfraMsg(w, r, http.StatusBadRequest, false, msgMemberNotEligible)
		return
	}
	actor := getUser(r).ID
	tag, err := h.db.Exec(r.Context(), `INSERT INTO project_members (project_id, user_id, added_by) VALUES ($1::uuid, $2::uuid, $3::uuid)
		ON CONFLICT (project_id, user_id) DO NOTHING`, id, uid, actor)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("mitglied aufnehmen")
		projectInfraMsg(w, r, http.StatusInternalServerError, false, database.UserError(err).Error())
		return
	}
	if tag.RowsAffected() == 0 {
		memberDone(w, r, id, name+" ist schon Mitglied.")
		return
	}
	h.forgetConstruction()
	h.memberHistory(r.Context(), id, "", name, "Mitglied „"+name+"“ aufgenommen", actor)
	memberDone(w, r, id, name+" aufgenommen")
}

// ProjectMemberRemoveWeb: POST /projects/{id}/members/{uid}/delete – Person aus der Mitgliederliste.
// Offene Vorgänge an den Anlagen im Bau bleiben ihr zugewiesen; sieht sie das Projekt danach nicht
// mehr, bekommt die Projektleitung (ohne sie: wer das Projekt angelegt hat) einen Hinweis mit der
// Zahl im System-Chat (Entscheidung des Anwenders 05.12.2026, Antwort 3: A).
func (h *Handler) ProjectMemberRemoveWeb(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), chi.URLParam(r, "uid")
	if h.memberWriteGate(w, r, id) {
		return
	}
	if !bareUUIDRe.MatchString(uid) {
		projectInfraMsg(w, r, http.StatusNotFound, false, msgMemberNotInList)
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, id, uid)
	if err != nil {
		componentLog("projekte").Error().Err(err).Str("projekt", id).Msg("mitglied entfernen")
		projectInfraMsg(w, r, http.StatusInternalServerError, false, database.UserError(err).Error())
		return
	}
	if tag.RowsAffected() == 0 {
		projectInfraMsg(w, r, http.StatusNotFound, false, msgMemberNotInList)
		return
	}
	h.forgetConstruction()
	name, _ := h.memberName(r.Context(), uid, false)
	if name == "" {
		name = "Eine Person"
	}
	actor := getUser(r).ID
	h.memberHistory(r.Context(), id, name, "", "Mitglied „"+name+"“ entfernt", actor)
	h.memberRemovedHint(r.Context(), id, uid, name)
	memberDone(w, r, id, name+" entfernt")
}
