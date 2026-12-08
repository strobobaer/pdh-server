//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/pkg/database"
)

// W3: Abschluss. Scheitert das Verbuchen der Reservierungen in der Datenbank (hier eine Verklemmung, 40P01),
// steht auf keinem Weg deren Wortlaut – bei allen vier Arten der allgemeine Satz. Lehnt ein Auslöser ab
// (P0001), bleibt sein Text stehen.
func TestCompletionNoDBText(t *testing.T) {
	e := newMatEnv(t)
	node := e.node("CD-Ort ", "lagerort", "", "")
	p := e.part("CD-Teil ", "")
	e.stock(p, node, 100)
	who := e.person("cdper", permWorkBoardMove, "faults.edit", "faults.resolve", "tickets.edit", "tickets.resolve", "tasks.edit", "maintenance.edit", "maintenance.complete")
	e.warm()
	const refusal = "Am Lagerort läuft gerade eine Inventur."
	slot := 0 // Stunde gestern je Durchlauf
	for code, want := range map[string]string{"40P01": database.GeneralText, "P0001": refusal} {
		// verdeckte Bewegungen: schon das erste Ändern beim Verbrauchen scheitert
		h := e.brokenHandler("cd"+strings.ToLower(code), `
			CREATE TABLE %s.stock_movements (LIKE public.stock_movements);
			CREATE FUNCTION %s.fail() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN RAISE EXCEPTION '`+refusal+`' USING ERRCODE = '`+code+`'; END $f$;
			CREATE TRIGGER fail BEFORE UPDATE ON %s.stock_movements FOR EACH STATEMENT EXECUTE FUNCTION %s.fail()`)
		api := matServer(t, h, matSecret, h.MaterialAllowed)
		rt := chi.NewRouter()
		rt.Use(h.authMiddleware)
		rt.Post("/complete/{type}/{id}", h.CompletionWeb)
		rt.Post("/work/{kind}/{id}/move", h.WorkMoveWeb)
		rt.Post("/work/{kind}/move", h.WorkMoveBulkWeb)
		rt.Post("/faults/{id}/resolve", h.FaultResolve)
		rt.Post("/tickets/{id}/resolve-web", h.TicketResolve)
		for _, k := range matKinds {
			// Zeit 1: Der Abschluss scheitert erst nach dem Speichern der Zeit (die bleibt, „Gespeichert, aber noch
			// nicht abgeschlossen“). Jeder Durchlauf bucht deshalb in seiner eigenen Stunde gestern – vorher alle
			// „jetzt“, und ab dem zweiten lehnte die Zeiterfassung die Überschneidung zu Recht ab.
			slot++
			done := map[string]any{"minutes": 5, "comment": "fertig gemacht", "root_cause": "x", "finish": true, "start": yesterdayAt(slot, 0).Format("2006-01-02T15:04")}
			id := e.record(k, "", who)
			e.rawReservation(k, id, p, node)
			type way struct {
				name string
				srv  http.Handler
				path string
				body any
				form bool
			}
			ways := []way{{"Assistent", rt, "/complete/" + k.typ + "/" + id, done, false},
				{"Board", rt, "/work/" + k.typ + "/" + id + "/move", map[string]any{"status": workMoveDone}, false},
				{"Board mehrere", rt, "/work/" + k.typ + "/move", map[string]any{"status": workMoveDone, "ids": []string{id}}, false}}
			switch k.typ {
			case "maintenance":
				ways = append(ways, way{"Schnittstelle", api, k.api + id + "/complete", map[string]any{"notes": "x", "duration_min": 5}, false})
			case "fault":
				ways = append(ways, way{"Seite", rt, "/faults/" + id + "/resolve", nil, true})
			case "ticket":
				ways = append(ways, way{"Seite", rt, "/tickets/" + id + "/resolve-web", nil, true})
			}
			if k.typ != "maintenance" {
				ways = append(ways, way{"Schnittstelle", api, k.api + id + "/resolve", map[string]any{"resolution": "x", "root_cause": "x"}, false})
			}
			for _, w := range ways {
				var got string
				if w.form {
					got = matForm(w.srv, w.path, url.Values{"resolution": {"x"}, "root_cause": {"x"}}, e.cookie(who))
				} else {
					got = matSend(w.srv, "", "POST", w.path, w.body, e.cookie(who)).Body.String()
				}
				if !strings.Contains(got, want) || strings.Contains(got, "SQLSTATE") || strings.Contains(got, "ERROR") || (code == "40P01" && strings.Contains(got, refusal)) {
					t.Errorf("%s, %s, %s: %s – erwartet %q", k.typ, w.name, code, strings.TrimSpace(got), want)
				}
			}
			if n := e.pendingCount(k, id); n != 1 {
				t.Errorf("%s, %s: %d Reservierungen, erwartet 1 (nichts verbucht)", k.typ, code, n)
			}
		}
	}
}

// matForm: Formular absenden; der Text der Antwort.
func matForm(srv http.Handler, path string, f url.Values, c *http.Cookie) string {
	r := mwReq(path, f)
	r.AddCookie(c)
	return doReq(srv, r).Body.String()
}
