//go:build integration

package web

import (
	"strings"
	"testing"
)

// Schlussprüfung 0.82.139, Runde 3 gegen die Labor-Datenbank.

// Eine Meldung, die an der Archivsperre scheitert, zählt nicht zum gemeinsamen Stundenkontingent; der
// Datenbank-Auslöser lehnt sie ab, auch wenn der Vorgang erst nach der Prüfung archiviert wird.
func TestGuestQuotaCountsOnlySavedAndArchiveRaceIsRefused(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 3)
	h := guestRouter(e)
	t.Cleanup(func() { feedAfterCheck = nil })
	for _, art := range []string{"comment", "action"} {
		id := e.ticket("Gast Wettlauf "+art, "open", "")
		feedAfterCheck = func(x string) {
			if x != id {
				return
			}
			feedAfterCheck = nil
			e.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, id)
		}
		rec := guestPostArt(h, "/global/feed/ticket/"+id, art, "zu spät")
		// Anfragen des Bausteins (HX) bekommen den Baustein mit der Meldung statt eines Fehlercodes
		if !strings.Contains(rec.Body.String(), "wa-feed-err") {
			t.Errorf("%s: angenommen (%d), erwartet abgelehnt (archiviert zwischen Prüfung und Schreiben)", art, rec.Code)
		}
		if n := e.count(`SELECT (SELECT COUNT(*) FROM ticket_comments WHERE ticket_id = $1::uuid) + (SELECT COUNT(*) FROM ticket_actions WHERE ticket_id = $1::uuid)`, id); n != 0 {
			t.Errorf("%s: trotzdem geschrieben (%d)", art, n)
		}
	}
	// beide Fehlversuche haben nichts verbraucht: drei Meldungen passen noch ins Kontingent von 3
	ok := e.ticket("Gast Kontingent", "open", "")
	for i := 1; i <= 4; i++ {
		rec := guestPostArt(h, "/global/feed/ticket/"+ok, "comment", "Meldung")
		refused := strings.Contains(rec.Body.String(), "wa-feed-err")
		if refused != (i == 4) {
			t.Errorf("Meldung %d: abgelehnt=%v, erwartet %v", i, refused, i == 4)
		}
	}
}

// Der Auslöser pdh_guest_parent_guard gilt für alle vier Schreibwege der Dienste, nur für Gäste.
func TestGuestParentGuardTrigger(t *testing.T) {
	e := newWFEnv(t)
	tk := e.ticket("Auslöser Ticket", "open", "")
	fl := guestFault(e, "Auslöser Störung", "detected")
	e.exec(`UPDATE tickets SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, tk)
	e.exec(`UPDATE faults SET status = 'closed', archived_at = now() WHERE id = $1::uuid`, fl)
	for _, q := range []string{
		`INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'x', 'guest_link')`,
		`INSERT INTO ticket_actions (ticket_id, created_by, description, origin) VALUES ($1::uuid, $2::uuid, 'x', 'guest_link')`,
	} {
		if _, err := e.pool.Exec(e.ctx, q, tk, pdhGuestUserID); err == nil || feedGuardErr(err) != errFeedArchivedNow {
			t.Errorf("%s: %v", q, err)
		}
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO fault_actions (fault_id, description, created_by, origin) VALUES ($1::uuid, 'x', $2::uuid, 'guest_link')`, fl, pdhGuestUserID); err == nil || feedGuardErr(err) != errFeedArchivedNow {
		t.Errorf("fault_actions: %v", err)
	}
	// ohne Herkunft Gast: nicht betroffen
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO ticket_actions (ticket_id, created_by, description) VALUES ($1::uuid, $2::uuid, 'x')`, tk, e.other); err != nil {
		t.Errorf("normale Maßnahme: %v", err)
	}
	// nicht archiviert: Gast darf
	open := e.ticket("Auslöser offen", "open", "")
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO ticket_actions (ticket_id, created_by, description, origin) VALUES ($1::uuid, $2::uuid, 'x', 'guest_link')`, open, pdhGuestUserID); err != nil {
		t.Errorf("Gast an offenem Vorgang: %v", err)
	}
}

// Das Gast-Konto ist in der Datenbank geschützt (Auslöser pdh_guest_account_guard): Ändern der Merkmale
// und Löschen scheitern, normale Benutzer nicht, mit der Freigabe der Transaktion geht es.
func TestGuestAccountProtectedInDatabase(t *testing.T) {
	e := newWFEnv(t)
	for _, q := range []string{
		`UPDATE users SET active = true WHERE id = $1::uuid`,
		`UPDATE users SET password_hash = 'x' WHERE id = $1::uuid`,
		`UPDATE users SET role = 'admin' WHERE id = $1::uuid`,
		`UPDATE users SET first_name = 'Anders' WHERE id = $1::uuid`,
		`DELETE FROM users WHERE id = $1::uuid`,
	} {
		_, err := e.pool.Exec(e.ctx, q, pdhGuestUserID)
		if err == nil || !strings.Contains(err.Error(), "Das Gast-Konto ist geschützt") || !strings.Contains(err.Error(), "P0001") {
			t.Errorf("%s: %v", q, err)
		}
	}
	// normale Benutzer: ändern geht
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET first_name = 'Neu' WHERE id = $1::uuid`, e.other); err != nil {
		t.Errorf("normaler Benutzer ändern: %v", err)
	}
	// Freigabe der Transaktion
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck
	if _, err := tx.Exec(e.ctx, `SELECT set_config('pdh.allow_guest_change', 'on', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `UPDATE users SET first_name = 'Gast' WHERE id = $1::uuid`, pdhGuestUserID); err != nil {
		t.Errorf("mit Freigabe: %v", err)
	}
}

// Mengenabfrage der Bau-Sperre liefert dasselbe wie die Einzelabfrage.
func TestRecordsLockedMany(t *testing.T) {
	e := newWFEnv(t)
	a := e.ticket("Sperre A", "open", "")
	b := e.ticket("Sperre B", "open", "")
	c := e.ticket("Sperre ohne Anlage", "open", "")
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, a, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, b, e.infraB)
	cs := constructionSight{Blocked: map[string]bool{e.infraA: true}}
	got := e.h.recordsLockedMany(e.ctx, cs, "ticket", []string{a, b, c})
	if !got[a] || got[b] || got[c] || len(got) != 1 {
		t.Errorf("gesperrt: %v", got)
	}
	// Stand nicht ladbar: jede Anlage gesperrt, ohne Anlage nie
	if all := e.h.recordsLockedMany(e.ctx, constructionSight{Broken: true}, "ticket", []string{a, b, c}); !all[a] || !all[b] || all[c] {
		t.Errorf("Broken: %v", all)
	}
}

// Eine inaktive Tafel gilt auch dann nicht, wenn sie die Standardtafel ist und ausdrücklich gewählt wird.
func TestGuestInactiveDefaultBoardRefused(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	var slug string
	var was bool
	if err := e.pool.QueryRow(e.ctx, `SELECT slug, active FROM leitstaende WHERE is_default`).Scan(&slug, &was); err != nil {
		t.Skipf("keine Standardtafel: %v", err)
	}
	e.exec(`UPDATE leitstaende SET active = false WHERE slug = $1`, slug)
	t.Cleanup(func() { e.exec(`UPDATE leitstaende SET active = $2 WHERE slug = $1`, slug, was) })
	id := e.ticket("Gast inaktive Standardtafel", "open", "")
	h := guestRouter(e)
	if rec := guestGet(h, "/global/feed/ticket/"+id+"?b="+slug); rec.Code != 404 {
		t.Errorf("Lesen: %d", rec.Code)
	}
	if rec := guestPostTo(h, "/global/feed/ticket/"+id+"?b="+slug, nil, "x"); rec.Code != 404 {
		t.Errorf("Schreiben: %d", rec.Code)
	}
}

// Gäste lesen die Historie sichtbarer Vorgänge: Art der Änderung und gekürzter Name, nie Meldungstexte
// oder volle Namen; auch ein Name mit Komma wird nicht ausgegeben.
func TestGuestSeesHistoryShortNames(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	e.warm()
	resetGuestLimits(t, 100, 1000)
	e.exec(`UPDATE users SET first_name = 'Max', last_name = 'Muster, jr' WHERE id = $1::uuid`, e.other)
	id := e.ticket("Gast Historie", "open", e.other)
	e.exec(`INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message, created_by)
		VALUES ('ticket', $1::uuid, 'update', 'status', 'geheimer Wert', 'Geheime Nachricht', $2::uuid)`, id, e.other)
	h := guestRouter(e)
	rec := guestGet(h, "/global/feed/ticket/"+id)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "wa-col-hist") {
		t.Fatalf("keine Historie: %d", rec.Code)
	}
	for _, bad := range []string{"Muster", "geheimer Wert", "Geheime Nachricht"} {
		if strings.Contains(body, bad) {
			t.Errorf("Gast sieht %q", bad)
		}
	}
	if !strings.Contains(body, "Max J.") {
		t.Errorf("gekürzter Name fehlt:\n%s", body)
	}
}

// Zuständige im Kopf: ohne exakten Namenstreffer wird trotzdem gekürzt (Komma im Namen, Liste).
func TestGuestWhoNeverFullName(t *testing.T) {
	e := newWFEnv(t)
	for in, want := range map[string]string{
		"Max Muster":           "Max M.",
		"Anna Beta, Cora Dahl": "Anna B., Cora D.",
		"Unbekannt Fremd":      "Unbekannt F.",
	} {
		if got := e.h.guestWho(e.ctx, in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
	e.exec(`UPDATE users SET first_name = 'Max', last_name = 'Muster, jr' WHERE id = $1::uuid`, e.other)
	if got := e.h.guestWho(e.ctx, "Max Muster, jr"); strings.Contains(got, "Muster") {
		t.Errorf("Name mit Komma voll ausgegeben: %q", got)
	}
}
