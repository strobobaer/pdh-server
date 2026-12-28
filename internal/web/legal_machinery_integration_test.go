//go:build integration

package web

import (
	"archive/zip"
	"bytes"
	"context"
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

// plainLaw: übernommenes Gesetz ohne Standangabe; seen ist der Inhalt beim Abruf für den Katalog,
// *body die Antwort der Quelle.
func (e *legalEnv) plainLaw(editor, name, seen string) (legalShipped, *[]byte) {
	e.t.Helper()
	slug := "0" + name + "_" + e.sfx
	a := e.shipped(name, "LU "+name, "Ausfertigung 02.12.2025")
	a.URL, a.Auto = "https://www.gesetze-im-internet.de/"+slug+"/", true
	state, err := legalStateFromZip(giiPlainZip(e.t, "20260506", seen))
	e.must(err)
	a.Seen = state
	e.syncShipped(a)
	e.must(e.h.legalDecide(e.ctx, e.open(a.Title), true, editor))
	body := new([]byte)
	other := e.h.legalTransport
	e.h.legalTransport = legalRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/"+slug+"/xml.zip" {
			return legalReply(200, *body), nil
		}
		return other.RoundTrip(r)
	})
	return a, body
}

// Ein Gesetz ohne Standangabe meldet nach dem Übernehmen keine Änderung, eine wirkliche schon.
func TestLegalNoStateNoFalseChange(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lmno", "legal.edit")
	a, body := e.plainLaw(editor, "ohne", "Inhalt")
	now := time.Now()
	check := func(b []byte) string {
		t.Helper()
		*body = b
		e.must(e.h.runLegalChecks(e.ctx, now))
		now = now.AddDate(0, 2, 0)
		return e.open(a.Title)
	}
	if check(giiPlainZip(t, "20261228", "Inhalt")) != "" {
		t.Fatal("erste Prüfung meldet eine Änderung, obwohl nur die Standangabe fehlt")
	}
	if got := e.str(`SELECT edition || '|' || (checked_at IS NOT NULL)::text || '|' || seen_state FROM legal_sources WHERE key = $1`, a.Key); got != a.Edition+"|true|"+a.Seen {
		t.Errorf("nach der ersten Prüfung: %s", got)
	}
	if check(giiPlainZip(t, "20270228", "Inhalt")) != "" {
		t.Error("neues Erstellungsdatum als Änderung gemeldet")
	}
	prop := check(giiPlainZip(t, "20270428", "Geänderter Inhalt"))
	if prop == "" {
		t.Fatal("wirkliche Änderung nicht erkannt")
	}
	e.must(e.h.legalDecide(e.ctx, prop, true, editor))
	if check(giiPlainZip(t, "20270628", "Geänderter Inhalt")) != "" {
		t.Error("übernommene Änderung erneut gemeldet")
	}
	if check(giiZip(t, "20270828", "Stand", "Geändert durch Art. 1 G v. 1.8.2027")) == "" {
		t.Error("erste Standangabe nicht gemeldet")
	}
}

// Änderte sich das Gesetz schon zwischen dem Abruf für den Katalog und dem ersten Abruf im
// Betrieb, wird das gemeldet und nicht still als Ausgangsstand genommen.
func TestLegalNoStateChangedBeforeFirstCheck(t *testing.T) {
	e := newLegalEnv(t)
	editor := e.person("lmvo", "legal.edit")
	a, body := e.plainLaw(editor, "vorher", "Inhalt")
	*body = giiPlainZip(t, "20270110", "Schon geändert")
	now := time.Now()
	e.must(e.h.runLegalChecks(e.ctx, now))
	prop := e.open(a.Title)
	if prop == "" {
		t.Fatal("Änderung vor dem ersten Abruf still übernommen")
	}
	// Der Fund wird übernommen, während eine Berichtigung aus einem PDH-Update offen ist: Deren
	// älterer Inhaltsstand darf den bestätigten nicht zurückdrehen.
	b := a
	b.Rev, b.Citation = 2, "Berichtigte Fundstelle"
	e.syncShipped(b)
	e.must(e.h.legalDecide(e.ctx, e.str(`SELECT id::text FROM legal_proposals WHERE title = $1 AND origin = 'check' AND status = 'open'`, a.Title), true, editor))
	fix := e.open(a.Title)
	if fix == "" {
		t.Fatal("Berichtigung nicht mehr angeboten")
	}
	e.must(e.h.legalDecide(e.ctx, fix, true, editor))
	e.must(e.h.runLegalChecks(e.ctx, now.AddDate(0, 2, 0)))
	if e.open(a.Title) != "" {
		t.Error("bestätigter Stand nach der Berichtigung erneut gemeldet")
	}
	if got := e.str(`SELECT citation FROM legal_sources WHERE key = $1`, a.Key); got != b.Citation {
		t.Errorf("Berichtigung nicht übernommen: %s", got)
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
	e.exec(`INSERT INTO infra_obligations (infrastructure_id, kind, title, basis) VALUES ($1::uuid, 'inspection', $2, 'Maschinenrichtlinie 2006/42/EG')`,
		e.str(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "LU Anlage "+e.sfx), "LU Prüfung "+e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infra_obligations WHERE title = $1`, "LU Prüfung "+e.sfx)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE name = $1`, "LU Anlage "+e.sfx)
	})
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
