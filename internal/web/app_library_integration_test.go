//go:build integration

// Nachschlagen in der PDH-App (Anlagen, Dokumente, Wissen, Ersatzteile) gegen eine echte PostgreSQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppLibrary ./internal/web/
package web

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
	"pdh/internal/modules/attachments"

	"github.com/go-chi/chi/v5"
)

func newAppLibraryEnv(t *testing.T, perms ...string) *appWorkEnv {
	e := newAppWorkEnv(t)
	t.Chdir(t.TempDir()) // Dateien liegen unter ./uploads
	r := chi.NewRouter()
	r.With(e.h.AppAuth).Get("/api/app/v1/me", e.h.AppMeAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/infra", e.h.AppInfraListAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/infra/{id}", e.h.AppInfraDetailAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/infra/{id}/documents", e.h.AppInfraDocsAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/knowledge", e.h.AppKnowledgeListAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/knowledge/{id}", e.h.AppKnowledgeDetailAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/parts", e.h.AppPartsAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/parts/{id}", e.h.AppPartDetailAPI)
	r.With(e.h.AppAuth).Get("/api/app/v1/files/{id}", e.h.AppFileAPI)
	e.router = r
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	if len(perms) > 0 {
		e.allow(perms...)
	}
	return e
}

// deny nimmt der Person ein Recht, auch wenn es sonst aus der Rolle käme.
func (e *appWorkEnv) deny(perms ...string) {
	e.t.Helper()
	for _, p := range perms {
		e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, e.uid, p)
		e.grant(e.uid, p, "", false)
	}
	e.warm()
}

func (e *appWorkEnv) allow(perms ...string) {
	e.t.Helper()
	e.deny(perms...)
	e.exec(`UPDATE user_permissions SET granted = true WHERE user_id = $1::uuid AND permission_id IN (SELECT id FROM permissions WHERE key = ANY($2))`, e.uid, perms)
	e.warm()
}

func (e *appWorkEnv) lib(path string, want int) map[string]any {
	e.t.Helper()
	rec := e.call("GET", "/api/app/v1/"+path, nil, e.key, e.token, "1.4.0")
	if rec.Code != want {
		e.t.Fatalf("%s: %d statt %d: %s", path, rec.Code, want, rec.Body.String())
	}
	return appJSON(e.t, rec)
}

// file: Status und Inhalt einer Datei.
func (e *appWorkEnv) file(id string) (int, string) {
	e.t.Helper()
	rec := e.call("GET", "/api/app/v1/files/"+id, nil, e.key, e.token, "1.4.0")
	return rec.Code, rec.Body.String()
}

func (e *appWorkEnv) upload(refType, refID, name string) string {
	e.t.Helper()
	rel := filepath.Join(refType, refID, name)
	full := filepath.Join(attachments.UploadDir, rel)
	e.must(os.MkdirAll(filepath.Dir(full), 0o755))
	e.must(os.WriteFile(full, []byte("inhalt "+name), 0o644))
	id := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
		VALUES ($1, $2::uuid, $3, $4, 'application/pdf', 1234, $5::uuid) RETURNING id::text`, refType, refID, name, rel, e.other)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = $1::uuid`, id) })
	return id
}

// libNames: Namen dieses Tests aus einer Liste.
func (e *appWorkEnv) libNames(list any, key string) string {
	var out []string
	items, _ := list.([]any)
	for _, it := range items {
		if n, _ := it.(map[string]any)[key].(string); strings.HasSuffix(n, e.sfx) {
			out = append(out, strings.TrimSpace(strings.TrimSuffix(n, e.sfx)))
		}
	}
	return strings.Join(out, "|")
}

func (e *appWorkEnv) deptUser(dept string) {
	e.t.Helper()
	role := "libdept" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'LD', 10, $2::uuid)`, role, dept)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	e.exec(`UPDATE users SET role = $2 WHERE id = $1::uuid`, e.uid, role)
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id IN (SELECT id FROM permissions WHERE key IN ('infrastructure.view', 'faults.view'))`, e.uid)
	e.grant(e.uid, "infrastructure.view", dept, true)
	e.grant(e.uid, "faults.view", dept, true)
	e.warm()
	appDeviceCache.forget(e.devID)
}

func TestAppLibraryAreasAndGate(t *testing.T) {
	e := newAppLibraryEnv(t)
	e.deny("infrastructure.view", permEquipmentView, "ms.view")
	e.deny(inventoryPagePerms...) // die Rolle bringt einige davon mit
	areas := e.lib("me", 200)["areas"].(map[string]any)
	for _, k := range []string{"infra", "equipment", "knowledge", "parts"} {
		if areas[k] != false {
			t.Errorf("%s ohne Recht: %v", k, areas[k])
		}
	}
	id := e.infra
	for _, p := range []string{"infra", "infra/" + id, "infra/" + id + "/documents", "knowledge", "knowledge/" + id, "parts", "parts/" + id} {
		if m := e.lib(p, 403); m["error"] != "app_no_permission" {
			t.Errorf("%s: %v", p, m)
		}
	}
	e.allow("infrastructure.view", "ms.view", "inventory.view")
	areas = e.lib("me", 200)["areas"].(map[string]any)
	if areas["infra"] != true || areas["knowledge"] != true || areas["parts"] != true || areas["equipment"] != false {
		t.Errorf("mit Rechten: %v", areas)
	}
	for _, p := range []string{"infra/x", "infra/" + e.uid, "knowledge/" + e.uid, "parts/" + e.uid, "files/" + e.uid, "files/x"} {
		e.lib(p, 404)
	}
	if rec := e.call("GET", "/api/app/v1/infra", nil, e.key, "", "1.4.0"); rec.Code != 401 {
		t.Errorf("ohne Anmeldung: %d", rec.Code)
	}
}

func TestAppLibraryInfra(t *testing.T) {
	e := newAppLibraryEnv(t, "infrastructure.view")
	deptA, deptB := e.dept("LA"), e.dept("LB")
	own := e.atEnv.infra("Eigen ", deptA, "")
	foreign := e.atEnv.infra("Fremd ", deptB, "")
	below := e.atEnv.infra("Darunter ", deptA, foreign)
	e.exec(`UPDATE infrastructure SET manufacturer = 'Bosch', location = 'Halle 3' WHERE id = $1::uuid`, own)
	docOwn, docForeign, docBelow := e.upload("infrastructure", own, "anleitung.pdf"), e.upload("infrastructure", foreign, "fremd.pdf"), e.upload("infrastructure", below, "unten.pdf")
	fault := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ($1, 'x', 'high', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, e.title("Leck"), own, e.other)
	docFault := e.upload("fault", fault, "leck.jpg")
	e.deptUser(deptA)

	list := e.lib("infra", 200)
	if got := e.libNames(list["items"], "name"); !strings.Contains(got, "Eigen") || !strings.Contains(got, "Darunter") || strings.Contains(got, "Fremd") {
		t.Errorf("liste: %q", got)
	}
	for _, it := range list["items"].([]any) {
		if x := it.(map[string]any); x["id"] == below && x["parent"] != "" {
			t.Errorf("Elternkennung einer fremden Anlage verraten: %v", x)
		}
	}
	d := e.lib("infra/"+own, 200)
	fields := fmt.Sprint(d["fields"])
	if !strings.HasPrefix(d["name"].(string), "Eigen") || !strings.Contains(fields, "Bosch") || !strings.Contains(fields, "Halle 3") {
		t.Errorf("stammdaten: %v", d)
	}
	e.lib("infra/"+foreign, 404)
	e.lib("infra/"+foreign+"/documents", 404)
	if p := fmt.Sprint(e.lib("infra/"+below, 200)["path"]); strings.Contains(p, "Fremd") {
		t.Errorf("pfad nennt fremde Anlage: %q", p)
	}

	docs := fmt.Sprint(e.lib("infra/"+own+"/documents", 200))
	if !strings.Contains(docs, docOwn) || !strings.Contains(docs, docFault) {
		t.Errorf("dokumente: %s", docs)
	}
	for id, want := range map[string]int{docOwn: 200, docFault: 200, docBelow: 200, docForeign: 404} {
		code, body := e.file(id)
		if code != want || (code == 200 && !strings.HasPrefix(body, "inhalt ")) {
			t.Errorf("datei %s: %d %q", id, code, body)
		}
	}
	// Gerät ohne Störungen: Dateien daran fehlen und lassen sich auch nicht direkt holen
	e.exec(`UPDATE app_devices SET allowed_types = '{ticket}' WHERE id = $1::uuid`, e.devID)
	appDeviceCache.forget(e.devID)
	if docs = fmt.Sprint(e.lib("infra/"+own+"/documents", 200)); strings.Contains(docs, docFault) || !strings.Contains(docs, docOwn) {
		t.Errorf("ohne Störungen: %s", docs)
	}
	if code, _ := e.file(docFault); code != 404 {
		t.Errorf("Datei einer gesperrten Vorgangsart: %d", code)
	}
	// fehlt die Datei auf der Platte: nicht gefunden
	e.must(os.RemoveAll(filepath.Join(attachments.UploadDir, "infrastructure", own)))
	if code, _ := e.file(docOwn); code != 404 {
		t.Errorf("fehlende Datei: %d", code)
	}
	old := appInfraMax
	appInfraMax = 1
	t.Cleanup(func() { appInfraMax = old })
	if m := e.lib("infra", 200); m["truncated"] != true || len(m["items"].([]any)) != 1 {
		t.Errorf("grenze: %v", m["truncated"])
	}
}

func TestAppLibraryObligationFiles(t *testing.T) {
	e := newAppLibraryEnv(t, "infrastructure.view")
	ob := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status) VALUES ($1::uuid, 'inspection', 'TÜV', '') RETURNING id::text`, e.infra)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE id = $1::uuid`, ob)
	})
	dir := filepath.Join(attachments.UploadDir, "obligation", ob)
	e.must(os.MkdirAll(dir, 0o755))
	e.must(os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("inhalt tuev"), 0o644))
	f := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
		VALUES ('obligation', $1::uuid, 'tuev.pdf', $2, 'application/pdf', 11, $3::uuid) RETURNING id::text`, ob, "obligation/"+ob+"/a.pdf", e.other)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = $1::uuid`, f) })
	sees := strings.Contains(fmt.Sprint(e.lib("infra/"+e.infra, 200)["records"]), f)
	code, body := e.file(f)
	if !sees || code != 200 || body != "inhalt tuev" {
		t.Errorf("mit Sicht: gelistet %v, %d %q", sees, code, body)
	}
	e.deny("infrastructure.view")
	if code, _ := e.file(f); code != 404 {
		t.Errorf("ohne Sicht auf die Anlage: %d", code)
	}
}

func TestAppLibraryKnowledge(t *testing.T) {
	e := newAppLibraryEnv(t, "ms.view", "ms.edit") // auch Redakteure sehen in der App nur Gültiges
	doc := func(no string) string {
		id := e.id(`INSERT INTO ms_documents (doc_no, doc_type, system_id, title, read_scope, created_by, owner_id)
			SELECT $1, 'handbook', (SELECT id FROM ms_systems ORDER BY sort_order LIMIT 1), $2, 'all', $3::uuid, $3::uuid RETURNING id::text`,
			no+e.sfx, no+" "+e.sfx, e.other)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `UPDATE ms_documents SET released_version_id = NULL WHERE id = $1::uuid`, id)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM ms_documents WHERE id = $1::uuid`, id)
		})
		return id
	}
	rel, draft := doc("Frei"), doc("Entwurf")
	v := e.id(`INSERT INTO ms_document_versions (document_id, version, status, title, content, released_at) VALUES ($1::uuid, 1, 'released', 'x', '## Zweck', now()) RETURNING id::text`, rel)
	e.exec(`UPDATE ms_documents SET released_version_id = $2::uuid WHERE id = $1::uuid`, rel, v)
	e.exec(`INSERT INTO ms_document_versions (document_id, version, status, title, content) VALUES ($1::uuid, 2, 'draft', 'x', 'GEHEIM')`, rel)
	e.exec(`INSERT INTO ms_document_versions (document_id, version, status, title) VALUES ($1::uuid, 1, 'draft', 'x')`, draft)
	fRel, fDraft := e.upload("ms_document", rel, "frei.pdf"), e.upload("ms_document", draft, "entwurf.pdf")

	if got := e.libNames(e.lib("knowledge", 200)["items"], "title"); got != "Frei" {
		t.Errorf("liste: %q", got)
	}
	d := e.lib("knowledge/"+rel, 200)
	if d["content"] != "## Zweck" || !strings.Contains(fmt.Sprint(d["files"]), fRel) {
		t.Errorf("dokument: %v", d)
	}
	e.lib("knowledge/"+draft, 404)
	if code, _ := e.file(fRel); code != 200 {
		t.Errorf("datei: %d", code)
	}
	if code, _ := e.file(fDraft); code != 404 {
		t.Errorf("datei am Entwurf: %d", code)
	}
}

func TestAppLibraryParts(t *testing.T) {
	e := newAppLibraryEnv(t, "inventory.view")
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, category, created_by)
		VALUES ('LP-'||$1::text, 'Dichtung '||$1::text, 'Stück', 2, 5, 'Hydraulik', $2::uuid) RETURNING id::text`, e.sfx, e.other)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part) })
	f := e.upload("inventory", part, "blatt.pdf")
	if got := e.libNames(e.lib("parts?q=LP-"+e.sfx, 200)["items"], "name"); got != "Dichtung" {
		t.Errorf("suche: %q", got)
	}
	if got := e.libNames(e.lib("parts?q=gibtesnicht"+e.sfx, 200)["items"], "name"); got != "" {
		t.Errorf("suche ohne Treffer: %q", got)
	}
	d := e.lib("parts/"+part, 200)
	if d["stock"] != "2" || !strings.Contains(fmt.Sprint(d["fields"]), "Hydraulik") || !strings.Contains(fmt.Sprint(d["files"]), f) {
		t.Errorf("teil: %v", d)
	}
	if code, body := e.file(f); code != 200 || body != "inhalt blatt.pdf" {
		t.Errorf("datei: %d %q", code, body)
	}
	e.deny(inventoryPagePerms...)
	e.h.uploads.cache = nil // die Sicht gilt je Server höchstens 30 s weiter (uploadsSightTTL)
	if code, _ := e.file(f); code != 404 {
		t.Errorf("datei ohne Lagerrecht: %d", code)
	}
}
