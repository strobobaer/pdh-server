//go:build integration

package inventory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/testdb"
)

// campaignEnv: zwei Abteilungen mit je einem Lagerort (n1, n2) und ein Teil an jedem.
type campaignEnv struct {
	*lockEnv
	d1, d2         string
	d1Name, d2Name string
	campaigns      []string
	extra          []string // zusätzliche Lagerorte (Eltern vor Kindern)
}

func newCampaignEnv(t *testing.T) *campaignEnv {
	t.Helper()
	e := &campaignEnv{lockEnv: newLockEnv(t)}
	ctx := context.Background()
	sfx := e.text(t, `SELECT substr(gen_random_uuid()::text, 1, 8)`)
	e.d1Name, e.d2Name = "GI-Abt-A-"+sfx, "GI-Abt-B-"+sfx
	e.d1 = e.text(t, `INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, e.d1Name)
	e.d2 = e.text(t, `INSERT INTO departments (name) VALUES ($1) RETURNING id::text`, e.d2Name)
	for n, d := range map[string]string{e.n1: e.d1, e.n2: e.d2} {
		if _, err := e.pool.Exec(ctx, `UPDATE storage_nodes SET department_id = $2::uuid WHERE id = $1::uuid`, n, d); err != nil {
			t.Fatal(err)
		}
	}
	e.put(t, e.part, e.n1, 10)
	e.put(t, e.part, e.n2, 5)
	if _, err := e.pool.Exec(ctx, `UPDATE spare_parts SET price = 12.5 WHERE id = $1::uuid`, e.part); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		ids := append([]string{}, e.campaigns...)
		_ = testdb.Replica(bg, e.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM inventory_campaign_samples WHERE part_id IN (SELECT id FROM inventory_campaign_parts WHERE campaign_id = ANY($1::uuid[]))`,
				`DELETE FROM inventory_campaign_events WHERE campaign_id = ANY($1::uuid[])`,
			} {
				if _, err := tx.Exec(bg, q, ids); err != nil {
					return err
				}
			}
			return nil
		})
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{SessionsBy: e.uid})
		_ = testdb.Replica(bg, e.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM inventory_campaign_part_nodes WHERE part_id IN (SELECT id FROM inventory_campaign_parts WHERE campaign_id = ANY($1::uuid[]))`,
				`DELETE FROM inventory_campaign_parts WHERE campaign_id = ANY($1::uuid[])`,
				`DELETE FROM inventory_campaigns WHERE id = ANY($1::uuid[])`,
			} {
				if _, err := tx.Exec(bg, q, ids); err != nil {
					return err
				}
			}
			return nil
		})
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{e.part}, Nodes: e.extra})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE storage_node_id = ANY($1::uuid[])`, e.extra)
		for i := len(e.extra) - 1; i >= 0; i-- {
			_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, e.extra[i])
		}
		_, _ = e.pool.Exec(bg, `UPDATE storage_nodes SET department_id = NULL WHERE id = ANY($1::uuid[])`, []string{e.n1, e.n2})
		_, _ = e.pool.Exec(bg, `DELETE FROM departments WHERE id = ANY($1::uuid[])`, []string{e.d1, e.d2})
	})
	return e
}

// create legt die Gesamtinventur an und lässt alle fremden Teile (Daten anderer Tests) aus.
func (e *campaignEnv) create(t *testing.T, stichtag time.Time, threshold, pct float64) (*Campaign, map[string]*CampaignPart) {
	t.Helper()
	ctx := context.Background()
	c, err := e.svc.Campaigns().CreateCampaign(ctx, "Test-Gesamtinventur", stichtag, threshold, pct, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	e.campaigns = append(e.campaigns, c.ID)
	parts, err := e.svc.Campaigns().CampaignParts(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*CampaignPart{}
	for _, p := range parts {
		switch p.DeptName {
		case e.d1Name, e.d2Name:
			by[p.DeptName] = p
		default:
			if err := e.svc.Campaigns().SkipCampaignPart(ctx, p.ID, e.uid, "Test: gehört nicht zu dieser Prüfung"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if by[e.d1Name] == nil || by[e.d2Name] == nil {
		t.Fatalf("Teile fehlen: %v", by)
	}
	return c, by
}

func allowPart(nodes []string, dept *string) error { return nil }

func (e *campaignEnv) start(t *testing.T, p *CampaignPart, reason string) string {
	t.Helper()
	sid, err := e.svc.Campaigns().StartCampaignPart(context.Background(), p.ID, e.uid, reason, allowPart)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestCampaignZuschnittUndSperre(t *testing.T) {
	e := newCampaignEnv(t)
	ctx := context.Background()
	_, parts := e.create(t, time.Now(), 0, 100)
	a, b := parts[e.d1Name], parts[e.d2Name]
	if a.Nodes != 1 || b.Nodes != 1 || a.Status != PartPlanned {
		t.Fatalf("Zuschnitt: %+v %+v", a, b)
	}
	sid := e.start(t, a, "")
	// Abteilung A gesperrt, B noch frei – auch der gemeinsame Oberort bleibt frei (er gehört zu „ohne Abteilung“)
	if _, err := e.svc.Book(ctx, e.in(e.n1), e.uid); err == nil || !strings.Contains(err.Error(), "Inventur") {
		t.Errorf("Buchung an gesperrtem Ort: %v", err)
	}
	if _, err := e.svc.Book(ctx, e.in(e.n2), e.uid); err != nil {
		t.Errorf("Buchung in Abteilung B darf nicht gesperrt sein: %v", err)
	}
	if _, err := e.svc.Book(ctx, e.in(e.parent), e.uid); err != nil {
		t.Errorf("Oberort ohne Abteilung darf nicht gesperrt sein: %v", err)
	}
	// ein zweiter Start desselben Teils und eine Einzel-Inventur am Ort werden abgelehnt
	if _, err := e.svc.Campaigns().StartCampaignPart(ctx, a.ID, e.uid, "", allowPart); err == nil {
		t.Error("Teil zweimal gestartet")
	}
	if _, _, err := e.svc.CreateStocktake(ctx, &CreateStocktakeInput{FromNodeID: e.n1, ToNodeID: e.n1}, e.uid, allowNodes); err == nil {
		t.Error("Einzel-Inventur am gesperrten Ort")
	}
	// Abbrechen macht den Teil wieder offen
	if err := e.svc.CancelStocktake(ctx, sid, e.uid, "Test: abgebrochen zum Neustart", func(StocktakeCancelInfo) error { return nil }); err != nil {
		t.Fatal(err)
	}
	p, _ := e.svc.Campaigns().GetCampaignPart(ctx, a.ID)
	if p.Status != PartPlanned {
		t.Errorf("Teil nach Abbruch: %s", p.Status)
	}
	e.start(t, p, "") // neu startbar
}

func TestCampaignStichtagFenster(t *testing.T) {
	e := newCampaignEnv(t)
	_, parts := e.create(t, time.Now().AddDate(0, 0, -30), 0, 100)
	a := parts[e.d1Name]
	if _, err := e.svc.Campaigns().StartCampaignPart(context.Background(), a.ID, e.uid, "", allowPart); err == nil || !strings.Contains(err.Error(), "Begründung") {
		t.Fatalf("Start außerhalb ohne Grund: %v", err)
	}
	e.start(t, a, "Test: Inventur nachgeholt wegen Umbau")
	p, _ := e.svc.Campaigns().GetCampaignPart(context.Background(), a.ID)
	if !p.OffWindow {
		t.Error("außerhalb des Fensters nicht gekennzeichnet")
	}
}

func TestCampaignAbgebenPruefenBuchenBeenden(t *testing.T) {
	e := newCampaignEnv(t)
	ctx := context.Background()
	repo := e.svc.Campaigns()
	counter := e.person(t, "Zaehler")
	reviewer := e.person(t, "Pruefer")
	c, parts := e.create(t, time.Now(), 0, 100)
	a, b := parts[e.d1Name], parts[e.d2Name]
	sid := e.start(t, a, "")
	items := e.items(t, sid)
	if len(items) != 1 {
		t.Fatalf("Positionen: %d", len(items))
	}
	// abgeben: erst alles zählen und bestätigen
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err == nil {
		t.Fatal("Abgeben ohne Zählung")
	}
	e.countAs(t, counter, sid, items[0].ID, 9) // Soll 10, gezählt 9
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err == nil {
		t.Fatal("Abgeben ohne Bestätigung")
	}
	e.confirm(t, sid, counter)
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err != nil {
		t.Fatal(err)
	}
	// nichts mehr zählen
	if err := e.count(sid, CountItemInput{ItemID: items[0].ID, CountedQty: fp(8)}); err == nil || !strings.Contains(err.Error(), "abgegeben") {
		t.Errorf("Zählen nach Abgeben: %v", err)
	}
	// buchen geht erst nach der Prüfung
	if err := e.book(sid); err == nil || !strings.Contains(err.Error(), "Prüfung") {
		t.Fatalf("Buchen ohne Prüfung: %v", err)
	}
	rows, err := repo.ReviewList(ctx, a.ID, reviewer)
	if err != nil || len(rows) != 1 {
		t.Fatalf("Prüfliste: %v %v", rows, err)
	}
	// der Zähler prüft nicht selbst
	if err := repo.SaveReview(ctx, rows[0].SampleID, 9, counter); !errors.Is(err, ErrOwnCount) {
		t.Errorf("Selbst gezählt prüfen: %v", err)
	}
	// zurückgeben: Prüfmengen verfallen, Abteilung zählt nach
	if err := repo.SaveReview(ctx, rows[0].SampleID, 7, reviewer); err != nil {
		t.Fatal(err)
	}
	if err := repo.ReturnCampaignPart(ctx, a.ID, reviewer, "kurz"); err == nil {
		t.Error("Zurückgeben ohne Begründung")
	}
	if err := repo.ReturnCampaignPart(ctx, a.ID, reviewer, "Test: bitte noch einmal zählen"); err != nil {
		t.Fatal(err)
	}
	e.countAs(t, counter, sid, items[0].ID, 9)
	e.confirm(t, sid, counter)
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err != nil {
		t.Fatal(err)
	}
	var drawn int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM inventory_campaign_samples WHERE part_id = $1::uuid`, a.ID).Scan(&drawn)
	if drawn != 1 {
		t.Errorf("nach erneutem Abgeben: %d Positionen in der Stichprobe", drawn)
	}
	rows, _ = repo.ReviewList(ctx, a.ID, reviewer)
	if rows[0].ReviewQty != nil {
		t.Error("Prüfmenge nach Zurückgeben noch da")
	}
	// Prüfer zählt anders: seine Menge gilt
	if err := repo.SaveReview(ctx, rows[0].SampleID, 7, reviewer); err != nil {
		t.Fatal(err)
	}
	if err := e.book(sid); err != nil {
		t.Fatalf("Buchen nach Prüfung: %v", err)
	}
	if q := e.stock(e.n1); q != 7 {
		t.Errorf("Bestand nach Buchen: %v (erwartet die Prüfmenge 7)", q)
	}
	p, _ := repo.GetCampaignPart(ctx, a.ID)
	if p.Status != PartBooked {
		t.Errorf("Teil: %s", p.Status)
	}
	// Beenden: Teil B fehlt, dann nächster Termin
	next := time.Now().AddDate(0, 0, 365)
	if _, err := repo.FinishCampaign(ctx, c.ID, e.uid, next, 30); err == nil {
		t.Fatal("Beenden mit offenem Teil")
	}
	if err := repo.SkipCampaignPart(ctx, b.ID, e.uid, "Test: Abteilung B zählt nicht mit"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FinishCampaign(ctx, c.ID, e.uid, time.Time{}, 30); err == nil {
		t.Fatal("Beenden ohne Termin")
	}
	rep, err := repo.FinishCampaign(ctx, c.ID, e.uid, next, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Incomplete {
		t.Error("ausgelassener Teil: Bericht nicht als unvollständig gekennzeichnet")
	}
	stored, sha, ok, err := repo.StoredCampaignReport(ctx, c.ID)
	if err != nil || !ok || sha == "" || stored.Number != c.Number {
		t.Fatalf("gespeicherter Bericht: %v %v %v", ok, sha, err)
	}
	var found *ReportPart
	for i := range stored.Parts {
		if stored.Parts[i].Dept == e.d1Name {
			found = &stored.Parts[i]
		}
	}
	if found == nil || found.Positions != 1 || len(found.Samples) != 1 || !found.Samples[0].Differs ||
		found.Samples[0].Counted != 9 || found.Samples[0].Review == nil || *found.Samples[0].Review != 7 {
		t.Errorf("Bericht Teil A: %+v", found)
	}
	// Erinnerung: erst 30 Tage vorher, dann genau einmal
	has := func() bool {
		due, _ := repo.DueCampaignReminders(ctx)
		for _, d := range due {
			if d.ID == c.ID {
				return true
			}
		}
		return false
	}
	if has() {
		t.Error("Erinnerung zu früh")
	}
	if err := testdb.ExecFrozen(ctx, e.pool, `UPDATE inventory_campaigns SET next_due = (now() + interval '10 days')::date WHERE id = $1::uuid`, c.ID); err != nil {
		t.Fatal(err)
	}
	if !has() {
		t.Error("Erinnerung bleibt aus")
	}
	if ok, _ := repo.MarkCampaignReminded(ctx, c.ID); !ok {
		t.Error("Erinnerung nicht vermerkt")
	}
	if ok, _ := repo.MarkCampaignReminded(ctx, c.ID); ok {
		t.Error("Erinnerung zweimal")
	}
	if has() {
		t.Error("Erinnerung nach Vermerk noch fällig")
	}
}

func TestCampaignStichprobeAnteil(t *testing.T) {
	cases := []struct {
		base int
		pct  float64
		want int
	}{{10, 10, 1}, {30, 10, 3}, {31, 10, 4}, {5, 1, 1}, {5, 0, 0}, {0, 50, 0}, {7, 100, 7}}
	for _, c := range cases {
		n := 0
		if c.base > 0 && c.pct > 0 {
			n = max(1, min((c.base*pctHundredths(c.pct)+9999)/10000, c.base))
		}
		if n != c.want {
			t.Errorf("%d Positionen, %v %%: %d statt %d", c.base, c.pct, n, c.want)
		}
	}
}
