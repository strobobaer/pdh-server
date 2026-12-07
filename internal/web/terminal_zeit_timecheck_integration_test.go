//go:build integration

// Zeit 1 (Aufgabe 6): Terminal und Anwesenheit schreiben Zeiten über timecheck. Start am Terminal beendet die
// laufende Zeit der Zeiterfassung, Start einer Zeit beendet die Arbeit am Terminal; Arbeit endet mit der freien
// Lücke (FitGap) oder ohne Buchung, eine Korrektur in PDH wird bei Überschneidung eingepasst (FitEdit, 7b) und nur
// abgelehnt, wenn nichts frei ist.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Terminal|Attendance' ./internal/web/
package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/timecheck"
	"pdh/internal/modules/timetracking"
)

// zeitStart: Arbeit am Terminal für eine Person beginnen (Weiterleitung 303 erwartet).
func (z *zeitEnv) zeitStart(who, typ, id string) *httptest.ResponseRecorder {
	z.e.t.Helper()
	return z.req("POST", "/terminal/zeit/arbeit/start", url.Values{"type": {typ}, "id": {id}, "who": {who}}, z.devCookie, nil)
}

// tcEntry legt eine Zeitbuchung direkt an (end nil = läuft) – vor der Arbeit, die sie berührt.
func (z *zeitEnv) tcEntry(uid, desc string, start time.Time, end *time.Time) string {
	z.e.t.Helper()
	return z.e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', gen_random_uuid(), $2, $3, $4, CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE EXTRACT(EPOCH FROM ($4::timestamptz - $3::timestamptz))::int / 60 END)
		RETURNING id::text`, uid, desc, start, end)
}

func tcNotice(rec *httptest.ResponseRecorder) string {
	u, _ := url.Parse(rec.Header().Get("Location"))
	if u == nil {
		return ""
	}
	return u.Query().Get("n")
}

// Arbeit am Terminal beginnen beendet die laufende Zeit der Zeiterfassung (jetzt, gebucht bis jetzt).
func TestTerminalStartEndsTimeEntry(t *testing.T) {
	z := newZeitEnv(t, true)
	run := z.tcEntry(z.anna, "Montage", time.Now().Add(-30*time.Minute), nil)
	rec := z.zeitStart(z.anna, "fault", z.fault)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "start_zeit" {
		t.Fatalf("start: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var running bool
	var mins int
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT ended_at IS NULL, COALESCE(duration_min, -1) FROM time_entries WHERE id = $1::uuid`, run).Scan(&running, &mins))
	if running || mins < 29 || mins > 31 {
		t.Errorf("laufende Zeit: läuft=%v, %d min", running, mins)
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != "1" {
		t.Errorf("Arbeit läuft nicht: %s", n)
	}
	// die Zeit endet beim Beginn der Arbeit: Arbeit beenden bucht danach die ganze Arbeit
	if rec := z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil); rec.Code != http.StatusSeeOther || tcNotice(rec) != "stop" {
		t.Errorf("stop: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// ohne laufende Zeit: Code start
	if rec := z.zeitStart(z.berta, "fault", z.fault); rec.Code != http.StatusSeeOther || tcNotice(rec) != "start" {
		t.Errorf("ohne Zeit: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// Läuft die Zeit seit zwei Tagen (vergessen), wird sie nur bis zur Regelarbeitszeit gebucht, mit Vermerk.
func TestTerminalStartEndsStaleTimeEntry(t *testing.T) {
	z := newZeitEnv(t, true)
	run := z.tcEntry(z.anna, "Montage", time.Now().Add(-48*time.Hour), nil)
	rec := z.zeitStart(z.anna, "plant", z.plant)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "start_zeit_vergessen" {
		t.Fatalf("start: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var mins int
	var desc string
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT duration_min, description FROM time_entries WHERE id = $1::uuid AND ended_at IS NOT NULL`, run).Scan(&mins, &desc))
	if mins != 480 || !strings.Contains(desc, timecheck.StaleNote) {
		t.Errorf("vergessene Zeit: %d min, %q", mins, desc)
	}
	if got := zeitNotices["start_zeit_vergessen"]; got != "Arbeit begonnen – die vergessene Zeit in der Zeiterfassung wurde nur bis zur Regelarbeitszeit gebucht. Bitte das Ende im PDH nachtragen." {
		t.Errorf("Satz: %q", got)
	}
}

// Start einer Zeit (Zeiterfassung, Störung, Ticket …) beendet die Arbeit am Terminal – mit Buchung, Verlauf
// am Vorgang nach dem Commit, in der Antwort als Arbeit erkennbar und nie mit der Kennung der Sitzung.
func TestTimeStartEndsTerminalWork(t *testing.T) {
	z := newZeitEnv(t, true)
	svc := timetracking.NewService(timetracking.NewRepository(z.e.pool))
	svc.SetWorkStopper(z.h.workStopForStart)
	if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	z.e.exec(`UPDATE work_sessions SET started_at = now() - interval '30 minutes' WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna)
	ws := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna)
	in := &timetracking.CreateEntryInput{RefType: timetracking.RefTicket, RefID: z.ticket, Description: "am Ticket"}
	e, res, err := svc.StartWith(z.e.ctx, in, z.anna, timecheck.Opts{})
	if err != nil || e == nil {
		t.Fatalf("StartWith: %v", err)
	}
	if len(res.Stopped) != 1 || !res.Stopped[0].Work || res.Stopped[0].Title != "VG-Störung" || res.Stopped[0].Minutes < 29 || res.Stopped[0].Minutes > 31 {
		t.Fatalf("beendet: %+v", res.Stopped)
	}
	var ended bool
	var entry string
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT ended_at IS NOT NULL, COALESCE(time_entry_id::text, '') FROM work_sessions WHERE id = $1::uuid`, ws).Scan(&ended, &entry))
	if !ended || entry == "" || entry == ws || res.Stopped[0].ID != entry {
		t.Errorf("Sitzung: beendet=%v, Buchung %q, gemeldet %q (Sitzung %s)", ended, entry, res.Stopped[0].ID, ws)
	}
	if m := z.e.id(`SELECT duration_min::text FROM time_entries WHERE id = $1::uuid AND ref_type = 'fault' AND ref_id = $2::uuid`, entry, z.fault); m != "29" && m != "30" && m != "31" {
		t.Errorf("Buchung der Arbeit: %s min", m)
	}
	if h := z.lastHistory("fault", z.fault); !strings.Contains(h.Msg, "Arbeitszeit am Terminal erfasst") || h.Place != "PDH" || h.By != z.anna {
		t.Errorf("Verlauf: %+v", h)
	}
	if z.count(`time_entries WHERE user_id = $1::uuid AND ref_id = $2::uuid AND ended_at IS NULL`, z.anna, z.ticket) != "1" {
		t.Error("neue Zeit läuft nicht")
	}
	// Hinweis in der Oberfläche
	if note := timeNote("de", res); !strings.Contains(note, "Die laufende Arbeit am Terminal „VG-Störung“ wurde beendet.") {
		t.Errorf("Hinweis: %q", note)
	}
	// ohne laufende Arbeit: nichts beendet
	_, res, err = svc.StartWith(z.e.ctx, &timetracking.CreateEntryInput{RefType: timetracking.RefFault, RefID: z.fault, Description: "x"}, z.anna, timecheck.Opts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range res.Stopped {
		if st.Work {
			t.Errorf("Arbeit gemeldet, obwohl keine lief: %+v", st)
		}
	}
}

// Arbeit beenden bucht nur die freie Lücke (stop_kurz) oder, ist alles belegt, nichts (stop_ohne).
func TestTerminalStopFitGap(t *testing.T) {
	z := newZeitEnv(t, true)
	now := time.Now()
	z.tcEntry(z.anna, "Handbuchung", now.Add(-20*time.Minute), tptr(now.Add(4*time.Minute)))
	if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	z.e.exec(`UPDATE work_sessions SET started_at = $2 WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna, now.Add(-60*time.Minute))
	rec := z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "stop_kurz" {
		t.Fatalf("stop: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if m := z.e.id(`SELECT t.duration_min::text FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.user_id = $1::uuid`, z.anna); m != "40" {
		t.Errorf("gekürzt: %s min", m)
	}
	// alles belegt: keine Buchung, Sitzung ohne Verweis
	z.tcEntry(z.berta, "Handbuchung", now.Add(-61*time.Minute), tptr(now.Add(4*time.Minute)))
	if rec := z.zeitStart(z.berta, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start berta: %d %s", rec.Code, rec.Body.String())
	}
	z.e.exec(`UPDATE work_sessions SET started_at = now() - interval '60 minutes' WHERE user_id = $1::uuid AND ended_at IS NULL`, z.berta)
	rec = z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.berta}}, z.devCookie, nil)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "stop_ohne" {
		t.Fatalf("stop berta: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NOT NULL AND time_entry_id IS NULL`, z.berta); n != "1" {
		t.Errorf("Sitzung ohne Buchung: %s", n)
	}
	if n := z.count(`time_entries WHERE user_id = $1::uuid`, z.berta); n != "1" {
		t.Errorf("Buchungen Berta: %s", n)
	}
	for code, want := range map[string]string{
		"stop_kurz":  "Arbeit beendet – gebucht wurde nur die freie Zeit, der Rest war schon gebucht.",
		"stop_ohne":  "Arbeit beendet – ohne Zeitbuchung, die Zeit war schon anders gebucht.",
		"start_zeit": "Arbeit begonnen – die laufende Zeit in der Zeiterfassung wurde beendet.",
	} {
		if zeitNotices[code] != want {
			t.Errorf("%s: %q", code, zeitNotices[code])
		}
	}
}

// Gehen beendet die Arbeit mit der freien Lücke (gehen_kurz) bzw. ohne Buchung (gehen_ohne).
func TestTerminalGehenFitGap(t *testing.T) {
	z := newZeitEnv(t, true)
	now := time.Now()
	for _, p := range []struct {
		who, want string
		from      time.Duration
	}{{z.anna, "gehen_kurz", 20 * time.Minute}, {z.berta, "gehen_ohne", 61 * time.Minute}} {
		z.tcEntry(p.who, "Handbuchung", now.Add(-p.from), tptr(now.Add(4*time.Minute)))
		if rec := z.buchen("kommen", p.who, z.devCookie); rec.Code != http.StatusSeeOther {
			t.Fatalf("kommen: %d", rec.Code)
		}
		if rec := z.zeitStart(p.who, "plant", z.plant); rec.Code != http.StatusSeeOther {
			t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
		}
		z.e.exec(`UPDATE work_sessions SET started_at = $2 WHERE user_id = $1::uuid AND ended_at IS NULL`, p.who, now.Add(-60*time.Minute))
		rec := z.buchen("gehen", p.who, z.devCookie)
		if rec.Code != http.StatusSeeOther || tcNotice(rec) != p.want {
			t.Errorf("gehen: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
		}
		if z.count(`attendance_events WHERE user_id = $1::uuid AND kind = 'gehen'`, p.who) != "1" {
			t.Error("Gehen nicht gebucht")
		}
		if z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, p.who) != "0" {
			t.Error("Arbeit läuft weiter")
		}
		// Arbeit an der Anlage ist kein Vorgang: keine Nachfrage „Macht jemand weiter?“ (7a)
		if z.count(`app_settings WHERE key LIKE $1`, "zfrage:"+z.term+"%") != "0" {
			t.Error("Nachfrage bei Arbeit an der Anlage")
		}
	}
	if m := z.e.id(`SELECT t.duration_min::text FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.user_id = $1::uuid`, z.anna); m != "40" {
		t.Errorf("gekürzt: %s min", m)
	}
	for _, code := range []string{"gehen_kurz", "gehen_ohne", "pause_kurz", "pause_ohne", "wechsel_kurz", "wechsel_ohne"} {
		if zeitNotices[code] == "" {
			t.Errorf("Satz %s fehlt", code)
		}
	}
}

// Korrektur der Arbeitszeit in PDH (Zeit 1, 7b): überschneidet sich die Zeitbuchung mit einer anderen Buchung,
// wird sie in die längste freie Strecke eingepasst (n=fit), die Arbeitszeit selbst bleibt wie eingegeben; ist
// nichts frei, kommt die Seite mit dem Satz und nichts ändert sich.
func TestAttendanceWorkEditOverlap(t *testing.T) {
	z := newZeitEnv(t, true)
	admin := z.e.user("atttc", "admin", false)
	z.e.warm()
	c := z.pdhCookie(admin, "admin")
	now := time.Now().In(workLocation).Truncate(time.Minute)
	z.tcEntry(z.anna, "Handbuchung", now.Add(-5*time.Hour), tptr(now.Add(-4*time.Hour)))
	if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d", rec.Code)
	}
	z.e.exec(`UPDATE work_sessions SET started_at = now() - interval '60 minutes' WHERE user_id = $1::uuid`, z.anna)
	if rec := z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("stop: %d", rec.Code)
	}
	wid := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
	both := func() string {
		return z.e.id(`SELECT w.started_at::text || '|' || w.ended_at::text || '|' || t.started_at::text || '|' || t.ended_at::text FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.id = $1::uuid`, wid)
	}
	before := both()
	// ganz belegt (gewünscht = Handbuchung): Ablehnung, nichts geändert, kein Verlauf
	f := url.Values{"start": {now.Add(-5 * time.Hour).Format(attInputFmt)}, "end": {now.Add(-4 * time.Hour).Format(attInputFmt)}, "reason": {"Zeit stimmte nicht"}}
	rec := z.pdhReq("POST", "/attendance/work/"+wid+"/edit", f, c)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Keine freie Lücke") || !strings.Contains(rec.Body.String(), "überschneidet sich") ||
		strings.Contains(rec.Body.String(), "pdh_time_hard_rules") {
		t.Fatalf("ganz belegt: %d %s", rec.Code, rec.Body.String())
	}
	if after := both(); after != before {
		t.Errorf("trotz Ablehnung geändert: %s → %s", before, after)
	}
	if z.count(`attendance_history WHERE user_id = $1::uuid AND subject = 'work'`, z.anna) != "0" {
		t.Error("Verlauf trotz Ablehnung")
	}
	// gewünscht −4:30 bis −3:00 gegen die Handbuchung −5:00 bis −4:00: Zeitbuchung −4:00 bis −3:00 (60 min),
	// Arbeitszeit wie eingegeben
	f.Set("start", now.Add(-270*time.Minute).Format(attInputFmt))
	f.Set("end", now.Add(-3*time.Hour).Format(attInputFmt))
	rec = z.pdhReq("POST", "/attendance/work/"+wid+"/edit", f, c)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || loc == nil || loc.Query().Get("n") != "fit" ||
		loc.Query().Get("fs") != strconv.FormatInt(now.Add(-4*time.Hour).Unix(), 10) || loc.Query().Get("fe") != strconv.FormatInt(now.Add(-3*time.Hour).Unix(), 10) {
		t.Fatalf("eingepasst: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var ws, we, ts, te time.Time
	var mins int
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT w.started_at, w.ended_at, t.started_at, t.ended_at, t.duration_min FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.id = $1::uuid`, wid).
		Scan(&ws, &we, &ts, &te, &mins))
	if !ws.Equal(now.Add(-270*time.Minute)) || !we.Equal(now.Add(-3*time.Hour)) || !ts.Equal(now.Add(-4*time.Hour)) || !te.Equal(now.Add(-3*time.Hour)) || mins != 60 {
		t.Errorf("Sitzung %v–%v, Buchung %v–%v (%d min)", ws, we, ts, te, mins)
	}
	if z.count(`attendance_history WHERE user_id = $1::uuid AND subject = 'work'`, z.anna) != "1" {
		t.Error("Verlauf fehlt")
	}
	// beide Verläufe nennen nach den eingegebenen Zeiten der Arbeit die gebuchte Strecke
	booked := " (gebucht: " + timeEntryText(now.Add(-4*time.Hour), tptr(now.Add(-3*time.Hour))) + ")"
	lastAtt := func() string {
		return z.e.id(`SELECT new_text FROM attendance_history WHERE user_id = $1::uuid AND subject = 'work' ORDER BY changed_at DESC LIMIT 1`, z.anna)
	}
	lastRec := func() string {
		return z.e.id(`SELECT new_value FROM record_history WHERE ref_type = 'fault' AND ref_id = $1::uuid AND field_name = 'Arbeitszeit' ORDER BY created_at DESC LIMIT 1`, z.fault)
	}
	asked := ", " + now.Add(-270*time.Minute).Format(attTimeFmt) + "–" + now.Add(-3*time.Hour).Format("15:04")
	if got := lastAtt(); !strings.HasSuffix(got, asked+booked) {
		t.Errorf("Verlauf Anwesenheit: %q, erwartet Ende %q", got, asked+booked)
	}
	if got := lastRec(); !strings.HasSuffix(got, asked+booked) {
		t.Errorf("Verlauf am Vorgang: %q, erwartet Ende %q", got, asked+booked)
	}
	// ohne Überschneidung: n=ok
	f.Set("start", now.Add(-3*time.Hour).Format(attInputFmt))
	f.Set("end", now.Add(-2*time.Hour).Format(attInputFmt))
	if rec := z.pdhReq("POST", "/attendance/work/"+wid+"/edit", f, c); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "n=ok") {
		t.Fatalf("ohne Überschneidung: %d %s", rec.Code, rec.Body.String())
	}
	// ohne Einpassen: Text wie bisher (nur die eingegebenen Zeiten)
	plain := ", " + now.Add(-3*time.Hour).Format(attTimeFmt) + "–" + now.Add(-2*time.Hour).Format("15:04")
	if got := lastAtt(); !strings.HasSuffix(got, plain) || strings.Contains(got, "gebucht") {
		t.Errorf("Verlauf Anwesenheit ohne Einpassen: %q", got)
	}
	if got := lastRec(); !strings.HasSuffix(got, plain) || strings.Contains(got, "gebucht") {
		t.Errorf("Verlauf am Vorgang ohne Einpassen: %q", got)
	}
	if m := z.e.id(`SELECT t.duration_min::text FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.id = $1::uuid`, wid); m != "60" {
		t.Errorf("Buchung nicht mitgeführt: %s", m)
	}
	// vergessene Arbeit (ohne Buchung): die neue Buchung wird ebenso eingepasst
	z.e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, infrastructure_id, title, started_at, ended_at, forgotten, origin_via)
		VALUES ($1::uuid, 'fault', $2::uuid, $3::uuid, 'VG-Störung', now() - interval '3 days', now() - interval '3 days', true, $4)`, z.berta, z.fault, z.plant, vorgViaGewaehlt)
	fid := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid AND forgotten`, z.berta)
	z.tcEntry(z.berta, "Handbuchung", now.Add(-5*time.Hour), tptr(now.Add(-4*time.Hour)))
	f.Set("start", now.Add(-270*time.Minute).Format(attInputFmt))
	f.Set("end", now.Add(-3*time.Hour).Format(attInputFmt))
	if rec := z.pdhReq("POST", "/attendance/work/"+fid+"/edit", f, c); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "n=fit") {
		t.Fatalf("vergessen mit Überschneidung: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if z.count(`time_entries t JOIN work_sessions w ON w.time_entry_id = t.id WHERE w.id = $1::uuid AND NOT w.forgotten AND t.duration_min = 60 AND t.started_at = $2`, fid, now.Add(-4*time.Hour)) != "1" {
		t.Error("vergessene Arbeit nicht eingepasst gebucht")
	}
	// vergessen und ganz belegt: Ablehnung, nichts geändert
	z.e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, infrastructure_id, title, started_at, ended_at, forgotten, origin_via)
		VALUES ($1::uuid, 'fault', $2::uuid, $3::uuid, 'VG-Störung', now() - interval '4 days', now() - interval '4 days', true, $4)`, z.berta, z.fault, z.plant, vorgViaGewaehlt)
	fid2 := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid AND forgotten`, z.berta)
	// −5:00 bis −4:30: ganz in der Handbuchung, ohne die eben korrigierte Arbeit ab −4:30 zu berühren
	f.Set("start", now.Add(-5*time.Hour).Format(attInputFmt))
	f.Set("end", now.Add(-270*time.Minute).Format(attInputFmt))
	if rec := z.pdhReq("POST", "/attendance/work/"+fid2+"/edit", f, c); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Keine freie Lücke") {
		t.Fatalf("vergessen ganz belegt: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if z.count(`time_entries WHERE user_id = $1::uuid`, z.berta) != "2" || z.count(`work_sessions WHERE id = $1::uuid AND forgotten AND time_entry_id IS NULL`, fid2) != "1" {
		t.Error("vergessene Arbeit trotz Ablehnung geändert")
	}
	// Löschen über die Schreibstelle
	if rec := z.pdhReq("POST", "/attendance/work/"+wid+"/delete", url.Values{"reason": {"falsch"}}, c); rec.Code != http.StatusSeeOther {
		t.Fatalf("löschen: %d %s", rec.Code, rec.Body.String())
	}
	if z.count(`time_entries WHERE user_id = $1::uuid AND ref_id = $2::uuid`, z.anna, z.fault) != "0" || z.count(`work_sessions WHERE id = $1::uuid`, wid) != "0" {
		t.Error("nicht gelöscht")
	}
}

// Am Terminal gekürzt gebuchte Arbeit (wie TestTerminalStopFitGap): Eine Korrektur mit unveränderten Zeiten der
// Arbeit und Grund wird gespeichert, nicht abgelehnt (vorher: Ablehnung wegen der Handbuchung).
func TestAttendanceWorkEditAfterShortened(t *testing.T) {
	z := newZeitEnv(t, true)
	admin := z.e.user("attshort", "admin", false)
	z.e.warm()
	c := z.pdhCookie(admin, "admin")
	now := time.Now()
	hand := z.tcEntry(z.anna, "Handbuchung", now.Add(-20*time.Minute), tptr(now.Add(4*time.Minute)))
	if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	z.e.exec(`UPDATE work_sessions SET started_at = $2 WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna, now.Add(-60*time.Minute))
	if rec := z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil); rec.Code != http.StatusSeeOther || tcNotice(rec) != "stop_kurz" {
		t.Fatalf("stop: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	wid := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
	var ws, we time.Time
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT started_at, ended_at FROM work_sessions WHERE id = $1::uuid`, wid).Scan(&ws, &we))
	var ts0, te0 time.Time
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT t.started_at, t.ended_at FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.id = $1::uuid`, wid).Scan(&ts0, &te0))
	hist := func() string {
		return z.count(`attendance_history WHERE user_id = $1::uuid`, z.anna) + "/" + z.count(`record_history WHERE ref_id = $1::uuid AND field_name = 'Arbeitszeit'`, z.fault)
	}
	h0 := hist()
	// F2 (Schlussprüfung): Dieselben Minuten wie gespeichert, nur der Grund – nichts geändert: kein „eingepasst“,
	// kein Verlaufseintrag, Sitzung und gekürzte Buchung behalten ihre Sekunden.
	f := url.Values{"start": {ws.In(workLocation).Format(attInputFmt)}, "end": {we.In(workLocation).Format(attInputFmt)}, "reason": {"nur der Grund"}}
	rec := z.pdhReq("POST", "/attendance/work/"+wid+"/edit", f, c)
	if n := tcNotice(rec); rec.Code != http.StatusSeeOther || n != "same" {
		t.Fatalf("nur Grund: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var ws1, we1, ts1, te1 time.Time
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT w.started_at, w.ended_at, t.started_at, t.ended_at FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.id = $1::uuid`, wid).Scan(&ws1, &we1, &ts1, &te1))
	if !ws1.Equal(ws) || !we1.Equal(we) || !ts1.Equal(ts0) || !te1.Equal(te0) {
		t.Errorf("nur Grund hat Zeiten geändert: Sitzung %v–%v (war %v–%v), Buchung %v–%v (war %v–%v)", ws1, we1, ws, we, ts1, te1, ts0, te0)
	}
	if h := hist(); h != h0 {
		t.Errorf("nur Grund schreibt Verlauf: %s → %s", h0, h)
	}
	// Beginn eine Minute früher: die Sitzung reicht bis zum Ende am Terminal und damit in die Handbuchung. Die
	// Buchung wird neu eingepasst: von der neuen Minute des Beginns bis zum Beginn der Handbuchung – immer n=fit,
	// nie „ok“ (das hieße: wie eingegeben, also mit Überschneidung). Das unveränderte Ende behält seine Sekunden.
	early := ws.Truncate(time.Minute).Add(-time.Minute)
	f.Set("start", early.In(workLocation).Format(attInputFmt))
	f.Set("reason", "geprüft")
	rec = z.pdhReq("POST", "/attendance/work/"+wid+"/edit", f, c)
	if n := tcNotice(rec); rec.Code != http.StatusSeeOther || n != "fit" {
		t.Fatalf("Korrektur: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var ts, te, hs, we2 time.Time
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT t.started_at, t.ended_at, w.ended_at FROM work_sessions w JOIN time_entries t ON t.id = w.time_entry_id WHERE w.id = $1::uuid`, wid).Scan(&ts, &te, &we2))
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT started_at FROM time_entries WHERE id = $1::uuid`, hand).Scan(&hs))
	if !ts.Equal(early) || !te.Equal(hs) {
		t.Errorf("Buchung %v–%v, erwartet %v–%v", ts, te, early, hs)
	}
	if !we2.Equal(we) {
		t.Errorf("Ende der Sitzung %v, erwartet unverändert %v (Sekunden)", we2, we)
	}
	var overlap int
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT count(*) FROM time_entries a, time_entries b WHERE a.user_id = $1::uuid AND b.user_id = a.user_id AND a.id < b.id
		AND a.started_at < COALESCE(b.ended_at, 'infinity') AND COALESCE(a.ended_at, 'infinity') > b.started_at`, z.anna).Scan(&overlap))
	if overlap != 0 {
		t.Errorf("%d Überschneidungen", overlap)
	}
}

// Archivierter Vorgang (W1): Auch der Verlauf am archivierten Vorgang nennt nach den eingegebenen Zeiten der Arbeit
// die gebuchte Strecke, ebenso der Verlauf der Anwesenheit.
func TestAttendanceWorkEditArchivedHistoryFitted(t *testing.T) {
	z := newZeitEnv(t, true)
	admin := z.e.user("attarch", "admin", false)
	z.e.warm()
	c := z.pdhCookie(admin, "admin")
	now := time.Now().In(workLocation).Truncate(time.Minute)
	z.tcEntry(z.anna, "Handbuchung", now.Add(-5*time.Hour), tptr(now.Add(-4*time.Hour)))
	if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther {
		t.Fatalf("start: %d", rec.Code)
	}
	z.e.exec(`UPDATE work_sessions SET started_at = now() - interval '60 minutes' WHERE user_id = $1::uuid`, z.anna)
	if rec := z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("stop: %d", rec.Code)
	}
	wid := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid`, z.anna)
	z.e.exec(`UPDATE faults SET status = 'resolved', archived_at = now() WHERE id = $1::uuid`, z.fault)
	f := url.Values{"start": {now.Add(-270 * time.Minute).Format(attInputFmt)}, "end": {now.Add(-3 * time.Hour).Format(attInputFmt)}, "reason": {"Stempeluhr falsch"}}
	rec := z.pdhReq("POST", "/attendance/work/"+wid+"/edit", f, c)
	if rec.Code != http.StatusSeeOther || tcNotice(rec) != "fit" {
		t.Fatalf("eingepasst: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	want := ", " + now.Add(-270*time.Minute).Format(attTimeFmt) + "–" + now.Add(-3*time.Hour).Format("15:04") +
		" (gebucht: " + timeEntryText(now.Add(-4*time.Hour), tptr(now.Add(-3*time.Hour))) + ")"
	var nv, msg string
	z.e.must(z.e.pool.QueryRow(z.e.ctx, `SELECT new_value, message FROM record_history WHERE ref_type = 'fault' AND ref_id = $1::uuid AND field_name = 'Arbeitszeit'
		ORDER BY created_at DESC LIMIT 1`, z.fault).Scan(&nv, &msg))
	if !strings.HasSuffix(nv, want) || !strings.Contains(msg, want) || !strings.HasSuffix(msg, " – Stempeluhr falsch") {
		t.Errorf("Verlauf am archivierten Vorgang: %q / %q, erwartet Ende %q", nv, msg, want)
	}
	if got := z.e.id(`SELECT new_text FROM attendance_history WHERE user_id = $1::uuid AND subject = 'work' ORDER BY changed_at DESC LIMIT 1`, z.anna); !strings.HasSuffix(got, want) {
		t.Errorf("Verlauf Anwesenheit: %q, erwartet Ende %q", got, want)
	}
}

// Hinweis nach dem Einpassen auf der Seite: nennt die gebuchte Strecke; ungültige, riesige oder vertauschte Werte
// zeigen den Satz von „ok“ – nie einen Fehler oder fremden Text.
func TestAttendanceFitNotice(t *testing.T) {
	z := newZeitEnv(t, true)
	z.chdirRoot(t)
	admin := z.e.user("attfit", "admin", false)
	z.e.warm()
	c := z.pdhCookie(admin, "admin")
	s := time.Date(2026, 12, 4, 22, 0, 0, 0, workLocation)
	e := time.Date(2026, 12, 5, 6, 0, 0, 0, workLocation)
	q := func(fs, fe string) string {
		return "/attendance?" + url.Values{"n": {"fit"}, "fs": {fs}, "fe": {fe}}.Encode()
	}
	unix := func(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }
	rec := z.pdhReq("GET", q(unix(s), unix(e)), nil, c)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Gespeichert – die Zeit wurde in die freie Lücke eingepasst: gebucht ist Fr 04.12. 22:00 – Sa 05.12. 06:00.") {
		t.Errorf("Hinweis: %d %s", rec.Code, rec.Body.String())
	}
	ok := attNotices["ok"]
	for name, v := range map[string][2]string{
		"ungültig":    {"abc", unix(e)},
		"leer":        {"", ""},
		"vertauscht":  {unix(e), unix(s)},
		"gleich":      {unix(s), unix(s)},
		"riesig":      {"99999999999999999999", "999999999999999999999"},
		"sehr groß":   {"9000000000000", "9000000003600"},
		"negativ":     {"-3600", "0"},
		"zu lang":     {unix(s.AddDate(0, 0, -3)), unix(e)},
		"Skript":      {"<script>alert(1)</script>", unix(e)},
		"weit voraus": {unix(time.Now().AddDate(1, 0, 0)), unix(time.Now().AddDate(1, 0, 0).Add(time.Hour))},
	} {
		rec := z.pdhReq("GET", q(v[0], v[1]), nil, c)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, ok) || strings.Contains(body, "eingepasst") || strings.Contains(body, "<script>alert") {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

// Sperrreihenfolge: Korrektur in PDH und Arbeit beenden am Terminal für dieselbe Person gleichzeitig – erst die
// Sperre der Person, dann die Zeile. Der Test hält die Zeile der Sitzung fest, bis beide warten; mit der
// umgekehrten Reihenfolge in attWorkChange verklemmen sie sich (Gegenprobe im Bericht).
func TestAttendanceLockOrder(t *testing.T) {
	z := newZeitEnv(t, true)
	admin := z.e.user("attlock", "admin", false)
	z.e.warm()
	c := z.pdhCookie(admin, "admin")
	ctx := z.e.ctx
	// wartende Anfragen beider Wege: Zeile der Sitzung (FOR UPDATE) oder Sperre der Person (Advisory-Lock)
	waiting := func() int {
		var n int
		z.e.must(z.e.pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND pid <> pg_backend_pid()
			  AND (query LIKE '%work_sessions%' OR query LIKE '%pg_advisory_xact_lock%')`).Scan(&n))
		return n
	}
	waitFor := func(what string, n int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for waiting() < n {
			if time.Now().After(deadline) {
				t.Fatalf("%s wartet nicht", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	for i := 0; i < 20; i++ {
		if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther {
			t.Fatalf("%d start: %d %s", i, rec.Code, rec.Body.String())
		}
		wid := z.e.id(`SELECT id::text FROM work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna)
		hold, err := z.e.pool.Begin(ctx)
		z.e.must(err)
		defer hold.Rollback(ctx) //nolint:errcheck // ein Abbruch lässt keine Sperre stehen (nach Commit wirkungslos)
		if _, err := hold.Exec(ctx, `SELECT 1 FROM work_sessions WHERE id = $1::uuid FOR UPDATE`, wid); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var a, b *httptest.ResponseRecorder
		wg.Add(2)
		go func() {
			defer wg.Done()
			a = z.pdhReq("POST", "/attendance/work/"+wid+"/edit", url.Values{"start": {"2026-01-01T07:00"}, "end": {"2026-01-01T08:00"}, "reason": {"x"}}, c)
		}()
		waitFor("Korrektur", 1)
		go func() {
			defer wg.Done()
			b = z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil)
		}()
		waitFor("Terminal", 2)
		z.e.must(hold.Commit(ctx))
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatalf("%d: hängt", i)
		}
		if a.Code != http.StatusSeeOther || !strings.Contains(a.Header().Get("Location"), "n=running") {
			t.Fatalf("%d Korrektur: %d %q %s", i, a.Code, a.Header().Get("Location"), a.Body.String())
		}
		if b.Code != http.StatusSeeOther {
			t.Fatalf("%d Terminal: %d %s", i, b.Code, b.Body.String())
		}
		if z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna) != "0" {
			t.Fatalf("%d: Arbeit läuft noch", i)
		}
		// nächste Runde ohne Überschneidung mit der eben gebuchten Arbeit
		z.e.exec(`UPDATE time_entries SET started_at = started_at - interval '1 day', ended_at = ended_at - interval '1 day' WHERE user_id = $1::uuid AND ended_at IS NOT NULL`, z.anna)
	}
}

// P5 (C4.w5): Bestand von vor dem Update – die Zeit der Zeiterfassung und die Arbeit am Terminal laufen gleichzeitig
// (heute lehnt der Auslöser eine solche Uhr ab; work_sessions hat keinen Auslöser, deshalb lässt sich der Stand so
// nachstellen). Der erste Stopp und der erste Start lösen ihn ohne Ablehnung auf; danach läuft höchstens eine Sache und
// keine zwei Buchungen der Person überschneiden sich.
func TestLegacyClockAndWorkResolve(t *testing.T) {
	cases := []struct {
		name               string
		act                func(z *zeitEnv, svc *timetracking.Service, clock string) error
		wantClock, wantWrk string
	}{
		{"Stopp der Uhr", func(z *zeitEnv, svc *timetracking.Service, clock string) error {
			_, err := svc.StopWith(z.e.ctx, clock, z.anna, time.Time{})
			return err
		}, "0", "1"},
		{"Stopp der Arbeit am Terminal", func(z *zeitEnv, _ *timetracking.Service, _ string) error {
			if rec := z.req("POST", "/terminal/zeit/arbeit/stop", url.Values{"who": {z.anna}}, z.devCookie, nil); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err") {
				return fmt.Errorf("stop: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
			}
			return nil
		}, "1", "0"},
		{"Start einer Zeit", func(z *zeitEnv, svc *timetracking.Service, _ string) error {
			_, _, err := svc.StartWith(z.e.ctx, &timetracking.CreateEntryInput{RefType: timetracking.RefTicket, RefID: z.ticket, Description: "neu"}, z.anna, timecheck.Opts{})
			return err
		}, "1", "0"},
		{"Start der Arbeit am Terminal", func(z *zeitEnv, _ *timetracking.Service, _ string) error {
			if rec := z.zeitStart(z.anna, "fault", z.fault); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err") {
				return fmt.Errorf("start: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
			}
			return nil
		}, "0", "1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			z := newZeitEnv(t, true)
			svc := timetracking.NewService(timetracking.NewRepository(z.e.pool))
			svc.SetWorkStopper(z.h.workStopForStart)
			now := time.Now()
			clock := z.tcEntry(z.anna, "Montage", now.Add(-3*time.Hour), nil)
			z.e.exec(`INSERT INTO work_sessions (user_id, ref_type, ref_id, infrastructure_id, title, started_at)
				VALUES ($1::uuid, 'plant', $2::uuid, $2::uuid, 'Rüsten', $3)`, z.anna, z.plant, now.Add(-time.Hour))
			if err := c.act(z, svc, clock); err != nil {
				t.Fatalf("abgelehnt: %v", err)
			}
			if n := z.count(`time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != c.wantClock {
				t.Errorf("laufende Zeiten: %s, erwartet %s", n, c.wantClock)
			}
			if n := z.count(`work_sessions WHERE user_id = $1::uuid AND ended_at IS NULL`, z.anna); n != c.wantWrk {
				t.Errorf("laufende Arbeit: %s, erwartet %s", n, c.wantWrk)
			}
			if n := z.count(`time_entries a JOIN time_entries b ON a.user_id = b.user_id AND a.id < b.id
				WHERE a.user_id = $1::uuid AND a.ended_at IS DISTINCT FROM a.started_at AND b.ended_at IS DISTINCT FROM b.started_at
				AND tstzrange(a.started_at, COALESCE(a.ended_at, 'infinity')) && tstzrange(b.started_at, COALESCE(b.ended_at, 'infinity'))`, z.anna); n != "0" {
				t.Errorf("%s Buchungen überschneiden sich", n)
			}
		})
	}
}
