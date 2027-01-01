//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// saverAdminPost: Formular-POST an einen Handler der Gestaltungskarte als Person uid (id = Wegparameter oder "").
func saverAdminPost(e *atEnv, h *Handler, uid string, fn http.HandlerFunc, path, id string, form url.Values) (int, string) {
	e.t.Helper()
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rctx := chi.NewRouteContext()
	if id != "" {
		rctx.URLParams.Add("id", id)
	}
	r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)), u)
	w := httptest.NewRecorder()
	fn(w, r)
	return w.Code, w.Body.String() + w.Header().Get("X-PDH-Error")
}

// saverAdmins: Person mit system.ui_defaults überall, Person mit dem Recht nur in einer Abteilung, Person ohne.
func saverAdmins(e *atEnv) (all, dept, none string) {
	all = e.user("ssAll", "viewer", false)
	e.grant(all, permUIDefaults, "", true)
	dept = e.user("ssDept", "viewer", false)
	e.grant(dept, permUIDefaults, e.dept("SSDept"), true)
	none = e.user("ssNone", "viewer", false)
	e.warm()
	for _, uid := range []string{all, dept, none} {
		uid := uid
		e.t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE created_by = $1::uuid`, uid)
		})
	}
	return all, dept, none
}

// saverProfilesCleanup: Profile dieses Testlaufs (Name endet auf e.sfx) samt Benutzer entfernen – auch wenn der Test
// vor dem Aufräumen einzelner Profile abbricht.
func saverProfilesCleanup(e *atEnv) {
	e.t.Cleanup(func() {
		bg, like := context.Background(), "%"+e.sfx+"%"
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'screensaver_profile'
			AND ref_id IN (SELECT id FROM screensaver_profiles WHERE name LIKE $1)`, like)
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_devices WHERE profile_id IN (SELECT id FROM screensaver_profiles WHERE name LIKE $1)`, like)
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_profiles WHERE name LIKE $1 AND NOT is_default`, like)
		orphan := `SELECT id FROM users WHERE role = 'bildschirmschoner' AND last_name LIKE $1
			AND id NOT IN (SELECT system_user_id FROM screensaver_profiles WHERE system_user_id IS NOT NULL)`
		_, _ = e.pool.Exec(bg, `DELETE FROM user_permissions WHERE user_id IN (`+orphan+`)`, like)
		_, _ = e.pool.Exec(bg, `DELETE FROM users WHERE id IN (`+orphan+`)`, like)
	})
}

func saverSettingsCleanup(e *atEnv) {
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE 'screensaver.%'`)
	})
}

func TestSaverSettingsSaveHistory(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	saverSettingsCleanup(e)
	e.exec(`DELETE FROM app_settings WHERE key LIKE 'screensaver.%'`)
	admin, dept, none := saverAdmins(e)
	save := func(uid string, form url.Values) (int, string) {
		return saverAdminPost(e, h, uid, h.SaverSettingsSave, "/admin/gestaltung/schoner", "", form)
	}
	for name, uid := range map[string]string{"ohne Recht": none, "Recht nur in einer Abteilung": dept} {
		if c, _ := save(uid, url.Values{"on": {"1"}, "idle_minutes": {"15"}}); c != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, want 403", name, c)
		}
	}
	if n := mustInt(e, `SELECT count(*) FROM app_settings WHERE key LIKE 'screensaver.%'`); n != 0 {
		t.Fatalf("trotz 403 gespeichert: %d Einträge", n)
	}
	// ungültige Eingaben: 400, nichts gespeichert, kein 500
	for _, bad := range []url.Values{{"idle_minutes": {"0"}}, {"idle_minutes": {"abc"}}, {"idle_minutes": {"121"}},
		{"lock_minutes": {"4"}}, {"pass_hours": {"25"}},
		{"jump_minutes": {"-1"}}, {"jump_minutes": {"10"}}, {"jump_minutes": {"5"}, "idle_minutes": {"5"}}} {
		if c, body := save(admin, bad); c != http.StatusBadRequest {
			t.Errorf("%v: HTTP %d %q, want 400", bad, c, body)
		}
	}
	if n := mustInt(e, `SELECT count(*) FROM app_settings WHERE key LIKE 'screensaver.%'`); n != 0 {
		t.Fatalf("ungültige Eingabe gespeichert: %d Einträge", n)
	}
	if c, _ := save(admin, url.Values{"on": {"1"}, "idle_minutes": {"15"}}); c != http.StatusSeeOther && c != http.StatusOK {
		t.Fatalf("Speichern: HTTP %d", c)
	}
	if v := e.id(`SELECT value FROM app_settings WHERE key = 'screensaver.idle_minutes'`); v != "15" {
		t.Fatalf("screensaver.idle_minutes = %q, want 15", v)
	}
	if v := e.id(`SELECT value FROM app_settings WHERE key = 'screensaver.on'`); v != "true" {
		t.Fatalf("screensaver.on = %q, want true", v)
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver' AND created_by = $1::uuid`, admin); n != 1 {
		t.Fatalf("Verlauf: %d Einträge, want 1", n)
	}
	// fehlende Zahlen bleiben, wie sie sind; der Zwischenspeicher hat den neuen Stand sofort
	if s := h.currentSaverSettings(e.ctx); !s.On || s.IdleMin != 15 || s.LockMin != 60 || s.PassHours != 12 || s.Wake {
		t.Fatalf("Zwischenspeicher nach dem Speichern: %+v", s)
	}
	// ein frischer Server liest denselben Stand aus der Datenbank
	if s := e.saverH().currentSaverSettings(e.ctx); !s.On || s.IdleMin != 15 {
		t.Fatalf("aus der Datenbank: %+v", s)
	}
	// unverändert gespeichert: kein weiterer Verlaufseintrag
	save(admin, url.Values{"on": {"1"}, "idle_minutes": {"15"}})
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver' AND created_by = $1::uuid`, admin); n != 1 {
		t.Fatalf("Verlauf nach unveränderter Speicherung: %d, want 1", n)
	}
	// Rücksprung vorher: gespeichert, fehlt er im Formular, bleibt er; eine zu kurze Wartezeit wird abgelehnt
	save(admin, url.Values{"on": {"1"}, "jump_minutes": {"5"}})
	save(admin, url.Values{"on": {"1"}, "idle_minutes": {"12"}})
	if s := e.saverH().currentSaverSettings(e.ctx); s.JumpMin != 5 || s.IdleMin != 12 {
		t.Fatalf("Rücksprung: %+v", s)
	}
	if c, _ := save(admin, url.Values{"on": {"1"}, "idle_minutes": {"4"}}); c != http.StatusBadRequest {
		t.Errorf("Wartezeit kürzer als der Rücksprung: HTTP %d, want 400", c)
	}
	// Ausschalten
	save(admin, url.Values{"idle_minutes": {"15"}, "wake": {"1"}})
	if s := h.currentSaverSettings(e.ctx); s.On || !s.Wake {
		t.Fatalf("Ausschalten: %+v", s)
	}
}

func TestSaverProfileAdmin(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin, dept, none := saverAdmins(e)
	for _, k := range saverViewPerms { // Profile mit Abteilung: Ansichtsrechte selbst vergeben dürfen (überall)
		e.grant(admin, k, "", true)
	}
	e.warm()
	d1, d2 := e.dept("SSPa"), e.dept("SSPb")
	name := "SS-Profil " + e.sfx
	post := func(uid string, form url.Values) (int, string) {
		return saverAdminPost(e, h, uid, h.SaverProfileSave, "/admin/gestaltung/schoner/profil", "", form)
	}
	del := func(uid, id string) (int, string) {
		return saverAdminPost(e, h, uid, h.SaverProfileDelete, "/admin/gestaltung/schoner/profil/"+id+"/delete", id, nil)
	}
	for _, uid := range []string{none, dept} {
		if c, _ := post(uid, url.Values{"name": {name}, "department_id": {d1}}); c != http.StatusForbidden {
			t.Errorf("Anlegen ohne Recht überall: HTTP %d, want 403", c)
		}
	}
	if c, _ := post(admin, url.Values{"name": {name}, "department_id": {d1}}); c != http.StatusSeeOther {
		t.Fatalf("Anlegen: HTTP %d", c)
	}
	var p saverProfile
	profiles, err := h.listSaverProfiles(e.ctx)
	e.must(err)
	for _, x := range profiles {
		if x.Name == name {
			p = x
		}
	}
	if p.ID == "" || p.DepartmentID != d1 {
		t.Fatalf("Profil nicht angelegt: %+v", p)
	}
	e.saverCleanup(p)
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_profile' AND ref_id = $1::uuid AND action = 'created'`, p.ID); n != 1 {
		t.Fatalf("Verlauf Anlegen: %d", n)
	}
	// ungültige Eingaben
	for msg, c := range map[string]struct {
		form url.Values
		want int
	}{
		"leerer Name":          {url.Values{"name": {"  "}}, http.StatusBadRequest},
		"Name vergeben":        {url.Values{"name": {strings.ToUpper(name)}}, http.StatusConflict},
		"unbekannte Abteilung": {url.Values{"name": {"SS-X " + e.sfx}, "department_id": {"01a18200-0000-7000-8000-0000000000aa"}}, http.StatusBadRequest},
		"Abteilung keine UUID": {url.Values{"name": {"SS-X " + e.sfx}, "department_id": {"abc"}}, http.StatusBadRequest},
		"unbekanntes Profil":   {url.Values{"id": {"01a18200-0000-7000-8000-0000000000aa"}, "name": {"SS-Y"}}, http.StatusNotFound},
		"Profil-ID keine UUID": {url.Values{"id": {"abc"}, "name": {"SS-Y"}}, http.StatusNotFound},
	} {
		if got, body := post(admin, c.form); got != c.want {
			t.Errorf("%s: HTTP %d %q, want %d", msg, got, body, c.want)
		}
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE name LIKE 'SS-X %' OR name = 'SS-Y'`); n != 0 {
		t.Fatalf("ungültige Eingabe angelegt: %d", n)
	}
	// Ändern: Name und Abteilung, mit Verlauf
	if c, _ := post(admin, url.Values{"id": {p.ID}, "name": {name + " neu"}, "department_id": {d2}}); c != http.StatusSeeOther {
		t.Fatalf("Ändern: HTTP %d", c)
	}
	if got, _ := h.saverProfileByID(e.ctx, p.ID); got.Name != name+" neu" || got.DepartmentID != d2 {
		t.Fatalf("nach dem Ändern: %+v", got)
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_profile' AND ref_id = $1::uuid AND action = 'updated'`, p.ID); n != 2 {
		t.Fatalf("Verlauf Ändern: %d, want 2", n)
	}
	// Vorgabe: keine Abteilung (409 mit Text), Umbenennen ja, Löschen nein
	def, err := h.defaultSaverProfile(e.ctx)
	e.must(err)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE screensaver_profiles SET name = $2 WHERE id = $1::uuid`, def.ID, def.Name)
		_, _ = e.pool.Exec(context.Background(), `UPDATE users SET last_name = $2 WHERE id = $1::uuid`, def.SystemUserID, def.Name)
	})
	if c, body := post(admin, url.Values{"id": {def.ID}, "name": {def.Name}, "department_id": {d1}}); c != http.StatusConflict || !strings.Contains(body, "keine Abteilung") {
		t.Errorf("Vorgabe mit Abteilung: HTTP %d %q, want 409", c, body)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE id = $1::uuid AND department_id IS NULL`, def.ID); n != 1 {
		t.Fatal("Vorgabe hat eine Abteilung bekommen")
	}
	if c, _ := post(admin, url.Values{"id": {def.ID}, "name": {"Allgemein " + e.sfx}}); c != http.StatusSeeOther {
		t.Errorf("Vorgabe umbenennen: HTTP %d", c)
	}
	if c, body := del(admin, def.ID); c != http.StatusConflict || !strings.Contains(body, "nicht gelöscht") {
		t.Errorf("Vorgabe löschen: HTTP %d %q, want 409", c, body)
	}
	// Löschen
	for _, uid := range []string{none, dept} {
		if c, _ := del(uid, p.ID); c != http.StatusForbidden {
			t.Errorf("Löschen ohne Recht überall: HTTP %d, want 403", c)
		}
	}
	for _, id := range []string{"01a18200-0000-7000-8000-0000000000aa", "abc"} {
		if c, _ := del(admin, id); c != http.StatusNotFound {
			t.Errorf("Löschen %s: HTTP %d, want 404", id, c)
		}
	}
	if c, _ := del(admin, p.ID); c != http.StatusSeeOther {
		t.Fatalf("Löschen: HTTP %d", c)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE id = $1::uuid`, p.ID); n != 0 {
		t.Fatal("Profil nicht gelöscht")
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_profile' AND ref_id = $1::uuid AND action = 'delete'`, p.ID); n != 1 {
		t.Fatalf("Verlauf Löschen: %d", n)
	}
}

func TestSaverDeviceAdmin(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin, dept, none := saverAdmins(e)
	def, err := h.defaultSaverProfile(e.ctx)
	e.must(err)
	p, err := h.createSaverProfile(e.ctx, "SS-Gerät "+e.sfx, e.dept("SSDev"), admin)
	e.must(err)
	e.saverCleanup(p)
	dev := e.id(`INSERT INTO screensaver_devices (profile_id, name, secret_hash) VALUES ($1::uuid, 'PC ' || $2::text, md5(random()::text)) RETURNING id::text`, def.ID, e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM screensaver_devices WHERE id = $1::uuid`, dev)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid`, dev)
	})
	set := func(uid, id, profile string) (int, string) {
		return saverAdminPost(e, h, uid, h.SaverDeviceAdminSave, "/admin/gestaltung/schoner/geraet/"+id, id, url.Values{"profile_id": {profile}})
	}
	del := func(uid, id string) (int, string) {
		return saverAdminPost(e, h, uid, h.SaverDeviceAdminDelete, "/admin/gestaltung/schoner/geraet/"+id+"/delete", id, nil)
	}
	for _, uid := range []string{none, dept} {
		if c, _ := set(uid, dev, p.ID); c != http.StatusForbidden {
			t.Errorf("Zuordnen ohne Recht überall: HTTP %d, want 403", c)
		}
		if c, _ := del(uid, dev); c != http.StatusForbidden {
			t.Errorf("Entfernen ohne Recht überall: HTTP %d, want 403", c)
		}
	}
	unknown := "01a18200-0000-7000-8000-0000000000aa"
	for msg, c := range map[string][2]string{"unbekanntes Profil": {dev, unknown}, "Profil keine UUID": {dev, "abc"},
		"unbekanntes Gerät": {unknown, p.ID}, "Gerät keine UUID": {"abc", p.ID}} {
		if got, body := set(admin, c[0], c[1]); got != http.StatusNotFound {
			t.Errorf("%s: HTTP %d %q, want 404", msg, got, body)
		}
	}
	if got := e.id(`SELECT profile_id::text FROM screensaver_devices WHERE id = $1::uuid`, dev); got != def.ID {
		t.Fatal("Gerät trotz Fehler umgehängt")
	}
	if c, _ := set(admin, dev, p.ID); c != http.StatusSeeOther {
		t.Fatalf("Zuordnen: HTTP %d", c)
	}
	if got := e.id(`SELECT profile_id::text FROM screensaver_devices WHERE id = $1::uuid`, dev); got != p.ID {
		t.Fatalf("Gerät hängt an %s, want %s", got, p.ID)
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid AND action = 'updated' AND new_value = $2`, dev, p.Name); n != 1 {
		t.Fatalf("Verlauf Zuordnen: %d", n)
	}
	for _, id := range []string{unknown, "abc"} {
		if c, _ := del(admin, id); c != http.StatusNotFound {
			t.Errorf("Entfernen %s: HTTP %d, want 404", id, c)
		}
	}
	if c, _ := del(admin, dev); c != http.StatusSeeOther {
		t.Fatalf("Entfernen: HTTP %d", c)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE id = $1::uuid`, dev); n != 0 {
		t.Fatal("Gerät nicht entfernt")
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid AND action = 'delete'`, dev); n != 1 {
		t.Fatalf("Verlauf Entfernen: %d", n)
	}
}

// Rechte nur weitergeben, die man selbst hat: Ein Profil mit Abteilung gibt seinem Schoner-Benutzer dort die
// Ansichtsrechte (saverViewPerms). Anlegen und Umhängen nur, wenn die Person jedes davon dort selbst vergeben darf.
func TestSaverProfileGrantOwnRights(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	a, b := e.dept("SGrA"), e.dept("SGrB")
	role := "sgr" + e.sfx // eigene Rolle ohne Rechte – Rechte nur als Einzelrechte
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 10)`, role)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	actor := e.user("sgrAct", role, false)
	e.grant(actor, permUIDefaults, "", true)
	for _, k := range saverViewPerms {
		e.grant(actor, k, a, true)
	}
	adm := e.user("sgrAdm", "admin", false)
	e.warm()
	saverProfilesCleanup(e)
	for _, uid := range []string{actor, adm} {
		uid := uid
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE created_by = $1::uuid`, uid)
		})
	}
	post := func(uid string, form url.Values) (int, string) {
		return saverAdminPost(e, h, uid, h.SaverProfileSave, "/admin/gestaltung/schoner/profil", "", form)
	}
	find := func(name string) saverProfile {
		t.Helper()
		ps, err := h.listSaverProfiles(e.ctx)
		e.must(err)
		for _, p := range ps {
			if p.Name == name {
				e.saverCleanup(p)
				return p
			}
		}
		return saverProfile{}
	}
	name := "SG-Profil " + e.sfx
	// Anlegen in B (dort keine Ansichtsrechte): 403, kein Profil, kein Benutzer, keine Rechte
	if c, body := post(actor, url.Values{"name": {name}, "department_id": {b}}); c != http.StatusForbidden || !strings.Contains(body, "Ansichtsrechte") {
		t.Fatalf("Anlegen in B: HTTP %d %q, want 403", c, body)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE name = $1`, name); n != 0 {
		t.Fatal("Profil trotz 403 angelegt")
	}
	if n := mustInt(e, `SELECT count(*) FROM users WHERE last_name = $1 AND role = 'bildschirmschoner'`, name); n != 0 {
		t.Fatal("Schoner-Benutzer trotz 403 angelegt")
	}
	if n := mustInt(e, `SELECT count(*) FROM user_permissions WHERE department_id = $1::uuid`, b); n != 0 {
		t.Fatalf("Rechte in B trotz 403: %d", n)
	}
	// Anlegen in A: erlaubt
	if c, body := post(actor, url.Values{"name": {name}, "department_id": {a}}); c != http.StatusSeeOther {
		t.Fatalf("Anlegen in A: HTTP %d %q", c, body)
	}
	p := find(name)
	if p.ID == "" || p.DepartmentID != a {
		t.Fatalf("Profil in A: %+v", p)
	}
	permsIn := func(uid, dept string) int {
		return mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND department_id = $2::uuid AND granted`, uid, dept)
	}
	// Umhängen A → B: 403, Profil und Rechte unverändert
	if c, body := post(actor, url.Values{"id": {p.ID}, "name": {name}, "department_id": {b}}); c != http.StatusForbidden {
		t.Fatalf("Umhängen nach B: HTTP %d %q, want 403", c, body)
	}
	if got, _ := h.saverProfileByID(e.ctx, p.ID); got.DepartmentID != a || got.Name != name {
		t.Fatalf("Profil nach abgelehntem Umhängen: %+v", got)
	}
	if permsIn(p.SystemUserID, a) != len(saverViewPerms) || permsIn(p.SystemUserID, b) != 0 {
		t.Fatalf("Rechte nach abgelehntem Umhängen: A %d, B %d", permsIn(p.SystemUserID, a), permsIn(p.SystemUserID, b))
	}
	// Umbenennen ohne Abteilungswechsel: erlaubt
	if c, body := post(actor, url.Values{"id": {p.ID}, "name": {name + " neu"}, "department_id": {a}}); c != http.StatusSeeOther {
		t.Fatalf("Umbenennen: HTTP %d %q", c, body)
	}
	// Ein Profil in B (vom Administrator angelegt – der darf immer): Umbenennen ohne Wechsel erlaubt, nach A umhängen
	// ebenfalls (dort darf die Person die Rechte vergeben)
	nameB := "SG-B " + e.sfx
	if c, body := post(adm, url.Values{"name": {nameB}, "department_id": {b}}); c != http.StatusSeeOther {
		t.Fatalf("Administrator legt in B an: HTTP %d %q", c, body)
	}
	pb := find(nameB)
	if c, body := post(actor, url.Values{"id": {pb.ID}, "name": {nameB + " neu"}, "department_id": {b}}); c != http.StatusSeeOther {
		t.Fatalf("Profil in B umbenennen: HTTP %d %q", c, body)
	}
	if c, body := post(actor, url.Values{"id": {pb.ID}, "name": {nameB + " neu"}, "department_id": {a}}); c != http.StatusSeeOther {
		t.Fatalf("Profil von B nach A: HTTP %d %q", c, body)
	}
	if permsIn(pb.SystemUserID, b) != 0 || permsIn(pb.SystemUserID, a) != len(saverViewPerms) {
		t.Fatalf("Rechte nach B → A: A %d, B %d", permsIn(pb.SystemUserID, a), permsIn(pb.SystemUserID, b))
	}
	// Profil ohne Abteilung: der Schoner-Benutzer bekommt keine Rechte (nur Folien ohne Daten) – erlaubt
	nameNone := "SG-ohne " + e.sfx
	if c, body := post(actor, url.Values{"name": {nameNone}}); c != http.StatusSeeOther {
		t.Fatalf("Profil ohne Abteilung: HTTP %d %q", c, body)
	}
	if pn := find(nameNone); mustInt(e, `SELECT count(*) FROM user_permissions WHERE user_id = $1::uuid AND granted`, pn.SystemUserID) != 0 {
		t.Fatal("Profil ohne Abteilung hat Rechte bekommen")
	}
}

// Eine deaktivierte oder unbekannte Abteilung lehnt der Server ab (400); ein Profil, das schon an einer inzwischen
// deaktivierten Abteilung hängt, lässt sich weiter umbenennen.
func TestSaverProfileInactiveDepartment(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	adm := e.user("sgiAdm", "admin", false)
	e.warm()
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE created_by = $1::uuid`, adm)
	})
	act, off := e.dept("SGiOn"), e.dept("SGiOff")
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, off)
	saverProfilesCleanup(e)
	post := func(form url.Values) (int, string) {
		return saverAdminPost(e, h, adm, h.SaverProfileSave, "/admin/gestaltung/schoner/profil", "", form)
	}
	name := "SG-inaktiv " + e.sfx
	if c, body := post(url.Values{"name": {name}, "department_id": {off}}); c != http.StatusBadRequest || !strings.Contains(body, "deaktiviert") {
		t.Fatalf("deaktivierte Abteilung: HTTP %d %q, want 400", c, body)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_profiles WHERE name = $1`, name); n != 0 {
		t.Fatal("Profil an deaktivierter Abteilung angelegt")
	}
	p, err := h.createSaverProfile(e.ctx, name, act, adm)
	e.must(err)
	e.saverCleanup(p)
	if c, body := post(url.Values{"id": {p.ID}, "name": {name}, "department_id": {off}}); c != http.StatusBadRequest {
		t.Fatalf("Umhängen an deaktivierte Abteilung: HTTP %d %q, want 400", c, body)
	}
	e.exec(`UPDATE departments SET active = false WHERE id = $1::uuid`, act)
	if c, body := post(url.Values{"id": {p.ID}, "name": {name + " neu"}, "department_id": {act}}); c != http.StatusSeeOther {
		t.Fatalf("Umbenennen an inzwischen deaktivierter Abteilung: HTTP %d %q", c, body)
	}
}

// baseData setzt den Eintrag "saver" selbst, und er kommt im pdh-boot beider Rahmen an (fängt auch ein Feld
// gleichen Namens, das .Saver verdeckt).
func TestSaverBootFromBaseData(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	h.saverCache.set(saverSettings{On: true, IdleMin: 7, LockMin: 30, PassHours: 2, Wake: true})
	uid := e.user("sgbUser", "viewer", false)
	e.warm()
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	b := h.baseData(withUser(httptest.NewRequest("GET", "/admin/gestaltung", nil), u), "ui-catalog", "Gestaltung", "Gestaltung")
	if !b.Saver.On || b.Saver.Lock != 1800 || !b.Saver.Wake || b.Saver.Idle == 0 || b.Saver.Idle > 420 {
		t.Fatalf("baseData.Saver = %+v", b.Saver)
	}
	for _, newFrame := range []bool{false, true} {
		d := UICatalogData{BaseData: b}
		d.NewFrame = newFrame
		d.Look = d.Brand.DefaultLook()
		m := bootBlockRe.FindStringSubmatch(renderFrameForTest(t, "ui_catalog", d))
		if m == nil {
			t.Fatal("Seite ohne pdh-boot")
		}
		var boot struct {
			Saver map[string]any `json:"saver"`
		}
		if err := json.Unmarshal([]byte(m[1]), &boot); err != nil {
			t.Fatalf("pdh-boot: %v", err)
		}
		if boot.Saver["on"] != true || boot.Saver["lock"] != float64(1800) {
			t.Errorf("neuer Rahmen %v: saver = %v", newFrame, boot.Saver)
		}
	}
}

// Die Gestaltungskarte lädt Einstellung, Profile, Abteilungen und Geräte; bearbeiten nur mit dem Recht überall.
func TestSaverCardData(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin, dept, _ := saverAdmins(e)
	p, err := h.createSaverProfile(e.ctx, "SS-Karte "+e.sfx, e.dept("SSCard"), admin)
	e.must(err)
	e.saverCleanup(p)
	dev := e.id(`INSERT INTO screensaver_devices (profile_id, name, secret_hash, last_seen_at) VALUES ($1::uuid, 'PC Karte ' || $2::text, md5(random()::text), now()) RETURNING id::text`, p.ID, e.sfx)
	t.Cleanup(func() { e.exec(`DELETE FROM screensaver_devices WHERE id = $1::uuid`, dev) })
	for uid, canEdit := range map[string]bool{admin: true, dept: false} {
		u, _ := h.users.GetByID(e.ctx, uid)
		c := h.saverCard(withUser(httptest.NewRequest("GET", "/admin/gestaltung", nil), u))
		if c.CanEdit != canEdit || c.LoadErr {
			t.Errorf("%s: CanEdit %v LoadErr %v", uid, c.CanEdit, c.LoadErr)
		}
		var seenP, seenD, seenDev bool
		for _, x := range c.Profiles {
			seenP = seenP || x.ID == p.ID
		}
		for _, x := range c.Departments {
			seenD = seenD || x.ID == p.DepartmentID
		}
		for _, x := range c.Devices {
			seenDev = seenDev || (x.ID == dev && x.ProfileID == p.ID && x.LastSeen != "")
		}
		if !seenP || !seenD || !seenDev {
			t.Errorf("Karte unvollständig: Profil %v, Abteilung %v, Gerät %v", seenP, seenD, seenDev)
		}
	}
}
