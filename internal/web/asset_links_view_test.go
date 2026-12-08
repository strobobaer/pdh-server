package web

import (
	"strings"
	"testing"
)

func TestAssetLinkHistoryText(t *testing.T) {
	names := map[string]string{"h3": "Halle 3", "h5": "Halle 5", "s1": "Stapler 2", "x": assetLinkForeign, "gone": assetLinkDeleted}
	lbl := func(id string) string { return names[id] }
	id := func(s string) string { return s }
	cases := []struct{ field, old, new, want string }{
		{"link_located_at", "h3", "h5", "Standort: Halle 3 → Halle 5"},
		{"link_located_at", "", "h5", "Standort: – → Halle 5"},
		{"link_located_at", "gone", "", "Standort: gelöschte Anlage → –"},
		{"link_part_of", "", "h3", "Gehört zu: Halle 3 hinzugefügt"},
		{"link_supplies", "h3", "", "Versorgt: Halle 3 entfernt"},
		{"linked_located_at", "", "s1", "Stapler 2 steht jetzt hier"},
		{"linked_located_at", "gone", "", "gelöschte Anlage steht nicht mehr hier"},
		{"linked_part_of", "x", "", "Anlage einer anderen Abteilung gehört nicht mehr hierzu"},
		{"linked_supplies", "", "s1", "Wird jetzt von Stapler 2 versorgt"},
		{"link_position", "Zyl. A", "Zyl. B", "Position: Zyl. A → Zyl. B"},
	}
	for _, c := range cases {
		got := assetLinkHistoryText(c.field, c.old, c.new, lbl, id)
		if got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.field, got, c.want)
		}
		for _, k := range []string{"h3", "s1", "x"} {
			if got == k || strings.Contains(got, " "+k+" ") {
				t.Errorf("%s: Kennung %q im Text %q", c.field, k, got)
			}
		}
	}
	if assetLinkHistoryText("anderes", "a", "b", lbl, id) != "" {
		t.Error("unbekanntes Feld muss leer bleiben")
	}
	// Satzbausteine werden übersetzt
	en := func(s string) string {
		if s == "%s steht jetzt hier" {
			return "%s is now here"
		}
		return s
	}
	if got := assetLinkHistoryText("linked_located_at", "", "s1", lbl, en); got != "Stapler 2 is now here" {
		t.Errorf("Übersetzung: %q", got)
	}
}

func TestAssetLinkGroupsRender(t *testing.T) {
	id := func(s string) string { return s }
	set := assetLinkSet{
		LocatedAt: &assetLink{Role: roleLocatedAt, Other: assetLinkEnd{ID: "h", Name: "Halle 3", Type: "building", TypeLabel: "Gebäude", TypeIcon: "ti-building", Visible: true}},
		Incoming: []assetLink{
			{Role: rolePartOf, Position: "Zyl. A", Other: assetLinkEnd{ID: "p", Name: "Presse", Type: "machine", TypeLabel: "Anlage", Group: "Maschinen", Visible: true, NextDue: "01.02.2027"}},
			{Role: roleLocatedAt, Other: assetLinkEnd{ID: "geheim"}},
		},
	}
	groups := assetLinkGroupsFrom(set, id)
	if len(groups) != 2 || groups[0].Title != "Standort und Zugehörigkeit" || groups[1].Title != "Zugeordnete Betriebsmittel" {
		t.Fatalf("Gruppen: %+v", groups)
	}
	in := groups[1].Items
	if len(in) != 2 {
		t.Fatalf("eingehend: %+v", in)
	}
	if in[0].URL != "/infrastructure/p" || !strings.Contains(in[0].Sub, "Zyl. A") || !strings.Contains(in[0].Sub, "nächste Prüfung 01.02.2027") {
		t.Errorf("sichtbare Zeile: %+v", in[0])
	}
	if in[1].Label != assetLinkForeign || in[1].URL != "" || in[1].Sub != "Standort" || strings.Contains(in[1].Label+in[1].Sub, "geheim") {
		t.Errorf("unsichtbare Zeile: %+v", in[1])
	}
	if len(assetLinkGroupsFrom(assetLinkSet{}, id)) != 0 {
		t.Error("leere Gruppen müssen fehlen")
	}
}
