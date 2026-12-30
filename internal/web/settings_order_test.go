package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Verwaltungsbaum sortieren (Entwurf 2026-12-24-baum-stammdaten-design.md, Teil 3) – ohne Datenbank.

func orderKeys(groups []settingsGroupDef) (out []string, leaves map[string][]string) {
	leaves = map[string][]string{}
	for _, g := range groups {
		out = append(out, g.Key)
		for _, l := range g.Leaves {
			leaves[g.Key] = append(leaves[g.Key], l.Key)
		}
	}
	return out, leaves
}

func countLeaves(groups []settingsGroupDef) (n int) {
	for _, g := range groups {
		n += len(g.Leaves)
	}
	return n
}

func TestTreeOrderDefaultAndUpdates(t *testing.T) {
	g0, l0 := orderKeys(settingsGroups)
	for _, raw := range []string{"", "kaputt", "{}"} {
		g, l := orderKeys(applyTreeOrder(settingsGroups, parseTreeOrder(raw)))
		if !reflect.DeepEqual(g, g0) || !reflect.DeepEqual(l, l0) {
			t.Errorf("%q ändert die Vorgabe", raw)
		}
	}
	// gespeichert: Server vor Allgemein, E-Mail nach Server ganz vorn; Unbekanntes und Doppeltes zählt nicht.
	// Alles nicht Genannte (wie eine neue Seite nach einem Update) steht in seiner Vorgabe-Gruppe am Ende.
	o := treeOrder{Groups: []string{"g:server", "g:weg", "g:server"}, Leaves: map[string][]string{
		"g:server": {"srv:mail", "srv:database", "weg:x", "srv:mail"},
		"g:mail":   {"srv:mail"},
		"g:weg":    {"srv:server"},
	}}
	got := applyTreeOrder(settingsGroups, o)
	g, l := orderKeys(got)
	if g[0] != "g:server" || g[1] != "g:allgemein" || len(g) != len(g0) {
		t.Errorf("Gruppen: %v", g)
	}
	want := append([]string{"srv:mail", "srv:database"}, "srv:server", "nav:security", "srv:logging", "srv:dr", "srv:cache", "srv:vault")
	if !reflect.DeepEqual(l["g:server"], want) {
		t.Errorf("g:server: %v", l["g:server"])
	}
	if reflect.DeepEqual(l["g:mail"], l0["g:mail"]) || countLeaves(got) != countLeaves(settingsGroups) {
		t.Errorf("Blätter doppelt oder verloren: %v", l["g:mail"])
	}
	if _, after := orderKeys(settingsGroups); !reflect.DeepEqual(after, l0) {
		t.Error("die Vorgabe wurde verändert")
	}
}

func TestMoveTreeItem(t *testing.T) {
	check := func(item, group, before string) []settingsGroupDef {
		t.Helper()
		out, ok := moveTreeItem(settingsGroups, item, group, before)
		if !ok {
			t.Fatalf("move %s %s %s abgelehnt", item, group, before)
		}
		if countLeaves(out) != countLeaves(settingsGroups) {
			t.Fatalf("Blätter verloren")
		}
		return out
	}
	_, l := orderKeys(check("srv:database", "g:server", "srv:server"))
	if l["g:server"][0] != "srv:database" || l["g:server"][1] != "srv:server" {
		t.Errorf("nach oben: %v", l["g:server"])
	}
	_, l = orderKeys(check("srv:mail", "g:server", ""))
	if last := l["g:server"][len(l["g:server"])-1]; last != "srv:mail" || strings.Contains(strings.Join(l["g:mail"], " "), "srv:mail") {
		t.Errorf("in Gruppe: %v %v", l["g:server"], l["g:mail"])
	}
	g, _ := orderKeys(check("g:server", "", "g:allgemein"))
	if g[0] != "g:server" {
		t.Errorf("Gruppe nach oben: %v", g)
	}
	g, _ = orderKeys(check("g:allgemein", "", ""))
	if g[len(g)-1] != "g:allgemein" {
		t.Errorf("Gruppe ans Ende: %v", g)
	}
	for _, x := range [][3]string{
		{"weg:x", "g:server", ""}, {"srv:mail", "g:neu", ""}, {"srv:mail", "g:server", "srv:vpn"},
		{"srv:mail", "g:server", "srv:mail"}, {"g:server", "", "g:weg"}, {"g:server", "", "g:server"}, {"srv:mail", "", ""},
	} {
		if _, ok := moveTreeItem(settingsGroups, x[0], x[1], x[2]); ok {
			t.Errorf("%v angenommen", x)
		}
	}
}

func treeOrderPost(h *Handler, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/admin/gestaltung/baum", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "a1", Role: users.RoleAdmin}))
	w := httptest.NewRecorder()
	h.TreeOrderSaveWeb(w, req)
	return w
}

func TestTreeOrderSaveAndTree(t *testing.T) {
	none := sfHandler("system.ui_defaults")
	if w := treeOrderPost(none, url.Values{"item": {"srv:mail"}, "group": {"g:server"}}); w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", w.Code)
	}

	h := sfHandler(permTreeOrder, "system.backup")
	if w := treeOrderPost(h, url.Values{"item": {"weg:x"}, "group": {"g:server"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("unbekanntes Blatt: %d", w.Code)
	}
	w := treeOrderPost(h, url.Values{"item": {"nav:backup"}, "group": {"g:allgemein"}})
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/admin/gestaltung/baum?") {
		t.Fatalf("verschieben: %d %s", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(memSetting(h, keyTreeOrder), "nav:backup") {
		t.Fatalf("nicht gespeichert: %q", memSetting(h, keyTreeOrder))
	}

	// der Baum folgt, die Sicht bleibt
	r := sfReq("/admin/backup")
	b := sfBase(h, r)
	b.CanBackup = true
	h.attachSettingsTree(r, b)
	if b.Settings == nil || b.Settings.Sel.Group != "g:allgemein" {
		t.Fatalf("Gruppe der Auswahl: %+v", b.Settings)
	}
	vis := visibleSettingsLeaves(t, *b.Settings.Tree)
	all := strings.Join(vis["g:allgemein"], " ") + "|" + strings.Join(vis["g:updates"], " ") + "|" + strings.Join(vis["g:stammdaten"], " ")
	if vis["g:allgemein"][0] != "nav:backup" || len(vis["g:updates"]) != 0 || !strings.Contains(all, "page:treeorder") || strings.Contains(all, "srv:") {
		t.Errorf("Baum: %v", vis)
	}

	// Zurücksetzen stellt die Vorgabe wieder her
	if w := treeOrderPost(h, url.Values{"reset": {"1"}}); w.Code != http.StatusSeeOther || memSetting(h, keyTreeOrder) != "" {
		t.Errorf("zurücksetzen: %d %q", w.Code, memSetting(h, keyTreeOrder))
	}
}

func TestTreeOrderPageRender(t *testing.T) {
	h := sfHandler(permTreeOrder, "system.backup")
	r := sfReq("/admin/gestaltung/baum")
	b := sfBase(h, r)
	b.CanBackup, b.NewFrame = true, false
	d := UITreeOrderData{BaseData: *b, Groups: treeOrderView(applyTreeOrder(settingsGroups, treeOrder{}), h.settingsCanFor(r, b), "de")}
	out := renderPage(t, loadTestTemplates(t), "ui_tree_order", d)
	for _, want := range []string{"Verwaltungsbaum ordnen", "Zurücksetzen", "Nach oben", "Nach unten", `value="nav:backup"`, `name="group"`, "pdh-tree-order.js"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	if strings.Contains(out, `value="srv:mail"`) {
		t.Error("unsichtbares Blatt auf der Seite")
	}
}
