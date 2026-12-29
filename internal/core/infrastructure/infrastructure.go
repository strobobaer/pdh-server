package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

type InfraType string

const (
	TypeBuilding InfraType = "building"
	// TypeDryingChamber: Trockenkammer mit Bauteilen (Motoren, Klappen, Heizung, Tor) – web/chamber.go
	TypeDryingChamber InfraType = "drying_chamber"
	TypeLine          InfraType = "line"
	TypePlant         InfraType = "plant"
	TypeDevice        InfraType = "device"
	// Betriebsmittel (Migration 264)
	TypeGroup          InfraType = "group"           // Ordner ohne eigene Technik
	TypeVehicle        InfraType = "vehicle"         // Fahrzeug (Stapler, Lkw, Pkw)
	TypeTrailer        InfraType = "trailer"         // Anhänger
	TypePressureDevice InfraType = "pressure_device" // Druckgerät (Kessel, Behälter, Kompressor)
	TypeHydraulicUnit  InfraType = "hydraulic_unit"  // Hydraulikaggregat
	TypeHose           InfraType = "hose"            // Schlauchleitung
	TypeBuildingPart   InfraType = "building_part"   // Gebäudeteil (Tor, Dach, Halle)
	TypeBuildingSystem InfraType = "building_system" // Gebäudetechnik (Brandmeldeanlage, Lüftung)
)

type Infrastructure struct {
	ID               string            `json:"id"`
	ParentID         *string           `json:"parent_id,omitempty"`
	Name             string            `json:"name"`
	Type             InfraType         `json:"type"`
	Description      string            `json:"description,omitempty"`
	Location         string            `json:"location,omitempty"`
	SerialNo         string            `json:"serial_no,omitempty"`
	Manufacturer     string            `json:"manufacturer,omitempty"`
	ManufacturerID   *string           `json:"manufacturer_id,omitempty"`
	ManufacturerName string            `json:"manufacturer_name,omitempty"`
	Model            string            `json:"model,omitempty"`
	InstalledAt      *string           `json:"installed_at,omitempty"`
	Active           bool              `json:"active"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
	Children         []*Infrastructure `json:"children,omitempty"`

	// Kostenstelle (strukturiert, aus der cost_centers-Liste)
	CostCenterID     *string `json:"cost_center_id,omitempty"`
	CostCenterNumber string  `json:"cost_center_number,omitempty"`
	CostCenterName   string  `json:"cost_center_name,omitempty"`

	// Projektmodus (gesetzt von internal/web über Handler.TreeFor): Anlage im Bau bzw. für die
	// Person gesperrt (nur Kennung, Name und Typ, keine Unteranlagen).
	UnderConstruction bool `json:"under_construction,omitempty"`
	Locked            bool `json:"locked,omitempty"`
}

type CreateInput struct {
	ParentID       *string   `json:"parent_id,omitempty"`
	Name           string    `json:"name"`
	Type           InfraType `json:"type"`
	Description    string    `json:"description,omitempty"`
	Location       string    `json:"location,omitempty"`
	SerialNo       string    `json:"serial_no,omitempty"`
	Manufacturer   string    `json:"manufacturer,omitempty"`
	ManufacturerID *string   `json:"manufacturer_id,omitempty"`
	Model          string    `json:"model,omitempty"`
	CostCenterID   *string   `json:"cost_center_id,omitempty"`
	InstalledAt    *string   `json:"installed_at,omitempty"`
}

type UpdateInput struct {
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	Location       string  `json:"location"`
	SerialNo       string  `json:"serial_no"`
	Manufacturer   string  `json:"manufacturer"`
	ManufacturerID *string `json:"manufacturer_id,omitempty"`
	Model          string  `json:"model"`
	CostCenterID   *string `json:"cost_center_id,omitempty"`
}

// ── Repository ───────────────────────────────────────────────

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

const selectCols = `i.id, i.parent_id, i.name, i.type, COALESCE(i.description,'') AS description, COALESCE(i.location,'') AS location,
	COALESCE(i.serial_no,'') AS serial_no, COALESCE(i.manufacturer,'') AS manufacturer, i.manufacturer_id, COALESCE(bp.name,'') AS manufacturer_name, COALESCE(i.model,'') AS model,
	i.installed_at::text,
	i.active, i.created_at, i.updated_at,
	i.cost_center_id, COALESCE(cc.number,'') AS cc_number, COALESCE(cc.name,'') AS cc_name`

const fromJoin = `FROM infrastructure i LEFT JOIN cost_centers cc ON i.cost_center_id = cc.id LEFT JOIN business_partners bp ON i.manufacturer_id = bp.id`

// scanItem liest eine Zeile – Reihenfolge muss mit selectCols übereinstimmen
func scanItem(row interface{ Scan(...interface{}) error }) (*Infrastructure, error) {
	i := &Infrastructure{}
	err := row.Scan(
		&i.ID, &i.ParentID, &i.Name, &i.Type,
		&i.Description, &i.Location,
		&i.SerialNo, &i.Manufacturer, &i.ManufacturerID, &i.ManufacturerName, &i.Model,
		&i.InstalledAt,
		&i.Active, &i.CreatedAt, &i.UpdatedAt,
		&i.CostCenterID, &i.CostCenterNumber, &i.CostCenterName,
	)
	return i, err
}

// Querier: Pool oder Transaktion (CreateTx).
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (r *Repository) Create(ctx context.Context, i *Infrastructure) error {
	return createWith(ctx, r.db, i)
}

func createWith(ctx context.Context, q Querier, i *Infrastructure) error {
	return q.QueryRow(ctx,
		`INSERT INTO infrastructure
		 (id, parent_id, name, type, description, location, serial_no, manufacturer, manufacturer_id, model, cost_center_id, installed_at)
		 VALUES (pdh_uuid_v7(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		 RETURNING id, active, created_at, updated_at`,
		i.ParentID, i.Name, i.Type, i.Description,
		i.Location, i.SerialNo, i.Manufacturer, i.ManufacturerID, i.Model, i.CostCenterID, i.InstalledAt,
	).Scan(&i.ID, &i.Active, &i.CreatedAt, &i.UpdatedAt)
}

func (r *Repository) GetByID(ctx context.Context, id string) (*Infrastructure, error) {
	row := r.db.QueryRow(ctx,
		`SELECT `+selectCols+` `+fromJoin+` WHERE i.id=$1 AND i.active=true`, id)
	return scanItem(row)
}

func (r *Repository) List(ctx context.Context, parentID *string, infraType InfraType) ([]*Infrastructure, error) {
	query := `SELECT ` + selectCols + ` ` + fromJoin + ` WHERE i.active=true`
	args := []interface{}{}
	n := 1
	if parentID != nil {
		query += fmt.Sprintf(" AND i.parent_id=$%d", n)
		args = append(args, *parentID)
		n++
	} else {
		query += " AND i.parent_id IS NULL"
	}
	if infraType != "" {
		query += fmt.Sprintf(" AND i.type=$%d", n)
		args = append(args, infraType)
	}
	query += " ORDER BY i.type, i.name"

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*Infrastructure
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, nil
}

func (r *Repository) GetTree(ctx context.Context) ([]*Infrastructure, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+selectCols+` `+fromJoin+` WHERE i.active=true ORDER BY i.type, i.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	all := map[string]*Infrastructure{}
	var roots []*Infrastructure

	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		i.Children = []*Infrastructure{}
		all[i.ID] = i
	}

	for _, item := range all {
		if item.ParentID == nil {
			roots = append(roots, item)
		} else if parent, ok := all[*item.ParentID]; ok {
			parent.Children = append(parent.Children, item)
		}
	}
	return roots, nil
}

func (r *Repository) Update(ctx context.Context, i *Infrastructure) error {
	_, err := r.db.Exec(ctx,
		`UPDATE infrastructure SET name=$1, description=$2, location=$3,
		 serial_no=$4, manufacturer=$5, manufacturer_id=$6, model=$7, cost_center_id=$8, updated_at=NOW() WHERE id=$9`,
		i.Name, i.Description, i.Location,
		i.SerialNo, i.Manufacturer, i.ManufacturerID, i.Model, i.CostCenterID, i.ID)
	return err
}

func (r *Repository) Deactivate(ctx context.Context, id string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE infrastructure SET active=false, updated_at=NOW() WHERE id=$1`, id)
	return err
}

func (r *Repository) Search(ctx context.Context, q string) ([]*Infrastructure, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+selectCols+` `+fromJoin+` WHERE i.active=true AND (
		 i.name ILIKE $1 OR i.description ILIKE $1 OR i.serial_no ILIKE $1 OR
		 i.manufacturer ILIKE $1 OR i.model ILIKE $1 OR i.location ILIKE $1 OR
		 cc.name ILIKE $1 OR cc.number ILIKE $1)
		 ORDER BY i.type, i.name LIMIT 50`, "%"+q+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*Infrastructure
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, nil
}

func (r *Repository) GetStats(ctx context.Context) (map[string]int, error) {
	rows, err := r.db.Query(ctx,
		`SELECT type, COUNT(*) FROM infrastructure WHERE active=true GROUP BY type`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := map[string]int{}
	for rows.Next() {
		var t string
		var c int
		rows.Scan(&t, &c)
		stats[t] = c
	}
	return stats, nil
}

// ── Service ──────────────────────────────────────────────────

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

func (s *Service) Create(ctx context.Context, in *CreateInput) (*Infrastructure, error) {
	i := &Infrastructure{ParentID: in.ParentID, Name: in.Name, Type: in.Type,
		Description: in.Description, Location: in.Location,
		SerialNo: in.SerialNo, Manufacturer: in.Manufacturer, ManufacturerID: in.ManufacturerID,
		Model: in.Model, CostCenterID: in.CostCenterID, InstalledAt: in.InstalledAt}
	return i, s.repo.Create(ctx, i)
}

// CreateTx: wie Create, aber in der Transaktion des Aufrufers (Anlegen als Anlage im Bau, web).
func (s *Service) CreateTx(ctx context.Context, q Querier, in *CreateInput) (*Infrastructure, error) {
	i := &Infrastructure{ParentID: in.ParentID, Name: in.Name, Type: in.Type,
		Description: in.Description, Location: in.Location,
		SerialNo: in.SerialNo, Manufacturer: in.Manufacturer, ManufacturerID: in.ManufacturerID,
		Model: in.Model, CostCenterID: in.CostCenterID, InstalledAt: in.InstalledAt}
	return i, createWith(ctx, q, i)
}
func (s *Service) GetByID(ctx context.Context, id string) (*Infrastructure, error) {
	return s.repo.GetByID(ctx, id)
}
func (s *Service) List(ctx context.Context, p *string, t InfraType) ([]*Infrastructure, error) {
	return s.repo.List(ctx, p, t)
}
func (s *Service) GetTree(ctx context.Context) ([]*Infrastructure, error) { return s.repo.GetTree(ctx) }
func (s *Service) Search(ctx context.Context, q string) ([]*Infrastructure, error) {
	return s.repo.Search(ctx, q)
}
func (s *Service) GetStats(ctx context.Context) (map[string]int, error) { return s.repo.GetStats(ctx) }
func (s *Service) Deactivate(ctx context.Context, id string) error      { return s.repo.Deactivate(ctx, id) }
func (s *Service) Update(ctx context.Context, id string, in *UpdateInput) error {
	return s.repo.Update(ctx, &Infrastructure{ID: id, Name: in.Name,
		Description: in.Description, Location: in.Location,
		SerialNo: in.SerialNo, Manufacturer: in.Manufacturer, ManufacturerID: in.ManufacturerID, Model: in.Model,
		CostCenterID: in.CostCenterID})
}

// ── Handler ──────────────────────────────────────────────────

type Handler struct {
	svc *Service
	// ParentAllowed: darf die Person unter diesem Element anlegen (leer = oberste Ebene)? status 0 = ja.
	// Gesetzt von internal/web (dieselbe Regel wie auf der Seite „Infrastruktur“); ohne Prüfer wird abgelehnt.
	ParentAllowed func(r *http.Request, parentID string) (status int, msg string)
	// LockParent: nimmt die Schreibsperre für das Anlegen unter diesem Element und prüft unter der Sperre
	// erneut (gesetzt von internal/web); release gibt sie wieder frei. Ohne Hook keine Sperre.
	LockParent func(r *http.Request, parentID string) (release func(), status int, msg string)
	// TreeFor: Baum für die anfragende Person (Anlagen im Bau, gesetzt von internal/web); ohne
	// Hook unverändert.
	TreeFor func(r *http.Request, tree []*Infrastructure) []*Infrastructure
	// ListFor, StatsFor: dasselbe für Liste, Kinder, Suche und Zählung.
	ListFor  func(r *http.Request, items []*Infrastructure) []*Infrastructure
	StatsFor func(r *http.Request, stats map[string]int) map[string]int
}

func (h *Handler) listFor(r *http.Request, items []*Infrastructure) []*Infrastructure {
	if h.ListFor != nil {
		return h.ListFor(r, items)
	}
	return items
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Routes: Lesen fuer alle Angemeldeten; Anlegen, Aendern und Deaktivieren
// nur mit editGuard (Berechtigung "infrastructure.edit").
func (h *Handler) Routes(jwtSecret string, editGuard func(http.Handler) http.Handler) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Auth(jwtSecret))
	r.Get("/", h.List)
	r.Get("/tree", h.GetTree)
	r.Get("/search", h.Search)
	r.Get("/stats", h.Stats)
	r.Get("/{id}", h.GetByID)
	r.Get("/{id}/children", h.GetChildren)
	r.Group(func(r chi.Router) {
		r.Use(editGuard)
		r.Post("/", h.Create)
		r.Post("/{id}", h.Update) // FIX: war PUT, wird von Cloudflare/Nginx blockiert
		r.Delete("/{id}", h.Deactivate)
	})
	return r
}

func decode(r *http.Request, v interface{}) error { return json.NewDecoder(r.Body).Decode(v) }

// checkType: Typ einer Anlage aus der Eingabe – unbekannte sind eine Ablehnung, kein Fehler der Datenbank.
func checkType(t InfraType) error {
	if err := response.Need("type", string(t), "Bitte einen Typ angeben"); err != nil {
		return err
	}
	if !validInfraType(t) {
		return &response.FieldError{Field: "type", Text: "Diesen Typ gibt es nicht"}
	}
	return nil
}

// filterType: ?type= der Listen (leer = alle).
func filterType(r *http.Request) (InfraType, error) {
	t := InfraType(r.URL.Query().Get("type"))
	if t == "" {
		return t, nil
	}
	return t, checkType(t)
}

func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	var in CreateInput
	if err := decode(r, &in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("name", in.Name, "Bitte einen Namen angeben"), checkType(in.Type)) {
		return
	}
	parent := ""
	if in.ParentID != nil {
		parent = *in.ParentID
	}
	code, msg := http.StatusForbidden, "keine berechtigung"
	if h.ParentAllowed != nil {
		code, msg = h.ParentAllowed(r, parent)
	}
	if code != 0 {
		response.Error(w, code, msg)
		return
	}
	if parent == "" {
		in.ParentID = nil
	}
	item, lockCode, lockMsg, err := h.createLocked(r, &in, parent)
	if lockCode != 0 {
		response.Error(w, lockCode, lockMsg)
		return
	}
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 201, item)
}

// createLocked: Sperre nehmen, schreiben, Sperre freigeben – die Freigabe hängt an defer, damit sie auch
// bei einem Panic fällt. Die Antwort schreibt der Aufrufer erst danach (die Sperre gilt nur für Prüfen
// und Schreiben). code != 0: von der Sperre abgelehnt.
func (h *Handler) createLocked(r *http.Request, in *CreateInput, parent string) (item *Infrastructure, code int, msg string, err error) {
	if h.LockParent != nil {
		rel, code, msg := h.LockParent(r, parent)
		if code != 0 {
			return nil, code, msg, nil
		}
		if rel != nil {
			defer rel()
		}
	}
	item, err = h.svc.Create(r.Context(), in)
	return item, 0, "", err
}
func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	item, err := h.svc.GetByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, 404, "nicht gefunden")
		return
	}
	response.JSON(w, 200, item)
}
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	var p *string
	if v := r.URL.Query().Get("parent_id"); v != "" {
		p = &v
	}
	typ, err := filterType(r)
	if response.Refused(w, err) {
		return
	}
	items, err := h.svc.List(r.Context(), p, typ)
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, h.listFor(r, items))
}
func (h *Handler) GetTree(w http.ResponseWriter, r *http.Request) {
	tree, err := h.svc.GetTree(r.Context())
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	if h.TreeFor != nil {
		tree = h.TreeFor(r, tree)
	}
	response.JSON(w, 200, tree)
}
func (h *Handler) GetChildren(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	typ, err := filterType(r)
	if response.Refused(w, err) {
		return
	}
	items, err := h.svc.List(r.Context(), &id, typ)
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, h.listFor(r, items))
}
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	var in UpdateInput
	if err := decode(r, &in); err != nil {
		response.Error(w, 400, "ungültige eingabe")
		return
	}
	if response.Refused(w, response.Need("name", in.Name, "Bitte einen Namen angeben")) {
		return
	}
	if err := h.svc.Update(r.Context(), chi.URLParam(r, "id"), &in); err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "aktualisiert"})
}
func (h *Handler) Deactivate(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Deactivate(r.Context(), chi.URLParam(r, "id")); err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, map[string]string{"status": "deaktiviert"})
}
func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		response.Error(w, 400, "suchbegriff fehlt")
		return
	}
	items, err := h.svc.Search(r.Context(), q)
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	response.JSON(w, 200, h.listFor(r, items))
}
func (h *Handler) Stats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.svc.GetStats(r.Context())
	if err != nil {
		response.Fail(w, 500, err)
		return
	}
	if h.StatsFor != nil {
		stats = h.StatsFor(r, stats)
	}
	response.JSON(w, 200, stats)
}
