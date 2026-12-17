package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Wächter „klassisch unverändert“ (0.90.0 Paket 5b, übrige Bereiche): Der Inhalt der Seiten aus
// Planung, Anlagen (IT), Wissen und Daten bleibt im klassischen Rahmen (NewFrame=false, AreaFrame=nil)
// Byte für Byte gleich. Festgehalten in testdata/classic_area5b_<vorlage>.golden, neu schreiben nur
// bewusst mit PDH_GOLDEN_UPDATE=1 (und den Unterschied im Commit nennen).

func classicArea5bCases(t *testing.T) map[string][]classicCase {
	t.Helper()
	cases := map[string][]classicCase{}

	itFull := ITPageData{Stats: map[string]int{"total": 2, "active": 1, "servers": 1, "network": 0}, Filter: "server", NetFilter: "offline",
		NetCandidates: 3, Types: []ITTypeOption{{Value: "server", Label: "Server"}}, Filters: []ITTypeOption{{Value: "server", Label: "Server"}},
		Assets: []ITAssetView{{ID: "a1", Name: "Server 1", TypeLabel: "Server", TypeIcon: "ti-server", StatusLabel: "Aktiv", StatusClass: "b-green",
			IPAddress: "192.0.2.1", Hostname: "srv1", Location: "Raum", InfraName: "Halle", NetSource: true, NetStateLabel: "offline", NetStateClass: "b-red"}}}
	itFull.Title = "IT-Infrastruktur"
	itEmpty := ITPageData{Stats: map[string]int{}}
	itEmpty.Title = "IT-Infrastruktur"
	cases["it"] = []classicCase{{"full", itFull}, {"empty", itEmpty}}

	msFull := MSListData{Type: "handbook", View: "read", Query: "x", CanEdit: true, CanApprove: true, CanManage: true,
		CountReleased: 2, CountRead: 1, CountReview: 1, CountDraft: 1, CountDue: 1, Message: "Gespeichert.", Error: "Fehler"}
	msFull.Title = "Managementsysteme"
	msPlain := MSListData{}
	msPlain.Title = "Managementsysteme"
	cases["ms_list"] = []classicCase{{"full", msFull}, {"plain", msPlain}}

	pl := PlannerData{Tab: "keiner", Message: "Gespeichert.", Error: "Fehler", CanPlan: true, CanMaintView: true}
	pl.Title = "Planer"
	pl2 := PlannerData{Tab: "keiner"}
	pl2.Title = "Planer"
	cases["planner"] = []classicCase{{"head", pl}, {"plain", pl2}}

	imp := ConnectionsPageData{Direction: "import", Notice: "Hinweis", Connections: []ConnectionView{{ID: "c1", Kind: "mqtt", KindLabel: "MQTT", Name: "Broker", Enabled: true}}}
	imp.Title = "Import"
	impRO := ConnectionsPageData{Direction: "import"}
	impRO.Title = "Import"
	cases["import"] = []classicCase{{"list", imp}, {"readonly", impRO}}

	exp := ConnectionsPageData{Direction: "export", Notice: "Hinweis", Connections: []ConnectionView{{ID: "c2", Kind: "pdf", KindLabel: "PDF", Name: "Bericht", Enabled: true}}}
	exp.Title = "Export"
	expRO := ConnectionsPageData{Direction: "export"}
	expRO.Title = "Export"
	cases["export"] = []classicCase{{"list", exp}, {"readonly", expRO}}

	sy := SyncPageData{Notice: "Gespeichert.", Err: "Fehler"}
	sy.Title = "Abgleich"
	cases["sync"] = []classicCase{{"empty", sy}}

	st := StatisticsPageData{CanManage: true, Err: "Fehler"}
	st.Title = "Statistik"
	cases["statistics"] = []classicCase{{"manage", st}}

	trn := TrainingsData{Message: "Gespeichert."}
	trn.Title = "Schulungen"
	cases["trainings"] = []classicCase{{"own", trn}}

	m3 := M365PageData{Message: "Gespeichert.", Err: "Fehler"}
	m3.Title = "Vorlagen & Signaturen"
	cases["m365"] = []classicCase{{"plain", m3}}
	cal := CalendarData{Label: "01.12. – 14.12.2026", Conflicts: 2, Warns: 1, Show: map[string]bool{}, Counts: map[string]int{}}
	cal.Title = "Kalender"
	cases["calendar"] = []classicCase{{"head", cal}}
	return cases
}

func TestClassicArea5bContentUnchanged(t *testing.T) {
	base := loadTestTemplates(t)
	cases := classicArea5bCases(t)
	pages := make([]string, 0, len(cases))
	for p := range cases {
		pages = append(pages, p)
	}
	sort.Strings(pages)
	for _, page := range pages {
		c, err := base.Clone()
		if err != nil {
			t.Fatal(err)
		}
		c = bindLang(c, "de")
		if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
			t.Fatalf("%s: %v", page, err)
		}
		var out strings.Builder
		for _, cc := range cases[page] {
			var buf bytes.Buffer
			if err := c.ExecuteTemplate(&buf, "content", cc.data); err != nil {
				t.Fatalf("%s/%s: %v", page, cc.name, err)
			}
			fmt.Fprintf(&out, "===== %s =====\n%s\n", cc.name, buf.String())
		}
		got := classicVendorRe.ReplaceAllString(strings.ReplaceAll(out.String(), "\r\n", "\n"), "/vendor/V/")
		golden := filepath.Join("testdata", "classic_area5b_"+page+".golden")
		if os.Getenv("PDH_GOLDEN_UPDATE") == "1" {
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%s fehlt – mit PDH_GOLDEN_UPDATE=1 erzeugen: %v", golden, err)
		}
		if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
			t.Errorf("Inhalt von %s im klassischen Rahmen hat sich verändert (%s): %s", page, golden, firstDiff(w, got))
		}
	}
}
