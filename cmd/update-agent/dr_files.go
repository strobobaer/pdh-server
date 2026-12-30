package main

// Ausfallschutz: WAL-Dateien aus dem Zwischenspeicher aufs Laufwerk verschieben,
// Fälligkeiten und die Schleife des Agenten.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

// drHostPath: Dateizugriff im Namensraum des Hosts. Der systemd-Dienst läuft mit
// PrivateTmp/ProtectSystem in einem eigenen Mount-Namensraum.
func drHostPath(mode, p string) string {
	if mode == "systemd" {
		return "/proc/1/root" + p
	}
	return p
}

func (a *updateAgent) hp(p string) string { return drHostPath(a.mode, p) }

// drSpoolFiles: fertige WAL-Dateien im Zwischenspeicher, sortiert (ohne .part).
// Nur echte WAL-Namen: Der Ordner gehört postgres, der Agent löscht hier als root.
func drSpoolFiles(spool string) ([]os.FileInfo, error) {
	root, err := drOpenSpool(spool)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return drSpoolList(root)
}

func drSpoolList(root *os.Root) ([]os.FileInfo, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []os.FileInfo
	for _, n := range names {
		if !drWALName.MatchString(n) || strings.HasSuffix(n, ".gz") {
			continue
		}
		if fi, err := root.Lstat(n); err == nil && fi.Mode().IsRegular() {
			out = append(out, fi)
		}
	}
	return out, nil
}

func drSpoolInfo(spool string) (files int, bytes int64, oldest time.Time) {
	entries, _ := drSpoolFiles(spool)
	for _, info := range entries {
		files++
		bytes += info.Size()
		if oldest.IsZero() || info.ModTime().Before(oldest) {
			oldest = info.ModTime()
		}
	}
	return
}

// drSameContent: Inhalt von src gleich dem entpackten Inhalt von gz? WAL-Dateien
// sind immer gleich groß – nur der Inhalt verrät eine fremde Datenbank.
func drSameContent(root *os.Root, src, gz string) (bool, error) {
	hash := func(r io.Reader) ([]byte, error) {
		h := sha256.New()
		if _, err := io.Copy(h, r); err != nil {
			return nil, err
		}
		return h.Sum(nil), nil
	}
	in, _, err := drOpenPlain(root, src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	a, err := hash(in)
	if err != nil {
		return false, err
	}
	f, err := os.Open(gz)
	if err != nil {
		return false, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return false, err
	}
	b, err := hash(zr)
	if err != nil {
		return false, err
	}
	return bytes.Equal(a, b), nil
}

// drShipFile packt eine Datei nach dst (.part, fsync, rename). Der gzip-Kopf
// trägt die Zeit des Inhalts – daraus liest pdh-restore.sh, wie weit das Archiv reicht.
func drShipFile(root *os.Root, src, dst string) error {
	in, fi, err := drOpenPlain(root, src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	zw.ModTime = fi.ModTime()
	_, err = io.Copy(zw, in)
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if serr := out.Sync(); err == nil {
		err = serr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return drRename(tmp, dst)
}

// drRename benennt um und schreibt auch den Ordner dauerhaft. Nicht jedes
// Netzdateisystem kann das; dann bleibt es beim Umbenennen. Ein echter
// Schreibfehler zählt: Der Aufrufer behält seine Quelle und versucht es erneut.
func drRename(tmp, dst string) error {
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return drSyncDir(filepath.Dir(dst))
}

// drDirSync: in Tests ersetzbar.
var drDirSync = func(d *os.File) error {
	if runtime.GOOS == "windows" { // kennt es nicht (nur Entwicklung)
		return nil
	}
	return d.Sync()
}

func drSyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// „nicht unterstützt“ melden Dateisysteme als EINVAL, ENOTSUP oder ENOSYS
	if err := drDirSync(d); err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, syscall.EINVAL) {
		return fmt.Errorf("Ordner nicht dauerhaft geschrieben: %w", err)
	}
	return nil
}

// drShipWAL verschiebt fertige WAL-Dateien gepackt nach walDir. Die Quelle wird
// erst gelöscht, wenn das Ziel vollständig geschrieben ist; beim ersten Fehler
// bleibt der Rest im Zwischenspeicher.
func drShipWAL(spool, walDir string) (shipped int, last string, err error) {
	return drShipWALIf(spool, walDir, func(_ string, remove func() error) error { return remove() })
}

// errDRChanged: Während des Zugriffs aufs Laufwerk wurde umgestellt. Das
// Ergebnis gilt dem alten Ziel und ändert nichts mehr.
var errDRChanged = errors.New("Ausfallschutz inzwischen umgestellt")

// drShipWALIf: commit entscheidet je Datei, ob die Quelle jetzt fallen darf (remove).
func drShipWALIf(spool, walDir string, commit func(name string, remove func() error) error) (shipped int, last string, err error) {
	if fi, err := os.Stat(walDir); err != nil || !fi.IsDir() {
		return 0, "", fmt.Errorf("Netzlaufwerk nicht erreichbar: %s", walDir)
	}
	root, err := drOpenSpool(spool)
	if err != nil {
		return 0, "", err
	}
	defer root.Close()
	entries, err := drSpoolList(root)
	if err != nil {
		return 0, "", err
	}
	for _, e := range entries {
		dst := filepath.Join(walDir, e.Name()+".gz")
		if _, err := os.Stat(dst); err == nil {
			// schon da: nach einem Abbruch zwischen Schreiben und Löschen gleich
			if same, err := drSameContent(root, e.Name(), dst); err != nil || !same {
				return shipped, last, fmt.Errorf("WAL %s liegt schon mit anderem Inhalt auf dem Laufwerk (sichert ein zweiter Server in denselben Ordner?)", e.Name())
			}
			if err := drSyncDir(walDir); err != nil {
				return shipped, last, fmt.Errorf("WAL %s nicht übertragen: %w", e.Name(), err)
			}
		} else if err := drShipFile(root, e.Name(), dst); err != nil {
			return shipped, last, fmt.Errorf("WAL %s nicht übertragen: %w", e.Name(), err)
		}
		if err := commit(e.Name(), func() error { return root.Remove(e.Name()) }); err != nil {
			return shipped, last, err
		}
		shipped++
		if len(e.Name()) == 24 {
			last = e.Name() // nur ganze Segmente: daran misst sich, wie weit das Archiv reicht
		}
	}
	return shipped, last, nil
}

// drTargetCheck: Zielordner vorhanden und beschreibbar?
func drTargetCheck(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return errors.New("Netzlaufwerk nicht erreichbar: " + dir)
	}
	probe := filepath.Join(dir, ".pdh-schreibtest")
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return errors.New("Netzlaufwerk nicht beschreibbar: " + dir)
	}
	return os.Remove(probe)
}

// drBaseDue: Grundsicherung fällig – noch keine oder heutiger Termin erreicht
// und seitdem keine gelaufen.
func drBaseDue(last time.Time, hour int, now time.Time) bool {
	if last.IsZero() {
		return true
	}
	sched := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	return !now.Before(sched) && last.Before(sched)
}

// drBaseRetryOK: nach einem Versuch frühestens eine Stunde später erneut.
func drBaseRetryOK(lastTry, now time.Time) bool {
	return lastTry.IsZero() || now.Sub(lastTry) >= time.Hour
}

func drFilesDue(last time.Time, minutes int, now time.Time) bool {
	return last.IsZero() || now.Sub(last) >= time.Duration(minutes)*time.Minute
}

// drLoop: jede Minute WAL verschieben, fällige Läufe starten.
func (a *updateAgent) drLoop(ctx context.Context) {
	if !a.drSupported() {
		return
	}
	a.drUnpauseN8N(ctx)
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		a.drTick(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// drTick: ein Durchlauf in zwei Teilen. Der erste arbeitet nur auf diesem Server
// und unter switchMu. Der zweite greift aufs Netzlaufwerk zu, das minutenlang
// hängen kann – dabei ist switchMu nie gehalten, Ausschalten geht also immer.
func (a *updateAgent) drTick(ctx context.Context, now time.Time) {
	// Wartungsfenster zuerst (auch ohne Sicherung): Beginn „vor dem Abgleich“
	// hält den Dateiabgleich unten an, bis das Fenster beendet ist.
	a.windowTick(ctx, now)
	if !a.dr.switchMu.TryLock() {
		return // Aus-/Einschalten läuft: der nächste Takt sieht den fertigen Stand
	}
	t, ok := a.drTickLocal(ctx, now)
	a.dr.switchMu.Unlock()
	if ok {
		a.drTickDrive(ctx, t, now)
	}
}

// drTickState: was der erste Teil des Takts festgestellt hat.
type drTickState struct {
	cfg    drConfig
	active bool   // dieser Server sichert
	tli    uint32 // Zeitlinie der Datenbank, 0 = unbekannt
	newest time.Time
	gaps   bool
}

func (a *updateAgent) drTickLocal(ctx context.Context, now time.Time) (t drTickState, ok bool) {
	a.dr.mu.Lock()
	t.cfg = a.dr.Config
	a.dr.mu.Unlock()
	if t.cfg.Target == "" {
		return t, false
	}
	// zwei Server (pdh-ha): nur der aktive Knoten sichert. Schon erzeugte
	// WAL-Dateien im Zwischenspeicher gehören zur Geschichte der Datenbank und
	// gehen trotzdem aufs Laufwerk (z. B. nach dem Abgeben).
	t.active = a.drCheckActive(ctx)
	if files, _ := drSpoolFiles(a.hp(drSpoolDir)); len(files) > 0 || t.active {
		t.tli = a.drTimeline(ctx)
	}
	if t.tli > 0 {
		// I1: verworfene Zeitlinie (Zurücksetzen im Verbund) nie aufs Laufwerk
		a.drQuarantineSpool(t.tli)
	}
	a.drPruneQuarantine(t.cfg.KeepDays, now)
	a.drRefreshGuard(ctx, t.cfg, now)
	if a.drNoteHalt(now) { // sofort sichern: das Laufwerk kann gleich hängen
		if err := a.drSave(); err != nil {
			log.Printf("ausfallschutz: state.json: %v", err)
		}
	}
	t.newest = drSpoolNewest(a.hp(drSpoolDir))
	a.dr.mu.Lock()
	standby := a.dr.standby
	t.gaps = len(a.dr.Gaps) > 0
	a.dr.mu.Unlock()
	if !t.active && standby {
		a.drRelease(false) // archiviert nicht: der Vermerk gilt nicht mehr
	}
	return t, true
}

// drIfSame führt fn unter switchMu aus, wenn seit Beginn des Takts nicht umgestellt
// wurde. Nur so kommt etwas vom Laufwerk in den Zustand: Was ein hängender Takt vom
// alten Ziel mitbringt, sagt nichts über das neue. false = umgestellt, nichts getan.
func (a *updateAgent) drIfSame(c drConfig, fn func()) bool {
	a.dr.switchMu.Lock()
	defer a.dr.switchMu.Unlock()
	if !a.drSameConfig(c) {
		return false
	}
	fn()
	return true
}

// drSameConfig: seit Beginn des Takts nicht umgestellt.
func (a *updateAgent) drSameConfig(c drConfig) bool {
	a.dr.mu.Lock()
	defer a.dr.mu.Unlock()
	return a.dr.Config == c
}

func (a *updateAgent) drTickDrive(ctx context.Context, t drTickState, now time.Time) {
	save := func() {
		if err := a.drSave(); err != nil {
			log.Printf("ausfallschutz: state.json: %v", err)
		}
	}
	target := a.hp(t.cfg.Target)
	walDir := filepath.Join(target, "wal")
	ship := func() error {
		_ = os.MkdirAll(walDir, 0o750)
		n, _, err := drShipWALIf(a.hp(drSpoolDir), walDir, func(name string, remove func() error) error {
			err := errDRChanged
			a.drIfSame(t.cfg, func() {
				if err = remove(); err != nil {
					return
				}
				a.dr.mu.Lock()
				a.dr.LastWALShip = now.UTC()
				if len(name) == 24 {
					a.dr.LastWALFile = max(a.dr.LastWALFile, name) // Zeitlinie, dann Nummer: nie zurück
				}
				a.dr.mu.Unlock()
			})
			return err
		})
		if n > 0 && err == nil {
			a.drIfSame(t.cfg, func() {
				a.dr.mu.Lock()
				if t.newest.After(a.dr.LastWALAt) {
					a.dr.LastWALAt = t.newest
				}
				a.dr.mu.Unlock()
			})
		}
		return err
	}
	if !t.active {
		if files, _ := drSpoolFiles(a.hp(drSpoolDir)); (len(files) > 0 || t.gaps) && drTargetCheck(target) == nil && a.drOwnerCheck(ctx, t.cfg.Target) == nil {
			if !errors.Is(ship(), errDRChanged) {
				a.drSyncGaps(ctx, target, t, false, now)
			}
		}
		save()
		return
	}
	check := func() error {
		if err := drTargetCheck(target); err != nil {
			return err
		}
		return a.drOwnerCheck(ctx, t.cfg.Target)
	}
	if t.cfg.Enabled {
		check = func() error { return a.drPrepareTarget(ctx, t.cfg.Target) }
	}
	if err := check(); err != nil {
		if t.cfg.Enabled && a.drIfSame(t.cfg, func() { a.drFail("wal", err) }) {
			_ = a.drSave()
		}
		return
	}
	if !a.drSameConfig(t.cfg) {
		return // währenddessen umgestellt: der nächste Takt arbeitet mit dem neuen Stand
	}
	if t.tli > 0 && a.drPartnerPassive(ctx) {
		// I1: verworfene Zeitlinie auf dem Laufwerk beiseitelegen, neue Grundsicherung
		a.drQuarantineDrive(target, t.tli, now)
	}
	err := ship()
	if !a.drIfSame(t.cfg, func() {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			a.drFail("wal", err)
		} else {
			a.drOK("wal")
		}
	}) {
		return
	}
	a.drSyncGaps(ctx, target, t, err == nil, now)
	if t.cfg.Enabled && a.drSameConfig(t.cfg) {
		a.drStartDue(t.cfg, now)
	}
	save()
}

// drStartDue startet fällige Läufe. Der Dateiabgleich wartet, solange ein
// Wartungsfenster mit Beginn „vor dem Abgleich“ läuft (window.go).
func (a *updateAgent) drStartDue(cfg drConfig, now time.Time) {
	a.dr.mu.Lock()
	lastBase, lastTry, lastFiles, baseNeeded := a.dr.LastBase, a.dr.BaseTry, a.dr.LastFileSync, a.dr.BaseNeeded
	if a.dr.FilesTry.After(lastFiles) {
		lastFiles = a.dr.FilesTry // nach einem Fehler erst im nächsten Intervall erneut
	}
	a.dr.mu.Unlock()
	// Dateien zuerst: die Grundsicherung übernimmt die Quellen des letzten Abgleichs
	if drFilesDue(lastFiles, cfg.FileSyncMinutes, now) && !a.windowHoldsFiles() && a.drStartRun("files") == nil {
		a.dr.mu.Lock()
		a.dr.FilesTry = now
		a.dr.mu.Unlock()
	}
	if (baseNeeded || drBaseDue(lastBase, cfg.BaseHour, now)) && drBaseRetryOK(lastTry, now) && a.drStartRun("base") == nil {
		a.dr.mu.Lock()
		a.dr.BaseTry = now
		a.dr.mu.Unlock()
	}
}

// drListBases: vollständige Grundsicherungen (Ordner mit info.json, ohne .part), neueste zuerst.
func drListBases(baseDir string) []drBaseInfo {
	out, _ := drReadBases(baseDir)
	return out
}

// drReadBases meldet einen Lesefehler, statt eine Grundsicherung zu übergehen.
func drReadBases(baseDir string) ([]drBaseInfo, error) {
	entries, err := os.ReadDir(baseDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var out []drBaseInfo
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(baseDir, e.Name(), "info.json"))
		if rerr != nil {
			if err == nil && !errors.Is(rerr, os.ErrNotExist) {
				err = rerr
			}
			continue
		}
		var info drBaseInfo
		if json.Unmarshal(b, &info) != nil || info.StartWAL == "" {
			continue
		}
		info.Name = e.Name()
		if fi, err := os.Stat(filepath.Join(baseDir, e.Name(), "base.tar.gz")); err == nil {
			info.Bytes = fi.Size()
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, err
}

// drPrunePlan: Grundsicherungen älter als keepDays entfernen – die neueste
// bleibt immer. oldestStart ist die erste WAL-Datei, die noch gebraucht wird.
func drPrunePlan(bases []drBaseInfo, keepDays int, now time.Time) (remove []string, oldestStart string) {
	sorted := append([]drBaseInfo(nil), bases...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Created.After(sorted[j].Created) })
	limit := time.Duration(keepDays) * 24 * time.Hour
	for i, b := range sorted {
		if i > 0 && now.Sub(b.Created) > limit {
			remove = append(remove, b.Name)
			continue
		}
		oldestStart = b.StartWAL
	}
	return remove, oldestStart
}

// drPruneWAL löscht WAL-Dateien vor oldestStart; .history-Dateien bleiben.
func drPruneWAL(walDir, oldestStart string) (removed int, err error) {
	entries, err := os.ReadDir(walDir)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".gz")
		if len(name) != 24 || name == e.Name() || name >= oldestStart {
			continue
		}
		if err := os.Remove(filepath.Join(walDir, e.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// drPruneTrash: Papierkorb-Tage (JJJJ-MM-TT) älter als keepDays entfernen.
func drPruneTrash(trashDir string, keepDays int, now time.Time) error {
	entries, err := os.ReadDir(trashDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		day, perr := time.Parse("2006-01-02", e.Name())
		if perr != nil || !e.IsDir() || now.Sub(day) <= time.Duration(keepDays)*24*time.Hour {
			continue
		}
		if err := os.RemoveAll(filepath.Join(trashDir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// drEnsureTarget legt den Sicherungsordner an – nur wenn das Laufwerk wirklich
// eingebunden ist (sonst landete die Sicherung auf der lokalen Platte unter
// /mnt/pdh). fsRoot: "/proc/1/root" im systemd-Modus, in Tests ein Temp-Ordner.
func drEnsureTarget(fsRoot, target, mountRoot string, mounted map[string]bool) error {
	root := path.Clean(mountRoot) + "/"
	driveDir := path.Dir(path.Dir(target)) // <Laufwerk>/PDH-Ausfallschutz/<host>
	if strings.HasPrefix(target, root) {
		key := strings.SplitN(strings.TrimPrefix(target, root), "/", 2)[0]
		if !mounted[key] {
			return fmt.Errorf("Netzlaufwerk %s ist nicht eingebunden", key)
		}
		driveDir = root + key
	}
	if fi, err := os.Stat(fsRoot + driveDir); err != nil || !fi.IsDir() {
		return errors.New("Netzlaufwerk nicht erreichbar: " + driveDir)
	}
	return os.MkdirAll(fsRoot+target, 0o750)
}

// drPrepareTarget: Sicherungsordner anlegen, auf Schreibbarkeit und Besitzer prüfen.
func (a *updateAgent) drPrepareTarget(ctx context.Context, target string) error {
	fsRoot := strings.TrimSuffix(a.hp("/"), "/")
	if err := drEnsureTarget(fsRoot, target, mountRoot(), a.mountedTargets()); err != nil {
		return err
	}
	if err := drTargetCheck(a.hp(target)); err != nil {
		return err
	}
	return a.drOwnerCheck(ctx, target)
}
