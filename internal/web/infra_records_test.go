package web

import (
	"context"
	"fmt"
	"html"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// recordsViewer: Ansichtsrecht für Anlagen und die genannten Arten, überall.
func (e *histEnv) recordsViewer(first string, perms ...string) *users.User {
	u := e.infraSight(first, "Sicht")
	for _, p := range perms {
		e.grant(u, p, "")
	}
	return u
}

func (e *histEnv) getRecords(u *users.User, infra, query string) string {
	e.t.Helper()
	r := chi.NewRouter()
	r.Get("/infrastructure/{id}/records", e.h.InfraRecordsWeb)
	req := httptest.NewRequest("GET", "/infrastructure/"+infra+"/records?"+query, nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", u))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		e.t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
	}
	return w.Body.String()
}

// recordsEnv: eine Anlage mit offenem, erledigtem und archiviertem Ticket und einem Stillstand.
func recordsEnv(t *testing.T) (*histEnv, string, *users.User) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	ins := func(title, status, archived string) {
		e.row("tickets", `INSERT INTO tickets (title, description, status, infrastructure_id, created_by, archived_at, resolved_at)
			VALUES ($1, '', $2::text::ticket_status, $3::uuid, $4::uuid, NULLIF($5,'')::timestamptz, CASE WHEN $2::text IN ('resolved','closed') THEN now() END) RETURNING id::text`,
			title, status, root, maker.ID, archived)
	}
	ins("T-offen", "open", "")
	ins("T-erledigt", "resolved", "")
	ins("T-archiviert", "closed", "2026-01-01")
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin)
		VALUES ($1::uuid, 'D-Grund', now() - interval '2 hours', now() - interval '1 hour', 'manual') RETURNING id::text`, root)
	return e, root, e.recordsViewer("Alex", "tickets.view", "faults.view", "downtime.view")
}

func TestInfraRecordsTab(t *testing.T) {
	e, root, all := recordsEnv(t)
	body := e.getRecords(all, root, "")
	for _, want := range []string{"T-offen", "T-erledigt", "T-archiviert", "D-Grund", "Archiviert", "Erledigt", "Offen"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q fehlt: %s", want, body)
		}
	}
	if strings.Contains(body, `href=""`) {
		t.Error("Stillstand hat keine Detailseite, kein leerer Verweis")
	}
	if !strings.Contains(body, `href="/tickets/`) {
		t.Error("Verweis auf das Ticket fehlt")
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "infra_detail.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	tpl := string(b)
	if !strings.Contains(tpl, `data-tab="records"`) || !strings.Contains(tpl, `data-pane="records"`) || !strings.Contains(tpl, `/infrastructure/{{.Node.ID}}/records`) {
		t.Error("Reiter „Vorgänge“ fehlt in infra_detail")
	}
}

func TestInfraRecordsStateFilter(t *testing.T) {
	e, root, all := recordsEnv(t)
	body := e.getRecords(all, root, "filtered=1&children=1&state=archiviert")
	if !strings.Contains(body, "T-archiviert") || strings.Contains(body, "T-offen") || strings.Contains(body, "T-erledigt") {
		t.Errorf("nur archivierte erwartet: %s", body)
	}
	body = e.getRecords(all, root, "filtered=1&children=1&state=erledigt")
	if !strings.Contains(body, "T-erledigt") || strings.Contains(body, "T-archiviert") || strings.Contains(body, "T-offen") {
		t.Errorf("nur erledigte erwartet: %s", body)
	}
	body = e.getRecords(all, root, "filtered=1&children=1&state=offen&kind=ticket")
	if !strings.Contains(body, "T-offen") || strings.Contains(body, "T-erledigt") || strings.Contains(body, "D-Grund") {
		t.Errorf("nur offene Tickets erwartet: %s", body)
	}
	body = e.getRecords(all, root, "filtered=1&children=1&kind=downtime")
	if !strings.Contains(body, "D-Grund") || strings.Contains(body, "T-offen") {
		t.Errorf("nur Stillstand erwartet: %s", body)
	}
}

func TestInfraRecordsChildren(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	child := e.infra("Kind", root, "")
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-kind', '', $1::uuid, $2::uuid) RETURNING id::text`, child, maker.ID)
	all := e.recordsViewer("Alex", "tickets.view", "downtime.view")
	if body := e.getRecords(all, root, ""); !strings.Contains(body, "T-kind") {
		t.Errorf("Standard: Unteranlagen einbeziehen: %s", body)
	}
	if body := e.getRecords(all, root, "filtered=1"); strings.Contains(body, "T-kind") {
		t.Errorf("ohne Haken keine Unteranlagen: %s", body)
	}
	if body := e.getRecords(all, root, "filtered=1&children=1"); !strings.Contains(body, "T-kind") {
		t.Errorf("mit Haken Unteranlagen: %s", body)
	}
}

func TestInfraRecordsDeptScope(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA := e.infra("Halle A", root, a)
	inB := e.infra("Halle B", root, b)
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-in-A', '', $1::uuid, $2::uuid) RETURNING id::text`, inA, maker.ID)
	e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('T-in-B', '', $1::uuid, $2::uuid) RETURNING id::text`, inB, maker.ID)
	role := "scoped" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.user("Sven", "Scoped")
	scoped.Role = users.Role(role)
	e.grant(scoped, "infrastructure.view", "")
	e.grant(scoped, "tickets.view", "")
	e.grant(scoped, "downtime.view", "")
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin)
		VALUES ($1::uuid, 'D-in-A', now() - interval '2 hours', now() - interval '1 hour', 'manual') RETURNING id::text`, inA)
	e.row("downtimes", `INSERT INTO downtimes (infrastructure_id, reason_name, started_at, ended_at, origin)
		VALUES ($1::uuid, 'D-in-B', now() - interval '2 hours', now() - interval '1 hour', 'manual') RETURNING id::text`, inB)
	body := e.getRecords(scoped, root, "")
	if !strings.Contains(body, "T-in-A") || strings.Contains(body, "T-in-B") || !strings.Contains(body, "D-in-A") || strings.Contains(body, "D-in-B") {
		t.Errorf("nur Abteilung A (Ticket und Stillstand) erwartet: %s", body)
	}
	all := e.recordsViewer("Alex", "tickets.view", "downtime.view")
	if body := e.getRecords(all, root, ""); !strings.Contains(body, "T-in-B") {
		t.Errorf("ohne Einschränkung beide: %s", body)
	}
}

// Ohne Ansichtsrecht der Art erscheinen deren Zeilen nicht.
func TestInfraRecordsNeedsViewRight(t *testing.T) {
	e, root, _ := recordsEnv(t)
	e.row("faults", `INSERT INTO faults (title, description, infrastructure_id, created_by) VALUES ('F-sichtbar', '', $1::uuid, (SELECT id FROM users LIMIT 1)) RETURNING id::text`, root)
	nofault := e.recordsViewer("Nora", "tickets.view")
	body := e.getRecords(nofault, root, "")
	if strings.Contains(body, "F-sichtbar") || strings.Contains(body, "D-Grund") || !strings.Contains(body, "T-offen") {
		t.Errorf("nur Tickets erwartet: %s", body)
	}
	if body := e.getRecords(nofault, root, "filtered=1&kind=fault"); strings.Contains(body, "F-sichtbar") {
		t.Errorf("Störung trotz fehlendem Recht: %s", body)
	}
	withFault := e.recordsViewer("Willi", "faults.view")
	if body := e.getRecords(withFault, root, ""); !strings.Contains(body, "F-sichtbar") || strings.Contains(body, "T-offen") {
		t.Errorf("nur Störungen erwartet: %s", body)
	}
}

var irMoreRe = regexp.MustCompile(`hx-get="(/infrastructure/[^"]*after=[^"]*)"`)

// irPages klickt „Weitere laden“, bis nichts mehr kommt: die Titel je Seite. between läuft
// nach jeder Seite.
func (e *histEnv) irPages(u *users.User, infra, query string, between func(page int)) (pages [][]string, first string) {
	e.t.Helper()
	title := regexp.MustCompile(`<td class="ir-title">(?:<a [^>]*>)?(?:[A-Z]{2}-\d+ · )?([^<]*)<`)
	for {
		body := e.getRecords(u, infra, query)
		if first == "" {
			first = body
		}
		var titles []string
		for _, m := range title.FindAllStringSubmatch(body, -1) {
			titles = append(titles, m[1])
		}
		pages = append(pages, titles)
		m := irMoreRe.FindStringSubmatch(body)
		if m == nil {
			return pages, first
		}
		if len(pages) > 20 {
			e.t.Fatal("„Weitere laden“ hört nicht auf")
		}
		if between != nil {
			between(len(pages))
		}
		_, q, _ := strings.Cut(html.UnescapeString(m[1]), "?")
		query = q
	}
}

// irMix: n Vorgänge aller Arten und Zustände an root und kid, je 60 mit demselben Zeitpunkt.
func (e *histEnv) irMix(root, kid, maker string, n int) {
	e.t.Helper()
	e.t.Cleanup(func() {
		for _, t := range []string{"tickets", "faults", "tasks", "maintenance_tasks", "downtimes"} {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM `+t+` WHERE infrastructure_id IN ($1::uuid, $2::uuid)`, root, kid)
		}
	})
	const g = `SELECT 'V-' || lpad(g::text, 4, '0') AS title, CASE WHEN g % 2 = 0 THEN $1::uuid ELSE $2::uuid END AS infra, g % 10 AS s,
		now() - interval '1 day' - (g / 60) * interval '1 hour' AS at, $3::uuid AS maker, g % 5 AS kind FROM generate_series(1, $4::int) g`
	// s: 0 offen, 1 erledigt, sonst archiviert
	const arch = `CASE WHEN s > 1 THEN at END`
	e.exec(`INSERT INTO tickets (title, description, infrastructure_id, created_by, created_at, status, resolved_at, archived_at)
		SELECT title, '', infra, maker, at, (CASE WHEN s = 0 THEN 'open' ELSE 'resolved' END)::ticket_status, CASE WHEN s > 0 THEN at END, `+arch+` FROM (`+g+`) x WHERE kind = 0`, root, kid, maker, n)
	e.exec(`INSERT INTO faults (title, description, infrastructure_id, created_by, created_at, status, resolved_at, archived_at)
		SELECT title, '', infra, maker, at, (CASE WHEN s = 0 THEN 'detected' ELSE 'resolved' END)::fault_status, CASE WHEN s > 0 THEN at END, `+arch+` FROM (`+g+`) x WHERE kind = 1`, root, kid, maker, n)
	e.exec(`INSERT INTO tasks (title, description, infrastructure_id, created_by, created_at, status, resolved_at, archived_at)
		SELECT title, '', infra, maker, at, (CASE WHEN s = 0 THEN 'open' ELSE 'resolved' END)::ticket_status, CASE WHEN s > 0 THEN at END, `+arch+` FROM (`+g+`) x WHERE kind = 2`, root, kid, maker, n)
	e.exec(`INSERT INTO maintenance_tasks (title, infrastructure_id, created_by, created_at, due_date, status, completed_at, archived_at)
		SELECT title, infra, maker, at, at::date, (CASE WHEN s = 0 THEN 'pending' ELSE 'done' END)::maintenance_status, CASE WHEN s > 0 THEN at END, `+arch+` FROM (`+g+`) x WHERE kind = 3`, root, kid, maker, n)
	e.exec(`INSERT INTO downtimes (reason_name, infrastructure_id, created_by, started_at, ended_at, origin, archived_at)
		SELECT title, infra, maker, at, CASE WHEN s > 0 THEN at + interval '1 minute' END, 'manual', `+arch+` FROM (`+g+`) x WHERE kind = 4`, root, kid, maker, n)
}

func irViewPerms() []string {
	return []string{"tickets.view", "faults.view", "tasks.view", "maintenance.view", "setup.view", "downtime.view"}
}

// Alle Vorgänge sind erreichbar (kein Ende nach 200), jeder genau einmal – auch bei gleichem
// Zeitpunkt und wenn zwischendurch Neues dazukommt. Die Zahlen im Kopf zählen alle.
func TestInfraRecordsAllReachable(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	kid := e.infra("Kind", root, "")
	e.irMix(root, kid, maker.ID, 450)
	all := e.recordsViewer("Alex", irViewPerms()...)
	// ohne Filter (so öffnet der Reiter): Unteranlagen und Archiviertes sind dabei
	pages, first := e.irPages(all, root, "filtered=1&q=&from=&to=&kind=&state=&children=1", func(page int) {
		e.row("tickets", `INSERT INTO tickets (title, description, infrastructure_id, created_by) VALUES ('NEU', '', $1::uuid, $2::uuid) RETURNING id::text`, root, maker.ID)
	})
	if len(pages) != 3 || len(pages[0]) != 200 || len(pages[1]) != 200 || len(pages[2]) != 50 {
		t.Fatalf("Seiten: %d", len(pages))
	}
	seen := map[string]int{}
	for _, p := range pages {
		for _, title := range p {
			seen[title]++
		}
	}
	for g := 1; g <= 450; g++ {
		if n := seen[fmt.Sprintf("V-%04d", g)]; n != 1 {
			t.Fatalf("V-%04d steht %d-mal in der Liste", g, n)
		}
	}
	for _, want := range []string{"<b>450</b> Vorgänge", "<b>45</b> offen", "<b>45</b> erledigt", "<b>360</b> archiviert", "200 von 450", "Weitere laden"} {
		if !strings.Contains(first, want) {
			t.Errorf("erste Seite ohne %q", want)
		}
	}
	if strings.Contains(first, "Nur die neuesten") {
		t.Error("Hinweis „neueste 200“ ist noch da")
	}

	// Filter bleiben beim Weiterladen erhalten, die Zahlen gelten für den Filter
	pages, first = e.irPages(all, root, "filtered=1&children=1&state=archiviert&q=V-", nil)
	n := 0
	for _, p := range pages {
		for _, title := range p {
			n++
			var g int
			_, _ = fmt.Sscanf(title, "V-%d", &g)
			if g%10 < 2 {
				t.Errorf("%s ist nicht archiviert", title)
			}
		}
	}
	if n != 360 || len(pages) != 2 || !strings.Contains(first, "<b>360</b> Vorgänge") || !strings.Contains(first, "<b>360</b> archiviert") || strings.Contains(first, "</b> offen") {
		t.Errorf("nur archivierte: %d auf %d Seiten", n, len(pages))
	}
	// ohne Unteranlagen nur die eigenen
	if _, first = e.irPages(all, root, "filtered=1&kind=fault", nil); !strings.Contains(first, "<b>45</b> Vorgänge") {
		t.Error("Störungen nur an der Anlage selbst: Zahl falsch")
	}
	// kaputte Seitenmarke: Anfang der Liste, kein Fehler
	if body := e.getRecords(all, root, "after=kaputt"); !strings.Contains(body, "Vorgänge") || strings.Count(body, `class="ir-title"`) != 200 {
		t.Error("ungültige Seitenmarke")
	}
}

// Eine Rolle mit Abteilung sieht und zählt nur ihre.
func TestInfraRecordsCountsDeptScope(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a, b := e.dept("A"), e.dept("B")
	root := e.infra("Wurzel", "", "")
	inA, inB := e.infra("Halle A", root, a), e.infra("Halle B", root, b)
	e.irMix(inA, inB, maker.ID, 450)
	role := "scoped" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.user("Sven", "Scoped")
	scoped.Role = users.Role(role)
	for _, p := range append(irViewPerms(), "infrastructure.view") {
		if p != "setup.view" && p != "downtime.view" {
			e.grant(scoped, p, "")
		}
	}
	// an einem Ticket der anderen Abteilung ist die Person beteiligt
	e.exec(`UPDATE tickets SET responsible_to = $2::uuid WHERE infrastructure_id = $1::uuid AND title = 'V-0005'`, inB, scoped.ID)
	pages, first := e.irPages(scoped, root, "", nil)
	n := 0
	for _, p := range pages {
		for _, title := range p {
			n++
			var g int
			_, _ = fmt.Sscanf(title, "V-%d", &g)
			if g%2 != 0 && g != 5 {
				t.Errorf("%s gehört zu Abteilung B", title)
			}
		}
	}
	// gerade Nummern (Halle A) ohne Stillstände (Art 4, kein Ansichtsrecht): 225 − 45, dazu das eine
	if n != 181 || !strings.Contains(first, "<b>181</b> Vorgänge") {
		t.Errorf("%d Zeilen, erwartet 181 (Kopf und Liste)", n)
	}
}

// Schnell genug: 3000 Vorgänge an einer Anlage mit Unteranlagen, auch mit Abteilungssicht.
func TestInfraRecordsFast(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	a := e.dept("A")
	root := e.infra("Wurzel", "", a)
	kid := e.infra("Kind", root, "")
	for i := 0; i < 20; i++ {
		e.infra(fmt.Sprintf("Teil %d", i), kid, "")
	}
	e.irMix(root, kid, maker.ID, 3000)
	e.exec(`ANALYZE tickets, faults, tasks, maintenance_tasks, downtimes, infrastructure`)
	role := "scoped" + e.sfx
	e.exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Nur A', $2::uuid)`, role, a)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, role) })
	scoped := e.recordsViewer("Sven", irViewPerms()...)
	scoped.Role = users.Role(role)
	for name, u := range map[string]*users.User{"überall": e.recordsViewer("Alex", irViewPerms()...), "eine Abteilung": scoped} {
		best := time.Hour
		var body string
		for i := 0; i < 3; i++ {
			start := time.Now()
			body = e.getRecords(u, root, "")
			best = min(best, time.Since(start))
		}
		start := time.Now()
		pages, _ := e.irPages(u, root, "", nil)
		t.Logf("%s: erste Seite %v, alle %d Seiten %v", name, best, len(pages), time.Since(start))
		if !strings.Contains(body, "<b>3000</b> Vorgänge") || len(pages) != 15 {
			t.Errorf("%s: %d Seiten", name, len(pages))
		}
		if best > 500*time.Millisecond {
			t.Errorf("%s: erste Seite braucht %v", name, best)
		}
	}
	// JIT (Befund A1): Mit Abteilungssicht schätzt der Planer die Abfragen über jit_above_cost.
	// PostgreSQL übersetzte dann bei jedem Aufruf JIT-Code (160–530 ms statt unter 10 ms).
	// queryWithoutJIT schaltet das für den Reiter ab – die Zeit allein schwankt mit der Last.
	cte, sargs := infraRecordsCTE(e.h.deptScopeFor(e.ctx, scoped.ID, role))
	args := append([]any{root, true, "", (*time.Time)(nil), (*time.Time)(nil), infraRecordKinds, ""}, sargs...)
	explain := func(q interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}) (cost float64, jit bool) {
		var plan []map[string]any
		if err := q.QueryRow(e.ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+cte+` SELECT state, count(*)::int FROM hits GROUP BY state`, args...).Scan(&plan); err != nil {
			t.Fatal(err)
		}
		_, jit = plan[0]["JIT"]
		cost, _ = plan[0]["Plan"].(map[string]any)["Total Cost"].(float64)
		return cost, jit
	}
	var limit float64
	if err := e.pool.QueryRow(e.ctx, `SELECT current_setting('jit_above_cost')::float8`).Scan(&limit); err != nil {
		t.Fatal(err)
	}
	cost, jitPool := explain(e.pool)
	t.Logf("Zählabfrage eine Abteilung: geschätzt %.0f (jit_above_cost %.0f), JIT ohne Abschalten: %v", cost, limit, jitPool)
	if err := e.h.queryWithoutJIT(e.ctx, func(tx pgx.Tx) error {
		if _, jit := explain(tx); jit {
			t.Error("Reiter „Vorgänge“: PostgreSQL übersetzt die Abfrage trotz queryWithoutJIT mit JIT")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// loadInfraRecords läuft ganz in queryWithoutJIT (Zähl- und Seitenabfrage).
func TestInfraRecordsWithoutJIT(t *testing.T) {
	src, err := os.ReadFile("infra_records.go")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(src), "\r\n", "\n") // Arbeitskopie unter Windows mit CRLF
	i := strings.Index(s, "func (h *Handler) loadInfraRecords(")
	if i < 0 {
		t.Fatal("loadInfraRecords nicht gefunden")
	}
	j := strings.Index(s[i:], "\n}\n")
	if j < 0 {
		t.Fatal("Ende von loadInfraRecords nicht gefunden")
	}
	body := s[i : i+j]
	if !strings.Contains(body, "h.queryWithoutJIT(") || strings.Contains(body, "h.db.Query") {
		t.Error("loadInfraRecords: Abfragen nur über queryWithoutJIT (Befund A1, JIT-Übersetzung je Aufruf)")
	}
}

// Scheitert „Weitere laden“, bleibt der Knopf mit derselben Marke stehen.
func TestInfraRecordsMoreFails(t *testing.T) {
	e := newHistEnv(t)
	maker := e.user("Mia", "Macher")
	root := e.infra("Wurzel", "", "")
	e.irMix(root, root, maker.ID, 250)
	all := e.recordsViewer("Alex", irViewPerms()...)
	m := irMoreRe.FindStringSubmatch(e.getRecords(all, root, "filtered=1&q=V-&children=1"))
	if m == nil {
		t.Fatal("kein „Weitere laden“")
	}
	link := html.UnescapeString(m[1])
	r := chi.NewRouter()
	r.Get("/infrastructure/{id}/records", e.h.InfraRecordsWeb)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), "user", all))
	cancel() // die Abfrage scheitert
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", link, nil).WithContext(ctx))
	body := strings.TrimSpace(w.Body.String())
	again := irMoreRe.FindStringSubmatch(body)
	if w.Code != 200 || !strings.HasPrefix(body, "<tr") || !strings.HasSuffix(body, "</tr>") || !strings.Contains(body, "konnten nicht geladen werden") || again == nil {
		t.Fatalf("%d %s", w.Code, body)
	}
	if html.UnescapeString(again[1]) != link || !strings.Contains(body, "200 von 250") {
		t.Errorf("Knopf zum Wiederholen: %s, erwartet %s", again[1], link)
	}
	_, q, _ := strings.Cut(link, "?")
	if n := strings.Count(e.getRecords(all, root, q), `class="ir-title"`); n != 50 {
		t.Errorf("nach dem Wiederholen %d Zeilen, erwartet 50", n)
	}
}

// Der Reiter öffnet ohne Einschränkung: Unteranlagen angehakt, kein Zustand vorgewählt –
// Archiviertes ist immer dabei.
func TestInfraRecordsDefaultsShowAll(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "infra_detail.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	tpl := string(b)
	i := strings.Index(tpl, `id="infra-records-filter"`)
	form := tpl[i:]
	form = form[:strings.Index(form, "</form>")]
	if !strings.Contains(form, `name="children" value="1" checked`) || strings.Contains(form, " selected") {
		t.Error("der Reiter „Vorgänge“ startet gefiltert")
	}
}
