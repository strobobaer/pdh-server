package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94), Codex Runde 4 Teil b.

// B3: Schema und Tabelle der Vorlage kommen nur in der Form eines Bezeichners ins
// Aufrufprotokoll – ein Zellwert in diesen Feldern erscheint nur als Art und Länge.
func TestMCPSyncAuditArgsSourceIdent(t *testing.T) {
	for name, src := range map[string]string{
		"Tabelle mit Zellwert": `{"table":"Kunde: Müller-Geheim; 4711!","key_columns":["Nr"]}`,
		"Schema mit Zellwert":  `{"schema":"Geheim@Firma","table":"Meldungen","key_columns":["Nr"]}`,
		"zu lang":              `{"table":"` + strings.Repeat("G", 200) + `","key_columns":["Nr"]}`,
	} {
		raw := `{"spec":{"target_type":"ticket","source":` + src + `,"maps":[{"field":"title","column":"Titel"}]}}`
		out := string(mcpSyncAuditArgs(json.RawMessage(raw)))
		if strings.Contains(out, "Geheim") || strings.Contains(out, "GGGG") || strings.Contains(out, "4711") {
			t.Errorf("%s: Zellwert im Protokoll: %s", name, out)
		}
		if !strings.Contains(out, "Text, ") || !strings.Contains(out, "1 Zuordnungen") {
			t.Errorf("%s: Zusammenfassung fehlt: %s", name, out)
		}
	}
	// Auch Bezeichner stehen nur als Art und Länge im Protokoll (Codex Runde 5).
	out := string(mcpSyncAuditArgs(json.RawMessage(`{"template":{"target_type":"ticket","source":{"schema":"dbo","table":"[Meldungen alt]","key_columns":["Nr"]},"maps":[]}}`)))
	if strings.Contains(out, "Meldungen") || !strings.Contains(out, "(Text, 3 Zeichen).(Text, 15 Zeichen)") {
		t.Errorf("Bezeichner im Klartext oder Zusammenfassung fehlt: %s", out)
	}
	// Die Zusammenfassung selbst geht durch die Erlaubnisliste.
	if got := mcpSyncAuditSummary("(Vorlage: x; DROP)"); got != "…" {
		t.Errorf("Zusammenfassung nicht bereinigt: %q", got)
	}
	if got := mcpSyncAuditIdent("ab\ncd"); strings.Contains(got, "ab") {
		t.Errorf("Zeilenumbruch im Bezeichner: %q", got)
	}
}

// B1: sync_profile_draft auf ein vorhandenes Profil – ändert jemand die Zuordnungen,
// während die Vorlage gegen die Fremddatenbank geprüft wird, wird nichts gespeichert.
func TestMCPSyncDraftConflictOnStaleState(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-dfp " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	store := e.h.syncStore()

	inner := e.h.syncReaderHook
	var mu sync.Mutex
	calls := 0
	blocked := &blockSyncReader{entered: make(chan struct{}), gate: make(chan struct{})}
	e.h.syncReaderHook = func(ctx context.Context, connID string) (syncReader, extsync.Dialect, map[string]string, error) {
		rd, d, cfg, err := inner(ctx, connID)
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			blocked.syncReader = rd
			return blocked, d, cfg, err
		}
		return rd, d, cfg, err
	}
	spec := mcpSyncSpec()
	spec["maps"] = []any{map[string]any{"field": "title", "column": "Titel"}, map[string]any{"field": "priority", "column": "Prio"}}
	tl, _ := mcpLookup("sync_profile_draft")
	args, _ := json.Marshal(map[string]any{"profile_id": id, "spec": spec})
	type res struct {
		out   string
		isErr bool
	}
	first := make(chan res, 1)
	go func() {
		out, isErr := e.h.mcpCallTool(httptest.NewRequest("POST", "/mcp", nil), mcpToken{Scope: mcpScopeWrite, Prefix: "pdhmcp_TEST"}, tl, args)
		first <- res{out, isErr}
	}()
	select {
	case <-blocked.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("Aufruf kommt nicht bis zur Fremddatenbank")
	}
	// Inzwischen ändert eine Person die Zuordnung im PDH.
	maps, _ := store.ListMaps(ctx, id)
	changed := append([]extsync.FieldMap(nil), maps...)
	changed[0].Translate = map[string]string{"x": "y"}
	if err := store.ReplaceMaps(ctx, id, changed); err != nil {
		t.Fatal(err)
	}
	close(blocked.gate)
	r := <-first
	if !r.isErr || !strings.Contains(r.out, "inzwischen geändert") {
		t.Errorf("Vorlage mit altem Stand: %v %s", r.isErr, r.out)
	}
	if now, _ := store.ListMaps(ctx, id); len(now) != 1 || now[0].Translate["x"] != "y" {
		t.Errorf("Änderung der Person überschrieben: %+v", now)
	}

	// Direkt: ein veralteter Stand vom Aufrufer wird abgelehnt, der richtige geht.
	tpl, err := extsync.ParseTemplate([]byte(mcpMust(json.Marshal(spec))))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/mcp", nil)
	p, _ := store.GetProfile(ctx, id)
	lookups, _ := store.Lookups(ctx, id)
	now, _ := store.ListMaps(ctx, id)
	fp := extsync.ProfileFingerprint(p, lookups, now)
	stale := *p
	if _, err := e.h.syncApplyTemplateWith(ctx, req, &stale, tpl, syncApplyOpts{ExpectFingerprint: fp + "x"}); !errors.Is(err, extsync.ErrMapsChanged) {
		t.Errorf("veralteter Stand übernommen: %v", err)
	}
	ok := *p
	if _, err := e.h.syncApplyTemplateWith(ctx, req, &ok, tpl, syncApplyOpts{ExpectFingerprint: fp}); err != nil {
		t.Errorf("richtiger Stand: %v", err)
	}
	if got, _ := store.ListMaps(ctx, id); len(got) != 2 {
		t.Errorf("Vorlage nicht angewendet: %d Zuordnungen", len(got))
	}
	// Ein neues Profil braucht keinen Stand.
	np := &extsync.Profile{Name: fmt.Sprintf("zz-mcp-dfn %d", time.Now().UnixNano()), ConnectionID: e.connID, TargetType: "ticket"}
	if _, err := e.h.syncApplyTemplateWith(ctx, req, np, tpl, syncApplyOpts{}); err != nil {
		t.Errorf("neues Profil: %v", err)
	}
	// 0.82.104: Ein Vorgabewert mit einer Kategorie, die es hier nicht gibt, entfällt und steht im Ergebnis.
	tpl.Defaults = map[string]string{"category_id": "Gibt es nicht", "description": "bleibt"}
	nd := &extsync.Profile{Name: fmt.Sprintf("zz-mcp-dfd %d", time.Now().UnixNano()), ConnectionID: e.connID, TargetType: "ticket"}
	applied, err := e.h.syncApplyTemplateWith(ctx, req, nd, tpl, syncApplyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := store.GetProfile(ctx, applied.ProfileID); got == nil || got.Defaults["category_id"] != "" || got.Defaults["description"] != "bleibt" {
		t.Errorf("Vorgabewerte: %+v", got)
	}
	if !strings.Contains(strings.Join(applied.Unresolved, "|"), "Vorgabewert Kategorie → Gibt es nicht") {
		t.Errorf("Ergebnis: %v", applied.Unresolved)
	}
	// Die Nummer der Vorgabe kommt erst mit derselben Vorlage in die Liste: sie bleibt.
	catName := "Kat " + nd.Name
	if _, err := e.h.db.Exec(ctx, `INSERT INTO categories (name) VALUES ($1)`, catName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.h.db.Exec(context.Background(), `DELETE FROM categories WHERE name = $1`, catName) })
	tpl.Defaults = map[string]string{"category_id": "2"}
	tpl.MapEntries = []extsync.TemplateMapEntry{{Kind: extsync.KindCategory, ForeignKey: "2", Target: catName}}
	nl := &extsync.Profile{Name: fmt.Sprintf("zz-mcp-dfl %d", time.Now().UnixNano()), ConnectionID: e.connID, TargetType: "ticket"}
	if applied, err = e.h.syncApplyTemplateWith(ctx, req, nl, tpl, syncApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.GetProfile(ctx, applied.ProfileID); got == nil || got.Defaults["category_id"] != "2" || applied.Entries != 1 || len(applied.Unresolved) != 0 {
		t.Errorf("Vorgabe aus der Liste derselben Vorlage: %+v, %+v", got, applied)
	}
	// Ein Datenbankfehler beim Prüfen bricht ab und löscht die Vorgabe nicht.
	tpl.Defaults, tpl.MapEntries = map[string]string{"category_id": "Irgendwas"}, nil
	dead, cancel := context.WithCancel(ctx)
	cancel()
	for _, f := range extsync.Fields("ticket") {
		if f.Key != "category_id" {
			continue
		}
		if err := store.CheckRefDefault(dead, "", f, "Irgendwas"); err == nil || errors.Is(err, extsync.ErrRefDefault) {
			t.Errorf("Datenbankfehler gilt als unbekannter Wert: %v", err)
		}
		if err := store.CheckRefDefault(ctx, "", f, "Irgendwas "+nd.Name); !errors.Is(err, extsync.ErrRefDefault) {
			t.Errorf("unbekannter Wert: %v", err)
		}
	}
}
