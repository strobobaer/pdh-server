//go:build integration

// Ablehnungen im Lager und am Vorgang nennen nie den Text der Datenbank (Fixrunde 1 zu Aufgabe 5, 0.82.106).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "TestNoDBTextInRefusals|TestPlantReservationUnreadable" ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/storage"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/pkg/database"
)

// brokenHandler: Handler, dessen Datenbank die Tabelle hinter sich verdeckt (create legt sie im Schema %s an).
func (e *srEnv) brokenHandler(name, create string) *Handler {
	e.t.Helper()
	schema := "db" + e.sfx + name
	e.exec(`CREATE SCHEMA ` + schema)
	e.exec(strings.ReplaceAll(create, "%s", schema))
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) })
	cfg := e.pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	e.t.Cleanup(pool.Close)
	h := &Handler{db: pool, rbac: e.rb, tmpl: e.h.tmpl, users: e.h.users, jwtSecret: e.h.jwtSecret}
	h.storage, h.inv = storage.NewService(storage.NewRepository(pool)), inventory.NewService(inventory.NewRepository(pool))
	h.faults, h.tickets = faults.NewService(faults.NewRepository(pool), nil), tickets.NewService(tickets.NewRepository(pool))
	h.tasks, h.maint = tasks.NewService(tasks.NewRepository(pool)), maintenance.NewService(maintenance.NewRepository(pool))
	return h
}

func TestNoDBTextInRefusals(t *testing.T) {
	e := newMatEnv(t)
	uid := e.person("dbtx", "inventory.edit", "inventory.create", "inventory.book", "inventory.admin", "faults.edit", "tickets.edit", "tasks.edit", "maintenance.edit")
	top, node := e.node("DT-Halle ", "lagerort", "", ""), e.node("DT-Ort ", "lagerort", "", "")
	shelf := e.node("DT-Regal ", "regal", node, "")
	part := e.part("DT-Teil ", "")
	e.stock(part, node, 100)
	plant := e.plant("DT-Anlage ", "")
	e.reserve(plant, part, node)
	res := e.reserved[len(e.reserved)-1]
	e.warm()
	check := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		head, _ := url.PathUnescape(w.Header().Get("X-PDH-Error"))
		all := w.Body.String() + head
		for _, raw := range []string{"SQLSTATE", "ERROR:", "column", "relation", "view"} {
			if strings.Contains(all, raw) && !strings.Contains(all, "<style>") || strings.Contains(head, raw) || strings.Contains(all, "SQLSTATE") {
				t.Errorf("%s: Datenbanktext %q in HTTP %d %.300s | %s", name, raw, w.Code, w.Body.String(), head)
				return
			}
		}
		if !strings.Contains(all, database.GeneralText) {
			t.Errorf("%s: HTTP %d ohne den allgemeinen Satz: %.300s", name, w.Code, all)
		}
	}
	hx := func(r *http.Request) *http.Request { r.Header.Set("HX-Request", "true"); return r }

	good := e.srv
	for _, k := range matKinds { // reservieren und entfernen am Vorgang
		id := e.record(k, "", uid)
		e.srv = matServer(t, e.brokenHandler(k.typ, `CREATE TABLE %s.`+k.pending+` (kaputt int)`), matSecret, func(string) func(*http.Request, string, string, string) (int, string) {
			return func(*http.Request, string, string, string) (int, string) { return 0, "" }
		})
		check(k.typ+" reservieren", e.as(uid, "POST", k.api+id+"/pending-parts", matBody(part, node, 1)))
		check(k.typ+" entfernen", e.as(uid, "DELETE", k.api+id+"/pending-parts/"+unknownUUID, nil))
	}
	e.srv = good

	h := e.brokenHandler("plant", `CREATE TABLE %s.infrastructure_pending_parts (kaputt int)`)
	rt := chi.NewRouter()
	rt.Post("/reservations/{kind}/{ref}/{id}/return", h.ReservationReturnWeb)
	rt.Post("/reservations/{kind}/{ref}/{id}/consume", h.ReservationConsumeWeb)
	for _, what := range []string{"return", "consume"} {
		check(what, doReq(rt, e.req("POST", "/reservations/infrastructure/"+plant+"/"+res+"/"+what, uid, nil)))
	}

	h = e.brokenHandler("state", `CREATE TABLE %s.deletion_requests (kaputt int)`)
	rt = chi.NewRouter()
	rt.Post("/records/state/{module}/{id}", h.RecordStateWeb)
	old := log.Logger
	defer func() { log.Logger = old }()
	for _, rec := range []string{"part/" + part, "storage/" + shelf} {
		var out strings.Builder
		log.Logger = zerolog.New(&out)
		mark := func() *http.Request { return e.req("POST", "/records/state/"+rec, uid, url.Values{"action": {"mark"}}) }
		check("vormerken "+rec[:4], doReq(rt, mark()))
		w := doReq(rt, hx(mark()))
		check("vormerken (htmx) "+rec[:4], w)
		if w.Header().Get("X-PDH-Error") == "" {
			t.Errorf("vormerken %s: ohne Kopfzeile", rec[:4])
		}
		if n := strings.Count(out.String(), "technischer fehler"); n != 2 { // zwei Anfragen
			t.Errorf("vormerken %s: %d Zeilen im Protokoll für 2 Anfragen: %s", rec[:4], n, out.String())
		}
	}
	log.Logger = old

	// Sicht statt Tabelle: lesen geht, schreiben nicht
	h = e.brokenHandler("move", `CREATE VIEW %s.storage_nodes AS SELECT * FROM public.storage_nodes OFFSET 0`)
	rt = chi.NewRouter()
	rt.Post("/storage/{id}/move", h.StorageMoveWeb)
	rt.Post("/storage/{id}/edit-web", h.StorageEditWeb)
	rt.Post("/storage/{id}/children-web", h.StorageAddChild)
	rt.Post("/storage", h.StorageCreateRoot)
	check("verschieben", doReq(rt, e.req("POST", "/storage/"+shelf+"/move", uid, url.Values{"parent": {top}, "from": {node}})))
	for name, r := range map[string]func() *http.Request{
		"bearbeiten": func() *http.Request {
			return e.req("POST", "/storage/"+shelf+"/edit-web", uid, url.Values{"name": {"DT neu"}})
		},
		"Unterort anlegen": func() *http.Request {
			return e.req("POST", "/storage/"+shelf+"/children-web", uid, url.Values{"name": {"DT Kind"}, "type": {"fach"}})
		},
		"Lagerort anlegen": func() *http.Request { return e.req("POST", "/storage", uid, url.Values{"name": {"DT Lager"}}) },
	} {
		check(name, doReq(rt, r()))
		w := doReq(rt, hx(r()))
		check(name+" (htmx)", w)
		if w.Header().Get("X-PDH-Error") == "" || w.Code < 400 {
			t.Errorf("%s: HTTP %d, Kopfzeile %q", name, w.Code, w.Header().Get("X-PDH-Error"))
		}
	}
}

// Nicht lesbare Abteilung der Anlage heißt „nicht erlaubt“, auch für die Tasten der Teileseite.
func TestPlantReservationUnreadable(t *testing.T) {
	e := newSREnv(t)
	plant := e.plant("PU-B ", e.dB)
	node, part := e.node("PU-Ort ", "lagerort", "", ""), e.part("PU-Teil ", "")
	e.stock(part, node, 10)
	e.reserve(plant, part, node)
	res := e.reserved[0]
	uid := e.person("pula", "inventory.book@"+e.dA)
	e.warm()
	h := e.brokenHandler("dept", `CREATE TABLE %s.infrastructure_department (kaputt int)`)
	rt := chi.NewRouter()
	rt.Post("/reservations/{kind}/{ref}/{id}/return", h.ReservationReturnWeb)
	rt.Post("/reservations/{kind}/{ref}/{id}/consume", h.ReservationConsumeWeb)
	for _, what := range []string{"return", "consume"} {
		w := doReq(rt, e.req("POST", "/reservations/infrastructure/"+plant+"/"+res+"/"+what, uid, nil))
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM infrastructure_pending_parts WHERE id = $1::uuid`, res).Scan(&n))
		// seit dem Projektmodus gilt bei nicht ladbarem Anlagenstand „gesperrt“ (403) statt 500; nie ändern, nie Technik zeigen
		if (w.Code != http.StatusInternalServerError && w.Code != http.StatusForbidden) || n != 1 || strings.Contains(w.Body.String(), "SQLSTATE") {
			t.Errorf("%s: HTTP %d %s, noch reserviert: %d", what, w.Code, w.Body.String(), n)
		}
	}
}

// Wareneingang mit einem gesperrten Teil (Trigger aus Migration 073): Das Teilergebnis bleibt lesbar – was
// gebucht ist, welches Teil nicht und warum.
func TestPurchaseDeliveryPartly(t *testing.T) {
	e := newSREnv(t)
	uid := e.person("pdly", "procurement.receive", "procurement.view")
	node := e.node("PD-Ort ", "lagerort", "", "")
	good, locked := e.part("PD-Gut ", ""), e.part("PD-Gesperrt ", "")
	e.exec(`UPDATE spare_parts SET locked_at = NOW() WHERE id = $1::uuid`, locked)
	order := e.id(`INSERT INTO purchase_orders (number, title, status, created_by) VALUES ($1, 'PD', 'ordered', $2::uuid) RETURNING id::text`, "PD"+e.sfx, e.by)
	t.Cleanup(func() { // vor Teilen und Orten
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM purchase_orders WHERE id = $1::uuid`, order)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_id = ANY($1::uuid[])`, []string{order, good, locked})
	})
	item := func(part, name string) string {
		return e.id(`INSERT INTO purchase_order_items (order_id, part_id, description, qty_ordered, storage_node_id) VALUES ($1::uuid, $2::uuid, $3, 5, $4::uuid) RETURNING id::text`, order, part, name, node)
	}
	a, b := item(good, "PD-Gut"), item(locked, "PD-Gesperrt")
	e.warm()
	result := func(h *Handler, form url.Values) string {
		t.Helper()
		w := e.serve("/purchases/{id}/delivery", h.PurchaseDeliveryWeb, e.req("POST", "/purchases/"+order+"/delivery", uid, form))
		u, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || err != nil {
			t.Fatalf("HTTP %d %s", w.Code, w.Body.String())
		}
		return u.Query().Get("err")
	}
	got := result(e.h, url.Values{"recv_" + a: {"2"}, "recv_" + b: {"3"}})
	for _, want := range []string{"Wareneingang erfasst – 2 Position(en), 1 ins Lager gebucht. Nicht gebucht: PD-Gesperrt", "ist gesperrt – keine Buchung möglich"} {
		if !strings.Contains(got, want) {
			t.Errorf("Teilergebnis %q ohne %q", got, want)
		}
	}
	if strings.Contains(got, "SQLSTATE") || strings.Contains(got, "ERROR") {
		t.Errorf("Datenbanktext: %q", got)
	}
	var qty float64
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(SUM(qty), 0)::float8 FROM spare_part_stock WHERE part_id = $1::uuid`, good).Scan(&qty))
	if qty != 2 {
		t.Errorf("gebucht: %v", qty)
	}
	// technischer Fehler beim Buchen: ebenso, mit dem allgemeinen Satz als Grund
	got = result(e.brokenHandler("buy", `CREATE TABLE %s.stock_movements (kaputt int)`), url.Values{"recv_" + a: {"1"}})
	if !strings.Contains(got, "0 ins Lager gebucht. Nicht gebucht: PD-Gut") || !strings.Contains(got, database.GeneralText) || strings.Contains(got, "SQLSTATE") {
		t.Errorf("technischer Fehler: %q", got)
	}
}
