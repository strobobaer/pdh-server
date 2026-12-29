//go:build integration

// IT-Geräte und Messstellen an einer Anlage im Bau (Projektmodus B1, Aufgabe 8): Sie bleiben mit
// dem Fachrecht sichtbar (Entscheidung des Anwenders 05.12.2026), nennen ihre Anlage Nicht-Mitgliedern
// ohne Sonderrecht aber nur als „Pfad bis zum obersten Knoten – Im Bau“ – nirgends den Namen der
// Unteranlage, auch nicht in Attributen oder JSON; Verweis nur auf die Hinweisseite.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionExemptLabels
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/it"
)

func TestConstructionExemptLabels(t *testing.T) {
	e := newB5Env(t)
	tmpl := loadTestTemplates(t)
	roleX := "b8x" + e.sfx
	perms := func(uid string) {
		for _, p := range []string{"it.view", "it.edit", permEnergyView, permEnergyEdit} {
			e.grant(uid, p, "", true) // überall
		}
	}
	x := e.user("b8xx", roleX, false) // kein Mitglied, kein Sonderrecht
	perms(x)
	m := e.user("b8mm", roleX, false) // Mitglied
	perms(m)
	s := e.user("b8ss", roleX, false) // Sonderrecht ohne Mitgliedschaft
	perms(s)
	e.grant(s, permConstruction, "", true)

	g := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"B8 IT "+e.sfx, e.creator, e.presse)
	// Korrektur A9 K8: Gerät an der verborgenen Presse ohne die Kennung im eigenen Namen – die Suche
	// nach der Kennung trifft es nur über den Namen der Presse, die Kennung steht aber auch im
	// sichtbaren Pfad „B5 Halle … › B5 Linie … – Im Bau“
	g2 := e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"K8 Gerät", e.creator, e.presse)
	meter := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit) VALUES ($1, $2, $3::uuid, 'counter', 'kWh') RETURNING id::text`,
		"B8M-"+e.sfx, "B8 Zähler "+e.sfx, e.presse)
	_ = e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit) VALUES ($1, $2, $3::uuid, 'counter', 'kWh') RETURNING id::text`,
		"B8L-"+e.sfx, "B8 Zähler Linie "+e.sfx, e.linie)
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mqtt', $1, '{}', true) RETURNING id::text`, "B8 Conn "+e.sfx)
	esp := e.id(`INSERT INTO esppdh_devices (slug, name, infrastructure_id, connection_id, board_key, mqtt_password_enc)
		VALUES ($1, $1, $2::uuid, $3::uuid, 'esp32dev', 'x') RETURNING id::text`, "b8-"+e.sfx, e.presse, conn)
	// Import-Zuordnungen als Quellen der Messstellen: eine an der Presse (gesperrt), eine an der Halle
	mapP, mapH := "B8 QuelleP "+e.sfx, "B8 QuelleH "+e.sfx
	srcP := e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, created_by) VALUES ($1::uuid, $2, $3::uuid, $4, $5::uuid) RETURNING id::text`,
		conn, "b8/p/"+e.sfx, e.presse, mapP, e.creator)
	srcH := e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, created_by) VALUES ($1::uuid, $2, $3::uuid, $4, $5::uuid) RETURNING id::text`,
		conn, "b8/h/"+e.sfx, e.halle, mapH, e.creator)
	// Messstelle an der Halle, schon vor dem Projektmodus an die Quelle der Presse gebunden
	bound := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind, unit, import_mapping_id) VALUES ($1, $2, $3::uuid, 'counter', 'kWh', $4::uuid) RETURNING id::text`,
		"B8B-"+e.sfx, "B8 Zähler gebunden "+e.sfx, e.halle, srcP)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM energy_meters WHERE meter_key LIKE $1`, "B8%-"+e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_mappings WHERE id = ANY($1::uuid[])`, []string{srcP, srcH})
		_, _ = e.pool.Exec(bg, `DELETE FROM esppdh_devices WHERE id = $1::uuid`, esp)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM energy_meters WHERE infrastructure_id = ANY($1::uuid[])`, []string{e.halle, e.linie, e.presse})
		_, _ = e.pool.Exec(bg, `DELETE FROM it_assets WHERE id = ANY($1::uuid[])`, []string{g, g2})
	})
	e.member(m)
	e.build()
	e.warm()
	t.Chdir("../..") // Seitenvorlagen per ParseFiles

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret, tmpl: tmpl,
		it: it.NewService(it.NewRepository(e.pool))}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}

	web := chi.NewRouter()
	web.Get("/it", h.ITPage)
	web.Get("/it/{id}", h.ITDetail)
	web.Post("/it/{id}/edit-web", h.ITEditWeb)
	web.Get("/a/labels", h.AssetLabelsPage)
	web.Get("/a/{id}", h.AssetInfoPage)
	web.Get("/energy/meters", h.EnergyMetersPage)
	web.Post("/energy/meters/save-web", h.EnergyMeterSaveWeb)
	web.Get("/time/it-assets", h.TimeITAssets)
	webScoped := h.DepartmentScopeMiddleware(h.ConstructionInfraMiddleware(web))
	root := h.PermissionGateMiddleware(h.ConstructionWriteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, _ := h.requestCredentials(r)
		u, err := h.users.GetByID(r.Context(), uid)
		if err != nil || u == nil {
			http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
			return
		}
		webScoped.ServeHTTP(w, withUser(r, u))
	})))
	do := func(uid, method, path, ctype string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	get := func(uid, path string) *httptest.ResponseRecorder { return do(uid, http.MethodGet, path, "", nil) }
	name := func(id string) string { return e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, id) }
	halleName, linieName, presseName := name(e.halle), name(e.linie), name(e.presse)
	label := halleName + " › " + linieName + " – Im Bau"

	type page struct{ name, path string }
	pages := []page{
		{"IT-Liste", "/it"},
		{"IT-Detail", "/it/" + g},
		{"QR-Infoseite", "/a/" + g},
		{"Etiketten", "/a/labels?size=62x50&it=" + g},
		{"Messstellen", "/energy/meters"},
		{"Messstellen Filter Presse", "/energy/meters?infra=" + e.presse},
	}

	// Auf dem Etikett darf jeder Name umbrochen sein.
	has := func(page, body, want string) bool {
		if page == "Etiketten" {
			flat := strings.NewReplacer(" › ", "", "\n", "", " ", "", "-", "")
			body, want = flat.Replace(body), flat.Replace(want)
		}
		return strings.Contains(body, want)
	}

	// Nicht-Mitglied: überall „… Linie – Im Bau“, nirgends „Presse“, kein Verweis außer auf die Hinweisseite
	for _, p := range pages {
		rec := get(x, p.path)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Errorf("X %s: HTTP %d %.300s", p.name, rec.Code, body)
			continue
		}
		if !has(p.name, body, label) {
			t.Errorf("X %s: %q fehlt", p.name, label)
		}
		for _, bad := range []string{presseName, "B5 Presse", "/a/" + e.presse, "/infrastructure/" + e.presse, "/a/" + e.linie} {
			if i := strings.Index(body, bad); i >= 0 {
				t.Errorf("X %s: enthält %q (…%s…)", p.name, bad, body[max(0, i-100):min(len(body), i+len(bad)+40)])
			}
		}
	}
	if body := get(x, "/a/"+g).Body.String(); !strings.Contains(body, `href="/infrastructure/`+e.linie+`"`) {
		t.Error("X QR-Infoseite: Verweis auf die Hinweisseite der Linie fehlt")
	}
	// Filter nach der Presse wirkt wie ein Filter nach der Linie (ganzer Teilbaum)
	if body := get(x, "/energy/meters?infra="+e.presse).Body.String(); !strings.Contains(body, "B8L-"+e.sfx) || !strings.Contains(body, "B8M-"+e.sfx) {
		t.Error("X Messstellen Filter Presse: nicht wie Filter nach dem obersten Knoten (beide Messstellen)")
	}
	// Suche nach dem Namen der Presse verrät keine Messstelle
	if body := get(x, "/energy/meters?q="+url.QueryEscape(presseName)).Body.String(); strings.Contains(body, "B8M-"+e.sfx) {
		t.Error("X Messstellen-Suche nach dem Namen der Presse findet die Messstelle")
	}

	// Speichern ohne Anlagenwechsel gelingt, Wechsel auf die Linie und Neuanlage an der Presse nicht
	const formCT = "application/x-www-form-urlencoded"
	edit := func(uid, infra, newName string) *httptest.ResponseRecorder {
		return do(uid, http.MethodPost, "/it/"+g+"/edit-web", formCT, []byte(url.Values{"name": {newName}, "type": {"server"}, "infrastructure_id": {infra}}.Encode()))
	}
	if rec := edit(x, e.presse, "B8 IT neu "+e.sfx); rec.Code != http.StatusFound {
		t.Errorf("X IT-Gerät speichern (Anlage gleich): HTTP %d %.300s", rec.Code, rec.Body.String())
	} else if got := e.id(`SELECT name FROM it_assets WHERE id = $1::uuid`, g); got != "B8 IT neu "+e.sfx {
		t.Errorf("X IT-Gerät speichern: Name %q", got)
	}
	if rec := edit(x, e.linie, "B8 IT Linie"); rec.Code != http.StatusForbidden {
		t.Errorf("X IT-Gerät an die Linie: HTTP %d statt 403", rec.Code)
	}
	if got := e.id(`SELECT infrastructure_id::text FROM it_assets WHERE id = $1::uuid`, g); got != e.presse {
		t.Errorf("X IT-Gerät: Anlage %s statt Presse", got)
	}
	meterBody := func(id, key, infra string) []byte {
		return []byte(`{"id":"` + id + `","key":"` + key + `","name":"B8 Zähler neu","infrastructure_id":"` + infra + `","unit":"kWh","kind":"counter","factor":1,"export":false,"active":true}`)
	}
	if rec := do(x, http.MethodPost, "/energy/meters/save-web", "application/json", meterBody(meter, "B8M-"+e.sfx, e.presse)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Errorf("X Messstelle speichern (Anlage gleich): HTTP %d %.300s", rec.Code, rec.Body.String())
	} else if got := e.id(`SELECT name FROM energy_meters WHERE id = $1::uuid`, meter); got != "B8 Zähler neu" {
		t.Errorf("X Messstelle speichern: Name %q", got)
	}
	if rec := do(x, http.MethodPost, "/energy/meters/save-web", "application/json", meterBody("", "B8N-"+e.sfx, e.presse)); rec.Code != http.StatusForbidden {
		t.Errorf("X neue Messstelle an der Presse: HTTP %d statt 403", rec.Code)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM energy_meters WHERE meter_key = $1`, "B8N-"+e.sfx).Scan(&n))
	if n != 0 {
		t.Error("X neue Messstelle an der Presse angelegt")
	}

	// Zeiterfassung, Auswahl „IT-Asset“ (JSON): Anlage nur als „… – Im Bau“, keine Suche über den Namen der Presse
	if rec := get(x, "/time/it-assets?q="+url.QueryEscape("B8 IT neu "+e.sfx)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), g) ||
		!strings.Contains(rec.Body.String(), label) || strings.Contains(rec.Body.String(), presseName) {
		t.Errorf("X IT-Assets der Zeiterfassung: HTTP %d %.400s", rec.Code, rec.Body.String())
	}
	if body := get(x, "/time/it-assets?q="+url.QueryEscape(presseName)).Body.String(); strings.Contains(body, g) || strings.Contains(body, presseName) {
		t.Errorf("X IT-Assets der Zeiterfassung: Suche nach dem Namen der Presse findet das Gerät: %.400s", body)
	}
	if body := get(m, "/time/it-assets?q="+url.QueryEscape(presseName)).Body.String(); !strings.Contains(body, g) || !strings.Contains(body, presseName) {
		t.Errorf("M IT-Assets der Zeiterfassung: Suche nach der Presse: %.400s", body)
	}
	// K8: Wortteil im verborgenen Namen UND im sichtbaren Pfad – das Gerät bleibt verborgen
	if body := get(x, "/time/it-assets?q="+url.QueryEscape(e.sfx)).Body.String(); strings.Contains(body, g2) {
		t.Errorf("X IT-Assets der Zeiterfassung: Suche nach einem Wortteil des sichtbaren Pfads findet das Gerät der Presse: %.400s", body)
	}
	if body := get(m, "/time/it-assets?q="+url.QueryEscape(e.sfx)).Body.String(); !strings.Contains(body, g2) {
		t.Errorf("M IT-Assets der Zeiterfassung: Mitglied findet das Gerät der Presse nicht: %.400s", body)
	}

	// Quellen der Messstellen: Zuordnungen an der Presse weder anbieten noch neu binden lassen
	mbody := get(x, "/energy/meters").Body.String()
	if strings.Contains(mbody, mapP) {
		t.Error("X Messstellen: Quelle an der Presse wird mit Namen angeboten bzw. gezeigt")
	}
	if !strings.Contains(mbody, mapH) {
		t.Error("X Messstellen: Quelle an der Halle fehlt in der Auswahl")
	}
	if !strings.Contains(mbody, `value="`+srcP+`"`) || !strings.Contains(mbody, "Quelle an einer Anlage im Bau") {
		t.Error("X Messstellen: gebundene Quelle der Presse fehlt neutral in der Auswahl (Speichern ohne Änderung)")
	}
	if body := get(x, "/energy/meters?q="+url.QueryEscape(mapP)).Body.String(); strings.Contains(body, "B8B-"+e.sfx) {
		t.Error("X Messstellen-Suche nach dem Namen der Quelle an der Presse findet die Messstelle")
	}
	srcBody := func(id, key, infra, src string) []byte {
		return []byte(`{"id":"` + id + `","key":"` + key + `","name":"B8 Zähler Quelle","infrastructure_id":"` + infra + `","source_id":"` + src + `","unit":"kWh","kind":"counter","factor":1,"export":false,"active":true}`)
	}
	if rec := do(x, http.MethodPost, "/energy/meters/save-web", "application/json", srcBody("", "B8Q-"+e.sfx, e.halle, srcP)); rec.Code != http.StatusForbidden {
		t.Errorf("X neue Messstelle mit Quelle an der Presse (Kennung von Hand): HTTP %d statt 403 %.200s", rec.Code, rec.Body.String())
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM energy_meters WHERE meter_key = $1`, "B8Q-"+e.sfx).Scan(&n))
	if n != 0 {
		t.Error("X Messstelle mit Quelle an der Presse angelegt")
	}
	if rec := do(x, http.MethodPost, "/energy/meters/save-web", "application/json", srcBody(meter, "B8M-"+e.sfx, e.presse, srcP)); rec.Code != http.StatusForbidden {
		t.Errorf("X Messstelle auf die Quelle an der Presse umstellen: HTTP %d statt 403", rec.Code)
	}
	if rec := do(x, http.MethodPost, "/energy/meters/save-web", "application/json", srcBody(bound, "B8B-"+e.sfx, e.halle, srcP)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Errorf("X gebundene Messstelle ohne Änderung der Quelle speichern: HTTP %d %.300s", rec.Code, rec.Body.String())
	}
	if rec := do(x, http.MethodPost, "/energy/meters/save-web", "application/json", srcBody(bound, "B8B-"+e.sfx, e.halle, srcH)); rec.Code != http.StatusOK {
		t.Errorf("X gebundene Messstelle auf die Quelle der Halle umstellen: HTTP %d %.300s", rec.Code, rec.Body.String())
	}
	if got := e.id(`SELECT COALESCE(import_mapping_id::text, '') FROM energy_meters WHERE id = $1::uuid`, bound); got != srcH {
		t.Errorf("X gebundene Messstelle: Quelle %s statt der Halle", got)
	}
	if rec := do(m, http.MethodPost, "/energy/meters/save-web", "application/json", srcBody(bound, "B8B-"+e.sfx, e.halle, srcP)); rec.Code != http.StatusOK {
		t.Errorf("M Messstelle an die Quelle der Presse binden: HTTP %d %.300s", rec.Code, rec.Body.String())
	}
	if body := get(m, "/energy/meters").Body.String(); !strings.Contains(body, mapP) {
		t.Error("M Messstellen: Quelle an der Presse fehlt")
	}

	// ESPPDH-Gerät an der Presse: die Ausnahme greift nicht zu weit
	xu := &users.User{ID: x, Role: users.Role(roleX)}
	mu := &users.User{ID: m, Role: users.Role(roleX)}
	if h.scopeAllowedIDs(withUser(httptest.NewRequest(http.MethodGet, "/import/esppdh", nil), xu), esppdhRef).OK(esp) {
		t.Error("X: ESPPDH-Gerät an der Presse in der Liste")
	}
	if !h.scopeAllowedIDs(withUser(httptest.NewRequest(http.MethodGet, "/import/esppdh", nil), mu), esppdhRef).OK(esp) {
		t.Error("M: ESPPDH-Gerät an der Presse fehlt")
	}

	// Mitglied und Sonderrecht: der volle Name bzw. Pfad, kein „Im Bau“-Ersatz
	for _, who := range []struct{ n, uid string }{{"M", m}, {"S", s}} {
		for _, p := range pages {
			rec := get(who.uid, p.path)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !has(p.name, body, presseName) || has(p.name, body, label) {
				t.Errorf("%s %s: HTTP %d, Presse da: %v, Ersatz da: %v", who.n, p.name, rec.Code, has(p.name, body, presseName), has(p.name, body, label))
			}
		}
		if body := get(who.uid, "/a/"+g).Body.String(); !strings.Contains(body, linieName+" › "+presseName) {
			t.Errorf("%s QR-Infoseite: voller Pfad fehlt", who.n)
		}
	}
}
