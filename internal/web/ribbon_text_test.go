package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Die Wahl „Symbole mit Text“ muss gelesen werden und andere Wahlen überstehen.
func TestRibbonTextSave(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	post := func(v string) {
		req := httptest.NewRequest("POST", "/account/ribbon-text", strings.NewReader(url.Values{"text": {v}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.RibbonTextSaveWeb(rec, withTestUser(req))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("speichern %q: HTTP %d %s", v, rec.Code, rec.Body.String())
		}
	}
	uid := getUser(withTestUser(httptest.NewRequest("GET", "/", nil))).ID
	post("1")
	if !h.ownAreaPrefs(ctx, uid).RibbonText {
		t.Fatal("„mit Text“ nicht gelesen")
	}
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"fav":"tickets"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("Favorit: HTTP %d", rec.Code)
	}
	if !h.ownAreaPrefs(ctx, uid).RibbonText {
		t.Error("Favorit speichern verliert „mit Text“")
	}
	post("0")
	if h.ownAreaPrefs(ctx, uid).RibbonText {
		t.Error("„nur Symbole“ nicht gespeichert")
	}
}