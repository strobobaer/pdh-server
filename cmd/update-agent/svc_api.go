package main

// Zusatzdienste: Schnittstellen des Agenten (Stand und Prüfung) – nur Lesen und Melden, nichts wird verändert. Alle
// Routen liegen hinter a.authorized (main.go). Die Antworten enthalten nie Inhalte von Compose- oder .env-Dateien.

import (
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

// svcRoutes trägt die Routen ein (alle hinter a.authorized).
func (a *updateAgent) svcRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/services/status", a.authorized(http.HandlerFunc(a.svcStatusHandler)))
	mux.Handle("POST /v1/services/check", a.authorized(http.HandlerFunc(a.svcCheckHandler)))
}
