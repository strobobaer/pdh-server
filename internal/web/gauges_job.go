package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/stockscope"
	"pdh/internal/core/users"
)

// Messmittel: Fristen-Lauf und Startseiten-Widget (Teil 2).
//
// Der Lauf legt ab „Frist − Vorlauf ≤ heute“ eine Aufgabe „Kalibrierung fällig: MM-… <Name>“ an –
// höchstens eine offene je Messmittel (gauges.calib_task_id, Zeilensperre). Wird die Aufgabe ohne
// Kalibrierung geschlossen, entsteht keine neue; calib_task_id bleibt gesetzt, bis kalibriert oder die
// Aufgabe von Hand gelöst wird (Festlegung: sonst käme alle 6 Stunden eine neue).

// StartGaugeTasks: Lauf alle 6 Stunden, nicht am Spiegel und nicht in der Wartung (maintSkip).
func (h *Handler) StartGaugeTasks(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(4 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if h.maintSkip("messmittel") {
					timer.Reset(time.Minute)
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				if n, err := h.runGaugeTasks(runCtx); err != nil {
					componentLog("messmittel").Error().Err(err).Msg("fristen-lauf")
				} else if n > 0 {
					componentLog("messmittel").Info().Int("aufgaben", n).Msg("kalibrier-aufgaben angelegt")
				}
				cancel()
				timer.Reset(6 * time.Hour)
			}
		}
	}()
}

// runGaugeTasks: legt die fälligen Aufgaben an und liefert ihre Zahl. Je Messmittel eine eigene
// Transaktion: die Zeile wird gesperrt und unter der Sperre neu geprüft – zwei Läufe gleichzeitig
// legen so nie zwei Aufgaben an.
func (h *Handler) runGaugeTasks(ctx context.Context) (int, error) {
	today := gaugeToday()
	rows, err := h.db.Query(ctx, `SELECT id::text FROM gauges
		WHERE active AND hidden_at IS NULL AND status <> 'retired' AND calib_task_id IS NULL
		  AND next_due IS NOT NULL AND next_due - lead_days <= $1::date ORDER BY next_due LIMIT 500`, today)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	made := 0
	for _, id := range ids {
		ok, err := h.gaugeMakeTask(ctx, id, today)
		if err != nil {
			componentLog("messmittel").Error().Err(err).Str("messmittel", id).Msg("aufgabe anlegen")
			continue
		}
		if ok {
			made++
		}
	}
	return made, nil
}

// gaugeMakeTask: eine Aufgabe für dieses Messmittel, falls es noch keine offene hat.
func (h *Handler) gaugeMakeTask(ctx context.Context, id string, today time.Time) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var number, name, resp, infra string
	var next time.Time
	err = tx.QueryRow(ctx, `SELECT number, name, COALESCE(responsible_to::text, ''), COALESCE(infrastructure_id::text, ''), next_due
		FROM gauges WHERE id = $1::uuid AND active AND hidden_at IS NULL AND status <> 'retired' AND calib_task_id IS NULL
		  AND next_due IS NOT NULL AND next_due - lead_days <= $2::date FOR UPDATE`, id, today).Scan(&number, &name, &resp, &infra, &next)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil // inzwischen kalibriert, ausgemustert oder von einem anderen Lauf bedient
		}
		return false, err
	}
	// Die Aufgabe steht an einem Arbeitstag vor der Frist (die Frist bleibt am Messmittel)
	duedate.Apply(ctx, tx, duedate.Gauge, id, true)
	work, err := duedate.EffectiveDay(ctx, tx, duedate.Gauge, id)
	if err != nil {
		return false, err
	}
	var taskID string
	desc := fmt.Sprintf("Das Messmittel %s „%s“ ist bis %s zu kalibrieren. Kalibrierung auf der Seite des Messmittels erfassen: /gauges/%s", number, name, next.Format("02.01.2006"), id)
	if resp == "" {
		desc += "\nAchtung: Für das Messmittel ist niemand verantwortlich eingetragen."
	}
	if err = tx.QueryRow(ctx, `INSERT INTO tasks (title, description, priority, status, responsible_to, due_date, infrastructure_id, created_by)
		VALUES ($1, $2, 'medium', 'open', NULLIF($3,'')::uuid, $4, NULLIF($5,'')::uuid, $6::uuid) RETURNING id::text`,
		"Kalibrierung fällig: "+number+" "+name, desc, resp, work.Format(dayISO), infra, pdhSystemUserID).Scan(&taskID); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE gauges SET calib_task_id = $2::uuid WHERE id = $1::uuid`, id, taskID); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// gaugeSightForUser: wo die Person Messmittel sieht (für Widgets ohne Anfrage).
func (h *Handler) gaugeSightForUser(ctx context.Context, uid string) (stockscope.Sight, error) {
	if h.db == nil || h.rbac == nil || uid == "" {
		return stockscope.Sight{}, nil
	}
	var role string
	if err := h.db.QueryRow(ctx, `SELECT role FROM users WHERE id = $1::uuid`, uid).Scan(&role); err != nil {
		return stockscope.Sight{}, err
	}
	r, err := http.NewRequestWithContext(context.WithValue(ctx, "user", &users.User{ID: uid, Role: users.Role(h.limitRole(ctx, uid, role))}), http.MethodGet, "/", nil)
	if err != nil {
		return stockscope.Sight{}, err
	}
	return h.gaugeSight(r)
}

// loadListGauges: Startseiten-Widget „Fällige Messmittel“ – überfällig rot, im Vorlauf gelb; nur
// Messmittel in der Sicht der Person.
func loadListGauges(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	sight, err := h.gaugeSightForUser(ctx, uid)
	if err != nil {
		return nil, err
	}
	today := gaugeToday()
	f := gaugeFilter{tab: "", sight: sight, today: today}
	where, args := f.where(false)
	rows, err := h.db.Query(ctx, gaugeSelect+where+` AND g.status <> 'retired' AND g.next_due IS NOT NULL AND g.next_due - g.lead_days <= $1::date
		ORDER BY g.next_due, g.number LIMIT 8`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listItem
	for rows.Next() {
		g, err := scanGauge(rows, today)
		if err != nil {
			return nil, err
		}
		// Farbe nach der Frist, nicht nach dem Zustand: überfällig rot (auch extern), im Vorlauf gelb (auch ausgegeben)
		class := "b-amber"
		if g.NextDue != nil && g.NextDue.Before(today) {
			class = "b-red"
		}
		it := listItem{Icon: "ti-ruler-measure", Title: g.Number + " " + g.Name, URL: "/gauges/" + g.ID,
			Sub: strings.TrimSpace(g.Kind + " · " + g.NextDueText()), Badge: tr(ctxLang(ctx), g.StateLabel), BadgeClass: class}
		out = append(out, it)
	}
	return out, rows.Err()
}
