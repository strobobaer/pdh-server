//go:build integration

package web

import (
	"context"
	"testing"
)

// saverSlide legt eine aktive Folie an (released = Haken „Für den Bildschirmschoner freigegeben“).
func (e *atEnv) saverSlide(kind string, released bool, infra string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO terminal_slides (position, kind, title, body, active, duration_seconds, show_faults, show_tickets, screensaver_release, infra_ids)
		VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM terminal_slides), $1, 'Folie '||$1, '', true, 10, true, true, $2, CASE WHEN $3 = '' THEN '{}'::uuid[] ELSE ARRAY[$3::uuid] END) RETURNING id::text`, kind, released, infra)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_slides WHERE id = $1::uuid`, id)
	})
	return id
}

func slideByID(doc terminalSlidesDoc, id string) *terminalSlideJSON {
	for i := range doc.Slides {
		if doc.Slides[i].ID == id {
			return &doc.Slides[i]
		}
	}
	return nil
}

func TestSaverViewerDepartmentLimit(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("svadm", "admin", false)
	top, other := e.dept("SVTop"), e.dept("SVOther")
	sub := e.dept("SVSub")
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id = $2::uuid`, top, sub)
	inSub, inOther := e.infra("SVAnlageSub", sub, ""), e.infra("SVAnlageOther", other, "")
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SV-Sub', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, inSub, admin)
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SV-Other', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, inOther, admin)
	p, err := h.createSaverProfile(e.ctx, "SV "+e.sfx, top, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	e.warm()
	freiSub := e.saverSlide(slideKindVorgaenge, true, inSub)
	freiOther := e.saverSlide(slideKindVorgaenge, true, inOther)
	nichtFrei := e.saverSlide(slideKindText, false, "")

	v, err := h.saverViewer(e.ctx, p, true)
	e.must(err)
	doc, err := h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if s := slideByID(doc, freiSub); s == nil || s.FaultsTotal != 1 || s.Faults[0].Title != "SV-Sub" {
		t.Fatalf("Unterabteilung nicht gezeigt: %+v", s)
	}
	if s := slideByID(doc, freiOther); s != nil {
		t.Fatalf("Folie mit fremder Abteilung gezeigt (leer muss entfallen): %+v", s)
	}
	if slideByID(doc, nichtFrei) != nil {
		t.Fatal("nicht freigegebene Folie gezeigt")
	}
	// Recht genommen: Verbot schneidet, obwohl die Anlage in DeptLimit liegt
	e.exec(`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
		AND permission_id = (SELECT id FROM permissions WHERE key = 'faults.view')`, p.SystemUserID)
	e.warm()
	doc, err = h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if s := slideByID(doc, freiSub); s != nil && s.FaultsTotal != 0 {
		t.Fatalf("ohne faults.view noch %d Störungen", s.FaultsTotal)
	}
	// Von außen: nur Folien ohne Daten
	vOut, err := h.saverViewer(e.ctx, p, false)
	e.must(err)
	if vOut.dataAllowed() {
		t.Fatal("außen: Datenfolien erlaubt")
	}
	// Terminal unverändert: nicht freigegebene Folie bleibt dort sichtbar
	tu := e.user("svterm", "terminal", true)
	tv, err := h.terminalViewer(e.ctx, tu)
	e.must(err)
	tdoc, err := h.buildSlidesDoc(e.ctx, tv)
	e.must(err)
	if slideByID(tdoc, nichtFrei) == nil {
		t.Fatal("Terminal sieht die nicht freigegebene Folie nicht mehr")
	}
	if v.imageBase() != "/schoner/slides/" || tv.imageBase() != "/terminal/slides/" {
		t.Fatal("Bildadressen von Schoner und Terminal")
	}
}

func TestSaverViewerEmptyDepartments(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("seadm", "admin", false)
	d := e.dept("SEDept")
	ohneAbt := e.infra("SEOhneAbt", "", "")
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SE-Ohne', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, ohneAbt, admin)
	p, err := h.createSaverProfile(e.ctx, "SE "+e.sfx, d, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	e.warm()
	fol := e.saverSlide(slideKindVorgaenge, true, ohneAbt)
	graf := e.id(`INSERT INTO terminal_slides (position, kind, title, body, active, duration_seconds, screensaver_release, url)
		VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM terminal_slides), $1, 'G', '', true, 10, true, '/grafana/d/x') RETURNING id::text`, slideKindGrafana)
	t.Cleanup(func() { e.exec(`DELETE FROM terminal_slides WHERE id = $1::uuid`, graf) })
	text := e.saverSlide(slideKindText, true, "")

	v, err := h.saverViewer(e.ctx, p, true)
	e.must(err)
	doc, err := h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if slideByID(doc, fol) != nil {
		t.Fatal("Anlage ohne Abteilung gezeigt")
	}
	if slideByID(doc, graf) == nil {
		t.Fatal("Grafana mit statistics.view in der Abteilung fehlt")
	}
	// Profil ohne Abteilung: nur Text, kein Grafana
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, "", admin))
	p, _ = h.saverProfileByID(e.ctx, p.ID)
	v, _ = h.saverViewer(e.ctx, p, true)
	doc, err = h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if slideByID(doc, graf) != nil || slideByID(doc, fol) != nil || slideByID(doc, text) == nil {
		t.Fatalf("Profil ohne Abteilung: %d Folien", len(doc.Slides))
	}
	// Abteilung deaktiviert: DeptLimit leer
	e.must(h.updateSaverProfile(e.ctx, p.ID, p.Name, d, admin))
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, d)
	p, _ = h.saverProfileByID(e.ctx, p.ID)
	v, _ = h.saverViewer(e.ctx, p, true)
	if len(v.DeptLimit) != 0 || v.dataAllowed() {
		t.Fatalf("deaktivierte Abteilung: DeptLimit %v", v.DeptLimit)
	}
}

func TestSaverViewerOutsideAndDataKinds(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("soadm", "admin", false)
	d := e.dept("SODept")
	p, err := h.createSaverProfile(e.ctx, "SO "+e.sfx, d, admin)
	e.must(err)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	e.warm()
	anl := e.infra("SOAnlage", d, "")
	kinds := []string{slideKindVorgaenge, slideKindStatsFaults, slideKindPlanShifts, slideKindPlanMaint, slideKindTasks, slideKindProjectsYear}
	ids := map[string]string{}
	for _, k := range kinds {
		ids[k] = e.saverSlide(k, true, anl)
	}
	text := e.saverSlide(slideKindText, true, "")
	// von außen: nur Folien ohne Daten
	vOut, err := h.saverViewer(e.ctx, p, false)
	e.must(err)
	doc, err := h.buildSlidesDoc(e.ctx, vOut)
	e.must(err)
	for _, k := range kinds {
		if slideByID(doc, ids[k]) != nil {
			t.Fatalf("außen: Datenfolie %s gezeigt", k)
		}
	}
	if slideByID(doc, text) == nil || doc.Idle != 0 {
		t.Fatalf("außen: Textfolie fehlt oder Leerlauf %d", doc.Idle)
	}
	// innen: Aufgaben, Planung und Statistik im Umfang der Abteilung gezeigt
	v, err := h.saverViewer(e.ctx, p, true)
	e.must(err)
	doc, err = h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	for _, k := range []string{slideKindTasks, slideKindPlanShifts, slideKindStatsFaults} {
		if slideByID(doc, ids[k]) == nil {
			t.Fatalf("innen: Folie %s fehlt", k)
		}
	}
	// Recht in der Abteilung genommen (Verbot): Aufgaben und Planung entfallen, der Schoner fällt nie auf „überall“ zurück
	for _, perm := range []string{"tasks.view", "shifts.view"} {
		e.exec(`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
			AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, p.SystemUserID, perm)
	}
	e.warm()
	doc, err = h.buildSlidesDoc(e.ctx, v)
	e.must(err)
	if slideByID(doc, ids[slideKindTasks]) != nil || slideByID(doc, ids[slideKindPlanShifts]) != nil {
		t.Fatal("Aufgaben/Planung ohne Recht gezeigt")
	}
}
