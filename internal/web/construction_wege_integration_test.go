//go:build integration

// Projektmodus, Schlussprüfung vor dem Freischalten: die zuletzt offenen Wege (Wartungsprotokoll,
// HMI-Liveverbindung, ausgefüllte Formulare, gespeicherte Störungsanalysen, Werks-Kennzahlen).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestConstructionWege
package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/protocol"
)

// round: Rundgang an der Halle (nicht im Bau) mit einer Station an der Presse (im Bau).
func (e *b2Env) round(t *testing.T) (task, step, secret string) {
	task, step = e.station()
	secret = "WEGWERT" + e.sfx
	e.exec(`UPDATE maintenance_task_steps SET value = $2, done = true, in_range = false, label = 'Druck' WHERE id = $1::uuid`, step, secret)
	e.exec(`UPDATE maintenance_tasks SET status = 'done', completed_at = now() WHERE id = $1::uuid`, task)
	return task, step, secret
}

func TestConstructionWegeProtocol(t *testing.T) {
	e := newB2Env(t)
	task, step, _ := e.round(t)
	att := func(ref, refID, protoTask, name string) string {
		id := e.id(`INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by, doc_kind, protocol_task_id)
			VALUES ($1, $2::uuid, $3, $4, 'application/pdf', 1, $5::uuid, 'protocol', NULLIF($6,'')::uuid) RETURNING id::text`,
			ref, refID, name, ref+"/"+refID+"/"+name, e.creator, protoTask)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = $1::uuid`, id) })
		return id
	}
	atTask := "proto-auftrag-" + e.sfx + ".pdf"
	atHalle := "proto-anlage-" + e.sfx + ".pdf"
	att("maintenance_task", task, "", atTask)
	att("infrastructure", e.halle, task, atHalle)
	att("maint_check_result", step, "", "foto-"+e.sfx+".jpg")

	p := &protocol.Protocol{Kind: protocol.KindMaintenance, TaskID: task, InfraID: e.halle}
	if e.a.h.protoSight(e.req(e.out, http.MethodGet, "/"), p) {
		t.Error("Protokoll: Nicht-Mitglied sieht das Protokoll mit Station im Bau")
	}
	if !e.a.h.protoSight(e.req(e.in, http.MethodGet, "/"), p) {
		t.Error("Protokoll: Mitglied sieht das Protokoll nicht")
	}
	for what, f := range map[string]struct{ ref, id, kind, rel string }{
		"Protokoll am Auftrag": {"maintenance_task", task, "protocol", "maintenance_task/" + task + "/" + atTask},
		"Protokoll-Kopie":      {"infrastructure", e.halle, "protocol", "infrastructure/" + e.halle + "/" + atHalle},
		"Foto der Station":     {"maint_check_result", step, "", "maint_check_result/" + step + "/foto-" + e.sfx + ".jpg"},
	} {
		for _, x := range []struct {
			p    covPerson
			want bool
		}{{e.out, false}, {e.in, true}} {
			got, _, err := e.a.h.AttachmentRefVisible(e.req(x.p, http.MethodGet, "/"), f.ref, f.id, f.kind, f.rel)
			e.must(err)
			if got != x.want {
				t.Errorf("Datei %s für %s: sichtbar=%v", what, x.p.key, got)
			}
		}
	}
	r := chi.NewRouter()
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(e.a.h.APIDepartmentScope)
		r.Mount("/attachments", attachments.NewHandler(attachments.NewService(attachments.NewRepository(e.pool))).Routes(cpSecret))
	})
	api := &covApp{e: e.b5Env, h: e.a.h, root: r}
	for name, path := range map[string]string{atTask: "/api/v1/attachments/maintenance_task/" + task, atHalle: "/api/v1/attachments/infrastructure/" + e.halle} {
		e.both("Anhangsliste "+path, name, func(p covPerson) string {
			return api.do(p, http.MethodGet, path, "", "").Body.String()
		})
	}
}

func TestConstructionWegeMaintenanceNotify(t *testing.T) {
	e := newB2Env(t)
	task, _, secret := e.round(t)
	e.exec(`UPDATE maintenance_tasks SET responsible_to = $2::uuid, assigned_to = $3::uuid WHERE id = $1::uuid`, task, e.out.uid, e.in.uid)
	m, err := e.a.h.loadMaintProtocol(context.Background(), task, e.creator)
	e.must(err)
	e.a.h.notifyMaintenanceDone(context.Background(), m, task, e.creator, "")
	got := func(uid string) string {
		var s string
		e.must(e.pool.QueryRow(context.Background(), `SELECT COALESCE(string_agg(m.body, ' | '), '') FROM chat_messages m
			JOIN chat_members c ON c.conversation_id = m.conversation_id WHERE c.user_id = $1::uuid AND m.body LIKE '%' || $2 || '%'`, uid, task).Scan(&s))
		return s
	}
	for i := 0; i < 50 && (got(e.out.uid) == "" || got(e.in.uid) == ""); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if s := got(e.out.uid); s == "" || strings.Contains(s, secret) {
		t.Errorf("Rückmeldung Nicht-Mitglied: %q", s)
	}
	if s := got(e.in.uid); !strings.Contains(s, secret) {
		t.Errorf("Rückmeldung Mitglied ohne Messwert: %q", s)
	}
}

func TestConstructionWegeArchiveFilter(t *testing.T) {
	e := newB2Env(t)
	task, _, _ := e.round(t)
	title := e.id(`SELECT title FROM maintenance_tasks WHERE id = $1::uuid`, task)
	e.both("Wartung Erledigt, Filter auf Anlage im Bau", title, func(p covPerson) string {
		return e.a.do(p, http.MethodGet, "/maintenance?view=archive&chip=done&infra="+e.presse, "", "").Body.String()
	})
	// „nur mit Abweichungen“ darf die Abweichung an der Station nicht verraten
	e.both("Wartung Erledigt, nur Abweichungen", title, func(p covPerson) string {
		return e.a.do(p, http.MethodGet, "/maintenance?view=archive&chip=done&dev=1", "", "").Body.String()
	})
	sum := func(p covPerson) int {
		d := MaintenancePageData{}
		e.a.h.maintArchiveRows(context.Background(), e.req(p, http.MethodGet, "/maintenance?view=archive&q="+e.sfx), &d, nil, false)
		n := 0
		for _, row := range d.Done {
			n += row.Points + row.OutOfRange + row.Unchecked + row.Photos
		}
		return n
	}
	if n := sum(e.out); n != 0 {
		t.Errorf("Archivzeile Nicht-Mitglied zählt Punkte der Station: %d", n)
	}
	if n := sum(e.in); n == 0 {
		t.Error("Archivzeile Mitglied ohne Zahlen")
	}
}

func TestConstructionWegeHMI(t *testing.T) {
	e := newB2Env(t)
	for _, x := range []struct {
		p    covPerson
		want bool
	}{{e.out, false}, {e.in, true}} {
		tok := e.token(x.p.uid)
		r := e.req(x.p, http.MethodGet, "/")
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		if got := e.a.h.hmiSessionValid(r, e.presse)(); got != x.want {
			t.Errorf("laufende HMI-Verbindung %s: gültig=%v", x.p.key, got)
		}
	}
}

func TestConstructionWegeForms(t *testing.T) {
	e := newB2Env(t)
	e.grant(e.out.uid, permFormsView, "", true)
	e.grant(e.in.uid, permFormsView, "", true)
	e.warm()
	doc := e.id(`INSERT INTO documents (kind, name, doc_number, scope) VALUES ('form_fill', $1, $2, 'company') RETURNING id::text`, "Weg "+e.sfx, "WEG-"+e.sfx)
	label := "WEGBEZUG" + e.sfx
	fault := e.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ('x', 'low', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	mk := func(uid, kind, art, ref, state string) string {
		id := e.id(`INSERT INTO form_instances (document_id, revision, doc_fingerprint, definition, created_by, ref_kind, ref_art, ref_id, ref_label)
			VALUES ($1::uuid, 1, repeat('a', 64), '{}', $2::uuid, $3, NULLIF($4,''), $5::uuid, $6) RETURNING id::text`, doc, uid, kind, art, ref, label)
		if state != fiDraft {
			e.exec(`UPDATE form_instances SET state = 'submitted', answers_fp = repeat('b', 64), submitted_at = now(), submitted_by = created_by, submitted_name = 'x',
				pdf_data = '\x255044462d'::bytea, pdf_sha256 = encode(sha256('\x255044462d'::bytea), 'hex') WHERE id = $1::uuid`, id)
		}
		return id
	}
	// Entwurf und Abgabe aus der Zeit vor dem Bau bzw. vor dem Austritt aus dem Projekt
	draft := mk(e.out.uid, "asset", "", e.presse, fiDraft)
	done := mk(e.out.uid, "record", "fault", fault, "submitted")
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM form_instances WHERE document_id = $1::uuid AND state = 'draft'`, doc)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, fault)
	})
	h := e.a.h
	for name, id := range map[string]string{"Entwurf": draft, "abgegeben": done} {
		fi, err := formInstLoad(context.Background(), e.pool, id, false)
		e.must(err)
		if h.formInstCanView(e.req(e.out, http.MethodGet, "/"), fi) {
			t.Errorf("Formular %s: Nicht-Mitglied darf ansehen", name)
		}
		if h.formInstMayFill(e.req(e.out, http.MethodGet, "/"), fi) {
			t.Errorf("Formular %s: Nicht-Mitglied darf ausfüllen", name)
		}
		if name == "abgegeben" && !h.formInstCanView(e.req(e.in, http.MethodGet, "/"), fi) {
			t.Errorf("Formular %s: Mitglied darf nicht ansehen", name)
		}
	}
	if d := h.formMyDrafts(e.req(e.out, http.MethodGet, "/")); strings.Contains(b2JSON(d), label) {
		t.Errorf("Entwurfsliste: %s", b2JSON(d))
	}
	count := func(p covPerson, view string) int {
		q, args := h.formInstListQuery(e.req(p, http.MethodGet, "/"), view, "", strings.ToLower(label))
		rows, err := e.pool.Query(context.Background(), q, args...)
		e.must(err)
		defer rows.Close()
		n := 0
		for rows.Next() {
			n++
		}
		e.must(rows.Err())
		return n
	}
	for _, view := range []string{"mine", "all"} {
		if n := count(e.out, view); n != 0 {
			t.Errorf("Liste %s Nicht-Mitglied: %d", view, n)
		}
	}
	if n := count(e.in, "all"); n != 1 {
		t.Errorf("Liste Mitglied: %d", n)
	}
}

func TestConstructionWegeAnalysis(t *testing.T) {
	e := newB2Env(t)
	mk := func(title, infra string) string {
		id := e.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, title, infra, e.creator)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, id) })
		return id
	}
	secret := "WEGANALYSE" + e.sfx
	bau := mk(secret, e.presse)
	free := mk("Weg frei "+e.sfx, e.halle)
	// gespeichert, als die Presse noch nicht im Bau war
	e.exec(`INSERT INTO fault_analyses (fault_id, summary, possible_causes, steps, similar_faults, confidence)
		VALUES ($1::uuid, $2, '[]', '[]', jsonb_build_array(jsonb_build_object('id', $3::text, 'title', $4::text, 'resolution', 'r', 'similarity', 0.9)), 0.5)`,
		free, "Zusammenfassung "+secret, bau, secret)
	for name, path := range map[string]string{"Schnittstelle": "/api/v1/faults/" + free + "/analysis", "Störungsseite": "/faults/" + free} {
		e.both("gespeicherte Analyse "+name, secret, func(p covPerson) string {
			return e.a.do(p, http.MethodGet, path, "", "").Body.String()
		})
	}
}

func TestConstructionWegeKennzahlen(t *testing.T) {
	e := newB2Env(t)
	e.grant(e.in.uid, permDowntimeView, "", true)
	e.grant(e.in.uid, permSetupView, "", true)
	e.warm()
	e.exec(`INSERT INTO downtimes (infrastructure_id, started_at, ended_at, reason_name, created_by) VALUES ($1::uuid, now() - interval '2 hour', now() - interval '1 hour', 'Weg', $2::uuid)`, e.presse, e.creator)
	act := e.id(`INSERT INTO cost_activities (number, name) VALUES ($1, $1) RETURNING id::text`, "WEG"+e.sfx)
	weekly := func() (n int) {
		e.must(e.pool.QueryRow(context.Background(), `SELECT COALESCE(sum(entries), 0) FROM stat.time_weekly`).Scan(&n))
		return n
	}
	before := weekly()
	e.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, infrastructure_id, activity_id, started_at, ended_at, duration_min)
		VALUES ($1::uuid, 'project', $4::uuid, $2::uuid, $3::uuid, now() - interval '2 hour', now() - interval '1 hour', 60)`, e.in.uid, e.presse, act, e.project)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM downtimes WHERE infrastructure_id = $1::uuid`, e.presse)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE activity_id = $1::uuid`, act)
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_activities WHERE id = $1::uuid`, act)
	})
	if got := weekly(); got != before {
		t.Errorf("stat.time_weekly zählt die Anlage im Bau: %d → %d", before, got)
	}
	var n int
	e.must(e.pool.QueryRow(context.Background(), `SELECT count(*) FROM stat.time_daily WHERE activity_name LIKE '%' || $1`, "WEG"+e.sfx).Scan(&n))
	if n != 0 {
		t.Error("stat.time_daily zählt die Anlage im Bau")
	}
	rows := func(path string) string {
		b := e.a.do(e.in, http.MethodGet, path, "", "").Body.String()
		// nur die Auswertung zählt, nicht Baum und Auswahl
		if i := strings.Index(b, "<table"); i >= 0 {
			if j := strings.LastIndex(b, "</table>"); j > i {
				return b[i:j]
			}
		}
		return ""
	}
	if s := rows("/downtime?tab=report&work=0"); strings.Contains(s, e.presseName) {
		t.Errorf("Stillstand-Auswertung über alle Anlagen zählt die Anlage im Bau: %.600s", s)
	}
	if s := rows("/downtime?tab=report&work=0&infra=" + e.presse); !strings.Contains(s, e.presseName) {
		t.Errorf("Stillstand-Auswertung an der Anlage selbst fehlt für das Mitglied: %.600s", s)
	}
}
