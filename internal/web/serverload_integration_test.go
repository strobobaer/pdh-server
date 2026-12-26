//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'ServerLoad' ./internal/web/

package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/sysload"
	"pdh/internal/core/users"
)

var loadTables = []string{"server_load_minute", "server_load_hour", "server_load_node", "server_load_alert"}

// loadEnv: leere Messtabellen (nur in der eigenen Testdatenbank).
func loadEnv(t *testing.T) (*atEnv, *Handler) {
	t.Helper()
	e := newATEnv(t)
	clean := func() {
		for _, table := range loadTables {
			_, _ = e.pool.Exec(context.Background(), `TRUNCATE `+table)
		}
		_, _ = e.pool.Exec(context.Background(), `UPDATE app_settings SET value = '' WHERE key = $1`, loadRulesSetting)
	}
	clean()
	t.Cleanup(clean)
	e.warm()
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t), jwtSecret: "test-geheim"}
	t.Chdir("../..") // die Seite liest ihre Vorlage aus web/templates
	return e, h
}

func loadPtr[T any](v T) *T { return &v }

func loadSample(at time.Time, cpu float64) sysload.Sample {
	return sysload.Sample{At: at, Host: "pruefrechner", Cores: 4, CPU: loadPtr(cpu),
		MemTotal: loadPtr(uint64(1000)), MemAvail: loadPtr(uint64(400)),
		Disks:    []sysload.Disk{{Mount: "/", Total: 1000, Used: 500, Avail: 500}},
		Services: []sysload.Service{{Name: "PDH", CPU: loadPtr(1.5), Mem: loadPtr(uint64(2048))}}}
}

func TestServerLoadStoreRollupCleanup(t *testing.T) {
	e, h := loadEnv(t)
	now := time.Date(2026, 12, 26, 12, 30, 0, 0, time.UTC)
	hour := now.Add(-90 * time.Minute).Truncate(time.Hour) // 11:00
	for i, v := range []float64{10, 20, 60} {
		at := hour.Add(time.Duration(i) * time.Minute)
		e.must(h.loadStore(e.ctx, "lokal", loadStored{Sample: loadSample(at, v)}, at))
	}
	// zweimal verdichten: keine Doppelzählung
	for range 2 {
		e.must(h.loadRollup(e.ctx, now))
	}
	var avg, peak float64
	var n, rows int
	e.must(e.pool.QueryRow(e.ctx, `SELECT avg, max, n FROM server_load_hour WHERE node='lokal' AND metric='cpu' AND at=$1`, hour).Scan(&avg, &peak, &n))
	if avg != 30 || peak != 60 || n != 3 {
		t.Fatalf("Stundenwert: %v %v %d", avg, peak, n)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM server_load_hour WHERE metric='cpu'`).Scan(&rows))
	if rows != 1 {
		t.Fatalf("%d Stundenzeilen", rows)
	}
	// die laufende Stunde wird nicht verdichtet
	e.must(h.loadStore(e.ctx, "lokal", loadStored{Sample: loadSample(now, 5)}, now))
	e.must(h.loadRollup(e.ctx, now))
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM server_load_hour WHERE at >= $1`, now.Truncate(time.Hour)).Scan(&rows))
	if rows != 0 {
		t.Fatal("laufende Stunde verdichtet")
	}
	// Aufräumen: Minutenwerte 14 Tage, Stundenwerte 13 Monate
	e.exec(`INSERT INTO server_load_minute (node, metric, at, value) SELECT 'alt', 'cpu', $1::timestamptz - (g || ' minutes')::interval, 1 FROM generate_series(1, 12000) g`, now.AddDate(0, 0, -15))
	e.exec(`INSERT INTO server_load_hour (node, metric, at, avg, max, n) VALUES ('alt', 'cpu', $1, 1, 1, 1), ('alt', 'cpu', $2, 1, 1, 1)`, now.AddDate(0, -14, 0), now.AddDate(0, -12, 0))
	e.must(h.loadCleanup(e.ctx, now))
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM server_load_minute WHERE node='alt'`).Scan(&rows))
	if rows != 0 {
		t.Fatalf("%d alte Minutenwerte", rows)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM server_load_hour WHERE node='alt'`).Scan(&rows))
	if rows != 1 {
		t.Fatalf("%d Stundenwerte (13 Monate)", rows)
	}
}

// Der passive Server schreibt nicht selbst: der aktive legt dessen Messung getrennt ab, nie doppelt.
func TestServerLoadPeer(t *testing.T) {
	e, h := loadEnv(t)
	now := time.Now().UTC()
	s := loadSample(now.Add(-time.Hour), 7) // Uhr des Partners weicht ab
	st := haStatus{Configured: true, Self: haNode{ID: "a", Kind: "node"}, Peers: []haNode{
		{ID: "b", Kind: "node", Seen: true, Load: &s},
		{ID: "z", Kind: "witness", Seen: true, Load: &s},
		{ID: "c", Kind: "node", Seen: false, Load: &s},
	}}
	e.must(h.loadStorePeers(e.ctx, st, now))
	e.must(h.loadStorePeers(e.ctx, st, now.Add(time.Minute))) // gleiche Messung: nichts Neues
	var nodes string
	var rows int
	e.must(e.pool.QueryRow(e.ctx, `SELECT string_agg(DISTINCT node, ','), count(*) FILTER (WHERE metric='cpu') FROM server_load_minute`).Scan(&nodes, &rows))
	if nodes != "b" || rows != 1 {
		t.Fatalf("Knoten %q, %d Werte", nodes, rows)
	}
}

func TestServerLoadAlerts(t *testing.T) {
	e, h := loadEnv(t)
	uid := e.user("lastadmin", "admin", false)
	other := e.user("lastwerker", "worker", false)
	e.warm()
	found := false
	for _, id := range h.loadRecipients(e.ctx) {
		if id == other {
			t.Fatal("Werker darf keine Warnung bekommen")
		}
		found = found || id == uid
	}
	if !found {
		t.Fatal("Administrator fehlt unter den Empfängern")
	}
	var sent []string
	h.srvLoad.send = func(_ context.Context, to, body string) error {
		if to == uid {
			sent = append(sent, body)
		}
		return nil
	}
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	tick := func(minute int, used uint64) {
		s := sysload.Sample{At: t0, Host: "pruefrechner", Disks: []sysload.Disk{{Mount: "/", Total: 1000, Used: used, Avail: 1000 - used}}}
		at := t0.Add(time.Duration(minute) * time.Minute)
		e.must(h.loadCheckAlerts(e.ctx, "lokal", "pruefrechner", loadValues(s), at))
		h.loadFlushAlerts(e.ctx, at)
	}
	for m := range 5 {
		tick(m, 950)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "pruefrechner") || !strings.Contains(sent[0], "95") {
		t.Fatalf("eine Meldung: %q", sent)
	}
	for m := 5; m < 15; m++ {
		tick(m, 100)
	}
	if len(sent) != 2 || !strings.Contains(sent[1], "Entwarnung") {
		t.Fatalf("Entwarnung einmal: %q", sent)
	}
	// abgeschaltet: keine Meldung
	rules := h.loadRules(e.ctx)
	for i := range rules {
		rules[i].On = false
	}
	e.must(h.loadSaveRules(e.ctx, rules))
	tick(16, 990)
	if len(sent) != 2 {
		t.Fatalf("abgeschaltet: %q", sent)
	}
}

func TestServerLoadRightsAndPage(t *testing.T) {
	e, h := loadEnv(t)
	// Recht: anfangs nur Administratoren
	var roles string
	e.must(e.pool.QueryRow(e.ctx, `SELECT string_agg(r.key || ':' || p.key, ',' ORDER BY r.key, p.key)
		FROM role_permissions rp JOIN roles r ON r.id=rp.role_id JOIN permissions p ON p.id=rp.permission_id WHERE p.key LIKE 'system.load%'`).Scan(&roles))
	if roles != "admin:system.load_manage,admin:system.load_view" {
		t.Fatalf("Rechte: %s", roles)
	}
	admin := &users.User{ID: e.user("seite", "admin", false), Role: "admin", Active: true}
	worker := &users.User{ID: e.user("seitew", "worker", false), Role: "worker", Active: true}
	e.warm()
	now := time.Now().UTC().Truncate(time.Minute)
	for i := range 30 {
		at := now.Add(-time.Duration(29-i) * time.Minute)
		e.must(h.loadStore(e.ctx, "lokal", loadStored{Sample: loadSample(at, 42)}, at))
	}
	e.must(h.loadStoreDB(e.ctx, now))
	get := func(u *users.User, path string) (int, string) {
		w := httptest.NewRecorder()
		h.ServerLoadPage(w, withUser(httptest.NewRequest(http.MethodGet, path, nil), u))
		return w.Code, w.Body.String()
	}
	for _, path := range []string{"/admin/auslastung", "/admin/auslastung/dienste", "/admin/auslastung/datenbank", "/admin/auslastung/warnungen"} {
		if code, _ := get(worker, path); code != http.StatusForbidden {
			t.Errorf("%s Werker: %d", path, code)
		}
		code, body := get(admin, path)
		if code != http.StatusOK || !strings.Contains(body, "Serverauslastung") {
			t.Errorf("%s: %d %.300s", path, code, body)
		}
		if strings.Contains(body, "postgres://") || strings.Contains(body, "password=") {
			t.Errorf("%s zeigt eine Verbindungszeichenfolge", path)
		}
	}
	for _, zeit := range []string{"1h", "24h", "7d", "30d", "1j", "unsinn"} {
		code, body := get(admin, "/admin/auslastung?zeit="+zeit)
		if code != http.StatusOK || !strings.Contains(body, "Arbeitsspeicher") {
			t.Errorf("%s: %d", zeit, code)
		}
	}
	_, body := get(admin, "/admin/auslastung")
	for _, want := range []string{"<polyline", `class="sl-val">42 %`, "nicht verfügbar", "pruefrechner"} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	// alter Stand: „keine Werte“, nie ein alter Wert
	e.exec(`UPDATE server_load_node SET at = now() - interval '10 minutes'`)
	_, body = get(admin, "/admin/auslastung?zeit=1h")
	if !strings.Contains(body, "keine aktuellen Werte") || strings.Contains(body, `class="sl-val">42 %`) {
		t.Error("veralteter Stand wird als aktuell gezeigt")
	}
	// Speichern nur mit load_manage
	post := func(u *users.User, form url.Values) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/admin/auslastung/warnungen", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		h.ServerLoadRulesSave(w, withUser(r, u))
		return w.Code
	}
	form := url.Values{"disk_on": {"1"}, "disk_warn": {"60"}, "disk_crit": {"70"}, "disk_minutes": {"3"}, "disk_margin": {"4"}}
	if code := post(worker, form); code != http.StatusForbidden {
		t.Fatalf("Werker speichert: %d", code)
	}
	if code := post(admin, form); code != http.StatusSeeOther {
		t.Fatalf("Speichern: %d", code)
	}
	r := h.loadRules(e.ctx)
	if r[0].Key != "disk" || r[0].Warn != 60 || r[0].Crit != 70 || r[0].Minutes != 3 || r[0].Margin != 4 || !r[0].On || r[1].On {
		t.Fatalf("Regeln: %+v", r)
	}
	form.Set("disk_warn", "90")
	post(admin, form) // Gelb über Rot: abgelehnt
	if h.loadRules(e.ctx)[0].Warn != 60 {
		t.Fatal("ungültige Grenzen gespeichert")
	}
	// Widget: gleiches Recht
	ctx := context.WithValue(e.ctx, "user", worker)
	d, err := loadServerLoadWidget(h, ctx, worker.ID, WidgetInstance{}, nil)
	e.must(err)
	if len(d.(loadWidgetData).Lights) != 0 {
		t.Fatal("Widget ohne Recht zeigt Werte")
	}
	ctx = context.WithValue(e.ctx, "user", admin)
	d, err = loadServerLoadWidget(h, ctx, admin.ID, WidgetInstance{}, nil)
	e.must(err)
	if len(d.(loadWidgetData).Lights) != 4 {
		t.Fatalf("vier Ampeln: %+v", d)
	}
}

func TestServerLoadDatabase(t *testing.T) {
	e, h := loadEnv(t)
	info := h.loadDBInfo(e.ctx)
	if info.Size == "" || info.MaxConn == 0 || info.Conn == 0 || len(info.Tables) == 0 || len(info.Tables) > 10 {
		t.Fatalf("%+v", info)
	}
	if !info.Statements && info.StatementsHint == "" {
		t.Fatal("ohne pg_stat_statements fehlt der Hinweis")
	}
}

// Partnerwerte: Alter in Sekunden (nicht Uhrzeiten), Grenzen geprüft.
func TestServerLoadPeerAge(t *testing.T) {
	e, h := loadEnv(t)
	now := time.Now().UTC()
	old, gone, odd := loadSample(now, 1), loadSample(now, 2), loadSample(now, 500)
	old.Age = 200 // zusammen mit „zuletzt gesehen“ über der Grenze
	gone.Age = 400
	st := haStatus{Configured: true, Self: haNode{ID: "a"}, Peers: []haNode{
		{ID: "alt", Kind: "node", Seen: true, LastSeenAgo: 20, Load: &old},
		{ID: "weg", Kind: "node", Seen: true, Load: &gone},
		{ID: "krumm", Kind: "node", Seen: true, Load: &odd},
	}}
	e.must(h.loadStorePeers(e.ctx, st, now))
	var nodes string
	var cpu int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(DISTINCT node, ','), ''), count(*) FILTER (WHERE metric='cpu') FROM server_load_minute`).Scan(&nodes, &cpu))
	if nodes != "krumm" || cpu != 0 {
		t.Fatalf("Knoten %q, %d Prozessorwerte", nodes, cpu)
	}
}

// Ging der Versand verloren, wird er nachgeholt – einmal.
func TestServerLoadAlertRetry(t *testing.T) {
	e, h := loadEnv(t)
	fail := true
	var tried, sent []string
	uid := e.user("retry", "admin", false)
	e.warm()
	h.srvLoad.send = func(_ context.Context, to, body string) error {
		if to != uid {
			return nil
		}
		tried = append(tried, body)
		if fail {
			return errors.New("Versand gestört")
		}
		sent = append(sent, body)
		return nil
	}
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	node := "erster"
	tick := func(minute int, v float64) {
		at := t0.Add(time.Duration(minute) * time.Minute)
		e.must(h.loadCheckAlerts(e.ctx, node, node, []loadValue{{"disk:/", "Laufwerk /", v}}, at))
		h.loadFlushAlerts(e.ctx, at)
	}
	tick(0, 95)
	tick(1, 95)
	if len(sent) != 0 || len(tried) < 2 {
		t.Fatalf("%d/%d", len(sent), len(tried))
	}
	fail = false
	for m := 2; m < 6; m++ {
		tick(m, 95)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "kritisch") {
		t.Fatalf("%q", sent)
	}
	// Alarm und Entwarnung gingen beide verloren: beide kommen an
	node, fail, sent = "zweiter", true, nil
	for m := 10; m < 20; m++ {
		v := 95.0
		if m > 11 {
			v = 10
		}
		tick(m, v)
	}
	fail = false
	tick(20, 10)
	tick(21, 10)
	if len(sent) != 2 || !strings.Contains(sent[0], "kritisch") || !strings.Contains(sent[1], "Entwarnung") {
		t.Fatalf("%q", sent)
	}
}

func TestServerLoadFilterAndGuards(t *testing.T) {
	e, h := loadEnv(t)
	now := time.Now().UTC().Truncate(time.Minute)
	e.must(h.loadStore(e.ctx, "lokal", loadStored{Sample: loadSample(now, 3)}, now))
	got, err := h.loadHistory(e.ctx, "lokal", loadRangeFor("1h"), now.Add(time.Minute), []string{"cpu"}, []string{"disk.pct:"})
	e.must(err)
	if len(got) != 2 || len(got["cpu"]) != 1 || len(got["disk.pct:/"]) != 1 {
		t.Fatalf("%v", got)
	}
	h.loadRun(e.ctx, now) // ohne Sammler stürzt der Lauf ab: wird abgefangen

	admin := &users.User{ID: e.user("kurz", "admin", false), Role: "admin", Active: true}
	e.warm()
	r := withUser(httptest.NewRequest(http.MethodGet, "/", nil), admin)
	if !h.canFn(r)(permLoadView) {
		t.Fatal("Administrator ohne Widget")
	}
	r.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	if h.canFn(r)(permLoadView) {
		t.Fatal("Kurzsitzung sieht das Widget")
	}
}

// Entwarnung an alle; die nachgeholte Warnung nur an die, die sie noch nicht haben – und nur, solange
// sie ein aktives Konto mit Leserecht haben.
func TestServerLoadAlertRecipients(t *testing.T) {
	e, h := loadEnv(t)
	a, b, c := e.user("rcpa", "admin", false), e.user("rcpb", "admin", false), e.user("rcpc", "admin", false)
	e.warm()
	fail := map[string]bool{b: true, c: true}
	got := map[string][]string{}
	tried := map[string]int{}
	h.srvLoad.send = func(_ context.Context, to, body string) error {
		tried[to]++
		if fail[to] {
			return errors.New("gestört")
		}
		word := "Warnung"
		if strings.HasPrefix(body, "Entwarnung") {
			word = "Entwarnung"
		}
		got[to] = append(got[to], word)
		return nil
	}
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	tick := func(minute int, v float64) {
		at := t0.Add(time.Duration(minute) * time.Minute)
		e.must(h.loadCheckAlerts(e.ctx, "lokal", "rechner", []loadValue{{"disk:/", "Laufwerk /", v}}, at))
		h.loadFlushAlerts(e.ctx, at)
	}
	tick(0, 95)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, c)
	before := tried[c]
	for m := 1; m < 10; m++ {
		tick(m, 10)
	}
	fail = map[string]bool{}
	tick(10, 10)
	tick(11, 10)
	want := "Warnung,Entwarnung"
	if strings.Join(got[a], ",") != want || strings.Join(got[b], ",") != want {
		t.Fatalf("a %v, b %v", got[a], got[b])
	}
	if tried[c] != before {
		t.Fatalf("an ein gesperrtes Konto versendet: %d", tried[c]-before)
	}
}

// Scheitert die Warnprüfung eines Partnerwerts, ist er auch nicht gespeichert: der nächste Lauf holt beides nach.
// Ältere Messungen als die gespeicherte zählen nicht.
func TestServerLoadPeerAtomicAndOrder(t *testing.T) {
	e, h := loadEnv(t)
	now := time.Now().UTC().Truncate(time.Second)
	s := loadSample(now, 7)
	peers := func(s *sysload.Sample) haStatus {
		return haStatus{Configured: true, Self: haNode{ID: "a"}, Peers: []haNode{{ID: "b", Kind: "node", Seen: true, Load: s}}}
	}
	lock, err := e.pool.BeginTx(e.ctx, pgx.TxOptions{})
	e.must(err)
	_, err = lock.Exec(e.ctx, `LOCK TABLE server_load_alert IN ACCESS EXCLUSIVE MODE`)
	e.must(err)
	ctx, cancel := context.WithTimeout(e.ctx, time.Second)
	err = h.loadStorePeers(ctx, peers(&s), now)
	cancel()
	e.must(lock.Rollback(e.ctx))
	if err == nil {
		t.Fatal("die Warnprüfung hätte scheitern müssen")
	}
	count := func(q string) (n int) {
		e.must(e.pool.QueryRow(e.ctx, q).Scan(&n))
		return n
	}
	if n := count(`SELECT count(*) FROM server_load_node WHERE node = 'b'`); n != 0 {
		t.Fatal("Messung ohne Warnprüfung gespeichert")
	}
	e.must(h.loadStorePeers(e.ctx, peers(&s), now))
	if n := count(`SELECT count(*) FROM server_load_alert WHERE node = 'b'`); n == 0 {
		t.Fatal("Warnstand fehlt")
	}
	stored := func() time.Time {
		row, ok := h.loadLatest(e.ctx, "b")
		if !ok {
			t.Fatal("kein Stand")
		}
		return row.Sample.At
	}
	older := loadSample(now.Add(-time.Minute), 8)
	e.must(h.loadStorePeers(e.ctx, peers(&older), now))
	if !stored().Equal(now) {
		t.Fatalf("ältere Messung übernommen: %v", stored())
	}
	back := loadSample(now.Add(-time.Hour), 9) // Uhr des Partners zurückgestellt
	e.must(h.loadStorePeers(e.ctx, peers(&back), now))
	if !stored().Equal(back.At) {
		t.Fatal("nach dem Zurückstellen der Uhr bleibt der Partner stumm")
	}
}

// Ohne pg_read_all_stats sind Sperren und Transaktionen fremder Sitzungen verborgen: nie 0 zeigen.
func TestServerLoadDBWithoutStatsRight(t *testing.T) {
	e, h := loadEnv(t)
	cfg := e.pool.Config().Copy()
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET ROLE pg_read_all_data`)
		return err
	}
	limited, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(limited.Close)
	full := h.loadDBInfo(e.ctx)
	if full.Grant != "" || full.Blocked == "nicht verfügbar" {
		t.Fatalf("mit Recht: %q %q", full.Grant, full.Blocked)
	}
	h2 := &Handler{db: limited, rbac: e.rb}
	info := h2.loadDBInfo(e.ctx)
	if info.Err || info.Blocked != "nicht verfügbar" || info.XactAge != "nicht verfügbar" || !strings.Contains(info.Grant, `GRANT pg_monitor TO "pg_read_all_data"`) {
		t.Fatalf("%+v", info)
	}
	s, err := h2.loadDBState(e.ctx)
	e.must(err)
	for _, m := range loadDBMetrics(s) {
		if m.Key == "db.blocked" || m.Key == "db.xact_age" {
			t.Fatalf("verborgener Wert gespeichert: %s", m.Key)
		}
	}
}
