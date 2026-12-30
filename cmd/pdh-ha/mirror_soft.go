package main

// Nachrangige Quellen der Datei-Spiegelung (ha.MirrorSource.Soft): die Dateien des Kennwort-Tresors.
// Sie laufen immer nach allen anderen, mit eigener Frist. Beginnt ein Rollentausch, bricht ihre Übertragung
// sofort ab; im letzten Abgleich haben sie zusammen höchstens mirrorSoftFinal. Ihr Fehler hält nie etwas auf.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pdh/internal/core/vaultnode"
	"pdh/internal/ha"
)

var (
	mirrorSoftFinal = 5 * time.Second  // im letzten Abgleich, alle zusammen
	mirrorSoftFull  = 10 * time.Minute // voller Lauf, je Quelle
	mirrorSoftPaths = time.Minute      // Sofort-Übertragung
)

// softError: Fehler einer nachrangigen Quelle.
type softError struct{ error }

func splitSoft(srcs []ha.MirrorSource) (hard, soft []ha.MirrorSource) {
	for _, m := range srcs {
		if m.Soft {
			soft = append(soft, m)
		} else {
			hard = append(hard, m)
		}
	}
	return hard, soft
}

func (w *mirrorWorker) stopSoft() {
	w.mu.Lock()
	cancel := w.softCancel
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// beginSoft: ok=false, wenn ein letzter Abgleich wartet. Erst eintragen, dann nachsehen: So entgeht ihm keine.
func (w *mirrorWorker) beginSoft(ctx context.Context, max time.Duration) (sctx context.Context, stop func(), ok bool) {
	sctx, cancel := context.WithTimeout(ctx, max)
	w.mu.Lock()
	w.softCancel = cancel
	w.mu.Unlock()
	return sctx, func() {
		cancel()
		w.mu.Lock()
		w.softCancel = nil
		w.mu.Unlock()
	}, w.finalWait.Load() == 0
}

type softRun struct {
	present map[string]bool
	term    uint64
	s       ha.Settings
	final   bool
	covered map[string]bool
	mw      *mirrorWatch
}

func (w *mirrorWorker) runSoft(ctx context.Context, srcs []ha.MirrorSource, r softRun) {
	if ctx.Err() != nil {
		return
	}
	if r.final { // die Frist des letzten Abgleichs darf hier nie ablaufen
		max := mirrorSoftFinal
		if end, ok := ctx.Deadline(); ok {
			max = min(max, time.Until(end)-time.Second)
		}
		if max <= 0 {
			w.d.ev.add(ha.Event{Kind: "warn", Text: "Dateien des Kennwort-Tresors beim Rollentausch nicht mehr abgeglichen: keine Zeit mehr. " + w.softWhere(r.s)})
			return
		}
		fctx, cancel := context.WithTimeout(ctx, max)
		defer cancel()
		ctx = fctx
	}
	for _, m := range srcs {
		if !r.present[m.Label] || !w.vaultReady() {
			continue
		}
		if h := w.uidHold(m.Label); h != "" {
			w.noteSoft(m.Label, uidHoldError(h), false, r.s)
			continue
		}
		if w.refusedEmpty(m) {
			w.noteSoft(m.Label, fmt.Errorf("Quelle %s ist leer – nicht gespiegelt", m.Label), false, r.s)
			continue
		}
		saw := w.hasFilesOf(m)
		var err error
		if r.final && r.covered[m.Label] {
			snap := r.mw.snapshot()[m.Label]
			if len(snap) == 0 {
				continue
			}
			if err = w.sendPaths(ctx, m, r.term, r.s, sortedKeys(snap)); err == nil {
				r.mw.ack(m.Label, snap)
			}
		} else {
			err = w.softFull(ctx, m, r)
			if err == errMirrorBusy {
				return // ein Rollentausch wartet
			}
		}
		if err != nil && r.final {
			w.d.ev.add(ha.Event{Kind: "warn", Text: "Dateien des Kennwort-Tresors beim Rollentausch nicht vollständig abgeglichen: " + strings.TrimRight(err.Error(), ": .") + ". " + w.softWhere(r.s)})
		}
		w.noteSoft(m.Label, err, saw, r.s)
	}
}

// softWhere: wo eine nicht mehr übertragene Datei zu finden ist.
func (w *mirrorWorker) softWhere(s ha.Settings) string {
	return fmt.Sprintf("Fehlt danach ein Anhang, liegt er noch auf dem bisher aktiven Server: unter %s oder nach dem nächsten Abgleich %d Tage lang unter %s",
		vaultnode.DataDir, s.MirrorTrashDays, ha.MirrorTrashDir(vaultnode.DataDir, "JJJJ-MM-TT", vaultnode.DataLabel))
}

func (w *mirrorWorker) softFull(ctx context.Context, m ha.MirrorSource, r softRun) error {
	if !r.final {
		sctx, stop, ok := w.beginSoft(ctx, mirrorSoftFull)
		defer stop()
		if !ok {
			return errMirrorBusy
		}
		ctx = sctx
	}
	t0 := time.Now()
	del, conf := w.mayDelete(m.Label)
	argv := w.argvDel(m, r.term, r.s, del)
	if conf {
		argv = confirmedArgv(argv)
	}
	if _, err := w.d.rsync.Run(ctx, argv, nil, nil); err != nil && !vanishedOnly(err) {
		if !r.final && w.finalWait.Load() > 0 {
			return errMirrorBusy
		}
		return fmt.Errorf("%s: %w", m.Label, err)
	}
	w.mu.Lock()
	w.fullAt[m.Label] = t0
	w.mu.Unlock()
	return nil
}

// noteSoft verbucht das Ergebnis; gespeichert wird mit dem Abschluss des Laufs (finish).
func (w *mirrorWorker) noteSoft(label string, err error, saw bool, s ha.Settings) {
	now := w.d.now()
	w.mu.Lock()
	ls := w.st.PerLabel[label]
	ls.SawFiles = ls.SawFiles || saw
	if err == nil {
		ls.Err, ls.LastOK, ls.Skipped = "", now, false
		delete(w.softFail, label)
	} else {
		ls.Err = err.Error()
	}
	w.st.PerLabel[label] = ls
	late := false
	if _, held := err.(uidHoldError); err != nil && !held { // Abweichende Nummern melden sich selbst
		if w.softFail == nil {
			w.softFail = map[string]time.Time{}
		}
		since, ok := w.softFail[label]
		if !ok {
			w.softFail[label] = now
		}
		late = ok && now.Sub(since) >= mirrorAlarmAfter(s)
	}
	w.mu.Unlock()
	if late {
		w.alarmOnce("soft:"+label, "Dateien des Kennwort-Tresors kommen nicht auf den anderen Server: "+err.Error())
	}
}
