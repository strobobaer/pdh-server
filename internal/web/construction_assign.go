package web

// Projektmodus Teil C: Zuweisen an Nicht-Mitglieder (Entwurf 4.3). Wer eine Anlage im Bau nicht sehen
// darf (weder im Projekt noch Sonderrecht), wird an ihr nicht neu zugewiesen – sonst läge der Vorgang bei
// jemandem, der ihn nicht öffnen kann. Wer Mitglieder pflegen darf, kann die Person mit derselben Anfrage
// aufnehmen (add_project_members=1). Wer schon am Vorgang steht, bleibt beim Speichern unbehelligt.
// Gilt für Eingaben von Personen; Pläne, Eskalation und Abgleich laufen wie bisher.

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/assignees"
	"pdh/pkg/response"
)

// constructionAssignFields: Felder, die Personen an einen Vorgang hängen.
var constructionAssignFields = []string{"assigned_to", "assignees", "assigned_to_ids", "assignee", "assignee_id", "responsible_to"}

// constructionAssignRoute: Weg eines Vorgangs; kind "" = aus dem Pfad (erste Klammer), id = letzte Klammer,
// create = Anlegen (ohne Kennung, die Anlage steht im Formular).
type constructionAssignRoute struct {
	path   *regexp.Regexp
	kind   string
	create bool
}

var constructionAssignRoutes = []constructionAssignRoute{
	{path: regexp.MustCompile(`^/(?:records|assignments)/(ticket|fault|maintenance_task|task|setup)/(` + uuidRe + `)(?:/people)?$`)},
	{path: regexp.MustCompile(`^(?:/api/v1)?/tickets/(` + uuidRe + `)(?:/.*)?$`), kind: "ticket"},
	{path: regexp.MustCompile(`^(?:/api/v1)?/faults/(` + uuidRe + `)(?:/.*)?$`), kind: "fault"},
	{path: regexp.MustCompile(`^(?:/api/v1)?/tasks/(` + uuidRe + `)(?:/.*)?$`), kind: "task"},
	{path: regexp.MustCompile(`^(?:/api/v1/maintenance/tasks|/maintenance|/planner/maintenance)/(` + uuidRe + `)(?:/.*)?$`), kind: "maintenance_task"},
	{path: regexp.MustCompile(`^(?:/api/v1)?/(?:tickets|faults|tasks|maintenance/tasks)/?$`), create: true},
}

// constructionAssignTarget: Art und Kennung des Vorgangs eines Wegs. ok = false: kein Weg, der zuweist.
func constructionAssignTarget(path string) (kind, id string, create, ok bool) {
	for _, rt := range constructionAssignRoutes {
		m := rt.path.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		if rt.create {
			return "", "", true, true
		}
		kind = rt.kind
		if kind == "" {
			kind = m[1]
		}
		return kind, strings.ToLower(m[len(m)-1]), false, true
	}
	return "", "", false, false
}

// constructionAssignNext setzt die Zuweisungs-Prüfung vor next (aus ConstructionWriteGuard).
func (h *Handler) constructionAssignNext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.constructionAssignRefused(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// constructionAssignRefused: true = beantwortet (Person ist kein Mitglied).
func (h *Handler) constructionAssignRefused(w http.ResponseWriter, r *http.Request) bool {
	kind, id, create, ok := constructionAssignTarget(r.URL.Path)
	if !ok || h.db == nil {
		return false
	}
	in, readable := constructionRequestValues(r, constructionAssignFields, "")
	people := in.ids
	if strings.HasPrefix(r.URL.Path, "/assignments/") {
		if who, isUser := strings.CutPrefix(strings.TrimSpace(r.PostFormValue("target")), "u:"); isUser {
			if p := constructionUUID(who); p != "" {
				people = append(people, p)
			}
		}
	}
	if !readable || len(people) == 0 {
		return false
	}
	ctx := r.Context()
	assets, readableAsset := constructionRequestValues(r, []string{"infrastructure_id"}, "")
	if !readableAsset {
		return false
	}
	infraID := ""
	if len(assets.ids) > 0 {
		infraID = assets.ids[0]
	}
	current := ""
	if !create {
		_, stored, err := h.recordScopeErr(ctx, kind, id)
		if err != nil {
			return false // unbekannter Vorgang: der Weg antwortet selbst
		}
		current = strings.ToLower(stored)
		if infraID == "" {
			infraID = current
		}
	}
	if infraID == "" {
		return false
	}
	snap, err := h.constructionSnap(ctx)
	if err != nil || snap == nil {
		return false // das Schreibnetz und die Rechteprüfung sperren selbst
	}
	info, building := snap.Infra[infraID]
	if !building {
		return false
	}
	// Namen und Projekt nur an Personen, die die Anlage selbst sehen; alle anderen weisen die übrigen Sperren ab.
	u := getUser(r)
	if u.ID == "" {
		uid, _ := h.requestCredentials(r)
		if uid == "" || h.users == nil {
			return false
		}
		if u, err = h.users.GetByID(ctx, uid); err != nil || u == nil {
			return false
		}
		r = r.WithContext(context.WithValue(ctx, "user", u)) //nolint:staticcheck // Schlüssel wie getUser
		ctx = r.Context()
	}
	if h.constructionSightFor(ctx, u.ID, string(u.Role)).Locked(infraID) {
		return false
	}
	already := map[string]bool{}
	if !create && infraID == current {
		if already, err = h.constructionAssigned(ctx, kind, id); err != nil {
			componentLog("rechte").Error().Err(err).Msg("anlage im bau: bisherige zuständige lesen")
			already = map[string]bool{}
		}
	}
	var fresh []string
	for _, p := range people {
		if !already[p] {
			fresh = append(fresh, p)
		}
	}
	if len(fresh) == 0 {
		return false
	}
	sees := map[string]bool{}
	for _, p := range h.constructionSeers(ctx, "infrastructure", infraID, fresh) {
		sees[p] = true
	}
	var outsiders, names []string
	for _, p := range fresh {
		if sees[p] {
			continue
		}
		name, known := h.memberName(ctx, p, true)
		if !known {
			continue // keine Person, die Mitglied werden kann (Gruppe, Systembenutzer): der Weg prüft selbst
		}
		outsiders, names = append(outsiders, p), append(names, name)
	}
	if len(outsiders) == 0 {
		return false
	}
	may := h.mayManageMembers(r, info.ProjectID)
	if may && (r.Header.Get("X-PDH-Add-Members") == "1" || r.FormValue("add_project_members") == "1") {
		for i, p := range outsiders {
			tag, err := h.db.Exec(ctx, `INSERT INTO project_members (project_id, user_id, added_by) VALUES ($1::uuid, $2::uuid, $3::uuid)
				ON CONFLICT (project_id, user_id) DO NOTHING`, info.ProjectID, p, u.ID)
			if err != nil {
				componentLog("projekte").Error().Err(err).Str("projekt", info.ProjectID).Msg("mitglied beim zuweisen aufnehmen")
				setErrHead(w, "Die Person konnte nicht ins Projekt aufgenommen werden.")
				http.Error(w, "Die Person konnte nicht ins Projekt aufgenommen werden.", http.StatusInternalServerError)
				return true
			}
			if tag.RowsAffected() > 0 {
				h.memberHistory(ctx, info.ProjectID, "", names[i], "Mitglied „"+names[i]+"“ beim Zuweisen aufgenommen", u.ID)
			}
		}
		h.forgetConstruction()
		return false
	}
	msg := "Kein Projektmitglied: " + strings.Join(names, ", ") + ". Die Anlage ist im Bau, ohne Aufnahme ins Projekt wird nicht zugewiesen."
	if may {
		msg += " Haken „ins Projekt aufnehmen“ setzen oder die Person auf der Projektseite aufnehmen."
	} else {
		msg += " Die Projektleitung kann die Person aufnehmen."
	}
	setErrHead(w, msg)
	if strings.HasPrefix(r.URL.Path, "/api/") {
		response.Error(w, http.StatusConflict, msg)
		return true
	}
	http.Error(w, msg, http.StatusConflict)
	return true
}

// constructionAssignData: Daten des Bausteins „construction-assign“.
type constructionAssignData struct {
	Members string // zuweisbare Personen (Kennungen, mit Leerzeichen getrennt)
	CanAdd  bool
	Lang    string
}

// Language: Sprache der Ausgabe (langOf).
func (d constructionAssignData) Language() string { return d.Lang }

// RecordConstructionAssignWeb: GET /records/{refType}/{id}/construction-assign – Baustein im Block
// „Personen“ eines Vorgangs an einer Anlage im Bau: wer zuweisbar ist (für die Warnung beim Auswählen) und
// der Haken „ins Projekt aufnehmen“. Ohne Bau oder ohne Sicht: leer.
func (h *Handler) RecordConstructionAssignWeb(w http.ResponseWriter, r *http.Request) {
	refType, id := chi.URLParam(r, "refType"), chi.URLParam(r, "id")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if h.db == nil || !bareUUIDRe.MatchString(id) || !h.canViewRec(r, refType, id) {
		return
	}
	ctx := r.Context()
	_, infraID, err := h.recordScopeErr(ctx, refType, id)
	if err != nil || infraID == "" {
		return
	}
	snap, err := h.constructionSnap(ctx)
	if err != nil || snap == nil {
		return
	}
	info, building := snap.Infra[strings.ToLower(infraID)]
	if !building || h.constructionSight(r).Locked(infraID) {
		return
	}
	people, err := h.memberCandidates(ctx)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("personen für die zuweisung an anlagen im bau")
		return
	}
	ids := make([]string, len(people))
	for i, p := range people {
		ids[i] = p.ID
	}
	data := constructionAssignData{strings.Join(h.constructionSeers(ctx, "infrastructure", infraID, ids), " "), h.mayManageMembers(r, info.ProjectID), h.requestLang(r)}
	h.renderFragment(w, "construction-assign", data)
}

// constructionAssigned: wer schon am Vorgang steht (zugewiesen, zuständig, verantwortlich).
func (h *Handler) constructionAssigned(ctx context.Context, kind, id string) (map[string]bool, error) {
	out := map[string]bool{}
	k, ok := archive.Kinds[kind]
	if !ok {
		return out, nil
	}
	table := k.Table
	cols := `SELECT responsible_to::text FROM ` + table + ` WHERE id = $1::uuid`
	if kind == "task" {
		cols += ` UNION SELECT user_id::text FROM task_assignees WHERE task_id = $1::uuid`
	} else {
		cols += ` UNION SELECT assigned_to::text FROM ` + table + ` WHERE id = $1::uuid`
	}
	rows, err := h.db.Query(ctx, cols, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var s *string
		if err := rows.Scan(&s); err != nil {
			return out, err
		}
		if s != nil {
			out[strings.ToLower(*s)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if assignees.Supported(kind) {
		for _, p := range h.assigneesOf(ctx, kind, id) {
			out[strings.ToLower(p.ID)] = true
		}
	}
	return out, nil
}
