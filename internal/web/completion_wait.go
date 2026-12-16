package web

// „Warten“ im Fertigstellen-Assistenten: speichert Zeit, Mitwirkende und Kommentar wie „geht noch
// weiter“, setzt den Vorgang aber auf „Wartet“ mit Wiedervorlage (wait.go). Nichts wird
// abgeschlossen; reserviertes Material und Messwerte bleiben, wie sie sind.

import (
	"context"
	"net/http"
	"time"
)

// completionMayWait: dasselbe Recht wie „Warten“ am Vorgang (WorkWaitWeb) – Bearbeiten-Recht der
// Art oder beteiligt. Mit Karte am Leitstand bzw. Terminal ist die Person wie dort schon geprüft.
func (h *Handler) completionMayWait(r *http.Request, k completionKind, id string) bool {
	u := getUser(r)
	wk, ok := workKinds[k.Type]
	if !ok || !waitKinds[k.Type] || u == nil || u.ID == "" || h.db == nil {
		return false
	}
	return boardCompleteFrom(r.Context()) || h.hasPermRec(r, k.EditPerm, wk.Module, id) || h.recordInvolved(r.Context(), u.ID, wk.Module, id)
}

// completionWaitInfo: ob der Assistent „Warten“ anbietet, samt bisheriger Wiedervorlage.
func (h *Handler) completionWaitInfo(r *http.Request, k completionKind, id string, info *completionInfo) {
	if !h.completionMayWait(r, k, id) {
		return
	}
	rec, err := h.workMoveLoad(r.Context(), workKinds[k.Type], id)
	if err != nil || rec.Archived || rec.Upcoming || closedStatus[rec.Status] {
		return
	}
	info.CanWait, info.Waiting = true, rec.Status == waitStatus
	if info.Waiting {
		_ = h.db.QueryRow(r.Context(), `SELECT COALESCE(to_char(wait_until, 'YYYY-MM-DD'), ''), COALESCE(wait_reason, '') FROM `+
			workKinds[k.Type].Table+` WHERE id = $1::uuid`, id).Scan(&info.WaitUntil, &info.WaitReason)
	}
}

// logBoardWait: „Warten“ über den Assistenten am Leitstand wie die Leitstand-Taste protokollieren
// und (falls eingerichtet) nach Teams melden.
func (h *Handler) logBoardWait(ctx context.Context, refType, id, comment, actorID string, until time.Time) {
	if len([]rune(comment)) > 1000 {
		comment = string([]rune(comment)[:1000])
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO global_dashboard_actions (ref_type, ref_id, action, comment, action_user_id, follow_up_date)
		VALUES ($1, $2::uuid, 'wait', $3, $4::uuid, $5::date)`, refType, id, comment, actorID, until); err != nil {
		componentLog("leitstand").Warn().Err(err).Str("ref", refType+":"+id).Msg("warten nicht protokolliert")
	}
	go h.notifyMicrosoftTeamsBoardAction(GlobalBoardActionInput{Type: refType, ID: id, Action: "wait", Comment: comment}, nil)
}
