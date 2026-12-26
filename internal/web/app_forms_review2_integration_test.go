//go:build integration

package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// app.forms und das Formularrecht müssen für dieselbe Abteilung gelten.
func TestAppFormsRightSameDepartment(t *testing.T) {
	e := newAFEnv(t)
	_, derID := e.derivedForm()
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, e.user, permAppForms)
	e.grant(e.user, permAppForms, e.deptB, true)
	e.warm()
	code, m := e.send(e.user, "GET", "/api/app/v1/forms", nil, "", "")
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	s := b2JSON(m["forms"])
	for name, id := range map[string]string{"Abteilungsvorlage": e.docID, "Abteilungsfassung": derID} {
		if strings.Contains(s, id) {
			t.Errorf("%s aus fremder Abteilung in der Liste", name)
		}
	}
	code, m = e.create(e.user, e.uuid(), afFull)
	e.want(code, m, 403, "app_no_permission")
}

// Ein entferntes und unter derselben Kennung mit anderem Inhalt hochgeladenes Foto gilt nicht als gesehen.
func TestAppFormsSignPhotoContent(t *testing.T) {
	e := newAFEnv(t)
	cid, fid := e.uuid(), e.uuid()
	_, m := e.create(e.user, cid, afFull)
	first, second := ffJPEG(t), append(ffJPEG(t), 0, 1, 2, 3)
	up := func(data []byte) {
		t.Helper()
		var code int
		code, m = e.file(e.user, cid, fid, fmt.Sprintf("kind=photo&key=foto&version=%d", afVersion(m)), data)
		if code != 200 {
			t.Fatalf("%d %v", code, m)
		}
	}
	sign := func(data []byte) (int, map[string]any) {
		sum := sha256.Sum256(data)
		body, err := json.Marshal(map[string]any{"png": base64.StdEncoding.EncodeToString(afSignPNG(t)), "answers": afFull,
			"photos": []map[string]string{{"id": fid, "sha256": hex.EncodeToString(sum[:])}}})
		e.must(err)
		return e.file(e.user, cid, e.uuid(), fmt.Sprintf("kind=sign&key=unterschrift&version=%d", afVersion(m)), body)
	}
	up(first)
	code, rm := e.put(e.user, cid, map[string]any{"version": afVersion(m), "remove_files": []string{fid}})
	if code != 200 {
		t.Fatalf("%d %v", code, rm)
	}
	m = rm
	up(second)
	code, res := sign(first)
	e.want(code, res, 409, "app_sign_stale")
	code, res = sign(second)
	if code != 200 {
		t.Fatalf("%d %v", code, res)
	}
}

// Ungültige Werte im gesehenen Stand werden nicht still weggelassen.
func TestAppFormsSignSeenInvalid(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, map[string]any{"name": "Erika", "ok": "Ja"})
	code, res := e.sign(e.user, cid, e.uuid(), afVersion(m), map[string]any{"name": "Erika", "ok": "Ja", "menge": "abc"})
	e.want(code, res, 409, "app_sign_stale")
}

// Wechselt die Anlage beim Anlegen gerade in den Bauzustand, wartet die App und lehnt ab.
func TestAppFormsCreateConstructionRace(t *testing.T) {
	e := newAFEnv(t)
	e.dev(e.user)
	project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "AFC "+e.sfx, e.adm)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.asset)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(lockConstruction(e.ctx, tx))
	_, err = tx.Exec(e.ctx, `UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, project, e.asset)
	e.must(err)
	cid := e.uuid()
	done := make(chan int, 1)
	go func() {
		code, _ := e.create(e.user, cid, afFull)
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
	if n := e.count(`SELECT count(*) FROM form_instances WHERE app_client_id = $1::uuid`, cid); n != 0 {
		t.Errorf("angelegt trotz Sperre: %d", n)
	}
}

// Ohne Anlagenbezug wartet kein App-Schreibweg auf die Bau-Sperre.
func TestAppFormsNoAssetNoLock(t *testing.T) {
	e := newAFEnv(t)
	e.dev(e.user)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	e.must(lockConstruction(e.ctx, tx))
	done := make(chan string, 1)
	go func() {
		cid := e.uuid()
		code, m := e.put(e.user, cid, map[string]any{"document_id": e.docID, "revision": 1, "version": 0, "answers": afFull})
		if code != 200 {
			done <- fmt.Sprint("anlegen ", code, m)
			return
		}
		code, m = e.put(e.user, cid, map[string]any{"version": afVersion(m), "answers": map[string]any{"name": "neu", "ok": "Ja"}})
		if code != 200 {
			done <- fmt.Sprint("ändern ", code, m)
			return
		}
		code, m = e.sign(e.user, cid, e.uuid(), afVersion(m), map[string]any{"name": "neu", "ok": "Ja"})
		if code != 200 {
			done <- fmt.Sprint("unterschrift ", code, m)
			return
		}
		done <- ""
	}()
	select {
	case msg := <-done:
		if msg != "" {
			t.Error(msg)
		}
	case <-time.After(8 * time.Second):
		t.Error("wartet auf die Bau-Sperre")
		_ = tx.Rollback(e.ctx)
		<-done
	}
}

// Liste und Anlegen nehmen dieselbe Basisfassung; die Liste liefert den Fingerabdruck der wirksamen Ableitung.
func TestAppFormsListFingerprint(t *testing.T) {
	e := newAFEnv(t)
	baseID, derID := e.derivedForm()
	e.newBaseRevision(baseID)
	code, m := e.send(e.user, "GET", "/api/app/v1/forms", nil, "", "")
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	var doc map[string]any
	for _, x := range m["forms"].([]any) {
		if d := x.(map[string]any); d["id"] == derID {
			doc = d
		}
	}
	if doc == nil {
		t.Fatal("Ableitung fehlt")
	}
	code, m = e.put(e.user, e.uuid(), map[string]any{"document_id": derID, "revision": 1, "base_revision": doc["base_revision"], "version": 0, "answers": map[string]any{"name": "a"}})
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	iid, _ := m["instance_id"].(string)
	var fp string
	e.must(e.pool.QueryRow(e.ctx, `SELECT doc_fingerprint FROM form_instances WHERE id = $1::uuid`, iid).Scan(&fp))
	if doc["fingerprint"] != fp {
		t.Errorf("Liste %v, Vorgang %v", doc["fingerprint"], fp)
	}
}

// Ein kleiner Pool reicht für gleichzeitige App-Schreibwege (keine zweite Verbindung je Transaktion im Stau).
func TestAppFormsSmallPool(t *testing.T) {
	e := newAFEnv(t)
	const n = 6
	cids := make([]string, n)
	vers := make([]int, n)
	for i := range cids {
		cids[i] = e.uuid()
		code, m := e.create(e.user, cids[i], afFull)
		if code != 200 {
			t.Fatalf("%d %v", code, m)
		}
		vers[i] = afVersion(m)
	}
	cfg := e.pool.Config()
	cfg.MaxConns, cfg.MinConns = 2, 0
	small, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	old := e.ah.db
	e.ah.db = small
	done := make(chan string, n)
	for i := range cids {
		go func() {
			code, m := e.put(e.user, cids[i], map[string]any{"version": vers[i], "answers": map[string]any{"name": "x", "ok": "Ja"}})
			if code != 200 {
				done <- fmt.Sprint(code, m)
				return
			}
			done <- ""
		}()
	}
	deadline := time.After(30 * time.Second)
	for range cids {
		select {
		case msg := <-done:
			if msg != "" {
				t.Error(msg)
			}
		case <-deadline:
			t.Fatal("hängt bei vollem Pool") // small bleibt offen: Close würde mithängen
		}
	}
	e.ah.db = old
	small.Close()
}

// Ein Datenbankfehler beim gesperrten Laden ist vorübergehend, kein „nicht mehr änderbar“.
func TestAppFormsSignLoadError(t *testing.T) {
	e := newAFEnv(t)
	_, m := e.create(e.user, e.uuid(), afFull)
	iid, _ := m["instance_id"].(string)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM form_instances WHERE id = $1::uuid FOR UPDATE`, iid)
	e.must(err)
	ctx, cancel := context.WithTimeout(e.ctx, time.Second)
	defer cancel()
	req := withUser(httptest.NewRequest("POST", "/", nil).WithContext(ctx), &users.User{ID: e.user, Role: "viewer"})
	_, fail := e.ah.formSignStore(req, iid, "unterschrift", afSignPNG(t), afVersion(m), formSignApp{})
	if fail == nil || fail.Status != http.StatusInternalServerError {
		t.Errorf("%+v", fail)
	}
}

// Ein Datenbankfehler beim Prüfen des Bezugs ist vorübergehend (503), nicht „Bezug ungültig“.
func TestAppFormsRefDBError(t *testing.T) {
	e := newAFEnv(t)
	e.dev(e.user)
	e.exec(`ALTER TABLE infrastructure RENAME COLUMN name TO name_weg`)
	restore := func() {
		_, _ = e.pool.Exec(context.Background(), `ALTER TABLE infrastructure RENAME COLUMN name_weg TO name`)
	}
	t.Cleanup(restore)
	code, m := e.create(e.user, e.uuid(), afFull)
	restore()
	e.want(code, m, 503, "app_unavailable")
}

// assetsDeptUser: Rolle auf Abteilung A begrenzt; Elternanlage in B, Kind in A.
func assetsDeptUser(e *appWorkEnv) (parent, child string) {
	deptA, deptB := e.dept("PA"), e.dept("PB")
	parent = e.atEnv.infra("Geheimhalle ", deptB, "")
	child = e.atEnv.infra("Offen ", deptA, parent)
	role := "pathdept" + e.sfx
	e.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'PD', 10, $2::uuid)`, role, deptA)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	e.exec(`UPDATE users SET role = $2 WHERE id = $1::uuid`, e.uid, role)
	e.grant(e.uid, permAppCreate, "", true)
	e.warm()
	appDeviceCache.forget(e.devID)
	return parent, child
}

func TestAppAssetsPathDepartment(t *testing.T) {
	e := newAppAssetsEnv(t)
	assetsDeptUser(e)
	code, m, _ := e.assets()
	if s := b2JSON(m); code != 200 || !strings.Contains(s, "Offen ") || strings.Contains(s, "Geheimhalle") {
		t.Errorf("%d %s", code, s)
	}
}

// Die letzte Prüfung sieht auch Anlagen hinter einem Vorgang oder einem Bezugsfeld.
func TestAppFormsSiteCheckRecordAndField(t *testing.T) {
	e := newAFEnv(t)
	_, m := e.create(e.user, e.uuid(), afFull)
	iid, _ := m["instance_id"].(string)
	project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "AFS "+e.sfx, e.adm)
	ticket := e.id(`INSERT INTO tickets (title, infrastructure_id, created_by) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`, "AFS "+e.sfx, e.asset, e.adm)
	t.Cleanup(func() { // nur die eigenen Zeilen dieses Tests
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE tickets SET archived_at = now(), infrastructure_id = NULL WHERE id = $1::uuid`, ticket)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.asset)
		_, _ = e.pool.Exec(bg, `UPDATE projects SET status = 'completed' WHERE id = $1::uuid`, project)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, project, e.asset)
	e.exec(`INSERT INTO form_answers (instance_id, key, value) VALUES ($1::uuid, 'maschine', jsonb_build_object('id', $2::text, 'label', 'x'))`, iid, e.asset)
	def := document.DefaultFillDefinition()
	def.Pages[0].Body = []protocol.Element{ffInput(protocol.ElInRef, 10, protocol.Input{Key: "maschine", Label: "Maschine", Ref: document.RefAsset})}
	req := withUser(httptest.NewRequest("POST", "/", nil), &users.User{ID: e.user, Role: "viewer"})
	check := func(name, kind, art, id string, fi *formInst) {
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		defer tx.Rollback(e.ctx)
		if err := e.ah.formAppSiteCheck(e.ctx, tx, req, kind, art, id, fi); !errors.Is(err, errFormAppDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
	check("Vorgang", document.RefRecord, "ticket", ticket, nil)
	check("Bezugsfeld", "", "", "", &formInst{ID: iid, Def: def})
}

func TestAppScanPathDepartment(t *testing.T) {
	e := newAppScanEnv(t)
	_, child := assetsDeptUser(e)
	code, m := e.scan(child)
	if s := b2JSON(m); code != 200 || !strings.Contains(s, "Offen ") || strings.Contains(s, "Geheimhalle") {
		t.Errorf("%d %s", code, s)
	}
}
