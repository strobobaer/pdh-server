//go:build integration

// Prüfbefunde zu D9d Teil 2: Wiederholung ohne Nachweis, Inhaltsstand der Unterschrift, veraltete Fassungen, abgeleitete
// Vorlagen, Upload-Schranken, Sicht im Anlagenpfad, Bau-Sperre und Fehlerarten.
package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// afSignBody: Körper des Unterschrift-Wegs – Bild und der Stand, den die Person gesehen hat.
func afSignBody(t *testing.T, png []byte, answers map[string]any, photos ...appFormPhoto) []byte {
	if photos == nil {
		photos = []appFormPhoto{}
	}
	b, err := json.Marshal(map[string]any{"png": base64.StdEncoding.EncodeToString(png), "answers": answers, "photos": photos})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *afEnv) sign(uid, cid, fid string, version int, answers map[string]any, photos ...appFormPhoto) (int, map[string]any) {
	return e.file(uid, cid, fid, fmt.Sprintf("kind=sign&key=unterschrift&version=%d", version), afSignBody(e.t, afSignPNG(e.t), answers, photos...))
}

// stepWithoutWork: die Once ist eingetragen, die Arbeit nie passiert (Absturz oder fehlgeschlagenes Freigeben).
// seenPhoto: ein Foto so, wie die App es im gesehenen Stand nennt (Kennung und Prüfsumme der gesendeten bzw. gespeicherten Bytes).
func (e *afEnv) seenPhoto(id string) appFormPhoto {
	e.t.Helper()
	var sum string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(NULLIF(client_sha256, ''), sha256) FROM form_attachments WHERE id = $1::uuid OR client_id = $1::uuid LIMIT 1`, id).Scan(&sum))
	return appFormPhoto{ID: id, Sha256: sum}
}

func (e *afEnv) stepWithoutWork(uid, path string) string {
	once, d := e.uuid(), e.dev(uid)
	e.exec(`INSERT INTO app_steps (id, user_id, device_id, path) VALUES ($1::uuid, $2::uuid, $3::uuid, $4)`, once, uid, d.id, path)
	return once
}

func TestAppFormsReplayWithoutProof(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	path := "/api/app/v1/forms/instances/" + cid
	body := map[string]any{"document_id": e.docID, "revision": 1, "version": 0, "ref": map[string]any{"kind": "asset", "id": e.asset}, "answers": afFull}
	code, m := e.json(e.user, "PUT", path, body, e.stepWithoutWork(e.user, path))
	if code != 200 || m["state"] != "draft" {
		t.Fatalf("Entwurf nie angelegt: %d %v", code, m)
	}
	v := afVersion(m)

	fid := e.uuid()
	fpath := path + "/files/" + fid
	code, m = e.send(e.user, "PUT", fpath+fmt.Sprintf("?kind=photo&key=foto&version=%d", v), ffJPEG(t), "application/octet-stream", e.stepWithoutWork(e.user, fpath))
	if code != 200 || len(m["files"].([]any)) != 1 {
		t.Fatalf("Foto nie gespeichert: %d %v", code, m)
	}
	code, m = e.sign(e.user, cid, e.uuid(), afVersion(m), afFull, e.seenPhoto(fid))
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	v = afVersion(m)
	code, m = e.json(e.user, "POST", path+"/submit", map[string]any{"version": v}, e.stepWithoutWork(e.user, path+"/submit"))
	if code != 200 || m["state"] != "submitted" {
		t.Fatalf("Abgabe nie passiert: %d %v", code, m)
	}

	// verworfen nach erfolgreichem Anlegen: die Wiederholung legt nichts neu an
	cid2, once := e.uuid(), e.uuid()
	path2 := "/api/app/v1/forms/instances/" + cid2
	code, m = e.json(e.user, "PUT", path2, body, once)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	e.exec(`DELETE FROM form_instances WHERE id = $1::uuid`, m["instance_id"])
	code, m = e.json(e.user, "PUT", path2, body, once)
	e.want(code, m, 404, "app_not_found")
}

func TestAppFormsSignSeen(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	iid, _ := m["instance_id"].(string)
	// am PC geändert: dieselbe Unterschrift mit der neuen Version darf den ungesehenen Inhalt nicht bestätigen
	e.saveMultipart(e.user, iid, map[string]string{"version": fmt.Sprint(afVersion(m)), "f_name": "PC", "f_ok": "Ja"}, nil)
	cur := func() int { return e.count(`SELECT version FROM form_instances WHERE id = $1::uuid`, iid) }
	code, m := e.sign(e.user, cid, e.uuid(), cur(), afFull)
	e.want(code, m, 409, "app_sign_stale")
	if n := e.count(`SELECT count(*) FROM form_signatures WHERE instance_id = $1::uuid`, iid); n != 0 {
		t.Fatal("unterschrieben")
	}
	// ein am PC ergänztes Foto, das die Person nicht kennt
	code, m = e.put(e.user, cid, map[string]any{"version": cur(), "answers": afFull})
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	e.saveMultipart(e.user, iid, map[string]string{"version": fmt.Sprint(cur()), "f_name": "Erika", "f_menge": "12,5", "f_ok": "Ja"},
		map[string][]byte{"p_foto": ffJPEG(t)})
	code, m = e.sign(e.user, cid, e.uuid(), cur(), afFull)
	e.want(code, m, 409, "app_sign_stale")
	// mit dem gesehenen Foto gilt sie
	var photo string
	for _, f := range m["current"].(map[string]any)["files"].([]any) {
		photo, _ = f.(map[string]any)["id"].(string)
	}
	sid := e.uuid()
	code, m = e.sign(e.user, cid, sid, cur(), afFull, e.seenPhoto(photo))
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	// Angaben fehlen: nichts wird bestätigt
	code, m = e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=sign&key=unterschrift&version=%d", cur()), afSignPNG(t))
	e.want(code, m, 422, "app_invalid_input")
}

// ageSuperseded: die abgelösten Fassungen eines Dokuments gelten seit days Tagen nicht mehr.
func (e *afEnv) ageSuperseded(docID string, days int) {
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	_, err = tx.Exec(e.ctx, `SET LOCAL session_replication_role = replica`)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE document_revisions SET superseded_at = now() - make_interval(days => $2),
		released_at = now() - make_interval(days => $2 + 1) WHERE document_id = $1::uuid AND state = 'superseded'`, docID, days)
	e.must(err)
	e.must(tx.Commit(e.ctx))
}

func TestAppFormsOutdatedRevision(t *testing.T) {
	e := newAFEnv(t)
	old := e.uuid()
	code, m := e.create(e.user, old, afFull)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	oldV := afVersion(m)
	e.newRevision()
	e.ageSuperseded(e.docID, 29)
	if code, m := e.create(e.user, e.uuid(), afFull); code != 200 {
		t.Fatalf("29 Tage: %d %v", code, m)
	}
	e.ageSuperseded(e.docID, 31)
	code, m = e.create(e.user, e.uuid(), afFull)
	e.want(code, m, 409, "app_form_outdated")
	// schon Angelegtes bleibt bearbeitbar und abgebbar
	code, m = e.put(e.user, old, map[string]any{"version": oldV, "answers": map[string]any{"name": "weiter", "ok": "Ja"}})
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	code, m = e.sign(e.user, old, e.uuid(), afVersion(m), map[string]any{"name": "weiter", "ok": "Ja"})
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	code, m = e.submit(e.user, old, afVersion(m))
	if code != 200 || m["state"] != "submitted" {
		t.Fatalf("%d %v", code, m)
	}
}

// derivedForm: eine Firmenvorlage und ihre Abteilungsfassung; liefert beide Kennungen.
func (e *afEnv) derivedForm() (string, string) {
	store := e.ah.docStore()
	a := document.Actor{ID: e.adm, Name: "Admin"}
	baseDef := document.DefaultFillDefinition()
	baseDef.Locked = []string{document.LockMasters}
	baseDef.Pages[0].Body = []protocol.Element{ffInput(protocol.ElInText, 10, protocol.Input{Key: "name", Label: "Name", Required: true})}
	base := &document.Document{Kind: string(document.KindFormFill), Name: "FF-Basis " + e.sfx, Scope: document.ScopeCompany}
	der := &document.Document{Name: "FF-Ableitung " + e.sfx, Scope: document.ScopeDepartment, DepartmentID: e.dept}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(store.CreateReleased(e.ctx, tx, base, baseDef, "Test", a, time.Now().AddDate(0, 0, -1)))
	e.must(store.Derive(e.ctx, tx, base.ID, der, a))
	var rid string
	e.must(tx.QueryRow(e.ctx, `SELECT id::text FROM document_revisions WHERE document_id = $1::uuid AND rev = 1`, der.ID).Scan(&rid))
	probs, err := store.Submit(e.ctx, tx, rid, a)
	e.must(err)
	if len(probs) > 0 {
		e.t.Fatal(probs)
	}
	e.must(store.Release(e.ctx, tx, rid, a, true, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
	e.t.Cleanup(func() {
		bg := context.Background()
		tx, err := e.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		for _, id := range []string{der.ID, base.ID} {
			_, _ = tx.Exec(bg, `DELETE FROM form_instances WHERE document_id = $1::uuid`, id)
			_, _ = tx.Exec(bg, `UPDATE documents SET current_revision_id = NULL WHERE id = $1::uuid`, id)
			_, _ = tx.Exec(bg, `DELETE FROM document_revisions WHERE document_id = $1::uuid`, id)
			_, _ = tx.Exec(bg, `DELETE FROM documents WHERE id = $1::uuid`, id)
		}
		_ = tx.Commit(bg)
	})
	return base.ID, der.ID
}

func (e *afEnv) newBaseRevision(baseID string) {
	store := e.ah.docStore()
	a := document.Actor{ID: e.adm, Name: "Admin"}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	rev, err := store.NewRevision(e.ctx, tx, baseID, "neu", a)
	e.must(err)
	def := rev.Def
	def.Masters[0].Margin -= 4
	e.must(store.SaveDraft(e.ctx, tx, rev.ID, def, "neu", nil, a))
	probs, err := store.Submit(e.ctx, tx, rev.ID, a)
	e.must(err)
	if len(probs) > 0 {
		e.t.Fatal(probs)
	}
	e.must(store.Release(e.ctx, tx, rev.ID, a, true, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
}

func TestAppFormsDerivedFingerprint(t *testing.T) {
	e := newAFEnv(t)
	baseID, derID := e.derivedForm()
	mk := func(baseRev int) (int, map[string]any) {
		return e.put(e.user, e.uuid(), map[string]any{"document_id": derID, "revision": 1, "base_revision": baseRev, "version": 0, "answers": map[string]any{"name": "a"}})
	}
	row := func(m map[string]any) (fp string, base int) {
		iid, _ := m["instance_id"].(string)
		e.must(e.pool.QueryRow(e.ctx, `SELECT doc_fingerprint, COALESCE(base_revision, 0) FROM form_instances WHERE id = $1::uuid`, iid).Scan(&fp, &base))
		return fp, base
	}
	released := e.id(`SELECT fingerprint FROM document_revisions WHERE document_id = $1::uuid AND rev = 1`, derID)
	code, m := mk(1)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	if fp, base := row(m); fp != released || base != 1 {
		t.Fatalf("unveränderte Basis: %s/%s, Basis %d", fp, released, base)
	}
	e.newBaseRevision(baseID)
	code, m = mk(1) // am Gerät geladener, alter Stand
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	oldFP, base := row(m)
	if base != 1 {
		t.Errorf("Basis %d", base)
	}
	code, m = mk(2)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	newFP, base := row(m)
	if base != 2 || newFP == oldFP || newFP == released {
		t.Errorf("neue Basis: Fingerabdruck %s (alt %s), Basis %d", newFP, oldFP, base)
	}
	// am PC ebenso
	req := e.form(e.user, "/forms/"+derID+"/start", nil)
	pc := strings.TrimPrefix(req.Header().Get("Location"), "/forms/instances/")
	if got := e.id(`SELECT doc_fingerprint || ' ' || COALESCE(base_revision, 0) FROM form_instances WHERE id = $1::uuid`, pc); got != newFP+" 2" {
		t.Errorf("PC: %s", got)
	}
	e.ageSuperseded(baseID, 31)
	code, m = mk(1)
	e.want(code, m, 409, "app_form_outdated")
}

// countBody zählt, was der Server vom Körper liest; hold hält das erste Lesen an.
type countBody struct {
	r     *bytes.Reader
	n     atomic.Int64
	hold  chan struct{}
	begun chan struct{}
	once  sync.Once
}

func (c *countBody) Read(p []byte) (int, error) {
	c.once.Do(func() {
		if c.begun != nil {
			c.begun <- struct{}{}
		}
		if c.hold != nil {
			<-c.hold
		}
	})
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (c *countBody) Close() error { return nil }

func (e *afEnv) upload(uid, target string, data []byte, body *countBody) *httptest.ResponseRecorder {
	d := e.dev(uid)
	req := appSignedRequest(e.t, d.key, "PUT", target, data, time.Now(), fmt.Sprintf("up%d-%s-0000000000", e.n.Add(1), e.sfx))
	body.r = bytes.NewReader(data)
	req.Body = io.ReadCloser(body)
	req.ContentLength = -1
	req.Header.Set("Authorization", "PDHApp "+d.token)
	req.Header.Set("X-PDH-App-Version", "9.0.0")
	req.Header.Set("X-PDH-Once", e.uuid())
	rec := httptest.NewRecorder()
	e.art.ServeHTTP(rec, req)
	return rec
}

func TestAppFormsUploadGate(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	v := afVersion(m)
	target := func(kind string) string {
		key := "foto"
		if kind == "sign" {
			key = "unterschrift"
		}
		return fmt.Sprintf("/api/app/v1/forms/instances/%s/files/%s?kind=%s&key=%s&version=%d", cid, e.uuid(), kind, key, v)
	}
	big := make([]byte, 3<<20)
	refused := func(name string, rec *httptest.ResponseRecorder, body *countBody, status int, limit int64) {
		t.Helper()
		if rec.Code != status || body.n.Load() > limit {
			t.Errorf("%s: %d, %d Bytes gelesen: %s", name, rec.Code, body.n.Load(), rec.Body.String())
		}
	}
	// ohne Recht: nichts wird gelesen
	b := &countBody{}
	refused("ohne app.forms", e.upload(e.viewonly, target("photo"), big, b), b, 403, 0)
	// Unterschrift: kleine Grenze schon beim Lesen
	b = &countBody{}
	refused("Unterschrift zu groß", e.upload(e.user, target("sign"), big, b), b, 413, 2<<20)
	// gleichzeitige Uploads: je Gerät 2, insgesamt 4
	hold, begun := make(chan struct{}), make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, u := range []string{e.user, e.user, e.other, e.other} {
		wg.Add(1)
		tg := target("photo")
		e.dev(u)
		go func() {
			defer wg.Done()
			e.upload(u, tg, []byte("kein bild"), &countBody{hold: hold, begun: begun})
		}()
	}
	for range 4 {
		select {
		case <-begun:
		case <-time.After(10 * time.Second):
			t.Fatal("uploads nicht gestartet")
		}
	}
	for _, c := range []struct {
		uid    string
		status int
	}{{e.user, 429}, {e.adm, 503}} {
		b = &countBody{}
		rec := e.upload(c.uid, target("photo"), []byte("kein bild"), b)
		refused("Grenze", rec, b, c.status, 0)
		if rec.Header().Get("Retry-After") == "" {
			t.Error("ohne Retry-After")
		}
	}
	close(hold)
	wg.Wait()
	// wieder frei
	if rec := e.upload(e.user, target("photo"), []byte("kein bild"), &countBody{}); rec.Code != 422 {
		t.Errorf("danach: %d %s", rec.Code, rec.Body.String())
	}
	// gesperrtes Gerät: nichts wird gelesen
	e.exec(`UPDATE app_devices SET revoked_at = now() WHERE id = $1::uuid`, e.dev(e.user).id)
	appDeviceCache.forget(e.dev(e.user).id)
	b = &countBody{}
	refused("gesperrt", e.upload(e.user, target("photo"), big, b), b, 401, 0)
}

func TestAppFormsAssetPathSight(t *testing.T) {
	e := newAFEnv(t)
	parent := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.asset) // liegt in e.dept
	child := e.infra("FF-Kind ", e.deptB, e.asset)
	e.grant(e.outsider, "infrastructure.view", e.deptB, true)
	e.warm()
	req := withUser(httptest.NewRequest("GET", "/", nil), &users.User{ID: e.outsider, Role: "viewer"})
	opts, err := e.ah.appFormAssets(req)
	e.must(err)
	s := b2JSON(opts)
	if !strings.Contains(s, child) {
		t.Fatalf("Kind fehlt: %s", s)
	}
	if strings.Contains(s, parent) {
		t.Errorf("Name des unsichtbaren Vorfahren: %s", s)
	}
}

func TestAppFormsSignSameImage(t *testing.T) {
	e := newAFEnv(t)
	store := e.ah.docStore()
	a := document.Actor{ID: e.adm, Name: "Admin"}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	rev, err := store.NewRevision(e.ctx, tx, e.docID, "neu", a)
	e.must(err)
	def := rev.Def
	def.Pages[0].Body = append(def.Pages[0].Body, ffInput(protocol.ElInSign, 70, protocol.Input{Key: "zweite", Label: "Zweite"}))
	e.must(store.SaveDraft(e.ctx, tx, rev.ID, def, "neu", nil, a))
	_, err = store.Submit(e.ctx, tx, rev.ID, a)
	e.must(err)
	e.must(store.Release(e.ctx, tx, rev.ID, a, true, time.Now().AddDate(0, 0, -1)))
	e.must(tx.Commit(e.ctx))
	cid := e.uuid()
	code, m := e.put(e.user, cid, map[string]any{"document_id": e.docID, "revision": 2, "version": 0, "answers": afFull})
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	code, m = e.sign(e.user, cid, e.uuid(), afVersion(m), afFull)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	v := afVersion(m)
	code, m = e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=sign&key=zweite&version=%d", v), afSignBody(t, afSignPNG(t), afFull))
	e.want(code, m, 422, "app_file_rejected")
	// dasselbe Feld neu setzen bleibt erlaubt
	code, m = e.sign(e.user, cid, e.uuid(), v, afFull)
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
}

// Wird der Projektmodus gerade eingeschaltet, wartet die App und prüft danach mit dem neuen Stand.
func TestAppFormsConstructionRace(t *testing.T) {
	e := newAFEnv(t)
	project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "AFR "+e.sfx, e.adm)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.asset)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	v := afVersion(m)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(lockConstruction(e.ctx, tx))
	_, err = tx.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, project, e.asset)
	e.must(err)
	done := make(chan int, 1)
	go func() {
		code, _ := e.put(e.user, cid, map[string]any{"version": v, "answers": map[string]any{"name": "spät", "ok": "Ja"}})
		done <- code
	}()
	select {
	case code := <-done:
		t.Fatalf("nicht gewartet: %d", code)
	case <-time.After(1500 * time.Millisecond):
	}
	e.must(tx.Commit(e.ctx))
	select {
	case code := <-done:
		if code != http.StatusForbidden {
			t.Errorf("nach dem Einschalten: %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("hängt")
	}
}

func TestAppFormsPhotoKeepsAnswers(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	iid, _ := m["instance_id"].(string)
	// eine gespeicherte Antwort, die sich nicht (mehr) auflösen lässt
	e.exec(`UPDATE form_answers SET value = '"Vielleicht"' WHERE instance_id = $1::uuid AND key = 'ok'`, iid)
	kept := func(step string) {
		t.Helper()
		if n := e.count(`SELECT count(*) FROM form_answers WHERE instance_id = $1::uuid AND key = 'ok' AND value = '"Vielleicht"'`, iid); n != 1 {
			t.Fatalf("%s: Antwort still verändert", step)
		}
	}
	fid := e.uuid()
	code, m := e.file(e.user, cid, fid, fmt.Sprintf("kind=photo&key=foto&version=%d", afVersion(m)), ffJPEG(t))
	if code != 200 || m["problems"] == nil {
		t.Fatalf("%d %v", code, m)
	}
	kept("Foto")
	code, m = e.put(e.user, cid, map[string]any{"version": afVersion(m), "remove_files": []string{fid}})
	if code != 200 || len(m["files"].([]any)) != 0 {
		t.Fatalf("%d %v", code, m)
	}
	kept("entfernen")
	code, m = e.submit(e.user, cid, afVersion(m))
	e.want(code, m, 422, "app_form_incomplete")
	kept("abgeben")
}

func TestAppFormsDBErrors(t *testing.T) {
	e := newAFEnv(t)
	e.dev(e.user)
	e.exec(`ALTER TABLE document_revisions RENAME TO document_revisions_weg`)
	restore := func() { _, _ = e.pool.Exec(context.Background(), `ALTER TABLE IF EXISTS document_revisions_weg RENAME TO document_revisions`) }
	t.Cleanup(restore)
	code, m := e.create(e.user, e.uuid(), afFull)
	restore()
	e.want(code, m, 503, "app_unavailable")
}
