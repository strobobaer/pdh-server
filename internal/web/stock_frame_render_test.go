package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Querschnittstests Baum und Detail – Paket 2 Material (0.82.100, B8): die Lagerseiten
// Ende zu Ende im neuen und im klassischen Rahmen gerendert – ohne Datenbank, Daten von
// Hand (Fälle des Wächters classicStockCases), Rechte über hasPermHook (Rolle „alles“
// bzw. „nichts“). Gleiches Muster wie work_frame_render_test.go (Paket 1).

// sfrPages: Seite (Vorlage) → Kennung des Lager-Rahmens, Seitenkennung, Pfad und Ansicht.
var sfrPages = []struct {
	tmpl, frame, page, path, view string
}{
	{"inventory", "parts", "inventory", "/inventory", "tree"},
	{"inventory_detail", "part", "inventory", "/inventory/s1", "detail"},
	{"storage", "storage", "storage", "/storage", "tree"},
	{"storage_detail", "storage-node", "storage", "/storage/r1", "detail"},
	{"inventory_movements", "moves", "inventory-movements", "/inventory/movements", "tree"},
}

// sfrRender: Seite wie der Handler – attachStockTree baut Baum und Menüband, danach
// Rendern über frameTemplateName.
func sfrRender(t *testing.T, i int, newFrame, all bool) (string, *BaseData) {
	t.Helper()
	p := sfrPages[i]
	cs := classicStockCases(t)[p.tmpl][0].data
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return all }}
	r := withTestUser(httptest.NewRequest("GET", p.path, nil))
	can := wrAllowNone
	if all {
		can = wrAllowAll
	}
	prep := func(b *BaseData) {
		b.Lang, b.Page, b.NewFrame = "de", p.page, newFrame
		b.Look = b.Brand.DefaultLook()
		b.navCan, b.reqQuery = can, r.URL.Query()
	}
	lc := &stockListCtx{Scope: &stockScope{All: all}, Nodes: stockTestNodes(), NodesOK: true, RowsOK: true, Totals: true, Total: 1, Value: "1,00 €"}
	var out string
	var base *BaseData
	switch d := cs.(type) {
	case InventoryListData:
		prep(&d.BaseData)
		h.attachStockTree(r, &d.BaseData, p.frame, stockSel{}, lc)
		out, base = renderFrameForTest(t, p.tmpl, d), &d.BaseData
	case PartDetailData:
		prep(&d.BaseData)
		h.attachStockTree(r, &d.BaseData, p.frame, stockSel{PartID: d.Part.ID}, lc)
		out, base = renderFrameForTest(t, p.tmpl, d), &d.BaseData
	case StoragePageData:
		prep(&d.BaseData)
		h.attachStockTree(r, &d.BaseData, p.frame, stockSel{}, lc)
		out, base = renderFrameForTest(t, p.tmpl, d), &d.BaseData
	case StorageDetailData:
		d.CanEdit, d.CanCreate = all, all
		prep(&d.BaseData)
		h.attachStockTree(r, &d.BaseData, p.frame, stockSel{NodeID: d.ID}, lc)
		out, base = renderFrameForTest(t, p.tmpl, d), &d.BaseData
	case MovementsData:
		prep(&d.BaseData)
		h.attachStockTree(r, &d.BaseData, p.frame, stockSel{}, lc)
		out, base = renderFrameForTest(t, p.tmpl, d), &d.BaseData
	default:
		t.Fatalf("%s: unbekannte Daten %T", p.tmpl, cs)
	}
	return out, base
}

// Je Seite im neuen Rahmen: Baum, Suchfeld im Band, Gruppe „Neu“ und „Ansichten“, genau
// eine <h1>, Reiter der Detailseiten nur im Band (rec-tabs im Inhalt versteckt), Auswahl
// „Reiter“ am Detail.
func TestStockPagesFrameLayout(t *testing.T) {
	for i, p := range sfrPages {
		out, b := sfrRender(t, i, true, true)
		if b.Stock == nil {
			t.Fatalf("%s: Stock fehlt", p.tmpl)
		}
		for _, want := range []string{`<div class="wt"`, `role="tree"`, `class="wt-tree" data-block="tree"`,
			`class="wt-main" data-block="detail"`, `class="ribbon-search" role="search"`, `data-frame-search role="combobox"`,
			`data-wt-view="` + p.view + `"`, uiURL("worktree.css"), uiURL("pdh-tree.js")} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: ohne %q", p.tmpl, want)
			}
		}
		for _, g := range []string{"Neu", "Buchen", "Ansichten"} {
			if !strings.Contains(out, `<div class="ribbon-group" role="group" aria-label="`+g+`">`) {
				t.Errorf("%s: Gruppe %q nicht gerendert", p.tmpl, g)
			}
		}
		if n := len(h1Re.FindAllString(out, -1)); n != 1 {
			t.Errorf("%s: %d <h1> – erwartet genau eine", p.tmpl, n)
		}
		detail := p.frame == "part" || p.frame == "storage-node"
		if detail {
			if !strings.Contains(out, `aria-label="Reiter">`) {
				t.Errorf("%s: Gruppe „Reiter“ fehlt im Band", p.tmpl)
			}
			if !strings.Contains(out, `class="rec-tabs"`) {
				t.Errorf("%s: rec-tabs fehlt (wird per CSS versteckt)", p.tmpl)
			}
		}
	}
}

// Klassischer Rahmen: kein Baum, kein worktree.css, kein Menüband, <h1> bzw. Kopf wie vorher.
func TestStockPagesTabsHiddenByCSS(t *testing.T) {
	css, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "worktree.css"))
	if err != nil || !strings.Contains(string(css), ".wt-main .rec-tabs{display:none}") {
		t.Errorf("worktree.css versteckt rec-tabs im Detail nicht: %v", err)
	}
}

func TestStockPagesClassicFrame(t *testing.T) {
	for i, p := range sfrPages {
		out, b := sfrRender(t, i, false, true)
		if b.Stock != nil || b.Ribbon != nil {
			t.Errorf("%s: Stock oder Menüband im klassischen Rahmen", p.tmpl)
		}
		for _, bad := range []string{`class="wt"`, "worktree.css", "pdh-tree.js", `class="ribbon"`, "wt-dtitle"} {
			if strings.Contains(out, bad) {
				t.Errorf("%s: klassisch mit %q", p.tmpl, bad)
			}
		}
		if !h1Re.MatchString(out) {
			t.Errorf("%s: klassisch ohne <h1>", p.tmpl)
		}
		if p.frame == "parts" || p.frame == "part" || p.frame == "storage-node" {
			if !strings.Contains(out, `class="rec-head"`) && !strings.Contains(out, `class="rec-tabs"`) {
				t.Errorf("%s: klassisch ohne rec-head/rec-tabs", p.tmpl)
			}
		}
	}
}

// Jede Taste ist für alle da: gleiche Schlüssel mit „alles“ und „nichts“; ohne Recht
// grau mit Grund (aria-disabled, title) und per Tab erreichbar (kein disabled-Attribut).
func TestStockPagesEveryButtonPresent(t *testing.T) {
	for i, p := range sfrPages {
		_, ball := sfrRender(t, i, true, true)
		nout, bnone := sfrRender(t, i, true, false)
		tall, tnone := wfrPageTab(t, ball), wfrPageTab(t, bnone)
		if len(tall.Groups) != len(tnone.Groups) {
			t.Fatalf("%s: %d bzw. %d Gruppen", p.tmpl, len(tall.Groups), len(tnone.Groups))
		}
		for gi := range tall.Groups {
			ia, in := tall.Groups[gi].Items, tnone.Groups[gi].Items
			if wrItemKeys(ia) != wrItemKeys(in) {
				t.Errorf("%s/%s: Tasten alles=%s nichts=%s", p.tmpl, tall.Groups[gi].Label, wrItemKeys(ia), wrItemKeys(in))
			}
		}
		for _, g := range []string{"Neu", "Buchen"} {
			for _, it := range wfrGroup(tnone, g) {
				if it.Why == "" {
					t.Errorf("%s/%s: %s ohne Recht nicht grau", p.tmpl, g, it.Key)
				}
			}
		}
		if !strings.Contains(nout, `aria-disabled="true"`) || !strings.Contains(nout, `title="Dafür fehlt das Recht`) {
			t.Errorf("%s ohne Recht: keine ausgegraute Taste mit Grund", p.tmpl)
		}
		if strings.Contains(nout, `class="ribbon-btn" disabled`) {
			t.Errorf("%s: Taste mit disabled-Attribut (nicht per Tab erreichbar)", p.tmpl)
		}
	}
}

// Neu-anlegen- und Fertigstellen-Assistent fehlen auf keiner Lagerseite im neuen Rahmen
// (Vorgabe 25.11.2026, Entwurf 0.90.0 Abschnitt 10.11).
func TestStockPagesHaveWizards(t *testing.T) {
	for i, p := range sfrPages {
		out, _ := sfrRender(t, i, true, true)
		all := withUIScripts(t, out)
		for _, want := range []string{`id="crw"`, `id="cw"`, "window.pdhCreate", "window.pdhComplete"} {
			if !strings.Contains(all, want) {
				t.Errorf("%s: ohne %q", p.tmpl, want)
			}
		}
	}
}
