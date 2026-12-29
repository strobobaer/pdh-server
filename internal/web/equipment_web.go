package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// Bereich „Betriebsmittel“ (0.82.458, Entwurf docs/superpowers/specs/2026-12-27-betriebsmittel-rest-design.md):
// „Geräte & Fahrzeuge“ (Baum nach Zweigen und Liste) und „Prüffristen“ (equipment_deadlines.go). Es sind
// dieselben Anlagen wie unter Infrastruktur. Sichtbar ist, was der Anlagenbaum zeigt (aktiv, nicht gesperrt
// im Bau) UND in der Reichweite von equipment.view liegt; Anlagen ohne Abteilung sieht, wer das Recht
// irgendwo hat. Auch Standort- und Pfadnamen kommen nur aus dieser Menge.

const (
	permEquipmentView     = "equipment.view"
	permEquipmentAdmin    = "equipment.admin"
	equipmentURL          = "/betriebsmittel"
	equipmentDeadlinesURL = "/betriebsmittel/fristen"
)

// equipmentBranches: die Zweige der Geräteliste (Typgruppen ohne die Maschinen).
var equipmentBranches = []struct{ Key, Label, Icon string }{
	{"fleet", "Fuhrpark", "ti-truck"},
	{"pressure", "Druckluft, Hydraulik, Schläuche", "ti-gauge"},
	{"building", "Gebäude", "ti-building"},
}

// infraNewEquipment: Wert von ?new= für „Neues Gerät“ – das Formular bietet dann nur die Arten des Bereichs an.
const (
	infraNewEquipment = "betriebsmittel"
	equipmentNewURL   = "/infrastructure?new=" + infraNewEquipment
)

// equipmentNewTypes: die Arten, die unter Betriebsmittel stehen.
func equipmentNewTypes() []infraTypeOption {
	var out []infraTypeOption
	for _, b := range equipmentBranches {
		for _, t := range infraTypes {
			if infraTypeGroup(t.Key) == b.Key {
				out = append(out, t)
			}
		}
	}
	return out
}

func equipmentBranch(key string) bool {
	for _, b := range equipmentBranches {
		if b.Key == key {
			return true
		}
	}
	return false
}

// canViewEquipment: equipment.view und zusätzlich das Ansehen der Anlagen – es sind dieselben Datensätze,
// und die Zeilen führen auf die Anlagenseiten.
func (h *Handler) canViewEquipment(r *http.Request) bool {
	return getUser(r) != nil && h.hasPerm(r, permEquipmentView) && h.canViewInfra(r)
}

// equipmentSight: die Anlagen, die die Person im Bereich Betriebsmittel sehen darf.
type equipmentSight struct {
	flat      []InfraNodeView          // ganzer Baum in Baumreihenfolge (nur zum Ablaufen, nie zum Anzeigen)
	nodes     map[string]InfraNodeView // davon sichtbar
	parent    map[string]string        // Elternanlage je Anlage
	locatedAt map[string]string        // Verknüpfung „Standort“
}

func (h *Handler) equipmentSightFor(r *http.Request) (equipmentSight, error) {
	s := equipmentSight{nodes: map[string]InfraNodeView{}, parent: map[string]string{}, locatedAt: map[string]string{}}
	u := getUser(r)
	if u == nil || h.db == nil || !h.canViewEquipment(r) {
		return s, nil
	}
	ctx := r.Context()
	tree, err := h.infraTreeForErr(r)
	if err != nil {
		return s, err
	}
	s.flat = infraFlat(tree)
	var open []string
	for _, n := range s.flat {
		s.parent[n.ID] = n.ParentID
		if !n.Locked {
			open = append(open, n.ID)
		}
	}
	// Abteilungsgrenze von equipment.view (Anlagen ohne Abteilung: Recht irgendwo)
	allowed, err := h.infraScopeAllowed(ctx, u, open, permEquipmentView)
	if err != nil {
		return s, err
	}
	for _, n := range s.flat {
		if allowed[n.ID] {
			s.nodes[n.ID] = n
		}
	}
	if err := h.equipmentPairs(ctx, s.locatedAt, `SELECT from_id::text, to_id::text FROM asset_links
		WHERE from_kind = 'infrastructure' AND to_kind = 'infrastructure' AND role = 'located_at'`); err != nil {
		return s, err
	}
	return s, nil
}

func (h *Handler) equipmentPairs(ctx context.Context, into map[string]string, query string) error {
	rows, err := h.db.Query(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		into[k] = v
	}
	return rows.Err()
}

// site: Standort einer Anlage – die Verknüpfung „Standort“, sonst die übergeordnete Anlage; "" = keiner,
// den die Person sehen darf.
func (s equipmentSight) site(id string) (string, string) {
	to := s.locatedAt[id]
	if to == "" {
		to = s.nodes[id].ParentID
	}
	n, ok := s.nodes[to]
	if !ok {
		return "", ""
	}
	return n.ID, n.Name
}

// path: Pfad aus den sichtbaren Anlagen.
func (s equipmentSight) path(id string) string {
	var parts []string
	for i := 0; id != "" && i < 64; i++ {
		if n, ok := s.nodes[id]; ok {
			parts = append(parts, n.Name)
		}
		id = s.parent[id]
	}
	slices.Reverse(parts)
	return strings.Join(parts, " › ")
}

type equipmentRow struct {
	ID, Name, Path, Type, TypeLabel, Group, ParentID, SiteName string
	NextDue                                                    *time.Time
	Overdue                                                    bool
	URL                                                        string
}

// DueText: nächste Frist als TT.MM.JJJJ.
func (r equipmentRow) DueText() string {
	if r.NextDue == nil {
		return ""
	}
	return r.NextDue.Format("02.01.2006")
}

// equipmentAssets: die Geräte, Fahrzeuge und Gebäude der Liste (ohne Maschinen), nach Name.
func (h *Handler) equipmentAssets(r *http.Request) ([]equipmentRow, error) {
	s, err := h.equipmentSightFor(r)
	if err != nil {
		return nil, err
	}
	var out []equipmentRow
	var ids []string
	for _, n := range s.flat {
		v, ok := s.nodes[n.ID]
		group := infraTypeGroup(n.Type)
		if !ok || !equipmentBranch(group) {
			continue
		}
		_, site := s.site(v.ID)
		out = append(out, equipmentRow{ID: v.ID, Name: v.Name, Path: s.path(v.ID), Type: v.Type, TypeLabel: v.TypeLabel,
			Group: group, ParentID: v.ParentID, SiteName: site, URL: "/infrastructure/" + url.PathEscape(v.ID)})
		ids = append(ids, v.ID)
	}
	due, err := h.equipmentNextDue(r, ids)
	if err != nil {
		return nil, err
	}
	today := listToday().Format("2006-01-02")
	for i := range out {
		if d, ok := due[out[i].ID]; ok {
			out[i].NextDue, out[i].Overdue = &d, d.Format("2006-01-02") < today
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// equipmentNextDue: früheste Frist je Anlage – nur aus Einträgen, die die Person sehen darf.
func (h *Handler) equipmentNextDue(r *http.Request, ids []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	cond, args, ok := h.obligationSight(r, "o", 1)
	if !ok || len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT o.infrastructure_id::text, MIN(o.next_due) FROM infra_obligations o
		WHERE o.infrastructure_id = ANY($1::uuid[]) AND o.next_due IS NOT NULL AND `+obligationNotSuperseded("o")+` AND `+cond+`
		GROUP BY o.infrastructure_id`, append([]any{ids}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var d time.Time
		if err := rows.Scan(&id, &d); err != nil {
			return nil, err
		}
		out[id] = d
	}
	return out, rows.Err()
}

type EquipmentPageData struct {
	BaseData
	Rows   []equipmentRow
	Branch string // Bezeichnung des gewählten Zweigs, "" = alle
	Open   bool   // ?stand=offen: nur Geräte mit offenen Vorgängen (equipment_overview.go)
	Tools  listTools
	Error  string
}

// EquipmentWeb: GET /betriebsmittel.
func (h *Handler) EquipmentWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewEquipment(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := EquipmentPageData{BaseData: h.baseData(r, "equipment", "Geräte & Fahrzeuge", "")}
	l := func(s string) string { return tr(d.Lang, s) }
	rows, err := h.equipmentAssets(r)
	if err != nil {
		componentLog("betriebsmittel").Error().Err(err).Msg("geräte laden")
		d.Error = l("Die Geräte konnten gerade nicht geladen werden.")
	}
	q := r.URL.Query()
	branch := q.Get("zweig")
	if !equipmentBranch(branch) {
		branch = ""
	}
	var busy map[string]bool
	if d.Open = q.Get("stand") == equipmentStateOpen; d.Open {
		busy = map[string]bool{}
		o, err := h.equipmentOverviewFor(r)
		if err != nil {
			componentLog("betriebsmittel").Error().Err(err).Msg("offene vorgänge laden")
			d.Error = l("Die Geräte konnten gerade nicht geladen werden.")
		} else { // nach einem Fehler sind die Zahlen unvollständig: keine Teilliste zeigen
			for _, x := range o.Devices {
				busy[x.ID] = x.open() > 0
			}
		}
	}
	for _, x := range rows {
		if (branch == "" || x.Group == branch) && (!d.Open || busy[x.ID]) {
			d.Rows = append(d.Rows, x)
		}
	}
	for _, b := range equipmentBranches {
		if b.Key == branch {
			d.Branch = b.Label
		}
	}
	d.Tools = listToolsFor(&d.BaseData, equipmentURL, q, false, false, "", "")
	h.attachEquipmentFrame(r, &d.BaseData, rows, branch)
	h.render(w, "equipment", d)
}

// buildEquipmentTree: die drei Zweige mit den Geräten als Blätter.
func buildEquipmentTree(rows []equipmentRow, sel, lang string) treeView {
	var groups []areaGroup
	for _, b := range equipmentBranches {
		g := areaGroup{ID: b.Key, Name: tr(lang, b.Label), Icon: b.Icon, URL: equipmentURL + "?zweig=" + b.Key}
		for _, x := range rows {
			if x.Group != b.Key {
				continue
			}
			leaf := treeLeaf{ID: x.ID, Title: x.Name, URL: x.URL, Note: x.SiteName}
			if x.Overdue {
				leaf.StatusLabel, leaf.StatusTone, leaf.Overdue = tr(lang, "überfällig"), "err", true
			}
			g.Leaves = append(g.Leaves, leaf)
		}
		groups = append(groups, g)
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelNode: sel, KeepEmpty: true})
}

func (h *Handler) attachEquipmentFrame(r *http.Request, b *BaseData, rows []equipmentRow, branch string) {
	if b == nil || !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	neu := areaGate(b.Lang, ribbonItem{Key: "eq-new", Label: l("Neues Gerät"), Icon: "ti-plus", Href: equipmentNewURL, Primary: true},
		areaAct(b.Lang, b.CanEditInfra, "Anlagen bearbeiten"))
	f := &areaFrame{Key: "equipment", Acts: pageActs{Band: []ribbonGroup{
		{Label: l("Geräte"), Items: []ribbonItem{neu}},
		listBandGroup(b, ""),
	}, Start: []ribbonItem{neu}}}
	if areaTreeWanted(r, b) {
		view := "tree"
		if q := r.URL.Query(); q.Has("zweig") || q.Has("liste") || q.Has("stand") {
			view = "list"
		}
		f.Tree = equipmentFrameTree(rows, branch, b.Lang, view)
	}
	attachAreaFrame(b, f)
}

// equipmentFrameTree: der Gerätebaum samt Kopf.
func equipmentFrameTree(rows []equipmentRow, sel, lang, view string) *treeView {
	v := buildEquipmentTree(rows, sel, lang)
	areaTreeHead(&v, "equipment", equipmentURL, tr(lang, "Betriebsmittel"), tr(lang, "Alle Geräte"), "ti-forklift", equipmentURL+"?liste=1", view)
	v.BackURL = equipmentURL
	return &v
}

// attachEquipmentOverviewFrame: Startseite des Bereichs – Gerätebaum links, Band der Übersicht.
func (h *Handler) attachEquipmentOverviewFrame(r *http.Request, b *BaseData) {
	if !h.canViewEquipment(r) || !areaTreeWanted(r, b) {
		return
	}
	rows, err := h.equipmentAssets(r)
	if err != nil { // ohne Baum; die Kacheln melden den Fehler selbst
		componentLog("betriebsmittel").Error().Err(err).Msg("gerätebaum laden")
		return
	}
	attachAreaFrame(b, &areaFrame{Key: "equipment", Acts: overviewPageActs(b), Tree: equipmentFrameTree(rows, "", b.Lang, "detail")})
}
