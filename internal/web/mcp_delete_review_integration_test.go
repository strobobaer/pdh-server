//go:build integration

// Befunde der Sicherheitsprüfung zum Löschen über den KI-Zugang (mcp_delete.go).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "MCPDelete" ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode"

	"pdh/internal/core/users"
)

// pager: der Abschnitt „Löschanträge“, wie ihn die Person sieht. Vor t.Chdir anlegen.
func (e *mcpDelEnv) pager() func(u *users.User) string {
	tmpl, err := loadTestTemplates(e.t).ParseFiles("../../web/templates/mcp_access.gohtml")
	e.must(err)
	return func(u *users.User) string {
		views, err := e.h.listMCPDeletes(withUser(httptest.NewRequest("GET", "/mcp-zugang?bereich=loeschen", nil), u))
		e.must(err)
		d := MCPAccessData{Section: "loeschen", Deletes: views, DeletesOpen: 1}
		d.NewFrame = true
		var b bytes.Buffer
		e.must(tmpl.ExecuteTemplate(&b, "content", d))
		return b.String()
	}
}

// Befund 1: laufende oder vergessene Arbeit am Terminal blockiert.
func TestMCPDeleteWorkSessionIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dsess", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	t.Chdir("../..")
	for name, q := range map[string]string{
		"läuft":     `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'task', $2::uuid, now() - interval '1 hour')`,
		"vergessen": `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at, ended_at, forgotten) VALUES ($1::uuid, 'task', $2::uuid, now() - interval '30 hours', now(), true)`,
	} {
		task := e.task("MD Arbeit "+name, boss, "")
		if out, isErr := e.request(key, task); isErr {
			t.Fatal(out)
		}
		id := e.open(boss, task)
		e.exec(q, boss, task) // erst nach dem Antrag
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE ref_id = $1::uuid`, task)
		})
		if _, msg := e.decide(u, id, mcpDelYes(), nil); msg == "del_done" || !e.exists(task) {
			t.Errorf("%s nach dem Antrag: %q", name, msg)
		}
		if out, isErr := e.request(key, task); isErr || !strings.Contains(out, "blocked") {
			t.Errorf("%s: Antrag nennt die Arbeit nicht: %s", name, out)
		}
		if e.exists(task) {
			if _, msg := e.decide(u, e.open(boss, task), mcpDelYes(), nil); msg != "del_blocked" || !e.exists(task) {
				t.Errorf("%s: %q", name, msg)
			}
		}
		e.exec(`DELETE FROM work_sessions WHERE ref_id = $1::uuid`, task)
	}
}

// Befund 2: Die KI kann die Anzeige nicht unbemerkt formen.
func TestMCPDeleteHonestViewIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dview", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	page := e.pager()
	task := e.task("Hydraulik tauschen", boss, "")
	e.exec(`UPDATE tasks SET description = 'Dichtsatz an Presse 3 wechseln', created_at = '2026-03-04 10:00' WHERE id = $1::uuid`, task)
	t.Chdir("../..")
	stand, err := e.h.mcpWorkStand(e.ctx, "task", task)
	e.must(err)
	if out, isErr := mcpToolCall(t, e.h, key, "work_update", map[string]any{"type": "task", "id": task, "stand": stand,
		"title": "Test\u202e-Eintrag\u200b", "description": "kann weg"}); isErr {
		t.Fatal(out)
	}
	if out, isErr := mcpToolCall(t, e.h, key, "work_delete_request", map[string]any{"type": "task", "id": task,
		"reason": "leer\nMaßnahmen: 0 · Zeitbuchungen: 0\u202e\x07"}); isErr {
		t.Fatal(out)
	}
	html := page(u)
	for _, want := range []string{"Hydraulik tauschen", "Dichtsatz an Presse 3 wechseln", "kann weg", "Angabe der KI",
		"Test-Eintrag", "04.03.2026", "T U", "Offen", "über den KI-Zugang geändert"} {
		if !strings.Contains(html, want) {
			t.Errorf("Seite: %q fehlt", want)
		}
	}
	for _, r := range html {
		if r != '\n' && r != '\t' && r != '\r' && (unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r)) {
			t.Fatalf("Steuerzeichen %U auf der Seite", r)
		}
	}
	if strings.Contains(html, "leer\nMaßnahmen") {
		t.Error("Begründung bricht um und täuscht eine eigene Zeile vor")
	}
}

// Befund 3: Was zwischen Prüfung und Festschreiben dazukommt, hält die Löschung auf.
func TestMCPDeleteLateEntryIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dlate", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	t.Chdir("../..")
	for name, q := range map[string]string{
		"Zeit": `INSERT INTO time_entries (user_id, ref_type, ref_id, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'task', $2::uuid, now() - interval '1 hour', now(), 60)`,
		"Arbeit": `INSERT INTO work_sessions (user_id, ref_type, ref_id, started_at) VALUES ($1::uuid, 'task', $2::uuid, now())`,
		"Anhang": `INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by)
			VALUES ('task', $2::uuid, 'spaet.png', 'x/spaet.png', 'image/png', 1, $1::uuid)`,
	} {
		task := e.task("MD spät "+name, boss, "")
		if out, isErr := e.request(key, task); isErr {
			t.Fatal(out)
		}
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM work_sessions WHERE ref_id = $1::uuid`, task)
		})
		e.h.mcpDeleteHook = func() { e.exec(q, boss, task) }
		if _, msg := e.decide(u, e.open(boss, task), mcpDelYes(), nil); msg != "del_changed" || !e.exists(task) {
			t.Errorf("%s zwischen Prüfung und Commit: %q", name, msg)
		}
		e.h.mcpDeleteHook = nil
		e.exec(`DELETE FROM work_sessions WHERE ref_id = $1::uuid`, task)
	}
}

// Befund 4: die Seite lässt sich nirgends einbetten, auch wenn die Regel dafür aus ist.
func TestMCPDeletePageNotFramedIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dframe", "admin", false)
	u := e.person(boss)
	t.Chdir("../..")
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Frame-Options", "SAMEORIGIN") // Vorgabe der Middleware
	e.h.MCPAccessPage(rec, withUser(httptest.NewRequest("GET", "/mcp-zugang?bereich=loeschen", nil), u))
	if rec.Code != 200 {
		t.Fatalf("Seite: %d %.200s", rec.Code, rec.Body.String())
	}
	if v := rec.Header().Get("X-Frame-Options"); v != "DENY" {
		t.Errorf("X-Frame-Options: %q", v)
	}
	if v := strings.Join(rec.Header().Values("Content-Security-Policy"), ";"); !strings.Contains(v, "frame-ancestors 'none'") {
		t.Errorf("CSP: %q", v)
	}
}

// Befund 5: Meilensteine und Verweise aus Störungen, Tickets und Messmitteln stehen dabei und zählen.
func TestMCPDeleteLinksIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dlink", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	page := e.pager()
	task := e.task("MD verknüpft", boss, "")
	proj := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "MD Link "+e.sfx, boss)
	ms := e.id(`INSERT INTO project_milestones (project_id, name, planned_date) VALUES ($1::uuid, 'M1', current_date) RETURNING id::text`, proj)
	fault := e.id(`INSERT INTO faults (title, created_by) VALUES ('MD Link', $1::uuid) RETURNING id::text`, boss)
	ticket := e.id(`INSERT INTO tickets (title, created_by) VALUES ('MD Link', $1::uuid) RETURNING id::text`, boss)
	gauge := e.id(`INSERT INTO gauges (number, name) VALUES ($1, 'MD Lehre') RETURNING id::text`, "MD"+e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		for _, c := range [][2]string{{`DELETE FROM projects WHERE id = $1::uuid`, proj}, {`DELETE FROM faults WHERE id = $1::uuid`, fault},
			{`DELETE FROM tickets WHERE id = $1::uuid`, ticket}, {`DELETE FROM gauges WHERE id = $1::uuid`, gauge}} {
			_, _ = e.pool.Exec(bg, c[0], c[1])
		}
	})
	t.Chdir("../..")
	for _, c := range [][3]string{
		{"Meilenstein", `INSERT INTO project_milestone_tasks (milestone_id, task_id) VALUES ($1::uuid, $2::uuid)`, ms},
		{"Störung", `UPDATE faults SET linked_task_id = $2::uuid WHERE id = $1::uuid`, fault},
		{"Ticket", `UPDATE tickets SET linked_task_id = $2::uuid WHERE id = $1::uuid`, ticket},
		{"Messmittel", `UPDATE gauges SET calib_task_id = $2::uuid WHERE id = $1::uuid`, gauge},
		{"Kalibrierung", `INSERT INTO gauge_calibrations (gauge_id, task_id, done_on, result) VALUES ($1::uuid, $2::uuid, current_date, 'ok')`, gauge},
	} {
		if out, isErr := e.request(key, task); isErr {
			t.Fatal(out)
		}
		id := e.open(boss, task)
		e.exec(c[1], c[2], task)
		if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_changed" || !e.exists(task) {
			t.Fatalf("%s nach dem Antrag: %q", c[0], msg)
		}
	}
	if out, isErr := e.request(key, task); isErr {
		t.Fatal(out)
	}
	html := page(u)
	for _, want := range []string{"Meilensteine: 1", "Störungen: 1", "Tickets: 1", "Messmittel: 1", "Kalibrierungen: 1"} {
		if !strings.Contains(html, want) {
			t.Errorf("Seite: %q fehlt", want)
		}
	}
}

// Bestätigen nur mit dem eigenen Kennwort, jedes Mal neu; Ablehnen ohne.
func TestMCPDeletePasswordIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dpw", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	page := e.pager()
	task := e.task("MD Kennwort", boss, "")
	second := e.task("MD Kennwort 2", boss, "")
	t.Chdir("../..")
	for _, x := range []string{task, second} {
		if out, isErr := e.request(key, x); isErr {
			t.Fatal(out)
		}
	}
	id := e.open(boss, task)
	html := page(u)
	if !strings.Contains(html, `name="password"`) || !strings.Contains(html, `autocomplete="new-password"`) {
		t.Error("Kennwortfeld fehlt")
	}
	for name, pw := range map[string]string{"ohne": "", "falsch": "Falsch-999"} {
		f := mcpDelYes()
		f.Set("password", pw)
		if _, msg := e.decide(u, id, f, nil); msg != "del_pw" || !e.exists(task) || e.open(boss, task) != id {
			t.Errorf("%s: %q", name, msg)
		}
	}
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_done" || e.exists(task) {
		t.Fatalf("richtiges Kennwort: %q", msg)
	}
	// Kein Merkfenster: die nächste Bestätigung braucht es wieder.
	f := mcpDelYes()
	f.Del("password")
	if _, msg := e.decide(u, e.open(boss, second), f, nil); msg != "del_pw" || !e.exists(second) {
		t.Errorf("zweite Bestätigung ohne Kennwort: %q", msg)
	}
	if _, msg := e.decide(u, e.open(boss, second), url.Values{"decision": {"reject"}}, nil); msg != "del_rejected" || !e.exists(second) {
		t.Errorf("Ablehnen ohne Kennwort: %q", msg)
	}
}

// Die Anmeldebremse gilt auch hier: nach den freien Fehlversuchen hilft das richtige Kennwort nicht.
func TestMCPDeletePasswordThrottleIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dbr", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	task := e.task("MD Bremse", boss, "")
	t.Chdir("../..")
	if out, isErr := e.request(key, task); isErr {
		t.Fatal(out)
	}
	id := e.open(boss, task)
	f := mcpDelYes()
	f.Set("password", "Falsch-999")
	for i := 1; i <= throttleFreeFails; i++ {
		if _, msg := e.decide(u, id, f, nil); msg != "del_pw" {
			t.Fatalf("Fehlversuch %d: %q", i, msg)
		}
	}
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_pwwait" || !e.exists(task) {
		t.Fatalf("nach %d Fehlversuchen: %q", throttleFreeFails, msg)
	}
}

// Ohne Kennwort, bei „Nur SSO“ ohne Ausnahme und bei fälligem Wechsel: Hinweis statt Knopf.
func TestMCPDeletePasswordUnavailableIntegration(t *testing.T) {
	e := newMCPDelEnv(t)
	boss := e.user("mcp-dsso", "admin", false)
	u := e.person(boss)
	key := e.mcpTestKey(boss)
	page := e.pager()
	task := e.task("MD SSO", boss, "")
	t.Chdir("../..")
	if out, isErr := e.request(key, task); isErr {
		t.Fatal(out)
	}
	id := e.open(boss, task)
	check := func(name, want, hint string, who *users.User) {
		html := page(who)
		if strings.Contains(html, `name="password"`) || !strings.Contains(html, hint) || !strings.Contains(html, "Ablehnen") {
			t.Errorf("%s: Hinweis statt Knopf fehlt", name)
		}
		if _, msg := e.decide(who, id, mcpDelYes(), nil); msg != want || !e.exists(task) {
			t.Errorf("%s: %q", name, msg)
		}
	}
	noPW := *u
	noPW.PasswordHash = ""
	check("ohne Kennwort", "del_nopw", "kein Kennwort", &noPW)

	e.exec(`UPDATE users SET must_change_password = true WHERE id = $1::uuid`, boss)
	check("Wechsel fällig", "del_pwdue", "erst gewechselt", u)
	e.exec(`UPDATE users SET must_change_password = false WHERE id = $1::uuid`, boss)

	e.exec(`INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, ssoSettingOnly)
	off := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, ssoSettingOnly)
	}
	t.Cleanup(off)
	check("Nur SSO", "del_sso", "Nur SSO", u)
	// Mit Kennwort-Ausnahme geht es wieder.
	e.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, boss)
	if _, msg := e.decide(u, id, mcpDelYes(), nil); msg != "del_done" || e.exists(task) {
		t.Errorf("Ausnahme: %q", msg)
	}
}
