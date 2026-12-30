package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/inventory"
)

// Werkzeugarchiv: Assistent „Werkzeugwechsel“ (/werkzeuge/wechsel). Schritt 1 wählt die Einsatzstelle, danach steht
// alles in einem Formular; pdh-tooling.js zeigt es Schritt für Schritt, ohne Skript stehen alle Schritte untereinander.
// Das Formular schickt den gesehenen Einsatz samt Stand der Laufleistung mit (einsatz, stand): Hat inzwischen jemand
// anderes gebucht, wird nichts gespeichert und ein neues, leeres Formular gezeigt – alte Eingaben gehörten zum
// falschen Werkzeug. Das Terminal (terminal_tooling.go) lädt und bucht mit denselben Funktionen.

type toolingChangeData struct {
	BaseData
	// Schritt 1
	Places            []toolingPlaceRow
	PCPlaces          []toolingPlaceRow // Terminal: Einsatzstellen mit Kleinteilen, die nur am PC gewechselt werden
	Infra, InfraLabel string
	In                string // vorgewähltes Werkzeug (rein=)
	InItem            *toolingItem
	// Schritte 2 bis 5
	P             *toolingPlaceRow
	Out           *toolingItem // sichtbares eingebautes Werkzeug
	Stamp         string       // Stand des laufenden Einsatzes (tooling.UseStamp)
	Units         []toolingUnitView
	Inside        *toolingInside // Messer im eingebauten Kopf
	RemovedKnives *toolingUseRow // Messer, die mit dem Kopf herauskamen
	OutOnly       string         // Hinweis: hier lässt sich nur noch ausbauen
	Step          string         // Schritt mit dem Fehler (tooling.StepOf)
	Stock         []toolingItem
	OutPart       *toolingPartOut    // eingebaute Kleinteile
	StockParts    []toolingPartStock // scharfe Kleinteile je Lagerort
	Split         string             // Ergebnis: Aufteilung der ausgebauten Menge
	ChangeReasons []partnerOption
	RetireReasons []partnerOption
	Storages      []partnerOption
	Faults        []partnerOption
	CanRetire     bool
	CanAddReason  bool
	F             url.Values
	Now, Once     string
	Clock         string // Uhrzeit des Servers beim Zeigen; Now ist nach einem Fehler die des ersten Öffnens
	// Ergebnis
	Done     bool
	Removed  *toolingUseRow
	OutState string
	OutClass string
	Msg, Err string

	in func(infraID string) bool // nur Einsatzstellen dieser Anlagen (Terminal); nil = alle
}

// PartChange: Beim gerade gebuchten Wechsel waren Kleinteile dabei.
func (d toolingChangeData) PartChange() bool {
	return d.P.PartID != "" || (d.Removed != nil && d.Removed.PartID != "")
}

// ToolingChangePage: GET /werkzeuge/wechsel?stelle=&anlage=&rein=.
func (h *Handler) ToolingChangePage(w http.ResponseWriter, r *http.Request) {
	h.toolingChangeRender(w, r, r.URL.Query().Get("stelle"), nil, nil, http.StatusOK)
}

func (h *Handler) toolingChangeRender(w http.ResponseWriter, r *http.Request, placeID string, form url.Values, bad error, status int) {
	lang, q := h.requestLang(r), r.URL.Query()
	if !h.toolingMay(r, permToolingChange) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := toolingChangeData{BaseData: h.baseData(r, "tooling-change", "Werkzeugwechsel", tr(lang, "Werkzeuge")), Infra: q.Get("anlage"), In: q.Get("rein"),
		F: form, Step: tooling.StepOf(bad), Now: toolingNow(), Once: newBookOnce()}
	if bad != nil {
		d.Err, d.ErrField = toolingErr(lang, bad), errField(bad)
	}
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplAktion, areaStd{None: true}, band)
	status, err := h.toolingChangeLoad(r, &d, placeID, status)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeugwechsel laden")
		http.Error(w, tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	h.toolingRenderStatus(w, status, "tooling_change", d)
}

// toolingChangeLoad füllt die Seite: Auswahl der Einsatzstelle, Formular oder Ergebnis. d.F = Eingaben nach einem Fehler.
func (h *Handler) toolingChangeLoad(r *http.Request, d *toolingChangeData, placeID string, status int) (int, error) {
	lang, ctx, q := h.requestLang(r), r.Context(), r.URL.Query()
	all, places, err := h.toolingAll(r)
	if err != nil {
		return status, err
	}
	at := map[string]*toolingItem{}
	for i := range all {
		at[all[i].ID] = &all[i]
	}
	if code := strings.TrimSpace(q.Get("code")); code != "" && placeID == "" {
		placeID, d.In, d.Err = toolingChangeScan(lang, all, code)
	}
	if d.InItem = at[d.In]; d.InItem == nil {
		d.In = ""
	}
	list, err := h.toolingPlaceRows(ctx, places, toolingVisibleIDs(all), `p.active OR u.id IS NOT NULL`)
	if err != nil {
		return status, err
	}
	var under map[string]bool
	if places.sees(d.Infra) {
		under, d.InfraLabel = infraSubtreeIDs(h.infraTreeFor(r), d.Infra), places.infraName(d.Infra)
	} else {
		d.Infra = ""
	}
	fits := func(p toolingPlaceRow) bool {
		return (under == nil || under[p.InfraID]) && (d.InItem == nil || (d.InItem.KindID == p.KindID && !p.Gone && p.Active))
	}
	can := h.toolingInfraCheck(r, permToolingChange)
	for _, p := range list {
		if !p.Usable() || (d.in != nil && !d.in(p.InfraID)) || !can(p.InfraID) {
			continue
		}
		if d.in != nil && (p.Parts || p.Tracking == tooling.TrackQuantity) { // Mengen teilt nur der Assistent am PC auf
			if p.ID == placeID {
				placeID, d.Err = "", errToolingPartsTerminal.Error()
			}
			if fits(p) {
				d.PCPlaces = append(d.PCPlaces, p)
			}
			continue
		}
		p.CanChange = true
		if p.ID == placeID {
			d.P = &p
		}
		if fits(p) {
			d.Places = append(d.Places, p)
		}
	}
	if d.P == nil && placeID != "" && d.Err == "" {
		d.Err = tr(lang, "An dieser Einsatzstelle darfst du nicht wechseln.")
		if d.in != nil {
			d.Err = "An dieser Einsatzstelle darfst du hier nicht wechseln, oder sie gehört nicht zu diesem Terminal."
		}
	}
	if d.P == nil && placeID == "" && d.Err == "" && (d.Infra != "" || d.in != nil) && len(d.Places) == 1 && len(d.PCPlaces) == 0 { // Hat die Anlage (das Terminal) nur eine, entfällt die Frage
		d.P = &d.Places[0]
	}
	if d.P == nil {
		return status, nil
	}
	if q.Get("fertig") == "1" && d.F == nil {
		d.Done, d.Msg = true, tr(lang, "Wechsel gespeichert.")
		h.toolingChangeResult(r, d, places, at)
		return status, nil
	}
	if d.P.ItemID != "" {
		d.Out = at[d.P.ItemID]
	}
	if d.Out != nil {
		d.Inside = d.Out.Inside
	}
	if d.P.PartID != "" {
		if d.OutPart, err = h.toolingPartOut(r, *d.P); err != nil {
			return status, err
		}
	}
	if d.P.UseID != "" {
		if d.Stamp, err = tooling.UseStamp(ctx, h.db, d.P.UseID); err != nil {
			return status, err
		}
	}
	if err := h.toolingInsideUse(ctx, lang, d.Inside, time.Now()); err != nil {
		return status, err
	}
	knives := toolingInside{}
	if d.Inside != nil {
		knives = *d.Inside
	}
	if d.F != nil && (d.F.Get("einsatz") != d.P.UseID || d.F.Get("stand") != d.Stamp || d.F.Get("messer_einsatz") != knives.UseID || d.F.Get("messer_stand") != knives.Stamp) { // die Eingaben gehören zu einem alten Stand
		d.F, d.Step, d.ErrField, d.Err, status = nil, "", "", tr(lang, plainErr(tooling.ErrStale)), http.StatusConflict
	}
	switch {
	case d.P.Gone:
		d.OutOnly = tr(lang, "Die Anlage ist stillgelegt. Das Werkzeug lässt sich hier nur noch ausbauen.")
	case !d.P.Active:
		d.OutOnly = tr(lang, "Die Einsatzstelle ist stillgelegt. Das Werkzeug lässt sich hier nur noch ausbauen.")
	}
	sight, err := h.stockScopeFor(r, permToolingChange)
	if err == nil && d.OutOnly == "" && d.in == nil {
		d.StockParts, err = h.toolingPartStocks(r, places, d.P.KindID)
	}
	if err == nil && d.OutOnly == "" {
		d.Stock, err = h.toolingItems(ctx, sight, `i.status = 'stock' AND i.parent_id IS NULL AND i.kind_id = $2::uuid`, d.P.KindID)
	}
	if err != nil {
		return status, err
	}
	d.Stock = slices.DeleteFunc(d.Stock, func(t toolingItem) bool { return at[t.ID] == nil }) // nur, was sie auch lesen darf
	for i := range d.Stock {
		places.fill(&d.Stock[i])
		d.Stock[i].Inside = at[d.Stock[i].ID].Inside
	}
	d.Clock = toolingNow()
	d.ChangeReasons, d.RetireReasons = toolingReasonOptions(h, ctx, "change"), toolingReasonOptions(h, ctx, "retire")
	d.CanAddReason = h.toolingKindEverywhere(r)
	if d.OutPart != nil { // unbenutzte Teile gehen nur an Orte für scharfe
		if d.Storages, err = h.toolingSharpStorages(ctx, places.storages); err != nil {
			return status, err
		}
	} else {
		d.Storages = h.toolingHomeStorages(ctx, places.storages, "", "")
	}
	d.CanRetire = d.Out != nil && h.toolingCan(r, permToolingRetire, d.Out.ID)
	d.Faults = h.toolingFaults(r, d.P.InfraID)
	if d.F == nil {
		d.F = url.Values{"rein": {d.In}, "ziel": {tooling.ToWaiting}, "at": {d.Now}}
		if d.Out != nil {
			d.F.Set("storage_node_id", d.Out.StorageID)
			if !d.Out.Sharpenable || d.Out.IsHead() { // stumpf werden die Messer, nicht der Kopf
				d.F.Set("ziel", tooling.ToStock)
			}
		}
		if x := d.OutPart; x != nil { // übliche Aufteilung: stumpf, ohne Schärfen verbraucht
			key := "qty_blunt"
			if !x.Sharpenable {
				key = "qty_gone"
			}
			d.F.Set(key, toolingNum(&x.Qty))
			d.F.Set("storage_node_id", x.From)
		}
		if d.OutOnly != "" {
			d.F.Set("nichts", "1")
		}
	} else {
		d.Now = d.F.Get("at0")
		if o := d.F.Get("once"); o != "" && len(o) <= bookOnceMaxLen {
			d.Once = o
		}
	}
	if d.Out != nil || d.OutPart != nil {
		when, err := toolingWhen(d.F.Get("at"), d.Now)
		if err != nil {
			when = time.Now()
		}
		dues, err := h.toolingDues(ctx, lang, when, `u.id = $2::uuid`, d.P.UseID)
		if err != nil {
			return status, err
		}
		d.Units = dues[d.P.UseID].Units
		if err := h.toolingInsideUse(ctx, lang, d.Inside, when); err != nil {
			return status, err
		}
		if x := d.Inside; x != nil {
			if x.May = h.toolingInsideMay(r, x.setID, x.partID); !x.May {
				x.Units = nil // keine Felder; der Einsatz selbst geht im Formular immer mit
			}
		}
	}
	return status, nil
}

// toolingChangeScan: Gescannt wurde ein eingebautes Werkzeug (dann geht es an seiner Einsatzstelle weiter) oder eines im
// Lager (dann wird es eingebaut).
func toolingChangeScan(lang string, all []toolingItem, code string) (place, in, bad string) {
	hits := toolingHits(all, code)
	switch {
	case len(hits) == 0:
		return "", "", tr(lang, "Zu diesem Code gibt es kein Werkzeug.")
	case len(hits) > 1:
		return "", "", tr(lang, "Diese Gravur haben mehrere Werkzeuge. Bitte die Nummer WZ-… eingeben.")
	case hits[0].PlaceID != "":
		return hits[0].PlaceID, "", ""
	case hits[0].Parent != "":
		return "", "", tr(lang, "Diese Messer stecken in einem Kopf. Gewechselt wird der Kopf – bitte ihn scannen.")
	case hits[0].Status == tooling.Stock:
		return "", hits[0].ID, ""
	}
	return "", "", fmt.Sprintf(tr(lang, "%s liegt nicht scharf im Lager (%s)."), hits[0].Number, tr(lang, hits[0].StateLabel()))
}

// ToolingSuggestWeb: GET /werkzeuge/wechsel/vorschlag?stelle=&at= – Vorschläge für die Laufleistung zum gewählten Zeitpunkt.
func (h *Handler) ToolingSuggestWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, place := h.requestLang(r), r.Context(), r.URL.Query().Get("stelle")
	deny := func() { http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden) }
	if !h.toolingMay(r, permToolingChange) || !bareUUIDRe.MatchString(place) {
		deny()
		return
	}
	at, err := toolingWhen(r.URL.Query().Get("at"), "")
	if err != nil {
		http.Error(w, toolingErr(lang, err), http.StatusUnprocessableEntity)
		return
	}
	var infra, use, item, part string
	err = h.db.QueryRow(ctx, `SELECT u.infrastructure_id::text, u.id::text, COALESCE(u.item_id::text, ''), COALESCE(u.part_id::text, '') FROM tooling_uses u
		WHERE u.place_id = $1::uuid AND u.ended_at IS NULL AND u.voided_at IS NULL AND u.parent_use_id IS NULL`, place).Scan(&infra, &use, &item, &part)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!h.toolingAtInfra(r, permToolingChange, infra) || !((item != "" && h.toolingCan(r, permToolingChange, item)) || (part != "" && h.canSeePart(r, part))))) {
		deny()
		return
	}
	type unit struct {
		ID    string `json:"id"`
		Value string `json:"value"`
		Text  string `json:"text"`
	}
	out := []unit{}
	if err == nil {
		var dues map[string]toolingDue
		dues, err = h.toolingDues(ctx, lang, at, `u.id = $2::uuid`, use)
		for _, u := range dues[use].Units {
			out = append(out, unit{u.UnitID, u.Suggest, u.Hint})
		}
		var child, childItem, childPart string // Messer im Kopf
		if err == nil {
			err = h.db.QueryRow(ctx, `SELECT id::text, COALESCE(item_id::text, ''), COALESCE(part_id::text, '') FROM tooling_uses WHERE parent_use_id = $1::uuid AND ended_at IS NULL AND voided_at IS NULL`, use).Scan(&child, &childItem, &childPart)
			if errors.Is(err, pgx.ErrNoRows) {
				err = nil
			}
		}
		if err == nil && h.toolingInsideMay(r, childItem, childPart) {
			dues, err = h.toolingDues(ctx, lang, at, `u.id = $2::uuid`, child)
			for _, u := range dues[child].Units {
				out = append(out, unit{toolingInsidePre + u.UnitID, u.Suggest, u.Hint})
			}
		}
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("vorschlag laden")
		http.Error(w, tr(lang, "Die Laufleistung konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// toolingChangeResult: was nach dem Wechsel eingebaut ist und was zuletzt herauskam.
func (h *Handler) toolingChangeResult(r *http.Request, d *toolingChangeData, places toolingPlaces, at map[string]*toolingItem) {
	d.InItem = at[d.P.ItemID]
	id := r.URL.Query().Get("raus")
	if !bareUUIDRe.MatchString(id) {
		return
	}
	uses, err := h.toolingUses(r.Context(), places, `u.id = $1::uuid AND u.place_id = $2::uuid AND u.ended_at IS NOT NULL`, 1, id, d.P.ID)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("ergebnis laden")
		return
	}
	if len(uses) == 1 && uses[0].PartID != "" {
		d.Removed = &uses[0]
		if d.Split, err = h.toolingPartSplit(r.Context(), d.Lang, uses[0].ID); err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("aufteilung laden")
		}
	}
	if len(uses) == 1 && at[uses[0].ItemID] != nil {
		d.Removed = &uses[0]
		t := at[uses[0].ItemID]
		d.OutState, d.OutClass = t.StateLabel(), t.StateClass()
		if !t.IsHead() {
			return
		}
		knives, err := h.toolingUses(r.Context(), places, `u.parent_use_id = $1::uuid`, 1, id) // die zuletzt darin waren
		if err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("messer des wechsels laden")
		} else if len(knives) == 1 {
			seen := map[string]bool{}
			for id := range at {
				seen[id] = true
			}
			h.toolingUsesShown(r, knives, seen, d.Lang)
			d.RemovedKnives = &knives[0]
		}
	}
}

// toolingFaults: Störungen der Anlage zum Verknüpfen – offene und in den letzten 14 Tagen behobene.
func (h *Handler) toolingFaults(r *http.Request, infra string) []partnerOption {
	list := h.simpleOptions(r.Context(), `SELECT id::text, to_char(detected_at AT TIME ZONE 'Europe/Berlin', 'DD.MM.YYYY') || ' · ' || title FROM faults
		WHERE infrastructure_id = $1::uuid AND (resolved_at IS NULL OR resolved_at > NOW() - INTERVAL '14 days') ORDER BY detected_at DESC LIMIT 30`, infra)
	var out []partnerOption
	for _, o := range list {
		if h.canViewRec(r, "fault", o.Value) {
			out = append(out, o)
		}
	}
	return out
}

func (h *Handler) toolingFaultOK(ctx context.Context, r *http.Request, fault, infra string) error {
	var ok bool
	if !bareUUIDRe.MatchString(fault) {
		return errors.New("Ungültige Auswahl.")
	}
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM faults WHERE id = $1::uuid AND infrastructure_id = $2::uuid)`, fault, infra).Scan(&ok); err != nil {
		return err
	}
	if !ok || !h.canViewRec(r, "fault", fault) {
		return errors.New("Diese Störung gehört nicht zur Anlage der Einsatzstelle.")
	}
	return nil
}

// toolingChangeInput liest das Formular.
func toolingChangeInput(f url.Values, uid string) (tooling.ChangeInput, error) {
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	in := tooling.ChangeInput{PlaceID: get("stelle"), ExpectUse: get("einsatz"), Stamp: get("stand"), In: get("rein"), By: uid, Unplanned: get("warum") == "ausserplan",
		OutTo: get("ziel"), StorageID: get("storage_node_id"), FaultID: get("fault_id"), Note: get("note")}
	if in.Unplanned {
		in.ReasonID = get("reason_id")
	} else {
		in.FaultID = ""
	}
	if part, ok := strings.CutPrefix(in.In, toolingPartPick); ok {
		in.In = ""
		in.InPart, in.InNode, _ = strings.Cut(part, ":")
		if !bareUUIDRe.MatchString(in.InPart) || !bareUUIDRe.MatchString(in.InNode) {
			return in, errors.New("Ungültige Auswahl.")
		}
	}
	var qtyErr error
	if in.ExpectUse != "" {
		for _, q := range []struct {
			field, label string
			to           *float64
		}{{"qty_blunt", "stumpf", &in.OutBlunt}, {"qty_back", "unbenutzt zurück", &in.OutBack}, {"qty_gone", "ausgemustert", &in.OutGone}} {
			v, err := toolingStockQty(get(q.field), q.label)
			if err != nil && qtyErr == nil {
				qtyErr = tooling.At(tooling.StepOut, inField(q.field, err))
			} else if v != nil {
				*q.to = *v
			}
		}
	}
	if in.OutTo == tooling.ToRetire || in.OutTo == tooling.ToPropose || in.OutGone > 0 {
		in.RetireReasonID = get("retire_reason_id")
	}
	if in.ExpectUse == "" { // Einsatzstelle war leer: nichts kommt heraus
		in.Unplanned, in.OutTo, in.ReasonID, in.RetireReasonID, in.StorageID, in.FaultID = false, "", "", "", "", ""
	}
	for _, id := range []string{in.ExpectUse, in.In, in.ReasonID, in.RetireReasonID, in.StorageID, in.FaultID} {
		if id != "" && !bareUUIDRe.MatchString(id) {
			return in, errors.New("Ungültige Auswahl.")
		}
	}
	switch {
	case !bareUUIDRe.MatchString(in.PlaceID):
		return in, errors.New("Bitte eine Einsatzstelle wählen.")
	case len([]rune(in.Note)) > 2000:
		return in, inField("note", errors.New("Ein Text ist zu lang."))
	case in.Unplanned && in.ReasonID == "":
		return in, tooling.At(tooling.StepOut, inField("reason_id", errors.New("Bitte einen Grund für den außerplanmäßigen Wechsel wählen.")))
	case (in.OutTo == tooling.ToRetire || in.OutTo == tooling.ToPropose) && in.RetireReasonID == "":
		return in, tooling.At(tooling.StepOut, inField("retire_reason_id", errors.New("Bitte einen Grund für das Ausmustern wählen.")))
	}
	if qtyErr != nil {
		return in, qtyErr
	}
	var err error // in der Reihenfolge der Schritte
	if in.At, err = toolingWhen(f.Get("at"), f.Get("at0")); err != nil {
		return in, tooling.At(tooling.StepWhen, err)
	}
	if in.ExpectUse != "" {
		in.Taken = toolingTaken(f, "")
		if in.Values, err = toolingValues(f, "", false); err != nil {
			return in, tooling.At(tooling.StepRun, err)
		}
		if in.Inside, err = toolingInsideInput(f); err != nil {
			return in, tooling.At(tooling.StepRun, err)
		}
	}
	if get("nichts") == "1" {
		in.In, in.InPart, in.InNode = "", "", ""
	} else if in.InPart != "" {
		n, err := toolingStockQty(get("in_qty"), "Wie viele werden eingebaut?")
		if err == nil && (n == nil || *n == 0) {
			err = errors.New("Bitte angeben, wie viele eingebaut werden – eine Zahl größer als 0.")
		}
		if err != nil {
			return in, tooling.At(tooling.StepIn, inField("in_qty", err))
		}
		in.InQty = *n
	} else if in.In == "" {
		return in, tooling.At(tooling.StepIn, inField("rein", errors.New("Bitte ein Werkzeug zum Einbauen wählen oder „Nichts einbauen“ ankreuzen.")))
	}
	return in, nil
}

// toolingChangeAllowed: Recht an der Anlage und an beiden Werkzeugen, am Lagerort und an der Störung.
func (h *Handler) toolingChangeAllowed(r *http.Request, in tooling.ChangeInput) error {
	ctx := r.Context()
	infra, err := h.toolingPlaceInfra(ctx, in.PlaceID)
	if err != nil {
		return err
	}
	if infra == "" || !h.toolingAtInfra(r, permToolingChange, infra) {
		return errors.New("An dieser Einsatzstelle darfst du nicht wechseln.")
	}
	if in.InPart != "" && !h.canSeePart(r, in.InPart) {
		return tooling.At(tooling.StepIn, inField("rein", errors.New("Diese Kleinteile darfst du nicht einbauen.")))
	}
	if in.In != "" && !h.toolingCan(r, permToolingChange, in.In) {
		return tooling.At(tooling.StepIn, inField("rein", errors.New("Dieses Werkzeug darfst du nicht einbauen.")))
	}
	var out string // eingebautes Einzelwerkzeug
	if in.ExpectUse != "" {
		var part string
		var sharpenable bool
		err := h.db.QueryRow(ctx, `SELECT COALESCE(u.item_id::text, ''), COALESCE(u.part_id::text, ''), k.sharpenable FROM tooling_uses u JOIN tooling_places p ON p.id = u.place_id
			JOIN tooling_kinds k ON k.id = p.kind_id WHERE u.id = $1::uuid AND u.place_id = $2::uuid`, in.ExpectUse, in.PlaceID).Scan(&out, &part, &sharpenable)
		if errors.Is(err, pgx.ErrNoRows) {
			return tooling.ErrStale
		}
		if err != nil {
			return err
		}
		if out != "" && !h.toolingCan(r, permToolingChange, out) {
			return errors.New("Das eingebaute Werkzeug gehört zu einer anderen Abteilung. Du darfst es nicht ausbauen.")
		}
		if part != "" {
			if !h.canSeePart(r, part) {
				return errors.New("Die eingebauten Kleinteile gehören zu einer anderen Abteilung. Du darfst sie nicht ausbauen.")
			}
			if in.OutGone > 0 && sharpenable && !h.toolingAtInfra(r, permToolingRetire, infra) {
				return tooling.At(tooling.StepOut, inField("qty_gone", errors.New("Ausmustern darfst du nicht. Bitte die Teile als stumpf eintragen.")))
			}
		}
		if out != "" && in.OutTo == tooling.ToRetire && !h.toolingCan(r, permToolingRetire, out) {
			return tooling.At(tooling.StepOut, errors.New("Ausmustern darfst du nicht. Bitte „Ausmustern vorschlagen“ wählen."))
		}
	}
	if err := h.toolingInsideAllowed(r, in.Inside); err != nil {
		return tooling.At(tooling.StepRun, err)
	}
	for _, n := range in.Nodes {
		if err := h.toolingPartNodesAllowed(r, []tooling.PartNode{n}); err != nil {
			if n.Part == in.InPart && n.Node == in.InNode {
				return tooling.At(tooling.StepIn, inField("rein", err))
			}
			return tooling.At(tooling.StepOut, err)
		}
	}
	if in.StorageID != "" && out != "" { // bei Kleinteilen steht der Ort in in.Nodes
		if err := h.toolingNodeAllowed(r, permToolingChange, in.StorageID); err != nil {
			return tooling.At(tooling.StepOut, err)
		}
	}
	if in.FaultID != "" {
		return tooling.At(tooling.StepOut, h.toolingFaultOK(ctx, r, in.FaultID, infra))
	}
	return nil
}

// toolingChangeItems: beide Werkzeuge, die Messersätze in ihnen und die Kleinteile des Wechsels.
func (h *Handler) toolingChangeItems(ctx context.Context, in tooling.ChangeInput) (ids, parts []string, err error) {
	defer func() {
		for _, id := range slices.Clone(ids) {
			var c tooling.Content
			if err == nil {
				c, err = tooling.ContentOf(ctx, h.db, id)
			}
			ids = append(ids, toolingFilled(c.Set)...)
		}
	}()
	if in.In != "" {
		ids = append(ids, in.In)
	}
	if in.InPart != "" {
		parts = append(parts, in.InPart)
	}
	if in.ExpectUse == "" {
		return ids, parts, nil
	}
	var out, part string
	err = h.db.QueryRow(ctx, `SELECT COALESCE(item_id::text, ''), COALESCE(part_id::text, '') FROM tooling_uses WHERE id = $1::uuid`, in.ExpectUse).Scan(&out, &part)
	if errors.Is(err, pgx.ErrNoRows) {
		return ids, parts, tooling.ErrStale
	}
	if part != "" {
		parts = append(parts, part)
	}
	if out != "" {
		ids = append(ids, out)
	}
	return ids, parts, err
}

// toolingChangeBook liest das Formular und bucht den Wechsel – Assistent und Terminal. r trägt die Person, path die Seite.
// within prüft unter den Sperren der Buchung noch einmal, ob die Einsatzstelle zum Terminal gehört (PC: nil).
func (h *Handler) toolingChangeBook(r *http.Request, f url.Values, uid, path string, within func(context.Context, pgx.Tx) error) (tooling.ChangeInput, tooling.ChangeResult, error) {
	var res tooling.ChangeResult
	ctx := r.Context()
	in, err := toolingChangeInput(f, uid)
	if err != nil {
		return in, res, err
	}
	basis := toolingBasis{places: []string{in.PlaceID}, nodes: []string{in.StorageID}}
	if basis.items, basis.parts, err = h.toolingChangeItems(ctx, in); err != nil {
		return in, res, err
	}
	if len(basis.parts) > 0 {
		if within != nil { // Terminal
			return in, res, errToolingPartsTerminal
		}
		if err = tooling.ResolveParts(ctx, h.db, &in); err != nil {
			return in, res, err
		}
		for _, n := range in.Nodes {
			basis.nodes = append(basis.nodes, n.Node)
		}
	}
	allowed := func() error { return h.toolingChangeAllowed(r, in) }
	err = h.toolingBook(ctx, toolingOnce("tooling-change", path, uid, f.Get("once")), basis, allowed, func(tx pgx.Tx) error {
		var err error
		if within != nil {
			if err = within(ctx, tx); err != nil {
				return err
			}
		}
		res, err = tooling.Change(ctx, tx, in)
		return err
	})
	if err == nil {
		inventory.PublishBooked(res.Moves...)
	}
	return in, res, err
}

// ToolingChangeWeb: POST /werkzeuge/wechsel.
func (h *Handler) ToolingChangeWeb(w http.ResponseWriter, r *http.Request) {
	lang, uid := h.requestLang(r), getUser(r).ID
	if !h.toolingMay(r, permToolingChange) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	in, res, err := h.toolingChangeBook(r, f, uid, toolingChangeURL, nil)
	switch {
	case errors.Is(err, errBookDone): // doppelt abgesendet: der Wechsel steht schon
		http.Redirect(w, r, toolingChangeURL+"?fertig=1&stelle="+in.PlaceID+"&raus="+in.ExpectUse, http.StatusSeeOther)
	case errors.Is(err, tooling.ErrStale):
		h.toolingChangeRender(w, r, in.PlaceID, nil, err, http.StatusConflict)
	case err != nil:
		h.toolingChangeRender(w, r, f.Get("stelle"), f, err, http.StatusUnprocessableEntity)
	default:
		http.Redirect(w, r, toolingChangeURL+"?fertig=1&stelle="+in.PlaceID+"&raus="+res.OutUse, http.StatusSeeOther)
	}
}
