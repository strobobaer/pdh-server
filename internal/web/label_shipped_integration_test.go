//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ShippedLabels ./internal/web/
package web

import (
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/pkg/testdb"
)

// Mitgelieferte Etiketten: einmal je Art und Richtung, auch bei gleichzeitigem Start; der Druck wählt sie nicht von selbst;
// gelöscht oder umbenannt kommen sie nicht wieder.
func TestShippedLabelsIntegration(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	var migrated string
	_ = e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, settingLabelsMigrated).Scan(&migrated)
	wipe := func() {
		e.must(testdb.Replica(e.ctx, e.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM document_revisions WHERE document_id IN (SELECT id FROM documents WHERE kind LIKE 'label.%')`,
				`DELETE FROM documents WHERE kind LIKE 'label.%'`,
				`DELETE FROM app_settings WHERE key LIKE 'forms.shipped.label.%'`,
			} {
				if _, err := tx.Exec(e.ctx, q); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	wipe()
	t.Cleanup(func() {
		wipe()
		_, _ = e.pool.Exec(e.ctx, `UPDATE app_settings SET value = $2 WHERE key = $1`, settingLabelsMigrated, migrated)
	})
	set := func(v string) {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, settingLabelsMigrated, v)
		e.must(err)
	}
	count := func() int { return e.labelCount(`SELECT count(*) FROM documents WHERE kind LIKE 'label.%'`) }

	// Übernahme der alten Vorlagen steht aus: nichts anlegen
	set("0")
	if l := h.shippedLabels(e.ctx); len(l) != 0 {
		t.Fatalf("vor der Übernahme: %d Vorlagen", len(l))
	}
	set("1")

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = document.EnsureShipped(e.ctx, h.docStore(), h.shippedLabels(e.ctx), time.Now())
		}()
	}
	wg.Wait()
	for _, err := range errs {
		e.must(err)
	}
	want := 2*len(labelKinds) + 1 // dazu der Aushang für Anlagen
	if n := count(); n != want {
		t.Fatalf("%d Vorlagen statt %d", n, want)
	}
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE kind LIKE 'label.%' AND is_default`); n != 0 {
		t.Errorf("%d mitgelieferte sind Standard", n)
	}

	// jede lässt sich laden und drucken; ohne Wahl druckt das PDH wie bisher
	tpls := map[string][]labelTemplate{}
	for _, k := range labelKinds {
		l, err := h.listLabelTemplates(e.ctx, k.Key)
		e.must(err)
		n := 2
		if k.Key == "asset" {
			n = 3
		}
		if len(l) != n {
			t.Errorf("%s: %d Vorlagen in der Auswahl", k.Key, len(l))
		}
		tpls[k.Key] = l
		job := buildLabelJob([]string{k.Key}, tpls, url.Values{})
		if len(job.Used) != 0 || len(job.Layouts) != 0 || job.Size.Key != labelStdSize {
			t.Errorf("%s: automatisch wählt eine mitgelieferte: %+v", k.Key, job)
		}
		for _, x := range l {
			job := buildLabelJob([]string{k.Key}, tpls, url.Values{labelTplParam(k.Key): {x.ID}})
			if job.Template != x.ID || job.Size.W != x.Size().W || job.Size.H != x.Size().H {
				t.Errorf("%s: gewählt, aber %+v", x.Name, job.Size)
			}
		}
	}

	// eine löschen, eine umbenennen: der nächste Start lässt beide in Ruhe
	e.must(h.deleteLabelTemplate(e.ctx, tpls["part"][0].ID))
	e.must(h.renameLabelTemplate(e.ctx, tpls["it"][0].ID, "Mein IT "+e.sfx, ""))
	e.must(document.EnsureShipped(e.ctx, h.docStore(), h.shippedLabels(e.ctx), time.Now()))
	if n := count(); n != want-1 {
		t.Errorf("nach dem zweiten Start %d Vorlagen statt %d", n, want-1)
	}

	// „Mitgelieferte Vorlagen wiederherstellen“: genau die gelöschte fehlt und kommt wieder
	missing, err := document.MissingShipped(e.ctx, h.docStore(), h.shippedLabels(e.ctx))
	e.must(err)
	if len(missing) != 1 {
		t.Fatalf("fehlend: %+v", missing)
	}
	n, err := document.RestoreShipped(e.ctx, h.docStore(), missing, time.Now())
	e.must(err)
	if n != 1 || count() != want {
		t.Errorf("wiederhergestellt %d, jetzt %d Vorlagen statt %d", n, count(), want)
	}
}

// Update: Unveränderte frühere Auslieferungen bekommen die neue Gestaltung als neue Revision, auch als Standard gesetzte; geänderte,
// selbst freigegebene, umbenannte (auch mit Text hinter dem Namenszusatz) und gelöschte Vorlagen behalten Inhalt bzw. bleiben weg.
func TestShippedLabelsRenewIntegration(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	wipe := func() {
		e.must(testdb.Replica(e.ctx, e.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM document_revisions WHERE document_id IN (SELECT id FROM documents WHERE kind LIKE 'label.%')`,
				`DELETE FROM documents WHERE kind LIKE 'label.%'`,
				`DELETE FROM app_settings WHERE key LIKE 'forms.shipped.label.%'`,
			} {
				if _, err := tx.Exec(e.ctx, q); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	wipe()
	t.Cleanup(wipe)

	list := labelShippedList()
	old := append([]document.Shipped(nil), list...)
	for i, def := range oldShipped(t) {
		old[i].Def, old[i].Rev, old[i].Old = def, 0, nil
	}
	e.must(document.EnsureShipped(e.ctx, h.docStore(), old, time.Now()))
	id := func(x document.Shipped) string {
		var v string
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM documents WHERE kind = $1 AND size_key = $2 AND name LIKE $3`, string(x.Kind), x.SizeKey, x.Name+"%").Scan(&v))
		return v
	}
	state := func(id string) (fp string, rev int, note string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT r.fingerprint, r.rev, r.change_note FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id WHERE d.id = $1::uuid`, id).Scan(&fp, &rev, &note))
		return
	}
	// 0 bleibt unverändert, 1 geändert, 2 gelöscht, 3 umbenannt, 4 offener Entwurf, 5 ausgeblendet; 6 als Standard gesetzt, 7 mit Namenszusatz
	ids := make([]string, len(old))
	for i, x := range old {
		ids[i] = id(x)
	}
	revise := func(i int, change func(*document.Definition)) {
		def := old[i].Def
		body := append(def.Pages[0].Body[:0:0], def.Pages[0].Body...)
		def.Pages = append(def.Pages[:0:0], def.Pages...)
		def.Pages[0].Body = body
		change(&def)
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		var upd time.Time
		e.must(tx.QueryRow(e.ctx, `SELECT updated_at FROM documents WHERE id = $1::uuid`, ids[i]).Scan(&upd))
		_, err = h.docStore().ReviseReleased(e.ctx, tx, ids[i], def, upd, "Im Designer geändert", document.Actor{Name: "Anna"})
		e.must(err)
		e.must(tx.Commit(e.ctx))
	}
	revise(1, func(d *document.Definition) { d.Pages[0].Body[0].X += 0.5 })
	e.must(h.deleteLabelTemplate(e.ctx, ids[2]))
	e.must(h.renameLabelTemplate(e.ctx, ids[3], "Mein Etikett "+e.sfx, ""))
	func() {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		_, err = h.docStore().NewRevision(e.ctx, tx, ids[4], "angefangen", document.Actor{Name: "Anna"})
		e.must(err)
		e.must(tx.Commit(e.ctx))
	}()
	_, err := e.pool.Exec(e.ctx, `UPDATE documents SET archived_at = now() WHERE id = $1::uuid`, ids[5])
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE documents SET size_default = true WHERE id = $1::uuid`, ids[6])
	e.must(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE documents SET name = name || ' (mitgeliefert 2)' WHERE id = $1::uuid`, ids[7])
	e.must(err)
	before := map[int]string{}
	for _, i := range []int{1, 3, 4, 5} {
		before[i], _, _ = state(ids[i])
	}
	total := e.labelCount(`SELECT count(*) FROM documents WHERE kind LIKE 'label.%'`)

	var wg sync.WaitGroup
	errs := make([]error, 3) // zwei Server starten gleichzeitig
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = document.EnsureShipped(e.ctx, h.docStore(), list, time.Now())
		}()
	}
	wg.Wait()
	for _, err := range errs {
		e.must(err)
	}
	for _, i := range []int{0, 6, 7} {
		want, _ := document.Fingerprint(list[i].Def)
		if fp, rev, note := state(ids[i]); fp != want || rev != 2 || note != document.ShippedNote {
			t.Errorf("%s: nicht erneuert (Revision %d, %s)", list[i].Name, rev, note)
		}
	}
	for i, fp := range before {
		if got, _, _ := state(ids[i]); got != fp {
			t.Errorf("%s: angefasst", list[i].Name)
		}
	}
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE kind LIKE 'label.%'`); n != total {
		t.Errorf("%d Vorlagen statt %d", n, total)
	}
	var name string
	e.must(e.pool.QueryRow(e.ctx, `SELECT name FROM documents WHERE id = $1::uuid`, ids[3]).Scan(&name))
	if name != "Mein Etikett "+e.sfx {
		t.Errorf("Name geändert: %s", name)
	}
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE id = '` + ids[6] + `' AND size_default`); n != 1 {
		t.Error("Standard verloren")
	}
	// der Name muss genau stimmen: Text hinter dem Zusatz ist eine eigene Fassung
	_, err = e.pool.Exec(e.ctx, `UPDATE documents SET name = $2 WHERE id = $1::uuid`, ids[7], list[7].Name+" (mitgeliefert 2) – eigene Fassung")
	e.must(err)
	fp7, _, _ := state(ids[7])
	next := list[7]
	next.Rev++
	next.Old = append(append([]string(nil), next.Old...), fp7)
	next.Def = old[7].Def
	e.must(document.EnsureShipped(e.ctx, h.docStore(), []document.Shipped{next}, time.Now()))
	if fp, rev, _ := state(ids[7]); fp != fp7 || rev != 2 {
		t.Errorf("eigene Fassung erneuert (Revision %d)", rev)
	}
	// der nächste Start ändert nichts mehr, auch wenn der Entwurf inzwischen weg ist
	e.must(document.EnsureShipped(e.ctx, h.docStore(), list, time.Now()))
	if _, rev, _ := state(ids[0]); rev != 2 {
		t.Errorf("zweiter Start: Revision %d", rev)
	}
}
