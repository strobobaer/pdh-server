package it

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/assignees"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

type AssetType string
type AssetStatus string

const (
	TypeServer      AssetType = "server"
	TypeNetwork     AssetType = "network"
	TypeWorkstation AssetType = "workstation"
	TypePrinter     AssetType = "printer"
	TypePhone       AssetType = "phone"
	TypeTablet      AssetType = "tablet"
	TypeOther       AssetType = "other"

	StatusActive      AssetStatus = "active"
	StatusInactive    AssetStatus = "inactive"
	StatusMaintenance AssetStatus = "maintenance"
	StatusRetired     AssetStatus = "retired"
)

type Asset struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	Type             AssetType   `json:"type"`
	Status           AssetStatus `json:"status"`
	Hostname         string      `json:"hostname,omitempty"`
	IPAddress        string      `json:"ip_address,omitempty"`
	MACAddress       string      `json:"mac_address,omitempty"`
	Manufacturer     string      `json:"manufacturer,omitempty"`
	ManufacturerID   *string     `json:"manufacturer_id,omitempty"`
	ManufacturerName string      `json:"manufacturer_name,omitempty"`
	Model            string      `json:"model,omitempty"`
	SerialNo         string      `json:"serial_no,omitempty"`
	Location         string      `json:"location,omitempty"`
	OS               string      `json:"os,omitempty"`
	PurchasedAt      *string     `json:"purchased_at,omitempty"`
	WarrantyUntil    *string     `json:"warranty_until,omitempty"`
	AssignedTo       *string     `json:"assigned_to,omitempty"`
	InfrastructureID *string     `json:"infrastructure_id,omitempty"`
	Notes            string      `json:"notes,omitempty"`
	CreatedBy        string      `json:"created_by"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
	AssigneeName     string      `json:"assignee_name,omitempty"`
	// Assignees: alle Zuständigen, Hauptperson (assigned_to) zuerst; nur GetByID
	Assignees       []assignees.Person `json:"assignees,omitempty"`
	assigneeIDs     []string           // nur beim Anlegen: mehr als eine Person
	ResponsibleTo   *string            `json:"responsible_to,omitempty"`
	ResponsibleName string             `json:"responsible_name,omitempty"`
	InfraName       string             `json:"infra_name,omitempty"`
	// Netzabgleich (Migration 164): Quelle, Zustand und Firmware.
	NetSource      string     `json:"net_source,omitempty"`
	NetExternalID  string     `json:"net_external_id,omitempty"`
	NetRole        string     `json:"net_role,omitempty"`
	NetMonitored   bool       `json:"net_monitored"`
	NetState       string     `json:"net_state,omitempty"`
	NetStateSince  *time.Time `json:"net_state_since,omitempty"`
	NetLastSeen    *time.Time `json:"net_last_seen,omitempty"`
	Firmware       string     `json:"firmware,omitempty"`
	FirmwareUpdate bool       `json:"firmware_update"`
	NetUplink      string     `json:"net_uplink,omitempty"`
	NetGone        bool       `json:"net_gone"`
	NetDetached    bool       `json:"net_detached"` // „Quelle trennen“: Quelle bleibt, kein Abgleich
}

// netCols: Netzfelder in fester Reihenfolge (zu netDest).
const netCols = `COALESCE(a.net_source,''), COALESCE(a.net_external_id,''), COALESCE(a.net_role,''),
		a.net_monitored, a.net_state, a.net_state_since, a.net_last_seen,
		a.firmware, a.firmware_update, a.net_uplink, a.net_gone, a.net_detached`

func netDest(a *Asset) []any {
	return []any{&a.NetSource, &a.NetExternalID, &a.NetRole, &a.NetMonitored, &a.NetState,
		&a.NetStateSince, &a.NetLastSeen, &a.Firmware, &a.FirmwareUpdate, &a.NetUplink, &a.NetGone, &a.NetDetached}
}

type CreateAssetInput struct {
	Name             string        `json:"name"`
	Type             AssetType     `json:"type"`
	Hostname         string        `json:"hostname"`
	IPAddress        string        `json:"ip_address"`
	Manufacturer     string        `json:"manufacturer"`
	ManufacturerID   *string       `json:"manufacturer_id,omitempty"`
	Model            string        `json:"model"`
	SerialNo         string        `json:"serial_no"`
	Location         string        `json:"location"`
	OS               string        `json:"os"`
	AssignedTo       *string       `json:"assigned_to,omitempty"`
	Assignees        assignees.IDs `json:"assignees,omitempty"` // alle, Hauptperson zuerst; fehlt = nur assigned_to
	InfrastructureID *string       `json:"infrastructure_id,omitempty"`
	Notes            string        `json:"notes"`
}

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func (r *Repository) Create(ctx context.Context, a *Asset) error {
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
		INSERT INTO it_assets (id, name, type, status, hostname, ip_address, mac_address,
		  manufacturer, manufacturer_id, model, serial_no, location, os, assigned_to, infrastructure_id, notes, created_by)
		VALUES (pdh_uuid_v7(), $1, $2, 'active', $3, $4, '', $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING id, created_at, updated_at`,
			a.Name, a.Type, a.Hostname, a.IPAddress,
			a.Manufacturer, a.ManufacturerID, a.Model, a.SerialNo, a.Location, a.OS,
			a.AssignedTo, a.InfrastructureID, a.Notes, a.CreatedBy,
		).Scan(&a.ID, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return err
		}
		if len(a.assigneeIDs) > 1 {
			_, err := assignees.Set(ctx, tx, assignees.ITAsset, a.ID, a.assigneeIDs, a.CreatedBy)
			return err
		}
		return nil
	})
	if err != nil {
		return assetTypeError(err)
	}
	added := a.assigneeIDs
	if len(added) == 0 && a.AssignedTo != nil {
		added = assignees.Normalize([]string{*a.AssignedTo})
	}
	assignees.Notify(ctx, assignees.ITAsset, a.ID, assignees.Change{After: added, Added: added}, a.CreatedBy)
	if a.InfrastructureID != nil {
		_ = r.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id=$1`, *a.InfrastructureID).Scan(&a.InfraName)
	}
	return nil
}

// GetByID liefert ein einzelnes Asset inkl. Fälligkeits-/Garantiedatum,
// zugewiesenem Nutzer und Infrastruktur-Namen (für die Detailseite).
func (r *Repository) GetByID(ctx context.Context, id string) (*Asset, error) {
	a := &Asset{}
	var purchasedAt, warrantyUntil *time.Time
	err := r.db.QueryRow(ctx, `SELECT a.id, a.name, a.type, a.status,
		COALESCE(a.hostname,''), COALESCE(a.ip_address,''), COALESCE(a.mac_address,''),
		COALESCE(a.manufacturer,''), a.manufacturer_id, COALESCE(bp.name,''), COALESCE(a.model,''), COALESCE(a.serial_no,''),
		COALESCE(a.location,''), COALESCE(a.os,''), a.purchased_at, a.warranty_until,
		a.assigned_to, a.infrastructure_id,
		COALESCE(a.notes,''), a.created_by, a.created_at, a.updated_at,
		COALESCE(u.first_name||' '||u.last_name,''), COALESCE(i.name,''),
		a.responsible_to, COALESCE(ru.first_name||' '||ru.last_name,''),
		`+netCols+`
		FROM it_assets a
		LEFT JOIN users u ON a.assigned_to = u.id
		LEFT JOIN users ru ON a.responsible_to = ru.id
		LEFT JOIN infrastructure i ON a.infrastructure_id = i.id
		LEFT JOIN business_partners bp ON a.manufacturer_id = bp.id
		WHERE a.id=$1`, id).Scan(append([]any{&a.ID, &a.Name, &a.Type, &a.Status,
		&a.Hostname, &a.IPAddress, &a.MACAddress,
		&a.Manufacturer, &a.ManufacturerID, &a.ManufacturerName, &a.Model, &a.SerialNo,
		&a.Location, &a.OS, &purchasedAt, &warrantyUntil,
		&a.AssignedTo, &a.InfrastructureID,
		&a.Notes, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt, &a.AssigneeName, &a.InfraName,
		&a.ResponsibleTo, &a.ResponsibleName}, netDest(a)...)...)
	if err != nil {
		return nil, err
	}
	if purchasedAt != nil {
		s := purchasedAt.Format("2006-01-02")
		a.PurchasedAt = &s
	}
	if warrantyUntil != nil {
		s := warrantyUntil.Format("2006-01-02")
		a.WarrantyUntil = &s
	}
	m, err := assignees.Load(ctx, r.db, assignees.ITAsset, []string{a.ID})
	a.Assignees = m[a.ID]
	return a, err
}

// UpdateDetailsInput fasst die auf der Detailseite bearbeitbaren Felder
// zusammen. Wird immer komplett aus dem vorausgefüllten Formular gesendet,
// deshalb hier bewusst kein partielles COALESCE-Update wie bei den
// gezielten Einzelfeld-Endpunkten andernorts.
type UpdateDetailsInput struct {
	Name             string
	Type             AssetType
	Hostname         string
	IPAddress        string
	MACAddress       string
	Manufacturer     string
	ManufacturerID   *string
	Model            string
	SerialNo         string
	Location         string
	OS               string
	PurchasedAt      *string
	WarrantyUntil    *string
	AssignedTo       *string       // Hauptperson; mit Assignees nur, wenn sie vom Stand abweicht (assignees.Reconcile)
	Assignees        assignees.IDs // alle Zuständigen, Hauptperson zuerst (nil = nur die Hauptperson ändern)
	UserID           string        // wer ändert (Verlauf und Hinweise)
	ResponsibleTo    *string
	InfrastructureID *string
	Notes            string
}

func (r *Repository) UpdateDetails(ctx context.Context, id string, in *UpdateDetailsInput) error {
	if err := response.Need("name", in.Name, "Bitte einen Namen angeben"); err != nil {
		return err
	}
	var ch assignees.Change
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		var old string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(ip_address, '') FROM it_assets WHERE id = $1 FOR UPDATE`, id).Scan(&old); err != nil {
			return err
		}
		ip, err := CheckIP(in.IPAddress, old)
		if err != nil {
			return err
		}
		main := in.AssignedTo
		if in.Assignees != nil {
			var err error
			if ch, err = assignees.SetInput(ctx, tx, assignees.ITAsset, id, in.Assignees, in.AssignedTo, in.UserID); err != nil {
				return err
			}
			main = assignees.Main(ch.After, nil)
		}
		_, err = tx.Exec(ctx, `
		UPDATE it_assets SET
			name=$1, type=$2, hostname=$3, ip_address=$4, mac_address=$5,
			manufacturer=$6, manufacturer_id=$7, model=$8, serial_no=$9, location=$10, os=$11,
			purchased_at=$12, warranty_until=$13, assigned_to=$14, infrastructure_id=$15,
			notes=$16, responsible_to=$18, updated_at=NOW()
		WHERE id=$17`,
			in.Name, in.Type, in.Hostname, ip, in.MACAddress,
			in.Manufacturer, in.ManufacturerID, in.Model, in.SerialNo, in.Location, in.OS,
			in.PurchasedAt, in.WarrantyUntil, main, in.InfrastructureID,
			in.Notes, id, in.ResponsibleTo)
		return err
	})
	if err != nil {
		return assetTypeError(err)
	}
	assignees.Notify(ctx, assignees.ITAsset, id, ch, in.UserID)
	return nil
}

// assetTypeError macht aus einer Fremdschlüssel-Verletzung des Typs (unbekannte
// Kategorie) ErrCategoryInvalid; andere Fehler bleiben unverändert.
func assetTypeError(err error) error {
	if isPgCode(err, pgForeignKey, assetTypeFK) {
		return fmt.Errorf("%w: Kategorie unbekannt", ErrCategoryInvalid)
	}
	return err
}

func (r *Repository) List(ctx context.Context, assetType AssetType, status AssetStatus) ([]*Asset, error) {
	query := `SELECT a.id, a.name, a.type, a.status,
		COALESCE(a.hostname,''), COALESCE(a.ip_address,''), COALESCE(a.mac_address,''),
		COALESCE(a.manufacturer,''), a.manufacturer_id, COALESCE(bp.name,''), COALESCE(a.model,''), COALESCE(a.serial_no,''),
		COALESCE(a.location,''), COALESCE(a.os,''), a.assigned_to, a.infrastructure_id,
		COALESCE(a.notes,''), a.created_by, a.created_at, a.updated_at,
		COALESCE(u.first_name||' '||u.last_name,''), COALESCE(i.name,''),
		` + netCols + `
		FROM it_assets a
		LEFT JOIN users u ON a.assigned_to = u.id
		LEFT JOIN infrastructure i ON a.infrastructure_id = i.id
		LEFT JOIN business_partners bp ON a.manufacturer_id = bp.id
		WHERE 1=1`
	args := []interface{}{}
	n := 1
	if assetType != "" {
		query += ` AND a.type=$` + string(rune('0'+n))
		args = append(args, assetType)
		n++
	}
	if status != "" {
		query += ` AND a.status=$` + string(rune('0'+n))
		args = append(args, status)
	}
	query += " ORDER BY a.type, a.name"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*Asset
	for rows.Next() {
		a := &Asset{}
		if err := rows.Scan(append([]any{&a.ID, &a.Name, &a.Type, &a.Status,
			&a.Hostname, &a.IPAddress, &a.MACAddress,
			&a.Manufacturer, &a.ManufacturerID, &a.ManufacturerName, &a.Model, &a.SerialNo,
			&a.Location, &a.OS, &a.AssignedTo, &a.InfrastructureID,
			&a.Notes, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt, &a.AssigneeName, &a.InfraName}, netDest(a)...)...); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, nil
}

// errAssetGone: Das Gerät wurde inzwischen gelöscht – nichts gespeichert, also kein Erfolg.
type errAssetGone struct{}

func (errAssetGone) Error() string   { return "Das IT-Gerät gibt es nicht mehr." }
func (errAssetGone) HTTPStatus() int { return http.StatusNotFound }

// Valid: einer der vier Zustände.
func (s AssetStatus) Valid() bool {
	return s == StatusActive || s == StatusInactive || s == StatusMaintenance || s == StatusRetired
}

func (r *Repository) UpdateStatus(ctx context.Context, id string, status AssetStatus) error {
	// Wieder in Betrieb genommen: Eine Vormerkung zum Löschen gilt dann nicht mehr.
	// Reihenfolge überall: erst das Gerät sperren, dann die Vormerkung.
	return pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE it_assets SET status=$1::text::it_asset_status, updated_at=NOW() WHERE id=$2::uuid`, string(status), id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errAssetGone{}
		}
		_, err = tx.Exec(ctx, `DELETE FROM it_deletion_marks WHERE asset_id = $1::uuid AND $2::text <> 'retired'`, id, string(status))
		return err
	})
}

func (r *Repository) GetStats(ctx context.Context) (map[string]int, error) {
	var total, active, servers, network int
	r.db.QueryRow(ctx, `SELECT COUNT(*) FROM it_assets`).Scan(&total)
	r.db.QueryRow(ctx, `SELECT COUNT(*) FROM it_assets WHERE status='active'`).Scan(&active)
	r.db.QueryRow(ctx, `SELECT COUNT(*) FROM it_assets WHERE type='server'`).Scan(&servers)
	r.db.QueryRow(ctx, `SELECT COUNT(*) FROM it_assets WHERE type='network'`).Scan(&network)
	return map[string]int{"total": total, "active": active, "servers": servers, "network": network}, nil
}

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }
func (s *Service) Create(ctx context.Context, in *CreateAssetInput, userID string) (*Asset, error) {
	ip, err := CheckIP(in.IPAddress, "")
	if err != nil {
		return nil, err
	}
	in.IPAddress = ip
	var ids []string
	in.Assignees = assignees.Reconcile(nil, in.Assignees, in.AssignedTo)
	if len(in.Assignees) > 0 {
		if ids, err = assignees.Check(ctx, s.repo.db, in.Assignees); err != nil {
			return nil, err
		}
	}
	in.AssignedTo = assignees.Main(in.Assignees, in.AssignedTo)
	a := &Asset{assigneeIDs: ids, Name: in.Name, Type: in.Type, Hostname: in.Hostname,
		IPAddress: in.IPAddress, Manufacturer: in.Manufacturer, ManufacturerID: in.ManufacturerID, Model: in.Model,
		SerialNo: in.SerialNo, Location: in.Location, OS: in.OS,
		AssignedTo: in.AssignedTo, InfrastructureID: in.InfrastructureID, Notes: in.Notes, CreatedBy: userID}
	return a, s.repo.Create(ctx, a)
}
func (s *Service) List(ctx context.Context, t AssetType, st AssetStatus) ([]*Asset, error) {
	return s.repo.List(ctx, t, st)
}
func (s *Service) GetByID(ctx context.Context, id string) (*Asset, error) {
	return s.repo.GetByID(ctx, id)
}
func (s *Service) UpdateDetails(ctx context.Context, id string, in *UpdateDetailsInput) error {
	return s.repo.UpdateDetails(ctx, id, in)
}
func (s *Service) UpdateStatus(ctx context.Context, id string, status AssetStatus) error {
	return s.repo.UpdateStatus(ctx, id, status)
}
func (s *Service) GetStats(ctx context.Context) (map[string]int, error) { return s.repo.GetStats(ctx) }

// Kategorien: durchgereicht an das Repository (siehe categories.go).
func (s *Service) Categories(ctx context.Context, withInactive bool) ([]Category, error) {
	return s.repo.Categories(ctx, withInactive)
}
func (s *Service) Category(ctx context.Context, key string) (*Category, error) {
	return s.repo.Category(ctx, key)
}
func (s *Service) CreateCategory(ctx context.Context, c *Category) error {
	return s.repo.CreateCategory(ctx, c)
}
func (s *Service) UpdateCategory(ctx context.Context, c *Category) error {
	return s.repo.UpdateCategory(ctx, c)
}
func (s *Service) SetCategoryActive(ctx context.Context, key string, on bool) error {
	return s.repo.SetCategoryActive(ctx, key, on)
}
func (s *Service) DeleteCategory(ctx context.Context, key string) error {
	return s.repo.DeleteCategory(ctx, key)
}
func (s *Service) SetAssetGrace(ctx context.Context, assetID string, minutes *int) error {
	return s.repo.SetAssetGrace(ctx, assetID, minutes)
}

type Handler struct{ svc *Service }

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))
	r.Get("/", h.List)
	r.Post("/", h.Create)
	r.Get("/stats", h.Stats)
	r.Put("/{id}/status", h.UpdateStatus)
	return r
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	list, err := h.svc.List(r.Context(), AssetType(r.URL.Query().Get("type")), AssetStatus(r.URL.Query().Get("status")))
	if err != nil {
		response.Error(w, 500, err.Error())
		return
	}
	response.JSON(w, 200, list)
}
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateAssetInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("name", in.Name, "Bitte einen Namen angeben")) {
		return
	}
	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	a, err := h.svc.Create(r.Context(), &in, userID)
	if err != nil {
		code := 500
		var ip *IPError
		if errors.Is(err, ErrCategoryInvalid) || assignees.IsInput(err) || errors.As(err, &ip) {
			code = 400
		}
		response.Error(w, code, err.Error())
		return
	}
	response.JSON(w, 201, a)
}
func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Status AssetStatus `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if !in.Status.Valid() {
		response.Fail(w, 400, &response.FieldError{Field: "status", Text: "Bitte einen gültigen Status wählen"})
		return
	}
	if err := h.svc.UpdateStatus(r.Context(), chi.URLParam(r, "id"), in.Status); err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": string(in.Status)})
}
func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	stats, _ := h.svc.GetStats(r.Context())
	response.JSON(w, 200, stats)
}
