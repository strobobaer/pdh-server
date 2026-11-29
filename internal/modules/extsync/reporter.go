package extsync

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Meldender erkennen (Entwurf 3.6): Der Text einer Fremdspalte, die dem Feld
// „Gemeldet von“ zugeordnet ist, wird beim Anlegen gegen die aktiven Benutzer
// gehalten. Passt er auf GENAU einen, wird dieser Benutzer der Ersteller des
// Vorgangs (und bekommt die Benachrichtigung); der Text steht in jedem Fall als
// „Gemeldet von“ am Vorgang. Mehrere Treffer gelten als „nicht erkannt“ –
// geraten wird nicht.

// FindReporter sucht den aktiven Benutzer zu einem Meldender-Text und liefert
// seine Kennung. ok ist falsch, wenn keiner oder mehr als einer passt.
// Verglichen wird ohne Groß/Klein und ohne doppelte Leerzeichen gegen
//
//   - users.username,
//   - den vollen Namen (Vorname Nachname) und die umgekehrte Form,
//   - die E-Mail-Adresse.
//
// Nur aktive Benutzer (active) kommen in Frage, Systembenutzer und Bots nie.
func FindReporter(ctx context.Context, db *pgxpool.Pool, text string) (userID string, ok bool, err error) {
	name := strings.Join(strings.Fields(text), " ")
	if name == "" {
		return "", false, nil
	}
	rows, err := db.Query(ctx, `
		SELECT u.id::text
		FROM users u
		WHERE u.active
		  AND NOT u.is_system_user
		  AND NOT u.is_bot
		  AND (lower(u.username) = lower($1)
		   OR lower(btrim(coalesce(u.first_name, '') || ' ' || coalesce(u.last_name, ''))) = lower($1)
		   OR lower(btrim(coalesce(u.last_name, '') || ' ' || coalesce(u.first_name, ''))) = lower($1)
		   OR lower(coalesce(u.email, '')) = lower($1))
		LIMIT 2`, name)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", false, err
		}
		found = append(found, id)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	if len(found) != 1 {
		return "", false, nil // keiner oder doppeldeutig: nicht raten
	}
	return found[0], true, nil
}

// ReporterLabel liefert den Anzeigenamen des erkannten Meldenden – für den
// Trockenlauf, der je Zeile zeigt, wer Ersteller würde. Leer, wenn der Text auf
// keinen oder mehr als einen aktiven Benutzer passt (dann bleibt er als
// externer Meldender stehen).
func ReporterLabel(ctx context.Context, db *pgxpool.Pool, text string) (string, error) {
	name := strings.Join(strings.Fields(text), " ")
	if name == "" {
		return "", nil
	}
	rows, err := db.Query(ctx, `
		SELECT btrim(coalesce(u.first_name, '') || ' ' || coalesce(u.last_name, ''))
		FROM users u
		WHERE u.active
		  AND NOT u.is_system_user
		  AND NOT u.is_bot
		  AND (lower(u.username) = lower($1)
		   OR lower(btrim(coalesce(u.first_name, '') || ' ' || coalesce(u.last_name, ''))) = lower($1)
		   OR lower(btrim(coalesce(u.last_name, '') || ' ' || coalesce(u.first_name, ''))) = lower($1)
		   OR lower(coalesce(u.email, '')) = lower($1))
		LIMIT 2`, name)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var label string
		if err := rows.Scan(&label); err != nil {
			return "", err
		}
		found = append(found, label)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(found) != 1 {
		return "", nil
	}
	return found[0], nil
}
