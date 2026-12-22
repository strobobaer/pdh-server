package extsync

import (
	"context"
	"fmt"
	"strings"

	"pdh/internal/core/vorgnr"
)

// PDHNumber liefert die fortlaufende Vorgangsnummer („ST-0012“) des Vorgangs (leer, wenn unbekannt).
func (t *recordTarget) PDHNumber(ctx context.Context, id string) string {
	art, ok := vorgnr.ArtOf(t.refType)
	if !ok {
		return ""
	}
	var n int
	if err := t.db.QueryRow(ctx, `SELECT number FROM `+t.table+` WHERE id = $1::uuid`, id).Scan(&n); err != nil {
		return ""
	}
	return vorgnr.Format(art, n)
}

// AddAck legt die Eingangsbestätigung als Kommentar am Vorgang an (siehe ackTarget).
// Verfasser ist der Systembenutzer. Die Transaktion läuft mit pdh.sync_origin und
// pdh.sync_silent: Der Auslöser stellt nichts in die Warteliste (das Hinausschreiben
// reiht der Lauf selbst ein) und niemand wird benachrichtigt. Der Verlaufseintrag
// actionAck gehört dazu; er schützt vor einem zweiten Kommentar bei Wiederholung. Die
// Zeile des Vorgangs wird gesperrt, damit zwei gleichzeitige Aufrufe nicht beide anlegen.
func (t *recordTarget) AddAck(ctx context.Context, id, text, systemUser string) (bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false, nil
	}
	if systemUser == "" {
		return false, fmt.Errorf("abgleich: Eingangsbestätigung ohne Benutzer")
	}
	comments, _, fk := t.childTables()
	tx, err := t.beginImport(WithSilent(ctx))
	if err != nil {
		return false, fmt.Errorf("abgleich: Eingangsbestätigung: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM `+t.table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&locked); err != nil {
		return false, fmt.Errorf("abgleich: Eingangsbestätigung: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM record_history
		WHERE ref_type = $1 AND ref_id = $2::uuid AND action = $3)`, t.refType, id, actionAck).Scan(&exists); err != nil {
		return false, fmt.Errorf("abgleich: Eingangsbestätigung: %w", err)
	}
	if exists {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+comments+` (`+fk+`, user_id, text, origin)
		VALUES ($1::uuid, $2::uuid, $3, $4)`, id, systemUser, text, originSync); err != nil {
		return false, fmt.Errorf("abgleich: Eingangsbestätigung: %w", err)
	}
	if err := t.note(ctx, tx, id, actionAck, "comment", "", text, noteAckAdded, systemUser); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("abgleich: Eingangsbestätigung: %w", err)
	}
	return true, nil
}
