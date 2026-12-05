//go:build integration

// Zeit 1 (7a): Gehen und Pause am Terminal beenden die laufende Zeit der Person; lief sie an einem Vorgang, fragt
// das Terminal „Macht jemand weiter?“ – eine andere Person übernimmt (ihre Arbeit startet sofort) oder niemand
// (der Vorgang wartet). Alle Zeiten relativ zu jetzt, damit die Tests zu jeder Uhrzeit laufen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'TestTerminalGehen|TestTerminalPause|TestTerminalWeiter|TestTerminalWarteTaste' ./internal/web/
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

	"pdh/internal/core/timecheck"
)

// weiterEnv: Zeiterfassung mit aufgeräumter Nachfrage dieses Terminals.
func newWeiterEnv(t *testing.T) *zeitEnv {
	t.Helper()
	z := newZeitEnv(t, true)
	t.Cleanup(func() {
		bg := context.Background()
		z.e.pool.Exec(bg, `DELETE FROM app_settings WHERE key = $1`, zeitAskKey(z.term))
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

// ask: die gemerkte Nachfrage dieses Terminals.
func (z *zeitEnv) ask() (zeitAsk, bool) {
	z.e.t.Helper()
	var v string
	err := z.e.pool.QueryRow(z.e.ctx, `SELECT value FROM app_settings WHERE key = $1`, zeitAskKey(z.term)).Scan(&v)
	if isNoRows(err) {
		return zeitAsk{}, false
	}
	z.e.must(err)
	var a zeitAsk
	z.e.must(json.Unmarshal([]byte(v), &a))
	return a, true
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
	a, ok := z.ask()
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
	z.pdhEnv.card(z.vgEnv.card)
	if b := z.req("GET", "/terminal/zeit", nil, z.devCookie, nil).Body.String(); !strings.Contains(b, "Karla VGKarte übernimmt") || !strings.Contains(b, `data-card="Karla VGKarte"`) {
		t.Error("Fenster ohne die Kartenperson")
	}
	rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}})
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "weiter_ok" {
		t.Fatalf("übernehmen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ref_type = 'fault' AND ref_id = $2::uuid AND ended_at IS NULL`, z.vgEnv.card, z.fault); n != "1" {
		t.Errorf("Arbeit der Kartenperson: %s", n)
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
	if rec.Code != http.StatusSeeOther || (tcNotice(rec) != "start_zeit" && !strings.HasPrefix(tcNotice(rec), "wechsel")) {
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
	a.Until = time.Now().Add(-time.Minute)
	b, err := json.Marshal(a)
	z.e.must(err)
	z.e.exec(`UPDATE app_settings SET value = $2 WHERE key = $1`, zeitAskKey(z.term), string(b))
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

// Eine neue Nachfrage am selben Terminal ersetzt die alte; die alte gilt als nicht beantwortet.
func TestTerminalWeiterReplacedLapses(t *testing.T) {
	z := newWeiterEnv(t)
	z.e.exec(`UPDATE faults SET assigned_to = $2::uuid WHERE id = $1::uuid`, z.fault, z.anna)
	first := z.gehtVomVorgang(z.anna, attGehen)
	z.runTime(z.berta, "ticket", z.ticket, 15*time.Minute)
	z.buchen("kommen", z.berta, z.devCookie)
	if rec := z.buchen("gehen", z.berta, z.devCookie); rec.Code != http.StatusSeeOther {
		t.Fatalf("gehen berta: %d %s", rec.Code, rec.Body.String())
	}
	a, ok := z.ask()
	if !ok || a.Jti == first.Jti || a.From != z.berta || len(a.Items) != 1 || a.Items[0].ID != z.ticket {
		t.Fatalf("neue Nachfrage: %v %+v", ok, a)
	}
	if st := z.status("faults", z.fault); st != "pending" {
		t.Errorf("alte Nachfrage nicht wie „keine Antwort“: Status %s", st)
	}
	if n := z.histCount("Niemand hat übernommen (Anna VGTest beim Gehen)%"); n != "1" {
		t.Errorf("Verlauf der alten Nachfrage: %s", n)
	}
	if rec := z.weiter(url.Values{"jti": {first.Jti}, "antwort": {"niemand"}}); rec.Code != http.StatusConflict {
		t.Errorf("Antwort auf die alte Nachfrage: %d", rec.Code)
	}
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
	if !strings.HasPrefix(h.Msg, "Am Terminal auf „wartet“ gesetzt (geht noch weiter): Anna VGTest – ") || h.Via != vorgViaGewaehlt || h.By != z.term || h.People != 1 {
		t.Errorf("Verlauf: %+v", h)
	}
	// ein zweites Mal: der Vorgang wartet schon
	if rec := z.post("/terminal/vorgaenge/warten", "fault", z.fault); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "n=gone") {
		t.Errorf("zweimal: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}
