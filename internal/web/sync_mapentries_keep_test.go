package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Zuordnungslisten Anlage/Anlagenteil: Auswahl im Infrastruktur-Baum und kein
// Datenverlust beim Speichern, wenn das Ziel nicht in der Auswahl steht.

const testAssetUUID2 = "22222222-2222-2222-2222-222222222222"

// Ohne aufgeklappten Baum gilt der angezeigte Wert (m_cur), sonst die Auswahl im Baum.
func TestMapChangesBaumUndAnzeigewert(t *testing.T) {
	v := url.Values{}
	v.Set("m_n_"+extsync.KindAsset, "2")
	v.Set("m_key_"+extsync.KindAsset+"_0", "7")
	v.Set("m_old_"+extsync.KindAsset+"_0", testAssetUUID)
	v.Set("m_cur_"+extsync.KindAsset+"_0", testAssetUUID)
	v.Set("m_key_"+extsync.KindAsset+"_1", "8")
	v.Set("m_old_"+extsync.KindAsset+"_1", testAssetUUID)
	v.Set("m_cur_"+extsync.KindAsset+"_1", testAssetUUID)
	v.Set("m_tgt_"+extsync.KindAsset+"_1", testAssetUUID2)
	got := syncMapChangesFromForm(mapForm(v))
	if len(got) != 2 {
		t.Fatalf("%d Änderungen, erwartet 2: %+v", len(got), got)
	}
	if got[0].Target != testAssetUUID || !got[0].HasOld || !got[0].Unchanged() {
		t.Errorf("Zeile ohne Baum: %+v, erwartet unverändert auf %s", got[0], testAssetUUID)
	}
	if got[1].Target != testAssetUUID2 || got[1].Unchanged() {
		t.Errorf("Zeile mit Baum: %+v, erwartet geändert auf %s", got[1], testAssetUUID2)
	}
	// Baum geleert: leere Auswahl gewinnt über den angezeigten Wert.
	v.Set("m_tgt_"+extsync.KindAsset+"_1", "")
	if got := syncMapChangesFromForm(mapForm(v)); got[1].Target != "" {
		t.Errorf("geleerter Baum: Ziel %q, erwartet leer", got[1].Target)
	}
}

func TestMapNeedsWrite(t *testing.T) {
	cases := []struct {
		name   string
		c      syncMapChange
		cur    string
		exists bool
		want   bool
	}{
		{"im Baum geleert", syncMapChange{Target: "", Old: testAssetUUID, HasOld: true}, testAssetUUID, true, true},
		{"gleich gespeichert", syncMapChange{Target: testAssetUUID}, testAssetUUID, true, false},
		{"Formular unverändert, Ziel nicht in der Auswahl", syncMapChange{Target: testAssetUUID, Old: testAssetUUID, HasOld: true}, testAssetUUID2, true, false},
		{"neu zugeordnet", syncMapChange{Target: testAssetUUID2, Old: testAssetUUID, HasOld: true}, testAssetUUID, true, true},
		{"neue Nummer", syncMapChange{Target: ""}, "", false, true},
		{"entfernen", syncMapChange{Delete: true, HasOld: true}, "", true, true},
		{"entfernen, gibt es nicht", syncMapChange{Delete: true}, "", false, false},
		{"Kategorie anlegen", syncMapChange{NewTarget: "Reinigung", HasOld: true}, "", true, true},
	}
	for _, c := range cases {
		if got := syncMapNeedsWrite(c.c, c.cur, c.exists); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

// Eine neu gewählte Anlage braucht „Infrastruktur bearbeiten“.
func TestMapMayMapAssetBrauchtRecht(t *testing.T) {
	r := httptest.NewRequest("POST", "/sync/x/maps-web", nil)
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p != "infrastructure.edit" }}
	if err := h.syncMayMapAsset(t.Context(), r, testAssetUUID); err == nil {
		t.Error("Anlage ohne infrastructure.edit angenommen")
	}
	h.hasPermHook = func(*http.Request, string) bool { return true }
	if err := h.syncMayMapAsset(t.Context(), r, testAssetUUID); err != nil {
		t.Errorf("Anlage mit Recht abgelehnt: %v", err)
	}
}

// Anlage-Liste mit Baum: Baum erst im <template>, angezeigter Wert in m_cur,
// gespeicherter in m_old, Hinweis bei Ziel außerhalb der Auswahl.
func TestSyncMapsAnlageMitBaum(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{
		Kind: extsync.KindAsset, Label: "Anlage", Count: 2, Tree: true,
		Rows: []syncMapEntryRow{
			{Foreign: "4711", Target: testAssetUUID, Current: testAssetUUID, CurrentLabel: "Halle 9 › Alt", TargetMissing: true},
			{New: true},
		},
	}}
	out := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true,
		TargetLabel: "Störmeldung", Maps: mv})
	for _, want := range []string{
		`name="m_old_asset_0" value="` + testAssetUUID + `"`,
		`name="m_cur_asset_0" value="` + testAssetUUID + `"`,
		"Halle 9 › Alt",
		"nicht in deiner Auswahl – bleibt erhalten",
		"Im Baum wählen",
		`name="m_tgt_asset_0"`, // im Baum (Vorlage)
		`data-infra-picker`,
		"pdhSyncMapPick",
		`name="m_cur_asset_1" value=""`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Anlage-Liste ohne %q", want)
		}
	}
	// Der Baum steht in einer Vorlage – sonst lädt jede Zeile den Baum gleich beim Öffnen.
	if i, j := strings.Index(out, "<template>"), strings.Index(out, `name="m_tgt_asset_0"`); i < 0 || j < i {
		t.Error("Baum der Zeile steht nicht in einem <template>")
	}
	if strings.Contains(out, `name="m_old_asset_1"`) {
		t.Error("freie Zeile hat einen gespeicherten Wert")
	}
}

// Flache Liste (Kategorie, Grund): ein Ziel außerhalb der Auswahl bleibt gewählt.
func TestSyncMapsListeZielAusserhalbBleibtGewaehlt(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{
		Kind: extsync.KindCategory, Label: "Kategorie", Count: 1,
		Targets: []syncOption{{Value: "c1", Label: "Reinigung"}},
		Rows:    []syncMapEntryRow{{Foreign: "12", Target: testAssetUUID2, Current: testAssetUUID2, CurrentLabel: "Alt", TargetMissing: true}},
	}}
	out := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true,
		TargetLabel: "Störmeldung", Maps: mv})
	if !strings.Contains(out, `<option value="`+testAssetUUID2+`" selected>Alt (nicht in deiner Auswahl – bleibt erhalten)</option>`) {
		t.Error("Ziel außerhalb der Auswahl ist nicht gewählt")
	}
}

// Mit Datenbank: Speichern verwirft eine Zuordnung auf eine ausgeblendete Anlage
// nicht; eine neu gewählte ausgeblendete Anlage wird abgelehnt, eine sichtbare
// angenommen.
func TestSyncMapsSpeichernBehaeltZuordnung(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx := context.Background()
	var hidden, visible, other string
	if err := h.db.QueryRow(ctx, `INSERT INTO infrastructure (name, type, hidden_at) VALUES ('Abgleich ausgeblendet', 'plant', now()) RETURNING id::text`).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Abgleich sichtbar', 'plant') RETURNING id::text`).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ('Abgleich zweite', 'plant') RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = h.db.Exec(ctx, `DELETE FROM sync_map_entries WHERE profile_id = $1::uuid`, id)
		_, _ = h.db.Exec(ctx, `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{hidden, visible, other})
	})
	store := h.syncStore()
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "7", hidden); err != nil {
		t.Fatal(err)
	}
	target := func() string {
		t.Helper()
		entries, err := store.ListMapEntries(ctx, id, extsync.KindAsset)
		if err != nil || len(entries) != 1 {
			t.Fatalf("Zuordnungen: %+v %v", entries, err)
		}
		if !entries[0].Mapped() {
			return ""
		}
		return *entries[0].TargetID
	}
	// Seite zeigt die Zuordnung trotz ausgeblendeter Anlage.
	r := httptest.NewRequest("GET", "/sync/"+id+"?tab=maps", nil)
	for _, k := range h.syncMapKinds(ctx, r, &extsync.Profile{ID: id}, true) {
		if k.Kind == extsync.KindAsset {
			if !k.Tree || len(k.Rows) == 0 || k.Rows[0].Current != hidden || !k.Rows[0].TargetMissing || !strings.Contains(k.Rows[0].CurrentLabel, "Abgleich ausgeblendet") {
				t.Errorf("Zeile: %+v", k.Rows)
			}
		}
	}
	post := func(extra url.Values) string {
		t.Helper()
		form := url.Values{"col_title": {"Titel"}, "dir_title": {"herein"},
			"m_n_" + extsync.KindAsset: {"1"}, "m_key_" + extsync.KindAsset + "_0": {"7"},
			"m_old_" + extsync.KindAsset + "_0": {hidden}, "m_cur_" + extsync.KindAsset + "_0": {hidden}}
		for k, v := range extra {
			form[k] = v
		}
		return syncLocation(t, syncDo(h.SyncMapsWeb, "POST", "/sync/"+id+"/maps-web", id, form, false))
	}
	if loc := post(nil); !strings.Contains(loc, "Zuordnungen gespeichert") {
		t.Fatalf("Speichern: %s", loc)
	}
	if got := target(); got != hidden {
		t.Fatalf("Zuordnung nach dem Speichern %q, erwartet %q", got, hidden)
	}
	// Neu auf eine ausgeblendete Anlage: abgelehnt.
	_ = store.SetMapEntry(ctx, id, extsync.KindAsset, "7", "")
	if loc := post(url.Values{"m_old_" + extsync.KindAsset + "_0": {""}, "m_tgt_" + extsync.KindAsset + "_0": {hidden}}); !strings.Contains(loc, "Zuordnungslisten") {
		t.Errorf("ausgeblendete Anlage angenommen: %s", loc)
	}
	if got := target(); got != "" {
		t.Errorf("abgelehnte Anlage gespeichert: %q", got)
	}
	// Im Baum gewählte sichtbare Anlage: angenommen.
	if loc := post(url.Values{"m_old_" + extsync.KindAsset + "_0": {""}, "m_tgt_" + extsync.KindAsset + "_0": {visible}}); !strings.Contains(loc, "Zuordnungen gespeichert") {
		t.Fatalf("sichtbare Anlage: %s", loc)
	}
	if got := target(); got != visible {
		t.Errorf("Zuordnung %q, erwartet %q", got, visible)
	}
	// Ohne „Infrastruktur bearbeiten“: neue Anlage abgelehnt, bestehende bleibt.
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "infrastructure.edit" }
	if loc := post(url.Values{"m_old_" + extsync.KindAsset + "_0": {visible}, "m_cur_" + extsync.KindAsset + "_0": {visible}, "m_tgt_" + extsync.KindAsset + "_0": {other}}); !strings.Contains(loc, "Zuordnungslisten") {
		t.Errorf("Anlage ohne Recht angenommen: %s", loc)
	}
	if got := target(); got != visible {
		t.Errorf("Zuordnung %q, erwartet unverändert %q", got, visible)
	}
}
