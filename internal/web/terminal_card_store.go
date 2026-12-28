package web

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// cardSessionIdle: nach so langer Inaktivität endet die Kartensitzung.
const cardSessionIdle = 2 * time.Minute

// Kartensitzung: pro Terminal-Benutzer die Person, die ihre Karte vorgehalten
// hat. Das ist keine PDH-Anmeldung – Rechte werden immer gegen die
// Kartenperson geprüft, nie gegen den Terminal-Benutzer.

// cardSessionStart: Sitzung für das Terminal anlegen oder durch eine andere
// Person ersetzen (setzt beide Zeiten neu).
func (h *Handler) cardSessionStart(ctx context.Context, terminalID, personID string) error {
	return h.cardSessionStartVia(ctx, terminalID, personID, false)
}

// cardSessionStartVia: wie cardSessionStart; viaPassword merkt, dass die Person sich mit Benutzer und Kennwort
// angemeldet hat. Unter „Nur SSO“ öffnet eine solche Sitzung kein PDH (pdhHandoffGate).
func (h *Handler) cardSessionStartVia(ctx context.Context, terminalID, personID string, viaPassword bool) error {
	_, err := h.db.Exec(ctx, `INSERT INTO terminal_card_sessions (terminal_user_id, person_id, started_at, last_seen_at, via_password)
		VALUES ($1::uuid, $2::uuid, now(), now(), $3)
		ON CONFLICT (terminal_user_id) DO UPDATE
		SET person_id = EXCLUDED.person_id, started_at = now(), last_seen_at = now(), via_password = EXCLUDED.via_password`,
		terminalID, personID, viaPassword)
	if err != nil {
		return err
	}
	// andere Person: deren PDH-Sitzungen am Terminal enden (terminal_pdh.go)
	return h.pdhHandoffRevokeTerminal(ctx, terminalID, personID)
}

// cardSessionPerson: Person der gültigen Sitzung; nil, wenn es keine gibt, sie
// abgelaufen ist (Zeile wird dann gelöscht) oder die Person nicht mehr aktiv ist.
func (h *Handler) cardSessionPerson(ctx context.Context, terminalID string) (*users.User, error) {
	var personID string
	var expired bool
	err := h.db.QueryRow(ctx, `SELECT person_id::text, last_seen_at < now() - make_interval(secs => $2)
		FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`,
		terminalID, cardSessionIdle.Seconds()).Scan(&personID, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expired {
		return nil, h.cardSessionExpire(ctx, terminalID)
	}
	ctx, _ = withTFA(ctx)
	tfaLimit(ctx, personID) // Person am Terminal: Karte oder Kennwort ohne Code (twofa.go)
	p, err := h.userByID(ctx, personID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // Person gelöscht oder deaktiviert
	}
	if err != nil {
		return nil, err
	}
	if p == nil || !p.Active {
		return nil, nil
	}
	return p, nil
}

// cardSessionTouch: verlängert nur eine noch gültige Sitzung.
func (h *Handler) cardSessionTouch(ctx context.Context, terminalID string) (bool, error) {
	tag, err := h.db.Exec(ctx, `UPDATE terminal_card_sessions SET last_seen_at = now()
		WHERE terminal_user_id = $1::uuid AND last_seen_at >= now() - make_interval(secs => $2)`,
		terminalID, cardSessionIdle.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// cardSessionExpire: löscht die Sitzung nur, wenn sie (weiterhin) abgelaufen ist.
// Die Bedingung steht im DELETE selbst: Eine zwischen SELECT und DELETE von einer
// anderen HA-Instanz neu gestartete Sitzung bleibt so erhalten.
func (h *Handler) cardSessionExpire(ctx context.Context, terminalID string) error {
	tag, err := h.db.Exec(ctx, `DELETE FROM terminal_card_sessions
		WHERE terminal_user_id = $1::uuid AND last_seen_at < now() - make_interval(secs => $2)`,
		terminalID, cardSessionIdle.Seconds())
	if err == nil && tag.RowsAffected() > 0 { // Karte durch Ruhezeit abgemeldet: auch die PDH-Sitzungen enden
		err = h.pdhHandoffRevokeTerminal(ctx, terminalID, "")
	}
	return err
}

// cardSessionEnd: Sitzung beenden (kein Fehler, wenn keine existiert).
func (h *Handler) cardSessionEnd(ctx context.Context, terminalID string) error {
	_, err := h.db.Exec(ctx, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, terminalID)
	if err != nil {
		return err
	}
	// Kartenabmeldung beendet auch die PDH-Sitzungen am Terminal (terminal_pdh.go)
	return h.pdhHandoffRevokeTerminal(ctx, terminalID, "")
}

// cardPersonCan: darf die Kartenperson (nicht der Terminal-Benutzer) das Recht
// für den Datensatz? Ohne Rechtedienst: nein.
func (h *Handler) cardPersonCan(ctx context.Context, person *users.User, perm, refType, id string) bool {
	if h.rbac == nil || person == nil || h.recordLocked(ctx, person.ID, string(person.Role), refType, id) {
		return false
	}
	return h.rbac.HasPermissionInDepartment(person.ID, string(person.Role), perm, h.recordDepartments(ctx, refType, id))
}
