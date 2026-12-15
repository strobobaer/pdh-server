package web

import (
	"net/http"
	"strings"
	"testing"
)

// Kalender verschieben (Fehler 42883): Ticket, Störung und Wartung haben eine Fälligkeit mit
// Uhrzeit (timestamptz); der Tag wird verschoben, die Uhrzeit bleibt.
func TestCalendarMoveKeepsTime(t *testing.T) {
	g := newGuardFx(t)
	g.h.hasPermHook = func(*http.Request, string) bool { return true }
	for _, c := range []struct{ kind, key, table string }{
		{"ticket", "ticket", "tickets"}, {"fault", "fault", "faults"}, {"maintenance", "maintenance_task", "maintenance_tasks"},
	} {
		id := g.done[c.key]
		g.must2(g.pool.Exec(g.ctx, `UPDATE `+c.table+` SET due_date = '2026-12-01 14:30:00+00'::timestamptz WHERE id = $1::uuid`, id))
		for _, to := range []string{"2026-12-10", "2026-11-20"} {
			w := g.call(g.h.CalendarMoveWeb, "POST", "/calendar/move", nil, nil, `{"kind":"`+c.kind+`","id":"`+id+`","to_date":"`+to+`"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("Kalender %s nach %s: %d %s", c.kind, to, w.Code, w.Body.String())
			}
			var day, tm string
			g.must(g.pool.QueryRow(g.ctx, `SELECT to_char(due_date AT TIME ZONE 'UTC', 'YYYY-MM-DD'), to_char(due_date AT TIME ZONE 'UTC', 'HH24:MI') FROM `+c.table+` WHERE id = $1::uuid`, id).Scan(&day, &tm))
			if !strings.HasPrefix(day, to) || tm != "14:30" {
				t.Errorf("%s: Fälligkeit %s %s, erwartet %s 14:30", c.kind, day, tm, to)
			}
		}
	}
}
