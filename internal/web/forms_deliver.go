package web

// Ausfüllformulare D9c: Ablage und Versand abgegebener Formulare durch Regeln (gemeinsames Auslöser-Modul D4).
// Bei der Abgabe entsteht ein Ereignis „form_submitted“ (doc_events.form_instance_id). Die Regeln stehen auf
// Verwaltung → Protokolle → Trigger; Ziele sind Netzlaufwerk, Mail und Netzwerkdrucker (der Anhang am Bezug entsteht
// beim Abgeben selbst, siehe forms_fill_pdf.go). Je Formular, Regel und Ziel gibt es höchstens eine Zustellung
// (report_deliveries, report_kind = 'form'); „sending“ und „unclear“ werden nie von selbst wiederholt.
// Die Regel handelt nur mit den Rechten der Person, die sie angelegt hat: forms.admin an der Abteilung des Formulars,
// Sicht auf den Bezug, für Adressen außerhalb der Benutzerliste forms.release, für Druck forms.print.

import (
	"context"
	"errors"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/docdelivery"
	"pdh/internal/modules/document"
)

// eventFormSubmitted: Ereignis „ausgefülltes Formular abgegeben“.
const eventFormSubmitted = "form_submitted"

// formDocKind: Wert von doc_triggers.document_kind für Formularregeln.
const formDocKind = "form"

// formEventInsert vermerkt die Abgabe als Ereignis (in der Transaktion der Abgabe).
func formEventInsert(ctx context.Context, tx pgx.Tx, instanceID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO doc_events (key, event, document_kind, form_instance_id) VALUES ($1, $2, $3, $4::uuid)
		ON CONFLICT (key) DO NOTHING`, "fi:"+instanceID, eventFormSubmitted, formDocKind, instanceID)
	return err
}

// formTriggerMatches: Einschränkung der Regel auf Vorlage, Anlage (mit Unteranlagen, als Bezug) und Abteilung.
func (h *Handler) formTriggerMatches(ctx context.Context, t protoTrigger, ev protoEvent, fi *formInst) (bool, error) {
	if !t.window().Allows(ev.CreatedAt.In(listToday().Location())) {
		return false, nil
	}
	if t.DocID != "" && t.DocID != fi.DocID {
		return false, nil
	}
	if t.InfraID != "" {
		if fi.RefKind != document.RefAsset || fi.RefID == "" {
			return false, nil
		}
		var under bool
		if err := h.db.QueryRow(ctx, `WITH RECURSIVE t AS (SELECT id FROM infrastructure WHERE id = $1::uuid
				UNION ALL SELECT i.id FROM infrastructure i JOIN t ON i.parent_id = t.id)
			SELECT EXISTS (SELECT 1 FROM t WHERE id::text = $2)`, t.InfraID, fi.RefID).Scan(&under); err != nil || !under {
			return false, err
		}
	}
	if t.DeptID == "" {
		return true, nil
	}
	if fi.DeptID == "" {
		return false, nil
	}
	sub, err := h.deptSubtree(ctx, []string{t.DeptID})
	if err != nil {
		return false, err
	}
	for _, d := range sub {
		if d == fi.DeptID {
			return true, nil
		}
	}
	return false, nil
}

// runFormDeliveries führt alle Ziele einer Regel für ein abgegebenes Formular aus.
// finished = für dieses Ereignis ist nichts mehr zu tun.
func (h *Handler) runFormDeliveries(ctx context.Context, t protoTrigger, fi *formInst) (bool, error) {
	if fi == nil || fi.State != fiSubmitted {
		return true, nil // storniert oder weg: nichts mehr zustellen
	}
	targets := decodeTargets(t.Targets)
	if err := docdelivery.ValidateAll(targets); err != nil || len(targets) == 0 {
		h.docRuleError(ctx, t.ID, "Die Ziele der Regel sind ungültig. Die Regel ruht.")
		return true, nil
	}
	skip := func(why string) (bool, error) { return h.skipAllKind(ctx, formDocKind, fi.ID, t, targets, why) }
	owner, ok := h.userRequest(ctx, t.CreatedBy)
	if !ok {
		return skip("Die Person, die die Regel angelegt hat, ist deaktiviert oder gelöscht. Die Regel ruht.")
	}
	if !h.mayTriggerBoth(owner, t.DeptID, t.InfraID) {
		return skip("Die Person, die die Regel angelegt hat, darf sie nicht mehr verwalten. Die Regel ruht.")
	}
	// nur, was die Regel-Person selbst verwalten und sehen dürfte
	if !h.hasPermRec(owner, permFormsAdmin, formInstRef, fi.ID) || !h.hasPermRec(owner, permFormsView, formInstRef, fi.ID) {
		return skip("Die Person, die die Regel angelegt hat, darf dieses Formular nicht zustellen. Die Regel ruht.")
	}
	if fi.RefKind != "" {
		if _, ok := h.formRefResolve(owner, fi.RefKind, fi.RefArt, fi.RefID); !ok {
			return skip("Die Person, die die Regel angelegt hat, darf den Bezug des Formulars nicht sehen. Die Regel ruht.")
		}
	}
	open, attempted := false, false
	firstErr := ""
	for _, tg := range targets {
		if h.protoPaused() {
			return false, nil
		}
		done, tried, msg := h.deliverTracked(ctx, formDocKind, fi.ID, t, tg, func() error { return h.deliverFormTarget(ctx, t, owner, fi, tg) })
		open = open || !done
		attempted = attempted || tried
		if msg != "" && firstErr == "" {
			firstErr = msg
		}
	}
	h.docRuleResult(ctx, t.ID, firstErr, attempted)
	return !open, nil
}

// formPDFData liest das PDF der Instanz.
func (h *Handler) formPDFData(ctx context.Context, id string) ([]byte, error) {
	var pdf []byte
	if err := h.db.QueryRow(ctx, `SELECT pdf_data FROM form_instances WHERE id = $1::uuid AND state = 'submitted'`, id).Scan(&pdf); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, protoRefusal("Das Formular ist nicht (mehr) abgegeben.")
		}
		return nil, err
	}
	if len(pdf) == 0 {
		return nil, errors.New("Das PDF des Formulars fehlt.")
	}
	return pdf, nil
}

// formRuleDocs: die Vorlagen der Ausfüllformulare für die Regelauswahl (nur, was die Person verwenden darf).
func (h *Handler) formRuleDocs(r *http.Request, selected string) []protoOption {
	var out []protoOption
	found := false
	list, err := h.docStore().List(r.Context(), h.db, document.Filter{Kind: string(document.KindFormFill), Limit: 500, NoSlides: true})
	if err == nil {
		for _, doc := range list {
			if h.formsHas(r, permFormsView, doc) {
				out = append(out, protoOption{ID: doc.ID, Name: doc.Number + " " + doc.Name, Selected: doc.ID == selected})
				found = found || doc.ID == selected
			}
		}
	}
	// Eine gespeicherte Vorlage bleibt immer wählbar (Rechteentzug, mehr als 500 Vorlagen, Ladefehler) – sonst stünde die
	// Regel beim Speichern still auf „Alle“.
	if selected != "" && !found && isUUIDString(selected) {
		var label string
		if h.db.QueryRow(r.Context(), `SELECT doc_number || ' ' || name FROM documents WHERE id = $1::uuid`, selected).Scan(&label) != nil {
			label = selected
		}
		out = append(out, protoOption{ID: selected, Name: label + " (" + tr(h.requestLang(r), "nicht mehr verfügbar") + ")", Selected: true})
	}
	return out
}

// formFileName: Dateiname des PDFs („Formular FB-0001 Name 2026-12-19.pdf“).
func formFileName(fi *formInst) string {
	day := time.Now()
	if fi.SubmittedAt != nil {
		day = *fi.SubmittedAt
	}
	return "Formular " + fi.DocNumber + " " + safeFileName(fi.DocName) + " " + day.In(time.Local).Format("2006-01-02") + ".pdf"
}

// deliverFormTarget führt ein Ziel aus.
func (h *Handler) deliverFormTarget(ctx context.Context, t protoTrigger, owner *http.Request, fi *formInst, tg docdelivery.Target) error {
	switch tg.Kind {
	case docdelivery.KindMail:
		if len(tg.Emails) > 0 && !h.hasPermRec(owner, permFormsRelease, formInstRef, fi.ID) {
			return protoRefusal("Die Person, die die Regel angelegt hat, darf nicht an Adressen außerhalb der Benutzerliste senden („Formulare freigeben“). Die Regel ruht.")
		}
		// Benutzer bekommen das Formular nur, wenn sie es selbst sehen dürften (Abteilung des Formulars)
		for _, uid := range tg.Users {
			rr, ok := h.userRequest(ctx, uid)
			if !ok || !h.hasPermRec(rr, permFormsView, formInstRef, fi.ID) {
				return protoRefusal("Ein Empfänger darf dieses Formular nicht sehen oder ist nicht mehr aktiv. Die Regel ruht.")
			}
		}
		to, err := h.protoRecipients(ctx, tg.Users, tg.Emails)
		if err != nil {
			return err
		}
		return h.sendFormMail(ctx, fi, to)
	case docdelivery.KindDrive:
		return h.deliverFormDrive(ctx, owner, fi, tg)
	case docdelivery.KindPrint:
		return h.deliverFormPrint(ctx, owner, fi, tg)
	}
	return protoRefusal("Dieses Ziel gibt es für ausgefüllte Formulare nicht (der Anhang am Bezug entsteht beim Abgeben selbst).")
}

// formDrivePath setzt das Pfadmuster ein: Art = „Ausfüllformular“, Jahr/Monat der Abgabe, Anlage = Bezug (nur Anlagen),
// Nummer = Dokumentnummer und Anfang der Kennung (jedes Formular eine eigene Datei).
func (h *Handler) formDrivePath(fi *formInst, pattern string) (dir, name string, err error) {
	day := time.Now()
	if fi.SubmittedAt != nil {
		day = *fi.SubmittedAt
	}
	day = day.In(time.Local)
	asset := ""
	if fi.RefKind == document.RefAsset {
		asset = fi.RefLabel
	}
	number := fi.DocNumber + "-" + fi.ID // volle Kennung: jedes Formular hat seinen eigenen Dateinamen
	values := map[string]string{"Art": "Ausfüllformular", "Jahr": day.Format("2006"), "Monat": day.Format("01"), "Anlage": asset, "Nummer": number}
	return docdelivery.Expand(pattern, values, driveSafeName)
}

func (h *Handler) deliverFormDrive(ctx context.Context, owner *http.Request, fi *formInst, tg docdelivery.Target) error {
	// Netzlaufwerke als Ziel legt nur fest, wer Netzlaufwerke verwalten darf (buildTargets); das gilt auch jetzt noch
	if !h.canManageRoles(owner) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf Netzlaufwerke nicht mehr als Ziel verwenden. Die Regel ruht.")
	}
	d, derr := h.docDrive(ctx, tg.Drive)
	if derr != nil {
		return derr
	}
	if !docDriveUsable(*d) {
		return protoRefusal("Das Netzlaufwerk ist nicht für Import & Export freigegeben oder nur lesend.")
	}
	dir, name, err := h.formDrivePath(fi, tg.Pattern)
	if err != nil {
		return protoRefusal(err.Error())
	}
	pdf, err := h.formPDFData(ctx, fi.ID)
	if err != nil {
		return err
	}
	// Vorhandenes Ziel: nie überschreiben und nie doppelt ablegen. Dieselbe Datei (gleicher Inhalt) heißt „schon
	// abgelegt“; eine andere Datei unter demselben Namen wird abgelehnt (das Muster braucht {Nummer}).
	if sub, serr := labCleanSubfolder(dir); serr == nil {
		target := filepath.Join(d.Path(), filepath.FromSlash(sub), name)
		if old, rerr := os.ReadFile(target); rerr == nil {
			if sha256Hex(old) == sha256Hex(pdf) {
				return nil
			}
			return protoRefusal("Am Ziel liegt schon eine andere Datei mit diesem Namen. Das Pfadmuster der Regel sollte {Nummer} enthalten.")
		}
	}
	tmp, err := os.MkdirTemp("", "pdh-zustellung-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	abs := filepath.Join(tmp, "form.pdf")
	if err := os.WriteFile(abs, pdf, 0o600); err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	_, err = h.labCopyToDrive(ctx, tg.Drive, dir, name, abs)
	return err
}

func (h *Handler) deliverFormPrint(ctx context.Context, owner *http.Request, fi *formInst, tg docdelivery.Target) error {
	if !h.hasPermRec(owner, permFormsPrint, formInstRef, fi.ID) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf nicht drucken („Formulare drucken“). Die Regel ruht.")
	}
	if tg.Copies < 1 || tg.Copies > docdelivery.MaxPrintPerRule {
		return protoRefusal("Ungültige Druckmenge.")
	}
	pr, err := h.loadPrinter(ctx, tg.Printer)
	if err != nil || !pr.Enabled || pr.Kind != "network" {
		return protoRefusal("Der festgelegte Drucker ist nicht (mehr) als Netzwerkdrucker eingerichtet.")
	}
	pdf, err := h.formPDFData(ctx, fi.ID)
	if err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	if err := sendToNetworkPrinter(ctx, pr.Config, "Formular "+fi.DocNumber, pdf, tg.Copies); err != nil {
		componentLog("formulare").Warn().Err(err).Msg("druck gescheitert")
		return delivUnclear("Druck unklar: Der Auftrag ist vielleicht angekommen (" + plainErr(err) + "). Vor einem neuen Versuch am Drucker nachsehen.")
	}
	return nil
}

// sendFormMail verschickt das PDF des abgegebenen Formulars. Ein sicher gescheiterter Versand lässt sich wiederholen
// (Mailserver nicht erreichbar), ein unklarer nie.
func (h *Handler) sendFormMail(ctx context.Context, fi *formInst, to []string) error {
	if !h.mailConfigured() {
		return protoRefusal("Der Mailversand ist nicht eingerichtet.")
	}
	pdf, err := h.formPDFData(ctx, fi.ID)
	if err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	release, free := protoClaimSend(fi.ID, to)
	if !free {
		return errProtoSending
	}
	defer release()
	c := h.mailSendConfig()
	company := h.company(ctx)
	subject := strings.Join(strings.Fields("Ausgefülltes Formular "+fi.DocNumber+" – "+fi.DocName), " ")
	var b strings.Builder
	b.WriteString("<p>Im Anhang finden Sie das ausgefüllte Formular <b>" + html.EscapeString(fi.DocNumber+" "+fi.DocName) + "</b>")
	if fi.SubmittedAt != nil {
		b.WriteString(", abgegeben von " + html.EscapeString(fi.SubmittedName) + " am " + fi.SubmittedAt.In(time.Local).Format("02.01.2006, 15:04") + " Uhr")
	}
	b.WriteString(".</p>")
	if fi.RefLabel != "" {
		b.WriteString("<p>Bezug: " + html.EscapeString(fi.RefLabel) + "</p>")
	}
	raw, err := protocolMIME(mailFromHeader(c.From, company.Name), to, subject, b.String(), formFileName(fi), pdf)
	if err != nil {
		return err
	}
	if h.protoPaused() {
		return errProtoPaused
	}
	if h.mailViaGraph() {
		err = h.sendRawGraph(ctx, raw)
	} else {
		err = h.sendRawSMTP(mailAddrOnly(c.From), to, raw)
	}
	if err != nil {
		componentLog("formulare").Warn().Err(err).Str("formular", fi.DocNumber).Msg("versand gescheitert")
		if mailUnclear(err) {
			return errProtoUnclear
		}
		return protoRefusal(protoSendFailedPrefix + plainErr(err))
	}
	return nil
}
