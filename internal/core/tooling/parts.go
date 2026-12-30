package tooling

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

// Kleinteile als Menge (Paket 5a, Migration 640): Zerspanermesser, Wendeplatten, einfache Bohrer. Sie bleiben Ersatzteile; einen
// zweiten Bestand gibt es nicht. „scharf / im Einsatz / stumpf / außer Haus“ sind Lagerorte (tooling_node_roles, ohne Aufgabe =
// scharf). Einsatz und Lagerbuchung entstehen in derselben Transaktion; gebucht wird nur über das Lagermodul, zurückgenommen
// nur mit dessen Storno. tooling_stock_moves hält fest, welche Buchung zu welchem Schritt gehört.
// Gesperrt werden die Teile zuletzt (inventory.LockStock); die geteilte Inventursperre nimmt der Aufrufer als Erstes (LockStockFirst).

// Aufgaben eines Lagerorts; "" = scharf.
const (
	RoleSharp = ""
	RoleInUse = "in_use"
	RoleBlunt = "blunt"
	RoleAway  = "away"
)

// Führung einer Art.
const (
	TrackSingle   = "single"
	TrackQuantity = "quantity"
	TrackBoth     = "both"
)

// Schritte einer Menge außerhalb der Maschine.
const (
	PartSend      = "send"       // stumpf → außer Haus
	PartSharpened = "sharpened"  // stumpf oder außer Haus → scharf
	PartBlunt     = "back_blunt" // ungeschärft zurück
	PartRetire    = "retire"     // Verbrauch auf die letzte Anlage
)

// PartNode: ein Teil an einem Lagerort – daran hängt das Recht zum Buchen.
type PartNode struct{ Part, Node string }

// LockStockFirst nimmt die geteilte Inventursperre – vor allen anderen Sperren einer Buchung, die auch das Lager ändert.
// Wer sie später nähme, könnte mit dem Start einer Inventur verklemmen.
func LockStockFirst(ctx context.Context, tx pgx.Tx) error { return inventory.LockStock(ctx, tx, nil) }

func roundQty(v float64) float64 { return math.Round(v*1000) / 1000 }

// deptChain: Abteilungen d mit Abstand – die eigenen und alle übergeordneten.
const deptChain = `WITH RECURSIVE d AS (%s UNION ALL SELECT p.parent_id, d.depth + 1 FROM d JOIN departments p ON p.id = d.id WHERE p.parent_id IS NOT NULL AND d.depth < 50)`

const pickRole = ` SELECT r.storage_node_id::text FROM tooling_stock_roles r JOIN storage_nodes n ON n.id = r.storage_node_id AND n.active
	LEFT JOIN d ON d.id = r.department_id WHERE r.role = $2 AND (r.department_id IS NULL OR d.id IS NOT NULL) ORDER BY d.depth NULLS LAST, r.id LIMIT 1 FOR SHARE OF r` // die Einstellungen sperren die Zeile FOR UPDATE

var roleNames = map[string]string{RoleInUse: "im Einsatz", RoleBlunt: "stumpf", RoleAway: "außer Haus"}

func roleNode(ctx context.Context, q Querier, sql, id, role string) (string, error) {
	var node string
	err := q.QueryRow(ctx, sql+pickRole, id, role).Scan(&node)
	if errors.Is(err, pgx.ErrNoRows) {
		var hidden bool // festgelegt, aber ausgeblendet
		if err := q.QueryRow(ctx, sql+` SELECT EXISTS (SELECT 1 FROM tooling_stock_roles r JOIN storage_nodes n ON n.id = r.storage_node_id AND NOT n.active
			WHERE r.role = $2 AND (r.department_id IS NULL OR r.department_id IN (SELECT id FROM d)))`, id, role).Scan(&hidden); err != nil {
			return "", err
		}
		if hidden {
			return "", refuse("Der Lagerort für „" + roleNames[role] + "“ ist ausgeblendet. Bitte ihn im Lager wieder einblenden oder unter „Arten und Gründe“ → „Lagerorte für Kleinteile“ einen anderen festlegen.")
		}
		return "", refuse("Es fehlt ein Lagerort für „" + roleNames[role] + "“. Bitte unter „Arten und Gründe“ → „Lagerorte für Kleinteile“ festlegen.")
	}
	return node, err
}

// RoleNodeAt: Lagerort mit dieser Aufgabe für eine Anlage – ihre Abteilung, dann die übergeordneten, dann „für alle“.
func RoleNodeAt(ctx context.Context, q Querier, infra, role string) (string, error) {
	return roleNode(ctx, q, strings.Replace(deptChain, "%s", `SELECT department_id AS id, 0 AS depth FROM infrastructure_department WHERE infrastructure_id = $1::uuid AND department_id IS NOT NULL`, 1), infra, role)
}

// roleNodeFrom: Lagerort mit dieser Aufgabe passend zu einem Ort mit Aufgabe (dieselbe Abteilung zuerst).
func roleNodeFrom(ctx context.Context, q Querier, node, role string) (string, error) {
	return roleNode(ctx, q, strings.Replace(deptChain, "%s", `SELECT department_id AS id, 0 AS depth FROM tooling_node_roles WHERE storage_node_id = $1::uuid AND department_id IS NOT NULL`, 1), node, role)
}

// NodeRole: Aufgabe eines Lagerorts (RoleSharp = keine).
func NodeRole(ctx context.Context, q Querier, node string) (string, error) {
	var role string
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT role FROM tooling_node_roles WHERE storage_node_id = $1::uuid), '')`, node).Scan(&role)
	return role, err
}

// CheckHome: Passt der Lagerort zu einem Einzelwerkzeug in diesem Zustand? Die Orte mit Aufgabe sind für Kleinteile da: „im Einsatz“ geht nie,
// „stumpf“ und „außer Haus“ nicht für ein scharfes Werkzeug.
func CheckHome(ctx context.Context, q Querier, node, status string) error {
	if node == "" {
		return nil
	}
	switch role, err := NodeRole(ctx, q, node); {
	case err != nil:
		return err
	case role == RoleInUse:
		return refuseAt("storage_node_id", "Dieser Lagerort ist nur für eingebaute Kleinteile. Bitte einen anderen wählen.")
	case status == Stock && role != RoleSharp:
		return refuseAt("storage_node_id", "Dieser Lagerort ist für stumpfe Teile oder Teile außer Haus. Bitte einen anderen wählen.")
	}
	return nil
}

// newHome prüft den Lagerort nach einem Schritt. Ein bisheriger bleibt, wie er ist – außer das Werkzeug kommt gerade scharf ins Lager.
func (it *item) newHome(ctx context.Context, tx pgx.Tx, before item) error {
	if it.Storage == before.Storage && (it.Status != Stock || before.Status == Stock) {
		return nil
	}
	return CheckHome(ctx, tx, it.Storage, it.Status)
}

// partInfo: Art des Teils, unter Sperre gelesen.
type partInfo struct {
	number, kind, tracking, unit string
	sharpenable, active          bool
}

// whole: Teile, die in Stück zählen, bucht das Werkzeugarchiv nur ganz. Das Lager selbst lässt drei Nachkommastellen zu.
func (p partInfo) whole(field string, qty float64) error {
	if qty = roundQty(qty); Pieces(p.unit) && qty != math.Trunc(qty) {
		return refuseAt(field, "Bitte eine ganze Zahl angeben. Dieses Teil wird in Stück geführt.")
	}
	return nil
}

func (p partInfo) quantity() bool { return p.tracking == TrackQuantity || p.tracking == TrackBoth }

// lockPartKind sperrt Kleinteil und Art. Überall dieselbe Reihenfolge: erst das Ersatzteil (inventory.LockStock), dann das Kleinteil.
func lockPartKind(ctx context.Context, tx pgx.Tx, part string) (partInfo, error) {
	var p partInfo
	err := tx.QueryRow(ctx, `SELECT s.part_number, t.kind_id::text, k.tracking, s.unit, k.sharpenable, s.active FROM tooling_parts t JOIN tooling_kinds k ON k.id = t.kind_id
		JOIN spare_parts s ON s.id = t.part_id WHERE t.part_id = $1::uuid FOR SHARE OF t, k`, part).Scan(&p.number, &p.kind, &p.tracking, &p.unit, &p.sharpenable, &p.active)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, refuse("Dieses Teil gehört nicht zum Werkzeugarchiv. Bitte ihm unter „Kleinteile“ eine Art geben.")
	}
	return p, err
}

// openPart: Menge an der Einsatzstelle samt Herkunft.
type openPart struct {
	part, use, fromNode, useNode string
	qty                          float64
}

func openPartUse(ctx context.Context, q Querier, use string) (openPart, error) {
	p := openPart{use: use}
	err := q.QueryRow(ctx, `SELECT COALESCE(u.part_id::text, ''), COALESCE(u.qty, 0)::float8, COALESCE(e.from_node_id::text, ''), COALESCE(e.to_node_id::text, '')
		FROM tooling_uses u LEFT JOIN tooling_part_events e ON e.use_id = u.id AND e.action = 'mount' AND e.undone_at IS NULL WHERE u.id = $1::uuid`, use).
		Scan(&p.part, &p.qty, &p.fromNode, &p.useNode)
	return p, err
}

// ResolveParts bestimmt die Lagerorte eines Wechsels mit Kleinteilen: in.Nodes, danach prüft der Aufrufer dort die Rechte. Change rechnet
// unter den Sperren noch einmal und bucht nur, wenn dasselbe herauskommt. Ohne Kleinteile bleibt in.Nodes leer.
func ResolveParts(ctx context.Context, q Querier, in *ChangeInput) error {
	nodes, err := changeNodes(ctx, q, *in)
	in.Nodes = nodes.list()
	return err
}

// changePlan: beteiligte Lagerorte.
type changePlan struct {
	out                 openPart
	blunt, back, mounts string // Ziele; mounts = Ort „im Einsatz“ für das neue Teil
	in                  ChangeInput
}

func (p changePlan) list() []PartNode {
	var out []PartNode
	add := func(part, node string) {
		if x := (PartNode{part, node}); part != "" && node != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if p.out.part != "" {
		add(p.out.part, p.out.useNode)
		add(p.out.part, p.blunt)
		add(p.out.part, p.back)
	}
	if p.in.InPart != "" {
		add(p.in.InPart, p.in.InNode)
		add(p.in.InPart, p.mounts)
	}
	return out
}

func changeNodes(ctx context.Context, q Querier, in ChangeInput) (p changePlan, err error) {
	for _, v := range []*float64{&in.OutBlunt, &in.OutBack, &in.OutGone, &in.InQty} { // das Lager rechnet mit drei Nachkommastellen
		*v = roundQty(*v)
	}
	p.in = in
	var infra string
	if err = q.QueryRow(ctx, `SELECT infrastructure_id::text FROM tooling_places WHERE id = $1::uuid`, in.PlaceID).Scan(&infra); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = refuse("Diese Einsatzstelle gibt es nicht mehr.")
		}
		return p, err
	}
	if in.ExpectUse != "" {
		if p.out, err = openPartUse(ctx, q, in.ExpectUse); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				err = ErrStale
			}
			return p, err
		}
	}
	if p.out.part != "" {
		if p.out.useNode == "" {
			return p, At(StepOut, refuse("Der Lagerort „im Einsatz“, von dem diese Teile zurückkommen, wurde gelöscht. Bitte den Einbau zurücknehmen oder den Bestand im Lager berichtigen."))
		}
		if in.OutBlunt > 0 {
			if p.blunt, err = RoleNodeAt(ctx, q, infra, RoleBlunt); err != nil {
				return p, At(StepOut, err)
			}
		}
		if in.OutBack > 0 {
			if p.back = in.StorageID; p.back == "" {
				p.back = p.out.fromNode
			}
			if p.back == "" {
				return p, At(StepOut, refuseAt("storage_node_id", "Bitte einen Lagerort für die unbenutzten Teile wählen."))
			}
		}
	}
	if in.InPart != "" {
		if p.mounts, err = RoleNodeAt(ctx, q, infra, RoleInUse); err != nil {
			return p, At(StepIn, err)
		}
	}
	return p, nil
}

// planParts sperrt die beteiligten Teile und prüft, dass die Lagerorte noch die geprüften sind.
func planParts(ctx context.Context, tx pgx.Tx, in ChangeInput) (changePlan, error) {
	p, err := changeNodes(ctx, tx, in)
	if err != nil {
		return p, err
	}
	if !slices.Equal(p.list(), in.Nodes) {
		return p, ErrStale
	}
	var parts []string
	for _, x := range []string{p.out.part, in.InPart} {
		if x != "" {
			parts = append(parts, x)
		}
	}
	if len(parts) == 0 {
		return p, nil
	}
	return p, inventory.LockStock(ctx, tx, parts)
}

// partStockErr übersetzt Ablehnungen des Lagers in Meldungen für die Person.
func partStockErr(err error) error {
	var neg *inventory.NegativeStockError
	var area *inventory.AreaLockedError
	var moved *inventory.TransferRefused
	var pub *database.Refusal
	switch {
	case err == nil || errors.As(err, &pub):
		return err
	case errors.As(err, &neg):
		return refuse("Der Bestand am Lagerort reicht nicht mehr. Die Teile wurden inzwischen weitergebucht.")
	case errors.As(err, &area):
		return refuse(area.Error())
	case errors.As(err, &moved):
		return refuse("Das Lager nimmt die Umbuchung nicht an: " + moved.Error() + ".")
	}
	return err
}

func stockAt(ctx context.Context, q Querier, part, node string) (float64, error) {
	var n float64
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT qty FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid), 0)::float8`, part, node).Scan(&n)
	return n, err
}

// partEvent: ein Schritt im Verlauf der Mengen.
type partEvent struct {
	part, action, use, from, to, infra, reason, partner, note, by string
	qty, blunt, back, gone                                        float64
	cost                                                          *float64
	main, head                                                    string // Schritt am Kopf, zu dem dieser gehört, und der Kopf
	at                                                            time.Time
	before                                                        partBefore
}

// partBefore: Laufleistung vor und nach dem Ausbau (wie item.Values und item.Ended) und die Aufgabe des Herkunftsorts beim Buchen.
type partBefore struct {
	FromRole string       `json:"from_role"`
	Values   []savedValue `json:"values,omitempty"`
	Ended    []savedValue `json:"ended,omitempty"`
	Load     *looseLoad   `json:"load,omitempty"` // Messer aus einem Kopf: wie sie dort steckten
}

func (e partEvent) save(ctx context.Context, tx pgx.Tx, moves []*inventory.StockMovement) (string, error) {
	raw, err := json.Marshal(e.before)
	if err != nil {
		return "", err
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO tooling_part_events (part_id, action, use_id, qty, qty_blunt, qty_back, qty_gone, from_node_id, to_node_id, infrastructure_id,
			reason_id, partner_id, cost, note, happened_at, recorded_by, before, main_event_id, head_id)
		VALUES ($1::uuid, $2, NULLIF($3, '')::uuid, $4, $5, $6, $7, NULLIF($8, '')::uuid, NULLIF($9, '')::uuid, NULLIF($10, '')::uuid, NULLIF($11, '')::uuid,
			NULLIF($12, '')::uuid, $13, $14, $15, NULLIF($16, '')::uuid, $17::jsonb, NULLIF($18, '')::uuid, NULLIF($19, '')::uuid) RETURNING id::text`,
		e.part, e.action, e.use, e.qty, e.blunt, e.back, e.gone, e.from, e.to, e.infra, e.reason, e.partner, e.cost, e.note, e.at, e.by, string(raw), e.main, e.head).Scan(&id); err != nil {
		return "", err
	}
	return id, linkMoves(ctx, tx, "event_id", id, moves)
}

func linkMoves(ctx context.Context, tx pgx.Tx, col, id string, moves []*inventory.StockMovement) error {
	for _, m := range moves {
		if _, err := tx.Exec(ctx, `INSERT INTO tooling_stock_moves (movement_id, `+col+`) VALUES ($1::uuid, $2::uuid)`, m.ID, id); err != nil {
			return err
		}
	}
	return nil
}

const partReference = "Werkzeugarchiv"

func transferParts(ctx context.Context, tx pgx.Tx, by, note string, items ...inventory.TransferItem) ([]*inventory.StockMovement, error) {
	if len(items) == 0 {
		return nil, nil
	}
	_, moves, err := inventory.TransferInTx(ctx, tx, items, by, inventory.TransferOpts{Reference: partReference, Notes: note, Tooling: true})
	return moves, partStockErr(err)
}

func consumePart(ctx context.Context, tx pgx.Tx, part, node, infra, by, note string, qty float64) (*inventory.StockMovement, error) {
	m, err := inventory.BookTx(ctx, tx, &inventory.BookMovementInput{PartID: part, StorageNodeID: node, Type: inventory.MovementOut, Qty: qty,
		InfrastructureID: infra, Reference: partReference, Notes: note, NoNegative: true, Tooling: true}, by)
	return m, partStockErr(err)
}

// unmountPart beendet den Einsatz einer Menge und teilt sie auf: stumpf, unbenutzt zurück, ausgemustert (bzw. verbraucht).
func unmountPart(ctx context.Context, tx pgx.Tx, p changePlan, infra string, at time.Time, before partBefore) ([]*inventory.StockMovement, error) {
	in, out := p.in, p.out
	before.FromRole = RoleInUse
	reason, err := changeReason(ctx, tx, in.Unplanned, in.ReasonID)
	if err != nil {
		return nil, err
	}
	if err := endUse(ctx, tx, out.use, at, in.By, in.Note, in.Unplanned, reason, in.FaultID); err != nil {
		return nil, err
	}
	s := partSplit{part: out.part, node: out.useNode, blunt: p.blunt, back: p.back, qty: out.qty, toBlunt: in.OutBlunt, toBack: in.OutBack, gone: in.OutGone,
		reason: in.RetireReasonID, by: in.By, infra: infra}
	if err := s.book(ctx, tx, "Ausbau"); err != nil {
		return nil, err
	}
	_, err = partEvent{part: out.part, action: "unmount", use: out.use, from: out.useNode, to: s.to(), infra: infra, reason: s.reason, note: in.Note, by: in.By, at: at,
		qty: out.qty, blunt: in.OutBlunt, back: in.OutBack, gone: in.OutGone, before: before}.save(ctx, tx, s.moves)
	return s.moves, err
}

// partSplit teilt eine Menge vom Lagerort „im Einsatz“ auf: stumpf, unbenutzt zurück, ausgemustert (bzw. verbraucht).
type partSplit struct {
	part, node, blunt, back    string // blunt und back: Zielorte
	qty, toBlunt, toBack, gone float64
	reason, by, infra          string // reason: Grund des Ausmusterns; nach book leer, wenn nichts ausgemustert wurde
	moves                      []*inventory.StockMovement
}

// to: Zielort im Verlauf.
func (s *partSplit) to() string {
	if s.blunt != "" {
		return s.blunt
	}
	return s.back
}

func (s *partSplit) book(ctx context.Context, tx pgx.Tx, note string) error {
	info, err := lockPartKind(ctx, tx, s.part)
	if err != nil {
		return err
	}
	for _, v := range []float64{s.toBlunt, s.toBack, s.gone} {
		if v < 0 || v != v {
			return refuse("Die Menge ist keine gültige Zahl.")
		}
	}
	odd := info.whole("", s.qty) != nil // eine krumme eingebaute Menge (Altbestand) muss herauskommen: der Rest einmal, sonst nur Ganze
	for _, x := range []struct {
		field string
		qty   float64
	}{{"qty_blunt", s.toBlunt}, {"qty_back", s.toBack}, {"qty_gone", s.gone}} {
		if err := info.whole(x.field, x.qty); err != nil && !odd {
			return err
		} else if err != nil {
			odd = false
		}
	}
	if roundQty(s.toBlunt+s.toBack+s.gone-s.qty) != 0 {
		return refuseAt("qty_back", "Bitte die ganze ausgebaute Menge aufteilen.")
	}
	if s.toBlunt > 0 && !info.sharpenable {
		return refuse("Diese Art wird nicht geschärft. Bitte als verbraucht oder unbenutzt zurück eintragen.")
	}
	if !(s.gone > 0) || !info.sharpenable {
		s.reason = ""
	} else if s.reason == "" {
		return refuseAt("retire_reason_id", "Bitte einen Grund für das Ausmustern wählen.")
	} else if err := checkReason(ctx, tx, "retire", s.reason); err != nil {
		return err
	}
	if s.back != "" {
		if role, err := NodeRole(ctx, tx, s.back); err != nil {
			return err
		} else if role != RoleSharp {
			return refuseAt("storage_node_id", "Unbenutzte Teile gehören an einen Lagerort für scharfe Teile.")
		}
	}
	have, err := stockAt(ctx, tx, s.part, s.node)
	if err != nil {
		return err
	}
	if roundQty(have-s.qty) < 0 {
		return refuse("Am Lagerort „im Einsatz“ liegen weniger Teile, als eingebaut sind. Bitte dort den Bestand im Lager auf die eingebaute Menge korrigieren. Was wirklich fehlt, danach beim Ausbau als ausgemustert oder verbraucht eintragen.")
	}
	var items []inventory.TransferItem
	if s.toBlunt > 0 {
		items = append(items, inventory.TransferItem{PartID: s.part, FromNodeID: s.node, ToNodeID: s.blunt, Qty: s.toBlunt})
	}
	if s.toBack > 0 {
		items = append(items, inventory.TransferItem{PartID: s.part, FromNodeID: s.node, ToNodeID: s.back, Qty: s.toBack})
	}
	if s.moves, err = transferParts(ctx, tx, s.by, note, items...); err != nil {
		return err
	}
	if s.gone > 0 {
		m, err := consumePart(ctx, tx, s.part, s.node, s.infra, s.by, note, s.gone)
		if err != nil {
			return err
		}
		s.moves = append(s.moves, m)
	}
	return nil
}

// sharpPart: Lässt sich diese Menge scharfer Teile vom Lagerort nehmen? wrong = Meldung, wenn die Art nicht passt.
func sharpPart(ctx context.Context, tx pgx.Tx, part, node, kind string, qty float64, wrong string) error {
	info, err := lockPartKind(ctx, tx, part)
	if err != nil {
		return err
	}
	switch {
	case info.kind != kind:
		return refuse(wrong)
	case !info.quantity():
		return refuse("Diese Art wird nur mit Einzelstücken geführt.")
	case !info.active:
		return refuse("Dieses Ersatzteil ist nicht mehr aktiv.")
	case !(roundQty(qty) > 0):
		return refuseAt("in_qty", "Bitte angeben, wie viele eingebaut werden – eine Zahl größer als 0.")
	}
	if role, err := NodeRole(ctx, tx, node); err != nil {
		return err
	} else if role != RoleSharp {
		return refuse("Einbauen lassen sich nur Teile von einem Lagerort für scharfe Teile.")
	}
	have, err := stockAt(ctx, tx, part, node)
	if err != nil {
		return err
	}
	if roundQty(have-qty) < 0 {
		return refuseAt("in_qty", "So viele liegen dort nicht.")
	}
	return info.whole("in_qty", qty)
}

// mountPart baut eine Menge ein: Umbuchung an den Ort „im Einsatz“ und ein Einsatz mit Menge.
func mountPart(ctx context.Context, tx pgx.Tx, p changePlan, infra, kind string, at time.Time, note string) (string, []*inventory.StockMovement, error) {
	in := p.in
	if err := sharpPart(ctx, tx, in.InPart, in.InNode, kind, in.InQty, "Dieses Teil passt nicht zur Art der Einsatzstelle."); err != nil {
		return "", nil, err
	}
	moves, err := transferParts(ctx, tx, in.By, "Einbau", inventory.TransferItem{PartID: in.InPart, FromNodeID: in.InNode, ToNodeID: p.mounts, Qty: in.InQty})
	if err != nil {
		return "", nil, err
	}
	var use string
	if err := tx.QueryRow(ctx, `INSERT INTO tooling_uses (part_id, qty, place_id, infrastructure_id, started_at, started_by, start_note)
		VALUES ($1::uuid, $2, $3::uuid, $4::uuid, $5, NULLIF($6, '')::uuid, $7) RETURNING id::text`, in.InPart, roundQty(in.InQty), in.PlaceID, infra, at, in.By, note).Scan(&use); err != nil {
		return "", nil, taken(err)
	}
	if _, err := (partEvent{part: in.InPart, action: "mount", use: use, from: in.InNode, to: p.mounts, infra: infra, note: note, by: in.By, at: at, qty: roundQty(in.InQty)}).save(ctx, tx, moves); err != nil {
		return "", nil, err
	}
	return use, moves, RefreshDue(ctx, tx, `u.id = $1::uuid`, use)
}

// PartStepInput: ein Schritt außerhalb der Maschine.
type PartStepInput struct {
	PartID, Action, FromNode, ToNode   string // ToNode: bei „geschärft“ gewählt, sonst aus der Aufgabe des Lagerorts (ResolveStep)
	PartnerID, ReasonID, InfraID, Note string
	By                                 string
	Qty                                float64
	Cost                               *float64
	At                                 time.Time
}

// ResolveStep ergänzt den Zielort (ToNode) aus den Aufgaben der Lagerorte; der Aufrufer prüft dort die Rechte.
func ResolveStep(ctx context.Context, q Querier, in *PartStepInput) (err error) {
	switch in.Action {
	case PartSend:
		in.ToNode, err = roleNodeFrom(ctx, q, in.FromNode, RoleAway)
	case PartBlunt:
		in.ToNode, err = roleNodeFrom(ctx, q, in.FromNode, RoleBlunt)
	case PartRetire:
		in.ToNode = ""
	}
	return err
}

// PartStep bucht versenden, geschärft zurück, ungeschärft zurück und ausmustern.
func PartStep(ctx context.Context, tx pgx.Tx, in PartStepInput) ([]*inventory.StockMovement, error) {
	if err := inventory.LockStock(ctx, tx, []string{in.PartID}); err != nil {
		return nil, err
	}
	seen := in.ToNode
	if err := ResolveStep(ctx, tx, &in); err != nil {
		return nil, err
	}
	if in.ToNode != seen { // die Aufgabe des Lagerorts hat sich eben geändert
		return nil, ErrStale
	}
	info, err := lockPartKind(ctx, tx, in.PartID)
	if err != nil {
		return nil, err
	}
	at, err := checkTime(in.At, time.Time{})
	if err != nil {
		return nil, err
	}
	if in.Qty = roundQty(in.Qty); !(in.Qty > 0) {
		return nil, refuseAt("qty", "Bitte eine Menge größer als 0 angeben.")
	}
	if in.Cost != nil && *in.Cost < 0 {
		return nil, refuseAt("cost", "Die Kosten dürfen nicht negativ sein.")
	}
	from, err := NodeRole(ctx, tx, in.FromNode)
	if err != nil {
		return nil, err
	}
	switch in.Action {
	case PartSend:
		if from != RoleBlunt {
			return nil, refuse("Versenden lassen sich nur stumpfe Teile.")
		}
	case PartSharpened:
		if from != RoleBlunt && from != RoleAway {
			return nil, refuse("Geschärft zurück geht nur für stumpfe Teile oder solche außer Haus.")
		}
		if in.ToNode == "" {
			return nil, refuseAt("storage_node_id", "Bitte einen Lagerort wählen.")
		}
		if role, err := NodeRole(ctx, tx, in.ToNode); err != nil {
			return nil, err
		} else if role != RoleSharp {
			return nil, refuseAt("storage_node_id", "Geschärfte Teile gehören an einen Lagerort für scharfe Teile.")
		}
	case PartBlunt:
		if from != RoleAway {
			return nil, refuse("Ungeschärft zurück geht nur für Teile außer Haus.")
		}
	case PartRetire:
		if from == RoleInUse {
			return nil, refuse("Eingebaute Teile werden beim Werkzeugwechsel ausgemustert.")
		}
		if err := checkReason(ctx, tx, "retire", in.ReasonID); err != nil {
			return nil, err
		}
	default:
		return nil, refuse("Diesen Schritt gibt es nicht.")
	}
	if !info.sharpenable && in.Action != PartRetire {
		return nil, refuse("Diese Art wird nicht geschärft.")
	}
	have, err := stockAt(ctx, tx, in.PartID, in.FromNode)
	if err != nil {
		return nil, err
	}
	if roundQty(have-in.Qty) < 0 {
		return nil, refuseAt("qty", "So viele liegen dort nicht.")
	}
	if roundQty(have-in.Qty) != 0 { // alles, was dort liegt, geht immer – auch ein krummer Altbestand
		if err := info.whole("qty", in.Qty); err != nil {
			return nil, err
		}
	}
	var moves []*inventory.StockMovement
	if in.Action == PartRetire {
		m, err := consumePart(ctx, tx, in.PartID, in.FromNode, in.InfraID, in.By, "Ausgemustert", in.Qty)
		if err != nil {
			return nil, err
		}
		moves = append(moves, m)
	} else {
		in.InfraID, in.ReasonID = "", ""
		if moves, err = transferParts(ctx, tx, in.By, map[string]string{PartSend: "Zum Schärfen verschickt", PartSharpened: "Geschärft zurück", PartBlunt: "Ungeschärft zurück"}[in.Action],
			inventory.TransferItem{PartID: in.PartID, FromNodeID: in.FromNode, ToNodeID: in.ToNode, Qty: in.Qty}); err != nil {
			return nil, err
		}
	}
	_, err = partEvent{part: in.PartID, action: in.Action, from: in.FromNode, to: in.ToNode, infra: in.InfraID, reason: in.ReasonID, partner: in.PartnerID,
		note: in.Note, by: in.By, at: at, qty: in.Qty, cost: in.Cost, before: partBefore{FromRole: from}}.save(ctx, tx, moves)
	return moves, err
}

// PartUndoInfo: was das Zurücknehmen eines Schritts berührt – für Rechte und Sperren.
type PartUndoInfo struct {
	Part, Action, Use, Place, Infra string
	From                            string // Herkunft der Teile; dorthin gehen sie zurück
	Head                            string // Kopf, wenn der Schritt zu einem Messertausch gehört: nur dort zurücknehmen
	Gone                            bool   // mustert aus (Art mit Schärfen): nur der Bereichsadministrator
	Nodes                           []PartNode
}

// PartUndoOf liest den Schritt; ohne gültigen Schritt ist Part leer.
func PartUndoOf(ctx context.Context, q Querier, event string) (PartUndoInfo, error) {
	var u PartUndoInfo
	err := q.QueryRow(ctx, `SELECT e.part_id::text, e.action, COALESCE(e.use_id::text, ''), COALESCE(x.place_id::text, ''), COALESCE(x.infrastructure_id::text, e.infrastructure_id::text, ''), COALESCE(e.from_node_id::text, ''), e.reason_id IS NOT NULL,
			CASE WHEN e.main_event_id IS NULL THEN '' ELSE COALESCE(e.head_id::text, '-') END
		FROM tooling_part_events e LEFT JOIN tooling_uses x ON x.id = e.use_id WHERE e.id = $1::uuid AND e.undone_at IS NULL`, event).
		Scan(&u.Part, &u.Action, &u.Use, &u.Place, &u.Infra, &u.From, &u.Gone, &u.Head)
	if errors.Is(err, pgx.ErrNoRows) {
		return PartUndoInfo{}, nil
	}
	if err != nil {
		return u, err
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT m.part_id::text, m.storage_node_id::text FROM tooling_stock_moves t JOIN stock_movements m ON m.id = t.movement_id
		WHERE t.event_id = $1::uuid AND m.storage_node_id IS NOT NULL ORDER BY 1, 2`, event)
	if err != nil {
		return u, err
	}
	u.Nodes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[PartNode])
	return u, err
}

// PartUndoInput: einen Schritt zurücknehmen.
type PartUndoInput struct {
	EventID, By, Note string
	Admin             bool
}

// UndoPart nimmt einen Schritt einer Menge zurück: Der Einsatz bekommt seinen alten Stand, die Lagerbuchungen werden storniert. Liegen die
// Teile nicht mehr dort, wo der Schritt sie hinbrachte, geht es nicht.
func UndoPart(ctx context.Context, tx pgx.Tx, in PartUndoInput) ([]*inventory.StockMovement, error) {
	if in.Note == "" {
		return nil, refuseAt("note", "Bitte einen Grund angeben.")
	}
	u, err := PartUndoOf(ctx, tx, in.EventID)
	if err != nil {
		return nil, err
	}
	if u.Part == "" {
		return nil, ErrStale
	}
	if u.Head != "" {
		return nil, refuse("Dieser Schritt gehört zu einem Kopf. Bitte ihn dort zurücknehmen.")
	}
	if u.Gone && !in.Admin {
		return nil, refuse("Eine Ausmusterung nimmt nur der Bereichsadministrator zurück.")
	}
	if u.Place != "" { // Sperrreihenfolge: Einsatzstelle, Einsatz, zuletzt das Teil
		if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_places WHERE id = $1::uuid FOR UPDATE`, u.Place); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_uses WHERE id = $1::uuid FOR UPDATE`, u.Use); err != nil {
			return nil, err
		}
	}
	if err := inventory.LockStock(ctx, tx, []string{u.Part}); err != nil {
		return nil, err
	}
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT before FROM tooling_part_events WHERE id = $1::uuid AND undone_at IS NULL FOR UPDATE`, in.EventID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrStale
	}
	if err != nil {
		return nil, err
	}
	var old partBefore
	if err := json.Unmarshal(raw, &old); err != nil {
		return nil, err
	}
	// Die Einstellungen sperren einen Lagerort FOR UPDATE, bevor sie seine Aufgabe ändern: erst sperren, dann lesen
	var nodes []string
	for _, n := range u.Nodes {
		nodes = append(nodes, n.Node)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM storage_nodes WHERE id::text = ANY($1) ORDER BY id FOR SHARE`, nodes); err != nil {
		return nil, err
	}
	if err := sameRole(ctx, tx, u.From, old.FromRole); err != nil {
		return nil, err
	}
	switch u.Action {
	case "mount":
		err = undoPartMount(ctx, tx, u.Use)
	case "unmount":
		err = reopenUse(ctx, tx, u.Use, old.Values, old.Ended)
	}
	if err != nil {
		return nil, err
	}
	moves, err := reverseMoves(ctx, tx, "event_id", in.EventID, in.Note, in.By)
	if err != nil {
		return nil, err
	}
	if u.Use != "" {
		if err := RefreshDue(ctx, tx, `u.id = $1::uuid`, u.Use); err != nil {
			return nil, err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE tooling_part_events SET undone_at = NOW(), undone_by = NULLIF($2, '')::uuid, undo_note = $3 WHERE id = $1::uuid`, in.EventID, in.By, in.Note)
	return moves, err
}

func undoPartMount(ctx context.Context, tx pgx.Tx, use string) error {
	tag, err := tx.Exec(ctx, `UPDATE tooling_uses SET voided_at = NOW() WHERE id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL`, use)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return refuse("Diese Teile sind schon wieder ausgebaut. Bitte zuerst den Ausbau zurücknehmen.")
	}
	return closeTask(ctx, tx, use, "Einbau zurückgenommen.")
}

// sameRole: Der Lagerort, von dem Teile kamen, muss noch für denselben Zustand stehen; sonst gälten stumpfe Teile als scharf.
func sameRole(ctx context.Context, tx pgx.Tx, node, role string) error {
	if node == "" {
		return refuse("Der Lagerort, von dem die Teile kamen, wurde gelöscht. Der Schritt lässt sich nicht mehr zurücknehmen.")
	}
	if now, err := NodeRole(ctx, tx, node); err != nil {
		return err
	} else if now != role {
		return refuse("Der Lagerort, von dem die Teile kamen, steht inzwischen für einen anderen Zustand. Bitte zuerst „Lagerorte für Kleinteile“ prüfen.")
	}
	return nil
}

// reverseMoves storniert die Lagerbuchungen eines Schritts bzw. eines übernommenen Werkzeugs. Eine Umbuchung storniert das Lager
// immer auf beiden Seiten; die Gegenseite ist danach schon erledigt.
func reverseMoves(ctx context.Context, tx pgx.Tx, col, id, note, by string) ([]*inventory.StockMovement, error) {
	rows, err := tx.Query(ctx, `SELECT t.movement_id::text FROM tooling_stock_moves t JOIN stock_movements m ON m.id = t.movement_id WHERE t.`+col+` = $1::uuid ORDER BY m.id`, id)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []*inventory.StockMovement
	done := map[string]bool{}
	for _, m := range ids {
		if done[m] {
			continue
		}
		back, err := inventory.StornoInTx(ctx, tx, m, note, by, inventory.StornoOpts{Tooling: true})
		if err != nil {
			return nil, partStockErr(err)
		}
		for _, b := range back {
			done[b.CancelsID] = true
		}
		out = append(out, back...)
	}
	return out, nil
}

// takeFromStock bucht für ein neues Werkzeug ein Stück aus dem Lager aus („Aus dem Lager übernehmen“).
func takeFromStock(ctx context.Context, tx pgx.Tx, item string, in NewItem) (*inventory.StockMovement, error) {
	if err := inventory.LockStock(ctx, tx, []string{in.PartID}); err != nil {
		return nil, err
	}
	if role, err := NodeRole(ctx, tx, in.PartNode); err != nil {
		return nil, err
	} else if role != RoleSharp {
		return nil, refuseAt("aus_lager", "Übernehmen lassen sich nur Teile von einem Lagerort für scharfe Teile.")
	}
	have, err := stockAt(ctx, tx, in.PartID, in.PartNode)
	if err != nil {
		return nil, err
	}
	if have < 1 {
		return nil, refuseAt("aus_lager", "Am gewählten Lagerort liegt kein Stück mehr.")
	}
	var number string
	if err := tx.QueryRow(ctx, `SELECT number FROM tooling_items WHERE id = $1::uuid`, item).Scan(&number); err != nil {
		return nil, err
	}
	m, err := consumePart(ctx, tx, in.PartID, in.PartNode, "", in.By, "Als Werkzeug "+number+" übernommen", 1)
	if err != nil {
		return nil, err
	}
	return m, linkMoves(ctx, tx, "item_id", item, []*inventory.StockMovement{m})
}

// SetPartKind gibt einem Teil eine Werkzeugart (kind leer = wieder herausnehmen).
func SetPartKind(ctx context.Context, tx pgx.Tx, part, kind, by string) error {
	var active bool
	err := tx.QueryRow(ctx, `SELECT active FROM spare_parts WHERE id = $1::uuid FOR SHARE`, part).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuseAt("part_id", "Dieses Ersatzteil gibt es nicht mehr.")
	}
	if err != nil {
		return err
	}
	var old string
	var open, used bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT kind_id::text FROM tooling_parts WHERE part_id = $1::uuid FOR UPDATE), '')`, part).Scan(&old); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_uses WHERE part_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL),
			EXISTS (SELECT 1 FROM tooling_part_events WHERE part_id = $1::uuid)`, part).Scan(&open, &used); err != nil {
		return err
	}
	switch {
	case old == kind:
		return nil
	case old != "" && used && kind == "":
		return refuse("Zu diesem Teil gibt es schon Einsätze oder Schritte. Deshalb lässt es sich nicht mehr aus dem Werkzeugarchiv nehmen.")
	case old != "" && used:
		return refuse("Zu diesem Teil gibt es schon Einsätze oder Schritte. Die Art lässt sich nicht mehr ändern.")
	case kind == "":
		_, err := tx.Exec(ctx, `DELETE FROM tooling_parts WHERE part_id = $1::uuid`, part)
		return err
	case !active:
		return refuseAt("part_id", "Dieses Ersatzteil ist nicht mehr aktiv.")
	}
	var inUse bool // Was dort schon liegt oder reserviert ist, gälte als eingebaut
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_node_roles r WHERE r.role = 'in_use' AND (
			EXISTS (SELECT 1 FROM spare_part_stock b WHERE b.part_id = $1::uuid AND b.storage_node_id = r.storage_node_id AND b.qty <> 0)
			OR EXISTS (SELECT 1 FROM spare_part_reservations v WHERE v.part_id = $1::uuid AND v.storage_node_id = r.storage_node_id AND v.qty <> 0)))`, part).Scan(&inUse); err != nil {
		return err
	}
	if inUse {
		return refuseAt("part_id", "Dieses Teil liegt an einem Lagerort für „im Einsatz“ oder ist dort reserviert. Bitte zuerst im Lager umbuchen.")
	}
	var tracking string
	err = tx.QueryRow(ctx, `SELECT tracking FROM tooling_kinds WHERE id = $1::uuid FOR SHARE`, kind).Scan(&tracking)
	if errors.Is(err, pgx.ErrNoRows) {
		return refuseAt("kind_id", "Diese Art gibt es nicht mehr.")
	}
	if err != nil {
		return err
	}
	if tracking == TrackSingle {
		return refuseAt("kind_id", "Diese Art wird nur mit Einzelstücken geführt. Bitte unter „Arten und Gründe“ die Führung auf „Menge“ oder „beides“ stellen.")
	}
	_, err = tx.Exec(ctx, `INSERT INTO tooling_parts (part_id, kind_id, created_by) VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid)
		ON CONFLICT (part_id) DO UPDATE SET kind_id = excluded.kind_id`, part, kind, by)
	return err
}

// SetPartReadyMin: eigene Mindestzahl eines Teils für „zu wenig einsatzbereit“ (nil = Zahl der Art, 0 = keine Warnung).
func SetPartReadyMin(ctx context.Context, tx pgx.Tx, part string, min *float64) error {
	tag, err := tx.Exec(ctx, `UPDATE tooling_parts SET ready_min = $2::numeric WHERE part_id = $1::uuid`, part, min)
	if err == nil && tag.RowsAffected() == 0 {
		return refuse("Dieses Teil gehört nicht mehr zum Werkzeugarchiv.")
	}
	return err
}

// SetTracking ändert die Führung einer Art. Was schon anders geführt wird, darf nicht heimatlos werden.
func SetTracking(ctx context.Context, tx pgx.Tx, kind, tracking string) error {
	if tracking != TrackSingle && tracking != TrackQuantity && tracking != TrackBoth {
		return refuse("Ungültige Auswahl.")
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_kinds WHERE id = $1::uuid FOR UPDATE`, kind); err != nil {
		return err
	}
	var items, parts bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_items WHERE kind_id = $1::uuid AND status <> 'retired'), EXISTS (SELECT 1 FROM tooling_parts WHERE kind_id = $1::uuid)`, kind).
		Scan(&items, &parts); err != nil {
		return err
	}
	switch {
	case tracking == TrackQuantity && items:
		return refuse("Von dieser Art gibt es Einzelstücke. Bitte „beides“ wählen oder diese zuerst ausmustern.")
	case tracking == TrackSingle && parts:
		return refuse("Zu dieser Art gehören Kleinteile. Bitte „beides“ wählen oder die Teile zuerst herausnehmen.")
	}
	_, err := tx.Exec(ctx, `UPDATE tooling_kinds SET tracking = $2, updated_at = NOW() WHERE id = $1::uuid AND tracking <> $2`, kind, tracking)
	return err
}
