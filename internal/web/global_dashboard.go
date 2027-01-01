package web

import (
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
	"pdh/pkg/appsettings"
)

type GlobalBoardItem struct {
	ID               string `json:"id"`
	TypeKey          string `json:"type_key"`
	Type             string `json:"type"`
	Number           string `json:"number"` // Vorgangsnummer („ST-0012“)
	Title            string `json:"title"`
	Description      string `json:"description"`
	Status           string `json:"status"`     // Anzeige (deutsch)
	StatusKey        string `json:"status_key"` // Code (open, in_progress, …) fuer die Logik im Browser
	LastAction       string `json:"last_action"`
	Priority         string `json:"priority"`
	DueDate          string `json:"due_date"`
	Assignee         string `json:"assignee"`
	Creator          string `json:"creator"` // wer den Vorgang angelegt bzw. gemeldet hat
	DetailURL        string `json:"detail_url"`
	InfrastructureID string `json:"infrastructure_id"`
	// Upcoming: geplante Wartung (offen, faellig erst nach heute) – z. B. der
	// Folgeauftrag eines Plans direkt nach dem Abschluss; die Tabelle blendet sie aus
	Upcoming bool `json:"upcoming"`
	// Later: Aufgabe mit Termin nach dieser Woche – die Tabelle zeigt sie nur mit dem Filter „Später fällig“
	Later bool `json:"later"`
	// Done: gerade gelöst (solved_screens.go) – markiert, nicht gezählt, ohne Aktionen
	Done bool `json:"done,omitempty"`
	// Wait: wartet – „Wiedervorlage …“; WaitDue ab dem Termin
	Wait    string `json:"wait,omitempty"`
	WaitDue bool   `json:"wait_due,omitempty"`
	// Paused: Wartung unterbrochen; Progress „Station 3/5“. Ohne Person und Notiz (Anwender: der Leitstand nennt sie nicht).
	Paused   bool   `json:"paused,omitempty"`
	Progress string `json:"progress,omitempty"`
	// Late: wartet, aber der Termin zählt (unterbrochene Wartung ohne Wiedervorlage, wait.go)
	Late bool `json:"late,omitempty"`
}

type GlobalDashboardData struct {
	Items          []GlobalBoardItem `json:"items"`
	Workers        []UserOption      `json:"workers"`
	Infrastructure []UserOption      `json:"infrastructure"`
	GanttItems     []GanttItem       `json:"gantt_items"`
	// Actors: Instandhaltung/IT zur Auswahl „Wer führt aus?“ – leer, wenn an
	// diesem Gerät die RFID-Karte Pflicht ist (global_dashboard_actor.go)
	Actors []UserOption `json:"actors"`
	// Self: Von hier sind Karte und Auswahl nicht erlaubt; es handelt die angemeldete Person
	// selbst (Instandhaltung/IT) – das Formular fragt dann weder Karte noch Person.
	Self bool `json:"self"`
	// Place: Von hier sind Karte und Auswahl nicht erlaubt und niemand ist angemeldet – statt
	// des Kartenfeldes steht PlaceText (msgBoardPlace, auth_card.go).
	Place     bool   `json:"place"`
	PlaceText string `json:"place_text"`
	// Guest: ohne Anmeldung – Vorgangsnummer, Beschreibung, Zuständige und Ersteller fehlen (board_security.go).
	Guest bool `json:"guest"`
	// ReporterMode: wer meldet beim Anlegen? "self" (angemeldet oder Kurzsitzung: die Person im Token),
	// "card" (Karte scannen), "pick" (Auswahl, nur mit der Rückfall-Einstellung), "login" (anmelden).
	ReporterMode string `json:"reporter_mode"`
	SelfName     string `json:"self_name,omitempty"`
	// LabWarnings: Warnhinweise aus dem Labor (n.i.O., noch nicht nachgeprüft) – nur mit Anmeldung und lab.view.
	LabWarnings []BoardLabWarning `json:"lab_warnings,omitempty"`
	// LabHints: ohne Anmeldung nur die Anlagen mit „Labor n.i.O.“, sonst nichts (boardLabHints).
	LabHints []string `json:"lab_hints,omitempty"`
}

func (h *Handler) GlobalDashboardRoutes() chi.Router {
	r := chi.NewRouter()
	r.Use(h.LangMiddleware) // Sprache fuer Meldungen des Erstellungs-Assistenten
	r.Get("/", h.GlobalDashboard)
	r.Get("/b/{slug}", h.GlobalDashboardBoard) // bestimmter Leitstand (leitstand_boards.go)
	r.Get("/data", h.GlobalDashboardData)
	// Lesewege der Tafel ohne Anmeldung nur dort, wo die Tafel für Gäste sichtbar ist (board_security.go)
	r.With(h.boardGuestGate).Get("/calendar", h.CalendarBoardFragment) // Baustein „Kalender“ (calendar_board.go)
	r.With(h.boardGuestGate).Get("/shiftplan", h.ShiftGridBoardWeb)    // Baustein „Schichtplan“ (shift_grid.go)
	r.Post("/actions", h.GlobalDashboardAction)
	r.Post("/complete-start", h.GlobalDashboardCompleteStart)
	r.Post("/open", h.GlobalDashboardOpen)
	r.Post("/create", h.GlobalDashboardCreate)
	r.Post("/photos/{kind}/{id}", h.GlobalPhotosWeb)                // Fotos zum gerade angelegten Vorgang
	r.With(h.boardGuestGate).Get("/doc/{id}", h.GlobalDoc)          // Datei eines Bausteins „Dokumente“ für Gäste (display_docs.go)
	r.With(h.boardGuestGate).Get("/unseen", h.GlobalUnseen)         // Neu-Markierung fuer Gaeste (30 Minuten, ohne Speicher)
	r.With(h.boardGuestGate).Get("/feed/{kind}/{id}", h.GlobalFeed) // Meldungen für Gäste über den Link (feed_guest.go)
	// erst Herkunft und Grenze je Absender, dann die Einmal-Sperre (die in die Datenbank schreibt)
	r.With(h.boardGuestGate, h.guestWriteGate, h.RequestOnceMiddleware).Post("/feed/{kind}/{id}", h.GlobalFeedAdd)
	r.Post("/settings", h.GlobalDashboardSettingsWeb)
	r.Post("/maintenance/{id}/start", h.GlobalDashboardMaintenanceStart)
	return r
}

// Geplante Wartungen: offene Wartungsauftraege, die erst nach heute faellig
// sind (z. B. der Folgeauftrag eines Plans direkt nach dem Abschluss). Die
// Leitstand-Tabelle zeigt sie nur mit dem Knopf „Geplante Wartungen“.

const (
	globalDashboardDefaultTitle    = "PDH · Leitstand"
	globalDashboardDefaultSubtitle = "Störungen · Tickets · Wartungen · Aufgaben"
)

// GlobalDashboardPageData steuert, ob der Leitstand einen Weg zurueck in
// den normalen PDH-Modus zeigt und ob die Ueberschrift bearbeitet werden
// darf: die Seite liegt bewusst ausserhalb von authMiddleware
// (oeffentliches Wandmonitor-Board), daher muss sie selbst pruefen, ob
// bereits eine gueltige, ausreichend berechtigte Sitzung besteht.
type GlobalDashboardPageData struct {
	LoggedIn                  bool
	Embedded                  bool // im Mittelfeld des neuen Rahmens (/leitstand): ohne eigenen Kopf
	LoginCorner               bool // ohne Anmeldung, neuer Rahmen: links unten nur „Anmelden“
	Feed                      bool // neuer Rahmen: Baustein „Meldungen“ im Vorgangsfenster (klassisch unverändert)
	Title                     string
	Subtitle                  string
	Board                     *leitstand              // angezeigter Leitstand (leitstand_boards.go)
	Blocks                    []boardBlockView        // Bausteine in Reihenfolge
	Core                      map[string]template.CSS // feste Bausteine (create, vorgaenge, zeitstrahl) → Stil (Reihenfolge, Breite) oder "" = aus
	Boards                    []*leitstand            // alle aktiven Leitstände (Links, Weiterblättern)
	CanManageBoards           bool
	CanEditHeading            bool
	CanDiscard                bool
	CanCreatePrivileged       bool // Aufgaben/Wartungen anlegen - Administratoren und Manager
	CanChat                   bool // angemeldet mit Chat-Berechtigung: Chat-Knopf im Kopf
	DefaultDueDaysTicket      int
	DefaultDueDaysTask        int
	DefaultDueDaysMaintenance int
	Timeline                  TimelineStyle     // Zeitstrahl-Darstellung aus dem Theming
	Row                       int               // Zeilenhoehe (%) aus dem Konto als Vorgabe; je Geraet im Browser verstellbar
	ThemeCSS                  template.CSS      // Farbschemata aus dem Erscheinungsbild (wie im übrigen PDH)
	PaletteID                 string            // Farbschema: immer der Firmenstandard (gemeinsamer Hallenbildschirm)
	StyleID                   string            // Design-Stil: immer der Firmenstandard (ui_style.go)
	Kiosk                     bool              // ?kiosk=1: nur Inhalt, ohne Kopf und Knöpfe (Hallenbildschirm)
	Fullscreen                bool              // ?fs=1: beim Öffnen Vollbild anfordern
	Stop                      *grafanaDashboard // ?stop=N: Grafana-Station beim Weiterblättern (leitstand_grafana.go)
	RotateHref, RotateName    string            // nächste Station beim Weiterblättern
}

// queryFlag: ?name=1|true|ja (Direktlink zum Leitstand).
func queryFlag(r *http.Request, name string) bool {
	switch strings.ToLower(r.URL.Query().Get(name)) {
	case "1", "true", "ja", "on", "yes":
		return true
	}
	return false
}

// canEditGlobalDashboardHeading gilt fuer dieselbe Schranke wie die
// uebrigen Core-Einstellungen (system.manage_roles) - die Leitstand-Seite
// selbst ist oeffentlich, daher wird hier explizit ueber sessionUser()
// geprueft statt ueber den (auf dieser Route nie gesetzten) Request-
// Context von authMiddleware.
func (h *Handler) canEditGlobalDashboardHeading(r *http.Request) bool {
	return h.canManageLeitstand(r) // Recht „Leitstand verwalten“
}

// isGlobalBoardAdminOrManager gilt sowohl fuer den Verwerfen-Button im
// Leitstand als auch fuer das Anlegen von Aufgaben/Wartungen dort: Recht
// „Leitstand verwalten“ (leitstand.manage, anfangs admin und manager).
// Der Leitstand liegt ausserhalb von authMiddleware, daher ueber die Sitzung.
func (h *Handler) isGlobalBoardAdminOrManager(r *http.Request) bool {
	user := h.sessionUser(r)
	if user == nil || h.rbac == nil {
		return false
	}
	return h.rbac.HasPermissionForUser(user.ID, string(user.Role), "leitstand.manage")
}

// canUseChat: Sitzungsperson darf den Chat nutzen (Leitstand liegt ausserhalb von authMiddleware).
func (h *Handler) canUseChat(r *http.Request) bool {
	user := h.sessionUser(r)
	return user != nil && h.rbac.HasPermissionForUser(user.ID, string(user.Role), "chat.use")
}

func (h *Handler) GlobalDashboard(w http.ResponseWriter, r *http.Request) {
	h.renderLeitstand(w, r, h.resolveLeitstand(r))
}

// GlobalDashboardBoard: /global/b/{slug} – merkt sich den Leitstand an
// diesem Gerät, damit /global/ (z. B. nach dem Abmelden) wieder dort landet.
func (h *Handler) GlobalDashboardBoard(w http.ResponseWriter, r *http.Request) {
	b := h.boardBySlug(r, chi.URLParam(r, "slug"))
	if b == nil {
		http.Error(w, "Leitstand nicht gefunden oder nicht aktiv", http.StatusNotFound)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: leitstandCookie, Value: b.Slug, Path: "/", MaxAge: 365 * 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	h.renderLeitstand(w, r, b)
}

// boardBlockView: Baustein mit Katalogeintrag und CSS-Stil.
type boardBlockView struct {
	BoardBlock
	Def   boardBlockDef
	Style template.CSS // order und Breite im Raster
	Title string
	Links []*leitstand // Baustein „Andere Leitstände“
	// Baustein „Webseite“: geprüfte Adresse, Höhe (px), neu laden alle … Minuten
	URL    string
	FrameH int
	Reload int
	Doc    docView // Baustein „Dokumente“
	// Baustein „Grafana“ (grafana_widget.go): Zustand und geprüfte Adresse des Rahmens
	Grafana grafanaWidgetData
	// Baustein „Dashboard“ (dept_dashboards.go): Zustand für die betrachtende Person und Adresse des Rahmens
	Dash dashBlockData
}

func (h *Handler) renderLeitstand(w http.ResponseWriter, r *http.Request, board *leitstand) {
	w.Header().Set("Cache-Control", "no-store")
	// Gast ohne Sicht auf die Tafel (von außen oder board_public aus): nur der Anmeldehinweis, keine
	// Bausteine (Dokumente, Webseiten, Grafana, Liste der Leitstände).
	if h.sessionUser(r) == nil && h.boardGuestMode(r) == "none" {
		h.renderLeitstandHidden(w, r)
		return
	}
	tmpl, err := h.globalDashboardTemplate(r)
	if err != nil {
		http.Error(w, "Dashboard-Vorlage konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	ctx := r.Context()
	// Zurueck am Leitstand: eine Kurzsitzung (Oeffnen per Karte) endet hier,
	// damit die naechste Person nicht unter fremdem Namen weiterarbeitet.
	loggedIn := h.sessionUser(r) != nil
	if isBoardVisit(r) {
		h.revokeRequestSession(r) // Token der Kurzsitzung gilt auch als Kopie nicht mehr (session_revoke.go)
		endBoardVisit(w, r)
		loggedIn = false
	}
	brand := h.branding()
	data := GlobalDashboardPageData{
		LoggedIn:                  loggedIn,
		Embedded:                  r.URL.Query().Get("eingebettet") == "1",
		Feed:                      h.newFrameFor(r),
		LoginCorner:               leitstandLoginCorner(loggedIn, h.frameFor(ctx, ""), r.URL.Query().Get("vollbild") == "1", r.URL.Query().Get("eingebettet") == "1"),
		Title:                     board.Name,
		Subtitle:                  board.Subtitle,
		Board:                     board,
		CanManageBoards:           loggedIn && h.canManageLeitstand(r),
		CanEditHeading:            h.canEditGlobalDashboardHeading(r),
		CanDiscard:                h.isGlobalBoardAdminOrManager(r),
		CanCreatePrivileged:       h.isGlobalBoardAdminOrManager(r),
		CanChat:                   loggedIn && h.canUseChat(r),
		DefaultDueDaysTicket:      appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysTicket, appsettings.DefaultDueDaysFallback),
		DefaultDueDaysTask:        appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysTask, appsettings.DefaultDueDaysFallback),
		DefaultDueDaysMaintenance: appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysMaintenance, appsettings.DefaultDueDaysFallback),
		Timeline:                  brand.Timeline,
		ThemeCSS:                  brand.ThemeCSS(),
		PaletteID:                 brand.ThemeID(),
		StyleID:                   brand.StyleID(),
		Row:                       h.sessionRowHeight(r, loggedIn),
		Core:                      map[string]template.CSS{"create": "", "vorgaenge": "", "zeitstrahl": ""},
		Kiosk:                     queryFlag(r, "kiosk"),
		Fullscreen:                queryFlag(r, "fs"),
	}
	stops := h.grafanaStops(r, board)
	stop, _ := strconv.Atoi(r.URL.Query().Get("stop"))
	if stop < 1 || stop > len(stops) {
		stop = 0
	} else {
		data.Stop = &stops[stop-1]
		data.Subtitle = "Statistik: " + data.Stop.Title
	}
	data.RotateHref, data.RotateName = leitstandRotation(r, board, stops, stop)
	for _, b := range h.listLeitstaende(ctx) {
		if b.Active || b.IsDefault {
			data.Boards = append(data.Boards, b)
		}
	}
	styles := boardBlockStyles(board.Blocks) // Lage im Raster wie die Startseite (leitstand_raster.go)
	for i, bl := range board.Blocks {
		d, _ := boardBlockDefFor(bl.Type)
		v := boardBlockView{BoardBlock: bl, Def: d, Title: d.Name, Style: styles[i]}
		if t := bl.Config["title"]; t != "" {
			v.Title = t
		}
		if _, core := data.Core[bl.Type]; core {
			data.Core[bl.Type] = v.Style
			continue
		}
		if bl.Type == "webseite" {
			v.URL = boardEmbedURL(bl.Config["url"])
			v.FrameH, _ = strconv.Atoi(bl.Config["height"])
			if v.FrameH == 0 {
				v.FrameH = 480
			}
			v.Reload, _ = strconv.Atoi(bl.Config["reload"])
		}
		if bl.Type == "grafana" {
			// Grafana verlangt eine Anmeldung mit „Statistik ansehen“ (überall): Gäste und Wandbildschirme ohne Anmeldung sehen nur einen Hinweis
			v.Grafana = h.grafanaState(ctx, bl.Config, loggedIn && h.grafanaMayShow(ctx, h.sessionUserID(r), strings.TrimSpace(bl.Config["dash"])))
			v.FrameH, _ = strconv.Atoi(bl.Config["height"])
			if v.FrameH == 0 {
				v.FrameH = 360
			}
		}
		if bl.Type == "dashboard" {
			// Sicht der betrachtenden Person, bei jedem Aufbau geprüft: ohne Sicht nur ein Hinweis, nie Daten
			v.Dash = h.dashBlockState(r, bl.Config, loggedIn)
			v.FrameH = dashBlockHeight(bl.Config)
		}
		if bl.Type == "dokumente" {
			v.Doc = h.docViewFor(ctx, bl.Config, 420)
			if !loggedIn { // Gäste öffnen die Datei nur über ihren Leitstand (display_docs.go), nie über /uploads
				guestDocURLs(&v.Doc, board.Slug)
			}
		}
		if bl.Type == "links" {
			for _, slug := range strings.Split(bl.Config["boards"], ",") {
				for _, o := range data.Boards {
					if o.Slug == slug && o.ID != board.ID {
						v.Links = append(v.Links, o)
					}
				}
			}
		}
		data.Blocks = append(data.Blocks, v)
	}
	h.loadDefaults(ctx) // Farbton für Erledigtes (done_tint.go)
	if err := tmpl.ExecuteTemplate(w, "global_dashboard.gohtml", data); err != nil {
		http.Error(w, "Dashboard konnte nicht gerendert werden", http.StatusInternalServerError)
	}
}

// renderLeitstandHidden: Seite für Gäste, die den Leitstand von hier nicht sehen dürfen – Hintergrundbild der
// Anmeldeseite (falls hochgeladen) und in der Mitte nur ein Feld mit Text und Anmelde-Link.
func (h *Handler) renderLeitstandHidden(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusForbidden)
	lang := h.requestLang(r)
	b, bg := h.branding(), ""
	// die Adresse ist auf einen einfachen Dateinamen unter /uploads/branding/ geprüft (loginBGURL)
	if u := loginBGURL(b.LoginBG); u != "" {
		bg = fmt.Sprintf(`body{background:linear-gradient(color-mix(in srgb,black %d%%,transparent),color-mix(in srgb,black %d%%,transparent)),url("%s") center/cover no-repeat fixed}`,
			b.LoginBGDim, b.LoginBGDim, u)
		if b.LoginBGFit { // ganz sichtbar: eigene Ebene, damit nur das Bild dunkler wird und die Ränder die Grundfarbe behalten
			bg = fmt.Sprintf(`body::before{content:"";position:fixed;inset:0;z-index:-1;background:url("%s") center/contain no-repeat;filter:brightness(calc(100%% - %d%%))}`, u, b.LoginBGDim)
		}
	}
	fmt.Fprintf(w, `<!DOCTYPE html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>`+
		`<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font:16px system-ui,sans-serif;background:#f5f6f7;color:#223;text-align:center}`+
		`.box{box-sizing:border-box;max-width:min(32rem,calc(100vw - 32px));padding:32px;background:#fff;border-radius:16px;box-shadow:0 8px 24px rgba(0,0,0,.25)}`+
		`.box p{margin:0 0 20px}a{color:inherit}`+
		`@media(prefers-color-scheme:dark){body{background:#1b1d20;color:#e6e8ea}.box{background:#25282c}}%s</style></head>`+
		`<body><main class="box"><p>%s</p><a href="/login">%s</a></main></body></html>`,
		html.EscapeString(lang), html.EscapeString(tr(lang, "Leitstand")), bg, html.EscapeString(tr(lang, msgBoardLogin)), html.EscapeString(tr(lang, "Anmelden")))
}

// sessionRowHeight: Zeilenhoehe der angemeldeten Person (appearance.go),
// sonst 100 %. Der Leitstand liegt ausserhalb von authMiddleware.
func (h *Handler) sessionRowHeight(r *http.Request, loggedIn bool) int {
	row := 0
	if u := h.sessionUser(r); loggedIn && u != nil && h.db != nil {
		_ = h.db.QueryRow(r.Context(), `SELECT ui_row FROM users WHERE id = $1::uuid`, u.ID).Scan(&row)
	}
	if !validRow(row) {
		row = defaultRow
	}
	return row
}

// globalDashboardTemplate: Leitstand-Seite mit den gemeinsamen Widgets (u. a.
// Erstellungs-Assistent und Assistenten-Optik) und den Template-Funktionen.
func (h *Handler) globalDashboardTemplate(r *http.Request) (*template.Template, error) {
	var t *template.Template
	if h.tmpl != nil {
		c, err := h.tmpl.Clone()
		if err != nil {
			return nil, err
		}
		t = bindLang(c, h.requestLang(r))
	} else {
		var err error
		if t, err = parsePages(template.New("global").Funcs(TemplateFuncs()), "widgets/*.gohtml"); err != nil {
			return nil, err
		}
	}
	return parsePages(t, "global_dashboard.gohtml")
}

// GlobalDashboardSettingsWeb speichert die Ueberschrift/den Untertitel
// des angezeigten Leitstands (Tabelle leitstaende) – gilt fuer alle
// Betrachter, auch nicht angemeldete.
func (h *Handler) GlobalDashboardSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canEditGlobalDashboardHeading(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = globalDashboardDefaultTitle
	}
	if len([]rune(title)) > 120 {
		http.Error(w, "Überschrift darf höchstens 120 Zeichen lang sein", http.StatusBadRequest)
		return
	}
	subtitle := strings.TrimSpace(r.FormValue("subtitle"))
	if len([]rune(subtitle)) > 200 {
		http.Error(w, "Untertitel darf höchstens 200 Zeichen lang sein", http.StatusBadRequest)
		return
	}
	// Überschrift des angezeigten Leitstands (?b=, sonst Standard)
	board := h.defaultLeitstand(r.Context())
	if b := h.boardBySlug(r, r.FormValue("b")); b != nil {
		board = b
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE leitstaende SET name = $1, subtitle = $2, updated_at = NOW() WHERE slug = $3`,
		title, subtitle, board.Slug); err != nil {
		http.Error(w, "Überschrift konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) GlobalDashboardData(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	data := GlobalDashboardData{
		Items:          make([]GlobalBoardItem, 0),
		Workers:        make([]UserOption, 0),
		Infrastructure: make([]UserOption, 0),
		Actors:         make([]UserOption, 0),
		GanttItems:     h.buildDashboardGantt(ctx, time.Now()),
	}
	if data.GanttItems == nil {
		data.GanttItems = make([]GanttItem, 0)
	}
	// Ohne Anmeldung (Sicherheitspaket 2): nur dort, wo die Tafel für Gäste sichtbar ist (Firmennetz;
	// von außen nur mit Schalter), und gekürzt – Titel, Anlage, Status, Priorität, keine Namen.
	guest := h.sessionUser(r) == nil
	if guest && h.boardGuestMode(r) == "none" {
		data.GanttItems = data.GanttItems[:0]
		data.Place, data.PlaceText = true, tr(h.requestLang(r), msgBoardLogin)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(data)
		return
	}
	data.Guest = guest
	if guest { // Gäste: keine Vorgangsnummern
		for i := range data.GanttItems {
			data.GanttItems[i].Number = ""
		}
	}

	rows, err := h.db.Query(ctx, `
		SELECT item.id, item.ref_type, item.number, item.title, item.description, item.status, COALESCE(latest.action, ''), item.priority,
		       item.due_date, item.assignee, item.creator, item.created_at, item.detail_url, COALESCE(item.infrastructure_id::text, ''),
		       item.done
		FROM (`+boardItemUnion(
		"(f.status IN ('detected', 'analyzing', 'in_progress', 'pending') OR "+solvedRecentCond("f.")+") AND f.archived_at IS NULL",
		"(t.status IN ('open', 'in_progress', 'pending') OR "+solvedRecentCond("t.")+") AND t.archived_at IS NULL",
		"m.status IN ('open', 'in_progress', 'pending') AND m.archived_at IS NULL",
		"t.status IN ('open', 'in_progress', 'pending') AND t.archived_at IS NULL")+`
		) item
		LEFT JOIN LATERAL (
			SELECT action FROM global_dashboard_actions a
			WHERE a.ref_type = item.ref_type AND a.ref_id = item.id::uuid
			ORDER BY a.created_at DESC LIMIT 1
		) latest ON true
		ORDER BY item.done, `+urgency.OrderBy("item.priority", "NULLIF(item.due_date, '')::date", "item.created_at", "item.id"))
	if err != nil {
		log.Error().Err(err).Msg("leitstand: /global/data hauptabfrage fehlgeschlagen")
		http.Error(w, "Aufgaben konnten nicht geladen werden", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	// Leitstand (?b=): Vorgangsarten und Zuordnung zu Abteilung/Gruppe
	board := h.resolveLeitstand(r)
	if slug := r.URL.Query().Get("b"); slug != "" {
		if b := h.boardBySlug(r, slug); b != nil {
			board = b
		}
	}
	if !guest {
		data.LabWarnings = h.boardLabWarnings(r, board)
	}
	boardIDs := h.boardAllowedIDs(ctx, board)
	boardShows := func(kind, id string) bool { return boardShowsKind(board, boardIDs, kind, id) }
	gantt := data.GanttItems[:0]
	for _, g := range data.GanttItems {
		if boardShows(g.RefType, g.ID) {
			gantt = append(gantt, g)
		}
	}
	data.GanttItems = gantt
	// Abteilungsrechte und Bau-Sperre: für angemeldete, eingeschränkte Personen. Die öffentliche
	// Tafel ohne Anmeldung hat keine Abteilungsgrenze, aber die leere Person: Vorgänge an Anlagen
	// im Bau fallen weg (Projektmodus B1, Schlusskorrektur C2).
	var scopeIDs map[string]*idSight
	uid, role := "", ""
	sightCtx := ctx // handelnde Person: die Stammabteilung eines Administrators gilt auch auf der Tafel
	if u := h.sessionUser(r); u != nil {
		uid, role, sightCtx = u.ID, string(u.Role), adminActorCtx(r, u)
	}
	sc := h.deptScopeFor(sightCtx, uid, role)
	if guest {
		data.LabHints = h.boardLabHints(ctx, board, sc)
	}
	if sc != nil {
		scopeIDs = map[string]*idSight{
			"fault": h.allowedIDsFor(ctx, sc, "fault"), "ticket": h.allowedIDsFor(ctx, sc, "ticket"),
			"maintenance": h.allowedIDsFor(ctx, sc, "maintenance_task"), "task": h.allowedIDsFor(ctx, sc, "task"),
		}
		data.GanttItems = h.scopeGantt(ctx, sc, data.GanttItems)
	}
	// Vorlauf: eine Wartung gilt ab „anstehend ab“ (am Auftrag, Vorlauf in Arbeitstagen) als anstehend
	upcomingFrom := map[string]time.Time{}
	if lrows, err := h.db.Query(ctx, `SELECT mt.id::text, COALESCE(mt.upcoming_from, mt.due_date::date) FROM maintenance_tasks mt
		WHERE mt.status = 'open'`); err == nil {
		for lrows.Next() {
			var id string
			var d time.Time
			if lrows.Scan(&id, &d) == nil {
				upcomingFrom[id] = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
			}
		}
		lrows.Close()
	}
	today := time.Now()
	for rows.Next() {
		var item GlobalBoardItem
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.TypeKey, &item.Number, &item.Title, &item.Description, &item.Status, &item.LastAction, &item.Priority,
			&item.DueDate, &item.Assignee, &item.Creator, &createdAt, &item.DetailURL, &item.InfrastructureID, &item.Done); err != nil {
			log.Error().Err(err).Msg("leitstand: /global/data zeile lesen fehlgeschlagen")
			http.Error(w, "Aufgaben konnten nicht gelesen werden", http.StatusInternalServerError)
			return
		}
		if scopeIDs != nil {
			if !scopeIDs[item.TypeKey].OK(item.ID) {
				continue
			}
		}
		if !boardShows(item.TypeKey, item.ID) {
			continue
		}
		if guest { // Gäste: keine Vorgangsnummer, keine Beschreibung, keine Namen
			item.Number, item.Description, item.Assignee, item.Creator = "", "", "", ""
		}
		item.StatusKey = item.Status
		item.Status = globalStatusLabel(item.Status)
		item.Type = globalTypeLabel(item.TypeKey)
		if item.TypeKey == "maintenance" && item.StatusKey == "open" {
			if up, ok := upcomingFrom[item.ID]; ok {
				item.Upcoming = up.After(today)
			}
		}
		if item.TypeKey == "task" && !item.Done && len(item.DueDate) >= 10 {
			if d, err := time.ParseInLocation("2006-01-02", item.DueDate[:10], time.Local); err == nil {
				item.Later = taskIsLater(d, today)
			}
		}
		data.Items = append(data.Items, item)
	}
	if err := rows.Err(); err != nil {
		log.Error().Err(err).Msg("leitstand: /global/data zeilen-iteration fehlgeschlagen")
		http.Error(w, "Aufgaben konnten nicht gelesen werden", http.StatusInternalServerError)
		return
	}
	var waiting []string
	for _, it := range data.Items {
		if it.StatusKey == waitStatus {
			waiting = append(waiting, it.ID)
		}
	}
	marks, late := h.waitMarks(ctx, waiting), h.maintLate(ctx, waiting)
	for i := range data.GanttItems {
		_, wait := marks[data.GanttItems[i].ID]
		data.GanttItems[i].Waiting = wait && !late[data.GanttItems[i].ID]
	}
	for i := range data.Items {
		data.Items[i].Late = late[data.Items[i].ID]
		if until, ok := marks[data.Items[i].ID]; ok {
			data.Items[i].Wait, data.Items[i].WaitDue = waitBadge(ctxLang(ctx), until, time.Now())
		}
	}
	h.boardPauseFlags(ctx, data.Items, marks)

	placeOK, _ := h.boardPlaceOK(r)
	userRows, err := h.db.Query(ctx, `SELECT id::text, first_name, last_name, COALESCE(department, '') FROM users WHERE active = true AND is_system_user = false ORDER BY last_name, first_name`)
	if err != nil {
		log.Error().Err(err).Msg("leitstand: /global/data mitarbeiter-abfrage fehlgeschlagen")
		http.Error(w, "Mitarbeiter konnten nicht geladen werden", http.StatusInternalServerError)
		return
	}
	defer userRows.Close()
	for userRows.Next() {
		var id, firstName, lastName, dept string
		if err := userRows.Scan(&id, &firstName, &lastName, &dept); err != nil {
			http.Error(w, "Mitarbeiter konnten nicht gelesen werden", http.StatusInternalServerError)
			return
		}
		name := strings.TrimSpace(firstName + " " + lastName)
		if guest { // Gäste: nur Instandhaltung/IT, gekürzt („Michael S.“), und nur an Orten mit Karte
			if !placeOK || !isGlobalBoardDepartment(dept) {
				continue
			}
			name = guestShortName(name)
		}
		data.Workers = append(data.Workers, UserOption{ID: id, Name: name})
	}
	if err := userRows.Err(); err != nil {
		http.Error(w, "Mitarbeiter konnten nicht gelesen werden", http.StatusInternalServerError)
		return
	}
	data.Workers = h.markTeam(ctx, data.Workers) // "Alle Abteilungen anzeigen" am Zuweisen-Feld

	// Wer handelt und wer meldet: die Person im Token (angemeldet, Kurzsitzung), sonst die Karte an einem
	// erlaubten Ort, die Auswahl nur mit der Rückfall-Einstellung, sonst Hinweis „anmelden“.
	if self := h.boardSelf(r); self != nil {
		data.Self = true
		data.SelfName = strings.TrimSpace(self.FirstName + " " + self.LastName)
	} else if h.boardPickAllowed(r) {
		data.Actors = h.boardActors(ctx)
	} else if ok, why := h.boardPlaceOK(r); !ok {
		data.Place, data.PlaceText = true, tr(h.requestLang(r), boardPlaceText(why))
	}
	switch u := h.sessionUser(r); {
	case u != nil && !u.IsSystemUser && u.Active:
		data.ReporterMode, data.SelfName = "self", strings.TrimSpace(u.FirstName+" "+u.LastName)
	case h.boardPickAllowed(r):
		data.ReporterMode = "pick"
	case placeOK:
		data.ReporterMode = "card"
	default:
		data.ReporterMode = "login"
	}

	// Anlagen im Bau, die die Person nicht sehen darf, fehlen samt Unteranlagen (Gäste: leere Person)
	infraLock, infraArgs := sightLockExpr(sc, "tree.id", 0)
	if infraLock != "" {
		infraLock = " WHERE " + infraLock
	}
	infraRows, err := h.db.Query(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, name::text AS path
			FROM infrastructure WHERE parent_id IS NULL AND active = true
			UNION ALL
			SELECT i.id, tree.path || ' › ' || i.name
			FROM infrastructure i JOIN tree ON i.parent_id = tree.id
			WHERE i.active = true
		)
		SELECT id::text, path FROM tree`+infraLock+` ORDER BY path`, infraArgs...)
	if err != nil {
		http.Error(w, "Infrastruktur konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}
	defer infraRows.Close()
	for infraRows.Next() {
		var id, path string
		if err := infraRows.Scan(&id, &path); err != nil {
			http.Error(w, "Infrastruktur konnte nicht gelesen werden", http.StatusInternalServerError)
			return
		}
		data.Infrastructure = append(data.Infrastructure, UserOption{ID: id, Name: path})
	}
	if err := infraRows.Err(); err != nil {
		http.Error(w, "Infrastruktur konnte nicht gelesen werden", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		return
	}
}

// isGlobalBoardDepartment entscheidet, wer das Leitstand-Terminal per
// RFID-Karte tatsaechlich bedienen darf (Annehmen/Fertig/Verwerfen/
// Warten) - bewusst weiterhin auf Instandhaltung/IT beschraenkt, anders
// als die Zuweisung selbst (die aktuell noch fuer alle Mitarbeiter offen
// ist, siehe GlobalDashboardData).
func isGlobalBoardDepartment(department string) bool {
	if strings.Contains(strings.ToLower(department), "instandhaltung") {
		return true
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(department), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if word == "it" || word == "informationstechnik" {
			return true
		}
	}
	return false
}

// boardItemUnion: offene Vorgänge aller vier Arten in einer Form (Leitstand und Widget
// „Offene Vorgänge“ der Startseite, dashboard_view.go). Die Bedingungen je Art (Aliasse
// f, t, m, t) gibt der Aufrufer vor; die Sicht prüft er selbst.
func boardItemUnion(faultWhere, ticketWhere, maintWhere, taskWhere string) string {
	return `
			SELECT f.id::text AS id, 'fault'::text AS ref_type, ` + vorgnr.SQL(vorgnr.Stoerung, "f") + ` AS number, f.title, COALESCE(f.description, '') AS description, f.status::text AS status,
			       f.severity::text AS priority, COALESCE(f.due_date::date::text, '') AS due_date,
			       COALESCE(u.first_name || ' ' || u.last_name, g.name, '') || ` + assigneeMoreSQL("fault", "f") + ` AS assignee,
			       COALESCE((SELECT cu.first_name || ' ' || cu.last_name FROM users cu WHERE cu.id = f.created_by), '') AS creator,
			       f.created_at, '/faults/' || f.id::text AS detail_url, f.infrastructure_id,
			       f.status::text IN ('resolved', 'closed') AS done
			FROM faults f LEFT JOIN users u ON u.id = f.assigned_to LEFT JOIN user_groups g ON g.id = f.assigned_group_id
			WHERE ` + faultWhere + `
			UNION ALL
			SELECT t.id::text, 'ticket', ` + vorgnr.SQL(vorgnr.Ticket, "t") + `, t.title, COALESCE(t.description, ''), t.status::text, t.priority::text,
			       COALESCE(t.due_date::date::text, ''),
			       COALESCE(u.first_name || ' ' || u.last_name, g.name, '') || ` + assigneeMoreSQL("ticket", "t") + `,
			       COALESCE((SELECT cu.first_name || ' ' || cu.last_name FROM users cu WHERE cu.id = t.created_by), ''),
			       t.created_at, '/tickets/' || t.id::text, t.infrastructure_id, t.status::text IN ('resolved', 'closed')
			FROM tickets t LEFT JOIN users u ON u.id = t.assigned_to LEFT JOIN user_groups g ON g.id = t.assigned_group_id
			WHERE ` + ticketWhere + `
			UNION ALL
			SELECT m.id::text, 'maintenance', ` + vorgnr.SQL(vorgnr.Wartung, "m") + `, m.title, COALESCE(m.description, ''), m.status::text, m.priority::text,
			       m.due_date::date::text,
			       COALESCE(u.first_name || ' ' || u.last_name, g.name, '') || ` + assigneeMoreSQL("maintenance_task", "m") + `,
			       COALESCE((SELECT cu.first_name || ' ' || cu.last_name FROM users cu WHERE cu.id = m.created_by), ''),
			       m.created_at, '/maintenance/tasks/' || m.id::text, m.infrastructure_id, false
			FROM maintenance_tasks m LEFT JOIN users u ON u.id = m.assigned_to LEFT JOIN user_groups g ON g.id = m.assigned_group_id
			WHERE ` + maintWhere + `
			UNION ALL
			SELECT t.id::text, 'task', ` + vorgnr.SQL(vorgnr.Aufgabe, "t") + `, t.title, COALESCE(t.description, ''), t.status::text, t.priority::text,
			       COALESCE(t.due_date::text, ''),
			       COALESCE((SELECT au.first_name || ' ' || au.last_name FROM users au WHERE au.id = t.assigned_to),
			           (SELECT g.name FROM user_groups g WHERE g.id = t.assigned_group_id), '') || ` + assigneeMoreSQL("task", "t") + `,
			       COALESCE((SELECT cu.first_name || ' ' || cu.last_name FROM users cu WHERE cu.id = t.created_by), ''),
			       t.created_at, '/tasks/' || t.id::text, t.infrastructure_id, false
			FROM tasks t
			WHERE ` + taskWhere
}

func globalStatusLabel(status string) string {
	labels := map[string]string{
		"open": "Offen", "detected": "Erkannt", "analyzing": "In Analyse",
		"in_progress": "In Arbeit", "pending": "Wartet", "resolved": "Erledigt",
		"closed": "Geschlossen", "done": "Erledigt", "skipped": "Übersprungen",
	}
	if label, ok := labels[status]; ok {
		return label
	}
	return status
}

func globalTypeLabel(refType string) string {
	labels := map[string]string{
		"fault": "Störung", "ticket": "Ticket", "maintenance": "Wartung", "task": "Aufgabe",
	}
	return labels[refType]
}
