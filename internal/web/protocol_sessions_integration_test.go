//go:build integration

package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Abschnitte im Wartungsprotokoll: gebuchte Zeit nur für die Person, die sie sehen darf, und nie in dem, was gespeichert
// oder für alle abgelegt wird. Eine Station im Bau bleibt dort ohne Namen.
func TestProtocolSessionsSight(t *testing.T) {
	e := newPauseEnv(t)
	e.step(e.max, 0)
	if code, out := e.pause(e.max, map[string]any{"minutes": 25, "start": time.Now().Add(-25 * time.Minute).Format("2006-01-02T15:04"), "note": "Kran gesperrt"}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	tab, err := e.h.maintSessionsTable(e.ctx, e.task)
	e.must(err)
	if len(tab.Rows) != 1 {
		t.Fatalf("%d Abschnitte", len(tab.Rows))
	}
	c := tab.Rows[0].Cells
	if c["who"] != "Max Muster" || c["note"] != "Kran gesperrt" || !strings.Contains(c["time"], "unterbrochen") || !strings.HasPrefix(c["station"], "Station Eins") || c[sessionEntryCell] == "" {
		t.Errorf("Zeile: %v", c)
	}
	if _, ok := c[document.SessionsBooked]; ok {
		t.Error("gebuchte Zeit in den gespeicherten Daten")
	}

	def := document.FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))
	def.Sessions = true
	tpl, err := def.ProtocolTemplate("k", protocol.KindMaintenance, "n")
	e.must(err)
	p := &protocol.Protocol{Kind: protocol.KindMaintenance, Template: tpl, Data: protocol.Data{Tables: map[string]protocol.Table{document.SessionsSource: tab}}}
	// columns: wird „Gebucht“ gedruckt? cells: die Zeile, wie sie gedruckt wird
	view := func(uid string) (bool, map[string]string) {
		t.Helper()
		var tp protocol.Template
		var d protocol.Data
		var err error
		if uid == "" {
			tp, d, err = e.h.protoForView(e.ctx, nil, p)
		} else {
			r := e.req("GET", "/protocols/x/pdf", uid, nil)
			tp, d, err = e.h.protoForView(r.Context(), r, p)
		}
		e.must(err)
		has := false
		for _, el := range tp.Body {
			for _, col := range el.Columns {
				has = has || el.Source == document.SessionsSource && col.Key == document.SessionsBooked
			}
		}
		cells := d.Tables[document.SessionsSource].Rows[0].Cells
		if cells[sessionEntryCell] != "" || cells[sessionInfraCell] != "" {
			t.Error("Kennungen gehen in den Ausdruck")
		}
		return has, cells
	}
	if has, c := view(e.max); !has || c[document.SessionsBooked] != "25min" {
		t.Errorf("eigene Zeit: %v %v", has, c)
	}
	if _, c := view(e.eva); c[document.SessionsBooked] != "" || c["who"] != "Max Muster" {
		t.Errorf("Eva sieht die Zeit von Max: %v", c)
	}
	if has, c := view(""); has || c[document.SessionsBooked] != "" {
		t.Errorf("abgelegtes PDF mit gebuchter Zeit: %v %v", has, c)
	}
	if p.Data.Tables[document.SessionsSource].Rows[0].Cells[sessionEntryCell] == "" {
		t.Error("gespeicherte Daten verändert")
	}
	// Schalter aus: unverändert
	p.Template = protocol.Builtin(protocol.KindMaintenance)
	if tp, _, err := e.h.protoForView(e.ctx, nil, p); err != nil || document.PrintsSessions(tp) {
		t.Errorf("ohne Schalter: %v", err)
	}
	p.Template = tpl

	project := e.id(`INSERT INTO projects (name, status, created_by) VALUES ($1, 'active', $2::uuid) RETURNING id::text`, "Bau "+e.sfx, e.uid)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, e.st1)
	e.h.forgetConstruction()
	t.Cleanup(e.h.forgetConstruction)
	if _, c := view(""); c["station"] != constructionNeutralName {
		t.Errorf("Station im Bau: %q", c["station"])
	}
}
