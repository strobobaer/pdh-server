package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Assistent „Werkzeugwechsel“ (/werkzeuge/wechsel). Schritt 1 wählt die Einsatzstelle, danach steht
// alles in einem Formular; pdh-tooling.js zeigt es Schritt für Schritt, ohne Skript stehen alle Schritte untereinander.
// Das Formular schickt den gesehenen Einsatz mit (einsatz): Hat inzwischen jemand anderes gewechselt, wird nichts
// gebucht und der neue Stand gezeigt.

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
	Stock         []toolingItem
	ChangeReasons []partnerOption
	RetireReasons []partnerOption
	Storages      []partnerOption
	Faults        []partnerOption
	CanRetire     bool
	CanAddReason  bool
	F             url.Values
	Now, Once     string
	// Ergebnis
	Done     bool
	Removed  *toolingUseRow
	OutState string
	OutClass string
	Msg, Err string
}

// ToolingChangePage: GET /werkzeuge/wechsel?stelle=&anlage=&rein=.
func (h *Handler) ToolingChangePage(w http.ResponseWriter, r *http.Request) {
	h.toolingChangeRender(w, r, r.URL.Query().Get("stelle"), nil, "", http.StatusOK)
}

func (h *Handler) toolingChangeRender(w http.ResponseWriter, r *http.Request, placeID string, form url.Values, msg string, status int) {
	lang, ctx, q := h.requestLang(r), r.Context(), r.URL.Query()
	if !h.hasPerm(r, permToolingChange) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := toolingChangeData{BaseData: h.baseData(r, "tooling-change", "Werkzeugwechsel", tr(lang, "Werkzeuge")), Infra: q.Get("anlage"), In: q.Get("rein"),
		F: form, Err: msg, Now: toolingNow(), Once: newBookOnce()}
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplAktion, areaStd{None: true}, band)
	fail := func(err error) {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeugwechsel laden")
		http.Error(w, tr(lang, "Die Werkzeuge konnten gerade nicht geladen werden."), http.StatusInternalServerError)
	}
	all, places, err := h.toolingAll(r)
	if err != nil {
		fail(err)
		return
	}
	at := map[string]*toolingItem{}
	for i := range all {
		at[all[i].ID] = &all[i]
	}
	if d.InItem = at[d.In]; d.InItem == nil {
		d.In = ""
	}
	list, err := h.toolingPlaceRows(ctx, places, toolingVisibleIDs(all), `p.active OR u.id IS NOT NULL`)
	if err != nil {
		fail(err)
		return
	}
	var under map[string]bool
	if places.sees(d.Infra) {
		under, d.InfraLabel = infraSubtreeIDs(h.infraTreeFor(r), d.Infra), places.infraName(d.Infra)
	} else {
		d.Infra = ""
	}
	can := h.toolingInfraCheck(r, permToolingChange)
	for _, p := range list {
		if !can(p.InfraID) {
			continue
		}
		p.CanChange = true
		if p.ID == placeID {
			d.P = &p
		}
		if (under == nil || under[p.InfraID]) && (d.InItem == nil || d.InItem.KindID == p.KindID) {
			d.Places = append(d.Places, p)
		}
	}
	if d.P == nil && placeID != "" && d.Err == "" {
		d.Err = tr(lang, "An dieser Einsatzstelle darfst du nicht wechseln.")
	}
	if d.P == nil && placeID == "" && d.Infra != "" && len(d.Places) == 1 { // Hat die Anlage nur eine, entfällt die Frage
		d.P = &d.Places[0]
	}
	if d.P == nil {
		h.toolingRenderStatus(w, status, "tooling_change", d)
		return
	}
	if q.Get("fertig") == "1" && form == nil {
		d.Done, d.Msg = true, tr(lang, "Wechsel gespeichert.")
		h.toolingChangeResult(r, &d, places, at)
		h.toolingRenderStatus(w, status, "tooling_change", d)
		return
	}
	if d.P.ItemID != "" {
		d.Out = at[d.P.ItemID]
	}
	sight, err := h.stockScopeFor(r, permToolingChange)
	if err == nil {
		d.Stock, err = h.toolingItems(ctx, sight, `i.status = 'stock' AND i.kind_id = $2::uuid`, d.P.KindID)
	}
	if err != nil {
		fail(err)
		return
	}
	for i := range d.Stock {
		places.fill(&d.Stock[i])
	}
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
	} else {
		d.Now = d.F.Get("at0")
		if o := d.F.Get("once"); o != "" && len(o) <= bookOnceMaxLen {
			d.Once = o
		}
	}
	h.toolingRenderStatus(w, status, "tooling_change", d)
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
	in := tooling.ChangeInput{PlaceID: get("stelle"), ExpectUse: get("einsatz"), In: get("rein"), By: uid, Unplanned: get("warum") == "ausserplan",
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
		return in, errors.New("Ein Text ist zu lang.")
	case in.In == "" && get("nichts") != "1":
		return in, errors.New("Bitte ein Werkzeug zum Einbauen wählen oder „Nichts einbauen“ ankreuzen.")
	case in.Unplanned && in.ReasonID == "":
		return in, errors.New("Bitte einen Grund für den außerplanmäßigen Wechsel wählen.")
	case (in.OutTo == tooling.ToRetire || in.OutTo == tooling.ToPropose) && in.RetireReasonID == "":
		return in, errors.New("Bitte einen Grund für das Ausmustern wählen.")
	}
	if get("nichts") == "1" {
		in.In = ""
	}
	var err error
	if in.ExpectUse != "" {
		if in.Values, err = toolingValues(f, false); err != nil {
			return in, err
		}
	}
	in.At, err = toolingWhen(f.Get("at"), f.Get("at0"))
	return in, err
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
		return errors.New("Dieses Werkzeug darfst du nicht einbauen.")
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
			return errors.New("Ausmustern darfst du nicht. Bitte „Ausmustern vorschlagen“ wählen.")
		}
	}
	if in.StorageID != "" {
		ok, _, err := h.toolingStorageOK(r, permToolingChange, in.StorageID)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("Für diesen Lagerort fehlt dir das Recht.")
		}
	}
	if in.FaultID != "" {
		return h.toolingFaultOK(ctx, r, in.FaultID, infra)
	}
	return nil
}

// ToolingChangeWeb: POST /werkzeuge/wechsel.
func (h *Handler) ToolingChangeWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, uid := h.requestLang(r), r.Context(), getUser(r).ID
	if !h.hasPerm(r, permToolingChange) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	in, err := toolingChangeInput(f, uid)
	if err == nil {
		err = h.toolingChangeAllowed(r, in)
	}
	var res tooling.ChangeResult
	if err == nil {
		err = h.toolingTx(ctx, toolingOnce("tooling-change", toolingChangeURL, uid, f.Get("once")), func(tx pgx.Tx) error {
			res, err = tooling.Change(ctx, tx, in)
			return err
		})
	}
	switch {
	case errors.Is(err, errBookDone): // doppelt abgesendet: der Wechsel steht schon
		http.Redirect(w, r, toolingChangeURL+"?fertig=1&stelle="+in.PlaceID+"&raus="+in.ExpectUse, http.StatusSeeOther)
	case errors.Is(err, tooling.ErrStale):
		h.toolingChangeRender(w, r, in.PlaceID, f, toolingErr(lang, err), http.StatusConflict)
	case err != nil:
		h.toolingChangeRender(w, r, f.Get("stelle"), f, toolingErr(lang, err), http.StatusUnprocessableEntity)
	default:
		http.Redirect(w, r, toolingChangeURL+"?fertig=1&stelle="+in.PlaceID+"&raus="+res.OutUse, http.StatusSeeOther)
	}
}
