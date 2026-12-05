//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// K9: Kommt die Antwort auf ein Reservieren zu spät, schickt die Auswahl beim nächsten Klick dieselbe
// Einmal-Kennung (X-PDH-Once) – gebucht wird nur einmal, die zweite Antwort nennt dieselbe Reservierung.
func TestReserveOnce(t *testing.T) {
	e := newMatEnv(t)
	tech, other := e.person("ro1"), e.person("ro2")
	node := e.node("RO-Ort ", "lagerort", "", "")
	p := e.part("RO-Teil ", "")
	e.stock(p, node, 100)
	e.warm()
	free := func() (n float64) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT qty::float8 FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, p, node).Scan(&n))
		return n
	}
	send := func(uid string, k matKind, id, once string, qty float64) *httptest.ResponseRecorder {
		b, _ := json.Marshal(matBody(p, node, qty))
		r := httptest.NewRequest("POST", k.api+id+"/pending-parts", strings.NewReader(string(b)))
		r.Header.Set("Content-Type", "application/json")
		if once != "" {
			r.Header.Set("X-PDH-Once", once)
		}
		r.AddCookie(e.cookie(uid))
		w := httptest.NewRecorder()
		e.srv.ServeHTTP(w, r)
		return w
	}
	for _, k := range matKinds {
		id, start := e.record(k, "", tech), free()
		once := "kennung-" + e.sfx + k.typ
		first := pendingID(t, send(tech, k, id, once, 2))
		if again := pendingID(t, send(tech, k, id, once, 2)); again != first {
			t.Errorf("%s: Wiederholung meldet %s, erwartet %s", k.typ, again, first)
		}
		if n := e.pendingCount(k, id); n != 1 || free() != start-2 {
			t.Errorf("%s: %d Reservierungen, frei %v, erwartet 1 und %v", k.typ, n, free(), start-2)
		}
		// dieselbe Kennung mit anderer Menge, von einer anderen Person oder keine: eigene Buchungen
		pendingID(t, send(tech, k, id, once, 1))
		e.exec(`UPDATE `+k.table+` SET created_by = $2::uuid WHERE id = $1::uuid`, id, other)
		pendingID(t, send(other, k, id, once, 2))
		pendingID(t, send(tech, k, id, "", 2))
		pendingID(t, send(tech, k, id, "", 2))
		if n := e.pendingCount(k, id); n != 5 {
			t.Errorf("%s: %d Reservierungen, erwartet 5", k.typ, n)
		}
		// inzwischen entfernt: dieselbe Kennung bucht neu, auch bei gleichzeitigen Anfragen genau einmal
		e.want(k.typ+" entfernen", e.as(tech, "DELETE", k.api+id+"/pending-parts/"+first, nil), 200, "")
		before := free()
		var both sync.WaitGroup
		again := make([]string, 3)
		for i := range again {
			both.Add(1)
			go func() {
				defer both.Done()
				if w := send(tech, k, id, once, 2); w.Code == http.StatusCreated {
					again[i] = pendingID(t, w)
				}
			}()
		}
		both.Wait()
		if again[0] == "" || again[0] == first || again[1] != again[0] || again[2] != again[0] || e.pendingCount(k, id) != 5 || free() != before-2 {
			t.Errorf("%s, entfernt und wiederholt: %v (vorher %s), %d Reservierungen, frei %v statt %v", k.typ, again, first, e.pendingCount(k, id), free(), before-2)
		}
		if x := pendingID(t, send(tech, k, id, once, 2)); x != again[0] || e.pendingCount(k, id) != 5 {
			t.Errorf("%s, danach wiederholt: %s, erwartet %s", k.typ, x, again[0])
		}
		// gescheitert: die Kennung ist wieder frei
		if w := send(tech, k, id, once+"b", 5000); w.Code != http.StatusBadRequest {
			t.Errorf("%s: zu viel: HTTP %d %s", k.typ, w.Code, w.Body.String())
		}
		// beide gleichzeitig: die zweite wartet auf die erste
		var wg sync.WaitGroup
		ids := make([]string, 4)
		for i := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w := send(tech, k, id, once+"c", 3)
				if w.Code == http.StatusCreated {
					ids[i] = pendingID(t, w)
				}
			}()
		}
		wg.Wait()
		for _, x := range ids {
			if x == "" || x != ids[0] {
				t.Errorf("%s, gleichzeitig: %v", k.typ, ids)
				break
			}
		}
		if n := e.pendingCount(k, id); n != 6 {
			t.Errorf("%s: %d Reservierungen, erwartet 6", k.typ, n)
		}
	}
}
