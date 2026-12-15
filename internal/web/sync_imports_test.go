package web

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/extsync"
)

func TestPurgeTicksCountsDeletableAndValidTicks(t *testing.T) {
	res := &extsync.PurgeResult{Outcomes: []extsync.PurgeOutcome{
		{Item: extsync.PurgeItem{Kind: "ticket", ID: "a"}, Result: extsync.PurgeDeleted},
		{Item: extsync.PurgeItem{Kind: "ticket", ID: "b"}, Result: extsync.PurgeDeleted},
		{Item: extsync.PurgeItem{Kind: "ticket", ID: "c"}, Result: extsync.PurgeKept, Edited: []string{"Kommentar"}},
		{Item: extsync.PurgeItem{Kind: "ticket", ID: "d"}, Result: extsync.PurgeKept, Reason: extsync.KeepBooked},
	}}
	ticked, n := purgeTicks(res, []string{"c", "c", "d", "x"})
	if n != 3 || !ticked["c"] || ticked["d"] || ticked["x"] {
		t.Fatalf("n=%d ticked=%v", n, ticked)
	}
	if _, n := purgeTicks(res, nil); n != 2 {
		t.Fatalf("ohne Haken: %d", n)
	}
}


// previewFor führt die Vorschau aus und wartet auf das Ergebnis.
func previewFor(t *testing.T, h *Handler, id string) purgeJob {
	t.Helper()
	req := purgeRequest{ProfileID: id, Dry: true, Actor: purgeActor{UserID: pdhSystemUserID, Role: "admin", Name: "Test"}, Refetch: true}
	if err := h.purgeStart(req); err != nil {
		t.Fatal(err)
	}
	return waitPurge(t, h, id)
}

func TestSyncImportsRunNeedsFingerprintReasonAndNumber(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 3)
	run := func(form url.Values) *httptest.ResponseRecorder {
		return syncDo(h.SyncImportsRunWeb, "POST", "/sync/imports/"+id+"/run", id, form, true)
	}
	// ohne Vorschau
	if w := run(url.Values{"fp": {"x"}}); w.Code != 409 {
		t.Fatalf("ohne Vorschau: %d", w.Code)
	}
	prev := previewFor(t, h, id)
	good := func() url.Values {
		return url.Values{"fp": {prev.Fingerprint}, "reason": {"Fehlimport"}, "confirm": {"3"}}
	}
	f := good()
	f.Set("fp", "falsch")
	if w := run(f); w.Code != 409 {
		t.Fatalf("falscher Fingerabdruck: %d", w.Code)
	}
	f = good()
	f.Set("reason", " ")
	if w := run(f); w.Code != 400 || !strings.Contains(w.Header().Get("X-PDH-Error"), "Grund") {
		t.Fatalf("ohne Grund: %d %q", w.Code, w.Header().Get("X-PDH-Error"))
	}
	f = good()
	f.Set("confirm", "2")
	if w := run(f); w.Code != 400 || !strings.Contains(w.Header().Get("X-PDH-Error"), "Zahl") {
		t.Fatalf("falsche Zahl: %d", w.Code)
	}
	if n := countImports(t, h, id); n != 3 {
		t.Fatalf("nach Ablehnungen gelöscht: %d", n)
	}
	if w := run(good()); w.Code != 200 {
		t.Fatalf("richtig: %d %s", w.Code, w.Body.String())
	}
	waitPurge(t, h, id)
	if n := countImports(t, h, id); n != 0 {
		t.Fatalf("übrig: %d", n)
	}
}

func TestSyncImportsTemplatesRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	over := renderPage(t, tmpl, "sync_imports", SyncImportsPageData{
		Rows: []syncImportsRow{
			{ProfileID: "p1", Name: "Störmeldungen", CanManage: true, Total: 3, Kinds: []syncImportsKind{{Kind: "ticket", Label: "Ticket", Open: 3}}},
			{ProfileID: "p2", Name: "Altprofil", Gone: true, CanManage: true, Total: 1, Kinds: []syncImportsKind{{Kind: "fault", Label: "Störung", Done: 1}}},
		},
		Purges: []syncPurgeRow{{ID: "x1", ProfileID: "p1", ProfileName: "Störmeldungen", State: "fertig", Deleted: 3}},
	})
	for _, want := range []string{"/sync/imports/p1", "/sync/imports/orphan/p2", "/sync/imports/protocol/x1/csv"} {
		if !strings.Contains(over, want) {
			t.Errorf("Übersicht enthält %q nicht", want)
		}
	}
	prof := renderPage(t, tmpl, "sync_imports_profile", SyncImportsProfileData{
		ProfileID: "p1", Name: "Störmeldungen", Base: "/sync/imports/p1",
		Status: &SyncPurgeView{Base: "/sync/imports/p1", ProfileID: "p1", Has: true, Dry: true, Finished: true, DeleteTotal: 2, Fingerprint: "fp1",
			Edited: []syncPurgeItemRow{{ID: "e1", Kind: "ticket", Title: "Von Hand geändert", Tickable: true}}},
	})
	for _, want := range []string{"pdh-purge.js", "fp1", `value="e1"`, "Von Hand geändert"} {
		if !strings.Contains(prof, want) {
			t.Errorf("Profilseite enthält %q nicht", want)
		}
	}
}

func TestSyncImportsProtocolCSV(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 2)
	runPurge(t, h, id, nil)
	last := lastPurge(t, h, id)
	req := httptest.NewRequest("GET", "/sync/imports/protocol/"+last.ID+"/csv", nil)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("pid", last.ID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.SyncImportsProtocolCSV(w, req)
	body := strings.TrimPrefix(w.Body.String(), "\ufeff")
	if w.Code != 200 || !strings.HasPrefix(body, "Art;Kennung;Fremdschlüssel;Titel;Anlage;Ergebnis;Grund") {
		t.Fatalf("CSV %d: %q", w.Code, body)
	}
	if strings.Count(body, "gelöscht") != 2 {
		t.Fatalf("Zeilen: %q", body)
	}
}

func TestSyncProfileShowsImportCard(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: "p1", Name: "Prof"}
	with := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "test", CanEdit: true, CanDelete: true, ImportCount: 7, Test: &SyncTestView{}})
	for _, want := range []string{`href="/sync/imports/p1"`, "Es gibt noch 7 Vorgänge aus diesem Profil"} {
		if !strings.Contains(with, want) {
			t.Errorf("fehlt: %q", want)
		}
	}
	without := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "test", CanEdit: true, CanDelete: true, Test: &SyncTestView{}})
	if strings.Contains(without, "/sync/imports/p1") || strings.Contains(without, "Vorgänge aus diesem Profil") {
		t.Error("Karte ohne Importe sichtbar")
	}
}

func TestProfileImportCountMatchesSelection(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 4)
	if n := h.profileImportCount(context.Background(), id); n != 4 {
		t.Fatalf("Zahl %d", n)
	}
}
