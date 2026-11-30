package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/calc"
)

// Die Route hängt am Router und steht in den Regeln der Rechteprüfung –
// sonst endet jedes „Anlage ändern“ mit 404/405.
func TestMappingInfraEditRoute(t *testing.T) {
	const route = "/import/connections/{id}/mappings/{mappingId}/infrastructure"
	found := false
	walk := func(method, r string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if r == route && method == http.MethodPost {
			found = true
		}
		return nil
	}
	if err := chi.Walk((&Handler{}).Routes(), walk); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Errorf("Route POST %s fehlt", route)
	}
	if _, perm, _, _, ok := matchGate(http.MethodPost, "/import/connections/"+tMapConn+"/mappings/"+tMapID+"/infrastructure"); !ok || perm != "import.write" {
		t.Errorf("Rechte-Regel: ok=%v perm=%q", ok, perm)
	}
}

const (
	tMapConn = "11111111-1111-1111-1111-111111111111"
	tMapID   = "22222222-2222-2222-2222-222222222222"
	tMapInfA = "33333333-3333-3333-3333-333333333333"
)

// mappingInfraCall ruft ImportMappingInfraWeb mit Formular und Pfadwerten auf.
func mappingInfraCall(h *Handler, conn, mapping, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/import/connections/"+conn+"/mappings/"+mapping+"/infrastructure", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", conn)
	rc.URLParams.Add("mappingId", mapping)
	c := context.WithValue(r.Context(), chi.RouteCtxKey, rc)
	c = context.WithValue(c, "user", &users.User{ID: "u1", Role: "admin"})
	w := httptest.NewRecorder()
	h.ImportMappingInfraWeb(w, r.WithContext(c))
	return w
}

// Ohne import.write: nichts wird geändert (vor jedem Datenbankzugriff).
func TestMappingInfraEditNeedsRight(t *testing.T) {
	var asked []string
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { asked = append(asked, p); return false }}
	w := mappingInfraCall(h, tMapConn, tMapID, "infrastructure_id="+tMapInfA)
	if w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
	if len(asked) == 0 || asked[0] != "import.write" {
		t.Errorf("geprüftes Recht: %v", asked)
	}
}

func TestMappingInfraEditRejectsBadInput(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	if w := mappingInfraCall(h, "x", tMapID, "infrastructure_id="+tMapInfA); w.Code != http.StatusNotFound {
		t.Errorf("ungültige Verbindung: %d", w.Code)
	}
	if w := mappingInfraCall(h, tMapConn, tMapID, "infrastructure_id=abc"); w.Code != http.StatusBadRequest {
		t.Errorf("ungültige Anlage: %d", w.Code)
	}
	// Mit Rücksprung: Fehler als Meldung auf der Verbindungsseite
	w := mappingInfraCall(h, tMapConn, tMapID, "back=page&infrastructure_id=")
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "/import/connections/"+tMapConn+"?tab=mappings&err=") {
		t.Errorf("Rücksprung mit Fehler: %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestMappingInfraEditMaintenance(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	h.mlock.locked = true
	if w := mappingInfraCall(h, tMapConn, tMapID, "infrastructure_id="+tMapInfA); w.Code != http.StatusServiceUnavailable {
		t.Errorf("Wartung: %d", w.Code)
	}
}

// Verbindungsseite, Vorschau-Tabelle und Übersicht bieten „Anlage ändern“ mit
// dem Infra-Picker an – nur mit Schreibrecht.
func TestMappingInfraEditRendered(t *testing.T) {
	tmpl := loadTestTemplates(t)
	row := ImportMappingView{ID: tMapID, Name: "Temperatur", SourceRef: "halle/t", InfrastructureID: tMapInfA, InfrastructureName: "Werk › Presse 3"}
	d := ConnectionDetailData{
		Direction: "import", ID: tMapConn, Name: "Broker", Kind: "mqtt", KindLabel: "MQTT", Enabled: true,
		Tab: "mappings", CanWrite: true,
		Mappings: []connMappingRow{{ImportMappingView: row}},
		Tools:    connectionTools("import", "mqtt", "x", nil),
	}
	page := renderPage(t, tmpl, "connection_detail", d)
	for _, want := range []string{
		`id="mapping-infra-dlg"`, `data-infra-picker`, `data-target="mapping-infra-id"`,
		`data-mapping-infra-edit`, `data-conn-id="` + tMapConn + `"`, `data-infra-id="` + tMapInfA + `"`,
		`name="back" value="page"`, "Anlage ändern",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("Verbindungsseite enthält %q nicht", want)
		}
	}
	if strings.Count(page, `id="mapping-infra-dlg"`) != 1 {
		t.Error("Dialog genau einmal je Seite")
	}
	d.CanWrite = false
	if strings.Contains(renderPage(t, tmpl, "connection_detail", d), "data-mapping-infra-edit") {
		t.Error("ohne Schreibrecht kein „Anlage ändern“")
	}

	prev := renderPage(t, tmpl, "excel_preview", ExcelPreviewPageData{ConnectionID: tMapConn, Applicable: true, CanWrite: true,
		Columns: []ExcelColumn{{Index: 0, Label: "Temp"}}, Rows: [][]string{{"1"}}, Mappings: []ImportMappingView{row}})
	for _, want := range []string{`id="mapping-infra-dlg"`, `data-mapping-infra-edit`, `data-infra-id="` + tMapInfA + `"`, `function importMappingInfraOpen`, `name="back" value="preview"`} {
		if !strings.Contains(prev, want) {
			t.Errorf("Vorschau enthält %q nicht", want)
		}
	}

	ov := MappingsOverviewPageData{CanWrite: true, ImportMappings: []ImportMappingOverviewView{
		{ID: tMapID, ConnectionID: tMapConn, ConnectionName: "Broker", Name: "Temperatur", InfrastructureName: "Werk › Presse 3"},
		{ID: tMapInfA, ConnectionID: tMapConn, ConnectionName: "Berechnet", Name: "Summe", ConnectionKindLabel: connectionKindLabel("import", calc.Kind)},
	}}
	over := renderPage(t, tmpl, "import_mappings_overview", ov)
	for _, want := range []string{`id="mapping-infra-dlg"`, `data-mapping-infra-edit`, `name="back" value="overview"`, `data-can-infra="false"`} {
		if !strings.Contains(over, want) {
			t.Errorf("Übersicht enthält %q nicht", want)
		}
	}
	// berechnete Werte: kein Knopf (der Server lehnt dort ohnehin ab)
	if n := strings.Count(over, "data-mapping-infra-edit"); n != 1 {
		t.Errorf("Knöpfe „Anlage ändern“ in der Übersicht: %d, erwartet 1 (nicht für berechnete Werte)", n)
	}
	ov.CanWrite = false
	if strings.Contains(renderPage(t, tmpl, "import_mappings_overview", ov), "mapping-infra-dlg") {
		t.Error("Übersicht ohne Schreibrecht ohne Dialog")
	}
}
