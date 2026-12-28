//go:build integration

// Zeit 1 (7a): Gehen und Pause am Terminal beenden die laufende Zeit der Person; lief sie an einem Vorgang, fragt
// das Terminal „Macht jemand weiter?“ – eine andere Person übernimmt (ihre Arbeit startet sofort) oder niemand
// (der Vorgang wartet). Alle Zeiten relativ zu jetzt, damit die Tests zu jeder Uhrzeit laufen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestTerminalGehen|TestTerminalPause|TestTerminalWeiter|TestTerminalWarteTaste' ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/timecheck"
)

// weiterEnv: Zeiterfassung mit aufgeräumter Nachfrage dieses Terminals.
func newWeiterEnv(t *testing.T) *zeitEnv {
	t.Helper()
	z := newZeitEnv(t, true)
	t.Cleanup(func() {
		bg := context.Background()
		z.e.pool.Exec(bg, `DELETE FROM app_settings WHERE key LIKE $1`, "zfrage:"+z.term+"%")
		for _, u := range []string{z.anna, z.berta, z.carla, z.vgEnv.card, z.person} {
			z.e.pool.Exec(bg, `DELETE FROM work_sessions WHERE user_id = $1::uuid`, u)
		}
	})
	return z
}

// runTime: laufende Zeit der Zeiterfassung (Uhr im PDH) der Person am Vorgang, begonnen vor ago.
func (z *zeitEnv) runTime(uid, typ, id string, ago time.Duration) string {
	z.e.t.Helper()
	return z.e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at)
		VALUES ($1::uuid, $2::time_ref_type, $3::uuid, 'Uhr im PDH', $4) RETURNING id::text`, uid, typ, id, time.Now().Add(-ago))
}

// asks: alle gemerkten Nachfragen dieses Terminals, die älteste zuerst.
func (z *zeitEnv) asks() []zeitAsk {
	z.e.t.Helper()
	rows, err := z.e.pool.Query(z.e.ctx, `SELECT value FROM app_settings WHERE key LIKE $1`, "zfrage:"+z.term+"%")
	z.e.must(err)
	defer rows.Close()
	var out []zeitAsk
	for rows.Next() {
		var v string
		z.e.must(rows.Scan(&v))
		var a zeitAsk
		z.e.must(json.Unmarshal([]byte(v), &a))
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Until.Before(out[j].Until) })
	return out
}

// ask: die älteste gemerkte Nachfrage dieses Terminals.
func (z *zeitEnv) ask() (zeitAsk, bool) {
	z.e.t.Helper()
	if all := z.asks(); len(all) > 0 {
		return all[0], true
	}
	return zeitAsk{}, false
}

// askOf: die Nachfrage der gehenden Person an diesem Terminal.
func (z *zeitEnv) askOf(uid string) (zeitAsk, bool) {
	z.e.t.Helper()
	for _, a := range z.asks() {
		if a.From == uid {
			return a, true
		}
	}
	return zeitAsk{}, false
}

// expireAsk: die Nachfrage ist seit einer Minute abgelaufen.
func (z *zeitEnv) expireAsk(a zeitAsk) {
	z.e.t.Helper()
	z.setAskUntil(a, time.Now().Add(-time.Minute))
}

// setAskUntil setzt die Frist der gemerkten Nachfrage (in der Datenbank) und liefert den neuen gespeicherten Wert.
func (z *zeitEnv) setAskUntil(a zeitAsk, until time.Time) string {
	z.e.t.Helper()
	var key, raw string
	rows, err := z.e.pool.Query(z.e.ctx, `SELECT key, value FROM app_settings WHERE key LIKE $1`, "zfrage:"+z.term+"%")
	z.e.must(err)
	for rows.Next() {
		var k, v string
		z.e.must(rows.Scan(&k, &v))
		var x zeitAsk
		if json.Unmarshal([]byte(v), &x) == nil && x.Jti == a.Jti {
			key, raw = k, v
		}
	}
	rows.Close()
	if key == "" {
		z.e.t.Fatal("Nachfrage zum Ablaufen nicht gefunden")
	}
	var m map[string]any
	z.e.must(json.Unmarshal([]byte(raw), &m))
	m["until"] = until
	b, err := json.Marshal(m)
	z.e.must(err)
	z.e.exec(`UPDATE app_settings SET value = $2 WHERE key = $1`, key, string(b))
	return string(b)
}

func (z *zeitEnv) weiter(f url.Values) *httptest.ResponseRecorder {
	return z.req("POST", "/terminal/zeit/weiter", f, z.devCookie, nil)
}

// gehtVomVorgang: die Person (gewählt, ohne Karte) hat eine laufende Zeit am Vorgang z.fault, der in Arbeit ist,
// bucht Kommen und Gehen; liefert die Nachfrage.
func (z *zeitEnv) gehtVomVorgang(uid, kind string) zeitAsk {
	z.e.t.Helper()
	z.e.exec(`UPDATE faults SET status = 'in_progress' WHERE id = $1::uuid`, z.fault)
	z.runTime(uid, "fault", z.fault, 30*time.Minute)
	if rec := z.buchen("kommen", uid, z.devCookie); rec.Code != http.StatusSeeOther {
		z.e.t.Fatalf("kommen: %d %s", rec.Code, rec.Body.String())
	}
	if rec := z.buchen(kind, uid, z.devCookie); rec.Code != http.StatusSeeOther {
		z.e.t.Fatalf("%s: %d %s", kind, rec.Code, rec.Body.String())
	}
	a, ok := z.askOf(uid)
	if !ok {
		z.e.t.Fatal("keine Nachfrage gemerkt")
	}
	return a
}

func (z *zeitEnv) histCount(like string) string {
	return z.count(`record_history WHERE ref_type = 'fault' AND ref_id = $1::uuid AND message LIKE $2`, z.fault, like)
}

func TestTerminalGehenEndsRunningTime(t *testing.T) {
	z := newWeiterEnv(t)
	run := z.runTime(z.anna, "fault", z.fault, 30*time.Minute)
	z.buchen("kommen", z.anna, z.devCookie)
	rec := z.buchen("gehen", z.anna, z.devCookie)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "gehen_zeit" {
		t.Fatalf("gehen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if n := z.count(`time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "0" {
		t.Errorf("laufende Zeiten: %s", n)
	}
	if m := z.e.id(`SELECT duration_min::text FROM time_entries WHERE id = $1::uuid`, run); m != "29" && m != "30" && m != "31" {
		t.Errorf("gebucht: %s min", m)
	}
	if n := z.count(`attendance_events WHERE user_id = $1::uuid AND kind = 'gehen'`, z.anna); n != "1" {
		t.Errorf("Gehen: %s", n)
	}
	a, ok := z.ask()
	if !ok || len(a.Items) != 1 || a.Items[0].Type+":"+a.Items[0].ID != "fault:"+z.fault || a.From != z.anna || a.Kind != attGehen || a.Jti == "" {
		t.Fatalf("Nachfrage: %v %+v", ok, a)
	}
	if d := time.Until(a.Until); d < 4*time.Minute || d > 6*time.Minute {
		t.Errorf("Frist: %v", d)
	}
	body := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String()
	for _, want := range []string{`id="z-weiter"`, "Macht jemand weiter?", "VG-Störung", "Nein – Vorgang wartet", `name="jti" value="` + a.Jti + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	// ohne Gerätesitzung kein Fenster
	if b := z.req("GET", "/terminal/zeit", nil, z.plainCookie, nil).Body.String(); strings.Contains(b, `id="z-weiter"`) {
		t.Error("Fenster ohne Gerätesitzung")
	}
	// Verlauf am Vorgang nennt das Ende der Zeit beim Gehen
	if z.histCount("%beim Gehen am Terminal beendet%") != "1" {
		t.Error("Verlauf zum Ende der Zeit fehlt")
	}
}

func TestTerminalPauseEndsRunningTime(t *testing.T) {
	z := newWeiterEnv(t)
	z.runTime(z.anna, "fault", z.fault, 30*time.Minute)
	z.buchen("kommen", z.anna, z.devCookie)
	rec := z.buchen("pause_beginn", z.anna, z.devCookie)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "pause_zeit" {
		t.Fatalf("pause: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if n := z.count(`time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "0" {
		t.Errorf("laufende Zeiten: %s", n)
	}
	a, ok := z.ask()
	if !ok || a.Kind != attPauseBegin || len(a.Items) != 1 {
		t.Fatalf("Nachfrage: %v %+v", ok, a)
	}
	if b := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String(); !strings.Contains(b, "Nein – Vorgang bleibt in Arbeit") {
		t.Error("Taste „Nein“ der Pause fehlt")
	}
}

func TestTerminalGehenNoRunningNoAsk(t *testing.T) {
	z := newWeiterEnv(t)
	z.buchen("kommen", z.anna, z.devCookie)
	rec := z.buchen("gehen", z.anna, z.devCookie)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "gehen" {
		t.Fatalf("gehen: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, ok := z.ask(); ok {
		t.Error("Nachfrage ohne laufende Zeit")
	}
	if b := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String(); strings.Contains(b, `id="z-weiter"`) {
		t.Error("Fenster ohne Nachfrage")
	}
}

func TestTerminalGehenPlantTimeNoAsk(t *testing.T) {
	z := newWeiterEnv(t)
	z.buchen("kommen", z.anna, z.devCookie)
	if rec := z.zeitStart(z.anna, "plant", z.plant); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	if rec := z.buchen("gehen", z.anna, z.devCookie); rec.Code != http.StatusSeeOther || tcNotice(rec) != "gehen_arbeit" {
		t.Fatalf("gehen: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "0" {
		t.Errorf("Arbeit läuft: %s", n)
	}
	if _, ok := z.ask(); ok {
		t.Error("Nachfrage bei Arbeit an der Anlage")
	}
}

// Arbeitet noch jemand am selben Vorgang, gibt es dafür keine Nachfrage; der Vorgang läuft weiter.
func TestTerminalGehenOtherStillWorks(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET status = 'in_progress' WHERE id = $1::uuid`, z.fault)
	z.runTime(z.anna, "fault", z.fault, 30*time.Minute)
	if rec := z.zeitStart(z.berta, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start berta: %d %s", rec.Code, rec.Body.String())
	}
	z.buchen("kommen", z.anna, z.devCookie)
	rec := z.buchen("gehen", z.anna, z.devCookie)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "gehen_andere" {
		t.Fatalf("gehen: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// F6 (Entwurf 13.4): die Meldung nennt, wer noch arbeitet
	if b := z.req("GET", rec.Header().Get("Location"), nil, z.devCookie, nil).Body.String(); !strings.Contains(b, "Am Vorgang arbeitet noch Berta VGTest – er läuft weiter.") {
		t.Errorf("Meldung ohne Namen: %s", zeitNoteOf(b))
	}
	if a, ok := z.ask(); ok {
		t.Errorf("Nachfrage, obwohl Berta weiterarbeitet: %+v", a)
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.berta); n != "1" {
		t.Errorf("Berta läuft nicht mehr: %s", n)
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Status %s", st)
	}
}

// Eine vergessene Zeit (seit 20 h) wird nur bis zur Regelarbeitszeit gebucht; die Nachfrage folgt wie sonst.
func TestTerminalGehenStaleTime(t *testing.T) {
	z := newWeiterEnv(t)
	run := z.runTime(z.anna, "fault", z.fault, 20*time.Hour)
	z.buchen("kommen", z.anna, z.devCookie)
	rec := z.buchen("gehen", z.anna, z.devCookie)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "gehen_zeit_vergessen" {
		t.Fatalf("gehen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	reg, err := timecheck.RegularDayMinutes(z.e.ctx, z.e.pool, z.anna, time.Now())
	z.e.must(err)
	var mins int
	var desc string
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT duration_min, description FROM time_entries WHERE id = $1::uuid AND ended_at IS NOT NULL`, run).Scan(&mins, &desc))
	if mins != reg || !strings.Contains(desc, timecheck.StaleNote) {
		t.Errorf("vergessene Zeit: %d min (Regel %d), %q", mins, reg, desc)
	}
	if _, ok := z.ask(); !ok {
		t.Error("keine Nachfrage nach vergessener Zeit")
	}
}

// „Nein“: Die gehende Person ist zugewiesen und darf „wartet“ setzen.
func TestTerminalWeiterNiemandWaits(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	a := z.gehtVomVorgang(z.anna, attGehen)
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"niemand"}})
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_wartet" {
		t.Fatalf("niemand: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if st := z.status("faults", z.fault); st != "pending" {
		t.Errorf("Status %s", st)
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "niemand macht weiter") || !strings.Contains(h.Msg, "auf „wartet“ gesetzt") || !strings.Contains(h.Msg, "Anna VGTest") {
		t.Errorf("Verlauf: %+v", h)
	}
	if _, ok := z.ask(); ok {
		t.Error("Nachfrage nicht gelöscht")
	}
	// doppelt abgeschickt: 409, nichts weiter
	if rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"niemand"}}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "abgelaufen oder schon beantwortet") {
		t.Errorf("doppelt: %d", rec.Code)
	}
}

// „Nein“ ohne Recht der gehenden Person: Status bleibt, der Verlauf nennt die Antwort.
func TestTerminalWeiterNiemandNoRight(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.berta, attGehen)
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"niemand"}})
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_bleibt" {
		t.Fatalf("niemand: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Status %s", st)
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Status nicht geändert") {
		t.Errorf("Verlauf: %+v", h)
	}
	// bei der Pause bleibt der Vorgang in Arbeit, auch wenn die Person „wartet“ setzen dürfte
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	z.runTime(z.anna, "fault", z.fault, 10*time.Minute)
	z.buchen("kommen", z.anna, z.devCookie)
	z.buchen("pause_beginn", z.anna, z.devCookie)
	p, ok := z.ask()
	if !ok {
		t.Fatal("keine Nachfrage bei der Pause")
	}
	if rec := z.weiter(url.Values{"jti": {p.Jti}, "antwort": {"niemand"}}); rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_pause" {
		t.Fatalf("niemand Pause: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Status nach Pause %s", st)
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Bei der Pause am Terminal") {
		t.Errorf("Verlauf Pause: %+v", h)
	}
}

// Übernehmen mit Karte: die Arbeit der Kartenperson am Vorgang beginnt sofort.
func TestTerminalWeiterUebernehmenCard(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	_, err := assignees.Save(z.e.ctx, z.e.pool, assignees.Fault, z.fault, []string{z.anna, z.berta}, z.anna)
	z.e.must(err)
	z.pdhEnv.card(z.vgEnv.card)
	if b := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String(); !strings.Contains(b, "Karla VGKarte übernimmt") || !strings.Contains(b, `data-card="Karla VGKarte"`) {
		t.Error("Fenster ohne die Kartenperson")
	}
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}})
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_ok" {
		t.Fatalf("übernehmen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	// F6 (Entwurf 13.2): „Eva Huber hat übernommen – die Arbeit läuft.“
	if b := z.req("GET", rec.Header().Get("Location"), nil, z.devCookie, nil).Body.String(); !strings.Contains(b, "Karla VGKarte hat übernommen – die Arbeit läuft.") {
		t.Errorf("Meldung ohne Namen: %s", zeitNoteOf(b))
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ref_type = 'fault' AND ref_id = $2::uuid AND ended_at IS NULL`, z.vgEnv.card, z.fault); n != "1" {
		t.Errorf("Arbeit der Kartenperson: %s", n)
	}
	// Wer weitermacht, ist zusätzlich zuständig; die bisherigen und die Hauptperson bleiben
	if ids, err := assignees.List(z.e.ctx, z.e.pool, assignees.Fault, z.fault); err != nil || strings.Join(ids, ",") != z.anna+","+z.berta+","+z.vgEnv.card {
		t.Errorf("Zuständige nach dem Übernehmen: %v %v", ids, err)
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Status %s", st)
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Übernommen von Karla VGKarte (von Anna VGTest beim Gehen)") || h.Via != vorgViaKarte {
		t.Errorf("Verlauf: %+v", h)
	}
	if _, ok := z.ask(); ok {
		t.Error("Nachfrage nach dem Übernehmen noch da")
	}
}

// Die gehende Person hält ihre eigene Karte noch einmal vor.
func TestTerminalWeiterSelfRefused(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET status = 'in_progress' WHERE id = $1::uuid`, z.fault)
	z.runTime(z.anna, "fault", z.fault, 30*time.Minute)
	z.pdhEnv.card(z.anna)
	z.buchen("kommen", "", z.devCookie)
	if rec := z.buchen("gehen", "", z.devCookie); rec.Code != http.StatusSeeOther {
		t.Fatalf("gehen: %d %s", rec.Code, rec.Body.String())
	}
	a, ok := z.ask()
	if !ok {
		t.Fatal("keine Nachfrage")
	}
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Du hast eben Gehen gebucht") || !strings.Contains(rec.Body.String(), `id="z-weiter"`) {
		t.Fatalf("selbst: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := z.ask(); !ok {
		t.Error("Nachfrage verloren")
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "0" {
		t.Errorf("Arbeit gestartet: %s", n)
	}
}

// Die übernehmende Person darf den Vorgang nicht bearbeiten: abgelehnt, die Nachfrage bleibt.
func TestTerminalWeiterNoRightKeepsAsk(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	// Kartenperson mit der Rolle „viewer“ (ohne faults.edit; die Rolle der Techniker hat es überall)
	z.pdhEnv.card(z.person)
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Keine Berechtigung für diesen Vorgang.") || !strings.Contains(rec.Body.String(), `id="z-weiter"`) {
		t.Fatalf("ohne Recht: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := z.ask(); !ok {
		t.Error("Nachfrage verloren")
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid`, z.person); n != "0" {
		t.Errorf("Arbeit gestartet: %s", n)
	}
}

// Die übernehmende Person ist in Pause: abgelehnt, die Nachfrage bleibt.
func TestTerminalWeiterTakerInPause(t *testing.T) {
	z := newWeiterEnv(t)
	z.buchen("kommen", z.berta, z.devCookie)
	z.buchen("pause_beginn", z.berta, z.devCookie)
	a := z.gehtVomVorgang(z.anna, attGehen)
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "In der Pause beginnt keine Arbeit") {
		t.Fatalf("Pause: %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := z.ask(); !ok {
		t.Error("Nachfrage verloren")
	}
}

// Die übernehmende Person hat selbst eine laufende Zeit: sie endet, die Meldung nennt es.
func TestTerminalWeiterTakerOwnRunningEnds(t *testing.T) {
	z := newWeiterEnv(t)
	own := z.tcEntry(z.berta, "eigene Uhr", time.Now().Add(-20*time.Minute), nil)
	a := z.gehtVomVorgang(z.anna, attGehen)
	if b := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String(); !strings.Contains(b, `name="who" value="`+z.berta+`"`) || strings.Contains(b, `name="who" value="`+z.anna+`"`) {
		t.Error("Auswahl der übernehmenden Person falsch (Berta fehlt oder Anna steht drin)")
	}
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}})
	// G5: Meldung der Übernahme, der Hinweis auf die beendete eigene Zeit kommt als zweiter dazu (n2)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if n2 := loc.Query().Get("n2"); rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_ok" || (n2 != "start_zeit" && !strings.HasPrefix(n2, "wechsel")) {
		t.Fatalf("übernehmen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if n := z.count(`time_entries WHERE id = $1::uuid AND ended_at IS NULL`, own); n != "0" {
		t.Error("eigene Zeit läuft weiter")
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ref_id = $2::uuid AND ended_at IS NULL`, z.berta, z.fault); n != "1" {
		t.Errorf("Arbeit Berta: %s", n)
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Übernommen von Berta VGTest (von Anna VGTest beim Gehen)") || h.Via != vorgViaGewaehlt {
		t.Errorf("Verlauf: %+v", h)
	}
}

// Ohne Antwort läuft die Nachfrage ab wie „Nein“ – genau einmal.
func TestTerminalWeiterExpired(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	a := z.gehtVomVorgang(z.anna, attGehen)
	z.expireAsk(a)
	if rec := z.req("GET", "/terminal/zeit?fragment=status", nil, z.devCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
	if st := z.status("faults", z.fault); st != "pending" {
		t.Errorf("Status %s", st)
	}
	if n := z.histCount("Niemand hat übernommen (Anna VGTest beim Gehen)%"); n != "1" {
		t.Errorf("Verlauf: %s", n)
	}
	if _, ok := z.ask(); ok {
		t.Error("Nachfrage nicht gelöscht")
	}
	z.req("GET", "/terminal/zeit?fragment=status", nil, z.devCookie, nil)
	if n := z.histCount("Niemand hat übernommen%"); n != "1" {
		t.Errorf("zweiter Abruf schrieb Verlauf: %s", n)
	}
	if rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"niemand"}}); rec.Code != http.StatusConflict {
		t.Errorf("Antwort nach Ablauf: %d", rec.Code)
	}
}

// K2: Zwei Personen gehen nacheinander am selben Terminal – jede Nachfrage bleibt bestehen, keine geht verloren.
func TestTerminalWeiterTwoLeavers(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	first := z.gehtVomVorgang(z.anna, attGehen)
	z.e.exec(`UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, z.ticket)
	z.runTime(z.berta, "ticket", z.ticket, 15*time.Minute)
	z.buchen("kommen", z.berta, z.devCookie)
	if rec := z.buchen("gehen", z.berta, z.devCookie); rec.Code != http.StatusSeeOther {
		t.Fatalf("gehen berta: %d %s", rec.Code, rec.Body.String())
	}
	if all := z.asks(); len(all) != 2 {
		t.Fatalf("Nachfragen: %+v", all)
	}
	b, ok := z.askOf(z.berta)
	if !ok || b.Jti == first.Jti || len(b.Items) != 1 || b.Items[0].ID != z.ticket {
		t.Fatalf("Nachfrage Berta: %v %+v", ok, b)
	}
	if a, ok := z.askOf(z.anna); !ok || a.Jti != first.Jti {
		t.Fatalf("Nachfrage Anna verloren: %v %+v", ok, a)
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Annas Vorgang ohne Antwort verändert: %s", st)
	}
	// das Fenster zeigt zuerst die ältere Nachfrage (Anna)
	if body := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String(); !strings.Contains(body, `name="jti" value="`+first.Jti+`"`) {
		t.Error("Fenster zeigt nicht die ältere Nachfrage")
	}
	if rec := z.weiter(url.Values{"jti": {first.Jti}, "antwort": {"niemand"}}); rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_wartet" {
		t.Fatalf("niemand Anna: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if st := z.status("faults", z.fault); st != "pending" {
		t.Errorf("Status Anna: %s", st)
	}
	if _, ok := z.askOf(z.berta); !ok {
		t.Error("Bertas Nachfrage mit Annas Antwort verschwunden")
	}
	// Bertas Nachfrage läuft weiter ab (Hintergrundlauf)
	z.expireAsk(b)
	z.h.zeitAskExpireDue(z.e.ctx, "")
	if _, ok := z.askOf(z.berta); ok {
		t.Error("Bertas Nachfrage nicht abgelaufen")
	}
	if n := z.count(`record_history WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND message LIKE $2`, z.ticket, "Niemand hat übernommen (Berta VGTest beim Gehen)%"); n != "1" {
		t.Errorf("Verlauf Berta: %s", n)
	}
}

// Dieselbe Person geht ein zweites Mal: ihre alte Nachfrage gilt als nicht beantwortet, die neue ersetzt sie.
func TestTerminalWeiterSamePersonReplaces(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET status = 'in_progress' WHERE id = $1::uuid`, z.fault)
	z.runTime(z.anna, "fault", z.fault, 30*time.Minute)
	z.buchen("kommen", z.anna, z.devCookie)
	z.buchen("pause_beginn", z.anna, z.devCookie)
	first, ok := z.askOf(z.anna)
	if !ok {
		t.Fatal("keine Nachfrage bei der Pause")
	}
	z.buchen("pause_ende", z.anna, z.devCookie)
	z.e.exec(`UPDATE tickets SET status = 'in_progress' WHERE id = $1::uuid`, z.ticket)
	z.runTime(z.anna, "ticket", z.ticket, 0) // die erste Zeit endete eben mit der Pause
	if rec := z.buchen("gehen", z.anna, z.devCookie); rec.Code != http.StatusSeeOther {
		t.Fatalf("gehen: %d %s", rec.Code, rec.Body.String())
	}
	all := z.asks()
	if len(all) != 1 || all[0].Jti == first.Jti || all[0].Items[0].ID != z.ticket {
		t.Fatalf("Nachfragen: %+v", all)
	}
	if n := z.histCount("Niemand hat übernommen (Anna VGTest bei der Pause)%"); n != "1" {
		t.Errorf("Verlauf der ersetzten Nachfrage: %s", n)
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Pause: Status %s", st)
	}
}

// W1: Ohne Seitenaufruf läuft die Nachfrage im Hintergrund ab wie „Nein“ – nicht am Spiegel, nicht in der Wartung
// (auch nicht beim Abruf der Seite); danach holt der Lauf es nach.
func TestTerminalWeiterExpiryBackground(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	a := z.gehtVomVorgang(z.anna, attGehen)
	z.expireAsk(a)
	// Spiegel: nichts
	z.h.mirror = MirrorInfo{On: true}
	z.h.zeitAskExpireDue(z.e.ctx, "")
	z.h.mirror = MirrorInfo{}
	if _, ok := z.askOf(z.anna); !ok || z.status("faults", z.fault) != "in_progress" {
		t.Fatal("am Spiegel abgelaufen")
	}
	// Wartung: weder der Hintergrundlauf noch der Abruf der Seite schreiben
	z.h.mlock.locked = true
	z.h.zeitAskExpireDue(z.e.ctx, "")
	z.req("GET", "/terminal/zeit?fragment=status", nil, z.devCookie, nil)
	z.req("GET", "/terminal/zeit", nil, z.devCookie, nil)
	z.h.mlock.locked = false
	if _, ok := z.askOf(z.anna); !ok || z.status("faults", z.fault) != "in_progress" || z.histCount("Niemand hat übernommen%") != "0" {
		t.Fatal("in der Wartung abgelaufen")
	}
	// Hintergrundlauf ohne Seitenaufruf
	z.h.zeitAskExpireDue(z.e.ctx, "")
	if st := z.status("faults", z.fault); st != "pending" {
		t.Errorf("Status %s", st)
	}
	if h := z.lastHistory("fault", z.fault); !strings.HasPrefix(h.Msg, "Niemand hat übernommen (Anna VGTest beim Gehen) – auf „wartet“ gesetzt, Wiedervorlage "+time.Now().AddDate(0, 0, 7).Format("02.01.2006")+" – "+z.termName) || h.By != z.term || h.Place != z.termName {
		t.Errorf("Verlauf: %+v", h)
	}
	if _, ok := z.askOf(z.anna); ok {
		t.Error("Nachfrage nicht gelöscht")
	}
	z.h.zeitAskExpireDue(z.e.ctx, "")
	if n := z.histCount("Niemand hat übernommen%"); n != "1" {
		t.Errorf("zweiter Lauf schrieb Verlauf: %s", n)
	}
}

// W2: Hat inzwischen jemand anderes am Vorgang begonnen, setzen weder „Nein“ noch der Ablauf „wartet“.
func TestTerminalWeiterSomeoneStartedMeanwhile(t *testing.T) {
	for _, way := range []string{"niemand", "ablauf"} {
		t.Run(way, func(t *testing.T) {
			z := newWeiterEnv(t)
			z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
			a := z.gehtVomVorgang(z.anna, attGehen)
			if rec := z.zeitStart(z.berta, "fault", z.fault); rec.Code != http.StatusSeeOther {
				t.Fatalf("start berta: %d %s", rec.Code, rec.Body.String())
			}
			if way == "niemand" {
				rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"niemand"}})
				if rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_arbeitet" {
					t.Fatalf("niemand: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
				}
			} else {
				z.expireAsk(a)
				z.h.zeitAskExpireDue(z.e.ctx, "")
			}
			if st := z.status("faults", z.fault); st != "in_progress" {
				t.Errorf("Status %s, obwohl Berta arbeitet", st)
			}
			if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Status nicht geändert, am Vorgang arbeitet inzwischen jemand") {
				t.Errorf("Verlauf: %+v", h)
			}
			if _, ok := z.askOf(z.anna); ok {
				t.Error("Nachfrage noch da")
			}
		})
	}
}

// K4: Ist der Vorgang inzwischen erledigt, schreiben „Nein“ und Ablauf nichts mehr in seinen Verlauf.
func TestTerminalWeiterClosedMeanwhileSilent(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	a := z.gehtVomVorgang(z.anna, attGehen)
	z.e.exec(`UPDATE faults SET status = 'resolved' WHERE id = $1::uuid`, z.fault)
	before := z.histCount("%niemand macht weiter%")
	if rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"niemand"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("niemand: %d %s", rec.Code, rec.Body.String())
	}
	if st := z.status("faults", z.fault); st != "resolved" {
		t.Errorf("Status %s", st)
	}
	if n := z.histCount("%niemand macht weiter%"); n != before {
		t.Errorf("Verlauf am erledigten Vorgang: %s → %s", before, n)
	}
}

// W3: Zweimal dasselbe Übernehmen gleichzeitig – genau ein Start, ein Verlauf; die zweite Antwort 409.
func TestTerminalWeiterUebernehmenTwiceConcurrent(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	f := url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}}
	codes := z.weiterParallel(f, f)
	if !oneSeeOtherOneConflict(codes) {
		t.Errorf("Antworten %v, erwartet einmal 303 und einmal 409", codes)
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid`, z.berta); n != "1" {
		t.Errorf("Arbeitssitzungen Berta: %s (Neustart?)", n)
	}
	if n := z.histCount("Übernommen von%"); n != "1" {
		t.Errorf("Verläufe „Übernommen“: %s", n)
	}
	// noch einmal nacheinander: 409
	if rec := z.weiter(f); rec.Code != http.StatusConflict {
		t.Errorf("drittes Absenden: %d", rec.Code)
	}
}

// W3: Zwei Personen übernehmen gleichzeitig – genau eine gewinnt.
func TestTerminalWeiterTwoTakersConcurrent(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	sel := "fault:" + z.fault
	codes := z.weiterParallel(
		url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {sel}, "who": {z.berta}},
		url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {sel}, "who": {z.vgEnv.card}},
	)
	if !oneSeeOtherOneConflict(codes) {
		t.Errorf("Antworten %v, erwartet einmal 303 und einmal 409", codes)
	}
	if n := z.count(`work_sessions WHERE ref_id = $1::uuid AND ended_at IS NULL`, z.fault); n != "1" {
		t.Errorf("laufende Arbeiten am Vorgang: %s", n)
	}
	if n := z.histCount("Übernommen von%"); n != "1" {
		t.Errorf("Verläufe „Übernommen“: %s", n)
	}
}

// W3 + W2: „Nein“ und Übernehmen gleichzeitig – gelingt die Übernahme, wartet der Vorgang nie.
func TestTerminalWeiterNiemandVsUebernehmen(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	for i := 0; i < 5; i++ {
		z.e.exec(`DELETE FROM work_sessions WHERE user_id = ANY($1::uuid[])`, []string{z.anna, z.berta})
		z.e.exec(`DELETE FROM attendance_events WHERE user_id = $1::uuid`, z.anna)
		z.e.exec(`DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{z.anna, z.berta})
		a := z.gehtVomVorgang(z.anna, attGehen)
		codes := z.weiterParallel(
			url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}},
			url.Values{"jti": {a.Jti}, "antwort": {"niemand"}},
		)
		took := codes[0] == http.StatusSeeOther
		if took == (codes[1] == http.StatusSeeOther) {
			t.Errorf("Lauf %d: Antworten %v – genau eine muss gelten", i, codes)
		}
		if st := z.status("faults", z.fault); took && st != "in_progress" {
			t.Errorf("Lauf %d: übernommen, aber Status %s", i, st)
		}
		if _, ok := z.askOf(z.anna); ok {
			t.Errorf("Lauf %d: Nachfrage noch da", i)
		}
	}
}

// K3: Übernehmen ohne Karte nur mit einer Person aus der Auswahl des Terminals.
func TestTerminalWeiterUebernehmenWho(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	for _, f := range []url.Values{
		{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}},                       // niemand gewählt
		{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.carla}},     // nicht in der Auswahl
		{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {"kein-uuid"}}, // unbekannt
	} {
		if rec := z.weiter(f); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d %s", f["who"], rec.Code, rec.Body.String())
		}
	}
	if _, ok := z.askOf(z.anna); !ok {
		t.Fatal("Nachfrage verloren")
	}
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}})
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_ok" {
		t.Fatalf("übernehmen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Übernommen von Berta VGTest (von Anna VGTest beim Gehen)") || h.Via != vorgViaGewaehlt || h.By != z.term {
		t.Errorf("Verlauf: %+v", h)
	}
	loc := rec.Header().Get("Location")
	if b := z.req("GET", loc, nil, z.devCookie, nil).Body.String(); !strings.Contains(b, "Berta VGTest hat übernommen – die Arbeit läuft.") {
		t.Errorf("Meldung ohne Namen: %s", zeitNoteOf(b))
	}
	// Der Name kommt nie aus der Adresse: eine Person außerhalb der Auswahl (oder Unsinn) ergibt den Satz ohne Namen.
	for _, nw := range []string{z.carla, "kein-uuid", "<b>x</b>"} {
		b := z.req("GET", "/terminal/zeit?n=weiter_ok&nw="+url.QueryEscape(nw), nil, z.devCookie, nil).Body.String()
		if note := zeitNoteOf(b); !strings.Contains(note, ">Übernommen – die Arbeit läuft.<") {
			t.Errorf("nw=%q: %s", nw, note)
		}
	}
}

// zeitNoteOf: die Meldungszeile der Zeit-Seite (für Fehlermeldungen der Tests).
func zeitNoteOf(body string) string {
	i := strings.Index(body, `id="z-note"`)
	if i < 0 {
		return "(keine Meldung)"
	}
	j := strings.Index(body[i:], "</div>")
	if j < 0 {
		return body[i:]
	}
	return body[i : i+j+len("</div>")]
}

// weiterParallel schickt die Antworten gleichzeitig ab und liefert die Statuscodes in derselben Reihenfolge.
func (z *zeitEnv) weiterParallel(forms ...url.Values) []int {
	codes := make([]int, len(forms))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, f := range forms {
		wg.Add(1)
		go func(i int, f url.Values) {
			defer wg.Done()
			<-start
			codes[i] = z.weiter(f).Code
		}(i, f)
	}
	close(start)
	wg.Wait()
	return codes
}

func TestTerminalWeiterWrongJti(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	for _, f := range []url.Values{
		{"jti": {"00000000-0000-4000-8000-000000000000"}, "antwort": {"niemand"}},
		{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.foreignFault}, "who": {z.berta}},
		{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"ticket:" + z.ticket}, "who": {z.berta}},
	} {
		rec := z.weiter(f)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Die Nachfrage ist abgelaufen oder schon beantwortet.") {
			t.Errorf("%v: %d %s", f, rec.Code, rec.Body.String())
		}
	}
	if st := z.status("faults", z.fault); st != "in_progress" {
		t.Errorf("Status %s", st)
	}
	if _, ok := z.ask(); !ok {
		t.Error("Nachfrage verloren")
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid`, z.berta); n != "0" {
		t.Errorf("Arbeit gestartet: %s", n)
	}
}

// Die Taste „Wartet“ am Terminal verhält sich wie vorher (Auslagerung in vorgSetWaiting).
func TestTerminalWarteTasteUnchanged(t *testing.T) {
	z := newWeiterEnv(t)
	if rec := z.post("/terminal/vorgaenge/start", "fault", z.fault, z.anna); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	rec := z.post("/terminal/vorgaenge/warten", "fault", z.fault)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "n=warten") {
		t.Fatalf("warten: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if st := z.status("faults", z.fault); st != "pending" {
		t.Errorf("Status %s", st)
	}
	h := z.lastHistory("fault", z.fault)
	if !strings.HasPrefix(h.Msg, "Am Terminal auf „wartet“ gesetzt (geht noch weiter), Wiedervorlage "+time.Now().AddDate(0, 0, 7).Format("02.01.2006")+": Anna VGTest – ") || h.Via != vorgViaGewaehlt || h.By != z.term || h.People != 1 {
		t.Errorf("Verlauf: %+v", h)
	}
	// ein zweites Mal: der Vorgang wartet schon
	if rec := z.post("/terminal/vorgaenge/warten", "fault", z.fault); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "n=gone") {
		t.Errorf("zweimal: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// zeitAskDialog: nur das Fenster „Macht jemand weiter?“ aus der Seite (der Rest der Seite nennt Personen ohnehin).
func zeitAskDialog(body string) string {
	i := strings.Index(body, `id="z-weiter"`)
	if i < 0 {
		return ""
	}
	rest := body[i:]
	if j := strings.Index(rest, `name="antwort" value="niemand"`); j >= 0 {
		return rest[:j]
	}
	return rest
}

// F12: Hält jemand ohne Recht am Vorgang die Karte vor, zeigt das Fenster weder die gehende Person noch Titel und Pfad
// des Vorgangs und keine Übernehmen-Taste – nur eine neutrale Zeile. Die gehende Person selbst sieht alles.
func TestTerminalWeiterCardWithoutRightNeutral(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	noRight := z.e.user("vgohne", "keinerolle"+z.e.sfx, false)
	t.Cleanup(func() {
		z.e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE user_id = $1::uuid`, noRight)
	})
	z.pdhEnv.card(noRight)
	dlg := zeitAskDialog(z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String())
	if dlg == "" {
		t.Fatal("kein Fenster")
	}
	bad := []string{"VG-Störung", "Anna VGTest", `name="sel"`, "übernimmt", "Wer macht weiter?"}
	if a.Items[0].Path != "" {
		bad = append(bad, a.Items[0].Path)
	}
	for _, s := range bad {
		if strings.Contains(dlg, s) {
			t.Errorf("Fenster für eine Karte ohne Recht zeigt %q", s)
		}
	}
	if !strings.Contains(dlg, "für diese Karte nicht sichtbar") {
		t.Errorf("neutrale Zeile fehlt: %s", dlg)
	}
	// Übernehmen ohne Recht bleibt abgelehnt, die Nachfrage bleibt
	if rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}}); rec.Code != http.StatusForbidden {
		t.Errorf("übernehmen ohne Recht: %d", rec.Code)
	}
	if _, ok := z.ask(); !ok {
		t.Fatal("Nachfrage verloren")
	}
	// die gehende Person selbst (Karte vorgehalten) sieht alles
	z.pdhEnv.card(z.anna)
	dlg = zeitAskDialog(z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String())
	for _, s := range []string{"VG-Störung", "Anna VGTest"} {
		if !strings.Contains(dlg, s) {
			t.Errorf("gehende Person sieht %q nicht", s)
		}
	}
}

// F13: Läuft die Frist ab, während die Übernahme auf die Sperren wartet, trägt zeitAskTakeTx nichts aus (0 – wie
// „schon abgelaufen“); die Nachfrage bleibt für den Ablauf stehen.
func TestTerminalWeiterTakeAfterDeadline(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	z.expireAsk(a) // Frist nach dem Lesen abgelaufen (hier: schon vor dem Aufruf)
	rows, err := z.h.zeitAskRows(z.e.ctx, z.term)
	z.e.must(err)
	if len(rows) != 1 || !rows[0].OK {
		t.Fatalf("Nachfrage: %+v", rows)
	}
	tx, err := z.e.pool.Begin(z.e.ctx)
	z.e.must(err)
	defer tx.Rollback(z.e.ctx) //nolint:errcheck
	n, err := zeitAskTakeTx(z.e.ctx, tx, rows[0], rows[0].Ask.Items[0])
	if err != nil || n != 0 {
		t.Fatalf("abgelaufene Nachfrage ausgetragen: %d %v", n, err)
	}
	z.e.must(tx.Commit(z.e.ctx))
	if len(z.asks()) != 1 {
		t.Error("Nachfrage verschwunden")
	}
}

// G4 (F13): Die Frist läuft ab, während die Übernahme an der Personensperre der übernehmenden Person wartet. Nach
// dem Sperren zählt die Frist noch einmal: keine Übernahme, die Nachfrage bleibt unverändert. (Die Frist steht im
// gespeicherten Wert der Nachfrage; sie währenddessen in der Datenbank zu ändern, ließe schon das bedingte
// Austragen scheitern – deshalb eine kurze, echte Frist, die verstreicht, während die Sperre gehalten wird.)
func TestTerminalWeiterDeadlinePassesWhileLocked(t *testing.T) {
	z := newWeiterEnv(t)
	a := z.gehtVomVorgang(z.anna, attGehen)
	until := time.Now().Add(1500 * time.Millisecond)
	raw := z.setAskUntil(a, until) // beim Eingang der Übernahme noch gültig
	hold, err := z.e.pool.Begin(z.e.ctx)
	z.e.must(err)
	defer hold.Rollback(context.Background()) //nolint:errcheck
	z.e.must(timecheck.Lock(z.e.ctx, hold, z.berta))
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}})
	}()
	blocked := false
	for end := time.Now().Add(5 * time.Second); !blocked && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		var n int
		z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT count(*)::int FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid))`,
			int32(hold.Conn().PgConn().PID())).Scan(&n))
		blocked = n > 0
	}
	if !blocked {
		t.Fatal("die Übernahme wartet nicht an der Personensperre")
	}
	if !time.Now().Before(until) {
		t.Fatal("die Übernahme kam erst nach der Frist an die Sperre – der Test sagt so nichts aus")
	}
	time.Sleep(time.Until(until) + 50*time.Millisecond) // die Frist verstreicht, während die Übernahme wartet
	z.e.must(hold.Rollback(z.e.ctx))
	rec := <-done
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), zeitAskStale) {
		t.Errorf("Übernahme nach der Frist: %d %s, erwartet 409 „%s“", rec.Code, rec.Body.String(), zeitAskStale)
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.berta); n != "0" {
		t.Errorf("Übernahme gebucht: %s laufende Arbeit von Berta", n)
	}
	if n := z.histCount("Übernommen von%"); n != "0" {
		t.Errorf("Verlauf nennt eine Übernahme: %s", n)
	}
	// Die Nachfrage ist unverändert – oder (die Meldeseite lässt abgelaufene Nachfragen ablaufen) genau einmal regulär
	// abgelaufen, mit allen Vorgängen.
	var now string
	err = z.e.pool.QueryRow(z.e.ctx, `SELECT value FROM app_settings WHERE key = $1`, zeitAskKey(z.term, z.anna)).Scan(&now)
	switch {
	case err == nil:
		if now != raw {
			t.Errorf("Nachfrage verändert: %s, vorher: %s", now, raw)
		}
	case errors.Is(err, pgx.ErrNoRows):
		if n := z.histCount("Niemand hat übernommen (Anna VGTest beim Gehen)%"); n != "1" {
			t.Errorf("Nachfrage weg, aber nicht regulär abgelaufen: %s Verlaufseinträge „Niemand hat übernommen“", n)
		}
	default:
		t.Fatal(err)
	}
}

// oneSeeOtherOneConflict: genau eine 303 und eine 409 – einzeln verglichen, nicht als Summe (F15, C6.kl2).
func oneSeeOtherOneConflict(codes []int) bool {
	return len(codes) == 2 && ((codes[0] == http.StatusSeeOther && codes[1] == http.StatusConflict) ||
		(codes[0] == http.StatusConflict && codes[1] == http.StatusSeeOther))
}

// G5: Endet beim Übernehmen zusätzlich die eigene laufende Zeit der übernehmenden Person, nennt die Meldung beides –
// den Namen der Übernahme und was beendet wurde.
func TestTerminalWeiterTakerOwnRunningKeepsName(t *testing.T) {
	z := newWeiterEnv(t)
	z.tcEntry(z.berta, "eigene Uhr", time.Now().Add(-20*time.Minute), nil)
	a := z.gehtVomVorgang(z.anna, attGehen)
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}, "who": {z.berta}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("übernehmen: %d %s", rec.Code, rec.Body.String())
	}
	note := zeitNoteOf(z.req("GET", rec.Header().Get("Location"), nil, z.devCookie, nil).Body.String())
	head := "Berta VGTest hat übernommen – die Arbeit läuft."
	i := strings.Index(note, head)
	if i < 0 || !strings.Contains(note[i+len(head):], "beendet") {
		t.Errorf("Meldung nennt nicht beides (Name und beendete Zeit): %s", note)
	}
}

// G5: „Am Vorgang arbeitet noch …“ nennt die Person der tatsächlichen Buchung, auch wenn sie nicht in der Auswahl des
// Terminals steht – aber nur, wenn die anfragende Seite den Vorgang sehen darf. Eine gebastelte Adresse mit einer
// Person, die dort nicht bucht, bleibt ohne Namen.
func TestTerminalGehenOtherNameFromBooking(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET status = 'in_progress' WHERE id = $1::uuid`, z.fault)
	z.runTime(z.anna, "fault", z.fault, 30*time.Minute)
	z.runTime(z.carla, "fault", z.fault, 10*time.Minute) // Carla: andere Abteilung, nicht in der Auswahl des Terminals
	z.buchen("kommen", z.anna, z.devCookie)
	rec := z.buchen("gehen", z.anna, z.devCookie)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "gehen_andere" {
		t.Fatalf("gehen: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	loc := rec.Header().Get("Location")
	named := "Am Vorgang arbeitet noch Carla VGTest – er läuft weiter."
	nameless := "Am Vorgang arbeitet noch jemand – er läuft weiter."
	if note := zeitNoteOf(z.req("GET", loc, nil, z.devCookie, nil).Body.String()); !strings.Contains(note, named) {
		t.Errorf("Meldung ohne den Namen der Buchung: %s", note)
	}
	// gebastelt: Berta steht in der Auswahl, bucht aber nicht am Vorgang
	crafted := "/terminal/zeit?n=gehen_andere&nw=" + z.berta + "&nr=" + url.QueryEscape("fault:"+z.fault)
	if note := zeitNoteOf(z.req("GET", crafted, nil, z.devCookie, nil).Body.String()); !strings.Contains(note, nameless) || strings.Contains(note, "Berta") {
		t.Errorf("gebastelte Adresse nennt einen Namen: %s", note)
	}
	// Karte ohne Recht am Vorgang: ohne Namen
	noRight := z.e.user("vgohne", "keinerolle"+z.e.sfx, false)
	t.Cleanup(func() {
		z.e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE user_id = $1::uuid`, noRight)
	})
	z.pdhEnv.card(noRight)
	if note := zeitNoteOf(z.req("GET", loc, nil, z.devCookie, nil).Body.String()); !strings.Contains(note, nameless) || strings.Contains(note, "Carla") {
		t.Errorf("Karte ohne Recht sieht den Namen: %s", note)
	}
}
