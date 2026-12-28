//go:build integration

package web

import (
	"archive/zip"
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"
)

// giiPlainZip: Gesetz ohne Standangabe (wie das MaschinenDG), der Inhalt ist frei wählbar.
func giiPlainZip(t *testing.T, build, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("BJNR0.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8" ?><dokumente builddate="` + build + `"><norm builddate="` + build +
		`"><metadaten><jurabk>Muster</jurabk></metadaten><textdaten><text>` + text + `</text></textdaten></norm></dokumente>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Ein Gesetz ohne Standangabe meldet nach dem Übernehmen keine Änderung, eine wirkliche danach schon.
func TestLegalNoStateNoFalseChange(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lmno", "legal.edit")
	slug := "0ohne_" + e.sfx
	a := e.shipped("ohne", "LU Ohne Stand", "Ausfertigung 02.12.2025")
	a.URL, a.Auto, a.NoState = "https://www.gesetze-im-internet.de/"+slug+"/", true, true
	e.syncShipped(a)
	e.must(e.h.legalDecide(e.ctx, e.open(a.Title), true, editor))

	body := giiPlainZip(t, "20261228", "Inhalt")
	other := e.h.legalTransport
	e.h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/"+slug+"/xml.zip" {
			return legalReply(200, body), nil
		}
		return other.RoundTrip(r)
	})
	now := time.Now()
	check := func() {
		t.Helper()
		e.must(e.h.runLegalChecks(e.ctx, now))
		now = now.AddDate(0, 2, 0)
	}
	check()
	if e.open(a.Title) != "" {
		t.Fatal("erste Prüfung meldet eine Änderung, obwohl nur die Standangabe fehlt")
	}
	if got := e.str(`SELECT edition || '|' || (checked_at IS NOT NULL)::text || '|' || seen_state FROM legal_sources WHERE key = $1`, a.Key); !strings.HasPrefix(got, a.Edition+"|true|ohne Standangabe (Inhalt ") {
		t.Errorf("nach der ersten Prüfung: %s", got)
	}
	body = giiPlainZip(t, "20270228", "Inhalt") // nur neu erzeugt
	check()
	if e.open(a.Title) != "" {
		t.Error("neues Erstellungsdatum als Änderung gemeldet")
	}
	body = giiPlainZip(t, "20270428", "Geänderter Inhalt")
	check()
	prop := e.open(a.Title)
	if prop == "" {
		t.Fatal("wirkliche Änderung nicht erkannt")
	}
	e.must(e.h.legalDecide(e.ctx, prop, true, editor))
	check()
	if e.open(a.Title) != "" {
		t.Error("übernommene Änderung erneut gemeldet")
	}
	body = giiZip(t, "20270828", "Stand", "Geändert durch Art. 1 G v. 1.8.2027")
	check()
	if e.open(a.Title) == "" {
		t.Error("erste Standangabe nicht gemeldet")
	}
}

// Die Vorschriften zu Maschinen ändern weder eigene Einträge noch Prüfpflichten.
func TestLegalMachineryKeepsOwn(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lmow", "legal.edit")
	own := e.str(`INSERT INTO legal_sources (title, citation, url, edition, mark, kind, hand_edited)
		VALUES ($1, 'Eigener Text', 'https://example.org/mrl', 'Eigener Stand', 'U', 'gesetz', true) RETURNING id::text`,
		"Maschinenrichtlinie 2006/42/EG eigen "+e.sfx)
	row := func() string {
		return e.str(`SELECT s::text FROM legal_sources s WHERE id = $1::uuid`, own)
	}
	duties := func() string {
		return e.str(`SELECT COALESCE(md5(string_agg(o::text, '|' ORDER BY o.id)), '') FROM infra_obligations o`)
	}
	before, dutiesBefore := row(), duties()

	var list []legalShipped
	for _, x := range legalCatalog {
		if strings.HasPrefix(x.Key, "bm-masch-") {
			x.Key, x.Title = x.Key+"-"+e.sfx, x.Title+" "+e.sfx
			list = append(list, x)
		}
	}
	if len(list) != 3 {
		t.Fatalf("%d Einträge", len(list))
	}
	e.syncShipped(list...)
	for i, x := range list {
		prop := e.open(x.Title)
		if prop == "" {
			t.Fatalf("%s: kein Vorschlag", x.Key)
		}
		e.must(e.h.legalDecide(e.ctx, prop, i != 2, editor)) // den letzten verwerfen
	}
	e.syncShipped(list...)
	if n := e.n(`SELECT count(*) FROM legal_proposals WHERE title LIKE '%' || $1 AND status = 'open'`, e.sfx); n != 0 {
		t.Errorf("%d Vorschläge erneut angeboten", n)
	}
	if n := e.n(`SELECT count(*) FROM legal_sources WHERE key LIKE 'bm-masch-%' || $1 AND replaced_by IS NULL`, e.sfx); n != 2 {
		t.Errorf("%d gültige Einträge statt 2", n)
	}
	if got := row(); got != before {
		t.Errorf("eigener Eintrag geändert:\n%s\n%s", before, got)
	}
	if duties() != dutiesBefore {
		t.Error("Prüfpflichten geändert")
	}
}
