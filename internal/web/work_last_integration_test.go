package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// 0.82.174: Die Vorgangsliste zeigt je Zeile den neuesten Eintrag aus Mitteilung
// oder Maßnahme; aus dem Fremdsystem übernommene sind gekennzeichnet.
func TestWorkListShowsLastEntry(t *testing.T) {
	f := newChipFx(t)
	const system = "00000000-0000-4000-8000-00000000d0d1"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.h.db.Exec(f.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO ticket_actions (ticket_id, created_by, description, created_at) VALUES ($1::uuid, $2::uuid, 'alte Maßnahme', now() - interval '2 hours')`, f.open, f.uid)
	exec(`INSERT INTO ticket_comments (ticket_id, user_id, text, created_at, origin) VALUES ($1::uuid, $2::uuid, E'Meier: Lager\nfehlt', now() - interval '1 hour', 'sync')`, f.open, system)
	exec(`INSERT INTO ticket_actions (ticket_id, created_by, description, origin) VALUES ($1::uuid, $2::uuid, 'Lager getauscht', 'sync')`, f.done, f.uid)
	exec(`INSERT INTO ticket_comments (ticket_id, user_id, text) VALUES ($1::uuid, $2::uuid, 'im Archiv')`, f.archived, f.uid)

	exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, f.uid) // ohne Abteilungsbeschränkung
	user := func(req *http.Request) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: f.uid, Role: "admin", FirstName: "Chris"}))
	}
	last := func(chip string, newFrame bool) map[string]*workLast {
		a := f.h.buildWorkAreaFrame(user(f.req(chip)), workKinds["ticket"], "", newFrame)
		out := map[string]*workLast{}
		for _, c := range a.Items {
			out[c.ID] = c.Last
		}
		for _, g := range a.Groups {
			for _, c := range g.Items {
				out[c.ID] = c.Last
			}
		}
		for _, r := range a.Archive.Rows {
			out[r.ID] = r.Last
		}
		return out
	}
	for _, newFrame := range []bool{false, true} {
		l := last("open", newFrame)[f.open]
		if l == nil || l.Kind != "Mitteilung" || l.Who != "Fremdsystem" || l.Text != "Meier: Lager fehlt" {
			t.Fatalf("offen: %+v", l)
		}
	}
	if l := last("done", false)[f.done]; l == nil || l.Kind != "Maßnahme" || l.Who != "Chris Chip (Fremdsystem)" || l.Text != "Lager getauscht" {
		t.Fatalf("erledigt: %+v", l)
	}
	if l := last("archive", false)[f.archived]; l == nil || l.Who != "Chris Chip" || l.Text != "im Archiv" {
		t.Fatalf("Archiv: %+v", l)
	}
	// Ohne Anmeldung nichts.
	for _, c := range f.area("open", false).Items {
		if c.Last != nil {
			t.Fatalf("Gast sieht %+v", c.Last)
		}
	}
	// Die Zeile steht in der Vorlage.
	req := user(httptest.NewRequest("GET", "/tickets?tab=items&tag="+f.tag, nil))
	a := f.h.buildWorkAreaFrame(req, workKinds["ticket"], "", false)
	var b strings.Builder
	tmpl, err := f.h.tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range a.Items {
		if err := tmpl.ExecuteTemplate(&b, "wa-row", map[string]any{"C": c, "K": a.Kind, "T": false}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{`wa-last"`, "Meier: Lager fehlt", "Mitteilung", "Fremdsystem"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("Zeile ohne %q:\n%s", want, b.String())
		}
	}
}

// Der Verfasser ist überall gekennzeichnet: Lesebereich, Karten, Kurzansicht.
func TestImportedEntriesMarkedEverywhere(t *testing.T) {
	f := newChipFx(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.h.db.Exec(f.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO ticket_comments (ticket_id, user_id, text, origin) VALUES ($1::uuid, $2::uuid, 'Meier: fehlt', 'sync')`, f.open, pdhSystemUserID)
	exec(`INSERT INTO ticket_actions (ticket_id, created_by, description, origin) VALUES ($1::uuid, $2::uuid, 'getauscht', 'sync')`, f.open, f.uid)

	coms, _, err := f.h.feedBlock(f.ctx, "de", "ticket_comments", "ticket_id", "text", "user_id", f.open, "comment", 10)
	if err != nil || len(coms) != 1 || coms[0].Who != "Fremdsystem" {
		t.Errorf("Lesebereich Mitteilung: %+v %v", coms, err)
	}
	acts, _, err := f.h.feedBlock(f.ctx, "de", "ticket_actions", "ticket_id", "description", "created_by", f.open, "action", 10)
	if err != nil || len(acts) != 1 || acts[0].Who != "Chris Chip (Fremdsystem)" {
		t.Errorf("Lesebereich Maßnahme: %+v %v", acts, err)
	}
	if b := f.h.workBriefActions(f.ctx, "de", workKinds["ticket"], f.open); len(b) != 1 || b[0].Who != "Chris Chip (Fremdsystem)" {
		t.Errorf("Kurzansicht: %+v", b)
	}
	for table, want := range map[string][3]string{
		"ticket_comments": {"text", "user_id", "Fremdsystem"},
		"ticket_actions":  {"description", "created_by", "Chris Chip (Fremdsystem)"},
	} {
		rows, ok := f.h.loadBlockRows(httptest.NewRecorder(), f.req("open"), "test", "ticket", f.open, table, "ticket_id", want[0], want[1])
		if !ok || len(rows) != 1 || rows[0].Person != want[2] || rows[0].Guest {
			t.Errorf("Karte %s: %+v", table, rows)
		}
	}
}

// Gäste sehen Namen gekürzt; die Kennzeichnung bleibt ganz.
func TestGuestShortNamesKeepsSyncMarker(t *testing.T) {
	es := []feedEntry{{Who: "Chris Chip (Fremdsystem)"}, {Who: "Fremdsystem"}, {Who: "Chris Chip"}}
	guestShortNames(es)
	for i, want := range []string{"Chris C. (Fremdsystem)", "Fremdsystem", "Chris C."} {
		if es[i].Who != want {
			t.Errorf("%d: %q statt %q", i, es[i].Who, want)
		}
	}
}
