package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94), Codex Runde 3 Teil c: Abteilung und Stand der
// Zuordnungen unter Zeilensperre prüfen, Vorlagen erst nach der Sichtbarkeit lesen.
// Mit Labor-Datenbank (PDH_TEST_DSN) und Attrappe der Fremddatenbank.

// mcpSyncTestDept legt eine Abteilung an (vor dem Löschen hängen Profile ab).
func mcpSyncTestDept(t *testing.T, h *Handler) string {
	t.Helper()
	ctx := context.Background()
	var d string
	if err := h.db.QueryRow(ctx, `INSERT INTO departments (name) VALUES ($1) RETURNING id::text`,
		"zz-mcp-abt "+time.Now().Format("150405.000000")).Scan(&d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = h.db.Exec(bg, `UPDATE sync_profiles SET department_id = NULL WHERE department_id = $1::uuid`, d)
		_, _ = h.db.Exec(bg, `DELETE FROM sync_templates WHERE department_id = $1::uuid`, d)
		_, _ = h.db.Exec(bg, `DELETE FROM departments WHERE id = $1::uuid`, d)
	})
	return d
}

// C1: Liegt das Profil beim Schreiben in einer anderen Abteilung als beim Prüfen der
// Rechte, wird nichts gespeichert – auch die alte Abteilung wird nicht zurückgeschrieben.
func TestMCPSyncDraftChecksDeptUnderLock(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-abt " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	before, err := e.h.syncStore().GetProfile(ctx, id) // Stand der Rechteprüfung: keine Abteilung
	if err != nil {
		t.Fatal(err)
	}
	// Inzwischen verschiebt jemand das Profil in eine andere Abteilung.
	dept := mcpSyncTestDept(t, e.h)
	if _, err := e.h.db.Exec(ctx, `UPDATE sync_profiles SET department_id = $2::uuid WHERE id = $1::uuid`, id, dept); err != nil {
		t.Fatal(err)
	}
	spec := mcpSyncSpec()
	spec["maps"] = []any{map[string]any{"field": "title", "column": "Titel"}, map[string]any{"field": "priority", "column": "Prio"}}
	tpl, err := extsync.ParseTemplate([]byte(mcpMust(json.Marshal(spec))))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/mcp", nil)
	orig := ""
	for name, opts := range map[string]syncApplyOpts{
		"geprüfte Abteilung übergeben": {DenyStates: []string{extsync.StateArmed}, DraftNote: "KI", ExpectDept: &orig},
		"Abteilung aus dem Profil":     {DenyStates: []string{extsync.StateArmed}, DraftNote: "KI"},
	} {
		p := *before
		if _, err := e.h.syncApplyTemplateWith(ctx, r, &p, tpl, opts); !errors.Is(err, extsync.ErrDeptConflict) {
			t.Errorf("%s: Profil in anderer Abteilung überschrieben: %v", name, err)
		}
	}
	p, _ := e.h.syncStore().GetProfile(ctx, id)
	maps, _ := e.h.syncStore().ListMaps(ctx, id)
	if p.DepartmentID == nil || *p.DepartmentID != dept || len(maps) != 1 {
		t.Errorf("Profil verändert: Abteilung %v, %d Zuordnungen", p.DepartmentID, len(maps))
	}
	// Mit der richtigen Abteilung geht es.
	p2 := *p
	if _, err := e.h.syncApplyTemplateWith(ctx, r, &p2, tpl, syncApplyOpts{ExpectDept: &dept}); err != nil {
		t.Errorf("richtige Abteilung: %v", err)
	}
	// Schreibhelfer direkt: auch „keine Abteilung“ erwartet, Profil liegt in einer.
	if err := e.h.syncStore().WriteProfile(ctx, extsync.ProfileWrite{ProfileID: id, SetMaps: true,
		Maps: []extsync.FieldMap{{PDHField: "title", ForeignColumn: "Titel", Direction: extsync.DirIn}}, CheckDept: true}); !errors.Is(err, extsync.ErrDeptConflict) {
		t.Errorf("WriteProfile ohne Abteilung erwartet: %v", err)
	}
	if maps, _ := e.h.syncStore().ListMaps(ctx, id); len(maps) != 2 {
		t.Errorf("WriteProfile hat trotz Konflikt geschrieben: %d Zuordnungen", len(maps))
	}
}

// C2: Übernehmen gilt nur für den gelesenen Stand – hat jemand die Zuordnungen
// inzwischen geändert, wird nichts gespeichert.
func TestMCPSyncProposeMapsConflictOnStaleState(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-fp " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)
	store := e.h.syncStore()
	p, _ := store.GetProfile(ctx, id)
	lookups, _ := store.Lookups(ctx, id)
	maps, _ := store.ListMaps(ctx, id)
	fp := extsync.ProfileFingerprint(p, lookups, maps)
	// Gleicher Stand: geht (und ändert die Prüfsumme nicht, wenn nichts anders ist).
	if err := store.WriteProfile(ctx, extsync.ProfileWrite{ProfileID: id, RequireState: extsync.StateDraft, ExpectFingerprint: fp}); err != nil {
		t.Fatalf("gleicher Stand: %v", err)
	}
	// Eine Person ändert die Zuordnung im PDH (Übersetzung) …
	changed := append([]extsync.FieldMap(nil), maps...)
	changed[0].Translate = map[string]string{"x": "y"}
	if err := store.ReplaceMaps(ctx, id, changed); err != nil {
		t.Fatal(err)
	}
	// … dann darf der alte Stand nichts überschreiben.
	if err := store.WriteProfile(ctx, extsync.ProfileWrite{ProfileID: id, SetMaps: true, Maps: maps,
		RequireState: extsync.StateDraft, ExpectFingerprint: fp}); !errors.Is(err, extsync.ErrMapsChanged) {
		t.Errorf("veralteter Stand übernommen: %v", err)
	}
	if now, _ := store.ListMaps(ctx, id); len(now) != 1 || now[0].Translate["x"] != "y" {
		t.Errorf("Änderung der Person überschrieben: %+v", now)
	}
	// Auch Nachschlagetabellen und Einrichtung des Profils zählen zum Stand.
	p.FilterSQL = "Nr > 1"
	if extsync.ProfileFingerprint(p, lookups, maps) == fp {
		t.Error("Filter zählt nicht zum Stand")
	}
	if extsync.ProfileFingerprint(p, append(lookups, extsync.Lookup{ForeignColumn: "Anlage"}), maps) == extsync.ProfileFingerprint(p, lookups, maps) {
		t.Error("Nachschlagetabellen zählen nicht zum Stand")
	}
}

// blockSyncReader hält Describe an, bis gate geschlossen ist.
type blockSyncReader struct {
	syncReader
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (b *blockSyncReader) Describe(ctx context.Context, schema, table string) (*extsync.TableInfo, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.gate
	return b.syncReader.Describe(ctx, schema, table)
}

// C2: zwei gleichzeitige sync_propose_maps(apply=true) – der zweite, der mit dem
// alten Stand schreiben will, bekommt den Konflikt statt die Zuordnungen des ersten
// zu löschen.
func TestMCPSyncProposeMapsParallel(t *testing.T) {
	e := newMCPSyncEnv(t)
	ctx := context.Background()
	m := e.obj("sync_profile_draft", map[string]any{"name": "zz-mcp-par " + time.Now().Format("150405.000000"), "connection_id": e.connID, "spec": mcpSyncSpec()})
	id := m["profile_id"].(string)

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
	tl, _ := mcpLookup("sync_propose_maps")
	args := []byte(fmt.Sprintf(`{"profile_id":%q,"apply":true}`, id))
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
		t.Fatal("erster Aufruf kommt nicht bis zur Fremddatenbank")
	}
	second := e.obj("sync_propose_maps", map[string]any{"profile_id": id, "apply": true})
	if second["applied"] != true {
		t.Fatalf("zweiter Aufruf: %v", second)
	}
	after, _ := e.h.syncStore().ListMaps(ctx, id)
	close(blocked.gate)
	r := <-first
	if !r.isErr || !strings.Contains(r.out, "inzwischen geändert") {
		t.Errorf("erster Aufruf mit altem Stand: %v %s", r.isErr, r.out)
	}
	if now, _ := e.h.syncStore().ListMaps(ctx, id); len(now) != len(after) || len(now) < 3 {
		t.Errorf("Zuordnungen des zweiten Aufrufs verloren: vorher %d, jetzt %d", len(after), len(now))
	}
}

// C3: Eine Vorlage wird erst gelesen, wenn die Person sie sehen darf; Fehler beim
// Lesen nennen weder Name noch Werte.
func TestSyncTemplateByIDChecksVisibilityBeforeParse(t *testing.T) {
	h, _ := syncTestHandler(t, false)
	ctx := context.Background()
	// Beschädigt: doppelte Nummer (der Fehler nennt die Nummer).
	payload := `{"target_type":"ticket","source":{"table":"Meldungen","key_columns":["Nr"]},"maps":[{"field":"title","column":"Titel"}],` +
		`"map_entries":[{"kind":"asset","foreign_key":"GEHEIM-NR-4711","target":"A"},{"kind":"asset","foreign_key":"GEHEIM-NR-4711","target":"B"}]}`
	var id string
	if err := h.db.QueryRow(ctx, `INSERT INTO sync_templates (name, payload, source) VALUES ($1, $2::jsonb, 'ui') RETURNING id::text`,
		"zz-geheimer-vorlagenname "+time.Now().Format("150405.000000"), payload).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = h.db.Exec(context.Background(), `DELETE FROM sync_templates WHERE id = $1::uuid`, id) })
	r := httptest.NewRequest("POST", "/mcp", nil)

	// Ohne Leserecht: „nicht gefunden“, ganz gleich, ob der Inhalt lesbar ist.
	h.hasPermHook = func(_ *http.Request, perm string) bool { return perm != permSyncView }
	if _, err := h.syncTemplateByID(ctx, r, id); !errors.Is(err, errSyncTemplateNotFound) {
		t.Errorf("fremde Vorlage: %v", err)
	}
	// Mit Leserecht: beschädigt, ohne Name und Werte.
	h.hasPermHook = func(*http.Request, string) bool { return true }
	_, err := h.syncTemplateByID(ctx, r, id)
	if !errors.Is(err, errSyncTemplateBroken) || strings.Contains(err.Error(), "geheim") || strings.Contains(err.Error(), "GEHEIM") {
		t.Errorf("beschädigte Vorlage: %v", err)
	}
	// Auch über das Werkzeug.
	args, _ := json.Marshal(map[string]any{"id": id})
	if _, err := h.mcpSyncTemplateGet(r, args); err == nil || strings.Contains(strings.ToLower(err.Error()), "geheim") {
		t.Errorf("sync_template_get: %v", err)
	}
	// Die Liste lässt sie aus.
	list, err := h.syncTemplates(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range list {
		if tpl.ID == id {
			t.Error("beschädigte Vorlage in der Liste")
		}
	}
}

// mcpBigTemplate: Vorlage mit 2000 Einträgen der Zuordnungslisten, Ziel je target Zeichen.
func mcpBigTemplate(t *testing.T, target int) *extsync.TemplatePayload {
	t.Helper()
	tpl, err := extsync.ParseTemplate([]byte(`{"target_type":"ticket","source":{"table":"Meldungen","key_columns":["Nr"]},"maps":[{"field":"title","column":"Titel"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for i := range extsync.TemplateMaxMapEntries {
		tpl.MapEntries = append(tpl.MapEntries, extsync.TemplateMapEntry{Kind: extsync.KindAsset,
			ForeignKey: fmt.Sprintf("N%05d", i), Target: strings.Repeat("x", target)})
	}
	if err := tpl.Validate(); err != nil {
		t.Fatal(err)
	}
	return tpl
}

// C3: syncTemplateSave lehnt Vorlagen über der Lesegrenze ab – auch dann, wenn erst
// die Ausgabe der Datenbank (jsonb mit Leerzeichen) darüber liegt.
func TestSyncTemplateSaveRejectsOverReadLimit(t *testing.T) {
	h, _ := syncTestHandler(t, false)
	ctx := context.Background()
	r := httptest.NewRequest("POST", "/sync", nil)
	name := "zz-gross " + time.Now().Format("150405.000000")
	t.Cleanup(func() {
		_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_templates WHERE name LIKE 'zz-gross %'`)
	})
	count := func() int {
		var n int
		_ = h.db.QueryRow(ctx, `SELECT count(*) FROM sync_templates WHERE name LIKE 'zz-gross %'`).Scan(&n)
		return n
	}
	// Schon die kodierte Vorlage ist zu groß.
	if _, _, err := h.syncTemplateSave(ctx, r, syncTemplateSaveIn{Name: name, Payload: mcpBigTemplate(t, 300)}); !errors.Is(err, errSyncTemplateTooBig) {
		t.Errorf("zu große Vorlage: %v", err)
	}
	// Knapp unter der Grenze kodiert, aber in der Ausgabe der Datenbank darüber.
	target := 0
	for n := 150; n < 300; n++ {
		raw, _ := json.Marshal(mcpBigTemplate(t, n))
		if len(raw) > extsync.TemplateMaxBytes-4000 && len(raw) <= extsync.TemplateMaxBytes {
			target = n
			break
		}
	}
	if target == 0 {
		t.Fatal("keine passende Größe gefunden")
	}
	tpl := mcpBigTemplate(t, target)
	if _, _, err := h.syncTemplateSave(ctx, r, syncTemplateSaveIn{Name: name, Payload: tpl}); !errors.Is(err, errSyncTemplateTooBig) {
		t.Errorf("Vorlage über der Lesegrenze der Datenbank-Ausgabe: %v", err)
	}
	if n := count(); n != 0 {
		t.Errorf("zu große Vorlage gespeichert: %d", n)
	}
	// Eine normale Vorlage geht und lässt sich wieder lesen.
	id, _, err := h.syncTemplateSave(ctx, r, syncTemplateSaveIn{Name: name, Payload: mcpBigTemplate(t, 20)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.syncTemplateByID(ctx, r, id); err != nil {
		t.Errorf("gespeicherte Vorlage nicht lesbar: %v", err)
	}
}
