package web

// Personen einer Anfrage: eine Stelle für alle Wege, die eine Person oder ihre Rolle selbst aus der Datenbank laden.
//
//   - loadPerson / roleOf: jemand, dessen Rechte oder Sicht in dieser Anfrage zählen. Ohne zweiten Faktor kommt die
//     beschränkte Rolle zurück (limitRole, twofa.go).
//   - loadAccount: ein Konto als Gegenstand – das verwaltete Konto, die Person einer laufenden Anmeldung, die
//     Kennwortprüfung. Nie für Rechte der handelnden Person verwenden.
//
// Andere direkte Wege zu users.GetByID oder zu „SELECT role … FROM users WHERE id“ lässt TestPersonsLoadedInOnePlace
// nicht zu; Ausnahmen stehen dort mit Begründung.

import (
	"context"

	"pdh/internal/core/users"
)

// loadPerson: die Person mit den Rechten, die sie in dieser Anfrage hat.
func (h *Handler) loadPerson(ctx context.Context, id string) (*users.User, error) {
	u, err := h.users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return h.limitUser(ctx, u), nil
}

// loadAccount: das Konto, wie es gespeichert ist (Rolle ohne Beschränkung der Anfrage).
func (h *Handler) loadAccount(ctx context.Context, id string) (*users.User, error) {
	return h.users.GetByID(ctx, id)
}

// roleOf: die Rolle der Person, wie sie in dieser Anfrage wirkt.
func (h *Handler) roleOf(ctx context.Context, uid string) (string, error) {
	var role string
	if err := h.db.QueryRow(ctx, `SELECT role::text FROM users WHERE id = $1::uuid`, uid).Scan(&role); err != nil {
		return "", err
	}
	return h.limitRole(ctx, uid, role), nil
}
