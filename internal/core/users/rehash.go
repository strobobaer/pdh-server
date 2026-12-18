package users

import (
	"context"

	"golang.org/x/crypto/bcrypt"
)

// PasswordCost: bcrypt-Kostenfaktor für alle neuen Kennwort-Hashes (Sicherheitspaket 5b). Alte Hashes mit
// niedrigeren Kosten bleiben gültig und werden bei der nächsten erfolgreichen Anmeldung neu geschrieben
// (Service.RehashAfterLogin). Nirgends sonst bcrypt.GenerateFromPassword mit DefaultCost aufrufen
// (Wächter TestNoDirectBcryptHashing).
const PasswordCost = 12

// HashPassword erzeugt einen neuen Kennwort-Hash mit PasswordCost.
func HashPassword(pw string) ([]byte, error) {
	return bcrypt.GenerateFromPassword([]byte(pw), PasswordCost)
}

// NeedsRehash: lesbarer bcrypt-Hash mit weniger Kosten als PasswordCost. Sperrwerte (z. B. „!gesperrt“) und
// unlesbare Hashes sind nie neu zu schreiben.
func NeedsRehash(hash string) bool {
	if hash == "" || hash[0] == '!' {
		return false
	}
	c, err := bcrypt.Cost([]byte(hash))
	return err == nil && c < PasswordCost
}

// RehashAfterLogin schreibt den Hash nach erfolgreicher Prüfung mit PasswordCost neu, wenn er weniger Kosten
// hat. Nur aufrufen, nachdem pw gegen u.PasswordHash geprüft wurde. Ändert weder Kennwortalter noch
// Verlauf noch laufende Anmeldungen. Fehler nur zurückgeben (der Aufrufer protokolliert sie).
func (s *Service) RehashAfterLogin(ctx context.Context, u *User, pw string) error {
	if u == nil || pw == "" || !NeedsRehash(u.PasswordHash) {
		return nil
	}
	nh, err := HashPassword(pw)
	if err != nil {
		return err
	}
	return s.repo.rehash(ctx, u.ID, u.PasswordHash, string(nh))
}

// rehash tauscht den Hash nur, wenn er noch der gelesene ist (kein Überschreiben eines inzwischen geänderten
// Kennworts). Der Auslöser users_session_epoch beendet dabei keine Anmeldungen (pdh.rehash).
func (r *Repository) rehash(ctx context.Context, id, oldHash, newHash string) error {
	if r == nil || r.db == nil {
		return nil // Tests ohne Datenbank
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.rehash', 'on', true)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $3 WHERE id = $1 AND password_hash = $2`, id, oldHash, newHash); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
