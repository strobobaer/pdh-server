package web

// Kopplung mit domainctl: Speicher (directory_coupling, directory_devices, Schlüssel in app_settings).

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	errDirectoryCoupled    = &dirError{http.StatusConflict, "Das PDH ist schon gekoppelt.", "kopplung"}
	errDirectoryOldKey     = &dirError{http.StatusUnauthorized, "Schlüssel fehlt oder ist falsch.", ""}
	errDirectoryNotCoupled = &dirError{http.StatusConflict, "Es besteht keine Kopplung.", "kopplung"}
)

// directoryCoupling: die eine Zeile der Kopplung.
type directoryCoupling struct {
	CoupledAt *time.Time
	Device    string
	PeerEnc   string
	LastAlive *time.Time
	Silent    time.Duration
	WarnedAt  *time.Time
	TicketAt  *time.Time
	TicketID  string
}

func (c directoryCoupling) Coupled() bool { return c.CoupledAt != nil }

func (h *Handler) directoryCoupling(ctx context.Context, q dirQuerier) (directoryCoupling, error) {
	return readDirectoryCoupling(ctx, q, "")
}

// lockDirectoryCoupling sperrt die Zeile bis zum Ende der Transaktion: Koppeln, Lösen, Geräteliste und Prüflauf
// kommen so nacheinander dran.
func lockDirectoryCoupling(ctx context.Context, tx pgx.Tx) (directoryCoupling, error) {
	return readDirectoryCoupling(ctx, tx, " FOR UPDATE")
}

func readDirectoryCoupling(ctx context.Context, q dirQuerier, lock string) (c directoryCoupling, err error) {
	var silent int64
	err = q.QueryRow(ctx, `SELECT coupled_at, device, peer_key_enc, last_alive, silent_seconds, warned_at, ticket_at, COALESCE(ticket_id::text, '')
		FROM directory_coupling WHERE id = 'domainctl'`+lock).
		Scan(&c.CoupledAt, &c.Device, &c.PeerEnc, &c.LastAlive, &silent, &c.WarnedAt, &c.TicketAt, &c.TicketID)
	c.Silent = time.Duration(silent) * time.Second
	return c, err
}

// directoryPutKey speichert nur die Prüfsumme; der alte Schlüssel gilt damit nicht mehr.
func directoryPutKey(ctx context.Context, tx pgx.Tx, key string) error {
	if err := putSetting(ctx, tx, keyDirectoryKey, directoryKeyHash(key)); err != nil {
		return err
	}
	return putSetting(ctx, tx, keyDirectoryKeyAt, time.Now().UTC().Format(time.RFC3339))
}

// directoryCouple: neuer Schlüssel, Schnittstelle ein, Zähler auf Anfang.
func (h *Handler) directoryCouple(ctx context.Context, device, key string) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		st, err := lockDirectoryCoupling(ctx, tx)
		if err != nil {
			return err
		}
		if st.Coupled() {
			return errDirectoryCoupled
		}
		if err := directoryPutKey(ctx, tx, key); err != nil {
			return err
		}
		if err := putSetting(ctx, tx, keyDirectoryOn, "1"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM directory_devices`); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE directory_coupling SET coupled_at = now(), device = $1, peer_key_enc = '', old_key_sha256 = '',
			old_key_until = NULL, last_alive = now(), silent_seconds = 0, warned_at = NULL, ticket_at = NULL, ticket_id = NULL`, device)
		return err
	})
}

// directoryUncouple beendet die Kopplung. Benutzer und Verknüpfungen bleiben; Schlüssel und Geräteliste sind weg.
// joint: gemeinsam gelöst – der alte Schlüssel bekommt noch 10 Minuten lang die Antwort „gelöst“.
func (h *Handler) directoryUncouple(ctx context.Context, joint bool, note string) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		st, err := lockDirectoryCoupling(ctx, tx)
		if err != nil {
			return err
		}
		if !st.Coupled() {
			return errDirectoryNotCoupled
		}
		return h.directoryUncoupleTx(ctx, tx, st, joint, note)
	})
}

func (h *Handler) directoryUncoupleTx(ctx context.Context, tx pgx.Tx, st directoryCoupling, joint bool, note string) error {
	// in einem Sicherungspunkt: ein Fehler am Ticket hält das Ende der Kopplung nicht auf
	if err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { return h.directoryTicketNote(ctx, sp, st.TicketID, note) }); err != nil {
		componentLog("domainctl").Error().Err(err).Msg("vermerk am ticket")
	}
	if _, err := tx.Exec(ctx, `UPDATE directory_coupling SET coupled_at = NULL, device = '', peer_key_enc = '', last_alive = NULL,
			silent_seconds = 0, warned_at = NULL, ticket_at = NULL, ticket_id = NULL,
			old_key_sha256 = CASE WHEN $1::boolean THEN COALESCE((SELECT value FROM app_settings WHERE key = $2), '') ELSE '' END,
			old_key_until = CASE WHEN $1::boolean THEN now() + make_interval(secs => $3::float8) END`,
		joint, keyDirectoryKey, directoryOldKeyFor.Seconds()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM app_settings WHERE key IN ($1, $2)`, keyDirectoryKey, keyDirectoryKeyAt); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM directory_devices`)
	return err
}

// directoryJustReleased: gehört der Schlüssel zu einer eben gemeinsam gelösten Kopplung?
func (h *Handler) directoryJustReleased(ctx context.Context, key string) bool {
	var hash string
	err := h.db.QueryRow(ctx, `SELECT old_key_sha256 FROM directory_coupling WHERE coupled_at IS NULL AND old_key_until > now()`).Scan(&hash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("domainctl").Error().Err(err).Msg("gelöste kopplung lesen")
	}
	return err == nil && directoryKeyMatches(hash, key)
}

func (h *Handler) directoryPeerKey() secretKey {
	return h.purposeKey(purposeDirectory, "pdh-directory-peer")
}

// directorySaveDevices ersetzt die ganze Liste. Eine leere Liste heißt: keine Geräte mehr fragen. auth ist der
// Schlüssel der Anfrage: Er muss zur jetzigen Kopplung gehören, sonst träfe eine alte Anfrage die neue Kopplung.
func (h *Handler) directorySaveDevices(ctx context.Context, auth, key string, list []dirDevice) error {
	enc := ""
	if len(list) > 0 {
		var err error
		if enc, err = encryptSecret(h.directoryPeerKey(), key); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		st, err := lockDirectoryCoupling(ctx, tx)
		if err != nil {
			return err
		}
		if !st.Coupled() {
			return errDirectoryNotCoupled
		}
		var hash string
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT value FROM app_settings WHERE key = $1), '')`, keyDirectoryKey).Scan(&hash); err != nil {
			return err
		}
		if !directoryKeyMatches(hash, auth) {
			return errDirectoryOldKey
		}
		if _, err := tx.Exec(ctx, `DELETE FROM directory_devices`); err != nil {
			return err
		}
		for i, d := range list {
			if _, err := tx.Exec(ctx, `INSERT INTO directory_devices (name, pos, address, fingerprint) VALUES ($1, $2, $3, $4)`,
				d.Name, i, d.Adresse, d.Abdruck); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE directory_coupling SET peer_key_enc = $1`, enc)
		return err
	})
}

// dirDeviceRow: Gerät samt letzter Antwort.
type dirDeviceRow struct {
	dirDevice
	State        string
	Main, Domain bool
	LastOK       *time.Time
}

func (h *Handler) directoryDeviceRows(ctx context.Context, q dirQuerier) ([]dirDeviceRow, error) {
	rows, err := q.Query(ctx, `SELECT name, address, fingerprint, state, is_main, domain_ok, last_ok FROM directory_devices ORDER BY pos, name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (d dirDeviceRow, err error) {
		err = row.Scan(&d.Name, &d.Adresse, &d.Abdruck, &d.State, &d.Main, &d.Domain, &d.LastOK)
		return d, err
	})
}
