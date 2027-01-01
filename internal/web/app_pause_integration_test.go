//go:build integration

package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/maintenance"
)

// Rundgang in der PDH-App: Stationen und Übergabe in der Einzelansicht, Unterbrechen genau einmal, Rückfrage beim
// Abschluss, solange andere daran arbeiten, Scan einer Station.
func TestAppPauseRound(t *testing.T) {
	s := newAppMoreEnv(t)
	s.seed()
	if s.h.maint == nil {
		s.h.maint = maintenance.NewService(maintenance.NewRepository(s.pool))
	}
	r := s.router.(chi.Router)
	r.With(s.h.AppAuth).Get("/api/app/v1/work/{type}/{id}/pause", s.h.AppPauseInfoAPI)
	r.With(s.h.AppAuth, s.h.AppWrite).Post("/api/app/v1/work/{type}/{id}/finish", s.h.AppWorkFinishAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/scan", s.h.AppScanAPI)
	r.With(s.h.AppAuth, s.h.AppWrite).Post("/api/app/v1/work/{type}/{id}/pause", s.h.AppPauseAPI)
	r.With(s.h.AppAuth, s.h.AppWrite).Post("/api/app/v1/work/{type}/{id}/steps/{stepID}", s.h.AppWorkStepAPI)
	id := s.idOf("maintenance_tasks", "Wartung")
	st := s.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, s.title("Station"))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = s.pool.Exec(bg, `DELETE FROM maintenance_task_steps WHERE task_id = $1::uuid`, id)
		_, _ = s.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, st)
	})
	var steps []string
	for i, at := range []string{s.infra, st} {
		steps = append(steps, s.id(`INSERT INTO maintenance_task_steps (task_id, label, item_type, required, sort_order, station_infra_id, station_name, checklist_name)
			VALUES ($1::uuid, 'Leckage', 'checkbox', true, $2, $3::uuid, $4, 'Sicht') RETURNING id::text`, id, i+1, at, []string{"Eins", "Zwei"}[i]))
	}
	path := "work/maintenance/" + id
	s.lib("work/fault/"+s.idOf("faults", "Stoerung")+"/pause", 404)

	// Ansehen schreibt nichts und nennt die Stationen
	d := s.lib(path, 200)
	sts, _ := d["stations"].([]any)
	if len(sts) != 2 || sts[1].(map[string]any)["name"] != "Zwei" || sts[1].(map[string]any)["total"] != float64(1) || d["pause"] != nil {
		t.Fatalf("Stationen: %v, Unterbrechung %v", d["stations"], d["pause"])
	}
	if p := d["steps"].([]any)[0].(map[string]any); p["station_id"] != s.infra || p["checklist"] != "Sicht" || p["version"] == nil {
		t.Errorf("Punkt: %v", p)
	}
	if n := s.count(`SELECT COUNT(*) FROM maintenance_task_sessions WHERE task_id = $1::uuid`, id); n != 0 {
		t.Errorf("Ansehen hat %d Abschnitte angelegt", n)
	}
	// Scan der zweiten Station: nur unter rounds; an der Anlage des Auftrags selbst steht er schon in items
	scan := s.lib("scan?code="+st, 200)
	if rs, _ := scan["rounds"].([]any); len(rs) != 1 || rs[0].(map[string]any)["id"] != id || rs[0].(map[string]any)["station_no"] != float64(2) || rs[0].(map[string]any)["station_count"] != float64(2) {
		t.Errorf("Scan der Station: %v", scan)
	}
	if rs, _ := s.lib("scan?code="+s.infra, 200)["rounds"].([]any); len(rs) != 0 {
		t.Errorf("Auftrag steht schon in items: %v", rs)
	}

	s.do(path+"/steps/"+steps[0], map[string]any{"value": "", "done": true}, 200, "")
	if info := s.lib(path+"/pause", 200); info["station_id"] != s.infra || len(info["stations"].([]any)) != 2 {
		t.Errorf("Vorbelegung: %v", info)
	}
	s.do(path+"/pause", map[string]any{"note": "ohne Zeit"}, 422, "")
	s.do(path+"/pause", map[string]any{"minutes": 5, "note": strings.Repeat("x", 501)}, 422, "")
	once := s.once()
	for range 2 {
		s.do(path+"/pause", map[string]any{"minutes": 5, "note": "Kran gesperrt", "once": "fremde-kennung"}, 200, once)
	}
	if n := s.booked(s.uid); n != 1 {
		t.Errorf("%d Zeiten statt einer", n)
	}
	if n := s.count(`SELECT COUNT(*) FROM maintenance_task_sessions WHERE task_id = $1::uuid AND origin_via = 'app' AND end_kind = 'paused'`, id); n != 1 {
		t.Errorf("%d unterbrochene Abschnitte aus der App", n)
	}
	d = s.lib(path, 200)
	if p, _ := d["pause"].(map[string]any); p == nil || p["note"] != "Kran gesperrt" || p["station_no"] != float64(1) || len(d["sessions_open"].([]any)) != 0 {
		t.Errorf("Übergabe: %v %v", d["pause"], d["sessions_open"])
	}
	if rs, _ := s.lib("scan?code="+st, 200)["rounds"].([]any); len(rs) != 1 || rs[0].(map[string]any)["paused"] != true {
		t.Errorf("Scan ohne „unterbrochen“: %v", rs)
	}

	s.do(path+"/steps/"+steps[1], map[string]any{"value": "", "done": true}, 200, "")
	// Kurzweg: Die andere Person beginnt erst zwischen Vorprüfung und Abschluss – 409, und der Text steht nirgends
	bg := context.Background()
	tx, err := s.pool.Begin(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(bg) }()
	if err := maintenance.LockTask(bg, tx, id); err != nil {
		t.Fatal(err)
	}
	late := make(chan map[string]any, 1)
	go func() {
		late <- s.do(path+"/finish", map[string]any{"text": "Kurzweg geprüft", "no_parts": true}, 409, "")
	}()
	waitAdvisory(t, bg, s.pool)
	if _, err := tx.Exec(bg, `INSERT INTO maintenance_task_sessions (task_id, user_id, started_at, last_step_at) VALUES ($1::uuid, $2::uuid, now(), now())`, id, s.other); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(bg); err != nil {
		t.Fatal(err)
	}
	if m := <-late; m["others_open"] == nil {
		t.Errorf("Rückfrage unter der Sperre: %v", m)
	}
	if n := s.count(`SELECT COUNT(*) FROM maintenance_task_actions WHERE task_id = $1::uuid`, id); n != 0 {
		t.Errorf("%d Maßnahmen trotz Ablehnung", n)
	}
	s.exec(`DELETE FROM maintenance_task_sessions WHERE task_id = $1::uuid AND user_id = $2::uuid`, id, s.other)

	// eine andere Person arbeitet noch: erst nachfragen
	s.exec(`INSERT INTO maintenance_task_sessions (task_id, user_id, started_at, last_step_at) VALUES ($1::uuid, $2::uuid, now() - interval '5 minutes', now())`, id, s.other)
	if w, _ := s.lib(path, 200)["sessions_open"].([]any); len(w) != 1 {
		t.Errorf("wer arbeitet gerade: %v", w)
	}
	// der ältere Kurzweg fragt genauso nach und speichert vorher nichts
	if m := s.do(path+"/finish", map[string]any{"text": "Kurzweg geprüft", "no_parts": true}, 409, ""); m["code"] != "app_conflict" || len(m["others_open"].([]any)) != 1 {
		t.Errorf("Rückfrage beim Kurzweg: %v", m)
	}
	if n := s.count(`SELECT COUNT(*) FROM maintenance_task_actions WHERE task_id = $1::uuid`, id); n != 0 {
		t.Errorf("%d Maßnahmen trotz Rückfrage", n)
	}
	body := map[string]any{"finish": true, "no_parts": true, "minutes": 1, "start": time.Now().Add(-2 * time.Hour).Format("2006-01-02T15:04"), "comment": "Alles geprüft"}
	if m := s.do(path+"/complete", body, 409, ""); m["code"] != "app_conflict" || len(m["others_open"].([]any)) != 1 {
		t.Errorf("Rückfrage: %v", m)
	}
	body["close_others"] = true
	if m := s.do(path+"/complete", body, 200, ""); m["closed"] != true {
		t.Errorf("abgeschlossen: %v", m)
	}
	s.do(path+"/pause", map[string]any{"minutes": 5}, 409, "")
	if n := s.count(`SELECT COUNT(*) FROM maintenance_task_sessions WHERE task_id = $1::uuid AND ended_at IS NULL`, id); n != 0 {
		t.Errorf("%d Abschnitte offen", n)
	}
}
