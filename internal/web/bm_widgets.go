package web

import (
	"context"
	"fmt"

	"pdh/internal/modules/inventory"
)

// Dashboard-Widgets zu den Leihen (0.82.413). Ohne eigenes Recht: die Sicht läuft wie im Reiter
// „Geliehen“ allein über die Zeilen (bmLoanRows: eigene, Ausgabestellen mit Recht, Entscheidende).

// bmWidgetLoans: die offenen Leihen, die die Person sehen darf, fällige zuerst.
func (h *Handler) bmWidgetLoans(ctx context.Context, uid string) ([]bmLoanRow, error) {
	r, err := h.areaRequest(ctx, uid, "")
	if r == nil || err != nil {
		return nil, err
	}
	return h.bmLoanRows(r, inventory.BMLoanFilter{})
}

func loadStatLoans(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, err := h.bmWidgetLoans(ctx, uid)
	if err != nil {
		return nil, err
	}
	due := 0
	for _, x := range rows {
		if x.Overdue {
			due++
		}
	}
	d := statData{Value: fmt.Sprint(len(rows)), Sub: fmt.Sprintf(tr(ctxLang(ctx), "%d überfällig"), due), Color: "blue", URL: "/bm?tab=geliehen", Alert: due > 0}
	if due > 0 {
		d.Color = "red"
	}
	return d, nil
}

func loadListLoans(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, err := h.bmWidgetLoans(ctx, uid)
	if err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	var out []listItem
	for _, x := range rows[:min(len(rows), widgetRows)] {
		due := ""
		if x.Due != "" {
			due = tr(lang, "bis") + " " + x.Due
		}
		it := listItem{Icon: "ti-hand-grab", Title: joinSub(x.Number, x.Name), Sub: joinSub(x.Person, x.Qty+" "+x.Unit, due),
			URL: "/bm?tab=geliehen&lot=" + x.Movement}
		if x.Overdue {
			it.Badge, it.BadgeClass = tr(lang, "überfällig"), "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}

// Widgets „Betriebsmittel-Bestellungen“ (0.82.455): Sicht wie im Reiter „Bestellungen“.

func (h *Handler) bmWidgetOrders(ctx context.Context, uid string) ([]bmOrderRow, error) {
	r, err := h.areaRequest(ctx, uid, "")
	if r == nil || err != nil {
		return nil, err
	}
	return h.bmOrders(r, "", false)
}

func loadStatBMOrders(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, err := h.bmWidgetOrders(ctx, uid)
	if err != nil {
		return nil, err
	}
	pending, todo := 0, false
	for _, x := range rows {
		if x.Status == inventory.BMOrderPending {
			pending++
		}
		todo = todo || x.CanApprove || x.CanBook
	}
	d := statData{Value: fmt.Sprint(len(rows)), Sub: fmt.Sprintf(tr(ctxLang(ctx), "%d warten auf Freigabe"), pending), Color: "blue", URL: "/bm?tab=bestellungen", Alert: todo}
	if todo {
		d.Color = "amber"
	}
	return d, nil
}

func loadListBMOrders(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, err := h.bmWidgetOrders(ctx, uid)
	if err != nil {
		return nil, err
	}
	var out []listItem
	for _, x := range rows[:min(len(rows), widgetRows)] {
		it := listItem{Icon: "ti-truck-delivery", Title: x.TargetPath, Sub: joinSub(x.Summary(), x.At),
			URL: "/bm?tab=bestellungen", Badge: x.StatusText, BadgeClass: "b-blue"}
		if x.Status == inventory.BMOrderPending {
			it.BadgeClass = "b-amber"
		}
		out = append(out, it)
	}
	return out, nil
}
