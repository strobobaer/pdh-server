//go:build integration

// Liste „KI-Vorschläge“ (mcp_proposals.go) gegen die Labor-Datenbank: wer sieht was, auch mit
// Recht nur in einer Abteilung, offen/erledigt/abgelaufen, Zähler, Obergrenze, Datenbankfehler.
// Aufruf: PDH_TEST_DSN=postgres://… go test -tags integration -run KIListe ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

type kilisteEnv struct {
	*kizuEnv
	owner, other, plain      string // mcp.use ohne weitere Rechte (zwei) und ganz ohne
	editA, editB, sets       string // sync.edit in A, in B; fieldsets.manage
	own, foreign, mapA       string // offene Vorschläge
	ownS, foreignS, mapAS    string // ihre Zusammenfassungen
	expired, applied, gone   string
	expiredS, appliedS, gonS string
}

func (e *kilisteEnv) proposal(kind, uid, summary, profile, age string) string {
	e.t.Helper()
	return e.id(`INSERT INTO mcp_proposals (kind, user_id, payload, summary, created_at, link_ref)
		VALUES ($1, $2::uuid, jsonb_build_object('module','infrastructure','name','X','profile_id',$4::text), $3, now() - $5::interval,
		        CASE WHEN $4::text = '' THEN '' ELSE 'sync_profile:' || $4::text END) RETURNING id::text`,
		kind, uid, summary, profile, age)
}

func newKIListeEnv(t *testing.T) *kilisteEnv {
	e := &kilisteEnv{kizuEnv: newKizuEnv(t)}
	e.owner = e.editor("kil-owner", "", permMCPUse)
	e.other = e.editor("kil-other", "", permMCPUse)
	e.plain = e.user("kil-plain", "viewer", false)
	e.editA = e.editor("kil-edit-a", e.deptA, permSyncEdit)
	e.editB = e.editor("kil-edit-b", e.deptB, permSyncEdit)
	e.sets = e.editor("kil-sets", "", "fieldsets.manage")
	e.warm()
	all := []string{e.owner, e.other, e.plain, e.editA, e.editB, e.sets, e.admin}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_proposals WHERE user_id = ANY($1::uuid[])`, all)
	})
	e.ownS, e.foreignS, e.mapAS = "Eigen "+e.sfx, "Fremd "+e.sfx, "Liste A "+e.sfx
	e.expiredS, e.appliedS, e.gonS = "Abgelaufen "+e.sfx, "Uebernommen "+e.sfx, "Profil weg "+e.sfx
	e.own = e.proposal(mcpProposalFieldset, e.owner, e.ownS, "", "2 hours")
	e.foreign = e.proposal(mcpProposalFieldset, e.admin, e.foreignS, "", "1 hour")
	e.mapA = e.proposal(mcpProposalSyncMap, e.admin, e.mapAS, e.profile, "3 hours")
	e.expired = e.proposal(mcpProposalFieldset, e.owner, e.expiredS, "", "9 days")
	e.exec(`UPDATE mcp_proposals SET expires_at = now() - interval '2 days' WHERE id = $1::uuid`, e.expired)
	e.applied = e.proposal(mcpProposalFieldset, e.owner, e.appliedS, "", "1 day")
	e.exec(`UPDATE mcp_proposals SET applied_at = now(), applied_by = $2::uuid WHERE id = $1::uuid`, e.applied, e.sets)
	e.gone = e.proposal(mcpProposalSyncMap, e.owner, e.gonS, "11111111-1111-4111-8111-111111111111", "4 hours")
	return e
}

func (e *kilisteEnv) list(uid, query string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.MCPProposalsPage(rec, e.req(uid, "GET", "/ki-vorschlaege"+query, nil, ""))
	return rec
}

func TestKIListeVisibility(t *testing.T) {
	e := newKIListeEnv(t)
	all := []string{e.ownS, e.foreignS, e.mapAS, e.expiredS, e.appliedS, e.gonS}
	for _, c := range []struct {
		name, uid, query string
		want             []string
	}{
		{"Ersteller offen", e.owner, "", []string{e.ownS, e.gonS}},
		{"Ersteller erledigt", e.owner, "?tab=erledigt", []string{e.appliedS, e.expiredS}},
		{"anderer mit KI-Zugang", e.other, "", nil},
		{"anderer mit KI-Zugang, erledigt", e.other, "?tab=erledigt", nil},
		{"Abgleich in A", e.editA, "", []string{e.mapAS}},
		{"Abgleich in B", e.editB, "", nil},
		{"Feldsätze verwalten", e.sets, "", []string{e.foreignS, e.ownS}},
		{"Feldsätze verwalten, erledigt", e.sets, "?tab=erledigt", []string{e.appliedS, e.expiredS}},
		{"Administrator", e.admin, "", []string{e.foreignS, e.ownS, e.mapAS}},
	} {
		rec := e.list(c.uid, c.query)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d %.200s", c.name, rec.Code, rec.Body.String())
			continue
		}
		body, pos := rec.Body.String(), -1
		for _, s := range c.want { // vorhanden und neueste zuerst
			i := strings.Index(body, s)
			if i < 0 || i < pos {
				t.Errorf("%s: %q fehlt oder falsche Reihenfolge", c.name, s)
			}
			pos = i
		}
		for _, s := range all {
			if !strings.Contains(strings.Join(c.want, "|"), s) && strings.Contains(body, s) {
				t.Errorf("%s: sieht %q", c.name, s)
			}
		}
		if len(c.want) == 0 && !strings.Contains(body, "Keine ") {
			t.Errorf("%s: leerer Zustand fehlt", c.name)
		}
	}
	if rec := e.list(e.plain, ""); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), e.sfx) {
		t.Errorf("ohne Recht: %d", rec.Code)
	}
	// Liste und Seite entscheiden gleich
	for _, uid := range []string{e.owner, e.other, e.editA, e.editB, e.sets, e.admin} {
		body := e.list(uid, "").Body.String() + e.list(uid, "?tab=erledigt").Body.String()
		for _, pid := range []string{e.own, e.foreign, e.mapA, e.expired, e.applied, e.gone} {
			if listed, open := strings.Contains(body, "/ki-vorschlag/"+pid), e.page(uid, pid).Code == http.StatusOK; listed != open {
				t.Errorf("Person %s, Vorschlag %s: gelistet %v, Seite %v", uid, pid, listed, open)
			}
		}
	}
	// von wem übernommen („T U“ heißen alle Personen des Tests)
	if body := e.list(e.owner, "?tab=erledigt").Body.String(); !strings.Contains(body, "übernommen: T U") {
		t.Error("erledigt ohne „übernommen von“")
	}
}

// Menü und Seite fragen dasselbe: „alle Zugangsschlüssel“ auch nur in einer Abteilung öffnet
// die Liste – zeigt aber weiter nur, was die Person je Vorschlag sehen darf.
func TestKIListeAdminInDepartment(t *testing.T) {
	e := newKIListeEnv(t)
	uid := e.editor("kil-adm-a", e.deptA, permMCPAdmin)
	rec := e.list(uid, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("Liste: %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `href="/ki-vorschlaege"`) || !strings.Contains(body, "Keine offenen Vorschläge") || strings.Contains(body, e.foreignS) || strings.Contains(body, e.mapAS) {
		t.Error("Menüeintrag fehlt oder fremde Vorschläge sichtbar")
	}
}

// „Öffnen“ eines verworfenen Vorschlags führt zur Liste mit Meldung; ein fremder, nicht
// sichtbarer sieht genauso aus. Wer die Liste nicht öffnen darf, bekommt den Text wie bisher.
func TestKIListeOpenGone(t *testing.T) {
	e := newKIListeEnv(t)
	const never = "11111111-1111-4111-8111-111111111111"
	var answers []string
	for _, pid := range []string{never, e.foreign, e.mapA} {
		rec := e.page(e.owner, pid)
		answers = append(answers, rec.Header().Get("Location")+"|"+rec.Body.String())
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/ki-vorschlaege?msg=gone" {
			t.Errorf("%s: %d %q", pid, rec.Code, rec.Header().Get("Location"))
		}
	}
	if answers[0] != answers[1] || answers[0] != answers[2] {
		t.Errorf("nicht vorhanden und nicht sichtbar unterscheiden sich: %q", answers)
	}
	if !strings.Contains(e.list(e.owner, "?msg=gone").Body.String(), "Diesen Vorschlag gibt es nicht mehr.") {
		t.Error("Liste ohne Meldung")
	}
	if rec := e.page(e.plain, never); rec.Code != http.StatusNotFound {
		t.Errorf("ohne Recht auf die Liste, nicht vorhanden: %d", rec.Code)
	}
	if rec := e.page(e.plain, e.foreign); rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht auf die Liste, nicht sichtbar: %d", rec.Code)
	}
}

var kiOpenRe = regexp.MustCompile(`<b data-ki-open>(\d+)</b>`)

func TestKIListeCounter(t *testing.T) {
	e := newKIListeEnv(t)
	count := func(uid string) string {
		rec := httptest.NewRecorder()
		e.h.MCPAccessPage(rec, e.req(uid, "GET", "/mcp-zugang", nil, ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("/mcp-zugang: %d", rec.Code)
		}
		m := kiOpenRe.FindStringSubmatch(rec.Body.String())
		if m == nil {
			return ""
		}
		return m[1]
	}
	if got := count(e.owner); got != "2" {
		t.Errorf("Ersteller: %q offene, erwartet 2", got)
	}
	if got := count(e.other); got != "0" {
		t.Errorf("fremde Vorschläge mitgezählt: %q", got)
	}
	// Obergrenze: 200 Zeilen, die Zahl bleibt richtig
	e.exec(`INSERT INTO mcp_proposals (kind, user_id, payload, summary) SELECT 'fieldset', $1::uuid, '{}'::jsonb, 'Viele ' || n FROM generate_series(1, 205) n`, e.other)
	if got := count(e.other); got != "205" {
		t.Errorf("Zähler: %q", got)
	}
	body := e.list(e.other, "").Body.String()
	if n := strings.Count(body, `href="/ki-vorschlag/`); n != 200 || !strings.Contains(body, "<b>205</b>") || !strings.Contains(body, "neuesten 200") {
		t.Errorf("Obergrenze: %d Zeilen", n)
	}
}

// Ein Datenbankfehler ist ein Hinweis, nie eine leere Liste oder die Zahl 0.
func TestKIListeReadError(t *testing.T) {
	e := newKIListeEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	broken := func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(ctx, "user", r.Context().Value("user"))) //nolint:staticcheck // Schlüssel wie getUser
	}
	rec := httptest.NewRecorder()
	e.h.MCPProposalsPage(rec, broken(e.req(e.owner, "GET", "/ki-vorschlaege", nil, "")))
	if body := rec.Body.String(); !strings.Contains(body, "gerade nicht lesbar") || strings.Contains(body, "Keine offenen Vorschläge") {
		t.Errorf("Liste: %d, Fehler nicht gemeldet", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.h.MCPAccessPage(rec, broken(e.req(e.owner, "GET", "/mcp-zugang", nil, "")))
	if body := rec.Body.String(); !strings.Contains(body, `href="/ki-vorschlaege"`) || kiOpenRe.MatchString(body) {
		t.Errorf("KI-Zugang: %d, Zahl trotz Fehler", rec.Code)
	}
}

// Nach Übernehmen und Verwerfen und auf der Vorschlagsseite geht es zurück zur Liste.
func TestKIListeWayBack(t *testing.T) {
	e := newKIListeEnv(t)
	const back = `href="/ki-vorschlaege"`
	if !strings.Contains(e.page(e.owner, e.own).Body.String(), back) || !strings.Contains(e.page(e.editA, e.mapA).Body.String(), back) {
		t.Error("Vorschlagsseite ohne Weg zur Liste")
	}
	discard := func(uid, pid string) string {
		rec := httptest.NewRecorder()
		e.h.MCPProposalDiscardWeb(rec, e.req(uid, "POST", "/ki-vorschlag/"+pid+"/verwerfen", url.Values{}, pid))
		if rec.Code != http.StatusSeeOther {
			t.Errorf("Verwerfen: %d", rec.Code)
		}
		return rec.Header().Get("Location")
	}
	for uid, pid := range map[string]string{e.owner: e.own, e.editA: e.mapA} {
		if loc := discard(uid, pid); loc != "/ki-vorschlaege?msg=discarded" {
			t.Errorf("nach dem Verwerfen: %q", loc)
		}
	}
	if !strings.Contains(e.list(e.owner, "?msg=discarded").Body.String(), "Vorschlag verworfen") {
		t.Error("Liste ohne Meldung")
	}
	// Ersteller, dem die Rechte inzwischen fehlen: kein Verweis und keine Weiterleitung auf eine gesperrte Seite
	lost := e.proposal(mcpProposalFieldset, e.plain, "Ohne Recht "+e.sfx, "", "1 hour")
	if rec := e.page(e.plain, lost); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), back) {
		t.Errorf("ohne Recht: %d, Verweis auf die Liste", rec.Code)
	}
	if loc := discard(e.plain, lost); loc != "/" {
		t.Errorf("ohne Recht nach dem Verwerfen: %q", loc)
	}
	// Feldsatz anlegen: Seite der Feldsätze mit Verweis zurück
	pid := e.id(`INSERT INTO mcp_proposals (kind, user_id, payload, summary) VALUES ('fieldset', $1::uuid,
		jsonb_build_object('module','infrastructure','name','KIListe ' || $2::text,'fields',jsonb_build_array(jsonb_build_object('name','A','type','text'))), 'x') RETURNING id::text`, e.owner, e.sfx)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM field_sets WHERE name = $1`, "KIListe "+e.sfx)
	})
	rec := httptest.NewRecorder()
	e.h.MCPProposalApplyWeb(rec, e.req(e.sets, "POST", "/ki-vorschlag/"+pid, url.Values{"name": {"KIListe " + e.sfx}}, pid))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/core/fieldsets?") {
		t.Fatalf("Anlegen: %d %q %.300s", rec.Code, loc, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	e.h.FieldSetsAdminPage(rec, e.req(e.sets, "GET", loc, nil, ""))
	if !strings.Contains(rec.Body.String(), `<a class="btn btn-small" href="/ki-vorschlaege"`) {
		t.Error("Feldsätze nach dem Anlegen ohne Verweis auf die Vorschläge")
	}
	// Zuordnungsliste übernehmen: Seite des Profils mit Verweis zurück
	e.entry("asset", "77", "")
	mid := e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": "77", "target": e.path(e.halleN, e.presse1N)})
	rec = e.apply(e.admin, mid, kizuForm(e.page(e.admin, mid).Body.String()))
	loc = rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/sync/"+e.profile+"?") {
		t.Fatalf("Übernehmen: %d %q", rec.Code, loc)
	}
	rec = httptest.NewRecorder()
	e.h.SyncProfilePage(rec, e.req(e.admin, "GET", loc, nil, e.profile))
	if !strings.Contains(rec.Body.String(), `<a class="btn btn-small" href="/ki-vorschlaege"`) {
		t.Errorf("Profil nach dem Übernehmen ohne Verweis auf die Vorschläge (%d)", rec.Code)
	}
}
