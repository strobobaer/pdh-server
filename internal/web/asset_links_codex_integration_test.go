//go:build integration

// Verknüpfungen zwischen Geräten – Nachbesserungen der Schlussprüfung (Betriebsmittel Teil 1):
// Bau-Sperre am bisherigen Ziel, Ziel halten, Kreisprüfung ohne Grenze, veraltetes Formular und
// Ersatzteile am Gerät („braucht Teil“).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AssetLinks ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// ── Bau-Sperre auch am bisherigen Ziel ──

func TestAssetLinksLockedOldTarget(t *testing.T) {
	e := newB5Env(t)
	roleX := "b5o" + e.sfx
	x := e.user("b5ox", roleX, false) // Anlagen sehen und bearbeiten überall, kein Mitglied
	e.grant(x, "infrastructure.view", "", true)
	e.grant(x, "infrastructure.edit", "", true)
	m := e.user("b5om", roleX, false) // Mitglied des Projekts
	e.grant(m, "infrastructure.view", "", true)
	e.grant(m, "infrastructure.edit", "", true)
	newVehicle := func(name string) string {
		v := e.id(`INSERT INTO infrastructure (name, type, parent_id) VALUES ($1, 'vehicle'::infra_type, $2::uuid) RETURNING id::text`,
			name+e.sfx, e.halle)
		t.Cleanup(func() {
			bg := context.Background()
			_, _ = e.pool.Exec(bg, `DELETE FROM asset_links WHERE from_id = $1::uuid OR to_id = $1::uuid`, v)
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, v)
			_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, v)
		})
		return v
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{e.halle, e.linie, e.presse})
	})
	e.member(m)
	e.build()
	e.warm()

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	web := chi.NewRouter()
	web.Post("/infrastructure/{id}/links", h.InfraLinksWeb)
	root := h.PermissionGateMiddleware(h.ConstructionWriteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, _ := h.requestCredentials(r)
		u, err := h.users.GetByID(r.Context(), uid)
		if err != nil || u == nil {
			http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
			return
		}
		web.ServeHTTP(w, withUser(r, u))
	})))
	post := func(uid, id string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/infrastructure/"+id+"/links", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: e.token(uid)})
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, req)
		return rec
	}
	count := func(q string, args ...any) int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
		return n
	}
	locked := func(name string, rec *httptest.ResponseRecorder) { // das Formular antwortet mit einer Weiterleitung samt Fehlertext
		t.Helper()
		loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
		if rec.Code != http.StatusSeeOther || !strings.Contains(loc, "err=") || !strings.Contains(loc, msgConstructionLocked) {
			t.Errorf("%s: HTTP %d %q, erwartet die Bau-Sperre als Fehler", name, rec.Code, loc)
		}
	}

	// Standort im Bau – leeren und wechseln trifft das bisherige Ziel, das das Formular nicht nennt.
	// Ein Nicht-Mitglied sieht das Ziel nicht (die Zeile bleibt erhalten); wäre es sichtbar (Hook,
	// z. B. ein Rechtefehler), greift die Bau-Sperre am bisherigen Ziel.
	v1 := newVehicle("B5O Stapler1 ")
	e.exec(`INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role) VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'located_at')`, v1, e.presse)
	v2 := newVehicle("B5O Stapler2 ")
	e.exec(`INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, position) VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'part_of', 'alt')`, v2, e.presse)
	var lid string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM asset_links WHERE from_id = $1::uuid AND role = 'part_of'`, v2).Scan(&lid))
	forms := map[string]struct {
		id   string
		form url.Values
	}{
		"Standort leeren":       {v1, url.Values{"located_at": {""}, "located_at_from": {e.presse}}},
		"Standort wechseln":     {v1, url.Values{"located_at": {e.halle}, "located_at_from": {e.presse}}},
		"Verknüpfung entfernen": {v2, url.Values{"located_at_from": {""}, "part_of_shown": {lid}}},
		"Position ändern": {v2, url.Values{"located_at_from": {""}, "part_of_shown": {lid}, "part_of_keep": {lid},
			"part_of_pos_" + lid: {"neu"}, "part_of_pos_orig_" + lid: {"alt"}}},
	}
	intact := func(when string) {
		t.Helper()
		var pos string
		e.must(e.pool.QueryRow(e.ctx, `SELECT position FROM asset_links WHERE id = $1::uuid`, lid).Scan(&pos))
		if pos != "alt" || count(`SELECT count(*) FROM asset_links WHERE from_id = $1::uuid AND to_id = $2::uuid AND role = 'located_at'`, v1, e.presse) != 1 {
			t.Errorf("%s: Zeilen im Bau verändert (Position %q)", when, pos)
		}
	}
	for name, c := range forms { // ohne Hook: nichts ändert sich
		post(x, c.id, c.form)
		intact(name)
	}
	h.assetGuardHook = func(*http.Request, string, string) bool { return true }
	for name, c := range forms { // mit sichtbarem Ziel: die Bau-Sperre am bisherigen Ziel
		locked(name, post(x, c.id, c.form))
		intact(name)
	}
	h.assetGuardHook = nil
	// Mitglied des Projekts darf alles davon
	if rec := post(m, v2, url.Values{"located_at_from": {""}, "part_of_shown": {lid}, "part_of_keep": {lid},
		"part_of_pos_" + lid: {"neu"}, "part_of_pos_orig_" + lid: {"alt"}}); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Mitglied, Position: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if rec := post(m, v2, url.Values{"located_at_from": {""}, "part_of_shown": {lid}}); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Mitglied, entfernen: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := count(`SELECT count(*) FROM asset_links WHERE id = $1::uuid`, lid); n != 0 {
		t.Errorf("Mitglied: Zeile nicht entfernt (%d)", n)
	}
	if rec := post(m, v1, url.Values{"located_at": {""}, "located_at_from": {e.presse}}); rec.Code != http.StatusSeeOther || strings.Contains(rec.Header().Get("Location"), "err=") {
		t.Errorf("Mitglied, Standort leeren: HTTP %d %s", rec.Code, rec.Header().Get("Location"))
	}
}

// ── Ziel halten, Kreise ohne Grenze, veraltetes Formular ──

// Ein gleichzeitiges Löschen des Ziels darf keine Verknüpfung ohne Ziel hinterlassen: das Speichern
// hält das Ziel und wartet auf das Löschen, danach gibt es das Ziel nicht mehr.
func TestAssetLinksTargetHeld(t *testing.T) {
	e := newAssetLinkEnv(t)
	dev := e.asset("AL D ", "vehicle", "", "")
	target := e.asset("AL T ", "building", "", "")
	adm := e.alActor("adm", "")

	del, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer del.Rollback(e.ctx)
	if _, err := del.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, target); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: target})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Speichern wartete nicht auf das Löschen: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if err := del.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if alStatus(err) != 400 || !strings.Contains(err.Error(), "Ziel nicht gefunden") {
			t.Errorf("Ziel inzwischen gelöscht: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Speichern hing nach dem Löschen")
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE to_id = $1::uuid OR from_id = $1::uuid`, target); n != 0 {
		t.Errorf("Verknüpfung ohne Ziel: %d Zeilen", n)
	}
	// ein nie vorhandenes Ziel: verständliche Ablehnung
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: "11111111-1111-4111-8111-111111111111"}); alStatus(err) != 400 {
		t.Errorf("unbekanntes Ziel: %v", err)
	}
}

// Die Kreisprüfung hat keine feste Tiefe: eine Kette über 50 Glieder, deren Schluss abgelehnt wird.
func TestAssetLinksCycleLongChain(t *testing.T) {
	e := newAssetLinkEnv(t)
	const n = 60
	ids := make([]string, n)
	for i := range ids {
		ids[i] = e.asset("AL K"+strconv.Itoa(i)+" ", "plant", "", "")
	}
	for i := 0; i+1 < n; i++ {
		if err := e.link(ids[i], ids[i+1], "part_of"); err != nil {
			t.Fatal(err)
		}
	}
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, ids[n-1], assetLinkInput{PartOfAdd: ids[0]}); alStatus(err) != 400 || !strings.Contains(err.Error(), "Kreis") {
		t.Errorf("Schluss der langen Kette: %v", err)
	}
	if c := e.count(`SELECT count(*) FROM asset_links WHERE from_id = $1::uuid AND to_id = $2::uuid`, ids[n-1], ids[0]); c != 0 {
		t.Error("Kreis gespeichert")
	}
	// ohne Kreis geht es: Seitenast
	side := e.asset("AL Seite ", "plant", "", "")
	if _, err := e.h.saveAssetLinks(adm, side, assetLinkInput{PartOfAdd: ids[0]}); err != nil {
		t.Errorf("ohne Kreis: %v", err)
	}
	// ein Kreis in den Altdaten lässt die Prüfung enden
	e.exec(`INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role) VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'part_of')`, ids[n-1], ids[n-2])
	if _, err := e.h.saveAssetLinks(adm, side, assetLinkInput{PartOfAdd: ids[n-1]}); err != nil {
		t.Errorf("Altdaten-Kreis: %v", err)
	}
}

// Gleichzeitig A→C und C→A: genau eine Richtung wird gespeichert, die andere als Kreis abgelehnt.
func TestAssetLinksCycleParallelExact(t *testing.T) {
	e := newAssetLinkEnv(t)
	a := e.asset("AL PA ", "plant", "", "")
	c := e.asset("AL PC ", "plant", "", "")
	adm := e.alActor("adm", "")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, p := range [][2]string{{a, c}, {c, a}} {
		wg.Add(1)
		go func(i int, from, to string) {
			defer wg.Done()
			_, errs[i] = e.h.saveAssetLinks(adm, from, assetLinkInput{PartOfAdd: to})
		}(i, p[0], p[1])
	}
	wg.Wait()
	ok, cyc := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case alStatus(err) == 400 && strings.Contains(err.Error(), "Kreis"):
			cyc++
		default:
			t.Errorf("unerwarteter Fehler: %v", err)
		}
	}
	if ok != 1 || cyc != 1 {
		t.Errorf("erwartet ein Erfolg und ein Kreis, war %d und %d", ok, cyc)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE role='part_of' AND ((from_id=$1::uuid AND to_id=$2::uuid) OR (from_id=$2::uuid AND to_id=$1::uuid))`, a, c); n != 1 {
		t.Errorf("gespeicherte Kanten: %d, erwartet 1", n)
	}
}

// Ein veraltetes Formular überschreibt nichts: unveränderte Positionen bleiben unberührt, eine
// Änderung gegen einen inzwischen anderen Stand wird abgelehnt.
func TestAssetLinksPositionStale(t *testing.T) {
	e := newAssetLinkEnv(t)
	dev := e.asset("AL D ", "vehicle", "", "")
	m := e.asset("AL M ", "plant", "", "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{PartOfAdd: m, PartOfAddPos: "A"}); err != nil {
		t.Fatal(err)
	}
	l := e.linkID(dev, m, "part_of")
	// jemand anderes ändert die Position auf B
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{PartOfShown: []string{l}, PartOfKeep: []string{l},
		PartOfPos: map[string]string{l: "B"}, PartOfPosOrig: map[string]string{l: "A"}}); err != nil {
		t.Fatal(err)
	}
	pos := func() string {
		var s string
		e.must(e.pool.QueryRow(e.ctx, `SELECT position FROM asset_links WHERE id=$1::uuid`, l).Scan(&s))
		return s
	}
	// das veraltete Formular (geöffnet bei A) schickt A unverändert: B bleibt
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{PartOfShown: []string{l}, PartOfKeep: []string{l},
		PartOfPos: map[string]string{l: "A"}, PartOfPosOrig: map[string]string{l: "A"}}); err != nil {
		t.Fatal(err)
	}
	if got := pos(); got != "B" {
		t.Errorf("veraltetes Formular überschrieb die Position: %q", got)
	}
	// dasselbe Formular ändert auf C: abgelehnt, B bleibt
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{PartOfShown: []string{l}, PartOfKeep: []string{l},
		PartOfPos: map[string]string{l: "C"}, PartOfPosOrig: map[string]string{l: "A"}}); alStatus(err) != 409 || !strings.Contains(err.Error(), "Inzwischen geändert") {
		t.Errorf("Änderung gegen anderen Stand: %v", err)
	}
	if got := pos(); got != "B" {
		t.Errorf("Position nach der Ablehnung: %q", got)
	}
	// aktuelles Formular: Änderung geht
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{PartOfShown: []string{l}, PartOfKeep: []string{l},
		PartOfPos: map[string]string{l: "C"}, PartOfPosOrig: map[string]string{l: "B"}}); err != nil {
		t.Fatal(err)
	}
	if got := pos(); got != "C" {
		t.Errorf("Position: %q, erwartet C", got)
	}
}

// ── Ersatzteile am Gerät („braucht Teil“) ──

func (e *assetLinkEnv) part(name, infra, createdBy string, stock, min float64) string {
	e.t.Helper()
	p := e.id(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, infrastructure_id, created_by)
		VALUES ($1, $2, 'Stück', $3, $4, NULLIF($5, '')::uuid, $6::uuid) RETURNING id::text`,
		"ALP"+e.sfx+name, name+e.sfx, stock, min, infra, createdBy)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, p)
	})
	return p
}

func TestAssetLinksUsesPart(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA, dB := e.dept("ALA "), e.dept("ALB ")
	dev := e.asset("AL Schlauch ", "hose", dA, "")
	devB := e.asset("AL SchlauchB ", "hose", dB, "")
	assetB := e.asset("AL AB ", "plant", dB, "")
	adm := e.alActor("adm", "")
	admID := getUser(adm).ID
	pOwn := e.part("Hydraulikschlauch ", "", admID, 2, 5) // ohne Abteilung: sichtbar mit Lagerrecht
	pForeign := e.part("Getriebeöl ", assetB, admID, 10, 0)

	ra := e.alActor("ala", dA)
	e.grant(getUser(ra).ID, "inventory.view", dA, true)
	e.warm()

	// Menge freiwillig (leer geht, siehe asset_links_part_integration_test.go), sonst größer 0
	for _, q := range []string{"0", "-1", "abc", "1,2345"} {
		if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{UsesAdd: pOwn, UsesAddQty: q}); alStatus(err) != 400 {
			t.Errorf("Menge %q: %v", q, err)
		}
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND role='uses_part'`, dev); n != 0 {
		t.Fatalf("trotz Fehler %d Zeilen", n)
	}
	// anlegen (Komma), Historie nur mit Kennung
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesAdd: pOwn, UsesAddQty: "2,5", UsesAddPos: "Anschluss A"}); err != nil {
		t.Fatal(err)
	}
	l := e.linkID(dev, pOwn, "uses_part")
	var qty, pos string
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::text, position FROM asset_links WHERE id=$1::uuid`, l).Scan(&qty, &pos))
	if qty != "2.500" || pos != "Anschluss A" {
		t.Errorf("gespeichert: Menge %q, Einbauort %q", qty, pos)
	}
	if _, nv, n := e.history(dev, "link_uses_part"); n != 1 || nv != pOwn {
		t.Errorf("Historie: n=%d new=%q", n, nv)
	}
	// ein zweites Mal dasselbe Teil: nur ein Hinweis
	if msg, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesAdd: pOwn, UsesAddQty: "1"}); err != nil || !strings.Contains(msg, "schon eingetragen") {
		t.Errorf("doppelt: %q %v", msg, err)
	}
	// Teil ohne Sicht: 403, nichts gespeichert
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesAdd: pForeign, UsesAddQty: "1"}); alStatus(err) != 403 {
		t.Errorf("Teil ohne Sicht: %v", err)
	}
	// ohne Recht am Gerät (Gerät in B): 403
	if _, err := e.h.saveAssetLinks(ra, devB, assetLinkInput{UsesAdd: pOwn, UsesAddQty: "1"}); alStatus(err) != 403 {
		t.Errorf("ohne Recht am Gerät: %v", err)
	}
	// Menge ändern (Stand beim Öffnen: 2,5)
	in := assetLinkInput{UsesShown: []string{l}, UsesKeep: []string{l},
		UsesQty: map[string]string{l: "4"}, UsesQtyOrig: map[string]string{l: "2,5"},
		UsesPos: map[string]string{l: "Anschluss A"}, UsesPosOrig: map[string]string{l: "Anschluss A"}}
	if _, err := e.h.saveAssetLinks(ra, dev, in); err != nil {
		t.Fatal(err)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::text FROM asset_links WHERE id=$1::uuid`, l).Scan(&qty))
	if qty != "4.000" {
		t.Errorf("Menge %q", qty)
	}
	// veraltetes Formular (noch 2,5): Änderung wird abgelehnt, unveränderte Menge überschreibt nichts
	stale := assetLinkInput{UsesShown: []string{l}, UsesKeep: []string{l},
		UsesQty: map[string]string{l: "9"}, UsesQtyOrig: map[string]string{l: "2,5"}}
	if _, err := e.h.saveAssetLinks(ra, dev, stale); alStatus(err) != 409 {
		t.Errorf("veraltet: %v", err)
	}
	stale.UsesQty[l] = "2,5"
	if _, err := e.h.saveAssetLinks(ra, dev, stale); err != nil {
		t.Errorf("veraltet, unverändert: %v", err)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::text FROM asset_links WHERE id=$1::uuid`, l).Scan(&qty))
	if qty != "4.000" {
		t.Errorf("veraltetes Formular überschrieb die Menge: %q", qty)
	}
	// Menge auf 0 beim Ändern: abgelehnt
	zero := assetLinkInput{UsesShown: []string{l}, UsesKeep: []string{l}, UsesQty: map[string]string{l: "0"}, UsesQtyOrig: map[string]string{l: "4"}}
	if _, err := e.h.saveAssetLinks(ra, dev, zero); alStatus(err) != 400 {
		t.Errorf("Menge 0: %v", err)
	}

	// unsichtbares Teil bleibt beim Speichern erhalten (auch beim Ändern und Entfernen)
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{UsesAdd: pForeign, UsesAddQty: "3"}); err != nil {
		t.Fatal(err)
	}
	lF := e.linkID(dev, pForeign, "uses_part")
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesShown: []string{lF}, UsesKeep: nil}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesShown: []string{lF}, UsesKeep: []string{lF},
		UsesQty: map[string]string{lF: "99"}, UsesQtyOrig: map[string]string{lF: "3"}}); err != nil {
		t.Fatal(err)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::text FROM asset_links WHERE id=$1::uuid`, lF).Scan(&qty))
	if qty != "3.000" {
		t.Errorf("unsichtbare Zeile verändert oder entfernt: %q", qty)
	}
	// Sicht: Name, Nummer und Bestand nur mit Sicht
	set, err := e.h.loadAssetLinks(ra, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Uses) != 2 {
		t.Fatalf("Zeilen: %d, erwartet 2", len(set.Uses))
	}
	for _, u := range set.Uses {
		switch u.ID {
		case l:
			if !u.Other.Visible || u.Other.Name == "" || u.Qty != "4" || !u.Other.Low || u.Other.Stock != "2" {
				t.Errorf("sichtbare Zeile: %+v", u)
			}
		case lF:
			if u.Other.Visible || u.Other.Name != "" || u.Other.Number != "" || u.Other.Stock != "" || u.Other.ID != "" {
				t.Errorf("unsichtbare Zeile zeigt etwas: %+v", u.Other)
			}
		}
	}

	// fremde Link-ID (Zeile eines anderen Geräts) wird abgelehnt bzw. nicht angefasst
	if _, err := e.h.saveAssetLinks(adm, devB, assetLinkInput{UsesAdd: pOwn, UsesAddQty: "7"}); err != nil {
		t.Fatal(err)
	}
	lB := e.linkID(devB, pOwn, "uses_part")
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesShown: []string{lB}, UsesKeep: []string{lB}, UsesQty: map[string]string{lB: "1"}}); alStatus(err) != 409 {
		t.Errorf("fremde Link-ID (ändern): %v", err)
	}
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesShown: []string{lB}}); err != nil {
		t.Errorf("fremde Link-ID (entfernen): %v", err)
	}
	if e.linkID(devB, pOwn, "uses_part") == "" {
		t.Error("Zeile eines anderen Geräts entfernt")
	}

	// Rückrichtung „Verwendet in“: nur sichtbare Geräte, sonst Anzahl
	rows, foreign := e.h.partUsedIn(ra, pOwn)
	if len(rows) != 1 || rows[0].ID != dev || rows[0].Qty != "4" || foreign != 1 {
		t.Errorf("Verwendet in: %+v, fremd %d", rows, foreign)
	}
	if rows, foreign = e.h.partUsedIn(adm, pOwn); len(rows) != 2 || foreign != 0 {
		t.Errorf("Verwendet in (Administrator): %+v, fremd %d", rows, foreign)
	}

	// entfernen (sichtbar): Zeile weg, Historie mit Kennung des Teils
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{UsesShown: []string{l}}); err != nil {
		t.Fatal(err)
	}
	if e.linkID(dev, pOwn, "uses_part") != "" {
		t.Error("Zeile nicht entfernt")
	}
	// Teil löschen schreibt Historie am Gerät und räumt die Zeilen auf
	e.exec(`DELETE FROM spare_parts WHERE id = $1::uuid`, pForeign)
	if n := e.count(`SELECT count(*) FROM asset_links WHERE to_id = $1::uuid`, pForeign); n != 0 {
		t.Errorf("nach dem Löschen des Teils noch %d Zeilen", n)
	}
	if old, _, n := e.history(dev, "link_uses_part"); n < 1 || old == "" {
		t.Errorf("Historie nach dem Löschen: n=%d old=%q", n, old)
	}
}

// Runde 2: ein Teil, das beim Öffnen unsichtbar war und beim Speichern sichtbar ist, wird nicht als abgewählt
// gelöscht (die Vorlage nimmt unsichtbare Zeilen nicht in uses_shown auf); ein Schreibversuch ohne Stand beim
// Öffnen gilt als veraltet.
func TestAssetLinksUsesShownAndOrigRequired(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA := e.dept("ALA ")
	dev := e.asset("AL Schlauch ", "hose", dA, "")
	adm := e.alActor("adm", "")
	admID := getUser(adm).ID
	pOwn := e.part("Dichtung ", "", admID, 10, 0)
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{UsesAdd: pOwn, UsesAddQty: "3", UsesAddPos: "A"}); err != nil {
		t.Fatal(err)
	}
	l := e.linkID(dev, pOwn, "uses_part")
	// Formular ohne die damals unsichtbare Zeile: uses_shown leer, keep leer -> bleibt
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{}); err != nil {
		t.Fatal(err)
	}
	if e.linkID(dev, pOwn, "uses_part") != l {
		t.Fatal("Zeile ohne uses_shown wurde gelöscht")
	}
	// neuer Wert ohne Stand beim Öffnen: Konflikt, nichts geändert
	_, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{UsesShown: []string{l}, UsesKeep: []string{l},
		UsesQty: map[string]string{l: "9"}, UsesPos: map[string]string{l: "B"}})
	if alStatus(err) != 409 || !strings.Contains(err.Error(), "Inzwischen geändert") {
		t.Fatalf("ohne orig: %v", err)
	}
	var qty, pos string
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::text, position FROM asset_links WHERE id=$1::uuid`, l).Scan(&qty, &pos))
	if qty != "3.000" || pos != "A" {
		t.Errorf("überschrieben: %q %q", qty, pos)
	}
}