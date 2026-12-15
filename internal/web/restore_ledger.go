package web

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/ledger"
)

// Wiederherstellung und festgeschriebenes Lagerbuch (Inventur Paket A, FE-7, FE-16, FE-17).
//
// Die Festschreibungs-Auslöser (trg_pdh_frozen_*) sind während der ganzen Wiederherstellung aus
// und werden erst nach den erneut angewendeten Migrationen wieder eingeschaltet – die Migration
// trägt bei älteren Sicherungen Altdaten nach und setzt das Ur-Siegel neu. Alles geschieht in
// der Transaktion der Wiederherstellung: scheitert sie, bleibt der alte Stand samt Auslösern.

// ledgerMigration: mit ihr kamen Festschreibung, Inventurnummern und Siegel.
const ledgerMigration = 282

// ledgerTables: mit Migration 282 angelegt. Fehlen sie in einer (älteren) Sicherung, werden sie
// trotzdem geleert – ihre Zeilen gehören zu Buchungen und Inventuren, die ersetzt werden.
var ledgerTables = []string{
	"inventory_count_entries", "inventory_confirmations", "inventory_session_nodes",
	"inventory_session_events", "inventory_number_counters", "stock_movement_relinks", "ledger_seals",
}

// sealEventsTable: der Verlauf der Wiederherstellungen wird nie zurückgedreht.
const sealEventsTable = "ledger_seal_events"

// setFrozenTriggers schaltet alle Festschreibungs-Auslöser ein oder aus, auch die auf Tabellen,
// die nicht in der Sicherung stehen.
func setFrozenTriggers(ctx context.Context, tx pgx.Tx, on bool) error {
	rows, err := tx.Query(ctx, `
		SELECT t.tgrelid::regclass::text, t.tgname
		  FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		 WHERE NOT t.tgisinternal AND c.relnamespace = 'public'::regnamespace
		   AND t.tgname LIKE 'trg\_pdh\_frozen\_%'`)
	if err != nil {
		return err
	}
	type trg struct{ table, name string }
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (trg, error) {
		var t trg
		err := row.Scan(&t.table, &t.name)
		return t, err
	})
	if err != nil {
		return err
	}
	state := "DISABLE"
	if on {
		state = "ENABLE"
	}
	for _, t := range all {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s %s TRIGGER %s`, t.table, state, pgx.Identifier{t.name}.Sanitize())); err != nil {
			return fmt.Errorf("auslöser %s: %w", t.name, err)
		}
	}
	return nil
}

// ledgerBeforeLoad bereitet das Laden vor und liefert die zusätzlich zu leerenden Tabellen.
func ledgerBeforeLoad(ctx context.Context, tx pgx.Tx, have map[string]bool, tables []string, schema int) ([]string, error) {
	// nicht gleichzeitig versiegeln
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, ledger.LockName); err != nil {
		return nil, err
	}
	if err := setFrozenTriggers(ctx, tx, false); err != nil {
		return nil, err
	}
	var extra []string
	for _, t := range ledgerTables {
		if have[t] && !slices.Contains(tables, t) {
			extra = append(extra, t)
		}
	}
	if slices.Contains(tables, sealEventsTable) {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE pdh_keep_seal_events ON COMMIT DROP AS SELECT * FROM `+sealEventsTable); err != nil {
			return nil, err
		}
	}
	// Ältere Sicherungen kennen die Inventurnummer nicht; die Migration trägt sie nach und
	// setzt die Pflicht wieder.
	if schema < ledgerMigration && slices.Contains(tables, "inventory_sessions") {
		if _, err := tx.Exec(ctx, `ALTER TABLE inventory_sessions ALTER COLUMN fiscal_year DROP NOT NULL,
			ALTER COLUMN fiscal_year_end DROP NOT NULL, ALTER COLUMN seq DROP NOT NULL`); err != nil {
			return nil, err
		}
	}
	return extra, nil
}

// ledgerAfterLoad stellt den behaltenen Verlauf wieder her; der Stand dieses Servers gewinnt vor
// Zeilen der Sicherung mit derselben Kennung.
func ledgerAfterLoad(ctx context.Context, tx pgx.Tx, tables []string) error {
	if !slices.Contains(tables, sealEventsTable) {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+sealEventsTable+` WHERE id IN (SELECT id FROM pdh_keep_seal_events)`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+sealEventsTable+` SELECT * FROM pdh_keep_seal_events`)
	return err
}

// ledgerRestoreEvent hält die Wiederherstellung im Siegelverlauf fest (FE-16) und liefert den
// Hinweis für das Ergebnis. Die Prüfung des Lagerbuchs nennt daraus die Lücke zwischen
// Sicherung und Wiederherstellung.
func ledgerRestoreEvent(ctx context.Context, tx pgx.Tx, man *backupManifest) (string, error) {
	var backupAt, backupDay, restoreDay, sealedUntil, sealedText string
	var daySeals bool
	if err := tx.QueryRow(ctx, `
		SELECT to_char($1::timestamptz AT TIME ZONE pdh_local_tz(), 'DD.MM.YYYY HH24:MI'),
		       pdh_local_day($1::timestamptz)::text, pdh_local_day(now())::text,
		       COALESCE(max(day)::text, ''), COALESCE(to_char(max(day), 'DD.MM.YYYY'), ''),
		       COALESCE(bool_or(kind = 'day'), false)
		  FROM ledger_seals`, man.CreatedAt).Scan(&backupAt, &backupDay, &restoreDay, &sealedUntil, &sealedText, &daySeals); err != nil {
		return "", err
	}
	msg := "Sicherung vom " + backupAt + " wiederhergestellt"
	switch {
	case man.SchemaVersion < ledgerMigration:
		msg += ", Altbestand neu versiegelt"
	case sealedText != "":
		msg += ", Siegel bis " + sealedText + " übernommen"
	}
	details, err := json.Marshal(map[string]any{
		"backup_at": man.CreatedAt, "backup_schema": man.SchemaVersion, "backup_day": backupDay,
		"restore_day": restoreDay, "sealed_until": sealedUntil, "day_seals": daySeals,
	})
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ledger_seal_events (kind, message, details) VALUES ('restore', $1, $2::jsonb)`,
		msg, strings.TrimSpace(string(details))); err != nil {
		return "", err
	}
	return "Lagerbuch: " + msg, nil
}
