//go:build integration

// Rechtskataster (Migration 561): Rückfüllung, Rechte, „Gilt für uns“, Pflichten, Anwenden auf Anlagen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LegalRegister ./internal/web/
package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Erster Lauf der Migration auf dem Stand davor: Gruppen, zusätzliche Rechte, niemand ungewollt erweitert.
func TestLegalRegisterMigrationFirstRun(t *testing.T) {
	e := newSREnv(t)
	raw, err := os.ReadFile("../../migrations/561_legal_register.up.sql")
	e.must(err)
	role := func(key string) {
		e.exec(`INSERT INTO roles (key, label, is_builtin, level) VALUES ($1, $1, false, 50)`, key)
	}
	rolePerm := func(key, perm, dept string) {
		e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id)
			SELECT r.id, p.id, NULLIF($3, '')::uuid FROM roles r, permissions p WHERE r.key = $1 AND p.key = $2`, key, perm, dept)
	}
	pflege, abt, dok, bereich := "lrpf"+e.sfx, "lrab"+e.sfx, "lrdo"+e.sfx, "lrbe"+e.sfx
	for _, k := range []string{pflege, abt, dok, bereich} {
		role(k)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM roles WHERE key = ANY($1::text[])`, []string{pflege, abt, dok, bereich})
	})
	rolePerm(pflege, "infrastructure.obligations", "")
	rolePerm(pflege, "legal.edit", e.dA) // bisher nur in einer Abteilung
	rolePerm(abt, "infrastructure.obligations", e.dA)
	rolePerm(dok, "infrastructure.obligations", "")
	rolePerm(dok, "legal.edit", "")
	rolePerm(bereich, "infrastructure.admin", "") // der Bereichsadministrator hat auch die Prüfpflichten
	normal, denied, limited := e.user("lrno", pflege, false), e.user("lrde", pflege, false), e.user("lrli", pflege, false)
	keep, own, ownDenied := e.user("lrke", dok, false), e.user("lrow", abt, false), e.user("lrod", abt, false)
	e.grant(denied, "infrastructure.obligations", "", false)
	e.grant(limited, "infrastructure.obligations", e.dB, true)
	e.grant(keep, "infrastructure.obligations", "", false)
	e.grant(own, "infrastructure.obligations", "", true)
	e.grant(ownDenied, "infrastructure.obligations", "", true)
	e.grant(ownDenied, "legal.edit", "", false)
	area, areaDenied, areaLimited := e.user("lrba", bereich, false), e.user("lrbd", bereich, false), e.user("lrbl", bereich, false)
	e.grant(areaDenied, "infrastructure.admin", "", false)
	e.grant(areaLimited, "infrastructure.admin", e.dB, true)
	both, ownArea, ownLimited := e.user("lrbb", pflege, false), e.user("lroa", abt, false), e.user("lrol", abt, false)
	e.grant(both, "infrastructure.admin", "", false) // die Prüfpflichten kommen weiter aus der Rolle
	e.grant(ownArea, "infrastructure.admin", "", true)
	e.grant(ownLimited, "infrastructure.obligations", "", true)
	e.grant(ownLimited, "legal.edit", e.dA, true)
	partial := e.user("lrpa", pflege, false)
	e.grant(partial, "infrastructure.obligations", e.dB, true)
	e.grant(partial, "infrastructure.admin", "", true)

	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	do := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(e.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	do(`ALTER TABLE legal_sources DROP COLUMN grp, DROP COLUMN applies, DROP COLUMN applies_reason, DROP COLUMN applies_by,
		DROP COLUMN applies_at, DROP COLUMN summary, DROP COLUMN valid_from, DROP COLUMN valid_to`)
	do(`INSERT INTO legal_sources (key, title, mark, kind) VALUES ('bm-betrsichv-krane', 'a', 'G', 'gesetz'), ('bm-dguv-v68', 'b', 'S', 'gesetz'),
		('bm-asr-a1-7', 'c', 'S', 'verwaltung'), ('bm-en-50699', 'd', 'S', 'praxis'), ('bm-masch-vo', 'e', 'G', 'gesetz') ON CONFLICT (key) DO NOTHING`)
	do(string(raw))

	for key, want := range map[string]string{"bm-betrsichv-krane": "verordnung", "bm-dguv-v68": "dguv", "bm-asr-a1-7": "regel",
		"bm-en-50699": "norm", "bm-masch-vo": "eu", "hgb-240": "gesetz", "estr-5-3": "praxis"} {
		var grp, applies string
		if err := tx.QueryRow(e.ctx, `SELECT grp, applies FROM legal_sources WHERE key = $1`, key).Scan(&grp, &applies); err != nil || grp != want || applies != "open" {
			t.Errorf("%s: Gruppe %q (statt %q), gilt %q, %v", key, grp, want, applies, err)
		}
	}
	// wirksamer Umfang von legal.edit: "all", Abteilung oder "" – persönlicher Eintrag vor Rolle
	scope := func(uid string) (s string) {
		t.Helper()
		if err := tx.QueryRow(e.ctx, `SELECT COALESCE(
			(SELECT CASE WHEN NOT up.granted THEN '-' ELSE COALESCE(up.department_id::text, 'all') END FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
			  WHERE up.user_id = u.id AND p.key = 'legal.edit'),
			(SELECT COALESCE(rp.department_id::text, 'all') FROM role_permissions rp JOIN permissions p ON p.id = rp.permission_id JOIN roles r ON r.id = rp.role_id
			  WHERE r.key = u.role::text AND p.key = 'legal.edit'), '-') FROM users u WHERE u.id = $1::uuid`, uid).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	check := func(when string) {
		t.Helper()
		for _, c := range []struct{ name, uid, want string }{
			{"Pflege überall", normal, "all"}, {"Prüfpflichten persönlich entzogen", denied, e.dA}, {"persönlich begrenzt", limited, e.dA},
			{"hatte es schon", keep, "all"}, {"Einzelrecht überall", own, "all"}, {"legal.edit persönlich entzogen", ownDenied, "-"},
			{"Bereichsadministrator", area, "all"}, {"Bereichsadministrator persönlich entzogen", areaDenied, "-"}, {"Bereichsadministrator persönlich begrenzt", areaLimited, "-"},
			{"nur Bereichsadministrator entzogen, Prüfpflichten aus der Rolle", both, "all"}, {"Bereichsadministrator als Einzelrecht", ownArea, "all"},
			{"legal.edit persönlich begrenzt", ownLimited, e.dA}, {"Prüfpflichten begrenzt, Bereichsadministrator überall", partial, "all"},
		} {
			if got := scope(c.uid); got != c.want {
				t.Errorf("%s, %s: %q statt %q", when, c.name, got, c.want)
			}
		}
		var n int
		if err := tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE p.key = 'legal.edit' AND r.key IN ('terminal', $1)`, abt).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: Terminal oder Rolle mit Abteilungsgrenze hat legal.edit (%d, %v)", when, n, err)
		}
	}
	check("erster Lauf")
	// zweiter Lauf: entzogen bleibt entzogen
	do(`DELETE FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE key = $1) AND permission_id = (SELECT id FROM permissions WHERE key = 'legal.edit')`, dok)
	do(`UPDATE legal_sources SET grp = 'eigen' WHERE key = 'hgb-240'`)
	do(string(raw))
	var grp string
	if err := tx.QueryRow(e.ctx, `SELECT grp FROM legal_sources WHERE key = 'hgb-240'`).Scan(&grp); err != nil || grp != "eigen" {
		t.Errorf("zweiter Lauf überschreibt die Gruppe: %q %v", grp, err)
	}
	if got := scope(keep); got != "-" {
		t.Errorf("zweiter Lauf gibt Entzogenes zurück: %q", got)
	}
}

// legalRegEnv: zwei Abteilungen mit je einer Anlage, Pflegende überall und nur in A, eigene Vorschrift und Vorschläge.
type legalRegEnv struct {
	head string // X-PDH-Error der letzten Antwort
	*legalEnv
	editor, local, reader, boss, nobody string
	pA, pA2, pB, src                    string
}

func newLegalRegEnv(t *testing.T) *legalRegEnv {
	e := &legalRegEnv{legalEnv: newLegalEnv(t)}
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	const ob = "infrastructure.obligations"
	e.editor = e.newFrameUser("lred", "legal.edit", ob, "infrastructure.view")
	e.local = e.newFrameUser("lrlo", "legal.view", ob+"@"+e.dA, "infrastructure.view@"+e.dA)
	e.reader = e.newFrameUser("lrre", "legal.view", "infrastructure.view")
	e.boss = e.newFrameUser("lrbo", "legal.admin", "legal.edit")
	e.nobody = e.newFrameUser("lrna", ob)
	e.pA, e.pA2, e.pB = e.plant("LR-Presse", e.dA), e.plant("LR-Regal", e.dA), e.plant("LR-Halle", e.dB)
	key := "lr-" + e.sfx
	e.src = e.str(`INSERT INTO legal_sources (key, title, citation, url, edition, mark, kind, grp) VALUES ($1, 'LR-Vorschrift ' || $2::text, '§ 1', 'https://example.org/lr', 'Stand A', 'G', 'gesetz', 'verordnung')
		RETURNING id::text`, key, e.sfx)
	e.h.legalShippedList = []legalShipped{{Key: key, Title: "LR-Vorschrift " + e.sfx, Edition: "Stand A", Retrieved: "2026-12-28"}}
	e.h.legalDutyShippedList = []legalDutyShipped{
		{Key: key + "/jahr", Source: key, Title: "LR jährlich " + e.sfx, Paragraph: "§ 1 Abs. 2", Link: "https://example.org/lr1", Description: "Mindestens jährlich.", Binding: legalRequired, Kind: "inspection", Months: 12, Inspector: "Sachkundige Person", Proof: "Protokoll"},
		{Key: key + "/offen", Source: key, Title: "LR offen " + e.sfx, Paragraph: "§ 2", Link: "https://example.org/lr2", Description: "Regelmäßig.", Binding: legalRequired, Kind: "risk_assessment", Months: legalOpenTerm}}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE infrastructure_id = ANY($1::uuid[])`, []string{e.pA, e.pA2, e.pB})
		_, _ = e.pool.Exec(bg, `DELETE FROM legal_duty_log WHERE duty_id IN (SELECT id FROM legal_duties WHERE source_id = $1::uuid)`, e.src)
		_, _ = e.pool.Exec(bg, `DELETE FROM legal_duties WHERE source_id = $1::uuid`, e.src)
		_, _ = e.pool.Exec(bg, `DELETE FROM legal_duty_shipped WHERE key LIKE $1`, key+"%")
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{e.src, e.pA, e.pA2, e.pB})
	})
	e.warm()
	return e
}

// call: Anfrage über die Routen des Katasters.
func (e *legalRegEnv) call(method, uid, path string, f url.Values) (int, string, string) {
	e.t.Helper()
	rt := chi.NewRouter()
	h := e.h
	rt.Get("/rechtsquellen", h.LegalPage)
	rt.Post("/rechtsquellen", h.LegalSaveWeb)
	rt.Post("/rechtsquellen/{id}", h.LegalSaveWeb)
	rt.Get("/rechtsquellen/druck", h.LegalPrintPage)
	rt.Post("/rechtsquellen/{id}/gilt", h.LegalAppliesWeb)
	rt.Post("/rechtsquellen/pflicht", h.LegalDutySaveWeb)
	rt.Post("/rechtsquellen/pflicht/{id}", h.LegalDutySaveWeb)
	rt.Post("/rechtsquellen/pflicht/{id}/bestaetigen", h.LegalDutyConfirmWeb)
	rt.Post("/rechtsquellen/pflicht/{id}/delete", h.LegalDutyDeleteWeb)
	rt.Get("/rechtsquellen/pflicht/{id}/anwenden", h.LegalApplyPage)
	rt.Post("/rechtsquellen/pflicht/{id}/anwenden", h.LegalApplyWeb)
	rt.Post("/rechtsquellen/pflichtvorschlag/uebernehmen", h.LegalSuggestionAcceptWeb)
	rt.Post("/rechtsquellen/pflichtvorschlag/verwerfen", h.LegalSuggestionRejectWeb)
	rt.Post("/rechtsquellen/{id}/delete", h.LegalDeleteWeb)
	e.companyRoutes(rt)
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, e.req(method, path, uid, f))
	e.head = w.Header().Get("X-PDH-Error")
	return w.Code, w.Header().Get("Location"), html.UnescapeString(w.Body.String())
}

func (e *legalRegEnv) want(what string, got, want int, body string) {
	e.t.Helper()
	if got != want {
		e.t.Fatalf("%s: HTTP %d statt %d: %.400s", what, got, want, body)
	}
}

func TestLegalRegisterAppliesAndRights(t *testing.T) {
	e := newLegalRegEnv(t)
	path := "/rechtsquellen/" + e.src + "/gilt"
	for _, uid := range []string{e.reader, e.local, e.nobody} {
		code, _, body := e.call("POST", uid, path, url.Values{"gilt": {"yes"}})
		e.want("bewerten ohne Recht", code, http.StatusForbidden, body)
	}
	code, _, body := e.call("POST", e.editor, path, url.Values{"gilt": {"no"}})
	if code != http.StatusConflict || !strings.Contains(body, "Bitte begründen") {
		t.Errorf("„gilt nicht“ ohne Begründung: HTTP %d", code)
	}
	code, _, body = e.call("POST", e.editor, path, url.Values{"gilt": {"no"}, "grund": {"Keine solche Anlage"}})
	e.want("gilt nicht", code, http.StatusSeeOther, body)
	if got := e.str(`SELECT applies || '|' || applies_reason || '|' || applies_by::text || '|' || (applies_at IS NOT NULL)::text FROM legal_sources WHERE id = $1::uuid`, e.src); got != "no|Keine solche Anlage|"+e.editor+"|true" {
		t.Errorf("Bewertung: %s", got)
	}
	// gilt nicht: keine Vorschläge, auch nicht über eine alte Seite
	_, _, body = e.call("GET", e.editor, "/rechtsquellen?id="+e.src, nil)
	if strings.Contains(body, "Vorgeschlagene Pflichten") || !strings.Contains(body, "Keine solche Anlage") {
		t.Error("„gilt nicht“ zeigt Vorschläge oder keine Begründung")
	}
	s := e.h.legalDutyShippedList[0]
	if code, _, _ = e.call("POST", e.editor, "/rechtsquellen/pflichtvorschlag/uebernehmen", url.Values{"vorschlag": {s.Key}, "fassung": {s.version()}}); code != http.StatusConflict {
		t.Errorf("Übernehmen trotz „gilt nicht“: HTTP %d", code)
	}
	code, _, body = e.call("POST", e.editor, path, url.Values{"gilt": {"open"}})
	e.want("zurück auf offen", code, http.StatusSeeOther, body)
	if e.n(`SELECT count(*) FROM legal_sources WHERE id = $1::uuid AND applies = 'open' AND applies_by IS NULL AND applies_at IS NULL`, e.src) != 1 {
		t.Error("„noch nicht bewertet“ behält Person oder Zeit")
	}
	// Seiten: Leser ohne Formulare, Liste mit Zahl der unbewerteten, ohne Recht gesperrt
	code, _, body = e.call("GET", e.reader, "/rechtsquellen?id="+e.src, nil)
	e.want("Leser", code, 200, body)
	if strings.Contains(body, `method="post" action="/rechtsquellen`) || !strings.Contains(body, "LR jährlich "+e.sfx) {
		t.Error("Leser: Formular sichtbar oder Vorschlag fehlt")
	}
	code, _, body = e.call("GET", e.reader, "/rechtsquellen?liste=1", nil)
	e.want("Liste", code, 200, body)
	if !strings.Contains(body, "noch nicht bewertet: ") || !strings.Contains(body, "LR-Vorschrift "+e.sfx) || !strings.Contains(body, "Rechtskataster") {
		t.Error("Liste unvollständig")
	}
	if code, _, _ = e.call("GET", e.nobody, "/rechtsquellen", nil); code != http.StatusForbidden {
		t.Errorf("ohne Sicht: HTTP %d", code)
	}
	// klassischer Rahmen: die einfache Liste bleibt
	e.exec(`UPDATE users SET ui_frame = 'classic' WHERE id = $1::uuid`, e.reader)
	_, _, body = e.call("GET", e.reader, "/rechtsquellen", nil)
	if strings.Contains(body, "lg-sum") || !strings.Contains(body, "LR-Vorschrift "+e.sfx) {
		t.Error("klassischer Rahmen zeigt das neue Kataster oder keine Liste")
	}
}

func TestLegalRegisterSuggestions(t *testing.T) {
	e := newLegalRegEnv(t)
	yearly, open := e.h.legalDutyShippedList[0], e.h.legalDutyShippedList[1]
	accept, reject := "/rechtsquellen/pflichtvorschlag/uebernehmen", "/rechtsquellen/pflichtvorschlag/verwerfen"
	f := func(s legalDutyShipped) url.Values {
		return url.Values{"vorschlag": {s.Key}, "fassung": {s.version()}}
	}
	if code, _, body := e.call("POST", e.reader, accept, f(yearly)); code != http.StatusForbidden {
		t.Errorf("Leser übernimmt: HTTP %d %.100s", code, body)
	}
	if code, _, body := e.call("POST", e.editor, accept, url.Values{"vorschlag": {yearly.Key}, "fassung": {"alt"}}); code != http.StatusConflict || !strings.Contains(body, "mit einem Update geändert") {
		t.Errorf("veraltete Fassung: HTTP %d", code)
	}
	if n := e.n(`SELECT count(*) FROM legal_duties WHERE source_id = $1::uuid`, e.src); n != 0 {
		t.Fatalf("Pflicht ohne Bestätigung: %d", n)
	}
	// Doppelklick: genau eine
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := e.serve(accept, e.h.LegalSuggestionAcceptWeb, e.req("POST", accept, e.editor, f(yearly)))
			codes[i] = w.Code
		}()
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == http.StatusSeeOther {
			ok++
		}
	}
	if n := e.n(`SELECT count(*) FROM legal_duties WHERE key = $1 AND confirmed_state = 'Stand A' AND interval_months = 12`, yearly.Key); n != 1 || ok != 1 {
		t.Errorf("Doppelklick: %d Pflichten, %d Erfolge %v", n, ok, codes)
	}
	code, _, body := e.call("POST", e.editor, reject, f(open))
	e.want("verwerfen", code, http.StatusSeeOther, body)
	if code, _, _ = e.call("POST", e.editor, accept, f(open)); code != http.StatusConflict {
		t.Errorf("Verworfenes übernommen: HTTP %d", code)
	}
	// Übernehmen legt keine Prüfpflicht an einer Anlage an
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = ANY($1::uuid[])`, []string{e.pA, e.pA2, e.pB}); n != 0 {
		t.Errorf("%d Prüfpflichten ohne Anwenden", n)
	}
	// löschen: nur der Bereichsadministrator, der Vorschlag kommt nicht wieder
	id := e.str(`SELECT id::text FROM legal_duties WHERE key = $1`, yearly.Key)
	if code, _, _ = e.call("POST", e.editor, "/rechtsquellen/pflicht/"+id+"/delete", url.Values{}); code != http.StatusForbidden {
		t.Errorf("löschen ohne legal.admin: HTTP %d", code)
	}
	code, _, body = e.call("POST", e.boss, "/rechtsquellen/pflicht/"+id+"/delete", url.Values{})
	e.want("löschen", code, http.StatusSeeOther, body)
	if _, _, body = e.call("GET", e.editor, "/rechtsquellen?id="+e.src, nil); strings.Contains(body, "Vorgeschlagene Pflichten") {
		t.Error("entschiedener Vorschlag erscheint wieder")
	}
}

func (e *legalRegEnv) duty(kind string) string {
	e.t.Helper()
	return e.str(`INSERT INTO legal_duties (source_id, title, paragraph, binding, kind, interval_months, confirmed_state)
		VALUES ($1::uuid, 'LR-Pflicht ' || $2::text, '§ 1 Abs. 2', 'required', $3, 12, 'Stand A') RETURNING id::text`, e.src, e.sfx, kind)
}

func TestLegalRegisterApply(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	path := "/rechtsquellen/pflicht/" + duty + "/anwenden"
	base := func(step string, plants ...string) url.Values {
		return url.Values{"schritt": {step}, "anlage": plants, "interval_months": {"12"}, "remind_days": {"30"}, "last_done": {"2026-06-15"}, "stand": {e.stamp(duty)}}
	}
	count := func(plant string) int {
		return e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, plant)
	}
	for _, uid := range []string{e.reader, e.nobody} {
		if code, _, _ := e.call("GET", uid, path, nil); code != http.StatusForbidden {
			t.Errorf("Anwenden ohne Recht oder Sicht: HTTP %d", code)
		}
	}
	// Auswahl nur mit Anlagen, an denen die Person Prüfpflichten pflegen darf
	code, _, body := e.call("GET", e.local, path, nil)
	e.want("Auswahl", code, 200, body)
	if !strings.Contains(body, e.pA) || strings.Contains(body, e.pB) {
		t.Error("Auswahl zeigt fremde oder nicht die eigene Anlage")
	}
	// vorhandene Prüfpflicht mit demselben Titel an pA2
	old := e.str(`INSERT INTO infra_obligations (infrastructure_id, kind, title, basis, interval_months, next_due) VALUES ($1::uuid, 'inspection', 'LR-Pflicht ' || $2::text, 'alte Grundlage', 6, '2027-03-01') RETURNING id::text`, e.pA2, e.sfx)
	code, _, body = e.call("POST", e.local, path, base("vorschau", e.pA, e.pA2, e.pB))
	e.want("Vorschau", code, 200, body)
	if !strings.Contains(body, "15.06.2027") || !strings.Contains(body, "gleicher Titel schon vorhanden") || !strings.Contains(body, "o:"+old) || strings.Contains(body, "wahl_"+e.pB) {
		t.Errorf("Vorschau unvollständig: %.300s", body)
	}
	if count(e.pA) != 0 || count(e.pA2) != 1 {
		t.Fatal("die Vorschau legt schon an")
	}
	// anlegen, viermal gleichzeitig; fremde Anlage abgelehnt; gleicher Titel ohne ausdrückliche Wahl nicht angelegt
	f := base("anlegen", e.pA, e.pA2, e.pB)
	for _, p := range []string{e.pA, e.pA2, e.pB} {
		f.Set("wahl_"+p, "neu")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := e.serve("/rechtsquellen/pflicht/{id}/anwenden", e.h.LegalApplyWeb, e.req("POST", path, e.local, f)); w.Code != http.StatusSeeOther {
				t.Errorf("anlegen: HTTP %d %.200s", w.Code, w.Body.String())
			}
		}()
	}
	wg.Wait()
	if count(e.pA) != 1 || count(e.pA2) != 1 || count(e.pB) != 0 {
		t.Errorf("angelegt: %d %d %d statt 1 1 0", count(e.pA), count(e.pA2), count(e.pB))
	}
	if got := e.str(`SELECT kind || '|' || basis || '|' || next_due::text || '|' || interval_months || '|' || legal_duty_id::text FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.pA); got != "inspection|§ 1 Abs. 2|2027-06-15|12|"+duty {
		t.Errorf("Prüfpflicht: %s", got)
	}
	// zuordnen ändert nur die Verknüpfung
	f = base("anlegen", e.pA2)
	f.Set("wahl_"+e.pA2, legalLinkChoice(old, "LR-Pflicht "+e.sfx))
	code, loc, body := e.call("POST", e.local, path, f)
	e.want("zuordnen", code, http.StatusSeeOther, body)
	if !strings.Contains(loc, "z=1") {
		t.Errorf("Ergebnis: %s", loc)
	}
	if got := e.str(`SELECT basis || '|' || next_due::text || '|' || interval_months || '|' || legal_duty_id::text FROM infra_obligations WHERE id = $1::uuid`, old); got != "alte Grundlage|2027-03-01|6|"+duty {
		t.Errorf("Zuordnen verändert die Prüfpflicht: %s", got)
	}
	// überall-Pflegende legt an der zweiten Abteilung an; die Person aus A sieht sie nur als „weitere“
	f = base("anlegen", e.pB)
	f.Set("wahl_"+e.pB, "neu")
	code, _, body = e.call("POST", e.editor, path, f)
	e.want("zweite Abteilung", code, http.StatusSeeOther, body)
	_, _, body = e.call("GET", e.local, "/rechtsquellen?id="+e.src, nil)
	if !strings.Contains(body, "LR-Presse") || strings.Contains(body, "LR-Halle") || !strings.Contains(body, "Weitere in anderen Abteilungen.") {
		t.Error("Sicht der Abteilung A stimmt nicht")
	}
	// Druck und CSV mit derselben Sicht
	code, _, body = e.call("GET", e.local, "/rechtsquellen/druck", nil)
	e.want("Druck", code, 200, body)
	if !strings.Contains(body, "LR-Presse") || strings.Contains(body, "LR-Halle") || !strings.Contains(body, "https://example.org/lr") || !strings.Contains(body, "Stand A") {
		t.Error("Druck: Sicht oder Quelle stimmt nicht")
	}
	code, _, body = e.call("GET", e.local, "/rechtsquellen?export=csv", nil)
	e.want("CSV", code, 200, body)
	if !strings.Contains(body, "LR-Pflicht "+e.sfx) || strings.Contains(body, "LR-Halle") {
		t.Error("CSV: Sicht oder Pflicht stimmt nicht")
	}
	// Pflicht löschen lässt die Prüfpflichten stehen
	code, _, body = e.call("POST", e.boss, "/rechtsquellen/pflicht/"+duty+"/delete", url.Values{})
	e.want("löschen", code, http.StatusSeeOther, body)
	if count(e.pA) != 1 || e.n(`SELECT count(*) FROM infra_obligations WHERE legal_duty_id IS NOT NULL AND infrastructure_id = $1::uuid`, e.pA) != 0 {
		t.Error("Löschen der Pflicht hat die Prüfpflicht entfernt oder die Verknüpfung behalten")
	}
}

func TestLegalRegisterChangedAndConfirm(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.str(`INSERT INTO infra_obligations (infrastructure_id, kind, title, interval_months, next_due, legal_duty_id) VALUES ($1::uuid, 'inspection', 'LR an Anlage', 12, '2027-03-01', $2::uuid) RETURNING id::text`, e.pA, duty)
	const hint = "Vorschrift geändert – bitte prüfen"
	page := func() string {
		_, _, body := e.call("GET", e.editor, "/rechtsquellen?id="+e.src, nil)
		return body
	}
	changed := func() bool {
		list := e.h.scanObligations(e.ctx, `o.id = $1::uuid`, ob)
		return len(list) == 1 && list[0].DutyChanged
	}
	if strings.Contains(page(), hint) || changed() {
		t.Fatal("Hinweis ohne Änderung")
	}
	prop := e.str(`INSERT INTO legal_proposals (source_id, kind, origin, title, old_state, new_state) VALUES ($1::uuid, 'change', 'check', 'LR-Vorschrift ' || $2::text, 'Stand A', 'Stand B') RETURNING id::text`, e.src, e.sfx)
	if !strings.Contains(page(), hint) || !changed() {
		t.Error("offener Vorschlag: Hinweis fehlt")
	}
	confirm := "/rechtsquellen/pflicht/" + duty + "/bestaetigen"
	if code, _, _ := e.call("POST", e.editor, confirm, url.Values{"stand": {"Stand A"}}); code != http.StatusConflict {
		t.Errorf("bestätigen vor der Entscheidung: HTTP %d", code)
	}
	e.exec(`UPDATE legal_proposals SET status = 'accepted' WHERE id = $1::uuid`, prop)
	e.exec(`UPDATE legal_sources SET edition = 'Stand B' WHERE id = $1::uuid`, e.src)
	if !strings.Contains(page(), confirm) || !changed() {
		t.Error("neuer Stand: Hinweis oder Knopf fehlt")
	}
	if code, _, _ := e.call("POST", e.editor, confirm, url.Values{"stand": {"Stand A"}}); code != http.StatusConflict {
		t.Errorf("bestätigen mit altem Stand: HTTP %d", code)
	}
	code, _, body := e.call("POST", e.editor, confirm, url.Values{"stand": {"Stand B"}})
	e.want("bestätigen", code, http.StatusSeeOther, body)
	if strings.Contains(page(), hint) || changed() {
		t.Error("Hinweis bleibt nach dem Bestätigen")
	}
	if got := e.str(`SELECT next_due::text || interval_months FROM infra_obligations WHERE id = $1::uuid`, ob); got != "2027-03-0112" {
		t.Errorf("Frist verändert: %s", got)
	}
	// Widget: nur mit Recht
	e.exec(`UPDATE legal_sources SET edition = 'Stand C' WHERE id = $1::uuid`, e.src)
	e.exec(`UPDATE infra_obligations SET next_due = '2020-01-01' WHERE id = $1::uuid`, ob)
	for uid, want := range map[string]bool{e.reader: true, e.nobody: false} {
		got, err := loadListLegal(e.h, e.req("GET", "/", uid, nil).Context(), uid, WidgetInstance{}, nil)
		e.must(err)
		found, due := false, false
		for _, it := range got.([]listItem) {
			found = found || strings.Contains(it.URL, e.src)
			due = due || strings.Contains(it.URL, e.pA)
		}
		if due != want {
			t.Errorf("Widget, fällige Pflicht für %s: %v statt %v", uid, due, want)
		}
		if found != want {
			t.Errorf("Widget für %s: %v statt %v", uid, found, want)
		}
	}
}

func TestLegalRegisterSaveDutyAndPlantLink(t *testing.T) {
	e := newLegalRegEnv(t)
	f := url.Values{"source_id": {e.src}, "title": {"LR-Hand " + e.sfx}, "paragraph": {"§ 9"}, "binding": {legalGuide}, "kind": {"inspection"}, "interval_months": {""}}
	if code, _, _ := e.call("POST", e.local, "/rechtsquellen/pflicht", f); code != http.StatusForbidden {
		t.Errorf("anlegen nur mit Sicht: HTTP %d", code)
	}
	bad := url.Values{}
	for k, v := range f {
		bad[k] = v
	}
	bad.Set("paragraph", "")
	if code, _, body := e.call("POST", e.editor, "/rechtsquellen/pflicht", bad); code != http.StatusBadRequest || !strings.Contains(body, "LR-Hand "+e.sfx) {
		t.Errorf("ohne Paragraf: HTTP %d, Eingaben behalten %v", code, strings.Contains(body, "LR-Hand "+e.sfx))
	}
	code, _, body := e.call("POST", e.editor, "/rechtsquellen/pflicht", f)
	e.want("anlegen", code, http.StatusSeeOther, body)
	duty := e.str(`SELECT id::text FROM legal_duties WHERE title = $1 AND interval_months IS NULL`, "LR-Hand "+e.sfx)
	for _, p := range []string{"/rechtsquellen?pflicht=neu", "/rechtsquellen?pflicht=" + duty + "&id=" + e.src, "/rechtsquellen?neu=1", "/rechtsquellen?edit=" + e.src} {
		if code, _, body := e.call("GET", e.editor, p, nil); code != 200 || !strings.Contains(body, "<form") {
			t.Errorf("%s: HTTP %d %.200s", p, code, body)
		}
	}
	// an der Anlage verknüpfen; ohne Feld bleibt die Verknüpfung, leer löst sie
	save := func(uid, oid string, extra ...string) (int, string) {
		g := url.Values{"kind": {"inspection"}, "title": {"LR direkt"}, "interval_months": {"12"}, "remind_days": {"30"}}
		for i := 0; i+1 < len(extra); i += 2 {
			g.Set(extra[i], extra[i+1])
		}
		pattern, path, fn := "/infrastructure/{id}/obligations", "/infrastructure/"+e.pA+"/obligations", e.h.InfraObligationSaveWeb
		if oid != "" {
			pattern, path = pattern+"/{oid}", path+"/"+oid
		}
		w := e.serve(pattern, fn, e.req("POST", path, uid, g))
		return w.Code, w.Header().Get("Location")
	}
	link := func() string {
		return e.str(`SELECT COALESCE(legal_duty_id::text, '-') || '|' || basis FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = 'LR direkt'`, e.pA)
	}
	if code, loc := save(e.editor, "", "legal_duty_id", duty); code != http.StatusSeeOther {
		t.Fatalf("anlegen mit Pflicht: HTTP %d %s", code, loc)
	}
	if got := link(); got != duty+"|§ 9" {
		t.Errorf("Verknüpfung: %s", got)
	}
	oid := e.str(`SELECT id::text FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = 'LR direkt'`, e.pA)
	save(e.editor, oid, "basis", "§ 9")
	if got := link(); got != duty+"|§ 9" {
		t.Errorf("ohne Feld: %s", got)
	}
	save(e.nobody, oid, "basis", "§ 9", "legal_duty_id", "") // ohne Sicht auf das Kataster
	if got := link(); got != duty+"|§ 9" {
		t.Errorf("ohne Sicht gelöst: %s", got)
	}
	save(e.editor, oid, "basis", "§ 9", "legal_duty_id", "")
	if got := link(); got != "-|§ 9" {
		t.Errorf("gelöst: %s", got)
	}
}
