package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/inventory"
)

// Werkzeugarchiv: Akte (Reiter Übersicht, Stammdaten, Einsätze, Schärfungen, Buchungen, Dokumente, Änderungen), Anlegen,
// Ändern, Löschen und die Schritte an einem Werkzeug. tooling.go beschreibt das Ganze.

// toolingUseRow: ein Einsatz.
type toolingUseRow struct {
	ID, ItemID, Item, ItemName, PlaceID, Place, InfraID, Infra string
	PartID                                                     string // Kleinteile als Menge: statt ItemID, Item = Stückzahl und Teilenummer
	Start, End, By, EndBy, Note, Reason, FaultID, Fault        string
	Unplanned, Open                                            bool
	Hidden                                                     bool // an einer Anlage, die die Person nicht sieht: ohne Zeiten, Personen und Werte
	Days                                                       int
	StartedAt                                                  time.Time
	EndedAt                                                    *time.Time
	Values                                                     []toolingUseValue // Laufleistung je Einheit
	Child                                                      bool              // Messer im Kopf: läuft mit dessen Einsatz
	NoNote                                                     bool              // Laufleistung nicht nachtragen (toolingInsideMay)
	foreign                                                    bool              // Kleinteile einer anderen Abteilung: ohne Name, Bemerkung und Werte
}

func (u toolingUseRow) ItemURL() string   { return toolingItemURL(u.ItemID, u.PartID) }
func (u toolingUseRow) ItemLabel() string { return joinSub(u.Item, u.ItemName) }

// toolingEventRow: ein Schritt des Verlaufs.
type toolingEventRow struct {
	ID, Action, Label, At, By, Recorded, Reason, Partner, Storage, Note, Place string
	Size, Cost                                                                 string
	External, Hidden                                                           bool   // Hidden wie toolingUseRow
	Undone, UndoneBy, UndoNote                                                 string // zurückgenommen
	InfraID                                                                    string // Anlage des Einsatzes
	Ordered                                                                    bool   // Ergebnis eines Auftrags
	CostSeen, CostBy, CostAt                                                   string // letzter Nachtrag der Kosten
	OldCost, ForLabel, ForAt                                                   string // Schritt „cost“: vorher, und zu welchem Ergebnis
	cost                                                                       float64
	Main                                                                       bool   // gehört zu einem Schritt am Kopf
	Head                                                                       string // Nummer dieses Kopfs (nur sichtbare)
	Qty                                                                        string // ersetzte Messer
	Knives                                                                     string // Schritt am Kopf: was mit den Messern geschah
}

var toolingActionLabels = map[string]string{
	"create": "Angelegt", "mount": "Eingebaut", "unmount": "Ausgebaut", "to_stock": "Ohne Schärfen ins Lager", "to_waiting": "Zum Schärfen gelegt",
	"sharpen_start": "Zum Schärfen gegeben", "send": "Versendet", "sharpened": "Geschärft zurück", "back_blunt": "Ungeschärft zurück",
	"propose": "Ausmustern vorgeschlagen", "decline": "Vorschlag abgelehnt", "retire": "Ausgemustert", "order_cancel": "Schärfauftrag gelöscht",
	"cost": "Kosten nachgetragen", "load": "In den Kopf eingesetzt", "unload": "Aus dem Kopf genommen", "knives": "Messer getauscht", "knives_sharp": "Messer als scharf gemeldet", "replace": "Messer ersetzt",
}

type toolingRights struct{ Edit, Change, Sharpen, Retire, Admin, Knives bool } // Knives: Messer im Kopf scharf melden (toolingSharpMay)

type toolingDetailData struct {
	BaseData
	T                       toolingItem
	New                     bool
	Tab, Action, Msg, Err   string
	Can                     toolingRights
	F                       url.Values // Werte des Formulars (Stammdaten, Anlegen)
	Uses                    []toolingUseRow
	Events, Sharp           []toolingEventRow
	Last                    toolingEventRow // letzter Schritt; ID "" = keiner
	CanUndo                 bool
	LastGone                bool // mit dem letzten Schritt wurden Messer ausgemustert: zurück nur der Bereichsadministrator
	Kinds, Depts            []partnerOption
	Storages, RetireReasons []partnerOption
	Places                  []toolingPlaceRow // freie Einsatzstellen (nur beim Anlegen)
	Now, Once               string
	Planned, Unplanned      int
	SharpCost               string // Summe der Schärfkosten
	CanAddKind              bool
	CanAddStorage           bool // „+“ am Lagerort: Lagerorte überall anlegen
	CanAddReason            bool
	Units                   []toolingUnitView // Laufleistung je Einheit
	Due                     toolingDue
	Note                    *toolingUseRow // Einsatz, dessen Laufleistung eingetragen wird (einsatz=)
	NoteUnits               []toolingUnitView
	NoteStamp               string // Stand dieses Einsatzes (tooling.UseStamp)
	Bookings                []toolingBooking
	Order                   *toolingBooking // offener Schärfauftrag oder offene Sendung
	Time, TimeShare         string          // Reiter „Buchungen“: Zeit der Aufträge, Anteil dieses Werkzeugs
	SeeCost                 bool
	Take                    *toolingTake     // Neues Werkzeug „aus dem Lager“
	OriginURL, Origin       string           // Ersatzteil, aus dem das Werkzeug entstand
	Costs                   *toolingCostForm // Kosten nachtragen; nil = nichts da oder kein Recht
	Builds                  []partnerOption
	Knives                  *toolingKnivesForm // geöffneter Messertausch oder „Messer ersetzen“
	KnifeUses               []toolingUseRow    // Kopf: Einsätze seiner Messer
	KnifeCount              string             // Zahl der Messertausche
}

// toolingKindEverywhere: Arten und Gründe gelten für alle Abteilungen – ändern darf sie nur, wer tooling.edit überall hat.
func (h *Handler) toolingKindEverywhere(r *http.Request) bool {
	if !h.toolingMay(r, permToolingEdit) {
		return false
	}
	all, _ := h.scopeHome(r, permToolingEdit)
	return all
}

func (h *Handler) toolingUses(ctx context.Context, places toolingPlaces, cond string, limit int, args ...any) ([]toolingUseRow, error) {
	return h.toolingUsesBy(ctx, places, `u.started_at DESC, u.id DESC`, cond, limit, args...)
}

func (h *Handler) toolingUsesBy(ctx context.Context, places toolingPlaces, order, cond string, limit int, args ...any) ([]toolingUseRow, error) {
	rows, err := h.db.Query(ctx, `SELECT u.id::text, COALESCE(u.item_id::text, ''), COALESCE(i.number, ''), COALESCE(i.name, ''), p.id::text, p.name,
			u.infrastructure_id::text, u.started_at, u.ended_at, COALESCE(TRIM(su.first_name || ' ' || su.last_name), ''),
			COALESCE(TRIM(eu.first_name || ' ' || eu.last_name), ''), u.start_note, u.end_note, COALESCE(r.name, ''), u.unplanned,
			COALESCE(u.fault_id::text, ''), COALESCE(f.title, ''), COALESCE(u.part_id::text, ''), COALESCE(u.qty, 0)::float8, COALESCE(sp.unit, ''), COALESCE(sp.part_number, ''), COALESCE(sp.name, ''), u.parent_use_id IS NOT NULL
		FROM tooling_uses u JOIN tooling_places p ON p.id = u.place_id
		LEFT JOIN tooling_items i ON i.id = u.item_id LEFT JOIN spare_parts sp ON sp.id = u.part_id
		LEFT JOIN users su ON su.id = u.started_by LEFT JOIN users eu ON eu.id = u.ended_by
		LEFT JOIN tooling_reasons r ON r.id = u.reason_id LEFT JOIN faults f ON f.id = u.fault_id
		WHERE u.voided_at IS NULL AND `+cond+` ORDER BY `+order+` LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingUseRow
	for rows.Next() {
		var u toolingUseRow
		var startNote, endNote, unit, number, part string
		var qty float64
		if err := rows.Scan(&u.ID, &u.ItemID, &u.Item, &u.ItemName, &u.PlaceID, &u.Place, &u.InfraID, &u.StartedAt, &u.EndedAt, &u.By, &u.EndBy,
			&startNote, &endNote, &u.Reason, &u.Unplanned, &u.FaultID, &u.Fault, &u.PartID, &qty, &unit, &number, &part, &u.Child); err != nil {
			return nil, err
		}
		u.Start, u.End, u.Open, u.Note = toolingAt(&u.StartedAt), toolingAt(u.EndedAt), u.EndedAt == nil, joinSub(startNote, endNote)
		if u.PartID != "" {
			if u.Item, u.ItemName = toolingQty(qty, unit)+" "+number, part; !places.parts[u.PartID] {
				u.PartID, u.Item, u.ItemName, u.Note, u.foreign = "", "", tr(places.lang, toolingPartForeign), "", true
			}
		}
		end := time.Now()
		if u.EndedAt != nil {
			end = *u.EndedAt
		}
		u.Days = max(0, int(end.Sub(u.StartedAt).Hours()/24))
		if u.Infra = places.infraName(u.InfraID); !places.sees(u.InfraID) {
			u = toolingUseRow{ID: u.ID, ItemID: u.ItemID, PartID: u.PartID, Item: u.Item, ItemName: u.ItemName, foreign: u.foreign, InfraID: u.InfraID, Infra: u.Infra, Unplanned: u.Unplanned, Open: u.Open, Child: u.Child, Hidden: true}
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, h.toolingUseValues(ctx, places.lang, out)
}

func (h *Handler) toolingEvents(ctx context.Context, places toolingPlaces, id string) ([]toolingEventRow, error) {
	rows, err := h.db.Query(ctx, `SELECT e.id::text, e.action, e.happened_at, e.recorded_at, COALESCE(TRIM(b.first_name || ' ' || b.last_name), ''),
			COALESCE(r.name, ''), COALESCE(bp.name, ''), COALESCE(e.storage_node_id::text, ''), e.external, e.size::float8, e.cost::float8, e.note,
			COALESCE(p.name, ''), COALESCE(u.infrastructure_id::text, ''), e.undone_at, COALESCE(TRIM(ub.first_name || ' ' || ub.last_name), ''), e.undo_note,
			COALESCE(e.cost_for::text, ''), (e.before->>'cost')::float8, EXISTS (SELECT 1 FROM tooling_order_items x WHERE x.end_event_id = e.id),
			e.main_event_id IS NOT NULL, CASE WHEN `+toolingVisibleSQL("hd", 2)+` THEN COALESCE(hd.number, '') ELSE '' END, COALESCE(e.qty::text, '')
		FROM tooling_events e LEFT JOIN users b ON b.id = e.recorded_by LEFT JOIN users ub ON ub.id = e.undone_by
		LEFT JOIN tooling_reasons r ON r.id = e.reason_id LEFT JOIN business_partners bp ON bp.id = e.partner_id
		LEFT JOIN tooling_uses u ON u.id = e.use_id LEFT JOIN tooling_places p ON p.id = u.place_id
		LEFT JOIN tooling_items hd ON hd.id = e.other_id
		WHERE e.item_id = $1::uuid ORDER BY e.seq DESC`, id, places.sight.Arg())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingEventRow
	costs := map[string]toolingEventRow{} // letzter Nachtrag je Ergebnis; der Verlauf steht rückwärts
	var results []string                  // zu out: das Ergebnis eines Nachtrags
	for rows.Next() {
		var e toolingEventRow
		var at, rec time.Time
		var undone *time.Time
		var size, cost, old *float64
		var node, place, infra, result string
		if err := rows.Scan(&e.ID, &e.Action, &at, &rec, &e.By, &e.Reason, &e.Partner, &node, &e.External, &size, &cost, &e.Note,
			&place, &infra, &undone, &e.UndoneBy, &e.UndoNote, &result, &old, &e.Ordered, &e.Main, &e.Head, &e.Qty); err != nil {
			return nil, err
		}
		e.Label, e.At, e.Size, e.Undone = toolingActionLabels[e.Action], toolingAt(&at), toolingNum(size), toolingAt(undone)
		if rec.Sub(at) > time.Hour {
			e.Recorded = toolingAt(&rec)
		}
		if e.InfraID = infra; cost != nil {
			e.cost, e.Cost = *cost, toolingMoney(*cost)
		}
		if infra != "" {
			e.Place = places.infraName(infra)
			if places.sees(infra) {
				e.Place = joinSub(e.Place, place)
			} else { // wann, wer und warum bleibt bei der anderen Abteilung
				e.At, e.By, e.Recorded, e.Reason, e.Note, e.UndoneBy, e.UndoNote = "", "", "", "", "", "", ""
				if e.Hidden = true; e.Undone != "" {
					e.Undone = "–"
				}
			}
		}
		e.Storage = stockNodePath(places.lang, node, places.storagePath, places.storageHidden)
		if result != "" {
			if old != nil {
				e.OldCost = toolingMoney(*old)
			}
			if costs[result].ID == "" {
				costs[result] = e
			}
		} else if c := costs[e.ID]; c.ID != "" {
			e.CostSeen, e.CostBy, e.CostAt = c.ID, c.By, c.At
		}
		out, results = append(out, e), append(results, result)
	}
	toolingCostTargets(out, results)
	return out, rows.Err()
}

// toolingCostTargets: Zu welchem Ergebnis gehört ein Kostennachtrag? results[i] = Kennung des Ergebnisses oder leer.
func toolingCostTargets(out []toolingEventRow, results []string) {
	at := make(map[string]int, len(out))
	for i := range out {
		at[out[i].ID] = i
	}
	for i, id := range results {
		if j, ok := at[id]; ok && id != "" {
			out[i].ForLabel, out[i].ForAt = out[j].Label, out[j].At
		}
	}
}

func (h *Handler) toolingFormOptions(r *http.Request, d *toolingDetailData, places toolingPlaces) {
	ctx := r.Context()
	d.Kinds = h.simpleOptions(ctx, `SELECT id::text, name FROM tooling_kinds WHERE (active AND tracking <> 'quantity') OR (id::text = $1 AND (tracking <> 'quantity' OR id::text = $2)) ORDER BY sort, lower(name)`, d.F.Get("kind_id"), d.T.KindID)
	d.Depts = h.simpleOptions(ctx, `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`)
	d.Storages, d.Builds = h.toolingHomeStorages(ctx, places.storages, d.T.Status, d.T.StorageID), toolingBuilds
	d.CanAddKind, d.CanAddStorage = h.toolingKindEverywhere(r), h.stockPermAll(r, "inventory.create")
	for _, k := range []string{"manufacturer", "supplier"} { // Namen der Auswahl für die Anzeige
		if id := d.F.Get(k + "_id"); id != "" && d.F.Get(k+"_label") == "" {
			var name string
			if h.db.QueryRow(ctx, `SELECT name FROM business_partners WHERE id::text = $1`, id).Scan(&name) == nil {
				d.F.Set(k+"_label", name)
			}
		}
	}
}

// toolingFormValues: die gespeicherten Stammdaten als Formularwerte.
func toolingFormValues(t toolingItem) url.Values {
	v := url.Values{}
	for k, s := range map[string]string{"name": t.Name, "kind_id": t.KindID, "engraved_no": t.Engraved, "manufacturer_id": t.ManufacturerID,
		"manufacturer_label": t.Manufacturer, "supplier_id": t.SupplierID, "supplier_label": t.Supplier,
		"model_text": t.Model, "serial_no": t.Serial, "dims_text": t.Dims, "storage_node_id": t.StorageID, "department_id": t.DepartmentID,
		"notes": t.Notes, "price": toolingNum(t.Price), "min_size": toolingNum(t.MinOwn), "last_size": toolingNum(t.LastSize),
		"start_sharpenings": strconv.Itoa(t.StartSharpenings), "stand": t.UpdatedAt.UTC().Format(time.RFC3339Nano)} {
		v.Set(k, s)
	}
	if t.PurchasedOn != nil {
		v.Set("purchased_on", t.PurchasedOn.Format("2006-01-02"))
	}
	if t.MaxOwn != nil {
		v.Set("max_sharpenings", strconv.Itoa(*t.MaxOwn))
	}
	v.Set("build", t.Build)
	v.Set("pieces", t.PiecesText())
	return v
}

// ToolingPage: GET /werkzeuge/{id}.
func (h *Handler) ToolingPage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	h.toolingRender(w, r, id, nil, nil, http.StatusOK)
}

// toolingRender zeigt die Akte; form und bad nach einem Fehler beim Speichern der Stammdaten.
func (h *Handler) toolingRender(w http.ResponseWriter, r *http.Request, id string, form url.Values, bad error, status int) {
	ctx, q := r.Context(), r.URL.Query()
	lang := h.requestLang(r)
	t, err := h.loadTooling(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, tr(lang, "Dieses Werkzeug gibt es nicht mehr."), http.StatusNotFound)
		return
	}
	if err == nil && !h.toolingCan(r, permToolingView, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	var all []toolingItem
	var places toolingPlaces
	if err == nil {
		all, places, err = h.toolingSome(r)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeug laden")
		http.Error(w, tr(lang, "Das Werkzeug konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	places.fill(&t)
	one := []toolingItem{t}
	if err := h.toolingContents(ctx, places, one); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("messer im kopf laden")
		http.Error(w, tr(lang, "Das Werkzeug konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	t = one[0]
	d := toolingDetailData{BaseData: h.baseData(r, "tooling", t.Number+" · "+t.Name, tr(lang, "Werkzeuge")), T: t, Tab: q.Get("tab"), Action: q.Get("aktion"),
		Msg: q.Get("msg"), Err: q.Get("fehler"), Now: toolingNow(), Once: newBookOnce()}
	if d.Err != "" && toolingFieldRe.MatchString(q.Get("feld")) {
		d.ErrField = q.Get("feld")
	}
	d.Can = toolingRights{Edit: h.toolingCan(r, permToolingEdit, id), Change: h.toolingCan(r, permToolingChange, id),
		Sharpen: h.toolingCan(r, permToolingSharpen, id), Retire: h.toolingCan(r, permToolingRetire, id), Admin: h.toolingCan(r, permToolingAdmin, id)}
	if form != nil {
		d.Tab, d.Err, d.ErrField = "master", toolingErr(lang, bad), errField(bad)
	} else if bad != nil { // Kosten nachtragen
		d.Tab, d.Err, d.ErrField = "sharpen", toolingErr(lang, bad), errField(bad)
	}
	switch d.Tab {
	case "uses", "sharpen", "bookings", "docs", "history":
	case "master":
		if !d.Can.Edit {
			d.Tab = "overview"
		}
	default:
		d.Tab = "overview"
	}
	if d.F = form; d.F == nil {
		d.F = toolingFormValues(t)
	}
	if d.Events, err = h.toolingEvents(ctx, places, id); err == nil {
		d.Uses, err = h.toolingUses(ctx, places, `u.item_id = $1::uuid`, 1000, id)
	}
	if err == nil {
		err = h.toolingHeadLoad(r, &d, places, all)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("verlauf laden")
		d.Err = tr(lang, "Der Verlauf konnte gerade nicht geladen werden.")
	}
	if d.Bookings, err = h.toolingBookings(r, places, id); err == nil {
		var costs map[string]bool
		costs, err = h.toolingCostIDs(r, []string{id})
		d.SeeCost = costs[id]
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("buchungen laden")
		d.Err = tr(lang, "Die Aufträge konnten gerade nicht geladen werden.")
	}
	minutes := 0
	for i, b := range d.Bookings {
		if minutes += b.Minutes; b.Item.Open() && !b.Cancelled {
			d.Order = &d.Bookings[i]
		}
	}
	d.Time, d.TimeShare = minutesOrNone(minutes), toolingShareSum(d.Bookings)
	if d.Units, d.Due, err = h.toolingItemUnits(ctx, lang, t); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("laufleistung laden")
		d.Err = tr(lang, "Die Laufleistung konnte gerade nicht geladen werden.")
	}
	if form == nil {
		for _, u := range d.Units {
			d.F.Set("every_"+u.UnitID, u.Own)
			d.F.Set("start_"+u.UnitID, u.Start)
		}
		d.F.Set("every_days", toolingInt(t.DaysOwn))
	}
	for i := range d.Uses {
		u := &d.Uses[i]
		if d.Tab == "uses" && !u.Hidden && d.Can.Change && u.ID == q.Get("einsatz") && h.toolingAtInfra(r, permToolingChange, u.InfraID) {
			d.Note = u
			if d.NoteStamp, err = tooling.UseStamp(ctx, h.db, u.ID); err == nil {
				d.NoteUnits, err = h.toolingNoteUnits(ctx, lang, u.ID, u.Open)
			}
			if err != nil {
				componentLog("werkzeuge").Error().Err(err).Msg("laufleistung laden")
				d.Err = tr(lang, "Die Laufleistung konnte gerade nicht geladen werden.")
			}
		}
		if u.FaultID != "" && !h.canViewRec(r, "fault", u.FaultID) {
			u.FaultID, u.Fault = "", ""
		}
		if !u.Open && !u.Child { // Messer gehen mit ihrem Kopf; ihre Wechsel stehen als Messertausch
			if u.Unplanned {
				d.Unplanned++
			} else {
				d.Planned++
			}
		}
	}
	d.Sharp = toolingSharpEvents(d.Events)
	if d.SeeCost && (d.Can.Sharpen || d.Can.Edit) {
		d.Costs = toolingCostFormFor(r, t.URL()+"/kosten", false, toolingItemCostRows(id, toolingResultEvents(d.Events)))
	}
	if !d.SeeCost { // Beträge und Nachträge sieht nur, wer Kosten sehen darf
		d.Events = slices.DeleteFunc(d.Events, func(e toolingEventRow) bool { return e.Action == "cost" })
		for _, list := range [][]toolingEventRow{d.Events, d.Sharp} {
			for i := range list {
				e := &list[i]
				e.Cost, e.cost, e.CostBy, e.CostAt = "", 0, "", ""
			}
		}
	}
	for _, e := range d.Events {
		if e.Undone == "" && e.Action != "create" && e.Action != "cost" && d.Last.ID == "" {
			d.Last = e
			d.CanUndo = !e.Main && toolingMayUndo(d.Can, e.Action) && (e.InfraID == "" || h.toolingAtInfra(r, permToolingChange, e.InfraID))
			if e.Action == "knives_sharp" {
				d.CanUndo = d.CanUndo && d.Can.Knives
			}
			if e.Action == "replace" && d.CanUndo && d.T.Parent != "" { // der Kopf geht mit zurück
				d.CanUndo = h.toolingCan(r, permToolingChange, d.T.Parent)
			}
			if e.Action == "knives" {
				part, err := tooling.UndoGone(ctx, h.db, e.ID)
				if err != nil {
					componentLog("werkzeuge").Error().Err(err).Msg("ausgemusterte messer lesen")
				}
				if d.LastGone = part != "" || err != nil; d.LastGone {
					d.CanUndo = d.CanUndo && err == nil && d.Can.Admin && h.toolingPartCan(r, permToolingAdmin, part)
				}
				if d.CanUndo { // wie toolingUndoAllowed: auch an den Messern
					sets, err := tooling.LinkedItems(ctx, h.db, e.ID)
					if err != nil {
						componentLog("werkzeuge").Error().Err(err).Msg("messer des schritts lesen")
					}
					d.CanUndo = err == nil
					for _, set := range sets {
						d.CanUndo = d.CanUndo && h.toolingCan(r, permToolingChange, set)
					}
				}
			}
		}
	}
	cost := 0.0
	for _, e := range d.Sharp {
		if cost += e.cost; e.Cost != "" {
			d.SharpCost = toolingMoney(cost)
		}
	}
	if d.Tab == "master" {
		h.toolingFormOptions(r, &d, places)
	}
	if d.Tab == "overview" {
		to := tooling.Stock
		if d.Action == "stumpf" || d.Action == "messer" { // beim Messertausch entscheidet erst das Ziel; die Buchung prüft es
			to = tooling.Waiting
		}
		d.Storages = h.toolingHomeStorages(ctx, places.storages, to, "")
		d.RetireReasons = toolingReasonOptions(h, ctx, "retire")
		d.CanAddReason = h.toolingKindEverywhere(r)
		var part, label string
		if err := h.db.QueryRow(ctx, `SELECT s.id::text, s.part_number || ' · ' || s.name FROM tooling_items i JOIN spare_parts s ON s.id = i.part_id WHERE i.id = $1::uuid`, id).Scan(&part, &label); err == nil && h.canSeePart(r, part) {
			d.OriginURL, d.Origin = "/inventory/"+part, label
		}
	}
	h.attachToolingDetail(r, &d, all, places)
	w.Header().Set("Cache-Control", "no-store")
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "tooling_detail", d)
}

// toolingMayUndo: Wer den Schritt buchen darf, darf ihn auch zurücknehmen; eine Ausmusterung nur der Bereichsadministrator.
func toolingMayUndo(can toolingRights, action string) bool {
	switch action {
	case "mount", "unmount", "propose", "knives", "replace":
		return can.Change
	case "sharpened", "to_stock", "to_waiting", "sharpen_start", "send", "back_blunt", "knives_sharp":
		return can.Sharpen
	case "decline":
		return can.Retire
	case "retire":
		return can.Admin
	}
	return false
}

// toolingTabs: die Reiter der Akte (tooling_detail.gohtml).
var toolingTabs = []workTab{{"overview", "Übersicht", "ti-info-circle"}, {"master", "Stammdaten", "ti-edit"}, {"uses", "Einsätze", "ti-replace"},
	{"sharpen", "Schärfungen", "ti-diamond"}, {"bookings", "Buchungen", "ti-clock"}, {"docs", "Dokumente", "ti-files"}, {"history", "Änderungen", "ti-history"}}

func (h *Handler) attachToolingDetail(r *http.Request, d *toolingDetailData, all []toolingItem, places toolingPlaces) {
	b := &d.BaseData
	if !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	label := h.workPermLabels(r)
	band, _ := h.toolingBand(r, b)
	band.Items = band.Items[1:3] // Neues Werkzeug, Mehrere anlegen
	f := &areaFrame{Key: "tooling"}
	f.Acts.Std = defaultStd(b, tplDetail)
	f.Acts.Std.Item[stdNew] = stdItem{Absent: true}
	if d.New {
		f.Acts.Std.Item[stdSave] = stdItem{Absent: true}
	} else {
		f.Acts.Std.Item[stdCancel] = stdItem{Idle: l("Keine Änderung zu verwerfen.")}
	}
	if !d.New {
		u, st := d.T.URL(), d.T.Status
		act := func(key, text, icon, href, perm string, may, state bool, why string) ribbonItem {
			a := areaAct(b.Lang, may, label(perm))
			if may && !state {
				a = workAct{Why: l(why)}
			}
			return areaGate(b.Lang, ribbonItem{Key: key, Label: l(text), Icon: icon, Href: href}, a)
		}
		apart, stuck := d.T.Parent == "" && d.T.Inside == nil, toolingKnivesInWhy // allein: nicht im Kopf, nichts darin
		if d.T.Parent != "" {
			stuck = toolingInHeadWhy
		}
		why := func(s string) string {
			if !apart {
				return stuck
			}
			return s
		}
		swapWhy := "Einbauen lässt sich nur ein Werkzeug, das scharf im Lager liegt."
		if d.T.Parent != "" {
			swapWhy = toolingInHeadWhy
		} else if d.T.KnivesOpen {
			swapWhy = toolingKnivesOpenWhy
		}
		change := act("tl-swap", "Wechseln", "ti-replace", toolingChangeURL+"?rein="+d.T.ID, permToolingChange, d.Can.Change,
			st == tooling.Stock && d.T.Parent == "" && !d.T.KnivesOpen, swapWhy)
		if st == tooling.InUse {
			change = act("tl-swap", "Wechseln", "ti-replace", toolingChangeURL+"?stelle="+d.T.PlaceID, permToolingChange, d.Can.Change,
				d.T.PlaceID != "", "Die Einsatzstelle gehört zu einer anderen Abteilung.")
		}
		out := st == tooling.Stock || st == tooling.Waiting || st == tooling.Proposed
		items := []ribbonItem{change}
		if here := st == tooling.InUse || st == tooling.Stock || st == tooling.Waiting; d.T.IsHead() {
			items = append(items, act("tl-knives", "Messer tauschen", "ti-slice", u+"?aktion=messer#aktion", permToolingChange, d.Can.Change, here, "Dieser Schritt geht im jetzigen Zustand nicht."))
			if d.T.Inside != nil {
				items = append(items, act("tl-sharp", "Messer scharf melden", "ti-checks", u+"?aktion=scharf#aktion", permToolingSharpen, d.Can.Knives, d.T.KnivesOpen,
					"Die Messer in diesem Kopf sind schon als scharf gemeldet."))
			}
		} else if d.T.IsSet() {
			items = append(items, act("tl-replace", "Messer ersetzen", "ti-slice", u+"?aktion=ersetzen#aktion", permToolingChange, d.Can.Change, here, "Dieser Schritt geht im jetzigen Zustand nicht."))
		}
		away := st == tooling.SharpInt || st == tooling.SharpExt
		if away {
			href := toolingSharpenURL
			if d.Order != nil {
				href = d.Order.URL()
			}
			items = append(items, act("tl-result", "Ergebnis buchen", "ti-diamond", href, permToolingSharpen, d.Can.Sharpen, true, ""))
		} else {
			items = append(items, act("tl-back", "Geschärft zurück", "ti-diamond", u+"?aktion=geschaerft#aktion", permToolingSharpen, d.Can.Sharpen,
				d.T.Sharpenable && (st == tooling.Waiting || st == tooling.Stock), "In diesem Zustand lässt sich keine Schärfung buchen."))
		}
		if d.T.Sharpenable && apart && (st == tooling.Waiting || st == tooling.Stock) {
			pick := "&ids=" + d.T.ID
			items = append(items, act("tl-order", "Schärfauftrag", "ti-clipboard-plus", toolingSharpenURL+"?aktion=auftrag"+pick, permToolingSharpen, d.Can.Sharpen, true, ""),
				act("tl-send", "Versenden", "ti-truck-delivery", toolingSharpenURL+"?aktion=versand"+pick, permToolingSharpen, d.Can.Sharpen, true, ""))
		}
		if st == tooling.Waiting {
			items = append(items, act("tl-stock", "Ins Lager", "ti-building-warehouse", u+"?aktion=lager#aktion", permToolingSharpen, d.Can.Sharpen, d.T.Parent == "", toolingInHeadWhy))
		} else if d.T.Sharpenable && !away {
			items = append(items, act("tl-blunt", "Zum Schärfen", "ti-hourglass", u+"?aktion=stumpf#aktion", permToolingSharpen, d.Can.Sharpen,
				st == tooling.Stock && d.T.Parent == "", "Dieser Schritt geht im jetzigen Zustand nicht."))
		}
		mounted := "Ein eingebautes Werkzeug wird beim Werkzeugwechsel ausgemustert."
		if away {
			mounted = "Beim Schärfen wird ein Werkzeug über das Ergebnis des Auftrags ausgemustert."
		}
		if d.Can.Retire || !d.Can.Change {
			items = append(items, act("tl-retire", "Ausmustern", "ti-archive", u+"?aktion=ausmustern#aktion", permToolingRetire, d.Can.Retire, out && apart, why(mounted)))
		} else {
			items = append(items, act("tl-propose", "Ausmustern vorschlagen", "ti-archive", u+"?aktion=vorschlag#aktion", permToolingChange, true,
				out && apart && st != tooling.Proposed, why(mounted)))
		}
		undoPerm := permToolingChange
		switch d.Last.Action {
		case "sharpened", "to_stock", "to_waiting", "sharpen_start", "send", "back_blunt", "knives_sharp":
			undoPerm = permToolingSharpen
		case "decline":
			undoPerm = permToolingRetire
		case "retire":
			undoPerm = permToolingAdmin
		}
		if d.LastGone {
			undoPerm = permToolingAdmin
		}
		undoWhy := "Es gibt keinen Schritt zum Zurücknehmen."
		if d.Last.Main {
			undoWhy = "Dieser Schritt gehört zu einem Kopf. Bitte ihn dort zurücknehmen."
			if d.T.IsHead() {
				undoWhy = toolingUndoAtSet
			}
		}
		if d.Last.Action == "order_cancel" {
			undoWhy = "Der Schärfauftrag wurde gelöscht. Das lässt sich nicht zurücknehmen."
		}
		items = append(items, act("tl-undo", "Zurücknehmen", "ti-arrow-back-up", u+"?aktion=zurueck#aktion", undoPerm, d.CanUndo || d.Last.ID == "" || d.Last.Action == "order_cancel" || d.Last.Main,
			d.Last.ID != "" && d.Last.Action != "order_cancel" && !d.Last.Main, undoWhy))
		items = append(items, ribbonItem{Key: "tl-label", Label: l("Etikett"), Icon: "ti-qrcode", Href: toolingLabelsURL + "?werkzeug=" + d.T.ID, Blank: true})
		f.Acts.Band = append(f.Acts.Band, ribbonGroup{Label: l("Werkzeug"), Items: items})
		f.Acts.Start = []ribbonItem{change}
		var tabs []ribbonItem
		for _, t := range toolingTabs {
			it := ribbonItem{Key: "rtab-" + t.Key, Label: l(t.Label), Icon: t.Icon, Href: u + "?tab=" + t.Key}
			if t.Key == "master" {
				it = areaGate(b.Lang, it, areaAct(b.Lang, d.Can.Edit, label(permToolingEdit)))
			}
			tabs = append(tabs, it)
		}
		f.Acts.Band = append(f.Acts.Band, ribbonGroup{Label: l("Reiter"), Items: tabs})
	}
	f.Acts.Band = append(f.Acts.Band, band)
	if areaTreeWanted(r, b) {
		f.Tree = toolingTreeView(toolingFrameIn{all: all, places: places, sel: d.T.ID}, b.Lang, "detail")
	}
	attachAreaFrame(b, f)
}

// ── Anlegen und Ändern ──

// toolingMaster liest die gemeinsamen Stammdaten (Anlegen, Reihe, Ändern).
func toolingMaster(v url.Values) (tooling.NewItem, error) {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	n := tooling.NewItem{Name: get("name"), KindID: get("kind_id"), Engraved: get("engraved_no"), ManufacturerID: get("manufacturer_id"),
		Model: get("model_text"), SupplierID: get("supplier_id"), Serial: get("serial_no"), Dims: get("dims_text"), StorageID: get("storage_node_id"),
		DepartmentID: get("department_id"), Notes: get("notes"), Build: get("build")}
	switch {
	case n.Name == "":
		return n, inField("name", errors.New("Bitte eine Bezeichnung angeben."))
	case n.KindID == "":
		return n, inField("kind_id", errors.New("Bitte eine Art wählen."))
	}
	for _, x := range []struct {
		field, s string
		max      int
	}{{"name", n.Name, 200}, {"engraved_no", n.Engraved, 60}, {"model_text", n.Model, 120}, {"serial_no", n.Serial, 120}, {"dims_text", n.Dims, 200}, {"notes", n.Notes, 4000}} {
		if len([]rune(x.s)) > x.max {
			return n, inField(x.field, errors.New("Ein Text ist zu lang."))
		}
	}
	for _, id := range []string{n.KindID, n.ManufacturerID, n.SupplierID, n.StorageID, n.DepartmentID} {
		if id != "" && !bareUUIDRe.MatchString(id) {
			return n, errors.New("Ungültige Auswahl.")
		}
	}
	if n.Build != "" && toolingBuildLabel(n.Build) == "" {
		return n, inField("build", errors.New("Ungültige Auswahl."))
	}
	var err error
	if n.Pieces, err = toolingPieces(get("pieces")); err != nil {
		return n, err
	}
	if n.PurchasedOn, err = parseISODate(get("purchased_on")); err != nil {
		return n, inField("purchased_on", errors.New("Das Kaufdatum ist ungültig."))
	}
	if n.Price, err = toolingEuro(get("price"), "Preis"); err != nil {
		return n, inField("price", err)
	}
	if n.MinSize, err = toolingPosNum(get("min_size"), "Kleinstes Maß"); err != nil {
		return n, inField("min_size", err)
	}
	if n.LastSize, err = toolingPosNum(get("last_size"), "Jetziges Maß"); err != nil {
		return n, inField("last_size", err)
	}
	for _, p := range []**float64{&n.MinSize, &n.LastSize} {
		if *p != nil && **p == 0 {
			*p = nil
		}
	}
	if n.MaxSharpenings, err = toolingCount(get("max_sharpenings"), "Höchstzahl der Schärfungen"); err != nil {
		return n, inField("max_sharpenings", err)
	}
	if n.MaxSharpenings != nil && *n.MaxSharpenings == 0 {
		n.MaxSharpenings = nil
	}
	if n.StartValue, err = toolingPosNum(get("start_value"), "Bisherige Laufleistung"); err != nil {
		return n, inField("start_value", err)
	}
	c, err := toolingCount(get("start_sharpenings"), "Bisherige Schärfungen")
	if c != nil {
		n.StartSharpenings = *c
	}
	return n, inField("start_sharpenings", err)
}

// toolingStart: Anfangszustand – scharf im Lager, stumpf oder schon eingebaut.
func toolingStart(n *tooling.NewItem, state, place, since string) error {
	switch state {
	case "", tooling.Stock:
		n.Status = tooling.Stock
	case tooling.Waiting:
		n.Status = tooling.Waiting
	case tooling.InUse:
		if !bareUUIDRe.MatchString(place) {
			return inField("place_id", errors.New("Bitte die Einsatzstelle wählen, an der das Werkzeug eingebaut ist."))
		}
		if strings.TrimSpace(since) == "" {
			return inField("since", errors.New("Bitte angeben, seit wann das Werkzeug eingebaut ist."))
		}
		at, err := toolingWhen(since, "")
		if err != nil {
			return inField("since", err)
		}
		n.Status, n.PlaceID, n.Since = tooling.Stock, place, at
	default:
		return errors.New("Ungültige Auswahl.")
	}
	return nil
}

// toolingPlaceInfra: Anlage einer Einsatzstelle ("" = gibt es nicht).
func (h *Handler) toolingPlaceInfra(ctx context.Context, id string) (string, error) {
	var infra string
	err := h.db.QueryRow(ctx, `SELECT infrastructure_id::text FROM tooling_places WHERE id = $1::uuid`, id).Scan(&infra)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return infra, err
}

const toolingNoTarget = "Dafür fehlt dir das Recht in dieser Abteilung. Bitte eine Abteilung wählen, in der du Werkzeuge bearbeiten darfst."

// toolingNewAllowed: Darf die Person dieses Werkzeug so anlegen? Eingebaut verlangt zusätzlich das Wechselrecht.
func (h *Handler) toolingNewAllowed(r *http.Request, n tooling.NewItem) error {
	infra := ""
	if n.PlaceID != "" {
		var err error
		if infra, err = h.toolingPlaceInfra(r.Context(), n.PlaceID); err != nil {
			return err
		}
		if infra == "" || !h.toolingAtInfra(r, permToolingChange, infra) {
			return errors.New("An dieser Einsatzstelle darfst du nicht wechseln.")
		}
	}
	ok, err := h.toolingTargetOK(r, permToolingEdit, n.DepartmentID, infra, n.StorageID)
	if err == nil && !ok {
		err = errors.New(toolingNoTarget)
	}
	return err
}

// toolingNewRender: Seite „Neues Werkzeug“.
func (h *Handler) toolingNewRender(w http.ResponseWriter, r *http.Request, form url.Values, bad error, status int) {
	d := &toolingDetailData{BaseData: h.baseData(r, "tooling", "Neues Werkzeug", tr(h.requestLang(r), "Werkzeuge")), New: true, Tab: "master", F: form, Now: toolingNow()}
	if bad != nil {
		d.Err, d.ErrField = toolingErr(h.requestLang(r), bad), errField(bad)
	}
	all, places, err := h.toolingSome(r)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeuge laden")
	}
	var fill func(k, v string)
	if status == http.StatusOK {
		fill = func(k, v string) { d.F.Set(k, v) }
	}
	if part := form.Get("teil"); part != "" && err == nil {
		if d.Take, err = h.toolingTakeFor(r, places, part, fill); err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("teil zum übernehmen laden")
		}
		if d.Take == nil && d.Err == "" {
			d.Err = tr(h.requestLang(r), "Dieses Ersatzteil gibt es nicht oder du darfst es nicht sehen.")
		}
	}
	h.toolingFormOptions(r, d, places)
	d.Places = h.toolingFreePlaces(r, places)
	h.attachToolingDetail(r, d, all, places)
	w.Header().Set("Cache-Control", "no-store")
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "tooling_detail", *d)
}

// ToolingNewPage: GET /werkzeuge/neu.
func (h *Handler) ToolingNewPage(w http.ResponseWriter, r *http.Request) {
	if !h.toolingMay(r, permToolingEdit) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	h.toolingNewRender(w, r, url.Values{"once": {newBookOnce()}, "start_sharpenings": {"0"}, "kind_id": {r.URL.Query().Get("art")}, "teil": {r.URL.Query().Get("teil")}}, nil, http.StatusOK)
}

// toolingCreate legt ein Werkzeug aus den Formularwerten an (Seite und App): Rechte, Sperren und Änderungsverlauf.
func (h *Handler) toolingCreate(r *http.Request, f url.Values, once func(context.Context, pgx.Tx) error, note string) (id string, moves []*inventory.StockMovement, err error) {
	uid := getUser(r).ID
	n, err := toolingMaster(f)
	if err == nil {
		err = toolingStart(&n, f.Get("zustand"), f.Get("place_id"), f.Get("since"))
	}
	basis := toolingBasis{nodes: []string{n.StorageID}}
	if n.PlaceID != "" {
		basis.places = []string{n.PlaceID}
	}
	n.By = uid
	if n.PartID = strings.TrimSpace(f.Get("teil")); n.PartID != "" && err == nil {
		n.PartNode, n.Moved = strings.TrimSpace(f.Get("aus_lager")), func(m ...*inventory.StockMovement) { moves = append(moves, m...) }
		if !bareUUIDRe.MatchString(n.PartID) || !bareUUIDRe.MatchString(n.PartNode) {
			err = inField("aus_lager", errors.New("Bitte wählen, von welchem Lagerort das Stück kommt."))
		}
		basis.parts, basis.nodes = []string{n.PartID}, append(basis.nodes, n.PartNode)
	}
	if err == nil {
		allowed := func() error {
			if err := h.toolingNewAllowed(r, n); err != nil || n.PartID == "" {
				return err
			}
			if !h.canSeePart(r, n.PartID) {
				return errors.New("Dieses Ersatzteil gibt es nicht oder du darfst es nicht sehen.")
			}
			return inField("aus_lager", h.toolingPartNodesAllowed(r, []tooling.PartNode{{Part: n.PartID, Node: n.PartNode}}))
		}
		err = h.toolingBook(r.Context(), once, basis, allowed, func(tx pgx.Tx) error {
			if err := toolingEngravedLock(r.Context(), tx, n.KindID, n.Engraved); err != nil {
				return err
			}
			if id, err = tooling.Create(r.Context(), tx, n); err != nil {
				return err
			}
			return writeHistory(r.Context(), tx, toolingRef, id, "create", "", "", "", note, uid)
		})
	}
	return id, moves, err
}

// ToolingCreateWeb: POST /werkzeuge.
func (h *Handler) ToolingCreateWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.toolingMay(r, permToolingEdit) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	id, moves, err := h.toolingCreate(r, f, toolingOnce("tooling-new", toolingURL, getUser(r).ID, f.Get("once")), "Werkzeug angelegt")
	switch {
	case errors.Is(err, errBookDone):
		http.Redirect(w, r, toolingURL+"?liste=1&msg="+url.QueryEscape(tr(lang, "Dieses Werkzeug ist schon angelegt.")), http.StatusSeeOther)
	case err != nil:
		h.toolingNewRender(w, r, f, err, http.StatusUnprocessableEntity)
	default:
		inventory.PublishBooked(moves...)
		http.Redirect(w, r, toolingURL+"/"+id+"?msg="+url.QueryEscape(tr(lang, "Werkzeug angelegt.")), http.StatusSeeOther)
	}
}

// ToolingEditWeb: POST /werkzeuge/{id}/edit.
func (h *Handler) ToolingEditWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	if !bareUUIDRe.MatchString(id) || !h.toolingCan(r, permToolingEdit, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f, ctx, uid := r.PostForm, r.Context(), getUser(r).ID
	n, err := toolingMaster(f)
	if err == nil {
		allowed := func() error {
			if !h.toolingCan(r, permToolingEdit, id) {
				return errors.New("Keine Berechtigung.")
			}
			old, err := h.loadTooling(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("Dieses Werkzeug gibt es nicht mehr.")
			}
			if err != nil || (n.StorageID == old.StorageID && n.DepartmentID == old.DepartmentID) { // nur ein neues Ziel prüfen
				return err
			}
			ok, err := h.toolingTargetOK(r, permToolingEdit, n.DepartmentID, old.InfraID, n.StorageID)
			if err == nil && !ok {
				err = errors.New(toolingNoTarget)
			}
			return err
		}
		err = h.toolingBook(ctx, nil, toolingBasis{items: []string{id}, nodes: []string{n.StorageID}}, allowed, func(tx pgx.Tx) error {
			old, err := scanTooling(tx.QueryRow(ctx, toolingSelect+` WHERE i.id = $1::uuid FOR UPDATE OF i`, id))
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("Dieses Werkzeug gibt es nicht mehr.")
			}
			if err != nil {
				return err
			}
			if s := f.Get("stand"); s != "" && s != old.UpdatedAt.UTC().Format(time.RFC3339Nano) {
				return tooling.ErrStale
			}
			if n.StorageID == "" && old.Status != tooling.InUse && old.StorageID != "" {
				return inField("storage_node_id", errors.New("Bitte einen Lagerort wählen."))
			}
			if n.StorageID != old.StorageID {
				if err := tooling.CheckHome(ctx, tx, n.StorageID, old.Status); err != nil {
					return err
				}
			}
			if n.KindID != old.KindID {
				if err := tooling.Apart(ctx, tx, id); err != nil { // sonst steckten Messer der falschen Art im Kopf
					return inField("kind_id", err)
				}
				if err := toolingKindChange(ctx, tx, old, n.KindID); err != nil {
					return err
				}
			}
			if err := toolingEngravedLock(ctx, tx, n.KindID, n.Engraved); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE tooling_items SET name = $2, kind_id = $3::uuid, engraved_no = $4, manufacturer_id = NULLIF($5, '')::uuid,
					model_text = $6, supplier_id = NULLIF($7, '')::uuid, serial_no = $8, dims_text = $9, storage_node_id = NULLIF($10, '')::uuid,
					department_id = NULLIF($11, '')::uuid, notes = $12, purchased_on = $13, price = $14, min_size = $15, last_size = $16,
					max_sharpenings = $17, start_sharpenings = $18, updated_at = NOW(), updated_by = NULLIF($19, '')::uuid WHERE id = $1::uuid`,
				id, n.Name, n.KindID, n.Engraved, n.ManufacturerID, n.Model, n.SupplierID, n.Serial, n.Dims, n.StorageID, n.DepartmentID, n.Notes,
				n.PurchasedOn, n.Price, n.MinSize, n.LastSize, n.MaxSharpenings, n.StartSharpenings, uid); err != nil {
				return err
			}
			if n.Build != "" { // fehlt nur in älteren, noch offenen Formularen
				if err := tooling.SetBuild(ctx, tx, id, n.Build, n.Pieces); err != nil {
					return err
				}
			}
			if err := toolingSaveUnits(ctx, tx, id, f, uid); err != nil {
				return err
			}
			now, err := scanTooling(tx.QueryRow(ctx, toolingSelect+` WHERE i.id = $1::uuid`, id))
			if err != nil {
				return err
			}
			return toolingHistory(ctx, tx, old, now, uid)
		})
	}
	if err != nil {
		h.toolingRender(w, r, id, f, err, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, toolingURL+"/"+id+"?tab=master&msg="+url.QueryEscape(tr(lang, "Gespeichert.")), http.StatusSeeOther)
}

// toolingKindChange: Die Art lässt sich nur ändern, solange das Werkzeug nicht eingebaut ist und sein Zustand zur
// neuen Art passt.
func toolingKindChange(ctx context.Context, tx pgx.Tx, old toolingItem, kind string) error {
	var sharpenable bool
	var tracking string
	err := tx.QueryRow(ctx, `SELECT sharpenable, tracking FROM tooling_kinds WHERE id = $1::uuid FOR SHARE`, kind).Scan(&sharpenable, &tracking)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return inField("kind_id", errors.New("Diese Art gibt es nicht mehr."))
	case err != nil:
		return err
	case tracking == tooling.TrackQuantity:
		return inField("kind_id", errors.New("Diese Art wird nur als Menge geführt. Bitte eine andere wählen oder bei der Art „beides“ einstellen."))
	case old.Status == tooling.InUse:
		return inField("kind_id", errors.New("Die Art lässt sich nicht ändern, solange das Werkzeug eingebaut ist."))
	case !sharpenable && (old.Status == tooling.Waiting || old.Status == tooling.SharpInt || old.Status == tooling.SharpExt):
		return inField("kind_id", errors.New("Diese Art wird nicht geschärft. Bitte das Werkzeug zuerst ins Lager legen."))
	}
	return nil
}

// toolingNodeField: Beim Lagerort steht die Kennung in der Historie; den Namen setzt die Anzeige ein (toolingHistoryNames).
const toolingNodeField = "Lagerort"

// toolingHistoryNames ersetzt Kennungen von Lagerorten durch die Pfade, die die Person sehen darf.
func (h *Handler) toolingHistoryNames(r *http.Request, rows []HistoryView) {
	var places toolingPlaces
	for i := range rows {
		if rows[i].FieldName != toolingNodeField {
			continue
		}
		if places.storagePath == nil {
			sight, err := h.toolingSight(r)
			if err != nil {
				componentLog("werkzeuge").Error().Err(err).Msg("lagerorte der historie")
			}
			places.lang = h.requestLang(r)
			places.storages, places.storagePath, places.storageHidden = h.stockVisiblePaths(r.Context(), sight)
		}
		for _, v := range []*string{&rows[i].OldValue, &rows[i].NewValue} {
			if *v == "" {
				continue
			}
			if *v = stockNodePath(places.lang, *v, places.storagePath, places.storageHidden); *v == "" {
				*v = tr(places.lang, "Lagerort nicht mehr vorhanden")
			}
		}
	}
}

// toolingHistory schreibt je geändertem Feld eine Zeile in die Historie.
func toolingHistory(ctx context.Context, tx pgx.Tx, old, now toolingItem, uid string) error {
	day := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format("02.01.2006")
	}
	num := func(n *int) string {
		if n == nil {
			return ""
		}
		return strconv.Itoa(*n)
	}
	for _, x := range [][3]string{{"Bezeichnung", old.Name, now.Name}, {"Art", old.Kind, now.Kind}, {"Ausführung", old.BuildLabel(), now.BuildLabel()}, {"Anzahl der Messer", old.PiecesText(), now.PiecesText()}, {"Eingravierte Nummer", old.Engraved, now.Engraved},
		{"Hersteller", old.Manufacturer, now.Manufacturer}, {"Typ / Artikelnummer", old.Model, now.Model}, {"Lieferant", old.Supplier, now.Supplier},
		{"Seriennummer", old.Serial, now.Serial}, {"Maße", old.Dims, now.Dims}, {toolingNodeField, old.StorageID, now.StorageID}, {"Abteilung", old.Department, now.Department},
		{"Notiz", old.Notes, now.Notes}, {"Kaufdatum", day(old.PurchasedOn), day(now.PurchasedOn)}, {"Preis", toolingNum(old.Price), toolingNum(now.Price)},
		{"Kleinstes Maß", toolingNum(old.MinOwn), toolingNum(now.MinOwn)}, {"Jetziges Maß", toolingNum(old.LastSize), toolingNum(now.LastSize)},
		{"Höchstzahl der Schärfungen", num(old.MaxOwn), num(now.MaxOwn)}, {"Bisherige Schärfungen", strconv.Itoa(old.StartSharpenings), strconv.Itoa(now.StartSharpenings)}} {
		if x[1] == x[2] {
			continue
		}
		if err := writeHistory(ctx, tx, toolingRef, now.ID, "update", x[0], x[1], x[2], x[0]+" geändert", uid); err != nil {
			return err
		}
	}
	return nil
}

// ToolingDeleteWeb: POST /werkzeuge/{id}/delete – endgültig, nur Bereichsadministrator und nur ohne Einsatz und Schärfung.
func (h *Handler) ToolingDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	allowed := func() error {
		if !h.isAreaAdmin(r, toolingRef, id) || !h.toolingCan(r, permToolingAdmin, id) {
			return errors.New("Keine Berechtigung.")
		}
		return nil
	}
	if !bareUUIDRe.MatchString(id) || allowed() != nil {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var number string
	var files attachments.Removed
	var moves []*inventory.StockMovement
	basis, err := h.toolingOriginBasis(ctx, id)
	if err == nil {
		gate := allowed
		allowed = func() error {
			if err := gate(); err != nil {
				return err
			}
			return h.toolingPartNodesAllowed(r, basis.moved)
		}
		err = h.toolingBook(ctx, nil, basis.toolingBasis, allowed, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT number FROM tooling_items WHERE id = $1::uuid`, id).Scan(&number); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errors.New("Dieses Werkzeug gibt es nicht mehr.")
				}
				return err
			}
			var err error
			if moves, err = tooling.Delete(ctx, tx, id, getUser(r).ID); err != nil {
				return err
			}
			for _, table := range []string{"record_field_values", "record_field_sets"} {
				if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE module = $1 AND record_id = $2::uuid`, toolingRef, id); err != nil {
					return err
				}
			}
			files, err = attachments.DeleteRecordRows(ctx, tx, toolingRef, id)
			return err
		})
	}
	if err != nil {
		http.Redirect(w, r, toolingURL+"/"+id+"?fehler="+url.QueryEscape(toolingErr(lang, err)), http.StatusSeeOther)
		return
	}
	attachments.RemoveFiles(ctx, h.db, files)
	inventory.PublishBooked(moves...)
	http.Redirect(w, r, toolingURL+"?liste=1&msg="+url.QueryEscape(fmt.Sprintf(tr(lang, "%s gelöscht."), number)), http.StatusSeeOther)
}

// ── Schritte an einem Werkzeug ──

// toolingFieldRe: Feldname in ?feld= (Sprung zum beanstandeten Feld), auch mit Kennung (every_<Einheit>).
var toolingFieldRe = regexp.MustCompile(`^[a-z_]{1,40}([0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12})?$`)

// toolingStepPerm: Recht je Schritt. „zurueck“ hängt am letzten Schritt (toolingMayUndo).
var toolingStepPerm = map[string]string{"geschaerft": permToolingSharpen, "lager": permToolingSharpen, "stumpf": permToolingSharpen,
	"ausmustern": permToolingRetire, "ablehnen": permToolingRetire, "vorschlag": permToolingChange, "zurueck": permToolingView,
	"messer": permToolingChange, "ersetzen": permToolingChange, "scharf": permToolingSharpen}

// ToolingStepWeb: POST /werkzeuge/{id}/{schritt} (toolingStepPerm).
func (h *Handler) ToolingStepWeb(w http.ResponseWriter, r *http.Request) {
	id, step, lang := chi.URLParam(r, "id"), chi.URLParam(r, "schritt"), h.requestLang(r)
	perm := toolingStepPerm[step]
	if perm == "" || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if !h.toolingCan(r, perm, id) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	if step == "messer" || step == "ersetzen" || step == "scharf" { // tooling_heads.go
		if err := r.ParseForm(); err != nil {
			http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
			return
		}
		book, msg := h.toolingKnives, "Messertausch gespeichert."
		switch step {
		case "scharf":
			book, msg = h.toolingReportSharp, "Messer als scharf gemeldet. Die Sperre nach dem Messertausch ist aufgehoben."
		case "ersetzen":
			book, msg = h.toolingReplace, "Gespeichert. Der Satz bleibt derselbe, seine Laufleistung läuft weiter."
		}
		if step == "messer" && r.PostForm.Get("rein") != "" {
			msg = "Messertausch gespeichert. Vor dem nächsten Einbau müssen die Messer als scharf gemeldet werden."
		}
		if step == "ersetzen" {
			if head, err := tooling.HeadOf(ctx, h.db, id); err != nil || head != "" {
				msg = "Gespeichert. Vor dem nächsten Einbau des Kopfs müssen die Messer als scharf gemeldet werden."
			}
		}
		h.toolingStepDone(w, r, id, step, msg, book(r, id, uid))
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	node, reason := strings.TrimSpace(r.FormValue("storage_node_id")), strings.TrimSpace(r.FormValue("reason_id"))
	at, err := toolingWhen(r.FormValue("at"), r.FormValue("at0"))
	if err == nil && (len([]rune(note)) > 2000 || (node != "" && !bareUUIDRe.MatchString(node)) || (reason != "" && !bareUUIDRe.MatchString(reason))) {
		err = errors.New("Ungültige Auswahl.")
	}
	if err == nil && reason == "" && (step == "ausmustern" || step == "vorschlag") {
		err = inField("reason_id", errors.New("Bitte einen Grund wählen."))
	}
	last := strings.TrimSpace(r.FormValue("letzter")) // gesehener letzter Schritt
	basis := toolingBasis{items: []string{id}, nodes: []string{node}}
	var ev toolingUndoStep
	var moves []*inventory.StockMovement
	if err == nil && step == "zurueck" {
		if ev, err = h.toolingUndoStep(ctx, id, strings.TrimSpace(r.FormValue("event"))); ev.place != "" {
			basis.places = []string{ev.place}
		}
		basis.items = append(basis.items, ev.items...)
		for _, n := range ev.nodes {
			basis.parts, basis.nodes = append(basis.parts, n.Part), append(basis.nodes, n.Node)
		}
	}
	allowed := func() error {
		if !h.toolingCan(r, perm, id) {
			return errors.New("Keine Berechtigung.")
		}
		if step == "zurueck" {
			return h.toolingUndoAllowed(r, id, ev)
		}
		return h.toolingNodeAllowed(r, perm, node)
	}
	var in tooling.SharpenedInput
	if err == nil && step == "geschaerft" {
		in, err = toolingSharpenedInput(r, at, node, note, uid)
		in.ItemID, in.Expect = id, last
	}
	msg := "Gespeichert."
	if err == nil {
		err = h.toolingBook(ctx, toolingOnce("tooling-step", toolingURL+"/"+id, uid, r.FormValue("once")), basis, allowed, func(tx pgx.Tx) error {
			switch step {
			case "geschaerft":
				msg = "Schärfung gebucht. Das Werkzeug liegt scharf im Lager."
				return tooling.Sharpened(ctx, tx, in)
			case "lager":
				msg = "Das Werkzeug liegt im Lager."
				return tooling.Move(ctx, tx, id, last, tooling.Stock, node, note, uid, at)
			case "stumpf":
				msg = "Das Werkzeug wartet auf Schärfen."
				return tooling.Move(ctx, tx, id, last, tooling.Waiting, node, note, uid, at)
			case "ausmustern":
				msg = "Werkzeug ausgemustert."
				return tooling.Retire(ctx, tx, tooling.RetireInput{ItemID: id, Expect: last, ReasonID: reason, Note: note, By: uid, At: at})
			case "vorschlag":
				msg = "Vorschlag gespeichert. Das Werkzeug wartet auf die Entscheidung."
				return tooling.Propose(ctx, tx, tooling.RetireInput{ItemID: id, Expect: last, ReasonID: reason, Note: note, By: uid, At: at})
			case "ablehnen":
				msg = "Vorschlag abgelehnt."
				return tooling.Decline(ctx, tx, id, last, uid, note)
			}
			msg = "Letzter Schritt zurückgenommen."
			var err error
			moves, err = tooling.Undo(ctx, tx, tooling.UndoInput{ItemID: id, EventID: ev.id, By: uid, Note: note, Admin: ev.action == "retire" || ev.gone != ""})
			return err
		})
	}
	if err == nil {
		inventory.PublishBooked(moves...)
	}
	h.toolingStepDone(w, r, id, step, msg, err)
}

// toolingStepDone: zurück zur Akte; nach einem Fehler mit demselben Formular.
func (h *Handler) toolingStepDone(w http.ResponseWriter, r *http.Request, id, step, msg string, err error) {
	lang := h.requestLang(r)
	q := url.Values{"msg": {tr(lang, msg)}}
	if err != nil && !errors.Is(err, errBookDone) { // dasselbe Formular wieder zeigen und zum Feld springen
		q = url.Values{"fehler": {toolingErr(lang, err)}, "aktion": {step}}
		if f := errField(err); f != "" {
			q.Set("feld", f)
		}
	}
	http.Redirect(w, r, toolingURL+"/"+id+"?"+q.Encode(), http.StatusSeeOther)
}

// toolingUndoStep: der Schritt, den die Person zurücknehmen will, mit Einsatzstelle und Anlage seines Einsatzes.
type toolingUndoStep struct {
	id, action, place, infra string
	gone                     string             // Teil, von dem dabei Messer ausgemustert wurden
	items                    []string           // Messer, deren Schritt daran hängt
	nodes                    []tooling.PartNode // Lagerorte, an denen das Zurücknehmen bucht
}

func (h *Handler) toolingUndoStep(ctx context.Context, item, event string) (s toolingUndoStep, err error) {
	if !bareUUIDRe.MatchString(event) {
		return s, tooling.ErrStale
	}
	err = h.db.QueryRow(ctx, `SELECT e.id::text, e.action, COALESCE(u.place_id::text, ''), COALESCE(u.infrastructure_id::text, '')
		FROM tooling_events e LEFT JOIN tooling_uses u ON u.id = e.use_id WHERE e.id = $1::uuid AND e.item_id = $2::uuid`, event, item).
		Scan(&s.id, &s.action, &s.place, &s.infra)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tooling.ErrStale
	}
	if err == nil {
		s.items, err = tooling.LinkedItems(ctx, h.db, event)
	}
	if err == nil {
		s.nodes, err = tooling.UndoTouch(ctx, h.db, event)
	}
	if err == nil {
		s.gone, err = tooling.UndoGone(ctx, h.db, event)
	}
	return s, err
}

// toolingUndoAllowed: Wer den Schritt buchen darf, darf ihn zurücknehmen – beim Ein- und Ausbau auch an der Anlage. Undo
// nimmt nur den letzten Schritt zurück; ob es noch dieser ist, prüft es unter der Sperre.
func (h *Handler) toolingUndoAllowed(r *http.Request, id string, s toolingUndoStep) error {
	can := toolingRights{Change: h.toolingCan(r, permToolingChange, id), Sharpen: h.toolingCan(r, permToolingSharpen, id),
		Retire: h.toolingCan(r, permToolingRetire, id), Admin: h.toolingCan(r, permToolingAdmin, id)}
	switch {
	case (s.action == "retire" || s.gone != "") && !can.Admin, s.gone != "" && !h.toolingPartCan(r, permToolingAdmin, s.gone):
		return errors.New("Eine Ausmusterung nimmt nur der Bereichsadministrator zurück.")
	case !toolingMayUndo(can, s.action):
		return errors.New("Keine Berechtigung.")
	case s.infra != "" && !h.toolingAtInfra(r, permToolingChange, s.infra):
		return errors.New("An dieser Einsatzstelle darfst du nicht wechseln.")
	}
	if s.action == "knives_sharp" {
		if _, err := h.toolingSharpNow(r, id); err != nil {
			return errors.New("Keine Berechtigung.")
		}
	}
	if s.action == "replace" {
		for _, head := range s.items {
			if !h.toolingCan(r, permToolingChange, head) {
				return errors.New(toolingHeadForeign)
			}
		}
	}
	if s.action == "knives" { // wie beim Tausch: auch an den Messern
		for _, set := range s.items {
			if !h.toolingCan(r, permToolingChange, set) {
				return errors.New("Die Messer dieses Schritts gehören zu einer anderen Abteilung. Du darfst ihn nicht zurücknehmen.")
			}
		}
	}
	return h.toolingPartNodesAllowed(r, s.nodes)
}

// toolingSharpenedInput: Angaben zu „geschärft zurück“ (Akte und Seite Schärfen).
func toolingSharpenedInput(r *http.Request, at time.Time, node, note, uid string) (tooling.SharpenedInput, error) {
	in := tooling.SharpenedInput{StorageID: node, Note: note, By: uid, At: at, External: r.FormValue("wo") == "extern"}
	if p := strings.TrimSpace(r.FormValue("partner_id")); p != "" && in.External {
		if !bareUUIDRe.MatchString(p) {
			return in, errors.New("Ungültige Auswahl.")
		}
		in.PartnerID = p
	}
	var err error
	if in.Size, err = toolingPosNum(r.FormValue("size"), "Maß nach dem Schärfen"); err != nil {
		return in, inField("size", err)
	}
	in.Cost, err = toolingEuro(r.FormValue("cost"), "Kosten")
	return in, inField("cost", err)
}
