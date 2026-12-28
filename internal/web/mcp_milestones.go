package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Werkzeug „milestones“ des KI-Zugangs (Entwurf 2026-12-16-projekt-meilensteine-design.md, Abschnitt 7): nur lesend.
// Sicht wie das Widget „Nächste Meilensteine“ (projectsShown) bzw. wie der Reiter am Projekt (canViewRec).

const mcpMilestoneRows = 100

func init() {
	mcpRegister(mcpTool{Name: "milestones", ReadOnly: true, Idempotent: true, Run: (*Handler).mcpMilestones,
		Description: "Meilensteine der Projekte mit Termin, Prognose, Zustand, verantwortlicher Person und Aufgabenstand; nach Termin sortiert. Ohne project_id alle sichtbaren, nicht abgeschlossenen Projekte.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"project_id": map[string]any{"type": "string", "description": "ID des Projekts (aus search oder list_records)"},
			"state": map[string]any{"type": "string", "enum": []string{"open", "missed", "all"},
				"description": "open = noch nicht erreicht, auch in Gefahr und verpasst (Standard), missed = nur verpasste, all = auch erreichte und entfallene"},
		}}})
}

func (h *Handler) mcpMilestones(r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	state := a.Str("state")
	if state == "" {
		state = "open"
	}
	if state != "open" && state != "missed" && state != "all" {
		return "", errors.New("state ist open, missed oder all")
	}
	var ids []string
	if pid := strings.ToLower(a.Str("project_id")); pid != "" {
		if !bareUUIDRe.MatchString(pid) || !h.canViewRec(r, "project", pid) {
			return "", errors.New("Dieses Projekt gibt es nicht, oder du darfst es nicht sehen.")
		}
		ids = []string{pid}
	} else {
		set, err := h.projectsShown(r, "")
		if err != nil {
			return "", errors.New("Die Projekte lassen sich gerade nicht lesen.")
		}
		for _, p := range set.shown {
			if p.Status != "completed" {
				ids = append(ids, p.ID)
			}
		}
	}
	ms, err := h.milestonesIn(r.Context(), h.constructionSight(r), ids)
	if err != nil {
		componentLog("projekte").Error().Err(err).Msg("meilensteine für den ki-zugang")
		return "", errors.New("Die Meilensteine lassen sich gerade nicht lesen.")
	}
	ms = slices.DeleteFunc(ms, func(m milestoneView) bool {
		return state == "open" && !msIsOpen(m.State) || state == "missed" && m.State != msMissed
	})
	if len(ms) == 0 {
		return "Keine Meilensteine gefunden.", nil
	}
	slices.SortStableFunc(ms, func(x, y milestoneView) int { return strings.Compare(x.EffectiveISO, y.EffectiveISO) })
	var b strings.Builder
	fmt.Fprintf(&b, "%d Meilensteine:\n", len(ms))
	for _, m := range ms[:min(len(ms), mcpMilestoneRows)] {
		fmt.Fprintf(&b, "- %s [%s] · Projekt %s (ID %s) · geplant %s", m.Name, m.StateLabel, m.ProjectName, m.ProjectID, m.Planned)
		if m.Forecast != "" {
			fmt.Fprintf(&b, " · Prognose %s", m.Forecast)
		}
		if m.Reached != "" {
			fmt.Fprintf(&b, " · erreicht %s", m.Reached)
		}
		if d := msDelta(m.Delta, "de"); d != "" {
			fmt.Fprintf(&b, " · Abweichung %s", d)
		}
		if m.Baseline != "" {
			fmt.Fprintf(&b, " · festgesetzt %s", m.Baseline)
		}
		if m.ShiftReason != "" {
			fmt.Fprintf(&b, " · Grund der Verschiebung: %s", m.ShiftReason)
		}
		if m.Phase != "" {
			fmt.Fprintf(&b, " · Phase %s", m.Phase)
		}
		if m.ResponsibleName != "" {
			fmt.Fprintf(&b, " · verantwortlich %s", m.ResponsibleName)
		}
		if m.TaskTotal > 0 {
			fmt.Fprintf(&b, " · Aufgaben %d von %d erledigt", m.TaskDone, m.TaskTotal)
		}
		fmt.Fprintf(&b, " · ID %s\n", m.ID)
	}
	if len(ms) > mcpMilestoneRows {
		fmt.Fprintf(&b, "Nur die ersten %d – mit project_id oder state eingrenzen.\n", mcpMilestoneRows)
	}
	return b.String(), nil
}
