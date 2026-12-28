//go:build integration

// Anhänge gelöschter Vorgänge aufräumen (0.82.488): wer darf, was gilt als verwaist, was beim Löschen bleibt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AttachCleanup ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
)

type acEnv struct {
	*atEnv
	h     *Handler
	admin *users.User
	dir   string // eigener Ordner unter uploads
}

func newACEnv(t *testing.T) *acEnv {
	e := &acEnv{atEnv: newATEnv(t)}
	h, u, _, _, _, _ := e.adminHome(t)
	e.adminMode("off")
	e.h, e.admin, e.dir = h, u, "zz-ac-"+e.sfx
	e.must(os.Chdir("../.."))
	full := filepath.Join(attachments.UploadDir, e.dir)
	e.must(os.MkdirAll(full, 0o755))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'attachment' AND created_by = $1::uuid`, u.ID)
		_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE replace(filepath, E'\\', '/') LIKE '%' || $1 || '/%'`, e.dir)
		_ = os.RemoveAll(full)
		_ = os.Remove(attachments.UploadDir) // nur wenn leer
		_ = os.Chdir("internal/web")
	})
	return e
}

// file: Datei unter uploads; gibt den gespeicherten Pfad zurück.
func (e *acEnv) file(name string) string {
	e.t.Helper()
	e.must(os.WriteFile(filepath.Join(attachments.UploadDir, e.dir, name), []byte("x"), 0o644))
	return e.dir + "/" + name
}

func (e *acEnv) there(name string) bool {
	_, err := os.Stat(filepath.Join(attachments.UploadDir, e.dir, name))
	return err == nil
}

// attach: Anhang von vor einer Woche an einem Vorgang, den es nicht gibt (ref "" = zufällige Kennung).
func (e *acEnv) attach(refType, ref, name, path string) string {
	e.t.Helper()
	return e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, size_bytes, created_by, created_at)
		VALUES ($1, COALESCE(NULLIF($2, '')::uuid, gen_random_uuid()), $3, $4, 2048, $5::uuid, now() - interval '7 days') RETURNING id::text`,
		refType, ref, name, path, e.admin.ID)
}

func (e *acEnv) exists(id string) bool {
	return e.id(`SELECT EXISTS (SELECT 1 FROM attachments WHERE id = $1::uuid)::text`, id) == "true"
}

func (e *acEnv) orphan(id string) bool {
	e.t.Helper()
	return e.id(attachCleanupSQL(true)+`SELECT EXISTS (SELECT 1 FROM orphan)::text`, id) == "true"
}

func (e *acEnv) call(u *users.User, ids ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	if ids == nil {
		e.h.AttachCleanupPage(w, sessionReq("GET", attachCleanupURL, u, nil))
	} else {
		e.h.AttachCleanupWeb(w, sessionReq("POST", attachCleanupURL, u, url.Values{"id": ids}))
	}
	return w
}

func (e *acEnv) ticket() string {
	return e.id(`INSERT INTO tickets (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "AC "+e.sfx, e.admin.ID)
}

func TestAttachCleanupWhatIsOrphaned(t *testing.T) {
	e := newACEnv(t)
	n := 0
	att := func(refType, ref string) string {
		n++
		return e.attach(refType, ref, "a.txt", e.dir+"/a"+string(rune('a'+n))+".txt")
	}
	for _, k := range attachCleanupKinds {
		if !e.orphan(att(k.Ref, "")) {
			t.Errorf("%s: gelöschter Vorgang nicht erkannt", k.Ref)
		}
	}
	tk := e.ticket()
	keep := map[string]string{
		"Vorgang gibt es":                       att("ticket", tk),
		"andere Art, gleiche Kennung":           att("fault", tk),
		"Anlage":                                att("infrastructure", ""),
		"Ersatzteil":                            att("inventory", ""),
		"Foto am Prüfpunkt":                     att("maint_check_result", ""),
		"unbekannte Art":                        att("zz-neu", ""),
		"Hilfe":                                 att("help", ""),
		"neu":                                   att("task", ""),
		"umgewandelt":                           att("ticket", ""),
		"Protokoll der Inventur":                att("task", ""),
		"Datei steht im Ersatzteil":             att("task", ""),
		"Protokoll eines Auftrags, den es gibt": att("task", ""),
	}
	e.exec(`UPDATE attachments SET created_at = now() WHERE id = $1::uuid`, keep["neu"])
	e.exec(`INSERT INTO record_moved (old_type, old_id, new_type, new_id) SELECT 'ticket', ref_id, 'fault', gen_random_uuid() FROM attachments WHERE id = $1::uuid`, keep["umgewandelt"])
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_moved WHERE old_id = (SELECT ref_id FROM attachments WHERE id = $1::uuid)`, keep["umgewandelt"])
	})
	if _, err := e.pool.Exec(e.ctx, `UPDATE attachments SET doc_kind = 'stocktake_x' WHERE id = $1::uuid`, keep["Protokoll der Inventur"]); err != nil {
		delete(keep, "Protokoll der Inventur") // festgeschrieben: lässt sich nicht nachstellen
	}
	part := e.id(`INSERT INTO spare_parts (name, part_number, description, created_by)
		SELECT 'AC ' || $1, 'AC-' || $1, 'Bild: /uploads/' || filepath, created_by FROM attachments WHERE id = $2::uuid RETURNING id::text`, e.sfx, keep["Datei steht im Ersatzteil"])
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part) })
	infra := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'building'::infra_type) RETURNING id::text`, "AC "+e.sfx)
	mt := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ($1, $2::uuid, now(), $3::uuid) RETURNING id::text`, "AC "+e.sfx, infra, e.admin.ID)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, mt)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, infra)
	})
	e.exec(`UPDATE attachments SET protocol_task_id = $2::uuid WHERE id = $1::uuid`, keep["Protokoll eines Auftrags, den es gibt"], mt)
	for name, id := range keep {
		if e.orphan(id) {
			t.Errorf("%s: gilt als verwaist", name)
		}
	}
}

func TestAttachCleanupDeletes(t *testing.T) {
	e := newACEnv(t)
	gone := e.attach("ticket", "", "weg.txt", e.file("weg.txt"))
	// zwei Zeilen, eine Datei – einmal mit altem Schrägstrich
	shared := e.attach("task", "", "geteilt.txt", e.file("geteilt.txt"))
	tk := e.ticket()
	other := e.attach("ticket", tk, "geteilt.txt", strings.ReplaceAll(e.dir+"/geteilt.txt", "/", `\`))
	// beim Anzeigen verwaist, beim Löschen nicht mehr
	back := e.attach("ticket", "", "zurueck.txt", e.file("zurueck.txt"))
	rest := e.attach("project", "", "bleibt.txt", e.file("bleibt.txt"))

	body := e.call(e.admin).Body.String()
	for _, want := range []string{"weg.txt", "geteilt.txt", "zurueck.txt", "bleibt.txt", "Projekt", "2 KB", `data-pdh-confirm=`} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	if strings.Contains(body, other) {
		t.Error("Anhang eines vorhandenen Vorgangs in der Liste")
	}
	e.exec(`INSERT INTO tickets (id, title, created_by) SELECT ref_id, 'AC zurück', $2::uuid FROM attachments WHERE id = $1::uuid`, back, e.admin.ID)

	w := e.call(e.admin, gone, shared, back, other, gone)
	loc, _ := url.QueryUnescape(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || !strings.Contains(loc, "msg=Gelöscht: 2 (4") || !strings.Contains(loc, "Nicht gelöscht: 2 ") {
		t.Fatalf("Löschen: %d %s", w.Code, loc)
	}
	for name, c := range map[string]struct {
		id        string
		row, file bool
	}{"weg.txt": {gone, false, false}, "geteilt.txt": {shared, false, true}, "zurueck.txt": {back, true, true}, "bleibt.txt": {rest, true, true}} {
		if e.exists(c.id) != c.row || e.there(name) != c.file {
			t.Errorf("%s: Zeile %v, Datei %v", name, e.exists(c.id), e.there(name))
		}
	}
	if !e.exists(other) {
		t.Error("Anhang eines vorhandenen Vorgangs gelöscht")
	}
	if n := e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'attachment' AND action = 'attachment_cleanup' AND created_by = $1::uuid`, e.admin.ID); n != "2" {
		t.Errorf("Protokoll: %s Einträge", n)
	}
	if body = e.call(e.admin).Body.String(); !strings.Contains(body, "Zuletzt gelöscht") || !strings.Contains(body, "weg.txt (Ticket") {
		t.Error("Protokoll fehlt auf der Seite")
	}
	for _, bad := range [][]string{{}, {"x"}} {
		if w := e.call(e.admin, append([]string{}, bad...)...); w.Code == http.StatusSeeOther && !strings.Contains(w.Header().Get("Location"), "err=") {
			t.Errorf("%v angenommen", bad)
		}
	}
	e.h.SetMirror(MirrorInfo{On: true})
	if w := e.call(e.admin, rest); w.Code != http.StatusConflict || !e.exists(rest) {
		t.Errorf("am Spiegel: %d", w.Code)
	}
}

func TestAttachCleanupRights(t *testing.T) {
	e := newACEnv(t)
	id := e.attach("ticket", "", "recht.txt", e.file("recht.txt"))
	uid := e.user("acuser", "user", false)
	e.grant(uid, permAttachCleanup, "", true) // das Recht allein genügt nicht
	e.warm()
	widget := func(u *users.User) statData {
		t.Helper()
		v, err := loadStatAttachCleanup(e.h, adminActorCtx(sessionReq("GET", "/", u, nil), u), u.ID, WidgetInstance{}, nil)
		e.must(err)
		return v.(statData)
	}
	person := &users.User{ID: uid, Role: "user", Active: true}
	denied := func(name string, u *users.User) {
		t.Helper()
		if w := e.call(u); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "recht.txt") {
			t.Errorf("%s: Seite %d", name, w.Code)
		}
		if w := e.call(u, id); w.Code != http.StatusForbidden || !e.exists(id) {
			t.Errorf("%s: Löschen %d", name, w.Code)
		}
		if d := widget(u); d.Value != "–" || d.URL != "" {
			t.Errorf("%s: Widget %+v", name, d)
		}
	}
	denied("Person mit dem Recht", person)
	if w := e.call(e.admin); w.Code != http.StatusOK {
		t.Errorf("Administrator: %d", w.Code)
	}
	if d := widget(e.admin); d.Value == "–" || d.Value == "0" || d.URL != attachCleanupURL {
		t.Errorf("Administrator: Widget %+v", d)
	}
	e.adminMode("on")
	denied("Administrator mit Stammabteilung", e.admin)
}
