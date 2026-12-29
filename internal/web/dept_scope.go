package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"pdh/internal/core/assignees"
	"pdh/internal/core/rbac"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"pdh/pkg/response"
)

// Rechte je Abteilung (migrations/087).
//
// Die Abteilung eines Vorgangs ist die (geerbte) Abteilung seiner Anlage
// (Sicht infrastructure_department). Hat die Rolle einer Person eine
// Abteilung, sieht sie nur Vorgaenge dieser Abteilung und ihrer
// Unterabteilungen – dazu immer:
//   - Vorgaenge ohne Anlage bzw. ohne Abteilung,
//   - Vorgaenge, an denen sie beteiligt ist (Ersteller/in, verantwortlich,
//     zugewiesen, ueber eine ihrer Gruppen).
// Rollen ohne Abteilung oder in einer uebergeordneten Abteilung
// (Instandhaltung, IT, Office, GL) sind nicht eingeschraenkt.

// deptScope: was eine Person sehen darf – Abteilungsgrenze und Bau-Sperre (Projektmodus,
// construction_sight.go) in einem. nil = keine Einschraenkung.
type deptScope struct {
	UserID      string
	Departments []string     // erlaubte Abteilungen (inkl. Unterabteilungen); nur bei !All
	All         bool         // keine Abteilungsgrenze
	Blocked     []string     // gesperrte Anlagen im Bau (sortiert)
	Member      []string     // Anlagen im Bau, an deren Projekt die Person beteiligt ist (sortiert)
	Broken      bool         // Stand der Anlagen im Bau nicht ladbar: alles mit Anlage gesperrt
	Views       workViews    // Ansichtsrecht je Vorgangsart, wo es nicht überall gilt (view_scope.go)
	Broker      []string     // Arten, deren nicht zugewiesene Vorgänge die Person verteilt (nur zu Views)
	Ownerless   []string     // Arten, deren Vorgänge ohne Zuständigen alle sehen (rights.unassigned_open)
	Home        []string     // Grenze eines Administrators mit Stammabteilung: bei Vorgängen auch für Beteiligte
	And         []*deptScope // Team-Gerät: die Sicht jeder gewählten Person, alle müssen gelten (crewScope)
	Locked      bool         // Person nicht ladbar: nichts sichtbar, keine Ausnahme (Beteiligung, Broker, Schalter)
}

// deptList: die Abteilungsliste für Stellen, die noch ohne sightSQL nach Abteilungen fragen
// (Ausnahmeliste testdata/construction_allow.txt, „B2“); nil = keine Abteilungsgrenze.
func (s *deptScope) deptList() []string {
	if s == nil || s.All {
		return nil
	}
	if s.Departments == nil {
		return []string{}
	}
	return s.Departments
}

type scopeTable struct {
	table  string
	people string // SQL: Beteiligung von $1 (Benutzer-ID) an r – Sicht und Beteiligten-Ausnahme der Rechte-Sperre
}

// scopeView: je Tabelle weitere Personen, die r nur sehen (keine Beteiligung, kein Bearbeiten).
// Projekte: die Mitgliederliste (Projektmodus B1, project_members.go) – people ∪ view ist dieselbe
// Menge wie die Sicht project_people. Stillstände: die (auch geerbten) Verantwortlichen der Anlage.
var scopeView = map[string]string{
	"downtimes": `r.infrastructure_id IN (SELECT infrastructure_id FROM infrastructure_responsible WHERE responsible_to = $1::uuid)`,
	"projects":  `EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = r.id AND pm.user_id = $1::uuid)`,
}

// sight: Bedingung „$1 sieht r als Person“ – Beteiligte (people) und die nur Sehenden (scopeView).
// recordInvolvedErr (Beteiligten-Ausnahme der Rechte-Sperre) nimmt nur people: Projektmodus B1,
// Korrektur A9 W1 – „Mitgliedschaft gibt Sicht, keine Rechte“.
func (st scopeTable) sight() string {
	v := scopeView[st.table]
	if v == "" || st.people == "" {
		return st.people
	}
	return st.people + " OR " + v
}

const groupPeople = ` OR r.assigned_group_id IN (SELECT gm.group_id FROM user_group_members gm WHERE gm.user_id = $1::uuid)`

var scopeTables = map[string]scopeTable{
	"ticket": {"tickets", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.Ticket, "r", "$1::uuid") + groupPeople},
	"fault": {"faults", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.Fault, "r", "$1::uuid") + groupPeople},
	"maintenance_task": {"maintenance_tasks", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.Maintenance, "r", "$1::uuid") + groupPeople},
	"maintenance_plan": {"maintenance_plans", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.MaintPlan, "r", "$1::uuid") + groupPeople},
	"task": {"tasks", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid` + groupPeople +
		` OR ` + assignees.Cond(assignees.Task, "r", "$1::uuid")},
	// Projekte: die Mitgliederliste gibt nur Sicht (scopeView); involvedSource (view_rights.go) und
	// die Abteilungssicht nutzen sight(), die Rechte-Sperre (recordInvolvedErr) nur people
	"project": {"projects", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.Project, "r", "$1::uuid") + groupPeople},
	"it_asset": {"it_assets", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.ITAsset, "r", "$1::uuid")},
	// Rüstzeiten: keine Gruppe; beteiligt sind Ersteller, Anlagenverantwortlicher, Schichtführer und weitere Zuständige
	setupRef: {"setup_times", `r.created_by = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_to = $1::uuid OR ` +
		assignees.Cond(assignees.Setup, "r", "$1::uuid")},
	// Stillstände (0.82.102): keine Gruppe; beteiligt sind, wer ihn erfasst oder beendet hat
	"downtime": {"downtimes", `r.created_by = $1::uuid OR r.ended_by = $1::uuid`},
	// Messstellen: beteiligt ist, wer sie angelegt hat
	meterRef: {"energy_meters", `r.created_by = $1::uuid`},
	// ESPPDH-Geräte: ebenso
	esppdhRef: {"esppdh_devices", `r.created_by = $1::uuid`},
	// Prüfaufträge im Labor: beteiligt ist, wer sie angelegt hat; an Anlagen im Bau gesperrt wie die anderen Vorgänge
	labOrderRef: {"lab_orders", `r.created_by = $1::uuid`},
}

// sightSQL: zusaetzliche WHERE-Bedingung (" AND …") samt Argumenten fuer eine Abfrage, die
// schon n Platzhalter nutzt; leer, wenn nicht eingeschraenkt. Eine Regel fuer Abteilung und
// Bau-Sperre (sightCond).
func sightSQL(s *deptScope, refType, alias string, n int) (string, []any) {
	cond, args := sightCond(s, refType, alias, n)
	if cond == "" {
		return "", nil
	}
	return " AND " + cond, args
}

// sightCond: Bedingung "Datensatz <alias> sichtbar" (ohne " AND ") ab Platzhalter $n+1:
//
//	(<Abteilung wie bisher, bei All weggelassen> OR <alias>.infrastructure_id = ANY(Mitglied))
//	AND (<alias>.infrastructure_id IS NULL OR <alias>.infrastructure_id <> ALL(gesperrt))
//
// Broken: zweiter Teil "<alias>.infrastructure_id IS NULL". Fuer die Typen aus constructionExempt
// entfallen Mitglied und Sperre (sie folgen nur ihren eigenen Rechten samt Abteilung). Nur
// benutzte Platzhalter, fortlaufend; Argumente in derselben Reihenfolge (Benutzer, Abteilungen,
// Mitglied, gesperrt). Leer = keine Einschraenkung; unbekannter Typ = keine Einschraenkung.
func sightCond(s *deptScope, refType, alias string, n int) (string, []any) {
	st, ok := scopeTables[refType]
	if s == nil || !ok {
		return "", nil
	}
	if s.Locked {
		return "FALSE", nil
	}
	if len(s.And) > 0 {
		return eachScope(s, n, func(m *deptScope, n int) (string, []any) { return sightCond(m, refType, alias, n) })
	}
	_, exempt := constructionExempt[refType]
	cond, args := sightCondTable(s, st, exempt, alias, n)
	if view := s.viewCond(refType, alias); view != "" {
		if cond != "" {
			view = cond + " AND " + view
		}
		cond = view
	}
	return cond, args
}

// sightInfraCond: dieselbe Regel fuer Datensaetze an einer Anlage ohne Beteiligte (z. B.
// Import-Zuordnungen): sichtbar, wenn die Anlage es fuer die Person ist.
func sightInfraCond(s *deptScope, alias string, n int) (string, []any) {
	if s == nil {
		return "", nil
	}
	if s.Locked {
		return "FALSE", nil
	}
	if len(s.And) > 0 {
		return eachScope(s, n, func(m *deptScope, n int) (string, []any) { return sightInfraCond(m, alias, n) })
	}
	return sightCondTable(s, scopeTable{}, false, alias, n)
}

// sightLockCond: nur der Sperrteil von sightCond (Anlagen im Bau, bei Broken nur ohne Anlage) –
// fuer Abfragen, die die Sicht je Anlage vorab berechnen (infraRecordsCTE).
func sightLockCond(s *deptScope, alias string, n int) (string, []any) {
	if s == nil {
		return "", nil
	}
	if s.Locked {
		return "FALSE", nil
	}
	return sightCondTable(&deptScope{All: true, Blocked: s.Blocked, Broken: s.Broken}, scopeTable{}, false, alias, n)
}

// sightLockExpr: derselbe Sperrteil wie sightLockCond für einen SQL-Ausdruck, der eine Anlage
// liefert (NULL = keine Anlage), z. B. die Anlage des Vorgangs einer Zeitbuchung. Der Ausdruck
// wird nur einmal ausgewertet. Gesperrt: Anlage in s.Blocked; bei Broken jede Anlage.
func sightLockExpr(s *deptScope, expr string, n int) (string, []any) {
	switch {
	case s == nil:
		return "", nil
	case s.Broken:
		return "((" + expr + ") IS NULL)", nil
	case len(s.Blocked) > 0:
		return fmt.Sprintf("COALESCE((%s) <> ALL($%d::uuid[]), true)", expr, n+1), []any{s.Blocked}
	}
	return "", nil
}

// sightCondTable baut die Regel. Achtung: infraRecordsCTE (infra_records.go) setzt sie für den
// Reiter „Vorgänge“ je Anlage vorab nach – vis = sightInfraCond (Abteilung, Mitglied, Sperre),
// unlocked = sightLockCond, Beteiligte über scopePeople. Wer hier etwas ändert, muss dort
// nachziehen; TestInfraRecordsMatchAllowedIDs vergleicht beide Wege an denselben Daten.
func sightCondTable(s *deptScope, st scopeTable, exempt bool, alias string, n int) (string, []any) {
	var args []any
	ph := func(v any) int {
		args = append(args, v)
		return n + len(args)
	}
	var parts []string
	if !s.All {
		pUser := 0
		if strings.Contains(st.people, "$1") {
			pUser = ph(s.UserID)
		}
		deps := s.Departments
		if deps == nil {
			deps = []string{}
		}
		// als IN / NOT IN (einmal gelesen), nicht EXISTS je Zeile: infrastructure_department ist rekursiv
		cond := fmt.Sprintf(`(%[1]s.infrastructure_id IS NULL
	   OR %[1]s.infrastructure_id NOT IN (SELECT idp.infrastructure_id FROM infrastructure_department idp WHERE idp.infrastructure_id IS NOT NULL)
	   OR %[1]s.infrastructure_id IN (SELECT idp.infrastructure_id FROM infrastructure_department idp WHERE idp.department_id::text = ANY($%[2]d))`, alias, ph(deps))
		if st.people != "" {
			cond += "\n\t   OR " + scopePeople(st, alias, pUser)
		}
		if !exempt && len(s.Member) > 0 {
			cond += fmt.Sprintf("\n\t   OR %s.infrastructure_id = ANY($%d::uuid[])", alias, ph(s.Member))
		}
		parts = append(parts, cond+")")
	}
	if !exempt {
		switch {
		case s.Broken:
			parts = append(parts, "("+alias+".infrastructure_id IS NULL)")
		case len(s.Blocked) > 0:
			parts = append(parts, fmt.Sprintf("(%[1]s.infrastructure_id IS NULL OR %[1]s.infrastructure_id <> ALL($%[2]d::uuid[]))", alias, ph(s.Blocked)))
		}
	}
	return strings.Join(parts, " AND "), args
}

// scopePeople: Bedingung „sieht diesen Vorgang als Person“ (Beteiligte samt scopeView) für den
// Alias ($pUser = Benutzer) – für die Sicht, nicht für die Rechte-Sperre (recordInvolvedErr).
func scopePeople(st scopeTable, alias string, pUser int) string {
	if scopeInnerAlias(st, alias) {
		// Programmierfehler: der Alias der Tabelle ist in der Beteiligtenklausel schon vergeben
		// (z. B. „ra“ = record_assignees) – aus „ra.ref_id = r.id“ würde „ra.ref_id = ra.id“
		panic("scopePeople: Alias " + alias + " kollidiert mit einem Alias in der Beteiligtenklausel von " + st.table)
	}
	return strings.NewReplacer("r.", alias+".", "$1", fmt.Sprintf("$%d", pUser)).Replace(st.sight())
}

var scopeInnerAliasRe = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+\w+\s+(?:AS\s+)?(\w+)`)

// scopeInnerAliases: die Aliase, die die Beteiligtenklausel einer Tabelle selbst vergibt.
func scopeInnerAliases(st scopeTable) []string {
	var out []string
	for _, m := range scopeInnerAliasRe.FindAllStringSubmatch(st.sight(), -1) {
		out = append(out, m[1])
	}
	// idp: die Abteilungsklausel von sightCond (sightCondTable) vergibt ihn für jede Tabelle selbst
	return append(out, "idp")
}

// scopeInnerAlias: vergibt die Beteiligtenklausel dieser Tabelle den Alias selbst?
func scopeInnerAlias(st scopeTable, alias string) bool {
	for _, a := range scopeInnerAliases(st) {
		if strings.EqualFold(a, alias) {
			return true
		}
	}
	return false
}

// scopeForUserID: Einschraenkung fuer eine Benutzer-ID (Rolle aus der Datenbank). Ist die Rolle
// nicht lesbar, gilt wie bisher keine Abteilungsgrenze – die Bau-Sperre aber immer.
func (h *Handler) scopeForUserID(ctx context.Context, uid string) *deptScope {
	if h.db == nil {
		return nil
	}
	var role string
	var err error
	if uid != "" {
		role, err = h.roleOf(ctx, uid)
	}
	if err == nil {
		return h.deptScopeFor(ctx, uid, role)
	}
	componentLog("rechte").Error().Err(err).Msg("rolle für die sicht ermitteln")
	return &deptScope{UserID: uid, Departments: []string{adminHomeNoDept}, Broken: true, Locked: true}
}

// deptScopeFor ermittelt die Einschraenkung fuer eine Person (nil = keine). Bei einem
// Datenbankfehler der Abteilungsabfrage gilt keine Abteilungsgrenze (bekannter Bestand) – wer
// daraus ein Recht ableitet, nimmt deptScopeForErr. Die Bau-Sperre gilt immer.
func (h *Handler) deptScopeFor(ctx context.Context, userID, roleKey string) *deptScope {
	s, err := h.deptScopeForErr(ctx, userID, roleKey)
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("rolle", roleKey).Msg("abteilungsrechte ermitteln")
	}
	return s
}

// deptScopeForErr wie deptScopeFor, aber mit Fehler. Auch beim Fehler kommt die Sicht mit der
// Bau-Sperre (ohne Abteilungsgrenze der Rolle, Vorgänge nur noch für Beteiligte) zurück; ohne
// Einschränkung nil.
func (h *Handler) deptScopeForErr(ctx context.Context, userID, roleKey string) (*deptScope, error) {
	return cachedScope(ctx, userID, roleKey, func() (*deptScope, error) { return h.buildDeptScope(ctx, userID, roleKey) })
}

// buildDeptScope bildet die Sicht neu (deptScopeForErr hält sie je Anfrage).
func (h *Handler) buildDeptScope(ctx context.Context, userID, roleKey string) (*deptScope, error) {
	if own, others := rbac.SplitCrew(roleKey); others != nil { // Team-Gerät
		return h.crewScope(ctx, userID, own, others, h.buildDeptScope)
	}
	s, err := h.roleScopeForErr(ctx, userID, roleKey)
	if h.db == nil {
		return s, err
	}
	views, verr := h.workViewsFor(ctx, userID, roleKey)
	if err == nil {
		err = verr
	}
	if views != nil {
		if s == nil {
			s = &deptScope{UserID: userID, All: true}
			// roleScopeForErr verwirft die leere Sicht samt Mitgliedschaften – für viewCond nachladen
			s.Member = idList(h.constructionSightFor(ctx, userID, roleKey).Member)
		}
		s.Views = views
		if h.unassignedOpen(ctx) { // ein ausdrückliches Verbot an der Person geht vor
			for kind := range ownerlessCond {
				if !h.rbac.Denied(userID, workViewPerms[kind][0]) {
					s.Ownerless = append(s.Ownerless, kind)
				}
			}
		}
		// Broker sehen die nicht zugewiesenen Vorgänge ihrer Arten; ein ausdrückliches Verbot geht vor.
		for i, on := range h.brokerFlags(ctx, userID) {
			kind := unassignedKinds[i].ref
			if on && !h.rbac.Denied(userID, workViewPerms[kind][0]) {
				s.Broker = append(s.Broker, kind)
			}
		}
	}
	return s, err
}

// roleScopeForErr: nur Abteilung der Rolle und Bau-Sperre, ohne die Ansichtsrechte – für Leitstand
// (auch: darf der Vorgang an diese Person gehen) und Summen ohne eigenes Leserecht.
func (h *Handler) roleScopeForErr(ctx context.Context, userID, roleKey string) (*deptScope, error) {
	if h.db == nil {
		return nil, nil
	}
	if own, others := rbac.SplitCrew(roleKey); others != nil { // Team-Gerät
		return h.crewScope(ctx, userID, own, others, h.roleScopeForErr)
	}
	s := &deptScope{UserID: userID, All: true}
	var err error
	if userID != "" {
		var deps []string
		deps, err = h.scopeDepartments(ctx, roleKey)
		switch {
		case err != nil: // nicht lesbar: nie „alles“, sondern keine Abteilung
			s.All, s.Departments = false, []string{adminHomeNoDept}
		case len(deps) > 0:
			s.All, s.Departments = false, deps
		}
	}
	// Administrator mit Stammabteilung (admin_home.go): nur Stammabteilung und Freigaben. Bei Vorgängen
	// gilt diese Grenze zusätzlich zu „beteiligt“ (viewCond), wie in canViewRec.
	if s.Home = h.adminHomeDepts(ctx, userID, roleKey); s.All && len(s.Home) > 0 {
		s.All, s.Departments = false, s.Home
	}
	sight := h.constructionSightFor(ctx, userID, roleKey)
	s.Broken = sight.Broken
	s.Blocked, s.Member = idList(sight.Blocked), idList(sight.Member)
	if s.All && !s.Broken && len(s.Blocked) == 0 {
		s = nil
	}
	return s, err
}

// idList: die Schlüssel einer Menge, sortiert (nil bei leerer Menge).
func idList(m map[string]bool) []string {
	var out []string
	for id, ok := range m {
		if ok {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// scopeDepartments: erlaubte Abteilungen der Rolle samt Unterabteilungen; nil = keine Grenze
// (Rolle ohne Abteilung oder in einer übergeordneten).
func (h *Handler) scopeDepartments(ctx context.Context, roleKey string) ([]string, error) {
	var deps []string
	var global bool
	err := h.db.QueryRow(ctx, `
		WITH RECURSIVE base AS (
			SELECT d.id, d.is_global FROM roles ro JOIN departments d ON d.id = ro.department_id
			 WHERE ro.key = $1 AND d.active
		), up AS ( -- liegt die Abteilung unter einer uebergeordneten?
			SELECT d.id, d.parent_id, d.is_global, 0 AS depth FROM departments d WHERE d.id IN (SELECT id FROM base)
			UNION ALL
			SELECT p.id, p.parent_id, p.is_global, up.depth + 1 FROM up JOIN departments p ON p.id = up.parent_id WHERE up.depth < 50
		), down AS (
			SELECT id, 0 AS depth FROM base
			UNION ALL
			SELECT c.id, down.depth + 1 FROM down JOIN departments c ON c.parent_id = down.id WHERE down.depth < 50
		)
		SELECT COALESCE((SELECT bool_or(is_global) FROM up), false),
		       COALESCE((SELECT array_agg(DISTINCT id::text) FROM down), '{}')`, rbac.BaseRole(roleKey)).Scan(&global, &deps) // markierte Rolle (twofa.go) steht nicht in roles
	if err != nil {
		return nil, err
	}
	if global || len(deps) == 0 {
		return nil, nil
	}
	return deps, nil
}

func (h *Handler) requestScope(r *http.Request) *deptScope {
	u := getUser(r)
	// Fertigmelden am Leitstand (Karte, Auswahl): wie der Leitstand selbst ohne Ansichtsrecht –
	// wer abschließen darf, prüfen die Wege dahinter (board_security.go)
	if boardCompleteFrom(r.Context()) {
		return h.requestRoleScope(r)
	}
	return h.deptScopeFor(r.Context(), u.ID, string(u.Role))
}

// requestRoleScope: Abteilung der Rolle und Bau-Sperre ohne die Ansichtsrechte – für Summen, die
// kein Leserecht am Vorgang brauchen, und den Leitstand.
func (h *Handler) requestRoleScope(r *http.Request) *deptScope {
	u := getUser(r)
	s, err := h.roleScopeForErr(r.Context(), u.ID, string(u.Role))
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("rolle", string(u.Role)).Msg("abteilungsrechte ermitteln")
	}
	return s
}

// idSight: sichtbare Kennungen eines Moduls für Listen. nil = alles; allow gesetzt = nur diese
// (mit Abteilungsgrenze); sonst alles außer deny (Rechte überall, Vorgänge an gesperrten
// Anlagen im Bau) – so lädt eine Person mit Rechten überall nicht alle Kennungen.
type idSight struct{ allow, deny map[string]bool }

// OK: ist die Kennung sichtbar?
func (s *idSight) OK(id string) bool {
	if s == nil {
		return true
	}
	if s.allow != nil {
		return s.allow[id]
	}
	return !s.deny[id]
}

// SQL: Bedingung " AND col = ANY($k)" bzw. " AND NOT (col = ANY($k))", Werte an args angehängt
// (col als Text, z. B. "r.id::text"); leer = keine Einschränkung.
func (s *idSight) SQL(col string, args *[]any) string {
	if s == nil {
		return ""
	}
	if s.allow != nil {
		ids := idList(s.allow)
		if ids == nil {
			ids = []string{} // leere Liste: nichts sichtbar (nicht NULL)
		}
		*args = append(*args, ids)
		return fmt.Sprintf(" AND %s = ANY($%d)", col, len(*args))
	}
	if len(s.deny) == 0 {
		return ""
	}
	*args = append(*args, idList(s.deny))
	return fmt.Sprintf(" AND NOT (%s = ANY($%d))", col, len(*args))
}

// allowSet: die erlaubten Kennungen als Menge (nil = alles) für Aufrufer, die eine Liste
// weiterreichen. Nur Ausschlüsse lassen sich nicht als Liste schreiben: dann nichts
// (fail-closed) – das trifft nur Typen mit Bau-Sperre; IT-Geräte und Messstellen
// (constructionExempt) haben nie Ausschlüsse.
func (s *idSight) allowSet() map[string]bool {
	if s == nil {
		return nil
	}
	if s.allow != nil {
		return s.allow
	}
	if len(s.deny) == 0 {
		return nil
	}
	return map[string]bool{}
}

// scopeAllowedIDs: sichtbare IDs eines Moduls (nil = keine Einschraenkung) –
// fuer Listen, analog zu categoryFilterIDs.
func (h *Handler) scopeAllowedIDs(r *http.Request, refType string) *idSight {
	return h.allowedIDsFor(r.Context(), h.requestScope(r), refType)
}

// allowedIDsQuery: Abfrage für allowedIDsFor; list = sie liefert die sichtbaren Kennungen, sonst
// die gesperrten. "" = keine Einschränkung. Bei All ohne Ladefehler besteht sightCond nur aus dem
// Sperrteil „infrastructure_id IS NULL OR infrastructure_id <> ALL(gesperrt)“; seine Verneinung
// ist genau „infrastructure_id = ANY(gesperrt)“ – so geschrieben, kann PostgreSQL den Index auf
// infrastructure_id nehmen statt die ganze Tabelle zu lesen (TestAllowedIDsDenyFormsAgree).
func allowedIDsQuery(st scopeTable, s *deptScope, refType string) (string, []any, bool) {
	cond, args := sightCond(s, refType, "r", 0)
	if cond == "" {
		return "", nil, false
	}
	if len(s.And) > 0 || !s.All || s.Broken || s.viewCond(refType, "r") != "" {
		return `SELECT r.id::text FROM ` + st.table + ` r WHERE ` + cond, args, true
	}
	return `SELECT r.id::text FROM ` + st.table + ` r WHERE r.infrastructure_id = ANY($1::uuid[])`, []any{s.Blocked}, false
}

// allowedIDsFor: mit Abteilungsgrenze (oder bei Ladefehler der Sperre) die sichtbaren
// Kennungen, sonst nur die gesperrten. Fehler: nichts sichtbar.
func (h *Handler) allowedIDsFor(ctx context.Context, s *deptScope, refType string) *idSight {
	st, ok := scopeTables[refType]
	if s == nil || !ok {
		return nil
	}
	if s.Locked {
		return &idSight{allow: map[string]bool{}}
	}
	q, args, list := allowedIDsQuery(st, s, refType)
	if q == "" {
		return nil
	}
	none := &idSight{allow: map[string]bool{}}
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("modul", refType).Msg("abteilungsfilter")
		return none // im Fehlerfall lieber nichts zeigen
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			componentLog("rechte").Error().Err(err).Str("modul", refType).Msg("abteilungsfilter")
			return none // eine fehlende Kennung in den Ausschlüssen wäre offen
		}
		ids[id] = true
	}
	if rows.Err() != nil {
		componentLog("rechte").Error().Err(rows.Err()).Str("modul", refType).Msg("abteilungsfilter")
		return none
	}
	if list {
		return &idSight{allow: ids}
	}
	return &idSight{deny: ids}
}

// recordInScope: darf die Person den Vorgang sehen? Unbekannte IDs gelten als
// erlaubt (der eigentliche Handler meldet dann "nicht gefunden"); eine ID, die keine gültige UUID ist, gilt als
// nicht sichtbar.
func (h *Handler) recordInScope(ctx context.Context, s *deptScope, refType, id string) bool {
	ok, err := h.recordInScopeErr(ctx, s, refType, id)
	return ok && err == nil
}

// recordInScopeErr wie recordInScope, meldet einen Datenbankfehler aber getrennt (die
// Archiv-Sperre antwortet dann 503 statt „nicht sichtbar“).
func (h *Handler) recordInScopeErr(ctx context.Context, s *deptScope, refType, id string) (bool, error) {
	st, ok := scopeTables[refType]
	if s == nil || !ok {
		return true, nil
	}
	if s.Locked {
		return false, nil
	}
	cond, args := sightCond(s, refType, "r", 1)
	if cond == "" {
		return true, nil
	}
	var exists, allowed bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+st.table+` r WHERE r.id = $1::uuid),
		EXISTS (SELECT 1 FROM `+st.table+` r WHERE r.id = $1::uuid AND `+cond+`)`, append([]any{id}, args...)...).Scan(&exists, &allowed)
	if err != nil {
		return false, err
	}
	return !exists || allowed, nil
}

// recordLockedBySight: ist der Datensatz wegen der Bau-Sperre verborgen (für die Meldung
// „Anlage im Bau“ statt „andere Abteilung“)? Ausgenommene Typen nie.
func (h *Handler) recordLockedBySight(ctx context.Context, s *deptScope, refType, id string) (bool, error) {
	st, ok := scopeTables[refType]
	if s == nil || !ok || (!s.Broken && len(s.Blocked) == 0) {
		return false, nil
	}
	if _, exempt := constructionExempt[refType]; exempt {
		return false, nil
	}
	var locked bool
	var err error
	if s.Broken {
		err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+st.table+` r WHERE r.id = $1::uuid AND r.infrastructure_id IS NOT NULL)`, id).Scan(&locked)
	} else {
		err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+st.table+` r WHERE r.id = $1::uuid AND r.infrastructure_id = ANY($2::uuid[]))`, id, s.Blocked).Scan(&locked)
	}
	if err != nil {
		return false, err
	}
	return locked, nil
}

// scopeLockDenied: ist der Datensatz wegen der Bau-Sperre verborgen? Ein Lesefehler zählt als
// gesperrt (die Prüfung kommt vor der Abteilung, deren Meldung sonst greifen würde).
func (h *Handler) scopeLockDenied(ctx context.Context, s *deptScope, refType, id string) bool {
	locked, err := h.recordLockedBySight(ctx, s, refType, id)
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("typ", refType).Msg("bau-sperre des datensatzes prüfen")
		return true
	}
	return locked
}

// msgOtherDepartment: Meldung für einen Vorgang einer anderen Abteilung (Web-Oberfläche).
const msgOtherDepartment = "Kein Zugriff: Dieser Vorgang gehört zu einer anderen Abteilung."

// apiDenyJSON: Ablehnung der Schnittstelle (403) mit sauber kodiertem Text.
func apiDenyJSON(w http.ResponseWriter, msg string) {
	b, _ := json.Marshal(struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}{false, msg})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(b)
}

// ── Pfade → Datensatz ──

var uuidRe = `([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`

var scopePaths = []struct {
	re      *regexp.Regexp
	refType string // "" = aus dem Pfad (Gruppe 1)
}{
	{regexp.MustCompile(`^/tickets/` + uuidRe), "ticket"},
	{regexp.MustCompile(`^/faults/` + uuidRe), "fault"},
	{regexp.MustCompile(`^/maintenance/tasks/` + uuidRe), "maintenance_task"},
	{regexp.MustCompile(`^/checklists/task/` + uuidRe), "maintenance_task"},
	{regexp.MustCompile(`^/maintenance/plans/` + uuidRe), "maintenance_plan"},
	{regexp.MustCompile(`^/tasks/` + uuidRe), "task"},
	{regexp.MustCompile(`^/projects/` + uuidRe), "project"},
	{regexp.MustCompile(`^/it/` + uuidRe), "it_asset"},
	{regexp.MustCompile(`^/setup/` + uuidRe), setupRef},
	{regexp.MustCompile(`^/energy/meters/` + uuidRe), meterRef},
	{regexp.MustCompile(`^/import/esppdh/` + uuidRe), esppdhRef},
	{regexp.MustCompile(`^/records/(?:fields|links|history|meta|state|categories|actions|comments)/([a-z_]+)/` + uuidRe), ""},
	{regexp.MustCompile(`^/records/([a-z_]+)/` + uuidRe), ""},
	{regexp.MustCompile(`^/complete/([a-z_]+)/` + uuidRe), ""},
	{regexp.MustCompile(`^/attachments/([a-z_]+)/` + uuidRe), ""},
}

// refTypeAlias: Modulnamen in Pfaden -> Schluessel in scopeTables.
var refTypeAlias = map[string]string{"maintenance": "maintenance_task", "it": "it_asset", "tickets": "ticket", "faults": "fault", "tasks": "task", "projects": "project"}

func scopeTarget(path string) (refType, id string, ok bool) {
	for _, p := range scopePaths {
		m := p.re.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		if p.refType != "" {
			return p.refType, m[1], true
		}
		rt := m[1]
		if a, ok := refTypeAlias[rt]; ok {
			rt = a
		}
		if _, known := scopeTables[rt]; !known {
			return "", "", false
		}
		return rt, m[2], true
	}
	return "", "", false
}

var kvpAttachmentRe = regexp.MustCompile(`^/attachments/kvp/([^/]+)`)

// kvpAttachmentTarget: die Vorschlags-ID, wenn der Pfad (ohne /api/v1) Anhänge eines
// KVP-Vorschlags anspricht (Liste, Hochladen, Datensatzbild), sonst "". Das Segment gilt in jeder
// Schreibweise (auch ohne Bindestriche oder in Klammern, die Postgres als UUID annimmt): ob es
// eine gültige ID ist, entscheidet canViewRec (nur die Normalform, sonst nicht sichtbar).
func kvpAttachmentTarget(path string) string {
	if m := kvpAttachmentRe.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	return ""
}

// DepartmentScopeMiddleware sperrt Detailseiten und Bearbeitungsrouten von
// Vorgaengen ausserhalb der eigenen Abteilung (Web-Oberflaeche).
func (h *Handler) DepartmentScopeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = withScopeCache(r)
		if refType, id, ok := scopeTarget(r.URL.Path); ok {
			if s := h.requestScope(r); s != nil {
				// zuerst die Bau-Sperre (eigene Meldung), dann die Abteilung
				if h.scopeLockDenied(r.Context(), s, refType, id) {
					http.Error(w, msgConstructionLocked, http.StatusForbidden)
					return
				}
				if !h.recordInScope(r.Context(), s, refType, id) {
					http.Error(w, msgOtherDepartment, http.StatusForbidden)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// apiListModules: Sammel-Endpunkte der API, deren JSON-Listen gefiltert werden.
var apiListModules = map[string]string{
	"/tickets": "ticket", "/faults": "fault", "/tasks": "task", "/projects": "project",
	"/maintenance/tasks": "maintenance_task", "/maintenance/tasks/due": "maintenance_task", "/maintenance/plans": "maintenance_plan", "/it": "it_asset",
}

// pendingPartsPathRe: Material am Vorgang (Pfad ohne /api/v1).
var pendingPartsPathRe = regexp.MustCompile(`^/(?:tickets|faults|tasks|maintenance/tasks)/` + uuidRe + `/pending-parts(?:/[^/]+)?$`)

// Älteres Checklisten-Modul (Pfad ohne /api/v1): Vorlagen und Protokoll an einem Wartungsauftrag.
var (
	checklistsPathRe   = regexp.MustCompile(`^/checklists(?:/.*)?$`)
	checklistTaskLogRe = regexp.MustCompile(`^/checklists/task/` + uuidRe + `(?:/.*)?$`)
)

// checklistReadDenied: Grund, aus dem die Person an path nichts lesen darf ("" = sie darf).
// Vorlagen: maintenance.view. Protokoll eines Auftrags: Sicht auf den Auftrag wie an den übrigen
// Wegen der Wartung und dazu maintenance.view in dessen Abteilung oder beteiligt.
func (h *Handler) checklistReadDenied(r *http.Request, path string) string {
	const no = "Kein Zugriff"
	m := checklistTaskLogRe.FindStringSubmatch(path)
	if m == nil {
		for _, p := range apiWorkViewPerms["maintenance_task"] { // wie der Menüpunkt der Seite (nav.go)
			if h.hasPerm(r, p) {
				return ""
			}
		}
		return no
	}
	if s := h.requestScope(r); s != nil {
		if h.scopeLockDenied(r.Context(), s, "maintenance_task", m[1]) {
			return msgConstructionLocked
		}
		if !h.recordInScope(r.Context(), s, "maintenance_task", m[1]) {
			return no + ": andere Abteilung"
		}
	}
	if h.canViewExisting(r, "maintenance_task", m[1]) { // wie die Seite des Auftrags
		return ""
	}
	return no
}

// APIDepartmentScope: dieselbe Pruefung fuer /api/v1 (Pfad ohne Praefix).
// Einzelne Vorgaenge -> 403; Listen werden um fremde Vorgaenge bereinigt.
// Reservieren und Entfernen von Material prueft das Modul selbst samt Sicht (record_material.go):
// dort klingt ein fremder Vorgang wie ein unbekannter. Wer einen Vorgang am Leitstand oder
// Terminal fertig meldet (Token), liest dessen Materialliste wie den Assistenten ohne
// Abteilungspruefung.
func (h *Handler) APIDepartmentScope(inner http.Handler) http.Handler {
	// Hülle für die Namen von Stationen im Bau: einmal gebaut, je Anfrage gewählt (K1 der Prüfung von
	// Aufgabe 7 – nie den eingefangenen Handler überschreiben, sonst wächst die Kette mit jeder Anfrage).
	named := h.constructionNamesAPI(inner)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := inner // je Anfrage
		r = withScopeCache(r)
		path := strings.TrimPrefix(r.URL.Path, "/api/v1")
		// Administrator mit Stammabteilung (admin_home_gate.go): handelnde Person und Abteilungsgrenze für alle Wege
		r = h.withAPIAdminActor(r)
		if h.adminHomeAPIGate(w, r, path) {
			return
		}
		// Anlage im Bau selbst und ihre Anhänge (construction_guard.go): vor allem anderen
		if h.constructionAPIDenied(r, path) {
			apiDenyJSON(w, msgConstructionLocked)
			return
		}
		// Zeit auf einen Vorgang, Wert an einer Station im Bau (construction_api.go)
		if h.constructionAPIWriteDenied(r, path) {
			apiDenyJSON(w, msgConstructionLocked)
			return
		}
		// Stationen im Bau in Antworten des Wartungsmoduls: Name neutral (construction_guard.go)
		if constructionNamesAPIRe.MatchString(path) {
			next = named
		}
		if isWriteMethod(r.Method) && pendingPartsPathRe.MatchString(path) {
			next.ServeHTTP(w, r)
			return
		}
		// Lesewege mit eigener Prüfung (api_read_guard.go): Partner, Zeiten eines Vorgangs, Anhänge,
		// Checklisten-Vorlagen. Erlaubtes läuft unten weiter (Abteilung, Bau-Sperre).
		// Lesende Wege nur in kanonischer Schreibweise: „%2F“ oder „%68elp“ ließen sonst die Prüfung
		// (nach dem entschlüsselten Pfad) und das Modul (nach dem Roh-Pfad) verschieden entscheiden.
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.RawPath != "" {
			http.Error(w, `{"success":false,"error":"Ungültige Adresse"}`, http.StatusBadRequest)
			return
		}
		next = h.apiConstructionContent(next, path) // Protokoll-Dateien, gespeicherte Analysen
		next = h.apiSimilarFaults(next, path)       // ähnliche Störungen: nur sichtbare
		if apiReadGuarded(r.Method, path) {
			if uid, valid := h.apiTokenUser(r); valid && h.users != nil {
				if uid == "" {
					apiDenyJSON(w, "Kein Zugriff")
					return
				}
				u, err := h.loadPerson(r.Context(), uid)
				if err != nil || u == nil {
					apiDenyJSON(w, "Kein Zugriff")
					return
				}
				if h.apiReadGuard(w, r, path, next, u) {
					return
				}
			}
		}
		refType, id, single := scopeTarget(path)
		listType, isList := apiListModules[strings.TrimSuffix(path, "/")]
		kvpID := kvpAttachmentTarget(path)
		itStats := r.Method == http.MethodGet && strings.TrimSuffix(path, "/") == "/it/stats"
		itCreate := r.Method == http.MethodPost && strings.TrimSuffix(path, "/") == "/it"
		checklistRead := r.Method == http.MethodGet && checklistsPathRe.MatchString(path)
		if !single && kvpID == "" && !itStats && !itCreate && !checklistRead && !(isList && r.Method == http.MethodGet) {
			next.ServeHTTP(w, r)
			return
		}
		// Das Token wird genau wie in middleware.Auth gelesen. Ist es gültig, lässt sich aber
		// kein Benutzer bestimmen, wird gesperrt (nie durchgereicht); ohne gültiges Token
		// antwortet die Middleware selbst mit 401.
		uid, valid := h.apiTokenUser(r)
		if !valid || h.users == nil {
			next.ServeHTTP(w, r)
			return
		}
		deny := func() { http.Error(w, `{"success":false,"error":"Kein Zugriff"}`, http.StatusForbidden) }
		if uid == "" {
			deny()
			return
		}
		u, err := h.loadPerson(r.Context(), uid)
		if err != nil || u == nil {
			deny()
			return
		}
		if kvpID != "" {
			// Anhänge eines KVP-Vorschlags: kvp steht nicht in scopeTables, daher hier die
			// Ansichtsprüfung (Recht für die Abteilung oder beteiligt); Fehler sperren.
			if !h.canViewRec(r.WithContext(context.WithValue(r.Context(), "user", u)), "kvp", kvpID) {
				deny()
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		req := r.WithContext(context.WithValue(r.Context(), "user", u))
		if checklistRead {
			if why := h.checklistReadDenied(req, path); why != "" {
				apiDenyJSON(w, why)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		// IT-Asset anlegen: it.edit für die Abteilung der Ziel-Anlage, ohne Anlage nur mit it.edit überall
		// (wie ITCreate im Web, it_perm.go)
		if itCreate {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				deny()
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var in struct {
				InfrastructureID *string `json:"infrastructure_id"`
			}
			_ = json.Unmarshal(raw, &in) // ungültiges JSON lehnt der Handler selbst ab
			infra := ""
			if in.InfrastructureID != nil {
				infra = strings.TrimSpace(*in.InfrastructureID)
			}
			if !h.mayEditITIn(req, infra) {
				http.Error(w, `{"success":false,"error":"Kein Zugriff: it.edit für diese Anlage fehlt"}`, http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		// IT-Assets: Liste und Kennzahlen nur mit it.view/it.edit und nur die Assets, die das Recht
		// samt Abteilung zeigt (it_perm.go) – wie die Seite „IT-Assets“
		if itList := !single && listType == "it_asset" && isList; itList || itStats {
			if !h.canViewIT(req) {
				http.Error(w, `{"success":false,"error":"Kein Zugriff"}`, http.StatusForbidden)
				return
			}
			if itStats {
				if visible := h.itVisibleIDs(req); visible != nil {
					all, err := h.it.List(r.Context(), "", "")
					if err != nil {
						http.Error(w, `{"success":false,"error":"it-assets nicht ladbar"}`, http.StatusInternalServerError)
						return
					}
					response.JSON(w, http.StatusOK, itStatsOf(all, visible))
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			rec := &bufferWriter{header: http.Header{}, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			body := rec.buf.Bytes()
			if rec.status == http.StatusOK {
				body = filterJSONList(body, h.itVisibleIDs(req))
			}
			for k, v := range rec.header {
				w.Header()[k] = v
			}
			w.Header().Del("Content-Length")
			w.WriteHeader(rec.status)
			_, _ = w.Write(body)
			return
		}
		s := h.deptScopeFor(r.Context(), u.ID, string(u.Role))
		// Projekte: zusätzlich das Ansichtsrecht (view_rights.go), auch ohne Abteilungssperre der Rolle
		viewType := ""
		if single && refType == "project" {
			viewType = "project"
		} else if !single && listType == "project" {
			viewType = "project"
		}
		if s == nil && viewType == "" {
			next.ServeHTTP(w, r)
			return
		}
		if single {
			if s != nil && !(pendingPartsPathRe.MatchString(path) && h.boardTokenFor(r, refType, id)) {
				// zuerst die Bau-Sperre (eigene Meldung), dann die Abteilung
				if h.scopeLockDenied(r.Context(), s, refType, id) {
					apiDenyJSON(w, msgConstructionLocked)
					return
				}
				if !h.recordInScope(r.Context(), s, refType, id) {
					http.Error(w, `{"success":false,"error":"Kein Zugriff: andere Abteilung"}`, http.StatusForbidden)
					return
				}
			}
			if viewType != "" && !h.canViewRec(req, viewType, id) {
				http.Error(w, `{"success":false,"error":"Kein Zugriff"}`, http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		// Liste: Antwort puffern und filtern
		rec := &bufferWriter{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.buf.Bytes()
		if rec.status == http.StatusOK {
			if s != nil {
				if sight := h.allowedIDsFor(r.Context(), s, listType); sight != nil {
					body = filterJSONFunc(body, sight.OK)
				}
			}
			if viewType != "" && !h.viewsAll(req, viewType) {
				body = filterJSONFunc(body, h.viewFilter(req, viewType))
			}
		}
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.status)
		_, _ = w.Write(body)
	})
}

// apiTokenUser liest das Token einer API-Anfrage genau wie middleware.Auth (Authorization:
// Bearer zuerst, sonst der Cookie pdh_token; beides ohne umgebende Leerzeichen; jede
// HMAC-Signatur). valid: Das Token ist gültig; uid ist dann der Benutzer (leer, wenn das
// Token keinen enthält).
func (h *Handler) apiTokenUser(r *http.Request) (uid string, valid bool) {
	claims, _, ok := h.apiTokenClaims(r)
	if !ok {
		return "", false
	}
	sub, _ := claims["sub"].(string)
	return sub, true
}

// apiTokenClaims: Inhalt des Tokens einer API-Anfrage, gelesen wie in middleware.Auth.
// present: ein Token kam mit; ok: es ist gültig (claims sind dann gesetzt).
func (h *Handler) apiTokenClaims(r *http.Request) (claims jwt.MapClaims, present, ok bool) {
	raw := ""
	if hd := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(hd, "Bearer ") {
		raw = strings.TrimSpace(strings.TrimPrefix(hd, "Bearer "))
	}
	if raw == "" {
		if c, err := r.Cookie("pdh_token"); err == nil {
			raw = strings.TrimSpace(c.Value)
		}
	}
	if raw == "" {
		return nil, false, false
	}
	token, err := jwt.Parse(raw, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unerwartete signaturmethode")
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !token.Valid {
		return nil, true, false
	}
	if h.sessionTokenRevoked(r.Context(), raw) { // beim Abmelden zurückgezogen (session_revoke.go)
		return nil, true, false
	}
	claims, ok = token.Claims.(jwt.MapClaims)
	return claims, true, ok
}

type bufferWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func (b *bufferWriter) Header() http.Header         { return b.header }
func (b *bufferWriter) Write(p []byte) (int, error) { return b.buf.Write(p) }
func (b *bufferWriter) WriteHeader(code int)        { b.status = code }

// filterJSONList entfernt Eintraege, deren "id" nicht erlaubt ist – fuer
// Antworten als Array oder als {"data": [...]}.
func filterJSONList(body []byte, allowed map[string]bool) []byte {
	if allowed == nil {
		return body
	}
	return filterJSONFunc(body, func(id string) bool { return allowed[id] })
}

// filterJSONFunc: wie filterJSONList, mit einer Prüffunktion statt einer Menge.
func filterJSONFunc(body []byte, allowed func(id string) bool) []byte {
	keep := func(items []map[string]any) []map[string]any {
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			if id, _ := it["id"].(string); allowed(id) {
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
		return body
	}
	if raw, ok := obj["data"]; ok && json.Unmarshal(raw, &arr) == nil {
		b, _ := json.Marshal(keep(arr))
		obj["data"] = b
		out, _ := json.Marshal(obj)
		return out
	}
	return body
}

// SessionDepartmentScope: wie DepartmentScopeMiddleware fuer Routen ausserhalb
// des Web-Routers (Benutzer aus dem Sitzungs-Cookie).
func (h *Handler) SessionDepartmentScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u := h.sessionUser(r); u != nil {
			r = withSessionFingerprint(r.WithContext(context.WithValue(r.Context(), "user", u))) // Stammabteilung (admin_home.go)
		}
		h.DepartmentScopeMiddleware(next).ServeHTTP(w, r)
	})
}

// filterScoped: welche Eintraege (per Detail-URL) sichtbar sind – eine
// Abfrage je Vorgangsart statt je Eintrag.
func (h *Handler) filterScoped(ctx context.Context, s *deptScope, urls []string) []bool {
	keep := make([]bool, len(urls))
	sets := map[string]*idSight{}
	for i, u := range urls {
		refType, id, ok := scopeTarget(u)
		if s == nil || !ok {
			keep[i] = true
			continue
		}
		set, loaded := sets[refType]
		if !loaded {
			set = h.allowedIDsFor(ctx, s, refType)
			sets[refType] = set
		}
		keep[i] = set.OK(id)
	}
	return keep
}

func (h *Handler) scopeGantt(ctx context.Context, s *deptScope, items []GanttItem) []GanttItem {
	if s == nil {
		return items
	}
	urls := make([]string, len(items))
	for i, it := range items {
		urls[i] = it.DetailURL
	}
	keep := h.filterScoped(ctx, s, urls)
	out := items[:0]
	for i, it := range items {
		if keep[i] {
			out = append(out, it)
		}
	}
	return out
}

// crewScope: die gemeinsame Sicht. And enthält die Sicht jeder Person (sightCond verlangt alle); die Felder außen sind
// der gemeinsame Teil für Stellen, die sie einzeln lesen.
func (h *Handler) crewScope(ctx context.Context, uid, own string, others []rbac.CrewMember,
	build func(context.Context, string, string) (*deptScope, error)) (*deptScope, error) {
	out := &deptScope{UserID: uid, All: true}
	blocked := map[string]bool{}
	var firstErr error
	for _, m := range append([]rbac.CrewMember{{UserID: uid, Role: own}}, others...) {
		mctx := ctx
		if act, ok := adminActorOf(ctx); ok && act.uid == uid && m.UserID != uid {
			mctx = withAdminActorWay(ctx, m.UserID, "", act.way, act.path)
		}
		s, err := build(mctx, m.UserID, m.Role)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if s == nil {
			continue
		}
		out.And = append(out.And, s)
		out.Locked = out.Locked || s.Locked
		out.Broken = out.Broken || s.Broken
		for _, id := range s.Blocked {
			blocked[id] = true
		}
		switch {
		case s.All:
		case out.All:
			out.All, out.Departments = false, append([]string{}, s.Departments...)
		default:
			out.Departments = slices.DeleteFunc(out.Departments, func(d string) bool { return !slices.Contains(s.Departments, d) })
		}
	}
	out.Blocked = idList(blocked)
	if len(out.And) == 0 {
		return nil, firstErr
	}
	return out, firstErr
}

// eachScope: verbindet die Bedingung jeder Person der gemeinsamen Sicht mit AND (Platzhalter fortlaufend ab $n+1).
func eachScope(s *deptScope, n int, one func(*deptScope, int) (string, []any)) (string, []any) {
	var parts []string
	var args []any
	for _, m := range s.And {
		if c, a := one(m, n+len(args)); c != "" {
			parts, args = append(parts, "("+c+")"), append(args, a...)
		}
	}
	return strings.Join(parts, " AND "), args
}
