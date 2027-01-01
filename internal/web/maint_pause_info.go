package web

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"pdh/internal/modules/maintenance"
)

// Was der Assistent und das Fenster „Unterbrechen“ vorher zeigen: Übergabe der letzten Person, wer gerade wo
// arbeitet und der Vorschlag für die Zeit. Nur lesend.

// maintWorkingFor: Wer in dieser Zeit einen Punkt erfasst hat, arbeitet „gerade“ daran.
const maintWorkingFor = 15 * time.Minute

// maintPauseView: letzte Unterbrechung eines Auftrags (Übergabe).
type maintPauseView struct {
	By           string `json:"by"` // leer, wenn sich niemand ausgewiesen hat (Leitstand)
	At           string `json:"at"` // 15:04, an anderen Tagen mit Datum
	Station      string `json:"station,omitempty"`
	StationNo    int    `json:"station_no,omitempty"`
	StationCount int    `json:"station_count,omitempty"`
	Note         string `json:"note,omitempty"`
	NoteBy       string `json:"note_by,omitempty"` // wer die Notiz schrieb, wenn nicht by
	Auto         bool   `json:"auto,omitempty"`
}

// maintWorkingView: eine andere Person, die gerade am Auftrag arbeitet.
type maintWorkingView struct {
	Name      string `json:"name"`
	StationNo int    `json:"station_no,omitempty"`
}

// clockOrDay: „10:42“, an anderen Tagen „31.12. 10:42“.
func clockOrDay(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	if t.Format("2006-01-02") == now.Format("2006-01-02") {
		return t.Format("15:04")
	}
	return t.Format("02.01. 15:04")
}

// maintHandover: Übergabe und wer gerade arbeitet. Der Name der Station bleibt für Personen ohne Sicht auf eine
// Anlage im Bau neutral. Am Leitstand hat sich niemand ausgewiesen: dort ohne Namen und ohne Notiz (Entscheidung des
// Anwenders vom 05.12.2026).
func (h *Handler) maintHandover(r *http.Request, taskID, self string) (*maintPauseView, []maintWorkingView, error) {
	ctx, now := r.Context(), time.Now()
	infos, err := h.maint.Repo().PauseInfos(ctx, []string{taskID})
	if err != nil {
		return nil, nil, err
	}
	p, named := infos[taskID], h.completionVia(r) != vorgViaLeitstand
	var view *maintPauseView
	if !p.At.IsZero() {
		view = &maintPauseView{By: p.By, At: clockOrDay(p.At, now), Station: h.maintStationName(r, p.StationID, p.StationName),
			StationNo: p.StationNo, StationCount: p.StationCount, Note: p.Note, NoteBy: p.NoteBy, Auto: p.Auto}
	}
	if !named {
		if view != nil {
			view.By, view.Note, view.NoteBy = "", "", ""
		}
		return view, nil, nil
	}
	var working []maintWorkingView
	for _, s := range p.Working {
		if s.UserID == self || now.Sub(s.LastStepAt) > maintWorkingFor {
			continue
		}
		prog, err := h.maintProgress(ctx, taskID, s.UserID)
		if err != nil {
			return nil, nil, err
		}
		working = append(working, maintWorkingView{Name: s.UserName, StationNo: prog.StationNo})
	}
	return view, working, nil
}

func (h *Handler) maintStationName(r *http.Request, infraID, name string) string {
	if infraID != "" && h.constructionSight(r).Locked(infraID) {
		return tr(h.requestLang(r), constructionNeutralName)
	}
	return name
}

type maintPauseStation struct {
	ID   string `json:"id"`
	No   int    `json:"no"`
	Name string `json:"name"`
}

// maintPauseInfo: Vorbelegung des Fensters „Unterbrechen“.
type maintPauseInfo struct {
	Title        string                `json:"title"`
	Stops        string                `json:"stops,omitempty"` // "clock" bzw. "work": die laufende Zeit an diesem Auftrag endet, keine Eingabe
	Since        string                `json:"since,omitempty"`
	SinceMin     int                   `json:"since_min,omitempty"`
	Other        string                `json:"other,omitempty"` // Hinweis: eine Zeit an einem anderen Vorgang endet dabei
	SuggestStart string                `json:"suggest_start"`   // YYYY-MM-DDTHH:MM
	SuggestMin   int                   `json:"suggest_min"`
	Stations     []maintPauseStation   `json:"stations,omitempty"`
	StationID    string                `json:"station_id,omitempty"`
	Departments  []string              `json:"departments,omitempty"`
	Colleagues   []completionColleague `json:"colleagues"`
}

// MaintPauseInfoWeb: GET /complete/maintenance/{id}/pause?opened=… – Vorschlag für das Fenster „Unterbrechen“.
func (h *Handler) MaintPauseInfoWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	lang := ctxLang(r.Context())
	if k.Type != "maintenance" || h.maint == nil {
		completionJSON(w, http.StatusNotFound, map[string]any{"success": false, "error": tr(lang, "unbekannter Vorgang")})
		return
	}
	info, code, err := h.maintPauseInfo(r, k, id, parseOpenedAt(r.URL.Query().Get("opened")), time.Now())
	if err != nil {
		completionJSON(w, code, map[string]any{"success": false, "error": h.closeErrText(r, err)})
		return
	}
	completionJSON(w, http.StatusOK, map[string]any{"success": true, "data": info})
}

func (h *Handler) maintPauseInfo(r *http.Request, k completionKind, id string, opened *time.Time, now time.Time) (*maintPauseInfo, int, error) {
	ctx, u := r.Context(), getUser(r)
	lang := ctxLang(ctx)
	title, status, err := h.completionRecord(ctx, k, id)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if closedStatus[status] {
		return nil, http.StatusConflict, &pauseRefused{"Der Auftrag ist nicht mehr offen."}
	}
	fail := func(err error) (*maintPauseInfo, int, error) { return nil, http.StatusInternalServerError, err }
	steps, err := h.maint.Repo().StepsView(ctx, id)
	if err != nil {
		return fail(err)
	}
	if len(steps) == 0 {
		return nil, http.StatusBadRequest, errPauseNoList
	}
	info := &maintPauseInfo{Title: title, Departments: h.completionDepartments(ctx)}
	info.Colleagues = h.completionColleagues(ctx, u.ID, info.Departments)
	if crew := crewOf(ctx); crew != nil { // Team-Gerät: die Übrigen bekommen die Zeit ohnehin
		info.Colleagues = slices.DeleteFunc(info.Colleagues, func(c completionColleague) bool { return crew.has(c.ID) })
	}
	maintNeutralSteps(steps, h.constructionSight(r), tr(h.requestLang(r), constructionNeutralName))
	for _, s := range steps {
		if s.StationInfraID != "" && !slices.ContainsFunc(info.Stations, func(x maintPauseStation) bool { return x.ID == s.StationInfraID }) {
			info.Stations = append(info.Stations, maintPauseStation{ID: s.StationInfraID, No: len(info.Stations) + 1, Name: s.StationName})
		}
	}
	prog, err := h.maintProgress(ctx, id, u.ID)
	if err != nil {
		return fail(err)
	}
	info.StationID = prog.StationID
	// laufende Uhr und Terminal-Arbeit an diesem Auftrag, an einem anderen, eigener Abschnitt, letztes eigenes Ende
	var clock, work, other, session, ownEnd, lastEnd *time.Time
	err = h.db.QueryRow(ctx, `SELECT
		(SELECT MAX(started_at) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL AND ref_type::text = $2::text AND ref_id = $3::uuid),
		(SELECT MAX(started_at) FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL AND ref_type = $2::text AND ref_id = $3::uuid),
		LEAST((SELECT MAX(started_at) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL AND NOT (ref_type::text = $2::text AND ref_id IS NOT DISTINCT FROM $3::uuid)),
			(SELECT MAX(started_at) FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL AND NOT (ref_type = $2::text AND ref_id IS NOT DISTINCT FROM $3::uuid))),
		(SELECT MAX(started_at) FROM maintenance_task_sessions WHERE user_id = $1::uuid AND task_id = $3::uuid AND ended_at IS NULL),
		(SELECT MAX(ended_at) FROM maintenance_task_sessions WHERE user_id = $1::uuid AND task_id = $3::uuid),
		(SELECT MAX(ended_at) FROM time_entries WHERE user_id = $1::uuid AND ended_at <= $4)`,
		u.ID, k.RefType, id, now).Scan(&clock, &work, &other, &session, &ownEnd, &lastEnd)
	if err != nil {
		return fail(err)
	}
	running := clock
	if clock != nil {
		info.Stops = "clock"
	} else if work != nil {
		info.Stops, running = "work", work
	}
	if running != nil {
		info.Since, info.SinceMin = clockOrDay(*running, now), int(now.Sub(*running).Minutes())
	}
	picked := h.completionPicked(r)
	start := maintenance.SessionStart(opened, now)
	switch {
	case session != nil:
		start = *session
	case ownEnd != nil && ownEnd.After(start): // neuer Abschnitt: nie in den letzten eigenen hinein (TouchSessionTx)
		start = *ownEnd
	}
	began := start
	if session == nil && ownEnd != nil && start.Equal(*ownEnd) {
		start = nextMinute(start)
	}
	if lastEnd != nil && !picked && lastEnd.After(start.Truncate(time.Minute)) { // nie in den letzten Eintrag
		start = nextMinute(*lastEnd)
	}
	start = start.Truncate(time.Minute)
	info.SuggestStart = start.In(time.Local).Format("2006-01-02T15:04")
	end := now
	// Eine am Terminal nur gewählte Person hat sich nicht ausgewiesen: von ihren übrigen Zeiten nichts sagen und nichts
	// daran ändern (pauseOwnTimeTx)
	switch {
	case running != nil:
		if running.Sub(began) >= time.Minute {
			info.Other = tr(lang, "Die Zeit davor (%s–%s) kommt als Vorschlag in deine Zeitbuchungen, soweit sie noch nicht gebucht ist.", clockOrDay(began, now), clockOrDay(*running, now))
		}
	case picked:
		info.Other = tr(lang, "Läuft noch eine Zeit an einem anderen Vorgang, bleibt sie bestehen. Die Zeit hier darf sich nicht mit ihr überschneiden.")
	case other != nil && !other.Before(start):
		info.Other, end = tr(lang, "Deine Zeit an einem anderen Vorgang läuft seit %s. Sie wird beendet und bis jetzt gebucht; hier zählt nur die Zeit davor.", clockOrDay(*other, now)), *other
	case other != nil:
		info.Other = tr(lang, "Deine Zeit an einem anderen Vorgang läuft seit %s. Sie endet beim Beginn dieser Zeit.", clockOrDay(*other, now))
	}
	info.SuggestMin = max(0, min(int(end.Sub(start).Minutes()), 24*60))
	if end.Before(now) { // auch ohne freie Minute davor lässt sich unterbrechen
		info.SuggestMin = max(1, info.SuggestMin)
	}
	return info, http.StatusOK, nil
}

// nextMinute: auf die nächste volle Minute – das Fenster kennt keine Sekunden.
func nextMinute(t time.Time) time.Time {
	return t.Add(time.Minute - time.Nanosecond).Truncate(time.Minute)
}

// completionPicked: Das Token gehört einer Person, die am Terminal nur gewählt wurde (kein Nachweis durch Karte oder
// Kennwort).
func (h *Handler) completionPicked(r *http.Request) bool {
	c := h.boardCompleteClaims(r)
	picked, _ := c["picked"].(bool)
	via, _ := c["tv"].(string)
	return picked || strings.TrimSpace(via) == vorgViaGewaehlt
}
