//go:build integration

package web

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
)

// „Dokument löschen“ steht im neuen Rahmen im Menüband, mit denselben Rechten wie bisher; ein freigegebenes ist grau.
func TestDocumentDeleteFromRibbon(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	author := e.person("dda", "", append(flowPerms(), "forms.admin")...)
	second := e.person("dds", "", flowPerms()...)
	reader := e.person("ddr", "", "design.view", "forms.view")
	dA := e.id(`INSERT INTO departments (name) VALUES ('Löschen A ' || $1) RETURNING id::text`, e.sfx)
	dB := e.id(`INSERT INTO departments (name) VALUES ('Löschen B ' || $1) RETURNING id::text`, e.sfx)
	own, foreign := e.person("ddo", "", "design.view", "forms.view"), e.person("ddf", "", "design.view", "forms.view")
	e.grant(own, "forms.admin", dA, true)
	e.grant(foreign, "forms.admin", dB, true)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id IN ($1::uuid, $2::uuid)`, author, reader)
	e.warm()
	do := flowRouter(e)
	id := e.flowDoc(author)
	post := `action="/documents/` + id + `/delete`
	for name, target := range map[string]string{"Dokumentseite": "/documents/" + id, "Arbeitsplatz": "/design?art=" + string(document.KindFormWork) + "&doc=" + id} {
		if w := do(author, "GET", target, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), post) || !strings.Contains(w.Body.String(), "data-ribbon-confirm=") {
			t.Errorf("%s: Löschen im Menüband fehlt (%d)", name, w.Code)
		}
		if w := do(reader, "GET", target, nil); strings.Contains(w.Body.String(), post) {
			t.Errorf("%s: Löschen ohne Recht angeboten", name)
		}
	}
	do(reader, "POST", "/documents/"+id+"/delete?back=design", url.Values{})
	if e.revState(id, 1) == "" {
		t.Fatal("ohne Recht gelöscht")
	}
	w := do(author, "POST", "/documents/"+id+"/delete?back=design", url.Values{})
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/design?") || !strings.Contains(loc, "msg=") || e.revState(id, 1) != "" {
		t.Errorf("löschen: %d %s", w.Code, loc)
	}

	// Dokument einer Abteilung: der Formular-Administrator einer anderen Abteilung löscht es nicht, der eigene schon.
	dep := e.flowDoc(author)
	e.exec(`UPDATE documents SET scope = 'department', department_id = $2::uuid WHERE id = $1::uuid`, dep, dA)
	do(foreign, "POST", "/documents/"+dep+"/delete", url.Values{})
	if e.revState(dep, 1) == "" {
		t.Fatal("Formular-Administrator einer fremden Abteilung hat gelöscht")
	}
	do(own, "POST", "/documents/"+dep+"/delete", url.Values{})
	if e.revState(dep, 1) != "" {
		t.Error("Formular-Administrator der Abteilung kann nicht löschen")
	}

	// Gleichzeitig eingereicht: das Löschen wartet auf die andere Transaktion und wird dann abgewiesen.
	race := e.flowDoc(author)
	e.exec(`UPDATE documents SET name = name || ' gleichzeitig' WHERE id = $1::uuid`, race)
	tx, err := e.h.db.Begin(context.Background())
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(context.Background(), `UPDATE document_revisions SET state = 'review', fingerprint = repeat('a', 64) WHERE document_id = $1::uuid`, race)
	e.must(err)
	done := make(chan struct{})
	go func() { do(author, "POST", "/documents/"+race+"/delete", url.Values{}); close(done) }()
	select {
	case <-done:
		t.Error("Löschen hat nicht auf die laufende Transaktion gewartet")
	case <-time.After(700 * time.Millisecond):
	}
	e.must(tx.Commit(context.Background()))
	<-done
	if st := e.revState(race, 1); st != "review" {
		t.Errorf("gleichzeitig eingereicht und trotzdem gelöscht: %q", st)
	}

	rel := e.flowDoc(author)
	do(author, "POST", "/documents/"+rel+"/revisions/1/submit", url.Values{})
	do(second, "POST", "/documents/"+rel+"/revisions/1/release", url.Values{"fp": {e.revFP(rel, 1)}})
	if e.revState(rel, 1) != document.StateReleased {
		t.Fatal("nicht freigegeben")
	}
	if b := do(author, "GET", "/documents/"+rel, nil).Body.String(); strings.Contains(b, `action="/documents/`+rel+`/delete`) || !strings.Contains(b, "Dokument löschen – Dieses Dokument kann nicht") {
		t.Error("freigegebenes Dokument: Taste nicht grau mit Grund")
	}
}

// Arbeitsschein: Datum statt „vor 17d“, kein interner Pfad – in Word und Excel (das PDF nimmt dieselben Daten).
func TestWorkOrderPrintsDateNotAge(t *testing.T) {
	e := newGaugeEnv(t)
	uid := e.person("wod", "tickets.view@"+e.dA, "infrastructure.view@"+e.dA, "forms.print@"+e.dA)
	infra := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "ScheinAnlage "+e.sfx)
	e.exec(`UPDATE infrastructure SET department_id = $1::uuid WHERE id = $2::uuid`, e.dA, infra)
	tk := e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, created_at)
		VALUES ($1, $2, 'medium', 'open', $3::uuid, $4::uuid, '2026-12-11 12:00+01') RETURNING id::text`,
		"ScheinTicket "+e.sfx, "Uplink: Halle\n/it/"+infra+"\n\nBitte prüfen", uid, infra)
	for kind, part := range map[string]string{"word": "word/document.xml", "excel": ""} {
		w := e.serve("/forms/arbeitsschein/{kind}/{id}", e.h.FormWorkOrderWeb, e.req("GET", "/forms/arbeitsschein/ticket/"+tk+"?datei="+kind, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d %s", kind, w.Code, w.Body.String())
		}
		zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var all strings.Builder
		for _, f := range zr.File {
			if part != "" && f.Name != part || !strings.HasSuffix(f.Name, ".xml") {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(&all, rc)
			rc.Close()
		}
		out := all.String()
		date := "11.12.2026"
		if kind == "excel" {
			date = "<v>46367</v>" // Excel rechnet mit Tagen: derselbe Tag als echtes Datum
		}
		for _, want := range []string{date, "Bitte prüfen"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: %q fehlt", kind, want)
			}
		}
		for _, bad := range []string{"vor ", "/it/"} {
			if i := strings.Index(out, bad); i >= 0 {
				t.Errorf("%s: %q gedruckt: …%s…", kind, bad, out[max(0, i-60):min(len(out), i+60)])
			}
		}
	}
}

// Neue „Eigene Folie“: ausgeschaltet angelegt, sie läuft auf keinem Bildschirm.
func TestNewOwnSlideStartsInactive(t *testing.T) {
	e := newProtoEnv(t)
	e.must(os.Chdir(e.cwd + "/../.."))
	uid := e.person("sln", "", "design.view", "design.edit", "forms.slides")
	e.warm()
	title := "Folie " + e.sfx
	w := httptest.NewRecorder()
	e.h.DesignSlideNew(w, e.req(uid, "POST", "/design/slides/new", url.Values{"title": {title}, "template": {"title"}}))
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "note=neu") {
		t.Fatalf("anlegen: %d %s %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	e.flowCleanup(e.id(`SELECT document_id::text FROM terminal_slides WHERE title = $1`, title))
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM terminal_slides WHERE title = $1`, title) })
	if on := e.id(`SELECT active::text FROM terminal_slides WHERE title = $1`, title); on != "false" {
		t.Errorf("neue Folie ist aktiv: %s", on)
	}
}
