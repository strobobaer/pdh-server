package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"pdh/internal/modules/inventory"
)

// Bezug einer Lagerbewegung (0.82.104): Referenz und Notiz nennen oft einen Vorgang – mit Titel
// („Entnahme · Störung: Titel“) oder nur mit roher Kennung („Reservierung Störung <Kennung>“). Beides
// wird hier bei der Anzeige aufgelöst, die gespeicherten Daten bleiben, wie sie sind:
//
//   - Maßgeblich ist der verknüpfte Vorgang (fault_id, ticket_id, …, infrastructure_id), nicht der Text.
//   - Sieht die Person ihn (movesRefOKSQL), steht statt der Kennung Art und Titel, sonst nur die Art.
//   - Ist keiner mehr verknüpft (gelöscht), bleibt ein Titel im Text denen, die Vorgänge dieser Art
//     überall sehen dürfen; eine rohe Kennung erscheint nie.
//   - Eine Anlage als Bezug sieht, wer sie ansehen darf oder ein Lager-Recht in ihrer Abteilung hat. Dieselbe Regel
//     gilt für Spalte, Filter und Gruppen „Anlage“ der Lagerbewegungen.
//   - Eine Notiz folgt dem Text: ohne Sicht nur bei eigenen Buchungen.
//
// Eine Regel für Lagerbewegungen (samt Suche und Export), Teileseite, Kurzansicht, Lagerort und
// /api/v1/inventory/{id}/movements.

const (
	movesKindsRe = `(Störung|Ticket|Aufgabe|Wartung|Wartungsauftrag|Anlage)`
	movesUUIDRe  = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`
	// Texte, die das Programm schreibt (Go und Postgres lesen dieselben Ausdrücke; Gruppe 1 = Art)
	movesRawRe   = `^(?:Reservierung )?` + movesKindsRe + ` ` + movesUUIDRe + `$`
	movesNamedRe = `^(?:Entnahme|Ausbuchung|Rückgabe) · ` + movesKindsRe + `: `

	movesReturnText = "Rückbuchung Reservierung" // Auslöser pdh_reservation_return
	movesFromRes    = "aus Reservierung"         // Notiz beim Verbrauch einer Reservierung
	movesNoAccess   = "kein Zugriff"

	movesForeignInfra = "Anlage einer anderen Abteilung" // Spalte und Gruppe der Lagerbewegungen
)

var (
	movesRawRx   = regexp.MustCompile(movesRawRe)
	movesNamedRx = regexp.MustCompile(movesNamedRe)
	movesHeadRx  = regexp.MustCompile(`^(` + movesReturnText + `|Entnahme|Ausbuchung|Rückgabe|Reservierung)(?: |$)`)
)

// movementRefText: so steht die Referenz einer Bewegung da. kindLabel und title = verknüpfter Vorgang
// (oder Anlage), leer = keiner; visible = die Person darf ihn sehen (movementRef.visible).
func movementRefText(reference, kindLabel, title string, visible bool) string {
	raw, linked := movesRawRx.FindStringSubmatch(reference), kindLabel != ""
	if !linked {
		m := raw
		if m == nil && !visible {
			m = movesNamedRx.FindStringSubmatch(reference)
		}
		if m == nil {
			return reference // ohne Vorgangsbezug, oder der Titel darf stehen bleiben
		}
		kindLabel, visible = movesKindLabel(m[1]), false
	}
	switch {
	case reference == "", visible && raw == nil && reference != movesReturnText:
		return reference
	case visible && title != "":
		kindLabel += ": " + title
	}
	if m := movesHeadRx.FindStringSubmatch(reference); m != nil {
		return m[1] + " · " + kindLabel
	}
	return kindLabel
}

// movementNotes: die Notiz einer Bewegung. Ohne Sicht auf den Vorgang kann sie seinen Inhalt
// beschreiben – dann steht sie nur bei der eigenen Buchung; der Vermerk des Programms bleibt.
func movementNotes(notes string, visible, own bool) string {
	switch {
	case visible || own:
		return notes
	case strings.HasSuffix(notes, movesFromRes):
		return movesFromRes
	}
	return ""
}

// movesKindLabel: die Art, wie sie PDH überall nennt.
func movesKindLabel(s string) string {
	if s == "Wartungsauftrag" {
		return "Wartung"
	}
	return s
}

// movesRefSight: welche Vorgänge und Anlagen die Person als Bezug einer Bewegung sehen darf.
// Der Nullwert sieht keine.
type movesRefSight struct {
	uid         string
	refDeps     []string    // Abteilungssicht auf Vorgänge (nil = keine Einschränkung)
	refKinds    []string    // Vorgangsarten, die die Person ansehen darf
	refPermDeps [4][]string // je Art (fault, ticket, maintenance, task): Abteilungen des Rechts, nil = überall
	infra       bool        // Anlagen: „Anlagen ansehen“ oder ein Lager-Recht
	infraDeps   []string    // Abteilungen dafür zusammen, nil = überall
}

// movesRefArgs: Zahl der Platzhalter, die movesRefColsSQL ab p belegt.
const movesRefArgs = 9

// args: Werte für movesRefColsSQL(p) – p Person, p+1 Abteilungssicht, p+2 Arten, p+3 bis p+6 Abteilungen
// je Art, p+7 Abteilungen für Anlagen, p+8 Arten, die die Person überall sieht.
func (s movesRefSight) args() []any {
	kinds, everywhere := slices.Clone(s.refKinds), []string{}
	for i, k := range movesRefKinds {
		if slices.Contains(s.refKinds, k.Key) && s.refDeps == nil && s.refPermDeps[i] == nil {
			everywhere = append(everywhere, k.Label)
		}
	}
	if slices.Contains(everywhere, "Wartung") {
		everywhere = append(everywhere, "Wartungsauftrag")
	}
	if s.infra {
		kinds = append(kinds, "infrastructure")
		if s.infraDeps == nil {
			everywhere = append(everywhere, "Anlage")
		}
	}
	if kinds == nil {
		kinds = []string{}
	}
	return []any{nullID(s.uid), s.refDeps, kinds, s.refPermDeps[0], s.refPermDeps[1], s.refPermDeps[2], s.refPermDeps[3],
		s.infraDeps, everywhere}
}

// recArgs: Werte für movesRefVisibleSQL(p) allein (ohne die letzte Angabe für den Text).
func (s movesRefSight) recArgs() []any { return s.args()[:movesRefArgs-1] }

// movesRefSightFor: Sicht der angemeldeten Person. Ein Ladefehler ist ein Fehler, nie „alles“.
func (h *Handler) movesRefSightFor(r *http.Request) (movesRefSight, error) {
	u := getUser(r)
	s := movesRefSight{uid: u.ID}
	for i, k := range movesRefKinds {
		all, deps, ok, err := h.refPermScope(r, appViewPerm[k.Key], movesRefEditPerm[k.Key])
		if err != nil {
			return movesRefSight{}, err
		}
		if !ok {
			continue
		}
		s.refKinds = append(s.refKinds, k.Key)
		if !all {
			s.refPermDeps[i] = deps
		}
	}
	all, deps, ok, err := h.refPermScope(r, append([]string{"infrastructure.view", "infrastructure.edit"}, inventoryPagePerms...)...)
	if err != nil {
		return movesRefSight{}, err
	}
	if s.infra = ok; ok && !all {
		s.infraDeps = deps
	}
	scope, err := h.deptScopeForErr(r.Context(), u.ID, string(u.Role))
	if err != nil {
		return movesRefSight{}, err
	}
	if scope != nil {
		s.refDeps = scope.Departments
		if s.refDeps == nil {
			s.refDeps = []string{}
		}
	}
	return s, nil
}

// movesRefSightOrNone: wie movesRefSightFor; bei einem Fehler nur die Art (fail-closed, mit Protokoll).
func (h *Handler) movesRefSightOrNone(r *http.Request) movesRefSight {
	s, err := h.movesRefSightFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("sicht auf vorgänge an lagerbewegungen")
	}
	return s
}

// movesRefTables: Vorgangsarten an einer Bewegung (Spalte, Alias in movesRefJoins, Art, Stelle der Abteilungen in args).
var movesRefTables = []struct {
	kind, col, alias, scope string
	arg                     int
}{
	{"fault", "fault_id", "f", "fault", 3},
	{"ticket", "ticket_id", "t", "ticket", 4},
	{"maintenance", "maintenance_task_id", "mt", "maintenance_task", 5},
	{"task", "task_id", "tk", "task", 6},
}

// movesDeptCTE: Abteilung je Anlage für movesRefVisibleSQL – steht einmal am Anfang jeder Abfrage, damit die
// rekursive Sicht einmal gerechnet wird, nicht je Zeile.
const movesDeptCTE = `mdept AS MATERIALIZED (SELECT infrastructure_id, department_id::text AS department_id FROM infrastructure_department)`

// movesDeptSQL: Anlage in col gehört zu den Abteilungen $p (text[]); ohne Anlage oder Abteilung: ja.
func movesDeptSQL(col string, p int) string {
	return fmt.Sprintf(`%[1]s IS NULL OR %[1]s NOT IN (SELECT infrastructure_id FROM mdept)
			OR %[1]s IN (SELECT infrastructure_id FROM mdept WHERE department_id = ANY($%[2]d::text[]))`, col, p)
}

// movesRefVisibleSQL: darf die Person den Vorgang dieser Art (Alias aus movesRefJoins) sehen? Das Recht für
// die Art gilt in der Abteilung des Vorgangs (über seine Anlage; ohne Abteilung für alle mit dem Recht, wie
// HasPermissionInDepartment), dazu dieselbe Sicht wie in den Vorgangslisten (Abteilung oder beteiligt,
// scopeCond). Für „infrastructure“ movesInfraVisibleSQL. Braucht movesDeptCTE in derselben Abfrage.
func movesRefVisibleSQL(kind string, p int) string {
	if kind == "infrastructure" {
		return movesInfraVisibleSQL("ri.id", p)
	}
	for _, d := range movesRefTables {
		if d.kind != kind {
			continue
		}
		infra := d.alias + ".infrastructure_id"
		cond := fmt.Sprintf(`'%s' = ANY($%d::text[]) AND ($%d::text[] IS NULL OR %s) AND ($%d::text[] IS NULL OR %s OR %s)`,
			kind, p+2, p+d.arg, movesDeptSQL(infra, p+d.arg), p+1, movesDeptSQL(infra, p+1), scopePeople(scopeTables[d.scope], d.alias, p))
		return "COALESCE(" + cond + ", false)" // „zuständig = Person“ ist ohne Zuständige NULL
	}
	return "false"
}

// movesInfraVisibleSQL: darf die Person die Anlage in col sehen – „Anlagen ansehen“ oder ein Lager-Recht in ihrer
// Abteilung (Anlage ohne Abteilung: eines davon irgendwo)? Ohne Anlage: ja, wenn sie Anlagen sieht.
func movesInfraVisibleSQL(col string, p int) string {
	return fmt.Sprintf(`COALESCE('infrastructure' = ANY($%d::text[]) AND ($%d::text[] IS NULL OR %s), false)`, p+2, p+7, movesDeptSQL(col, p+7))
}

// movesRefOKSQL: darf die Person den Vorgang der Bewegung sm sehen (Titel und Verweis)? Bewegungen ohne
// Vorgang: ja. Braucht movesRefJoins und movesDeptCTE; Platzhalter ab p: movesRefSight.args.
func movesRefOKSQL(p int) string {
	var b strings.Builder
	b.WriteString("CASE")
	for _, d := range movesRefTables {
		fmt.Fprintf(&b, "\n\t            WHEN sm.%s IS NOT NULL THEN %s", d.col, movesRefVisibleSQL(d.kind, p))
	}
	return b.String() + "\n\t            ELSE true END"
}

// movesRefColsSQL: Spalten zum Bezug der Bewegung sm (gelesen mit movementRef.dest). ref_text_ok betrifft
// Bewegungen ohne Verknüpfung: Der Text nennt keinen Vorgang, oder die Person sieht Vorgänge dieser Art überall.
// Braucht movesRefJoins und movesDeptCTE; Platzhalter ab p: movesRefSight.args.
func movesRefColsSQL(p int) string {
	return `CASE WHEN sm.fault_id IS NOT NULL THEN 'fault' WHEN sm.ticket_id IS NOT NULL THEN 'ticket'
	            WHEN sm.maintenance_task_id IS NOT NULL THEN 'maintenance' WHEN sm.task_id IS NOT NULL THEN 'task' ELSE '' END AS ref_kind,
	       COALESCE(COALESCE(sm.fault_id, sm.ticket_id, sm.maintenance_task_id, sm.task_id)::text, '') AS ref_id,
	       COALESCE(f.title, t.title, mt.title, tk.title, '') AS ref_title,
	       ` + movesRefOKSQL(p) + ` AS ref_ok,
	       COALESCE(ri.id::text, '') AS infra_ref, COALESCE(ri.name, '') AS infra_ref_name,
	       (ri.id IS NULL OR ` + movesRefVisibleSQL("infrastructure", p) + `) AS infra_ref_ok,
	       (COALESCE(sm.fault_id, sm.ticket_id, sm.maintenance_task_id, sm.task_id, sm.infrastructure_id) IS NOT NULL
	        OR COALESCE(substring(sm.reference from '` + movesRawRe + `'), substring(sm.reference from '` + movesNamedRe + `'), '') = ANY(array_append($` +
		fmt.Sprint(p+8) + `::text[], ''))) AS ref_text_ok,
	       COALESCE(sm.created_by = $` + fmt.Sprint(p) + `::uuid, false) AS ref_own`
}

// movesRefCols: die Spaltennamen aus movesRefColsSQL, wenn sie über eine Unterabfrage m kommen.
const movesRefCols = `m.ref_kind, m.ref_id, m.ref_title, m.ref_ok, m.infra_ref, m.infra_ref_name, m.infra_ref_ok, m.ref_text_ok, m.ref_own`

// movesSearchSQL: Suche ($?) über m in dem, was die Person am Bezug sieht: Referenz und Notiz (movementRef.visible)
// ohne die rohe Kennung am Ende, Titel des Vorgangs, Name der Anlage, eigene Notiz.
const movesSearchSQL = `(m.ref_ok AND m.infra_ref_ok AND m.ref_text_ok AND (m.notes ILIKE $?
			OR CASE WHEN m.reference ~ '` + movesRawRe + `' THEN left(m.reference, -37) ELSE m.reference END ILIKE $?))
		OR (m.ref_own AND m.notes ILIKE $?) OR (m.ref_ok AND m.ref_title ILIKE $?) OR (m.infra_ref_ok AND m.infra_ref_name ILIKE $?)`

// movementRef: Bezug einer Bewegung und was die Person davon sehen darf.
type movementRef struct {
	Kind, ID, Title    string // Vorgang (movesRefKinds), leer = keiner
	InfraID, InfraName string // direkt auf eine Anlage gebucht
	ok, infraOK        bool
	textOK, own        bool
}

func (m *movementRef) dest() []any {
	return []any{&m.Kind, &m.ID, &m.Title, &m.ok, &m.InfraID, &m.InfraName, &m.infraOK, &m.textOK, &m.own}
}

// visible: Referenz und Notiz dürfen stehen, wie sie sind.
func (m movementRef) visible() bool { return m.ok && m.infraOK && m.textOK }

// target: Art, Titel und Verweis des Bezugs (Vorgang, sonst Anlage); ohne Sicht nur die Art.
func (m movementRef) target() (label, title, href string) {
	ok := m.ok
	if l, base, found := movesRefKind(m.Kind); found {
		label, title, href = l, m.Title, base+m.ID
	} else if m.InfraID != "" {
		label, title, href, ok = "Anlage", m.InfraName, "/infrastructure/"+m.InfraID, m.infraOK
	}
	if !ok {
		title, href = "", ""
	}
	return label, title, href
}

// link: Verweis und Beschriftung wie auf der Teileseite („Störung: Titel“); ohne Sicht kein Verweis.
func (m movementRef) link() (href, label string) {
	kind, title, href := m.target()
	return movesLink(kind, title, href)
}

func movesLink(kind, title, href string) (string, string) {
	switch {
	case kind == "":
		return "", ""
	case href == "":
		return "", kind + " (" + movesNoAccess + ")"
	}
	return href, kind + ": " + title
}

// texts: Referenz und Notiz, wie die Person sie sehen darf.
func (m movementRef) texts(reference, notes string) (string, string) {
	label, title, _ := m.target()
	return movementRefText(reference, label, title, m.visible()), movementNotes(notes, m.visible(), m.own)
}

// InventoryMovementTexts: Referenz und Notiz der Bewegungen an der Schnittstelle (main.go,
// inventory.Handler.MovementTexts) – dieselbe Regel wie auf den Seiten.
func (h *Handler) InventoryMovementTexts(r *http.Request, moves []*inventory.StockMovement) error {
	req, code, msg := h.stockAPIReq(r)
	if code != 0 {
		return errors.New(msg)
	}
	sight, err := h.movesRefSightFor(req)
	if err != nil {
		return err
	}
	ids := make([]string, len(moves))
	for i, m := range moves {
		ids[i] = m.ID
	}
	refs, err := h.movementRefs(req.Context(), sight, ids)
	if err != nil {
		return err
	}
	for _, m := range moves {
		ref, ok := refs[m.ID]
		if !ok { // inzwischen gelöscht
			m.Reference, m.Notes = "", ""
			continue
		}
		m.Reference, m.Notes = ref.texts(m.Reference, m.Notes)
	}
	return nil
}

func (h *Handler) movementRefs(ctx context.Context, sight movesRefSight, ids []string) (map[string]movementRef, error) {
	rows, err := h.db.Query(ctx, `WITH `+movesDeptCTE+` SELECT sm.id::text, `+movesRefColsSQL(2)+`
		FROM stock_movements sm`+movesRefJoins+` WHERE sm.id = ANY($1::uuid[])`, append([]any{ids}, sight.args()...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]movementRef, len(ids))
	for rows.Next() {
		var id string
		var m movementRef
		if err := rows.Scan(append([]any{&id}, m.dest()...)...); err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, rows.Err()
}
