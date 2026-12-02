package extsync

import (
	"context"
	"testing"
	"time"
)

// 0.82.102 „Abschluss ohne Sofort-Archiv“: der Abgleich erledigt Vorgänge, archiviert
// sie aber nie sofort – das macht der Tageslauf, sobald der Abschluss älter als die
// Frist ist. „Beendet am“, Status „erledigt“ (QuickResolve) und das stille Erledigen
// beim rückwirkenden Anwenden setzen nur Status und Abschlusszeit.

func TestClosedAtDoesNotArchive(t *testing.T) {
	for _, target := range []string{RefTicket, RefFault} {
		t.Run(target, func(t *testing.T) {
			f := newClosedFixFor(t, target)
			end := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
			// Verknüpft, offen; dann „Beendet am“ gesetzt.
			f.endRow(1, "Offen", "offen", nil)
			f.mustRun()
			id, _, _, _, _ := f.rec(k(1))
			f.ff.set(1, "Ende", end)
			f.mustRun()
			if c := f.ticketClose(id); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.archived {
				t.Fatalf("Beendet am an verknüpftem Vorgang: %+v (resolved, %v, nicht archiviert)", c, end)
			}
			// Neu angelegt mit „Beendet am“.
			f.endRow(2, "Neu beendet", "offen", end)
			f.mustRun()
			id2, _, _, _, _ := f.rec(k(2))
			if c := f.ticketClose(id2); c.status != "resolved" || !sameInstant(c.resolvedAt, end) || c.archived {
				t.Fatalf("neu mit Beendet am: %+v (resolved, %v, nicht archiviert)", c, end)
			}
			// Status „erledigt“ ohne Ende (QuickResolve des Dienstes).
			f.endRow(3, "Status erledigt", "offen", nil)
			f.mustRun()
			id3, _, _, _, _ := f.rec(k(3))
			f.ff.set(3, "Zustand", "erledigt")
			f.mustRun()
			if c := f.ticketClose(id3); c.status != "resolved" || c.resolvedAt == nil || c.archived {
				t.Fatalf("Status erledigt: %+v (resolved mit Abschlusszeit, nicht archiviert)", c)
			}
			var by int
			must(t, f.sf.pool.QueryRow(context.Background(), `SELECT count(*) FROM `+map[string]string{RefTicket: "tickets", RefFault: "faults"}[target]+`
				WHERE id = ANY($1::uuid[]) AND archived_by IS NOT NULL`, []string{id, id2, id3}).Scan(&by))
			if by != 0 {
				t.Fatalf("%d Vorgänge mit archived_by", by)
			}
		})
	}
}
