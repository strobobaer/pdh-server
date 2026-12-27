package web

// Rechte und Sicht der Protokollierung (Entwurf 2026-12-15, „Sichtbarkeit und Rechte“):
// ein Recht protocols.* mit Abteilungsebene und zusätzlich die Sichtregel der Daten –
// Wartung nur, wer den Auftrag sehen darf; Zeit nur, wer alle enthaltenen Zeiten auch
// in der Zeiterfassung sehen darf. Verantwortliche Personen dürfen ansehen und
// freigeben, auch ohne Recht.

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"pdh/internal/modules/protocol"
)

func (h *Handler) protoStore() protocol.Store { return protocol.Store{DB: h.db} }

// userRequest: Anfrage im Namen einer Person (Zeitplan-Regel, Trigger); false, wenn
// es sie nicht mehr gibt oder sie deaktiviert ist.
func (h *Handler) userRequest(ctx context.Context, uid string) (*http.Request, bool) {
	if uid == "" || h.users == nil {
		return nil, false
	}
	u, err := h.userByID(ctx, uid)
	if err != nil || u == nil || !u.Active || u.IsSystemUser {
		return nil, false
	}
	return (&http.Request{URL: &url.URL{}, Header: http.Header{}}).WithContext(context.WithValue(ctx, "user", u)), true
}

// protoStandIn: Terminal, Systembenutzer, Besuch am Leitstand oder übernommene Sitzung –
// von dort wird nicht freigegeben und nicht verschickt.
func (h *Handler) protoStandIn(r *http.Request) bool {
	u := getUser(r)
	if u.ID == "" || u.IsSystemUser || isBoardVisit(r) {
		return true
	}
	c, err := r.Cookie("pdh_return_token")
	return err == nil && c.Value != ""
}

const msgProtoStandIn = "Am Terminal und unter dem Systembenutzer wird nicht freigegeben oder verschickt."

// protoHasPerm: das Recht für dieses Protokoll. Wartung: Abteilung der Anlage des
// Auftrags; Zeit: nötig in allen Abteilungen der enthaltenen Buchungen.
func (h *Handler) protoHasPerm(r *http.Request, p *protocol.Protocol, perm string) bool {
	if !h.hasPerm(r, perm) {
		return false
	}
	switch {
	case p.Kind.Report() && p.SubjectType == scopeCompany && !h.stockPermAll(r, perm):
		return false // ganzes Unternehmen: nur mit dem Recht überall
	case p.Kind == protocol.KindMaintenance && p.TaskID != "":
		return h.hasPermRec(r, perm, "maintenance_task", p.TaskID)
	case p.Kind == protocol.KindMaintenance:
		// Auftrag gelöscht: wem er gehörte, ist nicht mehr sicher – nur mit Recht überall
		return h.stockPermAll(r, perm) && (p.InfraID == "" || h.hasPermRec(r, perm, "infrastructure", p.InfraID))
	}
	if p.Kind == protocol.KindProject {
		// Recht am Projekt; gibt es das Projekt nicht mehr, nur mit dem Recht überall
		exists, err := h.projectExists(r.Context(), p.SubjectID)
		switch {
		case err != nil:
			return false
		case exists && !h.hasPermRec(r, perm, "project", p.SubjectID):
			return false
		case !exists && !h.stockPermAll(r, perm):
			return false
		}
	}
	for _, g := range p.DeptGroups {
		if !h.hasPermIn(r, perm, g) {
			return false
		}
	}
	return true
}

// protoResponsible: verantwortliche Person – bei der Wartung am Auftrag oder Plan
// eingetragen, beim Zeitprotokoll Vorgesetzte oder Abteilungsleitung jeder Person,
// bei Wochenbericht und Planung die Abteilungsleitung des Bereichs.
func (h *Handler) protoResponsible(ctx context.Context, p *protocol.Protocol, uid string) bool {
	if uid == "" || h.db == nil {
		return false
	}
	var ok bool
	var err error
	switch p.Kind {
	case protocol.KindMaintenance:
		if p.TaskID == "" {
			return false
		}
		err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM maintenance_tasks mt
			LEFT JOIN maintenance_plans mp ON mp.id = mt.plan_id
			WHERE mt.id = $1::uuid AND $2::uuid IN (mt.responsible_to, mp.responsible_to))`, p.TaskID, uid).Scan(&ok)
	case protocol.KindTime:
		if len(p.Persons) == 0 {
			return false
		}
		err = h.db.QueryRow(ctx, `SELECT NOT EXISTS (
			SELECT 1 FROM unnest($1::uuid[]) x(id)
			LEFT JOIN users u ON u.id = x.id
			LEFT JOIN departments d ON d.id = u.department_id
			WHERE u.manager_id IS DISTINCT FROM $2::uuid AND d.manager_id IS DISTINCT FROM $2::uuid)`, p.Persons, uid).Scan(&ok)
	case protocol.KindWeek, protocol.KindPlanning:
		ok, err = h.reportResponsible(ctx, p, uid)
	case protocol.KindProject: // Projektleitung
		if !isUUIDString(p.SubjectID) {
			return false
		}
		err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid AND responsible_to = $2::uuid)`,
			p.SubjectID, uid).Scan(&ok)
	}
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("verantwortliche person prüfen")
		return false
	}
	return ok
}

// protoSight: darf die Person die Daten sehen, die in diesem Protokoll stehen?
func (h *Handler) protoSight(r *http.Request, p *protocol.Protocol) bool {
	ctx := r.Context()
	switch p.Kind {
	case protocol.KindMaintenance:
		if p.TaskID != "" {
			// Rundgang: Stationen an Anlagen im Bau stehen mit ihren Werten im Protokoll
			if h.maintStationsLocked(ctx, h.constructionSight(r), p.TaskID) {
				return false
			}
			// wie beim Checklisten-Protokoll des Auftrags: Abteilungssicht und dazu
			// maintenance.view in dessen Abteilung, beteiligt oder verantwortlich
			uid := getUser(r).ID
			return h.canViewRec(r, "maintenance_task", p.TaskID) && h.recordInScope(ctx, h.requestScope(r), "maintenance_task", p.TaskID) &&
				(h.mayOnRecord(r, "maintenance.view", "maintenance_task", p.TaskID) ||
					h.recordInvolved(ctx, uid, "maintenance_task", p.TaskID) || h.protoResponsible(ctx, p, uid))
		}
		// Auftrag gelöscht (protoHasPerm verlangt dann das Recht überall)
		s := h.requestScope(r)
		if p.InfraID == "" {
			// ohne Anlage lässt sich die Bau-Sperre nicht mehr prüfen: nur wer keiner unterliegt
			return s == nil || (!s.Broken && len(s.Blocked) == 0)
		}
		return h.canViewRec(r, "infrastructure", p.InfraID) && h.recordInScope(ctx, s, "infrastructure", p.InfraID) &&
			!h.constructionBelow(ctx, h.constructionSight(r), p.InfraID) // Stationen des gelöschten Auftrags sind nicht mehr bekannt
	case protocol.KindTime:
		return h.timeEntriesVisible(r, p.Entries)
	case protocol.KindWeek, protocol.KindPlanning:
		return h.reportSight(r, p)
	case protocol.KindProject:
		if exists, err := h.projectExists(ctx, p.SubjectID); err != nil || exists && !h.canViewRec(r, "project", p.SubjectID) {
			return false
		}
		return h.reportSight(r, p)
	}
	return false
}

// timeEntriesVisible: dürfte die Person alle diese Buchungen in der Zeiterfassung
// sehen? Eigene immer.
func (h *Handler) timeEntriesVisible(r *http.Request, entries []protocol.Entry) bool {
	uid := getUser(r).ID
	var users, infras, types, refs []string
	for _, e := range entries {
		if e.UserID == uid {
			continue
		}
		users, infras = append(users, e.UserID), append(infras, e.InfraID)
		types, refs = append(types, e.RefType), append(refs, e.RefID)
	}
	if len(users) == 0 {
		return true
	}
	var f timeFilter
	if err := h.timeScope(r, &f); err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("zeitsicht laden")
		return false
	}
	args := []any{users, infras, types, refs}
	conds := f.conds("te", &args, false)
	if len(conds) == 0 {
		return true
	}
	var hidden int
	err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM (
			SELECT x.u::uuid AS user_id, NULLIF(x.i, '')::uuid AS infrastructure_id, x.t AS ref_type, NULLIF(x.r, '')::uuid AS ref_id
			FROM unnest($1::text[], $2::text[], $3::text[], $4::text[]) x(u, i, t, r)) te
		LEFT JOIN users u ON u.id = te.user_id
		WHERE u.id IS NULL OR NOT COALESCE((`+strings.Join(conds, " AND ")+`), false)`, args...).Scan(&hidden)
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("zeitsicht prüfen")
		return false
	}
	return hidden == 0
}

// protoOwnOnly: ein Zeitprotokoll nur über die eigenen Zeiten.
func protoOwnOnly(p *protocol.Protocol, uid string) bool {
	return p.Kind == protocol.KindTime && len(p.Persons) == 1 && p.Persons[0] == uid
}

// protoCanView: öffnen und drucken.
func (h *Handler) protoCanView(r *http.Request, p *protocol.Protocol) bool {
	u := getUser(r)
	allowed := protoOwnOnly(p, u.ID) && h.hasPerm(r, permFormsView)
	allowed = allowed || h.protoHasPerm(r, p, permFormsView) || h.protoResponsible(r.Context(), p, u.ID)
	return allowed && h.protoSight(r, p)
}

// protoReleaseDenied: Grund, warum die Person nicht freigeben darf ("" = darf).
func (h *Handler) protoReleaseDenied(r *http.Request, p *protocol.Protocol) string {
	switch {
	case p.State != protocol.StateDraft:
		return "Nur Entwürfe können freigegeben werden."
	case h.protoStandIn(r):
		return msgProtoStandIn
	case !h.protoHasPerm(r, p, permFormsRelease) && !h.protoResponsible(r.Context(), p, getUser(r).ID):
		return "Dir fehlt das Recht, dieses Protokoll freizugeben."
	case !h.protoSight(r, p):
		return "Du darfst nicht alle enthaltenen Daten sehen."
	}
	if h.protoRunning(r.Context(), p) {
		return "Im Zeitraum läuft noch eine Buchung. Erst beenden und den Entwurf neu erzeugen."
	}
	return ""
}

// protoRunning: läuft noch eine Buchung im Zeitraum (beim Erzeugen oder jetzt)?
func (h *Handler) protoRunning(ctx context.Context, p *protocol.Protocol) bool {
	if p.Kind != protocol.KindTime {
		return false
	}
	if p.Data.Fields["running"] == "1" {
		return true
	}
	if p.PeriodTo == nil || len(p.Persons) == 0 {
		return false
	}
	loc := listToday().Location()
	y, m, d := p.PeriodTo.Date()
	var running bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM time_entries
		WHERE ended_at IS NULL AND user_id = ANY($1::uuid[]) AND started_at < $2)`,
		p.Persons, time.Date(y, m, d+1, 0, 0, 0, 0, loc)).Scan(&running)
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("laufende buchungen prüfen")
		return true
	}
	return running
}

// protoSendDenied: Grund, warum die Person nicht senden darf ("" = darf).
func (h *Handler) protoSendDenied(r *http.Request, p *protocol.Protocol) string {
	switch {
	case p.State == protocol.StateDraft:
		return "Verschickt werden nur freigegebene Protokolle."
	case h.protoStandIn(r):
		return msgProtoStandIn
	case !h.protoHasPerm(r, p, "forms.create"):
		return "Dir fehlt das Recht, dieses Protokoll zu versenden."
	case !h.protoSight(r, p):
		return "Du darfst nicht alle enthaltenen Daten sehen."
	}
	return ""
}

func (h *Handler) protoCanDelete(r *http.Request, p *protocol.Protocol) bool {
	return p.State == protocol.StateDraft && h.protoHasPerm(r, p, permFormsAdmin) && h.protoSight(r, p)
}

func (h *Handler) protoCanCreate(r *http.Request, p *protocol.Protocol) bool {
	return (h.protoHasPerm(r, p, permFormsCreate) || protoOwnOnly(p, getUser(r).ID) && h.hasPerm(r, permFormsCreate)) && h.protoSight(r, p)
}

// protoSelf: gibt die Person eigene Arbeit frei?
func protoSelf(p *protocol.Protocol, uid string) bool {
	if p.Kind == protocol.KindTime {
		return slices.Contains(p.Persons, uid)
	}
	return slices.Contains(p.OwnWork, uid)
}
