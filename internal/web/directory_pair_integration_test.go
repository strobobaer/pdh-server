//go:build integration

// Kopplung mit domainctl und Ausfallwarnung (0.82.473, Plan 2026-12-28-domainctl-kopplung.md).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Directory ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/tickets"
)

const pairPrint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// resetCoupling stellt „nicht gekoppelt, Vorgabezeiten“ her und räumt danach auf.
func resetCoupling(t *testing.T, e *atEnv) {
	t.Helper()
	clean := func() {
		bg := context.Background()
		for _, q := range []string{
			`UPDATE directory_coupling SET coupled_at = NULL, device = '', peer_key_enc = '', old_key_sha256 = '', old_key_until = NULL,
				last_alive = NULL, silent_seconds = 0, warned_at = NULL, ticket_at = NULL, ticket_id = NULL`,
			`DELETE FROM directory_devices`,
			`DELETE FROM app_settings WHERE key IN ('directory.enabled', 'directory.key_sha256', 'directory.key_created', 'directory.warn_minutes', 'directory.ticket_minutes')`,
			`DELETE FROM tickets WHERE tags @> '["domainctl-ausfall"]'`,
		} {
			if _, err := e.pool.Exec(bg, q); err != nil {
				t.Errorf("aufräumen: %v", err)
			}
		}
	}
	clean()
	t.Cleanup(clean)
}

// newPairEnv: Schnittstelle aus, nicht gekoppelt – wie ab Werk.
func newPairEnv(t *testing.T) *dirEnv {
	e := newDirEnv(t)
	resetCoupling(t, e.atEnv)
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	e.h.dir.certFn = func(context.Context, int, string) (string, error) { return pairPrint, nil }
	e.h.dir.noteFn = func(string) {}
	return e
}

func pairBody(print string, confirmed bool) string {
	return fmt.Sprintf(`{"schnittstelle":1,"geraet":"geraet-a","abdruck":"%s","name":"192.168.7.20","port":443,"zufall":"x","bestaetigt":%t}`, print, confirmed)
}

// proved: Anfrage mit Beweis; prüft bei 200 den Beweis der Antwort.
func (e *dirEnv) proved(path, secret, body string) (int, map[string]any) {
	e.t.Helper()
	w := e.do(dirCall{method: "POST", path: path, body: body, header: map[string]string{directoryProofHeader: directoryProofRequest(secret, path, []byte(body))}})
	if w.Code == http.StatusOK && w.Header().Get(directoryProofHeader) != directoryProofResponse(secret, path, []byte(body), w.Body.Bytes()) {
		e.t.Errorf("%s: Beweis der Antwort falsch", path)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		e.t.Errorf("%s: Cache-Control fehlt", path)
	}
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (e *dirEnv) want(what string, code int, out map[string]any, wantCode int, field string) {
	e.t.Helper()
	got, _ := out["feld"].(string)
	if code != wantCode || got != field {
		e.t.Errorf("%s: %d %v, soll %d %q", what, code, out, wantCode, field)
	}
}

func (e *dirEnv) pair() string {
	e.t.Helper()
	e.h.dir.open("ACDEFHJKMNPQRTUV", time.Now())
	code, out := e.proved("/kopplung", "ACDEFHJKMNPQRTUV", pairBody(pairPrint, false))
	key, _ := out["schluessel"].(string)
	if code != http.StatusOK || !strings.HasPrefix(key, "pdhd_") {
		e.t.Fatalf("koppeln: %d %v", code, out)
	}
	e.key = key
	return key
}

func TestDirectoryPairing(t *testing.T) {
	e := newPairEnv(t)
	const code = "ACDEFHJKMNPQRTUV"
	hand, err := e.h.directoryNewKey(e.ctx) // ein Schlüssel von Hand zählt nicht als gekoppelt
	e.must(err)

	c, out := e.proved("/kopplung", code, pairBody(pairPrint, false))
	e.want("kein Fenster", c, out, 404, "")
	c, out = e.proved("/kopplung/zertifikat", directoryKeyHash(hand), pairBody(pairPrint, false))
	e.want("Zertifikat ohne Kopplung", c, out, 404, "")

	e.h.dir.open(code, time.Now())
	if w := e.do(dirCall{method: "POST", path: "/kopplung", body: pairBody(pairPrint, false), remote: "203.0.113.9:4000",
		header: map[string]string{directoryProofHeader: directoryProofRequest(code, "/kopplung", []byte(pairBody(pairPrint, false)))}}); w.Code != 404 {
		t.Errorf("aus dem Internet: %d", w.Code)
	}
	e.h.mirror.On = true
	c, out = e.proved("/kopplung", code, pairBody(pairPrint, false))
	e.want("Spiegel", c, out, 503, "")
	e.h.mirror.On = false

	c, out = e.proved("/kopplung", code, pairBody(strings.Repeat("b", 64), true))
	e.want("fremdes Zertifikat, auch bestätigt", c, out, 409, "abdruck")

	// eigenes Zertifikat nicht feststellbar: erst „unklar“, dann nach Bestätigung der Schlüssel
	e.h.dir.certFn = func(context.Context, int, string) (string, error) { return "", errors.New("zu") }
	if c, out = e.proved("/kopplung", code, pairBody(pairPrint, false)); c != 200 || out["unklar"] != true || out["schluessel"] != nil {
		t.Fatalf("unklar: %d %v", c, out)
	}
	c, out = e.proved("/kopplung", code, pairBody(pairPrint, true))
	key, _ := out["schluessel"].(string)
	if c != 200 || key == "" {
		t.Fatalf("bestätigt: %d %v", c, out)
	}
	if !e.h.directoryOn(e.ctx) {
		t.Error("Schnittstelle nach dem Koppeln aus")
	}
	if w := e.do(dirCall{method: "GET", path: "/stand", key: hand}); w.Code != 401 {
		t.Errorf("alter Schlüssel: %d", w.Code)
	}
	if w := e.do(dirCall{method: "GET", path: "/stand", key: key}); w.Code != 200 {
		t.Errorf("neuer Schlüssel: %d", w.Code)
	}
	c, out = e.proved("/kopplung", code, pairBody(pairPrint, false))
	e.want("schon gekoppelt", c, out, 409, "kopplung")
	if _, err := e.h.directoryNewKey(e.ctx); !errors.Is(err, errDirectoryCoupled) {
		t.Errorf("Schlüssel von Hand trotz Kopplung: %v", err)
	}
	if n := e.id(`SELECT count(*)::text FROM app_settings WHERE value LIKE '%' || $1 || '%'`, key); n != "0" {
		t.Error("Schlüssel steht im Klartext in der Datenbank")
	}

	// Zertifikat später: Geheimnis ist die Prüfsumme des Schlüssels
	hash := directoryKeyHash(key)
	if c, out = e.proved("/kopplung/zertifikat", hash, pairBody(pairPrint, false)); c != 200 || out["unklar"] != true {
		t.Errorf("Zertifikat unklar: %d %v", c, out)
	}
	e.h.dir.certFn = func(context.Context, int, string) (string, error) { return pairPrint, nil }
	if c, out = e.proved("/kopplung/zertifikat", hash, pairBody(pairPrint, false)); c != 200 || len(out) != 0 {
		t.Errorf("Zertifikat gleich: %d %v", c, out)
	}
	c, out = e.proved("/kopplung/zertifikat", hash, pairBody(strings.Repeat("b", 64), false))
	e.want("Zertifikat anders", c, out, 409, "abdruck")
	c, out = e.proved("/kopplung/zertifikat", "falsch", pairBody(pairPrint, false))
	e.want("Zertifikat, Beweis falsch", c, out, 403, "")
}

func TestDirectoryPairingFails(t *testing.T) {
	e := newPairEnv(t)
	e.h.dir.open("ACDEFHJKMNPQRTUV", time.Now())
	for range directoryPairFails {
		c, out := e.proved("/kopplung", "FALSCH", pairBody(pairPrint, false))
		e.want("falscher Beweis", c, out, 403, "")
	}
	c, out := e.proved("/kopplung", "ACDEFHJKMNPQRTUV", pairBody(pairPrint, false))
	e.want("Fenster nach 5 Fehlversuchen", c, out, 404, "")
	// die Bremse zählt mit
	for range senderMaxFails {
		e.h.dir.open("ACDEFHJKMNPQRTUV", time.Now())
		e.proved("/kopplung", "FALSCH", pairBody(pairPrint, false))
	}
	c, out = e.proved("/kopplung", "ACDEFHJKMNPQRTUV", pairBody(pairPrint, false))
	e.want("Bremse", c, out, 429, "")
}

func TestDirectoryDevicesAndRelease(t *testing.T) {
	e := newPairEnv(t)
	list := `{"schluessel":"dclb_geheim","geraete":[{"name":"geraet-a","adresse":"https://10.20.30.5:8080/pdh/lebt","abdruck":"` + pairPrint + `"}]}`
	hand, err := e.h.directoryNewKey(e.ctx)
	e.must(err)
	e.must(e.h.setUpdateSetting(e.ctx, keyDirectoryOn, "1"))
	e.key = hand
	c, out := e.call("PUT", "/geraete", list, "")
	e.want("Geräte ohne Kopplung", c, out, 409, "kopplung")

	key := e.pair()
	if c, out = e.call("PUT", "/geraete", list, ""); c != 204 {
		t.Fatalf("Geräte: %d %v", c, out)
	}
	st, err := e.h.directoryCoupling(e.ctx, e.pool)
	e.must(err)
	if strings.Contains(st.PeerEnc, "geheim") || st.PeerEnc == "" {
		t.Error("Geräteschlüssel nicht verschlüsselt")
	}
	c, out = e.call("PUT", "/geraete", strings.Replace(list, "10.20.30.5", "8.8.8.8", 1), "")
	e.want("öffentliche Adresse", c, out, 422, "adresse")

	// das PDH löst nie, bevor domainctl gefragt hat, und nie ohne Bestätigung im PDH
	if c, out = e.call("POST", "/kopplung/loesen", `{"rest":118}`, ""); c != 202 || out["geloest"] != false {
		t.Fatalf("ohne Bestätigung: %d %v", c, out)
	}
	if left := secondsLeft(e.h.dir.wantUntil, time.Now()); left < 110 || left > 118 {
		t.Errorf("Restzeit %d", left)
	}
	e.h.dir.releaseUntil = time.Now().Add(-time.Second)
	if c, _ = e.call("POST", "/kopplung/loesen", `{"rest":100}`, ""); c != 202 {
		t.Errorf("abgelaufene Bestätigung: %d", c)
	}
	e.h.dir.releaseUntil = time.Now().Add(directoryPairFor)
	for range 2 { // die zweite Anfrage bekommt die verlorene Antwort noch einmal
		if c, out = e.call("POST", "/kopplung/loesen", `{"rest":90}`, ""); c != 200 || out["geloest"] != true {
			t.Fatalf("lösen: %d %v", c, out)
		}
	}
	if w := e.do(dirCall{method: "GET", path: "/stand", key: key}); w.Code != 401 {
		t.Errorf("gelöster Schlüssel an /stand: %d", w.Code)
	}
	if n := e.id(`SELECT count(*)::text FROM directory_devices`); n != "0" {
		t.Error("Geräteliste noch da")
	}
	e.exec(`UPDATE directory_coupling SET old_key_until = now() - interval '1 second'`)
	if c, _ = e.call("POST", "/kopplung/loesen", `{"rest":90}`, ""); c != 401 {
		t.Errorf("nach 10 Minuten: %d", c)
	}
}

func TestDirectoryOutage(t *testing.T) {
	e := newPairEnv(t)
	var notes []string
	e.h.dir.noteFn = func(s string) { notes = append(notes, s) }
	state := dirOK
	e.h.dir.probeFn = func(_ context.Context, d dirDevice, key string) dirProbeResult {
		if key != "dclb_geheim" {
			t.Errorf("Schlüssel %q", key)
		}
		if d.Name == "geraet-a" {
			return dirProbeResult{State: state, Main: state == dirOK, Domain: true}
		}
		return dirProbeResult{State: dirGone}
	}
	e.pair()
	dev := func(n, ip string) string {
		return `{"name":"` + n + `","adresse":"https://` + ip + `:8080/pdh/lebt","abdruck":"` + pairPrint + `"}`
	}
	if c, out := e.call("PUT", "/geraete", `{"schluessel":"dclb_geheim","geraete":[`+dev("geraet-a", "10.20.30.5")+`,`+dev("geraet-b", "10.20.30.6")+`]}`, ""); c != 204 {
		t.Fatalf("Geräte: %d %v", c, out)
	}
	e.must(e.h.setUpdateSetting(e.ctx, keyDirectoryWarnMin, "10"))
	e.must(e.h.setUpdateSetting(e.ctx, keyDirectoryTicketMin, "20"))
	now := time.Now()
	tick := func(n int) {
		t.Helper()
		for range n {
			now = now.Add(time.Minute)
			e.must(e.h.directoryWatchOnce(e.ctx, now))
		}
	}
	silent := func() string { return e.id(`SELECT silent_seconds::text FROM directory_coupling`) }
	ticketsN := func() string {
		return e.id(`SELECT count(*)::text FROM tickets WHERE tags @> '["domainctl-ausfall"]'`)
	}
	tick(3)
	state = dirGone
	tick(9)
	if silent() != "540" || len(notes) != 0 {
		t.Fatalf("vor der Warnung: %s s, %v", silent(), notes)
	}
	// Das PDH war eine Woche aus: Das zählt nicht.
	now = now.Add(7 * 24 * time.Hour)
	e.h.dir.lastTick = time.Time{}
	tick(1)
	if silent() != "540" {
		t.Fatalf("Auszeit des PDH gezählt: %s", silent())
	}
	// Wartung: Läufe fallen aus und zählen nicht
	e.h.mlock.mu.Lock()
	e.h.mlock.locked = true
	e.h.mlock.mu.Unlock()
	tick(5)
	e.h.mlock.mu.Lock()
	e.h.mlock.locked = false
	e.h.mlock.mu.Unlock()
	tick(1)
	if silent() != "540" {
		t.Fatalf("Wartung gezählt: %s", silent())
	}
	tick(1)
	if len(notes) != 1 || !strings.Contains(notes[0], "beide Geräte") || !strings.Contains(notes[0], "Hauptgerät geraet-a") || ticketsN() != "0" {
		t.Fatalf("Warnung: %v, Tickets %s", notes, ticketsN())
	}
	tick(15)
	if len(notes) != 2 || ticketsN() != "1" {
		t.Fatalf("Ticket: %v, Tickets %s", notes, ticketsN())
	}
	comments := func() string {
		return e.id(`SELECT count(*)::text FROM ticket_comments c JOIN tickets t ON t.id = c.ticket_id WHERE t.tags @> '["domainctl-ausfall"]'`)
	}
	// wieder da: Vermerk am Ticket, es bleibt offen; ein neuer Ausfall legt kein zweites an
	state = dirOK
	tick(1)
	if silent() != "0" || comments() != "1" || len(notes) != 3 || e.id(`SELECT status::text FROM tickets WHERE tags @> '["domainctl-ausfall"]'`) != "open" {
		t.Fatalf("wieder da: %s s, Kommentare %s, %v", silent(), comments(), notes)
	}
	state = dirGone
	tick(25)
	if ticketsN() != "1" || comments() != "2" {
		t.Fatalf("zweiter Ausfall: Tickets %s, Kommentare %s", ticketsN(), comments())
	}
	// von Hand geschlossen: im selben Ausfall kommt trotzdem kein neues
	e.exec(`UPDATE tickets SET status = 'closed' WHERE tags @> '["domainctl-ausfall"]'`)
	tick(5)
	if ticketsN() != "1" {
		t.Fatalf("Ticket nach dem Schließen: %s", ticketsN())
	}
	// eine gültige Anfrage von domainctl ist ein Lebenszeichen
	if c, _ := e.call("GET", "/stand", "", ""); c != 200 {
		t.Fatal("stand")
	}
	tick(1)
	if silent() != "0" {
		t.Fatalf("Anfrage zählt nicht: %s", silent())
	}
	// nach fünf Tagen endet die Kopplung, Benutzer und Verknüpfungen bleiben
	links := e.id(`SELECT count(*)::text FROM directory_links`)
	e.exec(`UPDATE directory_coupling SET silent_seconds = $1, warned_at = now(), ticket_at = now(),
		ticket_id = (SELECT id FROM tickets WHERE tags @> '["domainctl-ausfall"]')`, int(directoryEndAfter/time.Second)-60)
	before := comments()
	tick(1)
	if st, _ := e.h.directoryCoupling(e.ctx, e.pool); st.Coupled() {
		t.Fatal("nach 5 Tagen noch gekoppelt")
	}
	if comments() == before || !strings.Contains(notes[len(notes)-1], "5 Tagen") || links != e.id(`SELECT count(*)::text FROM directory_links`) {
		t.Errorf("Ende: Kommentare %s, %v", comments(), notes)
	}
	if w := e.do(dirCall{method: "GET", path: "/stand", key: e.key}); w.Code != 401 {
		t.Errorf("nach dem Ende: %d", w.Code)
	}
	n := len(notes)
	tick(3)
	if len(notes) != n {
		t.Error("nach dem Ende noch Hinweise")
	}
}

// Ein zweites Gerät antwortet: Das fehlende Hauptgerät wird angezeigt, zählt aber nicht als Stille. Am Spiegel und bei
// ausgeschalteter Schnittstelle fragt das PDH nichts.
func TestDirectoryMainMissingAndQuiet(t *testing.T) {
	e := newPairEnv(t)
	asked, main := 0, true
	e.h.dir.probeFn = func(_ context.Context, d dirDevice, _ string) dirProbeResult {
		asked++
		if main {
			return dirProbeResult{State: dirOK, Main: true}
		}
		return dirProbeResult{State: dirOK}
	}
	e.pair()
	if c, _ := e.call("PUT", "/geraete", `{"schluessel":"dclb_x","geraete":[{"name":"geraet-b","adresse":"https://10.20.30.6:8080/pdh/lebt","abdruck":"`+pairPrint+`"}]}`, ""); c != 204 {
		t.Fatal("Geräte")
	}
	missing := func() bool {
		e.must(e.h.directoryWatchOnce(e.ctx, time.Now()))
		devs, err := e.h.directoryDeviceRows(e.ctx, e.pool)
		e.must(err)
		return directoryMainMissing(devs)
	}
	if missing() {
		t.Error("Hauptgerät da, aber als fehlend gemeldet")
	}
	main = false
	if !missing() || e.id(`SELECT silent_seconds::text FROM directory_coupling`) != "0" {
		t.Error("fehlendes Hauptgerät nicht gemeldet oder als Stille gezählt")
	}
	asked = 0
	e.h.mirror.On = true
	e.must(e.h.directoryWatchOnce(e.ctx, time.Now()))
	e.h.mirror.On = false
	e.must(e.h.setUpdateSetting(e.ctx, keyDirectoryOn, "0"))
	e.must(e.h.directoryWatchOnce(e.ctx, time.Now()))
	if asked != 0 {
		t.Errorf("%d Abfragen am Spiegel oder ausgeschaltet", asked)
	}
}

// Koppeln, lösen und allein löschen: nur Administrator mit Zwei-Faktor, geprüft am Server.
func TestDirectoryPairAdminHurdle(t *testing.T) {
	f := newTFAEnv(t)
	resetCoupling(t, f.atEnv)
	h := f.h
	h.dir.noteFn = func(string) {}
	admin := f.user("koppa", "admin", false)
	plain := f.user("koppb", "admin", false)
	right := f.user("koppc", "viewer", false)
	f.grant(right, permDirectorySync, "", true)
	for _, id := range []string{admin, plain, right} {
		f.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, id, authTestHash("richtig"))
	}
	secret, _ := f.enrol(admin)
	secretC, _ := f.enrol(right)
	name := func(id string) string { return f.id(`SELECT username FROM users WHERE id = $1::uuid`, id) }
	f.warm()
	full := f.session(name(admin), secret)
	noFactor := f.session(name(plain), nil)
	noAdmin := f.session(name(right), secretC)

	post := func(tok *http.Cookie, action string, more ...string) *httptest.ResponseRecorder {
		v := url.Values{"action": {action}}
		for i := 0; i+1 < len(more); i += 2 {
			v.Set(more[i], more[i+1])
		}
		return f.asUser(h.DirectoryAdminSave, "/admin/domainctl", v, tok)
	}
	page := func(tok *http.Cookie) string { return f.asUser(h.DirectoryAdminPage, "/admin/domainctl", nil, tok).Body.String() }

	for who, tok := range map[string]*http.Cookie{"Administrator ohne Zwei-Faktor": noFactor, "Recht ohne Administrator": noAdmin} {
		for _, a := range []string{"pair", "release", "drop"} {
			if w := post(tok, a); w.Code != http.StatusForbidden {
				t.Errorf("%s, %s: %d", who, a, w.Code)
			}
		}
	}
	if c, _ := h.dir.window(time.Now()); c != "" {
		t.Fatal("Fenster trotz Ablehnung offen")
	}
	if w := post(full, "pair"); w.Code != http.StatusSeeOther {
		t.Fatalf("aktivieren: %d %s", w.Code, w.Body.String())
	}
	code, _ := h.dir.window(time.Now())
	if code == "" || !strings.Contains(page(full), directoryCodeShow(code)) {
		t.Fatal("Code nicht auf der Seite")
	}
	if strings.Contains(page(noAdmin), directoryCodeShow(code)) || strings.Contains(page(noFactor), directoryCodeShow(code)) {
		t.Error("Code für andere sichtbar")
	}
	if w := f.asUser(h.DirectoryAdminState, "/admin/domainctl/stand", nil, full); w.Code != 200 || strings.Contains(w.Body.String(), code) {
		t.Errorf("Stand: %d %s", w.Code, w.Body.String())
	}
	post(noAdmin, "pair-cancel") // abbrechen schließt nur und darf jeder mit dem Recht der Seite
	if c, _ := h.dir.window(time.Now()); c != "" {
		t.Error("nach dem Abbrechen offen")
	}

	f.must(h.directoryCouple(f.ctx, "geraet-a", "pdhd_test"))
	if w := post(full, "pair"); !strings.Contains(w.Header().Get("Location"), "err=gekoppelt") {
		t.Errorf("koppeln trotz Kopplung: %s", w.Header().Get("Location"))
	}
	if w := post(full, "key"); !strings.Contains(w.Header().Get("Location"), "err=gekoppelt") {
		t.Errorf("neuer Schlüssel trotz Kopplung: %d %s", w.Code, w.Header().Get("Location"))
	}
	if b := page(full); strings.Contains(b, `value="pair"`) || strings.Contains(b, `value="key"`) || !strings.Contains(b, `value="release"`) || !strings.Contains(b, `value="drop"`) {
		t.Error("Knöpfe im gekoppelten Zustand falsch")
	}
	post(full, "release")
	if secondsLeft(h.dir.releaseUntil, time.Now()) < 110 {
		t.Error("Lösen nicht bestätigt")
	}
	if st, _ := h.directoryCoupling(f.ctx, f.pool); !st.Coupled() {
		t.Error("ohne domainctl gelöst")
	}

	// allein löschen nur, wenn in diesem Moment niemand richtig antwortet
	f.must(h.directorySaveDevices(f.ctx, "pdhd_test", "dclb_x", []dirDevice{{"geraet-a", "https://10.20.30.5:8080/pdh/lebt", pairPrint}}))
	for _, state := range []string{dirOK, dirUnknown, dirOdd} {
		h.dir.probeFn = func(context.Context, dirDevice, string) dirProbeResult { return dirProbeResult{State: state} }
		if w := post(full, "drop"); !strings.Contains(w.Header().Get("Location"), "err=lebt") {
			t.Errorf("%s: %s", state, w.Header().Get("Location"))
		}
	}
	h.dir.probeFn = func(context.Context, dirDevice, string) dirProbeResult { return dirProbeResult{State: dirDenied} }
	if w := post(full, "drop"); !strings.Contains(w.Header().Get("Location"), "note=geloescht") {
		t.Errorf("allein löschen: %d %s", w.Code, w.Header().Get("Location"))
	}
	if st, _ := h.directoryCoupling(f.ctx, f.pool); st.Coupled() || h.getUpdateSetting(f.ctx, keyDirectoryKey, "") != "" {
		t.Error("Kopplung oder Schlüssel noch da")
	}

	// Zeiten
	if w := post(noAdmin, "times", "warn_n", "2", "warn_u", "h", "ticket_n", "90", "ticket_u", "min"); !strings.Contains(w.Header().Get("Location"), "err=zeiten") {
		t.Errorf("Ticket vor der Warnung: %s", w.Header().Get("Location"))
	}
	post(noAdmin, "times", "warn_n", "45", "warn_u", "min", "ticket_n", "96", "ticket_u", "h")
	if a, b := h.directoryTimes(f.ctx); a != 45 || b != 5760 {
		t.Errorf("Zeiten: %d %d", a, b)
	}
}
