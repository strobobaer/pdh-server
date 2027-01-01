package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/maintenance"
)

// Anzeige unterbrochener Wartungen: Schild in Liste, Board, Rundgängen und Leitstand, Kasten und Karte
// „Abschnitte“ am Auftrag, Widget „Unterbrochene Wartungen“. Nur lesend.

// maintPauseWidgetRows: höchstens so viele Zeilen im Widget.
const maintPauseWidgetRows = 8

// maintPauseText: „unterbrochen · Station 3/5“; von selbst beendet: „unterbrochen (automatisch) · …“.
func maintPauseText(lang string, p maintenance.PauseInfo) string {
	text := "unterbrochen"
	if p.Auto {
		text = "unterbrochen (automatisch)"
	}
	return joinSub(tr(lang, text), maintPauseStationText(lang, p))
}

// maintPauseStationText: „Station 3/5“, ohne bekannte Station leer.
func maintPauseStationText(lang string, p maintenance.PauseInfo) string {
	if !p.HasStation() {
		return ""
	}
	return fmt.Sprintf(tr(lang, "Station %d/%d"), p.StationNo, p.StationCount)
}

// maintPaused: die unterbrochenen unter den Aufträgen ids. Ein Lesefehler lässt nur das Schild weg.
func (h *Handler) maintPaused(ctx context.Context, ids []string) map[string]maintenance.PauseInfo {
	if h.maint == nil || h.db == nil || len(ids) == 0 {
		return nil
	}
	infos, err := h.maint.Repo().PauseInfos(ctx, ids)
	if err != nil {
		componentLog("wartung").Warn().Err(err).Msg("unterbrochene aufträge lesen")
		return nil
	}
	for id, p := range infos {
		if !p.Paused {
			delete(infos, id)
		}
	}
	return infos
}

// pauseWaitText: Zeile für einen wartenden, unterbrochenen Auftrag. Ohne Termin sagt „ohne Wiedervorlage“ nichts
// Neues und entfällt; ein eingetragener Termin bleibt sichtbar.
func pauseWaitText(pause, wait string, until *time.Time) string {
	if until == nil {
		return pause
	}
	return joinSub(pause, wait)
}

// workPauseFlags: Schild „unterbrochen“ an den Karten der Wartung, eine Abfrage je Liste (nur neuer Rahmen).
func (h *Handler) workPauseFlags(r *http.Request, k workKind, cards []workCard) {
	if k.Key != "maintenance" || h.maint == nil {
		return
	}
	var ids []string
	for _, c := range cards {
		if c.Status == waitStatus {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 || !h.frameOf(r) {
		return
	}
	paused, lang := h.maintPaused(r.Context(), ids), ctxLang(r.Context())
	for i := range cards {
		if p, ok := paused[cards[i].ID]; ok {
			cards[i].Paused = true
			cards[i].WaitText = pauseWaitText(maintPauseText(lang, p), cards[i].WaitText, cards[i].waitUntil)
		}
	}
}

// maintPauseBox: letzte Unterbrechung am Auftrag und in der Liste der Rundgänge.
type maintPauseBox struct {
	Text    string // „unterbrochen · Station 3/5“
	By, At  string
	Station string // Name der Station, im Bau neutral
	Note    string
	NoteBy  string // wer die Notiz schrieb, wenn nicht By
}

func (h *Handler) maintPauseBoxOf(r *http.Request, p maintenance.PauseInfo) *maintPauseBox {
	return &maintPauseBox{Text: maintPauseText(ctxLang(r.Context()), p), By: p.By, At: clockOrDay(p.At, time.Now()),
		Station: h.maintStationName(r, p.StationID, p.StationName), Note: p.Note, NoteBy: p.NoteBy}
}

// maintSessionRow: eine Zeile der Karte „Abschnitte“.
type maintSessionRow struct {
	Who, From, To, Kind, Station, Note string
	Booked                             string // gebuchte Zeit, nur wenn die Person diese Buchung sehen darf
	Open                               bool
}

var maintSessionKinds = map[string]string{
	maintenance.EndPaused:   "unterbrochen",
	maintenance.EndFinished: "fertig",
	maintenance.EndAuto:     "automatisch beendet",
}

// maintSessionRows: Abschnitte des Auftrags, neueste zuerst. Zeiten anderer nur mit dem Recht für fremde Buchungen
// (timeScope, wie im Reiter „Zeit“).
func (h *Handler) maintSessionRows(r *http.Request, taskID string) ([]maintSessionRow, error) {
	ctx := r.Context()
	list, err := h.maint.Repo().Sessions(ctx, taskID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	var entries []string
	for _, s := range list {
		if s.TimeEntryID != "" {
			entries = append(entries, s.TimeEntryID)
		}
	}
	booked, err := h.maintSessionTimes(r, entries)
	if err != nil {
		return nil, err
	}
	lang, now := ctxLang(ctx), time.Now()
	out := make([]maintSessionRow, 0, len(list))
	for _, s := range list {
		row := maintSessionRow{Who: s.UserName, From: s.StartedAt.In(time.Local).Format("02.01. 15:04"), Note: s.Note,
			Station: h.maintStationName(r, s.StationInfraID, s.StationName), Booked: booked[s.TimeEntryID], Open: s.EndedAt == nil}
		if s.EndedAt != nil {
			row.To = clockOrDay(*s.EndedAt, s.StartedAt)
			if k := maintSessionKinds[s.EndKind]; k != "" {
				row.Kind = tr(lang, k)
			} else {
				row.Kind = tr(lang, "beendet")
			}
		} else if row.Kind = tr(lang, "offen"); now.Sub(s.LastStepAt) <= maintWorkingFor {
			row.Kind = tr(lang, "arbeitet gerade")
		}
		out = append(out, row)
	}
	return out, nil
}

// maintSessionTimes: gebuchte Dauer je Zeiteintrag, nur die für die Person sichtbaren.
func (h *Handler) maintSessionTimes(r *http.Request, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	var f timeFilter
	if err := h.timeScope(r, &f); err != nil {
		return nil, err
	}
	args := []any{ids}
	where := append([]string{"te.id = ANY($1::uuid[])", "te.ended_at IS NOT NULL"}, f.conds("te", &args, true)...)
	rows, err := h.db.Query(r.Context(), `SELECT te.id::text, COALESCE(te.duration_min, 0), te.pending FROM time_entries te WHERE `+strings.Join(where, " AND "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lang := ctxLang(r.Context())
	for rows.Next() {
		var id string
		var n int
		var pending bool
		if err := rows.Scan(&id, &n, &pending); err != nil {
			return nil, err
		}
		if out[id] = durationText(n); pending {
			out[id] += " (" + tr(lang, "unbestätigt") + ")"
		}
	}
	return out, rows.Err()
}

// loadListMaintPaused: Widget „Unterbrochene Wartungen“, Sicht wie die Liste der Wartung.
func loadListMaintPaused(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "maintenance.view")
	if r == nil || err != nil || h.maint == nil {
		return []listItem(nil), err
	}
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), "maintenance_task", "m", 0)
	rows, err := h.db.Query(ctx, `SELECT m.id::text, `+vorgnr.SQL(vorgnr.Wartung, "m")+`, m.title, COALESCE(i.name, ''), COALESCE(m.priority::text, '')
		FROM maintenance_tasks m LEFT JOIN infrastructure i ON i.id = m.infrastructure_id
		WHERE m.status::text = 'pending' AND m.archived_at IS NULL
		  AND EXISTS (SELECT 1 FROM maintenance_task_sessions s WHERE s.task_id = m.id)`+cond+`
		ORDER BY `+urgency.OrderBy("m.priority", "m.due_date::date", "m.created_at", "m.id"), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listItem
	var ids []string
	for rows.Next() {
		var id, nr, title, infra, prio string
		if err := rows.Scan(&id, &nr, &title, &infra, &prio); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		out = append(out, listItem{id: id, Icon: recordIcon("maintenance_task"), Nr: nr, Title: title, Infra: infra, URL: "/maintenance/tasks/" + id,
			FeedKind: "maintenance", FeedID: id, Sev: sevRowClass(prio, false)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	infos, err := h.maint.Repo().PauseInfos(ctx, ids)
	if err != nil {
		return nil, err
	}
	lang, now := ctxLang(ctx), time.Now()
	out = slices.DeleteFunc(out, func(it listItem) bool { return !infos[it.id].Paused })
	out = out[:min(len(out), maintPauseWidgetRows)]
	for i := range out {
		p := infos[out[i].id]
		out[i].Sub = joinSub(out[i].Infra, maintPauseStationText(lang, p), p.By)
		out[i].Badge, out[i].BadgeClass = clockOrDay(p.At, now), "b-amber"
	}
	return out, nil
}

// maintOwnSession: hat die Person am Auftrag einen offenen Abschnitt, und gibt es eine Checkliste? (Taste „Unterbrechen“)
func (h *Handler) maintOwnSession(ctx context.Context, taskID, userID string) (own, list bool) {
	if h.maint == nil || h.db == nil {
		return false, false
	}
	list, err := h.maintHasChecklist(ctx, taskID)
	if err == nil && list && userID != "" {
		err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_task_sessions WHERE task_id = $1::uuid AND user_id = $2::uuid AND ended_at IS NULL)`,
			taskID, userID).Scan(&own)
	}
	if err != nil {
		componentLog("wartung").Warn().Err(err).Msg("eigener abschnitt")
	}
	return own, list
}

// boardPauseFlags: Leitstand – „unterbrochen · Station 3/5“ statt „ohne Wiedervorlage“, ohne Person und Notiz.
func (h *Handler) boardPauseFlags(ctx context.Context, items []GlobalBoardItem, waits map[string]*time.Time) {
	var ids []string
	for _, it := range items {
		if it.TypeKey == "maintenance" && it.StatusKey == waitStatus {
			ids = append(ids, it.ID)
		}
	}
	paused, lang := h.maintPaused(ctx, ids), ctxLang(ctx)
	for i := range items {
		if p, ok := paused[items[i].ID]; ok && items[i].TypeKey == "maintenance" {
			items[i].Paused, items[i].Progress = true, maintPauseStationText(lang, p)
			items[i].Wait = pauseWaitText(maintPauseText(lang, p), items[i].Wait, waits[items[i].ID])
		}
	}
}
