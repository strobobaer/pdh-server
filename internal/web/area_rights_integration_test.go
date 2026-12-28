//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
)

// Bereichsrechte (0.82.184) gegen die Datenbank: Migration, Einzelrechte und Abteilungsebene,
// neue Rollen, Gäste – und dass nichts gesperrt wird.

func TestAreaRightsMigration(t *testing.T) {
	e := newATEnv(t)
	all := "'" + strings.Join(areaPermKeys(), "','") + "'"
	if n := mustInt(e, `SELECT count(*) FROM permissions WHERE key IN (`+all+`) AND category = $1`, areaPermCategory); n != len(areaPermKeys()) {
		t.Fatalf("Rechte: %d, want %d", n, len(areaPermKeys()))
	}
	// Migration 315 legt die damaligen Bereiche an; „Design“ (438) und „Betriebsmittel“ (531) kamen mit eigener Vergabe dazu.
	keys := slices.DeleteFunc(areaPermKeys(), func(k string) bool { return k == "bereich.design" || k == "bereich.betriebsmittel" || k == "bereich.werkzeuge" })
	in := "'" + strings.Join(keys, "','") + "'"
	// Die Datei läuft in einer zurückgerollten Transaktion noch einmal auf einem Stand ohne
	// die Rechte: jede Rolle (auch „terminal“) bekommt alle, nur der Bildschirmschoner keines.
	sqlText, err := os.ReadFile("../../migrations/315_area_rights.up.sql")
	e.must(err)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(e.ctx) }()
	_, err = tx.Exec(e.ctx, `DELETE FROM permissions WHERE key IN (`+in+`)`)
	e.must(err)
	_, err = tx.Exec(e.ctx, `INSERT INTO roles (key, label, level) VALUES ($1, 'BR', 1)`, "br-mig"+e.sfx)
	e.must(err)
	_, err = tx.Exec(e.ctx, string(sqlText))
	e.must(err)
	count := func(q string) (n int) {
		e.must(tx.QueryRow(e.ctx, q).Scan(&n))
		return
	}
	if n := count(`SELECT count(*) FROM roles r WHERE r.key <> 'bildschirmschoner' AND (SELECT count(*) FROM role_permissions rp
		JOIN permissions p ON p.id = rp.permission_id WHERE rp.role_id = r.id AND rp.department_id IS NULL AND p.key IN (` + in + `)) <> 10`); n != 0 {
		t.Errorf("%d Rollen ohne alle Bereichsrechte", n)
	}
	if n := count(`SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.key = 'bildschirmschoner'`); n != 0 {
		t.Errorf("Bildschirmschoner hat %d Rechte", n)
	}
	// Zweiter Lauf gibt Entzogenes nicht zurück.
	_, err = tx.Exec(e.ctx, `DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'bereich.labor')`)
	e.must(err)
	_, err = tx.Exec(e.ctx, string(sqlText))
	e.must(err)
	if n := count(`SELECT count(*) FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id WHERE p.key = 'bereich.labor'`); n != 0 {
		t.Errorf("erneuter Lauf vergibt Entzogenes wieder (%d)", n)
	}
}

func TestAreaRightsVisibility(t *testing.T) {
	e := newSREnv(t)
	dept := e.dept("brDept")
	// Rolle mit Störungen, aber ohne Bereich Vorgänge; Material nur in einer Abteilung.
	role := coreRole(e, "br", "faults.view", "faults.edit", "inventory.view", "bereich.material@"+dept, "bereich.anlagen")
	uid := e.user("brU", role, false)
	e.warm()
	coreServer(e) // setzt users für coreReq

	b := e.h.baseData(coreReq(e, uid), "dashboard", "", "")
	nav := hiddenNavSet(b.Nav)
	if nav["faults"] {
		t.Error("ohne Bereichsrecht: Störungen im Menü")
	}
	if !nav["inventory"] {
		t.Error("Recht nur in einer Abteilung zählt für die Leiste als sichtbar")
	}
	if !b.areaOff["vorgaenge"] || b.areaOff["material"] || b.areaOff["start"] {
		t.Errorf("ausgeblendet: %v", b.areaOff)
	}

	// Einzelrecht erlaubt bzw. entzieht.
	e.grant(uid, "bereich.vorgaenge", "", true)
	e.grant(uid, "bereich.material", "", false)
	e.warm()
	b = e.h.baseData(coreReq(e, uid), "dashboard", "", "")
	nav = hiddenNavSet(b.Nav)
	if !nav["faults"] || nav["inventory"] {
		t.Errorf("Einzelrechte: faults=%v inventory=%v", nav["faults"], nav["inventory"])
	}

	// Gäste: unverändert.
	g := e.h.baseData(httptest.NewRequest("GET", "/", nil), "dashboard", "", "")
	if g.areaOff != nil || g.navOff != nil {
		t.Errorf("Gast: %v", g.areaOff)
	}
}

func TestAreaRightsOnlyHide(t *testing.T) {
	e := newSREnv(t)
	role := coreRole(e, "bro", "faults.view", "inventory.view")
	uid := e.user("broU", role, false)
	e.warm()
	srv := coreServer(e)
	t.Chdir("../..") // Seiten lesen ihre Vorlagen ab der Wurzel
	for _, p := range []string{"/faults", "/inventory"} {
		if w := coreSend(e, srv, "GET", p, uid, nil); w.Code != http.StatusOK {
			t.Errorf("GET %s ohne Bereichsrecht: %d, die Seite bleibt erreichbar", p, w.Code)
		}
	}
}

func TestAreaRightsNewRole(t *testing.T) {
	e := newSREnv(t)
	admin := e.user("braA", "admin", false)
	e.warm()
	key := "br-neu" + e.sfx
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM roles WHERE key = $1`, key)
	})
	w := coreSend(e, coreServer(e), "POST", "/admin/roles", admin, url.Values{"key": {key}, "label": {key}, "level": {"1"}})
	if w.Code != http.StatusFound {
		t.Fatalf("Rolle anlegen: %d %s", w.Code, w.Body.String())
	}
	in := "'" + strings.Join(areaPermKeys(), "','") + "'"
	if n := mustInt(e.atEnv, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		JOIN permissions p ON p.id = rp.permission_id WHERE r.key = $1 AND p.key IN (`+in+`) AND rp.department_id IS NULL`, key); n != len(areaPermKeys()) {
		t.Errorf("neue Rolle: %d Bereichsrechte, want %d", n, len(areaPermKeys()))
	}
	if n := mustInt(e.atEnv, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.key = $1`, key); n != len(areaPermKeys()) {
		t.Errorf("neue Rolle hat %d Rechte, want nur die %d Bereiche", n, len(areaPermKeys()))
	}
}
