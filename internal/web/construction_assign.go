package web

// Projektmodus Teil C: Zuweisen an Nicht-Mitglieder (Entwurf 4.3). Wer eine Anlage im Bau nicht sehen
// darf (weder im Projekt noch Sonderrecht), wird an ihr nicht neu zugewiesen – sonst läge der Vorgang bei
// jemandem, der ihn nicht öffnen kann. Wer Mitglieder pflegen darf, kann die Person mit derselben Anfrage
// aufnehmen (add_project_members=1). Wer schon am Vorgang steht, bleibt beim Speichern unbehelligt.
// Gilt für Eingaben von Personen; Pläne, Eskalation und Abgleich laufen wie bisher.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"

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

// constructionAssignAssetRoutes: Wege, die einen vorhandenen Vorgang an eine andere Anlage hängen können. Nur
// dort zählt neben der gespeicherten auch die mitgeschickte Anlage; überall sonst allein die gespeicherte.
var constructionAssignAssetRoutes = regexp.MustCompile(`^(?:(?:/api/v1)?/(?:tickets|faults)/` + uuidRe + `/infrastructure-web|` +
	`(?:/api/v1)?/tasks/` + uuidRe + `/edit|/maintenance/tasks/` + uuidRe + `/edit-web)$`)

// constructionPeopleRouteRe: die Wege, deren Formular den Haken „ins Projekt aufnehmen“ zeigt (neuer Rahmen).
var constructionPeopleRouteRe = regexp.MustCompile(`^/records/(?:ticket|fault|maintenance_task)/` + uuidRe + `/people$`)

// constructionPeekValues liest Abfrage und Formular, ohne sie zu verbrauchen: Der Körper wird wiederhergestellt,
// der Handler dahinter bekommt das Formular unverändert. Körperwerte stehen vor denen der Abfrage (wie FormValue).
func constructionPeekValues(r *http.Request) url.Values {
	out := url.Values{}
	add := func(v url.Values) {
		for k, list := range v {
			out[k] = append(out[k], list...)
		}
	}
	defer func() { add(r.URL.Query()) }()
	if r.PostForm != nil { // schon gelesen
		add(r.PostForm)
		return out
	}
	if r.Body == nil || r.Body == http.NoBody {
		return out
	}
	orig := r.Body
	raw, err := io.ReadAll(io.LimitReader(orig, constructionGuardMaxBody+1))
	r.Body = constructionBody{io.MultiReader(bytes.NewReader(raw), orig), orig}
	if err != nil {
		return out
	}
	ct, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch ct {
	case "application/x-www-form-urlencoded":
		if v, err := url.ParseQuery(string(raw)); err == nil || len(v) > 0 {
			add(v)
		}
	case "multipart/form-data":
		mr := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			if part.FileName() == "" {
				val, _ := io.ReadAll(io.LimitReader(part, constructionGuardMaxBody))
				out.Add(part.FormName(), string(val))
			}
			_ = part.Close()
		}
	}
	return out
}

// constructionAssignNext setzt die Zuweisungs-Prüfung vor next (aus ConstructionWriteGuard).
func (h *Handler) constructionAssignNext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hold, refused := h.constructionAssignCheck(w, r)
		if refused {
			return
		}
		if hold == nil {
			next.ServeHTTP(w, r)
			return
		}
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		status := http.StatusInternalServerError // bleibt so, wenn der Handler abbricht
		defer func() { hold.finish(status, ww.Header().Get("Location")) }()
		next.ServeHTTP(ww, r)
		if status = ww.Status(); status == 0 {
			status = http.StatusOK
		}
	})
}

// constructionAssignHold: was während des Speicherns festgehalten wird.
type constructionAssignHold struct {
	// finish gibt die Mitgliedschaften wieder frei und nimmt eine Aufnahme zurück, wenn nicht gespeichert wurde.
	finish func(status int, location string)
}

// constructionNewMember: beim Zuweisen neu aufgenommene Person.
type constructionNewMember struct{ project, id, name string }

// constructionOutsiders: die Personen aus people, die die Anlage im Bau nicht sehen, mit Namen.
func (h *Handler) constructionOutsiders(ctx context.Context, infraID string, people []string) (ids, names []string) {
	sees := map[string]bool{}
	for _, p := range h.constructionSeers(ctx, "infrastructure", infraID, people) {
		sees[p] = true
	}
	for _, p := range people {
		if sees[p] {
			continue
		}
		name, known := h.memberName(ctx, p, true)
		if !known {
			continue // keine Person, die Mitglied werden kann (Gruppe, Systembenutzer): der Weg prüft selbst
		}
		ids, names = append(ids, p), append(names, name)
	}
	return ids, names
}

// constructionAssignDenied: Fehler, wenn eine der Personen die Anlage im Bau nicht sieht (KI-Zugang).
func (h *Handler) constructionAssignDenied(ctx context.Context, infraID string, people []string) error {
	snap, err := h.constructionSnap(ctx)
	if err != nil {
		return errors.New(msgConstructionLocked)
	}
	if snap == nil || len(people) == 0 {
		return nil
	}
	infraID = strings.ToLower(infraID)
	if _, building := snap.Infra[infraID]; !building {
		return nil
	}
	if _, names := h.constructionOutsiders(ctx, infraID, people); len(names) > 0 {
		return errors.New(constructionNotMember(names) + " Die Projektleitung kann die Person auf der Projektseite aufnehmen.")
	}
	return nil
}

func constructionNotMember(names []string) string {
	return "Kein Projektmitglied: " + strings.Join(names, ", ") + ". Die Anlage ist im Bau, ohne Aufnahme ins Projekt wird nicht zugewiesen."
}

func (h *Handler) constructionAssignRefuse(w http.ResponseWriter, r *http.Request, msg string) {
	setErrHead(w, msg)
	if strings.HasPrefix(r.URL.Path, "/api/") {
		response.Error(w, http.StatusConflict, msg)
		return
	}
	http.Error(w, msg, http.StatusConflict)
}

// constructionAssignCheck: refused = beantwortet (Person ist kein Mitglied). Sonst ggf. ein Halt, der um das
// Speichern herum gilt.
func (h *Handler) constructionAssignCheck(w http.ResponseWriter, r *http.Request) (*constructionAssignHold, bool) {
	kind, id, create, ok := constructionAssignTarget(r.URL.Path)
	moves := constructionAssignAssetRoutes.MatchString(r.URL.Path)
	if h.db == nil || (!ok && !moves) {
		return nil, false
	}
	if moves && !ok { // /maintenance/tasks/{id}/edit-web
		parts := strings.Split(r.URL.Path, "/")
		kind, id = "maintenance_task", strings.ToLower(parts[len(parts)-2])
	}
	// alles aus dem Körper lesen, bevor die Anfrage kopiert wird
	in, readable := constructionRequestValues(r, constructionAssignFields, "")
	assets, readableAsset := constructionRequestValues(r, []string{"infrastructure_id"}, "")
	values := constructionPeekValues(r)
	if !readable || !readableAsset {
		return nil, false
	}
	people := in.ids
	if strings.HasPrefix(r.URL.Path, "/assignments/") {
		if who, isUser := strings.CutPrefix(strings.TrimSpace(values.Get("target")), "u:"); isUser {
			if p := constructionUUID(who); p != "" {
				people = append(people, p)
			}
		}
	}
	if len(people) == 0 && !(moves && len(assets.ids) > 0) {
		return nil, false
	}
	ctx := r.Context()
	current := ""
	if !create {
		_, stored, err := h.recordScopeErr(ctx, kind, id)
		if err != nil {
			return nil, false // unbekannter Vorgang: der Weg antwortet selbst
		}
		current = strings.ToLower(stored)
	}
	var candidates []string
	if current != "" {
		candidates = append(candidates, current)
	}
	if create || moves {
		candidates = append(candidates, assets.ids...)
	}
	snap, err := h.constructionSnap(ctx)
	if err != nil || snap == nil {
		return nil, false // das Schreibnetz und die Rechteprüfung sperren selbst
	}
	var building []string
	for _, c := range candidates {
		if _, ok := snap.Infra[c]; ok && !slices.Contains(building, c) {
			building = append(building, c)
		}
	}
	if len(building) == 0 {
		return nil, false
	}
	// Namen und Projekt nur an Personen, die die Anlage selbst sehen; alle anderen weisen die übrigen Sperren ab.
	u := getUser(r)
	req := r
	if u.ID == "" {
		uid, _ := h.requestCredentials(r)
		if uid == "" || h.users == nil {
			return nil, false
		}
		if u, err = h.users.GetByID(ctx, uid); err != nil || u == nil {
			return nil, false
		}
		req = r.WithContext(context.WithValue(ctx, "user", u)) //nolint:staticcheck // Schlüssel wie getUser
		ctx = req.Context()
	}
	var already map[string]bool
	if !create {
		if already, err = h.constructionAssigned(ctx, kind, id); err != nil {
			componentLog("rechte").Error().Err(err).Msg("anlage im bau: bisherige zuständige lesen")
			already = nil
		}
	}
	type check struct {
		infra, project string
		fresh          []string
	}
	var checks []check
	var add []constructionNewMember
	var names []string
	may := true
	for _, asset := range building {
		if h.constructionSightFor(ctx, u.ID, string(u.Role)).Locked(asset) {
			return nil, false
		}
		who := people
		if len(who) == 0 { // nur umgehängt: die schon Zuständigen müssen die neue Anlage sehen
			if asset == current {
				continue
			}
			for p := range already {
				who = append(who, p)
			}
			slices.Sort(who)
		}
		var fresh []string
		for _, p := range who {
			if asset != current || !already[p] {
				fresh = append(fresh, p)
			}
		}
		if len(fresh) == 0 {
			continue
		}
		c := check{asset, snap.Infra[asset].ProjectID, fresh}
		checks = append(checks, c)
		ids, ns := h.constructionOutsiders(ctx, asset, fresh)
		if len(ids) == 0 {
			continue
		}
		may = may && h.mayManageMembers(req, c.project)
		names = append(names, ns...)
		for i, p := range ids {
			add = append(add, constructionNewMember{c.project, p, ns[i]})
		}
	}
	if len(checks) == 0 {
		return nil, false
	}
	wanted := r.Header.Get("X-PDH-Add-Members") == "1" || values.Get("add_project_members") == "1"
	if len(add) > 0 && !(may && wanted) {
		msg := constructionNotMember(names)
		switch {
		case !may:
			msg += " Die Projektleitung kann die Person aufnehmen."
		case constructionPeopleRouteRe.MatchString(r.URL.Path) && h.newFrameFor(req):
			msg += " Haken „ins Projekt aufnehmen“ setzen oder die Person auf der Projektseite aufnehmen."
		default:
			msg += " Die Person auf der Projektseite ins Projekt aufnehmen."
		}
		h.constructionAssignRefuse(w, req, msg)
		return nil, true
	}
	bg := context.WithoutCancel(ctx)
	var added []constructionNewMember
	var tx pgx.Tx
	undo := func(list []constructionNewMember) {
		for _, m := range list {
			if _, err := h.db.Exec(bg, `DELETE FROM project_members WHERE project_id = $1::uuid AND user_id = $2::uuid`, m.project, m.id); err != nil {
				componentLog("projekte").Error().Err(err).Str("projekt", m.project).Msg("aufnahme beim zuweisen zurücknehmen")
			}
		}
		h.forgetConstruction()
	}
	release := func() {
		if tx != nil {
			_ = tx.Rollback(bg)
			tx = nil
		}
	}
	fail := func(err error) (*constructionAssignHold, bool) {
		release()
		undo(added)
		componentLog("projekte").Error().Err(err).Msg("anlage im bau: mitglieder beim zuweisen")
		msg := "Die Projektmitglieder konnten nicht geprüft werden."
		setErrHead(w, msg)
		http.Error(w, msg, http.StatusInternalServerError)
		return nil, true
	}
	for _, m := range add {
		tag, err := h.db.Exec(ctx, `INSERT INTO project_members (project_id, user_id, added_by) VALUES ($1::uuid, $2::uuid, $3::uuid)
			ON CONFLICT (project_id, user_id) DO NOTHING`, m.project, m.id, u.ID)
		if err != nil {
			return fail(err)
		}
		if tag.RowsAffected() > 0 {
			added = append(added, m)
		}
	}
	// Bis zum Speichern kann niemand die Mitgliedschaften entfernen; danach noch einmal prüfen.
	if tx, err = h.db.Begin(bg); err != nil {
		tx = nil
		return fail(err)
	}
	for _, c := range checks {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM project_members WHERE project_id = $1::uuid AND user_id = ANY($2::uuid[]) FOR SHARE`, c.project, c.fresh); err != nil {
			return fail(err)
		}
	}
	h.forgetConstruction()
	for _, c := range checks {
		if ids, ns := h.constructionOutsiders(ctx, c.infra, c.fresh); len(ids) > 0 {
			release()
			undo(added)
			h.constructionAssignRefuse(w, req, constructionNotMember(ns)+" Die Projektmitglieder haben sich gerade geändert.")
			return nil, true
		}
	}
	return &constructionAssignHold{finish: func(status int, location string) {
		release()
		if len(added) == 0 {
			return
		}
		saved := status < 400 && !strings.Contains(location, "err=")
		now := map[string]bool{}
		if saved && !create { // am vorhandenen Vorgang zählt, was jetzt wirklich dort steht
			var err error
			if now, err = h.constructionAssigned(bg, kind, id); err != nil {
				componentLog("rechte").Error().Err(err).Msg("anlage im bau: zuständige nach dem speichern lesen")
			}
		}
		var drop []constructionNewMember
		for _, m := range added {
			if !saved || (!create && !now[m.id]) {
				drop = append(drop, m)
				continue
			}
			h.memberHistory(bg, m.project, "", m.name, "Mitglied „"+m.name+"“ beim Zuweisen aufgenommen", u.ID)
		}
		undo(drop)
	}}, false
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
