package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/inventory"
)

// Werkzeugarchiv: Zerspaner mit Kopf und Messern (Paket 5b, internal/core/tooling/heads.go). Gewechselt wird an der Einsatzstelle der
// Kopf samt Inhalt (tooling_change.go); die Messer tauscht die Akte des Kopfs (Schritt „messer“), einzelne Messer eines Satzes ersetzt
// dessen Akte (Schritt „ersetzen“). Beides kommt über ToolingStepWeb. Für mitgehende Messer genügt das Recht am Kopf; wer sie
// herausnimmt oder einsetzt, braucht es auch an ihnen.

// toolingInsidePre: Vorsatz der Laufleistungsfelder der Messer – w_m_<Einheit> neben w_<Einheit> für den Kopf.
const toolingInsidePre = "m_"

const (
	toolingForeignItem = "Werkzeug einer anderen Abteilung"
	toolingInHeadWhy   = "Die Messer stecken in einem Kopf. Bitte sie dort herausnehmen."
	toolingKnivesInWhy = "In diesem Kopf stecken noch Messer. Bitte sie zuerst herausnehmen."

	toolingUndoAtSet     = "Dieser Schritt gehört zum Messersatz im Kopf. Bitte ihn in der Akte des Satzes zurücknehmen."
	toolingHeadForeign   = "Der Kopf, in dem dieser Satz steckt, gehört zu einer anderen Abteilung. Du darfst ihn nicht ändern."
	toolingKnivesOpenWhy = "Die Messer in diesem Kopf sind noch nicht als scharf gemeldet. Bitte sie zuerst in der Akte des Kopfs als scharf melden."
)

// toolingInside: was in einem Kopf steckt – ein Satz (ItemID) oder lose Messer (PartID); beides leer = einer anderen Abteilung.
type toolingInside struct {
	Item, Name            string // Nummer oder Menge, Bezeichnung
	ItemID, PartID        string
	Open                  bool // eingesetzt, aber noch nicht als scharf gemeldet: sperrt den Kopf
	State, Class          string
	Sharpenable           bool
	Unit, From            string // lose Messer: Einheit und Lagerort, von dem sie kamen
	Qty                   float64
	UseID, Stamp          string // laufender Einsatz und sein Stand (toolingInsideUse)
	Since                 *time.Time
	Due                   toolingDue
	Units                 []toolingUnitView
	May                   bool   // Laufleistung eintragen (toolingInsideMay); nur beim Wechsel gesetzt
	setID, partID, status string // auch bei fremden
}

func (x toolingInside) Foreign() bool   { return x.ItemID == "" && x.PartID == "" }
func (x toolingInside) URL() string     { return toolingItemURL(x.ItemID, x.PartID) }
func (x toolingInside) Label() string   { return joinSub(x.Item, x.Name) }
func (x toolingInside) QtyText() string { return toolingNum(&x.Qty) }
func (x toolingInside) Loose() bool     { return x.partID != "" }
func (x toolingInside) SinceText() string {
	return toolingAt(x.Since)
}

// toolingInsides: Inhalt der Köpfe nach Kennung des Kopfs; leere Köpfe fehlen.
func (h *Handler) toolingInsides(ctx context.Context, places toolingPlaces, heads []string) (map[string]*toolingInside, error) {
	out := map[string]*toolingInside{}
	if len(heads) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT h.id::text, COALESCE(s.id::text, ''), COALESCE(s.number, ''), COALESCE(s.name, ''), COALESCE(s.status, ''), COALESCE(`+toolingVisibleSQL("s", 2)+`, false),
			COALESCE(hp.part_id::text, ''), COALESCE(sp.part_number, ''), COALESCE(sp.name, ''), COALESCE(sp.unit, ''), COALESCE(hp.qty, 0)::float8, h.knives_open,
			COALESCE(hp.from_node_id::text, ''), COALESCE(k.sharpenable, false), COALESCE(cu.id::text, ''), COALESCE(cu.started_at, hp.loaded_at)
		FROM tooling_items h LEFT JOIN tooling_items s ON s.parent_id = h.id
		LEFT JOIN tooling_head_parts hp ON hp.head_id = h.id LEFT JOIN spare_parts sp ON sp.id = hp.part_id LEFT JOIN tooling_parts tp ON tp.part_id = hp.part_id
		LEFT JOIN tooling_kinds k ON k.id = COALESCE(s.kind_id, tp.kind_id)
		LEFT JOIN tooling_uses hu ON hu.item_id = h.id AND hu.ended_at IS NULL AND hu.voided_at IS NULL
		LEFT JOIN tooling_uses cu ON cu.parent_use_id = hu.id AND cu.ended_at IS NULL AND cu.voided_at IS NULL
		WHERE h.id = ANY($1::uuid[]) AND (s.id IS NOT NULL OR hp.head_id IS NOT NULL)`, heads, places.sight.Arg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x toolingInside
		var head, number, part string
		var visible bool
		if err := rows.Scan(&head, &x.setID, &x.Item, &x.Name, &x.status, &visible, &x.partID, &number, &part, &x.Unit, &x.Qty, &x.Open, &x.From, &x.Sharpenable, &x.UseID, &x.Since); err != nil {
			return nil, err
		}
		if x.setID != "" {
			if x.ItemID = x.setID; !visible {
				x.ItemID, x.Item, x.Name = "", "", tr(places.lang, toolingForeignItem)
			}
		} else {
			x.PartID, x.Item, x.Name = x.partID, toolingQty(x.Qty, x.Unit)+" "+number, part
			if !places.parts[x.partID] {
				x.PartID, x.Item, x.Name, x.From, x.Qty = "", "", tr(places.lang, toolingPartForeign), "", 0
			}
		}
		x.State, x.Class = "scharf gemeldet", "b-green"
		if x.Open {
			x.State, x.Class = "nicht als scharf gemeldet", "b-amber"
		}
		out[head] = &x
	}
	return out, rows.Err()
}

// toolingContents ergänzt eine Liste: bei Köpfen den Inhalt, bei Sätzen den Kopf, in dem sie stecken.
func (h *Handler) toolingContents(ctx context.Context, places toolingPlaces, list []toolingItem) error {
	var heads, parents []string
	for _, t := range list {
		if t.Build == tooling.BuildHead {
			heads = append(heads, t.ID)
		}
		if t.Parent != "" {
			parents = append(parents, t.Parent)
		}
	}
	inside, err := h.toolingInsides(ctx, places, heads)
	if err != nil {
		return err
	}
	numbers := map[string]string{}
	if len(parents) > 0 {
		rows, err := h.db.Query(ctx, `SELECT i.id::text, i.number FROM tooling_items i WHERE i.id = ANY($1::uuid[]) AND `+toolingVisibleSQL("i", 2), parents, places.sight.Arg())
		if err != nil {
			return err
		}
		var id, number string
		if _, err := pgx.ForEachRow(rows, []any{&id, &number}, func() error { numbers[id] = number; return nil }); err != nil {
			return err
		}
	}
	for i := range list {
		t := &list[i]
		if t.Inside = inside[t.ID]; t.Parent != "" {
			if t.ParentNo = tr(places.lang, "im Kopf") + " " + numbers[t.Parent]; numbers[t.Parent] == "" {
				t.ParentNo = tr(places.lang, "im Kopf einer anderen Abteilung")
			}
		}
	}
	return nil
}

// toolingInsideUse ergänzt den laufenden Einsatz des Inhalts: Stand und Laufleistung zum Zeitpunkt at.
func (h *Handler) toolingInsideUse(ctx context.Context, lang string, x *toolingInside, at time.Time) error {
	if x == nil || x.UseID == "" {
		return nil
	}
	var err error
	if x.Stamp, err = tooling.UseStamp(ctx, h.db, x.UseID); err != nil {
		return err
	}
	dues, err := h.toolingDues(ctx, lang, at, `u.id = $2::uuid`, x.UseID)
	if x.Due = dues[x.UseID]; !x.Foreign() {
		x.Units = x.Due.Units
	} else {
		x.Due = toolingDue{}
	}
	return err
}

// toolingInsideMay: Laufleistung an den Messern eintragen – beim Wechsel, beim Tausch und beim Nachtragen.
// Sehen genügt nicht: Es braucht „Werkzeuge wechseln“ am Satz bzw. am Kleinteil.
func (h *Handler) toolingInsideMay(r *http.Request, set, part string) bool {
	return (set != "" && h.toolingCan(r, permToolingChange, set)) || (part != "" && h.toolingPartCan(r, permToolingChange, part))
}

// toolingInsideAllowed: Beim Ausbau gehen die Messer mit dem Kopf mit; Werte dazu nimmt der Server nur von Personen an, die sie dort
// eintragen dürfen.
func (h *Handler) toolingInsideAllowed(r *http.Request, in tooling.InsideInput) error {
	if in.Use == "" || len(in.Values)+len(in.Taken) == 0 {
		return nil
	}
	var set, part string
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(item_id::text, ''), COALESCE(part_id::text, '') FROM tooling_uses WHERE id = $1::uuid`, in.Use).Scan(&set, &part)
	if errors.Is(err, pgx.ErrNoRows) {
		return tooling.ErrStale
	}
	if err == nil && !h.toolingInsideMay(r, set, part) {
		err = errors.New("Du darfst die Messer im Kopf nicht ändern. Bitte ihre Laufleistung leer lassen.")
	}
	return err
}

// toolingInsideInput liest die Felder zum Inhalt des Kopfs (Wechsel und Messertausch).
func toolingInsideInput(f url.Values) (tooling.InsideInput, error) {
	in := tooling.InsideInput{Use: strings.TrimSpace(f.Get("messer_einsatz")), Stamp: strings.TrimSpace(f.Get("messer_stand"))}
	if in.Use == "" {
		return in, nil
	}
	if !bareUUIDRe.MatchString(in.Use) {
		return in, errors.New("Ungültige Auswahl.")
	}
	in.Taken = toolingTaken(f, toolingInsidePre)
	var err error
	in.Values, err = toolingValues(f, toolingInsidePre, false)
	return in, err
}

// toolingPieces: Zahl der Messer im Satz bzw. der Plätze im Kopf; leer = nicht angegeben.
func toolingPieces(v string) (*int, error) {
	n, err := toolingCount(v, "Anzahl der Messer")
	if err == nil && n != nil && (*n == 0 || *n > 999) {
		err = errors.New("Bitte eine Zahl von 1 bis 999 angeben.")
	}
	return n, inField("pieces", err)
}

// toolingBuilds: Ausführungen für Auswahl und Anzeige.
var toolingBuilds = []partnerOption{{tooling.BuildTool, "Werkzeug"}, {tooling.BuildHead, "Kopf für Messer"}, {tooling.BuildSet, "Messersatz"}}

func toolingBuildLabel(key string) string {
	for _, b := range toolingBuilds {
		if b.Value == key {
			return b.Label
		}
	}
	return ""
}

func (t toolingItem) BuildLabel() string { return toolingBuildLabel(t.Build) }
func (t toolingItem) IsHead() bool       { return t.Build == tooling.BuildHead }

func (t toolingItem) IsSet() bool { return t.Build == tooling.BuildSet }

// PiecesText: „6“ oder leer.
func (t toolingItem) PiecesText() string { return toolingInt(t.Pieces) }

// ── Messer scharf melden ──

// toolingSharpMay: „Messer scharf melden“ und zurücknehmen darf, wer am Kopf und an seinen Messern Schärfungen bucht.
func (h *Handler) toolingSharpMay(r *http.Request, head, set, part string) bool {
	return h.toolingCan(r, permToolingSharpen, head) &&
		((set != "" && h.toolingCan(r, permToolingSharpen, set)) || (part != "" && h.toolingPartCan(r, permToolingSharpen, part)))
}

// toolingSharpNow: dasselbe für den heutigen Inhalt des Kopfs.
func (h *Handler) toolingSharpNow(r *http.Request, head string) (tooling.Content, error) {
	c, err := tooling.ContentOf(r.Context(), h.db, head)
	if err == nil && !c.Empty() && !h.toolingSharpMay(r, head, c.Set, c.Loose.Part) {
		err = errors.New("Diese Messer darfst du nicht als scharf melden.")
	}
	return c, err
}

// toolingReportSharp bucht „Messer scharf melden“ (POST /werkzeuge/{id}/scharf): Erst danach lässt sich der Kopf wieder einbauen.
func (h *Handler) toolingReportSharp(r *http.Request, id, uid string) error {
	f := r.PostForm
	in := tooling.SharpInput{HeadID: id, Expect: strings.TrimSpace(f.Get("letzter")), Note: strings.TrimSpace(f.Get("note")), By: uid}
	if len([]rune(in.Note)) > 2000 {
		return inField("note", errors.New("Ein Text ist zu lang."))
	}
	var err error
	if in.At, err = toolingWhen(f.Get("at"), f.Get("at0")); err != nil {
		return err
	}
	if in.Seen, err = tooling.ContentOf(r.Context(), h.db, id); err != nil {
		return err
	}
	b := toolingBasis{items: toolingFilled(id, in.Seen.Set), parts: toolingFilled(in.Seen.Loose.Part)}
	allowed := func() error {
		_, err := h.toolingSharpNow(r, id)
		return err
	}
	return h.toolingBook(r.Context(), toolingOnce("tooling-step", toolingURL+"/"+id, uid, f.Get("once")), b, allowed, func(tx pgx.Tx) error {
		return tooling.ReportSharp(r.Context(), tx, in)
	})
}

// ── Messertausch ──

// toolingKnivesForm: Auswahl für „Messer tauschen“ und „Messer ersetzen“ in der Akte.
type toolingKnivesForm struct {
	X             *toolingInside // bisheriger Inhalt
	Sets          []toolingItem
	Parts         []toolingPartStock
	ChangeReasons []partnerOption
	Faults        []partnerOption
	Sharp         []partnerOption // Lagerorte für unbenutzte lose Messer
	CanRetire     bool
	NoKind        bool // Art der Messer nicht festgelegt
	Mounted       bool
}

func (h *Handler) toolingKnivesFormFor(r *http.Request, places toolingPlaces, t toolingItem, action string) (*toolingKnivesForm, error) {
	ctx := r.Context()
	f := &toolingKnivesForm{X: t.Inside, Mounted: t.UseID != "", ChangeReasons: toolingReasonOptions(h, ctx, "change")}
	var err error
	if action == "ersetzen" {
		f.Parts, err = h.toolingPartStocks(r, places, t.KindID)
		return f, err
	}
	if t.InfraID != "" {
		f.Faults = h.toolingFaults(r, t.InfraID)
	}
	if err := h.toolingInsideUse(ctx, places.lang, t.Inside, time.Now()); err != nil {
		return f, err
	}
	if x := t.Inside; x != nil {
		if !h.toolingInsideMay(r, x.setID, x.partID) {
			x.Units = nil // keine Felder für die Laufleistung
		}
		if x.ItemID != "" {
			f.CanRetire = h.toolingCan(r, permToolingRetire, x.ItemID)
		} else {
			f.CanRetire = h.toolingKnivesRetire(r, t.ID, t.InfraID)
		}
		if x.Loose() {
			if f.Sharp, err = h.toolingSharpStorages(ctx, places.storages); err != nil {
				return f, err
			}
		}
	}
	if f.NoKind = t.KnifeKind == ""; f.NoKind || (f.Mounted && places.gone[t.InfraID]) {
		return f, nil
	}
	sight, err := h.stockScopeFor(r, permToolingChange)
	if err != nil {
		return f, err
	}
	sets, err := h.toolingItems(ctx, sight, `i.status = 'stock' AND i.build = 'set' AND i.parent_id IS NULL AND i.kind_id = $2::uuid`, t.KnifeKind)
	if err != nil {
		return f, err
	}
	for i := range sets {
		if h.toolingCan(r, permToolingView, sets[i].ID) {
			places.fill(&sets[i])
			f.Sets = append(f.Sets, sets[i])
		}
	}
	f.Parts, err = h.toolingPartStocks(r, places, t.KnifeKind)
	return f, err
}

// toolingKnivesRetire: lose Messer ausmustern – an der Anlage oder am Kopf.
func (h *Handler) toolingKnivesRetire(r *http.Request, head, infra string) bool {
	return h.toolingCan(r, permToolingRetire, head) && (infra == "" || h.toolingAtInfra(r, permToolingRetire, infra))
}

func toolingPickPart(v string) (part, node string, err error) {
	p, ok := strings.CutPrefix(v, toolingPartPick)
	if !ok {
		return "", "", nil
	}
	if part, node, _ = strings.Cut(p, ":"); !bareUUIDRe.MatchString(part) || !bareUUIDRe.MatchString(node) {
		return "", "", errors.New("Ungültige Auswahl.")
	}
	return part, node, nil
}

func toolingKnivesInput(f url.Values, head, uid string) (tooling.HeadInput, error) {
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	in := tooling.HeadInput{HeadID: head, Expect: get("letzter"), By: uid, Note: get("note"), Unplanned: get("warum") == "ausserplan", OutTo: get("ziel"), StorageID: get("storage_node_id")}
	if in.Unplanned {
		in.ReasonID, in.FaultID = get("reason_id"), get("fault_id")
	}
	var err error
	if in.InPart, in.InNode, err = toolingPickPart(get("rein")); err != nil {
		return in, err
	}
	if in.InPart == "" {
		in.InSet = get("rein")
	}
	for _, q := range []struct {
		field, label string
		to           *float64
	}{{"qty_blunt", "stumpf", &in.OutBlunt}, {"qty_back", "unbenutzt zurück", &in.OutBack}, {"qty_gone", "ausgemustert", &in.OutGone}} {
		v, err := toolingStockQty(get(q.field), q.label)
		if err != nil {
			return in, inField(q.field, err)
		}
		if v != nil {
			*q.to = *v
		}
	}
	if in.OutTo == tooling.ToRetire || in.OutTo == tooling.ToPropose || in.OutGone > 0 {
		in.RetireReasonID = get("retire_reason_id")
	}
	for _, id := range []string{in.InSet, in.ReasonID, in.RetireReasonID, in.StorageID, in.FaultID} {
		if id != "" && !bareUUIDRe.MatchString(id) {
			return in, errors.New("Ungültige Auswahl.")
		}
	}
	switch {
	case len([]rune(in.Note)) > 2000:
		return in, inField("note", errors.New("Ein Text ist zu lang."))
	case in.Unplanned && in.ReasonID == "":
		return in, inField("reason_id", errors.New("Bitte einen Grund für den außerplanmäßigen Wechsel wählen."))
	case (in.OutTo == tooling.ToRetire || in.OutTo == tooling.ToPropose) && in.RetireReasonID == "":
		return in, inField("retire_reason_id", errors.New("Bitte einen Grund für das Ausmustern wählen."))
	}
	if in.InPart != "" {
		n, err := toolingStockQty(get("in_qty"), "Wie viele werden eingesetzt?")
		if err == nil && (n == nil || *n == 0) {
			err = errors.New("Bitte angeben, wie viele Stück eingesetzt werden.")
		}
		if err != nil {
			return in, inField("in_qty", err)
		}
		in.InQty = *n
	}
	if in.At, err = toolingWhen(f.Get("at"), f.Get("at0")); err != nil {
		return in, err
	}
	in.Inside, err = toolingInsideInput(f)
	return in, err
}

// toolingHeadAt: Einsatzstelle und Anlage eines eingebauten Werkzeugs; leer = nicht eingebaut.
func (h *Handler) toolingHeadAt(ctx context.Context, id string) (place, infra string, err error) {
	err = h.db.QueryRow(ctx, `SELECT place_id::text, infrastructure_id::text FROM tooling_uses WHERE item_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL`, id).Scan(&place, &infra)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return place, infra, err
}

// toolingKnivesAllowed: Recht am Kopf und an seiner Anlage, an den Messern und an allen Lagerorten.
func (h *Handler) toolingKnivesAllowed(r *http.Request, in tooling.HeadInput, infra string) error {
	can := func(id string) bool { return h.toolingCan(r, permToolingChange, id) }
	switch {
	case !can(in.HeadID):
		return errors.New("Keine Berechtigung.")
	case infra != "" && !h.toolingAtInfra(r, permToolingChange, infra):
		return errors.New("An dieser Einsatzstelle darfst du nicht wechseln.")
	case in.InSet != "" && !can(in.InSet):
		return inField("rein", errors.New("Dieses Werkzeug darfst du nicht einbauen."))
	case in.InPart != "" && !h.canSeePart(r, in.InPart):
		return inField("rein", errors.New("Diese Kleinteile darfst du nicht einbauen."))
	}
	if set := in.Seen.Set; set != "" {
		if !can(set) {
			return errors.New("Die Messer im Kopf gehören zu einer anderen Abteilung. Du darfst sie nicht herausnehmen.")
		}
		if in.OutTo == tooling.ToRetire && !h.toolingCan(r, permToolingRetire, set) {
			return errors.New("Ausmustern darfst du nicht. Bitte „Ausmustern vorschlagen“ wählen.")
		}
		if err := h.toolingNodeAllowed(r, permToolingChange, in.StorageID); err != nil {
			return err
		}
	}
	if part := in.Seen.Loose.Part; part != "" {
		if !h.canSeePart(r, part) {
			return errors.New("Die Messer im Kopf gehören zu einer anderen Abteilung. Du darfst sie nicht herausnehmen.")
		}
		var sharpenable bool
		if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM tooling_parts t JOIN tooling_kinds k ON k.id = t.kind_id WHERE t.part_id = $1::uuid AND k.sharpenable)`, part).Scan(&sharpenable); err != nil {
			return err
		}
		if in.OutGone > 0 && sharpenable && !h.toolingKnivesRetire(r, in.HeadID, infra) {
			return inField("qty_gone", errors.New("Ausmustern darfst du nicht. Bitte die Teile als stumpf eintragen."))
		}
	}
	if err := h.toolingPartNodesAllowed(r, in.Nodes); err != nil {
		return err
	}
	if err := h.toolingInsideAllowed(r, in.Inside); err != nil {
		return err
	}
	if in.FaultID != "" && infra != "" {
		return h.toolingFaultOK(r.Context(), r, in.FaultID, infra)
	}
	return nil
}

// toolingKnives bucht den Messertausch (POST /werkzeuge/{id}/messer).
func (h *Handler) toolingKnives(r *http.Request, id, uid string) error {
	ctx, f := r.Context(), r.PostForm
	in, err := toolingKnivesInput(f, id, uid)
	if err != nil {
		return err
	}
	if err := tooling.ResolveHead(ctx, h.db, &in); err != nil {
		return err
	}
	place, infra, err := h.toolingHeadAt(ctx, id)
	if err != nil {
		return err
	}
	if in.FaultID != "" && infra == "" {
		in.FaultID = ""
	}
	b := toolingBasis{items: toolingFilled(id, in.Seen.Set, in.InSet), places: toolingFilled(place), nodes: toolingFilled(in.StorageID), parts: toolingFilled(in.Seen.Loose.Part, in.InPart)}
	for _, n := range in.Nodes {
		b.nodes = append(b.nodes, n.Node)
	}
	var moves []*inventory.StockMovement
	err = h.toolingBook(ctx, toolingOnce("tooling-step", toolingURL+"/"+id, uid, f.Get("once")), b, func() error { return h.toolingKnivesAllowed(r, in, infra) }, func(tx pgx.Tx) error {
		var err error
		moves, err = tooling.HeadChange(ctx, tx, in)
		return err
	})
	if err == nil {
		inventory.PublishBooked(moves...)
	}
	return err
}

// toolingFilled: die nicht leeren Kennungen.
func toolingFilled(ids ...string) (out []string) {
	for _, id := range ids {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

// toolingReplace: einzelne Messer eines Satzes ersetzen (POST /werkzeuge/{id}/ersetzen).
func (h *Handler) toolingReplace(r *http.Request, id, uid string) error {
	ctx, f := r.Context(), r.PostForm
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	in := tooling.ReplaceInput{ItemID: id, Expect: get("letzter"), ReasonID: get("reason_id"), Note: get("note"), By: uid}
	var err error
	if in.PartID, in.PartNode, err = toolingPickPart(get("aus_lager")); err != nil {
		return inField("aus_lager", err)
	}
	n, err := toolingCount(get("qty"), "Anzahl der Messer")
	switch {
	case err != nil || n == nil || *n == 0:
		return inField("qty", errors.New("Bitte angeben, wie viele Messer ersetzt wurden."))
	case !bareUUIDRe.MatchString(in.ReasonID):
		return inField("reason_id", errors.New("Bitte einen Grund wählen."))
	case len([]rune(in.Note)) > 2000:
		return inField("note", errors.New("Ein Text ist zu lang."))
	}
	in.Qty = *n
	if in.At, err = toolingWhen(f.Get("at"), f.Get("at0")); err != nil {
		return err
	}
	_, infra, err := h.toolingHeadAt(ctx, id)
	if err != nil {
		return err
	}
	head, err := tooling.HeadOf(ctx, h.db, id) // wird durch das Ersetzen gesperrt
	if err != nil {
		return err
	}
	allowed := func() error {
		if head != "" && !h.toolingCan(r, permToolingChange, head) {
			return errors.New(toolingHeadForeign)
		}
		if !h.toolingCan(r, permToolingChange, id) || (infra != "" && !h.toolingAtInfra(r, permToolingChange, infra)) {
			return errors.New("Keine Berechtigung.")
		}
		if in.PartID == "" {
			return nil
		}
		if !h.canSeePart(r, in.PartID) {
			return inField("aus_lager", errors.New("Dieses Ersatzteil gibt es nicht oder du darfst es nicht sehen."))
		}
		return inField("aus_lager", h.toolingPartNodesAllowed(r, []tooling.PartNode{{Part: in.PartID, Node: in.PartNode}}))
	}
	var moves []*inventory.StockMovement
	b := toolingBasis{items: toolingFilled(id, head), nodes: toolingFilled(in.PartNode), parts: toolingFilled(in.PartID)}
	err = h.toolingBook(ctx, toolingOnce("tooling-step", toolingURL+"/"+id, uid, f.Get("once")), b, allowed, func(tx pgx.Tx) error {
		var err error
		moves, err = tooling.Replace(ctx, tx, in)
		return err
	})
	if err == nil {
		inventory.PublishBooked(moves...)
	}
	return err
}

// toolingKnifeStep: was bei einem Schritt des Kopfs mit den Messern geschah.
type toolingKnifeStep struct {
	Text    string
	In, Out bool
}

// Label: Getauscht heißt wie in toolingKnifeCount alte Messer heraus und neue hinein.
func (s toolingKnifeStep) Label() string {
	switch {
	case s.In && !s.Out:
		return "Messer eingesetzt"
	case s.Out && !s.In:
		return "Messer herausgenommen"
	}
	return toolingActionLabels["knives"]
}

// toolingKnifeTexts: die Messer bei den Schritten eines Kopfs, nach Kennung des Schritts am Kopf.
func (h *Handler) toolingKnifeTexts(ctx context.Context, places toolingPlaces, head string) (map[string]toolingKnifeStep, error) {
	rows, err := h.db.Query(ctx, `SELECT m.id::text, e.action, i.number || ' · ' || i.name, `+toolingVisibleSQL("i", 2)+`, '' FROM tooling_events m JOIN tooling_events e ON e.main_event_id = m.id
			JOIN tooling_items i ON i.id = e.item_id WHERE m.item_id = $1::uuid AND e.action IN ('load', 'unload')
		UNION ALL SELECT m.id::text, e.action, trim_scale(e.qty)::text || ' ' || s.unit || ' ' || s.part_number || ' · ' || s.name, true, s.id::text FROM tooling_events m
			JOIN tooling_part_events e ON e.main_event_id = m.id JOIN spare_parts s ON s.id = e.part_id WHERE m.item_id = $1::uuid
		ORDER BY 1, 2 DESC`, head, places.sight.Arg()) // unload vor load
	if err != nil {
		return nil, err
	}
	out := map[string]toolingKnifeStep{}
	var id, action, text, part string
	var visible bool
	_, err = pgx.ForEachRow(rows, []any{&id, &action, &text, &visible, &part}, func() error {
		switch {
		case !visible:
			text = tr(places.lang, toolingForeignItem)
		case part != "" && !places.parts[part]:
			text = tr(places.lang, toolingPartForeign)
		}
		step, word := out[id], tr(places.lang, "heraus:")
		if action == "load" {
			word = tr(places.lang, "hinein:")
		}
		step.In, step.Out = step.In || action == "load", step.Out || action == "unload"
		step.Text = joinSub(step.Text, word+" "+text)
		out[id] = step
		return nil
	})
	return out, err
}

// toolingKnifeCount: gültige Messertausche – je Kopf, Einsatzstelle oder Anlage. Getauscht heißt: Alte Messer heraus und neue hinein. cond verwendet e (Schritt) und u (Einsatz), Platzhalter ab $1.
func (h *Handler) toolingKnifeCount(ctx context.Context, cond string, args ...any) (string, error) {
	var n int
	err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM tooling_events e LEFT JOIN tooling_uses u ON u.id = e.use_id WHERE e.action = 'knives' AND e.undone_at IS NULL
		AND (SELECT COUNT(DISTINCT o.action) FROM (SELECT main_event_id, action FROM tooling_events UNION ALL SELECT main_event_id, action FROM tooling_part_events) o
			WHERE o.main_event_id = e.id AND o.action IN ('load', 'unload')) = 2 AND `+cond, args...).Scan(&n)
	if n == 0 {
		return "", err
	}
	return strconv.Itoa(n), err
}

// toolingHeadLoad ergänzt die Akte eines Kopfs oder Satzes: Verlauf der Messer, Einsätze, geöffnetes Formular.
func (h *Handler) toolingHeadLoad(r *http.Request, d *toolingDetailData, places toolingPlaces, all []toolingItem) error {
	ctx, t := r.Context(), d.T
	var err error
	switch {
	case t.IsHead():
		if x := t.Inside; x != nil {
			d.Can.Knives = h.toolingSharpMay(r, t.ID, x.setID, x.partID)
		}
		texts, err := h.toolingKnifeTexts(ctx, places, t.ID)
		if err != nil {
			return err
		}
		for i := range d.Events {
			if e := &d.Events[i]; e.Action == "knives" && !e.Hidden {
				e.Knives, e.Label = texts[e.ID].Text, texts[e.ID].Label()
			}
		}
		if d.KnifeUses, err = h.toolingUses(ctx, places, `u.parent_use_id IN (SELECT x.id FROM tooling_uses x WHERE x.item_id = $1::uuid)`, 500, t.ID); err != nil {
			return err
		}
		h.toolingUsesShown(r, d.KnifeUses, toolingVisibleIDs(all), places.lang)
		if d.KnifeCount, err = h.toolingKnifeCount(ctx, `e.item_id = $1::uuid`, t.ID); err != nil {
			return err
		}
		if err := h.toolingInsideUse(ctx, places.lang, d.T.Inside, time.Now()); err != nil {
			return err
		}
	case t.IsSet():
		if d.KnifeCount, err = h.toolingKnifeCount(ctx, `e.id IN (SELECT x.main_event_id FROM tooling_events x WHERE x.item_id = $1::uuid AND x.action = 'unload' AND x.undone_at IS NULL)`, t.ID); err != nil {
			return err
		}
	}
	if d.Can.Change && ((t.IsHead() && d.Action == "messer") || (t.IsSet() && d.Action == "ersetzen")) {
		d.Knives, err = h.toolingKnivesFormFor(r, places, d.T, d.Action)
	}
	return err
}
