package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Taste „Status“ im Menüband (0.82.327): Gruppe „Datensatz“ für Stammdaten, nur neuer Rahmen.

func rsBase(rs *recStateRibbon, newFrame bool) *BaseData {
	return &BaseData{Lang: "de", Page: "inventory", NewFrame: newFrame, RecState: rs}
}

func rsItem(t *testing.T, b *BaseData) ribbonItem {
	t.Helper()
	g, ok := recStateGroup(b)
	if !ok {
		t.Fatal("Gruppe Datensatz fehlt")
	}
	if g.Label != "Datensatz" || len(g.Items) != 1 || g.Items[0].Key != "rec-state" || g.Items[0].Label != "Status" || g.Items[0].Icon != "ti-adjustments" {
		t.Fatalf("Gruppe: %+v", g)
	}
	return g.Items[0]
}

func TestRecStateRibbonPerKind(t *testing.T) {
	for _, mod := range []string{"part", "storage", "infrastructure", "business_partner"} {
		rs := &recStateRibbon{Module: mod, ID: "11111111-1111-1111-1111-111111111111", CanEdit: true, CanDelete: true,
			State: recordState{Active: true}}
		it := rsItem(t, rsBase(rs, true))
		if it.Why != "" || len(it.Menu) == 0 {
			t.Fatalf("%s: Menü fehlt: %+v", mod, it)
		}
		var args []string
		for _, m := range it.Menu {
			if m.Action == "rec-state" {
				if !strings.HasPrefix(m.Arg, mod+":"+rs.ID+":") {
					t.Errorf("%s: Ziel %q", mod, m.Arg)
				}
				args = append(args, m.Arg[len(mod+":"+rs.ID+":"):])
			}
		}
		if got := strings.Join(args, ","); got != "lock,deactivate,mark,delete_now" {
			t.Errorf("%s: Aktionen %s", mod, got)
		}
		if it.On {
			t.Errorf("%s: aktiver Datensatz darf nicht hervorgehoben sein", mod)
		}
	}
}

func TestRecStateRibbonStates(t *testing.T) {
	id := "22222222-2222-2222-2222-222222222222"
	acts := func(s recordState) (string, ribbonItem) {
		it := rsItem(t, rsBase(&recStateRibbon{Module: "part", ID: id, CanEdit: true, CanDelete: true, State: s}, true))
		var a []string
		for _, m := range it.Menu {
			if m.Action == "rec-state" {
				a = append(a, strings.TrimPrefix(m.Arg, "part:"+id+":"))
			}
		}
		return strings.Join(a, ","), it
	}
	cases := []struct {
		s    recordState
		want string
		on   bool
	}{
		{recordState{Active: true, Locked: true}, "unlock,deactivate,mark,delete_now", true},
		{recordState{Active: false}, "lock,activate,mark,delete_now", true},
		{recordState{Active: false, Marked: true}, "lock,unmark,delete_now", true},
		{recordState{Active: false, Hidden: true}, "lock,activate,delete_now", true},
	}
	for _, c := range cases {
		got, it := acts(c.s)
		if got != c.want || it.On != c.on {
			t.Errorf("%+v: %s (on=%v), erwartet %s", c.s, got, it.On, c.want)
		}
	}
	// Zustand steht in der ersten, nicht klickbaren Zeile und im Tooltip
	_, it := acts(recordState{Active: false, Locked: true})
	if !it.On || !strings.Contains(it.Tip, "Gesperrt") || !strings.Contains(it.Tip, "Deaktiviert") || !it.Menu[0].Disabled ||
		!strings.Contains(it.Menu[0].Label, "Gesperrt") {
		t.Errorf("Zustand nicht sichtbar: %+v", it)
	}
}

func TestRecStateRibbonRights(t *testing.T) {
	id := "33333333-3333-3333-3333-333333333333"
	// ohne Recht: ausgegraut mit Grund, nie weg
	it := rsItem(t, rsBase(&recStateRibbon{Module: "storage", ID: id}, true))
	if it.Why == "" || len(it.Menu) != 0 {
		t.Errorf("ohne Recht: %+v", it)
	}
	// ohne Auswahl (Liste): grau mit Grund
	it = rsItem(t, rsBase(&recStateRibbon{Module: "part"}, true))
	if it.Why == "" || !strings.Contains(it.Why, "Eintrag wählen") {
		t.Errorf("ohne Auswahl: %+v", it)
	}
	// Anlage im Bau
	it = rsItem(t, rsBase(&recStateRibbon{Module: "infrastructure", InBuild: true}, true))
	if !strings.Contains(it.Why, "im Bau") {
		t.Errorf("im Bau: %+v", it)
	}
	// nur Bearbeiten-Recht: endgültig Löschen grau (Bereichsadministrator)
	it = rsItem(t, rsBase(&recStateRibbon{Module: "part", ID: id, CanEdit: true, State: recordState{Active: true}}, true))
	for _, m := range it.Menu {
		if m.Key == "rs-delete" && (m.Why == "" || m.Action != "") {
			t.Errorf("Löschen ohne Bereichsadmin: %+v", m)
		}
		if m.Key == "rs-lock" && (m.Why != "" || m.Action != "rec-state") {
			t.Errorf("Sperren mit Recht: %+v", m)
		}
	}
	// nur Bereichsadministrator ohne Bearbeiten-Recht: nur Löschen frei
	it = rsItem(t, rsBase(&recStateRibbon{Module: "part", ID: id, CanDelete: true, State: recordState{Active: true}}, true))
	for _, m := range it.Menu {
		switch m.Key {
		case "rs-delete":
			if m.Why != "" || m.Action != "rec-state" {
				t.Errorf("Löschen für Bereichsadmin: %+v", m)
			}
		case "rs-lock", "rs-deactivate", "rs-mark":
			if m.Why == "" || m.Action != "" {
				t.Errorf("%s ohne Bearbeiten-Recht: %+v", m.Key, m)
			}
		}
	}
	// Bestätigungstexte der gefährlichen Einträge wie bisher in der Leiste
	for _, m := range rsItem(t, rsBase(&recStateRibbon{Module: "part", ID: id, CanEdit: true, CanDelete: true, State: recordState{Active: true}}, true)).Menu {
		if (m.Key == "rs-mark" || m.Key == "rs-delete") && m.Confirm == "" {
			t.Errorf("%s ohne Rückfrage", m.Key)
		}
	}
}

func TestRecStateRibbonClassicUnchanged(t *testing.T) {
	rs := &recStateRibbon{Module: "part", ID: "x", CanEdit: true}
	if _, ok := recStateGroup(rsBase(rs, false)); ok {
		t.Error("klassischer Rahmen: keine Gruppe im Band")
	}
	if _, ok := recStateGroup(rsBase(nil, true)); ok {
		t.Error("Seite ohne Stammdatensatz: keine Gruppe")
	}
	// pageActions hängt die Gruppe ans Band der Seite
	b := rsBase(&recStateRibbon{Module: "part", ID: "x", CanEdit: true, State: recordState{Active: true}}, true)
	if wrGroupItems(pageActions(b), "Datensatz") == nil {
		t.Error("pageActions: Gruppe Datensatz fehlt")
	}
	// Vorlage: im neuen Rahmen kein zweiter Knopf in der Leiste, im klassischen bleibt er
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "record_meta.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "{{if and (not .NewFrame) (or .CanEdit .CanDelete)}}") {
		t.Error("record_meta: Knopf Status nur im klassischen Rahmen")
	}
}
