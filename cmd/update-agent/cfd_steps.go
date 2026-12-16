package main

// cloudflared-Update (Teil 1): die gesperrten Schritte des Auftrags – Einspielen, Neustart, Prüfung und
// Rückfall. Jeder Aufruf von cfdAdvance führt höchstens einen Schritt aus (nur der Übergang in den
// Rückfall läuft ohne Pause in dessen ersten Schritt weiter, damit eine fehlgeschlagene Speicherung ihn
// nicht verhindert). Die Schritte sind wiederaufnehmbar: jeder liest seinen Stand aus dem Auftrag.
// Das Tunnel-Token wird nirgends gelesen; Ausgaben gehen nur geschwärzt ins Protokoll.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	cfdCheckWait       = 2 * time.Minute
	cfdCheckEvery      = 5 * time.Second
	cfdServiceOnlyWait = 60 * time.Second
	cfdRestartWait     = 60 * time.Second
	cfdLockRetry       = 10 * time.Second
	cfdLockMax         = 5 * time.Minute
	cfdLockMaxBack     = 2 * time.Minute
	cfdMaxTries        = 3
	cfdMaxRbTries      = 2
	cfdJobMax          = 60 * time.Minute // Gesamtdauer: danach kein neuer Versuch mehr im Schritt „einspielen“
	cfdUnitGrace       = 5 * time.Minute  // Aufschlag auf cfdInstallTimeout, bevor der Stand „unklar“ heißt
)

// cfdDebScript: .deb einspielen (ohne „set -e“). $1 = Datei, $2 = Festhalten vorher aufheben,
// $3 = danach festhalten. Scheitert dpkg, wird ein aufgehobenes Festhalten wiederhergestellt.
const cfdDebScript = `export LC_ALL=C
was=0
if [ "$2" = 1 ] && apt-mark showhold cloudflared 2>/dev/null | grep -qx cloudflared; then
  was=1
  apt-mark unhold cloudflared >/dev/null || { echo "PDH-CFD: unhold-fehlgeschlagen"; exit 3; }
fi
dpkg -i "$1"; rc=$?
if [ "$rc" -ne 0 ]; then
  if [ "$was" = 1 ]; then apt-mark hold cloudflared >/dev/null || echo "PDH-CFD: hold-fehlgeschlagen"; fi
  exit "$rc"
fi
if [ "$3" = 1 ]; then apt-mark hold cloudflared >/dev/null || echo "PDH-CFD: hold-fehlgeschlagen"; fi
exit 0`

// cfdCacheFileOK: ein Pfad aus dem Zwischenspeicher: sauber, ohne „..“, Name nach Muster, Endung ext.
func cfdCacheFileOK(path, ext string) bool {
	if path == "" || path != filepath.Clean(path) || !filepath.IsAbs(path) {
		return false
	}
	for _, p := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if p == ".." {
			return false
		}
	}
	base := filepath.Base(path)
	return cfdCacheNameRe.MatchString(base) && strings.HasSuffix(base, "."+ext)
}

func cfdFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// cfdDebArgv: Aufruf des Skripts; nil, wenn path keine .deb im Zwischenspeicher ist.
func cfdDebArgv(path string, unhold, hold bool) []string {
	if !cfdCacheFileOK(path, "deb") {
		return nil
	}
	return []string{"/bin/sh", "-c", cfdDebScript, "pdh-cfd", path, cfdFlag(unhold), cfdFlag(hold)}
}

// cfdEmergencyArgv: Notfallkopie nach usrBin; nil, wenn src keine .notfall-Datei im Zwischenspeicher ist.
func cfdEmergencyArgv(src, usrBin string) []string {
	if !cfdCacheFileOK(src, "notfall") || usrBin == "" {
		return nil
	}
	return []string{"install", "-m", "0755", src, usrBin}
}

var cfdLockTexts = []string{"Could not get lock", "dpkg frontend lock", "dpkg database lock", "lock-frontend",
	"locked by another process", "Unable to acquire"}

// cfdDpkgLocked: meldet die Ausgabe, dass die Paketverwaltung belegt ist?
func cfdDpkgLocked(out string) bool {
	for _, t := range cfdLockTexts {
		if strings.Contains(out, t) {
			return true
		}
	}
	return false
}

// cfdHoldFailed: das Skript konnte das Festhalten nicht setzen.
func cfdHoldFailed(out string) bool { return strings.Contains(out, "PDH-CFD: hold-fehlgeschlagen") }

// cfdConsoleCmd: der Befehl für die Konsole, wenn das PDH nicht weiterkommt.
func cfdConsoleCmd(art string, f cfdFile, usrBin, binDir string) string {
	const restart = " && sudo systemctl restart cloudflared"
	switch {
	case f.Path == "": // kein Rückweg bekannt (Neustart ohne Rückweg)
		return "sudo systemctl restart cloudflared"
	case art == cfdArtBinary:
		return "sudo install -m 0755 " + f.Path + " " + filepath.ToSlash(filepath.Join(binDir, "cloudflared")) + restart
	case f.Emergency:
		return "sudo install -m 0755 " + f.Path + " " + usrBin + restart
	}
	return "sudo dpkg -i " + f.Path + restart
}

// ── Programm tauschen und Einspielen ──────────────────────────────────────

// cfdInCache: liegt die Datei im Zwischenspeicher des Agenten?
func (a *updateAgent) cfdInCache(path string) bool {
	return filepath.Dir(path) == a.cfdCacheDirPath() && cfdCacheNameRe.MatchString(filepath.Base(path))
}

// cfdSwapBinary ersetzt das lose Programm: erst neben das Ziel kopieren, dann umbenennen.
func (a *updateAgent) cfdSwapBinary(f cfdFile) error {
	if !a.cfdInCache(f.Path) {
		return errors.New("Die Datei liegt nicht im Zwischenspeicher")
	}
	dir := a.cfdBinDirPath()
	tmp := filepath.Join(dir, ".cloudflared.pdh-neu")
	src, err := os.Open(f.Path)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := dst.ReadFrom(src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "cloudflared")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// cfdInstallFile ist der einzige Verteiler für „einspielen“ und „rueck-einspielen“. pending: die Einheit
// läuft noch (das Ergebnis kommt erst beim nächsten Schritt); bei einem losen Programm immer false.
func (a *updateAgent) cfdInstallFile(ctx context.Context, j *cfdJob, f cfdFile, rollback bool) (pending bool, out []byte, err error) {
	if j.Art == cfdArtBinary {
		return false, nil, a.cfdSwapBinary(f)
	}
	var argv []string
	if f.Emergency {
		argv = cfdEmergencyArgv(f.Path, a.cfdUsrBinPath())
	} else {
		_, st := a.cfdSnapshot()
		// aufgehoben wird nur, was das PDH selbst festgehalten hat oder was der Anwender bestätigt hat
		// bei der Paketquelle hält die Einheit das Paket nach einem Rückfall und nach „Zurück zur vorigen Version“ fest
		argv = cfdDebArgv(f.Path, st.Held || j.ManualHold, (rollback || j.Kind == cfdKindRollback) && j.Art == cfdArtRepo)
	}
	if argv == nil || !a.cfdInCache(f.Path) {
		return false, nil, errors.New("Die Datei liegt nicht im Zwischenspeicher")
	}
	out, err = a.cfdExecUnit(ctx, j.Unit, argv)
	var ur *osUnitRunning
	if errors.As(err, &ur) {
		return true, out, nil
	}
	return false, out, err
}

// ── Hilfen ────────────────────────────────────────────────────────────────

func (a *updateAgent) cfdUnitActive(ctx context.Context, unit string) bool {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return a.osUnitIsActive(c, unit)
}

func (a *updateAgent) cfdTakeOutput(unit string) []byte {
	return a.osTakeOutput(a.cfdUnitCall(unit, nil).OutFile)
}

func (j cfdJob) unitStart() time.Time {
	if !j.UnitAt.IsZero() {
		return j.UnitAt
	}
	return j.StepAt
}

// cfdLogOut schreibt die letzten Zeilen einer Ausgabe geschwärzt ins Protokoll.
func cfdLogOut(out []byte) {
	if len(out) == 0 {
		return
	}
	log.Printf("cloudflared: %s", cfdRedact(osLastLines(string(out), 5)))
}

// cfdMove: Schrittwechsel; ein Speicherfehler wird protokolliert (cfdPut), der Lauf geht weiter.
func (a *updateAgent) cfdMove(j *cfdJob, step string, persist func() error) {
	_ = a.cfdSetStep(j, step, persist)
}

// cfdBootCheck: nach einem Neustart des Rechners gilt die neue Boot-Kennung. true = sie hat gewechselt.
func (a *updateAgent) cfdBootCheck(j *cfdJob) bool {
	cur := a.osBootID()
	if cur == "" || cur == j.BootID {
		return false
	}
	changed := j.BootID != ""
	j.BootID = cur
	return changed
}

func (a *updateAgent) cfdConsole(j cfdJob, f cfdFile) string {
	return cfdConsoleCmd(j.Art, f, a.cfdUsrBinPath(), a.cfdBinDirPath())
}

// ── Verteiler ─────────────────────────────────────────────────────────────

// cfdAdvance führt einen gesperrten Schritt aus. done = der Auftrag ist beendet. Ohne die gemeinsame
// Sperre (nach einem Neustart des Agenten von jemand anderem belegt) wird nichts eingespielt.
func (a *updateAgent) cfdAdvance(ctx context.Context, j *cfdJob, persist func() error) (done bool) {
	if !a.cfdHaveLock(j) {
		return !j.open()
	}
	switch j.Step {
	case cfdStepInstall:
		a.cfdInstallStep(ctx, j, persist)
	case cfdStepRestart:
		a.cfdRestartStep(ctx, j, persist, false)
	case cfdStepCheck:
		a.cfdCheckStep(ctx, j, persist, false)
	case cfdStepRbInstall:
		a.cfdRbInstallStep(ctx, j, persist)
	case cfdStepRbRestart:
		a.cfdRestartStep(ctx, j, persist, true)
	case cfdStepRbCheck:
		a.cfdCheckStep(ctx, j, persist, true)
	}
	return !j.open()
}

// cfdHaveLock stellt sicher, dass der Auftrag die Sperre hält. Fehlt sie und bleibt sie belegt, endet der
// Auftrag nach cfdLockMax: vor dem ersten Einspielen als „fehlgeschlagen“, danach als „gestoert“.
func (a *updateAgent) cfdHaveLock(j *cfdJob) bool {
	a.cfd.mu.Lock()
	have := a.cfd.release != nil
	a.cfd.mu.Unlock()
	if have {
		return true
	}
	release, busy := a.lockTryExclusive(lockCloudflared)
	if busy == "" {
		a.cfd.mu.Lock()
		a.cfd.release = release
		a.cfd.noLockAt = time.Time{}
		a.cfd.mu.Unlock()
		return true
	}
	// die Frist läuft ab dem Zeitpunkt, an dem die Sperre fehlt (nicht ab dem Schrittbeginn)
	a.cfd.mu.Lock()
	if a.cfd.noLockAt.IsZero() {
		a.cfd.noLockAt = a.now()
	}
	since := a.cfd.noLockAt
	a.cfd.mu.Unlock()
	if a.now().Sub(since) < cfdLockMax {
		return false
	}
	log.Printf("cloudflared: Sperre gehört %s – Auftrag %s wird beendet", busy, j.ID)
	// noch nichts getan: vor dem ersten Einspielen bzw. vor dem Neustart eines Neustart-Auftrags
	if (j.Step == cfdStepInstall && j.Unit == "" && j.Tries == 0) || (j.Kind == cfdKindRestart && j.Step == cfdStepRestart) {
		a.cfdFinish(j, cfdOutFailed, "Der Server ist gerade mit einer anderen Aufgabe belegt – später erneut")
		return false
	}
	f := j.Fallback
	if !f.Emergency && f.Path == "" {
		f = j.File
	}
	j.ConsoleCmd = a.cfdConsole(*j, f)
	a.cfdMarkFailed(j.To, "Sperre nach Neustart des Agenten nicht erhalten")
	a.cfdFinish(j, cfdOutBroken, "Tunnel gestört: der Stand ist unklar – bitte an der Konsole prüfen")
	return false
}

// ── einspielen ────────────────────────────────────────────────────────────

func (a *updateAgent) cfdInstallStep(ctx context.Context, j *cfdJob, persist func() error) {
	now := a.now()
	if a.cfdBootCheck(j) {
		_ = persist()
	}
	if now.Before(j.PollAt) {
		return
	}
	if j.Unit != "" && a.cfdUnitActive(ctx, j.Unit) {
		if now.Sub(j.unitStart()) > cfdInstallTimeout+cfdUnitGrace {
			j.ConsoleCmd = a.cfdConsole(*j, j.File)
			a.cfdFinish(j, cfdOutUnclear, "Einspielen dauert zu lange – Stand unklar, bitte an der Konsole prüfen")
		}
		return
	}
	if j.Unit != "" { // die Einheit ist beendet, das Ergebnis liegt nicht in der Hand: am System ablesen
		out := a.cfdTakeOutput(j.Unit)
		inst := a.cfdDetect(ctx)
		if inst.Err == "" && inst.Version == j.To {
			a.cfdInstalled(ctx, j, out, persist)
			return
		}
		if cfdDpkgLocked(string(out)) {
			a.cfdInstallLocked(j, persist)
			return
		}
		cfdLogOut(out) // weder Ziel noch Sperre: die Ausgabe der beendeten Einheit gehört ins Protokoll
	}
	if j.Tries >= cfdMaxTries || now.Sub(j.StartedAt) > cfdJobMax {
		a.cfdInstallFailed(ctx, j, nil, persist)
		return
	}
	if j.AbortedBy != "" && j.Unit == "" {
		a.cfdFinish(j, cfdOutAborted, "Abgebrochen von "+j.AbortedBy)
		return
	}
	if !j.File.ok() {
		a.cfdFinish(j, cfdOutFailed, "Die Datei im Zwischenspeicher ist nicht mehr in Ordnung – nichts eingespielt")
		return
	}
	afterLock := j.Unit == "" && !j.LockSince.IsZero() // Wiederholung wegen belegter Paketverwaltung zählt nicht
	j.Unit, j.UnitAt, j.PollAt = a.cfdNewUnit("einspielen"), now, time.Time{}
	if !afterLock {
		j.Tries++
	}
	if err := persist(); err != nil {
		a.cfdFinish(j, cfdOutFailed, osNotSavedMsg+" – nichts eingespielt: "+err.Error())
		return
	}
	pending, out, err := a.cfdInstallFile(ctx, j, j.File, false)
	switch {
	case pending:
		return
	case err == nil:
		j.LockSince = time.Time{}
		a.cfdInstalled(ctx, j, out, persist)
	case cfdDpkgLocked(string(out)):
		a.cfdInstallLocked(j, persist)
	default:
		j.LockSince = time.Time{}
		a.cfdInstallFailed(ctx, j, out, persist)
	}
}

// cfdInstallLocked: die Paketverwaltung ist belegt – alle 10 s neu, höchstens cfdLockMax ab dem ersten Treffer.
func (a *updateAgent) cfdInstallLocked(j *cfdJob, persist func() error) {
	now := a.now()
	if j.LockSince.IsZero() {
		j.LockSince = now
	}
	if now.Sub(j.LockSince) >= cfdLockMax {
		a.cfdFinish(j, cfdOutFailed, "Paketverwaltung belegt – später erneut")
		return
	}
	j.Unit, j.PollAt = "", now.Add(cfdLockRetry)
	_ = persist()
}

// cfdInstallFailed: das Einspielen ist gescheitert. Hat sich nichts verändert, endet der Auftrag ohne
// Rückfall; sonst geht es zurück.
func (a *updateAgent) cfdInstallFailed(ctx context.Context, j *cfdJob, out []byte, persist func() error) {
	cfdLogOut(out)
	inst := a.cfdDetect(ctx)
	if inst.Err == "" && inst.Art == j.Art && inst.Version == j.From {
		if !a.cfdEnsureRunning(ctx, j) { // das Paket hat den Dienst gestoppt und er ließ sich nicht wieder starten
			j.ConsoleCmd = cfdStartCmd
			a.cfdFinish(j, cfdOutBroken, "Einspielen fehlgeschlagen – der Dienst cloudflared ließ sich nicht wieder starten. Tunnel gestört: bitte an der Konsole prüfen")
			return
		}
		a.cfdFinish(j, cfdOutFailed, "Einspielen fehlgeschlagen – nichts geändert")
		return
	}
	a.cfdEnterRollback(ctx, j, "Einspielen fehlgeschlagen", persist)
}

// Wartezeit, bis der Dienst nach dem Startversuch aktiv meldet, und Abstand der Abfragen (Tests kürzen sie).
var (
	cfdEnsureWait = 15 * time.Second
	cfdEnsurePoll = time.Second
)

// cfdEnsureRunning: lief der Dienst vor dem Auftrag und ist er jetzt nicht aktiv (das Paket hat ihn gestoppt,
// try-restart startet keinen gestoppten Dienst), startet der Agent ihn wieder – auch wenn sich sein Zustand nicht
// lesen lässt. Dann wartet er bis zu cfdEnsureWait auf „aktiv“; „startet gerade“ und ein nicht lesbarer Zustand
// gelten nicht als Erfolg. Einen vorher gestoppten Dienst nie.
// false = der Dienst sollte laufen, tut es aber nicht (nachweislich).
func (a *updateAgent) cfdEnsureRunning(ctx context.Context, j *cfdJob) bool {
	if !j.WasRunning {
		return true
	}
	// eine Frist für alles: Start, Abfragen und Pausen; ein danach gelieferter Zustand zählt nicht
	ctx, cancelAll := context.WithTimeout(ctx, cfdEnsureWait)
	defer cancelAll()
	active := func() bool {
		svc, err := a.cfdServiceState(ctx)
		return err == nil && svc.Active && ctx.Err() == nil
	}
	svc, err := a.cfdServiceState(ctx)
	if ctx.Err() != nil {
		return false
	}
	if err == nil && svc.Active {
		return true
	}
	if err != nil || !svc.Activating {
		rctx, cancel := context.WithTimeout(ctx, cfdRestartWait)
		_, serr := a.cfdExecT(rctx, cfdRestartWait, "systemctl", "start", "cloudflared")
		cancel()
		if serr != nil {
			log.Printf("cloudflared: systemctl start: %s", cfdRedact(serr.Error()))
			return false
		}
	}
	for {
		if active() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(cfdEnsurePoll):
		}
	}
}

// cfdStartCmd: Befehl für die Konsole, wenn der Agent den Dienst nicht wieder starten konnte.
const cfdStartCmd = "sudo systemctl start cloudflared"

// cfdInstalled: das Einspielen ist durch; die Version muss stimmen.
func (a *updateAgent) cfdInstalled(ctx context.Context, j *cfdJob, out []byte, persist func() error) {
	inst := a.cfdDetect(ctx)
	if inst.Version != j.To {
		a.cfdEnterRollback(ctx, j, "Das Programm meldet nach dem Einspielen eine andere Version", persist)
		return
	}
	// das PDH hat das Festhalten aufgehoben (oder nie gesetzt): nichts bleibt „vom PDH festgehalten“
	held := false
	// von Hand festgehalten bleibt von Hand: das nächste Mal fragt die Karte wieder
	if j.Kind == cfdKindRollback && j.Art == cfdArtRepo && !j.ManualHold { // die Einheit hat das Paket festgehalten: Stand aus dem System
		held = inst.Held && !cfdHoldFailed(string(out))
	}
	a.cfdStateUpdate(func(s *cfdState) { s.Held = held })
	a.cfdMove(j, cfdStepRestart, persist)
}

// ── Neustart ──────────────────────────────────────────────────────────────

func (a *updateAgent) cfdRestartStep(ctx context.Context, j *cfdJob, persist func() error, rollback bool) {
	if !j.WasRunning {
		if rollback {
			a.cfdBackDone(j)
		} else {
			msg := fmt.Sprintf("cloudflared %s → %s, der Dienst war aus und bleibt aus", j.From, j.To)
			if j.Kind == cfdKindRollback {
				msg = fmt.Sprintf("cloudflared zurück auf %s, der Dienst war aus und bleibt aus", j.To)
			}
			a.cfdSucceed(j, msg)
		}
		return
	}
	if !rollback && j.Kind == cfdKindRestart { // Wettlauf: die installierte Version hat sich seit dem Start geändert
		inst := a.cfdDetect(ctx)
		switch {
		case inst.Err != "":
			a.cfdFinish(j, cfdOutFailed, "Die installierte Version ließ sich nicht lesen – nichts neu gestartet, bitte erneut versuchen")
			return
		case inst.Version != j.To:
			a.cfdFinish(j, cfdOutFailed, "Die installierte Version hat sich geändert – nichts neu gestartet, bitte erneut versuchen")
			return
		}
	}
	_ = persist()
	rctx, cancel := context.WithTimeout(ctx, cfdRestartWait)
	_, err := a.cfdExecT(rctx, cfdRestartWait, "systemctl", "try-restart", "cloudflared")
	cancel()
	if err != nil {
		log.Printf("cloudflared: systemctl try-restart: %s", cfdRedact(err.Error()))
	}
	if rollback && !a.cfdEnsureRunning(ctx, j) { // der Dienst ließ sich nicht wieder starten: nicht 2 min warten
		j.ConsoleCmd = cfdStartCmd
		reason := j.Reason
		if reason == "" {
			reason = "Rückfall: der Dienst cloudflared ließ sich nicht wieder starten"
		}
		a.cfdMarkFailed(j.To, reason)
		a.cfdFinish(j, cfdOutBroken, "Rückfall: der Dienst cloudflared ließ sich nicht wieder starten. Tunnel gestört: bitte an der Konsole prüfen")
		return
	}
	if svc, serr := a.cfdServiceState(ctx); serr == nil {
		j.NRestarts = svc.NRestarts
	}
	next := cfdStepCheck
	if rollback {
		next = cfdStepRbCheck
	}
	a.cfdMove(j, next, persist)
}

// ── Prüfung ───────────────────────────────────────────────────────────────

func (a *updateAgent) cfdCheckStep(ctx context.Context, j *cfdJob, persist func() error, rollback bool) {
	now := a.now()
	want := j.To
	if rollback {
		want = j.Fallback.Version
	}
	if now.Before(j.PollAt) {
		return
	}
	svc, svcErr := a.cfdServiceState(ctx)
	if a.cfdBootCheck(j) { // Neustart des Rechners: Frist und Neustartzähler beginnen neu
		j.StepAt = now
		if svcErr == nil {
			j.NRestarts = svc.NRestarts
		} else {
			j.NRestarts = 0
		}
	}
	j.PollAt = now.Add(cfdCheckEvery)
	_ = persist()
	if svcErr == nil && (svc.Failed || svc.NRestarts > j.NRestarts) {
		j.Journal = a.cfdJournalTail(ctx, 15)
		if rollback {
			a.cfdBroken(j, "Der Dienst ist nach dem Rückfall abgestürzt")
		} else {
			a.cfdEnterRollback(ctx, j, "Der Dienst ist nach dem Neustart abgestürzt", persist)
		}
		return
	}
	// ohne Verbindungsprüfung: war der Tunnel vorher nicht verbunden (ConnsBefore -1), gilt nur der Dienst
	serviceOnly := j.ServiceOnly || j.ConnsBefore < 0
	var tn cfdTunnel
	// beim Neustart ist die Version der Zweck: sie muss belegt sein (Tunnel-Stand, sonst das Programm des Dienstes)
	needVer := j.Kind == cfdKindRestart && !rollback
	verOK := func(running string) bool {
		if !needVer {
			return true
		}
		if running == "" && svcErr == nil && svc.MainPID > 0 {
			running = a.cfdRunningVersion(ctx, svc.MainPID)
		}
		return running == want
	}
	if serviceOnly {
		if svcErr == nil && svc.Active && now.Sub(j.StepAt) >= cfdServiceOnlyWait && verOK("") {
			a.cfdCheckOK(j, rollback, cfdOKMsg(j, true, ""))
			return
		}
	} else if svcErr == nil {
		tn = a.cfdProbeTunnel(ctx, svc)
		if svc.Active && tn.Known && !tn.Ambiguous && tn.Ready && tn.Connections >= 1 && (tn.Running == want || (tn.Running == "" && (!needVer || verOK("")))) {
			detail := fmt.Sprintf("%d Verbindungen", tn.Connections)
			if tn.Running == "" && !needVer {
				detail += "; laufende Version nicht lesbar"
			}
			j.TunnelVerified = true // Dienst aktiv, Tunnel bereit, Verbindungen da: erst das beendet eine Störung
			a.cfdCheckOK(j, rollback, cfdOKMsg(j, false, detail))
			return
		}
	}
	if now.Sub(j.StepAt) < cfdCheckWait {
		return
	}
	var reason string
	switch {
	case !serviceOnly && tn.Known && tn.Running != "" && tn.Running != want:
		reason = fmt.Sprintf("Der Dienst läuft noch mit %s statt %s", tn.Running, want)
	case needVer && svcErr == nil && svc.Active && tn.Running == "" && !verOK(""):
		reason = "Die laufende Version lässt sich nach 2 min nicht lesen"
	case serviceOnly:
		reason = "Der Dienst läuft nach 2 min nicht"
	default:
		reason = "Tunnel ohne Verbindung nach 2 min"
	}
	j.Journal = a.cfdJournalTail(ctx, 15)
	if rollback {
		a.cfdBroken(j, reason)
	} else {
		a.cfdEnterRollback(ctx, j, reason, persist)
	}
}

func (a *updateAgent) cfdCheckOK(j *cfdJob, rollback bool, msg string) {
	if rollback {
		a.cfdBackDone(j)
		return
	}
	a.cfdSucceed(j, msg)
}

// ── Ergebnis ──────────────────────────────────────────────────────────────

// cfdSucceed beendet einen erfolgreichen Auftrag und führt den Stand der Versionen nach.
func (a *updateAgent) cfdSucceed(j *cfdJob, msg string) {
	switch j.Kind {
	case cfdKindUpdate:
		a.cfdStateUpdate(func(s *cfdState) {
			s.Previous, s.Current = j.Fallback, j.File
			var keep []cfdFailed
			for _, f := range s.Failed {
				if f.Version != j.To && !cfdLessNumeric(f.Version, j.To) {
					keep = append(keep, f)
				}
			}
			s.Failed = keep
		})
		a.cfdCacheKeep(j.File, j.Fallback)
	case cfdKindRestart:
		// Current und Previous bleiben
	case cfdKindRollback:
		// die vorige Version ist jetzt die aktuelle; die neuere gilt als von Hand zurückgenommen
		a.cfdMarkFailed(j.From, "Von Hand zurückgenommen")
		a.cfdStateUpdate(func(s *cfdState) { s.Current, s.Previous = j.File, cfdFile{} })
		a.cfdCacheKeep(j.File)
	}
	a.cfdFinish(j, cfdOutOK, msg)
}

// cfdBackDone: der Rückfall ist angekommen (Version und Tunnel stimmen wieder).
func (a *updateAgent) cfdBackDone(j *cfdJob) {
	reason := j.Reason
	if reason == "" {
		reason = "Update gescheitert"
	}
	a.cfdMarkFailed(j.To, reason)
	a.cfdStateUpdate(func(s *cfdState) {
		if s.Current.Version != j.Fallback.Version {
			s.Current = j.Fallback
		}
	})
	a.cfdFinish(j, cfdOutBack, fmt.Sprintf("%s gescheitert: %s – zurück auf %s%s", j.To, reason, j.Fallback.Version, j.RbNote))
}

// cfdBroken: auch der Rückfall hat nicht geholfen.
func (a *updateAgent) cfdBroken(j *cfdJob, why string) {
	reason := j.Reason
	if reason == "" {
		reason = why
	}
	j.ConsoleCmd = a.cfdConsole(*j, j.Fallback)
	a.cfdMarkFailed(j.To, reason)
	msg := fmt.Sprintf("Tunnel gestört: Rückfall auf %s gescheitert – bitte an der Konsole prüfen", j.Fallback.Version)
	if j.NoFallback {
		msg = fmt.Sprintf("Tunnel gestört: cloudflared %s läuft nicht (ohne Rückweg) – bitte an der Konsole prüfen", j.To)
	}
	log.Printf("cloudflared: ALARM: %s (%s)", msg, cfdRedact(why))
	a.cfdFinish(j, cfdOutBroken, msg)
}

// ── Rückfall ──────────────────────────────────────────────────────────────

// cfdEnterRollback schaltet auf den Rückfall und geht ohne Pause in dessen ersten Schritt: auch wenn das
// Speichern scheitert, wird die bisherige Version wieder eingespielt.
func (a *updateAgent) cfdEnterRollback(ctx context.Context, j *cfdJob, reason string, persist func() error) {
	if j.NoFallback { // Neustart ohne Rückweg: es gibt nichts, wohin zurückzugehen
		j.Reason = reason
		j.Journal = a.cfdJournalTail(ctx, 15)
		a.cfdBroken(j, reason)
		return
	}
	j.Reason = reason
	log.Printf("cloudflared: %s – Rückfall auf %s", reason, j.Fallback.Version)
	a.cfdMove(j, cfdStepRbInstall, persist)
	a.cfdRbInstallStep(ctx, j, persist)
}

func (a *updateAgent) cfdRbInstallStep(ctx context.Context, j *cfdJob, persist func() error) {
	now := a.now()
	if a.cfdBootCheck(j) {
		_ = persist()
	}
	if now.Before(j.PollAt) {
		return
	}
	if j.Unit != "" && a.cfdUnitActive(ctx, j.Unit) {
		if now.Sub(j.unitStart()) > cfdInstallTimeout+cfdUnitGrace {
			a.cfdBroken(j, "Einspielen des Rückwegs dauert zu lange")
		}
		return
	}
	if j.Unit != "" { // beendet, ohne dass das Ergebnis vorliegt
		out := a.cfdTakeOutput(j.Unit)
		inst := a.cfdDetect(ctx)
		if inst.Err == "" && inst.Version == j.Fallback.Version {
			a.cfdRbInstalled(ctx, j, out, persist)
			return
		}
		if cfdDpkgLocked(string(out)) {
			a.cfdRbLocked(j, persist)
			return
		}
	}
	if j.RbTries >= cfdMaxRbTries {
		a.cfdBroken(j, "Rückfall nach mehreren Versuchen gescheitert")
		return
	}
	if !j.Fallback.ok() {
		a.cfdBroken(j, "Die Datei des Rückwegs im Zwischenspeicher ist nicht in Ordnung")
		return
	}
	afterLock := j.Unit == "" && !j.LockSince.IsZero()
	j.Unit, j.UnitAt, j.PollAt = a.cfdNewUnit("rueck"), now, time.Time{}
	if !afterLock {
		j.RbTries++
	}
	_ = persist() // scheitert das Speichern, wird trotzdem eingespielt
	pending, out, err := a.cfdInstallFile(ctx, j, j.Fallback, true)
	switch {
	case pending:
		return
	case err == nil:
		j.LockSince = time.Time{}
		a.cfdRbInstalled(ctx, j, out, persist)
	case cfdDpkgLocked(string(out)):
		a.cfdRbLocked(j, persist)
	default:
		cfdLogOut(out)
		a.cfdBroken(j, "Einspielen des Rückwegs fehlgeschlagen")
	}
}

func (a *updateAgent) cfdRbLocked(j *cfdJob, persist func() error) {
	now := a.now()
	if j.LockSince.IsZero() {
		j.LockSince = now
	}
	if now.Sub(j.LockSince) >= cfdLockMaxBack {
		a.cfdBroken(j, "Paketverwaltung belegt")
		return
	}
	j.Unit, j.PollAt = "", now.Add(cfdLockRetry)
	_ = persist()
}

// cfdRbInstalled: der Rückweg ist eingespielt; die Version muss stimmen.
func (a *updateAgent) cfdRbInstalled(ctx context.Context, j *cfdJob, out []byte, persist func() error) {
	inst := a.cfdDetect(ctx)
	if inst.Err != "" || inst.Version != j.Fallback.Version {
		a.cfdBroken(j, "Das Programm meldet nach dem Rückfall eine andere Version")
		return
	}
	if j.Art == cfdArtRepo {
		held := !j.ManualHold && inst.Held && !cfdHoldFailed(string(out)) // von Hand festgehalten bleibt von Hand
		a.cfdStateUpdate(func(s *cfdState) { s.Held = held })
		if cfdHoldFailed(string(out)) {
			j.RbNote = " (festhalten nicht möglich)"
		}
	}
	a.cfdMove(j, cfdStepRbRestart, persist)
}

// cfdOKMsg: der Erfolgstext je Art des Auftrags. detail: „4 Verbindungen“ (ohne Dienstprüfung).
func cfdOKMsg(j *cfdJob, serviceOnly bool, detail string) string {
	const svcOnly = "Dienst läuft (Verbindung nicht geprüft)"
	switch j.Kind {
	case cfdKindRollback:
		if serviceOnly {
			return fmt.Sprintf("cloudflared zurück auf %s, %s", j.To, svcOnly)
		}
		return fmt.Sprintf("cloudflared zurück auf %s, Tunnel verbunden (%s)", j.To, detail)
	case cfdKindRestart:
		if serviceOnly {
			return fmt.Sprintf("Tunnel neu gestartet: läuft jetzt mit %s (%s)", j.To, svcOnly)
		}
		return fmt.Sprintf("Tunnel neu gestartet: läuft jetzt mit %s (%s)", j.To, detail)
	}
	if serviceOnly {
		return fmt.Sprintf("cloudflared %s → %s, %s", j.From, j.To, svcOnly)
	}
	return fmt.Sprintf("cloudflared %s → %s, Tunnel verbunden (%s)", j.From, j.To, detail)
}
