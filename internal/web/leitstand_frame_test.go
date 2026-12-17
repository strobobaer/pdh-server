package web

import (
	"bytes"
	"html/template"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Leitstand im Rahmen (Entwurf 11.4): Band mit Bearbeiten, Als Standard, Vollbild; ohne
// Anmeldung nur der Leitstand und links unten „Anmelden“; eingebettet ohne eigenen Kopf.

func TestLeitstandBandActions(t *testing.T) {
	b := &BaseData{Page: "leitstand", LeitstandID: "lid-1", CanManageLeitstand: true, Leit: leitBand{Raster: true, Firm: true}}
	a := pageActions(b)
	if !hasAction(a.Band, "leit-standard") || !hasHref(a.Band, "/global/?vollbild=1") || !hasHref(a.Band, "/leitstaende/lid-1") ||
		!hasHref(a.Band, "/leitstand?bearbeiten=1") {
		t.Errorf("Leitstand-Band unvollständig: %+v", a.Band)
	}
	// Recht nur in einer Abteilung: bearbeiten ja, Standard für alle nein
	b.Leit.Firm = false
	if a := pageActions(b); hasAction(a.Band, "leit-standard") || !hasHref(a.Band, "/leitstand?bearbeiten=1") {
		t.Errorf("Recht in einer Abteilung: %+v", a.Band)
	}
	// Recht irgendwo, aber nicht in der Abteilung dieses Leitstands: keine Zuordnung (W1)
	b.CanManageLeitstand, b.Leit = true, leitBand{}
	if a := pageActions(b); hasHref(a.Band, "/leitstaende/lid-1") || hasHref(a.Band, "/leitstand?bearbeiten=1") {
		t.Errorf("Zuordnung ohne Recht in der Abteilung: %+v", a.Band)
	}
	b.CanManageLeitstand, b.Leit = false, leitBand{}
	if a := pageActions(b); hasAction(a.Band, "leit-standard") || hasHref(a.Band, "/leitstaende/lid-1") ||
		hasHref(a.Band, "/leitstand?bearbeiten=1") || !hasHref(a.Band, "/global/?vollbild=1") {
		t.Errorf("ohne Recht: %+v", a.Band)
	}
	// Raster-Editor: Widget hinzufügen, Zurücksetzen, Speichern/Abbrechen, kein „Standard für alle“
	b = &BaseData{Page: "leitstand", LeitstandID: "lid-1", Leit: leitBand{Raster: true, Editing: true, Firm: true}}
	a = pageActions(b)
	if !hasAction(a.Band, "addw") || !hasAction(a.Band, "dash-reset") || hasAction(a.Band, "leit-standard") || a.Std == nil {
		t.Errorf("Raster-Editor: %+v", a)
	}
}

func renderGlobal(t *testing.T, d GlobalDashboardPageData) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "global_dashboard.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "global_dashboard.gohtml", d); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestGlobalEmbeddedHidesHeader(t *testing.T) {
	out := renderGlobal(t, GlobalDashboardPageData{LoggedIn: true, Embedded: true})
	if !strings.Contains(out, "html.gd-embedded header{display:none}") || strings.Contains(out, "gd-login-corner") {
		t.Error("eingebettet mit eigenem Kopf oder Anmelde-Ecke")
	}
	if !strings.Contains(renderGlobal(t, GlobalDashboardPageData{LoggedIn: true}), "<header>") {
		t.Error("allein ohne Kopf")
	}
}

func TestGlobalLoginCorner(t *testing.T) {
	if !strings.Contains(renderGlobal(t, GlobalDashboardPageData{LoginCorner: true}), `class="gd-login-corner"`) {
		t.Error("ohne Anmeldung fehlt „Anmelden“ links unten")
	}
	if strings.Contains(renderGlobal(t, GlobalDashboardPageData{}), "gd-login-corner") {
		t.Error("Anmelde-Ecke ohne Vorgabe „neu“")
	}
}

// Gast am Wandbildschirm (vollbild=1, ohne Anmeldung): derselbe Rasterstil wie angemeldet – das
// Raster mit zwölf Spalten und die Lage je Baustein aus dem gespeicherten Leitstand.
func TestGlobalGuestWallUsesRaster(t *testing.T) {
	st := boardBlockStyles([]BoardBlock{{Type: "create", Col: 1, Row: 1, Span: 12, Height: 1}, {Type: "vorgaenge", Col: 1, Row: 2, Span: 8, Height: 4}, {Type: "zeitstrahl", Col: 9, Row: 2, Span: 4, Height: 3}})
	out := renderGlobal(t, GlobalDashboardPageData{Core: map[string]template.CSS{"create": st[0], "vorgaenge": st[1], "zeitstrahl": st[2]}})
	for _, want := range []string{"#ls-grid{display:grid;grid-template-columns:repeat(12,minmax(0,1fr))", "grid-column:1 / span 8;grid-row:2 / span 4", "grid-column:9 / span 4;grid-row:2 / span 3", `id="ls-grid"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Gast-Leitstand ohne %q", want)
		}
	}
	if strings.Contains(out, "gd-login-corner") {
		t.Error("am Wandbildschirm keine Anmelde-Ecke")
	}
}

// Die Seite des Raster-Editors rendert im neuen Rahmen: Editor der Startseite, Kacheln mit dem
// Abruf des Leitstands, eigene Rückfrage beim Zurücksetzen, keine Farbauswahl.
func TestLeitstandRasterPageRenders(t *testing.T) {
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "leitstand_raster.gohtml")); err != nil {
		t.Fatal(err)
	}
	board := &leitstand{ID: "01a2a2a2-0000-7000-8000-000000000001", Name: "Halle 2", Blocks: sanitizeBoardBlocks(defaultBoardBlocks())}
	d := LeitstandRasterData{BaseData: BaseData{Page: "leitstand", Title: "Halle 2", NewFrame: true, Lang: "de", Leit: leitBand{Raster: true, Editing: true}},
		Board: board, WidgetBase: "/leitstaende/" + board.ID + "/raster"}
	d.Widgets, d.WidgetCatalog = leitRasterViews("de", board)
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, frameTemplateName(d), d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`class="ls-raster"`, `data-edit-after="/leitstand"`, "/leitstaende/" + board.ID + "/raster", `data-type="vorgaenge"`, "gilt sofort für alle Bildschirme dieses Leitstands", ":has(+ .dw-bgpick)"} {
		if !strings.Contains(out, want) {
			t.Errorf("Editor ohne %q", want)
		}
	}
	if strings.Contains(out, "nth-of-type(2)") {
		t.Error("Farbauswahl noch über die Position ausgeblendet")
	}
}

// „Als Standard für alle setzen“ nur mit leitstand.manage.
func TestLeitstandDefaultNeedsRight(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	r := chi.NewRouter()
	r.Post("/leitstaende/{id}/default", h.LeitstandDefaultWeb)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/leitstaende/01a2a2a2-0000-7000-8000-000000000001/default", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
}

// … und nie in der Kurzsitzung per Karte am Leitstand – auch mit dem Recht überall.
func TestLeitstandDefaultNotInBoardVisit(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim", hasPermHook: func(*http.Request, string) bool { return true }}
	plain := httptest.NewRequest(http.MethodPost, "/leitstaende/x/default", nil)
	if !h.canSetLeitstandDefault(plain) {
		t.Fatal("mit Recht überall nicht erlaubt")
	}
	visit := httptest.NewRequest(http.MethodPost, "/leitstaende/01a2a2a2-0000-7000-8000-000000000001/default", nil)
	visit.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	if h.canSetLeitstandDefault(visit) {
		t.Error("Kurzsitzung darf den Standard setzen")
	}
	r := chi.NewRouter()
	r.Post("/leitstaende/{id}/default", h.LeitstandDefaultWeb)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, visit)
	if rec.Code != http.StatusForbidden {
		t.Errorf("Kurzsitzung: %d", rec.Code)
	}
}

// Die Schreibwege der Leitstand-Verwaltung stehen im Gate (Recht irgendwo; die Abteilung prüft der Handler).
func TestLeitstandGateRules(t *testing.T) {
	id := "01a2a2a2-0000-7000-8000-000000000001"
	for _, p := range []string{"/leitstaende/new", "/leitstaende/" + id, "/leitstaende/" + id + "/delete",
		"/leitstaende/" + id + "/raster/widgets", "/leitstaende/" + id + "/default"} {
		if _, perm, _, _, ok := matchGate(http.MethodPost, p); !ok || perm != permLeitstand {
			t.Errorf("%s: Regel %v, Recht %q", p, ok, perm)
		}
	}
	if _, _, _, _, ok := matchGate(http.MethodPost, "/leitstaende/new/delete"); ok {
		t.Error("/leitstaende/new/delete passt auf eine Regel")
	}
}

func TestLeitstandCornerRule(t *testing.T) {
	for _, c := range []struct {
		logged, newFrame, full, embed, want bool
	}{{false, true, false, false, true}, {true, true, false, false, false}, {false, false, false, false, false},
		{false, true, true, false, false}, {false, true, false, true, false}} {
		if got := leitstandLoginCorner(c.logged, c.newFrame, c.full, c.embed); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
