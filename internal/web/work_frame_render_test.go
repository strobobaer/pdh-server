package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// Querschnittstests Baum und Detail (0.82.98, Plan A7): die fünf Vorgangsseiten
// Ende zu Ende im neuen und im klassischen Rahmen gerendert – ohne Datenbank, Daten
// von Hand, Rechte über hasPermHook (Rolle „alles“ bzw. „nichts“). Grundlage sind
// die Fälle des Wächters „klassisch unverändert“ (classicWorkCases, workGoldenAreas).

var wfrKinds = []string{"fault", "ticket", "task", "maintenance", "setup"}

var wfrDetailPage = map[string]string{"fault": "fault_detail", "ticket": "ticket_detail", "task": "task_detail",
	"maintenance": "maintenance_detail", "setup": "setup_detail"}

// wfrNodes: Anlagenbaum passend zu den Testkarten (InfraID „i1“).
func wfrNodes() []InfraNodeView {
	return []InfraNodeView{{ID: "h1", Name: "Halle", Type: "building", Children: []InfraNodeView{
		{ID: "i1", Name: "Presse 3", Type: "plant"}}}}
}

func wfrCan(all bool) func(string) bool {
	if all {
		return wrAllowAll
	}
	return wrAllowNone
}

// wfrPrep: BaseData wie baseData im Betrieb (die Teile, die der Rahmen braucht).
func wfrPrep(b *BaseData, k workKind, r *http.Request, newFrame, all bool) {
	b.Lang = "de"
	b.Page = k.Page
	b.NewFrame = newFrame
	b.Look = b.Brand.DefaultLook()
	b.navCan = wfrCan(all)
	b.reqQuery = r.URL.Query()
	if b.Title == "" {
		b.Title = k.Title
	}
}

// wfrRender: Liste (detail=false) bzw. Detailseite einer Art wie der Handler –
// attachWorkTree baut Work und Menüband, danach Rendern über frameTemplateName.
func wfrRender(t *testing.T, kind string, detail, newFrame, all bool) (string, *BaseData) {
	t.Helper()
	k := workKinds[kind]
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return all }}
	if !detail {
		r := withTestUser(httptest.NewRequest("GET", k.Base+"?tab=items&chip=open", nil))
		a := workGoldenAreas(kind)["items"]
		a.open, a.nodes = a.Items, wfrNodes()
		if kind == "maintenance" {
			a.Extra = workExtraLinks(kind)
			d := MaintenancePageData{View: "area", Area: a}
			wfrPrep(&d.BaseData, k, r, newFrame, all)
			h.attachWorkTree(r, &d.BaseData, kind, workSel{}, &d.Area)
			return renderFrameForTest(t, "maintenance", d), &d.BaseData
		}
		d := WorkBoardData{Area: a}
		wfrPrep(&d.BaseData, k, r, newFrame, all)
		h.attachWorkTree(r, &d.BaseData, kind, workSel{}, &d.Area)
		return renderFrameForTest(t, "work_board", d), &d.BaseData
	}
	page := wfrDetailPage[kind]
	cc := classicWorkCases(t)[page][0].data
	attach := func(b *BaseData, id, infra string, open bool) *http.Request {
		r := withTestUser(httptest.NewRequest("GET", k.Base+"/"+id, nil))
		wfrPrep(b, k, r, newFrame, all)
		h.attachWorkTree(r, b, kind, workSel{ID: id, InfraID: infra, Open: open}, nil)
		return r
	}
	switch d := cc.(type) {
	case FaultDetailData:
		attach(&d.BaseData, d.Fault.ID, d.Fault.InfraID, true)
		return renderFrameForTest(t, page, d), &d.BaseData
	case TicketDetailData:
		attach(&d.BaseData, d.Ticket.ID, d.Ticket.InfraID, true)
		return renderFrameForTest(t, page, d), &d.BaseData
	case TaskDetailData:
		attach(&d.BaseData, d.Task.ID, d.Task.InfraID, d.Task.CanResolve)
		return renderFrameForTest(t, page, d), &d.BaseData
	case MaintenanceTaskDetailData:
		attach(&d.BaseData, d.Task.ID, d.Task.InfraID, d.Task.IsOpen)
		return renderFrameForTest(t, page, d), &d.BaseData
	case SetupDetailData:
		id := d.ID
		if id == "" {
			id = "s1"
		}
		attach(&d.BaseData, id, d.InfraID, true)
		return renderFrameForTest(t, page, d), &d.BaseData
	}
	t.Fatalf("%s: unbekannte Daten %T", page, cc)
	return "", nil
}

// wfrPageTab: Reiter des Menübands, an dem das Band der Seite hängt.
func wfrPageTab(t *testing.T, b *BaseData) ribbonTab {
	t.Helper()
	for _, tb := range b.Ribbon {
		if tb.Page {
			return tb
		}
	}
	t.Fatalf("kein Reiter der Seite im Menüband: %+v", b.Ribbon)
	return ribbonTab{}
}

func wfrGroup(tb ribbonTab, label string) []ribbonItem {
	for _, g := range tb.Groups {
		if g.Label == label {
			return g.Items
		}
	}
	return nil
}

// attachWorkTree baut das Menüband neu: danach hat der Reiter der Seite die Gruppen
// Neu, Bearbeiten, Vorgang, Ansichten (Plan A3/A4).
func TestAttachWorkTreeRebuildsRibbon(t *testing.T) {
	for _, kind := range wfrKinds {
		for _, detail := range []bool{false, true} {
			_, b := wfrRender(t, kind, detail, true, true)
			if b.Work == nil {
				t.Fatalf("%s detail=%v: Work fehlt", kind, detail)
			}
			tb := wfrPageTab(t, b)
			var labels []string
			for _, g := range tb.Groups {
				labels = append(labels, g.Label)
			}
			got := strings.Join(labels, "|")
			for _, want := range []string{"Neu", "Bearbeiten", "Vorgang", "Ansichten"} {
				if wfrGroup(tb, want) == nil {
					t.Errorf("%s detail=%v: Gruppe %q fehlt (%s)", kind, detail, want, got)
				}
			}
			if !strings.HasPrefix(got, "Neu|Bearbeiten|Vorgang|Ansichten") {
				t.Errorf("%s detail=%v: Reihenfolge %s", kind, detail, got)
			}
			if !detail && wfrGroup(tb, "Liste") == nil {
				t.Errorf("%s: Gruppe Liste fehlt auf der Liste", kind)
			}
		}
	}
	// klassisch: kein Menüband
	for _, kind := range wfrKinds {
		if _, b := wfrRender(t, kind, true, false, true); b.Work != nil || b.Ribbon != nil {
			t.Errorf("%s klassisch: Work/Ribbon gesetzt", kind)
		}
	}
}

var wfrH1Re = regexp.MustCompile(`<h1[\s>]`)

// Je Art Liste und Detail im neuen Rahmen: Baum, Suchfeld im Band (nicht in der
// Reiterliste), Gruppen Neu/Bearbeiten/Vorgang/Ansichten, genau eine <h1>; ohne Recht
// ausgegraute Tasten mit Grund.
func TestWorkPagesFrameLayout(t *testing.T) {
	for _, kind := range wfrKinds {
		for _, detail := range []bool{false, true} {
			name := kind + map[bool]string{false: "/liste", true: "/detail"}[detail]
			out, _ := wfrRender(t, kind, detail, true, true)
			for _, want := range []string{`<div class="wt" data-wt-kind="` + kind + `"`, `role="tree"`, `class="wt-tree" data-block="tree"`,
				`class="wt-main" data-block="detail"`, `class="ribbon-search" role="search"`, `data-frame-search role="combobox"`,
				`id="rs-list"`, uiURL("worktree.css"), uiURL("pdh-tree.js")} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: ohne %q", name, want)
				}
			}
			view := map[bool]string{false: "tree", true: "detail"}[detail]
			if !strings.Contains(out, `data-wt-view="`+view+`"`) {
				t.Errorf("%s: Ansicht nicht %q", name, view)
			}
			for _, g := range []string{"Neu", "Bearbeiten", "Vorgang", "Ansichten"} {
				if !strings.Contains(out, `<div class="ribbon-group" role="group" aria-label="`+g+`">`) {
					t.Errorf("%s: Gruppe %q nicht gerendert", name, g)
				}
			}
			// Suchfeld neben, nicht in der Reiterliste
			i, j := strings.Index(out, `role="tablist"`), strings.Index(out, `class="ribbon-search"`)
			if i < 0 || j < i {
				t.Errorf("%s: Reiterliste oder Suchfeld fehlt", name)
			} else if !strings.HasSuffix(out[:j], `</button></div><div `) { // Reiterliste ist vor dem Suchfeld geschlossen
				t.Errorf("%s: Suchfeld steht in der Reiterliste", name)
			}
			if n := len(wfrH1Re.FindAllString(out, -1)); n != 1 {
				t.Errorf("%s: %d <h1> – erwartet genau eine", name, n)
			}
			// ohne gewählten Vorgang: Bearbeiten grau mit Grund „links wählen“
			if !detail && !strings.Contains(out, `title="Erst einen Vorgang wählen – in der Liste oder links im Baum."`) {
				t.Errorf("%s: Bearbeiten ohne Grund „Erst einen Vorgang wählen – in der Liste oder links im Baum.“", name)
			}
			// ohne Rechte: ausgegraute Tasten mit Grund. Auf der Liste von Störungen und
			// Tickets darf jeder melden bzw. anlegen – dort ist nur „links wählen“ grau.
			none, _ := wfrRender(t, kind, detail, true, false)
			if !strings.Contains(none, `aria-disabled="true"`) {
				t.Errorf("%s ohne Recht: keine ausgegraute Taste", name)
			}
			freeNew := kind == "fault" || kind == "ticket"
			if (detail || !freeNew) && !strings.Contains(none, `title="Dafür fehlt das Recht`) {
				t.Errorf("%s ohne Recht: keine Taste mit Grund „Dafür fehlt das Recht“", name)
			}
		}
	}
}

// Neu-anlegen- und Fertigstellen-Assistent fehlen auf keiner der Vorgangsseiten im
// neuen Rahmen (Vorgabe 25.11.2026, Entwurf 0.90.0 Abschnitt 10.11).
func TestWorkPagesHaveWizards(t *testing.T) {
	for _, kind := range wfrKinds {
		for _, detail := range []bool{false, true} {
			out, _ := wfrRender(t, kind, detail, true, true)
			all := withUIScripts(t, out)
			for _, want := range []string{`id="crw"`, `id="cw"`, "window.pdhCreate", "window.pdhComplete"} {
				if !strings.Contains(all, want) {
					t.Errorf("%s detail=%v: ohne %q", kind, detail, want)
				}
			}
		}
	}
}

// Klassischer Rahmen: kein Baum, kein worktree.css, Reiterleiste und Seitenkopf wie
// vorher, kein Menüband.
func TestWorkPagesClassicFrame(t *testing.T) {
	for _, kind := range wfrKinds {
		for _, detail := range []bool{false, true} {
			name := kind + map[bool]string{false: "/liste", true: "/detail"}[detail]
			out, b := wfrRender(t, kind, detail, false, true)
			if b.Work != nil || b.Ribbon != nil {
				t.Errorf("%s: Work oder Menüband im klassischen Rahmen", name)
			}
			for _, bad := range []string{`class="wt"`, "worktree.css", "pdh-tree.js", `class="ribbon"`, "wt-dtitle", `data-list-cols="work-`} {
				if strings.Contains(out, bad) {
					t.Errorf("%s: klassisch mit %q", name, bad)
				}
			}
			want := `class="mt-head"`
			if detail {
				want = `class="rec-tabs"`
			}
			if !strings.Contains(out, want) {
				t.Errorf("%s: klassisch ohne %q", name, want)
			}
			if !detail && !strings.Contains(out, `class="rec-tabs mt-tabs"`) { // Reiterleiste wa-nav
				t.Errorf("%s: klassisch ohne Reiterleiste wa-nav", name)
			}
		}
	}
}

// Entwurf 7 „jede Taste vorhanden“: je Art und Rolle („alles“ / „nichts“) dieselben
// Tasten in Neu und Bearbeiten; ohne Recht ist jede Taste ausgegraut, mit Grund im
// title – außer Neu-Tasten, die jeder Angemeldete darf (Störung melden, Ticket anlegen),
// und Drucken/Zeit starten am gewählten Vorgang (kein Recht am Vorgang nötig).
func TestWorkPagesEveryButtonPresent(t *testing.T) {
	keys := func(items []ribbonItem) string {
		var k []string
		for _, it := range items {
			k = append(k, it.Key)
		}
		return strings.Join(k, ",")
	}
	for _, kind := range wfrKinds {
		for _, detail := range []bool{false, true} {
			name := kind + map[bool]string{false: "/liste", true: "/detail"}[detail]
			_, ball := wfrRender(t, kind, detail, true, true)
			nout, bnone := wfrRender(t, kind, detail, true, false)
			tall, tnone := wfrPageTab(t, ball), wfrPageTab(t, bnone)
			for _, g := range []string{"Neu", "Bearbeiten"} {
				ia, in := wfrGroup(tall, g), wfrGroup(tnone, g)
				if len(ia) == 0 || keys(ia) != keys(in) {
					t.Errorf("%s %s: Tasten alles=%s nichts=%s", name, g, keys(ia), keys(in))
				}
				for i, it := range in {
					free := g == "Neu" && i < len(workNewDefs[kind]) && workNewDefs[kind][i].Perm == ""
					// Drucken und Zeit starten prüfen kein Recht am Vorgang (Plan A3, Tabelle) –
					// am gewählten, offenen Vorgang ohne laufende Zeit also bunt.
					if detail && g == "Bearbeiten" && (it.Key == "rec-print" || it.Key == "rec-time" || (it.Key == "rec-attach" && kind != setupRef)) { // Büroklammer: wer den Vorgang sieht (apiAttachmentWrite)
						free = true
					}
					if free {
						if it.Why != "" {
							t.Errorf("%s: %s grau, obwohl jeder Angemeldete darf (%s)", name, it.Key, it.Why)
						}
						continue
					}
					if it.Why == "" {
						t.Errorf("%s %s: %s ohne Recht nicht ausgegraut", name, g, it.Key)
						continue
					}
					attr := `aria-disabled="true" title="` + template.HTMLEscapeString(it.Why) + `" aria-label="` +
						template.HTMLEscapeString(it.Label+" – "+it.Why) + `"`
					if !strings.Contains(nout, attr) {
						t.Errorf("%s %s: %s nicht mit Grund gerendert (%s)", name, g, it.Key, attr)
					}
				}
			}
			// mit allen Rechten und gewähltem Vorgang ist Bearbeiten erlaubt
			if detail {
				if it, ok := wrItemByKey(wfrGroup(tall, "Bearbeiten"), "rec-edit"); !ok || it.Why != "" {
					t.Errorf("%s: Bearbeiten mit allen Rechten grau: %+v", name, it)
				}
			}
		}
	}
}

// workNewRights (Rechte, work_frame.go) und workNewDefs (Tasten, work_ribbon.go)
// gehören zusammen: gleiche Länge, gleiche Rechte, gleiches Ziel.
func TestWorkNewDefsMatchRights(t *testing.T) {
	for _, kind := range wfrKinds {
		defs, rights := workNewDefs[kind], workNewRights[kind]
		if len(defs) == 0 || len(defs) != len(rights) {
			t.Errorf("%s: %d Tasten, %d Rechte", kind, len(defs), len(rights))
			continue
		}
		for i, d := range defs {
			if d.Perm != rights[i].Perm {
				t.Errorf("%s/%s: Recht %q ≠ %q", kind, d.Key, d.Perm, rights[i].Perm)
			}
			if target := d.Arg + d.Href; target != rights[i].Arg {
				t.Errorf("%s/%s: Ziel %q ≠ %q", kind, d.Key, target, rights[i].Arg)
			}
		}
	}
}
