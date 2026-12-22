package web

import (
	"regexp"
	"strings"
	"testing"
)

// Listen mit abgesetzten Zeilen und immer nur einer offenen Zeile (0.82.325, Anwender 22.12.2026:
// „es ist immer nur eine offen“, „jede zweite Zeile farblich absetzen … auch im Dashboard und in den
// Terminalseiten“). Reine Quelltextprüfung: Farben nur aus Variablen, keine festen Werte.

var zebraColorRe = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`)

func TestZebraRowsInLists(t *testing.T) {
	if !strings.Contains(uiFile(t, "tokens.css"), "--row-alt:color-mix(in srgb,var(--text)") {
		t.Error("tokens.css: --row-alt fehlt (Farbe der abgesetzten Zeile folgt --text)")
	}
	wt := uiFile(t, "worktree.css")
	zi, oi := strings.Index(wt, "tr[data-wa-row].wa-alt"), strings.Index(wt, "tr[data-wa-row].wa-open")
	if zi < 0 || oi < 0 || zi > oi {
		t.Error("worktree.css: .wa-alt muss vor .wa-open stehen, damit die aufgeklappte Zeile ihre Hervorhebung behält")
	}
	if !strings.Contains(wt, "var(--row-alt)") {
		t.Error("worktree.css: Zebra nimmt --row-alt")
	}
	js := uiFile(t, "pdh-tree.js")
	for _, want := range []string{"function zebra()", "tr[data-wa-row]", "'wa-alt'", "\n  zebra();"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tree.js ohne %q", want)
		}
	}
	// Dashboard-Kacheln
	dw := readTemplate(t, "widgets/dashboard_widgets.gohtml")
	if !strings.Contains(dw, ".dw-list>.dw-li:nth-child(even)") {
		t.Error("dashboard_widgets.gohtml: jede zweite Kachelzeile fehlt")
	}
	// Terminalseiten: Vorgangsliste, Vorgangsleiste, Störungen/Tickets/Messstellen/Wartung
	term := readTemplate(t, "terminal.gohtml")
	for _, want := range []string{".v-list>.v-row:nth-child(even)", "li.vb-row:nth-child(even)"} {
		if !strings.Contains(term, want) {
			t.Errorf("terminal.gohtml ohne %q", want)
		}
	}
	if !strings.Contains(uiFile(t, "pdh-slides.css"), ".t-list li:nth-child(even)") {
		t.Error("pdh-slides.css: .t-list ohne abgesetzte zweite Zeile")
	}
	// keine festen Farbwerte in den neuen Regeln
	for _, f := range []struct{ name, text string }{{"worktree.css", wt}, {"tokens.css(row-alt)", rowAltLine(uiFile(t, "tokens.css"))}} {
		for _, line := range strings.Split(f.text, "\n") {
			if strings.Contains(line, "row-alt") && zebraColorRe.MatchString(line) {
				t.Errorf("%s: feste Farbe in Zebra-Regel: %s", f.name, strings.TrimSpace(line))
			}
		}
	}
}

func rowAltLine(css string) string {
	for _, l := range strings.Split(css, "\n") {
		if strings.Contains(l, "--row-alt:") {
			return l
		}
	}
	return ""
}

// Genau eine Zeile offen: openRow schließt zuerst alle offenen Zeilen (closeRow), ein Klick auf die offene
// Zeile klappt sie nur zu.
func TestListOpensOnlyOneRow(t *testing.T) {
	js := uiFile(t, "pdh-tree.js")
	i := strings.Index(js, "function openRow(")
	if i < 0 {
		t.Fatal("openRow fehlt")
	}
	body := js[i:]
	if j := strings.Index(body, "closeRow();"); j < 0 || j > strings.Index(body, "row.after(panel)") {
		t.Error("openRow muss vor dem Einfügen der neuen Aufklappzeile closeRow() aufrufen")
	}
	c := strings.Index(js, "function closeRow(")
	if c < 0 || !strings.Contains(js[c:c+400], "querySelectorAll('tr.wa-brief-row')") || !strings.Contains(js[c:c+600], ".wa-open") {
		t.Error("closeRow muss alle Aufklappzeilen entfernen und alle .wa-open zurücksetzen")
	}
}

// Dateien auf Zeile, Kachel und Karte ziehen, Büroklammer im Menüband (0.82.325): nur Datei-Drags,
// Karten-Drags im Board bleiben unberührt; nur der neue Rahmen lädt das Skript.
func TestDropTargetsAndPaperclip(t *testing.T) {
	js := uiFile(t, "pdh-drop.js")
	for _, want := range []string{"'Files'", "data-drop-ref", "a.dw-li[data-feed-kind][data-feed-id]", ".wa-card[data-kind][data-id]",
		"/api/v1/attachments/", "pdhImage", "pdhT", "rec-attach"[:0] + "pick", "403"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-drop.js ohne %q", want)
		}
	}
	if strings.Contains(js, "{{") {
		t.Error("pdh-drop.js: keine Vorlagen-Syntax")
	}
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "'rec-attach'") {
		t.Error("pdh-frame.js: Aktion rec-attach fehlt")
	}
	if !strings.Contains(readTemplate(t, "frame.gohtml"), `uiURL "pdh-drop.js"`) {
		t.Error("frame.gohtml lädt pdh-drop.js nicht")
	}
	if strings.Contains(readTemplate(t, "base.gohtml"), "pdh-drop.js") {
		t.Error("klassischer Rahmen bleibt unverändert")
	}
	for _, f := range []string{"widgets/work_board.gohtml", "kvp.gohtml", "projects.gohtml"} {
		if !strings.Contains(readTemplate(t, f), "data-drop-ref=") {
			t.Errorf("%s: Zeile ohne data-drop-ref", f)
		}
	}
	if !strings.Contains(uiFile(t, "pdh.css"), ".pdh-drop-over") {
		t.Error("pdh.css: Markierung .pdh-drop-over fehlt")
	}
}

func TestPaperclipRibbonItem(t *testing.T) {
	k := workKinds["fault"]
	b := &BaseData{Lang: "de"}
	find := func(items []ribbonItem) (ribbonItem, bool) {
		for _, it := range items {
			if it.Key == "rec-attach" {
				return it, true
			}
		}
		return ribbonItem{}, false
	}
	// ohne markierten Eintrag: grau mit Grund
	it, ok := find(workEditItems(b, k, "", nil, nil))
	if !ok || it.Why == "" || it.Icon != "ti-paperclip" {
		t.Errorf("ohne Auswahl: Büroklammer grau erwartet, ist %+v", it)
	}
	// mit Recht: Bezug art:id
	rec := &workRecActs{Attach: workAct{OK: true, Arg: "fault:abc"}}
	gate := func(it ribbonItem, a workAct) ribbonItem {
		if !a.OK {
			it.Why = a.Why
		}
		return it
	}
	it, _ = find(workEditItems(b, k, "abc", rec, gate))
	if it.Why != "" || it.Arg != "fault:abc" || it.Action != "rec-attach" {
		t.Errorf("mit Recht: %+v", it)
	}
	// ohne Recht: grau mit dem Grund
	rec = &workRecActs{Attach: workAct{Why: "kein Recht"}}
	it, _ = find(workEditItems(b, k, "abc", rec, gate))
	if it.Why != "kein Recht" {
		t.Errorf("ohne Recht: %+v", it)
	}
	// Rüstzeit: Recht Bearbeiten, sonst grau
	in := workRecInput{Kind: workKinds[setupRef], ID: "s1", Open: true, Lang: "de",
		Can: func(string) bool { return false }, Anywhere: func(string) bool { return false }}
	if a := buildWorkRecActs(in).Attach; a.OK || a.Why == "" {
		t.Errorf("Rüstzeit ohne Recht: %+v", a)
	}
	in.Kind, in.Can = k, func(string) bool { return false }
	if a := buildWorkRecActs(in).Attach; !a.OK || a.Arg != "fault:s1" {
		t.Errorf("Störung: Anhang wer sie sieht: %+v", a)
	}
}
