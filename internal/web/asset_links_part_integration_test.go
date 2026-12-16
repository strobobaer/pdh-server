//go:build integration

// Anlagen am Ersatzteil wählen (Teileseite, Karte „Verwendet in“), Menge freiwillig (0.82.133).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'PartUsedIn|AssetLinksQty' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func (e *assetLinkEnv) qtyOf(link string) (qty *string, pos string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT qty::text, position FROM asset_links WHERE id = $1::uuid`, link).Scan(&qty, &pos))
	return
}

// Die Menge ist freiwillig: leer = NULL, null und negativ bleiben abgelehnt, andere Rollen ohne Menge.
func TestAssetLinksQtyOptionalCheck(t *testing.T) {
	e := newAssetLinkEnv(t)
	dev := e.asset("AQ Dev ", "hose", "", "")
	tgt := e.asset("AQ Tgt ", "plant", "", "")
	ins := func(role string, qty any) error {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, qty)
			VALUES ('infrastructure', $1::uuid, $2, pdh_uuid_v7(), $3, $4::numeric)`, dev, map[bool]string{true: "spare_part", false: "infrastructure"}[role == "uses_part"], role, qty)
		return err
	}
	if err := ins("uses_part", nil); err != nil {
		t.Errorf("uses_part ohne Menge sollte gehen: %v", err)
	}
	if err := ins("uses_part", 0); err == nil {
		t.Error("uses_part mit Menge 0 sollte scheitern")
	}
	if err := ins("uses_part", "-1"); err == nil {
		t.Error("uses_part mit negativer Menge sollte scheitern")
	}
	_ = tgt
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, qty)
		VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'supplies', 2)`, dev, tgt); err == nil {
		t.Error("Menge bei supplies sollte scheitern")
	}
}

// Mehrere Anlagen auf einmal, Menge leer = NULL, Menge leer <-> Zahl auf beiden Seiten, Historie.
func TestPartUsedInMultiAndQty(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA := e.dept("PUA ")
	d1 := e.asset("PU Eins ", "hose", dA, "")
	d2 := e.asset("PU Zwei ", "hose", dA, "")
	d3 := e.asset("PU Drei ", "hose", dA, "")
	adm := e.alActor("adm", "")
	part := e.part("PU Teil ", "", getUser(adm).ID, 5, 0)
	ra := e.alActor("pua", dA)
	e.grant(getUser(ra).ID, "inventory.view", dA, true)
	e.warm()

	changed, notes, err := e.h.savePartUses(ra, part, partUsesInput{Adds: []partUsesAdd{
		{d1, "1", "oben"}, {d2, "", ""}, {d3, "2,5", ""}, {d1, "9", ""}}}) // d1 doppelt: Hinweis, kein Fehler
	if err != nil || !changed {
		t.Fatalf("mehrere Anlagen: changed=%v err=%v", changed, err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "schon eingetragen") {
		t.Errorf("Hinweis zur doppelten Anlage: %v", notes)
	}
	l1, l2, l3 := e.linkID(d1, part, "uses_part"), e.linkID(d2, part, "uses_part"), e.linkID(d3, part, "uses_part")
	if l1 == "" || l2 == "" || l3 == "" {
		t.Fatalf("Zeilen fehlen: %q %q %q", l1, l2, l3)
	}
	if q, p := e.qtyOf(l1); q == nil || *q != "1.000" || p != "oben" {
		t.Errorf("d1: %v %q", q, p)
	}
	if q, _ := e.qtyOf(l2); q != nil {
		t.Errorf("d2 sollte ohne Menge (NULL) sein, war %v", *q)
	}
	if q, _ := e.qtyOf(l3); q == nil || *q != "2.500" {
		t.Errorf("d3: %v", q)
	}
	if _, nv, n := e.history(d2, "link_uses_part"); n != 1 || nv != part {
		t.Errorf("Historie d2: n=%d new=%q", n, nv)
	}
	// schon eingetragen: noch einmal wählen gibt nur einen Hinweis
	if c, notes, err := e.h.savePartUses(ra, part, partUsesInput{Adds: []partUsesAdd{{d2, "4", ""}}}); err != nil || c || len(notes) != 1 {
		t.Errorf("schon eingetragen: changed=%v notes=%v err=%v", c, notes, err)
	}

	// Anzeige: leere Menge bleibt leer
	rows, _ := e.h.partUsedIn(ra, part)
	if len(rows) != 3 {
		t.Fatalf("Verwendet in: %d Zeilen", len(rows))
	}
	for _, x := range rows {
		if !x.CanEdit || x.LinkID == "" {
			t.Errorf("Zeile %s: CanEdit=%v LinkID=%q", x.Name, x.CanEdit, x.LinkID)
		}
		if x.ID == d2 && x.Qty != "" {
			t.Errorf("leere Menge angezeigt als %q", x.Qty)
		}
	}
	set, err := e.h.loadAssetLinks(ra, d2)
	if err != nil || len(set.Uses) != 1 || set.Uses[0].Qty != "" {
		t.Errorf("Anlagenseite d2: %+v %v", set.Uses, err)
	}

	// Teileseite: leer -> Zahl, Zahl -> leer (Stand beim Öffnen wird mitgeschickt)
	form := func(l, q, qo string) partUsesInput {
		return partUsesInput{Shown: []string{l}, Keep: []string{l},
			Qty: map[string]string{l: q}, QtyOrig: map[string]string{l: qo}, Pos: map[string]string{}, PosOrig: map[string]string{}}
	}
	if _, _, err := e.h.savePartUses(ra, part, form(l2, "3", "")); err != nil {
		t.Fatal(err)
	}
	if q, _ := e.qtyOf(l2); q == nil || *q != "3.000" {
		t.Errorf("leer -> 3: %v", q)
	}
	if _, _, err := e.h.savePartUses(ra, part, form(l2, "", "3")); err != nil {
		t.Fatal(err)
	}
	if q, _ := e.qtyOf(l2); q != nil {
		t.Errorf("3 -> leer: %v", *q)
	}
	if old, nv, n := e.history(d2, "link_uses_qty"); n != 2 || old != "3.000" || nv != "" {
		t.Errorf("Historie Menge: n=%d old=%q new=%q", n, old, nv)
	}
	// veralteter Stand: Formular meinte „leer“, in der Datenbank steht 4 -> 409, nichts überschrieben
	e.exec(`UPDATE asset_links SET qty = 4 WHERE id = $1::uuid`, l2)
	if _, _, err := e.h.savePartUses(ra, part, form(l2, "7", "")); alStatus(err) != 409 {
		t.Errorf("veraltet (leer erwartet): %v", err)
	}
	if q, _ := e.qtyOf(l2); q == nil || *q != "4.000" {
		t.Errorf("veraltetes Formular überschrieb: %v", q)
	}
	// dasselbe von der Anlagenseite: leer <-> Zahl und leer = gleich leer
	e.exec(`UPDATE asset_links SET qty = NULL WHERE id = $1::uuid`, l2)
	ai := assetLinkInput{UsesShown: []string{l2}, UsesKeep: []string{l2},
		UsesQty: map[string]string{l2: "6"}, UsesQtyOrig: map[string]string{l2: ""}}
	if _, err := e.h.saveAssetLinks(ra, d2, ai); err != nil {
		t.Fatal(err)
	}
	if q, _ := e.qtyOf(l2); q == nil || *q != "6.000" {
		t.Errorf("Anlagenseite leer -> 6: %v", q)
	}
	ai.UsesQty[l2], ai.UsesQtyOrig[l2] = "", "6"
	if _, err := e.h.saveAssetLinks(ra, d2, ai); err != nil {
		t.Fatal(err)
	}
	if q, _ := e.qtyOf(l2); q != nil {
		t.Errorf("Anlagenseite 6 -> leer: %v", *q)
	}
	// neue Zeile an der Anlagenseite ohne Menge
	d4 := e.asset("PU Vier ", "hose", dA, "")
	if _, err := e.h.saveAssetLinks(ra, d4, assetLinkInput{UsesAdd: part, UsesAddQty: ""}); err != nil {
		t.Fatalf("neue Zeile ohne Menge: %v", err)
	}
	if q, _ := e.qtyOf(e.linkID(d4, part, "uses_part")); q != nil {
		t.Errorf("Anlagenseite neue Zeile ohne Menge: %v", *q)
	}
	for _, q := range []string{"0", "-1", "abc", "1,2345"} {
		if _, err := e.h.saveAssetLinks(ra, d4, assetLinkInput{UsesAdd: part, UsesAddQty: q}); alStatus(err) != 400 {
			t.Errorf("Menge %q: %v", q, err)
		}
	}

	// entfernen von der Teileseite
	if _, _, err := e.h.savePartUses(ra, part, partUsesInput{Shown: []string{l1}}); err != nil {
		t.Fatal(err)
	}
	if e.linkID(d1, part, "uses_part") != "" {
		t.Error("Zeile nicht entfernt")
	}
	if old, _, n := e.history(d1, "link_uses_part"); n != 2 || old != part {
		t.Errorf("Historie d1: n=%d old=%q", n, old)
	}
}

// Ohne infrastructure.edit an einer Anlage wird nichts gespeichert; fremde Geräte bleiben unberührt.
func TestPartUsedInRightsAndForeign(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA, dB := e.dept("PRA "), e.dept("PRB ")
	devA := e.asset("PR A ", "hose", dA, "")
	devB := e.asset("PR B ", "hose", dB, "")
	adm := e.alActor("adm", "")
	part := e.part("PR Teil ", "", getUser(adm).ID, 5, 0)
	ra := e.alActor("pra", dA)
	e.grant(getUser(ra).ID, "inventory.view", dA, true)
	e.warm()

	// Anlage in B ohne Recht: abgelehnt, auch die erlaubte Anlage in A wird nicht gespeichert
	_, _, err := e.h.savePartUses(ra, part, partUsesInput{Adds: []partUsesAdd{{devA, "1", ""}, {devB, "1", ""}}})
	if st := alStatus(err); st != 403 && st != 404 {
		t.Errorf("Anlage ohne Recht: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE to_id = $1::uuid AND role = 'uses_part'`, part); n != 0 {
		t.Errorf("trotz Ablehnung %d Zeilen gespeichert", n)
	}
	// Person darf die Anlage nur ansehen: 403 mit dem Namen, nichts gespeichert
	vuid := e.user("prv", "viewer", false)
	e.grant(vuid, "infrastructure.view", dA, true)
	e.grant(vuid, "inventory.view", dA, true)
	e.warm()
	rv := withUser(httptest.NewRequest("POST", "/x", nil), &users.User{ID: vuid, Role: users.Role("viewer")})
	_, _, err = e.h.savePartUses(rv, part, partUsesInput{Adds: []partUsesAdd{{devA, "1", ""}}})
	if alStatus(err) != 403 || !strings.Contains(err.Error(), "PR A ") {
		t.Errorf("nur Ansicht: %v", err)
	}
	// fremdes Gerät (nicht sichtbar) mit Zeile bleibt, auch wenn das Formular es als entfernt schickt
	if _, err := e.h.saveAssetLinks(adm, devB, assetLinkInput{UsesAdd: part, UsesAddQty: "3"}); err != nil {
		t.Fatal(err)
	}
	lB := e.linkID(devB, part, "uses_part")
	if _, _, err := e.h.savePartUses(ra, part, partUsesInput{Shown: []string{lB}}); err != nil {
		t.Fatalf("fremde Zeile: %v", err)
	}
	if e.linkID(devB, part, "uses_part") == "" {
		t.Error("Zeile eines fremden Geräts entfernt")
	}
	// Teil ohne Sicht: 404
	pHidden := e.part("PR Fremd ", e.asset("PR X ", "plant", dB, ""), getUser(adm).ID, 1, 0)
	if _, _, err := e.h.savePartUses(ra, pHidden, partUsesInput{Adds: []partUsesAdd{{devA, "1", ""}}}); alStatus(err) != 404 {
		t.Errorf("Teil ohne Sicht: %v", err)
	}
}

// Das Formular der Teileseite: ein vorbelegtes Feld (1) wird mit 1 gespeichert, ausdrücklich leer ohne Menge.
func TestPartUsedInWebDefaultQty(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA := e.dept("PWA ")
	d1 := e.asset("PW Eins ", "hose", dA, "")
	d2 := e.asset("PW Zwei ", "hose", dA, "")
	adm := e.alActor("adm", "")
	part := e.part("PW Teil ", "", getUser(adm).ID, 5, 0)
	ra := e.alActor("pwa", dA)
	e.grant(getUser(ra).ID, "inventory.view", dA, true)
	e.warm()

	rt := chi.NewRouter()
	rt.Post("/inventory/{id}/used-in", e.h.PartUsedInSaveWeb)
	post := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/inventory/"+part+"/used-in", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, withUser(req, getUser(ra)))
		return rec
	}
	rec := post(url.Values{"add_infra": {d1, d2}, "add_qty": {"1", ""}, "add_pos": {"", ""}})
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || strings.Contains(loc, "err=") || !strings.Contains(loc, "tab=usage") {
		t.Fatalf("HTTP %d %q", rec.Code, loc)
	}
	if q, _ := e.qtyOf(e.linkID(d1, part, "uses_part")); q == nil || *q != "1.000" {
		t.Errorf("vorbelegte 1: %v", q)
	}
	if q, _ := e.qtyOf(e.linkID(d2, part, "uses_part")); q != nil {
		t.Errorf("ausdrücklich leer: %v", *q)
	}
	// Fehler: nie Wortlaut der Datenbank, Reiter bleibt offen
	rec = post(url.Values{"add_infra": {"kein-uuid"}, "add_qty": {"1"}, "add_pos": {""}})
	loc, _ = url.QueryUnescape(rec.Header().Get("Location"))
	if !strings.Contains(loc, "err=") || !strings.Contains(loc, "tab=usage") || strings.Contains(strings.ToLower(loc), "sqlstate") {
		t.Errorf("Fehlerweiterleitung: %q", loc)
	}
}

// Eine Anlage im Bau ist für Nicht-Mitglieder gesperrt: 403 mit dem Bau-Hinweis, nichts gespeichert.
func TestPartUsedInConstructionLocked(t *testing.T) {
	e := newB5Env(t)
	x := e.user("pux"+e.sfx, "b5o"+e.sfx, false)
	for _, p := range []string{"infrastructure.view", "infrastructure.edit", "inventory.view"} {
		e.grant(x, p, "", true)
	}
	e.build()
	e.warm()
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, stock_qty, min_qty, created_by) VALUES ($1, $2, 'Stück', 1, 0, $3::uuid) RETURNING id::text`,
		"PUB"+e.sfx, "PU Bau"+e.sfx, x)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM asset_links WHERE to_id = $1::uuid`, part)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
	})
	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), cpSecret, 1), jwtSecret: cpSecret}
	h.construction = &constructionCache{load: h.loadConstructionSnapshot}
	h.assetGuardHook = func(*http.Request, string, string) bool { return true } // sichtbar, damit die Bau-Sperre greift (sonst 404)
	req := withUser(httptest.NewRequest("POST", "/x", nil), &users.User{ID: x, Role: users.Role("b5o" + e.sfx)})
	_, _, err := h.savePartUses(req, part, partUsesInput{Adds: []partUsesAdd{{e.presse, "1", ""}}})
	if alStatus(err) != 403 {
		t.Fatalf("Anlage im Bau: %v", err)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM asset_links WHERE to_id = $1::uuid`, part).Scan(&n))
	if n != 0 {
		t.Errorf("%d Zeilen trotz Sperre", n)
	}
}
