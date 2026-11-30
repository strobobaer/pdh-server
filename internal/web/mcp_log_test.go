package web

import (
	"strings"
	"testing"
	"time"
)

// KI-Zugang (MCP, 0.82.94): Protokoll auf /mcp-zugang und Herkunft der Feldsätze in der
// Verwaltung. Ohne Datenbank – nur die Vorlagen.

func TestMCPAccessLogTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	ok, bad := true, false
	calls := []mcpCallRow{
		{Created: time.Date(2026, 11, 30, 9, 15, 0, 0, time.Local), UserID: "11111111-1111-4111-8111-111111111111", UserName: "Anna Beispiel",
			Tool: "io_mappings_create", OK: &ok, Ref: "connection:abc", TokenName: "Büro", Prefix: "pdhmcp_ABCD"},
		{Created: time.Date(2026, 11, 30, 9, 16, 0, 0, time.Local), Tool: "db_query", OK: &bad, Error: "Abfrage abgelehnt"},
		{Created: time.Date(2026, 11, 30, 9, 17, 0, 0, time.Local), UserID: "11111111-1111-4111-8111-111111111111", UserName: "Anna Beispiel", Tool: "sync_test_dry"},
	}
	// Ohne mcp.admin überall kein Protokoll – auch wenn Zeilen da wären.
	out := renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", Calls: calls})
	if strings.Contains(out, `id="mcp-log"`) || strings.Contains(out, "io_mappings_create") {
		t.Error("Protokoll ohne mcp.admin sichtbar")
	}
	out = renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", IsAdmin: true, Calls: calls})
	for _, want := range []string{`id="mcp-log"`, "30.11.2026 09:15:00", "io_mappings_create", "Anna Beispiel", "Büro (pdhmcp_ABCD…)", "connection:abc",
		"Abfrage abgelehnt", `mcp-log-st ok`, `mcp-log-st error`, `mcp-log-st running`, "gelöschte Person",
		`href="/mcp-zugang?werkzeug=db_query#mcp-log"`, `href="/mcp-zugang?person=11111111-1111-4111-8111-111111111111#mcp-log"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Protokoll ohne %q", want)
		}
	}
	if strings.Contains(out, "Filter aufheben") {
		t.Error("„Filter aufheben“ ohne Filter")
	}
	out = renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", IsAdmin: true, LogFilter: true})
	if !strings.Contains(out, "Filter aufheben") || !strings.Contains(out, "Noch keine Einträge.") {
		t.Error("leeres, gefiltertes Protokoll")
	}
	out = renderPage(t, tmpl, "mcp_access", MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", IsAdmin: true, CallsErr: true})
	if !strings.Contains(out, "Das Protokoll ist gerade nicht lesbar") || strings.Contains(out, "Noch keine Einträge.") {
		t.Error("Lesefehler des Protokolls")
	}
}

func TestMCPCallRowStatus(t *testing.T) {
	ok, bad := true, false
	if (mcpCallRow{}).Status() != "running" || (mcpCallRow{OK: &ok}).Status() != "ok" || (mcpCallRow{OK: &bad}).Status() != "error" {
		t.Error("Status")
	}
}

func TestFieldSetsAdminSourceLabel(t *testing.T) {
	tmpl := loadTestTemplates(t)
	data := FieldSetsAdminData{Modules: fieldModules, Module: fieldModules[0], TypeOrder: fieldTypeOrder, TypeLabels: fieldTypeLabels,
		Sets: []*FieldSetView{{ID: "fs1", Name: "SAP-Stammdaten", Active: true, SourceRef: "sync:1", SourceLabel: "SAP PM"},
			{ID: "fs2", Name: "Motoren", Active: true}}}
	out := renderPage(t, tmpl, "fieldsets_admin", data)
	if strings.Count(out, "Fremdsystem: ") != 1 || !strings.Contains(out, "Fremdsystem: SAP PM") {
		t.Errorf("Herkunft fehlt oder steht auch beim Feldsatz ohne Fremdsystem")
	}
}

func TestMCPLogRow(t *testing.T) {
	now := time.Now()
	bad := false
	r := mcpLogRow(mcpCallRow{Tool: "db_query", OK: &bad, Error: "Konvertierung des varchar-Werts 'Geheim' ist fehlgeschlagen", Created: now}, now)
	if strings.Contains(r.Error, "Geheim") {
		t.Errorf("Fehlertext einer Fremddatenbank darf keine Zellwerte zeigen: %q", r.Error)
	}
	r = mcpLogRow(mcpCallRow{Tool: "io_mappings_create", OK: &bad, Error: "rows fehlt oder ist leer", Created: now}, now)
	if r.Error != "rows fehlt oder ist leer" {
		t.Errorf("eigener Fehlertext verändert: %q", r.Error)
	}
	if mcpLogRow(mcpCallRow{Created: now.Add(-11 * time.Minute)}, now).Status() != "aborted" {
		t.Error("hängender Eintrag gilt nicht als abgebrochen")
	}
	if mcpLogRow(mcpCallRow{Created: now.Add(-time.Minute)}, now).Status() != "running" {
		t.Error("laufender Eintrag")
	}
}
