package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// saverReq: Anfrage mit angemeldeter Person (ohne Datenbank).
func saverReq(method, path string, u *users.User) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	return r.WithContext(context.WithValue(r.Context(), "user", u))
}

func TestParseSaverSettings(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if s := parseSaverSettings(get(nil)); s.On || s.IdleMin != 10 || s.LockMin != 60 || s.PassHours != 12 || !s.Wake {
		t.Fatalf("Vorgaben: %+v", s)
	} else if s.JumpMin != 0 {
		t.Fatalf("Rücksprung ist ab Werk nicht aus: %+v", s)
	}
	s := parseSaverSettings(get(map[string]string{"screensaver.on": "true", "screensaver.idle_minutes": "0",
		"screensaver.lock_minutes": "999", "screensaver.pass_hours": "x", "screensaver.wake": "false"}))
	if !s.On || s.IdleMin != 1 || s.LockMin != 480 || s.PassHours != 12 || s.Wake {
		t.Fatalf("Grenzen: %+v", s)
	}
	if s := parseSaverSettings(get(map[string]string{"screensaver.idle_minutes": "121", "screensaver.lock_minutes": "4"})); s.IdleMin != 120 || s.LockMin != 5 {
		t.Fatalf("Grenzen oben/unten: %+v", s)
	}
	if s := parseSaverSettings(get(map[string]string{"screensaver.pass_hours": "25", "screensaver.on": "kaputt"})); s.PassHours != 24 || s.On {
		t.Fatalf("Ausweis höchstens 24 h, unbekannter Ein/Aus-Wert = aus: %+v", s)
	}
}

func TestSaverBootOffWhereNotAllowed(t *testing.T) {
	h := &Handler{}
	h.saverCache.set(saverSettings{On: true, IdleMin: 10, LockMin: 60, PassHours: 12, Wake: true})
	person := &users.User{ID: "u1", Role: "viewer"}
	sys := &users.User{ID: "u2", Role: "terminal", IsSystemUser: true}
	guest := &users.User{FirstName: "Gast", Role: "viewer"}
	// Bestand: die Felder heißen IdleTimeoutMinutes, IsOverrideSession und IsBoardVisit (Brief: IdleMinutes, IsOverride, BoardVisit).
	cases := []struct {
		name string
		u    *users.User
		page string
		path string
		d    BaseData
		on   bool
	}{
		{"Person", person, "tickets", "/tickets", BaseData{IdleTimeoutMinutes: 30}, true},
		{"Systembenutzer", sys, "tickets", "/tickets", BaseData{}, false},
		{"Systembenutzer laut Seitendaten", person, "tickets", "/tickets", BaseData{IsSystemUser: true}, false},
		{"Gast", guest, "tickets", "/tickets", BaseData{}, false},
		{"Kurzsitzung", person, "tickets", "/tickets", BaseData{IsOverrideSession: true}, false},
		{"Kurzsitzung aus dem Leitstand", person, "tickets", "/tickets", BaseData{IsBoardVisit: true}, false},
		{"Leitstand", person, "leitstand", "/leitstand", BaseData{}, false},
		{"Druck", person, "tickets", "/tickets/1?print=1", BaseData{}, false},
		{"Leitstand klassisch", person, "global", "/global/", BaseData{}, false},
		{"Terminal", person, "terminal", "/terminal/x", BaseData{}, false},
	}
	for _, c := range cases {
		d := c.d
		d.Page = c.page
		b := h.saverBootFor(saverReq("GET", c.path, c.u), &d)
		if b.On != c.on {
			t.Errorf("%s: On=%v, want %v", c.name, b.On, c.on)
		}
		if !b.On && (b.Idle != 0 || b.Lock != 0 || b.Wake) {
			t.Errorf("%s: aus, aber Werte gesetzt: %+v", c.name, b)
		}
		if c.name == "Person" && (b.Idle != 600 || b.Lock != 3600 || !b.Wake) {
			t.Errorf("Person: %+v, want Idle 600 (min aus 10 min und Auto-Logout 30 min), Lock 3600, Wake", b)
		}
	}
	d := BaseData{Page: "tickets", IdleTimeoutMinutes: 5}
	if b := h.saverBootFor(saverReq("GET", "/tickets", person), &d); b.Idle != 300 || b.Lock != 3600 {
		t.Errorf("Auto-Logout kürzer: Idle %d, Lock %d", b.Idle, b.Lock)
	}
	d = BaseData{Page: "tickets"} // ohne Auto-Logout gilt allein die Wartezeit
	if b := h.saverBootFor(saverReq("GET", "/tickets", person), &d); b.Idle != 600 {
		t.Errorf("ohne Auto-Logout: Idle %d, want 600", b.Idle)
	}
	// Ausgeschaltet: nirgends an
	h.saverCache.set(saverSettings{IdleMin: 10, LockMin: 60, PassHours: 12, Wake: true})
	d = BaseData{Page: "tickets", IdleTimeoutMinutes: 30}
	if b := h.saverBootFor(saverReq("GET", "/tickets", person), &d); b.On {
		t.Error("Schoner aus, aber On")
	}
}

// Rücksprung vor dem Schoner: nur mit Ziel, nur kürzer als die wirksame Wartezeit; die Zeit des Schoners bleibt gleich.
func TestSaverBootJump(t *testing.T) {
	h := &Handler{}
	person := &users.User{ID: "u1", Role: "viewer"}
	for _, c := range []struct {
		name         string
		jump, logout int
		target, page string
		newFrame     bool
		want         int
	}{
		{"ab Werk aus", 0, 30, "/", "tickets", true, 0},
		{"Dashboard", 4, 30, "/", "tickets", true, 240},
		{"Dashboard klassisch", 4, 30, "/", "tickets", false, 240},
		{"Leitstand", 4, 30, "/leitstand", "tickets", true, 240},
		{"Leitstand klassisch", 4, 30, "/leitstand", "tickets", false, 0},
		{"kein Ziel", 4, 30, "", "tickets", true, 0},
		{"Auto-Logout kommt vorher", 4, 3, "/", "tickets", true, 0},
		{"gleich lang", 4, 4, "/", "tickets", true, 0},
		{"am Leitstand selbst", 4, 30, "/leitstand", "leitstand", true, 0},
	} {
		h.saverCache.set(saverSettings{On: true, IdleMin: 10, LockMin: 60, PassHours: 12, JumpMin: c.jump})
		d := BaseData{Page: c.page, IdleTimeoutMinutes: c.logout, IdleTarget: c.target, NewFrame: c.newFrame}
		b := h.saverBootFor(saverReq("GET", "/"+c.page, person), &d)
		if b.Jump != c.want {
			t.Errorf("%s: Rücksprung %d, want %d", c.name, b.Jump, c.want)
		}
		if b.On && b.Idle != min(600, c.logout*60) {
			t.Errorf("%s: Wartezeit %d verändert", c.name, b.Idle)
		}
	}
}

// Zwischenspeicher: 60 s, leeren mit clear(); ohne Datenbank und ohne gültigen Eintrag bleibt der Schoner aus.
func TestSaverSettingsCache(t *testing.T) {
	var c saverSettingsCache
	if _, ok := c.get(); ok {
		t.Fatal("leerer Zwischenspeicher meldet einen Wert")
	}
	c.set(saverSettings{On: true, IdleMin: 7})
	if s, ok := c.get(); !ok || !s.On || s.IdleMin != 7 {
		t.Fatalf("set/get: %+v %v", s, ok)
	}
	c.mu.Lock()
	c.exp = time.Now().Add(-time.Second)
	c.mu.Unlock()
	if _, ok := c.get(); ok {
		t.Fatal("abgelaufener Eintrag gilt noch")
	}
	c.set(saverSettings{On: true})
	c.clear()
	if _, ok := c.get(); ok {
		t.Fatal("clear() leert nicht")
	}
	h := &Handler{}
	if s := h.currentSaverSettings(context.Background()); s.On {
		t.Fatal("ohne Datenbank: Schoner an")
	}
}

// Ein Leser, der vor dem Speichern gelesen hat, schreibt den alten Stand nach set(next) nicht zurück
// (erzwungene Reihenfolge: Lesen beginnt → Speichern legt den neuen Stand ab → Leser liefert den alten).
func TestSaverSettingsCacheStaleReader(t *testing.T) {
	var c saverSettingsCache
	gen := c.begin()
	c.set(saverSettings{On: true, IdleMin: 15})
	c.putIf(gen, saverSettings{IdleMin: 10}, saverCacheTTL)
	if s, ok := c.get(); !ok || !s.On || s.IdleMin != 15 {
		t.Fatalf("alter Stand hat den neuen überschrieben: %+v %v", s, ok)
	}
	// clear() zählt ebenso: ein Leser von vorher legt nichts ab
	gen = c.begin()
	c.clear()
	c.putIf(gen, saverSettings{IdleMin: 10}, saverCacheTTL)
	if _, ok := c.get(); ok {
		t.Fatal("Leser von vor clear() hat abgelegt")
	}
	// ohne Änderung dazwischen legt der Leser ab
	gen = c.begin()
	c.putIf(gen, saverSettings{On: true, IdleMin: 20}, saverCacheTTL)
	if s, ok := c.get(); !ok || s.IdleMin != 20 {
		t.Fatalf("Leser ohne Änderung dazwischen: %+v %v", s, ok)
	}
	// über currentSaverSettings: das Speichern geschieht während des Lesens
	h := &Handler{}
	h.saverReadFn = func(context.Context) (saverSettings, error) {
		h.saverCache.set(saverSettings{On: true, IdleMin: 30})
		return saverSettings{IdleMin: 10}, nil
	}
	if s := h.currentSaverSettings(context.Background()); s.IdleMin != 10 {
		t.Fatalf("Leser liefert seinen eigenen Stand nicht: %+v", s)
	}
	if s, ok := h.saverCache.get(); !ok || !s.On || s.IdleMin != 30 {
		t.Fatalf("currentSaverSettings hat den alten Stand abgelegt: %+v %v", s, ok)
	}
}

// pdh-boot trägt den Eintrag "saver" in beiden Rahmen; ohne Einstellung ist er aus.
func TestSaverBootInPage(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		d := frameTestData(newFrame)
		d.Saver = saverBoot{On: true, Idle: 300, Wake: true, Lock: 3600}
		m := bootBlockRe.FindStringSubmatch(renderFrameForTest(t, "server_config", d))
		if m == nil {
			t.Fatal("Seite ohne pdh-boot")
		}
		var boot struct {
			Saver map[string]any `json:"saver"`
		}
		if err := json.Unmarshal([]byte(m[1]), &boot); err != nil {
			t.Fatalf("pdh-boot: %v", err)
		}
		if boot.Saver["on"] != true || boot.Saver["idle"] != float64(300) || boot.Saver["wake"] != true || boot.Saver["lock"] != float64(3600) {
			t.Errorf("neuer Rahmen %v: saver = %v", newFrame, boot.Saver)
		}
	}
	m := bootBlockRe.FindStringSubmatch(renderFrameForTest(t, "server_config", frameTestData(false)))
	if m == nil || !strings.Contains(m[1], `"saver":{"on":false`) {
		t.Error("ohne Einstellung: saver nicht aus")
	}
}

// Die fünf Wege der Karte: Rechte-Sperre mit system.ui_defaults überall, am Spiegel gesperrt, ohne Recht 403.
func TestSaverAdminRoutesGuarded(t *testing.T) {
	id := "01a18200-0000-7000-8000-0000000000aa"
	paths := []string{"/admin/gestaltung/schoner", "/admin/gestaltung/schoner/profil",
		"/admin/gestaltung/schoner/profil/" + id + "/delete", "/admin/gestaltung/schoner/geraet/" + id,
		"/admin/gestaltung/schoner/geraet/" + id + "/delete"}
	for _, p := range paths {
		_, perm, ref, _, hit := matchGate("POST", p)
		if !hit || perm != permUIDefaults || ref != gateEverywhere {
			t.Errorf("%s: Rechte-Sperre %v %q %q, want %q überall", p, hit, perm, ref, permUIDefaults)
		}
		if mirrorAllowedWrite(p) {
			t.Errorf("%s: am Spiegel erlaubt", p)
		}
	}
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	u := &users.User{ID: "u1", Role: "viewer"}
	for _, fn := range []http.HandlerFunc{h.SaverSettingsSave, h.SaverProfileSave, h.SaverProfileDelete, h.SaverDeviceAdminSave, h.SaverDeviceAdminDelete} {
		rec := httptest.NewRecorder()
		fn(rec, saverReq("POST", "/admin/gestaltung/schoner", u))
		if rec.Code != http.StatusForbidden {
			t.Errorf("ohne Recht: HTTP %d, want 403", rec.Code)
		}
	}
}

// Karte auf der Gestaltungsseite: Einstellung, Profile (Vorgabe ohne Abteilungsfeld und ohne Löschen), Geräte;
// nur Werte aus tokens.css.
func TestSaverCardRenders(t *testing.T) {
	d := UICatalogData{BaseData: frameTestData(false).BaseData}
	d.SaverCard = saverCardData{CanEdit: true,
		Settings: saverSettings{On: true, IdleMin: 15, LockMin: 60, PassHours: 12, Wake: true, JumpMin: 5},
		Profiles: []saverProfile{{ID: "p-def", Name: "Allgemein", IsDefault: true, Devices: 2},
			{ID: "p-h2", Name: "Halle 2", DepartmentID: "d1", DepartmentName: "Halle", Devices: 1}},
		Departments: []saverDeptOption{{ID: "d1", Name: "Halle"}, {ID: "d2", Name: "Lager"}},
		Devices:     []saverDeviceRow{{ID: "dev1", Name: "PC Meisterbüro", ProfileID: "p-h2", LastSeen: "05.12.2026 08:00"}, {ID: "dev2", Name: "PC Lager", ProfileID: "p-def"}},
	}
	out := renderPage(t, loadTestTemplates(t), "ui_catalog", d)
	card := between(out, `<section class="card" id="schoner"`, `</section>`)
	if card == "" {
		t.Fatal("Karte „Bildschirmschoner“ fehlt")
	}
	for _, want := range []string{`action="/admin/gestaltung/schoner"`, `name="on" value="1" checked`, `name="idle_minutes" value="15"`, `name="jump_minutes" value="5" min="0" max="119"`,
		`min="1" max="120"`, `name="lock_minutes"`, `min="5" max="480"`, `name="pass_hours"`, `min="1" max="24"`, `name="wake" value="1" checked`,
		`action="/admin/gestaltung/schoner/profil"`, "Halle 2", "Allgemein", "ohne Abteilung: zeigt nur Folien ohne Daten",
		`action="/admin/gestaltung/schoner/profil/p-h2/delete"`, `action="/admin/gestaltung/schoner/geraet/dev1"`,
		`action="/admin/gestaltung/schoner/geraet/dev1/delete"`, "PC Meisterbüro", "05.12.2026 08:00", `value="p-h2" selected`} {
		if !strings.Contains(card, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	// Vorgabe: kein Löschknopf, kein Abteilungsfeld
	if strings.Contains(card, `action="/admin/gestaltung/schoner/profil/p-def/delete"`) {
		t.Error("Vorgabe-Profil hat einen Löschknopf")
	}
	def := between(card, `data-saver-profile="p-def"`, `</form>`)
	if def == "" || strings.Contains(def, `name="department_id"`) {
		t.Errorf("Vorgabe-Profil mit Abteilungsfeld oder ohne Formular: %q", def)
	}
	if !strings.Contains(between(card, `data-saver-profile="p-h2"`, `</form>`), `name="department_id"`) {
		t.Error("Profil ohne Abteilungsfeld")
	}
	// jedes Formular sperrt seinen Knopf, solange die Antwort aussteht (kein doppeltes Anlegen per Doppelklick)
	if n, m := strings.Count(card, "hx-post="), strings.Count(card, `hx-disabled-elt="find button"`); n == 0 || n != m {
		t.Errorf("Formulare %d, davon mit hx-disabled-elt %d", n, m)
	}
	if strings.Contains(out, "ZgotmplZ") {
		t.Error("Angabe von html/template verworfen (ZgotmplZ)")
	}
	// Ohne Recht überall: nur lesen
	d.SaverCard.CanEdit = false
	ro := between(renderPage(t, loadTestTemplates(t), "ui_catalog", d), `<section class="card" id="schoner"`, `</section>`)
	if strings.Contains(ro, "<form") || !strings.Contains(ro, "für alle Abteilungen") {
		t.Error("ohne Recht überall: Formulare sichtbar oder Hinweis fehlt")
	}
}
