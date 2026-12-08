//go:build integration

// Baustein „Meldungen des Vorgangs“ (work_feed.go) gegen die Labor-Datenbank.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestLoadWorkFeed ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func feedSec(d workFeedData, key string) feedSection {
	for _, s := range d.Sections {
		if s.Key == key {
			return s
		}
	}
	return feedSection{}
}

func TestLoadWorkFeedSections(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wffeed", e.deptA)
	e.warm()
	id := e.ticket("Feed A", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid, root_cause = 'A' WHERE id = $1::uuid`, id, e.infraA)
	e.exec(`INSERT INTO ticket_actions (ticket_id, description, created_by, created_at)
		SELECT $1::uuid, 'Massnahme ' || g, $2::uuid, now() - (g || ' minutes')::interval FROM generate_series(1, 25) g`, id, e.other)
	e.exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'K1'), ($1::uuid, $2::uuid, '<script>x</script>')`, id, e.other)

	req := withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/feed", nil), u)
	d, err := e.h.loadWorkFeed(req, workKinds["ticket"], id, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := feedSec(d, "actions")
	if a.Total != 25 || len(a.Entries) != feedStep || a.MoreURL == "" {
		t.Fatalf("Maßnahmen: Total %d, %d Einträge, More %q", a.Total, len(a.Entries), a.MoreURL)
	}
	if a.Entries[0].Text != "Massnahme 1" { // neueste zuerst
		t.Errorf("Reihenfolge: %q", a.Entries[0].Text)
	}
	if c := feedSec(d, "comments"); c.Total != 2 || len(c.Entries) != 2 || c.MoreURL != "" {
		t.Errorf("Kommentare: %+v", c)
	}
	if c := feedSec(d, "cause"); len(c.Entries) != 1 || !strings.Contains(c.Entries[0].Text, "A") {
		t.Errorf("Ursache: %+v", c)
	}
	// mehr laden
	d2, err := e.h.loadWorkFeed(req, workKinds["ticket"], id, map[string]int{"actions": 40})
	if err != nil || len(feedSec(d2, "actions").Entries) != 25 || feedSec(d2, "actions").MoreURL != "" {
		t.Errorf("n=40: %v %+v", err, feedSec(d2, "actions"))
	}
}

func TestLoadWorkFeedHidden(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wffeedh", e.deptA)
	e.warm()
	inB := e.ticket("Feed B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)
	req := withUser(httptest.NewRequest("GET", "/work/ticket/"+inB+"/feed", nil), u)
	if _, err := e.h.loadWorkFeed(req, workKinds["ticket"], inB, nil); !errors.Is(err, errFeedNotFound) {
		t.Fatalf("fremde Abteilung: %v", err)
	}
	if _, err := e.h.loadWorkFeed(req, workKinds["setup"], inB, nil); !errors.Is(err, errFeedNotFound) {
		t.Fatalf("Rüstzeit hat keinen Baustein: %v", err)
	}
}

func TestLoadWorkFeedChatMembersOnly(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wffeedc", e.deptA)
	e.warm()
	id := e.ticket("Feed Chat", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	mk := func(name, body string, member bool) {
		conv := e.id(`INSERT INTO chat_conversations (kind, name) VALUES ('group', $1) RETURNING id::text`, name+e.sfx)
		e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM chat_conversations WHERE id = $1::uuid`, conv) })
		msg := e.id(`INSERT INTO chat_messages (conversation_id, user_id, body) VALUES ($1::uuid, $2::uuid, $3) RETURNING id::text`, conv, e.other, body)
		e.exec(`INSERT INTO chat_message_links (message_id, ref_type, ref_id, title) VALUES ($1::uuid, 'ticket', $2::uuid, 'T')`, msg, id)
		e.exec(`INSERT INTO chat_members (conversation_id, user_id) VALUES ($1::uuid, $2::uuid)`, conv, e.other)
		if member {
			e.exec(`INSERT INTO chat_members (conversation_id, user_id) VALUES ($1::uuid, $2::uuid)`, conv, u.ID)
		}
	}
	mk("FremdChat", "geheim fremd", false)
	mk("EigenChat", "sichtbar eigen", true)
	req := withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/feed", nil), u)
	d, err := e.h.loadWorkFeed(req, workKinds["ticket"], id, nil)
	if err != nil {
		t.Fatal(err)
	}
	var all string
	for _, en := range feedSec(d, "chat").Entries {
		all += en.Text + "|"
	}
	if !strings.Contains(all, "sichtbar eigen") || strings.Contains(all, "geheim") {
		t.Errorf("Chat: %q", all)
	}
}

func TestLoadWorkFeedLinksScoped(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("wffeedl", e.deptA)
	e.warm()
	id := e.ticket("Feed Link", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, e.infraA)
	tOwn := e.id(`INSERT INTO tasks (title, status, created_by, infrastructure_id) VALUES ($1, 'open', $2::uuid, $3::uuid) RETURNING id::text`, "LinkEigen "+e.sfx, e.other, e.infraA)
	tOth := e.id(`INSERT INTO tasks (title, status, created_by, infrastructure_id, linked_ticket_id) VALUES ($1, 'open', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, "LinkFremd "+e.sfx, e.other, e.infraB, id)
	e.exec(`UPDATE tasks SET linked_ticket_id = $2::uuid WHERE id = $1::uuid`, tOwn, id)
	_ = tOth
	req := withUser(httptest.NewRequest("GET", "/work/ticket/"+id+"/feed", nil), u)
	d, err := e.h.loadWorkFeed(req, workKinds["ticket"], id, nil)
	if err != nil {
		t.Fatal(err)
	}
	var all string
	for _, en := range feedSec(d, "links").Entries {
		all += en.Text + "|"
	}
	if !strings.Contains(all, "LinkEigen") || strings.Contains(all, "LinkFremd") {
		t.Errorf("Verknüpfungen: %q", all)
	}
}
