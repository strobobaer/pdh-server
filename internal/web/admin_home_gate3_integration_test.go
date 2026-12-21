//go:build integration

// Abteilungsgrenze des Administrators, zweite Nachbesserung (0.82.284): Fail-closed, Inhaltsprüfung, Dokumente, Upload-Cache,
// Zwischenspeicher mit Ablauf und Änderungszähler, Beteiligten-Ausnahme, Schnitt der Rechte, Probelauf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'AdminGate3' ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
	"pdh/pkg/middleware"
	"pdh/pkg/testdb"
)

// Ein Lesefehler des Schalters ergibt nie „report“ oder „off“ (Fail-closed) und wird nicht zwischengespeichert.
func TestAdminGate3ModeReadFailureFailsClosed(t *testing.T) {
	e := newATEnv(t)
	h, _, _, _, _, _ := e.adminHome(t)
	e.adminMode("report")
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	if got := h.adminHomeMode(dead); got != "on" {
		t.Fatalf("Lesefehler ohne Zwischenspeicher muss „on“ ergeben, nicht %q", got)
	}
	// nicht zwischengespeichert: mit gesundem Zugriff gilt wieder der echte Wert
	if got := h.adminHomeMode(context.Background()); got != "report" {
		t.Fatalf("der Fehler darf nicht zwischengespeichert werden: %q", got)
	}
	// auch ein abgelaufener Zwischenspeicher „off“ wird bei einem Fehler nicht weiterbenutzt
	e.adminMode("off")
	_ = h.adminHomeMode(context.Background())
	adminHomeModeCache.Lock()
	adminHomeModeCache.at = time.Now().Add(-time.Minute)
	adminHomeModeCache.Unlock()
	if got := h.adminHomeMode(dead); got != "on" {
		t.Fatalf("abgelaufener Wert „off“ darf bei einem Fehler nicht gelten: %q", got)
	}
}

// Inhaltsprüfung durch den VOLLEN Router: tief verschachteltes JSON, fremde Abteilung im Inhalt.
func TestAdminGate3BodyGuardFullRouter(t *testing.T) {
	e := newATEnv(t)
	_, u, _, dB, infA, infB := e.adminHome(t)
	h, root, _ := newAPIV1(e.pool, e.rb)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	tok, terr := h.users.IssueToken(&users.User{ID: u.ID, Role: users.Role("admin")}, time.Hour, nil)
	e.must(terr)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		root.ServeHTTP(w, req)
		return w
	}
	deep := strings.Repeat("[", 40) + strings.Repeat("]", 40)
	// bereits erkannte fremde Anlage + zu tiefer Inhalt: abgewiesen (bisher ignoriert)
	w := do("POST", "/api/v1/faults", `{"title":"zz","infrastructure_id":"`+infB+`","pad":`+deep+`}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("fremde Anlage mit tiefem Inhalt: %d %s", w.Code, w.Body.String())
	}
	// zu tiefer Inhalt ohne erkannte Anlage: ebenfalls abgewiesen (ein Ziel darin ließe sich nicht prüfen)
	w = do("POST", "/api/v1/faults", `{"title":"zz","pad":`+deep+`}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "verschachtelt") {
		t.Fatalf("tiefer Inhalt: %d %s", w.Code, w.Body.String())
	}
	// eine Abteilung im Inhalt außerhalb der Stammabteilung
	w = do("POST", "/api/v1/tasks", `{"title":"zz","department_id":"`+dB+`"}`)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("fremde Abteilung im Inhalt: %d %s", w.Code, w.Body.String())
	}
	// eigene Anlage: nicht vom Abteilungs-Tor abgewiesen
	w = do("POST", "/api/v1/faults", `{"title":"zz","infrastructure_id":"`+infA+`"}`)
	if w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("eigene Anlage vom Abteilungs-Tor abgewiesen: %s", w.Body.String())
	}
	// Probelauf (report): nichts wird abgewiesen, aber protokolliert
	e.adminMode("report")
	adminHomeReported.Lock()
	adminHomeReported.m = map[string]bool{}
	adminHomeReported.Unlock()
	w = do("POST", "/api/v1/faults", `{"title":"zz","infrastructure_id":"`+infB+`","pad":`+deep+`}`)
	if w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("report darf nicht abweisen: %s", w.Body.String())
	}
	adminHomeReported.Lock()
	n := len(adminHomeReported.m)
	adminHomeReported.Unlock()
	if n == 0 {
		t.Fatal("report muss die Entscheidung protokollieren (vollständiger Probelauf)")
	}
}

// Abteilungsdokumente folgen der Stammabteilung, Firmendokumente dem bisherigen Modell.
func TestAdminGate3Documents(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, dB, _, _ := e.adminHome(t)
	h.docStore() // Datenbankanbindung des Dokumentenmodells
	r := sessionReq("GET", "/documents", u, nil)
	docA := &document.Document{Scope: document.ScopeDepartment, DepartmentID: dA, Kind: "form"}
	docB := &document.Document{Scope: document.ScopeDepartment, DepartmentID: dB, Kind: "form"}
	docCo := &document.Document{Scope: document.ScopeCompany, Kind: "form"}
	if !h.formsHas(r, permFormsView, docA) {
		t.Fatal("Abteilungsdokument der Stammabteilung muss sichtbar sein")
	}
	if h.formsHas(r, permFormsView, docB) {
		t.Fatal("Abteilungsdokument einer fremden Abteilung darf nicht sichtbar sein")
	}
	if h.formsHas(r, permFormsAdmin, docB) || h.hasPermIn(r, permFormsCreate, []string{dB}) {
		t.Fatal("auch Verwalten und Anlegen in der fremden Abteilung sind gesperrt")
	}
	if !h.formsHas(r, permFormsView, docCo) {
		t.Fatal("Firmendokumente bleiben wie bisher sichtbar")
	}
	e.adminMode("report")
	if !h.formsHas(r, permFormsView, docB) {
		t.Fatal("report: unverändert")
	}
}

// Der Zwischenspeicher der Sicht auf Dateien gilt nur für genau die erlaubten Abteilungen: die Freigabe einer Sitzung
// wird nicht von einem Bearer-Token oder einer zweiten Sitzung geerbt.
func TestAdminGate3UploadCacheBoundToGrant(t *testing.T) {
	e := newATEnv(t)
	h, u, _, dB, _, infB := e.adminHome(t)
	fp := tokenFingerprint("kopf.inhalt.signatur")
	adminHomeGrant(u.ID, fp, dB)
	t.Cleanup(func() { adminHomeRevoke(u.ID, "") })
	f := uploadFile{RefType: "infrastructure", RefID: infB}
	sess := sessionReq("GET", "/uploads/x", u, nil) // Cookie-Sitzung mit Freigabe
	res, err := h.uploadRowSight(sess, "x/x.png", f)
	e.must(err)
	if res != sightYes {
		t.Fatalf("Sitzung mit Freigabe muss die Datei sehen: %v", res)
	}
	bearer := sessionReq("GET", "/uploads/x", u, nil)
	bearer = bearer.WithContext(withAdminActor(bearer.Context(), u.ID, "")) // Bearer-Token: nie Freigabe
	if res, err = h.uploadRowSight(bearer, "x/x.png", f); err != nil || res == sightYes {
		t.Fatalf("Bearer darf die Freigabe der Sitzung nicht erben (Zwischenspeicher): %v %v", res, err)
	}
	other := sessionReq("GET", "/uploads/x", u, nil) // zweite Sitzung ohne Freigabe
	other = other.WithContext(withAdminActor(other.Context(), u.ID, "andere-sitzung"))
	if res, err = h.uploadRowSight(other, "x/x.png", f); err != nil || res == sightYes {
		t.Fatalf("zweite Sitzung darf die Freigabe nicht erben: %v %v", res, err)
	}
}

// Zwischenspeicher der Grenze mit Laufzeit > 0: Ablauf einer Freigabe gilt sofort, ein verspätetes Leseergebnis mit
// altem Stand füllt ihn nach einer Änderung nicht wieder.
func TestAdminGate3CacheExpiryAndGeneration(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, dB, _, _ := e.adminHome(t)
	old := adminHomeCacheTTL
	adminHomeCacheTTL = 3 * time.Second
	t.Cleanup(func() { adminHomeCacheTTL = old; adminHomeCacheClear(); adminHomeRevoke(u.ID, "") })
	adminHomeCacheClear()
	fp := tokenFingerprint("kopf.inhalt.signatur")
	// eine Freigabe, die in 400 ms abläuft (nicht die üblichen 15 Minuten)
	adminHomeGrants.Lock()
	adminHomeGrants.m[adminHomeGrantKey(u.ID, fp, dB)] = time.Now().Add(400 * time.Millisecond)
	adminHomeGrants.Unlock()
	ctx := sessionReq("GET", "/", u, nil).Context()
	if got := h.adminHomeDepts(ctx, u.ID, "admin"); !contains(got, dB) || !contains(got, dA) {
		t.Fatalf("mit Freigabe: %v", got)
	}
	if got := h.adminHomeDepts(ctx, u.ID, "admin"); !contains(got, dB) { // aus dem Zwischenspeicher
		t.Fatalf("Zwischenspeicher: %v", got)
	}
	time.Sleep(600 * time.Millisecond)
	if got := h.adminHomeDepts(ctx, u.ID, "admin"); contains(got, dB) {
		t.Fatalf("eine abgelaufene Freigabe darf der Zwischenspeicher nicht weiter gelten lassen: %v", got)
	}
	// Änderungszähler: ein vor der Änderung gelesenes Ergebnis füllt den Zwischenspeicher nicht mehr
	gen := adminHomeCacheGen()
	adminHomeCacheClear()
	adminHomeCachePut("zz|zz", []string{"alt"}, time.Time{}, gen)
	if _, ok := adminHomeCacheGet("zz|zz"); ok {
		t.Fatal("ein verspätetes Ergebnis mit altem Stand darf nicht gespeichert werden")
	}
	adminHomeCachePut("zz|zz", []string{"neu"}, time.Time{}, adminHomeCacheGen())
	if got, ok := adminHomeCacheGet("zz|zz"); !ok || got[0] != "neu" {
		t.Fatal("aktueller Stand muss gespeichert werden")
	}
	// Stammabteilung ändern: nach dem Löschen des Zwischenspeichers gilt sofort die neue
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, u.ID, dB)
	adminHomeCacheClear()
	if got := h.adminHomeDepts(ctx, u.ID, "admin"); !contains(got, dB) || contains(got, dA) {
		t.Fatalf("neue Stammabteilung: %v", got)
	}
}

// Beteiligt-Sein gilt erst innerhalb der Abteilungsgrenze: eine Störung in der fremden Abteilung, an der die Person
// beteiligt ist, wird durch das Rechte-Tor des vollen Routers trotzdem abgewiesen.
func TestAdminGate3InvolvedExceptionBounded(t *testing.T) {
	e := newATEnv(t)
	_, u, _, _, _, infB := e.adminHome(t)
	h, root, _ := newAPIV1(e.pool, e.rb)
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	tok, terr := h.users.IssueToken(&users.User{ID: u.ID, Role: users.Role("admin")}, time.Hour, nil)
	e.must(terr)
	fid := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, assigned_to, created_by)
		VALUES ('AH-Beteiligt', '', 'low', 'detected', $1::uuid, $2::uuid, $2::uuid) RETURNING id::text`, infB, u.ID)
	if !h.recordInvolved(context.Background(), u.ID, "fault", fid) {
		t.Skip("Beteiligung wird hier nicht erkannt")
	}
	req := httptest.NewRequest("POST", "/api/v1/faults/"+fid+"/resolve", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	root.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Stammabteilung") {
		t.Fatalf("Beteiligung darf die Abteilungsgrenze nicht aufheben: %d %s", w.Code, w.Body.String())
	}
}

// Schnitt der Rechte mit der Stammabteilung: globales Recht, fremdes Abteilungsrecht, gemischte Rechte.
func TestAdminGate3ScopeCut(t *testing.T) {
	e := newATEnv(t)
	h, u, dA, dB, _, _ := e.adminHome(t)
	r := sessionReq("GET", "/", u, nil)
	// globales Recht (Rolle admin): Stammabteilung statt überall
	all, deps := h.scopeHome(r, "tickets.view")
	if all || !contains(deps, dA) || contains(deps, dB) {
		t.Fatalf("globales Recht: all=%v deps=%v", all, deps)
	}
	// ausdrücklich nur in der fremden Abteilung: nichts in der Grenze
	e.grant(u.ID, "tickets.view", dB, true)
	e.grant(u.ID, "tickets.admin", dB, true) // das Bereichsadministrator-Recht der Rolle gälte sonst überall
	e.warm()
	adminHomeCacheClear()
	all, deps = h.scopeHome(r, "tickets.view")
	if all || contains(deps, dB) || contains(deps, dA) {
		t.Fatalf("fremdes Abteilungsrecht: all=%v deps=%v", all, deps)
	}
	if a, d, _ := h.viewMode(r, "tickets.view"); a || contains(d, dB) {
		t.Fatalf("viewMode fremd: %v %v", a, d)
	}
	// gemischt: fremd und eigene Abteilung (über das Bereichsadministrator-Recht)
	e.exec(`UPDATE user_permissions SET department_id = $2::uuid WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'tickets.admin')`, u.ID, dA)
	e.warm()
	adminHomeCacheClear()
	all, deps = h.scopeHome(r, "tickets.view")
	if all || !contains(deps, dA) || contains(deps, dB) {
		t.Fatalf("gemischte Rechte: all=%v deps=%v", all, deps)
	}
	// report: unverändert
	e.adminMode("report")
	adminHomeCacheClear()
	if all, deps = h.scopeHome(r, "tickets.view"); all || !contains(deps, dB) {
		t.Fatalf("report: unverändert erwartet: all=%v deps=%v", all, deps)
	}
}

// Probelauf (report): die zentrale Datensatzregel trifft dieselbe Entscheidung, lässt aber durch und protokolliert.
func TestAdminGate3ReportDryRun(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, _, infB := e.adminHome(t)
	e.adminMode("report")
	adminHomeReported.Lock()
	adminHomeReported.m = map[string]bool{}
	adminHomeReported.Unlock()
	r := sessionReq("GET", "/", u, nil)
	if !h.hasPermRec(r, "infrastructure.view", "infrastructure", infB) {
		t.Fatal("report darf nichts sperren")
	}
	found := false
	adminHomeReported.Lock()
	for k := range adminHomeReported.m {
		if strings.HasPrefix(k, u.ID+"|Datensatz ") {
			found = true
		}
	}
	adminHomeReported.Unlock()
	if !found {
		t.Fatal("report muss dieselbe Entscheidung protokollieren")
	}
}

// Fehlgeschlagene Auflösung der Abteilung eines Datensatzes ist nie „abteilungslos“: für eine Person mit Grenze sperrt sie.
func TestAdminGate3ResolveErrorBlocks(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, _, _ := e.adminHome(t)
	ctx := sessionReq("GET", "/", u, nil).Context()
	if !h.adminHomeBlocksResolved(ctx, u.ID, "admin", nil, context.DeadlineExceeded) {
		t.Fatal("ein Auflösungsfehler muss sperren")
	}
	if h.adminHomeBlocksResolved(ctx, u.ID, "admin", nil, nil) {
		t.Fatal("abteilungslos (erfolgreich aufgelöst) bleibt erlaubt")
	}
	if h.adminHomeBlocksResolved(context.Background(), u.ID, "admin", nil, context.DeadlineExceeded) {
		t.Fatal("ohne handelnde Person keine Sperre (Hintergrundlauf)")
	}
}

// Sammelabfrage (Runde 3): eine Kennung ohne Eintrag in der Auflösung ist nicht „abteilungslos“, sondern ungeklärt und
// gesperrt; im Modus „report“ wird nur protokolliert.
func TestAdminGate3BatchMissingKeyBlocks(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, infA, infB := e.adminHome(t)
	ctx := sessionReq("GET", "/", u, nil).Context()
	unknown := "00000000-0000-4000-8000-000000000abc"
	check, ok := h.recordPermBatch(ctx, u.ID, "admin", "infrastructure", []string{infA, infB, unknown})
	if !ok {
		t.Fatal("Sammelabfrage erwartet")
	}
	if !check(infA, "infrastructure.view") {
		t.Fatal("eigene Anlage muss erlaubt sein")
	}
	if check(infB, "infrastructure.view") {
		t.Fatal("fremde Anlage muss gesperrt sein")
	}
	if check(unknown, "infrastructure.view") {
		t.Fatal("fehlender Schlüssel in der Auflösung darf nicht als abteilungslos erlaubt sein")
	}
	e.adminMode("report")
	check, _ = h.recordPermBatch(ctx, u.ID, "admin", "infrastructure", []string{infA, infB, unknown})
	if !check(unknown, "infrastructure.view") || !check(infB, "infrastructure.view") {
		t.Fatal("report: nur protokollieren, nichts sperren")
	}
}

// Endpunkte mit einem zulässigen und einem fremden Datensatz: Lagerbewegungen (Liste, Export, Einzelzeilen) und
// Zeitbuchungen (fremde Buchung, eigene Buchung mit fremdem Ziel).
func TestAdminGate3StockAndTimeRows(t *testing.T) {
	e := newATEnv(t)
	h, u, _, _, infA, infB := e.adminHome(t)
	other := e.user("ahother", "admin", false)
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('AH-'||$1::text, 'Lager AH', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, other)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Regal AH'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, other)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = ANY($1::uuid[])`, []string{u.ID, other})
	})
	move := func(infra, ago string) string {
		var id string
		if err := testdb.Replica(e.ctx, e.pool, func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `INSERT INTO stock_movements (part_id, type, qty, qty_before, qty_after, storage_node_id, infrastructure_id, reference, created_by, created_at)
				VALUES ($1::uuid, 'out', 1, 5, 4, $2::uuid, $3::uuid, 'AH-Test', $4::uuid, NOW() - $5::interval) RETURNING id::text`, part, node, infra, other, ago).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mA, mB := move(infA, "1 hour"), move(infB, "2 hours")
	rowsFor := func() []string {
		req := sessionReq("GET", "/inventory/movements", u, nil)
		f := movesFilterFrom(req.URL.Query(), nil)
		e.must(h.movesScope(req, &f))
		f.part = part
		rows, err := h.loadMovements(e.ctx, f, 100, nil, nil) // dieselbe Abfrage wie Liste und CSV-Export
		e.must(err)
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	if ids := rowsFor(); !contains(ids, mA) || contains(ids, mB) {
		t.Fatalf("Lagerbewegungen: eigene da, fremde nicht erwartet: %v (A=%s B=%s)", ids, mA, mB)
	}
	// Zeitbuchungen: fremde Person je Abteilung, eigene Buchung an der fremden Anlage
	slot := 0
	entry := func(uid, infra string) string {
		slot++
		return e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, infrastructure_id, target_kind, started_at, ended_at, duration_min)
			VALUES ($1::uuid, 'production', $2::uuid, $2::uuid, 'plant', NOW() - $3::int * interval '2 hours', NOW() - $3::int * interval '2 hours' + interval '1 hour', 60) RETURNING id::text`, uid, infra, slot)
	}
	tA, tB, tOwnB := entry(other, infA), entry(other, infB), entry(u.ID, infB)
	timeIDs := func() []string {
		var f timeFilter
		e.must(h.timeScope(sessionReq("GET", "/time", u, nil), &f))
		args := []any{}
		conds := f.conds("te", &args, true)
		q := `SELECT te.id::text FROM time_entries te JOIN users u ON u.id = te.user_id`
		if len(conds) > 0 {
			q += ` WHERE ` + strings.Join(conds, " AND ")
		}
		rows, err := e.pool.Query(e.ctx, q, args...)
		e.must(err)
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			e.must(rows.Scan(&id))
			ids = append(ids, id)
		}
		return ids
	}
	if ids := timeIDs(); !contains(ids, tA) || contains(ids, tB) || !contains(ids, tOwnB) {
		t.Fatalf("Zeitbuchungen: fremde Abteilung darf nicht erscheinen, eigene Buchung bleibt sichtbar: %v (A=%s B=%s eigen=%s)", ids, tA, tB, tOwnB)
	}
	// report: unverändert, auch die fremde Buchung ist sichtbar
	e.adminMode("report")
	if ids := rowsFor(); !contains(ids, mB) {
		t.Fatal("report: Lagerbewegungen unverändert")
	}
	if ids := timeIDs(); !contains(ids, tB) {
		t.Fatal("report: Zeitbuchungen unverändert")
	}
}

// Freigabe der Abteilung: die Kennwortprüfung läuft durch dieselbe Bremse wie die Anmeldung.
func TestAdminGate3UnlockBrake(t *testing.T) {
	e := newATEnv(t)
	h, u, _, dB, _, _ := e.adminHome(t)
	post := func(pw string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := sessionReq("POST", "/abteilung/freigeben", u, url.Values{"dept": {dB}, "next": {"/"}, "password": {pw}})
		h.AdminHomeUnlock(w, r)
		return w
	}
	t.Cleanup(func() { adminHomeRevoke(u.ID, "") })
	for i := 0; i < 30; i++ { // viele Fehlversuche: die Bremse der Anmeldung (Konto-Sperre) greift
		if w := post("falsch-" + strconv.Itoa(i)); w.Code == http.StatusSeeOther {
			t.Fatal("falsches Kennwort darf nie freigeben")
		}
	}
	if w := post(adminHomePw); w.Code == http.StatusSeeOther {
		t.Fatal("während der Sperre darf auch das richtige Kennwort nicht gelten (Bremse der Anmeldung)")
	}
}
