//go:build integration

package maintenance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// numberList: Checkliste mit einem Messwert-Punkt (Einheit unit).
func (e *syncEnv) numberList(name, unit string) (tpl, item string) {
	e.t.Helper()
	t, err := e.repo.CreateTemplate(e.ctx, name+" "+e.sfx, "", e.user)
	e.must(err)
	e.tpls = append(e.tpls, t.ID)
	item, err = e.repo.AddTemplateItem(e.ctx, t.ID, &ChecklistItemInput{Label: "Druck", ItemType: "number", Unit: unit})
	e.must(err)
	return t.ID, item
}

// person: weitere Person mit Namen (räumt sich nach den Aufträgen des Tests auf).
func (e *syncEnv) person(first, last string) string {
	e.t.Helper()
	var id string
	e.must(e.pool.QueryRow(e.ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text||'@x', 'x', $2, $3, '', '') RETURNING id::text`, strings.ToLower(first)+e.sfx, first, last).Scan(&id))
	e.t.Cleanup(func() {
		c := context.Background()
		_, _ = e.pool.Exec(c, `DELETE FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, id)
	})
	return id
}

// stepState: gespeicherter Stand eines Punkts.
type stepState struct {
	Value     string
	Done      bool
	Version   int
	UpdatedBy string
	CheckedBy string
}

func (e *syncEnv) stepState(id string) stepState {
	e.t.Helper()
	var s stepState
	e.must(e.pool.QueryRow(e.ctx, `SELECT value, done, version, COALESCE(updated_by::text,''), COALESCE(checked_by::text,'')
		FROM maintenance_task_steps WHERE id = $1::uuid`, id).Scan(&s.Value, &s.Done, &s.Version, &s.UpdatedBy, &s.CheckedBy))
	return s
}

func intp(v int) *int { return &v }

// Version je Punkt: wer auf einem alten Stand einen anderen Wert speichert, bekommt den jetzigen Stand
// samt Name und Zeit zurück; nichts wird still überschrieben.
func TestSaveStepVersionConflict(t *testing.T) {
	e := newSyncEnv(t)
	eva := e.person("Eva", "Muster")
	tpl, item := e.numberList("Druckprüfung", "bar")
	_, task := e.plan("Version", false, []PlanChecklistInput{{TemplateID: tpl}})
	view, err := e.svc.Steps(e.ctx, task)
	e.must(err)
	if len(view) != 1 || !isStepRef(view[0].ID) || view[0].Version != 0 || view[0].TemplateItemID != item {
		t.Fatalf("Vorschau: %s", dumpSteps(view))
	}
	ref := view[0].ID

	// 1. Version 0 → Version 1 (über die Vorschau-Kennung, legt die Liste an)
	s, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: ref, Value: "12,4", UserID: eva, Version: intp(0)})
	e.must(err)
	id := s.ID
	if isStepRef(id) || s.Version != 1 || s.Value != "12,4" || s.UpdatedBy != "Eva Muster" {
		t.Fatalf("erstes Speichern: %+v", *s)
	}

	// 2. Version 0, anderer Wert → Konflikt mit Wert, Name und Zeit; Zeile unverändert
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "11", UserID: e.user, Version: intp(0)})
	var c *StepConflict
	if !errors.As(err, &c) {
		t.Fatalf("veraltete Version: %v", err)
	}
	if c.Current == nil || c.Current.Value != "12,4" || c.Current.Version != 1 || c.Current.ID != id || c.By != "Eva Muster" ||
		time.Since(c.At) > time.Minute || time.Since(c.At) < -time.Minute {
		t.Fatalf("Konflikt: %+v (%+v)", c, c.Current)
	}
	if want := "Inzwischen von Eva Muster erfasst: 12,4 bar (" + c.At.In(time.Local).Format("15:04") + ")."; c.Error() != want {
		t.Fatalf("Satz: %q, erwartet %q", c.Error(), want)
	}
	if st := e.stepState(id); st.Value != "12,4" || st.Version != 1 || st.UpdatedBy != eva {
		t.Fatalf("nach dem Konflikt: %+v", st)
	}

	// 3. Version 0, gleicher Wert → kein Fehler, nichts geschrieben
	s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: " 12,4 ", UserID: e.user, Version: intp(0)})
	e.must(err)
	if s.Version != 1 || e.stepState(id).UpdatedBy != eva {
		t.Fatalf("gleicher Wert: %+v / %+v", *s, e.stepState(id))
	}

	// 4. ohne Version (ältere App, /api/v1): überschreibt wie bisher
	s, err = e.svc.SaveStep(e.ctx, task, id, "13", false, e.user)
	e.must(err)
	if s.Version != 2 || s.Value != "13" || e.stepState(id).UpdatedBy != e.user {
		t.Fatalf("ohne Version: %+v", *s)
	}

	// 5. Foto ändert die Version nicht
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	photoID, err := e.repo.PhotoStepTx(e.ctx, tx, task, id)
	if err != nil || photoID != id {
		t.Fatalf("Foto: %q %v", photoID, err)
	}
	_, err = tx.Exec(e.ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, 'f.png', 'x/f.png', 'image/png', 1, $3::uuid)`, RefChecklistResultImage, id, e.user)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	if st := e.stepState(id); st.Version != 2 {
		t.Fatalf("Foto hat die Version geändert: %+v", st)
	}

	// 6. Zurücksetzen (leer) zählt als Wert; updated_by bleibt die Person, die zurückgesetzt hat
	s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "", UserID: eva, Version: intp(2)})
	e.must(err)
	if st := e.stepState(id); s.Version != 3 || st.Value != "" || st.Done || st.UpdatedBy != eva || st.CheckedBy != "" || s.UpdatedBy != "Eva Muster" {
		t.Fatalf("Zurücksetzen: %+v / %+v", *s, st)
	}
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "9", UserID: e.user, Version: intp(2)})
	if !errors.As(err, &c) || c.By != "Eva Muster" || c.Current.Version != 3 ||
		c.Error() != "Inzwischen von Eva Muster zurückgesetzt ("+c.At.In(time.Local).Format("15:04")+")." {
		t.Fatalf("Konflikt nach Zurücksetzen: %v", err)
	}
}

// Vorschau-Kennung ohne Version (ältere App, /api/v1): Wer seinen eigenen Wert berichtigt, kommt durch wie
// bisher. Hat inzwischen eine andere Person den Punkt gespeichert, ist ein anderer Wert ein Konflikt
// (nichts wird still überschrieben); derselbe Wert gilt.
func TestSaveStepRefSecondDevice(t *testing.T) {
	e := newSyncEnv(t)
	eva := e.person("Eva", "Zweitgerät")
	tpl, _ := e.numberList("Zweitgerät", "bar")
	_, task := e.plan("Zweitgerät", false, []PlanChecklistInput{{TemplateID: tpl}})
	view, err := e.svc.Steps(e.ctx, task)
	e.must(err)
	ref := view[0].ID
	first, err := e.svc.SaveStep(e.ctx, task, ref, "5", false, e.user)
	e.must(err)
	// dieselbe Person berichtigt mit derselben Vorschau-Kennung (Tippfehler, zweiter Schritt der Warteschlange)
	s, err := e.svc.SaveStep(e.ctx, task, ref, "6", false, e.user)
	if err != nil || s.ID != first.ID || s.Version != 2 || s.Value != "6" {
		t.Fatalf("eigene Berichtigung: %v %+v", err, s)
	}
	// eine andere Person mit der alten Vorschau-Kennung: Konflikt, nichts geschrieben
	var c *StepConflict
	if _, err := e.svc.SaveStep(e.ctx, task, ref, "7", false, eva); !errors.As(err, &c) || c.Current.Value != "6" || c.Current.Version != 2 {
		t.Fatalf("andere Person, anderer Wert: %v", err)
	}
	if st := e.stepState(first.ID); st.Value != "6" || st.Version != 2 || st.UpdatedBy != e.user {
		t.Fatalf("nach dem Konflikt: %+v", st)
	}
	s, err = e.svc.SaveStep(e.ctx, task, ref, "6", false, eva)
	if err != nil || s.ID != first.ID || s.Version != 2 {
		t.Fatalf("andere Person, gleicher Wert: %v %+v", err, s)
	}
}

// Strict (Assistent der Oberfläche): Auch eine gespeicherte Kennung ohne Version ist ein Konflikt, wenn
// zuletzt eine andere Person gespeichert hat (eine vor dem Update geöffnete Seite). Ohne Strict (App,
// /api/v1) wie bisher; die eigene Berichtigung geht immer.
func TestSaveStepStrictWithoutVersion(t *testing.T) {
	e := newSyncEnv(t)
	eva := e.person("Eva", "Streng")
	tpl, _ := e.numberList("Streng", "bar")
	_, task := e.plan("Streng", false, []PlanChecklistInput{{TemplateID: tpl}})
	e.must(e.repo.EnsureSteps(e.ctx, task))
	id := e.rows(task)[0].ID
	// unberührt: kein Konflikt, auch streng
	s, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "5", UserID: e.user, Strict: true})
	if err != nil || s.Version != 1 {
		t.Fatalf("unberührt, streng: %v %+v", err, s)
	}
	var c *StepConflict
	if _, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "6", UserID: eva, Strict: true}); !errors.As(err, &c) ||
		c.Current.Value != "5" || c.Current.Version != 1 {
		t.Fatalf("streng, andere Person: %v", err)
	}
	if st := e.stepState(id); st.Value != "5" || st.Version != 1 {
		t.Fatalf("streng, nach dem Konflikt: %+v", st)
	}
	// nicht streng (ältere App, /api/v1): wie bisher
	s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "6", UserID: eva})
	if err != nil || s.Version != 2 || s.Value != "6" {
		t.Fatalf("nicht streng: %v %+v", err, s)
	}
	// streng, eigene Berichtigung
	s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "7", UserID: eva, Strict: true})
	if err != nil || s.Version != 3 || s.Value != "7" {
		t.Fatalf("streng, eigene Berichtigung: %v %+v", err, s)
	}
}

// Ein leerer Punkt ist ohne Version nie ein Konflikt – auch wenn ihn vorher eine andere Person ausgefüllt und
// wieder zurückgesetzt hat (Version > 0). Gilt für die Vorschau-Kennung und den strengen Assistenten.
func TestSaveStepEmptyNoConflict(t *testing.T) {
	e := newSyncEnv(t)
	eva := e.person("Eva", "Leer")
	tpl, _ := e.numberList("Leer", "bar")
	_, task := e.plan("Leer", false, []PlanChecklistInput{{TemplateID: tpl}})
	view, err := e.svc.Steps(e.ctx, task)
	e.must(err)
	ref := view[0].ID
	s, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: ref, Value: "5", UserID: eva, Version: intp(0)})
	e.must(err)
	id := s.ID
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "", UserID: eva, Version: intp(1)})
	e.must(err)
	// Vorschau-Kennung ohne Version, andere Person: Punkt ist leer → speichern
	s, err = e.svc.SaveStep(e.ctx, task, ref, "6", false, e.user)
	if err != nil || s.Value != "6" || s.Version != 3 {
		t.Fatalf("Vorschau ohne Version, leerer Punkt: %v %+v", err, s)
	}
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "", UserID: e.user, Version: intp(3)})
	e.must(err)
	// strenger Assistent ohne Version, andere Person: Punkt ist leer → speichern
	s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "7", UserID: eva, Strict: true})
	if err != nil || s.Value != "7" || s.Version != 5 {
		t.Fatalf("streng ohne Version, leerer Punkt: %v %+v", err, s)
	}
	// mit Version bleibt die Prüfung: alte Version → Konflikt, auch wenn der Punkt vorher leer war
	var c *StepConflict
	if _, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "8", UserID: e.user, Version: intp(4)}); !errors.As(err, &c) {
		t.Fatalf("alte Version: %v", err)
	}
}

// Kennung über einen Alias (weggefallener Doppelpunkt): Mit Version ist ein anderer Wert immer ein Konflikt
// (die Person hat einen anderen Punkt gesehen), auch wenn die Version zufällig passt. Ohne Version (ältere
// App) nur, wenn der verbleibende Punkt einen Wert oder Haken einer anderen Person trägt – den eigenen Wert
// berichtigt man wie überall. Derselbe Wert gilt.
func TestSaveStepAliasConflict(t *testing.T) {
	e := newSyncEnv(t)
	eva := e.person("Eva", "Alias")
	tpl, _ := e.numberList("Alias", "bar")
	_, task := e.plan("Alias", false, []PlanChecklistInput{{TemplateID: tpl}})
	e.must(e.repo.EnsureSteps(e.ctx, task))
	id := e.rows(task)[0].ID
	var alias string
	e.must(e.pool.QueryRow(e.ctx, `SELECT pdh_uuid_v7()::text`).Scan(&alias))
	e.aliasCleanup(task, alias)
	_, err := e.pool.Exec(e.ctx, `INSERT INTO app_id_aliases (id, target_type, target_id) VALUES ($1::uuid, 'maintenance_step', $2::uuid)`, alias, id)
	e.must(err)
	_, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "7", UserID: e.user, Version: intp(0)})
	e.must(err)

	var c *StepConflict
	for name, in := range map[string]StepSave{
		"Version passt zufällig":     {Version: intp(1), UserID: e.user},
		"ohne Version, fremder Wert": {UserID: eva},
		"streng, fremder Wert":       {UserID: eva, Strict: true},
	} {
		in.TaskID, in.StepRef, in.Value = task, alias, "8"
		if _, err := e.svc.SaveStepWith(e.ctx, in); !errors.As(err, &c) {
			t.Fatalf("Alias, %s: %v", name, err)
		}
	}
	if st := e.stepState(id); st.Value != "7" || st.Version != 1 {
		t.Fatalf("Punkt nach dem Alias: %+v", st)
	}
	s, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: alias, Value: "7", UserID: e.user, Version: intp(0)})
	if err != nil || s.ID != id {
		t.Fatalf("Alias, gleicher Wert: %v %+v", err, s)
	}
	// ohne Version, eigener Wert: berichtigen geht
	s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: alias, Value: "8", UserID: e.user})
	if err != nil || s.ID != id || s.Value != "8" || s.Version != 2 {
		t.Fatalf("Alias ohne Version, eigener Wert: %v %+v", err, s)
	}
}

// photoTx: PhotoStepTx in eigener Transaktion mit einem Anhang (Commit nur ohne Fehler).
func (e *syncEnv) photoTx(task, ref string) (string, error) {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	id, err := e.repo.PhotoStepTx(e.ctx, tx, task, ref)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(e.ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, 'n.png', 'x/n.png', 'image/png', 1, $3::uuid)`, RefChecklistResultImage, id, e.user)
	e.must(err)
	return id, tx.Commit(e.ctx)
}

// Erledigte und übersprungene, noch nicht archivierte Aufträge nehmen Werte und Fotos an (Nachtragen wie auf
// main) – mit Version und Konflikt wie offene. Archivierte lehnen ab, nichts wird geschrieben.
func TestSaveStepDoneArchivedSkipped(t *testing.T) {
	e := newSyncEnv(t)
	eva := e.person("Eva", "Nachtrag")
	tpl, _ := e.numberList("Erledigt", "bar")
	for _, status := range []string{"done", "skipped"} {
		_, task := e.plan("Nachtrag "+status, false, []PlanChecklistInput{{TemplateID: tpl}})
		view, err := e.svc.Steps(e.ctx, task)
		e.must(err)
		s, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: view[0].ID, Value: "5", UserID: e.user, Version: intp(0)})
		e.must(err)
		id := s.ID
		_, err = e.pool.Exec(e.ctx, `UPDATE maintenance_tasks SET status = $2, completed_at = NOW() WHERE id = $1::uuid`, task, status)
		e.must(err)
		// (a) nachtragen: Wert gespeichert, Version zählt hoch, die Person steht am Punkt; Foto geht
		s, err = e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "6", UserID: eva, Version: intp(1)})
		if err != nil || s.Version != 2 || s.Value != "6" || s.UpdatedBy != "Eva Nachtrag" {
			t.Fatalf("%s, nachtragen: %v %+v", status, err, s)
		}
		if pid, err := e.photoTx(task, id); err != nil || pid != id {
			t.Fatalf("%s, Foto: %q %v", status, pid, err)
		}
		// (b) veralteter Stand: Konflikt wie bei offenen
		var c *StepConflict
		if _, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "7", UserID: e.user, Version: intp(1)}); !errors.As(err, &c) ||
			c.Current.Version != 2 || c.By != "Eva Nachtrag" {
			t.Fatalf("%s, veraltet: %v", status, err)
		}
		// (c) archiviert: abgelehnt, nichts geschrieben
		_, err = e.pool.Exec(e.ctx, `UPDATE maintenance_tasks SET archived_at = NOW() WHERE id = $1::uuid`, task)
		e.must(err)
		if _, err := e.svc.SaveStepWith(e.ctx, StepSave{TaskID: task, StepRef: id, Value: "8", UserID: e.user, Version: intp(2)}); !errors.Is(err, ErrTaskArchived) {
			t.Fatalf("%s, archiviert, Speichern: %v", status, err)
		}
		if _, err := e.svc.SaveStep(e.ctx, task, id, "8", false, e.user); !errors.Is(err, ErrTaskArchived) {
			t.Fatalf("%s, archiviert, ohne Version: %v", status, err)
		}
		if _, err := e.photoTx(task, id); !errors.Is(err, ErrTaskArchived) {
			t.Fatalf("%s, archiviert, Foto: %v", status, err)
		}
		var photos int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, RefChecklistResultImage, id).Scan(&photos))
		if st := e.stepState(id); st.Value != "6" || st.Version != 2 || st.UpdatedBy != eva || photos != 1 {
			t.Fatalf("%s, archiviert verändert: %+v, %d Fotos", status, st, photos)
		}
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, RefChecklistResultImage, id)
	}
}

// Abgewiesene Versuche legen die Liste nicht an.
func TestSaveStepRejectedLeavesNoList(t *testing.T) {
	e := newSyncEnv(t)
	tpl2, _ := e.numberList("Offen", "bar")
	_, open := e.plan("Offen", false, []PlanChecklistInput{{TemplateID: tpl2}})
	view, err := e.svc.Steps(e.ctx, open)
	e.must(err)
	if _, err := e.svc.SaveStep(e.ctx, open, view[0].ID, "abc", false, e.user); !IsInputError(err) {
		t.Fatalf("keine Zahl: %v", err)
	}
	if n := e.rowCount(open); n != 0 {
		t.Fatalf("abgewiesener Versuch hat %d Punkte angelegt", n)
	}
}
