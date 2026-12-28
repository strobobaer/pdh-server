//go:build integration

// „Sperre aufheben“ auf der Verwaltungsseite (0.82.464): löst eine Sperre aus domainctl auch ohne domainctl.
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func TestDirectoryUnlockButton(t *testing.T) {
	e := newDirEnv(t)
	e.inRepoRoot()
	e.exec(`INSERT INTO roles (key, label, level) VALUES ($1, $1, 90)`, e.role)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE users SET role = 'viewer' WHERE role = $1`, e.role)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, e.role)
	})
	boss := e.member("dirub", e.role) // beide Rechte
	e.grant(boss, "system.manage_users", "", true)
	e.grant(boss, permDirectorySync, "", true)
	onlyUsers := e.member("dirum", e.role)
	e.grant(onlyUsers, "system.manage_users", "", true)
	onlySync := e.member("dirus", e.role)
	e.grant(onlySync, permDirectorySync, "", true)
	admin := e.member("dirua", "admin")

	act := e.member("dirun", "viewer")
	actStand := e.link(act)
	cp, _ := e.newCopy("diruc")
	copyID := cp["id"].(string)
	e.warm()

	lock := func(id, stand string) map[string]any {
		t.Helper()
		code, out := e.call("PATCH", "/benutzer/"+id, `{"gesperrt":true}`, stand)
		if code != http.StatusOK || out["zustand"] != "gesperrt" {
			t.Fatalf("sperren: %d %v", code, out)
		}
		return out
	}
	post := func(uid, role, target string) *httptest.ResponseRecorder {
		r := e.req("POST", "/users/"+target+"/sperre-aufheben", uid, nil)
		if role != "" {
			r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(role)}))
		}
		return e.serve("/users/{id}/sperre-aufheben", e.h.DirectoryUnlockWeb, r)
	}
	history := func(id, by string) string {
		return e.id(`SELECT count(*)::text FROM record_history WHERE ref_type = 'user' AND ref_id = $1::uuid AND field_name = 'active' AND created_by = $2::uuid`, id, by)
	}
	locked := lock(act, actStand)
	lock(copyID, cp["stand"].(string))

	// ohne beide Rechte: 403, nichts geändert
	before, beforeCopy := e.row(act), e.row(copyID)
	for name, uid := range map[string]string{"nur Benutzer verwalten": onlyUsers, "nur Abgleich": onlySync} {
		if w := post(uid, "", act); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	// am Spiegel nichts
	e.h.SetMirror(MirrorInfo{On: true})
	if w := post(boss, "", act); w.Code != http.StatusConflict {
		t.Errorf("Spiegel: %d", w.Code)
	}
	e.h.SetMirror(MirrorInfo{})
	if e.row(act) != before || e.row(copyID) != beforeCopy {
		t.Fatalf("schon geändert: %s / %s", e.row(act), e.row(copyID))
	}

	// Seite und Widget
	page := e.serve("/admin/domainctl", e.h.DirectoryAdminPage, e.req("GET", "/admin/domainctl", boss, nil)).Body.String()
	for _, id := range []string{act, copyID} {
		if !strings.Contains(page, `action="/users/`+id+`/sperre-aufheben"`) {
			t.Errorf("Knopf fehlt für %s", id)
		}
	}
	data, err := loadStatDirectory(e.h, e.ctx, admin, WidgetInstance{}, nil)
	e.must(err)
	if sub := data.(statData).Sub; !strings.Contains(sub, "gesperrt") {
		t.Errorf("Widget: %q", sub)
	}

	// aktives Konto: wieder aktiv, Verlauf mit der handelnden Person
	if w := post(boss, "", act); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "note=") {
		t.Fatalf("aufheben: %d %s", w.Code, w.Body.String())
	}
	if got := e.row(act); !strings.Contains(got, "|viewer|t|f||") {
		t.Errorf("aktiv erwartet: %s", got)
	}
	if n := history(act, boss); n != "1" {
		t.Errorf("Verlauf: %s", n)
	}
	// domainctl sieht den neuen Stand: der alte ist veraltet, „nicht gesperrt“ ändert nichts
	if code, _ := e.call("PATCH", "/benutzer/"+act, `{"gesperrt":false}`, locked["stand"].(string)); code != http.StatusPreconditionFailed {
		t.Errorf("alter Stand: %d", code)
	}
	now := e.brief(act)
	if now["zustand"] != "aktiv" {
		t.Fatalf("Stand: %v", now)
	}
	if code, out := e.call("PATCH", "/benutzer/"+act, `{"gesperrt":false}`, now["stand"].(string)); code != 200 || out["zustand"] != "aktiv" {
		t.Errorf("danach: %d %v", code, out)
	}

	// Kopie: wieder Kopie, nie aktiv; Nextcloud-Konto einmal freigeben
	if w := post(boss, "", copyID); w.Code != http.StatusSeeOther {
		t.Fatalf("Kopie: %d %s", w.Code, w.Body.String())
	}
	if got := e.row(copyID); !strings.Contains(got, "|f|t||") {
		t.Errorf("Kopie erwartet: %s", got)
	}
	if v := e.id(`SELECT directory_nc_release::text FROM users WHERE id = $1::uuid`, copyID); v != "true" {
		t.Errorf("Freigabe Nextcloud: %s", v)
	}
	if e.brief(copyID)["zustand"] != "kopie" {
		t.Error("Stand: keine Kopie")
	}

	// nicht gesperrt (aktiv, Kopie, im PDH gesperrt): keine Änderung, kein Verlauf
	own := e.member("dirup", "viewer")
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, own)
	for name, id := range map[string]string{"aktiv": act, "kopie": copyID, "im PDH gesperrt": own} {
		was, n := e.row(id), history(id, boss)
		if w := post(boss, "", id); w.Code != http.StatusSeeOther {
			t.Errorf("%s: %d", name, w.Code)
		}
		if e.row(id) != was || history(id, boss) != n {
			t.Errorf("%s geändert: %s", name, e.row(id))
		}
	}

	// inzwischen geschützt (domainctl kann nicht mehr): nur ein Administrator
	prot := e.member("dirux", "viewer")
	lock(prot, e.link(prot))
	e.exec(`UPDATE users SET extra_role = 'keyuser' WHERE id = $1::uuid`, prot)
	high := e.member("diruh", "viewer") // Rolle inzwischen Administrator
	lock(high, e.link(high))
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, high)
	for name, id := range map[string]string{"Zusatzrolle": prot, "Administrator": high} {
		if w := post(boss, "", id); w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Administrator: %d", name, w.Code)
		}
		if got := e.row(id); !strings.Contains(got, "|f|f|aktiv|") {
			t.Errorf("%s verändert: %s", name, got)
		}
		if w := post(admin, "admin", id); w.Code != http.StatusSeeOther {
			t.Errorf("%s durch Administrator: %d %s", name, w.Code, w.Body.String())
		}
		if got := e.row(id); !strings.Contains(got, "|t|f||") {
			t.Errorf("%s nach Aufheben: %s", name, got)
		}
	}
}
