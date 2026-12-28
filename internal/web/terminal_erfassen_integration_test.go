//go:build integration

// Terminal › Erfassen (0.82.468). Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TerminalErfassen ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
)

func TestTerminalErfassen(t *testing.T) {
	v := newVgEnv(t, false)
	e := v.e
	v.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	v.h.maint = maintenance.NewService(maintenance.NewRepository(e.pool))
	asset := func(name, parent, dept string) (string, string) {
		full := name + e.sfx
		id := e.id(`INSERT INTO infrastructure (name, type, parent_id, department_id) VALUES ($1, 'vehicle', NULLIF($2,'')::uuid, NULLIF($3,'')::uuid) RETURNING id::text`, full, parent, dept)
		t.Cleanup(func() {
			bg := context.Background()
			_, _ = e.pool.Exec(bg, `DELETE FROM asset_links WHERE from_id = $1::uuid`, id)
			_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, id)
		})
		return id, full
	}
	car, carName := asset("TE-Stapler ", v.plant, "")
	parked, parkedName := asset("TE-Abgestellt ", "", v.dept) // Standort im Baum des Terminals
	e.exec(`INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role) VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'located_at')`, parked, v.sub)
	foreign, foreignName := asset("TE-Fremd ", v.foreign, v.dept) // nicht an diesem Terminal
	other, otherName := asset("TE-Andere ", v.plant, v.otherDept) // im Baum, andere Abteilung
	km, _, tank := captureFields(e, car, parked, foreign, other)
	card := v.vgCard()
	for _, p := range []string{"infrastructure.view", "infrastructure.readings"} {
		e.grant(card, p, v.dept, true)
	}
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE path = $1`, terminalErfURL)
	})

	get := func(q string) *httptest.ResponseRecorder { return v.do("GET", terminalErfURL+q, nil, v.devCookie) }
	post := func(kv ...string) *httptest.ResponseRecorder {
		return v.do("POST", terminalErfURL, captureKV(kv...), v.devCookie)
	}
	n := func(infra, field string) int {
		return e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, infra, field)
	}

	// Schalter aus (Vorgabe): keine Kachel, Seite und Speichern 404
	if strings.Contains(v.do("GET", "/terminal/neu", nil, v.devCookie).Body.String(), `href="/terminal/erfassen"`) {
		t.Error("Kachel ohne Schalter")
	}
	if a, b := get("").Code, post("geraet", car).Code; a != http.StatusNotFound || b != http.StatusNotFound {
		t.Errorf("Schalter aus: %d %d", a, b)
	}
	_, err := v.h.setTerminalFunctionsDetail(e.ctx, v.term, map[string]bool{"erfassen": true})
	e.must(err)
	if !strings.Contains(v.do("GET", "/terminal/neu", nil, v.devCookie).Body.String(), `href="/terminal/erfassen"`) {
		t.Error("Kachel fehlt")
	}

	// nur mit Karte: ohne Anmeldung nichts
	e.must(v.h.saveTerminalVorgaengeModus(e.ctx, v.term, vorgModusNurKarte, v.term))
	captureText(t, "nur Karte", get("").Body.String(), []string{"Bitte mit der Karte anmelden"}, []string{carName})
	w := post("geraet", car, "person", card, "once", newBookOnce(), "field", km, "value", "10")
	if w.Code != http.StatusForbidden || n(car, km) != 0 {
		t.Errorf("ohne Karte gespeichert: %d", w.Code)
	}
	captureText(t, "Anmeldung abgelaufen", w.Body.String(), []string{"Es ist nichts gespeichert", "Zurück", `data-mode="erfassen"`, `data-erf-card=""`}, []string{carName})

	// mit Karte zählen die Rechte der Person; sie steht am Wert
	v.pdhEnv.card(card)
	captureText(t, "mit Karte", get("").Body.String(), []string{carName, parkedName}, []string{foreignName, otherName})
	captureText(t, "Formular", get("?geraet="+car).Body.String(), []string{`name="liters"`, `name="person" value="` + card + `"`, `data-card-in="1"`, `data-erf-card="`}, []string{`data-erf-card=""`})
	for _, id := range []string{foreign, other} {
		if w := get("?geraet=" + id); w.Code != http.StatusNotFound {
			t.Errorf("fremdes Gerät: %d", w.Code)
		} else {
			captureText(t, "fremdes Gerät", w.Body.String(), []string{"Gerät nicht gefunden", "Zurück", carName}, []string{foreignName, otherName})
		}
		if w := post("geraet", id, "person", card, "once", newBookOnce(), "field", km, "value", "10"); w.Code != http.StatusNotFound || n(id, km) != 0 {
			t.Errorf("Speichern am fremden Gerät: %d", w.Code)
		} else {
			captureText(t, "Speichern am fremden Gerät", w.Body.String(), []string{"Es ist nichts gespeichert", "Zurück"}, []string{foreignName, otherName})
		}
	}
	form := []string{"geraet", car, "person", card, "once", newBookOnce(), "what", "tank", "liters", "20", "km", "500"}
	if w := post(form...); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "ok=tank") {
		t.Fatalf("Tankung: %d %s", w.Code, w.Body)
	}
	if w := post(form...); !strings.Contains(w.Header().Get("Location"), "ok=doppelt") || n(car, tank) != 1 || n(car, km) != 1 {
		t.Errorf("doppeltes Absenden: %q, %d Werte", w.Header().Get("Location"), n(car, tank))
	}
	if c := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND entered_by = $2::uuid`, car, card); c != 2 {
		t.Errorf("Person am Wert: %d", c)
	}
	// Zählerregeln wie am PC: kleiner fragt nach, Tausch mit Grund
	once := newBookOnce()
	w = post("geraet", car, "person", card, "once", once, "field", km, "value", "100")
	captureText(t, "kleiner", w.Body.String(), []string{`name="reset" value="1"`}, nil)
	if w.Code != http.StatusUnprocessableEntity || n(car, km) != 1 {
		t.Errorf("kleinerer Stand: %d", w.Code)
	}
	if w := post("geraet", car, "person", card, "once", once, "field", km, "value", "100", "reset", "1", "note", "neu"); w.Code != http.StatusSeeOther || n(car, km) != 2 {
		t.Errorf("Tausch: %d", w.Code)
	}

	// Anmeldung hat gewechselt: nichts gespeichert
	if w := post("geraet", car, "person", "", "once", newBookOnce(), "field", km, "value", "110"); w.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(w.Body.String(), "Anmeldung am Terminal hat gewechselt") || n(car, km) != 2 {
		t.Errorf("Personenwechsel: %d", w.Code)
	}

	// ohne Karte erlaubt: es gilt das Recht des Terminal-Benutzers
	e.exec(`DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, v.term)
	e.must(v.h.saveTerminalVorgaengeModus(e.ctx, v.term, vorgModusOhneKarte, v.term))
	captureText(t, "Terminal ohne Recht", get("").Body.String(), []string{"Kein Gerät mit Messwerten"}, []string{carName})
	if w := post("geraet", car, "once", newBookOnce(), "field", km, "value", "110"); w.Code != http.StatusNotFound || n(car, km) != 2 {
		t.Errorf("ohne Recht gespeichert: %d", w.Code)
	}
	e.grant(v.term, "infrastructure.readings", v.dept, true)
	e.warm()
	// Eintragen ohne Ansehen reicht nicht – wie mit Karte
	captureText(t, "Terminal ohne Leserecht", get("").Body.String(), []string{"Kein Gerät mit Messwerten"}, []string{carName})
	if w := post("geraet", car, "once", newBookOnce(), "field", km, "value", "110"); w.Code != http.StatusNotFound || n(car, km) != 2 {
		t.Errorf("ohne Leserecht gespeichert: %d", w.Code)
	}
	e.grant(v.term, "infrastructure.view", v.dept, true)
	e.warm()
	captureText(t, "ohne Karte", get("").Body.String(), []string{carName, parkedName}, []string{foreignName, otherName})
	if w := post("geraet", car, "once", newBookOnce(), "field", km, "value", "110"); w.Code != http.StatusSeeOther {
		t.Fatalf("ohne Karte: %d %s", w.Code, w.Body)
	}
	if c := e.count(`SELECT COUNT(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND entered_by = $2::uuid`, car, v.term); c != 1 {
		t.Errorf("Terminal am Wert: %d", c)
	}

	// fremde Seite
	req := httptest.NewRequest("POST", terminalErfURL, strings.NewReader("geraet="+car))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(v.devCookie)
	rec := httptest.NewRecorder()
	v.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("fremde Seite: %d", rec.Code)
	}
}

// vgCard: Kartenperson der Vorgangs-Tests (das Feld verdeckt die Methode card von pdhEnv).
func (v *vgEnv) vgCard() string { return v.card }
