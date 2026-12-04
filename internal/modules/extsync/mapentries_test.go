package extsync

import (
	"context"
	"strings"
	"testing"
)

// ── Attrappen für die Zuordnungslisten ───────────────────────────────────

// Testkennungen der PDH-Seite (Form einer UUID, Inhalt beliebig).
const (
	testAssetID     = "11111111-1111-1111-1111-111111111111"
	testAssetPartID = "22222222-2222-2222-2222-222222222222"
	testCategoryID  = "33333333-3333-3333-3333-333333333333"
)

// refRun baut einen Lauf nur für resolveRefs: Feldsatz der Störung (enthält alle
// vier Zuordnungsfelder), die angegebenen Zuordnungslisten und einen leeren
// Merker. Dry, damit kein Speicher gebraucht wird (NoteMapSeen entfällt, in darf
// nil bleiben).
func refRun(targets map[string]map[string]string) *inboundRun {
	var mt map[string]map[string]MapTarget
	if targets != nil {
		mt = map[string]map[string]MapTarget{}
		for kind, m := range targets {
			mt[kind] = map[string]MapTarget{}
			for key, id := range m {
				mt[kind][key] = MapTarget{ID: id}
			}
		}
	}
	return &inboundRun{
		fields:        Fields(RefFault),
		mapTargets:    mt,
		lookupMissing: map[string]bool{},
		run:           &Run{},
		opt:           RunOptions{Dry: true},
	}
}

// refHints zählt die Hinweise zum Feld „ref“ im Lauf.
func refHints(r *inboundRun) []RunError {
	var out []RunError
	for _, e := range r.run.Errors {
		if e.Field == "ref" {
			out = append(out, e)
		}
	}
	return out
}

// ── Auflösen der Nummern ─────────────────────────────────────────────────

func TestResolveRefsErsetztZugeordneteNummer(t *testing.T) {
	r := refRun(map[string]map[string]string{KindAsset: {"7": testAssetID}})
	mapped := map[string]string{"title": "Presse defekt", "infrastructure_id": "7"}
	r.resolveRefs(context.Background(), mapped)
	if got := mapped["infrastructure_id"]; got != testAssetID {
		t.Errorf("Anlage %q, erwartet %q", got, testAssetID)
	}
	if got := mapped["title"]; got != "Presse defekt" {
		t.Errorf("Titel %q wurde verändert", got)
	}
	if n := len(refHints(r)); n != 0 {
		t.Errorf("%d Hinweise trotz zugeordneter Nummer: %+v", n, refHints(r))
	}
}

func TestResolveRefsLoeschtNichtZugeordneteNummerUndMeldetEinmal(t *testing.T) {
	r := refRun(map[string]map[string]string{KindAsset: {"7": testAssetID}})
	mapped := map[string]string{"infrastructure_id": "9"}
	r.resolveRefs(context.Background(), mapped)
	if _, ok := mapped["infrastructure_id"]; ok {
		t.Error("nicht zugeordnete Nummer blieb im Feld stehen")
	}
	hints := refHints(r)
	if len(hints) != 1 {
		t.Fatalf("%d Hinweise, erwartet 1: %+v", len(hints), hints)
	}
	if !strings.Contains(hints[0].Message, "9") {
		t.Errorf("Hinweis %q nennt die Nummer nicht", hints[0].Message)
	}
	if !strings.Contains(hints[0].Message, MapKindLabel(KindAsset)) {
		t.Errorf("Hinweis %q nennt die Art nicht", hints[0].Message)
	}
	// Dieselbe Nummer in einem weiteren Aufruf: der Merker verhindert den zweiten
	// Hinweis.
	r.resolveRefs(context.Background(), map[string]string{"infrastructure_id": "9"})
	if n := len(refHints(r)); n != 1 {
		t.Errorf("%d Hinweise nach dem zweiten Aufruf, erwartet 1: %+v", n, refHints(r))
	}
}

func TestResolveRefsAnlagenteilGewinntGegenAnlage(t *testing.T) {
	r := refRun(map[string]map[string]string{
		KindAsset:     {"1": testAssetID},
		KindAssetPart: {"2": testAssetPartID},
	})
	mapped := map[string]string{"infrastructure_id": "1", "asset_part_id": "2"}
	r.resolveRefs(context.Background(), mapped)
	if got := mapped["infrastructure_id"]; got != testAssetPartID {
		t.Errorf("Anlage %q, erwartet die Kennung des Anlagenteils %q", got, testAssetPartID)
	}
	if _, ok := mapped["asset_part_id"]; ok {
		t.Error("Anlagenteil blieb als eigenes Feld stehen")
	}
	if n := len(refHints(r)); n != 0 {
		t.Errorf("%d Hinweise trotz zweier Zuordnungen: %+v", n, refHints(r))
	}
}

func TestResolveRefsOhneAnlagenteilBleibtAnlage(t *testing.T) {
	r := refRun(map[string]map[string]string{KindAsset: {"1": testAssetID}})
	// Der Anlagenteil ist nicht zugeordnet: die Anlage bleibt als Rückfall.
	mapped := map[string]string{"infrastructure_id": "1", "asset_part_id": "5"}
	r.resolveRefs(context.Background(), mapped)
	if got := mapped["infrastructure_id"]; got != testAssetID {
		t.Errorf("Anlage %q, erwartet %q", got, testAssetID)
	}
	if _, ok := mapped["asset_part_id"]; ok {
		t.Error("Anlagenteil blieb als eigenes Feld stehen")
	}
	if n := len(refHints(r)); n != 1 {
		t.Errorf("%d Hinweise, erwartet 1 für den nicht zugeordneten Anlagenteil: %+v", n, refHints(r))
	}
	// Ohne Anlagenteil im Feld wird auch nichts ergänzt oder gelöscht.
	mapped = map[string]string{"infrastructure_id": "1"}
	r.resolveRefs(context.Background(), mapped)
	if len(mapped) != 1 || mapped["infrastructure_id"] != testAssetID {
		t.Errorf("ohne Anlagenteil: %+v", mapped)
	}
}

// 0.82.104: Früher blieben die Werte ohne jede Zuordnungsliste stehen und gingen als
// Kennung in die Datenbank – jede Zeile scheiterte.
func TestResolveRefsOhneZuordnungslistenEntfernt(t *testing.T) {
	cases := map[string]map[string]map[string]string{
		"ohne Listen": nil,
		"leer":        {},
	}
	for name, targets := range cases {
		r := refRun(targets)
		mapped := map[string]string{"infrastructure_id": "7", "asset_part_id": "9"}
		r.resolveRefs(context.Background(), mapped)
		if len(mapped) != 0 {
			t.Errorf("%s: Werte ohne Zuordnung blieben stehen: %+v", name, mapped)
		}
		if n := len(refHints(r)); n != 2 {
			t.Errorf("%s: %d Hinweise, erwartet 2: %+v", name, n, r.run.Errors)
		}
	}
}

func TestResolveRefsUebergehtLeereWerte(t *testing.T) {
	r := refRun(map[string]map[string]string{KindAsset: {"7": testAssetID}})
	mapped := map[string]string{"infrastructure_id": "", "category_id": "  ", "downtime_reason_id": ""}
	r.resolveRefs(context.Background(), mapped)
	if len(mapped) != 3 {
		t.Errorf("leere Werte wurden angefasst: %+v", mapped)
	}
	if v, ok := mapped["infrastructure_id"]; !ok || v != "" {
		t.Errorf("Anlage %q (vorhanden %v), erwartet leer", v, ok)
	}
	if v, ok := mapped["category_id"]; !ok || v != "  " {
		t.Errorf("Kategorie %q (vorhanden %v), erwartet unverändert", v, ok)
	}
	if n := len(r.run.Errors); n != 0 {
		t.Errorf("%d Hinweise bei leeren Werten, erwartet 0: %+v", n, r.run.Errors)
	}
}

// ── Anzeigenamen der Zuordnungslisten ────────────────────────────────────

func TestMapKindLabelDeutsch(t *testing.T) {
	for kind, want := range map[string]string{
		KindAsset:          "Anlage",
		KindAssetPart:      "Anlagenteil",
		KindCategory:       "Kategorie",
		KindDowntimeReason: "Stillstandsgrund",
		"unbekannt":        "unbekannt",
		"":                 "",
	} {
		if got := MapKindLabel(kind); got != want {
			t.Errorf("MapKindLabel(%q) = %q, erwartet %q", kind, got, want)
		}
	}
}

// unbenutzt vermeiden: testCategoryID steht für spätere Kategorietests bereit.
var _ = testCategoryID
// Zuordnungsliste „Rüstgrund“ (0.82.101): Nummer des Fremdsystems → Grund der
// Rüstzeit (setup_reasons, Gruppe setup).
func TestMapKindSetupReason(t *testing.T) {
	if got := MapKindLabel(KindSetupReason); got != "Rüstgrund" {
		t.Errorf("Bezeichnung %q", got)
	}
	if !containsStr(MapKinds, KindSetupReason) {
		t.Errorf("Rüstgrund fehlt in MapKinds: %v", MapKinds)
	}
	const reasonID = "44444444-4444-4444-4444-444444444444"
	r := refRun(map[string]map[string]string{KindAsset: {"7": testAssetID}, KindSetupReason: {"3": reasonID}})
	r.fields = Fields(RefSetup)
	mapped := map[string]string{"title": "Formatwechsel", "infrastructure_id": "7", "setup_reason_id": "3"}
	r.resolveRefs(context.Background(), mapped)
	if mapped["setup_reason_id"] != reasonID || mapped["infrastructure_id"] != testAssetID {
		t.Errorf("nicht ersetzt: %+v", mapped)
	}
	for _, kind := range []string{RefSetup, RefClean, RefDowntime} {
		if Fields(kind) == nil {
			t.Errorf("kein Feldsatz für %s", kind)
		}
	}
	// Ordnung & Sauberkeit hat keinen Rüstgrund (immer clean_default).
	for _, f := range Fields(RefClean) {
		if f.Key == "setup_reason_id" {
			t.Error("Feld Rüstgrund an Ordnung & Sauberkeit")
		}
	}
}
