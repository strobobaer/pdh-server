//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// srPost: ein Formular-POST an den Handler der Folienseite (Schalter oder Speichern) als Person uid.
func srPost(e *atEnv, h *Handler, uid, id, path string, form url.Values) (int, string) {
	e.t.Helper()
	u, _ := h.users.GetByID(e.ctx, uid)
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rctx := chi.NewRouteContext()
	if id != "" {
		rctx.URLParams.Add("id", id)
	}
	r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), u)
	w := httptest.NewRecorder()
	if strings.HasSuffix(path, "/schoner") {
		h.TerminalSlideSaverWeb(w, r)
	} else {
		h.TerminalSlideSaveWeb(w, r)
	}
	return w.Code, w.Body.String()
}

func srReleased(e *atEnv, id string) bool {
	e.t.Helper()
	return mustInt(e, `SELECT count(*) FROM terminal_slides WHERE id = $1::uuid AND screensaver_release`, id) == 1
}

// srVersion: der Änderungsstand der Folie, wie ihn die Liste mitschickt.
func srVersion(e *atEnv, h *Handler, id string) string {
	e.t.Helper()
	s, err := h.getTerminalSlide(e.ctx, id)
	e.must(err)
	return strconv.FormatInt(s.UpdatedAt.UnixMicro(), 10)
}

func TestSaverSlideRelease(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	editor := e.user("srEdit", "viewer", false)
	e.grant(editor, "forms.slides", "", true)
	releaser := e.user("srRel", "viewer", false)
	e.grant(releaser, "forms.slides", "", true)
	e.grant(releaser, "screensaver.release", "", true)
	// Hat das Freigabe-Recht, aber nicht das Folienrecht der Seite
	onlyRelease := e.user("srOnly", "viewer", false)
	e.grant(onlyRelease, "screensaver.release", "", true)
	// Hat das Freigabe-Recht nur in einer Abteilung: reicht nicht (Folien haben keine Abteilung)
	deptOnly := e.user("srDept", "viewer", false)
	e.grant(deptOnly, "forms.slides", "", true)
	e.grant(deptOnly, "screensaver.release", e.dept("SRDept"), true)
	e.warm()
	id := e.saverSlide(slideKindText, false, "")
	t.Cleanup(func() {
		e.exec(`DELETE FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid`, id)
	})
	sw := func(uid, sid string, form url.Values) (int, string) {
		return srPost(e, h, uid, sid, "/terminal-slides/"+sid+"/schoner", form)
	}
	save := func(uid string, form url.Values) {
		srPost(e, h, uid, id, "/terminal-slides/"+id, form)
	}
	on := func() url.Values { return url.Values{"on": {"1"}, "v": {srVersion(e, h, id)}} }

	if c, _ := sw(editor, id, on()); c != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d, want 403", c)
	}
	if c, _ := sw(onlyRelease, id, on()); c != http.StatusForbidden {
		t.Fatalf("nur Freigabe-Recht, ohne Folienrecht: %d, want 403", c)
	}
	if c, _ := sw(deptOnly, id, on()); c != http.StatusForbidden {
		t.Fatalf("Freigabe-Recht nur in einer Abteilung: %d, want 403", c)
	}
	if srReleased(e, id) {
		t.Fatal("trotz 403 freigegeben")
	}
	// ungültige Eingaben
	if c, _ := sw(releaser, id, url.Values{"on": {"x"}}); c != http.StatusBadRequest {
		t.Fatalf("on=x: %d, want 400", c)
	}
	if c, _ := sw(releaser, "01a18200-0000-7000-8000-0000000000aa", url.Values{"on": {"0"}}); c != http.StatusNotFound {
		t.Fatalf("unbekannte Folie: %d, want 404", c)
	}
	if c, _ := sw(releaser, "kein-uuid", url.Values{"on": {"0"}}); c != http.StatusNotFound {
		t.Fatalf("ungültige Kennung: %d, want 404", c)
	}
	// Freigeben mit gesehenem Stand
	if c, _ := sw(releaser, id, on()); c >= 400 {
		t.Fatalf("mit Recht: %d", c)
	}
	if !srReleased(e, id) {
		t.Fatal("nicht freigegeben")
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid AND field_name = 'screensaver_release' AND old_value = 'nicht freigegeben' AND new_value = 'freigegeben'`, id); n != 1 {
		t.Fatalf("Verlaufseinträge der Freigabe: %d, want 1", n)
	}
	// Zurücknehmen (on=0, ohne Stand) mit Verlauf
	if c, _ := sw(releaser, id, url.Values{"on": {"0"}}); c >= 400 {
		t.Fatalf("on=0: %d", c)
	}
	if srReleased(e, id) {
		t.Fatal("Rücknahme ohne Wirkung")
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid AND old_value = 'freigegeben' AND new_value = 'nicht freigegeben'`, id); n != 1 {
		t.Fatalf("Verlaufseinträge der Rücknahme: %d, want 1", n)
	}
	// Gesehener Stand veraltet → 409, nichts freigegeben
	stale := on()
	e.exec(`UPDATE terminal_slides SET title = 'Zwischendurch', updated_at = updated_at + interval '1 second' WHERE id = $1::uuid`, id)
	c, body := sw(releaser, id, stale)
	if c != http.StatusConflict || !strings.Contains(body, "inzwischen geändert") {
		t.Fatalf("veralteter Stand: %d %q, want 409", c, body)
	}
	if srReleased(e, id) {
		t.Fatal("trotz veraltetem Stand freigegeben")
	}
	if c, _ := sw(releaser, id, url.Values{"on": {"1"}}); c != http.StatusConflict {
		t.Fatalf("Freigeben ohne Stand: %d, want 409", c)
	}
	if c, _ := sw(releaser, id, on()); c >= 400 || !srReleased(e, id) {
		t.Fatalf("Freigeben mit frischem Stand: %d", c)
	}
	// Reines Ausschalten ohne Freigabe-Recht lässt die Freigabe stehen
	save(editor, url.Values{"kind": {slideKindText}, "title": {"Zwischendurch"}, "duration": {"10"}})
	if !srReleased(e, id) {
		t.Fatal("Freigabe ging bei reinem Ausschalten verloren")
	}
	// Mit dem Recht bleibt die Freigabe auch nach einer Inhaltsänderung
	save(releaser, url.Values{"kind": {slideKindText}, "title": {"Mit Recht"}, "duration": {"10"}, "active": {"1"}})
	if !srReleased(e, id) {
		t.Fatal("Freigabe ging trotz Recht verloren")
	}
	// Mit dem Recht nur in einer Abteilung nimmt eine Änderung die Freigabe zurück
	save(deptOnly, url.Values{"kind": {slideKindText}, "title": {"Abteilung"}, "duration": {"10"}, "active": {"1"}})
	if srReleased(e, id) {
		t.Fatal("Freigabe blieb nach Änderung mit dem Recht nur in einer Abteilung")
	}
	if c, _ := sw(releaser, id, on()); c >= 400 || !srReleased(e, id) {
		t.Fatalf("erneut freigeben: %d", c)
	}
	// Speichern ohne Freigabe-Recht nimmt die Freigabe zurück, mit Verlauf
	save(editor, url.Values{"kind": {slideKindText}, "title": {"Geändert"}, "duration": {"10"}, "active": {"1"}})
	if srReleased(e, id) {
		t.Fatal("Freigabe blieb nach Änderung ohne Recht")
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'terminal_slide' AND ref_id = $1::uuid AND message LIKE 'Freigabe zurückgenommen%'`, id); n < 1 {
		t.Fatalf("Verlaufseinträge der automatischen Rücknahme: %d, want >= 1", n)
	}
	// CanRelease der Seite und der Schalter: nur mit dem Recht überall
	for uid, want := range map[string]bool{releaser: true, editor: false, deptOnly: false} {
		u, _ := h.users.GetByID(e.ctx, uid)
		r := withUser(httptest.NewRequest("GET", "/terminal-slides", nil), u)
		if got := h.mayReleaseSaver(r); got != want {
			t.Fatalf("mayReleaseSaver(%s) = %v, want %v", uid, got, want)
		}
	}
	// Neue Folie startet unfreigegeben, auch wenn der Anlegende das Recht hat
	srPost(e, h, releaser, "", "/terminal-slides", url.Values{"kind": {slideKindText}, "title": {"Neu " + e.sfx}, "duration": {"10"}, "active": {"1"}, "screensaver_release": {"1"}})
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE title = $1`, "Neu "+e.sfx); n != 1 {
		t.Fatalf("neue Folie nicht angelegt: %d", n)
	}
	if n := mustInt(e, `SELECT count(*) FROM terminal_slides WHERE title = $1 AND screensaver_release`, "Neu "+e.sfx); n != 0 {
		t.Fatal("neue Folie freigegeben angelegt")
	}
	e.exec(`DELETE FROM terminal_slides WHERE title = $1`, "Neu "+e.sfx)
}

// Zwei verschiedene gültige Bilder (nur die Kennung am Anfang zählt für die Prüfung).
var (
	srPNG1 = append([]byte("\x89PNG\r\n\x1a\n"), []byte("eins")...)
	srPNG2 = append([]byte("\x89PNG\r\n\x1a\n"), []byte("zwei")...)
)

// TestSaverReleaseContentFields: je Feldgruppe des Inhalts nimmt eine Änderung ohne Recht die Freigabe zurück, eine
// Nicht-Änderung (gleicher Inhalt, nur „aktiv“, Verschieben) lässt sie stehen.
func TestSaverReleaseContentFields(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	dept := e.dept("SRField")
	infra := e.infra("SRFieldAnlage", dept, "")
	model := e.id(`INSERT INTO shift_models (name) VALUES ('SRModell' || $1::text) RETURNING id::text`, e.sfx)
	plan := e.id(`INSERT INTO shift_plans (name, model_id, start_date, end_date, status, created_by) VALUES ('SRPlan', $1::uuid, now()::date, now()::date + 3, 'published', $2::uuid) RETURNING id::text`, model, e.user("srPlanOwner", "user", false))
	t.Cleanup(func() {
		e.exec(`DELETE FROM terminal_slides WHERE shift_plan_id = $1::uuid`, plan)
		e.exec(`DELETE FROM shift_plans WHERE id = $1::uuid`, plan)
		e.exec(`DELETE FROM shift_models WHERE id = $1::uuid`, model)
	})
	type tc struct {
		name   string
		base   terminalSlide
		mut    func(s *terminalSlide)
		revoke bool
	}
	txt := terminalSlide{Kind: slideKindText, Title: "T", Body: "B", Active: true, DurationSeconds: 10}
	vorg := terminalSlide{Kind: slideKindVorgaenge, Title: "V", Active: true, DurationSeconds: 10, ShowFaults: true, ShowTickets: true}
	web := terminalSlide{Kind: slideKindWebsite, Title: "W", Active: true, DurationSeconds: 10, URL: "https://example.org/a", ReloadMinutes: 1}
	stat := terminalSlide{Kind: slideKindStatsFaults, Title: "S", Active: true, DurationSeconds: 10, StatsDays: 7}
	pl := terminalSlide{Kind: slideKindPlanShifts, Title: "P", Active: true, DurationSeconds: 10, PlanRange: planRangeToday}
	tk := terminalSlide{Kind: slideKindTasks, Title: "K", Active: true, DurationSeconds: 10, TaskRange: "week"}
	pj := terminalSlide{Kind: slideKindProjectsYear, Title: "J", Active: true, DurationSeconds: 10, YearMode: "current"}
	img := terminalSlide{Kind: slideKindImage, Title: "I", Active: true, DurationSeconds: 10, Image: srPNG1}
	cases := []tc{
		{"Titel", txt, func(s *terminalSlide) { s.Title = "T2" }, true},
		{"Text", txt, func(s *terminalSlide) { s.Body = "B2" }, true},
		{"Art", txt, func(s *terminalSlide) { s.Kind = slideKindVorgaenge }, true},
		{"Bild", img, func(s *terminalSlide) { s.Image = srPNG2 }, true},
		{"Anlagen", vorg, func(s *terminalSlide) { s.InfraIDs = []string{infra} }, true},
		{"Störungen", vorg, func(s *terminalSlide) { s.ShowFaults = false }, true},
		{"Tickets", vorg, func(s *terminalSlide) { s.ShowTickets = false }, true},
		{"Dauer", txt, func(s *terminalSlide) { s.DurationSeconds = 20 }, true},
		{"Statistik-Zeitraum", stat, func(s *terminalSlide) { s.StatsDays = 30 }, true},
		{"Adresse", web, func(s *terminalSlide) { s.URL = "https://example.org/b" }, true},
		{"Neuladen", web, func(s *terminalSlide) { s.ReloadMinutes = 5 }, true},
		{"Plan-Zeitraum", pl, func(s *terminalSlide) { s.PlanRange = planRangeDays; s.PlanDays = 5 }, true},
		{"Abteilungen", pl, func(s *terminalSlide) { s.DepartmentIDs = []string{dept} }, true},
		{"Schichtplan", pl, func(s *terminalSlide) { s.ShiftPlanID = plan }, true},
		{"Aufgaben-Zeitraum", tk, func(s *terminalSlide) { s.TaskRange = "4w" }, true},
		{"Aufgaben-Datum", tk, func(s *terminalSlide) { s.TaskRange = "date"; s.TaskUntil = "2099-01-01" }, true},
		{"Jahresmodus", pj, func(s *terminalSlide) { s.YearMode = "next" }, true},
		{"nur aktive Projekte", pj, func(s *terminalSlide) { s.OnlyActive = true }, true},
		{"Hintergrundfarbe", txt, func(s *terminalSlide) { s.TextBG = "#000000" }, true},
		{"Schriftfarbe", txt, func(s *terminalSlide) { s.TextFG = "#000000" }, true},
		{"Schriftart", txt, func(s *terminalSlide) { s.TextFont = "arial" }, true},
		{"gleicher Inhalt", txt, func(s *terminalSlide) {}, false},
		{"nur aktiv", txt, func(s *terminalSlide) { s.Active = false }, false},
	}
	for _, c := range cases {
		base := c.base
		e.must(h.saveTerminalSlide(e.ctx, &base))
		id := base.ID
		t.Cleanup(func() { e.exec(`DELETE FROM terminal_slides WHERE id = $1::uuid`, id) })
		e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, id)
		s, err := h.getTerminalSlide(e.ctx, id)
		e.must(err)
		s.SaverKeep = false
		c.mut(&s)
		e.must(h.saveTerminalSlide(e.ctx, &s))
		if got := srReleased(e, id); got == c.revoke {
			t.Errorf("%s: freigegeben=%v nach Änderung ohne Recht, want %v", c.name, got, !c.revoke)
		}
		if s.SaverRevoked != c.revoke {
			t.Errorf("%s: SaverRevoked=%v, want %v", c.name, s.SaverRevoked, c.revoke)
		}
		// Mit dem Recht bleibt sie immer
		e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, id)
		s2, _ := h.getTerminalSlide(e.ctx, id)
		s2.SaverKeep = true
		c.mut(&s2)
		e.must(h.saveTerminalSlide(e.ctx, &s2))
		if !srReleased(e, id) {
			t.Errorf("%s: mit Recht ging die Freigabe verloren", c.name)
		}
	}
	// Verschieben nimmt die Freigabe nicht zurück
	a := e.saverSlide(slideKindText, true, "")
	b := e.saverSlide(slideKindText, true, "")
	for _, d := range []int{-1, 1, -1, 1} {
		e.must(h.moveTerminalSlide(e.ctx, a, d))
		e.must(h.moveTerminalSlide(e.ctx, b, d))
	}
	if !srReleased(e, a) || !srReleased(e, b) {
		t.Fatal("Verschieben hat die Freigabe zurückgenommen")
	}
}

// TestSlideColumnsClassified: jede Spalte von terminal_slides ist entweder „Inhalt“ (im UPDATE von saveTerminalSlide
// verglichen) oder bewusst „kein Inhalt“. Eine neue Spalte lässt den Test scheitern – dann prüfen, ob sie in die
// Bedingung der Freigabe-Rücknahme gehört.
func TestSlideColumnsClassified(t *testing.T) {
	e := newATEnv(t)
	content := map[string]bool{"kind": true, "title": true, "body": true, "image": true, "infra_ids": true, "show_faults": true,
		"show_tickets": true, "duration_seconds": true, "stats_days": true, "url": true, "reload_minutes": true,
		"plan_range": true, "plan_days": true, "department_ids": true, "task_range": true, "task_until": true,
		"year_mode": true, "only_active": true, "shift_plan_id": true, "project_id": true, "text_bg": true, "text_fg": true, "text_font": true}
	noContent := map[string]bool{"id": true, "position": true, "active": true, "image_type": true, "screensaver_release": true, "updated_at": true, "document_id": true}
	rows, err := e.pool.Query(e.ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'terminal_slides'`)
	e.must(err)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var c string
		e.must(rows.Scan(&c))
		n++
		if !content[c] && !noContent[c] {
			t.Errorf("Spalte terminal_slides.%s ist nicht eingeordnet (Inhalt oder kein Inhalt) – Bedingung der Freigabe-Rücknahme in saveTerminalSlide prüfen", c)
		}
	}
	if n < len(content)+len(noContent)-2 {
		t.Fatalf("nur %d Spalten gefunden", n)
	}
}
