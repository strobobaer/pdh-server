package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Rastermodus – Schreibwege (raster_layout.go, pdh-raster.js):
//   POST /ui/raster/{seite}        eigene Anordnung ({"blocks":[…]}) bzw. zurücksetzen ({"reset":true})
//   POST /ui/raster/{seite}/firm   Firmenvorgabe ({"action":"set","blocks":[…]} bzw. {"action":"reset"});
//                                  nur mit system.ui_defaults überall (Gate-Regel in perm_gate.go)
// Gespeichert werden nur bekannte Bausteine mit Lage im Raster; was die Seite zeigen darf,
// entscheidet beim Anzeigen rasterAvail (Rechte gehen immer vor).

const rasterMaxBody = 8 << 10

type rasterSaveReq struct {
	Blocks []rasterBlock `json:"blocks"`
	Reset  bool          `json:"reset"`
	Action string        `json:"action"`
}

// rasterSaveAllowed: angemeldete Person mit eigener Anmeldung – nicht der Systembenutzer am
// Terminal, nicht die Kurzsitzung am Leitstand.
func rasterSaveAllowed(r *http.Request) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && !u.IsSystemUser && !isBoardVisit(r)
}

// readRasterReq: JSON der Anfrage (höchstens 8 KB, höchstens 16 Bausteine) und die Seite.
func readRasterReq(w http.ResponseWriter, r *http.Request) (rasterSaveReq, string, bool) {
	var req rasterSaveReq
	key := rasterPageKey(chi.URLParam(r, "page"))
	if key == "" || key != chi.URLParam(r, "page") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "unbekannte Seite"})
		return req, "", false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, rasterMaxBody+1))
	if err != nil || len(body) > rasterMaxBody || json.Unmarshal(body, &req) != nil || len(req.Blocks) > 16 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anordnung"})
		return req, "", false
	}
	return req, key, true
}

// rasterSanitize: nur bekannte Bausteine, jeder einmal, im Raster gepackt; der Inhalt muss dabei
// sein (sonst ist die Anordnung ungültig).
func rasterSanitize(key string, list []rasterBlock) ([]rasterBlock, bool) {
	avail := rasterDefsFor(key)
	hasDetail := false
	for _, b := range list {
		if b.Key == "detail" || b.Key == "kopf" {
			hasDetail = true
		}
	}
	if !hasDetail {
		return nil, false
	}
	return rasterNormalize(rasterUpgrade(list, avail), avail), true
}

// RasterSaveWeb: POST /ui/raster/{page} – eigene Anordnung speichern bzw. zurücksetzen.
func (h *Handler) RasterSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !rasterSaveAllowed(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "nur mit eigener Anmeldung"})
		return
	}
	req, key, ok := readRasterReq(w, r)
	if !ok {
		return
	}
	var data []byte
	if !req.Reset {
		list, valid := rasterSanitize(key, req.Blocks)
		if !valid {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anordnung"})
			return
		}
		data, _ = json.Marshal(list)
	}
	if h.db == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	var err error
	if req.Reset {
		_, err = h.db.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, uid, rasterPagePrefix+key)
	} else {
		_, err = h.db.Exec(ctx, `INSERT INTO user_widget_layouts (user_id, page, widgets) VALUES ($1::uuid, $2, $3::jsonb)
			ON CONFLICT (user_id, page) DO UPDATE SET widgets = EXCLUDED.widgets, updated_at = now()`, uid, rasterPagePrefix+key, string(data))
	}
	if err != nil {
		componentLog("system").Error().Err(err).Str("user", uid).Str("seite", key).Msg("raster speichern")
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// RasterFirmWeb: POST /ui/raster/{page}/firm – Firmenvorgabe setzen (die eigene Anordnung der
// Person entfällt, sie folgt danach selbst der Vorgabe) bzw. entfernen. Nur mit
// system.ui_defaults überall; „wer und wann“ steht im Hinweis auf die Seitenvorlage.
func (h *Handler) RasterFirmWeb(w http.ResponseWriter, r *http.Request) {
	if !rasterSaveAllowed(r) || !h.hasPermEverywhere(r, permUIDefaults) {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "keine Berechtigung"})
		return
	}
	req, key, ok := readRasterReq(w, r)
	if !ok {
		return
	}
	if req.Action != "set" && req.Action != "reset" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anfrage"})
		return
	}
	var data []byte
	if req.Action == "set" {
		list, valid := rasterSanitize(key, req.Blocks)
		if !valid {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Anordnung"})
			return
		}
		data, _ = json.Marshal(list)
	}
	if h.db == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
		return
	}
	ctx, u := r.Context(), getUser(r)
	fail := func(err error) {
		componentLog("konfiguration").Error().Err(err).Str("seite", key).Str("aktion", req.Action).Msg("raster-vorgabe")
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "nicht gespeichert"})
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if req.Action == "reset" {
		_, err = tx.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, keyRasterDefault+key)
	} else {
		if _, err = tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, keyRasterDefault+key, string(data)); err == nil {
			_, err = tx.Exec(ctx, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2`, u.ID, rasterPagePrefix+key)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		fail(err)
		return
	}
	if err := h.setUIMeta(ctx, rasterMetaKey(key), strings.TrimSpace(u.FirstName+" "+u.LastName)); err != nil { // nur Auskunft
		componentLog("konfiguration").Warn().Err(err).Str("seite", key).Msg("raster-vorgabe: wer und wann")
	}
	componentLog("konfiguration").Info().Str("standard", "raster").Str("seite", key).Str("aktion", req.Action).Str("user", u.ID).Msg("standard für alle gesetzt")
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
