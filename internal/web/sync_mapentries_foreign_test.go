package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// Zuordnungsliste Anlage: Pfade fremder Abteilungen bleiben verborgen, und ein
// Speichern schreibt nur, wenn die Zeile noch dem geprüften Stand entspricht.

// Vorlage: bei einer Anlage einer fremden Abteilung steht nur der neutrale Hinweis.
func TestSyncMapsFremdeAnlageNeutral(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{
		Kind: extsync.KindAsset, Label: "Anlage", Count: 1, Tree: true,
		Rows: []syncMapEntryRow{{Foreign: "4711", Target: testAssetUUID, Current: testAssetUUID,
			CurrentLabel: syncMapForeignLabel, TargetMissing: true, TargetForeign: true}},
	}}
	out := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true,
		TargetLabel: "Störmeldung", Maps: mv})
	for _, want := range []string{
		`name="m_old_asset_0" value="` + testAssetUUID + `"`,
		`name="m_cur_asset_0" value="` + testAssetUUID + `"`,
		"Anlage einer anderen Abteilung – bleibt erhalten",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Zeile ohne %q", want)
		}
	}
	if strings.Contains(out, "nicht in deiner Auswahl") {
		t.Error("fremde Anlage zusätzlich als „nicht in deiner Auswahl“ gezeigt")
	}
}

// Mit Datenbank: der Pfad einer fremden Anlage wird weder gelesen noch gezeigt,
// die Kennung bleibt im Formular; eine sichtbare Anlage außerhalb der Auswahl
// zeigt weiter ihren Pfad.
func TestSyncMapKindsFremdeAnlageOhnePfad(t *testing.T) {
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
	fremd, sicht := newAsset("Geheimhalle fremd"), newAsset("Abgleich nur ansehen")
	t.Cleanup(func() {
		_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_map_entries WHERE profile_id = $1::uuid`, id)
	})
	store := h.syncStore()
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "1", fremd); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "2", sicht); err != nil {
		t.Fatal(err)
	}
	// fremd: weder ansehen noch bearbeiten; sicht: nur ansehen (nicht in der Auswahl).
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "infrastructure.edit" }
	h.assetGuardHook = func(_ *http.Request, perm, infra string) bool {
		return infra == sicht && perm == "infrastructure.view"
	}
	r := httptest.NewRequest("GET", "/sync/"+id+"?tab=maps", nil)
	var rows []syncMapEntryRow
	for _, k := range h.syncMapKinds(ctx, r, &extsync.Profile{ID: id}, true) {
		if k.Kind == extsync.KindAsset {
			rows = k.Rows
		}
	}
	byKey := map[string]syncMapEntryRow{}
	for _, row := range rows {
		byKey[row.Foreign] = row
	}
	f := byKey["1"]
	if f.Current != fremd || f.Target != fremd || !f.TargetForeign || f.CurrentLabel != syncMapForeignLabel {
		t.Errorf("fremde Anlage: %+v", f)
	}
	if strings.Contains(f.CurrentLabel, "Geheimhalle") {
		t.Error("Pfad der fremden Anlage gezeigt")
	}
	s := byKey["2"]
	if s.TargetForeign || !s.TargetMissing || !strings.Contains(s.CurrentLabel, "Abgleich nur ansehen") {
		t.Errorf("sichtbare Anlage: %+v", s)
	}
}

// Mit Datenbank: wurde eine Zeile zwischen Prüfen und Schreiben geändert (hier auf
// eine fremde Anlage umgehängt), wird keine Zeile der Listen gespeichert – auch nicht die
// anderen, schon geschriebenen Zeilen desselben Speicherns.
func TestSyncWriteMapEntriesInzwischenGeaendert(t *testing.T) {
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
	eigen, eigen2, fremd := newAsset("Abgleich eigen"), newAsset("Abgleich eigen zwei"), newAsset("Abgleich fremd")
	t.Cleanup(func() {
		_, _ = h.db.Exec(context.Background(), `DELETE FROM sync_map_entries WHERE profile_id = $1::uuid`, id)
	})
	store := h.syncStore()
	for key, tgt := range map[string]string{"10": eigen, "20": eigen} {
		if err := store.SetMapEntry(ctx, id, extsync.KindAsset, key, tgt); err != nil {
			t.Fatal(err)
		}
	}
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
	r := mapForm(url.Values{})
	// Geprüft wurde Zeile 20 mit „eigen“; inzwischen hängt sie an der fremden Anlage.
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "20", fremd); err != nil {
		t.Fatal(err)
	}
	for name, last := range map[string]syncMapChange{
		"umhängen":  {Kind: extsync.KindAsset, Key: "20", Target: eigen2},
		"leeren":    {Kind: extsync.KindAsset, Key: "20", Target: ""},
		"entfernen": {Kind: extsync.KindAsset, Key: "20", Delete: true},
	} {
		todo := []syncMapPending{
			{c: syncMapChange{Kind: extsync.KindAsset, Key: "10", Target: eigen2}, cur: eigen, exists: true},
			{c: syncMapChange{Kind: extsync.KindAsset, Key: "30", Target: eigen2}, cur: "", exists: false},
			{c: last, cur: eigen, exists: true},
		}
		err := h.syncWriteMapEntries(ctx, r, id, todo)
		if !errors.Is(err, errSyncMapChanged) {
			t.Fatalf("%s: Fehler %v, erwartet „Inzwischen geändert“", name, err)
		}
		// Profil und Feldzuordnungen sind zu diesem Zeitpunkt schon gespeichert:
		// die Meldung darf nicht „nichts gespeichert“ behaupten.
		if msg := err.Error(); strings.Contains(msg, "nichts gespeichert") ||
			!strings.Contains(msg, "Zuordnungslisten wurden nicht gespeichert") {
			t.Errorf("%s: Meldung %q nennt nicht nur die Zuordnungslisten", name, msg)
		}
		if got, ok := target("20"); !ok || got != fremd {
			t.Errorf("%s: geänderte Zeile überschrieben: %q %v", name, got, ok)
		}
		if got, _ := target("10"); got != eigen {
			t.Errorf("%s: andere Zeile trotz Abbruch geschrieben: %q", name, got)
		}
		if _, ok := target("30"); ok {
			t.Errorf("%s: neue Nummer trotz Abbruch angelegt", name)
		}
	}
	// Neue Nummer, die inzwischen jemand einer Anlage zugeordnet hat: nicht überschreiben.
	if err := store.SetMapEntry(ctx, id, extsync.KindAsset, "40", fremd); err != nil {
		t.Fatal(err)
	}
	err := h.syncWriteMapEntries(ctx, r, id, []syncMapPending{
		{c: syncMapChange{Kind: extsync.KindAsset, Key: "40", Target: eigen}, cur: "", exists: false}})
	if !errors.Is(err, errSyncMapChanged) {
		t.Errorf("neue Nummer inzwischen zugeordnet: %v", err)
	}
	if got, _ := target("40"); got != fremd {
		t.Errorf("inzwischen zugeordnete Nummer überschrieben: %q", got)
	}
	// Vom Lauf nur „gesehen“ (ohne Zuordnung): gilt als derselbe Stand.
	store.NoteMapSeen(ctx, id, extsync.KindAsset, []string{"50"})
	if err := h.syncWriteMapEntries(ctx, r, id, []syncMapPending{
		{c: syncMapChange{Kind: extsync.KindAsset, Key: "50", Target: eigen}, cur: "", exists: false}}); err != nil {
		t.Errorf("gesehene Nummer zuordnen: %v", err)
	}
	if got, _ := target("50"); got != eigen {
		t.Errorf("gesehene Nummer: %q", got)
	}
	// Unverändert seit der Prüfung: alles wird geschrieben.
	if err := h.syncWriteMapEntries(ctx, r, id, []syncMapPending{
		{c: syncMapChange{Kind: extsync.KindAsset, Key: "10", Target: eigen2}, cur: eigen, exists: true},
		{c: syncMapChange{Kind: extsync.KindAsset, Key: "20", Delete: true}, cur: fremd, exists: true},
	}); err != nil {
		t.Fatalf("unverändert: %v", err)
	}
	if got, _ := target("10"); got != eigen2 {
		t.Errorf("Zeile 10: %q", got)
	}
	if _, ok := target("20"); ok {
		t.Error("Zeile 20 nicht entfernt")
	}
}
