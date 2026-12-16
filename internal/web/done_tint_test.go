package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// Farbton für Erledigtes: nur geprüfte Werte kommen in die Seite, „Standard“ schreibt nichts.
func TestDoneTintStyle(t *testing.T) {
	if got := doneTintCSS(""); got != "" {
		t.Errorf("Standard: %q", got)
	}
	if got := doneTintCSS("red;}</style><script>"); got != "" {
		t.Errorf("unbekannter Wert darf nichts schreiben: %q", got)
	}
	safe := regexp.MustCompile(`^<style id="pdh-done-tint">:root\{--done-tint:[a-z0-9\-(),.% ]+\}</style>$`)
	for _, c := range doneTints {
		if c.Key == "" {
			continue
		}
		if got := string(doneTintCSS(c.Key)); !safe.MatchString(got) {
			t.Errorf("%s: %q", c.Key, got)
		}
	}
}

func TestDoneTintSave(t *testing.T) {
	t.Cleanup(func() { setDoneTint("") })
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	const path = "/admin/gestaltung/erledigt"
	if rec := uiFramePost(t, h, h.DoneTintSaveWeb, path, "tone=mint", "", true); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", rec.Code)
	}
	h.hasPermHook = func(_ *http.Request, p string) bool { return p == permUIDefaults }
	if rec := uiFramePost(t, h, h.DoneTintSaveWeb, path, "tone=pink", "", true); rec.Code != http.StatusBadRequest {
		t.Errorf("unbekannter Ton: HTTP %d", rec.Code)
	}
	if rec := uiFramePost(t, h, h.DoneTintSaveWeb, path, "tone=mint", "", true); rec.Code != http.StatusSeeOther {
		t.Errorf("speichern: HTTP %d", rec.Code)
	}
	if v := h.getUpdateSetting(context.Background(), keyDoneTint, ""); v != "mint" || doneTintStyle() != doneTintCSS("mint") {
		t.Errorf("gespeichert %q, Seite %q", v, doneTintStyle())
	}
	if _, perm, _, _, ok := matchGate("POST", path); !ok || perm != permUIDefaults {
		t.Errorf("Gate-Regel fehlt: %v %q", ok, perm)
	}
}

// Die Klasse .is-done gilt in beiden Rahmen (pdh.css), der Ton steht in jedem Seitenkopf.
func TestDoneTintWired(t *testing.T) {
	if !strings.Contains(uiFile(t, "pdh.css"), ".is-done{background:var(--done-tint,") {
		t.Error("pdh.css ohne .is-done")
	}
	for _, f := range []string{"widgets/frame_shared.gohtml", "terminal.gohtml", "global_dashboard.gohtml"} {
		if !strings.Contains(readStatic(t, "../../web/templates/"+f), "{{doneTint}}") {
			t.Errorf("%s ohne {{doneTint}}", f)
		}
	}
}
