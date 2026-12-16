package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Kommentare für Aufgaben und Wartung (Plan 2026-12-08-vorgang-lesebereich, Aufgabe 1).
func TestCommentModulesTaskAndMaintenance(t *testing.T) {
	e := newActEnv(t)
	owner := e.user("Olga", "Owner")
	other := e.user("Otto", "Other")
	editor := e.user("Edda", "Editor")
	for _, c := range []struct{ module, table, fk, perm string }{
		{"task", "task_comments", "task_id", "tasks.edit"},
		{"maintenance_task", "maintenance_task_comments", "task_id", "maintenance.edit"},
	} {
		rec := e.actRecord(c.module, owner, "", "")
		target := "/records/comments/" + c.module + "/" + rec
		count := func() int {
			var n int
			if err := e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM `+c.table+` WHERE `+c.fk+` = $1::uuid`, rec).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		// ohne Recht und nicht beteiligt: 403, nichts gespeichert
		e.grant(other, strings.Replace(c.perm, ".edit", ".view", 1), "")
		w := e.commDo(other, "POST", target, url.Values{"text": {"Nein"}})
		if w.Code != http.StatusForbidden || count() != 0 {
			t.Fatalf("%s: ohne Recht %d, Einträge %d (%s)", c.module, w.Code, count(), w.Body.String())
		}
		// mit Recht: 200 und gespeichert, GET zeigt es
		e.grant(editor, c.perm, "")
		w = e.commDo(editor, "POST", target, url.Values{"text": {"Ja"}})
		if w.Code != http.StatusOK || count() != 1 {
			t.Fatalf("%s: mit Recht %d, Einträge %d (%s)", c.module, w.Code, count(), w.Body.String())
		}
		g := e.commDo(editor, "GET", target, nil)
		if g.Code != http.StatusOK || strings.Join(commTexts(g.Body.String()), "|") != "Ja" {
			t.Errorf("%s: GET %d %s", c.module, g.Code, g.Body.String())
		}
		// Beteiligte (Ersteller) dürfen auch ohne Recht
		if w = e.commDo(owner, "POST", target, url.Values{"text": {"Ich"}}); w.Code != http.StatusOK || count() != 2 {
			t.Errorf("%s: Ersteller %d, Einträge %d", c.module, w.Code, count())
		}
		// archiviert: 423
		table, closed := "tasks", "closed" // archiviert wird nur Erledigtes
		if c.module == "maintenance_task" {
			table, closed = "maintenance_tasks", "done"
		}
		e.exec(`UPDATE `+table+` SET status = $2, archived_at = NOW() WHERE id = $1::uuid`, rec, closed)
		if w = e.commDo(editor, "POST", target, url.Values{"text": {"Spät"}}); w.Code != http.StatusLocked || count() != 2 {
			t.Errorf("%s: archiviert %d, Einträge %d", c.module, w.Code, count())
		}
	}
}