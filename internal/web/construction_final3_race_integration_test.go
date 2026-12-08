//go:build integration

package web

import (
	"context"
	"net/url"
	"testing"

	"pdh/internal/core/users"
)

// K4: Kopieren, Sammelanlegen und Anlegen unter einem Ziel prüfen unter der Bau-Sperre erneut. Wird das
// Ziel zwischen der ersten Prüfung und dem Schreiben zur Anlage im Bau, entsteht ohne Mitgliedschaft
// und Sonderrecht nichts darunter.
func TestConstructionFinal3WriteRecheck(t *testing.T) { constructionFinal3WriteRecheck(t) }

func constructionFinal3WriteRecheck(t *testing.T) {
	e := newInfraParentEnv(t)
	var made []string // nur die hier angelegten Anlagen werden beim Aufräumen zurückgesetzt
	mk := func(prefix, dept, parent string) string {
		id := e.infra(prefix, dept, parent)
		made = append(made, id)
		return id
	}
	a1 := mk("K4A ", "", "")
	src := mk("K4S ", "", "")
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "K4 Projekt "+e.sfx, e.user("k4cr", "viewer", false))
	role := "k4x" + e.sfx
	uid := e.user("k4u", role, false)
	e.grant(uid, "infrastructure.view", "", true)
	e.grant(uid, "infrastructure.edit", "", true)
	u := &users.User{ID: uid, Role: users.Role(role)}
	e.warm()
	t.Cleanup(func() {
		infraBeforeCreateWrite = nil
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = ANY($1::uuid[])`, made)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	cases := []struct {
		name, path string
		form       func(target string) url.Values
	}{
		{"Kopieren", "/infrastructure/" + src + "/copy", func(target string) url.Values {
			return url.Values{"target_id": {target}, "c_prefix": {"K4Kopie " + e.sfx}}
		}},
		{"Sammelanlegen", "/infrastructure/bulk", func(target string) url.Values {
			return url.Values{"parent_id": {target}, "l1_prefix": {"K4Sammel " + e.sfx}, "l1_type": {"plant"}}
		}},
		{"Anlegen", "/infrastructure", func(target string) url.Values {
			return url.Values{"parent_id": {target}, "name": {"K4Neu " + e.sfx}, "type": {"plant"}}
		}},
	}
	for _, c := range cases {
		target := mk("K4Ziel "+c.name+" ", "", a1)
		infraBeforeCreateWrite = func() { // „jemand anderes“ schaltet das Ziel in den Bau
			e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, target)
		}
		rec := e.post(u, c.path, c.form(target))
		infraBeforeCreateWrite = nil
		if !redirectErr(rec) {
			t.Errorf("%s: Ziel wurde zwischen Prüfung und Schreiben zur Anlage im Bau, trotzdem kein Fehler: %d %s", c.name, rec.Code, rec.Header().Get("Location"))
		}
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure WHERE parent_id = $1::uuid`, target).Scan(&n))
		if n != 0 {
			t.Errorf("%s: %d Anlagen unter dem Ziel im Bau angelegt", c.name, n)
		}
	}
	// ohne Wettlauf geht alles wie bisher
	ok := mk("K4OK ", "", a1)
	if rec := e.post(u, "/infrastructure", url.Values{"parent_id": {ok}, "name": {"K4Fein " + e.sfx}, "type": {"plant"}}); !redirectOK(rec) {
		t.Errorf("Anlegen ohne Wettlauf abgelehnt: %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

// A3: das Aufräumen des K4-Tests setzt nur die selbst angelegten Anlagen zurück, nicht fremde mit
// ähnlichem Namen.
func TestConstructionFinal3CleanupScope(t *testing.T) {
	other := newInfraParentEnv(t)
	proj := other.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "A3 Projekt "+other.sfx, other.user("a3cr", "viewer", false))
	foreign := other.infra("K4 fremd ", "", "")
	other.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, proj, foreign)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = other.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, foreign)
		_, _ = other.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, proj)
	})
	t.Run("K4", constructionFinal3WriteRecheck)
	var still bool
	other.must(other.pool.QueryRow(other.ctx, `SELECT construction_project_id IS NOT NULL FROM infrastructure WHERE id = $1::uuid`, foreign).Scan(&still))
	if !still {
		t.Error("das Aufräumen des K4-Tests hat eine fremde Anlage im Bau zurückgesetzt")
	}
}
