package web

import (
	"strings"
	"testing"
)

func TestWidgetArtConfig(t *testing.T) {
	cases := map[string]string{"": "fault", "unsinn": "fault", "ticket": "ticket", " task ": "task", "maintenance": "maintenance", "fault,ticket": "fault"}
	for in, want := range cases {
		if got := widgetArt(map[string]string{"art": in}); got != want {
			t.Errorf("%q: %q statt %q", in, got, want)
		}
	}
	if widgetArt(nil) != "fault" || widgetArtText(map[string]string{"art": "fault"}) != "" || widgetArtText(map[string]string{"art": "ticket"}) != "ticket" {
		t.Error("Vorgabe wird nicht erkannt")
	}
	if !widgetCounterOn(nil) || widgetCounterOn(map[string]string{"zaehler": "0"}) || !widgetCounterOn(map[string]string{"zaehler": "x"}) {
		t.Error("Zähler-Schalter")
	}
	want := map[string]string{"fault": "Aktuelle Störungen", "maintenance": "Aktuelle Wartungen", "ticket": "Aktuelle Tickets", "task": "Aktuelle Aufgaben"}
	for k, v := range want {
		if widgetTitle(map[string]string{"art": k}) != v {
			t.Errorf("Titel %s: %q", k, widgetTitle(map[string]string{"art": k}))
		}
	}
}

func TestSanitizeListFaultsConfig(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "list_faults", Size: 2, Config: map[string]string{"art": "ticket", "zaehler": "0", "x": "y"}},
		{ID: "b", Type: "list_faults", Size: 2, Config: map[string]string{"art": "fault", "zaehler": "1"}},
		{ID: "c", Type: "list_maintenance", Size: 2, Config: map[string]string{"art": "ticket"}},
		{ID: "d", Type: "list_faults", Size: 2, Config: map[string]string{"art": "böse"}},
	}
	out, err := sanitizeWidgets(in)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Config["art"] != "ticket" || out[0].Config["zaehler"] != "0" || out[0].Config["x"] != "" {
		t.Errorf("a: %+v", out[0].Config)
	}
	if out[1].Config != nil || out[2].Config != nil || out[3].Config != nil {
		t.Errorf("Vorgabe/andere Widgets speichern nichts: %+v %+v %+v", out[1].Config, out[2].Config, out[3].Config)
	}
}

func TestWidgetBoardCols(t *testing.T) {
	k := wvKindByKey("ticket")
	cols := wvBoardCols("de", k, []listItem{{Title: "a", Status: "open"}, {Title: "b", Status: "pending"}, {Title: "c", Status: "open"}})
	if len(cols) != 3 || len(cols[0].Items) != 2 || len(cols[1].Items) != 0 || len(cols[2].Items) != 1 {
		t.Errorf("Spalten: %+v", cols)
	}
}

func TestWidgetListRenderModes(t *testing.T) {
	d, _ := widgetDef("list_faults")
	items := []listItem{{Icon: "ti-ticket", Title: "Ticket eins", URL: "/tickets/1", Status: "open"}}
	out := renderWidgetBody(t, widgetBody{Def: d, Data: widgetList{Items: items, Cols: wvBoardCols("de", wvKindByKey("ticket"), items), Counter: "5 offen"}})
	for _, w := range []string{"Ticket eins", `class="wv-cnt"`, "5 offen", `data-m="list"`, `data-m="tiles"`, `data-m="board"`, `class="wv-tiles"`, `class="wv-board"`, `class="wv-card"`, `class="wv-row`, `data-wv-kind=`} {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt %q in: %s", w, out)
		}
	}
	empty := renderWidgetBody(t, widgetBody{Def: d, Data: widgetList{}})
	if strings.Contains(empty, `class="wv-cnt"`) || strings.Contains(empty, `class="wv-board"`) || !strings.Contains(empty, "Nichts offen") {
		t.Errorf("leer: %s", empty)
	}
}

func TestWidgetDaysConfig(t *testing.T) {
	cases := map[string]int{"": 14, "x": 14, "-1": 14, "999": 14, "0": 0, "7": 7, " 30 ": 30}
	for in, want := range cases {
		if got := widgetDays(map[string]string{"tage": in}); got != want {
			t.Errorf("%q: %d statt %d", in, got, want)
		}
	}
	if widgetDaysText(map[string]string{"tage": "14"}) != "" || widgetDaysText(map[string]string{"tage": "0"}) != "0" || widgetDaysText(map[string]string{"tage": "7"}) != "7" {
		t.Error("gespeicherte Form")
	}
	out, err := sanitizeWidgets([]WidgetInstance{{ID: "a", Type: "list_faults", Size: 2, Config: map[string]string{"tage": "7"}}, {ID: "b", Type: "list_faults", Size: 2, Config: map[string]string{"tage": "14"}}})
	if err != nil || out[0].Config["tage"] != "7" || out[1].Config != nil {
		t.Errorf("sanitize: %v %+v", err, out)
	}
}

func TestHighRowStyle(t *testing.T) {
	if defaultHighRowStyle.On || (HighRowStyle{}).CSS() != "" || (HighRowStyle{On: false, Color: "#ef4444"}).CSS() != "" {
		t.Error("Vorgabe muss aus sein und nichts ausgeben")
	}
	css := (HighRowStyle{On: true, Color: "#aa0000"}).CSS()
	if !strings.Contains(css, "--sev-high:#aa0000") || !strings.Contains(css, ".sev-lv-high") {
		t.Errorf("CSS: %q", css)
	}
	if strings.Contains((HighRowStyle{On: true, Color: "red;}body{x:y"}).CSS(), "red;}") {
		t.Error("ungültige Farbe darf nie ausgegeben werden")
	}
	s := HighRowStyle{On: true, Color: " #ABCDEF "}
	s.sanitize()
	if s.Color != "#abcdef" {
		t.Errorf("sanitize: %q", s.Color)
	}
	if !(workCard{Priority: "high"}).HighRow() || !(workCard{Priority: "critical"}).HighRow() || (workCard{Priority: "medium"}).HighRow() {
		t.Error("HighRow der Zeile")
	}
	a := Appearance{Brand: Branding{HighRow: HighRowStyle{On: true, Color: "#aa0000"}}}
	if !strings.Contains(string(a.CSS()), "--sev-high:#aa0000") {
		t.Error("Appearance.CSS ohne Farbe")
	}
	if strings.Contains(string((Appearance{}).CSS()), "sev-high") {
		t.Error("ohne Einstellung keine Regel")
	}
	// Vorgabe: Rot des Farbschemas (--err), Stärke 22 %; eigene Stärke wird begrenzt
	d := (HighRowStyle{On: true, Alpha: 22}).CSS()
	if !strings.Contains(d, "--sev-high:var(--err)") || !strings.Contains(d, "var(--sev-high) 22%") {
		t.Errorf("Vorgabe: %q", d)
	}
	if c := (HighRowStyle{On: true, Color: "#aa0000", Alpha: 40}).CSS(); !strings.Contains(c, "var(--sev-high) 40%") {
		t.Errorf("Stärke: %q", c)
	}
	for _, bad := range []int{0, 4, 61, 900} {
		s := HighRowStyle{On: true, Alpha: bad}
		s.sanitize()
		if s.Alpha != 22 || !strings.Contains(s.CSS(), "var(--sev-high) 22%") {
			t.Errorf("Stärke %d wird nicht begrenzt", bad)
		}
	}
}
// Stufen: kritisch/hoch/mittel/niedrig je Farbe und Stärke; erledigt ist grün, nie rot (Anwender 23.12.2026).
func TestSeverityLevelStyles(t *testing.T) {
	d := defaultHighRowStyle
	d.On = true
	css := d.CSS()
	for _, want := range []string{".sev-lv-crit", "--sev-crit:var(--err)", "var(--sev-crit) 34%", ".sev-lv-high", "--sev-done:var(--ok)", "var(--sev-done) 18%"} {
		if !strings.Contains(css, want) {
			t.Errorf("CSS ohne %q: %s", want, css)
		}
	}
	if strings.Contains(css, ".sev-lv-med") || strings.Contains(css, ".sev-lv-low") {
		t.Error("mittel und niedrig sind in der Vorgabe nicht gefärbt")
	}
	s := HighRowStyle{On: true, Med: SevLevel{On: true, Color: "#ffaa00", Alpha: 30}, Low: SevLevel{On: true}, HighOff: true}
	s.sanitize()
	css = s.CSS()
	for _, want := range []string{"--sev-med:#ffaa00", "var(--sev-med) 30%", "--sev-low:var(--info)", "var(--sev-low) 22%"} {
		if !strings.Contains(css, want) {
			t.Errorf("CSS ohne %q: %s", want, css)
		}
	}
	if strings.Contains(css, ".sev-lv-high") || strings.Contains(css, ".sev-lv-crit") {
		t.Error("ausgeschaltete Stufen dürfen nichts ausgeben")
	}
	if strings.Contains((HighRowStyle{On: true, Crit: SevLevel{On: true, Color: "red;}x{y"}}).CSS(), "red;}") {
		t.Error("ungültige Farbe darf nie ausgegeben werden")
	}
	for in, want := range map[string]string{"critical": "sev-lv-crit", "Kritisch": "sev-lv-crit", "high": "sev-lv-high", "Hoch": "sev-lv-high", "medium": "sev-lv-med", "Mittel": "sev-lv-med", "low": "sev-lv-low", "niedrig": "sev-lv-low"} {
		if got := sevRowClass(in, false); !strings.Contains(got, want) || !strings.Contains(got, "sev-row") {
			t.Errorf("sevRowClass(%q) = %q", in, got)
		}
	}
	if sevRowClass("", false) != "" || sevRowClass("urgent", false) != "" {
		t.Error("unbekannte Stufe: keine Klasse")
	}
	for _, p := range []string{"high", "critical", "medium", ""} {
		if got := sevRowClass(p, true); got != "sev-row sev-lv-done" {
			t.Errorf("erledigt (%q) muss grün sein, nicht nach Schweregrad: %q", p, got)
		}
	}
	if got := (workCard{Priority: "critical", Done: true}).SevCls(); strings.Contains(got, "crit") {
		t.Errorf("erledigte Karte: %q", got)
	}
	if got := (InfraRecordRow{State: "erledigt", Prio: "high"}).SevCls(); got != "sev-row sev-lv-done" {
		t.Errorf("erledigte Anlagenzeile: %q", got)
	}
}