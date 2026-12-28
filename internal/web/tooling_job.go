package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/tooling"
	"pdh/internal/core/users"
)

// Werkzeugarchiv: Meldungen zu fälligen Wechseln. Je Einsatz und Anlass (bald fällig, fällig, Stand fehlt) geht genau eine
// Meldung an die Zuständigen der Einsatzstelle, sonst an die der Art – und nur an Personen, die die Anlage im
// Werkzeugarchiv sehen. Eine Aufgabe entsteht nur, wenn die Art das verlangt (Vorgabe aus), auch sie je Einsatz einmal.

const (
	toolingAlertEvery = 15 * time.Minute
	toolingAlertTask  = "task"
	toolingAlertMiss  = "missing"
)

// StartToolingAlerts: Lauf alle 15 Minuten, nicht am Spiegel und nicht in der Wartung (maintSkip).
func (h *Handler) StartToolingAlerts(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if h.maintSkip("werkzeuge") {
					timer.Reset(time.Minute)
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				if err := h.runToolingAlerts(runCtx, time.Now()); err != nil {
					componentLog("werkzeuge").Error().Err(err).Msg("fällige wechsel prüfen")
				}
				cancel()
				timer.Reset(toolingAlertEvery)
			}
		}
	}()
}

// runToolingAlerts prüft alle laufenden Einsätze.
func (h *Handler) runToolingAlerts(ctx context.Context, now time.Time) error {
	list, err := tooling.OpenStates(ctx, h.db, now, `p.active`)
	if err != nil {
		return err
	}
	for _, s := range list {
		level, _ := s.Level(duedate.Day(now.In(workLocation)))
		var kinds []string
		switch {
		case level == tooling.LevelDue:
			kinds = append(kinds, tooling.LevelDue)
			if s.MakeTask && s.TaskID == "" {
				kinds = append(kinds, toolingAlertTask)
			}
		case level == tooling.LevelSoon:
			kinds = append(kinds, tooling.LevelSoon)
		case s.Missing(now):
			kinds = append(kinds, toolingAlertMiss)
		}
		for _, k := range kinds {
			if err := h.toolingAlert(ctx, s, k, now); err != nil {
				componentLog("werkzeuge").Error().Err(err).Str("einsatz", s.UseID).Str("anlass", k).Msg("fälliger wechsel")
			}
		}
	}
	return nil
}

// toolingAlert merkt den Anlass und meldet ihn; ein zweiter Lauf findet den Merker und tut nichts.
func (h *Handler) toolingAlert(ctx context.Context, s tooling.UseState, kind string, now time.Time) error {
	var infra, place, number, name string
	fresh := false
	err := h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
		// Sperre am Einsatz: Ein gleichzeitiger Wechsel beendet ihn entweder vorher oder sieht die Aufgabe
		err := tx.QueryRow(ctx, `SELECT f.name, p.name, i.number, i.name FROM tooling_uses u JOIN tooling_places p ON p.id = u.place_id
			JOIN infrastructure f ON f.id = u.infrastructure_id JOIN tooling_items i ON i.id = u.item_id
			WHERE u.id = $1::uuid AND u.ended_at IS NULL AND u.voided_at IS NULL FOR UPDATE OF u`, s.UseID).Scan(&infra, &place, &number, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO tooling_alerts (use_id, kind) VALUES ($1::uuid, $2) ON CONFLICT DO NOTHING`, s.UseID, kind)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		fresh = true
		if kind != toolingAlertTask {
			return nil
		}
		return toolingMakeTask(ctx, tx, s, "Werkzeugwechsel fällig: "+infra+" – "+place,
			"An der Einsatzstelle „"+place+"“ ist der Werkzeugwechsel fällig. Den Wechsel im Werkzeugarchiv buchen: "+toolingChangeURL+"?stelle="+s.PlaceID+
				"\nMit dem Wechsel wird diese Aufgabe von selbst erledigt.", now)
	})
	if err != nil || !fresh || kind == toolingAlertTask { // die Aufgabe steht bei den Zuständigen in „Meine Aufgaben“
		return err
	}
	people, err := h.toolingPeople(ctx, s)
	if err != nil {
		return err
	}
	due := toolingDueOf("de", s, now)
	where := infra + " – " + place
	for _, uid := range people {
		r, ok := h.toolingAsUser(ctx, uid)
		if !ok || !h.toolingAtInfra(r, permToolingView, s.InfraID) {
			continue
		}
		what := ""
		if h.toolingCan(r, permToolingView, s.ItemID) {
			what = number + " " + name
		}
		text := "Werkzeugwechsel fällig: "
		switch kind {
		case tooling.LevelSoon:
			text = "Werkzeugwechsel bald fällig: "
		case toolingAlertMiss:
			text = "Laufleistung fehlt: "
		}
		h.systemNotify(ctx, []string{uid}, text+joinSub(where, what, due.Text())+"\n"+toolingPlacesURL+"/"+s.PlaceID)
	}
	return nil
}

// toolingMakeTask legt die Aufgabe zum fälligen Wechsel an; ihr Termin ist der Arbeitstag der Frist, frühestens heute.
func toolingMakeTask(ctx context.Context, tx pgx.Tx, s tooling.UseState, title, text string, now time.Time) error {
	day := duedate.Day(now.In(workLocation))
	if s.DueOn != nil && duedate.Day(*s.DueOn).After(day) {
		day = duedate.Day(*s.DueOn)
	}
	if n := []rune(title); len(n) > 200 {
		title = string(n[:200])
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, description, priority, status, responsible_to, assigned_group_id, due_date, infrastructure_id, created_by)
		VALUES ($1, $2, 'medium', 'open', NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, $5::date, $6::uuid, $7::uuid) RETURNING id::text`,
		title, text, s.Resp, s.Group, day.Format(dayISO), s.InfraID, pdhSystemUserID).Scan(&id); err != nil {
		return err
	}
	duedate.Apply(ctx, tx, duedate.Task, id, true)
	_, err := tx.Exec(ctx, `UPDATE tooling_uses SET change_task_id = $2::uuid WHERE id = $1::uuid`, s.UseID, id)
	return err
}

// toolingPeople: zuständige Person und aktive Mitglieder der zuständigen Gruppe.
func (h *Handler) toolingPeople(ctx context.Context, s tooling.UseState) ([]string, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text FROM users WHERE active AND NOT is_bot AND (id::text = $1 OR id IN (
		SELECT m.user_id FROM user_group_members m JOIN user_groups g ON g.id = m.group_id WHERE g.active AND g.id::text = $2)) ORDER BY id`, s.Resp, s.Group)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// toolingAsUser: eine Anfrage im Namen der Person, um ihre Sicht zu prüfen (Hintergrundlauf ohne Anmeldung).
func (h *Handler) toolingAsUser(ctx context.Context, uid string) (*http.Request, bool) {
	role, err := h.roleOf(ctx, uid)
	if err != nil || h.rbac == nil {
		return nil, false
	}
	r, err := http.NewRequestWithContext(context.WithValue(ctx, "user", &users.User{ID: uid, Role: users.Role(role)}), http.MethodGet, "/", nil)
	return r, err == nil
}
