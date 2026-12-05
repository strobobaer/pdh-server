//go:build integration

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/maintenance"
	"pdh/pkg/database"
)

// Eine Sichtregel für Abteilung und Bau-Sperre: Vorgänge an einer Unteranlage im Bau
// erscheinen in keiner Liste für Nicht-Mitglieder – auch nicht mit Rechten überall und
// nicht für Zugewiesene; Mitglieder sehen sie auch aus einer fremden Abteilung. IT-Geräte
// und Messstellen sind ausgenommen, ESPPDH-Geräte nicht.
func TestSightSQLLists(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // nach dem Aufräumen unten (t.Cleanup läuft rückwärts)
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		return s
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	var cleanup []func(context.Context)
	t.Cleanup(func() {
		c := context.Background()
		for i := len(cleanup) - 1; i >= 0; i-- {
			cleanup[i](c)
		}
	})
	del := func(q string, args ...any) {
		cleanup = append(cleanup, func(c context.Context) {
			if _, err := pool.Exec(c, q, args...); err != nil {
				t.Errorf("Aufräumen: %v\n%s", err, q)
			}
		})
	}

	// Abteilungen: Fremd (Anlage im Bau), Eigen (Rolle des Mitglieds und des Zugewiesenen; normale Anlage)
	fremd := str(`INSERT INTO departments (name) VALUES ('Sicht Fremd '||$1::text) RETURNING id::text`, sfx)
	eigen := str(`INSERT INTO departments (name) VALUES ('Sicht Eigen '||$1::text) RETURNING id::text`, sfx)
	del(`DELETE FROM departments WHERE id = ANY($1::uuid[])`, []string{fremd, eigen})
	roleAll, roleEigen := "sightall"+sfx, "sighteigen"+sfx
	exec(`INSERT INTO roles (key, label) VALUES ($1, 'Sicht überall')`, roleAll)
	exec(`INSERT INTO roles (key, label, department_id) VALUES ($1, 'Sicht eigen', $2::uuid)`, roleEigen, eigen)
	del(`DELETE FROM roles WHERE key = ANY($1::text[])`, []string{roleAll, roleEigen})
	exec(`INSERT INTO role_permissions (role_id, permission_id)
		SELECT r.id, p.id FROM roles r, permissions p
		 WHERE r.key = ANY($1::text[]) AND p.key = ANY($2::text[])`, []string{roleAll, roleEigen},
		[]string{"tickets.view", "faults.view", "tasks.view", "maintenance.view", "it.view", "energy.view", "esppdh.view", "inventory.book"})
	newUser := func(name, role string) string {
		return str(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', 'T', $1, $2, '', '') RETURNING id::text`, name+sfx, role)
	}
	creator := newUser("sl-creator", roleAll)
	outsider := newUser("sl-out", roleAll)      // Rechte überall, kein Mitglied
	member := newUser("sl-member", roleEigen)   // Mitglied, Rolle in einer anderen Abteilung
	assignee := newUser("sl-assign", roleEigen) // zugewiesen, kein Mitglied
	people := []string{creator, outsider, member, assignee}
	del(`DELETE FROM users WHERE id = ANY($1::uuid[])`, people)

	project := str(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Sicht P "+sfx, creator)
	del(`DELETE FROM projects WHERE id = $1::uuid`, project)
	linie := str(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "SL Linie "+sfx, fremd)
	presse := str(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "SL Presse "+sfx, linie)
	normal := str(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`, "SL Normal "+sfx, eigen)
	del(`DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{presse, linie, normal})
	del(`UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, linie)
	exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, member)

	// je Art ein Vorgang an der Unteranlage im Bau und an der normalen Anlage, zugewiesen an assignee
	type rec struct{ ref, sub, norm string }
	recs := []*rec{{ref: "fault"}, {ref: "ticket"}, {ref: "task"}, {ref: "maintenance_task"}}
	for _, r := range recs {
		for _, at := range []struct {
			infra string
			dst   *string
		}{{presse, &r.sub}, {normal, &r.norm}} {
			title := "SL " + r.ref + " " + sfx
			switch r.ref {
			case "fault":
				*at.dst = str(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, assigned_to)
					VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, title, at.infra, creator, assignee)
				del(`DELETE FROM faults WHERE id = $1::uuid`, *at.dst)
			case "ticket":
				*at.dst = str(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, assigned_to)
					VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid, $4::uuid) RETURNING id::text`, title, creator, at.infra, assignee)
				del(`DELETE FROM tickets WHERE id = $1::uuid`, *at.dst)
			case "task":
				*at.dst = str(`INSERT INTO tasks (title, status, infrastructure_id, created_by) VALUES ($1, 'open', $2::uuid, $3::uuid) RETURNING id::text`, title, at.infra, creator)
				exec(`INSERT INTO task_assignees (task_id, user_id) VALUES ($1::uuid, $2::uuid)`, *at.dst, assignee)
				del(`DELETE FROM tasks WHERE id = $1::uuid`, *at.dst)
			case "maintenance_task":
				*at.dst = str(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
					VALUES ($1, $2::uuid, 'low', 'open', now() - interval '1 day', $3::uuid, $4::uuid) RETURNING id::text`, title, at.infra, assignee, creator)
				del(`DELETE FROM maintenance_tasks WHERE id = $1::uuid`, *at.dst)
			}
		}
	}
	noInfraFault := str(`INSERT INTO faults (title, description, severity, status, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid) RETURNING id::text`, "SL ohne Anlage "+sfx, creator)
	del(`DELETE FROM faults WHERE id = $1::uuid`, noInfraFault)
	itAsset := str(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`, "SL IT "+sfx, creator, presse)
	del(`DELETE FROM it_assets WHERE id = $1::uuid`, itAsset)
	meter := str(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, kind) VALUES ($1, 'SL Zähler', $2::uuid, 'counter') RETURNING id::text`, "SL-"+sfx, presse)
	del(`DELETE FROM energy_meters WHERE id = $1::uuid`, meter)
	conn := str(`INSERT INTO import_export_connections (direction, kind, name, config, enabled) VALUES ('import', 'mqtt', $1, '{}', true) RETURNING id::text`, "SL Conn "+sfx)
	del(`DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	for _, at := range []string{presse, normal} { // Messwerte an der Anlage im Bau und an der normalen
		mid := str(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name) VALUES ($1::uuid, $2, $3::uuid, $2) RETURNING id::text`, conn, "SL Wert "+at, at)
		del(`DELETE FROM import_mappings WHERE id = $1::uuid`, mid)
	}
	esp := str(`INSERT INTO esppdh_devices (slug, name, infrastructure_id, connection_id, board_key, mqtt_password_enc)
		VALUES ($1, $1, $2::uuid, $3::uuid, 'esp32dev', 'x') RETURNING id::text`, "sl-"+sfx, presse, conn)
	del(`DELETE FROM esppdh_devices WHERE id = $1::uuid`, esp)

	rb := rbac.NewService(rbac.NewRepository(pool))
	if err := rb.Warm(ctx); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: pool, rbac: rb, jwtSecret: "test-secret"}
	req := func(uid, role string) *http.Request {
		u := &users.User{ID: uid, Role: users.Role(role)}
		return httptest.NewRequest(http.MethodGet, "/faults", nil).WithContext(context.WithValue(ctx, "user", u))
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	statTickets := func(uid string) int {
		t.Helper()
		v, err := loadStatTickets(h, ctx, uid, WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(v.(statData).Value)
		return n
	}
	statFaults := func(uid string) int {
		t.Helper()
		v, err := loadStatFaults(h, ctx, uid, WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(v.(statData).Value)
		return n
	}

	// vor dem Einschalten: niemand verliert etwas (Rechte überall = keine Einschränkung)
	for _, r := range recs {
		if s := h.scopeAllowedIDs(req(outsider, roleAll), r.ref); !s.OK(r.sub) || !s.OK(r.norm) {
			t.Fatalf("%s vor dem Projektmodus nicht sichtbar", r.ref)
		}
	}

	exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, linie)

	// Rechte überall, kein Mitglied
	sc := h.deptScopeFor(ctx, outsider, roleAll)
	if sc == nil || !sc.All || sc.Broken || !containsStr(sc.Blocked, linie) || !containsStr(sc.Blocked, presse) {
		t.Fatalf("Sicht des Nicht-Mitglieds: %+v", sc)
	}
	for _, r := range recs {
		s := h.scopeAllowedIDs(req(outsider, roleAll), r.ref)
		if s.OK(r.sub) || !s.OK(r.norm) {
			t.Errorf("Nicht-Mitglied %s: im Bau sichtbar=%v, normal sichtbar=%v", r.ref, s.OK(r.sub), s.OK(r.norm))
		}
		if s == nil || s.allow != nil {
			t.Errorf("%s: Rechte überall sollen nur Ausschlüsse laden: %+v", r.ref, s)
		}
		if h.recordInScope(ctx, sc, r.ref, r.sub) || !h.recordInScope(ctx, sc, r.ref, r.norm) {
			t.Errorf("recordInScope %s falsch", r.ref)
		}
		if locked, err := h.recordLockedBySight(ctx, sc, r.ref, r.sub); err != nil || !locked {
			t.Errorf("recordLockedBySight %s: %v %v", r.ref, locked, err)
		}
		if locked, _ := h.recordLockedBySight(ctx, sc, r.ref, r.norm); locked {
			t.Errorf("recordLockedBySight %s an normaler Anlage", r.ref)
		}
	}
	// Kennzahlen: dieselbe Zahl wie per SQL ohne die Anlagen im Bau (kein Vergleich mit dem Stand
	// vorher – parallel laufende Tests ändern die Gesamtzahl)
	if want := count(`SELECT COUNT(*) FROM tickets WHERE status IN ('open','in_progress','pending') AND archived_at IS NULL
		AND (infrastructure_id IS NULL OR infrastructure_id NOT IN (SELECT infrastructure_id FROM infrastructure_construction))`); statTickets(outsider) != want {
		t.Errorf("Kennzahl Tickets %d, erwartet %d", statTickets(outsider), want)
	}
	if want := count(`SELECT COUNT(*) FROM faults WHERE status IN ('detected','analyzing','in_progress','pending') AND archived_at IS NULL
		AND (infrastructure_id IS NULL OR infrastructure_id NOT IN (SELECT infrastructure_id FROM infrastructure_construction))`); statFaults(outsider) != want {
		t.Errorf("Kennzahl Störungen %d, erwartet %d", statFaults(outsider), want)
	}
	// IT-Gerät und Messstelle: ausgenommen; ESPPDH-Gerät: gesperrt
	if s := h.scopeAllowedIDs(req(outsider, roleAll), "it_asset"); !s.OK(itAsset) {
		t.Error("IT-Gerät an der Unteranlage fehlt")
	}
	if !h.itVisibleIDsOK(req(outsider, roleAll), itAsset) {
		t.Error("IT-Gerät fehlt in der IT-Liste")
	}
	if s := h.scopeAllowedIDs(req(outsider, roleAll), meterRef); !s.OK(meter) {
		t.Error("Messstelle an der Unteranlage fehlt")
	}
	if s := h.scopeAllowedIDs(req(outsider, roleAll), esppdhRef); s.OK(esp) {
		t.Error("ESPPDH-Gerät an der Unteranlage sichtbar")
	}
	// Reiter „Vorgänge“ der Anlage im Bau: nichts
	if rows := infraRecordIDs(t, h, req(outsider, roleAll), linie); len(rows) != 0 {
		t.Errorf("Reiter Vorgänge des Nicht-Mitglieds: %v", rows)
	}

	// Mitglied mit Rolle in einer anderen Abteilung: alle acht
	for _, r := range recs {
		s := h.scopeAllowedIDs(req(member, roleEigen), r.ref)
		if !s.OK(r.sub) || !s.OK(r.norm) {
			t.Errorf("Mitglied %s: im Bau %v, normal %v", r.ref, s.OK(r.sub), s.OK(r.norm))
		}
	}
	if rows := infraRecordIDs(t, h, req(member, roleEigen), linie); len(rows) != 4 {
		t.Errorf("Reiter Vorgänge des Mitglieds: %v", rows)
	}

	// zugewiesen, kein Mitglied: nur die normalen (die Beteiligung hebt die Sperre nicht auf)
	for _, r := range recs {
		s := h.scopeAllowedIDs(req(assignee, roleEigen), r.ref)
		if s.OK(r.sub) || !s.OK(r.norm) {
			t.Errorf("Zugewiesene %s: im Bau %v, normal %v", r.ref, s.OK(r.sub), s.OK(r.norm))
		}
	}
	if rows := infraRecordIDs(t, h, req(assignee, roleEigen), linie); len(rows) != 0 {
		t.Errorf("Reiter Vorgänge der Zugewiesenen: %v", rows)
	}
	if rows := infraRecordIDs(t, h, req(assignee, roleEigen), normal); len(rows) != 4 {
		t.Errorf("Reiter Vorgänge der Zugewiesenen an der normalen Anlage: %v", rows)
	}

	// Stellen mit eigenem SQL: Platzhalter und Sperre gegen die Datenbank
	tk := recs[1] // Ticket
	for _, who := range []struct{ uid, role string }{{outsider, roleAll}, {assignee, roleEigen}} {
		// idSight.SQL wie Board „zuletzt erledigt“ und Kennzahlen (Ausschluss bzw. Liste)
		s := h.scopeAllowedIDs(req(who.uid, who.role), "ticket")
		args := []any{"SL ticket " + sfx}
		ids := queryIDs(t, pool, `SELECT r.id::text FROM tickets r WHERE r.title = $1`+s.SQL("r.id::text", &args), args...)
		if containsStr(ids, tk.sub) || !containsStr(ids, tk.norm) {
			t.Errorf("idSight.SQL %s: %v", who.uid, ids)
		}
		// Strg+K (palette.go)
		var pal []string
		for _, p := range h.paletteRecords(req(who.uid, who.role), "SL ticket "+sfx) {
			pal = append(pal, p.ID)
		}
		if containsStr(pal, tk.sub) || !containsStr(pal, tk.norm) {
			t.Errorf("Strg+K %s: %v", who.uid, pal)
		}
		// Vorgänge für eine Lagerbuchung (part_booking.go)
		rec := httptest.NewRecorder()
		h.BookingRefsWeb(rec, httptest.NewRequest(http.MethodGet, "/inventory/booking/refs?q="+sfx, nil).WithContext(req(who.uid, who.role).Context()))
		var refs struct{ Results []map[string]string }
		if err := json.Unmarshal(rec.Body.Bytes(), &refs); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("Buchungs-Vorgänge: %d %s", rec.Code, rec.Body)
		}
		var vals []string
		for _, x := range refs.Results {
			vals = append(vals, x["value"])
		}
		if containsStr(vals, "ticket:"+tk.sub) || !containsStr(vals, "ticket:"+tk.norm) {
			t.Errorf("Buchungs-Vorgänge %s: %v", who.uid, vals)
		}
		// Messwerte im Copilot (copilot_data.go, Import-Zuordnungen ohne Beteiligte)
		d := &copilotData{h: h, userID: who.uid, scope: h.deptScopeFor(ctx, who.uid, who.role)}
		vrows, err := d.importValuesFor(ctx, "", []string{presse, normal})
		if err != nil {
			t.Fatalf("Messwerte: %v", err)
		}
		var vinfra []string
		for _, v := range vrows {
			vinfra = append(vinfra, v.infraID)
		}
		if containsStr(vinfra, presse) || !containsStr(vinfra, normal) {
			t.Errorf("Messwerte %s: %v", who.uid, vinfra)
		}
	}
	// Wartungsarchiv bei Rechten überall: Ausschlüsse als ExceptIDs (maintenance_web.go)
	mt := recs[3]
	exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = NOW() WHERE id = ANY($1::uuid[])`, []string{mt.sub, mt.norm})
	var except []string
	if ms := h.scopeAllowedIDs(req(outsider, roleAll), "maintenance_task"); ms != nil {
		except = idList(ms.deny)
	}
	entries, _, err := maintenance.NewRepository(pool).ArchiveTasks(ctx, maintenance.ArchiveFilter{Query: "SL maintenance_task " + sfx, ExceptIDs: except, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var arch []string
	for _, e := range entries {
		arch = append(arch, e.Task.ID)
	}
	if containsStr(arch, mt.sub) || !containsStr(arch, mt.norm) {
		t.Errorf("Wartungsarchiv: %v", arch)
	}

	// Lader scheitert: jede Anlage gilt als gesperrt – nur Vorgänge ohne Anlage
	hb := &Handler{db: pool, rbac: rb, construction: &constructionCache{load: func(context.Context) (*constructionSnapshot, error) {
		return nil, errors.New("kaputt")
	}}}
	bs := hb.deptScopeFor(ctx, outsider, roleAll)
	if bs == nil || !bs.Broken {
		t.Fatalf("Sicht bei Ladefehler: %+v", bs)
	}
	f := hb.allowedIDsFor(ctx, bs, "fault")
	if f.OK(recs[0].norm) || f.OK(recs[0].sub) || !f.OK(noInfraFault) {
		t.Errorf("Ladefehler: normal %v, im Bau %v, ohne Anlage %v", f.OK(recs[0].norm), f.OK(recs[0].sub), f.OK(noInfraFault))
	}
	if s := hb.allowedIDsFor(ctx, bs, "it_asset"); !s.OK(itAsset) {
		t.Error("Ladefehler: IT-Gerät (ausgenommen) verschwunden")
	}
	if locked, err := hb.recordLockedBySight(ctx, bs, "fault", recs[0].norm); err != nil || !locked {
		t.Errorf("Ladefehler: Störung an normaler Anlage nicht als gesperrt gemeldet: %v %v", locked, err)
	}
	if locked, _ := hb.recordLockedBySight(ctx, bs, "fault", noInfraFault); locked {
		t.Error("Ladefehler: Störung ohne Anlage als gesperrt gemeldet")
	}
}

// queryIDs: erste Spalte aller Zeilen als Text.
func queryIDs(t *testing.T, pool *pgxpool.Pool, q string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// itVisibleIDsOK: steht das IT-Gerät in der Liste der IT-Seite?
func (h *Handler) itVisibleIDsOK(r *http.Request, id string) bool {
	v := h.itVisibleIDs(r)
	return v == nil || v[id]
}

// infraRecordIDs: Kennungen im Reiter „Vorgänge“ der Anlage (samt Unteranlagen).
func infraRecordIDs(t *testing.T, h *Handler, r *http.Request, infra string) []string {
	t.Helper()
	rr := httptest.NewRequest(http.MethodGet, "/infrastructure/"+infra+"/records", nil).WithContext(r.Context())
	res, err := h.loadInfraRecords(rr.Context(), rr, infra)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, row := range res.Rows {
		out = append(out, row.ID)
	}
	return out
}
