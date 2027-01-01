package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"pdh/internal/modules/maintenance"
)

// Wartung in der PDH-App unterbrechen und fortsetzen (docs/app-arbeiten-api.md, Abschnitt 3a). Geprüft und gebucht
// wird mit denselben Funktionen wie im PDH (maint_pause.go).
//
//	GET  /api/app/v1/work/maintenance/{id}/pause   Vorbelegung: Zeit, Stationen, Kollegen
//	POST /api/app/v1/work/maintenance/{id}/pause   unterbrechen {"start","minutes","colleagues","note","station_id","opened_at"}

const (
	appVia       = "app" // Herkunft eines Abschnitts und einer Unterbrechung aus der App
	appStepPause = "pause"
)

// appPauseGate: wie appWorkGate, aber nur für Wartungen.
func (h *Handler) appPauseGate(w http.ResponseWriter, r *http.Request) (id string, p appWorkPerms, ok bool) {
	kind, id, p, ok := h.appWorkGate(w, r)
	if ok && kind != "maintenance" {
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
		return "", p, false
	}
	return id, p, ok
}

// AppPauseInfoAPI: GET …/pause?opened=… – Vorschlag für das Fenster „Unterbrechen“.
func (h *Handler) AppPauseInfoAPI(w http.ResponseWriter, r *http.Request) {
	id, p, ok := h.appPauseGate(w, r)
	if !ok || !appWorkOpen(w, p) {
		return
	}
	c := appRun(h.MaintPauseInfoWeb, r)
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	var in struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(c.body.Bytes(), &in); err != nil || len(in.Data) == 0 {
		appUnavailable(w, errNoService, "maintenance", id, "app: unterbrechen laden")
		return
	}
	terminalJSON(w, http.StatusOK, in.Data)
}

// AppPauseAPI: POST …/pause – Zeit buchen, Notiz hinterlegen, der Auftrag bleibt offen. Die Einmal-Kennung ist X-PDH-Once.
func (h *Handler) AppPauseAPI(w http.ResponseWriter, r *http.Request) {
	id, p, ok := h.appPauseGate(w, r)
	if !ok {
		return
	}
	if appIsReplay(r) {
		if typ, _ := appStepResult(r); typ == appStepPause {
			terminalJSON(w, http.StatusOK, map[string]any{"replay": true, "message": "Schon gespeichert."})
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
	var in maintPauseRequest
	if err != nil || json.Unmarshal(body, &in) != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	in.Once = appOnce(r)
	if body, err = json.Marshal(in); err != nil {
		appUnavailable(w, err, "maintenance", id, "app: unterbrechen")
		return
	}
	sub, done := appSubRequest(r, "application/json", body)
	defer done()
	c := appRun(h.MaintPauseWeb, sub)
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	appKeepOnce(r)
	appSetResult(r, appStepPause, id)
	var out struct {
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	_ = json.Unmarshal(c.body.Bytes(), &out)
	h.crewNote(r.Context(), historyRef("maintenance"), id, "unterbrochen")
	if out.Data == nil {
		out.Data = map[string]any{}
	}
	out.Data["message"] = out.Message
	terminalJSON(w, http.StatusOK, out.Data)
}

// appRoundStation: eine Station des Rundgangs in der Einzelansicht.
type appRoundStation struct {
	ID    string `json:"id"`
	No    int    `json:"no"`
	Name  string `json:"name"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// appRoundStations: Stationen in der Reihenfolge des Rundgangs mit erfassten Punkten (Namen schon neutral).
func appRoundStations(steps []map[string]any) []appRoundStation {
	out := []appRoundStation{}
	at := map[string]int{}
	for _, s := range steps {
		id, _ := s["station_id"].(string)
		if id == "" {
			continue
		}
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			name, _ := s["station_name"].(string)
			out = append(out, appRoundStation{ID: id, No: i + 1, Name: name})
		}
		out[i].Total++
		if filled, _ := s["filled"].(bool); filled {
			out[i].Done++
		}
	}
	return out
}

// appAddRound ergänzt die Einzelansicht einer Wartung: Stationen, letzte Unterbrechung, wer gerade arbeitet.
// Ein Lesefehler lässt nur diese Angaben weg.
func (h *Handler) appAddRound(r *http.Request, out map[string]any, id string, steps []map[string]any) {
	out["stations"] = appRoundStations(steps)
	u := getUser(r)
	if h.maint == nil || u == nil {
		return
	}
	pause, working, err := h.maintHandover(r, id, u.ID)
	if err != nil {
		componentLog("app").Warn().Err(err).Str("vorgang", id).Msg("app: unterbrechung lesen")
		return
	}
	if working == nil {
		working = []maintWorkingView{}
	}
	out["pause"], out["sessions_open"] = pause, working
}

// appStationRounds: offene Rundgänge mit einer Station an dieser Anlage, die nicht schon in items stehen. Gezeigt wird
// nur, was die Person auch einzeln öffnen darf.
func (h *Handler) appStationRounds(r *http.Request, infraID string, items []map[string]any) ([]map[string]any, error) {
	out := []map[string]any{}
	if h.maint == nil || !appKindAllowed(appDevice(r), "maintenance") {
		return out, nil
	}
	ctx := r.Context()
	rounds, err := h.maint.Repo().StationRounds(ctx, []string{infraID})
	if err != nil || len(rounds) == 0 {
		return out, err
	}
	for _, it := range items {
		if it["type"] == "maintenance" {
			id, _ := it["id"].(string)
			delete(rounds, id)
		}
	}
	ids := make([]string, 0, len(rounds))
	for id := range rounds {
		p, err := h.appWorkCan(r, "maintenance", id)
		if err != nil {
			return nil, err
		}
		if p.Access == appWorkOK {
			ids = append(ids, id)
		}
	}
	return h.appRoundItems(ctx, infraID, ids, rounds)
}

func (h *Handler) appRoundItems(ctx context.Context, infraID string, ids []string, rounds map[string]maintenance.StationRound) ([]map[string]any, error) {
	out := []map[string]any{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, title, status::text, COALESCE(to_char(due_date, 'YYYY-MM-DD'), '') FROM maintenance_tasks
		WHERE id = ANY($1::uuid[]) ORDER BY due_date NULLS LAST, id LIMIT $2`, ids, assetOpenLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	paused := h.maintPaused(ctx, ids)
	for rows.Next() {
		var id, title, status, due string
		if err := rows.Scan(&id, &title, &status, &due); err != nil {
			return nil, err
		}
		it := map[string]any{"type": "maintenance", "id": id, "title": title, "status": status, "due": nil,
			"station_id": infraID, "station_no": 0, "station_count": len(rounds[id].Stations), "paused": false}
		if due != "" {
			it["due"] = due
		}
		for i, s := range rounds[id].Stations {
			if s == infraID {
				it["station_no"] = i + 1
				break
			}
		}
		if _, ok := paused[id]; ok {
			it["paused"] = true
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
