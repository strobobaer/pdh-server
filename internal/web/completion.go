package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"pdh/internal/core/assignees"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/actionnote"
	"pdh/internal/core/readings"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
)

// Abschluss-Assistent: Jeder gruene Haken zum Fertigsetzen eines Tickets,
// einer Stoerung, Aufgabe oder Wartung fuehrt Schritt fuer Schritt durch
//   1. Material (vorgemerkte Ersatzteile oder "kein Material"),
//   2. Zeit (laufender Timer wird gestoppt, sonst Beginn + Dauer),
//   3. Wer war dabei? (Mitarbeitende der eingestellten Abteilungen),
//   4. Kommentar (was wurde gemacht, ggf. Ursache),
//   5. Fertig – oder "geht noch weiter" (bleibt in Bearbeitung).
// Mitarbeitende bekommen denselben Zeitraum als unbestaetigten (gelben)
// Zeiteintrag, den sie in der Zeiterfassung bestaetigen. Pruefungen laufen
// hier auf dem Server, die Oberflaeche ist in widgets/completion_wizard.gohtml.

const keyCompletionDepartments = "completion.departments"

const defaultCompletionDepartments = "Instandhaltung, Elektro, Mechanik"

type completionKind struct {
	Type, Label, Table, PartsAPI, EditPerm, DonePerm, RefType string
	RootCause                                                 bool
}

var completionKinds = map[string]completionKind{
	"ticket":      {Type: "ticket", Label: "Ticket", Table: "tickets", PartsAPI: "/api/v1/tickets/", EditPerm: "tickets.edit", DonePerm: "tickets.resolve", RefType: "ticket", RootCause: true},
	"fault":       {Type: "fault", Label: "Störung", Table: "faults", PartsAPI: "/api/v1/faults/", EditPerm: "faults.edit", DonePerm: "faults.resolve", RefType: "fault", RootCause: true},
	"task":        {Type: "task", Label: "Aufgabe", Table: "tasks", PartsAPI: "/api/v1/tasks/", EditPerm: "tasks.edit", DonePerm: "tasks.edit", RefType: "task", RootCause: true},
	"maintenance": {Type: "maintenance", Label: "Wartung", Table: "maintenance_tasks", PartsAPI: "/api/v1/maintenance/tasks/", EditPerm: "maintenance.edit", DonePerm: "maintenance.complete", RefType: "maintenance"},
}

// Status, in denen ein Vorgang als abgeschlossen gilt.
var closedStatus = map[string]bool{"resolved": true, "closed": true, "done": true, "skipped": true}

// completionColleague: Auswahl "Wer war dabei?".
type completionColleague struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Department string `json:"department"`
	Suggested  bool   `json:"suggested"` // gehört zur Instandhaltung (team.go)
}

type completionInfo struct {
	Type, Label, Title, Status string
	PartsURL                   string                `json:"parts_url"`
	RootCause                  bool                  `json:"root_cause"`
	RootCauseRequired          bool                  `json:"root_cause_required"` // Alarm-Ticket
	CanFinish                  bool                  `json:"can_finish"`
	BookedMin                  int                   `json:"booked_min"` // schon erfasste eigene Zeit
	RunningSince               string                `json:"running_since,omitempty"`
	RunningMin                 int                   `json:"running_min"`
	SuggestStart               string                `json:"suggest_start"` // YYYY-MM-DDTHH:MM
	Departments                []string              `json:"departments"`
	Colleagues                 []completionColleague `json:"colleagues"`
	// weitere Zuständige (ohne einen selbst): beim Abschließen als Mitwirkende vorbelegt, abwählbar
	Assigned []string `json:"assigned,omitempty"`
	// Wartung: faellige Checklistenpunkte – der Assistent fragt sie als Erstes ab
	Checklist []*maintenance.TaskStep `json:"checklist,omitempty"`
	// Dienste, auf die Punkte verweisen und die die Person sehen darf (je Dienst-ID)
	Services map[string]serviceLink `json:"services,omitempty"`
	// Wartung aus einer Prüfpflicht: Ergebnis abfragen (completion_obligation.go)
	Obligation *completionObligation `json:"obligation,omitempty"`
	// Aufgabe eines Schärfauftrags: Ergebnis je Werkzeug abfragen (completion_tooling.go)
	Tooling *completionTooling `json:"tooling,omitempty"`
	// Wartung mit Checkliste: „Unterbrechen“ anbieten, Übergabe der letzten Person, wer gerade wo arbeitet (maint_pause_info.go)
	CanPause bool               `json:"can_pause,omitempty"`
	Pause    *maintPauseView    `json:"pause,omitempty"`
	Working  []maintWorkingView `json:"working,omitempty"`
	// Wartung: geplante Dauer laut Plan (Minuten) – Vorschlag im Schritt Zeit
	DefaultMin int `json:"default_min,omitempty"`
	// Verschieben auf dem Board (?target=…): Ziel-Spalte und ihr Name
	Target      string `json:"target,omitempty"`
	TargetLabel string `json:"target_label,omitempty"`
	// Verschieben: auf dem Vorgang von allen erfasste Zeit (Minuten) – ist schon
	// welche da, ist weitere Zeit freiwillig (Entwurf Board, Entscheidung 4)
	RecordBookedMin int `json:"record_booked_min,omitempty"`
	// Schritt Material (materialView): Auswahl zeigen, Reservierungen entfernen – sonst der Grund
	CanReserve   bool   `json:"can_reserve"`
	CanRemove    bool   `json:"can_remove"`
	MaterialNote string `json:"material_note,omitempty"`
	// „Warten“ im Assistenten (completion_wait.go): Recht und bisherige Wiedervorlage
	CanWait    bool   `json:"can_wait"`
	Waiting    bool   `json:"waiting,omitempty"`
	WaitUntil  string `json:"wait_until,omitempty"`
	WaitReason string `json:"wait_reason,omitempty"`
	// nOK-Ticket eines Bauteils („Motor 2“): Auswahl „Repariert / Getauscht“
	Component string `json:"component,omitempty"`
	// Störung: Feld „Stillstandszeit“ (completion_downtime.go); nil = nicht zeigen
	Downtime *completionDowntimeInfo `json:"downtime,omitempty"`
}

// completionRecordBooked: auf dem Vorgang insgesamt erfasste Zeit (alle Personen).
func (h *Handler) completionRecordBooked(ctx context.Context, k completionKind, id string) int {
	var n int
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(SUM(duration_min), 0)::int FROM time_entries
		WHERE ref_type::text = $1 AND ref_id = $2::uuid AND ended_at IS NOT NULL AND NOT pending`, k.RefType, id).Scan(&n)
	return n
}

// completionTargetDone: Ziel „Erledigt“ beim Verschieben auf dem Board.
const completionTargetDone = "done"

// completionTargetLabel: Name der Ziel-Spalte auf dem Board (deutsch, wie im
// Board) – „done“ = Erledigt, sonst eine offene Spalte der Art (workKinds.Flow).
// ok = false, wenn es die Spalte bei dieser Art nicht gibt.
func completionTargetLabel(kind, target string) (string, bool) {
	wk, ok := workKinds[kind]
	if !ok || wk.NoCompletion {
		return "", false
	}
	if target == completionTargetDone {
		return "Erledigt", true
	}
	for _, s := range wk.Flow {
		if s.Key == target {
			return s.Label, true
		}
	}
	return "", false
}

func (h *Handler) completionDepartments(ctx context.Context) []string {
	raw := h.appSetting(ctx, keyCompletionDepartments, defaultCompletionDepartments)
	var out []string
	for _, d := range strings.Split(raw, ",") {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// deptEquals: Abteilung heißt genau wie ein eingestellter Begriff (ohne Groß-/Kleinschreibung).
func deptEquals(dept string, wanted []string) bool {
	d := strings.TrimSpace(dept)
	for _, w := range wanted {
		if w != "" && strings.EqualFold(d, strings.TrimSpace(w)) {
			return true
		}
	}
	return false
}

// deptMatches: Abteilung passt, wenn ein eingestellter Begriff darin vorkommt
// ("Elektro" passt auf "Elektrowerkstatt", Gross/klein egal).
func deptMatches(dept string, wanted []string) bool {
	d := strings.ToLower(dept)
	for _, w := range wanted {
		if w != "" && strings.Contains(d, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

func (h *Handler) completionRecord(ctx context.Context, k completionKind, id string) (title, status string, err error) {
	err = h.db.QueryRow(ctx, fmt.Sprintf(`SELECT title::text, status::text FROM %s WHERE id = $1::uuid`, k.Table), id).Scan(&title, &status)
	if err != nil {
		err = uiError("Vorgang nicht gefunden")
	}
	return
}

func (h *Handler) completionKind(w http.ResponseWriter, r *http.Request) (completionKind, string, bool) {
	k, ok := completionKinds[chi.URLParam(r, "type")]
	id := chi.URLParam(r, "id")
	lang := ctxLang(r.Context())
	if !ok || !uuidInPathRe.MatchString(id) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": tr(lang, "unbekannter Vorgang")})
		return k, "", false
	}
	// Fertigmeldung per Karte am Leitstand: das Token gilt nur fuer genau diesen
	// Vorgang und die Person ist schon als Instandhaltung/IT geprueft – das
	// Bearbeiten-Recht der Rolle (z. B. maintenance.edit) ist dort nicht noetig.
	// Sitzung über den Sprung vom QR-Code (scan_jump.go): nur Instandhaltung und Anlagenverantwortliche mit dem Recht
	// zum Abschließen – nicht die Regel „ohne Zuständige darf jede angemeldete Person“
	if h.scanStrict(r) && !h.scanMayFinish(r, k, id) {
		completionJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": tr(lang, msgScanFinishDenied)})
		return k, "", false
	}
	// Wartung: Wer sie in der Abteilung abschließen darf, darf auch durchführen und weitermachen (Schichtwechsel)
	if !h.hasPermRec(r, k.EditPerm, k.RefType, id) && !(k.Type == "maintenance" && h.hasPermRec(r, k.DonePerm, k.RefType, id)) &&
		!boardCompleteFrom(r.Context()) && !h.completionInvolved(r, k, id) {
		completionJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": tr(lang, "Keine Berechtigung, diesen Vorgang zu bearbeiten.")})
		return k, "", false
	}
	// archiviert: ansehen (GET) geht, schreiben erst nach dem Zurückholen
	if !isWriteMethod(r.Method) {
		return k, id, true
	}
	if err := h.recordWritable(r.Context(), k.RefType, id); err != nil {
		completionJSON(w, http.StatusLocked, map[string]any{"success": false, "error": tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.")})
		return k, "", false
	}
	return k, id, true
}

func completionJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// CompletionInfoWeb: GET /complete/{type}/{id} – Daten fuer den Assistenten.
func (h *Handler) CompletionInfoWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	u := getUser(r)
	lang := ctxLang(ctx)
	title, status, err := h.completionRecord(ctx, k, id)
	if err != nil {
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": tr(lang, err.Error())})
		return
	}
	info := completionInfo{Type: k.Type, Label: tr(lang, k.Label), Title: title, Status: status, PartsURL: k.PartsAPI + id + "/pending-parts",
		RootCause: k.RootCause, CanFinish: h.canFinish(r, k, id), Departments: h.completionDepartments(ctx)}
	if target := strings.TrimSpace(r.URL.Query().Get("target")); target != "" {
		lbl, ok := completionTargetLabel(k.Type, target)
		if !ok {
			completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": tr(lang, "Diese Spalte gibt es für den Vorgang nicht.")})
			return
		}
		if target != completionTargetDone && !h.completionMoveAllowed(r, k, id) {
			completionJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": tr(lang, "Du kannst nur Vorgänge verschieben, die dir zugewiesen sind oder die du verantwortest.")})
			return
		}
		info.Target, info.TargetLabel = target, tr(lang, lbl)
	}
	if k.Type == "ticket" {
		info.Component = h.nokTicketPlace(ctx, id, lang)
	}
	if k.Type == "ticket" { // Alarm-Ticket: Ursache ist Pflicht
		_ = h.db.QueryRow(ctx, `SELECT requires_root_cause FROM tickets WHERE id = $1::uuid`, id).Scan(&info.RootCauseRequired)
	}
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(SUM(duration_min), 0)::int FROM time_entries
		WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid AND ended_at IS NOT NULL AND NOT pending`, u.ID, k.RefType, id).Scan(&info.BookedMin)
	if info.Target != "" {
		info.RecordBookedMin = h.completionRecordBooked(ctx, k, id)
	}
	var running *time.Time
	_ = h.db.QueryRow(ctx, `SELECT started_at FROM time_entries
		WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid AND ended_at IS NULL ORDER BY started_at DESC LIMIT 1`, u.ID, k.RefType, id).Scan(&running)
	start := time.Now().Add(-30 * time.Minute)
	if running != nil {
		info.RunningSince = running.Local().Format("02.01. 15:04")
		info.RunningMin = int(time.Since(*running).Minutes())
		start = *running
	}
	info.SuggestStart = start.Local().Format("2006-01-02T15:04")
	info.Colleagues = h.completionColleagues(ctx, u.ID, info.Departments)
	// Vorbelegen nur beim Abschließen: ein Verschieben auf dem Board bucht sonst jedes Mal für alle
	if assignees.Supported(k.RefType) && (info.Target == "" || info.Target == completionTargetDone) {
		for _, a := range h.assigneesOf(ctx, k.RefType, id) {
			if a.ID != u.ID {
				info.Assigned = append(info.Assigned, a.ID)
			}
		}
	}
	if info.Target == "" {
		h.completionWaitInfo(r, k, id, &info)
	}
	if info.Target == "" || info.Target == completionTargetDone {
		info.Downtime = h.completionDowntimeFor(r, k, id)
	}
	mat := h.materialView(r, k.Type, id)
	info.CanReserve, info.CanRemove, info.MaterialNote = mat.Reserve, mat.Remove, mat.Note
	if k.Type == "maintenance" && h.maint != nil {
		// Schritte aus den faelligen Checklisten des Plans (zusammengefuehrt)
		info.Checklist, _ = h.maint.Steps(h.stepContext(r), id)
		maintNeutralSteps(info.Checklist, h.constructionSight(r), tr(h.requestLang(r), constructionNeutralName))
		if len(info.Checklist) > 0 && info.Target == "" && !closedStatus[status] {
			info.CanPause = true
			if info.Pause, info.Working, err = h.maintHandover(r, id, u.ID); err != nil {
				completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
				return
			}
		}
		info.DefaultMin = h.maint.Repo().PlannedMinutes(ctx, id)
		info.Services = h.stepServiceLinks(r, info.Checklist)
		ob, err := h.completionObligationOf(ctx, id)
		if err != nil {
			completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
			return
		}
		info.Obligation = ob
	}
	if info.Target == "" || info.Target == completionTargetDone {
		if info.Tooling, err = h.completionToolingOf(r, k, id); err != nil {
			completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
			return
		}
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "data": info})
}

// completionNotifyShared: Hinweis an die Mitwirkenden eines Fertigstellens (nur Chat-Text mit Titel).
func (h *Handler) completionNotifyShared(ctx context.Context, k completionKind, id string, shared []string, text string) {
	if to := h.constructionSeers(ctx, k.RefType, id, shared); len(to) > 0 {
		h.systemNotify(ctx, to, text)
	}
}

func (h *Handler) completionColleagues(ctx context.Context, self string, depts []string) []completionColleague {
	members, merr := h.teamMembers(ctx, depts)
	rows, err := h.db.Query(ctx, `
		SELECT id::text, TRIM(first_name || ' ' || last_name), COALESCE(department, '')
		FROM users WHERE active AND NOT is_bot AND NOT is_system_user AND id <> $1::uuid
		ORDER BY department, last_name, first_name`, self)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []completionColleague
	for rows.Next() {
		var c completionColleague
		if rows.Scan(&c.ID, &c.Name, &c.Department) == nil {
			// ohne lesbare Regel niemanden ausblenden
			c.Suggested = merr != nil || members[c.ID]
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Suggested && !out[j].Suggested })
	return out
}

// completionRequest: Eingaben des Assistenten.
type completionRequest struct {
	NoParts    bool     `json:"no_parts"`
	Start      string   `json:"start"`   // YYYY-MM-DDTHH:MM (Ortszeit)
	Minutes    int      `json:"minutes"` // neue Arbeitszeit (0 = keine)
	Colleagues []string `json:"colleagues"`
	Comment    string   `json:"comment"`
	RootCause  string   `json:"root_cause"`
	Finish     bool     `json:"finish"` // false = "geht noch weiter"
	// Target: Ziel-Spalte beim Verschieben auf dem Board (Person ohne
	// work.board_move). „done“ = abschließen wie „Fertig“, eine offene Spalte
	// = nach Zeit, Mitwirkenden und Kommentar dorthin verschieben. Leer = wie bisher.
	Target string `json:"target"`
	// Wait: „Warten“ statt fertig melden – speichert wie „geht noch weiter“, Status „Wartet“
	Wait bool `json:"wait"`
	// Wait bzw. Target „Wartet“: Wiedervorlage (Pflicht) und Wartegrund
	WaitUntil  string `json:"wait_until"`
	WaitReason string `json:"wait_reason"`
	// Auftrag aus einer Prüfpflicht: Ergebnis ("ok" / "defects") und Notiz zum Nachweis
	CheckResult string `json:"check_result"`
	CheckNote   string `json:"check_note"`
	// Schärfauftrag: Ergebnis je Werkzeug; fehlt das Feld (App, KI-Zugang, Terminal), steht der Auftrag unter „Ergebnis fehlt“
	Tooling        *[]completionToolResult `json:"tooling"`
	ToolingStorage string                  `json:"tooling_storage"` // Lagerort für geschärfte Werkzeuge ohne Stammplatz
	// Störung, nur beim Fertigmelden: Stillstandszeit in Minuten (0/leer = keine, es entsteht nichts) und
	// optional der Grund aus dem Katalog der Anlage (completion_downtime.go)
	DowntimeMin    int    `json:"downtime_min"`
	DowntimeReason string `json:"downtime_reason"`
	// nOK-Ticket eines Bauteils: "replaced" = getauscht, sonst repariert
	ComponentOutcome string `json:"component_outcome"`
	// Wartung: abschließen, obwohl andere noch daran arbeiten (Rückfrage others_open)
	CloseOthers bool `json:"close_others"`

	action string // Wartung aus der App: Maßnahme, die erst mit dem Abschluss gespeichert wird (CompleteTaskInput.Action)
}

// completionProposedKey: nur der KI-Zugang setzt ihn (mcpFinish) – er hat die Zeit schon geprüft und schlägt sie
// nach dem Abschluss vor. Aus einer Anfrage von außen lässt er sich nicht setzen.
type completionProposedKey struct{}

func completionTimeProposed(ctx context.Context) bool {
	v, _ := ctx.Value(completionProposedKey{}).(bool)
	return v
}

// validateCompletion prueft die Eingaben ohne Datenbank.
func validateCompletion(in *completionRequest, parts int, booked int, running bool) error {
	in.Comment = strings.TrimSpace(in.Comment)
	if len([]rune(in.Comment)) < 3 {
		return uiError("Bitte kurz beschreiben, was gemacht wurde (Kommentar).")
	}
	if in.Minutes < 0 || in.Minutes > 24*60 {
		return uiError("Die Arbeitszeit muss zwischen 1 Minute und 24 Stunden liegen.")
	}
	if in.Finish && parts == 0 && !in.NoParts {
		return uiError("Bitte das verwendete Material erfassen oder „Kein Material verwendet“ bestätigen.")
	}
	session := running || in.Minutes > 0
	if !session && booked == 0 {
		return uiError("Bitte die Arbeitszeit erfassen.")
	}
	if len(in.Colleagues) > 0 && !session {
		return uiError("Für die Mitarbeitenden bitte die gemeinsame Arbeitszeit angeben.")
	}
	if len(in.Colleagues) > 50 {
		return uiError("Zu viele Mitarbeitende ausgewählt.")
	}
	return nil
}

func (h *Handler) completionPendingParts(ctx context.Context, k completionKind, id string) (int, error) {
	switch k.Type {
	case "ticket":
		p, err := h.tickets.GetPendingParts(ctx, id)
		return len(p), err
	case "fault":
		p, err := h.faults.GetPendingParts(ctx, id)
		return len(p), err
	case "task":
		p, err := h.tasks.GetPendingParts(ctx, id)
		return len(p), err
	case "maintenance":
		p, err := h.maint.GetPendingParts(ctx, id)
		return len(p), err
	}
	return 0, nil
}

func (h *Handler) completionAddAction(ctx context.Context, k completionKind, id, text, uid string) error {
	var err error
	switch k.Type {
	case "ticket":
		_, err = h.tickets.AddAction(ctx, id, text, uid)
	case "fault":
		_, err = h.faults.AddAction(ctx, id, text, uid)
	case "task":
		_, err = h.tasks.AddAction(ctx, id, text, uid)
	case "maintenance":
		_, err = h.maint.AddAction(ctx, id, text, uid)
	}
	return err
}

func (h *Handler) completionFinish(ctx context.Context, k completionKind, id string, in *completionRequest, uid string, sessionMin int) error {
	switch k.Type {
	case "ticket":
		return h.tickets.Resolve(ctx, id, in.Comment, in.RootCause, uid, in.NoParts)
	case "fault":
		return h.faults.Resolve(ctx, id, in.Comment, in.RootCause, uid, in.NoParts)
	case "task":
		return h.tasks.Resolve(ctx, id, in.Comment, in.RootCause, uid, in.NoParts)
	case "maintenance":
		return h.maint.CompleteTaskValidated(ctx, id, uid, &maintenance.CompleteTaskInput{Notes: in.Comment, Action: in.action, DurationMin: sessionMin,
			CheckResult: in.CheckResult, CheckNote: in.CheckNote, RefuseOthers: !in.CloseOthers}, in.NoParts)
	}
	return nil
}

// closeErrText: Fehler beim Abschließen für die Anzeige – bei Wartungen ohne das Präfix der Eingabefehler,
// nie der Wortlaut der Datenbank; Ablehnungen aus Auslösern behalten ihren Text.
func (h *Handler) closeErrText(r *http.Request, err error) string {
	if maintenance.IsInputError(err) {
		err = errors.New(maintenance.InputMessage(err))
	}
	return h.errText(r, err)
}

// CompletionWeb: POST /complete/{type}/{id} – Assistent ausfuehren.
func (h *Handler) CompletionWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	u := getUser(r)
	lang := ctxLang(ctx)
	var in completionRequest
	var status string             // gelesener Status des Vorgangs
	moved := false                // Board/„Warten“: Status schon geändert (vor dem Buchen)
	var moveTo string             // Status, auf den vor dem Buchen gewechselt wird
	var booking completionBooking // in dieser Anfrage gebuchte Zeit (für die Rücknahme)
	fail := func(code int, err error) {
		// Speichern gescheitert: in dieser Anfrage gebuchte Zeit zurücknehmen, damit
		// ein erneutes Absenden sie nur einmal bucht
		kept, undoFailed := h.completionUndoBooking(ctx, &booking, k.Type, id) // eigener Kontext: die Anfrage kann abgebrochen sein
		if moved {
			// Buchen gescheitert: Verschieben zurücknehmen (bedingt – nur wenn der
			// Vorgang noch in der Ziel-Spalte steht)
			if rerr := h.workSetStatusFrom(context.WithoutCancel(ctx), k.Type, id, moveTo, status, u.ID, "Statuswechsel zurückgenommen (Speichern fehlgeschlagen)"); rerr != nil {
				componentLog("arbeitsbereich").Warn().Err(rerr).Str("art", k.Type).Str("id", id).Msg("assistent: verschieben zurücknehmen")
			}
			moved = false
		}
		msg := h.closeErrText(r, err)
		if len(kept) > 0 {
			msg += " " + tr(lang, "Nicht zurückgenommen (inzwischen bestätigt oder geändert): Zeit von %s.", strings.Join(kept, ", "))
		}
		if undoFailed {
			msg += " " + tr(lang, "Die gebuchte Zeit konnte nicht zurückgenommen werden – bitte die Zeitbuchungen prüfen.")
		}
		completionJSON(w, code, map[string]any{"success": false, "error": msg})
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, h.completionBodyLimit(ctx, k, id)))
	if err := json.Unmarshal(body, &in); err != nil {
		fail(http.StatusBadRequest, uiError("ungültige Daten"))
		return
	}
	ctx = tickets.WithComponentOutcome(ctx, in.ComponentOutcome)
	in.Target = strings.TrimSpace(in.Target)
	var targetDE string // Name der Ziel-Spalte (deutsch, für den Verlauf)
	if in.Target != "" {
		lbl, ok := completionTargetLabel(k.Type, in.Target)
		if !ok {
			fail(http.StatusBadRequest, uiError("Diese Spalte gibt es für den Vorgang nicht."))
			return
		}
		targetDE = lbl
		in.Finish = in.Target == completionTargetDone // Material nur beim Abschluss
		// offene Spalte: dieselbe Regel wie auf dem Board (work_move.go) – sonst ließe
		// sie sich mit einem direkten Aufruf des Assistenten umgehen
		if !in.Finish && !h.completionMoveAllowed(r, k, id) {
			fail(http.StatusForbidden, uiError("Du kannst nur Vorgänge verschieben, die dir zugewiesen sind oder die du verantwortest."))
			return
		}
	}
	moveTo = in.Target
	if in.Wait {
		if in.Target != "" || !waitKinds[k.Type] {
			fail(http.StatusBadRequest, uiError("ungültige Daten"))
			return
		}
		if !h.completionMayWait(r, k, id) {
			fail(http.StatusForbidden, uiError("Keine Berechtigung, diesen Vorgang zu bearbeiten."))
			return
		}
		in.Finish = false // nichts wird abgeschlossen
	}
	var wait waitSpec
	if in.Wait || in.Target == waitStatus {
		var werr error
		if wait, werr = parseWait(in.WaitUntil, in.WaitReason, true, time.Now()); werr != nil {
			fail(http.StatusBadRequest, werr)
			return
		}
	}
	if in.Finish && !h.canFinish(r, k, id) {
		fail(http.StatusForbidden, uiError("Keine Berechtigung, diesen Vorgang abzuschließen."))
		return
	}
	// Ein Vorgang nacheinander (dieselbe Sperre wie das Board): zwei gleichzeitige
	// Anfragen würden sonst beide Zeit und Kommentar buchen, aber nur eine verschieben
	// oder abschließen. Status-Prüfung, Buchen und Statuswechsel laufen unter der Sperre.
	mu := workMoveLock(k.Type, id)
	mu.Lock()
	defer mu.Unlock()
	title, st, err := h.completionRecord(ctx, k, id)
	status = st
	if err != nil {
		fail(http.StatusNotFound, err)
		return
	}
	if closedStatus[status] {
		fail(http.StatusConflict, uiError("Der Vorgang ist bereits abgeschlossen."))
		return
	}
	// Anstehende Wartung (vor dem Vorlauf): wie auf dem Board (work_move.go) nicht
	// in eine offene Spalte verschieben – sonst ginge es mit einem direkten Aufruf
	if k.Type == "maintenance" && in.Target != "" && !in.Finish {
		rec, err := h.workMoveLoad(ctx, workKinds["maintenance"], id)
		if err != nil {
			fail(http.StatusNotFound, uiError("Vorgang nicht gefunden"))
			return
		}
		if rec.Upcoming {
			fail(http.StatusConflict, uiError("Anstehende Wartungen lassen sich nicht verschieben."))
			return
		}
	}
	if in.Target != "" && !in.Finish && status == in.Target {
		completionJSON(w, http.StatusConflict, map[string]any{"success": false, "error": tr(lang, "Der Vorgang steht schon in „%s“.", tr(lang, targetDE))})
		return
	}
	if in.Wait {
		rec, err := h.workMoveLoad(ctx, workKinds[k.Type], id)
		if err != nil {
			fail(http.StatusNotFound, uiError("Vorgang nicht gefunden"))
			return
		}
		if rec.Upcoming {
			fail(http.StatusConflict, uiError("Anstehende Wartungen lassen sich nicht verschieben."))
			return
		}
		if status != waitStatus {
			moveTo = waitStatus
		}
	}
	if k.Type == "maintenance" && h.maint != nil {
		if in.Finish && !in.CloseOthers {
			others, err := h.maintOthersWorking(r, id, u.ID)
			if err != nil {
				fail(http.StatusInternalServerError, err)
				return
			}
			if len(others) > 0 { // nichts gespeichert; die Seite fragt nach und sendet mit close_others
				completionJSON(w, http.StatusConflict, map[string]any{"success": false, "others_open": others, "error": tr(lang, msgOthersWorking)})
				return
			}
		}
		if !in.Finish && !in.Wait && in.Target == "" {
			list, err := h.maintHasChecklist(ctx, id)
			if err != nil {
				fail(http.StatusInternalServerError, err)
				return
			}
			if list {
				fail(http.StatusBadRequest, uiError("Bitte „Unterbrechen“ nutzen – dann sieht die nächste Person, wo es weitergeht."))
				return
			}
		}
	}
	parts, err := h.completionPendingParts(ctx, k, id)
	if err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	var booked int
	_ = h.db.QueryRow(ctx, `SELECT COALESCE(SUM(duration_min), 0)::int FROM time_entries
		WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid AND ended_at IS NOT NULL AND NOT pending`, u.ID, k.RefType, id).Scan(&booked)
	if booked == 0 && in.Target != "" {
		// Board: Zeit ist Pflicht nur, wenn auf dem Vorgang noch keine gebucht ist
		booked = h.completionRecordBooked(ctx, k, id)
	}
	var runID string
	var runStart time.Time
	var runDur *int
	_ = h.db.QueryRow(ctx, `SELECT id::text, started_at, duration_min FROM time_entries
		WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid AND ended_at IS NULL ORDER BY started_at DESC LIMIT 1`, u.ID, k.RefType, id).Scan(&runID, &runStart, &runDur)
	if completionTimeProposed(ctx) { // KI-Zugang: Die Zeit wartet als Vorschlag, hier wird keine gebucht
		if runID != "" {
			fail(http.StatusConflict, uiError("Auf dem Vorgang läuft noch deine Zeit – bitte zuerst im PDH stoppen."))
			return
		}
		booked = max(booked, 1)
	}
	if err := validateCompletion(&in, parts, booked, runID != ""); err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	var obligation *completionObligation // Auftrag aus einer Prüfpflicht
	if k.Type == "maintenance" && in.Finish {
		if err := h.completionChecklistDone(ctx, id); err != nil {
			fail(http.StatusBadRequest, err)
			return
		}
		// vor dem Buchen: ohne Ergebnis der Prüfung kein Abschluss
		if obligation, err = h.completionObligationOf(ctx, id); err != nil {
			fail(http.StatusInternalServerError, err)
			return
		}
		if obligation != nil && !validCheckResult(in.CheckResult) {
			fail(http.StatusBadRequest, uiError("Bitte das Ergebnis der Prüfung wählen (in Ordnung oder Mängel)."))
			return
		}
	}
	// Alarm-Ticket ohne Ursache: abweisen, bevor Zeit oder Maßnahme gespeichert wird
	if k.Type == "ticket" && in.Finish {
		if err := h.tickets.RequireRootCause(ctx, id, in.RootCause); err != nil {
			fail(http.StatusBadRequest, err)
			return
		}
	}
	tools, err := h.completionToolingCheck(r, k, id, &in)
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	crew := crewOf(ctx) // Team-Gerät: die übrigen Gewählten bekommen dieselbe Zeit, sofort gültig (app_crew.go)
	colleagues, names, err := h.completionValidColleagues(ctx, append(crewIDs(crew.others()), in.Colleagues...), u.ID)
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	// Störung: Stillstandszeit vor dem ersten Schreiben prüfen (completion_downtime.go)
	dtPlan, dtCode, dtErr := h.completionDowntimeCheck(r, k, id, &in)
	if dtErr != nil {
		fail(dtCode, dtErr)
		return
	}

	// ── Zeit planen und vorab prüfen (Zeit 1) ──
	// Vor dem Verschieben und vor jedem Schreiben: Überschneidet sich die eigene Zeit oder die einer
	// Kollegin/eines Kollegen mit einer anderen Buchung, kommt der Satz (409) und nichts wird geschrieben.
	// Ausnahme laufende Uhr: Dort prüft erst die Schreibstelle (gekürzte Strecke), fail() nimmt zurück.
	tw := h.timeWriter()
	desc := k.Label + ": " + title
	viaNote := h.terminalViaNote(r) // am Terminal gewählt, nicht selbst angemeldet (terminal_vorgaenge.go)
	if viaNote != "" {
		desc += " – " + viaNote
	}
	now := time.Now()
	var start, end time.Time
	switch {
	case runID != "":
		// Die laufende Uhr endet jetzt, auf die freie Lücke gekürzt – welche Strecke das ist, weiß erst tw.Stop.
		// Keine Vorprüfung mit runStart–now (die wäre länger als das Gebuchte und lehnte zu Unrecht ab): Die
		// Mitwirkenden prüft die Schreibstelle beim Anlegen mit der tatsächlich gebuchten Strecke; lehnt sie
		// ab, nimmt fail() die Uhr (Reopen) und ein Verschieben zurück.
	case in.Minutes > 0:
		start = now.Add(-time.Duration(in.Minutes) * time.Minute)
		if t, e := time.ParseInLocation("2006-01-02T15:04", in.Start, time.Local); e == nil {
			start = t
		}
		end = start.Add(time.Duration(in.Minutes) * time.Minute)
		// Nachtragen vor dem laufenden Monat (0.82.164): dieselbe Grenze wie bei /time.
		// Die letzten 24 h bleiben offen (Nachtschicht am Monatsersten).
		if start.Before(correctMonthStart()) && now.Sub(start) > 24*time.Hour {
			if h.ownTimeLocked(r, timeEntryCur{UserID: u.ID, RefType: k.RefType, RefID: id}, start) {
				fail(http.StatusForbidden, uiError(msgOwnTimeMonth))
				return
			}
			for _, c := range colleagues {
				if m := crew.member(c); m != nil {
					if h.ownTimeLocked(asMember(r, m), timeEntryCur{UserID: c, RefType: k.RefType, RefID: id}, start) {
						fail(http.StatusForbidden, uiError(msgOwnTimeMonth))
						return
					}
					continue
				}
				if !h.mayEditOtherTime(r, timeEntryCur{UserID: c, RefType: k.RefType, RefID: id}) {
					fail(http.StatusForbidden, uiError(msgOtherTimeMonth))
					return
				}
			}
		}
		if err := tw.Check(ctx, h.db, timecheck.Entry{UserID: u.ID, RefType: k.RefType, RefID: id, StartedAt: start, EndedAt: &end},
			timecheck.Opts{Mode: timecheck.Strict, ActorID: u.ID}); err != nil {
			fail(timeWriteStatus(err), err)
			return
		}
	}
	if !start.IsZero() {
		for _, c := range colleagues {
			e := timecheck.Entry{UserID: c, RefType: k.RefType, RefID: id, StartedAt: start, EndedAt: &end}
			if !crew.has(c) {
				e.Pending, e.PendingFrom = true, u.ID
			}
			if err := tw.Check(ctx, h.db, e,
				timecheck.Opts{Mode: timecheck.Strict, ActorID: u.ID}); err != nil {
				fail(timeWriteStatus(err), err)
				return
			}
		}
	}

	// freier Tag als Wiedervorlage: Rückfrage vor jeder Änderung (Rechte sind geprüft)
	if (in.Wait || moveTo == waitStatus) && !h.askWait(w, r, k.Type, id, &wait) {
		return
	}
	// ── Board und „Warten“: erst bedingt den Status wechseln, dann buchen ──
	// Hat inzwischen jemand anderes den Status geändert, wird nichts gebucht.
	// Scheitert das Buchen danach, nimmt fail() das Verschieben zurück.
	if !in.Finish && moveTo != "" {
		if err := h.completionSetStatus(ctx, k, id, status, moveTo, u.ID); err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, errCompletionStatusChanged) {
				code = http.StatusConflict
			}
			fail(code, err)
			return
		}
		moved = true
		if moveTo == waitStatus {
			if err := h.setWait(ctx, k.Type, id, wait, u.ID); err != nil {
				fail(http.StatusInternalServerError, err)
				return
			}
		}
	}

	// ── Zeit: laufenden Timer stoppen oder neuen Eintrag anlegen (über die Schreibstelle) ──
	// Jede Transaktion sperrt zuerst die Person (timecheck), dann ihre Zeilen – nie umgekehrt.
	var note string     // Hinweis zur eigenen Zeit (gekürzt, nicht gebucht, als Kette beendet)
	var ownEntry string // eigene Zeitbuchung dieser Anfrage (Abschnitt der Wartung)
	switch {
	case runID != "":
		var res timecheck.Result
		err := tw.InTx(ctx, func(tx pgx.Tx) error {
			var err error
			res, err = tw.Stop(ctx, tx, runID, u.ID, now) // Stopp von Hand: volle Dauer, auf die freie Lücke
			return err
		})
		if errors.Is(err, timecheck.ErrNotRunning) || errors.Is(err, timecheck.ErrNotFound) {
			// Die Uhr hat inzwischen jemand anderes gestoppt (zweite Anfrage) – nicht mit
			// fremdem Stand weiterspeichern.
			fail(http.StatusConflict, errors.New(tr(lang, "Inzwischen geändert – bitte die Seite neu laden.")))
			return
		}
		if err != nil {
			fail(timeWriteStatus(err), err)
			return
		}
		booking.people = append(booking.people, u.ID)
		booking.stoppedRun, booking.stoppedEnd, booking.stoppedDur = runID, *res.EndedAt, runDur
		start, end = res.StartedAt, *res.EndedAt // tatsächlich gebucht – gilt auch für die Mitwirkenden
		h.timeTitles(ctx, &res)
		note, ownEntry = timeNote(lang, res), runID
	case in.Minutes > 0:
		eid, bs, be, err := h.insertTimeEntryID(ctx, u.ID, k.RefType, id, desc, start, end, "", u.ID)
		if err != nil {
			fail(timeWriteStatus(err), err)
			return
		}
		ownEntry = eid
		booking.add(u.ID, eid, false, desc, bs, be) // gespeicherte Werte (Mikrosekunden), nicht die der Eingabe
	}
	sessionMin := 0
	if !start.IsZero() {
		sessionMin = int(end.Sub(start).Minutes())
	}

	// ── Mitarbeitende: gleicher Zeitraum, unbestaetigt ──
	// (Benachrichtigung erst, wenn auch der Kommentar gespeichert ist). Blieb von der eigenen Uhr keine Zeit
	// (schon anders gebucht), gibt es nichts zu teilen.
	me := strings.TrimSpace(u.FirstName + " " + u.LastName)
	shared := colleagues
	if start.IsZero() || !end.After(start) {
		shared = nil
	}
	for _, c := range shared {
		cdesc, from := desc+" (eingetragen von "+me+")", u.ID
		if crew.has(c) {
			cdesc, from = desc+" (Team-Gerät)", ""
		}
		eid, bs, be, err := h.insertTimeEntryID(ctx, c, k.RefType, id, cdesc, start, end, from, u.ID)
		if err != nil {
			fail(timeWriteStatus(err), err)
			return
		}
		booking.add(c, eid, from != "", cdesc, bs, be)
	}
	withNote := func(msg string) string {
		if note == "" {
			return msg
		}
		return msg + " " + note
	}

	// ── Kommentar als Massnahme ──
	action := actionnote.Append(in.Comment, viaNote, names)
	if err := h.completionAddAction(ctx, k, id, action, u.ID); err != nil {
		fail(http.StatusInternalServerError, err)
		return
	}
	// Zeit, Mitwirkende und Kommentar sind gespeichert – ab hier nichts mehr zurücknehmen
	h.crewTextOpen(ctx, crew, &booking, u.ID)
	booking = completionBooking{}
	shared = slices.DeleteFunc(slices.Clone(shared), crew.has) // am Team-Gerät ist jeder selbst dabei
	if len(shared) > 0 {
		h.completionNotifyShared(ctx, k, id, shared, fmt.Sprintf("⏱ %s hat dich bei %s „%s“ als beteiligt eingetragen: %s–%s (%s). Bitte in der Zeiterfassung bestätigen: /time",
			me, k.Label, title, start.Local().Format("02.01. 15:04"), end.Local().Format("15:04"), durationText(sessionMin)))
	}

	if k.Type == "maintenance" && !in.Finish && ownEntry != "" { // Zeit ist gebucht: der eigene Abschnitt endet damit
		mine, err := h.maintEndOwn(context.WithoutCancel(ctx), id, u.ID, maintOwnTime{Entry: ownEntry, RunStart: runStart}, now)
		if err != nil {
			componentLog("wartung").Warn().Err(err).Str("id", id).Msg("eigenen abschnitt beenden")
		}
		note = joinText(note, mine.ownText(lang))
	}
	if in.Wait {
		moved = false     // Zeit und Kommentar gespeichert: nichts mehr zurücknehmen
		if moveTo == "" { // wartet schon: nur Termin und Grund („Weiter warten“)
			if err := h.setWait(ctx, k.Type, id, wait, u.ID); err != nil {
				completionJSON(w, http.StatusOK, map[string]any{"success": true, "closed": false,
					"warning": tr(lang, "Gespeichert, aber die Wiedervorlage wurde nicht geändert: %s", h.closeErrText(r, err))})
				return
			}
		}
		h.addHistory(ctx, historyRef(k.Type), id, "work", "", "", "", "Arbeitsschritt erfasst (wartet)", u.ID)
		if !h.terminalCompletionNote(r, k, id, waitStatus) && boardCompleteFrom(ctx) {
			h.logBoardWait(context.WithoutCancel(ctx), k.Type, id, in.Comment, u.ID, wait.Until)
		}
		completionJSON(w, http.StatusOK, map[string]any{"success": true, "closed": false, "status": waitStatus,
			"message": withNote(tr(lang, "Arbeitsschritt gespeichert.") + " " + tr(lang, "Wartet – Wiedervorlage am %s.", wait.Until.Format("02.01.2006")))})
		return
	}
	if moved {
		// Board: verschoben (oben, bedingt), Zeit, Mitwirkende und Kommentar gespeichert
		moved = false
		h.addHistory(ctx, historyRef(k.Type), id, "work", "", "", "", "Arbeitsschritt erfasst, auf dem Board nach „"+targetDE+"“ verschoben", u.ID)
		h.terminalCompletionNote(r, k, id, "in_progress")
		completionJSON(w, http.StatusOK, map[string]any{"success": true, "closed": false, "moved": true, "status": in.Target,
			"message": withNote(tr(lang, "Nach „%s“ verschoben.", tr(lang, targetDE)))})
		return
	}
	if !in.Finish {
		_, _ = h.completionInProgress(ctx, k, id)
		h.addHistory(ctx, historyRef(k.Type), id, "work", "", "", "", "Arbeitsschritt erfasst (geht noch weiter)", u.ID)
		h.terminalCompletionNote(r, k, id, "in_progress")
		completionJSON(w, http.StatusOK, map[string]any{"success": true, "closed": false, "message": withNote(tr(lang, "Arbeitsschritt gespeichert – der Vorgang bleibt in Bearbeitung."))})
		return
	}
	if err := h.completionFinish(ctx, k, id, &in, u.ID, sessionMin); err != nil {
		// Zeit, Material-Vormerkung und Kommentar sind gespeichert – nur der Abschluss fehlt
		completionJSON(w, http.StatusOK, map[string]any{"success": true, "closed": false, "warning": tr(lang, "Gespeichert, aber noch nicht abgeschlossen: %s", h.closeErrText(r, err))})
		return
	}
	if k.Type == "maintenance" { // Abschnitte beenden; scheitert das, holt es der Lauf nach (maint_session_job.go)
		note = joinText(note, h.maintFinishSessions(ctx, k, id, title, maintOwnTime{Entry: ownEntry, RunStart: runStart, Proposed: completionTimeProposed(ctx)}, u))
	}
	if boardCompleteFrom(ctx) && !h.terminalCompletionNote(r, k, id, "resolved") {
		h.logBoardCompletion(context.WithoutCancel(ctx), k.Type, id, in.Comment, u.ID)
	}
	msg := tr(lang, "%s abgeschlossen.", tr(lang, k.Label))
	if k.Type == "maintenance" {
		if next := h.maintNextTerm(ctx, id); next != nil {
			msg += " " + nextTermText(lang, next)
		}
		// Generalüberholung: die Wartung darf fertig sein, das Projekt wird von Hand abgeschlossen
		if h.overhaulProjectOpen(r, id) {
			msg += " " + tr(lang, "Das Projekt der Generalüberholung ist noch offen – bitte dort von Hand abschließen.")
		}
	}
	// Stillstandszeit der Störung: Ende = jetzt; scheitert das Anlegen, bleibt die Fertigmeldung gültig (Hinweis)
	dtOK, dtText := h.completionDowntimeCreate(context.WithoutCancel(ctx), lang, dtPlan, id, u.ID, time.Now())
	if dtOK {
		msg += " " + dtText
	}
	out := map[string]any{"success": true, "closed": true, "message": withNote(msg)}
	if !dtOK && dtText != "" {
		out["warning"] = dtText
	}
	if warn := h.completionToolingBook(r, lang, tools); warn != "" {
		out["warning"] = warn
	}
	if min := h.scanJumpStart(w, r); min > 0 { // über den QR-Sprung begonnene Sitzung: Abmeldung nach min Minuten
		out["logout_min"] = min
	}
	if obligation != nil {
		out["check"] = h.completionCheckFollowUp(r, obligation, in.CheckResult)
	}
	completionJSON(w, http.StatusOK, out)
}

// completionInProgress setzt einen offenen Vorgang auf „in Bearbeitung“
// (Assistent „geht noch weiter“, App „Annehmen“); changed: Status wurde geändert.
func (h *Handler) completionInProgress(ctx context.Context, k completionKind, id string) (changed bool, err error) {
	return completionInProgressOn(ctx, h.db, k, id)
}

// completionInProgressOn: über den Vorrat oder in einer laufenden Transaktion.
func completionInProgressOn(ctx context.Context, q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}, k completionKind, id string) (changed bool, err error) {
	tag, err := q.Exec(ctx, fmt.Sprintf(`UPDATE %s SET status = 'in_progress', updated_at = NOW()
		WHERE id = $1::uuid AND status::text IN ('open','detected','analyzing','pending')`, k.Table), id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// errCompletionStatusChanged: der Status wurde zwischen Lesen und Verschieben
// von jemand anderem geändert.
var errCompletionStatusChanged = uiError("Der Vorgang wurde inzwischen geändert – bitte die Seite neu laden.")

// completionSetStatus verschiebt einen offenen Vorgang in eine andere offene
// Spalte (Board mit Abfrage). Bedingt in einem Schritt: nur wenn der Status noch
// „from“ ist (workSetStatusFrom, kein zweites, unbedingtes Update); danach Verlauf
// und Abgleich mit verknüpften Vorgängen. Ein Fehler heißt: nichts verschoben.
func (h *Handler) completionSetStatus(ctx context.Context, k completionKind, id, from, to, uid string) error {
	err := h.workSetStatusFrom(ctx, k.Type, id, from, to, uid, "Status geändert")
	if errors.Is(err, errWorkMoveChanged) {
		return errCompletionStatusChanged
	}
	return err
}

// completionValidColleagues: nur aktive, echte Benutzer (nicht man selbst).
func (h *Handler) completionValidColleagues(ctx context.Context, ids []string, self string) ([]string, []string, error) {
	var valid, names []string
	seen := map[string]bool{}
	for _, id := range ids {
		if id == self || seen[id] || !uuidInPathRe.MatchString(id) {
			continue
		}
		seen[id] = true
		var name string
		if err := h.db.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid AND active AND NOT is_bot`, id).Scan(&name); err != nil {
			return nil, nil, uiError("Ein ausgewählter Mitarbeiter wurde nicht gefunden.")
		}
		valid = append(valid, id)
		names = append(names, name)
	}
	return valid, names, nil
}

// insertTimeEntryID legt über die Schreibstelle (timecheck, Strict) einen abgeschlossenen Zeiteintrag an und
// liefert seine Kennung samt Beginn und Ende, wie die Schreibstelle sie gespeichert hat (Mikrosekunden – der
// Assistent nimmt die Zeile zurück, wenn das Speichern danach scheitert, und vergleicht mit genau diesen Werten).
// Überschneidet sich die Zeit mit einer anderen Buchung der Person, kommt die Ablehnung mit dem Satz (actor ≠
// userID: mit dem Namen).
func (h *Handler) insertTimeEntryID(ctx context.Context, userID, refType, refID, desc string, start, end time.Time, pendingFrom, actor string) (id string, savedStart, savedEnd time.Time, err error) {
	tw := h.timeWriter()
	err = tw.InTx(ctx, func(tx pgx.Tx) error {
		res, err := tw.Create(ctx, tx, timecheck.Entry{UserID: userID, RefType: refType, RefID: refID, Description: desc,
			StartedAt: start, EndedAt: &end, Pending: pendingFrom != "", PendingFrom: pendingFrom},
			timecheck.Opts{Mode: timecheck.Strict, ActorID: actor})
		if err != nil {
			return err
		}
		id, savedStart = res.ID, res.StartedAt
		if res.EndedAt != nil {
			savedEnd = *res.EndedAt
		}
		return nil
	})
	if err != nil {
		return "", time.Time{}, time.Time{}, err
	}
	return id, savedStart, savedEnd, nil
}

// completionBooking: Zeit, die der Assistent in einer Anfrage gebucht hat –
// neue Einträge (eigene und der Mitwirkenden) und ein dabei gestoppter Timer.
type completionBooking struct {
	entries    []completionEntry
	people     []string // Personen der Buchungen – die Rücknahme sperrt sie in fester Reihenfolge
	stoppedRun string
	stoppedEnd time.Time
	stoppedDur *int
}

// completionEntry: eine gebuchte Zeile, wie sie geschrieben wurde (die Rücknahme nimmt nur unveränderte zurück).
// Eine Tätigkeit setzt der Assistent nie – ist an der Zeile eine gesetzt, gilt sie als geändert.
type completionEntry struct {
	id, user   string
	pending    bool
	desc       string
	start, end time.Time
}

// add merkt eine gebuchte Zeile samt Person, so wie die Schreibstelle sie gespeichert hat.
func (b *completionBooking) add(user, id string, pending bool, desc string, start, end time.Time) {
	b.people = append(b.people, user)
	b.entries = append(b.entries, completionEntry{id: id, user: user, pending: pending, desc: desc, start: start, end: end})
}

// completionUndoTimeout: Zeitlimit der Rücknahme (eigener Kontext – die Anfrage kann schon abgebrochen sein).
const completionUndoTimeout = 15 * time.Second

// completionUndoBooking nimmt die in dieser Anfrage gebuchte Zeit über die Schreibstelle zurück: neue
// Einträge löschen (Delete), den gestoppten Timer wieder laufen lassen (Reopen – nur wenn sein Ende noch
// das vom Assistenten gesetzte ist). Eine Transaktion: erst alle betroffenen Personen in fester
// Reihenfolge sperren, dann die Zeilen. Zurückgenommen wird nur eine Zeile, die noch so ist wie gebucht
// (Beginn, Ende, Beschreibung, keine Tätigkeit, unbestätigt bzw. bestätigt) – hat ein Mitwirkender seine
// Buchung inzwischen bestätigt oder wurde sie geändert, bleibt sie stehen; die Namen dieser Personen kommen
// zurück (für den Fehlertext). Läuft mit eigenem, begrenztem Kontext. Fehler werden protokolliert; failed sagt,
// dass die Rücknahme (ganz oder ein Schritt davon) gescheitert ist – die Antwort sagt es dann. Danach ist
// booking leer.
func (h *Handler) completionUndoBooking(ctx context.Context, b *completionBooking, typ, id string) (kept []string, failed bool) {
	if b == nil || (len(b.entries) == 0 && b.stoppedRun == "") {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), completionUndoTimeout)
	defer cancel()
	lg := componentLog("arbeitsbereich")
	tw := h.timeWriter()
	err := tw.InTx(ctx, func(tx pgx.Tx) error {
		kept, failed = nil, false
		if err := timeLockPeople(ctx, tx, b.people); err != nil {
			return err
		}
		for _, en := range b.entries {
			// unter der Sperre der Person: jede Änderung (auch Bestätigen) geht durch dieselbe Sperre
			var pending, hasActivity bool
			var st time.Time
			var et *time.Time
			var desc string
			err := tx.QueryRow(ctx, `SELECT pending, started_at, ended_at, COALESCE(description, ''), activity_id IS NOT NULL
				FROM time_entries WHERE id = $1::uuid`, en.id).Scan(&pending, &st, &et, &desc, &hasActivity)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if pending != en.pending || !st.Equal(en.start) || et == nil || !et.Equal(en.end) || desc != en.desc || hasActivity {
				var name string
				_ = tx.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid`, en.user).Scan(&name)
				if name == "" {
					name = "?"
				}
				if !slices.Contains(kept, name) {
					kept = append(kept, name)
				}
				continue
			}
			if _, err := tw.Delete(ctx, tx, en.id, ""); err != nil && !errors.Is(err, timecheck.ErrNotFound) {
				failed = true
				lg.Warn().Err(err).Str("art", typ).Str("id", id).Msg("assistent: gebuchte zeit zurücknehmen")
			}
		}
		if b.stoppedRun != "" {
			// Datenbank speichert Mikrosekunden: Reopen vergleicht das Ende mit 1 ms Spielraum
			if err := tw.Reopen(ctx, tx, b.stoppedRun, b.stoppedEnd, b.stoppedDur); err != nil {
				failed = true
				lg.Warn().Err(err).Str("art", typ).Str("id", id).Msg("assistent: timer wieder starten")
			}
		}
		return nil
	})
	if err != nil {
		// nichts zurückgenommen (zurückgerollt): ob Zeilen inzwischen geändert waren, ist dann ohne Belang
		kept, failed = nil, true
		lg.Warn().Err(err).Str("art", typ).Str("id", id).Msg("assistent: gebuchte zeit zurücknehmen")
	}
	*b = completionBooking{}
	return kept, failed
}

// TimeConfirmWeb: POST /time/{id}/confirm – eigenen unbestaetigten Eintrag bestaetigen.
func (h *Handler) TimeConfirmWeb(w http.ResponseWriter, r *http.Request) {
	// über die Schreibstelle der Zeiterfassung (Zeit 1): nur die eigene, unbestätigte Buchung
	tw := h.timeWriter()
	err := tw.InTx(r.Context(), func(tx pgx.Tx) error {
		return tw.Confirm(r.Context(), tx, chi.URLParam(r, "id"), getUser(r).ID)
	})
	if errors.Is(err, timecheck.ErrNotFound) {
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Eintrag nicht gefunden"})
		return
	}
	if err != nil {
		code, msg := h.timeFail(r, err)
		completionJSON(w, code, map[string]any{"success": false, "error": msg})
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true})
}

// CompletionSettingsWeb: POST /core/settings/completion (Abteilungen)
func (h *Handler) CompletionSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permManageRoles) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	var parts []string
	for _, d := range strings.Split(r.FormValue("departments"), ",") {
		if d = strings.TrimSpace(d); d != "" && len([]rune(d)) <= 60 {
			parts = append(parts, d)
		}
	}
	notice := "Abteilungen der Instandhaltung gespeichert."
	if err := h.setAppSetting(r.Context(), keyCompletionDepartments, strings.Join(parts, ", ")); err != nil {
		notice = "Fehler: " + err.Error()
	}
	http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=abschluss&notice="+url.QueryEscape(notice)), http.StatusSeeOther)
}

// completionChecklistDone: vor „Fertig“ muessen alle Pflichtpunkte erfasst
// sein (die Werte speichert der Assistent je Schritt sofort).
func (h *Handler) completionChecklistDone(ctx context.Context, taskID string) error {
	if h.maint == nil {
		return nil
	}
	if err := h.maint.Repo().EnsureSteps(ctx, taskID); err != nil {
		return err
	}
	missing, err := h.maint.Repo().MissingRequired(ctx, taskID)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return uiError("Bitte zuerst die Checkliste ausfüllen: " + strings.Join(missing, ", "))
	}
	return nil
}

// CompletionStepWeb: POST /complete/maintenance/{id}/steps/{stepID} {value, done}
// – ein Checklistenpunkt, sofort gespeichert (auch per Karte am Leitstand).
func (h *Handler) CompletionStepWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	lang := ctxLang(r.Context())
	if k.Type != "maintenance" || h.maint == nil {
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": tr(lang, "unbekannter Vorgang")})
		return
	}
	var in struct {
		Value   string `json:"value"`
		Done    bool   `json:"done"`
		Version *int   `json:"version"` // Stand, auf dem die Eingabe beruht (der Assistent schickt ihn immer mit)
		// Anlagenwerte: Zähler getauscht/zurückgesetzt (mit Grund), ungewöhnlicher Anstieg bestätigt
		Reset            bool   `json:"reset"`
		Note             string `json:"note"`
		Confirm          bool   `json:"confirm"`
		ConfirmPlausible bool   `json:"confirm_plausible"`
		OpenedAt         string `json:"opened_at"` // Öffnen des Assistenten = Beginn des Abschnitts (RFC 3339)
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": tr(lang, "ungültige Daten")})
		return
	}
	// stepID: gespeicherte Kennung, Vorschau-Kennung oder Alias (der erste gespeicherte Punkt legt die Liste
	// an); die Antwort trägt die echte Kennung und die neue Version, der Assistent merkt sich beides
	if h.constructionStepLocked(r.Context(), h.constructionSight(r), id, chi.URLParam(r, "stepID")) {
		completionJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": msgConstructionLocked})
		return
	}
	step, err := h.maint.SaveStepWith(h.stepContext(r), maintenance.StepSave{TaskID: id, StepRef: chi.URLParam(r, "stepID"),
		Value: in.Value, Done: in.Done, UserID: getUser(r).ID, Version: in.Version,
		MeterReset: in.Reset, Note: in.Note, ConfirmRise: in.Confirm, ConfirmPlausible: in.ConfirmPlausible, MayReset: h.mayResetMeter(r),
		Via: h.completionVia(r), OpenedAt: parseOpenedAt(in.OpenedAt),
		Strict: true}) // ohne Version (vor dem Update geöffnete Seite): Wert einer anderen Person → 409
	var conflict *maintenance.StepConflict
	var lower *readings.LowerError
	var rise *readings.RiseError
	switch {
	case errors.Is(err, maintenance.ErrMeterReset):
		completionJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": tr(lang, maintenance.ErrMeterReset.Error())})
		return
	case errors.As(err, &lower): // Zählerstand kleiner: nur als Tausch/Rücksetzen
		completionJSON(w, http.StatusConflict, map[string]any{"success": false, "ask": "lower", "error": lower.Msg})
		return
	case errors.As(err, &rise):
		ask := "rise"
		if rise.Implausible { // unplausibler Wert: Bestätigung mit Grund
			ask = "implausible"
		}
		completionJSON(w, http.StatusConflict, map[string]any{"success": false, "ask": ask, "error": rise.Msg})
		return
	case errors.As(err, &conflict):
		maintenance.WriteStepConflict(w, stepConflictText(lang, conflict), conflict)
		return
	case errors.Is(err, maintenance.ErrStepGone):
		completionJSON(w, http.StatusConflict, map[string]any{"success": false, "error": h.closeErrText(r, err)})
		return
	case errors.Is(err, maintenance.ErrTaskArchived): // inzwischen archiviert (completionKind prüfte vorher)
		completionJSON(w, http.StatusLocked, map[string]any{"success": false, "error": tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.")})
		return
	case err != nil:
		// Unbekannter Punkt bleibt 400 wie ein Eingabefehler: Der Assistent zeigt beides gleich an.
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": h.closeErrText(r, err)})
		return
	}
	maintNeutralSteps([]*maintenance.TaskStep{step}, h.constructionSight(r), tr(h.requestLang(r), constructionNeutralName))
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "data": step})
}

// stepConflictText: der Satz von maintenance.StepConflict in der Sprache der Person.
func stepConflictText(lang string, c *maintenance.StepConflict) string {
	at, v := c.At.In(time.Local).Format("15:04"), c.Value()
	if c.Current != nil && c.Current.ItemType == "checkbox" && c.Current.Done {
		v = tr(lang, "erledigt")
	}
	switch {
	case v == "" && c.By != "":
		return tr(lang, "Inzwischen von %s zurückgesetzt (%s).", c.By, at)
	case v == "":
		return tr(lang, "Inzwischen zurückgesetzt (%s).", at)
	case c.By != "":
		return tr(lang, "Inzwischen von %s erfasst: %s (%s).", c.By, v, at)
	}
	return tr(lang, "Inzwischen erfasst: %s (%s).", v, at)
}

// CompletionStepPhotoWeb: POST /complete/maintenance/{id}/steps/{stepID}/photo
// (multipart „files“) – Dokumentationsfoto am Punkt, auch per Karte am Leitstand.
func (h *Handler) CompletionStepPhotoWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	lang := ctxLang(r.Context())
	if k.Type != "maintenance" || h.maint == nil {
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": tr(lang, "unbekannter Vorgang")})
		return
	}
	// Erst die Datei lesen (ohne Sperre), dann in EINER Transaktion: Sperre des Auftrags, nicht archiviert, Kennung
	// auflösen (legt bei Bedarf die Liste an), Foto speichern. Scheitert das Foto, rollt auch das Anlegen der
	// Liste zurück. Ein Foto ändert die Version des Punkts nicht.
	ctx := r.Context()
	if h.constructionStepLocked(ctx, h.constructionSight(r), id, chi.URLParam(r, "stepID")) {
		completionJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": msgConstructionLocked})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	parseErr := r.ParseMultipartForm(32 << 20) // gemeldet erst nach der Prüfung des Punkts (unbekannt → 404)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	defer tx.Rollback(ctx) // nach dem Commit ohne Wirkung
	xid, err := obligationXID(ctx, tx)
	if err != nil {
		completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	stepID, err := h.maint.Repo().PhotoStepTx(ctx, tx, id, chi.URLParam(r, "stepID"))
	switch {
	case errors.Is(err, maintenance.ErrStepNotFound):
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": tr(lang, "unbekannter Vorgang")})
		return
	case errors.Is(err, maintenance.ErrStepGone):
		completionJSON(w, http.StatusConflict, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	case errors.Is(err, maintenance.ErrTaskArchived):
		completionJSON(w, http.StatusLocked, map[string]any{"success": false, "error": tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.")})
		return
	case err != nil:
		completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	case parseErr != nil: // Rollback (defer): die Liste entsteht nicht
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": tr(lang, "ungültige Daten")})
		return
	}
	saved, err := attachments.NewService(attachments.NewRepositoryTx(tx)).Upload(ctx, maintenance.RefChecklistResultImage, stepID, getUser(r).ID, r)
	commitFailed := false
	if err == nil && len(saved) > 0 {
		if err = obligationCommit(ctx, tx); err != nil {
			commitFailed = true
		}
	}
	if err != nil || len(saved) == 0 {
		// Erst zurückrollen, dann die Dateien dieses Aufrufs entfernen: nie eine Zeile ohne Datei. Nach einem
		// Fehler des Commits nur entfernen, wenn die Transaktion sicher abgebrochen ist.
		_ = tx.Rollback(ctx)
		if commitFailed {
			h.removeObligationFilesAfterCommitErr(ctx, xid, saved)
			completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
			return
		}
		removeObligationFiles(obligationPaths(saved))
		if err != nil {
			componentLog("wartung").Warn().Err(err).Str("auftrag", id).Msg("foto am prüfpunkt: speichern")
			completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": tr(lang, "Nicht gespeichert – bitte später erneut versuchen.")})
			return
		}
		completionJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": tr(lang, errObligationFileRejected.Error())})
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "data": saved, "step_id": stepID})
}

// canFinish: Abschluss-Recht der Person – oder Fertigmeldung per Karte am
// Leitstand (dort ist sie schon als Instandhaltung/IT geprueft, wie bei den
// uebrigen Leitstand-Aktionen).
// completionMoveAllowed: darf die Person den Vorgang über den Assistenten in eine
// offene Spalte verschieben? Wie auf dem Board (work_move.go): mit work.board_move
// und dem Bearbeiten-Recht der Art am Vorgang (Abteilung, hasPermRec), sonst nur
// eigene Vorgänge wie „Meine“ im Board (workMoveMine). Nach „Erledigt“ gilt canFinish.
func (h *Handler) completionMoveAllowed(r *http.Request, k completionKind, id string) bool {
	wk, ok := workKinds[k.Type]
	if !ok || h.db == nil {
		return false
	}
	if h.hasPermRec(r, permWorkBoardMove, wk.Module, id) && h.hasPermRec(r, k.EditPerm, wk.Module, id) {
		return true
	}
	u := getUser(r)
	return u != nil && h.workMoveMine(r.Context(), wk, id, u.ID)
}

func (h *Handler) canFinish(r *http.Request, k completionKind, id string) bool {
	if h.scanStrict(r) {
		return h.scanMayFinish(r, k, id)
	}
	return h.hasPermRec(r, k.DonePerm, k.RefType, id) || boardCompleteFrom(r.Context()) || h.completionInvolved(r, k, id)
}

// completionInvolved: Wer einem Vorgang zugewiesen ist, ihn verantwortet oder
// zur zugewiesenen Gruppe gehoert, darf ihn auch ohne Rollenrecht bearbeiten
// und fertig melden. Ist niemand zugewiesen (keine Person, keine Gruppe),
// darf ihn uebernehmen, wer ihn sieht (canViewRec: Ansichtsrecht, Broker oder
// Schalter rights.unassigned_open) – ausser Betrachtern.
func (h *Handler) completionInvolved(r *http.Request, k completionKind, id string) bool {
	ok, _ := h.completionInvolvedErr(r, k, id)
	return ok
}

// completionInvolvedErr wie completionInvolved, aber mit Fehler.
func (h *Handler) completionInvolvedErr(r *http.Request, k completionKind, id string) (ok bool, err error) {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || u.Role.Base() == "viewer" {
		return false, nil
	}
	var q string
	if k.Type == "task" {
		q = `SELECT EXISTS (SELECT 1 FROM tasks x WHERE x.id = $1::uuid AND (
			x.responsible_to = $2::uuid
			OR EXISTS (SELECT 1 FROM task_assignees a WHERE a.task_id = x.id AND a.user_id = $2::uuid)
			OR EXISTS (SELECT 1 FROM user_group_members g WHERE g.group_id = x.assigned_group_id AND g.user_id = $2::uuid)))`
	} else {
		extra := ""
		if assignees.Supported(k.RefType) {
			extra = " OR " + assignees.Cond(k.RefType, "x", "$2::uuid")
		}
		q = fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s x WHERE x.id = $1::uuid AND (
			x.assigned_to = $2::uuid OR x.responsible_to = $2::uuid%s
			OR EXISTS (SELECT 1 FROM user_group_members g WHERE g.group_id = x.assigned_group_id AND g.user_id = $2::uuid)))`, k.Table, extra)
	}
	if err = h.db.QueryRow(r.Context(), q, id, u.ID).Scan(&ok); err != nil {
		return false, err
	}
	if !ok { // ohne Zuständigen: wer ihn sieht
		kind := refAlias(k.RefType)
		if err = h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM `+k.Table+` x WHERE x.id = $1::uuid AND `+
			fmt.Sprintf(ownerlessCond[kind], "x")+`)`, id).Scan(&ok); err != nil || !ok {
			return false, err
		}
		return h.canViewRec(r, kind, id), nil
	}
	// an einer Anlage im Bau zählt Beteiligung nur für Mitglieder (recordLocked: Fehler = gesperrt)
	if h.recordLocked(r.Context(), u.ID, string(u.Role), refAlias(k.RefType), id) {
		return false, nil
	}
	return true, nil
}

// historyRef: ref_type im Verlauf (Wartungsauftraege stehen unter maintenance_task).
func historyRef(kind string) string {
	if kind == "maintenance" {
		return "maintenance_task"
	}
	return kind
}
