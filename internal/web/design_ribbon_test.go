package web

import (
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

func designSlots(g []ribbonGroup) map[string]bool {
	out := map[string]bool{}
	for _, x := range g {
		if x.Slot != "" {
			out[x.Slot] = true
		}
	}
	return out
}

// Je Dokumentart bekommt die Zeichenfläche die passenden Gruppen im Menüband: Menüs und „Einfügen und Schrift“ immer, die
// Werkzeugleiste nur bei Etikett, Formular und Folie.
func TestDesignEditActsGroupsPerKind(t *testing.T) {
	cases := []struct {
		kind  document.Kind
		print string
		tools bool
	}{
		{document.KindSlide, "", true},
		{document.KindLabelPart, "/inventory/labels?tpl=x", true},
		{document.KindFormFill, "", true},
		{document.KindProtocolMaintenance, "", false},
	}
	for _, c := range cases {
		b := &BaseData{Lang: "de", NewFrame: true}
		acts := designEditActs(b, designEditKindFor(c.kind, c.print), designDocRow{ID: "d1", CanEdit: true, Old: "/documents/d1"})
		slots := designSlots(acts.Band)
		if !slots["menus"] || !slots["insert"] || slots["tools"] != c.tools {
			t.Errorf("%s: Plätze %v, Werkzeuge erwartet=%v", c.kind, slots, c.tools)
		}
		var save, old, print bool
		for _, g := range acts.Band {
			for _, it := range g.Items {
				switch it.Key {
				case "design-save":
					save = it.Action == "design-cmd" && it.Arg == "save" && it.Why == ""
				case "design-old":
					old = it.Href == "/documents/d1"
				case "design-print":
					print = it.Href == c.print
				}
			}
		}
		if !save || !old || print != (c.print != "") {
			t.Errorf("%s: Speichern=%v Alter Editor=%v Drucken=%v", c.kind, save, old, print)
		}
		if len(acts.Start) != 1 || acts.Start[0].Key != "design-save" {
			t.Errorf("%s: Speichern gehört auch in „Start“: %v", c.kind, acts.Start)
		}
	}
}

// Ohne Recht ist Speichern grau mit Grund, ohne alten Editor fehlt die Taste.
func TestDesignEditActsNoRight(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	acts := designEditActs(b, designEditKindFor(document.KindSlide, ""), designDocRow{ID: "d1"})
	for _, g := range acts.Band {
		for _, it := range g.Items {
			if it.Key == "design-save" && (it.Why == "" || it.Action != "") {
				t.Errorf("Speichern ohne Recht muss grau sein: %+v", it)
			}
			if it.Key == "design-old" {
				t.Error("ohne alten Editor keine Taste")
			}
		}
	}
}

// Das Band trägt die Einhängeplätze, pdh-frame.js kennt die Aktion, das Skript hängt die Leisten um.
func TestDesignRibbonSlotsAndAction(t *testing.T) {
	found := false
	for _, a := range ribbonActions {
		found = found || a == "design-cmd"
	}
	if !found {
		t.Fatal("design-cmd fehlt in ribbonActions")
	}
	out := renderFragment(t, loadTestTemplates(t), "frame-ribbon-group", ribbonGroup{Label: "Menüs", Slot: "menus"})
	if !strings.Contains(out, `data-design-slot="menus"`) {
		t.Errorf("Einhängeplatz fehlt: %s", out)
	}
	plain := renderFragment(t, loadTestTemplates(t), "frame-ribbon-group", ribbonGroup{Label: "X", Items: []ribbonItem{{Key: "a", Label: "A", Icon: "ti-pencil", Href: "/x"}}})
	if strings.Contains(plain, "data-design-slot") {
		t.Error("Gruppen ohne Platz dürfen sich nicht ändern")
	}
	for file, wants := range map[string][]string{
		"pdh-frame.js":           {"'design-cmd'", "pdh:design"},
		"pdh-designer-insert.js": {"data-design-slot", "pdh:design", "'pdi-bar'", "dl-tools", "df-tools", "ds-tools"},
	} {
		src := uiFile(t, file)
		for _, w := range wants {
			if !strings.Contains(src, w) {
				t.Errorf("%s enthält %q nicht", file, w)
			}
		}
	}
}

// Der Arbeitsplatz zeigt keine große Dokumentarten-Tabelle mehr, der alte Editor ist keine Tabellenspalte; die Karte der
// Bestandsübernahme erscheint nur in der Verwaltung.
func TestDesignWorkplaceCalmCenter(t *testing.T) {
	tmpl := loadTestTemplates(t)
	kinds := []designKindRow{{Key: "label", Label: "Etikett", Old: "/labels/designer", OldLabel: "Etiketten-Designer", Total: 3, Migrated: 3, Active: true}}
	mig := &designMigView{Active: true, CanSwitch: true}
	out := renderPage(t, tmpl, "design", designPageData{BaseData: BaseData{Lang: "de", NewFrame: true}, Kinds: kinds, Mig: mig})
	if strings.Contains(out, "<table") || strings.Contains(out, "<th>Alter Editor</th>") {
		t.Error("keine Tabelle in der Mitte ohne gewählte Art")
	}
	if !strings.Contains(out, `class="dw-kinds"`) || !strings.Contains(out, "3 von 3") {
		t.Error("die knappe Übersicht der Dokumentarten fehlt")
	}
	if strings.Contains(out, `id="migrate"`) {
		t.Error("die Karte der Bestandsübernahme gehört in die Verwaltung")
	}
	if strings.Contains(out, "Alter Editor:") {
		t.Error("im neuen Rahmen steht der alte Editor am Baum-Eintrag, nicht in der Übersicht")
	}
	out = renderPage(t, tmpl, "design", designPageData{BaseData: BaseData{Lang: "de", NewFrame: true}, Kinds: kinds, Mig: mig, Manage: true})
	if !strings.Contains(out, `id="migrate"`) {
		t.Error("Verwaltung: Karte fehlt")
	}
	sel := &designDocRow{ID: "d1", Number: "E-1", Name: "Anlage", Edit: "/design/d/d1/edit", Old: "/labels/designer/d1?alt=1", CanEdit: true}
	out = renderPage(t, tmpl, "design", designPageData{BaseData: BaseData{Lang: "de", NewFrame: true}, Kinds: kinds, Sel: sel})
	if !strings.Contains(out, "/design/d/d1/edit") || !strings.Contains(out, "/labels/designer/d1?alt=1") {
		t.Error("gewähltes Dokument: Öffnen und alter Editor fehlen")
	}
}

// Der Baum öffnet die Übersicht (nicht die Zeichenfläche) und trägt den Verweis „Alter Editor“.
func TestDesignTreeLeafOpensOverviewWithOldLink(t *testing.T) {
	docs := []*document.Document{{ID: "d1", Kind: string(document.KindLabelPart), Number: "E-1", Name: "Anlage"}}
	rows := map[string]designDocRow{"d1": {ID: "d1", Edit: "/design/d/d1/edit", Old: "/labels/designer/d1?alt=1"}}
	v := buildDesignTree("de", docs, "", "d1", rows)
	leaf := firstTreeLeaf(v.Nodes)
	if leaf == nil {
		t.Fatalf("kein Blatt im Baum: %+v", v)
	}
	if leaf.URL != "/design?art=label.part&doc=d1" || leaf.Alt != "/labels/designer/d1?alt=1" {
		t.Errorf("Blatt: %+v", leaf)
	}
	out := renderFragment(t, loadTestTemplates(t), "work-tree-leaf", *leaf)
	if !strings.Contains(out, `class="wt-alt" href="/labels/designer/d1?alt=1"`) {
		t.Errorf("Verweis am Eintrag fehlt: %s", out)
	}
	rows["d1"] = designDocRow{ID: "d1", Edit: "/design/d/d1/edit"}
	if l := buildDesignTree("de", docs, "", "d1", rows); strings.Contains(renderFragment(t, loadTestTemplates(t), "work-tree-leaf", *firstTreeLeaf(l.Nodes)), "wt-alt") {
		t.Error("ohne alten Editor (ausgeblendet) kein Verweis")
	}
}

func firstTreeLeaf(nodes []treeNode) *treeLeaf {
	for i := range nodes {
		if len(nodes[i].Leaves) > 0 {
			return &nodes[i].Leaves[0]
		}
		if l := firstTreeLeaf(nodes[i].Children); l != nil {
			return l
		}
	}
	return nil
}

// „Zur Prüfung“ gibt es auf der Zeichenfläche nur beim Entwurf einer Art mit Prüfung (Flow); ohne Recht grau mit Grund.
func TestDesignEditActsSubmit(t *testing.T) {
	findKey := func(key string, flow *designFlow) *ribbonItem {
		b := &BaseData{Lang: "de", NewFrame: true}
		acts := designEditActs(b, designEditKindFor(document.KindFormWork, ""), designDocRow{ID: "d1", CanEdit: true, Flow: flow})
		for _, g := range acts.Band {
			for i := range g.Items {
				if g.Items[i].Key == key {
					return &g.Items[i]
				}
			}
		}
		return nil
	}
	find := func(flow *designFlow) *ribbonItem { return findKey("design-submit", flow) }
	// „Freigeben“ daneben: einreichen und freigeben in einem Schritt, sonst grau mit Grund
	if it := findKey("design-release", &designFlow{State: document.StateDraft, CanDirect: true}); it == nil || it.Action != "design-cmd" || it.Arg != "release" || it.Why != "" {
		t.Errorf("Freigeben: %+v", it)
	}
	if it := findKey("design-release", &designFlow{State: document.StateDraft, WhyDirect: "Zweite Person."}); it == nil || it.Why != "Zweite Person." || it.Action != "" {
		t.Errorf("Freigeben gesperrt: %+v", it)
	}
	if findKey("design-release", nil) != nil || findKey("design-release", &designFlow{State: document.StateReview, CanDirect: true}) != nil {
		t.Error("Freigeben ohne Entwurf")
	}
	if find(nil) != nil || find(&designFlow{State: document.StateReview}) != nil {
		t.Error("ohne Entwurf keine Taste")
	}
	if it := find(&designFlow{State: document.StateDraft, docRevFlags: docRevFlags{CanSubmit: true}}); it == nil || it.Action != "design-cmd" || it.Arg != "submit" || it.Why != "" {
		t.Errorf("Entwurf: %+v", it)
	}
	if it := find(&designFlow{State: document.StateDraft, Why: "Kein Recht."}); it == nil || it.Why != "Kein Recht." || it.Action != "" {
		t.Errorf("ohne Recht: %+v", it)
	}
}
