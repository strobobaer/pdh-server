package web

import "pdh/internal/modules/document"

// shiftDocTemplate ist, was das Dokument „Schichtplan“ um das Planraster steuert.
// Das Raster selbst zeichnet weiter renderShiftPDF.
type shiftDocTemplate struct {
	Title          string
	Logo           bool
	Company        bool
	Address        bool
	Stand          bool
	Filters        bool
	Responsible    bool
	Legal          bool
	PageNumbers    bool
	LegendUnder    bool
	LegendVacation bool
	LegendExternal bool
	LegendPending  bool
	LegendDraft    bool
}

func shiftDocTemplateFromPlan(p document.PlanSpec) shiftDocTemplate {
	has := func(k string) bool {
		for _, l := range p.Legend {
			if l == k {
				return true
			}
		}
		return false
	}
	return shiftDocTemplate{
		Title: p.Title, Logo: p.Logo, Company: p.Company, Address: p.Address,
		Stand: p.Stand, Filters: p.Filters, Responsible: p.Responsible,
		Legal: p.Legal, PageNumbers: p.PageNumbers,
		LegendUnder: has("under"), LegendVacation: has("vacation"), LegendExternal: has("external"),
		LegendPending: has("pending"), LegendDraft: has("draft"),
	}
}

// shiftDocTemplateDefault entspricht dem Schichtplan-PDF vor dem Dokumentenmodell.
var shiftDocTemplateDefault = shiftDocTemplateFromPlan(document.DefaultPlanSpec())
