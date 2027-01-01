package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"pdh/internal/core/assignees"
	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/pkg/appsettings"
)

// Arbeitsbereich fuer Tickets, Stoerungen, Aufgaben und Wartungen – aufgebaut
// wie der KVP (kvp.go):
//
//	Dashboard  Kennzahlen des Jahres, Ablauf nach Status, 12-Monats-Verlauf,
//	           Anlagen, Bearbeitende, „Braucht Aufmerksamkeit“
//	Vorgaenge  Filter-Chips mit Anzahl (Alle offenen · Meine · Ohne Zuweisung ·
//	           je Status · Ueberfaellig · Archiv), Suche, Mehrfachauswahl
//	Board      Kanban nach Status, rechts die zuletzt erledigten
//	Regeln     Regeln des Moduls, Standard-Frist, Broker
//
// Die Wartung zeigt zusaetzlich Jahresplan, Plaene, Rundgaenge und Checklisten
// (maintenance_web.go); ihr Archiv mit Checklisten bleibt dort.

type workStatus struct{ Key, Label, Icon, Hint string }

type workKind struct {
	Key, Module, Table, Base, Detail, Page, Title, Context string
	Label, Plural, Items, Icon, DoLabel, DoIcon, PrioExpr  string
	ClosedExpr, DueKey, BrokerColumn                       string
	OpenStatuses, DoneStatuses                             []string
	Flow                                                   []workStatus // offene Status = Board-Spalten
	Rules                                                  []template.HTML
	// Optionale Bestandteile: Standard (false/leer) = wie Tickets, Störungen, Aufgaben und Wartung.
	NoPrio, NoDue, NoBroker, NoCompletion bool   // keine Priorität / Fälligkeit / Broker / Abschluss-Assistent
	DoPath                                string // statt des Assistenten: POST auf DoPath, {id} = ID des Vorgangs (Knopf DoLabel)
	// SQL-Ausdrücke je Spalte; leer = r.title, r.description, r.due_date, r.resolution, r.root_cause, r.assigned_group_id
	TitleExpr, DescExpr, DueExpr, ResolutionExpr, RootCauseExpr, GroupExpr string
}

// src ist die Quelle der Vorgänge im Brett: meist die Tabelle selbst. Bei
// Rüstzeiten nur die Art „Rüsten“ – Ordnung & Sauberkeit erscheint nicht im
// Vorgangsbrett. Aufrufer hängen den Alias r an.
func (k workKind) src() string {
	if k.Key == "setup" {
		return "(SELECT * FROM setup_times WHERE kind = 'setup')"
	}
	return k.Table
}

var workKinds = map[string]workKind{
	"ticket": {Key: "ticket", Module: "ticket", Table: "tickets", Base: "/tickets", Detail: "/tickets/", Page: "tickets",
		Title: "Tickets", Context: "Kritische Tickets", Label: "Ticket", Plural: "Tickets", Items: "Tickets",
		DoLabel: "Abschließen", DoIcon: "ti-circle-check", PrioExpr: "r.priority::text", TitleExpr: vorgnr.SQLTitle(vorgnr.Ticket, "r", "r.title"),
		ClosedExpr: "COALESCE(r.resolved_at, r.archived_at, r.updated_at)", DueKey: appsettings.KeyDefaultDueDaysTicket, BrokerColumn: "broker_tickets",
		OpenStatuses: []string{"open", "in_progress", "pending"}, DoneStatuses: []string{"resolved", "closed"},
		Flow: []workStatus{{"open", "Offen", "ti-circle", "neu, noch nicht begonnen"}, {"in_progress", "In Arbeit", "ti-tool", "wird bearbeitet"},
			{"pending", "Wartet", "ti-hourglass", "auf Teile, Rückmeldung …"}},
		Rules: []template.HTML{
			"<b>Ein Anliegen, ein Ticket.</b> Titel sagt was, die Beschreibung wo und seit wann.",
			"<b>Immer mit Anlage</b>, wenn es um ein Gerät oder einen Bereich geht – sonst fehlt es in der Anlagen-Historie.",
			"<b>Ohne Zuständigen geht es an die Broker.</b> Sie weisen über die Seite „Zuweisung“ zu.",
			"<b>Status aktuell halten:</b> In Arbeit, sobald jemand dran ist; Wartet nur mit Grund im Kommentar.",
			"<b>Absprachen gehören ins Ticket</b> (Kommentare) – so sehen alle Beteiligten den Stand.",
			"<b>Abschließen über den Assistenten:</b> Lösung, Zeit, Material und wer dabei war.",
		}},
	"fault": {Key: "fault", Module: "fault", Table: "faults", Base: "/faults", Detail: "/faults/", Page: "faults",
		Title: "Störungen", Context: "Copilot-Analysen", Label: "Störung", Plural: "Störungen", Items: "Störungen",
		DoLabel: "Beheben", DoIcon: "ti-tool", PrioExpr: "r.severity::text", TitleExpr: vorgnr.SQLTitle(vorgnr.Stoerung, "r", "r.title"),
		ClosedExpr: "COALESCE(r.resolved_at, r.archived_at, r.updated_at)", DueKey: appsettings.KeyDefaultDueDaysFault, BrokerColumn: "broker_faults",
		OpenStatuses: []string{"detected", "analyzing", "in_progress", "pending"}, DoneStatuses: []string{"resolved", "closed"},
		Flow: []workStatus{{"detected", "Erkannt", "ti-alert-triangle", "frisch gemeldet"}, {"analyzing", "Analysiert", "ti-brain", "Ursache wird gesucht"},
			{"in_progress", "In Bearbeitung", "ti-tool", "wird behoben"}, {"pending", "Wartet", "ti-hourglass", "auf Teile, Fremdfirma …"}},
		Rules: []template.HTML{
			"<b>Sicherheit zuerst.</b> Gefahr für Personen: Anlage sichern, dann melden.",
			"<b>Sofort melden – mit Anlage und Symptomen.</b> Je genauer, desto besser passen die ähnlichen Fälle.",
			"<b>Ähnliche Fälle und Copilot nutzen</b>, bevor gesucht wird – vielleicht ist die Lösung schon bekannt.",
			"<b>Schweregrad ehrlich wählen:</b> kritisch nur bei Stillstand oder Gefahr.",
			"<b>Ursache und Lösung festhalten.</b> Ohne Ursache kommt die Störung wieder.",
			"<b>Wiederkehrende Störungen</b> werden zum KVP-Vorschlag oder zum Wartungsplan.",
		}},
	"task": {Key: "task", Module: "task", Table: "tasks", Base: "/tasks", Detail: "/tasks/", Page: "tasks",
		Title: "Aufgaben", Context: "Aufgaben", Label: "Aufgabe", Plural: "Aufgaben", Items: "Aufgaben",
		DoLabel: "Erledigen", DoIcon: "ti-circle-check", PrioExpr: "r.priority::text", TitleExpr: vorgnr.SQLTitle(vorgnr.Aufgabe, "r", "r.title"),
		ClosedExpr: "COALESCE(r.resolved_at, r.archived_at, r.updated_at)", DueKey: appsettings.KeyDefaultDueDaysTask, BrokerColumn: "broker_tasks",
		OpenStatuses: []string{"open", "in_progress", "pending"}, DoneStatuses: []string{"resolved", "closed"},
		Flow: []workStatus{{"open", "Offen", "ti-circle", "noch nicht begonnen"}, {"in_progress", "In Arbeit", "ti-tool", "wird erledigt"},
			{"pending", "Wartet", "ti-hourglass", "blockiert"}},
		Rules: []template.HTML{
			"<b>Wer macht was bis wann?</b> Jede Aufgabe hat Zuständige und einen Termin.",
			"<b>Eine verantwortliche Person</b> steht dafür gerade, auch wenn mehrere mitarbeiten.",
			"<b>Größeres gehört in ein Projekt</b> – dort sieht man Fortschritt und Überfälliges auf einen Blick.",
			"<b>Termine realistisch setzen</b> und lieber früh verschieben als still überziehen.",
			"<b>Erledigen über den Assistenten:</b> Was wurde gemacht, wie lange, wer war dabei.",
		}},
	"maintenance": {Key: "maintenance", Module: "maintenance_task", Table: "maintenance_tasks", Base: "/maintenance", Detail: "/maintenance/tasks/", Page: "maintenance",
		Title: "Wartung", Context: "Anstehend", Label: "Wartung", Plural: "Wartungen", Items: "Aufträge",
		DoLabel: "Durchführen", DoIcon: "ti-player-play", PrioExpr: "r.priority::text", TitleExpr: vorgnr.SQLTitle(vorgnr.Wartung, "r", "r.title"),
		ClosedExpr: "COALESCE(r.completed_at, r.updated_at)", DueKey: appsettings.KeyDefaultDueDaysMaintenance, BrokerColumn: "broker_maintenance",
		OpenStatuses: []string{"open", "in_progress", "pending"}, DoneStatuses: []string{"done"},
		Flow: []workStatus{{"open", "Anstehend", "ti-calendar-event", "im Vorlauf oder fällig"}, {"in_progress", "In Arbeit", "ti-tool", "Checkliste läuft"},
			{"pending", "Wartet", "ti-hourglass", "auf Teile, Stillstand …"}},
		Rules: []template.HTML{
			"<b>Wiederkehrendes gehört in einen Plan</b>, nicht in Einzelaufträge – der Plan legt den nächsten Auftrag selbst an.",
			"<b>Der Vorlauf zählt:</b> Aufträge erscheinen, sobald ihr Vorlauf beginnt – dann einplanen.",
			"<b>Checkliste vollständig ausfüllen</b>, Messwerte mit Einheit; Abweichungen mit Foto und Bemerkung.",
			"<b>Abweichung heißt handeln:</b> Störung oder Ticket direkt aus dem Auftrag anlegen.",
			"<b>Überspringen nur mit Grund</b> – er steht im Archiv.",
			"<b>Das Protokoll (PDF) ist der Nachweis</b> – es entsteht beim Abschluss automatisch.",
		}},
	// Rüstzeiten (internal/modules/ruesten): ohne Priorität, Termin, Broker und Abschluss-Assistent;
	// beendet wird mit einem Knopf (DoPath), der Titel entsteht aus Nummer und Tastenname.
	"setup": {Key: "setup", Module: "setup", Table: "setup_times", Base: "/setup", Detail: "/setup/", Page: "setup",
		Title: "Rüstzeiten", Context: "Laufende Rüstzeiten", Label: "Rüstzeit", Plural: "Rüstzeiten", Items: "Rüstzeiten",
		DoLabel: "Beenden", DoIcon: "ti-player-stop", DoPath: "/setup/{id}/finish-web", PrioExpr: `''`,
		NoPrio: true, NoDue: true, NoBroker: true, NoCompletion: true,
		TitleExpr: `'RZ-' || lpad(r.number::text, greatest(4, length(r.number::text)), '0') || ' · ' || COALESCE(NULLIF(r.button_name, ''), (SELECT sr.name FROM setup_reasons sr WHERE sr.id = r.reason_id), '')`, DescExpr: `r.note`, DueExpr: `NULL::timestamptz`,
		GroupExpr: `NULL::uuid`, ResolutionExpr: `''`, RootCauseExpr: `''`,
		ClosedExpr:   "r.ended_at",
		OpenStatuses: []string{"running"}, DoneStatuses: []string{"done", "fault"},
		Flow: []workStatus{{"running", "Rüsten", "", "läuft"}},
		Rules: []template.HTML{
			"Fertig drücken, sobald die Anlage wieder produziert.",
			"Den richtigen Grund wählen – er zählt für die Auswertung.",
			"Nach Höchstdauer und Karenzzeit geht eine Störmeldung an die Instandhaltung.",
		}},
}

// exprOr: Ausdruck der Art, sonst der Standard.
func exprOr(expr, def string) string {
	if expr != "" {
		return expr
	}
	return def
}

// statusText: Beschriftung eines Status; Rüstzeiten haben eigene Wörter.
func (k workKind) statusText(s string) string {
	if k.Key == setupRef {
		return setupStatusText(s)
	}
	return statusLabel(s)
}

// DoURL: Adresse des Knopfes DoLabel für den Vorgang id (in DoPath steht {id}).
func (k workKind) DoURL(id string) string { return strings.ReplaceAll(k.DoPath, "{id}", id) }

// quotedList: 'a','b' für IN (…) aus festen Statuswerten der Art.
func quotedList(vals []string) string { return "'" + strings.Join(vals, "','") + "'" }

type workCard struct {
	ID, Title, Description, InfraID, InfraName, InfraPath, ProjectID, ProjectName string
	Due, Status, StatusLabel, StatusClass                                         string
	Priority, PriorityLabel, PriorityClass, PriorityDot, Who                      string
	Overdue, DueNow, Unassigned, New, Mine, Upcoming                              bool // DueNow: faellig bis heute
	Planned                                                                       bool // geplant in produktionsfreier Zeit (record_planned.go)
	// Wartet (wait.go): Zeile „Wiedervorlage 23.12.“ bzw. „ohne Wiedervorlage“, Termin erreicht
	WaitText, WaitReason string
	WaitDue              bool
	Paused               bool       // Wartung unterbrochen (maint_pause_view.go); WaitText nennt es dann
	waitUntil            *time.Time // Termin der Wiedervorlage
	CreatedAgo           string
	dueAt, createdAt     time.Time   // für die Dringlichkeit (internal/core/urgency); dueAt leer = ohne Termin
	Origin               string      // Herkunft (Tickets, Störungen; record_origin.go)
	OriginLogo           *OriginLogo // Logo des Abgleich-Profils (sync_logo.go; nil = keins)
	// Board per Ziehen (work_move.go): Movable = Karte lässt sich ziehen,
	// MoveDirect = ohne Abfrage verschieben (Recht work.board_move am Vorgang).
	// Movable ohne MoveDirect: eigener Vorgang, der Assistent fragt nach.
	Movable, MoveDirect bool
	Last                *workLast // neueste Mitteilung oder Maßnahme (work_last.go)
	// Done: gelöst bzw. erledigt – grün hinterlegt, ohne Aktionen für Offene, zählt
	// nicht als offen. Closed, Resolution, RootCause: „Erledigt“ und „Archiv“.
	Done                          bool
	Closed, Resolution, RootCause string
	Recent                        bool // gerade gelöst, in der offenen Ansicht (workSolved)
	// Knöpfe in der obersten Zeile der Listenzeile (work_row_acts.go): rowBtnNone | rowBtnOn | rowBtnOff
	RowDone, RowAssign int
}

type workChip struct {
	Key, Label, Icon, URL string
	Count                 int
	Active                bool
}

type workKPI struct{ Label, Value, Sub, Class, URL string }

type workBar struct {
	Label, Icon, Class, URL string
	Count, Pct              int
}

type workMonth struct {
	Label                          string
	Created, Done, HCreated, HDone int
}

type workDash struct {
	Year, PrevYear, NextYear int
	KPIs                     []workKPI
	Funnel                   []workBar
	Months                   []workMonth
	SumCreated, SumDone      int
	Infra, People            []workBar
	Attention                []workCard
}

type workCol struct {
	workStatus
	Cards []workCard
	More  int
}

type workLink struct{ Key, Href, Icon, Label string }

type workArchive struct {
	Q, Infra, From, To string
	Total, Page, Pages int
	PrevURL, NextURL   string
	Filtered           bool
	Rows               []workCard  // dieselbe Zeile wie in der offenen Liste (wa-row)
	Groups             []workGroup // nach Anlage gruppiert (?group=infra)
}

// workArea: alles, was die Reiter brauchen (auch in maintenance.gohtml eingebettet).
type workArea struct {
	Kind                         workKind
	Tab, Chip                    string
	Chips                        []workChip
	Items                        []workCard
	Groups                       []workGroup // Liste nach Anlage gruppiert (?group=infra)
	Group                        string
	AllURL                       string // Liste ohne Anlagenfilter
	GroupFlatURL                 string // Liste ohne Gruppierung
	GroupInfraURL                string // Liste nach Infrastruktur gruppiert
	Q, Prio, Infra, Project      string
	InfraLabel                   string // Pfad der gefilterten Anlage (Knopf des Anlagenfilters)
	ProjectName                  string
	Filtered                     bool
	InfraOptions, ProjectOptions []UserOption
	Dash                         workDash
	Board                        []workCol
	RecentDone                   []workCard
	Archive                      workArchive
	InfraTree                    []infraTreeRow  // Baum links in der Liste (5.3)
	InfraSet                     map[string]bool // gewaehlte Anlage mit Unteranlagen
	Extra                        []workLink      // weitere Reiter (Wartung: Jahresplan …)
	ExtraActive                  string
	DueDays                      int
	ArchiveDays                  int // Tage bis zum automatischen Archivieren (0 = nie)
	Brokers                      string
	CanSettings                  bool
	// Board per Ziehen: MoveOK = die Art lässt sich verschieben (nicht Rüstzeiten),
	// CanMoveAll = Recht work.board_move irgendwo (Kästchen und Auswahl-Leiste).
	// MoveLimited = das Recht nur in einzelnen Abteilungen (Hinweis über dem Board).
	MoveOK, CanMoveAll      bool
	MoveLimited             bool
	Notice                  string
	OpenCount, OverdueCount int
	UnassignedCount         int
	// TreeMode: Liste im neuen Rahmen mit dem Baum links (work_tree.go) – ohne
	// alte Baumspalte, Vorschau und Chips im Inhalt.
	TreeMode bool
	// Sort: Wahl am Spaltenkopf (work_sort.go), sortQuery: Adresse der Liste dafür (nil = nicht sortierbar).
	Sort      workSort
	sortQuery url.Values
	// open/nodes: offene Vorgänge und Anlagenbaum der Anfrage, damit der Baum
	// (attachWorkTree) sie ohne zweiten Datenbankzugriff nutzt.
	open  []workCard
	nodes []InfraNodeView
	// solved: gerade gelöste (workSolved), einmal je Anfrage.
	solved       []workCard
	solvedLoaded bool
	// Zahlen der Chips „Erledigt“ und „Archiv“ (workCountClosed); ohne Zählung -1.
	doneN, archivedN int
	closedCounted    bool
}

type WorkBoardData struct {
	BaseData
	Area workArea
	// NoNew: der Knopf „Neu“ fehlt (Rüstzeiten ohne setup.edit)
	NoNew bool
}

// workRoute: Reiter und Chip aus der Adresse; alte Adressen (?view=, ?status=,
// ?unassigned=) fuehren in den passenden Chip.
// HighRow: Schweregrad/Priorität hoch oder kritisch – die Zeile bekommt die Farbe aus Server-Einstellungen → Erscheinungsbild (highrow_style.go).
func (c workCard) HighRow() bool { return c.Priority == "high" || c.Priority == "critical" }

// SevCls: Zeilenklassen nach Schweregrad/Priorität; erledigte Vorgänge sind grün, nie rot (sevRowClass, highrow_style.go).
func (c workCard) SevCls() string { return sevRowClass(c.Priority, c.Done) }

func workRoute(q url.Values) (tab, chip string) {
	switch t := q.Get("tab"); t {
	case "dashboard", "items", "board", "rules":
		tab = t
	}
	chip = q.Get("chip")
	if s := q.Get("status"); s != "" && chip == "" && tab != "board" {
		chip = "s:" + s
	}
	// view=archive/done nur als Vorgabe: ein ausdrücklicher Chip gewinnt (Blättern im
	// Wartungsarchiv schickt view=archive&chip=done – sonst spränge Seite 2 ins Archiv)
	switch q.Get("view") {
	case "archive":
		if chip == "" {
			chip = "archive"
		}
	case "done": // fruehere Adresse „Erledigt“
		if chip == "" {
			chip = "done"
		}
	case "due", "list":
		if tab == "" {
			tab = "items"
		}
	}
	switch {
	case q.Get("unassigned") == "1" || q.Get("free") == "1":
		chip = "free"
	case q.Get("unassigned") == "true":
		chip = "noproject"
	case q.Get("mine") == "1" && chip == "":
		chip = "mine"
	}
	if tab == "" {
		tab = "dashboard"
		for _, k := range []string{"q", "project", "infra", "prio", "tag", "page"} {
			if q.Get(k) != "" {
				tab = "items"
			}
		}
		if chip != "" {
			tab = "items"
		}
	}
	if tab == "items" && chip == "" {
		chip = "open"
	}
	return tab, chip
}

func prioRank(p string) int {
	switch p {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	}
	return 3
}

// WorkBoardPage: Arbeitsbereich fuer Tickets, Stoerungen und Aufgaben.
func (h *Handler) WorkBoardPage(w http.ResponseWriter, r *http.Request, kindKey string) {
	k := workKinds[kindKey]
	d := WorkBoardData{BaseData: h.baseData(r, k.Page, k.Title, k.Context)}
	d.Area = h.buildWorkAreaFrame(r, k, "", d.BaseData.NewFrame)
	d.NoNew = k.Key == setupRef && !h.setupCan(r, permSetupEdit, "")
	if k.Key == "task" {
		d.Area.Extra = []workLink{{"projects", "/projects", recordIcon("project"), "Projekte"}}
	}
	if d.BaseData.NewFrame && workExportWanted(r, &d.Area) { // Liste als CSV (Menüband „Liste“, nur neuer Rahmen)
		writeWorkCSV(w, k, d.Area.Items)
		return
	}
	h.attachWorkTree(r, &d.BaseData, k.Key, workSel{}, &d.Area) // nur im neuen Rahmen
	h.render(w, "work_board", d)
}

// buildWorkArea fuellt den gewaehlten Reiter; tab leer = aus der Adresse.
func (h *Handler) buildWorkArea(r *http.Request, k workKind, tab string) workArea {
	return h.buildWorkAreaFrame(r, k, tab, false)
}

// buildWorkAreaFrame wie buildWorkArea; im neuen Rahmen (newFrame) öffnet die Seite
// ohne Reiter mit der Liste statt dem Dashboard (workRouteFrame, work_frame.go).
func (h *Handler) buildWorkAreaFrame(r *http.Request, k workKind, tab string, newFrame bool) workArea {
	k.Icon = recordIcon(k.Module) // Symbol-Tabelle (icons.go)
	q := r.URL.Query()
	a := workArea{Kind: k, Q: strings.TrimSpace(q.Get("q")), Prio: q.Get("prio"), Infra: q.Get("infra"), Project: q.Get("project"),
		Notice: q.Get("notice")}
	a.Tab, a.Chip = workRouteFrame(q, newFrame)
	if tab != "" {
		a.Tab = tab
	}
	if q.Get("group") == "infra" { // „Gruppieren: Infrastruktur“ (Entwurf 5.3)
		a.Group = "infra"
	}
	if newFrame && a.Tab == "items" { // Spaltenkopf (nur neuer Rahmen)
		a.Sort, a.sortQuery = parseWorkSort(q.Get("sort"), k, workClosedChip(a.Chip)), q
	}
	a.Filtered = a.Q != "" || a.Prio != "" || a.Infra != "" || a.Project != ""
	if h.db == nil {
		return a
	}
	ctx := r.Context()
	open := h.workOpenCards(r, k)
	a.open = open // für den Baum (attachWorkTree) ohne zweite Abfrage
	a.countOpen(open)
	a.options(open)
	switch a.Tab {
	case "dashboard":
		a.Dash = h.workDashboard(ctx, r, k, open, &a)
	case "items":
		// Baum einmal laden: er filtert (mit Unteranlagen) und wird links angezeigt
		tree := h.infraTreeFor(r)
		a.nodes = tree
		a.InfraSet = infraSubtreeIDs(tree, a.Infra)
		a.InfraLabel = workInfraLabel(tree, a.Infra, a.InfraOptions)
		h.workCountClosed(r, &a)
		a.buildChips(open)
		a.AllURL, a.GroupFlatURL, a.GroupInfraURL = a.infraURL(""), a.groupURL(""), a.groupURL("infra")
		if workClosedChip(a.Chip) {
			if k.Key != "maintenance" { // Wartung: eigenes Archiv mit Checklisten (maintenance_web.go)
				h.workArchiveRows(r, &a, a.Chip == "archive")
			}
		} else {
			a.Items = a.filterItems(open)
			counts := infraCounts(a.Items) // vor dem Anhängen: Gelöstes zählt nicht mit
			if showsSolved(a.Chip) {
				a.Items = append(a.Items, a.filterItems(h.workSolved(r, &a))...)
			}
			a.Sort.sortCards(a.Items, k)
			applyInfraPaths(a.Items, tree) // Anlagenpfad fuer die Zeile (5.3)
			ids := make([]string, len(a.Items))
			for i := range a.Items {
				ids[i] = a.Items[i].ID
			}
			last := h.workLastEntries(r, k, ids) // eine Abfrage für alle Zeilen
			for i := range a.Items {
				a.Items[i].Last = last[a.Items[i].ID]
			}
			if newFrame {
				h.workRowActs(r, k, a.Items) // Fertigstellen/Zuweisen in der Zeile (nur Baum-Modus im neuen Rahmen)
			}
			a.InfraTree = infraTreeRows(tree, counts, a.Infra)
			for i := range a.InfraTree { // Adresse je Anlage (Vorlage braucht keine Methoden)
				a.InfraTree[i].URL = a.infraURL(a.InfraTree[i].ID)
			}
			if a.Group == "infra" {
				a.groupItems(tree)
			}
		}
	case "board":
		tree := h.infraTreeFor(r)
		a.InfraSet = infraSubtreeIDs(tree, a.Infra)
		a.InfraLabel = workInfraLabel(tree, a.Infra, a.InfraOptions)
		a.buildBoard(open)
		h.workBoardMoveFlags(r, &a)
		a.RecentDone = h.workRecentDone(ctx, r, k)
	case "rules":
		if !k.NoDue {
			a.DueDays = appsettings.GetInt(ctx, h.db, k.DueKey, appsettings.DefaultDueDaysFallback)
		}
		if !k.NoBroker {
			a.Brokers = strings.Join(h.chatNames(ctx, h.brokerIDsByColumn(ctx, k.BrokerColumn)), ", ")
		}
		a.CanSettings = h.coreMay(r, permManageRoles) // Fristen und Archiv gelten firmenweit (wie Core-Einstellungen)
		if !k.NoArchive() {
			a.ArchiveDays = h.archiveDays(ctx, k.Module)
		}
	}
	return a
}

func (h *Handler) brokerIDsByColumn(ctx context.Context, column string) []string {
	for kind, b := range brokerKinds {
		if b.column == column {
			return h.brokerIDs(ctx, kind)
		}
	}
	return nil
}

// workBaseSQL: offene Vorgaenge einer Art mit Zustaendigen, „meine“, „frei“,
// Projekt und (Wartung) „noch nicht im Vorlauf“.
func (h *Handler) workBaseSQL(k workKind) string {
	group := exprOr(k.GroupExpr, `r.assigned_group_id`)
	who := `COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), g.name, '')`
	unassigned := `r.assigned_to IS NULL AND ` + group + ` IS NULL`
	mine := `(r.assigned_to = $1::uuid OR r.responsible_to = $1::uuid OR ` + group + ` IN ` + myGroupIDs
	project := `'', ''`
	joins := ``
	userJoin := `r.assigned_to`
	upcoming := `false`
	switch k.Key {
	case "task":
		project = `COALESCE(r.project_id::text, ''), COALESCE(p.name, '')`
		joins = ` LEFT JOIN projects p ON p.id = r.project_id`
	case "setup":
		// gestartet von der Person, die gedrückt hat; ohne Broker gibt es kein „ohne Zuweisung“
		userJoin = `COALESCE(r.assigned_to, r.created_by)`
		unassigned = `false`
	case "maintenance":
		// wie „Anstehend“ frueher: noch nicht begonnen, Termin nach 7 Tagen und Vorlauf noch nicht erreicht
		upcoming = `(r.status = 'open' AND r.due_date::date > CURRENT_DATE + 7
		   AND COALESCE(r.upcoming_from, r.due_date::date) > CURRENT_DATE)`
	}
	// Tickets, Störungen, Aufgaben: auch weitere Zuständige (record_assignees); erste Person, weitere als „+n“
	if assignees.Supported(k.Key) {
		mine += ` OR ` + assignees.Cond(k.Key, "r", "$1::uuid")
		who = `COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), '') || ` + assigneeMoreSQL(k.Key, "r") + `, g.name, '')`
	}
	mine += `)`
	wait := `NULL::date, ''`
	if waitKinds[k.Key] {
		wait = `r.wait_until, COALESCE(r.wait_reason, '')`
	}
	// „meine“ und „noch nicht im Vorlauf“ mit COALESCE: bei leeren Spalten
	// (z. B. ohne Verantwortlichen oder Termin) ergibt der Vergleich NULL, die
	// Zeile liesse sich nicht lesen und der Vorgang fehlte in der Liste
	return fmt.Sprintf(`
		SELECT r.id::text, %s, COALESCE(%s, ''), r.status::text, %s, %s,
		       COALESCE(r.infrastructure_id::text, ''), COALESCE(i.name, ''), %s, COALESCE(%s, false), (%s), %s, r.created_at, COALESCE(%s, false), `+wait+`
		  FROM %s r
		  LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
		  LEFT JOIN users u ON u.id = %s
		  LEFT JOIN user_groups g ON g.id = %s%s`,
		exprOr(k.TitleExpr, `r.title`), exprOr(k.DescExpr, `r.description`), k.PrioExpr, exprOr(k.DueExpr, `r.due_date`),
		who, mine, unassigned, project, upcoming, k.src(), userJoin, group, joins)
}

// workOpenCards: alle offenen Vorgaenge (Abteilungs-Sichtbarkeit und Kategorien beachtet).
func (h *Handler) workOpenCards(r *http.Request, k workKind) []workCard {
	return h.workCards(r, k, `r.archived_at IS NULL AND r.status::text IN (`+quotedList(k.OpenStatuses)+`)`,
		urgency.OrderBy(k.PrioExpr, exprOr(k.DueExpr, `r.due_date`), `r.created_at`, `r.id`), false)
}

// workTreeClosedLimit: höchstens so viele abgeschlossene Vorgänge im Baum (Chip
// „Erledigt“ bzw. „Archiv“, neueste zuerst) – die Liste daneben blättert durch alle.
const workTreeClosedLimit = 500

// workClosedChip: Chip mit abgeschlossenen Vorgängen – „Erledigt“ (erledigt, noch nicht
// archiviert, noch bearbeitbar) oder „Archiv“ (archiviert, nur lesen). Beide zeigen die
// Liste der Abgeschlossenen statt der Karten (Entwurf 0.82.102, Entscheidung 1).
func workClosedChip(chip string) bool { return chip == "done" || chip == "archive" }

// workClosedStatuses: Status „erledigt“ der Art für die Chips „Erledigt“ und „Archiv“;
// die Wartung zählt übersprungene mit (wie ihr Archiv, maintenance/archive.go).
func workClosedStatuses(k workKind) []string {
	if k.Key == "maintenance" {
		return append(append([]string{}, k.DoneStatuses...), "skipped")
	}
	return k.DoneStatuses
}

// workClosedWhere: Bedingung (Alias r) für „Archiv“ (archived = true: archiviert) bzw.
// „Erledigt“ (erledigt, noch nicht archiviert). Wartung im Archiv nur erledigte und
// übersprungene – wie ihre Archivliste (maintenance.ArchiveTasks), damit Zahl und Liste passen.
func workClosedWhere(k workKind, archived bool) string {
	if archived {
		if k.Key == "maintenance" {
			return `r.archived_at IS NOT NULL AND r.status::text IN (` + quotedList(workClosedStatuses(k)) + `)`
		}
		return `r.archived_at IS NOT NULL`
	}
	return `r.archived_at IS NULL AND r.status::text IN (` + quotedList(workClosedStatuses(k)) + `)`
}

// workVisibleCond: Abteilungs-Sichtbarkeit und Kategorie (?tag=) als Bedingung
// „ AND …“ (Alias r), Werte an args angehängt – damit Zählung, Seiten und LIMIT nur
// Sichtbares erfassen.
func (h *Handler) workVisibleCond(r *http.Request, k workKind, args *[]any) string {
	cond := h.scopeAllowedIDs(r, k.Module).SQL("r.id::text", args)
	if tags := h.categoryFilterIDs(r, k.Module); tags != nil {
		cond += workScopeCond(tags, args)
	}
	return cond
}

// workCountClosed: Zahlen der Chips „Erledigt“ und „Archiv“ (sichtbar, Kategorie
// beachtet, wie die Zahlen der offenen Chips ohne Suche und Anlage).
func (h *Handler) workCountClosed(r *http.Request, a *workArea) {
	if h.db == nil {
		return
	}
	k := a.Kind
	var args []any
	cond := h.workVisibleCond(r, k, &args)
	if err := h.db.QueryRow(r.Context(), `SELECT COUNT(*) FILTER (WHERE `+workClosedWhere(k, false)+`)::int,
		COUNT(*) FILTER (WHERE `+workClosedWhere(k, true)+`)::int FROM `+k.src()+` r WHERE true`+cond, args...).
		Scan(&a.doneN, &a.archivedN); err != nil {
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("erledigt und archiv zählen")
		return
	}
	a.closedCounted = true
}

// workArchivedCards: archivierte Vorgänge für den Baum (Chip „Archiv“, neueste zuerst).
func (h *Handler) workArchivedCards(r *http.Request, k workKind) []workCard {
	return h.workClosedCards(r, k, true)
}

// workClosedCards: archivierte (archived) bzw. erledigte, noch nicht archivierte Vorgänge
// für den Baum – höchstens workTreeClosedLimit, neueste zuerst.
func (h *Handler) workClosedCards(r *http.Request, k workKind, archived bool) []workCard {
	return h.workCards(r, k, workClosedWhere(k, archived),
		k.ClosedExpr+` DESC NULLS LAST, r.created_at DESC LIMIT `+strconv.Itoa(workTreeClosedLimit), true)
}

// workCards: Vorgänge der Art nach where (Alias r) und order. closed = abgeschlossene:
// Sichtbarkeit schon in der Abfrage (wegen LIMIT), nie überfällig oder neu.
func (h *Handler) workCards(r *http.Request, k workKind, where, order string, closed bool) []workCard {
	if h.db == nil {
		return nil
	}
	ctx := r.Context()
	args := []any{nullID(getUser(r).ID)}
	var tagIDs map[string]bool
	var scopeIDs *idSight
	if closed {
		where += h.workVisibleCond(r, k, &args)
	}
	rows, err := h.db.Query(ctx, h.workBaseSQL(k)+`
		 WHERE `+where+`
		 ORDER BY `+order, args...)
	if err != nil {
		componentLog("arbeitsbereich").Error().Err(err).Str("art", k.Key).Msg("vorgaenge laden")
		return nil
	}
	defer rows.Close()
	if !closed {
		tagIDs = h.categoryFilterIDs(r, k.Module)
		scopeIDs = h.scopeAllowedIDs(r, k.Module)
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	var out []workCard
	for rows.Next() {
		var c workCard
		var due, waitUntil *time.Time
		var created time.Time
		if err := rows.Scan(&c.ID, &c.Title, &c.Description, &c.Status, &c.Priority, &due, &c.InfraID, &c.InfraName, &c.Who, &c.Mine, &c.Unassigned,
			&c.ProjectID, &c.ProjectName, &created, &c.Upcoming, &waitUntil, &c.WaitReason); err != nil {
			componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("vorgang lesen")
			continue
		}
		if tagIDs != nil && !tagIDs[c.ID] || !scopeIDs.OK(c.ID) {
			continue
		}
		c.createdAt = created
		if due != nil {
			dl := time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, time.Local)
			c.dueAt = *due
			c.Due = dl.Format("02.01.2006")
			c.Overdue = !closed && c.Status != waitStatus && dl.Before(today)
			c.DueNow = !closed && c.Status != waitStatus && !dl.After(today)
			// Aufgaben mit Termin nach dieser Woche stehen nicht in der offenen Liste,
			// sondern hinter dem Filter „Später fällig“ (wie die geplante Wartung).
			if k.Key == "task" && !closed && dl.After(taskWeekEnd(today)) {
				c.Upcoming = true
			}
		}
		if !closed {
			c.WaitText, c.WaitDue = waitLine(ctxLang(ctx), c.Status, waitUntil, now)
			c.waitUntil = waitUntil
		}
		c.New = !closed && (c.Status == "detected" || (c.Status == "open" && c.Unassigned))
		c.StatusLabel, c.StatusClass = k.statusText(c.Status), statusClass(c.Status)
		if k.Key == "maintenance" && c.Status == "open" {
			c.StatusLabel = "Anstehend"
		}
		c.setPriority(k)
		c.CreatedAgo = timeAgo(created)
		c.Done = closed && c.Status != "skipped"
		out = append(out, c)
	}
	h.workOriginTexts(r, k, out)
	h.workPlannedFlags(ctx, k, out)
	if !closed {
		h.workLate(ctx, k, out)
		h.workPauseFlags(r, k, out)
	}
	return out
}

// workLate: unterbrochene Wartungen, deren Termin zählt (sqlMaintLate), sind fällig und überfällig wie jede offene.
func (h *Handler) workLate(ctx context.Context, k workKind, cards []workCard) {
	if k.Key != "maintenance" {
		return
	}
	var ids []string
	for _, c := range cards {
		if c.Status == waitStatus {
			ids = append(ids, c.ID)
		}
	}
	late, today := h.maintLate(ctx, ids), localDayStart(time.Now())
	for i := range cards {
		if c := &cards[i]; late[c.ID] && !c.dueAt.IsZero() {
			dl := time.Date(c.dueAt.Year(), c.dueAt.Month(), c.dueAt.Day(), 0, 0, 0, 0, time.Local)
			c.Overdue, c.DueNow = dl.Before(today), !dl.After(today)
		}
	}
}

// taskWeekEnd: Sonntag der Woche von day (Woche ab Montag).
func taskWeekEnd(day time.Time) time.Time {
	wd := int(day.Weekday()) // So = 0
	if wd == 0 {
		wd = 7
	}
	return day.AddDate(0, 0, 7-wd)
}

// taskIsLater: Termin liegt nach Sonntag der laufenden Woche (Aufgaben, die noch nicht anstehen).
func taskIsLater(due, now time.Time) bool {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	dl := time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, time.Local)
	return dl.After(taskWeekEnd(today))
}

// urgencyItem: die Angaben der Karte für die zentrale Regel (internal/core/urgency). Ohne Kennung:
// bei Gleichstand bleibt die Reihenfolge der Abfrage (die selbst nach Anlagedatum und Kennung ordnet).
func (c workCard) urgencyItem() urgency.Item {
	return urgency.Item{Prio: c.Priority, Due: c.dueAt, Created: c.createdAt}
}

// sortCardsByUrgency: Karten stabil nach der Regel Dringlichkeit ordnen.
func sortCardsByUrgency(cards []workCard) {
	urgency.Sort(cards, workCard.urgencyItem)
}

// setPriority: Beschriftung und Farben aus dem Prioritätswert (Priority).
func (c *workCard) setPriority(k workKind) {
	if k.NoPrio {
		c.Priority = ""
		return
	}
	c.PriorityLabel, c.PriorityDot = severityWord(c.Priority), priorityDot(c.Priority)
	if k.Key == "fault" {
		c.PriorityClass = severityClass(c.Priority)
	} else {
		c.PriorityClass = priorityClass(c.Priority)
	}
}

// workOriginTexts: Herkunft (Tickets, Störungen) für alle Karten in einer Abfrage.
func (h *Handler) workOriginTexts(r *http.Request, k workKind, cards []workCard) {
	if k.Key != "ticket" && k.Key != "fault" || len(cards) == 0 {
		return
	}
	ids := make([]string, len(cards))
	for i := range cards {
		ids[i] = cards[i].ID
	}
	u := getUser(r)
	texts, logos := h.originInfo(r.Context(), k.Key, ids, h.syncProfileVisible(r.Context(), u.ID, string(u.Role)))
	for i := range cards {
		cards[i].Origin = texts[cards[i].ID]
		cards[i].OriginLogo = logos[cards[i].ID]
	}
}

// workPlannedFlags: Kennzeichen „geplant in produktionsfreier Zeit“ aller Karten in einer Abfrage.
func (h *Handler) workPlannedFlags(ctx context.Context, k workKind, cards []workCard) {
	pk, ok := plannedKinds[k.Key]
	if !ok || h.db == nil || len(cards) == 0 {
		return
	}
	ids := make([]string, len(cards))
	for i := range cards {
		ids[i] = cards[i].ID
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM `+pk.Table+` WHERE id = ANY($1::uuid[]) AND planned_offhours`, ids)
	if err != nil {
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("kennzeichen geplant")
		return
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			set[id] = true
		}
	}
	for i := range cards {
		cards[i].Planned = set[cards[i].ID]
	}
}

// workSolved: gerade gelöste Tickets und Störungen (letzte 24 Stunden, nicht
// archiviert). Sie stehen zusätzlich in der offenen Liste und im Baum, zählen aber
// nirgends als offen. Je Anfrage einmal geladen.
func (h *Handler) workSolved(r *http.Request, a *workArea) []workCard {
	k := a.Kind
	if k.Key != "ticket" && k.Key != "fault" || a.solvedLoaded {
		return a.solved
	}
	a.solvedLoaded = true
	a.solved = h.workCards(r, k, "r.archived_at IS NULL AND "+solvedRecentCond("r."), "r.resolved_at DESC", true)
	for i := range a.solved {
		a.solved[i].Recent = true
	}
	return a.solved
}

// showsSolved: nur „Alle offenen“ und „Meine“ zeigen auch gerade Gelöstes.
func showsSolved(chip string) bool { return chip == "" || chip == "open" || chip == "mine" }

func (a *workArea) countOpen(open []workCard) {
	for _, c := range open {
		if c.Upcoming {
			continue
		}
		a.OpenCount++
		if c.Overdue {
			a.OverdueCount++
		}
		if c.Unassigned {
			a.UnassignedCount++
		}
	}
}

// chipMatch: gehoert der Vorgang zum Chip?
func chipMatch(chip string, c workCard) bool {
	if chip == "planned" {
		return c.Upcoming
	}
	if c.Upcoming {
		return false
	}
	switch chip {
	case "offhours": // geplant in produktionsfreier Zeit
		return c.Planned
	case "open":
		return true
	case "mine":
		return c.Mine
	case "free":
		return c.Unassigned
	case "overdue":
		return c.Overdue
	case "due":
		return c.DueNow
	case "waitdue":
		return c.WaitDue
	case "noproject":
		return c.ProjectID == ""
	}
	if s, ok := strings.CutPrefix(chip, "s:"); ok {
		return c.Status == s
	}
	return false
}

func (a *workArea) chipURL(chip string) string {
	v := url.Values{}
	v.Set("tab", "items")
	v.Set("chip", chip)
	if !workClosedChip(chip) { // Erledigt und Archiv haben eigene Filter (Zeitraum, Lösung)
		for key, val := range map[string]string{"q": a.Q, "prio": a.Prio, "infra": a.Infra, "project": a.Project, "group": a.Group} {
			if val != "" {
				v.Set(key, val)
			}
		}
		a.keepSort(v)
	}
	return a.Kind.Base + "?" + v.Encode()
}

func (a *workArea) buildChips(open []workCard) {
	count := func(chip string) int {
		n := 0
		for _, c := range open {
			if chipMatch(chip, c) {
				n++
			}
		}
		return n
	}
	add := func(key, label, icon string, n int) {
		a.Chips = append(a.Chips, workChip{Key: key, Label: label, Icon: icon, URL: a.chipURL(key), Count: n, Active: a.Chip == key})
	}
	add("open", "Alle offenen", "ti-list", count("open"))
	add("mine", "Meine", "ti-user", count("mine"))
	if !a.Kind.NoBroker {
		add("free", "Ohne Zuweisung", "ti-inbox", count("free"))
	}
	for _, s := range a.Kind.Flow {
		add("s:"+s.Key, s.Label, flowIcon(a.Kind, s), count("s:"+s.Key))
	}
	if !a.Kind.NoDue {
		add("overdue", "Überfällig", "ti-alarm", count("overdue"))
	}
	if waitKinds[a.Kind.Key] {
		add("waitdue", "Wiedervorlage fällig", "ti-hourglass", count("waitdue"))
	}
	if a.Kind.Key == "task" {
		add("noproject", "Ohne Projekt", "ti-folder-off", count("noproject"))
		add("planned", "Später fällig", "ti-calendar-time", count("planned"))
	}
	if a.Kind.Key == "maintenance" {
		add("due", "Fällig", "ti-calendar-due", count("due")) // wie die Dashboard-Kachel „Wartung fällig“
		add("planned", "Geplant", "ti-calendar-time", count("planned"))
	}
	if n := count("offhours"); n > 0 || a.Chip == "offhours" { // getrennt ausgewiesen (record_planned.go)
		add("offhours", "Geplant (produktionsfrei)", "ti-moon-stars", n)
	}
	// Erledigt (noch bearbeitbar) und Archiv (nur lesen) zählt workCountClosed; ohne Zählung -1
	done, archived := -1, -1
	if a.closedCounted {
		done, archived = a.doneN, a.archivedN
	}
	add("done", "Erledigt", "ti-circle-check", done)
	add("archive", "Archiv", "ti-archive", archived)
}

// filterItems: Chip plus Suche, Prioritaet, Anlage, Projekt.
func (a *workArea) filterItems(open []workCard) []workCard {
	q := strings.ToLower(a.Q)
	var out []workCard
	for _, c := range open {
		if !chipMatch(a.Chip, c) || !a.passes(c) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(c.Title+" "+c.Description+" "+c.InfraName+" "+c.Who+" "+c.ProjectName), q) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func (a *workArea) passes(c workCard) bool {
	return (a.Prio == "" || c.Priority == a.Prio) && (a.InfraSet == nil || a.InfraSet[c.InfraID]) && (a.Project == "" || c.ProjectID == a.Project)
}

// infraURL: Adresse der Liste mit gewaehlter Anlage (leer = alle Anlagen);
// Suche, Prioritaet, Projekt und Filter-Chip bleiben erhalten.
func (a workArea) infraURL(id string) string {
	v := url.Values{}
	v.Set("tab", "items")
	if a.Chip != "" {
		v.Set("chip", a.Chip)
	}
	for key, val := range map[string]string{"q": a.Q, "prio": a.Prio, "project": a.Project, "group": a.Group} {
		if val != "" {
			v.Set(key, val)
		}
	}
	if id != "" {
		v.Set("infra", id)
	}
	a.keepSort(v)
	return a.Kind.Base + "?" + v.Encode()
}

// groupURL: dieselbe Liste, aber nach Anlage gruppiert (leer = flache Liste).
func (a workArea) groupURL(mode string) string {
	v := url.Values{}
	v.Set("tab", "items")
	if a.Chip != "" {
		v.Set("chip", a.Chip)
	}
	for key, val := range map[string]string{"q": a.Q, "prio": a.Prio, "infra": a.Infra, "project": a.Project} {
		if val != "" {
			v.Set(key, val)
		}
	}
	if mode != "" {
		v.Set("group", mode)
	}
	a.keepSort(v)
	return a.Kind.Base + "?" + v.Encode()
}

// workInfraLabel: Beschriftung des Anlagenfilters – Pfad aus dem Baum, sonst
// der Name aus der Auswahlliste (z. B. Anlage nicht mehr im Baum).
func workInfraLabel(tree []InfraNodeView, id string, opts []UserOption) string {
	if id == "" {
		return ""
	}
	if p := infraPathByID(tree)[id]; p != "" {
		return p
	}
	for _, o := range opts {
		if o.ID == id {
			return o.Name
		}
	}
	return ""
}

func (a *workArea) options(open []workCard) {
	infra, projects := map[string]string{}, map[string]string{}
	for _, c := range open {
		if c.InfraID != "" {
			infra[c.InfraID] = c.InfraName
		}
		if c.ProjectID != "" {
			projects[c.ProjectID] = c.ProjectName
		}
	}
	a.InfraOptions = sortedOptions(infra)
	a.ProjectOptions = sortedOptions(projects)
	a.ProjectName = projects[a.Project]
}

const workBoardColLimit = 60

func (a *workArea) buildBoard(open []workCard) {
	for _, s := range a.Kind.Flow {
		col := workCol{workStatus: s}
		col.Icon = flowIcon(a.Kind, s)
		for _, c := range open {
			if c.Status != s.Key || c.Upcoming || !a.passes(c) {
				continue
			}
			col.Cards = append(col.Cards, c)
		}
		// Dringlichkeit: hoch/kritisch zuerst, dann Fälligkeit (Überfälliges vorn), dann Anlagedatum
		sortCardsByUrgency(col.Cards)
		if len(col.Cards) > workBoardColLimit {
			col.More = len(col.Cards) - workBoardColLimit
			col.Cards = col.Cards[:workBoardColLimit]
		}
		a.Board = append(a.Board, col)
	}
}

// workBoardMoveFlags: wer welche Karte des Boards ziehen darf (Entwurf
// docs/superpowers/specs/2026-11-30-board-ziehen-design.md). Ohne Abfrage mit dem
// Recht work.board_move und dem Bearbeiten-Recht der Art am Vorgang (Abteilung) – wie
// workMoveDirect; sonst nur eigene Vorgänge („Meine“) über den Assistenten. Die
// Abteilungen aller Karten kommen aus einer Abfrage (nicht je Karte). Der Server prüft
// beim Verschieben neu (auch das Abschluss-Recht nach „Erledigt“).
func (h *Handler) workBoardMoveFlags(r *http.Request, a *workArea) {
	if !workMoveKinds[a.Kind.Key] || a.Kind.NoCompletion {
		return
	}
	u := getUser(r)
	if u == nil || u.ID == "" {
		return
	}
	ck, ok := completionKinds[a.Kind.Key]
	if !ok {
		return
	}
	a.MoveOK = true
	some := h.hasPerm(r, permWorkBoardMove) && h.hasPerm(r, ck.EditPerm)
	// überall: keine Abfrage; ohne rbac (Tests mit hasPermHook) gilt das Recht überall
	all := some && h.rbac == nil
	if some && h.rbac != nil {
		allMove, _ := h.scopeHome(r, permWorkBoardMove)
		allEdit, _ := h.scopeHome(r, ck.EditPerm)
		all = allMove && allEdit
	}
	a.CanMoveAll = some
	a.MoveLimited = some && !all
	// Abteilung und Bau-Sperre je Karte wie der Server (recordPermBatch = recordPermFor)
	var check func(id, perm string) bool
	batch := false
	if some && !all {
		var ids []string
		for ci := range a.Board {
			for _, c := range a.Board[ci].Cards {
				if !c.Upcoming {
					ids = append(ids, c.ID)
				}
			}
		}
		check, batch = h.recordPermBatch(r.Context(), u.ID, string(u.Role), a.Kind.Module, ids)
	}
	for ci := range a.Board {
		for i := range a.Board[ci].Cards {
			c := &a.Board[ci].Cards[i]
			if c.Upcoming {
				continue
			}
			switch {
			case !some:
			case all:
				c.MoveDirect = true
			case batch:
				c.MoveDirect = check(c.ID, permWorkBoardMove) && check(c.ID, ck.EditPerm)
			default: // Rückfall: je Karte
				c.MoveDirect = h.hasPermRec(r, permWorkBoardMove, a.Kind.Module, c.ID) && h.hasPermRec(r, ck.EditPerm, a.Kind.Module, c.ID)
			}
			c.Movable = c.MoveDirect || c.Mine
		}
	}
}

// workScopeCond: eine Menge sichtbarer Kennungen (z. B. Kategorie ?tag=) als SQL-Bedingung
// (IDs als Parameter); die Sicht selbst kommt als idSight (scopeAllowedIDs(…).SQL).
func workScopeCond(scope map[string]bool, args *[]any) string {
	if scope == nil {
		return ""
	}
	return (&idSight{allow: scope}).SQL("r.id::text", args)
}

func (h *Handler) workRecentDone(ctx context.Context, r *http.Request, k workKind) []workCard {
	var args []any
	cond := h.scopeAllowedIDs(r, k.Module).SQL("r.id::text", &args)
	rows, err := h.db.Query(ctx, `SELECT r.id::text, `+exprOr(k.TitleExpr, `r.title`)+`, COALESCE(i.name, ''), r.status::text, to_char(`+k.ClosedExpr+`, 'DD.MM.')
		FROM `+k.src()+` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
		WHERE r.status::text IN ('`+strings.Join(k.DoneStatuses, "','")+`') AND `+k.ClosedExpr+` >= NOW() - INTERVAL '7 days'`+cond+`
		ORDER BY `+k.ClosedExpr+` DESC LIMIT 15`, args...)
	if err != nil {
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("zuletzt erledigte")
		return nil
	}
	defer rows.Close()
	var out []workCard
	for rows.Next() {
		var c workCard
		if rows.Scan(&c.ID, &c.Title, &c.InfraName, &c.Status, &c.Due) == nil {
			c.StatusLabel, c.StatusClass = k.statusText(c.Status), statusClass(c.Status)
			out = append(out, c)
		}
	}
	h.workPlannedFlags(ctx, k, out)
	return out
}

var workMonthNames = []string{"Jan", "Feb", "Mär", "Apr", "Mai", "Jun", "Jul", "Aug", "Sep", "Okt", "Nov", "Dez"}

// workDashboard: Kennzahlen des Jahres wie im KVP-Dashboard.
func (h *Handler) workDashboard(ctx context.Context, r *http.Request, k workKind, open []workCard, a *workArea) workDash {
	d := workDash{Year: time.Now().Year()}
	if y, err := strconv.Atoi(r.URL.Query().Get("year")); err == nil && y > 2000 && y < 2200 {
		d.Year = y
	}
	d.PrevYear, d.NextYear = d.Year-1, d.Year+1
	from := time.Date(d.Year, 1, 1, 0, 0, 0, 0, time.Local)
	to := from.AddDate(1, 0, 0)
	done := "r.status::text IN (" + quotedList(k.DoneStatuses) + ")"
	due := exprOr(k.DueExpr, "r.due_date")
	group := exprOr(k.GroupExpr, "r.assigned_group_id")
	inYear := k.ClosedExpr + " >= $1 AND " + k.ClosedExpr + " < $2"
	scope := h.scopeAllowedIDs(r, k.Module)
	args := []any{from, to}
	cond := scope.SQL("r.id::text", &args)
	var plannedYear int
	if _, ok := plannedKinds[k.Key]; ok {
		if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM `+k.src()+` r WHERE r.planned_offhours AND r.created_at >= $1 AND r.created_at < $2`+cond, args...).Scan(&plannedYear); err != nil {
			componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("geplante zählen")
		}
	}
	cond += notPlanned(k.Key, "r.") // geplante sind keine Störung: eigene Kennzahl
	openPlanned := 0
	for _, c := range open {
		if c.Planned && !c.Upcoming {
			openPlanned++
		}
	}

	var created, finished, onTime, withDue int
	var avgDays float64
	if err := h.db.QueryRow(ctx, `SELECT
		COUNT(*) FILTER (WHERE r.created_at >= $1 AND r.created_at < $2),
		COUNT(*) FILTER (WHERE `+done+` AND `+inYear+`),
		COUNT(*) FILTER (WHERE `+done+` AND `+inYear+` AND `+due+` IS NOT NULL),
		COUNT(*) FILTER (WHERE `+done+` AND `+inYear+` AND `+due+` IS NOT NULL AND (`+k.ClosedExpr+`)::date <= (`+due+`)::date),
		COALESCE(AVG(EXTRACT(EPOCH FROM `+k.ClosedExpr+` - r.created_at) / 86400) FILTER (WHERE `+done+` AND `+inYear+`), 0)::float8
		FROM `+k.src()+` r WHERE true`+cond, args...).Scan(&created, &finished, &withDue, &onTime, &avgDays); err != nil {
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("kennzahlen")
	}

	quote := "–"
	if withDue > 0 {
		quote = strconv.Itoa(onTime*100/withDue) + " %"
	}
	lead := "–"
	if finished > 0 {
		lead = strings.Replace(strconv.FormatFloat(avgDays, 'f', 1, 64), ".", ",", 1) + " Tage"
	}
	overdueClass, freeClass := "", ""
	if a.OverdueCount > 0 {
		overdueClass = "red"
	}
	if a.UnassignedCount > 0 {
		freeClass = "amber"
	}
	year := strconv.Itoa(d.Year)
	// „Erledigt <Jahr>“ zählt alle im Jahr abgeschlossenen – erledigte wie archivierte.
	// Der Verweis führt dorthin, wo nach der Frist fast alle stehen: ins Archiv; wer nie
	// archiviert (0 Tage), in „Erledigt“. Beide mit dem Zeitraum des Jahres.
	doneChip := "archive"
	if h.archiveDays(ctx, k.Module) == 0 {
		doneChip = "done"
	}
	doneURL := a.chipURL(doneChip) + "&" + url.Values{"from": {year + "-01-01"}, "to": {year + "-12-31"}}.Encode()
	d.KPIs = []workKPI{{"Offen", strconv.Itoa(a.OpenCount - openPlanned), "jetzt", "", a.chipURL("open")}}
	if !k.NoDue {
		d.KPIs = append(d.KPIs, workKPI{"Überfällig", strconv.Itoa(a.OverdueCount), "Termin überschritten", overdueClass, a.chipURL("overdue")})
	}
	if !k.NoBroker {
		d.KPIs = append(d.KPIs, workKPI{"Ohne Zuweisung", strconv.Itoa(a.UnassignedCount), "weder Person noch Gruppe", freeClass, a.chipURL("free")})
	}
	finishedSub := quote + " termingerecht"
	if k.NoDue {
		finishedSub = "abgeschlossen"
	}
	d.KPIs = append(d.KPIs,
		workKPI{"Angelegt " + year, strconv.Itoa(created), k.Plural, "", ""},
		workKPI{"Erledigt " + year, strconv.Itoa(finished), finishedSub, "green", doneURL},
		workKPI{"Ø Durchlaufzeit", lead, "Anlage bis Abschluss " + year, "", ""})
	if openPlanned > 0 || plannedYear > 0 {
		d.KPIs = append(d.KPIs, workKPI{"Geplant (produktionsfrei) " + year, strconv.Itoa(plannedYear), strconv.Itoa(openPlanned) + " offen", "", a.chipURL("offhours")})
	}

	// Ablauf: offene je Status + erledigt im Jahr
	counts := map[string]int{}
	planned := 0
	for _, c := range open {
		if c.Upcoming {
			planned++
			continue
		}
		if c.Planned {
			continue
		}
		counts[c.Status]++
	}
	top := finished
	if planned > top {
		top = planned
	}
	for _, s := range k.Flow {
		if counts[s.Key] > top {
			top = counts[s.Key]
		}
	}
	if k.Key == "maintenance" {
		d.Funnel = append(d.Funnel, workBar{"Geplant (vor dem Vorlauf)", "ti-calendar-time", "b-gray", a.chipURL("planned"), planned, pct(planned, top)})
	}
	for _, s := range k.Flow {
		d.Funnel = append(d.Funnel, workBar{s.Label, flowIcon(k, s), statusClass(s.Key), a.chipURL("s:" + s.Key), counts[s.Key], pct(counts[s.Key], top)})
	}
	d.Funnel = append(d.Funnel, workBar{"Erledigt " + year, "ti-circle-check", "b-green", doneURL, finished, pct(finished, top)})

	// letzte 12 Monate: angelegt / erledigt
	var margs []any
	mcond := scope.SQL("r.id::text", &margs) + notPlanned(k.Key, "r.")
	if rows, err := h.db.Query(ctx, `SELECT EXTRACT(MONTH FROM m)::int,
		(SELECT COUNT(*) FROM `+k.src()+` r WHERE date_trunc('month', r.created_at) = m`+mcond+`)::int,
		(SELECT COUNT(*) FROM `+k.src()+` r WHERE `+done+` AND date_trunc('month', `+k.ClosedExpr+`) = m`+mcond+`)::int
		FROM generate_series(date_trunc('month', NOW()) - INTERVAL '11 months', date_trunc('month', NOW()), INTERVAL '1 month') m
		ORDER BY m`, margs...); err == nil {
		for rows.Next() {
			var mo workMonth
			var n int
			if rows.Scan(&n, &mo.Created, &mo.Done) == nil && n >= 1 && n <= 12 {
				mo.Label = workMonthNames[n-1]
				d.Months = append(d.Months, mo)
				d.SumCreated += mo.Created
				d.SumDone += mo.Done
			}
		}
		rows.Close()
	} else {
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("monatsverlauf")
	}
	mmax := 1
	for _, m := range d.Months {
		mmax = max(mmax, m.Created, m.Done)
	}
	for i := range d.Months {
		d.Months[i].HCreated, d.Months[i].HDone = pct(d.Months[i].Created, mmax), pct(d.Months[i].Done, mmax)
	}

	// Anlagen mit den meisten Vorgaengen im Jahr
	if rows, err := h.db.Query(ctx, `SELECT i.id::text, i.name, COUNT(*)::int FROM `+k.src()+` r JOIN infrastructure i ON i.id = r.infrastructure_id
		WHERE r.created_at >= $1 AND r.created_at < $2`+cond+` GROUP BY 1, 2 ORDER BY 3 DESC, 2 LIMIT 6`, args...); err == nil {
		for rows.Next() {
			var id string
			var b workBar
			if rows.Scan(&id, &b.Label, &b.Count) == nil {
				b.URL = k.Base + "?tab=items&chip=open&infra=" + url.QueryEscape(id)
				d.Infra = append(d.Infra, b)
			}
		}
		rows.Close()
	}
	// wer hat im Jahr am meisten erledigt (Person oder Gruppe)
	pq := `SELECT COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), g.name), COUNT(*)::int FROM ` + k.src() + ` r
		LEFT JOIN users u ON u.id = r.assigned_to LEFT JOIN user_groups g ON g.id = ` + group + `
		WHERE ` + done + ` AND ` + inYear + ` AND (r.assigned_to IS NOT NULL OR ` + group + ` IS NOT NULL)` + cond + `
		GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 6`
	if k.Key == "task" {
		pq = `SELECT TRIM(u.first_name || ' ' || u.last_name), COUNT(*)::int FROM tasks r
			JOIN task_assignees ta ON ta.task_id = r.id JOIN users u ON u.id = ta.user_id
			WHERE ` + done + ` AND ` + inYear + cond + `
			GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 6`
	}
	if rows, err := h.db.Query(ctx, pq, args...); err == nil {
		for rows.Next() {
			var b workBar
			if rows.Scan(&b.Label, &b.Count) == nil {
				d.People = append(d.People, b)
			}
		}
		rows.Close()
	} else {
		componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("bearbeitende")
	}
	for _, list := range [][]workBar{d.Infra, d.People} {
		best := 0
		for _, b := range list {
			best = max(best, b.Count)
		}
		for i := range list {
			list[i].Pct = pct(list[i].Count, best)
		}
	}

	// Braucht Aufmerksamkeit: Ueberfaelliges, dann Dringendes ohne Zustaendigen
	for _, c := range open {
		if c.Overdue && !c.Upcoming {
			d.Attention = append(d.Attention, c)
		}
	}
	for _, c := range open {
		if !c.Overdue && !c.Upcoming && c.Unassigned && prioRank(c.Priority) <= 1 {
			d.Attention = append(d.Attention, c)
		}
	}
	if len(d.Attention) > 10 {
		d.Attention = d.Attention[:10]
	}
	return d
}

// WorkSettingsWeb: POST /work/{kind}/settings – Standard-Frist des Moduls.
func (h *Handler) WorkSettingsWeb(w http.ResponseWriter, r *http.Request) {
	k, ok := workKinds[chi.URLParam(r, "kind")]
	if !ok || k.NoDue {
		http.NotFound(w, r)
		return
	}
	if !h.coreMay(r, permManageRoles) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := k.Base + "?tab=rules&notice="
	_ = r.ParseForm()
	_, hasDue := r.Form["due_days"]
	_, hasArch := r.Form["archive_days"]
	if !hasDue && !hasArch {
		hasDue = true // wie bisher: ohne Angabe gilt die Standard-Frist als fehlerhaft
	}
	days := 0
	if hasDue {
		var err error
		days, err = strconv.Atoi(r.FormValue("due_days"))
		if err != nil || !validDueDays(days) {
			http.Redirect(w, r, back+url.QueryEscape("Die Standard-Frist muss zwischen 1 und 365 Tagen liegen"), http.StatusSeeOther)
			return
		}
	}
	if hasArch {
		if _, err := parseArchiveDays(r.FormValue("archive_days")); err != nil {
			http.Redirect(w, r, back+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
	}
	if hasDue {
		if err := h.setUpdateSetting(r.Context(), k.DueKey, strconv.Itoa(days)); err != nil {
			http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
			return
		}
	}
	if hasArch {
		if err := h.saveArchiveDays(r.Context(), k.Module, r.FormValue("archive_days")); err != nil {
			http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, back+url.QueryEscape("Gespeichert"), http.StatusSeeOther)
}

// NoArchive: Art ohne Archiv-Tage in diesem Formular (Rüstzeiten: Core-Einstellungen,
// Wartung: Karte „Wartungsregeln“ auf eigener Seite).
func (k workKind) NoArchive() bool { return k.NoDue || k.Key == "maintenance" }

func sortedOptions(m map[string]string) []UserOption {
	out := make([]UserOption, 0, len(m))
	for id, name := range m {
		out = append(out, UserOption{ID: id, Name: name})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

const workArchivePageSize = 50

// workArchiveRows: Chips „Erledigt“ (archived = false: erledigt, noch nicht archiviert)
// und „Archiv“ (archived = true: nur archivierte) fuer Tickets, Stoerungen, Aufgaben
// und Rüstzeiten – seitenweise, nur Sichtbares (Abteilung, Kategorie).
func (h *Handler) workArchiveRows(r *http.Request, area *workArea, archived bool) {
	ctx := r.Context()
	k := area.Kind
	q := r.URL.Query()
	title, desc := exprOr(k.TitleExpr, "r.title"), exprOr(k.DescExpr, "r.description")
	resolution, rootCause := exprOr(k.ResolutionExpr, "r.resolution"), exprOr(k.RootCauseExpr, "r.root_cause")
	group := exprOr(k.GroupExpr, "r.assigned_group_id")
	a := &area.Archive
	a.Q, a.Infra, a.From, a.To = strings.TrimSpace(q.Get("q")), q.Get("infra"), q.Get("from"), q.Get("to")
	a.Filtered = a.Q != "" || a.Infra != "" || a.From != "" || a.To != "" || area.Project != "" || area.Prio != ""
	a.Page, _ = strconv.Atoi(q.Get("page"))
	if a.Page < 1 {
		a.Page = 1
	}
	chip := "done"
	if archived {
		chip = "archive"
	}
	where := []string{workClosedWhere(k, archived)}
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if a.Q != "" {
		p := arg("%" + a.Q + "%")
		where = append(where, "("+title+" ILIKE "+p+" OR COALESCE("+desc+",'') ILIKE "+p+" OR COALESCE(i.name,'') ILIKE "+p+" OR COALESCE("+resolution+",'') ILIKE "+p+")")
	}
	if a.Infra != "" {
		// wie in der Liste: die gewaehlte Anlage mit allen Unteranlagen
		if area.InfraSet != nil {
			ids := make([]string, 0, len(area.InfraSet))
			for id, ok := range area.InfraSet {
				if ok {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			where = append(where, "r.infrastructure_id::text = ANY("+arg(ids)+"::text[])")
		} else {
			where = append(where, "r.infrastructure_id::text = "+arg(a.Infra))
		}
	}
	if area.Project != "" && k.Key == "task" {
		where = append(where, "r.project_id::text = "+arg(area.Project))
	}
	if area.Prio != "" && !k.NoPrio {
		where = append(where, k.PrioExpr+" = "+arg(area.Prio))
	}
	closed := k.ClosedExpr
	if _, err := time.Parse("2006-01-02", a.From); err == nil {
		where = append(where, closed+" >= "+arg(a.From)+"::date")
	}
	if _, err := time.Parse("2006-01-02", a.To); err == nil {
		where = append(where, closed+" < "+arg(a.To)+"::date + 1")
	}
	cond := " WHERE " + strings.Join(where, " AND ") + h.workVisibleCond(r, k, &args)
	project := `''`
	joins := ``
	who := `COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), g.name, '')`
	userJoin := `r.assigned_to`
	if assignees.Supported(k.Key) { // erste Person, weitere als „+n“
		who = `COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), '') || ` + assigneeMoreSQL(k.Key, "r") + `, g.name, '')`
	}
	if k.Key == "task" {
		project, joins = `COALESCE(p.name, '')`, ` LEFT JOIN projects p ON p.id = r.project_id`
	}
	from := ` FROM ` + k.src() + ` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id` + joins
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*)`+from+cond, args...).Scan(&a.Total)
	rows, err := h.db.Query(ctx, `
		SELECT r.id::text, `+title+`, COALESCE(i.name, ''), `+project+`, r.status::text, `+k.PrioExpr+`,
		       to_char(`+closed+`, 'DD.MM.YYYY'), COALESCE(`+resolution+`, ''), COALESCE(`+rootCause+`, ''),
		       `+who+`, COALESCE(`+desc+`,''), COALESCE(r.infrastructure_id::text,''), r.created_at`+from+`
		  LEFT JOIN users u ON u.id = `+userJoin+`
		  LEFT JOIN user_groups g ON g.id = `+group+cond+`
		 ORDER BY `+area.Sort.orderSQL(k, who)+` LIMIT `+strconv.Itoa(workArchivePageSize)+` OFFSET `+strconv.Itoa((a.Page-1)*workArchivePageSize), args...)
	if err != nil {
		componentLog("arbeitsbereich").Error().Err(err).Str("art", k.Key).Msg("archiv laden")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var x workCard
		var created time.Time
		if err := rows.Scan(&x.ID, &x.Title, &x.InfraName, &x.ProjectName, &x.Status, &x.Priority, &x.Closed, &x.Resolution, &x.RootCause, &x.Who,
			&x.Description, &x.InfraID, &created); err != nil {
			componentLog("arbeitsbereich").Warn().Err(err).Str("art", k.Key).Msg("archivzeile lesen")
			continue
		}
		x.StatusLabel, x.StatusClass = k.statusText(x.Status), statusClass(x.Status)
		x.setPriority(k)
		x.CreatedAgo = timeAgo(created)
		x.Done = x.Status != "skipped"
		a.Rows = append(a.Rows, x)
	}
	h.workOriginTexts(r, k, a.Rows)
	applyInfraPaths(a.Rows, area.nodes)
	ids := make([]string, len(a.Rows))
	for i := range a.Rows {
		ids[i] = a.Rows[i].ID
	}
	last := h.workLastEntries(r, k, ids)
	for i := range a.Rows {
		a.Rows[i].Last = last[a.Rows[i].ID]
	}
	a.Pages = (a.Total + workArchivePageSize - 1) / workArchivePageSize
	// Adresse der Liste mit denselben Filtern
	filtered := func() url.Values {
		v := url.Values{}
		v.Set("tab", "items")
		v.Set("chip", chip)
		for _, key := range []string{"q", "prio", "infra", "from", "to", "project"} {
			if s := q.Get(key); s != "" {
				v.Set(key, s)
			}
		}
		area.keepSort(v)
		return v
	}
	page := func(n int) string {
		v := filtered()
		if area.Group != "" {
			v.Set("group", area.Group)
		}
		v.Set("page", strconv.Itoa(n))
		return k.Base + "?" + v.Encode()
	}
	flat := filtered()
	area.GroupFlatURL = k.Base + "?" + flat.Encode()
	flat.Set("group", "infra")
	area.GroupInfraURL = k.Base + "?" + flat.Encode()
	if area.Group == "infra" { // wie in der offenen Liste, innerhalb der Anlage nach Abschluss
		a.Groups = groupRowsByInfra(a.Rows, func(c workCard) (string, string) { return c.InfraID, c.InfraName }, area.nodes)
		for i := range a.Groups {
			if a.Groups[i].Key != "" {
				a.Groups[i].URL = area.infraURL(a.Groups[i].Key)
			}
		}
	}
	if a.Page > 1 {
		a.PrevURL = page(a.Page - 1)
	}
	if a.Page < a.Pages {
		a.NextURL = page(a.Page + 1)
	}
	// Anlagen fuer den Filter (nur die der sichtbaren Vorgänge dieses Chips)
	opts := map[string]string{}
	var oargs []any
	ocond := h.workVisibleCond(r, k, &oargs)
	if rs, err := h.db.Query(ctx, `SELECT DISTINCT i.id::text, i.name FROM `+k.src()+` r JOIN infrastructure i ON i.id = r.infrastructure_id
		WHERE `+workClosedWhere(k, archived)+ocond, oargs...); err == nil {
		for rs.Next() {
			var id, n string
			if rs.Scan(&id, &n) == nil {
				opts[id] = n
			}
		}
		rs.Close()
	}
	area.InfraOptions = sortedOptions(opts)
}

// flowIcon: Symbol eines Status. Der einzige Status der Rüstzeit („Rüsten“) ist die Art selbst
// und folgt dem Symbol aus dem Register; alle anderen Status behalten ihr eigenes.
func flowIcon(k workKind, s workStatus) string {
	if k.Module == setupRef && s.Key == "running" {
		return recordIcon(setupRef)
	}
	return s.Icon
}
