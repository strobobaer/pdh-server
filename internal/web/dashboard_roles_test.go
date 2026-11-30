package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Startseite je Rolle (0.82.85).

func roleDashPost(t *testing.T, h *Handler, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/admin/gestaltung/startseite-rolle", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = withTestUser(req)
	rec := httptest.NewRecorder()
	h.DashboardRoleDefaultWeb(rec, req)
	return rec
}

func TestDashboardRoleDefaults(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	_ = h.setUpdateSetting(ctx, "users.u1.role", "technician")
	code := layoutWidgets(defaultWidgets())
	// Vorschläge wirken nie von selbst (ein Update ändert keine Startseite).
	if got := h.userWidgets(ctx, "u1"); len(got) != len(code) {
		t.Fatalf("ohne Vorgabe der Rolle gilt die bisherige Vorgabe: %d", len(got))
	}
	// Vorgabe der Rolle gilt vor Firma und Code.
	_ = h.setUpdateSetting(ctx, roleWidgetsKey("technician"), `[{"id":"r1","type":"note","size":2}]`)
	if got := h.userWidgets(ctx, "u1"); len(got) != 1 || got[0].Type != "note" {
		t.Fatalf("Vorgabe der Rolle: %+v", got)
	}
	// Eine andere Rolle sieht sie nicht.
	_ = h.setUpdateSetting(ctx, "users.u2.role", "viewer")
	if got := h.userWidgets(ctx, "u2"); len(got) != len(code) {
		t.Errorf("fremde Rolle: %d", len(got))
	}
	// Setzen nur mit system.ui_defaults.
	if rec := roleDashPost(t, h, url.Values{"role": {"viewer"}, "action": {"set"}}); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permUIDefaults }
	// u1 übernimmt seine Startseite (die Vorgabe seiner Rolle) für „viewer“.
	rec := roleDashPost(t, h, url.Values{"role": {"viewer"}, "action": {"set"}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "rolle=gespeichert") {
		t.Fatalf("setzen: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if got := h.userWidgets(ctx, "u2"); len(got) != 1 || got[0].Type != "note" {
		t.Errorf("viewer bekommt die übernommene Startseite nicht: %+v", got)
	}
	if info := h.getUpdateSetting(ctx, roleWidgetsInfoKey("viewer"), ""); !strings.Contains(info, "von Anna Beispiel") {
		t.Errorf("Vermerk wer/wann fehlt: %q", info)
	}
	// Zurücksetzen: wieder Firma bzw. Code.
	roleDashPost(t, h, url.Values{"role": {"viewer"}, "action": {"reset"}})
	if got := h.userWidgets(ctx, "u2"); len(got) != len(code) {
		t.Errorf("nach Zurücksetzen: %d", len(got))
	}
	// Vorschlag des PDH übernehmen: danach gilt er als Vorgabe der Rolle.
	if rec := roleDashPost(t, h, url.Values{"role": {"viewer"}, "action": {"proposal"}}); !strings.Contains(rec.Header().Get("Location"), "rolle=gespeichert") {
		t.Fatalf("Vorschlag übernehmen: %s", rec.Header().Get("Location"))
	}
	if got := h.userWidgets(ctx, "u2"); len(got) != len(roleProposals["viewer"]) || got[0].Type != roleProposals["viewer"][0] {
		t.Errorf("Vorschlag nicht übernommen: %+v", got)
	}
	if info := h.getUpdateSetting(ctx, roleWidgetsInfoKey("viewer"), ""); !strings.Contains(info, "Vorschlag des PDH") {
		t.Errorf("Vermerk: %q", info)
	}
	if rec := roleDashPost(t, h, url.Values{"role": {"terminal"}, "action": {"proposal"}}); strings.Contains(rec.Header().Get("Location"), "rolle=gespeichert") {
		t.Error("Rolle ohne Vorschlag angenommen")
	}
	// Ungültige Rolle und Aktion.
	for _, f := range []url.Values{{"role": {"bad role!"}, "action": {"set"}}, {"role": {"viewer"}, "action": {"weg"}}} {
		if rec := roleDashPost(t, h, f); strings.Contains(rec.Header().Get("Location"), "rolle=gespeichert") {
			t.Errorf("angenommen: %v", f)
		}
	}
	if _, perm, _, _, ok := matchGate("POST", "/admin/gestaltung/startseite-rolle"); !ok || perm != permUIDefaults {
		t.Errorf("Gate-Regel fehlt: %v %q", ok, perm)
	}
}

func TestDecodeRoleWidgets(t *testing.T) {
	if decodeRoleWidgets("") != nil || decodeRoleWidgets("kaputt") != nil {
		t.Error("leer/ungültig muss nil sein")
	}
	if w := decodeRoleWidgets("[]"); w == nil || len(w) != 0 {
		t.Error("leere Liste ist eine (leere) Vorgabe")
	}
}

func TestRoleDashCardRenders(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := UICatalogData{BaseData: frameTestData(false).BaseData, RoleDashMsg: "gespeichert",
		RoleDash: []roleDashRow{{Key: "technician", Label: "Instandhalter", Set: true, Count: 5, Info: "30.11.2026 08:00 von Anna Beispiel"}, {Key: "viewer", Label: "Betrachter", Proposal: true}}}
	out := renderPage(t, tmpl, "ui_catalog", d)
	for _, want := range []string{`id="startseite-rollen"`, `name="role" value="technician"`, "Vorgabe mit 5 Kacheln · 30.11.2026 08:00 von Anna Beispiel",
		`name="action" value="reset"`, "keine eigene Vorgabe – es gilt die der Firma", "Gespeichert.", `name="action" value="proposal"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	// Band Dashboard: Knopf zur Karte nur mit Recht.
	b := frameTestData(true)
	b.Page = "dashboard"
	b.navCan = func(p string) bool { return p == permUIDefaults }
	found := false
	for _, g := range pageActions(&b.BaseData).Band {
		for _, it := range g.Items {
			if it.Key == "dash-role" && it.Href == "/admin/gestaltung#startseite-rollen" {
				found = true
			}
		}
	}
	if !found {
		t.Error("Knopf „Als Vorgabe für eine Rolle“ fehlt")
	}
	b.navCan = func(string) bool { return false }
	for _, g := range pageActions(&b.BaseData).Band {
		for _, it := range g.Items {
			if it.Key == "dash-role" {
				t.Error("Knopf ohne Recht sichtbar")
			}
		}
	}
}

// Jeder Vorschlag nennt nur vorhandene Widget-Arten, höchstens einmal je Art.
func TestRoleProposalsKnown(t *testing.T) {
	for role, types := range roleProposals {
		seen := map[string]bool{}
		for _, ty := range types {
			if _, ok := widgetDef(ty); !ok {
				t.Errorf("%s: unbekanntes Widget %q", role, ty)
			}
			if seen[ty] {
				t.Errorf("%s: %q doppelt", role, ty)
			}
			seen[ty] = true
		}
		if len(roleProposal(role)) != len(types) {
			t.Errorf("%s: Vorschlag unvollständig", role)
		}
	}
}
