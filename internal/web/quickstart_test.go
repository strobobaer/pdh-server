package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Schnellstart je Bereich (0.82.83).

func TestQuickDefaultsKnown(t *testing.T) {
	for area, keys := range quickDefaults {
		if !quickAreaKnown(area) {
			t.Errorf("Vorgabe für unbekannten Bereich %q", area)
		}
		for _, k := range keys {
			if !quickKnown(k) {
				t.Errorf("Bereich %s: unbekannte Funktion %q", area, k)
			}
		}
		if len(keys) > maxQuickItems {
			t.Errorf("Bereich %s: mehr als %d Funktionen", area, maxQuickItems)
		}
	}
}

func TestSanitizeQuick(t *testing.T) {
	m := sanitizeQuick(map[string][]string{
		"start":      {"new:fault", "new:fault", "page:tickets", "page:gibts-nicht", "new:quatsch", " page:faults "},
		"unbekannt":  {"new:fault"},
		"vorgaenge":  {},
		"verwaltung": {"page:users", "page:roles", "page:core", "page:backup", "page:network", "page:printers", "page:kiosk", "page:icons", "page:categories"},
	})
	if got := strings.Join(m["start"], ","); got != "new:fault,page:tickets,page:faults" {
		t.Errorf("start: %s", got)
	}
	if _, ok := m["unbekannt"]; ok {
		t.Error("unbekannter Bereich bleibt")
	}
	if v, ok := m["vorgaenge"]; !ok || len(v) != 0 {
		t.Errorf("bewusst leer muss bleiben: %v %v", v, ok)
	}
	if len(m["verwaltung"]) != 9 {
		t.Errorf("bis %d werden gespeichert: %v", maxQuickStored, m["verwaltung"])
	}
	var many []string
	for _, d := range navDefs {
		many = append(many, "page:"+d.Key)
	}
	if got := sanitizeQuick(map[string][]string{"start": many})["start"]; len(got) != maxQuickStored {
		t.Errorf("höchstens %d gespeichert: %d", maxQuickStored, len(got))
	}
	if sanitizeQuick(nil) != nil {
		t.Error("leer muss nil sein")
	}
}

func TestQuickForPrecedence(t *testing.T) {
	own := map[string][]string{"start": {"page:tickets"}, "material": {}}
	firm := map[string][]string{"start": {"new:task"}, "planung": {"page:calendar"}}
	cases := []struct{ area, want, src string }{
		{"start", "page:tickets", "own"},
		{"material", "", "own"}, // bewusst leer
		{"planung", "page:calendar", "firm"},
		{"daten", strings.Join(quickDefaults["daten"], ","), "code"},
	}
	for _, c := range cases {
		k, src := quickFor(c.area, own, firm)
		if strings.Join(k, ",") != c.want || src != c.src {
			t.Errorf("%s: %v %s, erwartet %s %s", c.area, k, src, c.want, c.src)
		}
	}
}

// Die Gruppe zeigt nur, wofür das Recht da ist, und am Terminal kein „Anpassen“.
func TestQuickGroupRights(t *testing.T) {
	d := frameTestData(true)
	d.Page = "faults"
	d.navCan = func(p string) bool { return p != "tasks.edit" && p != "maintenance.edit" }
	d.Rail = buildAreas(&d.BaseData, uiAreaPrefs{})
	if d.Rail.Current != "vorgaenge" {
		t.Fatalf("Bereich der Seite: %q", d.Rail.Current)
	}
	g, ok := quickGroup(&d.BaseData)
	if !ok {
		t.Fatal("keine Gruppe")
	}
	var keys []string
	for _, it := range g.Items {
		keys = append(keys, it.Key)
	}
	if got := strings.Join(keys, ","); got != "q-new:fault,q-new:ticket,q-adjust" {
		t.Errorf("Knöpfe: %s", got)
	}
	d.IsSystemUser = true
	g, _ = quickGroup(&d.BaseData)
	for _, it := range g.Items {
		if it.Key == "q-adjust" {
			t.Error("Terminal zeigt Anpassen")
		}
	}
	// Menüband: Gruppe im Band Start, „Schnellstart anpassen“ unter Ansicht › Anpassen.
	d.IsSystemUser = false
	d.Ribbon = ribbonFor(&d.BaseData)
	out := renderFrameForTest(t, "server_config", d)
	for _, want := range []string{`Schnellstart`, `data-ribbon-action="create" data-ribbon-arg="fault"`, `href="/quickstart?bereich=vorgaenge"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Menüband ohne %q", want)
		}
	}
}

func quickPost(t *testing.T, h *Handler, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/quickstart", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withTestUser(req)
	rec := httptest.NewRecorder()
	h.QuickstartSaveWeb(rec, req)
	return rec
}

func TestQuickstartSave(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	// Reihenfolge über die Nummer, ohne Nummer hinten.
	rec := quickPost(t, h, url.Values{"bereich": {"material"}, "q": {"page:inventory", "new:fault", "page:storage"},
		"pos_page:inventory": {"2"}, "pos_new:fault": {"1"}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "gespeichert=1") {
		t.Fatalf("speichern: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if got := strings.Join(h.ownQuick(ctx, "u1")["material"], ","); got != "new:fault,page:inventory,page:storage" {
		t.Errorf("eigene Auswahl: %s", got)
	}
	// Favoriten und Reihenfolge der Bereiche bleiben dabei erhalten.
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"fav":"tickets"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("Favorit: %d", rec.Code)
	}
	if got := h.ownQuick(ctx, "u1")["material"]; len(got) != 3 {
		t.Errorf("Favorit hat Schnellstart gelöscht: %v", got)
	}
	// Alles abwählen, was angezeigt war: der Bereich ist bewusst leer.
	quickPost(t, h, url.Values{"bereich": {"material"}, "shown": {"page:inventory", "new:fault", "page:storage"}})
	if got, ok := h.ownQuick(ctx, "u1")["material"]; !ok || len(got) != 0 {
		t.Errorf("abgewählt: %v %v", got, ok)
	}
	// Unbekannte Funktion, zu viele, unbekannter Bereich.
	if rec := quickPost(t, h, url.Values{"bereich": {"material"}, "q": {"page:gibts-nicht"}}); !strings.Contains(rec.Header().Get("Location"), "fehler=") {
		t.Error("unbekannte Funktion angenommen")
	}
	many := url.Values{"bereich": {"material"}}
	for _, k := range []string{"page:users", "page:roles", "page:core", "page:backup", "page:network", "page:printers", "page:kiosk", "page:icons", "page:categories"} {
		many.Add("q", k)
	}
	if rec := quickPost(t, h, many); !strings.Contains(rec.Header().Get("Location"), "fehler=") {
		t.Error("mehr als acht angenommen")
	}
	if rec := quickPost(t, h, url.Values{"bereich": {"nirgends"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("unbekannter Bereich: %d", rec.Code)
	}
	// Firmenvorgabe nur mit system.ui_defaults.
	if rec := quickPost(t, h, url.Values{"bereich": {"daten"}, "fuer": {"firma"}, "q": {"page:sync"}}); rec.Code != http.StatusForbidden {
		t.Errorf("Firma ohne Recht: %d", rec.Code)
	}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permUIDefaults }
	if rec := quickPost(t, h, url.Values{"bereich": {"daten"}, "fuer": {"firma"}, "q": {"page:sync"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("Firma mit Recht: %d", rec.Code)
	}
	if k, src := quickFor("daten", h.ownQuick(ctx, "u1"), h.firmQuick(ctx)); src != "firm" || strings.Join(k, ",") != "page:sync" {
		t.Errorf("Firmenvorgabe gilt nicht: %v %s", k, src)
	}
	// Eigene zurücksetzen: Firma gilt wieder; Firma zurücksetzen: Vorgabe des PDH.
	quickPost(t, h, url.Values{"bereich": {"daten"}, "q": {"page:export"}})
	quickPost(t, h, url.Values{"bereich": {"daten"}, "zuruecksetzen": {"1"}})
	if _, src := quickFor("daten", h.ownQuick(ctx, "u1"), h.firmQuick(ctx)); src != "firm" {
		t.Errorf("nach eigenem Zurücksetzen: %s", src)
	}
	quickPost(t, h, url.Values{"bereich": {"daten"}, "fuer": {"firma"}, "zuruecksetzen": {"1"}})
	if _, src := quickFor("daten", h.ownQuick(ctx, "u1"), h.firmQuick(ctx)); src != "code" {
		t.Errorf("nach Zurücksetzen der Firma: %s", src)
	}
}

func TestKeepHiddenQuick(t *testing.T) {
	got := keepHiddenQuick([]string{"page:a", "page:hidden", "page:b"}, []string{"page:b"}, func(k string) bool { return k != "page:hidden" })
	if strings.Join(got, ",") != "page:b,page:hidden" {
		t.Errorf("ausgeblendete Funktion verloren: %v", got)
	}
}

func TestQuickstartPageRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := QuickstartData{BaseData: frameTestData(true).BaseData, Area: "material", AreaLabel: "Material", CanFirm: true, Source: "own", Max: maxQuickItems}
	d.navCan = func(string) bool { return true }
	d.Areas = []quickAreaTab{{Key: "start", Label: "Start"}, {Key: "material", Label: "Material", Selected: true}}
	d.Options = quickOptions(&d.BaseData, "material", []string{"page:storage", "new:fault"})
	if len(d.Options) < 3 || d.Options[0].Key != "page:storage" || d.Options[1].Key != "new:fault" {
		t.Fatalf("gewählte zuerst in ihrer Reihenfolge: %+v", d.Options[:2])
	}
	out := renderPage(t, tmpl, "quickstart", d)
	for _, want := range []string{`name="q" value="page:storage" checked`, `name="pos_page:storage" value="1"`, `class="on" aria-current="page">Material`,
		`href="/quickstart?bereich=material&amp;fuer=firma"`, `name="zuruecksetzen"`, "Seite dieses Bereichs"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
}

// Codex-Befunde 0.82.83: Speichern erhält Favoriten und Reihenfolge, das Terminal
// darf nichts Eigenes speichern, ausgeblendete Einträge überleben acht sichtbare,
// die Firmenvorgabe verliert keine Einträge, die die bearbeitende Person nicht sieht.
func TestQuickstartSaveKeeps(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"order":["material","start"]}`, true); rec.Code != http.StatusOK {
		t.Fatalf("Reihenfolge: %d", rec.Code)
	}
	jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"fav":"tickets"}`, true)
	quickPost(t, h, url.Values{"bereich": {"start"}, "q": {"page:faults"}})
	if p := h.ownAreaPrefs(ctx, "u1"); len(p.Order) != 2 || p.Order[0] != "material" || len(p.Favorites) != 1 || len(p.Quick["start"]) != 1 {
		t.Errorf("Favoriten/Reihenfolge verloren: %+v", p)
	}
	// Terminal des Systembenutzers.
	req := httptest.NewRequest("POST", "/quickstart", strings.NewReader("bereich=start&q=page%3Afaults"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "sys", Role: "terminal", IsSystemUser: true})) //nolint:staticcheck // Schlüssel wie getUser
	rec := httptest.NewRecorder()
	h.QuickstartSaveWeb(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("Terminal: %d", rec.Code)
	}
	// Acht sichtbare plus zwei ausgeblendete: die ausgeblendeten bleiben gespeichert.
	vis := []string{"page:users", "page:roles", "page:core", "page:backup", "page:network", "page:printers", "page:kiosk", "page:icons"}
	h.updateOwnQuick(ctx, "u1", func(m map[string][]string) { m["verwaltung"] = []string{"page:categories", "page:costcenters"} }) //nolint:errcheck
	form := url.Values{"bereich": {"verwaltung"}, "q": vis, "shown": vis}
	if rec := quickPost(t, h, form); !strings.Contains(rec.Header().Get("Location"), "gespeichert=1") {
		t.Fatalf("acht sichtbare: %s", rec.Header().Get("Location"))
	}
	if got := h.ownQuick(ctx, "u1")["verwaltung"]; len(got) != 10 || got[8] != "page:categories" {
		t.Errorf("ausgeblendete verloren: %v", got)
	}
	// Firmenvorgabe: ein Eintrag, den die Bearbeiterin nicht sieht, bleibt.
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permUIDefaults }
	quickPost(t, h, url.Values{"bereich": {"daten"}, "fuer": {"firma"}, "q": {"page:sync", "page:export"}, "shown": {"page:sync", "page:export"}})
	quickPost(t, h, url.Values{"bereich": {"daten"}, "fuer": {"firma"}, "q": {"page:import"}, "shown": {"page:import", "page:export"}})
	if got := strings.Join(h.firmQuick(ctx)["daten"], ","); got != "page:import,page:sync" {
		t.Errorf("Firmenvorgabe: %s", got)
	}
	// Nur unbekannt gewordene Einträge: gilt als nicht gesetzt (Vorgabe greift).
	if m := sanitizeQuick(map[string][]string{"start": {"page:weg"}}); m != nil {
		t.Errorf("unbekannt gewordene Auswahl bleibt als leer: %v", m)
	}
}

// Jede Neu-Art hat ein eigenes Symbol (Browserprüfung 0.82.83: bei engem Band fielen
// die Beschriftungen weg, vier gleiche „+“).
func TestQuickNewIconsDistinct(t *testing.T) {
	seen := map[string]string{}
	for _, a := range paletteActions {
		ic := quickNewIcons[a.Type]
		if ic == "" || ic == "ti-plus" {
			t.Errorf("Neu-Art %s ohne eigenes Symbol", a.Type)
		}
		if o, ok := seen[ic]; ok {
			t.Errorf("%s und %s haben dasselbe Symbol %s", o, a.Type, ic)
		}
		seen[ic] = a.Type
	}
}

// Widget „Schnellstart“ (0.82.86): Kacheln der geltenden Auswahl eines Bereichs, nur mit
// Recht; die Einstellung „Bereich“ wird geprüft.
func TestQuickstartWidget(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	can := func(p string) bool { return p != "tasks.edit" && p != "maintenance.edit" }
	data, err := loadQuickstartTiles(h, ctx, "u1", WidgetInstance{Type: "quickstart", Config: map[string]string{"area": "vorgaenge"}}, can)
	if err != nil {
		t.Fatal(err)
	}
	qt := data.(quickTiles)
	if qt.Area != "vorgaenge" || len(qt.Items) != 2 || qt.Items[0].Create != "fault" || qt.Items[0].URL != "/faults?create=fault" {
		t.Fatalf("Kacheln: %+v", qt)
	}
	// Eigene Auswahl gilt auch im Widget; ohne Bereich gilt Start.
	_ = h.updateOwnQuick(ctx, "u1", func(m map[string][]string) { m["start"] = []string{"page:tickets"} })
	data, _ = loadQuickstartTiles(h, ctx, "u1", WidgetInstance{Type: "quickstart"}, func(string) bool { return true })
	if qt = data.(quickTiles); qt.Area != "start" || len(qt.Items) != 1 || qt.Items[0].URL != "/tickets" || qt.Items[0].Create != "" {
		t.Errorf("eigene Auswahl Start: %+v", qt)
	}
	// Einstellung: nur bekannte Bereiche.
	out, err := sanitizeWidgets([]WidgetInstance{{ID: "a", Type: "quickstart", Config: map[string]string{"area": "material"}},
		{ID: "b", Type: "quickstart", Config: map[string]string{"area": "nirgends"}}})
	if err != nil || len(out) != 2 || out[0].Config["area"] != "material" || out[1].Config["area"] != "" {
		t.Errorf("Einstellung: %+v %v", out, err)
	}
	// Darstellung: Kacheln mit data-create und Anpassen-Kachel zum Bereich.
	d, _ := widgetDef("quickstart")
	html := renderWidgetBody(t, widgetBody{Def: d, Inst: WidgetInstance{ID: "x", Type: "quickstart"},
		Data: quickTiles{Area: "material", Items: []quickAction{{Name: "Störung melden", Icon: "ti-alert-triangle", URL: "/faults?create=fault", Color: "accent", Create: "fault"}}}})
	for _, want := range []string{`data-create="fault"`, `href="/quickstart?bereich=material"`, "Störung melden"} {
		if !strings.Contains(html, want) {
			t.Errorf("Widget ohne %q", want)
		}
	}
}

// Codex 0.82.86: eine Seite ohne Recht fehlt auch im Widget; mit Rahmen-Daten im Kontext
// gelten deren Merkmale (wie im Menü).
func TestQuickstartWidgetPageRights(t *testing.T) {
	ctx := context.Background()
	h := &Handler{}
	_ = h.updateOwnQuick(ctx, "u1", func(m map[string][]string) { m["material"] = []string{"page:inventory", "page:purchases"} })
	w := WidgetInstance{Type: "quickstart", Config: map[string]string{"area": "material"}}
	data, _ := loadQuickstartTiles(h, ctx, "u1", w, func(string) bool { return false })
	if qt := data.(quickTiles); len(qt.Items) != 0 {
		t.Errorf("ohne Rechte sichtbar: %+v", qt.Items)
	}
	// Minimal: Bestellvorgänge hängen am Merkmal CanProcurement – ohne Rahmen-Daten fehlen sie.
	data, _ = loadQuickstartTiles(h, ctx, "u1", w, func(string) bool { return true })
	if qt := data.(quickTiles); len(qt.Items) != 1 || qt.Items[0].URL != "/inventory" {
		t.Errorf("ohne Rahmen-Daten: %+v", qt.Items)
	}
	// Mit Rahmen-Daten (wie im Widget-Endpunkt) erscheinen sie wie im Menü.
	b := &BaseData{navCan: func(string) bool { return true }, CanProcurement: true}
	data, _ = loadQuickstartTiles(h, context.WithValue(ctx, quickBaseKey{}, b), "u1", w, func(string) bool { return true })
	if qt := data.(quickTiles); len(qt.Items) != 2 {
		t.Errorf("mit Rahmen-Daten: %+v", qt.Items)
	}
}

// Dropdown „Geöffnet“ (0.82.88): im Band Start (Gruppe Finden), mit Kennzeichen für
// pdh-frame.js; am Terminal des Systembenutzers nicht.
func TestRibbonOpenedDropdown(t *testing.T) {
	d := frameTestData(true)
	d.Page = "faults"
	d.navCan = func(string) bool { return true }
	d.Rail = buildAreas(&d.BaseData, uiAreaPrefs{})
	d.Ribbon = ribbonFor(&d.BaseData)
	out := renderFrameForTest(t, "server_config", d)
	if !strings.Contains(out, `class="ribbon-dd" data-opened>`) || !strings.Contains(out, "Noch nichts geöffnet") {
		t.Error("Dropdown Geöffnet fehlt")
	}
	d.IsSystemUser = true
	for _, tab := range ribbonFor(&d.BaseData) {
		for _, g := range tab.Groups {
			for _, it := range g.Items {
				if it.Key == "opened" {
					t.Error("Terminal zeigt Geöffnet")
				}
			}
		}
	}
}
