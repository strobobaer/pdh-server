//go:build integration

// Hinweise und Erinnerungen nur an Projektmitglieder (Projektmodus B1, Aufgabe 11).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionNotify
package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestConstructionNotify(t *testing.T) {
	e := newB5Env(t)
	x := e.user("cn-x", "viewer", false)    // kein Mitglied
	m := e.user("cn-m", "viewer", false)    // Mitglied
	lead := e.user("cn-l", "viewer", false) // Projektleitung
	cr := e.user("cn-c", "viewer", false)   // meldet die Vorgänge, kein Mitglied
	e.member(m)
	e.exec(`UPDATE projects SET responsible_to = $1::uuid WHERE id = $2::uuid`, lead, e.project)
	e.build()
	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	ctx := context.Background()

	got := func(uid, mark string) int {
		t.Helper()
		var n int
		e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
			WHERE c.user_id = $1::uuid AND m.body LIKE '%'||$2||'%'`, uid, mark).Scan(&n))
		return n
	}
	fault := func(mark string, resp, assigned string) string {
		t.Helper()
		id := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, responsible_to, assigned_to)
			VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, NULLIF($4,'')::uuid, NULLIF($5,'')::uuid) RETURNING id::text`,
			mark, e.presse, cr, resp, assigned)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_id = $1::uuid`, id)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM push_alerts WHERE ref_id = $1::uuid`, id)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, id)
		})
		return id
	}

	// neue Störung: zugewiesen an X (Nichtmitglied) und M (Mitglied) – Hinweis nur an M
	mark := "CNA" + e.sfx
	h.notifyRecordCreated(ctx, "fault", fault(mark, x, m))
	if got(m, mark) != 1 || got(x, mark) != 0 {
		t.Errorf("Störung an X und M: M %d, X %d Nachrichten (erwartet 1 und 0)", got(m, mark), got(x, mark))
	}
	// nur an X zugewiesen – der Hinweis geht an die Projektleitung
	mark = "CNB" + e.sfx
	h.notifyRecordCreated(ctx, "fault", fault(mark, "", x))
	if got(lead, mark) != 1 || got(x, mark) != 0 {
		t.Errorf("Störung nur an X: Leitung %d, X %d (erwartet 1 und 0)", got(lead, mark), got(x, mark))
	}

	// Anlage außerhalb eines Baus: unverändert
	other := e.infra("CN Frei ", "", "")
	if r := h.constructionRecipients(ctx, "infrastructure", other, []string{x, m}); len(r) != 2 {
		t.Errorf("Anlage ohne Bau: %v", r)
	}
	if r := h.constructionRecipients(ctx, "infrastructure", e.presse, []string{x}); len(r) != 1 || r[0] != lead {
		t.Errorf("nur Nichtmitglied: %v (erwartet die Leitung)", r)
	}
	if r := h.constructionRecipients(ctx, "infrastructure", e.presse, nil); len(r) != 0 {
		t.Errorf("niemand vorgesehen: %v", r)
	}

	// Wartungsauftrag mit Zuweisung an X: kein Hinweis an X, Hinweis an die Leitung
	mt := e.id(`INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, created_by, assigned_to)
		VALUES ('CN Wartung', 'inspection', $1::uuid, 'low', 'open', CURRENT_DATE + 7, $2::uuid, $3::uuid) RETURNING id::text`, e.presse, cr, x)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
	})
	if r := h.planTaskRecipients(ctx, mt, ""); len(r) != 1 || r[0] != lead {
		t.Errorf("Wartungsauftrag: %v (erwartet die Leitung)", r)
	}

	// fällige Prüfpflicht mit X verantwortlich: Erinnerung an die Projektleitung
	omark := "CNP" + e.sfx
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due, remind_days, responsible_to)
		VALUES ($1::uuid, 'inspection', $2, '', CURRENT_DATE, 30, $3::uuid) RETURNING id::text`, e.presse, omark, x)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
	})
	_, err := h.runObligationReminders(ctx)
	e.must(err)
	if got(lead, omark) != 1 || got(x, omark) != 0 {
		t.Errorf("Erinnerung: Leitung %d, X %d (erwartet 1 und 0)", got(lead, omark), got(x, omark))
	}

	// Push: Empfängergruppe mit X und M – nur M
	grp := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "CN"+e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_group_members WHERE group_id = $1::uuid`, grp)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, grp)
	})
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid), ($1::uuid, $3::uuid)`, grp, x, m)
	pf := fault("CNPush"+e.sfx, "", "")
	e.exec(`UPDATE faults SET created_at = NOW() - interval '1 minute' WHERE id = $1::uuid`, pf)
	h.pushNewRecords(ctx, pushSettings{Enabled: true, EnabledAt: time.Now().Add(-time.Hour), GroupsFault: []string{grp}})
	var rec []string
	e.must(e.pool.QueryRow(ctx, `SELECT recipients::text[] FROM push_alerts WHERE ref_type = 'fault' AND ref_id = $1::uuid`, pf).Scan(&rec))
	if len(rec) != 1 || !strings.EqualFold(rec[0], m) {
		t.Errorf("Push-Empfänger: %v (erwartet nur das Mitglied)", rec)
	}
}

// TestConstructionNotifyLoadError: ist der Stand der Anlagen im Bau nicht ladbar, geht weder ein
// Push-Alarm als „keine Empfänger“ verloren noch eine Prüfpflicht-Erinnerung als „erinnert“; beide
// werden beim nächsten Lauf mit lesbarem Stand nachgeholt.
func TestConstructionNotifyLoadError(t *testing.T) {
	e := newB5Env(t)
	m := e.user("cl-m", "viewer", false)
	e.member(m)
	e.build()
	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) {
		return nil, errors.New("Stand nicht ladbar")
	}}
	ctx := context.Background()
	free := e.infra("CL Frei ", "", "") // Anlage ohne Bau

	grp := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "CL"+e.sfx)
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, grp, m)
	pf := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, created_at)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, NOW() - interval '1 minute') RETURNING id::text`, "CLPush"+e.sfx, free, e.creator)
	omark := "CLP" + e.sfx
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due, remind_days, responsible_to)
		VALUES ($1::uuid, 'inspection', $2, '', CURRENT_DATE, 30, $3::uuid) RETURNING id::text`, free, omark, m)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM push_alerts WHERE ref_id = $1::uuid`, pf)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, pf)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, pf)
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_group_members WHERE group_id = $1::uuid`, grp)
		_, _ = e.pool.Exec(bg, `DELETE FROM user_groups WHERE id = $1::uuid`, grp)
	})

	ps := pushSettings{Enabled: true, EnabledAt: time.Now().Add(-time.Hour), GroupsFault: []string{grp}}
	h.pushNewRecords(ctx, ps)
	var n int
	e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM push_alerts WHERE ref_id = $1::uuid`, pf).Scan(&n))
	if n != 0 {
		t.Fatalf("Push-Alarm bei Ladefehler eingetragen (%d) – ginge verloren", n)
	}
	_, err := h.runObligationReminders(ctx)
	e.must(err)
	var marked bool
	e.must(e.pool.QueryRow(ctx, `SELECT reminded_due IS NOT NULL FROM infra_obligations WHERE id = $1::uuid`, ob).Scan(&marked))
	if marked {
		t.Fatal("Prüfpflicht bei Ladefehler als erinnert markiert – ginge verloren")
	}

	// Stand wieder lesbar: beides wird nachgeholt
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	h.pushNewRecords(ctx, ps)
	e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM push_alerts WHERE ref_id = $1::uuid AND cardinality(recipients) = 1`, pf).Scan(&n))
	if n != 1 {
		t.Fatalf("Push-Alarm nach dem Ladefehler nicht nachgeholt (%d)", n)
	}
	_, err = h.runObligationReminders(ctx)
	e.must(err)
	e.must(e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM chat_messages m JOIN chat_members c ON c.conversation_id = m.conversation_id
		WHERE c.user_id = $1::uuid AND m.body LIKE '%'||$2||'%'`, m, omark).Scan(&n))
	if n != 1 {
		t.Fatalf("Erinnerung nach dem Ladefehler nicht nachgeholt (%d)", n)
	}
}

// TestConstructionNotifySight: Empfänger sind genau die, die den Bau sehen dürfen – Mitglieder und
// Nichtmitglieder mit dem Sonderrecht in der Abteilung der Anlage; wer weder noch ist, bekommt nichts.
func TestConstructionNotifySight(t *testing.T) {
	e := newB5Env(t)
	m := e.user("cs-m", "viewer", false)
	xp := e.user("cs-x", "viewer", false) // Nichtmitglied mit Sonderrecht in der Abteilung
	y := e.user("cs-y", "viewer", false)  // Nichtmitglied ohne das Recht
	lead := e.user("cs-l", "viewer", false)
	e.member(m)
	e.exec(`UPDATE projects SET responsible_to = $1::uuid WHERE id = $2::uuid`, lead, e.project)
	e.grant(xp, permConstruction, e.deptA, true)
	e.build()
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	ctx := context.Background()

	r := h.constructionRecipients(ctx, "infrastructure", e.presse, []string{m, xp, y})
	if len(r) != 2 || !((r[0] == m && r[1] == xp) || (r[0] == xp && r[1] == m)) {
		t.Fatalf("Empfänger %v (erwartet Mitglied und Sonderrecht, nicht ohne Recht)", r)
	}
	if r := h.constructionRecipients(ctx, "infrastructure", e.presse, []string{y}); len(r) != 1 || r[0] != lead {
		t.Fatalf("nur ohne Recht: %v (erwartet die Leitung)", r)
	}
	// Recht nur in einer fremden Abteilung zählt nicht
	other := e.dept("CSB")
	z := e.user("cs-z", "viewer", false)
	e.grant(z, permConstruction, other, true)
	e.warm()
	if r := h.constructionRecipients(ctx, "infrastructure", e.presse, []string{z}); len(r) != 1 || r[0] != lead {
		t.Fatalf("Recht in fremder Abteilung: %v (erwartet die Leitung)", r)
	}
}

// TestConstructionNotifyObligationsOnce: Empfänger werden nur für Pflichten ermittelt, die jetzt
// erinnert werden – nicht für schon erinnerte.
func TestConstructionNotifyObligationsOnce(t *testing.T) {
	e := newB5Env(t)
	m := e.user("co-m", "viewer", false)
	h := &Handler{db: e.pool, rbac: e.rb}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	ctx := context.Background()
	_, err := h.runObligationReminders(ctx) // Bestand der Labor-Datenbank erledigen
	e.must(err)
	free := e.infra("CO Frei ", "", "")
	var ids []string
	for i, marked := range []bool{true, true, false} {
		id := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due, remind_days, responsible_to, reminded_due)
			VALUES ($1::uuid, 'inspection', $2, '', CURRENT_DATE, 30, $3::uuid, CASE WHEN $4 THEN CURRENT_DATE END) RETURNING id::text`,
			free, "CO"+e.sfx+string(rune('A'+i)), m, marked)
		ids = append(ids, id)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE id = ANY($1::uuid[])`, ids)
	})
	loads := 0
	clock := time.Now()
	h.construction = &constructionCache{
		load: func(c context.Context) (*constructionSnapshot, error) { loads++; return h.loadConstructionSnapshot(c) },
		now:  func() time.Time { clock = clock.Add(time.Minute); return clock }, // jeder Zugriff lädt neu
	}
	n, err := h.runObligationReminders(ctx)
	e.must(err)
	if n != 1 || loads != 1 {
		t.Fatalf("erinnert %d, Empfänger-Ermittlungen %d (erwartet je 1)", n, loads)
	}
}
