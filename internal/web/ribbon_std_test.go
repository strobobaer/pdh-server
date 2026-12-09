package web

import (
	"strings"
	"testing"
)

// Standardgruppe „Bearbeiten“ im Menüband (0.82.145, ribbon_std.go).

// stdByKey: eine Standardtaste einer Seite (so, wie Band und Leiste sie zeichnen).
func stdByKey(b *BaseData, s *stdEdit, k stdKey) (ribbonItem, bool) {
	for _, it := range stdBar(b, s) {
		if it.Std == k {
			return it, true
		}
	}
	return ribbonItem{}, false
}

func stdKeys(items []ribbonItem) string {
	var out []string
	for _, it := range items {
		out = append(out, string(it.Std))
	}
	return strings.Join(out, ",")
}

func TestStdGroupOrderAndKeys(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	g := standardEditGroup(b, defaultStd(b, tplListe))
	if !g.Std || g.Label != "Bearbeiten" {
		t.Fatalf("Gruppe: %+v", g)
	}
	if got := stdKeys(g.Items); got != "new,save,copy,paste,bulk,cancel,cut,mark" {
		t.Errorf("Reihenfolge: %s", got)
	}
	for _, it := range g.Items {
		if it.Key != "std-"+string(it.Std) {
			t.Errorf("Schlüssel %q zu %q", it.Key, it.Std)
		}
	}
	if !g.Items[0].Primary {
		t.Error("das Plus ist nicht hervorgehoben")
	}
}

func TestStdWhyMakesGrey(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	for _, it := range stdBar(b, defaultStd(b, tplListe)) {
		if it.Why == "" || it.Action != "" || it.Href != "" {
			t.Errorf("%s: grau mit Grund erwartet: %+v", it.Key, it)
		}
		if out := renderRibbonItem(t, it); !strings.Contains(out, `aria-disabled="true"`) {
			t.Errorf("%s ohne aria-disabled: %s", it.Key, out)
		}
	}
}

func TestStdCockpitOnlySaveCancel(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	items := stdBar(b, defaultStd(b, tplCockpit))
	if got := stdKeys(items); got != "save,cancel" {
		t.Fatalf("Cockpit: %s", got)
	}
	for _, it := range items {
		if it.Idle == "" || it.Why != "" || it.Action != stdKeyName(it.Std) {
			t.Errorf("%s: Idle statt Why erwartet: %+v", it.Key, it)
		}
	}
}

func TestStdActionOnlyCancel(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	if got := stdKeys(stdBar(b, defaultStd(b, tplAktion))); got != "cancel" {
		t.Errorf("Aktion: %s", got)
	}
	if defaultStd(b, tplDienst) != nil || defaultStd(b, tplDruck) != nil {
		t.Error("Dienst und Druck haben keine Standardgruppe")
	}
}

func stdGroupCount(tab ribbonTab) int {
	n := 0
	for _, g := range tab.Groups {
		if g.Std {
			n++
		}
	}
	return n
}

// Auf jeder umgestellten Seite steht die Gruppe genau einmal – im Band der Seite, nie in Start.
func TestStdGroupOncePerBand(t *testing.T) {
	pages := map[string]*BaseData{}
	for _, p := range []string{"infrastructure", "dashboard"} {
		p := p
		fd := frameData(t, func(b *BaseData) { b.Page = p })
		pages[p] = &fd.BaseData
	}
	for _, c := range srCases {
		b := srBase(c.page, c.sel, true, 0)
		pages["lager-"+c.page] = b
	}
	for name, b := range pages {
		total := 0
		for _, tab := range ribbonFor(b) {
			if tab.Key == "start" && stdGroupCount(tab) != 0 {
				t.Errorf("%s: Standardgruppe in Start", name)
			}
			total += stdGroupCount(tab)
		}
		if total != 1 {
			t.Errorf("%s: Standardgruppe %d-mal im Band", name, total)
		}
	}
}

// „Zuweisen“ steht nur in Start; „Neu“ (Assistent) auch – kein zweites im Band der Seite.
func TestNewAssignOnlyInStart(t *testing.T) {
	can := wrAllowAll
	b := wrBase("fault", "", wrTestID, wrOkRec("fault"), can)
	b.IsBroker = true
	for _, tab := range ribbonFor(b) {
		for _, g := range tab.Groups {
			for _, it := range g.Items {
				switch {
				case it.Key == "assign" && tab.Key != "start":
					t.Errorf("Zuweisen im Reiter %s", tab.Key)
				case it.Key == "rec-assign", it.Key == "create" && tab.Key != "start":
					t.Errorf("doppelte Taste %s im Reiter %s", it.Key, tab.Key)
				}
			}
		}
	}
}

func TestStartAssignMenu(t *testing.T) {
	b := wrBase("fault", "", "", nil, wrAllowAll)
	b.IsBroker = true
	it, ok := startAssign(b)
	if !ok || len(it.Menu) != 2 || it.Menu[0].Key != "assign-open" || it.Menu[1].Key != "assign-this" {
		t.Fatalf("Menü: %+v", it)
	}
	if it.Menu[1].Why == "" {
		t.Error("ohne gewählten Vorgang muss „Diesen Vorgang zuweisen“ grau sein")
	}
	b = wrBase("fault", "", wrTestID, wrOkRec("fault"), wrAllowAll)
	b.IsBroker = true
	it, _ = startAssign(b)
	if it.Menu[1].Why != "" || it.Menu[1].Action != "rec-focus" {
		t.Errorf("mit Vorgang: %+v", it.Menu[1])
	}
	// ohne Vorgangsseite und ohne Vermittlerrecht: keine Taste
	if _, ok := startAssign(&BaseData{Lang: "de"}); ok {
		t.Error("Zuweisen ohne Recht")
	}
	if it, ok := startAssign(&BaseData{Lang: "de", IsBroker: true}); !ok || it.Href != "/assignments" {
		t.Errorf("einfacher Verweis: %+v", it)
	}
}

func TestDashboardBandNoDuplicateSave(t *testing.T) {
	b := &BaseData{Page: "dashboard", Lang: "de", navCan: func(string) bool { return true }, coreSec: map[string]bool{"vorgaben": true}}
	a := pageActions(b)
	for _, g := range a.Band {
		for _, it := range g.Items {
			if it.Action == "save-edit" || it.Action == "cancel-edit" {
				t.Errorf("Band: %s doppelt (steht in der Standardgruppe)", it.Action)
			}
		}
	}
	for _, it := range a.Start {
		if it.Action == "save-edit" || it.Action == "cancel-edit" {
			t.Errorf("Start: %s", it.Action)
		}
	}
	if got := stdKeys(stdBar(b, a.Std)); got != "save,cancel" {
		t.Errorf("Standardgruppe des Cockpits: %s", got)
	}
}

func TestStockRibbonStd(t *testing.T) {
	b := srBase("storage", stockSel{NodeID: srNode}, true, 0)
	a := pageActions(b)
	if a.Std == nil || a.Std.Sel != srNode || a.Std.Kind != "storage" {
		t.Fatalf("Std: %+v", a.Std)
	}
	for _, k := range []stdKey{stdNew, stdCopy, stdCut, stdBulk, stdMark} {
		if it, _ := stdByKey(b, a.Std, k); it.Why != "" {
			t.Errorf("%s mit allen Rechten grau: %s", k, it.Why)
		}
	}
	if it, _ := stdByKey(b, a.Std, stdPaste); it.Idle == "" || it.Clip != "storage" {
		t.Errorf("Einfügen: %+v", it)
	}
	// Teile: kopieren, einfügen, ausschneiden, sammelanlegen grau mit Grund
	b = srBase("part", stockSel{PartID: srPart}, true, 0)
	a = pageActions(b)
	for _, k := range []stdKey{stdCopy, stdPaste, stdCut, stdBulk} {
		if it, _ := stdByKey(b, a.Std, k); it.Why == "" {
			t.Errorf("Teil: %s nicht grau", k)
		}
	}
	// ohne Rechte: alles bis auf Kopieren-Hinweise grau
	b = srBase("storage", stockSel{NodeID: srNode}, false, 0)
	a = pageActions(b)
	for _, k := range []stdKey{stdNew, stdBulk, stdCut, stdMark} {
		if it, _ := stdByKey(b, a.Std, k); it.Why == "" {
			t.Errorf("ohne Recht: %s nicht grau", k)
		}
	}
}
