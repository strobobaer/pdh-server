package web

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Widget „Lageplan“: nur mit dem Ansehen (oder Bearbeiten) der Anlagen.
func TestSitePlanWidget(t *testing.T) {
	d, ok := widgetDef("site_plan")
	if !ok || d.Name != "Lageplan" || !d.Single {
		t.Fatalf("Widget: %v %+v", ok, d)
	}
	h := sfHandler()
	h.tmpl = loadTestTemplates(t)
	wb := widgetBoard{Key: "x", Base: "/x", Categories: widgetCategories, Defs: widgetDefs,
		Load: func(*Handler, context.Context, string) []WidgetInstance {
			return []WidgetInstance{{ID: "s", Type: "site_plan", Size: 2}}
		}}
	for _, c := range []struct {
		rights []string
		want   bool
	}{{nil, false}, {[]string{"faults.view"}, false}, {[]string{"infrastructure.view"}, true}, {[]string{"infrastructure.edit"}, true}} {
		can := func(perm string) bool {
			return widgetPermOK(perm, func(p string) bool { return slices.Contains(c.rights, p) })
		}
		r := sfReq("/x/w/s")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", "s")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		views, cat, _ := h.widgetViewsFor(r, wb, can)
		inCat := false
		for _, g := range cat {
			for _, x := range g.Items {
				inCat = inCat || x.Type == "site_plan"
			}
		}
		w := httptest.NewRecorder()
		h.widgetFragment(w, r, wb, can)
		body := w.Body.String()
		if inCat != c.want || (len(views) == 1) != c.want || strings.Contains(body, "data-siteplan-widget") != c.want {
			t.Errorf("%v: Katalog %v, Kacheln %d, Inhalt %s", c.rights, inCat, len(views), body)
		}
	}
}
