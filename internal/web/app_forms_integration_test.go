//go:build integration

// D9d Teil 2: Formulare in der PDH-App (/api/app/v1/forms). Alle Aufrufe mit Token und Gerätesignatur, wie die App.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AppForms ./internal/web/
package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

type afEnv struct {
	*ffEnv
	ah   *Handler
	art  http.Handler
	devs map[string]*afDev
	mu   sync.Mutex
	n    atomic.Int64
}

type afDev struct {
	id, token string
	key       *ecdsa.PrivateKey
}

func newAFEnv(t *testing.T) *afEnv {
	t.Helper()
	e := &afEnv{ffEnv: newFFEnv(t), devs: map[string]*afDev{}}
	appFailLimit = newFailLimiter(1000, 5*time.Minute)
	appDeviceCache = newDeviceCache(30 * time.Second)
	appDeviceLoadHook = nil
	for _, u := range []string{e.user, e.other, e.outsider, e.adm} {
		e.grant(u, permAppUse, "", true)
		e.grant(u, permAppForms, "", true)
	}
	e.grant(e.viewonly, permAppUse, "", true)
	e.grant(e.viewonly, permAppForms, "", false)
	e.warm()
	h := e.h0()
	h.users = users.NewService(users.NewRepository(e.pool), "test-geheim", 1)
	e.ah = h
	r := chi.NewRouter()
	r.With(h.AppAuth).Get("/api/app/v1/forms", h.AppFormsAPI)
	r.With(h.AppAuth, h.AppWrite).Put("/api/app/v1/forms/instances/{id}", h.AppFormPutAPI)
	r.With(h.AppAuthFormFile, h.AppWrite).Put("/api/app/v1/forms/instances/{id}/files/{fileID}", h.AppFormFileAPI)
	r.With(h.AppAuth, h.AppWrite).Post("/api/app/v1/forms/instances/{id}/submit", h.AppFormSubmitAPI)
	e.art = h.ConstructionWriteGuard(r) // wie in main.go vor den Routen (Anlagen im Bau)
	return e
}

func (e *afEnv) dev(uid string) *afDev {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d := e.devs[uid]; d != nil {
		return d
	}
	k, pub := appTestKey(e.t)
	tok, err := newAppToken()
	e.must(err)
	id := e.id(`INSERT INTO app_devices (user_id, public_key, key_fingerprint, token_sha256, platform, app_version, label, may_create)
		VALUES ($1::uuid, $2, $3, $4, 'android', '1.0.0', 'Testhandy', true) RETURNING id::text`, uid, pub, appKeyFingerprint(pub), hashAppToken(tok))
	e.t.Cleanup(func() {
		appDeviceCache.forget(id)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_steps WHERE device_id = $1::uuid`, id)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_devices WHERE id = $1::uuid`, id)
	})
	d := &afDev{id: id, token: tok, key: k}
	e.devs[uid] = d
	return d
}

func (e *afEnv) uuid() string { return e.id(`SELECT pdh_uuid_v7()::text`) }

// send: ein signierter Aufruf; once "" = neue Kennung (bei schreibenden Wegen).
func (e *afEnv) send(uid, method, target string, body []byte, ctype, once string) (int, map[string]any) {
	d := e.dev(uid)
	req := appSignedRequest(e.t, d.key, method, target, body, time.Now(), fmt.Sprintf("af%d-%s-0000000000", e.n.Add(1), e.sfx))
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
	}
	req.Header.Set("Authorization", "PDHApp "+d.token)
	req.Header.Set("X-PDH-App-Version", "9.0.0")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if method != http.MethodGet {
		if once == "" {
			once = e.uuid()
		}
		req.Header.Set("X-PDH-Once", once)
	}
	rec := httptest.NewRecorder()
	e.art.ServeHTTP(rec, req)
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		e.t.Errorf("%s %s: %d, kein JSON: %s", method, target, rec.Code, rec.Body.String())
	}
	return rec.Code, m
}

func (e *afEnv) json(uid, method, target string, v any, once string) (int, map[string]any) {
	b, err := json.Marshal(v)
	e.must(err)
	return e.send(uid, method, target, b, "application/json", once)
}

func (e *afEnv) put(uid, cid string, v map[string]any) (int, map[string]any) {
	return e.json(uid, http.MethodPut, "/api/app/v1/forms/instances/"+cid, v, "")
}

func (e *afEnv) submit(uid, cid string, version any) (int, map[string]any) {
	return e.json(uid, http.MethodPost, "/api/app/v1/forms/instances/"+cid+"/submit", map[string]any{"version": version}, "")
}

func (e *afEnv) file(uid, cid, fid, query string, data []byte) (int, map[string]any) {
	return e.send(uid, http.MethodPut, "/api/app/v1/forms/instances/"+cid+"/files/"+fid+"?"+query, data, "application/octet-stream", "")
}

func (e *afEnv) create(uid, cid string, answers map[string]any) (int, map[string]any) {
	return e.put(uid, cid, map[string]any{"document_id": e.docID, "revision": 1, "version": 0,
		"ref": map[string]any{"kind": "asset", "id": e.asset}, "answers": answers})
}

func (e *afEnv) count(q string, args ...any) int {
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func afSignPNG(t *testing.T) []byte {
	_, b64, _ := strings.Cut(ffPNG(t), ",")
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func afMigrationSQL(t *testing.T) string {
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "485_app_forms.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func afVersion(m map[string]any) int {
	v, _ := m["version"].(float64)
	return int(v)
}

func (e *afEnv) want(code int, m map[string]any, wantCode int, errCode string) {
	e.t.Helper()
	got, _ := m["code"].(string)
	if code != wantCode || got != errCode {
		e.t.Fatalf("erwartet %d %q, bekam %d %v", wantCode, errCode, code, m)
	}
}

var afFull = map[string]any{"name": "Erika", "menge": 12.5, "ok": "Ja"}

func TestAppFormsList(t *testing.T) {
	e := newAFEnv(t)
	code, m := e.send(e.user, "GET", "/api/app/v1/forms", nil, "", "")
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	var f map[string]any
	for _, x := range m["forms"].([]any) {
		if x.(map[string]any)["id"] == e.docID {
			f = x.(map[string]any)
		}
	}
	if f == nil || f["revision"] != float64(1) || len(f["fields"].([]any)) != 6 || f["refs"].(map[string]any)["asset"] != "allowed" {
		t.Fatalf("vorlage: %v", f)
	}
	opts, _ := json.Marshal(m["ref_options"])
	if !strings.Contains(string(opts), e.asset) {
		t.Errorf("anlage fehlt in ref_options: %s", opts)
	}
	// Sicht wie auf der Seite: die Anlage fehlt für jemanden aus einer anderen Abteilung
	code, other := e.send(e.outsider, "GET", "/api/app/v1/forms", nil, "", "")
	if opts, _ := json.Marshal(other["ref_options"]); code != 200 || strings.Contains(string(opts), e.asset) {
		t.Errorf("fremde Abteilung: %d %s", code, opts)
	}
	// ohne das App-Recht
	code, m = e.send(e.viewonly, "GET", "/api/app/v1/forms", nil, "", "")
	e.want(code, m, 403, "app_no_permission")
	// Schalter aus
	e.setting(settingFillEnabled, "0")
	code, m = e.send(e.user, "GET", "/api/app/v1/forms", nil, "", "")
	e.want(code, m, 404, "app_forms_disabled")
}

func TestAppFormsFlow(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	once := e.uuid()
	body := map[string]any{"document_id": e.docID, "revision": 1, "version": 0, "ref": map[string]any{"kind": "asset", "id": e.asset}, "answers": afFull}
	code, m := e.json(e.user, "PUT", "/api/app/v1/forms/instances/"+cid, body, once)
	if code != 200 || m["state"] != "draft" || m["client_id"] != cid {
		t.Fatalf("anlegen: %d %v", code, m)
	}
	v := afVersion(m)
	// Wiederholung nach Verbindungsabbruch: gleiche und neue Once, kein Doppel, keine neue Version
	for _, o := range []string{once, ""} {
		code, m = e.json(e.user, "PUT", "/api/app/v1/forms/instances/"+cid, body, o)
		if code != 200 || afVersion(m) != v {
			t.Fatalf("wiederholung: %d %v", code, m)
		}
	}
	if n := e.count(`SELECT count(*) FROM form_instances WHERE document_id = $1::uuid`, e.docID); n != 1 {
		t.Fatalf("instanzen: %d", n)
	}
	iid, _ := m["instance_id"].(string)
	if iid == "" || iid == cid {
		t.Error("Server darf die Gerätekennung nicht als Schlüssel nehmen")
	}

	// Foto: Typ am Inhalt
	code, m = e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=photo&key=foto&version=%d", v), []byte("<html>nix</html>"))
	e.want(code, m, 422, "app_file_rejected")
	fid := e.uuid()
	photo := ffJPEG(t)
	code, m = e.file(e.user, cid, fid, fmt.Sprintf("kind=photo&key=foto&version=%d", v), photo)
	if code != 200 || afVersion(m) <= v {
		t.Fatalf("foto: %d %v", code, m)
	}
	v2 := afVersion(m)
	code, m = e.file(e.user, cid, fid, fmt.Sprintf("kind=photo&key=foto&version=%d", v), photo) // Antwort ging verloren
	if code != 200 || afVersion(m) != v2 {
		t.Fatalf("foto wiederholt: %d %v", code, m)
	}
	code, m = e.sign(e.user, cid, fid, v2, afFull, e.seenPhoto(fid))
	e.want(code, m, 409, "app_file_conflict")
	if n := e.count(`SELECT count(*) FROM form_attachments WHERE instance_id = $1::uuid`, iid); n != 1 {
		t.Fatalf("anhänge: %d", n)
	}

	// Unterschrift offline: Serverzeit gilt, Gerätezeit steht dabei
	sid := e.uuid()
	q := fmt.Sprintf("kind=sign&key=unterschrift&version=%d&device_time=2020-01-02T03:04:05Z", v2)
	code, m = e.file(e.user, cid, sid, q, afSignBody(t, afSignPNG(t), afFull, e.seenPhoto(fid)))
	if code != 200 {
		t.Fatalf("unterschrift: %d %v", code, m)
	}
	v3 := afVersion(m)
	code, m = e.file(e.user, cid, sid, q, afSignBody(t, afSignPNG(t), afFull, e.seenPhoto(fid)))
	if code != 200 || afVersion(m) != v3 {
		t.Fatalf("unterschrift wiederholt: %d %v", code, m)
	}
	var signed, device time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT signed_at, device_signed_at FROM form_signatures WHERE instance_id = $1::uuid`, iid).Scan(&signed, &device))
	if time.Since(signed) > time.Minute || device.UTC().Year() != 2020 {
		t.Errorf("zeiten: %v / %v", signed, device)
	}
	devText := device.In(time.Local).Format("02.01.2006 15:04")
	fi, err := formInstLoad(e.ctx, e.pool, iid, false)
	e.must(err)
	signs, err := formInstSigns(e.ctx, e.pool, iid)
	e.must(err)
	atts, err := formInstAtts(e.ctx, e.pool, iid)
	e.must(err)
	ans, err := formInstAnswers(e.ctx, e.pool, iid)
	e.must(err)
	_, data, _, cleanup, err := e.ah.formInstPrint(e.ctx, e.pool, fi, ans, atts, signs, time.Now(), "x")
	e.must(err)
	cleanup()
	if got := data.Answers["unterschrift"].SignedAt; !strings.Contains(got, "laut Gerät: "+devText) {
		t.Errorf("PDF-Zeile der Unterschrift: %q", got)
	}
	if !fi.FromApp || fi.AppDevice != "Testhandy" {
		t.Errorf("Herkunft: %v %q", fi.FromApp, fi.AppDevice)
	}
	// Seite am PC: Gerätezeit und Verlauf
	req := withUser(httptest.NewRequest("GET", "/", nil), &users.User{ID: e.user, Role: "viewer"})
	d, err := e.ah.formPageData(req, fi, nil, "")
	e.must(err)
	hist := b2JSON(d.History)
	if !strings.Contains(hist, devText) || !strings.Contains(hist, "Testhandy") {
		t.Errorf("verlauf: %s", hist)
	}

	code, m = e.submit(e.user, cid, v3)
	if code != 200 || m["state"] != "submitted" {
		t.Fatalf("abgeben: %d %v", code, m)
	}
	code, m = e.submit(e.user, cid, v3)
	if code != 200 || m["state"] != "submitted" || m["already"] != true {
		t.Fatalf("abgeben wiederholt: %d %v", code, m)
	}
	code, m = e.put(e.user, cid, map[string]any{"version": v3, "answers": map[string]any{"name": "anders", "ok": "Ja"}})
	e.want(code, m, 409, "app_form_closed")
	code, m = e.file(e.user, cid, sid, q, afSignBody(t, afSignPNG(t), afFull, e.seenPhoto(fid))) // späte Wiederholung nach der Abgabe
	if code != 200 {
		t.Fatalf("datei nach abgabe: %d %v", code, m)
	}
	if n := e.count(`SELECT count(*) FROM doc_events WHERE form_instance_id = $1::uuid`, iid); n != 1 {
		t.Errorf("ereignisse: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, e.asset); n > 1 {
		t.Errorf("kopien am bezug: %d", n)
	}
}

func TestAppFormsForeign(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	if code, m := e.create(e.user, cid, afFull); code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	unknown := e.uuid()
	same := func(name string, f func(id string) (int, map[string]any)) {
		c1, m1 := f(cid)
		c2, m2 := f(unknown)
		if c1 != 404 || c1 != c2 || b2JSON(m1) != b2JSON(m2) {
			t.Errorf("%s: fremd %d %s / unbekannt %d %s", name, c1, b2JSON(m1), c2, b2JSON(m2))
		}
	}
	for _, who := range []string{e.other, e.adm} { // auch die Formularverwaltung trifft über die Gerätekennung nichts Fremdes
		same("ändern", func(id string) (int, map[string]any) { return e.put(who, id, map[string]any{"version": 1, "answers": afFull}) })
		same("abgeben", func(id string) (int, map[string]any) { return e.submit(who, id, 1) })
		same("datei", func(id string) (int, map[string]any) {
			return e.file(who, id, e.uuid(), "kind=photo&key=foto&version=1", ffJPEG(t))
		})
	}
	// anlegen mit derselben Kennung: ein eigenes, unabhängiges Formular
	code, m := e.create(e.other, cid, map[string]any{"name": "Fremd"})
	if code != 200 || m["answers"].(map[string]any)["name"] != "Fremd" {
		t.Fatalf("%d %v", code, m)
	}
	if n := e.count(`SELECT count(*) FROM form_answers a JOIN form_instances i ON i.id = a.instance_id WHERE i.created_by = $1::uuid AND a.value = '"Erika"'`, e.user); n != 1 {
		t.Errorf("Original verändert: %d", n)
	}
}

func TestAppFormsVersionConflict(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	v := afVersion(m)
	iid, _ := m["instance_id"].(string)
	// am PC weiterbearbeitet
	e.saveMultipart(e.user, iid, map[string]string{"version": fmt.Sprint(v), "f_name": "PC", "f_ok": "Ja"}, nil)
	code, m := e.put(e.user, cid, map[string]any{"version": v, "answers": map[string]any{"name": "Handy", "ok": "Ja"}})
	e.want(code, m, 409, "app_version_conflict")
	cur := m["current"].(map[string]any)
	if cur["answers"].(map[string]any)["name"] != "PC" || afVersion(cur) <= v {
		t.Fatalf("stand: %v", cur)
	}
	code, m = e.submit(e.user, cid, v)
	e.want(code, m, 409, "app_version_conflict")
	code, m = e.put(e.user, cid, map[string]any{"version": afVersion(cur), "answers": map[string]any{"name": "Handy", "ok": "Ja"}})
	if code != 200 || m["answers"].(map[string]any)["name"] != "Handy" {
		t.Fatalf("%d %v", code, m)
	}
	// unvollständig: Entwurf bleibt
	code, m = e.submit(e.user, cid, afVersion(m))
	e.want(code, m, 422, "app_form_incomplete")
	if len(m["problems"].([]any)) == 0 || m["current"].(map[string]any)["state"] != "draft" {
		t.Fatalf("%v", m)
	}
	// verworfen am PC: ein Stand mit Version legt nichts neu an
	e.exec(`DELETE FROM form_instances WHERE id = $1::uuid`, iid)
	code, m = e.put(e.user, cid, map[string]any{"version": 3, "answers": afFull})
	e.want(code, m, 404, "app_not_found")
}

// newRevision gibt eine Folgefassung mit zusätzlichem Pflichtfeld frei.
func (e *afEnv) newRevision() {
	store := e.ah.docStore()
	a := document.Actor{ID: e.adm, Name: "Admin"}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	rev, err := store.NewRevision(e.ctx, tx, e.docID, "neu", a)
	e.must(err)
	def := rev.Def
	def.Pages[0].Body = append(def.Pages[0].Body, ffInput(protocol.ElInText, 70, protocol.Input{Key: "zusatz", Label: "Zusatz", Required: true}))
	e.must(store.SaveDraft(e.ctx, tx, rev.ID, def, "neu", nil, a))
	probs, err := store.Submit(e.ctx, tx, rev.ID, a)
	e.must(err)
	if len(probs) > 0 {
		e.t.Fatal(probs)
	}
	e.must(store.Release(e.ctx, tx, rev.ID, a, true, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
}

func TestAppFormsRevisionAndWithdrawn(t *testing.T) {
	e := newAFEnv(t)
	e.newRevision()
	cid := e.uuid()
	code, m := e.create(e.user, cid, afFull) // Stand des Geräts: Fassung 1
	if code != 200 || m["revision"] != float64(1) {
		t.Fatalf("alte fassung: %d %v", code, m)
	}
	code, m = e.sign(e.user, cid, e.uuid(), afVersion(m), afFull)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	v := afVersion(m)
	e.exec(`UPDATE documents SET archived_at = now() WHERE id = $1::uuid`, e.docID)
	code, m = e.submit(e.user, cid, v)
	e.want(code, m, 409, "app_form_withdrawn")
	if m["current"].(map[string]any)["state"] != "draft" {
		t.Fatal(m)
	}
	// ein offline begonnener Entwurf kommt trotzdem an (nichts geht verloren)
	if code, m := e.create(e.user, e.uuid(), afFull); code != 200 {
		t.Fatalf("entwurf nach rückzug: %d %v", code, m)
	}
	e.exec(`UPDATE documents SET archived_at = NULL WHERE id = $1::uuid`, e.docID)
	code, m = e.submit(e.user, cid, v)
	if code != 200 || m["state"] != "submitted" { // neuere Freigabe stört nicht
		t.Fatalf("%d %v", code, m)
	}
	// eine nie freigegebene Fassung gibt es nicht
	code, m = e.put(e.user, e.uuid(), map[string]any{"document_id": e.docID, "revision": 7, "version": 0, "answers": afFull})
	e.want(code, m, 422, "app_invalid_input")
}

func TestAppFormsRights(t *testing.T) {
	t.Run("Recht entzogen", func(t *testing.T) {
		e := newAFEnv(t)
		cid := e.uuid()
		_, m := e.create(e.user, cid, afFull)
		v := afVersion(m)
		set := func(perm string, granted bool) {
			e.exec(`UPDATE user_permissions SET granted = $3, department_id = NULL WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, e.user, perm, granted)
			e.warm()
		}
		for _, perm := range []string{permAppForms, permFormsView} {
			set(perm, false)
			code, m := e.submit(e.user, cid, v)
			e.want(code, m, 403, "app_no_permission")
			code, m = e.put(e.user, cid, map[string]any{"version": v, "answers": map[string]any{"name": "x"}})
			e.want(code, m, 403, "app_no_permission")
			code, m = e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=photo&key=foto&version=%d", v), ffJPEG(t))
			e.want(code, m, 403, "app_no_permission")
			set(perm, true)
		}
	})
	t.Run("App-Recht nur in anderer Abteilung", func(t *testing.T) {
		e := newAFEnv(t)
		e.exec(`UPDATE user_permissions SET department_id = $2::uuid WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'app.forms')`, e.user, e.deptB)
		e.warm()
		code, m := e.create(e.user, e.uuid(), afFull)
		e.want(code, m, 403, "app_no_permission")
	})
	t.Run("fremde Abteilung", func(t *testing.T) {
		e := newAFEnv(t)
		code, m := e.create(e.outsider, e.uuid(), afFull)
		if code == 200 {
			t.Fatalf("%d %v", code, m)
		}
		if n := e.count(`SELECT count(*) FROM form_instances WHERE document_id = $1::uuid`, e.docID); n != 0 {
			t.Fatal("angelegt")
		}
	})
	t.Run("Administrator: überall und Stammabteilung", func(t *testing.T) {
		e := newAFEnv(t)
		global := e.atEnv.user("afglobal", "admin", false)
		bound := e.atEnv.user("afbound", "admin", false)
		e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, bound, e.deptB)
		e.warm()
		e.setting("rights.admin_home", "on")
		adminHomeCacheClear()
		adminHomeModeCache.Lock() // ein früherer Test hat den Schalter evtl. noch zwischengespeichert
		adminHomeModeCache.val = ""
		adminHomeModeCache.Unlock()
		t.Cleanup(adminHomeCacheClear)
		if code, m := e.create(global, e.uuid(), afFull); code != 200 {
			t.Fatalf("admin überall: %d %v", code, m)
		}
		if code, m := e.create(bound, e.uuid(), afFull); code == 200 {
			t.Fatalf("Stammabteilung umgangen: %v", m)
		}
	})
	t.Run("Anlage im Bau", func(t *testing.T) {
		e := newAFEnv(t)
		project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "AF "+e.sfx, e.adm)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.asset)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, project)
			e.ah.forgetConstruction()
		})
		cid := e.uuid()
		_, m := e.create(e.user, cid, afFull)
		v := afVersion(m)
		free := e.uuid() // ohne Bezug
		code, m := e.put(e.user, free, map[string]any{"document_id": e.docID, "revision": 1, "version": 0, "answers": afFull})
		if code != 200 {
			t.Fatalf("%d %v", code, m)
		}
		freeV := afVersion(m)
		e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, e.asset)
		e.ah.forgetConstruction()
		// große Fotos dürfen nicht am Schreibnetz für Anlagen im Bau scheitern (dort fehlt die Anmeldung noch)
		code, m = e.file(e.user, free, e.uuid(), fmt.Sprintf("kind=photo&key=foto&version=%d", freeV), make([]byte, 5<<20))
		e.want(code, m, 422, "app_file_rejected")
		code, m = e.submit(e.user, cid, v)
		e.want(code, m, 403, "app_no_permission")
		if code, m := e.create(e.user, e.uuid(), afFull); code == 200 {
			t.Fatalf("Anlage im Bau: %v", m)
		}
	})
}

func TestAppFormsConcurrent(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	e.dev(e.user)
	var wg sync.WaitGroup
	for range 4 { // gleichzeitig angelegt
		wg.Add(1)
		go func() { defer wg.Done(); e.create(e.user, cid, afFull) }()
	}
	wg.Wait()
	if n := e.count(`SELECT count(*) FROM form_instances WHERE document_id = $1::uuid`, e.docID); n != 1 {
		t.Fatalf("instanzen: %d", n)
	}
	_, m := e.create(e.user, cid, afFull)
	code, m := e.sign(e.user, cid, e.uuid(), afVersion(m), afFull)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	v := afVersion(m)
	iid, _ := m["instance_id"].(string)
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); e.submit(e.user, cid, v) }()
	}
	wg.Wait()
	if n := e.count(`SELECT count(*) FROM doc_events WHERE form_instance_id = $1::uuid`, iid); n != 1 {
		t.Errorf("Abgaben: %d", n)
	}
}

func TestAppFormsLimits(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	v := afVersion(m)
	for i := range 3 { // Feld „foto“: höchstens 2
		code, m := e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=photo&key=foto&version=%d", v), ffJPEG(t))
		if i < 2 {
			if code != 200 {
				t.Fatalf("%d %v", code, m)
			}
			v = afVersion(m)
		} else {
			e.want(code, m, 422, "app_file_rejected")
		}
	}
	code, m := e.file(e.user, cid, e.uuid(), "kind=photo&key=foto&version=1", make([]byte, document.MaxPhotoBytes+10))
	e.want(code, m, 413, "app_too_large")
}

func TestAppFormsWidget(t *testing.T) {
	e := newAFEnv(t)
	_, m := e.create(e.user, e.uuid(), afFull)
	iid, _ := m["instance_id"].(string)
	ctx := context.WithValue(context.Background(), "user", &users.User{ID: e.user, Role: "viewer"})
	out, err := loadListFormDrafts(e.ah, ctx, e.user, WidgetInstance{}, nil)
	e.must(err)
	s := b2JSON(out)
	if iid == "" || !strings.Contains(s, iid) || !strings.Contains(s, "App") {
		t.Errorf("widget: %s", s)
	}
	ctx = context.WithValue(context.Background(), "user", &users.User{ID: e.other, Role: "viewer"})
	out, err = loadListFormDrafts(e.ah, ctx, e.other, WidgetInstance{}, nil)
	e.must(err)
	if strings.Contains(b2JSON(out), iid) {
		t.Error("fremder Entwurf im Widget")
	}
}

// TestAppFormsMigration: das neue Recht bekommt, wer die App nutzen und Formulare sehen darf – mit derselben Abteilung.
func TestAppFormsMigration(t *testing.T) {
	e := newAFEnv(t)
	role := func(name, useDept, viewDept string, use, view bool) string {
		id := e.id(`INSERT INTO roles (key, label) VALUES ($1, $1) RETURNING id::text`, name+e.sfx)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE id = $1::uuid`, id) })
		add := func(perm, dept string) {
			e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT $1::uuid, id, NULLIF($3,'')::uuid FROM permissions WHERE key = $2`, id, perm, dept)
		}
		if use {
			add("app.use", useDept)
		}
		if view {
			add("forms.view", viewDept)
		}
		return id
	}
	all := role("afm1", "", "", true, true)
	dept := role("afm2", "", e.dept, true, true)
	noView := role("afm3", "", "", true, false)
	noUse := role("afm4", "", "", false, true)
	disjoint := role("afm5", e.deptB, e.dept, true, true)
	// Einzelrecht: Rolle ohne Formularrecht, die Person hat es einzeln in einer Abteilung
	u := e.atEnv.user("afmu", "viewer", false)
	e.exec(`UPDATE users SET role = $2 WHERE id = $1::uuid`, u, "afm3"+e.sfx)
	e.grant(u, "forms.view", e.dept, true)
	raw := afMigrationSQL(t)
	for range 2 {
		_, err := e.pool.Exec(e.ctx, raw)
		e.must(err)
	}
	rp := func(rid string) string {
		return e.id(`SELECT COALESCE((SELECT COALESCE(rp.department_id::text, 'alle') FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id
			WHERE rp.role_id = $1::uuid AND p.key = 'app.forms'), '-')`, rid)
	}
	for name, c := range map[string][2]string{"überall": {all, "alle"}, "Abteilung": {dept, e.dept}, "ohne Ansehen": {noView, "-"},
		"ohne App": {noUse, "-"}, "getrennte Abteilungen": {disjoint, "-"}} {
		if got := rp(c[0]); got != c[1] {
			t.Errorf("%s: %s, erwartet %s", name, got, c[1])
		}
	}
	got := e.id(`SELECT COALESCE((SELECT up.department_id::text FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		WHERE up.user_id = $1::uuid AND p.key = 'app.forms' AND up.granted), '-')`, u)
	if got != e.dept {
		t.Errorf("Einzelrecht: %s, erwartet %s", got, e.dept)
	}
}
