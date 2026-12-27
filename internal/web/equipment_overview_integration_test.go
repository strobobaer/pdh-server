//go:build integration

// Startseite des Bereichs Betriebsmittel (0.82.461): Kacheln und Listen zählen mit derselben Sicht wie die
// verlinkten Seiten. Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Equipment ./internal/web/
package web

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// ticket: offenes Ticket an der Anlage.
func (e *eqEnv) ticket(infra, by, status, title string) {
	e.t.Helper()
	id := e.id(`INSERT INTO tickets (title, description, infrastructure_id, status, priority, created_by)
		VALUES ($1, '', $2::uuid, $3::ticket_status, 'medium', $4::uuid) RETURNING id::text`, title+e.sfx, infra, status, by)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM tickets WHERE id = $1::uuid`, id) })
}

func (e *eqEnv) ctxOf(uid string) (context.Context, *users.User) {
	u := &users.User{ID: uid, Role: users.Role(e.role)}
	return context.WithValue(context.Background(), "user", u), u
}

func (e *eqEnv) overview(uid string) equipmentOverview {
	e.t.Helper()
	ctx, _ := e.ctxOf(uid)
	o, err := e.h.equipmentOverviewFor(e.req("GET", "/", uid, nil).WithContext(ctx))
	if err != nil {
		e.t.Fatal(err)
	}
	return o
}

func (e *eqEnv) widget(uid, typ string) any {
	e.t.Helper()
	d, ok := widgetDef(typ)
	if !ok {
		e.t.Fatalf("%s fehlt", typ)
	}
	ctx, _ := e.ctxOf(uid)
	data, err := d.load(e.h, ctx, uid, WidgetInstance{Type: typ}, e.h.canFn(e.req("GET", "/", uid, nil).WithContext(ctx)))
	if err != nil {
		e.t.Fatal(err)
	}
	return data
}

func TestEquipmentOverview(t *testing.T) {
	e := newEQEnv(t)
	hall, _ := e.asset("EQO-Halle ", "building", "", e.dA)
	car, carName := e.asset("EQO-Stapler ", "vehicle", hall, "")
	hose, hoseName := e.asset("EQO-Schlauch ", "hose", hall, "")
	calm, calmName := e.asset("EQO-Anhaenger ", "trailer", hall, "")
	machine, machineName := e.asset("EQO-Presse ", "plant", hall, "")
	alien, alienName := e.asset("EQO-Fremdwagen ", "vehicle", "", e.dB)

	late := e.duty(car, "inspection", "EQO-Spaet ", -1)
	today := e.duty(car, "inspection", "EQO-Heute ", 0)
	soon := e.duty(hose, "replacement", "EQO-Bald ", 30)
	far := e.duty(hose, "inspection", "EQO-Fern ", 31)
	cyber := e.duty(car, "cybersecurity", "EQO-Cyber ", -3)
	machineDuty := e.duty(machine, "inspection", "EQO-Maschine ", -3)
	alienDuty := e.duty(alien, "inspection", "EQO-Geheim ", -3)

	by := e.user("eqomelder", e.role, false)
	e.ticket(hose, by, "open", "EQO-T1")
	e.ticket(hose, by, "pending", "EQO-T2")
	e.ticket(car, by, "resolved", "EQO-Zu")
	e.ticket(machine, by, "open", "EQO-TM")
	e.ticket(alien, by, "open", "EQO-TF")

	full := e.newFrameUser("eqo", "equipment.view@"+e.dA, "infrastructure.view", "tickets.view", "bereich.betriebsmittel")
	blind := e.newFrameUser("eqob", "equipment.view@"+e.dA, "infrastructure.view", "bereich.betriebsmittel")
	none := e.newFrameUser("eqon", "infrastructure.view", "bereich.betriebsmittel")
	e.warm()
	e.inRepoRoot()

	o := e.overview(full)
	// genau die Zeilen der verlinkten Geräteliste (auch Anlagen ohne Abteilung aus den Grunddaten);
	// weder Maschine noch fremde Abteilung
	list := e.wants(full, equipmentURL+"?liste=1", []string{`data-wa-row="` + calm + `"`},
		[]string{`data-wa-row="` + machine + `"`, `data-wa-row="` + alien + `"`})
	total := strings.Count(list, "data-wa-row=")
	// Die Datenbank teilt sich der Lauf mit anderen Prüfungen (Geräte ohne Abteilung sieht jeder mit dem Recht):
	// gezählt wird deshalb nur an den eigenen Geräten.
	mine := func(o equipmentOverview) (late, soon, busy, open int) {
		for _, d := range o.Devices {
			if d.ID == car || d.ID == hose || d.ID == calm || d.ID == hall {
				late, soon = late+d.Late, soon+d.Soon
				if d.open() > 0 {
					busy, open = busy+1, open+d.open()
				}
			}
		}
		return
	}
	if late, soon, busy, open := mine(o); o.Total != total || late != 1 || soon != 2 || busy != 1 || open != 2 {
		t.Errorf("Zahlen: %d/%d, überfällig %d, bald %d, mit Vorgängen %d, Vorgänge %d", o.Total, total, late, soon, busy, open)
	}
	b := e.overview(blind)
	if late, _, busy, open := mine(b); busy != 0 || open != 0 || late != 1 {
		t.Errorf("ohne Ticketrecht: überfällig %d, mit Vorgängen %d, Vorgänge %d", late, busy, open)
	}
	if o := e.overview(none); o.Total+o.Overdue+o.Soon+o.Busy+o.Open != 0 {
		t.Errorf("ohne equipment.view: %+v", o)
	}

	// Zahl und verlinkte Liste meinen dieselben Datensätze
	base := equipmentDeadlinesURL + "?zweig=geraete&faellig="
	e.wants(full, base+"ueberfaellig", []string{late}, []string{today, soon, far, cyber, machineDuty, alienDuty})
	e.wants(full, base+"bald", []string{today, soon}, []string{late, far, cyber, machineDuty, alienDuty})
	e.wants(full, equipmentURL+"?stand=offen", []string{hoseName, "Geräte mit offenen Vorgängen"},
		[]string{`data-wa-row="` + car + `"`, `data-wa-row="` + calm + `"`, `data-wa-row="` + machine + `"`, alienName})
	e.wants(full, equipmentURL+"?stand=quatsch", []string{carName, hoseName, calmName}, nil)

	// Widgets
	state, ok := e.widget(full, "stat_equipment_state").(*equipmentStateData)
	if !ok || state == nil || state.Total != total || state.Overdue != o.Overdue || state.Soon != o.Soon || state.Busy != o.Busy || state.Open != o.Open {
		t.Errorf("Kacheln: %+v", state)
	}
	hot, _ := e.widget(full, "list_equipment_hot").([]listItem)
	var titles []string
	for _, x := range hot {
		if x.Title == carName || x.Title == hoseName || x.Title == calmName {
			titles = append(titles, x.Title)
		}
	}
	if !slices.Equal(titles, []string{carName, hoseName}) {
		t.Errorf("auffälligste: %v", titles)
	}
	due, _ := e.widget(full, "list_equipment_due").([]listItem)
	titles = nil
	for _, x := range due {
		if strings.HasPrefix(x.Title, "EQO-") {
			titles = append(titles, x.Title)
		}
	}
	if !slices.Equal(titles, []string{late, today, soon, far}) {
		t.Errorf("Fristen: %v", titles)
	}
	if s, _ := e.widget(none, "stat_equipment_state").(*equipmentStateData); s != nil {
		t.Errorf("Kacheln ohne Recht: %+v", s)
	}
	for _, typ := range []string{"list_equipment_hot", "list_equipment_due"} {
		if l, _ := e.widget(none, typ).([]listItem); len(l) != 0 {
			t.Errorf("%s ohne Recht: %+v", typ, l)
		}
	}
	for uid, want := range map[string]bool{full: true, none: false} {
		ctx, _ := e.ctxOf(uid)
		can := e.h.canFn(e.req("GET", "/", uid, nil).WithContext(ctx))
		for _, typ := range []string{"stat_equipment_state", "list_equipment_hot", "list_equipment_due"} {
			d, _ := widgetDef(typ)
			if widgetPermOK(d.Perm, can) != want {
				t.Errorf("%s: erlaubt soll %v sein", typ, want)
			}
		}
	}

	// Startseite des Bereichs
	get := func(uid string) (int, string) {
		w := e.serve("/uebersicht/{area}", e.h.AreaOverviewPage, e.req("GET", "/uebersicht/betriebsmittel", uid, nil))
		return w.Code, w.Body.String()
	}
	code, body := get(full)
	if code != http.StatusOK {
		t.Fatalf("Startseite: %d %s", code, body)
	}
	for _, s := range []string{"Geräte &amp; Fahrzeuge nach Stand", "Auffälligste Geräte", "Nächste Prüffristen der Geräte",
		`href="/uebersicht/betriebsmittel"`, carName} {
		if !strings.Contains(body, s) {
			t.Errorf("Startseite: %q fehlt", s)
		}
	}
	for _, s := range []string{machineName, alienName} {
		if strings.Contains(body, s) {
			t.Errorf("Startseite: %q steht da", s)
		}
	}
	if code, _ := get(none); code != http.StatusForbidden {
		t.Errorf("Startseite ohne Recht: %d", code)
	}
}
