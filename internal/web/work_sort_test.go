package web

import (
	"bytes"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Spaltenkopf: unbekannte Spalten und solche, die die Liste nicht hat, gelten als Vorgabe.
func TestWorkSortParse(t *testing.T) {
	ticket := workKinds["ticket"]
	for v, want := range map[string]workSort{
		"":                {},
		"who":             {Col: "who"},
		"-due":            {Col: "due", Desc: true},
		"closed":          {}, // nur Erledigt/Archiv
		"title;DROP":      {},
		"-":               {},
		"--who":           {},
		"number":          {},
		"who desc, 1 --x": {},
	} {
		if got := parseWorkSort(v, ticket, false); got != want {
			t.Errorf("%q: %+v, erwartet %+v", v, got, want)
		}
	}
	if got := parseWorkSort("due", ticket, true); got != (workSort{}) {
		t.Errorf("Termin gibt es unter Erledigt nicht: %+v", got)
	}
	if got := parseWorkSort("-closed", ticket, true); got.Param() != "-closed" {
		t.Errorf("Gelöst am: %+v", got)
	}
	if k := workKinds["setup"]; !k.NoPrio || parseWorkSort("prio", k, false) != (workSort{}) {
		t.Error("Rüstzeiten haben keine Priorität")
	}
}

// Drei Klicks: erste Richtung, Gegenrichtung, Vorgabe.
func TestWorkSortNext(t *testing.T) {
	for col, want := range map[string]string{"who": "who|-who|", "prio": "-prio|prio|", "closed": "-closed|closed|"} {
		var got []string
		s := workSort{}
		for range 3 {
			s = s.next(col)
			got = append(got, s.Param())
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%s: %v, erwartet %s", col, got, want)
		}
	}
}

func TestWorkSortCards(t *testing.T) {
	k := workKinds["ticket"]
	day := func(d int) time.Time { return time.Date(2027, 1, d, 0, 0, 0, 0, time.UTC) }
	cards := func() []workCard {
		return []workCard{
			{ID: "a", Title: "TK-0010 · x", Who: "Österreicher", Status: "pending", Priority: "low", dueAt: day(3)},
			{ID: "b", Title: "TK-10000 · x", Who: "", Status: "open", Priority: "critical"},
			{ID: "c", Title: "TK-0002 · x", Who: "anna", Status: "in_progress", Priority: "medium", dueAt: day(1)},
			{ID: "d", Title: "TK-0001 · x", Who: "Zoe", Status: "resolved", Priority: "high", dueAt: day(2), Recent: true},
		}
	}
	for _, tc := range []struct{ sort, want string }{
		{"", "abcd"},
		{"nr", "cabd"}, {"-nr", "bacd"}, // Zahl, nicht Text; gerade Gelöstes zuletzt
		{"who", "cabd"}, {"-who", "acbd"}, // ohne Angabe immer unten
		{"status", "bcad"},
		{"-prio", "bcad"}, {"prio", "acbd"},
		{"due", "cabd"}, {"-due", "acbd"},
	} {
		cs := cards()
		parseWorkSort(tc.sort, k, false).sortCards(cs, k)
		got := ""
		for _, c := range cs {
			got += c.ID
		}
		if got != tc.want {
			t.Errorf("%q: %s, erwartet %s", tc.sort, got, tc.want)
		}
	}
}

// Kopf: nur im neuen Rahmen ein Verweis; Filter bleiben, die Seite beginnt von vorn.
func TestWorkSortHead(t *testing.T) {
	k := workKinds["ticket"]
	a := workArea{Kind: k, Chip: "open", sortQuery: url.Values{"tab": {"items"}, "q": {"pumpe"}, "page": {"3"}, "sort": {"who"}}, Sort: workSort{Col: "who"}}
	if h := a.SortHead("who", "Zuständig"); h.URL != "" || h.Aria != "" {
		t.Errorf("klassischer Rahmen: %+v", h)
	}
	a.TreeMode = true
	h := a.SortHead("who", "Zuständig")
	if h.Aria != "ascending" || !strings.Contains(h.URL, "sort=-who") || !strings.Contains(h.URL, "q=pumpe") || strings.Contains(h.URL, "page=") {
		t.Errorf("Kopf: %+v", h)
	}
	if h := a.SortHead("status", "Status"); h.Aria != "none" || !strings.Contains(h.URL, "sort=status") {
		t.Errorf("andere Spalte: %+v", h)
	}
	v := url.Values{}
	a.keepSort(v)
	if v.Get("sort") != "who" {
		t.Errorf("Adresse verliert die Sortierung: %v", v)
	}
}

// Abfrage für Erledigt/Archiv: ohne Wahl unverändert, sonst mit eindeutigem Schluss.
func TestWorkSortOrderSQL(t *testing.T) {
	k := workKinds["fault"]
	if got := (workSort{}).orderSQL(k, "x"); got != k.ClosedExpr+" DESC" {
		t.Errorf("Vorgabe: %s", got)
	}
	for col := range workSortCols {
		if col == "due" {
			continue
		}
		got := workSort{Col: col, Desc: true}.orderSQL(k, "x")
		if !strings.Contains(got, " DESC NULLS LAST, ") || !strings.HasSuffix(got, ", r.id") {
			t.Errorf("%s: %s", col, got)
		}
	}
}

// Kennzahl-Kachel: Logo des Fremdsystems vor seinem Teil, ohne Logo derselbe Text wie bisher.
func TestStatOriginLogo(t *testing.T) {
	tmpl, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	cs := []originCount{{Origin: "sync", Profile: "SAP PM", ProfileID: "p1", N: 3}, {Origin: "sync", Profile: "Geheim", ProfileID: "p2", N: 2}, {Origin: "app", N: 1}}
	ps := originCountParts(cs, func(id string) bool { return id == "p1" })
	if len(ps) != 3 || ps[0].name != "SAP PM" || ps[1].name != "" || len(ps[1].pids) != 1 || ps[2].pids != nil {
		t.Fatalf("Teile: %+v", ps)
	}
	def, _ := widgetDef("stat_tickets")
	show := func() string {
		var b bytes.Buffer
		d := map[string]any{"Def": def, "Data": statData{Value: "6", Origins: ps}}
		if err := tmpl.ExecuteTemplate(&b, "dw-body", d); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got := show(); !strings.Contains(got, `dw-orgline">davon 3 aus SAP PM · 2 aus Fremdsystemen · 1 aus der App</span>`) {
		t.Errorf("ohne Logo: %s", got)
	}
	ps[1].Logos = []*OriginLogo{{ID: "11111111-1111-4111-8111-111111111111", Sum: "ab", Name: "Fremdsystem"}}
	got := show()
	if strings.Count(got, `class="org-logo"`) != 1 || strings.Contains(got, "Geheim") {
		t.Errorf("mit Logo: %s", got)
	}
}

// Anlagen-Historie: Die Nummer steht neben dem Titel und reißt gleiche Einträge nicht auseinander.
func TestInfraHistoryNumberKeepsGroups(t *testing.T) {
	a := InfraHistoryEntry{Module: "fault", Title: "Motor heiß", Nr: "ST-0001"}
	b := InfraHistoryEntry{Module: "fault", Title: "Motor heiß", Nr: "ST-0002"}
	if infraHistoryKey(a) != infraHistoryKey(b) || infraHistoryLabel(a) != "Motor heiß" {
		t.Error("gleiche Störungen mit verschiedener Nummer müssen zusammen bleiben")
	}
	tmpl, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	act := InfraHistoryEntry{Module: "action", Title: "Motor heiß", ParentTitle: "Störung", Nr: "ST-0001"}
	if err := tmpl.ExecuteTemplate(&buf, "infra-history-results", &InfraHistoryResult{Entries: []InfraHistoryEntry{a, act}, Total: 2}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<span class="rec-nr">ST-0001</span> Motor heiß</a>`, `Maßnahme · Störung <span class="rec-nr">ST-0001</span>: Motor heiß</a>`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("fehlt: %s", want)
		}
	}
}
