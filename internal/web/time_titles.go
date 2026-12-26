package web

import (
	"net/http"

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
	var refs []timeRecRef
	for _, e := range entries {
		if check(e) {
			refs = append(refs, timeRecRef{string(e.RefType), e.RefID})
		}
	}
	hidden := h.hiddenTimeRefs(r, refs)
	out := map[string]bool{}
	if len(hidden) == 0 {
		return out
	}
	text := tr(h.requestLang(r), msgForeignRecord)
	for _, e := range entries {
		if check(e) && hidden[timeRecRef{string(e.RefType), e.RefID}] {
			e.Description, out[e.ID] = text, true
		}
	}
	return out
}

// maskTimeRows: maskTimeEntries für die Zeilen einer Liste; merkt die geänderten (timeListRow.masked).
func (h *Handler) maskTimeRows(r *http.Request, rows []timeListRow) {
	if r == nil { // ohne Anfrage keine Sicht: die Texte bleiben weg
		for i := range rows {
			rows[i].e.Description, rows[i].masked = "", true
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
