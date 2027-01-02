package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"pdh/internal/core/assignees"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"

	"pdh"
	"pdh/internal/core/infrastructure"
	"pdh/internal/core/mqttbroker"
	"pdh/internal/core/mqttimport"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/core/rbac"
	"pdh/internal/core/recmove"
	"pdh/internal/core/scheduler"
	"pdh/internal/core/shifts"
	"pdh/internal/core/sshnode"
	"pdh/internal/core/storage"
	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/datanet"
	"pdh/internal/devicesig"
	"pdh/internal/modules/calc"
	"pdh/internal/modules/checklists"
	"pdh/internal/modules/energie"
	"pdh/internal/modules/extsync"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/it"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/protocol"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
	"pdh/internal/schoner"
	"pdh/pkg/config"
	"pdh/pkg/database"
	"pdh/pkg/response"
)

// ── Template-Daten ───────────────────────────────────────────

type BaseData struct {
	ErrField      string                 // Name des beanstandeten Felds nach einer Ablehnung (form_error.go)
	Back          string                 // geprüfte Rücksprung-Adresse (?back=, feed_columns.go); "" = keine
	navCan        func(perm string) bool // Rechteprüfung für die Navigation (nav.go); nil = alles zeigen
	navSees       func(kind string) bool // Vorgangsart sichtbar ohne Recht (beteiligt, view_menu.go)
	devicesAdmin  bool                   // devices.admin überall (Menü Geräteidentitäten; die Seite verlangt es ebenso)
	attachCleanup bool                   // Menü „Anhänge aufräumen“ (attachments_cleanup.go)
	vaultOn       bool                   // Menü „Kennwörter“ (vault_people_web.go): der Tresor ist eingeschaltet
	directorySync bool                   // system.directory_sync überall (Menü „Abgleich mit domainctl“)
	slidesAll     bool                   // forms.slides überall (Menü Infobildschirm)
	labelDesign   bool                   // forms.labels überall (Menü
	fillOn        bool                   // Ausfüllformulare eingeschaltet (forms.fill.enabled) – nur für Menü und Seite
	quickOwn      map[string][]string    // eigene Schnellstart-Auswahl je Bereich (quickstart.go)
	quickFirm     map[string][]string    // Schnellstart-Vorgabe der Firma je Bereich
	reqPath       string                 // aufgerufene Adresse (Seitenvorlage der Detail-, Aktions- und Druckseiten)
	infraInto     string                 // Seite Infrastruktur: wohin „Einfügen“ ohne markierten Knoten darf (stdEdit.Into, infra_std_rights.go)
	coreSec       map[string]bool        // Abschnitte der Core-Einstellungen (coreSectionsFor); CoreSection fragt ab
	reqQuery      url.Values             // Abfrage der Adresse (z. B. gewählte Vorlage auf „Seitenaufbau“)
	Title         string
	Page          string
	ContextTitle  string
	UserName      string
	UserFirstName string
	UserLastName  string
	FaultID       string
	CopilotRef    string // "fault:<id>" / "ticket:<id>": Seitenleiste lädt Copilot-Vorschläge (copilot_suggest.go)
	CopilotConn   string // "import:<id>" / "export:<id>": Copilot kennt die Verbindung der Seite (copilot_mapping.go); "energy": Messstellen (energy_copilot.go)
	CopilotHint   string // Beispiel für diese Seite in der Copilot-Seitenleiste (Messstellen), schon übersetzt
	CopilotNoWeb  bool   // Seite ohne den Haken „Im Internet nach einer Vorlage suchen“ (Berechnete Werte)
	UserAvatar    string // eigenes Profilbild (avatar.go), "" = Symbol
	// UserKey: Kürzel der Person für Ablagen im Browser (Liste „Geöffnet“), nicht
	// umkehrbar – getrennt je Person an gemeinsam genutzten Rechnern.
	UserKey string
	// RecArchived: der gezeigte Vorgang ist archiviert – die Detailseite zeigt den Sperrtext
	// und nur lesbare Felder (archive_guard.go, Vorlage „rec-archived“).
	RecArchived bool
	// RecReopen: Adresse des Fensters „Aus dem Archiv zurückholen“ (record_reopen.go),
	// nur wenn der Vorgang archiviert ist und die Person ihn zurückholen darf.
	RecReopen string
	// RecOpenAgain: Adresse für „Wieder öffnen“ (record_open_again.go), nur an erledigten, nicht
	// archivierten Störungen und Aufgaben, die die Person bearbeiten darf.
	RecOpenAgain string
	// Material: was die Person am gezeigten Vorgang mit Material tun darf (record_material.go)
	Material materialView

	// Auto-Logout / Systemnutzer-Override (siehe base.gohtml Script-Block)
	CanChangePassword      bool         // Benutzermenü: Knopf „Passwort ändern“ (nur Konten mit lokalem Passwort)
	CanUseMessenger        bool         // Benutzermenü: „Meine Kanäle“ (messenger.use, messenger_pages.go)
	CanEnrollCard          bool         // Benutzermenü: „Meine Karten“ (nur am Terminal, an dem das Anlernen erlaubt ist, user_cards.go)
	IsSystemUser           bool         // Session bleibt dauerhaft eingeloggt, kein Inaktivitäts-Timer
	IsOverrideSession      bool         // aktuell per Override auf einem Systemnutzer angemeldet
	IsBoardVisit           bool         // Kurzsitzung per Karte aus dem Leitstand (endet nach der Override-Zeit)
	IdleTimeoutMinutes     int          // globale Auto-Logout-Zeit (Minuten)
	Saver                  saverBoot    // Bildschirmschoner: Eintrag "saver" in pdh-boot (screensaver_settings.go)
	Sound                  soundBoot    // Klänge: Eintrag "sound" in pdh-boot (sounds.go)
	SoundWelcomeOwn        string       // eigene Wahl Willkommensklang: login | day | off (Mein Konto)
	SoundFaultOwn          string       // eigene Wahl Störungsklang: off | all | maint (Mein Konto)
	OverrideTimeoutMinutes int          // Zeit bis zur automatischen Rückkehr zum Systemnutzer
	IsAdmin                bool         // Auto-Logout wartet, solange code-server/n8n/pgAdmin offen sind
	CanManageUsers         bool         // Benutzerverwaltung anzeigen
	CanManageRoles         bool         // Nav-Link "Rollen & Berechtigungen" anzeigen
	CanCoreSettings        bool         // mindestens ein Abschnitt der Core-Einstellungen (coreSectionsFor)
	CanManageLeitstand     bool         // Nav-Link "Leitstände" (leitstand_boards.go)
	CanImport              bool         // Nav-Link "Import" anzeigen
	CanSync                bool         // Nav-Link "Abgleich" anzeigen (sync.view)
	CanServices            bool         // Bereich „Dienste“ (services.view, services.go)
	HasServices            bool         // mindestens ein Dienst für die Rolle eingetragen
	ServiceList            []uiService  // die Dienste, die die Person sieht (Bänder im Bereich Dienste)
	CanServicesAdmin       bool         // Dienste verwalten (services.admin)
	CanHostTerminal        bool         // Terminal zum Linux-Host (services.terminal überall, host_terminal.go)
	CanDataNet             bool         // Nav-Link "Datennetz" anzeigen (datanet.view)
	CanLogs                bool         // Server-Protokoll ansehen (canViewLogs): „Protokolle“ im Menüband führt dorthin
	SaverChoice            bool         // Benutzermenü: Bildschirmschoner für sich umstellen (screensaver_choice.go)
	SaverOwnOn             bool         // für diese Person eingeschaltet (eigene Wahl, sonst Vorgabe der Firma)
	CanDirectoryEdit       bool         // „+“ am Hersteller-/Lieferanten-Auswahlfeld (directory.edit, directory_picker.gohtml)
	CanExport              bool         // Nav-Link "Export" anzeigen
	CanChat                bool         // Chat-Navigation, Ungelesen-Zaehler und "Im Chat teilen"
	CanBackup              bool         // Nav-Link "Datensicherung"
	CanPrinters            bool         // Nav-Link "Drucker" (printers.manage)
	CanKioskTerminals      bool         // Nav-Link "Kiosk-Terminals" (hmi.manage)
	CanAppUse              bool         // app.use
	AppView                bool         // App-Ansicht unter der Adresse der Web-App (app_view.go)
	CanAppDesktop          bool         // dort: darf ins volle PDH wechseln (app.desktop)
	KnownLogin             string       // Anmeldename für die Benutzerliste dieses Geräts (pdh-users.js); "" = Gerät merkt sich niemanden
	AppSelfSetup           bool         // Telefon per QR-Code selbst einrichten (app_setup_code.go)
	AppStoreSet            bool         // die App lässt sich installieren: Store-Adresse oder APK auf dem Server (nur bei CanAppUse gefüllt)
	CanPrint               bool         // direkt auf eingerichtete Drucker drucken (printers.use)
	CanCleanup             bool         // Nav-Link "Bereinigung"
	CanServerConfig        bool         // Nav-Link "Server-Einstellungen" (nur Admins)
	Brand                  Branding     // Name und Logos (Erscheinungsbild)
	CompanyPrint           companyPrint // Firma im Druckkopf (Firmenstammdaten)
	CanEditInfra           bool         // Infrastruktur anlegen/bearbeiten (infrastructure.edit)
	CanViewInfra           bool         // Infrastruktur ansehen: Nav-Link, Stammkarte (infrastructure.view)
	CanProcurement         bool         // Beschaffung & Einkauf (procurement.view)
	CanPlanner             bool         // Planer: Schichten, Urlaub, Wartung (shifts.view)
	CanVPN                 bool         // VPN ins Maschinennetz (vpn.use / vpn.manage)
	CanMS                  bool         // Managementsysteme (ms.view)
	DocBand                []ribbonItem // Tasten der Dokumentseite (documents.go: Dokument löschen), nur dort gesetzt
	MailinAdmin            bool         // E-Mail-Eingang einrichten (mailin.admin überall), nur auf deren Seite gesetzt
	LegalEditAll           bool         // Rechtsquellen ändern (legal.edit überall), nur auf deren Seite gesetzt
	CanInfraObligations    bool         // Prüfpflichten pflegen/erledigen (infrastructure.obligations)
	CanTrainings           bool         // Schulungen & Qualifikationen verwalten (trainings.manage)
	CanCostCenters         bool         // Core → Kostenstellen (costcenters.manage, costcenters_web.go)
	CanStatistics          bool         // Statistik mit Grafana-Dashboards (statistics.view, grafana.go)
	CanEnergy              bool         // Energiedaten: Messstellen (energy.view / energy.edit, energy_meters.go)
	CanESPPDH              bool         // Import → ESPPDH: Navigation und Verweis auf der Import-Seite (esppdh.view / esppdh.edit, esppdh.go)
	IsBroker               bool         // Broker fuer mind. eine Vorgangsart: Nav-Link "Zuweisung"
	TerminalInfraID        string       // Standort des Terminals: Infra-Picker klappt bis hierhin auf
	TestTerminal           string       // Testansicht eines Terminals: dessen Name (Hinweisleiste), sonst leer
	Look                   Appearance   // Farbschema, Schrift und Groesse dieses Benutzers
	FeedRowsOwn            int          // eigene Zeilenzahl im Lesebereich (0 = wie die Firma)
	PinDefault             []string     // eigener Standard der Kombinationsansicht (Reiternamen, nav_areas.go)
	RibbonText             bool         // Menüband mit Text unter den Symbolen (ribbon_text.go)
	CanStartChoice         bool         // Mein Konto: Startseite und Rücksprung selbst wählen (profile.start_choice, start_page.go)
	StartOwn, IdleOwn      string       // eigene Wahl ("" = wie die Abteilung)
	IdleTarget             string       // Rücksprung nach Leerlauf: Adresse, "" = automatische Abmeldung wie bisher (pdh-boot idleTarget)
	IdleJumpMinutes        int          // Wartezeit bis zum Rücksprung (Minuten, pdh-boot idleJumpMinutes)
	Lang                   string       // Sprache der Oberflaeche (i18n.go)
	LiveTranslate          string       // Zielsprache der Live-Uebersetzung, "" = aus (live_translate.go)
	LiveTranslateOn        bool         // im Benutzerstamm eingeschaltet (auch ohne Dienst)
	PushEnabled            bool         // Push-Benachrichtigungen an (push.go): Alarm-Vollbild in der App
	LiveTranslateAvail     bool         // Uebersetzungsdienst eingerichtet
	Nav                    []navGroup   // linke Navigation (nav.go)

	Mirror *MirrorBanner // Band „Spiegel – nur lesen“, nil außerhalb des Spiegels (mirror.go)
	// Neuer Rahmen (ui_frame.go): eigene Wahl ('' wie Firma, classic, new) und Ergebnis
	UIFrame  string
	NewFrame bool
	// TwoFactorHint: eben angemeldet, ohne zweiten Faktor (nur neuer Rahmen)
	TwoFactorHint bool
	// QRPhone: installierte Webseite auf einem verknüpften Handy – „Am PC anmelden“ im Benutzermenü (qr_login_phone.go)
	QRPhone bool
	Rail     areaView     // Bereiche, Reiter, Favoriten – nur im neuen Rahmen gefüllt (nav_areas.go)
	Ribbon   []ribbonTab  // Menüband – nur im neuen Rahmen (ribbon.go)
	Proto    *protoFrame  // Protokoll-Seiten: Stand für das Menüband (protocol_pages.go)
	StdBar   []ribbonItem // Standardtasten als Leiste im Formular bis 1180 px (ribbon_std.go, form_bar.gohtml)
	// Vorgangsseiten (Störungen, Tickets, Aufgaben, Wartung, Rüstzeiten): Baum links und
	// Menüband-Daten – nur im neuen Rahmen, sonst nil (work_frame.go, work_tree.go)
	Work *workFrame
	// Lagerseiten (Ersatzteile, Lagerorte, Lagerbewegungen): Baum links und Menüband-Daten –
	// nur im neuen Rahmen, sonst nil (stock_frame.go)
	Stock *stockFrame
	// Messmittel-Seiten (gauges_tree.go): Baum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	Gauge *gaugeFrame
	// Infrastrukturseiten (infra_tree.go): Anlagenbaum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	InfraFrame *infraFrame
	// Taste „Status“ im Menüband für Stammdaten (record_status_ribbon.go) – nur im neuen Rahmen, sonst nil
	RecState *recStateRibbon
	// Messstellen und Schnellübersicht (plant_tree.go): Baum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	Plant *plantFrame
	// Labor-Seiten (lab_tree.go): Baum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	Lab *labFrame
	// KVP-Seiten (kvp_tree.go): Baum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	KVP *kvpFrame
	// Stillstände (downtime_tree.go): Baum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	Downtime *downtimeFrame
	// Projektseiten (projects_tree.go): Baum links und Menüband-Daten – nur im neuen Rahmen, sonst nil
	PrjFrame *projectFrame
	// Einstellungsseiten (Core- und Server-Einstellungen): Baum links – nur im neuen Rahmen,
	// sonst nil (settings_types.go)
	Settings *settingsFrame
	// Personenseiten (Benutzer, Abteilungen & Gruppen, Organigramm, Rollen & Rechte): Baum links – nur
	// im neuen Rahmen, sonst nil (people_tree.go, roles_tree.go)
	People *peopleFrame
	// Zählliste einer Inventur: was die Person gerade darf – Menüband (stock_stocktake.go)
	Stocktake *stocktakeBand
	// StocktakeReadOnly: Übersicht der Inventuren nur zur Einsicht (ohne inventory.book)
	StocktakeReadOnly bool
	// StornoField: die Seite Lagerbewegungen zeigt das Formular „Stornieren“ (Taste im Menüband)
	StornoField bool
	// AuditAll: inventory.audit überall – nur dann steht „Lagerbuch prüfen“ im Menü
	AuditAll bool
	// Hinweis auf die Seitenvorlage, nur für system.ui_defaults (page_templates.go)
	TemplateTip string
	// Fußzeile des neuen Rahmens: angemeldet / aktive Benutzer (presence.go)
	UsersOnline, UsersTotal int
	TimeRunning             *timeRunning  // laufende Zeit – Taste „Zeit stoppen“ (page_actions.go)
	LeitstandID             string        // angezeigter Leitstand auf /leitstand (leitstand_frame.go)
	Leit                    leitBand      // Band „Leitstand“: Raster bearbeiten, Firmenvorgabe (leitstand_raster.go)
	Overview                *overviewBand // Übersicht eines Bereichs (area_overview.go)
	PlanTree                *treeView     // Baum der Personen/Teams (Zeitbuchungen, Anwesenheit; plan_tree.go)
	AreaFrame               *areaFrame    // übrige Bereiche (Paket 5b): Baum und Menüband, nur neuer Rahmen (area_frame.go)
	// Rastermodus der Seiten mit Baum (raster_layout.go): liest die Anordnung erst bei Bedarf
	raster *rasterSlot

	// Bereichsrechte (area_rights.go): ausgeblendete Bereiche und die Menüeinträge, die nur dort stehen
	areaOff, navOff map[string]bool

	// TailnetSetup: Taste „Tailnet-Zugang einrichten“ im Menüband der Seite Tailnet (nil = keine; "" = drückbar, sonst der Grund)
	TailnetSetup *string
}

// Language: Sprache fuer die Template-Funktion t (siehe bindLang).
func (b BaseData) Language() string { return b.Lang }

// SideTree: der Baum links im neuen Rahmen (frame.gohtml) – der Vorgänge, sonst der
// des Lagers, sonst nil. Auf dem Wert definiert, damit ihn jede Seite hat, die
// BaseData einbettet.
func (b BaseData) SideTree() *treeView {
	if b.Work != nil && b.Work.Tree != nil {
		return b.Work.Tree
	}
	if b.Stock != nil && b.Stock.Tree != nil {
		return b.Stock.Tree
	}
	if b.Gauge != nil && b.Gauge.Tree != nil {
		return b.Gauge.Tree
	}
	if b.Lab != nil && b.Lab.Tree != nil {
		return b.Lab.Tree
	}
	if b.KVP != nil && b.KVP.Tree != nil {
		return b.KVP.Tree
	}
	if b.Downtime != nil && b.Downtime.Tree != nil {
		return b.Downtime.Tree
	}
	if b.PrjFrame != nil && b.PrjFrame.Tree != nil {
		return b.PrjFrame.Tree
	}
	if b.InfraFrame != nil && b.InfraFrame.Tree != nil {
		return b.InfraFrame.Tree
	}
	if b.Plant != nil && b.Plant.Tree != nil {
		return b.Plant.Tree
	}
	if b.Settings != nil && b.Settings.Tree != nil {
		return b.Settings.Tree
	}
	if b.People != nil && b.People.Tree != nil {
		return b.People.Tree
	}
	if b.AreaFrame != nil && b.AreaFrame.Tree != nil {
		return b.AreaFrame.Tree
	}
	return b.PlanTree
}

type DashboardData struct {
	BaseData
	Greeting      string
	DateStr       string
	CompanyLine   string                // Firma und Ort aus den Firmenstammdaten ("" = keine eingetragen)
	OpenTickets   []TicketView          // rechte Seitenleiste
	GanttItems    []GanttItem           // Widgets Tabelle und Zeitstrahl
	Widgets       []DashboardWidgetView // persoenliche Widgets (dashboard_widgets.go)
	WidgetCatalog []WidgetCatalogGroup
	WatchBoards   []watchBoard // Auswahl im Widget „Anlagen-Schnellübersicht“
	ProjectOpts   []UserOption // Auswahl im Widget „Projekt-Zeitstrahl“ (project_timeline.go)
	WidgetBase    string       // Grundadresse eines anderen Boards (widget_board.go); leer = Startseite
}

// GanttItem ist ein vereinheitlichter Zeitstrahl-Eintrag fürs Dashboard,
// zusammengeführt aus Aufgaben, Tickets, Wartungsaufträgen und Störungen.
type GanttItem struct {
	ID              string `json:"id"`
	RefType         string `json:"ref_type"`         // "task" | "ticket" | "maintenance" | "fault"
	Number          string `json:"number,omitempty"` // Vorgangsnummer („ST-0012“), leer bei geplanten Terminen
	Title           string `json:"title"`
	StartISO        string `json:"start_iso"`      // YYYY-MM-DD
	EndISO          string `json:"end_iso"`        // YYYY-MM-DD (echt oder vorläufig)
	IsProvisional   bool   `json:"is_provisional"` // kein echtes Fälligkeitsdatum -> +30 Tage Platzhalter
	IsDone          bool   `json:"is_done"`
	IsRunning       bool   `json:"is_running"`    // in Bearbeitung
	IsUnassigned    bool   `json:"is_unassigned"` // weder Person noch Gruppe zugewiesen
	Archived        bool   `json:"-"`             // erledigt und schon archiviert: nie in „Erledigte“ (dashboard_view.go)
	IsUpcoming      bool   `json:"is_upcoming"`   // Wartung vor dem Vorlauf: nur im Zeitstrahl, nicht in „offen“
	IsLater         bool   `json:"-"`             // Aufgabe mit Termin nach dieser Woche: in „offen“ nur mit dem Filter „Später fällig“
	Color           string `json:"color"`
	DetailURL       string `json:"detail_url"`
	DueDateEndpoint string `json:"due_date_endpoint"` // API-Pfad zum Setzen des Fälligkeitsdatums per Drag
	IsPlanned       bool   `json:"is_planned"`        // geplanter Wartungstermin (noch kein Auftrag), nicht ziehbar
	Waiting         bool   `json:"waiting,omitempty"` // wartet: nie überfällig (wait.go)

	// Nur für Kacheln und Board der Startseite (openItemDetails); der Leitstand hat eigene Felder.
	Priority   string `json:"-"`
	Creator    string `json:"-"`
	Assignee   string `json:"-"`
	StatusKey  string `json:"-"`
	StatusText string `json:"-"`
	Wait       string `json:"-"` // wartet: „Wiedervorlage …“ (Marke)
	WaitDue    bool   `json:"-"`
	Late       bool   `json:"-"` // wartet, aber der Termin zählt (unterbrochene Wartung)
}

type DashStats struct {
	OpenTickets     int
	CriticalTickets int
	ActiveFaults    int
	AnalyzingFaults int
	MaintenanceDue  int
	InventoryValue  string
	LowStock        int
}

type FaultView struct {
	ID              string
	Title           string
	Description     string
	Status          string
	StatusLabel     string
	StatusClass     string
	Severity        string
	SeverityClass   string
	InfraID         string
	InfraName       string
	DetectedAgo     string
	Confidence      float64
	AssignedID      string
	ResponsibleID   string
	AssignedName    string
	ResponsibleName string
	RecordImageURL  string
	BlinkClass      string
}

type TicketView struct {
	Assigned         []assignees.Person // Zuständige in Reihenfolge (nur Detailseite)
	ID               string
	Number           int // fortlaufende Nummer (TK-0001, Migration 447)
	Title            string
	Description      string
	InfraID          string
	InfraName        string
	Priority         string
	PriorityClass    string
	PriorityDot      string
	Status           string
	StatusLabel      string
	StatusClass      string
	CreatedAgo       string
	AssignedID       string
	ResponsibleID    string
	AssignedName     string
	ResponsibleName  string
	RecordImageURL   string
	CostCenterID     string
	CostCenterNumber string
	CostCenterName   string
	BlinkClass       string
	DueDate          string
	DueDateISO       string
	// ReporterName: „Gemeldet von“, wenn das Fremdsystem einen Meldenden als
	// Text mitgibt und er keinem PDH-Benutzer zugeordnet werden konnte.
	ReporterName string
	// Alarm-Ticket: Erledigen/Schließen nur mit beschriebener Ursache
	RequiresRootCause bool
}

type UserOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Other: nicht zur Instandhaltung (nur an Zuweisungsfeldern gesetzt, team.go)
	Other bool `json:"other,omitempty"`
}

type HistoryView struct {
	Action    string
	FieldName string
	OldValue  string
	NewValue  string
	Message   string
	UserName  string
	CreatedAt string
	At        time.Time // Zeitpunkt roh (für die Sortierung)
}

type RecordPeople struct {
	AssignedID      string
	ResponsibleID   string
	AssignedName    string
	ResponsibleName string
}

type MaintenanceView struct {
	ID            string
	Title         string
	InfraName     string
	EstimatedMin  int
	Priority      string
	PriorityClass string
	BlinkClass    string
}

type ShiftDay struct {
	Short string
	Label string
	Class string
}

type AnalysisView struct {
	FaultTitle string
	Confidence float64
}

type InventoryStats struct {
	Total      int
	LowStock   int
	Critical   int
	Empty      int
	TotalValue string
}

type PartView struct {
	ID               string
	PartNumber       string
	Name             string
	Manufacturer     string
	ManufacturerID   string
	ManufacturerName string
	Category         string
	Unit             string
	StockQty         string
	MinQty           string
	Price            string
	StorageLocation  string
	StoragePlace     string
	Status           string
	StatusLabel      string
	StatusClass      string
	StatusDot        string
}

// ── Handler ──────────────────────────────────────────────────

type Handler struct {
	designMigMu       sync.Mutex          // Stand der Bestandsmigration des Designers, kurz zwischengespeichert (design_migrate.go)
	designMig         *designMigState     // ebenda
	designMigAt       time.Time           // ebenda
	devSig            *devicesig.Verifier // Geräteidentität (Pipinet, device_identity.go); Nonce-Speicher je Server
	devSigOnce        sync.Once
	devDir            *deviceDir                                                  // bekannte Kennungen und Fingerabdrücke im Speicher (device_identity.go)
	ssoGraphHook      func(ctx context.Context, oid string) (ssoGraphUser, error) // nur Tests: Microsoft Graph nachgebildet
	ssoProbeFn        func(ctx context.Context, p ssoProvider) error              // nur Tests: Erreichbarkeit des Anbieters
	ssoNoticeFn       func(body string)                                           // nur Tests: Meldung bei Ausfall des Anbieters
	ssoPersonNoticeFn func(uid, body string)                                      // nur Tests: Hinweis an eine Person über ihre Anmeldung
	dtStamp           liveStamp                                                   // Stillstand-Kennung für das Auffrischen (live_stamp.go)
	dataNetMu         sync.RWMutex                                                // schützt dataNet und dataNetBridges
	dataNet           *datanet.Manager
	dataNetBridges    *datanet.Bridges
	dataNetCancel     context.CancelFunc
	dataNetSrv        *http.Server                                   // Rückkanal
	dataNetActive     bool                                           // Server ist der aktive (nicht der Spiegel); gesetzt von StartDataNet
	dataNetListenAddr string                                         // Rückkanal-Adresse; leer → :8443 (Tests: :0)
	dataNetNewNode    func(datanet.NodeConfig) (datanet.Node, error) // nil → datanet.NewTSNode (Tests tauschen aus)
	dataNetAPIBase    string                                         // Tailscale-API; leer → api.tailscale.com (Tests tauschen aus)
	dataNetCheckMu    sync.Mutex                                     // schützt das zwischengespeicherte Prüfergebnis des Datennetzes
	dataNetCheckAt    time.Time
	dataNetCheckRes   *dnCheck
	mirror            MirrorInfo                              // Spiegelmodus; einmal beim Start gesetzt (SetMirror)
	tunnelTokenFn     func(context.Context) (string, bool)    // Tunnel-Token für den Abgleich mit pdh-ha; nil → Server-Einstellungen (Tests tauschen aus)
	mirrorActiveURL   func(*http.Request) string              // Adresse des aktiven Servers für die Sperrseite; nil → kein Link
	mirrorPeerFetch   func(context.Context) (haStatus, error) // pdh-ha-Status; nil → Socket (Tests tauschen aus)
	mirrorPeerC       mirrorCache[mirrorPeer]
	peerServersC      mirrorCache[[]haNode] // andere Server im Verbund (printer_conn.go)
	peerAddrsC        mirrorCache[[]net.IP] // deren Adressen, Namen aufgelöst
	mirrorLagFetch    func(context.Context) (time.Duration, time.Time, error) // Rückstand; nil → mirror.ReplayLag (Tests tauschen aus)
	mirrorLagC        mirrorCache[mirrorLag]
	mirrorCurFetch    func(context.Context) (bool, error)                               // Spiegel auf Stand; nil → mirror.Current (Tests tauschen aus)
	userLookupFn      func(ctx context.Context, identifier string) (*users.User, error) // Konto zum Anmeldenamen; nil → users.GetByIdentifier (Tests)
	throttleFn        func() throttleStore                                              // nur Tests: Speicher der Bremse; nil → throttle()
	verifyFn          func(hash, pw string) bool                                        // nur Tests: Passwortvergleich; nil → Standardvergleich
	authLock          keyedLock                                                         // Passwortprüfung je Absender und Konto nacheinander (auth_serial.go)
	authNowFn         func() time.Time                                                  // nur Tests: Uhr der Passwortprüfung; nil → time.Now
	cardLookupFn      func(ctx context.Context, uid string) (*users.User, error)        // Person zur Karte; nil → users.GetByRFID (Tests)
	cardEnrollFn      func(r *http.Request) (string, bool)                              // Terminal, an dem Karten angelernt werden dürfen; nil → Sitzung am Terminal (Tests)
	boardPickFn       func(ctx context.Context) bool                                    // nur Tests: Rückfall „Auswahl ohne Karte“ (security.board_pick_without_card); nil → Einstellung
	authNetsFn        func(ctx context.Context) authNetConfig                           // nur Tests: Netz-Einstellungen; nil → authNets aus der Datenbank
	autoNetsSrcFn     func() autoNetsSource                                             // nur Tests: Quelle der echten Erkennung (Routen, Karten, Adressen)
	autoNetsFn        func() []namedPrefix                                              // nur Tests: eigene Netze des Servers; nil → aus den Netzwerkkarten
	authNoticeFn      func(ctx context.Context, body string)                            // nur Tests: Hinweis an die Administratoren; nil → notifyAdmins
	authUnknownNotice struct {                                                          // Sammelhinweis zu unbekannten Anmeldenamen (auth_check.go)
		mu sync.Mutex
		at time.Time
	}
	mirrorAdminFn func(*http.Request) bool                           // nil → canServerConfig (Tests)
	userByIDFn    func(context.Context, string) (*users.User, error) // nil → users.GetByID (Tests)
	saverReadFn   func(context.Context) (saverSettings, error)       // nil → app_settings lesen (Tests)
	db            *pgxpool.Pool
	messenger     messengerState // Messenger-Anbindung (messenger.go)
	saverCache    saverSettingsCache
	saverDocCache saverDocStore // Folien des Bildschirmschoners je Profil und Zone, 60 s (screensaver.go)
	throttleOnce  sync.Once     // Bremse gegen Raten: gemeinsamer Speicher am Spiegel (auth_throttle.go)
	throttleMem   *memThrottle
	itNet         itNetState // IT-Netzabgleich: Quelle und Meldezustand über Läufe hinweg
	omadaC        omadaConn  // Omada-Controller: Client samt Zugriffstoken über Läufe hinweg
	netSugg       struct {   // Seite „Netzwerk“: Abruf von UniFi/Omada, 5 Minuten im Speicher (network_suggest_web.go)
		mu  sync.Mutex
		at  time.Time
		res []netCtlResult
		cfg string // Einstellungen von UniFi/Omada beim Abruf (ändern sie sich, gilt der Speicher nicht mehr)
	}
	netCtlFetchHook func(ctx context.Context) []netCtlResult      // nur Tests; nil = echter Abruf
	netUnifiOpen    func(context.Context) (netUnifiReader, error) // nur Tests: Leser statt unifiAPI
	netOmadaOpen    func(context.Context) (netOmadaReader, error) // nur Tests: Leser statt omadaAPI
	// Karte „Betriebssystem“ (os_updates.go) und Einstellungen ohne Datenbank (nur Tests)
	githubCheckHook func(context.Context) error // nur Tests: statt checkGitHubUpdate
	memSettings     struct {                    // nur Tests ohne Datenbank: Einstellungen im Speicher
		mu sync.Mutex
		m  map[string]string
	}
	// Wächter für cloudflared (cloudflared_watch.go): Warnung und Nähte für Tests (nil = echt)
	cfdWarn       atomic.Value                                         // string: Warnung „Tunnel gestört“ für die Statusleiste, "" = keine
	cfdOKAt       atomic.Int64                                         // Zeitpunkt (UnixNano) der letzten gültigen Antwort des Agenten
	cfdAdminIDs   func(ctx context.Context) []string                   // nur Tests: statt adminIDs
	cfdCandidates func(ctx context.Context) []string                   // nur Tests: statt usersWithPerm(system.cloudflare)
	cfdScopeAll   func(ctx context.Context, userID string) bool        // nur Tests: Recht überall?
	cfdServerCfg  func(ctx context.Context, userID string) bool        // nur Tests: Zugang zu den Server-Einstellungen?
	cfdNotify     func(ctx context.Context, ids []string, body string) // nur Tests: statt systemNotify
	cfdHost       func() string                                        // nur Tests: Rechnername dieses Servers
	cfdSetSetting func(ctx context.Context, key, value string) error   // nur Tests: statt setUpdateSetting
	// Wächter für die Zusatzdienste (service_update_watch.go)
	vaultWarn atomic.Value // string: Warnung des Kennwort-Tresors für die Statusleiste, "" = keine (vault_watch.go)
	vaultDown atomic.Int32 // wie oft hintereinander der Dienst nicht lief
	// Abgleich der Personen des Kennwort-Tresors (vault_people.go)
	vaultPeopleMu    sync.Mutex   // immer nur ein Durchgang oder eine Handlung; schützt die drei nächsten Felder
	vaultPeopleAt    time.Time    // letzter Durchgang
	vaultPeopleHash  string       // Stand des PDH beim letzten Durchgang
	vaultPeopleRest  bool         // nach dem letzten Durchgang stand noch etwas aus
	vaultPeopleAgain atomic.Bool // gleich noch ein Durchgang: Im PDH oder am Tresor ist etwas geschehen
	vaultPeopleWarn  atomic.Value // string: Warnung für die Statusleiste, "" = keine
	vaultOnAt       atomic.Value // vaultOnCache: Tresor eingeschaltet?
	vaultKickHook   func()       // nur Tests: statt des Durchgangs im Hintergrund
	// Zugang zum Kennwort-Tresor über Cloudflare (vault_cf.go)
	vaultCFMu      sync.Mutex                                               // Öffnen, Schließen und der Lauf nie gleichzeitig
	vaultCFWarn    atomic.Value                                             // string: Warnung für die Statusleiste
	vaultCFStop    atomic.Int32 // > 0: jemand will schließen, ein laufendes Öffnen bricht ab
	vaultCFLooked  time.Time                                                // zuletzt nach fremden Zielen gesehen; unter vaultCFMu
	vaultCFOutHook func(ctx context.Context, host string) vaultOutside      // nur Tests: statt der Prüfung von außen
	vaultCFTell    func(ctx context.Context, body string)                   // nur Tests: statt der Nachricht
	vaultCFStore   func(set *vaultCF) (vaultCF, error)                      // nur Tests: statt der Datenbank (nil = lesen)
	svuWarn atomic.Value // string: Hinweis „Update verfügbar für Zusatzdienste“ für die Statusleiste, "" = keiner
	svuOKAt atomic.Int64 // Zeitpunkt (UnixNano) der letzten gültigen Antwort des Agenten
	// SSH-Zugang über Cloudflare (ssh_cloudflare.go): Warnung der Statusleiste und Nähte für Tests (nil = echt)
	sshWarn       atomic.Value                                                                  // sshSaved: Stand für die Warnung der Statusleiste
	sshForeign    atomic.Value                                                                  // []string: Namen mit SSH-Ziel im Tunnel ohne Cloudflare Access
	sshKickOnce   sync.Once                                                                     // legt sshKickCh an
	sshKickCh     chan struct{}                                                                 // Anstoß für den Lauf (GET ändert selbst nichts)
	sshUnread     int                                                                           // Läufe in Folge ohne sicheren Befund bei Cloudflare (nur unter sshMu)
	sshLoadUnread int                                                                           // Läufe in Folge ohne lesbaren gespeicherten Stand (nur unter sshMu)
	sshBlindShut  bool                                                                          // ohne lesbaren Stand geschlossen, der Vermerk fehlt noch (nur unter sshMu)
	sshHAUnread   int                                                                           // Läufe in Folge ohne lesbaren pdh-ha-Stand (nur unter sshMu)
	sshOrderHook   func(ctx context.Context, req sshOrderReq) (sshnode.OrderView, error) // nur Tests: Auftrag an pdh-ha (ssh_nodes.go)
	sshOrdersHook  func(ctx context.Context) []sshnode.OrderView                         // nur Tests: Aufträge von pdh-ha
	sshSoon        atomic.Bool                                                           // Verbund: der nächste Lauf kommt nach einer Minute (ssh_verbund.go)
	sshGiveUntil   atomic.Int64 // bis dahin (Unix-Nanosekunden) nicht freischalten: pdh-ha gibt gerade ab (ohne sshMu gesetzt)
	sshScanBad     atomic.Value // string: warum die letzte Suche nach unbekannten Zugängen scheiterte, "" = gelungen (ssh_cluster_open.go)
	sshConnectorHook func(ctx context.Context) (string, error) // nur Tests: Kennung des eigenen cloudflared statt vom Update-Agenten
	sshRep        map[string]sshReport                                                          // zuletzt gemeldete Fehler (nur unter sshMu)
	sshGetHook    func(key string) error                                                        // nur Tests: Lesen scheitern lassen
	sshSetHook    func(key string) error                                                        // nur Tests: Speichern scheitern lassen
	sshClock      func() time.Time                                                              // nur Tests: statt time.Now
	sshCFHook     func(ctx context.Context) (*cfAccess, error)                                  // nur Tests: statt cfAccess
	sshProbeHook  func(ctx context.Context) (*sshdState, error)                                 // nur Tests: statt Update-Agent
	sshReachHook  func(ctx context.Context, host string) sshReach                               // nur Tests: statt DNS und HTTP
	sshKeyHook    func(ctx context.Context, method, path string, body any) (int, []byte, error) // nur Tests: statt Update-Agent (Schlüssel)
	sshIDsHook    func(ctx context.Context) []string                                            // nur Tests: Empfänger
	sshNotifyHook func(ctx context.Context, ids []string, body string)                          // nur Tests: statt systemNotify
	// Geräte über Cloudflare (warp.go)
	warpMu         sync.Mutex                                               // ein Ein-/Ausschalten oder Lauf zugleich
	warpStop       atomic.Int32                                             // > 0: ein laufendes Einschalten bricht ab
	warpShut       atomic.Int64                                             // Zeitpunkt eines Ausschaltens, das noch nicht gespeichert ist; solange ist der Eingang zu
	warpWarn       atomic.Value                                             // string: Warnung der Statusleiste, "" = keine
	warpGate       warpGateState                                            // Eingang (warp_gate.go)
	warpStore      func(set *warpState) (warpState, error)                  // nur Tests: statt app_settings
	warpPeopleHook func() []warpPerson                                      // nur Tests: statt warp_people
	warpOutHook    func(ctx context.Context, c warpState) warpOutside       // nur Tests: Probe von außen
	warpTell       func(ctx context.Context, body string)                   // nur Tests: statt systemNotify
	warpShow       func(w http.ResponseWriter, d warpPageData)              // nur Tests: Seite ohne Rahmen
	warpTerms      warpTermState                                            // Terminals mit eigenem Zugang (warp_lane.go, warp_term.go)

	// Karte „Dieser Server“ (network_server.go)
	netAgentHook func(ctx context.Context, method, path string, body, out any) error // nur Tests; nil = agentJSON
	inetLastHook func() string                                                       // nur Tests; nil = app_settings
	inetTellHook func(text string)                                                   // nur Tests; nil = notifyAdmins
	netHAHook    func(ctx context.Context) (haStatus, error)                         // nur Tests; nil = haStatusFetch (ohne Socket errNetNoHA)
	netProbeHook func(ctx context.Context, server string) error                      // nur Tests; nil = hostnet.ProbeDNS
	// nur Tests: frische Anmeldung bzw. Kennwort-Bestätigung bei „Adresse bearbeiten“ (nil = freshLogin / ssoReauth)
	netFreshHook  func(r *http.Request, u *users.User) bool
	netReauthHook func(r *http.Request, u *users.User) bool
	netLogged     struct { // zuletzt protokollierter Rückfall bzw. Fehlschlag (je Änderung einmal)
		mu sync.Mutex
		id string
	}
	netPrev            netPreviewStore // Marken der Vorschau „Adresse bearbeiten“ (network_server_preview.go)
	tmpl               *template.Template
	users              *users.Service
	shifts             *shifts.Service
	storage            *storage.Service
	infra              *infrastructure.Service
	tickets            *tickets.Service
	faults             *faults.Service
	maint              *maintenance.Service
	inv                *inventory.Service
	it                 *it.Service
	time               *timetracking.Service
	checks             *checklists.Service
	tasks              *tasks.Service
	projects           *projects.Service
	rbac               *rbac.Service
	jwtSecret          string
	mailCfg            config.MailConfig
	smtpTLS            smtpTLSCache                                     // gespeicherte Wahl „Anmeldung ohne geprüftes TLS“ (smtp_tls.go)
	mailMu             sync.RWMutex                                     // schützt mailCfg: Einstellungen ändern sich im Betrieb (mail_bridge.go liest je Mail frisch)
	mailBridge         *mailBridge                                      // lokales SMTP-Relais für Nextcloud (mail_bridge.go)
	mailBridgeStartErr string                                           // warum die Brücke nicht läuft (fester Text für die Karte)
	mailRawSMTPFn      func(from string, to []string, raw []byte) error // nur Tests
	mailRawGraphFn     func(ctx context.Context, raw []byte) error      // nur Tests
	chatOnce           sync.Once
	chatHubRef         *chatHub
	updateAgentURL     string
	updateAgentToken   string
	logErrCache        logErrorsCache    // Widget „Fehler im Protokoll“ (widget_logerrors.go)
	syslog             syslogState       // Geräte im Netz (syslog_web.go)
	devErrCache        deviceErrorsCache // Widget „Geräte mit Fehlermeldungen“
	srvLoad            serverLoad        // Serverauslastung (serverload.go)
	buildCommit        string
	restartFn          func() // Neustart nach Aenderung der Server-Einstellungen (main.go)
	restartPending     []string
	microsoft          MicrosoftOAuthConfig
	msMu               sync.RWMutex // schützt microsoft (Einstellungen ändern sich im Betrieb)
	microsoftSyncMu    sync.Mutex
	mqttBrokers        *mqttbroker.Manager
	topicSrc           topicSource // nur Tests: ersetzt den Broker für die ESPPDH-Werte (esppdh_values.go)
	mqttImport         *mqttimport.Manager
	calcEngine         atomic.Pointer[calc.Engine]          // Rechenwerk der berechneten Werte (calc_wire.go); leer am Spiegel und in Tests
	energyRecalc       atomic.Pointer[energie.Recalculator] // Neurechnung der Energie-Messstellen (energy_wire.go); leer am Spiegel und in Tests
	exportCron         *scheduler.CronManager
	importPoll         *scheduler.IntervalManager
	syncRunner         *extsync.Runner // Abgleich mit Fremdsystemen; nil am Spiegel und in Tests (sync_wire.go)
	syncRetro          syncRetroJobs   // Aufträge „Auf alle bisherigen Importe anwenden“ je Profil (sync_retro.go)
	purgeJobs          purgeJobStore   // Aufträge „Importe verwalten“ (sync_purge.go)
	itDelMu            sync.Mutex      // IT-Assets löschen (it_deletion.go): höchstens ein Auftrag
	itDelCurrent       string          // … dieser läuft ("" = keiner)
	itDelOwner         string          // … und gehört diesem Lauf (it_deletions.owner)
	// itDelBackupHook ersetzt in Tests die Pflichtsicherung vor dem Löschen von IT-Assets.
	itDelBackupHook func(ctx context.Context, userID string, uploads bool) (name string, err error)
	// purgeBackupHook ersetzt in Tests die Pflichtsicherung vor dem Löschen von Importen; purgeAllowedHook
	// ersetzt die Rechteprüfung je Vorgang (nil = echte Prüfung).
	purgeBackupHook  func(ctx context.Context, userID string, withUploads bool) (runID, name string, err error)
	purgeVisibleHook func(purgeActor, extsync.PurgeItem) bool // nur Tests: Sicht auf einen Vorgang
	purgeAllowedHook func(a purgeActor, profileID string, gone bool, it extsync.PurgeItem) bool
	// mcpDeleteHook: nur Tests – läuft zwischen Prüfung und Festschreiben einer bestätigten Löschung.
	mcpDeleteHook func()
	// syncReaderHook ersetzt in Tests das Lesen des Aufbaus der Fremddatenbank (sync_pages.go); nil = echt.
	syncReaderHook func(ctx context.Context, connectionID string) (syncReader, extsync.Dialect, map[string]string, error)
	// syncLookupsHook ersetzt in Tests das Laden der Nachschlagetabellen der Vorschau; nil = echt.
	syncLookupsHook func(ctx context.Context, profileID string) ([]extsync.Lookup, error)
	// syncForeignHook ersetzt in Tests die Fremddatenbank für Test und Lauf (sync_ops.go); nil = echt.
	syncForeignHook func(ctx context.Context, connectionID string) (extsync.Foreign, extsync.Dialect, map[string]string, error)
	toolAct         toolActivity // offene Admin-Werkzeuge je Sitzung (admin_tool_activity.go)
	// pgAdmin-Anmeldung über das PDH (pgadmin_sso.go): Tests ersetzen die Sitzung des Proxys und die Prüfung „pgAdmin hört auch woanders“.
	toolUserHook     func(r *http.Request) *users.User
	pgadminProbeHook func(port string) string
	streams          context.Context    // endet beim Beenden: Dauerverbindungen (streams.go)
	closeStreams     context.CancelFunc // beendet streams
	streamsMu        sync.Mutex         // schützt streams/closeStreams (cutStreams ersetzt sie)
	streamsDone      bool               // CloseStreams gerufen: kein neuer Kontext mehr
	termEvents       *terminalEventHub  // Verteiler der Terminal-Ereignisse (terminal_events.go)
	termEventsOnce   sync.Once
	mlock            maintLock          // Wartungssperre während eines Updates (maint_lock.go)
	sessionNotBefore atomic.Int64       // Sitzungen mit iat davor sind ungültig (app_settings session.not_before)
	tfa              twoFactorSwitch    // Schalter „Zwei-Faktor“ (twofa.go)
	dir              directoryRun       // Kopplung mit domainctl: Fenster, Lebenszeichen (directory_pair.go)
	apiAcc           apiAccounts        // Konten hinter Tokens der Schnittstelle (api_guard.go)
	sessRev          sessionRevocations // beim Abmelden zurückgezogene Tokens (session_revoke.go)
	authNetCache     authNetsCache      // Netze für innen/außen und Karten (auth_nets.go)
	autoNetCache     autoNetCache       // eigene Netze des Servers, automatisch innen (auth_autonets.go)
	sec              secState           // Sicherheitsschalter, Zähler, CSP-Meldungen (security.go)
	uploads          uploadsState       // Prüfung und Zähler der Dateien unter /uploads (uploads_guard.go)

	// Austauschbare Quellen (nur Tests; nil = echt): Rechteprüfung und gespeicherter Commit-Vergleich.
	hasPermHook     func(*http.Request, string) bool
	mcpToolFn       func(r *http.Request, name string, args json.RawMessage) (string, error) // nur Tests: Werkzeug des KI-Zugangs (mcp.go)
	assetGuardHook  func(r *http.Request, perm, infraID string) bool                         // nur Tests: Abteilungsprüfung der Anlage (assetGuardFor)
	companyC        companyCacheState                                                        // Firmenstammdaten zwischengespeichert (company.go)
	companyEditHook func(*http.Request) bool                                                 // Tests: company.edit überall?
	viewDeptErr     error
	kioskPermHook   func(r *http.Request, perm, infraID string) bool // Tests: Rechte je Anlage ("" = ohne Abteilungsbegrenzung), kiosk_terminals.go
	updateCheckHook func(context.Context) storedUpdateCheck

	// Aktualisierung der Vorschriften (legal_updates.go), nur Tests; nil = echt.
	legalTransport       http.RoundTripper         // Abruf bei gesetze-im-internet.de
	legalShippedList     []legalShipped            // mitgelieferte Vorschriften
	legalNotifyHook      func(userID, body string) // Meldungen
	legalDutyShippedList []legalDutyShipped        // mitgelieferte Pflichten (legal_duties_catalog.go)

	// Explorer (explorer.go): lädt die Verbindung für den Explorer; nil = echt (connectionRow)
	explorerLoadHook func(r *http.Request, direction string) (explorerConn, error)

	// ESPPDH (esppdh_store.go): Gerätezugänge am Broker lesen und setzen am Stück
	esppdhSyncMu sync.Mutex
	// nur Tests: läuft in esppdhSyncBroker nach dem Lesen der Liste; ein Fehler gilt als Lesefehler
	esppdhSyncHook func(connID string) error
	esppdhTplHook  func() error // nur Tests: Fehler kurz vor dem Commit des Assistenten (esppdh_template.go)
	// ESPPDH (esppdh_build.go): der eine Arbeiter, der Firmware baut, und sein Runner
	// (nil = esppdh.NewRunner; Tests setzen eine Attrappe)
	esppdhQ      esppdhQueue
	esppdhRunner esppdhBuilder
	esppdhUpload esppdhUploadFunc // Firmware übers Netz aufspielen (nil = esppdh.Runner.Upload; esppdh_ota.go)
	// Sammelaktion „Alle veralteten Geräte aktualisieren“ (esppdh_ota_batch.go); der Hook ersetzt
	// in Tests die Prüfung „esppdh.ota überall“
	esppdhB          esppdhBatchState
	esppdhFwLocks    sync.Map // je Netz eine Sperre für „Freigabe in UniFi anlegen“ (esppdh_fw.go)
	esppdhOTAAllHook func(*http.Request) bool
	// Betriebssystem-Update (os_updates.go): ersetzt in Tests die Prüfung „Recht gilt überall“
	osAllHook func(r *http.Request, perm string) bool
	// Cockpit der Core-Einstellungen (cockpit.go): erzwingt in Tests einen Lesefehler
	cockpitReadHook func() error
	// ESPPDH (esppdh_update.go): ESPHome täglich prüfen, proben und umschalten. Adresse der
	// Versionsliste (leer = pypi.org), Prüfer mit einem bestimmten Programm (nil = esppdh.Runner),
	// höchstens ein Lauf zur Zeit (Takt und Knopf „Jetzt prüfen“), Uhr (nil = time.Now)
	esppdhPyPIURL string
	esppdhProber  func(bin string) esppdhProbeRunner
	esppdhUpd     struct {
		mu      sync.Mutex
		running bool
		// auch ohne Zustandsdatei (nicht speicherbar): letzter Lauf und alle gemeldeten
		// gescheiterten Versionen dieses Prozesses – kein Lauf alle 5 min, keine zweite Meldung
		lastRun  time.Time
		notified map[string]bool
		// Kontext des täglichen Laufs und von „Jetzt prüfen“; StopESPPDHUpdate beendet ihn
		ctx  context.Context
		stop context.CancelFunc
	}
	esppdhNow func() time.Time

	// Projektmodus B1 (construction_sight.go): Schnappschuss der Anlagen im Bau je Server;
	// der Schalter zum Einschalten wirkt nur mit constructionSwitch (an, außer PDH_CONSTRUCTION_PREVIEW=0)
	construction       *constructionCache
	constructionSwitch bool

	// stocktakeProtocol erzeugt die Protokolle der Inventur (ledger_jobs.go, stocktake_docs.go)
	stocktakeProtocol stocktakeProtocolMaker
}

func NewHandler(
	db *pgxpool.Pool,
	tmpl *template.Template,
	u *users.Service,
	s *shifts.Service,
	st *storage.Service,
	i *infrastructure.Service,
	t *tickets.Service,
	f *faults.Service,
	m *maintenance.Service,
	inv *inventory.Service,
	itt *it.Service,
	tt *timetracking.Service,
	ch *checklists.Service,
	tk *tasks.Service,
	pj *projects.Service,
	rb *rbac.Service,
	jwtSecret string,
) *Handler {
	h := &Handler{
		db:   db,
		tmpl: tmpl, users: u, shifts: s, storage: st, infra: i,
		tickets: t, faults: f, maint: m, inv: inv, it: itt, time: tt,
		checks:      ch,
		tasks:       tk,
		projects:    pj,
		rbac:        rb,
		jwtSecret:   jwtSecret,
		mqttBrokers: mqttbroker.NewManager(),
		mqttImport:  mqttimport.NewManager(),
		exportCron:  scheduler.NewCronManager(),
		importPoll:  scheduler.NewIntervalManager(),
	}
	h.stocktakeProtocol = h.storeStocktakeDocument
	if tk != nil {
		tk.DeleteGuard = h.toolingTaskGuard // Aufgabe eines Schärfauftrags mit Werkzeugen fremder Abteilungen
	}
	if db != nil { // importierte Schriften in Ausdrucken (design_import.go)
		protocol.SetFontSource(designFontSource(db))
	}
	if db != nil { // gilt programmweit: ein Handler ohne Datenbank (Tests) darf ihn nicht ersetzen
		assignees.SetRemovedHook(h.notifyUnassigned)
		assignees.SetAddedHook(h.notifyAssigned)
	}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	// Projektmodus schalten: freigegeben seit 0.82.421; PDH_CONSTRUCTION_PREVIEW=0 verbirgt den Schalter wieder
	// (die Sperre bestehender Anlagen im Bau gilt unabhängig davon)
	h.constructionSwitch = os.Getenv("PDH_CONSTRUCTION_PREVIEW") != "0"
	h.mirrorActiveURL = func(r *http.Request) string { return mirrorActiveLink(r, h.mirrorPeerState(r.Context())) }
	if tt != nil { // archivierte Vorgänge nehmen keine neuen Zeitbuchungen an (archive_guard.go)
		tt.SetRecordGuard(h.recordWritable)
		tt.SetWorkStopper(h.workStopForStart) // Start einer Zeit beendet die Arbeit am Terminal (terminal_zeit.go)
	}
	h.streams, h.closeStreams = context.WithCancel(context.Background())
	h.termEvents = newTerminalEventHub()
	// Wartungssperre: geplante Exporte, Bestellvorschlag, Sicherungen und
	// Abrufe setzen aus (maint_lock.go)
	h.exportCron.SetGate(h.MaintLocked)
	h.importPoll.SetGate(h.MaintLocked)
	return h
}

func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Use(h.authMiddleware)
	r.Use(h.saverUserGuard) // Schoner-Benutzer nicht über die Benutzerverwaltung ändern (screensaver_profiles.go)
	r.Use(h.LangMiddleware)
	r.Use(h.StayInEditMiddleware)
	r.Use(h.DepartmentScopeMiddleware)
	r.Use(h.ConstructionInfraMiddleware) // Anlage im Bau: Hinweisseite statt Anlage (construction_guard.go)
	r.Use(h.RequestOnceMiddleware)       // Doppel-Absende-Sperre (request_once.go)
	r.Use(h.NCSyncTrigger)               // Änderungen an Benutzern, Gruppen, Rollen, Laufwerken → Abgleich mit Nextcloud (nextcloud_sync.go)

	r.Get("/", h.Dashboard)
	r.Get("/cockpit", h.StartPage) // Startbildschirm der App im Browser (cockpit_start.go)
	r.Get("/cockpit/meine", h.StartPage)
	r.Get("/cockpit/kacheln", h.StartTilesWeb)
	r.Post("/ansicht", h.AppViewWeb) // App oder volles PDH unter der Adresse der Web-App (app_view.go)
	r.Get("/assignments/new", h.AssignmentNewPage)
	r.Get("/assignments", h.AssignmentBoardPage)
	r.Get("/leitstand", h.LeitstandFramePage) // Leitstand im neuen Rahmen (leitstand_frame.go)
	r.Post("/assignments/{ref}/{id}", h.AssignmentBoardAssign)
	r.Post("/work/{kind}/settings", h.WorkSettingsWeb)   // Standard-Frist im Reiter „Regeln & Einstellungen“
	r.Get("/work/{kind}/{id}/peek", h.WorkPeek)          // Vorschau rechts in der Liste (Entwurf 5.3)
	r.Get("/work/{kind}/{id}/brief", h.WorkBrief)        // Kurzansicht unter der Zeile im neuen Rahmen (work_brief.go)
	r.Get("/work/{kind}/{id}/pane/{tab}", h.WorkRowPane) // Flächen „Dokumente“ und „Ersatzteile“ der aufgeklappten Zeile (row_panel.go)
	r.Get("/work/unseen", h.WorkUnseen)                  // „Neu“ auf Kacheln (feed_seen.go)
	r.Get("/work/{kind}/{id}/feed", h.WorkFeed)          // Meldungen des Vorgangs (work_feed.go)
	r.Post("/work/{kind}/{id}/feed", h.WorkFeedAdd)      // Meldung ergänzen (work_feed_write.go)
	r.Post("/work/{kind}/move", h.WorkMoveBulkWeb)       // Board: mehrere verschieben (work_move.go)
	r.Post("/work/{kind}/{id}/move", h.WorkMoveWeb)      // Board: per Ziehen verschieben (work_move.go)
	r.Post("/work/{kind}/{id}/wait", h.WorkWaitWeb)      // Warten mit Wiedervorlage (wait.go)
	r.Get("/work/{kind}/{id}/wait", h.WorkWaitBox)       // Wartet/Wiedervorlage auf der Detailseite
	r.Get("/account", h.AccountPage)
	r.Get("/account/password", h.AccountPasswordPage)         // Benutzermenü „Passwort ändern“: dieselbe Maske wie der Pflichtwechsel (password_policy.go)
	r.Post("/account/password", h.AccountPasswordPost)        // …mit Abfrage des aktuellen Passworts, Sitzung bleibt
	r.Get("/account/cards", h.AccountCardsPage)               // Benutzermenü „Meine Karten“: nur an einem freigegebenen Terminal (user_cards.go)
	r.Post("/account/cards", h.AccountCardsEnroll)            // …Karte mit dem Kennwort der Person anlernen
	r.Get("/cards", h.CardsPage)                              // Seite „Karten“ unter Personal (people.cards.view)
	r.Post("/cards/{id}/delete", h.CardDeleteWeb)             // …Karte löschen (people.cards.delete)
	r.Post("/account/cards/{id}/delete", h.AccountCardDelete) // „Meine Karten“: eigene Karte selbst löschen (nur am freigegebenen Terminal)
	r.Post("/users/{id}/cards", h.CardAddWeb)                 // Benutzerseite: Karte für die Person anlernen (people.cards.add)
	// Profilbilder (avatar.go); "me" = eigenes
	r.Get("/avatar/{id}", h.AvatarWeb)
	r.Post("/users/{id}/avatar", h.AvatarUploadWeb)
	r.Post("/account/appearance", h.AppearanceSaveWeb)
	r.Post("/account/terminal-pin", h.AccountTerminalPINWeb)
	r.Post("/account/nav-layout", h.NavLayoutSaveWeb)
	r.Post("/account/ui-frame", h.UIFrameSaveWeb) // Schalter „Neue Oberfläche“ (ui_frame.go)
	r.Post("/account/sso/link", h.SSOAccountLink)
	r.Post("/account/sso/unlink", h.SSOAccountUnlink)
	r.Post("/users/{id}/sso/unlink", h.SSOUserUnlink)
	r.Post("/users/{id}/sso/expected", h.SSOUserExpected)
	r.Get("/admin/sso", h.SSOAdminPage) // Anmeldung per SSO einrichten (sso_admin.go)
	r.Post("/admin/sso/provider", h.SSOProviderSave)
	r.Post("/admin/sso/provider/{id}/check", h.SSOProviderCheck)
	r.Post("/admin/sso/provider/{id}/test", h.SSOProviderTest)
	r.Post("/admin/sso/provider/{id}/delete", h.SSOProviderDelete)
	r.Post("/admin/sso/settings", h.SSOSettingsSave)
	r.Post("/admin/sso/only", h.SSOOnlySave)
	r.Post("/admin/sso/exempt", h.SSOExemptSave)
	r.Post("/account/ui-areas", h.UIAreasSaveWeb) // Bereiche ordnen, Favoriten (nav_areas.go)
	r.Post("/ui/raster/{page}", h.RasterSaveWeb)  // Rastermodus der Seiten mit Baum (raster_web.go)
	r.Post("/ui/raster/{page}/firm", h.RasterFirmWeb)
	r.Post("/account/ribbon-text", h.RibbonTextSaveWeb)
	r.Post("/account/start-page", h.StartPageSaveWeb)
	r.Post("/account/saver", h.SaverChoiceSaveWeb)               // Bildschirmschoner für sich ein/aus (screensaver_choice.go)
	r.Post("/account/sounds", h.SoundsSaveWeb)                   // Willkommens- und Störungsklang (sounds.go)
	r.Post("/account/devices/forget", h.AccountDevicesForgetWeb) // gemerkte Geräte (remember_device.go)
	r.Post("/account/pin-default", h.PinDefaultSaveWeb)          // Standard der Kombinationsansicht (nav_areas.go)
	r.Post("/account/feed-rows", h.FeedRowsSaveWeb)              // Zeilen im Lesebereich (feed_columns.go)
	r.Get("/quickstart", h.QuickstartPage)                       // Schnellstart je Bereich auswählen (quickstart.go)
	r.Get("/dienste", h.ServicesPage)                            // Dienste im Mittelrahmen (services.go)
	r.Get("/dienste/{id}", h.ServicePage)
	r.Get("/dienste/liste", h.ServicesListJSON)     // Auswahl und Links in Checklisten
	r.Get("/services/terminal", h.HostTerminalPage) // Terminal zum Linux-Host (host_terminal.go)
	r.Post("/services/terminal/open", h.HostTerminalOpen)
	r.Get("/services/terminal/ws", h.HostTerminalWS)
	r.Get("/services/terminal/sso", h.HostTerminalSSO) // Bestätigung per SSO-Neuanmeldung (host_terminal_sso.go)
	r.Get("/services/terminal/cmd", h.HostTerminalCmd) // Befehl eines Schritts der Update-Karte (K3)
	r.Get("/admin/dienste", h.ServicesAdminPage)
	r.Post("/admin/dienste", h.ServicesSaveWeb)
	r.Post("/admin/dienste/{id}/delete", h.ServicesDeleteWeb)
	r.Post("/quickstart", h.QuickstartSaveWeb)
	r.Get("/mcp-zugang", h.MCPAccessPage) // KI-Zugang (MCP): Zugangsschlüssel (mcp_tokens.go)
	r.Post("/mcp-zugang", h.MCPTokenCreateWeb)
	r.Post("/mcp-zugang/{id}/revoke", h.MCPTokenRevokeWeb)
	r.Post("/mcp-zugang/verbinden", h.MCPConnectWeb)                      // „Mit Claude verbinden“ (mcp_oauth.go)
	r.Post("/mcp-zugang/bereich", h.MCPAreaSwitchWeb)                    // Schalter Wartung, Material, Zeiten
	r.Post("/mcp-zugang/connector", h.MCPConnectorSwitchWeb)              // Schalter „Verbindung von außen erlauben“
	r.Post("/mcp-zugang/loeschen/{id}", h.MCPDeleteDecideWeb)             // Löschantrag bestätigen oder ablehnen (mcp_delete.go)
	r.Post("/mcp-zugang/aenderung/{id}/zuruecknehmen", h.MCPSetupUndoWeb) // KI-Änderung zurücknehmen: Recht der Seite (mcp_setup_changes.go)
	r.Get("/oauth/consent", h.MCPConsentPage)
	r.Post("/oauth/consent", h.MCPConsentWeb)
	r.Get("/ki-vorschlaege", h.MCPProposalsPage)                    // Liste der Vorschläge, die die Person ansehen darf (mcp_proposals.go)
	r.Get("/ki-vorschlag/{id}", h.MCPProposalPage)                  // Vorschlag des KI-Zugangs bestätigen (mcp_fieldsets.go)
	r.Post("/ki-vorschlag/{id}", h.MCPProposalApplyWeb)             // anlegen: fieldsets.manage (auch gateRules)
	r.Get("/ki-vorschlag/{id}/uebernehmen", h.MCPProposalActionGet) // Adresse einer Taste direkt geöffnet: zurück auf die Seite
	r.Get("/ki-vorschlag/{id}/verwerfen", h.MCPProposalActionGet)
	r.Post("/ki-vorschlag/{id}/uebernehmen", h.MCPSyncMapApplyWeb)  // Zuordnungsliste und neue Anlagen: sync.edit am Profil (auch gateRules)
	r.Post("/ki-vorschlag/{id}/verwerfen", h.MCPProposalDiscardWeb) // wer ihn gemacht hat oder übernehmen dürfte
	r.Post("/ki-vorschlag/{id}/einrichten", h.MCPSetupApplyWeb)     // „Einrichten“: Recht der betroffenen Seite je Feld
	r.Get("/ki-vorschlag/{id}/einrichten", h.MCPProposalActionGet)
	r.Post("/ki-vorschlag/{id}/buchen", h.MCPBookingApplyWeb) // Zeit und Material: nur die eigene Person, im Browser (mcp_booking.go)
	r.Get("/ki-vorschlag/{id}/buchen", h.MCPProposalActionGet)
	r.Post("/account/microsoft/connect", h.MicrosoftConnectStart)
	r.Post("/account/microsoft/connect-teams", h.MicrosoftTeamsConnectStart)
	r.Get("/account/microsoft/callback", h.MicrosoftConnectCallback)
	r.Post("/account/microsoft/disconnect", h.MicrosoftDisconnect)
	r.Post("/account/microsoft/calendar", h.SaveMicrosoftCalendarPreferences)
	r.Post("/account/microsoft/calendar/sync", h.SyncMicrosoftCalendarWeb)
	r.Get("/tickets", h.Tickets)
	r.Post("/tickets", h.CreateTicket)
	r.Get("/tickets/{id}", h.seenOnOpen("ticket", h.TicketDetail))
	r.With(h.scanFinishGate("ticket")).Post("/tickets/{id}/status-web", h.TicketStatusWeb) // FIX: war PUT, wird von Cloudflare/Nginx blockiert
	r.With(h.scanFinishGate("ticket")).Post("/tickets/{id}/resolve-web", h.TicketResolve)
	r.Post("/tickets/{id}/infrastructure-web", h.TicketInfrastructureWeb) // war PUT, wird von Cloudflare/Nginx blockiert
	r.Post("/tickets/{id}/comment", h.TicketCommentLegacy)                // alter Weg, läuft über den Baustein
	r.Post("/tickets/{id}/time/start", h.TicketStartTime)
	r.Get("/faults", h.Faults)
	r.Post("/faults", h.CreateFault)
	r.Get("/faults/{id}", h.seenOnOpen("fault", h.FaultDetail))
	r.Post("/faults/{id}/analyze", h.AnalyzeFault)
	r.With(h.scanFinishGate("fault")).Post("/faults/{id}/resolve", h.FaultResolve)
	r.Post("/faults/{id}/infrastructure-web", h.FaultInfrastructureWeb) // war PUT, wird von Cloudflare/Nginx blockiert
	r.Post("/faults/{id}/time/start", h.FaultStartTime)
	r.Get("/inventory", h.Inventory)
	// Lieferschein scannen / Bauteil erkennen (part_scan.go, part_scan_web.go)
	r.Get("/inventory/scan", h.InventoryScanPage)
	r.Post("/inventory/movements/{id}/storno", h.StockStornoWeb) // Storno einer Lagerbuchung (stock_storno.go)
	r.Get("/inventory/movements", h.InventoryMovementsPage)      // Lagerbewegungen (stock_movements_list.go)
	r.Get("/inventory/stock-at", h.StockAtPage)                  // Inventar zum Stichtag (stock_audit.go)
	r.Get("/inventory/ledger-audit", h.LedgerAuditPage)          // Lagerbuch prüfen (stock_audit.go)
	// Stücklisten (part_boms.go; Rechte je Route in perm_gate.go)
	r.Get("/inventory/boms", h.PartBomsPage)
	r.Post("/inventory/boms", h.PartBomCreateWeb)
	r.Post("/inventory/boms/import", h.PartBomImportWeb)
	r.Post("/inventory/boms/import/apply", h.PartBomImportApplyWeb)
	r.Post("/inventory/boms/{id}/edit", h.PartBomEditWeb)
	r.Post("/inventory/boms/{id}/delete", h.PartBomDeleteWeb)
	r.Post("/inventory/boms/{id}/items", h.PartBomItemSaveWeb)
	r.Post("/inventory/boms/{id}/items/{iid}/edit", h.PartBomItemSaveWeb)
	r.Post("/inventory/boms/{id}/items/{iid}/delete", h.PartBomItemDeleteWeb)
	// Stücklisten im Vorgang (0.82.313): Kasten im Reiter „Ersatzteile“, Übernehmen, Bedarf, als Stückliste speichern
	r.Get("/inventory/boms/card/{type}/{id}", h.BomCard)
	r.Post("/inventory/boms/apply", h.BomApply)
	r.Post("/inventory/boms/from-record", h.BomFromRecord)
	r.Post("/inventory/boms/needs/{nid}/reserve", h.BomNeedReserve)
	r.Post("/inventory/boms/needs/{nid}/delete", h.BomNeedDelete)
	h.toolingRoutes(r) // Werkzeugarchiv (tooling.go)
	// Messmittel und Kalibrierung (gauges.go, gauges_detail.go; Rechte je Route in perm_gate.go)
	r.Get("/gauges", h.GaugesPage)
	r.Get("/gauges/new", h.GaugeNewPage)
	r.Post("/gauges", h.GaugeSaveWeb)
	r.Post("/gauges/kinds", h.GaugeKindAddWeb)
	r.Get("/gauges/{id}", h.GaugePage)
	r.Get("/gauges/{id}/brief", h.GaugeBrief)
	r.Post("/gauges/{id}/edit", h.GaugeSaveWeb)
	r.Post("/gauges/{id}/delete", h.GaugeDeleteWeb)
	r.Post("/gauges/{id}/calibrate", h.GaugeCalibrateWeb)
	r.Post("/gauges/{id}/ticket", h.GaugeTicketWeb)
	r.Post("/gauges/{id}/issue", h.GaugeIssueWeb)
	r.Post("/gauges/{id}/return", h.GaugeReturnWeb)
	r.Post("/gauges/{id}/send", h.GaugeSendWeb)
	r.Post("/gauges/{id}/receive", h.GaugeReceiveWeb)
	r.Post("/gauges/{id}/retire", h.GaugeRetireWeb)
	r.Get("/gauges/{id}/files/{aid}", h.GaugeFileWeb)    // Kalibrierschein (privat, nur hier)
	r.Get("/inventory/book", h.MaterialBookPage)         // Material buchen (material_book.go)
	r.Get("/inventory/book/part", h.MaterialBookPartWeb) // Teil suchen oder scannen
	r.Get("/inventory/book/once", h.MaterialBookOnceWeb) // schon gebucht? (eigene Einmal-Kennung)
	r.Post("/inventory/book", h.MaterialBookWeb)         // alle Positionen in einer Transaktion
	r.Get("/inventory/transfer", h.StockTransferPage)    // Umbuchen (stock_transfer.go)
	r.Post("/inventory/transfer", h.StockTransferWeb)    // alle Positionen als eine Umbuchung
	r.Get("/inventory/stocktake", h.StocktakeListPage)   // Inventur (stock_stocktake.go): offene Inventuren, anlegen
	r.Post("/inventory/stocktake", h.StocktakeCreateWeb) // ein Lagerort samt Unterorten
	r.Get("/inventory/stocktake/{id}", h.StocktakePage)  // Zählliste
	// Gesamtinventur (stocktake_campaign.go): Klammer um mehrere Inventuren, ein Teil je Abteilung
	r.Get("/inventory/campaigns", h.CampaignListPage)
	r.Post("/inventory/campaigns", h.CampaignCreateWeb)
	r.Get("/inventory/campaigns/{id}", h.CampaignPage)
	r.Get("/inventory/campaigns/{id}/print", h.CampaignPrintPage)
	r.Post("/inventory/campaigns/{id}/settings", h.CampaignSettingsWeb)
	r.Post("/inventory/campaigns/{id}/finish", h.CampaignFinishWeb)
	r.Get("/inventory/campaigns/part/{pid}/review", h.CampaignReviewPage)
	r.Post("/inventory/campaigns/part/{pid}/review", h.CampaignReviewSaveWeb)
	r.Post("/inventory/campaigns/part/{pid}/sample", h.CampaignSampleAddWeb)
	r.Post("/inventory/campaigns/part/{pid}/start", h.CampaignPartStartWeb)
	r.Post("/inventory/campaigns/part/{pid}/submit", h.CampaignPartSubmitWeb)
	r.Post("/inventory/campaigns/part/{pid}/skip", h.CampaignPartSkipWeb)
	r.Post("/inventory/campaigns/part/{pid}/reopen", h.CampaignPartReopenWeb)
	r.Post("/inventory/campaigns/part/{pid}/return", h.CampaignPartReturnWeb)

	// Unterlagen der Inventur (stocktake_docs.go): Zählliste, Protokoll (offen als Entwurf), Ablage
	h.printRoute(r, "/inventory/stocktake/{id}/countlist", h.StocktakeCountListPDF)
	h.printRoute(r, "/inventory/stocktake/{id}/protocol", h.StocktakeProtocolPDF)
	h.printRoute(r, "/inventory/stocktake/{id}/documents/{att}", h.StocktakeDocumentFile)

	r.Get("/bm", h.BMPage)                                // Betriebsmittelausgabe (bm.go)
	r.Post("/bm/issue", h.BMBookWeb("issue"))             // Ausgabe an eine Person
	r.Post("/bm/return", h.BMBookWeb("return"))           // Rückgabe
	r.Post("/bm/correct", h.BMCorrectWeb)                 // Person, Kostenstelle, Anlage berichtigen (bm_correct.go)
	r.Post("/bm/move", h.BMMoveWeb)                       // Zugang/Abgang ohne Person
	r.Post("/bm/point", h.BMPointWeb)                     // Ausgabestelle ein/aus
	r.Post("/bm/loan/extend", h.BMLoanExtendWeb)          // Rückgabedatum verlängern (bm_loan.go)
	r.Post("/bm/loan/loss", h.BMLoanLossWeb)              // Bruch oder Schwund ausbuchen
	r.Post("/bm/loan/revoke", h.BMLoanRevokeWeb)          // Ausbuchung aufheben
	r.Post("/bm/responsible", h.BMResponsibleWeb)         // verantwortliche Person der Ausgabestelle
	r.Post("/bm/part/{id}/returnable", h.BMReturnableWeb) // Haken „Rücknahme“
	r.Post("/bm/store", h.BMStoreWeb)                     // Terminal-Lager festlegen (bm_terminal.go)
	r.Post("/bm/store/delete", h.BMStoreDeleteWeb)        // Terminal-Lager aufheben
	r.Post("/bm/levels", h.BMLevelsWeb)                   // Mindest- und Höchstbestand
	r.Post("/bm/terminal", h.BMTerminalWeb)               // Terminal einem Terminal-Lager zuordnen
	r.Post("/bm/person", h.BMPersonWeb)                   // Person über Namen oder Karte suchen (Karte nie in der Adresse)
	r.Post("/bm/reserve", h.BMReserveWeb)                 // Reservierung (bm_kiosk.go, 0.82.141)
	r.Post("/bm/reservation/cancel", h.BMReservationCancelWeb)
	r.Post("/bm/order/create", h.BMOrderCreateWeb)   // Bestellung beim Zentrallager (bm_orders.go)
	r.Post("/bm/order/approve", h.BMOrderApproveWeb) // freigeben und reservieren
	r.Post("/bm/order/cancel", h.BMOrderCancelWeb)
	r.Post("/bm/order/book", h.BMOrderBookWeb) // umbuchen
	r.Post("/bm/settings", h.BMSettingsWeb)            // Tage bis zum Verfall
	r.Get("/inventory/lookup", h.InventoryLookupWeb)   // Barcode → Teil
	r.Get("/scan", h.ScanWeb)                          // Widget „Scannen“: Code → Anlage, Teil, Kanban (scan.go)
	r.Get("/inventory/booking/refs", h.BookingRefsWeb) // offene Vorgänge für Ausbuchung/Reservierung
	// Labor: Prüfpläne, Prüfaufträge, Werte, Bewertung, Protokoll (lab*.go; Rechte je Route in perm_gate.go)
	r.Get("/lab", h.LabPage)
	r.Get("/lab/new", h.LabNewPage)
	r.Post("/lab", h.LabCreateWeb)
	r.Get("/lab/apply", h.LabApplyPage)
	r.Post("/lab/apply", h.LabApplyWeb)
	r.Get("/protocols", h.ProtocolList)
	r.Get("/protocols/new", h.ProtocolNew)
	r.Post("/protocols", h.ProtocolCreate)
	r.Post("/protocols/bulk", h.ProtocolBulk)
	h.printRoute(r, "/protocols/druck", h.ProtocolBulkPrint)
	r.Get("/protocols/automatik", h.ProtocolAutomatik)
	r.Post("/protocols/automatik", h.ProtocolAutomatikSave)
	r.Get("/protocols/zeitplan", h.ProtocolSchedules)
	r.Post("/protocols/zeitplan", h.ProtocolScheduleSave)
	r.Post("/protocols/zeitplan/{id}/delete", h.ProtocolScheduleDelete)
	r.Get("/protocols/trigger", h.ProtocolTriggers)
	r.Post("/protocols/trigger", h.ProtocolTriggerSave)
	r.Post("/protocols/trigger/{id}/delete", h.ProtocolTriggerDelete)
	r.Get("/protocols/{id}", h.ProtocolDetail)
	h.printRoute(r, "/protocols/{id}/pdf", h.ProtocolPDF)
	r.Post("/protocols/{id}/release", h.ProtocolRelease)
	r.Post("/protocols/{id}/send", h.ProtocolSend)
	r.Post("/protocols/{id}/regenerate", h.ProtocolRegenerate)
	r.Post("/protocols/{id}/texts", h.ProtocolTexts)
	r.Post("/protocols/{id}/new-version", h.ProtocolNewVersion)
	r.Post("/protocols/{id}/delete", h.ProtocolDelete)
	// Formulare und Dokumente (documents.go)
	r.Get("/documents", h.DocumentList)
	// Bereich Design (design_workplace.go, design_assets.go): Arbeitsplatz, Prüfseite des Kerns, Bild-Assets der Dokumente
	r.Get("/design", h.DesignWorkplace)
	r.Get("/design/check", h.DesignCheck)
	r.Get("/design/import", h.DesignImportPage) // Folien, Bausteine, Formatvorlagen und Schriften einlesen (design_import.go)
	r.Post("/design/restore-shipped", h.DesignRestoreShipped) // design_restore.go
	r.Post("/design/import/pack", h.DesignImportPack)
	r.Post("/design/import/font", h.DesignImportFont)
	r.Post("/design/import/fonts/{id}/active", h.DesignImportFontActive)
	r.Post("/design/import/fonts/{id}/delete", h.DesignImportFontDelete)
	r.Post("/design/import/library/{id}/delete", h.DesignImportLibraryDelete)
	r.Get("/design/d/{id}/export", h.DesignSlideExport) // Folie als Designpaket herunterladen
	r.Post("/design/d/{id}/block", h.DesignSlideBlock)  // Baustein der Bibliothek in die Folie holen
	r.Post("/design/migrate", h.DesignMigrate)            // Bestandsmigration: Vorlagen ins neue Format übernehmen (design_migrate.go)
	r.Post("/design/migrate/force", h.DesignMigrateForce) // Trotzdem umwandeln: nur nach Vorschau der Abweichungen und mit Bestätigung
	r.Post("/design/migrate/hide", h.DesignMigrateHide)   // Schalter „Alte Editoren ausblenden“ (nur wenn alles migriert und aktiv)
	r.Post("/design/d/{id}/assets", h.DesignAssetUpload)
	r.Get("/design/assets/{id}", h.DesignAssetFile)
	r.Get("/design/d/{id}/edit", h.DesignEdit)                   // Zeichenfläche je Art: Folie (design_slide.go) oder Etikett (design_label.go)
	r.Post("/design/d/{id}/label-save", h.DesignLabelSave)       // Profil Etikett: speichern (neue Revision)
	r.Post("/design/d/{id}/label-preview", h.DesignLabelPreview) // Profil Etikett: Vorschau je Drucker
	r.Post("/design/d/{id}/draft", h.DesignDraftNew)             // Entwurf anlegen und öffnen (design_draft.go)
	r.Post("/design/d/{id}/signature-preview", h.DesignSignaturePreview) // Vorschau der E-Mail-Signatur (mail_signature.go)
	r.Post("/design/d/{id}/doc-save", h.DesignDocSave)           // Profil Protokoll, Schein, Mail, Plan: Entwurf speichern (design_doc.go)
	r.Post("/design/d/{id}/form-save", h.DesignFormSave)         // Profil Formular: Entwurf speichern (design_form.go)
	r.Post("/design/d/{id}/brand-image", h.DesignBrandImage)     // Firmenlogo/Anmelde-Hintergrund als Bild des Dokuments (design_insert.go)
	r.Get("/design/d/{id}/images", h.DesignImages)               // Bildauswahl: Liste (Firmenlogos, Bilder der Dokumente, Anhänge; design_images.go)
	r.Get("/design/d/{id}/image", h.DesignImageFile)             // Bildauswahl: Vorschau eines Bildes (nur was die Person sehen darf)
	r.Post("/design/d/{id}/image-use", h.DesignImageUse)         // Bildauswahl: Bild als Bild des Dokuments übernehmen
	r.Post("/design/d/{id}/insert-ai", h.DesignInsertAI)         // Einfügen-Leiste: KI-Vorschlag aus Katalog und Objektarten (design_insert.go)
	r.Post("/design/d/{id}/save", h.DesignSlideSave)             // Folie speichern (neue Revision)
	r.Post("/design/d/{id}/duplicate", h.DesignSlideDuplicate)
	r.Get("/design/d/{id}/pick", h.DesignSlidePick)        // Datenobjekte: Auswahl der Quellen (design_slide_data.go)
	r.Post("/design/d/{id}/preview", h.DesignSlidePreview) // Datenobjekte: echte Werte für die Zeichenfläche
	r.Post("/design/slides/new", h.DesignSlideNew)         // neue eigene Folie aus einer Vorlage
	r.Get("/forms", h.FormFillList)
	r.Get("/forms/instances", h.FormInstList)
	r.Get("/forms/instances/{id}", h.FormInstPage)
	r.Post("/forms/instances/{id}/save", h.FormInstSave)
	r.Post("/forms/instances/{id}/sign", h.FormInstSign)
	r.Post("/forms/instances/{id}/discard", h.FormInstDiscard)
	r.Post("/forms/instances/{id}/void", h.FormInstVoid)
	h.printRoute(r, "/forms/instances/{id}/pdf", h.FormInstPDFFile)
	r.Get("/forms/instances/{id}/att/{att}", h.FormInstAttFile)
	r.Get("/forms/{id}/new", h.FormFillNew)
	r.Post("/forms/{id}/start", h.FormFillStart)
	r.Post("/documents", h.DocumentCreate)
	r.Get("/documents/settings", h.DocumentSettings)
	r.Post("/documents/settings", h.DocumentSettings)
	r.Get("/documents/{id}", h.DocumentDetail)
	r.Post("/documents/{id}/delete", h.DocumentDelete)
	r.Post("/documents/{id}/derive", h.DocumentDerive)
	r.Post("/documents/{id}/publish", h.DocumentPublish)
	r.Post("/documents/{id}/default", h.DocumentDefault)
	r.Post("/documents/{id}/base-check", h.DocumentBaseCheck)
	r.Post("/documents/{id}/exceptions", h.DocumentExceptionRequest)
	r.Post("/documents/{id}/exceptions/{eid}/decide", h.DocumentExceptionDecide)
	r.Post("/documents/{id}/exceptions/{eid}/revoke", h.DocumentExceptionRevoke)
	r.Post("/documents/{id}/revisions", h.DocumentNewRevision)
	h.printRoute(r, "/documents/{id}/revisions/{rev}/preview.pdf", h.DocumentPreview)
	// Weitere Dokumentarten (D8, forms_scheine.go): PDF beim Abruf, Recht „Formulare drucken“ plus Sicht auf den Datensatz
	h.printRoute(r, "/forms/ausgabeschein/bm/{id}", h.FormBMIssueWeb)
	h.printRoute(r, "/forms/ausgabeschein/messmittel/{id}", h.FormGaugeIssueWeb)
	h.printRoute(r, "/forms/arbeitsschein/{kind}/{id}", h.FormWorkOrderWeb)
	h.printRoute(r, "/forms/pruefprotokoll/{id}/{oid}/{lid}", h.FormInspectionWeb)
	r.Get("/documents/{id}/revisions/{rev}/edit", h.DocumentEdit)
	r.Post("/documents/{id}/revisions/{rev}/edit", h.DocumentEdit)
	r.Post("/documents/{id}/revisions/{rev}/submit", h.DocumentSubmit)
	r.Post("/documents/{id}/revisions/{rev}/return", h.DocumentReturn)
	r.Post("/documents/{id}/revisions/{rev}/release", h.DocumentRelease)
	r.Post("/documents/{id}/revisions/{rev}/submit-release", h.DocumentSubmitRelease) // Entwurf einreichen und freigeben in einem Schritt
	r.Post("/documents/{id}/revisions/{rev}/delete", h.DocumentDeleteRevision)
	r.Get("/lab/plans", h.LabPlansPage)
	r.Get("/lab/plans/new", h.LabPlanPage)
	r.Post("/lab/plans", h.LabPlanSaveWeb)
	r.Get("/lab/plans/{id}", h.LabPlanPage)
	r.Get("/lab/plans/{id}/brief", h.LabPlanBrief)
	r.Post("/lab/plans/{id}/edit", h.LabPlanSaveWeb)
	r.Post("/lab/plans/{id}/delete", h.LabPlanDeleteWeb)
	r.Get("/lab/{id}", h.LabOrderPage)
	r.Get("/lab/{id}/brief", h.LabBrief)
	r.Post("/lab/{id}/accept", h.LabAcceptWeb)
	r.Post("/lab/{id}/decline", h.LabDeclineWeb)
	r.Post("/lab/{id}/deliver", h.LabDeliverWeb)
	r.Post("/lab/{id}/recheck", h.LabRecheckWeb)
	r.Post("/lab/{id}/ticket", h.LabTicketWeb)
	r.Get("/infrastructure/{id}/labor", h.InfraLabWeb) // Reiter „Laborprüfungen“
	r.Post("/lab/{id}/values", h.LabValuesWeb)
	r.Post("/lab/{id}/import", h.LabImportWeb)
	r.Post("/lab/{id}/import/apply", h.LabImportApplyWeb)
	r.Post("/lab/{id}/propose", h.LabProposeWeb)
	r.Post("/lab/{id}/evaluate", h.LabEvaluateWeb)
	r.Post("/lab/{id}/approve", h.LabApproveWeb)
	r.Post("/lab/{id}/reject", h.LabRejectWeb)
	r.Post("/lab/{id}/reopen", h.LabReopenWeb)
	h.printRoute(r, "/lab/{id}/protocol", h.LabProtocolPreview)
	r.Post("/lab/{id}/protocol", h.LabProtocolWeb)
	r.Post("/lab/{id}/delete", h.LabDeleteWeb)
	r.Get("/lab/{id}/files/{aid}", h.LabFileWeb) // Protokoll (privat, nur hier)
	// Einmal-Kennung verbindlich verwerfen („Neue Buchung beginnen“ nach unklarem Ausgang, material_book.go)
	r.Post("/inventory/book/once/close", h.MaterialBookOnceCloseWeb)
	r.Post("/inventory/stocktake/{id}/counts", h.StocktakeCountsWeb)
	r.Post("/inventory/stocktake/{id}/items", h.StocktakeItemsWeb)
	r.Post("/inventory/stocktake/{id}/book", h.StocktakeBookWeb)
	r.Post("/inventory/stocktake/{id}/cancel", h.StocktakeCancelWeb)

	// Protokoll einer Altinventur nachträglich (FE-34), unterschriebener Scan
	r.Post("/inventory/stocktake/{id}/protocol", h.StocktakeProtocolCreate)
	r.Post("/inventory/stocktake/{id}/scan", h.StocktakeScanUpload)

	r.Post("/inventory/stocktake/{id}/confirm", h.StocktakeConfirmWeb)
	r.Post("/inventory/stocktake/{id}/reverse", h.StocktakeReverseWeb)
	r.Post("/inventory/scan/{kind:delivery|part}", h.InventoryScanUploadWeb)
	r.Get("/inventory/scan/{id}", h.InventoryScanDetail)
	r.Get("/inventory/scan/{id}/file/{n}", h.InventoryScanFile) // Foto/PDF des Scans: nur mit Teile-Recht (nie unter /uploads)
	r.Post("/inventory/scan/{id}/apply", h.InventoryScanApplyWeb)
	r.Post("/inventory/scan/{id}/create", h.InventoryScanCreatePartWeb)
	r.Post("/inventory", h.CreatePart)
	r.Get("/inventory/labels", h.PartLabelsPage)
	r.Post("/inventory/labels/print", h.PartLabelsPrintWeb)
	r.Get("/inventory/labels/designer", h.LabelDesignerLegacyWeb) // alte Adresse
	// Etiketten-Designer: Vorlagen (label_templates_web.go, label_designer.go)
	r.Get("/labels/designer", h.LabelTemplatesPage)
	r.Post("/labels/designer", h.LabelTemplateCreateWeb)
	r.Get("/labels/designer/{id}", h.LabelDesignerPage)
	r.Post("/labels/designer/{id}/save", h.LabelTemplateSaveWeb)
	r.Post("/labels/designer/{id}/rename", h.LabelTemplateRenameWeb)
	r.Post("/labels/designer/{id}/default", h.LabelTemplateDefaultWeb)
	r.Post("/labels/designer/{id}/clear-size", h.LabelTemplateClearSizeWeb)
	r.Post("/labels/designer/{id}/delete", h.LabelTemplateDeleteWeb)
	r.Get("/druck/stand", h.PrintStateWeb)     // Stand des eigenen Druckauftrags (print_job.go)
	r.Post("/druck/verwerfen", h.PrintDropWeb) // eigenen, nicht angekommenen Druckauftrag verwerfen
	// Druckerintegration (printers.go)
	r.Get("/admin/printers", h.PrintersPage)
	r.Post("/admin/printers", h.PrinterSaveWeb)
	r.Post("/admin/printers/{id}/delete", h.PrinterDeleteWeb)
	r.Post("/admin/printers/{id}/default", h.PrinterDefaultWeb)
	r.Post("/admin/printers/{id}/check", h.PrinterCheckWeb)
	r.Post("/admin/printers/{id}/client-check", h.PrinterClientCheckWeb)
	r.Post("/admin/printers/{id}/test", h.PrinterTestWeb)
	r.Get("/admin/printers/{id}/dymo-test", h.PrinterDymoTestWeb)
	r.Get("/users/{id}/brief", h.UserBriefWeb)  // Kurzansicht einer Person im neuen Rahmen (people_ribbon.go)
	r.Get("/inventory/{id}/brief", h.PartBrief) // Kurzansicht unter der Zeile im neuen Rahmen (stock_brief.go)
	r.Get("/inventory/{id}", h.PartDetailPage)
	r.Get("/inventory/{id}/image-search", h.PartImageSearchWeb)
	r.Get("/inventory/image-search", h.PartImageSearchWeb) // ohne Teil (Neuanlage aus der Foto-Erkennung)
	r.Post("/inventory/{id}/image", h.PartImageSetWeb)
	r.Get("/inventory/{id}/doc-search", h.PartDocSearchWeb)
	r.Post("/inventory/{id}/documents", h.PartDocTakeWeb)
	r.Post("/inventory/{id}/documents/{att}/refresh", h.PartDocRefreshWeb)
	r.Post("/inventory/{id}/master", h.PartMasterSaveWeb)
	r.Get("/inventory/{id}/booking", h.PartBookingRedirect) // alte Adresse (Etiketten-QR) → Material buchen (material_book.go)
	r.Post("/inventory/{id}/kanban", h.PartKanbanSaveWeb)
	r.Post("/inventory/{id}/used-in", h.PartUsedInSaveWeb) // Anlagen am Ersatzteil eintragen (asset_links_part.go)
	// Beschaffung & Einkauf: Kanban, Bestellvorschlag, Rahmenverträge (kanban.go, procurement.go)
	r.Get("/procurement", h.ProcurementPage)
	r.Post("/procurement/order", h.ProcurementOrderWeb)
	r.Post("/procurement/cards/{id}/{action}", h.KanbanCardActionWeb)
	r.Get("/procurement/kanban/{id}/print", h.KanbanPrintPage)
	r.Post("/procurement/kanban/{id}/print", h.KanbanPrintDirectWeb)
	r.Get("/procurement/contracts/{id}", h.ContractPage)
	r.Post("/procurement/contracts/{id}", h.ContractSaveWeb)
	r.Post("/procurement/contracts/{id}/delete", h.ContractDeleteWeb)
	r.Post("/procurement/contracts/{id}/items", h.ContractItemSaveWeb)
	r.Post("/procurement/contracts/{id}/items/{item}/delete", h.ContractItemDeleteWeb)
	r.Get("/k/{id}", h.KanbanCardPage) // Ziel des QR-Codes auf der Kanban-Karte
	// Bestellvorgänge: Angebot → Bestellung → AB → Lieferung → Rechnung OK (purchases.go)
	r.Get("/purchases", h.PurchasesPage)
	r.Post("/purchases", h.PurchaseCreateWeb)
	r.Get("/purchases/{id}", h.PurchaseDetailPage)
	r.Post("/purchases/{id}", h.PurchaseSaveWeb)
	r.Post("/purchases/{id}/delivery", h.PurchaseDeliveryWeb)
	r.Post("/purchases/{id}/invoice", h.PurchaseInvoiceWeb)
	r.Post("/purchases/{id}/delete", h.PurchaseDeleteWeb)
	r.Get("/tasks", h.TasksPage)
	r.Get("/tasks/{id}", h.seenOnOpen("task", h.TaskDetail))
	r.Post("/tasks/{id}/delete-web", h.TaskDeleteWeb) // endgültig, nur Bereichsadministrator (work_delete_web.go)
	r.Post("/tasks/{id}/time/start", h.TaskStartTime)
	r.Get("/projects", h.ProjectsPage)
	r.Get("/projects/{id}", h.ProjectDetail)
	r.Post("/projects/{id}/status", h.ProjectStatusWeb) // nur der Status (project_status_web.go)
	r.Post("/projects/{id}/delete-web", h.ProjectDeleteWeb) // endgültig, nur Bereichsadministrator (work_delete_web.go)
	r.Get("/projects/{id}/brief", h.ProjectBriefWeb)
	r.Post("/projects/{id}/infrastructure", h.ProjectInfraWeb) // nur die Anlage des Projekts (projects_handler.go)
	h.maintenanceRoutes(r)                                     // Wartung (maintenance_web.go)
	h.overhaulRoutes(r)                                        // Generalüberholung: Wartung–Projekt (overhaul.go)
	h.budgetRoutes(r)                                          // Generalüberholung: Projektbudget (project_budget.go)
	h.resourceRoutes(r)                                        // Generalüberholung: Ressourcen (project_resources.go)
	r.Get("/shifts", h.Shifts)                                 // → Planer
	// Mitgliederliste der Projekte (project_members.go)
	r.Post("/projects/{id}/members", h.ProjectMemberAddWeb)
	r.Post("/projects/{id}/members/{uid}/delete", h.ProjectMemberRemoveWeb)
	// Meilensteine der Projekte (milestones.go)
	r.Get("/projects/{id}/milestones", h.MilestonesPaneWeb)
	r.Get("/projects/{id}/milestones/{mid}/brief", h.MilestoneBriefWeb)
	r.Post("/projects/{id}/milestones", h.MilestoneCreateWeb)
	r.Post("/projects/{id}/milestones/board", h.MilestoneBoardWeb)
	r.Post("/projects/{id}/milestones/{mid}", h.MilestoneUpdateWeb)
	r.Post("/projects/{id}/milestones/{mid}/status", h.MilestoneStatusWeb)
	r.Post("/projects/{id}/milestones/{mid}/move", h.MilestoneMoveWeb)
	r.Post("/projects/{id}/milestones/{mid}/delete", h.MilestoneDeleteWeb)
	// Zeitplan und verknüpfte Aufgaben (project_plan.go)
	r.Get("/projects/{id}/plan", h.ProjectPlanWeb)
	r.Post("/projects/{id}/milestones/{mid}/tasks", h.MilestoneTasksWeb)
	// Planer: Schichtplan, Urlaub & Abwesenheit, Wartungsplanung, Modelle & Vorlagen (planner*.go)
	r.Get("/planner", h.PlannerPage)
	h.printRoute(r, "/planner/pdf", h.PlannerShiftPDF)
	r.Get("/calendar", h.CalendarPage) // Kalender-Dashboard (calendar_board.go)
	// Managementsysteme: gelenkte Dokumente (ms.go)
	// E-Mail-Eingang (mailin_web.go)
	r.Get("/mailin", h.MailinPage)
	r.Get("/mailin/settings", h.MailinSettingsPage)
	r.Post("/mailin/settings", h.MailinSettingsSave)
	r.Post("/mailin/settings/{id}/check", h.MailinSettingsAction("check"))
	r.Post("/mailin/settings/{id}/poll", h.MailinSettingsAction("poll"))
	r.Post("/mailin/settings/{id}/testmail", h.MailinSettingsAction("testmail"))
	r.Post("/mailin/settings/{id}/delete", h.MailinSettingsAction("delete"))
	r.Post("/mailin/settings/keep", h.MailinKeepSave)
	r.Post("/mailin/settings/purge", h.MailinPurgeNow)
	r.Post("/mailin/settings/blocked", h.MailinBlockAdd)
	r.Post("/mailin/settings/blocked/delete", h.MailinBlockDelete)
	r.Get("/mailin/{id}/attachment/{aid}", h.MailinAttachment)
	r.Post("/mailin/{id}/ticket", h.MailinDecide("ticket"))
	r.Post("/mailin/{id}/fault", h.MailinDecide("fault"))
	r.Post("/mailin/{id}/discard", h.MailinDecide("discard"))
	r.Post("/mailin/{id}/block", h.MailinDecide("block"))
	r.Post("/mailin/{id}/blockdomain", h.MailinDecide("blockdomain"))
	r.Post("/mailin/{id}/comment", h.MailinDecide("comment"))
	r.Get("/rechtsquellen", h.LegalPage) // Wissen › Rechtsquellen (legal.go)
	r.Post("/rechtsquellen", h.LegalSaveWeb)
	r.Post("/rechtsquellen/{id}", h.LegalSaveWeb)
	r.Post("/rechtsquellen/{id}/delete", h.LegalDeleteWeb)
	r.Post("/rechtsquellen/{id}/geprueft", h.LegalCheckedWeb) // Aktualisierung (legal_updates.go)
	r.Post("/rechtsquellen/pruefung", h.LegalAutoWeb)
	r.Get("/rechtsquellen/druck", h.LegalPrintPage) // Rechtskataster (legal_register.go, legal_duties.go, legal_apply.go)
	r.Post("/rechtsquellen/{id}/gilt", h.LegalAppliesWeb)
	r.Post("/rechtsquellen/pflicht", h.LegalDutySaveWeb)
	r.Post("/rechtsquellen/pflicht/{id}", h.LegalDutySaveWeb)
	r.Post("/rechtsquellen/pflicht/{id}/bestaetigen", h.LegalDutyConfirmWeb)
	r.Post("/rechtsquellen/pflicht/{id}/delete", h.LegalDutyDeleteWeb)
	r.Get("/rechtsquellen/pflicht/{id}/anwenden", h.LegalApplyPage)
	r.Post("/rechtsquellen/pflicht/{id}/anwenden", h.LegalApplyWeb)
	r.Get("/rechtsquellen/betrieb", h.LegalCompanyListPage) // betriebliche Pflichten (legal_company*.go)
	r.Post("/rechtsquellen/betrieb", h.LegalCompanySaveWeb)
	r.Get("/rechtsquellen/betrieb/neu", h.LegalCompanyNewPage)
	r.Get("/rechtsquellen/betrieb/{id}", h.LegalCompanyPage)
	r.Post("/rechtsquellen/betrieb/{id}", h.LegalCompanySaveWeb)
	r.Post("/rechtsquellen/betrieb/{id}/bestaetigen", h.LegalCompanyConfirmWeb)
	r.Post("/rechtsquellen/betrieb/{id}/erledigt", h.LegalCompanyDoneWeb)
	r.Post("/rechtsquellen/betrieb/{id}/nachweis/{log}", h.LegalCompanyProofFileWeb)
	r.Get("/rechtsquellen/betrieb/{id}/datei/{aid}", h.LegalCompanyFileWeb)
	r.Post("/rechtsquellen/betrieb/{id}/beenden", h.LegalCompanyEndWeb)
	r.Post("/rechtsquellen/betrieb/{id}/wieder", h.LegalCompanyResumeWeb)
	r.Post("/rechtsquellen/betrieb/{id}/delete", h.LegalCompanyDeleteWeb)
	r.Post("/rechtsquellen/pflichtvorschlag/uebernehmen", h.LegalSuggestionAcceptWeb)
	r.Post("/rechtsquellen/pflichtvorschlag/verwerfen", h.LegalSuggestionRejectWeb)
	r.Post("/rechtsquellen/vorschlag/{id}/uebernehmen", h.LegalProposalAcceptWeb)
	r.Post("/rechtsquellen/vorschlag/{id}/verwerfen", h.LegalProposalRejectWeb)
	r.Get("/ms", h.MSListPage)
	r.Post("/ms", h.MSCreateWeb)
	r.Post("/ms/systems", h.MSSystemWeb)
	r.Get("/ms/{id}", h.MSDocPage)
	r.Post("/ms/{id}/{action}", h.MSActionWeb)
	r.Post("/planner/shifts/cell", h.PlannerCellWeb)
	r.Post("/planner/shifts/copy-week", h.PlannerCopyWeekWeb)
	r.Get("/planner/grid-view", h.ShiftGridWeb)        // Schichtplan-Raster fürs Dashboard-Widget (shift_grid.go)
	r.Post("/planner/grid/move", h.PlannerGridMoveWeb) // Eintrag ziehen: verschieben/kopieren (planner_duties.go)
	r.Post("/planner/grid/fill", h.PlannerGridFillWeb) // Eintrag am Rand über weitere Tage ziehen
	r.Post("/planner/duties/cell", h.PlannerDutyCellWeb)
	r.Post("/planner/externals", h.PlannerExternalSaveWeb) // freie Einträge (planner_external.go)
	r.Post("/planner/externals/delete", h.PlannerExternalDeleteWeb)
	r.Post("/planner/externals/move", h.PlannerExternalMoveWeb)
	r.Post("/planner/externals/fill", h.PlannerExternalFillWeb)
	r.Post("/planner/absences/{id}/extend", h.PlannerAbsenceExtendWeb) // im Kalender am Rand ziehen
	r.Post("/calendar/move", h.CalendarMoveWeb)                        // Fälligkeit im Kalender verschieben
	r.Post("/planner/duty-types/{id}", h.PlannerDutyTypeSaveWeb)
	r.Post("/planner/duty-types/{id}/delete", h.PlannerDutyTypeDeleteWeb)
	r.Post("/planner/absences", h.PlannerAbsenceCreateWeb)
	r.Post("/planner/absences/{id}/decide", h.PlannerAbsenceDecideWeb)
	r.Post("/planner/absences/{id}/cancel", h.PlannerAbsenceCancelWeb)
	r.Post("/planner/entitlements", h.PlannerEntitlementWeb)
	r.Post("/planner/maintenance/{id}", h.PlannerMaintSaveWeb)
	r.Post("/planner/maintenance-visits/{id}", h.PlannerVisitSaveWeb) // geplanter Termin (maintenance.edit am Plan)
	r.Post("/planner/templates/{key}/apply", h.PlannerTemplateApplyWeb)
	r.Post("/planner/models/{id}", h.PlannerModelSaveWeb)
	r.Post("/planner/models/{id}/delete", h.PlannerModelDeleteWeb)
	r.Post("/planner/models/{id}/shifts", h.PlannerShiftAddWeb)
	r.Post("/planner/shift-defs/{id}", h.PlannerShiftSaveWeb)
	r.Post("/planner/patterns/{id}", h.PlannerPatternSaveWeb)
	r.Post("/planner/plans/generate", h.PlannerGenerateWeb)
	r.Post("/planner/plans/{id}/{action}", h.PlannerPlanActionWeb)
	r.Post("/planner/settings", h.PlannerSettingsWeb)
	r.Post("/planner/closures", h.PlannerClosureWeb)
	r.Post("/planner/closures/{day}/delete", h.PlannerClosureWeb)
	r.Get("/lageplan/daten", h.SitePlanData)      // Lageplan-Auswahl (siteplan_web.go)
	r.Get("/lageplan/bild/{id}", h.SitePlanImage)
	h.sitePlanRoutes(r) // Editor (siteplan_edit.go)
	r.Get("/infrastructure", h.Infrastructure)
	r.Get(chamberStatsURL, h.ChamberStatsWeb) // Statistik Trockenkammern (chamber_stats.go)
	r.Get(equipmentURL, h.EquipmentWeb)        // Bereich Betriebsmittel (equipment_web.go)
	r.Get(equipmentDeadlinesURL, h.EquipmentDeadlinesWeb)
	r.Get(equipmentCaptureURL, h.EquipmentCaptureWeb) // Tanken und Zählerstände (equipment_capture.go)
	r.Post(equipmentCaptureURL, h.EquipmentCaptureSaveWeb)
	r.Get(equipmentReadingsURL, h.EquipmentReadingsWeb) // Erfasste Werte (equipment_readings.go)
	r.Post(equipmentReadingsURL+"/{rid}/ungueltig", h.EquipmentReadingVoidWeb)
	// Verschobene Fälligkeiten (duedate_web.go)
	r.Get(duedateURL, h.DueShiftsWeb)
	r.Post("/faelligkeiten/{kind}/{id}/{action}", h.dueShiftAction)
	// Anlagen-Schnellübersicht (plant_watch.go)
	r.Get("/plant-watch", h.PlantWatchWeb)
	// VPN ins Maschinennetz: eigene Geräte (vpn.go); Verwaltung unter Server-Einstellungen
	r.Get("/vpn", h.VPNPage)
	r.Post("/vpn/peers", h.VPNCreateWeb)
	r.Get("/vpn/peers/{id}/config", h.VPNConfigWeb)
	r.Post("/vpn/peers/{id}/revoke", h.VPNRevokeWeb)
	r.Post("/vpn/peers/{id}/toggle", h.VPNToggleWeb) // aktivieren/deaktivieren (vpn_status.go)
	r.Get("/vpn/status", h.VPNStatusWeb)
	r.Get("/plant-watch/{id}/cards", h.PlantWatchCardsWeb)
	r.Get("/plant-watch/{id}/handshakes", h.PlantWatchHandshakesWeb) // nur Handshake-Zeilen (htmx, alle 10 s, out of band)
	r.Post("/plant-watch", h.PlantWatchSaveWeb)
	r.Post("/plant-watch/{id}", h.PlantWatchSaveWeb)
	r.Post("/plant-watch/{id}/delete", h.PlantWatchDeleteWeb)
	r.Post("/plant-watch/{id}/toggle", h.PlantWatchToggleWeb)
	r.Post("/plant-watch/{id}/nok", h.PlantWatchNOKWeb)                 // nOK melden → Ticket (plant_watch_nok.go)
	r.Post("/plant-watch/{id}/responsible", h.PlantWatchResponsibleWeb) // „Zuständig“ der Anlage wählen
	r.Get("/infrastructure/{id}", h.InfraDetail)
	r.Get("/infrastructure/{id}/brief", h.InfraBrief)          // Kurzansicht der Liste (infra_tree.go)
	r.Get("/infrastructure/{id}/gauges", h.InfraGaugesWeb)     // Reiter „Messmittel“ (gauges_detail.go)
	r.Get("/infrastructure/{id}/readings", h.InfraReadingsWeb) // Reiter „Messwerte“ (readings_web.go)
	r.Get("/infrastructure/{id}/readings/csv", h.InfraReadingsCSV)
	r.Post("/infrastructure/{id}/readings", h.InfraReadingSaveWeb)
	r.Post("/infrastructure/{id}/fuel", h.InfraFuelSaveWeb) // Tanken (fuel_web.go)
	r.Post("/infrastructure/{id}/readings/{rid}/void", h.InfraReadingVoidWeb)
	r.Get("/readings/import", h.ReadingsFilePage) // Messwerte aus Datei (readings_file.go)
	r.Get("/readings/import/template", h.ReadingsFileTemplate)
	r.Get("/readings/import/errors", h.ReadingsFileErrors)
	r.Post("/readings/import/preview", h.ReadingsFilePreviewWeb)
	r.Post("/readings/import/apply", h.ReadingsFileApplyWeb)
	r.Post("/infrastructure/{id}/measures/{field}", h.InfraMeasureSaveWeb)
	r.Post("/infrastructure/{id}/measures/{field}/images", h.InfraMeasureImageUploadWeb) // Vergleichsbilder (measure_images.go)
	r.Post("/infrastructure/{id}/measures/{field}/images/{aid}", h.InfraMeasureImageCaptionWeb)
	r.Post("/infrastructure/{id}/measures/{field}/images/{aid}/delete", h.InfraMeasureImageDeleteWeb)
	r.Post("/infrastructure/{id}/measures-add", h.InfraMeasureAddWeb)
	r.Post("/infrastructure/{id}/measures-new", h.InfraMeasureNewWeb)
	r.Post("/infrastructure/{id}/sources/{field}", h.InfraSourceSaveWeb) // Quelle der Messgröße (measure_sources.go)
	r.Get("/infrastructure/{id}/sources/{field}/preview", h.InfraSourcePreviewWeb)
	r.Post("/infrastructure/{id}/sources/{field}/decide", h.InfraSourceDecideWeb)
	r.Post("/core/fieldsets/fields/{fieldId}/measure", h.FieldMeasureSaveWeb)
	r.Post("/core/fieldsets/measure-group", h.ReadingsGroupSaveWeb)
	r.Get("/maintenance/measure-fields", h.MeasureFieldsAPI)
	r.Get("/infrastructure/{id}/esppdh", h.InfraESPPDHWeb) // Reiter „ESPPDH“ (htmx, alle 10 s)
	r.Get("/infrastructure/company", h.CompanyPanelWeb)    // Reiter „Firma“: Firmenstammdaten
	r.Post("/infrastructure/company", h.CompanySaveWeb)
	r.Post("/infrastructure/company/fiscal", h.CompanyFiscalSaveWeb) // Geschäftsjahr-Beginn
	r.Post("/infrastructure/company/imprint", h.CompanyImprintSaveWeb) // Impressum: öffentlich zeigen, Quellcode
	h.hmiRoutes(r)                                                   // HMI-Fernzugriff (VNC) aus der Anlage
	h.kioskRoutes(r)                                                 // Kiosk-Terminals: HMI am Terminal zeigen (kiosk_terminals.go)
	h.terminalRoutes(r)                                              // Anlagenterminal: Schoner, Störungsinfo, Neu (terminal_page.go)
	r.Post("/infrastructure/{id}/edit", h.InfraUpdate)               // FIX: war PUT, wird von Cloudflare/Nginx blockiert
	r.Get("/infrastructure/{id}/history", h.InfraHistoryWeb)
	r.Get("/infrastructure/{id}/history.csv", h.InfraHistoryCSV)
	r.Get("/infrastructure/{id}/records", h.InfraRecordsWeb)
	r.Get("/infrastructure/{id}/parts-tab", h.InfraPartsTab)            // Reiter „Ersatzteile“: Stücklisten und bisher verwendete Teile (infra_parts_tab.go)
	r.Post("/infrastructure/{id}/parts-confirm", h.InfraPartConfirmWeb) // Teil als Originalteil/Alternativartikel bestätigen
	r.Get("/infrastructure/{id}/bm-tab", h.InfraBMTab)                  // Reiter „Betriebsmittel“: Ausgaben, Rückgaben, Schwund (infra_bm_tab.go)
	r.Get("/infrastructure/{id}/documents", h.InfraDocsWeb)
	r.Post("/infrastructure/{id}/comments", h.InfraCommentAddWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/edit", h.InfraCommentEditWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/pin", h.InfraCommentPinWeb)
	r.Post("/infrastructure/{id}/comments/{commentId}/delete", h.InfraCommentDeleteWeb)
	r.Post("/infrastructure", h.InfraCreate)
	r.Post("/infrastructure/bulk", h.InfraBulkWeb)
	r.Post("/infrastructure/{id}/copy", h.InfraCopyWeb)
	r.Post("/infrastructure/{id}/move", h.InfraMoveWeb)               // per Ziehen umhängen (tree_move.go)
	r.Get("/infrastructure/{id}/parts-search", h.InfraPartsSearchWeb) // Ersatzteile am Gerät eintragen (asset_links_web.go)
	r.Post("/infrastructure/{id}/links", h.InfraLinksWeb)             // Standort und Zugehörigkeit (asset_links_web.go)
	r.Post("/infrastructure/{id}/hoses", h.InfraHosesCreateWeb)       // Schläuche erfassen (hoses.go)
	r.Post("/infrastructure/{id}/hose-successor", h.InfraHoseSuccessorWeb)
	// Projektmodus schalten (construction_switch.go): mit PDH_CONSTRUCTION_PREVIEW=0 alle drei 404
	r.Get("/infrastructure/{id}/construction/preview", h.InfraConstructionPreviewWeb)
	r.Post("/infrastructure/{id}/construction", h.InfraConstructionOnWeb)
	r.Post("/infrastructure/{id}/construction/off", h.InfraConstructionOffWeb)
	// Easy-Mode-Meldetexte: Katalog und Zuordnung je Anlage (easy_texts.go)
	r.Post("/infrastructure/easy-texts", h.EasyTextCreateWeb)
	r.Post("/infrastructure/easy-texts/{tid}", h.EasyTextUpdateWeb)
	r.Post("/infrastructure/easy-texts/{tid}/delete", h.EasyTextDeleteWeb)
	r.Post("/infrastructure/easy-texts/{tid}/move", h.EasyTextMoveWeb)
	r.Post("/infrastructure/{id}/easy-texts", h.InfraEasyTextsWeb)
	// Rüstzeiten: Katalog der Gründe und Rüsttasten, Zuordnung und Höchstdauer (setup_catalog.go)
	r.Post("/setup/reasons-web", h.SetupReasonsWeb)
	r.Post("/setup/buttons-web", h.SetupButtonsWeb)
	r.Post("/setup/buttons/{id}/move-web", h.SetupButtonMoveWeb)
	r.Post("/setup/buttons/{id}/delete-web", h.SetupButtonDeleteWeb)
	r.Post("/infrastructure/{id}/setup/start", h.InfraSetupStartWeb) // Rüsten an der Anlage: Recht „Anlage sehen“
	r.Post("/infrastructure/{id}/setup/finish", h.InfraSetupFinishWeb)
	r.Post("/infrastructure/{id}/setup-buttons-web", h.InfraSetupButtonsWeb)
	r.Post("/infrastructure/{id}/setup-max-web", h.InfraSetupMaxWeb)
	r.Post("/core/settings/setup-web", h.SetupSettingsWeb)
	r.Post("/core/settings/downtime-web", h.DowntimeSettingsWeb)
	r.Post("/core/settings/time-web", h.TimeSettingsWeb)
	r.Post("/core/settings/time-factors-web", h.TimeFactorsSettingsWeb)
	// Stillstandsgründe: Katalog und Zuordnung (downtime_catalog.go), Auswertung (downtime_report.go)
	r.Post("/downtime/reasons-web", h.DowntimeReasonsWeb)
	r.Post("/downtime/reasons/{id}/move-web", h.DowntimeReasonMoveWeb)
	r.Post("/infrastructure/{id}/downtime-reasons-web", h.InfraDowntimeReasonsWeb)
	r.Post("/infrastructure/{id}/work-times-web", h.InfraWorkTimesWeb) // Arbeitszeiten (work_times_web.go)
	r.Get("/downtime", h.DowntimePage)
	r.Get("/downtime/{id}/brief", h.DowntimeBriefWeb)
	r.Post("/downtime/{id}/end", h.DowntimeEndWeb)
	// Trockenkammer: Bauteile je Gruppe (chamber.go)
	r.Post("/infrastructure/{id}/components/{kind}", h.ChamberSaveWeb)
	r.Post("/infrastructure/{id}/components/{kind}/count", h.ChamberCountWeb)
	r.Post("/infrastructure/{id}/components/{kind}/{pos}/confirm", h.ChamberConfirmWeb) // nok_component.go
	// Prüfpflichten & Gefährdungsbeurteilungen (infra_obligations.go)
	r.Post("/infrastructure/{id}/obligations", h.InfraObligationSaveWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}", h.InfraObligationSaveWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/done", h.InfraObligationDoneWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/delete", h.InfraObligationDeleteWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/status", h.InfraObligationStatusWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/new-version", h.InfraObligationNewVersionWeb)
	// Dateien an Einträgen und Nachweisen (infra_obligation_files.go) – nur über diese Wege, nie /uploads
	r.Post("/infrastructure/{id}/obligations/{oid}/files", h.InfraObligationFileUploadWeb)
	r.Get("/infrastructure/{id}/obligations/{oid}/files/{aid}", h.InfraObligationFileWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/files/{aid}/delete", h.InfraObligationFileDeleteWeb)
	r.Get("/it", h.ITPage)
	r.Post("/it", h.ITCreate)
	// Netz-Abgleich (it_net_web.go): Seite, Einstellungen, Vorschläge, Schalter am Asset
	r.Get("/it/categories", h.ITCategoriesPage)
	r.Post("/it/categories", h.ITCategoryCreateWeb)
	r.Post("/it/categories/{key}", h.ITCategoryUpdateWeb)
	r.Post("/it/categories/{key}/active", h.ITCategoryActiveWeb)
	r.Post("/it/categories/{key}/delete", h.ITCategoryDeleteWeb)
	r.Get("/it/net", h.ITNetPage)
	r.Post("/it/net/settings", h.ITNetSettingsWeb)
	r.Post("/it/net/run", h.ITNetRunWeb)
	r.Post("/it/net/candidates/adopt", h.ITNetAdoptWeb)
	r.Post("/it/net/candidates/ignore", h.ITNetIgnoreWeb)
	r.Post("/it/net/snmp/targets", h.ITNetSNMPTargetCreateWeb) // Karte „SNMP-Geräte“ (snmp_web.go)
	r.Post("/it/net/snmp/targets/{id}", h.ITNetSNMPTargetUpdateWeb)
	r.Post("/it/net/snmp/targets/{id}/enabled", h.ITNetSNMPTargetEnabledWeb)
	r.Post("/it/net/snmp/targets/{id}/check", h.ITNetSNMPTargetCheckWeb)
	r.Post("/it/net/snmp/targets/{id}/remove", h.ITNetSNMPTargetRemoveWeb)
	r.Post("/it/{id}/net-monitor", h.ITNetMonitorWeb)
	r.Post("/it/{id}/net-detach", h.ITNetDetachWeb)
	r.Post("/it/{id}/net-reattach", h.ITNetReattachWeb)
	r.Post("/it/{id}/net-grace", h.ITNetGraceWeb)
	r.Get("/it/{id}", h.ITDetail)
	// QR-Infoseiten fuer Anlagen und IT-Assets (asset_info.go)
	r.Get("/a/labels", h.AssetLabelsPage)
	r.Post("/a/labels/print", h.AssetLabelsPrintWeb)
	r.Get("/a/labels/bild/{id}", h.AssetLabelImageWeb)
	r.Get("/a/{id}", h.AssetInfoPage)
	r.Post("/a/{id}/report", h.AssetReportWeb) // kurze Meldung im eigenen Namen nach „Scannen“ (scan_widget.go)
	r.Get("/e/{id}", h.EasyPage)               // Easy-Mode: öffentlich (authMiddleware)
	r.Post("/e/{id}/report", h.EasyReportWeb)
	r.With(h.guestWriteGate).Post("/e/{id}/comment", h.EasyCommentWeb) // Kommentar ohne Anmeldung (easy_comment.go)
	r.Post("/e/{id}/setup/start", h.EasySetupStartWeb)                 // Rüsten per Easy-Modus (setup_easy.go)
	r.Post("/e/{id}/setup/finish", h.EasySetupFinishWeb)               // öffentlich wie die Meldungen
	r.Post("/e/{id}/setup/add", h.EasySetupAddWeb)                     // Nachtragen einer beendeten Rüstzeit
	r.Post("/records/{refType}/{id}/it-asset", h.RecordITAssetWeb)
	r.Post("/it/{id}/edit-web", h.ITEditWeb)
	r.Post("/it/{id}/delete-web", h.ITDeleteWeb) // öffnet die Übersicht, nur Bereichsadministrator IT (it_deletion_web.go)
	r.Post("/it/{id}/unmark-web", h.ITUnmarkWeb) // Vormerkung zum Löschen aufheben (it_deletion_marks.go)
	r.Get("/it/loeschungen", h.ITDeletionsPage)
	r.Post("/it/loeschungen", h.ITDeletionNewWeb)
	r.Get("/it/loeschungen/{did}", h.ITDeletionPage)
	r.Post("/it/loeschungen/{did}/start", h.ITDeletionStartWeb)
	r.Post("/it/loeschungen/{did}/mark", h.ITDeletionMarkWeb)
	r.Post("/it/loeschungen/{did}/stop", h.ITDeletionStopWeb)
	r.Post("/it/net/blocked/{bid}/allow", h.ITNetAllowWeb) // gelöschtes Gerät wieder zulassen (it_net_web.go)
	r.Post("/it/{id}/status-web", h.ITStatusWeb) // FIX: war PUT, wird von Cloudflare/Nginx blockiert
	r.Get("/storage", h.StoragePage)
	r.Get("/storage/{id}", h.StorageDetailPage)
	r.Post("/storage", h.StorageCreateRoot)
	r.Post("/storage/{id}/children-web", h.StorageAddChild)
	r.Post("/storage/bulk", h.StorageBulkWeb)
	r.Post("/storage/{id}/copy", h.StorageCopyWeb)
	r.Post("/storage/{id}/move", h.StorageMoveWeb)         // per Ziehen umhängen (tree_move.go)
	r.Post("/storage/{id}/edit-web", h.StorageEditWeb)     // Name, Art, Lage im Baum (storage_edit.go)
	r.Post("/storage/{id}/delete-web", h.StorageDeleteWeb) // löschen bzw. ausblenden
	r.Get("/checklists", h.ChecklistsPage)
	r.Post("/faults/{id}/chat-web", h.FaultChatWeb)
	r.Get("/time/it-assets", h.TimeITAssets) // IT-Assets zum Buchen (zeit_ziele.go)
	r.Get("/time/day", h.TimeDayWeb)         // eigene Einträge und freie Zeit eines Tages (time_day.go)
	r.Get("/time/refs", h.TimeRefsWeb)       // Vorgänge zum Buchen (time_refs.go)
	r.Post("/time/start-web", h.TimeStartWeb)
	r.Post("/time/manual-web", h.TimeManualWeb)
	r.Post("/time/{id}/stop-web", h.TimeStopWeb)
	r.Delete("/time/{id}/delete-web", h.TimeDeleteWeb)
	r.Post("/time/{id}/edit-web", h.TimeEditWeb)
	r.Post("/records/{refType}/{id}/people", h.RecordPeopleWeb) // war PUT, wird von Cloudflare/Nginx blockiert
	r.Get("/records/{refType}/{id}/group-options", h.RecordGroupOptionsWeb)
	r.Get("/records/{refType}/{id}/construction-assign", h.RecordConstructionAssignWeb) // Projektmodus: Nicht-Mitglieder
	r.Post("/records/{refType}/{id}/group", h.RecordGroupWeb)                // war PUT, wird von Cloudflare/Nginx blockiert
	r.Post("/records/{refType}/{id}/plant-stopped", h.RecordPlantStoppedWeb) // „Anlage steht“ (push.go)
	// Push-Benachrichtigungen aufs Handy (push.go)
	r.Get("/push/key", h.PushKeyWeb)
	r.Post("/push/subscribe", h.PushSubscribeWeb)
	r.Post("/push/unsubscribe", h.PushUnsubscribeWeb)
	r.Post("/push/test", h.PushTestWeb)
	r.Get("/push/alerts/open", h.PushAlertsOpenWeb)
	r.Get("/push/alert/{id}", h.PushAlertPage)
	r.Get("/push/alert/{id}/state", h.PushAlertStateWeb)
	r.Post("/push/alert/{id}/accept", h.PushAlertAcceptWeb)
	r.Get("/records/{refType}/{id}/parties", h.RecordPartiesWeb)
	r.Post("/records/{refType}/{id}/parties", h.RecordPartyAddWeb)
	r.Post("/records/{refType}/{id}/parties/{partyId}/delete", h.RecordPartyDeleteWeb)
	r.Post("/records/{refType}/{id}/archive", h.RecordArchiveWeb)
	// Aus dem Archiv zurückholen (record_reopen.go): Fenster und Ausführung; Recht in gateRules
	r.Get("/records/{refType}/{id}/reopen", h.RecordReopenFormWeb)
	r.Post("/records/{refType}/{id}/reopen", h.RecordReopenWeb)
	r.Post("/records/{refType}/{id}/planned", h.RecordPlannedWeb)
	h.plannedStopRoutes(r)                                             // geplanter Stillstand bei Wartung und Aufgabe (planned_stop.go)
	r.Post("/records/{refType}/{id}/open-again", h.RecordOpenAgainWeb) // erledigt, nicht archiviert (record_open_again.go)
	r.Get("/directory", h.DirectoryPage)
	// Feldsaetze (gemeinsames System fuer alle Module)
	r.Get("/records/fields/{module}/{id}", h.RecordFieldsWeb)
	r.Get("/records/links/{module}/{id}", h.RecordLinksWeb)
	r.Get("/records/history/{module}/{id}", h.RecordHistoryWeb)
	// Maßnahmen an Störung, Ticket, Aufgabe, Wartung (record_actions.go); der POST ist in gateRules gesichert
	r.Get("/records/actions/{module}/{id}", h.RecordActionsWeb)
	r.Post("/records/actions/{module}/{id}", h.RecordActionsAddWeb)
	// Kommentare an Ticket und KVP-Vorschlag (record_comments.go); wie bisher ohne eigenes Recht
	r.Get("/records/comments/{module}/{id}", h.RecordCommentsWeb)
	r.Post("/records/comments/{module}/{id}", h.RecordCommentsAddWeb)
	r.Post("/records/fields/{module}/{id}", h.RecordFieldsSaveWeb)
	r.Post("/fieldsets/fields/{fieldID}/options", h.FieldOptionQuickAddWeb) // „+“ am Auswahlfeld (fieldsets_options.go); in gateRules gesichert
	// Kopfleiste: Kategorien (#) + Stammdaten-Status (Sperren/Deaktivieren/Loeschvormerkung)
	r.Get("/records/meta/{module}/{id}", h.RecordMetaWeb)
	r.Post("/records/state/{module}/{id}", h.RecordStateWeb)
	r.Post("/records/categories/{module}/{id}", h.RecordCategoryToggleWeb)
	r.Get("/categories", h.CategoriesPage)
	r.Post("/categories", h.CategorySaveWeb)
	r.Post("/categories/{id}/toggle", h.CategoryToggleWeb)
	r.Get("/categories/filter/{module}", h.CategoryFilterWeb)
	// Loeschvormerkungen & Bereinigungslauf
	r.Get("/admin/cleanup", h.CleanupPage)
	r.Post("/admin/cleanup/run", h.CleanupRunWeb)
	r.Post("/admin/cleanup/{module}/{id}", h.CleanupActionWeb)
	r.Get(attachCleanupURL, h.AttachCleanupPage) // Anhänge gelöschter Vorgänge (attachments_cleanup.go)
	r.Post(attachCleanupURL, h.AttachCleanupWeb)
	// Datensicherung & Wiederherstellung
	// Server-Einstellungen (.env) - nur Administratoren
	r.Get("/admin/server-config", h.ServerConfigPage)
	r.Post("/admin/server-config/save", h.ServerConfigSaveWeb)
	r.Post("/admin/server-config/syslog", h.SyslogSaveWeb) // Geräte-Meldungen empfangen (syslog_web.go)
	r.Post("/admin/server-config/test", h.ServerConfigTestWeb)
	r.Get("/admin/server-config/cloudflared/script", h.CloudflaredScriptWeb)
	r.Get("/admin/server-config/cloudflared/card", h.CloudflaredCardWeb) // Karte „cloudflared auf diesem Server“ (cloudflared_update.go)
	r.Post("/admin/server-config/cloudflared/check", h.CloudflaredCheckWeb)
	r.Post("/admin/server-config/cloudflared/install", h.CloudflaredInstallWeb)
	r.Post("/admin/server-config/cloudflared/rollback", h.CloudflaredRollbackWeb)
	r.Post("/admin/server-config/cloudflared/restart", h.CloudflaredRestartWeb)
	r.Post("/admin/server-config/cloudflared/abort", h.CloudflaredAbortWeb)
	r.Post("/admin/server-config/cloudflared/ask-cancel", h.CloudflaredAskCancelWeb) // Rückfrage verwerfen
	r.Get("/admin/server-config/services/card", h.ServiceUpdateCardWeb)              // Karte „Zusatzdienste und Updates“ (service_update.go)
	r.Post("/admin/server-config/services/check", h.ServiceUpdateCheckWeb)
	r.Post("/admin/server-config/services/update", h.ServiceUpdateStartWeb)  // Knopf „Jetzt aktualisieren“ (system.service_update_run)
	r.Post("/admin/server-config/services/config", h.ServiceUpdateConfigWeb) // Haken „beim PDH-Update mit aktualisieren“
	r.Get("/admin/server-config/pgadmin-sso/card", h.PgadminSSOCardWeb)      // Karte „pgAdmin-Anmeldung über das PDH“ (pgadmin_sso.go)
	r.Post("/admin/server-config/pgadmin-sso", h.PgadminSSOSaveWeb)          // Schalter (system.pgadmin_sso)
	r.Get("/admin/server-config/ssh/card", h.SSHCardWeb)                     // Karte „SSH-Zugang über Cloudflare“ (ssh_cloudflare_web.go)
	r.Post("/admin/server-config/ssh/check", h.SSHCheckWeb)
	r.Post("/admin/server-config/ssh/enable", h.SSHEnableWeb)
	r.Post("/admin/server-config/ssh/disable", h.SSHDisableWeb)
	r.Post("/admin/server-config/ssh/key/generate", h.SSHKeyGenerateWeb)
	r.Post("/admin/server-config/ssh/key/adopt", h.SSHKeyAdoptWeb)
	r.Post("/admin/server-config/ssh/key/remove", h.SSHKeyRemoveWeb)
	r.Get("/admin/server-config/cloudflare/panel", h.CloudflarePanelWeb) // DNS, Proxy, Tunnel-Ziele (cloudflare_api.go)
	r.Post("/admin/server-config/cloudflare/dns", h.CloudflareDNSWeb)
	r.Post("/admin/server-config/cloudflare/zone", h.CloudflareZoneWeb)
	r.Post("/admin/server-config/cloudflare/tunnel", h.CloudflareTunnelWeb)
	r.Get("/admin/server-config/cloudflare/mtls", h.CloudflareMTLSWeb) // mTLS-Namen bei Cloudflare (cloudflare_mtls.go)
	r.Post("/admin/server-config/cloudflare/mtls-off", h.CloudflareMTLSOffWeb)
	r.Post("/admin/server-config/cloudflare/mtls-on", h.CloudflareMTLSOnWeb)
	r.Get("/admin/server-config/certs/panel", h.CertPanelWeb) // Zertifikate (Let's Encrypt, certs_web.go)
	r.Post("/admin/server-config/certs/settings", h.CertSettingsWeb)
	r.Post("/admin/server-config/certs/add", h.CertAddWeb)
	r.Post("/admin/server-config/certs/issue", h.CertIssueWeb)
	r.Post("/admin/server-config/certs/remove", h.CertRemoveWeb)
	r.Post("/admin/server-config/certs/strict", h.CertStrictWeb)
	r.Post("/admin/server-config/unifi", h.CertUnifiWeb) // Reiter „UniFi“ (certs_lan.go)
	r.Post("/admin/server-config/unifi/confirm", h.CertUnifiConfirmWeb)
	r.Post("/admin/server-config/omada", h.OmadaWeb) // Reiter „Omada“ (omada_web.go)
	r.Post("/admin/server-config/omada/confirm", h.OmadaConfirmWeb)
	r.Post("/admin/server-config/omada/check", h.OmadaCheckWeb)
	r.Get("/admin/network", h.NetworkPage)          // Server-Seite „Netzwerk“: VLANs und WLANs (network.go)
	r.Get("/terminal-slides", h.TerminalSlidesPage) // Infobildschirm: Folien für globale Terminals (terminal_slides.go)
	r.Get("/terminal-slides/new", h.TerminalSlideNewPage)
	r.Post("/terminal-slides", h.TerminalSlideSaveWeb)
	r.Get("/terminal-slides/{id}", h.TerminalSlideEditPage)
	r.Post("/terminal-slides/{id}", h.TerminalSlideSaveWeb)
	r.Post("/terminal-slides/{id}/delete", h.TerminalSlideDeleteWeb)
	r.Post("/terminal-slides/{id}/convert", h.TerminalSlideConvertWeb) // Textfolie in eine eigene Folie umwandeln (design_slide.go)
	r.Post("/terminal-slides/{id}/move", h.TerminalSlideMoveWeb)
	r.Post("/terminal-slides/{id}/rules", h.TerminalSlideRuleAddWeb) // Anzeigezeiten der Folie (slide_rules.go)
	r.Post("/terminal-slides/{id}/rules/{rid}/delete", h.TerminalSlideRuleDeleteWeb)
	r.Post("/terminal-slides/{id}/schoner", h.TerminalSlideSaverWeb) // Freigabe für den Bildschirmschoner (screensaver.release)
	r.Get("/terminal-slides/{id}/image", h.TerminalSlideImageWeb)
	r.Post("/admin/network/segments", h.NetworkSegmentSaveWeb)
	r.Post("/admin/network/segments/{id}", h.NetworkSegmentSaveWeb)
	r.Post("/admin/network/segments/{id}/delete", h.NetworkSegmentDeleteWeb)
	r.Post("/admin/network/segments/{id}/esppdh-fw", h.NetworkESPPDHFwWeb) // Freigabe für ESPPDH-Updates in UniFi, sonst Ticket (esppdh_fw.go)
	r.Get("/admin/network/tailnet", h.TailnetPage)                         // Seite „Tailnet“ (tailnet_page.go)
	r.Get(warpPath, h.WarpPage)                                            // Zugang für Handys und PCs über die Cloudflare-App (warp_page.go)
	r.Post(warpPath+"/{act}", h.WarpActWeb)
	r.Post("/admin/network/auto-nets", h.NetworkAutoNetsWeb)               // eigenes Netz des Servers automatisch innen (auth_autonets.go)
	r.Post(tailnetSetupPath, h.TailnetSetupWeb)                            // „tailscale serve“ über den Agenten (tailnet_setup.go)
	r.Post("/admin/network/card-mode", h.NetworkCardModeWeb)               // Karten nur über das Tailnet (auth_card_mode.go)
	r.Post("/admin/network/wlans", h.NetworkWLANSaveWeb)
	r.Post("/admin/network/wlans/{id}", h.NetworkWLANSaveWeb)
	r.Post("/admin/network/wlans/{id}/delete", h.NetworkWLANDeleteWeb)
	r.Get("/admin/network/suggestions", h.NetworkSuggWeb) // Block „Vom Controller gefunden“ (network_suggest_web.go)
	r.Post("/admin/network/suggestions/adopt", h.NetworkSuggAdoptWeb)
	r.Post("/admin/network/suggestions/adopt-all", h.NetworkSuggAdoptAllWeb)
	r.Post("/admin/network/suggestions/hide", h.NetworkSuggHideWeb)
	r.Get("/admin/network/server", h.NetworkServerWeb) // Karte „Dieser Server“ (network_server.go)
	r.Post("/admin/network/server/fix", h.NetworkServerFixWeb)
	r.Post("/admin/network/server/dns", h.NetworkServerDNSWeb)
	r.Post("/admin/network/server/edit", h.NetworkServerEditWeb)
	r.Post("/admin/network/server/confirm", h.NetworkServerConfirmWeb)
	r.Post("/admin/server-config/snmp/profiles", h.SNMPProfileCreateWeb) // Reiter „SNMP“ (snmp_web.go)
	r.Post("/admin/server-config/snmp/profiles/{id}", h.SNMPProfileUpdateWeb)
	r.Post("/admin/server-config/snmp/profiles/{id}/delete", h.SNMPProfileDeleteWeb)
	r.Post("/admin/server-config/certs/lan", h.CertLANWeb)
	r.Post("/admin/server-config/certs/lan6", h.CertLAN6Web) // IPv6 getrennt überschreiben (certs_lan6.go)
	r.Get("/admin/server-config/esppdh", h.EsppdhPanelWeb)   // Reiter „ESPPDH“: Schalter und Umgebung (esppdh_settings.go)
	r.Post("/admin/server-config/esppdh", h.EsppdhSwitchWeb) // ein-/ausschalten
	r.Post("/admin/server-config/esppdh/install", h.EsppdhInstallWeb)
	r.Post("/admin/server-config/esppdh/auto", h.EsppdhAutoWeb)         // ESPHome selbst aktuell halten (esppdh_update.go)
	r.Post("/admin/server-config/esppdh/check", h.EsppdhCheckWeb)       // Jetzt prüfen
	r.Post("/admin/server-config/esppdh/rollback", h.EsppdhRollbackWeb) // Zurück zur vorigen Version
	// Reiter „Ausfallschutz“: Sicherung aufs Netzlaufwerk über den Update-Agenten (dr.go)
	// Zwischenspeicher Valkey (cache_valkey.go): Karte, einschalten/ausschalten, installieren, prüfen, leeren, entfernen
	// Internetzugang (internet_access.go, internet_proxy.go): Stammzertifikat der Firewall, Proxy, Verbindung prüfen, Freigabeliste
	r.Get("/admin/server-config/internet", h.InternetPanelWeb)
	r.Get("/admin/server-config/internet/freigabe", h.InternetSheetPage)
	r.Post("/admin/server-config/internet/check", h.InternetCheckWeb)
	r.Post("/admin/server-config/internet/apply", h.InternetApplyWeb)
	r.Post("/admin/server-config/internet/remove", h.InternetRemoveWeb)
	r.Post("/admin/server-config/internet/confirm", h.InternetConfirmWeb)
	r.Post("/admin/server-config/internet/revert", h.InternetRevertWeb)
	r.Post("/admin/server-config/internet/probe", h.InternetProbeWeb)
	r.Post("/admin/server-config/internet/proxy-check", h.InternetProxyCheckWeb)
	r.Post("/admin/server-config/internet/proxy-apply", h.InternetProxyApplyWeb)
	r.Post("/admin/server-config/internet/proxy-remove", h.InternetProxyRemoveWeb)
	r.Post("/admin/server-config/internet/sync", h.InternetSyncWeb)
	r.Get("/admin/server-config/cache", h.CachePanelWeb)
	// Kennwort-Tresor (vault.go): Karte, Angaben, Einrichten, Testmail, Zertifikat, Ein/Aus, Update, Sicherung, Entfernen
	r.Get("/admin/server-config/vault", h.VaultPanelWeb)
	r.Post("/admin/server-config/vault/{aktion}", h.VaultActionWeb)
	// Kennwörter (vault_people_web.go): eigener Zugang und „Tresor verwalten“
	r.Get("/kennwoerter", h.VaultOwnPage)
	r.Post("/kennwoerter/aufklaerung", h.VaultConsentWeb)
	r.Get("/kennwoerter/verwalten", h.VaultPeoplePage)
	r.Post("/kennwoerter/verwalten/aktion/{aktion}", h.VaultPeopleActionWeb)
	r.Get("/kennwoerter/verwalten/{id}", h.VaultPersonPage)
	r.Post("/kennwoerter/verwalten/{id}/{aktion}", h.VaultPersonActionWeb)
	r.Post("/admin/server-config/cache/mode", h.CacheModeWeb)
	r.Post("/admin/server-config/cache/install", h.CacheInstallWeb)
	r.Post("/admin/server-config/cache/test", h.CacheTestWeb)
	r.Post("/admin/server-config/cache/flush", h.CacheFlushWeb)
	r.Post("/admin/server-config/cache/remove", h.CacheRemoveWeb)
	r.Post("/admin/server-config/dr/settings", h.DRSettingsWeb)
	r.Post("/admin/server-config/dr/run", h.DRRunWeb)
	r.Post("/admin/server-config/dr/vm", h.DRVMWeb)
	r.Get("/admin/server-config/dr/restore-script", h.DRRestoreScriptWeb)
	r.Get("/admin/server-config/dr/vm-script", h.DRVMScriptWeb)
	r.Post("/admin/server-config/ha/setup", h.HASetupWeb) // Betriebsart: pdh-ha (ha.go)
	r.Post("/admin/server-config/ha/join-code", h.HAJoinCodeWeb)
	r.Post("/admin/server-config/ha/maintenance", h.HAMaintenanceWeb)
	r.Post("/admin/server-config/ha/command", h.HACommandWeb)
	r.Post("/admin/server-config/ha/diverged-delete", h.HADivergedDeleteWeb)
	r.Post("/admin/server-config/ha/remove", h.HARemoveWeb)
	r.Post("/admin/server-config/ha/settings", h.HASettingsWeb)
	r.Post("/admin/server-config/ha/window", h.HAWindowWeb) // Wartungsfenster (maint_window.go)
	r.Post("/admin/server-config/ha/faulty-allow", h.HAFaultyAllowWeb)
	r.Post("/admin/server-config/ha/catch-up", h.HACatchUpWeb) // nur den passiven Server nachziehen
	r.Post("/admin/server-config/ha/mirror", h.HAMirrorWeb) // Datei-Spiegelung (ha_mirror.go)
	r.Post("/admin/server-config/ha/mirror-run", h.HAMirrorRunWeb)
	r.Post("/admin/server-config/ha/mirror-trash-empty", h.HAMirrorTrashEmptyWeb)
	r.Post("/admin/server-config/ha/mirror-confirm", h.HAMirrorConfirmWeb)
	r.Post("/admin/server-config/update-window", h.UpdateWindowWeb)
	r.Post("/admin/server-config/ha/access", h.HAAccessWeb)
	r.Post("/admin/server-config/ha/vip-test", h.HAVIPTestWeb)
	r.Post("/admin/server-config/ha/hooks-run", h.HAHooksRunWeb)
	r.Get("/admin/server-config/ha/join-script", h.HAJoinScriptWeb)
	// Reiter „VPN“: WireGuard auf dem Host (vpn.go, vpn_host.go) – nur Administratoren
	r.Get("/admin/server-config/vpn/script", h.VPNScriptWeb)
	r.Post("/admin/server-config/vpn/settings", h.VPNSettingsWeb)
	r.Post("/admin/server-config/vpn/peers", h.VPNCreateWeb)
	r.Get("/admin/server-config/vpn/peers/{id}/config", h.VPNConfigWeb)
	r.Post("/admin/server-config/vpn/peers/{id}/revoke", h.VPNRevokeWeb)
	r.Post("/admin/server-config/vpn/peers/{id}/delete", h.VPNDeleteWeb)
	r.Post("/admin/server-config/vpn/peers/{id}/toggle", h.VPNToggleWeb)
	r.Get("/admin/server-config/vpn/status", h.VPNStatusWeb)
	r.Post("/admin/server-config/vpn/peers/{id}/import", h.VPNReimportWeb) // Tunnel: neue Konfiguration (vpn_import.go)
	r.Post("/admin/server-config/vpn/import-check", h.VPNImportCheckWeb)
	r.Post("/admin/server-config/vpn/bulk", h.VPNBulkWeb) // Konfigurationen für mehrere Benutzer
	r.Get("/admin/server-config/vpn/zip", h.VPNZipWeb)
	r.Post("/admin/server-config/restart", h.ServerRestartWeb)
	r.Post("/admin/server-config/nextcloud/admin", h.NextcloudAdminWeb) // Dienstkonto pdhNCadmin (nextcloud_admin.go)
	r.Post("/admin/server-config/nextcloud/mail", h.NextcloudMailWeb)   // Mail-Brücke: Nextcloud versendet über das PDH (mail_bridge.go)
	r.Post("/admin/server-config/nextcloud/sync", h.NextcloudSyncWeb)   // Abgleich PDH → Nextcloud (nextcloud_sync.go)
	r.Post("/admin/server-config/import", h.ServerConfigImportWeb)
	r.Post("/admin/server-config/datakey", h.DataKeyWeb) // Geheimnisse: neues Format (secret_rewrite.go)
	r.Post("/admin/server-config/takeover", h.ServerConfigTakeOverWeb)
	r.Post("/admin/server-config/env-remove", h.ServerConfigEnvRemoveWeb)
	r.Post("/admin/server-config/nextcloud-theming", h.ServerConfigNextcloudThemingWeb)
	r.Get("/admin/server-config/nextcloud-theming/script", h.ServerConfigNextcloudThemingScriptWeb)
	r.Post("/admin/server-config/password-policy", h.PasswordPolicySaveWeb)
	r.Post("/admin/branding/settings", h.BrandingSettingsWeb)
	r.Post("/admin/branding/theme", h.BrandingThemeWeb)
	r.Post("/admin/branding/timeline", h.BrandingTimelineWeb)
	r.Post("/admin/branding/highrow", h.BrandingHighRowWeb)
	r.Post("/admin/branding/ha-import", h.BrandingHAImportWeb)
	r.Post("/admin/branding/ha/{id}/delete", h.BrandingHADeleteWeb)
	r.Post("/admin/branding/gallery/{id}", h.BrandingGalleryWeb)
	r.Post("/admin/branding/login-bg/upload", h.BrandingLoginBGUploadWeb)
	r.Post("/admin/branding/login-bg/delete", h.BrandingLoginBGDeleteWeb)
	r.Post("/admin/branding/login-bg/dim", h.BrandingLoginBGDimWeb)
	r.Post("/admin/branding/start-image/upload", h.BrandingStartImageUploadWeb)
	r.Post("/admin/branding/start-image/delete", h.BrandingStartImageDeleteWeb)
	r.Post("/admin/branding/start-image/settings", h.BrandingStartImageSaveWeb)
	r.Post("/admin/branding/work-bg/upload", h.BrandingWorkBGUploadWeb)
	r.Post("/admin/branding/work-bg/delete", h.BrandingWorkBGDeleteWeb)
	r.Post("/admin/branding/work-bg/transparency", h.BrandingWorkBGTranspWeb)
	r.Post("/admin/branding/{slot}/upload", h.BrandingUploadWeb)
	r.Post("/admin/branding/{slot}/delete", h.BrandingDeleteWeb)
	r.Get("/admin/server-config/logs", h.ServerLogsPage)
	r.Get("/admin/server-config/logs/rows", h.ServerLogsRowsWeb)
	r.Get("/admin/server-config/logs/download", h.ServerLogsDownloadWeb)
	r.Get("/admin/backup", h.BackupPage)
	r.Post("/admin/backup/create", h.BackupCreateWeb)
	r.Post("/admin/backup/upload", h.BackupUploadWeb)
	r.Get("/admin/backup/files/{id}", h.BackupDownloadWeb)
	r.Post("/admin/backup/files/{id}/delete", h.BackupDeleteWeb)
	r.Post("/admin/backup/files/{id}/restore", h.BackupRestoreWeb)
	r.Post("/admin/backup/update-settings", h.BackupUpdateSettingsWeb)
	r.Post("/admin/backup/schedules", h.BackupScheduleSaveWeb)
	r.Post("/admin/backup/schedules/{id}/{action}", h.BackupScheduleActionWeb)
	r.Get("/core/fieldsets", h.FieldSetsAdminPage)
	r.Post("/core/fieldsets/sets", h.FieldSetSaveWeb)
	r.Post("/core/fieldsets/sets/{id}", h.FieldSetSaveWeb)
	r.Post("/core/fieldsets/sets/{id}/toggle", h.FieldSetToggleWeb)
	r.Post("/core/fieldsets/sets/{id}/fields", h.FieldDefSaveWeb)
	r.Post("/core/fieldsets/fields/{fieldId}", h.FieldDefSaveWeb)
	r.Post("/core/fieldsets/fields/{fieldId}/toggle", h.FieldDefToggleWeb)
	r.Post("/core/fieldsets/fields/{fieldId}/options", h.FieldOptionAddWeb)
	r.Post("/core/fieldsets/options/{optionId}/delete", h.FieldOptionDeleteWeb)
	// Chat & Teams
	r.Get("/help", h.HelpPage)
	r.Get("/impressum", h.ImprintPage) // Impressum & Lizenzen: jede angemeldete Person (imprint.go)
	r.Get("/impressum/lizenz", h.ImprintTextPage)
	r.Get("/chat", h.ChatPage)
	r.Get("/chat/stream", h.ChatStream)
	r.Get("/chat/files/{id}", h.ChatFileDownload)
	r.Get("/chat/api/bootstrap", h.ChatBootstrap)
	r.Get("/chat/api/unread", h.ChatUnread)
	r.Get("/chat/api/search", h.ChatSearch)
	r.Get("/chat/api/conversations/{id}/messages", h.ChatMessages)
	r.Post("/chat/api/conversations/{id}/messages", h.ChatSend)
	r.Get("/chat/api/conversations/{id}/files", h.ChatFilesList)
	r.Post("/chat/api/conversations/{id}/read", h.ChatRead)
	r.Post("/chat/api/conversations/{id}/typing", h.ChatTyping)
	r.Post("/chat/api/conversations/{id}/mute", h.ChatMute)
	r.Post("/chat/api/conversations/{id}/rename", h.ChatRename)
	r.Get("/chat/api/conversations/{id}/archive", h.ChatArchiveList)
	r.Post("/chat/api/conversations/{id}/archive-messages", h.ChatArchiveMessages)
	r.Post("/chat/api/conversations/{id}/restore-messages", h.ChatRestoreMessages)
	r.Post("/chat/api/conversations/{id}/purge-archive", h.ChatPurgeArchive)
	r.Post("/chat/api/conversations/{id}/members", h.ChatAddMembers)
	r.Post("/chat/api/conversations/{id}/leave", h.ChatLeave)
	r.Post("/chat/api/channels/{id}/archive", h.ChatArchiveChannel)
	r.Post("/chat/api/messages/{id}/edit", h.ChatEdit)
	r.Post("/chat/api/messages/{id}/react", h.ChatReact)
	r.Post("/chat/api/direct", h.ChatDirect)
	r.Post("/chat/api/groups", h.ChatCreateGroup)
	r.Post("/chat/api/teams", h.ChatCreateTeam)
	r.Post("/chat/api/teams/{id}/members", h.ChatTeamAddMembers)
	r.Post("/chat/api/teams/{id}/members/{userId}/remove", h.ChatTeamRemoveMember)
	r.Post("/chat/api/teams/{id}/leave", h.ChatTeamLeave)
	r.Post("/chat/api/teams/{id}/channels", h.ChatCreateChannel)
	r.Get("/directory/purchase-report", h.PurchaseReportPage)
	r.Post("/directory/purchase-report/settings", h.PurchaseReportSettingsWeb)
	r.Post("/directory/purchase-report/send", h.PurchaseReportSendWeb)
	r.Post("/inventory/{id}/purchasing", h.PartPurchasingWeb)
	r.Get("/directory/new", h.PartnerNewPage)
	r.Post("/directory", h.PartnerCreateWeb)
	r.Get("/directory/{id}", h.PartnerDetail)
	r.Post("/directory/{id}/edit", h.PartnerUpdateWeb)
	r.Post("/directory/{id}/active", h.PartnerActiveWeb)
	r.Post("/directory/{id}/contacts", h.PartnerContactSaveWeb)
	r.Post("/directory/{id}/contacts/{contactId}/delete", h.PartnerContactDeleteWeb)
	r.Post("/directory/{id}/links", h.PartnerLinkSaveWeb)
	r.Post("/directory/{id}/links/{linkId}/delete", h.PartnerLinkDeleteWeb)
	r.Post("/directory/{id}/links/{linkId}/embed", h.PartnerLinkEmbedWeb)
	r.Get("/directory/{id}/links/{linkId}/password", h.PartnerLinkPasswordWeb)
	r.Post("/directory/{id}/assign", h.PartnerAssignWeb)
	r.Post("/directory/{id}/unassign", h.PartnerUnassignWeb)
	r.Post("/inventory/{id}/suppliers", h.PartSupplierAssignWeb)
	r.Post("/inventory/{id}/suppliers/{partnerId}/delete", h.PartSupplierRemoveWeb)
	r.Get("/users", h.Users)
	r.Get("/users/{id}", h.UserDetailPage)
	r.Post("/users/me/change-notifications", h.UserChangeNotificationsWeb)
	r.Post("/users/{id}/test-mail", h.UserTestMailWeb)
	r.Post("/users/{id}/mail-notifications", h.UserMailNotificationsWeb)
	r.Post("/users/me/password", h.AccountPasswordWeb)
	r.Post("/users/{id}/password-change", h.UserRequirePasswordChangeWeb)
	r.Post("/users/{id}/end-sessions", h.UserEndSessionsWeb) // alle Anmeldungen beenden (session_epoch.go)
	r.Post("/users/{id}/extra-role", h.UserExtraRoleSave)    // Zusatzrolle Keyuser/Administrator (extra_role.go; Recht und Vorgesetzte prüft der Handler)
	r.Post("/users/{id}/terminal-pin", h.UserTerminalPINWeb)
	r.Post("/users/{id}/nextcloud-account", h.UserNextcloudAccountWeb)
	r.Post("/users/{id}/nextcloud-password", h.UserNextcloudPasswordWeb)
	r.Post("/users/{id}/master", h.UserMasterSaveWeb)
	r.Post("/users/{id}/private", h.UserPrivateSaveWeb)
	r.Post("/users/{id}/qualifications", h.UserQualificationSaveWeb)
	r.Post("/users/{id}/groups", h.UserGroupsSaveWeb)
	r.Post("/users/{id}/terminal-code", h.TerminalPairCodeWeb)
	r.Post("/users/{id}/terminal-test", h.TerminalTestSwitchWeb) // Testzugriff per Direktlink
	r.Get("/app/requests/{id}", h.AppRequestPage)
	r.Post("/app/requests/{id}/approve", h.AppRequestApproveWeb)
	r.Post("/app/requests/{id}/reject", h.AppRequestRejectWeb)
	r.Get("/app/devices", h.AppDevicesPage)
	r.Post("/app/devices/{id}/revoke", h.AppDeviceRevokeWeb)
	r.Post("/app/settings", h.AppSettingsSaveWeb)
	r.Post("/app/package", h.AppPackageSaveWeb)
	r.Post("/app/web-package", h.AppWebPackageSaveWeb)
	r.Get("/app/web", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, appWebBase, http.StatusFound) })
	r.Get("/app/web/*", h.AppWebPage)
	r.Get("/app/install", h.AppInstallPage)
	r.Get("/app/cockpit", h.AppCockpitPage) // Startbildschirm der App gestalten (app_cockpit.go)
	r.Post("/app/cockpit", h.AppCockpitSaveWeb)
	r.Post("/app/install/code", h.AppSetupCodeWeb) // Telefon verbinden (app_setup_code.go)
	r.Get("/app/install/code/{id}", h.AppSetupCodeStatusWeb)
	r.Post("/users/{id}/devices/{dev}/revoke", h.TerminalDeviceRevokeWeb)
	r.Post("/users/{id}/devices/{dev}/delete", h.TerminalDeviceDeleteWeb)
	r.Get("/admin/org-units", h.OrgUnitsPage)
	r.Get("/trainings", h.TrainingsPage)
	r.Get("/suggest", h.SuggestWeb)
	r.Post("/copilot/ask", h.CopilotAskWeb)
	r.Get("/copilot/suggest", h.CopilotSuggestWeb)
	r.Post("/copilot/proposals/{id}/apply", h.CopilotProposalApplyWeb) // Änderungsliste übernehmen (copilot_proposals.go)
	r.Post("/translate/live", h.LiveTranslateWeb)
	r.Post("/translate/live/toggle", h.LiveTranslateToggleWeb)
	r.Post("/reservations/{kind}/{ref}/{id}/return", h.ReservationReturnWeb)
	r.Post("/reservations/{kind}/{ref}/{id}/consume", h.ReservationConsumeWeb)
	r.Get("/create/options", h.CreateOptionsWeb)
	r.Get("/create/similar", h.CreateSimilarWeb)
	r.Post("/suggest/accept", h.SuggestAcceptWeb)
	r.Post("/trainings/topics", h.TrainingTopicSaveWeb)
	r.Post("/trainings/topics/{id}/delete", h.TrainingTopicDeleteWeb)
	r.Post("/trainings/sessions", h.TrainingSessionCreateWeb)
	r.Get("/trainings/sessions/{id}", h.TrainingSessionPage)
	r.Post("/trainings/sessions/{id}", h.TrainingSessionSaveWeb)
	r.Post("/trainings/sessions/{id}/participants", h.TrainingParticipantsAddWeb)
	r.Post("/trainings/sessions/{id}/participants/{uid}/remove", h.TrainingParticipantRemoveWeb)
	r.Post("/trainings/sessions/{id}/sign", h.TrainingSignWeb)
	r.Post("/trainings/sessions/{id}/archive", h.TrainingArchiveWeb)
	r.Post("/trainings/sessions/{id}/reuse", h.TrainingReuseWeb)
	r.Post("/trainings/sessions/{id}/delete", h.TrainingSessionDeleteWeb)
	r.Get("/trainings/user/{id}", h.TrainingUserFragment)
	r.Get("/kvp", h.KVPPage)
	r.Post("/kvp", h.KVPCreateWeb)
	r.Get("/kvp/options", h.KVPOptionsWeb) // Einreich-Assistent
	r.Post("/kvp/settings", h.KVPSettingsWeb)
	r.Get("/kvp/{id}", h.KVPDetailPage)
	r.Post("/kvp/{id}", h.KVPSaveWeb)
	r.Get("/kvp/{id}/print", h.KVPPrintPage)
	r.Get("/kvp/{id}/brief", h.KVPBriefWeb)
	r.Post("/kvp/{id}/assess", h.KVPAssessWeb)
	r.Post("/kvp/{id}/plan", h.KVPPlanWeb)
	r.Post("/kvp/{id}/check", h.KVPCheckWeb)
	r.Post("/kvp/{id}/act", h.KVPActWeb)
	r.Post("/kvp/{id}/status", h.KVPAdvanceWeb)
	r.Post("/kvp/{id}/actions", h.KVPActionAddWeb)
	r.Post("/kvp/{id}/actions/{aid}/toggle", h.KVPActionToggleWeb)
	r.Post("/kvp/{id}/actions/{aid}/delete", h.KVPActionDeleteWeb)
	r.Post("/kvp/{id}/comment", h.KVPCommentLegacy) // alter Weg, läuft über den Baustein (record_comments.go)
	r.Post("/kvp/{id}/delete", h.KVPDeleteWeb)
	// Rüstzeiten (setup_pages.go, setup_actions.go): Arbeitsbereich, Anlegen, Detailseite
	r.Get("/setup", h.SetupPage)
	r.Post("/setup", h.SetupCreateWeb)
	r.Get("/setup/new", h.SetupNewPage)
	r.Get("/setup/report", h.SetupReportPage)
	// Anwesenheit & Arbeitszeit (attendance.go)
	r.Get("/attendance", h.AttendancePage)
	r.Get("/attendance/export.csv", h.AttendanceCSV)
	r.Post("/attendance/event", h.AttendanceEventAdd)
	r.Post("/attendance/event/{id}/edit", h.AttendanceEventEdit)
	r.Post("/attendance/event/{id}/delete", h.AttendanceEventDelete)
	r.Post("/attendance/work/{id}/edit", h.AttendanceWorkEdit)
	r.Post("/attendance/work/{id}/delete", h.AttendanceWorkDelete)
	r.Get("/setup/{id}", h.SetupDetailPage)
	r.Post("/setup/{id}/edit-web", h.SetupEditWeb)
	r.Post("/setup/{id}/finish-web", h.SetupFinishWeb)
	r.Post("/setup/{id}/people-web", h.SetupPeopleWeb)
	r.Post("/setup/{id}/delete-web", h.SetupDeleteWeb)
	r.Post("/admin/departments", h.DepartmentSaveWeb)
	r.Post("/admin/departments/{id}/delete", h.DepartmentDeleteWeb)
	r.Post("/admin/groups", h.GroupSaveWeb)
	r.Post("/admin/groups/{id}/delete", h.GroupDeleteWeb)
	r.Post("/users/{id}/qualifications/{qid}/delete", h.UserQualificationDeleteWeb)
	r.Post("/users/save-web", h.UserSaveWeb)
	r.Post("/users/external/save-web", h.UserExternalCreateWeb) // Zeitarbeitskraft anlegen (external_users.go)
	r.Post("/users/{id}/external", h.UserExternalSaveWeb)       // Zeitarbeitskraft ändern (external_users.go)
	r.Post("/users/{id}/role-web", h.UserRoleWeb)               // FIX: war PUT, wird von Cloudflare/Nginx blockiert
	r.Delete("/users/{id}/deactivate-web", h.UserDeactivateWeb)
	r.Get("/users/{id}/permissions", h.UserPermissionsWeb)
	r.Post("/users/{id}/permissions", h.UserPermissionSetWeb)
	r.Get("/time", h.TimeTracking)
	r.Get("/time/ziel/{kind}/{id}", h.TimeTargetWeb) // gebuchte Zeit am Ziel (time_target.go)
	r.Get("/time/ziel/{kind}/{id}/csv", h.TimeTargetCSV)
	r.Get("/dashboard/w/{id}", h.DashboardWidgetWeb)
	r.Get("/dashboard/grafana/dashboards", h.GrafanaPickDashboards) // Auswahl für das Widget „Grafana“ (grafana_widget.go)
	r.Get("/dashboard/grafana/panels", h.GrafanaPickPanels)
	r.Get("/complete/{type}/{id}", h.CompletionInfoWeb)
	r.Get("/complete/{type}/{id}/time-day", h.CompletionTimeDayWeb)
	r.Post("/complete/{type}/{id}", h.CompletionWeb)
	r.Post("/complete/{type}/{id}/pause", h.MaintPauseWeb) // Wartung unterbrechen (maint_pause.go)
	r.Get("/complete/{type}/{id}/pause", h.MaintPauseInfoWeb)
	r.Post("/complete/{type}/{id}/steps/{stepID}", h.CompletionStepWeb)
	r.Post("/complete/{type}/{id}/steps/{stepID}/photo", h.CompletionStepPhotoWeb)
	r.Post("/complete/{type}/{id}/proof-files", h.CompletionProofFilesWeb)
	r.Post("/time/{id}/confirm", h.TimeConfirmWeb)
	r.Post("/time/{id}/text", h.TimeTextWeb) // fehlenden Text nachtragen (time_text.go)
	r.Post("/dashboard/widgets", h.DashboardWidgetsSaveWeb)
	r.Post("/dashboard/view", h.DashboardViewSaveWeb) // Ansicht der offenen Vorgänge
	r.Post("/dashboard/w/{id}/note", h.DashboardNoteSaveWeb)
	r.Post("/display/upload", h.DisplayDocsUploadWeb) // Widget/Baustein „Dokumente“ (display_docs.go)
	r.Get("/display/docs", h.DisplayDocsInfoWeb)

	// Rollen & Berechtigungen
	r.Get("/admin/roles", h.RolesPage)
	r.Get("/admin/orgchart", h.OrgChartPage)
	r.Get("/core/settings", h.CoreSettingsPage)
	// Cockpit der Core-Einstellungen (cockpit.go): Widget-Fragmente, eigene Zusammenstellung,
	// Firmenvorgabe (Gate-Regel: Oberflächen-Vorgaben überall)
	r.Get("/core/settings/cockpit/w/{id}", h.CockpitWidgetWeb)
	r.Post("/core/settings/cockpit/widgets", h.CockpitWidgetsSaveWeb)
	r.Post("/core/settings/cockpit/default", h.CockpitDefaultWeb)
	// Übersicht je Bereich (area_overview.go): Seite, Widget-Fragmente, eigene Zusammenstellung,
	// Firmenvorgabe (Gate-Regel: Oberflächen-Vorgaben überall)
	r.Get("/uebersicht/{area}", h.AreaOverviewPage)
	r.Get("/uebersicht/{area}/w/{id}", h.AreaOverviewWidgetWeb)
	r.Post("/uebersicht/{area}/widgets", h.AreaOverviewSaveWeb)
	r.Post("/uebersicht/{area}/default", h.AreaOverviewDefaultWeb)
	// Dashboards der Abteilungen (dept_dashboards.go): Seite, Widget-Fragmente, Zusammenstellung, Anlegen/Umbenennen/Löschen
	// (Gate-Regeln: „Leitstand verwalten“, die Abteilung des Dashboards prüft der Handler)
	r.Get("/dashboards/{did}", h.DeptDashPage)
	r.Get("/dashboards/{did}/w/{id}", h.DeptDashWidgetWeb)
	r.Post("/dashboards/{did}/widgets", h.DeptDashSaveWeb)
	r.Post("/dashboards/new", h.DeptDashCreateWeb)
	r.Post("/dashboards/{did}/rename", h.DeptDashRenameWeb)
	r.Post("/dashboards/{did}/delete", h.DeptDashDeleteWeb)
	// Symbole (icons.go)
	r.Get("/admin/icons", h.IconsPage)
	r.Get("/admin/gestaltung", h.UICatalogPage)             // Bausteinkatalog (ui_catalog.go)
	r.Get("/admin/gestaltung/seitenaufbau", h.UILayoutPage) // Seitenvorlagen und ihre Seiten (ui_layout.go)
	r.Get("/admin/gestaltung/baum", h.TreeOrderPage)        // Verwaltungsbaum ordnen (settings_order.go)
	r.Post("/admin/gestaltung/baum", h.TreeOrderSaveWeb)
	r.Post("/admin/gestaltung/frame", h.UIFrameDefaultSaveWeb)   // Firmenvorgabe des Rahmens (ui_frame.go)
	r.Post("/admin/gestaltung/erledigt", h.DoneTintSaveWeb)      // Farbton für Erledigtes (done_tint.go)
	r.Post("/admin/gestaltung/speichertaste", h.SaveMarkFirmWeb) // Hervorhebung „Speichern“ (save_mark.go)
	r.Post("/admin/gestaltung/lesebereich", h.FeedFirmSaveWeb)   // Firmenvorgabe des Lesebereichs (feed_columns.go)
	r.Get("/admin/geraeteidentitaeten", h.DeviceIdentitiesPage)  // Pipinet: Geraeteidentitaeten (device_identity_page.go)
	r.Post("/admin/geraeteidentitaeten/{id}/sperren", h.DeviceIdentityRevoke)
	r.Get("/admin/domainctl", h.DirectoryAdminPage) // Schnittstelle domainctl (directory_admin.go)
	r.Post("/admin/domainctl", h.DirectoryAdminSave)
	r.Get("/admin/domainctl/stand", h.DirectoryAdminState)
	r.Get("/users/{id}/freischalten", h.DirectoryActivatePage)
	r.Post("/users/{id}/freischalten", h.DirectoryActivateWeb)
	r.Post("/users/{id}/sperre-aufheben", h.DirectoryUnlockWeb)
	r.Post("/users/{id}/domainctl-verknuepfung-loesen", h.DirectoryUnlinkWeb)
	r.Get("/abteilung/freigeben", h.AdminHomeUnlock) // Kennwort für fremde Abteilung (admin_home.go)
	r.Post("/abteilung/freigeben", h.AdminHomeUnlock)
	r.Get("/admin/direktlinks", h.DirectLinksPage)                          // Direktlinks fuer Geraete-Seiten (direktlinks.go)
	h.messengerRoutes(r)                                                    // Messenger: Meine Kanäle, Verwaltung → Messenger (messenger_pages.go)
	h.serverLoadRoutes(r)                                                   // Serverauslastung (serverload_page.go)
	h.securityRoutes(r)                                                     // Seite Security, Sammelweg fuer CSP-Meldungen (security_page.go)
	h.supportRoutes(r)                                                      // Supportvertrag (support.go)
	r.Post("/admin/gestaltung/areas", h.UIAreasDefaultSaveWeb)              // Firmenvorgabe der Bereiche (nav_areas.go)
	r.Post("/admin/gestaltung/startseite-rolle", h.DashboardRoleDefaultWeb) // Startseite je Rolle (dashboard_roles.go)
	r.Post("/admin/gestaltung/zuordnen", h.NavAssignmentSaveWeb)            // Menü zuordnen (nav_assignment.go)
	r.Post("/admin/gestaltung/zuordnen/reset", h.NavAssignmentResetWeb)     // zurück auf die Vorgabe
	// Bildschirmschoner: Firmeneinstellung, Profile, Geräte (screensaver_settings.go)
	r.Post("/admin/gestaltung/schoner", h.SaverSettingsSave)
	// Klänge: eigene Klangdateien hochladen und entfernen (sounds.go, Recht branding.sounds)
	r.Post("/admin/gestaltung/klaenge/{slot}", h.SoundUploadWeb)
	r.Post("/admin/gestaltung/klaenge/{slot}/delete", h.SoundDeleteWeb)
	r.Post("/admin/gestaltung/schoner/profil", h.SaverProfileSave)
	r.Post("/admin/gestaltung/schoner/profil/{id}/delete", h.SaverProfileDelete)
	r.Post("/admin/gestaltung/schoner/geraet/{id}", h.SaverDeviceAdminSave)
	r.Post("/admin/gestaltung/schoner/geraet/{id}/delete", h.SaverDeviceAdminDelete)
	r.Get("/admin/icons/names", h.IconNamesWeb)
	r.Post("/admin/icons", h.IconsSaveWeb)
	r.Get("/core/settings/microsoft", h.MicrosoftAdminPage)
	r.Get("/core/settings/drives", h.DrivesPage)
	r.Get("/core/costcenters", h.CostCentersPage)
	r.Get("/admin/stammdaten", h.MasterDataPage)                         // Stammdaten zusammenführen (masterdata_web.go)
	r.Post("/admin/stammdaten/{art}/zusammenfuehren", h.MasterDataMerge) // Dubletten zusammenführen
	r.Post("/stammdaten/neu/{art}", h.MasterDataAdd)                     // aus Auswahlfeld und Menüband (pdh-masterdata.js)
	r.Post("/core/costcenters", h.CostCenterSaveWeb)
	r.Post("/core/costcenters/activities", h.CostActivitySaveWeb)
	r.Post("/core/costcenters/activities/{id}", h.CostActivitySaveWeb)
	r.Post("/core/costcenters/activities/{id}/{action}", h.CostActivityActionWeb)
	r.Post("/core/costcenters/{id}", h.CostCenterSaveWeb)
	r.Post("/core/costcenters/{id}/active", h.CostCenterActiveWeb)
	r.Post("/core/costcenters/{id}/rates/{rate}/remove", h.CostCenterRateRemoveWeb)
	r.Get("/statistics", h.StatisticsPage)
	r.Get("/statistics/{id}", h.StatisticsViewPage)
	r.Handle("/grafana", http.HandlerFunc(h.GrafanaProxy)) // Grafana hinter dem PDH (grafana_proxy.go)
	r.Handle("/grafana/*", http.HandlerFunc(h.GrafanaProxy))
	r.Handle("/code", http.HandlerFunc(h.CodeServerProxy)) // VS Code im Browser, nur Admins (codeserver_proxy.go)
	r.Handle("/code/*", http.HandlerFunc(h.CodeServerProxy))
	r.Get("/api/admin-tools/active", h.AdminToolsActive) // Auto-Logout wartet auf offene Werkzeug-Tabs
	r.Get("/core/settings/grafana", h.GrafanaSettingsPage)
	r.Post("/core/settings/grafana", h.GrafanaSaveWeb)
	r.Post("/core/settings/grafana/base", h.GrafanaBaseSaveWeb)
	r.Post("/core/settings/grafana/adopt", h.GrafanaAdoptWeb)   // „Neu in Grafana“ übernehmen
	r.Post("/core/settings/grafana/wall", h.GrafanaWallSaveWeb) // Freigabe für Wandbildschirme
	r.Post("/core/settings/grafana/{id}", h.GrafanaSaveWeb)
	r.Post("/core/settings/grafana/{id}/{action}", h.GrafanaActionWeb)
	r.Post("/core/settings/drives", h.DriveSaveWeb)
	r.Post("/core/settings/drives/sync-documents", h.DriveSyncDocumentsWeb)
	r.Get("/core/settings/drives/{id}/browse", h.DriveBrowseWeb)
	r.Post("/core/settings/drives/{id}/{action}", h.DriveActionWeb)
	r.Get("/drives/paths", h.DrivePathsWeb)
	r.Post("/core/settings/microsoft/sync", h.MicrosoftDirectorySyncWeb)
	r.Post("/core/settings/microsoft/nextcloud", h.MicrosoftNextcloudProvisionWeb)
	r.Post("/core/settings/microsoft/nextcloud-login", h.MicrosoftNextcloudLoginWeb)
	// Zertifikate für Nextcloud (pki.go, pki_web.go); /pki/ca.crt und /pki/crl.pem sind öffentlich (main.go)
	r.Get("/core/settings/pki", h.PKIPage)
	r.Post("/core/settings/pki/issue", h.PKIIssueWeb)
	r.Post("/core/settings/pki/codesign", h.PKICodeSignWeb) // Code-Signatur des Bildschirmschoners (screensaver_pc_admin.go)
	// Bildschirmschoner für Windows (screensaver_pc_admin.go, Recht screensaver.windows)
	r.Get(saverWinPath, h.SaverWindowsPage)
	r.Get(saverWinPath+"/zertifikat.cer", h.SaverWindowsCert)
	r.Post(saverWinPath+"/code", h.SaverWindowsCode)
	r.Post(saverWinPath+"/code/{id}/revoke", h.SaverWindowsCodeRevoke)
	r.Post(saverWinPath+"/pc/{id}", h.SaverWindowsPC)
	r.Post(saverWinPath+"/signieren", h.SaverWindowsSign)
	r.Post(saverWinPath+"/befehl", h.SaverWindowsCommand)
	r.Post("/core/settings/pki/self-service", h.PKISelfServiceWeb)
	r.Post("/account/certificates", h.AccountCertificateWeb)
	r.Get("/account/certificates/enforcement", h.PKIEnforcementWeb) // Anzeige Zertifikatspflicht (nur lesend)
	r.Get("/certificates/{id}/password", h.CertificatePasswordWeb)
	r.Post("/certificates/{id}/revoke", h.CertificateRevokeWeb)
	r.Get("/certificates/{id}/{file}", h.CertificateFileWeb)
	r.Get("/m365", h.M365Page)
	r.Post("/m365/templates", h.M365TemplateSaveWeb)
	r.Get("/m365/templates/{id}/download", h.M365TemplateDownloadWeb)
	r.Post("/m365/templates/{id}", h.M365TemplateSaveWeb)
	r.Post("/m365/templates/{id}/{action}", h.M365TemplateActionWeb)
	r.Post("/m365/signatures", h.M365SignatureSaveWeb)
	r.Post("/m365/signatures/preview", h.M365SignaturePreviewWeb)
	r.Get("/m365/signatures/design", h.M365SignatureDesignWeb) // Signatur aus dem Designer als Vorlage (mail_signature.go)
	r.Post("/m365/signatures/image", h.M365SignatureImageWeb) // Bild für die Signatur (m365_signature_image.go)
	r.Post("/m365/signatures/push", h.M365PushEntraWeb)
	r.Get("/m365/signatures/script", h.M365SignatureScriptWeb)
	r.Get("/m365/signatures/import-script", h.M365SignatureImportScriptWeb) // liest Transportregeln nur aus (m365_signature_import.go)
	r.Get("/m365/signatures/import", h.M365SignatureImportBackWeb)
	r.Post("/m365/signatures/import", h.M365SignatureImportWeb)
	r.Post("/m365/signatures/import/apply", h.M365SignatureImportApplyWeb)
	r.Post("/m365/signatures/source", h.M365SignatureSourceWeb)
	r.Post("/m365/signatures/{id}", h.M365SignatureSaveWeb)
	r.Post("/m365/signatures/{id}/delete", h.M365SignatureDeleteWeb)
	r.Post("/m365/sharepoint", h.M365SharePointSaveWeb)
	r.Post("/m365/sharepoint/sync", h.M365SharePointSyncWeb)
	r.Post("/core/settings/microsoft/assign", h.MicrosoftDirectoryAssignWeb)
	r.Post("/core/settings/microsoft/{id}/unassign", h.MicrosoftDirectoryUnassignWeb)
	r.Post("/core/settings", h.SaveCoreSettings)
	r.Post("/core/settings/due-dates", h.SaveDueDateSettings)
	r.Post("/core/settings/infra-responsible", h.InfraRespDefaultWeb)
	r.Post("/core/settings/completion", h.CompletionSettingsWeb)
	r.Post("/core/settings/easy-mode", h.EasyModeSettingsWeb)
	r.Post("/core/settings/terminal", h.TerminalSettingsWeb)
	r.Post("/core/settings/terminal/tailnet", h.TerminalTailnetWeb)
	r.Post("/core/settings/defaults", h.DefaultsSaveWeb)
	r.Get("/leitstaende", h.LeitstaendePage)
	r.Get("/leitstaende/{id}", h.LeitstaendePage)
	r.Post("/leitstaende/{id}/default", h.LeitstandDefaultWeb) // Als Standard für alle (leitstand.manage)
	// Raster des Leitstands im Mittelfeld bearbeiten (leitstand_raster.go)
	r.Get("/leitstaende/{id}/raster/w/{bid}", h.LeitstandRasterWidgetWeb)
	r.Post("/leitstaende/{id}/raster/widgets", h.LeitstandRasterSaveWeb)
	r.Post("/leitstaende/{id}", h.LeitstandSaveWeb)
	r.Post("/leitstaende/{id}/delete", h.LeitstandDeleteWeb)
	r.Post("/core/settings/board-pick", h.BoardPickSettingsWeb)
	r.Post("/core/settings/push", h.PushSettingsWeb)
	r.Post("/core/settings/check-update", h.CheckUpdateWeb)
	r.Post("/core/settings/install-update", h.InstallUpdateWeb)
	r.Post("/core/settings/os-update/check", h.OSUpdateCheckWeb)
	r.Post("/core/settings/os-update/install", h.OSUpdateInstallWeb)
	r.Post("/core/settings/os-update/config", h.OSUpdateConfigWeb)
	r.Post("/core/settings/nextcloud/check", h.NextcloudCheckWeb)
	r.Post("/core/settings/nextcloud/update", h.NextcloudUpdateWeb)
	r.Post("/core/settings/nextcloud/dir", h.NextcloudDirWeb)
	r.Post("/admin/roles", h.RoleCreateWeb)
	r.Post("/admin/roles/{id}/delete-web", h.RoleDeleteWeb)
	r.Post("/admin/roles/{id}/level-web", h.RoleUpdateLevelWeb)
	r.Post("/admin/roles/{id}/department-web", h.RoleDepartmentWeb)
	r.Post("/admin/roles/matrix-web", h.RoleMatrixWeb)
	r.Post("/admin/settings", h.SettingsWeb)

	// Import & Export
	// Datennetz: PDH-Daten-Clients im Werk (datanet_pages.go)
	r.Get("/datanet", h.DataNetPage)
	r.Post("/datanet/clients", h.DataNetCreate)
	r.Post("/datanet/clients/{id}/revoke", h.DataNetRevoke)
	r.Post("/datanet/clients/{id}/delete", h.DataNetDelete)
	r.Post("/datanet/settings", h.DataNetSettings)
	r.Post("/datanet/servers/{name}/delete", h.DataNetServerDelete)
	r.Get("/datanet/check", h.DataNetCheck)
	r.Post("/datanet/check/fix", h.DataNetFixTags)
	r.Get("/datanet/download/{file}", h.DataNetDownload)
	// Energiedaten: Messstellen mit Zuweisungstabelle (energy_meters.go)
	r.Get("/energy/meters", h.EnergyMetersPage)
	r.Post("/energy/meters/save-web", h.EnergyMeterSaveWeb)
	r.Post("/energy/settings-web", h.EnergySettingsWeb)
	r.Post("/energy/meters/{id}/delete-web", h.EnergyMeterDeleteWeb)
	r.Get("/energy/meters/{id}/versions", h.EnergyMeterVersionsWeb)                        // Fassungen der Formel (Fragment)
	r.Post("/energy/meters/{id}/versions/preview", h.EnergyMeterVersionPreviewWeb)         // was „Neu rechnen“ bewirkt
	r.Post("/energy/meters/{id}/versions/save-web", h.EnergyMeterVersionSaveWeb)           // Fassung anlegen/ändern (JSON)
	r.Post("/energy/meters/{id}/versions/{vid}/delete-web", h.EnergyMeterVersionDeleteWeb) // geplante Fassung löschen
	r.Get("/energy/meters/{id}/thresholds", h.EnergyThresholdsWeb)
	r.Post("/energy/meters/{id}/thresholds/save-web", h.EnergyThresholdSaveWeb)
	r.Post("/energy/thresholds/{tid}/delete-web", h.EnergyThresholdDeleteWeb)
	// Abgleich mit Fremdsystemen (sync_pages.go, sync_actions.go)
	r.Get("/sync", h.SyncPage)
	r.Post("/sync/new-web", h.SyncNewWeb)
	r.Get("/sync/logo/{id}", h.SyncLogoGet) // Logo eines Profils (sync_logo.go)
	// Importe verwalten: importierte Vorgänge zurücknehmen (sync_imports.go, sync_purge.go)
	r.Get("/sync/imports", h.SyncImportsPage)
	r.Get("/sync/imports/protocol/{pid}/csv", h.SyncImportsProtocolCSV)
	r.Get("/sync/imports/orphan/{id}", h.SyncImportsOrphanPage)
	r.Get("/sync/imports/orphan/{id}/status", h.SyncImportsOrphanStatusFragment)
	r.Post("/sync/imports/orphan/{id}/preview", h.SyncImportsOrphanPreviewWeb)
	r.Post("/sync/imports/orphan/{id}/run", h.SyncImportsOrphanRunWeb)
	r.Get("/sync/imports/{id}", h.SyncImportsProfilePage)
	r.Get("/sync/imports/{id}/status", h.SyncImportsStatusFragment)
	r.Post("/sync/imports/{id}/preview", h.SyncImportsPreviewWeb)
	r.Post("/sync/imports/{id}/run", h.SyncImportsRunWeb)
	r.Get("/sync/{id}", h.SyncProfilePage)
	r.Get("/sync/{id}/tables", h.SyncTablesFragment)
	r.Get("/sync/{id}/columns", h.SyncColumnsFragment)
	r.Get("/sync/{id}/sample", h.SyncSampleFragment)
	r.Get("/sync/{id}/rule-values", h.SyncRuleValuesFragment)
	r.Get("/sync/{id}/rule-preview", h.SyncRulePreviewFragment) // Vorschau der Regel-Liste mit Beispielzeilen
	r.Post("/sync/{id}/source-web", h.SyncSourceWeb)
	r.Post("/sync/{id}/target-web", h.SyncTargetWeb)
	r.Post("/sync/{id}/maps-web", h.SyncMapsWeb)
	r.Post("/sync/{id}/comments-web", h.SyncCommentsWeb)      // Kommentartabelle und Kommentar-Regeln (sync_comments.go)
	r.Post("/sync/{id}/feedback-web", h.SyncFeedbackWeb)      // Schritt „Rückmeldung“ (sync_feedback.go)
	r.Post("/sync/{id}/ack-web", h.SyncAckWeb)                // Eingangsbestätigung (sync_ack.go)
	r.Post("/sync/{id}/logo-web", h.SyncLogoWeb)              // Logo des Profils hochladen (sync_logo.go)
	r.Post("/sync/{id}/logo-delete-web", h.SyncLogoDeleteWeb) // Logo des Profils entfernen
	r.Post("/sync/{id}/delete-web", h.SyncDeleteWeb)
	r.Post("/sync/{id}/template-web", h.SyncTemplateSaveWeb) // „Als Vorlage speichern“ (sync_templates.go)
	r.Post("/sync/{id}/test-dry-web", h.SyncTestDryWeb)
	r.Post("/sync/{id}/test-write-web", h.SyncTestWriteWeb)
	r.Post("/sync/{id}/arm-web", h.SyncArmWeb)
	r.Post("/sync/{id}/pause-web", h.SyncPauseWeb)
	r.Post("/sync/{id}/run-web", h.SyncRunWeb)
	r.Post("/sync/{id}/retro-preview-web", h.SyncRetroPreviewWeb) // rückwirkend anwenden: Vorschau (sync_retro.go)
	r.Post("/sync/{id}/retro-web", h.SyncRetroWeb)                // rückwirkend anwenden: ausführen
	r.Get("/sync/{id}/retro-status", h.SyncRetroStatusFragment)   // Fortschritt und Ergebnis (htmx)
	r.Post("/sync/{id}/interval-web", h.SyncIntervalWeb)
	r.Post("/sync/{id}/outbox/{n}/retry-web", h.SyncRetryWeb)
	r.Get("/sync/{id}/runs", h.SyncRunsFragment)
	r.Get("/import", h.ImportPage)
	r.Post("/import/connections", h.ImportConnectionCreateWeb)
	r.Post("/import/connections/fingerprint", h.MssqlFingerprintWeb("import"))
	r.Post("/import/connections/{id}/edit-web", h.ImportConnectionEditWeb)
	r.Post("/import/connections/{id}/delete-web", h.ImportConnectionDeleteWeb)
	r.Post("/import/connections/{id}/toggle-web", h.ImportConnectionToggleWeb)
	h.registerLegacyExplorerRedirects(r)
	r.Get("/import/connections/{id}/explorer/mqtt/stream", h.MqttExplorerStream)
	r.Post("/import/connections/{id}/explorer/mqtt/publish", h.MqttExplorerPublish)
	r.Get("/import/connections/{id}/explorer/opcua/children", h.OPCUAExplorerChildren("import"))
	r.Get("/import/connections/{id}/explorer/opcua/node", h.OPCUAExplorerNode("import"))
	r.Get("/import/connections/{id}/explorer/opcua/watch", h.OPCUAExplorerWatch("import"))
	r.Post("/import/connections/{id}/explorer/opcua/write", h.OPCUAExplorerWrite("import"))
	r.Get("/export/connections/{id}/explorer/opcua/children", h.OPCUAExplorerChildren("export"))
	r.Get("/export/connections/{id}/explorer/opcua/node", h.OPCUAExplorerNode("export"))
	r.Get("/export/connections/{id}/explorer/opcua/watch", h.OPCUAExplorerWatch("export"))
	r.Post("/export/connections/{id}/explorer/opcua/write", h.OPCUAExplorerWrite("export"))
	for _, dir := range []string{"import", "export"} {
		r.Get("/"+dir+"/connections/{id}/explorer/modbus/range", h.ModbusExplorerRange(dir))
		r.Get("/"+dir+"/connections/{id}/explorer/modbus/watch", h.ModbusExplorerWatch(dir))
		r.Post("/"+dir+"/connections/{id}/explorer/modbus/write", h.ModbusExplorerWrite(dir))
	}
	// TIA-Portal-Baustein „MQTT senden“ an einer MQTT-Verbindung (tia_block.go)
	r.Get("/import/connections/{id}/tia", h.TIABlockPage)
	r.Post("/import/connections/{id}/tia/check", h.TIABlockCheckWeb)
	r.Post("/import/connections/{id}/tia/download", h.TIABlockDownload)
	r.Get("/import/connections/{id}/broker", h.MqttBrokerPage)
	r.Get("/import/connections/{id}/broker/checklist", h.MqttBrokerChecklist)
	r.Post("/import/connections/{id}/broker/firewall", h.MqttBrokerFirewall)
	r.Post("/import/connections/{id}/broker/setup", h.MqttBrokerSetupWeb)
	r.Get("/import/connections/{id}/broker/stream", h.MqttBrokerStream)
	r.Post("/import/connections/{id}/mappings", h.ImportMappingCreateWeb)
	r.Post("/import/connections/{id}/mappings/bulk", h.ImportMappingBulkWeb)
	r.Get("/import/connections/{id}/suggestions", h.ImportSuggestionsWeb)
	r.Post("/import/connections/{id}/mappings/{mappingId}/delete-web", h.ImportMappingDeleteWeb)
	r.Post("/import/connections/{id}/mappings/{mappingId}/infrastructure", h.ImportMappingInfraWeb) // Anlage einer Zuordnung ändern (mapping_infra_edit.go)
	r.Get("/import/connections/{id}/preview", h.ExcelPreviewPage)
	r.Post("/import/connections/{id}/preview/refresh", h.ExcelRefreshValuesWeb)
	r.Get("/import/connections/{id}/browse", h.SQLBrowsePage)
	r.Post("/import/connections/{id}/browse/refresh", h.SQLRefreshValuesWeb)
	r.Get("/import/connections/{id}/response", h.ImportResponsePage)
	r.Post("/import/connections/{id}/response/refresh", h.ImportResponseRefreshWeb)
	r.Post("/import/connections/{id}/read/refresh", h.ModbusRefreshValuesWeb)
	r.Post("/import/connections/{id}/nodes/refresh", h.OPCUARefreshValuesWeb)
	r.Get("/import/mappings", h.ImportMappingsOverviewPage)
	// Berechnete Werte (virtuelle Messwerte) an der eingebauten Verbindung (calc_values.go)
	r.Get("/import/calc", h.CalcRedirectWeb)
	r.Get("/import/calc/inputs", h.CalcInputsWeb)                                    // wählbare Eingangswerte (Suche)
	r.Post("/import/calc/check", h.CalcCheckWeb)                                     // Formel prüfen, Probe mit den Werten von jetzt
	r.Post("/import/calc/values", h.CalcSaveWeb)                                     // anlegen oder ändern (JSON)
	r.Post("/import/calc/values/{id}/delete", h.CalcDeleteWeb)                       // berechneten Wert löschen
	r.Post("/import/calc/values/{id}/versions/{vid}/delete", h.CalcVersionDeleteWeb) // geplante Fassung löschen
	// ESPPDH: eigene Mess- und Zählgeräte auf ESP-Basis (esppdh.go)
	r.Get("/import/esppdh", h.EsppdhPage)
	r.Post("/import/esppdh", h.EsppdhCreateWeb)
	r.Get("/import/esppdh/vorlage", h.EsppdhWizardPage) // „Aus Vorlage“: Assistent in fünf Schritten (esppdh_wizard.go)
	r.Post("/import/esppdh/vorlage", h.EsppdhWizardPage)
	r.Get("/import/esppdh/vorlagen", h.EsppdhOwnPage) // eigene Vorlagen (esppdh_own.go)
	r.Post("/import/esppdh/vorlagen", h.EsppdhOwnCreateWeb)
	r.Get("/import/esppdh/vorlagen/{id}", h.EsppdhOwnPage)
	r.Post("/import/esppdh/vorlagen/{id}", h.EsppdhOwnSaveWeb)
	r.Post("/import/esppdh/vorlagen/{id}/freigeben", h.EsppdhOwnReleaseWeb)
	r.Post("/import/esppdh/vorlagen/{id}/verwerfen", h.EsppdhOwnDropWeb)
	r.Post("/import/esppdh/vorlagen/{id}/anbieten", h.EsppdhOwnOfferWeb)
	r.Post("/import/esppdh/vorlagen/{id}/delete", h.EsppdhOwnDeleteWeb)
	r.Post("/import/esppdh/{id}/grenzen", h.EsppdhLimitsWeb)     // Ampel und Meldung (esppdh_limits.go)
	r.Post("/import/esppdh/{id}/kalibrieren", h.EsppdhCalibrateWeb)
	r.Post("/import/esppdh/{id}/grundmass", h.EsppdhBaseWeb)
	r.Post("/import/esppdh/{id}/geprueft", h.EsppdhCheckedWeb)   // Inbetriebnahme: Wert ist plausibel
	r.Post("/import/esppdh/{id}/ergaenzen", h.EsppdhCompleteWeb) // fehlende Zuordnungen und Messstellen
	r.Get("/import/esppdh/{id}", h.EsppdhDevicePage)
	r.Post("/import/esppdh/{id}", h.EsppdhSaveWeb)
	r.Post("/import/esppdh/{id}/lock", h.EsppdhLockWeb)
	r.Post("/import/esppdh/{id}/password", h.EsppdhPasswordWeb)
	r.Post("/import/esppdh/{id}/web-password", h.EsppdhWebPasswordWeb)        // Kennwort der Webseite anzeigen (protokolliert)
	r.Post("/import/esppdh/{id}/web-password/new", h.EsppdhWebPasswordNewWeb) // neues Kennwort der Webseite
	r.Post("/import/esppdh/{id}/delete", h.EsppdhDeleteWeb)
	r.Get("/import/esppdh/{id}/config.yaml", h.EsppdhConfigWeb)
	r.Get("/import/esppdh/{id}/values", h.EsppdhValuesWeb)                   // letzte Werte, Handshake, Adresse (htmx, alle 10 s)
	r.Post("/import/esppdh/{id}/build", h.EsppdhBuildWeb)                    // Firmware bauen (esppdh_build.go)
	r.Get("/import/esppdh/{id}/build/{bid}", h.EsppdhBuildPartWeb)           // Verlauf eines Laufs (htmx, alle 2 s)
	r.Post("/import/esppdh/{id}/build/{bid}/cancel", h.EsppdhBuildCancelWeb) // Bau abbrechen
	r.Post("/import/esppdh/{id}/ota", h.EsppdhOTAPushWeb)                    // Firmware übers Netz aufspielen (esppdh_ota.go)
	r.Get("/import/esppdh/{id}/ota/{rid}", h.EsppdhOTAPartWeb)               // Verlauf eines Updates (htmx, alle 2 s)
	r.Post("/import/esppdh/ota-all", h.EsppdhOTAAllWeb)                      // Sammelaktion: Liste zur Bestätigung (esppdh_ota_batch.go)
	r.Post("/import/esppdh/ota-all/start", h.EsppdhOTAAllStartWeb)           // … starten
	r.Post("/import/esppdh/ota-all/{batch}/cancel", h.EsppdhOTAAllCancelWeb) // … abbrechen
	// Firmware herunterladen und per USB flashen (esppdh_flash.go): nur esppdh.edit am Gerät
	r.Get("/import/esppdh/{id}/firmware/{bid}/factory.bin", h.EsppdhFactoryWeb)
	r.Get("/import/esppdh/{id}/firmware/{bid}/ota.bin", h.EsppdhOTAWeb)
	r.Get("/import/esppdh/{id}/firmware/{bid}/manifest.json", h.EsppdhManifestWeb)
	r.Get("/static/vendor/esp-web-tools/{file}", h.EsppdhWebToolsWeb) // ESP Web Tools aus dem Programm, nie von außen
	// Verbindungsseiten (connection_detail.go)
	r.Get("/import/connections/{id}", h.ImportConnectionPage)
	r.Get("/export/connections/{id}", h.ExportConnectionPage)
	r.Post("/import/connections/{id}/checks", h.ImportConnectionChecksWeb)
	r.Post("/export/connections/{id}/checks", h.ExportConnectionChecksWeb)
	r.Post("/import/connections/{id}/queries", h.ConnectionQuerySaveWeb)
	r.Post("/import/connections/{id}/queries/run-all", h.ConnectionQueriesRunAllWeb)
	r.Post("/import/connections/{id}/queries/{qid}/run", h.ConnectionQueryRunWeb)
	r.Post("/import/connections/{id}/queries/{qid}/delete", h.ConnectionQueryDeleteWeb)
	r.Post("/import/connections/{id}/templates/save", h.ImportConnectionTemplateSaveWeb)
	r.Post("/export/connections/{id}/templates/save", h.ExportConnectionTemplateSaveWeb)
	r.Post("/import/connections/{id}/templates/{tid}/apply", h.ImportConnectionTemplateApplyWeb)
	r.Post("/export/connections/{id}/templates/{tid}/apply", h.ExportConnectionTemplateApplyWeb)
	r.Post("/import/connections/{id}/templates/{tid}/delete", h.ImportConnectionTemplateDeleteWeb)
	r.Post("/export/connections/{id}/templates/{tid}/delete", h.ExportConnectionTemplateDeleteWeb)
	r.Get("/export", h.ExportPage)
	r.Post("/export/connections", h.ExportConnectionCreateWeb)
	r.Post("/export/connections/fingerprint", h.MssqlFingerprintWeb("export"))
	r.Post("/export/connections/{id}/edit-web", h.ExportConnectionEditWeb)
	r.Post("/export/connections/{id}/delete-web", h.ExportConnectionDeleteWeb)
	r.Post("/export/connections/{id}/toggle-web", h.ExportConnectionToggleWeb)
	r.Get("/export/connections/{id}/preview", h.ExportPreviewPage)
	r.Post("/export/connections/{id}/preview/run", h.ExportRunWeb)
	// Efficio-Export (Energiedaten): Dateien, Protokoll, Verbindung testen (export_efficio.go)
	r.Get("/export/connections/{id}/efficio", h.EfficioPage)
	r.Get("/export/connections/{id}/efficio/files/{fileId}", h.EfficioDownload)
	r.Post("/export/connections/{id}/efficio/run-web", h.EfficioRunWeb)
	r.Post("/export/connections/{id}/efficio/test-web", h.EfficioTestWeb)
	r.Post("/export/connections/{id}/efficio/key-web", h.EfficioKeyWeb)
	r.Post("/export/connections/{id}/efficio/keys-web", h.FleetKeysWeb) // Kennungen des Fuhrpark-Exports (export_fuhrpark.go)
	r.Post("/export/connections/{id}/mappings", h.ExportMappingCreateWeb)
	r.Post("/export/connections/{id}/mappings/bulk", h.ExportMappingBulkWeb)
	r.Get("/export/connections/{id}/suggestions", h.ExportSuggestionsWeb)
	r.Post("/export/connections/{id}/mappings/{mappingId}/delete-web", h.ExportMappingDeleteWeb)
	r.Get("/export/templates", h.ExportTemplatesPage)
	r.Post("/export/templates", h.ExportTemplateCreateWeb)
	r.Post("/export/templates/{id}/edit-web", h.ExportTemplateEditWeb)
	r.Post("/export/templates/{id}/delete-web", h.ExportTemplateDeleteWeb)
	r.Get("/export/mappings", h.ExportMappingsOverviewPage)

	// Override-Anmeldung an Systemnutzer-Terminals
	r.Post("/override-login", h.OverrideLoginWeb)
	r.Post("/override-login/rfid", h.OverrideLoginRFIDWeb)
	r.Post("/override-logout", h.OverrideLogoutWeb)

	// HTMX partials
	r.Get("/api/activity", h.ActivityFeed)
	r.Get("/api/klang/stoerung", h.SoundFaultPoll) // neue Störung für den Störungsklang (sounds.go)
	r.Get("/api/presence", h.PresenceWeb)
	r.Get("/api/search", h.Search)
	r.Get("/api/palette", h.PaletteWeb) // Befehlszeile Strg+K des neuen Rahmens (palette.go)

	// Auth
	r.Get("/login", h.LoginPage)
	r.Post("/lang", h.LangSwitchWeb)
	r.Post("/login", h.LoginPost)
	r.Post("/login/rfid", h.LoginRFIDWeb)
	r.Get("/login/sso/start", h.SSOStart) // Anmeldung per SSO (sso_login.go)
	r.Get("/login/sso/callback/{id}", h.SSOCallback)
	r.Get("/login/forgot", h.LoginForgotPage)
	r.Get("/login/impressum", h.ImprintPublicPage) // ohne Anmeldung: nur Anbieter, Lizenz, Quellcode (imprint.go)
	r.Post("/login/forgot", h.LoginForgotPost)
	r.Get("/login/reset", h.LoginResetPage)
	r.Post("/login/reset", h.LoginResetPost)
	r.Get("/login/change", h.LoginChangePage) // Pflichtwechsel (password_policy.go)
	r.Post("/login/change", h.LoginChangePost)
	r.Get("/logout", h.Logout)
	r.Get("/login/2fa", h.LoginTwoFactorPage) // zweiter Faktor (twofa_login.go)
	r.Post("/login/2fa", h.LoginTwoFactorPost)
	r.Post("/login/passkey/start", h.LoginPasskeyStart) // Anmelden mit Passkey (passkey_login.go)
	r.Post("/login/passkey", h.LoginPasskeyPost)
	r.Post("/login/qr/start", h.LoginQRStart) // QR-Code statt Code (qr_login_pc.go)
	r.Get("/login/qr/status", h.LoginQRStatus)
	r.Post("/login/qr", h.LoginQRPost)
	r.Get("/am-pc-anmelden", h.QRApprovePage) // am Handy bestätigen (qr_login_phone.go)
	r.Post("/am-pc-anmelden", h.QRApproveScan)
	r.Post("/am-pc-anmelden/bestaetigen", h.QRApproveConfirm)
	r.Post("/am-pc-anmelden/ablehnen", h.QRApproveReject)
	r.Post("/session/aktiv", h.SessionActive) // gleitende Frist der installierten Web-App
	r.Get("/zwei-faktor", h.TwoFactorPage)    // eigener zweiter Faktor, Schalter, Zurücksetzen (twofa_page.go)
	r.Post("/zwei-faktor/einrichten", h.TwoFactorSetup)
	r.Post("/zwei-faktor/bestaetigen", h.TwoFactorConfirm)
	r.Post("/zwei-faktor/abschalten", h.TwoFactorDisable)
	r.Post("/zwei-faktor/codes", h.TwoFactorCodes)
	r.Post("/zwei-faktor/schalter", h.TwoFactorSwitchSave)
	r.Post("/zwei-faktor/zuruecksetzen/{id}", h.TwoFactorResetUser)
	r.Post("/zwei-faktor/passkey/einrichten", h.PasskeySetup) // passkey_page.go
	r.Post("/zwei-faktor/passkey/bestaetigen", h.PasskeyConfirm)
	r.Post("/zwei-faktor/passkey/{id}/entfernen", h.PasskeyRemove)
	r.Post("/zwei-faktor/handy/verknuepfen", h.QRPhoneLink) // qr_login_phone.go
	r.Post("/zwei-faktor/handy/{art}/{id}/entfernen", h.QRPhoneRemove)
	r.Post("/zwei-faktor/qr-schalter", h.QRSwitchSave)

	// Bildschirmschoner (screensaver.go): ohne Sitzungsprüfung (saverPublicPath), eigene Prüfung mit dem Ausweis
	r.Get("/schoner", h.SaverPage)
	r.Post("/schoner/start", h.SaverStart)
	r.Post("/schoner/entsperren", h.SaverUnlock)
	r.Get("/schoner/slides.json", h.SaverSlidesJSON)
	r.Get("/schoner/slides/{id}/image", h.SaverSlideImage)
	r.Get("/schoner/slides/{id}/asset/{aid}", h.SaverSlideAsset)
	// Windows-Programm (screensaver_pc_api.go, screensaver_pc_program.go): ohne Sitzung, eigene Prüfung über
	// Verteilcode, Gerätegeheimnis, PC-Ausweis bzw. Einmal-Code
	r.Post(schoner.PathPair, h.SaverPCPair)
	r.Post(schoner.PathLogin, h.SaverPCLogin)
	r.Post(schoner.PathLogout, h.SaverPCLogout)
	r.Get(schoner.PathProgram, h.SaverPCProgram)
	r.Get("/schoner/pc/datei/{code}", h.SaverPCDownload)
	// Pipinet (device_identity.go, screensaver_pc_api.go): signierte Geräteanfragen unter /screensaver, ohne Sitzung
	// und unabhängig vom Netzort; Koppeln und Nachrüsten prüfen Verteilcode bzw. altes Geheimnis und die Zone selbst
	r.Post(schoner.PathIDPair, h.SaverIDPair)
	r.Post(schoner.PathIDUpgrade, h.SaverIDUpgrade)
	r.With(h.deviceGuard("schoner-pc")).Post(schoner.PathIDLogin, h.SaverIDLogin)
	r.With(h.deviceGuard("schoner-pc")).Post(schoner.PathIDLogout, h.SaverIDLogout)
	r.Get(schoner.PathIDDownload+"{code}", h.SaverIDDownload)
	r.With(h.deviceGuard()).Post(schoner.PathIDRenew, h.IdentityRenew)
	// Gerät zuordnen (screensaver_device.go): hinter der Sitzungsprüfung; POST mit screensaver.assign (gateRules),
	// der Handler prüft Profil, Abteilung und Herkunft, GET ohne das Recht 403
	r.Get("/schoner/geraet", h.SaverDevicePage)
	r.Post("/schoner/geraet", h.SaverDeviceSave)

	return r
}

// ── Helpers ──────────────────────────────────────────────────

// loginBroken steht allein (ohne Vorlagen, Stil und Skripte): Genau die sind hier das Problem.
const loginBroken = `<!DOCTYPE html><html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>PDH</title></head>
<body><h1>Die Anmeldeseite kann gerade nicht angezeigt werden</h1>
<p>Bitte in ein paar Minuten neu laden. Bleibt die Meldung stehen, bitte die Administration informieren: Die Ursache steht im Server-Protokoll.</p>
<p><a href="/login">Neu laden</a></p></body></html>`

func (h *Handler) render(w http.ResponseWriter, tmpl string, data interface{}) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	t, err := h.tmpl.Clone()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	t = bindLang(t, langOf(data))
	if tmpl == "login" {
		var page bytes.Buffer
		lt, err := parsePages(t, "login.gohtml")
		if err == nil {
			err = lt.ExecuteTemplate(&page, "login.gohtml", data)
		}
		if err != nil {
			componentLog("http").Error().Err(err).Str("dateien", pdh.FilesSource()).Msg("anmeldeseite lässt sich nicht aufbauen")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(loginBroken))
			return
		}
		_, _ = w.Write(page.Bytes())
		return
	}
	if _, err2 := parsePages(t, tmpl+".gohtml"); err2 != nil {
		http.Error(w, "Parse: "+err2.Error(), 500)
		return
	}
	var page bytes.Buffer // erst ganz aufbauen: bei einem Fehler darf keine halbe Seite hinausgehen
	err3 := t.ExecuteTemplate(&page, frameTemplateName(data), data) // klassisch oder neuer Rahmen (ui_frame.go)
	if err3 != nil {
		http.Error(w, "Template-Fehler: "+err3.Error(), 500)
		return
	}
	_, _ = w.Write(page.Bytes())
}

func esc(s string) string {
	return template.HTMLEscapeString(s)
}

func jsesc(s string) string {
	return template.JSEscapeString(s)
}

func greeting() string {
	h := time.Now().Hour()
	if h < 12 {
		return "Morgen"
	}
	if h < 18 {
		return "Tag"
	}
	return "Abend"
}
func timeAgo(t time.Time) string {
	d := time.Since(t)
	if d < time.Minute {
		return "gerade eben"
	}
	if d < time.Hour {
		return fmt.Sprintf("vor %dmin", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("vor %dh", int(d.Hours()))
	}
	return fmt.Sprintf("vor %dd", int(d.Hours()/24))
}
func severityClass(s string) string {
	switch s {
	case "critical":
		return "b-red"
	case "high":
		return "b-red"
	case "medium":
		return "b-amber"
	default:
		return "b-gray"
	}
}

func priorityClass(p string) string {
	switch p {
	case "critical":
		return "b-red"
	case "high":
		return "b-red"
	case "medium":
		return "b-amber"
	default:
		return "b-blue"
	}
}

func priorityDot(p string) string {
	switch p {
	case "critical", "high":
		return "d-red"
	case "medium":
		return "d-amber"
	default:
		return "d-blue"
	}
}

func statusClass(s string) string {
	switch s {
	case "resolved", "closed", "done", "completed":
		return "b-green"
	case "in_progress", "active", "running":
		return "b-blue"
	case "open", "detected", "pending":
		return "b-amber"
	case "fault": // Rüstzeit mit Störmeldung
		return "b-red"
	default:
		return "b-gray"
	}
}

func statusLabel(s string) string {
	labels := map[string]string{
		"open": "Offen", "in_progress": "In Arbeit",
		"resolved": "Gelöst", "closed": "Geschlossen",
		"detected": "Erkannt", "analyzing": "Analysiert",
		"pending": "Wartet", "archive": "Archiv",
		"done": "Erledigt", "skipped": "Übersprungen",
		"planning": "Planung", "active": "Aktiv",
		"paused": "Pausiert", "completed": "Abgeschlossen",
	}
	if l, ok := labels[s]; ok {
		return l
	}
	return s
}

func faultBlinkClass(status string) string {
	if status == "detected" {
		return "blink-yellow"
	}
	return ""
}

func ticketBlinkClass(assignedTo *string, status string) string {
	if status == "open" && assignedTo == nil {
		return "blink-purple"
	}
	return ""
}

func maintenanceBlinkClass(dueDate time.Time) string {
	today := time.Now().Format("2006-01-02")
	tomorrow := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	due := dueDate.Format("2006-01-02")
	if due <= today {
		return "blink-red"
	}
	if due == tomorrow {
		return "blink-yellow"
	}
	return ""
}

func getUser(r *http.Request) *users.User {
	if u, ok := r.Context().Value("user").(*users.User); ok {
		return u
	}
	return &users.User{FirstName: "Gast", LastName: "", Role: "viewer"}
}

// baseData baut die auf jeder Seite benoetigten Basisdaten - inklusive der
// Auto-Logout-/Override-Felder, die base.gohtml global fuer den
// Inaktivitaets-Timer und die Override-Anmeldung braucht.
func (h *Handler) baseData(r *http.Request, page, title, ctxTitle string) BaseData {
	u := getUser(r)
	r = r.WithContext(h.withUserRow(r.Context(), u.ID)) // eine Abfrage fuer alle Benutzerspalten (user_row.go)
	isOverride := false
	if c, err := r.Cookie("pdh_return_token"); err == nil && c.Value != "" {
		isOverride = true
	}
	brand := h.branding()
	lang := h.requestLang(r)
	b := BaseData{
		Look:  h.appearance(r, brand),
		Lang:  lang,
		Title: tr(lang, title), Page: page,
		Back:          requestBack(r), // Rücksprung aus dem Lesebereich (?back=, feed_columns.go)
		ContextTitle:  tr(lang, ctxTitle),
		UserName:      u.FirstName + " " + u.LastName,
		UserFirstName: u.FirstName,
		UserLastName:  u.LastName,

		IsSystemUser:           u.IsSystemUser,
		CanChangePassword:      canChangeOwnPassword(u, isOverride),
		CanEnrollCard:          isOverride && h.canEnrollCardHere(r, u),
		CanUseMessenger:        h.rbac.HasPermissionForUser(u.ID, string(u.Role), permMessengerUse) && !u.IsSystemUser,
		IsOverrideSession:      isOverride,
		IsBoardVisit:           isBoardVisit(r),
		IdleTimeoutMinutes:     h.rbac.IdleTimeoutMinutes(),
		OverrideTimeoutMinutes: h.rbac.OverrideTimeoutMinutes(),
		IsAdmin:                u.Role == users.RoleAdmin,
		CanManageUsers:         h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_users"),
		CanManageRoles:         h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_roles"),
		CanManageLeitstand:     h.rbac.HasPermissionForUser(u.ID, string(u.Role), permLeitstand),
		CanImport:              h.rbac.HasPermissionForUser(u.ID, string(u.Role), "import.read"),
		CanSync:                h.rbac.HasPermissionForUser(u.ID, string(u.Role), permSyncView),
		CanServices:            h.rbac.HasPermissionForUser(u.ID, string(u.Role), permServicesView),
		CanServicesAdmin:       h.rbac.HasPermissionForUser(u.ID, string(u.Role), permServicesAdmin),
		CanDataNet:             h.rbac.HasPermissionForUser(u.ID, string(u.Role), permDataNetView),
		CanDirectoryEdit:       h.rbac.HasPermissionForUser(u.ID, string(u.Role), "directory.edit"),
		CanExport:              h.rbac.HasPermissionForUser(u.ID, string(u.Role), "export.read"),
		CanChat:                u.ID != "" && h.rbac.HasPermissionForUser(u.ID, string(u.Role), "chat.use"),
		Brand:                  brand,
		CompanyPrint:           companyPrintFor(h.company(r.Context())),
		CanEditInfra:           h.rbac.HasPermissionForUser(u.ID, string(u.Role), "infrastructure.edit"),
		CanViewInfra:           h.canViewInfra(r),
		CanProcurement:         h.canProcurement(r),
		CanPlanner:             h.canPlannerView(r),
		CanVPN:                 h.canVPNUse(r),
		CanMS:                  h.canMSView(r),
		CanInfraObligations:    h.canInfraObligations(r),
		CanTrainings:           h.rbac.HasPermissionForUser(u.ID, string(u.Role), trainingsPerm),
		CanCostCenters:         h.rbac.HasPermissionForUser(u.ID, string(u.Role), "costcenters.manage") || h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_roles"),
		CanStatistics:          h.statisticsForUser(u),
		CanEnergy:              h.rbac.HasPermissionForUser(u.ID, string(u.Role), permEnergyView) || h.rbac.HasPermissionForUser(u.ID, string(u.Role), permEnergyEdit),
		CanESPPDH:              h.rbac.HasPermissionForUser(u.ID, string(u.Role), permESPView) || h.rbac.HasPermissionForUser(u.ID, string(u.Role), permESPEdit),
		TerminalInfraID:        h.terminalInfraID(r),
		TestTerminal:           h.testViewName(r),
		CanBackup:              h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.backup"),
		CanPrinters:            h.rbac.HasPermissionForUser(u.ID, string(u.Role), "printers.manage"),
		CanKioskTerminals:      h.canManageKiosk(r),
		CanAppUse:              h.rbac.HasPermissionForUser(u.ID, string(u.Role), permAppUse),
		CanPrint:               h.rbac.HasPermissionForUser(u.ID, string(u.Role), "printers.use"),
		CanCleanup:             h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.cleanup"),
		CanServerConfig:        u.Role == users.RoleAdmin && h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.server_config"),
		IsBroker:               h.isBroker(r.Context(), u.ID),
	}
	if u.ID != "" && !u.IsSystemUser { // eigene Zeilenzahl im Lesebereich: das Menüband zeigt die Wahl (ribbon.go)
		own := h.ownAreaPrefs(r.Context(), u.ID)
		b.FeedRowsOwn, b.RibbonText = own.FeedRows, own.RibbonText
		b.PinDefault = own.PinDefault
		b.CanStartChoice = h.mayChooseStart(r.Context(), u.ID, string(u.Role))
		b.StartOwn, b.IdleOwn = own.Start, own.Idle
		if !b.IsOverrideSession && !b.IsBoardVisit {
			ds, di := h.deptStartIdle(r.Context(), u.ID)
			b.IdleTarget = choiceTarget(effectiveChoices(own, b.CanStartChoice, ds, di).Idle)
			if b.IdleTarget != "" {
				b.IdleJumpMinutes = h.rbac.IdleTimeoutMinutes() // gleiche Wartezeit wie die automatische Abmeldung (auch am gemerkten Gerät)
			}
		}
	}
	b.navCan = func(perm string) bool { return h.rbac.HasPermissionForUser(u.ID, string(u.Role), perm) } // Navigation: Einträge ohne Recht fehlen
	navSeen := map[string]bool{}
	b.navSees = func(kind string) bool {
		v, ok := navSeen[kind]
		if !ok {
			v = h.seesKind(r, kind)
			navSeen[kind] = v
		}
		return v
	}
	b.AuditAll = b.navCan("inventory.audit") && h.stockPermAll(r, "inventory.audit")
	b.labelDesign = b.navCan(permLabelsDesign) && h.hasPermEverywhere(r, permLabelsDesign)
	b.slidesAll = b.navCan(permFormsSlides) && h.hasPermEverywhere(r, permFormsSlides)
	if b.navCan(permFormsView) || b.navCan(permFormsCreate) {
		b.fillOn = h.fillEnabled(r.Context())
	}
	b.devicesAdmin = b.navCan(permDevicesAdmin) && h.hasPermEverywhere(r, permDevicesAdmin)
	b.attachCleanup = b.navCan(permAttachCleanup) && h.mayAttachCleanup(r)
	b.vaultOn = (b.navCan(permVaultUse) || b.navCan(permVaultView)) && h.vaultOn(r.Context())
	b.directorySync = b.navCan(permDirectorySync) && h.hasPermEverywhere(r, permDirectorySync)
	// Eintrag „Core-Einstellungen“ (nav.go): mindestens ein Abschnitt nach Einzelrecht
	b.coreSec = h.coreSectionsFor(r, &b)
	b.CanCoreSettings = coreSectionsAny(b.coreSec)
	if b.CanServices {
		b.ServiceList, _ = h.visibleServices(r) // je Dienst ein Band im Menüband (ribbon.go)
		b.HasServices = len(b.ServiceList) > 0
	}
	b.CanHostTerminal = u.ID != "" && !u.IsSystemUser && h.hasPermEverywhere(r, permHostTerminal)
	b.CanLogs = u.ID != "" && !u.IsSystemUser && h.canViewLogs(r)
	if u.ID != "" { // Bereichsrechte: nur Ausblenden, Gäste unverändert
		h.setAreaVisibility(r.Context(), &b, b.navCan)
	}
	b.Mirror = h.mirrorBanner(r)
	areasUID := u.ID
	if u.IsSystemUser { // Terminal des Systembenutzers: immer die Firmenvorgabe (ui_frame.go)
		areasUID = ""
	} else {
		b.UIFrame = h.userUIFrame(r.Context(), u.ID)
	}
	h.attachAppView(r, &b, u)
	b.NewFrame = b.AppView || h.frameFor(r.Context(), b.UIFrame)
	b.Nav = buildNav(&b, h.userNavLayout(r.Context(), u.ID)) // nach NewFrame: Seiten nur des neuen Rahmens
	if b.NewFrame && !u.IsSystemUser {
		b.TimeRunning = h.timeRunningFor(r.Context(), u.ID)
		b.TwoFactorHint = twoFactorHintFor(r, u.ID) && page != "two_factor"
		b.QRPhone = pwaClient(r) && qrPhoneMarked(r)
	}
	b.reqPath, b.reqQuery = r.URL.Path, r.URL.Query()
	if b.NewFrame {
		b.Rail = buildAreasAssigned(&b, h.areaPrefs(r.Context(), areasUID), r.URL.Query().Get("bereich"),
			h.navAssignment(r.Context()))
		b.quickOwn = h.ownQuick(r.Context(), areasUID)
		b.quickFirm = h.firmQuick(r.Context())
		if u.ID != "" && !u.IsSystemUser && !b.IsBoardVisit { // Rastermodus: nur Personen mit eigener Anmeldung (raster_layout.go)
			uid, ctx := u.ID, r.Context()
			b.raster = &rasterSlot{firmOK: h.hasPermEverywhere(r, permUIDefaults),
				load: func(page string) ([]byte, []byte, error) { return h.rasterRead(ctx, uid, page) }}
		}
		h.attachSettingsTree(r, &b) // Einstellseiten: Baum links (settings_frame.go)
		h.attachPeopleTree(r, &b)   // Personenseiten: Baum links (people_tree.go)
		b.Ribbon = ribbonFor(&b)
		b.TemplateTip = h.templateTipFor(r.Context(), &b)
		b.UsersOnline, b.UsersTotal = h.presenceCounts(r.Context())
	}
	if b.AppView {
		trimAppView(&b)
	}
	b.UserAvatar = h.userAvatarURL(r.Context(), u.ID)
	if u.ID != "" {
		b.UserKey = openedUserKey(u.ID)
	}
	if b.CanAppUse && h.db != nil {
		b.AppStoreSet, b.AppSelfSetup = h.appInstallState(r.Context())
	}
	b.PushEnabled = h.pushEnabledFor(r.Context())
	if lt := h.liveTranslateFor(r.Context(), u.ID); lt.On {
		b.LiveTranslateOn = true
		b.LiveTranslateAvail = h.liveTranslateAvailable()
		if b.LiveTranslateAvail {
			b.LiveTranslate = lt.Target
		}
	}
	b.Saver = h.saverBootFor(r, &b) // nach Seite, Systembenutzer und Kurzsitzung; Datenbank nur über den Zwischenspeicher
	if u.ID != "" && !u.IsSystemUser && !b.IsOverrideSession && !b.IsBoardVisit && h.hasPerm(r, permSaverChoice) {
		b.SaverChoice = true
		b.SaverOwnOn = saverChoiceOn(h.currentSaverSettings(r.Context()).On, h.ownAreaPrefs(r.Context(), u.ID).Saver)
	}
	if u.ID != "" && !u.IsSystemUser {
		own := h.ownAreaPrefs(r.Context(), u.ID)
		b.SoundWelcomeOwn, b.SoundFaultOwn = normWelcome(own.SndWelcome), normFault(own.SndFault)
		b.Sound = h.soundBootFor(r, &b, own)
	}
	if h.deviceRemembered(r, u.ID) {
		b.IdleTimeoutMinutes = 0 // wer angemeldet bleiben will, wird nicht nach Leerlauf abgemeldet
	}
	return b
}

func recordTable(refType string) (string, bool) {
	switch refType {
	case "ticket":
		return "tickets", true
	case "fault":
		return "faults", true
	case "maintenance_task":
		return "maintenance_tasks", true
	default:
		return "", false
	}
}

func nullID(value string) interface{} {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return value
}

// derefOr liefert *s, falls s nicht nil ist, sonst den Default-Wert.
func derefOr(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}

func optionalID(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func (h *Handler) infraName(ctx context.Context, id *string) string {
	if id == nil || strings.TrimSpace(*id) == "" || h.infra == nil {
		return ""
	}
	node, err := h.infra.GetByID(ctx, *id)
	if err != nil || node == nil {
		return ""
	}
	return node.Name
}

func (h *Handler) userOptions(ctx context.Context) []UserOption {
	list, err := h.users.List(ctx)
	if err != nil {
		return nil
	}
	opts := make([]UserOption, 0, len(list))
	for _, u := range list {
		opts = append(opts, UserOption{ID: u.ID, Name: strings.TrimSpace(u.FirstName + " " + u.LastName)})
	}
	return opts
}

// peopleTable: Datensatztypen mit den Spalten assigned_to und responsible_to.
func peopleTable(refType string) (string, bool) {
	switch refType {
	case "project":
		return "projects", true
	case setupRef:
		return "setup_times", true
	}
	return recordTable(refType)
}

func (h *Handler) recordPeople(ctx context.Context, refType, id string) RecordPeople {
	table, ok := peopleTable(refType)
	if !ok || h.db == nil {
		return RecordPeople{}
	}
	var assignedID, responsibleID *string
	var assignedName, responsibleName string
	query := fmt.Sprintf(`
		SELECT r.assigned_to::text, r.responsible_to::text,
		       COALESCE(au.first_name || ' ' || au.last_name, ''),
		       COALESCE(ru.first_name || ' ' || ru.last_name, '')
		FROM %s r
		LEFT JOIN users au ON r.assigned_to = au.id
		LEFT JOIN users ru ON r.responsible_to = ru.id
		WHERE r.id=$1`, table)
	if err := h.db.QueryRow(ctx, query, id).Scan(&assignedID, &responsibleID, &assignedName, &responsibleName); err != nil {
		return RecordPeople{}
	}
	result := RecordPeople{AssignedName: assignedName, ResponsibleName: responsibleName}
	if assignedID != nil {
		result.AssignedID = *assignedID
	}
	if responsibleID != nil {
		result.ResponsibleID = *responsibleID
	}
	return result
}

func (h *Handler) recordImageURL(ctx context.Context, refType, id string) string {
	table, ok := recordTable(refType)
	if !ok || h.db == nil {
		return ""
	}
	var path *string
	query := fmt.Sprintf(`
		SELECT a.filepath
		FROM %s r
		JOIN attachments a ON a.id = r.record_image_attachment_id
		WHERE r.id=$1`, table)
	if err := h.db.QueryRow(ctx, query, id).Scan(&path); err != nil || path == nil {
		return ""
	}
	return "/uploads/" + *path
}

// mayClearRecordInfra: Anlage eines Vorgangs entfernen. Ohne Anlage (und ohne Gruppe mit
// Abteilung) gehört der Vorgang keiner Abteilung mehr und wäre für Bearbeiter aller
// Abteilungen offen – das darf nur, wer das Bearbeiten-Recht überall hat (wie bei Projekten).
func (h *Handler) mayClearRecordInfra(r *http.Request, refType, table, id string) bool {
	perm := recordPerms[refAlias(refType)][0]
	if perm == "" {
		return false
	}
	if h.hasPermHook != nil {
		return h.hasPermHook(r, perm)
	}
	if h.rbac == nil || h.db == nil {
		return false
	}
	if all, _ := h.scopeHome(r, perm); all {
		return true
	}
	if src, ok := recordDeptSource[refAlias(refType)]; !ok || !src.group {
		return false
	}
	var keeps bool
	_ = h.db.QueryRow(r.Context(), fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s r JOIN user_groups g ON g.id = r.assigned_group_id
		WHERE r.id = $1::uuid AND g.department_id IS NOT NULL)`, table), id).Scan(&keeps)
	return keeps
}

func (h *Handler) updateInfrastructureWeb(w http.ResponseWriter, r *http.Request, refType string) {
	table, ok := recordTable(refType)
	if !ok || h.db == nil {
		http.Error(w, "ungültiger Datensatztyp", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	r.ParseForm()
	infraID := strings.TrimSpace(r.FormValue("infrastructure_id"))
	w.Header().Set("Content-Type", "text/html")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px">%s</div>`, esc(msg))
	}
	if infraID != "" {
		if !h.infraExists(r.Context(), infraID) {
			fail(http.StatusBadRequest, "Die gewählte Anlage wurde nicht gefunden.")
			return
		}
		if !h.mayAssignInfra(r, refType, id, infraID) {
			fail(http.StatusForbidden, errAssetDenied)
			return
		}
	}
	var oldID string
	_ = h.db.QueryRow(r.Context(), fmt.Sprintf(`SELECT COALESCE(infrastructure_id::text,'') FROM %s WHERE id=$1`, table), id).Scan(&oldID)
	if infraID == "" && oldID != "" && !h.mayClearRecordInfra(r, refType, table, id) {
		fail(http.StatusForbidden, "Die Anlage entfernen darf nur, wer das Recht in allen Abteilungen hat – sonst gehört der Vorgang keiner Abteilung mehr.")
		return
	}
	query := fmt.Sprintf(`UPDATE %s SET infrastructure_id=NULLIF($1,'')::uuid, updated_at=NOW() WHERE id=$2`, table)
	if _, err := h.db.Exec(r.Context(), query, infraID, id); err != nil {
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px">Fehler: %s</div>`, esc(err.Error()))
		return
	}
	// Historie mit Anlagenpfad statt Kennung, alter Wert inklusive
	pathOf := func(infra string) string {
		if infra == "" {
			return ""
		}
		if p := h.infraPath(r.Context(), infra); p != "" {
			return p
		}
		return infra
	}
	newLabel := pathOf(infraID)
	if oldID != infraID { // unverändert: kein Eintrag in der Historie
		h.addHistory(r.Context(), refType, id, "update", "infrastructure_id", pathOf(oldID), newLabel, "Infrastruktur geändert", getUser(r).ID)
	}
	if newLabel == "" {
		newLabel = "Keine Infrastruktur"
	}
	fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px">Gespeichert: %s</div>`, esc(newLabel))
}

// mayAssignInfra: darf die Person den Vorgang dieser Anlage zuordnen?
// Mit dem Bearbeiten-Recht am Vorgang muss das Recht auch für die Abteilung der
// neuen Anlage gelten – sonst ließe sich ein Vorgang in eine fremde Abteilung
// schieben. Wer nur als Beteiligter bearbeitet (ohne das Recht am Vorgang),
// darf Anlagen wählen, die er sehen darf (infrastructure.view samt Abteilung).
// Wer das Recht überall hat, wird nie eingeschränkt.
func (h *Handler) mayAssignInfra(r *http.Request, refType, recordID, infraID string) bool {
	perm := recordPerms[refType][0]
	if perm == "" {
		return false
	}
	if h.assetGuardFor(r, perm)(infraID) {
		return true
	}
	if h.hasPermRec(r, perm, refType, recordID) {
		return false // Recht am Vorgang, aber nicht in der Abteilung der neuen Anlage
	}
	return h.assetGuardFor(r, "infrastructure.view")(infraID)
}

// queryHistory liest bis zu limit Historieneinträge eines Datensatzes, neueste
// zuerst; bei gleichem Zeitstempel entscheidet die Kennung, damit die
// Reihenfolge fest bleibt. Fehler werden protokolliert, nicht verschluckt.
func (h *Handler) queryHistory(ctx context.Context, refType, id string, limit int) []HistoryView {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, `
		SELECT rh.action, COALESCE(rh.field_name,''), COALESCE(rh.old_value,''),
		       COALESCE(rh.new_value,''), COALESCE(rh.message,''),
		       COALESCE(u.first_name || ' ' || u.last_name, 'System'), rh.created_at
		FROM record_history rh
		LEFT JOIN users u ON rh.created_by = u.id
		WHERE rh.ref_type=$1 AND rh.ref_id=$2
		ORDER BY rh.created_at DESC, rh.id DESC
		LIMIT $3`, refType, id, limit)
	if err != nil {
		componentLog("historie").Error().Err(err).Str("ref", refType).Str("id", id).Msg("historie lesen")
		return nil
	}
	defer rows.Close()
	var list []HistoryView
	for rows.Next() {
		var item HistoryView
		if err := rows.Scan(&item.Action, &item.FieldName, &item.OldValue, &item.NewValue, &item.Message, &item.UserName, &item.At); err != nil {
			componentLog("historie").Error().Err(err).Str("ref", refType).Str("id", id).Msg("historie lesen")
			continue
		}
		item.CreatedAt = item.At.Format("02.01.2006 15:04")
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		componentLog("historie").Error().Err(err).Str("ref", refType).Str("id", id).Msg("historie lesen")
	}
	return list
}

// recordHistory: die letzten 30 Einträge (Explorer-Protokoll).
func (h *Handler) recordHistory(ctx context.Context, refType, id string) []HistoryView {
	return h.queryHistory(ctx, refType, id, 30)
}

// historyCap: so viele Einträge je Datensatz werden höchstens berücksichtigt
// (Sortieren und Zusammenfassen rechnen über alle, nicht nur über die gezeigten).
// Variable statt Konstante, damit ein Test die Grenze herabsetzen kann.
var historyCap = 5000

// recordHistoryAll liefert die Historie eines Datensatzes, neueste zuerst.
// capped: es gab mehr als historyCap Einträge, zurück kommen die neuesten.
func (h *Handler) recordHistoryAll(ctx context.Context, refType, id string) (rows []HistoryView, capped bool) {
	rows = h.queryHistory(ctx, refType, id, historyCap+1)
	if len(rows) > historyCap {
		return rows[:historyCap], true
	}
	return rows, false
}

func (h *Handler) addHistory(ctx context.Context, refType, id, action, field, oldValue, newValue, message, userID string) {
	if h.db == nil {
		return
	}
	_ = writeHistory(ctx, h.db, refType, id, action, field, oldValue, newValue, message, userID)
}

// writeHistory: Verlaufseintrag über q, z. B. in der Transaktion der Änderung.
func writeHistory(ctx context.Context, q identityExecer, refType, id, action, field, oldValue, newValue, message, userID string) error {
	_, err := q.Exec(ctx, `
		INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		refType, id, action, field, oldValue, newValue, message, nullID(userID))
	return err
}

func (h *Handler) RecordPeopleWeb(w http.ResponseWriter, r *http.Request) {
	refType := chi.URLParam(r, "refType")
	id := chi.URLParam(r, "id")
	table, ok := peopleTable(refType)
	if !ok {
		http.Error(w, "unbekannter datensatztyp", http.StatusBadRequest)
		return
	}
	r.ParseForm()
	u := getUser(r)
	if refType == setupRef { // eigener Weg mit setup.edit (SetupPeopleWeb)
		http.Error(w, "unbekannter datensatztyp", http.StatusBadRequest)
		return
	}
	// mehrere Zuständige (assignees_web.go)
	multi := r.Form.Get("assignees_sent") != "" && assignees.Supported(refType)
	old := h.recordPeople(r.Context(), refType, id)
	assigned := r.FormValue("assigned_to")
	responsible := r.FormValue("responsible_to")
	if multi {
		if !h.savePeopleWithAssignees(w, r, refType, id, table) {
			return
		}
		assigned, responsible = old.AssignedID, old.ResponsibleID // Historie ist geschrieben
	} else {
		// nur Felder ändern, die das Formular schickt: ein fehlendes Feld leert nichts
		_, hasAssigned := r.Form["assigned_to"]
		if !hasAssigned {
			assigned = old.AssignedID
		}
		_, hasResponsible := r.Form["responsible_to"]
		if !hasResponsible {
			responsible = old.ResponsibleID
		}
		hand := ""
		if refType == assignees.Maintenance {
			// von Hand besetzt: der Wartungsplan überschreibt die Zuständigen nicht mehr (im selben Schritt)
			hand = `, staff_manual = staff_manual OR ($4::boolean AND assigned_to IS DISTINCT FROM $1::uuid)`
		}
		_, err := h.db.Exec(r.Context(), fmt.Sprintf(`
		UPDATE %s SET assigned_to = CASE WHEN $4::boolean THEN $1::uuid ELSE assigned_to END,
			responsible_to = CASE WHEN $5::boolean THEN $2::uuid ELSE responsible_to END, updated_at=NOW()%s WHERE id=$3`, table, hand),
			nullID(assigned), nullID(responsible), id, hasAssigned, hasResponsible)
		if err != nil {
			http.Error(w, database.UserError(err).Error(), http.StatusInternalServerError)
			return
		}
	}
	if refType == "project" {
		// Leitung und Zuständige gehören zu den Personen der Anlagen im Bau: Sicht sofort neu
		// (vor allem „entfernt → sieht nichts mehr“; der zweite Server nach constructionTTL)
		h.forgetConstruction()
	}
	if old.AssignedID != assigned {
		h.addHistory(r.Context(), refType, id, "people", "assigned_to", old.AssignedID, assigned, "Zugewiesener Mitarbeiter geändert", u.ID)
	}
	if old.ResponsibleID != responsible {
		h.addHistory(r.Context(), refType, id, "people", "responsible_to", old.ResponsibleID, responsible, "Verantwortlicher Mitarbeiter geändert", u.ID)
	}
	if err := h.setRecordGroup(r, refType, id); err != nil {
		http.Error(w, database.UserError(err).Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<span style="color:var(--green);font-size:12px"><i class="ti ti-check"></i> Zuständigkeit gespeichert</span>`)
}

func (h *Handler) RecordArchiveWeb(w http.ResponseWriter, r *http.Request) {
	refType := chi.URLParam(r, "refType")
	id := chi.URLParam(r, "id")
	u := getUser(r)
	var err error
	switch refType {
	case "ticket":
		err = h.tickets.QuickResolve(r.Context(), id, "Archiviert", "", u.ID, true)
	case "fault":
		err = h.faults.QuickResolve(r.Context(), id, "Archiviert", "", u.ID, true)
	default:
		http.Error(w, "unbekannter datensatztyp", http.StatusBadRequest)
		return
	}
	if writeRootCauseErr(w, err) {
		return
	}
	if err != nil {
		http.Error(w, err.Error(), refusedCode(err, http.StatusInternalServerError))
		return
	}
	h.addHistory(r.Context(), refType, id, "archive", "archived_at", "", time.Now().Format(time.RFC3339), "Datensatz archiviert", u.ID)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<span style="color:var(--green);font-size:12px"><i class="ti ti-archive"></i> Archiviert</span>`)
}

// ── Seiten ───────────────────────────────────────────────────

func (h *Handler) Dashboard(w http.ResponseWriter, r *http.Request) {
	// Terminal mit eigenem Leitstand startet dort (leitstand_boards.go)
	if to := h.terminalLeitstandStart(r); to != "" {
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	if on, may := h.appViewFor(r); on && (r.URL.RawQuery == "" || !may) { // Adresse der Web-App (app_view.go)
		http.Redirect(w, r, h.appHome(r.Context()), http.StatusFound)
		return
	}
	ctx := r.Context()
	u := getUser(r)
	now := time.Now()

	// Inhalt kommt aus den Widgets (dashboard_widgets.go); hier nur Kopf,
	// rechte Seitenleiste und die Vorgänge für Tabelle und Zeitstrahl.
	data := DashboardData{
		BaseData:    h.baseData(r, "dashboard", "Dashboard", "Offene Tickets"),
		Greeting:    greeting(),
		DateStr:     longDate(h.requestLang(r), now),
		CompanyLine: companyHeadline(h.company(ctx)),
	}
	data.Widgets, data.WidgetCatalog, _ = h.dashboardWidgetViews(r)
	if h.canViewInfra(r) {
		data.WatchBoards = h.watchBoards(ctx, u.ID, h.canManageWatch(r))
	}
	data.ProjectOpts = h.timelineProjectOptions(r)

	// Rechte Seitenleiste: neue offene Tickets
	if tl, err := h.tickets.List(ctx, ""); err == nil {
		for _, t := range tl {
			if len(data.OpenTickets) < 5 && t.Status == "open" {
				data.OpenTickets = append(data.OpenTickets, TicketView{
					ID: t.ID, Title: t.Title,
					Priority: string(t.Priority), PriorityClass: priorityClass(string(t.Priority)),
					PriorityDot: priorityDot(string(t.Priority)),
					BlinkClass:  ticketBlinkClass(t.AssignedTo, string(t.Status)),
				})
			}
		}
	}

	// ── Vorgänge für die Widgets Tabelle und Zeitstrahl ──
	data.GanttItems = h.scopeGantt(ctx, h.requestScope(r), h.buildDashboardGantt(ctx, now))
	h.openItemDetails(ctx, h.requestScope(r), data.GanttItems) // Angaben für Kacheln und Board (dashboard_view.go)

	h.render(w, "dashboard", data)
}

// buildDashboardGantt führt Aufgaben, Tickets, Wartungsaufträge und
// Störungen zu einer einheitlichen Zeitstrahl-Liste fürs Dashboard
// zusammen. Objekte ohne echtes Fälligkeitsdatum bekommen ein vorläufiges
// Enddatum (Erstellungsdatum + 30 Tage) und werden als "vorläufig"
// markiert, damit das Template die Balkenfarbe entsprechend ausblassen
// kann.
func (h *Handler) buildDashboardGantt(ctx context.Context, now time.Time) []GanttItem {
	const recentDoneWindow = 14 * 24 * time.Hour
	var items []GanttItem

	// Aufgaben
	tl, err := h.tasks.List(ctx, "", "", false)
	if err != nil {
		log.Error().Err(err).Msg("dashboard-gantt: aufgaben laden fehlgeschlagen")
	}
	if err == nil {
		for _, t := range tl {
			isDone := t.Status == tasks.StatusResolved || t.Status == tasks.StatusClosed
			start := t.CreatedAt
			if t.StartDate != nil {
				start = *t.StartDate
			}
			end := start.AddDate(0, 0, 30)
			provisional := true
			if t.DueDate != nil {
				end = *t.DueDate
				provisional = false
			}
			if isDone {
				if t.ResolvedAt != nil {
					if now.Sub(*t.ResolvedAt) > recentDoneWindow {
						continue
					}
					end = *t.ResolvedAt
				}
				provisional = false
			}
			color := t.Color
			if color == "" {
				color = "#9d7fc9" // Aufgabe (Standardfarbe) - synchron mit dem Leitstand-Zeitstrahl
			}
			items = append(items, GanttItem{
				ID: t.ID, RefType: "task", Number: vorgNr("task", t.Number), Title: t.Title,
				StartISO: start.Format("2006-01-02"), EndISO: end.Format("2006-01-02"),
				IsProvisional: provisional, IsDone: isDone, IsRunning: t.Status == "in_progress", Color: color,
				IsLater:         !isDone && t.DueDate != nil && taskIsLater(*t.DueDate, now),
				DetailURL:       "/tasks/" + t.ID,
				DueDateEndpoint: "/api/v1/tasks/" + t.ID + "/edit",
			})
		}
	}

	// Tickets: offene und erledigte, noch nicht archivierte (die zuletzt erledigten
	// zeigt der Zeitstrahl 14 Tage; seit 0.82.102 liefert List("") nur offene)
	if tl, err := h.tickets.List(ctx, ""); err == nil {
		if dl, err := h.tickets.List(ctx, "done"); err == nil {
			tl = append(tl, dl...)
		}
		for _, t := range tl {
			isDone := t.Status == "resolved" || t.Status == "closed"
			start := t.CreatedAt
			end := start.AddDate(0, 0, 30)
			provisional := true
			if t.DueDate != nil {
				end = *t.DueDate
				provisional = false
			}
			if isDone {
				if t.ResolvedAt != nil {
					if now.Sub(*t.ResolvedAt) > recentDoneWindow {
						continue
					}
					end = *t.ResolvedAt
				}
				provisional = false
			}
			items = append(items, GanttItem{
				ID: t.ID, RefType: "ticket", Number: vorgNr("ticket", t.Number), Title: t.Title,
				StartISO: start.Format("2006-01-02"), EndISO: end.Format("2006-01-02"),
				IsProvisional: provisional, IsDone: isDone, IsRunning: t.Status == "in_progress", Color: "#4b9fc4", // synchron mit dem Leitstand-Zeitstrahl
				DetailURL:       "/tickets/" + t.ID,
				DueDateEndpoint: "/api/v1/tickets/" + t.ID + "/due-date",
			})
		}
	}

	// Wartungsaufträge
	if ml, err := h.maint.ListTasks(ctx, "", ""); err == nil {
		for _, m := range ml {
			if m.Status == maintenance.TaskSkipped {
				continue
			}
			isDone := m.Status == maintenance.TaskDone
			start := m.CreatedAt
			end := m.DueDate // immer gesetzt, nie vorläufig
			if isDone {
				if m.CompletedAt != nil {
					if now.Sub(*m.CompletedAt) > recentDoneWindow {
						continue
					}
					end = *m.CompletedAt
				}
			}
			items = append(items, GanttItem{
				ID: m.ID, RefType: "maintenance", Number: vorgNr("maintenance", m.Number), Title: m.Title,
				StartISO: start.Format("2006-01-02"), EndISO: end.Format("2006-01-02"),
				IsProvisional: false, IsDone: isDone, IsRunning: m.Status == maintenance.TaskInProgress, Color: "#c99a3c", // synchron mit dem Leitstand-Zeitstrahl
				IsUpcoming:      maintUpcoming(m, now),
				DetailURL:       "/maintenance/tasks/" + m.ID,
				DueDateEndpoint: "/api/v1/maintenance/tasks/" + m.ID + "/due-date",
			})
		}
	}

	// Störungen: offene und erledigte, noch nicht archivierte (wie die Tickets)
	if fl, err := h.faults.List(ctx, ""); err == nil {
		if dl, err := h.faults.List(ctx, "done"); err == nil {
			fl = append(fl, dl...)
		}
		for _, f := range fl {
			isDone := f.Status == "resolved" || f.Status == "closed"
			start := f.DetectedAt
			end := start.AddDate(0, 0, 30)
			provisional := true
			if f.DueDate != nil {
				end = *f.DueDate
				provisional = false
			}
			if isDone {
				if f.ResolvedAt != nil {
					if now.Sub(*f.ResolvedAt) > recentDoneWindow {
						continue
					}
					end = *f.ResolvedAt
				}
				provisional = false
			}
			items = append(items, GanttItem{
				ID: f.ID, RefType: "fault", Number: vorgNr("fault", f.Number), Title: f.Title,
				StartISO: start.Format("2006-01-02"), EndISO: end.Format("2006-01-02"),
				IsProvisional: provisional, IsDone: isDone, IsRunning: f.Status == "in_progress", Color: "#3fae86", // synchron mit dem Leitstand-Zeitstrahl
				DetailURL:       "/faults/" + f.ID,
				DueDateEndpoint: "/api/v1/faults/" + f.ID + "/due-date",
			})
		}
	}

	// geplante Wartungstermine (Jahresplan) der nächsten 12 Monate
	items = append(items, h.ganttVisits(ctx, now)...)

	// nicht zugewiesen: weder Person noch Gruppe (Aufgaben: keine Beteiligten)
	if open := h.unassignedRecords(ctx); len(open) > 0 {
		for i := range items {
			if !items[i].IsDone && open[items[i].RefType+":"+items[i].ID] {
				items[i].IsUnassigned = true
			}
		}
	}
	return items
}

func (h *Handler) Faults(w http.ResponseWriter, r *http.Request) {
	h.WorkBoardPage(w, r, "fault") // Arbeitsbereich wie der KVP (work_board.go)
}

func (h *Handler) Tickets(w http.ResponseWriter, r *http.Request) {
	h.WorkBoardPage(w, r, "ticket") // Arbeitsbereich wie der KVP (work_board.go)
}

func (h *Handler) CreateFault(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	symptomsRaw := r.FormValue("symptoms")
	var symptoms []string
	for _, s := range strings.Split(symptomsRaw, ",") {
		if s := strings.TrimSpace(s); s != "" {
			symptoms = append(symptoms, s)
		}
	}
	in := &faults.CreateFaultInput{
		Title:         r.FormValue("title"),
		Description:   r.FormValue("description"),
		Symptoms:      symptoms,
		Severity:      faults.Severity(r.FormValue("severity")),
		AssignedTo:    optionalID(r.FormValue("assigned_to")),
		ResponsibleTo: optionalID(r.FormValue("responsible_to")),
		Origin:        recorigin.Web,
	}
	err := response.Need("title", in.Title, "Bitte einen Titel angeben")
	if err == nil {
		_, err = h.faults.Create(r.Context(), in, u.ID)
	}
	if err != nil {
		h.refuseForm(w, r, err)
		return
	}
	h.Faults(w, r)
}

// AnalyzeFault: Copilot-Analyse ausfuehren und das Ergebnis bzw. den genauen
// Fehler anzeigen (frueher lief sie unsichtbar im Hintergrund, Fehler gingen verloren).
func (h *Handler) AnalyzeFault(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx, cancel := context.WithTimeout(r.Context(), 290*time.Second)
	defer cancel()
	_, err := h.faults.Analyze(ctx, id)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		componentLog("copilot").Error().Err(err).Str("stoerung", id).Msg("analyse fehlgeschlagen")
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px;margin-top:8px;text-align:left"><i class="ti ti-alert-circle"></i> Analyse fehlgeschlagen: %s</div>`, esc(err.Error()))
		return
	}
	w.Header().Set("HX-Refresh", "true")
	fmt.Fprint(w, `<div style="color:var(--green);font-size:12px;margin-top:8px"><i class="ti ti-check"></i> Analyse fertig</div>`)
}

// CopilotAskWeb: POST /copilot/ask (q, fault) – Fragen aus der Copilot-Seitenleiste.
// Mit Stoerungs-ID im Kontext dieser Stoerung, sonst allgemein.
func (h *Handler) CopilotAskWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	q := strings.TrimSpace(r.FormValue("q"))
	if q == "" || len([]rune(q)) > 2000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Bitte eine Frage eingeben (höchstens 2000 Zeichen)."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 290*time.Second)
	defer cancel()
	u := getUser(r)
	// Frage von einer Verbindungsseite: Format und Leserecht zuerst
	var conn *copilotConn
	var energy *copilotEnergy // Frage von der Seite „Messstellen“ (energy_copilot.go)
	var espTpl *copilotESPPDH // Frage von der Seite „Eigene Vorlagen“ (esppdh_copilot.go)
	if ref := strings.TrimSpace(r.FormValue("conn")); ref == proposalESPPDH {
		if espTpl = h.buildESPPDHCopilot(r); espTpl == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Kein Zugriff auf die ESPPDH-Vorlagen."})
			return
		}
	} else if ref == proposalEnergy {
		if energy = h.buildEnergyCopilot(r); energy == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Kein Zugriff auf die Messstellen."})
			return
		}
	} else if ref != "" {
		m := copilotConnRe.FindStringSubmatch(ref)
		if m == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Ungültige Verbindung."})
			return
		}
		var err error
		if conn, err = h.buildCopilotConn(ctx, r, m[1], m[2]); err != nil {
			status := http.StatusNotFound
			switch err {
			case errCopilotConnBad:
				status = http.StatusBadRequest
			case errCopilotConnDenied:
				status = http.StatusForbidden
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
	}
	scope := h.requestScope(r)
	fid := strings.TrimSpace(r.FormValue("fault"))
	if fid != "" && (!uuidInPathRe.MatchString(fid) || (scope != nil && !h.recordInScope(ctx, scope, "fault", fid))) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Kein Zugriff auf diese Störung."})
		return
	}
	// Copilot mit PDH-Daten (copilot_data.go): liest mit den Rechten der fragenden Person
	d := &copilotData{h: h, userID: u.ID, scope: scope, conn: conn, energy: energy, esppdh: espTpl, can: func(p string) bool { return h.viewCan(r, p) }}
	d.web = conn != nil && conn.Kind != calc.Kind && r.FormValue("web") == "1" // Vorlage aus dem Internet nur auf Wunsch, nie auf „Berechnete Werte“
	d.limitProjects(r)                                                         // Projekte nur mit Ansichtsrecht oder als Beteiligte
	d.limitStock(r)                                                            // Lager nur in den Abteilungen der Person
	reply, sources, links, err := h.askCopilot(ctx, d, strings.TrimSpace(u.FirstName+" "+u.LastName), q, fid)
	if err != nil {
		componentLog("copilot").Error().Err(err).Msg("frage fehlgeschlagen")
		// bewusst 200: Reverse-Proxys (Cloudflare, Nginx) ersetzen 502-Antworten
		// durch eigene Fehlerseiten – dann ginge der eigentliche Grund verloren
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	out := map[string]any{"reply": reply, "sources": sources}
	if len(links) > 0 {
		out["links"] = links // Quellen aus dem Internet (nur Verbindungsseiten)
	}
	if conn != nil && conn.Proposal != nil {
		out["proposal"] = proposalView(conn.Proposal)
	}
	if energy != nil && energy.Proposal != nil {
		out["proposal"] = proposalView(energy.Proposal)
	}
	if espTpl != nil && espTpl.Proposal != nil {
		out["proposal"] = proposalView(espTpl.Proposal)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) CreateTicket(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	in := &tickets.CreateInput{
		Title:         r.FormValue("title"),
		Description:   r.FormValue("description"),
		Priority:      tickets.Priority(r.FormValue("priority")),
		AssignedTo:    optionalID(r.FormValue("assigned_to")),
		ResponsibleTo: optionalID(r.FormValue("responsible_to")),
		Origin:        recorigin.Web,
	}
	err := response.Need("title", in.Title, "Bitte einen Titel angeben")
	if err == nil {
		_, err = h.tickets.Create(r.Context(), in, u.ID)
	}
	if err != nil {
		h.refuseForm(w, r, err)
		return
	}
	h.Tickets(w, r)
}

func (h *Handler) CreatePart(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	minQty, _ := strconv.ParseFloat(r.FormValue("min_qty"), 64)
	in := &inventory.CreatePartInput{
		PartNumber:   r.FormValue("part_number"),
		Name:         r.FormValue("name"),
		Manufacturer: r.FormValue("manufacturer"),
		Category:     r.FormValue("category"),
		MinQty:       minQty,
	}
	err := response.Need("part_number", in.PartNumber, "Bitte eine Teilenummer angeben")
	if err == nil {
		err = response.Need("name", in.Name, "Bitte einen Namen angeben")
	}
	if err == nil {
		_, err = h.inv.Create(r.Context(), in, u.ID)
	}
	if err != nil {
		h.refuseForm(w, r, err)
		return
	}
	h.Inventory(w, r)
}

func (h *Handler) ActivityFeed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	fmt.Fprintf(w, `
<div class="act-item"><div class="act-dot d-green"></div><div class="act-text">Server läuft</div><div class="act-time">jetzt</div></div>
<div class="act-item"><div class="act-dot d-blue"></div><div class="act-text">PDH v%s</div><div class="act-time">aktiv</div></div>
`, template.HTMLEscapeString(pdh.Version()))
}

func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if len(q) < 2 {
		w.Write([]byte(""))
		return
	}
	w.Header().Set("Content-Type", "text/html")

	// dieselbe Sicht wie Strg+K (palette.go): Recht am Datensatz, von einem gesperrten Teilbaum im
	// Bau nur der oberste Knoten mit Schild; ist der Stand nicht ladbar, keine Anlagen
	results := h.paletteAssetsFor(r, q)
	if len(results) == 0 {
		fmt.Fprintf(w, `<div style="color:var(--muted);padding:4px 0;font-size:11px">Keine Ergebnisse</div>`)
		return
	}
	for _, item := range results {
		info := esc(item.Type)
		if item.Construction {
			info = esc(tr(h.requestLang(r), "Im Bau"))
		}
		fmt.Fprintf(w, `<div class="act-item"><div class="act-dot d-blue"></div><div class="act-text">%s</div><div class="act-time" style="font-size:10px">%s</div></div>`, esc(item.Name), info)
	}
}

// Platzhalter-Seiten

type TimePageData struct {
	BaseData
	// Auswahl im Baum links: Name und Adresse zum Aufheben (plan_tree.go)
	Selection, SelectionClear string
	TodayStr                  string
	WeekStr                   string
	TodayCount                int
	Entries                   []TimeEntryView
	Running                   *TimeEntryView
	IsAdmin                   bool
	Users                     []UserOption
	FilterUser                string
	FilterRange               string
	FilterRaster              string
	RangeFromISO              string
	RangeToISO                string
	// Von Kollegen eingetragene, noch zu bestaetigende eigene Zeiten
	// (Abschluss-Assistent, "wer war dabei") – unabhaengig vom Zeitraum
	PendingEntries []TimeEntryView
	TextOpen       []TimeEntryView // eigene Zeiten vom Team-Gerät ohne Text (time_text.go)
	Activities     []activityGroup // Auswahl „Tätigkeit“ (costcenters_web.go)

	// Baustein Liste (time_list.go, 0.82.96)
	From, To         string // Zeitraum (JJJJ-MM-TT)
	Presets          []TimePreset
	Tab              string
	Tabs             []ListTab
	Tools            listTools
	Grouped          bool
	Groups           []listGroup[TimeEntryView]
	PersonSums       []TimePersonSum
	TotalStr         string
	TotalSplit       *TimeSplitView // Summe nach Produktionszeit (nil = keine)
	Forgotten        []TimeForgottenRow
	Capped           bool
	Error            string
	Filter           TimeFilterView
	Teams, Depts     []partnerOption
	CostCenters      []partnerOption
	Targets          []partnerOption
	Origins          []partnerOption
	CanAttendance    bool
	GroupSumsPartial bool   // Liste gekappt: Summen der Gruppen nur über die gezeigten Zeilen
	TimelineOff      bool   // Zeitraum zu lang für den Zeitstrahl
	RangeLabel       string // Zeitraum für Anwender („01.12.2026 – 07.12.2026“)
}

// TimePreset: Schnellwahl des Zeitraums (Heute, Diese Woche, Dieser Monat).
type TimePreset struct {
	Key, URL string
	Active   bool
}

// TimeFilterView: gewählte Filter der Zeitbuchungen.
type TimeFilterView struct {
	Person, Team, Dept, Infra, InfraLabel, Target, CostCenter, Activity, Origin string
	PersonDept                                                                  string // Abteilung der Person (Baum links)
}

type TimeEntryView struct {
	SplitFree, SplitWeighted string // davon produktionsfrei; gewertet, wenn ein Faktor abweicht
	ID                       string
	Description              string
	Title                    string // Anzeigetext: „Anlage: …“, „IT-Asset: …“, „Sonstiges: …“ bei Zielen ohne Vorgang, sonst die Beschreibung
	TargetKind               string // plant, it_asset, other oder leer
	RefTypeLabel             string
	RefTypeDot               string
	StartedStr               string
	EndedStr                 string
	StartedISO               string
	StartedMs                int64 // Beginn als Unix-Millisekunden (Live-Timer)
	EndedISO                 string
	DurationStr              string
	Running                  bool
	InfraName                string
	InfraID                  string // Anlage/Kostenstelle der Buchung (Fenster „Eintrag bearbeiten“)
	ActivityID               string // Tätigkeit (cost_activities)
	ActivityName             string
	UserName                 string
	CanEdit                  bool
	RecArchived              bool   // Vorgang archiviert: Ändern und Löschen nur mit Grund (archive_guard.go)
	Pending                  bool   // unbestaetigt (gelb)
	PendingFrom              string // eingetragen von
	TextOpen                 bool   // Text fehlt noch (time_text.go)
	Mine                     bool   // eigener Eintrag (darf bestaetigt werden)
	Origin                   string // Herkunft: PDH oder Terminal
	InfraPath                string // Pfad der Anlage/Kostenstelle
	KindIcon                 string // Art-Symbol des Vorgangs (nur neuer Rahmen, nur Buchungen mit Vorgang)
	userID                   string
	minutes                  int  // Dauer für Summen (laufend = 0)
	Masked                   bool // Titel eines Vorgangs, den die Person nicht sieht (time_titles.go)
}

func timeRefLabel(t timetracking.RefType) string {
	switch t {
	case timetracking.RefFault:
		return "Störung"
	case timetracking.RefTicket:
		return "Ticket"
	case timetracking.RefMaintenance:
		return "Wartung"
	case timetracking.RefTask:
		return "Aufgabe"
	case timetracking.RefProduction:
		return "Sonstiges"
	default:
		return string(t)
	}
}

// timeEntryTypeLabel: Typ einer Buchung – bei Zielen ohne Vorgang „Anlage“, „IT-Asset“ oder „Sonstiges“.
func timeEntryTypeLabel(e *timetracking.TimeEntry) string {
	if e.TargetKind != nil && timetracking.ValidTarget(*e.TargetKind) {
		return timetracking.TargetLabel(*e.TargetKind)
	}
	return timeRefLabel(e.RefType)
}

func targetKindText(e *timetracking.TimeEntry) string {
	if e.TargetKind != nil {
		return *e.TargetKind
	}
	return ""
}

func timeRefDot(t timetracking.RefType) string {
	switch t {
	case timetracking.RefFault:
		return "d-red"
	case timetracking.RefTicket:
		return "d-blue"
	case timetracking.RefMaintenance:
		return "d-amber"
	default:
		return "d-green"
	}
}

func durationText(min int) string { return protocol.DurationText(min) }

// entryDuration: Dauer einer Buchung für die Anzeige. Eine kurze Buchung zählt als 1 Minute (timecheck.Minutes), dauerte aber weniger.
func entryDuration(e *timetracking.TimeEntry) string {
	if e.DurationMin == nil {
		return ""
	}
	if e.EndedAt != nil && *e.DurationMin <= 1 && e.EndedAt.Sub(e.StartedAt) < time.Minute {
		return entryDurationText(0)
	}
	return entryDurationText(*e.DurationMin)
}

// entryDurationText: Dauer einer einzelnen Buchung. Gespeichert werden ganze Minuten; „0min“ hieße, es sei nichts gebucht.
// Summen bleiben bei durationText (0 ist dort 0). Die Vorlagen übersetzen den Text ({{t}}).
func entryDurationText(min int) string {
	if min == 0 {
		return "unter 1 min"
	}
	return durationText(min)
}

func timeEntryView(e *timetracking.TimeEntry) TimeEntryView {
	startedLocal := e.StartedAt.In(time.Local)
	v := TimeEntryView{
		ID:           e.ID,
		Description:  e.Description,
		Title:        e.DisplayTitle(),
		TargetKind:   targetKindText(e),
		RefTypeLabel: timeEntryTypeLabel(e),
		RefTypeDot:   timeRefDot(e.RefType),
		StartedStr:   startedLocal.Format("15:04 02.01."),
		StartedISO:   startedLocal.Format("2006-01-02T15:04"),
		StartedMs:    e.StartedAt.UnixMilli(),
		Running:      e.EndedAt == nil,
		InfraName:    e.InfraName,
		InfraID:      derefStr(e.InfrastructureID),
		UserName:     e.UserName,
		Pending:      e.Pending,
		PendingFrom:  e.PendingFrom,
		userID:       e.UserID,
	}
	if e.EndedAt != nil {
		endedLocal := e.EndedAt.In(time.Local)
		v.EndedStr = endedLocal.Format("15:04 02.01.")
		v.EndedISO = endedLocal.Format("2006-01-02T15:04")
	}
	v.DurationStr = entryDuration(e)
	return v
}

func (h *Handler) simplePage(w http.ResponseWriter, r *http.Request, page, title, ctxTitle string) {
	h.render(w, "simple", struct{ BaseData }{h.baseData(r, page, title, ctxTitle)})
}

// ── Auth ──────────────────────────────────────────────────────

func (h *Handler) LoginPage(w http.ResponseWriter, r *http.Request) {
	// Gemerktes Gerät: ohne Sitzung gleich weiter (remember_device.go)
	if rememberValue(r) != "" && h.sessionUser(r) == nil && h.restoreRemembered(w, r, func(uid string) string {
		return h.afterLogin(r.Context(), uid, loginNext(r.URL.Query().Get("next")))
	}) {
		return
	}
	d := h.loginDataFor(r, "")
	if n := loginNext(r.URL.Query().Get("next")); n != "/" {
		d.Next = n
	}
	d = h.mirrorLoginHint(r, d)
	d = h.ssoLoginMessage(w, r, d)
	h.render(w, "login", d)
}

// loginNext: Ziel nach der Anmeldung – nur Pfade im PDH (kein "//host",
// kein "/\host"), sonst die Startseite.
// hasControlChar: enthält s ein Steuerzeichen (< 0x20, auch Tabulator) oder DEL? Browser entfernen Tabulator und
// Zeilenumbruch aus Adressen, "/\t/evil" würde sonst zu "//evil".
func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func loginNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.Contains(next, "\\") || hasControlChar(next) || strings.HasPrefix(next, "/login") || len(next) > 500 {
		return "/"
	}
	return next
}

func (h *Handler) LoginPost(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	out := h.checkPasswordAt(r, r.FormValue("email"), r.FormValue("password"), "passwort", h.mirrorLoginAccept(r))
	if h.mirrorLoginFailed(w, r, out) {
		return // Spiegel: richtiges und falsches Passwort gleich beantwortet (mirror.go)
	}
	if !out.OK {
		// Das Protokoll hat checkPassword geschrieben.
		d := h.loginDataFor(r, out.Text(h.requestLang(r)))
		if n := loginNext(r.FormValue("next")); n != "/" {
			d.Next = n
		}
		h.render(w, "login", d)
		return
	}
	user := out.User
	needCode, needEnrol, err := h.secondStep(r, user)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: konto prüfen")
		h.render(w, "login", h.loginDataFor(r, "Anmeldung gerade nicht möglich. Bitte später erneut versuchen."))
		return
	}
	check := user
	if needCode { // die Rechte des Kontos gelten erst nach dem Code; hier nur, ob die Anmeldung hier erlaubt ist
		c := *user
		c.Role = user.Role.Base()
		check = &c
	}
	if h.mirrorLoginRefused(w, r, check, "passwort", r.FormValue("email")) {
		return
	}
	if needCode || needEnrol { // vor dem Pflichtwechsel: ohne den zweiten Schritt vergibt niemand ein neues Kennwort
		authLog(r, true, "passwort", r.FormValue("email"), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "zweiter faktor steht aus")
		h.startSecondStep(w, r, user, loginNext(r.FormValue("next")), needEnrol, "")
		return
	}
	if due, reason := h.passwordChangeDue(r, user); due {
		// Pflichtwechsel: noch keine Sitzung, erst das neue Passwort (password_policy.go)
		authLog(r, true, "passwort", r.FormValue("email"), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "passwortwechsel noetig: "+reason)
		h.startPasswordChange(w, r, user, loginNext(r.FormValue("next")))
		return
	}
	token, err := h.issueBrowserSession(r, user, "pwd", out.Origin, false)
	if err != nil {
		authLog(r, false, "passwort", r.FormValue("email"), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "token: "+err.Error())
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: user.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	markWelcome(w) // Willkommensklang (sounds.go)
	markTwoFactorHint(w, user.ID)
	authLog(r, true, "passwort", r.FormValue("email"), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "")
	h.scanJumpMark(w, r, user.ID, loginNext(r.FormValue("next"))) // Sitzung über den Sprung vom QR-Code (scan_jump.go)
	h.forgetDevice(w, r)                                          // der Haken entscheidet jedes Mal neu
	if r.FormValue("merken") == "1" && !user.IsSystemUser && !pwaClient(r) {
		h.rememberDevice(w, r, user.ID)
	}
	http.Redirect(w, r, h.afterLogin(r.Context(), user.ID, loginNext(r.FormValue("next"))), http.StatusFound)
}

// LoginRFIDWeb meldet per RFID-Karten-UID an (kein Passwort - der Besitz
// der Karte ist der Anmeldefaktor). Gängige RFID-Lesegeräte an
// Werkstatt-Terminals emulieren eine Tastatur und tippen die UID gefolgt
// von Enter, daher reicht ein einfaches Formularfeld im Frontend.
func (h *Handler) LoginRFIDWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	uid := strings.TrimSpace(r.FormValue("uid"))
	if uid == "" {
		h.render(w, "login", h.loginDataFor(r, "Keine Karte erkannt"))
		return
	}
	// Ort, Bremse und Nachschlagen in einer Prüfung (auth_check.go); das Protokoll hat checkCard geschrieben.
	out := h.checkCardAt(r, uid, "rfid", h.mirrorLoginAccept(r))
	if h.mirrorLoginFailed(w, r, out) {
		return
	}
	if !out.OK {
		msg := "Access denied"
		switch {
		case out.Place():
			msg = "" // der Grund steht als CardWhy anstelle des Kartenfeldes (loginDataFor)
		case out.Blocked() || out.Down():
			msg = out.Text(h.requestLang(r))
		}
		d := h.loginDataFor(r, msg)
		if n := loginNext(r.FormValue("next")); n != "/" {
			d.Next = n
		}
		h.render(w, "login", d)
		return
	}
	user := out.User
	if h.mirrorLoginRefused(w, r, user, "rfid", "Karte "+maskUID(uid)) {
		return
	}
	token, err := h.issueBrowserSession(r, user, "card", out.Origin, false)
	if err != nil {
		authLog(r, false, "rfid", "Karte "+maskUID(uid), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "token: "+err.Error())
		h.render(w, "login", h.loginDataFor(r, "Anmeldung fehlgeschlagen"))
		return
	}
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: user.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	markWelcome(w) // Willkommensklang (sounds.go)
	authLog(r, true, "rfid", "Karte "+maskUID(uid), user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "")
	h.resumeOwnDevice(r, user.ID)
	h.scanJumpMark(w, r, user.ID, loginNext(r.FormValue("next"))) // Sitzung über den Sprung vom QR-Code (scan_jump.go)
	http.Redirect(w, r, h.afterLogin(r.Context(), user.ID, loginNext(r.FormValue("next"))), http.StatusFound)
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	// ?auto=1: der Zeitgeber der Sprung-Sitzung (asset_info.gohtml) – nur dort bleibt ein gemerktes Gerät gemerkt
	h.logoutSession(w, r, r.URL.Query().Get("auto") == "1" && h.scanStrict(r))
}

// logoutSession beendet die Sitzung. keepDevice (automatische Abmeldung nach dem Fertigmelden über den QR-Sprung,
// scan_jump.go): ein per „Dieses Gerät merken“ gemerktes Gerät bleibt gemerkt (Eintrag und Cookie bleiben); es
// meldet aber niemanden von selbst wieder an, bis sich die Person selbst wieder anmeldet (pauseDevice).
func (h *Handler) logoutSession(w http.ResponseWriter, r *http.Request, keepDevice bool) {
	h.pdhHandoffRevokeCookie(r) // PDH-Sitzung am Terminal serverseitig beenden (terminal_pdh.go)
	// Benutzer vor dem Rückzug lesen – danach hat die Anfrage keinen mehr
	uid := h.requestActor(r)
	if c, err := r.Cookie("pdh_token"); err == nil && c.Value != "" { // Freigaben dieser Sitzung (admin_home.go) enden mit ihr
		adminHomeRevoke(uid, tokenFingerprint(c.Value))
	}
	// genau dieses Token am Server zurückziehen – ein kopiertes Token gilt danach nicht
	// mehr (session_revoke.go); das Rückkehr-Token des Terminals bleibt gültig
	h.revokeRequestSession(r)
	if keepDevice {
		if err := h.pauseDevice(r, true); err != nil {
			log.Warn().Err(err).Str("bereich", "auth").Msg("gerät: nicht angehalten")
		}
	} else {
		h.forgetDevice(w, r) // Abmelden vergisst auch das gemerkte Gerät
	}
	if uid != "" {
		log.Info().Str("bereich", "auth").Str("user", uid).Str("user_name", h.cachedUserName(r.Context(), uid)).Str("ip", r.RemoteAddr).Msg("abmeldung")
	}
	endSessionCookies(w, r) // samt Rückkehr-Token und Ausweis des Bildschirmschoners (session_cookie.go)
	http.SetCookie(w, &http.Cookie{Name: boardVisitCookie, Value: "", Path: "/", MaxAge: -1})
	if h.onAppAddress(r) || r.URL.Query().Get("wechsel") == "1" { // nächste Person: gleich zur Auswahl (pdh-users.js)
		http.Redirect(w, r, "/login?wechsel=1", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/global/", http.StatusFound)
}

// sessionUserID liest die pdh_token-Cookie und validiert das JWT, ohne wie
// authMiddleware bei fehlender/ungueltiger Anmeldung umzuleiten - fuer
// Stellen (z.B. die oeffentliche Leitstand-Seite), die nur wissen muessen,
// ob bereits eine gueltige Sitzung besteht.
func (h *Handler) sessionUserID(r *http.Request) string {
	id, _ := h.sessionClaims(r)
	return id
}

// sessionClaims wie sessionUserID, zusätzlich der Ausstellungszeitpunkt (iat,
// Unix-Sekunden; 0 = fehlt) für die Sitzungs-Epoche (maint_lock.go).
func (h *Handler) sessionClaims(r *http.Request) (string, int64) {
	sub, iat, _ := h.sessionToken(r)
	return sub, iat
}

// tokenDevice liest den Claim device (Terminal-Gerät) eines Token-Strings; ""
// bei ungültigem Token oder ohne Claim.
func (h *Handler) tokenDevice(raw string) string {
	token, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unerwartete signaturmethode")
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !token.Valid {
		return ""
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return ""
	}
	dev, _ := claims["device"].(string)
	return dev
}

// sessionToken wie sessionClaims, zusätzlich der Claim device (Gerätesitzung
// eines Anlagenterminals, terminal_devices.go; "" = normale Sitzung).
func (h *Handler) sessionToken(r *http.Request) (string, int64, string) {
	cookie, err := r.Cookie("pdh_token")
	if err != nil || cookie.Value == "" {
		return "", 0, ""
	}
	s := h.parseSessionToken(cookie.Value)
	if s.problem == "" && h.sessionTokenRevoked(r.Context(), cookie.Value) { // beim Abmelden zurückgezogen (session_revoke.go)
		s.sub, s.problem = "", "sitzung: abgemeldet, token zurückgezogen"
	}
	if s.problem == "" && s.tsess != "" && !h.pdhHandoffCheck(r, s.tsess, s.sub, s.tdev) {
		// PDH-Sitzung am Terminal: widerrufen, abgelaufen oder nicht von diesem Gerät
		s.sub, s.problem = "", "sitzung: terminal-pdh-sitzung beendet oder nicht gültig"
	}
	if s.problem != "" {
		ev := log.Warn()
		if s.err != nil {
			ev = ev.Err(s.err)
		}
		ev = ev.Str("path", r.URL.Path)
		if s.scope != "" {
			ev = ev.Str("scope", s.scope)
		}
		ev.Msg(s.problem)
	}
	return s.sub, s.iat, s.device
}

// sessionTok: geprüftes Sitzungs-Token (Cookie pdh_token). problem ist die Meldung fürs
// Protokoll, wenn das Token nicht gilt (err der Grund aus jwt.Parse, scope bei einem
// zweckgebundenen Token); sub ist dann leer.
type sessionTok struct {
	sub, device, scope, problem string
	tsess, tdev                 string // PDH-Sitzung am Terminal (terminal_pdh.go): Sitzungs-ID und Geräte-ID
	mfa, pwa                    bool   // zweiter Faktor nachgewiesen; installierte Web-App (gleitende Frist)
	override                    bool   // Kurzsitzung (Override am Terminal, PDH-Sitzung am Terminal): Claim override
	boardVisit                  bool   // Kurzsitzung aus dem Leitstand: Claim board_visit
	amr, sso                    string // Art der Anmeldung (pwd, card, remember, sso) und SSO-Quelle (Anbieter-ID oder „nextcloud“)
	iat, exp                    int64  // Ausstellung und Ablauf (Unix-Sekunden; 0 = fehlt)
	authAt                      int64  // Zeitpunkt der ursprünglichen Anmeldung (Claim auth_at; 0 = gleich iat)
	err                         error
}

// parseSessionToken prüft ein Sitzungs-Token wie die Web-Anmeldung (nur HS256, kein
// zweckgebundenes Token), ohne zu protokollieren – für sessionToken und requestActor.
func (h *Handler) parseSessionToken(raw string) sessionTok {
	token, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unerwartete signaturmethode")
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil {
		return sessionTok{problem: "sitzung: jwt ungueltig", err: err}
	}
	if !token.Valid {
		return sessionTok{problem: "sitzung: jwt als ungueltig markiert"}
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return sessionTok{problem: "sitzung: jwt-claims unlesbar"}
	}
	if scope, _ := claims["scope"].(string); scope != "" {
		// zweckgebundene Tokens (z. B. Fertigmeldung im Leitstand) sind keine Sitzung
		return sessionTok{problem: "sitzung: zweckgebundenes token als cookie abgelehnt", scope: scope}
	}
	s := sessionTok{}
	s.sub, _ = claims["sub"].(string)
	if s.sub == "" {
		s.problem = "sitzung: jwt ohne sub-claim"
	}
	iat, _ := claims["iat"].(float64)
	s.iat = int64(iat)
	exp, _ := claims["exp"].(float64)
	s.exp = int64(exp)
	authAt, _ := claims["auth_at"].(float64)
	s.authAt = int64(authAt)
	s.device, _ = claims["device"].(string)
	s.tsess, _ = claims["tsess"].(string)
	s.tdev, _ = claims["tdev"].(string)
	s.mfa, _ = claims[claimMFA].(bool)
	s.pwa, _ = claims["pwa"].(bool)
	s.override, _ = claims["override"].(bool)
	s.boardVisit, _ = claims["board_visit"].(bool)
	s.amr, _ = claims["amr"].(string)
	s.sso, _ = claims["sso"].(string)
	return s
}

// sessionUser validiert die Sitzung vollstaendig: gueltiges JWT UND ein
// dazu ladbarer, aktiver Benutzer. Ein syntaktisch gueltiges JWT reicht
// nicht - das Konto kann zwischenzeitlich deaktiviert oder geloescht
// worden sein (GetByID liefert dann keinen Treffer). Liefert nil, wenn
// keine gueltige Sitzung besteht.
//
// Sitzungen, die vor der letzten Wartungssperre ausgestellt wurden, gelten
// nicht mehr (außer für Inhaber des Abbruch-Rechts, maint_lock.go).
func (h *Handler) sessionUser(r *http.Request) *users.User {
	userID, iat, device := h.sessionToken(r)
	if userID == "" {
		return nil
	}
	user, err := h.userByID(r.Context(), userID)
	if err != nil {
		log.Warn().Err(err).Str("path", r.URL.Path).Str("user_id", userID).Msg("sitzung: benutzer nicht ladbar (deaktiviert/geloescht?)")
		return nil
	}
	if device != "" {
		// Gerätesitzung eines Anlagenterminals: Sperre/Entkopplung wirkt sofort (30 s Zwischenspeicher),
		// die Wartungssperre gilt nicht – das Gerät meldet sich ohnehin selbst wieder an.
		if !terminalDevices.active(r.Context(), device, userID, h.deviceByID) {
			log.Info().Str("bereich", "auth").Str("user", user.ID).Str("device", device).Str("path", r.URL.Path).Msg("sitzung: gerät gesperrt oder entkoppelt")
			return nil
		}
		return user
	}
	if user.TokenStale(iat) { // Kennwort, Rolle oder Sperre des Kontos wurden nach der Anmeldung geändert (Migration 404)
		log.Info().Str("bereich", "auth").Str("user", user.ID).Str("path", r.URL.Path).Msg("sitzung: konto seit der anmeldung geändert")
		return nil
	}
	if h.sessionRevoked(user, iat) {
		log.Info().Str("bereich", "auth").Str("user", user.ID).Str("path", r.URL.Path).Msg("sitzung: durch wartung beendet")
		return nil
	}
	return user
}

func (h *Handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Bildschirmschoner: eigene Prüfung mit dem Ausweis (pdh_saver), nie mit einem Benutzer im Kontext –
		// vor allen anderen Ausnahmen, damit keine Sitzung, Gerätesitzung oder Fertigmeldung hier greift (screensaver.go)
		if saverPublicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		// Anmeldeseite samt RFID-Anmeldung und Passwort vergessen/zuruecksetzen sind oeffentlich
		if r.URL.Path == "/login" || strings.HasPrefix(r.URL.Path, "/login/") || r.URL.Path == "/lang" || (r.URL.Path == secReportPath && r.Method == http.MethodPost) || (r.URL.Path == "/terminal/geraet" && r.Method == http.MethodPost) {
			next.ServeHTTP(w, r)
			return
		}
		// Easy-Mode: Meldeseite per QR für jedermann (easy_mode.go, abschaltbar)
		if strings.HasPrefix(r.URL.Path, "/e/") {
			next.ServeHTTP(w, r)
			return
		}
		// KI-Zugang (MCP): Zugangsschlüssel statt Sitzung, nie das Cookie (mcp.go)
		if r.URL.Path == "/mcp" {
			h.MCPServe(w, r)
			return
		}
		// KI-Zugang über die Anmeldung: Metadaten, Anfrage und Token ohne Sitzung (mcp_oauth.go)
		if mcpPublicPath(r.URL.Path) {
			h.MCPOAuthPublic(w, r)
			return
		}
		// Ereigniskanal der Terminal-Software: Geräte-Geheimnis statt Sitzung (terminal_functions.go)
		if r.URL.Path == "/terminal/events" && r.Method == http.MethodGet && hasBearer(r) {
			h.TerminalEventsBearer(w, r)
			return
		}
		// Fertigmeldung aus dem Leitstand: RFID-Token nur fuer /complete/{type}/{id}
		// (global_dashboard_complete.go) – hat Vorrang vor einer evtl. Sitzung am Terminal
		if bu := h.boardCompleteUser(r); bu != nil {
			ctx := context.WithValue(r.Context(), "user", bu)
			ctx = context.WithValue(ctx, boardCompleteKey{}, true)
			ctx = withAdminActorWay(ctx, bu.ID, "", adminWayCard, r.URL.Path) // Karte am Leitstand: nur die Stammabteilung, nie eine Freigabe
			r = r.WithContext(ctx)
			// Spiegel: Fertigmeldung schreibt – Nicht-Admins gleich abweisen
			if h.mirrorDenied(r) {
				h.mirrorRefuse(w, r)
				return
			}
			if h.adminHomeGate(w, r, bu) {
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if h.boardTokenEnded(r) {
			completionJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "code": "token",
				"error": tr(h.requestLang(r), "Die Anmeldung ist abgelaufen. Bitte neu anmelden bzw. den Assistenten neu öffnen.")})
			return
		}
		// PDH-Sitzung am Terminal: jede Terminalseite beendet sie (terminal_pdh.go)
		if h.pdhHandoffLeave(w, r) {
			return
		}
		user := h.sessionUser(r)
		if user == nil {
			// Terminal-Gerät hinter einer beendeten PDH-Sitzung: Gerätesitzung wiederherstellen statt abzumelden
			if h.pdhRestoreDevice(w, r) {
				return
			}
			// Gesperrtes oder entkoppeltes Terminal: Fehlerseite statt Weiterleitung ins Leere
			if _, _, dev := h.sessionToken(r); dev != "" {
				clearSessionCookies(w)
				h.renderDeviceError(w, http.StatusForbidden, msgDeviceLoginDenied)
				return
			}
			if r.URL.Path == "/logout" {
				h.forgetDevice(w, r) // Abmelden aus einem Fenster ohne Sitzung vergisst das Gerät trotzdem
			}
			// Gemerktes Gerät: neue Sitzung und dieselbe Seite noch einmal (remember_device.go)
			if h.restoreRemembered(w, r, func(string) string { return loginNext(r.URL.RequestURI()) }) {
				return
			}
			// Cookie in jedem Fall loeschen - auch wenn das JWT selbst noch
			// gueltig war, aber der Benutzer nicht mehr geladen werden kann
			// (deaktiviert/geloescht). Sonst haengt der Browser dauerhaft an
			// einem Token fest, das nie wieder zu "/" durchkommt.
			clearSessionCookies(w)
			// QR-Code einer Anlage gescannt: Easy-Mode (melden ohne Anmeldung) …
			if id, ok := strings.CutPrefix(r.URL.Path, "/a/"); ok && r.Method == http.MethodGet && len(id) == 36 && uuidInPathRe.MatchString(id) &&
				h.easyModeEnabled(r.Context()) && h.assetKindOf(r.Context(), id) == "infra" {
				http.Redirect(w, r, "/e/"+id, http.StatusFound)
				return
			}
			// … sonst erst anmelden, dann zurueck auf die Infoseite bzw. zum Terminal (Direktlink zum Ausprobieren)
			if r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, "/a/") || strings.HasPrefix(r.URL.Path, "/terminal/test/") || r.URL.Path == "/oauth/consent") {
				http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
				return
			}
			// Installierte Website auf einem Gerät mit Passkey: gleich anmelden statt Leitstand (passkey_login.go)
			if h.passkeyDue(r) {
				http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
				return
			}
			if r.Method == http.MethodGet && r.URL.Path != "/logout" && h.onAppAddress(r) { // Web-App: Anmeldung statt Leitstand
				http.Redirect(w, r, "/login", http.StatusFound)
				return
			}
			if r.URL.Path == "/logout" && h.knownUsersOn(r) {
				http.Redirect(w, r, "/login?wechsel=1", http.StatusFound)
				return
			}
			http.Redirect(w, r, "/global/", http.StatusFound)
			return
		}
		ctx := context.WithValue(r.Context(), "user", user)
		r = withSessionFingerprint(r.WithContext(ctx)) // Sitzung für die Stammabteilung der Administratoren (admin_home.go)
		if h.scanJumpDue(r) {                          // über den QR-Sprung begonnen, Fertigmeldung länger als X Minuten her: abmelden
			h.logoutSession(w, r, true) // gemerktes Gerät bleibt gemerkt (nur die Sitzung endet)
			return
		}
		if h.mirrorGate(w, r) { // Spiegel: Regel C, eingeschränkter Modus (mirror.go)
			return
		}
		if h.appViewGate(w, r) { // Adresse der Web-App ohne das Recht auf das volle PDH (app_view.go)
			return
		}
		if h.adminHomeGate(w, r, user) { // Administrator mit Stammabteilung: Kennwort für fremde Abteilung
			return
		}
		h.presenceTouch(user.ID) // Anwesenheit (Seitenleiste „Aktivität“)
		next.ServeHTTP(w, r)
	})
}

// userByID: Benutzer laden (Sitzung, Leitstand-Token).
func (h *Handler) userByID(ctx context.Context, id string) (*users.User, error) {
	var u *users.User
	var err error
	if h.userByIDFn != nil {
		if u, err = h.userByIDFn(ctx, id); err == nil {
			u = h.limitUser(ctx, u)
		}
	} else {
		u, err = h.loadPerson(ctx, id)
	}
	// Einsatzende einer Zeitarbeitskraft überschritten: wie ein gesperrtes Konto – die laufende Sitzung endet
	// mit dem nächsten Aufruf, noch bevor der Tageslauf (external_users.go) das Konto stilllegt.
	if err == nil && u != nil && u.IsExternal && u.Expired() {
		return nil, pgx.ErrNoRows
	}
	return u, err
}

// ── Fault Detail ─────────────────────────────────────────────

type FaultDetailData struct {
	BaseData
	SyncOrigin    *SyncOriginView // Herkunft aus einem Fremdsystem (sync_ops.go); nil = keine oder kein Recht
	OriginText    string          // übrige Herkunft (record_origin.go); "" = von Hand oder unbekannt
	OriginLogo    *OriginLogo     // Logo des Abgleich-Profils zum Schild (sync_logo.go)
	Fault         FaultDetailView
	Dur           *recordDuration // Produktionszeit und Dauer nach Uhrzeit
	Planned       *plannedView    // Kennzeichen „geplant in produktionsfreier Zeit“
	Analysis      *faults.CopilotAnalysis
	TimeEntries   []*timetracking.TimeEntry // nicht mehr befüllt: Buchungen lädt der Baustein (time_target.go)
	TimeCount     int                       // Zahl am Reiter Zeit: beendete, bestätigte Buchungen, -1 = nicht ladbar
	RunningTime   *timetracking.TimeEntry
	SimilarFaults []SimilarFaultView
	Users         []UserOption
}

type FaultDetailView struct {
	Assigned      []assignees.Person // Zuständige in Reihenfolge, erste = hauptzuständig
	ID            string
	Number        int  // fortlaufende Nummer (ST-0001, Migration 447)
	TicketPending bool // automatisches Ticket wartet auf die Zuweisung (migrations/111)
	Title         string
	Description   string
	Symptoms      []string
	Status        string
	StatusLabel   string
	StatusClass   string
	Severity      string
	SeverityClass string
	InfraID       string
	InfraName     string
	DetectedAgo   string
	// ReporterName: „Gemeldet von“ aus dem Fremdsystem, wenn der Meldende
	// keinem PDH-Benutzer zugeordnet werden konnte.
	ReporterName     string
	Resolution       string
	RootCause        string
	AssignedID       string
	ResponsibleID    string
	AssignedName     string
	ResponsibleName  string
	RecordImageURL   string
	CostCenterID     string
	CostCenterNumber string
	CostCenterName   string
	DueDate          string
	DueDateISO       string
}

type SimilarFaultView struct {
	ID         string
	Title      string
	Resolution string
	Percent    int // berechnete Aehnlichkeit
}

func (h *Handler) FaultDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	fault, err := h.faults.GetByID(ctx, id)
	if err != nil {
		if h.movedRedirect(w, r, recmove.KindFault, id) { // umgewandelt (record_moved)
			return
		}
		http.Redirect(w, r, "/faults", http.StatusFound)
		return
	}

	u := getUser(r)
	people := h.recordPeople(ctx, "fault", id)
	// Seitenkopf wie ueberall ueber baseData: Navigation, Rechte, Sprache, Branding
	base := h.baseData(r, "faults", fault.Title, "Ähnliche Störungen")
	base.Title = fault.Title // Titel der Störung nicht übersetzen
	base.FaultID = id
	base.CopilotRef = "fault:" + id
	data := FaultDetailData{
		BaseData: base,
		Users:    h.assigneeOptions(ctx),
		Fault: FaultDetailView{
			ID: fault.ID, Number: fault.Number, Title: fault.Title,
			Description:      fault.Description,
			Symptoms:         fault.Symptoms,
			Status:           string(fault.Status),
			StatusLabel:      statusLabel(string(fault.Status)),
			StatusClass:      statusClass(string(fault.Status)),
			Severity:         string(fault.Severity),
			SeverityClass:    severityClass(string(fault.Severity)),
			InfraName:        h.infraName(ctx, fault.InfrastructureID),
			DetectedAgo:      timeAgo(fault.DetectedAt),
			ReporterName:     fault.ReporterName,
			AssignedID:       people.AssignedID,
			ResponsibleID:    people.ResponsibleID,
			AssignedName:     people.AssignedName,
			ResponsibleName:  people.ResponsibleName,
			RecordImageURL:   h.recordImageURL(ctx, "fault", id),
			CostCenterNumber: fault.CostCenterNumber,
			CostCenterName:   fault.CostCenterName,
		},
	}
	if fault.InfrastructureID != nil {
		data.Fault.InfraID = *fault.InfrastructureID
	}
	if fault.CostCenterID != nil {
		data.Fault.CostCenterID = *fault.CostCenterID
	}
	if fault.Resolution != nil {
		data.Fault.Resolution = *fault.Resolution
	}
	if fault.RootCause != nil {
		data.Fault.RootCause = *fault.RootCause
	}
	if fault.DueDate != nil {
		data.Fault.DueDate = fault.DueDate.Format("02.01.2006")
		data.Fault.DueDateISO = fault.DueDate.Format("2006-01-02")
	}

	// Analyse laden
	var similar []faults.SimilarFault
	if a, err := h.faults.GetAnalysis(ctx, id); err == nil {
		var sids []string
		for _, s := range a.SimilarFaults {
			sids = append(sids, s.ID)
		}
		if !h.analysisHidden(ctx, h.constructionSight(r), sids) {
			if sight := h.requestScope(r); !h.similarSourcesVisible(ctx, sight, sids) {
				a.Summary, a.PossibleCauses, a.Steps = tr(h.requestLang(r), msgAnalysisHidden), nil, nil
			}
			a.SimilarFaults = h.visibleSimilar(ctx, h.requestScope(r), a.SimilarFaults)
			data.Analysis = a
			similar = a.SimilarFaults
		}
	}
	if len(similar) == 0 { // auch ohne Copilot-Analyse aehnliche geloeste Faelle zeigen
		similar, _ = h.faults.SimilarFaults(ctx, id, similarPool)
		similar = h.visibleSimilar(ctx, h.requestScope(r), similar)
	}
	for _, s := range similar {
		data.SimilarFaults = append(data.SimilarFaults, SimilarFaultView{
			ID: s.ID, Title: s.Title, Resolution: s.Resolution, Percent: int(s.Similarity*100 + 0.5),
		})
	}

	// Zeiten: nur die Zahl am Reiter; Summe und Buchungen lädt der Baustein (time_target.go)
	data.TimeCount = h.timeTargetCount(r, "fault", id)

	// Läuft gerade?
	if running, err := h.time.GetRunning(ctx, u.ID); err == nil && running != nil {
		data.RunningTime = running
	}

	_ = h.db.QueryRow(ctx, `SELECT ticket_pending FROM faults WHERE id = $1::uuid`, id).Scan(&data.Fault.TicketPending)
	data.SyncOrigin = h.syncOrigin(r, extsync.RefFault, id)
	if data.SyncOrigin == nil { // Abgleich mit Recht: eigene Karte; sonst kurze Herkunft
		texts, logos := h.originInfo(ctx, "fault", []string{id}, nil)
		data.OriginText, data.OriginLogo = texts[id], logos[id]
	}
	// archiviert: Detailseite nur lesen (archive_guard.go)
	if data.RecArchived = h.recordArchived(ctx, "fault", id); data.RecArchived {
		data.RecReopen = h.reopenURLFor(r, "fault", id) // Knopf „Aus dem Archiv zurückholen“ (record_reopen.go)
	}
	data.RecOpenAgain = h.openAgainFor(r, "fault", id, !closedStatus[data.Fault.Status], data.RecArchived)
	data.Material = h.materialView(r, "fault", id)
	h.attachWorkTree(r, &data.BaseData, "fault", workSel{ID: id, InfraID: data.Fault.InfraID, // nur im neuen Rahmen (work_frame.go)
		Open: !closedStatus[data.Fault.Status], Archived: data.RecArchived}, nil)
	data.Fault.Assigned = h.assigneesOf(ctx, "fault", id)
	if len(data.Fault.Assigned) > 1 {
		data.Fault.AssignedName = assigneeNames(data.Fault.Assigned)
	}
	data.Dur = h.recordDurationFor(ctx, "fault", id)
	data.Planned = h.plannedFor(r, "fault", id, data.RecArchived)
	h.render(w, "fault_detail", data)
}

func (h *Handler) FaultResolve(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseForm()
	u := getUser(r)
	noPartsNeeded := r.FormValue("no_parts_needed") == "on"
	w.Header().Set("Content-Type", "text/html")
	// Stillstandszeit (Minuten, leer = keine) vor dem ersten Schreiben prüfen (resolve_downtime.go)
	var plan *completionDowntimePlan
	dtMin, dtErr := parseDowntimeForm(r.FormValue("downtime_minutes"))
	dtCode := http.StatusBadRequest
	if dtErr == nil {
		plan, dtCode, dtErr = h.faultDowntimeCheck(r, id, dtMin, r.FormValue("downtime_reason"))
	}
	if dtErr != nil {
		w.WriteHeader(htmxRefusalStatus(r, dtCode))
		fmt.Fprintf(w, `<div style="color:var(--red);padding:10px;text-align:center;font-size:13px">%s</div>`, esc(h.downtimeFailText(r, dtCode, dtErr)))
		return
	}
	if err := h.faults.Resolve(r.Context(), id, r.FormValue("resolution"), r.FormValue("root_cause"), u.ID, noPartsNeeded); err != nil {
		fmt.Fprintf(w, `<div style="color:var(--red);padding:10px;text-align:center;font-size:13px">%s</div>`, esc(h.closeErrText(r, err)))
		return
	}
	note := ""
	if _, text := h.completionDowntimeCreate(context.WithoutCancel(r.Context()), h.requestLang(r), plan, id, u.ID, time.Now()); text != "" {
		note = " " + esc(text)
	}
	fmt.Fprintf(w, `<div style="color:var(--green);padding:12px;text-align:center"><i class="ti ti-check"></i> Störung gelöst!%s <a href="/faults" style="color:var(--accent)">Zurück zur Liste</a></div>`, note)
}

func (h *Handler) FaultInfrastructureWeb(w http.ResponseWriter, r *http.Request) {
	h.updateInfrastructureWeb(w, r, "fault")
}

func (h *Handler) FaultStartTime(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	u := getUser(r)
	in := &timetracking.CreateEntryInput{
		RefType:     timetracking.RefFault,
		RefID:       id,
		Description: "Entstörung vor Ort",
	}
	entry, res, err := h.time.StartWith(r.Context(), in, u.ID, timeOptsFromForm(r, u.ID))
	w.Header().Set("Content-Type", "text/html")
	if err != nil {
		h.timeStartFragmentFail(w, r, err, `<div style="color:var(--red);font-size:12px;margin-top:8px">%s</div>`)
		return
	}
	note := h.timeNoteFor(r, &res)
	setNoticeHead(w, note)
	if res.Running {
		fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px;margin-top:8px"><i class="ti ti-check"></i> %s</div>`, esc(note))
		return
	}
	fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px;margin-top:8px"><i class="ti ti-check"></i> Zeit gestartet (ID: %s...)%s</div>`, esc(entry.ID[:8]), timeNoteSuffix(note))
}

// timeStartFragmentFail: Ablehnung beim Start an Störung, Ticket oder Aufgabe – der Satz im Baustein (format
// mit einem %s) und in der Kopfzeile X-PDH-Error für die Statusleiste, Status nach timeFail (unter htmx 200,
// htmxRefusalStatus).
func (h *Handler) timeStartFragmentFail(w http.ResponseWriter, r *http.Request, err error, format string) {
	code, msg := h.timeFail(r, err)
	setErrHead(w, msg)
	w.WriteHeader(htmxRefusalStatus(r, code))
	fmt.Fprintf(w, format, esc(msg))
}

// timeNoteSuffix: Hinweis als Zusatzsatz hinter der Erfolgsmeldung eines Bausteins (HTML, maskiert).
func timeNoteSuffix(note string) string {
	if note == "" {
		return ""
	}
	return " " + esc(note)
}

// ── Schichtplan ───────────────────────────────────────────────

// Shifts: GET /shifts – der Schichtplan ist im Planer aufgegangen
// (planner.go); alte Links und Lesezeichen landen dort.
func (h *Handler) Shifts(w http.ResponseWriter, r *http.Request) {
	target := "/planner?tab=shifts"
	if wk := r.URL.Query().Get("week"); wk != "" {
		target += "&week=" + url.QueryEscape(wk)
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// ── Ticket Detail ─────────────────────────────────────────────

type TicketDetailData struct {
	BaseData
	Dur            *recordDuration // Produktionszeit und Dauer nach Uhrzeit
	Planned        *plannedView    // Kennzeichen „geplant in produktionsfreier Zeit“
	SyncOrigin     *SyncOriginView // Herkunft aus einem Fremdsystem (sync_ops.go); nil = keine oder kein Recht
	OriginText     string          // übrige Herkunft (record_origin.go); "" = von Hand oder unbekannt
	OriginLogo     *OriginLogo     // Logo des Abgleich-Profils zum Schild (sync_logo.go)
	AppRequestID   string          // APP-Ticket: Anfrage der PDH-App, nur wenn der Benutzer sie bearbeiten darf (app.admin)
	Ticket         TicketView
	CommentCount   int
	TimeEntries    []*timetracking.TimeEntry // nicht mehr befüllt: Buchungen lädt der Baustein (time_target.go)
	TimeCount      int                       // Zahl am Reiter Zeit: beendete, bestätigte Buchungen, -1 = nicht ladbar
	RunningTime    *timetracking.TimeEntry
	StatusOptions  []StatusOption
	RelatedTickets []TicketView
	Users          []UserOption
}

type StatusOption struct {
	Value string
	Label string
}

func (h *Handler) TicketDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	u := getUser(r)

	t, err := h.tickets.GetByID(ctx, id)
	if err != nil {
		if h.movedRedirect(w, r, recmove.KindTicket, id) { // umgewandelt (record_moved)
			return
		}
		http.Redirect(w, r, "/tickets", http.StatusFound)
		return
	}

	tbase := h.baseData(r, "tickets", t.Title, "Ähnliche Tickets")
	tbase.CopilotRef = "ticket:" + id
	data := TicketDetailData{
		BaseData: tbase,
		Users:    h.assigneeOptions(ctx),
		Ticket: TicketView{
			ID: t.ID, Number: t.Number, Title: t.Title, Description: t.Description,
			InfraName: h.infraName(ctx, t.InfrastructureID),
			Priority:  string(t.Priority), PriorityClass: priorityClass(string(t.Priority)),
			PriorityDot: priorityDot(string(t.Priority)),
			Status:      string(t.Status), StatusLabel: statusLabel(string(t.Status)),
			StatusClass:      statusClass(string(t.Status)),
			CreatedAgo:       timeAgo(t.CreatedAt),
			CostCenterNumber: t.CostCenterNumber,
			CostCenterName:   t.CostCenterName,
			ReporterName:     t.ReporterName,

			RequiresRootCause: t.RequiresRootCause,
		},
		StatusOptions: []StatusOption{
			{"open", "Offen"}, {"in_progress", "In Arbeit"}, {"pending", "Wartet"},
			{"resolved", "Gelöst"}, {"closed", "Geschlossen"},
		},
	}
	if t.InfrastructureID != nil {
		data.Ticket.InfraID = *t.InfrastructureID
	}
	if t.CostCenterID != nil {
		data.Ticket.CostCenterID = *t.CostCenterID
	}
	if t.DueDate != nil {
		data.Ticket.DueDate = t.DueDate.Format("02.01.2006")
		data.Ticket.DueDateISO = t.DueDate.Format("2006-01-02")
	}
	people := h.recordPeople(ctx, "ticket", id)
	data.Ticket.AssignedID = people.AssignedID
	data.Ticket.ResponsibleID = people.ResponsibleID
	data.Ticket.AssignedName = people.AssignedName
	data.Ticket.ResponsibleName = people.ResponsibleName
	data.Ticket.Assigned = h.assigneesOf(ctx, "ticket", id)
	if len(data.Ticket.Assigned) > 1 {
		data.Ticket.AssignedName = assigneeNames(data.Ticket.Assigned)
	}
	data.Ticket.RecordImageURL = h.recordImageURL(ctx, "ticket", id)

	// nur die Zahl am Reiter; die Liste lädt der Baustein „Kommentare“ (record_comments.go)
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*)::int FROM ticket_comments WHERE ticket_id = $1::uuid`, id).Scan(&data.CommentCount); err != nil {
		componentLog("tickets").Warn().Err(err).Str("ticket", id).Msg("kommentare zählen")
	}
	if running, err := h.time.GetRunning(ctx, u.ID); err == nil {
		data.RunningTime = running
	}
	data.TimeCount = h.timeTargetCount(r, "ticket", id) // Summe und Buchungen lädt der Baustein (time_target.go)
	if tl, err := h.tickets.List(ctx, "open"); err == nil {
		for _, t2 := range tl {
			if t2.ID != id && len(data.RelatedTickets) < 5 {
				data.RelatedTickets = append(data.RelatedTickets, TicketView{
					ID: t2.ID, Title: t2.Title,
					PriorityDot: priorityDot(string(t2.Priority)),
					StatusLabel: statusLabel(string(t2.Status)),
					StatusClass: statusClass(string(t2.Status)),
				})
			}
		}
	}
	data.SyncOrigin = h.syncOrigin(r, extsync.RefTicket, id)
	if data.SyncOrigin == nil { // Abgleich mit Recht: eigene Karte; sonst kurze Herkunft
		texts, logos := h.originInfo(r.Context(), "ticket", []string{id}, nil)
		data.OriginText, data.OriginLogo = texts[id], logos[id]
	}
	if h.hasPerm(r, permAppAdmin) {
		var reqID string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(app_request_id::text, '') FROM tickets WHERE id = $1::uuid`, id).Scan(&reqID); err == nil && reqID != "" && h.appAdminInRequest(r, reqID) {
			data.AppRequestID = reqID
		}
	}
	// archiviert: Detailseite nur lesen (archive_guard.go)
	if data.RecArchived = h.recordArchived(ctx, "ticket", id); data.RecArchived {
		data.RecReopen = h.reopenURLFor(r, "ticket", id) // Knopf „Aus dem Archiv zurückholen“ (record_reopen.go)
	}
	data.Material = h.materialView(r, "ticket", id)
	h.attachWorkTree(r, &data.BaseData, "ticket", workSel{ID: id, InfraID: data.Ticket.InfraID, // nur im neuen Rahmen (work_frame.go)
		Open: !closedStatus[data.Ticket.Status], Archived: data.RecArchived}, nil)
	data.Dur = h.recordDurationFor(ctx, "ticket", id)
	data.Planned = h.plannedFor(r, "ticket", id, data.RecArchived)
	h.render(w, "ticket_detail", data)
}

func (h *Handler) TicketStatusWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseForm()
	status := tickets.Status(r.FormValue("status"))
	u := getUser(r)
	w.Header().Set("Content-Type", "text/html")
	// „Wartet“ nur mit Wiedervorlage
	var wait waitSpec
	if string(status) == waitStatus {
		var werr error
		if wait, werr = parseWait(r.FormValue("wait_until"), r.FormValue("wait_reason"), true, time.Now()); werr != nil {
			http.Error(w, tr(ctxLang(r.Context()), werr.Error()), http.StatusBadRequest)
			return
		}
	}
	var before string
	if string(status) == waitStatus {
		if err := h.db.QueryRow(r.Context(), `SELECT status::text FROM tickets WHERE id::text = $1`, id).Scan(&before); err != nil {
			http.Error(w, tr(ctxLang(r.Context()), "Vorgang nicht gefunden"), http.StatusNotFound)
			return
		}
	}
	// freier Tag als Wiedervorlage: Rückfrage (vor jeder Änderung)
	if string(status) == waitStatus && !h.askWait(w, r, "ticket", id, &wait) {
		return
	}
	if err := h.tickets.UpdateStatus(r.Context(), id, status, u.ID); err != nil {
		if writeRootCauseErr(w, err) {
			return
		}
		fmt.Fprintf(w, `<span class="badge b-red" title="%s">Nicht möglich</span>`, esc(err.Error()))
		return
	}
	if string(status) == waitStatus {
		if err := h.setWaitOrRevert(r.Context(), "ticket", id, before, wait, u.ID); err != nil {
			http.Error(w, h.errText(r, err), http.StatusInternalServerError)
			return
		}
	}
	fmt.Fprintf(w, `<span class="badge %s">%s</span>`, statusClass(string(status)), statusLabel(string(status)))
}

func (h *Handler) TicketResolve(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseForm()
	u := getUser(r)
	noPartsNeeded := r.FormValue("no_parts_needed") == "on"
	w.Header().Set("Content-Type", "text/html")
	ctx := tickets.WithComponentOutcome(r.Context(), r.FormValue("component_outcome")) // nOK-Bauteil
	if err := h.tickets.Resolve(ctx, id, r.FormValue("resolution"), r.FormValue("root_cause"), u.ID, noPartsNeeded); err != nil {
		if writeRootCauseErr(w, err) {
			return
		}
		fmt.Fprintf(w, `<div style="color:var(--red);padding:10px;text-align:center;font-size:13px">%s</div>`, esc(h.closeErrText(r, err)))
		return
	}
	fmt.Fprintf(w, `<div style="color:var(--green);padding:12px;text-align:center"><i class="ti ti-check"></i> Ticket gelöst! <a href="/tickets" style="color:var(--accent)">Zurück zur Liste</a></div>`)
}

// writeRootCauseErr meldet die fehlende Ursache eines Alarm-Tickets als
// HTML-Fragment mit HTTP 400 (das Ticket bleibt offen). false: anderer Fehler.
func writeRootCauseErr(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, tickets.ErrRootCauseRequired) {
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	fmt.Fprintf(w, `<div style="color:var(--red);padding:10px;font-size:13px"><i class="ti ti-alert-triangle"></i> %s</div>`, esc(err.Error()))
	return true
}

func (h *Handler) TicketInfrastructureWeb(w http.ResponseWriter, r *http.Request) {
	h.updateInfrastructureWeb(w, r, "ticket")
}

func (h *Handler) TicketStartTime(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	u := getUser(r)
	in := &timetracking.CreateEntryInput{RefType: timetracking.RefTicket, RefID: id, Description: "Ticket bearbeiten"}
	entry, res, err := h.time.StartWith(r.Context(), in, u.ID, timeOptsFromForm(r, u.ID))
	w.Header().Set("Content-Type", "text/html")
	if err != nil {
		h.timeStartFragmentFail(w, r, err, `<div style="color:var(--red);font-size:12px">%s</div>`)
		return
	}
	note := h.timeNoteFor(r, &res)
	setNoticeHead(w, note)
	if res.Running {
		fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px;margin-top:8px">⏱ %s</div>`, esc(note))
		return
	}
	fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px;margin-top:8px">⏱ Zeit gestartet (%s)%s</div>`, entry.ID[:8], timeNoteSuffix(note))
}

// ── Inventory Detail ──────────────────────────────────────────

// Infrastruktur-Seiten: infra_web.go

// ── Storage Page ──────────────────────────────────────────────
// Generischer Lagerort-Baum (lagerort -> regal -> fach -> platz), ersetzt die
// frühere feste 3-Ebenen-Struktur (Warehouse -> Location -> Place).

type StorageNodeView struct {
	ID             string
	Name           string
	Type           string
	TypeLabel      string
	TypeIcon       string
	Description    string
	Location       string
	Capacity       string
	CurrentParts   int
	ChildType      string
	ChildTypeLabel string
	ParentID       string // "" = Lagerort ganz oben (Bearbeiten: „Liegt in“)
	Children       []StorageNodeView
	// Abteilung (Migration 241): eigene und wirksame (geerbt); "" = keine
	DeptOwn, DeptEff string
	KeeperOwn        string // hier eingetragene verantwortliche Person (storage_keeper.go)
}

type StoragePageData struct {
	BaseData
	Tree    []StorageNodeView
	Stats   map[string]int
	Targets []storageTarget // Ziel-Auswahl für Sammelanlegen/Kopieren (storage_bulk.go)
	// Sammelanlegen: Dialog nach dem Absenden offen lassen (Ergebnis, „Fertig“), Ziel hervorheben
	BulkOpen          bool
	BulkDone, BulkErr string
	OpenID            string
	CanEdit           bool
	Message, Err      string
	// Baum und Detail (Paket 2 Material): Formular „Neuer Lagerort“ offen, Vorlage zum
	// Kopieren und die wählbaren Abteilungen (stock_frame.go)
	NewOpen     bool
	CopyNode    *StorageNodeView
	CopyTarget  string // Ziel der Kopie aus „Einfügen“ im Menüband (?ziel=<id>), nur ein sichtbarer Ort
	DeptOptions []deptOption
	// Formular „Neuer Lagerort“ (beide Rahmen): RootNeedsDept = ohne inventory.create
	// überall – dann fehlt die Wahl „keine Abteilung“; RootDept = vorgewählte Abteilung
	// (die eigene, wenn sie in DeptOptions steht)
	RootNeedsDept bool
	RootDept      string
	// RootDeptOptions: Abteilungen für einen neuen obersten Lagerort – dort inventory.create
	// (Ruling B7: das genügt; DeptOptions mit inventory.edit gilt für bestehende Orte)
	RootDeptOptions []deptOption
	Keepers         []partnerOption // wählbare verantwortliche Personen (storage_keeper.go)
}

// Depth: Ebene des Lagerorts (lagerort 0 … platz 3) – Kopieren-Karte: Ziele ab dieser
// Ebene sind gesperrt (wie openStorageCopy in storage.gohtml).
func (v StorageNodeView) Depth() int { return storageDepth[v.Type] }

// storageTypeIcon: Symbol des Lagertyps (icons.go, änderbar unter /admin/icons).
func storageTypeIcon(t storage.NodeType) string { return iconClass("storage." + string(t)) }

var storageTypeLabels = map[storage.NodeType]string{
	storage.TypeLagerort: "Lagerort",
	storage.TypeRegal:    "Regal",
	storage.TypeFach:     "Fach",
	storage.TypePlatz:    "Platz",
}

// storageChildTypes: welcher Typ darf als Nächstes unter diesem Typ angelegt
// werden (steuert das "+"-Button-Label im Template). Platz ist die unterste
// Ebene und hat bewusst keinen Eintrag.
var storageChildTypes = map[storage.NodeType]storage.NodeType{
	storage.TypeLagerort: storage.TypeRegal,
	storage.TypeRegal:    storage.TypeFach,
	storage.TypeFach:     storage.TypePlatz,
}

func storageNodeView(n *storage.Node) StorageNodeView {
	v := StorageNodeView{
		ID:           n.ID,
		Name:         n.Name,
		Type:         string(n.Type),
		TypeLabel:    storageTypeLabels[n.Type],
		TypeIcon:     storageTypeIcon(n.Type),
		Description:  n.Description,
		Location:     n.Location,
		Capacity:     n.Capacity,
		CurrentParts: n.CurrentParts,
	}
	if n.ParentID != nil {
		v.ParentID = *n.ParentID
	}
	if childType, ok := storageChildTypes[n.Type]; ok {
		v.ChildType = string(childType)
		v.ChildTypeLabel = storageTypeLabels[childType]
	}
	for _, c := range n.Children {
		v.Children = append(v.Children, storageNodeView(c))
	}
	return v
}

func (h *Handler) StoragePage(w http.ResponseWriter, r *http.Request) {
	if !h.requireInventoryView(w, r) { // wie das Menü (parts.go); bis 0.82.98 ohne Prüfung
		return
	}
	data := StoragePageData{
		BaseData: h.baseData(r, "storage", "Lagerverwaltung", "Übersicht"),
		Stats:    map[string]int{},
		CanEdit:  h.canEditStorage(r),
		Message:  r.URL.Query().Get("msg"), Err: r.URL.Query().Get("err"),
		BulkOpen: r.URL.Query().Get("bulk") == "1", BulkDone: r.URL.Query().Get("bulkdone"), BulkErr: r.URL.Query().Get("bulkerr"),
		OpenID: r.URL.Query().Get("open"),
	}
	// Abteilung (0.82.100): nur Orte, für die die Person ein Lager-Recht in deren Abteilung hat
	// (Orte ohne Abteilung sieht jeder mit einem Lager-Recht); Fehler heißen „nichts sichtbar“.
	q := r.URL.Query()
	sc, scErr := h.stockScopeFor(r)
	full, treeErr := h.visibleStorageViews(r.Context(), sc) // sichtbare Orte, vor dem Schlagwort-Filter
	if scErr != nil || treeErr != nil {
		componentLog("lager").Error().Err(errors.Join(scErr, treeErr)).Msg("abteilungen der lagerorte laden")
		sc, full = stockScope{}, nil
	}
	data.Tree = full
	if tagIDs := h.categoryFilterIDs(r, "storage"); tagIDs != nil {
		data.Tree = pruneStorageTree(data.Tree, tagIDs)
	}
	data.Targets = storageTargets(data.Tree)
	if sc.All {
		if stats, err := h.storage.GetStats(r.Context()); err == nil {
			data.Stats = stats
		}
	} else { // Kennzahlen nur über die sichtbaren Orte
		for _, t := range []string{"lagerort", "regal", "fach", "platz"} {
			data.Stats[t] = 0
		}
		countStorageTypes(full, data.Stats)
	}
	// Karten aus dem Menüband (?neu=1, ?kopieren=<id>) und Feld Abteilung „Neuer Lagerort“
	data.NewOpen = q.Get("neu") != ""
	if id := q.Get("kopieren"); bareUUIDRe.MatchString(id) {
		data.CopyNode = findStorageNodeView(full, id) // nur sichtbare Orte
		if t := q.Get("ziel"); data.NewFrame && data.CopyNode != nil && bareUUIDRe.MatchString(t) && findStorageNodeView(full, t) != nil {
			data.CopyTarget = t // „Einfügen“ nach „Kopieren“ (nur neuer Rahmen; der klassische bleibt wie er war): das Formular hat das Ziel schon gewählt, der Server prüft beim Absenden neu
		}
	}
	h.fillStorageRootDept(r, &data)
	h.fillStorageKeepers(r.Context(), &data)
	h.attachStockTree(r, &data.BaseData, "storage", stockSel{}, &stockListCtx{Scope: &sc})
	h.render(w, "storage", data)
}

// StorageCreateRoot: POST /storage – neuer Lagerort ganz oben. Feld department_id: eine
// Abteilung, in der die Person inventory.create hat (Ruling B7: niemand wird ausgesperrt, der
// heute anlegen darf); ohne Abteilung (für alle sichtbar) nur mit inventory.create überall.
func (h *Handler) StorageCreateRoot(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	lang := h.requestLang(r)
	name, plus := r.FormValue("name"), r.PostForm.Has("value") // „+“ neben einer Lagerort-Auswahl (pdh-select-add.js)
	if plus {
		name = r.PostForm.Get("value")
	}
	var dept *string
	if d := strings.TrimSpace(r.FormValue("department_id")); d != "" {
		if !bareUUIDRe.MatchString(d) || !h.departmentExists(r, d) {
			storageFormError(w, r, http.StatusBadRequest, tr(lang, "Abteilung nicht gefunden."))
			return
		}
		if !h.mayCreateRootIn(r, d) {
			storageFormError(w, r, http.StatusForbidden, tr(lang, "Für diese Abteilung fehlt das Recht „Lager: Ersatzteile und Lagerorte anlegen“."))
			return
		}
		dept = &d
	} else if !h.stockPermAll(r, "inventory.create") {
		storageFormError(w, r, http.StatusForbidden, tr(lang, "Einen Lagerort ohne Abteilung (für alle sichtbar) darf nur anlegen, wer überall Lagerorte anlegen darf – bitte eine Abteilung wählen."))
		return
	}
	node, err := h.storage.CreateWithDept(r.Context(), nil, name, "lagerort", r.FormValue("description"), r.FormValue("location"), "", u.ID, dept)
	if err != nil {
		if f := errField(err); f != "" {
			w.Header().Set("X-PDH-Field", f)
		}
		storageFormError(w, r, http.StatusBadRequest, h.storageErrText(r, err)) // FIX: sonst haelt htmx den Fehler fuer einen Erfolg
		return
	}
	if plus {
		writeJSON(w, http.StatusOK, map[string]string{"key": node.ID, "value": node.Name})
		return
	}
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusNoContent)
}

// StorageAddChild: POST /storage/{id}/children-web – Unterort mit inventory.create in der
// Abteilung des Elternknotens (er erbt sie).
func (h *Handler) StorageAddChild(w http.ResponseWriter, r *http.Request) {
	parentID := chi.URLParam(r, "id")
	r.ParseForm()
	u := getUser(r)
	if !h.hasPermRec(r, "inventory.create", "storage", parentID) {
		storageFormError(w, r, http.StatusForbidden, tr(h.requestLang(r), "Für diesen Lagerort fehlt das Recht „Lager: Ersatzteile und Lagerorte anlegen“."))
		return
	}
	_, err := h.storage.Create(r.Context(), &parentID, r.FormValue("name"), r.FormValue("type"), r.FormValue("description"), "", r.FormValue("capacity"), u.ID)
	if err != nil {
		if f := errField(err); f != "" {
			w.Header().Set("X-PDH-Field", f)
		}
		storageFormError(w, r, http.StatusBadRequest, h.storageErrText(r, err)) // FIX: sonst haelt htmx den Fehler fuer einen Erfolg
		return
	}
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusNoContent)
}

// ── Users Page ────────────────────────────────────────────────

type ITPageData struct {
	BaseData
	Assets []ITAssetView
	Stats  map[string]int
	Filter string
	// NetFilter "offline": nur Assets mit Quelle, die offline sind (?net=offline).
	NetFilter string
	// FilterLabel: Name der gefilterten Kategorie (Filterzeile im Ausdruck).
	FilterLabel string
	// Gone: Ein Verweis zeigte auf ein IT-Asset, das es nicht mehr gibt; CanLog: darf das Protokoll der Löschungen öffnen.
	Gone, CanLog bool
	// NetCandidates: offene (nicht ausgeblendete) Vorschläge des Netz-Abgleichs.
	NetCandidates int
	// Types: aktive Kategorien für „Neues Asset“; Filters: aktive Kategorien mit Assets (Filterknöpfe).
	Types   []ITTypeOption
	Filters []ITTypeOption
	// CanNewAsset: it.edit irgendwo – im neuen Rahmen gibt es das Formular „Neues Asset“ nur damit.
	CanNewAsset bool
	// CanDelete: it.admin irgendwo, neuer Rahmen – Kästchen zum Löschen mehrerer Assets (it_deletion_web.go).
	CanDelete bool
}

type ITAssetView struct {
	ID           string
	Name         string
	TypeLabel    string
	TypeIcon     string
	StatusLabel  string
	StatusClass  string
	IPAddress    string
	Hostname     string
	Manufacturer string
	Model        string
	SerialNo     string
	Location     string
	InfraName    string
	Notes        string
	// Netzabgleich: Abzeichen nur bei Assets mit Quelle.
	NetSource      bool
	NetStateLabel  string
	NetStateClass  string
	FirmwareUpdate bool
	NetDetached    bool // „Quelle getrennt“
}

type ITDetailData struct {
	BaseData
	Mark *itDelMarkView // zum Löschen vorgemerkt (it_deletion_marks.go)
	Supplier   *PartnerLink
	SupplierID string
	Users      []UserOption
	Asset      ITAssetDetailView
	// Net: Karte „Netz“ (nil = Asset ohne Quelle); CanNetEdit: it.edit für diesen Datensatz.
	Net         *ITNetDetailView
	NetDetached bool // Quelle getrennt: statt der Karte „Wieder verbinden“
	CanNetEdit  bool
	// Editing: neuer Rahmen, der Stift (?edit=1) hat das Formular geöffnet; klassisch steht es immer da.
	Editing bool
	// Types: Kategorien fürs Bearbeiten (aktive plus die ausgeblendete des Assets).
	Types       []ITTypeOption
	Notice, Err string
	// Messages: Reiter „Meldungen“ (nur neuer Rahmen, syslog_web.go); CanMessages: der Reiter wird angeboten.
	CanMessages bool
	Messages    *deviceMessages
}

type ITAssetDetailView struct {
	ID               string
	Name             string
	Type             string
	TypeLabel        string
	TypeIcon         string
	Status           string
	StatusLabel      string
	StatusClass      string
	Hostname         string
	IPAddress        string
	MACAddress       string
	Manufacturer     string
	ManufacturerID   string
	ManufacturerName string
	Model            string
	SerialNo         string
	Location         string
	OS               string
	PurchasedAt      string
	WarrantyUntil    string
	AssignedID       string
	AssigneeName     string
	Assigned         []assignees.Person // Zuständige in Reihenfolge
	ResponsibleID    string
	ResponsibleName  string
	InfrastructureID string
	InfraName        string
	Notes            string
	CreatedAgo       string
}

type UsersPageData struct {
	BaseData
	PasswordHint    string // Richtlinie beim Anlegen (password_policy.go)
	SSOOnly         bool   // „Nur SSO“ gilt: Kennwort beim Anlegen freiwillig
	Users           []UserView
	TotalUsers      int
	ActiveUsers     int
	Filter          string
	RoleStats       []RoleStat
	Roles           []*rbac.Role
	CanPromoteAdmin bool
	ScopedToOwnTeam bool         // Betrachter hat kein system.manage_users, sieht/bearbeitet nur eigene (indirekte) Unteruser
	ManagerOptions  []UserOption // fuer die "Vorgesetzter"-Auswahl im Bearbeiten-Formular
	Departments     []string     // Auswahl fuer das Feld Abteilung
	DeptFilter      string       // ?dept=
	GroupFilter     string       // ?group=
	GroupOptions    []UserOption // Gruppen fuer den Filter
	RoleFilters     []RoleFilter // Rollen-Knöpfe, automatisch aus den vorhandenen Rollen
	ShowInactive    bool         // ?inactive=1
	InactiveUsers   int
	Note            string // ?note= – feste Meldung aus userNotes, z. B. nach dem Speichern an einer Person, die nicht mehr unterstellt ist
	ExternalNew     bool   // Knopf und Formular „Zeitarbeitskraft anlegen“ (external_users.go)
}

// RoleFilter: ein Rollen-Knopf über der Benutzerliste.
type RoleFilter struct {
	Key, Label, Icon string
	Count            int
}

type UserView struct {
	ID              string
	Username        string
	Email           string
	NextcloudUserID string
	FirstName       string
	LastName        string
	FullName        string
	Initials        string
	AvatarBg        template.CSS
	AvatarURL       string // Profilbild (avatar.go), "" = Initialen
	RoleValue       string
	RoleLabel       string
	RoleClass       string
	IsSystemUser    bool
	Department      string
	Phone           string
	Active          bool
	HasCard         bool // mindestens eine Karte angelernt (user_cards); die Karten-ID selbst kennt das PDH nicht, nur ihren Hash
	CardCount       int  // Zahl der Karten der Person (nie ihr Inhalt)
	CanDeleteCards  bool // darf die Karten der Person unter Personal → Karten löschen
	CanAddCards     bool // darf der Person eine Karte anlernen (people.cards.add für ihre Abteilung)
	CanManage       bool // „Benutzer verwalten“ und höherer Rang: Rolle ändern, deaktivieren
	CanAccount      bool // darf das Konto verwalten (mayManageAccount): Anmeldedaten sehen und ändern
	CanEditProfile  bool // CanAccount ODER dieser Nutzer ist ein (indirekter) Unteruser (user_team.go)
	ManagerID       string
	ManagerName     string

	// Zeitarbeitskraft (external_users.go): abgespeckter Stamm, Anmeldeart, Einsatzende
	IsExternal  bool
	Agency      string
	LoginMode   string // password | card | both
	ValidUntil  string // JJJJ-MM-TT (Formularfeld), "" = keins
	ExpiresText string // „läuft ab am TT.MM.JJJJ“ in den 7 Tagen davor, sonst ""

	OnCallDuty      bool
	ShiftLocksmith1 bool
	ShiftLocksmith2 bool
	Sharpening      bool
	HeatingFill     bool
	ShiftLeader     bool
	Groups          string // Gruppen, kommagetrennt
}

type RoleStat struct {
	Icon  string
	Label string
	Count int
}

// roleLabelMap liefert key->label für alle Rollen (inkl. selbst angelegter),
// fuer die Anzeige in UserViews.
func (h *Handler) roleLabelMap(ctx context.Context) map[string]string {
	roles, _ := h.rbac.ListRoles(ctx)
	m := map[string]string{}
	for _, ro := range roles {
		m[ro.Key] = ro.Label
	}
	return m
}

// avatarFor liefert Initialen und eine stabile (namensabhaengige)
// Hintergrundfarbe fuer die runden Avatar-Kreise - gemeinsam genutzt von
// Benutzerverwaltung und Organigramm, damit dieselbe Person ueberall
// gleich aussieht.
func avatarFor(firstName, lastName string) (initials string, bg template.CSS) {
	// Farben aus tokens.css (weiße Schrift mit mindestens 4,5 : 1)
	avatarBgs := []template.CSS{"var(--av-1)", "var(--av-2)", "var(--av-3)", "var(--av-4)", "var(--av-5)", "var(--av-6)", "var(--av-7)"}
	if len(firstName) > 0 {
		initials += string([]rune(firstName)[:1])
	}
	if len(lastName) > 0 {
		initials += string([]rune(lastName)[:1])
	}
	bg = avatarBgs[(len(firstName)+len(lastName))%len(avatarBgs)]
	return initials, bg
}

func (h *Handler) userView(r *http.Request, u *users.User, roleLabels, userNames map[string]string, subordinateIDs map[string]bool) UserView {
	roleClasses := map[users.Role]string{
		"admin": "b-red", "manager": "b-blue", "technician": "b-green",
		"worker": "b-gray", "viewer": "b-gray",
	}
	roleClass, ok := roleClasses[u.Role]
	if !ok {
		roleClass = "b-amber" // eigene Rollen
	}
	initials, bg := avatarFor(u.FirstName, u.LastName)

	label := roleLabels[string(u.Role)]
	if label == "" {
		label = string(u.Role)
	}
	canManage := h.canManageUsers(r) && h.outranksRole(r, string(u.Role)) && h.mayTouchSystemUser(r, u)
	canAccount := h.mayManageAccount(r, u.ID, string(u.Role))
	managerID := derefOr(u.ManagerID, "")
	// Nextcloud-Kennung gehört zur Anmeldung: nur für die Verwaltung dieses Kontos
	nextcloudID := ""
	if canAccount {
		nextcloudID = u.NextcloudUserID
	}
	// Karten: die angelernten (user_cards)
	cardCount := h.userCardCount(r.Context(), u.ID)

	return UserView{
		ID: u.ID, Username: u.Username, Email: u.Email,
		NextcloudUserID: nextcloudID,
		FirstName:       u.FirstName, LastName: u.LastName,
		FullName: u.FirstName + " " + u.LastName,
		Initials: initials, AvatarBg: bg,
		RoleValue:    string(u.Role),
		RoleLabel:    label,
		RoleClass:    roleClass,
		IsSystemUser: u.IsSystemUser,
		HasCard:      cardCount > 0,
		CardCount:    cardCount, CanDeleteCards: canAccount && h.hasPerm(r, permCardsDelete),
		CanAddCards: canAccount && h.hasPerm(r, permCardsAdd),
		Department:  u.Department, Phone: u.Phone, Active: u.Active,
		CanManage:      canManage,
		CanAccount:     canAccount,
		CanEditProfile: canAccount || subordinateIDs[u.ID],
		ManagerID:      managerID,
		ManagerName:    userNames[managerID],
		OnCallDuty:     u.OnCallDuty, ShiftLocksmith1: u.ShiftLocksmith1, ShiftLocksmith2: u.ShiftLocksmith2,
		Sharpening: u.Sharpening, HeatingFill: u.HeatingFill, ShiftLeader: u.ShiftLeader,
		IsExternal: u.IsExternal, Agency: u.AgencyName, LoginMode: u.LoginMode,
		ValidUntil: externalDateField(u), ExpiresText: externalExpiresText(h.requestLang(r), u),
	}
}

func (h *Handler) Users(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor := getUser(r)
	actorRoleKey := string(actor.Role)
	canFullyManage := h.canManageUsers(r)
	subordinateList, _ := h.users.SubordinateIDs(ctx, actor.ID)
	subordinateSet := make(map[string]bool, len(subordinateList))
	for _, id := range subordinateList {
		subordinateSet[id] = true
	}
	// Ohne Unterstellte gibt es nichts zu sehen – außer der Meldung, warum zuletzt nichts gespeichert wurde.
	note := userNote(h.requestLang(r), r.URL.Query().Get("note"))
	if !canFullyManage && len(subordinateSet) == 0 && note == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	filter := r.URL.Query().Get("role")
	showInactive := r.URL.Query().Get("inactive") == "1"
	deptFilter := r.URL.Query().Get("dept")
	groupFilter := r.URL.Query().Get("group")
	var groupMembers map[string]bool
	if groupFilter != "" {
		groupMembers = map[string]bool{}
		for _, g := range h.loadGroups(ctx) {
			if g.ID == groupFilter {
				groupMembers = g.MemberIDs
			}
		}
	}
	// ?abteilung=<id>: Personen dieser Abteilung samt Unterabteilungen (nach users.department_id), "none" = ohne
	// Abteilung; eine unbekannte Kennung liefert eine leere Liste (Baum links, people_tree.go).
	deptSel := r.URL.Query().Get("abteilung")
	var deptOf map[string]string
	var deptSet map[string]bool
	deptFailed := false // Zuordnung nicht lesbar: lieber keine Liste als eine falsche (K1)
	if deptSel != "" {
		var derr error
		if deptOf, derr = h.userDepartmentIDs(ctx); derr != nil {
			deptFailed = true
		}
		if deptSel != peopleNoneID {
			// nur Abteilungen, die der Baum der Person zeigt (wie attachPeopleTree); eine
			// ausgeblendete Oberabteilung ist so unbekannt wie eine erfundene Kennung (N1)
			pAll, pIDs := h.peopleSight(r)
			shown := peopleShownDepts(h.loadDepartments(ctx), h.peopleRows(r, pAll, pIDs, showInactive), pAll)
			deptSet = deptSubtree(shown, deptSel)
		}
	}
	data := UsersPageData{
		BaseData:        h.baseData(r, "users", "Benutzerverwaltung", "Rollen"),
		Filter:          filter,
		CanPromoteAdmin: h.actorIsAdmin(r) && h.rbac.Outranks(actorRoleKey, "admin"),
		ScopedToOwnTeam: !canFullyManage,
		ExternalNew:     canFullyManage,
		ManagerOptions:  h.userOptions(ctx),
		Note:            note,
	}

	roles, _ := h.rbac.ListRoles(ctx)
	for _, ro := range roles {
		if h.rbac.Outranks(actorRoleKey, ro.Key) {
			data.Roles = append(data.Roles, ro)
		}
	}
	roleLabelByKey := h.roleLabelMap(ctx)
	if deptFailed {
		data.Note = tr(h.requestLang(r), "Die Abteilungen konnten gerade nicht gelesen werden. Bitte später noch einmal versuchen.")
	}

	allUsers, err := h.users.List(ctx)
	if err == nil {
		userNames := make(map[string]string, len(allUsers))
		for _, u := range allUsers {
			userNames[u.ID] = strings.TrimSpace(u.FirstName + " " + u.LastName)
		}
		roleCounts := map[string]int{}
		scopedTotal := 0
		for _, u := range allUsers {
			if !canFullyManage && !subordinateSet[u.ID] {
				continue
			}
			scopedTotal++
			if !u.Active {
				data.InactiveUsers++
				if !showInactive {
					continue
				}
			} else {
				data.ActiveUsers++
				roleCounts[string(u.Role)]++
			}
			if (filter == "" || string(u.Role) == filter) &&
				(deptFilter == "" || strings.EqualFold(strings.TrimSpace(u.Department), deptFilter)) &&
				(groupMembers == nil || groupMembers[u.ID]) &&
				!deptFailed &&
				(deptSel == "" || (deptSel == peopleNoneID && deptOf[u.ID] == "") || (deptSel != peopleNoneID && deptSet[deptOf[u.ID]])) {
				data.Users = append(data.Users, h.userView(r, u, roleLabelByKey, userNames, subordinateSet))
			}
		}
		avatars := h.avatarPaths(r.Context())
		for i := range data.Users {
			data.Users[i].AvatarURL = avatarURL(data.Users[i].ID, avatars[data.Users[i].ID])
		}
		if canFullyManage {
			data.TotalUsers = len(allUsers)
		} else {
			data.TotalUsers = scopedTotal
		}
		roleIcons := map[string]string{"admin": "👑", "manager": "📋", "technician": "🔧", "worker": "👷", "viewer": "👁️"}
		for _, ro := range roles {
			if roleCounts[ro.Key] > 0 || ro.Key == filter {
				icon := roleIcons[ro.Key]
				if icon == "" {
					icon = "🔑"
				}
				data.RoleStats = append(data.RoleStats, RoleStat{Icon: icon, Label: ro.Label, Count: roleCounts[ro.Key]})
				data.RoleFilters = append(data.RoleFilters, RoleFilter{Key: ro.Key, Label: ro.Label, Icon: icon, Count: roleCounts[ro.Key]})
			}
		}
		// Gruppen je Person (unter der Abteilung angezeigt)
		groupsOf := map[string][]string{}
		for _, g := range h.loadGroups(ctx) {
			for id := range g.MemberIDs {
				groupsOf[id] = append(groupsOf[id], g.Name)
			}
		}
		for i := range data.Users {
			sort.Strings(groupsOf[data.Users[i].ID])
			data.Users[i].Groups = strings.Join(groupsOf[data.Users[i].ID], ", ")
		}
	}
	data.ShowInactive = showInactive
	data.Departments = h.departmentNames(r.Context())
	data.DeptFilter, data.GroupFilter = deptFilter, groupFilter
	for _, g := range h.loadGroups(ctx) {
		data.GroupOptions = append(data.GroupOptions, UserOption{ID: g.ID, Name: g.Name})
	}
	data.PasswordHint = h.passwordHint(r, true, true)
	data.SSOOnly = h.ssoOnly(ctx)
	h.render(w, "users", data)
}

func (h *Handler) UserSaveWeb(w http.ResponseWriter, r *http.Request) {
	// Das Formular sendet multipart/form-data (new FormData(userForm) im
	// Browser) - r.ParseForm() liest bei diesem Content-Type den Body
	// NICHT (siehe net/http-Doku: nur application/x-www-form-urlencoded),
	// wodurch jedes Feld leer ankaeme. ParseMultipartForm deckt beides ab.
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	if err := h.constructionGuardForm(r); err != nil { // Anlage im Bau (Projektmodus)
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	ctx := r.Context()
	userID := strings.TrimSpace(r.FormValue("user_id"))
	// Zusatz-Administrator: nur Personen seines Abteilungsbaums, nur in Abteilungen daraus (extra_role_guard.go)
	if dept := r.FormValue("department"); h.extraUserGuardRole(w, r, userID, &dept, r.FormValue("role")) {
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	email := strings.TrimSpace(r.FormValue("email"))
	firstName := strings.TrimSpace(r.FormValue("first_name"))
	lastName := strings.TrimSpace(r.FormValue("last_name"))
	password := r.FormValue("password")
	missing := func() bool {
		if username != "" && firstName != "" && lastName != "" {
			return false
		}
		http.Error(w, "Vorname, Nachname und Benutzername sind Pflichtfelder", http.StatusBadRequest)
		return true
	}
	roleValue := strings.TrimSpace(r.FormValue("role"))
	canFullyManage := h.canManageUsers(r)

	// common setzt die Felder, die nur die Verwaltung des Kontos schreibt (Vorgesetzte:
	// saveTeamProfile, user_team.go). Rolle und Benutzername sind bewusst NICHT
	// enthalten: die Rolle wird separat ueber die Rang-Hierarchie freigegeben (siehe unten), der
	// Benutzername ist nach dem Anlegen nicht mehr aenderbar.
	common := func(u *users.User, managerID *string) {
		u.Email = email
		u.NextcloudUserID = strings.TrimSpace(r.FormValue("nextcloud_user_id"))
		u.FirstName = firstName
		u.LastName = lastName
		u.Department = strings.TrimSpace(r.FormValue("department"))
		u.Phone = strings.TrimSpace(r.FormValue("phone"))
		u.IsSystemUser = r.FormValue("is_system_user") == "on"
		u.ManagerID = managerID
		u.OnCallDuty = r.FormValue("on_call_duty") == "on"
		u.ShiftLocksmith1 = r.FormValue("shift_locksmith_1") == "on"
		u.ShiftLocksmith2 = r.FormValue("shift_locksmith_2") == "on"
		u.Sharpening = r.FormValue("sharpening") == "on"
		u.HeatingFill = r.FormValue("heating_fill") == "on"
		u.ShiftLeader = r.FormValue("shift_leader") == "on"
	}

	if userID == "" {
		// Neuanlage bleibt Admins/Managern mit system.manage_users
		// vorbehalten - Unteruser-Zugriff gilt nur fuers Bearbeiten
		// bestehender Personen.
		if !canFullyManage {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
			return
		}
		if missing() {
			return
		}
		if roleValue == "" {
			http.Error(w, "Bitte eine Rolle auswählen", http.StatusBadRequest)
			return
		}
		role := users.Role(roleValue)
		if !h.outranksRole(r, string(role)) {
			http.Error(w, "keine berechtigung für diese Rolle", http.StatusForbidden)
			return
		}
		if role == users.RoleAdmin && !h.actorIsAdmin(r) {
			http.Error(w, "nur Administratoren dürfen die Admin-Rolle vergeben", http.StatusForbidden)
			return
		}
		// „Nur SSO“: ein Kennwort ist nicht nötig – das Konto bleibt dann ohne Kennwort (wie bei /api/v1/users/register).
		if !(password == "" && h.ssoOnly(ctx)) && len(password) < 8 {
			http.Error(w, "Neues Passwort muss mindestens 8 Zeichen lang sein", http.StatusBadRequest)
			return
		}
		if r.FormValue("is_system_user") == "on" && !h.mayManageSystemUsers(r) {
			http.Error(w, "Systembenutzer anlegen darf nur, wer das Recht „Systembenutzer anlegen und ändern“ hat", http.StatusForbidden)
			return
		}
		if r.FormValue("is_system_user") == "on" && !h.ssoSystemUserMayChange(r) { // solange „Nur SSO“ an ist, nur mit system.sso
			http.Error(w, "Systembenutzer anlegen darf nur, wer die Anmeldung per SSO einrichten darf", http.StatusForbidden)
			return
		}
		managerID, err := h.validatedManagerID(ctx, "", r.FormValue("manager_id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in := &users.CreateUserInput{
			Username: username, Email: email, Password: password,
			NextcloudUserID: strings.TrimSpace(r.FormValue("nextcloud_user_id")),
			FirstName:       firstName, LastName: lastName, Role: role,
			Department:   strings.TrimSpace(r.FormValue("department")),
			Phone:        strings.TrimSpace(r.FormValue("phone")),
			IsSystemUser: r.FormValue("is_system_user") == "on",
			ManagerID:    managerID,
			OnCallDuty:   r.FormValue("on_call_duty") == "on", Sharpening: r.FormValue("sharpening") == "on",
			HeatingFill: r.FormValue("heating_fill") == "on", ShiftLeader: r.FormValue("shift_leader") == "on",
			ShiftLocksmith1: r.FormValue("shift_locksmith_1") == "on", ShiftLocksmith2: r.FormValue("shift_locksmith_2") == "on",
		}
		if _, err := h.users.Register(ctx, in); err != nil {
			http.Error(w, database.UserError(err).Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	currentUser, err := h.loadAccount(ctx, userID)
	if err != nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	// Verwalten (Recht und Rang, mayManageAccount) oder nur Vorgesetzter: dann allein die
	// Felder aus user_team.go, Anmeldedaten und Rolle bleiben.
	_, mayEdit, manage, _ := h.userAccess(r, userID, string(currentUser.Role))
	if !mayEdit {
		http.Error(w, "keine berechtigung, diesen Benutzer zu bearbeiten", http.StatusForbidden)
		return
	}
	if !manage {
		if err := h.saveTeamProfile(r, currentUser); err != nil {
			http.Error(w, err.Error(), teamStatus(err))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if missing() {
		return
	}

	role := currentUser.Role
	if roleValue != "" {
		newRole := users.Role(roleValue)
		if newRole != currentUser.Role {
			if !h.outranksRole(r, string(newRole)) {
				http.Error(w, "keine berechtigung für diese Rolle", http.StatusForbidden)
				return
			}
			if newRole == users.RoleAdmin && !h.actorIsAdmin(r) {
				http.Error(w, "nur Administratoren dürfen die Admin-Rolle vergeben", http.StatusForbidden)
				return
			}
			role = newRole
		}
	}

	managerID, err := h.validatedManagerID(ctx, userID, r.FormValue("manager_id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	oldEmail, wasSystem := currentUser.Email, currentUser.IsSystemUser
	if (r.FormValue("is_system_user") == "on") != wasSystem && !h.mayManageSystemUsers(r) {
		http.Error(w, "Die Systembenutzer-Eigenschaft ändert nur, wer das Recht „Systembenutzer anlegen und ändern“ hat", http.StatusForbidden)
		return
	}
	if (r.FormValue("is_system_user") == "on") != wasSystem && !h.ssoSystemUserMayChange(r) { // schaltet SSO für das Konto ein oder aus (nur bei „Nur SSO“ gesperrt)
		http.Error(w, "Die Systembenutzer-Eigenschaft ändert nur, wer die Anmeldung per SSO einrichten darf", http.StatusForbidden)
		return
	}
	// „Nur SSO“: Rollen- oder Systembenutzer-Wechsel darf den letzten anmeldbaren Inhaber von system.sso nicht entfernen.
	if toSystem := r.FormValue("is_system_user") == "on"; role != currentUser.Role || toSystem && !wasSystem {
		mod := ssoMod{NewRole: map[string]string{currentUser.ID: string(role)}}
		if toSystem {
			mod.DropUser = currentUser.ID
		}
		release, ok := h.ssoHolderGuard(w, ctx, mod)
		if !ok {
			return
		}
		defer release()
	}
	// Stammabteilung eines Administrators: ändern nur mit frischer Kennwort-Bestätigung (admin_home_gate.go)
	// Prüfen und Schreiben unter einer Sperre mit dem Abteilungsbaum (der Stand wird unter ihr neu gelesen).
	homeGuarded := false
	// Gesperrt wird, wenn die Person Administrator ist oder es mit diesem Speichern wird; ob das stimmt, entscheidet
	// die Prüfung unter der Sperre neu (die Rolle oben kann veraltet sein).
	if (currentUser.Role == users.RoleAdmin || role == users.RoleAdmin) && h.adminHomeMode(ctx) != "off" {
		release, lerr := h.adminHomeLockConn(ctx)
		if lerr != nil {
			http.Error(w, tr(h.requestLang(r), msgAdminHomeDeptErr), http.StatusServiceUnavailable)
			return
		}
		defer release()
		homeGuarded = true
		if ok, msg := h.adminHomeDeptChangeGuard(r, h.db, userID, strings.TrimSpace(r.FormValue("department")), string(role)); !ok {
			http.Error(w, msg, http.StatusForbidden)
			return
		}
	}
	common(currentUser, managerID)
	roleChanged := role != currentUser.Role
	currentUser.Role = role
	// Zusatzrolle vor dem Speichern: ein Abteilungswechsel entzieht sie (extra_role.go). Der Stand kommt aus dem
	// Zwischenspeicher der Rechte, nicht aus einem ungesperrten Lesen der Zeile (kein Wettlauf mit einer Vergabe).
	extraBefore := ""
	if e, ok := h.rbac.ExtraRoleOf(userID); ok {
		extraBefore = e.Kind
	}
	if err := h.users.UpdateWithPassword(ctx, currentUser, password); err != nil {
		http.Error(w, database.UserError(err).Error(), http.StatusBadRequest)
		return
	}
	h.extraAfterSave(r, userID, extraBefore)
	if homeGuarded {
		adminHomeCacheClear() // nach dem Speichern: Zwischenspeicher der Grenze und späte Leseergebnisse verwerfen
	}
	// Kennwort oder Rolle geändert: alle bisherigen Anmeldungen des Kontos enden (Migration 404, session_epoch.go).
	// Wer das eigene Konto bearbeitet, bleibt auf diesem Gerät angemeldet.
	h.apiAcc.forget(userID)
	if password != "" || roleChanged {
		adminHomeRevoke(userID, "") // Kennwort oder Rolle geändert: alle Freigaben dieser Person enden
	}
	if userID == getUser(r).ID && (password != "" || role != getUser(r).Role) {
		h.keepOwnSession(w, r, currentUser)
	}
	if currentUser.IsSystemUser != wasSystem {
		authLog(r, true, "sso-einstellung", "systembenutzer", getUser(r).ID, "", fmt.Sprintf("systembenutzer für %s: %v", userID, currentUser.IsSystemUser))
	}
	if !strings.EqualFold(oldEmail, currentUser.Email) { // die E-Mail kann die erste SSO-Verbindung bestimmen
		authLog(r, true, "konto-email", currentUser.Username, userID, "", "e-mail geändert von "+oldEmail+" auf "+currentUser.Email)
	}
	// Administrator in Nextcloud: Das Kennzeichen setzen nur Administratoren (nextcloud_sync.go).
	if h.actorIsAdmin(r) && r.FormValue("nextcloud_admin_shown") == "1" {
		_, _ = h.db.Exec(ctx, `UPDATE users SET nextcloud_admin = $1 WHERE id = $2::uuid`, r.FormValue("nextcloud_admin") == "on", userID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// validatedManagerID liest den gewaehlten Vorgesetzten aus dem Formular
// und verhindert Zyklen (niemand darf sein eigener oder ein indirekter
// eigener Vorgesetzter werden).
func (h *Handler) validatedManagerID(ctx context.Context, userID, raw string) (*string, error) {
	return validManagerID(userID, raw, func(managerID, targetID string) (bool, error) {
		return h.users.IsSubordinate(ctx, managerID, targetID)
	})
}

// validManagerID: die Prüfung selbst; isSub läuft bei Vorgesetzten in deren Transaktion (user_team.go).
// Beide Kennungen werden vorher in die Standardform gebracht (uuid.Parse → String):
// eine groß oder mit Klammern geschriebene eigene Kennung umgeht den Selbstvergleich nicht,
// gespeichert wird immer die Standardform.
func validManagerID(userID, raw string, isSub func(managerID, targetID string) (bool, error)) (*string, error) {
	if optionalID(raw) == nil {
		return nil, nil
	}
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("Die gewählte Person für Vorgesetzte/r ist ungültig")
	}
	canon := parsed.String()
	managerID := &canon
	if userID != "" {
		u, err := uuid.Parse(strings.TrimSpace(userID))
		if err != nil {
			return nil, fmt.Errorf("Die gewählte Person für Vorgesetzte/r ist ungültig")
		}
		userID = u.String()
	}
	if *managerID == userID {
		return nil, fmt.Errorf("Ein Benutzer kann nicht sein eigener Vorgesetzter sein")
	}
	if userID != "" {
		cyclic, err := isSub(userID, *managerID)
		if err != nil {
			return nil, fmt.Errorf("Vorgesetzten-Zuordnung konnte nicht geprüft werden")
		}
		if cyclic {
			return nil, fmt.Errorf("Der gewählte Vorgesetzte ist bereits ein Unteruser dieser Person")
		}
	}
	return managerID, nil
}

func (h *Handler) UserDeactivateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	target, locked, err := h.deactivateTarget(r.Context(), id)
	if err != nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.outranksRole(r, string(target.Role)) || (target.IsSystemUser && !h.mayManageSystemUsers(r)) {
		http.Error(w, "keine berechtigung, diesen Benutzer zu deaktivieren", http.StatusForbidden)
		return
	}
	release, ok := h.ssoHolderGuard(w, r.Context(), ssoMod{DropUser: id}) // „Nur SSO“: der letzte anmeldbare Inhaber bleibt
	if !ok {
		return
	}
	defer release()
	if err := h.users.Deactivate(r.Context(), id, target.Role); errors.Is(err, users.ErrRoleChanged) {
		http.Error(w, "Der Benutzer wurde inzwischen geändert. Bitte neu laden.", http.StatusConflict)
		return
	} else if err != nil {
		componentLog("rechte").Error().Err(err).Msg("benutzer deaktivieren")
		http.Error(w, "Deaktivieren fehlgeschlagen.", http.StatusInternalServerError)
		return
	}
	h.apiAcc.forget(id)
	if locked {
		h.directoryKeptHistory(r.Context(), id, getUser(r).ID)
	}
	w.Header().Set("Content-Type", "text/html")
	fmt.Fprintf(w, `<tr id="user-row-%s" style="opacity:.5">
		<td colspan="5" style="color:var(--muted);font-size:12px;padding:12px">Benutzer deaktiviert</td>
		<td></td></tr>`, id)
}

func (h *Handler) UserRoleWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	r.ParseForm()
	u, err := h.loadAccount(r.Context(), id)
	if err != nil {
		http.Error(w, "nicht gefunden", 404)
		return
	}
	newRole := users.Role(r.FormValue("role"))
	if !h.outranksRole(r, string(u.Role)) || !h.outranksRole(r, string(newRole)) || (u.IsSystemUser && u.ID != getUser(r).ID && !h.mayManageSystemUsers(r)) {
		http.Error(w, "keine berechtigung für diese Rolle", http.StatusForbidden)
		return
	}
	if newRole == users.RoleAdmin && !h.actorIsAdmin(r) {
		http.Error(w, "nur Administratoren dürfen die Admin-Rolle vergeben", http.StatusForbidden)
		return
	}
	if newRole != u.Role {
		release, ok := h.ssoHolderGuard(w, r.Context(), ssoMod{NewRole: map[string]string{u.ID: string(newRole)}})
		if !ok {
			return
		}
		defer release()
	}
	u.Role = newRole
	h.users.Update(r.Context(), u)
	h.Users(w, r)
}

// ── Rollen- & Berechtigungsverwaltung ────────────────────────────

type RolesPageData struct {
	BaseData
	Roles            []RoleColumn
	PermissionGroups []PermissionGroup
	PermissionCount  int
	Matrix           map[string]map[string]bool   // roleID -> permissionID -> granted
	MatrixDept       map[string]map[string]string // roleID -> permissionID -> Abteilung ("" = alle)
	RoleVia          map[string]map[string]string // roleID -> permissionID -> „‚…‘“ (abgeleitet durch, Rechte-Hierarchie)
	CanGrant         map[string]bool              // permKey -> darf die handelnde Person vergeben (rbac_guard.go)
	NextRoleLevel    int
	Departments      []deptView
	DeptNames        map[string]string   // departmentID -> Name
	RoleDepartments  map[string]string   // roleID -> departmentID
	RoleTrainings    map[string][]string // roleKey -> Pflichtschulungen
	Notice, Error    string
	Sel              string // gewählte Rolle (?rolle=, nur neuer Rahmen): die Matrix zeigt nur ihre Spalte
	Editing          bool   // neuer Rahmen: der Stift (?edit=1) hat die Seite zum Bearbeiten geöffnet
}

// Open: die Eingaben sind bedienbar – klassisch immer, im neuen Rahmen erst nach dem Stift.
func (d RolesPageData) Open() bool { return !d.NewFrame || d.Editing }

// Defer: Bearbeiten im neuen Rahmen – gespeichert wird erst mit „Speichern“ im Menüband.
func (d RolesPageData) Defer() bool { return d.NewFrame && d.Editing }

// BackURL: die Übersicht zur Seite (ohne ?edit=1), mit der gewählten Rolle.
func (d RolesPageData) BackURL() string {
	if d.Sel == "" {
		return "/admin/roles"
	}
	return "/admin/roles?rolle=" + url.QueryEscape(d.Sel)
}

// RoleColumn ist eine Rollen-Spalte der Berechtigungs-Matrix, angereichert
// um CanManage - ob der angemeldete Benutzer diese Rolle laut Hierarchie
// loeschen bzw. ihre Berechtigungen bearbeiten darf.
type RoleColumn struct {
	*rbac.Role
	CanManage bool
	UserCount int // aktive Benutzer mit dieser Rolle
}

type PermissionGroup struct {
	Category    string
	Permissions []*rbac.Permission
}

func (h *Handler) canManageRoles(r *http.Request) bool {
	return h.hasPerm(r, "system.manage_roles")
}

// actorIsAdmin: angemeldete Person hat die Rolle "admin" (nur Admins duerfen
// die Admin-Rolle vergeben).
func (h *Handler) actorIsAdmin(r *http.Request) bool {
	return getUser(r).Role == users.RoleAdmin
}

func (h *Handler) canManageUsers(r *http.Request) bool {
	u := getUser(r)
	return h.rbac.HasPermissionForUser(u.ID, string(u.Role), "system.manage_users")
}

// mayManageAccount: darf die angemeldete Person dieses Konto verwalten? „Benutzer verwalten“ und
// echt höherer Rang (Ausnahme: die ranghöchste Rolle verwaltet auch Gleichrangige, rbac.Outranks).
// Wer das Recht hat, pflegt auch das eigene Konto. Vorgesetzter zu sein genügt nie (user_team.go).
func (h *Handler) mayManageAccount(r *http.Request, targetID, targetRole string) bool {
	if !h.canManageUsers(r) {
		return false
	}
	if getUser(r).ID == targetID {
		return true
	}
	// Systembenutzer (Terminal, Leitstand: sehr lange Anmeldungen) pflegt nur, wer users.system hat
	return h.outranksRole(r, targetRole) && (h.mayManageSystemUsers(r) || !h.isSystemAccount(r.Context(), targetID))
}

// permUsersSystem: Recht, Systembenutzer (Terminal- und Leitstand-Konten) anzulegen und zu ändern (Migration 405).
const permUsersSystem = "users.system"

// mayManageSystemUsers: darf die angemeldete Person Systembenutzer anlegen, in einen Systembenutzer
// umstellen oder fremde Systembenutzer ändern? Nur Administratoren und Inhaber von users.system überall –
// „Benutzer verwalten“ allein genügt nicht, denn Systembenutzer bekommen sehr lange Anmeldungen.
func (h *Handler) mayManageSystemUsers(r *http.Request) bool {
	return h.actorIsAdmin(r) || h.hasPermEverywhere(r, permUsersSystem)
}

// isSystemAccount: ist das Konto ein Systembenutzer? Bei einem Lesefehler gilt es als Systembenutzer (im
// Zweifel gesperrt); ohne Datenbank (nur Tests) nicht.
func (h *Handler) isSystemAccount(ctx context.Context, id string) bool {
	if h.db == nil {
		return false
	}
	var sys bool
	if err := h.db.QueryRow(ctx, `SELECT is_system_user FROM users WHERE id = $1::uuid`, id).Scan(&sys); err != nil {
		return !errors.Is(err, pgx.ErrNoRows)
	}
	return sys
}

// outranksRole prueft, ob der angemeldete Benutzer die uebergebene Rolle
// in der Hierarchie verwalten darf (siehe rbac.Service.Outranks) - die
// zusaetzliche Schranke zu canManageUsers/canManageRoles, damit z.B. ein
// Manager mit "Benutzer verwalten" keine Admins bearbeiten oder befoerdern
// kann.
func (h *Handler) outranksRole(r *http.Request, roleKey string) bool {
	return h.rbac.Outranks(string(getUser(r).Role), roleKey)
}

func (h *Handler) RolesPage(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	ctx := r.Context()
	roles, _ := h.rbac.ListRoles(ctx)
	perms, _ := h.rbac.ListPermissions(ctx)
	matrix, _ := h.rbac.MatrixEntries(ctx)
	matrixDept, _ := h.rbac.MatrixDepartments(ctx)

	groups := groupPermissions(perms)
	canGrant := map[string]bool{}
	for _, p := range perms {
		canGrant[p.Key] = h.mayGrant(r, p.Key)
	}
	userCount := map[string]int{}
	if rows, err := h.db.Query(ctx, `SELECT role, COUNT(*) FROM users WHERE active GROUP BY role`); err == nil {
		for rows.Next() {
			var k string
			var n int
			if rows.Scan(&k, &n) == nil {
				userCount[k] = n
			}
		}
		rows.Close()
	}

	actorRoleKey := string(getUser(r).Role)
	roleColumns := make([]RoleColumn, 0, len(roles))
	for _, ro := range roles {
		roleColumns = append(roleColumns, RoleColumn{Role: ro, CanManage: h.rbac.Outranks(actorRoleKey, ro.Key), UserCount: userCount[ro.Key]})
	}
	nextRoleLevel := h.rbac.RoleLevel(actorRoleKey) - 1
	if nextRoleLevel < 0 {
		nextRoleLevel = 0
	}

	depts := h.loadDepartments(ctx)
	deptNames := map[string]string{}
	for _, d := range depts {
		deptNames[d.ID] = d.Name
	}
	data := RolesPageData{
		BaseData:         h.baseData(r, "roles", "Rollen & Berechtigungen", "Rollen"),
		Roles:            roleColumns,
		PermissionGroups: groups,
		PermissionCount:  len(perms),
		Matrix:           matrix,
		MatrixDept:       matrixDept,
		RoleVia:          h.roleViaLabels(roles, perms, matrix),
		CanGrant:         canGrant,
		NextRoleLevel:    nextRoleLevel,
		Departments:      depts,
		DeptNames:        deptNames,
		RoleDepartments:  h.roleDepartments(ctx),
		RoleTrainings:    h.roleTrainings(ctx),
		Notice:           r.URL.Query().Get("notice"),
		Error:            r.URL.Query().Get("error"),
	}
	if data.NewFrame && data.People != nil && data.People.Role != nil { // eine Rolle gewählt: nur ihre Spalte
		for _, c := range data.Roles {
			if c.Key == data.People.Role.Key { // nur eine Rolle, die in der Matrix steht, gilt als Auswahl (B5)
				data.Sel, data.Roles = c.Key, []RoleColumn{c}
				break
			}
		}
	}
	data.Editing = data.NewFrame && data.People != nil && data.People.Editing
	h.render(w, "roles", data)
}

// clampRoleLevel verhindert Rang-Eskalation: niemand darf eine Rolle auf
// einen Rang ueber der eigenen Rangstufe anlegen/setzen; unterhalb der
// ranghoechsten Rolle im System ist zusaetzlich nur ein echt niedrigerer
// Rang erlaubt (nicht gleichrangig).
func (h *Handler) clampRoleLevel(r *http.Request, level int) int {
	actorRoleKey := string(getUser(r).Role)
	actorLevel := h.rbac.RoleLevel(actorRoleKey)
	maxLevel := h.rbac.MaxRoleLevel()
	if level > actorLevel {
		level = actorLevel
	}
	if actorLevel < maxLevel && level >= actorLevel {
		level = actorLevel - 1
	}
	if level < 0 {
		level = 0
	}
	return level
}

func (h *Handler) RoleCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	key := strings.TrimSpace(r.FormValue("key"))
	label := strings.TrimSpace(r.FormValue("label"))
	level, err := strconv.Atoi(strings.TrimSpace(r.FormValue("level")))
	if err != nil {
		level = 0
	}
	level = h.clampRoleLevel(r, level)
	if key == "" || label == "" {
		http.Redirect(w, r, "/admin/roles?edit=1&error="+url.QueryEscape("Schlüssel und Anzeigename ausfüllen"), http.StatusFound)
		return
	}
	// Bereiche sind vorausgewählt, damit niemand versehentlich eine leere Leiste bekommt –
	// weitergegeben wird aber nur, was man selbst hat (mayGrant).
	var areas []string
	for _, p := range areaPermKeys() {
		if h.mayGrant(r, p) {
			areas = append(areas, p)
		}
	}
	if _, err := h.rbac.CreateRole(r.Context(), key, label, level, areas...); err != nil {
		http.Redirect(w, r, "/admin/roles?edit=1&error="+url.QueryEscape("Rolle „"+label+"“ nicht angelegt – gibt es den Schlüssel „"+key+"“ schon?"), http.StatusFound)
		return
	}
	http.Redirect(w, r, h.stayNew(r, "/admin/roles?notice="+url.QueryEscape("Rolle „"+label+"“ angelegt – jetzt unten in der Matrix die Rechte setzen")), http.StatusFound)
}

// RoleUpdateLevelWeb aendert die Rangstufe einer bestehenden Rolle
// (eingebaut oder benutzerdefiniert - nur das Loeschen ist auf
// benutzerdefinierte Rollen beschraenkt). Instant-Save-Feld auf der
// Rollen-Seite.
func (h *Handler) RoleUpdateLevelWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	role, err := h.rbac.GetRoleByID(r.Context(), id)
	if err != nil {
		http.Error(w, "Rolle nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.outranksRole(r, role.Key) {
		http.Error(w, "keine berechtigung, diese Rolle zu bearbeiten", http.StatusForbidden)
		return
	}
	r.ParseForm()
	level, err := strconv.Atoi(strings.TrimSpace(r.FormValue("level")))
	if err != nil {
		http.Error(w, "ungültiger Rang", http.StatusBadRequest)
		return
	}
	level = h.clampRoleLevel(r, level)
	if err := h.rbac.UpdateRoleLevel(r.Context(), id, level); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) RoleDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	role, err := h.rbac.GetRoleByID(r.Context(), id)
	if err != nil {
		http.Error(w, "Rolle nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.outranksRole(r, role.Key) {
		http.Error(w, "keine berechtigung, diese Rolle zu löschen", http.StatusForbidden)
		return
	}
	release, ok := h.ssoHolderGuard(w, r.Context(), ssoMod{RoleKey: role.Key, RoleDropAll: true}) // „Nur SSO“: der letzte anmeldbare Inhaber bleibt
	if !ok {
		return
	}
	defer release()
	h.rbac.DeleteRole(r.Context(), id)
	http.Redirect(w, r, "/admin/roles", http.StatusFound)
}

// RoleMatrixWeb schaltet eine einzelne Berechtigung fuer eine Rolle per
// htmx-Checkbox um, ohne die Seite neu zu laden.
func (h *Handler) RoleMatrixWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageRoles(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	roleID := r.FormValue("role_id")
	permID := r.FormValue("permission_id")
	granted := r.FormValue("granted") == "true"
	role, err := h.rbac.GetRoleByID(r.Context(), roleID)
	if err != nil {
		http.Error(w, "Rolle nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.outranksRole(r, role.Key) {
		http.Error(w, "keine berechtigung, diese Rolle zu bearbeiten", http.StatusForbidden)
		return
	}
	key, err := h.permKeyByID(r, permID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	dept := strings.TrimSpace(r.FormValue("department_id"))
	if dept != "" && !h.departmentExists(r, dept) {
		http.Error(w, "Abteilung nicht gefunden", http.StatusBadRequest)
		return
	}
	if granted && !h.mayGrantIn(r, key, dept) {
		http.Error(w, "Du kannst nur Rechte vergeben, die du selbst hast – und nur in deinen Abteilungen", http.StatusForbidden)
		return
	}
	if (key == permSSO || key == "system.admin") && (!granted || dept != "") { // „Nur SSO“: system.sso überall bleibt bei einem anmeldbaren Inhaber
		release, ok := h.ssoHolderGuard(w, r.Context(), ssoMod{RoleKey: role.Key, RoleDropSSO: key == permSSO, RoleDropAdm: key == "system.admin"})
		if !ok {
			return
		}
		defer release()
	}
	if granted {
		// Abteilung: "" = in allen Abteilungen
		if err := h.rbac.SetRolePermissionDepartment(r.Context(), roleID, permID, dept); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := h.rbac.SetRolePermission(r.Context(), roleID, permID, granted); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) SettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permManageRoles) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	if v, err := strconv.Atoi(r.FormValue("idle_timeout_minutes")); err == nil {
		h.rbac.SetIdleTimeoutMinutes(r.Context(), v)
	}
	if v, err := strconv.Atoi(r.FormValue("override_timeout_minutes")); err == nil {
		h.rbac.SetOverrideTimeoutMinutes(r.Context(), v)
	}
	http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=abmelden&notice="+url.QueryEscape("Auto-Logout gespeichert")+"#autologout"), http.StatusFound)
}

// ── Override-Anmeldung an Systemnutzer-Terminals ─────────────────
//
// Ablauf: An einem als "Systemnutzer" markierten, dauerhaft eingeloggten
// Terminal meldet sich jemand mit "system.override"-Berechtigung kurz mit
// den eigenen Zugangsdaten an, erledigt eine Aufgabe unter eigenem Namen,
// und kehrt danach (manuell per Button oder automatisch nach
// Inaktivitaet) wieder zum Systemnutzer zurueck. Der urspruengliche
// Systemnutzer-Token wird dafuer im Cookie "pdh_return_token"
// zwischengespeichert - er wird niemals ueberschrieben, solange eine
// Override-Sitzung bereits laeuft, damit sich Override-Anmeldungen nicht
// verschachteln koennen.

// OverrideLoginRFIDWeb: wie OverrideLoginWeb, aber per RFID-Karten-UID
// statt E-Mail+Passwort - der praktische Regelfall am Terminal ("kurz
// Karte dranhalten"), Formular mit E-Mail+Passwort bleibt als Fallback.
func (h *Handler) OverrideLoginRFIDWeb(w http.ResponseWriter, r *http.Request) {
	systemCookie, err := r.Cookie("pdh_token")
	if err != nil || systemCookie.Value == "" {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	current := getUser(r)
	if !current.IsSystemUser {
		http.Redirect(w, r, "/?override_error=nur_am_systemnutzer", http.StatusFound)
		return
	}

	r.ParseForm()
	uid := strings.TrimSpace(r.FormValue("uid"))
	if uid == "" {
		http.Redirect(w, r, "/?override_error=unbekannte_karte", http.StatusFound)
		return
	}
	// Ort, Bremse und Nachschlagen in einer Prüfung; Fehlschläge hat checkCard schon protokolliert.
	out := h.checkCard(r, uid, "override-rfid")
	if !out.OK {
		switch {
		case out.Place() && out.Msg == msgCardBroken:
			http.Redirect(w, r, "/?override_error=karte_gestoert", http.StatusFound)
		case out.Place():
			http.Redirect(w, r, "/?override_error=karte_ort", http.StatusFound)
		case out.Blocked():
			http.Redirect(w, r, "/?override_error="+overrideBlockedCode(out), http.StatusFound)
		case out.Down():
			http.Redirect(w, r, "/?override_error=token", http.StatusFound)
		default:
			http.Redirect(w, r, "/?override_error=unbekannte_karte", http.StatusFound)
		}
		return
	}
	overrideUser := out.User
	ovLogin := "Karte " + maskUID(uid)
	ovName := strings.TrimSpace(overrideUser.FirstName + " " + overrideUser.LastName)
	if !h.rbac.HasPermissionForUser(overrideUser.ID, string(overrideUser.Role), "system.override") {
		authLog(r, false, "override-rfid", ovLogin, overrideUser.ID, ovName, "keine_berechtigung")
		http.Redirect(w, r, "/?override_error=keine_berechtigung", http.StatusFound)
		return
	}

	if _, err := r.Cookie("pdh_return_token"); err != nil {
		setReturnCookie(w, r, systemCookie.Value, 86400)
	}

	overrideTTL := time.Duration(h.rbac.OverrideTimeoutMinutes()) * time.Minute
	tokenStr, err := h.issueSessionWith(overrideUser, overrideTTL, "card", out.Origin, map[string]interface{}{"override": true})
	if err != nil {
		authLog(r, false, "override-rfid", ovLogin, overrideUser.ID, ovName, "token")
		http.Redirect(w, r, "/?override_error=token", http.StatusFound)
		return
	}
	maxAge := int(overrideTTL.Seconds())
	setSessionCookie(w, r, &http.Cookie{Value: tokenStr, Path: "/", MaxAge: maxAge, SameSite: http.SameSiteLaxMode})
	scanJumpClear(w) // Override-Sitzung ist keine Sprung-Sitzung (scan_jump.go)
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: overrideUser.ID, Path: "/", MaxAge: maxAge, SameSite: http.SameSiteLaxMode})
	authLog(r, true, "override-rfid", ovLogin, overrideUser.ID, ovName, "")
	http.Redirect(w, r, "/", http.StatusFound)
}

func (h *Handler) OverrideLoginWeb(w http.ResponseWriter, r *http.Request) {
	systemCookie, err := r.Cookie("pdh_token")
	if err != nil || systemCookie.Value == "" {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	current := getUser(r)
	if !current.IsSystemUser {
		http.Redirect(w, r, "/?override_error=nur_am_systemnutzer", http.StatusFound)
		return
	}

	r.ParseForm()
	out := h.checkPassword(r, r.FormValue("email"), r.FormValue("password"), "override")
	if !out.OK {
		switch {
		case out.Blocked():
			http.Redirect(w, r, "/?override_error="+overrideBlockedCode(out), http.StatusFound)
		case out.Down():
			http.Redirect(w, r, "/?override_error=token", http.StatusFound)
		default:
			http.Redirect(w, r, "/?override_error=zugangsdaten", http.StatusFound)
		}
		return
	}
	overrideUser := out.User
	// Genau ein Eintrag je Ausgang: Falsch, gebremst und gestört hat checkPassword schon geschrieben.
	ovLogin := r.FormValue("email")
	ovName := strings.TrimSpace(overrideUser.FirstName + " " + overrideUser.LastName)
	overrideUser, codeMsg := h.confirmSecondFactor(r, overrideUser, r.FormValue("code"))
	if codeMsg != "" {
		authLog(r, false, "override", ovLogin, overrideUser.ID, ovName, "zweiter_faktor")
		http.Redirect(w, r, "/?override_error=zweiter_faktor", http.StatusFound)
		return
	}
	if !h.rbac.HasPermissionForUser(overrideUser.ID, string(overrideUser.Role), "system.override") {
		authLog(r, false, "override", ovLogin, overrideUser.ID, ovName, "keine_berechtigung")
		http.Redirect(w, r, "/?override_error=keine_berechtigung", http.StatusFound)
		return
	}
	if due, _ := h.passwordChangeDue(r, overrideUser); due {
		authLog(r, false, "override", ovLogin, overrideUser.ID, ovName, "passwort_aendern")
		http.Redirect(w, r, "/?override_error=passwort_aendern", http.StatusFound)
		return
	}

	// Nur beim allerersten Override-Login den Rueckkehr-Token setzen, damit
	// verschachtelte Override-Anmeldungen nicht den eigentlichen
	// Systemnutzer "verlieren".
	if _, err := r.Cookie("pdh_return_token"); err != nil {
		setReturnCookie(w, r, systemCookie.Value, 86400)
	}

	overrideTTL := time.Duration(h.rbac.OverrideTimeoutMinutes()) * time.Minute
	tokenStr, err := h.issueSessionWith(overrideUser, overrideTTL, "pwd", out.Origin, map[string]interface{}{"override": true, claimMFA: tfaIsFull(r.Context(), overrideUser.ID)})
	if err != nil {
		authLog(r, false, "override", ovLogin, overrideUser.ID, ovName, "token")
		http.Redirect(w, r, "/?override_error=token", http.StatusFound)
		return
	}
	maxAge := int(overrideTTL.Seconds())
	setSessionCookie(w, r, &http.Cookie{Value: tokenStr, Path: "/", MaxAge: maxAge, SameSite: http.SameSiteLaxMode})
	scanJumpClear(w) // Override-Sitzung ist keine Sprung-Sitzung (scan_jump.go)
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: overrideUser.ID, Path: "/", MaxAge: maxAge, SameSite: http.SameSiteLaxMode})
	authLog(r, true, "override", ovLogin, overrideUser.ID, ovName, "")
	http.Redirect(w, r, "/", http.StatusFound)
}

// OverrideLogoutWeb kehrt zur Systemnutzer-Sitzung zurueck (Button "Zurück
// zum Systemnutzer" oder automatisch per Inaktivitaets-Timer im Frontend).
// Ohne aktive Override-Sitzung faellt das Verhalten auf einen normalen
// Logout zurueck.
func (h *Handler) OverrideLogoutWeb(w http.ResponseWriter, r *http.Request) {
	h.pdhHandoffRevokeCookie(r) // PDH-Sitzung am Terminal serverseitig beenden (terminal_pdh.go)
	returnCookie, err := r.Cookie("pdh_return_token")
	if err != nil || returnCookie.Value == "" {
		h.Logout(w, r)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "pdh_return_token", Value: "", Path: "/", MaxAge: -1})

	token, parseErr := jwt.Parse(returnCookie.Value, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unerwartete signaturmethode")
		}
		return []byte(h.jwtSecret), nil
	})
	if parseErr != nil || !token.Valid {
		h.Logout(w, r)
		return
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	userID, _ := claims["sub"].(string)
	if !ok || userID == "" {
		h.Logout(w, r)
		return
	}
	// Die Sitzung der Person endet hier: ihr Token am Server zurückziehen (session_revoke.go) –
	// nie das Token, zu dem zurückgekehrt wird (Vergleich über den Fingerabdruck: dasselbe
	// Token kann in zwei Schreibweisen vorliegen).
	if c, err := r.Cookie("pdh_token"); err == nil && tokenFingerprint(c.Value) != tokenFingerprint(returnCookie.Value) {
		h.revokeRequestSession(r)
	}
	returnMaxAge, isDevice, target := 86400, false, "/"
	if h.tokenDevice(returnCookie.Value) != "" {
		returnMaxAge, isDevice, target = deviceCookieMaxAge, true, "/terminal" // Gerätesitzung behält ihre 400 Tage
	}
	// zurück zum Systemnutzer: Ein Ausweis gehört nie ihm (SaverStart lehnt Systembenutzer ab) – weg damit
	setSessionCookie(w, r, &http.Cookie{Value: returnCookie.Value, Path: "/", MaxAge: returnMaxAge, HttpOnly: isDevice, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: userID, Path: "/", MaxAge: returnMaxAge, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, target, http.StatusFound)
}

// ── Wiederhergestellte Handler ────────────────────────────────

func (h *Handler) FaultChatWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseForm()
	message := r.FormValue("message")
	if message == "" {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "")
		return
	}
	reply, err := h.faults.Chat(r.Context(), id, getUser(r).ID, message, nil)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err != nil {
		componentLog("copilot").Error().Err(err).Str("stoerung", id).Msg("chat fehlgeschlagen")
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px;margin-bottom:10px"><i class="ti ti-alert-circle"></i> Copilot: %s</div>`, esc(err.Error()))
		return
	}
	fmt.Fprintf(w, `<div style="margin-bottom:10px"><div style="font-size:10px;color:var(--muted);margin-bottom:3px">Copilot</div><div style="color:var(--text);line-height:1.5;font-size:12px;white-space:pre-wrap">%s</div></div>`, esc(reply))
}

func (h *Handler) TimeStopWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	u := getUser(r)
	// volle Dauer (auch eine vergessene Zeit wird hier nicht gekappt), auf die freie Lücke gekürzt
	res, err := h.time.StopWith(r.Context(), id, u.ID, time.Time{})
	w.Header().Set("Content-Type", "text/html")
	if err != nil { // fremd oder unbekannt 404 (gleicher Satz wie Ändern und Löschen), schon beendet oder abgelehnt 409
		code, msg := h.timeFail(r, err)
		if code == http.StatusNotFound {
			msg = errTimeEntryHidden
		}
		setErrHead(w, msg)
		w.WriteHeader(htmxRefusalStatus(r, code))
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px;padding:8px 0">%s</div>`, esc(msg))
		return
	}
	note := h.timeNoteFor(r, &res)
	setNoticeHead(w, note)
	fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px;padding:8px 0"><i class="ti ti-check"></i> Zeit gestoppt%s</div>`, timeNoteSuffix(note))
}

func parseDateTimeLocal(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", v, time.Local); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, v)
}

func (h *Handler) TimeStartWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(32 << 20)                     // FIX: r.ParseForm() parst kein multipart/form-data (FormData+fetch)
	if err := h.constructionGuardForm(r); err != nil { // Anlage im Bau (Projektmodus)
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	u := getUser(r)
	in := &timetracking.CreateEntryInput{
		RefType:     timetracking.RefType(r.FormValue("ref_type")),
		RefID:       r.FormValue("ref_id"),
		Description: r.FormValue("description"),
	}
	if infraID := r.FormValue("infrastructure_id"); infraID != "" {
		in.InfrastructureID = &infraID
	}
	if !h.timeTargetInput(w, r, in) {
		return
	}
	// Start: beendet die anderen laufenden Zeiten der Person; dieselbe Zeit läuft schon → nichts geschrieben
	e, res, err := h.time.StartWith(r.Context(), in, u.ID, timeOptsFromForm(r, u.ID))
	if err != nil { // archivierter Vorgang 423 (archive_guard.go), Ablehnung 409 mit dem Satz
		code, msg := h.timeFail(r, err)
		http.Error(w, msg, code)
		return
	}
	// Die Buchung ist festgeschrieben: ab hier nie 500. Läuft dieselbe Zeit schon, setzt eine mitgegebene
	// Tätigkeit sie nach (ohne Tätigkeit bleibt die bisherige).
	setNoticeHead(w, joinNotes(h.timeNoteFor(r, &res), h.timeAfterStart(r, e, in, res.Running)))
	w.WriteHeader(http.StatusNoContent)
}

// timeTargetInput liest und prüft Ziel und Bezug einer Buchung aus dem Formular (Start und manuell). Bei Ablehnung
// ist die Antwort schon geschrieben (false).
func (h *Handler) timeTargetInput(w http.ResponseWriter, r *http.Request, in *timetracking.CreateEntryInput) bool {
	if ref := r.FormValue("ref_id"); ref != "" { // Vorgang an einer Anlage im Bau: nur Beteiligte
		if u := getUser(r); h.recordLocked(r.Context(), u.ID, string(u.Role), refAlias(r.FormValue("ref_type")), ref) {
			gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
			return false
		}
	}
	if a := r.FormValue("activity_id"); a != "" && !h.activityExists(r.Context(), a) {
		http.Error(w, "Tätigkeit nicht gefunden", http.StatusBadRequest)
		return false
	}
	if k := r.FormValue("target_kind"); k != "" { // Zeit ohne Vorgang: Anlage, IT-Asset, Sonstiges
		in.TargetKind = k
		if a := r.FormValue("it_asset_id"); a != "" {
			in.ITAssetID = &a
		}
		u := getUser(r)
		if code, msg := h.ResolveTimeTarget(r, u.ID, string(u.Role), in); code != 0 {
			http.Error(w, msg, code)
			return false
		}
		return true
	}
	if in.RefType == "" || in.RefID == "" {
		http.Error(w, "Typ und Bezug fehlen", http.StatusBadRequest)
		return false
	}
	// Vorgang (Störung, Ticket, Aufgabe, Wartung) nur, wenn die Person ihn sehen darf (time_refs.go)
	if !h.timeRefInput(w, r, in) {
		return false
	}
	if in.Description == "" {
		in.Description = timeRefLabel(in.RefType)
	}
	return true
}

// setTimeActivityAfter setzt die Tätigkeit nach dem Festschreiben (Tests stellen hier einen Fehler nach).
var setTimeActivityAfter = func(h *Handler, ctx context.Context, id, activityID string) error {
	return h.setTimeActivity(ctx, id, activityID)
}

// timeAfterStart setzt die Tätigkeit der Buchung. Bei Zielen ohne Vorgang auch ohne Tätigkeit: die Kostenstelle
// kommt dann von der Anlage. Bei einer schon laufenden Zeit nur mit mitgegebener Tätigkeit. Die Buchung ist da schon
// festgeschrieben: Scheitert das Setzen, kommt kein Fehler, sondern ein Hinweis (der Fehler steht im Protokoll).
func (h *Handler) timeAfterStart(r *http.Request, e *timetracking.TimeEntry, in *timetracking.CreateEntryInput, running bool) string {
	a := r.FormValue("activity_id")
	if e == nil || (a == "" && (in.TargetKind == "" || running)) {
		return ""
	}
	if err := setTimeActivityAfter(h, r.Context(), e.ID, a); err != nil {
		componentLog("zeit").Error().Err(err).Str("eintrag", e.ID).Msg("Tätigkeit nach dem Buchen nicht gespeichert")
		return tr(h.requestLang(r), "Tätigkeit nicht gespeichert – die Zeit ist gebucht, bitte die Tätigkeit in der Buchung nachtragen.")
	}
	return ""
}

// joinNotes hängt Hinweise mit Leerzeichen aneinander (leere fallen weg).
func joinNotes(notes ...string) string {
	out := make([]string, 0, len(notes))
	for _, n := range notes {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

func (h *Handler) TimeManualWeb(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(32 << 20)                     // FIX: r.ParseForm() parst kein multipart/form-data (FormData+fetch)
	if err := h.constructionGuardForm(r); err != nil { // Anlage im Bau (Projektmodus)
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	u := getUser(r)
	startedAt, err := parseDateTimeLocal(r.FormValue("started_at"))
	if err != nil || startedAt.IsZero() {
		http.Error(w, "Startzeit ist ungültig", http.StatusBadRequest)
		return
	}
	endedAt, err := parseDateTimeLocal(r.FormValue("ended_at"))
	if err == nil && !endedAt.IsZero() && endedAt.Before(startedAt) {
		// derselbe Satz und Status wie die Schnittstelle (eine Quelle: timecheck)
		if verr := timecheck.Validate(startedAt, &endedAt); verr != nil {
			code, msg := h.timeFail(r, verr)
			http.Error(w, msg, code)
			return
		}
	}
	if err != nil || endedAt.IsZero() || !endedAt.After(startedAt) {
		http.Error(w, "Endzeit ist ungültig", http.StatusBadRequest)
		return
	}
	in := &timetracking.CreateEntryInput{
		RefType:     timetracking.RefType(r.FormValue("ref_type")),
		RefID:       r.FormValue("ref_id"),
		Description: r.FormValue("description"),
		StartedAt:   startedAt,
		EndedAt:     &endedAt,
	}
	if infraID := r.FormValue("infrastructure_id"); infraID != "" {
		in.InfrastructureID = &infraID
	}
	if h.ownTimeLocked(r, timeEntryCur{UserID: u.ID}, startedAt) {
		http.Error(w, msgOwnTimeMonth, http.StatusForbidden)
		return
	}
	if !h.timeTargetInput(w, r, in) {
		return
	}
	// mit Ende: nur anlegen; Überschneidung, Zukunft → 409 mit dem Satz
	e, res, err := h.time.StartWith(r.Context(), in, u.ID, timeOptsFromForm(r, u.ID))
	if err != nil { // archivierter Vorgang 423 (archive_guard.go)
		code, msg := h.timeFail(r, err)
		http.Error(w, msg, code)
		return
	}
	// festgeschrieben: ab hier nie 500 (Tätigkeit nicht gespeichert → Hinweis)
	setNoticeHead(w, joinNotes(h.timeNoteFor(r, &res), h.timeAfterStart(r, e, in, false)))
	if e != nil { // Kennung der neuen Buchung für „Rückgängig“ im Fenster (Status bleibt 204)
		w.Header().Set("X-PDH-Time-Id", e.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) TimeDeleteWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	entryID := chi.URLParam(r, "id")
	if h.db == nil { // ohne Datenbank (nur Tests): bisheriger Weg
		isAdmin := h.hasPerm(r, "timetracking.view_all")
		if err := h.time.Delete(r.Context(), entryID, u.ID, isAdmin); err != nil {
			code, msg := h.timeFail(r, err)
			http.Error(w, msg, code)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !isUUIDString(entryID) {
		http.Error(w, errTimeEntryHidden, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	cur, err := readTimeEntryCur(ctx, h.db, entryID, false)
	if err != nil {
		http.Error(w, errTimeEntryHidden, http.StatusNotFound)
		return
	}
	// fremde Buchung an einer Anlage im Bau: wie unbekannt – vor der Archivprüfung, deren Antwort
	// sonst verriete, dass es den Vorgang gibt
	if cur.UserID != u.ID && h.timeEntryLocked(r, cur) {
		http.Error(w, errTimeEntryHidden, http.StatusNotFound)
		return
	}
	// Vorgang archiviert: nur mit „Zeiten aller sehen“ in der Abteilung und Grund (Festlegung 8)
	archived, reason, code, msg := h.timeArchivedCheck(r, cur)
	if code != 0 {
		http.Error(w, msg, code)
		return
	}
	// Fremde Buchung löschen: wie beim Ändern nur mit „Zeiten aller sehen“ in der
	// Abteilung der Buchung (mayEditOtherTime). Gleiche Antwort wie „nicht gefunden“.
	// Die hier geprüfte Abteilungsmenge geht unverändert in das DELETE (needDept), damit ein
	// Abteilungswechsel zwischen Prüfung und Löschen nicht durchrutscht.
	checkDepts, needDept := "", false
	if cur.UserID != u.ID {
		var ok bool
		if checkDepts, needDept, ok = h.timeDeleteScope(r, cur); !ok {
			http.Error(w, errTimeEntryHidden, http.StatusNotFound)
			return
		}
	} else {
		var started time.Time
		if err := h.db.QueryRow(ctx, `SELECT started_at FROM time_entries WHERE id = $1::uuid`, entryID).Scan(&started); err != nil {
			http.Error(w, errTimeEntryHidden, http.StatusNotFound)
			return
		}
		if h.ownTimeLocked(r, cur, started) {
			http.Error(w, msgOwnTimeMonth, http.StatusForbidden)
			return
		}
	}
	// Löschen über die Schreibstelle in einer Transaktion: Person sperren, geprüften Stand sperren, löschen;
	// bei einem archivierten Vorgang samt Verlaufseintrag.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		http.Error(w, "Löschen fehlgeschlagen.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var oldText string
	if archived {
		if err := timecheck.Lock(ctx, tx, cur.UserID); err != nil {
			http.Error(w, "Löschen fehlgeschlagen.", http.StatusInternalServerError)
			return
		}
		var st time.Time
		var en *time.Time
		if err := tx.QueryRow(ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid FOR UPDATE`, entryID).Scan(&st, &en); err != nil {
			http.Error(w, errTimeEntryHidden, http.StatusNotFound)
			return
		}
		oldText = timeEntryText(st, en)
	}
	gone, err := deleteTimeEntry(ctx, h.timeWriter(), tx, entryID, cur, checkDepts, needDept)
	if err != nil {
		code, msg := h.timeFail(r, err)
		if code == http.StatusInternalServerError {
			msg = "Löschen fehlgeschlagen."
		}
		http.Error(w, msg, code)
		return
	}
	if !gone {
		http.Error(w, errTimeEntryMoved, http.StatusConflict)
		return
	}
	if archived {
		if err := timeArchivedHistory(ctx, tx, cur, "gelöscht", oldText, "", reason, u.ID); err != nil {
			http.Error(w, "Löschen fehlgeschlagen.", http.StatusInternalServerError)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Löschen fehlgeschlagen.", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

const errTimeEntryMoved = "Eintrag wurde inzwischen geändert. Bitte neu laden."

// timeDeleteScope: Darf die Person die fremde Buchung cur löschen („Zeiten aller sehen“ in deren
// Abteilung)? need: Das Recht gilt nur in Abteilungen – dann gehen die geprüften Abteilungen (depts)
// mit in deleteTimeEntry.
func (h *Handler) timeDeleteScope(r *http.Request, cur timeEntryCur) (depts string, need, ok bool) {
	if u := getUser(r); u != nil && cur.UserID != u.ID && h.isSupervisorOf(r, cur.UserID) {
		return "", false, !h.timeEntryLocked(r, cur)
	}
	if !h.hasPerm(r, "timetracking.view_all") {
		return "", false, false
	}
	// fremde Buchung an einer Anlage im Bau (eigene Anlage oder die ihres Vorgangs): nur Mitglieder
	if u := getUser(r); u != nil && cur.UserID != u.ID && h.timeEntryLocked(r, cur) {
		return "", false, false
	}
	if h.rbac == nil { // nur Tests mit hasPermHook: keine Abteilungen
		return "", false, true
	}
	u := getUser(r)
	if all, _ := h.rbac.Scope(u.ID, string(u.Role), "timetracking.view_all"); all {
		return "", false, true
	}
	list, ok := h.timeEntryDepts(r.Context(), cur)
	if !ok || !h.hasPermIn(r, "timetracking.view_all", list) {
		return "", false, false
	}
	sort.Strings(list)
	return strings.Join(list, ","), true, true
}

// deleteTimeEntry löscht die Buchung über die Schreibstelle nur, wenn Person und Anlage (und bei need die
// Abteilungen) noch dem geprüften Stand entsprechen – sonst könnte eine inzwischen in eine fremde Abteilung
// verschobene Buchung gelöscht werden. Erst die Person sperren (timecheck.Lock), dann die Zeile im geprüften
// Stand FOR UPDATE, dann löschen. false = inzwischen geändert oder weg (nichts gelöscht).
func deleteTimeEntry(ctx context.Context, w *timecheck.Writer, tx pgx.Tx, id string, cur timeEntryCur, depts string, need bool) (bool, error) {
	if err := timecheck.Lock(ctx, tx, cur.UserID); err != nil {
		return false, err
	}
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM time_entries te WHERE te.id = $1::uuid AND te.user_id = $2::uuid
		AND COALESCE(te.infrastructure_id::text,'') = $3
		AND (NOT $4 OR COALESCE((SELECT string_agg(x.d, ',' ORDER BY x.d) FROM (
			SELECT idp.department_id::text AS d FROM infrastructure_department idp WHERE idp.infrastructure_id = te.infrastructure_id
			UNION SELECT u.department_id::text FROM users u WHERE u.id = te.user_id AND te.infrastructure_id IS NULL AND u.department_id IS NOT NULL) x), '') = $5)
		FOR UPDATE OF te`,
		id, cur.UserID, cur.InfraID, need, depts).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := w.Delete(ctx, tx, id, ""); err != nil {
		return false, err
	}
	return true, nil
}

func (h *Handler) TimeEditWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	isAdmin := h.hasPerm(r, "timetracking.view_all")
	r.ParseMultipartForm(32 << 20)
	if err := h.constructionGuardForm(r); err != nil { // Anlage im Bau (Projektmodus)
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	started, err := time.ParseInLocation("2006-01-02T15:04", r.FormValue("started_at"), time.Local)
	if err != nil {
		http.Error(w, "ungueltiges startdatum", http.StatusBadRequest)
		return
	}
	in := &timetracking.UpdateEntryInput{
		Description: r.FormValue("description"),
		StartedAt:   started,
	}
	if endedStr := r.FormValue("ended_at"); endedStr != "" {
		if ended, err := time.ParseInLocation("2006-01-02T15:04", endedStr, time.Local); err == nil {
			in.EndedAt = &ended
		}
	}
	w.Header().Set("Content-Type", "text/html")
	fail := func(code int, msg string) {
		w.WriteHeader(code) // sonst lädt das Formular neu und verschweigt den Fehler
		fmt.Fprintf(w, `<div style="color:var(--red);font-size:12px">%s</div>`, esc(msg))
	}
	entryID := chi.URLParam(r, "id")
	_, infraSent := r.Form["infrastructure_id"]
	_, activitySent := r.Form["activity_id"]
	if h.db == nil { // ohne Datenbank (nur Tests): nur Zeiten und Text
		if infraSent || activitySent {
			fail(http.StatusNotFound, errTimeEntryHidden)
			return
		}
		if err := h.time.Update(r.Context(), entryID, u.ID, isAdmin, in); err != nil {
			code, msg := h.timeFail(r, err)
			setErrHead(w, msg)
			fail(code, msg)
			return
		}
		fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px">Gespeichert</div>`)
		return
	}
	if !isUUIDString(entryID) {
		fail(http.StatusNotFound, errTimeEntryHidden)
		return
	}
	ctx := r.Context()
	// Erst ohne Sperre lesen und alle Prüfungen machen: Rechte und Anlage brauchen
	// eigene Abfragen über den Verbindungspool. Liefen sie in der offenen
	// Transaktion, hielte jede Anfrage eine Verbindung samt Zeilensperre und
	// wartete auf eine zweite – bei vielen gleichzeitigen Änderungen liefe der Pool leer.
	cur, err := readTimeEntryCur(ctx, h.db, entryID, false)
	if err != nil {
		fail(http.StatusNotFound, errTimeEntryHidden)
		return
	}
	own := cur.UserID == u.ID
	// fremde Buchung an einer Anlage im Bau: wie unbekannt – vor der Archivprüfung
	if !own && h.timeEntryLocked(r, cur) {
		fail(http.StatusNotFound, errTimeEntryHidden)
		return
	}
	// Vorgang archiviert: nur mit „Zeiten aller sehen“ in der Abteilung und Grund (Festlegung 8)
	archived, reason, code, msg := h.timeArchivedCheck(r, cur)
	if code != 0 {
		fail(code, msg)
		return
	}
	// Fremde Buchung: „Zeiten aller sehen“ muss in der Abteilung der Buchung gelten
	// (mayEditOtherTime). Gleiche Antwort wie „nicht gefunden“: verrät nichts über
	// fremde Einträge.
	if !own && !h.mayEditOtherTime(r, cur) {
		fail(http.StatusNotFound, errTimeEntryHidden)
		return
	}
	// Anlage/Kostenstelle der Buchung: nur, wenn das Formular sie mitschickt
	// (Verschieben im Zeitstrahl schickt sie nicht und lässt sie unverändert).
	var infra *timeInfraChange
	if infraSent {
		c, code, msg := h.prepareTimeInfra(r, cur, own, strings.TrimSpace(r.FormValue("infrastructure_id")))
		if code != 0 {
			fail(code, msg)
			return
		}
		infra = c
		in.Description = c.description(in.Description)
	}
	// Titel eines Vorgangs, den die Person nicht sieht: ohne Sicht bleibt der gespeicherte Text
	stored := &timetracking.TimeEntry{ID: entryID, UserID: cur.UserID, RefType: timetracking.RefType(cur.RefType),
		RefID: cur.RefID, TargetKind: &cur.Kind, Pending: cur.Pending, Gone: cur.Gone}
	if h.maskTimeEntries(r, []*timetracking.TimeEntry{stored})[entryID] {
		in.Description = ""
	}
	// Alles in einer Transaktion: Zeiten, Text, Anlage/Kostenstelle und Tätigkeit
	// werden zusammen gespeichert oder gar nicht. In der Transaktion laufen nur
	// Abfragen über tx. Die Zeile wird gesperrt neu gelesen; hat sie sich seit der
	// Prüfung geändert, wird nichts gespeichert.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(http.StatusInternalServerError, "Speichern nicht möglich.")
		return
	}
	defer tx.Rollback(ctx)
	if timeEditBeforeLock != nil {
		timeEditBeforeLock()
	}
	// Zeit 1: erst die Sperre der Person (wie jede Schreibstelle), dann die Zeile.
	if err := timecheck.Lock(ctx, tx, cur.UserID); err != nil {
		code, msg := h.timeFail(r, err)
		fail(code, msg)
		return
	}
	locked, err := readTimeEntryCur(ctx, tx, entryID, true)
	if err != nil {
		fail(http.StatusNotFound, errTimeEntryHidden)
		return
	}
	if locked != cur {
		fail(http.StatusConflict, "Eintrag wurde inzwischen geändert. Bitte neu laden.")
		return
	}
	// Das Formular kennt nur Minuten: dieselbe Minute heißt „unverändert“ (gespeicherte Sekunden bleiben).
	var oldStart time.Time
	var oldEnd *time.Time
	if err := tx.QueryRow(ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, entryID).Scan(&oldStart, &oldEnd); err != nil {
		code, msg := h.timeFail(r, err)
		fail(code, msg)
		return
	}
	in.StartedAt, in.EndedAt = keepSameMinute(in.StartedAt, in.EndedAt, oldStart, oldEnd)
	// ownTimeLocked fragt nur Rechte ab, wenn eine Zeit vor dem laufenden Monat liegt
	if h.ownTimeLocked(r, cur, oldStart, in.StartedAt) {
		setErrHead(w, msgOwnTimeMonth)
		fail(htmxRefusalOnly(r, nil, http.StatusForbidden), msgOwnTimeMonth)
		return
	}
	var desc *string
	if in.Description != "" { // leer = Text bleibt (wie bisher)
		desc = &in.Description
	}
	// Zeit 1 (7b): eine von der Person korrigierte Zeit wird bei einer Überschneidung in die längste freie Strecke
	// eingepasst; nur ohne freie Lücke kommt die Ablehnung (unter htmx 200 mit X-PDH-Error, ein echter Fehler bleibt 500)
	opts := timeOptsFromForm(r, u.ID)
	opts.Mode = timecheck.FitEdit
	res, err := h.timeWriter().Change(ctx, tx, entryID, "", timecheck.Change{StartedAt: in.StartedAt, EndedAt: in.EndedAt, Description: desc}, opts)
	if err != nil {
		code, msg := h.timeFail(r, err)
		setErrHead(w, msg)
		fail(htmxRefusalOnly(r, err, code), msg)
		return
	}
	if infra != nil {
		if err := timecheck.SetInfra(ctx, tx, entryID, infra.NewID); err != nil {
			code, msg := h.timeFail(r, err)
			if code == http.StatusInternalServerError {
				msg = "Anlage konnte nicht gespeichert werden."
			}
			fail(code, msg)
			return
		}
	}
	if activitySent {
		if err := timecheck.SetActivity(ctx, tx, entryID, r.FormValue("activity_id")); err != nil {
			code, msg := h.timeFail(r, err)
			if code == http.StatusInternalServerError {
				code, msg = http.StatusBadRequest, "Tätigkeit konnte nicht gespeichert werden."
			}
			fail(code, msg)
			return
		}
	}
	if archived {
		// gebuchte Zeiten (nach dem Einpassen), nicht die eingegebenen
		if err := timeArchivedHistory(ctx, tx, cur, "geändert", timeCurText(cur), timeEntryText(res.StartedAt, res.EndedAt), reason, u.ID); err != nil {
			fail(http.StatusInternalServerError, "Speichern nicht möglich.")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		fail(http.StatusInternalServerError, "Speichern nicht möglich.")
		return
	}
	// eingepasst: Hinweis mit der gebuchten Strecke für die Statusleiste, im Baustein kurz
	lang := h.requestLang(r)
	setNoticeHead(w, timeFitNote(lang, res))
	if res.Shortened {
		fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px">%s</div>`, esc(tr(lang, "Gespeichert – eingepasst: %s", timeSpanText(lang, res.StartedAt, res.EndedAt))))
		return
	}
	fmt.Fprintf(w, `<div style="color:var(--green);font-size:12px">Gespeichert</div>`)
}

// errTimeEntryHidden: Antwort für nicht vorhandene und fremde Zeitbuchungen – beide gleich.
const errTimeEntryHidden = "Eintrag nicht gefunden oder keine Berechtigung."

// timeEditBeforeLock: nur für Tests – läuft in TimeEditWeb zwischen der Prüfung und
// dem gesperrten Neulesen (dort ändert ein Test die Buchung „gleichzeitig“).
var timeEditBeforeLock func()

// timeEntryCur: gespeicherter Stand einer Zeitbuchung (gesperrt gelesen in TimeEditWeb).
// Enthält alle Felder, die das Formular ändert: Weicht der gesperrt gelesene Stand
// davon ab, hat jemand anderes die Buchung inzwischen geändert und es wird nichts
// gespeichert (sonst ginge dessen Änderung verloren). Zeiten als Text, damit der
// Vergleich nicht an der Zeitzone des gelesenen Werts hängt.
type timeEntryCur struct {
	UserID, Kind, InfraID, Desc string
	Started, Ended, Duration    string
	ActivityID                  string
	RefType, RefID              string // Vorgang der Buchung ("" = Ziel ohne Vorgang)
	GoneInfraID, Gone           string // gelöschter Vorgang: seine Anlage und der Name des IT-Assets (time_entries.gone_*)
	Pending                     bool
}

// readTimeEntryCur liest den gespeicherten Stand einer Zeitbuchung; mit lock als
// FOR UPDATE innerhalb einer Transaktion.
func readTimeEntryCur(ctx context.Context, q rowQuerier, entryID string, lock bool) (timeEntryCur, error) {
	sql := `SELECT user_id::text, COALESCE(target_kind,''), COALESCE(infrastructure_id::text,''), COALESCE(description,''),
		started_at::text, COALESCE(ended_at::text,''), COALESCE(duration_min::text,''), COALESCE(activity_id::text,''),
		COALESCE(ref_type::text,''), COALESCE(ref_id::text,''), pending, COALESCE(gone_infrastructure_id::text,''), COALESCE(gone_label,'')
		FROM time_entries WHERE id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE`
	}
	var cur timeEntryCur
	err := q.QueryRow(ctx, sql, entryID).Scan(&cur.UserID, &cur.Kind, &cur.InfraID, &cur.Desc,
		&cur.Started, &cur.Ended, &cur.Duration, &cur.ActivityID, &cur.RefType, &cur.RefID, &cur.Pending, &cur.GoneInfraID, &cur.Gone)
	return cur, err
}

// timeArchivedCheck: Zeitbuchung an einem archivierten Vorgang (Festlegung 8)? Dann darf
// sie nur ändern oder löschen, wer fremde Zeiten in der Abteilung der Buchung bearbeiten
// darf (mayEditOtherTime – auch bei eigenen Buchungen), und nur mit Grund (Pflicht,
// höchstens 1000 Zeichen). archived = false: es gelten die üblichen Regeln. code != 0:
// abgelehnt mit msg. Ein nicht lesbarer Archivstand gilt als archiviert.
func (h *Handler) timeArchivedCheck(r *http.Request, cur timeEntryCur) (archived bool, reason string, code int, msg string) {
	if cur.Kind != "" || cur.RefID == "" || !h.recordArchived(r.Context(), cur.RefType, cur.RefID) {
		return false, "", 0, ""
	}
	lang := h.requestLang(r)
	if !h.mayEditOtherTime(r, cur) {
		return true, "", http.StatusLocked, tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.") + " " +
			tr(lang, "Zeitbuchungen archivierter Vorgänge ändert nur, wer fremde Zeiten bearbeiten darf.")
	}
	reason = strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		return true, "", http.StatusBadRequest, tr(lang, "Bitte einen Grund angeben – der Vorgang ist archiviert.")
	}
	if utf8.RuneCountInString(reason) > 1000 {
		return true, "", http.StatusBadRequest, tr(lang, "Der Grund darf höchstens 1000 Zeichen lang sein.")
	}
	return true, reason, 0, ""
}

// timeEntryText: Zeitraum einer Buchung für den Verlauf („02.12.2026 08:00–09:30“).
func timeEntryText(start time.Time, end *time.Time) string {
	s := start.In(workLocation).Format("02.01.2006 15:04")
	if end != nil {
		s += "–" + end.In(workLocation).Format("15:04")
	}
	return s
}

// timeCurText: Zeitraum aus dem gelesenen Stand (Text aus Postgres); sonst der Text selbst.
func timeCurText(cur timeEntryCur) string {
	parse := func(v string) (time.Time, bool) {
		for _, l := range []string{"2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999-07:00"} {
			if t, err := time.Parse(l, v); err == nil {
				return t, true
			}
		}
		return time.Time{}, false
	}
	st, ok := parse(cur.Started)
	if !ok {
		return strings.TrimSpace(cur.Started + " – " + cur.Ended)
	}
	var en *time.Time
	if e, ok := parse(cur.Ended); ok {
		en = &e
	}
	return timeEntryText(st, en)
}

// timeArchivedHistory: Verlaufseintrag am archivierten Vorgang („Zeitbuchung geändert: <Grund>“).
func timeArchivedHistory(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, cur timeEntryCur, verb, oldV, newV, reason, by string) error {
	_, err := q.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ($1, $2::uuid, 'time', 'time_entry', $3, $4, $5, $6)`,
		historyRef(cur.RefType), cur.RefID, oldV, newV, "Zeitbuchung "+verb+": "+reason, nullID(by))
	return err
}

// timeEntryDepts: Abteilung(en) einer Zeitbuchung – über ihre Anlage
// (infrastructure_department); ohne Anlage die Abteilung der buchenden Person.
// Leer = keiner Abteilung zugeordnet, dann gilt ein abteilungsbegrenztes Recht
// wie überall (wie recordDepartments). ok = false: Abteilung nicht lesbar.
func (h *Handler) timeEntryDepts(ctx context.Context, cur timeEntryCur) (depts []string, ok bool) {
	if h.db == nil {
		return nil, true
	}
	if cur.InfraID != "" {
		// Eigene Abfrage statt recordDepartments: ein Datenbankfehler darf nicht als
		// „keine Abteilung“ (= keine Einschränkung) gelten.
		rows, err := h.db.Query(ctx, `SELECT department_id::text FROM infrastructure_department WHERE infrastructure_id = $1::uuid`, cur.InfraID)
		if err != nil {
			return nil, false
		}
		defer rows.Close()
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				return nil, false
			}
			depts = append(depts, d)
		}
		return depts, rows.Err() == nil
	}
	var d string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(department_id::text,'') FROM users WHERE id = $1::uuid`, cur.UserID).Scan(&d); err != nil {
		return nil, false
	}
	if d == "" {
		return nil, true
	}
	return []string{d}, true
}

// mayEditOtherTime: darf die Person die Zeitbuchung eines anderen ändern? Dafür muss
// „Zeiten aller sehen“ (timetracking.view_all) in der Abteilung der Buchung gelten
// (timeEntryDepts). Wer das Recht überall hat, darf wie bisher jede Buchung ändern.
func (h *Handler) mayEditOtherTime(r *http.Request, cur timeEntryCur) bool {
	// Vorgesetzte: alle Zeiten ihrer Mitarbeitenden (außer an gesperrten Anlagen im Bau)
	if u := getUser(r); u != nil && cur.UserID != u.ID && h.isSupervisorOf(r, cur.UserID) {
		return !h.timeEntryLocked(r, cur)
	}
	if !h.hasPerm(r, "timetracking.view_all") {
		return false
	}
	// fremde Buchung an einer Anlage im Bau (eigene Anlage oder die ihres Vorgangs): nur Mitglieder
	if u := getUser(r); u != nil && cur.UserID != u.ID && h.timeEntryLocked(r, cur) {
		return false
	}
	if h.rbac == nil { // nur Tests mit hasPermHook: keine Abteilungen
		return true
	}
	depts, ok := h.timeEntryDepts(r.Context(), cur)
	if !ok { // Abteilung unbekannt: nur wer das Recht überall hat
		u := getUser(r)
		all, _ := h.rbac.Scope(u.ID, string(u.Role), "timetracking.view_all")
		return all
	}
	return h.hasPermIn(r, "timetracking.view_all", depts)
}

// timeInfraChange: geprüfte Änderung der Anlage/Kostenstelle einer Zeitbuchung.
type timeInfraChange struct {
	Kind    string // target_kind der Buchung (plant, other oder leer = Vorgang)
	OldID   string
	NewID   string
	OldPath string
	NewPath string
	OldDesc string
}

// description passt bei einer Buchung auf eine Anlage den Anfang „Anlage: <Pfad>“
// der Beschreibung an die neue Anlage an; der Zusatztext dahinter bleibt.
func (c *timeInfraChange) description(cur string) string {
	if c.Kind != timetracking.TargetPlant || c.OldID == c.NewID || c.OldPath == "" {
		return cur
	}
	if cur == "" {
		cur = c.OldDesc
	}
	if pre := zeitDescription(timetracking.TargetPlant, c.OldPath, ""); strings.HasPrefix(cur, pre) {
		return zeitDescription(timetracking.TargetPlant, c.NewPath, "") + cur[len(pre):]
	}
	return cur
}

// mayBookTimeInfra: darf die Person eine Zeitbuchung auf diese Anlage legen?
// Mit „Zeiten aller sehen“ muss das Recht auch in der Abteilung der neuen Anlage
// gelten – sonst ließe sich eine Buchung samt Kostenstelle in eine fremde
// Abteilung schieben. Wer die eigene Buchung ändert, darf jede Anlage wählen, die
// er sehen darf (infrastructure.view samt Abteilung).
func (h *Handler) mayBookTimeInfra(r *http.Request, own bool, infraID string) bool {
	if h.assetGuardFor(r, "timetracking.view_all")(infraID) {
		return true
	}
	return own && h.assetGuardFor(r, "infrastructure.view")(infraID)
}

// prepareTimeInfra prüft die neue Anlage einer Zeitbuchung, bevor etwas gespeichert
// wird. Aufruf erst nach der Prüfung, dass die Person den Eintrag ändern darf. Bei
// IT-Assets kommt die Anlage vom Asset und ist hier nicht änderbar; eine Buchung auf
// eine Anlage braucht eine Anlage; eine neue Anlage muss die Person buchen dürfen
// (mayBookTimeInfra). Bleibt die Anlage gleich, wird nichts geprüft – niemand wird
// beim Ändern von Zeit oder Text ausgesperrt. Rückgabe: Status ungleich 0 bei Ablehnung.
func (h *Handler) prepareTimeInfra(r *http.Request, cur timeEntryCur, own bool, infraID string) (*timeInfraChange, int, string) {
	ctx := r.Context()
	c := &timeInfraChange{Kind: cur.Kind, OldID: cur.InfraID, NewID: infraID, OldDesc: cur.Desc}
	switch {
	case c.Kind == timetracking.TargetITAsset:
		if infraID != c.OldID {
			return nil, http.StatusBadRequest, "Bei einem IT-Asset kommt die Anlage vom Asset."
		}
	case c.Kind == timetracking.TargetPlant && infraID == "":
		return nil, http.StatusBadRequest, "Bitte eine Anlage wählen."
	}
	if infraID != "" && infraID != c.OldID {
		if !h.infraExists(ctx, infraID) {
			return nil, http.StatusBadRequest, "Die gewählte Anlage oder Kostenstelle wurde nicht gefunden."
		}
		if !h.mayBookTimeInfra(r, own || h.isSupervisorOf(r, cur.UserID), infraID) {
			return nil, http.StatusForbidden, "Keine Berechtigung für diese Anlage."
		}
	}
	if c.Kind == timetracking.TargetPlant && infraID != c.OldID {
		c.OldPath, c.NewPath = h.infraPath(ctx, c.OldID), h.infraPath(ctx, infraID)
	}
	return c, 0, ""
}

func (h *Handler) ChecklistsPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, "maintenance.view") { // wie GET /api/v1/checklists (dept_scope.go)
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	type checklistView struct {
		ID          string
		Name        string
		Description string
		Category    string
	}
	data := struct {
		BaseData
		Total      int
		CanEdit    bool // anlegen: dasselbe Recht wie POST /api/v1/checklists (perm_gate.go)
		Checklists []checklistView
	}{BaseData: h.baseData(r, "checklists", "Checklisten-Vorlagen", "Feldtypen"), CanEdit: h.hasPerm(r, "maintenance.edit")}
	if h.checks != nil {
		if list, err := h.checks.List(r.Context(), r.URL.Query().Get("category")); err == nil {
			data.Total = len(list)
			for _, c := range list {
				data.Checklists = append(data.Checklists, checklistView{
					ID: c.ID, Name: c.Name, Description: c.Description, Category: c.Category,
				})
			}
		}
	}
	h.render(w, "checklist_builder", data)
}

func (h *Handler) ITPage(w http.ResponseWriter, r *http.Request) {
	if !h.canViewITPage(r) {
		http.Error(w, "Keine Berechtigung für IT-Assets.", http.StatusForbidden)
		return
	}
	data := ITPageData{
		BaseData: h.baseData(r, "it", "IT-Infrastruktur", "Übersicht"),
		Filter:   r.URL.Query().Get("type"), Stats: map[string]int{},
		NetFilter: r.URL.Query().Get("net"),
		Gone:      r.URL.Query().Get("fehlt") == "1", CanLog: h.itDelMay(r),
	}
	cats, catByKey := h.itCategories(r.Context())
	statusLabels := map[string]string{"active": "Aktiv", "inactive": "Inaktiv", "maintenance": "Wartung", "retired": "Außer Dienst"}
	statusClasses := map[string]string{"active": "b-green", "inactive": "b-gray", "maintenance": "b-amber", "retired": "b-red"}
	visible := h.itVisibleIDs(r) // einmal je Anfrage: Recht samt Abteilung, Abteilungssperre, Beteiligte (it_perm.go)
	all, err := h.it.List(r.Context(), "", "")
	if err == nil {
		data.Stats = itStatsOf(all, visible) // Kennzahlen nur über die sichtbaren Assets
		perType := map[string]int{}
		for _, a := range all {
			if visible == nil || visible[a.ID] {
				perType[string(a.Type)]++
			}
		}
		for i := range cats {
			cats[i].Assets = perType[cats[i].Key] // Filterknöpfe nur für Kategorien mit sichtbaren Assets
		}
	}
	data.Types, data.Filters = itTypeOptions(cats, ""), itFilterOptions(cats)
	if data.Filter != "" {
		data.FilterLabel, _ = itCategoryLabelIcon(catByKey, data.Filter)
	}
	infraLabel := h.constructionLabeler(r) // Anlage im Bau: nur „Pfad bis zum obersten Knoten – Im Bau“
	for _, a := range itFiltered(all, visible, data.Filter, data.NetFilter) {
		label, class := itNetStateBadge(a.NetState)
		typeLabel, typeIcon := itCategoryLabelIcon(catByKey, string(a.Type))
		data.Assets = append(data.Assets, ITAssetView{
			NetSource: a.NetSource != "", NetDetached: a.NetDetached, NetStateLabel: label, NetStateClass: class, FirmwareUpdate: a.FirmwareUpdate,
			ID: a.ID, Name: a.Name,
			TypeLabel: typeLabel, TypeIcon: typeIcon,
			StatusLabel: statusLabels[string(a.Status)], StatusClass: statusClasses[string(a.Status)],
			IPAddress: a.IPAddress, Hostname: a.Hostname,
			Manufacturer: a.Manufacturer, Model: a.Model, SerialNo: a.SerialNo, Location: a.Location,
			InfraName: itInfraLabel(infraLabel, a), Notes: a.Notes,
		})
	}
	data.NetCandidates = h.itNetOpenCandidates(r.Context())
	// Formular „Neues Asset“ im neuen Rahmen nur mit Recht (it.gohtml)
	_, anywhere := h.workPermFuncs(r, nil)
	data.CanNewAsset = anywhere("it.edit")
	data.CanDelete = data.NewFrame && anywhere(itNetPermAdmin)
	h.attachITFrame(r, &data.BaseData, itFrameIn{all: all, visible: visible, cats: cats, netOpen: data.NetCandidates}) // nur neuer Rahmen (it_tree.go)
	h.render(w, "it", data)
}

func (h *Handler) ITCreate(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	u := getUser(r)
	if !h.mayEditITIn(r, strings.TrimSpace(r.FormValue("infrastructure_id"))) { // ohne Anlage nur mit it.edit überall
		http.Error(w, "Keine Berechtigung: Für die Abteilung dieser Anlage fehlt das Recht „"+h.permLabel(r, "it.edit")+"“.", http.StatusForbidden)
		return
	}
	in := &it.CreateAssetInput{
		Name: r.FormValue("name"), Type: it.AssetType(r.FormValue("type")),
		Hostname: r.FormValue("hostname"), IPAddress: r.FormValue("ip_address"),
		Manufacturer: formManufacturer(r), ManufacturerID: optionalID(r.FormValue("manufacturer_id")), Model: r.FormValue("model"),
		SerialNo: r.FormValue("serial_no"), Location: r.FormValue("location"),
		OS: r.FormValue("os"), InfrastructureID: optionalID(r.FormValue("infrastructure_id")), Notes: r.FormValue("notes"),
	}
	w.Header().Set("Content-Type", "text/html")
	newFrame := h.newFrameFor(r)
	fail := func(msg string) { // neuer Rahmen: Meldung in der Statusleiste, das Formular bleibt ausgefüllt
		if newFrame {
			setErrHead(w, msg)
			w.Header().Set("HX-Reswap", "none")
			return
		}
		fmt.Fprintf(w, "<tr><td>Fehler: %s</td></tr>", esc(msg))
	}
	ip, err := itIPInput(in.IPAddress, "")
	if need := response.Need("name", in.Name, "Bitte einen Namen angeben"); need != nil {
		err = need
	}
	if err != nil {
		if newFrame {
			w.Header().Set("X-PDH-Field", errField(err))
		}
		fail(trErr(h.requestLang(r), err))
		return
	}
	in.IPAddress = ip
	_, catByKey := h.itCategories(r.Context())
	if !itCategoryUsable(catByKey, string(in.Type), "") {
		fail("Bitte eine gültige Kategorie wählen.")
		return
	}
	a, err := h.it.Create(r.Context(), in, u.ID)
	if err != nil {
		if errors.Is(err, it.ErrCategoryInvalid) {
			fail("Bitte eine gültige Kategorie wählen.")
			return
		}
		fail(trErr(h.requestLang(r), itIPErr(err)))
		return
	}
	if newFrame { // zum neuen Gerät: dort steht es auch im Baum, und ein zweiter Klick legt nichts doppelt an
		w.Header().Set("HX-Redirect", "/it/"+a.ID)
		return
	}
	label, icon := itCategoryLabelIcon(catByKey, string(a.Type))
	fmt.Fprintf(w, "<tr><td><b>%s</b><div style=\"font-size:11px;color:var(--muted)\">%s</div><div style=\"font-size:11px;color:var(--muted)\">%s</div></td><td><i class=\"ti %s\"></i> %s</td><td>%s</td><td>%s</td><td><span class=\"badge b-green\">Aktiv</span></td></tr>",
		esc(a.Name), esc(a.InfraName), esc(a.Notes), esc(icon), esc(label), esc(a.IPAddress), esc(a.Location))
}

func (h *Handler) ITStatusWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseForm()
	status := it.AssetStatus(r.FormValue("status"))
	err := error(&response.FieldError{Field: "status", Text: "Bitte einen gültigen Status wählen"})
	if status.Valid() {
		err = h.it.UpdateStatus(r.Context(), id, status)
	}
	if err != nil {
		h.refuseForm(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	statusClasses := map[string]string{"active": "b-green", "inactive": "b-gray", "maintenance": "b-amber", "retired": "b-red"}
	statusLabels := map[string]string{"active": "Aktiv", "inactive": "Inaktiv", "maintenance": "Wartung", "retired": "Außer Dienst"}
	fmt.Fprintf(w, `<span class="badge %s">%s</span>`, statusClasses[string(status)], statusLabels[string(status)])
}

func itAssetDetailView(a *it.Asset, cats map[string]it.Category) ITAssetDetailView {
	typeLabel, typeIcon := itCategoryLabelIcon(cats, string(a.Type))
	statusLabels := map[string]string{"active": "Aktiv", "inactive": "Inaktiv", "maintenance": "Wartung", "retired": "Außer Dienst"}
	statusClasses := map[string]string{"active": "b-green", "inactive": "b-gray", "maintenance": "b-amber", "retired": "b-red"}
	v := ITAssetDetailView{
		ID: a.ID, Name: a.Name, Type: string(a.Type),
		TypeLabel: typeLabel, TypeIcon: typeIcon,
		Status: string(a.Status), StatusLabel: statusLabels[string(a.Status)], StatusClass: statusClasses[string(a.Status)],
		Hostname: a.Hostname, IPAddress: a.IPAddress, MACAddress: a.MACAddress,
		Manufacturer: a.Manufacturer, ManufacturerName: a.ManufacturerName, Model: a.Model, SerialNo: a.SerialNo,
		Location: a.Location, OS: a.OS,
		AssigneeName: a.AssigneeName, InfraName: a.InfraName,
		Notes: a.Notes, CreatedAgo: timeAgo(a.CreatedAt), Assigned: a.Assignees,
	}
	if len(a.Assignees) > 1 {
		v.AssigneeName = assigneeNames(a.Assignees)
	}
	if a.PurchasedAt != nil {
		v.PurchasedAt = *a.PurchasedAt
	}
	if a.WarrantyUntil != nil {
		v.WarrantyUntil = *a.WarrantyUntil
	}
	if a.AssignedTo != nil {
		v.AssignedID = *a.AssignedTo
	}
	v.ResponsibleName = a.ResponsibleName
	if a.ResponsibleTo != nil {
		v.ResponsibleID = *a.ResponsibleTo
	}
	if a.InfrastructureID != nil {
		v.InfrastructureID = *a.InfrastructureID
	}
	if a.ManufacturerID != nil {
		v.ManufacturerID = *a.ManufacturerID
	}
	return v
}

// ITDetail zeigt die Detailseite eines IT-Assets. Die Route dafuer fehlte
// bisher komplett - jeder Klick auf ein Asset in der Liste fuehrte zu
// einem 404, weil nur "/it" (Liste) und "/it/{id}/status-web" existierten.
func (h *Handler) ITDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")

	var a *it.Asset
	err := error(pgx.ErrNoRows) // eine Kennung, die keine ist, gibt es nicht
	if isUUIDString(id) {
		a, err = h.it.GetByID(ctx, id)
	}
	if errors.Is(err, pgx.ErrNoRows) { // alter Verweis: die Liste sagt, warum das Gerät nicht aufgeht
		http.Redirect(w, r, "/it?fehlt=1", http.StatusFound)
		return
	}
	if err != nil {
		componentLog("it").Error().Err(err).Str("id", id).Msg("it-asset laden")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if !h.canViewITRec(r, id) {
		http.Error(w, "Keine Berechtigung für dieses IT-Asset.", http.StatusForbidden)
		return
	}

	cats, catByKey := h.itCategories(ctx)
	data := ITDetailData{
		BaseData: h.baseData(r, "it", a.Name, "IT-Infrastruktur"),
		Users:    h.userOptions(ctx),
		Asset:    itAssetDetailView(a, catByKey),
		Types:    itTypeOptions(cats, string(a.Type)),
		Notice:   itNetDetailNotices[r.URL.Query().Get("n")], Err: itNetDetailErrors[r.URL.Query().Get("e")],
	}
	data.Mark = h.itDelMarkOf(ctx, data.Lang, id)
	// Anlage im Bau: Anzeige und Auswahl nur „… – Im Bau“, die gespeicherte Kennung bleibt Wert der
	// Auswahl (Festlegung 15: Speichern ohne Anlagenwechsel geht über constructionKeep)
	if data.NewFrame {
		data.Users = h.assigneeOptions(ctx)
	}
	data.Asset.InfraName, _ = h.constructionInfraLabel(r, data.Asset.InfrastructureID, data.Asset.InfraName)
	data.Supplier = h.itSupplierLink(ctx, id)
	if data.Supplier != nil {
		data.SupplierID = data.Supplier.ID
	}
	if a.NetSource != "" {
		if a.NetDetached {
			data.NetDetached = true
		} else {
			data.Net = h.itNetDetail(ctx, a, catByKey)
		}
		data.CanNetEdit = h.itNetCan(r, "it.edit", a.ID)
	}
	data.Editing = data.NewFrame && r.URL.Query().Get("edit") == "1" && h.itNetCan(r, "it.edit", a.ID)
	if data.NewFrame { // Baum und Menüband (it_tree.go): dieselbe Sicht wie die Liste
		in := itFrameIn{cats: cats, asset: a, marked: data.Mark != nil, netOpen: h.itNetOpenCandidates(ctx)} // Zahl an „Netz-Abgleich“ wie auf der Liste
		if areaTreeWanted(r, &data.BaseData) {
			in.visible = h.itVisibleIDs(r)
			in.all, _ = h.it.List(ctx, "", "")
		}
		h.attachITFrame(r, &data.BaseData, in)
		data.CanMessages = h.mayDeviceLog(r, a.ID)
		if r.URL.Query().Get("tab") == "meldungen" {
			if !data.CanMessages {
				http.Error(w, "Keine Berechtigung für die Meldungen dieses Geräts.", http.StatusForbidden)
				return
			}
			data.Editing = false
			data.Messages = h.deviceMessagesFor(r, a.ID, a.IPAddress)
		}
	}
	h.render(w, "it_detail", data)
}

// ITEditWeb speichert die auf der Detailseite bearbeitbaren Felder. POST
// statt PUT, weil Cloudflare/Nginx PUT-Requests blockiert (siehe andere
// "-web" Endpunkte in dieser Datei).
func (h *Handler) ITEditWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	r.ParseForm()

	in := &it.UpdateDetailsInput{
		Name: r.FormValue("name"), Type: it.AssetType(r.FormValue("type")),
		Hostname: r.FormValue("hostname"), IPAddress: r.FormValue("ip_address"),
		MACAddress:     r.FormValue("mac_address"),
		Manufacturer:   formManufacturer(r),
		ManufacturerID: optionalID(r.FormValue("manufacturer_id")),
		Model:          r.FormValue("model"),
		SerialNo:       r.FormValue("serial_no"), Location: r.FormValue("location"),
		OS:               r.FormValue("os"),
		PurchasedAt:      optionalID(r.FormValue("purchased_at")),
		WarrantyUntil:    optionalID(r.FormValue("warranty_until")),
		AssignedTo:       optionalID(r.FormValue("assigned_to")),
		ResponsibleTo:    optionalID(r.FormValue("responsible_to")),
		InfrastructureID: optionalID(r.FormValue("infrastructure_id")),
		Notes:            r.FormValue("notes"),
		UserID:           getUser(r).ID,
	}
	if r.Form.Get("assignees_sent") != "" { // Auswahl mehrerer Zuständiger (neuer Rahmen)
		in.Assignees = append(assignees.IDs{}, r.Form["assignees"]...)
	}
	// Kategorie: aktiv, oder die bisherige des Assets (auch wenn inzwischen ausgeblendet).
	current, err := h.it.GetByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Verschieben in eine andere Anlage: it.edit muss auch für deren Abteilung gelten
	targetInfra, curInfra := "", ""
	if in.InfrastructureID != nil {
		targetInfra = *in.InfrastructureID
	}
	if current.InfrastructureID != nil {
		curInfra = *current.InfrastructureID
	}
	if targetInfra != curInfra && !h.mayEditITIn(r, targetInfra) { // Anlage wechseln oder leeren: Recht für das Ziel
		http.Error(w, "Keine Berechtigung: Für die Abteilung dieser Anlage fehlt das Recht „"+h.permLabel(r, "it.edit")+"“.", http.StatusForbidden)
		return
	}
	in.IPAddress, err = itIPInput(in.IPAddress, current.IPAddress)
	if need := response.Need("name", in.Name, "Bitte einen Namen angeben"); need != nil {
		err = need
	}
	if err != nil {
		h.refuseForm(w, r, err)
		return
	}
	_, catByKey := h.itCategories(r.Context())
	if !itCategoryUsable(catByKey, string(in.Type), string(current.Type)) {
		http.Error(w, "Bitte eine gültige Kategorie wählen.", http.StatusBadRequest)
		return
	}
	if err := h.saveITSupplier(r.Context(), r, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.it.UpdateDetails(r.Context(), id, in); err != nil {
		if errors.Is(err, it.ErrCategoryInvalid) {
			http.Error(w, "Bitte eine gültige Kategorie wählen.", http.StatusBadRequest)
			return
		}
		if ip := itIPErr(err); errField(ip) != "" { // die gespeicherte Adresse hat sich seit der Prüfung oben geändert
			setFieldHead(w, h.requestLang(r), ip)
			http.Error(w, trErr(h.requestLang(r), ip), http.StatusBadRequest)
			return
		}
		if assignees.IsInput(err) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, database.UserError(err).Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/it/"+id, http.StatusFound)
}

// unassignedRecords: offene Vorgaenge ohne Zuweisung als "art:id" (Arten wie
// GanttItem.RefType). Fehler ergeben eine leere Menge.
func (h *Handler) unassignedRecords(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `
		SELECT 'ticket:' || id FROM tickets WHERE assigned_to IS NULL AND assigned_group_id IS NULL AND status NOT IN ('resolved', 'closed') AND archived_at IS NULL
		UNION ALL SELECT 'fault:' || id FROM faults WHERE assigned_to IS NULL AND assigned_group_id IS NULL AND status NOT IN ('resolved', 'closed') AND archived_at IS NULL
		UNION ALL SELECT 'maintenance:' || id FROM maintenance_tasks WHERE assigned_to IS NULL AND assigned_group_id IS NULL AND status IN ('open', 'in_progress', 'pending') AND archived_at IS NULL
		UNION ALL SELECT 'task:' || t.id FROM tasks t WHERE t.assigned_group_id IS NULL AND t.status NOT IN ('resolved', 'closed') AND t.archived_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM task_assignees a WHERE a.task_id = t.id)`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out[k] = true
		}
	}
	return out
}

// maintUpcoming: noch nicht begonnen, Termin nach den naechsten 7 Tagen und Vorlauf
// noch nicht erreicht – dieselbe Regel wie der Chip „Geplant“ (work_board.go) und der Leitstand.
func maintUpcoming(m *maintenance.MaintenanceTask, now time.Time) bool {
	if m.Status != maintenance.TaskOpen {
		return false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	due := m.DueDate.Local()
	due = time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, time.Local)
	upFrom := due // „anstehend ab“ steht am Auftrag (Vorlauf in Arbeitstagen), sonst ab Fälligkeit
	if m.UpcomingFrom != nil {
		u := *m.UpcomingFrom // DATE-Spalte: Kalendertag als Mitternacht UTC
		upFrom = time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.Local)
	}
	return due.After(today.AddDate(0, 0, 7)) && upFrom.After(today)
}

// openedUserKey: Kürzel der Person für die Browser-Ablage „Geöffnet“ – je Person verschieden, damit ein
// anderes Konto im selben Browser die Liste nicht sieht; ohne Person leer (keine Ablage).
func openedUserKey(userID string) string {
	if userID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("pdh-opened:" + userID))
	return hex.EncodeToString(sum[:6])
}
