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

// maskGoneEntries: Buchungen, deren Vorgang samt IT-Asset gelöscht ist. Den Namen des Geräts sehen fremde (und bei
// unbestätigten auch die eigenen) nur mit „IT-Assets ansehen“ an der Anlage der Buchung; sonst bleibt der Vermerk ohne
// Namen und ohne Text. Die Anlage fragt es selbst nach, damit niemand sie mitliefern muss; ein Fehler verbirgt.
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
	infra := map[string]string{} // Buchung → Anlage ("" = keine)
	if h.db != nil {
		rows, err := h.db.Query(r.Context(), `SELECT id::text, COALESCE(infrastructure_id, gone_infrastructure_id)::text
			FROM time_entries WHERE id::text = ANY($1::text[])`, ids)
		if err == nil {
			for rows.Next() {
				var id string
				var in *string
				if err = rows.Scan(&id, &in); err != nil {
					break
				}
				infra[id] = derefStr(in)
			}
			rows.Close()
			if err == nil {
				err = rows.Err()
			}
		}
		if err != nil {
			componentLog("zeit").Error().Err(err).Msg("gelöschte vorgänge der buchungen")
			infra = nil
		}
	}
	seen := map[string]bool{}
	text := tr(h.requestLang(r), timetracking.GoneText)
	for _, e := range entries {
		if e == nil || e.Gone == "" || (e.UserID == uid && !e.Pending) {
			continue
		}
		in, known := infra[e.ID]
		if known {
			ok, asked := seen[in]
			if !asked {
				if in == "" {
					ok = h.hasPermEverywhere(r, "it.view")
				} else {
					ok = h.hasPermRec(r, "it.view", "infrastructure", in)
				}
				seen[in] = ok
			}
			if ok {
				continue
			}
		}
		e.Description, e.Gone, out[e.ID] = text, "", true
	}
	return out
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
