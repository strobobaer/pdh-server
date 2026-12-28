package web

// Zwei-Faktor: Speicher (user_totp, user_totp_backup). Geheimnis verschlüsselt, Ersatzcodes nur als Prüfsumme,
// jeder Code gilt einmal, Fehlversuche bremsen wie bei der Anmeldung (accountWait).

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/totp"
)

var errTOTPDone = errors.New("Zwei-Faktor ist schon eingerichtet.")

// totpKey: eigener Schlüssel für die Geheimnisse (mit in der Schlüsselumstellung, secret_rewrite.go).
func (h *Handler) totpKey() secretKey { return h.purposeKey(purposeTOTP, "pdh-totp") }

func (h *Handler) sealTOTP(secret []byte) (string, error) {
	return encryptSecret(h.totpKey(), totp.EncodeSecret(secret))
}

func (h *Handler) openTOTP(enc string) ([]byte, error) {
	plain, err := decryptSecret(h.totpKey(), enc)
	if err != nil {
		return nil, err
	}
	return totp.DecodeSecret(plain)
}

// totpActive: hat die Person den zweiten Faktor eingerichtet? Ein Lesefehler ist ein Fehler (nie „nein“).
func (h *Handler) totpActive(ctx context.Context, uid string) (bool, error) {
	if h.db == nil || !bareUUIDRe.MatchString(uid) {
		return false, nil
	}
	var ok bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = $1::uuid AND confirmed_at IS NOT NULL)`, uid).Scan(&ok)
	return ok, err
}

// totpAdminExists: gibt es einen aktiven Administrator mit zweitem Faktor (außer exclude)?
func (h *Handler) totpAdminExists(ctx context.Context, exclude string) (bool, error) {
	var ok bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users u JOIN user_totp t ON t.user_id = u.id AND t.confirmed_at IS NOT NULL
		WHERE u.role::text = 'admin' AND u.active AND u.id::text <> $1)`, exclude).Scan(&ok)
	return ok, err
}

// totpPending: Geheimnis einer offenen Einrichtung; renew erzeugt ein neues.
func (h *Handler) totpPending(ctx context.Context, uid string, renew bool) ([]byte, error) {
	var enc string
	var confirmed bool
	err := h.db.QueryRow(ctx, `SELECT secret_enc, confirmed_at IS NOT NULL FROM user_totp WHERE user_id = $1::uuid`, uid).Scan(&enc, &confirmed)
	switch {
	case err == nil && confirmed:
		return nil, errTOTPDone
	case err == nil && !renew:
		return h.openTOTP(enc)
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	secret, err := totp.NewSecret()
	if err != nil {
		return nil, err
	}
	if enc, err = h.sealTOTP(secret); err != nil {
		return nil, err
	}
	// Fehlversuche und Sperre bleiben beim Erneuern stehen (sonst ließe sich die Bremse zurücksetzen).
	tag, err := h.db.Exec(ctx, `INSERT INTO user_totp (user_id, secret_enc) VALUES ($1::uuid, $2)
		ON CONFLICT (user_id) DO UPDATE SET secret_enc = EXCLUDED.secret_enc, last_step = 0 WHERE user_totp.confirmed_at IS NULL`, uid, enc)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errTOTPDone
	}
	return secret, nil
}

type totpResult struct {
	OK     bool
	Wait   time.Duration // gebremst
	Codes  []string      // neue Ersatzcodes (nur beim Einrichten)
	Backup bool          // mit einem Ersatzcode
}

// totpMirrorSteps: am Spiegel (nur lesende Datenbank) merkt sich der Server benutzte Zeitschritte im Speicher.
var totpMirrorSteps sync.Map

// totpCheck prüft den Code der Person. enrol: bestätigt eine offene Einrichtung und liefert die Ersatzcodes.
// Ersatzcodes gelten nur bei bestätigter Einrichtung und je einmal.
func (h *Handler) totpCheck(ctx context.Context, uid, code string, enrol bool) (totpResult, error) {
	var res totpResult
	if h.db == nil || !bareUUIDRe.MatchString(uid) || len(code) > 40 {
		return res, nil
	}
	mirror := h.Mirror().On
	if mirror && enrol {
		return res, nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	lock := " FOR UPDATE"
	if mirror {
		lock = ""
	}
	var enc string
	var confirmed bool
	var last int64
	var fails int
	var until *time.Time
	err = tx.QueryRow(ctx, `SELECT secret_enc, confirmed_at IS NOT NULL, last_step, fails, blocked_until
		FROM user_totp WHERE user_id = $1::uuid`+lock, uid).Scan(&enc, &confirmed, &last, &fails, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if confirmed == enrol {
		return res, nil
	}
	now := h.authNow()
	if until != nil && until.After(now) {
		res.Wait = until.Sub(now)
		return res, nil
	}
	secret, err := h.openTOTP(enc)
	if err != nil {
		return res, err
	}
	if mirror {
		if v, ok := totpMirrorSteps.Load(uid); ok {
			last = max(last, v.(int64))
		}
		step, ok := totp.Verify(secret, code, now, last)
		if ok {
			totpMirrorSteps.Store(uid, step)
		}
		res.OK = ok
		return res, nil
	}
	step, ok := totp.Verify(secret, code, now, last)
	if !ok && confirmed && len(totp.NormalizeBackup(code)) == 10 {
		tag, err := tx.Exec(ctx, `UPDATE user_totp_backup SET used_at = now()
			WHERE user_id = $1::uuid AND code_hash = $2 AND used_at IS NULL`, uid, totp.HashBackup(uid, code))
		if err != nil {
			return res, err
		}
		if tag.RowsAffected() == 1 {
			ok, res.Backup, step = true, true, last
		}
	}
	if !ok {
		fails++
		var block *time.Time
		if w := accountWait(fails); w > 0 {
			t := now.Add(w)
			block, res.Wait = &t, w
		}
		if _, err := tx.Exec(ctx, `UPDATE user_totp SET fails = $2, blocked_until = $3 WHERE user_id = $1::uuid`, uid, fails, block); err != nil {
			return res, err
		}
		return res, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `UPDATE user_totp SET fails = 0, blocked_until = NULL, last_step = $2,
		confirmed_at = COALESCE(confirmed_at, now()) WHERE user_id = $1::uuid`, uid, step); err != nil {
		return res, err
	}
	if enrol {
		if res.Codes, err = totpReplaceCodes(ctx, tx, uid); err != nil {
			return res, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	res.OK = true
	return res, nil
}

func totpReplaceCodes(ctx context.Context, tx pgx.Tx, uid string) ([]string, error) {
	codes, err := totp.NewBackupCodes()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM user_totp_backup WHERE user_id = $1::uuid`, uid); err != nil {
		return nil, err
	}
	for _, c := range codes {
		if _, err := tx.Exec(ctx, `INSERT INTO user_totp_backup (user_id, code_hash) VALUES ($1::uuid, $2)`, uid, totp.HashBackup(uid, c)); err != nil {
			return nil, err
		}
	}
	return codes, nil
}

// ResetTwoFactor entfernt den zweiten Faktor einer Person und beendet ihre Anmeldungen (Administrator oder Befehl
// am Server „pdh 2fa-reset“). Gekoppelte Zugänge verlieren „mit zweitem Faktor“.
func ResetTwoFactor(ctx context.Context, db interface {
	Begin(context.Context) (pgx.Tx, error)
}, uid string) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	for _, q := range []string{
		`DELETE FROM user_totp_backup WHERE user_id = $1::uuid`,
		`DELETE FROM user_totp WHERE user_id = $1::uuid`,
		`UPDATE users SET tokens_valid_after = date_trunc('second', now()) + interval '1 second' WHERE id = $1::uuid`,
		`DELETE FROM login_devices WHERE user_id = $1::uuid`,
		`UPDATE mcp_tokens SET mfa = false, revoked_at = COALESCE(revoked_at, now()) WHERE user_id = $1::uuid`,
		`UPDATE app_devices SET mfa = false WHERE user_id = $1::uuid`,
		`UPDATE terminal_devices SET mfa = false WHERE user_id = $1::uuid`,
		`DELETE FROM terminal_pairing_codes WHERE user_id = $1::uuid`,
	} {
		if _, err := tx.Exec(ctx, q, uid); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
