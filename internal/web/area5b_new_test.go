package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// Nacharbeit Paket 5b (Prüfung W1, K10): Seiten mit Anlege-Formular haben im neuen Rahmen eine
// echte Taste „Neu“ – mit Recht öffnet sie das Formular, ohne Recht steht sie grau mit dem
// echten Grund, nie mit „Hier kann nichts angelegt werden.“.

const wrongNewWhy = "Hier kann nichts angelegt werden."

// areaNewCase: Helfer mit und ohne Recht, dazu die Seite, auf der das Ziel der Taste stehen muss.
type areaNewCase struct {
	name     string
	ok, deny *stdItem
	page     string
	data     any // Seite mit Recht im neuen Rahmen (Ziel der Taste vorhanden)
}

func areaNewCases() []areaNewCase {
	b := &BaseData{Lang: "de", NewFrame: true}
	nf := BaseData{Lang: "de", NewFrame: true}
	vp := VPNPageData{BaseData: nf}
	vp.VPN.NewFrame = true
	plAbs := testPlannerData("absences")
	plAbs.BaseData = nf
	plAbs.Abs = &absenceTabData{Year: 2026, PrevYear: 2025, NextYear: 2027, Today: "2026-10-21", MonthLabel: "Oktober 2026", Month: "2026-10"}
	plMod := testPlannerData("models")
	plMod.BaseData = nf
	plMod.Setup = &setupTabData{Templates: shiftTemplates, NextMonday: "2026-10-26"}
	plNo := testPlannerData("absences")
	plNo.CanRequest, plNo.CanApprove = false, false
	plNoMod := testPlannerData("models")
	plNoMod.CanPlan = false
	topics := []trainingTopic{{ID: "t1", Name: "Stapler"}}
	return []areaNewCase{
		{"esppdh", esppdhNew(b, true, true), esppdhNew(b, false, true), "esppdh", ESPPDHPageData{BaseData: nf, CanCreate: true}},
		{"esppdh-aus", nil, esppdhNew(b, true, false), "", nil},
		{"datanet", dataNetNew(b, true), dataNetNew(b, false), "datanet", DataNetPageData{BaseData: nf, CanEdit: true}},
		{"vpn", vpnNew(b), nil, "vpn", vp},
		{"m365-vorlagen", m365New(b, true, "templates"), m365New(b, false, "templates"), "m365", M365PageData{BaseData: nf, CanManage: true, Tab: "templates"}},
		{"m365-signaturen", m365New(b, true, "signatures"), m365New(b, false, "signatures"), "", nil},
		{"schulungen-nachweis", trainingsNew(b, true, "matrix", 1), trainingsNew(b, false, "matrix", 1), "trainings", TrainingsData{BaseData: nf, CanManage: true, Topics: topics}},
		{"schulungen-katalog", trainingsNew(b, true, "topics", 1), trainingsNew(b, false, "topics", 1), "trainings", TrainingsData{BaseData: nf, CanManage: true, Tab: "topics", Topics: topics}},
		{"schulungen-leer", trainingsNew(b, true, "matrix", 0), trainingsNew(b, false, "matrix", 0), "", nil},
		{"planer-urlaub", plannerNew(b, &plAbs), plannerNew(b, &plNo), "planner", plAbs},
		{"planer-modelle", plannerNew(b, &plMod), plannerNew(b, &plNoMod), "planner", plMod},
	}
}

func TestAreaNewOpensFormOrNamesRight(t *testing.T) {
	tmpl := loadTestTemplates(t)
	for _, c := range areaNewCases() {
		if c.ok != nil {
			if c.ok.Why != "" || (c.ok.Arg == "" && c.ok.Href == "") || c.ok.Label == "" {
				t.Errorf("%s mit Recht: %+v", c.name, *c.ok)
			}
			if ids := areaNewTargets(t, c.ok.Arg); len(ids) > 0 && c.page != "" {
				out := renderPage(t, tmpl, c.page, c.data)
				for _, id := range ids {
					if !strings.Contains(out, `id="`+id+`"`) {
						t.Errorf("%s: Ziel #%s fehlt auf der Seite %s", c.name, id, c.page)
					}
				}
			}
		}
		if c.deny != nil {
			if c.deny.Why == "" || c.deny.Why == wrongNewWhy || c.deny.Arg != "" || c.deny.Href != "" {
				t.Errorf("%s ohne Recht: %+v", c.name, *c.deny)
			}
		}
	}
	// ohne Recht: der Grund nennt das echte Recht
	b := &BaseData{Lang: "de", NewFrame: true}
	plNo := testPlannerData("absences")
	plNo.CanRequest, plNo.CanApprove = false, false
	plNoMod := testPlannerData("models")
	plNoMod.CanPlan = false
	for _, c := range []struct {
		it    *stdItem
		perms []string
	}{
		{esppdhNew(b, false, true), []string{"esppdh.edit"}},
		{dataNetNew(b, false), []string{"datanet.edit"}},
		{m365New(b, false, "templates"), []string{"m365.templates.manage", permManageRoles}},
		{trainingsNew(b, false, "matrix", 1), []string{"trainings.manage"}},
		{plannerNew(b, &plNo), []string{"absences.request", "absences.approve"}},
		{plannerNew(b, &plNoMod), []string{"shifts.edit"}},
	} {
		for _, p := range c.perms {
			if !strings.Contains(c.it.Why, p) {
				t.Errorf("Grund ohne %s: %q", p, c.it.Why)
			}
		}
	}
}

// areaNewTargets: Kennungen, die „Neu“ öffnet – „show:<id>“ oder je Reiter („tabs:{…}“).
func areaNewTargets(t *testing.T, arg string) []string {
	t.Helper()
	if id, ok := strings.CutPrefix(arg, "show:"); ok {
		return []string{id}
	}
	js, ok := strings.CutPrefix(arg, "tabs:")
	if !ok {
		return nil
	}
	var m map[string]areaTabNew
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatalf("tabs: %v", err)
	}
	var ids []string
	for _, e := range m {
		if id, ok := strings.CutPrefix(e.T, "show:"); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// M365 und Schulungen wechseln Reiter ohne Neuladen: „Neu“ trägt Ziel und Beschriftung je Reiter,
// Reiter ohne Anlegen nennen einen Grund, die Beschriftung beim Laden folgt dem Reiter des Servers.
func TestAreaNewTabsFollowPane(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	parse := func(it *stdItem) map[string]areaTabNew {
		var m map[string]areaTabNew
		if err := json.Unmarshal([]byte(strings.TrimPrefix(it.Arg, "tabs:")), &m); err != nil || !strings.HasPrefix(it.Arg, "tabs:") {
			t.Fatalf("Arg %q: %v", it.Arg, err)
		}
		return m
	}
	m := parse(m365New(b, true, "settings"))
	if m["templates"].T != "show:m3-new" || m["signatures"].T != "/m365?tab=signatures&sig=new" || m["settings"].T != "" || m["settings"].W == "" {
		t.Errorf("M365 je Reiter: %+v", m)
	}
	if it := m365New(b, true, "signatures"); it.Label != "Neue Signatur" {
		t.Errorf("Beschriftung im Reiter Signaturen: %q", it.Label)
	}
	if it := m365New(b, true, "settings"); it.Label != "Neu" || it.Why != "" {
		t.Errorf("Einstellungen: %+v (pdh-std.js graut beim Laden)", *it)
	}
	tn := parse(trainingsNew(b, true, "matrix", 1))
	if tn["topics"].T != "show:trn-topic-new" || tn["*"].T != "show:trn-new" {
		t.Errorf("Schulungen je Reiter: %+v", tn)
	}
	if e := parse(trainingsNew(b, true, "matrix", 0))["*"]; e.T != "show:trn-topic-new" {
		t.Errorf("ohne Katalog: Karte im Katalog statt %+v", e)
	}
	if it := trainingsNew(b, true, "topics", 1); it.Label != "Neue Schulung" {
		t.Errorf("Beschriftung im Katalog: %q", it.Label)
	}
}

// Die Standardgruppe der Seiten aus area_pages.go: „Neu“ der Seite statt des allgemeinen Grunds;
// der Kalender legt nichts an und hat keine Standardgruppe.
func TestAttachAreaBandUsesPageNew(t *testing.T) {
	b := &BaseData{Lang: "de", NewFrame: true}
	attachAreaBand(b, "datanet", tplListe, areaStd{New: dataNetNew(b, true), Forms: true})
	s := b.AreaFrame.Acts.Std
	if s == nil || s.Item[stdNew].Arg != "show:dn-new-name" || s.Item[stdSave].Why == tr("de", "Hier gibt es nichts zu speichern.") {
		t.Fatalf("Standardgruppe Datennetz: %+v", s)
	}
	c := &BaseData{Lang: "de", NewFrame: true}
	attachAreaBand(c, "calendar", tplPlanung, areaStd{None: true})
	if c.AreaFrame.Acts.Std != nil {
		t.Error("Kalender: Standardgruppe ohne Anlegen")
	}
	k := &BaseData{Lang: "de"}
	attachAreaBand(k, "datanet", tplListe, areaStd{New: dataNetNew(k, true)})
	if k.AreaFrame != nil {
		t.Error("klassischer Rahmen: Menüband angehängt")
	}
}

// Rastermodus (0.82.221) auch auf den Seiten mit Baum aus Paket 5b: attachAreaFrame baut das Band
// nach dem Baum neu, sonst fehlt „Seite anordnen“; ohne Baum (nur Band) gibt es kein Anordnen.
func TestAreaTreePagesHaveRaster(t *testing.T) {
	hasGroup := func(b *BaseData) bool {
		for _, tb := range b.Ribbon {
			for _, g := range tb.Groups {
				if g.Label == "Seite anordnen" {
					return true
				}
			}
		}
		return false
	}
	for _, page := range []string{"it", "ms", "ms-doc", "import", "export", "sync"} {
		b := &BaseData{NewFrame: true, Lang: "de", Page: page,
			raster: &rasterSlot{load: func(string) ([]byte, []byte, error) { return nil, nil, nil }}}
		b.Ribbon = ribbonFor(b) // wie baseData: Band vor dem Baum
		if rasterPageKey(page) == "" {
			t.Errorf("%s: Seite dem Raster unbekannt", page)
			continue
		}
		if hasGroup(b) {
			t.Fatalf("%s: ohne Baum schon „Seite anordnen“ – Test prüft nichts", page)
		}
		attachAreaFrame(b, &areaFrame{Key: page, Tree: &treeView{}})
		if b.Raster().Boot.Page == "" || !hasGroup(b) {
			t.Errorf("%s: Baum ohne „Seite anordnen“ im Band", page)
		}
	}
	b := &BaseData{NewFrame: true, Lang: "de", Page: "planner",
		raster: &rasterSlot{load: func(string) ([]byte, []byte, error) { return nil, nil, nil }}}
	attachAreaBand(b, "planner", tplPlanung, areaStd{None: true})
	if hasGroup(b) {
		t.Error("Planer ohne Baum: „Seite anordnen“ im Band")
	}
}

// Wächter: jeder Aufruf von attachAreaBand gibt die Taste „Neu“ der Seite mit oder sagt
// ausdrücklich, dass die Seite nichts anlegt (None) bzw. ein Cockpit ohne „Neu“ ist.
func TestAttachAreaBandCallsNameNew(t *testing.T) {
	re := regexp.MustCompile(`attachAreaBand\([^\n]*`)
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "area_pages.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range re.FindAllString(string(b), -1) {
			n++
			if !strings.Contains(call, "New:") && !strings.Contains(call, "None: true") && !strings.Contains(call, "tplCockpit") {
				t.Errorf("%s: %s – ohne Taste „Neu“ der Seite", f, call)
			}
		}
	}
	if n < 8 {
		t.Fatalf("nur %d Aufrufe gefunden – Suche kaputt?", n)
	}
}

// K10: keine zweite Überschrift auch auf den übrigen geänderten Seiten und den Detailseiten mit Baum.
func TestArea5bNoSecondHeadingMorePages(t *testing.T) {
	nf := BaseData{NewFrame: true}
	tree := BaseData{NewFrame: true, AreaFrame: &areaFrame{Tree: &treeView{}}}
	pl := testPlannerData("keiner")
	pl.BaseData = nf
	cases := map[string]any{
		"planner":           pl,
		"calendar":          CalendarData{BaseData: nf, Show: map[string]bool{}, Counts: map[string]int{}},
		"statistics":        StatisticsPageData{BaseData: nf, CanManage: true},
		"trainings":         TrainingsData{BaseData: nf, CanManage: true},
		"m365":              M365PageData{BaseData: nf, CanManage: true},
		"datanet":           DataNetPageData{BaseData: nf, CanEdit: true, CanAdmin: true},
		"vpn":               VPNPageData{BaseData: nf, CanAdmin: true},
		"esppdh":            ESPPDHPageData{BaseData: nf},
		"it_detail":         ITDetailData{BaseData: tree},
		"ms_doc":            MSDocData{BaseData: tree},
		"connection_detail": ConnectionDetailData{BaseData: tree},
		"sync_profile":      SyncProfileData{BaseData: tree, P: &extsync.Profile{ID: "p1", Name: "ERP"}},
	}
	for page, data := range cases {
		if out := renderArea5bContent(t, page, data); strings.Contains(out, "<h1") {
			t.Errorf("%s: <h1> im neuen Rahmen", page)
		}
	}
}

// K10: pdhFrame.run('show', id) öffnet einen Dialog modal und fokussiert ein Eingabefeld selbst.
func TestShowElDialogAndInput(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := uiFile(t, "pdh-frame.js")
	i := strings.Index(js, "function showEl(id) {")
	j := strings.Index(js, "// Feld eines Reiters")
	if i < 0 || j < i {
		t.Fatal("showEl in pdh-frame.js nicht gefunden")
	}
	script := `
var els = {}, opened = [];
function mk(tag, extra) { var e = { tagName: tag, hidden: true, style: { display: 'none' }, focused: false, scrolled: false,
  focus: function () { this.focused = true; }, scrollIntoView: function () { this.scrolled = true; },
  closest: function () { return null; } };
  for (var k in extra) e[k] = extra[k]; return e; }
var inner = mk('INPUT');
els.dlg = mk('DIALOG', { open: false, showModal: function () { this.open = true; } });
els.inp = mk('INPUT');
els.box = mk('DIV');
// Ziel in einem ausgeblendeten Reiter (M365, Schulungen): recTab öffnet ihn vorher
var pane = { dataset: { pane: 'topics' }, active: false, classList: { contains: function (c) { return c === 'active' && pane.active; } } };
els.tab = mk('DIV', { closest: function (s) { return s === '.rec-pane' ? pane : null; } });
var window = { recTab: function (p) { opened.push(p); pane.active = true; } };
var document = { getElementById: function (id) { return els[id] || null; } };
function $(sel, root) { return root === els.box || root === els.tab ? inner : null; }
` + js[i:j] + `
showEl('dlg'); if (!els.dlg.open || els.dlg.scrolled) throw new Error('Dialog nicht modal geöffnet');
showEl('inp'); if (els.inp.hidden || !els.inp.focused) throw new Error('Eingabefeld nicht sichtbar/fokussiert');
showEl('box'); if (els.box.hidden || els.box.style.display !== 'block' || !inner.focused) throw new Error('Kasten nicht geöffnet oder Feld nicht fokussiert');
if (opened.length) throw new Error('Reiter geöffnet ohne Reiter');
showEl('tab'); if (opened.join() !== 'topics' || els.tab.hidden) throw new Error('verborgener Reiter nicht geöffnet: ' + opened.join());
showEl('tab'); if (opened.length !== 1) throw new Error('offener Reiter erneut geöffnet');
showEl('fehlt');
`
	p := filepath.Join(t.TempDir(), "showel.js")
	if err := os.WriteFile(p, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, p).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
