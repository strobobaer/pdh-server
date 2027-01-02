//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestAppStart ./internal/web/

package web

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Startbildschirm der App, Werkzeuge ansehen, grob anlegen mit Meldung an die verantwortliche Person (app_cockpit.go, app_create.go).

func newAppStartEnv(t *testing.T, perms ...string) *appStockEnv {
	s := newAppStockEnv(t, perms...)
	r := s.router.(chi.Router)
	r.With(s.h.AppAuth).Get("/api/app/v1/cockpit", s.h.AppCockpitAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/work", s.h.AppWorkAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/work/open", s.h.AppWorkOpenAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/assign", s.h.AppAssignListAPI)
	r.With(s.h.AppAuth, s.h.AppWrite).Post("/api/app/v1/assign/{type}/{id}", s.h.AppAssignAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/tooling", s.h.AppToolingListAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/tooling/{id}", s.h.AppToolingDetailAPI)
	r.With(s.h.AppAuth).Get("/api/app/v1/new/{area}", s.h.AppCreateInfoAPI)
	r.With(s.h.AppAuth, s.h.AppWrite).Post("/api/app/v1/new/{area}", s.h.AppCreateAPI)
	r.With(s.h.AppAuthPhoto, s.h.AppWrite).Post("/api/app/v1/new/{area}/{id}/photo", s.h.AppCreatePhotoAPI)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = s.pool.Exec(bg, `DELETE FROM user_widget_layouts WHERE user_id = $1::uuid`, s.uid)
		_, _ = s.pool.Exec(bg, `DELETE FROM record_history WHERE created_by = $1::uuid`, s.uid)
		_, _ = s.pool.Exec(bg, `DELETE FROM attachments WHERE created_by = $1::uuid`, s.uid)
	})
	return s
}

func (s *appStockEnv) tiles() map[string]map[string]any {
	s.t.Helper()
	out := map[string]map[string]any{}
	for _, x := range s.lib("cockpit", 200)["tiles"].([]any) {
		m := x.(map[string]any)
		if m["failed"] == true {
			s.t.Errorf("kachel %v ohne Zahl", m["key"])
		}
		out[m["key"].(string)] = m
	}
	return out
}

func (s *appStockEnv) create(area string, want int, body map[string]any, once string) map[string]any {
	s.t.Helper()
	rec, m := s.post("/api/app/v1/new/"+area, body, once)
	if rec.Code != want {
		s.t.Fatalf("%s %v: %d statt %d: %v", area, body, rec.Code, want, m)
	}
	return m
}

func (s *appStockEnv) photo(area, id string, data []byte) int {
	s.t.Helper()
	req := appSignedRequest(s.t, s.key, "POST", "/api/app/v1/new/"+area+"/"+id+"/photo", data, time.Now(), s.nonce())
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	req.Header.Set("Authorization", "PDHApp "+s.token)
	req.Header.Set("X-PDH-App-Version", "1.8.0")
	req.Header.Set("X-PDH-Once", s.once())
	req.RemoteAddr = "192.0.2.77:5000"
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec.Code
}

// notes: Nachrichten des PDH an die Person, die text enthalten.
func (s *appStockEnv) notes(uid, text string) int {
	s.t.Helper()
	return s.count(`SELECT COUNT(*) FROM chat_messages m WHERE m.body LIKE '%'||$2||'%'
		AND EXISTS (SELECT 1 FROM chat_members c WHERE c.conversation_id = m.conversation_id AND c.user_id = $1::uuid)`, uid, text)
}

func TestAppStartTiles(t *testing.T) {
	s := newAppStartEnv(t, "inventory.view")
	s.deny(permToolingView, "equipment.view", "infrastructure.view")
	s.seed()
	got := s.tiles()
	for _, k := range []string{"fault", "task", "maintenance", "mine", "stock", "time"} {
		if got[k] == nil {
			t.Errorf("kachel %s fehlt", k)
		}
	}
	if got["tooling"] != nil || got["equipment"] != nil || got["ticket"] != nil {
		t.Errorf("kachel ohne Recht oder außerhalb der Vorgabe: %v", got)
	}
	for _, kind := range appWorkKinds {
		l := s.lib("work/open?type="+kind, 200)
		if tile := got[kind]; tile != nil && tile["value"] != fmt.Sprint(l["total"]) {
			t.Errorf("%s: kachel %v, liste %v", kind, tile["value"], l["total"])
		}
	}
	s.lib("work/open?type=quatsch", 422)
	s.allow(permToolingView)
	if s.tiles()["tooling"] == nil {
		t.Error("werkzeuge fehlen trotz Recht")
	}
}

// Eine fremde Störung zählt auf der Kachel und steht in der Liste, auch ohne Zuweisung.
func TestAppStartOpenListShowsOthers(t *testing.T) {
	s := newAppStartEnv(t)
	id := s.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'critical', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
		s.title("Fremd"), s.infra, s.other)
	if !strings.Contains(fmt.Sprint(s.lib("work/open?type=fault", 200)["items"]), id) {
		t.Error("fremde offene Störung fehlt")
	}
	if strings.Contains(fmt.Sprint(s.lib("work", 200)["items"]), id) {
		t.Error("fremde Störung steht unter „Meine“")
	}
	s.deny(workViewPerms["fault"]...)
	s.lib("work/open?type=fault", 403)
	if s.tiles()["fault"] != nil {
		t.Error("störungen trotz fehlendem Recht")
	}
}

func TestAppStartCustomize(t *testing.T) {
	tmpl := loadTestTemplates(t)
	s := newAppStartEnv(t, "inventory.view", permAppUse)
	s.h.tmpl, s.h.jwtSecret, s.h.rbac = tmpl, "test", s.rb
	s.h.users = users.NewService(users.NewRepository(s.pool), "test", 1)
	var firm *string
	_ = s.pool.QueryRow(s.ctx, `SELECT value FROM app_settings WHERE key = $1`, keyDefaultAppCockpit).Scan(&firm)
	if firm != nil {
		t.Skip("Datenbank hat schon eine Vorgabe")
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key IN ($1, $2)`, keyDefaultAppCockpit, defaultsInfoKey(appCockpitPage))
	})
	web := chi.NewRouter()
	web.Get(appCockpitURL, s.h.AppCockpitPage)
	web.Post(appCockpitURL, s.h.AppCockpitSaveWeb)
	admin := s.user("chef", "admin", false)
	do := func(uid, role string, f url.Values, want int) string {
		t.Helper()
		req := httptest.NewRequest("GET", appCockpitURL, nil)
		if f != nil {
			req = httptest.NewRequest("POST", appCockpitURL, strings.NewReader(f.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		web.ServeHTTP(rec, withUser(req, &users.User{ID: uid, Role: users.Role(role)}))
		if rec.Code != want {
			t.Fatalf("%v: %d statt %d: %s", f, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}
	order := func() string {
		var k []string
		for _, x := range s.lib("cockpit", 200)["tiles"].([]any) {
			k = append(k, x.(map[string]any)["key"].(string))
		}
		return strings.Join(k, ",")
	}
	before := order()
	if b := do(s.uid, "worker", nil, 200); !strings.Contains(b, `value="stock" checked`) || strings.Contains(b, `value="firm"`) {
		t.Error("seite: lager nicht angehakt oder Vorgabe ohne Recht angeboten")
	}
	do(s.uid, "worker", url.Values{"action": {"firm"}, "tile": {"time"}}, 403)
	do(s.uid, "worker", url.Values{"action": {"save"}}, 422)
	do(s.uid, "worker", url.Values{"action": {"save"}, "tile": {"stock", "unbekannt", "fault", "stock"}}, 303)
	if got := order(); got != "stock,fault" {
		t.Errorf("eigene Reihenfolge: %s", got)
	}
	do(admin, "admin", url.Values{"action": {"firm"}, "tile": {"time", "stock"}}, 303)
	if got := order(); got != "stock,fault" {
		t.Errorf("vorgabe überschreibt Eigenes: %s", got)
	}
	do(s.uid, "worker", url.Values{"action": {"reset"}}, 303)
	if got := order(); got != "time,stock" {
		t.Errorf("vorgabe für alle: %s", got)
	}
	do(admin, "admin", url.Values{"action": {"firm_reset"}}, 303)
	if got := order(); got != before {
		t.Errorf("ab Werk: %s statt %s", got, before)
	}
}

func TestAppStartCreatePart(t *testing.T) {
	s := newAppStartEnv(t, "inventory.view")
	s.deny("inventory.create", "inventory.edit", "inventory.admin")
	hall := s.node("Halle ", "lagerort", "", "")
	shelf := s.node("Regal ", "regal", hall, "")
	body := map[string]any{"name": "Lager " + s.sfx, "place": shelf}
	s.create("parts", 403, body, "")
	s.lib("new/parts", 403)
	s.allow("inventory.create")
	info := s.lib("new/parts", 200)
	if txt := fmt.Sprint(info["places"]); !strings.Contains(txt, shelf) || !strings.Contains(txt, "parent:"+hall) || info["book"] != false {
		t.Errorf("auswahl: %v", info)
	}

	// Verantwortliche Person an der Halle, geerbt vom Regal
	keeper := s.user("keeper", "worker", false)
	s.exec(`UPDATE storage_nodes SET keeper_id = $2::uuid WHERE id = $1::uuid`, hall, keeper)
	if id, _, inherited, err := s.h.storageKeeper(s.ctx, shelf); err != nil || id != keeper || !inherited {
		t.Errorf("geerbt: %s %v %v", id, inherited, err)
	}
	s.create("parts", 422, map[string]any{"name": "ohne Ort " + s.sfx}, "")
	s.create("parts", 422, map[string]any{"name": "", "place": shelf}, "")
	s.create("parts", 422, map[string]any{"name": "fremd " + s.sfx, "place": s.once()}, "")
	s.create("parts", 422, map[string]any{"name": "Menge " + s.sfx, "place": shelf, "qty": "3"}, "") // ohne Recht zum Buchen

	once := s.once()
	m := s.create("parts", 200, body, once)
	id := m["id"].(string)
	s.parts = append(s.parts, id)
	if !strings.HasPrefix(fmt.Sprint(m["number"]), "NEU-") || m["note"] != "" {
		t.Errorf("antwort: %v", m)
	}
	if again := s.create("parts", 200, body, once); again["id"] != id {
		t.Errorf("wiederholung legt neu an: %v", again)
	}
	if n := s.count(`SELECT COUNT(*) FROM spare_parts WHERE name = $1`, body["name"]); n != 1 {
		t.Errorf("%d Teile statt 1", n)
	}
	if !strings.Contains(s.id(`SELECT description FROM spare_parts WHERE id = $1::uuid`, id), "Regal "+s.sfx) {
		t.Error("gewählter Lagerort fehlt in der Beschreibung")
	}
	if n := s.notes(keeper, id); n != 1 {
		t.Errorf("verantwortliche Person: %d Nachrichten", n)
	}

	// Mit Recht zum Buchen kommt die Menge gleich ins Lager
	s.allow("inventory.book")
	m = s.create("parts", 200, map[string]any{"name": "Ring " + s.sfx, "number": "R" + s.sfx, "place": shelf, "qty": "3", "unit": "Stk"}, "")
	ring := m["id"].(string)
	s.parts = append(s.parts, ring)
	if q := s.qty(ring, shelf); q != 3 || m["note"] != "" {
		t.Errorf("bestand %v, hinweis %v", q, m["note"])
	}
	s.create("parts", 422, map[string]any{"name": "Doppelt", "number": "R" + s.sfx, "place": shelf}, "")

	// Foto: nur am selbst angelegten Teil, nur Bilder
	if c := s.photo("parts", ring, []byte("kein bild")); c != 422 {
		t.Errorf("text als foto: %d", c)
	}
	var buf bytes.Buffer
	s.must(png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	if c := s.photo("parts", ring, buf.Bytes()); c != 200 {
		t.Errorf("foto: %d", c)
	}
	if c := s.photo("parts", s.part("Fremd ", "", 0), buf.Bytes()); c != 404 {
		t.Errorf("foto am fremden Teil: %d", c)
	}
}

// Ohne eingetragene Person geht die Meldung an die Bereichsadministratoren.
func TestAppStartIntakeFallback(t *testing.T) {
	s := newAppStartEnv(t, "inventory.view", "inventory.create")
	node := s.node("Halle ", "lagerort", "", "")
	boss := s.user("boss", "worker", false)
	s.grant(boss, "inventory.admin", "", true)
	s.warm()
	id := s.create("parts", 200, map[string]any{"name": "Teil " + s.sfx, "place": node}, "")["id"].(string)
	s.parts = append(s.parts, id)
	if n := s.notes(boss, id); n != 1 {
		t.Errorf("bereichsadministrator: %d Nachrichten", n)
	}
}

func TestAppStartTooling(t *testing.T) {
	s := newAppStartEnv(t)
	s.deny(permToolingView, permToolingEdit, permToolingAdmin)
	s.lib("tooling", 403)
	s.allow(permToolingView)
	dept := s.dept("Säge ")
	s.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, s.uid, dept)
	node := s.node("Werkzeuglager ", "lagerort", "", "")
	kind := s.id(`INSERT INTO tooling_kinds (name) VALUES ('AS Band ' || $1) RETURNING id::text`, s.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		tx, err := s.pool.Begin(bg)
		if err != nil {
			return
		}
		defer tx.Rollback(bg)
		_, _ = tx.Exec(bg, `SET LOCAL session_replication_role = replica`)
		_, _ = tx.Exec(bg, `DELETE FROM tooling_moves WHERE item_id IN (SELECT id FROM tooling_items WHERE kind_id = $1::uuid)`, kind)
		_, _ = tx.Exec(bg, `DELETE FROM tooling_items WHERE kind_id = $1::uuid`, kind)
		_, _ = tx.Exec(bg, `DELETE FROM tooling_kinds WHERE id = $1::uuid`, kind)
		_ = tx.Commit(bg)
	})
	keeper := s.user("keeper", "worker", false)
	s.exec(`UPDATE storage_nodes SET keeper_id = $2::uuid WHERE id = $1::uuid`, node, keeper)
	body := map[string]any{"name": "Sägeband " + s.sfx, "kind": kind, "number": "G7", "place": node}
	s.create("tooling", 403, body, "")
	s.allow(permToolingView, permToolingEdit)
	if txt := fmt.Sprint(s.lib("new/tooling", 200)); !strings.Contains(txt, kind) || !strings.Contains(txt, node) {
		t.Errorf("auswahl: %s", txt)
	}
	s.create("tooling", 422, map[string]any{"name": "ohne Art " + s.sfx, "place": node}, "")
	m := s.create("tooling", 200, body, "")
	id := m["id"].(string)
	if s.libNames(s.lib("tooling", 200)["items"], "name") != "Sägeband" {
		t.Error("neues Werkzeug fehlt in der Liste")
	}
	d := s.lib("tooling/"+id, 200)
	if d["number"] != m["number"] || d["engraved"] != "G7" || !strings.Contains(fmt.Sprint(d["fields"]), "AS Band") {
		t.Errorf("einzelansicht: %v", d)
	}
	if n := s.notes(keeper, id); n != 1 {
		t.Errorf("verantwortliche Person: %d Nachrichten", n)
	}
	var buf bytes.Buffer
	s.must(png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	if c := s.photo("tooling", id, buf.Bytes()); c != 200 {
		t.Fatalf("foto: %d", c)
	}
	files := s.lib("tooling/"+id, 200)["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("dateien: %v", files)
	}
	f := files[0].(map[string]any)["id"].(string)
	if c, _ := s.file(f); c != http.StatusOK {
		t.Errorf("foto laden: %d", c)
	}
	s.deny(permToolingView, permToolingEdit)
	s.h.uploads.cache = nil
	if c, _ := s.file(f); c != 404 {
		t.Errorf("foto ohne Recht: %d", c)
	}
}

func TestAppStartEquipment(t *testing.T) {
	s := newAppStartEnv(t, "equipment.view", "infrastructure.view")
	s.deny("infrastructure.edit")
	typ := equipmentNewTypes()[0].Key
	body := map[string]any{"name": "Stapler " + s.sfx, "kind": typ, "parent": s.infra}
	s.create("equipment", 403, body, "")
	s.allow("infrastructure.edit")
	s.create("equipment", 422, map[string]any{"name": "Anlage " + s.sfx, "kind": "anlage", "parent": s.infra}, "")
	s.create("equipment", 422, map[string]any{"name": "Waise " + s.sfx, "kind": typ, "parent": s.once()}, "")
	id := s.create("equipment", 200, body, "")["id"].(string)
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, id) })
	if s.id(`SELECT parent_id::text FROM infrastructure WHERE id = $1::uuid`, id) != s.infra {
		t.Error("liegt nicht unter dem gewählten Element")
	}
	var add bool
	for _, x := range s.lib("infra", 200)["items"].([]any) {
		if m := x.(map[string]any); m["id"] == s.infra {
			add = m["add"] == true
		}
	}
	if !add {
		t.Error("liste nennt das Element nicht als Ziel zum Anlegen")
	}
}

func TestAppStartKeeperCheck(t *testing.T) {
	s := newAppStartEnv(t)
	node := s.node("Halle ", "lagerort", "", "")
	p := s.user("kandidat", "worker", false)
	s.grant(p, "inventory.edit", "", false)
	s.warm()
	if why, err := s.h.storageKeeperCheck(s.ctx, node, p); err != nil || why == "" {
		t.Errorf("ohne Recht angenommen: %q %v", why, err)
	}
	s.exec(`UPDATE user_permissions SET granted = true WHERE user_id = $1::uuid`, p)
	s.warm()
	if why, err := s.h.storageKeeperCheck(s.ctx, node, p); err != nil || why != "" {
		t.Errorf("mit Recht abgelehnt: %q %v", why, err)
	}
	if ch, err := s.h.storageKeeperSet(s.ctx, node, p); err != nil || !ch {
		t.Errorf("setzen: %v %v", ch, err)
	}
	if !strings.Contains(fmt.Sprint(s.h.storageKeeperOptions(s.ctx, p)), p) {
		t.Error("eingetragene Person fehlt in der Auswahl")
	}
	if ch, err := s.h.storageKeeperSet(s.ctx, node, ""); err != nil || !ch {
		t.Errorf("leeren: %v %v", ch, err)
	}
}

// Eine neue fremde Störung meldet der Startbildschirm; eine eigene, begonnene oder alte nicht.
func TestAppStartNewFaults(t *testing.T) {
	s := newAppStartEnv(t)
	add := func(title, status, by, age string) string {
		return s.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by, created_at)
			VALUES ($1, 'high', $2, $3::uuid, $4::uuid, now() - $5::interval) RETURNING id::text`, s.title(title), status, s.infra, by, age)
	}
	fresh := add("Neu", "detected", s.other, "1 minute")
	rest := []string{add("Eigene", "detected", s.uid, "1 minute"), add("Begonnen", "in_progress", s.other, "1 minute"), add("Alt", "detected", s.other, "2 days")}
	got := fmt.Sprint(s.lib("cockpit", 200)["new_faults"])
	if !strings.Contains(got, fresh) {
		t.Errorf("neue Störung fehlt: %s", got)
	}
	for _, id := range rest {
		if strings.Contains(got, id) {
			t.Errorf("gehört nicht dazu: %s", id)
		}
	}
	s.deny(workViewPerms["fault"]...)
	if got := s.lib("cockpit", 200)["new_faults"].([]any); len(got) != 0 {
		t.Errorf("ohne Recht: %v", got)
	}
}

// Verteilen dürfen nur Broker der Art; vergeben wird nur, was frei ist, und eine Wiederholung ändert nichts.
func TestAppStartAssign(t *testing.T) {
	s := newAppStartEnv(t)
	fault := func(title string) string {
		return s.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'high', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
			s.title(title), s.infra, s.other)
	}
	id, second := fault("Frei"), fault("Gruppe")
	send := func(kind, id, target, once string) (int, map[string]any) {
		rec, m := s.post("/api/app/v1/assign/"+kind+"/"+id, map[string]any{"target": target}, once)
		return rec.Code, m
	}
	if s.tiles()["assign"] != nil {
		t.Error("kachel ohne Broker-Recht")
	}
	s.lib("assign", 403)
	if c, _ := send("fault", id, "me", s.once()); c != 403 {
		t.Errorf("ohne Recht: %d", c)
	}
	s.exec(`UPDATE users SET broker_faults = true WHERE id = $1::uuid`, s.uid)
	l := s.lib("assign", 200)
	if !strings.Contains(fmt.Sprint(l["items"]), id) || !strings.Contains(fmt.Sprint(l["people"]), s.other) {
		t.Fatalf("liste: %v", l)
	}
	if tile := s.tiles()["assign"]; tile == nil || tile["value"] != fmt.Sprint(l["total"]) {
		t.Errorf("kachel %v, liste %v", tile, l["total"])
	}
	if c, _ := send("task", id, "me", s.once()); c != 403 {
		t.Errorf("fremde Art: %d", c)
	}
	if c, _ := send("fault", id, "u:", s.once()); c != 422 {
		t.Errorf("ohne Ziel: %d", c)
	}
	once := s.once()
	if c, m := send("fault", id, "u:"+s.other, once); c != 200 || m["label"] == "" {
		t.Fatalf("zuweisen: %d %v", c, m)
	}
	if got := s.id(`SELECT assigned_to::text FROM faults WHERE id = $1::uuid`, id); got != s.other {
		t.Errorf("zugewiesen an %s", got)
	}
	if c, _ := send("fault", id, "u:"+s.other, once); c != 200 {
		t.Errorf("wiederholung: %d", c)
	}
	if c, _ := send("fault", id, "me", s.once()); c != 409 {
		t.Errorf("schon vergeben: %d", c)
	}
	g := s.id(`INSERT INTO user_groups (name) VALUES ('AS Gruppe ' || $1) RETURNING id::text`, s.sfx)
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `UPDATE faults SET assigned_group_id = NULL WHERE assigned_group_id = $1::uuid`, g)
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, g)
	})
	if c, _ := send("fault", second, "g:"+g, s.once()); c != 200 {
		t.Errorf("gruppe: %d", c)
	}
	if strings.Contains(fmt.Sprint(s.lib("assign", 200)["items"]), second) {
		t.Error("vergebener Vorgang steht noch in der Liste")
	}
}

// Das Cockpit im Browser zeigt die Kacheln der App, ohne App-Gerät und ohne das Recht an der App.
func TestStartCockpitWeb(t *testing.T) {
	tmpl := loadTestTemplates(t)
	s := newAppStartEnv(t)
	s.deny(permToolingView, permToolingEdit)
	s.h.tmpl, s.h.jwtSecret, s.h.rbac = tmpl, "test", s.rb
	s.h.users = users.NewService(users.NewRepository(s.pool), "test", 1)
	id := s.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'critical', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
		s.title("Web"), s.infra, s.other)
	own := s.id(`INSERT INTO tasks (title, status, infrastructure_id, created_by, assigned_to) VALUES ($1, 'open', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`,
		s.title("Meine"), s.infra, s.other, s.uid)
	web := chi.NewRouter()
	web.Get("/cockpit", s.h.StartPage)
	web.Get("/cockpit/meine", s.h.StartPage)
	web.Get("/cockpit/kacheln", s.h.StartTilesWeb)
	get := func(path string, want int) string {
		t.Helper()
		var role string
		_ = s.pool.QueryRow(s.ctx, `SELECT role::text FROM users WHERE id = $1::uuid`, s.uid).Scan(&role)
		rec := httptest.NewRecorder()
		web.ServeHTTP(rec, withUser(httptest.NewRequest("GET", path, nil), &users.User{ID: s.uid, Role: users.Role(role)}))
		if rec.Code != want {
			t.Fatalf("%s: %d statt %d: %s", path, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}
	if b := get("/cockpit", 200); !strings.Contains(b, `id="sk"`) || !strings.Contains(b, `data-user="`) {
		t.Error("rahmen fehlt")
	}
	b := get("/cockpit/kacheln", 200)
	for _, want := range []string{`sk-red" data-sk-tile="fault"`, `data-sk-fault="` + id + `"`, `href="/cockpit/meine"`} {
		if !strings.Contains(b, want) {
			t.Errorf("fehlt: %s", want)
		}
	}
	if strings.Contains(b, `data-sk-tile="assign"`) || strings.Contains(b, `data-sk-tile="tooling"`) {
		t.Errorf("kachel ohne Recht: %s", b)
	}
	s.exec(`UPDATE users SET broker_faults = true WHERE id = $1::uuid`, s.uid)
	if !strings.Contains(get("/cockpit/kacheln", 200), `data-sk-tile="assign"`) {
		t.Error("zuweisen fehlt für Broker")
	}
	if !strings.Contains(get("/cockpit/meine", 200), "/tasks/"+own) {
		t.Error("eigene Aufgabe fehlt")
	}
	s.deny(workViewPerms["fault"]...)
	if b := get("/cockpit/kacheln", 200); strings.Contains(b, id) || strings.Contains(b, `data-sk-tile="fault"`) {
		t.Error("störung trotz fehlendem Recht")
	}
}
