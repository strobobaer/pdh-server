package main

// Ausfallschutz nach einem Zurücksetzen im Verbund (I1): War beim Update „ohne
// Unterbrechung“ Server B schon hochgestuft (neue Zeitlinie N+1) und wurde
// dann zurückgesetzt, startet A aus seinem eingefrorenen Stand auf Zeitlinie N
// weiter. B hat bis dahin WAL und die History-Datei von N+1 archiviert (bzw.
// liegen sie noch in seinem Zwischenspeicher). Eine Wiederherstellung mit
// recovery_target_timeline=latest folgte sonst diesem verworfenen Stand, und
// die nächste echte Hochstufung von N stieße auf eine schon vorhandene N+1.
//
// Regel: Dateien einer Zeitlinie, die höher ist als die eigene aktuelle, sind
// verworfen – auf einem Server, der sie nicht selbst geschrieben haben kann.
//   - Zwischenspeicher (beide Server): solche Dateien nach <spool>/quarantaene/.
//   - Laufwerk (nur der aktive Server mit schreibbarer Datenbank, und nur wenn
//     der Partner gerade passiv zu sehen ist – nie während einer Übernahme):
//     nach <Ziel>/wal-quarantaene/<Zeit>/, danach sofort eine neue Grundsicherung.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// drTimelineScript: aktuelle Zeitlinie – am Primary die der Schreibposition
// (nach einer Hochstufung sofort die neue, anders als der letzte Checkpoint),
// am Standby die empfangene. Leer = unbekannt (z. B. Standby ohne Verbindung).
const drTimelineScript = `set -uo pipefail
runuser -u postgres -- psql -XAtqc "SELECT CASE WHEN pg_is_in_recovery() THEN (SELECT received_tli FROM pg_stat_wal_receiver) ELSE ('x' || substr(pg_walfile_name(pg_current_wal_lsn()), 1, 8))::bit(32)::int END"
`

// drWALName: WAL-Segment, History-, Sicherungs- oder Teil-Datei, ggf. gepackt.
var drWALName = regexp.MustCompile(`^([0-9A-F]{8})([0-9A-F]{16}(\.partial|\.[0-9A-F]{8}\.backup)?|\.history)(\.gz)?$`)

// drWALTimeline: Zeitlinie einer Archivdatei.
func drWALTimeline(name string) (uint32, bool) {
	m := drWALName.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	tli, err := strconv.ParseUint(m[1], 16, 32)
	return uint32(tli), err == nil && tli > 0
}

// drTimeline: eigene aktuelle Zeitlinie; 0 = unbekannt (dann nichts verschieben).
func (a *updateAgent) drTimeline(ctx context.Context) uint32 {
	if a.drTLI != nil {
		return a.drTLI(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := a.hostCommandEnv(ctx, false, drTimelineScript, nil).Output()
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// drQuarantine verschiebt die Dateien in root mit einer Zeitlinie über tli
// in den Ordner qdir darin (angelegt bei Bedarf). Rückgabe: verschobene Namen.
func drQuarantine(root *os.Root, sub, qdir string, tli uint32) ([]string, error) {
	d, err := root.Open(sub)
	if err != nil {
		return nil, err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	var moved []string
	for _, n := range names {
		t, ok := drWALTimeline(n)
		if !ok || t <= tli {
			continue
		}
		if fi, err := root.Lstat(path.Join(sub, n)); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if err := root.MkdirAll(qdir, 0o750); err != nil {
			return moved, err
		}
		if err := root.Rename(path.Join(sub, n), path.Join(qdir, n)); err != nil {
			return moved, fmt.Errorf("%s nicht beiseitegelegt: %w", n, err)
		}
		moved = append(moved, n)
	}
	return moved, nil
}

// drQuarantineSpool: verworfene Zeitlinien im eigenen Zwischenspeicher
// beiseitelegen, bevor sie aufs Laufwerk gehen.
func (a *updateAgent) drQuarantineSpool(tli uint32) {
	var moved []string
	root, err := drOpenSpool(a.hp(drSpoolDir))
	if err == nil {
		moved, err = drQuarantine(root, ".", "quarantaene", tli)
		root.Close()
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("ausfallschutz: Zwischenspeicher: %v", err)
	}
	if len(moved) > 0 {
		log.Printf("ausfallschutz: ALARM: %d Datei(en) einer verworfenen Zeitlinie (über %d) im Zwischenspeicher beiseitegelegt (%s/quarantaene): %s",
			len(moved), tli, drSpoolDir, strings.Join(moved, ", "))
	}
}

// drPruneQuarantine löscht im Zwischenspeicher beiseitegelegte Dateien, wenn
// seit der Aufbewahrungsfrist (mindestens 14 Tage) keine mehr dazukam.
func (a *updateAgent) drPruneQuarantine(keepDays int, now time.Time) {
	root, err := drOpenSpool(a.hp(drSpoolDir))
	if err != nil {
		return
	}
	defer root.Close()
	fi, err := root.Lstat("quarantaene")
	if err != nil || !fi.IsDir() || now.Sub(fi.ModTime()) <= time.Duration(max(keepDays, 14))*24*time.Hour {
		return
	}
	d, err := root.Open("quarantaene")
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	d.Close()
	n := 0
	for _, name := range names {
		p := path.Join("quarantaene", name)
		if fi, err := root.Lstat(p); err == nil && fi.Mode().IsRegular() && drWALName.MatchString(name) && root.Remove(p) == nil {
			n++
		}
	}
	if n > 0 {
		log.Printf("ausfallschutz: %d alte Datei(en) einer verworfenen Zeitlinie im Zwischenspeicher gelöscht", n)
	}
}

// drQuarantineDrive: verworfene Zeitlinien auf dem Laufwerk beiseitelegen und
// eine neue Grundsicherung anstoßen. true = etwas verschoben.
func (a *updateAgent) drQuarantineDrive(target string, tli uint32, now time.Time) bool {
	qdir := path.Join("wal-quarantaene", now.UTC().Format("20060102T150405Z"))
	var moved []string
	root, err := os.OpenRoot(target)
	if err == nil {
		moved, err = drQuarantine(root, "wal", qdir, tli)
		root.Close()
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		a.drFail("wal", fmt.Errorf("Verworfene Zeitlinie nicht beiseitegelegt: %w", err))
	}
	if len(moved) == 0 {
		return false
	}
	a.dr.mu.Lock()
	if a.hp(a.dr.Config.Target) == target { // sonst inzwischen umgestellt
		a.dr.BaseNeeded, a.dr.BaseTry = true, time.Time{}
		if t, ok := drWALTimeline(a.dr.LastWALFile); ok && t > tli {
			a.dr.LastWALFile = "" // gerade beiseitegelegt
		}
	}
	a.dr.mu.Unlock()
	log.Printf("ausfallschutz: ALARM: %d Datei(en) einer verworfenen Zeitlinie (über %d, etwa nach einem Zurücksetzen im Verbund) nach %s verschoben – neue Grundsicherung folgt: %s",
		len(moved), tli, filepath.Join(target, qdir), strings.Join(moved, ", "))
	return true
}

// drPartnerPassive: Verbund mit gerade sichtbarem, passivem Partner (dann kann
// keine höhere Zeitlinie mehr gültig entstehen). Ohne pdh-ha: false.
func (a *updateAgent) drPartnerPassive(ctx context.Context) bool {
	if a.drPartner != nil {
		return a.drPartner(ctx)
	}
	if _, err := os.Stat(filepath.Join(haEtcDir(), "node.json")); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var st struct {
		Self  haSelf `json:"self"`
		Peers []struct {
			Kind string `json:"kind"`
			Role string `json:"role"`
			Seen bool   `json:"seen"`
		} `json:"peers"`
	}
	if code, err := haDo(ctx, http.MethodGet, "/v1/status", nil, &st); err != nil || code != http.StatusOK || st.Self.Role != "aktiv" {
		return false
	}
	for _, p := range st.Peers {
		if p.Kind == "node" {
			return p.Seen && p.Role == "passiv"
		}
	}
	return false
}
