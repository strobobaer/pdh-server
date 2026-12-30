package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/tooling"
)

// Werkzeugarchiv im Hintergrund: Schärfauftrag von selbst, sobald genug Werkzeuge einer Art und Abteilung warten
// (tooling_kinds.auto_order_from, Vorgabe aus), und eine Meldung je überfälliger Sendung. Läuft mit StartToolingAlerts.

// toolingAutoItems: wartende Werkzeuge, die ein Auftrag von selbst mitnimmt. Nicht dabei sind Köpfe mit Messern, Messer im Kopf, solche an der Schärfgrenze (darüber
// entscheidet ein Mensch) und solche, die gerade erst ungeschärft zurückkamen oder deren Auftrag gelöscht oder zurückgenommen
// wurde – sonst entstünde derselbe Auftrag sofort wieder. dept: alle Abteilungen des Werkzeugs, damit nichts gemischt wird.
const toolingAutoItems = `SELECT k.id::text AS kind, COALESCE((SELECT string_agg(d.department_id::text, ',' ORDER BY d.department_id) FROM tooling_department d WHERE d.item_id = i.id), '') AS dept,
		i.id::text AS item, COALESCE(l.id::text, '') AS last, k.auto_order_from AS n, COALESCE(k.responsible_to::text, '') AS resp, COALESCE(k.responsible_group_id::text, '') AS grp
	FROM tooling_items i JOIN tooling_kinds k ON k.id = i.kind_id
	LEFT JOIN LATERAL (SELECT e.id, e.action FROM tooling_events e WHERE e.item_id = i.id AND e.undone_at IS NULL AND e.action NOT IN ('create', 'cost') ORDER BY e.seq DESC LIMIT 1) l ON true
	LEFT JOIN LATERAL (SELECT e.action, e.undone_at FROM tooling_events e WHERE e.item_id = i.id AND e.action <> 'cost' ORDER BY e.seq DESC LIMIT 1) z ON true
	WHERE k.auto_order_from IS NOT NULL AND k.active AND k.sharpenable AND i.status = 'waiting'
		AND i.parent_id IS NULL AND NOT EXISTS (SELECT 1 FROM tooling_items x WHERE x.parent_id = i.id) AND NOT EXISTS (SELECT 1 FROM tooling_head_parts x WHERE x.head_id = i.id)
		AND COALESCE(l.action, '') NOT IN ('order_cancel', 'back_blunt') AND NOT (z.undone_at IS NOT NULL AND z.action IN ('sharpen_start', 'send'))
		AND (COALESCE(i.max_sharpenings, k.max_sharpenings) IS NULL OR i.start_sharpenings + i.sharpen_count < COALESCE(i.max_sharpenings, k.max_sharpenings))
		AND (COALESCE(i.min_size, k.min_size) IS NULL OR i.last_size IS NULL OR i.last_size > COALESCE(i.min_size, k.min_size))`

type toolingAutoItem struct {
	Kind, Dept, Item, Last string
	N                      int
	Resp, Group            string
}

func toolingAutoList(ctx context.Context, q tooling.Querier, kind string) ([]toolingAutoItem, error) {
	rows, err := q.Query(ctx, `SELECT * FROM (`+toolingAutoItems+`) x WHERE $1 = '' OR kind = $1 ORDER BY kind, dept, item`, kind)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[toolingAutoItem])
}

// toolingAutoGroups: Gruppen je Art und Abteilung, in denen genug Werkzeuge warten.
func toolingAutoGroups(list []toolingAutoItem) [][]toolingAutoItem {
	var out [][]toolingAutoItem
	for from := 0; from < len(list); {
		to := from
		for to < len(list) && list[to].Kind == list[from].Kind && list[to].Dept == list[from].Dept {
			to++
		}
		if to-from >= list[from].N {
			out = append(out, list[from:min(to, from+500)])
		}
		from = to
	}
	return out
}

// runToolingOrders: beide Läufe; ein Fehler hält die übrigen nicht auf.
func (h *Handler) runToolingOrders(ctx context.Context, now time.Time) error {
	list, err := toolingAutoList(ctx, h.db, "")
	for _, g := range toolingAutoGroups(list) {
		if err := h.toolingAutoOrder(ctx, g, now); err != nil {
			componentLog("werkzeuge").Error().Err(err).Str("art", g[0].Kind).Msg("schärfauftrag von selbst")
		}
	}
	return errors.Join(err, h.toolingOverdue(ctx, now))
}

// toolingAutoOrder legt einen Auftrag an. Rechte der Zuständigen werden vorher geprüft (h.db); unter der Sperre wird alles neu gelesen.
// Hat sich etwas geändert, wartet die Gruppe auf den nächsten Lauf.
func (h *Handler) toolingAutoOrder(ctx context.Context, g []toolingAutoItem, now time.Time) error {
	in := tooling.OrderInput{At: now, By: pdhSystemUserID, Auto: true}
	basis := toolingBasis{}
	for _, x := range g {
		in.Items = append(in.Items, tooling.OrderItem{ID: x.Item, Expect: x.Last})
		basis.items = append(basis.items, x.Item)
	}
	before, err := basis.read(ctx, h.db)
	if err != nil {
		return err
	}
	who := tooling.UseState{Resp: g[0].Resp, Group: g[0].Group}
	people, err := toolingPeople(ctx, h.db, who)
	if err != nil {
		return err
	}
	all := len(people) > 0
	for _, uid := range people {
		r, ok := h.toolingAsUser(ctx, uid)
		all = all && ok && !slices.ContainsFunc(basis.items, func(id string) bool { return !h.toolingCan(r, permToolingView, id) })
	}
	task := toolingTask{By: pdhSystemUserID, Due: h.toolingDefaultDue(ctx, now)}
	if all { // sonst bliebe die Aufgabe bei jemandem, der den Auftrag nicht vollständig sieht
		if task.Group = who.Group; slices.Contains(people, who.Resp) {
			task.People = []string{who.Resp}
		}
	}
	var id string
	var change assignees.Change
	err = h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
		if err := basis.lock(ctx, tx); err != nil {
			return err
		}
		if now, err := basis.read(ctx, tx); err != nil || now != before {
			return err
		}
		// Einstellung der Art festhalten: Wird die Automatik gerade abgeschaltet, gilt das schon
		if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_kinds WHERE id = $1::uuid FOR SHARE`, g[0].Kind); err != nil {
			return err
		}
		fresh, err := toolingAutoList(ctx, tx, g[0].Kind)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(toolingAutoGroups(fresh), func(x []toolingAutoItem) bool { return slices.Equal(x, g) }) {
			return nil
		}
		if now, err := toolingPeople(ctx, tx, who); err != nil || !slices.Equal(now, people) {
			return err
		}
		if task.OrderID, task.Number, err = tooling.CreateOrder(ctx, tx, in); err != nil {
			return err
		}
		if task.Kinds, err = toolingKindsOf(ctx, tx, basis.items); err != nil {
			return err
		}
		id, change, err = toolingOrderTask(ctx, tx, task)
		return err
	})
	if err == nil && id != "" {
		assignees.Notify(ctx, assignees.Task, id, change, pdhSystemUserID)
	}
	return err
}

// toolingOverdueSQL: Sendungen über dem erwarteten Tag, für diesen Tag noch nicht gemeldet.
const toolingOverdueSQL = `o.external AND o.cancelled_at IS NULL AND o.expected_on < $1::date AND o.overdue_for IS DISTINCT FROM o.expected_on
	AND EXISTS (SELECT 1 FROM tooling_order_items x WHERE x.order_id = o.id AND x.result = 'open')`

// toolingOverdue meldet jede überfällige Sendung einmal je erwartetem Tag an die Person, die sie verschickt hat.
func (h *Handler) toolingOverdue(ctx context.Context, now time.Time) error {
	today := now.In(workLocation).Format(dayISO)
	rows, err := h.db.Query(ctx, `SELECT o.id::text, u.id::text FROM tooling_orders o JOIN users u ON u.id = o.created_by AND u.active AND NOT u.is_bot
		WHERE `+toolingOverdueSQL+` ORDER BY o.id`, today)
	if err != nil {
		return err
	}
	type due struct{ Order, User string }
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		return err
	}
	for _, x := range list {
		r, ok := h.toolingAsUser(ctx, x.User)
		if !ok {
			continue
		}
		if err := h.toolingOverdueOne(r, x.Order, x.User, today); err != nil {
			componentLog("werkzeuge").Error().Err(err).Str("sendung", x.Order).Msg("überfällige sendung")
		}
	}
	return nil
}

func (h *Handler) toolingOverdueOne(r *http.Request, order, uid, today string) error {
	ctx := r.Context()
	o, _, err := h.toolingOrderFor(r, order)
	if err != nil || o == nil { // sieht kein Werkzeug (mehr) davon: Der Merker bleibt frei
		return err
	}
	body := "Rückkehr vom Schärfen überfällig: " + joinSub(o.Number, o.Kinds(), o.Partner, "erwartet am "+o.Expected()) + "\n" + o.URL()
	var conv, msg string
	err = h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE tooling_orders o SET overdue_for = expected_on WHERE o.id = $2::uuid AND o.expected_on = $3::date AND `+toolingOverdueSQL, today, order, dayText(o.ExpectedOn))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if conv, err = chatDirectIn(ctx, tx, pdhSystemUserID, uid); err != nil {
			return err
		}
		msg, err = chatInsertIn(ctx, tx, conv, pdhSystemUserID, body)
		return err
	})
	if err != nil || msg == "" {
		return err
	}
	h.chatDeliver(ctx, conv, msg, pdhSystemUserID, body)
	h.mailSystemNotify(ctx, []string{uid}, body)
	return nil
}
