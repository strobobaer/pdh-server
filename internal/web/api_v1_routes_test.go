package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/addins"
	"pdh/internal/core/costcenters"
	"pdh/internal/core/directory"
	"pdh/internal/core/infrastructure"
	"pdh/internal/core/rbac"
	"pdh/internal/core/shifts"
	"pdh/internal/core/storage"
	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/checklists"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/it"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/projects"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/middleware"
)

const apiV1Secret = "test-geheim-api-v1"

// newAPIV1: Schnittstelle /api/v1 wie in cmd/server/main.go – dieselben Module, dieselben Sperren
// davor. Ohne Datenbank (pool nil) lassen sich nur die Wege ablaufen. Die Liste der Module hält
// TestAPIV1MountsMatchMain mit main.go gleich.
func newAPIV1(pool *pgxpool.Pool, rb *rbac.Service) (*Handler, chi.Router, map[string]chi.Router) {
	userSvc := users.NewService(users.NewRepository(pool), apiV1Secret, 8)
	userH := users.NewHandler(userSvc, rb)
	shiftSvc := shifts.NewService(shifts.NewRepository(pool))
	shiftH := shifts.NewHandler(shiftSvc)
	permOf := func(r *http.Request, perm string) bool {
		uid, _ := r.Context().Value(middleware.UserIDKey).(string)
		role, _ := r.Context().Value(middleware.RoleKey).(string)
		return rb.HasPermissionForUser(uid, role, perm)
	}
	shiftH.SetPermChecker(permOf)
	storageSvc := storage.NewService(storage.NewRepository(pool))
	infraSvc := infrastructure.NewService(infrastructure.NewRepository(pool))
	infraH := infrastructure.NewHandler(infraSvc)
	ticketSvc := tickets.NewService(tickets.NewRepository(pool))
	taskSvc := tasks.NewService(tasks.NewRepository(pool))
	projectSvc := projects.NewService(projects.NewRepository(pool))
	faultRepo := faults.NewRepository(pool)
	faultSvc := faults.NewService(faultRepo, faults.NewCopilot("", "", "", "", faultRepo))
	timeSvc := timetracking.NewService(timetracking.NewRepository(pool))
	timeH := timetracking.NewHandler(timeSvc)
	timeH.SetPermChecker(permOf)
	maintSvc := maintenance.NewService(maintenance.NewRepository(pool))
	invSvc := inventory.NewService(inventory.NewRepository(pool))
	itSvc := it.NewService(it.NewRepository(pool))
	attachH := attachments.NewHandler(attachments.NewService(attachments.NewRepository(pool)))
	checkSvc := checklists.NewService(checklists.NewRepository(pool))
	addinRepo := addins.NewRepository(pool)

	h := NewHandler(pool, nil, userSvc, shiftSvc, storageSvc, infraSvc, ticketSvc, faultSvc, maintSvc, invSvc, itSvc, timeSvc, checkSvc, taskSvc, projectSvc, rb, apiV1Secret)

	h.GuardAPI(userH, infraH, timeH, attachH)

	mounts := map[string]chi.Router{
		"/users":          userH.Routes(apiV1Secret),
		"/storage":        storage.NewHandler(storageSvc).Routes(apiV1Secret),
		"/shifts":         shiftH.Routes(apiV1Secret),
		"/infrastructure": infraH.Routes(apiV1Secret, rb.RequirePermission("infrastructure.edit")),
		"/costcenters":    costcenters.NewHandler(costcenters.NewService(costcenters.NewRepository(pool))).Routes(apiV1Secret),
		"/directory":      directory.NewHandler(directory.NewService(directory.NewRepository(pool))).Routes(apiV1Secret),
		"/tickets":        tickets.NewHandler(ticketSvc).Routes(apiV1Secret),
		"/tasks":          tasks.NewHandler(taskSvc).Routes(apiV1Secret),
		"/projects":       projects.NewHandler(projectSvc).Routes(apiV1Secret),
		"/faults":         faults.NewHandler(faultSvc).Routes(apiV1Secret),
		"/time":           timeH.Routes(apiV1Secret),
		"/maintenance":    maintenance.NewHandler(maintSvc).Routes(apiV1Secret),
		"/it":             it.NewHandler(itSvc).Routes(apiV1Secret),
		"/inventory":      inventory.NewHandler(invSvc).Routes(apiV1Secret),
		"/attachments":    attachH.Routes(apiV1Secret),
		"/checklists":     checklists.NewHandler(checkSvc).Routes(apiV1Secret),
		"/addins":         addins.NewHandler(addinRepo, addins.NewEventBus(addinRepo)).Routes(apiV1Secret),
	}
	root := chi.NewRouter()
	root.Use(NonCanonicalUUIDPathMiddleware, h.PermissionGateMiddleware, h.ArchivedWriteGuard, h.ChangeTrackingMiddleware)
	root.Route("/api/v1", func(r chi.Router) {
		r.Use(h.APIDepartmentScope)
		for p, m := range mounts {
			r.Mount(p, m)
		}
	})
	return h, root, mounts
}

// TestAPIV1MountsMatchMain: newAPIV1 hängt genau die Module ein, die main.go einhängt; schreibende
// Wege stehen dort nur in Modulen (nicht einzeln im Block /api/v1).
func TestAPIV1MountsMatchMain(t *testing.T) {
	src, err := os.ReadFile("../../cmd/server/main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, `r.Route("/api/v1"`)
	if start < 0 {
		t.Fatal("Block /api/v1 in main.go nicht gefunden")
	}
	block := s[start:]
	end := strings.Index(block, "\n\t})")
	if end < 0 {
		t.Fatal("Ende des Blocks /api/v1 nicht gefunden")
	}
	block = block[:end]
	var inMain []string
	for _, m := range regexp.MustCompile(`r\.Mount\("([^"]+)"`).FindAllStringSubmatch(block, -1) {
		inMain = append(inMain, m[1])
	}
	_, _, mounts := newAPIV1(nil, rbac.NewService(nil))
	var here []string
	for p := range mounts {
		here = append(here, p)
	}
	sort.Strings(inMain)
	sort.Strings(here)
	if strings.Join(inMain, " ") != strings.Join(here, " ") {
		t.Errorf("Module in main.go: %v\nModule im Test:    %v", inMain, here)
	}
	if m := regexp.MustCompile(`\.(?:Post|Put|Patch|Delete|Method|MethodFunc|Handle|HandleFunc)\(`).FindString(block); m != "" {
		t.Errorf("schreibender Weg direkt im Block /api/v1 (%s…) – in ein Modul legen, damit dieser Test ihn sieht", m)
	}
	if strings.Count(s, `"/api/v1`) != 1 {
		t.Error("main.go hängt /api/v1 an mehreren Stellen ein – der Wächter sieht nur den einen Block")
	}
	for _, need := range []string{"r.Use(webHandler.PermissionGateMiddleware)", "r.Use(webHandler.APIDepartmentScope)", "webHandler.GuardAPI(userHandler, infraHandler, timeHandler, attachHandler)"} {
		if !strings.Contains(s, need) {
			t.Errorf("main.go: %s fehlt", need)
		}
	}
}

// apiV1OpenWrites: schreibende Wege ohne Regel in gateRules – mit dem Grund, warum sie keine
// brauchen. Neue Wege gehören in gateRules; hierher nur, wenn der Handler selbst prüft oder die
// Oberfläche den Weg allen Angemeldeten anbietet.
var apiV1OpenWrites = map[string]string{
	"POST /users/login": "Anmeldung, öffentlich",

	// Melden und Mitreden steht in der Oberfläche jedem offen; fremde Abteilungen sperrt APIDepartmentScope
	"POST /faults":                "Störung melden: jede angemeldete Person",
	"POST /tickets":               "Ticket melden: jede angemeldete Person",
	"POST /tickets/{id}/comments": "Ticket kommentieren: jeder, der es sieht",
	"POST /faults/{id}/chat":      "Frage an den Copilot zur Störung (wie /faults/{id}/chat-web): ändert keinen Datensatz",
	"POST /costcenters":           "Auswahl „Kostenstelle“ (cost_center_picker.gohtml) bietet „Neu“ auf allen Formularen jedem an",

	// Material am Vorgang: eigene Regel mit Person, Sicht, Zustand und Lagerort (record_material.go); ohne sie 503
	"POST /tickets/{id}/pending-parts":                          "PendingPartAllowed",
	"DELETE /tickets/{id}/pending-parts/{partItemID}":           "PendingPartAllowed",
	"POST /faults/{id}/pending-parts":                           "PendingPartAllowed",
	"DELETE /faults/{id}/pending-parts/{partItemID}":            "PendingPartAllowed",
	"POST /tasks/{id}/pending-parts":                            "PendingPartAllowed",
	"DELETE /tasks/{id}/pending-parts/{partItemID}":             "PendingPartAllowed",
	"POST /maintenance/tasks/{id}/pending-parts":                "PendingPartAllowed",
	"DELETE /maintenance/tasks/{id}/pending-parts/{partItemID}": "PendingPartAllowed",

	// Eigene Zeiten, Anhänge und Abwesenheiten
	"POST /time":                          "eigene Zeit starten",
	"POST /time/{id}/stop":                "nur eigene Zeit (user_id in der Abfrage)",
	"DELETE /time/{id}":                   "eigene Zeit; fremde nur mit Recht in der Abteilung der Buchung (DeleteOtherAllowed)",
	"POST /shifts/absences":               "eigene mit absences.request, fremde mit absences.approve – prüft der Handler",
	"POST /attachments/{refType}/{refID}": "Recht je Art des Datensatzes (WriteAllowed, api_guard.go)",
	"POST /attachments/{refType}/{refID}/{id}/record-image": "Recht je Art des Datensatzes (WriteAllowed, api_guard.go)",
	"DELETE /attachments/{id}":                              "nur selbst hochgeladene Dateien (created_by in der Abfrage)",

	// Add-ins: nur die Rolle admin (middleware.RequireRole), kein eigenes Recht
	"POST /addins":           "RequireRole(admin)",
	"POST /addins/{id}":      "RequireRole(admin)",
	"POST /addins/{id}/test": "RequireRole(admin)",
	"DELETE /addins/{id}":    "RequireRole(admin)",

	// Altes Checklisten-Modul: UNGESCHÜTZT, wird in einem eigenen Paket entfernt bzw. geschützt
	"POST /checklists":                   "offen – eigenes Paket",
	"POST /checklists/task/{taskID}/log": "offen – eigenes Paket",
}

// TestAPIV1WritesAreGuarded: jeder schreibende Weg der Schnittstelle hat eine Regel in gateRules
// oder steht mit Begründung in apiV1OpenWrites.
func TestAPIV1WritesAreGuarded(t *testing.T) {
	const u = "01900000-0000-7000-8000-000000000001"
	param := regexp.MustCompile(`\{([^}:]+)(?::[^}]*)?\}`)
	special := map[string]string{"refType": "ticket", "slot": "1", "kind": "models"}
	_, _, mounts := newAPIV1(nil, rbac.NewService(nil))
	used := map[string]bool{}
	seen := 0
	for prefix, rt := range mounts {
		err := chi.Walk(rt, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
				return nil
			}
			seen++
			pattern := strings.TrimSuffix(prefix+route, "/")
			key := method + " " + pattern
			path := "/api/v1" + param.ReplaceAllStringFunc(pattern, func(p string) string {
				if v, ok := special[param.FindStringSubmatch(p)[1]]; ok {
					return v
				}
				return u
			})
			_, _, _, _, hit := matchGate(method, path)
			reason, open := apiV1OpenWrites[key]
			if open {
				used[key] = true
			}
			switch {
			case !hit && !open:
				t.Errorf("%s: schreibender Weg ohne Recht – Regel in gateRules (perm_gate.go) ergänzen", key)
			case hit && open:
				t.Errorf("%s: hat eine Regel in gateRules und steht trotzdem in der Ausnahmeliste", key)
			case open && strings.TrimSpace(reason) == "":
				t.Errorf("%s: Ausnahme ohne Begründung", key)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 50 {
		t.Errorf("nur %d schreibende Wege gefunden – läuft der Wächter noch über die echten Router?", seen)
	}
	for key := range apiV1OpenWrites {
		if !used[key] {
			t.Errorf("%s steht in der Ausnahmeliste, den Weg gibt es aber nicht mehr", key)
		}
	}
}

// TestAPIV1ModulesFailClosed: Ohne GuardAPI lehnen die Module ab, statt offen zu sein.
func TestAPIV1ModulesFailClosed(t *testing.T) {
	infra, att := infrastructure.NewHandler(nil), attachments.NewHandler(nil) // ohne Service: Arbeit hinter der Prüfung stürzt ab
	for name, f := range map[string]http.HandlerFunc{"Anlage anlegen": infra.Create, "Anhang": att.Upload, "Datensatzbild": att.SetRecordImage} {
		w := httptest.NewRecorder()
		f(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"x","type":"plant"}`)))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s ohne Prüfer: %d, erwartet 403", name, w.Code)
		}
	}
}
