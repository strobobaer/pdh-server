package web

import (
	"strings"
	"testing"
)

// Band der Seite „Infrastruktur“ (0.82.145, infra_ribbon.go).

func infraBase(edit bool) *BaseData {
	return &BaseData{Lang: "de", Page: "infrastructure", NewFrame: true, CanEditInfra: edit}
}

func TestInfraRibbonStd(t *testing.T) {
	b := infraBase(true)
	a := pageActions(b)
	// einzige Gruppe neben den Standardtasten: „Stammdaten“ (Hersteller, Kostenstelle – 0.90.0)
	if a.Std == nil || a.Std.Kind != "infrastructure" || len(a.Band) != 1 || a.Band[0].Label != "Stammdaten" {
		t.Fatalf("Std: %+v, Band: %+v", a.Std, a.Band)
	}
	items := stdBar(b, a.Std)
	if got := stdKeys(items); got != "new,save,copy,paste,bulk,cancel,cut,mark" {
		t.Fatalf("Tasten: %s", got)
	}
	new, _ := stdByKey(b, a.Std, stdNew)
	if new.Label != "Neuer Eintrag" || new.Arg != "call:new" || new.Why != "" {
		t.Errorf("Plus: %+v", new)
	}
	for _, k := range []stdKey{stdCopy, stdCut, stdMark} {
		if it, _ := stdByKey(b, a.Std, k); it.Idle == "" || it.Why != "" {
			t.Errorf("%s: grau nur bis zur Auswahl erwartet: %+v", k, it)
		}
	}
	if it, _ := stdByKey(b, a.Std, stdPaste); it.Idle == "" || it.Clip != "infrastructure" {
		t.Errorf("Einfügen: %+v", it)
	}
	if it, _ := stdByKey(b, a.Std, stdMark); it.Arg != "infrastructure" {
		t.Errorf("Vormerken: %+v", it)
	}
	if it, _ := stdByKey(b, a.Std, stdBulk); it.Arg != "call:bulk" || it.Why != "" {
		t.Errorf("Sammelanlegen: %+v", it)
	}
}

// Einfügen nach Ausschneiden geht über dieselbe Route wie das Ziehen (tree_move.go, treeMoveMu).
func TestInfraRibbonPasteUsesMoveRoute(t *testing.T) {
	js := uiFile(t, "pdh-std.js")
	if !strings.Contains(js, "window.pdhTreeDrop(c.id, s.id)") {
		t.Error("Einfügen nach Ausschneiden geht nicht über pdhTreeDrop")
	}
	drag := uiFile(t, "pdh-tree-drag.js")
	if !strings.Contains(drag, "window.pdhTreeDrop = function") || !strings.Contains(drag, "/move") {
		t.Error("pdhTreeDrop ruft die Verschiebe-Route nicht")
	}
	page := readTemplate(t, "infrastructure.gohtml")
	for _, want := range []string{"pdhStd.register(", "'infra-copy'"} {
		if !strings.Contains(page, want) {
			t.Errorf("infrastructure.gohtml ohne %q", want)
		}
	}
}

func TestInfraRibbonRights(t *testing.T) {
	b := infraBase(false)
	a := pageActions(b)
	for _, k := range []stdKey{stdNew, stdSave, stdPaste, stdBulk, stdCancel, stdCut, stdMark} {
		it, _ := stdByKey(b, a.Std, k)
		if it.Why != infraRightWhy(b) || it.Action != "" || it.Arg != "" {
			t.Errorf("%s ohne Recht nicht grau mit Grund: %+v", k, it)
		}
	}
	if it, _ := stdByKey(b, a.Std, stdCopy); it.Why != "" || it.Clip != "infrastructure" {
		t.Errorf("Kopieren bleibt zum Merken möglich: %+v", it)
	}
	// Anlagenseite selbst: noch ohne Standardtasten
	b.reqPath = "/infrastructure/abc"
	if pageActions(b).Std != nil {
		t.Error("Anlagenseite mit Standardtasten")
	}
}
