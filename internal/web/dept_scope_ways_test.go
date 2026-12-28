package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rbac"
)

var apiWayParam = regexp.MustCompile(`\{([^}:]+)(?::[^}]*)?\}`)

// apiWayPath: Weg mit eingesetzter Art und Kennung und die Art, deren Abteilung APIDepartmentScope dabei prüft ("" = keine).
func apiWayPath(pattern, kind, id string) (path, target string) {
	path = apiWayParam.ReplaceAllStringFunc(pattern, func(p string) string {
		switch apiWayParam.FindStringSubmatch(p)[1] {
		case "refType", "type":
			return kind
		case "date":
			return "2026-01-05"
		case "slot":
			return "1"
		}
		return id
	})
	target, _, _ = scopeTarget(path)
	return path, target
}

// apiNoDeptGroups: Wege der Schnittstelle mit Kennung, deren Abteilung nicht aus dem Pfad geprüft wird (scopePaths),
// je Grund. Neue Wege gehören in scopePaths; hierher nur, wenn der Handler selbst prüft (requestScope und
// recordInScope) oder die Art nicht der Abteilung der Rolle folgt (nicht in scopeTables).
var apiNoDeptGroups = map[string][]string{
	"Handler prüft Ansichtsrecht und Abteilung der Rolle am Projekt (msSees)": {
		"GET /milestones/{id}", "PUT /milestones/{id}", "DELETE /milestones/{id}", "POST /milestones/{id}/reach", "POST /milestones/{id}/status",
		"POST /milestones/{id}/tasks",
	},
	"Handler prüft recordInScope und canViewExisting am Vorgang (api_read_guard.go)": {
		"GET /time/ref/{type}/{id}",
	},
	"nur eigene Buchung; fremde nur mit Recht in deren Abteilung": {
		"POST /time/{id}/stop", "DELETE /time/{id}",
	},
	"nur selbst hochgeladene Dateien": {
		"DELETE /attachments/{id}",
	},
	"Checklisten-Vorlage: gehört keiner Abteilung": {
		"GET /checklists/{id}", "GET /maintenance/checklists/{id}", "PUT /maintenance/checklists/{id}", "DELETE /maintenance/checklists/{id}",
		"POST /maintenance/checklists/{id}/items", "POST /maintenance/checklists/{id}/order", "PUT /maintenance/checklist-items/{itemID}",
		"DELETE /maintenance/checklist-items/{itemID}",
	},
	"Anlagen folgen nicht der Abteilung der Rolle: der Baum ist für alle lesbar, Schreiben prüft das Recht an der Anlage": {
		"GET /infrastructure/{id}", "GET /infrastructure/{id}/children", "POST /infrastructure/{id}", "DELETE /infrastructure/{id}",
	},
	"Lager: eigene Sicht je Lagerort und Abteilung (stockscope)": {
		"GET /storage/{id}", "POST /storage/{id}", "DELETE /storage/{id}", "POST /storage/{id}/children", "GET /inventory/{id}",
		"POST /inventory/{id}", "GET /inventory/{id}/movements", "GET /inventory/{id}/stock", "GET /inventory/{id}/stock/{nodeID}",
		"GET /inventory/stocktake/{sessionID}", "POST /inventory/stocktake/{sessionID}/book", "POST /inventory/stocktake/{sessionID}/cancel",
		"POST /inventory/stocktake/{sessionID}/confirm", "POST /inventory/stocktake/{sessionID}/count",
		"POST /inventory/stocktake/{sessionID}/items",
	},
	"Teilestamm und seine Felder: gehören keiner Abteilung, Lager-Rechte": {
		"GET /inventory/{id}/field-set", "POST /inventory/{id}/field-set", "GET /inventory/{id}/field-sets", "POST /inventory/{id}/field-sets",
		"GET /inventory/{id}/fields", "POST /inventory/{id}/fields", "GET /inventory/{id}/fields-assigned",
		"GET /inventory/field-sets/{setID}/fields", "POST /inventory/field-sets/{setID}/fields", "GET /inventory/fields/{fieldID}/options",
		"POST /inventory/fields/{fieldID}/options",
	},
	"Schichtplan: eigene Rechte, folgt nicht der Abteilung der Rolle": {
		"GET /shifts/models/{id}/shifts", "POST /shifts/models/{id}/shifts", "GET /shifts/patterns/{id}", "POST /shifts/patterns/{id}/days",
		"GET /shifts/plans/{id}", "DELETE /shifts/plans/{id}", "POST /shifts/plans/{id}/assign", "POST /shifts/plans/{id}/publish",
		"POST /shifts/plans/{id}/unpublish", "GET /shifts/user/{id}", "GET /shifts/week/{date}", "DELETE /shifts/assign/{userID}/{date}",
		"POST /shifts/absences/{id}/approve", "POST /shifts/teams/{id}", "DELETE /shifts/teams/{id}",
		"POST /shifts/teams/locksmith-assignments/{slot}",
	},
	"Benutzer: eigene Rechte (apiUserRead, users.*)": {
		"GET /users/{id}", "DELETE /users/{id}",
	},
	"Kostenstelle: gehört keiner Abteilung der Rolle": {
		"GET /costcenters/{id}", "POST /costcenters/{id}", "DELETE /costcenters/{id}",
	},
	"Partnerverzeichnis: eigene Rechte, keine Abteilung": {
		"GET /directory/{id}", "POST /directory/{id}", "DELETE /directory/{id}",
	},
	"nur Administratoren": {
		"GET /addins/{id}", "GET /addins/{id}/logs", "POST /addins/{id}", "POST /addins/{id}/test", "DELETE /addins/{id}",
	},
}

func TestAPIV1IDWaysCheckDepartment(t *testing.T) {
	const u = "01900000-0000-7000-8000-000000000001"
	_, _, mounts := newAPIV1(nil, rbac.NewService(nil))
	noDept := map[string]bool{}
	for _, ways := range apiNoDeptGroups {
		for _, way := range ways {
			noDept[way] = true
		}
	}
	used, checked := map[string]bool{}, 0
	for prefix, rt := range mounts {
		if err := chi.Walk(rt, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			pattern := strings.TrimSuffix(prefix+route, "/")
			if !strings.Contains(pattern, "{") {
				return nil
			}
			key := method + " " + pattern
			_, target := apiWayPath(pattern, "ticket", u)
			open := noDept[key]
			used[key] = open
			switch {
			case target != "" && open:
				t.Errorf("%s: wird über scopePaths geprüft und steht trotzdem in apiNoDeptGroups", key)
			case target != "":
				checked++
			case !open:
				t.Errorf("%s: Weg mit Kennung ohne Abteilungsprüfung – in scopePaths (dept_scope.go) aufnehmen oder in apiNoDeptGroups begründen", key)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if checked < 50 {
		t.Errorf("nur %d Wege über scopePaths geprüft", checked)
	}
	for key := range noDept {
		if !used[key] {
			t.Errorf("%s steht in apiNoDeptGroups, den Weg gibt es aber nicht mehr", key)
		}
	}
}

// mcpIDTools: Werkzeuge des KI-Zugangs, die eine Kennung annehmen, und wie sie die Abteilung prüfen.
var mcpIDTools = map[string]string{
	"milestones":          "msSees am Projekt",
	"get_record":          "recordInScope je Art",
	"fieldsets_list":      "mcpFieldsetCanViewRecord: recordInScope und Recht am Datensatz",
	"fieldset_values_set": "nur Anlagen: hasPermRec an der Anlage",
	"work_update":         "workCan: canViewRec und recordInScope am Vorgang; Anlage über das Recht in ihrer Abteilung",
	"work_comment":        "workCan: canViewRec und recordInScope am Vorgang; Anlage über das Recht in ihrer Abteilung",
	"work_action":         "workCan: canViewRec und recordInScope am Vorgang; Anlage über das Recht in ihrer Abteilung",
	"work_finish":         "workCan: canViewRec und recordInScope am Vorgang; Anlage über das Recht in ihrer Abteilung",
	"work_reopen":         "workCan: canViewRec und recordInScope am Vorgang; Anlage über das Recht in ihrer Abteilung",
	"work_create":         "neuer Vorgang: Recht an der Anlage",
	"maint_create":        "Recht maintenance.edit an der Anlage (hasPermRec)",
	"maint_update":        "workCan: canViewRec und recordInScope am Auftrag",
	"maint_steps":         "workCan: canViewRec und recordInScope am Auftrag",
	"maint_action":        "workCan: canViewRec und recordInScope am Auftrag",
	"maint_finish":        "workCan: canViewRec und recordInScope am Auftrag",
	"time_book":           "timeRefVisible am Vorgang; Anlage und IT-Gerät über ResolveTimeTarget",
	"stock_reserve":       "checkBookTarget am Bezug und bookAllowedAt am Lagerort",
	"stock_propose":       "checkBookTarget am Bezug und bookAllowedAt am Lagerort",
	"work_delete_request": "Aufgabe nur über die Sicht (sightSQL)",
	"setup_get":           "Wartungspläne: setupPlanCan mit recordInScope; andere Bereiche gehören keiner Abteilung der Rolle",
	"setup_change":        "Wartungspläne: setupPlanCan mit recordInScope; andere Bereiche gehören keiner Abteilung der Rolle",
	"setup_propose":       "Wartungspläne: setupPlanCan mit recordInScope; andere Bereiche gehören keiner Abteilung der Rolle",
	"db_tables":           "Datenbankverbindung: Recht an der Verbindung, keine Vorgangsart",
	"db_describe":         "Datenbankverbindung: Recht an der Verbindung, keine Vorgangsart",
	"db_preview":          "Datenbankverbindung: Recht an der Verbindung, keine Vorgangsart",
	"db_distinct":         "Datenbankverbindung: Recht an der Verbindung, keine Vorgangsart",
	"db_query":            "Datenbankverbindung: Recht an der Verbindung, keine Vorgangsart",
	"io_connection_info":  "Import/Export-Verbindung: Recht in der Abteilung der Anlage, keine Vorgangsart",
	"io_mappings":         "Import/Export-Verbindung: Recht in der Abteilung der Anlage, keine Vorgangsart",
	"io_source_values":    "Import/Export-Verbindung: Recht in der Abteilung der Anlage, keine Vorgangsart",
	"io_export_sources":   "Import/Export-Verbindung: Recht in der Abteilung der Anlage, keine Vorgangsart",
	"io_suggest_mappings": "Import/Export-Verbindung: Recht in der Abteilung der Anlage, keine Vorgangsart",
	"io_mappings_create":  "Import/Export-Verbindung: Recht in der Abteilung der Anlage, keine Vorgangsart",
	"sync_profile":        "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_template_get":   "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_template_save":  "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_profile_draft":  "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_propose_maps":   "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_test_dry":       "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_test_write":     "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_request_arm":    "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
	"sync_map_propose":    "Abgleich: Recht in der Abteilung des Profils (syncCan), keine Vorgangsart",
}

// mcpIDProps: Felder eines Schemas (auch in Listen), die eine Kennung nehmen.
func mcpIDProps(schema any) []string {
	var out []string
	switch s := schema.(type) {
	case map[string]any:
		for k, v := range s {
			if props, ok := v.(map[string]any); ok && k == "properties" {
				for name := range props {
					if name != "request_id" && (name == "id" || strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "_ids")) {
						out = append(out, name)
					}
				}
			}
			out = append(out, mcpIDProps(v)...)
		}
	case []any:
		for _, v := range s {
			out = append(out, mcpIDProps(v)...)
		}
	}
	return out
}

func TestMCPIDToolsCheckDepartment(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range mcpRegistered() {
		ids := mcpIDProps(tool.inputSchema())
		if len(ids) == 0 {
			continue
		}
		seen[tool.Name] = true
		if strings.TrimSpace(mcpIDTools[tool.Name]) == "" {
			t.Errorf("%s nimmt %v: Abteilungsprüfung (requestScope und recordInScope) ergänzen und in mcpIDTools beschreiben", tool.Name, ids)
		}
	}
	for name := range mcpIDTools {
		if !seen[name] {
			t.Errorf("%s steht in mcpIDTools, nimmt aber keine Kennung", name)
		}
	}
}
