//go:build integration

// Labor Teil 2 (0.82.537): Antrag bis Probe, Auslöser, Werte aus Verbindungen und Folgen bei n.i.O.
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/tickets"
)

func newLabFlowEnv(t *testing.T) *labEnv {
	e := newLabEnv(t)
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	return e
}

func (e *labEnv) group(name string, uids ...string) string {
	e.t.Helper()
	g := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, name+e.sfx)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, g) })
	for _, u := range uids {
		e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, g, u)
	}
	return g
}

// told: Nachrichten an uid, die text enthalten.
func (e *labEnv) told(uid, text string) int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM chat_messages m WHERE position($2 IN m.body) > 0 AND m.conversation_id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, uid, text)
}

func (e *labEnv) frameNew(uids ...string) {
	for _, u := range uids {
		e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u)
	}
}

func (e *labEnv) orderCol(id, col string) string {
	e.t.Helper()
	return e.id(`SELECT COALESCE(`+col+`::text, '') FROM lab_orders WHERE id = $1::uuid`, id)
}

func (e *labEnv) okStep(name string, fn http.HandlerFunc, id, suffix, uid string, form url.Values) {
	e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	if w := e.post(fn, id, suffix, uid, form); w.Code != http.StatusSeeOther || locQuery(w, "fehler") != "" {
		e.t.Fatalf("%s: %d %s %s", name, w.Code, w.Header().Get("Location"), w.Body.String())
	}
}

func d10(key string) labFeat {
	return labFeat{key: key, name: "Durchmesser", kind: "measure", lower: 9.0, upper: 11.0}
}

func TestLabFlowApplyToSample(t *testing.T) {
	e := newLabFlowEnv(t)
	plantA, plantB := e.infra("LA-A", e.dA, ""), e.infra("LA-B", e.dB, "")
	plan := e.plan("Plan Antrag ", plantA, "", false, "each", d10("d"))
	worker := e.person("lworker", "lab.view@"+e.dA, "lab.request@"+e.dA)
	runner := e.person("lrunner", "lab.view@"+e.dA, "lab.request@"+e.dA)
	outsider := e.person("lout", "lab.view@"+e.dB, "lab.request@"+e.dB)
	tester := e.person("lflowtest", "lab.view@"+e.dA, "lab.test@"+e.dA)
	lab, bring := e.group("Labor", tester, outsider), e.group("Bringer", runner)
	e.exec(`UPDATE lab_plans SET lab_group_id = $2::uuid WHERE id = $1::uuid`, plan, lab)
	e.frameNew(worker, tester, runner)
	e.inRepoRoot()

	if w := e.serve("/lab/apply", e.h.LabApplyPage, e.req("GET", "/lab/apply?anlage="+plantA, worker, nil)); w.Code != 200 || !strings.Contains(w.Body.String(), "Plan Antrag "+e.sfx) {
		t.Fatalf("Formular: %d", w.Code)
	}
	if w := e.serve("/lab/apply", e.h.LabApplyPage, e.req("GET", "/lab/apply", tester, nil)); w.Code != http.StatusForbidden {
		t.Errorf("Formular ohne lab.request: %d", w.Code)
	}
	apply := func(uid, infra string) (string, string) {
		w := e.serve("/lab/apply", e.h.LabApplyWeb, e.req("POST", "/lab/apply", uid, url.Values{"plan_id": {plan}, "infrastructure_id": {infra}, "title": {"Antrag " + e.sfx}, "note": {"Grat an der Kante"}}))
		loc := w.Header().Get("Location")
		if !strings.HasPrefix(loc, "/lab/") || strings.HasPrefix(loc, "/lab/apply") {
			return "", loc
		}
		id, _, _ := strings.Cut(strings.TrimPrefix(loc, "/lab/"), "?")
		return id, loc
	}
	if id, _ := apply(outsider, plantA); id != "" {
		t.Error("Antrag aus fremder Abteilung angenommen")
	}
	if id, _ := apply(worker, plantB); id != "" {
		t.Error("Antrag an fremder Anlage angenommen")
	}
	id, loc := apply(worker, "")
	if id == "" {
		t.Fatal(loc)
	}
	if s, tr := e.orderCol(id, "status"), e.orderCol(id, "trig"); s != "applied" || tr != "request" || e.orderCol(id, "infrastructure_id") != plantA {
		t.Errorf("Antrag: %s %s", s, tr)
	}
	if e.told(tester, "Prüfung beantragt") != 1 || e.told(outsider, "Prüfung beantragt") != 0 {
		t.Error("Nachricht an die Laborgruppe: nur wer den Auftrag sieht")
	}
	// Werte gibt es erst mit Probe; annehmen darf nur das Labor
	if w := e.post(e.h.LabAcceptWeb, id, "accept", worker, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Annehmen ohne lab.test: %d", w.Code)
	}
	for _, u := range []string{worker, tester} {
		if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+id, u, nil)); w.Code != 200 || strings.Contains(w.Body.String(), `/accept"`) != (u == tester) || !strings.Contains(w.Body.String(), "Grat an der Kante") {
			t.Errorf("Karte Ablauf: %d", w.Code)
		}
	}
	e.okStep("annehmen", e.h.LabAcceptWeb, id, "accept", tester, url.Values{"sample": {"g:" + bring}})
	if e.orderCol(id, "status") != "requested" || e.told(runner, "Probe angefordert") != 1 || e.told(worker, "Antrag ist angenommen") != 1 {
		t.Errorf("nach dem Annehmen: %s", e.orderCol(id, "status"))
	}
	if w := e.post(e.h.LabAcceptWeb, id, "accept", tester, url.Values{}); locQuery(w, "fehler") == "" {
		t.Error("zweimal angenommen")
	}
	fid := e.featureID(id, "d")
	if w := e.post(e.h.LabValuesWeb, id, "values", tester, url.Values{"v_1_" + fid: {"10"}}); locQuery(w, "fehler") == "" {
		t.Error("Werte ohne Probe angenommen")
	}
	if w := e.post(e.h.LabDeliverWeb, id, "deliver", worker, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("geliefert von einer nicht angesprochenen Person: %d", w.Code)
	}
	e.okStep("geliefert", e.h.LabDeliverWeb, id, "deliver", runner, nil)
	if e.orderCol(id, "status") != "delivered" || e.orderCol(id, "delivered_by") != runner || e.told(tester, "Probe geliefert") != 1 {
		t.Error("Probe geliefert")
	}
	e.okStep("Werte", e.h.LabValuesWeb, id, "values", tester, url.Values{"v_1_" + fid: {"10"}})
	if w := e.post(e.h.LabDeclineWeb, id, "decline", tester, url.Values{"reason": {"zu spät"}}); locQuery(w, "fehler") == "" {
		t.Error("mit Probe noch abgelehnt")
	}

	// Ablehnen: nur mit Grund, der Antragsteller erfährt ihn
	id2, loc := apply(worker, plantA)
	if id2 == "" {
		t.Fatal(loc)
	}
	if w := e.post(e.h.LabDeclineWeb, id2, "decline", tester, url.Values{}); locQuery(w, "fehler") == "" {
		t.Error("ohne Grund abgelehnt")
	}
	e.okStep("ablehnen", e.h.LabDeclineWeb, id2, "decline", tester, url.Values{"reason": {"Maschine steht"}})
	if e.orderCol(id2, "status") != "rejected" || e.told(worker, "Maschine steht") != 1 {
		t.Error("Ablehnung")
	}
	e.exec(`UPDATE lab_plans SET trig_request = false WHERE id = $1::uuid`, plan)
	if id, _ := apply(worker, plantA); id != "" {
		t.Error("Antrag trotz abgeschaltetem Schalter")
	}
}

func TestLabFlowAskSampleByHand(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LH", e.dA, "")
	plan := e.plan("Plan Hand ", plant, "", false, "each", d10("d"))
	u := e.person("lhand", "lab.view", "lab.test")
	e.frameNew(u)
	e.inRepoRoot()
	w := e.serve("/lab", e.h.LabCreateWeb, e.req("POST", "/lab", u, url.Values{"plan_id": {plan}, "title": {"Hand " + e.sfx}, "sample_mode": {"ask"}, "sample": {"d:" + e.dA}}))
	id, _, _ := strings.Cut(strings.TrimPrefix(w.Header().Get("Location"), "/lab/"), "?")
	if len(id) != 36 || e.orderCol(id, "status") != "requested" || e.orderCol(id, "sample_department_id") != e.dA {
		t.Fatalf("Probe anfordern: %s", w.Header().Get("Location"))
	}
	// Fälligkeit an einem freien Tag: Rückfrage statt stiller Übernahme
	sunday := time.Now().AddDate(0, 0, 14)
	for sunday.Weekday() != time.Sunday {
		sunday = sunday.AddDate(0, 0, 1)
	}
	before := e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plan)
	w = e.serve("/lab", e.h.LabCreateWeb, e.req("POST", "/lab", u, url.Values{"plan_id": {plan}, "title": {"Sonntag " + e.sfx}, "due_on": {sunday.Format("2006-01-02")}}))
	if n := e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plan); n != before {
		t.Errorf("freier Tag ohne Rückfrage übernommen: %d %s", w.Code, w.Header().Get("Location"))
	}
	e.exec(`UPDATE lab_plans SET trig_manual = false WHERE id = $1::uuid`, plan)
	if id, _ := e.createOrder(u, plan, plant, "1"); id != "" {
		t.Error("von Hand trotz abgeschaltetem Schalter")
	}
}

func TestLabFlowNotOK(t *testing.T) {
	e := newLabFlowEnv(t)
	line := e.infra("LN-Linie", e.dA, "")
	plant := e.infra("LN", e.dA, line)
	plan := e.plan("Plan Folgen ", plant, "", false, "each", d10("d"))
	mate := e.person("lnmate", "lab.view@"+e.dA)
	u := e.person("lnok", "lab.view", "lab.test", "lab.release", "lab.request", "tickets.view", "infrastructure.view")
	stranger := e.person("lnb", "lab.view@"+e.dB, "infrastructure.view@"+e.dB)
	g := e.group("Labor N", u, mate)
	e.exec(`UPDATE lab_plans SET lab_group_id = $2::uuid WHERE id = $1::uuid`, plan, g)
	e.frameNew(u, stranger)
	e.inRepoRoot()
	rate := func(id, value string) {
		t.Helper()
		e.okStep("Werte", e.h.LabValuesWeb, id, "values", u, url.Values{"v_1_" + e.featureID(id, "d"): {value}})
		e.okStep("Bewerten", e.h.LabEvaluateWeb, id, "evaluate", u, nil)
	}
	id, loc := e.createOrder(u, plan, plant, "1")
	if id == "" {
		t.Fatal(loc)
	}
	rate(id, "12")
	if e.orderCol(id, "result") != "nok" || e.told(mate, "Prüfung n.i.O.") != 1 {
		t.Errorf("Ergebnis %s, Nachrichten %d", e.orderCol(id, "result"), e.told(mate, "Prüfung n.i.O."))
	}
	next := e.id(`SELECT id::text FROM lab_orders WHERE origin_order_id = $1::uuid`, id)
	if e.orderCol(next, "status") != "requested" || e.orderCol(next, "trig") != "recheck" || e.orderCol(next, "created_by") != "" ||
		e.count(`SELECT COUNT(*) FROM lab_order_features WHERE order_id = $1::uuid`, next) != 1 {
		t.Error("Nachprüfung unvollständig")
	}
	if w := e.post(e.h.LabRecheckWeb, id, "recheck", u, url.Values{}); locQuery(w, "fehler") == "" {
		t.Error("zweite Nachprüfung angelegt")
	}
	warns := func(uid, infra string) bool {
		t.Helper()
		w := e.serve("/infrastructure/{id}/labor", e.h.InfraLabWeb, e.req("GET", "/infrastructure/"+infra+"/labor", uid, nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), `data-answer="err"`) {
			t.Fatalf("Reiter: %d %s", w.Code, w.Body.String())
		}
		return strings.Contains(w.Body.String(), "noch nicht nachgeprüft")
	}
	if !warns(u, plant) || !warns(u, line) {
		t.Error("Warnhinweis fehlt an der Anlage oder der Linie darüber")
	}
	if w := e.serve("/infrastructure/{id}/labor", e.h.InfraLabWeb, e.req("GET", "/infrastructure/"+plant+"/labor", stranger, nil)); w.Code != http.StatusForbidden {
		t.Errorf("Reiter in fremder Abteilung: %d", w.Code)
	}
	// Ticket: erst auf Bestätigung, einmal
	if e.orderCol(id, "ticket_id") != "" {
		t.Error("Ticket von selbst angelegt")
	}
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+id, u, nil)); !strings.Contains(w.Body.String(), "/lab/"+id+"/ticket") {
		t.Error("Ticketvorschlag fehlt")
	}
	if w := e.post(e.h.LabTicketWeb, id, "ticket", mate, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("Ticket ohne lab.test: %d", w.Code)
	}
	e.okStep("Ticket", e.h.LabTicketWeb, id, "ticket", u, nil)
	tid := e.orderCol(id, "ticket_id")
	if d := e.id(`SELECT description FROM tickets WHERE id = $1::uuid AND infrastructure_id = $2::uuid`, tid, plant); !strings.Contains(d, "Durchmesser") {
		t.Errorf("Beschreibung: %s", d)
	}
	if w := e.post(e.h.LabTicketWeb, id, "ticket", u, url.Values{}); locQuery(w, "fehler") == "" {
		t.Error("zweites Ticket angelegt")
	}
	// Nachprüfung n.i.O. warnt selbst weiter, i.O. beendet den Hinweis
	e.okStep("geliefert", e.h.LabDeliverWeb, next, "deliver", u, nil)
	rate(next, "12")
	if !warns(u, plant) {
		t.Error("nach n.i.O.-Nachprüfung fehlt der Hinweis")
	}
	third := e.id(`SELECT id::text FROM lab_orders WHERE origin_order_id = $1::uuid AND status = 'requested'`, id)
	e.okStep("geliefert", e.h.LabDeliverWeb, third, "deliver", u, nil)
	rate(third, "10")
	if warns(u, plant) {
		t.Error("Hinweis bleibt trotz bestandener Nachprüfung")
	}
	// alles abgeschaltet: keine Folgen
	e.exec(`UPDATE lab_plans SET on_nok_ticket = false, on_nok_warn = false, on_nok_recheck = false, on_nok_notify = false WHERE id = $1::uuid`, plan)
	quiet, _ := e.createOrder(u, plan, plant, "1")
	rate(quiet, "12")
	if warns(u, plant) || e.count(`SELECT COUNT(*) FROM lab_orders WHERE origin_order_id = $1::uuid`, quiet) != 0 || e.told(mate, e.orderCol(quiet, "number")) != 0 {
		t.Error("abgeschaltete Folgen treten trotzdem ein")
	}
	if w := e.post(e.h.LabTicketWeb, quiet, "ticket", u, url.Values{}); locQuery(w, "fehler") == "" {
		t.Error("Ticket trotz abgeschaltetem Schalter")
	}
}

func TestLabTriggerRuns(t *testing.T) {
	e := newLabFlowEnv(t)
	line := e.infra("LT-Linie", e.dA, "")
	plant := e.infra("LT", e.dA, line)
	uid := e.person("ltrig", "lab.view")
	e.inRepoRoot()
	now := time.Now()
	orders := func(plan string) int {
		return e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plan)
	}
	run := func(at time.Time) { t.Helper(); e.must(e.h.runLabTriggers(e.ctx, at)) }
	// automatische Aufträge heißen wie der Plan; der Name endet auf e.sfx, newLabEnv räumt sie damit ab

	// Intervall: einmal je Zeitpunkt, kein Stapel, nach der Probe wieder
	daily := e.plan("Plan Intervall ", plant, "", false, "each", d10("d"))
	e.exec(`UPDATE lab_plans SET trig_interval = 'daily', trig_at = '00:00', trig_from = ($2::timestamptz AT TIME ZONE 'Europe/Berlin')::date - 1, trig_since = $2::timestamptz - interval '2 days', auto_pieces = 3 WHERE id = $1::uuid`, daily, now)
	run(now)
	run(now)
	if orders(daily) != 1 {
		t.Fatalf("Intervall: %d Aufträge", orders(daily))
	}
	first := e.id(`SELECT id::text FROM lab_orders WHERE plan_id = $1::uuid`, daily)
	if e.orderCol(first, "status") != "requested" || e.orderCol(first, "trig") != "interval" || e.orderCol(first, "pieces") != "3" || e.orderCol(first, "due_on") == "" {
		t.Error("automatischer Auftrag unvollständig")
	}
	run(now.Add(24 * time.Hour))
	if orders(daily) != 1 || e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND action = 'trigger'`, first) != 1 {
		t.Errorf("wartende Probe: %d Aufträge", orders(daily))
	}
	e.exec(`UPDATE lab_orders SET status = 'delivered' WHERE id = $1::uuid`, first)
	run(now.Add(72 * time.Hour)) // zwei Zeitpunkte verpasst: einmal nachgeholt
	if orders(daily) != 2 {
		t.Errorf("nach der Probe: %d Aufträge", orders(daily))
	}
	e.exec(`UPDATE lab_plans SET active = false WHERE id = $1::uuid`, daily)

	// Ereignisse: an einer Unteranlage, nur nach dem Einschalten, einmal je Ereignis
	ev := e.plan("Plan Ereignis ", line, "", false, "each", d10("d"))
	fault := func(ago string) {
		t.Helper()
		e.exec(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, resolved_at)
			VALUES ($1, '', 'low', 'resolved', $2::uuid, $3::uuid, NOW() - $4::text::interval)`, "Störung "+e.sfx, plant, uid, ago)
	}
	delivered := func() { e.exec(`UPDATE lab_orders SET status = 'delivered' WHERE plan_id = $1::uuid`, ev) }
	fault("2 hours")
	e.exec(`UPDATE lab_plans SET trig_ev_fault = true, trig_since = NOW() - interval '1 hour' WHERE id = $1::uuid`, ev)
	run(time.Now())
	if orders(ev) != 0 {
		t.Error("Störung vor dem Einschalten hat ausgelöst")
	}
	fault("10 minutes")
	run(time.Now())
	run(time.Now())
	if orders(ev) != 1 || e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid AND trig = 'fault' AND infrastructure_id = $2::uuid`, ev, plant) != 1 {
		t.Errorf("Störung: %d Aufträge", orders(ev))
	}
	delivered()
	e.exec(`UPDATE lab_plans SET trig_ev_setup = true, trig_ev_maint = true, trig_ev_start = true WHERE id = $1::uuid`, ev)
	e.exec(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, created_by) VALUES ($1::uuid, NOW() - interval '30 minutes', NOW() - interval '5 minutes', $2::uuid)`, plant, uid)
	run(time.Now())
	if orders(ev) != 2 || e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid AND trig = 'start'`, ev) != 1 {
		t.Errorf("Anlauf: %d Aufträge", orders(ev))
	}
	delivered()
	e.exec(`INSERT INTO maintenance_tasks (title, infrastructure_id, status, completed_at, created_by, due_date) VALUES ($1, $2::uuid, 'done', NOW() - interval '4 minutes', $3::uuid, CURRENT_DATE)`, "Wartung "+e.sfx, plant, uid)
	run(time.Now())
	if orders(ev) != 3 {
		t.Errorf("Wartung: %d Aufträge", orders(ev))
	}
	delivered()
	e.exec(`INSERT INTO setup_times (infrastructure_id, kind, status, started_at, ended_at, created_by, origin, max_minutes, grace_minutes, reason_id) VALUES ($1::uuid, 'setup', 'done', NOW() - interval '20 minutes', NOW() - interval '3 minutes', $2::uuid, 'manual', 120, 15, (SELECT id FROM setup_reasons ORDER BY id LIMIT 1))`, plant, uid)
	run(time.Now())
	if orders(ev) != 4 {
		t.Errorf("Rüsten: %d Aufträge", orders(ev))
	}
	// ruhende Anlage löst nichts aus
	delivered()
	fault("1 minute")
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, plant)
	run(time.Now())
	if orders(ev) != 4 {
		t.Error("ruhende Anlage hat ausgelöst")
	}
}

func TestLabTakeFromConnection(t *testing.T) {
	e := newLabFlowEnv(t)
	line := e.infra("LC-Linie", e.dA, "")
	plant, other := e.infra("LC", e.dA, line), e.infra("LC-X", e.dA, "")
	plan := e.plan("Plan Waage ", plant, "", false, "each", d10("d"))
	u := e.person("lconn", "lab.view", "lab.test", "lab.edit", "infrastructure.view", permImportRead)
	e.frameNew(u)
	e.inRepoRoot()
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mqtt', $1) RETURNING id::text`, "Waage "+e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	})
	mapping := func(infra, ref string) string {
		return e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, created_by, last_value, last_received_at)
			VALUES ($1::uuid, $2, $3::uuid, 'Gewicht', '', $4::uuid, '10.2', NOW() - interval '1 hour') RETURNING id::text`, conn, ref, infra, u)
	}
	good, far := mapping(plant, "a"), mapping(other, "b")
	save := func(src string) string {
		w := e.serve("/lab/plans/{id}/edit", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans/"+plan+"/edit", u, url.Values{"flow": {"1"}, "name": {"Plan Waage " + e.sfx}, "infrastructure_id": {plant}, "eval_mode": {"each"}, "trig_manual": {"1"},
			"f_name": {"Durchmesser"}, "f_key": {"d"}, "f_kind": {"measure"}, "f_unit": {"mm"}, "f_nominal": {""}, "f_lower": {"9"}, "f_upper": {"11"}, "f_dec": {"2"}, "f_formula": {""}, "f_gauge": {"0"}, "f_mode": {""}, "f_source": {src}}))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("Plan speichern: %d %s", w.Code, w.Body.String())
		}
		return locQuery(w, "fehler")
	}
	if msg := save(far); msg == "" {
		t.Error("Quelle einer fremden Anlage angenommen")
	}
	if msg := save(good); msg != "" {
		t.Fatal(msg)
	}
	if w := e.serve("/lab/plans/{id}", e.h.LabPlanPage, e.req("GET", "/lab/plans/"+plan+"?edit=1", u, nil)); w.Code != 200 || !strings.Contains(w.Body.String(), `value="`+good+`" selected`) || !strings.Contains(w.Body.String(), `name="trig_ev_setup"`) {
		t.Errorf("Formular: %d", w.Code)
	}
	o, loc := e.createOrder(u, plan, plant, "2")
	if o == "" {
		t.Fatal(loc)
	}
	if w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+o+"?tab=values", u, nil)); !strings.Contains(w.Body.String(), `name="take" value="2"`) {
		t.Error("Knopf „Übernehmen“ fehlt")
	}
	fid := e.featureID(o, "d")
	value := func(piece int) string {
		return e.id(`SELECT COALESCE((SELECT num::text || ' ' || source FROM lab_values WHERE order_id = $1::uuid AND piece = $2), '')`, o, piece)
	}
	take := func(piece string, form url.Values) {
		form.Set("take", piece)
		e.post(e.h.LabValuesWeb, o, "values", u, form)
	}
	take("1", url.Values{"v_1_" + fid: {""}, "v_2_" + fid: {""}})
	if value(1) != "" {
		t.Error("alter Wert (vor dem Auftrag) übernommen")
	}
	e.exec(`UPDATE import_mappings SET last_value = '10.2', last_received_at = NOW() WHERE id = $1::uuid`, good)
	take("1", url.Values{"v_1_" + fid: {""}, "v_2_" + fid: {""}})
	if value(1) != "10.2 conn" {
		t.Errorf("Stück 1: %q", value(1))
	}
	take("2", url.Values{"v_1_" + fid: {"10,2"}, "v_2_" + fid: {""}})
	if value(2) != "" {
		t.Errorf("derselbe Messwert für zwei Stücke: %q", value(2))
	}
	if value(1) != "10.2 conn" {
		t.Errorf("Stück 1 nach erneutem Speichern: %q", value(1))
	}
	e.exec(`UPDATE import_mappings SET last_value = '10.4', last_received_at = NOW() WHERE id = $1::uuid`, good)
	take("2", url.Values{"v_1_" + fid: {"10,2"}, "v_2_" + fid: {"9,5"}})
	if value(2) != "9.5 manual" {
		t.Errorf("eingetippter Wert überschrieben: %q", value(2))
	}
}

func TestLabFlowBoards(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LB", e.dA, "")
	plan := e.plan("Plan Tafel ", plant, "", false, "each", d10("d"))
	u := e.person("lboard", "lab.view@"+e.dA, "infrastructure.view@"+e.dA)
	none := e.person("lboard0")
	e.frameNew(u)
	e.inRepoRoot()
	e.exec(`INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id, status, result, evaluated_at, on_nok_warn) VALUES ($1::uuid, 'x', $2, $3::uuid, 'done', 'nok', NOW(), true)`, plan, "Tafel "+e.sfx, plant)
	r := e.req("GET", "/", u, nil)
	rows, err := e.h.labRowsAt(r, "de", " AND "+labWarnSQL("o"), 50, nil)
	if err != nil || len(rows) != 1 || !rows[0].Warn || rows[0].InfraPath == "" {
		t.Fatalf("Warnhinweise: %v %+v", err, rows)
	}
	if rows, err := e.h.labRowsAt(e.req("GET", "/", none, nil), "de", "", 50, nil); err != nil || len(rows) != 0 {
		t.Errorf("ohne Recht: %v %d", err, len(rows))
	}
	kinds := e.h.labHistoryKinds(r)
	if n := e.count(`SELECT COUNT(*) FROM lab_orders lo WHERE lo.infrastructure_id = $1::uuid AND `+labHistoryCond(kinds), plant); n != 1 {
		t.Errorf("Historie %v: %d", kinds, n)
	}
	for _, p := range []string{"", "antrag", "probe"} {
		if w := e.serve("/lab", e.h.LabPage, e.req("GET", "/lab?tab="+p, u, nil)); w.Code != 200 {
			t.Errorf("Liste %q: %d", p, w.Code)
		}
	}
}
