package web

import (
	"context"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"
)

// Widget „Offene Vorgänge“ der Startseite: Ansicht Tabelle (Vorgabe), Kacheln oder Board. Alle drei
// zeichnen dieselbe Liste (Dashboard → scopeGantt) mit denselben Filtern (web/static/ui/pdh-open-items.js).
// Die Wahl steht je Person in users.ui_areas (Schlüssel vgview); "" = Tabelle.

const (
	openViewTable = "table"
	openViewTiles = "tiles"
	openViewBoard = "board"
)

// openView: gültige Ansicht, alles Unbekannte ist die Tabelle.
func openView(v string) string {
	if v == openViewTiles || v == openViewBoard {
		return v
	}
	return openViewTable
}

// openViewData: Daten des Widgets – gewählte Ansicht und ob Erledigte mitgezeigt werden.
type openViewData struct {
	View string
	Done bool
}

func loadOpenView(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	p := h.ownAreaPrefs(ctx, uid)
	return openViewData{View: openView(p.OpenView), Done: p.OpenDone}, nil
}

// setOwnOpenDone: merkt nur den Schalter „Erledigte“; alles andere in ui_areas bleibt.
func (h *Handler) setOwnOpenDone(ctx context.Context, uid string, done bool) error {
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.OpenDone = done
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	if !done {
		_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'vgdone', '{}'::jsonb) WHERE id = $1::uuid`, uid)
		return err
	}
	_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{vgdone}', 'true'::jsonb) WHERE id = $1::uuid`, uid)
	return err
}

// setOwnOpenView: merkt nur diesen Schlüssel; alles andere in ui_areas bleibt.
func (h *Handler) setOwnOpenView(ctx context.Context, uid, view string) error {
	if view = openView(view); view == openViewTable {
		view = ""
	}
	if h.db == nil { // nur Tests ohne Datenbank
		p := h.ownAreaPrefs(ctx, uid)
		p.OpenView = view
		return h.setOwnAreaPrefs(ctx, uid, p)
	}
	if view == "" {
		_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = NULLIF(COALESCE(ui_areas, '{}'::jsonb) - 'vgview', '{}'::jsonb) WHERE id = $1::uuid`, uid)
		return err
	}
	_, err := h.db.Exec(ctx, `UPDATE users SET ui_areas = jsonb_set(COALESCE(ui_areas, '{}'::jsonb), '{vgview}', to_jsonb($2::text)) WHERE id = $1::uuid`, uid, view)
	return err
}

// DashboardViewSaveWeb: POST /dashboard/view (view=table|tiles|board oder done=1|0).
func (h *Handler) DashboardViewSaveWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if u.ID == "" {
		http.Error(w, "nicht möglich", http.StatusForbidden)
		return
	}
	if u.IsSystemUser { // Gerätekonto: Umschalten gilt nur für die offene Seite
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var err error
	if r.FormValue("done") != "" {
		err = h.setOwnOpenDone(r.Context(), u.ID, r.FormValue("done") == "1")
	} else {
		err = h.setOwnOpenView(r.Context(), u.ID, r.FormValue("view"))
	}
	if err != nil {
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openItemDetails ergänzt Priorität, Ersteller, Zuständige und Status für die Kacheln (auch für die
// Erledigten der letzten 14 Tage) und merkt, welche erledigten schon archiviert sind. Es kommen
// keine Vorgänge dazu: gefragt wird nur nach Kennungen, die die Sicht schon durchgelassen hat.
func (h *Handler) openItemDetails(ctx context.Context, scope *deptScope, items []GanttItem) {
	at := map[string]int{}
	var ids []string
	for i, it := range items {
		if it.IsUpcoming || it.IsPlanned {
			continue
		}
		at[it.RefType+":"+it.ID] = i
		ids = append(ids, it.ID)
	}
	if h.db == nil || len(ids) == 0 {
		return
	}
	h.markArchivedDone(ctx, scope, items, ids)
	marks, late := h.waitMarks(ctx, ids), h.maintLate(ctx, ids)
	for i := range items {
		items[i].Late = late[items[i].ID] && !items[i].IsPlanned
		if until, ok := marks[items[i].ID]; ok && !items[i].IsPlanned {
			items[i].Wait, items[i].WaitDue = waitBadge(ctxLang(ctx), until, time.Now())
		}
	}
	rows, err := h.db.Query(ctx, `SELECT item.id, item.ref_type, item.status, COALESCE(item.priority, ''), item.assignee, item.creator
		FROM (`+boardItemUnion("f.id = ANY($1::uuid[])", "t.id = ANY($1::uuid[])", "m.id = ANY($1::uuid[])", "t.id = ANY($1::uuid[])")+`) item`, ids)
	if err != nil {
		log.Error().Err(err).Msg("startseite: angaben zu offenen vorgängen")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind, status, prio, assignee, creator string
		if err := rows.Scan(&id, &kind, &status, &prio, &assignee, &creator); err != nil {
			log.Error().Err(err).Msg("startseite: angaben zu offenen vorgängen lesen")
			return
		}
		if i, ok := at[kind+":"+id]; ok {
			items[i].StatusKey, items[i].StatusText = status, globalStatusLabel(status)
			// Wartung „open“ heißt wie im Arbeitsbereich „Anstehend“
			if kind == "maintenance" && status == "open" {
				items[i].StatusText = "Anstehend"
			}
			items[i].Priority = severityWord(prio)
			items[i].Assignee, items[i].Creator = assignee, creator
		}
	}
	if err := rows.Err(); err != nil {
		log.Error().Err(err).Msg("startseite: angaben zu offenen vorgängen lesen")
	}
}

// markArchivedDone: erledigte Vorgänge gelten als archiviert (und bleiben im Widget weg), bis die Abfrage
// sie mit derselben Sichtregel wie die Liste als nicht archiviert bestätigt – bei einem Fehler zeigt
// „Erledigte“ also lieber zu wenig als zu viel.
func (h *Handler) markArchivedDone(ctx context.Context, scope *deptScope, items []GanttItem, ids []string) {
	args, n := []any{ids}, 1
	sight := func(kind string) string { // dieselbe Sichtregel wie die Liste (Abteilung, Bau-Sperre)
		cond, a := sightSQL(scope, kind, "r", n)
		args, n = append(args, a...), n+len(a)
		return cond
	}
	q := `SELECT 'fault:' || r.id FROM faults r WHERE r.id = ANY($1::uuid[]) AND r.archived_at IS NULL` + sight("fault")
	q += ` UNION ALL SELECT 'ticket:' || r.id FROM tickets r WHERE r.id = ANY($1::uuid[]) AND r.archived_at IS NULL` + sight("ticket")
	q += ` UNION ALL SELECT 'maintenance:' || r.id FROM maintenance_tasks r WHERE r.id = ANY($1::uuid[]) AND r.archived_at IS NULL` + sight("maintenance")
	q += ` UNION ALL SELECT 'task:' || r.id FROM tasks r WHERE r.id = ANY($1::uuid[]) AND r.archived_at IS NULL` + sight("task")
	for i := range items {
		if items[i].IsDone {
			items[i].Archived = true
		}
	}
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		log.Error().Err(err).Msg("startseite: archivierte vorgänge")
		return
	}
	defer rows.Close()
	live := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			log.Error().Err(err).Msg("startseite: archivierte vorgänge lesen")
			return
		}
		live[k] = true
	}
	if err := rows.Err(); err != nil {
		log.Error().Err(err).Msg("startseite: archivierte vorgänge lesen")
		return
	}
	for i := range items {
		if live[items[i].RefType+":"+items[i].ID] {
			items[i].Archived = false
		}
	}
}
