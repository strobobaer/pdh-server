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
	Infra, InfraLabel string
	In                string // vorgewähltes Werkzeug (rein=)
	InItem            *toolingItem
	// Schritte 2 bis 5
	P             *toolingPlaceRow
	Out           *toolingItem // sichtbares eingebautes Werkzeug
	Stamp         string       // Stand des laufenden Einsatzes (tooling.UseStamp)
	Units         []toolingUnitView
	OutOnly       string // Hinweis: hier lässt sich nur noch ausbauen
	Step          string // Schritt mit dem Fehler (tooling.StepOf)
	Stock         []toolingItem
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
	can := h.toolingInfraCheck(r, permToolingChange)
	for _, p := range list {
		if !p.Usable() || (d.in != nil && !d.in(p.InfraID)) || !can(p.InfraID) {
			continue
		}
		p.CanChange = true
		if p.ID == placeID {
			d.P = &p
		}
		if (under == nil || under[p.InfraID]) && (d.InItem == nil || (d.InItem.KindID == p.KindID && !p.Gone && p.Active)) {
			d.Places = append(d.Places, p)
		}
	}
	if d.P == nil && placeID != "" && d.Err == "" {
		d.Err = tr(lang, "An dieser Einsatzstelle darfst du nicht wechseln.")
		if d.in != nil {
			d.Err = "An dieser Einsatzstelle darfst du hier nicht wechseln, oder sie gehört nicht zu diesem Terminal."
		}
	}
	if d.P == nil && placeID == "" && d.Err == "" && (d.Infra != "" || d.in != nil) && len(d.Places) == 1 { // Hat die Anlage (das Terminal) nur eine, entfällt die Frage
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
	if d.P.UseID != "" {
		if d.Stamp, err = tooling.UseStamp(ctx, h.db, d.P.UseID); err != nil {
			return status, err
		}
	}
	if d.F != nil && (d.F.Get("einsatz") != d.P.UseID || d.F.Get("stand") != d.Stamp) { // die Eingaben gehören zu einem alten Stand
		d.F, d.Step, d.ErrField, d.Err, status = nil, "", "", tr(lang, plainErr(tooling.ErrStale)), http.StatusConflict
	}
	switch {
	case d.P.Gone:
		d.OutOnly = tr(lang, "Die Anlage ist stillgelegt. Das Werkzeug lässt sich hier nur noch ausbauen.")
	case !d.P.Active:
		d.OutOnly = tr(lang, "Die Einsatzstelle ist stillgelegt. Das Werkzeug lässt sich hier nur noch ausbauen.")
	}
	sight, err := h.stockScopeFor(r, permToolingChange)
	if err == nil && d.OutOnly == "" {
		d.Stock, err = h.toolingItems(ctx, sight, `i.status = 'stock' AND i.kind_id = $2::uuid`, d.P.KindID)
	}
	if err != nil {
		return status, err
	}
	d.Stock = slices.DeleteFunc(d.Stock, func(t toolingItem) bool { return at[t.ID] == nil }) // nur, was sie auch lesen darf
	for i := range d.Stock {
		places.fill(&d.Stock[i])
	}
	d.Clock = toolingNow()
	d.ChangeReasons, d.RetireReasons = toolingReasonOptions(h, ctx, "change"), toolingReasonOptions(h, ctx, "retire")
	d.Storages, d.CanAddReason = places.storages, h.toolingKindEverywhere(r)
	d.CanRetire = d.Out != nil && h.toolingCan(r, permToolingRetire, d.Out.ID)
	d.Faults = h.toolingFaults(r, d.P.InfraID)
	if d.F == nil {
		d.F = url.Values{"rein": {d.In}, "ziel": {tooling.ToWaiting}, "at": {d.Now}}
		if d.Out != nil {
			d.F.Set("storage_node_id", d.Out.StorageID)
			if !d.Out.Sharpenable {
				d.F.Set("ziel", tooling.ToStock)
			}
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
	if d.Out != nil {
		when, err := toolingWhen(d.F.Get("at"), d.Now)
		if err != nil {
			when = time.Now()
		}
		dues, err := h.toolingDues(ctx, lang, when, `u.id = $2::uuid`, d.P.UseID)
		if err != nil {
			return status, err
		}
		d.Units = dues[d.P.UseID].Units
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
	var infra, use, item string
	err = h.db.QueryRow(ctx, `SELECT u.infrastructure_id::text, u.id::text, COALESCE(u.item_id::text, '') FROM tooling_uses u
		WHERE u.place_id = $1::uuid AND u.ended_at IS NULL AND u.voided_at IS NULL AND u.parent_use_id IS NULL`, place).Scan(&infra, &use, &item)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (item == "" || !h.toolingAtInfra(r, permToolingChange, infra) || !h.toolingCan(r, permToolingChange, item))) {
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
	if len(uses) == 1 && at[uses[0].ItemID] != nil {
		d.Removed = &uses[0]
		t := at[uses[0].ItemID]
		d.OutState, d.OutClass = t.StateLabel(), t.StateClass()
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
	if in.OutTo == tooling.ToRetire || in.OutTo == tooling.ToPropose {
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
	var err error // in der Reihenfolge der Schritte
	if in.At, err = toolingWhen(f.Get("at"), f.Get("at0")); err != nil {
		return in, tooling.At(tooling.StepWhen, err)
	}
	if in.ExpectUse != "" {
		in.Taken = toolingTaken(f)
		if in.Values, err = toolingValues(f, false); err != nil {
			return in, tooling.At(tooling.StepRun, err)
		}
	}
	if get("nichts") == "1" {
		in.In = ""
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
	if in.In != "" && !h.toolingCan(r, permToolingChange, in.In) {
		return tooling.At(tooling.StepIn, inField("rein", errors.New("Dieses Werkzeug darfst du nicht einbauen.")))
	}
	if in.ExpectUse != "" {
		var out string
		err := h.db.QueryRow(ctx, `SELECT COALESCE(item_id::text, '') FROM tooling_uses WHERE id = $1::uuid AND place_id = $2::uuid`, in.ExpectUse, in.PlaceID).Scan(&out)
		if errors.Is(err, pgx.ErrNoRows) {
			return tooling.ErrStale
		}
		if err != nil {
			return err
		}
		if out != "" && !h.toolingCan(r, permToolingChange, out) {
			return errors.New("Das eingebaute Werkzeug gehört zu einer anderen Abteilung. Du darfst es nicht ausbauen.")
		}
		if in.OutTo == tooling.ToRetire && !h.toolingCan(r, permToolingRetire, out) {
			return tooling.At(tooling.StepOut, errors.New("Ausmustern darfst du nicht. Bitte „Ausmustern vorschlagen“ wählen."))
		}
	}
	if err := h.toolingNodeAllowed(r, permToolingChange, in.StorageID); err != nil {
		return tooling.At(tooling.StepOut, err)
	}
	if in.FaultID != "" {
		return tooling.At(tooling.StepOut, h.toolingFaultOK(ctx, r, in.FaultID, infra))
	}
	return nil
}

// toolingChangeItems: beide Werkzeuge des Wechsels.
func (h *Handler) toolingChangeItems(ctx context.Context, in tooling.ChangeInput) (ids []string, err error) {
	if in.In != "" {
		ids = append(ids, in.In)
	}
	if in.ExpectUse == "" {
		return ids, nil
	}
	var out string
	err = h.db.QueryRow(ctx, `SELECT COALESCE(item_id::text, '') FROM tooling_uses WHERE id = $1::uuid`, in.ExpectUse).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return ids, tooling.ErrStale
	}
	return append(ids, out), err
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
	if basis.items, err = h.toolingChangeItems(ctx, in); err != nil {
		return in, res, err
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
