package web

// „Verschobene Fälligkeiten“ für die Arten außerhalb der Vorgänge: Sicht und Bearbeiten-Recht jeweils wie beim
// Datensatz selbst. Was in der Antwort fehlt, sieht die Person nicht.

import (
	"context"
	"net/http"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/inventory"
)

type dueItem struct {
	Title, URL string
	CanEdit    bool
}

// dueScan: je Zeile Kennung, Titel und bis zu zwei weitere Angaben an add.
func (h *Handler) dueScan(ctx context.Context, add func(id, title, a, b string), sql string, args ...any) error {
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	type line struct{ id, title, a, b string }
	var list []line // erst lesen: die Prüfung je Zeile braucht eine eigene Verbindung
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.id, &l.title, &l.a, &l.b); err != nil {
			rows.Close()
			return err
		}
		list = append(list, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, l := range list {
		add(l.id, l.title, l.a, l.b)
	}
	return nil
}

// dueItems: die sichtbaren unter den Datensätzen ids.
func (h *Handler) dueItems(r *http.Request, refType string, ids []string) (map[string]dueItem, error) {
	out := map[string]dueItem{}
	if h.db == nil || getUser(r) == nil || len(ids) == 0 {
		return out, nil
	}
	ctx := r.Context()
	switch refType {
	case duedate.Obligation:
		cond, args, ok := h.obligationSight(r, "o", 1)
		if !ok {
			return out, nil
		}
		rights := map[string]func(string) obligationRights{}
		err := h.dueScan(ctx, func(id, title, infra, kind string) {
			fn := rights[infra]
			if fn == nil {
				fn = h.obligationRightsFn(r, infra)
				rights[infra] = fn
			}
			out[id] = dueItem{Title: title, URL: "/infrastructure/" + infra + "?tab=checks", CanEdit: fn(kind).Edit}
		}, `SELECT o.id::text, o.title || ' – ' || i.name, o.infrastructure_id::text, o.kind FROM infra_obligations o
			JOIN infrastructure i ON i.id = o.infrastructure_id WHERE o.id = ANY($1::uuid[]) AND `+cond, append([]any{ids}, args...)...)
		return out, err
	case duedate.Gauge:
		err := h.dueScan(ctx, func(id, title, _, _ string) {
			if h.gaugeCan(r, permGaugesView, id) {
				out[id] = dueItem{Title: title, URL: "/gauges/" + id, CanEdit: h.gaugeCan(r, permGaugesEdit, id)}
			}
		}, `SELECT id::text, number || ' ' || name, '', '' FROM gauges WHERE id = ANY($1::uuid[])`, ids)
		return out, err
	case duedate.Tooling: // an der Anlage der Einsatzstelle; der Termin selbst ist gerechnet
		can := h.toolingInfraCheck(r, permToolingView)
		err := h.dueScan(ctx, func(id, place, infra, stelle string) {
			if can(infra) {
				out[id] = dueItem{Title: place, URL: toolingPlacesURL + "/" + stelle}
			}
		}, `SELECT u.id::text, i.name || ' – ' || p.name, u.infrastructure_id::text, p.id::text FROM tooling_uses u
			JOIN tooling_places p ON p.id = u.place_id JOIN infrastructure i ON i.id = u.infrastructure_id WHERE u.id = ANY($1::uuid[])`, ids)
		return out, err
	case duedate.ToolingReturn:
		return h.toolingReturnItems(r, ids)
	case duedate.LegalDuty:
		sight, err := h.companySightFor(r)
		if err != nil {
			return out, err
		}
		cond, args := sight.company("ld", 2)
		err = h.dueScan(ctx, func(id, title, dept, _ string) {
			out[id] = dueItem{Title: title, URL: companyURL + "/" + id, CanEdit: h.mayEditCompany(r, dept)}
		}, `SELECT ld.id::text, ld.title, COALESCE(ld.department_id::text, ''), '' FROM legal_duties ld WHERE ld.id = ANY($1::uuid[]) AND `+cond, append([]any{ids}, args...)...)
		return out, err
	case duedate.LabOrder:
		err := h.dueScan(ctx, func(id, title, _, _ string) {
			if h.labCan(r, permLabView, id) {
				out[id] = dueItem{Title: title, URL: "/lab/" + id, CanEdit: h.labCan(r, permLabTest, id)}
			}
		}, `SELECT id::text, number || ' ' || title, '', '' FROM lab_orders WHERE id = ANY($1::uuid[])`, ids)
		return out, err
	case duedate.Loan:
		rows, err := h.bmLoanRows(r, inventory.BMLoanFilter{})
		if err != nil {
			return out, err
		}
		want := map[string]bool{}
		for _, id := range ids {
			want[id] = true
		}
		for _, l := range rows {
			if want[l.Movement] {
				out[l.Movement] = dueItem{Title: l.Number + " " + l.Name + " – " + l.Person, URL: "/bm?tab=geliehen&lot=" + l.Movement, CanEdit: l.CanDecide}
			}
		}
		return out, nil
	case duedate.Milestone:
		err := h.dueScan(ctx, func(id, title, project, _ string) {
			if h.canViewRec(r, "project", project) {
				out[id] = dueItem{Title: title, URL: "/projects/" + project + "?tab=milestones", CanEdit: h.mayEditMilestones(r, project)}
			}
		}, `SELECT m.id::text, m.name || ' – ' || p.name, m.project_id::text, '' FROM project_milestones m
			JOIN projects p ON p.id = m.project_id WHERE m.id = ANY($1::uuid[])`, ids)
		return out, err
	case duedate.KVP, duedate.KVPFeedback, duedate.KVPAction:
		sql := `SELECT id::text, title, id::text, '' FROM kvp_ideas WHERE id = ANY($1::uuid[])`
		if refType == duedate.KVPAction {
			sql = `SELECT id::text, left(description, 120), idea_id::text, '' FROM kvp_actions WHERE id = ANY($1::uuid[])`
		}
		var firstErr error
		err := h.dueScan(ctx, func(id, title, idea, _ string) {
			if !h.canViewRec(r, "kvp", idea) {
				return
			}
			k, err := h.loadKVP(ctx, idea)
			if err != nil {
				firstErr = err
				return
			}
			out[id] = dueItem{Title: k.Code() + " " + title, URL: "/kvp/" + idea + "?tab=pdca", CanEdit: h.canWorkKVP(r, k)}
		}, sql, ids)
		if err == nil {
			err = firstErr
		}
		return out, err
	case duedate.Document:
		if !h.canMSView(r) {
			return out, nil
		}
		edit := h.canMSEdit(r) || h.canMSManage(r)
		err := h.dueScan(ctx, func(id, title, _, _ string) {
			out[id] = dueItem{Title: title, URL: "/ms/" + id, CanEdit: edit}
		}, `SELECT id::text, doc_no || ' ' || title, '', '' FROM ms_documents WHERE id = ANY($1::uuid[])`, ids)
		return out, err
	}
	return out, nil
}
