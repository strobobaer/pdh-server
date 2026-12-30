//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Eine aufgehobene Vormerkung steht in Auftrag und Protokoll als aufgehoben; ein Verweis auf ein fehlendes Gerät sagt das.
func TestITDeletionStateToday(t *testing.T) {
	f := newITDWeb(t)
	page := f.preview(nil, f.asset)
	if w := f.confirm(page, "mark", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("Vormerken: %d", w.Code)
	}
	body := func(path string) string { return f.call(f.boss, "GET", path, nil).Body.String() }
	if b := body(page); strings.Contains(b, "Vormerkung gilt nicht mehr") {
		t.Error("gültige Vormerkung als beendet gezeigt")
	}
	if w := f.call(f.boss, "POST", "/it/"+f.asset+"/unmark-web", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("Aufheben: %d", w.Code)
	}
	if b := body(page); !strings.Contains(b, "Vormerkung gilt nicht mehr") || !strings.Contains(b, "Durch diesen Auftrag wurde nichts gelöscht.") {
		t.Error("Auftrag: aufgehobene Vormerkung nicht genannt")
	}
	if b := body("/it/loeschungen"); !strings.Contains(b, ">aufgehoben<") {
		t.Error("Protokoll: aufgehoben fehlt")
	}
	// neu vorgemerkt: der erste Auftrag verweist auf den neueren
	next := f.preview(nil, f.asset)
	if w := f.confirm(next, "mark", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("neu vormerken: %d", w.Code)
	}
	if b := body(page); !strings.Contains(b, "Es gilt der neuere Auftrag.") {
		t.Error("erster Auftrag nennt den neueren nicht")
	}
	if b := body(next); strings.Contains(b, "Vormerkung gilt nicht mehr") {
		t.Error("neuer Auftrag gilt als beendet")
	}
	// Gerät heute in fremder Abteilung: beide Aufträge zeigen nur noch, was damals galt
	f.exec(`UPDATE it_assets SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f.asset, f.infraB)
	if b := body(page); strings.Contains(b, "Es gilt der neuere Auftrag.") || strings.Contains(b, "Vormerkung gilt nicht mehr") || strings.Contains(b, `href="/it/`+f.asset+`"`) || !strings.Contains(b, "vorgemerkt") {
		t.Error("Auftrag verrät den heutigen Stand ohne Recht am Gerät")
	}
	if b := body("/it/loeschungen"); strings.Contains(b, ">neu vorgemerkt<") || !strings.Contains(b, page) {
		t.Error("Protokoll verrät den heutigen Stand ohne Recht am Gerät")
	}
	// von einem Auftrag der fremden Abteilung gelöscht: ebenso; mit Recht dort steht es da
	other := f.id(`INSERT INTO it_deletions (origin, mode, filter, skipped, reason, user_id, user_name, state) VALUES ('sofort', 'einzeln', '', 0, 'Test', $1::uuid, 'Test', 'fertig') RETURNING id::text`, f.boss.ID)
	f.exec(`INSERT INTO it_deletion_assets (deletion_id, position, asset_id, name, department_ids, state) VALUES ($1::uuid, 1, $2::uuid, $3, ARRAY[$4::uuid], 'geloescht')`, other, f.asset, f.name, f.deptB)
	f.exec(`DELETE FROM it_assets WHERE id = $1::uuid`, f.asset)
	if b := body(page); strings.Contains(b, "Das IT-Asset gibt es nicht mehr.") {
		t.Error("Löschung in fremder Abteilung verraten")
	}
	f.give(f.boss, "it.admin", "")
	if b := body(page); !strings.Contains(b, "Das IT-Asset gibt es nicht mehr.") {
		t.Error("Löschung trotz Recht nicht genannt")
	}
	if w := f.call(f.boss, "GET", "/it/keine-kennung", nil); w.Header().Get("Location") != "/it?fehlt=1" {
		t.Errorf("ungültige Kennung: %d %q", w.Code, w.Header().Get("Location"))
	}
	w := f.call(f.boss, "GET", "/it/019b1f6e-7a10-7c3e-9d55-0f2f6a1c8b77", nil)
	if to := w.Header().Get("Location"); to != "/it?fehlt=1" || !strings.Contains(body(to), "Dieses IT-Asset gibt es nicht mehr.") {
		t.Errorf("fehlendes Gerät: %d %q", w.Code, to)
	}
	// Datenbank nicht erreichbar: eine Fehlerseite, nicht „gibt es nicht mehr“
	r := httptest.NewRequest("GET", "/it/"+f.asset, nil)
	ctx, stop := context.WithCancel(withAdminActor(context.WithValue(r.Context(), "user", f.boss), f.boss.ID, ""))
	stop()
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, r.WithContext(ctx))
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Location") != "" {
		t.Errorf("Datenbankfehler: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}
