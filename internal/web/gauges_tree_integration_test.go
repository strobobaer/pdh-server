//go:build integration

// Messmittel im neuen Rahmen (0.82.154): Baum mit Sicht je Abteilung, ?ort=, Kurzansicht mit
// Menüband, klassischer Rahmen unverändert. Reiter-Bedingungen in Go wie in SQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestGaugeTreeSightAndFrames(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	own := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Eigen' || $1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, e.dA)
	foreign := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Fremd' || $1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, e.dB)
	e.gauge("Eins", e.dA, own)
	g2 := e.gauge("Zwei", e.dA, foreign)
	uid := e.person("gview", permGaugesView+"@"+e.dA)

	page := func(path string) string {
		w := e.serve("/gauges", e.h.GaugesPage, e.req("GET", path, uid, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	classic := page("/gauges")
	if strings.Contains(classic, "wt-tree") || !strings.Contains(classic, "lb-open") {
		t.Fatal("klassischer Rahmen: kein Baum, Zeilen wie bisher")
	}

	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	body := page("/gauges?q=" + url.QueryEscape(e.sfx))
	for _, want := range []string{"wt-tree", "Eigen" + e.sfx, "Ort ohne Zugang", `data-wa-row="` + g2 + `"`, `aria-label="Messmittel"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	tree := body[strings.Index(body, `class="wt-tree"`):]
	tree = tree[:strings.Index(tree, "</aside>")]
	if strings.Contains(tree, "Fremd"+e.sfx) {
		t.Error("fremde Anlage im Baum genannt")
	}
	if strings.Contains(body[strings.Index(body, "<table"):], "Fremd"+e.sfx) {
		t.Error("fremde Anlage in der Liste genannt")
	}
	only := page("/gauges?ort=" + own)
	if !strings.Contains(only, "Eins"+e.sfx) || strings.Contains(only, `data-wa-row="`+g2+`"`) {
		t.Error("Knotenfilter zeigt nicht genau die Anlage")
	}

	w := e.serve("/gauges/{id}/brief", e.h.GaugeBrief, e.req("GET", "/gauges/"+g2+"/brief", uid, nil))
	br := w.Body.String()
	if w.Code != 200 || !strings.Contains(br, "wa-brief-ribbon") || strings.Contains(br, "Fremd"+e.sfx) {
		t.Errorf("Kurzansicht: %d %s", w.Code, br)
	}
	w = e.serve("/gauges/{id}", e.h.GaugePage, e.req("GET", "/gauges/"+g2, uid, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "wt-tree") {
		t.Errorf("Detail ohne Baum: %d", w.Code)
	}
}

func TestGaugeTabMatchLikeSQL(t *testing.T) {
	e := newGaugeEnv(t)
	today := gaugeToday()
	for i, c := range []struct {
		status string
		days   int
	}{{"available", -1}, {"available", 5}, {"available", 100}, {"issued", -3}, {"issued", 2}, {"external", 1}, {"retired", -1}} {
		id := e.gauge("Reiter"+string(rune('a'+i)), "", "")
		e.exec(`UPDATE gauges SET status = $2, next_due = $3, lead_days = 30 WHERE id = $1::uuid`, id, c.status, today.AddDate(0, 0, c.days))
	}
	f := gaugeFilterFrom(url.Values{"q": {e.sfx}}, nil)
	f.sight.All = true
	rows, err := e.h.gaugeTreeRows(e.ctx, f)
	e.must(err)
	for _, tab := range e.h.gaugeTabs(e.ctx, f, url.Values{}) {
		n := 0
		for _, g := range rows {
			if gaugeTabMatch(g, tab.Key, today) {
				n++
			}
		}
		if n != tab.Count {
			t.Errorf("Reiter %q: Baum %d, Liste %d", tab.Key, n, tab.Count)
		}
	}
}

// Sichtbare Anlage unter einer fremden: nirgends der Name des Vorfahren; ganz fremde Anlage auch
// auf der Detailseite ohne Namen; ?anlage= bleibt sichtbarer Filter.
func TestGaugeNewFrameHidesForeignAncestors(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	top := e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ('Geheim' || $1::text, 'plant', $2::uuid) RETURNING id::text`, e.sfx, e.dB)
	sub := e.id(`INSERT INTO infrastructure (name, type, department_id, parent_id) VALUES ('Unten' || $1::text, 'plant', $2::uuid, $3::uuid) RETURNING id::text`, e.sfx, e.dA, top)
	loose := e.gauge("Lose", e.dA, sub)
	fixed := e.gauge("Fest", e.dA, sub)
	hidden := e.gauge("Weg", e.dA, top)
	e.exec(`UPDATE gauges SET fixed_in_place = true WHERE id = $1::uuid`, fixed)
	uid := e.person("ganc", permGaugesView+"@"+e.dA, permGaugesEdit+"@"+e.dA)
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)

	get := func(pattern string, fn http.HandlerFunc, path string) string {
		w := e.serve(pattern, fn, e.req("GET", path, uid, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	// nur der Seiteninhalt (die Assistenten dahinter liefern den ganzen Anlagenbaum)
	content := func(body, end string) string {
		i := strings.Index(body, `class="lb-page"`)
		if i < 0 {
			t.Fatal("kein Seiteninhalt")
		}
		body = body[i:]
		if j := strings.Index(body, end); j >= 0 {
			return body[:j]
		}
		t.Fatalf("Ende %q fehlt", end)
		return ""
	}
	check := func(what, s string) {
		if strings.Contains(s, "Geheim"+e.sfx) {
			t.Errorf("%s nennt die fremde Anlage", what)
		}
	}
	list := content(get("/gauges", e.h.GaugesPage, "/gauges?q="+url.QueryEscape(e.sfx)), "</table>")
	check("Liste", list)
	if !strings.Contains(list, "Unten"+e.sfx) {
		t.Error("sichtbare Anlage fehlt in der Liste")
	}
	check("Export", get("/gauges", e.h.GaugesPage, "/gauges?export=csv&q="+url.QueryEscape(e.sfx)))
	for _, id := range []string{loose, fixed, hidden} {
		br := get("/gauges/{id}/brief", e.h.GaugeBrief, "/gauges/"+id+"/brief")
		check("Kurzansicht", br)
		for _, tab := range []string{"", "?tab=master"} {
			body := get("/gauges/{id}", e.h.GaugePage, "/gauges/"+id+tab)
			main := content(body, "</main>")
			check("Detail"+tab, main)
			if strings.Contains(main, "list-tabs") || strings.Contains(main, "<h1") || !strings.Contains(main, "wt-dtitle") {
				t.Errorf("Detail%s: doppelte Überschrift oder Reiterleiste", tab)
			}
		}
	}

	w := e.serve("/gauges", e.h.GaugesPage, e.req("GET", "/gauges?anlage="+sub, uid, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `name="anlage" value="`+sub+`"`) {
		t.Errorf("?anlage= nicht als Filter sichtbar: %d", w.Code)
	}
}
