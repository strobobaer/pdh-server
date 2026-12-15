//go:build integration

package web

import (
	"context"
	"os"
	"strings"
	"testing"
)

// K3: Fertigstellen meldet Mitwirkenden den Eintrag nur, wenn sie den Vorgang sehen dürfen – bei einer
// Anlage im Bau also nur Mitgliedern; ein Ersatz durch die Projektleitung gibt es nicht (der Text
// „hat dich … eingetragen“ gälte ihr nicht).
func TestConstructionFinal3CompletionShared(t *testing.T) {
	e := newB5Env(t)
	x := e.user("f3nx", "viewer", false) // kein Mitglied
	m := e.user("f3nm", "viewer", false) // Mitglied
	lead := e.user("f3nl", "viewer", false)
	e.member(m)
	e.exec(`UPDATE projects SET responsible_to = $1::uuid WHERE id = $2::uuid`, lead, e.project)
	e.build()
	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	ctx := context.Background()
	mark := "F3N " + e.sfx
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`,
		mark, e.creator, e.presse)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, tk)
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE id = $1::uuid`, tk)
	})
	got := func(uid string) int {
		var n int
		e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
			WHERE c.user_id = $1::uuid AND m.body LIKE '%'||$2||'%'`, uid, mark).Scan(&n))
		return n
	}
	h.completionNotifyShared(ctx, completionKinds["ticket"], tk, []string{x, m}, "⏱ Hinweis "+mark)
	if got(m) != 1 || got(x) != 0 || got(lead) != 0 {
		t.Errorf("Mitwirkende x und m: m %d, x %d, Leitung %d Nachrichten (erwartet 1, 0, 0)", got(m), got(x), got(lead))
	}
	mark = "F3N2 " + e.sfx
	h.completionNotifyShared(ctx, completionKinds["ticket"], tk, []string{x}, "⏱ Hinweis "+mark)
	if got(x) != 0 || got(lead) != 0 {
		t.Errorf("nur x: x %d, Leitung %d Nachrichten (erwartet 0, 0 – kein Ersatz durch die Leitung)", got(x), got(lead))
	}
	// der Aufruf im Fertigstellen-Assistenten läuft über diesen Weg
	b, err := os.ReadFile("completion.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(b), "h.systemNotify(") != 1 || !strings.Contains(string(b), "completionNotifyShared(ctx, k, id, shared") {
		t.Errorf("completion.go meldet Mitwirkenden nicht über completionNotifyShared")
	}
}
