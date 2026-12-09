package main

// Updates der Zusatzdienste: Schnittstellen des Agenten (Stand, Prüfung, Start, Zurück, Automatik). Alle Routen
// liegen hinter a.authorized (main.go). Die Antworten enthalten nie Inhalte von Compose- oder .env-Dateien.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pdh/internal/ha"
)

// Prune löscht die älteren Sicherungsordner eines Dienstes (die neuesten keep bleiben).
func (s svcShell) Prune(ctx context.Context, dir string, keep int) error {
	if !svcCleanAbs(dir) || keep < 1 {
		return errors.New("Ungültige Angabe")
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
	Auto    bool   `json:"auto"`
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

// POST /v1/services/auto {service, auto, by}: Schalter „automatisch im Wartungsfenster“.
func (a *updateAgent) svcAutoHandler(w http.ResponseWriter, r *http.Request) {
	var body svcStartBody
	if !cfdReadBody(w, r, &body) {
		return
	}
	if a.mode != "systemd" {
		cfdRefuse(w, http.StatusConflict, dockerNotAvailMsg)
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	svcs, err := a.svcDetect(ctx, false)
	if err != nil {
		cfdRefuse(w, http.StatusBadGateway, "Docker lässt sich nicht abfragen")
		return
	}
	s, ok := svcFind(svcs, strings.TrimSpace(body.Service))
	if !ok || s.Art == svcArtReportOn {
		cfdRefuse(w, http.StatusBadRequest, "Dieser Dienst wird vom PDH nicht aktualisiert")
		return
	}
	a.svcStateUpdate(func(st *svcState) {
		e := a.svcEntryOf(st, s.Key)
		e.Auto, e.AutoSet = body.Auto, true
	})
	writeUpdateJSON(w, http.StatusOK, map[string]any{"ok": true, "auto": body.Auto})
}

// svcRoutes trägt die Routen ein (alle hinter a.authorized).
func (a *updateAgent) svcRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/services/status", a.authorized(http.HandlerFunc(a.svcStatusHandler)))
	mux.Handle("POST /v1/services/check", a.authorized(http.HandlerFunc(a.svcCheckHandler)))
	mux.Handle("POST /v1/services/job/start", a.authorized(http.HandlerFunc(a.svcStartHandler)))
	mux.Handle("POST /v1/services/rollback", a.authorized(http.HandlerFunc(a.svcRollbackHandler)))
	mux.Handle("POST /v1/services/auto", a.authorized(http.HandlerFunc(a.svcAutoHandler)))
}

// ── Wartungsfenster ───────────────────────────────────────────────────────

// svcWindowEnd: Ende des Wartungsfensters. Die Einstellungen kennen nur „spätestens beginnen bis“ (Latest); das gilt
// hier als Ende, solange es noch aussteht, sonst gelten 3 Stunden ab jetzt.
func svcWindowEnd(w ha.Window, now time.Time) time.Time {
	if t, err := time.Parse("15:04", w.Latest); err == nil {
		end := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if end.After(now) {
			return end
		}
	}
	return now.Add(3 * time.Hour)
}

// svcWindowKick: im Wartungsfenster die fälligen Updates der Zusatzdienste nacheinander einspielen (im Hintergrund,
// damit die Schleife des Ausfallschutzes nicht blockiert).
func (a *updateAgent) svcWindowKick(w ha.Window) {
	if !a.svc.winRunning.CompareAndSwap(false, true) {
		return
	}
	deadline := svcWindowEnd(w, a.now())
	go func() {
		defer a.svc.winRunning.Store(false)
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		defer cancel()
		if res := a.svcWindowRun(ctx, deadline); res != "" {
			a.windowUpdate(func(s *windowState) {
				if s.LastResult != "" {
					s.LastResult += " · "
				}
				s.LastResult += res
			})
		}
	}()
}

// svcWindowRun: nur Dienste mit eingeschaltetem Schalter, nur Nebenversionen und Korrekturen, frühestens 3 Tage nach
// Erscheinen, nie eine als gescheitert vermerkte Version. Gibt eine Zusammenfassung zurück ("" = nichts getan).
func (a *updateAgent) svcWindowRun(ctx context.Context, deadline time.Time) string {
	if ok, _, _ := a.svcAvailable(ctx); !ok {
		return ""
	}
	if _, err := a.svcCheck(ctx, false); err != nil {
		a.svcLogOnce("Abfrage im Wartungsfenster fehlgeschlagen: " + svcErrText(err))
	}
	svcs, err := a.svcDetect(ctx, true)
	if err != nil {
		return ""
	}
	_, st := a.svcSnapshot()
	var done []string
	for _, s := range svcs {
		if ctx.Err() != nil {
			break
		}
		// Vor jedem einzelnen Auftrag neu prüfen: Fenster noch offen (Restzeit), Schalter des Dienstes noch an.
		if deadline.Sub(a.now()) < svcWinMinLeft {
			a.svcLogOnce("Zusatzdienste im Wartungsfenster ausgelassen: das Fenster endet bald")
			break
		}
		_, st = a.svcSnapshot()
		e := st.Services[s.Key]
		if s.Art == svcArtReportOn || !svcAutoOn(e, s.Art) || !s.C.Running {
			continue
		}
		v := a.svcView(s, e, svcJob{})
		if v.AutoTarget == "" || v.Waiting || (v.Failed != nil && v.Failed.Version == v.AutoTarget) {
			continue
		}
		j, js, release, err := a.svcPrepare(ctx, svcStartReq{Kind: svcKindUpdate, Service: s.Key, Version: v.AutoTarget, By: "Wartungsfenster", Source: srcWindow, Deadline: deadline})
		if err != nil {
			var lb *lockBusyError
			if errors.As(err, &lb) {
				a.svcLogOnce("Zusatzdienste im Wartungsfenster ausgelassen: " + lb.Msg)
				break
			}
			continue
		}
		a.svcRun(j, js, release)
		fin, _ := a.svcSnapshot()
		done = append(done, s.Title+" "+fin.From+" → "+fin.To+": "+fin.Outcome)
		_, st = a.svcSnapshot()
	}
	if len(done) == 0 {
		return ""
	}
	return "Zusatzdienste: " + strings.Join(done, "; ")
}
