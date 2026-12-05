package web

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Rückmeldung „Maßnahmen als Kommentar übertragen“ ist an, die Kommentartabelle noch nicht
// eingerichtet: Zuordnungen lassen sich trotzdem speichern (die Kommentartabelle prüft ihr
// eigener Reiter, der Schreibversuch die Rückmeldung als Ganzes).
func TestSyncMapsSaveWithActionsFeedback(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	p := syncGet(t, h, id)
	p.Feedback = &extsync.Feedback{Actions: true}
	if err := h.syncStore().SaveProfile(context.Background(), p, ""); err != nil {
		t.Fatal(err)
	}
	loc := syncLocation(t, syncDo(h.SyncMapsWeb, "POST", "/sync/"+id+"/maps-web", id, url.Values{"col_title": {"Titel"}, "dir_title": {"herein"}}, false))
	if !strings.Contains(loc, "Zuordnungen gespeichert") {
		t.Fatalf("Zuordnungen mit Rückmeldung „Maßnahmen“: %s", loc)
	}
}

// Dasselbe für „Übernehmen“ beim KI-Zugang: Die Vorschläge werden nicht übergangen.
func TestMCPSyncApplyWithActionsFeedback(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-fb", "connection_id": e.connID, "spec": mcpSyncSpec()})
	id, _ := m["profile_id"].(string)
	p, err := e.h.syncStore().GetProfile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p.Feedback = &extsync.Feedback{Actions: true}
	if err := e.h.syncStore().SaveProfile(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	m = e.obj("sync_propose_maps", map[string]any{"profile_id": id, "apply": true})
	if maps, _ := e.h.syncStore().ListMaps(ctx, id); len(maps) < 3 || m["applied"] != true {
		t.Errorf("übernommen: %+v %v", maps, m)
	}
}
