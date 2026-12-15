package web

import (
	"context"
	"fmt"
	"net/http"

	"pdh/internal/core/users"
)

// Sicht auf Einträge „Prüfungen & Nachweise“ in Listen über mehrere Anlagen (Überblick
// /infrastructure, Kalender, Planer, „Mein Kalender“). Dieselbe Regel wie je Eintrag
// (obligationRightsFrom), nur als Bedingung in der Abfrage:
//   - die Anlage liegt in einer Abteilung, in der die Person infrastructure.view,
//     infrastructure.edit oder infrastructure.obligations hat (Anlagen ohne Abteilung:
//     wer eines der Rechte irgendwo hat), und
//   - Cybersecurity zusätzlich nur in einer Abteilung mit infrastructure.cyber.
//
// Ersetzte Fassungen gehören nie in diese Listen (obligationNotSuperseded).

// obligationNotSuperseded: Bedingung für Listen mit Fälligkeiten – eine ersetzte Fassung
// ist nirgends mehr fällig. alias ist der Alias von infra_obligations.
func obligationNotSuperseded(alias string) string {
	return alias + ".status <> 'superseded'"
}

// obligationDeptCond: Anlage des Eintrags (alias) in den Abteilungen $p (text[]); ohne Abteilung: ja.
func obligationDeptCond(alias string, p int) string {
	return fmt.Sprintf(`(NOT EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[1]s.infrastructure_id)
		OR EXISTS (SELECT 1 FROM infrastructure_department idp WHERE idp.infrastructure_id = %[1]s.infrastructure_id AND idp.department_id::text = ANY($%[2]d::text[])))`, alias, p)
}

// obligationSightOf: Bedingung (mit Platzhaltern ab $n+1) für infra_obligations <alias> und deren Werte.
// ok == false (kein Recht oder ein Fehler beim Bestimmen) heißt: keine Einträge zeigen, nie „alle“.
func (h *Handler) obligationSightOf(ctx context.Context, u *users.User, alias string, n int) (cond string, args []any, ok bool) {
	if u == nil {
		return "", nil, false
	}
	allA, depsA, okA, err := h.permScopeOf(ctx, u, "infrastructure.view", "infrastructure.edit", "infrastructure.obligations")
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("sicht auf einträge")
		return "", nil, false
	}
	if !okA {
		return "", nil, false
	}
	allC, depsC, okC, err := h.permScopeOf(ctx, u, permInfraCyber)
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("sicht auf cybersecurity")
		return "", nil, false
	}
	cond = "TRUE"
	if !allA {
		n++
		args = append(args, depsA)
		cond = obligationDeptCond(alias, n)
	}
	cyber := "FALSE"
	switch {
	case allC && okC:
		cyber = "TRUE"
	case okC:
		n++
		args = append(args, depsC)
		cyber = obligationDeptCond(alias, n)
	}
	cond = "(" + cond + " AND (" + alias + ".kind <> 'cybersecurity' OR " + cyber + "))"
	// Anlagen im Bau: Einträge gesperrter Anlagen fehlen (auch mit Rechten überall); ist der
	// Stand nicht ladbar, gibt es keine Einträge (jeder Eintrag hat eine Anlage).
	cs := h.constructionSightFor(ctx, u.ID, string(u.Role))
	if lock, largs := sightLockCond(&deptScope{Blocked: idList(cs.Blocked), Broken: cs.Broken}, alias, n); lock != "" {
		cond += " AND " + lock
		args = append(args, largs...)
	}
	return cond, args, true
}

// obligationSight: wie obligationSightOf für die angemeldete Person der Anfrage.
func (h *Handler) obligationSight(r *http.Request, alias string, n int) (cond string, args []any, ok bool) {
	return h.obligationSightOf(r.Context(), getUser(r), alias, n)
}

// dueObligationsFor: fällige Einträge für den Überblick – nur, was die Person sehen darf.
func (h *Handler) dueObligationsFor(r *http.Request) []obligationView {
	cond, args, ok := h.obligationSight(r, "o", 0)
	if !ok {
		return nil
	}
	return h.scanObligations(r.Context(), obligationDueCond+` AND `+cond, args...)
}
