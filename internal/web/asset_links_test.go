package web

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAssetLinkFormParse(t *testing.T) {
	long := strings.Repeat("ä", 250)
	form := url.Values{
		"located_at":      {" h1 "},
		"located_at_from": {"h0"},
		"part_of_shown":   {"l1", "l2"},
		"part_of_keep":    {"l1"},
		"part_of_pos_l1":  {"  Zylinder links "},
		"part_of_pos_l2":  {long},
		"part_of_add":     {"m9"},
		"part_of_add_pos": {" vorne "},
		"supplies_shown":  {"s1"},
		"supplies_add":    {"x1"},
	}
	r := httptest.NewRequest("POST", "/infrastructure/n1/links", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	in := parseAssetLinkForm(r)
	if in.LocatedAt != "h1" || in.LocatedAtFrom != "h0" {
		t.Errorf("Standort: %q / %q", in.LocatedAt, in.LocatedAtFrom)
	}
	if len(in.PartOfShown) != 2 || len(in.PartOfKeep) != 1 || in.PartOfKeep[0] != "l1" {
		t.Errorf("Listen: %v %v", in.PartOfShown, in.PartOfKeep)
	}
	if in.PartOfPos["l1"] != "Zylinder links" {
		t.Errorf("Position l1: %q", in.PartOfPos["l1"])
	}
	if n := len([]rune(in.PartOfPos["l2"])); n != 200 {
		t.Errorf("Position l2: %d Zeichen, erwartet 200", n)
	}
	if in.PartOfAdd != "m9" || in.PartOfAddPos != "vorne" {
		t.Errorf("Hinzufügen: %q %q", in.PartOfAdd, in.PartOfAddPos)
	}
	if len(in.SuppliesShown) != 1 || in.SuppliesAdd != "x1" || len(in.SuppliesKeep) != 0 {
		t.Errorf("Versorgt: %+v", in)
	}
}

func TestAssetLinkSetCount(t *testing.T) {
	var s assetLinkSet
	if s.Count() != 0 {
		t.Fatal("leer")
	}
	s.LocatedAt = &assetLink{}
	s.PartOf = []assetLink{{}, {}}
	s.Incoming = []assetLink{{}}
	if s.Count() != 4 {
		t.Errorf("Count = %d, erwartet 4", s.Count())
	}
}

func TestAssetLinksRouteGated(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	_, perm, ref, gotID, hit := matchGate("POST", "/infrastructure/"+id+"/links")
	if !hit || perm != "infrastructure.edit" || ref != "infrastructure" || gotID != id {
		t.Errorf("Regel: hit=%v perm=%q ref=%q id=%q", hit, perm, ref, gotID)
	}
	if _, _, _, _, hit := matchGate("GET", "/infrastructure/"+id+"/links"); hit {
		t.Error("GET darf keine Regel treffen")
	}
}

func assetLinkEditPage(t *testing.T, d InfraDetailData) string {
	t.Helper()
	return renderPage(t, loadTestTemplates(t), "infra_detail", d)
}

func TestAssetLinksEditRender(t *testing.T) {
	base := InfraDetailData{
		Node:            InfraNodeView{ID: "n1", Name: "Stapler", Type: "vehicle", TypeLabel: "Fahrzeug"},
		Types:           infraTypes,
		HideMachineTabs: true,
		Links: assetLinkSet{
			LocatedAt: &assetLink{ID: "l1", Role: "located_at", Other: assetLinkEnd{ID: "h9"}},
			PartOf: []assetLink{{ID: "l2", Role: "part_of", Position: "Zylinder links",
				Other: assetLinkEnd{ID: "m1", Visible: true, Path: "Halle A › Presse 3"}}},
		},
	}
	base.CanEditInfra = true
	out := assetLinkEditPage(t, base)
	mustContain(t, "Anlagen-Stammdaten", out,
		`action="/infrastructure/n1/links"`, "Anlage einer anderen Abteilung – bleibt erhalten",
		`name="located_at" value="h9"`, `name="located_at_from" value="h9"`,
		`name="part_of_shown" value="l2"`, `name="part_of_pos_l2" value="Zylinder links"`,
		`id="al-partof-id" name="part_of_add"`, `#al-partof-pick [data-infra-node="n1"]`)
	for _, bad := range []string{`id="al-located-id"`, `name="supplies_add"`, "Standort: Anlage nicht mehr aktiv"} {
		if strings.Contains(out, bad) {
			t.Errorf("unerwartet: %s", bad)
		}
	}

	// Versorgt erlaubt: Auswahl da
	sup := base
	sup.LinkSupplies = true
	mustContain(t, "Versorgt erlaubt", assetLinkEditPage(t, sup), `name="supplies_add"`)

	// nach einem Typwechsel: Zeilen bleiben entfernbar, aber nichts mehr hinzufügbar
	old := base
	old.Links.Supplies = []assetLink{{ID: "l3", Role: "supplies", Other: assetLinkEnd{ID: "s1", Visible: true, Path: "Werk › Leitung"}}}
	out = assetLinkEditPage(t, old)
	mustContain(t, "Versorgt (alt)", out, `name="supplies_shown" value="l3"`, `name="supplies_keep"`, "gibt es nur bei Druckgeräten")
	if strings.Contains(out, `name="supplies_add"`) {
		t.Error("Hinzufügen bei nicht erlaubtem Typ")
	}
	if strings.Contains(assetLinkEditPage(t, base), ">Versorgt<") {
		t.Error("Abschnitt Versorgt ohne Zeilen bei einem Fahrzeug")
	}

	// sichtbarer, inaktiver Standort: Hinweis, Picker vorbelegt, Anlage selbst ausgeblendet
	ina := base
	ina.Links.LocatedAt = &assetLink{ID: "l1", Role: "located_at",
		Other: assetLinkEnd{ID: "h5", Visible: true, Inactive: true, Path: "Werk › Halle 5"}}
	mustContain(t, "Standort inaktiv", assetLinkEditPage(t, ina),
		"Standort: Anlage nicht mehr aktiv", `id="al-located-pick"`, `name="located_at_from" value="h5"`,
		`id="al-located-id" name="located_at" value="h5"`, `#al-located-pick [data-infra-node="n1"]`)

	// ohne Recht: kein Formular
	ro := base
	ro.CanEditInfra = false
	if strings.Contains(assetLinkEditPage(t, ro), `/links"`) {
		t.Error("Formular ohne Recht")
	}

	// Laden gescheitert: Meldung statt Formular
	bad := base
	bad.LinkErr = errors.New("x")
	out = assetLinkEditPage(t, bad)
	if !strings.Contains(out, "Verknüpfungen konnten nicht geladen werden.") || strings.Contains(out, `/infrastructure/n1/links"`) {
		t.Error("Ladefehler falsch angezeigt")
	}
}

func TestAssetLinksConstructionFields(t *testing.T) {
	has := func(f string) bool {
		for _, w := range constructionWriteFields {
			if w == f {
				return true
			}
		}
		return false
	}
	for _, f := range []string{"located_at", "part_of_add", "supplies_add"} {
		if !has(f) {
			t.Errorf("%s fehlt in constructionWriteFields", f)
		}
	}
	for _, f := range []string{"located_at_from", "part_of_shown", "part_of_keep", "supplies_shown", "supplies_keep", "part_of_add_pos"} {
		if constructionWriteFieldsIgnore[f] == "" {
			t.Errorf("%s fehlt in constructionWriteFieldsIgnore", f)
		}
	}
}
