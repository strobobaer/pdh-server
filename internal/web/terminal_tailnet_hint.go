package web

import (
	"context"
	"time"
)

// Hinweis „Weg“ in der Liste der Kiosk-Terminals (Term 3): Ein Terminal, das seit über drei Tagen
// nur über das Firmennetz kommt, obwohl für diesen Server ein Tailnet-Name hinterlegt ist, ist
// meist am Terminal nicht am Tailnet angemeldet. Es gibt keine eigene Spalte „zuletzt über das
// Tailnet“: Der letzte Tailnet-Weg steht höchstens stündlich in app_settings
// (keyTerminalTailnetSeenPrefix + Geräte-Kennung, updated_at); der Zeitpunkt des Namens ist
// dessen updated_at. Fehlt eine Zeitangabe, zählt die Kopplung – nie ein erfundener Wert.
const (
	keyTerminalTailnetSeenPrefix = "terminal.tailnet_seen."
	terminalTailnetHintAfter     = 3 * 24 * time.Hour
	terminalTailnetSeenEvery     = time.Hour
)

// terminalTailnetHint: soll der Hinweis erscheinen? route ist die Anzeige („LAN“/„Tailnet“/„Cloudflare“),
// nameSet der Zeitpunkt des hinterlegten Tailnet-Namens (nil = keiner eingetragen),
// seen der letzte gemeldete Tailnet-Weg (nil = nie), paired der Kopplungszeitpunkt.
func terminalTailnetHint(route string, online bool, paired time.Time, nameSet, seen *time.Time, now time.Time) bool {
	if route != "LAN" || !online || nameSet == nil {
		return false
	}
	since := paired
	if nameSet.After(since) {
		since = *nameSet
	}
	if seen != nil && seen.After(since) {
		since = *seen
	}
	return now.Sub(since) > terminalTailnetHintAfter
}

// noteTerminalTailnetSeen merkt höchstens stündlich, dass das Gerät über das Tailnet kam.
func (h *Handler) noteTerminalTailnetSeen(ctx context.Context, deviceID string) {
	if h.db == nil || deviceID == "" || h.Mirror().On { // der Spiegel darf nicht schreiben
		return
	}
	// Nur für ein Gerät, das es noch gibt: FOR KEY SHARE wartet auf eine offene Löschung und findet danach nichts.
	if _, err := h.db.Exec(ctx, `WITH d AS (SELECT id FROM terminal_devices WHERE id = $3::uuid FOR KEY SHARE)
		INSERT INTO app_settings (key, value, updated_at) SELECT $1, 'tailnet', NOW() FROM d
		ON CONFLICT (key) DO UPDATE SET updated_at = NOW()
		WHERE app_settings.updated_at < NOW() - make_interval(secs => $2)`,
		keyTerminalTailnetSeenPrefix+deviceID, terminalTailnetSeenEvery.Seconds(), deviceID); err != nil {
		componentLog("terminal").Warn().Err(err).Msg("tailnet-weg des geräts merken")
	}
}

// terminalTailnetNameSetAt: Zeitpunkt, seit dem dieser Server einen gültigen Tailnet-Namen hat (nil = keiner).
func (h *Handler) terminalTailnetNameSetAt(ctx context.Context, topo tailnetTopology) *time.Time {
	if h.terminalTailnetURLFrom(ctx, topo) == "" || h.db == nil {
		return nil
	}
	var at time.Time
	if err := h.db.QueryRow(ctx, `SELECT updated_at FROM app_settings WHERE key = $1`,
		keyTerminalTailnetPrefix+topo.Active).Scan(&at); err != nil {
		return nil
	}
	return &at
}
