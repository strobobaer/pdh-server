package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/pkg/database"
)

// Infrastruktur-Stammdaten: Topologie-Baum (/infrastructure) und Detailseite
// (/infrastructure/{id}) im Aufbau der uebrigen Stammdaten (rec-*-Reiter).
// Angelegt wird mit wenigen Angaben; danach geht es direkt in den Reiter
// „Stammdaten“ der neuen Anlage, wo alles Weitere ergaenzt wird.

type InfraPageData struct {
	BaseData
	Tree            []InfraNodeView
	AllNodes        []InfraNodeView
	Stats           map[string]int
	Types           []infraTypeOption
	Message, Error  string
	DueObligations  []obligationView    // fällige Prüfungen & GBU über alle Anlagen
	EasyTexts       []easyText          // Easy-Mode-Meldetexte (Katalog, easy_texts.go)
	SetupCatalog    setupCatalogView    // Rüstzeiten: Gründe und Rüsttasten (setup_catalog.go)
	SetupView       bool                // Katalog der Rüstzeiten sichtbar (setup.view)
	SetupEdit       bool                // … pflegbar (setup.edit)
	SetupAdmin      bool                // … und löschbar (setup.admin)
	DowntimeCatalog downtimeCatalogView // Stillstandsgründe (downtime_catalog.go)
	DowntimeView    bool                // Katalog der Stillstandsgründe sichtbar (downtime.view)
	DowntimeEdit    bool
	DowntimeAdmin   bool
	// Haken „als Anlage im Bau anlegen“ (construction_switch.go; nur mit Schalter und Sonderrecht)
	ConstructionCreate constructionCreateView
	Rows               []infraListRow // neuer Rahmen: Liste in der Mitte (infra_tree.go)
	StateFilter        string         // Überschrift der nach Zustand gefilterten Liste (?zustand=, plant_overview.go)
	// ?new=<typ>&parent=<id>: Formular Infrastruktur hinzufügen vorbelegt öffnen (nur mit CanEditInfra)
	NewType, NewParent string
	NewEquipment       bool // ?new=betriebsmittel: „Neues Gerät“ – nur Arten des Bereichs, keine vorgewählt
	NewTypes           []infraTypeOption
}

// constructionCreateView: Haken beim Anlegen (Vorlage „construction-create“).
type constructionCreateView struct {
	Show     bool
	Projects []constructionProjectOption
}

type InfraNodeView struct {
	ID               string
	ParentID         string
	Name             string
	Path             string // „Halle A › Linie 1 › Presse“ (Auswahllisten)
	Type             string
	TypeLabel        string
	TypeIcon         string
	TypeBg           string
	Description      string
	Location         string
	Manufacturer     string
	ManufacturerID   string
	ManufacturerName string
	Model            string
	SerialNo         string
	InstalledAt      string // JJJJ-MM-TT
	CostCenterID     string
	CostCenterNumber string
	CostCenterName   string
	Children         []InfraNodeView
	// StdCan: was die Person an diesem Knoten mit den Standardtasten darf (nur Seite „Infrastruktur“,
	// infraStdRights): „cut“ ausschneiden, „mark“ zum Löschen vormerken, „into“ hier einfügen (Ziel).
	StdCan string

	// Projektmodus (markConstruction, construction_tree.go): Construction = im Bau; Locked = für
	// die Person gesperrt (nur Name und Typ, keine Unteranlagen, kein Verweis). Projekt und
	// Mitgliederzahl nur bei sichtbaren Knoten im Bau (Projektname nur mit Sicht auf das Projekt).
	Construction, Locked bool
	ConstructionProject  string
	ConstructionMembers  int
}

// InstalledLabel: Inbetriebnahme als TT.MM.JJJJ.
func (v InfraNodeView) InstalledLabel() string {
	if t, err := time.Parse("2006-01-02", v.InstalledAt); err == nil {
		return t.Format("02.01.2006")
	}
	return v.InstalledAt
}

type infraTypeOption struct{ Key, Label, Icon, Bg string }

// infraTypes in der Reihenfolge der Hierarchie (Gebaeude → Gerät); das Symbol
// (Tabler-Klasse) kommt aus der Symbol-Tabelle (icons.go).
var infraTypes = []infraTypeOption{
	{"building", "Gebäude", "", "rgba(99,102,241,.2)"},
	{"group", "Ordner", "", "color-mix(in srgb,var(--muted) 20%,transparent)"},
	{"drying_chamber", "Trockenkammer", "", "rgba(234,88,12,.2)"}, // Reiter „Bauteile“ (chamber.go)
	{"line", "Linie", "", "rgba(79,110,247,.2)"},
	{"plant", "Anlage", "", "rgba(16,185,129,.2)"},
	{"device", "Gerät", "", "rgba(245,158,11,.2)"},
	{"building_part", "Gebäudeteil", "", "var(--ok-soft)"},
	{"building_system", "Gebäudetechnik", "", "var(--info-soft)"},
	{"vehicle", "Fahrzeug", "", "color-mix(in srgb,var(--accent) 20%,transparent)"},
	{"trailer", "Anhänger", "", "color-mix(in srgb,var(--accent) 12%,transparent)"},
	{"pressure_device", "Druckgerät", "", "var(--warn-soft)"},
	{"hydraulic_unit", "Hydraulikaggregat", "", "color-mix(in srgb,var(--accent2) 20%,transparent)"},
	{"hose", "Schlauchleitung", "", "color-mix(in srgb,var(--accent2) 12%,transparent)"},
}

// infraTypeLabel: deutsche Bezeichnung eines Typs; unbekannt → der Schlüssel.
func infraTypeLabel(typ string) string {
	for _, t := range infraTypes {
		if t.Key == typ {
			return t.Label
		}
	}
	return typ
}

func infraTypeOf(key string) (infraTypeOption, bool) {
	for _, t := range infraTypes {
		if t.Key == key {
			t.Icon = infraTypeIcon(key)
			return t, true
		}
	}
	return infraTypeOption{}, false
}

func infraNodeView(i *infrastructure.Infrastructure) InfraNodeView {
	t, _ := infraTypeOf(string(i.Type))
	v := InfraNodeView{
		ID: i.ID, Name: i.Name, Type: string(i.Type),
		TypeLabel: t.Label, TypeIcon: t.Icon, TypeBg: t.Bg,
		Description: i.Description, Location: i.Location,
		Manufacturer: i.Manufacturer, ManufacturerName: i.ManufacturerName,
		Model: i.Model, SerialNo: i.SerialNo,
		CostCenterNumber: i.CostCenterNumber, CostCenterName: i.CostCenterName,
	}
	if i.ParentID != nil {
		v.ParentID = *i.ParentID
	}
	if i.InstalledAt != nil {
		v.InstalledAt = *i.InstalledAt
	}
	if i.CostCenterID != nil {
		v.CostCenterID = *i.CostCenterID
	}
	if i.ManufacturerID != nil {
		v.ManufacturerID = *i.ManufacturerID
	}
	for _, c := range i.Children {
		v.Children = append(v.Children, infraNodeView(c))
	}
	sortInfraNodes(v.Children)
	return v
}

// sortInfraNodes: nach Ebene (Gebaeude vor Linie …), dann Name – der Baum
// kommt aus einer Map und hätte sonst bei jedem Aufruf eine andere Reihenfolge.
func sortInfraNodes(nodes []InfraNodeView) {
	rank := func(t string) int {
		for i, x := range infraTypes {
			if x.Key == t {
				return i
			}
		}
		return len(infraTypes)
	}
	sort.SliceStable(nodes, func(a, b int) bool {
		if ra, rb := rank(nodes[a].Type), rank(nodes[b].Type); ra != rb {
			return ra < rb
		}
		return strings.ToLower(nodes[a].Name) < strings.ToLower(nodes[b].Name)
	})
}

// flattenNodes: Baum als Liste mit Pfad; skipID laesst ein Element samt
// Unterbaum weg (als Übergeordnetes ist weder es selbst noch ein Kind erlaubt).
func flattenNodes(nodes []InfraNodeView, prefix, skipID string) []InfraNodeView {
	var flat []InfraNodeView
	for _, n := range nodes {
		if skipID != "" && n.ID == skipID {
			continue
		}
		path := n.Name
		if prefix != "" {
			path = prefix + " › " + n.Name
		}
		flat = append(flat, InfraNodeView{ID: n.ID, ParentID: n.ParentID, Name: n.Name, Path: path, Type: n.Type, TypeIcon: n.TypeIcon, TypeLabel: n.TypeLabel})
		flat = append(flat, flattenNodes(n.Children, path, skipID)...)
	}
	return flat
}

// infraTypeCounts zählt die Knoten je Typ aus dem Baum, den die Person sieht. Die Zählzeile der
// Seite „Infrastruktur“ verrät so keine verborgenen Unteranlagen (Anlagen im Bau).
func infraTypeCounts(flat []InfraNodeView) map[string]int {
	counts := map[string]int{}
	for _, n := range flat {
		counts[n.Type]++
	}
	return counts
}

// infraTreeRaw: der ganze Anlagenbaum OHNE Bau-Sperre – nur für infraTreeFor und die Ausnahmen in
// TestInfraTreeRawCallers (Schnellübersicht, B2); Seiten nehmen infraTreeFor (construction_tree.go).
func (h *Handler) infraTreeRaw(ctx context.Context) []InfraNodeView {
	out, _ := h.infraTreeLoad(ctx)
	return out
}

// infraTreeLoad: wie infraTreeRaw, aber mit Fehler (Seiten melden ihn statt einer leeren Liste).
func (h *Handler) infraTreeLoad(ctx context.Context) ([]InfraNodeView, error) {
	tree, err := h.infra.GetTree(ctx)
	if err != nil {
		componentLog("infrastruktur").Warn().Err(err).Msg("baum laden")
		return nil, err
	}
	var out []InfraNodeView
	for _, i := range tree {
		out = append(out, infraNodeView(i))
	}
	sortInfraNodes(out)
	return out, nil
}

func (h *Handler) Infrastructure(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	data := InfraPageData{
		BaseData: h.baseData(r, "infrastructure", "Infrastruktur", "Schnellzugriff"),
		Types:    infraTypes, Message: q.Get("msg"), Error: q.Get("err"),
	}
	nodes, loadErr := h.infraTreeForErr(r)
	if loadErr != nil {
		data.Error = infraErrText(loadErr)
	}
	data.Tree = nodes
	data.AllNodes = flattenNodes(data.Tree, "", "")
	if tagIDs := h.categoryFilterIDs(r, "infrastructure"); tagIDs != nil {
		data.Tree = pruneInfraTree(data.Tree, tagIDs) // Pfad zu Treffern bleibt sichtbar
	}
	if data.NewFrame {
		h.infraStdRights(r, data.Tree)
		data.infraInto = h.infraStdInto(r)
	}
	data.Stats = infraTypeCounts(data.AllNodes) // nur Sichtbares zählen (Anlagen im Bau, Abteilungen)
	data.DueObligations = h.dueObligationsFor(r)
	data.EasyTexts = h.easyTextCatalog(ctx)
	if data.SetupView = h.seesArea(r, setupRef); data.SetupView {
		data.SetupEdit = h.setupCan(r, permSetupEdit, "")
		data.SetupAdmin = h.setupCan(r, permSetupAdmin, "")
		data.SetupCatalog = h.setupCatalog(ctx)
	}
	if data.DowntimeView = h.seesArea(r, "downtime"); data.DowntimeView {
		data.DowntimeEdit = h.setupCan(r, permDowntimeEdit, "")
		data.DowntimeAdmin = h.setupCan(r, permDowntimeAdmin, "")
		data.DowntimeCatalog = h.downtimeCatalog(ctx)
		data.DowntimeCatalog.Archive = h.coreMay(r, permDowntimeEdit) // wie /core/settings/downtime-web
	}
	data.ConstructionCreate.Show, data.ConstructionCreate.Projects = h.constructionCreateOptions(r)
	if data.CanEditInfra {
		visible := make(map[string]bool, len(data.AllNodes))
		for _, n := range data.AllNodes {
			visible[n.ID] = true
		}
		data.NewType, data.NewParent = infraNewFromQuery(q, func(id string) bool { return visible[id] })
		data.NewTypes = data.Types
		if q.Get("new") == infraNewEquipment {
			data.NewEquipment, data.NewTypes = true, equipmentNewTypes()
		}
	}
	if data.NewFrame {
		if sel := q.Get("sel"); bareUUIDRe.MatchString(sel) && q.Get("open") == "" { // alte Auswahl-Adresse
			v := r.URL.Query()
			v.Del("sel")
			v.Set("open", sel)
			http.Redirect(w, r, "/infrastructure?"+v.Encode(), http.StatusFound)
			return
		}
		data.Rows = infraListRows(data.Tree)
		for i := range data.Rows { // der Kategorie-Filter geht beim Oeffnen nicht verloren
			data.Rows[i].URL = infraTreeURL(data.Rows[i].ID, q.Get("tag"))
		}
		if state := q.Get("zustand"); state != "" { // aus der Übersicht: genau die gezählten Anlagen
			o, err := h.plantOverviewFor(r)
			if ids, ok := o.idsIn(state); ok {
				if err != nil {
					data.Error = infraErrText(err)
				}
				data.StateFilter = plantStateLabel[state]
				data.Rows = slices.DeleteFunc(data.Rows, func(x infraListRow) bool { return !ids[x.ID] })
				for i := range data.Rows {
					data.Rows[i].Depth = 0
				}
			}
		}
		if q.Get("export") == "csv" {
			writeInfraCSV(w, data.Rows, data.Lang)
			return
		}
		open := q.Get("open")
		if !bareUUIDRe.MatchString(open) {
			open = ""
		}
		h.attachInfraFrame(r, &data.BaseData, &infraFrame{Page: "list"}, nodes, open)
	}
	h.render(w, "infrastructure", data)
}

// infraNewFromQuery liest ?new=<typ>&parent=<id>. Unbekannter Typ -> nichts
// vorbelegen; parent nur, wenn es eine UUID ist und im sichtbaren Baum steht.
func infraNewFromQuery(q url.Values, visible func(id string) bool) (typ, parent string) {
	if _, ok := infraTypeOf(q.Get("new")); !ok {
		return "", ""
	}
	typ = q.Get("new")
	if p := q.Get("parent"); isUUIDString(p) && visible(p) {
		parent = p
	}
	return typ, parent
}

// infraDetailHideTabs: true, wenn die Maschinen-Reiter beim Typ entfallen.
func infraDetailHideTabs(typ string) bool { return !infraMachineTabs(typ) }

// infraRedirect: zurueck auf eine Seite mit Hinweis (msg) oder Fehler (err).
func infraRedirect(w http.ResponseWriter, r *http.Request, target, msg string, err error) {
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	if err != nil {
		target += sep + "err=" + url.QueryEscape(infraErrText(err))
	} else if msg != "" {
		target += sep + "msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// infraErrText: Fehler für die Anzeige – bekannte Fälle mit eigenem Satz (friendlyDBError), die
// Ablehnung eines Auslösers mit dessen Satz, jeder andere technische Fehler allgemein (nie der
// Wortlaut der Datenbank; database.UserError protokolliert ihn).
func infraErrText(err error) string {
	if s := friendlyDBError(err); s != err.Error() {
		return s
	}
	return database.UserError(err).Error()
}

// infraParentAllowed: darf die Person unter diesem Element anlegen bzw. ein Element
// dorthin hängen? Wie beim Verschieben (tree_move.go): Recht infrastructure.edit am Ziel
// in dessen Abteilung; die oberste Ebene ("") nur mit dem Recht überall.
func (h *Handler) infraParentAllowed(r *http.Request, parentID string) error {
	const perm = "infrastructure.edit"
	if h.rbac == nil {
		return errors.New("Keine Berechtigung für das übergeordnete Element")
	}
	if parentID == "" {
		if all, _ := h.scopeHome(r, perm); !all {
			return errors.New("Auf die oberste Ebene darf nur, wer die Infrastruktur überall bearbeiten darf")
		}
		return nil
	}
	if !h.hasPermRec(r, perm, "infrastructure", parentID) {
		return errors.New("Keine Berechtigung für das übergeordnete Element")
	}
	return nil
}

// InfraCreate: POST /infrastructure – legt das Element an und oeffnet es im
// Reiter „Stammdaten“, damit alle weiteren Angaben sofort ergaenzt werden.
func (h *Handler) InfraCreate(w http.ResponseWriter, r *http.Request) {
	if !h.canEditInfra(r) {
		http.Error(w, "keine berechtigung (Infrastruktur bearbeiten)", http.StatusForbidden)
		return
	}
	r.ParseForm()
	ctx := r.Context()
	parentID := strings.TrimSpace(r.FormValue("parent_id"))
	back := "/infrastructure"
	if parentID != "" && r.FormValue("from") == "detail" {
		back = "/infrastructure/" + parentID + "?tab=overview"
	}
	name := strings.TrimSpace(r.FormValue("name"))
	t, ok := infraTypeOf(r.FormValue("type"))
	switch {
	case name == "":
		infraRedirect(w, r, back, "", errors.New("Bitte einen Namen angeben"))
		return
	case !ok:
		infraRedirect(w, r, back, "", errors.New("Bitte einen Typ wählen"))
		return
	}
	in := &infrastructure.CreateInput{
		Name: name, Type: infrastructure.InfraType(t.Key),
		Location:       strings.TrimSpace(r.FormValue("location")),
		SerialNo:       strings.TrimSpace(r.FormValue("serial_no")),
		Model:          strings.TrimSpace(r.FormValue("model")),
		Description:    strings.TrimSpace(r.FormValue("description")),
		ManufacturerID: optionalID(r.FormValue("manufacturer_id")),
		CostCenterID:   optionalID(r.FormValue("cost_center_id")),
	}
	if parentID != "" {
		if _, err := h.infra.GetByID(ctx, parentID); err != nil {
			infraRedirect(w, r, back, "", errors.New("Das übergeordnete Element gibt es nicht (mehr)"))
			return
		}
		in.ParentID = &parentID
	}
	// Recht am übergeordneten Element (mit Abteilung), oberste Ebene nur mit dem Recht überall
	if err := h.infraParentAllowed(r, parentID); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	// Haken „als Anlage im Bau anlegen“ (Projektmodus, construction_switch.go): Sonderrecht am
	// übergeordneten Element (oberste Ebene: überall) und Sicht auf das Projekt; ohne Schalter zählt er nicht
	construction, projectID, status, msg := h.constructionCreateArg(r, parentID)
	if status == http.StatusForbidden {
		setErrHead(w, msg)
		http.Error(w, msg, status)
		return
	} else if status != 0 {
		infraRedirect(w, r, back, "", errors.New(msg))
		return
	}
	if construction {
		if h.Mirror().On {
			h.mirrorRefuse(w, r)
			return
		}
		h.infraCreateConstruction(w, r, in, projectID, t.Label, back)
		return
	}
	node, err := h.infraCreateLocked(r, in, parentID)
	if err != nil {
		componentLog("infrastruktur").Error().Err(err).Msg("anlegen")
		infraRedirect(w, r, back, "", err)
		return
	}
	h.addHistory(ctx, "infrastructure", node.ID, "create", "", "", name, t.Label+" angelegt", getUser(r).ID)
	infraRedirect(w, r, "/infrastructure/"+node.ID+"?tab=master",
		t.Label+" „"+name+"“ angelegt – jetzt die weiteren Stammdaten ergänzen und speichern.", nil)
}

// infraCreateLocked: Bau-Sperre nehmen, unter ihr prüfen und schreiben. Die Freigabe hängt an defer
// (auch bei einem Panic); geantwortet wird erst danach.
func (h *Handler) infraCreateLocked(r *http.Request, in *infrastructure.CreateInput, parentID string) (*infrastructure.Infrastructure, error) {
	release, err := h.infraWriteLock(r, func() error { return h.infraParentAllowed(r, parentID) })
	if err != nil {
		return nil, err
	}
	defer release()
	if infraInLockHook != nil {
		infraInLockHook()
	}
	return h.infra.Create(r.Context(), in)
}

// infraCreateConstruction: Anlage anlegen und in derselben Transaktion als Anlage im Bau
// kennzeichnen (setConstruction); danach gilt der Stand der Anlagen im Bau als verworfen.
func (h *Handler) infraCreateConstruction(w http.ResponseWriter, r *http.Request, in *infrastructure.CreateInput, projectID, typeLabel, back string) {
	ctx := r.Context()
	uid := getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	node, err := h.infra.CreateTx(ctx, tx, in)
	if err != nil {
		componentLog("infrastruktur").Error().Err(err).Msg("anlegen im bau")
		infraRedirect(w, r, back, "", database.Refused(err))
		return
	}
	if err := historyTx(ctx, tx, "infrastructure", node.ID, "create", "", "", in.Name, typeLabel+" angelegt", uid); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if err := h.setConstruction(ctx, tx, r, node.ID, projectID, uid, nil); err != nil {
		infraRedirect(w, r, back, "", constructionUserErr(err))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	h.forgetConstruction()
	infraRedirect(w, r, "/infrastructure/"+node.ID+"?tab=master",
		typeLabel+" „"+in.Name+"“ als Anlage im Bau angelegt – jetzt die weiteren Stammdaten ergänzen und speichern.", nil)
}

type InfraDetailData struct {
	BaseData
	PlannedStops     []plannedStopEntry // geplante Stillstände samt Unteranlagen (planned_stop.go)
	HideMachineTabs  bool               // Typ ohne Maschinen-Reiter (Rüsten, Meldetexte, Stillstand); Nullwert = sichtbar
	LinkCount        int                // Zahl am Reiter „Verknüpfungen“
	Links            assetLinkSet       // Standort, „Gehört zu“, „Versorgt“ (Block in den Stammdaten)
	LinkSupplies     bool               // „Versorgt“ ist für diesen Typ erlaubt
	LinkErr          error              // Laden der Verknüpfungen gescheitert
	Node             InfraNodeView
	Children         []InfraNodeView
	Parent           *InfraNodeView
	ParentPath       string   // Pfad des Übergeordneten (Anzeige im Picker)
	ParentExclude    []string // als Übergeordnetes nicht wählbar: das Element selbst und seine Unteranlagen
	Types            []infraTypeOption
	HistoryModules   []infraHistoryModule
	CommentRefs      []InfraCommentRefOption
	PartnerLinks     []PartnerLink
	SupplierID       string
	ServiceID        string
	ServiceName      string
	Departments      []deptView
	DepartmentID     string // eigene Abteilung der Anlage
	EffectiveDept    string // wirksame Abteilung (ggf. geerbt)
	DeptInherited    bool
	ResponsibleID    string   // eigene Verantwortliche/r (migrations/127)
	EffectiveRespID  string   // wirksame Person (ggf. geerbt)
	EffectiveResp    string   // deren Name
	RespFromID       string   // geerbt von diesem Element ("" = eigene Angabe)
	RespFromName     string   // dessen Name
	HMI              hmiPerms // Reiter „HMI“: ansehen / bedienen / einrichten
	KioskTerminalID  string   // zugeordnetes Kiosk-Terminal (migrations/169)
	KioskTerminals   []kioskTerminalOption
	CanKioskAssign   bool // Auswahl „Kiosk-Terminal“: hmi.manage für diese Anlage
	Message, Error   string
	ObKinds          []obligationKindView // Reiter „Prüfungen & Nachweise“: nur Arten mit Sicht (infra_obligation_view.go)
	LegalDuties      []legalDutyOption // neuer Rahmen: Auswahl „Pflicht aus dem Rechtskataster“ (legal_duties.go)
	LegalDutyAdd     bool              // „+“ daneben: legal.edit überall
	LegalView        bool              // Verknüpfung zur Vorschrift zeigen
	ObEditKinds      []obligationKindDef  // Arten, die die Person anlegen und ändern darf
	CanForm          bool                 // Prüfprotokoll als PDF (forms.print)
	Partners         []partnerOption      // Auswahl „Lieferant“ im Pflichtenheft (nur wenn eine Art bearbeitet werden darf)
	ObligationCount  int                  // sichtbare, nicht ersetzte Einträge (Zähler am Reiter)
	Hoses            *hoseView            // Schlauchliste im Reiter „Verknüpfungen“ (hoses.go); nil = nicht zeigen
	OrdersDefault    bool                 // neue Pflicht: „Wartungsauftrag erzeugen“ vorbelegt (nicht bei Maschinen)
	ObligationDue    int                  // davon überfällig oder im Vorlauf
	HMIBar           SortBar              // Sortierung „Letzte Zugriffe“ am HMI (Vorlage, das Skript lädt neu)
	ObligationBar    SortBar              // Sortierung der Nachweise
	ObligationHasLog bool                 // mindestens ein Nachweis vorhanden (Leiste zeigen)
	Users            []UserOption         // Verantwortliche
	Today            string               // JJJJ-MM-TT (Formular „erledigt am“)
	EasyTexts        []easyText           // Reiter „Meldetexte“ (easy_texts.go)
	EasyTextCount    int                  // davon an dieser Anlage wirksam
	SetupTab         setupInfraTab        // Reiter „Rüsttasten“ und Höchstdauer (setup_catalog.go)
	DowntimeTab      downtimeInfraTab     // Reiter „Stillstandsgründe“ (downtime_catalog.go)
	RecordKinds      map[string]bool      // Arten im Reiter „Vorgänge“ (Ansichtsrecht)
	WorkTab          workInfraTab         // Reiter „Arbeitszeiten“ (work_times_web.go)
	SetupState       string               // Kennzeichen "running" / "fault" / "" (setup_easy.go)
	Chamber          []chamberGroup       // Trockenkammer: Reiter „Bauteile“ (chamber.go)
	ChamberNOK       int                  // davon NOK
	ChamberParts     []chamberPartOption  // Vorschlagsliste „Typ (Ersatzteil)“
	CanReportNOK     bool                 // „OK bestätigen“ (Recht wie Umschalten)
	ESPPDHTab        bool                 // Reiter „ESPPDH“: Gerät hier und Recht dafür (infra_esppdh.go)
	ConstructionCard constructionCard     // Karte „Projektmodus“ im Reiter Stammdaten (construction_switch.go)
	CompanyTab       bool                 // Reiter „Firma“: oberster Knoten (company_web.go)
	ReadingsTab      bool                 // Reiter „Messwerte“: Anlage hat Messgrößen (readings_web.go)
	GaugeTab         bool                 // Reiter „Messmittel“: gauges.view für diese Anlage (gauges_detail.go)
	LabTab           bool                 // Reiter „Laborprüfungen“: lab.view für diese Anlage, nur neuer Rahmen (lab_nok.go)
	ToolingTab       bool                 // Reiter „Werkzeuge“: tooling.view für diese Anlage, nur neuer Rahmen (tooling_places.go)
	BMTab            bool                 // Reiter „Betriebsmittel“: etwas darauf gebucht (infra_bm_tab.go)
	SitePlanTab      bool                 // Reiter „Lageplan“: Editor (siteplan_edit.go)
}

func (h *Handler) InfraDetail(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	node, err := h.infra.GetByID(ctx, id)
	if err != nil {
		http.Redirect(w, r, "/infrastructure", http.StatusFound)
		return
	}
	q := r.URL.Query()
	sight := h.infraHistorySightOf(r, id) // einmal je Aufruf: Filter-Haken und Bezugsauswahl
	data := InfraDetailData{
		BaseData:       h.baseData(r, "infrastructure", node.Name, "Untergeordnete Anlagen"),
		Node:           infraNodeView(node),
		Types:          infraTypes,
		HistoryModules: h.infraHistoryPageModules(r, id, sight),
		CommentRefs:    h.infraCommentRefOptions(r, id, sight),
		HMI:            h.hmiPermsFor(r),
		Message:        q.Get("msg"), Error: q.Get("err"),
	}
	data.HideMachineTabs = infraDetailHideTabs(string(node.Type))
	var subtree []string
	for sid := range infraSubtreeIDs(h.infraTreeFor(r), id) {
		subtree = append(subtree, sid)
	}
	data.PlannedStops = h.plannedStopsFor(r, subtree)
	data.PartnerLinks, data.SupplierID, data.ServiceID = h.infraPartnerLinks(ctx, id)
	for _, l := range data.PartnerLinks {
		if l.Role == "service" {
			data.ServiceName = l.Name // bleibt in der Auswahl sichtbar, auch wenn kein Lieferant
		}
	}
	data.HMIBar = h.sortBar(r, "hmi", h.sortMode(r, "hmi"), r.URL.Path+"?tab=hmi", "")
	obMode := h.sortMode(r, "obligations")
	data.ObKinds = h.obligationKindsOf(ctx, r, id, obMode)
	if !data.NewFrame { // „Abnahme“ gibt es nur im neuen Rahmen
		data.ObKinds = slices.DeleteFunc(data.ObKinds, func(k obligationKindView) bool { return k.Def.Key == "acceptance" })
	}
	data.ObligationBar = h.sortBar(r, "obligations", obMode, r.URL.Path+"?tab=checks", "")
	data.ObligationDue, data.ObligationCount, data.ObligationHasLog = obligationSummary(data.ObKinds)
	data.ObEditKinds = obligationEditKinds(data.ObKinds)
	data.CanForm = h.hasPermRec(r, permFormsPrint, "infrastructure", data.Node.ID)
	data.OrdersDefault = infraTypeGroup(data.Node.Type) != "machines"
	for _, k := range data.ObEditKinds {
		if k.HasStatus { // Auswahl „Lieferant“ nur, wenn ein Pflichtenheft angelegt oder geändert werden darf
			data.Partners = h.obligationPartnerOptions(ctx)
		}
	}
	data.HMI.Kiosk = h.kioskPerm(r, permHMIKiosk, id) // Reiter „HMI“ und Knöpfe: Recht für diese Anlage
	data.ESPPDHTab = h.infraESPPDHTab(r, id)
	data.GaugeTab = h.infraGaugeTab(r, id)
	data.ToolingTab = data.NewFrame && h.infraToolingTab(r, id)
	data.LabTab = data.NewFrame && h.infraLabTab(r, id)
	data.ReadingsTab = h.infraReadingsTab(r, id)
	data.BMTab = h.infraBMTab(ctx, id)
	data.ConstructionCard = h.constructionCardFor(r, id)
	data.CompanyTab = companyTabFor(data.Node.ParentID, h.canViewInfra(r))
	data.Today = time.Now().Format("2006-01-02")
	data.EasyTexts = h.infraEasyTexts(ctx, id)
	data.SetupTab = h.infraSetupTab(ctx, id)
	data.DowntimeTab = h.infraDowntimeTab(ctx, id)
	data.RecordKinds = h.infraRecordKindsVisible(r, id)
	data.WorkTab = h.infraWorkTab(ctx, id, h.canPlannerView(r))
	data.SetupState = h.setupPlantState(ctx, id)
	data.Links, data.LinkErr = h.loadAssetLinks(r, id) // Zahl am Reiter „Verknüpfungen“ und Block „Standort und Zugehörigkeit“
	data.LinkCount = data.Links.Count()
	if data.Hoses, err = h.loadHoses(r, id, string(node.Type), data.Node.ParentID); err != nil {
		componentLog("infrastruktur").Warn().Err(err).Msg("schlauchliste")
	}
	if data.CanEditInfra { // Block „Standort und Zugehörigkeit“ nur im Fenster Stammdaten
		data.LinkSupplies = assetLinkSuppliesAllowed(string(node.Type))
	}
	if string(node.Type) == chamberType {
		data.Chamber, data.ChamberNOK = h.chamberGroups(ctx, id)
		h.chamberTicketSight(r, data.Chamber)
		data.CanReportNOK = h.mayReportNOK(r, id)
		if data.CanEditInfra {
			data.ChamberParts = h.chamberParts(ctx)
		}
	}
	for _, t := range data.EasyTexts {
		if t.Assigned || t.InheritedFrom != "" {
			data.EasyTextCount++
		}
	}
	if data.CanEditInfra || data.CanInfraObligations || len(data.ObEditKinds) > 0 { // Verantwortliche (Stammdaten, Prüfpflichten)
		data.Users = h.assigneeOptions(ctx)
	}
	if data.NewFrame && h.canLegalView(r) {
		data.LegalView = true
		if len(data.ObEditKinds) > 0 {
			data.LegalDuties, data.LegalDutyAdd = h.legalDutyOptions(ctx), h.hasPermEverywhere(r, permLegalEdit)
		}
	}
	if v := data.Hoses; v != nil {
		v.Name = data.Node.Name
		if v.CanAdd {
			if v.Users = data.Users; v.Users == nil {
				v.Users = h.assigneeOptions(ctx)
			}
		}
	}
	if data.CanEditInfra {
		data.Departments = h.loadDepartments(ctx)
		// als Übergeordnetes nicht wählbar: das Element selbst und seine Unteranlagen
		// (Baum der Person: Unteranlagen gesperrter Anlagen im Bau nennt die Seite nicht, auch nicht
		// als Kennung – die Auswahl zeigt sie ohnehin nicht)
		for sid := range infraSubtreeIDs(h.infraTreeFor(r), id) {
			data.ParentExclude = append(data.ParentExclude, sid)
		}
		sort.Strings(data.ParentExclude)
		if node.ParentID != nil {
			data.ParentPath = h.infraPath(ctx, *node.ParentID)
		}
		data.CanKioskAssign = h.kioskPerm(r, permHMIManage, id)
		if data.CanKioskAssign { // Auswahl „Kiosk-Terminal“ (kiosk_terminals.go)
			_ = h.db.QueryRow(ctx, `SELECT COALESCE(kiosk_terminal_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id).Scan(&data.KioskTerminalID)
			data.KioskTerminals = h.kioskTerminalOptions(ctx, data.KioskTerminalID)
		}
	}
	data.DepartmentID, data.EffectiveDept, data.DeptInherited = h.infraEffectiveDept(ctx, id)
	resp := h.infraEffectiveResp(ctx, id)
	data.ResponsibleID, data.EffectiveRespID, data.EffectiveResp = resp.OwnID, resp.ID, resp.Name
	data.RespFromID, data.RespFromName = resp.FromID, resp.FromName
	if children, err := h.infra.List(ctx, &id, ""); err == nil {
		for _, c := range children {
			data.Children = append(data.Children, infraNodeView(c))
		}
		sortInfraNodes(data.Children)
	}
	// Projektmodus: Unteranlagen im Bau ausgegraut (Nicht-Mitglieder) bzw. mit Schild, die Anlage
	// selbst mit Streifen für Mitglieder (gesperrt ist sie hier nie – ConstructionInfraMiddleware)
	cs, project := h.constructionTreeSight(r)
	data.Children = markConstruction(data.Children, cs, project)
	if self := markConstruction([]InfraNodeView{data.Node}, cs, project); len(self) == 1 && !self[0].Locked {
		data.Node.Construction = self[0].Construction
		data.Node.ConstructionProject, data.Node.ConstructionMembers = self[0].ConstructionProject, self[0].ConstructionMembers
	}
	if node.ParentID != nil {
		if parent, err := h.infra.GetByID(ctx, *node.ParentID); err == nil {
			pv := infraNodeView(parent)
			data.Parent = &pv
		}
	}
	// Reiter „Lageplan“ (siteplan_edit.go): nur neuer Rahmen, nur aktive Anlagen mit Bearbeiten-Recht
	data.SitePlanTab = data.NewFrame && data.CanEditInfra && node.Active && h.hasPermRec(r, permSitePlanEdit, "infrastructure", id)
	if data.NewFrame {
		nodes, loadErr := h.infraTreeForErr(r)
		if loadErr != nil {
			data.Error = infraErrText(loadErr)
		}
		h.attachInfraFrame(r, &data.BaseData, &infraFrame{Page: "detail", ID: id, Name: data.Node.Name, Prj: h.infraProjectBandFor(r, id, data.ConstructionCard),
			Edit: data.CanEditInfra && h.hasPermRec(r, "infrastructure.edit", "infrastructure", id),
			Tabs: infraDetailTabs(infraTabFlags{Type: data.Node.Type, CanEdit: data.CanEditInfra, HideMachine: data.HideMachineTabs,
				HMI: data.HMI.View || data.HMI.Manage || data.HMI.Kiosk, ESPPDH: data.ESPPDHTab, Gauge: data.GaugeTab, Readings: data.ReadingsTab, Tooling: data.ToolingTab, Lab: data.LabTab, Top: data.CompanyTab, BM: data.BMTab, SitePlan: data.SitePlanTab})}, nodes, id)
	}
	t, _ := h.tmpl.Clone()
	t = bindLang(t, data.Lang)
	parsePages(t, "infra_detail.gohtml")
	t.ExecuteTemplate(w, frameTemplateName(data), data) // klassisch oder neuer Rahmen
}

// InfraUpdate: POST /infrastructure/{id}/edit – alle Stammdaten aus dem
// Reiter „Stammdaten“ (inkl. Typ, Übergeordnet, Partner, Abteilung).
func (h *Handler) InfraUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.canEditInfra(r) {
		http.Error(w, "keine berechtigung (Infrastruktur bearbeiten)", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	// Recht an genau diesem Element (in seiner Abteilung)
	if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "keine berechtigung (Infrastruktur bearbeiten in dieser Abteilung)", http.StatusForbidden)
		return
	}
	back := "/infrastructure/" + id + "?tab=master"
	r.ParseForm()
	// Übergeordnet und Abteilung ändern: nicht zugleich mit einer Verschiebung (tree_move.go)
	_, err := withTreeLock(func() (struct{}, error) { return struct{}{}, h.saveInfraMaster(ctx, r, id) })
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	infraRedirect(w, r, back, "Stammdaten gespeichert", nil)
}

// infraMasterBeforeWrite: nur für Tests – läuft zwischen Prüfung und Schreiben der
// Stammdaten (stellt eine gleichzeitige Verschiebung nach). Im Betrieb nil.
var infraMasterBeforeWrite func(id string)

func (h *Handler) saveInfraMaster(ctx context.Context, r *http.Request, id string) error {
	before, err := h.infraHistoryFields(ctx, id)
	if err != nil {
		return errors.New("Element nicht gefunden")
	}
	defer func() {
		// geaenderte Felder in den Reiter „Änderungen“ (auch bei teilweisem Speichern)
		after, err := h.infraHistoryFields(ctx, id)
		if err != nil {
			return
		}
		uid := getUser(r).ID
		for _, f := range after {
			if old := before.value(f.Label); old != f.Value {
				h.addHistory(ctx, "infrastructure", id, "update", f.Label, old, f.Value, "Stammdaten geändert", uid)
			}
		}
	}()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		return errors.New("Bitte einen Namen angeben")
	}
	t, ok := infraTypeOf(r.FormValue("type"))
	if !ok {
		return errors.New("Bitte einen Typ wählen")
	}
	installed := strings.TrimSpace(r.FormValue("installed_at"))
	if installed != "" {
		if _, err := time.Parse("2006-01-02", installed); err != nil {
			return errors.New("Ungültiges Datum der Inbetriebnahme")
		}
	}
	// seenParent: das Übergeordnete, gegen das geprüft wird (Rechte, Schleife). Gespeichert
	// wird nur, wenn es beim Schreiben noch dasselbe ist (siehe UPDATE unten).
	parentID, seenParent, err := h.infraMasterParent(ctx, r, id)
	if err != nil {
		return err
	}
	if err := h.infraMasterAllowed(ctx, r, id, parentID); err != nil {
		return err
	}
	if parentID != "" {
		// weder sich selbst noch eine eigene Unteranlage als Übergeordnetes
		var loop bool
		if err := h.db.QueryRow(ctx, `WITH RECURSIVE sub AS (
			SELECT id FROM infrastructure WHERE id = $1::uuid
			UNION SELECT i.id FROM infrastructure i JOIN sub ON i.parent_id = sub.id)
			SELECT EXISTS (SELECT 1 FROM sub WHERE id = $2::uuid)`, id, parentID).Scan(&loop); err != nil {
			return err
		}
		if loop {
			return errors.New("Übergeordnet darf weder das Element selbst noch eine seiner Unteranlagen sein")
		}
	}
	// Kiosk-Terminal nur mit hmi.manage für diese Anlage – Rechte vor dem Schreiben prüfen
	_, kioskSent := r.Form["kiosk_terminal_id"]
	kioskSent = kioskSent && h.kioskPerm(r, permHMIManage, id)
	kioskID := strings.TrimSpace(r.FormValue("kiosk_terminal_id"))
	if kioskSent && kioskID != "" && !kioskUUIDRe.MatchString(kioskID) {
		return errors.New("Unbekanntes Kiosk-Terminal")
	}
	if hook := infraMasterBeforeWrite; hook != nil {
		hook(id)
	}
	// Alles in einer Transaktion: scheitert ein Schritt (z. B. unbekannter Lieferant),
	// bleibt nichts gespeichert – auch nicht Typ, Übergeordnet und Datum. Kein halbes
	// Speichern, bei dem die Anlage trotz Fehlermeldung schon verschoben ist.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)                            // nach Commit ohne Wirkung
	if err := lockConstruction(ctx, tx); err != nil { // Umhängen und Einschalten nacheinander (Migration 260)
		return err
	}
	// Bau-Zustand unter der Sperre erneut prüfen: war er bei der Prüfung oben noch anders (das Ziel
	// wurde inzwischen zur Anlage im Bau), gilt jetzt dieselbe Regel wie beim Verschieben
	if parentID != seenParent {
		if err := h.infraConstructionMoveAllowed(r, tx, id, parentID); err != nil {
			return err
		}
	}
	// Typ, Übergeordnet, Datum nur, wenn das Übergeordnete seit der Prüfung gleich geblieben
	// ist. Die Sperre (withTreeLock in InfraUpdate) schützt nur diesen Server; die Bedingung
	// schützt auch gegen andere Schreibwege und den zweiten Server. Das UPDATE sperrt die Zeile
	// bis zum Ende der Transaktion.
	tag, err := tx.Exec(ctx, `UPDATE infrastructure SET type = $1::infra_type, parent_id = $2::uuid, installed_at = NULLIF($3, '')::date
		WHERE id = $4::uuid AND parent_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid`,
		t.Key, nullID(parentID), installed, id, seenParent)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("Inzwischen geändert – bitte neu laden")
	}
	// übrige Stammdaten (wie infrastructure.Repository.Update; den Namen des Herstellers
	// schreibt die Datenbank aus dem Geschäftspartner, Migration 390)
	if _, err := tx.Exec(ctx, `UPDATE infrastructure SET name=$1, description=$2, location=$3,
		serial_no=$4, manufacturer=$5, manufacturer_id=$6, model=$7, cost_center_id=$8, updated_at=NOW() WHERE id=$9::uuid`,
		name, strings.TrimSpace(r.FormValue("description")), strings.TrimSpace(r.FormValue("location")),
		strings.TrimSpace(r.FormValue("serial_no")), formManufacturer(r),
		optionalID(r.FormValue("manufacturer_id")), strings.TrimSpace(r.FormValue("model")),
		optionalID(r.FormValue("cost_center_id")), id); err != nil {
		return err
	}
	// Lieferant und Servicepartner (wie saveInfraPartnerRoles)
	if _, ok := r.Form["supplier_id"]; ok {
		if _, err := tx.Exec(ctx, `UPDATE infrastructure SET supplier_id = NULLIF($1, '')::uuid, service_partner_id = NULLIF($2, '')::uuid
			WHERE id = $3::uuid`, strings.TrimSpace(r.FormValue("supplier_id")), strings.TrimSpace(r.FormValue("service_partner_id")), id); err != nil {
			return err
		}
	}
	if _, ok := r.Form["department_id"]; ok {
		if _, err := tx.Exec(ctx, `UPDATE infrastructure SET department_id = $1 WHERE id = $2::uuid`, nullID(r.FormValue("department_id")), id); err != nil {
			return err
		}
	}
	if _, ok := r.Form["responsible_to"]; ok {
		if _, err := tx.Exec(ctx, `UPDATE infrastructure SET responsible_to = $1 WHERE id = $2::uuid`, nullID(r.FormValue("responsible_to")), id); err != nil {
			return err
		}
	}
	// Kiosk-Terminal (wie saveInfraKioskTerminal)
	if kioskSent {
		if kioskID == "" {
			if _, err := tx.Exec(ctx, `UPDATE infrastructure SET kiosk_terminal_id = NULL WHERE id = $1::uuid`, id); err != nil {
				return err
			}
		} else {
			tag, err := tx.Exec(ctx, `UPDATE infrastructure SET kiosk_terminal_id = $2::uuid WHERE id = $1::uuid
				AND (kiosk_terminal_id = $2::uuid OR EXISTS (SELECT 1 FROM kiosk_terminals WHERE id = $2::uuid AND active))`, id, kioskID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errors.New("Kiosk-Terminal nicht gefunden oder inaktiv")
			}
		}
	}
	return tx.Commit(ctx)
}

// infraMasterParent: welches Übergeordnete soll gespeichert werden? Das Formular schickt das
// Übergeordnete beim Laden als parent_from mit. Unverändert gelassen bleibt das jetzige –
// so holt das Speichern anderer Stammdaten ein inzwischen verschobenes Element nicht zurück.
// Geändert, obwohl jemand anderes es inzwischen verschoben hat: „Inzwischen geändert“.
// Ohne parent_from (ältere Formulare) muss parent_id dem jetzigen Übergeordneten entsprechen,
// sonst „Inzwischen geändert“ (Umhängen geht nur mit dem aktuellen Formular).
// Zweiter Wert: das jetzige Übergeordnete, wie es eben gelesen wurde ("" = oberste Ebene) –
// das Speichern setzt voraus, dass es beim Schreiben noch so ist.
func (h *Handler) infraMasterParent(ctx context.Context, r *http.Request, id string) (string, string, error) {
	parentID := strings.TrimSpace(r.FormValue("parent_id"))
	var curParent string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(parent_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id).Scan(&curParent); err != nil {
		return "", "", errors.New("Element nicht gefunden")
	}
	if _, ok := r.Form["parent_from"]; !ok {
		// Ältere Formulare ohne parent_from: ob das Element inzwischen verschoben wurde, ist
		// nicht erkennbar. Weicht parent_id vom jetzigen Übergeordneten ab, deshalb nicht
		// schreiben – sonst würde eine Verschiebung von jemand anderem still zurückgeholt.
		if parentID != curParent {
			return "", "", errors.New("Inzwischen geändert – bitte neu laden")
		}
		return curParent, curParent, nil
	}
	from := strings.TrimSpace(r.FormValue("parent_from"))
	if parentID == from {
		return curParent, curParent, nil
	}
	if from != curParent {
		return "", "", errors.New("Inzwischen geändert – bitte neu laden")
	}
	return parentID, curParent, nil
}

// infraMasterAllowed: Rechte für Übergeordnet und Abteilung, bevor etwas gespeichert wird.
// Neues Übergeordnetes nur mit Recht dort (wie beim Verschieben, oberste Ebene nur mit dem
// Recht überall); eine andere Abteilung nur, wenn man dort selbst bearbeiten darf –
// „erben“ wie beim neuen Übergeordneten.
func (h *Handler) infraMasterAllowed(ctx context.Context, r *http.Request, id, parentID string) error {
	var curParent, curDept string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(parent_id::text, ''), COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, id).Scan(&curParent, &curDept); err != nil {
		return errors.New("Element nicht gefunden")
	}
	if parentID != curParent {
		if parentID != "" {
			var exists bool
			if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id::text = $1)`, parentID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return errors.New("Das übergeordnete Element gibt es nicht (mehr)")
			}
		}
		if err := h.infraParentAllowed(r, parentID); err != nil {
			return err
		}
		// Anlage im Bau: aus dem Bau heraus, hinein oder in einen anderen nur mit dem Sonderrecht
		// (wie beim Verschieben, construction_tree.go)
		if err := h.infraConstructionMoveAllowed(r, h.db, id, parentID); err != nil {
			return err
		}
		if curParent == "" && parentID != "" {
			// der einzige oberste Knoten (Firmenstammdaten) bleibt oben – wie beim Verschieben
			var roots int
			if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM infrastructure WHERE parent_id IS NULL`).Scan(&roots); err != nil {
				return err
			}
			if roots <= 1 {
				return errors.New("Der oberste Knoten bleibt oben")
			}
		}
	}
	if _, ok := r.Form["department_id"]; ok {
		if dept := strings.TrimSpace(r.FormValue("department_id")); dept != curDept {
			if dept != "" && !h.hasPermIn(r, "infrastructure.edit", []string{dept}) {
				return errors.New("Keine Berechtigung, die Anlage dieser Abteilung zuzuordnen")
			}
			if dept == "" {
				if err := h.infraParentAllowed(r, parentID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type infraField struct{ Label, Value string }
type infraFields []infraField

func (f infraFields) value(label string) string {
	for _, x := range f {
		if x.Label == label {
			return x.Value
		}
	}
	return ""
}

// infraHistoryFields: lesbare Werte der Stammdaten fuer den Vergleich vor/nach dem Speichern.
func (h *Handler) infraHistoryFields(ctx context.Context, id string) (infraFields, error) {
	var typ, parent, location, desc, maker, model, serial, installed, supplier, service, cc, dept, resp, kiosk string
	err := h.db.QueryRow(ctx, `
		SELECT i.type::text, COALESCE(p.name, ''), COALESCE(i.location, ''), COALESCE(i.description, ''),
		       COALESCE(m.name, i.manufacturer, ''), COALESCE(i.model, ''), COALESCE(i.serial_no, ''),
		       COALESCE(to_char(i.installed_at, 'DD.MM.YYYY'), ''), COALESCE(s.name, ''), COALESCE(sp.name, ''),
		       COALESCE(cc.number || ' - ' || cc.name, ''), COALESCE(d.name, ''), COALESCE(TRIM(ru.first_name || ' ' || ru.last_name), ''),
		       COALESCE(kt.name, '')
		  FROM infrastructure i
		  LEFT JOIN kiosk_terminals kt ON kt.id = i.kiosk_terminal_id
		  LEFT JOIN infrastructure p ON p.id = i.parent_id
		  LEFT JOIN business_partners m ON m.id = i.manufacturer_id
		  LEFT JOIN business_partners s ON s.id = i.supplier_id
		  LEFT JOIN business_partners sp ON sp.id = i.service_partner_id
		  LEFT JOIN cost_centers cc ON cc.id = i.cost_center_id
		  LEFT JOIN departments d ON d.id = i.department_id
		  LEFT JOIN users ru ON ru.id = i.responsible_to
		 WHERE i.id = $1::uuid AND i.active`, id).Scan(&typ, &parent, &location, &desc, &maker, &model, &serial, &installed, &supplier, &service, &cc, &dept, &resp, &kiosk)
	if err != nil {
		return nil, err
	}
	var name string
	_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, id).Scan(&name)
	t, _ := infraTypeOf(typ)
	return infraFields{
		{"Name", name}, {"Typ", t.Label}, {"Übergeordnet", parent}, {"Standort", location}, {"Beschreibung", desc},
		{"Hersteller", maker}, {"Modell", model}, {"Seriennummer", serial}, {"In Betrieb seit", installed},
		{"Lieferant", supplier}, {"Servicepartner", service}, {"Kostenstelle", cc}, {"Abteilung", dept}, {"Verantwortlich", resp},
		{"Kiosk-Terminal", kiosk},
	}, nil
}

// infraEffectiveDept: eigene und wirksame Abteilung (ggf. geerbt) einer Anlage.
func (h *Handler) infraEffectiveDept(ctx context.Context, id string) (own, name string, inherited bool) {
	var effID string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE((SELECT department_id::text FROM infrastructure WHERE id = $1::uuid), ''),
		COALESCE((SELECT d.id::text FROM infrastructure_department x JOIN departments d ON d.id = x.department_id WHERE x.infrastructure_id = $1::uuid), ''),
		COALESCE((SELECT d.name FROM infrastructure_department x JOIN departments d ON d.id = x.department_id WHERE x.infrastructure_id = $1::uuid), '')`, id).
		Scan(&own, &effID, &name)
	return own, name, effID != "" && effID != own
}

// infraResp: Verantwortliche/r – eigene Angabe, wirksame Person und woher sie geerbt ist.
type infraResp struct{ OwnID, ID, Name, FromID, FromName string }

func (h *Handler) infraEffectiveResp(ctx context.Context, id string) (x infraResp) {
	var source, sourceName string
	_ = h.db.QueryRow(ctx, `SELECT COALESCE((SELECT responsible_to::text FROM infrastructure WHERE id = $1::uuid), ''),
		COALESCE(x.responsible_to::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
		COALESCE(x.source_id::text, ''), COALESCE(s.name, '')
		FROM (SELECT 1) one
		LEFT JOIN infrastructure_responsible x ON x.infrastructure_id = $1::uuid
		LEFT JOIN users u ON u.id = x.responsible_to
		LEFT JOIN infrastructure s ON s.id = x.source_id`, id).
		Scan(&x.OwnID, &x.ID, &x.Name, &source, &sourceName)
	if source != "" && source != id {
		x.FromID, x.FromName = source, sourceName
	}
	return x
}

// formManufacturer: Freitext „Hersteller“ aus einem Formular. Schickt das Formular die
// Auswahl manufacturer_id, zählt nur sie – den Namen schreibt die Datenbank aus dem
// Geschäftspartner (Migration 390). Ein alter Freitext würde sonst eine geleerte Auswahl
// wieder verbinden.
func formManufacturer(r *http.Request) string {
	if _, ok := r.Form["manufacturer_id"]; ok {
		return ""
	}
	return strings.TrimSpace(r.FormValue("manufacturer"))
}
