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
	query := `
		INSERT INTO users (id, username, email, password_hash, first_name, last_name, role, department, phone, active, is_system_user, rfid_uid, nextcloud_user_id,
			on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, manager_id)
		VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8, true, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		RETURNING id, created_at, updated_at`
	return r.db.QueryRow(ctx, query,
		u.Username, u.Email, u.PasswordHash,
		u.FirstName, u.LastName, u.Role,
		u.Department, u.Phone, u.IsSystemUser, u.RFIDUID,
		nextcloudUserID, u.OnCallDuty, u.ShiftLocksmith1, u.ShiftLocksmith2, u.Sharpening, u.HeatingFill, u.ShiftLeader, u.ManagerID,
	).Scan(&u.ID, &u.CreatedAt, &u.UpdatedAt)
}

func (r *Repository) GetByID(ctx context.Context, id string) (*User, error) {
	u := &User{}
	query := `SELECT id, username, email, password_hash, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, COALESCE(nextcloud_user_id, ''), created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, manager_id
		FROM users WHERE id = $1 AND active = true`
	err := r.db.QueryRow(ctx, query, id).Scan(
		&u.ID, &u.Username, &u.Email, &u.PasswordHash,
		&u.FirstName, &u.LastName, &u.Role,
		&u.Department, &u.Phone, &u.Active, &u.IsSystemUser, &u.RFIDUID, &u.NextcloudUserID,
		&u.CreatedAt, &u.UpdatedAt,
		&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader, &u.ManagerID,
	)
	return u, err
}

// GetByIdentifier findet einen Nutzer per E-Mail ODER Benutzername - fürs
// Login-Formular, das beides akzeptiert.
func (r *Repository) GetByIdentifier(ctx context.Context, identifier string) (*User, error) {
	u := &User{}
	query := `SELECT id, username, email, password_hash, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader
		FROM users WHERE (email = $1 OR username = $1) AND active = true`
	err := r.db.QueryRow(ctx, query, identifier).Scan(
		&u.ID, &u.Username, &u.Email, &u.PasswordHash,
		&u.FirstName, &u.LastName, &u.Role,
		&u.Department, &u.Phone, &u.Active, &u.IsSystemUser, &u.RFIDUID,
		&u.CreatedAt, &u.UpdatedAt,
		&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader,
	)
	return u, err
}

// GetByRFID findet einen Nutzer per RFID-Tag-UID - für die
// Karten-/Transponder-Anmeldung. Der Vergleich ignoriert Groß-/Kleinschreibung
// und Leerraum (das Terminal sendet Großbuchstaben, ältere Einträge können
// klein geschrieben sein). Passen mehrere aktive Konten (nur in der
// Schreibweise verschieden), ist die Karte mehrdeutig: dann wird gewarnt und
// pgx.ErrNoRows geliefert, es wird nie still ein Konto gewählt. Eine leere Nummer
// passt zu keinem Konto, auch nicht zu einem mit leer gespeicherter Nummer.
func (r *Repository) GetByRFID(ctx context.Context, uid string) (*User, error) {
	if strings.TrimSpace(uid) == "" {
		return nil, pgx.ErrNoRows
	}
	query := `SELECT id, username, email, password_hash, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader
		FROM users WHERE upper(btrim(rfid_uid)) = upper(btrim($1)) AND btrim(rfid_uid) <> '' AND active = true LIMIT 2`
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
			&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader,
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
	query := `SELECT id, username, email, first_name, last_name,
		role, COALESCE(department, ''), COALESCE(phone, ''), active, is_system_user, rfid_uid, COALESCE(nextcloud_user_id, ''), created_at, updated_at,
		on_call_duty, shift_locksmith_1, shift_locksmith_2, sharpening, heating_fill, shift_leader, manager_id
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
			&u.OnCallDuty, &u.ShiftLocksmith1, &u.ShiftLocksmith2, &u.Sharpening, &u.HeatingFill, &u.ShiftLeader, &u.ManagerID,
		)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, nil
}

func (r *Repository) Update(ctx context.Context, u *User) error {
	query := `UPDATE users SET username=COALESCE(NULLIF($1,''),username), email=COALESCE(NULLIF($2,''),email),
		password_hash=COALESCE(NULLIF($3,''),password_hash), nextcloud_user_id=COALESCE(NULLIF($4,''),nextcloud_user_id),
		first_name=$5, last_name=$6, role=$7, department=$8, phone=$9, is_system_user=$10, rfid_uid=$11,
		on_call_duty=$12, shift_locksmith_1=$13, shift_locksmith_2=$14, sharpening=$15, heating_fill=$16, shift_leader=$17,
		manager_id=$18, updated_at=NOW()
		WHERE id=$19`
	_, err := r.db.Exec(ctx, query,
		u.Username, u.Email, u.PasswordHash, u.NextcloudUserID, u.FirstName, u.LastName, u.Role,
		u.Department, u.Phone, u.IsSystemUser, u.RFIDUID,
		u.OnCallDuty, u.ShiftLocksmith1, u.ShiftLocksmith2, u.Sharpening, u.HeatingFill, u.ShiftLeader,
		u.ManagerID, u.ID,
	)
	return err
}

// UpdateTeamProfile speichert nur, was Vorgesetzte an ihren Mitarbeitenden aendern duerfen
// (internal/web/user_team.go). Anmeldedaten, Rolle und Systembenutzer stehen bewusst nicht in der
// Anweisung: Aendert die Benutzerverwaltung sie gleichzeitig, gewinnt sie.
func (r *Repository) UpdateTeamProfile(ctx context.Context, u *User) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET first_name=$1, last_name=$2, department=$3, phone=$4, manager_id=$5,
		on_call_duty=$6, shift_locksmith_1=$7, shift_locksmith_2=$8, sharpening=$9, heating_fill=$10, shift_leader=$11, updated_at=NOW()
		WHERE id=$12 AND active`,
		u.FirstName, u.LastName, u.Department, u.Phone, u.ManagerID,
		u.OnCallDuty, u.ShiftLocksmith1, u.ShiftLocksmith2, u.Sharpening, u.HeatingFill, u.ShiftLeader, u.ID)
	return err
}

// IsSubordinate prueft, ob targetID ein direkter oder indirekter
// Unteruser von managerID ist (rekursiv ueber manager_id) - Grundlage
// fuer "jeder darf seine Unteruser und deren Unteruser bearbeiten",
// unabhaengig von Rolle/system.manage_users - aber nur die Felder aus
// UpdateTeamProfile.
func (r *Repository) IsSubordinate(ctx context.Context, managerID, targetID string) (bool, error) {
	if managerID == "" || targetID == "" || managerID == targetID {
		return false, nil
	}
	var exists bool
	err := r.db.QueryRow(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT id FROM users WHERE manager_id = $1::uuid
			UNION ALL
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
			UNION ALL
			SELECT u.id FROM users u JOIN subtree s ON u.manager_id = s.id
		)
		SELECT id::text FROM subtree`, managerID)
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
