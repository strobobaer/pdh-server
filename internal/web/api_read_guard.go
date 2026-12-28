package web

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"pdh/internal/core/users"
)

// Lesewege der Schnittstelle /api/v1 (Sicherheitspaket 6a): Was die Oberfläche nur mit einem Recht
// zeigt, liefert auch die Schnittstelle nur mit diesem Recht. Die Prüfung sitzt in
// APIDepartmentScope (vor dem Modul) und betrifft vier Wege:
//
//   - GET /directory und /directory/{id}: Stammdaten der Partner. Ohne „Partner ansehen“ nur die
//     Auswahlfelder (Name, Kurzname, Nummer, Art, aktiv) – so bleiben die Auswahllisten für Hersteller
//     und Lieferanten nutzbar. Kontoverbindung (IBAN, BIC, Bank) nur mit „Partner bearbeiten“.
//   - GET /time/ref/{art}/{id}: Zeitbuchungen eines Vorgangs. Der Vorgang muss sichtbar sein; die
//     Einzelbuchungen anderer Personen nur mit „Zeiten aller sehen“ (überall oder in der Abteilung),
//     für Vorgesetzte bei Unterstellten – eigene immer (dieselbe Sicht wie /time, timeScope).
//   - GET /attachments/{art}/{id}: Anhänge eines Datensatzes mit dem Ansichtsrecht seiner Art;
//     unbekannte Arten gibt es nicht (404).
//   - GET /maintenance/checklists…: Checklisten-Vorlagen der Wartung nur mit dem Recht der Seite
//     (Wartung ansehen, bearbeiten oder erledigen, apiWorkViewPerms).
//
// Die übrigen Lesewege stehen mit Begründung in apiV1OpenReads (TestAPIV1ReadsAreGuarded).

var (
	apiDirectoryRe     = regexp.MustCompile(`^/directory(?:/[^/]+)?/?$`)
	apiTimeRefRe       = regexp.MustCompile(`^/time/ref/([^/]+)/([^/]+)/?$`)
	apiAttachmentRe    = regexp.MustCompile(`^/attachments/([^/]+)/([^/]+)/?$`)
	apiAnalysisRe      = regexp.MustCompile(`^/faults/[^/]+/analysis/?$`)
	apiMaintChecklistR = regexp.MustCompile(`^/maintenance/checklists(?:/[^/]+)?/?$`)
)

// apiReadGuarded: Pfad ohne /api/v1 – hat dieser lesende Weg eine eigene Prüfung hier?
func apiReadGuarded(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	return apiDirectoryRe.MatchString(path) || apiTimeRefRe.MatchString(path) ||
		apiAttachmentRe.MatchString(path) || apiMaintChecklistR.MatchString(path)
}

// apiDirectoryOpenFields: was ohne „Partner ansehen“ aus dem Stamm zu sehen bleibt.
var apiDirectoryOpenFields = map[string]bool{"id": true, "name": true, "short_name": true, "partner_no": true, "kind": true, "active": true, "approval_status": true}

// apiDirectoryBankFields: nur mit „Partner bearbeiten“.
var apiDirectoryBankFields = []string{"iban", "bic", "bank_name"}

// apiReadGuard prüft den lesenden Weg. true = die Antwort ist fertig (abgelehnt oder gefiltert
// geliefert), false = nicht zuständig bzw. unverändert durchreichen.
func (h *Handler) apiReadGuard(w http.ResponseWriter, r *http.Request, path string, next http.Handler, u *users.User) bool {
	req := r.WithContext(context.WithValue(r.Context(), "user", u))
	switch {
	case apiDirectoryRe.MatchString(path):
		h.apiDirectoryRead(w, r, req, next)
		return true
	case apiTimeRefRe.MatchString(path):
		m := apiTimeRefRe.FindStringSubmatch(path)
		h.apiTimeRefRead(w, r, req, next, m[1], m[2])
		return true
	case apiAttachmentRe.MatchString(path):
		m := apiAttachmentRe.FindStringSubmatch(path)
		if !apiAttachmentKinds[m[1]] { // unbekannte Art (auch die Anhänge der Einträge einer Anlage): wie nicht vorhanden
			http.Error(w, `{"success":false,"error":"nicht gefunden"}`, http.StatusNotFound)
			return true
		}
		if !h.apiAttachmentView(req, m[1], m[2]) {
			http.Error(w, `{"success":false,"error":"Kein Zugriff"}`, http.StatusForbidden)
			return true
		}
		return false // erlaubt: Abteilungsprüfung und Modul laufen weiter
	case apiMaintChecklistR.MatchString(path):
		ok := false
		for _, p := range apiWorkViewPerms["maintenance_task"] {
			if ok = h.hasPerm(req, p); ok {
				break
			}
		}
		if !ok {
			apiDenyJSON(w, "Kein Zugriff")
			return true
		}
		return false
	}
	return false
}

// apiBuffered lässt das Modul in einen Puffer antworten und liefert Status und Rumpf.
func apiBuffered(next http.Handler, r *http.Request) *bufferWriter {
	rec := &bufferWriter{header: http.Header{}, status: http.StatusOK}
	next.ServeHTTP(rec, r)
	return rec
}

func apiSendBuffered(w http.ResponseWriter, rec *bufferWriter, body []byte) {
	for k, v := range rec.header {
		w.Header()[k] = v
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(rec.status)
	_, _ = w.Write(body)
}

func (h *Handler) apiDirectoryRead(w http.ResponseWriter, r, req *http.Request, next http.Handler) {
	view, edit := h.canViewPartners(req), h.canEditPartners(req)
	rec := apiBuffered(next, r)
	body := rec.buf.Bytes()
	if rec.status == http.StatusOK && !(view && edit) {
		body = mapJSONObjects(body, func(o map[string]any) map[string]any {
			if !view {
				for k := range o {
					if !apiDirectoryOpenFields[k] {
						delete(o, k)
					}
				}
				return o
			}
			for _, k := range apiDirectoryBankFields {
				delete(o, k)
			}
			return o
		})
	}
	apiSendBuffered(w, rec, body)
}

// mapJSONObjects wendet f auf jedes Objekt einer Antwort an: Array, {"data": [...]} oder {"data": {...}}.
// Was sich nicht lesen lässt, wird nicht geliefert (leere Antwort), nie unverändert.
func mapJSONObjects(body []byte, f func(map[string]any) map[string]any) []byte {
	var arr []map[string]any
	if json.Unmarshal(body, &arr) == nil {
		for i := range arr {
			arr[i] = f(arr[i])
		}
		b, _ := json.Marshal(arr)
		return b
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return []byte(`{"success":false,"error":"Antwort nicht lesbar"}`)
	}
	raw, ok := obj["data"]
	if !ok {
		return body
	}
	if json.Unmarshal(raw, &arr) == nil {
		for i := range arr {
			arr[i] = f(arr[i])
		}
		obj["data"], _ = json.Marshal(arr)
	} else {
		var one map[string]any
		if json.Unmarshal(raw, &one) != nil {
			return []byte(`{"success":false,"error":"Antwort nicht lesbar"}`)
		}
		obj["data"], _ = json.Marshal(f(one))
	}
	out, _ := json.Marshal(obj)
	return out
}

// apiTimeRefModule: Art der Zeitbuchung -> Art des Datensatzes für die Sichtprüfung.
var apiTimeRefModule = map[string]string{"ticket": "ticket", "fault": "fault", "task": "task", "maintenance": "maintenance_task", "project": "project"}

func (h *Handler) apiTimeRefRead(w http.ResponseWriter, r, req *http.Request, next http.Handler, refType, refID string) {
	deny := func(code int) { http.Error(w, `{"success":false,"error":"Kein Zugriff"}`, code) }
	if refType == "production" {
		// Zeit ohne Vorgang: die Kennung ist die Anlage; eine Anlage im Bau bleibt gesperrt
		if sight, valid := h.constructionAPISight(r); valid && sight.Active() && sight.Locked(strings.ToLower(refID)) {
			deny(http.StatusForbidden)
			return
		}
	} else {
		module, ok := apiTimeRefModule[refType]
		if !ok || !bareUUIDRe.MatchString(refID) {
			deny(http.StatusNotFound)
			return
		}
		// Ticket, Störung, Aufgabe, Wartung: dieselbe Regel wie auf ihrer Seite; Projekte zusätzlich Abteilung und Bau
		see := h.canViewRec
		if _, work := apiWorkViewPerms[module]; work {
			see = h.canViewExisting
		} else if s := h.requestScope(req); s != nil && !h.recordInScope(r.Context(), s, module, refID) {
			deny(http.StatusForbidden)
			return
		}
		if !see(req, module, refID) {
			deny(http.StatusForbidden)
			return
		}
	}
	var f timeFilter
	if err := h.timeScope(req, &f); err != nil {
		componentLog("zeit").Error().Err(err).Msg("schnittstelle: sichtbarkeit der zeiten")
		http.Error(w, `{"success":false,"error":"Die Zeiten konnten nicht geprüft werden"}`, http.StatusInternalServerError)
		return
	}
	rec := apiBuffered(next, r)
	body := rec.buf.Bytes()
	if rec.status == http.StatusOK && !f.viewAll {
		allowed, err := h.apiTimePeople(req, f)
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("schnittstelle: personen der zeiten")
			http.Error(w, `{"success":false,"error":"Die Zeiten konnten nicht geprüft werden"}`, http.StatusInternalServerError)
			return
		}
		body = filterJSONKey(body, "user_id", func(uid string) bool { return allowed[uid] })
	}
	apiSendBuffered(w, rec, body)
}

// apiTimePeople: Personen, deren Einzelbuchungen die Person sehen darf – sie selbst, Unterstellte und
// (mit „Zeiten aller sehen“ in Abteilungen) deren Mitglieder.
func (h *Handler) apiTimePeople(req *http.Request, f timeFilter) (map[string]bool, error) {
	out := map[string]bool{f.uid: true}
	for _, id := range f.subs {
		out[id] = true
	}
	if len(f.deps) > 0 && h.db != nil {
		rows, err := h.db.Query(req.Context(), `SELECT id::text FROM users WHERE department_id::text = ANY($1::text[])`, f.deps)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out[id] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// apiWorkViewPerms: Rechte, mit denen die Seite einer Vorgangsart im Menü erscheint (nav.go) – Ansicht
// oder Bearbeiten/Erledigen. Wer die Seite sieht, sieht auch deren Anhänge.
var apiWorkViewPerms = map[string][]string{
	"ticket":           {"tickets.view", "tickets.edit", "tickets.resolve"},
	"fault":            {"faults.view", "faults.edit", "faults.resolve"},
	"task":             {"tasks.view", "tasks.edit"},
	"maintenance_task": {"maintenance.view", "maintenance.edit", "maintenance.complete"},
}

// apiAttachmentKinds: die Arten mit Anhängen an einer eigenen Seite (dieselben wie beim Hochladen, apiAttachmentWrite).
var apiAttachmentKinds = map[string]bool{"ticket": true, "fault": true, "task": true, "maintenance_task": true, "project": true, "kvp": true,
	setupRef: true, "infrastructure": true, "inventory": true, "storage": true, "business_partner": true, "ms_document": true,
	refPurchase: true, toolingRef: true, "maint_check_item": true, "help": true}

// apiAttachmentView: darf die Person die Anhänge dieses Datensatzes sehen? Nur Arten, die eine
// Seite mit Anhängen haben (dieselben wie beim Hochladen, apiAttachmentWrite); alles andere nicht.
func (h *Handler) apiAttachmentView(req *http.Request, refType, refID string) bool {
	if !bareUUIDRe.MatchString(refID) && refType != "help" && refType != "kvp" {
		return false
	}
	u := getUser(req)
	switch refType {
	case "ticket", "fault", "task", "maintenance_task":
		// dieselbe Sicht wie die Seite des Vorgangs
		return u != nil && h.canViewExisting(req, refType, refID)
	case "project", "kvp":
		return h.canViewRec(req, refType, refID)
	case setupRef:
		if h.hasPermHook != nil || h.db == nil || h.rbac == nil {
			return h.mayViewRecord(req, permSetupView, setupRef, refID)
		}
		// wie Störung und Ticket: eine gelöschte Rüstzeit hat keine Abteilung mehr
		return u != nil && u.ID != "" && h.canViewExisting(req, setupRef, refID)
	case "infrastructure":
		return h.canViewInfra(req) && h.hasPermRec(req, "infrastructure.view", "infrastructure", refID)
	case refInfraMeasure: // Vergleichsbilder eines Messwerts: wer die Messwerte der Anlage sehen darf (measure_images.go)
		return h.measureImageView(req, refID)
	case "inventory":
		return h.canSeePart(req, refID)
	case "storage":
		return h.canSeeStorage(req, refID)
	case "business_partner":
		return h.canViewPartners(req)
	case "ms_document":
		return h.canMSView(req)
	case refPurchase:
		return h.hasPermRec(req, permPurchaseView, refPurchase, refID)
	case toolingRef:
		return h.toolingCan(req, permToolingView, refID)
	case "maint_check_item":
		return h.hasPerm(req, "maintenance.view") || h.hasPerm(req, "maintenance.edit") || h.hasPerm(req, "maintenance.complete")
	case "help":
		return true // Bilder der Hilfeseiten: jede angemeldete Person
	}
	return false
}

// filterJSONKey: wie filterJSONFunc, aber nach einem anderen Feld als „id“.
func filterJSONKey(body []byte, key string, allowed func(v string) bool) []byte {
	keep := func(items []map[string]any) []map[string]any {
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			if v, _ := it[key].(string); allowed(v) {
				out = append(out, it)
			}
		}
		return out
	}
	var arr []map[string]any
	if json.Unmarshal(body, &arr) == nil {
		b, _ := json.Marshal(keep(arr))
		return b
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		return []byte(`{"success":false,"error":"Antwort nicht lesbar"}`)
	}
	if raw, ok := obj["data"]; ok && json.Unmarshal(raw, &arr) == nil {
		obj["data"], _ = json.Marshal(keep(arr))
		out, _ := json.Marshal(obj)
		return out
	}
	return body
}

// apiV1OpenReads: lesende Wege der Schnittstelle ohne Prüfung in apiReadGuard – mit dem Grund. Neue
// lesende Wege brauchen entweder eine Prüfung dort oder hier einen begründeten Eintrag
// (TestAPIV1ReadsAreGuarded).
var apiV1OpenReads = map[string]string{
	// Vorgangsarten: Sicht über Abteilung/Beteiligung in APIDepartmentScope; ein eigenes Ansichtsrecht je Art ist ein eigenes Paket
	"GET /tickets": "APIDepartmentScope", "GET /tickets/{id}": "APIDepartmentScope", "GET /tickets/{id}/actions": "APIDepartmentScope",
	"GET /tickets/{id}/parts-usage": "APIDepartmentScope", "GET /tickets/{id}/pending-parts": "APIDepartmentScope",
	"GET /faults": "APIDepartmentScope", "GET /faults/{id}": "APIDepartmentScope", "GET /faults/{id}/analysis": "APIDepartmentScope",
	"GET /faults/{id}/actions": "APIDepartmentScope", "GET /faults/{id}/parts-usage": "APIDepartmentScope", "GET /faults/{id}/pending-parts": "APIDepartmentScope",
	"GET /tasks": "APIDepartmentScope", "GET /tasks/{id}": "APIDepartmentScope", "GET /tasks/{id}/actions": "APIDepartmentScope",
	"GET /tasks/{id}/parts-usage": "APIDepartmentScope", "GET /tasks/{id}/pending-parts": "APIDepartmentScope",
	"GET /projects": "APIDepartmentScope und Ansichtsrecht projects.view", "GET /projects/{id}": "APIDepartmentScope und Ansichtsrecht projects.view",
	"GET /projects/{id}/milestones": "APIDepartmentScope und msSees am Projekt (msAPIProject)", "GET /milestones/{id}": "msSees am Projekt des Meilensteins (msAPITarget): Ansichtsrecht und Abteilung der Rolle",
	"GET /maintenance/plans": "APIDepartmentScope", "GET /maintenance/plans/{id}": "APIDepartmentScope", "GET /maintenance/tasks": "APIDepartmentScope",
	"GET /maintenance/tasks/due": "APIDepartmentScope", "GET /maintenance/tasks/{id}": "APIDepartmentScope", "GET /maintenance/tasks/{id}/steps": "APIDepartmentScope",
	"GET /maintenance/tasks/{id}/actions": "APIDepartmentScope", "GET /maintenance/tasks/{id}/parts-usage": "APIDepartmentScope",
	"GET /maintenance/tasks/{id}/pending-parts": "APIDepartmentScope",
	"GET /it":                                   "it.view in APIDepartmentScope (itList)", "GET /it/stats": "it.view in APIDepartmentScope (itStats)",
	"GET /checklists": "checklistReadDenied", "GET /checklists/{id}": "checklistReadDenied", "GET /checklists/task/{taskID}/logs": "checklistReadDenied",

	// Stammdaten, die die Oberfläche jeder angemeldeten Person zeigt
	"GET /infrastructure": "Anlagenbaum für Auswahlfelder: jede angemeldete Person; Abteilung und Bau-Sperre in InfraAPITree/APIDepartmentScope",
	"GET /infrastructure/tree": "wie /infrastructure", "GET /infrastructure/search": "wie /infrastructure", "GET /infrastructure/stats": "wie /infrastructure",
	"GET /infrastructure/{id}": "wie /infrastructure (Anlage im Bau: constructionAPIDenied)", "GET /infrastructure/{id}/children": "wie /infrastructure",
	"GET /costcenters": "Auswahlfeld Kostenstelle: jede angemeldete Person", "GET /costcenters/{id}": "Auswahlfeld Kostenstelle",
	"GET /shifts/models": "Schichtmodelle für Auswahlfelder", "GET /shifts/models/{id}/shifts": "Schichtmodelle", "GET /shifts/week/{date}": "Wochenplan: Oberfläche zeigt ihn allen",
	"GET /shifts/user/{id}": "Schichten einer Person: wie der Schichtplan der Oberfläche", "GET /shifts/patterns": "Schichtmuster", "GET /shifts/patterns/{id}": "Schichtmuster",
	"GET /shifts/plans": "Schichtpläne", "GET /shifts/plans/{id}": "Schichtpläne", "GET /shifts/teams": "Teams", "GET /shifts/teams/locksmith-assignments": "Teams",
	"GET /shifts/absences": "Abwesenheiten: das Modul filtert nach eigenen/genehmigbaren (ShiftHandler)",
	"GET /users": "apiUserRead (Benutzer verwalten, sonst nur das eigene Konto)", "GET /users/{id}": "apiUserRead",
	"GET /storage":                  "Lagerorte: stockscope.Sight im Handler",
	"GET /storage/{id}":             "Lagerorte: stockscope.Sight im Handler",
	"GET /storage/stats": "Lager-Lesewege: Lager-Recht und Abteilung (stock_api_read.go, 0.82.106)",
	"GET /inventory": "Lager-Lesewege (0.82.106)", "GET /inventory/field-sets": "Lager-Lesewege (0.82.106)", "GET /inventory/field-sets/{setID}/fields": "Lager-Lesewege (0.82.106)",
	"GET /inventory/fields": "Lager-Lesewege (0.82.106)", "GET /inventory/fields/{fieldID}/options": "Lager-Lesewege (0.82.106)", "GET /inventory/low": "Lager-Lesewege (0.82.106)",
	"GET /inventory/stats": "Lager-Lesewege (0.82.106)", "GET /inventory/{id}": "Lager-Lesewege (0.82.106)", "GET /inventory/{id}/field-set": "Lager-Lesewege (0.82.106)",
	"GET /inventory/{id}/field-sets": "Lager-Lesewege (0.82.106)", "GET /inventory/{id}/fields": "Lager-Lesewege (0.82.106)", "GET /inventory/{id}/fields-assigned": "Lager-Lesewege (0.82.106)",
	"GET /inventory/{id}/movements": "Lager-Lesewege (0.82.106)", "GET /inventory/{id}/stock": "Lager-Lesewege (0.82.106)", "GET /inventory/{id}/stock/{nodeID}": "Lager-Lesewege (0.82.106)",
	"GET /inventory/stocktake/open": "stock_api_read.go: Lager-Recht und Abteilung", "GET /inventory/stocktake/{sessionID}": "stock_api_read.go",

	// Eigene Daten
	"GET /time": "eigene Buchungen (user_id aus dem Token)", "GET /time/running": "eigene laufende Zeit", "GET /time/summary": "eigene Summen",
	"GET /time/monthly/days": "eigene Summen", "GET /time/monthly/categories": "eigene Summen", "GET /time/export.csv": "eigene Buchungen",

	// direkt am Router (cmd/server/main.go)
	"GET /material/{type}/{id}": "Prüfung im Handler (record_material.go MaterialPickAPI): Sicht auf den Vorgang und Lager-Recht",

	// Add-ins: nur die Rolle admin (RequireRole)
	"GET /addins": "RequireRole(admin)", "GET /addins/events": "RequireRole(admin)", "GET /addins/{id}": "RequireRole(admin)", "GET /addins/{id}/logs": "RequireRole(admin)",
}
