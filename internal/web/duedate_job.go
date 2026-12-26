package web

import (
	"context"
	"strings"
	"time"

	"pdh/internal/core/duedate"
)

// Fälligkeiten nur an Arbeitstagen: Nachlauf (internal/core/duedate.Run) und der einmalige Hinweis, wenn eine
// zuständige Person länger nicht da ist. Läuft nur am aktiven Server.

const duedateSettle = 5 * time.Second // erst nach dem Speichern zusammengehöriger Angaben rechnen

// duedateLinks: Zieladresse je Vorgangsart im Hinweis und in der Liste.
var duedateLinks = map[string]string{duedate.Ticket: "/tickets/", duedate.Task: "/tasks/", duedate.Maintenance: "/maintenance/tasks/"}

// StartDueDates: jede Minute die vorgemerkten Vorgänge nachrechnen (einmal am Tag alle).
func (h *Handler) StartDueDates(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if h.Mirror().On || h.maintSkip("faelligkeit") {
					continue
				}
				h.runDueDates(ctx, time.Now(), duedateSettle)
			}
		}
	}()
}

// runDueDates: ein Lauf samt Hinweisen.
func (h *Handler) runDueDates(ctx context.Context, now time.Time, settle time.Duration) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	n, _, err := duedate.Run(runCtx, h.db, now, settle)
	if err != nil {
		componentLog("faelligkeit").Error().Err(err).Msg("nachlauf")
	}
	if n > 0 {
		componentLog("faelligkeit").Info().Int("vorgaenge", n).Msg("fälligkeiten auf arbeitstage verlegt")
	}
	h.notifyDueAway(runCtx)
}

// notifyDueAway: je Empfänger ein gebündelter Hinweis. Ohne Titel und ohne Abwesenheitsgrund – der Link
// zeigt den Vorgang nur denen, die ihn sehen dürfen. Erst vormerken, dann senden (höchstens einmal).
func (h *Handler) notifyDueAway(ctx context.Context) {
	rows, err := h.db.Query(ctx, `UPDATE due_shifts SET away_notified_at = now()
		WHERE away AND away_notified_at IS NULL RETURNING ref_type, ref_id::text`)
	if err != nil {
		componentLog("faelligkeit").Warn().Err(err).Msg("hinweise lange abwesenheit")
		return
	}
	var list [][2]string
	for rows.Next() {
		var refType, id string
		if err := rows.Scan(&refType, &id); err == nil {
			list = append(list, [2]string{refType, id})
		}
	}
	rows.Close()
	lines := map[string][]string{}
	for _, rec := range list {
		link, ok := duedateLinks[rec[0]]
		if !ok {
			continue
		}
		to, err := h.dueAwayRecipients(ctx, rec[0], rec[1])
		if err != nil {
			componentLog("faelligkeit").Warn().Err(err).Str("id", rec[1]).Msg("empfänger nicht ermittelbar")
			continue
		}
		for _, uid := range h.constructionRecipients(ctx, rec[0], rec[1], to) {
			lines[uid] = append(lines[uid], link+rec[1])
		}
	}
	for uid, l := range lines {
		if len(l) > 20 {
			l = append(l[:20], "… und weitere unter /faelligkeiten")
		}
		h.systemNotify(ctx, []string{uid}, "Fälligkeit verlegt, die zuständige Person ist länger nicht da – bitte die Vertretung prüfen:\n"+
			strings.Join(l, "\n"))
	}
}

// dueAwayRecipients: Vorgesetzte der zuständigen Personen, sonst der Verteiler der Art, sonst die Verwaltung.
func (h *Handler) dueAwayRecipients(ctx context.Context, refType, id string) ([]string, error) {
	people, err := duedate.People(ctx, h.db, refType, id)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range people {
		boss, err := h.superiorsOf(ctx, p)
		if err != nil {
			return nil, err
		}
		out = append(out, boss...)
	}
	if len(out) == 0 {
		out = h.brokerIDs(ctx, refType)
	}
	if len(out) == 0 {
		out = h.adminIDs(ctx)
	}
	return uniqueStrings(out), nil
}
