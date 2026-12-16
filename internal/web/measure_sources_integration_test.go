//go:build integration

// Quelle an der Messgröße (Messwert-Import Teil 1): Übernahme im Abstand, Prüffälle, „Zähler darf
// rückwärts laufen“, Rechte, Wartungsauftrag und Löschschutz.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MeasureSource ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
)

type srcEnv struct {
	*readEnv
	conn, hoursMap, pressMap string
	t0                       time.Time // vor drei Tagen mittags
}

func newSrcEnv(t *testing.T) *srcEnv {
	e := &srcEnv{readEnv: newReadEnv(t)}
	d := time.Now().AddDate(0, 0, -3)
	e.t0 = time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, time.Local)
	e.conn = e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mqtt', 'Q ' || $1::text) RETURNING id::text`, e.sfx)
	// vor den Aufräumern von newReadEnv: mit der Verbindung verschwinden Zuordnungen und Quellen
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE id = $1::uuid`, e.conn)
	})
	e.hoursMap = e.mapping(e.asset, "stunden")
	e.pressMap = e.mapping(e.asset, "druck")
	return e
}

func (e *srcEnv) mapping(asset, ref string) string {
	return e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name) VALUES ($1::uuid, $2 || $3::text, $4::uuid, $2)
		RETURNING id::text`, e.conn, ref, e.sfx, asset)
}

func (e *srcEnv) source(field, mapping, every string, factor, offset float64) {
	e.exec(`INSERT INTO measure_sources (infrastructure_id, field_id, mapping_id, factor, value_offset, every, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid)`, e.asset, field, mapping, factor, offset, every, e.user)
}

func (e *srcEnv) deliver(mapping, value string, at time.Time) {
	e.exec(`UPDATE import_mappings SET last_value = $2, last_received_at = $3 WHERE id = $1::uuid`, mapping, value, at)
}

// step: Wert liefern und den Lauf zum selben Zeitpunkt ausführen.
func (e *srcEnv) step(mapping, value string, at time.Time) int {
	e.t.Helper()
	e.deliver(mapping, value, at)
	return e.run(at)
}

func (e *srcEnv) run(now time.Time) int {
	e.t.Helper()
	n, err := e.h.runMeasureSources(e.ctx, now)
	e.must(err)
	return n
}

func (e *srcEnv) values(field string) string {
	e.t.Helper()
	var s string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(value, ' ' ORDER BY measured_at, entered_at), '') FROM asset_readings
		WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL`, e.asset, field).Scan(&s))
	return s
}

// hold: offener Prüffall (Art, Kennung).
func (e *srcEnv) hold(field string) (kind, token string) {
	e.t.Helper()
	var since *time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(hold_kind, ''), hold_since FROM measure_sources
		WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, e.asset, field).Scan(&kind, &since))
	if since != nil {
		token = since.UTC().Format(time.RFC3339Nano)
	}
	return kind, token
}

func (e *srcEnv) decide(field, token, action, note string) error {
	_, id, alarm, err := e.h.decideSource(e.ctx, e.asset, field, token, action, note, e.user, e.t0)
	if err == nil {
		e.h.afterReadingTicket(e.ctx, id, e.user, alarm)
	}
	return err
}

func TestMeasureSourceTakesByInterval(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.hours, e.hoursMap, "day", 1.0/3600, 10)
	b := e.t0
	if n := e.step(e.hoursMap, "7200", b); n != 1 {
		t.Fatalf("erster Wert: %d", n)
	}
	if got := e.values(e.hours); got != "12" {
		t.Fatalf("Umrechnung: %q", got)
	}
	var source, by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT source, COALESCE(entered_by::text, '') FROM asset_readings WHERE infrastructure_id = $1::uuid`,
		e.asset).Scan(&source, &by))
	if source != "import" || by != "" {
		t.Errorf("Quelle %q, Person %q", source, by)
	}
	// derselbe Tag: nichts; nächster Tag: der jüngste Wert
	e.step(e.hoursMap, "10800", b.Add(time.Hour))
	e.step(e.hoursMap, "14400", b.Add(2*time.Hour))
	if got := e.values(e.hours); got != "12" {
		t.Fatalf("Abstand nicht eingehalten: %q", got)
	}
	if n := e.run(b.AddDate(0, 0, 1)); n != 1 || e.values(e.hours) != "12 14" {
		t.Fatalf("nächster Tag: %d %q", n, e.values(e.hours))
	}
	// ohne neue Daten wird nichts wiederholt, ein unveränderter Zählerstand nicht geschrieben
	e.run(b.AddDate(0, 0, 2))
	e.step(e.hoursMap, "14400", b.AddDate(0, 0, 2).Add(time.Hour))
	if got := e.values(e.hours); got != "12 14" {
		t.Errorf("Zähler unverändert: %q", got)
	}

	// Messwert: einmal je Abstand, auch unverändert
	e.source(e.press, e.pressMap, "day", 1, 0)
	e.step(e.pressMap, "4.5", b)
	e.step(e.pressMap, "4.5", b.Add(time.Hour))
	e.step(e.pressMap, "4.5", b.AddDate(0, 0, 1))
	if got := e.values(e.press); got != "4.5 4.5" {
		t.Errorf("Messwert: %q", got)
	}
}

func TestMeasureSourceLimitTakenAtOnce(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.press, e.pressMap, "month", 1, 0)
	b := e.t0
	e.step(e.pressMap, "4", b)
	e.step(e.pressMap, "5", b.Add(time.Hour)) // in den Grenzen: erst im nächsten Abstand
	e.step(e.pressMap, "9", b.Add(2*time.Hour))
	if got := e.values(e.press); got != "4 9" {
		t.Fatalf("Grenzverletzung sofort: %q", got)
	}
	if n := e.count(`SELECT COUNT(*) FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid`, e.asset); n != 1 {
		t.Errorf("Tickets %d", n)
	}
	// zurück in die Grenzen und wieder heraus: höchstens einmal am Tag
	e.step(e.pressMap, "4", b.Add(3*time.Hour))
	e.step(e.pressMap, "10", b.Add(4*time.Hour))
	if got := e.values(e.press); got != "4 9" {
		t.Errorf("nur einmal am Tag: %q", got)
	}
}

// Bleibt der Wert außerhalb, entsteht mit den weiteren Übernahmen weder ein Kommentar noch nach dem
// Schließen ein neues Ticket; erst wieder, wenn er zwischendurch in Ordnung war, höchstens einmal am Tag.
func TestMeasureSourceTicketOnlyOnChange(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.press, e.pressMap, "hour", 1, 0)
	b := e.t0.Add(-8 * time.Hour)
	tickets := func() int {
		return e.count(`SELECT COUNT(*) FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid`, e.asset)
	}
	comments := func() int {
		return e.count(`SELECT COUNT(*) FROM ticket_comments WHERE ticket_id IN (SELECT ticket_id FROM asset_reading_tickets
			WHERE infrastructure_id = $1::uuid) AND text LIKE 'Erneut:%'`, e.asset)
	}
	e.step(e.pressMap, "9", b)
	e.step(e.pressMap, "9", b.Add(time.Hour))
	e.step(e.pressMap, "9.5", b.Add(2*time.Hour))
	if e.values(e.press) != "9 9 9.5" || tickets() != 1 || comments() != 0 {
		t.Fatalf("bleibt außerhalb: %q, %d Tickets, %d Kommentare", e.values(e.press), tickets(), comments())
	}
	e.exec(`UPDATE tickets SET status = 'closed' WHERE id IN (SELECT ticket_id FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid)`, e.asset)
	e.step(e.pressMap, "9", b.Add(3*time.Hour))
	e.step(e.pressMap, "4", b.Add(4*time.Hour))
	e.step(e.pressMap, "9", b.Add(5*time.Hour))
	if tickets() != 1 {
		t.Errorf("am selben Tag: %d Tickets", tickets())
	}
	e.step(e.pressMap, "4", b.AddDate(0, 0, 1))
	e.step(e.pressMap, "9", b.AddDate(0, 0, 1).Add(time.Hour))
	if tickets() != 2 {
		t.Errorf("am nächsten Tag neu außerhalb: %d Tickets", tickets())
	}
}

func TestMeasureSourceOldValueNoTicket(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.press, e.pressMap, "day", 1, 0)
	e.step(e.pressMap, "9", time.Now().AddDate(0, 0, -10))
	if e.values(e.press) != "9" || e.count(`SELECT COUNT(*) FROM asset_reading_tickets WHERE infrastructure_id = $1::uuid`, e.asset) != 0 {
		t.Errorf("alter Wert: %q, Ticket darf nicht entstehen", e.values(e.press))
	}
}

func TestMeasureSourceHolds(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.hours, e.hoursMap, "hour", 1, 0)
	b := e.t0
	e.step(e.hoursMap, "1000", b)

	// rückwärts: nicht speichern, ein Prüffall, nichts Neues bis zur Entscheidung
	e.step(e.hoursMap, "20", b.Add(2*time.Hour))
	kind, token := e.hold(e.hours)
	if kind != readings.HoldLower || e.values(e.hours) != "1000" {
		t.Fatalf("Prüffall rückwärts: %q %q", kind, e.values(e.hours))
	}
	e.step(e.hoursMap, "1100", b.Add(4*time.Hour))
	if _, again := e.hold(e.hours); again != token || e.values(e.hours) != "1000" {
		t.Errorf("während des Prüffalls übernommen: %q", e.values(e.hours))
	}
	if err := e.decide(e.hours, token, "accept", ""); !errors.Is(err, errHoldGone) {
		t.Errorf("falsche Entscheidung: %v", err)
	}
	if err := e.decide(e.hours, token, "reset", ""); err == nil {
		t.Error("Tausch ohne Grund angenommen")
	}
	e.must(e.decide(e.hours, token, "reset", "getauscht"))
	if e.values(e.hours) != "1000 20" || e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND meter_reset AND entered_by = $2::uuid`,
		e.asset, e.user) != 1 {
		t.Fatalf("Tausch: %q", e.values(e.hours))
	}
	if err := e.decide(e.hours, token, "reset", "getauscht"); !errors.Is(err, errHoldGone) {
		t.Errorf("zweimal entschieden: %v", err)
	}

	// Anstieg über dem Höchstwert
	e.step(e.hoursMap, "9000", b.Add(6*time.Hour))
	kind, token = e.hold(e.hours)
	if kind != readings.HoldRise {
		t.Fatalf("Anstieg: %q", kind)
	}
	e.must(e.decide(e.hours, token, "accept", ""))
	if e.values(e.hours) != "1000 20 9000" {
		t.Errorf("trotzdem übernehmen: %q", e.values(e.hours))
	}

	// keine Zahl: verwerfen, erst im nächsten Abstand wieder ein Fall
	e.step(e.hoursMap, "offline", b.Add(8*time.Hour))
	kind, token = e.hold(e.hours)
	if kind != readings.HoldInvalid {
		t.Fatalf("keine Zahl: %q", kind)
	}
	e.must(e.decide(e.hours, token, "discard", ""))
	e.run(time.Now())
	if k, _ := e.hold(e.hours); k != "" {
		t.Errorf("verworfener Wert kommt wieder: %q", k)
	}

	// ein eingetragener Wert erledigt den Prüffall
	e.step(e.hoursMap, "5", b.Add(10*time.Hour))
	if k, _ := e.hold(e.hours); k != readings.HoldLower {
		t.Fatalf("Prüffall: %q", k)
	}
	e.must(e.write(e.hours, "9001", time.Time{}))
	e.run(time.Now())
	if k, _ := e.hold(e.hours); k != "" {
		t.Errorf("Prüffall nach Handeintrag: %q", k)
	}
	// benachrichtigt: je Prüffall einmal (vier Fälle)
	if n := e.count(`SELECT COUNT(*) FROM chat_messages WHERE user_id = $1::uuid AND body LIKE '%' || $2 || '%'`, pdhSystemUserID, e.asset); n != 4 {
		t.Errorf("Hinweise %d, erwartet 4", n)
	}
}

func TestMeasureSourceBackward(t *testing.T) {
	e := newSrcEnv(t)
	now := time.Now()
	e.exec(`UPDATE field_measures SET allow_backward = true WHERE field_id = $1::uuid`, e.hours)
	e.must(e.write(e.hours, "1000", now.AddDate(0, 0, -30)))
	every := e.counterPlan(maintenance.CounterEvery, 500, nil)
	reach := e.counterPlan(maintenance.CounterReach, 1200, nil)
	open := func(plan string) int {
		return e.count(`SELECT COUNT(*) FROM maintenance_tasks WHERE plan_id = $1::uuid AND status IN ('open','in_progress','pending')`, plan)
	}
	// kleiner ohne Rückfrage, ohne Tausch; die Basis bleibt
	e.must(e.write(e.hours, "900", now.AddDate(0, 0, -20)))
	if !eqNum(e.base(every), 1000) || e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND meter_reset`, e.asset) != 0 {
		t.Fatalf("Basis %v", e.base(every))
	}
	// rückdatiert und größer als ein später erfasster Stand: angenommen
	e.must(e.write(e.hours, "950", now.AddDate(0, 0, -25)))
	// gezählt wird netto: 1000 → 900 → 1300 sind 300, nicht 400
	e.must(e.write(e.hours, "990", now.AddDate(0, 0, -19)))
	e.must(e.write(e.hours, "1090", now.AddDate(0, 0, -18)))
	e.must(e.write(e.hours, "1190", now.AddDate(0, 0, -17)))
	e.must(e.write(e.hours, "1290", now.AddDate(0, 0, -16)))
	if open(every) != 0 {
		t.Error("alle 500: netto erst 290")
	}
	if open(reach) != 1 {
		t.Errorf("ab 1200: %d offene Aufträge", open(reach))
	}
	// darunter und wieder darüber: es bleibt bei einem offenen Auftrag je Plan
	e.must(e.write(e.hours, "1100", now.AddDate(0, 0, -15)))
	e.must(e.write(e.hours, "1200", now.AddDate(0, 0, -14)))
	if open(reach) != 1 {
		t.Errorf("Auftrag doppelt: %d", open(reach))
	}
	// Anstieg über dem Höchstwert fragt weiter nach
	var rise *readings.RiseError
	if err := e.write(e.hours, "9000", now.AddDate(0, 0, -13)); !errors.As(err, &rise) {
		t.Errorf("Anstieg: %v", err)
	}
	// ein Tausch lässt sich ungültig setzen, auch wenn spätere kleinere Stände folgen
	e.must(e.write(e.hours, "10", now.AddDate(0, 0, -12), func(x *readings.Entry) { x.Reset, x.Note = true, "getauscht" }))
	e.must(e.write(e.hours, "5", now.AddDate(0, 0, -11)))
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(readings.Void(e.ctx, tx, e.readingID("10"), e.user, "doch nicht getauscht"))
	e.must(tx.Commit(e.ctx))
	// die Quelle übernimmt kleinere Werte ohne Prüffall
	e.source(e.hours, e.hoursMap, "hour", 1, 0)
	e.step(e.hoursMap, "800", now.Add(-time.Hour))
	if k, _ := e.hold(e.hours); k != "" || !strings.HasSuffix(e.values(e.hours), " 800") {
		t.Errorf("Quelle rückwärts: %q %q", k, e.values(e.hours))
	}
	// Abweichung an der Anlage: nein schlägt die Vorgabe
	e.exec(`INSERT INTO infra_measures (infrastructure_id, field_id, allow_backward) VALUES ($1::uuid, $2::uuid, false)`, e.asset, e.hours)
	var lower *readings.LowerError
	if err := e.write(e.hours, "100", time.Time{}); !errors.As(err, &lower) {
		t.Errorf("Anlage ohne Haken: %v", err)
	}
	// Haken erst nach dem Prüffall gesetzt: er erledigt sich und der Wert kommt
	e.step(e.hoursMap, "700", now.Add(-30*time.Minute))
	e.run(now.Add(time.Hour))
	if k, _ := e.hold(e.hours); k != readings.HoldLower {
		t.Fatalf("Prüffall ohne Haken: %q", k)
	}
	e.exec(`UPDATE infra_measures SET allow_backward = NULL WHERE infrastructure_id = $1::uuid`, e.asset)
	e.run(now.Add(time.Hour))
	if k, _ := e.hold(e.hours); k != "" || !strings.HasSuffix(e.values(e.hours), " 700") {
		t.Errorf("nach dem Haken: %q %q", k, e.values(e.hours))
	}
}

func TestMeasureSourceRightsAndScreen(t *testing.T) {
	e := newSrcEnv(t)
	e.inRepoRoot()
	child := e.infra("Antrieb ", e.dA, e.asset)
	other := e.infra("Fremd ", e.dB, "")
	childMap, otherMap := e.mapping(child, "unten"), e.mapping(other, "fremd")
	e.deliver(childMap, "7200", time.Now())
	base := []string{"infrastructure.view@" + e.dA, "infrastructure.edit@" + e.dA}
	noImport := e.person("qa", base...)
	foreign := e.person("qb", "infrastructure.view@"+e.dB, "infrastructure.edit@"+e.dB, "import.read@"+e.dB)
	boss := e.person("qc", append(base, "import.read@"+e.dA, "infrastructure.readings@"+e.dA)...)
	viewer := e.person("qd", "infrastructure.view@"+e.dA)

	path := "/infrastructure/" + e.asset + "/sources/" + e.hours
	save := func(uid, mapping string) (int, string) {
		w := e.serve("/infrastructure/{id}/sources/{field}", e.h.InfraSourceSaveWeb, e.req("POST", path, uid,
			url.Values{"mapping": {mapping}, "factor": {"0,000277777777778"}, "offset": {"0"}, "every": {"day"}}))
		return w.Code, w.Body.String()
	}
	for _, uid := range []string{noImport, foreign, viewer} {
		if code, _ := save(uid, childMap); code != http.StatusForbidden {
			t.Errorf("ohne Recht: %d", code)
		}
	}
	if _, body := save(boss, otherMap); !strings.Contains(body, "Bitte eine Zuordnung") || e.count(`SELECT COUNT(*) FROM measure_sources WHERE infrastructure_id = $1::uuid`, e.asset) != 0 {
		t.Error("Zuordnung einer fremden Anlage angenommen")
	}
	code, body := save(boss, childMap)
	if code != http.StatusOK || !strings.Contains(body, "Quelle gespeichert.") || strings.Contains(body, "fremd"+e.sfx) || !strings.Contains(body, "unten"+e.sfx) {
		t.Fatalf("speichern: %d %s", code, body)
	}
	if e.count(`SELECT COUNT(*) FROM record_history WHERE ref_id = $1::uuid AND message = 'Quelle der Messgröße eingerichtet' AND created_by = $2::uuid`, e.asset, boss) != 1 {
		t.Error("Historie fehlt")
	}
	preview := e.serve("/infrastructure/{id}/sources/{field}/preview", e.h.InfraSourcePreviewWeb,
		e.req("GET", path+"/preview?mapping="+childMap+"&factor=0,000277777777778&offset=0", boss, nil))
	if got := preview.Body.String(); got != "Quelle 7200 → 2 h" {
		t.Errorf("Vorschau %q", got)
	}
	// wer nur ansieht, sieht die Quelle, aber nicht die Zuordnung
	w := e.serve("/infrastructure/{id}/readings", e.h.InfraReadingsWeb, e.req("GET", "/infrastructure/"+e.asset+"/readings", viewer, nil))
	if b := w.Body.String(); !strings.Contains(b, "Kommt aus der Quelle") || strings.Contains(b, "unten"+e.sfx) || strings.Contains(b, "Quelle speichern") {
		t.Errorf("Ansicht: %s", b)
	}
	// Prüffall entscheiden: Recht zum Eintragen
	e.must(e.write(e.hours, "1000", time.Now().AddDate(0, 0, -1)))
	e.run(time.Now())
	kind, token := e.hold(e.hours)
	if kind != readings.HoldLower {
		t.Fatalf("Prüffall: %q", kind)
	}
	decide := func(uid string) int {
		return e.serve("/infrastructure/{id}/sources/{field}/decide", e.h.InfraSourceDecideWeb,
			e.req("POST", path+"/decide", uid, url.Values{"token": {token}, "action": {"discard"}})).Code
	}
	for _, uid := range []string{viewer, foreign} {
		if c := decide(uid); c != http.StatusForbidden {
			t.Errorf("entscheiden ohne Recht: %d", c)
		}
	}
	if c := decide(boss); c != http.StatusOK {
		t.Errorf("entscheiden: %d", c)
	}
	if k, _ := e.hold(e.hours); k != "" {
		t.Error("Prüffall noch offen")
	}
	// entfernen
	e.serve("/infrastructure/{id}/sources/{field}", e.h.InfraSourceSaveWeb, e.req("POST", path, boss, url.Values{"remove": {"1"}}))
	if e.count(`SELECT COUNT(*) FROM measure_sources WHERE infrastructure_id = $1::uuid`, e.asset) != 0 {
		t.Error("Quelle nicht entfernt")
	}
}

func TestMeasureSourceRestsAndGuards(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.hours, e.hoursMap, "day", 1, 0)
	e.deliver(e.hoursMap, "100", e.t0)

	// Löschschutz: Zuordnung und Verbindung bleiben, solange sie Quelle sind
	for _, c := range [][3]string{{"", "mapping", e.hoursMap}, {"Die Verbindung liefert", "connection", e.conn}} {
		if msg := e.h.calcBlockText(e.ctx, c[0], c[1], c[2]); !strings.Contains(msg, "Quelle für Messwerte an") {
			t.Errorf("%s: %q", c[1], msg)
		}
	}
	if msg := e.h.calcBlockText(e.ctx, "Die Abfrage liefert", "source-prefix", e.conn, "stunden"); msg == "" {
		t.Error("Abfrage-Spalten ungeschützt")
	}
	if msg := e.h.calcBlockText(e.ctx, "", "mapping", e.pressMap); msg != "" {
		t.Errorf("freie Zuordnung: %q", msg)
	}

	// inaktiv, im Bau (auch über die übergeordnete Anlage), an der Anlage abgeschaltet
	parent := e.infra("Halle ", e.dA, "")
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, e.asset, parent)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ('Bau ' || $1::text, $2::uuid) RETURNING id::text`, e.sfx, e.user)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE construction_project_id = $1::uuid`, project)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = now() WHERE id = $1::uuid`, parent, project)
	if e.run(e.t0); e.values(e.hours) != "" {
		t.Error("im Bau übernommen")
	}
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, active = false WHERE id = $1::uuid`, parent)
	if e.run(e.t0); e.values(e.hours) != "" {
		t.Error("inaktiv übernommen")
	}
	e.exec(`UPDATE infrastructure SET active = true WHERE id = $1::uuid`, parent)
	// Zuordnung gehört nicht mehr zur Anlage
	e.exec(`UPDATE import_mappings SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.hoursMap, parent)
	if e.run(e.t0); e.values(e.hours) != "" {
		t.Error("fremde Zuordnung übernommen")
	}
	// Zuordnung an einer Unteranlage, die inaktiv oder im Bau ist
	sub := e.infra("Motor ", e.dA, e.asset)
	e.exec(`UPDATE import_mappings SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.hoursMap, sub)
	e.exec(`UPDATE infrastructure SET active = false WHERE id = $1::uuid`, sub)
	if e.run(e.t0); e.values(e.hours) != "" {
		t.Error("inaktive Unteranlage übernommen")
	}
	e.exec(`UPDATE infrastructure SET active = true, construction_project_id = $2::uuid, construction_since = now() WHERE id = $1::uuid`, sub, project)
	if e.run(e.t0); e.values(e.hours) != "" {
		t.Error("Unteranlage im Bau übernommen")
	}
	e.deliver(e.hoursMap, "100", time.Now())
	supplied, err := readings.Supplied(e.ctx, e.pool, e.asset, time.Now())
	e.must(err)
	views, err := e.h.infraSources(e.ctx, e.asset, time.Now())
	e.must(err)
	if supplied[e.hours] || views[e.hours].Supplying || views[e.hours].Note == "" {
		t.Errorf("ruhende Unteranlage gilt als Versorgung: %v %+v", supplied, views[e.hours])
	}
	e.deliver(e.hoursMap, "100", e.t0)
	e.exec(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, sub)
	e.exec(`UPDATE import_mappings SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, e.hoursMap, e.asset)
	if e.run(e.t0); e.values(e.hours) != "100" {
		t.Errorf("danach: %q", e.values(e.hours))
	}
}

func TestMeasureSourceMaintenanceTask(t *testing.T) {
	e := newSrcEnv(t)
	e.source(e.hours, e.hoursMap, "day", 1, 0)
	fields := func() map[string]bool {
		steps, err := e.h.maint.Steps(e.ctx, e.task())
		e.must(err)
		m := map[string]bool{}
		for _, s := range steps {
			m[s.MeasureFieldID] = true
		}
		return m
	}
	if m := fields(); !m[e.hours] {
		t.Error("ohne Daten wird gefragt")
	}
	e.deliver(e.hoursMap, "100", time.Now().Add(-time.Hour))
	if m := fields(); m[e.hours] || !m[e.press] {
		t.Errorf("versorgt: %v", m)
	}
	e.deliver(e.hoursMap, "100", time.Now().AddDate(0, 0, -5))
	if m := fields(); !m[e.hours] {
		t.Error("stille Quelle: wieder fragen")
	}
	e.deliver(e.hoursMap, "100", time.Now().Add(-time.Hour))
	e.exec(`UPDATE measure_sources SET hold_kind = 'invalid', hold_since = now(), hold_at = now() WHERE infrastructure_id = $1::uuid`, e.asset)
	if m := fields(); !m[e.hours] {
		t.Error("Prüffall: wieder fragen")
	}
}
