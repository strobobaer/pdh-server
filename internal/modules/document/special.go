package document

// Dokumentarten ohne Protokoll-Zeichner (Dokumenten-Designer D7): der Schichtplan mit dem Sonderobjekt „Planraster“
// und die Mail-Vorlagen. Beide haben ihren Inhalt in eigenen Feldern der Definition (Plan, Mail); Kopf, Fuß und
// Master sind wie bei jedem Dokument.

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"

	"pdh/internal/modules/protocol"
)

// Dokumentarten (Namensraum wie KindProtocolMaintenance).
const (
	KindScheduleShift = Kind("schedule.shift") // Schichtplan als PDF (A4 oder A3, quer)
	KindMailProtocol  = Kind("mail.protocol")  // Mail zum Versand eines Protokolls
	KindMailGeneral   = Kind("mail.general")   // Absendername und Fußzeile aller Mails
	KindMailNotify    = Kind("mail.notify")    // Statusmeldungen per Mail (Erinnerungen, Fälligkeiten, Alarme, Zuweisungen)
	KindMailReset     = Kind("mail.reset")     // Link zum Zurücksetzen des Passworts
	KindMailTest      = Kind("mail.test")      // Testmail aus dem Benutzerstamm
)

// IsMailText: Mail-Art mit eigenem Betreff und Text (alle außer „Absender und Fußzeile“).
func IsMailText(k Kind) bool {
	info, ok := Info(k)
	return ok && info.Class == ClassMail && k != KindMailGeneral
}

// Klassen der Arten: wie die Ausgabe entsteht.
const (
	ClassProtocol = "protocol"
	ClassShift    = "shift"
	ClassMail     = "mail"
)

// IsSpecial: Schichtplan oder Mail (D7). Folien, Etiketten und Protokolle sind es nicht.
func IsSpecial(k Kind) bool {
	info, ok := Info(k)
	return ok && (info.Class == ClassShift || info.Class == ClassMail)
}

// ElPlanGrid: Sonderobjekt „Planraster“ (Raster der Schichten und Dienste wie im Planer). Es steht genau einmal im
// Inhalt der ersten Seite; Größe und Lage bestimmt der Zeichner (er füllt die Seite).
const ElPlanGrid = "plangrid"

// FormatA4Landscape und FormatA3Landscape: Querformate (Millimeter).
var (
	FormatA4Landscape = Format{Size: "A4", Orientation: "L", W: 297, H: 210}
	FormatA3Landscape = Format{Size: "A3", Orientation: "L", W: 420, H: 297}
)

// Legendeneinträge des Schichtplans in fester Reihenfolge.
const (
	LegendUnder    = "under"    // Mindestbesetzung unterschritten
	LegendVacation = "vacation" // Urlaub
	LegendExternal = "external" // extern = ohne Benutzerkonto (nur, wenn es solche Einträge gibt)
	LegendPending  = "pending"  // ? = beantragt (nur, wenn es solche Einträge gibt)
	LegendDraft    = "draft"    // * = Entwurf (nur, wenn es solche Einträge gibt)
)

// LegendKeys: alle möglichen Legendeneinträge.
var LegendKeys = []string{LegendUnder, LegendVacation, LegendExternal, LegendPending, LegendDraft}

// PlanSpec: Einstellungen des Sonderobjekts „Planraster“ und der Seitenteile des Schichtplans. Das Raster selbst zeichnet
// der vorhandene Rasterzeichner; die Vorlage bestimmt, was um das Raster steht.
type PlanSpec struct {
	Title       string   `json:"title,omitempty"` // leer = „Schichtplan“ (übersetzt)
	Logo        bool     `json:"logo"`
	Company     bool     `json:"company"`
	Address     bool     `json:"address"`
	Stand       bool     `json:"stand"`       // „Stand: Datum · Person“
	Filters     bool     `json:"filters"`     // Gruppe, Plan, Schichtmodell in der Infozeile
	Responsible bool     `json:"responsible"` // Verantwortliche über der Tabelle
	Legal       bool     `json:"legal"`       // Pflichtangaben im Fuß
	PageNumbers bool     `json:"page_numbers"`
	Legend      []string `json:"legend"`
}

// DefaultPlanSpec: alles, was der Schichtplan vor D7 zeigte.
func DefaultPlanSpec() PlanSpec {
	return PlanSpec{Logo: true, Company: true, Address: true, Stand: true, Filters: true, Responsible: true, Legal: true,
		PageNumbers: true, Legend: append([]string(nil), LegendKeys...)}
}

// DefaultShiftDefinition: die mitgelieferte Revision des Schichtplans.
func DefaultShiftDefinition() Definition {
	spec := DefaultPlanSpec()
	return Definition{Schema: 1, Format: FormatA4Landscape, Outputs: []string{"pdf"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Margin: 10, Header: []protocol.Element{}, Footer: []protocol.Element{}}},
		Pages:   []Page{{Master: standardMaster, Body: []protocol.Element{{Type: ElPlanGrid, W: 277, H: 100}}}},
		Plan:    &spec}
}

// MailSpec: Betreff und Text einer Mail mit Variablen in {Klammern}. Jeder Absatz wird zu einem <p>; die Werte der
// Variablen werden als Text maskiert. Footer hängt die Firmenfußzeile (Ansprechpartner, Anschrift, Pflichtangaben) an,
// Sender setzt die Firma als Absendernamen (nur SMTP; bei Microsoft 365 bestimmt das Postfach den Namen).
type MailSpec struct {
	Subject    string   `json:"subject,omitempty"`
	Paragraphs []string `json:"paragraphs,omitempty"`
	Footer     bool     `json:"footer"`
	Sender     bool     `json:"sender"`
	// Signature: eigene Signatur aus Bausteinen (nur „Absender und Fußzeile“, signature.go); nil = automatische Fußzeile.
	Signature *SignatureSpec `json:"signature,omitempty"`
}

// Variablen der Mail-Vorlagen.
var mailProtocolVars = map[string]string{
	"Art": "Art des Protokolls", "Nummer": "Nummer mit Fassung", "Titel": "Titel des Protokolls",
	"Freigabe": "Freigabevermerk (Wer, wann)", "Firma": "Firmenname",
}

// DefaultMailProtocol: der Versandtext der Protokolle vor D7.
func DefaultMailProtocol() MailSpec {
	return MailSpec{Subject: "{Art} {Nummer} · {Titel}",
		Paragraphs: []string{"Guten Tag,", "im Anhang: {Art} {Nummer} „{Titel}“.", "{Freigabe}"}, Footer: true, Sender: true}
}

// DefaultMailGeneral: Absendername und Fußzeile aller übrigen Mails wie vor D7.
func DefaultMailGeneral() MailSpec { return MailSpec{Footer: true, Sender: true} }

// Hinweis am Ende jeder Statusmeldung (wie vor der Gestaltbarkeit fest eingebaut).
const NotifyHint = "Automatische Statusmeldung. Abschalten: im PDH unter Mein Konto → Übersicht → „Statusmeldungen auch per E-Mail“."

// DefaultMailNotify: Betreff und Text der Statusmeldungen wie bisher. „Meldung“ trägt die Zeilen der Meldung samt
// Fettschrift und Link „Im PDH öffnen“.
func DefaultMailNotify() MailSpec {
	return MailSpec{Subject: "{BetreffApp}", Paragraphs: []string{"{Meldung}", NotifyHint}, Footer: true, Sender: true}
}

// DefaultMailReset: der Text der Mail zum Zurücksetzen des Passworts wie bisher (deutsch; ohne Anpassung nimmt das PDH
// die übersetzten Texte der Sprache der Person).
func DefaultMailReset() MailSpec {
	return MailSpec{Subject: "{App} – Passwort zurücksetzen", Paragraphs: []string{
		"Hallo {Name},",
		"für dein Konto bei {App} wurde ein neues Passwort angefordert. Über den Link vergibst du ein neues Passwort. Er gilt eine Stunde und nur einmal.",
		"{Knopf}",
		"Funktioniert der Knopf nicht, kopiere diese Adresse in den Browser: {Link}",
		"Du hast nichts angefordert? Dann ignoriere diese E-Mail – dein Passwort bleibt unverändert."}, Footer: true, Sender: true}
}

// DefaultMailTest: die Testmail aus dem Benutzerstamm wie bisher.
func DefaultMailTest() MailSpec {
	return MailSpec{Subject: "{App} – Testmail", Paragraphs: []string{"Hallo {Name},",
		"dies ist eine Testmail aus {App}. Der E-Mail-Versand an diese Adresse funktioniert.", "Gesendet am {Zeit} von {Von}."}, Footer: true, Sender: true}
}

// DefaultMailSpec: die mitgelieferte Mail-Vorlage einer Art.
func DefaultMailSpec(k Kind) MailSpec {
	switch k {
	case KindMailProtocol:
		return DefaultMailProtocol()
	case KindMailNotify:
		return DefaultMailNotify()
	case KindMailReset:
		return DefaultMailReset()
	case KindMailTest:
		return DefaultMailTest()
	}
	return DefaultMailGeneral()
}

// Equal: gleicher Betreff, gleiche Absätze und Schalter.
func (s MailSpec) Equal(o MailSpec) bool {
	return s.Subject == o.Subject && s.Footer == o.Footer && s.Sender == o.Sender && slices.Equal(s.Paragraphs, o.Paragraphs) &&
		s.Signature.equal(o.Signature)
}

// mailRawVars: Variablen, deren Wert fertiges (vom PDH maskiertes) HTML ist. Sie stehen nur allein in einem Absatz.
var mailRawVars = map[string]bool{"Meldung": true, "Knopf": true}

var mailVarRe = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9_]*)\}`)

// ExpandMail setzt die Variablen ein (ein Durchgang; Werte werden nicht erneut ausgewertet). Unbekannte Namen ergeben leeren Text.
func ExpandMail(text string, vars map[string]string) string {
	return mailVarRe.ReplaceAllStringFunc(text, func(m string) string { return vars[m[1:len(m)-1]] })
}

// RenderMail: Betreff (roh, der Versand kodiert ihn) und HTML-Text.
func RenderMail(s MailSpec, vars map[string]string) (subject, body string) {
	subject = ExpandMail(s.Subject, vars)
	var b strings.Builder
	for _, p := range s.Paragraphs {
		if m := mailVarRe.FindStringSubmatch(p); m != nil && m[0] == p && mailRawVars[m[1]] {
			b.WriteString(vars[m[1]]) // fertiges HTML des PDH
			continue
		}
		b.WriteString("<p>" + html.EscapeString(ExpandMail(p, vars)) + "</p>")
	}
	return subject, b.String()
}

// MailVars: die Variablen einer Mail-Art mit Beschriftung (Einfügehilfe und Prüfung).
func MailVars(k Kind) map[string]string {
	switch k {
	case KindMailProtocol:
		return mailProtocolVars
	case KindMailNotify:
		return mailNotifyVars
	case KindMailReset:
		return mailResetVars
	case KindMailTest:
		return mailTestVars
	}
	return nil
}

var mailNotifyVars = map[string]string{
	"App": "Name der Anwendung", "Betreff": "erste Zeile der Meldung", "BetreffApp": "Anwendungsname und erste Zeile",
	"Meldung": "ganze Meldung mit Link (nur allein in einem Absatz)", "Link": "Adresse des Vorgangs", "Firma": "Firmenname",
}

var mailResetVars = map[string]string{
	"App": "Name der Anwendung", "Name": "Name der Person", "Link": "Adresse zum Zurücksetzen",
	"Knopf": "Knopf mit dem Link (nur allein in einem Absatz)",
}

var mailTestVars = map[string]string{
	"App": "Name der Anwendung", "Name": "Name der Person", "Zeit": "Datum und Uhrzeit", "Von": "Name der auslösenden Person",
}

const (
	maxMailParagraphs = 12
	maxMailText       = 2000
	maxMailSubject    = 200
)

// validateSpecial prüft die Felder Plan und Mail einer Definition gegen die Art.
func validateSpecial(k Kind, info KindInfo, d Definition, add func(string, string, ...any)) {
	switch info.Class {
	case ClassShift:
		if d.Plan == nil {
			add("plan", "Es fehlen die Angaben zum Planraster.")
		} else {
			p := d.Plan
			if len([]rune(p.Title)) > 80 || strings.ContainsAny(p.Title, "\r\n\x00") {
				add("plan.title", "Der Titel ist zu lang oder hat einen Zeilenumbruch (höchstens 80 Zeichen).")
			}
			seen := map[string]bool{}
			for _, l := range p.Legend {
				if !slices.Contains(LegendKeys, l) || seen[l] {
					add("plan.legend", "Der Legendeneintrag „%s“ ist unbekannt oder doppelt.", l)
				}
				seen[l] = true
			}
		}
		n := 0
		for i, pg := range d.Pages {
			for j, e := range pg.Body {
				if e.Type == ElPlanGrid {
					n++
					if i != 0 {
						add(fmt.Sprintf("pages[%d].body[%d]", i, j), "Das Planraster steht auf der ersten Seite.")
					}
				}
			}
		}
		if n != 1 {
			add("pages", "Der Schichtplan braucht genau ein Planraster (jetzt %d).", n)
		}
	case ClassMail:
		if d.Mail == nil {
			add("mail", "Es fehlen die Angaben zur Mail.")
			return
		}
		m := d.Mail
		vars := MailVars(k)
		check := func(path, text string, max int) {
			if len([]rune(text)) > max || strings.ContainsRune(text, 0) {
				add(path, "Der Text ist zu lang oder enthält ein unzulässiges Zeichen (höchstens %d Zeichen).", max)
			}
			for _, v := range mailVarRe.FindAllStringSubmatch(text, -1) {
				if _, ok := vars[v[1]]; !ok {
					add(path, "Die Variable {%s} gibt es für diese Mail nicht.", v[1])
				} else if mailRawVars[v[1]] && (path == "mail.subject" || v[0] != text) {
					add(path, "Die Variable {%s} steht allein in einem Absatz.", v[1])
				}
			}
		}
		check("mail.subject", m.Subject, maxMailSubject)
		if strings.ContainsAny(m.Subject, "\r\n") {
			add("mail.subject", "Der Betreff darf keinen Zeilenumbruch enthalten.")
		}
		if len(m.Paragraphs) > maxMailParagraphs {
			add("mail.paragraphs", "Höchstens %d Absätze.", maxMailParagraphs)
		}
		for i, p := range m.Paragraphs {
			check(fmt.Sprintf("mail.paragraphs[%d]", i), p, maxMailText)
		}
		if IsMailText(k) && strings.TrimSpace(m.Subject) == "" {
			add("mail.subject", "Der Betreff fehlt.")
		}
		if k == KindMailGeneral && (m.Subject != "" || len(m.Paragraphs) > 0) {
			add("mail", "Diese Vorlage regelt nur Absendername und Fußzeile.")
		}
		validateSignature(k, m.Signature, add)
	default:
		if d.Plan != nil || d.Mail != nil {
			add("plan", "Dieses Dokument hat keine Angaben zu Planraster oder Mail.")
		}
	}
}

// FirmenkopfMaster: der Master „Firmenkopf“ – Logo, Titel (Name des Dokuments), Firma, Anschrift, Nummer, Freigabe und im Fuß die
// Pflichtangaben, alle aus den Firmenstammdaten. Dieselben Elemente trägt jedes Protokoll; der Master macht sie
// zu einem benannten Baustein, der in jedes Dokument übernommen werden kann.
func FirmenkopfMaster() Master {
	h, f := protocol.Frame("{doc_name}")
	return Master{Key: MasterFirmenkopf, Margin: 15, HeaderH: 29, FooterH: 9, Header: h, Footer: f}
}

// MasterFirmenkopf: Schlüssel des Masters „Firmenkopf“.
const MasterFirmenkopf = "firmenkopf"

// mailCatalog: Katalog einer Mail-Art – die Variablen der Vorlage (Texte mit {Name}); Tabellen und Bilder gibt es nicht.
func mailCatalog(k Kind) Catalog {
	c := Catalog{Fields: map[string]string{}, Tables: map[string][]string{}, Images: map[string]string{}, Photos: map[string]string{}}
	for key, label := range MailVars(k) {
		c.Fields[key] = label
	}
	return c
}
