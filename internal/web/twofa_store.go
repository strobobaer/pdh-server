package web

// Zwei-Faktor: Speicher (user_totp, user_totp_backup). Geheimnis verschlüsselt, Ersatzcodes nur als Prüfsumme,
// jeder Code gilt einmal, Fehlversuche bremsen wie bei der Anmeldung (accountWait).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/totp"
	"pdh/internal/core/users"
)

var (
	errTOTPDone  = errors.New("Zwei-Faktor ist schon eingerichtet.")
	errTOTPOther = errors.New("Der gezeigte Schlüssel gilt nicht mehr. Bitte neu beginnen.")
)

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
		WHERE pdh_totp_admin_counts(u) AND u.id::text <> $1)`, exclude).Scan(&ok)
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
		ON CONFLICT (user_id) DO UPDATE SET secret_enc = EXCLUDED.secret_enc, last_step = 0, used_steps = '{}' WHERE user_totp.confirmed_at IS NULL`, uid, enc)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errTOTPDone
	}
	return secret, nil
}

// totpPrint: Kennung eines Geheimnisses. Sie bindet „angezeigt“ und „bestätigt“ aneinander: Bestätigt wird nur der
// Schlüssel, den dieselbe Anmeldung bzw. Seite gezeigt hat.
func totpPrint(secret []byte) string {
	sum := sha256.Sum256(append([]byte("pdh/totp-print/"), secret...))
	return hex.EncodeToString(sum[:16])
}

// totpShown: das Geheimnis der offenen Einrichtung, wenn es noch das gezeigte ist (print), sonst errTOTPOther.
func (h *Handler) totpShown(ctx context.Context, uid, print string) ([]byte, error) {
	var enc string
	err := h.db.QueryRow(ctx, `SELECT secret_enc FROM user_totp WHERE user_id = $1::uuid AND confirmed_at IS NULL`, uid).Scan(&enc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errTOTPOther
	}
	if err != nil {
		return nil, err
	}
	secret, err := h.openTOTP(enc)
	if err != nil {
		return nil, err
	}
	if print == "" || totpPrint(secret) != print {
		return nil, errTOTPOther
	}
	return secret, nil
}

type totpResult struct {
	OK     bool
	Wait   time.Duration // gebremst
	Codes  []string      // neue Ersatzcodes (nur beim Einrichten)
	Backup bool          // mit einem Ersatzcode
	// PasskeysGone: so viele Passkeys hat der Ersatzcode entfernt (das Telefon fehlt)
	PasskeysGone int64
	// Apps: PDH-Apps, die der Ersatzcode abgemeldet hat
	Apps []endedApp
	// ValidAfter: neue Grenze der Anmeldungen, nachdem ein Ersatzcode alle bisherigen beendet hat
	ValidAfter *time.Time
	// Unchecked: gar nicht verglichen (gebremst, nicht eingerichtet) – kein Fehlversuch des Absenders
	Unchecked bool
}

// renew übernimmt die neue Grenze in die geladene Person: Die Anmeldung, die nach dem Ersatzcode für sie entsteht, gilt.
func (res totpResult) renew(u *users.User) {
	if res.ValidAfter != nil {
		u.TokensValidAfter = res.ValidAfter
	}
}

// totpIsBackup: hat der Code die Form eines Ersatzcodes?
func totpIsBackup(code string) bool { return len(totp.NormalizeBackup(code)) == 10 }

// totpMirrorUsed: Der Spiegel darf nicht schreiben und merkt sich benutzte Schritte je Person im Speicher (Zugriff nur
// unter der Sperre der Person, totpLockKey).
//
// Bekannte Grenze: Der aktive Server erfährt davon nichts. Ein am Spiegel benutzter Code gilt dort in seinem
// Zeitfenster (höchstens 90 Sekunden) noch einmal; ebenso nach einem Neustart des Spiegels.
var totpMirrorUsed sync.Map // uid → []int64

func totpLockKey(uid string) string { return accountKey("2fa", uid, "") }

// totpCheckAt: totpCheck für eine Anfrage – samt Bremse je Absender, wie bei der Kennwortprüfung. Alle Wege, auf denen
// jemand einen Code eingibt, gehen hier durch. Ein Ersatzcode (res.Backup) hat alle Anmeldungen der Person beendet: Der
// Aufrufer stellt eine neue mit res.renew aus oder behält die laufende mit twoFactorKeepSession.
func (h *Handler) totpCheckAt(r *http.Request, uid, code, enrol string) (totpResult, error) {
	res, err := h.factorBrake(r, func(ctx context.Context) (totpResult, error) { return h.totpCheck(ctx, uid, code, enrol) })
	if err == nil && res.Backup {
		h.twoFactorForgetCaches(uid)
		for _, a := range res.Apps {
			appDeviceCache.forget(a.ID) // wirkt sofort, ohne die 30 Sekunden des Zwischenspeichers
		}
	}
	if err == nil && (res.PasskeysGone > 0 || len(res.Apps) > 0) {
		authLog(r, true, "zwei-faktor", "", uid, "", fmt.Sprintf("ersatzcode benutzt: passkeys entfernt: %d, pdh-apps abgemeldet: %d", res.PasskeysGone, len(res.Apps)))
		h.ssoNotifyPerson(r.Context(), uid, backupCodeNotice(res.PasskeysGone > 0, len(res.Apps) > 0))
	}
	return res, err
}

// factorBrake: Prüfung eines zweiten Faktors (Code, Passkey) hinter der Bremse je Absender. Ein Ergebnis ohne OK zählt
// als Fehlversuch, außer es wurde gar nicht verglichen (Unchecked).
func (h *Handler) factorBrake(r *http.Request, check func(context.Context) (totpResult, error)) (totpResult, error) {
	ctx, o := r.Context(), h.requestOrigin(r)
	store, skeys := h.authThrottle(), senderKeys(o)
	rel, ok := h.authSenderLock(ctx, o, skeys[0])
	if !ok {
		return totpResult{Wait: time.Minute}, nil
	}
	defer rel()
	now := h.authNow()
	var res totpResult
	var storeErr error
	_, stop := h.authSenderBlocked(ctx, store, skeys, now, func(kind, _ string, wait time.Duration, _ *users.User) authOutcome {
		if res.Wait = wait; kind == authDown {
			storeErr = errors.New("bremse nicht lesbar")
		}
		return authOutcome{}
	})
	if stop {
		return res, storeErr
	}
	held, release, err := throttleHold(ctx, store, now, nil, skeys)
	if err != nil {
		return res, err
	}
	defer func() { release(h.authNow()) }()
	res, err = check(ctx)
	if err != nil || res.OK || res.Unchecked {
		return res, err
	}
	cctx, cancel := authCountCtx(ctx)
	defer cancel()
	_, snd, err := store.FailBoth(cctx, "", held, now)
	if err != nil {
		return res, err
	}
	if snd.BlockedUntil.After(now) {
		res.Wait = max(res.Wait, snd.BlockedUntil.Sub(now))
	}
	return res, nil
}

// totpCheck prüft den Code der Person. enrol (Kennung des gezeigten Schlüssels, totpPrint) bestätigt eine offene
// Einrichtung und liefert die Ersatzcodes; "" prüft einen eingerichteten Faktor. Ersatzcodes gelten nur bei bestätigter
// Einrichtung und je einmal. Prüfen und Merken geschehen unter einer Sperre je Person.
func (h *Handler) totpCheck(ctx context.Context, uid, code, enrol string) (totpResult, error) {
	res := totpResult{Unchecked: true}
	if h.db == nil || !bareUUIDRe.MatchString(uid) || len(code) > 40 {
		return res, nil
	}
	mirror := h.Mirror().On
	if mirror && enrol != "" {
		return res, nil
	}
	rel, ok := h.authLock.acquire(ctx, totpLockKey(uid))
	if !ok {
		res.Wait = time.Minute
		return res, nil
	}
	defer rel()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	lock := " FOR UPDATE"
	if mirror {
		lock = ""
	}
	if !mirror && enrol == "" && totpIsBackup(code) { // beendet Anmeldungen: users zuerst sperren (Reihenfolge: totpReplaceCodes)
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR NO KEY UPDATE`, uid); err != nil {
			return res, err
		}
	}
	var enc string
	var confirmed bool
	var last int64
	var used []int64
	var fails int
	var until *time.Time
	err = tx.QueryRow(ctx, `SELECT secret_enc, confirmed_at IS NOT NULL, last_step, used_steps, fails, blocked_until
		FROM user_totp WHERE user_id = $1::uuid`+lock, uid).Scan(&enc, &confirmed, &last, &used, &fails, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if confirmed != (enrol == "") {
		return res, nil
	}
	now := h.authNow()
	// Eine Sperre, die länger liefe als die Bremse je sperrt, stammt aus einer vorgehenden Uhr und zählt nicht.
	if until != nil && until.After(now) && !until.After(now.Add(accountWait(fails)+time.Second)) {
		res.Wait = until.Sub(now)
		return res, nil
	}
	secret, err := h.openTOTP(enc)
	if err != nil {
		return res, err
	}
	if enrol != "" && totpPrint(secret) != enrol {
		return res, errTOTPOther
	}
	if mirror {
		return h.totpCheckMirror(ctx, uid, code, secret, last, used, now)
	}
	res.Unchecked = false
	step, ok := totp.Verify(secret, code, now, last, used)
	if ok {
		used = totp.Remember(used, step, now)
	}
	if !ok && confirmed && totpIsBackup(code) {
		tag, err := tx.Exec(ctx, `UPDATE user_totp_backup SET used_at = now()
			WHERE user_id = $1::uuid AND code_hash = $2 AND used_at IS NULL`, uid, totp.HashBackup(uid, code))
		if err != nil {
			return res, err
		}
		if tag.RowsAffected() == 1 {
			ok, res.Backup, step = true, true, last
			gone, err := tx.Exec(ctx, `DELETE FROM user_passkeys WHERE user_id = $1::uuid`, uid)
			if err != nil {
				return res, err
			}
			res.PasskeysGone = gone.RowsAffected()
			if res.Apps, err = endAppDevices(ctx, tx, uid, uid); err != nil {
				return res, err
			}
			for _, a := range res.Apps {
				if err := writeHistory(ctx, tx, "user", uid, "app_device_revoked", "App-Gerät", "", a.Name, "App-Gerät abgemeldet (Ersatzcode benutzt): "+a.Name, uid); err != nil {
					return res, err
				}
			}
			// wer noch irgendwo angemeldet ist (das fehlende Telefon), ist es danach nicht mehr
			if err := tx.QueryRow(ctx, endSessionsSQL+` RETURNING tokens_valid_after`, uid).Scan(&res.ValidAfter); err != nil {
				return res, err
			}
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
	if _, err := tx.Exec(ctx, `UPDATE user_totp SET fails = 0, blocked_until = NULL, last_step = $2, used_steps = $3,
		confirmed_at = COALESCE(confirmed_at, now()) WHERE user_id = $1::uuid`, uid, step, used); err != nil {
		return res, err
	}
	if enrol != "" {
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

// totpCheckMirror: Prüfung am Spiegel – Fehlversuche und benutzte Schritte im Speicher, dieselben Stufen wie sonst. Der
// Aufrufer hält die Sperre der Person.
func (h *Handler) totpCheckMirror(ctx context.Context, uid, code string, secret []byte, last int64, used []int64, now time.Time) (totpResult, error) {
	var res totpResult
	store, key := h.authThrottle(), totpLockKey(uid)
	until, err := store.Blocked(ctx, key, now)
	if err != nil {
		return res, err
	}
	if until.After(now) {
		res.Unchecked, res.Wait = true, until.Sub(now)
		return res, nil
	}
	if v, ok := totpMirrorUsed.Load(uid); ok {
		mem := v.([]int64)
		used = append(append([]int64{}, used...), mem...)
		for _, s := range mem {
			last = max(last, s)
		}
	}
	cctx, cancel := authCountCtx(ctx)
	defer cancel()
	step, ok := totp.Verify(secret, code, now, last, used)
	if !ok {
		st, err := store.FailAccount(cctx, key, now)
		if st.BlockedUntil.After(now) {
			res.Wait = st.BlockedUntil.Sub(now)
		}
		return res, err
	}
	totpMirrorUsed.Store(uid, totp.Remember(used, step, now))
	res.OK = true
	return res, store.Reset(cctx, key)
}

// totpReplaceCodes: neue Ersatzcodes. Sperrreihenfolge überall: users → user_totp → user_totp_backup.
func totpReplaceCodes(ctx context.Context, tx pgx.Tx, uid string) ([]string, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM user_totp WHERE user_id = $1::uuid FOR UPDATE`, uid); err != nil {
		return nil, err
	}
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

// ResetTwoFactor entfernt den zweiten Faktor einer Person samt Passkeys und beendet ihre Anmeldungen (Administrator oder Befehl
// am Server „pdh 2fa-reset“). Die PDH-App wird auf allen Geräten abgemeldet,
// andere gekoppelte Zugänge verlieren „mit zweitem Faktor“.
func ResetTwoFactor(ctx context.Context, db txStarter, uid string) error {
	_, err := resetTwoFactorBy(ctx, db, uid, "")
	return err
}

type txStarter interface {
	Begin(context.Context) (pgx.Tx, error)
}

// resetTwoFactorBy: ResetTwoFactor durch eine Person (by, "" = Befehl am Server). Die abgemeldeten App-Geräte danach aus
// appDeviceCache nehmen.
func resetTwoFactorBy(ctx context.Context, db txStarter, uid, by string) ([]endedApp, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err := resetTwoFactorTx(ctx, tx, uid); err != nil {
		return nil, err
	}
	apps, err := endAppDevices(ctx, tx, uid, by)
	if err != nil {
		return nil, err
	}
	for _, a := range apps {
		if err := writeHistory(ctx, tx, "user", uid, "app_device_revoked", "App-Gerät", "", a.Name, "App-Gerät abgemeldet (Zwei-Faktor zurückgesetzt): "+a.Name, by); err != nil {
			return nil, err
		}
	}
	return apps, tx.Commit(ctx)
}

func resetTwoFactorTx(ctx context.Context, tx pgx.Tx, uid string) error {
	for _, q := range []string{
		// erst sperren, in derselben Reihenfolge wie die Code-Prüfung (user_totp vor user_totp_backup)
		`SELECT 1 FROM users WHERE id = $1::uuid FOR NO KEY UPDATE`,
		`SELECT 1 FROM user_totp WHERE user_id = $1::uuid FOR UPDATE`,
		`DELETE FROM user_totp_backup WHERE user_id = $1::uuid`,
		`DELETE FROM user_passkeys WHERE user_id = $1::uuid`,
		`DELETE FROM user_totp WHERE user_id = $1::uuid`,
		endSessionsSQL,
		`DELETE FROM login_devices WHERE user_id = $1::uuid`,
		`UPDATE mcp_tokens SET mfa = false, revoked_at = COALESCE(revoked_at, now()) WHERE user_id = $1::uuid`,
		`UPDATE app_devices SET mfa = false, qr_login_at = NULL WHERE user_id = $1::uuid`,
		`UPDATE terminal_devices SET mfa = false WHERE user_id = $1::uuid`,
		`DELETE FROM terminal_pairing_codes WHERE user_id = $1::uuid`,
	} {
		if _, err := tx.Exec(ctx, q, uid); err != nil {
			return err
		}
	}
	return nil
}

// TwoFactorOff schaltet die Regel aus (Befehl am Server „pdh 2fa-aus“); wirkt am laufenden Server nach fünf Sekunden.
func TwoFactorOff(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}) error {
	_, err := db.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, 'off', now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, twoFactorSetting)
	return err
}
