package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Formular der Zuordnungslisten: je Art ein verstecktes Feld m_n_<Art> mit der
// Zeilenzahl und je Zeile m_key_…, m_tgt_…, m_del_….

const testAssetUUID = "11111111-1111-1111-1111-111111111111"

func mapForm(values url.Values) *http.Request {
	r := httptest.NewRequest("POST", "/sync/x/maps-web", nil)
	r.Form = values
	return r
}

func TestMapChangesOhneZeilenzahlNichts(t *testing.T) {
	if got := syncMapChangesFromForm(mapForm(url.Values{})); len(got) != 0 {
		t.Fatalf("%d Änderungen ohne Formular, erwartet 0: %+v", len(got), got)
	}
}

func TestMapChangesLeereZeilenEntfallen(t *testing.T) {
	v := url.Values{}
	v.Set("m_n_"+extsync.KindAsset, "3")
	v.Set("m_key_"+extsync.KindAsset+"_0", "")
	v.Set("m_key_"+extsync.KindAsset+"_1", "   ")
	v.Set("m_key_"+extsync.KindAsset+"_2", "4711")
	v.Set("m_tgt_"+extsync.KindAsset+"_2", testAssetUUID)
	got := syncMapChangesFromForm(mapForm(v))
	if len(got) != 1 {
		t.Fatalf("%d Änderungen, erwartet 1: %+v", len(got), got)
	}
	if got[0].Key != "4711" || got[0].Target != testAssetUUID || got[0].Kind != extsync.KindAsset {
		t.Errorf("Änderung %+v, erwartet Nummer „4711“ auf %s", got[0], testAssetUUID)
	}
	if got[0].Delete {
		t.Error("Zeile gilt als zu löschen, erwartet speichern")
	}
}

func TestMapChangesErkenntLoeschen(t *testing.T) {
	v := url.Values{}
	v.Set("m_n_"+extsync.KindCategory, "1")
	v.Set("m_key_"+extsync.KindCategory+"_0", "12")
	v.Set("m_del_"+extsync.KindCategory+"_0", "1")
	got := syncMapChangesFromForm(mapForm(v))
	if len(got) != 1 || !got[0].Delete {
		t.Fatalf("%d Änderungen, erwartet genau eine zum Löschen: %+v", len(got), got)
	}
	if got[0].Kind != extsync.KindCategory || got[0].Key != "12" {
		t.Errorf("Änderung %+v, erwartet Kategorie „12“", got[0])
	}
}

func TestMapChangesUebergehtUnbekannteKennung(t *testing.T) {
	v := url.Values{}
	v.Set("m_n_"+extsync.KindDowntimeReason, "1")
	v.Set("m_key_"+extsync.KindDowntimeReason+"_0", "3")
	v.Set("m_tgt_"+extsync.KindDowntimeReason+"_0", "keine-kennung")
	if got := syncMapChangesFromForm(mapForm(v)); len(got) != 0 {
		t.Fatalf("%d Änderungen mit ungültiger Kennung, erwartet 0: %+v", len(got), got)
	}
}

func TestMapChangesOhneKennungBleibtNichtZugeordnet(t *testing.T) {
	v := url.Values{}
	v.Set("m_n_"+extsync.KindAssetPart, "1")
	v.Set("m_key_"+extsync.KindAssetPart+"_0", "9")
	got := syncMapChangesFromForm(mapForm(v))
	if len(got) != 1 || got[0].Target != "" || got[0].Delete {
		t.Fatalf("%d Änderungen, erwartet eine ohne Kennung: %+v", len(got), got)
	}
}

func TestMapChangesAlleArten(t *testing.T) {
	v := url.Values{}
	for _, kind := range extsync.MapKinds {
		v.Set("m_n_"+kind, "1")
		v.Set("m_key_"+kind+"_0", "1")
	}
	got := syncMapChangesFromForm(mapForm(v))
	if len(got) != len(extsync.MapKinds) {
		t.Fatalf("%d Änderungen, erwartet %d – eine je Art: %+v", len(got), len(extsync.MapKinds), got)
	}
	seen := map[string]bool{}
	for _, c := range got {
		seen[c.Kind] = true
	}
	for _, kind := range extsync.MapKinds {
		if !seen[kind] {
			t.Errorf("Art %q fehlt", kind)
		}
	}
}

func TestMapKindsOhneDatenbankLeer(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest("GET", "/sync/x?tab=maps", nil)
	if got := h.syncMapKinds(t.Context(), r, &extsync.Profile{ID: "x"}, true); len(got) != 0 {
		t.Fatalf("%d Listen ohne Datenbank, erwartet 0", len(got))
	}
}

// Die Karte „Zuordnungslisten“ im Schritt Zuordnungen: gespeicherte Zeile mit
// Auswahl, freie Zeile ohne „entfernen“.
func TestSyncMapsKarteZuordnungslisten(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{
		Kind: extsync.KindAsset, Label: "Anlage", Count: 2,
		Targets: []syncOption{{Value: testAssetUUID, Label: "Halle 1 › Presse"}},
		Rows: []syncMapEntryRow{
			{Foreign: "4711", Target: testAssetUUID},
			{New: true},
		},
	}}
	out := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true,
		TargetLabel: "Störmeldung", Maps: mv})
	for _, want := range []string{
		"Zuordnungslisten",
		`name="m_n_asset" value="2"`,
		`name="m_key_asset_0"`,
		`value="4711"`,
		`<option value="` + testAssetUUID + `" selected>Halle 1 › Presse</option>`,
		`name="m_del_asset_0"`,
		`name="m_key_asset_1"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Zuordnungslisten ohne %q", want)
		}
	}
	if strings.Contains(out, `name="m_del_asset_1"`) {
		t.Error("die freie Zeile hat ein „entfernen“")
	}
}

// Vorschlag nach dem Namen (Entwurf 3.3: „das PDH schlägt nach dem Namen vor“).
func TestMapSuggestNachNamen(t *testing.T) {
	targets := []syncOption{
		{Value: "a1", Label: "Halle 1 › Presse 3"},
		{Value: "a2", Label: "Halle 1 › Stanze"},
		{Value: "a3", Label: "Kesselhaus"},
	}
	cases := []struct {
		name    string
		foreign string
		value   string
		exact   bool
	}{
		{"Pfadname ganz", "halle 1 › presse 3", "a1", true},
		{"nur der Name", "Presse 3", "a1", true},
		{" Groß/Klein und Leerzeichen ", "  kesselhaus  ", "a3", true},
		{"ähnlich", "Press", "a1", false},
		{"reine Nummer", "4711", "", false},
		{"leer", "   ", "", false},
	}
	for _, c := range cases {
		value, _, exact := syncMapSuggest(c.foreign, targets)
		if value != c.value || (c.value != "" && exact != c.exact) {
			t.Errorf("%s: syncMapSuggest(%q) = %q/%v, erwartet %q/%v", c.name, c.foreign, value, exact, c.value, c.exact)
		}
	}
}

func TestMapSuggestRietNichtBeiMehrdeutigkeit(t *testing.T) {
	targets := []syncOption{
		{Value: "a1", Label: "Halle 1 › Presse"},
		{Value: "a2", Label: "Halle 2 › Presse"},
	}
	// Zwei Einträge heißen gleich: kein Vorschlag, der Anwender wählt selbst.
	if value, _, _ := syncMapSuggest("Presse", targets); value != "" {
		t.Errorf("Vorschlag %q trotz zwei gleichnamiger Einträge", value)
	}
}

// „Kategorie neu anlegen“ gilt nur für die Kategorie; ein Name an einer Anlage
// wird verworfen.
func TestMapChangesNeueKategorieNurBeiKategorie(t *testing.T) {
	v := url.Values{}
	v.Set("m_n_"+extsync.KindCategory, "1")
	v.Set("m_key_"+extsync.KindCategory+"_0", "12")
	v.Set("m_new_"+extsync.KindCategory+"_0", "Reinigung")
	v.Set("m_n_"+extsync.KindAsset, "1")
	v.Set("m_key_"+extsync.KindAsset+"_0", "4711")
	v.Set("m_new_"+extsync.KindAsset+"_0", "sollte verworfen werden")

	got := syncMapChangesFromForm(mapForm(v))
	byKind := map[string]syncMapChange{}
	for _, c := range got {
		byKind[c.Kind] = c
	}
	if c := byKind[extsync.KindCategory]; c.NewTarget != "Reinigung" || c.Target != "" {
		t.Errorf("Kategorie: %+v, erwartet neue Kategorie „Reinigung“ ohne Kennung", c)
	}
	if c := byKind[extsync.KindAsset]; c.NewTarget != "" {
		t.Errorf("Anlage: neuer Name %q wurde übernommen", c.NewTarget)
	}
}

// Vorschlag und „Kategorie neu anlegen“ in der Karte.
func TestSyncMapsVorschlagUndKategorieAnlegen(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{
		Kind: extsync.KindCategory, Label: "Kategorie", Count: 1, CanCreate: true,
		Targets: []syncOption{
			{Value: "c1", Label: "Reinigung"},
			{Value: "c2", Label: "Rüstzeiten"},
		},
		Rows: []syncMapEntryRow{
			{Foreign: "Reinigung", Suggested: "c1", SuggestedLabel: "Reinigung", SuggestedIsExact: true},
		},
	}}
	out := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true,
		TargetLabel: "Störmeldung", Maps: mv})
	for _, want := range []string{
		"Vorschlag nach dem Namen",
		`<option value="c1" selected>Reinigung</option>`, // vorausgewählt
		`name="m_new_category_0"`,                        // Kategorie anlegen
		"oder Kategorie neu anlegen",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
}

// Ohne das Recht „Kategorien verwalten“ fehlt das Feld zum Anlegen.
func TestSyncMapsOhneKategorieRechtKeinAnlegen(t *testing.T) {
	tmpl := loadTestTemplates(t)
	p := &extsync.Profile{ID: testAssetUUID, TargetType: extsync.RefFault,
		SourceSchema: "dbo", SourceTable: "Meldungen", KeyColumns: []string{"Nr"}}
	mv := syncMapsView(p, nil, nil, nil, nil, false)
	mv.Kinds = []syncMapKindView{{
		Kind: extsync.KindCategory, Label: "Kategorie", Count: 1, CanCreate: false,
		Rows: []syncMapEntryRow{{Foreign: "12"}},
	}}
	out := renderPage(t, tmpl, "sync_profile", SyncProfileData{P: p, Tab: "maps", CanEdit: true,
		TargetLabel: "Störmeldung", Maps: mv})
	if strings.Contains(out, `name="m_new_category_0"`) {
		t.Error("Feld „Kategorie neu anlegen“ trotz fehlendem Recht")
	}
}
