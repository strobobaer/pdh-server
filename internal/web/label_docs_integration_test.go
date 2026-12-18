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

// Zwei Ausblendungen mit demselben Namen im selben Augenblick stoßen am Namen nicht an; eine Vorlage mit
// mehr als einer Revision wird nie endgültig gelöscht; die Druckansicht vermerkt die Verwendung (nur einmal
// je 10 Minuten).
func TestLabelDocHideTwiceAndPrintView(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	s := labelSizeByKey("100x50")
	name := "Zweimal " + e.sfx
	var ids []string
	for i := 0; i < 2; i++ {
		id, err := h.createLabelTemplate(e.ctx, "part", name, s, nil, "")
		e.must(err)
		tpl, err := h.getLabelTemplate(e.ctx, id)
		e.must(err)
		h.recordLabelUse(e.ctx, &tpl, "zpl", 1, "")
		e.must(h.deleteLabelTemplate(e.ctx, id)) // zweiter Durchlauf: dieselbe Minute, derselbe Name
		ids = append(ids, id)
	}
	for _, id := range ids {
		if n := e.labelCount(`SELECT count(*) FROM documents WHERE id = $1::uuid AND archived_at IS NOT NULL`, id); n != 1 {
			t.Errorf("Vorlage %s nicht ausgeblendet", id)
		}
	}
	// Freigabe-Historie: nach dem Ändern nie endgültig weg
	id, err := h.createLabelTemplate(e.ctx, "part", "Historie "+e.sfx, s, nil, "")
	e.must(err)
	tpl, err := h.getLabelTemplate(e.ctx, id)
	e.must(err)
	_, err = h.saveLabelTemplate(e.ctx, id, tpl.Name, s, tpl.Elements, "", labelVersion(tpl.UpdatedAt))
	e.must(err)
	e.must(h.deleteLabelTemplate(e.ctx, id))
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE id = $1::uuid AND archived_at IS NOT NULL`, id); n != 1 {
		t.Error("Vorlage mit Freigabe-Historie wurde endgültig gelöscht")
	}
	// Druckansicht
	pid, err := h.createLabelTemplate(e.ctx, "part", "Ansicht "+e.sfx, s, nil, "")
	e.must(err)
	pt, err := h.getLabelTemplate(e.ctx, pid)
	e.must(err)
	job := labelJob{Used: map[string]*labelTemplate{"part": &pt}}
	items := []labelItem{{Kind: "part"}, {Kind: "part"}}
	h.recordLabelPrintView(e.ctx, job, items, 2, "")
	h.recordLabelPrintView(e.ctx, job, items, 2, "") // Neuladen: kein zweiter Vermerk
	if n := e.labelCount(`SELECT coalesce(sum(count), 0)::int FROM document_uses WHERE document_id = $1::uuid AND output = 'print'`, pid); n != 4 {
		t.Errorf("Druckansicht vermerkt %d Etiketten statt 4", n)
	}
	e.must(h.deleteLabelTemplate(e.ctx, pid))
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE id = $1::uuid AND archived_at IS NOT NULL`, pid); n != 1 {
		t.Error("angesehene Vorlage wurde endgültig gelöscht")
	}
}

// Solange alte Vorlagen auf die Übernahme warten, meldet der Designer es.
func TestLabelsPending(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	e.setting(settingLabelsMigrated, "1")
	if h.labelsPending(e.ctx) {
		t.Fatal("nach der Übernahme darf nichts warten")
	}
	e.setting(settingLabelsMigrated, "0")
	e.exec(`INSERT INTO label_templates (kind, name, size_key, width_mm, height_mm, elements) VALUES ('part', $1, '100x50', 100, 50, '[]'::jsonb)`, "Wartet "+e.sfx)
	if !h.labelsPending(e.ctx) {
		t.Error("wartende alte Vorlage wird nicht gemeldet")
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

// Migration 410: labels.design wird 1:1 zu forms.labels (Rolle und Einzelrecht, Erlaubnis und Verbot, mit
// Abteilung); forms.create bleibt unverändert. Zweimal hintereinander.
func TestLabelDocMigrationRights(t *testing.T) {
	e := newATEnv(t)
	sql, err := os.ReadFile("../../migrations/410_label_documents.up.sql")
	e.must(err)
	dept := e.dept("Mig410")
	allow := e.user("lbl410a", "viewer", false)  // Erlaubnis überall
	deny := e.user("lbl410d", "viewer", false)   // Verbot mit Abteilung
	local := e.user("lbl410l", "viewer", false)  // Erlaubnis in einer Abteilung
	other := e.user("lbl410o", "viewer", false)  // nur forms.create, kein labels.design
	mixed := e.user("lbl410m", "viewer", false)  // labels.design erlaubt, forms.create verboten
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	put := func(user, perm string, granted bool, d string) {
		_, err := tx.Exec(e.ctx, `INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
			SELECT $1::uuid, id, $3, NULLIF($4,'')::uuid FROM permissions WHERE key = $2`, user, perm, granted, d)
		e.must(err)
	}
	put(allow, "labels.design", true, "")
	put(deny, "labels.design", false, dept)
	put(local, "labels.design", true, dept)
	put(other, "forms.create", true, "")
	put(mixed, "labels.design", true, "")
	put(mixed, "forms.create", false, "")
	var roleID string
	e.must(tx.QueryRow(e.ctx, `INSERT INTO roles (key, label, level) VALUES ($1, 'M410', 10) RETURNING id::text`, "m410"+e.sfx).Scan(&roleID))
	_, err = tx.Exec(e.ctx, `INSERT INTO role_permissions (role_id, permission_id, department_id)
		SELECT $1::uuid, id, $2::uuid FROM permissions WHERE key = 'labels.design'`, roleID, dept)
	e.must(err)
	for i := 0; i < 2; i++ {
		_, err = tx.Exec(e.ctx, string(sql))
		e.must(err)
	}
	// Ergebnis je Person: forms.labels als „granted|Abteilung“, sonst „-“.
	got := func(user, perm string) string {
		var s string
		e.must(tx.QueryRow(e.ctx, `SELECT coalesce((SELECT up.granted::text || '|' || coalesce(up.department_id::text, '')
			FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			WHERE up.user_id = $1::uuid AND p.key = $2), '-')`, user, perm).Scan(&s))
		return s
	}
	for _, c := range []struct{ name, user, perm, want string }{
		{"Erlaubnis überall", allow, "forms.labels", "true|"},
		{"Verbot mit Abteilung", deny, "forms.labels", "false|" + dept},
		{"Erlaubnis in Abteilung", local, "forms.labels", "true|" + dept},
		{"ohne labels.design nichts", other, "forms.labels", "-"},
		{"forms.create bleibt (erlaubt)", other, "forms.create", "true|"},
		{"Mischfall: forms.labels erlaubt", mixed, "forms.labels", "true|"},
		{"Mischfall: forms.create bleibt verboten", mixed, "forms.create", "false|"},
		{"Erlaubnis legt kein forms.create an", allow, "forms.create", "-"},
		{"Verbot legt kein forms.create an", deny, "forms.create", "-"},
	} {
		if g := got(c.user, c.perm); g != c.want {
			t.Errorf("%s: %s = %q, erwartet %q", c.name, c.perm, g, c.want)
		}
	}
	var rn int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
		WHERE rp.role_id = $1::uuid AND p.key = 'forms.labels' AND rp.department_id = $2::uuid`, roleID, dept).Scan(&rn))
	if rn != 1 {
		t.Errorf("Rolle: forms.labels mit Abteilung %d mal, erwartet 1", rn)
	}
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
		WHERE rp.role_id = $1::uuid AND p.key = 'forms.create'`, roleID).Scan(&rn))
	if rn != 0 {
		t.Errorf("Rolle: forms.create darf nicht entstehen (%d)", rn)
	}
}
