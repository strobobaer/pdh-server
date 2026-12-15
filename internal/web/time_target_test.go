package web

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	tgtUUID  = "11111111-2222-4333-8444-555555555555"
	tgtUUID2 = "11111111-2222-4333-8444-555555555556"
)

// Art und Kennung werden geprüft; Unteranlagen sind nur bei Anlagen ein Thema und standardmäßig an.
func TestTimeTargetParse(t *testing.T) {
	for _, bad := range [][2]string{{"unbekannt", tgtUUID}, {"infra", "keine-uuid"}, {"it", ""}, {"project", tgtUUID}, {"setup", tgtUUID}, {"fault", "1; DROP TABLE x"}} {
		if _, ok := parseTimeTarget(bad[0], bad[1], nil); ok {
			t.Errorf("%v: sollte abgelehnt werden", bad)
		}
	}
	for _, kind := range []string{"infra", "it", "fault", "ticket", "task", "maintenance"} {
		if _, ok := parseTimeTarget(kind, tgtUUID, nil); !ok {
			t.Errorf("%s: sollte gelten", kind)
		}
	}
	if g, _ := parseTimeTarget("infra", tgtUUID, nil); !g.Subtree {
		t.Error("Anlage: Unteranlagen standardmäßig an")
	}
	if g, _ := parseTimeTarget("infra", tgtUUID, url.Values{"children": {"0"}}); g.Subtree {
		t.Error("children=0 schaltet die Unteranlagen aus")
	}
	if g, _ := parseTimeTarget("infra", tgtUUID, url.Values{"filtered": {"1"}}); g.Subtree {
		t.Error("Formular ohne Haken schaltet die Unteranlagen aus")
	}
	if g, _ := parseTimeTarget("infra", tgtUUID, url.Values{"filtered": {"1"}, "children": {"1"}}); !g.Subtree {
		t.Error("Formular mit Haken: Unteranlagen an")
	}
	for _, kind := range []string{"it", "fault", "ticket", "task", "maintenance"} {
		if g, _ := parseTimeTarget(kind, tgtUUID, nil); g.Subtree {
			t.Errorf("%s: Unteranlagen gibt es nur bei Anlagen", kind)
		}
	}
}

// Die Mengen „Vorgang liegt in der Anlagenliste“ kommen aus derselben Tabelle wie die Bau-Sperre:
// je Art mit Tabelle oder „ist selbst die Anlage“ eine Menge, jede mit dem Platzhalter der Liste.
func TestTimeRecScopeSetsCoverRefInfra(t *testing.T) {
	want := 0
	for _, k := range timeRefInfra {
		if k.table != "" || k.self {
			want++
		}
	}
	sets := timeRecScopeSets(7)
	if len(sets) != want || want == 0 {
		t.Fatalf("%d Mengen, erwartet %d", len(sets), want)
	}
	for _, s := range sets {
		if !strings.Contains(s, "$7") {
			t.Errorf("Menge ohne Platzhalter: %s", s)
		}
	}
	joined := strings.Join(sets, " ")
	for _, k := range timeRefInfra {
		if k.table != "" && !strings.Contains(joined, "'"+k.ref+"'") {
			t.Errorf("Art %s fehlt in den Mengen", k.ref)
		}
	}
}

// „Sonstiges“ (Kostenstelle) ist keine Arbeit an der Anlage: die Zielbedingung schließt es aus,
// IT-Geräte brauchen die Art, Vorgänge Art und Kennung.
func TestTimeTargetCondsExcludeOther(t *testing.T) {
	h := &Handler{}
	// ohne Datenbank scheitert nur der Anlagenzweig – Vorgang und IT-Gerät brauchen keine
	var args []any
	conds, err := h.timeTargetConds(t.Context(), nil, nil, timeTarget{Kind: "it", ID: tgtUUID}, &args)
	if err != nil || len(conds) != 1 || !strings.Contains(conds[0], "target_kind = 'it_asset'") || len(args) != 1 {
		t.Errorf("IT: %v %v %v", conds, args, err)
	}
	args = nil
	conds, err = h.timeTargetConds(t.Context(), nil, nil, timeTarget{Kind: "ticket", ID: tgtUUID}, &args)
	if err != nil || len(conds) != 1 || !strings.Contains(conds[0], "te.ref_type::text = $1") || len(args) != 2 || args[0] != "ticket" {
		t.Errorf("Ticket: %v %v %v", conds, args, err)
	}
	if _, err := h.timeTargetConds(t.Context(), nil, nil, timeTarget{Kind: "infra", ID: tgtUUID}, new([]any)); err == nil {
		t.Error("Anlage ohne Datenbank muss einen Fehler geben (nie „alles sichtbar“)")
	}
	src, err := os.ReadFile("time_target.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "COALESCE(te.target_kind, '') <> 'other'") {
		t.Error("die Anlagenbedingung muss „Sonstiges“ ausschließen")
	}
}

// Zeitraum in der Ortszeit: Monat, Jahr, Alles, frei; Datumsgrenzen als Mitternacht der Ortszeit.
func TestTimeTargetRange(t *testing.T) {
	today := time.Date(2026, 12, 9, 0, 0, 0, 0, workLocation)
	rg := parseTimeTargetRange(url.Values{"range": {"month"}}, today)
	if rg.From == nil || !rg.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, workLocation)) || !rg.To.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, workLocation)) {
		t.Errorf("Monat: %v %v", rg.From, rg.To)
	}
	rg = parseTimeTargetRange(url.Values{"range": {"year"}}, today)
	if !rg.From.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, workLocation)) || !rg.To.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, workLocation)) {
		t.Errorf("Jahr: %v %v", rg.From, rg.To)
	}
	for _, q := range []url.Values{nil, {"range": {"quatsch"}}, {"range": {"all"}}} {
		if rg := parseTimeTargetRange(q, today); rg.From != nil || rg.To != nil || rg.Key != "all" {
			t.Errorf("%v: ohne Grenze erwartet, %+v", q, rg)
		}
	}
	rg = parseTimeTargetRange(url.Values{"von": {"2026-03-30"}, "bis": {"2026-03-31"}}, today)
	if rg.Key != "" || rg.FromStr != "2026-03-30" || rg.ToStr != "2026-03-31" {
		t.Errorf("frei: %+v", rg)
	}
	if !rg.To.Equal(time.Date(2026, 4, 1, 0, 0, 0, 0, workLocation)) { // bis ist einschließlich: Grenze = Folgetag
		t.Errorf("bis einschließlich: %v", rg.To)
	}
	if q := rg.query(); q.Get("von") != "2026-03-30" || q.Get("bis") != "2026-03-31" || q.Get("range") != "" {
		t.Errorf("Adressteil: %v", q)
	}
	var args []any
	conds := timeTargetRangeConds(parseTimeTargetRange(url.Values{"range": {"all"}}, today), &args)
	if len(conds) != 0 || len(args) != 0 {
		t.Errorf("Alles: keine Bedingung erwartet, %v", conds)
	}
}

// Die Seitenmarke überlebt den Weg über die Adresse, Müll heißt „von vorn“.
func TestTimeAfterRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 9, 7, 30, 15, 123456000, time.UTC)
	m := timeAfter{At: &at, ID: tgtUUID2}
	got := parseTimeAfter(m.String())
	if got.At == nil || !got.At.Equal(at) || got.ID != tgtUUID2 {
		t.Errorf("Rundlauf: %+v", got)
	}
	for _, bad := range []string{"", "x", "2026-12-09T07:30:00Z|keine-uuid", "kein-datum|" + tgtUUID} {
		if parseTimeAfter(bad).At != nil {
			t.Errorf("%q sollte von vorn heißen", bad)
		}
	}
}

// Das Fragment rendert mit Beispieldaten in Deutsch und Englisch, ohne Namen anderer Personen,
// wenn nur eigene Buchungen gezeigt werden.
func TestTimeTargetFragmentRenders(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	ce, _ := tmpl.Clone() // vor dem ersten Rendern: danach lässt sich die Vorlage nicht mehr klonen
	ce = bindLang(ce, "en")
	view := func(lang string) *TimeTargetView {
		return &TimeTargetView{Lang: lang, Kind: "infra", ID: tgtUUID, BaseURL: "/time/ziel/infra/" + tgtUUID,
			TotalStr: "3h 00min", Count: 2, People: 2, FirstLast: "01.12.2026 – 09.12.2026", Running: 1, Pending: 1,
			Months:   []timeMonthSum{{Label: "12/2026", Min: 180, Text: "3h 00min", Pct: 100}},
			ByTarget: []timeKindSum{{Key: "plant", Min: 120, Text: "2h 00min", Pct: 100}, {Key: "rec", Min: 60, Text: "1h 00min", Pct: 50}, {Key: "it", Text: "0min"}},
			OwnOnly:  true, ShowTarget: true, ShowSubtree: true, Subtree: true, Range: "all",
			Rows:    []timeTargetRow{{Date: "09.12.2026", Span: "08:00–09:00", Dur: "1h 00min", Person: "Ich Selbst", Text: "Ölwechsel", Kind: "Störung", TargetURL: "/faults/" + tgtUUID2, Path: "Halle › Presse"}},
			MoreURL: "/time/ziel/infra/" + tgtUUID + "?after=x", OpenURL: "/time?anlage=" + tgtUUID, CSVURL: "/time/ziel/infra/" + tgtUUID + "/csv"}
	}
	var de strings.Builder
	if err := tmpl.ExecuteTemplate(&de, "time-target-results", view("de")); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"Summe gesamt", "3h 00min", "Je Monat", "12/2026", "Nach Ziel", "Arbeit an der Anlage", "Vorgänge der Anlage", "IT-Geräte an der Anlage",
		"Du siehst nur deine eigenen Buchungen; die Summe zählt alle.", "Ölwechsel", `href="/faults/` + tgtUUID2 + `"`, "Unteranlagen einbeziehen",
		"1 laufend", "1 unbestätigt (nicht in der Summe)", "In Zeitbuchungen öffnen", "Weitere laden", "Halle › Presse"} {
		if !strings.Contains(de.String(), w) {
			t.Errorf("de: %q fehlt", w)
		}
	}
	for _, no := range []string{"Je Person", "weitere Personen"} {
		if strings.Contains(de.String(), no) {
			t.Errorf("de: %q darf bei nur eigenen Buchungen nicht erscheinen", no)
		}
	}
	var en strings.Builder
	if err := ce.ExecuteTemplate(&en, "time-target-results", view("en")); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"Total", "Per month", "Work on the asset", "You only see your own entries; the total counts everyone", "Load more"} {
		if !strings.Contains(en.String(), w) {
			t.Errorf("en: %q fehlt", w)
		}
	}
	// Einzelrecht: Personen samt Rest
	v := view("de")
	v.OwnOnly = false
	v.PeopleRows = []timePersonShare{{Name: "Erika Muster", Text: "2h 00min", Min: 120, Pct: 100}}
	v.RestStr = "1h 00min"
	var all strings.Builder
	if err := tmpl.ExecuteTemplate(&all, "time-target-results", v); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"Je Person", "Erika Muster", "weitere Personen (nicht einsehbar)", "1h 00min"} {
		if !strings.Contains(all.String(), w) {
			t.Errorf("Einzelrecht: %q fehlt", w)
		}
	}
	if strings.Contains(all.String(), "Du siehst nur deine eigenen") {
		t.Error("Einzelrecht: Hinweis auf eigene Buchungen gehört nicht dazu")
	}
	if dir := os.Getenv("PDH_TT_DUMP"); dir != "" { // Sichtprüfung im Browser (Scratchpad)
		_ = os.WriteFile(filepath.Join(dir, "full.html"), []byte(all.String()), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "own.html"), []byte(de.String()), 0o644)
	}
	// leer und Fehler
	var empty, failed strings.Builder
	if err := tmpl.ExecuteTemplate(&empty, "time-target-results", &TimeTargetView{Lang: "de", BaseURL: "/x"}); err != nil || !strings.Contains(empty.String(), "Noch keine Zeit gebucht.") {
		t.Errorf("Leerzustand: %v", err)
	}
	if err := tmpl.ExecuteTemplate(&failed, "time-target-results", &TimeTargetView{Lang: "de", Failed: true}); err != nil || !strings.Contains(failed.String(), "Die Zeiten konnten nicht geladen werden.") || strings.Contains(failed.String(), "Summe gesamt") {
		t.Errorf("Fehlerfall: %v", err)
	}
}

// Die Reiter an den Seiten laden den Baustein und zeigen nur die Zahl – die Listen der alten Reiter
// sind weg, sonst gäbe es zwei Wege mit zwei Sichten.
func TestTimeTabCountsFollowsSums(t *testing.T) {
	for _, f := range []string{"fault_detail", "ticket_detail", "task_detail"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", f+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, "range .TimeEntries") || strings.Contains(s, "len .TimeEntries") {
			t.Errorf("%s: die alte Zeitliste (.TimeEntries) darf nicht mehr gezeigt werden", f)
		}
		if !regexp.MustCompile(`hx-get="/time/ziel/\w+/`).MatchString(s) || !strings.Contains(s, ".TimeCount") {
			t.Errorf("%s: Baustein oder Zähler fehlt", f)
		}
	}
	for page, want := range map[string]string{"maintenance_detail": "/time/ziel/maintenance/", "infra_detail": "/time/ziel/infra/", "it_detail": "/time/ziel/it/"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", page+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s: Baustein %s fehlt", page, want)
		}
	}
	// nur beendete und bestätigte Buchungen zählen (gleiche Regel wie Summe und Assistent)
	if !strings.Contains(timeTargetDoneSQL, "NOT te.pending") || !strings.Contains(timeTargetDoneSQL, "ended_at IS NOT NULL") {
		t.Error("Zählregel: beendet und bestätigt")
	}
}
