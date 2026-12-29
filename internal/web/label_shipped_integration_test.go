//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run ShippedLabels ./internal/web/
package web

import (
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/testdb"
	"pdh/internal/modules/document"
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
	want := 2 * len(labelKinds)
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
		if len(l) != 2 {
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
