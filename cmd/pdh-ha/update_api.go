package main

// Schnittstelle zum Update im Verbund (Spec 6): Auftrag starten, abbrechen,
// anzeigen, fehlerhafte Versionen verwalten, Wartungsfenster einstellen.
//
//	GET    /v1/update                  -> ha.UpdateView
//	POST   /v1/update/start            {"commit","source","kind","force","version"}
//	POST   /v1/update/confirm          {"by"} (+ Sicherungsangaben wie beim Start)
//	POST   /v1/update/abort            {"by"}
//	DELETE /v1/update/faulty/{commit}
//	PUT    /v1/window                  ha.Window
//
// Nicht grün: 409 {"ok":false,"error":<Grund>,"hints":[…]}.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/ha"
)

// Quellen eines Auftrags.
const (
	srcKnopf    = "knopf"
	srcZeitplan = "zeitplan"
)

type updateStartReq struct {
	Commit  string `json:"commit"`
	Source  string `json:"source"`  // "knopf" (Standard) | "zeitplan"
	Kind    string `json:"kind"`    // leer = Art aus dem Wartungsfenster
	Force   bool   `json:"force"`   // nur mit "knopf": trotzdem, mit kurzer Unterbrechung
	Version string `json:"version"` // Anzeigename der Zielversion; leer = Kurzform des Commits

	// Stand der Sicherung (Ausfallschutz-Sicherung), vom Update-Agenten bzw.
	// PDH gemeldet; fehlt die Angabe, wird die Sicherung nicht geprüft.
	BackupConfigured *bool `json:"backup_configured"`
	LastBaseOK       *bool `json:"last_base_ok"`
	LastFilesOK      *bool `json:"last_files_ok"`
}

// updateConfirmReq: Bestätigung einer Nachfrage; die Sicherungsangaben gelten
// wie beim Start (die Prüfung „alles grün“ läuft dabei noch einmal).
type updateConfirmReq struct {
	By string `json:"by"`
	updateStartReq
}

// notReadyError: Prüfung „alles grün“ nicht bestanden (HTTP 409).
type notReadyError struct {
	reason string
	hints  []string
}

func (e notReadyError) Error() string { return e.reason }

// windowLocked: Wartungsfenster der Verbund-Einstellungen; ungültig oder nie
// gesetzt (ältere Konfiguration) = Standard.
func (d *daemon) windowLocked() ha.Window {
	if w := d.cl.Window; w.Validate() == nil {
		return w
	}
	return ha.DefaultWindow()
}

// parseDiskHB liest das Herzschlag-Feld disk ("free:<Bytes>").
func parseDiskHB(v string) (int64, bool) {
	n, ok := strings.CutPrefix(v, "free:")
	if !ok {
		return 0, false
	}
	b, err := strconv.ParseInt(n, 10, 64)
	return b, err == nil && b >= 0
}

// readyObsLocked baut die Sicht für die Prüfung „alles grün“ aus dem Stand
// des Dienstes. Den freien Platz melden beide Server im Herzschlag (disk);
// ist er unbekannt, scheitert die Prüfung nicht, es gibt einen Hinweis.
// Die Sicherung meldet der Aufrufer (req); fehlt die Angabe: Hinweis.
func (d *daemon) readyObsLocked(partner, witness string, req updateStartReq) (ha.ReadyObs, []string) {
	s := d.settingsLocked()
	pv := d.views[partner]
	o := ha.ReadyObs{
		Mode: d.modeLocked(), SelfRole: d.p.Role,
		PartnerSeen: pv.seen(), PartnerRole: ha.Role(pv.Last.Role),
		SameTerm: pv.seen() && pv.Last.Term == d.p.Term,
		Maint:    d.p.Maint || (pv.seen() && pv.Last.Maint),
		Busy:     d.busy.Load(), JobOpen: d.up.job.ID != "" && !upEnded(d.up.job),
		SelfCommit: d.commit, PartnerCommit: pv.Last.Commit,
		MirrorSync: d.mirrorSyncLocked(s, partner, pv), LagLimit: s.LagLimit,
		WitnessExpected: witness != "", WitnessSeen: witness != "" && d.views[witness].seen(),
	}
	o.MirrorOn, o.MirrorFirstDone = d.mirrorFirstLocked()
	var hints []string
	o.FreeSelf, o.FreePartner = math.MaxInt64, math.MaxInt64
	unchecked := false
	if n, ok := parseDiskHB(d.diskHBLocked()); ok {
		o.FreeSelf = n
	} else {
		unchecked = true
	}
	if n, ok := parseDiskHB(pv.Last.Disk); ok {
		o.FreePartner = n
	} else if pv.seen() {
		unchecked = true
	}
	if unchecked {
		hints = append(hints, "Freier Platz nicht geprüft")
	}
	if req.BackupConfigured == nil {
		hints = append(hints, "Sicherung nicht geprüft")
	} else if o.BackupConfigured = *req.BackupConfigured; o.BackupConfigured {
		o.LastBaseOK, o.LastFilesOK = true, true
		if req.LastBaseOK == nil || req.LastFilesOK == nil {
			hints = append(hints, "Stand der letzten Sicherung nicht vollständig gemeldet")
		}
		if req.LastBaseOK != nil {
			o.LastBaseOK = *req.LastBaseOK
		}
		if req.LastFilesOK != nil {
			o.LastFilesOK = *req.LastFilesOK
		}
	}
	return o, hints
}

// startUpdate prüft und legt einen Auftrag an. Rückgabe: Hinweise, die nicht
// hindern (z. B. Zeuge nicht erreichbar), und ob der Auftrag zuerst nachfragt
// (Wartung ist an, das Fenster kam vom Zeitplan). Ein nicht grüner Stand ist
// ein notReadyError.
func (d *daemon) startUpdate(req updateStartReq) (hints []string, asking bool, err error) {
	var after []plan
	d.lock()
	hints, asking, err = d.startUpdateReqLocked(req, &after)
	d.unlock()
	for _, pl := range after {
		d.execute(context.Background(), pl)
	}
	return hints, asking, err
}

// startUpdateReqLocked: Rumpf von startUpdate; Pläne zum Ausführen nach dem
// Entsperren kommen in after.
func (d *daemon) startUpdateReqLocked(req updateStartReq, after *[]plan) ([]string, bool, error) {
	if err := d.clusterEditable(); err != nil {
		return nil, false, err
	}
	if d.modeLocked() == ha.Single {
		return nil, false, errors.New("Update im Verbund nur mit zwei Servern möglich")
	}
	if d.p.Role != ha.Active {
		return nil, false, errors.New("Update nur auf dem aktiven Server starten")
	}
	src := req.Source
	if src == "" {
		src = srcKnopf
	}
	if src != srcKnopf && src != srcZeitplan {
		return nil, false, fmt.Errorf("Unbekannte Quelle %q", req.Source)
	}
	if req.Force && src != srcKnopf {
		return nil, false, errors.New("Erzwingen ist nur über den Knopf möglich")
	}
	req.Commit = strings.TrimSpace(req.Commit)
	kind := ha.UpdateKind(req.Kind)
	switch kind {
	case "":
		kind = d.windowLocked().Kind
	case ha.UpdateRolling, ha.UpdateSequential, ha.UpdateSwap:
	default:
		return nil, false, fmt.Errorf("Unbekannte Update-Art %q", req.Kind)
	}
	if kind == ha.UpdateSwap {
		req.Commit, req.Version = "", "" // nur Rollentausch, keine neue Version
		if req.Force {
			return nil, false, errors.New("Rollentausch kann nicht erzwungen werden")
		}
	} else if req.Commit == "" {
		return nil, false, errors.New("Commit fehlt")
	} else {
		c, err := resolveCommit(req.Commit)
		if err != nil {
			return nil, false, err
		}
		req.Commit = c
	}
	if req.Force {
		kind = ha.UpdateSequential // kurze Unterbrechung statt Rollentausch
	}
	if src == srcZeitplan && req.Commit != "" && slices.Contains(d.cl.Faulty, req.Commit) {
		return nil, false, notReadyError{reason: "Version als fehlerhaft gemerkt"}
	}
	partner, witness := d.peerIDsLocked()
	if partner == "" {
		return nil, false, errors.New("Kein Partner eingerichtet")
	}
	var hints []string
	ask := false
	if cur := d.up.job; cur.ID != "" && !upEnded(cur) {
		return nil, false, errors.New("Ein Update-Auftrag läuft bereits")
	}
	if d.inetOpenLocked(partner) { // auch mit force: beide starten dieselben Dienste neu
		return nil, false, notReadyError{reason: "Eine Änderung am Internetzugang ist noch nicht abgeschlossen"}
	}
	// Nachziehen: Commit des aktiven Servers, der passive ist zurück.
	if pc := d.views[partner].Last.Commit; kind != ha.UpdateSwap && src == srcKnopf &&
		req.Commit == d.commit && pc != "" && pc != d.commit {
		hints, err := d.startCatchUpLocked(partner)
		return hints, false, err
	}
	if kind != ha.UpdateSwap {
		// I5: ohne beide Alt-Stände gäbe es keinen Rückweg (auch nicht mit force)
		switch {
		case d.commit == "":
			return nil, false, errors.New("Eigener Stand unbekannt – Update nicht möglich")
		case d.views[partner].Last.Commit == "":
			return nil, false, errors.New("Stand des Partners unbekannt – Update nicht möglich")
		case req.Commit == d.commit || req.Commit == d.views[partner].Last.Commit:
			// A1: nie auf einen schon laufenden Stand (z. B. veralteter
			// Commit-Vergleich im PDH) – auch nicht mit force
			return nil, false, d.alreadyInstalledError(req.Commit)
		}
	}
	if d.busy.Load() {
		// auch mit force: eine laufende Wiederherstellung/Neuspiegelung nie überlappen
		return nil, false, notReadyError{reason: "Ein anderer Vorgang läuft"}
	}
	if req.Force {
		// Der Knopf darf trotz nicht grün weitermachen, aber nicht ohne Partner:
		// sonst hinge der Auftrag an einem Server, der nicht antwortet.
		if !d.views[partner].seen() {
			return nil, false, errors.New("Partner nicht erreichbar")
		}
	} else {
		ro, extra := d.readyObsLocked(partner, witness, req)
		// Wartung hindert nur den Rollentausch des Fensters; Knopf und
		// Fenster-Update dürfen (das Fenster fragt dann nach).
		ro.MaintAllowed = src == srcKnopf || kind != ha.UpdateSwap
		ask = src == srcZeitplan && ro.Maint && kind != ha.UpdateSwap
		ok, reason, h := ha.UpdateReady(ro)
		h = append(h, extra...)
		if !ok {
			return nil, false, notReadyError{reason: reason, hints: h}
		}
		hints = h
	}
	j := ha.UpdateJob{
		ID:   "u" + d.wall().UTC().Format("20060102T150405.000"),
		Kind: kind, Source: src, Target: req.Commit, TargetVersion: strings.TrimSpace(req.Version),
		OldVersion: d.version,
		Old:        map[string]string{d.node.ID: d.commit, partner: d.views[partner].Last.Commit},
		// rolling: der passive Partner zuerst; sequential: der aktive selbst zuerst
		First: partner, Second: d.node.ID,
	}
	if kind == ha.UpdateSequential {
		j.First, j.Second = d.node.ID, partner
	}
	if ask {
		// Wartung ist an: erst nachfragen, der Auftrag wartet bis AskUntil
		wall := d.wall()
		j.Phase, j.PhaseAt, j.AskUntil = ha.UpAsk, wall, wall.Add(ha.UpdateAskWait)
	}
	if err := d.startUpdateLocked(j); err != nil {
		return nil, false, err
	}
	if ask {
		d.event("info", fmt.Sprintf("Wartungsfenster: %s wartet auf Bestätigung (bis %s)", j.Name(), j.AskUntil.Local().Format("15:04")))
	} else if kind == ha.UpdateSwap {
		d.event("info", "Rollentausch angelegt ("+src+")")
	} else {
		d.event("info", fmt.Sprintf("Update auf %s angelegt (%s, %s)", shortCommit(req.Commit), kind, src))
	}
	if src == srcZeitplan {
		// Fenster dieser Nacht verbraucht – im ganzen Verbund, damit nach einem
		// Rollentausch der neue aktive Server nicht noch einmal beginnt.
		cl := d.cl
		cl.WindowLastRun = d.wall()
		cl.Version++
		if pl, err := d.publishClusterLocked(cl); err != nil {
			d.event("alarm", "Beginn des Wartungsfensters nicht gespeichert: "+err.Error())
		} else {
			*after = append(*after, pl)
		}
	}
	return hints, ask, nil
}

var (
	fullCommitRe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	shortCommitRe = regexp.MustCompile(`^[0-9a-f]{4,39}$`)
	labCommitRe   = regexp.MustCompile(`^[0-9A-Za-z._-]{1,40}$`)
)

// gitRevParse vervollständigt einen gekürzten Commit im Quellordner des PDH
// (nur lesend). Tests ersetzen ihn.
var gitRevParse = func(repo, c string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-c", "safe.directory="+repo, "-C", repo,
		"rev-parse", "--verify", "--quiet", c+"^{commit}").Output()
	return strings.TrimSpace(string(out)), err
}

// resolveCommit (I5): Ziel des Auftrags als voller Commit (40 Hex-Zeichen);
// gekürzt wird per git rev-parse im Quellordner vervollständigt. Im Labor
// (PDH_HA_AGENT_CMD) gelten auch Namen wie „lab1“.
func resolveCommit(c string) (string, error) {
	switch {
	case fullCommitRe.MatchString(c):
		return c, nil
	case os.Getenv("PDH_HA_AGENT_CMD") != "" && labCommitRe.MatchString(c):
		return c, nil
	case shortCommitRe.MatchString(c):
		full, err := gitRevParse(pdhRepo(), c)
		if err == nil && fullCommitRe.MatchString(full) {
			return full, nil
		}
		return "", fmt.Errorf("Commit %s im Quellordner %s nicht gefunden", c, pdhRepo())
	}
	return "", errors.New("Ungültiger Commit (40 Hex-Zeichen, klein)")
}

func shortCommit(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

// updateView: Auftrag für GET /v1/update.
func (d *daemon) updateView() ha.UpdateView {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, lockMax, _ := d.updateDurationsLocked()
	v := d.up.job.View(d.wall(), lockMax, d.cl.Faulty)
	v.Hints = d.updateHintsLocked(d.views)
	return v
}

// allowedEditor: gleiche Prüfung wie bei den Einstellungen – CA-Knoten oder
// der aktive Server (mit Spiegel läuft das PDH nur am aktiven).
func (d *daemon) allowedEditorLocked() error {
	if !d.node.CAHolder && d.p.Role != ha.Active {
		return errors.New("Einstellungen bitte am aktiven Server ändern")
	}
	return nil
}

// forgetFaulty nimmt einen Commit aus der Liste der fehlerhaften Versionen
// (Verbund-Einstellungen, gilt auf beiden Servern).
func (d *daemon) forgetFaulty(commit string) error {
	d.lock()
	if err := d.clusterEditable(); err != nil {
		d.unlock()
		return err
	}
	if err := d.allowedEditorLocked(); err != nil {
		d.unlock()
		return err
	}
	if !slices.Contains(d.cl.Faulty, commit) {
		d.unlock()
		return errors.New("Version ist nicht als fehlerhaft gemerkt")
	}
	cl := d.cl
	cl.Faulty = slices.DeleteFunc(slices.Clone(d.cl.Faulty), func(c string) bool { return c == commit })
	cl.Version++
	pl, err := d.publishClusterLocked(cl)
	d.unlock()
	if err != nil {
		return fmt.Errorf("Liste nicht gespeichert: %w", err)
	}
	pl.event("info", "Version "+shortCommit(commit)+" nicht mehr als fehlerhaft gemerkt")
	d.execute(context.Background(), pl)
	return nil
}

// updateWindow ändert das Wartungsfenster für den ganzen Verbund.
func (d *daemon) updateWindow(w ha.Window) error {
	if err := w.Validate(); err != nil {
		return err
	}
	d.lock()
	if err := d.clusterEditable(); err != nil {
		d.unlock()
		return err
	}
	if err := d.allowedEditorLocked(); err != nil {
		d.unlock()
		return err
	}
	cl := d.cl
	cl.Window = w
	cl.Version++
	pl, err := d.publishClusterLocked(cl)
	d.unlock()
	if err != nil {
		return err
	}
	pl.event("info", "Wartungsfenster geändert")
	d.execute(context.Background(), pl)
	return nil
}

func registerUpdateRoutes(mux *http.ServeMux, d *daemon) {
	registerGuardRoute(mux, d)
	registerSSHRoutes(mux, d)
	registerInetRoutes(mux, d)
	mux.HandleFunc("GET /v1/update", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, d.updateView())
	})
	mux.HandleFunc("POST /v1/update/start", func(w http.ResponseWriter, r *http.Request) {
		var req updateStartReq
		if !decodeBody(w, r, &req) {
			return
		}
		hints, asking, err := d.startUpdate(req)
		var nr notReadyError
		switch {
		case errors.As(err, &nr):
			h := nr.hints
			if h == nil {
				h = []string{}
			}
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": nr.reason, "hints": h})
		case err != nil:
			apiFail(w, err)
		default:
			if hints == nil {
				hints = []string{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hints": hints, "asking": asking})
		}
	})
	mux.HandleFunc("POST /v1/update/confirm", func(w http.ResponseWriter, r *http.Request) {
		var req updateConfirmReq
		if !decodeBody(w, r, &req) {
			return
		}
		err := d.confirmUpdate(req)
		var nr notReadyError
		switch {
		case errors.As(err, &nr):
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": nr.reason})
		case err != nil:
			apiFail(w, err)
		default:
			apiOK(w)
		}
	})
	mux.HandleFunc("POST /v1/update/abort", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			By string `json:"by"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		msg, err := d.abortUpdateMsg(req.By)
		if err != nil {
			apiFail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg}) // R60: Ergebnis am passiven Server
	})
	mux.HandleFunc("DELETE /v1/update/faulty/{commit}", func(w http.ResponseWriter, r *http.Request) {
		if err := d.forgetFaulty(r.PathValue("commit")); err != nil {
			apiFail(w, err)
			return
		}
		apiOK(w)
	})
	mux.HandleFunc("PUT /v1/window", func(w http.ResponseWriter, r *http.Request) {
		var win ha.Window
		if !decodeBody(w, r, &win) {
			return
		}
		if err := d.updateWindow(win); err != nil {
			apiFail(w, err)
			return
		}
		apiOK(w)
	})
}

// printUpdate zeigt den Auftrag für „pdh-ha update status“.
func printUpdate(w io.Writer, v ha.UpdateView) {
	if !v.Active && v.Kind == "" {
		fmt.Fprintln(w, "Update: kein Auftrag")
	} else {
		if v.Active {
			fmt.Fprintf(w, "Update: läuft (%s)\n", v.Kind)
			fmt.Fprintf(w, "Schritt: %s – %s (%d %%)\n", v.Phase, v.Text, v.Percent)
		} else {
			fmt.Fprintf(w, "Update: beendet (%s)\n", v.Kind)
			fmt.Fprintf(w, "Stand: %s\n", v.Text)
		}
		if v.FromVersion != "" || v.ToVersion != "" {
			to := v.ToVersion
			if to == "" {
				to = "neue Version (noch unbekannt)" // C1: wird nach dem Einspielen übernommen
			}
			if v.Kind == string(ha.UpdateSwap) {
				to = v.FromVersion
			}
			fmt.Fprintf(w, "Version: %s -> %s\n", v.FromVersion, to)
		}
		if v.Locked {
			fmt.Fprintf(w, "Gesperrt, noch höchstens %d s\n", v.RemainingS)
		}
		if !v.CountdownUntil.IsZero() && v.Phase == string(ha.UpCountdown) {
			fmt.Fprintf(w, "Sperre um %s\n", v.CountdownUntil.Local().Format(time.TimeOnly))
		}
		if !v.AskUntil.IsZero() && v.Phase == string(ha.UpAsk) {
			fmt.Fprintf(w, "Nachfrage: wartet auf Bestätigung bis %s\n", v.AskUntil.Local().Format("15:04"))
		}
		if v.Result != "" {
			fmt.Fprintf(w, "Ergebnis: %s\n", v.Result)
		}
	}
	if len(v.Faulty) > 0 {
		fmt.Fprintf(w, "Fehlerhafte Versionen: %s\n", strings.Join(v.Faulty, ", "))
	}
	for _, h := range v.Hints {
		fmt.Fprintln(w, "Hinweis:", h)
	}
}

// cmdUpdate: „pdh-ha update status|start|confirm|abort“.
func cmdUpdate(args []string, sock string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "pdh-ha:", err)
		return 1
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "guard": // für install_update.sh, nicht für Menschen
		return cmdGuard(args[1:], sock, stdout, stderr)
	case "status":
		var v ha.UpdateView
		if err := apiDo(sock, http.MethodGet, "/v1/update", nil, &v); err != nil {
			return fail(err)
		}
		printUpdate(stdout, v)
		return 0
	case "abort":
		var res struct {
			Message string `json:"message"`
		}
		if err := apiDo(sock, http.MethodPost, "/v1/update/abort", map[string]string{"by": "Befehlszeile"}, &res); err != nil {
			return fail(err)
		}
		if res.Message != "" {
			fmt.Fprintln(stdout, res.Message) // passiver Server (R53, R60)
		} else {
			fmt.Fprintln(stdout, "Abbruch vorgemerkt – der Auftrag wird zurückgesetzt.")
		}
		return 0
	case "confirm":
		if err := apiDo(sock, http.MethodPost, "/v1/update/confirm", map[string]string{"by": "Befehlszeile"}, nil); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "Bestätigt – das Update beginnt.")
		return 0
	case "start":
		fs := flag.NewFlagSet("pdh-ha update start", flag.ContinueOnError)
		fs.SetOutput(stderr)
		kind := fs.String("kind", "", "rolling (ohne Unterbrechung) oder sequential (alle nacheinander); Standard: Einstellung des Fensters")
		version := fs.String("version", "", "Anzeigename der Zielversion")
		// Commit steht vor den Schaltern: „update start <commit> --kind …“
		rest := args[1:]
		commit := ""
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			commit, rest = rest[0], rest[1:]
		}
		if fs.Parse(rest) != nil {
			return 2
		}
		if commit == "" && fs.NArg() == 1 {
			commit = fs.Arg(0)
		} else if fs.NArg() != 0 {
			commit = ""
		}
		if commit == "" {
			fmt.Fprint(stderr, usage)
			return 2
		}
		var res struct {
			Hints []string `json:"hints"`
		}
		err := apiDo(sock, http.MethodPost, "/v1/update/start",
			map[string]any{"commit": commit, "source": srcKnopf, "kind": *kind, "version": *version}, &res)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "Update-Auftrag angelegt.")
		for _, h := range res.Hints {
			fmt.Fprintln(stdout, "Hinweis:", h)
		}
		return 0
	}
	fmt.Fprint(stderr, usage)
	return 2
}
