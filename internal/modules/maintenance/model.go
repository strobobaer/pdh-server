// Package maintenance – Wartungsmodul v2.
//
// Begriffe:
//   - Wartungsplan: was wie oft an welcher Anlage gemacht wird. Intervall
//     „alle N Tage/Wochen/Monate/Jahre“, ab Durchfuehrung oder fester Rhythmus,
//     Vorlauf in Tagen. Zu jedem aktiven Plan gibt es genau einen offenen Auftrag.
//   - Checkliste (Vorlage): wiederverwendbare Liste von Punkten (Abhaken,
//     Messwert mit Soll/Min/Max, Freitext, Bilder zur Darstellung).
//   - Plan-Checkliste: eine Vorlage am Plan mit eigenem Takt (immer oder alle
//     N Tage/Wochen/Monate/Jahre). Faellige Checklisten werden bei der
//     Durchfuehrung zu einer Liste zusammengefuehrt.
//   - Wartungsauftrag: ein Termin. Seine Punkte stehen als Schritte am Auftrag
//     (Momentaufnahme) und werden im Abschluss-Assistenten abgearbeitet.
package maintenance

import "pdh/internal/core/assignees"
import "pdh/internal/core/duedate"

import "time"

type PlanType string
type Interval string
type TaskStatus string
type Priority string

const (
	PlanPreventive  PlanType = "preventive"  // Vorbeugend
	PlanInspection  PlanType = "inspection"  // Inspektion
	PlanCalibration PlanType = "calibration" // Kalibrierung
	PlanCleaning    PlanType = "cleaning"    // Reinigung

	// Interval: Altfeld interval_type (wird fuer andere Programmteile mitgeschrieben)
	IntervalDaily     Interval = "daily"
	IntervalWeekly    Interval = "weekly"
	IntervalMonthly   Interval = "monthly"
	IntervalQuarterly Interval = "quarterly"
	IntervalYearly    Interval = "yearly"

	TaskOpen       TaskStatus = "open"
	TaskInProgress TaskStatus = "in_progress"
	TaskPending    TaskStatus = "pending" // wartet (z. B. auf Teile, Leitstand „Warten“)
	TaskDone       TaskStatus = "done"
	TaskSkipped    TaskStatus = "skipped"

	PrioLow      Priority = "low"
	PrioMedium   Priority = "medium"
	PrioHigh     Priority = "high"
	PrioCritical Priority = "critical"
)

// Einheiten fuer Plan-Intervall und Checklisten-Takt.
const (
	UnitDay      = "day"
	UnitWeek     = "week"
	UnitMonth    = "month"
	UnitYear     = "year"
	RhythmAlways = "always" // Checkliste bei jedem Termin
)

// Berechnung des naechsten Termins (maintenance_plans.schedule_mode).
const (
	ScheduleFromCompletion = "completion" // ab Durchfuehrung: Abschluss + Intervall
	ScheduleFixed          = "fixed"      // fester Rhythmus: Faelligkeit + Intervall
)

// Anhang-Arten fuer Checklisten-Bilder.
const (
	RefChecklistItemImage   = "maint_check_item"   // Bild zur Darstellung an einem Vorlagen-Punkt
	RefChecklistResultImage = "maint_check_result" // Dokumentationsfoto an einem Schritt (id = Schritt-id)
)

// OpenStatuses: Auftrag ist noch zu erledigen.
var OpenStatuses = []string{string(TaskOpen), string(TaskInProgress), string(TaskPending)}

// MaintenancePlan: wiederkehrende Wartung an einer Anlage.
type MaintenancePlan struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Description      string     `json:"description,omitempty"`
	Type             PlanType   `json:"type"`
	InfrastructureID string     `json:"infrastructure_id"`
	IntervalUnit     string     `json:"interval_unit"`  // day | week | month | year
	IntervalCount    int        `json:"interval_count"` // alle N Einheiten
	ScheduleMode     string     `json:"schedule_mode"`  // completion | fixed
	LeadWorkdays     *int       `json:"lead_workdays"`  // Vorlauf des Auftrags in Arbeitstagen (nil = Vorgabe der Wartungsregeln)
	YearPlanAt       *time.Time `json:"year_plan_at,omitempty"`
	VisitCount       int        `json:"visit_count"`   // geplante Termine (Zustand „geplant“)
	EstimatedMin     int        `json:"estimated_min"` // geplante Dauer
	Priority         Priority   `json:"priority"`
	AssignedTo       *string    `json:"assigned_to,omitempty"` // Hauptperson
	ResponsibleTo    *string    `json:"responsible_to,omitempty"`
	AssignedGroupID  *string    `json:"assigned_group_id,omitempty"`
	CostCenterID     *string    `json:"cost_center_id,omitempty"`
	Active           bool       `json:"active"`
	LastExecutedAt   *time.Time `json:"last_executed_at,omitempty"`
	NextDueAt        time.Time  `json:"next_due_at"`
	CreatedBy        string     `json:"created_by"`
	CreatedAt        time.Time  `json:"created_at"`
	IsRound          bool       `json:"is_round"` // Kontrollrundgang: Stationen = Checklisten mit eigener Anlage

	// Zählerbasiert (leer = nach Zeit): Zähler-Feld der Anlage, „every“ (alle N) oder „reach“ (ab Wert N).
	CounterFieldID string   `json:"counter_field_id,omitempty"`
	CounterMode    string   `json:"counter_mode,omitempty"`
	CounterEvery   *float64 `json:"counter_every,omitempty"`
	CounterBase    *float64 `json:"counter_base,omitempty"` // Ausgangswert, wird beim Erledigen fortgeschrieben
	CounterName    string   `json:"counter_name,omitempty"`
	CounterUnit    string   `json:"counter_unit,omitempty"`
	CounterNow     *float64 `json:"counter_now,omitempty"` // letzter Stand

	// Altfelder (fuer andere Programmteile weiter gefuellt)
	Interval     Interval `json:"interval"`
	IntervalDays int      `json:"interval_days"`

	// Joined
	InfraName        string `json:"infra_name,omitempty"`
	AssigneeName     string `json:"assignee_name,omitempty"`
	ResponsibleName  string `json:"responsible_name,omitempty"`
	GroupName        string `json:"group_name,omitempty"`
	CostCenterNumber string `json:"cost_center_number,omitempty"`
	CostCenterName   string `json:"cost_center_name,omitempty"`
	OpenTaskID       string `json:"open_task_id,omitempty"`
	AssigneeMore     int    `json:"assignee_more,omitempty"` // weitere Zuständige neben der Hauptperson
	// Assignees: Vorgabe für die Aufträge, Hauptperson zuerst (nur GetPlan).
	Assignees  []assignees.Person `json:"assignees,omitempty"`
	Checklists []*PlanChecklist   `json:"checklists,omitempty"`
}

// MaintenanceTask: ein Wartungstermin (mit oder ohne Plan).
type MaintenanceTask struct {
	ID               string     `json:"id"`
	Number           int        `json:"number"` // fortlaufende Nummer (WA-0001, Migration 447)
	PlanID           *string    `json:"plan_id,omitempty"`
	Title            string     `json:"title"`
	Description      string     `json:"description,omitempty"`
	Type             PlanType   `json:"type"`
	InfrastructureID string     `json:"infrastructure_id"`
	Priority         Priority   `json:"priority"`
	Status           TaskStatus `json:"status"`
	AssignedTo       *string    `json:"assigned_to,omitempty"`
	ResponsibleTo    *string    `json:"responsible_to,omitempty"`
	AssignedGroupID  *string    `json:"assigned_group_id,omitempty"`
	DueDate          time.Time  `json:"due_date"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	DurationMin      *int       `json:"duration_min,omitempty"`
	Notes            string     `json:"notes,omitempty"`
	CreatedBy        string     `json:"created_by"`
	CreatedAt        time.Time  `json:"created_at"`
	CostCenterID     *string    `json:"cost_center_id,omitempty"`
	PlannedFor       *time.Time `json:"planned_for,omitempty"`   // gerechneter Tag (nil = Fälligkeit)
	UpcomingFrom     *time.Time `json:"upcoming_from,omitempty"` // „anstehend ab“ (nil = ab Fälligkeit)
	DueManual        bool       `json:"due_manual"`              // Fälligkeit von Hand geändert
	StaffManual      bool       `json:"staff_manual"`            // Person/Gruppe von Hand geändert

	// Assignees: alle Zuständigen, Hauptperson zuerst (gelesen von GetTaskByID; beim Anlegen
	// steht in assigneeIDs, wer mehr als die Hauptperson bekommen soll).
	Assignees    []assignees.Person `json:"assignees,omitempty"`
	AssigneeMore int                `json:"assignee_more,omitempty"`
	assigneeIDs  []string

	// Joined
	InfraName        string             `json:"infra_name,omitempty"`
	AssigneeName     string             `json:"assignee_name,omitempty"`
	ResponsibleName  string             `json:"responsible_name,omitempty"`
	GroupName        string             `json:"group_name,omitempty"`
	PlanName         string             `json:"plan_name,omitempty"`
	CostCenterNumber string             `json:"cost_center_number,omitempty"`
	CostCenterName   string             `json:"cost_center_name,omitempty"`
	due              duedate.HandResult // beim Anlegen: Handeingabe, wird mit gespeichert
}

// IsOpen: noch zu erledigen (offen, in Arbeit oder wartet).
func (t *MaintenanceTask) IsOpen() bool {
	return t.Status == TaskOpen || t.Status == TaskInProgress || t.Status == TaskPending
}

// ChecklistImage: Bild an einem Vorlagen-Punkt bzw. Schritt.
type ChecklistImage struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Filename string `json:"filename"`
}

// ChecklistTemplate: wiederverwendbare Checkliste.
type ChecklistTemplate struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Description string                   `json:"description"`
	Active      bool                     `json:"active"`
	CreatedAt   time.Time                `json:"created_at"`
	ItemCount   int                      `json:"item_count"`
	PlanCount   int                      `json:"plan_count"`
	Items       []*ChecklistTemplateItem `json:"items,omitempty"`
}

// ChecklistTemplateItem: ein Punkt einer Checkliste.
type ChecklistTemplateItem struct {
	ID          string           `json:"id"`
	TemplateID  string           `json:"template_id"`
	Label       string           `json:"label"`
	Description string           `json:"description"`
	ItemType    string           `json:"item_type"` // checkbox | number | text
	Required    bool             `json:"required"`
	SortOrder   int              `json:"sort_order"`
	Unit        string           `json:"unit"`
	TargetValue *float64         `json:"target_value"`
	MinValue    *float64         `json:"min_value"`
	MaxValue    *float64         `json:"max_value"`
	Images      []ChecklistImage `json:"images"`
	ServiceID   string           `json:"service_id,omitempty"` // verlinkter Dienst (Bereich Dienste)
	GroupPath   string           `json:"group_path,omitempty"` // Gruppe im Baum, Ebenen mit " / "
	// MeasureFieldID: der Punkt fragt diese Messgröße der Anlage ab („Wert in den Anlagenstamm“).
	MeasureFieldID string `json:"measure_field_id,omitempty"`
}

// PlanChecklist: Checkliste am Plan mit eigenem Takt.
type PlanChecklist struct {
	ID           string     `json:"id"`
	PlanID       string     `json:"plan_id"`
	TemplateID   string     `json:"template_id"`
	TemplateName string     `json:"template_name"`
	SortOrder    int        `json:"sort_order"`
	RhythmUnit   string     `json:"rhythm_unit"` // always | day | week | month | year
	RhythmCount  int        `json:"rhythm_count"`
	LastDoneAt   *time.Time `json:"last_done_at,omitempty"`
	NextFrom     *time.Time `json:"next_from,omitempty"` // ab wann wieder faellig (nil = immer)
	ItemCount    int        `json:"item_count"`
	// Station eines Rundgangs (leer = Anlage des Plans)
	InfrastructureID string `json:"infrastructure_id,omitempty"`
	InfraName        string `json:"infra_name,omitempty"`
}

// TaskStep: ein Punkt am Auftrag (Momentaufnahme aus der Checkliste) samt Ergebnis.
type TaskStep struct {
	// Anlagenwert (leer = gewöhnlicher Punkt): Feld, Anlage, Art, Auswahl, Vorwert.
	MeasureFieldID string     `json:"measure_field_id,omitempty"`
	MeasureInfraID string     `json:"measure_infra_id,omitempty"`
	MeasureKind    string     `json:"measure_kind,omitempty"`
	Options        []string   `json:"options,omitempty"`
	PrevValue      string     `json:"prev_value,omitempty"`
	PrevAt         *time.Time `json:"prev_at,omitempty"`
	PrevBy         string     `json:"prev_by,omitempty"`
	// Plausibilität des gespeicherten Werts (Plausibilitätsprüfung am Messwert): rot mit Text; Unchecked = nicht prüfbar.
	Implausible     bool             `json:"implausible,omitempty"`
	PlausUnchecked  bool             `json:"plaus_unchecked,omitempty"`
	PlausText       string           `json:"plaus_text,omitempty"`
	ReadingID       string           `json:"-"` // eben gespeicherter Verlaufseintrag
	Unchanged       bool             `json:"-"` // Antwort auf das Speichern: derselbe Wert stand schon da, nichts geschrieben
	ID              string           `json:"id"`
	TaskID          string           `json:"task_id"`
	PlanChecklistID string           `json:"plan_checklist_id,omitempty"`
	TemplateID      string           `json:"template_id,omitempty"`
	TemplateItemID  string           `json:"template_item_id,omitempty"`
	ServiceID       string           `json:"service_id,omitempty"` // Dienst-Verweis des Vorlagen-Punkts
	GroupPath       string           `json:"group_path,omitempty"` // Gruppe des Vorlagen-Punkts
	ChecklistName   string           `json:"checklist_name"`
	StationInfraID  string           `json:"station_infra_id,omitempty"` // Rundgang: Anlage der Station
	StationName     string           `json:"station_name,omitempty"`
	SortOrder       int              `json:"sort_order"`
	Label           string           `json:"label"`
	Description     string           `json:"description"`
	ItemType        string           `json:"item_type"`
	Required        bool             `json:"required"`
	Unit            string           `json:"unit"`
	TargetValue     *float64         `json:"target_value"`
	MinValue        *float64         `json:"min_value"`
	MaxValue        *float64         `json:"max_value"`
	Value           string           `json:"value"`
	Done            bool             `json:"done"`
	InRange         *bool            `json:"in_range"`
	CheckedAt       *time.Time       `json:"checked_at,omitempty"`
	CheckedBy       string           `json:"checked_by,omitempty"` // Name
	Version         int              `json:"version"`              // Stand des Werts: jeder andere Wert zählt hoch, Fotos nicht (StepConflict)
	UpdatedBy       string           `json:"updated_by,omitempty"` // Name der Person, die zuletzt gespeichert hat (auch Zurücksetzen)
	RefImages       []ChecklistImage `json:"ref_images"`
	DocImages       []ChecklistImage `json:"doc_images"`
}

// GroupName: Ueberschrift im Ablauf und Protokoll – bei Rundgaengen „Station · Checkliste“.
func (s *TaskStep) GroupName() string {
	if s.StationName != "" {
		return s.StationName + " · " + s.ChecklistName
	}
	return s.ChecklistName
}

// Filled: Schritt ist erfasst (abgehakt bzw. Wert eingetragen).
func (s *TaskStep) Filled() bool {
	if s.ItemType == "checkbox" {
		return s.Done
	}
	return s.Value != ""
}

// TaskAction: durchgefuehrte Massnahme (Verlauf).
type TaskAction struct {
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	Description   string    `json:"description"`
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// PendingPart: vorgemerktes/reserviertes Ersatzteil (Buchung beim Abschluss).
type PendingPart struct {
	ID            string    `json:"id"`
	TaskID        string    `json:"task_id"`
	PartID        string    `json:"part_id"`
	PartName      string    `json:"part_name"`
	PartNumber    string    `json:"part_number"`
	StorageNodeID string    `json:"storage_node_id"`
	StorageName   string    `json:"storage_name"`
	Qty           float64   `json:"qty"`
	Reserved      bool      `json:"reserved"` // bereits vom Lager abgebucht
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name"`
	CreatedAt     time.Time `json:"created_at"`
}

type AddPendingPartInput struct {
	PartID        string  `json:"part_id"`
	StorageNodeID string  `json:"storage_node_id"`
	Qty           float64 `json:"qty"`
}

// PartUsage: tatsaechlich fuer den Auftrag gebuchtes Ersatzteil.
type PartUsage struct {
	ID            string    `json:"id"`
	PartID        string    `json:"part_id"`
	PartName      string    `json:"part_name"`
	PartNumber    string    `json:"part_number"`
	Qty           float64   `json:"qty"`
	CreatedBy     string    `json:"created_by"`
	CreatedByName string    `json:"created_by_name"`
	CreatedAt     time.Time `json:"created_at"`
}

// ── Eingaben ─────────────────────────────────────────────────

// PlanInput: Plan anlegen oder aendern (alle Felder; nil = keine Person/Gruppe).
type PlanInput struct {
	Name             string               `json:"name"`
	Description      string               `json:"description"`
	Type             PlanType             `json:"type"`
	InfrastructureID string               `json:"infrastructure_id"`
	IntervalUnit     string               `json:"interval_unit"`
	IntervalCount    int                  `json:"interval_count"`
	ScheduleMode     string               `json:"schedule_mode"`
	LeadDays         int                  `json:"lead_days,omitempty"` // Altform (Kalendertage), wird umgerechnet
	LeadWorkdays     *int                 `json:"lead_workdays"`       // Arbeitstage, nil = Vorgabe
	EstimatedMin     int                  `json:"estimated_min"`
	Priority         Priority             `json:"priority"`
	AssignedTo       *string              `json:"assigned_to,omitempty"`
	Assignees        assignees.IDs        `json:"assignees,omitempty"` // alle, Hauptperson zuerst; fehlt = nur assigned_to gilt
	ResponsibleTo    *string              `json:"responsible_to,omitempty"`
	AssignedGroupID  *string              `json:"assigned_group_id,omitempty"`
	CostCenterID     *string              `json:"cost_center_id,omitempty"`
	NextDueAt        string               `json:"next_due_at"` // JJJJ-MM-TT
	Checklists       []PlanChecklistInput `json:"checklists"`
	IsRound          bool                 `json:"is_round"`
	// MeasureFields: Messwerte der Anlage, die dieser Plan abfragt (nil = unverändert), nur Pläne einer Anlage.
	MeasureFields  *[]string `json:"measure_fields,omitempty"`
	CounterFieldID string    `json:"counter_field_id,omitempty"` // zählerbasiert statt nach Zeit
	CounterMode    string    `json:"counter_mode,omitempty"`
	CounterEvery   *float64  `json:"counter_every,omitempty"`
	CounterBase    *float64  `json:"counter_base,omitempty"` // leer = jetziger Stand
	// Altform der API: interval (daily…yearly) statt Einheit/Anzahl
	Interval   Interval `json:"interval,omitempty"`
	FirstDueAt string   `json:"first_due_at,omitempty"`
	// Inactive: neuer Plan ausgeschaltet anlegen (KI-Zugang „Einrichten“; nie aus der API).
	Inactive bool               `json:"-"`
	due      duedate.HandResult // Merker des von Hand gesetzten nächsten Termins (CheckPlanDue)
	dueBy    string
	// taskChanges: Zuständige offener Aufträge, die der Planänderung gefolgt sind (Hinweise nach dem Commit)
	taskChanges map[string]assignees.Change
}

// PlanChecklistInput: Vorlage am Plan mit Takt.
type PlanChecklistInput struct {
	TemplateID  string `json:"template_id"`
	RhythmUnit  string `json:"rhythm_unit"`
	RhythmCount int    `json:"rhythm_count"`
	// Station eines Rundgangs
	InfrastructureID string `json:"infrastructure_id,omitempty"`
}

// CreatePlanInput: Name der bisherigen API (gleiche Felder).
type CreatePlanInput = PlanInput

type CreateTaskInput struct {
	PlanID           *string  `json:"plan_id,omitempty"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Type             PlanType `json:"type"`
	InfrastructureID string   `json:"infrastructure_id"`
	Priority         Priority `json:"priority"`
	AssignedTo       *string  `json:"assigned_to,omitempty"`
	// Assignees: alle Zuständigen, Hauptperson zuerst; fehlt = nur assigned_to
	Assignees    assignees.IDs `json:"assignees,omitempty"`
	DueDate      string        `json:"due_date"`
	CostCenterID *string       `json:"cost_center_id,omitempty"`
	TemplateIDs  []string      `json:"template_ids,omitempty"` // Checklisten fuer Auftraege ohne Plan
	// ConfirmDue: die von Hand gesetzte Fälligkeit darf auf einem freien Tag liegen.
	ConfirmDue bool `json:"confirm_due,omitempty"`
	// due: Ergebnis der Handeingabe-Prüfung (CheckDue).
	due duedate.HandResult
}

type CompleteTaskInput struct {
	Notes         string `json:"notes"`
	DurationMin   int    `json:"duration_min"`
	NoPartsNeeded bool   `json:"no_parts_needed"`
	// Auftrag aus einer Prüfpflicht: Ergebnis ("ok" oder "defects", Pflicht) und Notiz zum Nachweis
	CheckResult string `json:"check_result"`
	CheckNote   string `json:"check_note"`
	// RefuseOthers: nicht abschließen, solange jemand anderes einen offenen Abschnitt hat (ErrOthersWorking) – geprüft
	// unter der Sperre des Auftrags
	RefuseOthers bool `json:"-"`
	// Action: Maßnahme der abschließenden Person, in derselben Transaktion wie der Abschluss; leer = keine. Wird er
	// abgelehnt, steht auch sie nicht da.
	Action string `json:"-"`
}

type UpdateTaskInput struct {
	Title            string             `json:"title"`
	Description      string             `json:"description"`
	InfrastructureID string             `json:"infrastructure_id"`
	Priority         Priority           `json:"priority"`
	DueDate          string             `json:"due_date"`
	Notes            string             `json:"notes"`
	CostCenterID     *string            `json:"cost_center_id,omitempty"`
	due              duedate.HandResult // Merker der Handeingabe (SetDue)
	dueBy            string
}

// ChecklistItemInput: Punkt einer Vorlage anlegen/aendern.
type ChecklistItemInput struct {
	Label       string   `json:"label"`
	Description string   `json:"description"`
	ItemType    string   `json:"item_type"`
	Required    bool     `json:"required"`
	SortOrder   int      `json:"sort_order"`
	Unit        string   `json:"unit"`
	TargetValue *float64 `json:"target_value"`
	MinValue    *float64 `json:"min_value"`
	MaxValue    *float64 `json:"max_value"`
	ServiceID   string   `json:"service_id"` // leer = kein Dienst
	GroupPath   *string  `json:"group_path"` // nicht mitgeschickt = Gruppe bleibt
	// MeasureFieldID: Feld der Anlage, das der Punkt abfragt (nicht mitgeschickt = bleibt, leer = keines).
	MeasureFieldID *string `json:"measure_field_id"`
}
