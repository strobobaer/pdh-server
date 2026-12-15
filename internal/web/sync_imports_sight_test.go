package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/extsync"
	"pdh/internal/core/users"
)

// reqAs baut eine Anfrage einer angemeldeten Person (nur Kennung) mit der Profil-Kennung im Pfad.
func reqAs(method, path, userID string, form url.Values, params map[string]string) *http.Request {
	var req *http.Request
	if method == http.MethodPost {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("HX-Request", "true")
	rc := chi.NewRouteContext()
	for k, v := range params {
		rc.URLParams.Add(k, v)
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	ctx = context.WithValue(ctx, "user", &users.User{ID: userID, Role: "admin"}) //nolint:staticcheck
	return req.WithContext(ctx)
}

// Ausführen darf nur, wer die Vorschau erstellt hat.
func TestSyncImportsRunOnlyBySamePerson(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 2)
	alice, bob := pdhSystemUserID, "00000000-0000-4000-8000-0000000000b2"
	pw := httptest.NewRecorder()
	h.SyncImportsPreviewWeb(pw, reqAs("POST", "/sync/imports/"+id+"/preview", alice, url.Values{"kind": {"ticket"}}, map[string]string{"id": id}))
	prev := waitPurge(t, h, id)
	form := url.Values{"fp": {prev.Fingerprint}, "reason": {"Fehlimport"}, "confirm": {"2"}}
	w := httptest.NewRecorder()
	h.SyncImportsRunWeb(w, reqAs("POST", "/sync/imports/"+id+"/run", bob, form, map[string]string{"id": id}))
	if w.Code != 409 || countImports(t, h, id) != 2 {
		t.Fatalf("andere Person: %d, übrig %d", w.Code, countImports(t, h, id))
	}
	w = httptest.NewRecorder()
	h.SyncImportsRunWeb(w, reqAs("POST", "/sync/imports/"+id+"/run", alice, form, map[string]string{"id": id}))
	if w.Code != 200 {
		t.Fatalf("dieselbe Person: %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < 600; i++ {
		if j, _ := h.purgeJobs.get(id); !j.Dry && j.Finished {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if countImports(t, h, id) != 0 {
		j, _ := h.purgeJobs.get(id)
		t.Fatalf("nicht gelöscht: %+v", j.Err)
	}
}

func TestSyncImportsRunReasonTooLong(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 1)
	prev := previewFor(t, h, id)
	form := url.Values{"fp": {prev.Fingerprint}, "reason": {strings.Repeat("x", 301)}, "confirm": {"1"}}
	w := httptest.NewRecorder()
	h.SyncImportsRunWeb(w, reqAs("POST", "/sync/imports/"+id+"/run", "", form, map[string]string{"id": id}))
	if w.Code != 400 || countImports(t, h, id) != 1 {
		t.Fatalf("zu langer Grund: %d", w.Code)
	}
}

// Protokoll und CSV: nur mit sync.admin, nicht mit sync.view.
func TestSyncImportsProtocolNeedsAdmin(t *testing.T) {
	h, id := purgeTestHandler(t)
	seedImports(t, h, id, 1)
	runPurge(t, h, id, nil)
	last := lastPurge(t, h, id)
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permSyncView }
	w := httptest.NewRecorder()
	h.SyncImportsProtocolCSV(w, reqAs("GET", "/x", "", nil, map[string]string{"pid": last.ID}))
	if w.Code != 403 {
		t.Fatalf("nur sync.view: %d", w.Code)
	}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permSyncAdmin }
	h.purgeVisibleHook = func(purgeActor, extsync.PurgeItem) bool { return true }
	w = httptest.NewRecorder()
	h.SyncImportsProtocolCSV(w, reqAs("GET", "/x", "", nil, map[string]string{"pid": last.ID}))
	if w.Code != 200 {
		t.Fatalf("sync.admin: %d", w.Code)
	}
	// die Übersicht listet die Protokolle nur mit sync.admin
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permSyncView }
	_, purges, err := h.syncImportsOverview(reqAs("GET", "/sync/imports", "", nil, nil))
	if err != nil || len(purges) != 0 {
		t.Fatalf("Protokolle mit sync.view: %d %v", len(purges), err)
	}
}

// Person ohne Ansichtsrecht der Art: Vorgänge nur als Zahl, keine Titel, Anlagen, Fremdschlüssel.
func TestPurgeSightHidesDetails(t *testing.T) {
	e := newPurgePermEnv(t)
	ctx := context.Background()
	items := []extsync.PurgeItem{
		{Kind: extsync.RefTicket, ID: e.ticketA, Title: "Geheim A", Asset: "Anlage A", ForeignKey: extsync.EncodeKey([]string{"1"})},
		{Kind: extsync.RefTicket, ID: e.ticketB, Title: "Geheim B", Asset: "Anlage B", ForeignKey: extsync.EncodeKey([]string{"2"})},
	}
	// tickets.admin gilt nur in Abteilung A (und schließt dort das Ansehen ein): B ist nicht sichtbar
	v := e.h.purgeVisible(ctx, e.actor, items)
	if !v[e.ticketA] || v[e.ticketB] {
		t.Fatalf("Sicht je Abteilung: %v", v)
	}
	// Protokollzeilen: B verliert Titel, Anlage und Fremdschlüssel, A behält sie
	rows := []extsync.PurgeItemRow{
		{Kind: "ticket", RefID: e.ticketA, ForeignKey: "1", Title: "Geheim A", Asset: "Anlage A", Result: extsync.PurgeKept},
		{Kind: "ticket", RefID: e.ticketB, ForeignKey: "2", Title: "Geheim B", Asset: "Anlage B", Result: extsync.PurgeKept},
		{Kind: "ticket", RefID: "00000000-0000-4000-8000-0000000000c3", ForeignKey: "3", Title: "Gelöscht", Result: extsync.PurgeDeleted},
	}
	got := e.h.purgeProtocolForViewer(ctx, e.actor, rows)
	if got[0].Title != "Geheim A" || got[1].Title != "" || got[1].Asset != "" || got[1].ForeignKey != "" {
		t.Fatalf("Zeilen: %+v", got)
	}
	if got[2].Title != "Gelöscht" { // Ansichtsrecht der Art irgendwo
		t.Fatalf("gelöschte Zeile: %+v", got[2])
	}
	// kein Ansichtsrecht der Art irgendwo: auch gelöschte Zeilen anonym
	other := purgeActor{UserID: e.actor.UserID, Role: e.actor.Role}
	if _, err := e.h.db.Exec(ctx, `DELETE FROM role_permissions WHERE role_id IN (SELECT id FROM roles WHERE key = $1)
		AND permission_id = (SELECT id FROM permissions WHERE key = 'tickets.admin')`, e.actor.Role); err != nil {
		t.Fatal(err)
	}
	if err := e.h.rbac.RefreshCache(ctx); err != nil {
		t.Fatal(err)
	}
	got = e.h.purgeProtocolForViewer(ctx, other, rows)
	for _, g := range got {
		if g.Title != "" || g.ForeignKey != "" {
			t.Fatalf("ohne Sicht nicht anonym: %+v", g)
		}
	}
}

// Ankreuzen kann man nur, was man sehen darf.
func TestPurgeTicksOnlyVisible(t *testing.T) {
	res := &extsync.PurgeResult{Outcomes: []extsync.PurgeOutcome{
		{Item: extsync.PurgeItem{ID: "s"}, Result: extsync.PurgeKept, Edited: []string{"x"}},
		{Item: extsync.PurgeItem{ID: "u"}, Result: extsync.PurgeKept, Edited: []string{"x"}},
	}}
	ticked, n := purgeTicks(res, []string{"s", "u"}, map[string]bool{"s": true})
	if n != 1 || !ticked["s"] || ticked["u"] {
		t.Fatalf("n=%d %v", n, ticked)
	}
}
