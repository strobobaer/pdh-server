//go:build integration

// Prüfpflichten: Rechte je Anlage mit Abteilung, Freigabe, neue Fassung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run Obligation
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// obEnv: Umgebung für die Schreibwege der Einträge einer Anlage.
type obEnv struct {
	*atEnv
	router http.Handler
}

func newObEnv(t *testing.T) *obEnv {
	t.Helper()
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	r := chi.NewRouter()
	r.Post("/infrastructure/{id}/obligations", h.InfraObligationSaveWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}", h.InfraObligationSaveWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/done", h.InfraObligationDoneWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/delete", h.InfraObligationDeleteWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/status", h.InfraObligationStatusWeb)
	r.Post("/infrastructure/{id}/obligations/{oid}/new-version", h.InfraObligationNewVersionWeb)
	return &obEnv{atEnv: e, router: r}
}

// post: Formular absenden; liefert die Weiterleitung (err= bzw. msg=).
func (e *obEnv) post(uid, path string, form url.Values) (errMsg, msg string) {
	e.t.Helper()
	req := withUser(httptest.NewRequest("POST", path, strings.NewReader(form.Encode())), &users.User{ID: uid, Role: users.Role("viewer")})
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		e.t.Fatalf("%s: Status %d, erwartet 303", path, rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	return loc.Query().Get("err"), loc.Query().Get("msg")
}

// obligation legt einen Eintrag direkt an und räumt ihn vor den Benutzern wieder weg.
func (e *obEnv) obligation(infra, kind, title, status string) string {
	e.t.Helper()
	id := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status) VALUES ($1::uuid, $2, $3, $4) RETURNING id::text`, infra, kind, title+e.sfx, status)
	return id
}

// cleanupObligations: zuletzt registriert, läuft daher vor dem Löschen der Benutzer und Anlagen.
func (e *obEnv) cleanupObligations(infras ...string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		for _, i := range infras {
			_, _ = e.pool.Exec(bg, `DELETE FROM infra_obligations WHERE infrastructure_id = $1::uuid`, i)
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1`, i)
		}
	})
}

func (e *obEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func obForm(kind, title string, kv ...string) url.Values {
	v := url.Values{"kind": {kind}, "title": {title}, "interval_months": {"12"}, "remind_days": {"30"}}
	if kind == "specification" {
		v.Set("doc_type", "pflichtenheft")
	}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func TestObligationWritesUseRecordPerm(t *testing.T) {
	e := newObEnv(t)
	deptA, deptB := e.dept("OW-A"), e.dept("OW-B")
	infraA := e.infra("OW-Anlage-A", deptA, "")
	infraB := e.infra("OW-Anlage-B", deptB, "")
	uB := e.user("owb", "viewer", false)
	uA := e.user("owa", "viewer", false)
	uAll := e.user("owx", "viewer", false)
	uAdmA := e.user("owd", "viewer", false)
	e.grant(uB, "infrastructure.obligations", deptB, true)
	e.grant(uA, "infrastructure.obligations", deptA, true)
	e.grant(uAll, "infrastructure.obligations", "", true)
	e.grant(uAdmA, "infrastructure.admin", deptA, true)
	e.warm()
	e.cleanupObligations(infraA, infraB)

	oidA := e.obligation(infraA, "inspection", "OW-Alt", "")
	oidB := e.obligation(infraB, "inspection", "OW-B", "")
	base := "/infrastructure/" + infraA + "/obligations"
	titleOf := func(id string) string {
		return e.id(`SELECT title FROM infra_obligations WHERE id = $1::uuid`, id)
	}
	rowsA := func() int {
		return e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, infraA)
	}

	// Person nur in Abteilung B: an A nichts
	if em, _ := e.post(uB, base, obForm("inspection", "OW-Neu"+e.sfx)); em == "" {
		t.Errorf("anlegen in fremder Abteilung erlaubt")
	}
	if em, _ := e.post(uB, base+"/"+oidA, obForm("inspection", "OW-Geaendert")); em == "" {
		t.Errorf("ändern in fremder Abteilung erlaubt")
	}
	if em, _ := e.post(uB, base+"/"+oidA+"/done", url.Values{"done_on": {"2020-01-01"}}); em == "" {
		t.Errorf("erledigen in fremder Abteilung erlaubt")
	}
	if rowsA() != 1 || titleOf(oidA) != "OW-Alt"+e.sfx {
		t.Errorf("Zeilen nach Ablehnung verändert: %d Zeilen, Titel %q", rowsA(), titleOf(oidA))
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, oidA); n != 0 {
		t.Errorf("Nachweis trotz Ablehnung: %d", n)
	}

	// Eintrag einer anderen Anlage über die Adresse dieser Anlage: nicht gefunden, nichts geändert
	if em, _ := e.post(uA, base+"/"+oidB, obForm("inspection", "OW-Fremd")); em != errObligationNotFound.Error() {
		t.Errorf("fremder Eintrag: erwartet %q, bekam %q", errObligationNotFound.Error(), em)
	}
	if titleOf(oidB) != "OW-B"+e.sfx {
		t.Errorf("Eintrag einer anderen Anlage geändert: %q", titleOf(oidB))
	}

	// dieselbe Art Person in A: erlaubt
	if em, _ := e.post(uA, base, obForm("inspection", "OW-Neu"+e.sfx)); em != "" {
		t.Errorf("anlegen in eigener Abteilung abgelehnt: %s", em)
	}
	if em, _ := e.post(uA, base+"/"+oidA, obForm("inspection", "OW-Geaendert"+e.sfx)); em != "" {
		t.Errorf("ändern in eigener Abteilung abgelehnt: %s", em)
	}
	if em, _ := e.post(uA, base+"/"+oidA+"/done", url.Values{"done_on": {"2020-01-01"}}); em != "" {
		t.Errorf("erledigen in eigener Abteilung abgelehnt: %s", em)
	}
	if titleOf(oidA) != "OW-Geaendert"+e.sfx || rowsA() != 2 {
		t.Errorf("Schreiben in eigener Abteilung: Titel %q, %d Zeilen", titleOf(oidA), rowsA())
	}

	// Löschen: obligations (auch überall) genügt nicht, nur infrastructure.admin an der Anlage
	for _, u := range []string{uA, uAll, uB} {
		if em, _ := e.post(u, base+"/"+oidA+"/delete", url.Values{}); em == "" {
			t.Errorf("Löschen ohne Bereichsadministrator erlaubt")
		}
	}
	if e.count(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid`, oidA) != 1 {
		t.Fatalf("Eintrag trotz Ablehnung gelöscht")
	}
	if em, _ := e.post(uAdmA, "/infrastructure/"+infraB+"/obligations/"+oidB+"/delete", url.Values{}); em == "" {
		t.Errorf("Bereichsadministrator aus A löscht in B")
	}
	if em, _ := e.post(uAdmA, base+"/"+oidA+"/delete", url.Values{}); em != "" {
		t.Errorf("Löschen mit infrastructure.admin in A abgelehnt: %s", em)
	}
	if e.count(`SELECT count(*) FROM infra_obligations WHERE id = $1::uuid`, oidA) != 0 {
		t.Errorf("Eintrag nach erlaubtem Löschen noch da")
	}
}

func TestObligationKindSwitchNeedsCyber(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("KS-Anlage", "", "")
	uObl := e.user("ksa", "viewer", false)
	uCyber := e.user("ksc", "viewer", false)
	e.grant(uObl, "infrastructure.obligations", "", true)
	e.grant(uCyber, "infrastructure.cyber", "", true)
	e.warm()
	e.cleanupObligations(infra)

	insp := e.obligation(infra, "inspection", "KS-P", "")
	cyb := e.obligation(infra, "cybersecurity", "KS-C", "")
	create := "/infrastructure/" + infra + "/obligations"
	base := create + "/"
	kindOf := func(id string) string { return e.id(`SELECT kind FROM infra_obligations WHERE id = $1::uuid`, id) }

	if em, _ := e.post(uObl, base+insp, obForm("cybersecurity", "KS-P"+e.sfx)); em == "" {
		t.Errorf("Prüfpflicht → Cybersecurity ohne Recht erlaubt")
	}
	if em, _ := e.post(uObl, base+cyb, obForm("inspection", "KS-C"+e.sfx)); em != errObligationNotFound.Error() {
		t.Errorf("Cybersecurity → Prüfpflicht ohne Recht: erwartet %q, bekam %q", errObligationNotFound.Error(), em)
	}
	if em, _ := e.post(uObl, create, obForm("cybersecurity", "KS-Neu"+e.sfx)); em == "" {
		t.Errorf("Cybersecurity anlegen ohne Recht erlaubt")
	}
	if em, _ := e.post(uObl, base+cyb+"/done", url.Values{"done_on": {"2020-01-01"}}); em != errObligationNotFound.Error() {
		t.Errorf("Cybersecurity erledigen ohne Recht: erwartet %q, bekam %q", errObligationNotFound.Error(), em)
	}
	if em, _ := e.post(uObl, base+cyb+"/delete", url.Values{}); em == "" {
		t.Errorf("Cybersecurity löschen ohne Recht erlaubt")
	}
	if kindOf(insp) != "inspection" || kindOf(cyb) != "cybersecurity" {
		t.Errorf("Art nach Ablehnung verändert: %s, %s", kindOf(insp), kindOf(cyb))
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, infra); n != 2 {
		t.Errorf("Zeilenzahl nach Ablehnungen %d, erwartet 2", n)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, cyb); n != 0 {
		t.Errorf("Nachweis an Cybersecurity trotz Ablehnung")
	}

	// Mit dem Recht: Cybersecurity pflegen ja, Prüfpflicht nein
	if em, _ := e.post(uCyber, create, obForm("cybersecurity", "KS-Neu"+e.sfx)); em != "" {
		t.Errorf("Cybersecurity anlegen mit Recht abgelehnt: %s", em)
	}
	if em, _ := e.post(uCyber, create, obForm("inspection", "KS-Neu2"+e.sfx)); em == "" {
		t.Errorf("Prüfpflicht anlegen nur mit infrastructure.cyber erlaubt")
	}
	if em, _ := e.post(uCyber, base+cyb, obForm("cybersecurity", "KS-C2"+e.sfx, "version", "x")); em != "" {
		t.Errorf("Cybersecurity ändern mit Recht abgelehnt: %s", em)
	}
	if em, _ := e.post(uCyber, base+cyb, obForm("inspection", "KS-C3"+e.sfx)); em == "" {
		t.Errorf("Cybersecurity → Prüfpflicht nur mit infrastructure.cyber erlaubt")
	}
	if kindOf(cyb) != "cybersecurity" {
		t.Errorf("Art verändert")
	}
}

func TestObligationSpecStatus(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("SS-Anlage", "", "")
	uObl := e.user("ssa", "viewer", false)
	uEdit := e.user("sse", "viewer", false)
	e.grant(uObl, "infrastructure.obligations", "", true)
	e.grant(uEdit, "infrastructure.edit", "", true)
	e.warm()
	e.cleanupObligations(infra)
	base := "/infrastructure/" + infra + "/obligations"
	row := func(id string) (status, kind, version string, releasedBy *string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT status, kind, version, released_by::text FROM infra_obligations WHERE id = $1::uuid`, id).Scan(&status, &kind, &version, &releasedBy))
		return
	}

	// neues Pflichtenheft: Entwurf, Fassung und Angaben werden gespeichert
	if em, _ := e.post(uObl, base, obForm("specification", "SS-PH"+e.sfx, "version", "1.0")); em != "" {
		t.Fatalf("Pflichtenheft anlegen: %s", em)
	}
	spec := e.id(`SELECT id::text FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = $2`, infra, "SS-PH"+e.sfx)
	if st, _, ver, _ := row(spec); st != "draft" || ver != "1.0" {
		t.Errorf("neues Pflichtenheft: Status %q, Fassung %q", st, ver)
	}
	if d := e.id(`SELECT details->>'doc_type' FROM infra_obligations WHERE id = $1::uuid`, spec); d != "pflichtenheft" {
		t.Errorf("details nicht gespeichert: %q", d)
	}
	// unbekannter Lieferant: Meldung, nichts angelegt
	if em, _ := e.post(uObl, base, obForm("specification", "SS-Lief"+e.sfx, "partner_id", "00000000-0000-7000-8000-000000000001")); em != "Ungültiger Lieferant" {
		t.Errorf("Lieferant unbekannt: erwartet \"Ungültiger Lieferant\", bekam %q", em)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = $2`, infra, "SS-Lief"+e.sfx); n != 0 {
		t.Errorf("Pflichtenheft mit unbekanntem Lieferanten angelegt")
	}

	// freigeben nur mit infrastructure.edit; Ändern lässt den Status unberührt
	st := base + "/" + spec + "/status"
	if em, _ := e.post(uObl, st, url.Values{"status": {"released"}}); em == "" {
		t.Errorf("freigeben nur mit infrastructure.obligations erlaubt")
	}
	if s, _, _, _ := row(spec); s != "draft" {
		t.Errorf("Status nach Ablehnung %q", s)
	}
	if em, _ := e.post(uEdit, st, url.Values{"status": {"released"}}); em != "" {
		t.Fatalf("freigeben mit infrastructure.edit: %s", em)
	}
	if s, _, _, by := row(spec); s != "released" || by == nil || *by != uEdit {
		t.Errorf("nach Freigabe: Status %q, released_by %v", s, by)
	}
	if em, _ := e.post(uObl, base+"/"+spec, obForm("specification", "SS-PH2"+e.sfx, "version", "1.1")); em == "" {
		t.Errorf("freigegebenes Pflichtenheft änderbar")
	}
	if s, _, ver, by := row(spec); s != "released" || ver != "1.0" || by == nil {
		t.Errorf("Sperre: Status %q, Fassung %q, released_by %v – nichts darf sich ändern", s, ver, by)
	}
	if em, _ := e.post(uEdit, st, url.Values{"status": {"accepted"}}); em != "" {
		t.Errorf("abnehmen: %s", em)
	}
	if s, _, _, _ := row(spec); s != "accepted" {
		t.Errorf("Status nach Abnahme %q", s)
	}
	if em, _ := e.post(uEdit, st, url.Values{"status": {"superseded"}}); em == "" {
		t.Errorf("Status ersetzt per Knopf erlaubt")
	}
	if em, _ := e.post(uEdit, st, url.Values{"status": {"draft"}}); em != "" {
		t.Errorf("zurück auf Entwurf: %s", em)
	}
	if s, _, _, by := row(spec); s != "draft" || by != nil {
		t.Errorf("zurück auf Entwurf: Status %q, released_by %v", s, by)
	}

	// Art wechseln: weg vom Pflichtenheft → Status leer; hin zum Pflichtenheft → Entwurf
	if em, _ := e.post(uEdit, base+"/"+spec, obForm("inspection", "SS-PH3"+e.sfx)); em != "" {
		t.Fatalf("Art wechseln: %s", em)
	}
	if s, k, _, by := row(spec); s != "" || k != "inspection" || by != nil {
		t.Errorf("weg vom Pflichtenheft: Status %q, Art %q, released_by %v", s, k, by)
	}
	if em, _ := e.post(uEdit, base+"/"+spec, obForm("specification", "SS-PH4"+e.sfx)); em != "" {
		t.Fatalf("Art wechseln: %s", em)
	}
	if s, _, _, _ := row(spec); s != "draft" {
		t.Errorf("hin zum Pflichtenheft: Status %q", s)
	}

	// Status an einer Prüfpflicht: abgelehnt, nichts geändert
	insp := e.obligation(infra, "inspection", "SS-P", "")
	if em, _ := e.post(uEdit, base+"/"+insp+"/status", url.Values{"status": {"released"}}); em == "" {
		t.Errorf("Status an Prüfpflicht erlaubt")
	}
	if s, _, _, by := row(insp); s != "" || by != nil {
		t.Errorf("Prüfpflicht verändert: Status %q", s)
	}

	// ersetzte Fassung: Status nicht mehr setzbar
	sup := e.obligation(infra, "specification", "SS-S", "superseded")
	if em, _ := e.post(uEdit, base+"/"+sup+"/status", url.Values{"status": {"released"}}); em == "" {
		t.Errorf("Status an ersetzter Fassung gesetzt")
	}
	if s, _, _, _ := row(sup); s != "superseded" {
		t.Errorf("ersetzte Fassung verändert: %q", s)
	}
}

func TestObligationNewVersionOnce(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("NV-Anlage", "", "")
	uEdit := e.user("nve", "viewer", false)
	uView := e.user("nvv", "viewer", false)
	e.grant(uEdit, "infrastructure.edit", "", true)
	e.grant(uView, "infrastructure.view", "", true)
	e.warm()
	e.cleanupObligations(infra)
	base := "/infrastructure/" + infra + "/obligations/"

	oid := e.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, version, details)
		VALUES ($1::uuid, 'specification', $2, 'released', '1.0', '{"doc_type":"pflichtenheft"}') RETURNING id::text`, infra, "NV-PH"+e.sfx)
	e.exec(`INSERT INTO infra_obligation_log (obligation_id, done_on, result, note) VALUES ($1::uuid, CURRENT_DATE, 'ok', 'Nachweis')`, oid)

	// ohne Recht oder ohne Fassung: nichts angelegt
	if em, _ := e.post(uView, base+oid+"/new-version", url.Values{"version": {"2.0"}}); em == "" {
		t.Errorf("neue Fassung ohne Recht erlaubt")
	}
	if em, _ := e.post(uEdit, base+oid+"/new-version", url.Values{"version": {" "}}); em == "" {
		t.Errorf("neue Fassung ohne Angabe erlaubt")
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, infra); n != 1 {
		t.Fatalf("Zeilen nach Ablehnungen: %d", n)
	}

	var wg sync.WaitGroup
	msgs := make([]string, 2)
	errs := make([]string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := withUser(httptest.NewRequest("POST", base+oid+"/new-version", strings.NewReader(url.Values{"version": {"2.0"}}.Encode())), &users.User{ID: uEdit, Role: users.Role("viewer")})
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			e.router.ServeHTTP(rec, req)
			loc, _ := url.Parse(rec.Header().Get("Location"))
			errs[i], msgs[i] = loc.Query().Get("err"), loc.Query().Get("msg")
		}(i)
	}
	wg.Wait()
	ok := 0
	for i := range errs {
		if errs[i] == "" && msgs[i] != "" {
			ok++
		}
	}
	if ok != 1 {
		t.Errorf("erfolgreiche Anfragen: %d (Fehler %q, Meldungen %q), erwartet genau 1", ok, errs, msgs)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND kind = 'specification'`, infra); n != 2 {
		t.Errorf("Zeilen: %d, erwartet 2", n)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid AND status = 'draft'`, infra); n != 1 {
		t.Errorf("Entwürfe: %d, erwartet 1", n)
	}
	if s := e.id(`SELECT status FROM infra_obligations WHERE id = $1::uuid`, oid); s != "superseded" {
		t.Errorf("alte Fassung: %q, erwartet superseded", s)
	}
	var ver, det string
	var by *string
	e.must(e.pool.QueryRow(e.ctx, `SELECT version, details->>'doc_type', created_by::text FROM infra_obligations WHERE infrastructure_id = $1::uuid AND status = 'draft'`, infra).Scan(&ver, &det, &by))
	if ver != "2.0" || det != "pflichtenheft" || by == nil || *by != uEdit {
		t.Errorf("neue Fassung: Fassung %q, Angaben %q, angelegt von %v", ver, det, by)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligation_log l JOIN infra_obligations o ON o.id = l.obligation_id WHERE o.infrastructure_id = $1::uuid AND o.status = 'draft'`, infra); n != 0 {
		t.Errorf("Nachweise in die neue Fassung kopiert: %d", n)
	}

	// auch nacheinander: die ersetzte Fassung bleibt ersetzt
	if em, _ := e.post(uEdit, base+oid+"/new-version", url.Values{"version": {"3.0"}}); !strings.Contains(em, "ersetzt") {
		t.Errorf("neue Fassung der ersetzten: erwartet Hinweis \"ersetzt\", bekam %q", em)
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, infra); n != 2 {
		t.Errorf("Zeilen nach zweitem Versuch: %d", n)
	}
}

func TestObligationSpecLocked(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("SL-Anlage", "", "")
	uObl := e.user("sla", "viewer", false)
	uEdit := e.user("sle", "viewer", false)
	e.grant(uObl, "infrastructure.obligations", "", true)
	e.grant(uEdit, "infrastructure.edit", "", true)
	e.warm()
	e.cleanupObligations(infra)
	base := "/infrastructure/" + infra + "/obligations/"
	title := func(id string) string { return e.id(`SELECT title FROM infra_obligations WHERE id = $1::uuid`, id) }
	logs := func(id string) int {
		return e.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, id)
	}

	// freigegeben und abgenommen: ändern abgelehnt, erledigen erlaubt
	for _, st := range []string{"released", "accepted"} {
		id := e.obligation(infra, "specification", "SL-"+st, st)
		if em, _ := e.post(uObl, base+id, obForm("specification", "SL-neu"+e.sfx)); !strings.Contains(em, "lassen sich nicht ändern") {
			t.Errorf("%s ändern: erwartet Sperre, bekam %q", st, em)
		}
		if title(id) != "SL-"+st+e.sfx {
			t.Errorf("%s: Zeile nach Ablehnung verändert: %q", st, title(id))
		}
		if em, _ := e.post(uObl, base+id+"/done", url.Values{"done_on": {"2020-01-01"}}); em != "" {
			t.Errorf("%s erledigen: abgelehnt: %s", st, em)
		}
		if logs(id) != 1 {
			t.Errorf("%s: Nachweis fehlt", st)
		}
	}

	// zurück auf Entwurf: ändern wieder erlaubt
	id := e.obligation(infra, "specification", "SL-r", "released")
	if em, _ := e.post(uEdit, base+id+"/status", url.Values{"status": {"draft"}}); em != "" {
		t.Fatalf("zurück auf Entwurf: %s", em)
	}
	if em, _ := e.post(uObl, base+id, obForm("specification", "SL-r2"+e.sfx)); em != "" {
		t.Errorf("Entwurf ändern abgelehnt: %s", em)
	}

	// ersetzt: nur lesen
	sup := e.obligation(infra, "specification", "SL-s", "superseded")
	for name, p := range map[string]struct {
		u, path string
		form    url.Values
	}{
		"ändern":    {uEdit, base + sup, obForm("specification", "SL-x"+e.sfx)},
		"erledigen": {uEdit, base + sup + "/done", url.Values{"done_on": {"2020-01-01"}}},
		"Status":    {uEdit, base + sup + "/status", url.Values{"status": {"draft"}}},
		"Fassung":   {uEdit, base + sup + "/new-version", url.Values{"version": {"9"}}},
	} {
		if em, _ := e.post(p.u, p.path, p.form); em != errObligationSuperseded.Error() {
			t.Errorf("ersetzt %s: erwartet %q, bekam %q", name, errObligationSuperseded.Error(), em)
		}
	}
	var st string
	e.must(e.pool.QueryRow(e.ctx, `SELECT status FROM infra_obligations WHERE id = $1::uuid`, sup).Scan(&st))
	if title(sup) != "SL-s"+e.sfx || st != "superseded" || logs(sup) != 0 {
		t.Errorf("ersetzte Fassung verändert: %q %q %d", title(sup), st, logs(sup))
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, infra); n != 4 {
		t.Errorf("Zeilenzahl %d, erwartet 4", n)
	}

	// Prüfpflicht (Status leer) ist nicht betroffen
	insp := e.obligation(infra, "inspection", "SL-i", "")
	if em, _ := e.post(uObl, base+insp, obForm("inspection", "SL-i2"+e.sfx)); em != "" {
		t.Errorf("Prüfpflicht ändern abgelehnt: %s", em)
	}
}

func TestObligationCyberNotInInfraHistory(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("CH-Anlage", "", "")
	uAdm := e.user("cha", "viewer", false)
	e.grant(uAdm, "infrastructure.admin", "", true)
	e.warm()
	e.cleanupObligations(infra)
	create := "/infrastructure/" + infra + "/obligations"
	histInfra := func(like string) int {
		return e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid
			AND (message LIKE $2 OR new_value LIKE $2 OR old_value LIKE $2 OR field_name LIKE $2)`, infra, like)
	}

	title := "CH-Fernzugang" + e.sfx
	if em, _ := e.post(uAdm, create, obForm("cybersecurity", title)); em != "" {
		t.Fatalf("anlegen: %s", em)
	}
	oid := e.id(`SELECT id::text FROM infra_obligations WHERE infrastructure_id = $1::uuid AND title = $2`, infra, title)
	if em, _ := e.post(uAdm, create+"/"+oid, obForm("cybersecurity", title, "remote", "vpn")); em != "" {
		t.Fatalf("ändern: %s", em)
	}
	// Art von und zu Cybersecurity (solange es noch keinen Nachweis gibt – danach ist der Wechsel gesperrt)
	if em, _ := e.post(uAdm, create+"/"+oid, obForm("inspection", title)); em != "" {
		t.Fatalf("Art wechseln: %s", em)
	}
	if em, _ := e.post(uAdm, create+"/"+oid, obForm("cybersecurity", title)); em != "" {
		t.Fatalf("Art zurück: %s", em)
	}
	if em, _ := e.post(uAdm, create+"/"+oid+"/done", url.Values{"done_on": {"2020-01-01"}, "result": {"defects"}}); em != "" {
		t.Fatalf("erledigen: %s", em)
	}
	if em, _ := e.post(uAdm, create+"/"+oid+"/delete", url.Values{}); em != "" {
		t.Fatalf("löschen: %s", em)
	}
	if n := histInfra("%Cybersecurity%") + histInfra("%"+title+"%"); n != 0 {
		t.Errorf("Cybersecurity in der Historie der Anlage: %d Zeilen", n)
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'obligation' AND ref_id = $1::uuid`, oid); n < 4 {
		t.Errorf("Historie des Eintrags: %d Zeilen, erwartet mindestens 4", n)
	}

	// eine Prüfpflicht schreibt weiter in die Historie der Anlage
	ptitle := "CH-Pruef" + e.sfx
	if em, _ := e.post(uAdm, create, obForm("inspection", ptitle)); em != "" {
		t.Fatalf("Prüfpflicht anlegen: %s", em)
	}
	if histInfra("%"+ptitle+"%") != 1 {
		t.Errorf("Prüfpflicht fehlt in der Historie der Anlage")
	}
}

func TestObligationBadInfraIDDenied(t *testing.T) {
	e := newObEnv(t)
	u := e.user("bid", "viewer", false)
	e.grant(u, "infrastructure.obligations", "", true)
	e.warm()
	before := e.count(`SELECT count(*) FROM infra_obligations`)
	// ungültige Kennung der Anlage: Abteilungen nicht lesbar => nichts wird angelegt
	if em, _ := e.post(u, "/infrastructure/kaputt/obligations", obForm("inspection", "BI-X"+e.sfx)); em == "" {
		t.Errorf("Anlegen mit ungültiger Anlagenkennung erlaubt")
	}
	if n := e.count(`SELECT count(*) FROM infra_obligations`); n != before {
		t.Errorf("Zeilen verändert: %d -> %d", before, n)
	}
}