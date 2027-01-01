package web

// Protokolle anlegen und neu erzeugen; Automatik beim Wartungsabschluss und die
// zwei Anhänge am Auftrag und an der Anlage.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/protocol"
)

const settingProtoAutoMaint = "protocols.auto.maintenance"

// settingFormsFallback: "1" = Protokolle nehmen wieder die mitgelieferte Vorlage statt der freigegebenen
// Revision des Firmendokuments (Rückfall, falls eine Revision Probleme macht).
const settingFormsFallback = "forms.fallback.protocols"

// protoTemplate: die gültige Vorlage der Art – aus der freigegebenen Revision des Firmenstandard-Dokuments
// (mit Dokument und Revision zum Nachweis), sonst die mitgelieferte Protokoll-Vorlage.
// Es gilt die engste freigegebene Ebene, die nicht gegen eine verbindliche Firmenvorlage verstößt (eigene Kopie,
// Abteilung, Firma); sc nennt die Person und die Abteilungen des Protokolls.
func (h *Handler) protoTemplate(ctx context.Context, kind protocol.Kind, sc document.Scope) (protocol.Template, string, int, int, error) {
	base, err := h.protoStore().Template(ctx, kind)
	// Arten ohne Firmendokument (Wochenbericht, Planung) nehmen die mitgelieferte Vorlage
	if err != nil || document.KindOfProtocol(kind) == "" || h.appSetting(ctx, settingFormsFallback, "0") == "1" {
		return base, "", 0, 0, err
	}
	d, rev, err := h.docStore().EffectiveFor(ctx, h.db, document.KindOfProtocol(kind), sc)
	if err != nil {
		if !errors.Is(err, document.ErrNoRelease) {
			componentLog("formulare").Warn().Err(err).Msg("dokument für protokoll nicht lesbar – mitgelieferte vorlage")
		}
		return base, "", 0, 0, nil
	}
	tpl, err := rev.Def.ProtocolTemplate(base.Key, kind, base.Name)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Str("dokument", d.Number).Msg("revision nicht als protokoll-vorlage lesbar – mitgelieferte vorlage")
		return base, "", 0, 0, nil
	}
	return tpl, d.ID, rev.Rev, rev.BaseRev, nil
}

// protoScope: für wen das Protokoll erzeugt wird – die Person und die Abteilungen seiner Daten.
func protoScope(p *protocol.Protocol) document.Scope {
	sc := document.Scope{}
	if isUUIDString(p.CreatedBy) {
		sc.UserID = p.CreatedBy
	}
	for _, g := range p.DeptGroups {
		for _, d := range g {
			if isUUIDString(d) && !slices.Contains(sc.DeptIDs, d) {
				sc.DeptIDs = append(sc.DeptIDs, d)
			}
		}
	}
	return sc
}

func (h *Handler) protoAutoMaint(ctx context.Context) bool {
	return h.appSetting(ctx, settingProtoAutoMaint, "1") != "0"
}

// protoSaveNew legt p als Entwurf an (neue Nummer oder neue Fassung von p.Number).
func (h *Handler) protoSaveNew(ctx context.Context, p *protocol.Protocol) error {
	tpl, docID, docRev, baseRev, err := h.protoTemplate(ctx, p.Kind, protoScope(p))
	if err != nil {
		return err
	}
	p.Template, p.DocumentID, p.DocumentRevision, p.DocumentBaseRevision = tpl, docID, docRev, baseRev
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := h.protoStore().Create(ctx, tx, p, listToday().Year()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// protoSaveDraft ersetzt den Stand des Entwurfs old durch p (Nummer bleibt).
func (h *Handler) protoSaveDraft(ctx context.Context, old, p *protocol.Protocol) error {
	tpl, docID, docRev, baseRev, err := h.protoTemplate(ctx, p.Kind, protoScope(p))
	if err != nil {
		return err
	}
	p.ID, p.Template, p.DocumentID, p.DocumentRevision, p.DocumentBaseRevision = old.ID, tpl, docID, docRev, baseRev
	p.Number, p.Version, p.State = old.Number, old.Version, old.State
	p.TaskAttachmentID, p.InfraAttachmentID = old.TaskAttachmentID, old.InfraAttachmentID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := h.protoStore().UpdateDraft(ctx, tx, p, old.GeneratedAt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// generateMaint erzeugt das Wartungsprotokoll zum Auftrag: frischt den Entwurf auf,
// sonst neue Fassung der vorhandenen Nummer, sonst neue Nummer.
func (h *Handler) generateMaint(ctx context.Context, taskID, creator, origin string) (*protocol.Protocol, *maintProtocol, error) {
	p, m, err := h.maintDraft(ctx, taskID)
	if err != nil {
		return nil, nil, err
	}
	p.CreatedBy, p.Origin = creator, origin
	for try := 0; ; try++ {
		list, err := h.protoStore().List(ctx, protocol.Filter{TaskID: taskID, Kind: string(protocol.KindMaintenance)})
		if err != nil {
			return nil, nil, err
		}
		p.Number = ""
		if len(list) > 0 {
			p.Number = list[0].Number
		}
		i := slices.IndexFunc(list, func(x *protocol.Protocol) bool { return x.State == protocol.StateDraft })
		if i >= 0 {
			err = h.protoSaveDraft(ctx, list[i], p)
		} else {
			err = h.protoSaveNew(ctx, p)
		}
		// gleichzeitig angelegt, neu erzeugt oder freigegeben: noch einmal ansehen
		if (errors.Is(err, protocol.ErrHasDraft) || errors.Is(err, protocol.ErrNotDraft)) && try == 0 {
			continue
		}
		return p, m, err
	}
}

// protoHasReleased: gibt es zu dieser Nummer schon eine freigegebene Fassung?
func (h *Handler) protoHasReleased(ctx context.Context, number string) (bool, error) {
	var ok bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM protocols WHERE number = $1 AND state <> 'draft')`, number).Scan(&ok)
	return ok, err
}

// protoWriteAttachment legt ein PDF als Protokoll-Anhang ab; liefert Kennung und Adresse.
func (h *Handler) protoWriteAttachment(ctx context.Context, refType, refID, taskID, name, caption, userID, date string, data []byte) (string, string, error) {
	rel := filepath.Join(refType, refID, "wartungsprotokoll-"+date+"-"+randomHex(4)+".pdf")
	abs := filepath.Join("uploads", rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		return "", "", err
	}
	var id string
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, created_by, doc_kind, protocol_task_id)
			VALUES (pdh_uuid_v7(), $1, $2::uuid, $3, $4, 'application/pdf', $5, $6, NULLIF($7,'')::uuid, 'protocol', NULLIF($8,'')::uuid) RETURNING id::text`,
			refType, refID, name, filepath.ToSlash(rel), len(data), caption, userID, linkTask(refType, taskID)).Scan(&id); err != nil {
			return err
		}
		return attachments.CheckTarget(ctx, tx, refType, refID) // der Auftrag kann inzwischen gelöscht sein
	})
	if err != nil {
		_ = os.Remove(abs)
		return "", "", err
	}
	return id, "/uploads/" + filepath.ToSlash(rel), nil
}

func (h *Handler) protoRemoveAttachments(ctx context.Context, ids ...string) {
	for _, id := range ids {
		if id == "" {
			continue
		}
		var rel string
		err := h.db.QueryRow(ctx, `DELETE FROM attachments WHERE id = $1::uuid RETURNING filepath`, id).Scan(&rel)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			componentLog("protokolle").Warn().Err(err).Msg("alter anhang nicht entfernt")
			continue
		}
		if path := uploadPath("/uploads/" + rel); path != "" {
			_ = os.Remove(path)
		}
	}
}

// protoAttachMu: Anhänge eines Protokolls werden nacheinander abgelegt, ersetzt und
// gelöscht – sonst könnte ein veralteter Entwurf das freigegebene PDF verdrängen.
var protoAttachMu sync.Mutex

// protoAttach legt das PDF am Auftrag und als Kopie an der Anlage ab, ersetzt die
// genannten alten Anhänge und merkt die neuen am Protokoll. url: Adresse am Auftrag.
// Nur unter protoAttachMu aufrufen.
func (h *Handler) protoAttach(ctx context.Context, p *protocol.Protocol, data []byte, userID string, old []string) string {
	if p.TaskID == "" {
		return ""
	}
	log := componentLog("wartungsprotokoll").With().Str("task", p.TaskID).Logger()
	date := listToday().Format("2006-01-02")
	if p.PeriodFrom != nil {
		date = p.PeriodFrom.Format("2006-01-02")
	}
	name := "Wartungsprotokoll " + date + " " + safeFileName(p.Title) + ".pdf"
	ids := [2]string{}
	url := ""
	for i, tg := range [][2]string{{"maintenance_task", p.TaskID}, {"infrastructure", p.InfraID}} {
		if tg[1] == "" {
			continue
		}
		id, u, err := h.protoWriteAttachment(ctx, tg[0], tg[1], p.TaskID, name, "Wartungsprotokoll: "+p.Title, userID, date, data)
		if err != nil {
			log.Warn().Err(err).Msg("anhang nicht gespeichert")
			h.protoRemoveAttachments(ctx, ids[0], ids[1]) // keine halbe Ablage, die alte bleibt
			return ""
		}
		ids[i] = id
		if url == "" {
			url = u
		}
	}
	if url == "" {
		return ""
	}
	tag, err := h.db.Exec(ctx, `UPDATE protocols SET task_attachment_id = NULLIF($2,'')::uuid, infra_attachment_id = NULLIF($3,'')::uuid WHERE id = $1::uuid`,
		p.ID, ids[0], ids[1])
	if err != nil || tag.RowsAffected() == 0 {
		log.Warn().Err(err).Msg("anhänge nicht am protokoll vermerkt")
		h.protoRemoveAttachments(ctx, ids[0], ids[1])
		return ""
	}
	h.protoRemoveAttachments(ctx, old...)
	p.TaskAttachmentID, p.InfraAttachmentID = ids[0], ids[1]
	return url
}

// protoAttachDraft: PDF des Wartungsentwurfs an Auftrag und Anlage – aber nicht,
// solange dort das PDF einer freigegebenen Fassung liegt.
func (h *Handler) protoAttachDraft(ctx context.Context, p *protocol.Protocol, userID string) string {
	protoAttachMu.Lock()
	defer protoAttachMu.Unlock()
	p, err := h.protoStore().Get(ctx, p.ID) // Stand, wie er jetzt ist
	if err != nil || p.State != protocol.StateDraft {
		return ""
	}
	released, err := h.protoHasReleased(ctx, p.Number)
	if err != nil || released {
		return ""
	}
	stamp, err := h.protoStamp(ctx, p)
	if err != nil {
		componentLog("wartungsprotokoll").Warn().Err(err).Str("task", p.TaskID).Msg("dokumentkopf nicht lesbar, pdf nicht erzeugt")
		return ""
	}
	tpl, view, err := h.protoForView(ctx, nil, p)
	if err != nil {
		componentLog("wartungsprotokoll").Warn().Err(err).Str("task", p.TaskID).Msg("abschnitte nicht lesbar, pdf nicht erzeugt")
		return ""
	}
	data, err := h.renderPrint(ctx, h.db, tpl, view, stamp, protocol.RenderOptions{}, userID)
	if err != nil {
		componentLog("wartungsprotokoll").Warn().Err(err).Str("task", p.TaskID).Msg("pdf nicht erzeugt")
		return ""
	}
	url := h.protoAttach(ctx, p, data, userID, []string{p.TaskAttachmentID, p.InfraAttachmentID})
	if url != "" {
		h.addHistory(ctx, "maintenance_task", p.TaskID, "document", "", "", "", "Wartungsprotokoll (PDF) am Auftrag und an der Anlage abgelegt", userID)
	}
	return url
}

// saveMaintenanceProtocol: Hook nach dem Abschluss – merkt, wer abgeschlossen hat,
// legt bei eingeschalteter Automatik den Protokoll-Entwurf samt PDF an, stellt das
// Ereignis für die Trigger ein und schickt die Rückmeldung. Fehler nur
// protokollieren, der Abschluss selbst ist dann schon gespeichert.
func (h *Handler) saveMaintenanceProtocol(ctx context.Context, taskID, userID string) {
	log := componentLog("wartungsprotokoll")
	if _, err := h.db.Exec(ctx, `UPDATE maintenance_tasks SET completed_by =
			(SELECT id FROM users WHERE id::text = $2 AND NOT is_system_user) WHERE id = $1::uuid`, taskID, userID); err != nil {
		log.Warn().Err(err).Str("task", taskID).Msg("abschließende person nicht gespeichert")
	}
	url, protoID := "", ""
	var m *maintProtocol
	if h.protoAutoMaint(ctx) {
		p, loaded, err := h.generateMaint(ctx, taskID, "", "auto")
		if err != nil {
			log.Warn().Err(err).Str("task", taskID).Msg("protokoll nicht angelegt")
		} else {
			m, protoID = loaded, p.ID
			url = h.protoAttachDraft(ctx, p, userID)
		}
	}
	if m == nil {
		var err error
		if m, err = h.loadMaintProtocol(ctx, taskID, userID); err != nil {
			log.Warn().Err(err).Str("task", taskID).Msg("daten fuer protokoll nicht ladbar")
			return
		}
	}
	h.protoMaintEvent(ctx, taskID, protoID, strconv.FormatInt(m.CompletedAt.Unix(), 10))
	h.notifyMaintenanceDone(ctx, m, taskID, userID, url)
}

// protoMaintEvent stellt „Wartung abgeschlossen“ ein – je Abschluss einmal.
func (h *Handler) protoMaintEvent(ctx context.Context, taskID, protocolID, stamp string) {
	if _, err := h.db.Exec(ctx, `INSERT INTO doc_events (key, event, protocol_id, task_id)
		VALUES ($1, $2, NULLIF($3,'')::uuid, $4::uuid) ON CONFLICT (key) DO NOTHING`,
		"mc:"+taskID+":"+stamp, eventMaintDone, protocolID, taskID); err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("ereignis nicht gespeichert")
	}
}

const (
	eventMaintDone = "maintenance_completed"
	eventReleased  = "protocol_released"
)
