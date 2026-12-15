// Paket feedtext: Einträge in Ursache und Lösung eines Vorgangs. Jeder Eintrag heißt
// „TT.MM.JJJJ HH:MM Name: Text“, Einträge stehen durch eine Leerzeile getrennt (der Baustein
// „Meldungen des Vorgangs“ zerlegt sie wieder). Der Abschluss über den Assistenten darf eine
// im Lesebereich ergänzte Lösung nicht ersetzen – er hängt seinen Text an (MergeResolution).
package feedtext

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ResolutionForClose sperrt die Zeile des Vorgangs (table: feste Tabelle des Aufrufers, nie
// Eingabe) und liefert die Lösung, die der Abschluss schreibt: eine eingetragene bleibt, der
// Text des Assistenten wird angehängt (MergeResolution). userID: Person für den Kopf.
func ResolutionForClose(ctx context.Context, tx pgx.Tx, table, id, userID, incoming string) (string, error) {
	var existing string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(resolution, '') FROM `+table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&existing); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return incoming, nil // nichts zu schreiben, der Abschluss meldet es selbst
		}
		return "", err
	}
	if strings.TrimSpace(existing) == "" || userID == "" {
		return MergeResolution(existing, incoming, "Unbekannt", time.Now()), nil
	}
	var name string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(TRIM(first_name || ' ' || last_name), ''), username, '') FROM users WHERE id = $1::uuid`, userID).Scan(&name); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	name = strings.ReplaceAll(strings.TrimSpace(name), ":", " ")
	if name == "" {
		name = "Unbekannt"
	}
	return MergeResolution(existing, incoming, name, time.Now()), nil
}

// Sep trennt Einträge.
const Sep = "\n\n"

// head: Kopf eines Eintrags („Datum[ Zeit] Name:“).
var head = regexp.MustCompile(`\A\d{2}\.\d{2}\.\d{4}(?: \d{2}:\d{2})?\s+[^:\n]{1,80}:[ \t]*`)

// Normalize: Leerzeilen im Text würden einen Eintrag teilen – sie werden zu einem Zeilenumbruch.
func Normalize(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for strings.Contains(text, "\n\n") {
		text = strings.ReplaceAll(text, "\n\n", "\n")
	}
	return strings.TrimSpace(text)
}

// Line: ein Eintrag mit Kopf.
func Line(now time.Time, name, text string) string {
	return now.Format("02.01.2006 15:04") + " " + name + ": " + Normalize(text)
}

// Entries zerlegt eine Lösung in ihre Einträge. Getrennt wird nur vor einem Absatz mit Kopf:
// Was davor steht, auch mit Leerzeilen, ist der erste Eintrag. Leerer Text: keine Einträge.
func Entries(s string) []string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return nil
	}
	var out []string
	for _, b := range strings.Split(s, Sep) {
		if len(out) == 0 || head.MatchString(strings.TrimSpace(b)) {
			out = append(out, strings.TrimSpace(b))
		} else {
			out[len(out)-1] += Sep + b
		}
	}
	return out
}

// Body ist der Text eines Eintrags ohne Kopf.
func Body(entry string) string { return strings.TrimSpace(head.ReplaceAllString(entry, "")) }

// lastBody: Text des letzten Eintrags ohne Kopf.
func lastBody(existing string) (whole, body string) {
	blocks := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), Sep)
	for i := len(blocks) - 1; i >= 0; i-- {
		if b := strings.TrimSpace(blocks[i]); b != "" {
			return b, strings.TrimSpace(head.ReplaceAllString(b, ""))
		}
	}
	return "", ""
}

// MergeResolution: neue Lösung eines Abschlusses. Ist schon etwas eingetragen, wird es nie
// ersetzt: der Text wird als neuer Eintrag angehängt, es sei denn er ist gleich dem letzten
// Eintrag (der Assistent öffnet mit der eingetragenen Lösung vorbelegt). Ein leerer Text
// lässt die Lösung, wie sie ist.
func MergeResolution(existing, incoming, name string, now time.Time) string {
	in := Normalize(incoming)
	if strings.TrimSpace(existing) == "" {
		return incoming // nichts eingetragen: wie bisher unverändert
	}
	if in == "" {
		return existing
	}
	if whole, body := lastBody(existing); in == whole || in == body {
		return existing
	}
	return existing + Sep + Line(now, name, in)
}
