package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/pkg/middleware"
)

// Anlagenterminal: Vollbildseite für den Wandmonitor (Systembenutzer mit
// users.terminal_infrastructure_id).
//
//	/terminal       Bildschirmschoner (Platzhalter), Berührung → /terminal/info
//	/terminal/info  offene Störungen und Tickets der Anlage samt Unteranlagen
//	/terminal/neu   „Neu“: Störung/Ticket melden, Stillstand
//
// Eigenes Seitenlayout ohne PDH-Navigation (terminal.gohtml, terminal.js).

// terminalListLimit: so viele (neueste) Einträge zeigt jede Liste höchstens.
const terminalListLimit = 50


var errTerminalNoInfra = errors.New("diesem Terminal ist keine Anlage zugeordnet")

type terminalItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Path        string `json:"path"` // Unteranlage relativ zur Terminal-Anlage ("" = die Anlage selbst)
	Status      string `json:"status"`
	StatusLabel string `json:"statusLabel"`
	Age         string `json:"age"`
	Done        bool   `json:"done,omitempty"`    // gerade gelöst: markiert, nicht gezählt (solved_screens.go)
	Planned     bool   `json:"planned,omitempty"` // geplant in produktionsfreier Zeit: markiert, nicht gezählt
}

// markItem: Statusbeschriftung; Geplantes trägt den Zusatz (record_planned.go).
func (it *terminalItem) markItem(done bool) {
	it.StatusLabel, it.Done = statusLabel(it.Status), done
	if it.Planned {
		it.StatusLabel += " · geplant"
	}
}

// openItems: wie viele Einträge noch offen sind (ohne gerade Gelöstes).
func openItems(items []terminalItem) int {
	n := 0
	for _, it := range items {
		if !it.Done && !it.Planned {
			n++
		}
	}
	return n
}

type terminalInfo struct {
	InfraID      string         `json:"infraId"`
	InfraPath    string         `json:"infraPath"`
	Faults       []terminalItem `json:"faults"`
	FaultsTotal  int            `json:"faultsTotal"`
	Tickets      []terminalItem `json:"tickets"`
	TicketsTotal int            `json:"ticketsTotal"`
	CanFaults    bool           `json:"canFaults"`
	CanTickets   bool           `json:"canTickets"`
}

// terminalPage: Daten für terminal.gohtml.
type terminalPage struct {
	FrameCSP       string // Modus global: frame-src der Seite (Kopf und data-frame-csp)
	Mode           string // schoner | info | neu | global (Folienschau des Infobildschirms)
	Idle           int    // Rückkehrzeit in Sekunden (0 = kein Timer)
	NoInfra        bool
	Construction bool // Anlage des Terminals im Bau, kein Mitglied angemeldet (terminal_sight.go)
	NoPerm         bool // dem Terminal-Benutzer fehlen faults.view und tickets.view für diese Anlage
	CanFaults      bool
	CanTickets     bool
	EasyMode       bool   // Easy-Mode an: „Neu“ darf zur Meldeseite /e/{id} führen
	SettingsEvents bool   // Gerätesitzung (nicht global): /terminal/events abonnieren (Wechsel zum globalen Terminal)
	CardEvents     bool   // Gerätesitzung (gekoppelter Pi): Kartenleser-Ereignisse abonnieren
	ManualLogin    string // Anfangswert: card_pin | password | card_only | none
	PasswordButton bool   // Anfangswert: Knopf „Mit Benutzer und Passwort“
	CardNotify     string // Anfangswert: wirksame Benachrichtigungsarten als JSON-Liste, z. B. ["overlay"]
	InfraID        string
	Name           string
	Path           string
	Info           terminalInfo
	Test           string       // Testansicht: Name des Terminals (Hinweisleiste), sonst leer
	DeviceSession  bool         // Gerätesitzung (alle Modi): kleines Zahnrad zur lokalen Admin-Seite des Terminals
	AdminURL       string       // Ziel des Zahnrads (terminalLocalAdminURL)
	LocalPort      int          // lokaler Port des Geräts (0 = 8080): data-local-port am body, Ziel des Zahnrads = Port + 1
	Setup          setupBarView // Rüsten (Neu: Kachel, Rüsten: Seite)
	SetupCan       bool         // setup.edit für die Anlage (Kartenperson bzw. Terminal-Benutzer)
	SetupCard      bool         // per Karte angemeldet
	SetupPerson    string
	SetupAdd       bool // Ansicht Nachtragen
	SetupAgo       []terminalChoice
	SetupDur       []terminalChoice
	Down           terminalDown      // Stillstand (Neu: Kachel, Stillstand: Seite; terminal_downtime.go)
	StopAsk        []plannedStopQuestion // „Steht die Anlage jetzt?“ (planned_stop_terminal.go)
	Report         terminalReport    // Meldeseiten Störung/Ticket (terminal_report.go)
	Pick           terminalPick      // Rüsten: Anlagenwahl (Meldeseiten: Report.Pick)
	SaverSlides    bool              // Schoner spielt die Folien (Gerätesitzung, Einstellung saver_slides)
	Done           string            // Neu: gerade gemeldet (fault | ticket)
	HMI            terminalHMIPage   // HMI: Liste und Viewer (terminal_hmi.go)
	HMITile        bool              // Neu: Kachel HMI (mindestens ein HMI sichtbar)
	Maint          terminalMaintPage // Wartungen (terminal_wartung.go)
	MaintTile      bool              // Neu: Kachel Wartungen (nur mit Kartenanmeldung)
	Plan           terminalPlan      // Schichtplan (terminal_schichtplan.go)
	PlanTile       bool              // Neu: Kachel Schichtplan
	Vorg           terminalVorgPage  // Vorgänge: Liste, Fenster, Betriebsart (terminal_vorgaenge.go)
	VorgTile       bool              // Neu: Kachel Vorgänge
	Zeit           terminalZeitPage  // Zeiterfassung (terminal_zeit.go)
	ZeitTile       bool              // Neu: Kachel Zeiterfassung
	MaterialTile   bool              // Neu: Kachel Material buchen (öffnet /inventory/book, 0.82.97)
	BMTile         bool              // Neu: Kachel Betriebsmittel-Lager (öffnet /bm, 0.82.136)
	FormTile       bool              // Neu: Kachel Formular (Ausfüllformulare, 0.82.387)
	ErfTile        bool              // Neu: Kachel Erfassen (terminal_erfassen.go)
	Erf            terminalErfPage   // Erfassen: Tanken und Zählerstände
	ToolTile       bool              // Neu: Kachel Werkzeugwechsel (terminal_tooling.go)
	Tool           terminalToolPage  // Werkzeugwechsel
	Bar            leisteView        // Vorgangsleiste auf der Info-Seite (terminal_leiste.go)
	Fn             terminalFnFlags   // Funktionen-Schalter des Terminal-Benutzers (terminal_functions.go): ausgeschaltet = Kachel und Seite entfallen
	Scheme         string            // Farbschema: dark | light (Einstellung des Terminal-Benutzers)
	Wiz            terminalWizPage   // Assistent (Modus assistent; terminal_wizard.go)
}

// terminalLocalAdminURL: lokale Admin-Seite des gekoppelten PDH-Terminals (Loopback am Terminal; gleich
// web.LocalAdminURL im Terminal-Repository).
const terminalLocalAdminURL = "http://127.0.0.1:8081/admin/"

// LocalPortAttr: Wert für data-local-port, leer beim Grundwert 8080 (das Skript nimmt dann 8080).
func (p terminalPage) LocalPortAttr() string { return localPortAttr(p.LocalPort) }

// FaultsMore/TicketsMore: nicht angezeigte offene Einträge.
func (p terminalPage) FaultsMore() int  { return max(0, p.Info.FaultsTotal-openItems(p.Info.Faults)) }
func (p terminalPage) TicketsMore() int { return max(0, p.Info.TicketsTotal-openItems(p.Info.Tickets)) }

func (h *Handler) terminalRoutes(r chi.Router) {
	r.Post("/terminal/geraet", h.TerminalDeviceLogin) // Geräteanmeldung (terminal_devices.go), ohne Sitzung erreichbar
	r.Get("/terminal/test/{id}", h.TerminalTestOpen)  // Direktlink zum Ausprobieren (terminal_test_view.go)
	r.Post("/terminal/test/{id}", h.TerminalTestConfirm)
	r.Post("/terminal/test/beenden", h.TerminalTestEnd)
	r.Get("/terminal", h.TerminalSchoner)
	r.Get("/terminal/info", h.TerminalInfoPage)
	r.Get("/terminal/neu", h.TerminalNeuPage)
	// Funktionen-Schalter (terminal_functions.go): ausgeschaltet = 404, GET und POST
	r.Get("/terminal/rusten", h.terminalFnRoute("ruesten", h.TerminalRustenPage))
	r.Post("/terminal/rusten/start", h.terminalFnRoute("ruesten", h.TerminalRustenStart))
	r.Post("/terminal/rusten/finish", h.terminalFnRoute("ruesten", h.TerminalRustenFinish))
	r.Post("/terminal/rusten/add", h.terminalFnRoute("ruesten", h.TerminalRustenAdd))
	r.Get("/terminal/stillstand", h.terminalFnRoute("stillstand", h.TerminalStillstandPage))
	r.Post("/terminal/stillstand/start", h.terminalFnRoute("stillstand", h.TerminalStillstandStart))
	r.Post("/terminal/stillstand/finish", h.terminalFnRoute("stillstand", h.TerminalStillstandFinish))
	r.Post("/terminal/geplanter-stillstand", h.terminalFnRoute("stillstand", h.TerminalPlannedStop))
	r.Get("/terminal/stoerung", h.terminalFnRoute("stoerung", h.TerminalReportPage("fault")))
	r.Post("/terminal/stoerung", h.terminalFnRoute("stoerung", h.TerminalReportSubmit("fault")))
	r.Get("/terminal/ticket", h.terminalFnRoute("ticket", h.TerminalReportPage("ticket")))
	r.Post("/terminal/ticket", h.terminalFnRoute("ticket", h.TerminalReportSubmit("ticket")))
	r.Get("/terminal/info.json", h.TerminalInfoJSON)
	r.Get("/terminal/slides.json", h.TerminalSlidesJSON)
	r.Get("/terminal/slides/{id}/image", h.TerminalSlideImage)
	r.Get("/terminal/slides/{id}/asset/{aid}", h.TerminalSlideAsset)
	r.Get("/terminal/vorgang/{kind}/{id}", h.TerminalVorgang)
	r.Get("/terminal/sensors.json", h.TerminalSensorsJSON) // ESPPDH-Sensoren nach Kartenanmeldung (terminal_sensors.go)
	r.Get("/terminal/terminal.js", h.TerminalScript)
	r.Get("/terminal/terminal-wizard.js", h.TerminalWizardScript)
	r.Get("/terminal/lageplan/bild/{id}", h.TerminalSitePlanImage) // Lageplan (terminal_siteplan.go)
	r.Get("/terminal/lageplan/daten", h.TerminalSitePlanData)
	h.terminalWizardRoutes(r)                   // Assistent (terminal_wizard.go): je Funktion Seite und Leseroute
	r.Post("/terminal/pdh", h.TerminalPDHStart) // PDH öffnen (terminal_pdh.go)
	r.Get("/terminal/hmi", h.terminalFnRoute("hmi", h.TerminalHMIPage))
	r.Get("/terminal/hmi/{infra}/{id}", h.terminalFnRoute("hmi", h.TerminalHMIView))
	r.Get("/terminal/hmi/{infra}/{id}/ws", h.terminalFnRoute("hmi", h.TerminalHMIWebSocket))
	r.Get("/terminal/wartung", h.terminalFnRoute("wartungen", h.TerminalWartungPage))
	r.Get("/terminal/schichtplan", h.terminalFnRoute("schichtplan", h.TerminalSchichtplanPage))
	r.Post("/terminal/pdh/open", h.TerminalPDHOpen)
	r.Get("/terminal/vorgaenge", h.terminalFnRoute("vorgaenge", h.TerminalVorgaengePage))
	r.Post("/terminal/vorgaenge/start", h.vorgFnRoute(h.TerminalVorgaengeStart))
	r.Post("/terminal/vorgaenge/warten", h.vorgFnRoute(h.TerminalVorgaengeWarten))
	r.Post("/terminal/vorgaenge/beenden", h.vorgFnRoute(h.TerminalVorgaengeBeenden))
	r.Post("/terminal/vorgaenge/unterbrechen", h.vorgFnRoute(h.TerminalVorgaengeUnterbrechen))
	r.Post("/terminal/vorgaenge/punkte", h.terminalFnRoute("wartungen", h.TerminalVorgaengePunkte))
	r.Post("/terminal/vorgaenge/ergaenzen", h.vorgFnRoute(h.TerminalVorgaengeErgaenzen))
	// Ausfüllformulare (terminal_wizard_formular.go): nur mit angemeldeter Person
	r.Post("/terminal/formular/start", h.terminalFnRoute(formTermSwitch, h.TerminalFormularStart))
	r.Post("/terminal/formular/speichern", h.terminalFnRoute(formTermSwitch, h.TerminalFormularSave))
	r.Post("/terminal/formular/unterschrift", h.terminalFnRoute(formTermSwitch, h.TerminalFormularSign))
	r.Post("/terminal/formular/abgeben", h.terminalFnRoute(formTermSwitch, h.TerminalFormularSubmit))
	r.Get(terminalErfURL, h.terminalFnRoute("erfassen", h.TerminalErfassenPage)) // Tanken, Zählerstände (terminal_erfassen.go)
	r.Post(terminalErfURL, h.terminalFnRoute("erfassen", h.TerminalErfassenSave))
	r.Get(terminalToolURL, h.terminalFnRoute("werkzeug", h.TerminalToolPage)) // Werkzeugwechsel mit Karte (terminal_tooling.go)
	r.Post(terminalToolURL, h.terminalFnRoute("werkzeug", h.TerminalToolSave))
	r.Get(terminalToolURL+"/vorschlag", h.terminalFnRoute("werkzeug", h.TerminalToolSuggest))
	r.Get("/terminal/zeit", h.terminalFnRoute("zeiterfassung", h.TerminalZeitPage))
	r.Post("/terminal/zeit/buchen", h.terminalFnRoute("zeiterfassung", h.zeitWizRoute(h.TerminalZeitBuchen, zeitSlotBuchen)))
	r.Post("/terminal/zeit/arbeit/start", h.terminalFnRoute("zeiterfassung", h.zeitWizRoute(h.TerminalZeitArbeitStart, zeitSlotStart)))
	r.Post("/terminal/zeit/arbeit/stop", h.terminalFnRoute("zeiterfassung", h.zeitWizRoute(h.TerminalZeitArbeitStop, zeitSlotStop)))
	r.Post("/terminal/zeit/weiter", h.terminalFnRoute("zeiterfassung", h.zeitWizRoute(h.TerminalZeitWeiter, zeitSlotWeiter))) // Zeit 1 (7a): „Macht jemand weiter?“
	middleware.SetTerminalSessionCheck(func(r *http.Request, sub, tsess, tdev string) bool { return h.pdhHandoffCheck(r, tsess, sub, tdev) })
	middleware.SetTerminalTokenCheck(func(r *http.Request, claims map[string]interface{}) bool { return h.terminalTokenValid(r, claims) })
	middleware.SetSessionRevokedCheck(func(r *http.Request, raw string) bool { return h.sessionTokenRevoked(r.Context(), raw) }) // session_revoke.go
	h.cardRoutes(r)
}

// terminalAge: kurzes deutsches Alter („vor 12 min“, „vor 3 h“, „vor 2 Tagen“).
func terminalAge(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "gerade eben"
	case d < time.Hour:
		return fmt.Sprintf("vor %d min", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("vor %d h", int(d/time.Hour))
	}
	n := int(d / (24 * time.Hour))
	if n == 1 {
		return "vor 1 Tag"
	}
	return fmt.Sprintf("vor %d Tagen", n)
}

type terminalNode struct{ Name, Parent string }

// terminalRelPath: Pfad von der Terminal-Anlage (root, ausgeschlossen) bis id.
func terminalRelPath(nodes map[string]terminalNode, id, root string) string {
	var parts []string
	for cur, i := id, 0; cur != "" && cur != root && i < 50; i++ {
		n, ok := nodes[cur]
		if !ok {
			break
		}
		parts = append([]string{n.Name}, parts...)
		cur = n.Parent
	}
	return strings.Join(parts, " › ")
}

// terminalRoot: Name der Terminal-Anlage; ok=false bei ausgeblendeter,
// deaktivierter oder gelöschter Anlage (infraSubtreeIDs liefert die Wurzel
// auch dann, deshalb hier gesondert prüfen).
func (h *Handler) terminalRoot(ctx context.Context, infraID string) (name string, ok bool, err error) {
	if infraID == "" || h.db == nil {
		return "", false, nil
	}
	err = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid AND active AND hidden_at IS NULL`, infraID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return name, err == nil, err
}

// terminalInfraLookup: Anlage und Rolle des Terminal-Benutzers (Anlage "" = keine); echte DB-Fehler werden gemeldet.
func (h *Handler) terminalInfraLookup(ctx context.Context, uid string) (infra, role string, err error) {
	if h.db == nil {
		return "", "", nil
	}
	err = h.db.QueryRow(ctx, `SELECT COALESCE(terminal_infrastructure_id::text, ''), role::text FROM users WHERE id = $1::uuid AND is_system_user`, uid).Scan(&infra, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return infra, role, err
}

// terminalPerms: darf der Terminal-Benutzer (nicht die angemeldete Person – bei einer
// Override-Sitzung ist das jemand anderes) Störungen bzw. Tickets dieser Anlage ansehen?
// Das Recht gilt mit Abteilungsbezug der Anlage.
func (h *Handler) terminalPerms(r *http.Request, uid, role, infraID string) (faults, tickets bool) {
	ctx := r.Context()
	if h.rbac == nil || uid == "" || h.terminalSight(r).Locked(infraID) {
		return false, false
	}
	depts := h.recordDepartments(ctx, "infrastructure", infraID)
	return h.rbac.HasPermissionInDepartment(uid, role, "faults.view", depts) || h.terminalFreeCan(r, uid, "faults.view", infraID),
		h.rbac.HasPermissionInDepartment(uid, role, "tickets.view", depts) || h.terminalFreeCan(r, uid, "tickets.view", infraID)
}

// terminalSubtree: Anlage samt sichtbaren Unteranlagen (wie infraSubtreeIDs, aber mit Fehlern).
func (h *Handler) terminalSubtree(ctx context.Context, id string) ([]string, error) {
	rows, err := h.db.Query(ctx, `WITH RECURSIVE sub AS (
			SELECT id FROM infrastructure WHERE id = $1::uuid
			UNION SELECT i.id FROM infrastructure i JOIN sub ON i.parent_id = sub.id WHERE i.hidden_at IS NULL
		) SELECT id::text FROM sub LIMIT 2000`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		ids = append(ids, s)
	}
	return ids, rows.Err()
}

// loadTerminalInfo: offene Störungen und Tickets im Teilbaum der Anlage
// (je höchstens terminalListLimit neueste, dazu die Gesamtzahl), dahinter die gerade gelösten.
func (h *Handler) loadTerminalInfo(ctx context.Context, sight constructionSight, infraID string, canFaults, canTickets bool) (terminalInfo, error) {
	info := terminalInfo{InfraID: infraID, Faults: []terminalItem{}, Tickets: []terminalItem{}, CanFaults: canFaults, CanTickets: canTickets}
	_, ok, err := h.terminalRoot(ctx, infraID)
	if err != nil {
		return info, err
	}
	if !ok {
		return info, errTerminalNoInfra
	}
	if sight.Locked(infraID) {
		info.InfraPath, info.CanFaults, info.CanTickets = constructionNeutralName, false, false
		return info, nil
	}
	info.InfraPath = h.infraPath(ctx, infraID)
	ids, err := h.terminalSubtree(ctx, infraID)
	if err != nil {
		return info, err
	}
	ids = sight.open(ids)

	nodes := map[string]terminalNode{}
	rows, err := h.db.Query(ctx, `SELECT id::text, name, COALESCE(parent_id::text, '') FROM infrastructure WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return info, err
	}
	for rows.Next() {
		var id string
		var n terminalNode
		if err := rows.Scan(&id, &n.Name, &n.Parent); err != nil {
			rows.Close()
			return info, err
		}
		nodes[id] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return info, err
	}

	now := time.Now()
	list := func(table, cond, order string, done bool, items []terminalItem) ([]terminalItem, error) {
		rs, err := h.db.Query(ctx, `SELECT id::text, title, status::text, infrastructure_id::text, created_at, planned_offhours
			FROM `+table+` WHERE infrastructure_id = ANY($1::uuid[]) AND archived_at IS NULL AND `+cond+`
			ORDER BY `+order+` LIMIT $2`, ids, terminalListLimit)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var it terminalItem
			var infra string
			var at time.Time
			if err := rs.Scan(&it.ID, &it.Title, &it.Status, &infra, &at, &it.Planned); err != nil {
				return nil, err
			}
			it.markItem(done)
			it.Path = terminalRelPath(nodes, infra, infraID)
			it.Age = terminalAge(now, at)
			items = append(items, it)
		}
		return items, rs.Err()
	}
	load := func(table, cond string) ([]terminalItem, int, error) {
		var total int
		if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM `+table+` WHERE infrastructure_id = ANY($1::uuid[]) AND archived_at IS NULL AND NOT planned_offhours AND `+cond, ids).Scan(&total); err != nil {
			return nil, 0, err
		}
		items, err := list(table, cond, "created_at DESC", false, []terminalItem{})
		if err != nil {
			return nil, 0, err
		}
		items, err = list(table, solvedRecentCond(""), "resolved_at DESC", true, items)
		return items, total, err
	}
	if canFaults {
		if info.Faults, info.FaultsTotal, err = load("faults", terminalFaultOpenCond); err != nil {
			return info, err
		}
	}
	if canTickets {
		if info.Tickets, info.TicketsTotal, err = load("tickets", terminalTicketOpenCond); err != nil {
			return info, err
		}
	}
	return info, nil
}

// terminalGate prüft Systembenutzer und Anlage. ok=false: 403 ist schon
// geschrieben; sonst ggf. page.NoInfra.
func (h *Handler) terminalGate(w http.ResponseWriter, r *http.Request, mode string) (terminalPage, bool) {
	p := terminalPage{Mode: mode}
	terminalFreeMemoAttach(r)
	uid := h.terminalUserID(r)
	if uid == "" {
		http.Error(w, "Diese Seite ist nur für Terminal-Benutzer (Systembenutzer) bestimmt.", http.StatusForbidden)
		return p, false
	}
	p.Fn, p.Scheme = h.terminalFnFlagsFor(r.Context(), uid)
	if h.terminalDeviceSession(r) {
		p.DeviceSession = true
		p.LocalPort = h.terminalDeviceLocalPort(r)
		p.AdminURL = terminalLocalAdminURLFor(p.LocalPort)
	}
	test := h.testView(r)
	if test != nil {
		p.Test = test.TermName
	}
	// Globales Terminal (nur am Terminalbildschirm): Folienschau statt Schoner, Info und Neu – ohne Anlage, Karten und Anmeldung.
	if h.terminalScreen(r) {
		g, err := h.terminalIsGlobal(r.Context(), uid)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("globales terminal prüfen")
			http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
			return p, false
		}
		if g {
			p.Mode, p.Name = "global", h.branding().AppName
			p.FrameCSP = h.terminalFrameCSP(r.Context())
			w.Header().Set("Content-Security-Policy", p.FrameCSP)
			return p, true
		}
	}
	// Gerätesitzung (nicht global): Einstellungsstrom auch auf Schoner und Seite „keine Anlage“, damit ein
	// später als global gekennzeichnetes Terminal sofort zur Folienschau wechselt.
	p.SettingsEvents = h.terminalDeviceSession(r)
	// Folienschau als Bildschirmschoner (nur am Terminalbildschirm, nur die Schonerseite): derselbe Player wie beim globalen Terminal.
	if mode == "schoner" && (p.DeviceSession || test != nil) {
		s, err := h.terminalSaverSlides(r.Context(), uid)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("folienschau-schoner prüfen")
		} else if s {
			p.SaverSlides = true
			p.FrameCSP = h.terminalFrameCSP(r.Context())
			w.Header().Set("Content-Security-Policy", p.FrameCSP)
		}
	}
	infra, role, err := h.terminalInfraLookup(r.Context(), uid)
	var name string
	var ok bool
	if err == nil {
		name, ok, err = h.terminalRoot(r.Context(), infra)
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("anlage des terminals")
		http.Error(w, "Daten nicht verfügbar", http.StatusInternalServerError)
		return p, false
	}
	if !ok {
		p.NoInfra = true
		return p, true
	}
	p.InfraID = infra
	if h.terminalSight(r).Locked(infra) {
		// Anlage im Bau ohne angemeldetes Mitglied: kein Name, keine Werte, keine Funktionen –
		// Karten-Anmeldung und Leerlauf bleiben (die Werte dafür folgen unten)
		p.Construction, p.Name = true, constructionNeutralName
	} else {
		p.Name, p.Path = name, h.infraPath(r.Context(), infra)
		p.CanFaults, p.CanTickets = h.terminalPerms(r, uid, role, infra)
		p.NoPerm = !p.CanFaults && !p.CanTickets
	}
	if mode == "neu" && !p.Construction {
		p.EasyMode = h.easyModeEnabled(r.Context())
	}
	if mode != "schoner" {
		p.Idle = h.terminalIdleSeconds(r.Context(), uid)
	}
	// Auch der Schoner abonniert den Kartenstrom: eine Karte weckt ihn (Seite /terminal/info meldet sie an).
	p.CardEvents = h.terminalDeviceSession(r)
	// Anfangswerte der Anmeldung ohne Leser; Änderungen kommen per /terminal/events nach.
	p.ManualLogin, p.PasswordButton = loginCardPIN, true
	notify := effectiveCardNotify(nil)
	if p.CardEvents {
		if ls, err := h.terminalLoginSettings(r.Context(), uid); err == nil {
			p.ManualLogin, p.PasswordButton = ls.ManualLogin, ls.PasswordButton
			notify = effectiveCardNotify(ls.CardNotify)
		}
	}
	nb, _ := json.Marshal(notify)
	p.CardNotify = string(nb)
	if r.Method == http.MethodGet && mode != "schoner" && p.Fn.Stillstand {
		p.StopAsk = h.terminalStopQuestions(r, uid, infra, name)
	}
	return p, true
}

func (h *Handler) renderTerminal(w http.ResponseWriter, d terminalPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	h.loadDefaults(context.Background()) // Farbton für Erledigtes (done_tint.go), auch nach einem Neustart
	t, err := h.tmpl.Clone()
	if err == nil {
		t = bindLang(t, "de")
		if _, err = parsePages(t, "terminal.gohtml"); err == nil {
			err = t.ExecuteTemplate(w, "terminal.gohtml", d)
		}
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("seite")
	}
}

// renderTerminalPart: ein Teil der Terminalvorlage (define-Block) ohne den Rahmen der Seite.
func (h *Handler) renderTerminalPart(w http.ResponseWriter, d terminalPage, name string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	t, err := h.tmpl.Clone()
	if err == nil {
		t = bindLang(t, "de")
		if _, err = parsePages(t, "terminal.gohtml"); err == nil {
			err = t.ExecuteTemplate(w, name, d)
		}
	}
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("seitenteil")
	}
}

// TerminalSchoner: GET /terminal
func (h *Handler) TerminalSchoner(w http.ResponseWriter, r *http.Request) {
	if p, ok := h.terminalGate(w, r, "schoner"); ok {
		// Schoner = Ruhezustand: laufende Kartensitzung beenden (auch beim globalen Terminal: eine Sitzung aus der
		// Zeit vor der Umstellung darf nicht weiterlaufen).
		// In der Testansicht nie (terminalOwnID kennt sie nicht): die Sitzung gehört dem Wandgerät.
		if uid := h.terminalOwnID(r); uid != "" && h.db != nil {
			if err := h.cardSessionEnd(r.Context(), uid); err != nil {
				componentLog("terminal").Error().Err(err).Msg("kartensitzung beenden")
			}
		}
		h.renderTerminal(w, p)
	}
}

// TerminalInfoPage: GET /terminal/info
func (h *Handler) TerminalInfoPage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.terminalGate(w, r, "info")
	if !ok {
		return
	}
	if !p.NoInfra && !p.NoPerm && !p.Construction && p.Mode != "global" {
		info, err := h.loadTerminalInfo(r.Context(), h.terminalSight(r), p.InfraID, p.CanFaults, p.CanTickets)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("störungsinfo")
			http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		p.Info = info
	}
	if !p.NoInfra && !p.Construction && p.Mode != "global" {
		h.terminalLeisteFill(r, &p, h.terminalUserID(r))
	}
	if r.URL.Query().Get("fragment") == "bar" { // nur die Leiste (Aktualisierung im Hintergrund)
		if !p.Bar.Show {
			http.NotFound(w, r)
			return
		}
		h.renderTerminalPart(w, p, "vbar")
		return
	}
	h.renderTerminal(w, p)
}

// TerminalNeuPage: GET /terminal/neu
func (h *Handler) TerminalNeuPage(w http.ResponseWriter, r *http.Request) {
	if p, ok := h.terminalGate(w, r, "neu"); ok {
		if !p.NoInfra && !p.Construction && p.Mode != "global" {
			uid := h.terminalUserID(r)
			if p.Fn.Ruesten {
				h.terminalSetupFill(r, &p, uid)
			}
			if p.Fn.Stillstand {
				h.terminalDowntimeFill(r, &p, uid)
			}
			var person *users.User
			if h.db != nil && h.terminalScreen(r) {
				person, _ = h.screenPerson(r, uid)
			}
			if p.Fn.HMI {
				h.terminalHMIFill(r, &p, uid, person)
			}
			p.MaintTile = p.Fn.Wartungen && h.terminalMaintTile(person)
			if p.Fn.Schichtplan {
				ds, err := h.terminalPlanDepts(r.Context(), uid)
				if err != nil {
					componentLog("terminal").Error().Err(err).Msg("schichtplan-abteilungen")
				}
				p.PlanTile = len(ds) > 0
			}
			p.VorgTile = p.Fn.Vorgaenge
			p.ZeitTile = p.Fn.Zeiterfassung
			p.ErfTile = p.Fn.Erfassen
			p.ToolTile = p.Fn.Werkzeug
			p.FormTile = p.Fn.Formular && h.fillEnabled(r.Context())
			p.MaterialTile = p.Fn.Material && h.hasPerm(r, "inventory.book")
			p.BMTile = p.Fn.BM && (h.hasPerm(r, "bm.issue") || h.hasPerm(r, "bm.order"))
		}
		if d := r.URL.Query().Get("done"); d == "fault" || d == "ticket" {
			p.Done = d
		}
		h.renderTerminal(w, p)
	}
}

// TerminalInfoJSON: GET /terminal/info.json – Daten für die Aktualisierung alle 30 s.
func (h *Handler) TerminalInfoJSON(w http.ResponseWriter, r *http.Request) {
	p, ok := h.terminalGate(w, r, "info")
	if !ok {
		return
	}
	if p.Mode == "global" {
		http.Error(w, "Globales Terminal: keine Anlagendaten", http.StatusNotFound)
		return
	}
	if p.NoInfra {
		http.Error(w, "Diesem Terminal ist keine Anlage zugeordnet", http.StatusNotFound)
		return
	}
	if p.Construction {
		http.Error(w, msgConstructionLocked, http.StatusForbidden)
		return
	}
	if p.NoPerm {
		http.Error(w, "Keine Berechtigung für Störungen und Tickets dieser Anlage", http.StatusForbidden)
		return
	}
	info, err := h.loadTerminalInfo(r.Context(), h.terminalSight(r), p.InfraID, p.CanFaults, p.CanTickets)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("info.json")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(info)
}

// TerminalScript: GET /terminal/terminal.js (eingebettet aus web/static)
func (h *Handler) TerminalScript(w http.ResponseWriter, r *http.Request) {
	h.terminalStaticScript(w, r, "terminal.js")
}

// terminalDeviceSession: trägt die Sitzung ein Geräte-Token (Claim device, gekoppelter
// Pi)? Nur dort läuft der lokale Kartendienst; im Browser eines Menschen nicht.
func (h *Handler) terminalDeviceSession(r *http.Request) bool {
	_, _, dev := h.sessionToken(r)
	return dev != ""
}
