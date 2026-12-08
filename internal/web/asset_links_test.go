package web

import (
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
