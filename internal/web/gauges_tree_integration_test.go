//go:build integration

// Messmittel im neuen Rahmen (0.82.154): Baum mit Sicht je Abteilung, ?ort=, Kurzansicht mit
// Menüband, klassischer Rahmen unverändert. Reiter-Bedingungen in Go wie in SQL.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Gauge ./internal/web/
package web

import (
	"net/url"
	"strings"
	"testing"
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
