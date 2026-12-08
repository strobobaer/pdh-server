//go:build integration

package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// mustUser: Benutzer aus der Prüfdatenbank für withUser.
func mustUser(e *atEnv, h *Handler, uid string) *users.User {
	e.t.Helper()
	u, err := h.users.GetByID(e.ctx, uid)
	e.must(err)
	return u
}

func TestSaverDeviceAssign(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sdAdm", "admin", false)
	d, fremd := e.dept("SDDept"), e.dept("SDFremd")
	mine, err := h.createSaverProfile(e.ctx, "SD mein "+e.sfx, d, admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "SD fremd "+e.sfx, fremd, admin)
	e.must(err)
	ohne, err := h.createSaverProfile(e.ctx, "SD ohne "+e.sfx, "", admin)
	e.must(err)
	for _, p := range []saverProfile{mine, other, ohne} {
		p := p
		t.Cleanup(func() {
			e.exec(`DELETE FROM screensaver_devices WHERE profile_id = $1::uuid`, p.ID)
			_ = h.deleteSaverProfile(context.Background(), p.ID, admin)
		})
	}
	meister := e.user("sdMeister", "viewer", false)
	e.grant(meister, "screensaver.assign", d, true)
	e.warm()
	mu, _ := h.users.GetByID(e.ctx, meister)
	save := func(profile, addr string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/schoner/geraet", strings.NewReader(url.Values{"profile_id": {profile}, "name": {"PC Meisterbüro"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		h.SaverDeviceSave(w, withUser(r, mu))
		return w
	}
	w := save(mine.ID, "10.20.30.5:5000")
	c := cookieOf(w, "pdh_saver_device")
	if w.Code >= 400 || c == nil || !c.HttpOnly || c.Path != "/schoner" || c.MaxAge < 399*24*3600 {
		t.Fatalf("Zuordnen: %d Cookie %+v", w.Code, c)
	}
	parts := strings.SplitN(c.Value, ".", 2)
	sum := sha256.Sum256([]byte(parts[1]))
	if n := mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE id = $1::uuid AND profile_id = $2::uuid AND secret_hash = $3 AND created_by = $4::uuid`,
		parts[0], mine.ID, hex.EncodeToString(sum[:]), meister); n != 1 {
		t.Fatal("Geräteeintrag fehlt oder Geheimnis im Klartext")
	}
	if w := save(mine.ID, "192.0.2.1:5000"); w.Code != http.StatusForbidden {
		t.Fatalf("von außen: %d, want 403", w.Code)
	}
	if w := save(other.ID, "10.20.30.5:5000"); w.Code != http.StatusForbidden {
		t.Fatalf("Profil fremder Abteilung: %d, want 403", w.Code)
	}
	if w := save(ohne.ID, "10.20.30.5:5000"); w.Code != http.StatusForbidden {
		t.Fatalf("Profil ohne Abteilung ohne Recht überall: %d, want 403", w.Code)
	}
	// Das Geräte-Cookie wählt das Profil, gibt aber keine Sitzung (saverHTTP: Anfrage aus dem Firmennetz mit Cookies)
	r := saverHTTP("GET", "/tickets", "", c)
	if h.sessionUser(r) != nil {
		t.Fatal("Geräte-Cookie als Anmeldung angenommen")
	}
	if p, dev := h.saverProfileFor(saverHTTP("GET", "/schoner/slides.json", "", c)); p.ID != mine.ID || dev != parts[0] {
		t.Fatalf("Profil über Cookie: %s/%s", p.ID, dev)
	}
}

// Fremd und unbekannt gleich beantwortet, kein Cookie und kein Gerät bei einer Ablehnung, ohne Recht 403,
// ein vorhandenes Geräte-Cookie wird umgehängt (Kennung und Geheimnis bleiben), nie ein Sitzungs-Cookie.
func TestSaverDeviceAssignRefusalsAndRehang(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sdrAdm", "admin", false)
	d, fremd := e.dept("SDRDept"), e.dept("SDRFremd")
	unter := e.id(`INSERT INTO departments (name, parent_id) VALUES ($1, $2::uuid) RETURNING id::text`, "SDRUnter"+e.sfx, d)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM departments WHERE id = $1::uuid`, unter) })
	mine, err := h.createSaverProfile(e.ctx, "SDR mein "+e.sfx, d, admin)
	e.must(err)
	sub, err := h.createSaverProfile(e.ctx, "SDR unter "+e.sfx, unter, admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "SDR fremd "+e.sfx, fremd, admin)
	e.must(err)
	for _, p := range []saverProfile{mine, sub, other} {
		p := p
		t.Cleanup(func() {
			e.exec(`DELETE FROM screensaver_devices WHERE profile_id = $1::uuid`, p.ID)
			_ = h.deleteSaverProfile(context.Background(), p.ID, admin)
		})
	}
	meister := e.user("sdrMeister", "viewer", false)
	e.grant(meister, "screensaver.assign", d, true)
	ohneRecht := e.user("sdrOhne", "viewer", false)
	e.warm()
	save := func(uid, profile, name string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/schoner/geraet", strings.NewReader(url.Values{"profile_id": {profile}, "name": {name}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "10.20.30.5:5000" // innen
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.SaverDeviceSave(w, withUser(r, mustUser(e, h, uid)))
		return w
	}
	devices := func() int {
		return mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE created_by = $1::uuid`, meister)
	}
	// fremd und unbekannt: dieselbe Antwort, kein Cookie, kein Gerät
	wf := save(meister, other.ID, "PC")
	wu := save(meister, "01a18200-0000-7000-8000-00000000dead", "PC")
	if wf.Code != http.StatusForbidden || wu.Code != http.StatusForbidden || wf.Body.String() != wu.Body.String() ||
		wf.Header().Get("X-PDH-Error") != wu.Header().Get("X-PDH-Error") {
		t.Fatalf("fremd %d %q / unbekannt %d %q", wf.Code, wf.Body, wu.Code, wu.Body)
	}
	if strings.Contains(wf.Body.String(), other.Name) {
		t.Fatal("Antwort nennt das fremde Profil")
	}
	for _, w := range []*httptest.ResponseRecorder{wf, wu} {
		if len(w.Result().Cookies()) != 0 {
			t.Fatalf("Ablehnung setzt Cookies: %v", w.Result().Cookies())
		}
	}
	if devices() != 0 {
		t.Fatal("Ablehnung hat ein Gerät angelegt")
	}
	// ohne Recht: 403
	if w := save(ohneRecht, mine.ID, "PC"); w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d, want 403", w.Code)
	}
	// leerer Name: 400, nichts angelegt
	if w := save(meister, mine.ID, "  "); w.Code != http.StatusBadRequest || devices() != 0 {
		t.Fatalf("leerer Name: %d", w.Code)
	}
	// erstes Zuordnen, dann Umhängen auf ein Profil der Unterabteilung mit neuem Namen
	w := save(meister, mine.ID, "PC Halle")
	c := cookieOf(w, saverDeviceCookie)
	if w.Code >= 400 || c == nil {
		t.Fatalf("Zuordnen: %d", w.Code)
	}
	for _, k := range w.Result().Cookies() {
		if k.Name != saverDeviceCookie {
			t.Fatalf("Zuordnen setzt fremdes Cookie %s", k.Name)
		}
	}
	if strings.Contains(w.Body.String(), c.Value) || strings.Contains(w.Header().Get("Location"), c.Value) ||
		strings.Contains(w.Header().Get("HX-Redirect"), c.Value) {
		t.Fatal("Geheimnis in Antwort oder Adresse")
	}
	w2 := save(meister, sub.ID, "PC Halle 2", c)
	c2 := cookieOf(w2, saverDeviceCookie)
	if w2.Code >= 400 || c2 == nil || c2.Value != c.Value {
		t.Fatalf("Umhängen: %d %+v", w2.Code, c2)
	}
	id := strings.SplitN(c.Value, ".", 2)[0]
	if n := mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE id = $1::uuid AND profile_id = $2::uuid AND name = 'PC Halle 2'`, id, sub.ID); n != 1 || devices() != 1 {
		t.Fatalf("umgehängt %d, Geräte %d", n, devices())
	}
	if n := mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid`, id); n != 2 {
		t.Errorf("Verlauf: %d Einträge, want 2", n)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid`, id)
	})
	// Umhängen auf ein fremdes Profil: abgelehnt, das Gerät bleibt, wie es ist
	if w := save(meister, other.ID, "PC weg", c); w.Code != http.StatusForbidden {
		t.Fatalf("Umhängen fremd: %d", w.Code)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE id = $1::uuid AND profile_id = $2::uuid`, id, sub.ID); n != 1 {
		t.Fatal("Gerät nach Ablehnung verändert")
	}
	// ein Cookie mit falschem Geheimnis: neues Gerät statt Umhängen eines fremden
	bad := &http.Cookie{Name: saverDeviceCookie, Value: id + ".AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	w3 := save(meister, mine.ID, "PC anders", bad)
	if c3 := cookieOf(w3, saverDeviceCookie); w3.Code >= 400 || c3 == nil || strings.HasPrefix(c3.Value, id+".") || devices() != 2 {
		t.Fatalf("falsches Geheimnis: %d, Geräte %d", w3.Code, devices())
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_devices WHERE id = $1::uuid AND profile_id = $2::uuid`, id, sub.ID); n != 1 {
		t.Fatal("fremdes Gerät über falsches Geheimnis umgehängt")
	}
	// Recht am Profil: Abteilung samt Unterabteilung, nie fremd (recordDeptQuery für screensaver_profile)
	req := withUser(httptest.NewRequest("GET", "/schoner/geraet", nil), mustUser(e, h, meister))
	if !h.hasPermRec(req, permSaverAssign, "screensaver_profile", mine.ID) || !h.hasPermRec(req, permSaverAssign, "screensaver_profile", sub.ID) ||
		h.hasPermRec(req, permSaverAssign, "screensaver_profile", other.ID) {
		t.Fatal("hasPermRec screensaver_profile")
	}
}

// GET /schoner/geraet: ohne Recht 403 (kein leeres Formular); die Auswahl zeigt nur Profile, die die Person zuordnen
// darf – Profile ohne Abteilung (auch die Vorgabe) nur mit dem Recht überall.
func TestSaverDevicePageRights(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sdpAdm", "admin", false)
	d, fremd := e.dept("SDPDept"), e.dept("SDPFremd")
	mine, err := h.createSaverProfile(e.ctx, "SDP mein "+e.sfx, d, admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "SDP fremd "+e.sfx, fremd, admin)
	e.must(err)
	ohne, err := h.createSaverProfile(e.ctx, "SDP ohne "+e.sfx, "", admin)
	e.must(err)
	for _, p := range []saverProfile{mine, other, ohne} {
		p := p
		t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	}
	meister := e.user("sdpMeister", "viewer", false)
	e.grant(meister, "screensaver.assign", d, true)
	ueberall := e.user("sdpUeberall", "viewer", false)
	e.grant(ueberall, "screensaver.assign", "", true)
	ohneRecht := e.user("sdpOhne", "viewer", false)
	e.warm()

	w := httptest.NewRecorder()
	h.SaverDevicePage(w, withUser(saverHTTP("GET", "/schoner/geraet", ""), mustUser(e, h, ohneRecht)))
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "<form") {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
	names := func(uid string) map[string]bool {
		var dd SaverDeviceData
		h.fillSaverDevice(withUser(saverHTTP("GET", "/schoner/geraet", ""), mustUser(e, h, uid)), &dd)
		if dd.LoadErr || !dd.Inside {
			t.Fatalf("Seite: %+v", dd)
		}
		out := map[string]bool{}
		for _, p := range dd.Profiles {
			out[p.ID] = true
		}
		return out
	}
	m := names(meister)
	if !m[mine.ID] || m[other.ID] || m[ohne.ID] {
		t.Errorf("Meister sieht %v", m)
	}
	def, err := h.defaultSaverProfile(e.ctx)
	e.must(err)
	if m[def.ID] {
		t.Error("Meister sieht die Vorgabe (ohne Abteilung)")
	}
	a := names(ueberall)
	if !a[mine.ID] || !a[other.ID] || !a[ohne.ID] || !a[def.ID] {
		t.Errorf("Recht überall sieht %v", a)
	}
	// von außen: kein Formular
	var dd SaverDeviceData
	r := withUser(saverHTTP("GET", "/schoner/geraet", ""), mustUser(e, h, meister))
	r.RemoteAddr = "192.0.2.1:5000"
	h.fillSaverDevice(r, &dd)
	if dd.Inside {
		t.Error("von außen als Firmennetz gewertet")
	}
}

// W1 (Korrekturrunde 1): Umhängen eines schon zugeordneten Browsers verlangt das Recht auch am bisherigen Profil.
// Fremd → 403 mit eigenem Satz, nichts geändert, kein Verlauf, kein Cookie; Recht an beiden oder überall → geht.
// Die Seite zeigt dann kein Formular und keine Namen des fremden Profils oder Geräts.
func TestSaverDeviceRehangNeedsOldProfile(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sdwAdm", "admin", false)
	// Werk mit zwei Abteilungen: je Person und Recht gibt es genau eine Abteilung (user_permissions), „Recht an
	// beiden Profilen“ ist deshalb das Recht im Werk samt Unterabteilungen
	werk, d, fremd := e.dept("SDWWerk"), e.dept("SDWDept"), e.dept("SDWFremd")
	e.exec(`UPDATE departments SET parent_id = $1::uuid WHERE id IN ($2::uuid, $3::uuid)`, werk, d, fremd)
	mine, err := h.createSaverProfile(e.ctx, "SDW mein "+e.sfx, d, admin)
	e.must(err)
	other, err := h.createSaverProfile(e.ctx, "SDW fremd "+e.sfx, fremd, admin)
	e.must(err)
	for _, p := range []saverProfile{mine, other} {
		p := p
		t.Cleanup(func() {
			e.exec(`DELETE FROM screensaver_devices WHERE profile_id = $1::uuid`, p.ID)
			_ = h.deleteSaverProfile(context.Background(), p.ID, admin)
		})
	}
	meister := e.user("sdwMeister", "viewer", false)
	e.grant(meister, "screensaver.assign", d, true)
	beide := e.user("sdwBeide", "viewer", false)
	e.grant(beide, "screensaver.assign", werk, true)
	ueberall := e.user("sdwUeberall", "viewer", false)
	e.grant(ueberall, "screensaver.assign", "", true)
	e.warm()

	secret := "Fremd" + strings.Repeat("x", 40)
	devName := "PC Fremdhalle " + e.sfx
	dev := e.id(`INSERT INTO screensaver_devices (profile_id, name, secret_hash) VALUES ($1::uuid, $2, $3) RETURNING id::text`,
		other.ID, devName, saverDeviceHash(secret))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid`, dev)
	})
	cookie := &http.Cookie{Name: saverDeviceCookie, Value: dev + "." + secret}
	save := func(uid, profile string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/schoner/geraet", strings.NewReader(url.Values{"profile_id": {profile}, "name": {"PC neu"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "10.20.30.5:5000"
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.SaverDeviceSave(w, withUser(r, mustUser(e, h, uid)))
		return w
	}
	state := func() string {
		return e.id(`SELECT profile_id::text || '|' || name FROM screensaver_devices WHERE id = $1::uuid`, dev)
	}
	history := func() int {
		return mustInt(e, `SELECT count(*) FROM record_history WHERE ref_type = 'screensaver_device' AND ref_id = $1::uuid`, dev)
	}

	// Meister: Recht nur am Ziel → 403, nichts geändert
	before := state()
	w := save(meister, mine.ID)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "umhängen kann nur, wer dort zuordnen darf") {
		t.Fatalf("Umhängen von fremdem Profil: %d %q", w.Code, w.Body)
	}
	for _, s := range []string{other.Name, devName} {
		if strings.Contains(w.Body.String(), s) || strings.Contains(w.Header().Get("X-PDH-Error"), s) {
			t.Errorf("Antwort nennt %q", s)
		}
	}
	if state() != before || history() != 0 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("nach Ablehnung: %s (vorher %s), Verlauf %d, Cookies %v", state(), before, history(), w.Result().Cookies())
	}

	// Seite für den Meister: kein Formular, keine fremden Namen, Hinweis
	dd := SaverDeviceData{BaseData: frameTestData(false).BaseData}
	h.fillSaverDevice(withUser(saverHTTP("GET", "/schoner/geraet", "", cookie), mustUser(e, h, meister)), &dd)
	if !dd.Assigned || !dd.CurrentForeign || dd.DeviceName != "" || dd.CurrentName != "" {
		t.Fatalf("Seite: %+v", dd)
	}
	out := renderFrameForTest(t, "saver_device", dd)
	if strings.Contains(out, `action="/schoner/geraet"`) || strings.Contains(out, other.Name) || strings.Contains(out, devName) ||
		!strings.Contains(out, "umhängen kann nur, wer dort zuordnen darf") {
		t.Error("Seite bei fremdem Profil: Formular oder fremde Namen sichtbar, Hinweis fehlt")
	}

	// Recht an beiden Profilen → geht
	if w := save(beide, mine.ID); w.Code >= 400 || !strings.HasPrefix(state(), mine.ID+"|") {
		t.Fatalf("Recht an beiden: %d %s", w.Code, state())
	}
	if c := cookieOf(save(beide, mine.ID), saverDeviceCookie); c == nil || c.Value != cookie.Value {
		t.Fatal("Umhängen ändert das Geheimnis")
	}
	// zurück auf fremd, dann mit dem Recht überall → geht
	e.exec(`UPDATE screensaver_devices SET profile_id = $2::uuid WHERE id = $1::uuid`, dev, other.ID)
	if w := save(ueberall, mine.ID); w.Code >= 400 || !strings.HasPrefix(state(), mine.ID+"|") {
		t.Fatalf("Recht überall: %d %s", w.Code, state())
	}
}
