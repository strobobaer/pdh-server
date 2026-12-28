package web

// Projektmodus Teil C: Zuweisen an Nicht-Mitglieder (Entwurf 4.3). Wer eine Anlage im Bau nicht sehen
// darf (weder im Projekt noch Sonderrecht), wird an ihr nicht neu zugewiesen – sonst läge der Vorgang bei
// jemandem, der ihn nicht öffnen kann. Beim Zuweisen wird niemand ins Projekt aufgenommen (das ließe sich
// nicht in derselben Transaktion wie die Zuweisung schreiben), das geschieht auf der Projektseite.
// Wer schon am Vorgang steht, bleibt beim Speichern unbehelligt. Gilt für Eingaben von Personen; Pläne,
// Eskalation und Abgleich laufen wie bisher.

import (
	"bytes"
	"context"
	"encoding/json"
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
	{path: regexp.MustCompile(`^/setup/(` + uuidRe + `)/people-web$`), kind: setupRef},
	{path: regexp.MustCompile(`^(?:/api/v1)?/tickets/(` + uuidRe + `)(?:/.*)?$`), kind: "ticket"},
	{path: regexp.MustCompile(`^(?:/api/v1)?/faults/(` + uuidRe + `)(?:/.*)?$`), kind: "fault"},
	{path: regexp.MustCompile(`^(?:/api/v1)?/tasks/(` + uuidRe + `)(?:/.*)?$`), kind: "task"},
	{path: regexp.MustCompile(`^(?:/api/v1/maintenance/tasks|/maintenance|/planner/maintenance)/(` + uuidRe + `)(?:/.*)?$`), kind: "maintenance_task"},
	// geplante Wartungstermine: im Planer und unter Wartung besetzen
	{path: regexp.MustCompile(`^/planner/maintenance-visits/(` + uuidRe + `)$`), kind: constructionVisitKind},
	{path: regexp.MustCompile(`^/maintenance/visits/(` + uuidRe + `)/staff$`), kind: constructionVisitKind},
	{path: regexp.MustCompile(`^(?:/api/v1)?/(?:tickets|faults|tasks|maintenance/tasks)/?$`), create: true},
}

// constructionVisitKind: geplanter Wartungstermin – noch kein Vorgang, Anlage über den Plan.
const constructionVisitKind = "maintenance_visit"

// constructionVisit: Anlage und bisher eingeteilte Personen eines geplanten Wartungstermins.
func (h *Handler) constructionVisit(ctx context.Context, id string) (infraID string, people []string, err error) {
	if err = h.db.QueryRow(ctx, `SELECT COALESCE(p.infrastructure_id::text, '')
		FROM maintenance_visits v JOIN maintenance_plans p ON p.id = v.plan_id WHERE v.id = $1::uuid`, id).Scan(&infraID); err != nil {
		return "", nil, err
	}
	people, err = assignees.List(ctx, h.db, assignees.Visit, id)
	return strings.ToLower(infraID), people, err
}

// constructionDegraded: Im Rückfallstand nach einem Ladefehler kann eine Anlage im Bau fehlen – dann
// entscheidet die Datenbank; ist eine der Anlagen im Bau oder lässt sich das nicht lesen, wird nicht zugewiesen.
func (h *Handler) constructionDegraded(ctx context.Context, snap *constructionSnapshot, infraIDs []string) error {
	if !snap.Degraded || len(infraIDs) == 0 {
		return nil
	}
	var building bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure_construction WHERE infrastructure_id = ANY($1::uuid[]))`,
		infraIDs).Scan(&building)
	if err != nil || building {
		return errors.New(msgConstructionLocked)
	}
	return nil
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

// constructionTaskEditRe: der einzige umhängende Weg, der zugleich die Zuständigenliste ersetzen kann.
var constructionTaskEditRe = regexp.MustCompile(`^(?:/api/v1)?/tasks/` + uuidRe + `/edit$`)

// constructionPeekBody liest den Körper bis zur Grenze und stellt ihn wieder her.
func constructionPeekBody(r *http.Request) []byte {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	orig := r.Body
	raw, err := io.ReadAll(io.LimitReader(orig, constructionGuardMaxBody+1))
	r.Body = constructionBody{io.MultiReader(bytes.NewReader(raw), orig), orig}
	if err != nil {
		return nil
	}
	return raw
}

// constructionReplacesList: ersetzt das Bearbeiten der Aufgabe die Zuständigenliste (wie tasks.Handler.Update)?
func constructionReplacesList(r *http.Request) bool {
	var in struct {
		IDs       []string `json:"assigned_to_ids"`
		Assignees []string `json:"assignees"`
	}
	if err := json.NewDecoder(bytes.NewReader(constructionPeekBody(r))).Decode(&in); err != nil {
		return false
	}
	return in.IDs != nil || in.Assignees != nil
}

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
	raw := constructionPeekBody(r)
	if raw == nil {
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
		release, refused := h.constructionAssignCheck(w, r)
		if refused {
			return
		}
		if release != nil {
			defer release() // bis hierher kann niemand die geprüften Mitgliedschaften entfernen
		}
		next.ServeHTTP(w, r)
	})
}

// constructionNeed: Personen, die die Anlage im Bau nur als aufgenommenes Mitglied (project_members) sehen
// dürften – alle anderen Wege (Sonderrecht, Projektleitung, Zuständige, Gruppe) sind schon ausgeschieden.
type constructionNeed struct {
	project    string
	ids, names []string
}

// constructionNeedFor liest alles, was die Prüfung außer den Mitgliedschaften braucht – vor der
// Schreibtransaktion, damit währenddessen keine weitere Verbindung nötig ist.
func (h *Handler) constructionNeedFor(ctx context.Context, infraID string, people []string) (need constructionNeed, err error) {
	snap, err := h.constructionSnap(ctx)
	if err != nil || snap == nil || len(people) == 0 {
		return need, err
	}
	if id := constructionUUID(infraID); id != "" {
		if err := h.constructionDegraded(ctx, snap, []string{id}); err != nil {
			return need, err
		}
	}
	info, building := snap.Infra[strings.ToLower(infraID)]
	if !building {
		return need, nil
	}
	if snap.Degraded {
		return need, errors.New(msgConstructionLocked)
	}
	need.project = info.ProjectID
	rows, err := h.db.Query(ctx, `SELECT responsible_to::text FROM projects WHERE id = $1::uuid AND responsible_to IS NOT NULL
		UNION SELECT assigned_to::text FROM projects WHERE id = $1::uuid AND assigned_to IS NOT NULL
		UNION SELECT user_id::text FROM record_assignees WHERE ref_type = 'project' AND ref_id = $1::uuid
		UNION SELECT created_by::text FROM projects WHERE id = $1::uuid AND created_by IS NOT NULL
		UNION SELECT gm.user_id::text FROM projects p JOIN user_group_members gm ON gm.group_id = p.assigned_group_id WHERE p.id = $1::uuid`,
		info.ProjectID)
	if err != nil {
		return need, err
	}
	direct, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return need, err
	}
	for _, p := range people {
		p = strings.ToLower(p)
		name, known := h.memberName(ctx, p, true)
		if !known || slices.Contains(direct, p) {
			continue // keine Person, die Mitglied werden kann (der Weg prüft selbst), oder ohnehin beteiligt
		}
		role, err := h.roleOf(ctx, p)
		if err != nil {
			return need, err
		}
		may := constructionMayFor(p, func(perm string, depts []string) bool {
			return h.rbac != nil && h.rbac.HasPermissionInDepartment(p, role, perm, depts)
		})
		if !may(permConstruction, info.DeptID) {
			need.ids, need.names = append(need.ids, p), append(need.names, name)
		}
	}
	return need, nil
}

// constructionAfterLock: Haltepunkt für Tests.
var constructionAfterLock = func() {}

// outsiders sperrt in tx die Mitgliedschaften und nennt, wer keine gesperrte hat. Nur was gesperrt ist, zählt:
// Wer erst danach aufgenommen wird, gilt nicht als Mitglied – diese Zeile ließe sich wieder entfernen.
func (n constructionNeed) outsiders(ctx context.Context, tx pgx.Tx) ([]string, error) {
	if len(n.ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT user_id::text FROM project_members WHERE project_id = $1::uuid AND user_id = ANY($2::uuid[]) FOR SHARE`,
		n.project, n.ids)
	if err != nil {
		return nil, err
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	constructionAfterLock()
	var names []string
	for i, p := range n.ids {
		if !slices.Contains(locked, p) {
			names = append(names, n.names[i])
		}
	}
	return names, nil
}

// denied: outsiders als Fehler für den KI-Zugang.
func (n constructionNeed) denied(ctx context.Context, tx pgx.Tx) error {
	names, err := n.outsiders(ctx, tx)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("anlage im bau: mitglieder beim zuweisen")
		return errors.New(msgConstructionLocked)
	}
	if len(names) > 0 {
		return errors.New(constructionNotMember(names))
	}
	return nil
}

// constructionAssignDenied: Fehler, wenn eine der Personen die Anlage im Bau nicht sieht; die Mitgliedschaften
// bleiben bis zum Ende von tx festgehalten.
func (h *Handler) constructionAssignDenied(ctx context.Context, tx pgx.Tx, infraID string, people []string) error {
	need, err := h.constructionNeedFor(ctx, infraID, people)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("anlage im bau: mitglieder beim zuweisen")
		return errors.New(msgConstructionLocked)
	}
	return need.denied(ctx, tx)
}

func constructionNotMember(names []string) string {
	return "Kein Projektmitglied: " + strings.Join(names, ", ") + ". Die Anlage ist im Bau, ohne Aufnahme ins Projekt wird nicht zugewiesen. " +
		"Die Projektleitung kann die Person auf der Projektseite aufnehmen."
}

func (h *Handler) constructionAssignRefuse(w http.ResponseWriter, r *http.Request, msg string) {
	setErrHead(w, msg)
	if strings.HasPrefix(r.URL.Path, "/api/") {
		response.Error(w, http.StatusConflict, msg)
		return
	}
	http.Error(w, msg, http.StatusConflict)
}

// constructionAssignCheck: refused = beantwortet (Person ist kein Mitglied). Sonst ggf. release: gibt die
// Sperre der Mitgliedschaften nach dem Speichern wieder frei.
func (h *Handler) constructionAssignCheck(w http.ResponseWriter, r *http.Request) (release func(), refused bool) {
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
	unreadable := func(err error) (func(), bool) {
		componentLog("projekte").Error().Err(err).Msg("anlage im bau: zuweisung prüfen")
		msg := "Die Projektmitglieder konnten nicht geprüft werden."
		setErrHead(w, msg)
		http.Error(w, msg, http.StatusInternalServerError)
		return nil, true
	}
	current := ""
	var visitPeople []string
	if !create && kind == constructionVisitKind {
		var err error
		if current, visitPeople, err = h.constructionVisit(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return nil, false // unbekannter Termin: der Weg antwortet selbst
		} else if err != nil {
			return unreadable(err) // ein Lesefehler überspringt die Prüfung nicht
		}
	} else if !create {
		_, stored, err := h.recordScopeErr(ctx, kind, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false // unbekannter Vorgang: der Weg antwortet selbst
		} else if err != nil {
			return unreadable(err)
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
	// vor dem Rücksprung „nicht im Bau“: der Rückfallstand kann die Anlage nicht kennen
	var known []string
	for _, c := range candidates {
		if id := constructionUUID(c); id != "" {
			known = append(known, id)
		}
	}
	if err := h.constructionDegraded(ctx, snap, known); err != nil {
		h.constructionAssignRefuse(w, r, err.Error())
		return nil, true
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
	// Namen nur an Personen, die die Anlage selbst sehen; alle anderen weisen die übrigen Sperren ab.
	u := getUser(r)
	if u.ID == "" {
		uid, _ := h.requestCredentials(r)
		if uid == "" || h.users == nil {
			return nil, false
		}
		if u, err = h.loadPerson(ctx, uid); err != nil || u == nil {
			return nil, false
		}
		ctx = context.WithValue(ctx, "user", u) //nolint:staticcheck // Schlüssel wie getUser
	}
	// already: wer jetzt am Vorgang steht; kept: wer beim Umhängen nach dem Speichern sicher noch dort steht
	already, kept := map[string]bool{}, map[string]bool{}
	if kind == constructionVisitKind {
		for _, p := range visitPeople {
			already[p], kept[p] = true, true
		}
	} else if !create {
		team, resp, err := h.constructionHeld(ctx, kind, id)
		if err != nil {
			return unreadable(err)
		}
		replaced := constructionTaskEditRe.MatchString(r.URL.Path) && constructionReplacesList(r)
		for p := range team {
			already[p] = true
			if !replaced {
				kept[p] = true
			}
		}
		if resp != "" {
			already[resp], kept[resp] = true, true
		}
	}
	type check struct {
		infra string
		fresh []string
	}
	var checks []check
	for _, asset := range building {
		if h.constructionSightFor(ctx, u.ID, string(u.Role)).Locked(asset) {
			return nil, false
		}
		who := slices.Clone(people)
		if asset != current { // umgehängt: auch die unveränderten Zuweisungen müssen die neue Anlage sehen
			for p := range kept {
				if !slices.Contains(who, p) {
					who = append(who, p)
				}
			}
			slices.Sort(who)
		}
		var fresh []string
		for _, p := range who {
			if asset != current || !already[p] {
				fresh = append(fresh, p)
			}
		}
		if len(fresh) > 0 {
			checks = append(checks, check{asset, fresh})
		}
	}
	if len(checks) == 0 {
		return nil, false
	}
	var needs []constructionNeed
	for _, c := range checks {
		n, err := h.constructionNeedFor(ctx, c.infra, c.fresh)
		if err != nil {
			return unreadable(err)
		}
		if len(n.ids) > 0 {
			needs = append(needs, n)
		}
	}
	if len(needs) == 0 {
		return nil, false
	}
	bg := context.WithoutCancel(ctx)
	tx, err := h.db.Begin(bg)
	if err != nil {
		return unreadable(err)
	}
	release = func() { _ = tx.Rollback(bg) }
	var names []string
	for _, n := range needs {
		ns, err := n.outsiders(ctx, tx)
		if err != nil {
			release()
			return unreadable(err)
		}
		names = append(names, ns...)
	}
	if len(names) > 0 {
		release()
		h.constructionAssignRefuse(w, r, constructionNotMember(names))
		return nil, true
	}
	return release, false
}

// constructionAssignData: Daten des Bausteins „construction-assign“.
type constructionAssignData struct {
	Members string // zuweisbare Personen (Kennungen, mit Leerzeichen getrennt)
	Lang    string
}

// Language: Sprache der Ausgabe (langOf).
func (d constructionAssignData) Language() string { return d.Lang }

// RecordConstructionAssignWeb: GET /records/{refType}/{id}/construction-assign – Baustein im Block
// „Personen“ eines Vorgangs an einer Anlage im Bau: wer zuweisbar ist (für die Warnung beim Auswählen).
// Ohne Bau oder ohne Sicht: leer.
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
	if _, building := snap.Infra[strings.ToLower(infraID)]; !building || h.constructionSight(r).Locked(infraID) {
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
	data := constructionAssignData{strings.Join(h.constructionSeers(ctx, "infrastructure", infraID, ids), " "), h.requestLang(r)}
	h.renderFragment(w, "construction-assign", data)
}

// constructionHeld: wer schon am Vorgang steht – Zuweisung/Zuständige (team) und verantwortliche Person.
func (h *Handler) constructionHeld(ctx context.Context, kind, id string) (team map[string]bool, responsible string, err error) {
	team = map[string]bool{}
	k, ok := archive.Kinds[kind]
	if !ok {
		return team, "", nil
	}
	var resp, assigned *string
	cols := `responsible_to::text, assigned_to::text`
	if kind == "task" {
		cols = `responsible_to::text, NULL::text`
	}
	err = h.db.QueryRow(ctx, `SELECT `+cols+` FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&resp, &assigned)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return team, "", err
	}
	if resp != nil {
		responsible = strings.ToLower(*resp)
	}
	if assigned != nil {
		team[strings.ToLower(*assigned)] = true
	}
	if kind == "task" {
		rows, err := h.db.Query(ctx, `SELECT user_id::text FROM task_assignees WHERE task_id = $1::uuid`, id)
		if err != nil {
			return team, "", err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return team, "", err
			}
			team[strings.ToLower(p)] = true
		}
		if err := rows.Err(); err != nil {
			return team, "", err
		}
	}
	if assignees.Supported(kind) {
		for _, p := range h.assigneesOf(ctx, kind, id) {
			team[strings.ToLower(p.ID)] = true
		}
	}
	return team, responsible, nil
}
