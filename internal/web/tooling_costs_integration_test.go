//go:build integration

package web

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func (e *tlEnv) costSeen(event string) string {
	return e.str(`SELECT COALESCE((SELECT id::text FROM tooling_events WHERE cost_for = $1::uuid ORDER BY seq DESC LIMIT 1), '')`, event)
}

func (e *tlEnv) costForm(f url.Values, events ...string) url.Values {
	for _, ev := range events {
		f.Set("seen_"+ev, e.costSeen(ev))
		if !f.Has("cost_" + ev) {
			f.Set("cost_"+ev, "")
		}
	}
	return f
}

// Die Rechnung kommt nach der Rückkehr: Gesamtbetrag an der Sendung, Korrektur in der Akte. Sehen und ändern darf es nur,
// wer am Werkzeug schärfen oder bearbeiten darf; Zustand und letzter Schritt bleiben.
func TestToolingCostsLater(t *testing.T) {
	e := newTLEnv(t)
	t1, t2 := e.tool("Band eins ", e.dA, ""), e.tool("Band zwei ", e.dA, "")
	svc := e.service("Schärferei ")
	uid, view := e.sharpener("tlcost"), e.newFrameUser("tlcostview", "tooling.view@"+e.dA)
	edit := e.newFrameUser("tlcostedit", "tooling.view@"+e.dA, "tooling.edit@"+e.dA)
	o := e.orderOK(uid, "versand", "c1", url.Values{"service_id": {svc}}, t1, t2)
	wantBody(t, "offene Sendung", e.get(uid, toolingOrdersURL+"/"+o), nil, []string{`id="kosten"`})
	wantCode(t, "Rückkehr", e.result(uid, o, "c2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + t2: {"blunt"}, "note_" + t2: {"gerissen"}}, t1, t2), 303)
	e1, e2 := e.last(t1), e.last(t2)
	page := toolingOrdersURL + "/" + o
	wantBody(t, "Sendung", e.get(uid, page), []string{`id="kosten"`, `name="cost_total"`}, nil)
	for _, path := range []string{page, "/werkzeuge/" + t1 + "?tab=sharpen"} {
		wantBody(t, "nur Ansehen "+path, e.get(view, path), nil, []string{`id="kosten"`})
	}
	missing := func(who string) string { return tlWidget(t, e, loadListToolingCosts, who) }
	number := e.str(`SELECT number FROM tooling_orders WHERE id = $1::uuid`, o)
	wantBody(t, "Widget", missing(uid), []string{number, "2 Beträge fehlen", page + "?kosten=1"}, nil)
	wantBody(t, "Widget, nur Ansehen", missing(view), nil, []string{number})
	wantCode(t, "ohne Recht", e.do("POST", page+"/kosten", view, e.costForm(url.Values{"cost_total": {"5"}}, e1)), 403)
	wantCode(t, "ohne Recht, Akte", e.do("POST", "/werkzeuge/"+t1+"/kosten", view, e.costForm(url.Values{"cost_" + e1: {"5"}}, e1)), 403)

	w := e.do("POST", page+"/kosten", uid, e.costForm(url.Values{"cost_total": {"abc"}}, e1, e2))
	wantCode(t, "keine Zahl", w, 422)
	wantBody(t, "Eingabe bleibt", w.Body.String(), []string{`value="abc"`, `id="kosten" style="margin-top:var(--sp-3)" open`}, nil)
	total := e.costForm(url.Values{"cost_total": {"25,01"}, "cost_note": {"Rechnung 4711"}, "once": {"c3" + e.sfx}}, e1, e2)
	wantCode(t, "Gesamtbetrag", e.do("POST", page+"/kosten", uid, total), 303)
	if got := e.str(`SELECT string_agg(cost::text, ' ' ORDER BY cost) FROM tooling_events WHERE id = ANY($1::uuid[])`, []string{e1, e2}); got != "12.50 12.51" {
		t.Fatalf("Beträge %s", got)
	}
	wantCode(t, "Doppelklick", e.do("POST", page+"/kosten", uid, total), 303)
	wantBody(t, "Widget nach dem Nachtrag", missing(uid), nil, []string{number})
	wantBody(t, "Summe", e.get(uid, page), []string{"25,01 €"}, nil)

	path := "/werkzeuge/" + t1 + "/kosten"
	stale := url.Values{"cost_" + e1: {"99"}, "alt_" + e1: {""}, "seen_" + e1: {""}}
	wantCode(t, "alter Stand", e.do("POST", path, edit, stale), 422)
	wantCode(t, "Korrektur", e.do("POST", path, edit, e.costForm(url.Values{"cost_" + e1: {"10"}}, e1)), 303)
	wantBody(t, "Akte", e.get(uid, "/werkzeuge/"+t1+"?tab=sharpen"), []string{"10,00", "nachgetragen"}, []string{"12,51"})
	wantBody(t, "Verlauf", e.get(uid, "/werkzeuge/"+t1), []string{"Kosten nachgetragen", "Rechnung 4711", "10,00 €"}, nil)
	wantBody(t, "Verlauf ohne Kostenrecht", e.get(view, "/werkzeuge/"+t1), nil, []string{"Kosten nachgetragen", "Rechnung 4711", "10,00"})
	if e.last(t1) != e1 || e.status(t1) != "stock" || e.status(t2) != "waiting" {
		t.Fatal("Der Nachtrag hat den Zustand geändert")
	}

	// Zurücknehmen nimmt den Nachtrag mit
	if l := e.step(uid, t1, "zurueck", url.Values{"event": {e1}, "note": {"Irrtum"}}).Header().Get("Location"); strings.Contains(l, "fehler=") {
		t.Fatal(l)
	}
	if n := e.str(`SELECT COUNT(*)::text FROM tooling_events WHERE item_id = $1::uuid AND cost IS NOT NULL AND undone_at IS NULL`, t1); n != "0" {
		t.Fatalf("%s gültige Beträge", n)
	}
	wantCode(t, "zurückgenommen", e.do("POST", path, uid, url.Values{"cost_" + e1: {"5"}, "seen_" + e1: {e.costSeen(e1)}}), 422)
}

func tlWidget(t *testing.T, e *tlEnv, load func(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error), who string) string {
	t.Helper()
	v, err := load(e.h, e.req("GET", "/", who, nil).Context(), who, WidgetInstance{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%+v", v)
}
