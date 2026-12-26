package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"pdh/internal/ha"
)

// inputLocked muss jeden Merker des Dienstes an Step weiterreichen – ein
// verlorener (etwa in einem Kommentar gelandeter) fällt sonst nicht auf.
func TestInputCarriesDaemonFlags(t *testing.T) {
	d, _ := upFollower(t)
	d.pendingRejoins.Add(1)
	defer d.pendingRejoins.Add(-1)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.undoRefused = true
	in := d.inputLocked(d.mono(), d.wall(), d.settingsLocked(), d.modeLocked(), d.views)
	if !in.RejoinBusy {
		t.Error("RejoinBusy fehlt: eine eingereihte Wiederanbindung würde ein zweites Mal angestoßen")
	}
	if !in.UndoRefused {
		t.Error("UndoRefused fehlt")
	}
}

// Die Freigabe eines Neustarts hält die automatische Übernahme kurz an; läuft
// schon ein Rollenwechsel, wird nicht freigegeben.
func TestGuardRestartHold(t *testing.T) {
	d, _ := upFollower(t)
	d.mu.Lock()
	d.up.job = rollingJob(ha.UpPrepare, 3)
	d.mu.Unlock()
	hold := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.inputLocked(d.mono(), d.wall(), d.settingsLocked(), d.modeLocked(), d.views).RestartHold
	}
	if ok, _, r := d.installGuard("j1", 1, ha.OpInstall); !ok || hold() {
		t.Fatalf("Nachfrage ohne Neustart: ok=%v %q hold=%v", ok, r, hold())
	}
	if ok, _, r := d.restartGuard("j1", 1, ha.OpInstall); !ok || !hold() {
		t.Fatalf("Neustart: ok=%v %q hold=%v", ok, r, hold())
	}
	d.restartRelease()
	if hold() {
		t.Fatal("Sperre nicht gelöst")
	}
	// Eine liegengebliebene Stimmbitte (Partner war kurz weg), auch mit erteilter Stimme, sperrt nicht:
	// solange der Partner aktiv zu sehen ist, führt sie zu keiner Übernahme.
	d.mu.Lock()
	d.carry.VotePending, d.voteGranted = 2, 2
	d.mu.Unlock()
	if ok, _, r := d.restartGuard("j1", 1, ha.OpInstall); !ok || !hold() {
		t.Fatalf("Partner zurück: ok=%v %q hold=%v", ok, r, hold())
	}
	d.restartRelease()
	d.mu.Lock()
	d.carry.HandoverPending = 2
	d.mu.Unlock()
	if ok, retry, r := d.restartGuard("j1", 1, ha.OpInstall); ok || !retry || hold() || !strings.Contains(r, "Rollenwechsel") {
		t.Fatalf("während der Übergabe: ok=%v retry=%v %q", ok, retry, r)
	}
}

// Ein schon gespeicherter langer Wartungsgrund wird im Herzschlag gekürzt.
func TestStoredMaintWhyShortInHeartbeat(t *testing.T) {
	d, _ := upFollower(t)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.p.Maint, d.p.MaintWhy = true, strings.Repeat("Fehler ", 40_000)
	b, err := json.Marshal(d.heartbeatLocked(true, d.views, d.wall()))
	if err != nil || len(b) > 4096 {
		t.Fatalf("Herzschlag %d Bytes (%v)", len(b), err)
	}
}

// Ein riesiger Fehlertext darf den Herzschlag nicht sprengen (64 KiB je Zeile).
func TestMaintWhyShortInHeartbeat(t *testing.T) {
	d, _ := upFollower(t)
	d.actionFailed(ha.Action{Kind: ha.ActPromote, Term: 2}, errors.New(strings.Repeat("Fehler ", 40_000)))
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.p.Maint || d.p.MaintWhy == "" {
		t.Fatalf("Wartung nicht eingeschaltet: %+v", d.p)
	}
	b, err := json.Marshal(d.heartbeatLocked(true, d.views, d.wall()))
	if err != nil || len(b) > 4096 {
		t.Fatalf("Herzschlag %d Bytes (%v)", len(b), err)
	}
}
