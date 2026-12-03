package web

// Rechte im Lager je Handler (0.82.100, Plan Baum und Detail – Paket 2 Material, Architektur 6):
// die Handler prüfen das Recht am Datensatz (hasPermRec), nicht nur „irgendwo“ (hasPerm).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

const stockTestID = "0f8a2b3c-1d2e-4f50-8a9b-0c1d2e3f4a5b"

// TestStorageHandlersUseRec: ohne Recht 403; mit Recht nur „irgendwo“ (Hook, ohne Rechtedienst
// für die Abteilung) ebenfalls 403 – die Handler prüfen also hasPermRec. Bis 0.82.99 reichte
// hasPerm, die Anfrage wäre bis zur Datenbank gekommen.
func TestStorageHandlersUseRec(t *testing.T) {
	routes := []struct{ method, pattern, path, body string }{
		{"POST", "/storage/{id}/edit-web", "/storage/" + stockTestID + "/edit-web", "name=X"},
		{"POST", "/storage/{id}/delete-web", "/storage/" + stockTestID + "/delete-web", ""},
		{"POST", "/storage/{id}/move", "/storage/" + stockTestID + "/move", "parent=&from="},
		{"POST", "/storage/bulk", "/storage/bulk", "parent_id=" + stockTestID + "&l1_prefix=A"},
		{"POST", "/storage/{id}/copy", "/storage/" + stockTestID + "/copy", "c_prefix=K"},
		{"POST", "/storage/{id}/children-web", "/storage/" + stockTestID + "/children-web", "name=R&type=regal"},
		{"POST", "/storage", "/storage", "name=L"}, // ganz oben ohne Abteilung: nur mit Recht überall
		{"POST", "/inventory/{id}/master", "/inventory/" + stockTestID + "/master", "part_number=1&name=T"},
		{"GET", "/inventory/{id}/doc-search", "/inventory/" + stockTestID + "/doc-search", ""},
		{"POST", "/inventory/{id}/documents", "/inventory/" + stockTestID + "/documents", "url=x&kind=datasheet"},
		{"POST", "/inventory/{id}/documents/{att}/refresh", "/inventory/" + stockTestID + "/documents/all/refresh", ""},
		{"GET", "/inventory/{id}/image-search", "/inventory/" + stockTestID + "/image-search?q=xx", ""},
		{"POST", "/inventory/{id}/image", "/inventory/" + stockTestID + "/image", "action=remove"},
	}
	for _, hook := range []bool{false, true} {
		h := &Handler{hasPermHook: func(*http.Request, string) bool { return hook }}
		rt := chi.NewRouter()
		handlers := map[string]http.HandlerFunc{
			"/storage/{id}/edit-web": h.StorageEditWeb, "/storage/{id}/delete-web": h.StorageDeleteWeb,
			"/storage/{id}/move": h.StorageMoveWeb, "/storage/bulk": h.StorageBulkWeb, "/storage/{id}/copy": h.StorageCopyWeb,
			"/storage/{id}/children-web": h.StorageAddChild, "/storage": h.StorageCreateRoot,
			"/inventory/{id}/master": h.PartMasterSaveWeb, "/inventory/{id}/doc-search": h.PartDocSearchWeb,
			"/inventory/{id}/documents": h.PartDocTakeWeb, "/inventory/{id}/documents/{att}/refresh": h.PartDocRefreshWeb,
			"/inventory/{id}/image-search": h.PartImageSearchWeb, "/inventory/{id}/image": h.PartImageSetWeb,
		}
		for _, rr := range routes {
			rt.Method(rr.method, rr.pattern, handlers[rr.pattern])
		}
		for _, rr := range routes {
			var req *http.Request
			if rr.method == "POST" {
				req = httptest.NewRequest(rr.method, rr.path, strings.NewReader(rr.body))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			} else {
				req = httptest.NewRequest(rr.method, rr.path, nil)
			}
			req = stockTestUser(req, &users.User{ID: "u1", Role: "techniker"})
			w := httptest.NewRecorder()
			rt.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Errorf("Recht irgendwo = %v: %s %s → %d, erwartet 403", hook, rr.method, rr.path, w.Code)
			}
		}
	}
}

// stockTestUser: Anfrage mit angemeldeter Person (wie die Anmeldung, Schlüssel "user").
func stockTestUser(r *http.Request, u *users.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), "user", u))
}

// TestBookAllowedAtFallsBackToPartInfra: Buchen braucht das Recht in der Abteilung des
// Lagerorts; ein Ort ohne Abteilung nimmt die Abteilung der Anlage des Teils (Regel bis
// 0.82.99), ohne beides gilt das Recht irgendwo. Ohne Rechtedienst: nie.
func TestBookAllowedAtFallsBackToPartInfra(t *testing.T) {
	cases := []struct {
		loc, plant string
		want       string
	}{
		{"B", "A", "B"}, // Ort mit Abteilung: die des Orts, nicht die der Anlage
		{"", "A", "A"},  // Ort ohne Abteilung: Anlage des Teils
		{"B", "", "B"},  // Teil ohne Anlage
		{"", "", ""},    // beides ohne: keine Abteilung
	}
	for _, c := range cases {
		if got := strings.Join(bookDeptChoice(c.loc, c.plant), ","); got != c.want {
			t.Errorf("Ort %q, Anlage %q: %q, erwartet %q", c.loc, c.plant, got, c.want)
		}
	}
	req := httptest.NewRequest("POST", "/inventory/book", nil)
	for _, h := range []*Handler{{}, {hasPermHook: func(*http.Request, string) bool { return true }}} {
		if h.bookAllowedAt(req, "inventory.book", stockTestID, stockTestID) {
			t.Error("ohne Rechtedienst und Datenbank: Buchen erlaubt (fail-closed erwartet)")
		}
	}
	if code, _ := (&Handler{}).InventoryStocktakeAllowed(req, []string{stockTestID}); code != http.StatusForbidden {
		t.Errorf("Inventur ohne Rechtedienst: %d, erwartet 403", code)
	}
	pairs := []inventory.PartAtNode{{PartID: stockTestID, NodeID: stockTestID}}
	if code, _ := (&Handler{}).InventoryStocktakeBookAllowed(req, []string{stockTestID}, pairs); code != http.StatusForbidden {
		t.Errorf("Inventur buchen ohne Rechtedienst: %d, erwartet 403", code)
	}
}

// TestPartHistoryNeedsSight: die Historie eines Ersatzteils sah bis 0.82.99 jeder Angemeldete
// (historyLogin); jetzt braucht sie wie die Seite ein Lager-Recht in seiner Abteilung.
func TestPartHistoryNeedsSight(t *testing.T) {
	req := httptest.NewRequest("GET", "/records/history/part/"+stockTestID, nil)
	req = stockTestUser(req, &users.User{ID: "u1", Role: "viewer"})
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	if !historyLogin(h, req, stockTestID) {
		t.Fatal("Vergleich: historyLogin lässt Angemeldete zu")
	}
	for _, m := range []string{"part", "storage"} {
		if historyModules[m].Can(h, req, stockTestID) {
			t.Errorf("Historie %s ohne Rechtedienst (Abteilung nicht prüfbar) offen", m)
		}
	}
}

// TestCanViewRecordStock: Feldsätze, Verknüpfungen und Historie eines Ersatzteils oder
// Lagerorts prüfen die Abteilung (canSeePart/canSeeStorage), nicht nur das Modulrecht.
func TestCanViewRecordStock(t *testing.T) {
	req := httptest.NewRequest("GET", "/records/fields/part/"+stockTestID, nil)
	req = stockTestUser(req, &users.User{ID: "u1", Role: "viewer"})
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	for _, key := range []string{"part", "storage"} {
		m, _ := fieldModuleByKey(key)
		if h.canViewRecord(req, m, stockTestID) {
			t.Errorf("%s: Modulrecht allein reicht (Abteilung nicht geprüft)", key)
		}
	}
	if m, _ := fieldModuleByKey("infrastructure"); !h.canViewRecord(req, m, stockTestID) {
		t.Error("Vergleich: andere Module mit Modulrecht sichtbar")
	}
}

// TestInventoryWhereScope: Abteilungs- und Ortsbedingung der Ersatzteilliste.
func TestInventoryWhereScope(t *testing.T) {
	where, args := inventoryWhere(partFilter{}, stockScope{All: true}, nil)
	if where != "sp.active" || len(args) != 0 {
		t.Errorf("überall ohne Filter: %q %v", where, args)
	}
	where, _ = inventoryWhere(partFilter{}, stockScope{}, nil)
	if !strings.Contains(where, "false") {
		t.Errorf("ohne Lager-Recht nichts sichtbar: %q", where)
	}
	where, args = inventoryWhere(partFilter{Category: "K", Lagerort: stockTestID}, stockScope{Depts: []string{"d1"}}, []string{stockTestID})
	if !strings.Contains(where, "pdept") || !strings.Contains(where, "storage_node_id = ANY($2::uuid[])") || !strings.Contains(where, "sp.category = $3") || len(args) != 3 {
		t.Errorf("Abteilung, Ort und Kategorie: %q %v", where, args)
	}
	where, _ = inventoryWhere(partFilter{Lagerort: stockTestID}, stockScope{All: true}, nil)
	if !strings.Contains(where, "false") {
		t.Errorf("Lagerort ohne sichtbaren Teilbaum: nichts (%q)", where)
	}
	where, _ = inventoryWhere(partFilter{Lagerort: "ohne"}, stockScope{All: true}, nil)
	if !strings.Contains(where, "NOT EXISTS") || !strings.Contains(where, "n.active") {
		t.Errorf("ohne Lagerort: kein Bestand an einem aktiven Ort (%q)", where)
	}
	if f := partFilterFrom(url.Values{"lagerort": {"x'; --"}, "status": {"weird"}}); f.Lagerort != "" || f.Status != "" {
		t.Errorf("ungültige Werte nicht verworfen: %+v", f)
	}
}

// TestPruneStorageTreeByDept: fremde Orte fehlen, ihre sichtbaren Unterorte hängen am nächsten
// sichtbaren Vorfahren.
func TestPruneStorageTreeByDept(t *testing.T) {
	tree := []StorageNodeView{{ID: "L", Type: "lagerort", Children: []StorageNodeView{
		{ID: "R1", Type: "regal", Children: []StorageNodeView{{ID: "F1", Type: "fach"}}},
		{ID: "R2", Type: "regal"},
	}}}
	got := pruneStorageTreeByDept(tree, func(id string) bool { return id != "R1" })
	if len(got) != 1 || len(got[0].Children) != 2 || got[0].Children[0].ID != "F1" || got[0].Children[1].ID != "R2" {
		t.Errorf("R1 fremd: %+v", got)
	}
	stats := map[string]int{}
	countStorageTypes(got, stats)
	if stats["lagerort"] != 1 || stats["regal"] != 1 || stats["fach"] != 1 {
		t.Errorf("Kennzahlen: %v", stats)
	}
	if got := pruneStorageTreeByDept(tree, func(string) bool { return false }); len(got) != 0 {
		t.Errorf("nichts sichtbar: %+v", got)
	}
}
