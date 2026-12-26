//go:build integration

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
)

// Warten auf den Schreibplatz und die Schreibtransaktion selbst sind befristet (503).
func TestAppFormsWriteTimeout(t *testing.T) {
	e := newAFEnv(t)
	cid := e.uuid()
	_, m := e.create(e.user, cid, afFull)
	v, iid := afVersion(m), m["instance_id"]
	oldWait, oldMax := appTxWait, appTxMax
	t.Cleanup(func() { appTxWait, appTxMax = oldWait, oldMax })
	appTxWait, appTxMax = 500*time.Millisecond, 1500*time.Millisecond
	put := func(step string, free func()) {
		t.Helper()
		type res struct {
			code int
			m    map[string]any
		}
		done := make(chan res, 1)
		go func() {
			code, m := e.put(e.user, cid, map[string]any{"version": v, "answers": map[string]any{"name": step, "ok": "Ja"}})
			done <- res{code, m}
		}()
		select {
		case r := <-done:
			free()
			e.want(r.code, r.m, 503, "app_unavailable")
		case <-time.After(8 * time.Second):
			free()
			<-done
			t.Errorf("%s: wartet unbegrenzt", step)
		}
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM form_instances WHERE id = $1::uuid FOR UPDATE`, iid)
	e.must(err)
	put("Zeile gesperrt", func() { _ = tx.Rollback(e.ctx) })

	var releases []func()
	for range max(1, int(e.ah.db.Config().MaxConns)/4) {
		release, err := e.ah.appTxSlot(e.ctx)
		e.must(err)
		releases = append(releases, release)
	}
	put("kein Platz", func() {
		for _, f := range releases {
			f()
		}
	})
}

// Zieht der Vorgang gerade auf eine Anlage im Bau um, wartet die letzte Prüfung und lehnt ab.
func TestAppFormsSiteCheckRecordMoves(t *testing.T) {
	e := newAFEnv(t)
	project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "AFM "+e.sfx, e.adm)
	ticket := e.id(`INSERT INTO tickets (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "AFM "+e.sfx, e.adm)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE tickets SET archived_at = now(), infrastructure_id = NULL WHERE id = $1::uuid`, ticket)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.asset)
		_, _ = e.pool.Exec(bg, `UPDATE projects SET status = 'completed' WHERE id = $1::uuid`, project)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, project, e.asset)
	move, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer move.Rollback(e.ctx)
	_, err = move.Exec(e.ctx, `UPDATE tickets SET infrastructure_id = $1::uuid WHERE id = $2::uuid`, e.asset, ticket)
	e.must(err)
	req := withUser(httptest.NewRequest("POST", "/", nil), &users.User{ID: e.user, Role: "viewer"})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	done := make(chan error, 1)
	go func() { done <- e.ah.formAppSiteCheck(e.ctx, tx, req, document.RefRecord, "ticket", ticket, nil) }()
	select {
	case err := <-done:
		t.Fatalf("nicht gewartet: %v", err)
	case <-time.After(1500 * time.Millisecond):
	}
	e.must(move.Commit(e.ctx))
	select {
	case err := <-done:
		if !errors.Is(err, errFormAppDenied) {
			t.Errorf("nach dem Umzug: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("hängt")
	}
}

// Jedes Foto zählt nur unter der ausgegebenen Kennung und genau einmal.
func TestAppFormsSignPhotoEntries(t *testing.T) {
	e := newAFEnv(t)
	cid, fid := e.uuid(), e.uuid()
	_, m := e.create(e.user, cid, afFull)
	code, m := e.file(e.user, cid, fid, fmt.Sprintf("kind=photo&key=foto&version=%d", afVersion(m)), ffJPEG(t))
	if code != 200 {
		t.Fatalf("%d %v", code, m)
	}
	v := afVersion(m)
	good := e.seenPhoto(fid)
	var server string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM form_attachments WHERE client_id = $1::uuid`, fid).Scan(&server))
	for name, photos := range map[string][]appFormPhoto{
		"Server-Kennung": {{ID: server, Sha256: good.Sha256}},
		"doppelt":        {{ID: fid, Sha256: strings.Repeat("0", 64)}, good},
		"unbenutzt":      {good, {ID: e.uuid(), Sha256: good.Sha256}},
	} {
		code, res := e.sign(e.user, cid, e.uuid(), v, afFull, photos...)
		if code != 409 || res["code"] != "app_sign_stale" {
			t.Errorf("%s: %d %v", name, code, res["code"])
			if code == 200 {
				v = afVersion(res)
			}
		}
	}
}

// Ein Abfragefehler bei der Abteilung der Anlage ist vorübergehend (503), kein „kein Recht“.
func TestAppScanScopeQueryError(t *testing.T) {
	e := newAppScanEnv(t)
	_, child := assetsDeptUser(e)
	e.exec(`ALTER TABLE infrastructure_department RENAME TO infrastructure_department_weg`)
	restore := func() {
		_, _ = e.pool.Exec(context.Background(), `ALTER TABLE IF EXISTS infrastructure_department_weg RENAME TO infrastructure_department`)
	}
	t.Cleanup(restore)
	code, m := e.scan(child)
	rec, pm := e.post("/api/app/v1/faults", map[string]any{"asset_id": child, "title": "Fehler " + e.sfx}, "")
	restore()
	if code != 503 || m["code"] != "app_unavailable" {
		t.Errorf("scan: %d %v", code, m)
	}
	if rec.Code != 503 || pm["code"] != "app_unavailable" {
		t.Errorf("melden: %d %v", rec.Code, pm)
	}
}

// Vorfahren, die für die Person im Bau gesperrt sind, stehen nicht im Pfad.
func TestAppPathConstruction(t *testing.T) {
	e := newAppScanEnv(t)
	r := e.router
	// eine Baustelle, aber das Sonderrecht nur in der Abteilung des Kindes: der Elternteil bleibt gesperrt
	deptA, deptB := e.dept("BA"), e.dept("BB")
	parent := e.atEnv.infra("Baugeheim ", deptA, "")
	child := e.atEnv.infra("Meins ", deptB, parent)
	project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "APC "+e.sfx, e.atEnv.user("apc", "viewer", false))
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, parent)
		_, _ = e.pool.Exec(bg, `UPDATE projects SET status = 'completed' WHERE id = $1::uuid`, project)
	})
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = now() WHERE id = $2::uuid`, project, parent)
	e.grant(e.uid, permAppCreate, "", true)
	e.grant(e.uid, permConstruction, deptB, true)
	e.warm()
	appDeviceCache.forget(e.devID)
	code, m := e.scan(child)
	if s := b2JSON(m); code != 200 || !strings.Contains(s, "Meins ") || strings.Contains(s, "Baugeheim") {
		t.Errorf("scan: %d %s", code, s)
	}
	ar := chi.NewRouter()
	ar.With(e.h.AppAuth).Get("/api/app/v1/assets", e.h.AppAssetsAPI)
	e.router = ar
	code, _, paths := e.assets()
	e.router = r
	found := false
	for _, p := range paths {
		if strings.Contains(p, "Meins") {
			found = true
			if strings.Contains(p, "Baugeheim") {
				t.Errorf("assets: %q", p)
			}
		}
	}
	if code != 200 || !found {
		t.Errorf("assets: %d %q", code, paths)
	}
}
