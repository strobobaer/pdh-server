package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// Kurzansicht unter der Zeile (0.82.99, work_brief.go): Blätter des Baums öffnen die
// Liste mit aufgeklappter Zeile, das Menüband gilt für die aufgeklappte Zeile, die
// Kurzansicht selbst hat keine Knöpfe.

const wbID = "01a20000-0000-7000-8000-0000000000b1"

func TestWorkLeafURLOpensList(t *testing.T) {
	k := workKinds["fault"]
	cards := []workCard{{ID: wbID, InfraID: "i1"}, {ID: "x2", InfraID: "i9"}}
	a := workArea{Kind: k, Tab: "items", Chip: "archive", Q: "a&b", Infra: "h1", InfraSet: map[string]bool{"h1": true, "i1": true}}
	leaf := workLeafURL(a, "open", cards)
	u, err := url.Parse(leaf(wbID))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Path != k.Base || q.Get("tab") != "items" || q.Get("open") != wbID || q.Get("chip") != "open" || q.Get("q") != "a&b" {
		t.Errorf("Blatt-Adresse %q", leaf(wbID))
	}
	if q.Get("infra") != "h1" {
		t.Errorf("Anlage des Knotens fehlt, obwohl der Vorgang darin liegt: %q", leaf(wbID))
	}
	if q2, _ := url.ParseQuery(strings.SplitN(leaf("x2"), "?", 2)[1]); q2.Get("infra") != "" {
		t.Errorf("Vorgang außerhalb der Anlage behält den Anlagenfilter: %q", leaf("x2"))
	}
	if strings.HasPrefix(leaf(wbID), k.Detail) {
		t.Error("Blatt führt noch zur Detailseite")
	}
}

func TestWorkOpenSel(t *testing.T) {
	k := workKinds["ticket"]
	items := []workCard{{ID: wbID, InfraID: "i1", Status: "open"}}
	if s := workOpenSel(k, items, wbID); s.ID != wbID || s.InfraID != "i1" || !s.Open {
		t.Errorf("sichtbare Zeile: %+v", s)
	}
	if s := workOpenSel(k, items, "01a20000-0000-7000-8000-0000000000b2"); s.ID != "" {
		t.Errorf("Vorgang nicht in der Liste aufgeklappt: %+v", s)
	}
	if s := workOpenSel(k, items, "kein-uuid"); s.ID != "" {
		t.Errorf("ungültige Kennung: %+v", s)
	}
	if workStatusOpen(k, "closed") || !workStatusOpen(k, "pending") {
		t.Error("workStatusOpen")
	}
}

// Liste mit aufgeklappter Zeile: Öffnen führt zur Detailseite, Reiter/Bearbeiten/Drucken
// ebenso; Fertigstellen bleibt im Browser (Assistent); die Gruppe „Liste“ bleibt.
func TestWorkRibbonListOpen(t *testing.T) {
	for _, kind := range []string{"fault", "ticket", "task", "maintenance", "setup"} {
		k := workKinds[kind]
		b := wrBase(kind, "items", wbID, wrOkRec(kind), wrAllowAll)
		b.Work.OpenID = wbID
		b.Work.Tabs = workDetailTabs[kind]
		a := pageActions(b)
		edit := wrGroupItems(a, "Bearbeiten")
		open, ok := wrItemByKey(edit, "rec-open")
		if !ok || open.Href != k.Detail+wbID || open.Why != "" {
			t.Errorf("%s: Öffnen %+v", kind, open)
		}
		if it, _ := wrItemByKey(edit, "rec-edit"); it.Href != k.Detail+wbID+"?tab=edit" || it.Action != "" {
			t.Errorf("%s: Bearbeiten %+v", kind, it)
		}
		if it, _ := wrItemByKey(edit, "rec-print"); it.Href != k.Detail+wbID+"?print=1" {
			t.Errorf("%s: Drucken %+v", kind, it)
		}
		if it, ok := wrItemByKey(edit, "rec-complete"); ok && (it.Action != "complete" || it.Href != "") {
			t.Errorf("%s: Fertigstellen soll im Browser bleiben: %+v", kind, it)
		}
		for _, it := range wrGroupItems(a, "Vorgang") {
			if !strings.HasPrefix(it.Href, k.Detail+wbID+"?tab=") || it.Action != "" {
				t.Errorf("%s: Reiter %s %+v", kind, it.Key, it)
			}
		}
		if wrGroupItems(a, "Liste") == nil {
			t.Errorf("%s: Gruppe Liste fehlt bei aufgeklappter Zeile", kind)
		}
		if it, _ := wrItemByKey(wrGroupItems(a, "Ansichten"), "view-items"); !it.On {
			t.Errorf("%s: Ansicht Liste nicht markiert", kind)
		}
	}
	// ohne Recht bleiben die Tasten grau – auch nicht als Link zur Detailseite
	b := wrBase("ticket", "items", wbID, &workRecActs{Ref: "ticket:" + wbID, Edit: workAct{Why: "kein Recht"}}, wrAllowNone)
	b.Work.OpenID = wbID
	if it, _ := wrItemByKey(wrGroupItems(pageActions(b), "Bearbeiten"), "rec-edit"); it.Why != "kein Recht" || it.Href != "" {
		t.Errorf("Bearbeiten ohne Recht: %+v", it)
	}
	// Detailseite: kein „Öffnen“
	d := wrBase("ticket", "items", wbID, wrOkRec("ticket"), wrAllowAll)
	if _, ok := wrItemByKey(wrGroupItems(pageActions(d), "Bearbeiten"), "rec-open"); ok {
		t.Error("Öffnen auf der Detailseite")
	}
}

// Kurzansicht: Eckdaten, Beschreibung escaped, keine Knöpfe außerhalb der Band-Vorlage.
func TestWorkBriefTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	k := workKinds["fault"]
	d := workBriefData{workPeekData: workPeekData{Kind: k, ID: wbID, Title: "T", StatusLabel: "Erkannt", HasPrio: true, HasDue: true},
		Lang: "de", Desc: `<script>alert(1)</script>`, Actions: []workBriefAction{{Text: "Filter getauscht", Who: "A. B.", When: "vor 2 h"}},
		Groups: []ribbonGroup{{Label: "Bearbeiten", Items: []ribbonItem{{Key: "rec-open", Label: "Öffnen", Icon: "ti-arrow-right", Href: k.Detail + wbID}}}}}
	var buf bytes.Buffer
	if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "wa-brief", d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`data-wa-brief-for="` + wbID + `"`, "Erkannt", "Filter getauscht", "Letzte Maßnahmen",
		`<template class="wa-brief-ribbon"><div class="ribbon-group" role="group" aria-label="Bearbeiten">`, "kein Termin"} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<script>alert") {
		t.Error("Beschreibung nicht escaped")
	}
	cut := strings.Index(out, `<template class="wa-brief-ribbon">`)
	if cut < 0 {
		t.Fatal("Band-Vorlage fehlt")
	}
	body := out[:cut]
	if strings.Contains(body, "<button") || strings.Contains(body, `class="btn`) {
		t.Errorf("Knöpfe in der Kurzansicht:\n%s", body)
	}
}

// Zeile im Baum-Modus: Kurzansicht statt der allgemeinen Aufklapp-Knöpfe (data-rx).
func TestWorkRowTreeModeBrief(t *testing.T) {
	tmpl := loadTestTemplates(t)
	k := workKinds["ticket"]
	var buf bytes.Buffer
	if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "wa-row", map[string]any{"C": workCard{ID: wbID, Title: "T"}, "K": k, "T": true}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `data-wa-row="`+wbID+`"`) || !strings.Contains(out, `data-wa-brief="/work/ticket/`+wbID+`/brief"`) ||
		!strings.Contains(out, `data-wa-detail="/tickets/`+wbID+`"`) || strings.Contains(out, "data-rx") {
		t.Errorf("Zeile im Baum-Modus:\n%s", out)
	}
	buf.Reset()
	if err := bindLang(tmpl, "de").ExecuteTemplate(&buf, "wa-row", map[string]any{"C": workCard{ID: wbID, Title: "T"}, "K": k, "T": false}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "data-rx") || strings.Contains(out, "data-wa-row") {
		t.Errorf("klassische Zeile verändert:\n%s", out)
	}
}

// Skript: Kurzansicht laden, Gruppen tauschen und zurücksetzen, Doppelklick, ?open=.
func TestTreeJSBrief(t *testing.T) {
	b, err := os.ReadFile("../../web/static/ui/pdh-tree.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{"tr[data-wa-row]", "data-wa-brief", "template.wa-brief-ribbon", ".ribbon-panel[data-ribbon-page]",
		"restoreGroups", "dblclick", "replaceState", "'open'", "pdhWorkOpenRow", "aria-expanded", "credentials: 'same-origin'",
		"T('Die Kurzansicht konnte nicht geladen werden.')", "print", "data-wa-brief-for", "listShown()"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
}

// Ersatzteile und Lager: ohne eines der Lager-Rechte 403 (bis 0.82.98 ohne Prüfung).
func TestInventoryPagesRequireView(t *testing.T) {
	none := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for name, f := range map[string]http.HandlerFunc{"Ersatzteile": none.Inventory, "Ersatzteil": none.PartDetailPage, "Lager": none.StoragePage} {
		rec := httptest.NewRecorder()
		f(rec, withTestUser(httptest.NewRequest("GET", "/inventory", nil)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d, erwartet 403", name, rec.Code)
		}
	}
	for _, p := range inventoryPagePerms {
		h := &Handler{hasPermHook: func(_ *http.Request, q string) bool { return q == p }}
		if !h.canSeeInventory(withTestUser(httptest.NewRequest("GET", "/inventory", nil))) {
			t.Errorf("%s reicht nicht zum Ansehen", p)
		}
	}
}

// Rüstzeiten: Kurzansicht und Vorschau verlangen setup.view wie die Detailseite.
func TestWorkKindViewOK(t *testing.T) {
	r := withTestUser(httptest.NewRequest("GET", "/work/setup/"+wbID+"/brief", nil))
	none := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	if none.workKindViewOK(r, workKinds["setup"], wbID) {
		t.Error("Rüstzeit ohne setup.view sichtbar")
	}
	if !none.workKindViewOK(r, workKinds["ticket"], wbID) {
		t.Error("Ticket: nur die Abteilung zählt (wie die Detailseite)")
	}
	view := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == permSetupView }}
	if !view.workKindViewOK(r, workKinds["setup"], wbID) {
		t.Error("Rüstzeit mit setup.view nicht sichtbar")
	}
}

// Löschen aus der aufgeklappten Zeile: Weiterleitung auf die Liste ist kein Fehler.
func TestRecPostListRedirect(t *testing.T) {
	b, err := os.ReadFile("../../web/static/ui/pdh-frame.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	if !strings.Contains(js, "if (u.searchParams.get('err')) throw") || !strings.Contains(js, "!$('tr[data-wa-row]')") {
		t.Error("recPost wertet die Rückleitung auf die Liste noch als Fehler")
	}
}
