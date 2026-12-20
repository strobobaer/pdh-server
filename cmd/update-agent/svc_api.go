package main

// Zusatzdienste: Schnittstellen des Agenten – Stand und Prüfung (lesen), Aktualisieren und Haken (svc_job.go). Alle
// Routen liegen hinter a.authorized (main.go). Die Antworten enthalten nie Inhalte von Compose- oder .env-Dateien.

import (
	"encoding/json"
	"errors"
	"net/http"
)

// GET /v1/services/status (?kurz=1: nur Zahlen für den Wächter)
func (a *updateAgent) svcStatusHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	writeUpdateJSON(w, http.StatusOK, a.svcBuildStatus(ctx, r.URL.Query().Get("kurz") == "1"))
}

// POST /v1/services/check
func (a *updateAgent) svcCheckHandler(w http.ResponseWriter, r *http.Request) {
	if a.mode != "systemd" {
		cfdRefuse(w, http.StatusConflict, dockerNotAvailMsg)
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	hint, err := a.svcCheck(ctx, true)
	if err != nil {
		cfdRefuse(w, http.StatusBadGateway, svcErrText(err))
		return
	}
	resp := struct {
		svcStatusResp
		Hint string `json:"hint,omitempty"`
	}{a.svcBuildStatus(ctx, false), hint}
	writeUpdateJSON(w, http.StatusOK, resp)
}

// POST /v1/services/update {"service":"…","expect":"<angezeigtes Ziel>","confirm":bool,"by":"…"}
// Das Ziel bestimmt allein der Agent (aus seiner Erkennung); „expect“ dient nur dem Vergleich mit dem, was die Karte zeigte.
func (a *updateAgent) svcUpdateHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		Expect  string `json:"expect"`
		Confirm bool   `json:"confirm"`
		By      string `json:"by"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		cfdRefuse(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	by := svcSanitize(req.By)
	if len(by) > 64 {
		by = by[:64]
	}
	job, err := a.svcStart(ctx, svcUpdateReq{Service: req.Service, Expect: req.Expect, Confirm: req.Confirm, By: by})
	var nc *svcNeedConfirm
	var lb *lockBusyError
	switch {
	case errors.As(err, &nc):
		writeUpdateJSON(w, http.StatusConflict, map[string]any{"ok": false, "confirm": true, "error": nc.Reason})
	case errors.As(err, &lb):
		cfdRefuse(w, http.StatusConflict, lb.Msg)
	case err != nil:
		cfdRefuse(w, http.StatusBadRequest, svcErrText(err))
	default:
		writeUpdateJSON(w, http.StatusOK, map[string]any{"ok": true, "job": job})
	}
}

// POST /v1/services/config {"service":"…","with_pdh_update":bool} – der Haken „beim PDH-Update mit aktualisieren“.
func (a *updateAgent) svcConfigHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service string `json:"service"`
		With    *bool  `json:"with_pdh_update"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.With == nil || !svcSafeName(req.Service) {
		cfdRefuse(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	if err := a.svcAvailableForJob(ctx); err != nil {
		cfdRefuse(w, http.StatusBadRequest, svcErrText(err))
		return
	}
	svcs, err := a.svcDetect(ctx, false)
	if err != nil {
		cfdRefuse(w, http.StatusBadGateway, "Docker lässt sich nicht abfragen – bitte später erneut versuchen")
		return
	}
	for _, s := range svcs {
		if s.Key != req.Service {
			continue
		}
		if why := a.svcManaged(s); why != "" {
			cfdRefuse(w, http.StatusBadRequest, why)
			return
		}
		a.svcStateUpdate(func(st *svcState) { a.svcEntryOf(st, s.Key).Auto = *req.With })
		writeUpdateJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	cfdRefuse(w, http.StatusNotFound, "Dienst nicht gefunden")
}

// svcRoutes trägt die Routen ein (alle hinter a.authorized).
func (a *updateAgent) svcRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/services/status", a.authorized(http.HandlerFunc(a.svcStatusHandler)))
	mux.Handle("POST /v1/services/check", a.authorized(http.HandlerFunc(a.svcCheckHandler)))
	mux.Handle("POST /v1/services/update", a.authorized(http.HandlerFunc(a.svcUpdateHandler)))
	mux.Handle("POST /v1/services/config", a.authorized(http.HandlerFunc(a.svcConfigHandler)))
}
