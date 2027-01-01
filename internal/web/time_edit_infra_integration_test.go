//go:build integration

// Zeitbuchung ändern (TimeEditWeb): neue Anlage nur in erlaubter Abteilung, alles in
// einer Transaktion, gleiche Antwort für fremde und fehlende Einträge.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TimeEditInfra ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

func TestTimeEditInfraDepartment(t *testing.T) {
	e := newATEnv(t)
	t.Chdir("../..")
	deptA, deptB := e.dept("TEA"), e.dept("TEB")
	infraA, infraA2, infraB := e.infra("TE-A ", deptA, ""), e.infra("TE-A2 ", deptA, ""), e.infra("TE-B ", deptB, "")
	role := "tetest" + e.sfx // Rolle ohne eigene Rechte
	owner := e.user("teow", role, false)
	e.grant(owner, "infrastructure.view", deptA, true)
	lead := e.user("tele", role, false) // Zeiten aller sehen nur in Abteilung A
	e.grant(lead, "timetracking.view_all", deptA, true)
	stranger := e.user("test", role, false)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, time: timetracking.NewService(timetracking.NewRepository(e.pool))}
	pathA := h.infraPath(e.ctx, infraA)
	// zwei Minuten im laufenden Monat: eigene Zeiten ändert die Person ohne weiteres Recht nur dort (auch am Ersten früh)
	first := monthSlot(0)
	plant := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind)
		VALUES ($1::uuid, 'production', $2::uuid, $3, $4, $5, 2, $2::uuid, 'plant') RETURNING id::text`,
		owner, infraA, "Anlage: "+pathA+" – Öl", first, first.Add(2*time.Minute))
	t.Cleanup(func() { e.exec(`DELETE FROM time_entries WHERE user_id = $1::uuid`, owner) })

	r := chi.NewRouter()
	r.Post("/time/{id}/edit-web", h.TimeEditWeb)
	edit := func(uid, id string, form url.Values) *httptest.ResponseRecorder {
		req := withUser(httptest.NewRequest(http.MethodPost, "/time/"+id+"/edit-web", strings.NewReader(form.Encode())),
			&users.User{ID: uid, Role: users.Role(role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	var st, en time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT started_at, ended_at FROM time_entries WHERE id = $1::uuid`, plant).Scan(&st, &en))
	sAt, eAt := st.In(time.Local).Format("2006-01-02T15:04"), en.In(time.Local).Format("2006-01-02T15:04")
	later := st.Add(time.Minute).In(time.Local).Format("2006-01-02T15:04")
	form := func(desc, start, infra string) url.Values {
		v := url.Values{"description": {desc}, "started_at": {start}, "ended_at": {eAt}}
		if infra != "-" {
			v.Set("infrastructure_id", infra)
		}
		return v
	}
	state := func() (infra, desc, started string) {
		var s time.Time
		e.must(e.pool.QueryRow(e.ctx, `SELECT infrastructure_id::text, description, started_at FROM time_entries WHERE id = $1::uuid`, plant).Scan(&infra, &desc, &s))
		return infra, desc, s.In(time.Local).Format("2006-01-02T15:04")
	}
	origDesc := "Anlage: " + pathA + " – Öl"

	// (1) eigene Buchung in eine fremde Abteilung: abgelehnt, nichts geändert (auch nicht Zeit/Text)
	if rec := edit(owner, plant, form("neu", later, infraB)); rec.Code != http.StatusForbidden {
		t.Errorf("Besitzer, fremde Abteilung: %d %s", rec.Code, rec.Body.String())
	}
	if gi, gd, gs := state(); gi != infraA || gd != origDesc || gs != sAt {
		t.Errorf("nach Ablehnung geändert: %s %q %s", gi, gd, gs)
	}
	// unveränderte Anlage: Zeit und Text ändern geht ohne weitere Prüfung
	if rec := edit(owner, plant, form(origDesc, sAt, infraA)); rec.Code != http.StatusOK {
		t.Errorf("Anlage unverändert: %d %s", rec.Code, rec.Body.String())
	}
	// Verschieben im Zeitstrahl (ohne Anlage im Formular)
	if rec := edit(owner, plant, form("", sAt, "-")); rec.Code != http.StatusOK {
		t.Errorf("ohne Anlage im Formular: %d %s", rec.Code, rec.Body.String())
	}
	// eigene Buchung auf eine sichtbare Anlage
	if rec := edit(owner, plant, form(origDesc, sAt, infraA2)); rec.Code != http.StatusOK {
		t.Fatalf("Besitzer, sichtbare Anlage: %d %s", rec.Code, rec.Body.String())
	}
	if gi, _, _ := state(); gi != infraA2 {
		t.Errorf("Anlage nicht gewechselt: %s", gi)
	}
	// Zeiten aller sehen nur in A: fremde Buchung nach B schieben ist verboten, innerhalb A erlaubt
	if rec := edit(lead, plant, form("", sAt, infraB)); rec.Code != http.StatusForbidden {
		t.Errorf("Leitung, fremde Abteilung: %d %s", rec.Code, rec.Body.String())
	}
	if rec := edit(lead, plant, form("", sAt, infraA)); rec.Code != http.StatusOK {
		t.Errorf("Leitung, eigene Abteilung: %d %s", rec.Code, rec.Body.String())
	}
	if gi, _, _ := state(); gi != infraA {
		t.Errorf("Leitung: Anlage %s", gi)
	}

	// (2) Fehler beim letzten Schritt (Tätigkeit gibt es nicht): nichts bleibt halb gespeichert
	_, descBefore, _ := state()
	bad := form("halb", later, infraA2)
	bad.Set("activity_id", "00000000-0000-7000-8000-000000000001")
	if rec := edit(owner, plant, bad); rec.Code == http.StatusOK {
		t.Errorf("unbekannte Tätigkeit angenommen: %s", rec.Body.String())
	}
	if gi, gd, gs := state(); gi != infraA || gd != descBefore || gs != sAt {
		t.Errorf("teilweise gespeichert: %s %q %s", gi, gd, gs)
	}

	// (3) fremder und fehlender Eintrag: gleiche Antwort, kein Hinweis auf die Art
	foreign := edit(stranger, plant, form("x", sAt, ""))
	missing := edit(stranger, "00000000-0000-7000-8000-0000000000ff", form("x", sAt, ""))
	if foreign.Code != missing.Code || foreign.Body.String() != missing.Body.String() || foreign.Code != http.StatusNotFound {
		t.Errorf("fremd %d %q, fehlend %d %q", foreign.Code, foreign.Body.String(), missing.Code, missing.Body.String())
	}

	// (4) Pool mit nur einer Verbindung: Anlagenwechsel darf in der offenen
	// Transaktion keine zweite Verbindung brauchen (sonst hängt die Anfrage).
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(one.Close)
	h.db = one
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	req := withUser(httptest.NewRequestWithContext(ctx, http.MethodPost, "/time/"+plant+"/edit-web", strings.NewReader(form(origDesc, sAt, infraA2).Encode())),
		&users.User{ID: owner, Role: users.Role(role)})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || ctx.Err() != nil {
		t.Errorf("eine Verbindung: %d %s (ctx %v)", rec.Code, rec.Body.String(), ctx.Err())
	}
	if gi, _, _ := state(); gi != infraA2 {
		t.Errorf("eine Verbindung: Anlage %s", gi)
	}
	h.db = e.pool
}
