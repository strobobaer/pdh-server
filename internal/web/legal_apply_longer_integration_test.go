//go:build integration

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Eine Prüfpflicht mit längerem Abstand: Die Vorschau warnt mit beiden Abständen, zugeordnet wird nur mit Haken.
func TestLegalApplyLongerNeedsConfirm(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.str(`INSERT INTO legal_duties (source_id, title, paragraph, binding, kind, interval_months, term_max, confirmed_state)
		VALUES ($1::uuid, 'LR-Halbjahr ' || $2::text, '§ 1 Abs. 3', 'required', 'inspection', 6, TRUE, 'Stand A') RETURNING id::text`, e.src, e.sfx)
	long := e.obligation(e.pA, "LR alt jährlich", "inspection", "")
	short := e.obligation(e.pA2, "LR alt vierteljährlich", "inspection", "")
	e.str(`UPDATE infra_obligations SET interval_months = 3 WHERE id = $1::uuid RETURNING id::text`, short)
	path := "/rechtsquellen/pflicht/" + duty + "/anwenden"
	f := url.Values{"schritt": {"vorschau"}, "anlage": {e.pA, e.pA2}, "interval_months": {"6"}, "remind_days": {"30"}, "last_done": {"2026-06-15"}}
	code, _, body := e.call("POST", e.editor, path, f)
	e.want("Vorschau", code, 200, body)
	for _, s := range []string{"laenger_" + long, "alle 12 Monate", "spätestens alle 6 Monate"} {
		if !strings.Contains(body, s) {
			t.Errorf("Vorschau ohne %q", s)
		}
	}
	if strings.Contains(body, "laenger_"+short) {
		t.Error("Warnung bei kürzerem Abstand")
	}
	linked := func(id string) bool {
		return e.n(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid AND legal_duty_id = $2::uuid`, id, duty) == 1
	}
	code, _, body = e.apply(duty, e.pA, "o:"+long)
	if code != http.StatusConflict || linked(long) || !strings.Contains(body, "längeren Abstand") || !strings.Contains(body, `data-field="laenger_`+long) {
		t.Errorf("ohne Bestätigung: HTTP %d, zugeordnet %v", code, linked(long))
	}
	if code, _, body = e.apply(duty, e.pA2, "o:"+short); code != http.StatusSeeOther || !linked(short) {
		t.Errorf("kürzerer Abstand braucht keine Bestätigung: HTTP %d %.200s", code, body)
	}
	g := url.Values{"schritt": {"anlegen"}, "anlage": {e.pA}, "wahl_" + e.pA: {"o:" + long}, "laenger_" + long: {"1"}, "interval_months": {"6"}, "remind_days": {"30"}, "stand": {e.stamp(duty)}}
	if code, _, body = e.call("POST", e.editor, path, g); code != http.StatusSeeOther || !linked(long) {
		t.Errorf("mit Bestätigung: HTTP %d %.200s", code, body)
	}
	if n := e.n(`SELECT interval_months FROM infra_obligations WHERE id = $1::uuid`, long); n != 12 {
		t.Errorf("das Kataster hat den Abstand geändert: %d", n)
	}
}

// Wechsel auf „gilt für uns“: Der alte Grund bleibt nicht stehen; ein neu geschriebener schon.
func TestLegalAppliesDropsOldReason(t *testing.T) {
	e := newLegalRegEnv(t)
	set := func(gilt, grund string) string {
		code, _, body := e.call("POST", e.editor, "/rechtsquellen/"+e.src+"/gilt", url.Values{"gilt": {gilt}, "grund": {grund}})
		e.want("bewerten", code, http.StatusSeeOther, body)
		return e.str(`SELECT applies || '|' || applies_reason FROM legal_sources WHERE id = $1::uuid`, e.src)
	}
	set("no", "Keine Regale")
	if got := set("yes", "Keine Regale"); got != "yes|" {
		t.Errorf("alter Grund bleibt: %s", got)
	}
	set("no", "Keine Regale")
	if got := set("yes", "Seit 2027 Regale"); got != "yes|Seit 2027 Regale" {
		t.Errorf("neuer Grund fehlt: %s", got)
	}
}

// Eine Ablehnung nennt der Seite das Feld.
func TestLegalSaveNamesField(t *testing.T) {
	e := newLegalRegEnv(t)
	f := url.Values{"grp": {"gesetz"}, "title": {"LR ohne Link"}, "mark": {"S"}, "citation": {"§ 1"}, "edition": {"x"}}
	code, _, body := e.call("POST", e.editor, "/rechtsquellen", f)
	if code != http.StatusBadRequest || !strings.Contains(body, `role="alert" data-field="url"`) {
		t.Errorf("HTTP %d ohne data-field=url", code)
	}
}
