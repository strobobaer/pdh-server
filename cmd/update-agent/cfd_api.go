package main

// cloudflared-Update: Schnittstellen des Agenten (Stand, Prüfung, Start, Zurück, Neustart, Abbruch). Alle
// Routen liegen hinter a.authorized (main.go). Die Antworten kennen nie ein Tunnel-Token: der Agent liest es
// nicht, und was er ins Protokoll schreibt, läuft über cfdRedact.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	cfdCheckMin     = 60 * time.Second // frühestens so lange nach der letzten GitHub-Abfrage wieder fragen
	cfdCheckRetry   = 15 * time.Second // nach einem Fehler
	cfdStatCacheTTL = 5 * time.Second  // Erkennung und Tunnel-Stand (außer während eines Auftrags)
	cfdJustChecked  = "Gerade erst geprüft"
	cfdByMax        = 64
	// Die Start-Routen fragen ggf. GitHub (20 s je Abfrage, bis zu zwei), den Tunnel (bis 4 s) und das
	// Programm des Dienstes (10 s). Der Server hat WriteTimeout 60 s (main.go); diese Routen verlängern ihre
	// Schreibfrist selbst, die Anfrage endet dann spätestens nach cfdHandlerCtx.
	cfdHandlerCtx   = 90 * time.Second
	cfdHandlerWrite = 100 * time.Second
	cfdReleasesMax  = 5
)

type cfdReleaseView struct {
	Version   string    `json:"version"`
	Published time.Time `json:"published"`
}

type cfdJobView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Step      string    `json:"step"`
	StepText  string    `json:"step_text"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Abortable bool      `json:"abortable"`
	StartedAt time.Time `json:"started_at"`
	StepAt    time.Time `json:"step_at"`
}

// Namen der JSON-Felder: dieselben nutzt cfdAgentStatus im PDH.
type cfdStatusResp struct {
	OK                bool             `json:"ok"`
	Available         bool             `json:"available"`
	Cluster           bool             `json:"cluster"`
	Docker            bool             `json:"docker"`
	Reason            string           `json:"reason"`
	Art               string           `json:"art"`
	ArtText           string           `json:"art_text"`
	Installed         string           `json:"installed"`
	Running           string           `json:"running"`
	Held              bool             `json:"held"`
	HeldByPDH         bool             `json:"held_by_pdh"`
	SelfUpdate        bool             `json:"self_update"`
	NoAutoupdate      *bool            `json:"no_autoupdate"`
	ForeignBinary     bool             `json:"foreign_binary"`
	Service           cfdService       `json:"service"`
	Tunnel            cfdTunnel        `json:"tunnel"`
	Releases          []cfdReleaseView `json:"releases"`
	Latest            string           `json:"latest"`
	LatestAt          time.Time        `json:"latest_at"`
	Newer             bool             `json:"newer"`
	CheckedAt         time.Time        `json:"checked_at"`
	CheckErr          string           `json:"check_err"`
	Previous          string           `json:"previous"`
	PreviousEmergency bool             `json:"previous_emergency"`
	Failed            []cfdFailed      `json:"failed"`
	Job               *cfdJobView      `json:"job"`
	LastRun           *cfdLastRun      `json:"last_run"`
	Broken            bool             `json:"broken"`
	ConsoleCmd        string           `json:"console_cmd"`
}

var cfdStepTexts = map[string]string{
	cfdStepFetch:     "Lade und prüfe die Datei",
	cfdStepInstall:   "Einspielen",
	cfdStepRestart:   "Tunnel startet neu",
	cfdStepCheck:     "Prüfe Verbindungen",
	cfdStepRbInstall: "Stelle die vorige Version wieder her",
	cfdStepRbRestart: "Stelle die vorige Version wieder her",
	cfdStepRbCheck:   "Stelle die vorige Version wieder her",
}

func cfdJobViewOf(j cfdJob) *cfdJobView {
	if !j.open() {
		return nil
	}
	return &cfdJobView{ID: j.ID, Kind: j.Kind, Step: j.Step, StepText: cfdStepTexts[j.Step], From: j.From, To: j.To,
		Abortable: j.Step == cfdStepFetch && j.AbortedBy == "", StartedAt: j.StartedAt, StepAt: j.StepAt}
}

// cfdBrokenNow: der letzte Lauf endete „gestört“ oder „unklar“ und der Tunnel ist jetzt nicht wieder in Ordnung.
// Ist der Tunnel nicht auswertbar (Stand unbekannt oder nicht eindeutig), genügt ein aktiver Dienst (wie
// ServiceOnly beim Auftrag); sonst müssen Dienst aktiv, Tunnel bereit und mindestens eine Verbindung da sein.
func cfdBrokenNow(lr *cfdLastRun, svc cfdService, t cfdTunnel) bool {
	if lr == nil || (lr.Outcome != cfdOutBroken && lr.Outcome != cfdOutUnclear) {
		return false
	}
	if !t.Known || t.Ambiguous {
		return !svc.Active
	}
	return !(svc.Active && t.Ready && t.Connections >= 1)
}

// cfdBrokenEval bewertet „gestört“ und merkt den Wert. Scheitert die Abfrage des Dienstes selbst (svcErr), bleibt
// es beim letzten bekannten Wert (ohne Vorwert false): kein Fehlalarm bei einem Hänger von systemctl.
func (a *updateAgent) cfdBrokenEval(lr *cfdLastRun, svc cfdService, svcErr bool, t cfdTunnel) bool {
	if lr == nil || (lr.Outcome != cfdOutBroken && lr.Outcome != cfdOutUnclear) {
		a.cfd.lastBroken.Store(false)
		return false
	}
	if svcErr {
		return a.cfd.lastBroken.Load()
	}
	b := cfdBrokenNow(lr, svc, t)
	a.cfd.lastBroken.Store(b)
	return b
}

// cfdStat: gemeinsamer Stand von Erkennung, Dienst und Tunnel (höchstens alle cfdStatCacheTTL neu).
type cfdStat struct {
	At      time.Time
	Inst    cfdInstall
	Svc     cfdService
	Tunnel  cfdTunnel
	Foreign bool
	SvcErr  bool // der Dienst ließ sich nicht abfragen
}

func (a *updateAgent) cfdStatRefresh(ctx context.Context, fresh bool) cfdStat {
	a.cfd.statMu.Lock()
	defer a.cfd.statMu.Unlock()
	now := a.now()
	if s := a.cfd.stat; !fresh && !s.At.IsZero() && now.Sub(s.At) >= 0 && now.Sub(s.At) < cfdStatCacheTTL {
		return s
	}
	s := cfdStat{At: now, Inst: a.cfdDetect(ctx)}
	if svc, err := a.cfdServiceState(ctx); err == nil {
		s.Svc = svc
	} else {
		s.SvcErr = true
	}
	if s.Svc.Active || s.Svc.Activating {
		s.Tunnel = a.cfdProbeTunnel(ctx, s.Svc)
		if s.Svc.MainPID > 0 {
			if known, ok := a.cfdServiceUsesKnownBinary(s.Svc, s.Inst); ok && !known {
				s.Foreign = true
			}
		}
	}
	a.cfd.stat = s
	return s
}

// cfdPreviousFor: die vorige Version, wenn sie für „Zurück“ taugt (wie in startCfdJob; hier nur ein Blick auf die
// Datei, das Prüfen des Hashs folgt beim Start).
func cfdPreviousFor(inst cfdInstall, st cfdState) (version string, emergency bool) {
	_, fkind, _ := cfdAssetOf(inst.Art, inst.Arch)
	prev := st.Previous
	if prev.Path == "" || !cfdValidVersion(prev.Version) || prev.Version == inst.Version || st.Current.Version != inst.Version ||
		!(prev.Emergency || prev.Kind == fkind) {
		return "", false
	}
	if fi, err := os.Lstat(prev.Path); err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	return prev.Version, prev.Emergency
}

// cfdBuildStatus baut den Stand. short (Wächter): nur Auftrag, letzter Lauf, „gestört“ und Konsolenbefehl; Befehle
// laufen nur, wenn der letzte Lauf gestört oder unklar endete (dann Dienst und Tunnel, um „gestört“ zu bestimmen).
func (a *updateAgent) cfdBuildStatus(ctx context.Context, short bool) cfdStatusResp {
	j, st := a.cfdSnapshot()
	r := cfdStatusResp{OK: true, Releases: []cfdReleaseView{}, Failed: append([]cfdFailed{}, st.Failed...),
		Job: cfdJobViewOf(j), LastRun: st.LastRun, CheckedAt: st.CheckedAt, CheckErr: st.CheckErr}
	br := st.brokenRecord()
	if br != nil {
		r.ConsoleCmd = br.ConsoleCmd
	} else if st.LastRun != nil {
		r.ConsoleCmd = st.LastRun.ConsoleCmd
	}
	if a.mode != "systemd" {
		r.Docker, r.Reason = true, dockerNotAvailMsg
		return r
	}
	bad := br != nil
	if short {
		if bad {
			var svc cfdService
			svcErr := false
			var tn cfdTunnel
			if s, err := a.cfdServiceState(ctx); err == nil {
				svc = s
				if s.Active || s.Activating {
					tn = a.cfdProbeTunnel(ctx, s)
				}
			} else {
				svcErr = true
			}
			r.Broken = a.cfdBrokenEval(br, svc, svcErr, tn)
		}
		return r
	}

	ok, reason, cluster := a.cfdAvailable(ctx)
	r.Available, r.Reason, r.Cluster = ok, reason, cluster
	s := a.cfdStatRefresh(ctx, j.open())
	inst := s.Inst
	r.Art, r.ArtText, r.Installed = inst.Art, inst.ArtText, inst.Version
	r.Held, r.HeldByPDH = inst.Held, inst.Held && st.Held
	if ok {
		if msg := cfdRefusal(inst); msg != "" {
			r.Available, r.Reason = false, msg
		}
	}
	r.SelfUpdate = inst.Art == cfdArtBinary && s.Svc.UpdateTimer
	r.Service, r.Tunnel = s.Svc, s.Tunnel
	r.Running, r.NoAutoupdate, r.ForeignBinary = s.Tunnel.Running, s.Tunnel.NoAutoupdate, s.Foreign

	rels := st.Releases
	if asset, _, aok := cfdAssetOf(inst.Art, inst.Arch); aok {
		rels = cfdWithAsset(rels, asset)
	}
	for i, rel := range rels {
		if i >= cfdReleasesMax {
			break
		}
		r.Releases = append(r.Releases, cfdReleaseView{Version: rel.Version, Published: rel.Published})
	}
	if len(rels) > 0 {
		r.Latest, r.LatestAt = rels[0].Version, rels[0].Published
		r.Newer = inst.Version != "" && cfdValidVersion(r.Latest) && a.cfdLess(ctx, inst.Version, r.Latest)
	}
	r.Previous, r.PreviousEmergency = cfdPreviousFor(inst, st)
	r.Broken = a.cfdBrokenEval(br, s.Svc, s.SvcErr, s.Tunnel)
	return r
}

// cfdCheck fragt GitHub (frühestens cfdCheckMin nach der letzten Abfrage) und speichert die Liste. Bei einem
// Fehler bleibt die alte Liste, der Fehler steht in CheckErr.
func (a *updateAgent) cfdCheck(ctx context.Context) (note string, err error) {
	a.cfd.checkMu.Lock()
	defer a.cfd.checkMu.Unlock()
	now := a.now()
	if !a.cfd.checkAt.IsZero() && now.Sub(a.cfd.checkAt) >= 0 && now.Sub(a.cfd.checkAt) < cfdCheckMin {
		if _, st := a.cfdSnapshot(); st.CheckErr != "" { // der Hinweis verschleiert keinen Fehler
			return cfdJustChecked + " – die letzte Abfrage ist fehlgeschlagen", nil
		}
		return cfdJustChecked, nil
	}
	a.cfd.checkAt = now
	rels, err := a.cfdFetchReleases(ctx)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) { // vom Client abgebrochen: kein Fehler im Stand, keine Sperre
			a.cfd.checkAt = time.Time{}
			return "", err
		}
		a.cfd.checkAt = now.Add(-(cfdCheckMin - cfdCheckRetry)) // nach einem Fehler früher neu fragen
		var le *cfdLimitError
		if errors.As(err, &le) && le.Reset.After(now) { // Abfragegrenze: bis zum Reset nicht erneut anfragen
			a.cfd.checkAt = le.Reset.Add(-cfdCheckMin)
		}
		msg := err.Error()
		a.cfdStateUpdate(func(s *cfdState) { s.CheckErr = msg })
		return "", err
	}
	a.cfdStateUpdate(func(s *cfdState) { s.Releases, s.CheckedAt, s.CheckErr = rels, now, "" })
	return "", nil
}

// ── Handler ───────────────────────────────────────────────────────────────

func cfdRefuse(w http.ResponseWriter, code int, msg string) {
	writeUpdateJSON(w, code, map[string]any{"ok": false, "error": msg})
}

// cfdHandlerCtxOf verlängert die Schreibfrist des Servers (siehe cfdHandlerWrite) und begrenzt die Anfrage.
func cfdHandlerCtxOf(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(cfdHandlerWrite)) // nicht jeder Writer kann das
	return context.WithTimeout(r.Context(), cfdHandlerCtx)
}

// GET /v1/cloudflared/status (?kurz=1 für den Wächter): immer 200.
func (a *updateAgent) cfdStatusHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	writeUpdateJSON(w, http.StatusOK, a.cfdBuildStatus(ctx, r.URL.Query().Get("kurz") == "1"))
}

// cfdCheckResp: der Stand mit einem Hinweis, wenn nicht neu gefragt wurde.
type cfdCheckResp struct {
	cfdStatusResp
	Hint string `json:"hint,omitempty"`
}

// POST /v1/cloudflared/check
func (a *updateAgent) cfdCheckHandler(w http.ResponseWriter, r *http.Request) {
	if a.mode != "systemd" {
		cfdRefuse(w, http.StatusConflict, dockerNotAvailMsg)
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	note, err := a.cfdCheck(ctx)
	if err != nil {
		cfdRefuse(w, http.StatusBadGateway, err.Error())
		return
	}
	writeUpdateJSON(w, http.StatusOK, cfdCheckResp{cfdStatusResp: a.cfdBuildStatus(ctx, false), Hint: note})
}

type cfdStartBody struct {
	Version string `json:"version"`
	Force   bool   `json:"force"`
	By      string `json:"by"`
}

func cfdCleanBy(by string) string {
	var clean strings.Builder
	for _, c := range strings.TrimSpace(by) { // erst die Steuerzeichen weg (sie könnten ein Token zerteilen) …
		if c >= ' ' && c != 0x7f {
			clean.WriteRune(c)
		}
	}
	var b strings.Builder
	for _, c := range cfdRedact(clean.String()) { // … dann schwärzen: „von“ steht in Karte und Protokoll, nie ein Token
		b.WriteRune(c)
		if b.Len() >= cfdByMax {
			break
		}
	}
	if b.Len() == 0 {
		return "unbekannt"
	}
	return b.String()
}

func cfdReadBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		cfdRefuse(w, http.StatusBadRequest, "ungültige Anfrage")
		return false
	}
	return true
}

func (a *updateAgent) cfdStart(w http.ResponseWriter, r *http.Request, kind string) {
	var body cfdStartBody
	if !cfdReadBody(w, r, &body) {
		return
	}
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	by := cfdCleanBy(body.By)
	log.Printf("cloudflared: Anfrage %s von %s", kind, cfdRedact(by))
	if kind == cfdKindRollback {
		// Zuerst die Ablehnungen, die für jeden Auftrag gelten (Verbund, fremde Installation, Zeitgeber) – auch ohne Version
		if msg := a.cfdEarlyRefusal(ctx); msg != "" {
			cfdRefuse(w, http.StatusBadRequest, msg)
			return
		}
		// Das Ziel muss die Karte gezeigt haben: ohne Version nimmt der Agent keines an
		_, st := a.cfdSnapshot()
		switch {
		case st.Previous.Version == "":
			cfdRefuse(w, http.StatusConflict, cfdNoPrevHandlerMsg)
			return
		case strings.TrimSpace(body.Version) == "":
			cfdRefuse(w, http.StatusConflict, errCfdRbTarget.Error())
			return
		}
	}
	j, err := a.startCfdJob(ctx, cfdStartReq{Kind: kind, Version: strings.TrimSpace(body.Version), By: by, Source: srcButton, Force: body.Force})
	var nc *cfdNeedConfirm
	var lb *lockBusyError
	switch {
	case errors.As(err, &nc):
		writeUpdateJSON(w, http.StatusConflict, map[string]any{"ok": false, "confirm": true, "error": nc.Reason})
	case errors.As(err, &lb):
		cfdRefuse(w, http.StatusLocked, lb.Msg)
	case errors.Is(err, errCfdRbTarget):
		cfdRefuse(w, http.StatusConflict, err.Error())
	case err != nil:
		cfdRefuse(w, http.StatusBadRequest, err.Error())
	default:
		writeUpdateJSON(w, http.StatusOK, map[string]any{"ok": true, "job": cfdJobViewOf(j)})
	}
}

// POST /v1/cloudflared/job/start {version, force, by}
func (a *updateAgent) cfdStartHandler(w http.ResponseWriter, r *http.Request) {
	a.cfdStart(w, r, cfdKindUpdate)
}

// POST /v1/cloudflared/rollback {force, by}
func (a *updateAgent) cfdRollbackHandler(w http.ResponseWriter, r *http.Request) {
	a.cfdStart(w, r, cfdKindRollback)
}

// POST /v1/cloudflared/restart {force, by}
func (a *updateAgent) cfdRestartHandler(w http.ResponseWriter, r *http.Request) {
	a.cfdStart(w, r, cfdKindRestart)
}

// POST /v1/cloudflared/job/abort {by}
func (a *updateAgent) cfdAbortHandler(w http.ResponseWriter, r *http.Request) {
	var body cfdStartBody
	if !cfdReadBody(w, r, &body) {
		return
	}
	if err := a.abortCfdJob(cfdCleanBy(body.By)); err != nil {
		reason := ""
		switch {
		case errors.Is(err, errCfdNoJob):
			reason = "kein_auftrag"
		case errors.Is(err, errCfdAbortLate):
			reason = "zu_spaet"
		}
		writeUpdateJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "reason": reason})
		return
	}
	j, _ := a.cfdSnapshot()
	writeUpdateJSON(w, http.StatusOK, map[string]any{"ok": true, "job": cfdJobViewOf(j)})
}

// cfdRoutes trägt die Routen ein (alle hinter a.authorized).
func (a *updateAgent) cfdRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/cloudflared/status", a.authorized(http.HandlerFunc(a.cfdStatusHandler)))
	mux.Handle("POST /v1/cloudflared/check", a.authorized(http.HandlerFunc(a.cfdCheckHandler)))
	mux.Handle("POST /v1/cloudflared/job/start", a.authorized(http.HandlerFunc(a.cfdStartHandler)))
	mux.Handle("POST /v1/cloudflared/rollback", a.authorized(http.HandlerFunc(a.cfdRollbackHandler)))
	mux.Handle("POST /v1/cloudflared/restart", a.authorized(http.HandlerFunc(a.cfdRestartHandler)))
	mux.Handle("POST /v1/cloudflared/job/abort", a.authorized(http.HandlerFunc(a.cfdAbortHandler)))
}

// cfdEarlyRefusal: die Ablehnungen von startCfdJob, die nicht vom Auftrag selbst abhängen (Verbund, Installationsart,
// Zeitgeber des Programms); "" = keine. Der Handler fragt sie bei „Zurück“ vor den Prüfungen der Version.
func (a *updateAgent) cfdEarlyRefusal(ctx context.Context) string {
	if ok, reason, _ := a.cfdAvailable(ctx); !ok {
		return reason
	}
	inst := a.cfdDetect(ctx)
	if msg := cfdRefusal(inst); msg != "" {
		return msg
	}
	if inst.Art == cfdArtBinary {
		if svc, err := a.cfdServiceState(ctx); err == nil && svc.UpdateTimer {
			return cfdTimerMsg
		}
	}
	return ""
}
