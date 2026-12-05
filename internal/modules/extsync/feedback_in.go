package extsync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"pdh/internal/core/archive"
)

// Rückmeldung ins Fremdsystem (0.82.109), hereinkommende Seite: Was das PDH zurückgemeldet
// hat oder noch zurückmelden will, kommt nicht als Änderung zurück.
//
//   - Wartet das Beenden oder Wiederöffnen einer Person noch, gilt der Stand des PDH: Status
//     und „Beendet am“ der Fremdzeile werden weder übernommen noch als gesehen vermerkt, das
//     Übrige der Zeile schon (holdClose). Ist die Rückmeldung erledigt, vergleicht der
//     nächste Lauf neu (LinkErrFeedbackWaiting, RetryLinks).
//   - Nach dem Schreiben gelten die Werte der Fremdzeile als gesehen (agreedValues): Sie sind
//     keine Änderung, und öffnet dort danach jemand wieder, ist das eine.
//   - Öffnet das Fremdsystem wieder, gilt das auch für einen Abschluss, der sich im PDH
//     seitdem geändert hat (foreignReopens). Danach ist der Stand der Rückmeldung leer
//     (InboundUpdate.Reopened) – erneutes Beenden geht wieder hinaus.

// closeFields: Felder, die sagen, ob ein Vorgang beendet ist.
var closeFields = []string{"status", "closed_at"}

// closeFeedback: Ist „Beenden zurückmelden“ am Profil eingeschaltet? Nur dann gilt ein
// gemerkter Stand der Rückmeldung (CloseState) – ein veralteter öffnet sonst einen
// Vorgang, obwohl das Zurückmelden längst aus ist.
func (r *inboundRun) closeFeedback() bool {
	fb := r.p.Feedback
	return fb != nil && fb.Close
}

// holdClose nimmt closeFields aus der Entscheidung, solange die Rückmeldung einer Person
// wartet, und merkt sie in dec.Held. Gefragt wird nur, wenn die Entscheidung sie berührt –
// dann frisch: Die Person kann den Vorgang beendet haben, nachdem die Seite gelesen war.
// Sind sich beide Seiten schon einig, gibt es nichts zurückzuhalten.
func (r *inboundRun) holdClose(ctx context.Context, dec *Decision, link *Link, pdhNow map[string]string) error {
	if !r.closeFeedback() || link.RefID == nil {
		return nil
	}
	touched := map[string]bool{}
	for _, k := range closeFields {
		v, apply := dec.Apply[k]
		_, keep := dec.KeepPDH[k]
		if keep || apply && v != strings.TrimSpace(pdhNow[k]) {
			touched[k] = true
		}
	}
	if len(touched) == 0 {
		return nil
	}
	waits, err := r.personWaits(ctx, link)
	if err != nil || !waits {
		return err
	}
	for k := range touched {
		delete(dec.Apply, k)
		delete(dec.KeepPDH, k)
		delete(dec.ForeignLost, k)
	}
	dec.Held = touched
	return nil
}

// personWaits: Wartet das Beenden oder Wiederöffnen einer Person auf den Weg ins
// Fremdsystem? Nicht gemeint sind Einträge zu Vorgängen, die der Abgleich selbst beendet
// hat (bei „Schreiben erlaubt“ aus warten auch sie), und archivierte Vorgänge – dort
// übernimmt der Lauf ohnehin nichts und vermerkt es.
func (r *inboundRun) personWaits(ctx context.Context, link *Link) (bool, error) {
	st := r.in.Store
	open, err := st.HasOpenFeedback(ctx, []string{link.ID})
	if err != nil || !open[link.ID] {
		return false, err
	}
	if r.retro != nil && r.retro.guard != nil && r.retro.guard.archived {
		return false, nil // für diese Zeile nur aus dem Archiv gehoben
	}
	if kind, ok := archive.KindOf(r.curTarget); ok {
		archived, err := archive.Archived(ctx, connOf(ctx, st.db), kind, *link.RefID)
		if err != nil || archived {
			return false, err
		}
	}
	rec, err := st.FeedbackRecord(ctx, r.curTarget, *link.RefID, r.in.SystemUser)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if rec.Closed {
		return !rec.System, nil
	}
	return st.reopenWaits(ctx, link.ID)
}

// reopenWaits: Wartet ein Wiederöffnen? Der Abgleich selbst stellt nie eines ein.
func (s *Store) reopenWaits(ctx context.Context, linkID string) (waits bool, err error) {
	err = connOf(ctx, s.db).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sync_outbox
		WHERE link_id = $1::uuid AND kind = $2 AND done_at IS NULL)`, linkID, KindReopen).Scan(&waits)
	if err != nil {
		return false, fmt.Errorf("abgleich: offenes Wiederöffnen lesen: %w", err)
	}
	return waits, nil
}

// foreignReopens: Wir haben das Beenden zurückgemeldet, und dort steht es jetzt wieder als
// offen. Das gilt auch, wenn sich der Abschluss im PDH seitdem noch geändert hat (erneut
// beendet, Ende berichtigt, gelöst → geschlossen) – erledigt ist er ja weiter. Ohne das
// hielte Decide den geänderten Wert für neuere Arbeit im PDH. seen: was zuletzt dort stand.
func foreignReopens(dec Decision, seen map[string]string, link *Link) {
	st := link.CloseState
	if st == nil || st.Phase != closeWritten {
		return
	}
	for _, k := range closeFields {
		now, lost := dec.ForeignLost[k]
		if !lost || !saysClosed(k, seen[k]) || saysClosed(k, now) || !saysClosed(k, dec.KeepPDH[k]) || k == "closed_at" && !st.EndOwn {
			continue
		}
		delete(dec.KeepPDH, k)
		delete(dec.ForeignLost, k)
		dec.Apply[k] = now
	}
}

// saysClosed: Heißt der Wert dieses Feldes (closeFields) „beendet“?
func saysClosed(field, v string) bool {
	v = strings.TrimSpace(v)
	if field == "closed_at" {
		return v != ""
	}
	return isFinalStatus(normalizeStatus(v))
}

// heldSeen: gesehene Werte, in denen für zurückgehaltene Felder der bisherige Stand bleibt.
func heldSeen(seen, before map[string]string, held map[string]bool) map[string]string {
	if len(held) == 0 {
		return seen
	}
	out := maps.Clone(seen)
	for k := range held {
		if v, ok := before[k]; ok {
			out[k] = v
		} else {
			delete(out, k)
		}
	}
	return out
}

// isOpen: Sagen Status bzw. Ende eines Vorgangs dieser Art, dass er offen ist?
func isOpen(kind string, values map[string]string) bool {
	if isTimeKind(kind) {
		return !saysClosed("closed_at", values["closed_at"])
	}
	return !saysClosed("status", values["status"])
}

// agreedValues teilt auf, was nach der Rückmeldung gilt: seen sind die Werte der Fremdzeile
// vals, written die Ausgangswerte dazu – der Wert des PDH, wo er davon abweicht („closed“
// zu „resolved“, ein Ende mit Uhrzeit zu einer Datumsspalte). So ist die Zeile keine
// Änderung, und eine spätere dort gilt, solange im PDH niemand weitergearbeitet hat.
func agreedValues(vals, pdhNow map[string]string) (seen, written map[string]string) {
	seen, written = maps.Clone(vals), maps.Clone(vals)
	for k := range vals {
		if p := strings.TrimSpace(pdhNow[k]); p != "" {
			written[k] = p
		}
	}
	return seen, written
}

type ownEndKey struct{}

// withOwnEnd: Das Ende des Vorgangs hat die Rückmeldung ins Fremdsystem geschrieben, dort
// ist es jetzt geleert. Es zählt dann wie eines, das aus dem Abgleich kam
// (syncedClosedAt): Der Vorgang wird wieder geöffnet.
func withOwnEnd(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownEndKey{}, true)
}

func isOwnEnd(ctx context.Context) bool { return ctx.Value(ownEndKey{}) != nil }

// ownEndCleared: Leert die Entscheidung ein Ende, das die Rückmeldung geschrieben hat?
func ownEndCleared(dec Decision, link *Link) bool {
	v, ok := dec.Apply["closed_at"]
	return ok && strings.TrimSpace(v) == "" && link.CloseState != nil && link.CloseState.Phase == closeWritten && link.CloseState.EndOwn
}
