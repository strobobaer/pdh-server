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
	"fmt"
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

// drRollbackHeld: So beginnt die Meldung, wenn das Zurücksetzen vor dem ersten
// Schritt anhält. job.go lässt PDH dann mit dem Programm weiterlaufen, das da ist.
const drRollbackHeld = "Zurücksetzen angehalten"

// drBeforeRollback läuft vor install_update.sh --rollback. Ein Fehler hält das
// Zurücksetzen an: Der alte Agent bemerkte ein späteres Anhalten nie, der neue
// bleibt deshalb und richtet den Schutz wieder ein. done sonst danach aufrufen:
// Gelang das Zurücksetzen, startet gleich der alte Agent.
func (a *updateAgent) drBeforeRollback(commit string, now time.Time) (done func(success bool), err error) {
	if (!a.drSupported() && a.drPlain == nil) || a.drKnowsHalt(commit) {
		return func(bool) {}, nil
	}
	a.dr.switchMu.Lock()
	defer a.dr.switchMu.Unlock()
	a.drSetRollingBack(time.Now().Add(drRollbackMax)) // ab jetzt richtet kein Takt den Schutz wieder ein
	if a.drNoteHalt(now) {
		if err := a.drSave(); err != nil {
			log.Printf("ausfallschutz: state.json: %v", err)
		}
	}
	a.dr.mu.Lock()
	enabled := a.dr.Config.Enabled
	a.dr.mu.Unlock()
	if err = a.drRunPlain(); err != nil && enabled {
		log.Printf("ausfallschutz: Schutz vor vollem Datenträger nicht aufgehoben, zweiter Versuch: %v", err)
		a.sleepFn()(2 * time.Second)
		err = a.drRunPlain()
	}
	if err == nil {
		err = a.drHandOver(now)
	}
	if err != nil && enabled {
		err = fmt.Errorf("%s: Der Ausfallschutz ließ sich nicht auf die ältere Version vorbereiten (%w). Freien Platz und Datenbank prüfen, dann erneut zurücksetzen oder vorher den Ausfallschutz ausschalten", drRollbackHeld, err)
		log.Printf("ausfallschutz: ALARM: %v", err)
		a.dr.mu.Lock()
		a.dr.BaseNeeded, a.dr.BaseTry = true, time.Time{}
		a.dr.mu.Unlock()
		a.drFail("base", err)
		if serr := a.drSave(); serr != nil {
			log.Printf("ausfallschutz: state.json: %v", serr)
		}
		a.drSetRollingBack(time.Time{})
		a.dr.guardAt = time.Time{}
		return func(bool) {}, err
	}
	if err != nil { // ausgeschaltet: Das Skript ruft niemand auf
		log.Printf("ausfallschutz: Schutz vor vollem Datenträger vor dem Zurücksetzen nicht aufgehoben: %v", err)
	}
	return func(success bool) {
		a.dr.switchMu.Lock()
		defer a.dr.switchMu.Unlock()
		until := time.Time{}
		if success {
			// Ein Aufruf des bisherigen Skripts kann beim Tausch schon gelaufen sein und erst danach angehalten haben
			if err := a.drHandOver(time.Now()); err != nil {
				log.Printf("ausfallschutz: ALARM: Stand der Aufzeichnung nach dem Zurücksetzen nicht übergeben: %v – Ausfallschutz aus- und wieder einschalten", err)
			}
			until = time.Now().Add(2 * time.Minute) // der Neustart folgt nach wenigen Sekunden
		}
		a.drSetRollingBack(until)
		a.dr.guardAt = time.Time{} // bleibt dieser Agent, richtet er den Schutz wieder ein
	}, nil
}

// drHandOver übergibt den Stand an einen Agenten, der das Anhalten nicht kennt
// (Aufrufer hält switchMu, das Skript hält nicht mehr an): Unter der Sperre des
// Skripts den Vermerk lesen, die Lücke dauerhaft speichern, erst dann löschen.
func (a *updateAgent) drHandOver(now time.Time) error {
	spool := a.hp(drSpoolDir)
	save := func() error {
		if _, _, err := drReadHalt(spool); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("Vermerk „angehalten“ nicht lesbar: %w", err)
		}
		a.drNoteHalt(now)
		a.dr.mu.Lock()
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
			return fmt.Errorf("Zustand nicht gespeichert: %w", err)
		}
		return nil
	}
	err := drClearHaltAfter(spool, save)
	if errors.Is(err, os.ErrNotExist) { // noch kein Zwischenspeicher
		err = save()
	}
	if err != nil {
		return err
	}
	a.dr.mu.Lock()
	a.dr.HaltID = ""
	a.dr.mu.Unlock()
	return nil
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
