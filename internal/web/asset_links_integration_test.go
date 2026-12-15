//go:build integration

// Verknüpfungen zwischen Geräten (asset_links): Tabelle, Löschauslöser, Feldsätze.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AssetLinks ./internal/web/
package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
)

// assetLinkEnv: Umgebung der Verknüpfungs-Tests (Aufgaben 4 bis 7 erweitern den Router).
type assetLinkEnv struct {
	*atEnv
	h      *Handler
	router chi.Router
}

func newAssetLinkEnv(t *testing.T) *assetLinkEnv {
	t.Helper()
	e := newATEnv(t)
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	return &assetLinkEnv{atEnv: e, h: h, router: chi.NewRouter()}
}

// asset legt eine Anlage mit Typ an; Aufräumen löscht sie samt Verknüpfungen.
func (e *assetLinkEnv) asset(name, typ, dept, parent string) string {
	e.t.Helper()
	i := e.id(`INSERT INTO infrastructure (name, type, department_id, parent_id)
		VALUES ($1, $2::infra_type, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid) RETURNING id::text`,
		name+e.sfx, typ, dept, parent)
	e.t.Cleanup(func() {
		bg := e.ctx
		_, _ = e.pool.Exec(bg, `DELETE FROM asset_links WHERE from_id = $1::uuid OR to_id = $1::uuid`, i)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = $1::uuid`, i)
		_, _ = e.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, i)
	})
	return i
}

func (e *assetLinkEnv) link(from, to, role string) error {
	_, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role)
		VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, $3)`, from, to, role)
	return err
}

func (e *assetLinkEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *assetLinkEnv) history(ref, field string) (old, newv string, n int) {
	e.t.Helper()
	n = e.count(`SELECT count(*) FROM record_history WHERE ref_type='infrastructure' AND ref_id=$1::uuid AND field_name=$2`, ref, field)
	if n > 0 {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(old_value,''), COALESCE(new_value,'') FROM record_history
			WHERE ref_type='infrastructure' AND ref_id=$1::uuid AND field_name=$2 ORDER BY created_at DESC LIMIT 1`, ref, field).Scan(&old, &newv))
	}
	return
}

func TestAssetLinksMigrationIntegration(t *testing.T) {
	e := newAssetLinkEnv(t)

	// Enum: alle acht neuen Werte da
	var enum []string
	e.must(e.pool.QueryRow(e.ctx, `SELECT array_agg(v::text) FROM unnest(enum_range(NULL::infra_type)) v`).Scan(&enum))
	for _, w := range []string{"group", "vehicle", "trailer", "pressure_device", "hydraulic_unit", "hose", "building_part", "building_system"} {
		found := false
		for _, v := range enum {
			if v == w {
				found = true
			}
		}
		if !found {
			t.Errorf("Enum-Wert %s fehlt", w)
		}
	}

	a := e.asset("AL Stapler ", "vehicle", "", "")
	h1 := e.asset("AL Halle1 ", "building", "", "")
	h2 := e.asset("AL Halle2 ", "building", "", "")

	if err := e.link(a, h1, "located_at"); err != nil {
		t.Fatalf("Standort: %v", err)
	}
	if err := e.link(a, h2, "located_at"); err == nil {
		t.Error("zweiter Standort sollte an der Eindeutigkeit scheitern")
	}
	if err := e.link(a, a, "part_of"); err == nil {
		t.Error("Selbstbezug sollte scheitern")
	}
	if err := e.link(a, h2, "xyz"); err == nil {
		t.Error("unbekannte Rolle sollte scheitern")
	}
	if err := e.link(a, h1, "part_of"); err != nil {
		t.Fatalf("part_of h1: %v", err)
	}
	if err := e.link(a, h2, "part_of"); err != nil {
		t.Fatalf("part_of h2: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND role='part_of'`, a); n != 2 {
		t.Errorf("part_of: %d Zeilen, erwartet 2", n)
	}
	// Menge: nur bei uses_part und dann > 0
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, qty)
		VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'supplies', 1)`, a, h2); err == nil {
		t.Error("Menge bei supplies sollte scheitern")
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, qty)
		VALUES ('infrastructure', $1::uuid, 'spare_part', pdh_uuid_v7(), 'uses_part', 0)`, a); err == nil {
		t.Error("uses_part mit Menge 0 sollte scheitern")
	}

	// Ziel gelöscht: Verknüpfungen weg, Historie am Gerät
	e.exec(`DELETE FROM infrastructure WHERE id=$1::uuid`, h1)
	if n := e.count(`SELECT count(*) FROM asset_links WHERE to_id=$1::uuid OR from_id=$1::uuid`, h1); n != 0 {
		t.Errorf("nach dem Löschen noch %d Verknüpfungen", n)
	}
	if old, nv, n := e.history(a, "link_located_at"); n != 1 || old != h1 || nv != "" {
		t.Errorf("Historie link_located_at: n=%d old=%q new=%q", n, old, nv)
	}
	if old, _, n := e.history(a, "link_part_of"); n != 1 || old != h1 {
		t.Errorf("Historie link_part_of: n=%d old=%q", n, old)
	}
	// Gerät gelöscht: Historie an der Gegenseite
	e.exec(`DELETE FROM infrastructure WHERE id=$1::uuid`, a)
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid`, a); n != 0 {
		t.Errorf("Verknüpfungen des gelöschten Geräts: %d", n)
	}
	if old, _, n := e.history(h2, "linked_part_of"); n != 1 || old != a {
		t.Errorf("Historie linked_part_of: n=%d old=%q", n, old)
	}

	// Feldsätze
	for name, am := range map[string]string{"Fahrzeug": "vehicle", "Druckgerät": "pressure_device", "Schlauchleitung": "hose", "Brandmeldeanlage": ""} {
		var got string
		if err := e.pool.QueryRow(e.ctx, `SELECT auto_match FROM field_sets WHERE module='infrastructure' AND name=$1 AND active`, name).Scan(&got); err != nil {
			t.Errorf("Feldsatz %s: %v", name, err)
		} else if got != am {
			t.Errorf("Feldsatz %s: auto_match %q, erwartet %q", name, got, am)
		}
	}
	if n := e.count(`SELECT count(*) FROM field_defs d JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.name='Schlauchleitung' AND s.active`); n != 12 {
		t.Errorf("Schlauchleitung: %d Felder, erwartet 12 (4 + 8)", n)
	}
	if n := e.count(`SELECT count(*) FROM field_options o JOIN field_defs d ON d.id=o.field_id JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.name='Schlauchleitung' AND d.name='Anschluss A Bauform'`); n != 11 {
		t.Errorf("Anschluss A Bauform: %d Werte, erwartet 11", n)
	}
	// Wächter: Materialangaben gehören in den Lagerstamm
	if n := e.count(`SELECT count(*) FROM field_defs d JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.name='Schlauchleitung' AND d.name IN ('Nennweite','Länge','Betriebsdruck','Medium')`); n != 0 {
		t.Errorf("Schlauchleitung bringt %d Materialfelder mit", n)
	}

	// Doppel-Schutz: Feldsatz-Teil noch einmal ausführen
	raw, err := os.ReadFile("../../migrations/266_asset_links.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)-- feldsaetze:begin(.*)-- feldsaetze:end`).FindStringSubmatch(string(raw))
	if m == nil {
		t.Fatal("Markierungen feldsaetze:begin/end fehlen")
	}
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, `UPDATE field_sets SET active=false WHERE module='infrastructure' AND name='Fahrzeug' AND active`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(e.ctx, `INSERT INTO field_sets (module, name) VALUES ('infrastructure', 'fahrzeug')`); err != nil {
		t.Fatal(err)
	}
	var before int
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_defs`).Scan(&before)
	if _, err := tx.Exec(e.ctx, strings.TrimSpace(m[1])); err != nil {
		t.Fatalf("Feldsatz-Teil wiederholt: %v", err)
	}
	var after, sets, fahrzeugDefs int
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_defs`).Scan(&after)
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_sets WHERE module='infrastructure' AND active AND lower(name)='fahrzeug'`).Scan(&sets)
	_ = tx.QueryRow(e.ctx, `SELECT count(*) FROM field_defs d JOIN field_sets s ON s.id=d.field_set_id
		WHERE s.module='infrastructure' AND s.active AND lower(s.name)='fahrzeug'`).Scan(&fahrzeugDefs)
	if after != before {
		t.Errorf("Wiederholung legte %d Felder an", after-before)
	}
	if sets != 1 || fahrzeugDefs != 0 {
		t.Errorf("Fahrzeug: %d Sätze, %d Felder (erwartet 1 und 0)", sets, fahrzeugDefs)
	}
}

// ── Aufgabe 5: Laden und Speichern ──

// alActor: Benutzer mit infrastructure.view/edit nur in der Abteilung dept (ohne: Administrator).
func (e *assetLinkEnv) alActor(name, dept string) *http.Request {
	e.t.Helper()
	if dept == "" {
		uid := e.user(name, "admin", false)
		e.warm()
		return withUser(httptest.NewRequest("POST", "/x", nil), &users.User{ID: uid, Role: users.Role("admin")})
	}
	uid := e.user(name, "viewer", false)
	for _, p := range []string{"infrastructure.view", "infrastructure.edit"} {
		e.grant(uid, p, dept, true)
	}
	e.warm()
	return withUser(httptest.NewRequest("POST", "/x", nil), &users.User{ID: uid, Role: users.Role("viewer")})
}

func (e *assetLinkEnv) linkID(from, to, role string) string {
	e.t.Helper()
	var s string
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid AND role=$3`, from, to, role).Scan(&s)
	return s
}

func alStatus(err error) int {
	var ae *assetLinkError
	if errors.As(err, &ae) {
		return ae.Status
	}
	if err != nil {
		return -1
	}
	return 0
}

func TestAssetLinksSaveRights(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA, dB := e.dept("ALA "), e.dept("ALB ")
	stapler := e.asset("AL S1 ", "vehicle", dA, "")
	hA := e.asset("AL HA ", "building", dA, "")
	hB := e.asset("AL HB ", "building", dB, "")
	ra := e.alActor("ala", dA)
	if _, err := e.h.saveAssetLinks(ra, stapler, assetLinkInput{LocatedAt: hA}); err != nil {
		t.Fatalf("Standort A: %v", err)
	}
	// Standort in B: 403 Ziel
	st2 := e.asset("AL S2 ", "vehicle", dA, "")
	if _, err := e.h.saveAssetLinks(ra, st2, assetLinkInput{LocatedAt: hB}); alStatus(err) != 403 || !strings.Contains(err.Error(), "Keine Berechtigung für das Ziel") {
		t.Errorf("Standort B: %v", err)
	}
	// ohne Recht am Gerät (Stapler in B)
	stB := e.asset("AL S3 ", "vehicle", dB, "")
	if _, err := e.h.saveAssetLinks(ra, stB, assetLinkInput{LocatedAt: hA}); alStatus(err) != 403 || !strings.Contains(err.Error(), "diese Anlage zu bearbeiten") {
		t.Errorf("ohne Recht: %v", err)
	}
	// Historie an beiden Enden, nur Kennungen
	if _, nv, n := e.history(stapler, "link_located_at"); n != 1 || nv != hA {
		t.Errorf("Historie am Gerät: n=%d new=%q", n, nv)
	}
	if _, nv, n := e.history(hA, "linked_located_at"); n != 1 || nv != stapler {
		t.Errorf("Historie am Ziel: n=%d new=%q", n, nv)
	}
}

func TestAssetLinksForeignKept(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA, dB := e.dept("ALA "), e.dept("ALB ")
	dev := e.asset("AL Druck ", "pressure_device", dA, "")
	hB := e.asset("AL HB ", "building", dB, "")
	hA := e.asset("AL HA ", "building", dA, "")
	mA := e.asset("AL MA ", "plant", dA, "")
	mB := e.asset("AL MB ", "plant", dB, "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: hB, PartOfAdd: mB}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: hB, LocatedAtFrom: hB, SuppliesAdd: mB}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: hB, LocatedAtFrom: hB, PartOfAdd: hA}); err != nil {
		t.Fatal(err)
	}
	ra := e.alActor("ala", dA)
	set, err := e.h.loadAssetLinks(ra, dev)
	if err != nil {
		t.Fatal(err)
	}
	if set.LocatedAt == nil || set.LocatedAt.Other.Visible || set.LocatedAt.Other.Name != "" || set.LocatedAt.Other.ID != hB {
		t.Fatalf("Standort sollte unsichtbar sein: %+v", set.LocatedAt)
	}
	lPart := e.linkID(dev, mB, "part_of")
	lSup := e.linkID(dev, mB, "supplies")
	// speichern anderer Dinge: Standort bleibt
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{LocatedAt: hB, LocatedAtFrom: hB, PartOfAdd: mA}); err != nil {
		t.Fatalf("Speichern: %v", err)
	}
	if e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid AND role='located_at'`, dev, hB) != 1 {
		t.Error("Standort B verändert")
	}
	// (a) gefälscht
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{LocatedAt: hA, LocatedAtFrom: hB}); alStatus(err) != 403 {
		t.Errorf("(a) erwartet 403, war %v", err)
	}
	if e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid AND role='located_at'`, dev, hB) != 1 {
		t.Error("(a) Standort B weg")
	}
	// (b) und (c)
	if _, err := e.h.saveAssetLinks(ra, dev, assetLinkInput{LocatedAt: hB, LocatedAtFrom: hB, PartOfShown: []string{lPart}, SuppliesShown: []string{lSup}}); err != nil {
		t.Fatal(err)
	}
	if e.linkID(dev, mB, "part_of") != lPart || e.linkID(dev, mB, "supplies") != lSup {
		t.Error("unsichtbare Zeilen wurden gelöscht")
	}
}

func TestAssetLinksForeignLinkID(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA, dB := e.dept("ALA "), e.dept("ALB ")
	x := e.asset("AL X ", "vehicle", dA, "")
	y := e.asset("AL Y ", "vehicle", dB, "")
	mA := e.asset("AL MA ", "plant", dA, "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, y, assetLinkInput{PartOfAdd: mA, PartOfAddPos: "alt"}); err != nil {
		t.Fatal(err)
	}
	l := e.linkID(y, mA, "part_of")
	ra := e.alActor("ala", dA)
	in := assetLinkInput{PartOfShown: []string{l}, PartOfKeep: []string{l}, PartOfPos: map[string]string{l: "neu"}, PartOfPosOrig: map[string]string{l: "alt"}}
	if _, err := e.h.saveAssetLinks(ra, x, in); err != nil {
		t.Fatal(err)
	}
	in = assetLinkInput{PartOfShown: []string{l}}
	if _, err := e.h.saveAssetLinks(ra, x, in); err != nil {
		t.Fatal(err)
	}
	var pos string
	e.must(e.pool.QueryRow(e.ctx, `SELECT position FROM asset_links WHERE id=$1::uuid`, l).Scan(&pos))
	if pos != "alt" {
		t.Errorf("Position %q, erwartet alt", pos)
	}
}

func TestAssetLinksStale(t *testing.T) {
	e := newAssetLinkEnv(t)
	dev := e.asset("AL D ", "vehicle", "", "")
	h1 := e.asset("AL H1 ", "building", "", "")
	h2 := e.asset("AL H2 ", "building", "", "")
	m := e.asset("AL M ", "plant", "", "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h1}); err != nil {
		t.Fatal(err)
	}
	// veralteter Stand: Formular wurde mit leerem Standort geöffnet
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h2, LocatedAtFrom: ""}); alStatus(err) != 409 || !strings.Contains(err.Error(), "Inzwischen geändert") {
		t.Errorf("erwartet 409: %v", err)
	}
	if e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid`, dev, h2) != 0 {
		t.Error("trotz 409 gespeichert")
	}
	// andere Person fügt part_of hinzu, nicht angezeigt -> bleibt
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h1, LocatedAtFrom: h1, PartOfAdd: m}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h1, LocatedAtFrom: h1, PartOfShown: nil}); err != nil {
		t.Fatal(err)
	}
	if e.linkID(dev, m, "part_of") == "" {
		t.Error("neu hinzugekommene Zeile gelöscht")
	}
}

func TestAssetLinksInactiveTarget(t *testing.T) {
	e := newAssetLinkEnv(t)
	dev := e.asset("AL D ", "vehicle", "", "")
	h1 := e.asset("AL H1 ", "building", "", "")
	h2 := e.asset("AL H2 ", "building", "", "")
	m := e.asset("AL M ", "plant", "", "")
	off := e.asset("AL Off ", "plant", "", "")
	e.exec(`UPDATE infrastructure SET active=false WHERE id=$1::uuid`, off)
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{PartOfAdd: off}); alStatus(err) != 400 {
		t.Errorf("inaktives Ziel: %v", err)
	}
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h1, PartOfAdd: m}); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE infrastructure SET hidden_at=NOW() WHERE id=$1::uuid`, m)
	set, err := e.h.loadAssetLinks(adm, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.PartOf) != 0 {
		t.Errorf("ausgeblendetes Ziel angezeigt: %+v", set.PartOf)
	}
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h1, LocatedAtFrom: h1}); err != nil {
		t.Fatal(err)
	}
	if e.linkID(dev, m, "part_of") == "" {
		t.Error("part_of zu ausgeblendetem Ziel berührt")
	}
	// Standort inaktiv
	e.exec(`UPDATE infrastructure SET active=false WHERE id=$1::uuid`, h1)
	set, _ = e.h.loadAssetLinks(adm, dev)
	if set.LocatedAt == nil || !set.LocatedAt.Other.Inactive || !set.LocatedAt.Other.Visible {
		t.Fatalf("Standort sollte inaktiv geladen werden: %+v", set.LocatedAt)
	}
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: h2, LocatedAtFrom: h1}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND role='located_at'`, dev) != 1 ||
		e.linkID(dev, h2, "located_at") == "" {
		t.Error("Standort nicht ersetzt")
	}
	e.exec(`UPDATE infrastructure SET active=false WHERE id=$1::uuid`, h2)
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: "", LocatedAtFrom: h2}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND role='located_at'`, dev) != 0 {
		t.Error("Standort nicht geleert")
	}
}

func TestAssetLinksCycle(t *testing.T) {
	e := newAssetLinkEnv(t)
	a := e.asset("AL A ", "plant", "", "")
	b := e.asset("AL B ", "plant", "", "")
	c := e.asset("AL C ", "plant", "", "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, a, assetLinkInput{PartOfAdd: b}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.saveAssetLinks(adm, b, assetLinkInput{PartOfAdd: a}); alStatus(err) != 400 || !strings.Contains(err.Error(), "Kreis") {
		t.Errorf("Kreis: %v", err)
	}
	if _, err := e.h.saveAssetLinks(adm, a, assetLinkInput{PartOfAdd: a}); alStatus(err) != 400 {
		t.Errorf("Selbstbezug: %v", err)
	}
	// gleichzeitig A->C und C->A: genau eine Richtung wird gespeichert, die andere als Kreis abgelehnt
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
	rejected := 0
	for _, err := range errs {
		if err != nil {
			if alStatus(err) != 400 || !strings.Contains(err.Error(), "Kreis") {
				t.Errorf("unerwarteter Fehler: %v", err)
			}
			rejected++
		}
	}
	if rejected != 1 {
		t.Errorf("abgelehnt: %d, erwartet genau 1", rejected)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE role='part_of' AND ((from_id=$1::uuid AND to_id=$2::uuid) OR (from_id=$2::uuid AND to_id=$1::uuid))`, a, c); n != 1 {
		t.Errorf("Kreis über zwei Goroutinen: %d Zeilen, erwartet 1", n)
	}
}

func TestAssetLinksSuppliesOnlyPressure(t *testing.T) {
	e := newAssetLinkEnv(t)
	v := e.asset("AL V ", "vehicle", "", "")
	p := e.asset("AL P ", "pressure_device", "", "")
	m := e.asset("AL M ", "plant", "", "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, v, assetLinkInput{SuppliesAdd: m}); alStatus(err) != 400 {
		t.Errorf("Fahrzeug versorgt: %v", err)
	}
	if _, err := e.h.saveAssetLinks(adm, p, assetLinkInput{SuppliesAdd: m}); err != nil {
		t.Errorf("Druckgerät versorgt: %v", err)
	}
}

// post schickt das Formular „Standort und Zugehörigkeit“ über den Router; actor trägt den Benutzer.
func (e *assetLinkEnv) postLinks(actor *http.Request, id string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest("POST", "/infrastructure/"+id+"/links", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(actor.Context())
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestAssetLinksRouteIntegration(t *testing.T) {
	e := newAssetLinkEnv(t)
	e.router.Post("/infrastructure/{id}/links", e.h.InfraLinksWeb)
	e.router.Post("/infrastructure/{id}/copy", e.h.InfraCopyWeb)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	dA, dB := e.dept("ALA "), e.dept("ALB ")
	dev := e.asset("AL Stapler ", "vehicle", dA, "")
	hA := e.asset("AL HA ", "building", dA, "")
	mA := e.asset("AL MA ", "plant", dA, "")
	hB := e.asset("AL HB ", "building", dB, "")
	adm := e.alActor("adm", "")
	ra := e.alActor("ala", dA)

	// Standort setzen: 303 ohne err=, Zeile da
	rec := e.postLinks(adm, dev, url.Values{"located_at": {hA}, "located_at_from": {""}})
	if rec.Code != 303 || strings.Contains(rec.Header().Get("Location"), "err=") || !strings.Contains(rec.Header().Get("Location"), "tab=master") {
		t.Fatalf("Standort: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid AND role='located_at'`, dev, hA); n != 1 {
		t.Errorf("Standort: %d Zeilen", n)
	}
	// veraltetes located_at_from: Fehler, nichts geändert
	rec = e.postLinks(adm, dev, url.Values{"located_at": {mA}, "located_at_from": {""}})
	if loc := rec.Header().Get("Location"); rec.Code != 303 || !strings.Contains(loc, "err=") || !strings.Contains(loc, "Inzwischen") {
		t.Errorf("veraltet: %d %s", rec.Code, loc)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid`, dev, mA); n != 0 {
		t.Errorf("veraltet: trotzdem %d Zeilen", n)
	}
	// Ziel in anderer Abteilung für den Abteilungsbenutzer: Fehler
	rec = e.postLinks(ra, dev, url.Values{"located_at": {hB}, "located_at_from": {hA}})
	if loc := rec.Header().Get("Location"); rec.Code != 303 || !strings.Contains(loc, "err=") {
		t.Errorf("fremde Abteilung: %d %s", rec.Code, loc)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid AND to_id=$2::uuid`, dev, hB); n != 0 {
		t.Errorf("fremde Abteilung: %d Zeilen", n)
	}
	// Benutzer ohne Recht am Gerät (Gerät in B): Fehler
	devB := e.asset("AL StaplerB ", "vehicle", dB, "")
	rec = e.postLinks(ra, devB, url.Values{"located_at": {hA}, "located_at_from": {""}})
	if loc := rec.Header().Get("Location"); rec.Code != 303 || !strings.Contains(loc, "err=") {
		t.Errorf("ohne Recht: %d %s", rec.Code, loc)
	}
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid`, devB); n != 0 {
		t.Errorf("ohne Recht: %d Zeilen", n)
	}

	// Kopieren übernimmt keine Verknüpfungen
	if _, err := e.h.saveAssetLinks(adm, dev, assetLinkInput{LocatedAt: hA, LocatedAtFrom: hA, PartOfAdd: mA}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE name LIKE 'AL Kopie %' || $1`, e.sfx)
	})
	cp := httptest.NewRequest("POST", "/infrastructure/"+dev+"/copy", strings.NewReader(url.Values{"c_prefix": {"AL Kopie " + e.sfx}}.Encode()))
	cp.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cp = cp.WithContext(adm.Context())
	crec := httptest.NewRecorder()
	e.router.ServeHTTP(crec, cp)
	if crec.Code != 303 || strings.Contains(crec.Header().Get("Location"), "err=") {
		t.Fatalf("Kopie: %d %s", crec.Code, crec.Header().Get("Location"))
	}
	var copyID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM infrastructure WHERE name = $1`, "AL Kopie "+e.sfx).Scan(&copyID))
	if n := e.count(`SELECT count(*) FROM asset_links WHERE from_id=$1::uuid OR to_id=$1::uuid`, copyID); n != 0 {
		t.Errorf("Kopie hat %d Verknüpfungen", n)
	}
}
