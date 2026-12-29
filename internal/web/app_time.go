package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/timetracking"
)

// Zeit von Hand in der PDH-App (docs/app-arbeiten-api.md), aufgebaut wie das Fenster „Zeit manuell erfassen“ im Web
// (pdh-time-manual.js); gebucht, geprüft und zurückgenommen wird über dieselben Handler.
//
//	GET  /api/app/v1/time/day?d=JJJJ-MM-TT        eigene Einträge, freie Zeiten, Vorschläge zum Bestätigen
//	GET  /api/app/v1/time/refs?q=                 Vorgänge zum Buchen (ohne q: die eigenen offenen)
//	GET  /api/app/v1/time/it-assets?q=            IT-Geräte
//	POST /api/app/v1/time/entries                 buchen
//	POST /api/app/v1/time/entries/{id}/remove     eigene Buchung zurücknehmen oder Vorschlag ablehnen
//	POST /api/app/v1/time/entries/{id}/confirm    Vorschlag bestätigen

const appStepTime = "time"

func (h *Handler) AppTimeDayAPI(w http.ResponseWriter, r *http.Request) {
	if h.appLibraryGate(w, r, h.appIsPerson) {
		appRelay(w, r, h.TimeDayWeb)
	}
}

// AppTimeRefsAPI: Vorgänge – nur Arten, für die das Gerät freigegeben ist.
func (h *Handler) AppTimeRefsAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appIsPerson) {
		return
	}
	c := appRun(h.TimeRefsWeb, r)
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	var in struct{ Data []timeRefOption }
	if err := json.Unmarshal(c.body.Bytes(), &in); err != nil {
		appUnavailable(w, err, "time", "", "app: vorgänge zum buchen")
		return
	}
	dev := appDevice(r)
	in.Data = slices.DeleteFunc(in.Data, func(o timeRefOption) bool { return !appKindAllowed(dev, o.Kind) })
	if in.Data == nil {
		in.Data = []timeRefOption{}
	}
	terminalJSON(w, http.StatusOK, map[string]any{"data": in.Data})
}

func (h *Handler) AppTimeAssetsAPI(w http.ResponseWriter, r *http.Request) {
	if h.appLibraryGate(w, r, h.appIsPerson) {
		appRelay(w, r, h.TimeITAssets)
	}
}

type appTimeInput struct {
	Start    string `json:"start"` // JJJJ-MM-TTTHH:MM
	End      string `json:"end"`
	Kind     string `json:"kind"` // ref | plant | it_asset | other
	RefType  string `json:"ref_type"`
	ID       string `json:"id"` // Vorgang, Anlage oder IT-Gerät
	Note     string `json:"note"`
	Activity string `json:"activity"`
}

// AppTimeAddAPI: POST …/time/entries → {"id","message"}. Eine Wiederholung liefert die schon gebuchte Zeile.
func (h *Handler) AppTimeAddAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appIsPerson) {
		return
	}
	if typ, id := appStepResult(r); typ == appStepTime {
		terminalJSON(w, http.StatusOK, map[string]any{"id": id, "message": ""})
		return
	}
	bad := func(msg string) { appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", msg) }
	var in appTimeInput
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBodyMax)).Decode(&in) != nil {
		bad("ungültige Daten")
		return
	}
	v := url.Values{"started_at": {in.Start}, "ended_at": {in.End}, "description": {strings.TrimSpace(in.Note)}, "activity_id": {in.Activity}}
	switch in.Kind {
	case "ref":
		if !timeRefKnown(in.RefType) || !bareUUIDRe.MatchString(in.ID) {
			bad("Bitte einen Vorgang wählen.")
			return
		}
		if !appKindAllowed(appDevice(r), in.RefType) {
			appJSONErr(w, http.StatusForbidden, "app_no_permission", "Dieses Gerät ist für die Vorgangsart nicht freigegeben.")
			return
		}
		v.Set("ref_type", in.RefType)
		v.Set("ref_id", in.ID)
		v.Set("ref_title", "1")
	case timetracking.TargetPlant:
		v.Set("target_kind", in.Kind)
		v.Set("infrastructure_id", in.ID)
	case timetracking.TargetITAsset:
		v.Set("target_kind", in.Kind)
		v.Set("it_asset_id", in.ID)
	case timetracking.TargetOther:
		v.Set("target_kind", in.Kind)
	default:
		bad("ungültige Daten")
		return
	}
	sub, done := appValuesRequest(r, v)
	defer done()
	c := appRun(h.TimeManualWeb, sub)
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	id := c.head.Get("X-PDH-Time-Id")
	appKeepOnce(r)
	appSetResult(r, appStepTime, id)
	terminalJSON(w, http.StatusOK, map[string]any{"id": id, "message": c.notice()})
}

// appOwnTime: gehört die Buchung der Person? found = es gibt sie noch. false, false, false = Antwort ist geschrieben.
func (h *Handler) appOwnTime(w http.ResponseWriter, r *http.Request) (found, ok bool) {
	if !h.appLibraryGate(w, r, h.appIsPerson) {
		return false, false
	}
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) {
		appLibraryNotFound(w)
		return false, false
	}
	var owner string
	switch err := h.db.QueryRow(r.Context(), `SELECT user_id::text FROM time_entries WHERE id = $1::uuid`, id).Scan(&owner); {
	case errors.Is(err, pgx.ErrNoRows):
		if appIsReplay(r) {
			return false, true
		}
		appLibraryNotFound(w)
		return false, false
	case err != nil:
		appUnavailable(w, err, "time", id, "app: zeit lesen")
		return false, false
	case owner != getUser(r).ID: // fremde Buchungen ändert die App nie, auch nicht mit dem Recht dazu
		appLibraryNotFound(w)
		return false, false
	}
	return true, true
}

func (h *Handler) AppTimeRemoveAPI(w http.ResponseWriter, r *http.Request) {
	h.appTimeChange(w, r, h.TimeDeleteWeb)
}

func (h *Handler) AppTimeConfirmAPI(w http.ResponseWriter, r *http.Request) {
	if appIsReplay(r) { // schon bestätigt
		terminalJSON(w, http.StatusOK, map[string]any{})
		return
	}
	h.appTimeChange(w, r, h.TimeConfirmWeb)
}

func (h *Handler) appTimeChange(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	found, ok := h.appOwnTime(w, r)
	if !ok {
		return
	}
	if found {
		sub, done := appValuesRequest(r, url.Values{})
		defer done()
		if c := appRun(next, sub); !c.ok() {
			appRelayErr(w, c)
			return
		}
		appKeepOnce(r)
	}
	terminalJSON(w, http.StatusOK, map[string]any{})
}
