//go:build integration

// Schnittstelle /api/v1/time schreibt über timecheck (Zeit 1, Aufgabe 4).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TimeAPI -count=1
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/modules/timetracking"
	"pdh/pkg/middleware"
)

type timeAPIFx struct {
	owner  string // legt die Tickets an (uuid)
	e      *atEnv
	router http.Handler
}

const timeAPISecret = "test-geheim-zeit"

func newTimeAPIFx(t *testing.T) *timeAPIFx {
	t.Helper()
	e := newATEnv(t)
	// Prüfungen anderer Tests gelten für den ganzen Prozess (ihr Pool ist zu): hier ohne sie
	middleware.SetAccountCheck(nil)
	middleware.SetSessionRevokedCheck(func(*http.Request, string) bool { return false })
	t.Cleanup(func() { // F15 (C5.kl1): beide Prüfungen zurück, nicht nur die des Kontos
		middleware.SetAccountCheck(nil)
		middleware.SetSessionRevokedCheck(nil)
	})
	api := timetracking.NewHandler(timetracking.NewService(timetracking.NewRepository(e.pool)))
	return &timeAPIFx{e: e, router: api.Routes(timeAPISecret)}
}

// person legt eine Person an; ihre Buchungen werden vor ihr entfernt.
func (f *timeAPIFx) person(name string) string {
	f.e.t.Helper()
	uid := f.e.user(name, "viewer", false)
	f.e.t.Cleanup(func() {
		_, _ = f.e.pool.Exec(context.Background(), `DELETE FROM time_entries WHERE user_id = $1::uuid`, uid)
	})
	return uid
}

type timeAPIResp struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
}

func (f *timeAPIFx) do(uid, method, path, body string) (int, timeAPIResp) {
	f.e.t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "role": "viewer", "exp": time.Now().Add(time.Hour).Unix()}).
		SignedString([]byte(timeAPISecret))
	f.e.must(err)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	var out timeAPIResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.e.t.Fatalf("%s %s: Antwort %d nicht lesbar: %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Code, out
}

// uuid: Kennung eines echten Tickets – gebucht wird nur auf Vorgänge, die es gibt (TargetGone).
func (f *timeAPIFx) uuid() string {
	f.e.t.Helper()
	if f.owner == "" {
		f.owner = f.e.user("tapi-tk", "viewer", false)
	}
	id := f.e.id(`INSERT INTO tickets (title, created_by) VALUES ('zz Zeit-API', $1::uuid) RETURNING id::text`, f.owner)
	f.e.t.Cleanup(func() { _, _ = f.e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, id) })
	return id
}

func (f *timeAPIFx) add(uid, ref string, s time.Time, end *time.Time) string {
	return f.e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'ticket', $2::uuid, $3, $4, CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE 0 END) RETURNING id::text`, uid, ref, s, end)
}

func timeBody(ref string, s time.Time, end *time.Time) string {
	b := `{"ref_type":"ticket","ref_id":"` + ref + `","description":"Prüfung"`
	if !s.IsZero() {
		b += `,"started_at":"` + s.Format(time.RFC3339) + `"`
	}
	if end != nil {
		b += `,"ended_at":"` + end.Format(time.RFC3339) + `"`
	}
	return b + "}"
}

func TestTimeAPIRefusals(t *testing.T) {
	f := newTimeAPIFx(t)
	u := f.person("tapi-ref")
	now := time.Now().Truncate(time.Minute)
	cases := []struct {
		name string
		s    time.Time
		end  time.Time
		want string
	}{
		{"Ende vor Beginn", now.Add(-time.Hour), now.Add(-2 * time.Hour), "Das Ende liegt vor dem Beginn."},
		{"Zukunft", now.Add(time.Hour), now.Add(2 * time.Hour), "Beginn und Ende dürfen höchstens 5 Minuten in der Zukunft liegen."},
	}
	for _, c := range cases {
		code, out := f.do(u, "POST", "/", timeBody(f.uuid(), c.s, &c.end))
		if code != http.StatusConflict || out.Error != c.want || strings.Contains(out.Error, "SQLSTATE") {
			t.Errorf("%s: %d %q", c.name, code, out.Error)
		}
	}
	// Überschneidung mit einer eigenen Buchung
	s := now.Add(-4 * time.Hour)
	e := s.Add(time.Hour)
	f.add(u, f.uuid(), s, &e)
	ns, ne := s.Add(30*time.Minute), e.Add(30*time.Minute)
	code, out := f.do(u, "POST", "/", timeBody(f.uuid(), ns, &ne))
	if code != http.StatusConflict || !strings.Contains(out.Error, "deiner Buchung von") || strings.Contains(out.Error, "SQLSTATE") {
		t.Errorf("Überschneidung: %d %q", code, out.Error)
	}
	var n int
	f.e.must(f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid`, u).Scan(&n))
	if n != 1 {
		t.Errorf("%d Zeilen, erwartet 1", n)
	}
	// manuell ohne Überschneidung: 201
	ms, me := s.Add(-2*time.Hour), s.Add(-time.Hour)
	if code, out := f.do(u, "POST", "/", timeBody(f.uuid(), ms, &me)); code != http.StatusCreated {
		t.Errorf("manuell: %d %q", code, out.Error)
	}
}

func TestTimeAPIStartStop(t *testing.T) {
	f := newTimeAPIFx(t)
	u, other := f.person("tapi-ss"), f.person("tapi-ss-x")
	old := f.add(u, f.uuid(), time.Now().Add(-time.Hour), nil)
	ref := f.uuid()
	// Start bei laufender Zeit: die alte endet, die neue läuft
	code, out := f.do(u, "POST", "/", timeBody(ref, time.Time{}, nil))
	var started struct {
		ID      string     `json:"id"`
		EndedAt *time.Time `json:"ended_at"`
		Notice  string     `json:"notice"`
		Stopped []struct {
			ID      string `json:"id"`
			Minutes int    `json:"minutes"`
			Stale   bool   `json:"stale"`
		} `json:"stopped"`
	}
	f.e.must(json.Unmarshal(out.Data, &started))
	if code != http.StatusCreated || started.ID == "" || started.EndedAt != nil || started.Notice != "" ||
		len(started.Stopped) != 1 || started.Stopped[0].ID != old || started.Stopped[0].Stale || started.Stopped[0].Minutes < 59 {
		t.Fatalf("Start: %d %s", code, out.Data)
	}
	var oldEnded bool
	f.e.must(f.e.pool.QueryRow(f.e.ctx, `SELECT ended_at IS NOT NULL FROM time_entries WHERE id = $1::uuid`, old).Scan(&oldEnded))
	if !oldEnded {
		t.Error("alte Zeit läuft noch")
	}
	// derselbe Start noch einmal: 200 mit Hinweis, dieselbe Zeit
	code, out = f.do(u, "POST", "/", timeBody(ref, time.Time{}, nil))
	var again struct {
		ID     string `json:"id"`
		Notice string `json:"notice"`
	}
	f.e.must(json.Unmarshal(out.Data, &again))
	if code != http.StatusOK || again.ID != started.ID || again.Notice != "Die Zeit läuft schon." {
		t.Errorf("zweiter Start: %d %s", code, out.Data)
	}
	var running int
	f.e.must(f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM time_entries WHERE user_id = $1::uuid AND ended_at IS NULL`, u).Scan(&running))
	if running != 1 {
		t.Errorf("laufend %d, erwartet 1", running)
	}
	// Stopp einer fremden Zeit: 404, die Zeit läuft weiter
	if code, out := f.do(other, "POST", "/"+started.ID+"/stop", `{}`); code != http.StatusNotFound || strings.Contains(out.Error, "SQLSTATE") {
		t.Errorf("fremder Stopp: %d %q", code, out.Error)
	}
	// eigener Stopp: 200 mit Minuten, zweimal: 409
	code, out = f.do(u, "POST", "/"+started.ID+"/stop", `{}`)
	var stopped map[string]any
	f.e.must(json.Unmarshal(out.Data, &stopped))
	if _, ok := stopped["minutes"]; code != http.StatusOK || !ok || stopped["status"] != "gestoppt" || stopped["skipped"] != false {
		t.Errorf("Stopp: %d %s", code, out.Data)
	}
	if code, out := f.do(u, "POST", "/"+started.ID+"/stop", `{}`); code != http.StatusConflict || out.Error != "Die Zeit läuft nicht mehr." {
		t.Errorf("zweiter Stopp: %d %q", code, out.Error)
	}
	// unbekannte Kennung: 404 ohne Text der Datenbank
	if code, out := f.do(u, "POST", "/kein-uuid/stop", `{}`); code != http.StatusNotFound || strings.Contains(out.Error, "SQLSTATE") {
		t.Errorf("unbekannt: %d %q", code, out.Error)
	}
	// Löschen der eigenen Zeit: unverändert 200
	if code, out := f.do(u, "DELETE", "/"+started.ID, ""); code != http.StatusOK {
		t.Errorf("löschen: %d %q", code, out.Error)
	}
	// fremde löschen ohne DeleteOther: 404, Zeile bleibt
	if code, _ := f.do(other, "DELETE", "/"+old, ""); code != http.StatusNotFound {
		t.Errorf("fremd löschen: %d", code)
	}
	var n int
	f.e.must(f.e.pool.QueryRow(f.e.ctx, `SELECT count(*) FROM time_entries WHERE id = $1::uuid`, old).Scan(&n))
	if n != 1 {
		t.Error("fremde Zeit gelöscht")
	}
}

// F10: Ein nicht lesbarer Körper beim Stopp wird mit 400 abgewiesen – die Zeit läuft weiter (vorher: Stopp „jetzt“).
// Ein leerer Körper bleibt erlaubt und stoppt jetzt.
func TestTimeAPIStopBadBody(t *testing.T) {
	f := newTimeAPIFx(t)
	u := f.person("tapi-bad")
	run := f.add(u, f.uuid(), time.Now().Add(-time.Hour), nil)
	for _, body := range []string{`{"ended_at":`, `{"ended_at":"gestern"}`, `[]`, `{} ungültig`, `{}{}`} {
		if code, out := f.do(u, "POST", "/"+run+"/stop", body); code != http.StatusBadRequest {
			t.Errorf("Körper %q: %d %q, erwartet 400", body, code, out.Error)
		}
	}
	var running bool
	f.e.must(f.e.pool.QueryRow(f.e.ctx, `SELECT ended_at IS NULL FROM time_entries WHERE id = $1::uuid`, run).Scan(&running))
	if !running {
		t.Fatal("Zeit trotz unlesbarem Körper gestoppt")
	}
	before := time.Now()
	if code, out := f.do(u, "POST", "/"+run+"/stop", ""); code != http.StatusOK {
		t.Errorf("leerer Körper: %d %q, erwartet 200", code, out.Error)
	}
	after := time.Now()
	// leerer Körper stoppt jetzt: das Ende liegt im Zeitfenster des Aufrufs (Datenbank speichert Mikrosekunden)
	var ended *time.Time
	f.e.must(f.e.pool.QueryRow(f.e.ctx, `SELECT ended_at FROM time_entries WHERE id = $1::uuid`, run).Scan(&ended))
	if ended == nil {
		t.Fatal("leerer Körper: Zeit läuft weiter")
	}
	if ended.Before(before.Truncate(time.Microsecond)) || ended.After(after) {
		t.Errorf("leerer Körper: Ende %s außerhalb des Aufrufs [%s, %s]", ended.Format(time.RFC3339Nano), before.Format(time.RFC3339Nano), after.Format(time.RFC3339Nano))
	}
}
