package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Liste „KI-Vorschläge“ (mcp_proposals.go): Recht, Menü in beiden Rahmen, Strg+K, Darstellung.

// mcpProposalPerms: eines davon öffnet die Liste.
var mcpProposalPerms = []string{permMCPUse, permMCPAdmin, "fieldsets.manage", permSyncEdit}

func TestMCPProposalsPageRights(t *testing.T) {
	for _, p := range []string{"", permSyncView, "infrastructure.edit", permMCPWrite} {
		h := &Handler{hasPermHook: mcpPermHook(p)}
		rec := httptest.NewRecorder()
		h.MCPProposalsPage(rec, withTestUser(httptest.NewRequest("GET", "/ki-vorschlaege", nil)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("Recht %q: %d", p, rec.Code)
		}
	}
	for _, p := range mcpProposalPerms {
		h := &Handler{hasPermHook: mcpPermHook(p)}
		if !h.canOpenMCPProposals(withTestUser(httptest.NewRequest("GET", "/ki-vorschlaege", nil))) {
			t.Errorf("Recht %q öffnet die Liste nicht", p)
		}
	}
}

// Eine Regel für Seite und Liste: eigene immer, fremde nur mit dem Recht ihrer Art.
func TestMCPProposalVisibleRule(t *testing.T) {
	req := withTestUser(httptest.NewRequest("GET", "/ki-vorschlaege", nil)) // Person u1
	for _, c := range []struct {
		name, perm, kind, owner string
		profile, want           bool
	}{
		{"eigener Feldsatz ohne Recht", permMCPUse, mcpProposalFieldset, "u1", false, true},
		{"eigene Liste, Profil gelöscht", permMCPUse, mcpProposalSyncMap, "u1", false, true},
		{"fremder Feldsatz ohne Recht", permMCPUse, mcpProposalFieldset, "u2", false, false},
		{"fremder Feldsatz mit Abgleich-Recht", permSyncEdit, mcpProposalFieldset, "u2", false, false},
		{"fremder Feldsatz mit Recht", "fieldsets.manage", mcpProposalFieldset, "u2", false, true},
		{"fremde Liste mit Feldsatz-Recht", "fieldsets.manage", mcpProposalSyncMap, "u2", true, false},
		{"fremde Liste mit Recht", permSyncEdit, mcpProposalSyncMap, "u2", true, true},
		{"fremde Liste, Profil gelöscht", permSyncEdit, mcpProposalSyncMap, "u2", false, false},
		{"ohne Ersteller", permMCPUse, mcpProposalFieldset, "", false, false},
		{"unbekannte Art mit Recht", "fieldsets.manage", "neu", "u2", true, false},
		{"unbekannte Art, eigener", permMCPUse, "neu", "u1", true, false},
	} {
		h := &Handler{hasPermHook: mcpPermHook(c.perm)}
		if got := h.mcpProposalVisible(req, c.kind, c.owner, c.profile, ""); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestMCPProposalsNavBothFrames(t *testing.T) {
	const link = `href="/ki-vorschlaege"`
	for _, newFrame := range []bool{true, false} {
		render := func(perms ...string) string {
			d := frameTestData(newFrame)
			d.Page = "categories" // Verwaltung, für alle sichtbar: das eigene Band ist nur auf anderen Seiten ein Verweis
			d.navCan = func(p string) bool { return mcpPermHook(perms...)(nil, p) }
			if newFrame {
				d.Rail = buildAreas(&d.BaseData, uiAreaPrefs{})
				d.Ribbon = ribbonFor(&d.BaseData)
				// Seit 0.82.126 hat die Verwaltung nur drei Reiter; der Eintrag bleibt Mitglied des Bereichs
				// (Bereichsleiste, Strg+K) – hier: steht er unter den Seiten des Bereichs?
				var in strings.Builder
				for _, it := range d.Rail.Tabs {
					in.WriteString(`href="` + it.Href + `" ` + it.Label + "\n")
				}
				return in.String()
			} else {
				d.Nav = buildNav(&d.BaseData, nil)
			}
			return renderFrameForTest(t, "server_config", d)
		}
		for _, p := range mcpProposalPerms {
			if out := render(p); !strings.Contains(out, link) || !strings.Contains(out, "KI-Vorschläge") {
				t.Errorf("neuer Rahmen %v, Recht %s: Menüeintrag fehlt", newFrame, p)
			}
		}
		if strings.Contains(render(permSyncView), link) {
			t.Errorf("neuer Rahmen %v: Menüeintrag ohne Recht", newFrame)
		}
	}
	// direkt beim Eintrag „KI-Zugang (MCP)“
	for i, d := range navDefs {
		if d.Key == "mcp" && (i+1 >= len(navDefs) || navDefs[i+1].Key != "mcp-proposals") {
			t.Error("Menü: KI-Vorschläge steht nicht direkt nach KI-Zugang")
		}
	}
	all := &BaseData{Page: "mcp-proposals", navCan: func(string) bool { return true }}
	v := buildAreas(all, uiAreaPrefs{})
	if v.Current != "verwaltung" || !strings.Contains(strings.Join(areaItems(v, "verwaltung"), ","), "mcp,mcp-proposals") {
		t.Errorf("Bereich %q: %v", v.Current, areaItems(v, "verwaltung"))
	}
	if !paletteHas(paletteItems(all, v, "KI-Vor", nil), "page", "KI-Vorschläge") {
		t.Error("Strg+K findet die Seite nicht")
	}
}

func TestMCPProposalsTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	now := time.Date(2026, 12, 5, 9, 30, 0, 0, time.Local)
	applied := now.Add(time.Hour)
	const id = "11111111-1111-4111-8111-111111111111"
	open := mcpProposalItem{ID: id, Kind: mcpProposalFieldset, Summary: "Feldsatz „SAP <PM>“", OwnerName: "Anna Beispiel",
		State: mcpProposalOpen, Created: now, Expires: now.AddDate(0, 0, 7)}
	out := renderPage(t, tmpl, "mcp_proposals", MCPProposalsData{BaseData: base, Items: []mcpProposalItem{open}, Tabs: mcpProposalTabs(false, 1, 4)})
	for _, want := range []string{`href="/ki-vorschlag/` + id + `"`, "Feldsatz „SAP &lt;PM&gt;“", "Anna Beispiel", "05.12.2026 09:30", "gültig bis", "12.12.2026",
		`href="/ki-vorschlaege?tab=erledigt"`, "<b>4</b>"} {
		if !strings.Contains(out, want) {
			t.Errorf("Offen: %q fehlt", want)
		}
	}
	done := []mcpProposalItem{{ID: id, Kind: mcpProposalSyncMap, Summary: "Abgleich „X“", State: mcpProposalApplied, Created: now, Expires: now, AppliedAt: &applied, AppliedByName: "Bernd Meister"},
		{ID: id, Kind: mcpProposalFieldset, Summary: "Feldsatz alt", State: mcpProposalExpired, Created: now, Expires: now}}
	out = renderPage(t, tmpl, "mcp_proposals", MCPProposalsData{BaseData: base, Done: true, Items: done, More: true, Tabs: mcpProposalTabs(true, 0, 201)})
	for _, want := range []string{"Zuordnungsliste", "übernommen", "Bernd Meister", "05.12.2026 10:30", "abgelaufen", "gelöschte Person", "neuesten 200"} {
		if !strings.Contains(out, want) {
			t.Errorf("Erledigt: %q fehlt", want)
		}
	}
	if out = renderPage(t, tmpl, "mcp_proposals", MCPProposalsData{BaseData: base, Items: []mcpProposalItem{{ID: id, Kind: "neu", Summary: "Neue Art"}}}); strings.Contains(out, "Feldsatz ·") {
		t.Error("unbekannte Art heißt Feldsatz")
	}
	const empty = "Keine offenen Vorschläge"
	if out = renderPage(t, tmpl, "mcp_proposals", MCPProposalsData{BaseData: base, Tabs: mcpProposalTabs(false, 0, 0)}); !strings.Contains(out, empty) {
		t.Error("leerer Zustand ohne Erklärung")
	}
	out = renderPage(t, tmpl, "mcp_proposals", MCPProposalsData{BaseData: base, ReadErr: true})
	if strings.Contains(out, empty) || !strings.Contains(out, "gerade nicht lesbar") {
		t.Error("Datenbankfehler sieht aus wie eine leere Liste")
	}
}

// Verweis mit Zahl oben auf /mcp-zugang; bei einem Fehler ohne Zahl.
func TestMCPAccessLinksProposals(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	d := MCPAccessData{BaseData: base, Endpoint: "https://pdh.example/mcp", Proposals: 3}
	out := renderPage(t, tmpl, "mcp_access", d)
	if !strings.Contains(out, `href="/ki-vorschlaege"`) || !strings.Contains(out, `<b data-ki-open>3</b>`) {
		t.Error("Verweis mit Zahl fehlt")
	}
	d.Proposals, d.ProposalsErr = 0, true
	if out = renderPage(t, tmpl, "mcp_access", d); !strings.Contains(out, `href="/ki-vorschlaege"`) || strings.Contains(out, "data-ki-open") {
		t.Error("bei einem Fehler: Verweis ja, Zahl nein")
	}
}
