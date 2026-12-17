package readings

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Plausibilitätsprüfung (je Messwert zuschaltbar): Ab dem zweiten gültigen Wert wird die Abweichung zum
// Vorwert (Prozent und/oder absolut) und Min/Max geprüft. Nur Zahlen. Ein unplausibler Wert wird rot
// angezeigt und von Hand nur nach Bestätigung „Wert stimmt“ mit Grund gespeichert (siehe Write).

const (
	// PlausBad: der Wert hat die Prüfung nicht bestanden.
	PlausBad = "implausible"
	// PlausUnchecked: die Prüfung war nicht möglich (Vorwert nicht lesbar) – am Wert vermerkt.
	PlausUnchecked = "unchecked"
)

// plausEps: Rundungstoleranz beim Vergleich mit den Grenzen (20 % sind genau 20 %).
const plausEps = 1e-9

// judgePlausible bewertet num gegen den Vorwert prev (gemessen prevAt). bad = unplausibel; text nennt
// jede verletzte Bedingung mit Vorwert und erlaubter Grenze.
func judgePlausible(c Config, num, prev float64, prevAt time.Time) (bad bool, text string) {
	diff := math.Abs(num - prev)
	var allowed []string
	if c.PlausPct != nil && prev != 0 && diff/math.Abs(prev)*100 > *c.PlausPct*(1+plausEps) {
		allowed = append(allowed, "±"+Format(*c.PlausPct)+" %")
	}
	if c.PlausAbs != nil && diff > *c.PlausAbs*(1+plausEps) {
		allowed = append(allowed, "±"+withUnit(*c.PlausAbs, c.Unit))
	}
	var why []string
	if len(allowed) > 0 {
		why = append(why, "Vorwert "+withUnit(prev, c.Unit)+" ("+prevAt.In(time.Local).Format("02.01.")+"), erlaubt "+strings.Join(allowed, " und "))
	}
	switch {
	case c.Min != nil && c.Max != nil && (num < *c.Min || num > *c.Max):
		why = append(why, "außerhalb "+Format(*c.Min)+"–"+withUnit(*c.Max, c.Unit))
	case c.Min != nil && num < *c.Min:
		why = append(why, "unter dem Minimum "+withUnit(*c.Min, c.Unit))
	case c.Max != nil && num > *c.Max:
		why = append(why, "über dem Maximum "+withUnit(*c.Max, c.Unit))
	}
	return len(why) > 0, strings.Join(why, "; ")
}

// plausibility prüft einen neuen Zahlenwert in tx. state "" = in Ordnung oder nicht zu prüfen (kein Vorwert);
// PlausBad = unplausibel (text nennt den Grund); PlausUnchecked = Vorwert nicht lesbar. Die Abfrage des
// Vorwerts läuft in einem Sicherungspunkt, damit ein Lesefehler die Transaktion nicht abbricht.
func plausibility(ctx context.Context, tx pgx.Tx, c Config, e Entry, num float64, at time.Time, oldID string) (state, text string) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return PlausUnchecked, "Vorwert nicht lesbar – Plausibilität nicht geprüft"
	}
	var prev float64
	var prevAt time.Time
	err = sp.QueryRow(ctx, `SELECT value_num, measured_at FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid
		AND voided_at IS NULL AND value_num IS NOT NULL AND measured_at <= $3 AND id IS DISTINCT FROM NULLIF($4, '')::uuid
		AND NOT (plaus_state = 'implausible' AND note NOT LIKE 'Wert stimmt –%') -- gekennzeichnete, nie bestätigte Ausreißer sind kein Maßstab
		ORDER BY measured_at DESC, entered_at DESC LIMIT 1`, e.InfraID, e.FieldID, at, oldID).Scan(&prev, &prevAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		_ = sp.Commit(ctx)
		return "", ""
	case err != nil:
		_ = sp.Rollback(ctx)
		return PlausUnchecked, "Vorwert nicht lesbar – Plausibilität nicht geprüft"
	}
	if err := sp.Commit(ctx); err != nil {
		return PlausUnchecked, "Vorwert nicht lesbar – Plausibilität nicht geprüft"
	}
	if bad, why := judgePlausible(c, num, prev, prevAt); bad {
		return PlausBad, clipPlaus(why)
	}
	// Prozent von 0 ist nicht definiert: ohne absolute Grenze bleibt die Prozentprüfung unmöglich – das steht am Wert
	if prev == 0 && c.PlausPct != nil && c.PlausAbs == nil {
		return PlausUnchecked, "Vorwert 0 – Prozentprüfung nicht möglich"
	}
	return "", ""
}

// clipPlaus: der Text am Wert, höchstens 480 Zeichen (die Spalte nimmt 500).
func clipPlaus(s string) string {
	if r := []rune(s); len(r) > 480 {
		return string(r[:480])
	}
	return s
}

// plausNote: der Grund einer bestätigten Abweichung, so wie er am Wert steht (höchstens 500 Zeichen).
func plausNote(grund string) string {
	n := []rune("Wert stimmt – " + strings.TrimSpace(grund))
	if len(n) > 500 {
		n = n[:500]
	}
	return string(n)
}

// plausibleError: die Rückfrage zu einem unplausiblen Wert.
func plausibleError(c Config, num float64, text, infraID string) error {
	return &RiseError{InfraID: infraID, Implausible: true,
		Msg: fmt.Sprintf("%s: %s wirkt unplausibel (%s). Stimmt der Wert? Bitte den Grund angeben und bestätigen.", c.Name, withUnit(num, c.Unit), text)}
}
