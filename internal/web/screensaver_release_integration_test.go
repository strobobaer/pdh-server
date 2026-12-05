//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestSaverSlideRelease(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	editor := e.user("srEdit", "viewer", false)
	e.grant(editor, "terminal.slides.edit", "", true)
	releaser := e.user("srRel", "viewer", false)
	e.grant(releaser, "terminal.slides.edit", "", true)
	e.grant(releaser, "screensaver.release", "", true)
	// Hat das Freigabe-Recht, aber nicht das Folienrecht der Seite
	onlyRelease := e.user("srOnly", "viewer", false)
	e.grant(onlyRelease, "screensaver.release", "", true)
	e.warm()
	id := e.saverSlide(slideKindText, false, "")
	post := func(uid, path string, form url.Values) int {
		u, _ := h.users.GetByID(e.ctx, uid)
		r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), u)
		w := httptest.NewRecorder()
		if strings.HasSuffix(path, "/schoner") {
			h.TerminalSlideSaverWeb(w, r)
		} else {
			h.TerminalSlideSaveWeb(w, r)
		}
		return w.Code
	}
	released := func() int {
		return mustInt(e, `SELECT count(*) FROM terminal_slides WHERE id = $1::uuid AND screensaver_release`, id)
	}
	if c := post(editor, "/terminal-slides/"+id+"/schoner", url.Values{"on": {"1"}}); c != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d, want 403", c)
	}
	if c := post(onlyRelease, "/terminal-slides/"+id+"/schoner", url.Values{"on": {"1"}}); c != http.StatusForbidden {
		t.Fatalf("nur Freigabe-Recht, ohne Folienrecht: %d, want 403", c)
	}
	if released() != 0 {
		t.Fatal("trotz 403 freigegeben")
	}
	if c := post(releaser, "/terminal-slides/"+id+"/schoner", url.Values{"on": {"1"}}); c >= 400 {
		t.Fatalf("mit Recht: %d", c)
	}
	if released() != 1 {
		t.Fatal("nicht freigegeben")
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid AND field_name = 'screensaver_release'`, id); n != 1 {
		t.Fatalf("Verlaufseinträge: %d, want 1", n)
	}
	t.Cleanup(func() {
		e.exec(`DELETE FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid`, id)
	})
	// Nur aktiv/inaktiv ändern ohne Freigabe-Recht lässt die Freigabe stehen
	post(editor, "/terminal-slides/"+id, url.Values{"kind": {slideKindText}, "title": {"Folie " + slideKindText}, "duration": {"10"}})
	if released() != 1 {
		t.Fatal("Freigabe ging bei reinem Ausschalten verloren")
	}
	// Mit dem Recht bleibt die Freigabe auch nach einer Inhaltsänderung
	post(releaser, "/terminal-slides/"+id, url.Values{"kind": {slideKindText}, "title": {"Mit Recht"}, "duration": {"10"}, "active": {"1"}})
	if released() != 1 {
		t.Fatal("Freigabe ging trotz Recht verloren")
	}
	// Speichern ohne Freigabe-Recht nimmt die Freigabe zurück
	post(editor, "/terminal-slides/"+id, url.Values{"kind": {slideKindText}, "title": {"Geändert"}, "duration": {"10"}, "active": {"1"}})
	if released() != 0 {
		t.Fatal("Freigabe blieb nach Änderung ohne Recht")
	}
	// Neue Folie startet unfreigegeben, auch wenn der Anlegende das Recht hat
	post(releaser, "/terminal-slides", url.Values{"kind": {slideKindText}, "title": {"Neu " + e.sfx}, "duration": {"10"}, "active": {"1"}, "screensaver_release": {"1"}})
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE title = $1`, "Neu "+e.sfx); n != 1 {
		t.Fatalf("neue Folie nicht angelegt: %d", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE title = $1 AND screensaver_release`, "Neu "+e.sfx); n != 0 {
		t.Fatal("neue Folie freigegeben angelegt")
	}
	e.exec(`DELETE FROM terminal_slides WHERE title = $1`, "Neu "+e.sfx)
}
