package users

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"
)

// Rollen im System
type Role string

const (
	RoleAdmin      Role = "admin"
	RoleManager    Role = "manager" // FIX: war "RoleManger" (Typo)
	RoleTechnician Role = "technician"
	RoleWorker     Role = "worker"
	RoleViewer     Role = "viewer"
)

// User - Hauptmodell
type User struct {
	ID              string    `json:"id"`
	Username        string    `json:"username"`
	Email           string    `json:"email"`
	NextcloudUserID string    `json:"nextcloud_user_id,omitempty"`
	PasswordHash    string    `json:"-"`
	FirstName       string    `json:"first_name"`
	LastName        string    `json:"last_name"`
	Role            Role      `json:"role"`
	Department      string    `json:"department"`
	Phone           string    `json:"phone"`
	Active          bool      `json:"active"`
	IsSystemUser    bool      `json:"is_system_user"`
	RFIDUID         *string   `json:"-"` // Die Karte allein genügt zur Anmeldung: nie in einer Antwort
	ManagerID       *string   `json:"manager_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	// Schicht-Qualifikationen (Kennzeichen, sichtbar im Schichtplan)
	OnCallDuty      bool `json:"on_call_duty"`
	ShiftLocksmith1 bool `json:"shift_locksmith_1"`
	ShiftLocksmith2 bool `json:"shift_locksmith_2"`
	Sharpening      bool `json:"sharpening"`
	HeatingFill     bool `json:"heating_fill"`
	ShiftLeader     bool `json:"shift_leader"`

	// Zeitarbeitskraft (abgespeckter Stamm, E-Mail optional). LoginMode wird nur bei IsExternal erzwungen.
	IsExternal bool       `json:"is_external"`
	AgencyName string     `json:"agency_name,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"` // Einsatzende (Kalendertag als Mitternacht UTC)
	LoginMode  string     `json:"login_mode,omitempty"`  // password | card | both

	// TokensValidAfter: Tokens, die davor ausgestellt wurden, gelten nicht mehr (Migration 404: Kennwort,
	// Rolle, Sperre). Nur GetByID liest den Wert; nil = nie gesetzt.
	TokensValidAfter *time.Time `json:"-"`
}

// TokenStale: wurde ein Token mit Ausstellungszeit iat (Unix-Sekunden) vor dem letzten Kennwort-, Rollen-
// oder Sperrwechsel ausgestellt? Der Zeitpunkt steht auf die Sekunde gekürzt in der Datenbank; ein Token
// derselben Sekunde gilt noch (sonst wäre die Anmeldung direkt nach dem Wechsel nicht möglich).
// Ein Token ohne iat gilt nach einem Wechsel nie.
func (u *User) TokenStale(iat int64) bool {
	return u != nil && u.TokensValidAfter != nil && iat < u.TokensValidAfter.Unix()
}

// Anmeldearten einer Zeitarbeitskraft.
const (
	LoginPassword = "password"
	LoginCard     = "card"
	LoginBoth     = "both"
)

// ValidLoginMode: ist m eine bekannte Anmeldeart?
func ValidLoginMode(m string) bool {
	return m == LoginPassword || m == LoginCard || m == LoginBoth
}

// AllowsPassword: darf sich die Person mit Kennwort anmelden? Nur Zeitarbeitskräfte sind eingeschränkt.
func (u *User) AllowsPassword() bool {
	return u == nil || !u.IsExternal || u.LoginMode == LoginPassword || u.LoginMode == LoginBoth
}

// AllowsCard: darf sich die Person mit Karte anmelden? Nur Zeitarbeitskräfte sind eingeschränkt.
func (u *User) AllowsCard() bool {
	return u == nil || !u.IsExternal || u.LoginMode == LoginCard || u.LoginMode == LoginBoth
}

// today ist der heutige Ortstag als Mitternacht UTC (so liefert pgx DATE-Spalten); nur Tests ersetzen now.
var now = time.Now

func today() time.Time {
	n := now()
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// Today: der heutige Ortstag als Mitternacht UTC (Vergleich mit DATE-Spalten wie valid_until).
func Today() time.Time { return today() }

// Expired: das Einsatzende liegt vor heute (Ortstag) – das Konto gilt ab dem Folgetag als gesperrt.
func (u *User) Expired() bool {
	if u == nil || u.ValidUntil == nil {
		return false
	}
	v := u.ValidUntil
	return time.Date(v.Year(), v.Month(), v.Day(), 0, 0, 0, 0, time.UTC).Before(today())
}

// CreateUserInput - Eingabe für neuen User
type CreateUserInput struct {
	Username        string  `json:"username"`
	Email           string  `json:"email"`
	NextcloudUserID string  `json:"nextcloud_user_id,omitempty"`
	Password        string  `json:"password"`
	FirstName       string  `json:"first_name"`
	LastName        string  `json:"last_name"`
	Role            Role    `json:"role"`
	Department      string  `json:"department"`
	Phone           string  `json:"phone"`
	IsSystemUser    bool    `json:"is_system_user"`
	RFIDUID         *string `json:"rfid_uid,omitempty"`
	ManagerID       *string `json:"manager_id,omitempty"`
	OnCallDuty      bool    `json:"on_call_duty"`
	ShiftLocksmith1 bool    `json:"shift_locksmith_1"`
	ShiftLocksmith2 bool    `json:"shift_locksmith_2"`
	Sharpening      bool    `json:"sharpening"`
	HeatingFill     bool    `json:"heating_fill"`
	ShiftLeader     bool    `json:"shift_leader"`

	IsExternal bool       `json:"-"`
	AgencyName string     `json:"-"`
	ValidUntil *time.Time `json:"-"`
	LoginMode  string     `json:"-"`
}

// Repository - Datenbankzugriff
type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(ctx context.Context, u *User) error {
	var nextcloudUserID interface{}
	if strings.TrimSpace(u.NextcloudUserID) != "" {
		nextcloudUserID = strings.TrimSpace(u.NextcloudUserID)
	}
	mode := u.LoginMode
	if mode == "" {
		mode = LoginBoth
	}
	// E-Mail: leer wird NULL gespeichert, nie ''.
	query := `
		INSERT INTO users (id, username, email, password_hash, first_name, last_name, role, department, phone, active, is_system_user, rfid_uid, nextcloud_user_id,
			on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, manager_id,
			is_external, agency_name, valid_until, login_mode)
		VALUES (pdh_uuid_v7(), $1, NULLIF(btrim($2), ''), $3, $4, $5, $6, $7, $8, true, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18,
			$19, $20, $21, $22)
		RETURNING id, created_at, updated_at`
	return r.db.QueryRow(ctx, query,
		u.Username, u.Email, u.PasswordHash,
		u.FirstName, u.LastName, u.Role,
		u.Department, u.Phone, u.IsSystemUser, u.RFIDUID,
		nextcloudUserID, u.OnCallDuty, u.ShiftLocksmith1, u.ShiftLocksmith2, u.Sharpening, u.HeatingFill, u.ShiftLeader, u.ManagerID,
		u.IsExternal, u.AgencyName, u.ValidUntil, mode,
	).Scan(&u.ID, &u.CreatedAt, &u.UpdatedAt)
}

func (r *Repository) GetByID(ctx context.Context, id string) (*User, error) {
	u := &User{}
	query := `SELECT id, username, COALESCE(email, ''), password_hash, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, COALESCE(nextcloud_user_id, ''), created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, manager_id, is_external, agency_name, valid_until, login_mode, tokens_valid_after
		FROM users WHERE id = $1 AND active = true`
	err := r.db.QueryRow(ctx, query, id).Scan(
		&u.ID, &u.Username, &u.Email, &u.PasswordHash,
		&u.FirstName, &u.LastName, &u.Role,
		&u.Department, &u.Phone, &u.Active, &u.IsSystemUser, &u.RFIDUID, &u.NextcloudUserID,
		&u.CreatedAt, &u.UpdatedAt,
		&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader, &u.ManagerID, &u.IsExternal, &u.AgencyName, &u.ValidUntil, &u.LoginMode, &u.TokensValidAfter,
	)
	return u, err
}

// GetByIdentifier findet einen Nutzer per E-Mail ODER Benutzername - fürs
// Login-Formular, das beides akzeptiert.
func (r *Repository) GetByIdentifier(ctx context.Context, identifier string) (*User, error) {
	u := &User{}
	query := `SELECT id, username, COALESCE(email, ''), password_hash, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, is_external, agency_name, valid_until, login_mode
		FROM users WHERE (email = $1 OR username = $1) AND active = true`
	err := r.db.QueryRow(ctx, query, identifier).Scan(
		&u.ID, &u.Username, &u.Email, &u.PasswordHash,
		&u.FirstName, &u.LastName, &u.Role,
		&u.Department, &u.Phone, &u.Active, &u.IsSystemUser, &u.RFIDUID,
		&u.CreatedAt, &u.UpdatedAt,
		&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader, &u.IsExternal, &u.AgencyName, &u.ValidUntil, &u.LoginMode,
	)
	return u, err
}

// GetByRFID findet einen Nutzer per RFID-Tag-UID - für die
// Karten-/Transponder-Anmeldung. Gesucht wird in den angelernten Karten (user_cards, nur Hash der
// Karten-ID, Migration 430) und – bis zur Folgeversion – im alten Feld users.rfid_uid. Der Vergleich
// ignoriert Groß-/Kleinschreibung und Leerraum (das Terminal sendet Großbuchstaben, ältere Einträge
// können klein geschrieben sein). Passen mehrere aktive Konten, ist die Karte mehrdeutig: dann wird
// gewarnt und pgx.ErrNoRows geliefert, es wird nie still ein Konto gewählt. Dieselbe Person in beiden
// Quellen zählt einmal. Eine leere Nummer passt zu keinem Konto.
func (r *Repository) GetByRFID(ctx context.Context, uid string) (*User, error) {
	if strings.TrimSpace(uid) == "" {
		return nil, pgx.ErrNoRows
	}
	query := `SELECT id, username, COALESCE(email, ''), password_hash, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, is_external, agency_name, valid_until, login_mode
		FROM users WHERE active = true AND (
			id IN (SELECT c.user_id FROM user_cards c WHERE c.uid_hash = pdh_card_hash($1))
			OR (btrim(rfid_uid) <> '' AND pdh_card_hash(rfid_uid) = pdh_card_hash($1))
		) LIMIT 2`
	rows, err := r.db.Query(ctx, query, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []*User
	for rows.Next() {
		u := &User{}
		if err := rows.Scan(
			&u.ID, &u.Username, &u.Email, &u.PasswordHash,
			&u.FirstName, &u.LastName, &u.Role,
			&u.Department, &u.Phone, &u.Active, &u.IsSystemUser, &u.RFIDUID,
			&u.CreatedAt, &u.UpdatedAt,
			&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader, &u.IsExternal, &u.AgencyName, &u.ValidUntil, &u.LoginMode,
		); err != nil {
			return nil, err
		}
		found = append(found, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return nil, pgx.ErrNoRows
	case 1:
		return found[0], nil
	}
	log.Warn().Str("bereich", "auth").Msg("rfid-karte mehrdeutig: mehrere aktive konten, behandelt als unbekannt")
	return nil, pgx.ErrNoRows
}

func (r *Repository) List(ctx context.Context) ([]*User, error) {
	query := `SELECT id, username, COALESCE(email, ''), first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, COALESCE(nextcloud_user_id, ''), created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, manager_id, is_external, agency_name, valid_until, login_mode
		FROM users WHERE active = true ORDER BY last_name, first_name`
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*User
	for rows.Next() {
		u := &User{}
		err := rows.Scan(
			&u.ID, &u.Username, &u.Email,
			&u.FirstName, &u.LastName, &u.Role,
			&u.Department, &u.Phone, &u.Active, &u.IsSystemUser, &u.RFIDUID, &u.NextcloudUserID,
			&u.CreatedAt, &u.UpdatedAt,
			&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader, &u.ManagerID, &u.IsExternal, &u.AgencyName, &u.ValidUntil, &u.LoginMode,
		)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, nil
}

// Update speichert das Profil. Das Passwort steht bewusst nicht in der Anweisung (dafuer storePassword):
// Aendert die Person es, waehrend jemand ihr Konto bearbeitet, bleibt das neue.
func (r *Repository) Update(ctx context.Context, u *User) error {
	if err := r.dropReplacedCard(ctx, u.ID, u.RFIDUID); err != nil {
		return err
	}
	query := `UPDATE users SET username=COALESCE(NULLIF($1,''),username), email=COALESCE(NULLIF($2,''),email),
		nextcloud_user_id=COALESCE(NULLIF($3,''),nextcloud_user_id),
		first_name=$4, last_name=$5, role=$6, department=$7, phone=$8, is_system_user=$9, rfid_uid=$10,
		on_call_duty=$11, shift_locksmith_1=$12, shift_locksmith_2=$13, sharpening=$14, heating_fill=$15, shift_leader=$16,
		manager_id=$17, updated_at=NOW()
		WHERE id=$18`
	_, err := r.db.Exec(ctx, query,
		u.Username, u.Email, u.NextcloudUserID, u.FirstName, u.LastName, u.Role,
		u.Department, u.Phone, u.IsSystemUser, u.RFIDUID,
		u.OnCallDuty, u.ShiftLocksmith1, u.ShiftLocksmith2, u.Sharpening, u.HeatingFill, u.ShiftLeader,
		u.ManagerID, u.ID,
	)
	return err
}

// dropReplacedCard: Wer die Karte im Benutzerformular ändert oder leert, nimmt damit die bisherige
// Karte weg. Die Migration 430 hat sie als angelernte Karte (user_cards) übernommen; ohne diesen
// Schritt gälte sie nach dem Leeren des Feldes weiter. Andere angelernte Karten der Person bleiben.
func (r *Repository) dropReplacedCard(ctx context.Context, id string, next *string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM user_cards c USING users u
		WHERE u.id = $1::uuid AND c.user_id = u.id AND u.rfid_uid IS NOT NULL AND btrim(u.rfid_uid) <> ''
		  AND c.uid_hash = pdh_card_hash(u.rfid_uid)
		  AND ($2::text IS NULL OR btrim($2::text) = '' OR pdh_card_hash($2::text) <> c.uid_hash)`, id, next)
	return err
}

// TouchCard hält die letzte Anmeldung mit der Karte fest (nur Hash; Fehler sind unwichtig).
func (r *Repository) TouchCard(ctx context.Context, uid string) {
	if strings.TrimSpace(uid) == "" {
		return
	}
	_, _ = r.db.Exec(ctx, `UPDATE user_cards SET last_used_at = now() WHERE uid_hash = pdh_card_hash($1)`, uid)
}

// UpdateExternal speichert die Felder einer Zeitarbeitskraft (Stamm ohne E-Mail, Telefon, Privatdaten). Die
// E-Mail wird hier nie angefasst. false: kein solches Konto (oder keine Zeitarbeitskraft).
func (r *Repository) UpdateExternal(ctx context.Context, u *User) (bool, error) {
	if err := r.dropReplacedCard(ctx, u.ID, u.RFIDUID); err != nil {
		return false, err
	}
	tag, err := r.db.Exec(ctx, `UPDATE users SET first_name=$1, last_name=$2, department=$3, role=$4, rfid_uid=$5,
		agency_name=$6, valid_until=$7, login_mode=$8, updated_at=NOW()
		WHERE id=$9 AND is_external`,
		u.FirstName, u.LastName, u.Department, u.Role, u.RFIDUID, u.AgencyName, u.ValidUntil, u.LoginMode, u.ID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ExpiredUser: eine wegen abgelaufenem Einsatz gesperrte Zeitarbeitskraft.
type ExpiredUser struct {
	ID, Username, Name, Agency string
	ValidUntil                 time.Time
}

// ExpireDue sperrt alle aktiven Zeitarbeitskräfte, deren Einsatzende vor heute (Ortstag) liegt, und liefert
// sie zurück. Mehrfacher Aufruf ist unschädlich.
func (r *Repository) ExpireDue(ctx context.Context) ([]ExpiredUser, error) {
	rows, err := r.db.Query(ctx, `UPDATE users SET active = false, updated_at = NOW()
		WHERE is_external AND active AND valid_until IS NOT NULL AND valid_until < $1::date
		RETURNING id::text, username, btrim(first_name || ' ' || last_name), agency_name, valid_until`, today())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiredUser
	for rows.Next() {
		var e ExpiredUser
		if err := rows.Scan(&e.ID, &e.Username, &e.Name, &e.Agency, &e.ValidUntil); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
// IsSubordinate prueft, ob targetID ein direkter oder indirekter
// Unteruser von managerID ist (rekursiv ueber manager_id) - Grundlage
// fuer "jeder darf seine Unteruser und deren Unteruser bearbeiten",
// unabhaengig von Rolle/system.manage_users - aber nur die Felder aus
// internal/web/user_team.go. UNION statt UNION ALL: Eine Schleife im Bestand
// (A ueber B ueber A) beendet die Suche, statt sie endlos laufen zu lassen.
func (r *Repository) IsSubordinate(ctx context.Context, managerID, targetID string) (bool, error) {
	return IsSubordinate(ctx, r.db, managerID, targetID)
}

// IsSubordinate: dieselbe Pruefung in einer laufenden Transaktion.
func IsSubordinate(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, managerID, targetID string) (bool, error) {
	if managerID == "" || targetID == "" || managerID == targetID {
		return false, nil
	}
	var exists bool
	err := q.QueryRow(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT id FROM users WHERE manager_id = $1::uuid
			UNION
			SELECT u.id FROM users u JOIN subtree s ON u.manager_id = s.id
		)
		SELECT EXISTS(SELECT 1 FROM subtree WHERE id = $2::uuid)`, managerID, targetID).Scan(&exists)
	return exists, err
}

// SubordinateIDs liefert alle direkten und indirekten Unteruser einer
// Person - Grundlage fuer die eingeschraenkte Benutzerliste, wenn der
// Betrachter kein system.manage_users hat.
func (r *Repository) SubordinateIDs(ctx context.Context, managerID string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT id FROM users WHERE manager_id = $1::uuid
			UNION
			SELECT u.id FROM users u JOIN subtree s ON u.manager_id = s.id
		)
		SELECT id::text FROM subtree WHERE id <> $1::uuid`, managerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ErrRoleChanged: Das Konto hat nicht mehr die geprüfte Rolle (oder es gibt es nicht mehr).
var ErrRoleChanged = errors.New("der benutzer wurde inzwischen geändert – bitte neu laden")

// Deactivate schaltet das Konto ab, wenn es noch die Rolle hat, mit der die Aufrufstelle den Rang
// geprüft hat.
func (r *Repository) Deactivate(ctx context.Context, id string, role Role) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE users SET active=false, updated_at=NOW() WHERE id=$1 AND role=$2`, id, string(role))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrRoleChanged
	}
	return err
}
