package web

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// Kurzansicht einer Zeile der Vorgangsliste im neuen Rahmen (0.82.99). Anwender
// 02.12.2026: „Die Detailansicht soll immer unter dem Listeneintrag aufklappen,
// Schaltflächen befinden sich in der Symbolleiste“ – gewählt „Nur Kurzdetail
// aufklappen“. Die Zeile klappt Eckdaten, Beschreibung und die letzten Maßnahmen auf;
// die volle Detailseite öffnet ein Doppelklick oder „Öffnen“ im Menüband. Knöpfe gibt
// es in der Kurzansicht keine: die Antwort bringt die Menüband-Gruppen „Bearbeiten“ und
// „Vorgang“ für genau diesen Vorgang mit (template.wa-brief-ribbon), pdh-tree.js
// tauscht sie im Band aus. Sichtbarkeit wie die Detailseite (Abteilung, Ansichtsrecht).

const (
	workBriefDescMax    = 600 // Zeichen der Beschreibung in der Kurzansicht
	workBriefActionsMax = 3   // letzte Maßnahmen
)

// workActionTables: Maßnahmen je Art (Tabelle, Spalte des Vorgangs); Rüstzeiten haben keine.
var workActionTables = map[string][2]string{
	"fault":       {"fault_actions", "fault_id"},
	"ticket":      {"ticket_actions", "ticket_id"},
	"task":        {"task_actions", "task_id"},
	"maintenance": {"maintenance_task_actions", "task_id"},
}

type workBriefAction struct {
	Text, Who, When string
	At              time.Time // fester Zeitpunkt (Arbeitsschein)
}

type workBriefData struct {
	workPeekData
	Lang    string
	Desc    string
	More    bool // Beschreibung gekürzt
	Actions []workBriefAction
	Groups  []ribbonGroup // Menüband für diesen Vorgang (Bearbeiten, Vorgang)
	Dur     *recordDuration
	Planned bool // geplant in produktionsfreier Zeit
}

func (d workBriefData) Language() string { return d.Lang }

// WorkBrief: GET /work/{kind}/{id}/brief – Kurzansicht unter der Zeile.
func (h *Handler) WorkBrief(w http.ResponseWriter, r *http.Request) {
	k, ok := workKinds[chi.URLParam(r, "kind")]
	id := chi.URLParam(r, "id")
	if !ok || h.db == nil || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if h.movedWorkRedirect(w, r, k.Module, id, "brief") { // umgewandelt (record_moved)
		return
	}
	// wie die Detailseite: fremde Abteilung oder ohne Ansichtsrecht = nicht vorhanden
	if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, k.Module, id) {
		http.NotFound(w, r)
		return
	}
	if !h.canViewRec(r, k.Module, id) || !h.workKindViewOK(r, k, id) {
		http.NotFound(w, r)
		return
	}
	peek, err := h.workPeekRow(r, k, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h.peekOrigin(r, &peek)
	b := h.baseData(r, k.Page, k.Title, k.Context)
	d := workBriefData{workPeekData: peek, Lang: b.Lang}
	d.Desc, d.More = h.workBriefDesc(r.Context(), k, id)
	d.Actions = h.workBriefActions(r.Context(), b.Lang, k, id)
	d.Groups = h.workBriefRibbon(r, &b, k, peek)
	d.Dur = h.recordDurationFor(r.Context(), k.Module, id)
	d.Planned = peek.Planned
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "wa-brief", d)
}

// workKindViewOK: Ansichtsrecht, das die Detailseite einer Art zusätzlich verlangt.
// Rüstzeiten: setup.view in der Abteilung der Rüstzeit (SetupDetailPage); die übrigen
// Arten prüfen auf der Detailseite nur die Abteilung (DepartmentScopeMiddleware).
func (h *Handler) workKindViewOK(r *http.Request, k workKind, id string) bool {
	if k.Key == setupRef {
		return h.mayViewRecord(r, permSetupView, setupRef, id)
	}
	return true
}

// workBriefRibbon: die Gruppen „Bearbeiten“ und „Vorgang“ des Menübands für die
// aufgeklappte Zeile – dieselbe Rechnung wie beim Laden der Liste mit ?open=.
func (h *Handler) workBriefRibbon(r *http.Request, b *BaseData, k workKind, peek workPeekData) []ribbonGroup {
	sel := workSel{ID: peek.ID, Open: workStatusOpen(k, peek.Status)}
	if h.db != nil {
		_ = h.db.QueryRow(r.Context(), `SELECT COALESCE(infrastructure_id::text, '') FROM `+k.Table+` WHERE id = $1::uuid`, peek.ID).Scan(&sel.InfraID)
	}
	b.Work = &workFrame{Kind: k, Tab: "items", Chip: "open", Extra: workExtraLinks(k.Key), OpenID: peek.ID,
		Tree: &workTreeView{Selected: peek.ID, Mode: h.workTreeMode(r)}, Tabs: workDetailTabs[k.Key]}
	if b.Work.Rec = h.workRecActs(r, b, k, sel); b.Work.Rec != nil {
		b.Work.Rec.Name = peek.Title
	}
	var out []ribbonGroup
	for _, g := range workPageActs(b).Band {
		if g.Label == tr(b.Lang, "Bearbeiten") || g.Label == tr(b.Lang, "Vorgang") {
			out = append(out, g)
		}
	}
	return out
}

// workBriefDesc: Beschreibung des Vorgangs, gekürzt.
func (h *Handler) workBriefDesc(ctx context.Context, k workKind, id string) (string, bool) {
	var desc string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(`+exprOr(k.DescExpr, `r.description`)+`, '') FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&desc); err != nil {
		return "", false
	}
	desc = strings.TrimSpace(desc)
	if utf8.RuneCountInString(desc) <= workBriefDescMax {
		return desc, false
	}
	return strings.TrimSpace(string([]rune(desc)[:workBriefDescMax])) + " …", true
}

// workBriefActions: die letzten Maßnahmen (neueste zuerst).
func (h *Handler) workBriefActions(ctx context.Context, lang string, k workKind, id string) []workBriefAction {
	return h.workActionsLimit(ctx, lang, k, id, workBriefActionsMax)
}

// workActionsLimit: die letzten n Maßnahmen (neueste zuerst); der Arbeitsschein (forms_scheine.go) nimmt mehr.
func (h *Handler) workActionsLimit(ctx context.Context, lang string, k workKind, id string, limit int) []workBriefAction {
	out, err := h.workActionsLimitErr(ctx, lang, k, id, limit)
	if err != nil {
		componentLog("work").Warn().Err(err).Msg("kurzansicht: massnahmen lesen")
	}
	return out
}

// workActionsLimitErr wie workActionsLimit, meldet aber Lesefehler (der Arbeitsschein druckt nie eine unvollständige Liste).
func (h *Handler) workActionsLimitErr(ctx context.Context, lang string, k workKind, id string, limit int) ([]workBriefAction, error) {
	t, ok := workActionTables[k.Key]
	if !ok {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT a.description, CASE WHEN a.origin = 'guest_link' THEN 'Gast (über Link, ohne Anmeldung)' ELSE COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), '') END, a.created_at,
		       COALESCE(a.origin, ''), COALESCE(a.created_by = $3::uuid, false)
		  FROM `+t[0]+` a LEFT JOIN users u ON u.id = a.created_by
		 WHERE a.`+t[1]+` = $1::uuid ORDER BY a.created_at DESC LIMIT $2`, id, limit, pdhSystemUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workBriefAction
	for rows.Next() {
		var a workBriefAction
		var when time.Time
		var origin string
		var system bool
		if err := rows.Scan(&a.Text, &a.Who, &when, &origin, &system); err != nil {
			return nil, err
		}
		if origin == feedOriginSync {
			a.Who = syncWho(lang, a.Who, system)
		}
		a.When, a.At = timeAgo(when), when
		out = append(out, a)
	}
	return out, rows.Err()
}
