//go:build integration

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func rowRouter(e *wfEnv) http.Handler {
	r := chi.NewRouter()
	r.Get("/work/{kind}/{id}/feed", e.h.WorkFeed)
	r.Get("/work/{kind}/{id}/pane/{tab}", e.h.WorkRowPane)
	return r
}

func rowGet(h http.Handler, u *users.User, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, withUser(httptest.NewRequest("GET", path, nil), u))
	return rec
}

// tag: das öffnende Tag des Reiters key in der Reiterleiste.
func rowTabTag(t *testing.T, out, key string) string {
	t.Helper()
	i := strings.Index(out, `data-rt="`+key+`"`)
	if i < 0 {
		t.Fatalf("Reiter %s fehlt:\n%s", key, out)
	}
	s := strings.LastIndex(out[:i], "<")
	j := strings.Index(out[i:], ">")
	return out[s : i+j]
}

// Reiter der aufgeklappten Zeile: ohne Recht sichtbar und ausgegraut (ohne Quelle), mit Recht mit Quelle;
// die Fläche selbst liefert ohne Recht 403, in fremder Abteilung 404.
func TestRowTabsRights(t *testing.T) {
	e := newWFEnv(t)
	e.h.tmpl = loadTestTemplates(t)
	u := e.roleUser("rowtabs", e.deptA) // Sicht nur in Abteilung A (wie TestWorkFeedRoute)
	e.warm()
	inA := e.ticket("Reiter A", "open", e.other)
	inB := e.ticket("Reiter B", "open", e.other)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inA, e.infraA)
	e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, inB, e.infraB)
	r := rowRouter(e)

	rec := rowGet(r, u, "/work/ticket/"+inA+"/feed?layout=row")
	if rec.Code != http.StatusOK {
		t.Fatalf("Feed: %d %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if !strings.Contains(out, `data-wa-layout="row"`) || !strings.Contains(out, "wa-rowtabs") {
		t.Fatalf("kein Zeilen-Layout:\n%s", out)
	}
	parts := rowTabTag(t, out, "parts")
	if !strings.Contains(parts, `aria-disabled="true"`) || strings.Contains(parts, "data-src") {
		t.Errorf("Ersatzteile ohne Recht nicht ausgegraut: %s", parts)
	}
	if rowTabTag(t, out, "history") == "" {
		t.Error("Verlauf fehlt")
	}
	// ohne ?layout=row bleibt es bei den drei Spalten
	if plain := rowGet(r, u, "/work/ticket/"+inA+"/feed").Body.String(); strings.Contains(plain, "wa-rowtabs") {
		t.Error("Reiterleiste ohne Layout")
	}
	if c := rowGet(r, u, "/work/ticket/"+inA+"/pane/parts").Code; c != http.StatusForbidden {
		t.Errorf("Fläche Ersatzteile ohne Recht: %d", c)
	}
	if c := rowGet(r, u, "/work/ticket/"+inB+"/pane/parts").Code; c != http.StatusNotFound {
		t.Errorf("fremde Abteilung: %d", c)
	}
	if c := rowGet(r, u, "/work/ticket/"+inA+"/pane/nix").Code; c != http.StatusNotFound {
		t.Errorf("unbekannte Fläche: %d", c)
	}

	e.grant(u.ID, "inventory.view", e.deptA, true)
	e.warm()
	out = rowGet(r, u, "/work/ticket/"+inA+"/feed?layout=row").Body.String()
	parts = rowTabTag(t, out, "parts")
	if strings.Contains(parts, `aria-disabled="true"`) || !strings.Contains(parts, `data-src="/work/ticket/`+inA+`/pane/parts"`) {
		t.Errorf("Ersatzteile mit Recht: %s", parts)
	}
	if c := rowGet(r, u, "/work/ticket/"+inA+"/pane/parts").Code; c != http.StatusOK {
		t.Errorf("Fläche Ersatzteile mit Recht: %d", c)
	}
	// Dokumente brauchen ein eigenes Recht: Reiter grau und Fläche gesperrt, beides aus derselben Regel
	docs := rowTabTag(t, out, "docs")
	c := rowGet(r, u, "/work/ticket/"+inA+"/pane/docs").Code
	if off := strings.Contains(docs, `aria-disabled="true"`); off != (c == http.StatusForbidden) || (!off && c != http.StatusOK) {
		t.Errorf("Dokumente: Reiter %s, Fläche %d", docs, c)
	}
}

// Fertigstellen und Zuweisen in der Zeile: Recht gilt je Vorgang (Abteilung), frei zuweisbare Vorgänge sind für alle
// „beteiligt“, erledigte Zeilen haben keine Knöpfe.
func TestRowActsRights(t *testing.T) {
	e := newWFEnv(t)
	u := e.roleUser("rowacts", "")
	e.grant(u.ID, "tickets.view", "", true)
	e.grant(u.ID, "tickets.edit", e.deptA, true) // Bearbeiten nur in Abteilung A
	e.warm()
	freeA := e.ticket("Frei A", "open", "")
	freeB := e.ticket("Frei B", "open", "")
	takenA := e.ticket("Vergeben A", "open", e.other)
	takenB := e.ticket("Vergeben B", "open", e.other)
	for id, infra := range map[string]string{freeA: e.infraA, freeB: e.infraB, takenA: e.infraA, takenB: e.infraB} {
		e.exec(`UPDATE tickets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, id, infra)
	}
	req := withUser(httptest.NewRequest("GET", "/tickets?tab=items", nil), u)
	a := e.h.buildWorkAreaFrame(req, workKinds["ticket"], "", true)
	got := map[string]workCard{}
	for _, c := range a.Items {
		got[c.ID] = c
	}
	want := []struct {
		name, id     string
		done, assign int
	}{
		{"frei in A", freeA, rowBtnOn, rowBtnOn},
		{"frei in B", freeB, rowBtnOn, rowBtnOff}, // beteiligt (niemand zuständig), aber Zuweisen braucht das Recht
		{"vergeben in A", takenA, rowBtnOn, rowBtnNone},
		{"vergeben in B", takenB, rowBtnOff, rowBtnNone},
	}
	for _, w := range want {
		c, ok := got[w.id]
		if !ok {
			t.Errorf("%s: Zeile fehlt", w.name)
			continue
		}
		if c.RowDone != w.done || c.RowAssign != w.assign {
			t.Errorf("%s: Fertigstellen %d (will %d), Zuweisen %d (will %d)", w.name, c.RowDone, w.done, c.RowAssign, w.assign)
		}
	}
	// klassischer Rahmen: keine Zeilenknöpfe
	cl := e.h.buildWorkAreaFrame(withUser(httptest.NewRequest("GET", "/tickets?tab=items", nil), u), workKinds["ticket"], "", false)
	for _, c := range cl.Items {
		if c.RowDone != rowBtnNone || c.RowAssign != rowBtnNone {
			t.Errorf("klassisch: Zeile %s hat Knöpfe", c.ID)
		}
	}
	// erledigt: nichts
	items := []workCard{{ID: freeA, Done: true, Unassigned: true}}
	e.h.workRowActs(req, workKinds["ticket"], items)
	if items[0].RowDone != rowBtnNone || items[0].RowAssign != rowBtnNone {
		t.Errorf("erledigte Zeile: %+v", items[0])
	}
}
