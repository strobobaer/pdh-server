package extsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"pdh/pkg/database"
)

// Eingangsbestätigung (0.82.337): Legt der Abgleich eine Störmeldung oder ein Ticket NEU an,
// kann er zusätzlich genau einen Kommentar mit einem frei eingegebenen Text daran anlegen.
// Die Angaben stehen am Profil (sync_profiles.ack_reply). Der Kommentar entsteht nur beim
// Anlegen im laufenden Lauf – nie bei Aktualisierung, rückwirkend angelegten Meldungen,
// „Auf alle bisherigen Importe anwenden“ oder im Probelauf.

// AckMaxLen: längster Text der Eingangsbestätigung (Zeichen).
const AckMaxLen = 2000

// actionAck: Verlaufseintrag, der den Kommentar als Eingangsbestätigung kennzeichnet. Er
// verhindert zugleich, dass bei einer Wiederholung ein zweiter Kommentar entsteht.
const actionAck = "sync_ack"

// noteAckAdded steht im Verlauf des Vorgangs.
const noteAckAdded = "Eingangsbestätigung automatisch als Kommentar angelegt"

// AckReply sind die Angaben des Blocks „Eingangsbestätigung“ im Schritt „Rückmeldung“.
type AckReply struct {
	Enabled bool   `json:"enabled"`
	Text    string `json:"text,omitempty"`
}

// Active: eingeschaltet und mit Text.
func (a *AckReply) Active() bool { return a != nil && a.Enabled && strings.TrimSpace(a.Text) != "" }

// Copy liefert eine Kopie (nil bleibt nil).
func (a *AckReply) Copy() *AckReply {
	if a == nil {
		return nil
	}
	c := *a
	return &c
}

// Normalized: Zeilenenden vereinheitlicht, Text ohne Leerraum am Rand. nil bleibt nil.
func (a *AckReply) Normalized() *AckReply {
	if a == nil {
		return nil
	}
	n := *a
	t := strings.ReplaceAll(n.Text, "\r\n", "\n")
	n.Text = strings.TrimSpace(strings.ReplaceAll(t, "\r", "\n"))
	return &n
}

// ErrAckNoText: eingeschaltet ohne Text.
var ErrAckNoText = errors.New("Eingangsbestätigung: Bitte einen Text eingeben, solange sie eingeschaltet ist")

// ErrAckTooLong: Text zu lang.
var ErrAckTooLong = fmt.Errorf("Eingangsbestätigung: Der Text darf höchstens %d Zeichen lang sein", AckMaxLen)

// Validate prüft die Angaben (nach Normalized). Ausgeschaltet darf der Text leer sein.
func (a *AckReply) Validate() error {
	if a == nil {
		return nil
	}
	n := a.Normalized()
	if utf8.RuneCountInString(n.Text) > AckMaxLen {
		return ErrAckTooLong
	}
	if strings.ContainsRune(n.Text, 0) {
		return errors.New("Eingangsbestätigung: Der Text enthält ungültige Zeichen")
	}
	if n.Enabled && n.Text == "" {
		return ErrAckNoText
	}
	return nil
}

// ExpandAckText ersetzt {nummer} (Nummer der Meldung im Fremdsystem) und {titel}. {pdh_nummer} (PDH-Nummer des
// Vorgangs, z. B. ST-0012) bleibt hier stehen – sendAck setzt sie über ExpandAckTextFull ein. Unbekannte Platzhalter
// bleiben stehen. Die Ersetzung läuft in einem Durchgang: ein Titel, der selbst wie ein
// Platzhalter aussieht, wird nicht nochmals ersetzt. Das Ergebnis ist reiner Text.
func ExpandAckText(text, number, title string) string {
	return ExpandAckTextFull(text, number, title, "{pdh_nummer}")
}

// ExpandAckTextFull wie ExpandAckText, zusätzlich {pdh_nummer} = fortlaufende PDH-Nummer des angelegten
// Vorgangs („ST-0012“, „TK-0007“). Ist sie nicht bekannt (leer), entfällt der Platzhalter ersatzlos.
func ExpandAckTextFull(text, number, title, pdhNumber string) string {
	return strings.NewReplacer("{nummer}", number, "{titel}", title, "{pdh_nummer}", pdhNumber).Replace(text)
}

func marshalAckReply(a *AckReply) ([]byte, error) {
	if a == nil {
		return nil, nil
	}
	return json.Marshal(a.Normalized())
}

func parseAckReply(b []byte) (*AckReply, error) {
	if len(b) == 0 || string(b) == "null" {
		return nil, nil
	}
	var a AckReply
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("eingangsbestätigung: %w", err)
	}
	return a.Normalized(), nil
}

// ackReportable: Kommentare dieses Profils gehen ins Fremdsystem hinaus (Kommentartabelle
// vollständig, nicht „nur lesen“, ein einziger Schlüsselwert) – dieselben Bedingungen wie
// beim Hinausschreiben (Outbound.comment).
func (p *Profile) ackReportable() bool {
	ct := p.EffectiveCommentTable()
	return ct != nil && ct.Table != "" && ct.FKColumn != "" && ct.TextColumn != "" && len(p.KeyColumns) == 1
}

// sendAck legt nach dem Anlegen einer Meldung die Eingangsbestätigung an (nur Störmeldung
// und Ticket, nur im laufenden Lauf – Probelauf und „Auf alle bisherigen Importe anwenden“
// kommen nie hierher; rückwirkende Meldungen ruft die Stelle nicht auf). Ein Fehler hält
// die Zeile nicht an: er steht als Hinweis im Lauf, der Vorgang ist schon angebunden.
// Geht der Kommentar ins Fremdsystem, stellt der Lauf ihn dafür in die Warteliste; der
// Verfasser dort ist „PDH“, deshalb kommt er nicht als Fremdkommentar zurück.
func (r *inboundRun) sendAck(ctx context.Context, c candidate, link *Link, id string, vals map[string]string) {
	if r.opt.Dry || r.retro != nil || !r.p.AckReply.Active() {
		return
	}
	if r.curTarget != RefFault && r.curTarget != RefTicket {
		return
	}
	at, ok := r.target.(ackTarget)
	if !ok {
		return
	}
	pdhNr := ""
	if np, ok := r.target.(interface {
		PDHNumber(ctx context.Context, id string) string
	}); ok {
		pdhNr = np.PDHNumber(ctx, id)
	}
	text := ExpandAckTextFull(r.p.AckReply.Text, strings.Join(c.keyVals, ", "), vals["title"], pdhNr)
	added, err := at.AddAck(ctx, id, text, r.in.SystemUser)
	if err != nil {
		r.hint("ack", "Eingangsbestätigung nicht angelegt: "+database.UserError(err).Error())
		return
	}
	if !added || !r.p.ackReportable() {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := r.in.Store.Enqueue(ctx, link.ID, KindComment, CommentPayload{Text: &text, CreatedAt: &now, Author: commentOwnAuthor}); err != nil {
		r.hint("ack", "Eingangsbestätigung nicht ins Fremdsystem eingereiht: "+database.UserError(err).Error())
	}
}

// ackTarget ist ein Ziel, das einen Eingangsbestätigungs-Kommentar anlegen kann (Ticket,
// Störmeldung).
type ackTarget interface {
	// AddAck legt den Kommentar an (Verfasser: Systembenutzer, ohne Benachrichtigung,
	// ohne Wartelisteneintrag) und schreibt den Verlaufseintrag actionAck. Gibt es für den
	// Vorgang schon einen, geschieht nichts (added false). text ist der fertig ersetzte Text.
	AddAck(ctx context.Context, id, text, systemUser string) (added bool, err error)
}
