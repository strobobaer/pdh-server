//go:build integration

// Prüfbefunde zum Firmenkopf (0.82.422). Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Letterhead ./internal/web/
package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Der bisherige Editor (gesperrte Vorlagen, mehrere Master, Ableitungen) bietet die Wahl an und speichert sie.
func TestLetterheadChoiceInOldEditor(t *testing.T) {
	e := newProtoEnv(t)
	editor := e.person("lhedit", "", permFormsView, permFormsCreate)
	e.warm()
	e.h.StartDocuments(e.ctx)
	e.must(os.Chdir(e.cwd + "/../.."))
	router := docRouter(e)
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, e.req(editor, method, path, form))
		return rec
	}
	store := e.h.docStore()
	_, baseRev, err := store.Effective(e.ctx, e.pool, document.KindProtocolMaintenance)
	e.must(err)
	def := baseRev.Def
	dep := e.dept("LH ")
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance), Name: "Kopfwahl " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: dep, OwnerID: editor}
	tx, err := e.h.db.Begin(e.ctx)
	e.must(err)
	e.must(store.Create(e.ctx, tx, doc, def, document.Actor{ID: editor, Name: "Editor"}))
	e.must(tx.Commit(e.ctx))
	path := "/documents/" + doc.ID + "/revisions/1/edit"
	save := func(extra url.Values) document.Definition {
		t.Helper()
		page := do("GET", path+"?alt=1", nil)
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `name="head_mode"`) || !strings.Contains(page.Body.String(), `name="foot_mode"`) {
			t.Fatalf("Editor ohne Wahl für Kopf und Fuß: HTTP %d %s", page.Code, page.Header().Get("Location"))
		}
		_, rest, _ := strings.Cut(page.Body.String(), `name="edited" value="`)
		edited, _, _ := strings.Cut(rest, `"`)
		form := url.Values{"teil": {"inhalt"}, "seite": {"0"}, "edited": {html.UnescapeString(edited)}, "n": {"0"},
			"margin": {"15"}, "header_h": {"29"}, "footer_h": {"9"}}
		for k, v := range extra {
			form[k] = v
		}
		if rec := do("POST", path, form); rec.Code != http.StatusSeeOther {
			t.Fatalf("speichern: %d %.300s", rec.Code, rec.Body.String())
		}
		rev, err := store.Revision(e.ctx, e.h.db, doc.ID, 1)
		e.must(err)
		return rev.Def
	}
	if got := save(url.Values{"head_mode": {"own"}, "foot_mode": {"none"}}); got.HeadMode != protocol.FrameOwn || got.FootMode != protocol.FrameNone {
		t.Fatalf("Wahl nicht gespeichert: %q %q", got.HeadMode, got.FootMode)
	}
	if got := save(url.Values{"head_mode": {"own"}, "foot_mode": {"own"}, "aktion": {"master_firmenkopf"}}); got.HeadMode != protocol.FrameCompany || got.FootMode != protocol.FrameCompany {
		t.Errorf("„Firmenkopf als Master“ stellt die Wahl nicht auf Firmenkopf: %q %q", got.HeadMode, got.FootMode)
	}
}

// Schichtplan: bei eingeschaltetem Rückfall trägt er den Firmenkopf; ist sein Dokument nicht lesbar, gibt es eine Meldung.
func TestLetterheadShiftPlanFallbackAndLoadError(t *testing.T) {
	e := newProtoEnv(t)
	uid := e.person("lhplan", "", "shifts.view")
	e.warm()
	e.h.StartDocuments(e.ctx)
	if f, err := e.h.shiftFrame(e.ctx, nil, true, uid); err != nil || f == nil || f.HeadMode != protocol.FrameCompany || f.FootMode != protocol.FrameCompany {
		t.Errorf("Rückfall: der Plan bekommt keinen Firmenkopf (%v, %v)", f, err)
	}
	get := func() int {
		rec := httptest.NewRecorder()
		e.h.PlannerShiftPDF(rec, e.req(uid, "GET", "/planner/pdf?from=2026-12-14", nil))
		return rec.Code
	}
	if code := get(); code != http.StatusOK {
		t.Fatalf("Plan: HTTP %d", code)
	}
	_, rev, err := e.h.docStore().Effective(e.ctx, e.pool, document.KindScheduleShift)
	e.must(err)
	var old string
	e.must(e.pool.QueryRow(e.ctx, `SELECT definition::text FROM document_revisions WHERE id = $1::uuid`, rev.ID).Scan(&old))
	set := func(def string) {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		e.must(err)
		defer tx.Rollback(bg) //nolint:errcheck // nach Commit wirkungslos
		_, err = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		e.must(err)
		_, err = tx.Exec(bg, `UPDATE document_revisions SET definition = $2::jsonb WHERE id = $1::uuid`, rev.ID, def)
		e.must(err)
		e.must(tx.Commit(bg))
	}
	set(`{"schema":"kaputt"}`)
	t.Cleanup(func() { set(old) })
	if code := get(); code != http.StatusInternalServerError {
		t.Errorf("unlesbares Dokument: HTTP %d, erwartet 500 statt stillem eingebautem Kopf", code)
	}
}
