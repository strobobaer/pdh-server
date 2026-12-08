//go:build integration

package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

// f3PartnerData: Titel der Vorgänge, die f3PartnerSetup angelegt hat.
type f3PartnerData struct {
	partner                                     string
	okTicket, noTicket, okTask, noTask, okFault string
	noFault                                     string
}

// f3PartnerSetup: Hersteller mit einer sichtbaren Anlage (Halle) und einer im Bau (Presse), je ein
// Ticket, eine Aufgabe und eine Störung an beiden samt Zuweisung des Partners.
func f3PartnerSetup(e *b5Env) f3PartnerData {
	e.t.Helper()
	d := f3PartnerData{}
	d.partner = e.id(`INSERT INTO business_partners (name, kind) VALUES ($1, 'manufacturer') RETURNING id::text`, "F3 Partner "+e.sfx)
	e.exec(`UPDATE infrastructure SET manufacturer_id = $1::uuid WHERE id = ANY($2::uuid[])`, d.partner, []string{e.halle, e.presse})
	d.okTicket, d.noTicket = "F3 Ticket sichtbar "+e.sfx, "F3 Ticket gesperrt "+e.sfx
	d.okTask, d.noTask = "F3 Aufgabe sichtbar "+e.sfx, "F3 Aufgabe gesperrt "+e.sfx
	d.okFault, d.noFault = "F3 Stoerung sichtbar "+e.sfx, "F3 Stoerung gesperrt "+e.sfx
	ins := func(kind, title, infra string) {
		var id string
		switch kind {
		case "ticket":
			id = e.id(`INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id) VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, title, e.creator, infra)
		case "task":
			id = e.id(`INSERT INTO tasks (title, status, created_by, infrastructure_id) VALUES ($1, 'open', $2::uuid, $3::uuid) RETURNING id::text`, title, e.creator, infra)
		case "fault":
			id = e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by) VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, title, infra, e.creator)
		}
		if kind != "fault" { // die Störungen stehen nur über die Anlage (partnerInfraFaults) und die Auswahl da
			e.exec(`INSERT INTO record_external_parties (ref_type, ref_id, role, kind, name, partner_id) VALUES ($1, $2::uuid, 'assigned', 'company', 'X', $3::uuid)`, kind, id, d.partner)
		}
	}
	ins("ticket", d.okTicket, e.halle)
	ins("ticket", d.noTicket, e.presse)
	ins("task", d.okTask, e.halle)
	ins("task", d.noTask, e.presse)
	ins("fault", d.okFault, e.halle)
	ins("fault", d.noFault, e.presse)
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_external_parties WHERE partner_id = $1::uuid`, d.partner)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET manufacturer_id = NULL WHERE id = ANY($1::uuid[])`, []string{e.halle, e.presse})
		for _, tb := range []string{"faults", "tickets", "tasks"} {
			_, _ = e.pool.Exec(bg, `DELETE FROM `+tb+` WHERE title LIKE 'F3 %' || $1`, e.sfx)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM business_partners WHERE id = $1::uuid`, d.partner)
	})
	return d
}

// R2 + R3 + K2: die Partnerseite bei einer Person, deren Rolle an eine Abteilung gebunden ist
// (s.All = false). Je Helfer einzeln: sichtbare Zuweisungen bleiben (kein Vorrangfehler im OR), die
// Aufgaben-Beteiligtenklausel läuft ohne Aliaskonflikt, gesperrte fehlen; die Zähler der Liste
// zählen wie die Detailseite.
func TestConstructionFinal3PartnerLimited(t *testing.T) {
	e, h, _ := newFinalEnv(t)
	lim := f3Limited(e, "f3pl", "infrastructure.view", "tickets.view", "faults.view", "tasks.view", "directory.view")
	d := f3PartnerSetup(e)
	h.forgetConstruction()
	u, err := h.users.GetByID(e.ctx, lim)
	e.must(err)
	r := withUser(httptest.NewRequest("GET", "/directory/"+d.partner, nil), u)
	ctx := r.Context()
	if sc := h.partnerScope(ctx); sc == nil || sc.All {
		t.Fatalf("Testaufbau: Person ist nicht auf eine Abteilung begrenzt: %+v", sc)
	}
	check := func(label, text string, want, no []string) {
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q fehlt", label, w)
			}
		}
		for _, w := range no {
			if strings.Contains(text, w) {
				t.Errorf("%s: %q darf nicht erscheinen", label, w)
			}
		}
	}
	var sb strings.Builder
	records := h.partnerRecords(r, d.partner)
	for _, row := range records {
		sb.WriteString(row.Title + "|")
	}
	check("partnerRecords", sb.String(), []string{d.okTicket, d.okTask}, []string{d.noTicket, d.noTask})
	sb.Reset()
	for _, g := range h.partnerRecordOptions(r) {
		for _, o := range g.Options {
			sb.WriteString(o.Label + "|")
		}
	}
	check("partnerRecordOptions", sb.String(), []string{d.okTicket, d.okTask, d.okFault}, []string{d.noTicket, d.noTask, d.noFault})
	sb.Reset()
	for _, row := range h.partnerInfraFaults(ctx, d.partner) {
		sb.WriteString(row.Title + "|")
	}
	check("partnerInfraFaults", sb.String(), []string{d.okFault}, []string{d.noFault})
	sb.Reset()
	infraRows := h.partnerInfra(ctx, d.partner)
	for _, row := range infraRows {
		sb.WriteString(row.Name + "|")
	}
	check("partnerInfra", sb.String(), []string{"B5 Halle"}, []string{"B5 Presse"})
	// K2: Zähler der Liste wie die Detailseite
	rows, err := h.partnerListRows(r, []string{"bp.id::text = $2"}, []any{partnerContractWarnDays, d.partner})
	e.must(err)
	if len(rows) != 1 {
		t.Fatalf("Liste: %d Zeilen", len(rows))
	}
	if want := len(infraRows); rows[0].InfraCount != want {
		t.Errorf("Liste zählt %d Anlagen, die Detailseite zeigt %d", rows[0].InfraCount, want)
	}
	if want := len(records); rows[0].RecordCount != want {
		t.Errorf("Liste zählt %d Zuweisungen, die Detailseite zeigt %d", rows[0].RecordCount, want)
	}
}
