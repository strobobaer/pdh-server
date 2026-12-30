package users

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type Service struct {
	repo      *Repository
	jwtSecret string
	tokenTTL  time.Duration
}

func NewService(repo *Repository, jwtSecret string, tokenHours int) *Service {
	return &Service{
		repo:      repo,
		jwtSecret: jwtSecret,
		tokenTTL:  time.Duration(tokenHours) * time.Hour,
	}
}

// Register - neuen User anlegen. Ohne Passwort bleibt password_hash leer: Das Konto meldet sich
// nur per Karte, Microsoft oder Nextcloud an, bis es ein erstes Passwort bekommt.
func (s *Service) Register(ctx context.Context, in *CreateUserInput) (*User, error) {
	policy := s.repo.LoadPolicy(ctx)
	var hash []byte
	if in.Password != "" {
		if err := policy.Validate(in.Password); err != nil {
			return nil, err
		}
		var err error
		if hash, err = HashPassword(in.Password); err != nil {
			return nil, fmt.Errorf("passwort hash: %w", err)
		}
	}

	u := &User{
		Username:        in.Username,
		Email:           in.Email,
		NextcloudUserID: in.NextcloudUserID,
		PasswordHash:    string(hash),
		FirstName:       in.FirstName,
		LastName:        in.LastName,
		Role:            in.Role,
		Department:      in.Department,
		Phone:           in.Phone,
		IsSystemUser:    in.IsSystemUser,
		ManagerID:       in.ManagerID,
		OnCallDuty:      in.OnCallDuty,
		ShiftLocksmith1: in.ShiftLocksmith1,
		ShiftLocksmith2: in.ShiftLocksmith2,
		Sharpening:      in.Sharpening,
		HeatingFill:     in.HeatingFill,
		ShiftLeader:     in.ShiftLeader,
		IsExternal:      in.IsExternal,
		AgencyName:      in.AgencyName,
		ValidUntil:      in.ValidUntil,
		LoginMode:       in.LoginMode,
	}

	if err := s.repo.Create(ctx, u); err != nil {
		return nil, fmt.Errorf("user anlegen: %w", err)
	}
	if in.Password != "" {
		// Erstanmeldung: das vom Administrator vergebene Passwort muss geaendert werden
		if err := s.repo.storePassword(ctx, u.ID, u.PasswordHash, policy.ChangeOnFirstLogin && !in.IsSystemUser, true); err != nil {
			return nil, fmt.Errorf("passwort speichern: %w", err)
		}
	}
	return u, nil
}

// TokenTTL: Laufzeit eines normalen Anmelde-Tokens. Die Laufzeit der Systembenutzer
// bestimmt die Aufrufstelle nach der Herkunft der Anfrage (internal/web/auth_check.go).
func (s *Service) TokenTTL() time.Duration { return s.tokenTTL }

// Authenticate prüft nur E-Mail-ODER-Benutzername + Passwort, ohne ein
// Token auszustellen und ohne Bremse gegen Raten. Anmeldungen laufen in der
// Oberfläche über checkPassword (internal/web/auth_check.go); diese Funktion
// ist nur für Prüfungen ohne Sitzung gedacht. Ein leeres Passwort und ein
// Konto ohne Passwort werden immer abgelehnt (VerifyPassword). Die Fehler
// nennen den Grund für das Protokoll – in Antworten gehören sie nicht.
func (s *Service) Authenticate(ctx context.Context, identifier, password string) (*User, error) {
	u, err := s.repo.GetByIdentifier(ctx, identifier)
	if err != nil {
		VerifyPassword("", password) // gleiche Dauer wie bei einem vorhandenen Konto
		return nil, fmt.Errorf("benutzer nicht gefunden")
	}
	if !VerifyPassword(u.PasswordHash, password) {
		return nil, fmt.Errorf("falsches passwort")
	}
	return u, nil
}

// LoginByRFID meldet einen Nutzer allein anhand seiner RFID-Karten-UID an,
// ohne Passwort - der physische Besitz der Karte ist hier der
// Anmeldefaktor (üblich für schnelle Anmeldungen an Werkstatt-Terminals).
// Bewusst kein Ersatz für passwortgeschützte Konten mit weitreichenden
// Rechten; wie streng das gehandhabt wird, entscheidet die Rollen-
// /Berechtigungsvergabe an der Aufrufstelle.
func (s *Service) LoginByRFID(ctx context.Context, uid string) (string, *User, error) {
	u, err := s.repo.GetByRFID(ctx, uid)
	if err != nil {
		return "", nil, fmt.Errorf("unbekannte karte")
	}
	tokenStr, err := s.IssueToken(u, s.tokenTTL, nil) // auch Systembenutzer: keine Anmeldung ohne Ablauf (Sicherheitspaket 5b)
	if err != nil {
		return "", nil, err
	}
	return tokenStr, u, nil
}

// IssueToken stellt ein JWT für einen bereits authentifizierten Nutzer
// aus. extraClaims wird optional in die Claims gemergt (z.B. "override":
// true für Override-Sitzungen).
func (s *Service) IssueToken(u *User, ttl time.Duration, extraClaims map[string]interface{}) (string, error) {
	now := time.Now()
	claims := jwt.MapClaims{
		"sub":  u.ID,
		"role": string(u.Role.Base()),
		"exp":  now.Add(ttl).Unix(),
		"iat":  u.TokenIAT(now),
	}
	// Zufällige Kennung: zwei Anmeldungen desselben Benutzers in derselben Sekunde ergäben
	// sonst dasselbe Token – Abmelden an einem Gerät zöge dann auch das andere zurück
	// (internal/web/session_revoke.go).
	jti := make([]byte, 12)
	if _, err := rand.Read(jti); err != nil {
		return "", fmt.Errorf("token-kennung: %w", err)
	}
	claims["jti"] = hex.EncodeToString(jti)
	for k, v := range extraClaims {
		claims[k] = v
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(s.jwtSecret))
}

func (s *Service) GetByID(ctx context.Context, id string) (*User, error) {
	return s.repo.GetByID(ctx, id)
}

func (s *Service) IsSubordinate(ctx context.Context, managerID, targetID string) (bool, error) {
	return s.repo.IsSubordinate(ctx, managerID, targetID)
}

func (s *Service) SubordinateIDs(ctx context.Context, managerID string) ([]string, error) {
	return s.repo.SubordinateIDs(ctx, managerID)
}

func (s *Service) GetByRFID(ctx context.Context, uid string) (*User, error) {
	return s.repo.GetByRFID(ctx, uid)
}

// TouchCard hält die letzte Anmeldung mit einer angelernten Karte fest (Seite „Karten“).
func (s *Service) TouchCard(ctx context.Context, uid string) { s.repo.TouchCard(ctx, uid) }

func (s *Service) List(ctx context.Context) ([]*User, error) {
	return s.repo.List(ctx)
}

func (s *Service) Update(ctx context.Context, u *User) error {
	return s.repo.Update(ctx, u)
}

// UpdateWithPassword speichert das Profil; ein vom Administrator gesetztes
// Passwort muss (je nach Richtlinie) bei der naechsten Anmeldung geaendert werden.
func (s *Service) UpdateWithPassword(ctx context.Context, u *User, password string) error {
	if password == "" {
		return s.repo.Update(ctx, u)
	}
	policy := s.repo.LoadPolicy(ctx)
	if err := policy.Validate(password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return fmt.Errorf("passwort hash: %w", err)
	}
	u.PasswordHash = string(hash)
	if err := s.repo.Update(ctx, u); err != nil {
		return err
	}
	return s.repo.storePassword(ctx, u.ID, u.PasswordHash, policy.ChangeAfterAdminReset && !u.IsSystemUser, true)
}

// UpdateExternal speichert eine Zeitarbeitskraft; ein gesetztes Kennwort folgt der Richtlinie und muss je nach
// Einstellung beim ersten Anmelden gewechselt werden. false: kein solches Konto.
func (s *Service) UpdateExternal(ctx context.Context, u *User, password string) (bool, error) {
	var hash []byte
	policy := s.repo.LoadPolicy(ctx)
	if password != "" {
		if err := policy.Validate(password); err != nil {
			return false, err
		}
		var err error
		if hash, err = HashPassword(password); err != nil {
			return false, fmt.Errorf("passwort hash: %w", err)
		}
	}
	ok, err := s.repo.UpdateExternal(ctx, u)
	if err != nil || !ok {
		return ok, err
	}
	if password != "" {
		if err := s.repo.storePassword(ctx, u.ID, string(hash), policy.ChangeAfterAdminReset, true); err != nil {
			return true, fmt.Errorf("passwort speichern: %w", err)
		}
	}
	return true, nil
}

// ExpireDue: siehe Repository.ExpireDue.
func (s *Service) ExpireDue(ctx context.Context) ([]ExpiredUser, error) { return s.repo.ExpireDue(ctx) }

// CheckNewPassword: Richtlinie und Wiederverwendung fuer ein selbst gewaehltes Passwort.
func (s *Service) CheckNewPassword(ctx context.Context, id, password string) error {
	policy := s.repo.LoadPolicy(ctx)
	if err := policy.Validate(password); err != nil {
		return err
	}
	if s.repo.reusedPassword(ctx, id, password, policy.History) {
		return fmt.Errorf("Dieses Passwort hast du vor Kurzem schon benutzt – bitte ein anderes wählen (gesperrt sind die letzten %d).", policy.History)
	}
	return nil
}

// SetPassword setzt ein selbst gewaehltes Passwort (Ruecksetz-Link, Pflichtwechsel,
// Mein Konto) und hebt den Wechselzwang auf.
func (s *Service) SetPassword(ctx context.Context, id, password string) error {
	if err := s.CheckNewPassword(ctx, id, password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return fmt.Errorf("passwort hash: %w", err)
	}
	return s.repo.storePassword(ctx, id, string(hash), false, false)
}

// Policy, SavePolicy, PasswordState, SetMustChange: siehe password_policy.go.
func (s *Service) Policy(ctx context.Context) PasswordPolicy { return s.repo.LoadPolicy(ctx) }
func (s *Service) SavePolicy(ctx context.Context, p PasswordPolicy) error {
	return s.repo.SavePolicy(ctx, p)
}
func (s *Service) PasswordState(ctx context.Context, id string) PasswordState {
	return s.repo.PasswordState(ctx, id, s.repo.LoadPolicy(ctx))
}
func (s *Service) SetMustChange(ctx context.Context, id string, on bool) error {
	return s.repo.SetMustChange(ctx, id, on)
}
func (s *Service) RequireChangeAll(ctx context.Context) error { return s.repo.RequireChangeAll(ctx) }
func (s *Service) UseLater(ctx context.Context, id string, seen int) (bool, error) {
	return s.repo.UseLater(ctx, id, seen, s.repo.LoadPolicy(ctx))
}

// ErrWrongPassword: aktuelles Passwort stimmt nicht (Passwort aendern).
var ErrWrongPassword = fmt.Errorf("Das aktuelle Passwort stimmt nicht.")

// ChangePassword aendert das eigene Passwort; das aktuelle muss stimmen.
// Konten ohne Passwort (nur Microsoft/Nextcloud/RFID) setzen ein erstes.
func (s *Service) ChangePassword(ctx context.Context, id, current, password string) error {
	u, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("benutzer nicht gefunden")
	}
	if u.PasswordHash != "" && !VerifyPassword(u.PasswordHash, current) {
		return ErrWrongPassword
	}
	if current != "" && current == password {
		return fmt.Errorf("Das neue Passwort muss sich vom aktuellen unterscheiden.")
	}
	return s.SetPassword(ctx, id, password)
}

func (s *Service) Deactivate(ctx context.Context, id string, role Role) error {
	return s.repo.Deactivate(ctx, id, role)
}

// GetByIdentifier: aktives Konto per E-Mail oder Benutzername (Passwort vergessen).
func (s *Service) GetByIdentifier(ctx context.Context, identifier string) (*User, error) {
	return s.repo.GetByIdentifier(ctx, identifier)
}
