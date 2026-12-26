package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
	"pdh/pkg/database"
)

// Projektmodus schalten (Projektmodus B1, Aufgabe 10; Migration 259): Eine Anlage bekommt ein
// Projekt als Kennzeichen („im Bau“) – mit Vorschau, was dann nur noch die Personen des Projekts
// sehen, und mit Beenden. Mit PDH_CONSTRUCTION_PREVIEW=0
// (Handler.constructionSwitch aus) antworten alle Wege mit 404, Karte und Haken fehlen.
//
// Recht: Sonderrecht „Anlagen im Bau“ an der Anlage (hasPermRec, in ihrer Abteilung); dazu das
// Projekt ansehen dürfen bzw. für ein neues Projekt „Projekte bearbeiten“ (mayCreateProject).
// Verschachteln lehnt der Auslöser der Datenbank ab (pdh_infra_construction_check); seine Meldung
// erscheint unverändert (database.Refusal).

// constructionPreview: was beim Einschalten an der Anlage samt Unteranlagen hängt.
type constructionPreview struct {
	Open, Obligations, Values int          // offene Vorgänge, Prüfpflichten, Import-Zuordnungen
	Outsiders                 []UserOption // Beteiligte offener Vorgänge, die nicht im Projekt sind (Haken add_member)
}

// constructionProjectOption: Projekt zur Auswahl beim Einschalten.
type constructionProjectOption struct{ ID, Name string }

// constructionCard: Karte „Projektmodus“ im Reiter Stammdaten der Anlage.
type constructionCard struct {
	Show, CanSwitch    bool // Schalter an und Sonderrecht an der Anlage
	On                 bool // die Anlage trägt selbst das Kennzeichen
	Inherited          bool // sie liegt unter einer Anlage im Bau
	InfraID, Err       string
	RootID, RootPath   string
	ProjectID, Project string
	Since              string
	Projects           []constructionProjectOption
	CanCreateProject   bool
}

const (
	msgConstructionNoRight  = "Keine Berechtigung: Den Projektmodus schaltet nur, wer das Sonderrecht „Anlagen im Bau“ an der Anlage hat."
	msgConstructionProject  = "Bitte ein Projekt wählen oder einen Namen für ein neues Projekt angeben."
	msgConstructionNoProj   = "Dieses Projekt gibt es nicht oder du darfst es nicht sehen."
	msgConstructionNewProj  = "Keine Berechtigung, ein neues Projekt anzulegen."
	msgConstructionNotOn    = "Diese Anlage ist nicht im Bau – beendet wird an der Anlage, an der der Projektmodus eingeschaltet ist."
	msgConstructionAlready  = "Die Anlage ist schon im Bau – erst den Projektmodus beenden."
	msgConstructionJoin     = "Dieses Projekt hat schon Anlagen im Bau – eine weitere dazuschalten dürfen nur die Projektleitung und wer das Sonderrecht „Anlagen im Bau“ an diesen Anlagen hat."
	msgConstructionActor    = "Du kannst den Projektmodus nicht einschalten, weil dein Benutzer nicht als Projektmitglied aufgenommen werden kann."
	msgConstructionOutsider = "Diese Person kann hier nicht aufgenommen werden – bitte die Vorschau neu laden."
)

// errConstructionUser: fachliche Ablehnung beim Schalten (Text für die Anzeige).
type errConstructionUser struct{ msg string }

func (e *errConstructionUser) Error() string { return e.msg }

// constructionSubtree: die Anlage $1 samt allen Unteranlagen (CTE „sub“).
const constructionSubtree = `WITH RECURSIVE sub AS (
	SELECT id FROM infrastructure WHERE id = $1::uuid
	UNION ALL SELECT c.id FROM infrastructure c JOIN sub ON c.parent_id = sub.id)`

// constructionOpenCond: offene, nicht archivierte Vorgänge der Art an einer Anlage des Teilbaums.
func constructionOpenCond(kind string) string {
	return `archived_at IS NULL AND NOT (` + archive.Kinds[kind].DoneCond + `) AND infrastructure_id IN (SELECT id FROM sub)`
}

// constructionPreviewSQL: Zahlen der Vorschau ($1 = Anlage).
func constructionPreviewSQL() string {
	var open []string
	for _, k := range []string{"fault", "ticket", "task", "maintenance_task", "setup"} {
		open = append(open, `(SELECT count(*) FROM `+archive.Kinds[k].Table+` WHERE `+constructionOpenCond(k)+`)`)
	}
	return constructionSubtree + `
	SELECT ` + strings.Join(open, " + ") + `,
	       (SELECT count(*) FROM infra_obligations WHERE status <> 'superseded' AND infrastructure_id IN (SELECT id FROM sub)),
	       (SELECT count(*) FROM import_mappings WHERE infrastructure_id IN (SELECT id FROM sub))`
}

// constructionOutsidersSQL: Beteiligte offener Vorgänge im Teilbaum ($1), die nicht zu den Personen
// des Projekts ($2, leer = neues Projekt) gehören und nicht die einschaltende Person ($3) sind.
func constructionOutsidersSQL() string {
	var src []string
	for _, k := range []string{"fault", "ticket", "maintenance_task", "setup"} {
		t := archive.Kinds[k].Table
		src = append(src, `SELECT assigned_to AS uid FROM `+t+` WHERE `+constructionOpenCond(k),
			`SELECT responsible_to FROM `+t+` WHERE `+constructionOpenCond(k))
	}
	// Beteiligte über die zugewiesene Gruppe (Rüstzeiten haben keine)
	for _, k := range []string{"fault", "ticket", "maintenance_task", "task"} {
		src = append(src, `SELECT gm.user_id FROM user_group_members gm WHERE gm.group_id IN (SELECT assigned_group_id FROM `+
			archive.Kinds[k].Table+` WHERE assigned_group_id IS NOT NULL AND `+constructionOpenCond(k)+`)`)
	}
	src = append(src, `SELECT responsible_to FROM tasks WHERE `+constructionOpenCond("task"),
		`SELECT ta.user_id FROM task_assignees ta JOIN tasks ON tasks.id = ta.task_id WHERE `+constructionOpenCond("task"))
	return constructionSubtree + `, people AS (` + strings.Join(src, " UNION ") + `)
	SELECT u.id::text, COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), u.username)
	  FROM people p JOIN users u ON u.id = p.uid
	 WHERE u.active AND NOT u.is_bot AND NOT u.is_system_user AND u.id::text <> $3
	   AND NOT EXISTS (SELECT 1 FROM project_people pp WHERE pp.project_id = NULLIF($2, '')::uuid AND pp.user_id = u.id)
	 ORDER BY 2, 1`
}

// constructionPreviewFor: Vorschau für die Anlage infraID mit dem Projekt projectID ("" = neu).
func (h *Handler) constructionPreviewFor(ctx context.Context, infraID, projectID, uid string) (constructionPreview, error) {
	var p constructionPreview
	if err := h.db.QueryRow(ctx, constructionPreviewSQL(), infraID).Scan(&p.Open, &p.Obligations, &p.Values); err != nil {
		return p, err
	}
	rows, err := h.db.Query(ctx, constructionOutsidersSQL(), infraID, projectID, uid)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var o UserOption
		if err := rows.Scan(&o.ID, &o.Name); err != nil {
			return p, err
		}
		p.Outsiders = append(p.Outsiders, o)
	}
	return p, rows.Err()
}

// constructionMayIn: Sonderrecht an der Anlage id; "" = oberste Ebene, dann nur mit dem Recht überall.
func (h *Handler) constructionMayIn(r *http.Request, id string) bool {
	if h.rbac == nil {
		return false
	}
	if id == "" {
		u := getUser(r)
		if u == nil {
			return false
		}
		all, _ := h.rbac.Scope(u.ID, string(u.Role), permConstruction)
		return all
	}
	return h.hasPermRec(r, permConstruction, "infrastructure", id)
}

// constructionGate: Schalter, Kennung und Sonderrecht. false → schon beantwortet.
func (h *Handler) constructionGate(w http.ResponseWriter, r *http.Request, id string, write bool) bool {
	if !h.constructionSwitch {
		http.NotFound(w, r)
		return false
	}
	if write {
		if h.mirrorGate(w, r) {
			return false
		}
		if h.Mirror().On {
			h.mirrorRefuse(w, r)
			return false
		}
	}
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return false
	}
	if !h.constructionMayIn(r, id) {
		setErrHead(w, msgConstructionNoRight)
		http.Error(w, msgConstructionNoRight, http.StatusForbidden)
		return false
	}
	return true
}

// constructionJoinOK: Hat das Projekt schon Anlagen im Bau, darf nur Projektleitung oder Sonderrecht
// dort (mayManageMembers) eine weitere dazuschalten – sonst würde sich jemand über das Einschalten
// selbst als Mitglied einschreiben. Projekte ohne Bau: frei. Jeder Fehler: nein.
func (h *Handler) constructionJoinOK(ctx context.Context, r *http.Request, q rowQuerier, projectID string) bool {
	var has bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE construction_project_id = $1::uuid)`, projectID).Scan(&has); err != nil {
		return false
	}
	return !has || (r != nil && h.mayManageMembers(r, projectID))
}

// constructionProjectOpen: das Projekt gibt es und es ist nicht abgeschlossen (wie die Auswahlliste,
// constructionProjects – auch eine von Hand gesetzte Kennung darf kein abgeschlossenes wählen).
func (h *Handler) constructionProjectOpen(ctx context.Context, projectID string) bool {
	var ok bool
	return h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid AND status <> 'completed')`, projectID).Scan(&ok) == nil && ok
}

// constructionProjectArg: gewähltes Projekt (sichtbar) oder Name eines neuen (mayCreateProject).
func (h *Handler) constructionProjectArg(r *http.Request) (projectID, newName string, status int, msg string) {
	projectID = strings.TrimSpace(r.FormValue("project_id"))
	newName = strings.TrimSpace(r.FormValue("new_project_name"))
	switch {
	case projectID != "":
		if !bareUUIDRe.MatchString(projectID) || !h.canViewRec(r, "project", projectID) {
			return "", "", http.StatusForbidden, msgConstructionNoProj
		}
		if !h.constructionProjectOpen(r.Context(), projectID) {
			return "", "", http.StatusForbidden, msgConstructionNoProj
		}
		if !h.constructionJoinOK(r.Context(), r, h.db, projectID) {
			return "", "", http.StatusForbidden, msgConstructionJoin
		}
		return projectID, "", 0, ""
	case newName != "":
		if !h.mayCreateProject(r) {
			return "", "", http.StatusForbidden, msgConstructionNewProj
		}
		if utf8.RuneCountInString(newName) > 255 {
			return "", "", http.StatusBadRequest, "Der Projektname darf höchstens 255 Zeichen lang sein."
		}
		return "", newName, 0, ""
	}
	return "", "", http.StatusBadRequest, msgConstructionProject
}

// InfraConstructionPreviewWeb: GET /infrastructure/{id}/construction/preview?project_id= – Fragment
// mit den Zahlen und den Haken „aufnehmen“ für Beteiligte außerhalb des Projekts.
func (h *Handler) InfraConstructionPreviewWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.constructionGate(w, r, id, false) {
		return
	}
	projectID, _, status, msg := h.constructionProjectArg(r)
	if status != 0 {
		setErrHead(w, msg)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w, `<p class="rec-sub" role="alert">%s</p>`, esc(msg))
		return
	}
	u := getUser(r)
	p, err := h.constructionPreviewFor(r.Context(), id, projectID, u.ID)
	if err != nil {
		setErrHead(w, database.UserError(err).Error())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, `<p class="rec-sub" role="alert">%s</p>`, esc(database.UserError(err).Error()))
		return
	}
	h.renderFragment(w, "construction-preview", p)
}

// InfraConstructionOnWeb: POST /infrastructure/{id}/construction – Projektmodus einschalten.
func (h *Handler) InfraConstructionOnWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_ = r.ParseForm()
	if !h.constructionGate(w, r, id, true) {
		return
	}
	back := "/infrastructure/" + id + "?tab=master"
	projectID, newName, status, msg := h.constructionProjectArg(r)
	if status == http.StatusForbidden {
		setErrHead(w, msg)
		http.Error(w, msg, status)
		return
	} else if status != 0 {
		infraRedirect(w, r, back, "", errors.New(msg))
		return
	}
	u := getUser(r)
	ctx := r.Context()
	// aufnehmen nur, wen die Vorschau anbietet (Beteiligte offener Vorgänge außerhalb des Projekts)
	add := r.Form["add_member"]
	if len(add) > 0 {
		p, err := h.constructionPreviewFor(ctx, id, projectID, u.ID)
		if err != nil {
			infraRedirect(w, r, back, "", err)
			return
		}
		offered := map[string]bool{}
		for _, o := range p.Outsiders {
			offered[strings.ToLower(o.ID)] = true
		}
		for _, a := range add {
			if !offered[strings.ToLower(strings.TrimSpace(a))] {
				infraRedirect(w, r, back, "", errors.New(msgConstructionOutsider))
				return
			}
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if newName != "" {
		if err := tx.QueryRow(ctx, `INSERT INTO projects (id, name, created_by) VALUES (pdh_uuid_v7(), $1, $2::uuid) RETURNING id::text`, newName, u.ID).Scan(&projectID); err != nil {
			infraRedirect(w, r, back, "", err)
			return
		}
		if err := historyTx(ctx, tx, "project", projectID, "create", "", "", newName, "Projekt beim Einschalten des Projektmodus angelegt", u.ID); err != nil {
			infraRedirect(w, r, back, "", err)
			return
		}
	}
	if err := h.setConstruction(ctx, tx, r, id, projectID, u.ID, add); err != nil {
		infraRedirect(w, r, back, "", constructionUserErr(err))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	h.forgetConstruction()
	infraRedirect(w, r, back, "Projektmodus eingeschaltet – die Anlage und alle Unteranlagen sehen jetzt nur noch die Personen des Projekts.", nil)
}

// lockConstruction: Sperre für alle Änderungen, die Kennzeichen „im Bau“ setzen oder Anlagen
// umhängen (bis zum Ende der Transaktion; dieselbe nimmt der Auslöser, Migration 260). Als Erstes in
// der Transaktion nehmen, vor Sperren auf Zeilen – so bleibt die Reihenfolge überall gleich.
func lockConstruction(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh_infra_construction'))`)
	return err
}

// lockConstructionShared: für Schreibwege, die eine Anlage im Bau nicht treffen dürfen. Solange sie läuft, wird kein
// Kennzeichen gesetzt und nichts umgehängt; untereinander sperren sie sich nicht. Reihenfolge wie lockConstruction.
func lockConstructionShared(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtext('pdh_infra_construction'))`)
	return err
}

// holdConstruction nimmt dieselbe Sperre wie lockConstruction, aber für längere Abläufe ohne eigene
// Transaktion (Prüfung und Schreiben der Leitung eines Projekts, Projektmodus B1 C3): als
// Sitzungssperre auf einer eigenen Verbindung. release gibt sie frei; scheitert das, wird die
// Verbindung geschlossen (die Sperre fällt mit der Sitzung). Ohne Datenbank: nichts zu halten.
func (h *Handler) holdConstruction(ctx context.Context) (func(), error) {
	if h.db == nil {
		return func() {}, nil
	}
	// Ein Halter je Prozess: Wartende liegen hier, nicht auf einer Pool-Verbindung. Sonst belegten
	// gleichzeitige Änderungen alle Verbindungen mit dem Warten auf die Sperre, und der Inhaber fände
	// für Prüfung und Schreiben keine freie – eine Verklemmung.
	select {
	case constructionHold <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		<-constructionHold
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('pdh_infra_construction'))`); err != nil {
		_ = conn.Conn().Close(context.Background()) // unklarer Stand: Sitzung beenden
		conn.Release()
		<-constructionHold
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() { // ein zweiter Aufruf gäbe sonst den Platz eines anderen Halters frei
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtext('pdh_infra_construction'))`); err != nil {
				_ = conn.Conn().Close(uctx)
			}
			conn.Release()
			<-constructionHold
		})
	}, nil
}

// constructionHold: ein Halter der Sitzungssperre je Prozess (holdConstruction).
var constructionHold = make(chan struct{}, 1)

// HoldConstruction: holdConstruction für projects.Handler.LockPeople (cmd/server/main.go).
func (h *Handler) HoldConstruction(ctx context.Context) (func(), error) {
	return h.holdConstruction(ctx)
}

// constructionUserErr: fachliche Ablehnungen mit ihrem Satz, Auslöser mit dessen Satz, sonst allgemein.
func constructionUserErr(err error) error {
	var ue *errConstructionUser
	if errors.As(err, &ue) {
		return ue
	}
	return database.UserError(err)
}

// setConstruction schaltet in tx den Projektmodus an der Anlage infraID mit dem Projekt projectID
// ein: Kennzeichen desselben Projekts im Teilbaum entfernen (es wandert hierher), Kennzeichen
// setzen, die einschaltende Person uid und addMembers in project_members, projects.infrastructure_id
// setzen, wenn leer; Historie an Anlage(n) und Projekt. Danach muss der Aufrufer nach dem Commit
// forgetConstruction() rufen. Verschachteln lehnt der Auslöser ab (database.Refusal).
func (h *Handler) setConstruction(ctx context.Context, tx pgx.Tx, r *http.Request, infraID, projectID, uid string, addMembers []string) error {
	if err := lockConstruction(ctx, tx); err != nil {
		return err
	}
	var cur, projectName string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(construction_project_id::text, '') FROM infrastructure WHERE id = $1::uuid FOR UPDATE`, infraID).Scan(&cur); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &errConstructionUser{"Die Anlage gibt es nicht (mehr)."}
		}
		return err
	}
	if cur != "" {
		return &errConstructionUser{msgConstructionAlready}
	}
	if err := tx.QueryRow(ctx, `SELECT name FROM projects WHERE id = $1::uuid FOR UPDATE`, projectID).Scan(&projectName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &errConstructionUser{msgConstructionNoProj}
		}
		return err
	}
	// unter der Sperre noch einmal: ein Projekt mit Bau nur mit Leitung oder Sonderrecht (W2), und die
	// einschaltende Person muss als Mitglied wählbar sein (kein Systembenutzer, kein Bot, aktiv)
	if !h.constructionJoinOK(ctx, r, tx, projectID) {
		return &errConstructionUser{msgConstructionJoin}
	}
	var actorOK bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND active AND NOT is_system_user AND NOT is_bot)`, uid).Scan(&actorOK); err != nil {
		return err
	}
	if !actorOK {
		return &errConstructionUser{msgConstructionActor}
	}
	path := h.infraPathTx(ctx, tx, infraID)
	// Kennzeichen desselben Projekts darunter wandern hierher
	rows, err := tx.Query(ctx, constructionSubtree+`
		UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL
		 WHERE id IN (SELECT id FROM sub) AND id <> $1::uuid AND construction_project_id = $2::uuid
		RETURNING id::text`, infraID, projectID)
	if err != nil {
		return database.Refused(err)
	}
	var moved []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			rows.Close()
			return err
		}
		moved = append(moved, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return database.Refused(err)
	}
	for _, m := range moved {
		if err := historyTx(ctx, tx, "infrastructure", m, "update", "construction", projectName, "",
			"Projektmodus beendet – er gilt jetzt an der übergeordneten Anlage „"+path+"“", uid); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = NOW(), construction_by = $3::uuid, updated_at = NOW()
		WHERE id = $1::uuid`, infraID, projectID, uid); err != nil {
		return database.Refused(err)
	}
	members := append([]string{uid}, addMembers...)
	mrows, err := tx.Query(ctx, `INSERT INTO project_members (project_id, user_id, added_by)
		SELECT $1::uuid, u.id, $3::uuid FROM users u WHERE u.id = ANY($2::uuid[])
		   AND u.active AND NOT u.is_system_user AND NOT u.is_bot
		ON CONFLICT DO NOTHING
		RETURNING user_id::text`, projectID, members, uid)
	if err != nil {
		return err
	}
	var added []string
	for mrows.Next() {
		var a string
		if err := mrows.Scan(&a); err != nil {
			mrows.Close()
			return err
		}
		added = append(added, a)
	}
	mrows.Close()
	if err := mrows.Err(); err != nil {
		return err
	}
	for _, a := range added {
		var name string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(TRIM(COALESCE(first_name, '') || ' ' || COALESCE(last_name, '')), ''), username) FROM users WHERE id = $1::uuid`, a).Scan(&name); err != nil {
			return err
		}
		if err := historyTx(ctx, tx, "project", projectID, "update", "members", "", name, "Mitglied „"+name+"“ aufgenommen (Projektmodus eingeschaltet)", uid); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE projects SET infrastructure_id = $2::uuid, updated_at = NOW() WHERE id = $1::uuid AND infrastructure_id IS NULL`, projectID, infraID); err != nil {
		return err
	}
	if err := historyTx(ctx, tx, "infrastructure", infraID, "update", "construction", "", projectName, "Projektmodus eingeschaltet – Projekt „"+projectName+"“", uid); err != nil {
		return err
	}
	return historyTx(ctx, tx, "project", projectID, "update", "construction", "", path, "Projektmodus eingeschaltet an „"+path+"“", uid)
}

// InfraConstructionOffWeb: POST /infrastructure/{id}/construction/off – Projektmodus beenden (bis
// Teil C ohne Übergabe-Assistent).
func (h *Handler) InfraConstructionOffWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_ = r.ParseForm()
	if !h.constructionGate(w, r, id, true) {
		return
	}
	back := "/infrastructure/" + id + "?tab=master"
	ctx := r.Context()
	u := getUser(r)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := lockConstruction(ctx, tx); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	var projectID, projectName string
	err = tx.QueryRow(ctx, `SELECT i.construction_project_id::text, COALESCE(p.name, '') FROM infrastructure i
		LEFT JOIN projects p ON p.id = i.construction_project_id
		WHERE i.id = $1::uuid AND i.construction_project_id IS NOT NULL FOR UPDATE OF i`, id).Scan(&projectID, &projectName)
	if errors.Is(err, pgx.ErrNoRows) {
		infraRedirect(w, r, back, "", errors.New(msgConstructionNotOn))
		return
	} else if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL, updated_at = NOW()
		WHERE id = $1::uuid`, id); err != nil {
		infraRedirect(w, r, back, "", database.Refused(err))
		return
	}
	path := h.infraPathTx(ctx, tx, id)
	if err := historyTx(ctx, tx, "infrastructure", id, "update", "construction", projectName, "", "Projektmodus beendet – Projekt „"+projectName+"“", u.ID); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if err := historyTx(ctx, tx, "project", projectID, "update", "construction", path, "", "Projektmodus beendet an „"+path+"“", u.ID); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	h.forgetConstruction()
	infraRedirect(w, r, back, "Projektmodus beendet – die Anlage ist wieder für alle mit Recht sichtbar.", nil)
}

// historyTx: Eintrag in der Historie innerhalb der Transaktion (wie addHistory).
func historyTx(ctx context.Context, tx pgx.Tx, refType, id, action, field, oldValue, newValue, message, userID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, refType, id, action, field, oldValue, newValue, message, nullID(userID))
	return err
}

// infraPathTx: Pfad der Anlage („Halle › Linie“), gelesen in der Transaktion.
func (h *Handler) infraPathTx(ctx context.Context, tx pgx.Tx, id string) string {
	var p string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(`+assetPathExpr("$1::uuid")+`, '')`, id).Scan(&p); err != nil {
		componentLog("infrastruktur").Error().Err(err).Msg("pfad lesen")
	}
	return p
}

// constructionProjects: Projekte zur Auswahl (nicht abgeschlossen, sichtbar).
func (h *Handler) constructionProjects(r *http.Request) []constructionProjectOption {
	rows, err := h.db.Query(r.Context(), `SELECT id::text, name FROM projects WHERE status <> 'completed' ORDER BY name, id LIMIT 1000`)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("projekte für den projektmodus")
		return nil
	}
	defer rows.Close()
	see := h.viewFilter(r, "project")
	var out []constructionProjectOption
	for rows.Next() {
		var p constructionProjectOption
		if rows.Scan(&p.ID, &p.Name) == nil && see(p.ID) {
			out = append(out, p)
		}
	}
	return out
}

// constructionCardFor: Karte „Projektmodus“ an der Anlage id (nur mit Schalter und Sonderrecht).
func (h *Handler) constructionCardFor(r *http.Request, id string) constructionCard {
	var c constructionCard
	if !h.constructionSwitch || h.db == nil || !h.constructionMayIn(r, id) {
		return c
	}
	c.Show, c.CanSwitch, c.InfraID = true, true, id
	ctx := r.Context()
	root, err := constructionRootOf(ctx, h.db, id)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("anlage im bau: karte projektmodus")
		c.Err = "Der Stand des Projektmodus konnte nicht gelesen werden."
		return c
	}
	switch {
	case root == id:
		var since time.Time
		if err := h.db.QueryRow(ctx, `SELECT i.construction_project_id::text, COALESCE(p.name, ''), i.construction_since FROM infrastructure i
			LEFT JOIN projects p ON p.id = i.construction_project_id WHERE i.id = $1::uuid`, id).Scan(&c.ProjectID, &c.Project, &since); err != nil {
			componentLog("rechte").Error().Err(err).Msg("anlage im bau: projekt lesen")
			c.Err = "Der Stand des Projektmodus konnte nicht gelesen werden."
			return c
		}
		c.On, c.Since = true, since.Local().Format("02.01.2006 15:04")
	case root != "":
		c.Inherited, c.RootID, c.RootPath = true, root, h.infraPath(ctx, root)
	default:
		c.Projects = h.constructionProjects(r)
		c.CanCreateProject = h.mayCreateProject(r)
	}
	return c
}

// constructionCreateOptions: Haken „als Anlage im Bau anlegen“ auf der Seite Infrastruktur – nur mit
// Schalter und dem Sonderrecht irgendwo; dazu die Projekte zur Auswahl.
func (h *Handler) constructionCreateOptions(r *http.Request) (bool, []constructionProjectOption) {
	if !h.constructionSwitch || h.db == nil || !h.hasPerm(r, permConstruction) {
		return false, nil
	}
	return true, h.constructionProjects(r)
}

// constructionCreateArg: Haken beim Anlegen (InfraCreate). on = als Anlage im Bau anlegen; status ≠ 0:
// abgelehnt mit msg. Ohne Schalter zählt der Haken nicht.
func (h *Handler) constructionCreateArg(r *http.Request, parentID string) (on bool, projectID string, status int, msg string) {
	if !h.constructionSwitch || r.FormValue("construction") != "1" {
		return false, "", 0, ""
	}
	if !h.constructionMayIn(r, parentID) {
		return false, "", http.StatusForbidden, msgConstructionNoRight
	}
	projectID = strings.TrimSpace(r.FormValue("construction_project_id"))
	if projectID == "" {
		return false, "", http.StatusBadRequest, "Bitte ein Projekt für die Anlage im Bau wählen."
	}
	if !bareUUIDRe.MatchString(projectID) || !h.canViewRec(r, "project", projectID) || !h.constructionProjectOpen(r.Context(), projectID) {
		return false, "", http.StatusForbidden, msgConstructionNoProj
	}
	if !h.constructionJoinOK(r.Context(), r, h.db, projectID) {
		return false, "", http.StatusForbidden, msgConstructionJoin
	}
	return true, projectID, 0, ""
}

// constructionForgetPaths: schreibende Wege, nach denen sich Anlagen im Bau oder die Personen eines
// Projekts geändert haben können (Anlagen anlegen, kopieren, verschieben, bearbeiten, löschen;
// Projekte samt Mitgliedern und „Beteiligte“; Gruppen und Abteilungen).
var constructionForgetPaths = regexp.MustCompile(`^(?:` +
	`(?:/api/v1)?/infrastructure(?:/.*)?` +
	`|(?:/api/v1)?/projects(?:/.*)?` +
	`|/records/(?:project|infrastructure)/[^/]+/.*` +
	`|/admin/(?:groups|departments)(?:/.*)?` +
	`|/users/[^/]+/groups` +
	`|/ki-vorschlag/[^/]+/uebernehmen` + // legt Unteranlagen an (KI-Vorschlag für Zuordnungslisten)
	`|/api/v1/users(?:/.*)?` +
	`)$`)

// constructionForgetPath: verwirft ein schreibender Aufruf an path den Stand der Anlagen im Bau?
func constructionForgetPath(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return constructionForgetPaths.MatchString(path)
}

// ConstructionForgetMiddleware: Nach jedem schreibenden Aufruf, der Anlagen im Bau oder die Personen
// eines Projekts ändern kann, gilt der Stand dieses Servers als verworfen (forgetConstruction) – so
// stimmt die Sicht sofort, auch für Wege der Module (/api/v1). Der zweite Server des Verbunds lädt
// seinen Stand spätestens nach constructionTTL neu.
func (h *Handler) ConstructionForgetMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !constructionForgetPath(r.Method, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		// abgelehnt oder gescheitert (400 und höher): nichts hat sich geändert, kein Neuladen erzwingen
		if rec.status < http.StatusBadRequest {
			h.forgetConstruction()
		}
	})
}
