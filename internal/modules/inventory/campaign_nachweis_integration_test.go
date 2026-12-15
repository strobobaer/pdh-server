//go:build integration

package inventory

import (
	"context"
	"strings"
	"testing"
	"time"

	"pdh/pkg/testdb"
)

// node legt einen Lagerort unter parent an (die Abteilung kommt vom Elternort).
func (e *campaignEnv) node(t *testing.T, name, parent string) string {
	t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ($1, 'fach', $2::uuid, $3::uuid) RETURNING id::text`,
		name, parent, e.uid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	e.extra = append(e.extra, id)
	return id
}

// Gleichnamige Fächer: die Abweichung gehört genau zur Position (Kennung), der Bericht nennt den Pfad. Nach dem
// Buchen neu angelegte Orte stehen im Bericht, und eine beendete Gesamtinventur lässt sich nicht mehr ändern.
func TestCampaignBerichtPfadNeueOrteUndSperre(t *testing.T) {
	e := newCampaignEnv(t)
	ctx := context.Background()
	repo := e.svc.Campaigns()
	counter, reviewer := e.person(t, "Zaehler2"), e.person(t, "Pruefer2")
	p1, p2 := e.node(t, "GI-Reihe 1", e.n1), e.node(t, "GI-Reihe 2", e.n1)
	x1, x2 := e.node(t, "GI-Fach X", p1), e.node(t, "GI-Fach X", p2)
	e.put(t, e.part, x1, 4)
	e.put(t, e.part, x2, 6)
	c, parts := e.create(t, time.Now(), 0, 100)
	a, b := parts[e.d1Name], parts[e.d2Name]
	sid := e.start(t, a, "")

	// während der Inventur kein neuer Lagerort unter dem Zuschnitt
	_, err := e.pool.Exec(ctx, `INSERT INTO storage_nodes (name, type, parent_id, created_by) VALUES ('GI-Neu', 'fach', $1::uuid, $2::uuid)`, p1, e.uid)
	if err == nil || !strings.Contains(err.Error(), "Gesamtinventur") {
		t.Fatalf("neuer Ort während der Inventur: %v", err)
	}

	for _, it := range e.items(t, sid) {
		q := 4.0
		if it.StorageNodeID == x2 {
			q = 6
		}
		if it.StorageNodeID == e.n1 {
			q = 0
		}
		e.countAs(t, counter, sid, it.ID, q)
	}
	e.confirm(t, sid, counter)
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.ReviewList(ctx, a.ID, reviewer)
	if err != nil || len(rows) != 3 {
		t.Fatalf("Prüfliste: %v %v", rows, err)
	}
	for _, r := range rows {
		q := 6.0
		switch r.NodeID {
		case x1: // nur das Fach unter Reihe 1 weicht ab
			q = 3
		case e.n1:
			q = 0
		}
		if err := repo.SaveReview(ctx, r.SampleID, q, reviewer); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := repo.NewSinceDraw(ctx, a.ID); err != nil || n != 0 {
		t.Errorf("neue Positionen seit der Ziehung: %d %v", n, err)
	}
	if err := e.book(sid); err != nil {
		t.Fatal(err)
	}
	// nach dem Buchen darf der Ort entstehen – der Bericht nennt ihn als nicht erfasst
	fresh := e.node(t, "GI-Spaeter", p1)
	if err := repo.SkipCampaignPart(ctx, b.ID, e.uid, "Test: Abteilung B zählt nicht mit"); err != nil {
		t.Fatal(err)
	}
	rep, err := repo.FinishCampaign(ctx, c.ID, e.uid, time.Now().AddDate(1, 0, 0), 30)
	if err != nil {
		t.Fatal(err)
	}
	var part *ReportPart
	for i := range rep.Parts {
		if rep.Parts[i].PartID == a.ID {
			part = &rep.Parts[i]
		}
	}
	if part == nil || len(part.Samples) != 3 || part.Samples[0].ItemID == part.Samples[1].ItemID {
		t.Fatalf("Bericht Teil A: %+v", part)
	}
	diffs := 0
	for _, s := range part.Samples {
		if !strings.Contains(s.Node, " › ") {
			t.Errorf("Pfad statt Name erwartet: %q", s.Node)
		}
		if s.Differs {
			diffs++
			if !strings.Contains(s.Node, "GI-Reihe 1") {
				t.Errorf("Abweichung an der falschen Position: %q", s.Node)
			}
		}
	}
	if diffs != 1 {
		t.Errorf("Abweichungen: %d, erwartet genau 1", diffs)
	}
	if len(part.NewNodes) != 1 || !strings.Contains(part.NewNodes[0], "GI-Spaeter") || !rep.Incomplete {
		t.Errorf("neue Orte: %v, unvollständig: %v", part.NewNodes, rep.Incomplete)
	}
	_ = fresh

	// beendet: nichts mehr ändern oder löschen
	for name, q := range map[string]string{
		"Bericht":     `UPDATE inventory_campaigns SET report = '{}'::jsonb WHERE id = $1::uuid`,
		"Prüfsumme":   `UPDATE inventory_campaigns SET report_sha256 = 'x' WHERE id = $1::uuid`,
		"Status":      `UPDATE inventory_campaigns SET status = 'open' WHERE id = $1::uuid`,
		"Stichtag":    `UPDATE inventory_campaigns SET stichtag = stichtag + 1 WHERE id = $1::uuid`,
		"Löschen":     `DELETE FROM inventory_campaigns WHERE id = $1::uuid`,
		"Teil":        `UPDATE inventory_campaign_parts SET status = 'planned' WHERE campaign_id = $1::uuid`,
		"Stichprobe":  `UPDATE inventory_campaign_samples SET review_qty = 1 WHERE part_id IN (SELECT id FROM inventory_campaign_parts WHERE campaign_id = $1::uuid)`,
		"Orte":        `DELETE FROM inventory_campaign_part_nodes WHERE part_id IN (SELECT id FROM inventory_campaign_parts WHERE campaign_id = $1::uuid)`,
		"Neuer Teil":  `INSERT INTO inventory_campaign_parts (campaign_id, dept_name) VALUES ($1::uuid, 'X')`,
		"Verlauf":     `DELETE FROM inventory_campaign_events WHERE campaign_id = $1::uuid`,
	} {
		if _, err := e.pool.Exec(ctx, q, c.ID); err == nil || !strings.Contains(err.Error(), "festgeschrieben") {
			t.Errorf("%s nach dem Beenden: %v", name, err)
		}
	}
	// die Erinnerung darf noch vermerkt werden
	if ok, err := repo.MarkCampaignReminded(ctx, c.ID); err != nil || !ok {
		t.Errorf("Erinnerung vermerken: %v %v", ok, err)
	}
	// Prüfsumme gegen den Verlauf: ein von Hand (am Auslöser vorbei) geänderter Bericht fällt auf
	if _, _, ok, err := repo.StoredCampaignReport(ctx, c.ID); err != nil || !ok {
		t.Fatalf("unveränderter Bericht: %v %v", ok, err)
	}
	if err := testdb.ExecFrozen(ctx, e.pool, `UPDATE inventory_campaigns SET report = jsonb_set(report, '{title}', '"anders"') WHERE id = $1::uuid`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := repo.StoredCampaignReport(ctx, c.ID); ok {
		t.Error("veränderter Bericht gilt als gültig")
	}
	// auch mit passend umgeschriebener Prüfsumme gilt er nicht: der Verlauf nennt die ursprüngliche
	if err := testdb.ExecFrozen(ctx, e.pool, `UPDATE inventory_campaigns SET report_sha256 = 'abc' WHERE id = $1::uuid`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := repo.StoredCampaignReport(ctx, c.ID); ok {
		t.Error("umgeschriebene Prüfsumme gilt als gültig")
	}
}

// Abgebrochene Inventur mit neuer Ziehung: der Bericht nennt Abbruch und verworfene Ziehung.
func TestCampaignBerichtAbbruchUndNeueZiehung(t *testing.T) {
	e := newCampaignEnv(t)
	ctx := context.Background()
	repo := e.svc.Campaigns()
	counter, reviewer := e.person(t, "Zaehler3"), e.person(t, "Pruefer3")
	c, parts := e.create(t, time.Now(), 0, 100)
	a, b := parts[e.d1Name], parts[e.d2Name]
	sid := e.start(t, a, "")
	e.countAs(t, counter, sid, e.items(t, sid)[0].ID, 10)
	e.confirm(t, sid, counter)
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err != nil {
		t.Fatal(err)
	}
	// abbrechen: der Teil ist wieder „geplant“, die Ziehung gilt nicht mehr
	if err := e.svc.CancelStocktake(ctx, sid, e.uid, "Test: Zählfehler, alles neu", func(StocktakeCancelInfo) error { return nil }); err != nil {
		t.Fatal(err)
	}
	sid = e.start(t, a, "")
	e.countAs(t, counter, sid, e.items(t, sid)[0].ID, 10)
	e.confirm(t, sid, counter)
	if err := repo.SubmitCampaignPart(ctx, a.ID, counter, ""); err != nil {
		t.Fatal(err)
	}
	rows, _ := repo.ReviewList(ctx, a.ID, reviewer)
	if len(rows) != 1 {
		t.Fatalf("Prüfliste: %v", rows)
	}
	if err := repo.SaveReview(ctx, rows[0].SampleID, 10, reviewer); err != nil {
		t.Fatal(err)
	}
	if err := e.book(sid); err != nil {
		t.Fatal(err)
	}
	if err := repo.SkipCampaignPart(ctx, b.ID, e.uid, "Test: Abteilung B zählt nicht mit"); err != nil {
		t.Fatal(err)
	}
	rep, err := repo.FinishCampaign(ctx, c.ID, e.uid, time.Now().AddDate(1, 0, 0), 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range rep.Parts {
		if p.PartID != a.ID {
			continue
		}
		if len(p.Aborted) != 1 || !strings.Contains(p.Aborted[0], "abgebrochen") || p.OldDraws != 1 {
			t.Errorf("Abbruch im Bericht: %+v (alte Ziehungen: %d)", p.Aborted, p.OldDraws)
		}
		return
	}
	t.Error("Teil A fehlt im Bericht")
}
