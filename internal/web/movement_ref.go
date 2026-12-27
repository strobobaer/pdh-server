package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// Bezug einer Lagerbewegung (0.82.106): Referenz und Notiz nennen oft einen Vorgang – mit Titel
// („Entnahme · Störung: Titel“) oder nur mit roher Kennung („Reservierung Störung <Kennung>“). Beides
// wird hier bei der Anzeige aufgelöst, die gespeicherten Daten bleiben, wie sie sind:
//
//   - Maßgeblich ist der verknüpfte Vorgang (fault_id, ticket_id, …, infrastructure_id), nicht der Text.
//   - Sieht die Person ihn (okSQL), steht statt der Kennung Art und Titel, sonst nur die Art.
//   - Ist keiner mehr verknüpft (gelöscht), bleiben ein Titel im Text und die Notiz denen, die Vorgänge
//     dieser Art überall sehen dürfen; eine rohe Kennung erscheint nie. Die Rückbuchung einer Reservierung
//     nennt die Art nicht – ohne Vorgang steht ihre Notiz nur bei der eigenen Buchung.
//   - Eine Anlage als Bezug sieht, wer sie ansehen darf oder ein Lager-Recht in ihrer Abteilung hat. Dieselbe Regel
//     gilt für Spalte, Filter und Gruppen „Anlage“ der Lagerbewegungen.
//   - Eine Notiz folgt dem Text: ohne Sicht nur bei eigenen Buchungen.
//   - Anlagen im Bau (Projektmodus B2): Wer sie nicht sehen darf, sieht weder die Anlage noch Vorgänge
//     an ihr – unabhängig von Abteilung und Beteiligung; statt des Namens steht „Anlage im Bau“.
//
// Eine Regel für Lagerbewegungen (samt Suche und Export), Teileseite, Kurzansicht, Lagerort und
// /api/v1/inventory/{id}/movements. Die Anzeige rechnet movementRefText, die Suche denselben Text in
// Postgres (movesShownSQL); TestMovementRefSearchMatchesDisplay hält beide zusammen.

// movesRefDef: eine Art von Bezug – die einzige Zuordnung von Art, Tabelle und Spalte der Bewegung.
type movesRefDef struct {
	Key, Label, URL string
	edit            string // wer bearbeiten darf, darf auch ansehen (Ansichtsrecht: appViewPerm)
	ref             string // Art in scopeTables und an Reservierungen
	table, title    string
	col, alias      string // Spalte in stock_movements, Alias in movesRefJoins
}

// movesRefKinds: Vorgangsarten an einer Bewegung, zugleich der Filter „Vorgang“.
var movesRefKinds = []movesRefDef{
	{"fault", "Störung", "/faults/", "faults.edit", "fault", "faults", "title", "fault_id", "f"},
	{"ticket", "Ticket", "/tickets/", "tickets.edit", "ticket", "tickets", "title", "ticket_id", "t"},
	{"maintenance", "Wartung", "/maintenance/tasks/", "maintenance.edit", "maintenance_task", "maintenance_tasks", "title", "maintenance_task_id", "mt"},
	{"task", "Aufgabe", "/tasks/", "tasks.edit", "task", "tasks", "title", "task_id", "tk"},
}

// movesInfraRef: direkt auf eine Anlage gebucht.
var movesInfraRef = movesRefDef{"infrastructure", "Anlage", "/infrastructure/", "infrastructure.edit", "infrastructure", "infrastructure", "name", "infrastructure_id", "ri"}

// movesAllRefs: die Vorgangsarten und die Anlage.
func movesAllRefs() []movesRefDef { return append(slices.Clone(movesRefKinds), movesInfraRef) }

func movesRefKind(k string) (d movesRefDef, ok bool) {
	for _, d := range movesRefKinds {
		if d.Key == k {
			return d, true
		}
	}
	return movesRefDef{}, false
}

// movesEach: eine Angabe je Art, verbunden.
func movesEach(defs []movesRefDef, sep string, f func(movesRefDef) string) string {
	out := make([]string, len(defs))
	for i, d := range defs {
		out[i] = f(d)
	}
	return strings.Join(out, sep)
}

// ── Texte ────────────────────────────────────────────────────

const (
	movesUUIDRe     = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`
	movesReturnText = "Rückbuchung Reservierung"       // Auslöser pdh_reservation_return
	movesMaintText  = "Wartungsauftrag"                // so heißt die Wartung beim Abschluss
	movesFromRes    = "aus Reservierung"               // Notiz beim Verbrauch einer Reservierung
	movesGoneText   = "Vorgang gelöscht"               // Notiz des Auslösers, wenn es den Vorgang nicht mehr gibt
	movesNoAccess   = "kein Zugriff"                   // „Störung (kein Zugriff)“
	movesForeign    = "Anlage einer anderen Abteilung" // überall, wo sonst ihr Name steht
)

// Texte, die das Programm schreibt; Go und Postgres lesen dieselben Ausdrücke.
var (
	movesKindsRe = `(` + movesEach(movesAllRefs(), "|", func(d movesRefDef) string { return d.Label }) + `|` + movesMaintText + `)`
	movesRawRe   = `^(?:Reservierung )?` + movesKindsRe + ` ` + movesUUIDRe + `$` // Gruppe 1 = Art
	movesNamedRe = `^(?:Entnahme|Ausbuchung|Rückgabe) · ` + movesKindsRe + `: `   // Gruppe 1 = Art

	movesRawRx   = regexp.MustCompile(movesRawRe)
	movesNamedRx = regexp.MustCompile(movesNamedRe)
)

// movesHeads: Vorgang der Buchung, mit dem ein Text des Programms beginnt.
var movesHeads = []string{movesReturnText, "Entnahme", "Ausbuchung", "Rückgabe", "Reservierung"}

// movementRefText: so steht die Referenz einer Bewegung da. kindLabel und title = verknüpfter Vorgang
// (oder Anlage), leer = keiner; visible = die Person darf ihn sehen (movementRef.visible).
// Dasselbe in Postgres: movesShownRefSQL.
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
		kindLabel, visible = strings.Replace(m[1], movesMaintText, "Wartung", 1), false
	}
	switch {
	case reference == "", visible && raw == nil && reference != movesReturnText:
		return reference
	case visible && title != "":
		kindLabel += ": " + title
	}
	for _, h := range movesHeads {
		if reference == h || strings.HasPrefix(reference, h+" ") {
			return h + " · " + kindLabel
		}
	}
	return kindLabel
}

// movementNotes: die Notiz einer Bewegung. Ohne Sicht auf den Vorgang kann sie seinen Inhalt
// beschreiben – dann steht sie nur bei der eigenen Buchung; die Vermerke des Programms bleiben.
// Dasselbe in Postgres: movesShownNotesSQL.
func movementNotes(notes string, visible, own bool) string {
	switch {
	case visible || own || notes == movesGoneText:
		return notes
	case strings.HasSuffix(notes, movesFromRes):
		return movesFromRes
	}
	return ""
}

// movesLink: Verweis und Beschriftung eines Bezugs („Störung: Titel“). Ohne Verweis darf die Person ihn nicht
// sehen: „Störung (kein Zugriff)“, „Anlage einer anderen Abteilung“.
func movesLink(lang, kind, title, href string) (string, string) {
	switch {
	case kind == "":
		return "", ""
	case href != "":
		return href, tr(lang, kind) + ": " + title
	case kind == movesInfraRef.Label:
		return "", tr(lang, movesForeign)
	}
	return "", tr(lang, kind) + " (" + tr(lang, movesNoAccess) + ")"
}

// ── Was die Person sieht ─────────────────────────────────────

// movesRefSight: welche Vorgänge und Anlagen die Person als Bezug einer Bewegung sehen darf.
// Der Nullwert sieht keine.
type movesRefSight struct {
	uid, lang string
	// conds: je Vorgangsart (movesRefDef.Key) die Sicht der Vorgangslisten unter dem Alias aus
	// movesRefJoins, die Kennungen als Literale; refKinds nennt die Arten mit Bedingung
	conds     map[string]string
	refKinds  []string
	allKinds  []string // Arten, die die Person überall sieht (für Texte ohne verknüpften Vorgang)
	infra     bool     // Anlagen: „Anlagen ansehen“ oder ein Lager-Recht
	infraDeps []string // Abteilungen dafür zusammen, nil = überall
	cs        constructionSight // Anlagen im Bau (Sperre gilt vor Abteilung und Beteiligung)
}

// Platzhalter ab p in visibleSQL und colsSQL. args legt die Werte an genau diesen Stellen ab:
// p Person, p+1 Arten, p+2 die Abteilungen für Anlagen, p+3 gesperrte Anlagen und zuletzt die Arten,
// die die Person überall sieht.
func movesInfraArg(p int) int { return p + 2 }
func movesLockArg(p int) int  { return p + 3 } // gesperrte Anlagen, NULL = alle
func movesTextArg(p int) int  { return p + 4 }

// movesRefArgs: Zahl der Platzhalter von colsSQL.
var movesRefArgs = movesTextArg(0) + 1

func (s movesRefSight) args() []any {
	a := make([]any, movesRefArgs)
	kinds, everywhere := append([]string{}, s.refKinds...), []string{}
	for _, d := range movesRefKinds {
		if slices.Contains(s.allKinds, d.Key) && !s.cs.Active() {
			everywhere = append(everywhere, d.Label)
			if d.Key == "maintenance" {
				everywhere = append(everywhere, movesMaintText)
			}
		}
	}
	if s.infra {
		kinds = append(kinds, movesInfraRef.Key)
		if s.infraDeps == nil && !s.cs.Active() {
			everywhere = append(everywhere, movesInfraRef.Label)
		}
	}
	var locked []string // nil (NULL) = Stand nicht ladbar: jede Anlage gesperrt
	if !s.cs.Broken {
		locked = s.cs.blockedIDs()
	}
	a[0], a[1], a[movesInfraArg(0)], a[movesLockArg(0)], a[movesTextArg(0)] = nullID(s.uid), kinds, s.infraDeps, locked, everywhere
	return a
}

// recArgs: Werte für visibleSQL(p) allein (ohne die letzte Angabe für den Text).
func (s movesRefSight) recArgs() []any { return s.args()[:movesTextArg(0)] }

var movesParamRe = regexp.MustCompile(`\$(\d+)`)

// movesInline setzt die Werte einer sightCond-Bedingung (ab $1) als Literale ein, damit je Art eine
// eigene Bedingung ohne weitere Platzhalter entsteht. Nur geprüfte Kennungen; sonst ok = false.
func movesInline(cond string, args []any) (string, bool) {
	lits := make([]string, len(args))
	for i, v := range args {
		var ids []string
		var list bool
		switch x := v.(type) {
		case string:
			ids = []string{x}
		case []string:
			ids, list = x, true
		default:
			return "", false
		}
		for _, id := range ids {
			if !bareUUIDRe.MatchString(id) {
				return "", false
			}
		}
		if list {
			lits[i] = "'{" + strings.Join(ids, ",") + "}'"
		} else {
			lits[i] = "'" + ids[0] + "'"
		}
	}
	ok := true
	out := movesParamRe.ReplaceAllStringFunc(cond, func(m string) string {
		n, err := strconv.Atoi(m[1:])
		if err != nil || n < 1 || n > len(lits) {
			ok = false
			return m
		}
		return lits[n-1]
	})
	return out, ok
}

// movesRefSightFor: Sicht der angemeldeten Person – bei Vorgängen dieselbe wie in den Listen
// (view_scope.go). Ein Ladefehler ist ein Fehler, nie „alles“.
func (h *Handler) movesRefSightFor(r *http.Request) (movesRefSight, error) {
	u := getUser(r)
	s := movesRefSight{uid: u.ID, lang: h.requestLang(r), conds: map[string]string{}}
	all, deps, ok, err := h.refPermScope(r, append([]string{"infrastructure.view", movesInfraRef.edit}, inventoryPagePerms...)...)
	if err != nil {
		return movesRefSight{}, err
	}
	if s.infra = ok; ok && !all {
		s.infraDeps = deps
	}
	s.cs = h.constructionSight(r)
	if h.rbac == nil && u.Role != users.RoleAdmin {
		return s, nil // ohne Rechtedienst keine Vorgänge
	}
	scope, err := h.deptScopeForErr(r.Context(), u.ID, string(u.Role))
	if err != nil {
		return movesRefSight{}, err
	}
	for _, d := range movesRefKinds {
		cond, args := sightCond(scope, d.ref, d.alias, 0)
		if cond == "" {
			cond = "TRUE"
			s.allKinds = append(s.allKinds, d.Key)
		} else if cond, ok = movesInline(cond, args); !ok {
			return movesRefSight{}, errors.New("sicht auf vorgänge: ungültige kennung")
		}
		s.conds[d.Key] = cond
		s.refKinds = append(s.refKinds, d.Key)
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

// ── Abfragen ─────────────────────────────────────────────────

// movesRefJoins: Vorgänge einer Lagerbewegung sm und die Anlage, auf die sie direkt gebucht ist (ri), für
// movesEffSQL und colsSQL.
var movesRefJoins = movesEach(movesAllRefs(), "", func(d movesRefDef) string {
	return "\n\t  LEFT JOIN " + d.table + " " + d.alias + " ON " + d.alias + ".id = sm." + d.col
})

// movesEffSQL: wirksame Anlage einer Lagerbewegung (Alias sm) – ihre eigene, sonst die des
// Vorgangs (braucht movesRefJoins).
var movesEffSQL = `COALESCE(sm.infrastructure_id, ` + movesEach(movesRefKinds, ", ", func(d movesRefDef) string { return d.alias + ".infrastructure_id" }) + `)`

// movesDeptCTE: Abteilung je Anlage für movesRefVisibleSQL – steht einmal am Anfang jeder Abfrage, damit die
// rekursive Sicht einmal gerechnet wird, nicht je Zeile.
const movesDeptCTE = `mdept AS MATERIALIZED (SELECT infrastructure_id, department_id::text AS department_id FROM infrastructure_department)`

// movesDeptSQL: Anlage in col gehört zu den Abteilungen $p (text[]); ohne Anlage oder Abteilung: ja.
func movesDeptSQL(col string, p int) string {
	return fmt.Sprintf(`%[1]s IS NULL OR %[1]s NOT IN (SELECT infrastructure_id FROM mdept)
			OR %[1]s IN (SELECT infrastructure_id FROM mdept WHERE department_id = ANY($%[2]d::text[]))`, col, p)
}

// movesUnlockedSQL: die Anlage in col ist nicht wegen „im Bau“ gesperrt (ohne Anlage: ja).
func movesUnlockedSQL(col string, p int) string {
	return fmt.Sprintf(`(%[1]s IS NULL OR COALESCE(%[1]s::text <> ALL($%[2]d::text[]), false))`, col, movesLockArg(p))
}

// visibleSQL: darf die Person den Vorgang dieser Art (Alias aus movesRefJoins) sehen? Dieselbe Sicht wie in
// den Vorgangslisten (conds). Für die Anlage movesInfraVisibleSQL. Braucht movesDeptCTE in derselben Abfrage.
func (s movesRefSight) visibleSQL(d movesRefDef, p int) string {
	if d.Key == movesInfraRef.Key {
		return movesInfraVisibleSQL(d.alias+".id", p)
	}
	cond := s.conds[d.Key]
	if cond == "" {
		cond = "FALSE"
	}
	return fmt.Sprintf(`COALESCE($%d::uuid IS NOT NULL AND '%s' = ANY($%d::text[]) AND (%s) AND %s, false)`,
		p, d.Key, p+1, cond, movesUnlockedSQL(d.alias+".infrastructure_id", p))
}

// movesInfraVisibleSQL: darf die Person die Anlage in col sehen – „Anlagen ansehen“ oder ein Lager-Recht in ihrer
// Abteilung (Anlage ohne Abteilung: eines davon irgendwo)? Ohne Anlage: ja, wenn sie Anlagen sieht.
func movesInfraVisibleSQL(col string, p int) string {
	return fmt.Sprintf(`COALESCE('%s' = ANY($%d::text[]) AND ($%d::text[] IS NULL OR %s) AND %s, false)`,
		movesInfraRef.Key, p+1, movesInfraArg(p), movesDeptSQL(col, movesInfraArg(p)), movesUnlockedSQL(col, p))
}

// okSQL: darf die Person den Vorgang der Bewegung sm sehen (Titel und Verweis)? Bewegungen ohne
// Vorgang: ja. Braucht movesRefJoins und movesDeptCTE; Platzhalter ab p: movesRefSight.args.
func (s movesRefSight) okSQL(p int) string {
	return "CASE" + movesEach(movesRefKinds, "", func(d movesRefDef) string {
		return "\n\t            WHEN sm." + d.col + " IS NOT NULL THEN " + s.visibleSQL(d, p)
	}) + "\n\t            ELSE true END"
}

// colsSQL: Spalten zum Bezug der Bewegung sm (gelesen mit movementRef.dest). ref_text_ok betrifft
// Bewegungen ohne Verknüpfung: Der Text nennt keinen Vorgang, oder die Person sieht Vorgänge dieser Art überall;
// nie bei der Rückbuchung einer Reservierung (welche Art es war, ist nicht mehr bekannt).
// Braucht movesRefJoins und movesDeptCTE; Platzhalter ab p: movesRefSight.args.
func (s movesRefSight) colsSQL(p int) string {
	cols := movesEach(movesRefKinds, ", ", func(d movesRefDef) string { return "sm." + d.col })
	return `CASE` + movesEach(movesRefKinds, "", func(d movesRefDef) string { return " WHEN sm." + d.col + " IS NOT NULL THEN '" + d.Key + "'" }) + ` ELSE '' END AS ref_kind,
	       COALESCE(COALESCE(` + cols + `)::text, '') AS ref_id,
	       COALESCE(` + movesEach(movesRefKinds, ", ", func(d movesRefDef) string { return d.alias + "." + d.title }) + `, '') AS ref_title,
	       ` + s.okSQL(p) + ` AS ref_ok,
	       COALESCE(ri.id::text, '') AS infra_ref, COALESCE(ri.name, '') AS infra_ref_name,
	       (ri.id IS NULL OR ` + s.visibleSQL(movesInfraRef, p) + `) AS infra_ref_ok,
	       (COALESCE(` + cols + `, sm.` + movesInfraRef.col + `) IS NOT NULL
	        OR COALESCE(sm.reference, '') <> '` + movesReturnText + `' AND COALESCE(substring(sm.reference from '` + movesRawRe + `'), substring(sm.reference from '` + movesNamedRe + `'), '') = ANY(array_append($` +
		fmt.Sprint(movesTextArg(p)) + `::text[], ''))) AS ref_text_ok,
	       COALESCE(sm.created_by = $` + fmt.Sprint(p) + `::uuid, false) AS ref_own`
}

// movesRefCols: die Spaltennamen aus movesRefColsSQL, wenn sie über eine Unterabfrage m kommen.
const movesRefCols = `m.ref_kind, m.ref_id, m.ref_title, m.ref_ok, m.infra_ref, m.infra_ref_name, m.infra_ref_ok, m.ref_text_ok, m.ref_own`

// ── Angezeigter Text in Postgres (Suche der Lagerbewegungen über movesBaseSQL, Alias m) ──

// movesVisibleSQL: wie movementRef.visible.
const movesVisibleSQL = `(m.ref_ok AND m.infra_ref_ok AND m.ref_text_ok)`

// movesLabelSQL: Art des Vorgangs an m.
var movesLabelSQL = `CASE m.ref_kind` + movesEach(movesRefKinds, "", func(d movesRefDef) string { return " WHEN '" + d.Key + "' THEN '" + d.Label + "'" }) + ` ELSE '' END`

// movesShownRefSQL: wie movementRefText.
var movesShownRefSQL = func() string {
	// Reihenfolge nach Aufwand: Ausdrücke nur, wo der Text so enden kann; die Sicht je Zweig einmal
	raw := `(m.reference LIKE '%-____________' AND m.reference ~ '` + movesRawRe + `')`
	head := `CASE`
	for _, h := range movesHeads {
		head += ` WHEN m.reference = '` + h + `' OR m.reference LIKE '` + h + ` %' THEN '` + h + ` · '`
	}
	head = `(` + head + ` ELSE '' END)`
	label := `CASE m.ref_kind WHEN '' THEN '` + movesInfraRef.Label + `'` + movesEach(movesRefKinds, "", func(d movesRefDef) string { return " WHEN '" + d.Key + "' THEN '" + d.Label + "'" }) + ` END`
	title := `COALESCE(': ' || NULLIF(CASE m.ref_kind WHEN '' THEN m.infra_ref_name ELSE m.ref_title END, ''), '')`
	kind := func(re string) string {
		return head + ` || replace(substring(m.reference from '` + re + `'), '` + movesMaintText + `', 'Wartung')`
	}
	return `CASE WHEN m.reference = '' THEN ''
		WHEN m.ref_kind <> '' OR m.infra_ref <> '' THEN
			CASE WHEN NOT ` + movesVisibleSQL + ` THEN ` + head + ` || ` + label + `
			     WHEN m.reference = '` + movesReturnText + `' OR ` + raw + ` THEN ` + head + ` || ` + label + ` || ` + title + `
			     ELSE m.reference END
		WHEN ` + raw + ` THEN ` + kind(movesRawRe) + `
		WHEN NOT ` + movesVisibleSQL + ` THEN COALESCE(` + kind(movesNamedRe) + `, m.reference)
		ELSE m.reference END`
}()

// movesShownNotesSQL: wie movementNotes.
const movesShownNotesSQL = `CASE WHEN ` + movesVisibleSQL + ` OR m.ref_own OR m.notes = '` + movesGoneText + `' THEN m.notes WHEN m.notes LIKE '%` + movesFromRes + `' THEN '` + movesFromRes + `' ELSE '' END`

// movesShownSQL: alles, worin die Suche der Lagerbewegungen sucht – Teil, Anlage, Vorgang, Referenz und Notiz, so wie
// sie die Person sieht. Der Pfad einer sichtbaren Anlage kommt über movesFilter.searchInfra dazu.
var movesShownSQL = `concat_ws(chr(10), m.part_label,
		CASE WHEN m.eff IS NULL THEN '' WHEN m.eff_ok THEN m.eff_name ELSE '` + movesForeign + `' END,
		CASE WHEN m.ref_kind = '' THEN '' WHEN m.ref_ok THEN ` + movesLabelSQL + ` || ': ' || m.ref_title ELSE ` + movesLabelSQL + ` || ' (` + movesNoAccess + `)' END,
		` + movesShownRefSQL + `, ` + movesShownNotesSQL + `)`

// ── Bezug einer Bewegung ─────────────────────────────────────

// movementRef: Bezug einer Bewegung und was die Person davon sehen darf.
type movementRef struct {
	Kind, ID, Title    string // Vorgang (movesRefKinds), leer = keiner
	InfraID, InfraName string // direkt auf eine Anlage gebucht
	ok, infraOK        bool
	textOK, own        bool
	infraLocked        bool // direkt gebuchte Anlage ist im Bau und für die Person gesperrt (movesRefSight.mark)
}

// mark merkt an einem Bezug, dass seine Anlage wegen „im Bau“ gesperrt ist (für die Beschriftung).
func (s movesRefSight) mark(m *movementRef) {
	m.infraLocked = m.InfraID != "" && s.cs.Locked(m.InfraID)
}

func (m *movementRef) dest() []any {
	return []any{&m.Kind, &m.ID, &m.Title, &m.ok, &m.InfraID, &m.InfraName, &m.infraOK, &m.textOK, &m.own}
}

// visible: Referenz und Notiz dürfen stehen, wie sie sind.
func (m movementRef) visible() bool { return m.ok && m.infraOK && m.textOK }

// target: Art, Titel und Verweis des Bezugs (Vorgang, sonst Anlage); ohne Sicht nur die Art.
func (m movementRef) target() (label, title, href string) {
	ok := m.ok
	if d, found := movesRefKind(m.Kind); found {
		label, title, href = d.Label, m.Title, d.URL+m.ID
	} else if m.InfraID != "" {
		label, title, href, ok = movesInfraRef.Label, m.InfraName, movesInfraRef.URL+m.InfraID, m.infraOK
	}
	if !ok {
		title, href = "", ""
	}
	return label, title, href
}

// link: Verweis und Beschriftung (movesLink).
func (m movementRef) link(lang string) (href, label string) {
	if m.Kind == "" && m.infraLocked {
		return "", tr(lang, constructionNeutralName)
	}
	kind, title, href := m.target()
	return movesLink(lang, kind, title, href)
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
	rows, err := h.db.Query(ctx, `WITH `+movesDeptCTE+` SELECT sm.id::text, `+sight.colsSQL(2)+`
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
		sight.mark(&m)
		out[id] = m
	}
	return out, rows.Err()
}

// movementLocked: gehört zur Bewegung id eine für die Person gesperrte Anlage im Bau – direkt, über ihren
// Vorgang oder über eine Fassung der Betriebsmittel-Ausgabe? Fehler: ja.
func (h *Handler) movementLocked(ctx context.Context, cs constructionSight, id string) bool {
	if !cs.Active() {
		return false
	}
	var ids []string
	if err := h.db.QueryRow(ctx, `SELECT ARRAY(SELECT x::text FROM (
			SELECT unnest(ARRAY[sm.infrastructure_id, `+movesEach(movesRefKinds, ", ", func(d movesRefDef) string { return d.alias + ".infrastructure_id" })+`]) AS x
			  FROM stock_movements sm`+movesRefJoins+` WHERE sm.id = $1::uuid
			UNION SELECT b.infrastructure_id FROM stock_movements sm
			  JOIN bm_issues b ON b.movement_id = COALESCE(sm.cancels_id, sm.id) WHERE sm.id = $1::uuid
		) q WHERE x IS NOT NULL)`, id).Scan(&ids); err != nil {
		componentLog("lager").Error().Err(err).Msg("anlage der lagerbuchung laden")
		return true
	}
	return slices.ContainsFunc(ids, cs.Locked)
}
