//go:build integration

package web

import (
	"net/http"
	"strings"
	"testing"
)

// Sicht in den Bäumen aus Paket 5b (Nacharbeit K10): Der Abgleich-Baum zeigt nur Profile, die die
// Person sehen darf (Recht samt Abteilung des Profils), auf Liste und Profilseite; der MS-Baum zeigt
// Lesenden nur Freigegebenes, nie einen Entwurf.

func TestSyncNewFrameTreeSight(t *testing.T) {
	e := newKVPEnv(t)
	deptOf := func(infra string) string {
		var d string
		if err := e.pool.QueryRow(t.Context(), `SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, infra).Scan(&d); err != nil || d == "" {
			t.Fatal("Abteilung der Anlage fehlt", err)
		}
		return d
	}
	deptA, deptB := deptOf(e.infraA), deptOf(e.infraB)
	viewer := e.person("vf_sy1", e.role("vf_syr", map[string]string{"sync.view": deptA}))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, viewer.ID)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mssql', $1) RETURNING id::text`, "zz-sy "+e.sfx)
	profile := func(name, dept string) string {
		return e.id(`INSERT INTO sync_profiles (name, connection_id, department_id, target_type, source_schema, source_table, key_columns)
			VALUES ($1, $2::uuid, $3::uuid, 'fault', 'dbo', 'Meldungen', '{Nr}') RETURNING id::text`, name+e.sfx, conn, dept)
	}
	own, foreign := profile("SYEIGEN", deptA), profile("SYFREMD", deptB)
	t.Cleanup(func() {
		e.exec(`DELETE FROM sync_profiles WHERE connection_id = $1::uuid`, conn)
		e.exec(`DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	})

	w := e.do(e.h.SyncPage, "GET", "/sync?baum=1", viewer, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-wt-leaf="`+own+`"`) || !strings.Contains(body, `data-wt-kind="sync"`) {
		t.Error("Abgleich-Baum ohne eigenes Profil")
	}
	if strings.Contains(body, foreign) || strings.Contains(body, "SYFREMD"+e.sfx) {
		t.Error("Profil fremder Abteilung in Liste oder Baum")
	}

	// Baum der Profilseite (syncTreeRows): dieselbe Sicht
	tw := e.do(func(w http.ResponseWriter, r *http.Request) {
		for _, row := range e.h.syncTreeRows(r) {
			_, _ = w.Write([]byte(row.ID + "\n"))
		}
	}, "GET", "/sync/"+own, viewer, nil, nil)
	if ids := tw.Body.String(); !strings.Contains(ids, own) || strings.Contains(ids, foreign) {
		t.Errorf("Baum der Profilseite: %q", ids)
	}
}

func TestMSNewFrameTreeReadersSeeNoDraft(t *testing.T) {
	e := newKVPEnv(t)
	reader := e.person("vf_ms1", e.role("vf_msr", map[string]string{"ms.view": ""}))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, reader.ID)
	maker := e.person("vf_ms0", e.role("vf_ms0r", nil))
	doc := func(no, title string) string {
		return e.id(`INSERT INTO ms_documents (doc_no, doc_type, system_id, title, read_scope, created_by, owner_id)
			SELECT $1, 'handbook', (SELECT id FROM ms_systems ORDER BY sort_order LIMIT 1), $2, 'all', $3::uuid, $3::uuid RETURNING id::text`,
			no+e.sfx, title+e.sfx, maker.ID)
	}
	released, draft := doc("ZZ-REL-", "MSFREI"), doc("ZZ-DRF-", "MSENTWURF")
	v := e.id(`INSERT INTO ms_document_versions (document_id, version, status, title, released_at) VALUES ($1::uuid, 1, 'released', 'x', now()) RETURNING id::text`, released)
	e.exec(`UPDATE ms_documents SET released_version_id = $2::uuid WHERE id = $1::uuid`, released, v)
	e.exec(`INSERT INTO ms_document_versions (document_id, version, status, title) VALUES ($1::uuid, 1, 'draft', 'x')`, draft)
	t.Cleanup(func() {
		e.exec(`UPDATE ms_documents SET released_version_id = NULL WHERE id = ANY($1::uuid[])`, []string{released, draft})
		e.exec(`DELETE FROM ms_documents WHERE id = ANY($1::uuid[])`, []string{released, draft})
	})

	w := e.do(e.h.MSListPage, "GET", "/ms?baum=1", reader, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Liste: %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-wt-leaf="`+released+`"`) {
		t.Error("MS-Baum ohne freigegebenes Dokument")
	}
	if strings.Contains(body, draft) || strings.Contains(body, "MSENTWURF"+e.sfx) {
		t.Error("Lesende sehen einen Entwurf in Liste oder Baum")
	}
	// Baum der Dokumentseite (msTreeDocs): dieselbe Regel
	for _, d := range e.h.msTreeDocs(t.Context(), reader.ID, false) {
		if d.ID == draft {
			t.Error("msTreeDocs liefert Lesenden einen Entwurf")
		}
	}
}
