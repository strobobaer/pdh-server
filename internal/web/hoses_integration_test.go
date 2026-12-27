//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

func hoseForm(token string, names ...string) url.Values {
	f := url.Values{"token": {token}, "insp_months": {"12"}, "replace_months": {"72"}, "create_task": {"1"}}
	for i, n := range names {
		f.Add("name", n)
		f.Add("position", "P"+n)
		f.Add("part_id", "")
		f.Add("made", "")
		installed := ""
		if i == 0 {
			installed = "2026-01-15"
		}
		f.Add("installed", installed)
		f.Add("charge", "CH-"+n)
		f.Add("a_form", "")
		f.Add("a_size", "M22x1,5")
		f.Add("b_form", "")
		f.Add("b_size", "")
	}
	return f
}

func TestParseHoseRows(t *testing.T) {
	f := hoseForm("x", "H1", "H2")
	f.Add("name", "")
	f.Add("installed", "2026-01-01") // nur vorbelegt: Zeile zählt nicht
	rows, err := parseHoseRows(f)
	if err != nil || len(rows) != 2 || rows[0].base().Format("2006-01-02") != "2026-01-15" {
		t.Fatalf("Zeilen %v, Fehler %v", rows, err)
	}
	bad := url.Values{"name": {""}, "position": {"links"}}
	if _, err := parseHoseRows(bad); err == nil || !strings.Contains(err.Error(), "Kennung") {
		t.Fatalf("Zeile ohne Kennung: %v", err)
	}
	if _, err := parseHoseRows(url.Values{}); err == nil {
		t.Fatal("leeres Formular angenommen")
	}
}

func TestHoseCaptureAndSuccessor(t *testing.T) {
	env := newAssetLinkEnv(t)
	ctx := context.Background()
	env.h.users = users.NewService(users.NewRepository(env.pool), "test-secret", 1)
	env.h.tmpl = loadTestTemplates(t)
	env.h.infra = infrastructure.NewService(infrastructure.NewRepository(env.pool))
	machine := env.asset("HL-Presse", "device", "", "")
	uid := getUser(env.alActor("hladmin", "")).ID
	actor := &users.User{ID: uid, Role: users.Role("admin")}
	env.router.Get("/infrastructure/{id}", env.h.InfraDetail)
	env.router.Post("/infrastructure/{id}/hoses", env.h.InfraHosesCreateWeb)
	env.router.Post("/infrastructure/{id}/hose-successor", env.h.InfraHoseSuccessorWeb)
	post := func(path string, form url.Values) string {
		t.Helper()
		req := withUser(httptest.NewRequest("POST", path, strings.NewReader(form.Encode())), actor)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: Status %d %s", path, rec.Code, rec.Body.String())
		}
		loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
		return loc
	}
	get := func(path string) string { // Vorlagen liegen im Wurzelordner
		t.Helper()
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		oldI18n := i18nDir
		if i18nDir, err = filepath.Abs(i18nDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(filepath.Join(wd, "..", "..")); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(wd); i18nDir = oldI18n }()
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, withUser(httptest.NewRequest("GET", path, nil), actor))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: Status %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	count := env.count
	t.Cleanup(func() {
		_, _ = env.pool.Exec(ctx, `DELETE FROM maintenance_tasks WHERE infrastructure_id IN (SELECT id FROM infrastructure WHERE parent_id = $1::uuid)`, machine)
		_, _ = env.pool.Exec(ctx, `DELETE FROM infrastructure WHERE parent_id = $1::uuid`, machine)
	})

	viewer := env.user("hlfremd", "viewer", false)
	env.warm()
	admin := actor
	actor = &users.User{ID: viewer, Role: users.Role("viewer")}
	req := withUser(httptest.NewRequest("POST", "/infrastructure/"+machine+"/hoses", strings.NewReader(hoseForm(uuid.NewString(), "X").Encode())), actor)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: Status %d", rec.Code)
	}
	actor = admin

	token := uuid.NewString()
	loc := post("/infrastructure/"+machine+"/hoses", hoseForm(token, "HL-1", "HL-2"))
	if !strings.Contains(loc, "msg=") {
		t.Fatalf("Erfassen: %s", loc)
	}
	// zweites Absenden derselben Eingabe legt nichts an
	if loc := post("/infrastructure/"+machine+"/hoses", hoseForm(token, "HL-1", "HL-2")); !strings.Contains(loc, "err=") {
		t.Fatalf("doppelt: %s", loc)
	}
	if n := count(`SELECT count(*) FROM infrastructure WHERE parent_id = $1::uuid AND type::text = 'hose'`, machine); n != 2 {
		t.Fatalf("%d Schläuche", n)
	}
	var old string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM infrastructure WHERE parent_id = $1::uuid AND name = 'HL-1'`, machine).Scan(&old); err != nil {
		t.Fatal(err)
	}
	var repl time.Time
	if err := env.pool.QueryRow(ctx, `SELECT next_due FROM infra_obligations WHERE infrastructure_id = $1::uuid AND kind = 'replacement' AND create_task`, old).Scan(&repl); err != nil {
		t.Fatal(err)
	}
	if got := repl.Format("2006-01-02"); got != "2032-01-15" {
		t.Fatalf("Wechsel fällig %s", got)
	}
	if n := count(`SELECT count(*) FROM record_field_values v JOIN field_defs d ON d.id = v.field_id WHERE v.record_id = $1::uuid AND d.name IN ('Einbaudatum','Hersteller-/Chargennummer','Anschluss A Größe/Gewinde')`, old); n != 3 {
		t.Fatalf("%d Feldwerte", n)
	}

	page := get("/infrastructure/" + machine + "?tab=links")
	for _, want := range []string{"HL-1", "PHL-1", "15.01.2026", "15.01.2032", "data-hose-search"} {
		if !strings.Contains(page, want) {
			t.Fatalf("Liste ohne %q", want)
		}
	}

	f := url.Values{"token": {uuid.NewString()}, "name": {"HL-1b"}, "installed": {"2026-12-01"}, "made": {""}, "charge": {"NEU"}}
	// inzwischen umgehängt (zwischen Lesen und Sperre): abgelehnt, nichts geändert
	other := env.asset("HL-Andere", "device", "", "")
	infraBeforeCreateWrite = func() {
		_, _ = env.pool.Exec(ctx, `UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, old, other)
	}
	loc = post("/infrastructure/"+old+"/hose-successor", f)
	infraBeforeCreateWrite = nil
	if !strings.Contains(loc, "err=") || count(`SELECT count(*) FROM infrastructure WHERE id = $1::uuid AND active`, old) != 1 ||
		count(`SELECT count(*) FROM infrastructure WHERE name = 'HL-1b' AND parent_id IN ($1::uuid, $2::uuid)`, machine, other) != 0 {
		t.Fatalf("umgehängter Schlauch: %s", loc)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, old, machine); err != nil {
		t.Fatal(err)
	}
	// Lageplan: Fläche auf den alten Schlauch und sein eigener Plan wandern auf den Nachfolger
	for _, node := range []string{machine, old} {
		var pid string
		if err := env.pool.QueryRow(ctx, `INSERT INTO infra_plans (infrastructure_id, image, mime, width, height)
			VALUES ($1::uuid, '\x00', 'image/png', 1, 1) RETURNING id::text`, node).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if node == machine {
			if _, err := env.pool.Exec(ctx, `INSERT INTO infra_plan_areas (plan_id, target_id, points) VALUES ($1::uuid, $2::uuid, '[[0,0],[1,0],[1,1]]')`, pid, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.Set("token", uuid.NewString())
	loc = post("/infrastructure/"+old+"/hose-successor", f)
	if !strings.Contains(loc, "msg=") {
		t.Fatalf("Nachfolger: %s", loc)
	}
	if n := count(`SELECT count(*) FROM infrastructure WHERE id = $1::uuid AND NOT active`, old); n != 1 {
		t.Fatal("alter Schlauch noch aktiv")
	}
	var next string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM infrastructure WHERE parent_id = $1::uuid AND name = 'HL-1b' AND active AND location = 'PHL-1'`, machine).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT next_due FROM infra_obligations WHERE infrastructure_id = $1::uuid AND kind = 'replacement'`, next).Scan(&repl); err != nil {
		t.Fatal(err)
	}
	if got := repl.Format("2006-01-02"); got != "2032-12-01" {
		t.Fatalf("Wechsel des Nachfolgers %s", got)
	}
	if n := count(`SELECT count(*) FROM record_field_values v JOIN field_defs d ON d.id = v.field_id
		WHERE v.record_id = $1::uuid AND ((d.name = 'Anschluss A Größe/Gewinde' AND v.value = 'M22x1,5') OR (d.name = 'Hersteller-/Chargennummer' AND v.value = 'NEU'))`, next); n != 2 {
		t.Fatalf("Feldwerte des Nachfolgers: %d", n)
	}
	if a, p := count(`SELECT count(*) FROM infra_plan_areas WHERE target_id = $1::uuid`, next),
		count(`SELECT count(*) FROM infra_plans WHERE infrastructure_id = $1::uuid`, next); a != 1 || p != 1 {
		t.Fatalf("Lageplan nicht übertragen: Flächen %d, Pläne %d", a, p)
	}
	// ein zweiter Nachfolger für den stillgelegten Schlauch wird abgelehnt
	f.Set("token", uuid.NewString())
	if loc := post("/infrastructure/"+old+"/hose-successor", f); !strings.Contains(loc, "err=") {
		t.Fatalf("zweiter Nachfolger: %s", loc)
	}
}
