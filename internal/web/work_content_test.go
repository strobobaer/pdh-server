package web

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Inhaltsvorlagen der Vorgangsseiten im Baum-Modus (Baum und Detail, Paket 1, A6):
// Im neuen Rahmen (.Work gesetzt) stehen Titel, „Neu“ und die Reiter im Menüband –
// im Inhalt keine zweite Überschrift, keine Reiterleiste; die Liste hat mit
// .TreeMode keine alte Baumspalte, keine Vorschau, keine Chips, kein Suchfeld und
// keine Anlagen-Auswahl, dafür abwählbare Spalten. Klassisch bleibt alles gleich
// (TestClassicWorkContentUnchanged).

// workContentRender: nur die Vorlage „content“ einer Seite (wie der Wächter
// „klassisch unverändert“).
func workContentRender(t *testing.T, page string, data any) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
		t.Fatalf("%s: %v", page, err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "content", data); err != nil {
		t.Fatalf("%s: %v", page, err)
	}
	return buf.String()
}

// workNewFrameBase: BaseData des neuen Rahmens mit .Work (ohne Baum – der Baum ist
// A5; hier geht es nur um den Inhalt).
func workNewFrameBase(b *BaseData, key, tab string) {
	b.NewFrame = true
	b.Look = b.Brand.DefaultLook()
	b.Work = &workFrame{Kind: workKinds[key], Tab: tab}
}

var h1Re = regexp.MustCompile(`<h1[\s>]`)

func TestWorkListNewFrameNoHeadNoNav(t *testing.T) {
	for _, key := range []string{"fault", "ticket", "task", "setup"} {
		areas := workGoldenAreas(key)
		for _, tab := range []string{"items", "dashboard", "board", "rules"} {
			a := areas[tab]
			a.Notice = "Gespeichert."
			a.TreeMode = tab == "items"
			d := WorkBoardData{Area: a}
			d.Title = workKinds[key].Title
			workNewFrameBase(&d.BaseData, key, tab)
			out := renderFrameForTest(t, "work_board", d)
			if strings.Contains(out, `class="mt-head"`) {
				t.Errorf("%s/%s: Kopf mt-head im neuen Rahmen", key, tab)
			}
			if strings.Contains(out, `rec-tabs mt-tabs`) {
				t.Errorf("%s/%s: Reiterleiste wa-nav im neuen Rahmen", key, tab)
			}
			if !strings.Contains(out, `<div class="kvp-msg info"><i class="ti ti-info-circle"></i> Gespeichert.</div>`) {
				t.Errorf("%s/%s: Meldung fehlt im neuen Rahmen", key, tab)
			}
			if n := len(h1Re.FindAllString(out, -1)); n != 1 || !strings.Contains(out, `<h1 class="ft-title"`) {
				t.Errorf("%s/%s: %d <h1> – erwartet genau eine (ft-title)", key, tab, n)
			}
		}
		// klassisch: Kopf und Reiter bleiben
		d := WorkBoardData{Area: areas["items"]}
		d.Title = workKinds[key].Title
		out := workContentRender(t, "work_board", d)
		if !strings.Contains(out, `class="mt-head"`) || !strings.Contains(out, `rec-tabs mt-tabs`) {
			t.Errorf("%s: klassisch ohne Kopf oder Reiter", key)
		}
	}

	// Wartung: Aufträge, Archiv und Jahresplan
	mAreas := workGoldenAreas("maintenance")
	for _, c := range []struct {
		name string
		d    MaintenancePageData
	}{
		{"area", MaintenancePageData{View: "area", Area: mAreas["items"]}},
		{"archive", MaintenancePageData{View: "archive", Area: mAreas["archive"]}},
		{"year", MaintenancePageData{View: "year", Area: workArea{Kind: workKinds["maintenance"]}, Year: 2026, PrevYear: 2025, NextYear: 2027}},
	} {
		d := c.d
		d.Area.Notice = "Auftrag angelegt."
		d.Area.TreeMode = c.name != "year"
		d.Title = "Wartung"
		workNewFrameBase(&d.BaseData, "maintenance", "items")
		out := renderFrameForTest(t, "maintenance", d)
		if strings.Contains(out, `class="mt-head"`) || strings.Contains(out, `rec-tabs mt-tabs`) {
			t.Errorf("wartung/%s: Kopf oder Reiter im neuen Rahmen", c.name)
		}
		if !strings.Contains(out, "Auftrag angelegt.") {
			t.Errorf("wartung/%s: Meldung fehlt", c.name)
		}
		if n := len(h1Re.FindAllString(out, -1)); n != 1 {
			t.Errorf("wartung/%s: %d <h1> – erwartet genau eine", c.name, n)
		}
		if c.name == "archive" && strings.Contains(out, `class="kvp-chips"`) {
			t.Error("wartung/archive: Chips im Baum-Modus (stehen im Baum)")
		}
	}
	// Pläne: Knöpfe der Ansicht bleiben im Inhalt
	plans := MaintenancePageData{View: "plans", Area: workArea{Kind: workKinds["maintenance"]}, CanYearPlan: true}
	plans.Title = "Wartung"
	workNewFrameBase(&plans.BaseData, "maintenance", "")
	out := renderFrameForTest(t, "maintenance", plans)
	for _, want := range []string{`hx-post="/maintenance/yearplan"`, `hx-post="/maintenance/generate"`} {
		if !strings.Contains(out, want) {
			t.Errorf("wartung/plans: %q fehlt im Inhalt", want)
		}
	}
}

// workDetailCasesNewFrame: die Detailseiten aus dem Wächter „klassisch unverändert“,
// im neuen Rahmen mit .Work.
func workDetailCasesNewFrame(t *testing.T) map[string]any {
	t.Helper()
	cases := classicWorkCases(t)
	out := map[string]any{}
	for page, key := range map[string]string{"fault_detail": "fault", "ticket_detail": "ticket", "task_detail": "task",
		"maintenance_detail": "maintenance", "setup_detail": "setup"} {
		cc := cases[page][0]
		switch d := cc.data.(type) {
		case FaultDetailData:
			workNewFrameBase(&d.BaseData, key, "")
			out[page] = d
		case TicketDetailData:
			workNewFrameBase(&d.BaseData, key, "")
			out[page] = d
		case TaskDetailData:
			workNewFrameBase(&d.BaseData, key, "")
			out[page] = d
		case MaintenanceTaskDetailData:
			workNewFrameBase(&d.BaseData, key, "")
			out[page] = d
		case SetupDetailData:
			workNewFrameBase(&d.BaseData, key, "")
			out[page] = d
		default:
			t.Fatalf("%s: unbekannte Daten %T", page, cc.data)
		}
	}
	return out
}

func TestWorkDetailNewFrameSingleH1(t *testing.T) {
	titles := map[string]string{"fault_detail": "Presse steht", "ticket_detail": "Drucker defekt", "task_detail": "Kabel ziehen",
		"maintenance_detail": "Kompressor prüfen", "setup_detail": " · "}
	for page, d := range workDetailCasesNewFrame(t) {
		out := renderFrameForTest(t, page, d)
		if n := len(h1Re.FindAllString(out, -1)); n != 1 || !strings.Contains(out, `<h1 class="ft-title"`) {
			t.Errorf("%s: %d <h1> – erwartet genau eine (ft-title)", page, n)
		}
		i := strings.Index(out, `<h2 class="wt-dtitle">`)
		if i < 0 || !strings.Contains(out[i:min(len(out), i+200)], titles[page]) {
			t.Errorf("%s: Detailkopf ohne <h2 class=\"wt-dtitle\"> mit Titel", page)
		}
		content := workContentRender(t, page, d)
		if strings.Contains(content, `aria-label="Zurück"`) {
			t.Errorf("%s: Zurück-Knopf im Detailkopf des neuen Rahmens", page)
		}
		if !strings.Contains(content, `class="rec-tabs"`) {
			t.Errorf("%s: Reiterleiste fehlt im Inhalt (Menüband und Auswahl bauen darauf)", page)
		}
	}
	// Wartung: Bearbeiten und Löschen stehen im Menüband, nicht im Kopf
	d := workDetailCasesNewFrame(t)["maintenance_detail"]
	content := workContentRender(t, "maintenance_detail", d)
	if strings.Contains(content, `/delete-web"`) || strings.Contains(content, `aria-label="Bearbeiten"`) {
		t.Error("Wartung: Bearbeiten/Löschen noch im Detailkopf des neuen Rahmens")
	}
	if !strings.Contains(content, `id="md-edit"`) || !strings.Contains(renderFrameForTest(t, "maintenance_detail", d), "function mdToggleEdit()") {
		t.Error("Wartung: Formular md-edit oder mdToggleEdit fehlt (Menüband ruft es auf)")
	}
	// Assistent nie weglassen: Karte „Durchführen“ bleibt
	for page, d := range workDetailCasesNewFrame(t) {
		if page == "setup_detail" {
			continue
		}
		if c := workContentRender(t, page, d); !strings.Contains(c, "pdhComplete(") {
			t.Errorf("%s: Fertigstellen-Assistent fehlt im neuen Rahmen", page)
		}
	}
	// klassisch: Zurück-Knopf und <h1> wie bisher
	for page, cs := range classicWorkCases(t) {
		if !strings.HasSuffix(page, "_detail") {
			continue
		}
		c := workContentRender(t, page, cs[0].data)
		if !strings.Contains(c, `aria-label="Zurück"`) || !h1Re.MatchString(c) || strings.Contains(c, "wt-dtitle") {
			t.Errorf("%s: klassisch verändert (Zurück, <h1>)", page)
		}
	}
}

func TestWorkRowNoPeekInTreeMode(t *testing.T) {
	for _, key := range []string{"fault", "ticket", "task", "maintenance", "setup"} {
		a := workGoldenAreas(key)["items"]
		a.InfraTree = []infraTreeRow{{ID: "i1", Name: "Presse 3", Path: "Presse 3", Count: 1, Subtree: 1, URL: "/x"}}
		classic := workContentRender(t, "work_board", WorkBoardData{Area: a})
		for _, want := range []string{`hx-get="/work/` + key + `/c1/peek"`, `id="wa-peek"`, `class="wa-tree"`, `class="kvp-chips"`} {
			if !strings.Contains(classic, want) {
				t.Errorf("%s klassisch: %q fehlt", key, want)
			}
		}
		a.TreeMode = true
		d := WorkBoardData{Area: a}
		workNewFrameBase(&d.BaseData, key, "items")
		out := workContentRender(t, "work_board", d)
		for _, bad := range []string{`hx-get="/work/`, `hx-target="#wa-peek"`, `id="wa-peek"`, `class="wa-tree"`, `class="kvp-chips"`} {
			if strings.Contains(out, bad) {
				t.Errorf("%s Baum-Modus: %q im Inhalt", key, bad)
			}
		}
		if !strings.Contains(out, `<a class="wa-title-link" href="`+workKinds[key].Detail+`c1">Presse steht</a>`) {
			t.Errorf("%s Baum-Modus: Titel-Link zur Detailseite fehlt", key)
		}
		if !strings.Contains(out, "function waToggleGroup") {
			t.Errorf("%s Baum-Modus: Gruppen-Aufklappen fehlt", key)
		}
	}
}

func TestWorkRecFieldsMarked(t *testing.T) {
	want := map[string][]string{
		"fault_detail":       {"assign"},
		"ticket_detail":      {"assign", "status"},
		"task_detail":        {"assign"},
		"maintenance_detail": {"assign"},
		"setup_detail":       nil,
	}
	re := regexp.MustCompile(`data-rec-field="([a-z]+)"`)
	cases := classicWorkCases(t)
	for page, fields := range want {
		out := workContentRender(t, page, cases[page][0].data)
		var got []string
		for _, m := range re.FindAllStringSubmatch(out, -1) {
			got = append(got, m[1])
		}
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(fields, ",") {
			t.Errorf("%s: data-rec-field = %v, erwartet %v", page, got, fields)
		}
	}
	// am Feld selbst (rec-focus fokussiert es)
	out := workContentRender(t, "ticket_detail", cases["ticket_detail"][0].data)
	for _, w := range []string{`<select name="status" class="form-input" aria-label="Status" data-rec-field="status">`,
		`<select data-team-select name="assigned_to" class="form-input" data-rec-field="assign">`} {
		if !strings.Contains(out, w) {
			t.Errorf("ticket_detail: %q fehlt", w)
		}
	}
}

func TestWorkListTreeModeColumns(t *testing.T) {
	for _, key := range []string{"fault", "ticket", "task", "maintenance", "setup"} {
		k := workKinds[key]
		a := workGoldenAreas(key)["items"]
		a.Q, a.Infra, a.InfraLabel = "Pumpe & \"Ventil\"", "i1", "Halle › Presse 3"
		classic := workContentRender(t, "work_board", WorkBoardData{Area: a})
		if strings.Contains(classic, "data-list-cols") || strings.Contains(classic, "data-col=") {
			t.Errorf("%s klassisch: Spalten-Markierung", key)
		}
		if !strings.Contains(classic, "data-infra-compact") || !strings.Contains(classic, `<input type="search" name="q"`) {
			t.Errorf("%s klassisch: Anlagen-Auswahl oder Suchfeld fehlt", key)
		}

		a.TreeMode = true
		d := WorkBoardData{Area: a}
		workNewFrameBase(&d.BaseData, key, "items")
		out := workContentRender(t, "work_board", d)
		if !strings.Contains(out, `<table class="wa-table" data-list-cols="work-`+key+`">`) {
			t.Errorf("%s: data-list-cols fehlt", key)
		}
		cols := []string{"who", "status"}
		if !k.NoPrio {
			cols = append(cols, "prio")
		}
		if !k.NoDue {
			cols = append(cols, "due")
		}
		for _, c := range cols {
			if !strings.Contains(out, `<th data-col="`+c+`">`) || !strings.Contains(out, `<td data-col="`+c+`"`) {
				t.Errorf("%s: Spalte %s ohne data-col an th und td", key, c)
			}
		}
		if n := strings.Count(out, `<th data-col=`); n != len(cols) {
			t.Errorf("%s: %d abwählbare Spalten, erwartet %d (Vorgang bleibt immer)", key, n, len(cols))
		}
		if strings.Contains(out, "data-infra-compact") || strings.Contains(out, `type="search"`) {
			t.Errorf("%s Baum-Modus: Anlagen-Auswahl oder Suchfeld im Filter", key)
		}
		for _, w := range []string{`<input type="hidden" name="infra" value="i1">`,
			`<input type="hidden" name="q" value="Pumpe &amp; &#34;Ventil&#34;">`, `class="wa-grp-switch"`} {
			if !strings.Contains(out, w) {
				t.Errorf("%s Baum-Modus: %q fehlt", key, w)
			}
		}
		if !k.NoPrio && !strings.Contains(out, `name="prio"`) {
			t.Errorf("%s Baum-Modus: Prioritätsfilter fehlt", key)
		}
		if key == "task" && !strings.Contains(out, `name="project"`) {
			t.Error("task Baum-Modus: Projektfilter fehlt")
		}
	}
	// Board behält die Anlagen-Auswahl (dort gibt es keinen Baum)
	a := workGoldenAreas("fault")["board"]
	d := WorkBoardData{Area: a}
	workNewFrameBase(&d.BaseData, "fault", "board")
	if out := workContentRender(t, "work_board", d); !strings.Contains(out, "data-infra-compact") {
		t.Error("Board: Anlagen-Auswahl fehlt")
	}
}

func TestSetupNewKeepsHeading(t *testing.T) {
	var setupNew SetupDetailData
	for _, c := range classicWorkCases(t)["setup_detail"] {
		if c.name == "new" {
			setupNew = c.data.(SetupDetailData)
		}
	}
	if !setupNew.IsNew {
		t.Fatal("Fall „new“ fehlt")
	}
	// „Rüstzeit anlegen“ ist eine Aktion-Seite: kein Baum, eigene Überschrift
	setupNew.NewFrame = true
	setupNew.Look = setupNew.Brand.DefaultLook()
	out := renderFrameForTest(t, "setup_detail", setupNew)
	if !strings.Contains(out, "<h1>Rüstzeit anlegen</h1>") {
		t.Error("„Rüstzeit anlegen“ ohne eigene Überschrift")
	}
	if strings.Contains(out, `class="wt"`) || strings.Contains(out, "wt-dtitle") {
		t.Error("„Rüstzeit anlegen“ mit Baum oder Baum-Kopf")
	}
	// auch mit .Work bleibt der Anlege-Zweig unverändert
	setupNew.Work = &workFrame{Kind: workKinds["setup"]}
	if c := workContentRender(t, "setup_detail", setupNew); !strings.Contains(c, "<h1>Rüstzeit anlegen</h1>") || !strings.Contains(c, `aria-label="Zurück"`) {
		t.Error("„Rüstzeit anlegen“ verändert sich mit .Work")
	}
}

func TestRecTabEvent(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-viewer.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(src), "\r\n", "\n")
	i := strings.Index(s, "function recTab(tab){")
	if i < 0 {
		t.Fatal("recTab fehlt in pdh-viewer.js")
	}
	j := strings.Index(s[i:], "\n}\n")
	if j < 0 {
		t.Fatal("Ende von recTab nicht gefunden")
	}
	body := s[i : i+j]
	if !strings.Contains(body, "document.dispatchEvent(new CustomEvent('pdh:rectab', {detail: {tab: tab}}))") {
		t.Error("recTab meldet den Wechsel nicht als Ereignis pdh:rectab")
	}
	if strings.Index(body, "pdh:rectab") < strings.Index(body, "classList.toggle('active'") {
		t.Error("pdh:rectab muss nach dem Umschalten kommen")
	}
}
