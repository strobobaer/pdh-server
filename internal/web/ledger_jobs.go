package web

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/ledger"
)

// Nachläufe der Inventur (Inventur Paket A): Tagessiegel des Lagerbuchs (FE-15) und fehlende
// Protokolle (FE-9). Beide starten nur am aktiven Server (main.go) und ruhen während der
// Wartungssperre.

// Arten der Inventur-Dokumente (attachments.ref_type 'stocktake', FE-11).
const (
	stocktakeDocProtocol = "stocktake_protocol" // beim Buchen oder Abbrechen
	stocktakeDocReversal = "stocktake_reversal" // Storno-Nachtrag
)

// stocktakeProtocolMaker erzeugt ein Protokoll und legt den Anhang in tx an (mit sha256 gleich
// beim Anlegen – ein später nachgetragener Wert passte nicht mehr zum Tagessiegel). Wird mit den
// PDF gesetzt; ohne ihn tut der Nachlauf nichts.
type stocktakeProtocolMaker func(ctx context.Context, tx pgx.Tx, sessionID, docKind string) error

// ── Tagessiegel ──────────────────────────────────────────────

// runLedgerSeal versiegelt die fehlenden Tage. false: ausgelassen oder gescheitert.
func (h *Handler) runLedgerSeal(ctx context.Context) bool {
	if h.Mirror().On || h.maintSkip("lagerbuch-siegel") {
		return false
	}
	log := componentLog("lagerbuch")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	n, err := ledger.Seal(ctx, h.db)
	if err != nil {
		log.Error().Err(err).Msg("tagessiegel nicht erstellt")
		return false
	}
	if n > 0 {
		log.Info().Int("tage", n).Msg("tage versiegelt")
	}
	return true
}

// StartLedgerSeals versiegelt kurz nach dem Start und danach jede Nacht um 02:40.
func (h *Handler) StartLedgerSeals(ctx context.Context) {
	if h.db == nil || h.exportCron == nil {
		return
	}
	if err := h.exportCron.Schedule("ledger-seal", "40 2 * * *", func() { h.runLedgerSeal(ctx) }); err != nil {
		componentLog("lagerbuch").Error().Err(err).Msg("nächtliches tagessiegel nicht geplant")
	}
	go func() {
		for wait := time.Minute; ; wait = 10 * time.Minute {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if h.runLedgerSeal(ctx) {
				return
			}
		}
	}()
}

// ── Fehlende Protokolle ──────────────────────────────────────

// missingStocktakeDocs: seit der Festschreibung abgeschlossene Inventuren ohne ihr Protokoll.
// Ältere (Ereignis mit „legacy“) bekommen eines nur auf Knopfdruck (FE-34).
const missingStocktakeDocs = `
	WITH due AS (
		SELECT session_id AS id, '` + stocktakeDocProtocol + `' AS kind, min(created_at) AS at
		  FROM inventory_session_events WHERE kind IN ('booked', 'cancelled') AND NOT (details ? 'legacy')
		 GROUP BY session_id
		UNION ALL
		SELECT session_id, '` + stocktakeDocReversal + `', min(created_at)
		  FROM inventory_session_events WHERE kind = 'reversed' AND NOT (details ? 'legacy')
		 GROUP BY session_id
	)
	SELECT id::text, kind FROM due
	 WHERE NOT EXISTS (SELECT 1 FROM attachments a WHERE a.ref_type = 'stocktake' AND a.ref_id = due.id AND a.doc_kind = due.kind)
	 ORDER BY at, id, kind`

// ensureStocktakeProtocol erzeugt das Dokument, falls es fehlt – auch gleichzeitige Aufrufe
// (direkt nach dem Buchen und im Nachlauf) legen es nur einmal an; löschen ließe sich ein
// doppeltes nicht. Der Storno-Nachtrag nennt das Protokoll mit Prüfsumme: erst dieses, sonst kein
// Nachtrag. made: in diesem Aufruf erzeugt.
func (h *Handler) ensureStocktakeProtocol(ctx context.Context, sessionID, docKind string) (made bool, err error) {
	if h.stocktakeProtocol == nil {
		return false, nil
	}
	if docKind == stocktakeDocReversal {
		// Inventuren von vor der Festschreibung bekommen ihr Protokoll nur auf Knopfdruck
		var legacy bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inventory_session_events
			WHERE session_id = $1::uuid AND kind IN ('booked', 'cancelled') AND details ? 'legacy')`, sessionID).Scan(&legacy); err != nil {
			return false, err
		}
		if !legacy {
			if _, err := h.ensureStocktakeProtocol(ctx, sessionID, stocktakeDocProtocol); err != nil {
				return false, fmt.Errorf("protokoll zum nachtrag: %w", err)
			}
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('stocktake_doc:' || $1 || ':' || $2))`, sessionID, docKind); err != nil {
		return false, err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE ref_type = 'stocktake' AND ref_id = $1::uuid AND doc_kind = $2)`,
		sessionID, docKind).Scan(&exists); err != nil || exists {
		return false, err
	}
	if err := h.stocktakeProtocol(ctx, tx, sessionID, docKind); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// runStocktakeProtocols holt fehlende Protokolle nach; ein Fehler hält die anderen nicht auf.
func (h *Handler) runStocktakeProtocols(ctx context.Context) (made, failed int) {
	if h.stocktakeProtocol == nil {
		return 0, 0
	}
	log := componentLog("inventurprotokoll")
	rows, err := h.db.Query(ctx, missingStocktakeDocs)
	if err != nil {
		log.Error().Err(err).Msg("fehlende protokolle nicht lesbar")
		return 0, 0
	}
	type doc struct{ session, kind string }
	due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (doc, error) {
		var d doc
		err := row.Scan(&d.session, &d.kind)
		return d, err
	})
	if err != nil {
		log.Error().Err(err).Msg("fehlende protokolle nicht lesbar")
		return 0, 0
	}
	for _, d := range due {
		ok, err := h.ensureStocktakeProtocol(ctx, d.session, d.kind)
		if err != nil {
			failed++
			log.Warn().Err(err).Str("inventur", d.session).Str("art", d.kind).Msg("protokoll nicht erzeugt")
			continue
		}
		if ok {
			made++
		}
	}
	return made, failed
}

// StartStocktakeProtocols prüft stündlich, ob ein Protokoll fehlt.
func (h *Handler) StartStocktakeProtocols(ctx context.Context) {
	if h.db == nil {
		return
	}
	go certSchedule(ctx, certTimes{first: 3 * time.Minute, every: time.Hour, afterRole: time.Minute, poll: 30 * time.Second},
		func() bool { return h.Mirror().On },
		func() bool {
			if h.maintSkip("inventurprotokolle") {
				return false
			}
			runCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
			defer cancel()
			h.runStocktakeProtocols(runCtx)
			return true
		})
}
