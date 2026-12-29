//go:build integration

// Rechtskataster: Sperren, gleiche Art, keine Doppelverknüpfung, „gilt nicht“ und ersetzte Vorschriften.
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/infrastructure"
)

// waitBlocked wartet, bis eine Verbindung dieser Datenbank auf eine Sperre wartet.
func (e *legalRegEnv) waitBlocked() {
	e.t.Helper()
	for range 200 {
		if e.n(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	e.t.Fatal("niemand wartet auf eine Sperre")
}

func (e *legalRegEnv) begin() pgx.Tx {
	e.t.Helper()
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.t.Cleanup(func() { _ = tx.Rollback(e.ctx) })
	return tx
}

func (e *legalRegEnv) obligation(plant, title, kind, duty string) string {
	e.t.Helper()
	return e.str(`INSERT INTO infra_obligations (infrastructure_id, kind, title, interval_months, next_due, legal_duty_id)
		VALUES ($1::uuid, $2, $3, 12, '2027-03-01', NULLIF($4, '')::uuid) RETURNING id::text`, plant, kind, title, duty)
}

// form: Prüfpflicht an der Anlage A speichern; liefert die Rückmeldung.
func (e *legalRegEnv) form(oid string, kv ...string) string {
	g := url.Values{"kind": {"inspection"}, "interval_months": {"12"}, "remind_days": {"30"}}
	for i := 0; i+1 < len(kv); i += 2 {
		g.Set(kv[i], kv[i+1])
	}
	pattern, path := "/infrastructure/{id}/obligations", "/infrastructure/"+e.pA+"/obligations"
	if oid != "" {
		pattern, path = pattern+"/{oid}", path+"/"+oid
	}
	loc, _ := url.QueryUnescape(e.serve(pattern, e.h.InfraObligationSaveWeb, e.req("POST", path, e.editor, g)).Header().Get("Location"))
	return loc
}

func (e *legalRegEnv) apply(duty string, kv ...string) (int, string, string) {
	f := url.Values{"schritt": {"anlegen"}, "interval_months": {"12"}, "remind_days": {"30"}, "last_done": {"2026-06-15"}, "stand": {e.stamp(duty)}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Add("anlage", kv[i])
		f.Set("wahl_"+kv[i], kv[i+1])
	}
	return e.call("POST", e.editor, "/rechtsquellen/pflicht/"+duty+"/anwenden", f)
}

// stamp: der Stand der Pflicht, wie ihn die Vorschau mitschickt.
func (e *legalRegEnv) stamp(duty string) string {
	e.t.Helper()
	d, err := e.h.legalDutyByID(e.ctx, duty)
	e.must(err)
	return d.Stamp()
}

// Die Rechte galten der vorher gelesenen Art: Ändert sie jemand, bevor die Sperre greift, wird nichts geschrieben.
func TestLegalRegisterApplyKindChanged(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	tx := e.begin()
	if _, err := tx.Exec(e.ctx, `UPDATE legal_duties SET kind = 'risk_assessment' WHERE id = $1::uuid`, duty); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		code int
		body string
	}
	done := make(chan answer, 1)
	go func() {
		code, _, body := e.apply(duty, e.pA, "neu")
		done <- answer{code, body}
	}()
	e.waitBlocked()
	e.must(tx.Commit(e.ctx))
	a := <-done
	if a.code != http.StatusConflict || !strings.Contains(a.body, "inzwischen geändert") {
		t.Errorf("HTTP %d", a.code)
	}
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.pA); n != 0 {
		t.Errorf("%d Prüfpflichten mit neuer Art angelegt", n)
	}
}

// Eine Reihenfolge überall: Vorschrift, Pflicht, Prüfpflicht. Das Formular der Anlage darf die Prüfpflicht nicht
// halten, während es auf die Pflicht wartet.
func TestLegalRegisterLockOrder(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR Sperre", "inspection", "")
	tx := e.begin()
	if _, err := tx.Exec(e.ctx, `SELECT 1 FROM legal_duties WHERE id = $1::uuid FOR UPDATE`, duty); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- e.form(ob, "title", "LR Sperre", "legal_duty_id", duty) }()
	e.waitBlocked()
	if _, err := tx.Exec(e.ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `UPDATE infra_obligations SET updated_at = now() WHERE id = $1::uuid`, ob); err != nil {
		t.Errorf("das Formular hält die Prüfpflicht, während es auf die Pflicht wartet: %v", err)
	}
	_ = tx.Rollback(e.ctx)
	<-done
	if got := e.str(`SELECT COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, ob); got != duty {
		t.Errorf("nicht verknüpft: %q", got)
	}
}

func TestLegalRegisterPlantLinkRules(t *testing.T) {
	e := newLegalRegEnv(t)
	duty, other := e.duty("inspection"), e.duty("replacement")
	link := func(oid string) string {
		return e.str(`SELECT COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, oid)
	}
	a, b := e.obligation(e.pA, "Kessel 1", "inspection", ""), e.obligation(e.pA, "Kessel 2", "inspection", "")
	// mehrere Betriebsmittel an einer Anlage: verschiedene Bezeichnungen dürfen dieselbe Pflicht erfüllen
	e.form(a, "title", "Kessel 1", "legal_duty_id", duty)
	e.form(b, "title", "Kessel 2", "legal_duty_id", duty)
	if link(a) != duty || link(b) != duty {
		t.Fatalf("zwei Betriebsmittel: %q %q", link(a), link(b))
	}
	// dieselbe Pflicht mit derselben Bezeichnung zweimal ist doppelt – beim Anlegen, Verknüpfen und Umbenennen
	if loc := e.form("", "title", " kessel 1 ", "legal_duty_id", duty); !strings.Contains(loc, "schon") {
		t.Errorf("doppelt angelegt: %s", loc)
	}
	e.form(b, "title", "Kessel 1", "legal_duty_id", duty)
	if got := e.str(`SELECT title FROM infra_obligations WHERE id = $1::uuid`, b); got != "Kessel 2" {
		t.Errorf("doppelt umbenannt: %s", got)
	}
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.pA); n != 2 {
		t.Errorf("%d Prüfpflichten statt 2", n)
	}
	// andere Art
	c := e.obligation(e.pA, "Kessel 3", "inspection", "")
	if loc := e.form(c, "title", "Kessel 3", "legal_duty_id", other); link(c) != "" || !strings.Contains(loc, "Art") {
		t.Errorf("Wechselfrist an Prüfung verknüpft: %q %s", link(c), loc)
	}
	// wechselt die Art ohne Feld (ausgeblendet), passt die alte Verknüpfung nicht mehr
	loc := e.form(b, "kind", "risk_assessment", "title", "Kessel 2")
	if link(b) != "" {
		t.Errorf("Gefährdungsbeurteilung behält die Prüfpflicht des Katasters: %s", loc)
	}
	// ändert jemand später die Art der Pflicht, bleibt die Anlage bearbeitbar
	e.exec(`UPDATE legal_duties SET kind = 'risk_assessment' WHERE id = $1::uuid`, duty)
	e.form(a, "title", "Kessel 1", "notes", "neu", "legal_duty_id", duty)
	if e.n(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid AND notes = 'neu' AND legal_duty_id = $2::uuid`, a, duty) != 1 {
		t.Error("unveränderte Verknüpfung sperrt das Bearbeiten")
	}
}

func TestLegalRegisterNotForUs(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	old := e.obligation(e.pA, "LR alt", "inspection", duty)
	free := e.obligation(e.pA2, "LR frei", "inspection", "")
	path := "/rechtsquellen/pflicht/" + duty + "/anwenden"
	next := e.str(`INSERT INTO legal_sources (key, title, mark, kind) VALUES ('lrn-' || $1::text, 'LR-Nachfolger', 'G', 'gesetz') RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM legal_sources WHERE id = $1::uuid`, next) })
	for name, sql := range map[string]string{
		"gilt nicht": `UPDATE legal_sources SET applies = 'no', applies_reason = 'x', replaced_by = NULL WHERE id = $1::uuid`,
		"ersetzt":    `UPDATE legal_sources SET applies = 'yes', replaced_by = '` + next + `' WHERE id = $1::uuid`,
	} {
		e.exec(sql, e.src)
		if code, _, _ := e.call("GET", e.editor, path, nil); code != http.StatusConflict {
			t.Errorf("%s, Auswahl: HTTP %d", name, code)
		}
		for _, choice := range []string{"neu", legalLinkChoice(free, "LR frei")} {
			if code, _, _ := e.apply(duty, e.pA2, choice); code != http.StatusConflict {
				t.Errorf("%s, anwenden %.2s: HTTP %d", name, choice, code)
			}
		}
		e.form("", "title", "LR neu", "legal_duty_id", duty)
		if n := e.n(`SELECT count(*) FROM infra_obligations WHERE legal_duty_id = $1::uuid`, duty); n != 1 {
			t.Errorf("%s: %d Verknüpfungen statt 1", name, n)
		}
		_, _, body := e.call("GET", e.editor, "/rechtsquellen?id="+e.src, nil)
		if strings.Contains(body, path) {
			t.Errorf("%s: die Seite bietet das Anwenden an", name)
		}
		for _, o := range e.h.legalDutyOptions(e.ctx) {
			if o.ID == duty {
				t.Errorf("%s: Auswahl an der Anlage bietet die Pflicht an", name)
			}
		}
		// Vorhandenes bleibt bearbeitbar und verknüpft
		e.form(old, "title", "LR alt", "notes", name, "next_due", "2027-03-01", "legal_duty_id", duty)
		if got := e.str(`SELECT notes || next_due::text || COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, old); got != name+"2027-03-01"+duty {
			t.Errorf("%s, vorhandene Prüfpflicht: %s", name, got)
		}
	}
}

func TestLegalRegisterApplyInactivePlant(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR still", "inspection", "")
	e.exec(`UPDATE infrastructure SET active = FALSE WHERE id = $1::uuid`, e.pA)
	e.apply(duty, e.pA, legalLinkChoice(ob, "LR still"))
	if got := e.str(`SELECT COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, ob); got != "" {
		t.Error("an stillgelegter Anlage zugeordnet")
	}
}

// Schlauchwechsel: Der Nachfolger übernimmt die Verknüpfung. Auch hier kommt die Pflicht vor der Anlage.
func TestLegalRegisterHoseLockOrder(t *testing.T) {
	e := newLegalRegEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	duty := e.duty("replacement")
	e.exec(`UPDATE infrastructure SET type = 'hose' WHERE id = $1::uuid`, e.pA)
	e.obligation(e.pA, "LR Schlauch", "replacement", duty)
	admin := e.newFrameUser("lrsw", "infrastructure.edit", "infrastructure.view", "infrastructure.obligations")
	e.warm()
	tx := e.begin()
	if _, err := tx.Exec(e.ctx, `SELECT 1 FROM legal_duties WHERE id = $1::uuid FOR UPDATE`, duty); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		id  string
		err error
	}
	done := make(chan answer, 1)
	go func() {
		id, err := e.h.createHoseSuccessor(e.req("POST", "/", admin, nil), e.pA, uuid.NewString(), hoseInput{Name: "LR-Neu " + e.sfx})
		done <- answer{id, err}
	}()
	select {
	case a := <-done:
		t.Fatalf("Nachfolger ohne Warten fertig: %v", a.err)
	case <-time.After(time.Second):
	}
	e.waitBlocked()
	if _, err := tx.Exec(e.ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `SELECT 1 FROM infrastructure WHERE id = $1::uuid FOR KEY SHARE`, e.pA); err != nil {
		t.Errorf("der Schlauchwechsel hält die Anlage, während er auf die Pflicht wartet: %v", err)
	}
	_ = tx.Rollback(e.ctx)
	a := <-done
	if a.err != nil {
		t.Fatal(a.err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM infra_obligations WHERE infrastructure_id = $1::uuid`, a.id)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, a.id)
	})
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND legal_duty_id = $2::uuid`, a.id, duty); n != 1 {
		t.Errorf("Nachfolger ohne Verknüpfung: %d", n)
	}
}

// connProbe meldet beim Antworten, ob noch eine Transaktion offen ist.
type connProbe struct {
	*httptest.ResponseRecorder
	at func()
}

func (p connProbe) WriteHeader(code int) { p.at(); p.ResponseRecorder.WriteHeader(code) }

// Unter der offenen Transaktion wird weder ein Recht geprüft noch geantwortet: Beides kann eine zweite Verbindung brauchen.
func TestLegalRegisterLinkOneConnection(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR Verbindung", "inspection", "")
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	cfg.MaxConns, cfg.MinConns = 1, 0
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(pool.Close)
	e.h.db = pool
	held := func(what string) func() {
		return func() {
			if n := pool.Stat().AcquiredConns(); n != 0 {
				t.Errorf("%s bei %d offener Verbindung", what, n)
			}
		}
	}
	e.h.hasPermHook = func(r *http.Request, perm string) bool {
		if strings.HasPrefix(perm, "legal.") {
			held("Recht geprüft")()
		}
		u := getUser(r)
		return e.h.rbac.HasPermissionForUser(u.ID, string(u.Role), perm)
	}
	for _, id := range []string{duty, uuid.NewString()} { // verknüpfen, dann eine Pflicht, die es nicht gibt
		for _, oid := range []string{"", ob} {
			f := url.Values{"kind": {"inspection"}, "title": {"LR V " + oid}, "interval_months": {"12"}, "remind_days": {"30"}, "legal_duty_id": {id}}
			pattern, path := "/infrastructure/{id}/obligations", "/infrastructure/"+e.pA+"/obligations"
			if oid != "" {
				pattern, path = pattern+"/{oid}", path+"/"+oid
			}
			rt, w := chi.NewRouter(), connProbe{httptest.NewRecorder(), held("geantwortet")}
			rt.Post(pattern, e.h.InfraObligationSaveWeb)
			ctx, stop := context.WithTimeout(e.req("POST", path, e.editor, f).Context(), 20*time.Second)
			rt.ServeHTTP(w, e.req("POST", path, e.editor, f).WithContext(ctx))
			stop()
			if w.Code != http.StatusSeeOther {
				t.Errorf("HTTP %d", w.Code)
			}
		}
	}
}

// Ohne das Feld (klassischer Rahmen, ohne Sicht auf das Kataster) bleibt die Verknüpfung – die Doppelprüfung auch.
func TestLegalRegisterRenameWithoutField(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	a, b := e.obligation(e.pA, "Kessel 1", "inspection", duty), e.obligation(e.pA, "Kessel 2", "inspection", duty)
	title := func(id string) string {
		return e.str(`SELECT title || '|' || COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, id)
	}
	if loc := e.form(b, "title", " kessel 1"); !strings.Contains(loc, "schon") || title(b) != "Kessel 2|"+duty {
		t.Errorf("doppelt umbenannt: %s %s", title(b), loc)
	}
	if e.form(b, "title", "Kessel 3"); title(b) != "Kessel 3|"+duty {
		t.Errorf("umbenennen: %s", title(b))
	}
	// zwei Personen benennen gleichzeitig auf denselben Namen um: nur eine gewinnt
	done := make(chan string, 2)
	for _, id := range []string{a, b} {
		go func() { done <- e.form(id, "title", "Kessel 9") }()
	}
	<-done
	<-done
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = 'Kessel 9'`, e.pA); n != 1 {
		t.Errorf("gleichzeitig umbenannt: %d statt 1", n)
	}
}

// Wird die Anlage gerade stillgelegt, wartet das Zuordnen darauf und ordnet dann nichts zu.
func TestLegalRegisterApplyPlantRetiring(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR Stilllegung", "inspection", "")
	for _, choice := range []string{legalLinkChoice(ob, "LR Stilllegung"), "neu"} {
		e.exec(`UPDATE infrastructure SET active = TRUE WHERE id = $1::uuid`, e.pA)
		tx := e.begin()
		if _, err := tx.Exec(e.ctx, `UPDATE infrastructure SET active = FALSE WHERE id = $1::uuid`, e.pA); err != nil {
			t.Fatal(err)
		}
		done := make(chan int, 1)
		go func() { code, _, _ := e.apply(duty, e.pA, choice); done <- code }()
		select {
		case <-done:
			t.Errorf("%.3s: nicht gewartet", choice)
			done <- 0
		case <-time.After(time.Second):
		}
		// die Prüfpflicht ist noch frei: erst die Anlage, dann die Prüfpflicht
		if _, err := tx.Exec(e.ctx, `SELECT 1 FROM infra_obligations WHERE id = $1::uuid FOR UPDATE NOWAIT`, ob); err != nil {
			t.Fatalf("%.3s: Prüfpflicht vor der Anlage gesperrt: %v", choice, err)
		}
		e.must(tx.Commit(e.ctx))
		<-done
		if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND legal_duty_id IS NOT NULL`, e.pA); n != 0 {
			t.Errorf("%.3s: an stillgelegter Anlage verknüpft", choice)
			e.exec(`UPDATE infra_obligations SET legal_duty_id = NULL WHERE id = $1::uuid`, ob)
		}
	}
}

// Bestätigt wird, was die Vorschau gezeigt hat: Ist die Pflicht inzwischen anders, wird nichts angelegt.
func TestLegalRegisterApplyStalePreview(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	path := "/rechtsquellen/pflicht/" + duty + "/anwenden"
	f := url.Values{"schritt": {"vorschau"}, "anlage": {e.pA}, "interval_months": {"12"}, "remind_days": {"30"}, "last_done": {"2026-06-15"}}
	_, _, body := e.call("POST", e.editor, path, f)
	m := regexp.MustCompile(`name="stand" value="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("die Vorschau schickt den Stand nicht mit")
	}
	f.Set("schritt", "anlegen")
	f.Set("wahl_"+e.pA, "neu")
	for name, sql := range map[string]string{
		"Turnus": `interval_months = 6`, "Betrieb legt fest": `interval_months = NULL`, "Monatsende": `month_end = NOT month_end`,
		"Höchstfrist": `term_max = NOT term_max`, "Bezeichnung": `title = title || ' neu'`, "ohne Stand": ``,
	} {
		f.Set("stand", m[1])
		if sql == "" {
			f.Del("stand")
		} else {
			e.exec(`UPDATE legal_duties SET `+sql+` WHERE id = $1::uuid`, duty)
		}
		code, _, body := e.call("POST", e.editor, path, f)
		if code != http.StatusConflict || !strings.Contains(body, "inzwischen geändert") {
			t.Errorf("%s: HTTP %d", name, code)
		}
		e.exec(`UPDATE legal_duties SET interval_months = 12, month_end = FALSE, term_max = FALSE, title = 'LR-Pflicht ' || $2::text WHERE id = $1::uuid`, duty, e.sfx)
	}
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.pA); n != 0 {
		t.Fatalf("%d Prüfpflichten aus veralteter Vorschau", n)
	}
	f.Set("stand", m[1])
	if code, _, body := e.call("POST", e.editor, path, f); code != http.StatusSeeOther {
		t.Errorf("unverändert: HTTP %d %.200s", code, body)
	}
}

// Zuordnen gilt der Prüfpflicht, die die Vorschau gezeigt hat: Benennt sie jemand vorher um – auch während die
// Bestätigung schon auf die Sperre wartet –, bleibt sie ohne Verknüpfung und das Ergebnis nennt sie.
func TestLegalRegisterApplyRenamedObligation(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR Kran", "inspection", "")
	path := "/rechtsquellen/pflicht/" + duty + "/anwenden"
	f := url.Values{"schritt": {"vorschau"}, "anlage": {e.pA}, "interval_months": {"12"}, "remind_days": {"30"}}
	_, _, body := e.call("POST", e.editor, path, f)
	m := regexp.MustCompile(`value="(o:` + ob + `[^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("die Vorschau bietet die Prüfpflicht nicht an")
	}
	tx := e.begin()
	if _, err := tx.Exec(e.ctx, `UPDATE infra_obligations SET title = 'LR Leiter' WHERE id = $1::uuid`, ob); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { _, loc, _ := e.apply(duty, e.pA, m[1]); done <- loc }()
	e.waitBlocked()
	e.must(tx.Commit(e.ctx))
	loc := <-done
	for _, l := range []string{loc, func() string { _, l, _ := e.apply(duty, e.pA, "o:"+ob); return l }()} { // auch ohne mitgeschickten Stand
		if !strings.Contains(l, "z=0") || !strings.Contains(l, "b=1") {
			t.Errorf("Ergebnis: %s", l)
		}
	}
	if got := e.str(`SELECT COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid`, ob); got != "" {
		t.Error("umbenannte Prüfpflicht zugeordnet")
	}
	_, _, body = e.call("GET", e.editor, strings.Split(loc, "#")[0], nil)
	if !strings.Contains(body, "umbenannt") {
		t.Error("die Seite meldet die umbenannte Prüfpflicht nicht")
	}
}
