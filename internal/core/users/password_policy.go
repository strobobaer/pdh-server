package users

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// Passwort-Richtlinie (Server-Einstellungen → Passwoerter). Sie steht als
// JSON in app_settings und gilt sofort fuer alle neuen Passwoerter:
// Anmeldeseite, „Passwort vergessen“, Mein Konto und Benutzerstamm.

const PolicySettingKey = "password_policy"

// Grenzen: bcrypt nutzt hoechstens 72 Bytes, unter 8 Zeichen ist nichts sicher.
const (
	MinPasswordFloor = 8
	MaxPasswordBytes = 72
	MaxHistory       = 24
	MaxLater         = 10 // so oft laesst sich ein Wechsel hoechstens verschieben
)

type PasswordPolicy struct {
	MinLength      int  `json:"min_length"`
	RequireUpper   bool `json:"require_upper"`
	RequireLower   bool `json:"require_lower"`
	RequireDigit   bool `json:"require_digit"`
	RequireSpecial bool `json:"require_special"`
	MaxAgeDays     int  `json:"max_age_days"` // 0 = laeuft nie ab
	History        int  `json:"history"`      // die letzten N Passwoerter sind gesperrt (0 = aus)
	// Wechsel erzwingen ...
	ChangeOnFirstLogin    bool `json:"change_on_first_login"`    // ... bei neu angelegten Konten
	ChangeAfterAdminReset bool `json:"change_after_admin_reset"` // ... wenn ein Administrator das Passwort setzt
	// LaterMax: so oft darf „Später“ gedrueckt werden (abgelaufen oder verlangt, nie bei einem vergebenen
	// Passwort); 0 = sofort. Gespeicherte Richtlinien ohne diesen Wert bekommen die Vorgabe.
	LaterMax int `json:"later_max"`
}

// DefaultPolicy: bisheriges Verhalten (8 Zeichen) plus Wechselzwang, dreimal verschiebbar.
func DefaultPolicy() PasswordPolicy {
	return PasswordPolicy{MinLength: MinPasswordFloor, ChangeOnFirstLogin: true, ChangeAfterAdminReset: true, LaterMax: 3}
}

// Normalize haelt die Werte in sinnvollen Grenzen.
func (p PasswordPolicy) Normalize() PasswordPolicy {
	p.MinLength = min(max(p.MinLength, MinPasswordFloor), MaxPasswordBytes)
	p.MaxAgeDays = min(max(p.MaxAgeDays, 0), 3650)
	p.History = min(max(p.History, 0), MaxHistory)
	p.LaterMax = min(max(p.LaterMax, 0), MaxLater)
	return p
}

// Rules: die Regeln in Anwendersprache (fuer Formulare und Fehlermeldungen).
func (p PasswordPolicy) Rules() []string {
	r := []string{fmt.Sprintf("mindestens %d Zeichen", p.MinLength)}
	if p.RequireUpper {
		r = append(r, "ein Großbuchstabe")
	}
	if p.RequireLower {
		r = append(r, "ein Kleinbuchstabe")
	}
	if p.RequireDigit {
		r = append(r, "eine Ziffer")
	}
	if p.RequireSpecial {
		r = append(r, "ein Sonderzeichen")
	}
	if p.History > 0 {
		r = append(r, fmt.Sprintf("nicht eines der letzten %d Passwörter", p.History))
	}
	return r
}

// Validate prueft Laenge und Zeichenarten (nicht die Wiederverwendung).
func (p PasswordPolicy) Validate(pw string) error {
	p = p.Normalize()
	if len(pw) > MaxPasswordBytes {
		return fmt.Errorf("Das Passwort darf höchstens %d Zeichen lang sein.", MaxPasswordBytes)
	}
	var upper, lower, digit, special bool
	for _, c := range pw {
		switch {
		case unicode.IsUpper(c):
			upper = true
		case unicode.IsLower(c):
			lower = true
		case unicode.IsDigit(c):
			digit = true
		case !unicode.IsSpace(c):
			special = true
		}
	}
	var miss []string
	if len([]rune(pw)) < p.MinLength {
		miss = append(miss, fmt.Sprintf("mindestens %d Zeichen", p.MinLength))
	}
	if p.RequireUpper && !upper {
		miss = append(miss, "ein Großbuchstabe")
	}
	if p.RequireLower && !lower {
		miss = append(miss, "ein Kleinbuchstabe")
	}
	if p.RequireDigit && !digit {
		miss = append(miss, "eine Ziffer")
	}
	if p.RequireSpecial && !special {
		miss = append(miss, "ein Sonderzeichen")
	}
	if len(miss) > 0 {
		return fmt.Errorf("Das Passwort erfüllt die Richtlinie nicht – es fehlt: %s.", strings.Join(miss, ", "))
	}
	return nil
}

// LoadPolicy liest die Richtlinie; ohne Eintrag gilt DefaultPolicy.
func (r *Repository) LoadPolicy(ctx context.Context) PasswordPolicy {
	p := DefaultPolicy()
	var raw string
	if err := r.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, PolicySettingKey).Scan(&raw); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	return p.Normalize()
}

// SavePolicy speichert die Richtlinie.
func (r *Repository) SavePolicy(ctx context.Context, p PasswordPolicy) error {
	b, err := json.Marshal(p.Normalize())
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, PolicySettingKey, string(b))
	return err
}

// storePassword setzt Hash, Wechselzwang und Zeitpunkt und merkt sich den Hash. assigned: Ein Administrator hat dieses
// Passwort vergeben (auch ohne sofortigen Wechselzwang) – ein faelliger Wechsel laesst sich dann nie verschieben, bis die
// Person selbst ein Passwort waehlt. „Später“ zaehlt mit jedem neuen Passwort von vorn; password_later_seq laeuft weiter,
// damit kein frueher ausgestelltes Wechsel-Token noch einmal gilt.
func (r *Repository) storePassword(ctx context.Context, id, hash string, mustChange, assigned bool) error {
	tag, err := r.db.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_password = $3, password_assigned = $4,
		password_later_used = 0, password_later_seq = password_later_seq + 1, password_changed_at = NOW(), updated_at = NOW()
		WHERE id = $1`, id, hash, mustChange, assigned)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("benutzer nicht gefunden")
	}
	_, _ = r.db.Exec(ctx, `INSERT INTO password_history (user_id, password_hash) VALUES ($1, $2)`, id, hash)
	_, _ = r.db.Exec(ctx, `DELETE FROM password_history WHERE user_id = $1 AND id NOT IN
		(SELECT id FROM password_history WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2)`, id, MaxHistory)
	return nil
}

// reusedPassword: entspricht pw einem der letzten n Passwoerter?
func (r *Repository) reusedPassword(ctx context.Context, id, pw string, n int) bool {
	if n <= 0 || id == "" {
		return false
	}
	rows, err := r.db.Query(ctx, `SELECT password_hash FROM password_history WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, id, n)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil && bcrypt.CompareHashAndPassword([]byte(h), []byte(pw)) == nil {
			return true
		}
	}
	return false
}

// SetMustChange verlangt (oder erlaesst) den Wechsel bei der naechsten Anmeldung. Der Zaehler „Später“ bleibt: Er beginnt nur
// nach einem echten Passwortwechsel von vorn (storePassword) – sonst liesse sich dasselbe Passwort immer weiter
// verschieben, am eigenen Konto sogar selbst. Auch ob das Passwort vergeben ist (password_assigned), aendert sie nie.
func (r *Repository) SetMustChange(ctx context.Context, id string, on bool) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET must_change_password = $2, updated_at = NOW() WHERE id = $1`, id, on)
	return err
}

// RequireChangeAll: Aufforderung an alle aktiven Konten mit Passwort (ausser Systemnutzern); der Zaehler bleibt wie bei SetMustChange.
func (r *Repository) RequireChangeAll(ctx context.Context) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET must_change_password = true
		WHERE active AND NOT is_system_user AND COALESCE(password_hash, '') <> ''`)
	return err
}

// UseLater zaehlt ein „Später“. seen: password_later_seq bei der Anmeldung (steht im Wechsel-Token); die Nummer
// steigt nur und wird nie zurueckgesetzt – jedes Token zaehlt so hoechstens einmal, auch bei gleichzeitigem oder wiederholtem
// Absenden und nach einer neuen Aufforderung. false = verbraucht, inzwischen nicht mehr
// erlaubt oder kein Wechsel faellig. Alle Bedingungen stehen in der einen Anweisung; das Passwortalter bleibt.
func (r *Repository) UseLater(ctx context.Context, id string, seen int, p PasswordPolicy) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE users SET password_later_used = password_later_used + 1, password_later_seq = password_later_seq + 1
		WHERE id = $1 AND active AND password_later_seq = $2 AND password_later_used < $3
		  AND NOT password_assigned AND (must_change_password OR ($4::int > 0 AND password_changed_at < NOW() - make_interval(hours => 24 * $4::int)))`,
		id, seen, p.LaterMax, p.MaxAgeDays)
	return err == nil && tag.RowsAffected() == 1, err
}

// PasswordState: ob beim Anmelden mit Passwort ein Wechsel faellig ist.
type PasswordState struct {
	MustChange bool       // Erstanmeldung / vom Administrator gesetzt / verlangt
	Expired    bool       // aelter als das Hoechstalter
	ChangedAt  *time.Time // zuletzt geaendert
	LaterUsed  int        // so oft schon verschoben
	LaterLeft  int        // so oft noch verschiebbar (0 = jetzt wechseln oder kein Wechsel faellig)
	LaterSeq   int        // laufende Nummer fuer das Wechsel-Token (UseLater)
	Err        error      // Stand nicht lesbar: Wer etwas oeffnet, lehnt dann ab
}

func (s PasswordState) Required() bool { return s.MustChange || s.Expired }

func (r *Repository) PasswordState(ctx context.Context, id string, p PasswordPolicy) PasswordState {
	var st PasswordState
	var assigned bool
	err := r.db.QueryRow(ctx, `SELECT must_change_password, password_changed_at, password_assigned, password_later_used, password_later_seq FROM users WHERE id = $1`, id).
		Scan(&st.MustChange, &st.ChangedAt, &assigned, &st.LaterUsed, &st.LaterSeq)
	if err != nil {
		// Verbund-Update: Der wartende Server hat das neue Programm schon, die Datenbank die Spalten aus Migration 670
		// noch nicht – der Zwang gilt trotzdem, nur ohne „Später“.
		st.Err = r.db.QueryRow(ctx, `SELECT must_change_password, password_changed_at FROM users WHERE id = $1`, id).Scan(&st.MustChange, &st.ChangedAt)
	}
	if p.MaxAgeDays > 0 && st.ChangedAt != nil && time.Since(*st.ChangedAt) > time.Duration(p.MaxAgeDays)*24*time.Hour {
		st.Expired = true
	}
	if err == nil && st.Required() && !assigned {
		st.LaterLeft = max(p.LaterMax-st.LaterUsed, 0)
	}
	return st
}

// CheckPassword: stimmt pw mit dem gespeicherten Passwort ueberein?
// Ein leeres pw stimmt nie ueberein.
func CheckPassword(u *User, pw string) bool {
	return u != nil && u.PasswordHash != "" && VerifyPassword(u.PasswordHash, pw)
}

// placeholderHash: fester Hash fuer den Scheinvergleich in VerifyPassword, mit denselben Kosten wie echte
// Passwoerter (PasswordCost, TestVerifyPasswordDuration). Er gehoert zu keinem Konto.
const placeholderHash = "$2a$12$tSAzt/amCtWhExRVdTRWXeflmd71iYYveZ8Ddf6sKI7xZGYzVqkfq"

// VerifyPassword: Anmeldung mit Passwort – passt pw zum Hash? Ein leeres Passwort und ein leerer Hash
// (Konto ohne Passwort oder unbekanntes Konto) passen nie, auch wenn frueher einmal der Hash des leeren
// Passworts gespeichert wurde. Dann – und bei einem Hash, den bcrypt nicht lesen kann – laeuft ein
// Vergleich gegen einen Platzhalter: Die Dauer verraet nicht, ob es das Konto gibt und ob es ein
// Passwort hat.
func VerifyPassword(hash, pw string) bool {
	if hash != "" && pw != "" {
		err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw))
		if err == nil || errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			if err != nil {
				// Ein Konto mit altem, billigerem Hash (Kosten unter PasswordCost) antwortet sonst schneller als ein
				// unbekanntes (Platzhalter mit PasswordCost): die Differenz mit einem zweiten Vergleich ausgleichen,
				// solange nicht alle Hashes angehoben sind. Das Ergebnis bleibt „falsch“.
				if c, cerr := bcrypt.Cost([]byte(hash)); cerr == nil && c < PasswordCost {
					_ = bcrypt.CompareHashAndPassword([]byte(placeholderHash), []byte(pw))
				}
			}
			return err == nil
		}
	}
	_ = bcrypt.CompareHashAndPassword([]byte(placeholderHash), []byte(pw))
	return false
}
