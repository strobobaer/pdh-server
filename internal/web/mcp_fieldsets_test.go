package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// Feldsätze über den KI-Zugang (mcp_fieldsets.go): Werkzeuge, Prüfung der Vorschläge,
// Rechte-Sperre und Seite /ki-vorschlag/{id}.

func TestMCPFieldsetToolsRegistered(t *testing.T) {
	for _, c := range []struct {
		name               string
		write, readOnly    bool
		needs, destructive bool
	}{
		{"fieldsets_list", false, true, false, false},
		{"fieldset_propose", true, false, false, false},
		{"fieldset_values_set", true, false, true, true},
	} {
		tl, ok := mcpLookup(c.name)
		if !ok {
			t.Fatalf("%s nicht angemeldet", c.name)
		}
		if tl.Write != c.write || tl.ReadOnly != c.readOnly || (tl.Needs != nil) != c.needs || tl.Destructive != c.destructive {
			t.Errorf("%s: write=%v readOnly=%v needs=%v destructive=%v", c.name, tl.Write, tl.ReadOnly, tl.Needs != nil, tl.Destructive)
		}
	}
	// Werte setzen nur mit infrastructure.edit sichtbar
	tl, _ := mcpLookup("fieldset_values_set")
	h := &Handler{hasPermHook: mcpPermHook("mcp.use", permMCPWrite)}
	r := withTestUser(httptest.NewRequest("POST", "/mcp", nil))
	if tl.Needs(h, r) {
		t.Error("fieldset_values_set ohne infrastructure.edit sichtbar")
	}
	h.hasPermHook = mcpPermHook("infrastructure.edit")
	if !tl.Needs(h, r) {
		t.Error("fieldset_values_set mit infrastructure.edit nicht sichtbar")
	}
}

func TestValidateFieldsetProposal(t *testing.T) {
	ok := func() fieldsetProposal {
		return fieldsetProposal{Module: "infrastructure", Name: "  SAP   PM ", Fields: []fieldsetProposalField{
			{Name: "Equipment-Nr."},
			{Name: "Leistung", Type: "NUMBER", Unit: "kW"},
			{Name: "Schutzart", Type: "select", Options: []string{"IP54", " IP65 ", "IP54", ""}},
			{Name: "Notiz", Type: "text", Options: []string{"weg"}},
		}}
	}
	p := ok()
	if err := validateFieldsetProposal(&p); err != nil {
		t.Fatal(err)
	}
	if p.Name != "SAP PM" || p.Fields[0].Type != "text" || p.Fields[1].Type != "number" {
		t.Errorf("nicht bereinigt: %+v", p)
	}
	if got := strings.Join(p.Fields[2].Options, "|"); got != "IP54|IP65" {
		t.Errorf("Auswahlwerte: %q", got)
	}
	if p.Fields[3].Options != nil {
		t.Error("Auswahlwerte an einem Textfeld behalten")
	}
	for name, mod := range map[string]func(*fieldsetProposal){
		"Modul":           func(p *fieldsetProposal) { p.Module = "gibtsnicht" },
		"Name":            func(p *fieldsetProposal) { p.Name = " " },
		"Name lang":       func(p *fieldsetProposal) { p.Name = strings.Repeat("x", 101) },
		"keine Felder":    func(p *fieldsetProposal) { p.Fields = nil },
		"doppelt":         func(p *fieldsetProposal) { p.Fields[1].Name = "equipment-nr." },
		"Typ":             func(p *fieldsetProposal) { p.Fields[0].Type = "spalte" },
		"select leer":     func(p *fieldsetProposal) { p.Fields[2].Options = []string{" "} },
		"auto ohne Typ":   func(p *fieldsetProposal) { p.Module, p.AutoMatch = "ticket", "plant" },
		"Feldname fehlt":  func(p *fieldsetProposal) { p.Fields[0].Name = "" },
		"zu viele Felder": func(p *fieldsetProposal) { p.Fields = make([]fieldsetProposalField, fsPropMaxFields+1) },
	} {
		p := ok()
		mod(&p)
		if err := validateFieldsetProposal(&p); err == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	p = ok()
	p.Module, p.AutoMatch = "ticket", "*"
	if err := validateFieldsetProposal(&p); err != nil {
		t.Errorf("* für Modul ohne Typ: %v", err)
	}
}

func TestFsSourceRefAndValueText(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	for ref, want := range map[string]bool{"sync_profile:" + id: true, "connection:" + id: true, "sync_profile:x": false, "profil:" + id: false, "connection:" + id + "x": false} {
		if got := fsSourceRefRe.MatchString(ref); got != want {
			t.Errorf("%s: %v", ref, got)
		}
	}
	for _, c := range []struct {
		in   any
		want string
		err  bool
	}{{nil, "", false}, {"a", "a", false}, {true, "1", false}, {false, "", false}, {12.5, "12.5", false}, {1e6, "1000000", false}, {[]any{1}, "", true}} {
		got, err := fsValueText(c.in)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%v: %q %v", c.in, got, err)
		}
	}
}

func TestMCPProposalGate(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	_, perm, _, _, hit := matchGate("POST", "/ki-vorschlag/"+id)
	if !hit || perm != "fieldsets.manage" {
		t.Errorf("Anlegen ohne Sperre: %v %q", hit, perm)
	}
	if _, perm, _, _, hit := matchGate("POST", "/ki-vorschlag/"+id+"/uebernehmen"); !hit || perm != permSyncEdit {
		t.Errorf("Zuordnungsliste übernehmen ohne Sperre: %v %q", hit, perm)
	}
	if _, _, _, _, hit := matchGate("POST", "/ki-vorschlag/"+id+"/verwerfen"); hit {
		t.Error("Verwerfen darf auch, wer den Vorschlag gemacht hat – nicht in gateRules")
	}
}

// K10: Wer die Adresse einer Taste direkt öffnet (neu laden, Verlauf, nach der Anmeldung), landet auf der Seite.
func TestMCPProposalActionGet(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	h := &Handler{}
	routes := map[string]http.Handler{}
	if err := chi.Walk(h.Routes(), func(method, route string, hd http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes[method+" "+route] = hd
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"uebernehmen", "verwerfen"} {
		hd := routes["GET /ki-vorschlag/{id}/"+what]
		if hd == nil {
			t.Errorf("GET …/%s fehlt", what)
			continue
		}
		rt := chi.NewRouter()
		rt.Get("/ki-vorschlag/{id}/"+what, hd.ServeHTTP)
		for path, want := range map[string]string{id: "/ki-vorschlag/" + id, "kaputt": "", "%2F%2Fboese.example": ""} {
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, httptest.NewRequest("GET", "/ki-vorschlag/"+path+"/"+what, nil))
			if got := w.Header().Get("Location"); got != want || (want == "") != (w.Code == http.StatusNotFound) {
				t.Errorf("GET %s/%s: HTTP %d nach %q, erwartet %q", path, what, w.Code, got, want)
			}
		}
	}
}

func TestMCPProposalPagesWithoutDB(t *testing.T) {
	h := &Handler{hasPermHook: mcpPermHook("fieldsets.manage")}
	for _, c := range []struct {
		fn   http.HandlerFunc
		meth string
	}{{h.MCPProposalPage, "GET"}, {h.MCPProposalApplyWeb, "POST"}, {h.MCPSyncMapApplyWeb, "POST"}, {h.MCPProposalDiscardWeb, "POST"}} {
		rec := httptest.NewRecorder()
		c.fn(rec, withTestUser(httptest.NewRequest(c.meth, "/ki-vorschlag/kaputt", nil)))
		// Öffnen: zurück zur Liste; die Tasten antworten weiter mit 404.
		want := http.StatusNotFound
		if c.meth == "GET" {
			want = http.StatusSeeOther
		}
		if rec.Code != want || (c.meth == "GET" && rec.Header().Get("Location") != "/ki-vorschlaege?msg=gone") {
			t.Errorf("%s ohne Vorschlag: %d %q", c.meth, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec := httptest.NewRecorder() // wer die Liste nicht öffnen darf: wie bisher
	(&Handler{hasPermHook: mcpPermHook()}).MCPProposalPage(rec, withTestUser(httptest.NewRequest("GET", "/ki-vorschlag/kaputt", nil)))
	if rec.Code != http.StatusNotFound {
		t.Errorf("ohne Recht auf die Liste: %d", rec.Code)
	}
}

func TestMCPProposalTemplate(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	now := time.Now()
	p := &mcpProposalRow{ID: "11111111-1111-4111-8111-111111111111", Kind: mcpProposalFieldset, OwnerName: "T U", Created: now, Expires: now.Add(time.Hour),
		Payload: fieldsetProposal{Module: "infrastructure", Name: "SAP PM", SourceLabel: "SAP PM", AutoMatch: "plant", Fields: []fieldsetProposalField{
			{Name: "Leistung", Type: "number", Unit: "kW"}, {Name: "Schutzart", Type: "select", Options: []string{"IP54", "IP65"}}}}}
	data := MCPProposalData{BaseData: base, P: p, ModuleLabel: "Infrastruktur", MatchLabel: "Typ", Name: "SAP PM", Pending: true, CanApply: true, CanDiscard: true,
		Fields: []mcpProposalFieldView{{p.Payload.Fields[0], "Zahl"}, {p.Payload.Fields[1], "Auswahlliste"}}}
	out := renderPage(t, tmpl, "mcp_proposal", data)
	for _, want := range []string{`action="/ki-vorschlag/` + p.ID + `"`, `action="/ki-vorschlag/` + p.ID + `/verwerfen"`, `value="SAP PM"`, "Leistung (kW)", "IP54, IP65", "„plant“"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	// ohne fieldsets.manage: kein Anlegen, Hinweis
	data.CanApply = false
	out = renderPage(t, tmpl, "mcp_proposal", data)
	if strings.Contains(out, `action="/ki-vorschlag/`+p.ID+`"`) || !strings.Contains(out, "Feldsätze verwalten darf") || !strings.Contains(out, "sieht den Vorschlag selbst unter „KI-Vorschläge“") {
		t.Error("ohne Recht: Anlegen sichtbar oder Hinweis fehlt")
	}
	// angelegt: weder Anlegen noch Verwerfen
	at := now
	p.AppliedAt, p.AppliedByName = &at, "A B"
	data.Pending, data.CanDiscard = false, false
	out = renderPage(t, tmpl, "mcp_proposal", data)
	if strings.Contains(out, "/verwerfen") || !strings.Contains(out, "A B") {
		t.Error("angelegter Vorschlag: Verwerfen sichtbar oder Name fehlt")
	}
}
