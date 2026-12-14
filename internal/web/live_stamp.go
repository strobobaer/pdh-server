package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// Kennung des Stillstand-Stands für /wartung/status („dt“, pdh-live.js). Sie kommt aus den Daten selbst, damit kein
// Schreibweg (Web, Terminal, App, Störung, Abgleich) vergessen werden kann, und gilt so auch am Spiegelserver.
// Nach außen geht nur ein Streuwert: keine Anzahl, keine Anlage, kein Zeitpunkt.

const liveStampTTL = 3 * time.Second // so oft höchstens eine Abfrage je Server, egal wie viele Bildschirme fragen

type liveStamp struct {
	mu  sync.Mutex
	at  time.Time
	val string
}

// downtimeStamp: ändert sich, sobald ein Anlagenstillstand beginnt oder endet; leer, wenn nicht lesbar.
func (h *Handler) downtimeStamp(ctx context.Context) string {
	if h.db == nil {
		return ""
	}
	h.dtStamp.mu.Lock()
	defer h.dtStamp.mu.Unlock()
	if !h.dtStamp.at.IsZero() && time.Since(h.dtStamp.at) < liveStampTTL {
		return h.dtStamp.val
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var total, running int64
	var lastStart, lastEnd string
	err := h.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE ended_at IS NULL AND archived_at IS NULL),
		COALESCE(max(created_at)::text, ''), COALESCE(max(ended_at)::text, '') FROM downtimes`).
		Scan(&total, &running, &lastStart, &lastEnd)
	h.dtStamp.at, h.dtStamp.val = time.Now(), ""
	if err != nil {
		componentLog("live").Warn().Err(err).Msg("stillstand-kennung")
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%d|%s|%s", total, running, lastStart, lastEnd)))
	h.dtStamp.val = hex.EncodeToString(sum[:8])
	return h.dtStamp.val
}
