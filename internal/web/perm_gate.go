package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
)

// Rechte auf Abteilungsebene und Bereichsadministratoren im Web
// (Grundlage: internal/core/rbac/scope.go, Migration 147).
//
//   - recordDepartments: Abteilung(en) eines Datensatzes – über seine Anlage
//     (infrastructure_department) und die Abteilung der zugewiesenen Gruppe.
//   - hasPermRec: Recht für genau diesen Datensatz (Abteilung beachtet).
//   - PermissionGateMiddleware: endgültiges Löschen nur für den
//     Bereichsadministrator, Löschvormerkung über die Schnittstelle nur mit
//     Bearbeiten-Recht des Bereichs.

// recordDeptSource: Tabelle eines Datensatz-Typs und ob er eine Gruppe hat.
var recordDeptSource = map[string]struct {
	table string
	group bool
}{
	"ticket": {"tickets", true}, "fault": {"faults", true}, "maintenance_task": {"maintenance_tasks", true},
	"maintenance_plan": {"maintenance_plans", true}, "task": {"tasks", true}, "project": {"projects", true},
	"it_asset": {"it_assets", false}, "kvp": {"kvp_ideas", false},
	// "part" steht seit 0.82.100 nicht mehr hier: Abteilungen eines Ersatzteils kommen aus
	// spare_part_department (Anlage ∪ Orte mit Bestand oder Reservierung, Migration 241).
	setupRef:   {"setup_times", false},
	"downtime": {"downtimes", false}, // Stillstände: Abteilung über die Anlage (0.82.102, Zurückholen)
	meterRef:   {"energy_meters", false},
	esppdhRef:  {"esppdh_devices", false}, // ESPPDH-Geräte: Abteilung über die Anlage
	// Prüfaufträge im Labor: Abteilung über die Anlage; recordDeptQuery und die Sammelabfrage nehmen
	// zusätzlich die beim Anlegen festgehaltenen Abteilungen (lab_orders.dept_ids)
	labOrderRef: {"lab_orders", false},
}

// recordDepartments: Abteilungen eines Datensatzes (leer = keiner Abteilung
// zugeordnet – dann gilt ein abteilungsbegrenztes Recht wie überall).
// Bei einem Datenbankfehler ist das Ergebnis leer (offen, bekannter Bestand) – wer daraus
// eine Sicht ableitet, nimmt recordDepartmentsErr.
func (h *Handler) recordDepartments(ctx context.Context, refType, id string) []string {
	if h.db == nil {
		return nil
	}
	out, err := h.recordDepartmentsErr(ctx, refType, id)
	if err != nil {
		return nil
	}
	return out
}

// errRecordDeptNoDB: ohne Datenbank lassen sich Abteilungen nicht laden.
var errRecordDeptNoDB = errors.New("abteilungen: keine datenbank")

// recordDepartmentsErr: wie recordDepartments, aber mit Fehler – ein Fehler darf nie als
// „keine Abteilung“ (= für alle mit dem Recht) gelten (wie viewDepartments).
// Typ ohne Abteilungsquelle oder leere ID: leer ohne Fehler.
func (h *Handler) recordDepartmentsErr(ctx context.Context, refType, id string) ([]string, error) {
	q := recordDeptQuery(refAlias(refType))
	if q == "" || id == "" {
		return nil, nil
	}
	if h.db == nil {
		return nil, errRecordDeptNoDB
	}
	rows, err := h.db.Query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		if d != "" {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

// recordDeptQuery: Abfrage der Abteilungen eines Datensatzes ($1 = ID); "" = Typ ohne Abteilung.
func recordDeptQuery(refType string) string {
	q := ""
	if refType == "purchase_order" {
		q = `SELECT department_id::text FROM purchase_orders WHERE id = $1::uuid AND department_id IS NOT NULL`
	} else if refType == syncRef {
		q = `SELECT department_id::text FROM sync_profiles WHERE id = $1::uuid AND department_id IS NOT NULL`
	} else if refType == appRef {
		// PDH-App: Abteilung der Geräteanfrage (ohne Abteilung: leer; die App-Seiten
		// verlangen dann das globale Recht, siehe appAdminIn)
		q = `SELECT department_id::text FROM app_requests WHERE id = $1::uuid AND department_id IS NOT NULL`
	} else if refType == "screensaver_profile" {
		// Bildschirmschoner-Profil: eigene Abteilung (ohne Abteilung: leer – Zuordnen verlangt dann das Recht
		// überall, saverMayAssign)
		q = `SELECT department_id::text FROM screensaver_profiles WHERE id = $1::uuid AND department_id IS NOT NULL`
	} else if refType == "screensaver_pc_code" {
		// Verteilcode des Bildschirmschoners für Windows: Abteilung seines Profils
		q = `SELECT sp.department_id::text FROM screensaver_pc_codes c JOIN screensaver_profiles sp ON sp.id = c.profile_id
			WHERE c.id = $1::uuid AND sp.department_id IS NOT NULL`
	} else if refType == "screensaver_pc" {
		// PC mit dem Bildschirmschoner: Abteilung des Profils, an dessen Systembenutzer er hängt
		q = `SELECT sp.department_id::text FROM terminal_devices d JOIN screensaver_profiles sp ON sp.system_user_id = d.user_id
			WHERE d.id = $1::uuid AND d.client_kind = 'schoner-pc' AND sp.department_id IS NOT NULL`
	} else if refType == "infrastructure" {
		q = `SELECT department_id::text FROM infrastructure_department WHERE infrastructure_id = $1::uuid`
	} else if refType == "storage" {
		// Lagerort: eigene Abteilung oder die des nächsten Elternknotens (Migration 241)
		q = `SELECT department_id::text FROM storage_department WHERE storage_node_id = $1::uuid`
	} else if refType == "part" {
		// Ersatzteil: Anlage ∪ Orte mit Bestand oder Reservierung (Migration 241)
		q = `SELECT department_id::text FROM spare_part_department WHERE part_id = $1::uuid ORDER BY 1`
	} else if refType == labPlanRef {
		// Prüfplan: die beim Speichern festgehaltene Abteilung (Migration 273), nie die spätere der Anlage
		q = `SELECT unnest(CASE WHEN cardinality(p.dept_ids) = 0 THEN ARRAY['` + labNoDept + `'::uuid] ELSE p.dept_ids END)::text FROM lab_plans p WHERE p.id = $1::uuid`
	} else if refType == labOrderRef {
		// Prüfauftrag: die beim Anlegen festgehaltene Abteilung (Migration 273), nie die spätere der Anlage
		q = `SELECT unnest(CASE WHEN cardinality(r.dept_ids) = 0 THEN ARRAY['` + labNoDept + `'::uuid] ELSE r.dept_ids END)::text FROM lab_orders r WHERE r.id = $1::uuid`
	} else if refType == docRef {
		// Dokument: eigene Abteilung; Firmendokumente (ohne Abteilung) nur mit dem Recht überall
		// Persönliche Dokumente binden nicht an eine Abteilung (keine Zeile): Eigentümerin und Formular-Administratoren prüft der Handler (formsHas)
		q = `SELECT COALESCE(d.department_id, '` + docNoDept + `'::uuid)::text FROM documents d WHERE d.id = $1::uuid AND d.scope <> 'personal'`
	} else if refType == gaugeRef {
		// Messmittel: eigene Abteilung, sonst die von Einsatz- und Aufbewahrungsort (Migration 269)
		q = `SELECT department_id::text FROM gauge_department WHERE gauge_id = $1::uuid`
	} else if refType == toolingRef {
		// Werkzeug: eigene Abteilung, sonst die des Einsatz- bzw. Lagerorts (Migration 548)
		q = `SELECT department_id::text FROM tooling_department WHERE item_id = $1::uuid`
	} else if refType == "milestone" {
		// Meilenstein: die Abteilungen seines Projekts (Anlage und Gruppe)
		q = `SELECT idp.department_id::text FROM project_milestones m JOIN projects r ON r.id = m.project_id
				JOIN infrastructure_department idp ON idp.infrastructure_id = r.infrastructure_id WHERE m.id = $1::uuid
			UNION SELECT g.department_id::text FROM project_milestones m JOIN projects r ON r.id = m.project_id
				JOIN user_groups g ON g.id = r.assigned_group_id WHERE m.id = $1::uuid AND g.department_id IS NOT NULL`
	} else if refType == deptDashRef {
		// Dashboard einer Abteilung (Migration 449): die eigene Abteilung
		q = `SELECT department_id::text FROM department_dashboards WHERE id = $1::uuid`
	} else if refType == partBomRef {
		// Stückliste (Migration 432): die eigene Abteilung; ohne Abteilung gilt sie für alle mit dem Recht irgendwo
		q = `SELECT department_id::text FROM part_boms WHERE id = $1::uuid AND department_id IS NOT NULL`
	} else if refType == formInstRef {
		// Ausgefülltes Formular (Migration 423): die beim Anlegen festgehaltene Abteilung; ohne Abteilung nur mit dem Recht überall
		q = `SELECT COALESCE(department_id, '` + docNoDept + `'::uuid)::text FROM form_instances WHERE id = $1::uuid`
	} else if refType == companyRef {
		// Betriebliche Pflicht (Migration 562): die eigene Abteilung; ohne Abteilung gilt sie für den ganzen Betrieb
		q = `SELECT department_id::text FROM legal_duties WHERE id = $1::uuid AND department_id IS NOT NULL`
	} else if src, ok := recordDeptSource[refType]; ok {
		q = `SELECT idp.department_id::text FROM ` + src.table + ` r JOIN infrastructure_department idp ON idp.infrastructure_id = r.infrastructure_id WHERE r.id = $1::uuid`
		if src.group {
			q += ` UNION SELECT g.department_id::text FROM ` + src.table + ` r JOIN user_groups g ON g.id = r.assigned_group_id WHERE r.id = $1::uuid AND g.department_id IS NOT NULL`
		}
	}
	return q
}

// recordDepartmentsBatch: Abteilungen vieler Datensätze in einer Abfrage (wie
// recordDepartments, nur für Typen aus recordDeptSource sowie "storage" und "part";
// z. B. alle Karten eines Boards).
// ok = false: Typ nicht unterstützt oder Datenbankfehler – dann je Datensatz prüfen.
func (h *Handler) recordDepartmentsBatch(ctx context.Context, refType string, ids []string) (map[string][]string, bool) {
	var q string
	switch refType = refAlias(refType); refType {
	case "storage":
		q = `SELECT storage_node_id::text, department_id::text FROM storage_department WHERE storage_node_id = ANY($1::uuid[])`
	case "part":
		q = `SELECT part_id::text, department_id::text FROM spare_part_department WHERE part_id = ANY($1::uuid[]) ORDER BY 1, 2`
	case "infrastructure":
		q = `SELECT infrastructure_id::text, department_id::text FROM infrastructure_department WHERE infrastructure_id = ANY($1::uuid[])`
	case docRef:
		q = `SELECT d.id::text, COALESCE(d.department_id, '` + docNoDept + `'::uuid)::text FROM documents d WHERE d.id = ANY($1::uuid[]) AND d.scope <> 'personal'`
	case gaugeRef:
		q = `SELECT gauge_id::text, department_id::text FROM gauge_department WHERE gauge_id = ANY($1::uuid[])`
	case toolingRef:
		q = `SELECT item_id::text, department_id::text FROM tooling_department WHERE item_id = ANY($1::uuid[])`
	case partBomRef:
		q = `SELECT id::text, department_id::text FROM part_boms WHERE id = ANY($1::uuid[]) AND department_id IS NOT NULL`
	case labOrderRef:
		q = `SELECT r.id::text, unnest(CASE WHEN cardinality(r.dept_ids) = 0 THEN ARRAY['` + labNoDept + `'::uuid] ELSE r.dept_ids END)::text FROM lab_orders r WHERE r.id = ANY($1::uuid[])`
	default:
		src, ok := recordDeptSource[refType]
		if !ok {
			return nil, false
		}
		q = `SELECT r.id::text, idp.department_id::text FROM ` + src.table + ` r JOIN infrastructure_department idp ON idp.infrastructure_id = r.infrastructure_id WHERE r.id = ANY($1::uuid[])`
		if src.group {
			q += ` UNION SELECT r.id::text, g.department_id::text FROM ` + src.table + ` r JOIN user_groups g ON g.id = r.assigned_group_id WHERE r.id = ANY($1::uuid[]) AND g.department_id IS NOT NULL`
		}
	}
	if h.db == nil {
		return nil, false
	}
	out := make(map[string][]string, len(ids))
	if len(ids) == 0 {
		return out, true
	}
	rows, err := h.db.Query(ctx, q, ids)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	for rows.Next() {
		var id, d string
		if rows.Scan(&id, &d) == nil && d != "" {
			out[id] = append(out[id], d)
		}
	}
	if rows.Err() != nil {
		return nil, false
	}
	return out, true
}

// refAlias: Modulnamen aus Pfaden und Feldsätzen auf die Datensatz-Typen.
func refAlias(t string) string {
	switch t {
	case "maintenance":
		return "maintenance_task"
	case "it":
		return "it_asset"
	case "storage", "business_partner":
		return t
	}
	if a, ok := refTypeAlias[t]; ok {
		return a
	}
	return t
}

// hasPermRec: hat die angemeldete Person das Recht für diesen Datensatz (Abteilung und Bau-Sperre,
// recordPermFor)?
func (h *Handler) hasPermRec(r *http.Request, perm, refType, id string) bool {
	if perm == "" {
		return true
	}
	if h.rbac == nil || !h.hasPerm(r, perm) {
		return false
	}
	u := getUser(r)
	if u == nil {
		return false
	}
	return h.recordPermFor(r.Context(), u.ID, string(u.Role), perm, refType, id)
}

// ── Projektmodus B1: Recht am einzelnen Datensatz und Bau-Sperre (construction_sight.go) ──

// recordScopeErr: Abteilungen eines Datensatzes und seine Anlage in einer Abfrage. infraID = die
// Anlage selbst bei "infrastructure", sonst infrastructure_id der Tabelle aus scopeTables (andere
// Typen und unbekannte Datensätze: ""). Die Kennung der Anlage kommt immer aus der Datenbank
// (Schreibweise wie im Stand der Anlagen im Bau).
func (h *Handler) recordScopeErr(ctx context.Context, refType, id string) (depts []string, infraID string, err error) {
	if h.db == nil {
		return recordScopeIn(ctx, nil, refType, id)
	}
	return recordScopeIn(ctx, h.db, refType, id)
}

// recordScopeIn: recordScopeErr über eine bestimmte Verbindung – in einer Transaktion ohne zweite aus dem Pool.
func recordScopeIn(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, refType, id string) (depts []string, infraID string, err error) {
	refType = refAlias(refType)
	dq := recordDeptQuery(refType)
	iq := ""
	if refType == "infrastructure" {
		iq = `SELECT i.id::text FROM infrastructure i WHERE i.id = $1::uuid`
	} else if st, ok := scopeTables[refType]; ok {
		iq = `SELECT r.infrastructure_id::text FROM ` + st.table + ` r WHERE r.id = $1::uuid`
	} else if refType == partBomRef { // Stückliste einer Anlage (B2)
		iq = `SELECT b.infrastructure_id::text FROM part_boms b WHERE b.id = $1::uuid`
	} else if refType == formInstRef { // ausgefülltes Formular: Anlage seines Bezugs
		iq = `SELECT COALESCE(CASE WHEN i.ref_kind = 'asset' THEN i.ref_id END,
				(SELECT x.infrastructure_id FROM tickets x WHERE i.ref_kind = 'record' AND x.id = i.ref_id),
				(SELECT x.infrastructure_id FROM faults x WHERE i.ref_kind = 'record' AND x.id = i.ref_id),
				(SELECT x.infrastructure_id FROM tasks x WHERE i.ref_kind = 'record' AND x.id = i.ref_id),
				(SELECT x.infrastructure_id FROM maintenance_tasks x WHERE i.ref_kind = 'record' AND x.id = i.ref_id))::text
			FROM form_instances i WHERE i.id = $1::uuid`
	}
	if id == "" || (dq == "" && iq == "") {
		return nil, "", nil
	}
	if q == nil {
		return nil, "", errRecordDeptNoDB
	}
	if iq == "" {
		iq = `SELECT NULL::text`
	}
	dsel := `'{}'::text[]`
	if dq != "" {
		dsel = `ARRAY(SELECT x.d FROM (` + dq + `) x(d) WHERE x.d IS NOT NULL AND x.d <> '')`
	}
	var all []string
	if err := q.QueryRow(ctx, `SELECT COALESCE((`+iq+`), ''), `+dsel, id).Scan(&infraID, &all); err != nil {
		return nil, "", err
	}
	if len(all) > 0 {
		depts = all
	}
	return depts, infraID, nil
}

// recordPermDecide: die Regel rein aus Sicht, Anlage und Abteilungen (has = Recht in diesen
// Abteilungen; nil = Datensatz ohne Abteilung). Typen aus constructionExempt folgen genau dem
// bisherigen Weg (ein Lesefehler heißt dort wie in recordDepartments „ohne Abteilung“). Sonst:
// Lesefehler oder gesperrte Anlage – nein; Mitglied mit „Investitionen“ an der Anlage – keine
// Abteilungsgrenze; sonst das Recht in den Abteilungen des Datensatzes.
func recordPermDecide(cs constructionSight, infraID, refType string, depts []string, scopeErr error, has func(depts []string) bool) bool {
	if _, exempt := constructionExempt[refAlias(refType)]; exempt {
		if scopeErr != nil {
			depts = nil
		}
		return has(depts)
	}
	if scopeErr != nil || cs.Locked(infraID) {
		return false
	}
	if infraID != "" && cs.Open[infraID] && refAlias(refType) != partBomRef && refAlias(refType) != formInstRef { // Stücklisten, Formulare: Recht nach ihrer Abteilung
		return has(nil)
	}
	return has(depts)
}

// recordPermDecideFor: recordPermDecide für ein bestimmtes Recht. „Investitionen“ (Open) hebt nur die
// Abteilungsgrenze der üblichen Bearbeiten-Rechte auf (Entwurf 4.2: „die Rechte der Rolle, z. B.
// faults.edit, infrastructure.edit“); das Sonderrecht, „Investitionen“ selbst und die
// Bereichsadministration (.admin) bleiben an die Abteilung der Anlage gebunden – sonst reichte
// „Investitionen“ plus ein Sonderrecht in einer Abteilung, um Mitglieder überall zu pflegen.
func recordPermDecideFor(cs constructionSight, infraID, refType, perm string, depts []string, scopeErr error, has func(depts []string) bool) bool {
	if perm == permConstruction || perm == permInvest || strings.HasSuffix(perm, ".admin") {
		cs.Open = nil
	}
	return recordPermDecide(cs, infraID, refType, depts, scopeErr, has)
}

// recordPermCheck: Sicht und Abteilungen eines Datensatzes einmal laden; check(perm) entscheidet wie
// recordPermFor (für mehrere Rechte am selben Datensatz). depts: Abteilungen des Datensatzes (nil
// bei einem Fehler). err: Abteilungen oder Anlage nicht lesbar – check sagt dann nein, außer ohne
// Anlage im Bau (bisheriger Weg: „ohne Abteilung“); wer verschließen will, prüft err selbst.
func (h *Handler) recordPermCheck(ctx context.Context, uid, role, refType, id string) (check func(perm string) bool, depts []string, err error) {
	refType = refAlias(refType)
	has := func(perm string, d []string) bool {
		return h.rbac != nil && h.rbac.HasPermissionInDepartment(uid, role, perm, d)
	}
	// ohne Datenbank gibt es keine Anlagen im Bau (wie deptScopeForErr)
	var cs constructionSight
	if h.db != nil {
		cs = h.constructionSightFor(ctx, uid, role)
	}
	if !cs.Active() && len(cs.Open) == 0 {
		// bisheriger Weg: recordDepartments (ein Lesefehler heißt „ohne Abteilung“)
		d, err := h.recordDepartmentsErr(ctx, refType, id)
		// Abteilungsgrenze des Administrators (admin_home_gate.go): ein Lesefehler ist nie „abteilungslos“ (Fail-closed)
		home := h.adminHomeBlocksResolved(ctx, uid, role, d, err)
		if err != nil {
			d = nil
		}
		return func(perm string) bool { return !home && has(perm, d) }, d, err
	}
	d, infraID, err := h.recordScopeErr(ctx, refType, id)
	home := h.adminHomeBlocksResolved(ctx, uid, role, d, err)
	return func(perm string) bool {
		return !home && recordPermDecideFor(cs, infraID, refType, perm, d, err, func(x []string) bool { return has(perm, x) })
	}, d, err
}

// recordPermBatch: recordPermFor für viele Datensätze eines Typs mit wenigen Abfragen (Karten
// eines Boards, Zeilen des Reiters „Vorgänge“). check(id, perm) entscheidet wie recordPermFor.
// ok = false: Typ ohne Sammelabfrage (recordDepartmentsBatch) oder Datenbankfehler – dann je
// Datensatz prüfen (hasPermRec bzw. recordPermFor).
func (h *Handler) recordPermBatch(ctx context.Context, uid, role, refType string, ids []string) (check func(id, perm string) bool, ok bool) {
	refType = refAlias(refType)
	depts, ok := h.recordDepartmentsBatch(ctx, refType, ids)
	if !ok {
		return nil, false
	}
	has := func(perm string, d []string) bool {
		return h.rbac != nil && h.rbac.HasPermissionInDepartment(uid, role, perm, d)
	}
	var cs constructionSight
	if h.db != nil {
		cs = h.constructionSightFor(ctx, uid, role)
	}
	blocks := h.adminHomeBatchBlocks(ctx, uid, role) // Abteilungsgrenze des Administrators, einmal für alle Datensätze
	home := func(id string) bool { d, found := depts[id]; return blocks(d, found) }
	if !cs.Active() && len(cs.Open) == 0 { // bisheriger Weg (wie recordPermCheck)
		return func(id, perm string) bool { return !home(id) && has(perm, depts[id]) }, true
	}
	infra, ok := h.recordInfraBatch(ctx, refType, ids)
	if !ok {
		return nil, false
	}
	return func(id, perm string) bool {
		return !home(id) && recordPermDecideFor(cs, infra[id], refType, perm, depts[id], nil, func(x []string) bool { return has(perm, x) })
	}, true
}

// recordInfraBatch: Anlage vieler Datensätze eines Typs (wie recordScopeErr: die Anlage selbst
// bei "infrastructure", sonst infrastructure_id der Tabelle aus scopeTables; andere Typen und
// unbekannte Datensätze: ""). ok = false bei einem Datenbankfehler.
func (h *Handler) recordInfraBatch(ctx context.Context, refType string, ids []string) (map[string]string, bool) {
	out := make(map[string]string, len(ids))
	refType = refAlias(refType)
	var q string
	if refType == "infrastructure" {
		q = `SELECT i.id::text, i.id::text FROM infrastructure i WHERE i.id = ANY($1::uuid[])`
	} else if st, ok := scopeTables[refType]; ok {
		q = `SELECT r.id::text, COALESCE(r.infrastructure_id::text, '') FROM ` + st.table + ` r WHERE r.id = ANY($1::uuid[])`
	} else if refType == partBomRef {
		q = `SELECT b.id::text, COALESCE(b.infrastructure_id::text, '') FROM part_boms b WHERE b.id = ANY($1::uuid[])`
	}
	if q == "" || len(ids) == 0 {
		return out, true
	}
	if h.db == nil {
		return nil, false
	}
	rows, err := h.db.Query(ctx, q, ids)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	for rows.Next() {
		var id, infra string
		if err := rows.Scan(&id, &infra); err != nil {
			return nil, false
		}
		out[id] = infra
	}
	if rows.Err() != nil {
		return nil, false
	}
	return out, true
}

// recordPermFor: hat die Person das Recht für diesen Datensatz? Ohne Anlage im Bau, die sie
// betrifft, genau der bisherige Weg (Abteilungen des Datensatzes); sonst recordPermDecide.
// hasPermRec und PermissionGateMiddleware prüfen nur hierüber.
func (h *Handler) recordPermFor(ctx context.Context, uid, role, perm, refType, id string) bool {
	check, _, _ := h.recordPermCheck(ctx, uid, role, refType, id)
	return check(perm)
}

// constructionLockable: kann ein Datensatz dieses Typs über seine Anlage gesperrt sein? Die Anlage
// selbst und die Typen aus scopeTables, außer denen aus constructionExempt.
func constructionLockable(refType string) bool {
	refType = refAlias(refType)
	if _, exempt := constructionExempt[refType]; exempt {
		return false
	}
	_, scoped := scopeTables[refType]
	return scoped || refType == "infrastructure" || refType == partBomRef || refType == formInstRef
}

// recordLocked: ist der Datensatz für die Person wegen einer Anlage im Bau gesperrt? Fehler: ja.
// Typen aus constructionExempt und Typen ohne Anlage: nie.
func (h *Handler) recordLocked(ctx context.Context, uid, role, refType, id string) bool {
	refType = refAlias(refType)
	if !constructionLockable(refType) || h.db == nil {
		return false
	}
	cs := h.constructionSightFor(ctx, uid, role)
	if !cs.Active() {
		return false
	}
	_, infraID, err := h.recordScopeErr(ctx, refType, id)
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("typ", refType).Msg("anlage des datensatzes laden")
		return true
	}
	return cs.Locked(infraID)
}

// areaAdminPerm: Bereichsadministrator-Recht je Modul (Feldsätze/Stammdaten).
var areaAdminPerm = map[string]string{
	"ticket": "tickets.admin", "fault": "faults.admin", "maintenance_task": "maintenance.admin", "maintenance": "maintenance.admin",
	"task": "tasks.admin", "project": "projects.admin", "kvp": "kvp.admin", "infrastructure": "infrastructure.admin", setupRef: permSetupAdmin, meterRef: permEnergyAdmin,
	"downtime": permDowntimeAdmin, // Stillstände: Importe löschen (Importe verwalten)
	"part":     "inventory.admin", partBomRef: "inventory.admin", "storage": "inventory.admin", "purchase_order": "procurement.admin", "business_partner": "directory.admin", "it_asset": "it.admin",
	"certs":     permCertsAdmin,   // Zertifikate (Let's Encrypt): nur dieses Recht, nicht alle system.*
	syncRef:     permSyncAdmin,    // Abgleich mit Fremdsystemen: Profile löschen
	dataNetRef:  permDataNetAdmin, // Datennetz: Clients endgültig entfernen
	"snmp":      permSNMPAdmin,    // SNMP-Zugangsprofile: endgültig löschen
	"network":   permNetworkAdmin, // Seite „Netzwerk“: VLANs und WLANs endgültig löschen
	esppdhRef:   permESPAdmin,     // ESPPDH: Geräte endgültig löschen
	appRef:      permAppAdmin,     // PDH-App: Geräte und Anfragen
	gaugeRef:    permGaugesAdmin,  // Messmittel: endgültig löschen
	toolingRef:  permToolingAdmin, // Werkzeuge: endgültig löschen
	labOrderRef: permLabAdmin,     // Labor: Prüfaufträge endgültig löschen
	labPlanRef:  permLabAdmin,     // Labor: Prüfpläne endgültig löschen
	docRef:      permFormsAdmin,   // Formulare: Dokumente löschen (im Bereich Design: design.admin, siehe designHas)
}

// isAreaAdmin: Bereichsadministrator für diesen Datensatz?
func (h *Handler) isAreaAdmin(r *http.Request, module, id string) bool {
	perm := areaAdminPerm[module]
	return perm != "" && h.hasPermRec(r, perm, module, id)
}

// gateRule: eine Schreib-Route, die ein Recht braucht.
//   - refType "" und keine ID: Anlegen – das Recht muss irgendwo vorhanden sein.
//   - refType "*": Datensatz-Typ steht im Pfad (Gruppe 1, ID in Gruppe 2);
//     perm "edit" bzw. "done" wird je Typ aufgelöst (recordPerms).
//   - involved: Beteiligte (zugewiesen, verantwortlich, angelegt, Gruppe)
//     dürfen auch ohne das Recht – wie im Abschluss-Assistenten.
type gateRule struct {
	methods  string // z. B. "POST" oder "POST PUT DELETE"
	perm     string
	refType  string
	involved bool
	re       *regexp.Regexp
}

// recordPerms: Bearbeiten- und Abschluss-Recht je Datensatz-Typ.
var recordPerms = map[string][2]string{
	"ticket": {"tickets.edit", "tickets.resolve"}, "fault": {"faults.edit", "faults.resolve"},
	"task": {"tasks.edit", "tasks.edit"}, "project": {"projects.edit", "projects.edit"},
	"maintenance_task": {"maintenance.edit", "maintenance.complete"}, "it_asset": {"it.edit", "it.edit"},
}

func gr(methods, perm, refType string, involved bool, pattern string) gateRule {
	return gateRule{methods, perm, refType, involved, regexp.MustCompile(pattern)}
}

var gID = `/` + uuidRe

// gateEverywhere: refType einer Regel, deren Recht überall (in allen Abteilungen) vorhanden sein
// muss – für Datensätze, die über die Route immer ohne Abteilung (für alle sichtbar) entstehen.
const gateEverywhere = "@überall"

const (
	gAny  = `(?s:/.*)?$`
	gEnd  = `/?$`
	apiV1 = `^/api/v1`
	wPost = "POST"
	wAll  = "POST PUT PATCH DELETE"
)

var gateRules = []gateRule{
	// ── endgültig löschen: nur Bereichsadministrator ──
	gr("DELETE", "tasks.admin", "task", false, apiV1+`/tasks`+gID+gEnd),
	gr("DELETE", "projects.admin", "project", false, apiV1+`/projects`+gID+gEnd),
	gr(wPost, "tasks.admin", "task", false, `^/tasks`+gID+`/delete-web$`),
	gr(wPost, "projects.admin", "project", false, `^/projects`+gID+`/delete-web$`),
	gr(wPost, "maintenance.admin", "maintenance_task", false, `^/maintenance/tasks`+gID+`/delete-web$`),
	gr(wPost, "kvp.admin", "kvp", false, `^/kvp`+gID+`/delete$`),
	// Rechtsquellen haben keine Abteilung: das Recht muss überall gelten
	gr(wPost, permLegalAdmin, gateEverywhere, false, `^/rechtsquellen`+gID+`/delete$`),
	gr(wPost, permLegalEdit, gateEverywhere, false, `^/rechtsquellen(?:/`+uuidRe+`)?/?$`),
	gr(wPost, permLegalEdit, gateEverywhere, false, `^/rechtsquellen`+gID+`/(?:geprueft|gilt)$`),
	gr(wPost, permLegalAdmin, gateEverywhere, false, `^/rechtsquellen/pflicht`+gID+`/delete$`),
	gr(wPost, permLegalEdit, gateEverywhere, false, `^/rechtsquellen/pflicht(?:`+gID+`(?:/bestaetigen)?)?/?$`),
	gr(wPost, permLegalEdit, gateEverywhere, false, `^/rechtsquellen/pflichtvorschlag/(?:uebernehmen|verwerfen)$`),
	gr(wPost, permLegalAdmin, gateEverywhere, false, `^/rechtsquellen/betrieb`+gID+`/delete$`),
	gr(wPost, permLegalEdit, gateEverywhere, false, `^/rechtsquellen/betrieb(?:`+gID+`(?:/(?:bestaetigen|beenden|wieder))?)?/?$`),
	// …/betrieb/{id}/erledigt und …/nachweis/{log} haben keine Regel: Zuständige dürfen das auch ohne legal.edit, das prüft
	// der Handler (mayDoneCompany)
	// /rechtsquellen/pflicht/{id}/anwenden hat keine Regel: das Recht an jeder Anlage prüft der Handler (legal_apply.go)
	gr(wPost, permLegalEdit, gateEverywhere, false, `^/rechtsquellen/vorschlag`+gID+`/(?:uebernehmen|verwerfen)$`),
	gr(wPost, permLegalAdmin, gateEverywhere, false, `^/rechtsquellen/pruefung$`),
	// E-Mail-Eingang (mailin_web.go): Prüfliste entscheiden, Postfach einrichten
	gr(wPost, permMailinReview, gateEverywhere, false, `^/mailin`+gID+`/(?:ticket|fault|discard|block|blockdomain|comment)$`),
	gr(wPost, permMailinAdmin, gateEverywhere, false, `^/mailin/settings(?:/(?:keep|purge|blocked|blocked/delete)|`+gID+`/(?:check|poll|testmail|delete))?$`),
	gr(wPost, permSetupAdmin, setupRef, false, `^/setup`+gID+`/delete-web$`),
	gr(wPost, permEnergyAdmin, meterRef, false, `^/energy/meters`+gID+`/delete-web$`),
	gr(wPost, permEnergyAdmin, "", false, `^/energy/thresholds`+gID+`/delete-web$`), // Datensatz (Anlage der Messstelle) prüft der Handler
	gr("DELETE", "maintenance.admin", "", false, apiV1+`/maintenance/checklists`+gID+gEnd),
	// ── Protokollierung (protocol_*.go): Abteilung und Datensatz prüft der Handler. Freigeben und die
	// Sammelaktion haben bewusst keine Regel – die verantwortliche Person darf auch ohne Recht ──
	gr(wPost, permFormsAdmin, "", false, `^/protocols`+gID+`/delete$`),
	gr(wPost, permFormsAdmin, "", false, `^/protocols/(?:automatik|zeitplan|trigger)(?:`+gID+`/delete)?$`),
	gr(wPost, "forms.create", "", false, `^/protocols`+gID+`/send$`),
	gr(wPost, permFormsCreate, "", false, `^/protocols(?:`+gID+`/(?:regenerate|new-version|texts))?/?$`),
	// Ausfüllformulare (forms_fill_pages.go): ausfüllen mit forms.view (Abteilung und Besitz prüft der Handler), Storno nur forms.admin
	gr(wPost, permFormsView, "", false, `^/forms`+gID+`/start$`),
	gr(wPost, permFormsView, "", false, `^/forms/instances`+gID+`/(?:save|sign|discard)$`),
	gr(wPost, permFormsAdmin, formInstRef, false, `^/forms/instances`+gID+`/void$`),
	// Karten (user_cards.go): löschen mit people.cards.delete, für andere anlernen mit people.cards.add – die Abteilung der
	// Person prüft der Handler. Die eigene Karte anlernen oder löschen („Meine Karten“) hat keine Regel: Es ist die eigene
	// Sache der Person (Kennwort bzw. eigene Zeile, nur am freigegebenen Terminal) und prüft der Handler selbst.
	gr(wPost, permCardsDelete, "", false, `^/cards`+gID+`/delete$`),
	gr(wPost, permCardsAdd, "", false, `^/users`+gID+`/cards$`),
	// Messenger (messenger.go): eigene Kanäle koppeln (messenger.use, nur die eigene Person), Einrichten betriebsweit (überall),
	// Sperren und Freigeben je Abteilung der Person (prüft der Handler)
	gr(wPost, permMessengerUse, "", false, `^/account/channels(?:/.*)?$`),
	// Startseite und Rücksprung nach Leerlauf selbst wählen (start_page.go): betrifft nur die eigene Person
	gr(wPost, permStartChoice, "", false, `^/account/start-page$`),
	gr(wPost, permSaverChoice, "", false, `^/account/saver$`),
	gr(wPost, permMessengerSetup, gateEverywhere, false, `^/admin/messenger/telegram/(?:token|check|enable|disable|options)$`),
	gr(wPost, permMessengerBlock, "", false, `^/admin/messenger/links`+gID+`/(?:block|unblock)$`),
	// Bereich Design (design_assets.go): Bild-Assets hochladen – design.edit an der Abteilung des Dokuments
	gr(wPost, permDesignEdit, docRef, false, `^/design/d`+gID+`/(?:assets|save|preview|block|label-save|label-preview|form-save|doc-save|signature-preview|draft|insert-ai|brand-image|image-use)$`),
	// Profil Folie (design_slide.go): Kopie und neue Folie legen eine Zeile des Infobildschirms an (forms.slides überall, im Handler
	// über slidesAllowed); die Kopie braucht dazu das Gestalten des Dokuments
	gr(wPost, permDesignEdit, docRef, false, `^/design/d`+gID+`/duplicate$`),
	// Bestandsmigration der Vorlagen (design_migrate.go): design.edit überall; je Dokument prüft der Handler Abteilung und Bearbeiten-Recht
	gr(wPost, permDesignEdit, gateEverywhere, false, `^/design/migrate(?:/force)?$`),
	gr(wPost, permDesignAdmin, gateEverywhere, false, `^/design/migrate/hide$`),
	gr(wPost, permTerminalSlides, gateEverywhere, false, `^/design/slides/new$`),
	// Import (design_import.go): Designpaket mit design.edit überall (Folie zusätzlich forms.slides, Bibliothek design.admin: im
	// Handler); Schriften, Bausteine und Formatvorlagen gelten für alle – nur der Design-Administrator überall
	gr(wPost, permDesignEdit, gateEverywhere, false, `^/design/(?:import/pack|restore-shipped)$`),
	gr(wPost, permDesignAdmin, gateEverywhere, false, `^/design/import/(?:font|fonts/[^/]+/(?:active|delete)|library/[^/]+/delete)$`),
	gr(wPost, permFormsCreate, "", false, `^/documents/?$`),
	gr(wPost, permFormsAdmin, "", false, `^/documents/settings$`),
	gr(wPost, permFormsAdmin, docRef, false, `^/documents`+gID+`/delete$`),
	// Vererbung (D3): Ableiten prüft die Abteilung im Handler; Veröffentlichen und Entscheiden nur überall
	gr(wPost, permFormsCreate, "", false, `^/documents`+gID+`/derive$`),
	gr(wPost, permFormsAdmin, gateEverywhere, false, `^/documents`+gID+`/(?:publish|exceptions`+gID+`/(?:decide|revoke))$`),
	gr(wPost, permFormsCreate, "", false, `^/documents`+gID+`/default$`), // Abteilung: forms.admin dort, Person: sie selbst – prüft der Handler
	gr(wPost, permFormsCreate, docRef, false, `^/documents`+gID+`/(?:base-check|exceptions)$`),
	gr(wPost, permFormsCreate, docRef, false, `^/documents`+gID+`/revisions(?:/[0-9]+/(?:submit|delete|edit))?$`),
	gr(wPost, permFormsRelease, docRef, false, `^/documents`+gID+`/revisions/[0-9]+/(?:return|release|submit-release)$`), // submit-release: das Recht zum Einreichen prüft der Handler zusätzlich
	// ── Messmittel (gauges.go): Löschen nur Bereichsadministrator; die Ziel-Abteilungen beim Anlegen
	// und Ändern prüft der Handler ──
	gr(wPost, permGaugesAdmin, gaugeRef, false, `^/gauges`+gID+`/delete$`),
	gr(wPost, permGaugesEdit, "", false, `^/gauges(?:/kinds)?/?$`),
	// ── Stücklisten (part_boms.go): anlegen und pflegen mit inventory.bom an der Abteilung der Stückliste, endgültig
	// löschen nur Bereichsadministrator Lager. Übernehmen in einen Vorgang folgt „Material am Vorgang“ (record_material.go) ──
	gr(wPost, "inventory.admin", partBomRef, false, `^/inventory/boms`+gID+`/delete$`),
	gr(wPost, permPartBom, "", false, `^/inventory/boms/?$`),
	gr(wPost, permPartBom, "", false, `^/inventory/boms/from-record$`),
	gr(wPost, permPartBom, "", false, `^/inventory/boms/import(?:/apply)?$`), // Datei-Import (part_bom_import.go): Ziel prüft der Handler
	gr(wPost, permPartBom, partBomRef, false, `^/inventory/boms`+gID+`/(?:edit|items(?:`+gID+`/(?:edit|delete))?)$`),
	gr(wPost, permGaugesEdit, gaugeRef, false, `^/gauges`+gID+`/(?:edit|retire)$`),
	gr(wPost, permGaugesCalibrate, gaugeRef, false, `^/gauges`+gID+`/(?:calibrate|ticket)$`),
	gr(wPost, permGaugesIssue, gaugeRef, false, `^/gauges`+gID+`/(?:issue|return|send|receive)$`),
	// ── Werkzeugarchiv (tooling*.go): Werkzeug an seiner Abteilung; Ziel-Abteilung, Anlage und Einsatzstelle prüft der
	// Handler. Arten und Gründe gelten für alle Abteilungen. Zurücknehmen: das Recht hängt am Schritt (Handler) ──
	gr(wPost, permToolingAdmin, toolingRef, false, `^/werkzeuge`+gID+`/delete$`),
	gr(wPost, permToolingEdit, toolingRef, false, `^/werkzeuge`+gID+`/edit$`),
	gr(wPost, permToolingSharpen, toolingRef, false, `^/werkzeuge`+gID+`/(?:geschaerft|lager|stumpf)$`),
	gr(wPost, permToolingSharpen, "", false, `^/werkzeuge/auftraege`+gID+`/(?:ergebnis|edit)$`), // je Werkzeug im Handler
	gr(wPost, permToolingRetire, toolingRef, false, `^/werkzeuge`+gID+`/(?:ausmustern|ablehnen)$`),
	gr(wPost, permToolingChange, toolingRef, false, `^/werkzeuge`+gID+`/(?:vorschlag|messer|ersetzen)$`),
	gr(wPost, permToolingView, toolingRef, false, `^/werkzeuge`+gID+`/(?:zurueck|kosten)$`), // Schritt bzw. Schärfen oder Bearbeiten prüft der Handler
	gr(wPost, permToolingView, "", false, `^/werkzeuge/auftraege`+gID+`/kosten$`),           // je Werkzeug im Handler
	gr(wPost, permToolingEdit, "", false, `^/werkzeuge(?:/reihe|/stellen(?:`+gID+`)?)?/?$`),
	// Kleinteile: das Recht am Teil, an den Lagerorten und „Lager buchen“ prüft der Handler
	gr(wPost, permToolingEdit, "", false, `^/werkzeuge/kleinteile(?:`+gID+`/(?:art|bereit))?$`),
	gr(wPost, permToolingSharpen, "", false, `^/werkzeuge/kleinteile`+gID+`/(?:versenden|geschaerft|stumpf)$`),
	gr(wPost, permToolingRetire, "", false, `^/werkzeuge/kleinteile`+gID+`/ausmustern$`),
	gr(wPost, permToolingView, "", false, `^/werkzeuge/kleinteile`+gID+`/zurueck$`),
	gr(wPost, permToolingEdit, gateEverywhere, false, `^/werkzeuge/lagerorte(?:`+gID+`(?:/delete)?)?$`),
	gr(wPost, permToolingChange, "", false, `^/werkzeuge/wechsel$`),
	gr(wPost, permToolingView, "", false, `^/werkzeuge/etiketten/print$`), // Drucker und Werkzeuge prüft der Handler
	gr(wPost, permToolingSharpen, "", false, `^/werkzeuge/schaerfen$`),
	gr(wPost, permToolingEdit, gateEverywhere, false, `^/werkzeuge/(?:arten|gruende|einheiten)(?:`+gID+`)?$`),
	gr(wPost, permToolingChange, "", false, `^/werkzeuge/einsaetze`+gID+`/werte$`), // Werkzeug und Anlage prüft der Handler
	// ── Labor (lab*.go): Löschen nur Bereichsadministrator; Anlage und Abteilung beim Anlegen und Ändern prüft der Handler ──
	gr(wPost, permLabAdmin, labOrderRef, false, `^/lab`+gID+`/delete$`),
	gr(wPost, permLabAdmin, labPlanRef, false, `^/lab/plans`+gID+`/delete$`),
	gr(wPost, permLabEdit, "", false, `^/lab/plans/?$`),
	gr(wPost, permLabEdit, labPlanRef, false, `^/lab/plans`+gID+`/edit$`),
	gr(wPost, permLabTest, "", false, `^/lab/?$`),
	gr(wPost, permLabRequest, "", false, `^/lab/apply$`),
	gr(wPost, permLabView, labOrderRef, false, `^/lab`+gID+`/deliver$`), // wer liefern darf, prüft labMayDeliver
	gr(wPost, permLabTest, labOrderRef, false, `^/lab`+gID+`/(?:accept|decline|recheck|ticket|values|import|import/apply|propose)$`),
	gr(wPost, permLabRelease, labOrderRef, false, `^/lab`+gID+`/(?:evaluate|approve|reject|reopen|protocol)$`),
	// ── Zertifikate (Let's Encrypt): Entfernen nur Bereichsadministrator, Full (strict) braucht Cloudflare ──
	gr(wPost, permCertsAdmin, "", false, `^/admin/server-config/certs/remove$`),
	gr(wPost, permCloudflare, "", false, `^/admin/server-config/certs/strict$`),
	gr(wPost, permCloudflare, "", false, `^/admin/server-config/cloudflare/mtls-(?:off|on)$`),
	// cloudflared auf diesem Server: prüfen, aktualisieren, zurück, neu starten (cloudflared_update.go); die
	// Prüfung „überall“ und system.server_config macht der Handler
	gr(wPost, permCloudflare, gateEverywhere, false, `^/admin/server-config/cloudflared/(?:check|install|rollback|restart|ask-cancel)$`),
	// Zugang für Cloudflare-Geräte: außer zum Ausschalten verlangt der Handler zusätzlich system.cloudflare (warp_page.go)
	gr(wPost, permWarp, gateEverywhere, false, `^/admin/network/cloudflare-geraete/[a-z]+$`),
	gr(wPost, permSSO, gateEverywhere, false, `^/admin/sso(?:/.*)?$`),
	gr(wPost, permSecurity, gateEverywhere, false, `^/admin/security(/smtp-tls|/unassigned-open)?$`),
	gr(wPost, permAttachCleanup, gateEverywhere, false, `^/admin/anhaenge/?$`),                                                     // zusätzlich nur Administratoren ohne Stammabteilungsgrenze (attachments_cleanup.go)
	gr(wPost, permLoadManage, gateEverywhere, false, `^/admin/auslastung/warnungen$`),                                              // Serverauslastung: Warngrenzen
	gr(wPost, permLoadManage, gateEverywhere, false, `^/admin/auslastung/zwischenspeicher$`),                                       // Valkey einstellen
	gr(wPost, permAdminHomeSwitch, gateEverywhere, false, `^/admin/security/admin-home$`),                                          // Schalter der Abteilungsgrenze (admin_home_switch.go); zusätzlich Kennwort und system.security im Handler
	gr(wPost, permSSO, gateEverywhere, false, `^/users/[^/]+/sso/expected$`),                                                       // Kennung vormerken (sso_account.go)
	gr(wPost, permSSH, gateEverywhere, false, `^/admin/server-config/ssh/(?:check|enable|disable|key/(?:generate|adopt|remove))$`), // zusätzlich verlangt der Handler system.cloudflare (ssh_cloudflare_web.go)
	gr(wPost, permMaintAbort, gateEverywhere, false, `^/admin/server-config/cloudflared/abort$`),
	// Terminal zum Linux-Host (host_terminal.go): Bestätigung nur mit dem Recht überall. GET-Wege prüft das Gate
	// nicht (permissionGate lässt GET durch) – Seite und Datenstrom prüfen Recht, Sitzung, Spiegel, Wartung,
	// Herkunft, Origin und Ticket selbst (TestHostTermGetRoutesWithoutRight).
	gr(wPost, permHostTerminal, gateEverywhere, false, `^/services/terminal/open$`),
	// Zusatzdienste (Grafana, code-server, n8n, Ollama …): neue Versionen prüfen (service_update.go)
	gr(wPost, permServiceUpdate, gateEverywhere, false, `^/admin/server-config/services/check$`),
	gr(wPost, permServiceUpdateRun, gateEverywhere, false, `^/admin/server-config/services/(?:update|config)$`), // Knopf und Haken
	// Kennwort-Tresor (vault.go): alles Schreibende nur mit vault.admin überall; der Handler verlangt zusätzlich system.server_config
	// (Update: auch system.service_update_run, Zertifikat: auch system.certs)
	gr(wPost, permVaultAdmin, gateEverywhere, false, `^/admin/server-config/vault/[a-z]+$`),
	// Kennwörter (vault_people_web.go): Die Abteilung der Person und das höhere Recht je Handlung prüft der Handler (vaultActs)
	gr(wPost, permVaultUse, "", false, `^/kennwoerter/aufklaerung$`),
	gr(wPost, permVaultManage, "", false, `^/kennwoerter/verwalten/[a-z0-9-]+/[a-z-]+$`),
	// Internetzugang: Stammzertifikat und Proxy treffen den ganzen Server – nur ohne Abteilungsgrenze, zusätzlich Kennwort (internet_access.go)
	gr(wPost, permServerConfig, gateEverywhere, false, `^/admin/server-config/internet/(?:check|apply|remove|confirm|revert|probe|proxy-check|proxy-apply|proxy-remove|sync)$`),
	// pgAdmin-Anmeldung über das PDH (pgadmin_sso.go): Schalter nur überall; zusätzlich verlangt der Handler system.server_config
	gr(wPost, permPgadminSSO, gateEverywhere, false, `^/admin/server-config/pgadmin-sso$`),
	gr(wPost, permCerts, "", false, `^/admin/server-config/certs/(?:settings|add|issue)$`),
	gr(wPost, permUnifi, "", false, `^/admin/server-config/(?:unifi|unifi/confirm|certs/lan|certs/lan6)$`), // Reiter „UniFi“ und Namen im Haus
	gr(wPost, permOmada, "", false, `^/admin/server-config/omada(?:/confirm|/check)?$`),                    // Reiter „Omada“
	// Seite „Netzwerk“: löschen nur Bereichsadministrator, anlegen und ändern mit system.network
	gr(wPost, permNetworkAdmin, "", false, `^/admin/network/(?:segments|wlans)`+gID+`/delete$`),
	// Freigabe für ESPPDH-Updates: ändert die Firewall (UniFi) oder legt ein Ticket an die IT an
	gr(wPost, permNetworkAdmin, "", false, `^/admin/network/segments`+gID+`/esppdh-fw$`),
	gr(wPost, permNetwork, "", false, `^/admin/network/(?:segments|wlans)(?:`+gID+`)?$`),
	gr(wPost, permNetwork, "", false, `^/admin/network/suggestions/(?:adopt|adopt-all|hide)$`),
	// Core-Einstellungen → Karte „Betriebssystem“: prüfen, aktualisieren, Haken beim PDH-Update (os_updates.go)
	gr(wPost, permOSUpdate, gateEverywhere, false, `^/core/settings/os-update/(?:check|install|config)$`),
	// Verwaltung → Support: Anfrage zum Supportvertrag verschicken (support.go)
	gr(wPost, permSupport, gateEverywhere, false, `^/admin/support/anfrage$`),
	// Seite „Gestaltung“: Firmenvorgaben des neuen Rahmens (ui_frame.go, nav_areas.go)
	gr(wPost, permUIDefaults, "", false, `^/admin/gestaltung/(?:frame|areas|zuordnen|zuordnen/reset|startseite-rolle)$`),
	// … Lesebereich (Zeilenvorgabe, Gäste dürfen schreiben): gilt für die ganze Firma, darum nur mit dem Recht überall
	gr(wPost, permUIDefaults, gateEverywhere, false, `^/admin/gestaltung/(?:lesebereich|erledigt|speichertaste)$`),
	// Verwaltungsbaum ordnen: gilt für alle, darum nur überall (settings_order.go)
	gr(wPost, permTreeOrder, gateEverywhere, false, `^/admin/gestaltung/baum$`),
	// Karte „Bildschirmschoner“: Firmeneinstellung, Profile, Geräte – nur mit dem Recht überall (screensaver_settings.go)
	gr(wPost, permUIDefaults, gateEverywhere, false, `^/admin/gestaltung/schoner(?:/profil(?:`+gID+`/delete)?|/geraet`+gID+`(?:/delete)?)?$`),
	// Karte „Klänge“: eigene Klangdateien hochladen und entfernen – gelten für die ganze Firma, darum nur überall (sounds.go)
	gr(wPost, permBrandingSounds, gateEverywhere, false, `^/admin/gestaltung/klaenge/(?:welcome|fault)(?:/delete)?$`),
	// Cockpit der Core-Einstellungen: Firmenvorgabe nur mit Oberflächen-Vorgaben überall (cockpit.go)
	gr(wPost, permUIDefaults, gateEverywhere, false, `^/core/settings/cockpit/default$`),
	// Übersicht eines Bereichs: Firmenvorgabe ebenso (area_overview.go)
	gr(wPost, permUIDefaults, gateEverywhere, false, `^/uebersicht/[a-z]+/default$`),
	// Leitstand: Raster speichern (Abteilung des Leitstands prüft der Handler), Standard für alle nur überall
	gr(wPost, permLeitstand, "", false, `^/leitstaende`+gID+`/raster/widgets$`),
	// … Zuordnung speichern, neu anlegen und löschen (Abteilung des Leitstands und Ziel-Abteilung prüft der Handler)
	gr(wPost, permLeitstand, "", false, `^/leitstaende(?:/new|`+gID+`(?:/delete)?)$`),
	gr(wPost, permLeitstand, gateEverywhere, false, `^/leitstaende`+gID+`/default$`),
	// Dashboards der Abteilungen: Zusammenstellung, Anlegen, Umbenennen, Löschen (Abteilung des Dashboards prüft der Handler, dept_dashboards.go)
	gr(wPost, permLeitstand, "", false, `^/dashboards(?:/new|`+gID+`/(?:widgets|rename|delete))$`),
	// Rastermodus: Firmenvorgabe der Anordnung einer Seite nur mit Oberflächen-Vorgaben überall (raster_web.go)
	gr(wPost, permUIDefaults, gateEverywhere, false, `^/ui/raster/[a-z][a-z0-9-]{0,32}/firm$`),
	// Etiketten-Designer: Vorlagen gelten für das ganze Unternehmen (label_templates_web.go)
	gr(wPost, permLabelsDesign, gateEverywhere, false, `^/labels/designer(?:/.*)?$`),
	// Infobildschirm: Folien anlegen, ändern, verschieben, löschen mit forms.slides (überall; früher terminal.slides.edit)
	gr(wPost, permTerminalSlides, gateEverywhere, false, `^/terminal-slides(?:`+gID+`(?:/delete|/move|/convert|/rules|/rules`+gID+`/delete)?)?/?$`),
	// … und Folien für den Bildschirmschoner freigeben (der Handler verlangt zusätzlich forms.slides überall)
	gr(wPost, permSaverRelease, gateEverywhere, false, `^/terminal-slides`+gID+`/schoner$`),
	// … und den eigenen Browser einem Schoner-Profil zuordnen (Aufgabe 9; Start und Entsperren brauchen kein Recht)
	gr(wPost, permSaverAssign, "", false, `^/schoner/geraet$`),
	// Bildschirmschoner für Windows (screensaver_pc_admin.go): Codes und Befehle mit dem Recht in einer Abteilung
	// (der Handler prüft das Profil), Codes und PCs an der Abteilung ihres Profils, Signieren nur überall
	gr(wPost, permSaverWindows, "", false, `^/admin/schoner-windows/(?:code|befehl)$`),
	gr(wPost, permSaverWindows, "screensaver_pc_code", false, `^/admin/schoner-windows/code`+gID+`/revoke$`),
	gr(wPost, permSaverWindows, "screensaver_pc", false, `^/admin/schoner-windows/pc`+gID+`$`),
	gr(wPost, permSaverWindows, gateEverywhere, false, `^/admin/schoner-windows/signieren$`),
	// Pipinet: Geräteidentität sperren – nur überall
	gr(wPost, permDevicesAdmin, gateEverywhere, false, `^/admin/geraeteidentitaeten`+gID+`/sperren$`),
	// Schnittstelle domainctl: Schalter und Schlüssel nur überall; eine Kopie freischalten heißt Benutzer verwalten
	gr(wPost, permDirectorySync, gateEverywhere, false, `^/admin/domainctl$`),
	gr(wPost, permManageUsers, gateEverywhere, false, `^/users`+gID+`/freischalten$`),
	// … und eine Sperre aus domainctl aufheben (der Handler verlangt zusätzlich system.directory_sync überall)
	gr(wPost, permManageUsers, gateEverywhere, false, `^/users`+gID+`/sperre-aufheben$`),
	gr(wPost, permManageUsers, gateEverywhere, false, `^/users`+gID+`/domainctl-verknuepfung-loesen$`),
	// Karte „Dieser Server“: Adresse fest einstellen, DNS ändern, bestätigen nur mit system.server_config
	// (der Handler verlangt zusätzlich die Rolle Administrator, canServerConfig)
	gr(wPost, "system.server_config", "", false, `^/admin/network/server/(?:fix|dns|edit|confirm)$`),
	gr(wPost, "system.server_config", "", false, `^/admin/network/card-mode$`),
	gr(wPost, "system.server_config", "", false, `^/admin/network/tailnet/einrichten$`),
	gr(wPost, "system.server_config", "", false, `^/admin/network/auto-nets$`),
	// Reiter „SNMP“: Profil löschen nur Bereichsadministrator, anlegen und ändern mit system.snmp
	gr(wPost, permSNMPAdmin, "", false, `^/admin/server-config/snmp/profiles`+gID+`/delete$`),
	gr(wPost, permSNMP, "", false, `^/admin/server-config/snmp/profiles(?:`+gID+`)?$`),
	// ESPPDH: Gerät löschen nur Bereichsadministrator; anlegen, ändern, sperren, neues Kennwort,
	// Firmware bauen und Bau abbrechen mit esppdh.edit (für ein Gerät in der Abteilung seiner Anlage)
	gr(wPost, permESPAdmin, esppdhRef, false, `^/import/esppdh`+gID+`/delete$`),
	gr(wPost, permESPEdit, esppdhRef, false, `^/import/esppdh`+gID+`(?:/lock|/password|/web-password(?:/new)?|/build(?:`+gID+`/cancel)?|/grenzen|/geprueft|/ergaenzen|/kalibrieren|/grundmass)?$`),
	gr(wPost, permESPEdit, "", false, `^/import/esppdh/?$`),
	gr(wPost, permESPEdit, "", false, `^/import/esppdh/vorlage$`), // Assistent „Aus Vorlage“ (esppdh_wizard.go)
	// Eigene Vorlagen gelten für alle Abteilungen: die Handler prüfen zusätzlich „überall“ (esppdh_own.go)
	gr(wPost, permESPAdmin, "", false, `^/import/esppdh/vorlagen`+gID+`/delete$`),
	gr(wPost, permESPTemplates, "", false, `^/import/esppdh/vorlagen(?:`+gID+`(?:/freigeben|/verwerfen|/anbieten)?)?$`),
	// Firmware übers Netz aufspielen mit esppdh.ota am Gerät (esppdh_ota.go)
	gr(wPost, permESPOTA, esppdhRef, false, `^/import/esppdh`+gID+`/ota$`),
	// Sammelaktion: esppdh.ota (der Knopf prüft zusätzlich „überall“)
	gr(wPost, permESPOTA, "", false, `^/import/esppdh/ota-all(?:/start|`+gID+`/cancel)?$`),
	// ── Löschvormerkung von Stammdaten über die Schnittstelle ──
	gr("DELETE", "inventory.edit", "part", false, `^(?:/api/v1)?/inventory`+gID+gEnd),
	gr("DELETE", "inventory.edit", "storage", false, `^(?:/api/v1)?/storage`+gID+gEnd),
	gr("DELETE", "directory.edit", "business_partner", false, `^(?:/api/v1)?/directory`+gID+gEnd),
	gr("DELETE", "infrastructure.edit", "infrastructure", false, `^(?:/api/v1)?/infrastructure`+gID+gEnd),

	// ── Verbindungen: Zertifikat der Fremddatenbank lesen (wie Verbindung bearbeiten) ──
	gr(wPost, "import.write", "", false, `^/import/connections/fingerprint$`),
	// Prüfliste des Brokers mit eigenem Namen (Zustände sieht, wer die Verbindung bearbeiten darf)
	gr("GET", "import.write", "", false, `^/import/connections`+gID+`/broker/checklist$`),
	// Ports des eingebauten Brokers in der Firewall des Servers öffnen (wer den Broker einrichtet)
	gr(wPost, "import.write", "", false, `^/import/connections`+gID+`/broker/firewall$`),
	gr(wPost, "import.write", "", false, `^/import/connections`+gID+`/broker/setup$`),
	gr(wPost, "export.write", "", false, `^/export/connections/fingerprint$`),
	// ── Zuordnungen: Sammel-Anlage (Vorschläge übernehmen) wie Verbindung bearbeiten; Abteilung je Anlage im Handler ──
	gr(wPost, "import.write", "", false, `^/import/connections`+gID+`/mappings/bulk$`),
	gr(wPost, "import.write", "", false, `^/import/connections`+gID+`/mappings`+gID+`/infrastructure$`),
	gr(wPost, "export.write", "", false, `^/export/connections`+gID+`/mappings/bulk$`),
	// Vorschläge zum Abhaken lesen Quellwerte (Broker, Datei, Server) – wie Verbindung bearbeiten
	gr("GET", "import.write", "", false, `^/import/connections`+gID+`/suggestions$`),
	gr("GET", "export.write", "", false, `^/export/connections`+gID+`/suggestions$`),
	// ── Berechnete Werte (calc_values.go): lesen und Formel prüfen wie Import ansehen, schreiben wie Verbindung bearbeiten; Abteilung der Anlage im Handler ──
	gr("GET", "import.read", "", false, `^/import/calc(?:/inputs)?$`),
	gr(wPost, "import.read", "", false, `^/import/calc/check$`),
	gr(wPost, "import.write", "", false, `^/import/calc/values(?s:/.*)?$`),
	// ── Explorer: Testschreiben/Senden wie Verbindung bearbeiten (Erkunden selbst: import/export.execute im Handler) ──
	gr(wPost, "import.write", "", false, `^/import/connections`+gID+`/explorer/(?:mqtt/publish|opcua/write|modbus/write)$`),
	gr(wPost, "export.write", "", false, `^/export/connections`+gID+`/explorer/(?:mqtt/publish|opcua/write|modbus/write)$`),
	// ── Abgleich mit Fremdsystemen: löschen nur Bereichsadministrator, einrichten mit sync.edit ──
	gr(wPost, permSyncAdmin, syncRef, false, `^/sync`+gID+`/delete-web$`),
	gr(wPost, permSyncEdit, syncRef, false, `^/sync`+gID+`/(?:source|target|maps|comments|feedback|ack|test-dry|test-write|interval|template|logo|logo-delete)-web$`),
	gr(wPost, permSyncRun, syncRef, false, `^/sync`+gID+`/(?:arm|pause|run|retro-preview|retro)-web$`),
	gr(wPost, permSyncRun, syncRef, false, `^/sync`+gID+`/outbox/[0-9]+/retry-web$`),
	// Importe verwalten (Löschen importierter Vorgänge): sync.admin am Profil; gelöschte Profile nur überall.
	gr(wPost, permSyncAdmin, syncRef, false, `^/sync/imports`+gID+`/(?:preview|run)$`),
	gr(wPost, permSyncAdmin, gateEverywhere, false, `^/sync/imports/orphan`+gID+`/(?:preview|run)$`),
	gr(wPost, permSyncEdit, "", false, `^/sync/new-web$`),
	// ── Datennetz: entfernen nur Bereichsadministrator, anlegen und sperren mit datanet.edit ──
	gr(wPost, permDataNetAdmin, dataNetRef, false, `^/datanet/clients`+gID+`/delete$`),
	gr(wPost, permDataNetEdit, dataNetRef, false, `^/datanet/clients`+gID+`/revoke$`),
	gr(wPost, permDataNetEdit, "", false, `^/datanet/clients$`),
	gr(wPost, permDataNetAdmin, "", false, `^/datanet/settings$`),
	gr(wPost, permDataNetAdmin, "", false, `^/datanet/servers/[a-z0-9-]{1,63}/delete$`),
	gr(wPost, permDataNetAdmin, "", false, `^/datanet/check/fix$`),
	// Material am Vorgang (…/pending-parts) steht bei keiner Vorgangsart: Auswahl, Reservieren und
	// Entfernen folgen einer eigenen Regel mit Lagerort (record_material.go). Die Module fragen sie
	// bei jedem Schreiben und antworten ohne sie 503 (inventory.PendingPartCheck).
	// ── Störungen (Melden bleibt für alle offen) ──
	gr(wPost, "faults.resolve", "fault", true, `^(?:/api/v1)?/faults`+gID+`/resolve$`),
	gr(wPost, "faults.edit", "fault", true, `^/faults`+gID+`/(?:analyze|infrastructure-web)$`),
	gr(wAll, "faults.edit", "fault", true, apiV1+`/faults`+gID+`/(?:analyze|cost-center|due-date|actions)`+gAny),
	// ── Tickets (Melden und Kommentieren bleiben offen) ──
	gr(wPost, "tickets.resolve", "ticket", true, `^/tickets`+gID+`/resolve-web$`),
	gr(wPost, "tickets.resolve", "ticket", true, apiV1+`/tickets`+gID+`/resolve$`),
	gr(wPost, "tickets.edit", "ticket", true, `^/tickets`+gID+`/(?:status-web|infrastructure-web)$`),
	gr(wAll, "tickets.edit", "ticket", true, apiV1+`/tickets`+gID+`/(?:status|cost-center|due-date|actions)`+gAny),
	// ── Wartung ──
	gr(wPost, "maintenance.edit", "", false, `^/maintenance/(?:generate|plans`+gID+`/duplicate-web)$`),
	gr(wPost, "maintenance.edit", "maintenance_plan", false, `^/maintenance/plans`+gID+`/yearplan$`),
	gr(wPost, "maintenance.edit", "", false, `^/maintenance/yearplan$`),
	gr(wPost, "maintenance.admin", "", false, `^/maintenance/rules$`),
	gr(wPost, "maintenance.admin", "", false, `^/maintenance/production-default$`),
	gr(wPost, "maintenance.edit", "", false, `^/maintenance/visits`+gID+`/(?:move|staff|reset)$`), // Plan-Recht prüft visitGuard
	gr(wPost, "maintenance.edit", "maintenance_task", true, `^/maintenance/tasks`+gID+`/(?:start-web|edit-web)$`),
	gr(wAll, "maintenance.edit", "maintenance_plan", false, apiV1+`/maintenance/plans`+gID+gAny), // wie der Plan-Editor: Abteilung des Plans
	gr(wAll, "maintenance.edit", "", false, apiV1+`/maintenance/(?:plans|checklists|checklist-items)(?s:/.*)?$`),
	gr(wPost, "maintenance.edit", "", false, apiV1+`/maintenance/tasks(?:/generate)?/?$`),
	gr(wPost, "maintenance.complete", "maintenance_task", true, apiV1+`/maintenance/tasks`+gID+`/complete$`),
	gr(wAll, "maintenance.edit", "maintenance_task", true, apiV1+`/maintenance/tasks`+gID+`/(?:due-date|start|steps|checklists|actions)`+gAny),
	// Älteres Checklisten-Modul (Seite „Checklisten-Vorlagen“): Protokoll am Auftrag, sonst Vorlagen
	gr(wAll, "maintenance.edit", "maintenance_task", true, apiV1+`/checklists/task`+gID+gAny),
	gr(wAll, "maintenance.edit", "", false, apiV1+`/checklists`+gAny),
	// ── Aufgaben und Projekte ──
	gr(wPost, "tasks.edit", "", false, apiV1+`/tasks/?$`),
	gr(wAll, "tasks.edit", "task", true, apiV1+`/tasks`+gID+`/(?:edit|status|resolve|actions)`+gAny),
	gr(wPost, "projects.edit", "", false, apiV1+`/projects/?$`),
	gr(wPost, "projects.edit", "project", true, apiV1+`/projects`+gID+`/edit$`),
	gr(wPost, "projects.edit", "project", false, `^/projects`+gID+`/(?:infrastructure|status)$`),
	// Generalüberholung (overhaul.go): der Handler verlangt zusätzlich das Bearbeiten-Recht der Gegenseite
	gr(wPost, "projects.edit", "project", false, `^/projects`+gID+`/overhaul$`),
	// Projektbudget (project_budget.go): Plan, Kosten erfassen und streichen
	gr(wPost, permBudgetEdit, "project", false, `^/projects`+gID+`/budget(?:/costs(?:/[0-9a-fA-F-]{36}/remove)?)?$`),
	// Ressourcen (project_resources.go): Einsätze planen, ändern, entfernen
	gr(wPost, "projects.edit", "project", false, `^/projects`+gID+`/resources(?:/[0-9a-fA-F-]{36}(?:/remove)?)?$`),
	gr(wPost, "maintenance.edit", "maintenance_task", false, `^/maintenance/tasks`+gID+`/overhaul$`),
	// Meilensteine (milestones.go): anlegen, ändern, Reihenfolge – projects.edit am Projekt; endgültig löschen nur
	// projects.admin. Der Status-Weg (…/status) prüft selbst: auch die verantwortliche Person des Meilensteins darf.
	gr(wPost, "projects.edit", "project", false, `^/projects`+gID+`/milestones(?:/[0-9a-fA-F-]{36}(?:/move|/tasks)?)?$`),
	gr(wPost, "projects.admin", "project", false, `^/projects`+gID+`/milestones/[0-9a-fA-F-]{36}/delete$`),
	gr(wPost, "projects.edit", "project", false, `^/projects`+gID+`/milestones/board$`),
	// Schnittstelle (milestones_api.go): grob vorab; am Projekt des Meilensteins prüft der Handler (nicht sichtbar = 404).
	// Erreichen und Status: apiV1OpenWrites
	gr(wPost, "projects.edit", "project", false, apiV1+`/projects`+gID+`/milestones$`),
	gr("PUT", "projects.edit", "", false, apiV1+`/milestones`+gID+`$`),
	gr(wPost, "projects.edit", "", false, apiV1+`/milestones`+gID+`/tasks$`),
	gr("DELETE", "projects.admin", "", false, apiV1+`/milestones`+gID+`$`),
	// ── IT ──
	gr(wPost, "it.edit", "", false, `^(?:/api/v1)?/it/?$`),
	gr(wAll, "it.edit", "it_asset", true, `^(?:/api/v1)?/it`+gID+`/(?:edit-web|status-web|status)$`),
	gr(wPost, itNetPermAdmin, "it_asset", false, `^/it`+gID+`/(?:delete-web|unmark-web)$`),
	gr(wPost, itNetPermAdmin, "", false, `^/it/loeschungen(?:`+gID+`/(?:start|mark|stop))?$`), // je Gerät und Vorgang prüft it_deletion.go
	gr(wPost, permITNetsync, "", false, `^/it/net/blocked`+gID+`/allow$`),
	// Netz-Abgleich: einrichten und Vorschläge mit it.netsync, Schalter am Asset mit it.edit (Abteilung des Assets)
	gr(wPost, permITNetsync, "", false, `^/it/net/(?:settings|run|candidates/adopt|candidates/ignore)$`),
	gr(wPost, "it.edit", "it_asset", false, `^/it`+gID+`/net-(?:monitor|detach|reattach|grace)$`),
	// SNMP-Geräteliste: pflegen, prüfen, ein-/ausschalten mit it.netsync; aus der Liste
	// entfernen nur der Bereichsadministrator IT
	gr(wPost, itNetPermAdmin, "", false, `^/it/net/snmp/targets`+gID+`/remove$`),
	gr(wPost, permITNetsync, "", false, `^/it/net/snmp/targets(?:`+gID+`(?:/enabled|/check)?)?$`),
	// IT-Kategorien: anlegen, ändern, aus-/einblenden mit it.categories (Einstellungen ohne Abteilung);
	// endgültig löschen nur der Bereichsadministrator IT (nur unbenutzte Kategorien)
	gr(wPost, itNetPermAdmin, "", false, `^/it/categories/[a-z0-9-]+/delete$`),
	gr(wPost, permITCategories, "", false, `^/it/categories(?:/[a-z0-9-]+(?:/active)?)?$`),
	// ── Lager und Lagerorte (Stammdaten) ──
	gr(wPost, "inventory.create", "", false, `^(?:/api/v1)?/inventory/?$`),
	gr(wPost, "inventory.edit", "", false, apiV1+`/inventory/(?:fields|field-sets)(?s:/.*)?$`),
	gr(wPost, "inventory.edit", "part", false, apiV1+`/inventory`+gID+`(?:/field-sets?|/fields)?/?$`),
	gr(wPost, "inventory.book", "", false, apiV1+`/inventory/book/?$`),
	gr(wPost, "inventory.storno", "", false, `^/inventory/movements`+gID+`/storno/?$`), // Storno (Sonderrecht): je Zeile und Ort prüft der Handler
	gr(wPost, "inventory.book", "", false, `^/inventory/transfer/?$`),                  // Umbuchen: je Position und Ort prüft der Handler
	// Betriebsmittelausgabe (bm.go): den Ort bzw. das Teil prüft der Handler (hasPermRec)
	// /bm/person (bm.issue oder bm.order), /bm/reserve, /bm/reservation/cancel, /bm/order/(create|approve|cancel)
	// und /bm/loan/* (Verantwortliche, auch ohne Betriebsmittelrecht) prüft allein der Handler
	gr(wPost, "bm.issue", "", false, `^/bm/(?:issue|return|move|order/book)/?$`),
	gr(wPost, "inventory.correct", "", false, `^/bm/correct/?$`), // Berichtigen: Recht je Zeile und Ort prüft der Handler
	gr(wPost, "bm.admin", "", false, `^/bm/(?:point|store|store/delete|levels|terminal|responsible|part/[0-9a-fA-F-]{36}/returnable)/?$`),
	// Inventur: anlegen, zählen, ergänzen, abbrechen und buchen; Orte, Zeilen und inventory.correct
	// prüft der Handler (stock_rights.go). Lesen (GET) prüft er ebenso – diese Sperre lässt GET durch.
	gr(wPost, "inventory.admin", "", false, `^/inventory/stocktake`+gID+`/reverse/?$`), // Inventur stornieren: alle Orte prüft der Handler
	// Protokoll einer alten Inventur erstellen: auch nur prüfend (gateAltPerms); der Handler prüft je Ort
	gr(wPost, "inventory.audit", "", false, `^/inventory/stocktake`+gID+`/protocol/?$`),
	gr(wPost, "inventory.book", "", false, apiV1+`/inventory/stocktake(?s:/.*)?$`),
	gr(wPost, "inventory.book", "", false, `^/inventory/stocktake(?s:/.*)?$`), // Seiten (stock_stocktake.go)
	// Gesamtinventur: der Handler prüft je Aktion inventory.review (überall bzw. in der Abteilung des Teils) oder inventory.book an den Orten
	gr(wPost, "inventory.review", "", false, `^/inventory/campaigns(?s:/.*)?$`),
	// Lagerorte anlegen über die Schnittstelle: Unterort mit inventory.create in der Abteilung des
	// Elternknotens (wie StorageAddChild); oberster Ort entsteht dort immer ohne Abteilung → Recht
	// überall. In der Oberfläche prüfen die Handler selbst (Meldung im Formular statt JSON).
	gr(wPost, "inventory.create", "storage", false, apiV1+`/storage`+gID+`/children$`),
	gr(wPost, "inventory.create", "", false, `^/storage(?:/?|`+gID+`/children-web)$`),
	gr(wPost, "inventory.create", gateEverywhere, false, apiV1+`/storage/?$`),
	gr(wPost, "inventory.edit", "storage", false, apiV1+`/storage`+gID+gEnd),
	// ── Hersteller & Lieferanten über die Schnittstelle ──
	gr(wPost, "directory.edit", "", false, apiV1+`/directory/?$`),
	gr(wPost, "directory.edit", "business_partner", false, apiV1+`/directory`+gID+gEnd),
	// ── Stammdaten (masterdata_web.go): anlegen aus Auswahlfeld/Menüband, Dubletten zusammenführen nur mit
	// Recht überall (die Einträge haben keine Abteilung) ──
	gr(wPost, "directory.edit", "", false, `^/stammdaten/neu/partner$`),
	gr(wPost, permCostCenters, "", false, `^/stammdaten/neu/kostenstelle$`),
	gr(wPost, permDirectoryAdmin, gateEverywhere, false, `^/admin/stammdaten/partner/zusammenfuehren$`),
	gr(wPost, permCostCenters, gateEverywhere, false, `^/admin/stammdaten/kostenstelle/zusammenfuehren$`),
	// ── Benutzer über die Schnittstelle: Rang und Admin-Rolle prüft der Handler (api_guard.go) ──
	gr(wPost, "system.manage_users", "", false, apiV1+`/users/register$`),
	gr("DELETE", "system.manage_users", "", false, apiV1+`/users/[^/]+/?$`),
	// ── Infrastruktur über die Schnittstelle: ändern in der Abteilung des Elements, beim Anlegen prüft
	// der Handler das übergeordnete Element (api_guard.go) ──
	gr(wPost, "infrastructure.edit", "", false, apiV1+`/infrastructure/?$`),
	gr(wPost, "infrastructure.edit", "infrastructure", false, apiV1+`/infrastructure`+gID+gEnd),
	// ── Kostenstellen über die Schnittstelle: anlegen, ändern und deaktivieren wie in den Stammdaten
	// (seit 0.82.110 auch das Anlegen; die Auswahl „Kostenstelle“ zeigt „Neu“ nur mit dem Recht). Ersatzrecht
	// system.manage_roles über gateAltPerms – wie die Anzeige CanCostCenters (handler.go) ──
	gr(wPost, permCostCenters, "", false, apiV1+`/costcenters/?$`),
	gr("POST DELETE", permCostCenters, "", false, apiV1+`/costcenters/[^/]+/?$`),
	// ── Schichten über die Schnittstelle (Abwesenheit beantragen prüft der Handler) ──
	gr(wPost, "absences.approve", "", false, apiV1+`/shifts/absences/[^/]+/approve$`),
	gr(wAll, "shifts.edit", "", false, apiV1+`/shifts/(?:models|assign|patterns|plans|teams)(?s:/.*)?$`),
	// ── Energiedaten: Messstellen anlegen und ändern mit energy.edit (Anlage bzw. Datensatz prüft der Handler) ──
	gr(wPost, permEnergyEdit, "", false, `^/energy/meters/save-web$`),
	gr(wPost, permEnergyThresholds, meterRef, false, `^/energy/meters`+gID+`/thresholds/save-web$`),
	// Fassungen der Formel: geplant mit energy.edit; ein Datum bis heute (Neurechnung) prüft der Handler auf energy.admin
	gr(wPost, permEnergyEdit, meterRef, false, `^/energy/meters`+gID+`/versions/(?:preview|save-web|`+uuidRe+`/delete-web)$`),
	gr(wPost, permEnergyAdmin, "", false, `^/energy/settings-web$`), // Einstellungen: nur Bereichsadministrator
	// ── Rüstzeiten: anlegen, bearbeiten und beenden mit setup.edit (für den Datensatz in seiner Abteilung) ──
	gr(wPost, permSetupEdit, "", false, `^/setup/?$`),
	gr(wPost, permSetupEdit, setupRef, false, `^/setup`+gID+`/(?:edit|finish|people)-web$`),
	gr(wPost, permSetupEdit, gateEverywhere, false, `^/core/settings/setup-web$`),        // maximale Rüstzeit und Karenzzeit (firmenweit)
	gr(wPost, permDowntimeEdit, gateEverywhere, false, `^/core/settings/downtime-web$`),  // Stillstände: Tage bis zum Archivieren (firmenweit)
	gr(wPost, permTimeAdmin, gateEverywhere, false, `^/core/settings/time-web$`),         // Zeiterfassung: Regelarbeitszeit (firmenweit)
	gr(wPost, permTimeAdmin, gateEverywhere, false, `^/core/settings/time-factors-web$`), // Zeiterfassung: Faktoren produktionsfrei
	// Katalog der Gründe und Rüsttasten (Stamm)
	// (pflegen mit setup.edit, löschen nur setup.admin; Grund löschen = action=delete auf reasons-web, prüft der Handler)
	gr(wPost, permSetupAdmin, "", false, `^/setup/buttons`+gID+`/delete-web$`),
	gr(wPost, permSetupEdit, "", false, `^/setup/(?:reasons-web|buttons-web|buttons`+gID+`/move-web)$`),
	// Zuordnung der Rüsttasten und Höchstdauer an der Anlage: Infrastruktur bearbeiten (in der Abteilung der Anlage)
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/setup-(?:buttons|max)-web$`),
	// ── Stillstandsgründe: Katalog pflegen mit downtime.edit (Löschen eines Grundes prüft der Handler: downtime.admin) ──
	gr(wPost, permDowntimeEdit, "", false, `^/downtime/(?:reasons-web|reasons`+gID+`/move-web)$`),
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/downtime-reasons-web$`),
	// Arbeitszeiten der Anlage (Schichten, Pausen, Ausnahmen): Infrastruktur bearbeiten in der Abteilung der Anlage
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/work-times-web$`),
	// Bäume per Ziehen umhängen (tree_move.go): Recht am Knoten hier, am Ziel prüft der Handler
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/move$`),
	// Lageplan-Editor (siteplan_edit.go): Anlagenplan in der Abteilung der Anlage, Geländeplan nur ohne Abteilungsbeschränkung
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/lageplan/(?:bild|flaechen|entfernen)$`),
	gr(wPost, "infrastructure.edit", gateEverywhere, false, `^/lageplan/gelaende/(?:bild|flaechen|entfernen)$`),
	// Standort und Zugehörigkeit (asset_links_web.go): Recht am Gerät hier, Sicht auf das Ziel prüft saveAssetLinks
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/links$`),
	// Schläuche erfassen und Nachfolger (hoses.go); übergeordnete Anlage und Projektmodus prüft der Handler
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/(hoses|hose-successor)$`),
	// Reiter „Ersatzteile“ der Anlage (infra_parts_tab.go): Originalteil/Alternativartikel bestätigen; „verantwortlich oder
	// Bereichsadministrator“ prüft der Handler zusätzlich
	gr(wPost, "infrastructure.edit", "infrastructure", false, `^/infrastructure`+gID+`/parts-confirm$`),
	// Anlagen am Ersatzteil (asset_links_part.go): das Recht muss irgendwo vorhanden sein; je Anlage und
	// die Sicht auf das Teil prüft savePartUses
	gr(wPost, "infrastructure.edit", "", false, `^/inventory`+gID+`/used-in$`),
	// Messwerte aus Datei: Recht „Anlagenwerte eintragen“ oder „Infrastruktur bearbeiten“ irgendwo; je Zeile prüft der Handler die Anlage
	gr(wPost, permReadings, "", false, `^/readings/import/(?:preview|apply)$`),
	// Tanken (fuel_web.go): Recht „Anlagenwerte eintragen“ oder „Infrastruktur bearbeiten“ irgendwo; je Anlage prüft der Handler (mayEnterReadings)
	gr(wPost, permReadings, "", false, `^/infrastructure`+gID+`/fuel$`),
	// Betriebsmittel „Erfassen“ und „Erfasste Werte“ (equipment_capture.go, equipment_readings.go): Recht irgendwo; das Gerät prüft der Handler
	gr(wPost, permReadings, "", false, `^/betriebsmittel/(?:erfassen|werte`+gID+`/ungueltig)$`),
	gr(wPost, "infrastructure.admin", "infrastructure", false, `^/infrastructure`+gID+`/obligations`+gID+`/delete$`), // zweite Sperre neben dem Handler (obligationAccess)
	gr(wPost, "inventory.edit", "storage", false, `^/storage`+gID+`/move$`),
	gr(wPost, permCompanyEdit, "", false, `^/infrastructure/company(/fiscal)?$`), // überall: canEditCompany
	// ── Vorgänge-Board per Ziehen (work_move.go): einzeln wie Bearbeiten (Beteiligte dürfen –
	// ohne work.board_move öffnet dann der Assistent), mehrere nur mit work.board_move;
	// der Handler prüft je Vorgang Sicht, Status und das Recht in der Abteilung ──
	gr(wPost, "edit", "*", true, `^/work/(ticket|fault|task|maintenance)`+gID+`/(?:move|wait)$`),
	gr(wPost, permWorkBoardMove, "", false, `^/work/(?:ticket|fault|task|maintenance)/move$`),
	// ── Aus dem Archiv zurückholen (record_reopen.go): Recht der Art in der Abteilung des
	// Vorgangs; <bereich>.admin schließt es ein (rbac.Scope). Der Handler prüft dasselbe. ──
	gr(wPost, "tickets.reopen", "ticket", false, `^/records/ticket`+gID+`/reopen$`),
	gr(wPost, "faults.reopen", "fault", false, `^/records/fault`+gID+`/reopen$`),
	gr(wPost, "tasks.reopen", "task", false, `^/records/task`+gID+`/reopen$`),
	gr(wPost, "maintenance.reopen", "maintenance_task", false, `^/records/maintenance_task`+gID+`/reopen$`),
	gr(wPost, "setup.reopen", setupRef, false, `^/records/setup`+gID+`/reopen$`),
	gr(wPost, "downtime.reopen", "downtime", false, `^/records/downtime`+gID+`/reopen$`),
	gr(wPost, permDowntimeEdit, "downtime", false, `^/downtime`+gID+`/end$`), // laufenden Stillstand von Hand beenden
	// ── Kennzeichen „geplant in produktionsfreier Zeit“ (record_planned.go), je Art ein Recht ──
	gr(wPost, "faults.planned", "fault", false, `^/records/fault`+gID+`/planned$`),
	gr(wPost, "tickets.planned", "ticket", false, `^/records/ticket`+gID+`/planned$`),
	gr(wPost, "tasks.planned", "task", false, `^/records/task`+gID+`/planned$`),
	// Zeitraum „Anlage steht dafür“ (planned_stop.go); die Antworten prüft der Handler am Recht der Anlage
	gr(wPost, "maintenance.edit", "maintenance_task", false, `^/planned-stop/maintenance`+gID+`/period$`),
	gr(wPost, "tasks.edit", "task", false, `^/planned-stop/task`+gID+`/period$`),
	// ── Erledigte Störung oder Aufgabe wieder öffnen (record_open_again.go): wie der Status am Ticket ──
	gr(wPost, "faults.edit", "fault", true, `^/records/fault`+gID+`/open-again$`),
	gr(wPost, "tasks.edit", "task", true, `^/records/task`+gID+`/open-again$`),
	// ── Beteiligte, Gruppe, Archiv an beliebigen Vorgängen ──
	// Zuständige ändern darf, wer die Art bearbeiten darf, und wer beteiligt ist (Verantwortliche,
	// Zuständige – auch weitere, wie bisher die eine zugewiesene Person –, Gruppe).
	gr(wPost, "edit", "*", true, `^/records/([a-z_]+)`+gID+`/(?:people|group|parties)(?s:/.*)?$`),
	// Maßnahmen-Baustein: wie die Schnittstelle …/actions (Bearbeiten des Moduls, Beteiligte dürfen)
	// ── KI-Zugang: je Art des Vorschlags eine Route mit ihrem Recht – Feldsatz anlegen (mcp_fieldsets.go),
	// Zuordnungsliste eines Abgleichs übernehmen (mcp_syncmap_page.go). Die Handler lehnen die andere Art
	// ab und prüfen die Abteilung des Profils und der Anlagen; Verwerfen prüft der Handler ──
	gr(wPost, "fieldsets.manage", "", false, `^/ki-vorschlag`+gID+`$`),
	gr(wPost, permSyncEdit, "", false, `^/ki-vorschlag`+gID+`/uebernehmen$`),
	gr(wPost, permMCPUse, "", false, `^/ki-vorschlag`+gID+`/buchen$`), // Fachrechte und Recht des Bereichs prüft der Handler
	// „+“ an Auswahlfeldern: Auswahlwerte gelten für alle, das Recht hat keine Abteilungsebene (fieldsets_options.go)
	gr(wPost, permFieldsetsOptions, "", false, `^/fieldsets/fields`+gID+`/options$`),
	gr(wPost, "edit", "*", true, `^/records/actions/([a-z_]+)`+gID+`$`),
	gr(wPost, "done", "*", true, `^/records/([a-z_]+)`+gID+`/archive$`),
}

// PermissionGateMiddleware wird im Wurzel-Router vor ChangeTrackingMiddleware
// eingehängt (main.go): alle Schreib-Routen aus gateRules brauchen ihr Recht –
// für einen Datensatz in seiner Abteilung (Rechte auf Abteilungsebene).
func (h *Handler) PermissionGateMiddleware(next http.Handler) http.Handler {
	return h.testViewExit(h.permissionGate(next))
}

func (h *Handler) permissionGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions || h.rbac == nil {
			next.ServeHTTP(w, r)
			return
		}
		g, perm, refType, id, hit := matchGate(r.Method, r.URL.Path)
		if !hit {
			if !apiV1WriteOpen(r.Method, r.URL.Path) { // Schnittstelle: ohne Regel nur die genannten offenen Wege
				uuidPathNotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		// Der Benutzer wird genau wie in der Anmeldung der Route bestimmt (requestCredentials).
		// Ohne Anmeldedaten lehnt die Route selbst ab. Mit Anmeldedaten, aus denen sich kein
		// aktiver Benutzer bestimmen lässt, wird nie durchgelassen – sonst ginge eine leicht
		// veränderte Anmeldung an dieser Prüfung vorbei, die die Route trotzdem annimmt.
		uid, present := h.requestCredentials(r)
		var u *users.User
		if uid != "" && h.users != nil {
			if got, err := h.loadPerson(r.Context(), uid); err == nil && got != nil {
				u = got
			}
		}
		if u == nil {
			if !present {
				next.ServeHTTP(w, r)
				return
			}
			componentLog("rechte").Info().Str("pfad", r.URL.Path).Msg("schreibzugriff ohne bestimmbaren benutzer abgelehnt")
			const msg = "Keine Berechtigung: Die Anmeldung ist nicht mehr gültig. Bitte neu anmelden."
			gateDeny(w, r, msg, msg)
			return
		}
		// Dokumente der Art Folie (Infobildschirm): Gestalten, Einreichen, Zurückgeben und Freigeben verlangen allein
		// forms.slides in allen Abteilungen (docCan prüft es im Handler noch einmal).
		// Ebenso der Firmenkopf: Gestalten und Einreichen verlangen forms.letterhead in allen Abteilungen.
		if refType == docRef && id != "" && (perm == permFormsCreate || perm == permFormsRelease || perm == permDesignEdit) && h.db != nil {
			var kind string
			if h.db.QueryRow(r.Context(), `SELECT kind FROM documents WHERE id = $1::uuid`, id).Scan(&kind) == nil {
				switch {
				case kind == "slide" && perm != permDesignEdit:
					perm, refType, id = permFormsSlides, gateEverywhere, ""
				case document.IsLetterhead(document.Kind(kind)) && perm != permFormsRelease:
					perm, refType, id = permFormsLetterhead, gateEverywhere, ""
				}
			}
		}
		ok := gatePermOK(perm, func(p string) bool { return h.rbac.HasPermissionForUser(u.ID, string(u.Role), p) })
		if ok && refType == gateEverywhere {
			ok = gateEverywhereOK(perm, u.Role == users.RoleAdmin,
				func(p string) bool { return h.rbac.HasPermissionForUser(u.ID, string(u.Role), p) },
				func(p string) bool { all, _ := h.rbac.Scope(u.ID, string(u.Role), p); return all })
		}
		actx := adminActorCtx(r, u) // handelnde Person: die Stammabteilung eines Administrators gilt schon hier
		if ok && id != "" {
			ok = h.recordPermFor(actx, u.ID, string(u.Role), perm, refType, id)
		}
		if !ok && g.involved && id != "" {
			ok = h.recordInvolved(r.Context(), u.ID, refType, id) // an einer Anlage im Bau nur Mitglieder
			// Beteiligt-Sein gilt erst innerhalb der Abteilungsgrenze eines Administrators mit Stammabteilung
			if ok && h.gateSubject(u.ID, string(u.Role)) && h.adminHomeRecordBlocked(actx, u.ID, string(u.Role), refType, id) {
				ok = false
			}
		}
		if !ok && id != "" && h.recordLocked(r.Context(), u.ID, string(u.Role), refType, id) {
			componentLog("rechte").Info().Str("user", u.ID).Str("typ", refType).Str("pfad", r.URL.Path).Msg("schreibzugriff an anlage im bau abgelehnt")
			gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
			return
		}
		// Bearbeiten wirkt nur an Vorgängen, die man sehen darf (Projekt, KVP: Ansichtsrecht
		// oder beteiligt, view_rights.go) – „bearbeiten“ schließt „ansehen“ nicht ein.
		if ok && id != "" {
			_, viewed := viewRights[refType]
			switch refAlias(refType) { // ebenso Störung, Ticket, Aufgabe, Wartung (view_scope.go)
			case "ticket", "fault", "task", "maintenance_task":
				viewed = true
			}
			if viewed && !h.canViewRec(r.WithContext(context.WithValue(actx, "user", u)), refType, id) {
				componentLog("rechte").Info().Str("user", u.ID).Str("typ", refType).Str("pfad", r.URL.Path).Msg("schreibzugriff ohne ansichtsrecht abgelehnt")
				const msg = "Keine Berechtigung: Diesen Vorgang darfst du nicht ansehen."
				gateDeny(w, r, msg, msg)
				return
			}
		}
		if !ok && id != "" && h.gateSubject(u.ID, string(u.Role)) && len(h.adminHomeDepts(actx, u.ID, string(u.Role))) > 0 {
			if missing, err := h.adminHomeRecordCheck(actx, u.ID, adminFPOf(r), refType, id); err == nil && missing != "" {
				msg := msgAdminHomeNeed
				if adminFPOf(r) == "" {
					msg = msgAdminHomeBearer
				}
				gateDeny(w, r, msg, msg)
				return
			}
		}
		if !ok {
			componentLog("rechte").Info().Str("user", u.ID).Str("recht", perm).Str("pfad", r.URL.Path).Msg("schreibzugriff ohne recht abgelehnt")
			gateDeny(w, r, "Keine Berechtigung: Recht "+perm+" fehlt", "Keine Berechtigung: dafür brauchst du das Recht „"+h.permLabel(r, perm)+"“")
			return
		}
		// Sitzung über den QR-Sprung: Fertigmelden und Statuswechsel einer Störung oder eines Tickets an der
		// Schnittstelle nur wie im Abschluss-Assistenten (scan_jump.go); andere Sitzungen laufen unverändert durch
		if kind, rid, fin := scanFinishAPIRoute(r.URL.Path); fin {
			sr := r.WithContext(context.WithValue(actx, "user", u))
			if h.scanStrict(sr) && !h.scanMayFinish(sr, completionKinds[kind], rid) {
				gateDeny(w, r, msgScanFinishDenied, msgScanFinishDenied)
				return
			}
		}
		// Leitung, Zuständige und Gruppe eines Projekts mit Anlagen im Bau: zusätzlich nur Projekt-
		// leitung und Sonderrecht (mayManageMembers) – Beteiligt-Sein allein genügt dort nicht
		// (Projektmodus B1, Aufgabe 9 N1), sonst verteilte jede beteiligte Person den Zugang zum Bau.
		// Prüfung und Schreiben laufen unter der Sperre der Anlagen im Bau (Schlusskorrektur C3):
		// schaltet jemand dazwischen den Projektmodus ein, sieht die Prüfung den Bau.
		if refType == "project" && id != "" && projectPeopleRoute(r.URL.Path) {
			release, err := h.holdConstruction(r.Context())
			if err != nil {
				componentLog("rechte").Error().Err(err).Msg("sperre der anlagen im bau nicht erhalten")
				http.Error(w, "Der Stand der Anlagen im Bau ist gerade nicht erreichbar – bitte gleich noch einmal versuchen.", http.StatusServiceUnavailable)
				return
			}
			defer release()
			if h.projectPeopleLocked(r.WithContext(context.WithValue(r.Context(), "user", u)), id) {
				componentLog("rechte").Info().Str("user", u.ID).Str("pfad", r.URL.Path).Msg("projektbeteiligte an projekt mit anlagen im bau abgelehnt")
				gateDeny(w, r, msgProjectPeopleLocked, msgProjectPeopleLocked)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// gateDeny: Ablehnung der Rechte-Sperre (403) – als JSON für Schnittstelle, htmx und fetch,
// sonst als Text.
func gateDeny(w http.ResponseWriter, r *http.Request, jsonMsg, textMsg string) {
	lang := gateLang(r)
	jsonMsg, textMsg = tr(lang, jsonMsg), tr(lang, textMsg) // bekannte Texte (z. B. die Bau-Sperre) in der Sprache der Person
	if strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("HX-Request") == "true" || strings.Contains(r.Header.Get("Accept"), "json") {
		b, _ := json.Marshal(struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}{false, jsonMsg})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(b)
		return
	}
	http.Error(w, textMsg, http.StatusForbidden)
}

// gateAltPerms: Rechte, die ein Gate-Recht ersetzen (eines von beiden genügt). Nur für
// Regeln ohne Datensatz-ID – die Abteilungsprüfung danach gilt dem Gate-Recht.
var gateAltPerms = map[string][]string{
	permCerts:          {permCertsAdmin},        // Bereichsadministrator der Zertifikate darf auch alles andere der Karte
	permSNMP:           {permSNMPAdmin},         // ebenso: Bereichsadministrator der SNMP-Zugangsprofile
	permCostCenters:    {"system.manage_roles"}, // wie canManageCostCenters
	permReadings:       {"infrastructure.edit"}, // Messwerte aus Datei: wie mayEnterReadings
	"inventory.audit":  {"inventory.book"},      // Protokoll einer alten Inventur erstellen
	"inventory.review": {"inventory.book"},      // Gesamtinventur: Zählende (inventory.book) starten und geben Teile ab
}

// gatePermOK: hat jemand das Gate-Recht oder eines seiner Ersatzrechte?
func gatePermOK(perm string, has func(string) bool) bool {
	if has(perm) {
		return true
	}
	for _, alt := range gateAltPerms[perm] {
		if has(alt) {
			return true
		}
	}
	return false
}

// gateEverywhereOK: Regeln mit gateEverywhere – das Gate-Recht oder eines seiner Ersatzrechte
// (gateAltPerms) muss für alle Abteilungen gelten. Vorher zählte nur das Gate-Recht selbst: wer
// Kostenstellen allein über „Rollen verwalten“ pflegt, sah die Vorschau und bekam dann 403.
func gateEverywhereOK(perm string, admin bool, has, everywhere func(string) bool) bool {
	if admin {
		return true
	}
	for _, p := range append([]string{perm}, gateAltPerms[perm]...) {
		if has(p) && everywhere(p) {
			return true
		}
	}
	return false
}

// matchGate: Regel, nötiges Recht, Datensatz-Typ und -ID für eine Schreib-Route.
func matchGate(method, path string) (gateRule, string, string, string, bool) {
	if isPrintConfirm(method, path) {
		return gateRule{}, "", "", "", false
	}
	for _, g := range gateRules {
		if !strings.Contains(" "+g.methods+" ", " "+method+" ") {
			continue
		}
		m := g.re.FindStringSubmatch(path)
		if m == nil {
			continue
		}
		perm, refType, id := g.perm, g.refType, ""
		if refType == "*" {
			refType, id = refAlias(m[1]), m[2]
			p, ok := recordPerms[refType]
			if !ok {
				return g, "", "", "", false // unbekannter Typ: die Route prüft selbst
			}
			perm = p[0]
			if g.perm == "done" {
				perm = p[1]
			}
		} else if refType != "" && len(m) > 1 {
			id = m[1]
		}
		return g, perm, refType, id, true
	}
	return gateRule{}, "", "", "", false
}

// recordInvolved: ist die Person am Datensatz beteiligt (zugewiesen,
// verantwortlich, angelegt oder über ihre Gruppe)?
func (h *Handler) recordInvolved(ctx context.Context, uid, refType, id string) bool {
	yes, _ := h.recordInvolvedErr(ctx, uid, refType, id)
	return yes
}

// recordInvolvedErr wie recordInvolved, aber mit Fehler. An einer Anlage im Bau ist niemand mehr
// beteiligt, der nicht Mitglied ist (auch bisher Zugewiesene) – Rolle aus der Datenbank.
func (h *Handler) recordInvolvedErr(ctx context.Context, uid, refType, id string) (yes bool, err error) {
	st, ok := scopeTables[refType]
	if !ok || h.db == nil {
		return false, nil
	}
	err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+st.table+` r WHERE r.id = $2::uuid AND (`+st.people+`))`, uid, id).Scan(&yes)
	if err != nil || !yes {
		return yes, err
	}
	// Ohne Rolle hat die Person höchstens weniger Rechte: ist dann nichts gesperrt, mit Rolle auch nicht.
	if !h.constructionSightFor(ctx, uid, "").Active() {
		return true, nil
	}
	role, err := h.roleOf(ctx, uid)
	if err != nil {
		role = "" // nicht lesbar: ohne Rolle (weniger Rechte, also eher gesperrt)
	}
	if h.recordLocked(ctx, uid, role, refType, id) {
		return false, nil
	}
	return true, nil
}

// permLabel: Bezeichnung eines Rechts (für Meldungen).
func (h *Handler) permLabel(r *http.Request, key string) string {
	if perms, err := h.rbac.ListPermissions(r.Context()); err == nil {
		for _, p := range perms {
			if p.Key == key {
				return p.Label
			}
		}
	}
	return key
}
