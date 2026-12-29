//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Funde der Browserprüfung von 0.82.492 im Werkzeugarchiv.
func TestToolingReview492(t *testing.T) {
	e := newTLEnv(t)
	u := e.hours(100)
	pA := e.site("TL-A", e.dA)
	s, dead := e.place(pA, "Band "), e.place(pA, "Alt ")
	shelf := e.shelf("TL Regal ", e.dA)
	fresh := e.tool("Neu ", e.dA, shelf)
	uid := e.newFrameUser("tlrev", "tooling.view@"+e.dA, "tooling.change@"+e.dA, "tooling.edit@"+e.dA, "infrastructure.view@"+e.dA, "inventory.view@"+e.dA)

	// neu und nie eingebaut: 0 statt „unbekannt“; wartend bleibt offen
	wantBody(t, "neues Werkzeug", e.get(uid, "/werkzeuge/"+fresh), []string{"0 von 100 h", "Gesamtleistung", "<dd>0 h</dd>"}, []string{"Stand unbekannt"})
	// Altbestand ohne erfasste Laufleistung und Ausgemustertes sind nicht „0“
	oldShelf := e.shelf("TL Altregal ", e.dA)
	for what, set := range map[string]string{"schon geschärft": `start_sharpenings = 3`, "war an einer Anlage": `last_infrastructure_id = '` + pA + `'`,
		"lange vorher gekauft": `purchased_on = current_date - 400`, "ausgemustert": `status = 'retired'`} {
		id := e.tool("Alt ", e.dA, oldShelf)
		e.exec(`UPDATE tooling_items SET `+set+` WHERE id = $1::uuid`, id)
		wantBody(t, what, e.get(uid, "/werkzeuge/"+id), nil, []string{"0 von 100 h", "<dd>0 h</dd>"})
	}
	e.exec(`UPDATE tooling_items SET status = 'waiting' WHERE id = $1::uuid`, fresh)
	wantBody(t, "wartendes Werkzeug", e.get(uid, "/werkzeuge/"+fresh), []string{"Stand unbekannt"}, nil)
	e.exec(`UPDATE tooling_items SET status = 'stock' WHERE id = $1::uuid`, fresh)

	// stillgelegte Einsatzstelle: kein „Wechseln“ in Liste und Stamm
	e.exec(`UPDATE tooling_places SET active = false WHERE id = $1::uuid`, dead)
	change := `href="/werkzeuge/wechsel?stelle=`
	wantBody(t, "Liste", e.get(uid, "/werkzeuge/stellen?zustand=alle"), []string{change + s}, []string{change + dead})
	wantBody(t, "Stamm", e.get(uid, "/werkzeuge/stellen/"+dead), []string{"Diese Einsatzstelle ist stillgelegt."}, []string{change + dead + `"><i`})
	wantBody(t, "Assistent", e.get(uid, "/werkzeuge/wechsel?stelle="+dead), []string{"An dieser Einsatzstelle darfst du nicht wechseln."}, nil)

	// Laufleistung in Stunden höher als die Zeit seit dem Einbau: gespeichert, mit Hinweis
	at := time.Now().Add(-10 * time.Hour).Format("2006-01-02T15:04")
	wantCode(t, "Einbau", e.change(uid, s, "", fresh, "rv"+e.sfx, url.Values{"at": {at}}), 303)
	use := e.openUse(s)
	msg := func(v string) string {
		w := e.note(uid, use, u, v)
		l, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != http.StatusSeeOther {
			t.Fatalf("Stand %s: %d %v", v, w.Code, err)
		}
		return l.Query().Get("msg")
	}
	if got := msg("95"); !strings.Contains(got, "95 h sind mehr") {
		t.Errorf("zu hoher Stand: %q", got)
	}

	// Widget: 95 von 100 h ist bald fällig → gelb, nicht rot; ab 100 rot
	stat := func() statData {
		d, err := loadStatTooling(e.h, e.req("GET", "/", uid, nil).Context(), uid, WidgetInstance{}, nil)
		e.must(err)
		return d.(statData)
	}
	if d := stat(); d.Alert || !d.Warn {
		t.Errorf("bald fällig: rot %v, gelb %v (%s)", d.Alert, d.Warn, d.Sub)
	}
	msg("120")
	if d := stat(); !d.Alert {
		t.Errorf("fällig muss rot sein: %+v", d)
	}
	if got := msg("5"); strings.Contains(got, "prüfen") {
		t.Errorf("möglicher Stand: %q", got)
	}

	// Lagerort: Stern überall, „+“ nur mit dem Recht, Lagerorte überall anzulegen
	plus := `data-add-url="/storage"`
	wantBody(t, "Anlegen ohne Recht", e.get(uid, "/werkzeuge/neu"), []string{"Lagerort *</span>"}, []string{plus})
	all := e.newFrameUser("tlrevall", "tooling.view", "tooling.edit", "inventory.view", "inventory.create")
	wantBody(t, "Anlegen", e.get(all, "/werkzeuge/neu"), []string{plus}, nil)
	name := "TL Neu " + e.sfx
	post := func(who string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.h.StorageCreateRoot(w, e.req("POST", "/storage", who, url.Values{"value": {name}}))
		return w
	}
	wantCode(t, "Lagerort ohne Recht", post(uid), 403)
	w := post(all)
	wantCode(t, "Lagerort", w, 200)
	id := e.str(`SELECT COALESCE((SELECT id::text FROM storage_nodes WHERE name = $1), '')`, name)
	wantBody(t, "Lagerort", w.Body.String(), []string{`"key":"` + id + `"`, name}, nil)

	// Reiter am Lagerort erklärt, dass eingebaute mitzählen
	if d := e.h.toolingTab(e.req("GET", "/storage/"+shelf, uid, nil), true, toolingByStorage, shelf); len(d.Rows) != 1 {
		t.Errorf("eingebautes Werkzeug fehlt am Stammplatz: %+v", d)
	}

	// Arten speichern: kein Sprungziel, die Seite bleibt an der Stelle
	w = e.do("POST", "/werkzeuge/arten/"+e.kind, all, url.Values{"name": {"TL Revart " + e.sfx}})
	if l := w.Header().Get("Location"); w.Code != 303 || strings.Contains(l, "#") {
		t.Errorf("Art speichern: %d %s", w.Code, l)
	}
}
