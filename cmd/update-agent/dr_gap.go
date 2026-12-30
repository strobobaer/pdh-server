package main

// Lücken in der laufenden Aufzeichnung: Änderungen der Datenbank, die nicht im
// Archiv liegen. Vier Regeln, im Zweifel gilt die Lücke als offen:
//
//  1. Wer unterbricht (Anhalten, Ausschalten), vermerkt zuerst die Lücke.
//  2. Weiter geht es erst, wenn die Lücke auf dem Laufwerk steht. Danach hält
//     ResumedWAL fest, ab welcher WAL-Datei nachweislich wieder archiviert wird:
//     die Schreibposition, gelesen nach der Freigabe und mit wirksamer Einstellung.
//  3. Geschlossen ist sie nur durch eine bestimmte Grundsicherung (ClosedBase)
//     derselben Zeitlinie, die ab ResumedWAL oder später beginnt. Uhrzeiten
//     entscheiden nichts.
//  4. Unabhängig davon muss von der neuesten Grundsicherung an jede WAL-Datei
//     im Archiv liegen. Fehlt eine, ist auch das eine Lücke – gleich, warum.
//
// Jeder Server schreibt nur seine eigene Datei luecken-<Server>.json in den
// Sicherungsordner und liest die der anderen mit. Rührt sich eine fremde einen
// Tag lang nicht (Server umbenannt, Ordner kopiert), übernimmt er sie.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type drGap struct {
	ID         string    `json:"id"`
	Host       string    `json:"host"`
	FirstWAL   string    `json:"first_wal,omitempty"`   // erste fehlende Datei
	Reason     string    `json:"reason"`                // "voll", "aus" oder "loch" (Datei fehlt im Archiv)
	SavedUntil time.Time `json:"saved_until,omitzero"`  // Inhalt der letzten Datei davor; leer = unbekannt (nur Anzeige)
	HaltedAt   time.Time `json:"halted_at"`             // seitdem bekannt
	ResumedAt  time.Time `json:"resumed_at,omitzero"`   // Anzeige und Wartezeit nach Fehlversuchen
	ResumedWAL string    `json:"resumed_wal,omitempty"` // ab dieser Datei wird wieder archiviert
	ClosedAt   time.Time `json:"closed_at,omitzero"`    // Beginn von ClosedBase
	ClosedBase string    `json:"closed_base,omitempty"` // Grundsicherung, die sie schließt
}

func (g drGap) same(o drGap) bool { return g.ID == o.ID && g.Host == o.Host }

// drSpoolNewest: Zeit der neuesten WAL-Datei im Zwischenspeicher. Das Skript
// erhält die Zeit aus pg_wal – sie ist der letzte Schreibzugriff, nicht die Kopie.
func drSpoolNewest(spool string) (t time.Time) {
	files, _ := drSpoolFiles(spool)
	for _, fi := range files {
		if len(fi.Name()) == 24 && fi.ModTime().After(t) {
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
	if saved.After(at) {
		saved = at
	}
	a.dr.Gaps = append(a.dr.Gaps, drGap{ID: id, Host: drHost(), FirstWAL: wal, Reason: reason, SavedUntil: saved.UTC(), HaltedAt: at.UTC()})
}

func drHost() string {
	h, _ := os.Hostname()
	return h
}

// drHaltedLocked: Lücke dieses Servers, in der gerade nicht archiviert wird.
func (a *updateAgent) drHaltedLocked() *drGap {
	for i := range a.dr.Gaps {
		if g := &a.dr.Gaps[i]; a.dr.HaltID != "" && g.ID == a.dr.HaltID && g.ClosedAt.IsZero() {
			return g
		}
	}
	return nil
}

func drOpenGaps(gaps []drGap) bool {
	return slices.ContainsFunc(gaps, func(g drGap) bool { return g.ClosedAt.IsZero() })
}

// ── WAL-Positionen ─────────────────────────────────────────────────────────

const drWALSegDefault = 16 << 20

// drWALPos zerlegt einen Segmentnamen in Zeitlinie und laufende Nummer.
func drWALPos(name string, segBytes int64) (tli uint32, seg uint64, ok bool) {
	if len(name) != 24 || !drWALName.MatchString(name) {
		return 0, 0, false
	}
	t, _ := strconv.ParseUint(name[:8], 16, 32)
	hi, _ := strconv.ParseUint(name[8:16], 16, 64)
	lo, _ := strconv.ParseUint(name[16:], 16, 64)
	return uint32(t), hi*drPerLog(segBytes) + lo, true
}

func drPerLog(segBytes int64) uint64 {
	if segBytes < 1<<20 || segBytes > 1<<30 {
		segBytes = drWALSegDefault
	}
	return uint64(1<<32) / uint64(segBytes)
}

func drWALSegName(tli uint32, seg uint64, segBytes int64) string {
	n := drPerLog(segBytes)
	return fmt.Sprintf("%08X%08X%08X", tli, seg/n, seg%n)
}

// drChainHole folgt den Dateien ab start auf derselben Zeitlinie. missing ist
// die erste, die fehlt, obwohl spätere da sind oder shipped (zuletzt übertragene
// Datei) sie belegt; last die letzte davor.
func drChainHole(start, shipped string, segBytes int64, names []string) (missing, last string) {
	tli, seg, ok := drWALPos(start, segBytes)
	if !ok {
		return "", ""
	}
	have, top := map[uint64]bool{}, uint64(0)
	later := false
	for _, n := range names {
		if t, s, ok := drWALPos(strings.TrimSuffix(n, ".gz"), segBytes); ok && t == tli && s >= seg {
			have[s], top, later = true, max(top, s), true
		}
	}
	if t, s, ok := drWALPos(shipped, segBytes); ok && t == tli && s >= seg {
		top, later = max(top, s), true
	}
	for ; have[seg]; seg++ {
		last = drWALSegName(tli, seg, segBytes)
	}
	if !later || seg > top {
		return "", last
	}
	return drWALSegName(tli, seg, segBytes), last
}

// drGzipTime: Zeit des Inhalts aus dem gzip-Kopf (drShipFile); leer bei
// Dateien älterer Versionen.
func drGzipTime(p string) time.Time {
	f, err := os.Open(p)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	var h [8]byte
	if _, err := io.ReadFull(f, h[:]); err != nil || h[0] != 0x1f || h[1] != 0x8b {
		return time.Time{}
	}
	if n := binary.LittleEndian.Uint32(h[4:]); n > 0 {
		return time.Unix(int64(n), 0).UTC()
	}
	return time.Time{}
}

// ── Anhalten und Weiterlaufen (Aufrufer hält a.dr.switchMu) ────────────────

// drNoteHalt übernimmt den Vermerk des Skripts in den Zustand. Fehlt er (von
// Hand entfernt), endet nur das Anhalten, nicht die Lücke. true = neue Lücke.
func (a *updateAgent) drNoteHalt(now time.Time) (added bool) {
	spool := a.hp(drSpoolDir)
	h, halted, err := drReadHalt(spool)
	if errors.Is(err, os.ErrNotExist) {
		return false // Zwischenspeicher gibt es (noch) nicht
	}
	if err != nil {
		a.drFail("halt", fmt.Errorf("Zustand der Archivierung nicht lesbar: %w", err))
		return false
	}
	newest := drSpoolNewest(spool)
	a.dr.mu.Lock()
	if !a.dr.Config.Enabled {
		a.dr.mu.Unlock()
		return false
	}
	if !halted {
		a.dr.HaltID = ""
		a.dr.mu.Unlock()
		a.drOK("halt")
		return false
	}
	if a.drHaltedLocked() == nil {
		id := h.WAL + "-" + strconv.FormatInt(h.At.Unix(), 10)
		if slices.ContainsFunc(a.dr.Gaps, func(o drGap) bool { return o.ID == id }) {
			id += "-" + strconv.FormatInt(now.UnixNano(), 10) // galt schon als beendet, der Vermerk ist aber da
		}
		a.drNewGapLocked(id, "voll", h.WAL, h.At, newest)
		a.dr.HaltID, added = id, true
	}
	// solange angehalten ist, wird nichts archiviert – auch nicht für ältere Lücken
	for i := range a.dr.Gaps {
		if g := &a.dr.Gaps[i]; g.ClosedAt.IsZero() {
			g.ResumedWAL, g.ResumedAt = "", time.Time{}
		}
	}
	a.dr.mu.Unlock()
	a.drFail("halt", fmt.Errorf("Archivierung angehalten seit %s – Datenträger fast voll (%s frei). Änderungen der Datenbank seitdem fehlen in der Sicherung; sobald das Netzlaufwerk wieder da ist, geht es von selbst weiter",
		h.At.Local().Format("02.01.2006 15:04"), drGB(h.Free)))
	return added
}

// drRelease entfernt den Vermerk; ab dann legt das Skript wieder ab. Aufrufer:
// Zwischenspeicher übertragen und Lücke auf dem Laufwerk vermerkt, oder dieser
// Server archiviert gerade nicht (Standby).
func (a *updateAgent) drRelease(needSpace bool) {
	spool := a.hp(drSpoolDir)
	if _, halted, err := drReadHalt(spool); err != nil || !halted {
		return
	}
	a.dr.mu.Lock()
	noted := a.drHaltedLocked() != nil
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
	a.dr.mu.Lock()
	a.dr.HaltID = ""
	a.dr.mu.Unlock()
	a.drOK("halt")
}

// drConfirm fragt Postgres, ob wirklich archiviert wird, und trägt für offene
// Lücken ein, ab welcher WAL-Datei. Ist die Einstellung nicht unsere (Abbruch
// beim Umschalten, von Hand geändert), beginnt eine Lücke, und der Agent stellt
// sie wieder her.
func (a *updateAgent) drConfirm(ctx context.Context, c drConfig, now time.Time) {
	if _, halted, err := drReadHalt(a.hp(drSpoolDir)); halted || (err != nil && !errors.Is(err, os.ErrNotExist)) {
		return
	}
	if a.drRollingBack() {
		return
	}
	p, err := a.drProbePG(ctx)
	if err != nil {
		// Lücken bleiben offen, nächster Takt
		a.drFailTwice("postgres", fmt.Errorf("Die Datenbank antwortet nicht, ob sie archiviert: %w", err))
		return
	}
	if p.legacy() {
		a.dr.guardAt = time.Time{} // archiviert, nur noch ohne Schutz: der nächste Takt stellt um
	} else if !p.ours() {
		newest := drSpoolNewest(a.hp(drSpoolDir))
		a.dr.mu.Lock()
		for i := range a.dr.Gaps {
			if g := &a.dr.Gaps[i]; g.ClosedAt.IsZero() {
				g.ResumedWAL, g.ResumedAt = "", time.Time{}
			}
		}
		if !drOpenGaps(a.dr.Gaps) {
			a.drNewGapLocked("aus-"+strconv.FormatInt(now.UnixNano(), 10), "aus", "", now, newest)
		}
		a.dr.mu.Unlock()
		if err := a.drRunRefresh(ctx, c); err != nil {
			a.drFail("postgres", fmt.Errorf("Die Datenbank archiviert nicht: %w", err))
			return
		}
		if p, err = a.drProbePG(ctx); err != nil || !p.ours() {
			a.drFail("postgres", errors.New("Die Datenbank archiviert nicht – Ausfallschutz aus- und wieder einschalten"))
			return
		}
	}
	a.drOK("postgres")
	tli, _, ok := drWALPos(p.WAL, 0)
	if !ok {
		return
	}
	a.dr.mu.Lock()
	defer a.dr.mu.Unlock()
	for i := range a.dr.Gaps {
		g := &a.dr.Gaps[i]
		// neue Zeitlinie: die alte Position sagt nichts mehr, neu ansetzen
		if t, _, ok := drWALPos(g.ResumedWAL, 0); g.ClosedAt.IsZero() && (!ok || t != tli) {
			g.ResumedWAL, g.ResumedAt = p.WAL, time.Now().UTC()
		}
	}
}

// ── Sicherungsordner ───────────────────────────────────────────────────────

const drGapGlob = "luecken-*.json"

func drGapPath(target string) string {
	name := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, drHost())
	return filepath.Join(target, "luecken-"+name+".json")
}

var errDRGapsBroken = errors.New("beschädigt")

// drGapFile: Inhalt von luecken-<Server>.json. LastWAL sagt dem Wiederaufbau,
// bis zu welcher Datei das Archiv reichen müsste.
type drGapFile struct {
	Gaps    []drGap `json:"luecken"`
	LastWAL string  `json:"letzte_wal,omitempty"`
}

func drReadGapFile(p string) (v drGapFile, raw []byte, err error) {
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil, nil
	}
	if err != nil {
		return v, nil, err
	}
	defer f.Close()
	raw, err = io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return v, nil, err
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Gaps == nil {
		return drGapFile{}, raw, errDRGapsBroken
	}
	return v, raw, nil
}

func drReadGaps(p string) ([]drGap, error) {
	v, _, err := drReadGapFile(p)
	return v.Gaps, err
}

// drWriteGaps schreibt die eigene Datei: vollständig, dauerhaft, dann umbenannt.
func drWriteGaps(p string, gaps []drGap, lastWAL string) error {
	b, err := json.MarshalIndent(drGapFile{Gaps: append([]drGap{}, gaps...), LastWAL: lastWAL}, "", "  ")
	if err != nil {
		return err
	}
	return drWriteDurable(p, b, 0o640)
}

func drWriteDurable(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return drRename(tmp, p)
}

func drSameGaps(a, b []drGap) bool {
	x, _ := json.Marshal(append([]drGap{}, a...)) // als JSON: Zeiten tragen im Speicher mehr als in der Datei
	y, _ := json.Marshal(append([]drGap{}, b...))
	return string(x) == string(y)
}

// drMergeGaps führt eigene und fremde Lücken zusammen. Beim eigenen Stand
// gewinnt der eigene; ob eine Lücke geschlossen ist, prüft drCloseGaps immer neu.
func drMergeGaps(own, other []drGap) []drGap {
	out := slices.Clone(own)
	for _, o := range other {
		i := slices.IndexFunc(out, o.same)
		if i < 0 {
			if o.ClosedBase == "" {
				o.ResumedWAL, o.ResumedAt = "", time.Time{} // seit wann archiviert wird, stellt drConfirm hier selbst fest
			}
			out = append(out, o)
			continue
		}
		if g := &out[i]; g.ClosedBase == "" && o.ClosedBase != "" {
			g.ResumedWAL, g.ResumedAt, g.ClosedBase, g.ClosedAt = o.ResumedWAL, o.ResumedAt, o.ClosedBase, o.ClosedAt
		}
	}
	slices.SortStableFunc(out, func(a, b drGap) int { return a.HaltedAt.Compare(b.HaltedAt) })
	return out
}

// drCloses: Diese Grundsicherung beginnt nachweislich, nachdem wieder archiviert
// wurde. tli: aktuelle Zeitlinie der Datenbank (0 = unbekannt: schließt nichts).
func drCloses(g drGap, b drBaseInfo, tli uint32) bool {
	gt, gs, ok1 := drWALPos(g.ResumedWAL, b.WALSegBytes)
	bt, bs, ok2 := drWALPos(b.StartWAL, b.WALSegBytes)
	return ok1 && ok2 && tli > 0 && gt == tli && bt == tli && bs >= gs
}

// drCloseGaps prüft jede Lücke gegen die vorhandenen Grundsicherungen. Eine
// offene fällt nie weg. Eine geschlossene ist Geschichte, sobald keine
// Grundsicherung mehr vor ihrem Ende liegt – auch wenn die Aufbewahrung ihre
// schließende Grundsicherung im selben Lauf mit entfernt hat.
func drCloseGaps(gaps []drGap, bases []drBaseInfo, tli uint32) []drGap {
	past := func(g drGap) bool {
		return g.ClosedBase != "" && len(bases) > 0 &&
			!slices.ContainsFunc(bases, func(b drBaseInfo) bool { return b.Created.Before(g.ClosedAt) })
	}
	var out []drGap
	for _, g := range gaps {
		i := slices.IndexFunc(bases, func(b drBaseInfo) bool { return b.Name == g.ClosedBase })
		discarded := false // Grundsicherung einer verworfenen Zeitlinie (Zurücksetzen im Verbund)
		if i >= 0 && tli > 0 {
			t, _, ok := drWALPos(bases[i].StartWAL, bases[i].WALSegBytes)
			discarded = ok && t > tli
		}
		if !discarded && past(g) {
			continue
		}
		if i < 0 || discarded {
			g.ClosedBase, g.ClosedAt = "", time.Time{}
			for _, b := range bases { // neueste zuerst: die älteste passende bleibt stehen
				if drCloses(g, b, tli) {
					g.ClosedBase, g.ClosedAt = b.Name, b.Created
				}
			}
			if past(g) {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}

// drGapStale: So lange unverändert, gehört eine fremde Lückendatei zu keinem Server mehr.
const drGapStale = 24 * time.Hour

// drSyncGaps gleicht die Lücken mit dem Sicherungsordner ab (Laufwerk
// erreichbar, Aufrufer hält switchMu nicht). Reihenfolge: vermerken, dann
// freigeben, dann Postgres fragen, dann schließen. release: Zwischenspeicher ist
// übertragen. Scheitert ein Schritt, bleibt alles offen und angehalten.
//
// Während der Zugriffe aufs Laufwerk kann jemand aus- oder einschalten. Deshalb
// ändert jeder Schritt den aktuellen Zustand, nie eine vorher gezogene Kopie, und
// nur, solange die Einstellung noch die dieses Takts ist (drIfSame).
func (a *updateAgent) drSyncGaps(ctx context.Context, target string, t drTickState, release bool, now time.Time) {
	apply := func(fn func()) bool { // fn ändert a.dr
		return a.drIfSame(t.cfg, func() {
			a.dr.mu.Lock()
			defer a.dr.mu.Unlock()
			fn()
		})
	}
	fail := func(what string, err error) {
		a.drIfSame(t.cfg, func() { a.drFail("gaps", fmt.Errorf("Lücken der Aufzeichnung: %s: %w", what, err)) })
	}
	active, own := t.active && t.cfg.Enabled, drGapPath(target)

	paths, _ := filepath.Glob(filepath.Join(target, drGapGlob))
	var found []drGap
	lastWAL := ""
	type taken struct {
		to  string
		raw []byte
	}
	take := map[string]taken{} // nach dem Veröffentlichen umbenennen
	for _, p := range paths {
		v, raw, err := drReadGapFile(p)
		if errors.Is(err, errDRGapsBroken) {
			// aufheben, nicht überschreiben; was darin stand, gilt als offene Lücke
			id := fmt.Sprintf("unlesbar-%x", sha256.Sum256(raw))[:25]
			aside := p + "." + id
			if err := drWriteDurable(aside, raw, 0o640); err != nil {
				fail(filepath.Base(p)+" ist beschädigt", err)
				return
			}
			log.Printf("ausfallschutz: %s ist beschädigt, aufgehoben als %s – neue Grundsicherung folgt", filepath.Base(p), filepath.Base(aside))
			g := drGap{ID: id, Host: drHost(), Reason: "loch", HaltedAt: now.UTC()}
			if !apply(func() { a.dr.Gaps = append(slices.DeleteFunc(a.dr.Gaps, g.same), g) }) {
				return
			}
			if p != own {
				take[p] = taken{aside, raw}
			}
			continue
		}
		if err != nil {
			fail(filepath.Base(p)+" nicht lesbar", err)
			return
		}
		found = drMergeGaps(found, v.Gaps)
		// Nachweis, wie weit das Archiv reichen müsste, auch nach Verlust von state.json. Eine höhere
		// Zeitlinie ist verworfen (drQuarantineDrive).
		if tl, _, ok := drWALPos(v.LastWAL, 0); ok && (t.tli == 0 || tl <= t.tli) {
			lastWAL = max(lastWAL, v.LastWAL)
		}
		if fi, err := os.Stat(p); p != own && err == nil && now.Sub(fi.ModTime()) > drGapStale {
			take[p] = taken{p + ".uebernommen", raw}
		}
	}
	closedBefore := false
	if !apply(func() {
		a.dr.Gaps = drMergeGaps(a.dr.Gaps, found)
		a.dr.LastWALFile = max(a.dr.LastWALFile, lastWAL)
		closedBefore = slices.ContainsFunc(a.dr.Gaps, func(g drGap) bool { return g.ClosedBase != "" })
	}) {
		return
	}

	bases, err := drReadBases(filepath.Join(target, "base"))
	if err != nil {
		fail("Grundsicherungen nicht lesbar", err)
		return
	}
	if len(bases) == 0 && closedBefore {
		if _, err := os.Stat(filepath.Join(target, "base")); err != nil {
			// Ordner kurz nicht da: nichts daraus schließen
			a.drIfSame(t.cfg, func() {
				a.drFailTwice("gaps", fmt.Errorf("Lücken der Aufzeichnung: Grundsicherungen nicht lesbar: %w", err))
			})
			return
		}
	}
	publish := func() bool {
		var want drGapFile
		if !apply(func() { want = drGapFile{Gaps: slices.Clone(a.dr.Gaps), LastWAL: a.dr.LastWALFile} }) {
			return false
		}
		old, _, err := drReadGapFile(own)
		if err == nil && old.LastWAL == want.LastWAL && drSameGaps(old.Gaps, want.Gaps) {
			return true
		}
		if err == nil || errors.Is(err, errDRGapsBroken) { // beschädigt: oben schon aufgehoben
			err = drWriteGaps(own, want.Gaps, want.LastWAL)
		}
		if err != nil {
			fail("nicht im Sicherungsordner vermerkt", err)
		}
		return err == nil
	}
	if !publish() {
		return
	}
	for p, to := range take {
		if err := drTakeGapFile(p, to.to, to.raw); err != nil {
			fail(filepath.Base(p)+" nicht übernommen", err)
			return
		}
	}
	if active && !a.drResume(ctx, t.cfg, release, now) {
		return
	}
	if active {
		if err := a.drCheckChain(target, t.tli, bases, now, apply); err != nil {
			fail("Archiv nicht lesbar", err)
			return
		}
	}
	if !apply(func() {
		a.dr.Gaps = drCloseGaps(a.dr.Gaps, bases, t.tli)
		if !active || a.dr.Running == "base" {
			return
		}
		for _, g := range a.dr.Gaps {
			if g.ClosedAt.IsZero() && g.ResumedWAL != "" {
				a.dr.BaseNeeded = true
				if a.dr.BaseTry.Before(g.ResumedAt) {
					a.dr.BaseTry = time.Time{} // sofort; nach einem Fehlversuch stündlich
				}
			}
		}
	}) {
		return
	}
	if publish() {
		a.drIfSame(t.cfg, func() { a.drOK("gaps") })
	}
}

// drTakeGapFile benennt eine übernommene Lückendatei um – nur in der Fassung, die
// gelesen wurde. Schrieb ihr Besitzer inzwischen eine neuere, bleibt oder kommt sie
// zurück, und der nächste Takt liest sie.
func drTakeGapFile(p, to string, raw []byte) error {
	if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, raw) {
		return nil
	}
	if err := drRename(p, to); err != nil {
		return err
	}
	b, err := os.ReadFile(to)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, raw) {
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return drRename(to, p)
		}
	}
	return nil
}

// drResume: Vermerk aufheben und Postgres fragen – nur auf diesem Server, unter
// switchMu. false = inzwischen umgestellt, der nächste Takt sieht den neuen Stand.
func (a *updateAgent) drResume(ctx context.Context, c drConfig, release bool, now time.Time) bool {
	a.dr.switchMu.Lock()
	defer a.dr.switchMu.Unlock()
	if !a.drSameConfig(c) {
		return false
	}
	if release {
		a.drRelease(true)
	}
	a.drConfirm(ctx, c, now)
	return true
}

// drCheckChain: Von der neuesten Grundsicherung an muss jede WAL-Datei im
// Archiv oder noch im Zwischenspeicher liegen, bis zur zuletzt übertragenen.
// Fehlt eine und ist keine Lücke bekannt (Absturz, verlorener Zustand, Eingriff
// von Hand), beginnt hier eine. apply ändert den Zustand (drSyncGaps).
func (a *updateAgent) drCheckChain(target string, tli uint32, bases []drBaseInfo, now time.Time, apply func(func()) bool) error {
	a.dr.mu.Lock()
	open, shipped := drOpenGaps(a.dr.Gaps), a.dr.LastWALFile
	a.dr.mu.Unlock()
	if open || len(bases) == 0 || tli == 0 {
		return nil
	}
	if t, _, ok := drWALPos(bases[0].StartWAL, bases[0].WALSegBytes); !ok || t != tli {
		// Zeitlinie gewechselt: Erst eine neue Grundsicherung lässt sich wieder prüfen.
		// Im Verbund steht sie schon an (drCheckActive), am Einzelserver hier.
		apply(func() {
			if a.dr.Running != "base" && !a.dr.LastBase.After(bases[0].Created) {
				a.dr.BaseNeeded = true
			}
		})
		return nil
	}
	// erst der Zwischenspeicher: was danach aufs Laufwerk geht, zählt so sicher mit
	var names []string
	files, _ := drSpoolFiles(a.hp(drSpoolDir))
	for _, fi := range files {
		names = append(names, fi.Name())
	}
	entries, err := os.ReadDir(filepath.Join(target, "wal"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	missing, last := drChainHole(bases[0].StartWAL, shipped, bases[0].WALSegBytes, names)
	if missing == "" {
		return nil
	}
	g := drGap{ID: "loch-" + missing, Host: drHost(), FirstWAL: missing, Reason: "loch", HaltedAt: now.UTC()}
	if last != "" {
		g.SavedUntil = drGzipTime(filepath.Join(target, "wal", last+".gz"))
	}
	if apply(func() { a.dr.Gaps = append(slices.DeleteFunc(a.dr.Gaps, g.same), g) }) { // ResumedWAL trägt der nächste Takt ein
		log.Printf("ausfallschutz: WAL %s fehlt im Archiv – neue Grundsicherung folgt", missing)
	}
	return nil
}

// drSwitch vermerkt vor dem Aus- oder Einschalten die Lücke und die Absicht:
// Beim Einschalten gilt „an“ schon vorher, beim Ausschalten bis zuletzt. Bricht
// das Umschalten ab, stellt der nächste Takt Postgres auf „an“ (drConfirm) –
// nie archiviert niemand unbemerkt oder jemand ohne Aufsicht.
func (a *updateAgent) drSwitch(old, c drConfig, now time.Time) error {
	newest := drSpoolNewest(a.hp(drSpoolDir))
	a.dr.mu.Lock()
	gaps := slices.Clone(a.dr.Gaps)
	if old.Enabled != c.Enabled && !drOpenGaps(a.dr.Gaps) && (!a.dr.LastBase.IsZero() || !a.dr.LastWALShip.IsZero()) {
		at := now
		if c.Enabled && !a.dr.LastWALShip.IsZero() {
			at = a.dr.LastWALShip // von einer älteren Version ausgeschaltet: seit der letzten Übertragung offen
		}
		a.drNewGapLocked("aus-"+strconv.FormatInt(now.UnixNano(), 10), "aus", "", at, newest)
	}
	for i := range a.dr.Gaps {
		if g := &a.dr.Gaps[i]; old.Enabled != c.Enabled && g.ClosedAt.IsZero() {
			g.ResumedWAL, g.ResumedAt = "", time.Time{}
		}
	}
	if c.Enabled {
		a.dr.Config = c
	}
	a.dr.mu.Unlock()
	if err := a.drSave(); err != nil {
		a.dr.mu.Lock()
		a.dr.Gaps, a.dr.Config = gaps, old
		a.dr.mu.Unlock()
		return fmt.Errorf("Zustand nicht gespeichert: %w", err)
	}
	return nil
}
