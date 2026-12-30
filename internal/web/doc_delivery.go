package web

// Zustellung von Dokumenten durch Regeln (Trigger): Anhang, Netzlaufwerk, Mail, Druck.
// Je Bericht, Regel und Ziel gibt es höchstens eine Zeile in report_deliveries; die Zeile
// steht vor dem Versuch auf „sending“. „sending“ und „unclear“ werden nie von selbst
// wiederholt, ein eindeutiger Fehler nach 15 min, 1 h, 6 h und 24 h. Ein Fehler bei einem
// Ziel hält die anderen nicht auf.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/docdelivery"
	"pdh/internal/modules/protocol"
)

const (
	actionDeliver = "deliver"
	// delivStale: ein „sending“, das so lange hängt, gilt als unklar (Lauf unterbrochen).
	delivStale = 30 * time.Minute
)

// decodeTargets liest die Ziele einer Regel; kaputtes JSON ergibt keine Ziele.
func decodeTargets(raw string) []docdelivery.Target {
	var ts []docdelivery.Target
	if raw == "" || json.Unmarshal([]byte(raw), &ts) != nil {
		return nil
	}
	return ts
}

// runDeliveries führt alle Ziele einer Regel für ein freigegebenes Dokument aus.
// finished = für dieses Ereignis ist nichts mehr zu tun.
func (h *Handler) runDeliveries(ctx context.Context, t protoTrigger, p *protocol.Protocol) (bool, error) {
	if p == nil || p.State == protocol.StateDraft {
		return true, nil
	}
	targets := decodeTargets(t.Targets)
	if err := docdelivery.ValidateAll(targets); err != nil || len(targets) == 0 {
		h.docRuleError(ctx, t.ID, "Die Ziele der Regel sind ungültig. Die Regel ruht.")
		return true, nil
	}
	owner, ok := h.userRequest(ctx, t.CreatedBy)
	if !ok {
		return h.skipAll(ctx, t, p, targets, "Die Person, die die Regel angelegt hat, ist deaktiviert oder gelöscht. Die Regel ruht.")
	}
	if !h.mayTriggerBoth(owner, t.DeptID, t.InfraID) {
		return h.skipAll(ctx, t, p, targets, "Die Person, die die Regel angelegt hat, darf sie nicht mehr verwalten. Die Regel ruht.")
	}
	// nur, was die Regel-Person selbst verwalten, sehen und von Hand erzeugen dürfte
	if !h.hasPerm(owner, permFormsCreate) || !h.protoHasPerm(owner, p, permFormsAdmin) || !h.protoCanView(owner, p) ||
		!h.protoHasPerm(owner, p, permFormsCreate) {
		return h.skipAll(ctx, t, p, targets, "Die Person, die die Regel angelegt hat, darf dieses Dokument nicht zustellen. Die Regel ruht.")
	}
	open, attempted := false, false
	firstErr := ""
	for _, tg := range targets {
		if h.protoPaused() {
			return false, nil
		}
		done, tried, msg := h.deliverOne(ctx, t, owner, p, tg)
		open = open || !done
		attempted = attempted || tried
		if msg != "" && firstErr == "" {
			firstErr = msg
		}
	}
	h.docRuleResult(ctx, t.ID, firstErr, attempted)
	return !open, nil
}

// docRuleError merkt einen neuen Fehler an der Regel (Regelliste, Spalte „Letzter Lauf“).
func (h *Handler) docRuleError(ctx context.Context, ruleID, msg string) {
	h.docRuleResult(ctx, ruleID, msg, true)
}

// docRuleResult merkt das Ergebnis eines Laufs: ein neuer Fehler ersetzt den Text; ein Lauf, der
// etwas versucht hat, setzt nur die Zeit und leert den Text erst, wenn kein Ziel der Regel mehr
// im Fehler, unklar oder abgelehnt ist. Reines Warten ändert nichts.
func (h *Handler) docRuleResult(ctx context.Context, ruleID, msg string, attempted bool) {
	ctx = context.WithoutCancel(ctx)
	var err error
	switch {
	case msg != "":
		_, err = h.db.Exec(ctx, `UPDATE doc_triggers SET last_run_at = now(), last_error = $2 WHERE id = $1::uuid`, ruleID, msg)
	case attempted:
		_, err = h.db.Exec(ctx, `UPDATE doc_triggers SET last_run_at = now(), last_error = CASE WHEN EXISTS (
				SELECT 1 FROM report_deliveries WHERE rule_id = $1::uuid AND state IN ('error', 'unclear', 'skipped')) THEN last_error ELSE '' END
			WHERE id = $1::uuid`, ruleID)
	}
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("ergebnis der regel nicht gespeichert")
	}
}

// skipAll vermerkt alle Ziele als abgelehnt (ohne Wiederholung).
func (h *Handler) skipAll(ctx context.Context, t protoTrigger, p *protocol.Protocol, targets []docdelivery.Target, why string) (bool, error) {
	return h.skipAllKind(ctx, "protocol", p.ID, t, targets, why)
}

// skipAllKind: wie skipAll für eine beliebige Dokumentart (report_kind).
func (h *Handler) skipAllKind(ctx context.Context, kind, reportID string, t protoTrigger, targets []docdelivery.Target, why string) (bool, error) {
	ctx = context.WithoutCancel(ctx)
	for _, tg := range targets {
		raw, _ := json.Marshal(tg)
		if _, err := h.db.Exec(ctx, `INSERT INTO report_deliveries (report_kind, report_id, rule_id, target_key, target, state, error)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5::jsonb, 'skipped', $6) ON CONFLICT DO NOTHING`, kind, reportID, t.ID, tg.Key(), string(raw), why); err != nil {
			return false, err
		}
	}
	h.docRuleError(ctx, t.ID, why)
	return true, nil
}

// deliverOne stellt ein Ziel zu. done = nichts mehr zu tun; attempted = es wurde wirklich versucht;
// msg = neuer Fehlertext für die Regelliste (leer beim Warten).
func (h *Handler) deliverOne(ctx context.Context, t protoTrigger, owner *http.Request, p *protocol.Protocol, tg docdelivery.Target) (done, attempted bool, msg string) {
	return h.deliverTracked(ctx, "protocol", p.ID, t, tg, func() error { return h.deliverTarget(ctx, t, owner, p, tg) })
}

// deliverTracked vermerkt und führt eine Zustellung aus (act = der eigentliche Versuch). report_kind trennt die
// Dokumentarten: „protocol“ (Protokolle) und „form“ (abgegebene Ausfüllformulare). Sonst gilt für beide dasselbe:
// eine Zeile je Dokument, Regel und Ziel; „sending“ und „unclear“ nie von selbst wiederholen.
func (h *Handler) deliverTracked(ctx context.Context, kind, reportID string, t protoTrigger, tg docdelivery.Target, act func() error) (done, attempted bool, msg string) {
	log := componentLog("protokolle")
	raw, _ := json.Marshal(tg)
	key := tg.Key()
	var id string
	attempts := 1
	err := h.db.QueryRow(ctx, `INSERT INTO report_deliveries (report_kind, report_id, rule_id, target_key, target) VALUES ($1, $2::uuid, $3::uuid, $4, $5::jsonb)
		ON CONFLICT (report_kind, report_id, rule_id, target_key) DO NOTHING RETURNING id::text`, kind, reportID, t.ID, key, string(raw)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// vorhanden: nur ein eindeutiger Fehler mit abgelaufener Wartezeit wird erneut versucht
		err = h.db.QueryRow(ctx, `UPDATE report_deliveries SET state = 'sending', attempts = attempts + 1, next_try_at = NULL, updated_at = now()
			WHERE report_kind = $4 AND report_id = $1::uuid AND rule_id = $2::uuid AND target_key = $3
			AND state = 'error' AND next_try_at IS NOT NULL AND next_try_at <= now() RETURNING id::text, attempts`, reportID, t.ID, key, kind).Scan(&id, &attempts)
		if errors.Is(err, pgx.ErrNoRows) {
			return h.deliveryResting(ctx, kind, reportID, t.ID, key), false, ""
		}
	}
	if err != nil {
		log.Warn().Err(err).Msg("zustellung nicht vermerkt")
		return false, false, plainErr(err)
	}
	if h.protoPaused() { // vor dem Versuch umgeschaltet: später von vorn
		h.deliveryRevert(ctx, id, attempts)
		return false, false, ""
	}
	actErr := act()
	ctx = context.WithoutCancel(ctx)
	switch {
	case actErr == nil:
		_, err = h.db.Exec(ctx, `UPDATE report_deliveries SET state = 'sent', error = '', updated_at = now() WHERE id = $1::uuid`, id)
		return err == nil, true, ""
	case errors.Is(actErr, errProtoPaused), errors.Is(actErr, errProtoSending):
		h.deliveryRevert(ctx, id, attempts)
		return false, false, ""
	case errors.Is(actErr, errProtoUnclear) || isDelivUnclear(actErr):
		m := protoRefusalText(actErr)
		_, err = h.db.Exec(ctx, `UPDATE report_deliveries SET state = 'unclear', error = $2, updated_at = now() WHERE id = $1::uuid`, id, m)
		return err == nil, true, m
	}
	// Eine echte Ablehnung (Recht fehlt, Ziel ungültig) wird übersprungen und nie wiederholt. Ein
	// Mailversand, der gescheitert ist (Mailserver nicht erreichbar), ist ein eindeutiger Fehler
	// und wird wie die anderen Fehler nach 15 min, 1 h, 6 h und 24 h wiederholt.
	var refusal protoRefusal
	failed := errors.As(actErr, &refusal) && strings.HasPrefix(string(refusal), protoSendFailedPrefix)
	if errors.As(actErr, &refusal) && !failed {
		m := string(refusal)
		_, err = h.db.Exec(ctx, `UPDATE report_deliveries SET state = 'skipped', error = $2, updated_at = now() WHERE id = $1::uuid`, id, m)
		return err == nil, true, m
	}
	log.Warn().Err(actErr).Str("trigger", t.Name).Str("ziel", tg.Kind).Msg("zustellung gescheitert")
	m := plainErr(actErr)
	if failed {
		m = string(refusal)
	}
	next, more := docdelivery.NextTry(attempts, time.Now())
	var nextArg any
	if more {
		nextArg = next
	}
	_, err = h.db.Exec(ctx, `UPDATE report_deliveries SET state = 'error', error = $2, next_try_at = $3, updated_at = now() WHERE id = $1::uuid`, id, m, nextArg)
	return err == nil && !more, true, m
}

// deliveryRevert nimmt einen Versuch zurück, der gar nicht stattgefunden hat.
func (h *Handler) deliveryRevert(ctx context.Context, id string, attempts int) {
	ctx = context.WithoutCancel(ctx)
	var err error
	if attempts <= 1 {
		_, err = h.db.Exec(ctx, `DELETE FROM report_deliveries WHERE id = $1::uuid`, id)
	} else {
		_, err = h.db.Exec(ctx, `UPDATE report_deliveries SET state = 'error', attempts = attempts - 1, next_try_at = now(), updated_at = now() WHERE id = $1::uuid`, id)
	}
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("zustellung nicht zurückgenommen")
	}
}

// deliveryResting: Zustand einer schon vorhandenen Zustellung ohne neuen Versuch.
func (h *Handler) deliveryResting(ctx context.Context, kind, reportID, ruleID, key string) bool {
	var state string
	var next *time.Time
	var at time.Time
	if err := h.db.QueryRow(ctx, `SELECT state, next_try_at, updated_at FROM report_deliveries
		WHERE report_kind = $4 AND report_id = $1::uuid AND rule_id = $2::uuid AND target_key = $3`, reportID, ruleID, key, kind).Scan(&state, &next, &at); err != nil {
		return false
	}
	switch state {
	case docdelivery.StateSending:
		if time.Since(at) > delivStale {
			// unklar, ob es ankam: nie von selbst wiederholen
			_, err := h.db.Exec(ctx, `UPDATE report_deliveries SET state = 'unclear', error = 'Zustellung unklar: Der Lauf wurde unterbrochen.', updated_at = now()
				WHERE report_kind = $4 AND report_id = $1::uuid AND rule_id = $2::uuid AND target_key = $3 AND state = 'sending'`, reportID, ruleID, key, kind)
			return err == nil
		}
		return false
	case docdelivery.StateError:
		return next == nil // ohne nächsten Versuch ist Schluss
	}
	return true // sent, unclear, skipped
}

// delivUnclear: Ausgang nicht sicher bekannt (z. B. Druck) – nie von selbst wiederholen.
type delivUnclear string

func (e delivUnclear) Error() string { return string(e) }

func isDelivUnclear(err error) bool {
	var u delivUnclear
	return errors.As(err, &u)
}

func protoRefusalText(err error) string {
	var u delivUnclear
	if errors.As(err, &u) {
		return string(u)
	}
	var r protoRefusal
	if errors.As(err, &r) {
		return string(r)
	}
	return plainErr(err)
}

// deliverTarget führt ein Ziel aus.
func (h *Handler) deliverTarget(ctx context.Context, t protoTrigger, owner *http.Request, p *protocol.Protocol, tg docdelivery.Target) error {
	switch tg.Kind {
	case docdelivery.KindMail:
		if len(tg.Emails) > 0 && !h.protoHasPerm(owner, p, permFormsRelease) {
			return protoRefusal("Die Person, die die Regel angelegt hat, darf nicht an Adressen außerhalb der Benutzerliste senden („Formulare freigeben“). Die Regel ruht.")
		}
		to, err := h.protoRecipients(ctx, tg.Users, tg.Emails)
		if err != nil {
			return err
		}
		return h.sendProtocol(ctx, p, to, "", "Trigger „"+t.Name+"“", "trigger")
	case docdelivery.KindAttachment:
		return h.deliverAttachment(ctx, owner, p)
	case docdelivery.KindDrive:
		return h.deliverDrive(ctx, p, tg)
	case docdelivery.KindPrint:
		return h.deliverPrint(ctx, owner, p, tg)
	}
	return protoRefusal("Unbekanntes Ziel.")
}

// attachWait: so lange nach der Freigabe wartet das Anhang-Ziel auf die Kopie, die das Freigeben selbst ablegt.
const attachWait = 2 * time.Minute

// infraCopyPublished: Die Kopie an der Anlage stammt vom freigegebenen Protokoll (angelegt nach der
// Freigabe), nicht mehr vom Entwurf.
func (h *Handler) infraCopyPublished(ctx context.Context, protocolID string) (bool, error) {
	var ok bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM protocols p JOIN attachments a ON a.id = p.infra_attachment_id
		WHERE p.id = $1::uuid AND p.released_at IS NOT NULL AND a.created_at >= p.released_at)`, protocolID).Scan(&ok)
	return ok, err
}

// deliverAttachment: Das freigegebene Wartungsprotokoll mit Auftrag legt seine Kopie an der Anlage beim
// Freigeben selbst ab (protoPublishReleased); dann ist das Ziel erfüllt und es entsteht keine zweite
// Kopie, auch nicht durch mehrere Regeln. Ohne Auftrag legt die Zustellung die Kopie einmal je
// Protokoll ab und vermerkt sie am Protokoll.
func (h *Handler) deliverAttachment(ctx context.Context, owner *http.Request, p *protocol.Protocol) error {
	// Den Anhang gibt es nur für Wartungsprotokolle (Zeitprotokolle haben kein Ziel an der Anlage).
	if p.Kind != protocol.KindMaintenance {
		return protoRefusal("Den Anhang an der Anlage gibt es nur für Wartungsprotokolle.")
	}
	if p.InfraID == "" {
		return protoRefusal("Das Dokument gehört zu keiner Anlage – nichts angehängt.")
	}
	if !h.hasPermRec(owner, permFormsCreate, "infrastructure", p.InfraID) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf an dieser Anlage nichts anhängen. Die Regel ruht.")
	}
	// Ablage und Prüfung nacheinander: das Freigeben legt seine Kopie unter derselben Sperre ab.
	protoAttachMu.Lock()
	defer protoAttachMu.Unlock()
	cur, err := h.protoStore().Get(ctx, p.ID)
	if err != nil {
		return err
	}
	if cur.InfraAttachmentID != "" {
		ok, err := h.infraCopyPublished(ctx, cur.ID)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	if cur.TaskID != "" {
		// Die Kopie kommt vom Freigeben: kurz nach der Freigabe warten, danach als Fehler melden
		// (Entwurfskopie noch da oder Ablage gescheitert) – mit Wiederholung.
		if cur.ReleasedAt != nil && time.Since(*cur.ReleasedAt) < attachWait {
			return errProtoSending
		}
		return errors.New("Die Kopie des freigegebenen Wartungsprotokolls an der Anlage fehlt noch.")
	}
	name, pdf, err := h.protoStore().PDF(ctx, cur.ID)
	if err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	date := listToday().Format("2006-01-02")
	id, _, err := h.protoWriteAttachment(ctx, "infrastructure", cur.InfraID, "", name, cur.Kind.Label()+" "+cur.Number, getUser(owner).ID, date, pdf)
	if err != nil {
		return err
	}
	tag, err := h.db.Exec(ctx, `UPDATE protocols SET infra_attachment_id = $2::uuid WHERE id = $1::uuid`, cur.ID, id)
	if err != nil || tag.RowsAffected() == 0 {
		h.protoRemoveAttachments(ctx, id)
		if err == nil {
			err = errors.New("Das Protokoll gibt es nicht mehr.")
		}
		return err
	}
	return nil
}
// docDrivePath setzt das Pfadmuster ein; die Werte kommen nur aus dem festen Katalog.
func (h *Handler) docDrivePath(ctx context.Context, p *protocol.Protocol, pattern string) (dir, name string, err error) {
	day := listToday()
	if p.PeriodFrom != nil {
		day = *p.PeriodFrom
	}
	asset := ""
	if p.InfraID != "" {
		_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, p.InfraID).Scan(&asset)
	}
	values := map[string]string{"Art": p.Kind.Label(), "Jahr": day.Format("2006"), "Monat": day.Format("01"), "Anlage": asset, "Nummer": p.Number}
	return docdelivery.Expand(pattern, values, driveSafeName)
}

// docDrive lädt das Laufwerk. Gibt es es nicht mehr, ist das eine Ablehnung; ein Datenbankfehler ist
// dagegen ein Fehler, der sich wiederholen lässt.
func (h *Handler) docDrive(ctx context.Context, id string) (*networkDrive, error) {
	var ok bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM network_drives WHERE id = $1::uuid)`, id).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, protoRefusal("Das Netzlaufwerk gibt es nicht mehr.")
	}
	d, err := h.loadDrive(ctx, id)
	if err != nil {
		return nil, errors.New("Das Netzlaufwerk konnte nicht gelesen werden.")
	}
	return d, nil
}

// docDriveUsable: nur Laufwerke, die der Administrator für Import & Export freigegeben hat (wie der
// Efficio-Export) und die nicht nur lesend eingebunden sind.
func docDriveUsable(d networkDrive) bool { return d.UseImportExport && !d.ReadOnly }

func (h *Handler) deliverDrive(ctx context.Context, p *protocol.Protocol, tg docdelivery.Target) error {
	d, derr := h.docDrive(ctx, tg.Drive)
	if derr != nil {
		return derr
	}
	if !docDriveUsable(*d) {
		return protoRefusal("Das Netzlaufwerk ist nicht für Import & Export freigegeben oder nur lesend.")
	}
	dir, name, err := h.docDrivePath(ctx, p, tg.Pattern)
	if err != nil {
		return protoRefusal(err.Error())
	}
	_, pdf, err := h.protoStore().PDF(ctx, p.ID)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "pdh-zustellung-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	abs := filepath.Join(tmp, "doc.pdf")
	if err := os.WriteFile(abs, pdf, 0o600); err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	_, err = h.labCopyToDrive(ctx, tg.Drive, dir, name, abs)
	return err
}

func (h *Handler) deliverPrint(ctx context.Context, owner *http.Request, p *protocol.Protocol, tg docdelivery.Target) error {
	if !h.protoHasPerm(owner, p, permFormsPrint) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf nicht drucken („Formulare drucken“). Die Regel ruht.")
	}
	if tg.Copies < 1 || tg.Copies > docdelivery.MaxPrintPerRule {
		return protoRefusal("Ungültige Druckmenge.")
	}
	pr, err := h.loadPrinter(ctx, tg.Printer)
	if err != nil || !pr.Enabled || pr.Kind != "network" {
		return protoRefusal("Der festgelegte Drucker ist nicht (mehr) als Netzwerkdrucker eingerichtet.")
	}
	_, pdf, err := h.protoStore().PDF(ctx, p.ID)
	if err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	// ein Druckauftrag mit allen Kopien; ein unklarer Ausgang wird nie wiederholt
	if _, err := sendToNetworkPrinter(ctx, pr.Config, p.Kind.Label()+" "+p.Number, pdf, tg.Copies); err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("druck gescheitert")
		return delivPrintError(err)
	}
	return nil
}

// delivPrintError: Hat der Drucker sicher nichts angenommen (nicht erreicht oder eindeutig abgelehnt), ist es ein Fehler und
// wird wie die anderen wiederholt. Alles andere bleibt unklar: nie von selbst noch einmal drucken.
func delivPrintError(err error) error {
	why := printerErrText("", err)
	var f printerFault
	if errors.As(err, &f) && !f.sent {
		return errors.New("Nicht gedruckt: " + why + ".")
	}
	return delivUnclear("Druck unklar: Der Auftrag ist vielleicht angekommen (" + why + "). Vor einem neuen Versuch am Drucker nachsehen.")
}
