package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/pkg/database"
)

// Abschluss-Assistent in der PDH-App (docs/app-arbeiten-api.md): dieselben Schritte wie im Web (completion.go).
//
//	GET  /api/app/v1/work/{type}/{id}/complete                 Angaben für den Assistenten samt vorgemerktem Material
//	POST /api/app/v1/work/{type}/{id}/complete                 speichern: Fertig, geht noch weiter oder Warten
//	GET  /api/app/v1/work/{type}/{id}/material                 Teile und Lagerorte für diesen Vorgang (?q= oder ?code=)
//	POST /api/app/v1/work/{type}/{id}/material                 reservieren {"part","place","qty"}
//	POST /api/app/v1/work/{type}/{id}/material/{item}/remove   Reservierung entfernen
//
// Zuerst gilt, was App und Gerät an dem Vorgang dürfen (appWorkCan), dann entscheidet der Handler der Weboberfläche.

const (
	appStepComplete = "complete"
	appStepReserve  = "reserve"
)

// appWorkGate: Vorgang aus der Adresse, sichtbar, offen und von der Person zu bearbeiten. false = Antwort ist geschrieben.
func (h *Handler) appWorkGate(w http.ResponseWriter, r *http.Request) (kind, id string, p appWorkPerms, ok bool) {
	kind = chi.URLParam(r, "type")
	id, err := h.appResolveID(r.Context(), kind, chi.URLParam(r, "id"))
	if err == nil {
		p, err = h.appWorkCan(r, kind, id)
	}
	if err != nil {
		appUnavailable(w, err, kind, id, "app: vorgang prüfen")
		return
	}
	if appWorkDenied(w, p) {
		return
	}
	appSetParam(r, "id", id)
	return kind, id, p, true
}

func appWorkOpen(w http.ResponseWriter, p appWorkPerms) bool {
	if p.Closed {
		appJSONErr(w, http.StatusConflict, "app_conflict", "Der Vorgang ist bereits abgeschlossen.")
		return false
	}
	if !p.Start && !p.Finish {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return false
	}
	return true
}

type appPendingPart struct {
	ID       string  `json:"id"`
	Name     string  `json:"part_name"`
	Number   string  `json:"part_number"`
	Place    string  `json:"storage_name"`
	Qty      float64 `json:"qty"`
	Reserved bool    `json:"reserved"`
}

// appPendingParts: das am Vorgang vorgemerkte Material (alle vier Module haben dieselben Felder).
func (h *Handler) appPendingParts(ctx context.Context, kind, id string) ([]appPendingPart, error) {
	var list any
	var err error
	if !h.completionService(kind) {
		return nil, errNoService
	}
	switch kind {
	case "ticket":
		list, err = h.tickets.GetPendingParts(ctx, id)
	case "fault":
		list, err = h.faults.GetPendingParts(ctx, id)
	case "task":
		list, err = h.tasks.GetPendingParts(ctx, id)
	case "maintenance":
		list, err = h.maint.GetPendingParts(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	out := []appPendingPart{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []appPendingPart{}
	}
	return out, nil
}

// AppCompleteInfoAPI: GET …/complete.
func (h *Handler) AppCompleteInfoAPI(w http.ResponseWriter, r *http.Request) {
	kind, id, p, ok := h.appWorkGate(w, r)
	if !ok || !appWorkOpen(w, p) {
		return
	}
	c := appRun(h.CompletionInfoWeb, r)
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	var in struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(c.body.Bytes(), &in); err != nil || in.Data == nil {
		appUnavailable(w, errors.New("assistent: antwort nicht lesbar"), kind, id, "app: assistent laden")
		return
	}
	// Die Checkliste führt die App in der Einzelansicht, Adressen der Weboberfläche braucht sie nicht
	for _, k := range []string{"checklist", "services", "parts_url", "Type", "Label", "Title", "Status"} {
		delete(in.Data, k)
	}
	if crew := crewOf(r.Context()); crew != nil { // wer am Team-Gerät dabei ist, wird nicht noch einmal angeboten
		if list, ok := in.Data["colleagues"].([]any); ok {
			in.Data["colleagues"] = slices.DeleteFunc(list, func(x any) bool {
				m, _ := x.(map[string]any)
				id, _ := m["id"].(string)
				return crew.has(id)
			})
		}
	}
	parts, err := h.appPendingParts(r.Context(), kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "app: material am vorgang")
		return
	}
	in.Data["parts"] = parts
	terminalJSON(w, http.StatusOK, in.Data)
}

// AppCompleteAPI: POST …/complete – Körper wie im Web, dazu "due" als Antwort auf die Rückfrage zu einem freien Tag
// ("keep" oder "use=JJJJ-MM-TT"). 200 = gespeichert; "warning": gespeichert, aber der Abschluss fehlt noch.
func (h *Handler) AppCompleteAPI(w http.ResponseWriter, r *http.Request) {
	kind, id, p, ok := h.appWorkGate(w, r)
	if !ok {
		return
	}
	if appIsReplay(r) {
		if typ, _ := appStepResult(r); typ == appStepComplete {
			terminalJSON(w, http.StatusOK, map[string]any{"closed": p.Closed, "replay": true, "message": "Schon gespeichert."})
			return
		}
		appJSONErr(w, http.StatusConflict, "app_conflict", "Es ist unklar, ob alles gespeichert wurde. Bitte den Vorgang ansehen und prüfen.")
		return
	}
	if !appWorkOpen(w, p) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, appBodyMax+1))
	if err == nil && len(body) > appBodyMax {
		appJSONErr(w, http.StatusRequestEntityTooLarge, "app_too_large", "app_too_large")
		return
	}
	var in completionRequest
	var extra struct {
		Due     string `json:"due"`
		OwnText bool   `json:"own_text"` // Team-Gerät: den Text zur Zeit trägt jede Person nach
	}
	if err != nil || json.Unmarshal(body, &in) != nil || json.Unmarshal(body, &extra) != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	if in.Finish && !p.Finish {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "Keine Berechtigung, diesen Vorgang abzuschließen.")
		return
	}
	in.Target = "" // Verschieben auf dem Board gibt es in der App nicht
	body, err = json.Marshal(in)
	if err != nil {
		appUnavailable(w, err, kind, id, "app: assistent speichern")
		return
	}
	if crew := crewOf(r.Context()); crew != nil {
		crew.OwnText = extra.OwnText
	}
	sub, done := appSubRequest(r, "application/json", body)
	defer done()
	sub.Header.Set(duedate.HeaderAnswer, extra.Due)
	c := appRun(h.CompletionWeb, sub)
	var out map[string]any
	_ = json.Unmarshal(c.body.Bytes(), &out)
	if ask, ok := out["free_day"]; ok && !c.ok() { // freier Tag als Wiedervorlage: erst nachfragen
		terminalJSON(w, http.StatusConflict, map[string]any{"error": c.text(), "code": "app_free_day", "free_day": ask})
		return
	}
	if others, ok := out["others_open"]; ok && !c.ok() { // andere arbeiten noch daran: nachfragen, dann mit close_others
		terminalJSON(w, http.StatusConflict, map[string]any{"error": c.text(), "code": "app_conflict", "others_open": others})
		return
	}
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	appKeepOnce(r)
	appSetResult(r, appStepComplete, id)
	what := "Arbeitsschritt erfasst"
	if closed, _ := out["closed"].(bool); closed {
		what = "abgeschlossen"
	}
	h.crewNote(r.Context(), historyRef(kind), id, what)
	delete(out, "success")
	delete(out, "logout_min")
	if check, ok := out["check"].(map[string]any); ok {
		delete(check, "successor_url") // Nachfolger anlegen geht am PC
	}
	terminalJSON(w, http.StatusOK, out)
}

// ── Material am Vorgang ─────────────────────────────────────────────────────

// AppWorkMaterialAPI: GET …/material?q=|code= – Auswahl wie im Assistenten am PC (record_material.go).
func (h *Handler) AppWorkMaterialAPI(w http.ResponseWriter, r *http.Request) {
	kind, id, p, ok := h.appWorkGate(w, r)
	if !ok || !appWorkOpen(w, p) {
		return
	}
	g, code, msg := h.materialGate(r, kind, id, MaterialPick)
	if code != 0 {
		appMaterialErr(w, code, msg)
		return
	}
	items := []BookPart{}
	if q, ok := materialQueryFrom(r.URL.Query().Get); ok {
		list, err := h.materialParts(g, q)
		if err != nil {
			appUnavailable(w, err, kind, id, "app: material suchen")
			return
		}
		items = list
	}
	terminalJSON(w, http.StatusOK, map[string]any{"items": items})
}

func appMaterialErr(w http.ResponseWriter, code int, msg string) {
	b, _ := json.Marshal(map[string]string{"error": msg})
	c := &appCapture{head: http.Header{}, code: code}
	c.body.Write(b)
	appRelayErr(w, c)
}

func (h *Handler) appPendingRespond(w http.ResponseWriter, r *http.Request, kind, id string) {
	parts, err := h.appPendingParts(r.Context(), kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "app: material am vorgang")
		return
	}
	terminalJSON(w, http.StatusOK, map[string]any{"parts": parts})
}

// AppWorkReserveAPI: POST …/material – reserviert sofort (die Menge geht vom Lagerort ab), wie am PC.
func (h *Handler) AppWorkReserveAPI(w http.ResponseWriter, r *http.Request) {
	kind, id, p, ok := h.appWorkGate(w, r)
	if !ok {
		return
	}
	if typ, _ := appStepResult(r); typ == appStepReserve {
		h.appPendingRespond(w, r, kind, id)
		return
	}
	if !appWorkOpen(w, p) {
		return
	}
	var in struct{ Part, Place, Qty string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBodyMax)).Decode(&in) != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	qty, err := parseQty(in.Qty)
	if err != nil || !(qty > 0) || math.IsInf(qty, 0) {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Bitte eine Menge größer als 0 eingeben.")
		return
	}
	if in.Part == "" || in.Place == "" {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "Bitte Ersatzteil und Lagerort wählen.")
		return
	}
	if code, msg := h.MaterialAllowed(kind)(r, id, in.Part, in.Place); code != 0 {
		appMaterialErr(w, code, msg)
		return
	}
	if !h.completionService(kind) {
		appUnavailable(w, errNoService, kind, id, "app: material reservieren")
		return
	}
	ctx, uid := context.WithoutCancel(inventory.OnceContext(r)), getUser(r).ID
	switch kind {
	case "ticket":
		_, err = h.tickets.AddPendingPart(ctx, id, &tickets.AddPendingPartInput{PartID: in.Part, StorageNodeID: in.Place, Qty: qty}, uid)
	case "fault":
		_, err = h.faults.AddPendingPart(ctx, id, &faults.AddPendingPartInput{PartID: in.Part, StorageNodeID: in.Place, Qty: qty}, uid)
	case "task":
		_, err = h.tasks.AddPendingPart(ctx, id, &tasks.AddPendingPartInput{PartID: in.Part, StorageNodeID: in.Place, Qty: qty}, uid)
	case "maintenance":
		_, err = h.maint.AddPendingPart(ctx, id, &maintenance.AddPendingPartInput{PartID: in.Part, StorageNodeID: in.Place, Qty: qty}, uid)
	}
	if err != nil {
		if database.Technical(err) {
			appKeepOnce(r) // unklar: mit derselben Kennung erneut, reserviert wird höchstens einmal (OnceContext)
			appUnavailable(w, err, kind, id, "app: material reservieren")
			return
		}
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", friendlyPartError(triggerError(err)))
		return
	}
	appKeepOnce(r)
	appSetResult(r, appStepReserve, id)
	h.appPendingRespond(w, r, kind, id)
}

// AppWorkUnreserveAPI: POST …/material/{item}/remove – Reservierung zurück ins Lager.
func (h *Handler) AppWorkUnreserveAPI(w http.ResponseWriter, r *http.Request) {
	kind, id, _, ok := h.appWorkGate(w, r)
	if !ok {
		return
	}
	item := chi.URLParam(r, "item")
	parts, err := h.appPendingParts(r.Context(), kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "app: material am vorgang")
		return
	}
	found := false
	for _, x := range parts {
		found = found || x.ID == item
	}
	if !found { // schon entfernt (auch bei einer Wiederholung): nur der Stand
		terminalJSON(w, http.StatusOK, map[string]any{"parts": parts})
		return
	}
	if code, msg := h.MaterialAllowed(kind)(r, id, "", ""); code != 0 {
		appMaterialErr(w, code, msg)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	switch kind {
	case "ticket":
		err = h.tickets.DeletePendingPart(ctx, id, item)
	case "fault":
		err = h.faults.DeletePendingPart(ctx, id, item)
	case "task":
		err = h.tasks.DeletePendingPart(ctx, id, item)
	case "maintenance":
		err = h.maint.DeletePendingPart(ctx, id, item)
	}
	if err != nil {
		if database.Technical(err) {
			appUnavailable(w, err, kind, id, "app: reservierung entfernen")
			return
		}
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", friendlyPartError(triggerError(err)))
		return
	}
	appKeepOnce(r)
	h.appPendingRespond(w, r, kind, id)
}
