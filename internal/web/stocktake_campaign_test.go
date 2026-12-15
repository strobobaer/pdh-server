package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/inventory"
)

// Die Seiten der Gesamtinventur lassen sich in allen Modi und das Gesamtprotokoll ohne Fehler aufbauen.
func TestCampaignTemplatesRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	h := &Handler{tmpl: tmpl}
	day := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	c := &inventory.Campaign{ID: "c1", Number: "GI-2026-001", Title: "Jahresinventur", Stichtag: day, Pct: 10, Status: "open"}
	dept := "d1"
	part := &inventory.CampaignPart{ID: "p1", CampaignID: "c1", DepartmentID: &dept, DeptName: "Werk", Status: inventory.PartSubmitted, Drawn: true, DrawN: 3, SampleDone: 1}
	qty := 4.0
	pages := map[string]CampaignPageData{
		"list": {Mode: "list", Campaigns: []*inventory.Campaign{c}, CanManage: true, Today: "2026-12-15"},
		"detail": {Mode: "detail", Campaign: c, CanManage: true, Editable: true, CanFinish: true, StichtagText: "31.12.2026",
			Parts:  []campaignPartView{{CampaignPart: part, StatusLabel: "Abgegeben", CanReview: true, CanReturn: true, DeptShown: "Werk"}},
			Events: []campaignEventView{{Label: "Angelegt", User: "A", At: "15.12.2026 10:00"}}},
		"review": {Mode: "review", Campaign: c, Part: &campaignPartView{CampaignPart: part, DeptShown: "Werk"},
			Rows:       []inventory.ReviewRow{{SampleID: "s1", PartNumber: "T-1", PartName: "Teil", Unit: "Stk", NodeName: "Regal", ReviewQty: &qty}},
			Candidates: []inventory.ReviewCandidate{{ItemID: "i1", PartNumber: "T-2", PartName: "Zwei", NodeName: "Regal"}}},
	}
	for name, d := range pages {
		d.BaseData = BaseData{Lang: "de", Page: "inventory-stocktake", Title: "Gesamtinventur"}
		var buf bytes.Buffer
		t2, err := tmpl.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := t2.ParseFiles("../../web/templates/inventory_campaign.gohtml"); err != nil {
			t.Fatal(err)
		}
		t2 = bindLang(t2, "de")
		if err := t2.ExecuteTemplate(&buf, frameTemplateName(d), d); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(buf.String(), "GI-2026-001") && name != "review" {
			t.Errorf("%s: Nummer fehlt", name)
		}
		if name == "review" && (!strings.Contains(buf.String(), "T-1")) {
			t.Error("Prüfseite: Position fehlt")
		}
	}
	_ = h
	rep := &inventory.CampaignReport{Number: "GI-2026-001", Stichtag: "31.12.2026", Incomplete: true, FinishedAt: day, NextDue: "31.12.2027",
		Parts: []inventory.ReportPart{{Dept: "Werk", Status: "booked", Samples: []inventory.ReportSamp{{Part: "T-1", Node: "Regal", Counted: 3, Review: &qty, Differs: true}}}}}
	var buf bytes.Buffer
	t3, err := tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := t3.ParseFiles("../../web/templates/inventory_campaign_print.gohtml"); err != nil {
		t.Fatal(err)
	}
	t3 = bindLang(t3, "de")
	if err := t3.ExecuteTemplate(&buf, "campaign-print", CampaignPrintData{Lang: "de", C: c, R: rep, SHA: "abc", Valid: true}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "UNVOLLSTÄNDIG") || !strings.Contains(out, "abc") {
		t.Error("Gesamtprotokoll: Kennzeichnung oder Prüfsumme fehlt")
	}
}

// Ein Teil, dessen Orte die Person nicht sehen darf, zeigt im Gesamtprotokoll nur Kopfzeile und Stand.
func TestCampaignHideReportPart(t *testing.T) {
	p := &inventory.ReportPart{Dept: "A", Status: "booked", Positions: 5, Diffs: 2, DiffValue: 12.5, StichtagValue: 100,
		Samples: []inventory.ReportSamp{{ItemID: "i1"}}, Uncounted: []string{"x"}, NewNodes: []string{"y"}, OldDraws: 3}
	hideReportPart(p)
	if !p.Hidden || p.Dept != "A" || p.Status != "booked" {
		t.Errorf("Kopfzeile verloren: %+v", p)
	}
	if len(p.Samples) != 0 || len(p.Uncounted) != 0 || len(p.NewNodes) != 0 || p.Positions != 0 || p.DiffValue != 0 || p.StichtagValue != 0 || p.OldDraws != 0 {
		t.Errorf("Positionen oder Werte sichtbar: %+v", p)
	}
}
