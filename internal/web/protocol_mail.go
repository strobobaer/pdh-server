package web

// Versand eines freigegebenen Protokolls als PDF-Anhang über die vorhandenen Wege
// (Microsoft 365 oder SMTP). Der Versand wird vor der Mail vermerkt.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"mime"
	"mime/multipart"
	"net/mail"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const protoMaxRecipients = 50

// protoRecipients: Adressen aus gewählten Benutzern und frei eingegebenen Adressen.
func (h *Handler) protoRecipients(ctx context.Context, userIDs []string, addresses []string) ([]string, error) {
	var out []string
	add := func(a string) {
		if a != "" && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, a) }) {
			out = append(out, a)
		}
	}
	var ids []string
	for _, id := range userIDs {
		if isUUIDString(id) {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		rows, err := h.db.Query(ctx, `SELECT COALESCE(email, ''), TRIM(first_name || ' ' || last_name) FROM users
			WHERE id = ANY($1::uuid[]) AND active AND NOT is_system_user`, ids)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var email, name string
			if err := rows.Scan(&email, &name); err != nil {
				return nil, err
			}
			a, err := mail.ParseAddress(email)
			if err != nil || !strings.Contains(a.Address, "@") {
				return nil, protoRefusal("Für " + name + " ist keine Mail-Adresse hinterlegt.")
			}
			add(a.Address)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for _, part := range addresses {
		for _, s := range strings.FieldsFunc(part, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\r' || r == '\t' }) {
			a, err := mail.ParseAddress(s)
			if err != nil || !strings.Contains(a.Address, "@") {
				return nil, protoRefusal("Ungültige Mail-Adresse: " + s)
			}
			add(a.Address)
		}
	}
	switch {
	case len(out) == 0:
		return nil, protoRefusal("Bitte mindestens einen Empfänger wählen.")
	case len(out) > protoMaxRecipients:
		return nil, protoRefusal(fmt.Sprintf("Höchstens %d Empfänger je Versand.", protoMaxRecipients))
	}
	return out, nil
}

// protocolMIME baut die Mail mit dem PDF im Anhang. Bilder der Signatur stehen mit dem Text in einem eigenen Teil (multipart/related).
func protocolMIME(from string, to []string, subject, body, filename string, pdf []byte, imgs ...mailImage) ([]byte, error) {
	var msg bytes.Buffer
	mw := multipart.NewWriter(&msg)
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n",
		from, strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), mw.Boundary())
	part := func(header textproto.MIMEHeader, data []byte) error {
		header.Set("Content-Transfer-Encoding", "base64")
		w, err := mw.CreatePart(header)
		if err != nil {
			return err
		}
		enc := base64.StdEncoding.EncodeToString(data)
		for len(enc) > 76 {
			if _, err := w.Write([]byte(enc[:76] + "\r\n")); err != nil {
				return err
			}
			enc = enc[76:]
		}
		_, err = w.Write([]byte(enc + "\r\n"))
		return err
	}
	if len(imgs) > 0 {
		contentType, data, err := mailRelated(body, imgs)
		if err != nil {
			return nil, err
		}
		w, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {contentType}})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(data); err != nil {
			return nil, err
		}
	} else if err := part(textproto.MIMEHeader{"Content-Type": {"text/html; charset=utf-8"}}, []byte(body)); err != nil {
		return nil, err
	}
	if err := part(textproto.MIMEHeader{
		"Content-Type":        {mime.FormatMediaType("application/pdf", map[string]string{"name": filename})},
		"Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": filename})},
	}, pdf); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return msg.Bytes(), nil
}

// protoSendingNow: Fassung|Empfänger, an die dieser Prozess gerade verschickt.
var (
	protoSendingMu  sync.Mutex
	protoSendingNow = map[string]bool{}
)

// protoClaimSend belegt alle Empfänger auf einmal oder keinen.
func protoClaimSend(protocolID string, to []string) (release func(), free bool) {
	protoSendingMu.Lock()
	defer protoSendingMu.Unlock()
	keys := make([]string, len(to))
	for i, addr := range to {
		keys[i] = protocolID + "|" + strings.ToLower(addr)
		if protoSendingNow[keys[i]] {
			return nil, false
		}
	}
	for _, k := range keys {
		protoSendingNow[k] = true
	}
	return func() {
		protoSendingMu.Lock()
		defer protoSendingMu.Unlock()
		for _, k := range keys {
			delete(protoSendingNow, k)
		}
	}, true
}

// sendProtocol verschickt das freigegebene PDF. by/byName: auslösende Person (leer =
// Regel), origin „manual“ oder „trigger“.
func (h *Handler) sendProtocol(ctx context.Context, p *protocol.Protocol, to []string, by, byName, origin string) error {
	if p.State == protocol.StateDraft {
		return protoRefusal("Verschickt werden nur freigegebene Protokolle.")
	}
	if !h.mailConfigured() {
		return protoRefusal("Der Mailversand ist nicht eingerichtet.")
	}
	name, pdf, err := h.protoStore().PDF(ctx, p.ID)
	if err != nil {
		return err
	}
	// Regeln verschicken nicht am Spiegel und nicht in der Wartung
	if origin == "trigger" && h.protoPaused() {
		return errProtoPaused
	}
	// solange dieser Prozess verschickt, zählt das auch über die Frist der Datenbank hinaus
	release, free := protoClaimSend(p.ID, to)
	if !free {
		return errProtoSending
	}
	defer release()
	sendID, to, err := h.protoStore().StartSend(ctx, p.ID, by, byName, origin, to)
	if errors.Is(err, protocol.ErrSendRunning) {
		return errProtoSending
	}
	if errors.Is(err, protocol.ErrSendBroken) {
		return errProtoUnclear
	}
	if err != nil {
		return err
	}
	if sendID == "" {
		return nil // alle Empfänger haben die Mail schon
	}
	c := h.mailSendConfig()
	company := h.company(ctx)
	// Betreff, Text, Fußzeile und Absendername aus dem Mail-Dokument (ohne Dokument oder im Rückfall wie bisher)
	subject, text := legacyProtocolMail(p)
	spec := document.DefaultMailProtocol()
	if def := h.specialDef(ctx, document.KindMailProtocol); def != nil && def.Mail != nil {
		spec = *def.Mail
		subject, text = document.RenderMail(spec, protocolMailVars(p, company.Name))
	}
	var imgs []mailImage
	if spec.Footer {
		var footer template.HTML
		footer, imgs = h.mailFooterOf(ctx, h.mailSpecFor(ctx, document.KindMailGeneral), by)
		text = mailAppendFooter(text, footer)
	}
	fromHdr := c.From
	if spec.Sender {
		fromHdr = mailFromHeader(c.From, company.Name)
	}
	raw, err := protocolMIME(fromHdr, to, subject, text, name, pdf, imgs...)
	// direkt vor dem Transport noch einmal: inzwischen Spiegel oder Wartung?
	if origin == "trigger" && h.protoPaused() {
		if ferr := h.protoStore().CancelSend(context.WithoutCancel(ctx), sendID); ferr != nil {
			componentLog("protokolle").Warn().Err(ferr).Str("protokoll", p.Number).Msg("versandvermerk nicht zurückgenommen")
		}
		return errProtoPaused
	}
	if err == nil {
		if h.mailViaGraph() {
			err = h.sendRawGraph(ctx, raw)
		} else {
			err = h.sendRawSMTP(mailAddrOnly(c.From), to, raw)
		}
	}
	state, msg := protocol.SendSent, ""
	if err != nil {
		state, msg = protocol.SendError, plainErr(err)
		if mailUnclear(err) {
			state = protocol.SendUnclear
		}
		componentLog("protokolle").Warn().Err(err).Str("protokoll", p.Number).Msg("versand gescheitert")
	}
	// Ergebnis festhalten, auch wenn die Anfrage inzwischen abgebrochen wurde
	if ferr := h.protoStore().FinishSend(context.WithoutCancel(ctx), sendID, state, msg); ferr != nil {
		componentLog("protokolle").Error().Err(ferr).Str("protokoll", p.Number).Msg("versandergebnis nicht gespeichert")
	}
	switch state {
	case protocol.SendUnclear:
		return errProtoUnclear
	case protocol.SendError:
		return protoRefusal(protoSendFailedPrefix + msg)
	}
	return nil
}

// protoSendFailedPrefix: Anfang der Meldung, wenn der Mailserver nicht erreichbar war oder die Mail
// abgewiesen hat. Die Zustellung durch Regeln erkennt daran einen Fehler, der sich wiederholen lässt.
const protoSendFailedPrefix = "Versand gescheitert: "

const (
	errProtoSending = protoRefusal("An diese Empfänger wird gerade verschickt. Bitte kurz warten.")
	errProtoUnclear = protoRefusal("Versand unklar: Die Mail ist vielleicht angekommen. Vor einem neuen Versuch beim Empfänger nachfragen.")
	errProtoPaused  = protoRefusal("Spiegel oder Wartung: Regeln verschicken gerade nicht.")
)

func releaseText(p *protocol.Protocol) string {
	if p.ReleasedAt == nil {
		return ""
	}
	return "Freigegeben von " + p.ReleasedName + " am " + p.ReleasedAt.In(time.Local).Format("02.01.2006, 15:04") + " Uhr."
}
