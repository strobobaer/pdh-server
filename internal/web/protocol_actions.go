package web

// Freigeben, neue Fassung, neu erzeugen, löschen und senden – jeweils mit
// Rechteprüfung; die Seiten in protocol_pages.go rufen nur diese Funktionen.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/protocol"
)

const msgProtoNotFound = protoRefusal("Protokoll nicht gefunden.")

// protoLoad: Protokoll, das die Person sehen darf; sonst „nicht gefunden“ (auch bei
// fehlendem Recht, damit die Antwort nichts verrät).
func (h *Handler) protoLoad(r *http.Request, id string) (*protocol.Protocol, error) {
	if !isUUIDString(id) {
		return nil, msgProtoNotFound
	}
	p, err := h.protoStore().Get(r.Context(), id)
	if err == protocol.ErrNotFound || (err == nil && !h.protoCanView(r, p)) {
		return nil, msgProtoNotFound
	}
	return p, err
}

func userFullName(r *http.Request) string {
	u := getUser(r)
	return strings.TrimSpace(u.FirstName + " " + u.LastName)
}

// protoPDF: freigegebenes PDF aus der Datenbank, Entwurf frisch mit „Entwurf“ und für die ansehende Person (protoForView).
func (h *Handler) protoPDF(r *http.Request, p *protocol.Protocol) (string, []byte, error) {
	ctx := r.Context()
	if p.State != protocol.StateDraft {
		return h.protoStore().PDF(ctx, p.ID)
	}
	stamp, err := h.protoStamp(ctx, p)
	if err != nil {
		return "", nil, err
	}
	tpl, view, err := h.protoForView(ctx, r, p)
	if err != nil {
		return "", nil, err
	}
	data, err := h.renderPrint(ctx, h.db, tpl, view, stamp, protocol.RenderOptions{}, p.CreatedBy)
	return "Entwurf " + protoFileName(p), data, err
}

func protoFileName(p *protocol.Protocol) string {
	name := p.Kind.Label() + " " + p.Number
	if p.Version > 1 {
		name += " Fassung " + strconv.Itoa(p.Version)
	}
	return name + ".pdf"
}

func (h *Handler) releaseProtocol(r *http.Request, id string) error {
	ctx := r.Context()
	p, err := h.protoLoad(r, id)
	if err != nil {
		return err
	}
	if why := h.protoReleaseDenied(r, p); why != "" {
		return protoRefusal(why)
	}
	u := getUser(r)
	at := time.Now()
	self := protoSelf(p, u.ID)
	stamp, err := h.protoStamp(ctx, p)
	if err != nil {
		return err
	}
	stamp.Draft, stamp.ReleasedBy, stamp.ReleasedAt, stamp.SelfReleased = false, userFullName(r), at, self
	tpl, view, err := h.protoForView(ctx, nil, p)
	if err != nil {
		return err
	}
	data, err := h.renderPrint(ctx, h.db, tpl, view, stamp, protocol.RenderOptions{}, u.ID)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	fixed, err := msFix(ctx, tx, p, p.Number)
	if err != nil {
		return err
	}
	if err := h.protoStore().Release(ctx, tx, p.ID, p.GeneratedAt, at, u.ID, userFullName(r), self, protoFileName(p), data); err != nil {
		if err == protocol.ErrNotDraft {
			return protoRefusal("Das Protokoll wurde inzwischen freigegeben oder neu erzeugt. Bitte neu laden.")
		}
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO doc_events (key, event, protocol_id, task_id)
		VALUES ($1, $2, $3::uuid, NULLIF($4,'')::uuid) ON CONFLICT (key) DO NOTHING`, "pr:"+p.ID, eventReleased, p.ID, p.TaskID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.msFixHistory(context.WithoutCancel(ctx), p.SubjectID, p.Number, u.ID, fixed)
	if p.Kind == protocol.KindMaintenance {
		h.protoPublishReleased(context.WithoutCancel(ctx), p, data, u.ID)
	}
	h.protoKick()
	return nil
}

// protoPublishReleased: das freigegebene PDF ersetzt die Anhänge aller Fassungen
// dieser Nummer am Auftrag und an der Anlage.
func (h *Handler) protoPublishReleased(ctx context.Context, p *protocol.Protocol, data []byte, userID string) {
	protoAttachMu.Lock()
	defer protoAttachMu.Unlock()
	// eine verspätete Veröffentlichung verdrängt keine neuere freigegebene Fassung
	var newer bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM protocols WHERE number = $1 AND version > $2 AND state <> 'draft')`,
		p.Number, p.Version).Scan(&newer); err != nil || newer {
		if err != nil {
			componentLog("protokolle").Warn().Err(err).Msg("neuere fassung nicht prüfbar")
		}
		return
	}
	var old []string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(array_agg(x::text), '{}') FROM protocols,
		LATERAL unnest(ARRAY[task_attachment_id, infra_attachment_id]) x WHERE number = $1 AND x IS NOT NULL`, p.Number).Scan(&old); err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("alte anhänge nicht ladbar")
		return
	}
	if h.protoAttach(ctx, p, data, userID, old) != "" {
		h.addHistory(ctx, "maintenance_task", p.TaskID, "document", "", "", "", "Freigegebenes Wartungsprotokoll "+p.Number+" am Auftrag und an der Anlage abgelegt", userID)
	}
}

// protoRebuild liest die Daten von p neu (Auswahl des Zeitprotokolls bzw. Auftrag).
func (h *Handler) protoRebuild(r *http.Request, p *protocol.Protocol) (*protocol.Protocol, error) {
	ctx := r.Context()
	var next *protocol.Protocol
	switch p.Kind {
	case protocol.KindMaintenance:
		if p.TaskID == "" {
			return nil, protoRefusal("Den Wartungsauftrag gibt es nicht mehr.")
		}
		n, _, err := h.maintDraft(ctx, p.TaskID)
		if err != nil {
			return nil, err
		}
		next = n
	case protocol.KindTime:
		if p.PeriodFrom == nil || p.PeriodTo == nil {
			return nil, protoRefusal("Der Zeitraum fehlt.")
		}
		loc := listToday().Location()
		day := func(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 0, 0, 0, 0, loc) }
		n, err := h.timeDraft(r, timeSel{Subject: p.SubjectType, ID: p.SubjectID, From: day(*p.PeriodFrom), To: day(*p.PeriodTo)})
		if err != nil {
			return nil, err
		}
		next = n
	case protocol.KindWeek, protocol.KindPlanning:
		if p.PeriodFrom == nil || p.PeriodTo == nil {
			return nil, protoRefusal("Der Zeitraum fehlt.")
		}
		loc := listToday().Location()
		day := func(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 0, 0, 0, 0, loc) }
		n, err := h.reportDraft(r, reportSel{Kind: p.Kind, Scope: p.SubjectType, ID: p.SubjectID,
			From: day(*p.PeriodFrom), To: day(*p.PeriodTo), Types: strings.Split(p.Data.Fields["types"], ",")})
		if err != nil {
			return nil, err
		}
		next = n
	case protocol.KindProject:
		n, err := h.projectDraft(r, projectSelOf(p))
		if err != nil {
			return nil, err
		}
		next = n
	default:
		return nil, protoRefusal("Diese Protokollart kann nicht neu erzeugt werden.")
	}
	next.CreatedBy, next.Origin = getUser(r).ID, "manual"
	return next, nil
}

func (h *Handler) regenerateProtocol(r *http.Request, id string) error {
	ctx := r.Context()
	p, err := h.protoLoad(r, id)
	if err != nil {
		return err
	}
	if p.State != protocol.StateDraft {
		return protoRefusal("Nur Entwürfe können neu erzeugt werden.")
	}
	if !h.protoCanCreate(r, p) {
		return protoRefusal("Dir fehlt das Recht, dieses Protokoll neu zu erzeugen.")
	}
	next, err := h.protoRebuild(r, p)
	if err != nil {
		return err
	}
	// der neue Stand darf nichts enthalten, wofür das Recht fehlt
	if !h.protoHasPerm(r, next, permFormsCreate) && !protoOwnOnly(next, getUser(r).ID) {
		return protoRefusal("Dir fehlt das Recht für einen Teil der Daten.")
	}
	if err := h.protoSaveDraft(ctx, p, next); err != nil {
		if err == protocol.ErrNotDraft {
			return protoRefusal("Das Protokoll ist kein Entwurf mehr.")
		}
		return err
	}
	if p.TaskAttachmentID != "" || p.InfraAttachmentID != "" {
		h.protoAttachDraft(ctx, p, getUser(r).ID)
	}
	return nil
}

// newProtocolVersion legt zu einem freigegebenen Protokoll eine neue Fassung als Entwurf an.
func (h *Handler) newProtocolVersion(r *http.Request, id string) (string, error) {
	p, err := h.protoLoad(r, id)
	if err != nil {
		return "", err
	}
	if p.State == protocol.StateDraft || p.NewerVersion > 0 {
		return "", protoRefusal("Eine neue Fassung gibt es nur zum neuesten freigegebenen Protokoll.")
	}
	if !h.protoCanCreate(r, p) {
		return "", protoRefusal("Dir fehlt das Recht, eine neue Fassung zu erzeugen.")
	}
	next, err := h.protoRebuild(r, p)
	if err != nil {
		return "", err
	}
	if !h.protoHasPerm(r, next, permFormsCreate) && !protoOwnOnly(next, getUser(r).ID) {
		return "", protoRefusal("Dir fehlt das Recht für einen Teil der Daten.")
	}
	next.Number = p.Number
	if err := h.protoSaveNew(r.Context(), next); err != nil {
		if err == protocol.ErrHasDraft {
			return "", protoRefusal("Zu diesem Protokoll gibt es schon einen Entwurf.")
		}
		return "", err
	}
	return next.ID, nil
}

func (h *Handler) deleteProtocol(r *http.Request, id string) error {
	ctx := r.Context()
	p, err := h.protoLoad(r, id)
	if err != nil {
		return err
	}
	if p.State != protocol.StateDraft {
		return protoRefusal("Freigegebene Protokolle können nicht gelöscht werden.")
	}
	if !h.protoCanDelete(r, p) {
		return protoRefusal("Dir fehlt das Recht, dieses Protokoll zu löschen.")
	}
	protoAttachMu.Lock()
	defer protoAttachMu.Unlock()
	taskAttachment, infraAttachment, err := h.protoStore().Delete(ctx, p.ID, p.GeneratedAt)
	if err != nil {
		if err == protocol.ErrNotDraft {
			return protoRefusal("Das Protokoll wurde inzwischen freigegeben oder neu erzeugt. Bitte neu laden.")
		}
		return err
	}
	h.protoRemoveAttachments(ctx, taskAttachment, infraAttachment)
	return nil
}

// sendProtocolBy: Versand von Hand.
func (h *Handler) sendProtocolBy(r *http.Request, id string, userIDs, addresses []string) error {
	p, err := h.protoLoad(r, id)
	if err != nil {
		return err
	}
	if why := h.protoSendDenied(r, p); why != "" {
		return protoRefusal(why)
	}
	for _, a := range addresses {
		if strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(a, ",", ""), ";", "")) != "" && !h.protoHasPerm(r, p, permFormsRelease) {
			// Adressen außerhalb der Benutzerliste verlassen das Haus: dafür braucht es das Freigaberecht (Entwurf 8.5)
			return protoRefusal("Für Empfänger außerhalb der Benutzerliste fehlt dir das Recht „Formulare freigeben“.")
		}
	}
	to, err := h.protoRecipients(r.Context(), userIDs, addresses)
	if err != nil {
		return err
	}
	return h.sendProtocol(context.WithoutCancel(r.Context()), p, to, getUser(r).ID, userFullName(r), "manual")
}

// createMaintProtocolBy: Wartungsprotokoll von Hand zu einem abgeschlossenen Auftrag.
func (h *Handler) createMaintProtocolBy(r *http.Request, taskID string) (string, error) {
	ctx := r.Context()
	if !isUUIDString(taskID) || !h.canViewRec(r, "maintenance_task", taskID) || !h.recordInScope(ctx, h.requestScope(r), "maintenance_task", taskID) {
		return "", protoRefusal("Bitte einen abgeschlossenen Wartungsauftrag wählen.")
	}
	if !h.hasPermRec(r, permFormsCreate, "maintenance_task", taskID) {
		return "", protoRefusal("Dir fehlt das Recht, dieses Protokoll zu erstellen.")
	}
	list, err := h.protoStore().List(ctx, protocol.Filter{TaskID: taskID, Kind: string(protocol.KindMaintenance)})
	if err != nil {
		return "", err
	}
	if len(list) > 0 {
		return list[0].ID, nil // gibt es schon: dorthin
	}
	p, _, err := h.generateMaint(ctx, taskID, getUser(r).ID, "manual")
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

// createTimeProtocolBy: Zeitprotokoll von Hand.
func (h *Handler) createTimeProtocolBy(r *http.Request, sel timeSel) (string, error) {
	if !h.hasPerm(r, permFormsCreate) {
		return "", protoRefusal("Dir fehlt das Recht, Protokolle zu erstellen.")
	}
	p, err := h.timeDraft(r, sel)
	if errors.Is(err, errProtoHidden) {
		err = errProtoEmpty // verrät nicht, ob es fremde Buchungen gibt
	}
	if err != nil {
		return "", err
	}
	if !h.protoHasPerm(r, p, permFormsCreate) && !protoOwnOnly(p, getUser(r).ID) {
		return "", protoRefusal("Dir fehlt das Recht für einen Teil der Daten.")
	}
	p.CreatedBy, p.Origin = getUser(r).ID, "manual"
	if err := h.protoSaveNew(r.Context(), p); err != nil {
		return "", err
	}
	return p.ID, nil
}

// createProjectProtocolBy: Projekt- oder Meilensteinprotokoll von Hand.
func (h *Handler) createProjectProtocolBy(r *http.Request, sel projectSel) (string, error) {
	if !h.hasPerm(r, permFormsCreate) {
		return "", protoRefusal("Dir fehlt das Recht, Protokolle zu erstellen.")
	}
	p, err := h.projectDraft(r, sel)
	if err != nil {
		return "", err
	}
	if !h.protoHasPerm(r, p, permFormsCreate) {
		return "", protoRefusal("Dir fehlt das Recht für einen Teil der Daten.")
	}
	p.CreatedBy, p.Origin = getUser(r).ID, "manual"
	if err := h.protoSaveNew(r.Context(), p); err != nil {
		return "", err
	}
	return p.ID, nil
}

// createReportProtocolBy: Wochenbericht oder Vorgangsplanung von Hand.
func (h *Handler) createReportProtocolBy(r *http.Request, sel reportSel) (string, error) {
	if !h.hasPerm(r, permFormsCreate) {
		return "", protoRefusal("Dir fehlt das Recht, Protokolle zu erstellen.")
	}
	if sel.Kind == protocol.KindPlanning && sel.To.Before(listToday()) {
		return "", protoRefusal("Die Planung braucht einen Zeitraum ab heute.")
	}
	p, err := h.reportDraft(r, sel)
	if err != nil {
		return "", err
	}
	if !h.protoHasPerm(r, p, permFormsCreate) {
		return "", protoRefusal("Dir fehlt das Recht für einen Teil der Daten.")
	}
	p.CreatedBy, p.Origin = getUser(r).ID, "manual"
	if err := h.protoSaveNew(r.Context(), p); err != nil {
		return "", err
	}
	return p.ID, nil
}
