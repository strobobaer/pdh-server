//go:build integration

// KI-Vorschlag für die Zuordnungsliste, Korrekturrunde: Sicht ohne Recht am Profil, anderer
// Typ, Verklemmung, Verwerfen im Wettlauf, Vorgabewert.
package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/extsync"
)

// Wer vorgeschlagen hat, aber das Recht am Profil nicht mehr hat (hier: das Profil zieht in
// eine andere Abteilung), sieht nur seinen Vorschlag – nie die jetzigen Zuordnungen.
func TestKIZuOwnerWithoutRight(t *testing.T) {
	e := newKizuEnv(t)
	e.entry("category", "2", e.catElektrik)
	e.entry("asset", "1", e.presse1)
	neu := "Neu " + e.sfx
	ki := e.editor("kizu-own", e.deptA, permSyncView, permSyncEdit, "infrastructure.edit", "infrastructure.view")
	pid := e.mustPropose(ki,
		map[string]any{"kind": "category", "foreign_key": "2", "target": e.cMN},
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, e.presse2N)},
		map[string]any{"kind": "asset", "foreign_key": "3", "target": e.path(e.halleN, neu), "create_type": "plant"})
	if body := e.page(ki, pid).Body.String(); !strings.Contains(body, e.catEN) || !strings.Contains(body, "/uebernehmen") {
		t.Fatal("mit Recht fehlt der jetzige Stand")
	}
	e.exec(`UPDATE sync_profiles SET department_id = $2::uuid, name = 'Geheimname ' || name, state = 'scharf' WHERE id = $1::uuid`, e.profile, e.deptB)
	check := func(what string) {
		t.Helper()
		rec := e.page(ki, pid)
		if rec.Code != 200 {
			t.Fatalf("%s: %d", what, rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{e.cMN, e.path(e.halleN, e.presse2N), e.path(e.halleN, neu), "siehst du nur den Vorschlag", "sieht den Vorschlag selbst unter „KI-Vorschläge“"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: Vorschlag ohne %q", what, want)
			}
		}
		for _, bad := range []string{e.catEN, e.path(e.halleN, e.presse1N), "Geheimname"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: Seite nennt %q", what, bad)
			}
		}
		body = body[strings.Index(body, `<div class="kiz">`):] // Inhalt der Seite, ohne Rahmen
		if i := strings.Index(body, "</main>"); i > 0 {
			body = body[:i]
		}
		for _, bad := range []string{"Bisher", "nicht zugeordnet", "seit dem Vorschlag geändert",
			"schon so zugeordnet", "gibt es inzwischen", "Scharf", "Entwurf", "/uebernehmen", `name="e"`, `name="a"`, `name="s_`} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: Seite zeigt %q", what, bad)
			}
		}
	}
	check("Abteilung gewechselt")
	e.exec(`UPDATE sync_map_entries SET target_id = $2::uuid WHERE profile_id = $1::uuid AND foreign_key = '1'`, e.profile, e.presse2)
	check("Nummer inzwischen gesetzt")
	if rec := e.apply(ki, pid, url.Values{"e": {"0"}}); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), e.catEN) || e.target("category", "2") != e.catElektrik {
		t.Errorf("übernehmen ohne Recht: %d", rec.Code)
	}
	if rec := e.apply(e.admin, pid, kizuForm(e.page(e.admin, pid).Body.String())); rec.Code != http.StatusSeeOther {
		t.Fatalf("Administrator: %d", rec.Code)
	}
	check("übernommen")
}

// Die neue Anlage gibt es inzwischen, aber mit anderem Typ: sie wird erst verwendet, wenn
// die Person sie bewusst anhakt.
func TestKIZuExistsWithOtherType(t *testing.T) {
	e := newKizuEnv(t)
	name, sub := "Neu "+e.sfx, "Teil "+e.sfx
	propose := func() string {
		return e.mustPropose(e.admin,
			map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, name), "create_type": "line"},
			map[string]any{"kind": "asset_part", "foreign_key": "2", "target": e.path(e.halleN, name, sub), "create_type": "device"},
			map[string]any{"kind": "asset", "foreign_key": "3", "target": e.path(e.halleN, e.presse1N)})
	}
	pid := propose()
	before := kizuForm(e.page(e.admin, pid).Body.String()) // alles angehakt, Anlage noch neu
	made := e.infra("NEU ", "", e.halle)
	e.exec(`UPDATE infrastructure SET type = 'device' WHERE id = $1::uuid`, made)
	// nach dem Öffnen der Seite entstanden: nicht still verwenden
	rec := e.apply(e.admin, pid, before)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "anderen Typ") || e.target("asset", "1")+e.target("asset", "3") != "" || e.child(made, sub) != "" {
		t.Fatalf("anderer Typ still verwendet: %d", rec.Code)
	}
	if f := kizuForm(rec.Body.String()); fmt.Sprint(f["e"]) != "[2]" || len(f["a"]) != 0 {
		t.Errorf("nach der Meldung angehakt: %v", f)
	}
	body := e.page(e.admin, pid).Body.String()
	form := kizuForm(body)
	if !strings.Contains(body, "Gibt es inzwischen mit einem anderen Typ: Gerät") || fmt.Sprint(form["e"]) != "[2]" || len(form["a"]) != 0 {
		t.Errorf("Seite: e=%v a=%v", form["e"], form["a"])
	}
	// nur das Vorausgewählte
	if rec = e.apply(e.admin, pid, form); rec.Code != http.StatusSeeOther || e.target("asset", "3") != e.presse1 || e.target("asset", "1") != "" || e.child(made, sub) != "" {
		t.Errorf("ohne Häkchen: %d", rec.Code)
	}
	// bewusst angehakt: die vorhandene Anlage wird verwendet, ihr Typ bleibt
	e.exec(`UPDATE sync_map_entries SET target_id = NULL WHERE profile_id = $1::uuid`, e.profile)
	e.exec(`UPDATE infrastructure SET name = 'weg' WHERE id = $1::uuid`, made)
	pid = propose()
	e.exec(`UPDATE infrastructure SET name = $2 WHERE id = $1::uuid`, made, name)
	form = kizuForm(e.page(e.admin, pid).Body.String())
	form["a"], form["e"] = []string{"0", "1"}, []string{"0", "1", "2"}
	if rec = e.apply(e.admin, pid, form); rec.Code != http.StatusSeeOther || e.target("asset", "1") != made || e.target("asset_part", "2") != e.child(made, sub) || e.child(made, sub) == "" {
		t.Errorf("bewusst angehakt: %d %.300s", rec.Code, rec.Body.String())
	}
	if e.count(`SELECT count(*) FROM infrastructure WHERE id = $1::uuid AND type = 'device'`, made) != 1 {
		t.Error("Typ der vorhandenen Anlage geändert")
	}
}

// Liegt die gleichnamige Anlage inzwischen in einer fremden Abteilung, nennt die Seite ihren
// Typ nicht.
func TestKIZuOtherTypeHidden(t *testing.T) {
	e := newKizuEnv(t)
	name := "Neu " + e.sfx
	ed := e.editor("kizu-typ", e.deptA, permSyncView, permSyncEdit, "infrastructure.edit", "infrastructure.view")
	pid := e.mustPropose(ed, map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, name), "create_type": "line"})
	made := e.infra("Neu ", e.deptB, e.halle)
	e.exec(`UPDATE infrastructure SET type = 'device' WHERE id = $1::uuid`, made)
	if body := e.page(ed, pid).Body.String(); strings.Contains(body, "mit einem anderen Typ") || strings.Contains(body, `name="a"`) || strings.Contains(body, `name="e"`) {
		t.Error("Typ einer nicht sichtbaren Anlage gezeigt oder Zeile wählbar")
	}
}

// Eine Verklemmung bricht die ganze Transaktion ab: einmal wiederholen, dann aufgeben.
func TestKIZuDeadlockRetry(t *testing.T) {
	e := newKizuEnv(t)
	fn := "kizu_dead_" + e.sfx
	// Die Zahl der Versuche zählt eine Sequenz (sie überlebt das Zurückrollen). Nummern
	// „d1-…“ melden beim ersten Versuch 40P01, „d9-…“ bei jedem.
	e.exec(`CREATE SEQUENCE ` + fn)
	e.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.foreign_key = 'd9-` + e.sfx + `' AND nextval('` + fn + `') > 0 OR NEW.foreign_key = 'd1-` + e.sfx + `' AND nextval('` + fn + `') = 1 THEN
			RAISE EXCEPTION 'deadlock detected' USING ERRCODE = '40P01'; END IF; RETURN NEW; END $$`)
	e.exec(`CREATE TRIGGER ` + fn + ` BEFORE INSERT ON sync_map_entries FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`() CASCADE`)
		_, _ = e.pool.Exec(context.Background(), `DROP SEQUENCE IF EXISTS `+fn)
	})
	run := func(key, name string) (*httptest.ResponseRecorder, string) {
		pid := e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": key, "target": e.path(e.halleN, name), "create_type": "plant"})
		return e.apply(e.admin, pid, kizuForm(e.page(e.admin, pid).Body.String())), pid
	}
	tries := func() int { return e.count(`SELECT last_value::int FROM ` + fn) }
	a, b := "Neu A "+e.sfx, "Neu B "+e.sfx
	if rec, _ := run("d1-"+e.sfx, a); rec.Code != http.StatusSeeOther || e.target("asset", "d1-"+e.sfx) != e.child(e.halle, a) ||
		e.count(`SELECT count(*) FROM infrastructure WHERE name = $1`, a) != 1 || tries() != 2 {
		t.Errorf("nach einer Verklemmung: %d, %d Versuche", rec.Code, tries())
	}
	start := tries()
	rec, pid := run("d9-"+e.sfx, b)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "Nichts gespeichert") || e.child(e.halle, b) != "" ||
		e.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, pid) != 1 {
		t.Errorf("immer verklemmt: %d", rec.Code)
	}
	if n := tries() - start; n != 2 {
		t.Errorf("%d Versuche, erwartet 2", n)
	}
}

// Verwerfen, während jemand gerade übernimmt oder verwirft: 409, nie „verworfen“.
func TestKIZuDiscardRace(t *testing.T) {
	e := newKizuEnv(t)
	const applied, gone = `UPDATE mcp_proposals SET applied_at = now() WHERE id = $1::uuid`, `DELETE FROM mcp_proposals WHERE id = $1::uuid`
	for _, c := range []struct{ name, kind, change string }{{"Liste übernommen", "sync_map", applied}, {"Liste verworfen", "sync_map", gone},
		{"Feldsatz übernommen", "fieldset", applied}, {"Feldsatz verworfen", "fieldset", gone}} {
		t.Run(c.name, func(t *testing.T) {
			var pid string
			if c.kind == "sync_map" {
				pid = e.mustPropose(e.admin, map[string]any{"kind": "category", "foreign_key": "9", "target": e.cMN})
			} else {
				pid = e.id(`INSERT INTO mcp_proposals (kind, user_id, payload, link_ref) VALUES ('fieldset', $1::uuid,
					'{"module":"infrastructure","name":"X","fields":[{"name":"A","type":"text"}]}', 'sync_profile:' || $2) RETURNING id::text`, e.admin, e.profile)
			}
			tx, err := e.pool.Begin(e.ctx)
			e.must(err)
			defer func() { _ = tx.Rollback(context.Background()) }()
			_, err = tx.Exec(e.ctx, c.change, pid)
			e.must(err)
			rec, done := httptest.NewRecorder(), make(chan struct{})
			req := e.req(e.admin, "POST", "/x", url.Values{}, pid)
			go func() { e.h.MCPProposalDiscardWeb(rec, req); close(done) }()
			waiting := false // bis das Löschen an der Zeilensperre steht
			for i := 0; i < 300 && !waiting; i++ {
				waiting = e.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'DELETE FROM mcp_proposals%'`) > 0
				time.Sleep(10 * time.Millisecond)
			}
			e.must(tx.Commit(e.ctx))
			<-done
			if !waiting {
				t.Error("das Löschen stand nie an der Sperre")
			}
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "inzwischen übernommen oder verworfen") {
				t.Errorf("%d %q", rec.Code, rec.Header().Get("Location"))
			}
		})
	}
}

// Vorgabewert „Anlage“ ist eine Nummer der Liste: er bleibt und zeigt auf das neue Ziel.
func TestKIZuAssetDefaultFollows(t *testing.T) {
	e := newKizuEnv(t)
	e.exec(`UPDATE sync_profiles SET defaults = '{"infrastructure_id":"2"}' WHERE id = $1::uuid`, e.profile)
	e.entry("asset", "2", e.presse1)
	pid := e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": "2", "target": e.path(e.halleN, e.presse2N)})
	if rec := e.apply(e.admin, pid, kizuForm(e.page(e.admin, pid).Body.String())); rec.Code != http.StatusSeeOther {
		t.Fatalf("%d", rec.Code)
	}
	prof, err := e.h.syncStore().GetProfile(e.ctx, e.profile)
	e.must(err)
	targets, err := e.h.syncStore().MapTargets(e.ctx, e.profile)
	e.must(err)
	if d := prof.Defaults["infrastructure_id"]; d != "2" || targets[extsync.KindAsset][d].ID != e.presse2 {
		t.Errorf("Vorgabe %q zeigt auf %q", d, targets[extsync.KindAsset][d].ID)
	}
}
