//go:build integration

// Lager-Schnittstelle (0.82.104): ehrliche Antworten beim Speichern eines Teils; Reservierungen an einer
// Anlage nur mit dem Recht zum Buchen in deren Abteilung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TestStockAPISave|TestPlantReservation" ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestStockAPISaveAnswers(t *testing.T) {
	a := newSTAPI(t)
	uid := a.person("apsv", "inventory.edit", "inventory.create", "inventory.view")
	taken, p, gone := a.part("AP-Belegt ", ""), a.part("AP-Teil ", ""), a.part("AP-Weg ", "")
	a.exec(`UPDATE spare_parts SET active = false WHERE id = $1::uuid`, gone)
	a.warm()
	errOf := func(method, path, body string, code int) string {
		t.Helper()
		w := a.apiDo(uid, method, path, body)
		var res struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		if w.Code != code || res.Success || res.Error == "" {
			t.Errorf("%s %s %s: HTTP %d %.300s, erwartet %d", method, path, body, w.Code, w.Body.String(), code)
		}
		for _, raw := range []string{"SQLSTATE", "violates", "ERROR", "syntax", "rows in result"} {
			if strings.Contains(res.Error, raw) {
				t.Errorf("%s %s: roher Datenbanktext %q", method, path, res.Error)
			}
		}
		return res.Error
	}
	same := errOf("GET", "/inventory/"+unknownUUID, "", http.StatusNotFound)
	for _, id := range []string{unknownUUID, gone, "kein-teil"} {
		for _, more := range []string{``, `,"infrastructure_id":""`, `,"infrastructure_id":"` + unknownUUID + `"`} {
			if got := errOf("POST", "/inventory/"+id, `{"part_number":"AP-X`+a.sfx+`","name":"X"`+more+`}`, http.StatusNotFound); got != same {
				t.Errorf("Teil %s: %q, erwartet %q", id, got, same)
			}
		}
	}
	for path, num := range map[string]string{"/inventory/": "AP-Neu" + a.sfx, "/inventory/" + p: "AP-Teil " + a.sfx} {
		body := func(num, more string) string { return `{"part_number":"` + num + `","name":"AP"` + more + `}` }
		if got := errOf("POST", path, body(num, `,"infrastructure_id":"`+unknownUUID+`"`), http.StatusBadRequest); got != "Diese Anlage gibt es nicht." {
			t.Errorf("%s, unbekannte Anlage: %q", path, got)
		}
		if got := errOf("POST", path, body("AP-Belegt "+a.sfx, ""), http.StatusConflict); got != "Diese Teilenummer ist bereits vergeben" {
			t.Errorf("%s, doppelte Nummer: %q", path, got)
		}
		errOf("POST", path, body(num, `,"manufacturer_id":"`+unknownUUID+`"`), http.StatusBadRequest)
		errOf("POST", path, body(num, `,"manufacturer_id":"abc"`), http.StatusBadRequest)
		errOf("POST", path, body(strings.Repeat("9", 400), ""), http.StatusBadRequest)
	}
	if w := a.apiDo(uid, "POST", "/inventory/"+p, `{"part_number":"AP-Teil `+a.sfx+`","name":"AP neu"}`); w.Code != http.StatusOK {
		t.Errorf("speichern: HTTP %d %s", w.Code, w.Body.String())
	}
	var name, other string
	a.must(a.pool.QueryRow(a.ctx, `SELECT (SELECT name FROM spare_parts WHERE id = $1::uuid), (SELECT name FROM spare_parts WHERE id = $2::uuid)`, p, taken).Scan(&name, &other))
	if name != "AP neu" || other != "AP-Belegt " {
		t.Errorf("gespeichert: %q, %q", name, other)
	}
}

// Zurückbuchen und Verbrauchen einer Reservierung an einer Anlage: das Recht zählt in der Abteilung der
// Anlage (wie beim Buchen auf die Anlage), ohne Abteilung irgendwo. Die Tasten der Teileseite folgen dem.
func TestPlantReservationRights(t *testing.T) {
	e := newSREnv(t)
	plB, plFree := e.plant("PR-B ", e.dB), e.plant("PR-F ", "")
	node := e.node("PR-Ort ", "lagerort", "", "")
	part := e.part("PR-Teil ", "")
	e.stock(part, node, 10)
	onlyA, inB := e.person("pra", "inventory.book@"+e.dA, "inventory.view"), e.person("prb", "inventory.book@"+e.dB, "inventory.view")
	noBook := e.person("prn", "inventory.view")
	e.warm()
	rt := chi.NewRouter()
	rt.Post("/reservations/{kind}/{ref}/{id}/return", e.h.ReservationReturnWeb)
	rt.Post("/reservations/{kind}/{ref}/{id}/consume", e.h.ReservationConsumeWeb)
	for _, c := range []struct {
		name, uid, plant string
		ok               bool
	}{
		{"nur Abteilung A, Anlage in B", onlyA, plB, false},
		{"Abteilung B, Anlage in B", inB, plB, true},
		{"nur Abteilung A, Anlage ohne Abteilung", onlyA, plFree, true},
		{"ohne Buchungsrecht", noBook, plFree, false},
	} {
		for _, what := range []string{"return", "consume"} {
			e.reserve(c.plant, part, node)
			id := e.reserved[len(e.reserved)-1]
			buttons := false
			sight, err := e.h.movesRefSightFor(e.req("GET", "/", c.uid, nil))
			e.must(err)
			for _, rv := range e.h.partReservations(e.req("GET", "/", c.uid, nil), sight, part, nil) {
				buttons = buttons || rv.ID == id && rv.CanReturn
			}
			if buttons != c.ok {
				t.Errorf("%s: Tasten auf der Teileseite = %v, erwartet %v", c.name, buttons, c.ok)
			}
			w := doReq(rt, e.req("POST", "/reservations/infrastructure/"+c.plant+"/"+id+"/"+what, c.uid, nil))
			var left int
			e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure_pending_parts WHERE id = $1::uuid`, id).Scan(&left))
			if c.ok != (w.Code == http.StatusOK) || c.ok != (left == 0) || (!c.ok && w.Code != http.StatusForbidden) {
				t.Errorf("%s, %s: HTTP %d %s, noch reserviert: %d", c.name, what, w.Code, w.Body.String(), left)
			}
		}
	}
	// unbekannte Anlage und Unsinn: abgelehnt, ohne Datenbanktext
	for _, ref := range []string{unknownUUID, "kaputt"} {
		for _, what := range []string{"return", "consume"} {
			if w := doReq(rt, e.req("POST", "/reservations/infrastructure/"+ref+"/"+unknownUUID+"/"+what, inB, nil)); w.Code < 400 || w.Code >= 500 || strings.Contains(w.Body.String(), "SQLSTATE") {
				t.Errorf("%s %s: HTTP %d %s", ref, what, w.Code, w.Body.String())
			}
		}
	}
}

func doReq(rt http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, r)
	return w
}
