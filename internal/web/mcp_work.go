package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// Vorgänge über den KI-Zugang (Paket 2, Entwurf 2026-12-05-mcp-connector-schreiben-design.md):
// Störungen, Tickets und Aufgaben anlegen, ändern, kommentieren, Maßnahme eintragen,
// abschließen und wieder öffnen.
//
// Nie mehr als im Web: Jedes Werkzeug an einem bestehenden Vorgang geht durch mcpWorkOpen
// (Prüfkern workCan, derselbe wie in der App); geschrieben wird über die Dienste der Module.
// Ändern, Abschließen und Wiederöffnen verlangen den „stand“ aus get_record – hat
// inzwischen jemand etwas geändert, wird nichts geschrieben. Gelöscht wird hier nie: Die KI
// kann eine Löschung nur beantragen (mcp_delete.go).

const permMCPWork = "mcp.work" // Vorgänge über den KI-Zugang anlegen und ändern

const (
	mcpWorkTitleMax   = 200
	mcpWorkMaxMinutes = 24 * 60
)

var mcpWorkPrios = []string{"low", "medium", "high", "critical"}

var mcpWorkKinds = []string{"fault", "ticket", "task"}

// mcpWorkLocks: je Vorgang nur ein Schreibaufruf des KI-Zugangs zugleich (Stand prüfen und
// schreiben gehören zusammen).
var mcpWorkLocks sync.Map

func mcpWorkLock(kind, id string) *sync.Mutex {
	v, _ := mcpWorkLocks.LoadOrStore(kind+":"+strings.ToLower(id), &sync.Mutex{})
	return v.(*sync.Mutex)
}

func mcpViewsWork(h *Handler, r *http.Request) bool {
	for _, k := range mcpWorkKinds {
		if appViewPerm[k] != "" && h.appSees(r, k) {
			return true
		}
	}
	return false
}

func mcpWorkKind(a mcpArgs) (string, error) {
	k := a.Str("type")
	for _, x := range mcpWorkKinds {
		if k == x {
			return k, nil
		}
	}
	return "", errors.New("Bitte type angeben: fault (Störung), ticket oder task (Aufgabe).")
}

// mcpVia: „über den KI-Zugang (Name der Verbindung)“ für den Verlauf.
func mcpVia(r *http.Request) string {
	if t, ok := mcpTokenFrom(r); ok && strings.TrimSpace(t.Name) != "" {
		return "über den KI-Zugang (" + strings.TrimSpace(t.Name) + ")"
	}
	return "über den KI-Zugang"
}

func (h *Handler) mcpWorkHistory(r *http.Request, kind, id, what string) {
	h.addHistory(context.WithoutCancel(r.Context()), historyRef(kind), id, "work", "", "", "", what+" "+mcpVia(r), getUser(r).ID)
	mcpAddRef(r, kind+":"+id)
}

// mcpWorkOpen: Art, Kennung und Prüfkern. Unbekannt und nicht sichtbar lauten gleich.
func (h *Handler) mcpWorkOpen(r *http.Request, a mcpArgs) (kind, id string, p appWorkPerms, err error) {
	if kind, err = mcpWorkKind(a); err != nil {
		return
	}
	id = strings.ToLower(a.Str("id"))
	p, err = h.workCan(r, kind, id)
	if err != nil {
		componentLog("mcp").Error().Err(err).Str("art", kind).Str("id", id).Msg("vorgang prüfen")
		err = errors.New("Der Vorgang konnte nicht geprüft werden – bitte später erneut versuchen.")
		return
	}
	if p.Access != appWorkOK {
		err = errors.New("Vorgang nicht gefunden oder keine Berechtigung.")
		return
	}
	if u := getUser(r); u.Role.Base() == "viewer" {
		err = errors.New("Keine Berechtigung: Als Betrachter kann nichts geändert werden.")
	}
	return
}

// mcpWorkMayEdit: dieselbe Regel wie die Wege „Bearbeiten“ der Oberfläche – Bearbeiten-Recht
// in der Abteilung des Vorgangs oder beteiligt (innerhalb der Stammabteilung).
func (h *Handler) mcpWorkMayEdit(r *http.Request, kind, id string) bool {
	u := getUser(r)
	role := string(u.Role)
	if h.hasPermRec(r, completionKinds[kind].EditPerm, kind, id) {
		return true
	}
	return h.recordInvolved(r.Context(), u.ID, kind, id) &&
		!(h.gateSubject(u.ID, role) && h.adminHomeRecordBlocked(r.Context(), u.ID, role, kind, id))
}

// mcpWorkStand: Prüfwert über alles, was get_record zu einem Vorgang zeigt (Felder,
// Maßnahmen, Kommentare, Zuständige).
func (h *Handler) mcpWorkStand(ctx context.Context, kind, id string) (string, error) {
	return mcpWorkStandOn(ctx, h.db, kind, id)
}

func mcpWorkStandOn(ctx context.Context, db assignees.Q, kind, id string) (string, error) {
	am := actionModules[kind]
	q := `SELECT md5(to_jsonb(r)::text
		|| COALESCE((SELECT string_agg(to_jsonb(x)::text, '|' ORDER BY x.id) FROM ` + am.ActionsTable + ` x WHERE x.` + am.FK + ` = r.id), '')`
	if cm, ok := commentModules[kind]; ok {
		q += ` || COALESCE((SELECT string_agg(to_jsonb(c)::text, '|' ORDER BY c.id) FROM ` + cm.CommentsTable + ` c WHERE c.` + cm.FK + ` = r.id), '')`
	}
	var sum string
	if err := db.QueryRow(ctx, q+`) FROM `+completionKinds[kind].Table+` r WHERE r.id = $1::uuid`, id).Scan(&sum); err != nil {
		return "", err
	}
	people, err := assignees.List(ctx, db, kind, id)
	if err != nil {
		return "", err
	}
	return sum[:16] + fmt.Sprintf("-%d", len(people)) + mcpShort(strings.Join(people, ",")), nil
}

func mcpShort(s string) string { return "-" + mcpHash(s)[:8] }

// mcpCheckStand: der mitgegebene „stand“ muss zum jetzigen passen.
func (h *Handler) mcpCheckStand(ctx context.Context, a mcpArgs, kind, id string) error {
	return mcpCheckStandOn(ctx, h.db, a, kind, id)
}

func mcpCheckStandOn(ctx context.Context, db assignees.Q, a mcpArgs, kind, id string) error {
	now, err := mcpWorkStandOn(ctx, db, kind, id)
	if err != nil {
		return errors.New("Der Vorgang konnte nicht gelesen werden – bitte später erneut versuchen.")
	}
	given := a.Str("stand")
	if given == "" {
		return errors.New("Bitte den Vorgang zuerst mit get_record lesen und dessen „stand“ mitgeben. Nichts geändert.")
	}
	if given != now {
		return errors.New("Der Vorgang wurde inzwischen geändert – nichts geschrieben. Bitte mit get_record neu lesen. Neuer stand: " + now)
	}
	return nil
}

// mcpWorkBegin sperrt den Vorgang für den Rest der Transaktion und prüft unter der Sperre Stand,
// Archiv und Bau-Sperre – dazwischen kann niemand mehr etwas ändern. Liefert den Status.
func (h *Handler) mcpWorkBegin(r *http.Request, a mcpArgs, kind, id string) (tx pgx.Tx, status string, err error) {
	ctx := r.Context()
	if tx, err = h.db.Begin(ctx); err != nil {
		return nil, "", errors.New(h.errText(r, err))
	}
	var archived bool
	err = tx.QueryRow(ctx, `SELECT status::text, archived_at IS NOT NULL FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&status, &archived)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		err = errors.New("Vorgang nicht gefunden.")
	case err != nil:
		err = errors.New(h.errText(r, err))
	default:
		err = mcpCheckStandOn(ctx, tx, a, kind, id)
	}
	if u := getUser(r); err == nil && h.recordLocked(ctx, u.ID, string(u.Role), myWorkKind[kind].scopeRef, id) {
		err = errors.New("Vorgang nicht gefunden oder keine Berechtigung.")
	}
	if err == nil && archived {
		err = errors.New("Der Vorgang ist archiviert – erst im PDH aus dem Archiv zurückholen.")
	}
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, "", err
	}
	return tx, status, nil
}

// mcpStatusIn schreibt den Statuswechsel in der Transaktion, mcpStatusDone zieht danach nach
// (wie workSetStatusFrom).
func (h *Handler) mcpStatusIn(ctx context.Context, tx pgx.Tx, kind, id, from, to, uid string) error {
	var changed bool
	var err error
	switch kind {
	case "ticket":
		changed, err = h.tickets.UpdateStatusIn(ctx, tx, id, from, tickets.Status(to), uid)
	case "fault":
		changed, err = h.faults.UpdateStatusIn(ctx, tx, id, from, faults.FaultStatus(to), uid)
	case "task":
		changed, err = h.tasks.UpdateStatusIn(ctx, tx, id, from, tasks.Status(to))
	default:
		return uiError("Unbekannter Vorgang")
	}
	if err == nil && !changed {
		return errWorkMoveChanged
	}
	return err
}

func (h *Handler) mcpStatusDone(ctx context.Context, kind, id, from, to, uid, msg string) {
	switch kind {
	case "ticket":
		h.tickets.StatusChanged(ctx, id, tickets.Status(to), uid)
	case "fault":
		h.faults.StatusChanged(ctx, id, faults.FaultStatus(to), uid)
	case "task":
		h.tasks.StatusChanged(ctx, id, tasks.Status(to), uid)
		h.addHistory(ctx, historyRef(kind), id, "status", "status", from, to, msg, uid)
	}
}

// mcpWorkResult: Ergebnis mit neuem Stand.
func (h *Handler) mcpWorkResult(ctx context.Context, kind, id, text string) (string, error) {
	return h.mcpWorkResultWith(ctx, kind, id, text, nil)
}

// mcpWorkResultWith: extra ergänzt oder ersetzt Felder der Antwort (work_finish: ok, closed, warning).
func (h *Handler) mcpWorkResultWith(ctx context.Context, kind, id, text string, extra map[string]any) (string, error) {
	out := map[string]any{"ok": true, "type": kind, "id": id, "text": text, "url": workKinds[kind].Detail + id}
	maps.Copy(out, extra)
	if s, err := h.mcpWorkStand(context.WithoutCancel(ctx), kind, id); err == nil {
		out["stand"] = s
	}
	b, err := json.Marshal(out)
	return string(b), err
}

func mcpWorkPrio(v string) (string, error) {
	for _, p := range mcpWorkPrios {
		if v == p {
			return v, nil
		}
	}
	return "", errors.New("Priorität: low, medium, high oder critical.")
}

func mcpWorkDue(v string) (*time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", v, time.Local)
	if err != nil {
		return nil, errors.New("Fälligkeit als JJJJ-MM-TT angeben.")
	}
	return &t, nil
}

func mcpWorkText(v string, max int, what string) (string, error) {
	v = strings.TrimSpace(v)
	if len([]rune(v)) > max {
		return "", fmt.Errorf("%s: höchstens %d Zeichen.", what, max)
	}
	return v, nil
}

// mcpWorkPeople: Zuständige und Verantwortliche müssen aktive Personen sein.
func (h *Handler) mcpWorkPeople(ctx context.Context, ids []string) ([]string, error) {
	ids = assignees.Normalize(ids)
	if len(ids) == 0 {
		return ids, nil
	}
	for _, id := range ids {
		if !isUUIDString(id) {
			return nil, errors.New("Personen als ID aus work_options angeben.")
		}
	}
	var n int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE id = ANY($1::uuid[]) AND active AND NOT is_system_user`, ids).Scan(&n); err != nil {
		return nil, errors.New("Die Personen konnten nicht geprüft werden.")
	}
	if n != len(ids) {
		return nil, errors.New("Unbekannte oder gesperrte Person – IDs aus work_options verwenden.")
	}
	return ids, nil
}

// mcpWorkMembers: Anlage im Bau beim Ändern (vor der Schreibtransaktion gelesen). Neu Zugewiesene müssen
// Projektmitglieder sein; beim Umhängen auf eine solche Anlage auch die, deren Zuweisung unverändert bleibt
// (asset = neue Anlage, leer = unverändert; setPeople/setResp = das Feld wird ersetzt).
func (h *Handler) mcpWorkMembers(ctx context.Context, kind, id, asset string, setPeople bool, people []string, setResp bool, responsible string) (constructionNeed, error) {
	_, stored, err := h.recordScopeErr(ctx, kind, id)
	if err != nil {
		return constructionNeed{}, errors.New("Der Vorgang konnte nicht geprüft werden.")
	}
	team, resp, err := h.constructionHeld(ctx, kind, id)
	if err != nil {
		return constructionNeed{}, errors.New("Die Zuständigen konnten nicht geprüft werden.")
	}
	target := strings.ToLower(stored)
	moved := asset != "" && !strings.EqualFold(asset, target)
	if moved {
		target = asset
	}
	var who []string
	if setPeople {
		who = append(who, people...)
	}
	if responsible != "" {
		who = append(who, responsible)
	}
	if moved {
		if !setPeople {
			for p := range team {
				who = append(who, p)
			}
		}
		if !setResp && resp != "" {
			who = append(who, resp)
		}
	} else {
		who = slices.DeleteFunc(who, func(p string) bool { return team[p] || p == resp })
	}
	slices.Sort(who)
	need, err := h.constructionNeedFor(ctx, target, slices.Compact(who))
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("anlage im bau: zuweisung prüfen")
		return constructionNeed{}, errors.New(msgConstructionLocked)
	}
	return need, nil
}

// mcpWorkAsset: Anlage, an der die Person anlegen bzw. zuordnen darf: vorhanden, sichtbar oder
// mit Recht an der Anlage, nicht wegen „im Bau“ gesperrt.
func (h *Handler) mcpWorkAsset(r *http.Request, kind, id string) error {
	no := errors.New("Anlage nicht gefunden oder keine Berechtigung.")
	if !isUUIDString(id) || !h.infraExists(r.Context(), id) {
		return no
	}
	u := getUser(r)
	if h.recordLocked(r.Context(), u.ID, string(u.Role), "infrastructure", id) {
		return no
	}
	if !h.assetGuardFor(r, "infrastructure.view")(id) && !h.assetGuardFor(r, completionKinds[kind].EditPerm)(id) {
		return no
	}
	return nil
}

// ── Lesen ───────────────────────────────────────────────────

func (h *Handler) mcpWorkOptions(r *http.Request, _ json.RawMessage) (string, error) {
	status := map[string]any{}
	for _, k := range mcpWorkKinds {
		var list []map[string]string
		for _, s := range workKinds[k].Flow {
			list = append(list, map[string]string{"key": s.Key, "label": s.Label})
		}
		status[k] = list
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, trim(first_name || ' ' || last_name) FROM users
		WHERE active AND NOT is_system_user ORDER BY last_name, first_name LIMIT 500`)
	if err != nil {
		return "", errors.New("Die Personen konnten nicht gelesen werden.")
	}
	defer rows.Close()
	people := []UserOption{}
	for rows.Next() {
		var u UserOption
		if err := rows.Scan(&u.ID, &u.Name); err != nil {
			return "", errors.New("Die Personen konnten nicht gelesen werden.")
		}
		people = append(people, u)
	}
	if err := rows.Err(); err != nil {
		return "", errors.New("Die Personen konnten nicht gelesen werden.")
	}
	b, err := json.Marshal(map[string]any{"priorities": mcpWorkPrios, "status": status, "people": people})
	return string(b), err
}

// ── Anlegen ─────────────────────────────────────────────────

func (h *Handler) mcpWorkCreate(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, err := mcpWorkKind(a)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	u := getUser(r)
	denied := errors.New("Keine Berechtigung, diesen Vorgang anzulegen.")
	if u.Role.Base() == "viewer" || !h.hasPerm(r, appViewPerm[kind]) || (kind == "task" && !h.hasPerm(r, "tasks.edit")) {
		return "", denied
	}
	title, err := mcpWorkText(a.Str("title"), mcpWorkTitleMax, "Titel")
	if err != nil {
		return "", err
	}
	if title == "" {
		return "", errors.New("Bitte einen Titel angeben.")
	}
	desc, err := mcpWorkText(a.Str("description"), appTextMax, "Beschreibung")
	if err != nil {
		return "", err
	}
	prio := "medium"
	if v := a.Str("priority"); v != "" {
		if prio, err = mcpWorkPrio(v); err != nil {
			return "", err
		}
	}
	var due *time.Time
	if v := a.Str("due_date"); v != "" {
		if due, err = mcpWorkDue(v); err != nil {
			return "", err
		}
	}
	var infra *string
	if v := strings.ToLower(a.Str("asset_id")); v != "" {
		if err := h.mcpWorkAsset(r, kind, v); err != nil {
			return "", err
		}
		infra = &v
	}
	people, err := h.mcpWorkPeople(ctx, a.StrList("assignees"))
	if err != nil {
		return "", err
	}
	var responsible *string
	if v := strings.ToLower(a.Str("responsible_id")); v != "" {
		if _, err := h.mcpWorkPeople(ctx, []string{v}); err != nil {
			return "", err
		}
		responsible = &v
	}
	stopped := a.Bool("plant_stopped")
	if stopped && (kind == "task" || infra == nil) {
		return "", errors.New("„Anlage steht“ gibt es nur bei Störung und Ticket mit Anlage.")
	}

	if infra != nil { // Anlage im Bau: nur Projektmitglieder werden zugewiesen
		who := append([]string{}, people...)
		if responsible != nil {
			who = append(who, *responsible)
		}
		need, err := h.constructionNeedFor(ctx, *infra, who)
		if err != nil {
			componentLog("mcp").Error().Err(err).Msg("anlage im bau: zuweisung prüfen")
			return "", errors.New(msgConstructionLocked)
		}
		if len(need.ids) > 0 { // die Transaktion hält die Mitgliedschaften fest, bis angelegt ist
			lock, err := h.db.Begin(ctx)
			if err != nil {
				return "", errors.New(h.errText(r, err))
			}
			defer func() { _ = lock.Rollback(context.WithoutCancel(ctx)) }()
			if err := need.denied(ctx, lock); err != nil {
				return "", err
			}
		}
	}

	var id string
	switch kind {
	case "fault":
		f, err := h.faults.Create(ctx, &faults.CreateFaultInput{Title: title, Description: desc, Severity: faults.Severity(prio),
			InfrastructureID: infra, Assignees: people, ResponsibleTo: responsible, Origin: recorigin.KI}, u.ID)
		if err != nil {
			return "", errors.New(h.errText(r, err))
		}
		id = f.ID
		if due != nil {
			err = h.faults.UpdateDueDate(ctx, id, due)
		}
		if err != nil {
			componentLog("mcp").Error().Err(err).Str("id", id).Msg("fälligkeit setzen")
		}
	case "ticket":
		in := &tickets.CreateInput{Title: title, Description: desc, Priority: tickets.Priority(prio),
			InfrastructureID: infra, Assignees: people, ResponsibleTo: responsible, DueDate: due, Origin: recorigin.KI, KeepDue: stopped}
		if err := h.tickets.CheckDue(ctx, in, duedate.Answer{Keep: a.Bool("confirm_due")}); err != nil {
			return "", mcpFreeDay(err)
		}
		t, err := h.tickets.Create(ctx, in, u.ID)
		if err != nil {
			return "", errors.New(h.errText(r, err))
		}
		id = t.ID
	default:
		in := &tasks.CreateTaskInput{Title: title, Description: desc, Priority: tasks.Priority(prio),
			Assignees: people, ResponsibleTo: responsible, InfrastructureID: infra}
		if due != nil {
			in.DueDate = due.Format("2006-01-02")
		}
		if err := h.tasks.CheckDue(ctx, in, duedate.Answer{Keep: a.Bool("confirm_due")}); err != nil {
			return "", mcpFreeDay(err)
		}
		t, err := h.tasks.Create(ctx, in, u.ID)
		if err != nil {
			return "", errors.New(h.errText(r, err))
		}
		id = t.ID
	}
	if stopped {
		h.markPlantStopped(context.WithoutCancel(ctx), kind, id, u.ID)
	}
	h.mcpWorkHistory(r, kind, id, "Angelegt")
	return h.mcpWorkResult(ctx, kind, id, "Angelegt.")
}

// mcpConfirmDue: Argument, mit dem eine Fälligkeit auf einem freien Tag ausdrücklich gesetzt wird.
var mcpConfirmDue = map[string]any{"type": "boolean",
	"description": "Fälligkeit trotz freiem Tag setzen – nur nach ausdrücklicher Bestätigung der Person"}

// mcpFreeDay: die Rückfrage als Fehlertext mit dem Weg, sie zu beantworten.
func mcpFreeDay(err error) error {
	return fmt.Errorf("%w Bitte die Person fragen: anderes Datum nehmen oder mit confirm_due=true trotzdem setzen. Nichts geändert.", err)
}

// ── Ändern ──────────────────────────────────────────────────

func (h *Handler) mcpWorkUpdate(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, id, p, err := h.mcpWorkOpen(r, a)
	if err != nil {
		return "", err
	}
	mu := mcpWorkLock(kind, id)
	mu.Lock()
	defer mu.Unlock()
	board := workMoveLock(kind, id) // dieselbe Sperre wie das Board
	board.Lock()
	defer board.Unlock()
	ctx := r.Context()
	u := getUser(r)
	if p.Closed || h.recordArchived(ctx, kind, id) {
		return "", errors.New("Der Vorgang ist abgeschlossen oder archiviert – erst wieder öffnen (work_reopen).")
	}
	if !h.mcpWorkMayEdit(r, kind, id) {
		return "", errors.New("Keine Berechtigung, diesen Vorgang zu bearbeiten.")
	}
	if err := h.mcpCheckStand(ctx, a, kind, id); err != nil {
		return "", err
	}

	// Erst alles prüfen, dann schreiben.
	if kind != "task" && (a.Has("title") || a.Has("description") || a.Has("priority")) {
		return "", errors.New("Titel, Beschreibung und Priorität bzw. Schwere von Störungen und Tickets kann man im PDH nicht nachträglich ändern. Nichts geändert.")
	}
	var title, desc, prio string
	if a.Has("title") {
		if title, err = mcpWorkText(a.Str("title"), mcpWorkTitleMax, "Titel"); err != nil {
			return "", err
		}
		if title == "" {
			return "", errors.New("Der Titel darf nicht leer sein.")
		}
	}
	if a.Has("description") {
		if desc, err = mcpWorkText(a.Str("description"), appTextMax, "Beschreibung"); err != nil {
			return "", err
		}
	}
	if a.Has("priority") {
		if prio, err = mcpWorkPrio(a.Str("priority")); err != nil {
			return "", err
		}
	}
	var due *time.Time
	if a.Has("due_date") {
		if due, err = mcpWorkDue(a.Str("due_date")); err != nil {
			return "", err
		}
	}
	var people []string
	if a.Has("assignees") {
		if people, err = h.mcpWorkPeople(ctx, a.StrList("assignees")); err != nil {
			return "", err
		}
	}
	var responsible string
	if a.Has("responsible_id") {
		if responsible = strings.ToLower(a.Str("responsible_id")); responsible != "" {
			if _, err := h.mcpWorkPeople(ctx, []string{responsible}); err != nil {
				return "", err
			}
		}
	}
	var asset string
	if a.Has("asset_id") {
		asset = strings.ToLower(a.Str("asset_id"))
		if asset == "" {
			return "", errors.New("Die Anlage lässt sich nicht entfernen, nur ändern.")
		}
		if err := h.mcpWorkAsset(r, kind, asset); err != nil {
			return "", err
		}
		if !h.mayAssignInfra(r, kind, id, asset) {
			return "", errors.New("Keine Berechtigung, den Vorgang dieser Anlage zuzuordnen.")
		}
	}
	k := workKinds[kind]
	status := a.Str("status")
	var wait waitSpec
	if a.Has("status") {
		if !containsStr(k.OpenStatuses, status) {
			return "", fmt.Errorf("Status: %s. Abschließen nur mit work_finish.", strings.Join(k.OpenStatuses, ", "))
		}
		if status == waitStatus {
			if wait, err = parseWait(a.Str("wait_until"), a.Str("wait_reason"), true, time.Now()); err != nil {
				return "", err
			}
		}
	}

	// Fälligkeit auf einem freien Tag: nur mit confirm_due (Störungen sind ausgenommen)
	var check duedate.HandResult
	if due != nil {
		if check, err = duedate.Hand(ctx, h.db, duedate.HandInput{RefType: historyRef(kind), ID: id, Day: *due, People: people},
			duedate.Answer{Keep: a.Bool("confirm_due")}); err != nil {
			return "", mcpFreeDay(err)
		}
	}

	if a.Has("status") && status == waitStatus { // freier Tag als Wiedervorlage: ebenfalls nur mit confirm_due
		if err := h.waitHand(ctx, kind, id, &wait, duedate.Answer{Keep: a.Bool("confirm_due")}); err != nil {
			return "", mcpFreeDay(err)
		}
	}

	// vor der Transaktion lesen; hat sich der Vorgang dazwischen geändert, passt sein „stand“ nicht mehr
	need, err := h.mcpWorkMembers(ctx, kind, id, asset, a.Has("assignees"), people, a.Has("responsible_id"), responsible)
	if err != nil {
		return "", err
	}

	// Alles in einer Transaktion: Zeile sperren, Stand noch einmal prüfen, schreiben.
	tx, current, err := h.mcpWorkBegin(r, a, kind, id)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if closedStatus[current] {
		return "", errors.New("Der Vorgang ist abgeschlossen oder archiviert – erst wieder öffnen (work_reopen).")
	}
	if err := need.denied(ctx, tx); err != nil {
		return "", err
	}
	table := completionKinds[kind].Table
	fail := func(err error) (string, error) { return "", errors.New(h.errText(r, err) + " Nichts geändert.") }
	var done, sets []string
	args := []any{id}
	set := func(expr, label string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf(expr, len(args)))
		done = append(done, label)
	}
	if a.Has("title") {
		set("title = $%d", "Titel", title)
	}
	if a.Has("description") {
		set("description = $%d", "Beschreibung", desc)
	}
	if a.Has("priority") && prio != "" {
		set("priority = $%d", "Priorität", prio)
	}
	if due != nil && check.Same() {
		done = append(done, "Fälligkeit") // unverändert: nicht schreiben
	} else if due != nil && kind == "task" {
		set("due_date = $%d", "Fälligkeit", due.Format("2006-01-02"))
	} else if due != nil {
		set("due_date = $%d", "Fälligkeit", *due)
	}
	if a.Has("responsible_id") {
		set("responsible_to = $%d", "Verantwortlich", nullID(responsible))
	}
	if a.Has("asset_id") {
		set("infrastructure_id = $%d::uuid", "Anlage", asset)
	}
	// Früherer Wortlaut in den Verlauf: wer eine Aufgabe über die KI löschen soll, sieht ihn.
	if kind == "task" && (a.Has("title") || a.Has("description")) {
		var oldTitle, oldDesc string
		cond, cargs := sightSQL(h.requestScope(r), kind, "t", 1)
		if err := tx.QueryRow(ctx, `SELECT t.title, COALESCE(t.description, '') FROM tasks t WHERE t.id = $1::uuid`+cond,
			append([]any{id}, cargs...)...).Scan(&oldTitle, &oldDesc); err != nil {
			return fail(err)
		}
		for _, c := range []struct {
			field, label, old, new string
			has                    bool
		}{{"title", "Titel", oldTitle, title, a.Has("title")}, {"description", "Beschreibung", oldDesc, desc, a.Has("description")}} {
			if !c.has || c.old == c.new {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
				VALUES ($1, $2::uuid, 'work', $3, $4, $5, $6, $7::uuid)`,
				historyRef(kind), id, c.field, c.old, c.new, c.label+" geändert "+mcpVia(r), u.ID); err != nil {
				return fail(err)
			}
		}
	}
	if len(sets) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE `+table+` SET `+strings.Join(sets, ", ")+`, updated_at = NOW() WHERE id = $1::uuid`, args...); err != nil {
			return fail(err)
		}
	}
	var change assignees.Change
	if a.Has("assignees") {
		if change, err = assignees.Set(ctx, tx, kind, id, people, u.ID); err != nil {
			return fail(err)
		}
		done = append(done, "Zuständige")
	}
	move := a.Has("status") && status != current
	if move {
		if err := h.mcpStatusIn(ctx, tx, kind, id, current, status, u.ID); err != nil {
			return fail(err)
		}
		done = append(done, "Status")
	}
	if len(done) == 0 && !(a.Has("status") && status == waitStatus) {
		return "", errors.New("Keine Änderung angegeben.")
	}
	if due != nil {
		// Merker (und bei Wartung „von Hand“) zum Datum in derselben Transaktion
		if check.Changed && historyRef(kind) == duedate.Maintenance && h.maint != nil {
			if err := h.maint.Repo().AfterDueChangeTx(ctx, tx, id); err != nil {
				return fail(err)
			}
		}
		if err := duedate.Remember(ctx, tx, historyRef(kind), id, check, u.ID); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	if a.Has("assignees") {
		assignees.Notify(ctx, kind, id, change, u.ID)
	}
	if move {
		h.mcpStatusDone(ctx, kind, id, current, status, u.ID, "Status geändert "+mcpVia(r))
	}
	if a.Has("status") && status == waitStatus {
		if err := h.setWaitOrRevert(ctx, kind, id, current, wait, u.ID); err != nil {
			return "", errors.New(h.errText(r, err))
		}
		if len(done) == 0 {
			done = append(done, "Wiedervorlage")
		}
	}
	h.mcpWorkHistory(r, kind, id, "Geändert: "+strings.Join(done, ", "))
	return h.mcpWorkResult(ctx, kind, id, "Geändert: "+strings.Join(done, ", ")+".")
}

// ── Kommentar und Maßnahme ──────────────────────────────────

func (h *Handler) mcpWorkComment(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, id, p, err := h.mcpWorkOpen(r, a)
	if err != nil {
		return "", err
	}
	cm, ok := commentModules[kind]
	if !ok {
		return "", errors.New("Diese Art hat über den KI-Zugang keine Kommentare – bitte eine Maßnahme eintragen (work_action).")
	}
	ctx := r.Context()
	if p.Closed || h.recordArchived(ctx, kind, id) {
		return "", errors.New("Der Vorgang ist abgeschlossen oder archiviert.")
	}
	if cm.Write != nil && !cm.Write(h, r, id) { // wie die Karte „Kommentare“ im Web
		return "", errors.New("Keine Berechtigung, an diesem Vorgang zu kommentieren.")
	}
	text, err := mcpWorkText(a.Str("text"), commentMaxLen, "Kommentar")
	if err != nil {
		return "", err
	}
	if text == "" {
		return "", errors.New("Bitte den Kommentar angeben (text).")
	}
	if err := cm.Add(h, ctx, id, getUser(r).ID, text); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	h.mcpWorkHistory(r, kind, id, "Kommentar eingetragen")
	return h.mcpWorkResult(ctx, kind, id, "Kommentar eingetragen.")
}

func (h *Handler) mcpWorkAction(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, id, p, err := h.mcpWorkOpen(r, a)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	if !p.Action || h.recordArchived(ctx, kind, id) {
		return "", errors.New("Keine Berechtigung, hier eine Maßnahme einzutragen (oder der Vorgang ist abgeschlossen).")
	}
	text, err := mcpWorkText(a.Str("text"), appTextMax, "Maßnahme")
	if err != nil {
		return "", err
	}
	if text == "" {
		return "", errors.New("Bitte die Maßnahme angeben (text).")
	}
	if err := actionModules[kind].Add(h, ctx, id, text, getUser(r).ID); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	h.mcpWorkHistory(r, kind, id, "Maßnahme eingetragen")
	return h.mcpWorkResult(ctx, kind, id, "Maßnahme eingetragen.")
}

// ── Abschließen und wieder öffnen ───────────────────────────

// mcpRecorder: nimmt die Antwort des Abschluss-Assistenten entgegen.
type mcpRecorder struct {
	code   int
	body   bytes.Buffer
	header http.Header
}

func (m *mcpRecorder) Header() http.Header         { return m.header }
func (m *mcpRecorder) WriteHeader(code int)        { m.code = code }
func (m *mcpRecorder) Write(b []byte) (int, error) { return m.body.Write(b) }

func (h *Handler) mcpWorkFinish(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, id, p, err := h.mcpWorkOpen(r, a)
	if err != nil {
		return "", err
	}
	mu := mcpWorkLock(kind, id)
	mu.Lock()
	defer mu.Unlock()
	ctx := r.Context()
	if p.Closed {
		return "", errors.New("Der Vorgang ist bereits abgeschlossen oder archiviert.")
	}
	if !p.Finish {
		return "", errors.New("Keine Berechtigung, diesen Vorgang abzuschließen.")
	}
	if err := h.mcpCheckStand(ctx, a, kind, id); err != nil {
		return "", err
	}
	comment, err := mcpWorkText(a.Str("comment"), appTextMax, "Kommentar")
	if err != nil {
		return "", err
	}
	cause, err := mcpWorkText(a.Str("root_cause"), appTextMax, "Ursache")
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(completionRequest{Finish: true, Comment: comment, RootCause: cause, NoParts: a.Bool("no_parts"),
		Minutes: a.Int("minutes", 0, 0, mcpWorkMaxMinutes), DowntimeMin: a.Int("downtime_minutes", 0, 0, completionDowntimeMaxMin)})
	if err != nil {
		return "", err
	}
	// Derselbe Weg wie der Assistent im Web: Prüfungen, Zeitbuchung, Abschluss.
	rc := chi.NewRouteContext()
	rc.URLParams.Add("type", kind)
	rc.URLParams.Add("id", id)
	req := r.Clone(context.WithValue(ctx, chi.RouteCtxKey, rc))
	req.Method = http.MethodPost
	req.Body = io.NopCloser(bytes.NewReader(body))
	rec := &mcpRecorder{code: http.StatusOK, header: http.Header{}}
	h.CompletionWeb(rec, req)
	var res struct {
		Success bool   `json:"success"`
		Closed  bool   `json:"closed"`
		Error   string `json:"error"`
		Message string `json:"message"`
		Warning string `json:"warning"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &res); err != nil || rec.code >= 300 || !res.Success {
		if res.Error == "" {
			res.Error = "Abschließen fehlgeschlagen."
		}
		return "", errors.New(res.Error + " (Angaben: comment, root_cause, no_parts, minutes)")
	}
	text := strings.TrimSpace(res.Message + " " + res.Warning)
	extra := map[string]any{"closed": res.Closed}
	if res.Warning != "" {
		extra["warning"] = res.Warning
	}
	if !res.Closed {
		// „success“ heißt hier nur: Zeit und Kommentar sind gespeichert, der Vorgang ist noch offen. Kein Fehler,
		// damit der neue Stand mitkommt und die Zeit beim nächsten Versuch nicht noch einmal gebucht wird.
		mcpAddRef(r, kind+":"+id)
		extra["ok"] = false
		if text == "" {
			text = "Gespeichert, aber noch nicht abgeschlossen."
		}
		return h.mcpWorkResultWith(ctx, kind, id, text+" (Der Vorgang ist weiter offen. Arbeitszeit und Kommentar sind gespeichert – beim nächsten Versuch minutes: 0 angeben.)", extra)
	}
	h.mcpWorkHistory(r, kind, id, "Abgeschlossen")
	if text == "" {
		text = "Abgeschlossen."
	}
	return h.mcpWorkResultWith(ctx, kind, id, text, extra)
}

func (h *Handler) mcpWorkReopen(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	kind, id, _, err := h.mcpWorkOpen(r, a)
	if err != nil {
		return "", err
	}
	mu := mcpWorkLock(kind, id)
	mu.Lock()
	defer mu.Unlock()
	board := workMoveLock(kind, id)
	board.Lock()
	defer board.Unlock()
	ctx := r.Context()
	if h.recordArchived(ctx, kind, id) {
		return "", errors.New("Archiviert – zuerst im PDH aus dem Archiv zurückholen.")
	}
	// Störung und Aufgabe wie die Taste „Wieder öffnen“, Ticket wie der Statuswechsel.
	may := h.mcpWorkMayEdit(r, kind, id)
	if openAgainKinds[kind] {
		may = h.mayOpenAgain(r, kind, id)
	}
	if !may {
		return "", errors.New("Keine Berechtigung, diesen Vorgang zu bearbeiten.")
	}
	if err := h.mcpCheckStand(ctx, a, kind, id); err != nil {
		return "", err
	}
	tx, current, err := h.mcpWorkBegin(r, a, kind, id)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if !closedStatus[current] {
		return "", errors.New("Der Vorgang ist nicht abgeschlossen.")
	}
	uid, to := getUser(r).ID, workKinds[kind].OpenStatuses[0]
	if err := h.mcpStatusIn(ctx, tx, kind, id, current, to, uid); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	if err := tx.Commit(ctx); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	h.mcpStatusDone(ctx, kind, id, current, to, uid, "Wieder geöffnet "+mcpVia(r))
	h.mcpWorkHistory(r, kind, id, "Wieder geöffnet")
	return h.mcpWorkResult(ctx, kind, id, "Wieder geöffnet.")
}

// ── Anmeldung der Werkzeuge ─────────────────────────────────

func init() {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	typ := map[string]any{"type": "string", "enum": mcpWorkKinds, "description": "fault (Störung), ticket oder task (Aufgabe)"}
	list := map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "IDs der Zuständigen aus work_options; die erste ist hauptzuständig"}
	stand := str("„stand“ aus get_record bzw. aus der letzten Antwort eines work_-Werkzeugs")
	id := str("ID (UUID) des Vorgangs")
	schema := func(props map[string]any, req ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props, "required": req}
	}
	write := func(name, desc string, props map[string]any, req []string, run func(*Handler, *http.Request, json.RawMessage) (string, error)) {
		mcpRegister(mcpTool{Name: name, Description: desc, Schema: schema(props, req...), Write: true, WritePerm: permMCPWork,
			Needs: mcpViewsWork, Run: run})
	}
	mcpRegister(mcpTool{Name: "work_options", ReadOnly: true, Idempotent: true, Needs: mcpViewsWork, Run: (*Handler).mcpWorkOptions,
		Description: "Erlaubte Werte für Störungen, Tickets und Aufgaben: Prioritäten, offene Status je Art, zuweisbare Personen mit ID."})
	write("work_create", "Störung, Ticket oder Aufgabe anlegen.", map[string]any{"type": typ,
		"title": str("Titel"), "description": str("Beschreibung"), "asset_id": str("ID der Anlage"),
		"priority": str("low, medium, high oder critical (Standard medium); bei Störungen die Schwere"),
		"due_date": str("Fälligkeit JJJJ-MM-TT"), "assignees": list, "responsible_id": str("ID der verantwortlichen Person"),
		"confirm_due":   mcpConfirmDue,
		"plant_stopped": map[string]any{"type": "boolean", "description": "Anlage steht (nur Störung und Ticket mit Anlage, löst den Alarm aus)"}},
		[]string{"type", "title"}, (*Handler).mcpWorkCreate)
	write("work_update", "Genannte Felder eines offenen Vorgangs ändern. Titel, Beschreibung und Priorität nur bei Aufgaben. Zuständige werden ersetzt.",
		map[string]any{"type": typ, "id": id, "stand": stand, "title": str("nur Aufgabe"), "description": str("nur Aufgabe"),
			"priority": str("nur Aufgabe: low, medium, high, critical"), "due_date": str("JJJJ-MM-TT"), "confirm_due": mcpConfirmDue, "assignees": list,
			"responsible_id": str("ID; leer = niemand"), "asset_id": str("ID der Anlage"), "status": str("offener Status aus work_options"),
			"wait_until": str("bei Status pending: Wiedervorlage JJJJ-MM-TT"), "wait_reason": str("bei Status pending: Wartegrund")},
		[]string{"type", "id", "stand"}, (*Handler).mcpWorkUpdate)
	write("work_comment", "Kommentar an einer offenen Störung, einem offenen Ticket oder einer offenen Aufgabe eintragen.",
		map[string]any{"type": typ, "id": id, "text": str("Kommentar")}, []string{"type", "id", "text"}, (*Handler).mcpWorkComment)
	write("work_action", "Maßnahme (was gemacht wurde) an einem offenen Vorgang eintragen.",
		map[string]any{"type": typ, "id": id, "text": str("Maßnahme")}, []string{"type", "id", "text"}, (*Handler).mcpWorkAction)
	write("work_finish", "Vorgang abschließen wie der Assistent im PDH. Bucht die angegebene Arbeitszeit auf die eigene Person. Fehlende Angaben bei der Person erfragen, nie erfinden. "+
		"Nur bei closed=true ist der Vorgang abgeschlossen; warning immer an die Person weitergeben.",
		map[string]any{"type": typ, "id": id, "stand": stand, "comment": str("was gemacht wurde"), "root_cause": str("Ursache"),
			"no_parts":         map[string]any{"type": "boolean", "description": "kein Material verwendet (nur wenn die Person das sagt)"},
			"minutes":          map[string]any{"type": "integer", "description": "Arbeitszeit in Minuten; 0 wenn schon gebucht"},
			"downtime_minutes": map[string]any{"type": "integer", "description": "nur Störung: Stillstand in Minuten"}},
		[]string{"type", "id", "stand", "comment"}, (*Handler).mcpWorkFinish)
	write("work_reopen", "Erledigten, nicht archivierten Vorgang wieder öffnen.",
		map[string]any{"type": typ, "id": id, "stand": stand}, []string{"type", "id", "stand"}, (*Handler).mcpWorkReopen)
}
