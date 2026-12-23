package web

import (
	"strings"
	"testing"
)

// Alle Aufklappteile (0.82.372): eine Vorlage für Zuweisen/Fertigstellen, eine Aufklappzeile (pdhFeed.expToggle),
// ein Aussehen. Die Tests prüfen die gemeinsamen Bausteine und jede Stelle, die sie nutzt.

// row-act-btns: Reihenfolge Zuweisen, dann Fertigstellen; ohne Recht ausgegraut mit Hinweis; nichts ohne Stufe.
func TestRowActBtnsShared(t *testing.T) {
	d := func(done, assign int) map[string]any {
		return map[string]any{"Key": "ticket", "ID": wbID, "URL": "/tickets/" + wbID, "Form": "", "Icon": "", "Label": "", "Done": done, "Assign": assign}
	}
	on := renderTmpl(t, "row-act-btns", d(rowBtnOn, rowBtnOn))
	i, j := strings.Index(on, "Zuweisen"), strings.Index(on, "Fertigstellen")
	if i < 0 || j < 0 || i > j {
		t.Errorf("Reihenfolge Zuweisen vor Fertigstellen:\n%s", on)
	}
	for _, want := range []string{`class="wa-row-acts"`, `data-wa-rowdone="ticket:` + wbID + `"`, `data-wa-url="/tickets/` + wbID + `"`, "focus=assign"} {
		if !strings.Contains(on, want) {
			t.Errorf("ohne %q:\n%s", want, on)
		}
	}
	off := renderTmpl(t, "row-act-btns", d(rowBtnOff, rowBtnOff))
	if strings.Count(off, `aria-disabled="true"`) != 2 || strings.Count(off, "Dafür fehlt dir das Recht") != 2 || strings.Contains(off, "data-wa-rowdone") {
		t.Errorf("ausgegraut, nie ausgeblendet:\n%s", off)
	}
	if none := strings.TrimSpace(renderTmpl(t, "row-act-btns", d(rowBtnNone, rowBtnNone))); none != "" {
		t.Errorf("ohne Stufe nichts: %q", none)
	}
	form := d(rowBtnOn, rowBtnNone)
	form["Form"], form["Icon"], form["Label"] = "/setup/1/end", "ti-player-stop", "Beenden"
	if out := renderTmpl(t, "row-act-btns", form); !strings.Contains(out, `action="/setup/1/end"`) || !strings.Contains(out, "Beenden") || strings.Contains(out, "data-wa-rowdone") {
		t.Errorf("Art mit POST-Weg:\n%s", out)
	}
}

// Leitstand-Zeile und Widget-Zeile nutzen dieselbe Vorlage: gleiches Markup der Knöpfe.
func TestRowActsSameInBoardAndWidget(t *testing.T) {
	k := workKinds["ticket"]
	c := workCard{RowDone: rowBtnOn, RowAssign: rowBtnOff}
	c.ID = wbID
	board := renderTmpl(t, "wa-row-acts", map[string]any{"C": c, "K": k})
	def, _ := widgetDef("list_faults")
	widget := renderWidgetBody(t, widgetBody{Def: def, Feed: true, Data: []listItem{{Title: "Pumpe", URL: "/tickets/" + wbID, FeedKind: "ticket", FeedID: wbID, RowDone: rowBtnOn, RowAssign: rowBtnOff}}})
	for _, want := range []string{`class="wa-row-acts"`, `data-wa-rowdone="ticket:` + wbID + `"`, `class="btn btn-small wa-row-btn off"`, `aria-disabled="true"`} {
		if !strings.Contains(board, want) {
			t.Errorf("Leitstand ohne %q:\n%s", want, board)
		}
		if !strings.Contains(widget, want) {
			t.Errorf("Widget ohne %q:\n%s", want, widget)
		}
	}
	if strings.Contains(widget, "wv-done") || strings.Contains(widget, "wv-btn") || strings.Contains(widget, "wa-board-reader") {
		t.Errorf("Widget: Überbleibsel der alten Knöpfe oder des festen Lesebereichs:\n%s", widget)
	}
}

// Kachel-Liste: Zeilenfarbe bei hoch, nur dort.
func TestDwLiHighRow(t *testing.T) {
	def, _ := widgetDef("list_mine")
	out := renderWidgetBody(t, widgetBody{Def: def, Feed: true, Data: []listItem{
		{Title: "Dringend", URL: "/faults/1", FeedKind: "fault", FeedID: "1", Sev: sevRowClass("high", false)},
		{Title: "Ruhig", URL: "/faults/2", FeedKind: "fault", FeedID: "2"},
	}})
	if n := strings.Count(out, "sev-lv-high"); n != 1 {
		t.Errorf("genau eine Zeile in Zeilenfarbe, %d:\n%s", n, out)
	}
	if !strings.Contains(out, `class="dw-li sev-row sev-lv-high"`) {
		t.Errorf("dw-li trägt sev-high-row:\n%s", out)
	}
}

// Reiter „Vorgänge“ der Anlage: nur offene Vorgänge mit hoch/kritisch; Zeile ist per Tastatur bedienbar.
func TestInfraRecordRowHighRow(t *testing.T) {
	for _, c := range []struct {
		state, prio string
		want        bool
	}{{"offen", "high", true}, {"offen", "critical", true}, {"offen", "medium", false}, {"offen", "", false}, {"erledigt", "high", false}} {
		if got := (InfraRecordRow{State: c.state, Prio: c.prio}).HighRow(); got != c.want {
			t.Errorf("%s/%s: %v statt %v", c.state, c.prio, got, c.want)
		}
	}
	res := InfraRecordsResult{Symbols: true, Rows: []InfraRecordRow{{Kind: "fault", ID: "9", Title: "Pumpe", State: "offen", Prio: "high"}}}
	out := renderTmpl(t, "infra-records-more", res)
	for _, want := range []string{`class="sev-row sev-lv-high"`, `data-feed-kind="fault"`, `tabindex="0"`, `aria-expanded="false"`} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
}

// Anlagen-Infoseite: offene Vorgänge mit hoch/kritisch in Zeilenfarbe, Aufklappzeile mit Baustein im neuen Rahmen.
func TestAssetInfoItemHigh(t *testing.T) {
	src := readTemplate(t, "asset_info.gohtml")
	for _, want := range []string{`ai-item{{with .Sev}} {{.}}{{end}}`, `data-rx-feed="{{$g.Key}}:{{.ID}}"`} {
		if !strings.Contains(src, want) {
			t.Errorf("asset_info.gohtml ohne %q", want)
		}
	}
}

// Skript und Stil: gemeinsame Aufklappzeile, Escape, ausgegraute Knöpfe, einfache Ausklappfelder.
func TestAufklappAssets(t *testing.T) {
	app := uiFile(t, "pdh-app.js")
	for _, want := range []string{"data-rx-feed", "rxFeed", "pdhFeed.open", "rxEditOff", "rxDoneOff", "aria-disabled", "Escape", "Dafür fehlt dir das Recht"} {
		if !strings.Contains(app, want) {
			t.Errorf("pdh-app.js ohne %q", want)
		}
	}
	css := uiFile(t, "pdh.css")
	for _, want := range []string{".pdh-disc>summary", ".wa-row-acts", ".rx-box .btn.off"} {
		if !strings.Contains(css, want) {
			t.Errorf("pdh.css ohne %q", want)
		}
	}
	if strings.Contains(uiFile(t, "worktree.css"), ".wa-row-acts") {
		t.Error("worktree.css: Zeilenknöpfe stehen gemeinsam in pdh.css")
	}
	// Zeilen der alten Startseite: im neuen Rahmen der Baustein statt eigener Knöpfe (die klassischen Listen bleiben
	// unverändert, dort fehlt pdh-feed.js)
	if d := readTemplate(t, "dashboard.gohtml"); !strings.Contains(d, "rxFeed") {
		t.Error("dashboard.gohtml: Zeilen ohne data-rx-feed")
	}
	if !strings.Contains(readTemplate(t, "dashboard.gohtml"), "sev-high-row") {
		t.Error("dashboard.gohtml: Zeilenfarbe hoch fehlt")
	}
}
