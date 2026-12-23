//go:build integration

package web

import (
	"testing"
)

// Startseite und Rücksprung je Abteilung (Migration 448) gegen die Datenbank: Vererbung von der Oberabteilung,
// Vorrang der eigenen Wahl nur mit dem Recht, Rückfall nach entzogenem Recht, Werte der Tabelle.
func TestStartChoiceDepartmentIntegration(t *testing.T) {
	e := newSREnv(t)
	parent, child := e.dept("scP"), e.dept("scC")
	e.must(func() error {
		_, err := e.pool.Exec(e.ctx, `UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, child, parent)
		return err
	}())
	role := coreRole(e, "sc") // ohne profile.start_choice
	uid := e.user("scU", role, false)
	e.must(func() error {
		_, err := e.pool.Exec(e.ctx, `UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, uid, child)
		return err
	}())
	e.warm()
	coreServer(e)
	set := func(dept, start, idle string) {
		e.t.Helper()
		_, err := e.pool.Exec(e.ctx, `UPDATE departments SET start_page = $2, idle_target = $3 WHERE id = $1::uuid`, dept, start, idle)
		e.must(err)
		startChoiceRefresh()
	}
	after := func() string { return e.h.afterLogin(e.ctx, uid, "/") }
	idle := func() string {
		return e.h.baseData(coreReq(e, uid), "dashboard", "", "").IdleTarget
	}

	// Migration: Vorgabe überall „default“ – nichts ändert sich
	if got := after(); got != "/" {
		t.Fatalf("ohne Einstellung: %q", got)
	}
	if got := idle(); got != "" {
		t.Fatalf("ohne Einstellung Rücksprung: %q", got)
	}
	// Werte der Tabelle sind geprüft
	if _, err := e.pool.Exec(e.ctx, `UPDATE departments SET start_page = 'irgendwas' WHERE id = $1::uuid`, child); err == nil {
		t.Fatal("unbekannte Startseite wurde gespeichert")
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE departments SET idle_target = 'irgendwas' WHERE id = $1::uuid`, child); err == nil {
		t.Fatal("unbekannter Rücksprung wurde gespeichert")
	}

	// Oberabteilung gilt für die Unterabteilung
	set(parent, "leitstand", "leitstand")
	if got := after(); got != "/leitstand" {
		t.Errorf("geerbte Startseite: %q", got)
	}
	if got := idle(); got != "/leitstand" {
		t.Errorf("geerbter Rücksprung: %q", got)
	}
	// Stammabteilung zuerst
	set(child, "dashboard", "off")
	if got := after(); got != "/" {
		t.Errorf("Stammabteilung vor Oberabteilung: %q", got)
	}
	if got := idle(); got != "" {
		t.Errorf("Rücksprung „aus“ der Stammabteilung: %q", got)
	}
	// Je Feld getrennt: Start geerbt, Rücksprung eigen
	set(child, "default", "dashboard")
	if got := after(); got != "/leitstand" {
		t.Errorf("Start geerbt, Rücksprung eigen: %q", got)
	}
	if got := idle(); got != "/" {
		t.Errorf("Rücksprung Dashboard: %q", got)
	}
	// aufgerufene Seite bleibt
	if got := e.h.afterLogin(e.ctx, uid, "/faults"); got != "/faults" {
		t.Errorf("aufgerufene Seite: %q", got)
	}

	// Eigene Wahl ohne Recht wird ignoriert
	set(child, "dashboard", "dashboard")
	e.must(e.h.setOwnStartChoice(e.ctx, uid, "leitstand", "leitstand"))
	if got := after(); got != "/" {
		t.Errorf("eigene Wahl ohne Recht darf nicht gelten: %q", got)
	}
	if got := idle(); got != "/" {
		t.Errorf("eigener Rücksprung ohne Recht darf nicht gelten: %q", got)
	}
	if b := e.h.baseData(coreReq(e, uid), "dashboard", "", ""); b.CanStartChoice {
		t.Error("ohne Recht darf das Feld nicht erscheinen")
	}
	// mit Recht gilt sie
	e.grant(uid, permStartChoice, "", true)
	e.warm()
	if got := after(); got != "/leitstand" {
		t.Errorf("eigene Wahl mit Recht: %q", got)
	}
	if got := idle(); got != "/leitstand" {
		t.Errorf("eigener Rücksprung mit Recht: %q", got)
	}
	if b := e.h.baseData(coreReq(e, uid), "dashboard", "", ""); !b.CanStartChoice || b.StartOwn != "leitstand" {
		t.Errorf("Feld mit Recht: %v %q", b.CanStartChoice, b.StartOwn)
	}
	// Recht entzogen: die Abteilung gilt wieder, die gespeicherte Wahl bleibt nur liegen
	_, err := e.pool.Exec(e.ctx, `DELETE FROM user_permissions WHERE user_id = $1::uuid`, uid)
	e.must(err)
	e.grant(uid, permStartChoice, "", false)
	e.warm()
	if got := after(); got != "/" {
		t.Errorf("Recht entzogen: %q", got)
	}
	if got := idle(); got != "/" {
		t.Errorf("Recht entzogen, Rücksprung: %q", got)
	}
	// Eigene Wahl löschen lässt andere Einstellungen unberührt
	e.must(e.h.setOwnTreeMode(e.ctx, uid, workTreeModePlant))
	e.must(e.h.setOwnStartChoice(e.ctx, uid, "", ""))
	if p := e.h.ownAreaPrefs(e.ctx, uid); p.Start != "" || p.Idle != "" || p.Tree != workTreeModePlant {
		t.Errorf("Löschen: %+v", p)
	}
}
