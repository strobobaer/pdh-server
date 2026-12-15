//go:build integration

// Gesamtinventur (0.82.196): Seiten, Rechte und Ablauf über die Routen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CampaignWeb ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/testdb"
)

func newCampaignWeb(t *testing.T) (*stWeb, *[]string) {
	x := newSTWeb(t)
	h := x.h
	x.rt.Get("/inventory/stocktake/{id}/countlist", h.StocktakeCountListPDF)
	x.rt.Get("/inventory/stocktake/{id}/protocol", h.StocktakeProtocolPDF)
	x.rt.Get("/inventory/campaigns", h.CampaignListPage)
	x.rt.Post("/inventory/campaigns", h.CampaignCreateWeb)
	x.rt.Get("/inventory/campaigns/{id}", h.CampaignPage)
	x.rt.Get("/inventory/campaigns/{id}/print", h.CampaignPrintPage)
	x.rt.Post("/inventory/campaigns/{id}/settings", h.CampaignSettingsWeb)
	x.rt.Post("/inventory/campaigns/{id}/finish", h.CampaignFinishWeb)
	x.rt.Get("/inventory/campaigns/part/{pid}/review", h.CampaignReviewPage)
	x.rt.Post("/inventory/campaigns/part/{pid}/review", h.CampaignReviewSaveWeb)
	x.rt.Post("/inventory/campaigns/part/{pid}/sample", h.CampaignSampleAddWeb)
	x.rt.Post("/inventory/campaigns/part/{pid}/start", h.CampaignPartStartWeb)
	x.rt.Post("/inventory/campaigns/part/{pid}/submit", h.CampaignPartSubmitWeb)
	x.rt.Post("/inventory/campaigns/part/{pid}/skip", h.CampaignPartSkipWeb)
	x.rt.Post("/inventory/campaigns/part/{pid}/reopen", h.CampaignPartReopenWeb)
	x.rt.Post("/inventory/campaigns/part/{pid}/return", h.CampaignPartReturnWeb)
	ids := &[]string{}
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.Replica(bg, x.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM inventory_campaign_samples WHERE part_id IN (SELECT id FROM inventory_campaign_parts WHERE campaign_id = ANY($1::uuid[]))`,
				`DELETE FROM inventory_campaign_events WHERE campaign_id = ANY($1::uuid[])`,
			} {
				if _, err := tx.Exec(bg, q, *ids); err != nil {
					return err
				}
			}
			return nil
		})
		_ = testdb.PurgeStock(bg, x.pool, testdb.Scope{Parts: x.parts, Nodes: x.nodes})
		_ = testdb.Replica(bg, x.pool, func(tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM inventory_campaign_part_nodes WHERE part_id IN (SELECT id FROM inventory_campaign_parts WHERE campaign_id = ANY($1::uuid[]))`,
				`DELETE FROM inventory_campaign_parts WHERE campaign_id = ANY($1::uuid[])`,
				`DELETE FROM inventory_campaigns WHERE id = ANY($1::uuid[])`,
			} {
				if _, err := tx.Exec(bg, q, *ids); err != nil {
					return err
				}
			}
			return nil
		})
	})
	return x, ids
}

func TestCampaignWebRightsAndPages(t *testing.T) {
	x, ids := newCampaignWeb(t)
	na := x.node("GI-A ", "lagerort", "", x.dA)
	p := x.part("GI-P ", "")
	x.stock(p, na, 3)
	boss := x.person("gireview", "inventory.review", "inventory.book")
	revA := x.person("gireva", "inventory.review@"+x.dA)
	counter := x.person("gicount", "inventory.book@"+x.dA)
	viewer := x.person("givw", "inventory.view")
	x.warm()

	// anlegen: nur mit dem Recht überall
	form := url.Values{"title": {"GI Test"}, "stichtag": {"2026-12-31"}, "threshold": {"0"}, "pct": {"50"}}
	for name, uid := range map[string]string{"Zählender": counter, "Prüfer nur in Abteilung": revA, "ohne Recht": viewer} {
		if w := x.do(uid, "POST", "/inventory/campaigns", form, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s darf anlegen: HTTP %d", name, w.Code)
		}
	}
	w := x.do(boss, "POST", "/inventory/campaigns", form, nil)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/inventory/campaigns/") {
		t.Fatalf("anlegen: HTTP %d → %q", w.Code, loc)
	}
	cid := strings.TrimPrefix(loc, "/inventory/campaigns/")
	*ids = append(*ids, cid)

	if out := x.page(boss, "/inventory/campaigns", 200); !strings.Contains(out, cid) || !strings.Contains(out, "Neue Gesamtinventur") {
		t.Error("Übersicht: Eintrag oder Formular fehlt")
	}
	if out := x.page(counter, "/inventory/campaigns", 200); strings.Contains(out, "Neue Gesamtinventur") {
		t.Error("Übersicht: Formular für Zählenden")
	}
	x.page(viewer, "/inventory/campaigns", 403)
	x.page(viewer, loc, 403)
	out := x.page(counter, loc, 200)
	if !strings.Contains(out, "GI Test") || !strings.Contains(out, "/start") {
		t.Errorf("Seite des Zählenden: Start fehlt")
	}
	if strings.Contains(out, "Gesamtinventur beenden") || strings.Contains(out, "/settings") {
		t.Error("Zählender sieht Beenden oder Einstellungen")
	}
	if out = x.page(boss, loc, 200); !strings.Contains(out, "Gesamtinventur beenden") || !strings.Contains(out, "/settings") {
		t.Error("Leitung sieht Beenden oder Einstellungen nicht")
	}

	// das Protokoll gibt es erst nach dem Beenden
	x.page(boss, loc+"/print", 409)

	// Teil der Abteilung A finden
	parts, err := x.h.inv.Campaigns().CampaignParts(context.Background(), cid)
	x.must(err)
	var pid string
	for _, pt := range parts {
		if pt.DepartmentID != nil && *pt.DepartmentID == x.dA {
			pid = pt.ID
		}
	}
	if pid == "" {
		t.Fatal("Teil der Abteilung fehlt")
	}
	// Einstellungen: nur Leitung
	if w := x.do(counter, "POST", loc+"/settings", url.Values{"threshold": {"1"}, "pct": {"5"}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("Einstellungen durch Zählenden: HTTP %d", w.Code)
	}
	// Prüfen: nicht der Zählende, nicht Fremde
	x.page(counter, "/inventory/campaigns/part/"+pid+"/review", 403)
	x.page(viewer, "/inventory/campaigns/part/"+pid+"/review", 403)
	if w := x.do(counter, "POST", "/inventory/campaigns/part/"+pid+"/skip", url.Values{"reason": {"nicht noetig weil leer"}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("Auslassen durch Zählenden: HTTP %d", w.Code)
	}
	// Starten: die Prüferin nur in Abteilung hat kein Recht zum Buchen
	w = x.do(revA, "POST", "/inventory/campaigns/part/"+pid+"/start", url.Values{}, nil)
	if _, er := redirectMsg(t, w); er == "" {
		t.Error("Prüferin ohne Recht zum Buchen darf starten")
	}
	// Zählender startet: weiter zur Zählliste
	w = x.do(counter, "POST", "/inventory/campaigns/part/"+pid+"/start", url.Values{"reason": {"Test außerhalb des Zeitfensters"}}, nil)
	if got := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(got, "/inventory/stocktake/") {
		t.Fatalf("starten: HTTP %d → %q (%s)", w.Code, got, w.Body.String())
	}
	// ein Ort in einer laufenden Inventur: die Seite zeigt den Stand
	if out = x.page(counter, loc, 200); !strings.Contains(out, "Wird gezählt") || !strings.Contains(out, "/submit") {
		t.Error("nach dem Start: Stand oder Abgeben fehlt")
	}
	// auslassen geht nur bei „geplant“
	w = x.do(boss, "POST", "/inventory/campaigns/part/"+pid+"/skip", url.Values{"reason": {"nicht noetig weil leer"}}, nil)
	if _, er := redirectMsg(t, w); er == "" {
		t.Error("gestarteter Teil lässt sich auslassen")
	}
}

// submitTestPart startet den Teil der Abteilung A als counter, zählt alle Zeilen und gibt ab.
func submitTestPart(t *testing.T, x *stWeb, ids *[]string, counter, boss string) (cid, pid, sessionPath string) {
	t.Helper()
	form := url.Values{"title": {"GI Blind"}, "stichtag": {"2026-12-31"}, "threshold": {"0"}, "pct": {"100"}}
	w := x.do(boss, "POST", "/inventory/campaigns", form, nil)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("anlegen: HTTP %d", w.Code)
	}
	cid = strings.TrimPrefix(loc, "/inventory/campaigns/")
	*ids = append(*ids, cid)
	parts, err := x.h.inv.Campaigns().CampaignParts(context.Background(), cid)
	x.must(err)
	for _, pt := range parts {
		if pt.DepartmentID != nil && *pt.DepartmentID == x.dA {
			pid = pt.ID
		}
	}
	w = x.do(counter, "POST", "/inventory/campaigns/part/"+pid+"/start", url.Values{"reason": {"Test außerhalb des Zeitfensters"}}, nil)
	sessionPath = w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(sessionPath, "/inventory/stocktake/") {
		t.Fatalf("starten: HTTP %d %q", w.Code, sessionPath)
	}
	out := x.page(counter, sessionPath, 200)
	var items []stocktakeCount
	for _, m := range stRowRe.FindAllStringSubmatch(out, -1) {
		q := "0"
		if m[2] != "" {
			q = "3"
		}
		items = append(items, stocktakeCount{ID: m[1], Seen: m[2], Qty: q})
	}
	x.json("zählen", counter, sessionPath+"/counts", stItems(items...), 200)
	x.json("bestätigen", counter, sessionPath+"/confirm", map[string]any{}, 200)
	w = x.do(counter, "POST", "/inventory/campaigns/part/"+pid+"/submit", url.Values{}, nil)
	if _, er := redirectMsg(t, w); er != "" {
		t.Fatalf("abgeben: %s", er)
	}
	return cid, pid, sessionPath
}

// Blindprüfung: Wer nicht selbst gezählt hat und prüfen darf, sieht in der Zählliste weder Soll noch Ist.
func TestCampaignWebBlindList(t *testing.T) {
	x, ids := newCampaignWeb(t)
	na := x.node("GB-A ", "lagerort", "", x.dA)
	p := x.part("GB-P ", "")
	x.stock(p, na, 3)
	boss := x.person("gbreview", "inventory.review", "inventory.book")
	counter := x.person("gbcount", "inventory.book@"+x.dA)
	x.warm()
	_, _, sp := submitTestPart(t, x, ids, counter, boss)

	if out := x.page(counter, sp, 200); !strings.Contains(out, `data-soll="3"`) || !strings.Contains(out, `data-ist="3"`) {
		t.Error("der Zählende sieht seine Zählung nicht mehr")
	}
	out := x.page(boss, sp, 200)
	if strings.Contains(out, `data-soll="3"`) || strings.Contains(out, `data-ist="3"`) || strings.Contains(out, "st-qty") {
		t.Error("Prüfer sieht Soll oder Ist in der Zählliste")
	}
	if rows := x.page(boss, sp+"?zeilen=1", 200); strings.Contains(rows, `data-soll=\"3\"`) || strings.Contains(rows, `data-ist=\"3\"`) {
		t.Errorf("Prüfer sieht Soll oder Ist in den Zeilen: %.200s", rows)
	}
	x.page(boss, sp+"/countlist", 409)
	x.page(boss, sp+"/protocol", 409)
}
