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
	for _, w := range []string{"Ticket eins", `class="wv-cnt"`, "5 offen", `data-m="list"`, `data-m="tiles"`, `data-m="board"`, `class="wv-tiles"`, `class="wv-board"`, `class="wv-card"`} {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt %q in: %s", w, out)
		}
	}
	empty := renderWidgetBody(t, widgetBody{Def: d, Data: widgetList{}})
	if strings.Contains(empty, `class="wv-cnt"`) || strings.Contains(empty, `class="wv-board"`) || !strings.Contains(empty, "Nichts offen") {
		t.Errorf("leer: %s", empty)
	}
}
