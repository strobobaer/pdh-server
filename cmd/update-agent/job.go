package main

// Update auf dem Einzelserver (docs/superpowers/specs/2026-10-30-verbund-update-design.md §5.3):
// Der Agent führt den ganzen Auftrag selbst aus – im Hintergrund bauen,
// Countdown, Sperre, Sicherung vor dem Update, Neustart mit X, prüfen, bei
// Fehler Datenbank und alten Stand zurück. Phasen und Anzeige wie der
// Auftrag von pdh-ha (ha.UpdateJob, Art „alle nacheinander“ → „Neustart“).
// Der Auftrag liegt in <drStateDir>/update-job.json und läuft nach einem
// Neustart des Agenten (am Ende von --finish bzw. --rollback) in derselben
// Phase weiter. Host-Befehle: job_host.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pdh/internal/ha"
)

// Quellen eines Auftrags (wie pdh-ha).
const (
	srcButton = "knopf"
	srcWindow = "zeitplan"
)

const (
	jobVerifyWait = 10 * time.Minute // Prüffrist der neuen bzw. alten Version
	jobPoll       = 3 * time.Second
	jobSelf       = "self" // Schlüssel des Alt-Commits in UpdateJob.Old
)

// Schritte im Zurücksetzen (singleJob.RbStep).
const (
	rbStop    = "stop"
	rbProgram = "program" // nur in Aufträgen von vor 0.82.550 (jobLegacy)
	rbRestore = "restore" // Sicherung in eine zweite Datenbank
	rbSwap    = "swap"    // Programm und Datenbank tauschen, unter der Startsperre (start_lock.go)
	rbScript  = "script"
	rbVerify  = "verify"
	rbKeep    = "keep"   // entschieden: die neue Version bleibt. Ab hier wird nur noch abgeschlossen, nie mehr eingespielt
	rbLegacy  = "legacy" // Auftrag eines älteren Agenten: altes Programm schon eingesetzt, Datenbank noch neu
)

// rbMaxTries: So oft wird ein abgebrochener Lauf von --rollback nach einem Neustart und der Tausch der Datenbanken wiederholt.
const rbMaxTries = 3

// singleJob: Auftrag auf dem Einzelserver (update-job.json).
type singleJob struct {
	Job          ha.UpdateJob `json:"job"`
	CountdownMin int          `json:"countdown_min"`
	LockMaxMin   int          `json:"lock_max_min"`
	Dump         string       `json:"dump"`      // Sicherung vor dem Update (pg_dump -Fc)
	Finishing    bool         `json:"finishing"` // --finish gestartet: Programm und Datenbank evtl. schon neu
	RbStep       string       `json:"rb_step"`   // nächster Schritt im Zurücksetzen
	RbAt         time.Time    `json:"rb_at"`     // Beginn der Prüfung nach dem Zurücksetzen
	RbTries      int          `json:"rb_tries"`  // Läufe von --rollback in diesem Zurücksetzen
	// Kennungen (OID) vor dem Tausch: zurückgespielte Datenbank und die der neuen Version. Liegt die erste schon unter dem
	// produktiven Namen, ist der Tausch geschehen und wird nie wiederholt.
	RbOldDB string `json:"rb_old_db"`
	RbNewDB string `json:"rb_new_db"`
	RbKept  bool   `json:"rb_kept"` // Zurücksetzen vor dem Tausch abgebrochen: Die neue Version ist geblieben
	// RbMadeDB: Kennung der zweiten Datenbank, die dieser Auftrag angelegt hat. Nur die räumt er wieder weg.
	RbMadeDB string `json:"rb_made_db"`
	RbWhy    string `json:"rb_why"`   // rbKeep: Grund für die Meldung
	RbStart  bool   `json:"rb_start"` // rbKeep: pdh danach wieder starten
	// NoLockMax: nach einer langen Unterbrechung fortgesetzt – für die Prüfung gilt nur noch jobVerifyWait
	NoLockMax bool `json:"no_lock_max"`
	// WithOS: Haken „Betriebssystem mit einspielen“ beim Start (Wert bleibt, auch wenn der Haken später fällt)
	WithOS bool    `json:"with_os"`
	OS     osSteps `json:"os"` // Pakete nach dem Neustart mit der neuen Version (Phase UpRelease)
}

type jobRuntime struct {
	mu       sync.Mutex
	job      singleJob // Phase leer = kein Auftrag
	looping  bool
	saveMu   sync.Mutex
	rbMu     sync.Mutex  // Zurücksetzen und Freigabe der Startsperre nie gleichzeitig (start_lock.go)
	startDue atomic.Bool // pdh ist freigegeben, läuft aber noch nicht (start_lock.go)
	release  func()      // gemeinsame Sperre des Auftrags (os_update.go), von jobFinish freigegeben; mu
}

// jobNotReady: Prüfung „alles grün“ nicht bestanden (HTTP 409).
type jobNotReady struct {
	reason string
	hints  []string
	faulty bool // Ziel ist als fehlerhaft gemerkt (Zeitplan überspringt es)
}

func (e jobNotReady) Error() string { return e.reason }

func singleJobFile() string { return filepath.Join(drStateDir(), "update-job.json") }

func jobEnded(j ha.UpdateJob) bool {
	return j.Phase == ha.UpNone || j.Phase == ha.UpDone || j.Phase == ha.UpFailed
}

// singleJobActive: ist ein Auftrag (PDH-Update oder Betriebssystem) offen?
func (a *updateAgent) singleJobActive() bool {
	a.sj.mu.Lock()
	open := !jobEnded(a.sj.job.Job)
	a.sj.mu.Unlock()
	return open || a.osJobOpen()
}

// loadSingleJob: beim Start des Agenten; ein offener Auftrag läuft weiter.
func (a *updateAgent) loadSingleJob() {
	b, err := os.ReadFile(singleJobFile())
	if err != nil {
		return
	}
	var s singleJob
	if err := json.Unmarshal(b, &s); err != nil {
		log.Printf("update: update-job.json nicht lesbar: %v", err)
		return
	}
	if s.Job.Phase == ha.UpVerifyNew {
		a.jobGrace(&s)
	}
	a.sj.mu.Lock()
	a.sj.job = s
	a.sj.mu.Unlock()
	if !jobEnded(s.Job) {
		log.Printf("update: Auftrag %s wird in Phase %s fortgesetzt", s.Job.ID, s.Job.Phase)
		// der Auftrag hält die gemeinsame Sperre auch nach dem Neustart des Agenten
		release, _ := a.lockAcquire(lockPDH)
		a.sj.mu.Lock()
		a.sj.release = release
		a.sj.mu.Unlock()
		a.jobKick()
	} else if s.OS.Unit != "" {
		// Einheit der Pakete läuft noch (z. B. nach „dauert zu lange“): Sperre halten, bis sie endet
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		active := a.osUnitIsActive(ctx, s.OS.Unit)
		cancel()
		if active {
			if release, busy := a.lockTryExclusive(lockPDH); busy == "" {
				a.osWaitUnit(s.OS.Unit, release)
			}
		}
	}
}

// jobGrace: Der Auftrag prüft nach einer Unterbrechung weiter. Sind die Fristen dabei (fast) abgelaufen, bekommt
// die neue Version noch einmal die normale Prüffrist – das PDH startet vielleicht gerade erst.
func (a *updateAgent) jobGrace(s *singleJob) {
	const least = 2 * time.Minute
	now := a.now()
	if now.Sub(s.Job.LockedAt) < time.Duration(s.LockMaxMin)*time.Minute-least && now.Sub(s.Job.PhaseAt) < jobVerifyWait-least {
		return
	}
	s.Job.PhaseAt, s.NoLockMax = now, true
}

// jobPut übernimmt den Stand eines Schritts und speichert ihn. Ein
// inzwischen eingegangener Abbruch bleibt erhalten.
func (a *updateAgent) jobPut(s singleJob) error {
	a.sj.saveMu.Lock()
	defer a.sj.saveMu.Unlock()
	a.sj.mu.Lock()
	cur := a.sj.job.Job
	if cur.ID == s.Job.ID && cur.AbortedBy != "" && s.Job.AbortedBy == "" {
		s.Job.AbortedBy = cur.AbortedBy
	}
	s.Job.Seq = max(cur.Seq, s.Job.Seq) + 1
	a.sj.job = s
	a.sj.mu.Unlock()
	err := a.writeState(singleJobFile(), s)
	if err != nil {
		log.Printf("update: update-job.json nicht gespeichert: %v", err)
	}
	return err
}

func (a *updateAgent) jobView() ha.UpdateView {
	if a.osJobPreferred() {
		return a.osJobView() // Auftrag „Betriebssystem“ (os_job.go)
	}
	a.sj.mu.Lock()
	s := a.sj.job
	a.sj.mu.Unlock()
	return s.Job.View(a.now(), time.Duration(s.LockMaxMin)*time.Minute, a.windowSnapshot().Faulty)
}

// startSingleJob legt den Auftrag an (Ziel: Stand des Update-Zweigs).
// force (nur Knopf): trotz nicht grün.
func (a *updateAgent) startSingleJob(ctx context.Context, source string, force bool) ([]string, error) {
	if a.mode != "systemd" {
		return nil, errors.New(dockerNotAvailMsg)
	}
	if _, cluster, err := a.haCluster(ctx); err != nil {
		return nil, fmt.Errorf("pdh-ha nicht erreichbar: %w", err)
	} else if cluster {
		return nil, errors.New("Im Verbund startet pdh-ha das Update")
	}
	if a.osJobOpen() {
		return nil, errors.New("Ein Betriebssystem-Update läuft bereits")
	}
	if a.singleJobActive() {
		return nil, errors.New("Ein Update-Auftrag läuft bereits")
	}
	if _, present, _ := startLockGet(); present {
		return nil, errors.New("Eine Startsperre liegt. " + startLockSay())
	}
	a.mu.RLock()
	running := a.status.Running
	a.mu.RUnlock()
	if running {
		return nil, errors.New("Ein Update läuft bereits")
	}
	// gemeinsame Sperre bis zum Ende des Auftrags (jobFinish); bei jedem Fehler wieder frei
	// Neuer Start: die Sperre muss ganz frei sein (auch nicht vom beendeten kombinierten Auftrag,
	// dessen Paket-Einheit noch läuft); nur der geschachtelte Aufruf in jobScript teilt sie.
	release, busy := a.lockTryExclusive(lockPDH)
	switch busy {
	case "":
	case lockOS:
		return nil, &lockBusyError{Owner: lockOS, Msg: "Ein Betriebssystem-Update läuft bereits"}
	default:
		return nil, newLockBusy(busy)
	}
	held := true
	defer func() {
		if held {
			release()
		}
	}()
	target, old, err := a.updateTarget(ctx)
	if err != nil {
		return nil, err
	}
	ws := a.windowSnapshot()
	if source == srcWindow && commitIn(ws.Faulty, target) {
		return nil, jobNotReady{reason: "Neue Version " + shortSHA(target) + " ist als fehlerhaft gemerkt", faulty: true}
	}
	var hints []string
	configured, baseOK, _ := a.drBackupReport()
	free, known := a.freeSpaceFn()(a.repoDir)
	if !known {
		free, hints = math.MaxInt64, append(hints, "Freier Platz nicht geprüft")
	}
	ok, reason, h := ha.UpdateReady(ha.ReadyObs{Mode: ha.Single, BackupConfigured: configured, LastBaseOK: baseOK, FreeSelf: free})
	hints = append(hints, h...)
	if !ok && !force {
		return nil, jobNotReady{reason: reason, hints: hints}
	}
	if !ok {
		hints = append(hints, "Trotz „"+reason+"“ gestartet")
	}
	if n, known := a.freeSpaceFn()(drStateDir()); known && n < ha.UpdateMinFree {
		msg := "Weniger als 2 GB frei für die Sicherung vor dem Update (" + drStateDir() + ")"
		if !force {
			return nil, jobNotReady{reason: msg, hints: hints}
		}
		hints = append(hints, "Trotz „"+msg+"“ gestartet")
	}
	oldVersion, _ := a.git(ctx, "show", old+":VERSION")
	win := ws.Window
	if win.Validate() != nil {
		win = ha.DefaultWindow()
	}
	now := a.now()
	s := singleJob{
		Job: ha.UpdateJob{ID: "einzel-" + now.UTC().Format("20060102T150405Z"), Kind: ha.UpdateSequential, Source: source,
			Target: target, OldVersion: oldVersion, Old: map[string]string{jobSelf: old},
			Phase: ha.UpPrepare, PhaseAt: now, StartedAt: now},
		CountdownMin: win.CountdownMin, LockMaxMin: win.LockMaxMin,
		WithOS: a.osPlanned(ctx), // Haken gilt, wie er beim Start steht
		Dump:   filepath.Join(drStateDir(), "vor-update-"+target+".dump"),
	}
	a.sj.mu.Lock()
	if !jobEnded(a.sj.job.Job) {
		a.sj.mu.Unlock()
		return nil, errors.New("Ein Update-Auftrag läuft bereits")
	}
	a.sj.job = singleJob{}
	if a.sj.release != nil {
		a.sj.release() // Rest eines früheren Auftrags
	}
	a.sj.release, held = release, false
	a.sj.mu.Unlock()
	jobRemoveOldDumps()
	a.jobPut(s)
	a.jobKick()
	return hints, nil
}

// jobKick startet die Schleife des Auftrags (höchstens eine).
func (a *updateAgent) jobKick() {
	if a.jobManual {
		return
	}
	a.sj.mu.Lock()
	if a.sj.looping {
		a.sj.mu.Unlock()
		return
	}
	a.sj.looping = true
	a.sj.mu.Unlock()
	go func() {
		for {
			if a.jobStep(context.Background()) {
				a.sj.mu.Lock()
				if jobEnded(a.sj.job.Job) && !a.osJobOpen() {
					a.sj.looping = false
					a.sj.mu.Unlock()
					return
				}
				a.sj.mu.Unlock()
			}
			time.Sleep(jobPoll)
		}
	}()
}

// jobStep führt den Auftrag einen Schritt weiter; true = beendet.
func (a *updateAgent) jobStep(ctx context.Context) bool {
	if a.osJobOpen() {
		return a.osJobStep(ctx) // Auftrag „Betriebssystem“ (os_job.go)
	}
	a.sj.mu.Lock()
	s := a.sj.job
	a.sj.mu.Unlock()
	if jobEnded(s.Job) {
		return true
	}
	orig := s
	j := &s.Job
	now := a.now()
	switch j.Phase {
	case ha.UpPrepare:
		a.jobPrepare(ctx, &s)
	case ha.UpCountdown:
		switch {
		case j.AbortedBy != "":
			a.jobFinish(&s, ha.UpFailed, "Abgebrochen von "+j.AbortedBy+a.jobUndoCheckout(ctx, &s), false)
		case !now.Before(j.CountdownUntil):
			a.jobEnter(&s, ha.UpLocked)
			j.LockedAt = now
		}
	case ha.UpLocked:
		a.jobLocked(ctx, &s)
	case ha.UpVerifyNew:
		lockMax := time.Duration(s.LockMaxMin) * time.Minute
		herr := error(nil)
		if j.AbortedBy == "" {
			herr = a.pdhHealthy(ctx, j.TargetVersion, j.Target)
		}
		switch {
		case j.AbortedBy != "":
			a.jobRollback(&s, "Abgebrochen von "+j.AbortedBy, false)
		case herr == nil:
			a.jobEnter(&s, ha.UpRelease)
		case !s.NoLockMax && now.Sub(j.LockedAt) >= lockMax:
			a.jobRollback(&s, "Höchstdauer der Sperre überschritten", true)
		case now.Sub(j.PhaseAt) >= jobVerifyWait:
			a.jobRollback(&s, "Neue Version antwortet nicht: "+herr.Error(), true)
		}
	case ha.UpRelease:
		if s.WithOS && s.OS.Step != "done" {
			// Haken „Betriebssystem mit einspielen“: erst die Pakete, die Datenbank-Sperre bleibt bis zum Ende
			if !a.jobOSStep(ctx, &s) {
				return false // Agent wird beendet: der gesicherte Stand gilt
			}
			if s.OS.Step != "done" {
				break
			}
		}
		a.jobUnlock(ctx, &s)
		a.jobFinish(&s, ha.UpDone, jobName(*j)+" abgeschlossen"+jobOSSuffix(s), false)
	case ha.UpRollback:
		a.jobRollbackStep(ctx, &s)
	default:
		a.jobFinish(&s, ha.UpFailed, "Unbekannte Phase "+string(j.Phase), false)
	}
	if !reflect.DeepEqual(s, orig) {
		// beim Warten (Countdown, Prüfen) nicht in jedem Takt schreiben
		if err := a.jobPut(s); err != nil && orig.Job.Phase == ha.UpRollback && jobEnded(s.Job) {
			// Auf dem Datenträger steht noch ein offenes Zurücksetzen. Nach einem Neustart spielte es die Sicherung noch einmal
			// ein, und alles seither Gebuchte wäre weg. Entfernen geht auch bei vollem Datenträger.
			if rerr := os.Remove(singleJobFile()); rerr != nil {
				log.Printf("update: ALARM: beendeter Auftrag nicht entfernt: %v", rerr)
			}
			_ = syncPath(drStateDir())
		}
	}
	return jobEnded(s.Job)
}

// jobPrepare: im Hintergrund bauen (laufendes pdh unverändert), dann Countdown.
func (a *updateAgent) jobPrepare(ctx context.Context, s *singleJob) {
	j := &s.Job
	if j.AbortedBy != "" {
		a.jobFinish(s, ha.UpFailed, "Abgebrochen von "+j.AbortedBy, false)
		return
	}
	if err := a.jobScript(ctx, "--commit", j.Target, "--no-restart"); err != nil {
		// Nur ein Fehler beim Bauen spricht gegen X. Abruf/Netz, Ziel nicht im
		// Zweig oder ein anderer Lauf nicht – der Checkout steht dann noch auf Alt.
		head, herr := a.git(ctx, "rev-parse", "HEAD")
		switch {
		case errors.Is(err, errUpdateBusy):
			a.jobFinish(s, ha.UpFailed, err.Error(), false)
		case ha.InstallUnchanged(err.Error()):
			// A1: install_update.sh hat vor jeder Änderung verweigert (z. B.
			// Ziel nicht neuer) – nichts zurückzudrehen, X nicht fehlerhaft.
			a.jobFinish(s, ha.UpFailed, "Vom Update-Skript abgelehnt: "+err.Error(), false)
		case herr == nil && head == j.Old[jobSelf]:
			a.jobFinish(s, ha.UpFailed, "Neue Version nicht abgerufen: "+err.Error(), false)
		default:
			a.jobFinish(s, ha.UpFailed, "Neue Version konnte nicht gebaut werden: "+err.Error()+a.jobUndoCheckout(ctx, s), herr == nil)
		}
		return
	}
	if a.newProgramIn(j.Target) {
		// etwa nach einem Zurücksetzen, bei dem das alte Programm fehlte und die neue Version blieb
		a.jobFinish(s, ha.UpFailed, jobName(*j)+" nicht nötig: Diese Version ist auf dem Server schon eingesetzt. Meldet das PDH noch eine andere "+
			"Version, bitte einmalig im PDH-Ordner sudo ./install_update.sh ausführen", false)
		return
	}
	if a.stageOf(j.Target) != stageWaiting {
		// Ein älteres Skript setzt das neue Programm schon beim Bauen ein: Startet das PDH im Countdown neu, änderte
		// es die Datenbank vor der Rückfallkopie. Hier deshalb nicht weitermachen.
		a.jobFinish(s, ha.UpFailed, "Das Update-Skript auf dem Server passt nicht zum Update-Agenten – bitte einmalig im PDH-Ordner "+
			"sudo ./install_update.sh ausführen"+a.jobUndoCheckout(ctx, s), false)
		return
	}
	j.TargetVersion, _ = a.git(ctx, "show", j.Target+":VERSION")
	a.jobEnter(s, ha.UpCountdown)
	j.CountdownUntil = j.PhaseAt.Add(time.Duration(s.CountdownMin) * time.Minute)
}

// jobLocked: Sperre in der Datenbank, Sicherung vor dem Update, Neustart mit X.
func (a *updateAgent) jobLocked(ctx context.Context, s *singleJob) {
	j := &s.Job
	if s.Finishing {
		// Der Agent ist neu gestartet: am Ende von --finish oder mittendrin (Neustart des Rechners, Stromausfall).
		expired := a.now().Sub(j.LockedAt) >= time.Duration(s.LockMaxMin)*time.Minute
		switch st := a.stageOf(j.Target); {
		case st == stageWaiting && j.AbortedBy == "" && expired:
			s.Finishing = false
			a.jobAbandon(ctx, s, "Unterbrochen vor dem Einsetzen, Höchstdauer der Sperre überschritten")
		case st == stageWaiting:
			// Noch das alte Programm; es kann seit der Sicherung gelaufen sein. Sperre und Sicherung daher neu.
			log.Printf("update: vor dem Einsetzen unterbrochen – Sicherung und Einsetzen werden wiederholt")
			s.Finishing = false
		case st == stageHalf && j.AbortedBy == "":
			// auch nach Ablauf der Sperre: Die neue Version lief evtl. schon, es fehlt nur der Rest
			log.Printf("update: beim Einsetzen unterbrochen – der Abschluss wird zu Ende geführt")
			a.jobRunFinish(ctx, s, true)
		default:
			a.jobEnter(s, ha.UpVerifyNew) // prüfen entscheidet
			a.jobGrace(s)
		}
		return
	}
	if j.AbortedBy != "" {
		a.jobAbandon(ctx, s, "Abgebrochen von "+j.AbortedBy)
		return
	}
	if a.stageOf(j.Target) != stageWaiting {
		// Jemand hat inzwischen von Hand eingegriffen. Eine Kopie von jetzt wäre womöglich schon geändert.
		a.jobAbandon(ctx, s, "Das vorbereitete Update liegt nicht mehr unverändert bereit")
		return
	}
	db, err := a.jobDBEnv()
	if err == nil {
		db["PDH_UPD_COMMIT"] = j.Target
		db["PDH_UPD_NOT_BEFORE"] = strconv.FormatInt(j.LockedAt.Unix(), 10) // Unix-Sekunden (R16)
		err = a.jobHost(ctx, jobLockScript, db)
	}
	if err != nil {
		a.jobAbandon(ctx, s, "Sperre nicht gesetzt: "+err.Error())
		return
	}
	db["PDH_UPD_DUMP"] = s.Dump
	// I4: pdh vor der Sicherung stoppen – sonst gingen Schreibvorgänge
	// zwischen Sicherung und Neustart beim Zurückspielen verloren. --finish
	// startet pdh mit der neuen Version, jeder Abbruch davor wieder die alte.
	if err := a.jobStopPDH(ctx); err != nil {
		a.jobAbandon(ctx, s, "pdh vor der Sicherung nicht gestoppt: "+err.Error())
		return
	}
	if err := a.jobHost(ctx, jobDumpScript, db); err != nil {
		a.jobAbandon(ctx, s, "Sicherung vor dem Update fehlgeschlagen: "+err.Error())
		return
	}
	s.Finishing = true
	// vor --finish speichern: Fällt der Rechner danach aus, muss der Agent wissen, dass die Kopie gilt
	if err := a.jobPut(*s); err != nil {
		s.Finishing = false
		a.jobAbandon(ctx, s, "Stand des Auftrags nicht gespeichert: "+err.Error())
		return
	}
	a.jobRunFinish(ctx, s, false)
}

// jobRunFinish setzt das Gebaute ein (Neustart mit X) und geht zur Prüfung über. resumed: Wiederholung nach einer
// Unterbrechung, das neue Programm ist schon eingesetzt.
func (a *updateAgent) jobRunFinish(ctx context.Context, s *singleJob, resumed bool) {
	if err := a.jobScript(ctx, "--finish"); err != nil {
		switch {
		case a.stageOf(s.Job.Target) == stageWaiting:
			// Noch das alte Programm: Die neue Version lief nie, die Datenbank ist unverändert.
			s.Finishing = false
			a.jobAbandon(ctx, s, "Neue Version nicht eingesetzt: "+err.Error())
			return
		case resumed || errors.Is(err, errUpdateBusy):
			// Das neue Programm ist drin; ob es läuft, entscheidet die Prüfung – nicht dieser Fehler.
			log.Printf("update: Abschluss nicht wiederholt (%v) – die Prüfung entscheidet", err)
			a.jobEnter(s, ha.UpVerifyNew)
			a.jobGrace(s)
			return
		}
		a.jobRollback(s, "Neue Version konnte nicht eingesetzt werden: "+err.Error(), true)
		return
	}
	a.jobEnter(s, ha.UpVerifyNew)
	if resumed {
		a.jobGrace(s)
	}
}

// jobAbandon: Fehler in der Sperre vor dem Neustart – Datenbank unverändert,
// nur Checkout zurück; X nicht fehlerhaft.
func (a *updateAgent) jobAbandon(ctx context.Context, s *singleJob, reason string) {
	reason += a.jobUndoCheckout(ctx, s)
	a.jobUnlock(ctx, s)
	if !s.Job.LockedAt.IsZero() {
		// pdh lief evtl. schon nicht mehr (vor der Sicherung gestoppt): alter Stand wieder an
		if err := a.jobHost(ctx, jobStartScript, nil); err != nil {
			log.Printf("update: ALARM: pdh nicht wieder gestartet: %v", err)
			reason += "; pdh nicht wieder gestartet – bitte von Hand prüfen"
		}
	}
	a.jobFinish(s, ha.UpFailed, reason, false)
}

// jobStopPDH stoppt pdh und prüft, dass es wirklich steht.
func (a *updateAgent) jobStopPDH(ctx context.Context) error {
	if err := a.jobHost(ctx, jobStopScript, nil); err != nil {
		return err
	}
	if a.pdhActive(ctx) {
		a.sleepFn()(5 * time.Second)
		if a.pdhActive(ctx) {
			return errors.New("pdh läuft noch")
		}
	}
	return nil
}

// jobRollback: Zurücksetzen beginnen (Datenbank aus der Sicherung, alter Stand).
func (a *updateAgent) jobRollback(s *singleJob, reason string, faulty bool) {
	a.jobEnter(s, ha.UpRollback)
	s.Job.Result, s.Job.MarkFaulty = reason, faulty
	s.RbStep, s.RbAt, s.RbTries, s.RbOldDB, s.RbNewDB = rbStop, time.Time{}, 0, "", ""
	s.RbMadeDB, s.RbKept, s.RbWhy, s.RbStart = "", false, "", false
	log.Printf("update: Zurücksetzen beginnt (%s). Bitte nicht eingreifen, bis hier das Ende steht", reason)
	if !s.Finishing {
		s.RbStep = rbScript
	}
}

// jobRollbackStep: pdh stoppen, Sicherung in eine zweite Datenbank, Programm und Datenbank unter der Startsperre tauschen,
// alten Stand einspielen (startet pdh und den Agenten neu), prüfen, Freigabe. Bis zum Tausch ändert ein Fehler nichts:
// Die neue Version bleibt mit ihrer Datenbank.
func (a *updateAgent) jobRollbackStep(ctx context.Context, s *singleJob) {
	j := &s.Job
	old := j.Old[jobSelf]
	if !s.Finishing {
		a.jobAbandon(ctx, s, j.Result)
		return
	}
	a.sj.rbMu.Lock()
	defer a.sj.rbMu.Unlock()
	if !a.jobRollbackResume(ctx, s) {
		return
	}
	if s.RbStep == rbVerify && s.RbAt.IsZero() && s.RbTries < rbMaxTries && installUnfinished(old) {
		log.Printf("update: Zurückdrehen wurde unterbrochen – wird wiederholt")
		s.RbStep = rbScript
	}
	for {
		switch s.RbStep {
		case rbStop:
			switch {
			case !a.newProgramIn(j.Target):
				// Jemand hat von Hand eingegriffen: nichts anfassen, auch nicht starten oder stoppen.
				a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: In bin/pdh liegt nicht mehr die neue Version. Es wurde nichts verändert", false)
				return
			case !programKept(old):
				a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: Das bisherige Programm ist nicht (unverändert) aufgehoben. "+keptNew(j), true)
				return
			}
			if err := a.jobStopPDH(ctx); err != nil {
				a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: PDH ließ sich nicht stoppen ("+err.Error()+"). "+keptNew(j), true)
				return
			}
			s.RbStep = rbRestore
		case rbRestore:
			if err := a.jobRestore(ctx, s); err != nil {
				a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: "+err.Error()+". "+keptNew(j), true)
				return
			}
		case rbLegacy:
			if !a.jobLegacy(ctx, s) {
				return // der Auftrag bleibt offen, pdh aus
			}
		case rbSwap:
			state, err := a.jobSwap(ctx, s)
			switch state {
			case pairOld:
				if !a.jobSwapped(ctx, s) {
					return
				}
			case pairNew:
				if err == nil {
					err = errors.New("Tausch nicht ausgeführt")
				}
				a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: "+err.Error()+". "+keptNew(j), true)
				return
			default:
				a.jobRollbackWait(err)
				return // der Auftrag bleibt offen
			}
		case rbScript:
			s.RbStep, s.RbAt = rbVerify, time.Time{}
			s.RbTries++
			a.jobPut(*s) // der Agent startet am Ende von --rollback neu
			if err := a.jobScript(ctx, "--rollback", old); err != nil {
				msg := "; alter Stand nicht eingespielt: " + err.Error()
				held := strings.Contains(err.Error(), drRollbackHeld)
				if held || a.programIs(old) {
					// Das alte Programm ist schon zurück: Es läuft auch ohne den vollständigen Lauf. Angehalten
					// (dr_rollback.go): dasselbe; war pdh nicht zu stoppen, läuft weiter die neue Version mit ihrer Datenbank.
					if serr := a.startPDH(ctx); serr == nil {
						if a.newProgramIn(j.Target) {
							msg += " (die neue Version läuft weiter)"
						} else {
							msg += " (das bisherige Programm läuft wieder)"
						}
						j.Result += msg
						s.RbAt = a.now()
						break
					} else {
						msg += "; pdh nicht gestartet: " + serr.Error()
					}
				}
				log.Printf("update: ALARM: Zurückdrehen, Lauf %d: %s", s.RbTries, strings.TrimPrefix(msg, "; "))
				if s.RbTries < rbMaxTries {
					a.sleepFn()(30 * time.Second)
					s.RbStep = rbScript
					break
				}
				j.Result += msg
			}
			s.RbAt = a.now()
		default: // rbVerify
			now := a.now()
			err := a.pdhHealthy(ctx, j.OldVersion, old)
			if s.RbAt.IsZero() {
				s.RbAt = now
				if err != nil { // nach einem Neustart des Agenten: läuft pdh schon, ändert das nichts
					if serr := a.startPDH(ctx); serr != nil {
						log.Printf("update: ALARM: pdh nicht gestartet: %v", serr)
					}
				}
			}
			if err != nil && now.Sub(s.RbAt) < jobVerifyWait {
				return
			}
			if err == nil {
				a.startDueClear()
			} else {
				j.Result += "; Zurücksetzen nicht abgeschlossen (" + err.Error() + ") – bitte von Hand prüfen"
			}
			a.jobUnlock(ctx, s)
			a.jobFinish(s, ha.UpFailed, j.Result, j.MarkFaulty)
			return
		}
		a.jobPut(*s)
	}
}

// jobUndoCheckout: Checkout und gebaute Dateien zurück auf den alten Stand,
// ohne Neustart (das laufende pdh ist noch der alte Stand). Rückgabe: Zusatz für die Meldung, falls die neue
// Version schon von Hand eingesetzt ist – dann bleibt sie, denn die Datenbank kann schon geändert sein.
func (a *updateAgent) jobUndoCheckout(ctx context.Context, s *singleJob) string {
	if a.newProgramIn(s.Job.Target) {
		log.Printf("update: die neue Version ist schon eingesetzt – nicht zurückgedreht")
		return "; die neue Version wurde inzwischen von Hand eingesetzt und bleibt"
	}
	if err := a.jobScript(ctx, "--rollback", s.Job.Old[jobSelf], "--no-restart"); err != nil {
		log.Printf("update: Checkout nicht zurückgedreht: %v", err)
	}
	return ""
}

// keptNew: Was nach einem Abbruch vor dem Tausch gilt.
func keptNew(j *ha.UpdateJob) string {
	v := j.TargetVersion
	if v == "" {
		v = shortSHA(j.Target)
	}
	return "Die neue Version " + v + " und ihre Datenbank bleiben unverändert"
}

// jobRollbackEnd beendet das Zurücksetzen ohne Tausch: Die neue Version bleibt. start: pdh wieder starten (es wurde gestoppt).
func (a *updateAgent) jobRollbackEnd(ctx context.Context, s *singleJob, why string, start bool) {
	s.RbStep, s.RbKept, s.RbWhy, s.RbStart = rbKeep, true, why, start
	a.jobKeep(ctx, s)
}

// jobKeep schließt die Entscheidung „die neue Version bleibt“ ab. Zuerst steht sie auf dem Datenträger, dann erst fällt die
// Sperre und startet pdh: Sonst spielte ein Neustart die Sicherung über das ein, was inzwischen gebucht wurde.
func (a *updateAgent) jobKeep(ctx context.Context, s *singleJob) {
	j := &s.Job
	if err := a.jobDecided(*s); err != nil {
		a.jobRollbackWait(fmt.Errorf("Entscheidung für die neue Version nicht gespeichert: %w", err))
		return
	}
	a.jobDropPrepared(ctx, s) // vor der Freigabe: Sie kann den Datenträger gefüllt haben
	if _, present, _ := startLockGet(); present {
		released, state, err := a.startLockRelease(ctx)
		if err == nil && !released {
			err = errNoPair
		}
		if err != nil {
			a.jobRollbackWait(err)
			return
		}
		if state == pairOld { // der Tausch ist doch noch durchgegangen
			s.RbStep, s.RbKept, s.RbWhy, s.RbStart = rbScript, false, "", false
			a.jobSwapped(ctx, s)
			return
		}
	}
	j.Result += ". " + s.RbWhy
	if s.RbStart {
		if err := a.startDueSet(); err != nil {
			log.Printf("update: ausstehender Start des PDH nicht gespeichert: %v", err)
		}
		if err := a.startPDH(ctx); err != nil {
			j.Result += "; PDH noch nicht wieder gestartet (" + err.Error() + ") – der Update-Agent versucht es jede Minute, von Hand: „sudo systemctl start pdh“"
		}
	}
	j.Result += ". Nächster Schritt am Server: „sudo journalctl -u pdh -u pdh-update-agent -n 100“, danach bitte von Hand prüfen. Die Sicherung von vor dem Update: " + s.Dump
	log.Printf("update: ALARM: %s", j.Result)
	a.jobUnlock(ctx, s)
	a.jobFinish(s, ha.UpFailed, j.Result, j.MarkFaulty)
}

// jobDecided: nil nur, wenn nach einem Neustart niemand mehr zurücksetzt – die Entscheidung ist gespeichert oder, geht das
// nicht, die Auftragsdatei fort.
func (a *updateAgent) jobDecided(s singleJob) error {
	err := a.jobPut(s)
	if err == nil {
		return nil
	}
	if rerr := os.Remove(singleJobFile()); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return err
	}
	if serr := syncPath(drStateDir()); serr != nil {
		return serr
	}
	log.Printf("update: Auftragsdatei entfernt, damit ein Neustart nicht noch einmal zurücksetzt")
	return nil
}

// jobRollbackWait: gerade nicht feststellbar oder nicht möglich – der nächste Takt versucht es wieder.
func (a *updateAgent) jobRollbackWait(err error) {
	hint := ""
	if _, present, _ := startLockGet(); present {
		hint = ". " + startLockSay()
	}
	log.Printf("update: ALARM: Zurücksetzen wartet: %v%s", err, hint)
	a.sleepFn()(30 * time.Second)
}

// jobRollbackResume stellt nach einer Unterbrechung fest, wo das Zurücksetzen steht. Es zählt, was da ist: Startsperre,
// Kennung der Datenbank und Programm. false = warten oder beendet.
func (a *updateAgent) jobRollbackResume(ctx context.Context, s *singleJob) bool {
	if s.RbStep == rbKeep {
		a.jobKeep(ctx, s)
		return false
	}
	step := s.RbStep
	l, present, err := startLockGet()
	legacy := !present && (s.RbStep == rbProgram || s.RbStep == rbRestore) && s.RbMadeDB == "" && a.oldProgramIn(s.Job.Old[jobSelf])
	if legacy || s.RbStep == rbLegacy {
		s.RbStep = rbLegacy
		return true
	}
	if present {
		state := ""
		if err == nil {
			state, err = a.startLockMatch(ctx, l)
		}
		switch {
		case err != nil:
			a.jobRollbackWait(err)
			return false
		case state != pairOld:
			// Unter der Sperre konnte pdh nicht starten: weitermachen, ohne sie vorher freizugeben. Gespeichert ist rbSwap erst,
			// wenn die Sicherung ganz eingespielt ist; vorher beginnt das Einspielen von vorn.
			if s.RbStep = rbSwap; step == rbStop || step == rbRestore {
				s.RbStep = rbRestore
			}
			return true
		}
		return a.jobSwapped(ctx, s)
	}
	switch {
	case step == rbScript || step == rbVerify:
		return true
	case step != rbSwap && s.RbOldDB == "":
		s.RbStep = rbStop // die Sperre gab es noch nicht: von vorn
		return true
	}
	// Die Sperre gab es schon (RbOldDB steht vor ihr im Auftrag), und sie ist fort.
	oid, err := a.dbOID(ctx, a.pdhEnv("PDH_DATABASE_NAME"))
	if err != nil {
		a.jobRollbackWait(err)
		return false
	}
	switch {
	case s.RbOldDB != "" && oid == s.RbOldDB: // schon getauscht: nie noch einmal einspielen
		if sum := a.programSum(); sum == "" || keptCommit(sum) != s.Job.Old[jobSelf] {
			a.jobRollbackEnd(ctx, s, "Zurücksetzen nicht beendet: Die bisherige Datenbank ist schon zurück, in bin/pdh liegt aber nicht das bisherige Programm. "+
				"Es wurde nichts weiter verändert", false)
			return false
		}
		return a.jobSwapped(ctx, s)
	case s.RbNewDB != "" && oid != s.RbNewDB, !a.newProgramIn(s.Job.Target):
		a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: Programm oder Datenbank wurden inzwischen ersetzt. Es wurde nichts verändert", false)
		return false
	}
	// Von Hand entsperrt: Seitdem kann jemand mit der neuen Version gearbeitet haben.
	a.jobRollbackEnd(ctx, s, "Nicht zurückgesetzt: "+errLockGone.Error()+". "+keptNew(&s.Job), true)
	return false
}

// jobSwapped: Bisheriges Programm und bisherige Datenbank sind da. Die Sperre fällt, PDH startet sofort, der Rest läuft
// danach. false = die Sperre bleibt vorerst.
func (a *updateAgent) jobSwapped(ctx context.Context, s *singleJob) bool {
	if s.RbStep != rbVerify {
		s.RbStep = rbScript
	}
	a.jobPut(*s)
	released, state, err := a.startLockRelease(ctx)
	if err == nil && (!released || state == pairNew) {
		err = errNoPair
	}
	if err != nil {
		a.jobRollbackWait(err)
		return false
	}
	if err := a.startPDH(ctx); err != nil {
		log.Printf("update: pdh nach dem Zurücksetzen noch nicht gestartet: %v", err)
	}
	return true
}

// jobLegacy bringt einen Auftrag von vor 0.82.550 zu Ende: Das bisherige Programm ist schon eingesetzt, die Datenbank noch
// die neue. So darf pdh nicht laufen. Zurück geht es nur vorwärts – die neue Version ist nicht aufgehoben: pdh aus, Sperre,
// Datenbank zurück, Tausch. Gelingt etwas nicht, bleiben Auftrag und Sperre, und pdh bleibt aus. false = warten.
func (a *updateAgent) jobLegacy(ctx context.Context, s *singleJob) bool {
	j := &s.Job
	wait := func(err error) bool {
		a.jobRollbackWait(fmt.Errorf("Zurücksetzen aus einer älteren Version: %w. Das PDH bleibt so lange aus: Bisheriges Programm und neue Datenbank passen nicht zusammen", err))
		return false
	}
	if err := a.jobStopPDH(ctx); err != nil {
		return wait(fmt.Errorf("PDH ließ sich nicht stoppen: %w", err))
	}
	if err := a.jobPut(*s); err != nil {
		return wait(err)
	}
	if err := a.jobNotInCluster(ctx); err != nil {
		return wait(err)
	}
	held, present, err := startLockGet()
	if err != nil {
		return wait(err)
	}
	if !a.oldProgramIn(j.Old[jobSelf]) {
		return wait(errors.New("in bin/pdh liegt nicht mehr das bisherige Programm"))
	}
	if err := a.programSync(); err != nil {
		return wait(err)
	}
	oid, err := a.dbOID(ctx, a.pdhEnv("PDH_DATABASE_NAME"))
	if err == nil && oid == "" {
		err = errors.New("die Datenbank fehlt")
	}
	if err == nil && present && oid != held.New.DB && oid != held.Old.DB {
		err = errDBReplaced
	}
	if err != nil {
		return wait(err)
	}
	swapped, err := a.jobLegacySwapped(ctx, j.PhaseAt)
	if err != nil {
		return wait(err)
	}
	// Das neue Programm kommt nicht zurück: Sein Paar trifft nie zu.
	l := startLock{Old: startPair{a.programSum(), oid}, New: startPair{strings.Repeat("0", 64), "1"}}
	if !swapped {
		if err := a.jobRestoreLocked(ctx, s, l); err != nil {
			a.jobDropPrepared(ctx, s) // Platz; der nächste Versuch legt sie neu an
			s.RbStep = rbLegacy
			a.jobPut(*s)
			return wait(err)
		}
		return true
	}
	s.RbOldDB, s.RbNewDB = l.Old.DB, l.New.DB
	if err := a.startLockArmed(ctx); err != nil {
		return wait(err)
	}
	if err := startLockSet(l); err != nil {
		return wait(err)
	}
	return a.jobSwapped(ctx, s)
}

var errDBReplaced = errors.New("Die Datenbank wurde inzwischen ersetzt")

var errLockGone = errors.New("Die Startsperre wurde vor dem Tausch entfernt, das PDH war seitdem nicht gesperrt")

// jobRestore: Sicherung von vor dem Update in die zweite Datenbank, unter der Startsperre. Ein Fehler heißt: Die neue Version
// und ihre Datenbank sind unverändert.
func (a *updateAgent) jobRestore(ctx context.Context, s *singleJob) error {
	l, present, err := startLockGet() // nach einer Unterbrechung liegt sie schon
	if err != nil {
		return err
	}
	if !present {
		if !a.newProgramIn(s.Job.Target) {
			return errors.New("In bin/pdh liegt nicht mehr die neue Version")
		}
		l.New.Program, l.Old.Program = a.programSum(), keptPrograms()[s.Job.Old[jobSelf]]
	} else if oid, err := a.dbOID(ctx, a.pdhEnv("PDH_DATABASE_NAME")); err != nil {
		return err
	} else if oid != l.New.DB {
		return errDBReplaced
	}
	return a.jobRestoreLocked(ctx, s, l)
}

// jobRestoreLocked legt die zweite Datenbank leer an – damit steht ihre Kennung fest –, sperrt und spielt erst dann ein: Das
// kann lange dauern, und bis zum Tausch darf niemand mehr buchen. l nennt die Programme; eine vorhandene Sperre wird in einem
// Zug ersetzt. Ohne Fehler ist rbSwap gespeichert, vorher nie.
func (a *updateAgent) jobRestoreLocked(ctx context.Context, s *singleJob, l startLock) error {
	if err := a.jobNotInCluster(ctx); err != nil {
		return err
	}
	if err := a.programSync(); err != nil {
		return err
	}
	if err := a.jobRestoreCreate(ctx, s); err != nil {
		return err
	}
	oid, err := a.dbOID(ctx, a.pdhEnv("PDH_DATABASE_NAME"))
	if err != nil {
		return err
	}
	l.Old.DB, l.New.DB = s.RbMadeDB, oid
	if err := l.valid(); err != nil {
		return err
	}
	if err := a.startLockArmed(ctx); err != nil {
		return err
	}
	s.RbOldDB, s.RbNewDB = l.Old.DB, l.New.DB
	if err := a.jobPut(*s); err != nil {
		return fmt.Errorf("Stand des Auftrags nicht gespeichert: %w", err)
	}
	if err := startLockSet(l); err != nil {
		return fmt.Errorf("Startsperre nicht geschrieben: %w", err)
	}
	if err := a.jobStopPDH(ctx); err != nil { // zwischen Stopp und Sperre konnte es noch starten
		return fmt.Errorf("PDH ließ sich nicht stoppen: %w", err)
	}
	if err := a.jobRestoreLoad(ctx, s); err != nil {
		return err
	}
	if err := a.jobNotInCluster(ctx); err != nil { // das Einspielen kann Stunden gedauert haben
		return err
	}
	s.RbStep = rbSwap
	if err := a.jobPut(*s); err != nil {
		return fmt.Errorf("Stand des Auftrags nicht gespeichert: %w", err)
	}
	return nil
}

// jobNotInCluster: nil nur, wenn feststeht, dass der Server zu keinem Verbund gehört.
func (a *updateAgent) jobNotInCluster(ctx context.Context) error {
	cluster, err := a.haMember(ctx)
	if err == nil && cluster {
		err = errInCluster
	}
	return err
}

// jobSwap tauscht unter der Startsperre. Rückgabe ist das Paar, das danach nachweislich vorliegt; "" = keines feststellbar.
// Die Sperre bleibt: Sie fällt erst, wenn gespeichert ist, wie es weitergeht (jobSwapped, jobKeep). err nennt, was nicht gelang.
func (a *updateAgent) jobSwap(ctx context.Context, s *singleJob) (state string, err error) {
	l, present, err := startLockGet()
	if err != nil {
		return "", err
	}
	if !present {
		return pairNew, errLockGone // während des Einspielens von Hand entsperrt; getauscht ist noch nichts
	}
	err = a.jobSwapWork(ctx, s, l)
	state, merr := a.startLockMatch(ctx, l)
	if state == "" && err == nil {
		if err = merr; err == nil {
			err = errNoPair
		}
	}
	return state, err
}

// jobSwapWork: erst das Programm, dann die Datenbank; klappt die nicht, das neue Programm zurück. Wiederholbar.
func (a *updateAgent) jobSwapWork(ctx context.Context, s *singleJob, l startLock) error {
	s.RbOldDB, s.RbNewDB = l.Old.DB, l.New.DB // es gilt, was in der Sperre steht
	if err := a.jobStopPDH(ctx); err != nil { // ab der Sperre kann es nicht mehr starten, vorher schon
		return fmt.Errorf("PDH ließ sich nicht stoppen: %w", err)
	}
	db := a.pdhEnv("PDH_DATABASE_NAME")
	oid, err := a.dbOID(ctx, db)
	if err != nil {
		return err
	}
	if oid != l.Old.DB && oid != l.New.DB {
		return errDBReplaced
	}
	if err := a.programTo(ctx, l.Old.Program); err != nil {
		return err
	}
	if oid == l.Old.DB {
		return nil
	}
	err = a.jobSwapDB(ctx, s)
	if err == nil {
		return nil
	}
	if oid, oerr := a.dbOID(ctx, db); oerr == nil && oid == l.New.DB {
		if perr := a.programTo(ctx, l.New.Program); perr != nil {
			return fmt.Errorf("%w; die neue Version ließ sich nicht wieder einsetzen: %w", err, perr)
		}
	}
	return err
}

// jobUnlock: Sperr-Vermerk in der Datenbank entfernen (nur nach der Sperre).
func (a *updateAgent) jobUnlock(ctx context.Context, s *singleJob) {
	if s.Job.LockedAt.IsZero() {
		return
	}
	db, err := a.jobDBEnv()
	if err == nil {
		err = a.jobHost(ctx, jobUnlockScript, db)
	}
	if err != nil {
		log.Printf("update: Sperr-Vermerk nicht entfernt: %v", err)
	}
}

func (a *updateAgent) jobEnter(s *singleJob, p ha.UpdatePhase) {
	s.Job.Phase, s.Job.PhaseAt = p, a.now()
}

// jobFinish beendet den Auftrag (Freigabe) und trägt das Ergebnis und ggf.
// den fehlerhaften Stand ins Fenster ein.
func (a *updateAgent) jobFinish(s *singleJob, p ha.UpdatePhase, result string, faulty bool) {
	j := &s.Job
	now := a.now()
	locked := j.Locked()
	if locked {
		j.ReleasedAt = now
	}
	j.Phase, j.PhaseAt, j.Result, j.MarkFaulty = p, now, result, faulty
	summary := result
	switch {
	case p == ha.UpDone:
	case s.RbKept:
		summary = jobName(*j) + " gescheitert: " + result
	case !j.LockedAt.IsZero():
		summary = jobName(*j) + " zurückgesetzt: " + result
	default:
		summary = jobName(*j) + " nicht eingespielt: " + result
	}
	a.windowUpdate(func(ws *windowState) {
		ws.LastResult = summary
		if faulty && !commitIn(ws.Faulty, j.Target) {
			ws.Faulty = append(ws.Faulty, j.Target)
		}
	})
	log.Printf("update: %s", summary)
	if s.WithOS && s.OS.Step == "done" {
		a.osRecordLastRun(now, s.OS, !s.OS.Failed, s.OS.Msg) // Anzeige „letzter Lauf“ der Pakete
	}
	a.jobReleaseLock(s.OS.Unit)
	if p == ha.UpDone {
		a.svcAfterPDHUpdate() // Zusatzdienste mit Haken „beim PDH-Update mit aktualisieren“ (svc_job.go)
	}
}

// jobReleaseLock gibt die gemeinsame Sperre des Auftrags frei (einmal). Läuft die Einheit der
// Betriebssystem-Pakete (unit) noch, erst wenn sie beendet ist.
func (a *updateAgent) jobReleaseLock(unit string) {
	a.sj.mu.Lock()
	r := a.sj.release
	a.sj.release = nil
	a.sj.mu.Unlock()
	if r != nil {
		a.osReleaseAfterUnit(r, unit)
	}
}

// osPlanned: Betriebssystem-Teil im PDH-Auftrag – nur mit Haken und wenn Pakete hier möglich sind
// (nicht im Docker-Betrieb, nicht im Verbund).
func (a *updateAgent) osPlanned(ctx context.Context) bool {
	if !a.osWithUpdate() {
		return false
	}
	ok, _, _ := a.osAvailable(ctx)
	return ok
}

// jobOSStep führt den Betriebssystem-Teil (Haken) einen Schritt weiter. false = der Agent wird
// beendet; der gesicherte Stand bleibt und wird nach dem Neustart wieder aufgenommen.
func (a *updateAgent) jobOSStep(ctx context.Context, s *singleJob) bool {
	persist := func() error {
		s.Job.OSStep = s.OS.Step
		return a.jobPut(*s)
	}
	a.osAdvance(ctx, &s.OS, persist)
	if ctx.Err() != nil {
		// Beenden des Agenten ist kein Fehler beim Prüfen oder Einspielen
		a.sj.mu.Lock()
		*s = a.sj.job
		a.sj.mu.Unlock()
		return false
	}
	s.Job.OSStep = s.OS.Step
	s.Job.Result = s.OS.Hold // wartet der Neustart auf eine Netz-Änderung, steht der Grund hier
	return true
}

// jobOSSuffix: Ergebnistext des Betriebssystem-Teils, hinter „Update auf X abgeschlossen“. Ein Fehler
// hier setzt das PDH-Update nie zurück und merkt den Stand nicht als fehlerhaft.
func jobOSSuffix(s singleJob) string {
	switch {
	case !s.WithOS:
		return ""
	case s.OS.Failed && s.OS.Touched:
		// pdh war gestoppt bzw. Pakete wurden angefasst: eindeutig melden, dass das System in einem
		// ungewissen Zustand sein kann (das PDH-Update selbst gilt)
		return ". Achtung: Betriebssystem-Teil fehlgeschlagen – " + s.OS.Msg
	case s.OS.Failed:
		return "; Betriebssystem nicht aktualisiert: " + s.OS.Msg
	case s.OS.Pending > 0 || s.OS.Rebooted:
		return "; Betriebssystem: " + s.OS.Msg
	}
	return ""
}

func jobName(j ha.UpdateJob) string {
	if j.TargetVersion != "" {
		return "Update auf " + j.TargetVersion
	}
	return "Update auf " + shortSHA(j.Target)
}

// abortSingleJob: Abbruch durch den Administrator (vor der Sperre: Abbruch,
// in der Sperre: Zurücksetzen; X nicht fehlerhaft).
func (a *updateAgent) abortSingleJob(by string) error {
	by = strings.TrimSpace(by)
	if r := []rune(by); len(r) > 100 {
		by = string(r[:100])
	}
	if by == "" {
		by = "Administrator"
	}
	if a.osJobOpen() {
		return a.abortOSJob(by) // Auftrag „Betriebssystem“ (os_job.go)
	}
	a.sj.saveMu.Lock()
	defer a.sj.saveMu.Unlock()
	a.sj.mu.Lock()
	j := &a.sj.job.Job
	switch {
	case jobEnded(*j):
		a.sj.mu.Unlock()
		return errors.New("Kein Update-Auftrag aktiv")
	case j.Phase == ha.UpRollback || j.Phase == ha.UpRelease:
		a.sj.mu.Unlock()
		return errors.New("Das Update wird bereits beendet bzw. zurückgesetzt")
	case j.AbortedBy != "":
		a.sj.mu.Unlock()
		return nil
	}
	// nur das Feld am aktuellen Auftrag – nie eine ältere Kopie zurückschreiben
	j.AbortedBy = by
	j.Seq++
	s := a.sj.job
	a.sj.mu.Unlock()
	if err := writeStateJSON(singleJobFile(), s); err != nil {
		log.Printf("update: update-job.json nicht gespeichert: %v", err)
	}
	log.Printf("update: Abbruch durch %s", by)
	return nil
}

// ── Schnittstelle ─────────────────────────────────────────────────────────

// jobHandler: GET /v1/update/job → {"ok":true, …ha.UpdateView}
func (a *updateAgent) jobHandler(w http.ResponseWriter, _ *http.Request) {
	if refuseDocker(a, w) {
		return
	}
	drJSON(w, struct {
		OK bool `json:"ok"`
		ha.UpdateView
	}{true, a.jobView()})
}

// jobStartHandler: POST /v1/update/job/start {"force":bool} (Knopf).
func (a *updateAgent) jobStartHandler(w http.ResponseWriter, r *http.Request) {
	if refuseDocker(a, w) {
		return
	}
	var req struct {
		Force bool `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		drRefuse(w, "ungültige Anfrage")
		return
	}
	hints, err := a.startSingleJob(r.Context(), srcButton, req.Force)
	if hints == nil {
		hints = []string{}
	}
	var nr jobNotReady
	switch {
	case errors.As(err, &nr):
		if nr.hints == nil {
			nr.hints = []string{}
		}
		writeMountJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": nr.reason, "hints": nr.hints})
	case err != nil:
		writeMountJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
	default:
		drJSON(w, map[string]any{"ok": true, "hints": hints})
	}
}

// jobAbortHandler: POST /v1/update/job/abort {"by":"Name"}
func (a *updateAgent) jobAbortHandler(w http.ResponseWriter, r *http.Request) {
	if refuseDocker(a, w) {
		return
	}
	var req struct {
		By string `json:"by"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		drRefuse(w, "ungültige Anfrage")
		return
	}
	if err := a.abortSingleJob(req.By); err != nil {
		drRefuse(w, err.Error())
		return
	}
	drJSON(w, map[string]any{"ok": true})
}
