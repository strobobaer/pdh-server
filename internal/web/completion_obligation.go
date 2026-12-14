package web

// Fertigstellen eines Auftrags aus einer Prüfpflicht (Betriebsmittel Teil 2): Der Assistent
// fragt nach dem Ergebnis („in Ordnung“ / „Mängel“), Auftrag und Nachweis entstehen in einer
// Transaktion (maintenance.Complete). Anhänge zum Nachweis kommen danach über
// POST /complete/maintenance/{id}/proof-files.

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/maintenance"
)

// completionObligation: die Prüfpflicht zum Auftrag, deren Nachweis noch fehlt.
type completionObligation struct {
	Title       string `json:"title"`
	Replacement bool   `json:"replacement"`
	InfraID     string `json:"infra_id"`
	InfraName   string `json:"infra_name"`
	infraType   string
}

// completionObligationOf: nil = kein Auftrag aus einer Pflicht oder Nachweis schon da.
func (h *Handler) completionObligationOf(ctx context.Context, taskID string) (*completionObligation, error) {
	var o completionObligation
	var kind string
	err := h.db.QueryRow(ctx, `SELECT o.title, o.kind, i.id::text, i.name, i.type::text
		FROM maintenance_tasks t JOIN infra_obligations o ON o.id = t.obligation_id
		JOIN infrastructure i ON i.id = o.infrastructure_id
		WHERE t.id = $1::uuid AND NOT EXISTS (SELECT 1 FROM infra_obligation_log l WHERE l.task_id = t.id)`, taskID).
		Scan(&o.Title, &kind, &o.InfraID, &o.InfraName, &o.infraType)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o.Replacement = kind == "replacement"
	return &o, nil
}

// validCheckResult: Ergebnis, mit dem ein Auftrag aus einer Pflicht abgeschlossen werden kann.
func validCheckResult(s string) bool {
	return s == maintenance.CheckOK || s == maintenance.CheckDefects
}

// completionCheckFollowUp: was der Assistent nach dem Abschluss anbietet.
func (h *Handler) completionCheckFollowUp(r *http.Request, ob *completionObligation, result string) map[string]any {
	out := map[string]any{"infra_id": ob.InfraID, "infra_name": ob.InfraName, "defects": result == maintenance.CheckDefects}
	// Gewechselter Schlauch: Nachfolger anbieten, wenn die Person ihn anlegen darf
	if ob.Replacement && ob.infraType == "hose" && !boardCompleteFrom(r.Context()) && h.hasPermRec(r, "infrastructure.edit", "infrastructure", ob.InfraID) {
		out["successor_url"] = "/infrastructure/" + ob.InfraID + "?tab=links&nachfolger=1"
	}
	return out
}

// CompletionProofFilesWeb: POST /complete/maintenance/{id}/proof-files (multipart „file“) –
// Prüfbericht zum Nachweis dieses Auftrags, gleiche Rechte wie das Fertigstellen.
func (h *Handler) CompletionProofFilesWeb(w http.ResponseWriter, r *http.Request) {
	k, id, ok := h.completionKind(w, r)
	if !ok {
		return
	}
	lang := ctxLang(r.Context())
	fail := func(code int, text string) {
		completionJSON(w, code, map[string]any{"success": false, "error": tr(lang, text)})
	}
	if k.Type != "maintenance" {
		fail(http.StatusNotFound, "unbekannter Vorgang")
		return
	}
	if !h.canFinish(r, k, id) {
		fail(http.StatusForbidden, "Keine Berechtigung, diesen Vorgang abzuschließen.")
		return
	}
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, obligationUploadMax)
	if err := r.ParseMultipartForm(32 << 20); err != nil || !obligationHasUpload(r) {
		fail(http.StatusBadRequest, errObligationFileUnreadable.Error())
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	defer tx.Rollback(ctx)
	xid, err := obligationXID(ctx, tx)
	if err != nil {
		completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	var logID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM infra_obligation_log WHERE task_id = $1::uuid ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, id).Scan(&logID)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(http.StatusNotFound, "Zu diesem Auftrag gibt es keinen Nachweis.")
		return
	}
	if err != nil {
		completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
		return
	}
	lost, saved, err := h.obligationLogUpload(ctx, tx, logID, getUser(r).ID, r)
	if err == nil && !lost {
		if err = obligationCommit(ctx, tx); err != nil {
			_ = tx.Rollback(ctx)
			h.removeObligationFilesAfterCommitErr(ctx, xid, saved)
			completionJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": h.errText(r, err)})
			return
		}
		completionJSON(w, http.StatusOK, map[string]any{"success": true})
		return
	}
	_ = tx.Rollback(ctx)
	removeObligationFiles(obligationPaths(saved))
	fail(http.StatusBadRequest, errObligationFileRejected.Error())
}
