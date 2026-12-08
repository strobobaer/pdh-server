package main

// cloudflared-Update (Teil 1, Einzelserver): Zustand, Sperre, Auftrag anlegen, Laden, Abbruch und das
// Gerüst für die Wiederaufnahme. Der Auftrag liegt in <drStateDir>/cloudflared-job.json, der Stand der
// Versionen in <drStateDir>/cloudflared-state.json. Das Laden (Schritt „laden“) läuft ohne Sperre; ab
// „einspielen“ hält der Auftrag die gemeinsame Sperre lockCloudflared bis zum Ende (und danach, bis eine
// noch laufende Einheit endet). Das Einspielen selbst, der Neustart und die Prüfung kommen mit Aufgabe 5.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Arten des Auftrags.
const (
	cfdKindUpdate   = "update"
	cfdKindRollback = "zurueck"
	cfdKindRestart  = "neustart"
)

// Schritte. Gesperrt (Sperre lockCloudflared gehalten) sind alle außer „laden“.
const (
	cfdStepFetch     = "laden"
	cfdStepInstall   = "einspielen"
	cfdStepRestart   = "neustart"
	cfdStepCheck     = "pruefen"
	cfdStepRbInstall = "rueck-einspielen"
	cfdStepRbRestart = "rueck-neustart"
	cfdStepRbCheck   = "rueck-pruefen"
)

// Ergebnisse. „fehlgeschlagen“ und „abgebrochen“ gibt es nur aus „laden“ und aus „einspielen“, solange
// keine Einheit das Paket verändert hat; ab „rueck-*“ nur „zurueck“ oder „gestoert“.
const (
	cfdOutOK      = "ok"
	cfdOutBack    = "zurueck"
	cfdOutBroken  = "gestoert"
	cfdOutUnclear = "unklar" // Einspielen dauert zu lange, Stand unbekannt
	cfdOutFailed  = "fehlgeschlagen"
	cfdOutAborted = "abgebrochen"
)

const (
	cfdPoll       = 3 * time.Second
	cfdClusterMsg = "Im Verbund kommt das cloudflared-Update mit einer späteren Version"
	cfdNoPrevMsg  = "Es gibt keine passende vorige Version"
	// cfdNoPrevHandlerMsg: der Agent kennt gar keine Vorgängerversion (Antwort 409 am Handler)
	cfdNoPrevHandlerMsg = "Keine Vorgängerversion bekannt"
	cfdRunsAlreadyMsg   = "cloudflared läuft schon mit der installierten Version"
	cfdRunUnknownMsg    = "Die laufende Version von cloudflared lässt sich nicht lesen. Ausweg an der Konsole: sudo systemctl restart cloudflared"
	cfdTimerMsg         = "cloudflared aktualisiert sich hier selbst (cloudflared-update.timer). Solange der Zeitgeber aktiv ist, aktualisiert das PDH nicht. Abschalten an der Konsole: sudo systemctl disable --now cloudflared-update.timer"
	cfdAbortLate        = "Das Einspielen läuft bereits – Abbruch nicht mehr möglich"
	cfdRunningMsg       = "Ein cloudflared-Auftrag läuft bereits"
	cfdHAMsg            = "pdh-ha antwortet nicht – bitte später erneut"
)

var (
	errCfdNoJob     = errors.New("Kein cloudflared-Auftrag aktiv")
	errCfdAbortLate = errors.New(cfdAbortLate)
	errCfdRbTarget  = errors.New("Rückfallziel hat sich geändert – Karte neu laden")
)

// cfdLockedStep: hält der Auftrag in diesem Schritt die gemeinsame Sperre?
func cfdLockedStep(step string) bool { return step != cfdStepFetch }

type cfdJob struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Source      string  `json:"source"`
	By          string  `json:"by"`
	Art         string  `json:"art"`
	Arch        string  `json:"arch"`
	From        string  `json:"from"`
	To          string  `json:"to"`
	File        cfdFile `json:"file"`
	Fallback    cfdFile `json:"fallback"`
	WasRunning  bool    `json:"was_running"`
	ServiceOnly bool    `json:"service_only"`
	ManualHold  bool    `json:"manual_hold"` // von Hand festgehalten, die Rückfrage wurde bestätigt
	NoFallback  bool    `json:"no_fallback"` // Neustart ohne Rückweg, nach Rückfrage bestätigt
	// TunnelVerified: cfdProbeTunnel hat Dienst aktiv, Tunnel bereit und mindestens eine Verbindung belegt.
	// Nur dann beendet ein Ergebnis „ok“ oder „zurück“ eine gemerkte Störung.
	TunnelVerified bool      `json:"tunnel_verified"`
	ConnsBefore    int       `json:"conns_before"`
	NRestarts      int       `json:"n_restarts"`
	BootID         string    `json:"boot_id"`
	Step           string    `json:"step"`
	StepAt         time.Time `json:"step_at"`
	PollAt         time.Time `json:"poll_at"`
	LockSince      time.Time `json:"lock_since"`
	Unit           string    `json:"unit"`
	UnitAt         time.Time `json:"unit_at"`
	RbNote         string    `json:"rb_note"`
	Tries          int       `json:"tries"`
	RbTries        int       `json:"rb_tries"`
	Reason         string    `json:"reason"`
	AbortedBy      string    `json:"aborted_by"`
	Outcome        string    `json:"outcome"`
	Result         string    `json:"result"`
	Journal        string    `json:"journal"`
	ConsoleCmd     string    `json:"console_cmd"`
	StartedAt      time.Time `json:"started_at"`
	EndedAt        time.Time `json:"ended_at"`
	Seq            int64     `json:"seq"`
}

// open: der Auftrag läuft noch.
func (j cfdJob) open() bool { return j.ID != "" && j.Outcome == "" }

type cfdFailed struct {
	Version string    `json:"version"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

type cfdLastRun struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Outcome    string    `json:"outcome"`
	Message    string    `json:"message"`
	Journal    string    `json:"journal"`
	ConsoleCmd string    `json:"console_cmd"`
	At         time.Time `json:"at"`
	OK         bool      `json:"ok"`
}

// cfdState: Stand der Versionen (Teil 2 ergänzt Felder, nie umbenennen). Held = vom PDH festgehalten.
type cfdState struct {
	Releases  []cfdRelease `json:"releases"`
	CheckedAt time.Time    `json:"checked_at"`
	CheckErr  string       `json:"check_err"`
	Current   cfdFile      `json:"current"`
	Previous  cfdFile      `json:"previous"`
	Failed    []cfdFailed  `json:"failed"`
	Held      bool         `json:"held"`
	LastRun   *cfdLastRun  `json:"last_run,omitempty"`
	// BrokenRun: der letzte Lauf, der „gestört“ oder „unklar“ endete. Er bleibt, bis ein Lauf den Tunnel geprüft
	// in Ordnung gefunden hat (ok, zurück): ein späterer Abbruch oder Downloadfehler beendet die Störung nicht.
	BrokenRun *cfdLastRun `json:"broken_run,omitempty"`
}

// brokenRecord: der Lauf, nach dem der Tunnel als gestört gilt (nil = keiner).
func (s cfdState) brokenRecord() *cfdLastRun {
	if lr := s.LastRun; lr != nil && (lr.Outcome == cfdOutBroken || lr.Outcome == cfdOutUnclear) {
		return lr
	}
	return s.BrokenRun
}

// cfdCarryBroken: eine Zustandsdatei aus der Zeit vor BrokenRun kennt die Störung nur als letzten Lauf; sie wird
// übernommen, damit ein späterer Lauf sie nicht überschreibt.
func cfdCarryBroken(s *cfdState) {
	if lr := s.LastRun; s.BrokenRun == nil && lr != nil && (lr.Outcome == cfdOutBroken || lr.Outcome == cfdOutUnclear) {
		br := *lr
		s.BrokenRun = &br
	}
}

// cfdRuntime: Laufzeit des cloudflared-Updates im Agenten. startMu serialisiert startCfdJob, mu wird nur
// kurz gehalten, cfdPut läuft außerhalb von mu; saveMu ordnet das Schreiben der Dateien.
type cfdRuntime struct {
	startMu, mu, saveMu sync.Mutex
	job                 cfdJob
	state               cfdState
	looping             bool
	release             func() // gemeinsame Sperre lockCloudflared; mu
	jobSeq              atomic.Int64
	stepCancel          context.CancelFunc // bricht das laufende Laden ab; mu
	noLockAt            time.Time          // seit wann dem Auftrag die Sperre fehlt; mu
	statMu, checkMu     sync.Mutex         // statMu: Zwischenspeicher des Stands (cfd_api.go); checkMu: Abfrage bei GitHub
	stat                cfdStat            // statMu
	checkAt             time.Time          // letzte Abfrage bei GitHub; checkMu
	lastBroken          atomic.Bool        // letzter Wert von „gestört“ im Stand (cfd_api.go)
}

func cfdJobFile() string   { return filepath.Join(drStateDir(), "cloudflared-job.json") }
func cfdStateFile() string { return filepath.Join(drStateDir(), "cloudflared-state.json") }

// ── Zustand ───────────────────────────────────────────────────────────────

func (a *updateAgent) cfdSnapshot() (cfdJob, cfdState) {
	a.cfd.mu.Lock()
	defer a.cfd.mu.Unlock()
	return a.cfd.job, cfdCopyState(a.cfd.state)
}

func cfdCopyState(s cfdState) cfdState {
	s.Releases = append([]cfdRelease(nil), s.Releases...)
	s.Failed = append([]cfdFailed(nil), s.Failed...)
	if s.LastRun != nil {
		lr := *s.LastRun
		s.LastRun = &lr
	}
	if s.BrokenRun != nil {
		br := *s.BrokenRun
		s.BrokenRun = &br
	}
	return s
}

// cfdStateUpdate ändert den Stand und speichert ihn.
func (a *updateAgent) cfdStateUpdate(fn func(*cfdState)) {
	a.cfd.saveMu.Lock()
	defer a.cfd.saveMu.Unlock()
	a.cfd.mu.Lock()
	fn(&a.cfd.state)
	st := cfdCopyState(a.cfd.state)
	a.cfd.mu.Unlock()
	if err := a.writeState(cfdStateFile(), st); err != nil {
		log.Printf("cloudflared: cloudflared-state.json nicht gespeichert: %v", err)
	}
}

// cfdMarkFailed merkt die Version als gescheitert (eine Zeile je Version).
func (a *updateAgent) cfdMarkFailed(version, reason string) {
	now := a.now()
	a.cfdStateUpdate(func(s *cfdState) {
		for i := range s.Failed {
			if s.Failed[i].Version == version {
				s.Failed[i] = cfdFailed{Version: version, Reason: reason, At: now}
				return
			}
		}
		s.Failed = append(s.Failed, cfdFailed{Version: version, Reason: reason, At: now})
	})
}

// cfdPut übernimmt den Stand eines Schritts und speichert ihn. Ein inzwischen eingegangener Abbruch
// bleibt erhalten. Von „laden“ auf einen gesperrten Schritt geht es nur über cfdBeginInstall.
func (a *updateAgent) cfdPut(j cfdJob) error {
	a.cfd.saveMu.Lock()
	defer a.cfd.saveMu.Unlock()
	a.cfd.mu.Lock()
	cur := a.cfd.job
	if cur.ID == j.ID {
		if cur.AbortedBy != "" && j.AbortedBy == "" {
			j.AbortedBy = cur.AbortedBy
		}
		if cur.Step == cfdStepFetch && cfdLockedStep(j.Step) {
			a.cfd.mu.Unlock()
			return errors.New("Der Wechsel von „laden“ auf einen gesperrten Schritt geht nur über cfdBeginInstall")
		}
	}
	j.Seq = max(cur.Seq, j.Seq) + 1
	a.cfd.job = j
	a.cfd.mu.Unlock()
	err := a.writeState(cfdJobFile(), j)
	if err != nil {
		log.Printf("cloudflared: cloudflared-job.json nicht gespeichert: %v", err)
		// Ein neuer Auftrag, der nicht gespeichert werden konnte, gilt als nicht angelegt (wie bei
		// cfdBeginInstall kehrt der Speicher zurück). Ein laufender Auftrag behält den Stand: die Arbeit des
		// Schritts ist schon geschehen und darf nicht wiederholt werden.
		if cur.ID != j.ID {
			a.cfd.mu.Lock()
			a.cfd.job = cur
			a.cfd.mu.Unlock()
		}
	}
	return err
}

// cfdApplyStep setzt den Schritt und leert die Felder des vorigen Schritts (ohne Sperre und Speichern).
func (a *updateAgent) cfdApplyStep(j *cfdJob, step string) {
	j.Step, j.StepAt = step, a.now()
	j.Unit, j.LockSince, j.PollAt = "", time.Time{}, time.Time{}
}

// cfdSetStep: jeder Schrittwechsel läuft darüber.
func (a *updateAgent) cfdSetStep(j *cfdJob, step string, persist func() error) error {
	a.cfdApplyStep(j, step)
	return persist()
}

// cfdLoad: beim Start des Agenten. Ein Auftrag in einem gesperrten Schritt nimmt die Sperre wieder; ein
// beendeter Auftrag mit noch laufender Einheit hält sie, bis die Einheit endet.
func (a *updateAgent) cfdLoad() {
	if b, err := os.ReadFile(cfdStateFile()); err == nil {
		var st cfdState
		if err := json.Unmarshal(b, &st); err != nil {
			log.Printf("cloudflared: cloudflared-state.json nicht lesbar: %v", err)
		} else {
			cfdCarryBroken(&st)
			a.cfd.mu.Lock()
			a.cfd.state = st
			a.cfd.mu.Unlock()
		}
	}
	b, err := os.ReadFile(cfdJobFile())
	if err != nil {
		return
	}
	var j cfdJob
	if err := json.Unmarshal(b, &j); err != nil {
		log.Printf("cloudflared: cloudflared-job.json nicht lesbar: %v", err)
		return
	}
	a.cfd.mu.Lock()
	a.cfd.job = j
	a.cfd.mu.Unlock()
	switch {
	case !j.open():
		if j.Unit != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			active := a.osUnitIsActive(ctx, j.Unit)
			cancel()
			if active {
				if release, busy := a.lockTryExclusive(lockCloudflared); busy == "" {
					a.osReleaseAfterUnit(release, j.Unit)
				}
			}
		}
		return
	case cfdLockedStep(j.Step):
		release, busy := a.lockTryExclusive(lockCloudflared)
		if busy != "" {
			log.Printf("cloudflared: Sperre gehört schon %s", busy)
		} else {
			a.cfd.mu.Lock()
			a.cfd.release = release
			a.cfd.mu.Unlock()
		}
	}
	log.Printf("cloudflared: Auftrag %s wird im Schritt %s fortgesetzt", j.ID, j.Step)
	a.cfdKick()
}

// ── Verfügbarkeit und Start ───────────────────────────────────────────────

// cfdAvailable: dürfen Aufträge laufen? Nicht im Docker-Betrieb und nicht im Verbund (Teil 3).
func (a *updateAgent) cfdAvailable(ctx context.Context) (ok bool, reason string, cluster bool) {
	if a.mode != "systemd" {
		return false, dockerNotAvailMsg, false
	}
	_, cl, err := a.haCluster(ctx)
	switch {
	case err != nil:
		return false, cfdHAMsg, false
	case cl:
		return false, cfdClusterMsg, true
	}
	return true, "", false
}

type cfdStartReq struct {
	Kind, Version, By, Source string
	Force                     bool
}

// cfdNeedConfirm: der Auftrag braucht eine Bestätigung (HTTP 409 mit dem Satz).
type cfdNeedConfirm struct{ Reason string }

func (e *cfdNeedConfirm) Error() string { return e.Reason }

// cfdAssetOf: Name der Datei auf GitHub und Art der Datei im Zwischenspeicher je Installationsart.
func cfdAssetOf(art, arch string) (asset, kind string, ok bool) {
	switch art {
	case cfdArtPackage, cfdArtRepo:
		an, ok := cfdDebAssetArch(arch)
		return "cloudflared-linux-" + an + ".deb", "deb", ok
	case cfdArtBinary:
		an, ok := cfdGoAssetArch(arch)
		return "cloudflared-linux-" + an, "bin", ok
	}
	return "", "", false
}

// cfdRefusal: Text, wenn die Installationsart kein Update zulässt; sonst "".
func cfdRefusal(inst cfdInstall) string {
	switch inst.Art {
	case cfdArtPackage, cfdArtRepo, cfdArtBinary:
		if inst.Err != "" {
			return inst.Err
		}
		return ""
	case cfdArtRPM:
		return "cloudflared ist als RPM-Paket installiert – das PDH aktualisiert nur .deb-Pakete und lose Programme"
	case cfdArtMissing:
		return "cloudflared ist auf diesem Server nicht installiert"
	case cfdArtNoApt:
		return "Das Paket cloudflared ist installiert, aber apt fehlt – bitte von Hand aktualisieren"
	}
	return "Die Installationsart von cloudflared ist unbekannt"
}

// startCfdJob legt den Auftrag an. Die Prüfungen laufen unter startMu (gegen Doppelklick); die Dateien
// werden erst im Schritt „laden“ angelegt.
func (a *updateAgent) startCfdJob(ctx context.Context, req cfdStartReq) (cfdJob, error) {
	a.cfd.startMu.Lock()
	defer a.cfd.startMu.Unlock()
	switch req.Kind {
	case cfdKindUpdate, cfdKindRollback, cfdKindRestart:
	default:
		return cfdJob{}, errors.New("Unbekannte Aktion")
	}
	if ok, reason, _ := a.cfdAvailable(ctx); !ok {
		return cfdJob{}, errors.New(reason)
	}
	if cur, _ := a.cfdSnapshot(); cur.open() {
		return cfdJob{}, errors.New(cfdRunningMsg)
	}
	a.mu.RLock()
	running := a.status.Running
	a.mu.RUnlock()
	switch {
	case a.singleJobActive():
		return cfdJob{}, errors.New("Ein Update-Auftrag läuft bereits")
	case running:
		return cfdJob{}, errors.New("Ein Update läuft bereits")
	case a.osNetBusy():
		return cfdJob{}, errors.New(osNetPendingMsg)
	}
	if h := a.lockHolder(); h != "" {
		return cfdJob{}, newLockBusy(h)
	}

	inst := a.cfdDetect(ctx)
	if msg := cfdRefusal(inst); msg != "" {
		return cfdJob{}, errors.New(msg)
	}
	_, st := a.cfdSnapshot()
	toVersion, fromVersion := req.Version, inst.Version
	var file cfdFile
	switch req.Kind {
	case cfdKindUpdate:
		switch {
		case !cfdValidVersion(req.Version):
			return cfdJob{}, errors.New("Ungültige Version")
		case req.Version == inst.Version:
			return cfdJob{}, fmt.Errorf("cloudflared ist schon auf Version %s", inst.Version)
		case !a.cfdLess(ctx, inst.Version, req.Version):
			return cfdJob{}, fmt.Errorf("Version %s ist älter als die installierte (%s)", req.Version, inst.Version)
		}
	case cfdKindRollback:
		_, fkind, _ := cfdAssetOf(inst.Art, inst.Arch)
		prev := st.Previous
		if !prev.ok() || !cfdValidVersion(prev.Version) || prev.Version == inst.Version || st.Current.Version != inst.Version ||
			!(prev.Emergency || prev.Kind == fkind) {
			return cfdJob{}, errors.New(cfdNoPrevMsg)
		}
		if req.Version != "" && req.Version != prev.Version { // die Karte hat ein anderes Ziel gezeigt
			return cfdJob{}, errCfdRbTarget
		}
		toVersion, file = prev.Version, prev
	}
	svc, err := a.cfdServiceState(ctx)
	if err != nil {
		return cfdJob{}, errors.New("Der Dienst cloudflared und der Zeitgeber cloudflared-update.timer ließen sich nicht abfragen – bitte später erneut versuchen")
	}
	if inst.Art == cfdArtBinary && svc.UpdateTimer && req.Kind != cfdKindRestart {
		return cfdJob{}, errors.New(cfdTimerMsg)
	}
	wasRunning := svc.Active || svc.Activating
	if req.Kind == cfdKindRestart && !wasRunning {
		return cfdJob{}, errors.New("Der Dienst cloudflared läuft nicht – es gibt nichts neu zu starten")
	}
	var tn cfdTunnel
	var parts []string
	foreignUnread := false
	if wasRunning {
		tn = a.cfdProbeTunnel(ctx, svc)
		if svc.MainPID > 0 {
			known, ok := a.cfdServiceUsesKnownBinary(svc, inst)
			switch {
			case !ok:
				foreignUnread = true
				parts = append(parts, "Das Programm des Dienstes lässt sich nicht eindeutig bestimmen.")
			case !known:
				return cfdJob{}, errors.New("Der Dienst cloudflared nutzt ein anderes Programm als das installierte – bitte von Hand aktualisieren")
			}
		}
	}
	asset, _, aok := cfdAssetOf(inst.Art, inst.Arch)
	if !aok {
		return cfdJob{}, errCfdNoAsset
	}
	noFallback := false
	switch req.Kind {
	case cfdKindUpdate:
		rel, found := cfdRelease{}, false
		for _, r := range st.Releases {
			if r.Version == req.Version {
				rel, found = r, true
				break
			}
		}
		if !found {
			if rel, err = a.cfdFetchRelease(ctx, req.Version); err != nil {
				return cfdJob{}, err
			}
		}
		if _, ok := rel.asset(asset); !ok {
			return cfdJob{}, errCfdNoAsset
		}
	case cfdKindRestart:
		running := tn.Running
		if running == "" && svc.MainPID > 0 { // Tunnel-Stand nicht lesbar: das Programm des Dienstes fragen
			running = a.cfdRunningVersion(ctx, svc.MainPID)
		}
		switch {
		case running == "" || !cfdValidVersion(running):
			return cfdJob{}, errors.New(cfdRunUnknownMsg)
		case running == inst.Version:
			return cfdJob{}, errors.New(cfdRunsAlreadyMsg)
		}
		fromVersion, toVersion = running, inst.Version
		noFallback = !a.cfdHasWayBack(ctx, st, svc, running, asset)
	}

	_, serviceOnly, conns, ask := cfdPreState(svc, tn)
	if ask != "" {
		parts = append(parts, strings.TrimSuffix(ask, cfdAskTail))
	}
	if foreignUnread {
		serviceOnly = true
	}
	if req.Kind == cfdKindUpdate {
		for _, f := range st.Failed {
			if f.Version == req.Version {
				parts = append(parts, fmt.Sprintf("Version %s ist schon einmal gescheitert (%s).", f.Version, f.Reason))
			}
		}
	}
	manualHold := inst.Held && !st.Held
	if manualHold {
		switch req.Kind {
		case cfdKindRestart:
			parts = append(parts, "cloudflared ist von Hand festgehalten (apt-mark hold). Klappt der Neustart nicht, hebt das PDH das Festhalten für den Rückfall auf.")
		case cfdKindRollback:
			parts = append(parts, "cloudflared ist von Hand festgehalten (apt-mark hold). Für die Rücknahme hebt das PDH das Festhalten auf.")
		default:
			parts = append(parts, "cloudflared ist von Hand festgehalten (apt-mark hold). Für das Update hebt das PDH das Festhalten auf.")
		}
	}
	if req.Kind == cfdKindRestart {
		if noFallback {
			parts = append(parts, "Ohne Rückweg: Klappt es nicht, bleibt der Tunnel gestört.")
		} else {
			back := "Klappt es nicht, spielt das PDH " + fromVersion + " wieder ein"
			if inst.Art == cfdArtRepo {
				back += " und hält das Paket fest"
			}
			parts = append(parts, back+".")
		}
	}
	if len(parts) > 0 && !req.Force {
		verb := map[string]string{cfdKindUpdate: "aktualisieren", cfdKindRollback: "zurückgehen", cfdKindRestart: "neu starten"}[req.Kind]
		text := strings.Join(parts, " ") + " Trotzdem " + verb + "?"
		if serviceOnly {
			text += " Geprüft wird dann nur, ob der Dienst läuft."
		}
		return cfdJob{}, &cfdNeedConfirm{Reason: text}
	}

	if ctx.Err() != nil { // die Anfrage ist weg: die Vorprüfung kann unvollständig sein
		return cfdJob{}, errors.New("Die Anfrage wurde abgebrochen – nichts begonnen")
	}
	now := a.now()
	j := cfdJob{
		ID:   "cfd-" + now.UTC().Format("20060102T150405Z") + "-" + fmt.Sprint(a.cfd.jobSeq.Add(1)),
		Kind: req.Kind, Source: req.Source, By: req.By, Art: inst.Art, Arch: inst.Arch, From: fromVersion, To: toVersion, File: file,
		WasRunning: wasRunning, ServiceOnly: serviceOnly, ManualHold: manualHold, NoFallback: noFallback, ConnsBefore: conns, NRestarts: svc.NRestarts,
		BootID: a.osBootID(), Step: cfdStepFetch, StepAt: now, StartedAt: now,
	}
	a.cfd.mu.Lock()
	a.cfd.noLockAt = time.Time{} // ein neuer Auftrag erbt keine alte Frist
	a.cfd.mu.Unlock()
	if err := a.cfdPut(j); err != nil {
		return cfdJob{}, errors.New(osNotSavedMsg + " – nichts begonnen")
	}
	log.Printf("cloudflared: Auftrag %s (%s) von %s auf %s angelegt", j.ID, j.Kind, j.From, j.To)
	a.cfdKick()
	cur, _ := a.cfdSnapshot()
	return cur, nil
}

// ── Übergang und Abbruch ──────────────────────────────────────────────────

// cfdBeginInstall schaltet auf „einspielen“ um und entscheidet dabei unteilbar über einen Abbruch
// (abortCfdJob nimmt dieselben Sperren in derselben Reihenfolge): entweder gewinnt der Abbruch
// (Rückgabe: Name, es wird nicht eingespielt) oder er wird danach mit „Abbruch nicht mehr möglich“
// abgelehnt.
func (a *updateAgent) cfdBeginInstall(j *cfdJob) (abortedBy string, err error) {
	a.cfd.saveMu.Lock()
	defer a.cfd.saveMu.Unlock()
	a.cfd.mu.Lock()
	cur := a.cfd.job
	if cur.ID == j.ID && cur.AbortedBy != "" {
		a.cfd.mu.Unlock()
		j.AbortedBy = cur.AbortedBy
		return cur.AbortedBy, nil
	}
	step := cfdStepInstall
	if j.Kind == cfdKindRestart {
		step = cfdStepRestart // es wird nichts eingespielt
	}
	a.cfdApplyStep(j, step)
	j.Seq = max(cur.Seq, j.Seq) + 1
	a.cfd.job = *j
	a.cfd.mu.Unlock()
	if err := a.writeState(cfdJobFile(), *j); err != nil {
		log.Printf("cloudflared: cloudflared-job.json nicht gespeichert: %v", err)
		a.cfd.mu.Lock()
		a.cfd.job = cur
		a.cfd.mu.Unlock()
		*j = cur
		return "", err
	}
	return "", nil
}

// abortCfdJob: Abbruch durch den Administrator, nur im Schritt „laden“.
func (a *updateAgent) abortCfdJob(by string) error {
	a.cfd.saveMu.Lock()
	defer a.cfd.saveMu.Unlock()
	a.cfd.mu.Lock()
	j := &a.cfd.job
	switch {
	case !j.open():
		a.cfd.mu.Unlock()
		return errCfdNoJob
	case j.Step != cfdStepFetch:
		a.cfd.mu.Unlock()
		return errCfdAbortLate
	case j.AbortedBy != "":
		a.cfd.mu.Unlock()
		return nil
	}
	s := *j
	s.AbortedBy = by
	s.Seq++
	a.cfd.mu.Unlock()
	// erst speichern, dann merken: ein Abbruch, der nicht gespeichert werden kann, gilt nicht (und wird gemeldet)
	if err := a.writeState(cfdJobFile(), s); err != nil {
		log.Printf("cloudflared: cloudflared-job.json nicht gespeichert: %v", err)
		return errors.New("Der Abbruch konnte nicht gespeichert werden – nichts abgebrochen")
	}
	a.cfd.mu.Lock()
	a.cfd.job.AbortedBy, a.cfd.job.Seq = s.AbortedBy, s.Seq // saveMu hält jeden anderen Schreiber fern
	cancel := a.cfd.stepCancel
	a.cfd.mu.Unlock()
	if cancel != nil {
		cancel() // ein laufendes Herunterladen bricht sofort ab
	}
	log.Printf("cloudflared: Abbruch durch %s", by)
	return nil
}

// ── Schleife und Abschluss ────────────────────────────────────────────────

// cfdKick startet die Schleife des Auftrags (höchstens eine).
func (a *updateAgent) cfdKick() {
	if a.jobManual {
		return
	}
	a.cfd.mu.Lock()
	if a.cfd.looping {
		a.cfd.mu.Unlock()
		return
	}
	a.cfd.looping = true
	a.cfd.mu.Unlock()
	go func() {
		for {
			if a.cfdStep(context.Background()) {
				a.cfd.mu.Lock()
				if !a.cfd.job.open() { // ein neuer Auftrag in der Zwischenzeit läuft weiter
					a.cfd.looping = false
					a.cfd.mu.Unlock()
					return
				}
				a.cfd.mu.Unlock()
			}
			time.Sleep(cfdPoll)
		}
	}()
}

// cfdStep führt den Auftrag einen Schritt weiter; true = beendet. „laden“ läuft ohne Sperre, alle
// anderen Schritte über cfdAdvance (cfd_steps.go).
func (a *updateAgent) cfdStep(ctx context.Context) bool {
	j, _ := a.cfdSnapshot()
	if !j.open() {
		return true
	}
	if j.Step == cfdStepFetch {
		a.cfdFetch(ctx, j)
	} else if cfdLockedStep(j.Step) {
		a.cfdAdvance(ctx, &j, func() error { return a.cfdPut(j) })
	}
	cur, _ := a.cfdSnapshot()
	return !cur.open()
}

// cfdFinish beendet den Auftrag, trägt das Ergebnis als „letzter Lauf“ ein und gibt die Sperre frei
// (läuft die Einheit noch, erst wenn sie endet).
func (a *updateAgent) cfdFinish(j *cfdJob, outcome, msg string) {
	now := a.now()
	j.Outcome, j.Result, j.EndedAt = outcome, msg, now
	if err := a.cfdPut(*j); err != nil {
		// das Ende gilt trotzdem (sonst liefe der Auftrag weiter); der Zustand vermerkt, dass es nicht gespeichert ist
		a.cfd.mu.Lock()
		j.Seq = max(a.cfd.job.Seq, j.Seq) + 1
		a.cfd.job = *j
		a.cfd.mu.Unlock()
		msg += " (Ergebnis nicht gespeichert)"
		log.Printf("cloudflared: Ende des Auftrags %s nicht gespeichert: %v", j.ID, err)
	}
	lr := cfdLastRun{ID: j.ID, Kind: j.Kind, From: j.From, To: j.To, Outcome: outcome, Message: msg, Journal: j.Journal,
		ConsoleCmd: j.ConsoleCmd, At: now, OK: outcome == cfdOutOK}
	a.cfdStateUpdate(func(s *cfdState) {
		cfdCarryBroken(s) // alte Zustandsdatei: die Störung aus dem bisherigen letzten Lauf übernehmen
		s.LastRun = &lr
		switch outcome {
		case cfdOutBroken, cfdOutUnclear:
			br := lr
			s.BrokenRun = &br
		case cfdOutOK, cfdOutBack: // nur wenn der Tunnel geprüft wurde, ist die Störung vorbei
			if j.TunnelVerified {
				s.BrokenRun = nil
			}
		}
	})
	a.cfd.mu.Lock()
	r := a.cfd.release
	a.cfd.release = nil
	a.cfd.noLockAt = time.Time{} // die Frist „Sperre fehlt“ gehört dem Auftrag
	a.cfd.mu.Unlock()
	if r != nil { // zuerst die Sperre: sie wartet nicht auf eine langsame Statusabfrage (statMu)
		a.osReleaseAfterUnit(r, j.Unit)
	}
	a.cfd.statMu.Lock() // der Zwischenspeicher des Stands stammt aus dem Auftrag: nach dem Ende neu lesen (cfd_api.go)
	a.cfd.stat = cfdStat{}
	a.cfd.statMu.Unlock()
	log.Printf("cloudflared: Auftrag %s beendet: %s – %s", j.ID, outcome, msg)
}

// ── Schritt „laden“ ───────────────────────────────────────────────────────

// cfdFetch lädt und prüft das Ziel und den Rückweg (ohne Sperre), nimmt dann die Sperre und schaltet auf
// „einspielen“. Jeder Fehler hier ist „fehlgeschlagen“: nichts wurde verändert, die Version gilt nicht
// als gescheitert.
func (a *updateAgent) cfdFetch(pctx context.Context, j cfdJob) {
	ctx, cancel := context.WithCancel(pctx)
	a.cfd.mu.Lock()
	a.cfd.stepCancel = cancel
	a.cfd.mu.Unlock()
	defer func() {
		a.cfd.mu.Lock()
		a.cfd.stepCancel = nil
		a.cfd.mu.Unlock()
		cancel()
	}()
	abortedBy := func() string {
		cur, _ := a.cfdSnapshot()
		if cur.ID == j.ID {
			return cur.AbortedBy
		}
		return ""
	}
	// stopped: wurde abgebrochen (dann ist der Auftrag beendet) oder endet der Agent (dann später weiter)?
	finished := false // der Abbruch beendet den Auftrag nur einmal
	stopped := func() bool {
		if finished {
			return true
		}
		if by := abortedBy(); by != "" {
			finished = true
			a.cfdFinish(&j, cfdOutAborted, "Abgebrochen von "+by)
			return true
		}
		return pctx.Err() != nil
	}
	fail := func(msg string) {
		if !stopped() {
			a.cfdFinish(&j, cfdOutFailed, msg)
		}
	}
	if stopped() {
		return
	}
	_, st := a.cfdSnapshot()
	asset, kind, ok := cfdAssetOf(j.Art, j.Arch)
	if !ok {
		fail(errCfdNoAsset.Error())
		return
	}
	verify := func(f cfdFile) error {
		if kind == "deb" {
			return a.cfdVerifyDeb(ctx, f, j.Arch)
		}
		return a.cfdVerifyBinary(ctx, f)
	}
	fetch := func(version string) (cfdFile, error) {
		var rel cfdRelease
		found := false
		for _, r := range st.Releases {
			if r.Version == version {
				rel, found = r, true
				break
			}
		}
		if !found {
			var err error
			if rel, err = a.cfdFetchRelease(ctx, version); err != nil {
				return cfdFile{}, err
			}
		}
		f, err := a.cfdDownload(ctx, rel, asset, j.Arch, kind)
		if err != nil {
			return cfdFile{}, err
		}
		if err := verify(f); err != nil {
			return cfdFile{}, err
		}
		return f, nil
	}

	var target cfdFile
	var err error
	switch j.Kind {
	case cfdKindRollback: // die vorige Version liegt schon im Zwischenspeicher
		target = j.File
		if !target.ok() {
			fail("Die Datei der vorigen Version ist nicht mehr in Ordnung – nichts eingespielt")
			return
		}
	case cfdKindRestart: // es gibt nichts zu laden, nur den Rückweg
	default:
		if target, err = fetch(j.To); err != nil {
			fail(err.Error())
			return
		}
	}
	if stopped() {
		return
	}

	// Rückweg: die bekannte Datei der installierten Version, sonst von GitHub, sonst Kopie des Programms
	var fb cfdFile
	if st.Current.Version == j.From && st.Current.ok() {
		fb = st.Current
	} else if f, err := fetch(j.From); err == nil {
		fb = f
	} else if !stopped() {
		f, err := a.cfdEmergencyCopy(ctx, j)
		switch {
		case err == nil:
			fb = f
		case j.NoFallback: // nach Rückfrage bestätigt: ohne Rückweg weiter
		case j.Kind == cfdKindRestart:
			fail("Kein Rückweg – nichts neu gestartet")
			return
		default:
			fail("Kein Rückweg – nichts eingespielt")
			return
		}
	}
	if fb.ok() {
		j.NoFallback = false // ein Rückweg liegt vor: der Rückfall wird genutzt
	}
	if stopped() {
		return
	}
	a.cfdCacheKeep(target, fb, st.Current, st.Previous)

	// Sperre: kurze Besitzer (ESPHome, Netz, Prüfung) abwarten, ein langer Auftrag gibt sofort auf
	var release func()
	err = a.waitShortLock(ctx, 6, 10*time.Second, func() error {
		r, busy := a.lockTryExclusive(lockCloudflared)
		if busy != "" {
			return newLockBusy(busy)
		}
		release = r
		return nil
	})
	if err != nil {
		fail(err.Error())
		return
	}
	a.cfd.mu.Lock()
	a.cfd.release = release
	a.cfd.mu.Unlock()
	if stopped() {
		return
	}
	if h := a.cfdBeforeInstall; h != nil {
		h()
	}
	if j.Kind != cfdKindRestart { // unter der Sperre noch einmal lesen: wer inzwischen etwas anderes eingespielt hat, wird nicht überschrieben
		if inst := a.cfdDetect(ctx); inst.Err != "" || inst.Version != j.From {
			fail("Die installierte Version hat sich seit dem Start geändert – fehlgeschlagen, nichts geändert")
			return
		}
	}
	j.File, j.Fallback = target, fb
	by, err := a.cfdBeginInstall(&j)
	switch {
	case by != "":
		a.cfdFinish(&j, cfdOutAborted, "Abgebrochen von "+by)
	case err != nil:
		// ohne gesicherten Stand nichts einspielen: ein Neustart des Agenten würde den Auftrag nicht finden
		a.cfdFinish(&j, cfdOutFailed, osNotSavedMsg+" – nichts eingespielt: "+err.Error())
	}
}

// cfdEmergencyCopy kopiert das jetzige Programm als Rückweg, wenn GitHub die alte Version nicht mehr hat:
// das laufende Programm über die Prozesskennung, sonst die installierte Datei.
func (a *updateAgent) cfdEmergencyCopy(ctx context.Context, j cfdJob) (cfdFile, error) {
	if svc, err := a.cfdServiceState(ctx); err == nil && (svc.Active || svc.Activating) && svc.MainPID > 0 {
		return a.cfdCopyRunning(svc.MainPID, j.From, j.Arch)
	}
	src := a.cfdUsrBinPath()
	if j.Art == cfdArtBinary {
		src = filepath.Join(a.cfdBinDirPath(), "cloudflared")
	}
	return a.cfdCopyFrom(src, j.From, j.Arch)
}

// cfdHasWayBack: gibt es für den Neustart einen Rückweg auf die laufende Version? Die bekannte Datei, die
// Version auf GitHub oder das laufende Programm selbst (lesbar über die Prozesskennung).
func (a *updateAgent) cfdHasWayBack(ctx context.Context, st cfdState, svc cfdService, running, asset string) bool {
	if st.Current.Version == running && st.Current.ok() {
		return true
	}
	rel, found := cfdRelease{}, false
	for _, r := range st.Releases {
		if r.Version == running {
			rel, found = r, true
			break
		}
	}
	if !found {
		var err error
		if rel, err = a.cfdFetchRelease(ctx, running); err != nil {
			rel = cfdRelease{}
		}
	}
	if _, ok := rel.asset(asset); ok && rel.Version == running {
		return true
	}
	if svc.MainPID > 0 {
		if f, err := os.Open(filepath.Join(a.cfdProcRootPath(), fmt.Sprint(svc.MainPID), "exe")); err == nil {
			_ = f.Close()
			return true
		}
	}
	return false
}

// cfdRunningVersion liest die Version des laufenden Programms über /proc/<pid>/exe („--version“); "" = nicht lesbar.
func (a *updateAgent) cfdRunningVersion(ctx context.Context, pid int) string {
	c, cancel := context.WithTimeout(ctx, cfdVerifyBinTimeout)
	defer cancel()
	out, err := a.cfdExec(c, filepath.Join(a.cfdProcRootPath(), fmt.Sprint(pid), "exe"), "--version")
	if err != nil {
		return ""
	}
	return cfdVersionIn(string(out))
}
