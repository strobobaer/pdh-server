//go:build integration

package document

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/testdb"
)

func docRows(t *testing.T, s Store, ctx context.Context) map[string]string {
	t.Helper()
	rows, err := s.DB.Query(ctx, `SELECT d.id::text, to_jsonb(d)::text || COALESCE((SELECT string_agg(to_jsonb(r)::text, '|' ORDER BY r.rev) FROM document_revisions r WHERE r.document_id = d.id), '') FROM documents d`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			t.Fatal(err)
		}
		out[id] = raw
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Nur Fehlendes, nur einmal, Vorhandenes unverändert – auch bei zwei Servern gleichzeitig und nach Umbenennen und Ausblenden.
func TestEnsureShipped(t *testing.T) {
	s, ctx := testStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, a ...any) {
		t.Helper()
		_, err := s.DB.Exec(ctx, q, a...)
		must(err)
	}
	var known []string
	for id := range docRows(t, s, ctx) {
		known = append(known, id)
	}
	t.Cleanup(func() { // andere Tests zählen die Firmendokumente
		if err := testdb.Replica(ctx, s.DB, func(x pgx.Tx) error {
			for _, q := range []string{`DELETE FROM document_revisions WHERE NOT document_id = ANY($1::uuid[])`, `DELETE FROM documents WHERE NOT id = ANY($1::uuid[])`} {
				if _, err := x.Exec(ctx, q, known); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	now := time.Now()
	must(EnsureProtocolDocuments(ctx, s, now))
	must(EnsureFormDocuments(ctx, s, now))
	must(EnsureSpecialDocuments(ctx, s, now))
	exec(`DELETE FROM app_settings WHERE key LIKE 'forms.shipped.%'`)
	exec(`UPDATE documents SET archived_at = now(), name = name || ' alt ' || right(id::text, 8) WHERE NOT is_default AND scope = 'company' AND archived_at IS NULL
		AND kind LIKE ANY ('{protocol.%,form.%,schedule.%}')`)

	// Eigenes Querformat der Prüfscheine ist vorhanden: dafür kommt nichts dazu.
	start := func(k Kind) Definition { d, _ := StartDefinition(k); return d }
	own := &Document{Kind: string(KindFormInspection), Name: "Eigenes quer", Scope: ScopeCompany}
	must(tx(t, s, ctx, func(x pgx.Tx) error {
		return s.CreateReleased(ctx, x, own, Reformat(start(KindFormInspection), FormatA4Landscape), "Test", Actor{ID: "019a0000-0000-7000-8000-000000000001", Name: "Test"}, now)
	}))
	// Der Name der mitgelieferten Vorlage ist schon an einen Entwurf vergeben.
	draft := &Document{Kind: string(KindFormWork), Name: "arbeitsschein – querformat", Scope: ScopeCompany}
	must(tx(t, s, ctx, func(x pgx.Tx) error { return s.Create(ctx, x, draft, start(KindFormWork), Actor{Name: "Test"}) }))
	before := docRows(t, s, ctx)

	run := func() {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			wg.Go(func() { errs[i] = EnsureShipped(ctx, s, ShippedTemplates(), now) })
		}
		wg.Wait()
		for _, err := range errs {
			must(err)
		}
	}
	run()
	after := docRows(t, s, ctx)
	for id, raw := range before {
		if after[id] != raw {
			t.Errorf("vorhandenes Dokument verändert: %s", raw)
		}
	}
	// hoch: Ausfüllformular und Schichtplan (Standard ist quer); quer: alle außer Prüfprotokoll (eigenes) und Schichtplan
	want := map[string]bool{"form.fill/P": true, "form.fill/L": true, "schedule.shift/P": true, "protocol.maintenance/L": true, "protocol.time/L": true,
		"form.issue/L": true, "form.work/L": true, "form.delivery/P": true, "form.delivery/L": true, "form.tooling/P": true, "form.tooling/L": true}
	ids := map[string]string{}
	rows, err := s.DB.Query(ctx, `SELECT d.id::text, d.kind || '/' || (r.definition->'format'->>'orientation'), d.is_default, r.state, r.rev, d.name
		FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id WHERE r.change_note = $1 AND d.archived_at IS NULL AND d.kind NOT LIKE 'label.%'`, ShippedNote)
	must(err)
	defer rows.Close()
	for rows.Next() {
		var id, key, state, name string
		var std bool
		var rev int
		must(rows.Scan(&id, &key, &std, &state, &rev, &name))
		if std || state != "released" || rev != 1 || !want[key] || ids[key] != "" {
			t.Errorf("unerwartet: %s %s Standard %v, %s, Revision %d", key, name, std, state, rev)
		}
		if key == "form.work/L" && name != "Arbeitsschein – Querformat (mitgeliefert 2)" {
			t.Errorf("belegter Name: %q", name)
		}
		ids[key] = id
	}
	must(rows.Err())
	if len(ids) != len(want) || len(after) != len(before)+len(want) {
		t.Fatalf("angelegt: %v (%d → %d Dokumente)", ids, len(before), len(after))
	}

	// umbenannt oder ausgeblendet: nichts davon kommt wieder (löschen lassen sich nur Etiketten, siehe internal/web/label_shipped_integration_test.go)
	exec(`UPDATE documents SET name = 'Mein Zeitprotokoll ' || right(id::text, 8) WHERE id = $1::uuid`, ids["protocol.time/L"])
	exec(`UPDATE documents SET archived_at = now() WHERE id = $1::uuid`, ids["protocol.maintenance/L"])
	before = docRows(t, s, ctx)
	run()
	if got := docRows(t, s, ctx); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Errorf("zweiter Start hat etwas verändert: %d → %d Dokumente", len(before), len(got))
	}

	// Von Hand wiederherstellen: nur das Ausgeblendete kommt neu; das Umbenannte gilt als vorhanden.
	keys := func() map[string]Shipped {
		t.Helper()
		l, err := MissingShipped(ctx, s, ShippedTemplates())
		must(err)
		out := map[string]Shipped{}
		for _, x := range l {
			out[string(x.Kind)] = x
		}
		return out
	}
	gone, ok := keys()["protocol.maintenance"]
	if _, renamed := keys()["protocol.time"]; !ok || renamed {
		t.Fatalf("fehlende Vorlagen: %v", keys())
	}
	if _, never := keys()["form.inspection"]; never || gone.Unsure {
		t.Errorf("wegen der eigenen Vorlage nie angelegt, aber als fehlend genannt (%v); wirklich ausgeblendet: unsicher %v", never, gone.Unsure)
	}
	// Bricht das Anlegen ab, zählt nichts, und die Vorlage bleibt wiederherstellbar – auch nach einem weiteren Start.
	broken := gone
	broken.SizeKey = "\x00" // scheitert erst nach dem Anlegen von Dokument und Fassung
	if n, err := RestoreShipped(ctx, s, []Shipped{broken}, now); err == nil || n != 0 {
		t.Errorf("Abbruch: %d, %v", n, err)
	}
	run()
	if _, ok := keys()["protocol.maintenance"]; !ok || len(docRows(t, s, ctx)) != len(before) {
		t.Error("nach einem Abbruch nicht mehr wiederherstellbar")
	}
	// Vier Klicks gleichzeitig legen zusammen eine Vorlage an und zählen sie einmal.
	counts, wg := make([]int, 4), sync.WaitGroup{}
	for i := range counts {
		wg.Go(func() {
			var err error
			if counts[i], err = RestoreShipped(ctx, s, []Shipped{gone}, now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if counts[0]+counts[1]+counts[2]+counts[3] != 1 {
		t.Errorf("gleichzeitige Läufe zählen %v", counts)
	}
	got := docRows(t, s, ctx)
	if len(got) != len(before)+1 {
		t.Errorf("%d → %d Dokumente", len(before), len(got))
	}
	// Der alte Merker „1“ sagt nicht, ob es die Vorlage gab: Ohne Spur steht sie da, aber mit Hinweis.
	exec(`UPDATE app_settings SET value = '1' WHERE key = 'forms.shipped.form.inspection.L'`)
	var trace bool // auf einer schon benutzten Datenbank kann eine ausgeblendete liegen: dann ist es sicher
	must(s.DB.QueryRow(ctx, shippedTrace, string(KindFormInspection), true, LabelImportNote, false).Scan(&trace))
	if x, ok := keys()["form.inspection"]; !ok || x.Unsure == trace {
		t.Errorf("alter Merker: genannt %v, unsicher %v, Spur %v", ok, x.Unsure, trace)
	}
	// Dass heute keine ältere eigene Vorlage da ist, belegt nichts: Sie kann inzwischen gelöscht sein.
	exec(`UPDATE app_settings SET updated_at = '2000-01-01' WHERE key = 'forms.shipped.form.inspection.L'`)
	if x, ok := keys()["form.inspection"]; !ok || x.Unsure == trace {
		t.Errorf("ohne Nachweis: genannt %v, unsicher %v, Spur %v", ok, x.Unsure, trace)
	}
	for id, raw := range before {
		if got[id] != raw {
			t.Errorf("wiederherstellen hat Vorhandenes verändert: %s", raw)
		}
	}
}
