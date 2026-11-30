package web

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// Zuordnungsliste Anlage: auch die bisherige Anlage zählt. Wer nur das Profil
// bearbeiten darf, kann eine Zuordnung auf eine fremde Anlage weder entfernen
// noch leeren noch auf eine eigene Anlage umhängen.

func TestMapChangeAssetPrueftBisherigeAnlage(t *testing.T) {
	const eigen, fremd = testAssetUUID, testAssetUUID2
	r := mapForm(url.Values{})
	h := &Handler{assetGuardHook: func(_ *http.Request, perm, infra string) bool {
		return perm == "infrastructure.edit" && infra == eigen
	}}
	asset := extsync.KindAsset
	cases := []struct {
		name string
		c    syncMapChange
		cur  string
		ok   bool
	}{
		{"fremd entfernen", syncMapChange{Kind: asset, Key: "1", Delete: true}, fremd, false},
		{"fremd leeren", syncMapChange{Kind: asset, Key: "1", Target: ""}, fremd, false},
		{"fremd auf eigen umhängen", syncMapChange{Kind: asset, Key: "1", Target: eigen}, fremd, false},
		{"Anlagenteil fremd leeren", syncMapChange{Kind: extsync.KindAssetPart, Key: "1"}, fremd, false},
		{"eigen auf fremd umhängen", syncMapChange{Kind: asset, Key: "1", Target: fremd}, eigen, false},
		{"neu auf fremd", syncMapChange{Kind: asset, Key: "1", Target: fremd}, "", false},
		{"eigen entfernen", syncMapChange{Kind: asset, Key: "1", Delete: true}, eigen, true},
		{"eigen leeren", syncMapChange{Kind: asset, Key: "1"}, eigen, true},
		{"nicht zugeordnet auf eigen", syncMapChange{Kind: asset, Key: "1", Target: eigen}, "", true},
		{"nicht zugeordnet entfernen", syncMapChange{Kind: asset, Key: "1", Delete: true}, "", true},
		{"Kategorie ohne Abteilung", syncMapChange{Kind: extsync.KindCategory, Key: "1", Delete: true}, fremd, true},
	}
	for _, c := range cases {
		err := h.syncMayChangeAssetEntry(t.Context(), r, c.c, c.cur)
		if (err == nil) != c.ok {
			t.Errorf("%s: Fehler %v, erlaubt erwartet %v", c.name, err, c.ok)
		}
	}
	// Recht überall: nichts ändert sich für diese Personen.
	h.assetGuardHook = func(*http.Request, string, string) bool { return true }
	for _, c := range cases {
		if err := h.syncMayChangeAssetEntry(t.Context(), r, c.c, c.cur); err != nil {
			t.Errorf("%s mit Recht überall abgelehnt: %v", c.name, err)
		}
	}
}

// Ganzer Speicherweg mit Datenbank: abgelehnte Zeilen bleiben, und eine
// abgelehnte Zeile lässt auch die übrigen Zeilen ungeschrieben.
func TestSyncApplyMapEntriesBisherigeAnlage(t *testing.T) {
	h, connID := syncTestHandler(t, true)
	id := syncWithSource(t, h, connID)
	ctx := context.Background()
	sfx := time.Now().Format("150405.000000")
	newAsset := func(name string) string {
		t.Helper()
		var aid string
		if err := h.db.QueryRow(ctx, `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`,
			name+" "+sfx).Scan(&aid); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = h.db.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, aid) })
		return aid
	}
	eigen, fremd := newAsset("Abgleich eigen"), newAsset("Abgleich fremd")
	store := h.syncStore()
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "10", fremd); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "20", eigen); err != nil {
		t.Fatal(err)
	}
	h.assetGuardHook = func(_ *http.Request, _ string, infra string) bool { return infra == eigen }
	target := func(key string) (string, bool) {
		t.Helper()
		es, err := store.ListMapEntries(ctx, id, extsync.KindAsset)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			if e.ForeignKey == key {
				if e.Mapped() {
					return *e.TargetID, true
				}
				return "", true
			}
		}
		return "", false
	}
	// Zeile 0: fremde Zuordnung; Zeile 1: eigene Zuordnung (wird geleert).
	form := func(row0 url.Values) url.Values {
		v := url.Values{"m_n_" + extsync.KindAsset: {"2"},
			"m_key_asset_0": {"10"}, "m_old_asset_0": {fremd}, "m_cur_asset_0": {fremd},
			"m_key_asset_1": {"20"}, "m_old_asset_1": {eigen}, "m_cur_asset_1": {eigen}, "m_tgt_asset_1": {""}}
		for k, vs := range row0 {
			v[k] = vs
		}
		return v
	}
	for name, row0 := range map[string]url.Values{
		"entfernen": {"m_del_asset_0": {"1"}},
		"leeren":    {"m_tgt_asset_0": {""}},
		"umhängen":  {"m_tgt_asset_0": {eigen}},
	} {
		if err := h.syncApplyMapEntries(ctx, id, mapForm(form(row0))); err == nil {
			t.Errorf("%s: fremde Zuordnung geändert ohne Recht an der bisherigen Anlage", name)
		}
		if got, ok := target("10"); !ok || got != fremd {
			t.Fatalf("%s: fremde Zuordnung verändert: %q %v", name, got, ok)
		}
		if got, _ := target("20"); got != eigen {
			t.Fatalf("%s: andere Zeile trotz Ablehnung geschrieben: %q", name, got)
		}
	}
	// Mit Recht an beiden Anlagen geht es.
	h.assetGuardHook = func(*http.Request, string, string) bool { return true }
	if err := h.syncApplyMapEntries(ctx, id, mapForm(form(url.Values{"m_tgt_asset_0": {eigen}}))); err != nil {
		t.Fatalf("mit Recht: %v", err)
	}
	if got, _ := target("10"); got != eigen {
		t.Errorf("umhängen mit Recht: %q", got)
	}
	if got, ok := target("20"); !ok || got != "" {
		t.Errorf("leeren mit Recht: %q %v", got, ok)
	}
}
