package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Einstellungsdialog /c, plattformunabhängiger Teil: Nachrichten der Seite (geprüft), Koppeln, Hinweise und Seite.
// Die Seite läuft per NavigateToString ohne Netzquellen in einer Umgebung ohne erreichbares Ziel (wie die
// Ersatzseite vor der ersten Anmeldung); Text aus der Seite gelangt nur über parseDialogMessage ins Programm.

const (
	maxDialogField   = 200  // Zeichen je Feld
	maxDialogMessage = 4096 // Bytes je Nachricht der Seite
)

// dialogMsg ist eine geprüfte Nachricht der Seite an das Programm.
type dialogMsg struct {
	Tat      string `json:"tat"` // koppeln | ablegen | entfernen | speichern
	Server   string `json:"server"`
	Code     string `json:"code"`
	Name     string `json:"name"`
	NurHaupt bool   `json:"nurHaupt"`
}

var errDialogMsg = errors.New("Nachricht der Seite abgelehnt")

// parseDialogMessage prüft eine Nachricht der Seite: genau ein JSON-Objekt ohne unbekannte Felder, bekannte Aktion,
// je Feld höchstens 200 Zeichen ohne Steuerzeichen, nur die Felder der Aktion. "koppeln" verlangt einen Server
// (https; http nur mit allowHTTP, den Aufrufer ausschließlich als laborBuild übergeben) ohne Pfad und einen Code.
// Der Server kommt bereinigt als Ursprung zurück (Schema://Host[:Port]).
func parseDialogMessage(raw string, allowHTTP bool) (dialogMsg, error) {
	if raw == "" || len(raw) > maxDialogMessage || !utf8.ValidString(raw) {
		return dialogMsg{}, errDialogMsg
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var m dialogMsg
	if err := dec.Decode(&m); err != nil {
		return dialogMsg{}, fmt.Errorf("%w: %v", errDialogMsg, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return dialogMsg{}, fmt.Errorf("%w: mehr als eine Nachricht", errDialogMsg)
	}
	for _, f := range []string{m.Tat, m.Server, m.Code, m.Name} {
		if !plainField(f) {
			return dialogMsg{}, fmt.Errorf("%w: Feld zu lang oder mit Steuerzeichen", errDialogMsg)
		}
	}
	m.Server, m.Code, m.Name = strings.TrimSpace(m.Server), strings.TrimSpace(m.Code), strings.TrimSpace(m.Name)
	switch m.Tat {
	case "koppeln":
		u, err := parseOrigin(m.Server, allowHTTP)
		if err != nil {
			return dialogMsg{}, fmt.Errorf("%w: Server: %v", errDialogMsg, err)
		}
		if p := u.EscapedPath(); p != "" && p != "/" {
			return dialogMsg{}, fmt.Errorf("%w: Serveradresse ohne Pfad erwartet", errDialogMsg)
		}
		m.Server = strings.ToLower(u.Scheme) + "://" + hostKey(u)
		if m.Code == "" {
			return dialogMsg{}, fmt.Errorf("%w: Verteilcode fehlt", errDialogMsg)
		}
	case "speichern", "ablegen", "entfernen":
		if m.Server != "" || m.Code != "" || m.Name != "" || (m.NurHaupt && m.Tat != "speichern") {
			return dialogMsg{}, fmt.Errorf("%w: Felder passen nicht zur Aktion", errDialogMsg)
		}
	default:
		return dialogMsg{}, fmt.Errorf("%w: unbekannte Aktion", errDialogMsg)
	}
	return m, nil
}

// plainField: höchstens maxDialogField Zeichen, keine Steuerzeichen (auch keine Zeilenumbrüche).
func plainField(s string) bool {
	if utf8.RuneCountInString(s) > maxDialogField {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// pairEnv ist alles, was dialogPair braucht (in Tests ersetzbar).
type pairEnv struct {
	cfg     config // bisherige Einstellungen
	secret  string // bisheriges Geheimnis
	osInfo  string
	canSave func() error                        // nil: keine Vorprüfung
	save    func(c config, secret string) error // speichert Einstellungen und Geheimnis
	dial    func(server string) (connector, error)
	now     func() time.Time
}

// dialogPair koppelt aus dem Dialog (geprüfte Nachricht m, Name schon ergänzt). Gekoppelt wird nur, wenn sich das
// Ergebnis speichern lässt (M6). Beim selben Server gehen alte Kennung und altes Geheimnis mit (der Server ersetzt die
// alte Zeile), an einen anderen Server nie. Lehnt der Server ab, weil das Gerät von Hand gesperrt ist (errLocked),
// bleibt alles, wie es war – nichts wird gespeichert und die gespeicherte Kopplung NICHT gelöscht (Ruling I3).
// Zurück kommen die neuen bzw. (bei Fehlern) die bisherigen Einstellungen und das Geheimnis.
func dialogPair(ctx context.Context, e pairEnv, m dialogMsg) (config, string, error) {
	if e.canSave != nil {
		if err := e.canSave(); err != nil {
			return e.cfg, e.secret, fmt.Errorf("%w: %v", errSaveFailed, err)
		}
	}
	c, err := e.dial(m.Server)
	if err != nil {
		return e.cfg, e.secret, err
	}
	prevID, prevSecret := "", ""
	if e.secret != "" && e.cfg.DeviceID != "" && sameServer(e.cfg.Server, m.Server) {
		prevID, prevSecret = e.cfg.DeviceID, e.secret
	}
	pr, err := c.pair(ctx, m.Code, m.Name, e.osInfo, prevID, prevSecret)
	if err != nil {
		return e.cfg, e.secret, err
	}
	if pr.DeviceID == "" || pr.Secret == "" {
		return e.cfg, e.secret, errReply
	}
	now := time.Now
	if e.now != nil {
		now = e.now
	}
	cfg := config{Server: m.Server, DeviceID: pr.DeviceID, Name: m.Name, MainOnly: m.NurHaupt,
		Profile: pr.Profile, PairedAt: now().UTC().Format(time.RFC3339), IdentityUntil: pr.ExpiresAt}
	if err := e.save(cfg, pr.Secret); err != nil {
		return e.cfg, e.secret, fmt.Errorf("%w: %v", errSaveFailed, err)
	}
	return cfg, pr.Secret, nil
}

// pick wählt den Text der Sprache (Deutsch oder Englisch).
func pick(lang, de, en string) string {
	if lang == "de" {
		return de
	}
	return en
}

// dialogPairError: Meldung im Dialog zu einem Fehler beim Koppeln (nie mit Geheimnis: die Fehler des Clients tragen keins).
func dialogPairError(err error, lang string) string {
	state := func(s screenState) string {
		title, line := stateText(s, lang)
		return title + " – " + line
	}
	switch {
	case errors.Is(err, errLocked):
		return state(stateLocked) // „Dieses Gerät wurde gesperrt – Bitte an die IT wenden.“ wie in /s
	case errors.Is(err, errSaveFailed):
		return state(stateSaveFailed)
	case errors.Is(err, errCode):
		return pick(lang, "Verteilcode ungültig oder abgelaufen.", "Distribution code invalid or expired.")
	case errors.Is(err, errFull):
		return pick(lang, "Der Verteilcode ist aufgebraucht – bitte einen neuen im PDH erzeugen.", "The distribution code is used up – please create a new one in PDH.")
	case errors.Is(err, errOutside):
		return state(stateOutside)
	case errors.Is(err, errMirror):
		return pick(lang, "Das PDH ist gerade nur lesend – bitte später erneut koppeln.", "PDH is read-only right now – please pair again later.")
	case errors.Is(err, errOffline):
		return pick(lang, "PDH nicht erreichbar – Adresse und Netz prüfen.", "PDH not reachable – check the address and the network.")
	}
	return pick(lang, "Kopplung nicht möglich: ", "Pairing not possible: ") + err.Error()
}

// removedText: Meldung nach dem Entfernen, je Feld des Ergebnisses ein Satz (M12: nicht aus dem Fehlertext gelesen).
func removedText(r uninstallResult, lang string) string {
	var parts []string
	switch {
	case r.Err != nil:
		parts = append(parts, pick(lang, "Nicht alles ließ sich entfernen:\n", "Not everything could be removed:\n")+r.Err.Error())
	case r.Locked:
		parts = append(parts, pick(lang, "Programmdatei und Anzeigedaten wurden entfernt.", "The program file and display data have been removed."))
	default:
		parts = append(parts, pick(lang, "Der PDH-Bildschirmschoner wurde entfernt.", "The PDH screen saver has been removed."))
	}
	switch {
	case r.Locked:
		parts = append(parts, pick(lang, "Dieses Gerät ist im PDH gesperrt – die Kopplung bleibt gespeichert, bitte an die IT wenden.",
			"This device is locked in PDH – the pairing stays stored, please contact IT."))
	case r.LogoutErr != nil:
		parts = append(parts, pick(lang, "Das Abmelden am PDH gelang nicht – die IT kann das Gerät im PDH entfernen.",
			"Signing off at PDH failed – IT can remove the device in PDH."))
	}
	if r.StillSelected {
		parts = append(parts, pick(lang, "In den Windows-Einstellungen einen anderen Bildschirmschoner wählen.",
			"Choose a different screen saver in the Windows settings."))
	}
	return strings.Join(parts, "\n\n")
}

// pairedLine: Zustandszeile „gekoppelt mit Profil … seit …“.
func pairedLine(c config, paired bool, loadErr error, lang string) string {
	switch {
	case loadErr != nil:
		return pick(lang, "Einstellungen nicht lesbar – bitte neu koppeln", "Settings not readable – please pair again")
	case !paired || c.Server == "":
		return pick(lang, "Nicht gekoppelt", "Not paired")
	case c.Profile == "":
		return pick(lang, "Gekoppelt mit ", "Paired with ") + c.Server
	}
	line := pick(lang, "Gekoppelt mit Profil „"+c.Profile+"“", "Paired with profile “"+c.Profile+"”")
	if t, err := time.Parse(time.RFC3339, c.PairedAt); err == nil {
		t = t.Local()
		line += pick(lang, " seit "+t.Format("02.01.2006"), " since "+t.Format("2006-01-02"))
	}
	return line
}

// saverSetup ist die Auswahl des Bildschirmschoners in Windows – nur gelesen, für Hinweise im Dialog.
type saverSetup struct {
	Selected   string // SCRNSAVE.EXE (Benutzer bzw. Richtlinie)
	IsUs       bool
	ByPolicy   bool // Richtlinie legt den Schoner fest
	SecureOn   bool // „kennwortgeschützt“ (Anmeldeseite bei Reaktivierung) an
	TimeoutSec int
}

// setupHints: Hinweise zur Windows-Auswahl. Das Programm ändert sie nie – es sagt nur, was fehlt.
func setupHints(s saverSetup, lang string) []string {
	var h []string
	if s.ByPolicy {
		h = append(h, pick(lang, "Von der IT festgelegt (Richtlinie für den Bildschirmschoner).",
			"Set by IT (screen saver policy)."))
	}
	switch {
	case !s.IsUs && s.ByPolicy:
		h = append(h, pick(lang, "Die IT hat einen anderen Bildschirmschoner festgelegt – bitte die IT fragen.",
			"IT has set a different screen saver – please ask IT."))
	case !s.IsUs:
		h = append(h, pick(lang, "Windows startet den PDH-Bildschirmschoner noch nicht – im Explorer Rechtsklick → Installieren, oder die IT legt ihn per Richtlinie fest.",
			"Windows does not start the PDH screen saver yet – in Explorer right-click → Install, or IT sets it by policy."))
	case s.TimeoutSec > 0:
		h = append(h, pick(lang, fmt.Sprintf("Startet nach %d min ohne Eingabe.", (s.TimeoutSec+59)/60),
			fmt.Sprintf("Starts after %d min without input.", (s.TimeoutSec+59)/60)))
	}
	if !s.SecureOn {
		h = append(h, pick(lang, "Nach dem Schoner ist der PC nicht gesperrt – bitte die IT fragen.",
			"The PC is not locked after the screen saver – please ask IT."))
	}
	return h
}

// dialogScript läuft in der Dialogseite vor deren eigenem Skript: dieselbe Netzsperre wie in der Anzeige (kein
// WebSocket zu fremden Hosts, kein WebRTC, keine neuen Fenster), aber ohne „Ende bei Eingabe“.
const dialogScript = "(function () {\n" + netLockJS + "})();"

//go:embed pages/einstellungen.html
var dialogPageTemplate string

// dialogState ist der Zustand, den die Seite zeigt (beim Laden eingebettet, danach per PostWebMessageAsJson).
type dialogState struct {
	Lang         string            `json:"lang"`
	Texte        map[string]string `json:"texte"`
	Server       string            `json:"server"`
	Code         string            `json:"code"`
	Name         string            `json:"name"`
	NurHaupt     bool              `json:"nurHaupt"`
	NurHauptIT   bool              `json:"nurHauptIT"` // von der IT festgelegt: nicht änderbar
	Zustand      string            `json:"zustand"`    // „gekoppelt mit Profil … seit …“
	Hinweise     []string          `json:"hinweise"`
	Ablegen      bool              `json:"ablegen"`  // „Für mich ablegen“ anbieten (nur wenn CopySelf)
	Gesperrt     bool              `json:"gesperrt"` // Gerät von Hand gesperrt: kein Koppeln mehr in diesem Lauf
	Beschaeftigt bool              `json:"beschaeftigt"`
	Meldung      string            `json:"meldung"`
	Fehler       bool              `json:"fehler"`
}

// dialogTexts: Beschriftungen der Seite (die Seite setzt sie nur als Text, nie als HTML).
func dialogTexts(lang string) map[string]string {
	t := map[string]string{
		"titel":     pick(lang, "PDH-Bildschirmschoner", "PDH screen saver"),
		"server":    pick(lang, "PDH-Server", "PDH server"),
		"code":      pick(lang, "Verteilcode", "Distribution code"),
		"name":      pick(lang, "Name dieses PCs", "Name of this PC"),
		"nurHaupt":  pick(lang, "Nur auf dem Hauptbildschirm zeigen", "Show on the main screen only"),
		"vonIT":     pick(lang, "von der IT festgelegt", "set by IT"),
		"koppeln":   pick(lang, "Koppeln", "Pair"),
		"ablegen":   pick(lang, "Für mich ablegen", "Place for me"),
		"entfernen": pick(lang, "Entfernen", "Remove"),
		"warten":    pick(lang, "Bitte warten …", "Please wait …"),
	}
	return t
}

// dialogHTML setzt den Zustand in die Seite ein: als JSON in einem Datenblock (json.Marshal maskiert <, > und &,
// der Block kann also nicht vorzeitig enden); Sprache nur "de" oder "en".
func dialogHTML(st dialogState) string {
	lang := "en"
	if st.Lang == "de" {
		lang = "de"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(true)
	if err := enc.Encode(st); err != nil {
		buf.Reset()
		buf.WriteString("{}")
	}
	return strings.NewReplacer("{{LANG}}", lang, "{{ZUSTAND}}", strings.TrimSpace(buf.String())).Replace(dialogPageTemplate)
}
