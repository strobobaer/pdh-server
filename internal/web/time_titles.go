package web

import (
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/timetracking"
)

// Titel fremder Vorgänge in Zeitbuchungen: Der Text einer Buchung ist der Titel ihres Vorgangs. Sieht
// die Person den Vorgang nicht, steht statt dessen msgForeignRecord da – an fremden und an noch
// unbestätigten eigenen Buchungen. Zeiten und Summen bleiben unverändert.

const msgForeignRecord = "Vorgang einer anderen Abteilung"

// timeRecordKinds: Art des Bezugs einer Buchung (auch work_sessions) → Art in der Sicht.
var timeRecordKinds = map[string]string{
	"fault": "fault", "ticket": "ticket", "task": "task", "maintenance": "maintenance_task", "project": "project",
}

// timeRecRef: Bezug einer Buchung (Art wie in time_entries, Kennung).
type timeRecRef struct{ kind, id string }

// hiddenTimeRefs: die Bezüge, deren Vorgang die angemeldete Person nicht sieht – dieselbe Sicht wie in
// den Listen. Ohne Datenbank keine; ein Fehler verbirgt.
func (h *Handler) hiddenTimeRefs(r *http.Request, refs []timeRecRef) map[timeRecRef]bool {
	out := map[timeRecRef]bool{}
	if h.db == nil {
		return out
	}
	byKind := map[string]map[string]bool{}
	for _, x := range refs {
		kind := timeRecordKinds[x.kind]
		if kind == "" {
			continue
		}
		if !bareUUIDRe.MatchString(x.id) { // nicht prüfbar: verbergen
			out[x] = true
			continue
		}
		if getUser(r) == nil {
			out[x] = true
			continue
		}
		if byKind[x.kind] == nil {
			byKind[x.kind] = map[string]bool{}
		}
		byKind[x.kind][x.id] = true
	}
	var scope *deptScope
	if len(byKind) > 0 {
		scope = h.requestScope(r)
	}
	for ref, set := range byKind {
		kind := timeRecordKinds[ref]
		if kind == "project" { // Projekte haben ihr eigenes Ansichtsrecht (view_rights.go)
			if h.viewsAll(r, kind) {
				continue
			}
			for id := range set {
				if !h.canViewRec(r, kind, id) {
					out[timeRecRef{ref, id}] = true
				}
			}
			continue
		}
		if cond, _ := sightCond(scope, kind, "r", 0); cond == "" {
			continue
		}
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		seen := h.sightIDs(r.Context(), scope, kind, ids)
		for _, id := range ids {
			if !seen[id] {
				out[timeRecRef{ref, id}] = true
			}
		}
	}
	return out
}

// maskTimeEntries ersetzt den Text fremder (und unbestätigter) Buchungen auf Vorgänge, die die Person
// nicht sieht. Ergebnis: die Kennungen der geänderten Buchungen.
func (h *Handler) maskTimeEntries(r *http.Request, entries []*timetracking.TimeEntry) map[string]bool {
	uid := ""
	if u := getUser(r); u != nil {
		uid = u.ID
	}
	check := func(e *timetracking.TimeEntry) bool {
		return e != nil && (e.UserID != uid || e.Pending) && (e.TargetKind == nil || *e.TargetKind == "")
	}
	out := h.maskGoneEntries(r, entries, uid)
	var refs []timeRecRef
	for _, e := range entries {
		if check(e) && e.Gone == "" && !out[e.ID] {
			refs = append(refs, timeRecRef{string(e.RefType), e.RefID})
		}
	}
	hidden := h.hiddenTimeRefs(r, refs)
	if len(hidden) == 0 {
		return out
	}
	text := tr(h.requestLang(r), msgForeignRecord)
	for _, e := range entries {
		if check(e) && e.Gone == "" && !out[e.ID] && hidden[timeRecRef{string(e.RefType), e.RefID}] {
			e.Description, out[e.ID] = text, true
		}
	}
	return out
}

// maskGoneEntries: Buchungen, deren Vorgang samt IT-Asset gelöscht ist – fremde und unbestätigte eigene. Zwei Rechte, zwei Angaben: Den
// Text (den Titel des Vorgangs) sieht, wer den Vorgang nach Anlage und Gruppe sehen dürfte; den Namen des Geräts, wer „IT-Assets
// ansehen“ an dessen Anlage hat. Beides hält die Buchung fest (gone_…). Beteiligt-Sein zählt nicht mehr; ein Fehler verbirgt.
func (h *Handler) maskGoneEntries(r *http.Request, entries []*timetracking.TimeEntry, uid string) map[string]bool {
	out := map[string]bool{}
	var ids []string
	for _, e := range entries {
		if e != nil && e.Gone != "" && (e.UserID != uid || e.Pending) {
			ids = append(ids, e.ID)
		}
	}
	if len(ids) == 0 {
		return out
	}
	text, name := h.goneSight(r, ids)
	gone := tr(h.requestLang(r), timetracking.GoneText)
	for _, e := range entries {
		if e == nil || e.Gone == "" || (e.UserID == uid && !e.Pending) || text[e.ID] && name[e.ID] {
			continue
		}
		switch out[e.ID] = true; {
		case name[e.ID]:
			e.Description = ""
		case text[e.ID] && strings.TrimSpace(e.Description) != "":
			e.Description, e.Gone = e.Description+" – "+gone, ""
		default:
			e.Description, e.Gone = gone, ""
		}
	}
	return out
}

// goneSight: an welchen dieser Buchungen die Person den Text (text) und den Namen des Geräts (name) sieht.
func (h *Handler) goneSight(r *http.Request, ids []string) (text, name map[string]bool) {
	text, name = map[string]bool{}, map[string]bool{}
	if h.db == nil || getUser(r) == nil {
		return text, name
	}
	fail := func(err error) (map[string]bool, map[string]bool) {
		componentLog("zeit").Error().Err(err).Msg("gelöschte vorgänge der buchungen")
		return map[string]bool{}, map[string]bool{}
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, ref_type::text, COALESCE(gone_asset_infrastructure_id::text, '') FROM time_entries WHERE id::text = ANY($1::text[])`, ids)
	if err != nil {
		return fail(err)
	}
	type entry struct{ id, kind, infra string }
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (e entry, err error) {
		err = row.Scan(&e.id, &e.kind, &e.infra)
		return e, err
	})
	if err != nil {
		return fail(err)
	}
	may, byKind := map[string]bool{}, map[string][]string{}
	for _, e := range list {
		ok, asked := may[e.infra]
		if !asked {
			if e.infra == "" {
				ok = h.hasPermEverywhere(r, "it.view")
			} else {
				ok = h.hasPermRec(r, "it.view", "infrastructure", e.infra)
			}
			may[e.infra] = ok
		}
		name[e.id] = ok
		if kind := timeRecordKinds[e.kind]; kind != "" && kind != "project" {
			byKind[kind] = append(byKind[kind], e.id)
		} else {
			text[e.id] = ok // direkt auf das Gerät gebucht
		}
	}
	if len(byKind) == 0 {
		return text, name
	}
	scope := h.requestScope(r).strict()
	const nobody = `'00000000-0000-0000-0000-000000000000'::uuid`
	for kind, some := range byKind {
		cond, args := sightSQL(scope, kind, "r", 1)
		rows, err := h.db.Query(r.Context(), `SELECT r.entry FROM (SELECT te.id::text AS entry, te.ref_id AS id, te.gone_infrastructure_id AS infrastructure_id, te.gone_group_id AS assigned_group_id,
				`+nobody+` AS created_by, `+nobody+` AS responsible_to, `+nobody+` AS assigned_to FROM time_entries te WHERE te.id::text = ANY($1::text[])) r WHERE true`+cond,
			append([]any{some}, args...)...)
		if err != nil {
			return fail(err)
		}
		seen, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fail(err)
		}
		for _, id := range seen {
			text[id] = true
		}
	}
	return text, name
}

// strict: die Sicht ohne die Ausnahmen „ohne Zuständigen“ und „verteilt die Vorgänge“ – bei gelöschten Vorgängen lässt sich das nicht mehr sagen.
func (s *deptScope) strict() *deptScope {
	if s == nil {
		return nil
	}
	out := *s
	out.Ownerless, out.Broker, out.And = nil, nil, nil
	for _, m := range s.And { // Team-Gerät: jede gewählte Person
		out.And = append(out.And, m.strict())
	}
	return &out
}

// goneTimeRefs: welche der Bezüge samt IT-Asset gelöscht sind (für Arbeit am Terminal, die selbst keinen Vermerk trägt).
func (h *Handler) goneTimeRefs(r *http.Request, refs map[timeRecRef]bool) map[timeRecRef]bool {
	out := map[timeRecRef]bool{}
	var ids []string
	for x := range refs {
		if bareUUIDRe.MatchString(x.id) {
			ids = append(ids, x.id)
		}
	}
	if len(ids) == 0 || h.db == nil {
		return out
	}
	rows, err := h.db.Query(r.Context(), `SELECT DISTINCT ref_type::text, ref_id::text FROM time_entries
		WHERE ref_id = ANY($1::uuid[]) AND gone_label IS NOT NULL`, ids)
	if err != nil {
		componentLog("zeit").Warn().Err(err).Msg("gelöschte vorgänge der arbeit")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var x timeRecRef
		if rows.Scan(&x.kind, &x.id) == nil {
			out[x] = true
		}
	}
	return out
}

// maskTimeRows: maskTimeEntries für die Zeilen einer Liste; merkt die geänderten (timeListRow.masked).
func (h *Handler) maskTimeRows(r *http.Request, rows []timeListRow) {
	if r == nil { // ohne Anfrage keine Sicht: die Texte bleiben weg
		for i := range rows {
			rows[i].e.Description, rows[i].e.Gone, rows[i].masked = "", "", true
		}
		return
	}
	entries := make([]*timetracking.TimeEntry, len(rows))
	for i := range rows {
		entries[i] = rows[i].e
	}
	hidden := h.maskTimeEntries(r, entries)
	for i := range rows {
		rows[i].masked = hidden[rows[i].e.ID]
	}
}
