package web

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

// Neuer Rahmen: genau ein Abschnitt; klassisch alles, die Karte „Verbinden“ nur auf Aufruf.
func TestMCPPageSections(t *testing.T) {
	d := MCPAccessData{Section: "zugaenge"}
	if !d.Show("alle") || !d.Show("schluessel") || d.Show("verbinden") || d.Show("detail") {
		t.Error("klassisch: alle Abschnitte außer Verbinden/Einzelansicht")
	}
	d.NewFrame = true
	if !d.Show("zugaenge") || d.Show("alle") || d.Show("schluessel") {
		t.Error("neuer Rahmen: nur der gewählte Abschnitt")
	}
}

func TestMCPPageRender(t *testing.T) {
	tmpl, err := loadTestTemplates(t).ParseFiles("../../web/templates/mcp_access.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	tok := mcpToken{ID: "11111111-1111-4111-8111-111111111111", Name: "Claude", UserName: "A B", Kind: mcpKindConnector, Scope: mcpScopeWrite,
		Created: time.Now(), Expires: time.Now().Add(time.Hour)}
	render := func(section string, newFrame, admin bool) string {
		d := MCPAccessData{Section: section, IsAdmin: admin, Tokens: []mcpToken{tok}, All: []mcpToken{tok},
			Conn: mcpConnView{On: true, HTTPS: true, Switch: true, CanConnect: true, URL: "https://pdh.example/mcp"}}
		d.NewFrame = newFrame
		if section == "detail" {
			d.Sel = &tok
		}
		var b bytes.Buffer
		if err := tmpl.ExecuteTemplate(&b, "content", d); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for section, want := range map[string]string{"verbinden": "/mcp-zugang/verbinden", "zugaenge": "/revoke", "schluessel": `name="days"`,
		"alle": `value="alle"`, "protokoll": `id="mcp-log"`, "detail": `value="detail"`} {
		if out := render(section, true, true); !strings.Contains(out, want) {
			t.Errorf("%s: %q fehlt", section, want)
		}
	}
	if out := render("zugaenge", true, true); strings.Contains(out, `name="days"`) || strings.Contains(out, "/mcp-zugang/verbinden") {
		t.Error("neuer Rahmen zeigt mehr als einen Abschnitt")
	}
	if out := render("zugaenge", false, false); !strings.Contains(out, `name="days"`) || strings.Contains(out, "/mcp-zugang/verbinden") || strings.Contains(out, `name="zurueck"`) {
		t.Error("klassisch nicht mehr wie bisher")
	}
}

func TestMCPTreeAndStat(t *testing.T) {
	d := &MCPAccessData{Section: "verbinden"}
	d.NewFrame = true
	v := buildMCPTree(d, "de")
	if len(v.Nodes) != 3 {
		t.Errorf("ohne Verwaltung: Einrichten, Meine Zugänge, Vorschläge – %d Knoten", len(v.Nodes))
	}
	d.IsAdmin = true
	if v := buildMCPTree(d, "de"); len(v.Nodes) != 4 {
		t.Errorf("mit Verwaltung: %d Knoten", len(v.Nodes))
	}
	if s := mcpStat("de", 3, 1, 0); s.Value != "3" || s.Alert {
		t.Errorf("%+v", s)
	}
	if s := mcpStat("de", 3, 1, 2); !s.Alert {
		t.Errorf("%+v", s)
	}
}

// Baum: die Wurzel heißt nicht wie der Zweig „Meine Zugänge“ (stand doppelt), und das Kennwortfeld im Löschantrag ist gestaltet.
func TestMCPTreeRootAndPasswordField(t *testing.T) {
	src, err := os.ReadFile("mcp_page.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), `l("Meine Zugänge"), "ti-plug-connected"`) {
		t.Error("Wurzel des Baums heißt wie der Zweig „Meine Zugänge“")
	}
	if !strings.Contains(readTemplate(t, "mcp_access.gohtml"), `<input type="password" class="form-input mcp-pw"`) {
		t.Error("Kennwortfeld im Löschantrag ohne Gestaltung")
	}
}
