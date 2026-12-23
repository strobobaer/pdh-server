package web

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// Reiter der aufgeklappten Zeile kommen aus der Reiterliste der Detailseite (keine zweite Liste).
func TestRowTabKeysMatchDetailTabs(t *testing.T) {
	have := map[string]bool{}
	for _, tb := range workDetailTabs["ticket"] {
		have[tb.Key] = true
	}
	for kind, keys := range rowTabKeys {
		for _, key := range keys {
			if !have[key] {
				t.Errorf("%s: Reiter %q fehlt in workDetailTabs", kind, key)
			}
			if l, _ := rowTabInfo(key); l == key {
				t.Errorf("%s: Reiter %q ohne Beschriftung aus workDetailTabs", kind, key)
			}
		}
	}
	k := workKinds["ticket"]
	if got := rowTabSrc(k, wbID, "time"); got != "/time/ziel/ticket/"+wbID {
		t.Errorf("time: %s", got)
	}
	if got := rowTabSrc(k, wbID, "history"); got != "/records/history/"+k.Module+"/"+wbID {
		t.Errorf("history: %s", got)
	}
	if got := rowTabSrc(k, wbID, "docs"); got != "/work/ticket/"+wbID+"/pane/docs" {
		t.Errorf("docs: %s", got)
	}
}

func renderTmpl(t *testing.T, name string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := bindLang(loadTestTemplates(t), "de").ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// Lesebereich im Layout „row“: Reiterleiste, ausgegraute Reiter ohne Quelle, keine dritte Spalte, kein Knopf Fertigstellen.
func TestRowFeedLayoutRender(t *testing.T) {
	k := workKinds["ticket"]
	d := workFeedData{Lang: "de", Layout: "row", Rows: 5, CanComplete: true, CanEdit: true, Open: true}
	d.Kind, d.ID, d.Title = k, wbID, "T"
	d.RowTabs = []rowTab{
		{Key: "time", Label: "Zeit", Icon: "ti-clock", Src: "/time/ziel/ticket/" + wbID},
		{Key: "parts", Label: "Ersatzteile", Icon: "ti-box", Off: true, Why: "Dafür fehlt dir das Recht"},
	}
	out := renderTmpl(t, "wa-feed", d)
	for _, want := range []string{`data-wa-layout="row"`, `role="tablist"`, `data-rt="time"`, `data-src="/time/ziel/ticket/` + wbID + `"`,
		`data-rt="parts"`, `aria-disabled="true"`, `title="Dafür fehlt dir das Recht"`, `data-pin-kind="ticket"`, "wa-rowpanes"} {
		if !strings.Contains(out, want) {
			t.Errorf("ohne %q:\n%s", want, out)
		}
	}
	i := strings.Index(out, `data-rt="parts"`)
	j := strings.Index(out[i:], ">")
	if tag := out[i : i+j]; strings.Contains(tag, "data-src") {
		t.Errorf("ausgegrauter Reiter hat eine Quelle: %s", tag)
	}
	if strings.Contains(out, "wa-col-hist") || strings.Contains(out, "data-wa-complete") {
		t.Errorf("dritte Spalte oder Fertigstellen im Zeilen-Layout:\n%s", out)
	}
	// ohne Layout keine Leiste
	d.Layout, d.RowTabs = "", nil
	if out := renderTmpl(t, "wa-feed", d); strings.Contains(out, "wa-rowtabs") || strings.Contains(out, `data-wa-layout="row"`) {
		t.Error("Leiste ohne Layout row")
	}
}

// Oberste Zeile: Fertigstellen und Zuweisen je Stufe (an / ausgegraut / nichts); klassische Zeile unverändert.
func TestRowActsRender(t *testing.T) {
	k := workKinds["ticket"]
	row := func(c workCard, tree bool) string {
		c.ID, c.Title = wbID, "T"
		return renderTmpl(t, "wa-row", map[string]any{"C": c, "K": k, "T": tree})
	}
	on := row(workCard{RowDone: rowBtnOn, RowAssign: rowBtnOn}, true)
	if !strings.Contains(on, `data-wa-rowdone="ticket:`+wbID+`"`) || !strings.Contains(on, "?tab=edit&amp;focus=assign") {
		t.Errorf("Knöpfe fehlen:\n%s", on)
	}
	if strings.Contains(on, `aria-disabled="true"`) {
		t.Error("an, aber ausgegraut")
	}
	off := row(workCard{RowDone: rowBtnOff, RowAssign: rowBtnOff}, true)
	if strings.Contains(off, "data-wa-rowdone") || strings.Contains(off, "focus=assign") ||
		strings.Count(off, `aria-disabled="true"`) < 2 || !strings.Contains(off, "Dafür fehlt dir das Recht") {
		t.Errorf("ausgegraute Knöpfe:\n%s", off)
	}
	none := row(workCard{}, true)
	if strings.Contains(none, "wa-row-acts") || strings.Contains(none, "data-wa-rowdone") {
		t.Errorf("Knöpfe ohne Stufe:\n%s", none)
	}
	if cl := row(workCard{RowDone: rowBtnOn, RowAssign: rowBtnOn}, false); strings.Contains(cl, "data-wa-rowdone") || strings.Contains(cl, "wa-row-acts") {
		t.Errorf("klassische Zeile verändert:\n%s", cl)
	}
}

// Skript und Stil: Klick, Reiter, Sperre, Fertigstellen, Sprung zum Feld.
func TestRowPanelAssets(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile("../../web/static/ui/" + p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	feed, tree, css, frame := read("pdh-feed.js"), read("pdh-tree.js"), read("pdh-feed.css"), read("pdh-frame.js")
	for _, want := range []string{".wa-rowtab", "aria-disabled", "layout=row", "pdh.pins.", "data-denied"} {
		if !strings.Contains(feed, want) {
			t.Errorf("pdh-feed.js ohne %q", want)
		}
	}
	for _, want := range []string{"layout: 'row'", "aria-expanded", "Escape"} {
		if !strings.Contains(tree, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
	// Fertigstellen in der obersten Zeile und die gemeinsame Aufklappzeile bedient pdh-feed.js für alle Listen
	for _, want := range []string{"data-wa-rowdone", "pdhComplete", "expToggle", "expShut", "Escape"} {
		if !strings.Contains(feed, want) {
			t.Errorf("pdh-feed.js ohne %q", want)
		}
	}
	if strings.Contains(tree, "data-wa-rowdone") {
		t.Error("pdh-tree.js: Fertigstellen gehört in pdh-feed.js (eine Stelle für alle Listen)")
	}
	if !strings.Contains(css, ".wa-rowtab") || !strings.Contains(css, `[aria-disabled`) {
		t.Error("pdh-feed.css ohne Reiterregeln")
	}
	if !strings.Contains(frame, "focus") {
		t.Error("pdh-frame.js ohne Sprung zum Feld")
	}
	if strings.Contains(tree, "Ansehen") {
		t.Error("Knopf Ansehen in pdh-tree.js")
	}
}
