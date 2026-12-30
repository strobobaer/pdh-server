package tooling

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
)

// Zerspaner (Paket 5b, Migration 642): Ein Kopf nimmt entweder einen Messersatz (tooling_items.parent_id) oder lose Messer als Menge
// (tooling_head_parts) auf. Gewechselt wird an der Maschine der Kopf; sein Inhalt geht immer mit und hat dabei einen eigenen Einsatz
// (tooling_uses.parent_use_id) mit eigener Laufleistung. Messer tauschen (HeadChange) geht am eingebauten Kopf und in der Werkstatt.
// Jeder Schritt am Kopf ist die Hauptbuchung; was dabei mit dem Inhalt geschah, hängt über main_event_id daran und wird nur mit ihm
// zurückgenommen. Der Ausbau sagt nichts über die Schärfe: Die Messer bleiben im Kopf und laufen beim nächsten Einbau weiter. Mit dem
// Einsetzen neuer Messer ist der Kopf gesperrt (KnivesOpen, Migration 643), bis die Person, die schärft, sie als scharf meldet
// (ReportSharp). Lose Messer liegen im Lager die ganze Zeit an einem Ort „im Einsatz“ – auch, wenn der Kopf in der Werkstatt steht.

// Ausführungen eines Werkzeugs.
const (
	BuildTool = "tool"
	BuildSet  = "set"
	BuildHead = "head"
)

const (
	knivesOpen = "Die Messer in diesem Kopf sind noch nicht als scharf gemeldet. Bitte sie zuerst in der Akte des Kopfs als scharf melden."
	inHead     = "Die Messer stecken in einem Kopf. Bitte sie dort herausnehmen."
	knivesIn   = "In diesem Kopf stecken noch Messer. Bitte sie zuerst herausnehmen."
)

// looseUse: Laufleistung loser Messer vor und nach dem Ausbau des Kopfs – der Merker für das Zurücknehmen.
type looseUse struct {
	Use    string       `json:"use"`
	Values []savedValue `json:"values,omitempty"`
	Ended  []savedValue `json:"ended,omitempty"`
}

// looseLoad: lose Messer im Kopf, wie tooling_head_parts sie führt.
type looseLoad struct {
	Part string    `json:"part"`
	Qty  float64   `json:"qty"`
	Node string    `json:"node"` // „im Einsatz“
	From string    `json:"from"`
	At   time.Time `json:"at"`
}

// Content: was in einem Kopf steckt – ein Satz oder lose Messer oder nichts.
type Content struct {
	Set   string
	Loose looseLoad
}

// Empty: Im Kopf stecken keine Messer.
func (c Content) Empty() bool { return c.Set == "" && c.Loose.Part == "" }

func (c Content) same(o Content) bool {
	return c.Set == o.Set && c.Loose.Part == o.Loose.Part && c.Loose.Qty == o.Loose.Qty && c.Loose.At.Equal(o.Loose.At)
}

// ContentOf liest den Inhalt eines Kopfs; ohne Kopf ist er leer.
func ContentOf(ctx context.Context, q Querier, head string) (Content, error) {
	var c Content
	if head == "" {
		return c, nil
	}
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM tooling_items WHERE parent_id = $1::uuid), '')`, head).Scan(&c.Set); err != nil {
		return c, err
	}
	err := q.QueryRow(ctx, `SELECT part_id::text, qty::float8, COALESCE(node_id::text, ''), COALESCE(from_node_id::text, ''), loaded_at
		FROM tooling_head_parts WHERE head_id = $1::uuid`, head).Scan(&c.Loose.Part, &c.Loose.Qty, &c.Loose.Node, &c.Loose.From, &c.Loose.At)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return c, err
}

// childUse: laufender Einsatz des Inhalts zum Einsatz des Kopfs; "" = keiner.
func childUse(ctx context.Context, q Querier, use string) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT id::text FROM tooling_uses WHERE parent_use_id = NULLIF($1, '')::uuid AND ended_at IS NULL AND voided_at IS NULL`, use).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return id, err
}

// apart: Schritte, bei denen das Werkzeug das Haus oder den Bestand verlässt, gehen nur für sich allein – nicht im Kopf und nicht mit Messern.
func (it *item) apart(ctx context.Context, tx pgx.Tx) error {
	if it.Parent != "" {
		return refuse(inHead)
	}
	if it.build != BuildHead {
		return nil
	}
	c, err := ContentOf(ctx, tx, it.id)
	if err == nil && !c.Empty() {
		err = refuse(knivesIn)
	}
	return err
}

// lockWithContent sperrt Werkzeuge samt dem Inhalt der Köpfe nach Kennung. Ohne Sperre gelesen, danach noch einmal verglichen.
func lockWithContent(ctx context.Context, tx pgx.Tx, heads []string, more ...string) (map[string]*item, map[string]Content, error) {
	seen, ids := map[string]Content{}, slices.Clone(more)
	for _, h := range heads {
		c, err := ContentOf(ctx, tx, h)
		if err != nil {
			return nil, nil, err
		}
		seen[h], ids = c, append(ids, h, c.Set)
	}
	items, err := lockItems(ctx, tx, ids...)
	if err != nil {
		return nil, nil, err
	}
	for h, c := range seen {
		if now, err := ContentOf(ctx, tx, h); err != nil {
			return nil, nil, err
		} else if !now.same(c) {
			return nil, nil, ErrStale
		}
	}
	return items, seen, nil
}

// InsideInput: der Inhalt eines Kopfs beim Ausbau – mit eigener Laufleistung.
type InsideInput struct {
	Use, Stamp string // laufender Einsatz, den die Person gesehen hat; leer = keiner
	Values     Values
	Taken      Taken
}

// lockInside sperrt den Einsatz des Inhalts und vergleicht ihn mit dem gesehenen; saved ist die Laufleistung davor.
func lockInside(ctx context.Context, tx pgx.Tx, use string, in InsideInput) ([]savedValue, error) {
	child, err := childUse(ctx, tx, use)
	if err != nil {
		return nil, err
	}
	if child != in.Use {
		return nil, ErrStale
	}
	if child == "" {
		return nil, nil
	}
	if err := lockUse(ctx, tx, child, in.Stamp); err != nil {
		return nil, err
	}
	return useValues(ctx, tx, child)
}

// endInside schreibt die Laufleistung des Inhalts beim Ausbau und liest sie, wie sie danach steht.
func endInside(ctx context.Context, tx pgx.Tx, in InsideInput, at time.Time, by string) ([]savedValue, error) {
	if err := laterValues(ctx, tx, in.Use, at, in.Values); err != nil {
		return nil, err
	}
	if err := endValues(ctx, tx, in.Use, at, in.Values, in.Taken, by); err != nil {
		return nil, err
	}
	return useValues(ctx, tx, in.Use)
}

// mountInside gibt dem Inhalt eines eben eingebauten Kopfs seinen Einsatz.
func mountInside(ctx context.Context, tx pgx.Tx, head, set *item, c Content, use, place, infra string, at time.Time, by string) error {
	if c.Loose.Part != "" {
		child, err := newChild(ctx, tx, "", c.Loose.Part, c.Loose.Qty, use, place, infra, at, by)
		if err != nil {
			return err
		}
		return RefreshDue(ctx, tx, `u.id = $1::uuid`, child)
	}
	if set == nil {
		return nil
	}
	return set.enter(ctx, tx, "mount", head, use, place, infra, at, by)
}

func newChild(ctx context.Context, tx pgx.Tx, item, part string, qty float64, use, place, infra string, at time.Time, by string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO tooling_uses (item_id, part_id, qty, place_id, infrastructure_id, started_at, started_by, parent_use_id)
		VALUES (NULLIF($1, '')::uuid, NULLIF($2, '')::uuid, NULLIF($3::numeric, 0), $4::uuid, $5::uuid, $6, NULLIF($7, '')::uuid, $8::uuid) RETURNING id::text`,
		item, part, qty, place, infra, at, by, use).Scan(&id)
	return id, taken(err)
}

// enter: Der Satz läuft mit dem Kopf (use leer = der Kopf steht in der Werkstatt).
func (it *item) enter(ctx context.Context, tx pgx.Tx, action string, head *item, use, place, infra string, at time.Time, by string) error {
	before, child := *it, ""
	if use != "" {
		var err error
		if child, err = newChild(ctx, tx, it.id, "", 0, use, place, infra, at, by); err != nil {
			return err
		}
		it.Status, it.LastInfra = InUse, infra
	}
	it.Parent = head.id
	if err := it.step(ctx, tx, before, event{action: action, use: child, at: at, by: by, main: head.stepID, other: head.id}); err != nil {
		return err
	}
	return RefreshDue(ctx, tx, `u.id = NULLIF($1, '')::uuid`, child)
}

// unmountInside beendet mit dem Ausbau des Kopfs den Einsatz seines Inhalts; die Messer bleiben im Kopf. Bei losen Messern kommt der Merker
// für das Zurücknehmen an den Kopf (vor dessen Schritt), beim Satz steht er an dessen eigenem Schritt (danach).
func (head *item) unmountLoose(ctx context.Context, tx pgx.Tx, c Content, in ChangeInput, at time.Time, saved []savedValue) error {
	if c.Loose.Part == "" || in.Inside.Use == "" {
		return nil
	}
	ended, err := endInside(ctx, tx, in.Inside, at, in.By)
	if err != nil {
		return At(StepRun, err)
	}
	reason, err := changeReason(ctx, tx, in.Unplanned, in.ReasonID)
	if err != nil {
		return err
	}
	if err := endUse(ctx, tx, in.Inside.Use, at, in.By, "", in.Unplanned, reason, ""); err != nil {
		return err
	}
	head.Loose = &looseUse{Use: in.Inside.Use, Values: saved, Ended: ended}
	return nil
}

func (set *item) unmountSet(ctx context.Context, tx pgx.Tx, head *item, in ChangeInput, at time.Time, saved []savedValue) error {
	if set == nil || in.Inside.Use == "" {
		return nil
	}
	ended, err := endInside(ctx, tx, in.Inside, at, in.By)
	if err != nil {
		return At(StepRun, err)
	}
	set.Values, set.Ended = saved, ended
	reason, err := changeReason(ctx, tx, in.Unplanned, in.ReasonID)
	if err != nil {
		return err
	}
	before := *set
	set.Values, set.Ended = nil, nil
	set.Status = Stock // ausgebaut, nicht geschärft: Seine Laufleistung seit dem Schärfen zählt weiter
	if err := endUse(ctx, tx, in.Inside.Use, at, in.By, "", in.Unplanned, reason, ""); err != nil {
		return err
	}
	return set.step(ctx, tx, before, event{action: "unmount", use: in.Inside.Use, reason: reason, storage: set.Storage, at: at, by: in.By, main: head.stepID, other: head.id})
}

// HeadInput: Messer eines Kopfs tauschen, herausnehmen oder einsetzen – eingebaut oder in der Werkstatt.
type HeadInput struct {
	HeadID, Expect string // letzter Schritt des Kopfs, den die Person gesehen hat
	Seen           Content
	Inside         InsideInput // laufender Einsatz des bisherigen Inhalts samt Laufleistung
	At             time.Time
	By, Note       string
	Unplanned      bool
	ReasonID       string
	FaultID        string

	// Was mit den bisherigen Messern geschieht
	OutTo, StorageID, RetireReasonID string  // Satz: wie beim Ausbau; lose: StorageID für unbenutzte
	OutBlunt, OutBack, OutGone       float64 // lose Messer

	// Neue Messer; beides leer = der Kopf bleibt leer
	InSet          string
	InPart, InNode string
	InQty          float64

	Nodes []PartNode // geprüfte Lagerorte (ResolveHead)
}

// headPlan: Lagerorte eines Messertauschs. Sie richten sich nach der letzten Anlage des Kopfs, sonst nach seiner Abteilung und der des Lagerorts.
type headPlan struct{ blunt, back, mounts string }

// ResolveHead liest den Inhalt des Kopfs und bestimmt die Lagerorte: in.Seen und in.Nodes, danach prüft der Aufrufer die Rechte.
func ResolveHead(ctx context.Context, q Querier, in *HeadInput) error {
	c, err := ContentOf(ctx, q, in.HeadID)
	if err != nil {
		return err
	}
	in.Seen = c
	_, in.Nodes, err = headNodes(ctx, q, *in, c)
	return err
}

func headNodes(ctx context.Context, q Querier, in HeadInput, c Content) (p headPlan, nodes []PartNode, err error) {
	var infra string // Anlage, an der der Kopf ist oder zuletzt war
	if err = q.QueryRow(ctx, `SELECT COALESCE((SELECT last_infrastructure_id::text FROM tooling_items WHERE id = $1::uuid), '')`, in.HeadID).Scan(&infra); err != nil {
		return p, nil, err
	}
	near := func(role, node string) (string, error) {
		if infra != "" {
			return RoleNodeAt(ctx, q, infra, role)
		}
		return roleNode(ctx, q, strings.Replace(deptChain, "%s", `SELECT department_id AS id, 0 AS depth FROM storage_department WHERE storage_node_id::text = split_part($1, ' ', 1) AND department_id IS NOT NULL
			UNION SELECT department_id, 0 FROM tooling_department WHERE item_id::text = split_part($1, ' ', 2) AND department_id IS NOT NULL`, 1), node+" "+in.HeadID, role)
	}
	add := func(part, node string) {
		if x := (PartNode{part, node}); node != "" && !slices.Contains(nodes, x) {
			nodes = append(nodes, x)
		}
	}
	if l := c.Loose; l.Part != "" {
		if l.Node == "" {
			return p, nil, refuse("Der Lagerort „im Einsatz“ dieser Messer wurde gelöscht. Bitte den letzten Messertausch zurücknehmen oder den Bestand im Lager berichtigen.")
		}
		if in.OutBlunt > 0 {
			if p.blunt, err = near(RoleBlunt, l.Node); err != nil {
				return p, nil, err
			}
		}
		if in.OutBack > 0 {
			if p.back = in.StorageID; p.back == "" {
				p.back = l.From
			}
			if p.back == "" {
				return p, nil, refuseAt("storage_node_id", "Bitte einen Lagerort für die unbenutzten Teile wählen.")
			}
		}
		add(l.Part, l.Node)
		add(l.Part, p.blunt)
		add(l.Part, p.back)
	}
	if in.InPart != "" {
		if p.mounts, err = near(RoleInUse, in.InNode); err != nil {
			return p, nil, err
		}
		add(in.InPart, in.InNode)
		add(in.InPart, p.mounts)
	}
	return p, nodes, nil
}

// HeadChange tauscht die Messer eines Kopfs ganz oder gar nicht. Steckt etwas im Kopf, kommt es immer zuerst heraus.
func HeadChange(ctx context.Context, tx pgx.Tx, in HeadInput) ([]*inventory.StockMovement, error) {
	for _, v := range []*float64{&in.OutBlunt, &in.OutBack, &in.OutGone, &in.InQty} {
		*v = roundQty(*v)
	}
	if in.InSet != "" && in.InPart != "" {
		return nil, refuseAt("rein", "Bitte entweder einen Satz oder lose Messer einsetzen.")
	}
	place, infra, use, err := lockHeadPlace(ctx, tx, in)
	if err != nil {
		return nil, err
	}
	items, all, err := lockWithContent(ctx, tx, []string{in.HeadID}, in.InSet)
	if err != nil {
		return nil, err
	}
	head, was := items[in.HeadID], all[in.HeadID]
	if head == nil {
		return nil, refuse("Dieses Werkzeug gibt es nicht mehr.")
	}
	if !was.same(in.Seen) {
		return nil, ErrStale
	}
	if err := seenLast(ctx, tx, in.HeadID, in.Expect); err != nil {
		return nil, err
	}
	if now, err := headUse(ctx, tx, in.HeadID); err != nil {
		return nil, err
	} else if now != use {
		return nil, ErrStale
	}
	mounting := in.InSet != "" || in.InPart != ""
	switch {
	case head.build != BuildHead:
		return nil, refuse("Messer lassen sich nur an einem Kopf tauschen.")
	case head.Status != InUse && head.Status != Stock && head.Status != Waiting:
		return nil, refuse("In diesem Zustand lassen sich die Messer nicht tauschen.")
	case was.Empty() && !mounting:
		return nil, refuseAt("rein", "Bitte die neuen Messer wählen.")
	}
	saved, err := lockInside(ctx, tx, use, in.Inside)
	if err != nil {
		return nil, err
	}
	at := in.At
	for _, it := range items {
		if at, err = itemTime(ctx, tx, it.id, at); err != nil {
			return nil, err
		}
	}
	plan, nodes, err := headNodes(ctx, tx, in, was)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(nodes, in.Nodes) {
		return nil, ErrStale
	}
	var parts []string
	for _, p := range []string{was.Loose.Part, in.InPart} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) > 0 { // zuletzt, vor den Kleinteilen (lockPartKind): ab hier ändert sich ihr Bestand nur noch durch diesen Tausch
		if err := inventory.LockStock(ctx, tx, parts); err != nil {
			return nil, err
		}
	}
	reason := ""
	if !was.Empty() {
		if reason, err = changeReason(ctx, tx, in.Unplanned, in.ReasonID); err != nil {
			return nil, err
		}
	}
	before := *head
	head.KnivesOpen = mounting // ein eingebauter Kopf bleibt eingebaut; nach dem Ausbau gilt die Sperre
	if err := head.step(ctx, tx, before, event{action: "knives", use: use, reason: reason, at: at, by: in.By, note: in.Note}); err != nil {
		return nil, err
	}
	var ended []savedValue
	if in.Inside.Use != "" {
		if ended, err = endInside(ctx, tx, in.Inside, at, in.By); err != nil {
			return nil, err
		}
		if err := closeTask(ctx, tx, in.Inside.Use, "Messer getauscht."); err != nil {
			return nil, err
		}
	}
	if infra == "" { // Verbrauch in der Werkstatt gehört zur letzten Anlage
		infra = head.LastInfra
	}
	h := headStep{head: head, at: at, in: in, infra: infra, reason: reason, plan: plan}
	if set := items[was.Set]; set != nil {
		if err := h.unloadSet(ctx, tx, set, saved, ended); err != nil {
			return nil, err
		}
	}
	if was.Loose.Part != "" {
		if err := h.unloadLoose(ctx, tx, was.Loose, saved, ended); err != nil {
			return nil, err
		}
	}
	if set := items[in.InSet]; set != nil {
		if err := h.loadSet(ctx, tx, set, use, place); err != nil {
			return nil, err
		}
	}
	if in.InPart != "" {
		if err := h.loadLoose(ctx, tx, use, place); err != nil {
			return nil, err
		}
	}
	return h.moves, nil
}

// SharpInput: „Messer scharf melden“ am Kopf.
type SharpInput struct {
	HeadID, Expect string  // letzter Schritt des Kopfs, den die Person gesehen hat
	Seen           Content // Messer, an denen das Recht geprüft wurde
	At             time.Time
	By, Note       string
}

// ReportSharp hebt die Sperre nach einem Messertausch auf. Am Satz und an der Zahl seiner Schärfungen ändert das nichts.
func ReportSharp(ctx context.Context, tx pgx.Tx, in SharpInput) error {
	items, all, err := lockWithContent(ctx, tx, []string{in.HeadID})
	if err != nil {
		return err
	}
	head, c := items[in.HeadID], all[in.HeadID]
	if !c.same(in.Seen) {
		return ErrStale
	}
	if err := seenLast(ctx, tx, in.HeadID, in.Expect); err != nil {
		return err
	}
	switch {
	case head.build != BuildHead || c.Empty():
		return refuse("In diesem Kopf stecken keine Messer.")
	case !head.KnivesOpen:
		return refuse("Die Messer in diesem Kopf sind schon als scharf gemeldet.")
	}
	at, err := itemTime(ctx, tx, head.id, in.At)
	if err != nil {
		return err
	}
	before := *head
	head.KnivesOpen = false
	return head.step(ctx, tx, before, event{action: "knives_sharp", at: at, by: in.By, note: in.Note})
}

func headUse(ctx context.Context, q Querier, head string) (string, error) {
	var use string
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM tooling_uses WHERE item_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL), '')`, head).Scan(&use)
	return use, err
}

// lockHeadPlace sperrt die Einsatzstelle eines eingebauten Kopfs. Neue Messer kommen nur an eine laufende Anlage.
func lockHeadPlace(ctx context.Context, tx pgx.Tx, in HeadInput) (place, infra, use string, err error) {
	if use, err = headUse(ctx, tx, in.HeadID); err != nil || use == "" {
		return "", "", "", err
	}
	var active, running bool
	if err = tx.QueryRow(ctx, `SELECT p.id::text, u.infrastructure_id::text, p.active, f.active FROM tooling_uses u JOIN tooling_places p ON p.id = u.place_id
		JOIN infrastructure f ON f.id = u.infrastructure_id WHERE u.id = $1::uuid FOR UPDATE OF p`, use).Scan(&place, &infra, &active, &running); err != nil {
		return "", "", "", err
	}
	if in.InSet != "" || in.InPart != "" {
		if !active {
			return "", "", "", refuse("Diese Einsatzstelle ist stillgelegt.")
		}
		if !running {
			return "", "", "", refuse(infraGone)
		}
	}
	return place, infra, use, nil
}

// headStep: ein laufender Messertausch.
type headStep struct {
	head          *item
	at            time.Time
	in            HeadInput
	infra, reason string
	plan          headPlan
	moves         []*inventory.StockMovement
}

func (h *headStep) unloadSet(ctx context.Context, tx pgx.Tx, set *item, saved, ended []savedValue) error {
	set.Values, set.Ended = saved, ended
	return unmount(ctx, tx, set, h.in.Inside.Use, h.at, ChangeInput{By: h.in.By, Unplanned: h.in.Unplanned, ReasonID: h.in.ReasonID, OutTo: h.in.OutTo, StorageID: h.in.StorageID,
		RetireReasonID: h.in.RetireReasonID, FaultID: h.in.FaultID, Note: h.in.Note}, event{action: "unload", main: h.head.stepID, other: h.head.id})
}

func (h *headStep) unloadLoose(ctx context.Context, tx pgx.Tx, l looseLoad, saved, ended []savedValue) error {
	in := h.in
	if in.Inside.Use != "" {
		if err := endUse(ctx, tx, in.Inside.Use, h.at, in.By, in.Note, in.Unplanned, h.reason, in.FaultID); err != nil {
			return err
		}
	}
	s := partSplit{part: l.Part, node: l.Node, blunt: h.plan.blunt, back: h.plan.back, qty: l.Qty, toBlunt: in.OutBlunt, toBack: in.OutBack, gone: in.OutGone, reason: in.RetireReasonID, by: in.By, infra: h.infra}
	if err := s.book(ctx, tx, "Messer herausgenommen"); err != nil {
		return err
	}
	h.moves = append(h.moves, s.moves...)
	if _, err := tx.Exec(ctx, `DELETE FROM tooling_head_parts WHERE head_id = $1::uuid`, h.head.id); err != nil {
		return err
	}
	_, err := partEvent{part: l.Part, action: "unload", use: in.Inside.Use, from: l.Node, to: s.to(), infra: h.infra, reason: s.reason, note: in.Note, by: in.By, at: h.at, qty: l.Qty,
		blunt: in.OutBlunt, back: in.OutBack, gone: in.OutGone, main: h.head.stepID, head: h.head.id, before: partBefore{FromRole: RoleInUse, Values: saved, Ended: ended, Load: &l}}.save(ctx, tx, s.moves)
	return err
}

// insertKind: Art der Messer dieses Kopfs und seine Plätze (0 = nicht angegeben).
func insertKind(ctx context.Context, tx pgx.Tx, head string) (kind string, slots int, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(k.insert_kind_id::text, ''), COALESCE(i.pieces, 0) FROM tooling_items i JOIN tooling_kinds k ON k.id = i.kind_id WHERE i.id = $1::uuid`, head).Scan(&kind, &slots)
	if err == nil && kind == "" {
		err = refuse("Für diesen Kopf ist nicht festgelegt, welche Messer hineingehören. Bitte unter „Arten und Gründe“ bei seiner Art die Messer wählen.")
	}
	return kind, slots, err
}

const knivesWrong, knivesMany = "Diese Messer passen nicht zu diesem Kopf.", "So viele Messer passen nicht in diesen Kopf."

// stillFits: Zurücknehmen setzt Messer nur wieder ein, wenn sie nach den heutigen Stammdaten noch in den Kopf gehören. Kopf und Satz sind gesperrt.
func stillFits(ctx context.Context, tx pgx.Tx, head, kind string, qty float64) error {
	want, slots, err := insertKind(ctx, tx, head)
	switch {
	case err != nil:
		return err
	case kind != want:
		return refuse(knivesWrong)
	case slots > 0 && qty > float64(slots):
		return refuse("Der Kopf hat inzwischen zu wenige Plätze für die bisherigen Messer. Bitte zuerst in den Stammdaten die Zahl der Messer oder der Plätze berichtigen.")
	}
	return nil
}

func setPieces(ctx context.Context, tx pgx.Tx, set string) (n int, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(pieces, 0) FROM tooling_items WHERE id = $1::uuid`, set).Scan(&n)
	return n, err
}

func (h *headStep) loadSet(ctx context.Context, tx pgx.Tx, set *item, use, place string) error {
	kind, slots, err := insertKind(ctx, tx, h.head.id)
	if err != nil {
		return err
	}
	pieces, err := setPieces(ctx, tx, set.id)
	if err != nil {
		return err
	}
	switch {
	case set.Parent != "":
		return refuse(inHead)
	case set.build != BuildSet || set.kind != kind:
		return refuseAt("rein", knivesWrong)
	case set.Status != Stock:
		return refuseAt("rein", "Einsetzen lässt sich nur ein Satz, der scharf im Lager liegt.")
	case slots > 0 && pieces > slots:
		return refuseAt("rein", knivesMany)
	}
	return set.enter(ctx, tx, "load", h.head, use, place, h.infra, h.at, h.in.By)
}

func (h *headStep) loadLoose(ctx context.Context, tx pgx.Tx, use, place string) error {
	in := h.in
	kind, slots, err := insertKind(ctx, tx, h.head.id)
	if err != nil {
		return err
	}
	if slots > 0 && in.InQty > float64(slots) {
		return refuseAt("in_qty", knivesMany)
	}
	if err := sharpPart(ctx, tx, in.InPart, in.InNode, kind, in.InQty, knivesWrong); err != nil {
		return err
	}
	moves, err := transferParts(ctx, tx, in.By, "Messer eingesetzt", inventory.TransferItem{PartID: in.InPart, FromNodeID: in.InNode, ToNodeID: h.plan.mounts, Qty: in.InQty})
	if err != nil {
		return err
	}
	h.moves = append(h.moves, moves...)
	if err := putLoose(ctx, tx, h.head.id, looseLoad{Part: in.InPart, Qty: in.InQty, Node: h.plan.mounts, From: in.InNode, At: h.at}); err != nil {
		return err
	}
	child := ""
	if use != "" {
		if child, err = newChild(ctx, tx, "", in.InPart, in.InQty, use, place, h.infra, h.at, in.By); err != nil {
			return err
		}
		if err := RefreshDue(ctx, tx, `u.id = $1::uuid`, child); err != nil {
			return err
		}
	}
	_, err = partEvent{part: in.InPart, action: "load", use: child, from: in.InNode, to: h.plan.mounts, infra: h.infra, by: in.By, at: h.at, qty: in.InQty,
		main: h.head.stepID, head: h.head.id}.save(ctx, tx, moves)
	return err
}

func putLoose(ctx context.Context, tx pgx.Tx, head string, l looseLoad) error {
	_, err := tx.Exec(ctx, `INSERT INTO tooling_head_parts (head_id, part_id, qty, node_id, from_node_id, loaded_at)
		VALUES ($1::uuid, $2::uuid, $3, (SELECT id FROM storage_nodes WHERE id::text = $4), (SELECT id FROM storage_nodes WHERE id::text = $5), $6)`,
		head, l.Part, l.Qty, l.Node, l.From, l.At)
	return err
}

// ReplaceInput: einzelne Messer eines Satzes ersetzen (Bruch, Kerbe). Der Satz bleibt derselbe; seine Laufleistung läuft weiter.
type ReplaceInput struct {
	ItemID, Expect, ReasonID, Note, By string
	Qty                                int
	At                                 time.Time
	PartID, PartNode                   string // Entnahme aus dem Lager; leer = ohne
}

// lockWithHead sperrt einen Satz und den Kopf, in dem er steckt (nil = keiner), nach Kennung.
func lockWithHead(ctx context.Context, tx pgx.Tx, set string) (it, head *item, err error) {
	parent, err := HeadOf(ctx, tx, set)
	if err != nil {
		return nil, nil, err
	}
	items, err := lockItems(ctx, tx, set, parent)
	if err != nil {
		return nil, nil, err
	}
	if it = items[set]; it.Parent != parent {
		return nil, nil, ErrStale
	}
	return it, items[parent], nil
}

// HeadOf: Kopf, in dem dieser Satz steckt; "" = keiner.
func HeadOf(ctx context.Context, q Querier, set string) (head string, err error) {
	err = q.QueryRow(ctx, `SELECT COALESCE((SELECT parent_id::text FROM tooling_items WHERE id = $1::uuid), '')`, set).Scan(&head)
	return head, err
}

// Replace bucht das Ersetzen einzelner Messer. Steckt der Satz in einem Kopf, ist dieser danach gesperrt wie nach einem Messertausch; sein
// Schritt hängt an dem des Satzes und geht nur mit ihm zurück.
func Replace(ctx context.Context, tx pgx.Tx, in ReplaceInput) ([]*inventory.StockMovement, error) {
	it, head, err := lockWithHead(ctx, tx, in.ItemID)
	if err == nil {
		err = seenLast(ctx, tx, in.ItemID, in.Expect)
	}
	if err != nil {
		return nil, err
	}
	pieces, err := setPieces(ctx, tx, it.id)
	if err != nil {
		return nil, err
	}
	switch {
	case it.build != BuildSet:
		return nil, refuse("Einzelne Messer lassen sich nur in einem Satz ersetzen.")
	case it.Status != InUse && it.Status != Stock && it.Status != Waiting:
		return nil, refuse("Dieser Schritt geht im jetzigen Zustand nicht.")
	case in.Qty < 1:
		return nil, refuseAt("qty", "Bitte eine Menge größer als 0 angeben.")
	case pieces > 0 && in.Qty > pieces:
		return nil, refuseAt("qty", "So viele Messer hat der Satz nicht.")
	}
	if err := checkReason(ctx, tx, "change", in.ReasonID); err != nil {
		return nil, err
	}
	at, err := itemTime(ctx, tx, it.id, in.At)
	if err == nil && head != nil {
		at, err = itemTime(ctx, tx, head.id, at)
	}
	if err != nil {
		return nil, err
	}
	use, err := headUse(ctx, tx, it.id)
	if err != nil {
		return nil, err
	}
	before := *it
	if err := it.step(ctx, tx, before, event{action: "replace", use: use, reason: in.ReasonID, at: at, by: in.By, note: in.Note, qty: in.Qty}); err != nil {
		return nil, err
	}
	if head != nil {
		old := *head
		head.KnivesOpen = true
		if err := head.step(ctx, tx, old, event{action: "replace", main: it.stepID, reason: in.ReasonID, at: at, by: in.By, note: in.Note, qty: in.Qty}); err != nil {
			return nil, err
		}
	}
	if in.PartID == "" {
		return nil, nil
	}
	if err := inventory.LockStock(ctx, tx, []string{in.PartID}); err != nil {
		return nil, err
	}
	if err := sharpPart(ctx, tx, in.PartID, in.PartNode, it.kind, float64(in.Qty), "Dieses Teil gehört nicht zur Art dieses Satzes."); err != nil {
		return nil, err
	}
	infra := ""
	if it.Status == InUse {
		infra = it.LastInfra
	}
	m, err := consumePart(ctx, tx, in.PartID, in.PartNode, infra, in.By, "Messer im Satz "+it.number+" ersetzt", float64(in.Qty))
	if err != nil {
		return nil, err
	}
	moves := []*inventory.StockMovement{m}
	return moves, linkMoves(ctx, tx, "item_event_id", it.stepID, moves)
}

// UndoTouch: Lagerorte, an denen das Zurücknehmen eines Werkzeugschritts bucht – für Rechte und Sperren. Meist leer.
func UndoTouch(ctx context.Context, q Querier, event string) ([]PartNode, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT m.part_id::text, m.storage_node_id::text FROM tooling_stock_moves t JOIN stock_movements m ON m.id = t.movement_id
		WHERE m.storage_node_id IS NOT NULL AND (t.item_event_id = $1::uuid
			OR t.event_id IN (SELECT id FROM tooling_part_events WHERE main_event_id = $1::uuid AND undone_at IS NULL)) ORDER BY 1, 2`, event)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PartNode])
}

// UndoGone: Teil, von dem bei diesem Schritt am Kopf Messer ausgemustert wurden; "" = keines. Das nimmt nur der Bereichsadministrator zurück.
// Ein dabei ausgemusterter Satz hat dafür seinen eigenen letzten Schritt und wird in seiner Akte zurückgeholt.
func UndoGone(ctx context.Context, q Querier, event string) (part string, err error) {
	err = q.QueryRow(ctx, `SELECT COALESCE((SELECT part_id::text FROM tooling_part_events WHERE main_event_id = $1::uuid AND undone_at IS NULL AND reason_id IS NOT NULL LIMIT 1), '')`, event).Scan(&part)
	return part, err
}

// LinkedItems: Werkzeuge, deren Schritt an diesem hängt.
func LinkedItems(ctx context.Context, q Querier, event string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT item_id::text FROM tooling_events WHERE main_event_id = $1::uuid AND undone_at IS NULL ORDER BY action, item_id`, event) // load vor unload
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// undoLinked nimmt zurück, was zu einem Schritt am Kopf gehört: erst, was hineinkam, dann, was herauskam.
func undoLinked(ctx context.Context, tx pgx.Tx, items map[string]*item, main Step, in UndoInput) ([]*inventory.StockMovement, error) {
	ids, err := LinkedItems(ctx, tx, main.ID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		it := items[id]
		if it == nil {
			return nil, ErrStale
		}
		last, err := LastStep(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if last.Action == "retire" {
			return nil, refuse("Der Satz wurde bei diesem Tausch ausgemustert. Das nimmt zuerst der Bereichsadministrator in der Akte des Satzes zurück.")
		}
		if last.main != main.ID && main.Action == "replace" {
			return nil, refuse("Am Kopf ist inzwischen etwas geschehen. Bitte in seiner Akte zuerst den letzten Schritt zurücknehmen.")
		}
		if last.main != main.ID {
			return nil, refuse("Mit den Messern ist inzwischen etwas geschehen. Bitte in ihrer Akte zuerst den letzten Schritt zurücknehmen.")
		}
		if err := it.undoStep(ctx, tx, last, in); err != nil {
			return nil, err
		}
		if last.Action == "unload" {
			pieces, err := setPieces(ctx, tx, id)
			if err == nil {
				err = stillFits(ctx, tx, it.Parent, it.kind, float64(pieces))
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return undoLinkedParts(ctx, tx, main.ID, in)
}

func undoLinkedParts(ctx context.Context, tx pgx.Tx, main string, in UndoInput) ([]*inventory.StockMovement, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, part_id::text, action, COALESCE(use_id::text, ''), COALESCE(from_node_id::text, ''), COALESCE(head_id::text, ''), before FROM tooling_part_events
		WHERE main_event_id = $1::uuid AND undone_at IS NULL ORDER BY action, id FOR UPDATE`, main)
	if err != nil {
		return nil, err
	}
	type linked struct {
		ID, Part, Action, Use, From, Head string
		Before                            []byte
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[linked])
	if err != nil {
		return nil, err
	}
	var moves []*inventory.StockMovement
	for _, l := range list {
		var old partBefore
		if err := json.Unmarshal(l.Before, &old); err != nil {
			return nil, err
		}
		if err := sameRole(ctx, tx, l.From, old.FromRole); err != nil {
			return nil, err
		}
		switch l.Action {
		case "load":
			if _, err := tx.Exec(ctx, `DELETE FROM tooling_head_parts WHERE head_id = $1::uuid`, l.Head); err != nil {
				return nil, err
			}
			if l.Use != "" {
				if err := voidUse(ctx, tx, l.Use, "Messertausch zurückgenommen."); err != nil {
					return nil, err
				}
			}
		case "unload":
			if old.Load == nil {
				return nil, ErrStale
			}
			info, err := lockPartKind(ctx, tx, l.Part) // das Ersatzteil hat Undo schon gesperrt (LockStock)
			if err == nil {
				err = stillFits(ctx, tx, l.Head, info.kind, old.Load.Qty)
			}
			if err != nil {
				return nil, err
			}
			if err := putLoose(ctx, tx, l.Head, *old.Load); err != nil {
				return nil, err
			}
			if l.Use != "" {
				if err := reopenUse(ctx, tx, l.Use, old.Values, old.Ended); err != nil {
					return nil, err
				}
			}
		}
		back, err := reverseMoves(ctx, tx, "event_id", l.ID, in.Note, in.By)
		if err != nil {
			return nil, err
		}
		moves = append(moves, back...)
		if _, err := tx.Exec(ctx, `UPDATE tooling_part_events SET undone_at = NOW(), undone_by = NULLIF($2, '')::uuid, undo_note = $3 WHERE id = $1::uuid`, l.ID, in.By, in.Note); err != nil {
			return nil, err
		}
	}
	return moves, nil
}

// undoReplace storniert die Entnahme für ersetzte Messer.
func undoReplace(ctx context.Context, tx pgx.Tx, event string, in UndoInput) ([]*inventory.StockMovement, error) {
	nodes, err := UndoTouch(ctx, tx, event)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if err := sameRole(ctx, tx, n.Node, RoleSharp); err != nil {
			return nil, err
		}
	}
	return reverseMoves(ctx, tx, "item_event_id", event, in.Note, in.By)
}

// checkBuild: Ausführung und Stückzahl; ein Einzelwerkzeug hat keine.
func checkBuild(build string, pieces *int) error {
	switch {
	case build != BuildTool && build != BuildSet && build != BuildHead:
		return refuseAt("build", "Ungültige Auswahl.")
	case pieces != nil && (build == BuildTool || *pieces < 1 || *pieces > 999):
		return refuseAt("pieces", "Bitte die Zahl der Messer zwischen 1 und 999 angeben.")
	}
	return nil
}

// SetBuild ändert Ausführung und Stückzahl. Steckt das Werkzeug in einem Kopf, ist es selbst einer mit Messern oder gibt es schon Schritte
// dazu, bleibt die Ausführung.
func SetBuild(ctx context.Context, tx pgx.Tx, id, build string, pieces *int) error {
	it, err := lockOne(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := checkBuild(build, pieces); err != nil {
		return err
	}
	if build != it.build {
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_events WHERE item_id = $1::uuid AND undone_at IS NULL AND action IN ('load', 'unload', 'knives', 'replace'))`, id).Scan(&used); err != nil {
			return err
		}
		if used || it.Status == InUse {
			return refuseAt("build", "Die Ausführung lässt sich nicht mehr ändern: Das Werkzeug ist eingebaut oder es gab schon einen Messertausch.")
		}
	}
	if pieces != nil {
		c, err := ContentOf(ctx, tx, id)
		if err != nil {
			return err
		}
		var other int // Messer im Kopf bzw. Plätze des Kopfs, in dem dieser Satz steckt
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT pieces FROM tooling_items WHERE id::text = $1), 0)`, c.Set+it.Parent).Scan(&other); err != nil {
			return err
		}
		if n := float64(*pieces); (it.Parent != "" && other > 0 && *pieces > other) || (it.Parent == "" && (float64(other) > n || c.Loose.Qty > n)) {
			return refuseAt("pieces", knivesMany)
		}
	}
	_, err = tx.Exec(ctx, `UPDATE tooling_items SET build = $2, pieces = $3 WHERE id = $1::uuid`, id, build, pieces)
	return err
}

// Apart: Steckt das Werkzeug in keinem Kopf und steckt nichts in ihm? Der Aufrufer hat es gesperrt.
func Apart(ctx context.Context, tx pgx.Tx, id string) error {
	it, err := lockOne(ctx, tx, id)
	if err != nil {
		return err
	}
	return it.apart(ctx, tx)
}
