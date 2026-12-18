package web

// Bildschirmschoner: Profile mit eigenem Systembenutzer (Aufgabe 2 von Weg 1).
// Jedes Profil hat einen nicht anmeldbaren Benutzer der Rolle „bildschirmschoner“, der nur
// Ansichtsrechte in der Abteilung des Profils trägt. Die Benutzerverwaltung darf ihn nicht
// verändern (saverUserGuard), außer Rechte zu entziehen.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/pkg/response"
)

type saverProfile struct {
	ID, Name, DepartmentID, DepartmentName, SystemUserID string
	IsDefault                                            bool
	Devices                                              int
}

// saverViewPerms: die einzigen Rechte, die ein Schoner-Benutzer bekommen kann (nur Ansicht).
var saverViewPerms = []string{"faults.view", "tickets.view", "setup.view", "downtime.view", "shifts.view",
	"maintenance.view", "tasks.view", "projects.view", "statistics.view"}

var errSaverDefault = errors.New("Das Vorgabe-Profil kann nicht gelöscht werden.")
var errSaverDefaultDept = errors.New("Das Vorgabe-Profil hat keine Abteilung.")
var errSaverUser = errors.New("Dieser Benutzer gehört zu einem Bildschirmschoner-Profil und wird dort verwaltet.")
var errSaverName = errors.New("Name 1–100 Zeichen")
var errSaverNameTaken = errors.New("Name schon vergeben")
var errSaverDept = errors.New("Abteilung nicht gefunden")

const saverProfileSelect = `
	SELECT p.id::text, p.name, COALESCE(p.department_id::text, ''), COALESCE(d.name, ''),
	       COALESCE(p.system_user_id::text, ''), p.is_default,
	       (SELECT count(*) FROM screensaver_devices sd WHERE sd.profile_id = p.id)
	  FROM screensaver_profiles p LEFT JOIN departments d ON d.id = p.department_id`

func scanSaverProfile(row pgx.Row) (saverProfile, error) {
	var p saverProfile
	err := row.Scan(&p.ID, &p.Name, &p.DepartmentID, &p.DepartmentName, &p.SystemUserID, &p.IsDefault, &p.Devices)
	return p, err
}

func (h *Handler) listSaverProfiles(ctx context.Context) ([]saverProfile, error) {
	rows, err := h.db.Query(ctx, saverProfileSelect+` ORDER BY p.is_default DESC, lower(p.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []saverProfile
	for rows.Next() {
		p, err := scanSaverProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (h *Handler) saverProfileByID(ctx context.Context, id string) (saverProfile, error) {
	return scanSaverProfile(h.db.QueryRow(ctx, saverProfileSelect+` WHERE p.id = $1::uuid`, id))
}

func (h *Handler) defaultSaverProfile(ctx context.Context) (saverProfile, error) {
	return scanSaverProfile(h.db.QueryRow(ctx, saverProfileSelect+` WHERE p.is_default`))
}

func saverCleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
		return "", errSaverName
	}
	return name, nil
}

// saverDBErr: bekannte Fehler der Datenbank als fachlicher Satz, sonst unverändert.
func saverDBErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch {
		case pe.Code == "23505" && strings.Contains(pe.ConstraintName, "name"):
			return errSaverNameTaken
		case pe.Code == "23503":
			return errSaverDept
		}
	}
	return err
}

// grantSaverViewPerms: die Ansichtsrechte in der Abteilung eintragen; ein vorhandenes Verbot bleibt.
func grantSaverViewPerms(ctx context.Context, tx pgx.Tx, userID, deptID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, id, true, $2::uuid FROM permissions WHERE key = ANY($3)
		ON CONFLICT (user_id, permission_id) DO NOTHING`, userID, deptID, saverViewPerms)
	return err
}

func (h *Handler) createSaverProfile(ctx context.Context, name, deptID, by string) (saverProfile, error) {
	name, err := saverCleanName(name)
	if err != nil {
		return saverProfile{}, err
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return saverProfile{}, err
	}
	username := "schoner-" + hex.EncodeToString(rnd[:])
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return saverProfile{}, err
	}
	defer tx.Rollback(ctx)
	var uid, pid string
	if err := tx.QueryRow(ctx, `
		INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, is_system_user, active)
		VALUES ($1::text, $1::text || '@schoner.invalid', '!', 'Bildschirmschoner', $2, 'bildschirmschoner', '', '', true, true)
		RETURNING id::text`, username, name).Scan(&uid); err != nil {
		return saverProfile{}, err
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO screensaver_profiles (name, department_id, system_user_id, created_by)
		VALUES ($1, NULLIF($2, '')::uuid, $3::uuid, NULLIF($4, '')::uuid) RETURNING id::text`,
		name, deptID, uid, by).Scan(&pid); err != nil {
		return saverProfile{}, saverDBErr(err)
	}
	if deptID != "" {
		if err := grantSaverViewPerms(ctx, tx, uid, deptID); err != nil {
			return saverProfile{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return saverProfile{}, err
	}
	_ = h.rbac.RefreshCache(ctx)
	h.addHistory(ctx, "screensaver_profile", pid, "created", "", "", name, "Bildschirmschoner-Profil angelegt", by)
	return h.saverProfileByID(ctx, pid)
}

func (h *Handler) updateSaverProfile(ctx context.Context, id, name, deptID, by string) error {
	return h.updateSaverProfileChecked(ctx, id, name, deptID, by, nil)
}

// updateSaverProfileChecked: wie updateSaverProfile; bekommt das Profil eine andere Abteilung, entscheidet allow
// unter der Zeilensperre, ob das erlaubt ist (Rechte nur weitergeben, die man selbst hat). Lehnt allow ab, bleibt
// alles unverändert. allow liest über die Transaktion (q) – keine zweite Verbindung unter der Sperre; die Rechte
// kommen aus dem RBAC-Zwischenspeicher, den ein Aufruf vor der Transaktion schon füllt.
func (h *Handler) updateSaverProfileChecked(ctx context.Context, id, name, deptID, by string, allow func(q saverRowQuerier, dept string) error) error {
	name, err := saverCleanName(name)
	if err != nil {
		return err
	}
	old, err := h.saverProfileByID(ctx, id)
	if err != nil {
		return err
	}
	if old.IsDefault && deptID != "" {
		return errSaverDefaultDept
	}
	if allow != nil && deptID != "" && deptID != old.DepartmentID {
		// vorab ohne Sperre: lehnt früh ab und füllt den Zwischenspeicher der Rechte
		if err := allow(h.db, deptID); err != nil {
			return err
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// jetzige Abteilung unter der Sperre: ein gleichzeitiges Umhängen kann die Prüfung nicht umgehen
	if err := tx.QueryRow(ctx, `SELECT COALESCE(department_id::text, '') FROM screensaver_profiles WHERE id = $1::uuid FOR UPDATE`,
		id).Scan(&old.DepartmentID); err != nil {
		return err
	}
	if allow != nil && deptID != "" && deptID != old.DepartmentID {
		if err := allow(tx, deptID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE screensaver_profiles SET name = $2, department_id = NULLIF($3, '')::uuid, updated_at = NOW()
		WHERE id = $1::uuid`, id, name, deptID); err != nil {
		return saverDBErr(err)
	}
	if old.SystemUserID != "" {
		if _, err := tx.Exec(ctx, `UPDATE users SET last_name = $2 WHERE id = $1::uuid`, old.SystemUserID, name); err != nil {
			return err
		}
		if deptID != old.DepartmentID {
			// die Identitäten der PCs dieses Profils ziehen die Abteilung nach
				if _, err := tx.Exec(ctx, `UPDATE device_identities SET department_id = NULLIF($2, '')::uuid
					WHERE art = 'schoner-pc' AND ref_id IN (SELECT id FROM terminal_devices WHERE user_id = $1::uuid AND client_kind = 'schoner-pc')`,
					old.SystemUserID, deptID); err != nil {
					return err
				}
				// Erlaubnisse wandern mit der Abteilung, Verbote bleiben.
			if _, err := tx.Exec(ctx, `DELETE FROM user_permissions WHERE user_id = $1::uuid AND granted`, old.SystemUserID); err != nil {
				return err
			}
			if deptID != "" {
				if err := grantSaverViewPerms(ctx, tx, old.SystemUserID, deptID); err != nil {
					return err
				}
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	_ = h.rbac.RefreshCache(ctx)
	if name != old.Name {
		h.addHistory(ctx, "screensaver_profile", id, "updated", "", old.Name, name, "Name geändert", by)
	}
	if deptID != old.DepartmentID {
		h.addHistory(ctx, "screensaver_profile", id, "updated", "", old.DepartmentID, deptID, "Abteilung geändert", by)
	}
	return nil
}

func (h *Handler) deleteSaverProfile(ctx context.Context, id, by string) error {
	old, err := h.saverProfileByID(ctx, id)
	if err != nil {
		return err
	}
	if old.IsDefault {
		return errSaverDefault
	}
	def, err := h.defaultSaverProfile(ctx)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE screensaver_devices SET profile_id = $2::uuid WHERE profile_id = $1::uuid`, id, def.ID); err != nil {
		return err
	}
	// PCs mit dem Windows-Programm hängen am Systembenutzer des Profils: auf die Vorgabe umhängen (sonst wären sie mit
	// dem deaktivierten Benutzer still ungültig)
	var movedPCs []string
	if old.SystemUserID != "" && def.SystemUserID != "" {
		rows, err := tx.Query(ctx, `UPDATE terminal_devices SET user_id = $2::uuid
			WHERE user_id = $1::uuid AND client_kind = 'schoner-pc' RETURNING id::text`, old.SystemUserID, def.SystemUserID)
		if err != nil {
			return err
		}
		movedPCs, err = pgx.CollectRows(rows, pgx.RowTo[string])
			if err == nil && len(movedPCs) > 0 {
				_, err = tx.Exec(ctx, `UPDATE device_identities SET department_id = NULLIF($2, '')::uuid
					WHERE art = 'schoner-pc' AND ref_id = ANY($1::uuid[])`, movedPCs, def.DepartmentID)
			}
			if err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM screensaver_profiles WHERE id = $1::uuid`, id); err != nil {
		return err
	}
	defer func() {
		for _, pc := range movedPCs {
			saverPCDevices.forget(pc)
		}
	}()
	if old.SystemUserID != "" {
		if _, err := tx.Exec(ctx, `UPDATE users SET active = false WHERE id = $1::uuid`, old.SystemUserID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	_ = h.rbac.RefreshCache(ctx)
	h.addHistory(ctx, "screensaver_profile", id, "delete", "", old.Name, "", "Bildschirmschoner-Profil gelöscht, Geräte auf die Vorgabe gelegt", by)
	return nil
}

// isSaverUser: gehört der Benutzer zu einem Schoner-Profil? Bei einem Fehler "ja" (im Zweifel sperren).
func (h *Handler) isSaverUser(ctx context.Context, uid string) bool {
	var ok bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM screensaver_profiles WHERE system_user_id = $1::uuid)`, uid).Scan(&ok); err != nil {
		return true
	}
	return ok
}

var saverUserPath = regexp.MustCompile(`^/(?:api/v1/)?users/([^/]+)(?:/|$)`)

// saverNormID: Kennung in der Schreibweise der Datenbank. PostgreSQL nimmt 32 Hex-Zeichen mit beliebig
// gesetzten Bindestrichen (auch nach jeder Vierergruppe), in geschweiften Klammern, groß oder klein.
// Deshalb hier selbst normalisieren (uuid.Parse ist enger). Was keine Kennung ist (me, save-web), liefert false.
func saverNormID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") {
		if !strings.HasSuffix(s, "}") {
			return "", false
		}
		s = s[1 : len(s)-1]
	}
	s = strings.ToLower(strings.ReplaceAll(s, "-", ""))
	if len(s) != 32 {
		return "", false
	}
	for _, ch := range s {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return "", false
		}
	}
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], true
}

// saverUserGuard: schreibende Wege der Benutzerverwaltung lehnen Schoner-Benutzer ab (409).
// Rechte entziehen und Verbote setzen bleibt über /permissions möglich (dort prüft
// UserPermissionSetWeb, dass nie mehr als Ansichtsrechte in der Profil-Abteilung entstehen).
func (h *Handler) saverUserGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		var targets []string
		if r.URL.Path == "/users/save-web" {
			if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
				response.Error(w, http.StatusBadRequest, "Formular konnte nicht gelesen werden")
				return
			}
			for _, k := range []string{"id", "user_id"} {
				if id, ok := saverNormID(r.FormValue(k)); ok {
					targets = append(targets, id)
				}
			}
		} else if m := saverUserPath.FindStringSubmatch(r.URL.Path); m != nil &&
			!strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/permissions") {
			if id, ok := saverNormID(m[1]); ok {
				targets = append(targets, id)
			}
		}
		for _, id := range targets {
			if h.isSaverUser(r.Context(), id) {
				response.Fail(w, http.StatusConflict, errSaverUser)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
