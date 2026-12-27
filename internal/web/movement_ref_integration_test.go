//go:build integration

// Vorgänge im Text einer Lagerbewegung (0.82.106): Titel, Verweis, Kennung und Notiz eines Vorgangs stehen auf
// Lagerbewegungen (samt Detail, Suche und Export), Teileseite, Kurzansicht, Lagerort und an der Schnittstelle nur
// für Personen, die ihn sehen dürfen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MovementRef ./internal/web/
package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"pdh/pkg/testdb"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/middleware"
)

type mrRec struct{ kind, label, table, title, id string }

// mrEnv: ein Teil an einem Ort der Abteilung A mit Buchungen auf Vorgänge und eine Anlage der Abteilung B.
type mrEnv struct {
	*stAPI
	part, node, plant, plantName string
	recs                         []mrRec // vorhanden
	gone                         mrRec   // Ticket, inzwischen gelöscht
	roles                        map[string]string
	blind, near, seer            string // ohne Vorgangsrechte; Vorgangsrechte nur in A; überall
	keeper                       string // Lager in A und B, sonst keine Rechte
	total                        int
}

func newMREnv(t *testing.T) *mrEnv {
	a := newSTAPI(t)
	e := &mrEnv{stAPI: a, roles: map[string]string{}}
	var bookers []string
	t.Cleanup(func() { // die Buchenden gehen erst, wenn ihre Bewegungen weg sind
		bg := context.Background()
		_ = testdb.PurgeStock(bg, a.pool, testdb.Scope{Parts: []string{e.part}})
		_, _ = a.pool.Exec(bg, `DELETE FROM users WHERE id = ANY($1::uuid[])`, bookers)
	})
	e.plantName = "MR-ANLAGE " + a.sfx
	e.plant = a.plant("MR-ANLAGE ", a.dB)
	e.node, e.part = a.node("MR-Fach ", "fach", "", a.dA), a.part("MR-Teil ", "")
	a.stock(e.part, e.node, 100)
	other := a.person("mrot")
	// Rolle mit Abteilung A: mit Ansichtsrechten nur in A bleiben die Vorgänge aus B verborgen
	roleA := "mrrolle" + a.sfx
	a.exec(`INSERT INTO roles (key, label, level, department_id) VALUES ($1, 'MR', 10, $2::uuid)`, roleA, a.dA)
	t.Cleanup(func() { _, _ = a.pool.Exec(context.Background(), `DELETE FROM roles WHERE key = $1`, roleA) })
	person := func(name, role string, grants ...string) string {
		uid := a.user(name, role, false)
		for _, g := range grants {
			perm, dept, _ := strings.Cut(g, "@")
			a.grant(uid, perm, dept, true)
		}
		e.roles[uid] = role
		return uid
	}
	in := "@" + a.dA
	e.blind = person("mrbl", roleA, "inventory.view"+in)
	e.near = person("mrne", roleA, "inventory.view"+in, "faults.view"+in, "tickets.view"+in, "maintenance.view"+in, "infrastructure.view"+in, "tasks.view"+in)
	e.seer = person("mrse", a.role, "inventory.view"+in, "faults.view", "tickets.view", "maintenance.view", "infrastructure.view", "tasks.view")
	e.keeper = person("mrke", a.role, "inventory.view"+in, "inventory.book@"+a.dB)
	bookers = []string{other, e.blind}
	a.warm()

	e.recs = []mrRec{{"fault", "Störung", "faults", "MR-GEHEIM-STOERUNG", ""}, {"ticket", "Ticket", "tickets", "MR-GEHEIM-TICKET", ""},
		{"task", "Aufgabe", "tasks", "MR-GEHEIM-AUFGABE", ""}, {"maintenance_task", "Wartung", "maintenance_tasks", "MR-GEHEIM-WARTUNG", ""}}
	e.gone = mrRec{"ticket", "Ticket", "tickets", "MR-GEHEIM-WEG", ""}
	create := func(r *mrRec) {
		status, extra, val := "open", "", ""
		if r.kind == "fault" {
			status = "detected"
		}
		if r.kind == "maintenance_task" {
			extra, val = ", due_date", ", NOW()"
		}
		r.title += " " + a.sfx
		r.id = a.id(`INSERT INTO `+r.table+` (title, status, infrastructure_id, created_by`+extra+`)
			VALUES ($1, '`+status+`', $2::uuid, $3::uuid`+val+`) RETURNING id::text`, r.title, e.plant, other)
	}
	t.Cleanup(func() { // ohne Rückbuchung lösen, sonst bleiben Teil und Ort liegen
		bg := context.Background()
		_ = testdb.PurgeStock(bg, a.pool, testdb.Scope{Parts: []string{e.part}}) // Buchungen weg, sonst bleiben die Vorgänge stehen
		for _, r := range append([]mrRec{e.gone}, e.recs...) {
			if r.id == "" {
				continue
			}
			tbl, col := r.kind+"_pending_parts", r.kind+"_id"
			if r.kind == "maintenance_task" {
				col = "task_id"
			}
			_, _ = a.pool.Exec(bg, `UPDATE `+tbl+` SET reserved = false WHERE `+col+` = $1::uuid`, r.id)
			_, _ = a.pool.Exec(bg, `DELETE FROM `+r.table+` WHERE id = $1::uuid`, r.id)
		}
		_, _ = a.pool.Exec(bg, `UPDATE infrastructure_pending_parts SET reserved = false WHERE infrastructure_id = $1::uuid`, e.plant)
	})
	for i := range e.recs {
		create(&e.recs[i])
	}
	create(&e.gone)
	book := func(uid, kind, id, ref, notes string) {
		in := &inventory.BookMovementInput{PartID: e.part, Type: inventory.MovementOut, Qty: 1, StorageNodeID: e.node, Reference: ref, Notes: notes}
		bookTarget{Kind: kind, ID: id}.apply(in)
		_, err := e.h.inv.Book(e.ctx, in, uid)
		e.must(err)
	}
	reserve := func(kind, id string) string {
		rid, err := e.h.inv.Reserve(e.ctx, kind, id, e.part, e.node, 1, other)
		e.must(err)
		return rid
	}
	for _, r := range append([]mrRec{e.gone}, e.recs...) {
		closing := r.label // Text beim Abschluss
		if r.kind == "maintenance_task" {
			closing = "Wartungsauftrag"
		}
		book(other, r.kind, r.id, "Entnahme · "+r.label+": "+r.title, "MR-NOTIZ "+r.kind)
		book(other, r.kind, r.id, closing+" "+r.id, "")
		back := reserve(r.kind, r.id)
		reserve(r.kind, r.id)
		_, err := e.h.inv.ReturnReservation(e.ctx, r.kind, r.id, back, 0, other)
		e.must(err)
	}
	book(other, "fault", e.recs[0].id, "MR-GEHEIM-FREI zur Presse", "")
	book(e.blind, "fault", e.recs[0].id, "Entnahme · Störung: "+e.recs[0].title, "MR-EIGENE")
	book(other, "infrastructure", e.plant, "Entnahme · Anlage: "+e.plantName, "MR-NOTIZ Anlage")
	reserve("infrastructure", e.plant)
	book(other, "", "", "Freier Text MR", "Freie Notiz MR")
	e.must(testdb.DropRecord(e.ctx, a.pool, "tickets", e.gone.id)) // bucht die Reservierung zurück, löst die Verknüpfung (nur im Test; produktiv wird verworfen)
	e.must(a.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM stock_movements WHERE part_id = $1::uuid`, e.part).Scan(&e.total))
	e.inRepoRoot()
	return e
}

// plantID: Anlage unter einer anderen.
func (e *mrEnv) plantID(name, dept, parent string) string {
	e.t.Helper()
	id := e.srEnv.plant(name, dept)
	e.exec(`UPDATE infrastructure SET parent_id = $2::uuid WHERE id = $1::uuid`, id, parent)
	return id
}

func (e *mrEnv) page(uid, pattern string, fn http.HandlerFunc, path string) string {
	e.t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	ctx := context.WithValue(r.Context(), "user", &users.User{ID: uid, Role: users.Role(e.roles[uid])})
	w := e.serve(pattern, fn, r.WithContext(context.WithValue(ctx, middleware.UserIDKey, uid)))
	if w.Code != http.StatusOK {
		e.t.Fatalf("%s: HTTP %d %.300s", path, w.Code, w.Body.String())
	}
	return html.UnescapeString(w.Body.String())
}

func (e *mrEnv) moves(uid, query string) string {
	e.t.Helper()
	return e.page(uid, "/inventory/movements", e.h.InventoryMovementsPage, "/inventory/movements?teil="+e.part+query)
}

// found: Zeilen im Export zu einer Suche.
func (e *mrEnv) found(uid, q string) int {
	e.t.Helper()
	return len(csvRows(e.t, e.moves(uid, "&export=csv&q="+url.QueryEscape(q))))
}

// places: alle Ausgabestellen einer Person.
func (e *mrEnv) places(uid string) map[string]string {
	e.t.Helper()
	out := map[string]string{"CSV": e.moves(uid, "&export=csv"), "Liste": e.moves(uid, "")}
	var b strings.Builder
	var ids []string
	e.must(e.pool.QueryRow(e.ctx, `SELECT array_agg(id::text) FROM stock_movements WHERE part_id = $1::uuid`, e.part).Scan(&ids))
	for _, id := range ids {
		b.WriteString(e.moves(uid, "&sel="+id))
	}
	out["Detail"] = b.String()
	out["Teileseite"] = e.page(uid, "/inventory/{id}", e.h.PartDetailPage, "/inventory/"+e.part)
	out["Kurzansicht"] = e.page(uid, "/inventory/{id}/brief", e.h.PartBrief, "/inventory/"+e.part+"/brief")
	out["Lagerort"] = e.page(uid, "/storage/{id}", e.h.StorageDetailPage, "/storage/"+e.node)
	out["Schnittstelle"], _ = e.apiGet(uid, "/inventory/"+e.part+"/movements", 200)
	return out
}

func TestMovementRefHidden(t *testing.T) {
	e := newMREnv(t)
	secrets := []string{"GEHEIM", "MR-NOTIZ", "Anlage: " + e.plantName, e.gone.id}
	for _, r := range e.recs {
		secrets = append(secrets, r.id)
	}
	for name, uid := range map[string]string{"ohne Vorgangsrechte": e.blind, "Vorgangsrechte nur in A": e.near} {
		for place, body := range e.places(uid) {
			for _, s := range secrets {
				if i := strings.Index(body, s); i >= 0 {
					t.Errorf("%s, %s: %q in der Ausgabe: …%s…", name, place, s, body[max(0, i-120):min(len(body), i+60)])
				}
			}
			// die Anlage der anderen Abteilung steht nirgends beim Namen, auch nicht in Spalte und Gruppen
			if i := strings.Index(body, e.plantName); i >= 0 {
				t.Errorf("%s, %s: Name der Anlage: …%s…", name, place, body[max(0, i-120):min(len(body), i+60)])
			}
			if strings.Contains(body, e.plant) { // auch nicht im onclick einer Taste
				t.Errorf("%s, %s: Kennung der Anlage", name, place)
			}
			if place == "Liste" || place == "Detail" || place == "CSV" || place == "Teileseite" {
				if !strings.Contains(body, movesForeign) || strings.Contains(body, "Anlage (kein Zugriff)") {
					t.Errorf("%s, %s: nicht einheitlich %q", name, place, movesForeign)
				}
			}
			if place == "Teileseite" && (strings.Contains(body, "pdhConsumeReservation('") || strings.Count(body, "Störung (kein Zugriff)") < 3) {
				t.Errorf("%s, %s: Taste „Verbraucht“ an der fremden Anlage oder Bezug nicht einheitlich", name, place)
			}
			if place == "Kurzansicht" || place == "Liste" { // dort steht keine Referenz
				continue
			}
			for _, want := range []string{"Reservierung · Störung", "Entnahme · Ticket", "Reservierung · Aufgabe", "Entnahme · Wartung",
				"Rückbuchung Reservierung · Störung", "Entnahme · Anlage", "Freier Text MR"} {
				if !strings.Contains(body, want) {
					t.Errorf("%s, %s: ohne %q", name, place, want)
				}
			}
			if place == "Lagerort" { // ohne Notizen
				continue
			}
			if got := strings.Contains(body, "MR-EIGENE"); got != (uid == e.blind) {
				t.Errorf("%s, %s: Notiz der eigenen Buchung da = %v", name, place, got)
			}
			if !strings.Contains(body, "Freie Notiz MR") {
				t.Errorf("%s, %s: Notiz ohne Vorgang fehlt", name, place)
			}
		}
		// die Suche findet die Zeilen über nichts, was die Person nicht sieht
		for _, q := range []string{"GEHEIM", "MR-NOTIZ", e.recs[0].id, e.gone.id, e.plantName} {
			if n := e.found(uid, q); n != 0 {
				t.Errorf("%s, Suche %q: %d Zeilen, erwartet keine", name, q, n)
			}
		}
		// Gruppen: alles an fremden Anlagen zusammen, ohne Verweis; der Filter verrät nicht, was dort liegt
		var foreign int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM stock_movements sm`+movesRefJoins+` WHERE sm.part_id = $1::uuid AND `+movesEffSQL+` = $2::uuid`, e.part, e.plant).Scan(&foreign))
		if head := fmt.Sprintf(`%s<span class="lb-count">%d</span>`, movesForeign, foreign); strings.Count(e.moves(uid, ""), head) != 1 {
			t.Errorf("%s: Gruppenkopf %q fehlt", name, head)
		}
		if n := len(csvRows(t, e.moves(uid, "&export=csv&anlage="+e.plant))); n != 0 {
			t.Errorf("%s, Filter auf die fremde Anlage: %d Zeilen", name, n)
		}
		if n := e.found(uid, "Freie Notiz MR"); n != 1 {
			t.Errorf("%s, Suche nach sichtbarer Notiz: %d Zeilen", name, n)
		}
	}
	if n := e.found(e.blind, "MR-EIGENE"); n != 1 {
		t.Errorf("Suche nach der eigenen Notiz: %d Zeilen", n)
	}
	// Verbergen ändert die Anzahl nicht
	for name, uid := range map[string]string{"ohne Rechte": e.blind, "nur in A": e.near, "überall": e.seer} {
		if n := len(csvRows(t, e.moves(uid, "&export=csv"))); n != e.total {
			t.Errorf("%s: %d Zeilen, erwartet %d", name, n, e.total)
		}
	}
}

func TestMovementRefVisible(t *testing.T) {
	e := newMREnv(t)
	raw := regexp.MustCompile(`(Störung|Ticket|Aufgabe|Wartung|Wartungsauftrag|Anlage) [0-9a-f]{8}-[0-9a-f]{4}-`)
	for place, body := range e.places(e.seer) {
		if m := raw.FindString(body); m != "" {
			t.Errorf("%s: rohe Kennung %q", place, m)
		}
		if place == "Kurzansicht" {
			continue
		}
		for _, r := range e.recs {
			want := []string{r.label + ": " + r.title}
			if place != "Liste" {
				want = append(want, "Reservierung · "+r.label+": "+r.title, "Entnahme · "+r.label+": "+r.title, "Rückbuchung Reservierung · "+r.label+": "+r.title)
			}
			for _, w := range want {
				if !strings.Contains(body, w) {
					t.Errorf("%s: ohne %q", place, w)
				}
			}
		}
		if place == "Liste" {
			continue
		}
		for _, w := range []string{"Entnahme · Ticket: " + e.gone.title, "Reservierung · Ticket", "MR-GEHEIM-FREI", "Entnahme · Anlage: " + e.plantName, "Reservierung · Anlage: " + e.plantName} {
			if !strings.Contains(body, w) {
				t.Errorf("%s: ohne %q", place, w)
			}
		}
		if place != "Lagerort" && !strings.Contains(body, "MR-NOTIZ fault") {
			t.Errorf("%s: Notiz fehlt", place)
		}
	}
	part := e.page(e.seer, "/inventory/{id}", e.h.PartDetailPage, "/inventory/"+e.part)
	for _, w := range []string{`href="/faults/` + e.recs[0].id + `"`, `href="/infrastructure/` + e.plant + `"`} {
		if strings.Count(part, w) < 3 { // Reservierungen, Bewegungen, Verwendung
			t.Errorf("Teileseite: %d× %s", strings.Count(part, w), w)
		}
	}
	for q, n := range map[string]int{
		"GEHEIM-STOERUNG": 7, e.gone.title: 1, "MR-NOTIZ fault": 1, "GEHEIM-FREI": 1, "Reservierung · Anlage": 1, "Reservierung Anlage": 0,
		e.recs[0].id: 0, e.gone.id: 0, // eine rohe Kennung steht nirgends mehr
	} {
		if got := e.found(e.seer, q); got != n {
			t.Errorf("Suche %q: %d Zeilen, erwartet %d", q, got, n)
		}
	}
}

// Suche und Anzeige: Für jede Person findet ein Suchwort genau die Zeilen, in denen es in Teil, Anlage, Vorgang,
// Referenz oder Notiz steht. So laufen movementRefText und movesShownSQL nicht auseinander, und die Suche verrät nichts.
func TestMovementRefSearchMatchesDisplay(t *testing.T) {
	e := newMREnv(t)
	sub := e.plantID("MR-UNTER ", e.dA, e.plant) // sichtbare Anlage unter der fremden: der Pfad nennt beide
	add := func(ref, notes, col, id string) {
		t.Helper()
		cols, vals := "", ""
		args := []any{e.part, e.node, ref, notes, e.by}
		if col != "" {
			cols, vals = ", "+col, ", $6::uuid"
			args = append(args, id)
		}
		e.exec(`INSERT INTO stock_movements (id, part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes, created_by`+cols+`)
			VALUES (pdh_uuid_v7(), $1::uuid, 'out', 1, 2, 1, $2::uuid, NULLIF($3,''), $4, $5::uuid`+vals+`)`, args...)
	}
	fault, ticket := e.recs[0], e.recs[1]
	add("", "MR-leer · aus Reservierung", "fault_id", fault.id)
	add("Entnahme für Müller", "", "ticket_id", ticket.id)
	add("Reservierung Störung "+unknownUUID, "aus Reservierung", "ticket_id", ticket.id) // umgewandelt
	add("siehe Ticket "+unknownUUID, "", "fault_id", fault.id)
	add("Wartungsauftrag "+unknownUUID, "MR-Wartungsnotiz", "", "")
	add("Reservierung Anlage "+unknownUUID, "", "", "")
	add("Rückgabe · Anlage: MR-verschrottet", "MR-Schrottnotiz", "", "")
	add("Störung: Pumpe geliefert", `100 % _neu_ \ x`, "", "")
	add("Ausbuchung · Anlage: alter Name", "MR-Unternotiz", "infrastructure_id", sub)
	add(movesReturnText, "MR-Rücknotiz", "", "")
	add(movesReturnText, "MR-Rücknotiz · aus Reservierung", "", "")

	text := func(r []string) string { // Spalten wie im Export: 2 Teil, 8 Anlage, 9 Vorgang, 10 Titel, 12 Referenz, 13 Notiz
		rec := r[9]
		switch {
		case r[10] == movesNoAccess:
			rec += " (" + movesNoAccess + ")"
		case rec != "":
			rec += ": " + r[10]
		}
		return strings.ToLower(strings.Join([]string{r[2], r[8], rec, r[12], r[13]}, "\n"))
	}
	all := func(uid, query string) [][]string { return csvRows(t, e.moves(uid, "&export=csv"+query)) }
	// Suchwörter: feste, alles was irgendwer an irgendeiner Zeile sieht, und die Kennungen
	words := map[string]bool{"Entnahme": true, "ticket": true, "Rückbuchung Reservierung": true, "Reservierung · Störung": true, "Reservierung Störung": true,
		"Entnahme ·": true, "· Störung": true, "Störung (": true, movesNoAccess: true, movesForeign: true, "einer anderen": true, "MR-ANLAGE " + e.sfx + " › MR": true,
		"%": true, "_": true, "\\": true, "Wartungsauftrag": true, unknownUUID: true, fault.id: true, e.gone.id: true, e.plant: true, "Störung: " + fault.title: true, "gibt es nicht": true}
	persons := map[string]string{"ohne Rechte": e.blind, "nur in A": e.near, "überall": e.seer, "Lager in A und B": e.keeper}
	rows := map[string][][]string{}
	for name, uid := range persons {
		rows[name] = all(uid, "")
		for _, r := range rows[name] {
			for _, c := range []int{2, 8, 10, 12, 13} {
				words[r[c]] = true
				for _, w := range strings.Fields(r[c]) {
					words[w] = true
				}
			}
		}
	}
	delete(words, "")
	if len(words) < 60 {
		t.Fatalf("nur %d Suchwörter", len(words))
	}
	for name, uid := range persons {
		for w := range words {
			var want, got []string
			for _, r := range rows[name] {
				if strings.Contains(text(r), strings.ToLower(w)) {
					want = append(want, strings.Join(r, ";"))
				}
			}
			for _, r := range all(uid, "&q="+url.QueryEscape(w)) {
				got = append(got, strings.Join(r, ";"))
			}
			sort.Strings(want)
			sort.Strings(got)
			if !slices.Equal(want, got) {
				t.Errorf("%s, %q: %d Zeilen zeigen es, %d gefunden", name, w, len(want), len(got))
			}
		}
	}
}

// W5: Rückbuchung einer Reservierung, deren Vorgang es nicht mehr gibt: Welche Art es war, steht nirgends mehr. Die
// Notiz kann aus dem Vorgang stammen und steht deshalb nur bei der eigenen Buchung – auf jeder Seite, in der Suche
// und im Export. Der Vermerk des Programms bleibt.
func TestMovementRefReturnGone(t *testing.T) {
	e := newMREnv(t)
	for by, notes := range map[string]string{e.by: "MR-RUECKNOTIZ Presse 7 klemmt", e.blind: "MR-EIGENRUECK"} {
		e.exec(`INSERT INTO stock_movements (id, part_id, type, qty, qty_before, qty_after, storage_node_id, reference, notes, created_by)
			VALUES (pdh_uuid_v7(), $1::uuid, 'unreserve', 1, 1, 2, $2::uuid, $3, $4, $5::uuid)`, e.part, e.node, movesReturnText, notes, by)
	}
	for name, uid := range map[string]string{"ohne Rechte": e.blind, "nur in A": e.near, "überall": e.seer} {
		for place, body := range e.places(uid) {
			if strings.Contains(body, "MR-RUECKNOTIZ") {
				t.Errorf("%s, %s: Notiz der Rückbuchung zu sehen", name, place)
			}
			if place == "Lagerort" || place == "Kurzansicht" || place == "Liste" { // ohne Notizen
				continue
			}
			if got := strings.Contains(body, "MR-EIGENRUECK"); got != (uid == e.blind) {
				t.Errorf("%s, %s: eigene Notiz da = %v", name, place, got)
			}
			if !strings.Contains(body, movesGoneText) {
				t.Errorf("%s, %s: ohne %q", name, place, movesGoneText)
			}
		}
		for q, n := range map[string]int{"MR-RUECKNOTIZ": 0, "Presse 7": 0, movesGoneText: 1} {
			if got := e.found(uid, q); got != n {
				t.Errorf("%s, Suche %q: %d Zeilen, erwartet %d", name, q, got, n)
			}
		}
	}
}

// Anlage der eigenen Lager-Abteilung: Referenz und Notiz auch ohne „Anlagen ansehen“; Vorgänge bleiben verborgen.
func TestMovementRefStockDept(t *testing.T) {
	e := newMREnv(t)
	for place, body := range e.places(e.keeper) {
		if strings.Contains(body, "GEHEIM-STOERUNG") || strings.Contains(body, "GEHEIM-TICKET") || strings.Contains(body, "MR-NOTIZ fault") || strings.Contains(body, movesForeign) {
			t.Errorf("%s: Vorgang sichtbar oder eigene Anlage neutral", place)
		}
		if place == "Kurzansicht" {
			continue
		}
		want := []string{e.plantName}
		if place != "Liste" {
			want = append(want, "Entnahme · Anlage: "+e.plantName, "Reservierung · Anlage: "+e.plantName, "Entnahme · Störung")
		}
		if place != "Liste" && place != "Lagerort" {
			want = append(want, "MR-NOTIZ Anlage")
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: ohne %q", place, w)
			}
		}
	}
	if n := e.found(e.keeper, "MR-NOTIZ Anlage"); n != 1 {
		t.Errorf("Suche nach der Notiz: %d Zeilen", n)
	}
	if n := len(csvRows(t, e.moves(e.keeper, "&export=csv&anlage="+e.plant))); n == 0 {
		t.Error("Filter auf die eigene Anlage: keine Zeilen")
	}
}

// Rechte nicht lesbar: nur die Art; an der Schnittstelle ohne Verdrahtung kein Text.
func TestMovementRefFailClosed(t *testing.T) {
	e := newMREnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", "/", nil)
	u := &users.User{ID: e.near, Role: users.Role(e.roles[e.near])}
	if s, err := e.h.movesRefSightFor(r.WithContext(context.WithValue(ctx, "user", u))); err == nil || s.infra || len(s.refKinds) != 0 {
		t.Errorf("Rechte nicht ladbar: %+v %v", s, err)
	}
	moves := e.h.partMovements(e.ctx, movesRefSight{}, e.part, nil, 150, "new")
	if len(moves) != e.total {
		t.Errorf("ohne Sicht: %d Bewegungen, erwartet %d", len(moves), e.total)
	}
	for _, m := range moves {
		if strings.Contains(m.Reference+m.Notes+m.RecordLabel, "GEHEIM") || m.RecordURL != "" {
			t.Errorf("ohne Sicht: %+v", m)
		}
	}
	path := "/inventory/" + e.part + "/movements"
	e.ih.MovementTexts = nil
	if body, _ := e.apiGet(e.seer, path, 200); strings.Contains(body, `"reference"`) || strings.Contains(body, `"notes"`) || !strings.Contains(body, e.part) {
		t.Errorf("nicht verdrahtet: %.400s", body)
	}
	e.ih.MovementTexts = func(*http.Request, []*inventory.StockMovement) error { return context.DeadlineExceeded }
	if body, _ := e.apiGet(e.seer, path, 500); strings.Contains(body, "GEHEIM") {
		t.Errorf("Fehler: %.400s", body)
	}
}
