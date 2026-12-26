//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/core/masterdata/
package masterdata

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/pkg/database"
)

func mdPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	p, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := database.RunMigrations(ctx, p, "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	return p
}

// mdTx: alles in einer Transaktion, die nie festgeschrieben wird.
func mdTx(t *testing.T, p *pgxpool.Pool) (pgx.Tx, func(string, ...any) string) {
	t.Helper()
	ctx := context.Background()
	tx, err := p.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	str := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := tx.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	return tx, str
}

func sfx() string { return strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "") }

func TestMergePartners(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, str := mdTx(t, p)
	s := sfx()
	user := str(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ($1::text, $1::text || '@x', 'x', 'M', 'D') RETURNING id::text`, "zz-md-"+s)
	a := str(`INSERT INTO business_partners (name, kind, phone) VALUES ($1, 'supplier', '0821-1') RETURNING id::text`, "ZZ Müller GmbH "+s)
	b := str(`INSERT INTO business_partners (name, kind, email) VALUES ($1, 'manufacturer', 'm@x') RETURNING id::text`, "ZZ Müller "+s)
	infra := str(`INSERT INTO infrastructure (name, type, manufacturer_id, supplier_id) VALUES ('ZZ-MD', (SELECT unnest(enum_range(NULL::infra_type)) LIMIT 1), $1, $1) RETURNING id::text`, a)
	part := str(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ($1, 'Teil', $2) RETURNING id::text`, "ZZMD"+s, user)
	str(`INSERT INTO spare_part_suppliers (part_id, partner_id, supplier_part_no) VALUES ($1, $2, 'A-1') RETURNING id::text`, part, a)
	str(`INSERT INTO spare_part_suppliers (part_id, partner_id, supplier_part_no) VALUES ($1, $2, 'B-1') RETURNING id::text`, part, b)
	str(`INSERT INTO business_partner_contacts (partner_id, name) VALUES ($1, 'Frau A') RETURNING id::text`, a)
	str(`INSERT INTO record_history (ref_type, ref_id, action, message) VALUES ('business_partner', $1, 'update', 'alt') RETURNING id::text`, a)

	pv, err := PreviewTx(ctx, tx, Partner, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Blockers) != 0 || pv.Total < 5 {
		t.Fatalf("Vorschau: %+v", pv)
	}
	doubled := 0
	for _, m := range pv.Moves {
		doubled += m.Doubled
	}
	if doubled != 1 {
		t.Fatalf("doppelte Bezugsquelle erwartet: %+v", pv.Moves)
	}
	res, err := MergeTx(ctx, tx, Partner, a, b, "Dublette", user, "Prüfer")
	if err != nil {
		t.Fatal(err)
	}
	if res.LogID == "" {
		t.Fatal("kein Protokoll")
	}
	var man, sup, manText string
	if err := tx.QueryRow(ctx, `SELECT manufacturer_id::text, supplier_id::text, manufacturer FROM infrastructure WHERE id = $1`, infra).Scan(&man, &sup, &manText); err != nil {
		t.Fatal(err)
	}
	if man != b || sup != b || manText != "ZZ Müller "+s {
		t.Fatalf("Anlage nicht umgehängt: %s %s %q", man, sup, manText)
	}
	var kind, phone string
	var active bool
	var merged *string
	if err := tx.QueryRow(ctx, `SELECT kind, phone FROM business_partners WHERE id = $1`, b).Scan(&kind, &phone); err != nil {
		t.Fatal(err)
	}
	if kind != "both" || phone != "0821-1" {
		t.Fatalf("Ziel nicht ergänzt: %s %s", kind, phone)
	}
	if err := tx.QueryRow(ctx, `SELECT active, merged_into_id::text FROM business_partners WHERE id = $1`, a).Scan(&active, &merged); err != nil {
		t.Fatal(err)
	}
	if active || merged == nil || *merged != b {
		t.Fatalf("Dublette nicht stillgelegt: %v %v", active, merged)
	}
	var n int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM spare_part_suppliers WHERE part_id = $1`, part).Scan(&n)
	if n != 1 {
		t.Fatalf("Bezugsquellen: %d, erwartet 1", n)
	}
	_ = tx.QueryRow(ctx, `SELECT jsonb_array_length(dropped) FROM master_data_merges WHERE id = $1`, res.LogID).Scan(&n)
	if n != 1 {
		t.Fatalf("weggefallene Zeile nicht im Protokoll: %d", n)
	}
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM business_partner_contacts WHERE partner_id = $1`, b).Scan(&n)
	if n != 1 {
		t.Fatal("Ansprechpartner nicht umgehängt")
	}
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'business_partner' AND ref_id = $1`, b).Scan(&n)
	if n < 2 {
		t.Fatal("Historie nicht umgehängt")
	}
	if _, err := tx.Exec(ctx, `SAVEPOINT g`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE business_partners SET active = true WHERE id = $1::uuid`, a); err == nil {
		t.Fatal("zusammengeführter Eintrag ließ sich wieder einschalten")
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT g`); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeTx(ctx, tx, Partner, a, b, "", user, ""); !errors.Is(err, ErrMerged) {
		t.Fatalf("zweites Zusammenführen: %v", err)
	}
	if _, err := MergeTx(ctx, tx, Partner, b, b, "", user, ""); !errors.Is(err, ErrSame) {
		t.Fatalf("gleicher Eintrag: %v", err)
	}
}

func TestMergePartnersBlocked(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, str := mdTx(t, p)
	s := sfx()
	a := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'supplier') RETURNING id::text`, "ZZ RV A "+s)
	b := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'supplier') RETURNING id::text`, "ZZ RV B "+s)
	str(`INSERT INTO framework_contracts (contract_no, title, supplier_id) VALUES ('RV-1', 'RV', $1) RETURNING id::text`, a)
	str(`INSERT INTO framework_contracts (contract_no, title, supplier_id) VALUES ('RV-1', 'RV', $1) RETURNING id::text`, b)
	if _, err := MergeTx(ctx, tx, Partner, a, b, "", "", ""); !errors.Is(err, ErrBlocked) {
		t.Fatalf("gleiche Vertragsnummer muss sperren: %v", err)
	}
}

func TestMergeCostCenters(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, str := mdTx(t, p)
	s := sfx()
	user := str(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ($1::text, $1::text || '@x', 'x', 'M', 'D') RETURNING id::text`, "zz-mdc-"+s)
	src := str(`INSERT INTO cost_centers (number, name, created_by, description) VALUES ($1, 'Fertigung', $2, 'alt') RETURNING id::text`, "Z1"+s[len(s)-8:], user)
	mid := str(`INSERT INTO cost_centers (number, name, created_by, parent_id) VALUES ($1, 'Linie', $2, $3) RETURNING id::text`, "Z2"+s[len(s)-8:], user, src)
	dst := str(`INSERT INTO cost_centers (number, name, created_by, parent_id) VALUES ($1, 'fertigung', $2, $3) RETURNING id::text`, "Z3"+s[len(s)-8:], user, mid)
	infra := str(`INSERT INTO infrastructure (name, type, cost_center_id) VALUES ('ZZ-MDC', (SELECT unnest(enum_range(NULL::infra_type)) LIMIT 1), $1) RETURNING id::text`, src)
	// mehrere Ebenen unter der Dublette: erst direkt umhängen
	if _, err := MergeTx(ctx, tx, CostCenter, src, dst, "", user, "Prüfer"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("zwei Ebenen: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE cost_centers SET parent_id = $2::uuid WHERE id = $1::uuid`, dst, src); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeTx(ctx, tx, CostCenter, src, dst, "", user, "Prüfer"); err != nil {
		t.Fatal(err)
	}
	var cc string
	_ = tx.QueryRow(ctx, `SELECT cost_center_id::text FROM infrastructure WHERE id = $1`, infra).Scan(&cc)
	if cc != dst {
		t.Fatal("Anlage nicht umgehängt")
	}
	// kein Kreis: dst rückt an die Stelle der Dublette, „Linie“ hängt unter dst
	var dstParent, midParent *string
	var desc string
	_ = tx.QueryRow(ctx, `SELECT parent_id::text, description FROM cost_centers WHERE id = $1`, dst).Scan(&dstParent, &desc)
	_ = tx.QueryRow(ctx, `SELECT parent_id::text FROM cost_centers WHERE id = $1`, mid).Scan(&midParent)
	if dstParent != nil || midParent == nil || *midParent != dst || desc != "alt" {
		t.Fatalf("Baum falsch: dst→%v mid→%v desc=%q", dstParent, midParent, desc)
	}
	// festgeschriebene Betriebsmittel-Ausgaben bleiben beim alten Eintrag
	rs, err := refs(ctx, tx, CostCenter)
	if err != nil {
		t.Fatal(err)
	}
	frozen := false
	for _, r := range rs {
		if r.Table == "bm_issues" && r.Frozen {
			frozen = true
		}
	}
	if !frozen {
		t.Fatal("bm_issues nicht als festgeschrieben erkannt")
	}
}

// Migration 390: zweimal ausführbar, Brücke für Hersteller-Freitexte, Abbild beim Umbenennen.
func TestMigration390(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, str := mdTx(t, p)
	sqlText, err := os.ReadFile("../../../migrations/390_stammdaten_einmal.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	s := sfx()
	// Altbestand ohne Brücke: Freitext ohne Kennung, Kennung mit abweichendem Text
	for _, tr := range []string{"trg_infrastructure_manufacturer ON infrastructure", "trg_spare_parts_manufacturer ON spare_parts"} {
		if _, err := tx.Exec(ctx, `DROP TRIGGER IF EXISTS `+tr); err != nil {
			t.Fatal(err)
		}
	}
	sup := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'supplier') RETURNING id::text`, "ZZ Bosch "+s)
	festo := str(`INSERT INTO business_partners (name, short_name, kind) VALUES ($1, $2, 'manufacturer') RETURNING id::text`, "ZZ Festo AG "+s, "ZZFesto"+s)
	hidden := str(`INSERT INTO business_partners (name, kind, hidden_at) VALUES ($1, 'manufacturer', NOW()) RETURNING id::text`, "ZZ Weg "+s)
	infraType := `(SELECT unnest(enum_range(NULL::infra_type)) LIMIT 1)`
	i1 := str(`INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-M1', `+infraType+`, $1) RETURNING id::text`, "  zz bosch "+s+" ")
	i2 := str(`INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-M2', `+infraType+`, $1) RETURNING id::text`, "ZZ Neu "+s)
	i3 := str(`INSERT INTO infrastructure (name, type, manufacturer, manufacturer_id) VALUES ('ZZ-M3', `+infraType+`, 'Alter Text', $1) RETURNING id::text`, sup)
	i5 := str(`INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-M5', `+infraType+`, $1) RETURNING id::text`, "zzfesto"+s)
	i6 := str(`INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-M6', `+infraType+`, $1) RETURNING id::text`, "ZZ Weg "+s)
	var holders []string
	for _, ph := range []string{"-", "?", "k. A.", "Unbekannt", "--/--"} {
		holders = append(holders, str(`INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-MP', `+infraType+`, $1) RETURNING id::text`, ph))
	}
	for run := 1; run <= 2; run++ {
		if _, err := tx.Exec(ctx, string(sqlText)); err != nil {
			t.Fatalf("Lauf %d: %v", run, err)
		}
	}
	// Platzhalter bleiben Freitext, nie ein Hersteller
	for i, id := range holders {
		var pid *string
		var txt string
		_ = tx.QueryRow(ctx, `SELECT manufacturer_id::text, manufacturer FROM infrastructure WHERE id = $1`, id).Scan(&pid, &txt)
		if pid != nil || txt == "" {
			t.Fatalf("Platzhalter %d wurde Hersteller: %v %q", i, pid, txt)
		}
	}
	var phN int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM business_partners WHERE name IN ('-', '?', 'k. A.', 'Unbekannt', '--/--') AND created_at >= NOW()`).Scan(&phN)
	if phN != 0 {
		t.Fatalf("Platzhalter als Hersteller angelegt: %d", phN)
	}
	// Kurzname: zugeordnet, alter Text gesichert
	var m5, leg5 string
	_ = tx.QueryRow(ctx, `SELECT manufacturer_id::text FROM infrastructure WHERE id = $1`, i5).Scan(&m5)
	_ = tx.QueryRow(ctx, `SELECT value FROM master_data_legacy_text WHERE table_name = 'infrastructure' AND row_id = $1`, i5).Scan(&leg5)
	if m5 != festo || leg5 != "zzfesto"+s {
		t.Fatalf("Kurzname: %s / %q", m5, leg5)
	}
	// ausgeblendeter Eintrag wird nicht genommen
	var m6 string
	_ = tx.QueryRow(ctx, `SELECT manufacturer_id::text FROM infrastructure WHERE id = $1`, i6).Scan(&m6)
	if m6 == "" || m6 == hidden {
		t.Fatalf("ausgeblendeter Eintrag zugeordnet: %q", m6)
	}
	var m1, m2, kind, legacy, t3 string
	_ = tx.QueryRow(ctx, `SELECT manufacturer_id::text FROM infrastructure WHERE id = $1`, i1).Scan(&m1)
	_ = tx.QueryRow(ctx, `SELECT manufacturer_id::text FROM infrastructure WHERE id = $1`, i2).Scan(&m2)
	_ = tx.QueryRow(ctx, `SELECT kind FROM business_partners WHERE id = $1`, sup).Scan(&kind)
	if m1 != sup || kind != "both" {
		t.Fatalf("Freitext nicht dem vorhandenen Eintrag zugeordnet: %s %s", m1, kind)
	}
	if m2 == "" || m2 == sup {
		t.Fatal("neuer Hersteller nicht angelegt")
	}
	var n int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM business_partners WHERE pdh_master_norm(name) = pdh_master_norm($1)`, "ZZ Neu "+s).Scan(&n)
	if n != 1 {
		t.Fatalf("Hersteller doppelt angelegt: %d", n)
	}
	_ = tx.QueryRow(ctx, `SELECT value FROM master_data_legacy_text WHERE table_name = 'infrastructure' AND row_id = $1`, i3).Scan(&legacy)
	_ = tx.QueryRow(ctx, `SELECT manufacturer FROM infrastructure WHERE id = $1`, i3).Scan(&t3)
	if legacy != "Alter Text" || t3 != "ZZ Bosch "+s {
		t.Fatalf("alter Text nicht gesichert: %q / %q", legacy, t3)
	}
	// Brücke im Betrieb: nur Name geschrieben → Kennung; Umbenennen → Abbild
	i4 := str(`INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-M4', (SELECT unnest(enum_range(NULL::infra_type)) LIMIT 1), $1) RETURNING manufacturer_id::text`, "ZZ NEU "+s)
	if i4 != m2 {
		t.Fatal("Brücke ordnet nicht zu")
	}
	// im Betrieb legt die Brücke nie an: unbekannter Name und Platzhalter bleiben Freitext
	var before, after int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM business_partners`).Scan(&before)
	var fremd *string
	var fremdText string
	if err := tx.QueryRow(ctx, `INSERT INTO infrastructure (name, type, manufacturer) VALUES ('ZZ-M7', `+infraType+`, $1) RETURNING manufacturer_id::text, manufacturer`, "ZZ Fremd "+s).Scan(&fremd, &fremdText); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO spare_parts (part_number, name, manufacturer, created_by) VALUES ($1, 'Teil', '?', (SELECT id FROM users LIMIT 1))`, "ZZP"+s); err != nil {
		t.Fatal(err)
	}
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM business_partners`).Scan(&after)
	if fremd != nil || fremdText != "ZZ Fremd "+s || after != before {
		t.Fatalf("Brücke legte an: %v %q %d→%d", fremd, fremdText, before, after)
	}
	if _, err := tx.Exec(ctx, `UPDATE business_partners SET name = $2 WHERE id = $1`, m2, "ZZ Neu2 "+s); err != nil {
		t.Fatal(err)
	}
	_ = tx.QueryRow(ctx, `SELECT manufacturer FROM infrastructure WHERE id = $1`, i2).Scan(&t3)
	if t3 != "ZZ Neu2 "+s {
		t.Fatalf("Abbild nicht nachgezogen: %q", t3)
	}
	// Leeren entfernt den Hersteller
	if _, err := tx.Exec(ctx, `UPDATE infrastructure SET manufacturer = '', manufacturer_id = NULL WHERE id = $1`, i2); err != nil {
		t.Fatal(err)
	}
	var none *string
	_ = tx.QueryRow(ctx, `SELECT manufacturer_id::text FROM infrastructure WHERE id = $1`, i2).Scan(&none)
	if none != nil {
		t.Fatal("Hersteller ließ sich nicht entfernen")
	}
	// nur die Verknüpfung entfernt (Text unverändert): der alte Name geht mit
	var txt1 *string
	if err := tx.QueryRow(ctx, `UPDATE infrastructure SET manufacturer_id = NULL WHERE id = $1 RETURNING manufacturer`, i1).Scan(&txt1); err != nil {
		t.Fatal(err)
	}
	if txt1 != nil {
		t.Fatalf("Name blieb nach dem Entfernen stehen: %q", *txt1)
	}
	// alle Auslöser für Verweise sind da und aktuell
	var created int
	if err := tx.QueryRow(ctx, `SELECT pdh_master_follow_install()`).Scan(&created); err != nil || created != 0 {
		t.Fatalf("Auslöser fehlten: %d %v", created, err)
	}
}

// Neue Verweise auf zusammengeführte Einträge zeigen still auf den behaltenen; beim Umhängen steigt
// updated_at, damit „Inzwischen geändert“ greift.
func TestMergedRefFollow(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, str := mdTx(t, p)
	s := sfx()
	user := str(`INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ($1::text, $1::text || '@x', 'x', 'M', 'D') RETURNING id::text`, "zz-mdf-"+s)
	infraType := `(SELECT unnest(enum_range(NULL::infra_type)) LIMIT 1)`
	a := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'manufacturer') RETURNING id::text`, "ZZ Alt "+s)
	b := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'manufacturer') RETURNING id::text`, "ZZ Neu "+s)
	old := str(`INSERT INTO infrastructure (name, type, manufacturer_id, updated_at) VALUES ('ZZ-F0', `+infraType+`, $1, '2000-01-01') RETURNING id::text`, a)
	c1 := str(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, 'Alt', $2) RETURNING id::text`, "F1"+s[len(s)-8:], user)
	c2 := str(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, 'Neu', $2) RETURNING id::text`, "F2"+s[len(s)-8:], user)
	if _, err := MergeTx(ctx, tx, Partner, a, b, "Test", user, "Prüfer"); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeTx(ctx, tx, CostCenter, c1, c2, "Test", user, "Prüfer"); err != nil {
		t.Fatal(err)
	}
	var bumped bool
	_ = tx.QueryRow(ctx, `SELECT updated_at > '2000-01-02' FROM infrastructure WHERE id = $1`, old).Scan(&bumped)
	if !bumped {
		t.Fatal("updated_at beim Umhängen nicht angehoben")
	}
	// neue Zeile mit der Kennung der Dublette
	var man, manText, cc string
	if err := tx.QueryRow(ctx, `INSERT INTO infrastructure (name, type, manufacturer_id, supplier_id, cost_center_id) VALUES ('ZZ-F1', `+infraType+`, $1, $1, $2)
		RETURNING manufacturer_id::text, manufacturer, cost_center_id::text`, a, c1).Scan(&man, &manText, &cc); err != nil {
		t.Fatal(err)
	}
	if man != b || manText != "ZZ Neu "+s || cc != c2 {
		t.Fatalf("neuer Verweis nicht umgebogen: %s %q %s", man, manText, cc)
	}
	// Ändern einer vorhandenen Zeile auf die Dublette
	part := str(`INSERT INTO spare_parts (part_number, name, created_by) VALUES ($1, 'Teil', $2) RETURNING id::text`, "ZZF"+s, user)
	var pm string
	if err := tx.QueryRow(ctx, `UPDATE spare_parts SET manufacturer_id = $2 WHERE id = $1 RETURNING manufacturer_id::text`, part, a).Scan(&pm); err != nil {
		t.Fatal(err)
	}
	var uc string
	if err := tx.QueryRow(ctx, `UPDATE users SET cost_center_id = $2 WHERE id = $1 RETURNING cost_center_id::text`, user, c1).Scan(&uc); err != nil {
		t.Fatal(err)
	}
	sup := str(`INSERT INTO spare_part_suppliers (part_id, partner_id, supplier_part_no) VALUES ($1, $2, 'X') RETURNING partner_id::text`, part, a)
	if pm != b || uc != c2 || sup != b {
		t.Fatalf("Änderung nicht umgebogen: %s %s %s", pm, uc, sup)
	}
	// Kette: b später in d zusammengeführt → a führt zu d
	d := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'manufacturer') RETURNING id::text`, "ZZ Ende "+s)
	if _, err := MergeTx(ctx, tx, Partner, b, d, "Test", user, "Prüfer"); err != nil {
		t.Fatal(err)
	}
	if got := str(`INSERT INTO infrastructure (name, type, manufacturer_id) VALUES ('ZZ-F2', `+infraType+`, $1) RETURNING manufacturer_id::text`, a); got != d {
		t.Fatalf("Kette nicht verfolgt: %s", got)
	}
}

// Wächter: Nach allen Migrationen hat jede Tabelle mit Fremdschlüssel auf Hersteller & Lieferanten
// bzw. Kostenstellen ihren Auslöser für Verweise auf zusammengeführte Einträge. Fügt eine spätere
// Migration einen Fremdschlüssel hinzu, ohne pdh_master_follow_install() aufzurufen, schlägt der
// Test fehl (die Funktion legt dann etwas an und liefert mehr als 0).
func TestMasterFollowTriggersCurrent(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, _ := mdTx(t, p)
	var created int
	if err := tx.QueryRow(ctx, `SELECT pdh_master_follow_install()`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created != 0 {
		t.Fatalf("%d Tabelle(n) ohne aktuellen Auslöser für Verweise – in der Migration SELECT pdh_master_follow_install(); ergänzen", created)
	}
}

// Behalten wird nie ein ausgeblendeter oder gesperrter Eintrag.
func TestMergeTargetHiddenOrLocked(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	tx, str := mdTx(t, p)
	s := sfx()
	a := str(`INSERT INTO business_partners (name, kind) VALUES ($1, 'supplier') RETURNING id::text`, "ZZ HL A "+s)
	h := str(`INSERT INTO business_partners (name, kind, hidden_at) VALUES ($1, 'supplier', NOW()) RETURNING id::text`, "ZZ HL B "+s)
	l := str(`INSERT INTO business_partners (name, kind, locked_at) VALUES ($1, 'supplier', NOW()) RETURNING id::text`, "ZZ HL C "+s)
	for _, dst := range []string{h, l} {
		pv, err := PreviewTx(ctx, tx, Partner, a, dst)
		if err != nil || len(pv.Blockers) == 0 {
			t.Fatalf("Ziel %s: %+v %v", dst, pv, err)
		}
		if _, err := MergeTx(ctx, tx, Partner, a, dst, "x", "", ""); !errors.Is(err, ErrBlocked) {
			t.Fatalf("Ziel %s: %v", dst, err)
		}
	}
}

func TestAddDedupe(t *testing.T) {
	p := mdPool(t)
	ctx := context.Background()
	s := sfx()
	var user string
	if err := p.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name) VALUES ($1::text, $1::text || '@x', 'x', 'M', 'D') RETURNING id::text`, "zz-mda-"+s).Scan(&user); err != nil {
		t.Fatal(err)
	}
	var ids []string
	t.Cleanup(func() {
		_, _ = p.Exec(ctx, `DELETE FROM business_partners WHERE id = ANY($1::uuid[])`, ids)
		_, _ = p.Exec(ctx, `DELETE FROM cost_centers WHERE created_by = $1::uuid`, user)
		_, _ = p.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, user)
	})
	a, err := AddPartner(ctx, p, "  ZZ  Hydraulik "+s, "manufacturer", user)
	if err != nil || a.Existing || a.Kind != "manufacturer" {
		t.Fatalf("anlegen: %+v %v", a, err)
	}
	ids = append(ids, a.ID)
	b, err := AddPartner(ctx, p, "zz hydraulik "+s, "supplier", user)
	if err != nil || !b.Existing || b.ID != a.ID || b.Kind != "both" {
		t.Fatalf("Dublette nicht erkannt: %+v %v", b, err)
	}
	if _, err := AddPartner(ctx, p, " ", "", user); !errors.Is(err, ErrNameMissing) {
		t.Fatalf("leerer Name: %v", err)
	}
	num := "ZA" + s[len(s)-8:]
	c, err := AddCostCenter(ctx, p, num, "ZZ Montage "+s, user)
	if err != nil || c.Existing {
		t.Fatalf("Kostenstelle: %+v %v", c, err)
	}
	d, err := AddCostCenter(ctx, p, strings.ToLower(num), "anders", user)
	if err != nil || !d.Existing || d.ID != c.ID {
		t.Fatalf("gleiche Nummer: %+v %v", d, err)
	}
	// gleicher Name unter anderer Nummer: trotzdem anlegen, mit Hinweis
	e, err := AddCostCenter(ctx, p, "ZB"+s[len(s)-8:], "zz montage "+s, user)
	if err != nil || e.Existing || e.ID == c.ID || !strings.Contains(e.Hint, num) {
		t.Fatalf("gleicher Name: %+v %v", e, err)
	}
	for _, ph := range []string{"-", "k. A.", "?", "unbekannt"} {
		if _, err := AddPartner(ctx, p, ph, "manufacturer", user); !errors.Is(err, ErrPlaceholder) {
			t.Fatalf("Platzhalter %q: %v", ph, err)
		}
	}
	// ausgeblendeter Eintrag gleichen Namens wird nicht genommen
	var hid string
	if err := p.QueryRow(ctx, `INSERT INTO business_partners (name, kind, hidden_at) VALUES ($1, 'manufacturer', NOW()) RETURNING id::text`, "ZZ Verdeckt "+s).Scan(&hid); err != nil {
		t.Fatal(err)
	}
	ids = append(ids, hid)
	f, err := AddPartner(ctx, p, "ZZ Verdeckt "+s, "manufacturer", user)
	if err != nil || f.Existing || f.ID == hid {
		t.Fatalf("ausgeblendeter Eintrag: %+v %v", f, err)
	}
	ids = append(ids, f.ID)
}
