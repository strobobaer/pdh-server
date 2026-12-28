package web

// Lageplan am Terminal (Lageplan-Auswahl Stufe 2, Migration 557). Grundlage ist der Baum, den der Assistent zur Wahl
// stellt (terminalPlantTree): Geliefert werden nur Pläne von Anlagen dieses Baums und darauf nur Flächen zu Anlagen
// dieses Baums. Ein Plan oberhalb der Terminal-Anlage (Halle, Gelände) zeigt mehr als den eigenen Bereich – ihn gibt es
// nur, wenn ihn die Verwaltung für dieses Terminal ausdrücklich als Startplan wählt. Alles nur am Terminalbildschirm
// (Gerätesitzung oder Testansicht).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	termPlanOff   = "off"  // kein Lageplan
	termPlanList  = "list" // zusätzlich zur Liste (Vorgabe)
	termPlanFirst = "plan" // die Auswahl beginnt mit dem Lageplan
)

var termPlanModeText = map[string]string{termPlanOff: "aus", termPlanList: "zusätzlich, beginnt mit der Liste", termPlanFirst: "beginnt mit dem Lageplan"}

func normTermPlanMode(s string) string {
	if _, ok := termPlanModeText[s]; ok {
		return s
	}
	return termPlanList
}

// terminalSitePlanSetting: Einstellung des Terminals; ohne Zeile die Vorgabe.
// above: Anlage des Terminals, für die der Plan oberhalb ausdrücklich gewählt wurde ("" = keine Freigabe).
func (h *Handler) terminalSitePlanSetting(ctx context.Context, uid string) (mode, plan, above string, err error) {
	mode = termPlanList
	if h.db == nil || uid == "" {
		return mode, "", "", nil
	}
	err = h.db.QueryRow(ctx, `SELECT site_plan_mode, COALESCE(site_plan_id::text, ''), CASE WHEN site_plan_id IS NULL THEN '' ELSE COALESCE(site_plan_above_for::text, '') END
		FROM terminal_settings WHERE user_id = $1::uuid`, uid).Scan(&mode, &plan, &above)
	if errors.Is(err, pgx.ErrNoRows) {
		return termPlanList, "", "", nil
	}
	return normTermPlanMode(mode), plan, above, err
}

// terminalSitePlans: was ein Terminal vom Lageplan bekommt (Datenblock des Assistenten und /lageplan/daten).
type terminalSitePlans struct {
	Root  string        `json:"root"`          // oberste wählbare Anlage
	Start string        `json:"start"`         // Ebene, mit der der Lageplan beginnt; "" = der Startplan oberhalb
	Top   string        `json:"top,omitempty"` // Name des Startplans oberhalb der Terminal-Anlage
	First bool          `json:"first"`         // die Auswahl beginnt mit dem Lageplan
	Plans []sitePlanOut `json:"plans"`

	// Person: am Terminal (oder am PC) ist eine Person angemeldet – nur dann fragt die Seite wie am PC (/lageplan/daten)
	Person bool `json:"person,omitempty"`

	// Nodes: der Anlagenbaum des Terminals für die Auswahl auf Seiten des PDH – nur unter …/lageplan/daten und dort immer, auch
	// ohne Plan: die Schnittstelle /api/v1 weist Gerätesitzungen ab
	Nodes []*terminalTreeNode `json:"nodes,omitempty"`

	ids  map[string]bool // gelieferte Pläne – nur deren Bilder gibt es
	tree terminalPlantTree
}

// terminalTreeNode: ein Eintrag des Baums mit den Feldern der Anlagen-Auswahl (GET /api/v1/infrastructure/tree).
type terminalTreeNode struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Type             string              `json:"type"`
	CostCenterID     string              `json:"cost_center_id,omitempty"`
	CostCenterNumber string              `json:"cost_center_number,omitempty"`
	CostCenterName   string              `json:"cost_center_name,omitempty"`
	Children         []*terminalTreeNode `json:"children,omitempty"`
}

// terminalTreeNodes: der Baum tree mit Typ und Kostenstelle. Die oberste Anlage nennt auch eine geerbte Kostenstelle, denn
// was darüber liegt, kennt das Terminal nicht.
func (h *Handler) terminalTreeNodes(ctx context.Context, tree terminalPlantTree) ([]*terminalTreeNode, error) {
	ids := make([]string, 0, len(tree.Nodes))
	for id := range tree.Nodes {
		ids = append(ids, id)
	}
	rows, err := h.db.Query(ctx, `WITH RECURSIVE up AS (
			SELECT id, parent_id, cost_center_id, 0 AS depth FROM infrastructure WHERE id = $2::uuid
			UNION ALL SELECT i.id, i.parent_id, i.cost_center_id, up.depth + 1 FROM infrastructure i JOIN up ON i.id = up.parent_id
				WHERE up.cost_center_id IS NULL AND up.depth < 50
		), root AS (SELECT cost_center_id AS id FROM up WHERE cost_center_id IS NOT NULL LIMIT 1)
		SELECT i.id::text, i.type::text, COALESCE(c.id::text, ''), COALESCE(c.number, ''), COALESCE(c.name, '')
		FROM infrastructure i LEFT JOIN cost_centers c ON c.id = CASE WHEN i.id = $2::uuid THEN (SELECT id FROM root) ELSE i.cost_center_id END
		WHERE i.id = ANY($1::uuid[])`, ids, tree.Root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*terminalTreeNode{}
	for rows.Next() {
		n := &terminalTreeNode{}
		if err := rows.Scan(&n.ID, &n.Type, &n.CostCenterID, &n.CostCenterNumber, &n.CostCenterName); err != nil {
			return nil, err
		}
		n.Name = tree.Nodes[n.ID].Name
		by[n.ID] = n
	}
	if err := rows.Err(); err != nil || by[tree.Root] == nil {
		return nil, err
	}
	for parent, kids := range tree.Kids {
		for _, k := range kids {
			if by[parent] != nil && by[k] != nil {
				by[parent].Children = append(by[parent].Children, by[k])
			}
		}
	}
	return []*terminalTreeNode{by[tree.Root]}, nil
}

func terminalPlanImageURL(id string, rev int) string {
	return "/terminal" + sitePlanImageURL(id, rev)
}

// terminalSitePlansFor: die Pläne dieses Terminals für den Baum tree; nil = kein Lageplan.
func (h *Handler) terminalSitePlansFor(r *http.Request, uid string, tree terminalPlantTree) (*terminalSitePlans, error) {
	ctx := r.Context()
	if h.db == nil || uid == "" || !tree.ok(tree.Root) || !h.terminalScreen(r) {
		return nil, nil
	}
	mode, chosen, consent, err := h.terminalSitePlanSetting(ctx, uid)
	if err != nil || mode == termPlanOff {
		return nil, err
	}
	plans, err := h.loadSitePlans(ctx)
	if err != nil || len(plans) == 0 {
		return nil, err
	}
	in := sitePlanTree{parent: map[string]string{}}
	for id, n := range tree.Nodes {
		if id != tree.Root {
			in.parent[id] = n.Parent
		}
	}
	out := &terminalSitePlans{Root: tree.Root, Start: tree.Root, First: mode == termPlanFirst, Plans: []sitePlanOut{}, ids: map[string]bool{}}
	add := func(p *sitePlan, node string, under func(string) bool) bool {
		o := sitePlanOut{Node: node, Image: terminalPlanImageURL(p.ID, p.Rev), W: p.Width, H: p.Height, Areas: []sitePlanArea{}}
		for _, a := range p.Areas {
			if tree.ok(a.Target) && under(a.Target) {
				o.Areas = append(o.Areas, a)
			}
		}
		if len(o.Areas) == 0 { // nichts darauf zu wählen: kein Umweg über ein leeres Bild
			return false
		}
		out.Plans = append(out.Plans, o)
		out.ids[p.ID] = true
		return true
	}
	for _, p := range plans {
		if p.Node != "" && tree.ok(p.Node) {
			if add(p, p.Node, func(id string) bool { return in.under(id, p.Node) }) && p.ID == chosen {
				out.Start = p.Node
			}
			continue
		}
		// oberhalb nur mit ausdrücklicher Wahl für genau diese Terminal-Anlage – zieht eine von beiden um, gilt sie nicht weiter
		if p.ID != chosen || consent != tree.Root {
			continue
		}
		name, above, err := h.terminalPlanAbove(r, p.Node, tree.Root)
		if err != nil {
			return nil, err
		}
		if above && add(p, "", func(string) bool { return true }) {
			out.Start, out.Top = "", name
		}
	}
	if len(out.Plans) == 0 {
		return nil, nil
	}
	return out, nil
}

// terminalPlanAbove: liegt node ("" = Gelände) über der Anlage root und darf das Terminal ihren Namen zeigen?
func (h *Handler) terminalPlanAbove(r *http.Request, node, root string) (name string, ok bool, err error) {
	if node == "" {
		return "Gelände", true, nil
	}
	if h.terminalSight(r).Locked(node) {
		return "", false, nil
	}
	err = h.db.QueryRow(r.Context(), `WITH RECURSIVE up AS (
			SELECT parent_id AS id, 1 AS depth FROM infrastructure WHERE id = $1::uuid
			UNION ALL SELECT i.parent_id, up.depth + 1 FROM infrastructure i JOIN up ON i.id = up.id WHERE up.depth < 50
		) SELECT i.name FROM infrastructure i WHERE i.id = $2::uuid AND i.active AND i.hidden_at IS NULL AND i.id IN (SELECT id FROM up)`, root, node).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return name, err == nil, err
}

// terminalSitePlansNow: dieselbe Menge ohne Terminalseite (Bildweg, …/lageplan/daten). Ohne Lageplan sind nur Root und Nodes
// gesetzt; nil = kein Terminalbildschirm oder keine Anlage.
func (h *Handler) terminalSitePlansNow(r *http.Request, uid string) (*terminalSitePlans, error) {
	if !h.terminalScreen(r) {
		return nil, nil
	}
	if global, err := h.terminalIsGlobal(r.Context(), uid); err != nil || global {
		return nil, err
	}
	infra, _, err := h.terminalInfraLookup(r.Context(), uid)
	if err != nil {
		return nil, err
	}
	name, ok, err := h.terminalRoot(r.Context(), infra)
	if err != nil || !ok {
		return nil, err
	}
	tree := h.terminalPlantTree(r, infra, name)
	if !tree.ok(tree.Root) {
		return nil, nil
	}
	set, err := h.terminalSitePlansFor(r, uid, tree)
	if set == nil {
		if err != nil { // der Lageplan ist ein zusätzlicher Weg: die Liste geht auch ohne ihn
			componentLog("terminal").Error().Err(err).Str("user", uid).Msg("lageplan am terminal laden")
		}
		set = &terminalSitePlans{Root: tree.Root, Start: tree.Root, Plans: []sitePlanOut{}}
	}
	set.tree = tree
	return set, nil
}

// TerminalSitePlanData: GET /terminal/lageplan/daten – Anlagenbaum und Pläne des Terminals für die Auswahl auf „Material
// buchen“ und in der Betriebsmittelausgabe. Anders als /lageplan/daten wirkt hier auch die Testansicht; wer kein
// Terminalbildschirm ist, bekommt eine leere Menge mit „person“.
func (h *Handler) TerminalSitePlanData(w http.ResponseWriter, r *http.Request) {
	if !h.terminalScreen(r) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(&terminalSitePlans{Plans: []sitePlanOut{}, Person: true})
		return
	}
	h.terminalSitePlanData(w, r, h.terminalUserID(r))
}

func (h *Handler) terminalSitePlanData(w http.ResponseWriter, r *http.Request, uid string) {
	w.Header().Set("Cache-Control", "no-store")
	var set *terminalSitePlans
	var err error
	if uid != "" {
		set, err = h.terminalSitePlansNow(r, uid)
	}
	if err == nil && set != nil {
		set.Nodes, err = h.terminalTreeNodes(r.Context(), set.tree)
	}
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if set == nil {
		set = &terminalSitePlans{Plans: []sitePlanOut{}}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(set)
}

// TerminalSitePlanImage: GET /terminal/lageplan/bild/{id} – nur Bilder der Pläne, die dieses Terminal bekommt.
func (h *Handler) TerminalSitePlanImage(w http.ResponseWriter, r *http.Request) {
	uid := h.terminalUserID(r)
	if uid == "" || !h.terminalScreen(r) {
		http.Error(w, "Dieses Bild gibt es nur am Terminal.", http.StatusForbidden)
		return
	}
	h.terminalSitePlanImage(w, r, uid, chi.URLParam(r, "id"))
}

func (h *Handler) terminalSitePlanImage(w http.ResponseWriter, r *http.Request, uid, id string) {
	// erst das Bild, dann die Sicht: Was hinausgeht, war nach dem Laden noch erlaubt
	h.sitePlanSendImage(w, r, id, func(string) (bool, error) {
		set, err := h.terminalSitePlansNow(r, uid)
		return set != nil && set.ids[id], err
	})
}

// ---- Einstellung auf der Benutzerseite des Terminals ----

type termPlanOption struct {
	ID, Label string
	Sel       bool
}

type terminalSitePlanView struct {
	Mode    string
	For     string // Anlage, für die die Auswahl gilt
	Options []termPlanOption
}

// termPlanAbovePrefix kennzeichnet in der Auswahl einen Plan oberhalb der Terminal-Anlage: Nur dieser Wert ist die
// ausdrückliche Wahl. Ein Plan, der erst durch einen Umzug darüber liegt, kommt ohne ihn an und wird nicht freigegeben.
const termPlanAbovePrefix = "oben:"

// terminalSitePlanOptions: Startpläne, die zu einem Terminal an der Anlage infra passen – Pläne darunter (samt der Anlage
// selbst) und darüber. Genannt wird nur, was die einstellende Person selbst sieht; ein gültig gespeicherter anderer Plan
// steht ohne Namen dabei, damit Speichern ihn nicht verliert. Passt der gespeicherte Plan nicht mehr (Umzug, Freigabe für eine
// andere Anlage), ist nichts gewählt: „von selbst“.
func (h *Handler) terminalSitePlanOptions(r *http.Request, infra, chosen, consent string) ([]termPlanOption, error) {
	plans, err := h.loadSitePlans(r.Context())
	if err != nil {
		return nil, err
	}
	lang := h.requestLang(r)
	var out []termPlanOption
	if infra != "" && len(plans) > 0 {
		tree, err := h.sitePlanTree(r)
		if err != nil {
			return nil, err
		}
		names := h.sitePlanNames(r)
		for _, p := range plans {
			below := p.Node != "" && (p.Node == infra || tree.under(p.Node, infra))
			if !below && !tree.under(infra, p.Node) {
				continue
			}
			o := termPlanOption{ID: p.ID, Label: names[p.Node], Sel: p.ID == chosen && (below || consent == infra)}
			if p.Node == "" {
				o.Label = tr(lang, "Gelände")
			} else if !tree.visible[p.Node] {
				if !o.Sel {
					continue
				}
				o.Label = tr(lang, "bisher gewählter Plan")
			}
			if !below {
				o.ID = termPlanAbovePrefix + p.ID
				o.Label += " – " + tr(lang, "zeigt am Terminal das ganze Bild, auch eingezeichnete fremde Bereiche")
			}
			out = append(out, o)
		}
	}
	return out, nil
}

// saveTerminalInfra speichert den Standort eines Terminals. Wechselt er, endet die Zustimmung zu einem Plan oberhalb, und ein
// Startplan, der nicht am neuen Standort oder darunter liegt, wird vergessen – sonst lebten beide beim Rückweg wieder auf.
func (h *Handler) saveTerminalInfra(ctx context.Context, uid, infra string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // nach dem Commit wirkungslos
	var old, now string
	if err := tx.QueryRow(ctx, `WITH o AS (SELECT id, terminal_infrastructure_id AS infra FROM users WHERE id = $2::uuid FOR UPDATE)
		UPDATE users u SET terminal_infrastructure_id = CASE WHEN u.is_system_user THEN NULLIF($1, '')::uuid END FROM o WHERE u.id = o.id
		RETURNING COALESCE(o.infra::text, ''), COALESCE(u.terminal_infrastructure_id::text, '')`, infra, uid).Scan(&old, &now); err != nil {
		return err
	}
	if old != now {
		if _, err := tx.Exec(ctx, `UPDATE terminal_settings t SET site_plan_above_for = NULL, site_plan_id = CASE WHEN EXISTS (
				WITH RECURSIVE up AS (
					SELECT i.id, i.parent_id, 0 AS depth FROM infra_plans p JOIN infrastructure i ON i.id = p.infrastructure_id WHERE p.id = t.site_plan_id
					UNION ALL SELECT i.id, i.parent_id, up.depth + 1 FROM infrastructure i JOIN up ON i.id = up.parent_id WHERE up.depth < 50
				) SELECT 1 FROM up WHERE id = NULLIF($2, '')::uuid) THEN t.site_plan_id END, updated_at = NOW()
			WHERE t.user_id = $1::uuid AND (t.site_plan_above_for IS NOT NULL OR t.site_plan_id IS NOT NULL)`, uid, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// saveTerminalSitePlan speichert die Einstellung (Aufrufer prüft Recht und Terminal). Ein Plan, der nicht zur Auswahl
// steht, gilt als „von selbst“. formInfra: Anlage, für die das Formular die Auswahl zeigte – hat im selben Schritt der
// Standort gewechselt, zählt eine Wahl oberhalb nicht (sie galt der alten Anlage).
func (h *Handler) saveTerminalSitePlan(r *http.Request, uid, mode, plan, formInfra, by string) error {
	ctx := r.Context()
	mode = normTermPlanMode(mode)
	oldMode, oldPlan, oldAbove, err := h.terminalSitePlanSetting(ctx, uid)
	if err != nil {
		return err
	}
	infra, _, err := h.terminalInfraLookup(ctx, uid)
	if err != nil {
		return err
	}
	opts, err := h.terminalSitePlanOptions(r, infra, oldPlan, oldAbove)
	if err != nil {
		return err
	}
	label := map[string]string{"": "Plan der Anlage des Terminals"}
	old := "" // bisher wirksame Wahl
	for _, o := range opts {
		label[o.ID] = o.Label
		if o.Sel {
			old = o.ID
		}
	}
	if _, ok := label[plan]; !ok || strings.HasPrefix(plan, termPlanAbovePrefix) && formInfra != infra {
		plan = ""
	}
	id, isAbove := strings.CutPrefix(plan, termPlanAbovePrefix)
	above := ""
	if isAbove {
		above = infra
	}
	if mode == oldMode && id == oldPlan && above == oldAbove {
		return nil
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO terminal_settings (user_id, site_plan_mode, site_plan_id, site_plan_above_for, updated_at)
		SELECT id, $2, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, NOW() FROM users WHERE id = $1::uuid AND is_system_user
		ON CONFLICT (user_id) DO UPDATE SET site_plan_mode = EXCLUDED.site_plan_mode, site_plan_id = EXCLUDED.site_plan_id,
			site_plan_above_for = EXCLUDED.site_plan_above_for, updated_at = NOW()`, uid, mode, id, above); err != nil {
		return err
	}
	text := func(m, p string) string {
		if m == termPlanOff {
			return termPlanModeText[m]
		}
		return termPlanModeText[m] + " (" + label[p] + ")"
	}
	o, n := text(oldMode, old), text(mode, plan)
	h.addHistory(ctx, "user", uid, "update", "Lageplan am Terminal", o, n, "Lageplan am Terminal: "+n, by)
	return nil
}
