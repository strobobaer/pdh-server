//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/checklists"
)

// Rechte an /api/v1/checklists (altes Checklisten-Modul): vorher genügte die Anmeldung.

// clEnv: Schnittstelle mit denselben Prüfungen in derselben Reihenfolge wie in cmd/server/main.go.
func clEnv(t *testing.T) *matEnv {
	e := newMatEnv(t)
	e.h.checks = checklists.NewService(checklists.NewRepository(e.pool))
	rt := chi.NewRouter()
	rt.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	rt.Route("/api/v1", func(r chi.Router) {
		r.Use(e.h.APIDepartmentScope)
		r.Mount("/checklists", checklists.NewHandler(e.h.checks).Routes(matSecret))
	})
	e.srv = rt
	return e
}

// clList: Vorlage mit einem Punkt.
func (e *matEnv) clList(name string) (list, item string) {
	e.t.Helper()
	list = e.id(`INSERT INTO maintenance_checklists (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, name, e.admin)
	item = e.id(`INSERT INTO checklist_items (checklist_id, item_type, label) VALUES ($1::uuid, 'text', 'Punkt') RETURNING id::text`, list)
	e.t.Cleanup(func() { e.exec(`DELETE FROM maintenance_checklists WHERE id = $1::uuid`, list) })
	return list, item
}

func TestChecklistsRightsTemplates(t *testing.T) {
	e := clEnv(t)
	const base = "/api/v1/checklists"
	list, _ := e.clList("CL Vorlage " + e.sfx)
	none, view, edit := e.person("clnone"), e.person("clview", "maintenance.view@"+e.dA), e.person("cledit", "maintenance.edit@"+e.dA)
	e.warm()
	name := "CL neu " + e.sfx
	e.t.Cleanup(func() { e.exec(`DELETE FROM maintenance_checklists WHERE name = $1`, name) })
	body := map[string]any{"name": name, "items": []any{}}
	count := func() (n int) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM maintenance_checklists WHERE name = $1`, name).Scan(&n))
		return n
	}

	// Anlegen: nur mit maintenance.edit, mit und ohne Schrägstrich am Ende
	for _, p := range []string{base, base + "/"} {
		e.want("anlegen ohne Recht "+p, e.as(none, "POST", p, body), http.StatusForbidden, "maintenance.edit")
		e.want("anlegen nur mit Ansicht "+p, e.as(view, "POST", p, body), http.StatusForbidden, "maintenance.edit")
	}
	if n := count(); n != 0 {
		t.Errorf("%d Vorlagen trotz Ablehnung angelegt", n)
	}
	e.want("anlegen", e.as(edit, "POST", base, body), http.StatusCreated, name)
	if n := count(); n != 1 {
		t.Errorf("%d Vorlagen angelegt, erwartet 1", n)
	}

	// Lesen: nur mit maintenance.view
	for _, p := range []string{base, base + "/", base + "/" + list} {
		w := e.as(none, "GET", p, nil)
		e.want("lesen ohne Recht "+p, w, http.StatusForbidden, "Kein Zugriff")
		if strings.Contains(w.Body.String(), "CL ") {
			t.Errorf("%s: Ablehnung nennt eine Vorlage: %s", p, w.Body.String())
		}
		e.want("lesen "+p, e.as(view, "GET", p, nil), http.StatusOK, "CL Vorlage "+e.sfx)
	}
	e.want("lesen ohne Anmeldung", matSend(e.srv, "", "GET", base, nil), http.StatusUnauthorized, "")
	e.want("anlegen ohne Anmeldung", matSend(e.srv, "", "POST", base, body), http.StatusUnauthorized, "")
}

func TestChecklistsRightsTaskLog(t *testing.T) {
	e := clEnv(t)
	k := matKinds[3]
	_, item := e.clList("CL Auftrag " + e.sfx)
	plantA := e.plant("CL-A ", e.dA)
	none, all := e.person("cllnone"), e.person("cllall", "maintenance.view", "maintenance.edit")
	viewA, viewB := e.person("cllva", "maintenance.view@"+e.dA), e.person("cllvb", "maintenance.view@"+e.dB)
	editA, editB := e.person("clled", "maintenance.edit@"+e.dA), e.person("clleb", "maintenance.edit@"+e.dB)
	involved := e.person("cllinv")
	e.warm()
	id := e.record(k, plantA, involved)
	logURL, logsURL := "/api/v1/checklists/task/"+id+"/log", "/api/v1/checklists/task/"+id+"/logs"
	entry := func(text string) map[string]any { return map[string]any{"item_id": item, "text_value": text} }
	stored := func() (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE((SELECT text_value FROM task_checklist_logs WHERE task_id = $1::uuid), '')`, id).Scan(&s))
		return s
	}

	// Protokoll schreiben: maintenance.edit in der Abteilung des Auftrags oder beteiligt
	for name, uid := range map[string]string{"ohne Recht": none, "nur Ansicht": viewA, "fremde Abteilung": editB} {
		e.want("schreiben "+name, e.as(uid, "POST", logURL, entry("CL-"+name)), http.StatusForbidden, "maintenance.edit")
	}
	if s := stored(); s != "" {
		t.Errorf("trotz Ablehnung gespeichert: %q", s)
	}
	for name, uid := range map[string]string{"eigene Abteilung": editA, "überall": all, "beteiligt": involved} {
		e.want("schreiben "+name, e.as(uid, "POST", logURL, entry("CL-"+name)), http.StatusOK, "gespeichert")
		if s := stored(); s != "CL-"+name {
			t.Errorf("schreiben %s: gespeichert %q", name, s)
		}
	}

	// Protokoll lesen: maintenance.view in der Abteilung des Auftrags oder beteiligt
	for name, uid := range map[string]string{"ohne Recht": none, "fremde Abteilung": viewB} {
		w := e.as(uid, "GET", logsURL, nil)
		e.want("lesen "+name, w, http.StatusForbidden, "Kein Zugriff")
		if strings.Contains(w.Body.String(), "CL-") {
			t.Errorf("lesen %s: Ablehnung nennt den Eintrag: %s", name, w.Body.String())
		}
	}
	for name, uid := range map[string]string{"eigene Abteilung": viewA, "überall": all, "beteiligt": involved} {
		e.want("lesen "+name, e.as(uid, "GET", logsURL, nil), http.StatusOK, "CL-")
	}

	// archiviert: lesen geht, schreiben nicht; ohne Recht bleibt es bei 403
	before := stored()
	e.exec(`UPDATE maintenance_tasks SET status = 'done', archived_at = now() WHERE id = $1::uuid`, id)
	for name, uid := range map[string]string{"überall": all, "beteiligt": involved, "eigene Abteilung": editA} {
		e.want("archiviert schreiben "+name, e.as(uid, "POST", logURL, entry("neu")), http.StatusLocked, "Archiviert")
	}
	e.want("archiviert schreiben ohne Recht", e.as(none, "POST", logURL, entry("neu")), http.StatusForbidden, "maintenance.edit")
	e.want("archiviert lesen", e.as(viewA, "GET", logsURL, nil), http.StatusOK, "CL-")
	if s := stored(); s != before {
		t.Errorf("archiviert geändert: %q → %q", before, s)
	}
}

// Abteilungssicht der Rolle (roles.department_id): wie an den übrigen Wegen der Wartung.
func TestChecklistsRightsRoleScope(t *testing.T) {
	e := clEnv(t)
	id := e.record(matKinds[3], e.plant("CL-S ", e.dB), "")
	uid := e.person("clscope", "maintenance.view")
	e.warm()
	logs := "/api/v1/checklists/task/" + id + "/logs"
	e.want("ohne Abteilungssperre", e.as(uid, "GET", logs, nil), http.StatusOK, "")
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'CL', 10, $2::uuid)`, e.role, e.dA)
	t.Cleanup(func() { e.exec(`DELETE FROM roles WHERE key = $1`, e.role) })
	e.want("mit Abteilungssperre", e.as(uid, "GET", logs, nil), http.StatusForbidden, "Kein Zugriff: andere Abteilung")
}

// Seite „Checklisten-Vorlagen“: Knopf und Formular nur mit maintenance.edit.
func TestChecklistsPageCreateButton(t *testing.T) {
	e := clEnv(t)
	e.clList("CL Seite " + e.sfx)
	wd, err := os.Getwd() // die Seite lädt ihre Vorlage relativ zum Arbeitsverzeichnis
	e.must(err)
	e.must(os.Chdir("../.."))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	page := func(uid string) string {
		e.t.Helper()
		w := httptest.NewRecorder()
		e.h.ChecklistsPage(w, e.req("GET", "/checklists", uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Seite: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	marks := []string{"Neue Vorlage", `id="builder"`, "saveChecklist", "/api/v1/checklists"}
	editor, viewer := e.person("clpe", "maintenance.edit@"+e.dA, "maintenance.view@"+e.dA), e.person("clpv", "maintenance.view")
	none := e.person("clpn", "maintenance.complete", "faults.view")
	e.warm()
	// ohne Ansichtsrecht keine Seite, wie an der Schnittstelle
	w := httptest.NewRecorder()
	e.h.ChecklistsPage(w, e.req("GET", "/checklists", none, nil))
	if s := w.Body.String(); w.Code != http.StatusForbidden || strings.Contains(s, "CL Seite") || !strings.Contains(s, "Keine Berechtigung") {
		t.Errorf("ohne Ansichtsrecht: %d %.200s", w.Code, s)
	}
	with, without := page(editor), page(viewer)
	for _, m := range marks {
		if !strings.Contains(with, m) {
			t.Errorf("mit Recht fehlt %q", m)
		}
		if strings.Contains(without, m) {
			t.Errorf("ohne Recht steht %q auf der Seite", m)
		}
	}
	for _, b := range []string{with, without} {
		if !strings.Contains(b, "CL Seite "+e.sfx) || !strings.Contains(b, "Feldtypen") {
			t.Error("Vorlagen bzw. Feldtypen fehlen auf der Seite")
		}
	}
}
