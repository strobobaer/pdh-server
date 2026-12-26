//go:build integration

// Meldungen der Geräte im Netz: Absenderliste, Recht „Geräte-Meldungen ansehen“ am Asset, Widget, Einstellung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Syslog ./internal/web/
package web

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/syslog"
	"pdh/internal/core/users"
)

func TestSyslogMigrationGrants(t *testing.T) {
	e := newITPermEnv(t)
	var roles string
	if err := e.pool.QueryRow(context.Background(), `SELECT COALESCE(string_agg(DISTINCT r.key, ',' ORDER BY r.key), '') FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id WHERE p.key = 'it.messages'`).Scan(&roles); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(roles, "admin") || strings.Contains(roles, "worker") || strings.Contains(roles, "viewer") {
		t.Fatalf("Rollen mit it.messages: %q", roles)
	}
}

type syslogEnv struct {
	*itPermEnv
	store *syslog.Store
}

func newSyslogEnv(t *testing.T) syslogEnv {
	t.Helper()
	e := newITPermEnv(t) // wechselt in den Wurzelordner
	if _, err := e.h.tmpl.ParseFiles(filepath.Join("web", "templates", "frame.gohtml")); err != nil {
		t.Fatal(err)
	}
	st := syslog.NewStore(t.TempDir(), syslog.StoreOptions{})
	t.Cleanup(st.Close)
	e.h.syslog.store = st
	for _, u := range []string{e.viewA, e.viewAll, e.nobody, e.adminA, e.involved} {
		if _, err := e.pool.Exec(context.Background(), `UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, u); err != nil {
			t.Fatal(err)
		}
	}
	return syslogEnv{e, st}
}

func (e syslogEnv) grant(t *testing.T, uid, dept string) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO user_permissions (user_id, permission_id, granted, department_id)
		SELECT $1::uuid, p.id, true, NULLIF($2, '')::uuid FROM permissions p WHERE p.key = 'it.messages'`, uid, dept); err != nil {
		t.Fatal(err)
	}
	if err := e.h.rbac.Warm(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (e syslogEnv) add(level, msg string, assets ...string) {
	e.store.Add(syslog.Record{Time: time.Now(), Assets: assets, Sender: "10.9.9.9", Level: level, Msg: msg})
	e.store.Flush(context.Background())
}

func TestSyslogSendersFromAssets(t *testing.T) {
	e := newSyslogEnv(t)
	ctx := context.Background()
	set := func(id, ip, status string) {
		if _, err := e.pool.Exec(ctx, `UPDATE it_assets SET ip_address = $2, status = $3::it_asset_status WHERE id = $1::uuid`, id, ip, status); err != nil {
			t.Fatal(err)
		}
	}
	set(e.assetA, "10.77.1.1/24", "active")
	set(e.assetB, "::ffff:10.77.1.1", "maintenance")
	set(e.assetN, "10.77.1.2", "retired")
	m, err := e.h.loadSyslogSenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := m[netip.MustParseAddr("10.77.1.1")]; len(got) != 2 {
		t.Errorf("zwei Geräte an einer Adresse: %v", got)
	}
	if got := m[netip.MustParseAddr("10.77.1.2")]; len(got) != 0 {
		t.Errorf("außer Dienst wird angenommen: %v", got)
	}
}

func TestSyslogAssetTabRights(t *testing.T) {
	e := newSyslogEnv(t)
	e.add("error", "Meldung-A-"+e.sfx, e.assetA)
	e.add("error", "Meldung-B-"+e.sfx, e.assetB)
	e.add("error", "Meldung-AB-"+e.sfx, e.assetA, e.assetB)
	tab := func(uid, asset string) *httptest.ResponseRecorder {
		return itPermDo(e.h.ITDetail, "GET", "/it/"+asset+"?tab=meldungen", itPermID(asset), uid, nil)
	}
	// Gerät sehen reicht nicht
	if w := tab(e.viewA, e.assetA); w.Code != http.StatusForbidden {
		t.Fatalf("ohne it.messages: %d", w.Code)
	}
	if w := itPermDo(e.h.ITDetail, "GET", "/it/"+e.assetA, itPermID(e.assetA), e.viewA, nil); strings.Contains(w.Body.String(), "tab=meldungen") {
		t.Error("Reiter ohne Recht sichtbar")
	}
	e.grant(t, e.viewA, e.deptA)
	w := tab(e.viewA, e.assetA)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Meldung-A-"+e.sfx) || strings.Contains(body, "Meldung-B-") || strings.Contains(body, "Meldung-AB-") {
		t.Fatalf("Recht in A: %d A=%v B=%v AB=%v", w.Code, strings.Contains(body, "Meldung-A-"), strings.Contains(body, "Meldung-B-"), strings.Contains(body, "Meldung-AB-"))
	}
	// Recht für A gilt nicht am Gerät in B
	if w := tab(e.viewA, e.assetB); w.Code != http.StatusForbidden {
		t.Errorf("Gerät in B: %d", w.Code)
	}
	// Recht ohne Sicht auf das Gerät hilft nicht
	e.grant(t, e.nobody, "")
	if w := tab(e.nobody, e.assetA); w.Code != http.StatusForbidden {
		t.Errorf("ohne Gerätesicht: %d", w.Code)
	}
	// überall berechtigt: auch die geteilte Adresse
	e.grant(t, e.viewAll, "")
	if b := tab(e.viewAll, e.assetA).Body.String(); !strings.Contains(b, "Meldung-AB-") {
		t.Error("global: geteilte Meldung fehlt")
	}
	// Bereichsadministrator IT in A
	if b := tab(e.adminA, e.assetA).Body.String(); !strings.Contains(b, "Meldung-A-"+e.sfx) {
		t.Error("it.admin in A sieht nichts")
	}
}

// Echte Rolle admin: sieht den Reiter und die Quelle auf der Protokollseite.
func TestSyslogRealAdmin(t *testing.T) {
	e := newSyslogEnv(t)
	ctx := context.Background()
	var uid string
	if err := e.pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, ui_frame, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'A', 'Admin', 'admin', 'new', '', '') RETURNING id::text`, "sysadm"+e.sfx).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, uid) })
	if err := e.h.rbac.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	e.add("error", "Meldung-A-"+e.sfx, e.assetA)
	r := httptest.NewRequest("GET", "/admin/server-config/logs?src=syslog&q=Meldung-A-"+e.sfx, nil)
	r = r.WithContext(context.WithValue(context.Background(), "user", &users.User{ID: uid, Role: users.RoleAdmin}))
	if !e.h.mayDeviceLog(r, e.assetA) {
		t.Fatal("Admin sieht den Reiter nicht")
	}
	d := e.h.loadLogs(r)
	if len(d.Rows) != 1 || !strings.Contains(d.Rows[0].Msg, e.nameA) {
		t.Fatalf("Protokollseite: %+v", d.Rows)
	}
	w := httptest.NewRecorder()
	e.h.ServerLogsPage(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Geräte im Netz") {
		t.Fatalf("Seite: %d", w.Code)
	}
}

func TestSyslogWidgetSight(t *testing.T) {
	e := newSyslogEnv(t)
	e.add("error", "a1", e.assetA)
	e.add("error", "a2", e.assetA)
	e.add("info", "a3", e.assetA)
	e.add("error", "b1", e.assetB)
	e.store.Add(syslog.Record{Time: time.Now().Add(-48 * time.Hour), Assets: []string{e.assetA2}, Level: "error", Msg: "alt"})
	e.store.Flush(context.Background())
	load := func(uid string) []listItem {
		d, ok := widgetDef("list_device_errors")
		if !ok {
			t.Fatal("Widget fehlt")
		}
		ctx := context.WithValue(context.Background(), "user", &users.User{ID: uid, Role: "viewer"})
		data, err := d.load(e.h, ctx, uid, WidgetInstance{}, func(string) bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		var out []listItem
		for _, it := range data.([]listItem) {
			if strings.HasPrefix(it.URL, "/it/") {
				out = append(out, it)
			}
		}
		return out
	}
	if got := load(e.viewA); len(got) != 0 {
		t.Fatalf("ohne Recht: %v", got)
	}
	e.grant(t, e.viewA, e.deptA)
	got := load(e.viewA)
	if len(got) != 1 || got[0].Title != e.nameA || got[0].Badge != "2" || got[0].URL != "/it/"+e.assetA+"?tab=meldungen&level=error" {
		t.Fatalf("Recht in A: %+v", got)
	}
	e.grant(t, e.viewAll, "")
	if got := load(e.viewAll); len(got) != 2 {
		t.Fatalf("global: %+v", got)
	}
}

func TestSyslogConfigAndReceive(t *testing.T) {
	e := newSyslogEnv(t)
	ctx := context.Background()
	old := e.h.appSetting(ctx, syslogSettingKey, "")
	t.Cleanup(func() {
		e.h.StopSyslog()
		_ = e.h.setAppSetting(context.Background(), syslogSettingKey, old)
	})
	if _, err := e.pool.Exec(ctx, `UPDATE it_assets SET ip_address = '127.0.0.1' WHERE id = $1::uuid`, e.assetA); err != nil {
		t.Fatal(err)
	}
	_ = e.h.setAppSetting(ctx, syslogSettingKey, "")
	if c := e.h.syslogConfig(ctx); c.Enabled || c.Port != 514 {
		t.Fatalf("Vorgabe: %+v", c)
	}
	// Windows reserviert UDP-Bereiche unabhängig von TCP – nur einen Port nehmen, der für beides frei ist.
	var l net.Listener
	var port int
	for i := 0; ; i++ {
		var err error
		if l, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		port = l.Addr().(*net.TCPAddr).Port
		u, err := net.ListenPacket("udp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			u.Close()
			break
		}
		l.Close()
		if i == 50 {
			t.Fatal(err)
		}
	}
	form := url.Values{"enabled": {"1"}, "port": {strconv.Itoa(port)}}
	if w := itPermDo(e.h.SyslogSaveWeb, "POST", "/admin/server-config/syslog", nil, e.viewA, form); w.Code != http.StatusForbidden {
		t.Fatalf("ohne Recht: %d", w.Code)
	}
	e.h.hasPermHook = func(_ *http.Request, p string) bool { return p == "system.server_config" }
	save := func() {
		req := httptest.NewRequest("POST", "/admin/server-config/syslog", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		e.h.SyslogSaveWeb(w, req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: e.viewA, Role: users.RoleAdmin})))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("Speichern: %d %s", w.Code, w.Body.String())
		}
	}
	e.h.syslog.active, e.h.syslog.host = true, "127.0.0.1"
	// belegter Port: Meldung statt Absturz
	save()
	if st := e.h.syslogStatus(ctx); st.Listening || st.Error == "" {
		t.Fatalf("belegt: %+v", st)
	}
	l.Close()
	save()
	if st := e.h.syslogStatus(ctx); !st.Listening || st.Error != "" {
		t.Fatalf("Empfang: %+v", st)
	}
	c, err := net.Dial("udp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("<11>Empfang-" + e.sfx))
	ok := false
	for range 200 {
		if rs, _ := e.store.Query(ctx, syslog.Filter{Asset: e.assetA}); len(rs) == 1 {
			ok = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ok {
		t.Fatal("nichts gespeichert")
	}
	form.Set("enabled", "")
	save()
	if st := e.h.syslogStatus(ctx); st.Listening {
		t.Fatal("aus, lauscht aber noch")
	}
}

// Mehr als acht Geräte an einer Adresse: Die Adresse wird nicht angenommen (sonst blieben Rechte ungeprüft).
func TestSyslogCrowdedAddressBlocked(t *testing.T) {
	e := newSyslogEnv(t)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE it_assets SET ip_address = '10.66.0.1' WHERE id = $1::uuid`, e.assetA); err != nil {
		t.Fatal(err)
	}
	var ids []string
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE it_assets SET ip_address = NULL WHERE id = ANY($1::uuid[])`, ids)
	})
	for i := range 8 {
		var id string
		if err := e.pool.QueryRow(ctx, `INSERT INTO it_assets (name, type, ip_address, created_by) VALUES ($1, 'server', '10.66.0.1', $2::uuid) RETURNING id::text`,
			"voll-"+strconv.Itoa(i)+"-"+e.sfx, e.viewAll).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	m, err := e.h.loadSyslogSenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m[netip.MustParseAddr("10.66.0.1")]; !ok || len(got) != 0 {
		t.Fatalf("nicht gesperrt: %v %v", got, ok)
	}
	if st := e.h.syslogStatus(ctx); st.Blocked < 1 {
		t.Errorf("kein Hinweis in den Einstellungen: %+v", st)
	}
	e.grant(t, e.viewAll, "")
	w := itPermDo(e.h.ITDetail, "GET", "/it/"+e.assetA+"?tab=meldungen", itPermID(e.assetA), e.viewAll, nil)
	if !strings.Contains(w.Body.String(), "mehr als 8") {
		t.Error("kein Hinweis am Gerät")
	}
}

// Abgeschnittene Suche: das Widget nennt „mindestens“ statt still zu wenig zu zählen.
func TestSyslogWidgetPartial(t *testing.T) {
	e := newSyslogEnv(t)
	st := syslog.NewStore(t.TempDir(), syslog.StoreOptions{SegmentBytes: 600})
	t.Cleanup(st.Close)
	e.h.syslog.store = st
	for range 30 {
		st.Add(syslog.Record{Time: time.Now(), Assets: []string{e.assetA}, Level: "error", Msg: "x"})
	}
	st.Flush(context.Background())
	deviceErrorsMaxScan = 1000
	t.Cleanup(func() { deviceErrorsMaxScan = 0 })
	e.grant(t, e.viewAll, "")
	ctx := context.WithValue(context.Background(), "user", &users.User{ID: e.viewAll, Role: "viewer"})
	data, err := loadListDeviceErrors(e.h, ctx, e.viewAll, WidgetInstance{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range data.([]listItem) {
		if strings.HasPrefix(it.URL, "/it/"+e.assetA) {
			if !strings.HasPrefix(it.Badge, "mindestens ") {
				t.Errorf("Badge %q", it.Badge)
			}
			return
		}
	}
	t.Error("Gerät fehlt")
}
