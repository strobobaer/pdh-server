//go:build integration

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/itdelete"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/it"
	"pdh/pkg/database"
)

// IT-Asset endgültig löschen: nur mit it.admin für die Abteilung, nur ohne Verweise; erfasst wird im
// neuen Rahmen mit Weiterleitung zum Gerät, Fehler kommen im Kopf X-PDH-Error.
func TestITDeleteAndCreateNewFrame(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	e.h.it = it.NewService(it.NewRepository(e.pool))
	var dept string
	if err := e.pool.QueryRow(t.Context(), `SELECT COALESCE(department_id::text, '') FROM infrastructure WHERE id = $1::uuid`, e.infraA).Scan(&dept); err != nil || dept == "" {
		t.Fatal("Abteilung der Anlage fehlt", err)
	}
	boss := e.person("vf_itd1", e.role("vf_itdr", map[string]string{"it.view": dept, "it.edit": dept, "it.admin": dept}))
	editor := e.person("vf_itd2", e.role("vf_itde", map[string]string{"it.view": dept, "it.edit": dept}))
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{boss.ID, editor.ID})
	name := "ITDEL" + e.sfx
	t.Cleanup(func() {
		e.exec(`DELETE FROM tasks WHERE title = $1`, name)
		e.exec(`DELETE FROM it_assets WHERE name LIKE $1`, name+"%")
	})
	del := func(u any, id string) (int, string) {
		who := boss
		if u == "editor" {
			who = editor
		}
		w := e.do(e.h.ITDeleteWeb, "POST", "/it/"+id+"/delete-web", who, map[string]string{"id": id}, url.Values{})
		return w.Code, w.Body.String()
	}

	// Erfassen: Weiterleitung statt Tabellenzeile; ungültige Kategorie legt nichts an
	w := e.do(e.h.ITCreate, "POST", "/it", boss, nil, url.Values{"name": {name}, "type": {"server"}, "infrastructure_id": {e.infraA}})
	id := strings.TrimPrefix(w.Header().Get("HX-Redirect"), "/it/")
	if w.Code != http.StatusOK || !bareUUIDRe.MatchString(id) || w.Body.Len() > 0 {
		t.Fatalf("Erfassen: %d %q %s", w.Code, w.Header().Get("HX-Redirect"), w.Body.String())
	}
	bad := e.do(e.h.ITCreate, "POST", "/it", boss, nil, url.Values{"name": {name + "x"}, "type": {"gibtsnicht"}, "infrastructure_id": {e.infraA}})
	if bad.Header().Get("X-PDH-Error") == "" || bad.Header().Get("HX-Reswap") != "none" || bad.Header().Get("HX-Redirect") != "" {
		t.Errorf("Fehler beim Erfassen ohne Meldung: %v", bad.Header())
	}

	// Rechte
	foreign := e.id(`INSERT INTO it_assets (name, type, status, infrastructure_id, created_by) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`, name+"f", e.infraB, boss.ID)
	if code, _ := del("editor", id); code != http.StatusForbidden {
		t.Errorf("Löschen mit it.edit: %d", code)
	}
	if code, _ := del("boss", foreign); code != http.StatusForbidden {
		t.Errorf("Löschen in fremder Abteilung: %d", code)
	}

	// „Löschen“ öffnet nur die Übersicht; gelöscht wird erst mit Grund und Kennwort (it_deletion_integration_test.go)
	if code, text := del("boss", id); code != http.StatusSeeOther {
		t.Errorf("Übersicht öffnen: %d %s", code, text)
	}
	if n := itCount(t, e.pool, `SELECT count(*) FROM it_assets WHERE id = $1::uuid`, id); n != 1 {
		t.Fatal("ohne Bestätigung gelöscht")
	}
	depts, infra, err := e.h.recordScopeErr(t.Context(), "it_asset", id)
	e.must(err)
	stand, err := itdelete.AssetStand(t.Context(), e.pool, id)
	e.must(err)
	e.must(pgx.BeginFunc(t.Context(), e.pool, func(tx pgx.Tx) error {
		_, err := itDeleteTx(t.Context(), tx, id, boss, itDeleteScope{depts, infra}, stand, nil)
		return err
	}))
	if n := itCount(t, e.pool, `SELECT count(*) FROM it_assets WHERE id = $1::uuid`, id); n != 0 {
		t.Error("Gerät steht noch da")
	}
	if n := itCount(t, e.pool, `SELECT count(*) FROM record_history WHERE ref_type = 'it_asset' AND ref_id = $1::uuid AND action = 'deleted'`, id); n != 1 {
		t.Error("kein Eintrag im Verlauf")
	}
	// Wer vorher geprüft hat und erst jetzt schreibt, hinterlässt nichts
	var gone *database.Refusal
	if err := timecheck.TargetGone(t.Context(), e.pool, "it_asset", id); !errors.As(err, &gone) {
		t.Errorf("Terminal-Arbeit auf gelöschtes Gerät: %v", err)
	}
	for _, ref := range []string{"it_asset", "it"} {
		if err := attachments.NewRepository(e.pool).Save(context.Background(), &attachments.Attachment{RefType: ref, RefID: id, Filename: "x.txt", Filepath: "it/x.txt", Mimetype: "text/plain", CreatedBy: boss.ID}); !errors.As(err, &gone) {
			t.Errorf("Anhang (%s) an gelöschtem Gerät: %v", ref, err)
		}
	}
	if n := itCount(t, e.pool, `SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, id); n != 0 {
		t.Errorf("%d verwaiste Anhänge", n)
	}
	if code, _ := del("boss", id); code != http.StatusNotFound && code != http.StatusForbidden {
		t.Errorf("zweites Löschen: %d", code)
	}
}

// Jeder Fremdschlüssel auf it_assets steht in der Sperrliste oder gehört zum Gerät – eine neue Tabelle
// darf beim Löschen nicht still ihr Gerät verlieren.
func TestITDeleteCoversForeignKeys(t *testing.T) {
	e := newKVPEnv(t)
	known := map[string]bool{"it_asset_ports": true, "it_net_alarm_state": true}
	for _, ref := range itDeleteRefs {
		known[ref.table] = true
		itCount(t, e.pool, `SELECT count(*) FROM `+ref.table+` WHERE `+ref.cond, "00000000-0000-0000-0000-000000000001") // Spalten vorhanden
	}
	rows, err := e.pool.Query(t.Context(), `SELECT conrelid::regclass::text FROM pg_constraint WHERE confrelid = 'it_assets'::regclass AND contype = 'f'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}
		if !known[table] {
			t.Errorf("%s verweist auf it_assets, fehlt aber in itDeleteRefs", table)
		}
	}
}

func itCount(t *testing.T, pool *pgxpool.Pool, q string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}
