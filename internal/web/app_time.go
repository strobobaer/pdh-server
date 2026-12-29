package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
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
	if !h.appLibraryGate(w, r, h.appIsPerson) {
		return
	}
	crew := crewOf(r.Context())
	if crew == nil {
		appRelay(w, r, h.TimeDayWeb)
		return
	}
	// Team-Gerät: der Tag der handelnden Person, dazu die belegten Zeiten der übrigen (ohne, womit sie belegt sind)
	var out map[string]any
	team := []map[string]any{}
	for _, u := range append([]*users.User{crew.member(crew.ActorID)}, crew.others()...) {
		c := appRun(h.TimeDayWeb, asMember(r, u))
		if !c.ok() {
			appRelayErr(w, c)
			return
		}
		if out == nil {
			if err := json.Unmarshal(c.body.Bytes(), &out); err != nil {
				appUnavailable(w, err, "time", "", "app: tag lesen")
				return
			}
			continue
		}
		var in struct{ Busy [][2]*int }
		if err := json.Unmarshal(c.body.Bytes(), &in); err != nil {
			appUnavailable(w, err, "time", "", "app: tag lesen")
			return
		}
		team = append(team, map[string]any{"id": u.ID, "name": crewName(u), "busy": in.Busy})
	}
	out["team"] = team
	terminalJSON(w, http.StatusOK, out)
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
	OwnText  bool   `json:"own_text"` // Team-Gerät: den Text trägt jede Person selbst nach
}

// AppTimeAddAPI: POST …/time/entries → {"id","message"}. Eine Wiederholung liefert die schon gebuchte Zeile.
func (h *Handler) AppTimeAddAPI(w http.ResponseWriter, r *http.Request) {
	if !h.appLibraryGate(w, r, h.appIsPerson) {
		return
	}
	if typ, id := appStepResult(r); typ == appStepTime {
		out := map[string]any{"id": id, "message": ""}
		if crew := crewOf(r.Context()); crew != nil {
			entries, err := h.appCrewEntries(r.Context(), crew, id)
			if err != nil {
				appUnavailable(w, err, "time", id, "app: zeiten des teams lesen")
				return
			}
			out["people"], out["entries"] = crewNames(crew.Members), entries
		}
		terminalJSON(w, http.StatusOK, out)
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
	if crew := crewOf(r.Context()); crew != nil {
		if crew.OwnText = in.OwnText; crew.OwnText {
			v.Set("description", "")
			if in.Kind == timetracking.TargetOther {
				v.Set("description", textOpenOther)
			}
		}
		h.appTimeAddCrew(w, r, crew, v)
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

// appTimeAddCrew bucht dieselbe Zeit für alle Gewählten, ganz oder gar nicht. Jede Buchung läuft wie die eigene der
// Person (ihre Rechte, ihre Überschneidungen) und gilt sofort. Zuerst wird für alle geprüft, damit die Antwort alle
// nennt, die in der Zeit schon gebucht haben.
func (h *Handler) appTimeAddCrew(w http.ResponseWriter, r *http.Request, crew *appCrew, v url.Values) {
	ctx := r.Context()
	start, err1 := parseDateTimeLocal(v.Get("started_at"))
	end, err2 := parseDateTimeLocal(v.Get("ended_at"))
	if err1 == nil && err2 == nil && end.After(start) {
		var clash []string
		for _, u := range crew.Members {
			err := h.timeWriter().Check(ctx, h.db, timecheck.Entry{UserID: u.ID, RefType: v.Get("ref_type"), RefID: v.Get("ref_id"), StartedAt: start, EndedAt: &end},
				timecheck.Opts{Mode: timecheck.Strict, ActorID: u.ID})
			if err == nil {
				continue
			}
			code, msg := h.timeFail(r, err)
			if code == http.StatusInternalServerError {
				appUnavailable(w, err, "time", "", "app: zeiten prüfen")
				return
			}
			clash = append(clash, crewName(u)+": "+msg)
		}
		if len(clash) > 0 {
			appJSONErr(w, http.StatusConflict, "app_conflict", strings.Join(clash, "\n")+"\nEs wurde für niemanden etwas gebucht.")
			return
		}
	}
	type booked struct {
		user *users.User
		id   string
	}
	var done []booked
	undo := func() {
		for _, b := range done {
			sub, end := appValuesRequest(asMember(r, b.user), url.Values{})
			sub = sub.WithContext(context.WithValue(sub.Context(), chi.RouteCtxKey, chi.NewRouteContext()))
			appSetParam(sub, "id", b.id)
			if c := appRun(h.TimeDeleteWeb, sub); !c.ok() {
				componentLog("app").Error().Int("status", c.code).Str("zeit", b.id).Msg("app: zeit des teams nicht zurückgenommen")
			}
			end()
		}
	}
	msg := ""
	for _, u := range append([]*users.User{crew.member(crew.ActorID)}, crew.others()...) {
		sub, end := appValuesRequest(asMember(r, u), v)
		c := appRun(h.TimeManualWeb, sub)
		end()
		if !c.ok() {
			undo()
			text := c.text()
			if text == "" || c.code >= http.StatusInternalServerError {
				appRelayErr(w, c)
				return
			}
			appMaterialErr(w, c.code, crewName(u)+": "+text+"\nEs wurde für niemanden etwas gebucht.")
			return
		}
		done = append(done, booked{u, c.head.Get("X-PDH-Time-Id")})
		if crew.OwnText {
			if err := timecheck.OpenText(ctx, h.db, done[len(done)-1].id); err != nil {
				undo()
				appUnavailable(w, err, "time", "", "app: text vormerken")
				return
			}
		}
		if n := c.notice(); n != "" && msg == "" {
			msg = n
		}
	}
	appKeepOnce(r)
	appSetResult(r, appStepTime, done[0].id)
	if ref := v.Get("ref_type"); ref != "" {
		h.crewNote(ctx, historyRef(ref), v.Get("ref_id"), "Zeit gebucht")
	}
	entries := make([]map[string]string, len(done)) // zum Zurücknehmen: jeder Eintrag als seine Person
	for i, b := range done {
		entries[i] = map[string]string{"id": b.id, "user": b.user.ID}
	}
	terminalJSON(w, http.StatusOK, map[string]any{"id": done[0].id, "message": msg, "people": crewNames(crew.Members), "entries": entries})
}

// appCrewEntries: nach einer verlorenen Antwort die Einträge aller Gewählten zur Buchung id. Zeiten einer Person
// überschneiden sich nie, deshalb gibt es je Person höchstens einen Eintrag mit genau diesem Beginn und Ende.
func (h *Handler) appCrewEntries(ctx context.Context, crew *appCrew, id string) ([]map[string]string, error) {
	ids := make([]string, len(crew.Members))
	for i, u := range crew.Members {
		ids[i] = u.ID
	}
	rows, err := h.db.Query(ctx, `SELECT t.id::text, t.user_id::text FROM time_entries t JOIN time_entries f ON f.id = $1::uuid
		WHERE t.user_id = ANY($2::uuid[]) AND t.started_at = f.started_at AND t.ended_at = f.ended_at AND t.created_at >= f.created_at
		ORDER BY t.id <> f.id, t.created_at`, id, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]string{}
	for rows.Next() {
		var e, u string
		if err := rows.Scan(&e, &u); err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"id": e, "user": u})
	}
	return out, rows.Err()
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
