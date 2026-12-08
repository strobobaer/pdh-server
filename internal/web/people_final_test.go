package web

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// B7: jeder Text, den die Dateien des Pakets über l(…), tr(lang, …), no(…), rank(…) oder none(…)
// ausgeben, steht in allen vier Fremdsprachen-Katalogen; ebenso die Reiter der Personenseite.
func TestPeoplePackageTextsTranslated(t *testing.T) {
	re := regexp.MustCompile(`\b(?:l|tr|no|rank|none)\((?:[a-zA-Z.]+,\s*)?("(?:[^"\\]|\\.)*")`)
	var texts []string
	for _, f := range []string{"people_ribbon.go", "people_tree.go", "roles_tree.go", "verwaltung_tabs.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			s, err := strconv.Unquote(m[1])
			if err != nil {
				t.Fatalf("%s: %s: %v", f, m[1], err)
			}
			texts = append(texts, s)
		}
	}
	for _, tb := range userDetailTabs(true, true, true, true, true) {
		texts = append(texts, tb.Label)
	}
	texts = append(texts, "Die Abteilungen konnten gerade nicht gelesen werden. Bitte später noch einmal versuchen.")
	if len(texts) < 40 {
		t.Fatalf("zu wenige Texte gefunden (%d) – Muster veraltet?", len(texts))
	}
	for _, lang := range []string{"en", "ro", "tr", "mk"} {
		b, err := os.ReadFile("../../web/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var cat map[string]string
		if err := json.Unmarshal(b, &cat); err != nil {
			t.Fatal(err)
		}
		for _, s := range texts {
			if cat[s] == "" {
				t.Errorf("%s: %q fehlt", lang, s)
			}
		}
	}
}

// Schlusskorrektur Paket 3b (final-fixes.md): Tests ohne Datenbank.

// K5: ohne „Benutzer verwalten“ zeigt der Baum nur Abteilungen, in denen sichtbare Personen sitzen –
// nicht die Namen übergeordneter; ein Knoten hängt am nächsten gezeigten Vorfahren.
func TestPeopleShownDepts(t *testing.T) {
	depts := []deptView{{ID: "top", Name: "Werk"}, {ID: "mid", Name: "Technik", ParentID: "top"},
		{ID: "leaf", Name: "Elektro", ParentID: "mid"}, {ID: "other", Name: "Einkauf", ParentID: "top"}}
	people := []peopleRow{{ID: "u1", DeptID: "leaf"}, {ID: "u2", DeptID: "top"}}
	got := peopleShownDepts(depts, people, false)
	if len(got) != 2 || got[0].ID != "top" || got[1].ID != "leaf" {
		t.Fatalf("gezeigt: %+v", got)
	}
	if got[1].ParentID != "top" {
		t.Errorf("Elektro hängt an %q statt am nächsten gezeigten Vorfahren (top)", got[1].ParentID)
	}
	if all := peopleShownDepts(depts, people, true); len(all) != 4 {
		t.Errorf("mit Benutzer verwalten alle Abteilungen: %d", len(all))
	}
	if only := peopleShownDepts(depts, []peopleRow{{ID: "u1", DeptID: "leaf"}}, false); len(only) != 1 || only[0].ParentID != "" {
		t.Errorf("ohne gezeigten Vorfahren ganz oben: %+v", only)
	}
}

// B3: das Blatt einer deaktivierten Person behält den Filter, der die Zeile sichtbar macht.
func TestPeopleInactiveLeafKeepsFilter(t *testing.T) {
	v := buildPeopleTree([]deptView{{ID: "d1", Name: "A"}},
		[]peopleRow{{ID: "u1", Name: "Aktiv", DeptID: "d1", Active: true}, {ID: "u2", Name: "Alt", DeptID: "d1"}},
		peopleFrame{Kind: "people"}, false, false, true, "/users", "de")
	d1 := findPeopleNode(v.Nodes, "d1")
	if d1 == nil || len(d1.Leaves) != 2 {
		t.Fatalf("Knoten: %+v", d1)
	}
	for _, l := range d1.Leaves {
		switch l.ID {
		case "u1":
			if l.URL != "/users?open=u1" {
				t.Errorf("aktive Person: %s", l.URL)
			}
		case "u2":
			if !strings.Contains(l.URL, "open=u2") || !strings.Contains(l.URL, "inactive=1") {
				t.Errorf("deaktivierte Person ohne inactive=1: %s", l.URL)
			}
		}
	}
}

// B4: „Abteilungen & Gruppen“ und Organigramm im Band folgen den Rechten, nie pauschal –
// auch ohne Baum (HTMX-Kurzansicht).
func TestOrgActFollowsRights(t *testing.T) {
	grey := func(it ribbonItem) bool { return it.Why != "" && it.Href == "" }
	b := &BaseData{Lang: "de", NewFrame: true, People: &peopleFrame{Kind: "people", Page: "users"}}
	g := peopleBandGroups(b)
	if org := g[1].Items[0]; !grey(org) {
		t.Errorf("Abteilungen & Gruppen ohne Recht und ohne Baum nicht grau: %+v", org)
	}
	if chart := g[2].Items[1]; !grey(chart) {
		t.Errorf("Organigramm ohne Recht und ohne Baum nicht grau: %+v", chart)
	}
	b.People.Acts.Org, b.People.Acts.Chart = workAct{OK: true}, workAct{OK: true}
	g = peopleBandGroups(b)
	if org := g[1].Items[0]; grey(org) || org.Href != "/admin/org-units" {
		t.Errorf("mit Recht nicht offen: %+v", org)
	}
	if chart := g[2].Items[1]; grey(chart) {
		t.Errorf("Organigramm mit Recht grau: %+v", chart)
	}
}

// K2: die Anleitung zum Rollenbaum steht in einem Kapitel, das als Kontexthilfe auf „Rollen & Rechte“ (roles) erscheint.
func TestRolesHowtoInRolesChapter(t *testing.T) {
	b, err := os.ReadFile("../../web/templates/help.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	at := strings.Index(src, `id="hb-rolestree"`)
	if at < 0 {
		t.Fatal("hb-rolestree fehlt")
	}
	sec := strings.LastIndex(src[:at], `<section class="hb-ch"`)
	if sec < 0 {
		t.Fatal("kein Kapitel vor hb-rolestree")
	}
	head := src[sec : sec+strings.Index(src[sec:], ">")]
	m := regexp.MustCompile(`data-pages="([^"]*)"`).FindStringSubmatch(head)
	if m == nil {
		t.Fatalf("Kapitel ohne data-pages: %s", head)
	}
	found := false
	for _, p := range strings.Fields(m[1]) {
		found = found || p == "roles"
	}
	if !found {
		t.Errorf("Kapitel mit hb-rolestree erscheint nicht auf der Seite roles: %q", m[1])
	}
}

// B5: eine Auswahl ohne Spalte (leere Matrix) gibt keinen Vorlagenfehler.
func TestRolesTemplateEmptyMatrix(t *testing.T) {
	base := loadTestTemplates(t)
	c, err := base.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "roles.gohtml")); err != nil {
		t.Fatal(err)
	}
	d := RolesPageData{Sel: "gibtsnicht"}
	d.NewFrame, d.People = true, &peopleFrame{Kind: "roles"}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "content", d); err != nil {
		t.Fatalf("Vorlage scheitert bei leerer Matrix: %v", err)
	}
}
