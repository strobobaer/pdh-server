//go:build integration

package web

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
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
	wantCode(t, "alter Stand", e.do("POST", path, edit, stale), 409)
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
	wantCode(t, "zurückgenommen", e.do("POST", path, uid, url.Values{"cost_" + e1: {"5"}, "seen_" + e1: {e.costSeen(e1)}}), 409)
}

// costsOf: gespeicherte Beträge in der Reihenfolge der Ergebnisse, „-“ = unbekannt.
func (e *tlEnv) costsOf(events ...string) string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = e.str(`SELECT COALESCE(cost::text, '-') FROM tooling_events WHERE id = $1::uuid`, ev)
	}
	return strings.Join(out, " ")
}

// costPage: das Formular, wie es der Browser nach dem Öffnen der Seite sendet.
func (e *tlEnv) costPage(body string) url.Values {
	f := url.Values{}
	for _, m := range regexp.MustCompile(`name="((?:seen|alt|cost)_[^"]*)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		f.Set(m[1], m[2])
	}
	return f
}

// Der Rechnungsbetrag ist die ganze Rechnung: Die Summe der Werkzeuge ergibt danach genau diesen Betrag oder nichts wird gebucht.
func TestToolingCostsWholeInvoice(t *testing.T) {
	e := newTLEnv(t)
	t1, t2, t3, t4 := e.tool("Band a ", e.dA, ""), e.tool("Band b ", e.dA, ""), e.tool("Band c ", e.dA, ""), e.tool("Band d ", e.dA, "")
	svc, uid := e.service("Schärferei "), e.sharpener("tlwhole")
	o := e.orderOK(uid, "versand", "w1", url.Values{"service_id": {svc}}, t1, t2, t3, t4)
	wantCode(t, "Rückkehr", e.result(uid, o, "w2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + t2: {"sharpened"}, "erg_" + t3: {"sharpened"}}, t1, t2, t3), 303)
	e1, e2, e3 := e.last(t1), e.last(t2), e.last(t3)
	page := toolingOrdersURL + "/" + o
	save := func(set url.Values) *httptest.ResponseRecorder {
		f := e.costPage(e.get(uid, page))
		for k, v := range set {
			f[k] = v
		}
		return e.do("POST", page+"/kosten", uid, f)
	}
	wantCode(t, "Einzelbetrag", save(url.Values{"cost_" + e1: {"30"}}), 303)
	wantCode(t, "Rest", save(url.Values{"cost_total": {"100,01"}}), 303)
	if got := e.costsOf(e1, e2, e3); got != "30.00 35.01 35.00" && got != "30.00 35.00 35.01" {
		t.Fatalf("Rest falsch verteilt: %s", got)
	}
	w := save(url.Values{"cost_total": {"200"}})
	wantCode(t, "kein Werkzeug ohne Betrag", w, 422)
	wantBody(t, "kein Werkzeug ohne Betrag", w.Body.String(), []string{"Jedes Werkzeug hat schon einen Betrag", `data-field="cost_total"`}, nil)
	before := e.costsOf(e1, e2, e3)
	w = save(url.Values{"cost_total": {"50"}, "cost_" + e3: {""}})
	wantCode(t, "Rest unter 0", w, 422)
	wantBody(t, "Rest unter 0", w.Body.String(), []string{"mehr als der Rechnungsbetrag", `data-field="cost_total"`}, nil)
	if got := e.costsOf(e1, e2, e3); got != before {
		t.Fatalf("trotz Ablehnung gebucht: %s", got)
	}
	wantCode(t, "Einzelbetrag und Gesamtbetrag zusammen", save(url.Values{"cost_total": {"50"}, "cost_" + e1: {"10"}, "cost_" + e2: {""}, "cost_" + e3: {""}}), 303)
	if got := e.costsOf(e1, e2, e3); got != "10.00 20.00 20.00" {
		t.Fatalf("geänderte Zeile zählt nicht mit: %s", got)
	}
	for _, v := range []string{"0,004", "1e5"} {
		wantCode(t, "Betrag "+v, save(url.Values{"cost_" + e1: {v}}), 422)
	}

	// Ändert jemand eine andere Zeile oder kommt ein Werkzeug zurück, gilt die Verteilung nicht mehr
	wantCode(t, "leeren", save(url.Values{"cost_" + e3: {""}}), 303)
	old := e.costPage(e.get(uid, page))
	wantCode(t, "fremde Zeile", save(url.Values{"cost_" + e2: {"25"}}), 303)
	old.Set("cost_total", "50")
	wantCode(t, "Verteilung mit altem Betrag", e.do("POST", page+"/kosten", uid, old), 409)
	old = e.costPage(e.get(uid, page))
	wantCode(t, "viertes zurück", e.result(uid, o, "w3", url.Values{"erg_" + t4: {"sharpened"}}, t4), 303)
	old.Set("cost_total", "50")
	wantCode(t, "Verteilung ohne das vierte", e.do("POST", page+"/kosten", uid, old), 409)
	if got := e.costsOf(e1, e2, e3, e.last(t4)); got != "10.00 25.00 - -" {
		t.Fatalf("gebucht: %s", got)
	}

	// Kostenlos ist nur, was ausdrücklich so eingetragen wird. Nichts mehr zu verteilen: 0,00 hieße „kostenlos“
	for total, want := range map[string]string{"35": "schon ganz verteilt", "35,01": "reicht nicht für jedes Werkzeug"} {
		w = save(url.Values{"cost_total": {total}})
		wantCode(t, "Rechnung "+total, w, 422)
		wantBody(t, "Rechnung "+total, w.Body.String(), []string{want, `data-field="cost_total"`}, nil)
	}
	if got := e.costsOf(e3, e.last(t4)); got != "- -" {
		t.Fatalf("mit 0 gefüllt: %s", got)
	}
}

// Auch ein Rechnungsbetrag 0 macht aus unbekannten Kosten keine kostenlosen; 0 je Werkzeug bleibt möglich.
func TestToolingCostsWholeZero(t *testing.T) {
	e := newTLEnv(t)
	t1, t2 := e.tool("Band a ", e.dA, ""), e.tool("Band b ", e.dA, "")
	svc, uid := e.service("Schärferei "), e.sharpener("tlzero")
	o := e.orderOK(uid, "versand", "z1", url.Values{"service_id": {svc}}, t1, t2)
	wantCode(t, "Rückkehr", e.result(uid, o, "z2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + t2: {"sharpened"}}, t1, t2), 303)
	e1, e2, page := e.last(t1), e.last(t2), toolingOrdersURL+"/"+o
	f := e.costPage(e.get(uid, page))
	f.Set("cost_total", "0")
	w := e.do("POST", page+"/kosten", uid, f)
	wantCode(t, "Rechnung 0", w, 422)
	wantBody(t, "Rechnung 0", w.Body.String(), []string{"0 heißt kostenlos", `data-field="cost_total"`}, nil)
	if got := e.costsOf(e1, e2); got != "- -" {
		t.Fatalf("mit 0 gefüllt: %s", got)
	}
	f = e.costPage(e.get(uid, page))
	f.Set("cost_"+e1, "0")
	wantCode(t, "0 am Werkzeug", e.do("POST", page+"/kosten", uid, f), 303)
	if got := e.costsOf(e1, e2); got != "0.00 -" {
		t.Fatalf("0 am Werkzeug: %s", got)
	}
}

// costStamp: Kostenstand aus dem gezeigten Rückkehrformular.
func costStamp(body string) string {
	if m := regexp.MustCompile(`name="kostenstand" value="([^"]*)"`).FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

// Zwei offene Rückkehrformulare, eine Rechnung: Der zweite Betrag wird erst gebucht, wenn die Person den ersten gesehen hat.
func TestToolingReturnCostStale(t *testing.T) {
	e := newTLEnv(t)
	t1, t2, t3, t4, t5 := e.tool("Band a ", e.dA, ""), e.tool("Band b ", e.dA, ""), e.tool("Band c ", e.dA, ""), e.tool("Band d ", e.dA, ""), e.tool("Band e ", e.dA, "")
	hidden := e.tool("Band geheim ", e.dB, "")
	svc, uid, other, boss := e.service("Schärferei "), e.sharpener("tlstale"), e.sharpener("tlstale2"), e.newFrameUser("tlstaleboss", "tooling.view", "tooling.sharpen")
	o := e.orderOK(uid, "versand", "s1", url.Values{"service_id": {svc}}, t1, t2, t3, t4, t5)
	page := toolingOrdersURL + "/" + o
	send := func(who, order, once, tool, stamp, total string) *httptest.ResponseRecorder {
		return e.result(who, order, once, url.Values{"erg_" + tool: {"sharpened"}, "note_" + tool: {"Notiz bleibt"}, "gesamt": {total}, "kostenstand": {stamp}}, tool)
	}
	old := costStamp(e.get(uid, page))
	wantCode(t, "erste Rückkehr", send(other, o, "s2", t1, costStamp(e.get(other, page)), "90"), 303)
	w := send(uid, o, "s3", t2, old, "90")
	wantCode(t, "alter Kostenstand", w, 409)
	wantBody(t, "alter Kostenstand", w.Body.String(), []string{"inzwischen Kosten eingetragen oder geändert", `data-field="gesamt"`, "Schon eingetragen: 90,00 €",
		`name="gesamt" value="90"`, "Notiz bleibt"}, nil)
	if e.status(t2) != "sharpening_ext" {
		t.Fatal("abgelehnt, trotzdem gebucht")
	}
	seen := costStamp(w.Body.String())
	wantCode(t, "ohne Kosten nie ablehnen", send(uid, o, "s4", t3, old, ""), 303)

	// Ein anderer Fehler dazwischen gilt nicht als gesehen
	bad := e.result(uid, o, "s5", url.Values{"erg_" + t2: {"sharpened"}, "size_" + t2: {"abc"}, "gesamt": {"90"}, "kostenstand": {old}}, t2)
	wantCode(t, "Tippfehler", bad, 422)
	wantCode(t, "nach dem Tippfehler", send(uid, o, "s6", t2, costStamp(bad.Body.String()), "90"), 409)

	// Nachtrag und gleichzeitige Rückkehr zählen auch
	wantCode(t, "Hinweis gesehen", send(uid, o, "s7", t2, seen, "10"), 303)
	seen = costStamp(e.get(uid, page))
	e1 := e.last(t1)
	wantCode(t, "Nachtrag", e.do("POST", page+"/kosten", other, e.costForm(url.Values{"cost_" + e1: {"80"}}, e1)), 303)
	wantCode(t, "nach dem Nachtrag", send(uid, o, "s8", t4, seen, "5"), 409)
	seen = costStamp(e.get(uid, page))
	last, shelf, cost := e.last(t5), e.ownShelf(), 7.0
	e.whileHeldTx(func() { w = send(uid, o, "s9", t4, seen, "5") }, func(tx pgx.Tx) error {
		return tooling.Result(e.ctx, tx, tooling.ResultInput{OrderID: o, ItemID: t5, Expect: last, Result: tooling.ResSharpened, StorageID: shelf, Cost: &cost, At: time.Now(), By: other})
	})
	wantCode(t, "gleichzeitig", w, 409)
	seen = costStamp(w.Body.String())
	e.whileHeldTx(func() { w = send(uid, o, "s10", t4, seen, "5") }, func(tx pgx.Tx) error {
		_, err := tooling.SetCosts(e.ctx, tx, []tooling.CostEntry{{ItemID: t1, EventID: e1, Seen: e.costSeen(e1), Cost: &cost}}, "", other)
		return err
	})
	wantCode(t, "gleichzeitiger Nachtrag", w, 409)

	// Teilsicht: neutraler Hinweis, der Stand verrät nichts
	t6 := e.tool("Band f ", e.dA, "")
	p := e.orderOK(boss, "versand", "s11", url.Values{"service_id": {svc}}, t6, hidden)
	page = toolingOrdersURL + "/" + p
	old = costStamp(e.get(uid, page))
	wantCode(t, "geheimes zurück", e.result(boss, p, "s12", url.Values{"erg_" + hidden: {"sharpened"}, "cost_" + hidden: {"77,77"}}, hidden), 303)
	w = send(uid, p, "s13", t6, old, "90")
	wantCode(t, "Teilsicht", w, 409)
	wantBody(t, "Teilsicht", w.Body.String(), []string{"inzwischen Kosten eingetragen oder geändert", "Schon eingetragene Kosten bleiben, dieser Betrag kommt dazu."},
		[]string{"77,77", "Band geheim", "Schon eingetragen:", e.last(hidden)})
	wantCode(t, "Teilsicht, Hinweis gesehen", send(uid, p, "s14", t6, costStamp(w.Body.String()), "90"), 303)
}

// Das gezeigte Ergebnis ist weggefallen oder ein weiteres Werkzeug kommt genau beim Buchen zurück: Die Verteilung gilt nicht mehr.
func TestToolingCostsWholeRace(t *testing.T) {
	e := newTLEnv(t)
	t1, t2, t3 := e.tool("Band a ", e.dA, ""), e.tool("Band b ", e.dA, ""), e.tool("Band c ", e.dA, "")
	svc, uid := e.service("Schärferei "), e.sharpener("tlrace")
	o := e.orderOK(uid, "versand", "q1", url.Values{"service_id": {svc}}, t1, t2, t3)
	wantCode(t, "Rückkehr", e.result(uid, o, "q2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + t2: {"sharpened"}, "cost_" + t1: {"30"}}, t1, t2), 303)
	e1, e2, page := e.last(t1), e.last(t2), toolingOrdersURL+"/"+o

	f := e.costPage(e.get(uid, page))
	f.Set("cost_total", "100")
	var w *httptest.ResponseRecorder
	last, shelf := e.last(t3), e.ownShelf()
	e.whileHeldTx(func() { w = e.do("POST", page+"/kosten", uid, f) }, func(tx pgx.Tx) error {
		if err := tooling.Result(e.ctx, tx, tooling.ResultInput{OrderID: o, ItemID: t3, Expect: last, Result: tooling.ResSharpened, StorageID: shelf, At: time.Now(), By: uid}); err != nil {
			return err
		}
		_, err := tx.Exec(e.ctx, `SELECT 1 FROM tooling_items WHERE id = $1::uuid FOR UPDATE`, t2)
		return err
	})
	wantCode(t, "Rückkehr beim Buchen", w, 409)
	if got := e.costsOf(e1, e2); got != "30.00 -" {
		t.Fatalf("gebucht: %s", got)
	}

	f = e.costPage(e.get(uid, page))
	one := cloneValues(f)
	f.Set("cost_total", "100")
	one.Set("cost_"+e1, "31")
	one.Set("cost_"+e2, "7")
	if l := e.step(uid, t1, "zurueck", url.Values{"event": {e1}, "note": {"Irrtum"}}).Header().Get("Location"); strings.Contains(l, "fehler=") {
		t.Fatal(l)
	}
	wantCode(t, "Ergebnis weggefallen, Gesamtbetrag", e.do("POST", page+"/kosten", uid, f), 409)
	wantCode(t, "Ergebnis weggefallen, Einzelbetrag", e.do("POST", page+"/kosten", uid, one), 409)
	if got := e.costsOf(e2); got != "-" {
		t.Fatalf("gebucht: %s", got)
	}
}

// Späte Rückkehr: Das Feld meint nur diese Rückkehr. Was am Auftrag schon steht, sagt der Hinweis – nur mit voller Sicht als Summe.
func TestToolingReturnCostHint(t *testing.T) {
	e := newTLEnv(t)
	t1, t2, t3, hidden := e.tool("Band a ", e.dA, ""), e.tool("Band b ", e.dA, ""), e.tool("Band c ", e.dA, ""), e.tool("Band geheim ", e.dB, "")
	svc, uid, boss := e.service("Schärferei "), e.sharpener("tlhint"), e.newFrameUser("tlhintboss", "tooling.view", "tooling.sharpen")
	o := e.orderOK(uid, "versand", "k1", url.Values{"service_id": {svc}}, t1, t2, t3)
	page := toolingOrdersURL + "/" + o
	wantBody(t, "noch nichts", e.get(uid, page), []string{"Kosten dieser Rückkehr (€)"}, []string{"<span>Kosten gesamt (€)", "kommt dazu"})
	wantCode(t, "zwei zurück", e.result(uid, o, "k2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + t2: {"sharpened"}, "gesamt": {"90"}}, t1, t2), 303)
	wantBody(t, "schon 90", e.get(uid, page), []string{"Schon eingetragen: 90,00 €. Dieser Betrag kommt dazu.", "Noch ohne Ergebnis: 1."}, nil)

	p := e.orderOK(boss, "versand", "k3", url.Values{"service_id": {svc}}, e.tool("Band d ", e.dA, ""), hidden)
	wantCode(t, "geheimes zurück", e.result(boss, p, "k4", url.Values{"erg_" + hidden: {"sharpened"}, "cost_" + hidden: {"77,77"}}, hidden), 303)
	wantBody(t, "Teilsicht", e.get(uid, toolingOrdersURL+"/"+p), []string{"Kosten dieser Rückkehr (€)", "Schon eingetragene Kosten bleiben, dieser Betrag kommt dazu."}, []string{"77,77", "Schon eingetragen:"})
}

// Gehören Werkzeuge anderer zum Auftrag, gibt es keinen Gesamtbetrag – ohne zu verraten, welche und was dort steht.
func TestToolingCostsWholeHidden(t *testing.T) {
	e := newTLEnv(t)
	t1, hidden := e.tool("Band hier ", e.dA, ""), e.tool("Band geheim ", e.dB, "")
	svc, boss, uid := e.service("Schärferei "), e.newFrameUser("tlboss", "tooling.view", "tooling.sharpen"), e.sharpener("tlpart")
	o := e.orderOK(boss, "versand", "h1", url.Values{"service_id": {svc}}, t1, hidden)
	wantCode(t, "Rückkehr", e.result(boss, o, "h2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + hidden: {"sharpened"}, "cost_" + hidden: {"77,77"}}, t1, hidden), 303)
	page, e1 := toolingOrdersURL+"/"+o, e.last(t1)
	number := e.str(`SELECT number FROM tooling_items WHERE id = $1::uuid`, hidden)
	secret := []string{"Band geheim", number, "77,77"}
	body := e.get(uid, page)
	wantBody(t, "Formular", body, []string{`id="kosten"`, "Einen Gesamtbetrag gibt es hier nicht"}, append(secret, `name="cost_total"`))
	f := e.costPage(body)
	f.Set("cost_total", "90")
	w := e.do("POST", page+"/kosten", uid, f)
	wantCode(t, "Gesamtbetrag", w, 422)
	wantBody(t, "Gesamtbetrag", w.Body.String(), []string{"Den Gesamtbetrag kannst du hier nicht verteilen"}, secret)
	if got := e.costsOf(e1); got != "-" {
		t.Fatalf("gebucht: %s", got)
	}
	f.Del("cost_total")
	f.Set("cost_"+e1, "12")
	wantCode(t, "Einzelbetrag", e.do("POST", page+"/kosten", uid, f), 303)
	wantBody(t, "mit voller Sicht", e.get(boss, page), []string{`name="cost_total"`}, nil)
}

// Nach einem Konflikt überschreibt erneutes Absenden der gezeigten Seite die fremde Änderung nicht.
func TestToolingCostsConflict(t *testing.T) {
	e := newTLEnv(t)
	t1, t2 := e.tool("Band x ", e.dA, ""), e.tool("Band y ", e.dA, "")
	svc, uid, other := e.service("Schärferei "), e.sharpener("tlconf"), e.sharpener("tlconf2")
	o := e.orderOK(uid, "versand", "x1", url.Values{"service_id": {svc}}, t1, t2)
	wantCode(t, "Rückkehr", e.result(uid, o, "x2", url.Values{"erg_" + t1: {"sharpened"}, "erg_" + t2: {"sharpened"}, "cost_" + t1: {"10"}}, t1, t2), 303)
	e1, e2 := e.last(t1), e.last(t2)
	page := toolingOrdersURL + "/" + o
	mine := e.costPage(e.get(uid, page))
	theirs := cloneValues(mine)
	theirs.Set("cost_"+e1, "20")
	theirs.Set("cost_"+e2, "60")
	wantCode(t, "andere Person", e.do("POST", page+"/kosten", other, theirs), 303)
	mine.Set("cost_"+e1, "30")
	w := e.do("POST", page+"/kosten", uid, mine)
	wantCode(t, "Konflikt", w, 409)
	body := w.Body.String()
	wantBody(t, "Konflikt", body, []string{`name="cost_` + e1 + `" value="20,00"`, `name="cost_` + e2 + `" value="60,00"`, "Deine Eingabe, nicht gespeichert: 30<"}, []string{"data-refuse-stay"})
	again := e.costPage(body)
	wantCode(t, "gezeigte Seite noch einmal", e.do("POST", page+"/kosten", uid, again), 422) // nichts geändert
	if got := e.costsOf(e1, e2); got != "20.00 60.00" {
		t.Fatalf("fremde Änderung überschrieben: %s", got)
	}
	again.Set("cost_"+e1, "30")
	wantCode(t, "ausdrücklich", e.do("POST", page+"/kosten", uid, again), 303)
	if got := e.costsOf(e1, e2); got != "30.00 60.00" {
		t.Fatalf("eigene Eingabe: %s", got)
	}

	// Tippfehler in einer Zeile, inzwischen ändert jemand eine andere: Auch die bleibt stehen
	mine = e.costPage(e.get(uid, page))
	theirs = cloneValues(mine)
	theirs.Set("cost_"+e2, "61")
	wantCode(t, "andere Person, zweite Zeile", e.do("POST", page+"/kosten", other, theirs), 303)
	mine.Set("cost_"+e1, "abc")
	w = e.do("POST", page+"/kosten", uid, mine)
	wantCode(t, "Tippfehler", w, 422)
	again = e.costPage(w.Body.String())
	again.Set("cost_"+e1, "31")
	wantCode(t, "berichtigt", e.do("POST", page+"/kosten", uid, again), 303)
	if got := e.costsOf(e1, e2); got != "31.00 61.00" {
		t.Fatalf("nach dem Tippfehler: %s", got)
	}
}

func tlWidget(t *testing.T, e *tlEnv, load func(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error), who string) string {
	t.Helper()
	v, err := load(e.h, e.req("GET", "/", who, nil).Context(), who, WidgetInstance{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%+v", v)
}
