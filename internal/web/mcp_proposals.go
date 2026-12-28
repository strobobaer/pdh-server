package web

import (
	"net/http"
	"time"
)

// Liste „KI-Vorschläge“ (/ki-vorschlaege): alle Vorschläge des KI-Zugangs (mcp_proposals), die
// die Person ansehen darf. Bisher führte nur der Link dorthin, den das KI-Werkzeug nennt. Wer
// einen Vorschlag sieht, entscheidet allein mcpProposalVisible – dieselbe Regel wie auf der
// Seite /ki-vorschlag/{id} (mcp_fieldsets.go). Fremde, nicht sichtbare Vorschläge zählen auch
// in keiner Zahl mit. Nur lesen; übernommen und verworfen wird auf der Seite des Vorschlags.

// Zustände eines Vorschlags in der Liste.
const (
	mcpProposalOpen    = "open"
	mcpProposalApplied = "applied"
	mcpProposalExpired = "expired"
)

const mcpProposalsPath = "/ki-vorschlaege"

// mcpProposalItem: eine Zeile der Liste (ohne Inhalt des Vorschlags).
type mcpProposalItem struct {
	ID, Kind, Summary, OwnerName, State string
	Created, Expires                    time.Time
	AppliedAt                           *time.Time
	AppliedByName                       string
}

// MCPProposalsData: Seite „KI-Vorschläge“ (mcp_proposals.gohtml).
type MCPProposalsData struct {
	BaseData
	Tabs      []ListTab
	Items     []mcpProposalItem
	Done      bool // Reiter „Erledigt/Abgelaufen“
	More      bool // mehr als mcpLogLimit – die Seite zeigt nur die neuesten
	ReadErr   bool
	Msg       string
	Gone      bool // „Öffnen“ eines Vorschlags, den es nicht (mehr) gibt
	CanAccess bool // Seite „KI-Zugang (MCP)“ offen
}

// canOpenMCPAccess: Seite „KI-Zugang (MCP)“ – eigene Schlüssel oder alle (mcp.admin überall).
func (h *Handler) canOpenMCPAccess(r *http.Request) bool {
	return h.hasPerm(r, permMCPUse) || h.mcpAdminAll(r)
}

// canOpenMCPProposals: die Liste öffnet, wer den KI-Zugang nutzen oder verwalten darf oder
// Vorschläge übernehmen kann (Feldsätze verwalten, „Abgleich einrichten“) – jeweils auch nur
// in einer Abteilung, genau wie der Menüeintrag in navDefs. Was die Liste zeigt, entscheidet
// je Vorschlag mcpProposalVisible.
func (h *Handler) canOpenMCPProposals(r *http.Request) bool {
	return h.hasPerm(r, permMCPUse) || h.hasPerm(r, permMCPAdmin) || h.canManageFieldSets(r) || h.syncCan(r, permSyncEdit, "")
}

// mcpProposalVisible: ansehen darf, wer den Vorschlag gemacht hat oder ihn von den Rechten her
// übernehmen darf: Feldsätze verwalten bzw. „Abgleich einrichten“ am Profil. hasProfile und
// dept gelten nur für die Zuordnungsliste (Profil vorhanden, seine Abteilung, "" = keine).
// Eine unbekannte Art sieht niemand – eine neue braucht hier ihre eigene Regel.
func (h *Handler) mcpProposalVisible(r *http.Request, kind, ownerID string, hasProfile bool, dept string, linkRef ...string) bool {
	own := ownerID != "" && ownerID == getUser(r).ID
	switch kind {
	case mcpProposalFieldset:
		return own || h.canManageFieldSets(r)
	case mcpProposalSyncMap:
		return own || (hasProfile && h.syncCanDept(r, permSyncEdit, dept))
	case mcpProposalTime, mcpProposalStock: // Zeiten und Buchungen einer Person sieht nur sie selbst, auch keine Verwaltung
		return own
	case mcpProposalSetup:
		return own || (len(linkRef) > 0 && h.setupProposalVisibleRef(r, linkRef[0]))
	}
	return false
}

// listMCPProposals liest die sichtbaren Vorschläge, neueste zuerst: offene (done = false) oder
// übernommene und abgelaufene. Gefiltert wird hier und nicht in der Abfrage, damit es nur eine
// Regel gibt; deshalb auch ohne LIMIT – sonst verdrängen fremde Vorschläge die eigenen. Es
// bleiben höchstens mcpLogLimit Zeilen, total zählt alle sichtbaren. Das Profil einer
// Zuordnungsliste steht in link_ref (mcpSyncMapPropose schreibt es immer).
func (h *Handler) listMCPProposals(r *http.Request, done bool) (items []mcpProposalItem, total int, err error) {
	rows, err := h.db.Query(r.Context(), `
		SELECT p.id::text, p.kind, COALESCE(p.user_id::text, ''),
		       COALESCE(NULLIF(TRIM(COALESCE(u.first_name,'') || ' ' || COALESCE(u.last_name,'')), ''), u.username, ''),
		       p.summary, p.created_at, p.expires_at, p.applied_at,
		       COALESCE(NULLIF(TRIM(COALESCE(a.first_name,'') || ' ' || COALESCE(a.last_name,'')), ''), a.username, ''),
		       sp.id IS NOT NULL, COALESCE(sp.department_id::text, ''), p.link_ref
		FROM mcp_proposals p
		LEFT JOIN users u ON u.id = p.user_id
		LEFT JOIN users a ON a.id = p.applied_by
		LEFT JOIN sync_profiles sp ON p.kind = $2 AND p.link_ref = $3::text || ':' || sp.id::text
		WHERE (p.applied_at IS NOT NULL OR p.expires_at <= now() OR (p.kind = ANY($4) AND NOT `+mcpBookingOpenSQL+`)) = $1
		ORDER BY p.created_at DESC, p.id DESC`, done, mcpProposalSyncMap, syncRef, []string{mcpProposalTime, mcpProposalStock})
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var it mcpProposalItem
		var owner, dept, linkRef string
		var hasProfile bool
		if err := rows.Scan(&it.ID, &it.Kind, &owner, &it.OwnerName, &it.Summary, &it.Created, &it.Expires, &it.AppliedAt,
			&it.AppliedByName, &hasProfile, &dept, &linkRef); err != nil {
			return nil, 0, err
		}
		if !h.mcpProposalVisible(r, it.Kind, owner, hasProfile, dept, linkRef) {
			continue
		}
		if total++; total > mcpLogLimit {
			continue
		}
		switch {
		case it.AppliedAt != nil:
			it.State = mcpProposalApplied
		case done:
			it.State = mcpProposalExpired
		default:
			it.State = mcpProposalOpen
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func mcpProposalTabs(done bool, open, finished int) []ListTab {
	return []ListTab{
		{Key: "", Label: "Offen", URL: mcpProposalsPath, Icon: "ti-hourglass", Count: open, Active: !done},
		{Key: "erledigt", Label: "Erledigt/Abgelaufen", URL: mcpProposalsPath + "?tab=erledigt", Icon: "ti-check", Count: finished, Active: done},
	}
}

// MCPProposalsPage: GET /ki-vorschlaege.
func (h *Handler) MCPProposalsPage(w http.ResponseWriter, r *http.Request) {
	if !h.canOpenMCPProposals(r) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := MCPProposalsData{BaseData: h.baseData(r, "mcp-proposals", "KI-Vorschläge", "KI-Zugang (MCP)"),
		Done: q.Get("tab") == "erledigt", CanAccess: h.canOpenMCPAccess(r)}
	switch q.Get("msg") {
	case "discarded":
		d.Msg = tr(d.Lang, "Vorschlag verworfen – nichts geändert.")
	case "booked":
		d.Msg = tr(d.Lang, "Gebucht.")
	case "booked_part":
		d.Msg = tr(d.Lang, "Gebucht. Für mindestens eine Person wurde keine Zeit eingetragen, weil ihr Konto gesperrt ist.")
	case "gone":
		d.Gone = true
	}
	open, nOpen, err := h.listMCPProposals(r, false)
	var finished []mcpProposalItem
	var nDone int
	if err == nil {
		finished, nDone, err = h.listMCPProposals(r, true)
	}
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("mcp: vorschläge lesen")
		d.ReadErr = true
		h.render(w, "mcp_proposals", d)
		return
	}
	d.Tabs = mcpProposalTabs(d.Done, nOpen, nDone)
	d.Items, d.More = open, nOpen > mcpLogLimit
	if d.Done {
		d.Items, d.More = finished, nDone > mcpLogLimit
	}
	h.render(w, "mcp_proposals", d)
}

// mcpProposalsBack: Verweis auf die Liste nach dem Übernehmen (?ki=1 auf der Seite der
// Feldsätze bzw. des Abgleich-Profils) – nur für Personen, die sie öffnen dürfen.
func (h *Handler) mcpProposalsBack(r *http.Request) bool {
	return r.URL.Query().Get("ki") == "1" && h.canOpenMCPProposals(r)
}
