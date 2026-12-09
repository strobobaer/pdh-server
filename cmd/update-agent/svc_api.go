package main

// Updates der Zusatzdienste: Schnittstellen des Agenten (Stand, Prüfung, Start, Zurück). Alle Routen
// liegen hinter a.authorized (main.go). Die Antworten enthalten nie Inhalte von Compose- oder .env-Dateien.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// Prune löscht die älteren Sicherungsordner eines Dienstes (die neuesten keep bleiben).
func (s svcShell) Prune(ctx context.Context, dir string, keep int) error {
	if !svcCleanAbs(dir) || keep < 1 {
		return svcFixed("Ungültige Angabe")
	}
	_, err := s.out(ctx, `set -e
cd "$SVC_DIR" 2>/dev/null || exit 0
ls -1dt -- */ 2>/dev/null | tail -n +$((SVC_KEEP+1)) | while IFS= read -r d; do rm -rf -- "$d"; done`,
		map[string]string{"SVC_DIR": dir, "SVC_KEEP": strconv.Itoa(keep)}, nil)
	return err
}

type svcStartBody struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Force   bool   `json:"force"`
	Token   string `json:"token"` // Einmal-Token aus der Rückfrage des Agenten (ohne gültiges Token gilt force nicht)
	By      string `json:"by"`
}

// GET /v1/services/status (?kurz=1: nur Zahlen und Warnungen für den Wächter)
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

func (a *updateAgent) svcStartKind(w http.ResponseWriter, r *http.Request, kind string) {
	var body svcStartBody
	if !cfdReadBody(w, r, &body) {
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	by := cfdCleanBy(body.By)
	j, err := a.svcStart(ctx, svcStartReq{Kind: kind, Service: strings.TrimSpace(body.Service), Version: strings.TrimSpace(body.Version),
		By: by, Source: srcButton, Force: body.Force, Token: strings.TrimSpace(body.Token)})
	var nc *svcNeedConfirm
	var lb *lockBusyError
	switch {
	case errors.As(err, &nc):
		writeUpdateJSON(w, http.StatusConflict, map[string]any{"ok": false, "confirm": true, "error": nc.Reason, "token": nc.Token})
	case errors.As(err, &lb):
		cfdRefuse(w, http.StatusLocked, lb.Msg)
	case errors.Is(err, errSvcTarget), errors.Is(err, errSvcNoPrev):
		cfdRefuse(w, http.StatusConflict, err.Error())
	case err != nil:
		cfdRefuse(w, http.StatusBadRequest, svcErrText(err))
	default:
		writeUpdateJSON(w, http.StatusOK, map[string]any{"ok": true, "job": svcJobViewOf(j, j.Service)})
	}
}

// POST /v1/services/job/start {service, version, force, by}
func (a *updateAgent) svcStartHandler(w http.ResponseWriter, r *http.Request) {
	a.svcStartKind(w, r, svcKindUpdate)
}

// POST /v1/services/rollback {service, version, force, by}
func (a *updateAgent) svcRollbackHandler(w http.ResponseWriter, r *http.Request) {
	a.svcStartKind(w, r, svcKindRollback)
}

// svcRoutes trägt die Routen ein (alle hinter a.authorized).
func (a *updateAgent) svcRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/services/status", a.authorized(http.HandlerFunc(a.svcStatusHandler)))
	mux.Handle("POST /v1/services/check", a.authorized(http.HandlerFunc(a.svcCheckHandler)))
	mux.Handle("POST /v1/services/job/start", a.authorized(http.HandlerFunc(a.svcStartHandler)))
	mux.Handle("POST /v1/services/rollback", a.authorized(http.HandlerFunc(a.svcRollbackHandler)))
}
