package faults

import (
	"time"

	"pdh/internal/core/assignees"
)

type Severity string
type FaultStatus string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"

	StatusDetected   FaultStatus = "detected"
	StatusAnalyzing  FaultStatus = "analyzing"
	StatusInProgress FaultStatus = "in_progress"
	StatusPending    FaultStatus = "pending" // wartet
	StatusResolved   FaultStatus = "resolved"
	StatusClosed     FaultStatus = "closed"
)

// Störung
type Fault struct {
	// Herkunft (Migration 202, Paket origin): web, easy, terminal, app, sync, alarm, system; "" = unbekannt
	Origin           string             `json:"origin,omitempty"`
	OriginLabel      string             `json:"origin_label,omitempty"`
	ID               string             `json:"id"`
	Number           int                `json:"number"` // fortlaufende Nummer (ST-0001, Migration 447)
	Title            string             `json:"title"`
	Description      string             `json:"description"`
	Symptoms         []string           `json:"symptoms"`
	Severity         Severity           `json:"severity"`
	Status           FaultStatus        `json:"status"`
	InfrastructureID *string            `json:"infrastructure_id,omitempty"`
	AssignedTo       *string            `json:"assigned_to,omitempty"`
	Assignees        []assignees.Person `json:"assignees,omitempty"` // nur beim Lesen befüllt
	ResponsibleTo    *string            `json:"responsible_to,omitempty"`
	AssignedGroupID  *string            `json:"-"` // nur beim Anlegen geschrieben (insertFault), nicht gelesen
	CreatedBy        string             `json:"created_by"`
	RecordImageID    *string            `json:"record_image_attachment_id,omitempty"`
	Resolution       *string            `json:"resolution,omitempty"`
	RootCause        *string            `json:"root_cause,omitempty"`
	DetectedAt       time.Time          `json:"detected_at"`
	DueDate          *time.Time         `json:"due_date,omitempty"`
	ResolvedAt       *time.Time         `json:"resolved_at,omitempty"`
	ArchivedAt       *time.Time         `json:"archived_at,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`

	// Kostenstelle (eigenständig, unabhängig von der Infrastruktur)
	CostCenterID     *string `json:"cost_center_id,omitempty"`
	CostCenterNumber string  `json:"cost_center_number,omitempty"`
	CostCenterName   string  `json:"cost_center_name,omitempty"`

	// Pflichtangaben beim Lösen: Maßnahmen-Verlauf + Ersatzteilverwendung
	NoPartsNeeded bool `json:"no_parts_needed,omitempty"`

	// ReporterName: externer Meldender aus dem Abgleich (Migration 228), "" = keiner.
	ReporterName string `json:"reporter_name,omitempty"`
}

// Copilot-Analyse
type CopilotAnalysis struct {
	ID             string             `json:"id"`
	FaultID        string             `json:"fault_id"`
	Summary        string             `json:"summary"`
	PossibleCauses []string           `json:"possible_causes"`
	Steps          []TroubleshootStep `json:"steps"`
	SimilarFaults  []SimilarFault     `json:"similar_faults"`
	Confidence     float64            `json:"confidence"`
	CreatedAt      time.Time          `json:"created_at"`
}

type TroubleshootStep struct {
	Order       int    `json:"order"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Command     string `json:"command,omitempty"`
	Done        bool   `json:"done"`
}

type SimilarFault struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Resolution string  `json:"resolution"`
	Similarity float64 `json:"similarity"`
}

// Wissenseintrag
type KnowledgeEntry struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Symptoms   []string  `json:"symptoms"`
	Solution   string    `json:"solution"`
	Category   string    `json:"category"`
	Tags       []string  `json:"tags"`
	CreatedBy  string    `json:"created_by"`
	UsageCount int       `json:"usage_count"`
	CreatedAt  time.Time `json:"created_at"`
}

// Eingaben
type CreateFaultInput struct {
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Symptoms         []string `json:"symptoms"`
	Severity         Severity `json:"severity"`
	InfrastructureID *string  `json:"infrastructure_id,omitempty"`
	AssignedTo       *string  `json:"assigned_to,omitempty"`
	// Assignees: alle Zuständigen (die erste ist Hauptzuständiger); ersetzt dann assigned_to.
	Assignees     []string `json:"assignees,omitempty"`
	ResponsibleTo *string  `json:"responsible_to,omitempty"`
	CostCenterID  *string  `json:"cost_center_id,omitempty"`
	// AssignedGroupID: zugewiesene Gruppe (nur intern, z. B. Abgleich mit der
	// Zuständigkeit der Kategorie, 0.82.101) – nicht aus der JSON-Schnittstelle.
	AssignedGroupID *string `json:"-"`
	// DueDate: vorab ermittelte Fälligkeit (nur intern, nicht aus der Schnittstelle).
	// Gesetzt spart sie newFault die Abfrage der Vorgabe – wichtig für Aufrufer, die
	// in CreateInTx keine weitere Pool-Verbindung brauchen dürfen.
	DueDate *time.Time `json:"-"`
	// Origin, OriginLabel: Herkunft (Paket origin). Nur intern – jeder Anlege-Weg setzt sie.
	Origin      string `json:"-"`
	OriginLabel string `json:"-"`
	// ID: vorgegebene Kennung (UUIDv7), z. B. vom Telefon der PDH-App; leer: der Server vergibt sie.
	ID *string `json:"-"`
	// ReporterName: externer Meldender (Abgleich, Migration 228). Nur intern.
	ReporterName string `json:"-"`
}

type ResolveInput struct {
	Resolution    string `json:"resolution"`
	RootCause     string `json:"root_cause"`
	NoPartsNeeded bool   `json:"no_parts_needed"`
	// Stillstandszeit in Minuten (leer/0 = kein Stillstand, höchstens 31 Tage) und optional der Grund
	// (Kennung aus den Gründen der Anlage); braucht das Recht downtime.edit an der Anlage (0.82.323).
	DowntimeMinutes  int    `json:"downtime_minutes"`
	DowntimeReasonID string `json:"downtime_reason_id"`
}
