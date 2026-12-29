package main

// Lücken in der laufenden Aufzeichnung: Zeiträume, in denen Änderungen der
// Datenbank nicht im Archiv liegen (angehalten, ausgeschaltet). Eine Lücke
// beginnt nach der letzten gesicherten Datei und endet erst mit einer
// Grundsicherung, die nach dem Weiterlaufen begonnen hat. Bis dahin gilt der
// Sicherungsstand als nicht in Ordnung. luecken.json im Sicherungsordner hält
// die Liste für pdh-restore.sh und den zweiten Server fest.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

const drGapFile = "luecken.json"

type drGap struct {
	ID         string    `json:"id"`
	Host       string    `json:"host"`
	FirstWAL   string    `json:"first_wal,omitempty"` // erste fehlende Datei
	Reason     string    `json:"reason"`              // "voll" oder "aus"
	SavedUntil time.Time `json:"saved_until"`         // bis hierher reicht die Aufzeichnung davor
	HaltedAt   time.Time `json:"halted_at"`
	ResumedAt  time.Time `json:"resumed_at,omitzero"` // wird wieder archiviert seit
	ClosedAt   time.Time `json:"closed_at,omitzero"`  // Beginn der Grundsicherung danach
}

// drSpoolNewest: Zeit der neuesten WAL-Datei im Zwischenspeicher.
func drSpoolNewest(spool string) (t time.Time) {
	entries, _ := drSpoolFiles(spool)
	for _, e := range entries {
		if len(e.Name()) != 24 {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().After(t) {
			t = fi.ModTime().UTC()
		}
	}
	return t
}

// drNewGapLocked: neue Lücke ab at (a.dr.mu gehalten). newest: Zeit der
// neuesten Datei, die noch im Zwischenspeicher liegt.
func (a *updateAgent) drNewGapLocked(id, reason, wal string, at, newest time.Time) {
	saved := a.dr.LastWALAt
	if newest.After(saved) {
		saved = newest
	}
	if saved.IsZero() {
		// unbekannt: spätestens alle WALMaxMinutes wird eine Datei fertig
		saved = at.Add(-time.Duration(a.dr.Config.WALMaxMinutes) * time.Minute)
	}
	if saved.After(at) {
		saved = at
	}
	host, _ := os.Hostname()
	a.dr.Gaps = append(a.dr.Gaps, drGap{ID: id, Host: host, FirstWAL: wal, Reason: reason, SavedUntil: saved.UTC(), HaltedAt: at.UTC()})
	a.dr.HaltID = id
}

// drHaltedLocked: Lücke dieses Servers, in der noch nicht wieder archiviert wird.
func (a *updateAgent) drHaltedLocked() *drGap {
	for i := range a.dr.Gaps {
		if g := &a.dr.Gaps[i]; a.dr.HaltID != "" && g.ID == a.dr.HaltID && g.ResumedAt.IsZero() {
			return g
		}
	}
	return nil
}

func drOpenGaps(gaps []drGap) bool {
	return slices.ContainsFunc(gaps, func(g drGap) bool { return g.ClosedAt.IsZero() })
}

// drNoteHalt übernimmt den Vermerk des Skripts in den Zustand. Fehlt er wieder
// (weitergelaufen oder von Hand entfernt), endet nur das Anhalten, nicht die Lücke.
func (a *updateAgent) drNoteHalt(now time.Time) {
	spool := a.hp(drSpoolDir)
	h, halted, err := drReadHalt(spool)
	if errors.Is(err, os.ErrNotExist) {
		return // Zwischenspeicher gibt es (noch) nicht
	}
	if err != nil {
		a.drFail("halt", fmt.Errorf("Zustand der Archivierung nicht lesbar: %w", err))
		return
	}
	newest := drSpoolNewest(spool)
	a.dr.mu.Lock()
	if a.dr.switching || !a.dr.Config.Enabled {
		a.dr.mu.Unlock()
		return
	}
	g := a.drHaltedLocked()
	if !halted {
		if g != nil {
			g.ResumedAt = now.UTC()
		}
		a.dr.HaltID = ""
		a.dr.mu.Unlock()
		a.drOK("halt")
		return
	}
	if g == nil {
		id := h.WAL + "-" + strconv.FormatInt(h.At.Unix(), 10)
		if slices.ContainsFunc(a.dr.Gaps, func(o drGap) bool { return o.ID == id }) {
			// der andere Server hielt sie für beendet, der Vermerk gilt hier aber noch
			id += "-" + strconv.FormatInt(now.Unix(), 10)
		}
		a.drNewGapLocked(id, "voll", h.WAL, h.At, newest)
	}
	a.dr.mu.Unlock()
	a.drFail("halt", fmt.Errorf("Archivierung angehalten seit %s – Datenträger fast voll (%s frei). Änderungen der Datenbank seitdem fehlen in der Sicherung; sobald das Netzlaufwerk wieder da ist, geht es von selbst weiter",
		h.At.Local().Format("02.01.2006 15:04"), drGB(h.Free)))
}

// drRelease lässt wieder archivieren. Aufrufer: Zwischenspeicher ist aufs
// Laufwerk übertragen, oder dieser Server archiviert gerade nicht (Standby).
func (a *updateAgent) drRelease(now time.Time, needSpace bool) {
	spool := a.hp(drSpoolDir)
	if _, halted, err := drReadHalt(spool); err != nil || !halted {
		return
	}
	a.dr.mu.Lock()
	noted := a.drHaltedLocked() != nil && !a.dr.switching
	a.dr.mu.Unlock()
	if !noted {
		return // eben erst angehalten: der nächste Takt vermerkt zuerst die Lücke
	}
	if free, _, ok := drDisk(spool); needSpace && ok && free < drResumeFree {
		a.drFail("halt", fmt.Errorf("Archivierung angehalten: Das Netzlaufwerk ist da, aber auf dem Datenträger des Servers sind nur %s frei. Ab %s geht es von selbst weiter",
			drGB(free), drGB(drResumeFree)))
		return
	}
	// erst muss die Lücke sicher gespeichert sein, dann fällt der Vermerk
	if err := a.drSave(); err != nil {
		a.drFail("state", fmt.Errorf("Zustand nicht gespeichert: %w", err))
		return
	}
	a.drOK("state")
	if err := drClearHalt(spool); err != nil {
		a.drFail("halt", fmt.Errorf("Archivierung läuft nicht weiter: %w", err))
		return
	}
	a.drNoteHalt(now)
}

// drMergeGaps führt die Listen beider Server zusammen; gesetzte Zeiten gewinnen.
func drMergeGaps(own, other []drGap) []drGap {
	out := slices.Clone(own)
	for _, o := range other {
		i := slices.IndexFunc(out, func(g drGap) bool { return g.ID == o.ID && g.Host == o.Host })
		if i < 0 {
			out = append(out, o)
			continue
		}
		if out[i].ResumedAt.IsZero() {
			out[i].ResumedAt = o.ResumedAt
		}
		if out[i].ClosedAt.IsZero() {
			out[i].ClosedAt = o.ClosedAt
		}
	}
	slices.SortStableFunc(out, func(a, b drGap) int { return a.HaltedAt.Compare(b.HaltedAt) })
	return out
}

// drCloseGaps: geschlossen ist eine Lücke mit der ersten Grundsicherung, die
// nach dem Weiterlaufen begonnen hat (nicht mit der einer verworfenen
// Zeitlinie). Ohne ältere Grundsicherung gibt es nichts, was unterbrochen wäre.
func drCloseGaps(gaps []drGap, bases []drBaseInfo, tli uint32) []drGap {
	var out []drGap
	for _, g := range gaps {
		older := false
		for _, b := range bases {
			if t, ok := drWALTimeline(b.StartWAL); tli > 0 && ok && t > tli {
				continue
			}
			if b.Created.Before(g.HaltedAt) {
				older = true
			}
			if !g.ResumedAt.IsZero() && !b.Created.Before(g.ResumedAt) && (g.ClosedAt.IsZero() || b.Created.Before(g.ClosedAt)) {
				g.ClosedAt = b.Created
			}
		}
		if g.ResumedAt.IsZero() || older {
			out = append(out, g)
		}
	}
	return out
}

func drReadGaps(p string) ([]drGap, error) {
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	var v struct {
		Gaps []drGap `json:"luecken"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return v.Gaps, nil
}

func drWriteGaps(p string, gaps []drGap) error {
	b, err := json.MarshalIndent(map[string]any{"luecken": append([]drGap{}, gaps...)}, "", "  ")
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	tmp := p + "." + host + ".part"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// drSyncGaps gleicht die Lücken mit dem Sicherungsordner ab (Laufwerk
// erreichbar) und verlangt am aktiven Server die Grundsicherung, die sie schließt.
func (a *updateAgent) drSyncGaps(target string, tli uint32, active bool, now time.Time) {
	p := filepath.Join(target, drGapFile)
	drive, rerr := drReadGaps(p)
	a.dr.mu.Lock()
	own := slices.Clone(a.dr.Gaps)
	a.dr.mu.Unlock()
	if rerr == nil && len(own) == 0 && len(drive) == 0 {
		a.drOK("gaps")
		return
	}
	if _, err := os.ReadDir(filepath.Join(target, "base")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return // Grundsicherungen gerade nicht lesbar: nichts schließen, nichts aufräumen
	}
	merged := drMergeGaps(own, drive)
	a.dr.mu.Lock()
	active = active && a.dr.Config.Enabled && !a.dr.switching
	haltID, running := a.dr.HaltID, a.dr.Running
	a.dr.mu.Unlock()
	if active {
		// Vermerk des anderen Servers (oder vor einem Neuaufbau): Jetzt archiviert dieser
		for i := range merged {
			if g := &merged[i]; g.ResumedAt.IsZero() && g.ID != haltID {
				g.ResumedAt = now.UTC()
			}
		}
	}
	merged = drCloseGaps(merged, drListBases(filepath.Join(target, "base")), tli)
	if rerr != nil || !slices.Equal(drive, merged) {
		// unlesbar (abgebrochen geschrieben): mit dem eigenen Stand ersetzen
		if err := drWriteGaps(p, merged); err != nil {
			a.drFail("gaps", fmt.Errorf("Lücken nicht im Sicherungsordner vermerkt: %w", err))
			return
		}
	}
	a.drOK("gaps")
	a.dr.mu.Lock()
	defer a.dr.mu.Unlock()
	// zwischenzeitlich dazugekommene Lücken (Ausschalten) nicht verlieren
	for _, g := range a.dr.Gaps {
		if !slices.ContainsFunc(own, func(o drGap) bool { return o.ID == g.ID && o.Host == g.Host }) {
			merged = append(merged, g)
		}
	}
	a.dr.Gaps = merged
	if !active || running == "base" {
		return
	}
	for _, g := range merged {
		if g.ClosedAt.IsZero() && !g.ResumedAt.IsZero() {
			a.dr.BaseNeeded = true
			if a.dr.BaseTry.Before(g.ResumedAt) {
				a.dr.BaseTry = time.Time{} // sofort; nach einem Fehlversuch stündlich
			}
		}
	}
}

// drSwitch: Aus- und Einschalten führt ebenfalls eine Lücke. Sie wird vor dem
// Umschalten gespeichert; bei einem Fehler nimmt undo sie zurück.
func (a *updateAgent) drSwitch(from, to bool, now time.Time) (undo func(), err error) {
	newest := drSpoolNewest(a.hp(drSpoolDir))
	a.dr.mu.Lock()
	id := ""
	if from != to && a.drHaltedLocked() == nil {
		at := now
		if to && !a.dr.LastWALShip.IsZero() {
			at = a.dr.LastWALShip // von einer älteren Version ausgeschaltet: seit der letzten Übertragung offen
		}
		id = "aus-" + strconv.FormatInt(now.UnixNano(), 10)
		a.drNewGapLocked(id, "aus", "", at, newest)
	}
	a.dr.mu.Unlock()
	undo = func() {
		a.dr.mu.Lock()
		a.dr.Gaps = slices.DeleteFunc(a.dr.Gaps, func(g drGap) bool { return id != "" && g.ID == id })
		a.dr.mu.Unlock()
	}
	if err := a.drSave(); err != nil {
		undo()
		return nil, fmt.Errorf("Zustand nicht gespeichert: %w", err)
	}
	return undo, nil
}
