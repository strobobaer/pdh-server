//go:build integration

// Labor Teil 2, Befunde der Prüfung (0.82.537, Migration 741): fremde Werte und gleiche Gerätewerte beim Übernehmen,
// Zeitkorrektur und Wiederöffnen, Nachrichten nach einem Abbruch, Sicht auf verknüpfte Vorgänge, Löschen in einer Reihe.
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// scale: eine Verbindung mit Zuordnungen an infra, je Quelle eine.
func (e *labEnv) scale(infra, uid string, refs ...string) (conn string, maps []string) {
	e.t.Helper()
	conn = e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mqtt', $1) RETURNING id::text`, "Waage "+e.sfx)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	})
	for _, ref := range refs {
		maps = append(maps, e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, created_by, last_value, last_received_at)
			VALUES ($1::uuid, $2, $3::uuid, 'Gewicht', '', $4::uuid, '1', NOW() - interval '1 hour') RETURNING id::text`, conn, ref, infra, uid))
	}
	return
}

func (e *labEnv) arrives(mapping, value string) {
	e.exec(`UPDATE import_mappings SET last_value = $2, last_received_at = clock_timestamp() WHERE id = $1::uuid`, mapping, value)
}

func (e *labEnv) cell(order, key string, piece int) string {
	return e.id(`SELECT COALESCE((SELECT v.num::text || ' ' || v.source FROM lab_values v JOIN lab_order_features f ON f.id = v.feature_id
		WHERE v.order_id = $1::uuid AND f.key = $2 AND v.piece = $3), '')`, order, key, piece)
}

func newLabTakeEnv(t *testing.T) (e *labEnv, u, plant, plan, mapping string, order func() string) {
	e = newLabFlowEnv(t)
	plant = e.infra("LF", e.dA, "")
	plan = e.plan("Plan Nachtrag ", plant, "", false, "each", d10("d"))
	u = e.person("lfix", "lab.view", "lab.test", "infrastructure.view", permImportRead)
	e.frameNew(u)
	e.inRepoRoot()
	_, maps := e.scale(plant, u, "waage/1")
	mapping = maps[0]
	e.exec(`UPDATE lab_plan_features SET source_mapping_id = $2::uuid WHERE plan_id = $1::uuid`, plan, mapping)
	order = func() string {
		t.Helper()
		id, loc := e.createOrder(u, plan, plant, "2")
		if id == "" {
			t.Fatal(loc)
		}
		return id
	}
	return
}

// Befund 1: Zwischen Öffnen der Seite und „Übernehmen“ hat jemand anderes das Feld gefüllt.
func TestLabTakeKeepsForeignValue(t *testing.T) {
	e, u, _, _, mapping, order := newLabTakeEnv(t)
	o := order()
	fid := e.featureID(o, "d")
	e.okStep("fremder Wert", e.h.LabValuesWeb, o, "values", u, url.Values{"v_1_" + fid: {"9,5"}})
	e.arrives(mapping, "10.1")
	w := e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"take": {"1"}, "o_1_" + fid: {""}, "v_1_" + fid: {""}})
	if got := e.cell(o, "d", 1); got != "9.5 manual" || !strings.Contains(locQuery(w, "fehler"), "jemand anderem") {
		t.Errorf("fremder Wert überschrieben: %q %s", got, w.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_source_takes WHERE order_id = $1::uuid`, o); n != 0 {
		t.Error("nicht übernommener Wert vermerkt")
	}
	// gesehen und selbst geleert: die Verbindung füllt das Feld
	e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"take": {"1"}, "o_1_" + fid: {"9,5"}, "v_1_" + fid: {""}})
	if got := e.cell(o, "d", 1); got != "10.1 conn" {
		t.Errorf("geleertes Feld: %q", got)
	}
}

// Befund 2: derselbe Gerätewert in zwei Aufträgen, mit neuem Zeitstempel und über eine zweite Zuordnung.
func TestLabTakeSameValueAsks(t *testing.T) {
	e, u, plant, plan, mapping, order := newLabTakeEnv(t)
	take := func(o, v string) *httptest.ResponseRecorder {
		t.Helper()
		piece, _, _ := strings.Cut(v, ":")
		return e.post(e.h.LabValuesWeb, o, "values", u, url.Values{"take": {v}, "v_" + piece + "_" + e.featureID(o, "d"): {""}})
	}
	a, b := order(), order()
	e.arrives(mapping, "10.2")
	if w := take(a, "1"); e.cell(a, "d", 1) != "10.2 conn" {
		t.Fatal(w.Header().Get("Location"))
	}
	if w := take(b, "1"); e.cell(b, "d", 1) != "" || locQuery(w, "nochmal") == "" {
		t.Errorf("zweiter Auftrag, derselbe Wert: %q", e.cell(b, "d", 1))
	}
	e.arrives(mapping, "10,20") // gleicher Wert, neuer Zeitstempel, andere Schreibweise
	w := take(a, "2")
	again := locQuery(w, "nochmal")
	if e.cell(a, "d", 2) != "" || again == "" || !strings.Contains(locQuery(w, "fehler"), "schon einmal übernommen") {
		t.Fatalf("erneut eingelesen: %q %s", e.cell(a, "d", 2), w.Header().Get("Location"))
	}
	if p := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", w.Header().Get("Location"), u, nil)); !strings.Contains(p.Body.String(), `value="`+again+`"`) {
		t.Error("Knopf zum Bestätigen fehlt")
	}
	// zweite Zuordnung derselben Quelle: kein Umweg
	m2 := e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, created_by, last_value, last_received_at)
		SELECT connection_id, source_ref, $2::uuid, 'Zweite', '', created_by, '10.2', clock_timestamp() FROM import_mappings WHERE id = $1::uuid RETURNING id::text`, mapping, e.infra("LF2", e.dA, plant))
	e.exec(`UPDATE lab_plan_features SET source_mapping_id = $2::uuid WHERE plan_id = $1::uuid`, plan, m2)
	c := order()
	e.arrives(m2, "10.2")
	if take(c, "1"); e.cell(c, "d", 1) != "" {
		t.Error("über eine zweite Zuordnung still doppelt übernommen")
	}
	// die Bestätigung gilt nur für den gezeigten Wert
	e.arrives(mapping, "10.4")
	if take(b, "1"); e.cell(b, "d", 1) != "10.4 conn" {
		t.Errorf("neuer Wert: %q", e.cell(b, "d", 1))
	}
	if take(a, again); e.cell(a, "d", 2) != "" {
		t.Error("Bestätigung für 10,2 übernimmt 10,4")
	}
	e.arrives(mapping, "10.2")
	if take(a, again); e.cell(a, "d", 2) != "10.2 conn" {
		t.Errorf("nach der Bestätigung: %q", e.cell(a, "d", 2))
	}
}

// Befund 3: Nur die Zeit berichtigt = kein zweiter Auftrag; wieder geöffnet und beendet = schon.
func TestLabTriggerCorrectionAndReopen(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LK", e.dA, "")
	uid := e.person("lkorr", "lab.view")
	insert := map[string]string{
		"setup_times": `INSERT INTO setup_times (infrastructure_id, kind, status, started_at, ended_at, created_by, origin, max_minutes, grace_minutes, reason_id)
			VALUES ($1::uuid, 'setup', 'done', NOW() - interval '60 minutes', NOW() - interval '30 minutes', $2::uuid, 'manual', 120, 15, (SELECT id FROM setup_reasons ORDER BY id LIMIT 1)) RETURNING id::text`,
		"faults": `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, resolved_at)
			VALUES ('Zeitkorrektur', '', 'low', 'resolved', $1::uuid, $2::uuid, NOW() - interval '30 minutes') RETURNING id::text`,
		"downtimes": `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, created_by) VALUES ($1::uuid, NOW() - interval '60 minutes', NOW() - interval '30 minutes', $2::uuid) RETURNING id::text`,
	}
	change := map[string][3]string{ // Zeitkorrektur, Wiederöffnen, erneut beenden
		"setup_times": {`ended_at = NOW() - interval '20 minutes'`, `ended_at = NULL, status = 'running'`, `ended_at = NOW() - interval '20 minutes', status = 'done'`},
		"faults":      {`resolved_at = NOW() - interval '20 minutes'`, `resolved_at = NULL, status = 'in_progress'`, `resolved_at = NOW() - interval '10 minutes', status = 'resolved'`},
		"downtimes":   {`ended_at = NOW() - interval '20 minutes'`, `ended_at = NULL`, `ended_at = NOW() - interval '10 minutes'`},
	}
	for table, flag := range map[string]string{"setup_times": "trig_ev_setup", "faults": "trig_ev_fault", "downtimes": "trig_ev_start"} {
		t.Run(table, func(t *testing.T) {
			plan := e.plan("Plan "+table+" ", plant, "", false, "each", d10("d"))
			e.exec(`UPDATE lab_plans SET `+flag+` = true, trig_since = NOW() - interval '2 hours' WHERE id = $1::uuid`, plan)
			id := e.id(insert[table], plant, uid)
			orders := func() int {
				e.exec(`UPDATE lab_orders SET status = 'delivered' WHERE plan_id = $1::uuid`, plan)
				e.must(e.h.runLabTriggers(e.ctx, time.Now()))
				return e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plan)
			}
			if n := orders(); n != 1 {
				t.Fatalf("Ereignis: %d Aufträge", n)
			}
			for i, want := range []int{1, 1, 2} {
				e.exec(`UPDATE `+table+` SET `+change[table][i]+` WHERE id = $1::uuid`, id)
				if n := orders(); n != want {
					t.Errorf("Schritt %d: %d Aufträge, erwartet %d", i, n, want)
				}
			}
			if n := orders(); n != 2 {
				t.Errorf("weiterer Lauf: %d Aufträge", n)
			}
			e.exec(`UPDATE lab_plans SET active = false WHERE id = $1::uuid`, plan)
		})
	}
}

// Befund 5: Ein Anlass aus einem alten Stand des Plans löst nichts aus, und kein Anlass hängt sich an einen Auftrag, der
// gerade abgelehnt wird.
func TestLabFireChecksUnderLock(t *testing.T) {
	e := newLabFlowEnv(t)
	plant, other := e.infra("LU", e.dA, ""), e.infra("LU-X", e.dA, "")
	uid := e.person("llock", "lab.view")
	plan := e.plan("Plan Sperre ", plant, "", false, "each", d10("d"))
	e.exec(`UPDATE lab_plans SET trig_ev_start = true, trig_since = NOW() - interval '2 hours' WHERE id = $1::uuid`, plan)
	stop := func() {
		e.exec(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, created_by) VALUES ($1::uuid, NOW() - interval '60 minutes', clock_timestamp() - interval '1 minute', $2::uuid)`, plant, uid)
	}
	cause := func() labCause {
		t.Helper()
		list, err := labEventsOpen(e.ctx, e.pool, time.Now(), plan, "")
		if err != nil || len(list) != 1 {
			t.Fatalf("Anlässe: %v %v", list, err)
		}
		return list[0]
	}
	orders := func() int {
		return e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plan)
	}
	stop()
	c := cause()
	e.exec(`UPDATE lab_plans SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, plan, other)
	e.must(e.h.labFire(e.ctx, c, time.Now()))
	e.exec(`UPDATE lab_plans SET infrastructure_id = $2::uuid, trig_since = NOW() WHERE id = $1::uuid`, plan, plant)
	e.must(e.h.labFire(e.ctx, c, time.Now()))
	if n := orders(); n != 0 {
		t.Fatalf("geänderter Plan löst trotzdem aus: %d", n)
	}
	e.exec(`UPDATE lab_plans SET trig_since = NOW() - interval '2 hours' WHERE id = $1::uuid`, plan)
	e.must(e.h.labFire(e.ctx, c, time.Now()))
	if n := orders(); n != 1 {
		t.Fatalf("gültiger Anlass: %d Aufträge", n)
	}
	// Auftrag wird gerade abgelehnt, während der nächste Anlass kommt
	stop()
	c = cause()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	_, err = tx.Exec(e.ctx, `UPDATE lab_orders SET status = 'rejected' WHERE plan_id = $1::uuid`, plan)
	e.must(err)
	done := make(chan error, 1)
	go func() { done <- e.h.labFire(e.ctx, c, time.Now()) }()
	select {
	case err := <-done:
		t.Errorf("hat nicht auf die Ablehnung gewartet: %v", err)
	case <-time.After(700 * time.Millisecond):
		e.must(tx.Commit(e.ctx))
		e.must(<-done)
	}
	if n := orders(); n != 2 {
		t.Errorf("nach der Ablehnung: %d Aufträge, erwartet 2", n)
	}
}

// Befund 6: Wer nur beantragen darf, erfährt Annahme und Ablehnung samt Grund – ohne Verweis und ohne Anlage.
func TestLabApplicantWithoutViewGetsAnswer(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LAnlageGeheim", e.dA, "")
	plan := e.plan("Plan Antwort ", plant, "", false, "each", d10("d"))
	worker := e.person("lonly", "lab.request@"+e.dA)
	tester := e.person("lansw", "lab.view@"+e.dA, "lab.test@"+e.dA)
	e.inRepoRoot()
	apply := func(title string) string {
		t.Helper()
		e.serve("/lab/apply", e.h.LabApplyWeb, e.req("POST", "/lab/apply", worker, url.Values{"plan_id": {plan}, "title": {title + e.sfx}}))
		return e.id(`SELECT id::text FROM lab_orders WHERE title = $1`, title+e.sfx)
	}
	yes, no := apply("Ja "), apply("Nein ")
	e.okStep("annehmen", e.h.LabAcceptWeb, yes, "accept", tester, nil)
	e.okStep("ablehnen", e.h.LabDeclineWeb, no, "decline", tester, url.Values{"reason": {"Maschine steht"}})
	if e.told(worker, "Antrag ist angenommen") != 1 || e.told(worker, "Maschine steht") != 1 {
		t.Error("Antwort an den Antragsteller fehlt")
	}
	if e.told(worker, "/lab/") != 0 || e.told(worker, "LAnlageGeheim") != 0 || e.told(worker, "Probe angefordert") != 0 {
		t.Error("der Antragsteller erfährt mehr als die Antwort")
	}
}

// Befund 7: Abbruch nach dem Commit – der Lauf holt die Nachricht nach, niemand bekommt sie zweimal.
func TestLabNoticesSurviveAbort(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LM", e.dA, "")
	plan := e.plan("Plan Nachricht ", plant, "", false, "each", d10("d"))
	a, b := e.person("lmsga", "lab.view@"+e.dA), e.person("lmsgb", "lab.view@"+e.dA)
	g := e.group("Bringer M", a, b)
	order := func(status, result string) string {
		return e.id(`INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id, status, result, evaluated_at, sample_group_id, lab_group_id)
			VALUES ($1::uuid, 'x', $2, $3::uuid, $4, NULLIF($5,''), NOW(), $6::uuid, $6::uuid) RETURNING id::text`, plan, "Nachricht "+e.sfx, plant, status, result, g)
	}
	notice := func(order, kind, age string) string {
		return e.id(`INSERT INTO lab_notices (order_id, kind, created_at) VALUES ($1::uuid, $2, NOW() - $3::text::interval) RETURNING id::text`, order, kind, age)
	}
	run := func() { t.Helper(); e.must(e.h.runLabTriggers(e.ctx, time.Now())) }
	ask, nok, late, fresh := order("requested", ""), order("done", "nok"), order("delivered", ""), order("requested", "")
	half := notice(ask, "ask", "20 minutes") // abgebrochen, nachdem a sie schon hatte
	e.exec(`UPDATE lab_notices SET started_at = NOW() - interval '15 minutes' WHERE id = $1::uuid`, half)
	e.exec(`INSERT INTO lab_notice_sent (notice_id, user_id) VALUES ($1::uuid, $2::uuid)`, half, a)
	notice(nok, "nok", "5 minutes")
	notice(late, "ask", "5 minutes")
	notice(fresh, "ask", "1 second")
	run()
	run()
	link := func(uid, order string) int { return e.told(uid, "/lab/"+order) }
	if link(a, ask) != 0 || link(b, ask) != 1 {
		t.Errorf("halber Versand: a %d, b %d", link(a, ask), link(b, ask))
	}
	if link(a, nok) != 1 || link(b, nok) != 1 {
		t.Errorf("Ergebnis: %d %d", link(a, nok), link(b, nok))
	}
	if link(a, late) != 0 {
		t.Error("Probe schon da und trotzdem angefordert")
	}
	if link(a, fresh) != 0 {
		t.Error("frische Nachricht dem laufenden Schritt weggenommen")
	}
	if n := e.count(`SELECT COUNT(*) FROM lab_notices WHERE order_id = ANY($1::uuid[])`, []string{ask, nok, late}); n != 0 {
		t.Errorf("%d Vermerke übrig", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND action = 'requested' AND message LIKE '%2 Personen%'`, ask); n != 1 {
		t.Error("Verlauf zum nachgeholten Versand fehlt")
	}
}

// Befunde 8 und 10: eine Reihe Nachprüfungen, die mit i.O. endet.
func TestLabRecheckChainSettled(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LR", e.dA, "")
	plan := e.plan("Plan Reihe ", plant, "", false, "each", d10("d"))
	u := e.person("lchain", "lab.view", "lab.test", "lab.release", "lab.admin")
	e.inRepoRoot()
	chain := func(results ...string) []string { // der erste ist der Ursprung, im Abstand von einer Minute bewertet
		var ids []string
		for i, res := range results {
			origin := ""
			if i > 0 {
				origin = ids[0]
			}
			ids = append(ids, e.id(`INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id, status, result, evaluated_at, created_at, on_nok_warn, origin_order_id)
				VALUES ($1::uuid, 'x', $2, $3::uuid, 'done', $4, NOW() - interval '1 hour' + make_interval(mins => $5), NOW() - interval '2 hours' + make_interval(mins => $5), true, NULLIF($6,'')::uuid) RETURNING id::text`,
				plan, "Reihe "+e.sfx, plant, res, i, origin))
		}
		return ids
	}
	warns := func(ids []string) int {
		return e.count(`SELECT COUNT(*) FROM lab_orders o WHERE o.id = ANY($1::uuid[]) AND `+labWarnSQL("o"), ids)
	}
	ids := chain("nok", "nok", "ok")
	for _, id := range ids[:2] {
		if w := e.post(e.h.LabRecheckWeb, id, "recheck", u, url.Values{}); !strings.Contains(locQuery(w, "fehler"), "nicht mehr nötig") {
			t.Errorf("Nachprüfung trotz i.O.: %s", w.Header().Get("Location"))
		}
	}
	if v := e.h.labFlowFor(e.req("GET", "/", u, nil), "de", ids[0]); v == nil || v.MayRecheck {
		t.Error("Knopf „Nachprüfung anlegen“ trotz i.O.")
	}
	del := func(id string) {
		t.Helper()
		if w := e.post(e.h.LabDeleteWeb, id, "delete", u, url.Values{}); !strings.HasPrefix(w.Header().Get("Location"), "/lab?msg=") {
			t.Fatalf("löschen: %s", w.Header().Get("Location"))
		}
	}
	del(ids[0]) // Ursprung weg: die Reihe bleibt zusammen
	if n := warns(ids); n != 0 {
		t.Errorf("Löschen des Ursprungs belebt %d Warnungen wieder", n)
	}
	del(ids[2]) // auch das i.O. weg: erledigt bleibt erledigt
	if n := warns(ids); n != 0 {
		t.Errorf("Löschen des i.O. belebt %d Warnungen wieder", n)
	}
	for _, id := range ids[1:2] { // … und eine neue Nachprüfung gibt es trotzdem nicht
		if w := e.post(e.h.LabRecheckWeb, id, "recheck", u, url.Values{}); !strings.Contains(locQuery(w, "fehler"), "nicht mehr nötig") {
			t.Errorf("Nachprüfung nach gelöschtem i.O.: %s", w.Header().Get("Location"))
		}
		if v := e.h.labFlowFor(e.req("GET", "/", u, nil), "de", id); v == nil || v.MayRecheck {
			t.Error("Knopf „Nachprüfung anlegen“ nach gelöschtem i.O.")
		}
	}
	open := chain("nok", "nok") // nicht erledigt: die Warnung bleibt auch nach dem Löschen des Ursprungs
	del(open[0])
	if n := warns(open); n != 1 {
		t.Errorf("offene Warnung verschwunden: %d", n)
	}
	e.okStep("Nachprüfung", e.h.LabRecheckWeb, open[1], "recheck", u, nil)
}

// Befund 9: Ticket und Ursprungsauftrag ohne Leserecht – weder Nummer noch Existenz.
func TestLabLinkedRecordsHidden(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LV", e.dA, "")
	plan := e.plan("Plan Verknüpft ", plant, "", false, "each", d10("d"))
	boss := e.person("lvboss", "lab.view", "lab.test", "lab.release", "tickets.view", "infrastructure.view")
	plain := e.person("lvplain", "lab.view@"+e.dA)
	e.frameNew(boss, plain)
	e.inRepoRoot()
	o, loc := e.createOrder(boss, plan, plant, "1")
	if o == "" {
		t.Fatal(loc)
	}
	e.okStep("Werte", e.h.LabValuesWeb, o, "values", boss, url.Values{"v_1_" + e.featureID(o, "d"): {"12"}})
	e.okStep("Bewerten", e.h.LabEvaluateWeb, o, "evaluate", boss, nil)
	e.okStep("Ticket", e.h.LabTicketWeb, o, "ticket", boss, nil)
	next := e.id(`SELECT id::text FROM lab_orders WHERE origin_order_id = $1::uuid`, o)
	ticket := vorgNr("ticket", e.count(`SELECT number FROM tickets WHERE id = (SELECT ticket_id FROM lab_orders WHERE id = $1::uuid)`, o))
	page := func(id, tab, uid string) string {
		t.Helper()
		w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+id+"?tab="+tab, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Seite: %d", w.Code)
		}
		return w.Body.String()
	}
	if p := page(o, "overview", boss); !strings.Contains(p, ticket) || !strings.Contains(p, "<dt>Ticket</dt>") {
		t.Error("mit Recht fehlt das Ticket")
	}
	if p := page(o, "overview", plain); strings.Contains(p, ticket) || strings.Contains(p, "<dt>Ticket</dt>") {
		t.Error("Ticket ohne Leserecht gezeigt")
	}
	if p := page(o, "history", plain); strings.Contains(p, "Ticket angelegt") || strings.Contains(p, ticket) {
		t.Error("Historie nennt das Ticket ohne Leserecht")
	}
	if p := page(o, "history", boss); !strings.Contains(p, "Ticket angelegt") {
		t.Error("Historie ohne den Eintrag zum Ticket")
	}
	number := e.orderCol(o, "number")
	if p := page(next, "overview", plain); !strings.Contains(p, number) {
		t.Error("sichtbarer Ursprungsauftrag fehlt")
	}
	e.exec(`UPDATE lab_orders SET dept_ids = ARRAY[$2::uuid] WHERE id = $1::uuid`, o, e.dB)
	for _, tab := range []string{"overview", "history"} {
		if p := page(next, tab, plain); strings.Contains(p, number) || strings.Contains(p, "Nachprüfung zu") || strings.Contains(p, "<dd>Nachprüfung</dd>") {
			t.Errorf("%s verrät den Ursprungsauftrag", tab)
		}
	}
}

// Nachprüfung 1: Der Zeitpunkt kam aus einer alten Einstellung – auch wenn er nach trig_since liegt, entsteht kein Auftrag.
func TestLabIntervalChangedUnderLock(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LI", e.dA, "")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, workLocation)
	for name, change := range map[string]string{
		"uhrzeit": `trig_at = '09:00'`, "abstand": `trig_interval = 'days', trig_every_days = 7`, "aus": `trig_interval = ''`,
	} {
		plan := e.plan("Plan Slot "+name+" ", plant, "", false, "each", d10("d"))
		e.exec(`UPDATE lab_plans SET trig_interval = 'daily', trig_at = '06:00', trig_from = '2026-12-25', trig_since = $2 WHERE id = $1::uuid`, plan, now.AddDate(0, 0, -5))
		list, err := labDueSlots(e.ctx, e.pool, now, plan)
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: Zeitpunkte %v %v", name, list, err)
		}
		orders := func() int {
			return e.count(`SELECT COUNT(*) FROM lab_orders WHERE plan_id = $1::uuid`, plan)
		}
		e.exec(`UPDATE lab_plans SET `+change+` WHERE id = $1::uuid`, plan)
		e.must(e.h.labFire(e.ctx, list[0], now))
		if orders() != 0 {
			t.Errorf("%s: Auftrag aus der alten Einstellung", name)
		}
		e.exec(`UPDATE lab_plans SET trig_interval = 'daily', trig_every_days = 1, trig_at = '06:00' WHERE id = $1::uuid`, plan)
		e.must(e.h.labFire(e.ctx, list[0], now))
		e.must(e.h.labFire(e.ctx, list[0], now))
		if n := orders(); n != 1 {
			t.Errorf("%s: gültiger Zeitpunkt ergibt %d Aufträge", name, n)
		}
	}
}

// Nachprüfungen 3 und 4: gespeicherter Grund, alte und neue Einträge der Historie und die n.i.O.-Nachricht nennen eine andere
// Prüfung der Reihe nur mit Leserecht genau dort.
func TestLabChainTextsNeedSight(t *testing.T) {
	e := newLabFlowEnv(t)
	plant := e.infra("LT", e.dA, "")
	plan := e.plan("Plan Texte ", plant, "", false, "each", d10("d"))
	boss, plain := e.person("ltboss", "lab.view"), e.person("ltplain", "lab.view@"+e.dA)
	e.frameNew(boss, plain)
	e.inRepoRoot()
	g := e.group("Labor T", boss, plain)
	order := func(dept, origin, reason, status, at string) (id, number string) {
		id = e.id(`INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id, status, result, evaluated_at, created_at, trig, trig_reason, origin_order_id, sample_group_id, lab_group_id)
			VALUES ($1::uuid, 'x', $2, $3::uuid, $4::text, CASE WHEN $4::text = 'done' THEN 'nok' END, NOW(), $5::timestamptz, CASE WHEN $6::text = '' THEN 'manual' ELSE 'recheck' END, $7, NULLIF($6::text,'')::uuid, $8::uuid, $8::uuid) RETURNING id::text`,
			plan, "Texte "+e.sfx, plant, status, at, origin, reason, g)
		e.exec(`UPDATE lab_orders SET dept_ids = ARRAY[$2::uuid] WHERE id = $1::uuid`, id, dept)
		return id, e.orderCol(id, "number")
	}
	hist := func(id, action, text, at string) {
		e.exec(`INSERT INTO record_history (ref_type, ref_id, action, message, created_at) VALUES ($1, $2::uuid, $3, $4, $5::timestamptz)`, labOrderRef, id, action, text, at)
	}
	root, rootNo := order(e.dA, "", "", "done", "2026-12-30 08:00+01")
	_, seenNo := order(e.dA, root, "", "rejected", "2026-12-30 09:00+01")
	// offen und in der fremden Abteilung
	_, lockedNo := order(e.dB, root, "", "requested", "2026-12-30 10:00+01")
	hist(root, "recheck", "Nachprüfung "+seenNo+" angelegt", "2026-12-30 09:00:01+01") // alte Fassung, mit Nummer
	hist(root, "recheck", "Nachprüfung "+lockedNo+" angelegt", "2026-12-30 10:00:01+01")
	hist(root, "recheck", "Nachprüfung angelegt", "2026-12-30 09:00+01") // neue Fassung, über den Zeitpunkt
	hist(root, "recheck", "Nachprüfung angelegt", "2026-12-30 10:00+01")
	page := func(id, tab, uid string) string {
		t.Helper()
		w := e.serve("/lab/{id}", e.h.LabOrderPage, e.req("GET", "/lab/"+id+"?tab="+tab, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Seite: %d", w.Code)
		}
		return w.Body.String()
	}
	if p := page(root, "history", boss); !strings.Contains(p, lockedNo) || !strings.Contains(p, seenNo) || strings.Count(p, "Nachprüfung angelegt") != 2 {
		t.Error("mit Recht fehlen Einträge")
	}
	if p := page(root, "history", plain); strings.Contains(p, lockedNo) || !strings.Contains(p, seenNo) || strings.Count(p, "Nachprüfung angelegt") != 1 {
		t.Error("Historie: gesperrte Nachprüfung genannt oder sichtbare verschwiegen")
	}
	// n.i.O.-Nachricht am Ursprung
	e.exec(`INSERT INTO lab_notices (order_id, kind) VALUES ($1::uuid, 'nok')`, root)
	e.h.labSendNotices(root)
	if e.told(boss, "Nachprüfung ist angefordert") != 1 || e.told(plain, "Nachprüfung ist angefordert") != 0 || e.told(plain, "/lab/"+root) != 1 {
		t.Error("n.i.O.-Nachricht verrät die gesperrte Nachprüfung oder fehlt")
	}
	// Grund und alter Eintrag einer Nachprüfung, deren Ursprung gesperrt ist
	child, _ := order(e.dA, root, "Nachprüfung zu "+rootNo, "requested", "2026-12-30 11:00+01")
	hist(child, "created", "Nachprüfung zu "+rootNo+" angelegt", "2026-12-30 11:00:01+01")
	for _, tab := range []string{"overview", "history"} {
		if p := page(child, tab, plain); !strings.Contains(p, "Nachprüfung zu "+rootNo) {
			t.Errorf("%s: mit Recht am Ursprung fehlt der Text", tab)
		}
	}
	e.exec(`UPDATE lab_orders SET dept_ids = ARRAY[$2::uuid] WHERE id = $1::uuid`, root, e.dB)
	for _, tab := range []string{"overview", "history"} {
		if p := page(child, tab, plain); strings.Contains(p, rootNo) {
			t.Errorf("%s verrät den Ursprung", tab)
		}
	}
	e.exec(`INSERT INTO lab_notices (order_id, kind) VALUES ($1::uuid, 'ask')`, child)
	e.h.labSendNotices(child)
	if e.told(boss, "Nachprüfung zu "+rootNo) != 1 || e.told(plain, rootNo) != 1 || e.told(plain, "/lab/"+child) != 1 {
		t.Error("Probenanforderung: Grund ohne Recht am Ursprung, oder Nachricht fehlt") // die eine Nennung ist die n.i.O.-Nachricht von oben
	}
}

// Befund 4: Die Stammabteilung eines Administrators gilt auch auf der Tafel – für Vorgänge und Laborwarnungen.
func TestBoardAdminHome(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, infA, infB := e.adminHome(t)
	h.jwtSecret = "test-geheim"
	h.users = users.NewService(users.NewRepository(e.pool), h.jwtSecret, 1)
	h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	h.tickets, h.tasks = tickets.NewService(tickets.NewRepository(e.pool)), tasks.NewService(tasks.NewRepository(e.pool))
	h.faults, h.maint = faults.NewService(faults.NewRepository(e.pool), nil), maintenance.NewService(maintenance.NewRepository(e.pool))
	ids := map[string]string{}
	for name, infra := range map[string]string{"A": infA, "B": infB} {
		ids[name] = e.id(`INSERT INTO tickets (title, description, status, created_by, infrastructure_id) SELECT $1, '', 'open', id, $2::uuid FROM users WHERE is_bot ORDER BY id LIMIT 1 RETURNING id::text`, "Tafel"+name+e.sfx, infra)
		ids["lab"+name] = e.id(`INSERT INTO lab_orders (plan_name, title, infrastructure_id, status, result, evaluated_at, on_nok_warn) VALUES ('x', $1, $2::uuid, 'done', 'nok', NOW(), true) RETURNING id::text`, "Tafel"+name+e.sfx, infra)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM tickets WHERE title LIKE 'Tafel%' || $1`, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM lab_orders WHERE title LIKE 'Tafel%' || $1`, e.sfx)
	})
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": u.ID, "role": "admin", "iat": time.Now().Add(time.Minute).Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte(h.jwtSecret))
	e.must(err)
	load := func() (tickets, labs string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/global/data", nil)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		w := httptest.NewRecorder()
		h.GlobalDashboardData(w, r)
		var d GlobalDashboardData
		e.must(json.Unmarshal(w.Body.Bytes(), &d))
		if d.Guest {
			t.Fatal("Sitzung nicht erkannt")
		}
		for _, name := range []string{"A", "B"} {
			for _, it := range d.Items {
				if it.ID == ids[name] {
					tickets += name
				}
			}
			gantt := false
			for _, g := range d.GanttItems {
				gantt = gantt || g.ID == ids[name]
			}
			if gantt != strings.Contains(tickets, name) {
				t.Errorf("Zeitstrahl und Liste uneins bei Ticket %s", name)
			}
			for _, l := range d.LabWarnings {
				if l.URL == "/lab/"+ids["lab"+name] {
					labs += name
				}
			}
		}
		return
	}
	if tickets, labs := load(); tickets != "A" || labs != "A" {
		t.Errorf("Stammabteilung: Tickets %q, Labor %q, erwartet jeweils A", tickets, labs)
	}
	e.setting(adminHomeSetting, "off")
	adminHomeModeCache.Lock()
	adminHomeModeCache.val = ""
	adminHomeModeCache.Unlock()
	if tickets, labs := load(); tickets != "AB" || labs != "AB" {
		t.Errorf("ohne Grenze: Tickets %q, Labor %q", tickets, labs)
	}
}
