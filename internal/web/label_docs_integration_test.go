//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LabelDoc ./internal/web/
package web

import (
	"context"
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/testdb"
)

// cleanLabelTemplates räumt Etikettenvorlagen eines Tests weg: alte Tabelle und Dokumente samt
// Verwendungsvermerken (die sonst unveränderlich sind).
func cleanLabelTemplates(pool *pgxpool.Pool, sfx string) {
	bg := context.Background()
	_, _ = pool.Exec(bg, `DELETE FROM label_templates WHERE name LIKE '%' || $1 || '%'`, sfx)
	_ = testdb.Replica(bg, pool, func(tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM document_uses WHERE document_id IN (SELECT id FROM documents WHERE kind LIKE 'label.%' AND name LIKE '%' || $1 || '%')`,
			`DELETE FROM document_revisions WHERE document_id IN (SELECT id FROM documents WHERE kind LIKE 'label.%' AND name LIKE '%' || $1 || '%')`,
			`DELETE FROM documents WHERE kind LIKE 'label.%' AND name LIKE '%' || $1 || '%'`,
		} {
			if _, err := tx.Exec(bg, q, sfx); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *atEnv) labelCount(q string, args ...any) int {
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

// Gedruckte Vorlagen werden ausgeblendet, nie gedruckte ganz gelöscht; der Name wird in beiden Fällen frei.
func TestLabelDocDeleteArchive(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	s := labelSizeByKey("100x50")
	name := "Archiv " + e.sfx

	used, err := h.createLabelTemplate(e.ctx, "part", name, s, nil, "")
	e.must(err)
	tpl, err := h.getLabelTemplate(e.ctx, used)
	e.must(err)
	if tpl.Rev != 1 {
		t.Fatalf("Revision %d statt 1", tpl.Rev)
	}
	h.recordLabelUse(e.ctx, &tpl, "zpl", 7, "")
	if n := e.labelCount(`SELECT coalesce(sum(count), 0)::int FROM document_uses WHERE document_id = $1::uuid`, used); n != 7 {
		t.Fatalf("Verwendungsvermerk: %d Etiketten statt 7", n)
	}
	e.must(h.deleteLabelTemplate(e.ctx, used))
	if _, err := h.getLabelTemplate(e.ctx, used); err == nil {
		t.Error("gedruckte Vorlage ist noch sichtbar")
	}
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE id = $1::uuid AND archived_at IS NOT NULL AND NOT is_default`, used); n != 1 {
		t.Error("gedruckte Vorlage ist nicht ausgeblendet")
	}
	if n := e.labelCount(`SELECT count(*) FROM document_uses WHERE document_id = $1::uuid`, used); n != 1 {
		t.Error("Verwendungsvermerk ging verloren")
	}
	// der Name ist frei
	fresh, err := h.createLabelTemplate(e.ctx, "part", name, s, nil, "")
	e.must(err)
	// nie gedruckt: ganz weg, samt Revisionen
	e.must(h.deleteLabelTemplate(e.ctx, fresh))
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE id = $1::uuid`, fresh); n != 0 {
		t.Error("ungedruckte Vorlage wurde nicht gelöscht")
	}
	if n := e.labelCount(`SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid`, fresh); n != 0 {
		t.Error("Revisionen der gelöschten Vorlage blieben stehen")
	}
	if err := h.deleteLabelTemplate(e.ctx, fresh); err == nil {
		t.Error("zweites Löschen soll scheitern")
	}
}

// Jedes Speichern im Designer ist eine neue freigegebene Revision; die alte ist ersetzt und lesbar.
func TestLabelDocSaveMakesRevision(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	s := labelSizeByKey("62x29")
	id, err := h.createLabelTemplate(e.ctx, "asset", "Revision "+e.sfx, s, nil, "")
	e.must(err)
	t1, err := h.getLabelTemplate(e.ctx, id)
	e.must(err)
	v, err := h.saveLabelTemplate(e.ctx, id, t1.Name, s, t1.Elements, "", labelVersion(t1.UpdatedAt))
	e.must(err)
	t2, err := h.getLabelTemplate(e.ctx, id)
	e.must(err)
	if t2.Rev != 2 || labelVersion(t2.UpdatedAt) != v {
		t.Fatalf("Revision %d, Stand %s gegen %s", t2.Rev, labelVersion(t2.UpdatedAt), v)
	}
	if n := e.labelCount(`SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND state = 'superseded' AND rev = 1`, id); n != 1 {
		t.Error("Revision 1 ist nicht ersetzt")
	}
	if n := e.labelCount(`SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND state = 'released'`, id); n != 1 {
		t.Error("genau eine Revision soll freigegeben sein")
	}
	if !reflect.DeepEqual(t1.Layout().Elements, t2.Layout().Elements) {
		t.Error("Inhalt hat sich beim Speichern verändert")
	}
	// veralteter Stand
	if _, err := h.saveLabelTemplate(e.ctx, id, t1.Name, s, t1.Elements, "", labelVersion(t1.UpdatedAt)); err == nil {
		t.Error("veraltetes Speichern wird nicht abgelehnt")
	}
}

// Die einmalige Übernahme macht aus der Tabelle Dokumente; wiederholt ändert sie nichts.
func TestLabelDocEnsureFromTable(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	s := labelSizeByKey("89x36")
	id, err := h.createLabelTemplateLegacy(e.ctx, "it", "Alt "+e.sfx, s, nil, "")
	e.must(err)
	e.exec(`UPDATE label_templates SET is_default = FALSE, size_default = TRUE WHERE id = $1::uuid`, id)
	old, err := h.getLabelTemplateLegacy(e.ctx, id)
	e.must(err)

	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingLabelsMigrated)
	e.must(h.EnsureLabelDocuments(e.ctx))
	e.must(h.EnsureLabelDocuments(e.ctx)) // zweiter Lauf: nichts doppelt
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE kind = 'label.it' AND name = $1`, "Alt "+e.sfx); n != 1 {
		t.Fatalf("%d Dokumente statt 1", n)
	}
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingLabelsMigrated)
	e.must(h.EnsureLabelDocuments(e.ctx)) // Marke weg, Dokument da: übersprungen
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE kind = 'label.it' AND name = $1`, "Alt "+e.sfx); n != 1 {
		t.Fatalf("nach Wiederholung %d Dokumente", n)
	}
	list, err := h.listLabelDocs(e.ctx, "it")
	e.must(err)
	var got *labelTemplate
	for i := range list {
		if list[i].Name == "Alt "+e.sfx {
			got = &list[i]
		}
	}
	if got == nil {
		t.Fatal("übernommene Vorlage fehlt in der Liste")
	}
	if got.SizeKey != old.SizeKey || !got.SizeDefault || got.IsDefault || got.Rev != 1 || got.UpdatedBy != "System" {
		t.Errorf("übernommen: %+v", *got)
	}
	if !reflect.DeepEqual(got.Layout(), old.Layout()) {
		t.Error("Layout nach der Übernahme anders")
	}
}

// Mit dem Rückfall-Schalter arbeitet der Designer wieder mit der alten Tabelle.
func TestLabelDocFallbackSwitch(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() {
		cleanLabelTemplates(e.pool, e.sfx)
		e.exec(`DELETE FROM app_settings WHERE key = $1`, settingLabelsFallback)
	})
	s := labelSizeByKey("62x29")
	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, settingLabelsFallback)
	id, err := h.createLabelTemplate(e.ctx, "part", "Rueckfall "+e.sfx, s, nil, "")
	e.must(err)
	if n := e.labelCount(`SELECT count(*) FROM label_templates WHERE id = $1::uuid`, id); n != 1 {
		t.Error("im Rückfall soll die alte Tabelle schreiben")
	}
	e.exec(`UPDATE app_settings SET value = '0' WHERE key = $1`, settingLabelsFallback)
	if _, err := h.getLabelTemplate(e.ctx, id); err == nil {
		t.Error("die Tabellenvorlage darf im Dokumentenbetrieb nicht auftauchen")
	}
}

// Migration 410: labels.design wird auf forms.create abgebildet (Rolle und Einzelrecht), zweimal hintereinander.
func TestLabelDocMigrationRights(t *testing.T) {
	e := newATEnv(t)
	sql, err := os.ReadFile("../../migrations/410_label_documents.up.sql")
	e.must(err)
	user := e.user("lbl410", "viewer", false)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	_, err = tx.Exec(e.ctx, `INSERT INTO user_permissions (user_id, permission_id, granted)
		SELECT $1::uuid, id, true FROM permissions WHERE key = 'labels.design'`, user)
	e.must(err)
	for i := 0; i < 2; i++ {
		_, err = tx.Exec(e.ctx, string(sql))
		e.must(err)
	}
	var n int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		WHERE up.user_id = $1::uuid AND p.key = 'forms.create' AND up.granted`, user).Scan(&n))
	if n != 1 {
		t.Errorf("forms.create beim Einzelrecht: %d", n)
	}
}
