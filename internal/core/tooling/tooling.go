// Package tooling bucht das Werkzeugarchiv: Einbau, Ausbau, Schärfen, Ausmustern und das Zurücknehmen
// (Entwurf docs/superpowers/specs/2026-12-28-werkzeugarchiv-design.md, Migration 548).
//
// Alles läuft in der Transaktion des Aufrufers. Sperrreihenfolge, jeweils nach Kennung: Anlagen und Lagerorte (FOR SHARE,
// nimmt der Aufrufer: toolingBasis.lock), Einsatzstellen, Aufgaben (LockTasks), Werkzeuge samt ihrer Art (FOR SHARE), Einsätze, Schärfaufträge, eingravierte Nummern (Advisory-Lock) –
// so können sich gegenläufige Buchungen nicht verklemmen. Ändert ein Schritt auch das Lager (parts.go), kommt die geteilte Inventursperre
// vor allen anderen (LockStockFirst) und die Ersatzteile kommen ganz zuletzt (inventory.LockStock).
// Rechte prüft der Aufrufer. Meldungen für Anwender sind *database.Refusal.
package tooling

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/modules/inventory"
	"pdh/pkg/database"
)

// Zustände eines Werkzeugs.
const (
	Stock     = "stock"
	InUse     = "in_use"
	Waiting   = "waiting"
	SharpInt  = "sharpening_int"
	SharpExt  = "sharpening_ext"
	Proposed  = "proposed"
	Retired   = "retired"
	ToWaiting = "waiting" // Ziele des Ausbaus
	ToStock   = "stock"
	ToRetire  = "retire"
	ToPropose = "propose"
)

// ErrStale: Inzwischen hat jemand anderes gebucht. Der Aufrufer zeigt den neuen Stand.
var ErrStale = &database.Refusal{Msg: "Inzwischen hat jemand anderes gebucht. Es wurde nichts gespeichert – bitte den neuen Stand prüfen."}

func refuse(msg string) error { return &database.Refusal{Msg: msg} }

// refuseAt: Ablehnung zu einem Formularfeld (die Formulare des Werkzeugarchivs nennen es überall gleich).
func refuseAt(field, msg string) error { return &database.Refusal{Msg: msg, Field: field} }

// Schritte des Assistenten „Werkzeugwechsel“, zu denen eine Ablehnung gehört (StepOf).
const (
	StepOut  = "raus"
	StepWhen = "wann"
	StepRun  = "lauf"
	StepIn   = "rein"
)

type stepError struct {
	step string
	err  error
}

func (e *stepError) Error() string { return e.err.Error() }
func (e *stepError) Unwrap() error { return e.err }

// At merkt an einer Ablehnung, zu welchem Schritt des Assistenten sie gehört; die innerste Angabe gilt.
func At(step string, err error) error {
	if err == nil || StepOf(err) != "" {
		return err
	}
	return &stepError{step, err}
}

// StepOf: Schritt des Assistenten zu einem Fehler ("" = keiner).
func StepOf(err error) string {
	var s *stepError
	if errors.As(err, &s) {
		return s.step
	}
	return ""
}

// item: der gesperrte Stand eines Werkzeugs. Die JSON-Felder sind der Merker für das Zurücknehmen.
type item struct {
	id, kind    string
	sharpenable bool
	stepID      string // zuletzt geschriebener Schritt
	build       string // Ausführung (heads.go)
	number      string

	Status      string     `json:"status"`
	Storage     string     `json:"storage"`
	LastInfra   string     `json:"last_infra"`
	Sharpenings int        `json:"sharpenings"`
	SharpSince  *time.Time `json:"sharp_since"`
	LastSize    *float64   `json:"last_size"`
	PropReason  string     `json:"prop_reason"`
	PropNote    string     `json:"prop_note"`
	PropBy      string     `json:"prop_by"`
	PropAt      *time.Time `json:"prop_at"`
	Parent      string     `json:"parent"`      // Kopf, in dem der Satz steckt
	KnivesOpen  bool       `json:"knives_open"` // Kopf: Messer eingesetzt, aber noch nicht als scharf gemeldet

	Values []savedValue `json:"values,omitempty"` // nur beim Ausbau: die Zwischenstände davor
	Ended  []savedValue `json:"ended,omitempty"`  // und die Laufleistung, wie sie der Ausbau hinterlassen hat
	Loose  *looseUse    `json:"loose,omitempty"`  // dasselbe für lose Messer im ausgebauten Kopf
}

// lockItems sperrt die Werkzeuge in der Reihenfolge ihrer Kennung.
func lockItems(ctx context.Context, tx pgx.Tx, ids ...string) (map[string]*item, error) {
	ids = append([]string(nil), ids...)
	sort.Strings(ids)
	out := map[string]*item{}
	for _, id := range ids {
		if id == "" || out[id] != nil {
			continue
		}
		it := &item{id: id}
		err := tx.QueryRow(ctx, `SELECT i.kind_id::text, k.sharpenable, i.status, COALESCE(i.storage_node_id::text, ''),
				COALESCE(i.last_infrastructure_id::text, ''), i.sharpen_count, i.sharp_since, i.last_size::float8,
				COALESCE(i.proposed_reason_id::text, ''), i.proposed_note, COALESCE(i.proposed_by::text, ''), i.proposed_at, i.build, i.number, COALESCE(i.parent_id::text, ''), i.knives_open
			FROM tooling_items i JOIN tooling_kinds k ON k.id = i.kind_id WHERE i.id = $1::uuid FOR UPDATE OF i FOR SHARE OF k`, id).
			Scan(&it.kind, &it.sharpenable, &it.Status, &it.Storage, &it.LastInfra, &it.Sharpenings, &it.SharpSince, &it.LastSize,
				&it.PropReason, &it.PropNote, &it.PropBy, &it.PropAt, &it.build, &it.number, &it.Parent, &it.KnivesOpen)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, refuse("Dieses Werkzeug gibt es nicht mehr.")
		}
		if err != nil {
			return nil, err
		}
		out[id] = it
	}
	return out, nil
}

func (it *item) save(ctx context.Context, tx pgx.Tx, by string) error {
	_, err := tx.Exec(ctx, `UPDATE tooling_items SET status = $2, storage_node_id = NULLIF($3, '')::uuid, last_infrastructure_id = NULLIF($4, '')::uuid,
			sharpen_count = $5, sharp_since = $6, last_size = $7, proposed_reason_id = NULLIF($8, '')::uuid, proposed_note = $9,
			proposed_by = NULLIF($10, '')::uuid, proposed_at = $11, updated_at = NOW(), updated_by = NULLIF($12, '')::uuid, parent_id = NULLIF($13, '')::uuid, knives_open = $14
		WHERE id = $1::uuid`, it.id, it.Status, it.Storage, it.LastInfra, it.Sharpenings, it.SharpSince, it.LastSize,
		it.PropReason, it.PropNote, it.PropBy, it.PropAt, by, it.Parent, it.KnivesOpen)
	return err
}

func (it *item) clearProposal() {
	it.PropReason, it.PropNote, it.PropBy, it.PropAt = "", "", "", nil
}

// event: ein Schritt des Verlaufs.
type event struct {
	action, use, reason, partner, storage, note, by string
	at                                              time.Time
	external                                        bool
	size, cost                                      *float64
	main, other                                     string // Schritt am Kopf, zu dem dieser gehört, und der Kopf
	qty                                             int    // ersetzte Messer
}

// step schreibt den neuen Stand und den Verlaufseintrag samt dem Stand davor.
func (it *item) step(ctx context.Context, tx pgx.Tx, before item, ev event) error {
	if err := it.save(ctx, tx, ev.by); err != nil {
		return err
	}
	raw, err := json.Marshal(before)
	if err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tooling_events (item_id, action, happened_at, recorded_by, status_before, status_after, use_id,
			reason_id, partner_id, storage_node_id, external, size, cost, note, before, main_event_id, other_id, qty)
		VALUES ($1::uuid, $2, $3, NULLIF($4, '')::uuid, $5, $6, NULLIF($7, '')::uuid, NULLIF($8, '')::uuid, NULLIF($9, '')::uuid,
			NULLIF($10, '')::uuid, $11, $12, $13, $14, $15::jsonb, NULLIF($16, '')::uuid, NULLIF($17, '')::uuid, NULLIF($18::int, 0)) RETURNING id::text`,
		it.id, ev.action, ev.at, ev.by, before.Status, it.Status, ev.use, ev.reason, ev.partner, ev.storage, ev.external, ev.size, ev.cost, ev.note, string(raw), ev.main, ev.other, ev.qty).Scan(&it.stepID); err != nil {
		return err
	}
	if away(before.Status) && !away(it.Status) {
		return it.closeOrderItem(ctx, tx, ev.action, ev.cost != nil)
	}
	return nil
}

// Step: ein Schritt des Verlaufs, so weit ihn das Zurücknehmen braucht.
type Step struct {
	ID, Action, UseID string
	At                time.Time
	before            []byte
	main              string // Schritt am Kopf, zu dem er gehört
}

// LastStep: der letzte gültige Schritt nach dem Anlegen; ohne Schritt ist ID leer. Nachgetragene Kosten (cost) sind keiner.
func LastStep(ctx context.Context, tx pgx.Tx, itemID string) (Step, error) {
	var s Step
	err := tx.QueryRow(ctx, `SELECT id::text, action, COALESCE(use_id::text, ''), happened_at, before, COALESCE(main_event_id::text, '') FROM tooling_events
		WHERE item_id = $1::uuid AND undone_at IS NULL AND action NOT IN ('create', 'cost') ORDER BY seq DESC LIMIT 1`, itemID).
		Scan(&s.ID, &s.Action, &s.UseID, &s.At, &s.before, &s.main)
	if errors.Is(err, pgx.ErrNoRows) {
		return Step{}, nil
	}
	return s, err
}

// checkTime: nicht in der Zukunft und nicht vor dem vorherigen Schritt. Eingaben haben volle Minuten;
// innerhalb derselben Minute zählt der spätere Zeitpunkt.
func checkTime(at, last time.Time) (time.Time, error) {
	if at.IsZero() {
		return at, refuseAt("at", "Bitte einen Zeitpunkt angeben.")
	}
	if at.After(time.Now().Add(time.Minute)) {
		return at, refuseAt("at", "Der Zeitpunkt liegt in der Zukunft.")
	}
	if at.Before(last) {
		if at.Before(last.Truncate(time.Minute)) {
			return at, refuseAt("at", "Der Zeitpunkt liegt vor dem vorherigen Schritt.")
		}
		at = last
	}
	return at, nil
}

// seenLast: Der Schritt, den die Person gesehen hat, muss noch der letzte sein (leer = noch keiner). So bucht ein
// Doppelklick oder eine Wiederholung nach einem Abbruch nicht zweimal.
func seenLast(ctx context.Context, tx pgx.Tx, id, expect string) error {
	last, err := LastStep(ctx, tx, id)
	if err == nil && last.ID != expect {
		return ErrStale
	}
	return err
}

func itemTime(ctx context.Context, tx pgx.Tx, id string, at time.Time) (time.Time, error) {
	last, err := LastStep(ctx, tx, id)
	if err != nil {
		return at, err
	}
	return checkTime(at, last.At)
}

func checkReason(ctx context.Context, tx pgx.Tx, use, id string) error {
	if id == "" {
		return refuse("Bitte einen Grund wählen.")
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_reasons WHERE id = $1::uuid AND use = $2)`, id, use).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return refuse("Diesen Grund gibt es hier nicht.")
	}
	return nil
}

// ChangeInput: ein Wechsel an einer Einsatzstelle – Ausbau, Einbau oder beides zusammen.
type ChangeInput struct {
	PlaceID        string
	ExpectUse      string // Einsatz, den die Person gesehen hat; leer = Einsatzstelle war leer
	Stamp          string // Stand dieses Einsatzes samt Laufleistung (UseStamp)
	In             string // einzubauendes Werkzeug; leer = nichts einbauen
	At             time.Time
	By             string
	Unplanned      bool
	ReasonID       string // Grund des außerplanmäßigen Wechsels
	OutTo          string // ToWaiting, ToStock, ToRetire oder ToPropose
	RetireReasonID string
	StorageID      string // Lagerort des ausgebauten Werkzeugs; leer = sein bisheriger
	FaultID        string
	Note           string
	Values         Values      // Laufleistung des ausgebauten Werkzeugs (usage.go)
	Taken          Taken       // Einheiten, deren Wert die Person vom Zähler übernommen hat
	Inside         InsideInput // Messer im ausgebauten Kopf (heads.go)

	// Kleinteile als Menge (parts.go)
	InPart, InNode             string     // einzubauendes Teil und sein Lagerort (statt In)
	InQty                      float64    // Stückzahl
	OutBlunt, OutBack, OutGone float64    // Aufteilung der ausgebauten Menge: stumpf, unbenutzt zurück (nach StorageID), ausgemustert
	Nodes                      []PartNode // geprüfte Lagerorte (ResolveParts)
}

// ChangeResult: was gebucht wurde.
type ChangeResult struct {
	InfraID, OutUse, OutItem, InUse, InItem string
	OutPart                                 string
	Moves                                   []*inventory.StockMovement // nach dem Commit melden (inventory.PublishBooked)
}

// Change bucht einen Wechsel ganz oder gar nicht.
func Change(ctx context.Context, tx pgx.Tx, in ChangeInput) (ChangeResult, error) {
	var res ChangeResult
	var kind string
	var active, running bool
	err := tx.QueryRow(ctx, `SELECT p.infrastructure_id::text, p.kind_id::text, p.active, f.active FROM tooling_places p JOIN infrastructure f ON f.id = p.infrastructure_id
		WHERE p.id = $1::uuid FOR UPDATE OF p`, in.PlaceID).Scan(&res.InfraID, &kind, &active, &running)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, refuse("Diese Einsatzstelle gibt es nicht mehr.")
	}
	if err != nil {
		return res, err
	}
	var started time.Time
	err = tx.QueryRow(ctx, `SELECT id::text, COALESCE(item_id::text, ''), COALESCE(part_id::text, ''), started_at FROM tooling_uses
		WHERE place_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL AND parent_use_id IS NULL`, in.PlaceID).Scan(&res.OutUse, &res.OutItem, &res.OutPart, &started)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, err
	}
	if res.OutUse != in.ExpectUse {
		return ChangeResult{}, ErrStale
	}
	res.InItem = in.In
	mounts := in.In != "" || in.InPart != ""
	switch {
	case in.In != "" && in.InPart != "":
		return res, At(StepIn, refuse("Bitte entweder ein Werkzeug oder Kleinteile einbauen."))
	case res.OutUse == "" && !mounts:
		return res, At(StepIn, refuse("Die Einsatzstelle ist leer. Bitte ein Werkzeug zum Einbauen wählen."))
	case res.OutItem != "" && res.OutItem == in.In:
		return res, At(StepIn, refuse("Dieses Werkzeug ist hier schon eingebaut."))
	case mounts && !active:
		return res, At(StepIn, refuse("Diese Einsatzstelle ist stillgelegt."))
	case mounts && !running:
		return res, At(StepIn, refuse(infraGone))
	}
	items, inside, err := lockWithContent(ctx, tx, []string{res.OutItem, in.In})
	if err != nil {
		return res, err
	}
	var saved, insideSaved []savedValue
	if res.OutUse != "" { // Laufleistung erst unter der Sperre lesen: NoteValues sperrt denselben Einsatz
		if err := lockUse(ctx, tx, res.OutUse, in.Stamp); err != nil {
			return ChangeResult{}, err
		}
		if saved, err = useValues(ctx, tx, res.OutUse); err != nil {
			return res, err
		}
		if insideSaved, err = lockInside(ctx, tx, res.OutUse, in.Inside); err != nil {
			return ChangeResult{}, err
		}
	}
	var lastHere *time.Time
	if err := tx.QueryRow(ctx, `SELECT MAX(COALESCE(ended_at, started_at)) FROM tooling_uses
		WHERE place_id = $1::uuid AND voided_at IS NULL AND parent_use_id IS NULL`, in.PlaceID).Scan(&lastHere); err != nil {
		return res, err
	}
	at := in.At
	if lastHere != nil {
		if at, err = checkTime(at, *lastHere); err != nil {
			return res, At(StepWhen, err)
		}
	}
	for id := range items {
		if at, err = itemTime(ctx, tx, id, at); err != nil {
			return res, At(StepWhen, err)
		}
	}
	plan, err := planParts(ctx, tx, in) // sperrt die Teile: ab hier ändert sich ihr Bestand nur noch durch diesen Wechsel
	if err != nil {
		return res, err
	}
	if res.OutPart != "" {
		if err := laterValues(ctx, tx, res.OutUse, at, in.Values); err != nil {
			return res, At(StepRun, err)
		}
		if err := endValues(ctx, tx, res.OutUse, at, in.Values, in.Taken, in.By); err != nil {
			return res, At(StepRun, err)
		}
		ended, err := useValues(ctx, tx, res.OutUse)
		if err != nil {
			return res, err
		}
		if res.Moves, err = unmountPart(ctx, tx, plan, res.InfraID, at, partBefore{Values: saved, Ended: ended}); err != nil {
			return res, At(StepOut, err)
		}
		if err := closeTask(ctx, tx, res.OutUse, "Werkzeug gewechselt."); err != nil {
			return res, err
		}
	}
	if out := items[res.OutItem]; out != nil {
		if err := laterValues(ctx, tx, res.OutUse, at, in.Values); err != nil {
			return res, At(StepRun, err)
		}
		if err := endValues(ctx, tx, res.OutUse, at, in.Values, in.Taken, in.By); err != nil {
			return res, At(StepRun, err)
		}
		content := inside[res.OutItem]
		if !content.Empty() && (in.OutTo == ToRetire || in.OutTo == ToPropose) {
			return res, At(StepOut, refuse("In diesem Kopf stecken noch Messer. Bitte ihn ins Lager legen, die Messer herausnehmen und ihn dann ausmustern."))
		}
		if in.Inside.Use != "" {
			if err := closeTask(ctx, tx, in.Inside.Use, "Werkzeug gewechselt."); err != nil {
				return res, err
			}
		}
		if err := out.unmountLoose(ctx, tx, content, in, at, insideSaved); err != nil {
			return res, At(StepOut, err)
		}
		out.Values = saved
		if out.Ended, err = useValues(ctx, tx, res.OutUse); err != nil {
			return res, err
		}
		if err := unmount(ctx, tx, out, res.OutUse, at, in, event{action: "unmount"}); err != nil {
			return res, At(StepOut, err)
		}
		if err := items[content.Set].unmountSet(ctx, tx, out, in, at, insideSaved); err != nil {
			return res, At(StepOut, err)
		}
		if err := closeTask(ctx, tx, res.OutUse, "Werkzeug gewechselt."); err != nil {
			return res, err
		}
	}
	if it := items[in.In]; it != nil {
		if it.Status != Stock {
			return res, At(StepIn, refuse("Einbauen lässt sich nur ein Werkzeug, das scharf im Lager liegt."))
		}
		if it.kind != kind {
			return res, At(StepIn, refuse("Dieses Werkzeug passt nicht zur Art der Einsatzstelle."))
		}
		if it.Parent != "" {
			return res, At(StepIn, refuse(inHead))
		}
		content := inside[in.In]
		if it.KnivesOpen {
			return res, At(StepIn, refuse(knivesOpen))
		}
		if err := tx.QueryRow(ctx, `INSERT INTO tooling_uses (item_id, place_id, infrastructure_id, started_at, started_by, start_note)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, NULLIF($5, '')::uuid, $6) RETURNING id::text`,
			it.id, in.PlaceID, res.InfraID, at, in.By, noteIn(res.OutUse, in.Note)).Scan(&res.InUse); err != nil {
			return res, taken(err)
		}
		before := *it
		it.Status, it.LastInfra = InUse, res.InfraID
		if err := it.step(ctx, tx, before, event{action: "mount", use: res.InUse, at: at, by: in.By, note: noteIn(res.OutUse, in.Note)}); err != nil {
			return res, err
		}
		if err := RefreshDue(ctx, tx, `u.id = $1::uuid`, res.InUse); err != nil {
			return res, err
		}
		if err := mountInside(ctx, tx, it, items[content.Set], content, res.InUse, in.PlaceID, res.InfraID, at, in.By); err != nil {
			return res, At(StepIn, err)
		}
	}
	if in.InPart != "" {
		use, moves, err := mountPart(ctx, tx, plan, res.InfraID, kind, at, noteIn(res.OutUse, in.Note))
		if err != nil {
			return res, At(StepIn, err)
		}
		res.InUse, res.Moves = use, append(res.Moves, moves...)
	}
	return res, nil
}

const infraGone = "Die Anlage dieser Einsatzstelle ist stillgelegt. Ausbauen geht noch, einbauen nicht mehr."

// noteIn: Die Bemerkung gehört zum Ausbau; nur beim reinen Einbau steht sie dort.
func noteIn(outUse, note string) string {
	if outUse != "" {
		return ""
	}
	return note
}

// taken: Der eindeutige Index hat einen zweiten offenen Einsatz verhindert.
func taken(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrStale
	}
	return err
}

// changeReason: Grund eines außerplanmäßigen Wechsels; planmäßig leer.
func changeReason(ctx context.Context, tx pgx.Tx, unplanned bool, id string) (string, error) {
	if !unplanned {
		return "", nil
	}
	return id, checkReason(ctx, tx, "change", id)
}

func endUse(ctx context.Context, tx pgx.Tx, use string, at time.Time, by, note string, unplanned bool, reason, fault string) error {
	_, err := tx.Exec(ctx, `UPDATE tooling_uses SET ended_at = $2, ended_by = NULLIF($3, '')::uuid, end_note = $4, unplanned = $5,
			reason_id = NULLIF($6, '')::uuid, fault_id = NULLIF($7, '')::uuid WHERE id = $1::uuid`, use, at, by, note, unplanned, reason, fault)
	return err
}

// unmount: Ausbau (unmount) oder Herausnehmen aus dem Kopf (unload; ohne Einsatz, wenn er in der Werkstatt steht). ev nennt den Schritt.
func unmount(ctx context.Context, tx pgx.Tx, it *item, use string, at time.Time, in ChangeInput, ev event) error {
	reason, err := changeReason(ctx, tx, in.Unplanned, in.ReasonID)
	if err != nil {
		return err
	}
	before := *it
	it.Values, it.Ended, it.Loose = nil, nil, nil
	if ev.action == "unload" {
		it.Parent = ""
	}
	if in.StorageID != "" {
		it.Storage = in.StorageID
	}
	// Ohne Schärfen gibt es kein Warten darauf: Bis zur Entscheidung liegt es dann im Lager.
	rest := Waiting
	if !it.sharpenable {
		rest = Stock
	}
	switch in.OutTo {
	case ToWaiting:
		if !it.sharpenable {
			return refuse("Diese Art wird nicht geschärft. Bitte ein anderes Ziel wählen.")
		}
		it.Status = Waiting
	case ToStock:
		if it.Storage == "" {
			return refuseAt("storage_node_id", "Bitte einen Lagerort wählen.")
		}
		it.Status = Stock
	case ToRetire, ToPropose:
		if err := checkReason(ctx, tx, "retire", in.RetireReasonID); err != nil {
			return err
		}
		it.Status = rest
	default:
		return refuse("Bitte wählen, wohin das ausgebaute Werkzeug kommt.")
	}
	if in.OutTo != ToRetire { // ausgemustert liegt es nirgends mehr
		if err := it.newHome(ctx, tx, before); err != nil {
			return err
		}
	}
	if use != "" {
		if err := endUse(ctx, tx, use, at, in.By, in.Note, in.Unplanned, reason, in.FaultID); err != nil {
			return err
		}
	}
	ev.use, ev.reason, ev.storage, ev.at, ev.by, ev.note = use, reason, it.Storage, at, in.By, in.Note
	if err := it.step(ctx, tx, before, ev); err != nil {
		return err
	}
	switch in.OutTo {
	case ToRetire:
		return it.retire(ctx, tx, RetireInput{At: at, ReasonID: in.RetireReasonID, Note: in.Note, By: in.By})
	case ToPropose:
		return it.propose(ctx, tx, RetireInput{At: at, ReasonID: in.RetireReasonID, Note: in.Note, By: in.By})
	}
	return nil
}

// RetireInput: Ausmustern bzw. der Vorschlag dazu.
type RetireInput struct {
	ItemID, ReasonID, Note, By, PartnerID string
	Expect                                string // letzter Schritt, den die Person gesehen hat (seenLast)
	At                                    time.Time
	External                              bool // beim Schärfdienst ausgemustert
	Cost                                  *float64
}

func lockOne(ctx context.Context, tx pgx.Tx, id string) (*item, error) {
	items, err := lockItems(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if items[id] == nil {
		return nil, refuse("Dieses Werkzeug gibt es nicht mehr.")
	}
	return items[id], nil
}

func prepareRetire(ctx context.Context, tx pgx.Tx, in *RetireInput) (*item, error) {
	it, err := lockOne(ctx, tx, in.ItemID)
	if err == nil {
		err = seenLast(ctx, tx, in.ItemID, in.Expect)
	}
	if err == nil && it.Status != Retired {
		err = it.apart(ctx, tx)
	}
	if err != nil {
		return nil, err
	}
	switch it.Status {
	case InUse:
		return nil, refuse("Das Werkzeug ist eingebaut. Bitte über den Werkzeugwechsel ausbauen und dabei ausmustern.")
	case Retired:
		return nil, refuse("Das Werkzeug ist schon ausgemustert.")
	}
	if in.At, err = itemTime(ctx, tx, it.id, in.At); err != nil {
		return nil, err
	}
	return it, checkReason(ctx, tx, "retire", in.ReasonID)
}

// Retire mustert ein ausgebautes Werkzeug aus.
func Retire(ctx context.Context, tx pgx.Tx, in RetireInput) error {
	it, err := prepareRetire(ctx, tx, &in)
	if err != nil {
		return err
	}
	return it.retire(ctx, tx, in)
}

func (it *item) retire(ctx context.Context, tx pgx.Tx, in RetireInput) error {
	if away(it.Status) { // wo und bei wem, steht im Auftrag
		var err error
		if _, in.PartnerID, in.External, err = it.orderOf(ctx, tx); err != nil {
			return err
		}
	}
	before := *it
	it.Status = Retired
	it.clearProposal()
	return it.step(ctx, tx, before, event{action: "retire", reason: in.ReasonID, partner: in.PartnerID, external: in.External, cost: in.Cost, at: in.At, by: in.By, note: in.Note})
}

// Propose schlägt das Ausmustern vor; bis zur Entscheidung lässt sich das Werkzeug nicht einbauen.
func Propose(ctx context.Context, tx pgx.Tx, in RetireInput) error {
	it, err := prepareRetire(ctx, tx, &in)
	if err != nil {
		return err
	}
	if it.Status == Proposed {
		return refuse("Für dieses Werkzeug liegt schon ein Vorschlag vor.")
	}
	return it.propose(ctx, tx, in)
}

func (it *item) propose(ctx context.Context, tx pgx.Tx, in RetireInput) error {
	before := *it
	now := time.Now()
	it.Status, it.PropReason, it.PropNote, it.PropBy, it.PropAt = Proposed, in.ReasonID, in.Note, in.By, &now
	return it.step(ctx, tx, before, event{action: "propose", reason: in.ReasonID, at: in.At, by: in.By, note: in.Note})
}

// Decline lehnt den Vorschlag ab: Das Werkzeug ist wieder im Zustand davor.
func Decline(ctx context.Context, tx pgx.Tx, itemID, expect, by, note string) error {
	it, err := lockOne(ctx, tx, itemID)
	if err != nil {
		return err
	}
	last, err := LastStep(ctx, tx, itemID)
	if err != nil {
		return err
	}
	if last.ID != expect {
		return ErrStale
	}
	if it.Status != Proposed || last.Action != "propose" {
		return refuse("Für dieses Werkzeug liegt kein Vorschlag mehr vor.")
	}
	var old item
	if err := json.Unmarshal(last.before, &old); err != nil {
		return err
	}
	before := *it
	it.Status = old.Status
	it.clearProposal()
	if err := CheckHome(ctx, tx, it.Storage, it.Status); err != nil { // der Lagerort kann inzwischen geändert sein
		if !database.IsRefusal(err) {
			return err
		}
		return refuse("An seinem Lagerort darf dieses Werkzeug dann nicht liegen. Bitte zuerst in den Stammdaten einen anderen Lagerort wählen.")
	}
	at := time.Now()
	if at.Before(last.At) {
		at = last.At
	}
	return it.step(ctx, tx, before, event{action: "decline", at: at, by: by, note: note})
}

// SharpenedInput: „geschärft zurück“.
type SharpenedInput struct {
	ItemID, StorageID, PartnerID, Note, By string
	Expect                                 string // letzter Schritt, den die Person gesehen hat (seenLast)
	At                                     time.Time
	External                               bool
	Size, Cost                             *float64
}

// Sharpened bucht die Rückkehr vom Schärfen: ins Lager, Zähler +1, die Standzeit beginnt neu.
func Sharpened(ctx context.Context, tx pgx.Tx, in SharpenedInput) error {
	it, err := lockOne(ctx, tx, in.ItemID)
	if err == nil {
		err = seenLast(ctx, tx, in.ItemID, in.Expect)
	}
	if err != nil {
		return err
	}
	if !it.sharpenable {
		return refuse("Diese Art wird nicht geschärft.")
	}
	switch it.Status {
	case Waiting, Stock, SharpInt, SharpExt:
	default:
		return refuse("In diesem Zustand lässt sich keine Schärfung buchen.")
	}
	at, err := itemTime(ctx, tx, it.id, in.At)
	if err != nil {
		return err
	}
	if in.Size != nil && *in.Size <= 0 {
		return refuseAt("size", "Das Maß muss größer als 0 sein.")
	}
	if in.Cost != nil && *in.Cost < 0 {
		return refuseAt("cost", "Die Kosten dürfen nicht negativ sein.")
	}
	if away(it.Status) { // wo und bei wem, steht im Auftrag
		if _, in.PartnerID, in.External, err = it.orderOf(ctx, tx); err != nil {
			return err
		}
	}
	before := *it
	if in.StorageID != "" && it.Parent == "" { // im Kopf geschärft: Der Satz bleibt, wo er ist
		it.Storage = in.StorageID
	}
	if it.Storage == "" && it.Parent == "" {
		return refuseAt("storage_node_id", "Bitte einen Lagerort wählen.")
	}
	it.Status, it.SharpSince = Stock, &at
	if err := it.newHome(ctx, tx, before); err != nil {
		return err
	}
	it.Sharpenings++
	if in.Size != nil {
		it.LastSize = in.Size
	}
	return it.step(ctx, tx, before, event{action: "sharpened", partner: in.PartnerID, storage: it.Storage, external: in.External,
		size: in.Size, cost: in.Cost, at: at, by: in.By, note: in.Note})
}

// Move: ohne Schärfen ins Lager (to = Stock) oder zu den stumpfen (to = Waiting).
func Move(ctx context.Context, tx pgx.Tx, itemID, expect, to, storageID, note, by string, at time.Time) error {
	it, err := lockOne(ctx, tx, itemID)
	if err == nil {
		err = seenLast(ctx, tx, itemID, expect)
	}
	if err != nil {
		return err
	}
	if it.Parent != "" {
		return refuse(inHead)
	}
	if at, err = itemTime(ctx, tx, it.id, at); err != nil {
		return err
	}
	before := *it
	if storageID != "" {
		it.Storage = storageID
	}
	action := ""
	switch {
	case to == Stock && it.Status == Waiting:
		if it.Storage == "" {
			return refuseAt("storage_node_id", "Bitte einen Lagerort wählen.")
		}
		action = "to_stock"
	case to == Waiting && it.Status == Stock && it.sharpenable:
		action = "to_waiting"
	default:
		return refuse("Dieser Schritt geht im jetzigen Zustand nicht.")
	}
	it.Status = to
	if err := it.newHome(ctx, tx, before); err != nil {
		return err
	}
	return it.step(ctx, tx, before, event{action: action, storage: it.Storage, at: at, by: by, note: note})
}

// UndoInput: den letzten Schritt zurücknehmen.
type UndoInput struct {
	ItemID, EventID, By, Note string
	Admin                     bool // Bereichsadministrator: darf auch eine Ausmusterung zurücknehmen
}

// Undo nimmt den letzten Schritt zurück. Er bleibt mit Grund im Verlauf stehen. An einem Kopf gehört dazu, was dabei mit den Messern
// geschah; die Lagerbuchungen dazu stehen im Ergebnis.
func Undo(ctx context.Context, tx pgx.Tx, in UndoInput) ([]*inventory.StockMovement, error) {
	if in.Note == "" {
		return nil, refuseAt("note", "Bitte einen Grund angeben.")
	}
	// Die Einsatzstelle zuerst sperren (Sperrreihenfolge), danach den Schritt noch einmal lesen.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_places WHERE id = (SELECT u.place_id FROM tooling_events e JOIN tooling_uses u ON u.id = e.use_id
		WHERE e.id = $1::uuid) FOR UPDATE`, in.EventID); err != nil {
		return nil, err
	}
	linked, err := LinkedItems(ctx, tx, in.EventID)
	if err != nil {
		return nil, err
	}
	items, err := lockItems(ctx, tx, append(linked, in.ItemID)...)
	if err != nil {
		return nil, err
	}
	it := items[in.ItemID]
	if it == nil {
		return nil, refuse("Dieses Werkzeug gibt es nicht mehr.")
	}
	last, err := LastStep(ctx, tx, in.ItemID)
	if err != nil {
		return nil, err
	}
	if last.ID == "" {
		return nil, refuse("Es gibt keinen Schritt zum Zurücknehmen.")
	}
	if last.ID != in.EventID {
		return nil, ErrStale
	}
	if last.main != "" && it.build == BuildHead {
		return nil, refuse("Dieser Schritt gehört zum Messersatz im Kopf. Bitte ihn in der Akte des Satzes zurücknehmen.")
	}
	if last.main != "" {
		return nil, refuse("Dieser Schritt gehört zu einem Kopf. Bitte ihn dort zurücknehmen.")
	}
	if !in.Admin {
		gone, err := UndoGone(ctx, tx, last.ID)
		if err != nil {
			return nil, err
		}
		if gone != "" || last.Action == "retire" {
			return nil, refuse("Eine Ausmusterung nimmt nur der Bereichsadministrator zurück.")
		}
	}
	child := "" // Messer ohne eigenen Schritt: der Einsatz loser Messer hängt nur am Einsatz des Kopfs
	if last.Action == "mount" {
		if child, err = childUse(ctx, tx, last.UseID); err != nil {
			return nil, err
		}
	}
	if err := it.undoStep(ctx, tx, last, in); err != nil {
		return nil, err
	}
	nodes, err := UndoTouch(ctx, tx, last.ID)
	if err != nil {
		return nil, err
	}
	if len(nodes) > 0 {
		var parts []string
		for _, n := range nodes {
			parts = append(parts, n.Part)
		}
		if err := inventory.LockStock(ctx, tx, parts); err != nil {
			return nil, err
		}
	}
	moves, err := undoLinked(ctx, tx, items, last, in)
	if err != nil {
		return nil, err
	}
	switch {
	case last.Action == "replace":
		moves, err = undoReplace(ctx, tx, last.ID, in)
	case child != "" && len(linked) == 0:
		err = voidUse(ctx, tx, child, "Einbau zurückgenommen.")
	case last.Action == "unmount" && it.Loose != nil:
		err = reopenUse(ctx, tx, it.Loose.Use, it.Loose.Values, it.Loose.Ended)
	}
	return moves, err
}

// undoStep nimmt den letzten Schritt eines Werkzeugs zurück: Einsatz, Auftrag, Stand und Verlauf.
func (it *item) undoStep(ctx context.Context, tx pgx.Tx, last Step, in UndoInput) (err error) {
	var ended *time.Time // Ende des Einsatzes vor dem Zurücknehmen
	switch last.Action {
	case "mount", "load":
		if last.UseID != "" {
			err = voidUse(ctx, tx, last.UseID, "Einbau zurückgenommen.")
		}
	case "unmount", "unload":
		if last.UseID == "" {
			break
		}
		if err := mayReopen(ctx, tx, last.UseID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT ended_at FROM tooling_uses WHERE id = $1::uuid`, last.UseID).Scan(&ended); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE tooling_uses SET ended_at = NULL, ended_by = NULL, end_note = '', unplanned = false, reason_id = NULL, fault_id = NULL
			WHERE id = $1::uuid`, last.UseID)
		if errors.Is(taken(err), ErrStale) {
			return refuse("An der Einsatzstelle ist inzwischen ein anderes Werkzeug eingebaut. Bitte zuerst dessen Einbau zurücknehmen.")
		}
		if err == nil {
			err = reopenTask(ctx, tx, last.UseID)
		}
	case "sharpen_start", "send":
		err = undoStart(ctx, tx, last.ID)
	case "sharpened", "back_blunt", "retire":
		err = undoEnd(ctx, tx, last.ID)
	case "order_cancel":
		err = refuse("Den Schärfauftrag dazu gibt es nicht mehr. Der Schritt lässt sich nicht mehr zurücknehmen.")
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(last.before, it); err != nil {
		return err
	}
	if err := it.dropGone(ctx, tx); err != nil {
		return err
	}
	ran := last.UseID != "" && (last.Action == "unmount" || last.Action == "unload")
	if ran { // ein Nachtrag seit dem Ausbau ginge sonst ohne Spur verloren
		now, err := useValues(ctx, tx, last.UseID)
		if err != nil {
			return err
		}
		if ended == nil || !untouched(now, it.Ended, *ended) {
			return refuse(valuesChanged)
		}
	}
	if ran { // der Zwischenstand vor dem Ausbau gilt wieder, samt Zeitpunkt und Herkunft
		if err := restoreValues(ctx, tx, last.UseID, it.Values); err != nil {
			return err
		}
	}
	if err := it.save(ctx, tx, in.By); err != nil {
		return err
	}
	if err := RefreshDue(ctx, tx, `u.item_id = $1::uuid`, it.id); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE tooling_events SET undone_at = NOW(), undone_by = NULLIF($2, '')::uuid, undo_note = $3
		WHERE id = $1::uuid OR (cost_for = $1::uuid AND undone_at IS NULL)`, // samt nachgetragenen Kosten
		last.ID, in.By, in.Note)
	return err
}

const valuesChanged = "Die Laufleistung dieses Einsatzes wurde nach dem Ausbau geändert. Bitte dort zuerst wieder die Angabe vom Ausbau eintragen (ohne Angabe oder nur mit Zwischenstand: Feld leeren)."

func voidUse(ctx context.Context, tx pgx.Tx, use, text string) error {
	if _, err := tx.Exec(ctx, `UPDATE tooling_uses SET voided_at = NOW() WHERE id = $1::uuid`, use); err != nil {
		return err
	}
	return closeTask(ctx, tx, use, text)
}

// reopenUse lässt einen beendeten Einsatz mit seiner Laufleistung davor weiterlaufen; left ist der Stand, den der Ausbau hinterließ.
func reopenUse(ctx context.Context, tx pgx.Tx, use string, before, left []savedValue) error {
	if err := mayReopen(ctx, tx, use); err != nil {
		return err
	}
	var ended *time.Time
	if err := tx.QueryRow(ctx, `SELECT ended_at FROM tooling_uses WHERE id = $1::uuid`, use).Scan(&ended); err != nil {
		return err
	}
	now, err := useValues(ctx, tx, use)
	if err != nil {
		return err
	}
	if ended == nil || !untouched(now, left, *ended) {
		return refuse(valuesChanged)
	}
	if _, err := tx.Exec(ctx, `UPDATE tooling_uses SET ended_at = NULL, ended_by = NULL, end_note = '', unplanned = false, reason_id = NULL, fault_id = NULL
		WHERE id = $1::uuid`, use); err != nil {
		if errors.Is(taken(err), ErrStale) {
			return refuse("An der Einsatzstelle ist inzwischen ein anderes Werkzeug eingebaut. Bitte zuerst dessen Einbau zurücknehmen.")
		}
		return err
	}
	if err := restoreValues(ctx, tx, use, before); err != nil {
		return err
	}
	if err := reopenTask(ctx, tx, use); err != nil {
		return err
	}
	return RefreshDue(ctx, tx, `u.id = $1::uuid`, use)
}

// dropGone leert Bezüge, die es seit der Buchung nicht mehr gibt – wie ON DELETE SET NULL am Werkzeug selbst.
func (it *item) dropGone(ctx context.Context, tx pgx.Tx) error {
	return tx.QueryRow(ctx, `SELECT COALESCE((SELECT id::text FROM storage_nodes WHERE id::text = $1), ''), COALESCE((SELECT id::text FROM infrastructure WHERE id::text = $2), ''),
			COALESCE((SELECT id::text FROM tooling_reasons WHERE id::text = $3), ''), COALESCE((SELECT id::text FROM users WHERE id::text = $4), '')`,
		it.Storage, it.LastInfra, it.PropReason, it.PropBy).Scan(&it.Storage, &it.LastInfra, &it.PropReason, &it.PropBy)
}

// mayReopen: Ein beendeter Einsatz läuft nur weiter, wenn seither nichts anderes an der Stelle oder mit dem Werkzeug war
// und es Stelle und Anlage noch gibt. Sonst überschnitten sich zwei Einsätze.
func mayReopen(ctx context.Context, tx pgx.Tx, use string) error {
	var place, infra, here, tool bool
	const later = ` AND x.id <> u.id AND x.voided_at IS NULL AND x.parent_use_id IS NULL AND x.started_at >= u.ended_at AND x.created_at >= u.created_at)`
	if err := tx.QueryRow(ctx, `SELECT p.active, f.active, EXISTS (SELECT 1 FROM tooling_uses x WHERE x.place_id = u.place_id`+later+`,
			EXISTS (SELECT 1 FROM tooling_uses x WHERE x.item_id = u.item_id`+later+`
		FROM tooling_uses u JOIN tooling_places p ON p.id = u.place_id JOIN infrastructure f ON f.id = u.infrastructure_id
		WHERE u.id = $1::uuid FOR UPDATE OF u`, use).Scan(&place, &infra, &here, &tool); err != nil {
		return err
	}
	switch {
	case here:
		return refuse("An der Einsatzstelle war inzwischen ein anderes Werkzeug eingebaut. Bitte zuerst dessen Einbau zurücknehmen.")
	case tool:
		return refuse("Das Werkzeug war inzwischen anderswo eingebaut. Bitte zuerst diesen Einbau zurücknehmen.")
	case !place:
		return refuse("Diese Einsatzstelle ist stillgelegt. Der Ausbau lässt sich nicht mehr zurücknehmen.")
	case !infra:
		return refuse("Die Anlage dieser Einsatzstelle ist stillgelegt. Der Ausbau lässt sich nicht mehr zurücknehmen.")
	}
	return nil
}

// NewItem: ein neues Werkzeug mit seinem Anfangszustand.
type NewItem struct {
	Name, KindID, Engraved, ManufacturerID, Model, SupplierID, Serial, Dims string
	StorageID, DepartmentID, Notes, By                                      string
	PurchasedOn                                                             *time.Time
	Price, MinSize, LastSize                                                *float64
	StartSharpenings                                                        int
	MaxSharpenings                                                          *int
	Build                                                                   string                            // Ausführung; leer = die der Art
	Pieces                                                                  *int                              // Messer im Satz bzw. Plätze im Kopf
	Status                                                                  string                            // Stock (Vorgabe) oder Waiting
	PlaceID                                                                 string                            // schon eingebaut
	Since                                                                   time.Time                         // eingebaut seit
	StartValue                                                              *float64                          // bisherige Laufleistung in der Haupteinheit der Art
	PartID, PartNode                                                        string                            // „Aus dem Lager übernehmen“: Teil und Lagerort
	Moved                                                                   func(...*inventory.StockMovement) // bekommt die Ausbuchung (Meldung nach dem Commit)
}

// Create legt ein Werkzeug an; mit PlaceID ist es schon eingebaut.
func Create(ctx context.Context, tx pgx.Tx, in NewItem) (string, error) {
	if in.Name == "" {
		return "", refuse("Bitte eine Bezeichnung angeben.")
	}
	if in.KindID == "" {
		return "", refuse("Bitte eine Art wählen.")
	}
	if in.StorageID == "" && in.PlaceID == "" {
		return "", refuseAt("storage_node_id", "Bitte einen Lagerort wählen.")
	}
	if in.Status == "" {
		in.Status = Stock
	}
	var sharpenable bool
	var build, tracking string
	err := tx.QueryRow(ctx, `SELECT sharpenable, build, tracking FROM tooling_kinds WHERE id = $1::uuid FOR SHARE`, in.KindID).Scan(&sharpenable, &build, &tracking)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", refuseAt("kind_id", "Diese Art gibt es nicht mehr.")
	}
	if err != nil {
		return "", err
	}
	if in.Build != "" {
		build = in.Build
	}
	if err := checkBuild(build, in.Pieces); err != nil {
		return "", err
	}
	if tracking == TrackQuantity {
		return "", refuseAt("kind_id", "Diese Art wird nur als Menge geführt. Bitte unter „Kleinteile“ buchen oder bei der Art „beides“ einstellen.")
	}
	if in.Status != Stock && (in.Status != Waiting || !sharpenable || in.PlaceID != "") {
		return "", refuse("Dieser Anfangszustand passt nicht zum Werkzeug.")
	}
	if err := CheckHome(ctx, tx, in.StorageID, in.Status); err != nil {
		return "", err
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO tooling_items (name, kind_id, build, engraved_no, manufacturer_id, model_text, supplier_id, purchased_on, price,
			serial_no, dims_text, storage_node_id, department_id, status, start_sharpenings, last_size, max_sharpenings, min_size, notes, created_by, updated_by, part_id, pieces)
		VALUES ($1, $2::uuid, $3, $4, NULLIF($5, '')::uuid, $6, NULLIF($7, '')::uuid, $8, $9, $10, $11, NULLIF($12, '')::uuid, NULLIF($13, '')::uuid,
			$14, $15, $16, $17, $18, $19, NULLIF($20, '')::uuid, NULLIF($20, '')::uuid, NULLIF($21, '')::uuid, $22) RETURNING id::text`,
		in.Name, in.KindID, build, in.Engraved, in.ManufacturerID, in.Model, in.SupplierID, in.PurchasedOn, in.Price, in.Serial, in.Dims,
		in.StorageID, in.DepartmentID, in.Status, in.StartSharpenings, in.LastSize, in.MaxSharpenings, in.MinSize, in.Notes, in.By, in.PartID, in.Pieces).Scan(&id); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tooling_events (item_id, action, happened_at, recorded_by, status_after, storage_node_id)
		VALUES ($1::uuid, 'create', NOW(), NULLIF($2, '')::uuid, $3, NULLIF($4, '')::uuid)`, id, in.By, in.Status, in.StorageID); err != nil {
		return "", err
	}
	if in.StartValue != nil {
		tag, err := tx.Exec(ctx, `INSERT INTO tooling_item_units (item_id, unit_id, start_value)
			SELECT $1::uuid, unit_id, $3 FROM tooling_kind_units WHERE kind_id = $2::uuid AND main`, id, in.KindID, *in.StartValue)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", refuse("Diese Art hat keine Einheit für die Laufleistung. Bitte unter „Arten und Gründe“ eine wählen.")
		}
	}
	if in.PlaceID != "" {
		_, err = Change(ctx, tx, ChangeInput{PlaceID: in.PlaceID, In: id, At: in.Since, By: in.By})
		if errors.Is(err, ErrStale) {
			err = refuse("An dieser Einsatzstelle ist schon ein Werkzeug eingebaut.")
		}
		if err != nil {
			return id, err
		}
	}
	if in.PartID != "" { // zuletzt: Die Ersatzteile stehen am Ende der Sperrreihenfolge
		m, err := takeFromStock(ctx, tx, id, in)
		if err != nil {
			return id, err
		}
		if in.Moved != nil {
			in.Moved(m)
		}
	}
	return id, nil
}

// Delete löscht ein Werkzeug endgültig – nur ohne Einsatz und ohne Schärfung. Anhänge und
// Feldwerte räumt der Aufrufer in derselben Transaktion ab. Kam es aus dem Lager, geht das Stück dorthin zurück (Bewegungen im Ergebnis).
func Delete(ctx context.Context, tx pgx.Tx, id, by string) ([]*inventory.StockMovement, error) {
	it, err := lockOne(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := it.apart(ctx, tx); err != nil {
		return nil, err
	}
	var used bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_uses WHERE item_id = $1::uuid AND voided_at IS NULL)
		OR EXISTS (SELECT 1 FROM tooling_events WHERE item_id = $1::uuid AND action IN ('sharpened', 'load', 'unload', 'knives', 'replace') AND undone_at IS NULL)
		OR EXISTS (SELECT 1 FROM tooling_order_items WHERE item_id = $1::uuid AND result NOT IN ('undone', 'cancelled'))`, id).Scan(&used); err != nil {
		return nil, err
	}
	if used {
		return nil, refuse("Das Werkzeug hatte schon einen Einsatz, eine Schärfung, einen Messertausch oder einen Schärfauftrag. Bitte ausmustern statt löschen.")
	}
	var other bool // Das Stück lag scharf im Lager und muss dort wieder als scharf zählen
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_stock_moves t JOIN stock_movements m ON m.id = t.movement_id
		JOIN tooling_node_roles r ON r.storage_node_id = m.storage_node_id WHERE t.item_id = $1::uuid)`, id).Scan(&other); err != nil {
		return nil, err
	}
	if other {
		return nil, refuse("Der Lagerort, aus dem dieses Werkzeug kam, ist inzwischen kein Lagerort für scharfe Teile mehr. Bitte ausmustern statt löschen.")
	}
	moves, err := reverseMoves(ctx, tx, "item_id", id, "Werkzeug gelöscht", by)
	if err != nil {
		return nil, err
	}
	for _, q := range []string{`DELETE FROM tooling_order_items WHERE item_id = $1::uuid`, `DELETE FROM tooling_events WHERE item_id = $1::uuid`, `DELETE FROM tooling_uses WHERE item_id = $1::uuid`,
		`DELETE FROM tooling_items WHERE id = $1::uuid`} {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return nil, err
		}
	}
	return moves, nil
}
