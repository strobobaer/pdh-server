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
	choice := func(id string) string {
		return legalLinkChoice(id, e.str(`SELECT title FROM infra_obligations WHERE id = $1::uuid`, id))
	}
	code, _, body = e.apply(duty, e.pA, choice(long))
	if code != http.StatusConflict || linked(long) || !strings.Contains(body, "längeren Abstand") || !strings.Contains(body, `data-field="laenger_`+long) {
		t.Errorf("ohne Bestätigung: HTTP %d, zugeordnet %v", code, linked(long))
	}
	// Die abgelehnte Vorschau kommt mit der Auswahl wieder, auch für die anderen Anlagen
	code, _, body = e.apply(duty, e.pA, choice(long), e.pA2, "skip")
	for _, s := range []string{`name="schritt" value="anlegen"`, `value="` + choice(long) + `" selected`, `value="skip" selected`, `name="interval_months" value="12"`} {
		if code != http.StatusConflict || !strings.Contains(body, s) {
			t.Errorf("Vorschau nach der Ablehnung (HTTP %d) ohne %s", code, s)
		}
	}
	if code, _, _ = e.apply(duty, e.pA, "o:"+strings.ToUpper(long)); code != http.StatusConflict || linked(long) {
		t.Errorf("Kennung in Großbuchstaben umgeht die Bestätigung: HTTP %d, zugeordnet %v", code, linked(long))
	}
	if code, _, body = e.apply(duty, e.pA2, choice(short)); code != http.StatusSeeOther || !linked(short) {
		t.Errorf("kürzerer Abstand braucht keine Bestätigung: HTTP %d %.200s", code, body)
	}
	g := url.Values{"schritt": {"anlegen"}, "anlage": {e.pA}, "wahl_" + e.pA: {choice(long)}, "laenger_" + long: {"1"}, "interval_months": {"6"}, "remind_days": {"30"}, "stand": {e.stamp(duty)}}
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

// Wird der Abstand zwischen Prüfung und Schreiben länger, gilt die Bestätigung unter der Sperre noch einmal.
func TestLegalApplyLongerCheckedUnderLock(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR wird länger", "inspection", "")
	tx := e.begin()
	if _, err := tx.Exec(e.ctx, `UPDATE infra_obligations SET interval_months = 24 WHERE id = $1::uuid`, ob); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		code, _, _ := e.apply(duty, e.pA, "o:"+ob)
		done <- code
	}()
	e.waitBlocked()
	e.must(tx.Commit(e.ctx))
	if code := <-done; code != http.StatusConflict {
		t.Errorf("HTTP %d", code)
	}
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid AND legal_duty_id IS NOT NULL`, ob); n != 0 {
		t.Error("ohne Bestätigung zugeordnet")
	}
}
