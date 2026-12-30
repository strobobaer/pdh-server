package main

// Zurücksetzen auf eine ältere Version (Einzelserver und Verbund): Der letzte
// Schritt von install_update.sh --rollback setzt auch den alten Agenten ein. Vor
// 0.82.509 kannte er das Anhalten nicht: Hielte das Skript hinter archive_command
// danach an, verwürfe Postgres dauerhaft WAL, und die Karte bliebe grün. Deshalb
// legt der neue Agent vorher ein Skript ohne Anhalten ab, hebt ein bestehendes
// auf und hinterlässt eine offene Lücke so, dass auch der alte Agent sie meldet
// und eine Grundsicherung beginnt. Nach dem nächsten Update richtet der Agent
// den Schutz von selbst wieder ein (drRefreshGuard).

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

// drGuardMarker: Datei, an der man einem Stand ansieht, dass er das Anhalten kennt.
const drGuardMarker = "cmd/update-agent/dr_guard.go"

// drRollbackMax: danach gilt der Agent wieder als bleibend, falls nie ein Ende kam.
const drRollbackMax = 2 * time.Hour

const drPlainScript = `set -Eeuo pipefail
` + drPGHelpers + `
[ -f ` + drGuardPath + ` ] || exit 0
install_guard
`

func (a *updateAgent) drRollingBack() bool {
	a.dr.mu.Lock()
	defer a.dr.mu.Unlock()
	return time.Now().Before(a.dr.rollingBack)
}

func (a *updateAgent) drSetRollingBack(until time.Time) {
	a.dr.mu.Lock()
	a.dr.rollingBack = until
	a.dr.mu.Unlock()
}

// drKnowsHalt: Kennt der Agent dieses Stands das Anhalten? Unklar gilt als nein.
func (a *updateAgent) drKnowsHalt(commit string) bool {
	return commit != "" && exec.Command("git", "-c", "safe.directory=*", "-C", a.repoDir, "cat-file", "-e", commit+":"+drGuardMarker).Run() == nil
}

// drBeforeRollback läuft vor install_update.sh --rollback und bricht es nie ab.
// done danach aufrufen: Gelang das Zurücksetzen, startet gleich der alte Agent.
func (a *updateAgent) drBeforeRollback(commit string, now time.Time) (done func(success bool)) {
	if (!a.drSupported() && a.drPlain == nil) || a.drKnowsHalt(commit) {
		return func(bool) {}
	}
	a.dr.switchMu.Lock()
	defer a.dr.switchMu.Unlock()
	a.drSetRollingBack(time.Now().Add(drRollbackMax)) // ab jetzt richtet kein Takt den Schutz wieder ein
	a.drNoteHalt(now)
	if err := a.drRunPlain(); err != nil {
		log.Printf("ausfallschutz: ALARM: Schutz vor vollem Datenträger vor dem Zurücksetzen nicht aufgehoben: %v – danach den Ausfallschutz aus- und wieder einschalten", err)
	}
	// Unter der Sperre des Skripts: danach ist kein Aufruf der alten Fassung mehr unterwegs
	if err := drClearHalt(a.hp(drSpoolDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("ausfallschutz: Vermerk „angehalten“ vor dem Zurücksetzen nicht entfernt: %v", err)
	}
	a.dr.mu.Lock()
	a.dr.HaltID = ""
	open := a.dr.Config.Enabled && drOpenGaps(a.dr.Gaps)
	if open {
		a.dr.BaseNeeded, a.dr.BaseTry = true, time.Time{}
	}
	a.dr.mu.Unlock()
	a.drOK("halt")
	if open {
		// „base“ zeigt auch eine ältere Version als Fehler; ihre nächste Grundsicherung löscht ihn
		a.drFail("base", errors.New("Vor dem Zurücksetzen auf eine ältere Version war die Aufzeichnung der Datenbank-Änderungen unterbrochen – eine neue Grundsicherung ist nötig und beginnt von selbst"))
	}
	if err := a.drSave(); err != nil {
		log.Printf("ausfallschutz: state.json: %v", err)
	}
	return func(success bool) {
		until := time.Time{}
		if success {
			until = time.Now().Add(2 * time.Minute) // der Neustart folgt nach wenigen Sekunden
		}
		a.drSetRollingBack(until)
		a.dr.switchMu.Lock()
		a.dr.guardAt = time.Time{} // bleibt dieser Agent, richtet er den Schutz wieder ein
		a.dr.switchMu.Unlock()
	}
}

func (a *updateAgent) drRunPlain() error {
	if a.drPlain != nil {
		return a.drPlain()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := a.hostCommandEnv(ctx, false, drPlainScript, map[string]string{"PDH_DR_GUARD": drGuardPlain}).CombinedOutput()
	if err != nil {
		return errors.New(drLastLine(strings.TrimSpace(string(out)), err))
	}
	return nil
}
