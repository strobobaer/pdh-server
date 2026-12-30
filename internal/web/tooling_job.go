package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/tooling"
	"pdh/internal/core/users"
)

// Werkzeugarchiv: Meldungen zu fälligen Wechseln. Je Einsatz und Anlass (bald fällig, fällig, Stand fehlt, laut Zähler
// voraussichtlich fällig) geht genau eine Meldung an die Zuständigen der Einsatzstelle, sonst an die der Art – und nur an
// Personen, die die Anlage im Werkzeugarchiv sehen. Eine Aufgabe entsteht nur aus eingetragenen Werten und nur, wenn die Art
// das verlangt (Vorgabe aus), auch sie je Einsatz einmal. Wer über die Aufgabe zuständig ist, bekommt nicht zusätzlich eine
// Meldung. Der Merker (tooling_alerts) steht in derselben Transaktion wie Nachricht oder Aufgabe.

const (
	toolingAlertEvery = 15 * time.Minute
	toolingAlertTask  = "task"
	toolingAlertMiss  = "missing"
	toolingAlertMeter = "meter" // nur laut Zähler – keine Aufgabe, eigener Wortlaut
	// Stillgelegte Anlagen und Einsatzstellen melden nichts: Ihre Seiten gibt es für die Zuständigen nicht mehr.
	toolingAlertCond = `p.active AND EXISTS (SELECT 1 FROM infrastructure f WHERE f.id = u.infrastructure_id AND f.active)`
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
				if err := h.runToolingReady(runCtx); err != nil {
					componentLog("werkzeuge").Error().Err(err).Msg("einsatzbereite kleinteile prüfen")
				}
				if err := h.runToolingOrders(runCtx, time.Now()); err != nil {
					componentLog("werkzeuge").Error().Err(err).Msg("schärfaufträge prüfen")
				}
				cancel()
				timer.Reset(toolingAlertEvery)
			}
		}
	}()
}

// runToolingAlerts prüft alle laufenden Einsätze.
func (h *Handler) runToolingAlerts(ctx context.Context, now time.Time) error {
	list, err := tooling.OpenStates(ctx, h.db, now, toolingAlertCond)
	if err != nil || len(list) == 0 {
		return err
	}
	rows, err := h.db.Query(ctx, `SELECT a.use_id::text || ' ' || a.kind FROM tooling_alerts a JOIN tooling_uses u ON u.id = a.use_id WHERE u.ended_at IS NULL`)
	if err != nil {
		return err
	}
	marks, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, m := range marks {
		done[m] = true
	}
	for _, s := range list {
		open := false
		for _, k := range toolingAlertKinds(s, now) {
			open = open || !done[s.UseID+" "+k]
		}
		if !open {
			continue
		}
		if err := h.toolingAlert(ctx, s, now); err != nil {
			componentLog("werkzeuge").Error().Err(err).Str("einsatz", s.UseID).Msg("fälliger wechsel")
		}
	}
	return nil
}

// toolingAlertKinds: was jetzt zu melden wäre.
func toolingAlertKinds(s tooling.UseState, now time.Time) (kinds []string) {
	today := duedate.Day(now.In(workLocation))
	level, _ := s.Level(today)
	switch {
	case level == tooling.LevelDue:
		if s.MakeTask && s.TaskID == "" {
			kinds = append(kinds, toolingAlertTask) // vor der Meldung: Wer die Aufgabe hat, braucht keine
		}
		kinds = append(kinds, tooling.LevelDue)
	case level == tooling.LevelSoon:
		kinds = append(kinds, tooling.LevelSoon)
	}
	if s.Missing(now) { // unabhängig von der Stufe: Auch neben „fällig“ ist der Stand zu alt
		kinds = append(kinds, toolingAlertMiss)
	}
	if s.LikelyDue(today) {
		kinds = append(kinds, toolingAlertMeter)
	}
	return kinds
}

// toolingReceiver: zuständige Person; Sees = sie sieht die Anlage, Item = auch das Werkzeug.
type toolingReceiver struct {
	ID         string
	Sees, Item bool
}

// toolingAlert meldet einen Einsatz. Die Rechte der Zuständigen werden vorher geprüft (toolingReceivers fragt über h.db); unter
// der Sperre werden Stand, Zuständige und die Abteilungen von Anlage und Werkzeug neu gelesen. Hat sich etwas geändert, wartet
// alles auf den nächsten Lauf. Ein Recht, das genau in diesem Augenblick entzogen wird, wirkt erst bei der nächsten Meldung.
func (h *Handler) toolingAlert(ctx context.Context, s tooling.UseState, now time.Time) error {
	basis := toolingBasis{places: []string{s.PlaceID}, infras: []string{s.InfraID}}
	if s.ItemID != "" {
		basis.items = []string{s.ItemID}
	}
	before, err := basis.read(ctx, h.db)
	if err != nil {
		return err
	}
	people, err := h.toolingReceivers(ctx, s)
	if err != nil {
		return err
	}
	type mail struct{ conv, msg, uid, body string }
	var sent []mail
	err = h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
		if err := basis.lock(ctx, tx); err != nil {
			return err
		}
		var infra, place, number, name string
		// Sperre am Einsatz: Ein gleichzeitiger Wechsel beendet ihn entweder vorher oder sieht die Aufgabe
		err := tx.QueryRow(ctx, `SELECT f.name, p.name, COALESCE(i.number, sp.part_number, ''), COALESCE(i.name, sp.name, '') FROM tooling_uses u JOIN tooling_places p ON p.id = u.place_id
			JOIN infrastructure f ON f.id = u.infrastructure_id LEFT JOIN tooling_items i ON i.id = u.item_id LEFT JOIN spare_parts sp ON sp.id = u.part_id
			WHERE u.id = $1::uuid AND u.ended_at IS NULL AND u.voided_at IS NULL FOR UPDATE OF u`, s.UseID).Scan(&infra, &place, &number, &name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		fresh, err := tooling.OpenStates(ctx, tx, now, toolingAlertCond+` AND u.id = $2::uuid`, s.UseID)
		if err != nil || len(fresh) == 0 {
			return err
		}
		if f := fresh[0]; f.Resp != s.Resp || f.Group != s.Group || f.InfraID != s.InfraID || f.ItemID != s.ItemID || f.PartID != s.PartID {
			return nil
		}
		if now, err := basis.read(ctx, tx); err != nil || now != before {
			return err
		}
		if ids, err := toolingPeople(ctx, tx, s); err != nil || !slices.EqualFunc(ids, people, func(id string, p toolingReceiver) bool { return id == p.ID }) {
			return err
		}
		s := fresh[0]
		where := infra + " – " + place
		for _, kind := range toolingAlertKinds(s, now) {
			to := people
			if kind == tooling.LevelDue { // wer die Aufgabe hat, bekommt nicht noch eine Meldung
				if to, err = toolingWithoutTask(ctx, tx, s.UseID, people); err != nil {
					return err
				}
			}
			to = slices.DeleteFunc(slices.Clone(to), func(p toolingReceiver) bool { return !p.Sees })
			if len(to) == 0 && kind != toolingAlertTask {
				continue // niemand da: Der Merker bleibt frei, bis es Zuständige gibt
			}
			tag, err := tx.Exec(ctx, `INSERT INTO tooling_alerts (use_id, kind) VALUES ($1::uuid, $2) ON CONFLICT DO NOTHING`, s.UseID, kind)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			if kind == toolingAlertTask {
				task := s
				if len(people) == 0 || len(to) < len(people) { // jemand sähe über die Aufgabe eine fremde Anlage
					task.Resp, task.Group = "", ""
				}
				if err := toolingMakeTask(ctx, tx, task, "Werkzeugwechsel fällig: "+where,
					"An der Einsatzstelle „"+place+"“ ist der Werkzeugwechsel fällig. Den Wechsel im Werkzeugarchiv buchen: "+toolingChangeURL+"?stelle="+s.PlaceID+
						"\nMit dem Wechsel wird diese Aufgabe von selbst erledigt.", now); err != nil {
					return err
				}
				continue
			}
			for _, p := range to {
				what := ""
				if p.Item {
					what = number + " " + name
				}
				m := mail{uid: p.ID, body: toolingAlertText(kind, s, now, where, what)}
				if m.conv, err = chatDirectIn(ctx, tx, pdhSystemUserID, p.ID); err != nil {
					return err
				}
				if m.msg, err = chatInsertIn(ctx, tx, m.conv, pdhSystemUserID, m.body); err != nil {
					return err
				}
				sent = append(sent, m)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, m := range sent { // gespeichert ist die Nachricht schon; hier nur noch Echtzeit und E-Mail
		h.chatDeliver(ctx, m.conv, m.msg, pdhSystemUserID, m.body)
		h.mailSystemNotify(ctx, []string{m.uid}, m.body)
	}
	return nil
}

func toolingAlertText(kind string, s tooling.UseState, now time.Time, where, what string) string {
	title, due := "Werkzeugwechsel fällig: ", toolingDueOf("de", s, now)
	switch kind {
	case tooling.LevelSoon:
		title = "Werkzeugwechsel bald fällig: "
	case toolingAlertMiss:
		title = "Laufleistung fehlt: "
	case toolingAlertMeter:
		return "Werkzeugwechsel laut Zähler voraussichtlich fällig: " + joinSub(where, what, due.Likely) +
			"\nDer Wert ist noch nicht eingetragen. Bitte an der Anlage prüfen und den Zwischenstand oder den Wechsel buchen.\n" + toolingPlacesURL + "/" + s.PlaceID
	}
	return title + joinSub(where, what, due.Text()) + "\n" + toolingPlacesURL + "/" + s.PlaceID
}

// toolingWithoutTask: people ohne die Personen, bei denen die offene Aufgabe des Einsatzes steht.
func toolingWithoutTask(ctx context.Context, tx pgx.Tx, use string, people []toolingReceiver) ([]toolingReceiver, error) {
	rows, err := tx.Query(ctx, `SELECT t.responsible_to::text FROM tooling_uses u JOIN tasks t ON t.id = u.change_task_id WHERE u.id = $1::uuid AND t.status NOT IN ('resolved', 'closed') AND t.responsible_to IS NOT NULL
		UNION SELECT m.user_id::text FROM tooling_uses u JOIN tasks t ON t.id = u.change_task_id JOIN user_group_members m ON m.group_id = t.assigned_group_id
			WHERE u.id = $1::uuid AND t.status NOT IN ('resolved', 'closed')`, use)
	if err != nil {
		return nil, err
	}
	has, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return slices.DeleteFunc(slices.Clone(people), func(p toolingReceiver) bool { return slices.Contains(has, p.ID) }), err
}

// toolingReceivers: zuständige Personen mit ihrer Sicht.
func (h *Handler) toolingReceivers(ctx context.Context, s tooling.UseState) ([]toolingReceiver, error) {
	ids, err := toolingPeople(ctx, h.db, s)
	if err != nil {
		return nil, err
	}
	var out []toolingReceiver
	for _, uid := range ids {
		p := toolingReceiver{ID: uid}
		if r, ok := h.toolingAsUser(ctx, uid); ok {
			p.Sees = h.toolingAtInfra(r, permToolingView, s.InfraID)
			p.Item = p.Sees && ((s.ItemID != "" && h.toolingCan(r, permToolingView, s.ItemID)) || (s.PartID != "" && h.canSeePart(r, s.PartID)))
		}
		out = append(out, p)
	}
	return out, nil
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
func toolingPeople(ctx context.Context, q tooling.Querier, s tooling.UseState) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT id::text FROM users WHERE active AND NOT is_bot AND (id::text = $1 OR id IN (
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
