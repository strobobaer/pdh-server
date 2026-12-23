package web

import (
	"context"
	"os"
	"time"

	"pdh/internal/core/imaging"
	"pdh/internal/core/messenger"
)

// Firmenlogo im Bot (0.82.377): Das Logo der Installation (Verwaltung → Erscheinungsbild, „App-Logo“) wird als Bild
// gesendet, aber nur bei der Begrüßung: nach erfolgreicher Kopplung und als Antwort auf /start bzw. /hilfe eines noch
// nicht gekoppelten Chats. Nie bei Benachrichtigungen (kein Spam). Schalter: Verwaltung → Messenger „Firmenlogo im Bot
// senden“ (app_settings, Vorgabe an). Das Profilbild des Bots setzt der Betrieb selbst bei @BotFather.
//
// Das Bild wird hochgeladen (sendPhoto, multipart), PDH muss dafür nicht öffentlich erreichbar sein. Es geht immer als
// JPEG auf Weiß (Durchsichtiges würde bei Telegram schwarz) mit höchstens 1280 Pixeln je Seite. Fehlt das Logo oder
// scheitert das Senden, bleibt es beim reinen Text – ohne Fehlermeldung an die Person.

const (
	keyMessengerLogo = "messenger.send_logo"
	msgrLogoEdge     = 1280
	msgrLogoMaxFile  = 2 << 20 // wie der Hochlade-Grenzwert des Logos (validateLogo)
)

// msgrLogoJPEG liest die Logo-Datei und macht daraus ein JPEG für den Bot. nil: keine Datei oder nicht lesbar.
func msgrLogoJPEG(path string) []byte {
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > msgrLogoMaxFile {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out, _, err := imaging.Upright(data, msgrLogoEdge)
	if err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// msgrLogoOn: ist „Firmenlogo im Bot senden“ eingeschaltet? Vorgabe an.
func (h *Handler) msgrLogoOn(ctx context.Context) bool {
	if h.db == nil {
		return true
	}
	return h.appSetting(ctx, keyMessengerLogo, "1") != "0"
}

// msgrSendLogo sendet das Firmenlogo an den Chat – still, nie mit Fehler: ohne Schalter, Logo oder Bildfähigkeit des
// Anbieters oder bei einem Sendefehler passiert nichts, der Text danach geht trotzdem raus.
func (h *Handler) msgrSendLogo(ctx context.Context, ch messenger.Channel, chat string) {
	ps, ok := ch.(messenger.PhotoSender)
	if !ok || !h.msgrLogoOn(ctx) {
		return
	}
	jpg := msgrLogoJPEG(h.branding().appFile)
	if jpg == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := ps.SendPhoto(sctx, chat, jpg); err != nil {
		componentLog("messenger").Debug().Msg("messenger: logo nicht zugestellt")
	}
}
