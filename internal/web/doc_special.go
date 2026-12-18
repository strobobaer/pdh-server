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
	if h == nil || h.db == nil {
		return nil
	}
	if h.appSetting(ctx, settingFormsFallbackSpecial, "0") == "1" {
		return nil
	}
	d, rev, err := h.docStore().Effective(ctx, h.db, kind)
	if err != nil {
		if !errors.Is(err, document.ErrNoRelease) {
			componentLog("formulare").Warn().Err(err).Msg("sonderdokument nicht lesbar – eingebauter stand")
		}
		return nil
	}
	def, err := h.docStore().EffectiveDef(ctx, h.db, d, rev)
	if err != nil {
		componentLog("formulare").Warn().Err(err).Msg("sonderdokument nicht auflösbar – eingebauter stand")
		return nil
	}
	return &def
}

// shiftTemplateFor: Vorlage des Schichtplan-PDF und Format laut Dokument (A3 nur, wenn das Dokument es verlangt).
func (h *Handler) shiftTemplateFor(ctx context.Context) (shiftDocTemplate, bool) {
	def := h.specialDef(ctx, document.KindScheduleShift)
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
	if kind == document.KindMailProtocol {
		return document.DefaultMailProtocol()
	}
	return document.DefaultMailGeneral()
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
