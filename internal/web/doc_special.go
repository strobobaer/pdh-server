package web

// D7: Schichtplan-PDF und Mailtexte aus dem Dokumentenmodell. Ohne freigegebenes Dokument, mit
// Datenbankfehler oder bei eingeschaltetem Rückfall gilt genau der Stand vor D7.

import (
	"context"
	"errors"
	"html"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// settingFormsFallbackSpecial: "1" = Schichtplan-PDF und Mails nehmen wieder die fest eingebauten Texte und Kopfzeilen.
const settingFormsFallbackSpecial = "forms.fallback.special"

// specialDef: die freigegebene Definition des Firmenstandard-Dokuments einer Sonderart, nil bei Rückfall oder Fehler.
func (h *Handler) specialDef(ctx context.Context, kind document.Kind) *document.Definition {
	def, err := h.specialDefErr(ctx, kind)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("sonderdokument nicht lesbar – eingebauter stand")
	}
	return def
}

// specialDefErr: wie specialDef, meldet aber, wenn das Dokument nicht lesbar ist. nil ohne Fehler: Rückfall oder nichts freigegeben.
func (h *Handler) specialDefErr(ctx context.Context, kind document.Kind) (*document.Definition, error) {
	if h == nil || h.db == nil {
		return nil, nil
	}
	if h.appSetting(ctx, settingFormsFallbackSpecial, "0") == "1" {
		return nil, nil
	}
	d, rev, err := h.docStore().Effective(ctx, h.db, kind)
	if errors.Is(err, document.ErrNoRelease) || errors.Is(err, document.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	def, err := h.docStore().EffectiveDef(ctx, h.db, d, rev)
	if err != nil {
		return nil, err
	}
	return &def, nil
}

// shiftTemplateFor: Vorlage des Schichtplan-PDF und Format laut Dokument (A3 nur, wenn das Dokument es verlangt).
func (h *Handler) shiftTemplateFor(ctx context.Context) (shiftDocTemplate, bool) {
	return shiftTemplateOf(h.specialDef(ctx, document.KindScheduleShift))
}

// shiftTemplateOf: dasselbe zu einer schon geladenen Definition (nil = eingebauter Stand).
func shiftTemplateOf(def *document.Definition) (shiftDocTemplate, bool) {
	if def == nil || def.Plan == nil {
		return shiftDocTemplateDefault, false
	}
	return shiftDocTemplateFromPlan(*def.Plan), def.Format.Size == "A3"
}

// mailSpecFor: Text und Schalter einer Mail-Art; ohne Dokument die Vorgabe (= Stand vor D7).
func (h *Handler) mailSpecFor(ctx context.Context, kind document.Kind) document.MailSpec {
	if def := h.specialDef(ctx, kind); def != nil && def.Mail != nil {
		return *def.Mail
	}
	return document.DefaultMailSpec(kind)
}

// textMailSpec: die Vorlage einer Mail-Art mit eigenem Text und ob sie von der mitgelieferten abweicht. Nur bei einer
// Abweichung ersetzt das Dokument den eingebauten (übersetzten) Text; sonst bleibt der Versand byteweise wie zuvor.
func (h *Handler) textMailSpec(ctx context.Context, kind document.Kind) (document.MailSpec, bool) {
	spec := h.mailSpecFor(ctx, kind)
	return spec, !spec.Equal(document.DefaultMailSpec(kind))
}

// sendMailSpec verschickt eine Mail einer Art mit eigenem Text: Fußzeile und Firmenname als Absender nur, wenn die Vorlage
// der Art und die allgemeine Vorlage („Absender und Fußzeile“) sie erlauben.
func (h *Handler) sendMailSpec(spec document.MailSpec, to []string, subject, body, actorID string) error {
	ctx := context.Background()
	var imgs []mailImage
	if spec.Footer {
		if general := h.mailSpecFor(ctx, document.KindMailGeneral); general.Footer {
			footer, list := h.mailFooterOf(ctx, general, actorID)
			body, imgs = mailAppendFooter(body, footer), list
		}
	}
	return h.sendMailMessage(to, "", spec.Sender, subject, body, imgs...)
}

// protocolMailVars: die Werte der Variablen der Protokoll-Mail.
func protocolMailVars(p *protocol.Protocol, company string) map[string]string {
	return map[string]string{
		"Art": p.Kind.Label(), "Nummer": p.Number, "Titel": p.Title,
		"Freigabe": releaseText(p), "Firma": company,
	}
}

// legacyProtocolMail: Betreff und Text der Protokoll-Mail, wie sie bis D7 fest eingebaut waren
// (Rückfall und Gleichheitsnachweis).
func legacyProtocolMail(p *protocol.Protocol) (subject, text string) {
	subject = p.Kind.Label() + " " + p.Number + " · " + p.Title
	text = "<p>Guten Tag,</p><p>im Anhang: " + html.EscapeString(p.Kind.Label()+" "+p.Number+" „"+p.Title+"“") + ".</p><p>" +
		html.EscapeString(releaseText(p)) + "</p>"
	return subject, text
}
