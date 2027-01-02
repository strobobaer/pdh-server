package web

// E-Mail-Signaturen aus Microsoft 365 übernehmen (/m365?tab=signatures). Der Schalter „Signaturen werden in Microsoft 365
// gepflegt“ (ab Werk aus) dreht die Richtung um: Das PDH bietet die Übernahme an und überträgt nichts mehr dorthin.
// Zwei Wege herein: die Transportregeln aus Exchange (ein Skript liest sie nur aus und schreibt eine Datei) und HTML aus
// Outlook oder einem anderen Werkzeug. Gespeichert wird erst nach Vorschau und Auswahl, immer inaktiv.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	keySignaturesFromM365 = "m365_signatures_source" // "m365": dort gepflegt
	sigImportMaxFile      = 4 << 20
	sigImportMaxItems     = 100
	sigRuleMaxRaw         = 4 * sigMaxHTML // Exchange erlaubt 5000 Zeichen, in UTF-8 höchstens 4 Byte je Zeichen
	sigImportFormat       = "pdh-signaturen-exchange"
	sigRulePrefix         = "PDH-Signatur:"
)

func (h *Handler) signaturesFromM365(ctx context.Context) bool {
	return h.getUpdateSetting(ctx, keySignaturesFromM365, "") == "m365"
}

var errSignatureExport = errors.New("Die Signaturen werden in Microsoft 365 gepflegt. Das PDH überträgt deshalb keine Signaturen dorthin (Reiter Einstellungen)")

// signatureExportBlocked: nach Microsoft 365 geht nur etwas, wenn das PDH führt. Ist der Schalter nicht lesbar, geht nichts.
func (h *Handler) signatureExportBlocked(ctx context.Context) error {
	if h.db == nil {
		if h.signaturesFromM365(ctx) {
			return errSignatureExport
		}
		return nil
	}
	var v string
	err := h.db.QueryRow(ctx, `SELECT COALESCE((SELECT value FROM app_settings WHERE key = $1), '')`, keySignaturesFromM365).Scan(&v)
	if err != nil {
		return errors.New("Gerade nicht feststellbar, wo die Signaturen gepflegt werden. Bitte später noch einmal versuchen")
	}
	if v == "m365" {
		return errSignatureExport
	}
	return nil
}

// signatureLocked: Übernommenes ist nur lesbar, solange Microsoft 365 führt (Seite und KI-Zugang).
func signatureLocked(ctx context.Context, q setupDB, id string) error {
	if id == "" {
		return nil
	}
	var locked bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mail_signatures WHERE id = $1::uuid AND origin <> '')
		AND EXISTS (SELECT 1 FROM app_settings WHERE key = $2 AND value = 'm365')`, id, keySignaturesFromM365).Scan(&locked)
	if err != nil {
		return errors.New(plainErr(err))
	}
	if locked {
		return errors.New("Diese Signatur ist ein Stand aus Microsoft 365 und hier nur lesbar. Ändere sie dort und übernimm sie neu")
	}
	return nil
}

// OriginText: Herkunft und Stand für Listen.
func (s mailSignatureRow) OriginText() string {
	switch s.Origin {
	case "exchange":
		return "Stand aus Microsoft 365 vom " + s.Imported + " (Regel „" + s.OriginName + "“)"
	case "html":
		if s.OriginName == "" {
			return "Übernommen am " + s.Imported + " (eingefügtes HTML)"
		}
		return "Übernommen am " + s.Imported + " (Datei „" + s.OriginName + "“)"
	}
	return ""
}

// PreviewHTML: Ansicht einer nur lesbaren Signatur, abgeschottet.
func (s mailSignatureRow) PreviewHTML() template.HTML { return sigSafeFrame(s.HTML, nil) }

// sigSafeFrame zeigt fremdes HTML ohne Skripte und ohne etwas aus dem Netz zu laden.
func sigSafeFrame(src string, values map[string]string) template.HTML {
	page := `<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'">` +
		`<body style="font-family:Calibri,Arial,sans-serif;font-size:11pt;color:#000;margin:12px">` + renderSignature(src, values)
	return template.HTML(`<iframe sandbox="" title="Signaturvorschau" class="m3-frame" srcdoc="` + html.EscapeString(page) + `"></iframe>`)
}

// ── Exchange-Platzhalter zurückübersetzen ───────────────────

// sigTokens: Exchange-Attribut → Platzhalter. Microsoft nennt je nach Seite Phone oder PhoneNumber, MobilePhone oder
// MobileNumber, Email oder WindowsEmailAddress; beim Lesen gelten alle.
var sigTokens = func() map[string]string {
	m := map[string]string{"phone": "Telefon", "mobilephone": "Mobil", "windowsemailaddress": "E-Mail"}
	for _, f := range sigFields {
		if f.Exchange != "" {
			m[strings.ToLower(f.Exchange)] = f.Key
		}
	}
	return m
}()

var (
	sigTokenRe  = regexp.MustCompile(`%%([A-Za-z0-9]+)%%`)
	sigMarkerRe = regexp.MustCompile(`(?i)<span[^>]*>\s*` + sigRuleMarker + `\s*</span>`)
)

// signatureFromExchange: %%Attribut%% → {Platzhalter}; Unbekanntes bleibt stehen und wird genannt.
func signatureFromExchange(src string) (string, []string) {
	unknown := map[string]string{}
	out := sigTokenRe.ReplaceAllStringFunc(src, func(m string) string {
		if k, ok := sigTokens[strings.ToLower(strings.Trim(m, "%"))]; ok {
			return "{" + k + "}"
		}
		unknown[m] = m
		return m
	})
	return out, sortedKeys(unknown)
}

// codeTwoFields: CodeTwo-Platzhalter mit Gegenstück. Die Namen stehen in der Herstellerliste, geschrieben werden sie in
// geschweiften Klammern (https://www.codetwo.com/userguide/email-signatures-for-office-365/placeholders.htm, gelesen 02.01.2027).
// Was dort „as link“ heißt, Bilder, eigene Attribute und die Marken {RT} haben hier kein Gegenstück.
var codeTwoFields = map[string]string{
	"First name": "Vorname", "Last name": "Nachname", "Display name": "Name", "E-mail": "E-Mail", "Title": "Position",
	"Department": "Abteilung", "Phone": "Telefon", "Mobile": "Mobil", "Office": "Standort", "Company": "Firma",
}

var codeTwoRe = regexp.MustCompile(`\{/?[A-Za-z][A-Za-z0-9 .,'/()-]{0,80}\}`)

// signatureFromCodeTwo übersetzt vor dem Säubern (Platzhalter stehen auch in Bildadressen). Unbekanntes bleibt und wird genannt.
func signatureFromCodeTwo(src string) (string, []string) {
	pdh, left := map[string]bool{}, map[string]string{}
	for _, f := range sigFields {
		pdh[f.Key] = true
	}
	out := codeTwoRe.ReplaceAllStringFunc(src, func(m string) string {
		name := m[1 : len(m)-1]
		if k, ok := codeTwoFields[name]; ok {
			return "{" + k + "}"
		}
		if !pdh[name] && len(left) < 30 {
			left[m] = ""
		}
		return m
	})
	return out, sortedKeys(left)
}

// departmentFromRule: „Department:^Vertrieb$“ → Vertrieb. exact: die Regel trifft genau diese Abteilung.
func departmentFromRule(patterns, words []string) (dept string, exact, ok bool) {
	if len(patterns) == 1 && len(words) == 0 {
		v, found := cutDepartment(patterns[0])
		if !found || !strings.HasPrefix(v, "^") || !strings.HasSuffix(v, "$") || strings.HasSuffix(v, `\$`) {
			return "", false, false
		}
		v = v[1 : len(v)-1]
		var b strings.Builder
		for i := 0; i < len(v); i++ {
			c := v[i]
			if c == '\\' {
				if i++; i == len(v) || v[i] >= '0' && v[i] <= '9' || v[i] >= 'a' && v[i] <= 'z' || v[i] >= 'A' && v[i] <= 'Z' {
					return "", false, false // \d, \w …: ein Muster, kein Name
				}
				c = v[i]
			} else if strings.IndexByte(`.*+?()[{|^$,`, c) >= 0 {
				return "", false, false
			}
			b.WriteByte(c)
		}
		return b.String(), b.Len() > 0, b.Len() > 0
	}
	if len(words) == 1 && len(patterns) == 0 {
		if v, found := cutDepartment(words[0]); found && v != "" && !strings.Contains(v, ",") {
			return v, false, true
		}
	}
	return "", false, false
}

func cutDepartment(s string) (string, bool) {
	k, v, ok := strings.Cut(strings.TrimSpace(s), ":")
	return strings.TrimSpace(v), ok && strings.EqualFold(strings.TrimSpace(k), "Department")
}

// ── Einlesen ────────────────────────────────────────────────

// psStrings: PowerShell schreibt eine Liste mit einem Eintrag je nach Version als Liste oder als einzelnen Text.
type psStrings []string

func (p *psStrings) UnmarshalJSON(b []byte) error {
	var many []string
	if json.Unmarshal(b, &many) == nil {
		*p = many
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	*p = nil
	if one != "" {
		*p = psStrings{one}
	}
	return nil
}

type sigRuleFile struct {
	Format  string        `json:"format"`
	Created string        `json:"created"`
	Rules   []sigRuleJSON `json:"rules"`
}

type sigRuleJSON struct {
	Name        string               `json:"name"`
	State       string               `json:"state"`
	Mode        string               `json:"mode"`
	Location    string               `json:"location"`
	HTML        string               `json:"html"` // Base64, UTF-8
	Description string               `json:"description"`
	Conditions  map[string]psStrings `json:"conditions"`
}

type sigImportItem struct {
	Name, Dept, HTML, Origin, OriginName string
	State, Err                           string
	Description                          string // Text aus Exchange
	Notes                                []string
	Preview                              template.HTML
	Length                               int
	Into                                 string // vorgeschlagen: diese schon übernommene Signatur auf den neuen Stand bringen
	Own                                  bool   // stammt aus dem PDH und steht hier schon
}

func (i sigImportItem) TooLong() bool { return i.Length > sigMaxHTML }

type sigImportView struct {
	Title, Created string
	Items          []sigImportItem
	Replace        []sigReplace // schon Übernommenes, seither unverändert
}

// sigReplace: Ziel für „neuer Stand von …“. Value trägt den gesehenen Stand mit (Kennung:Prüfsumme der ganzen Zeile).
type sigReplace struct {
	ID, Name, Imported, Value string
	Active                    bool
}

const sigStampSQL = `encode(sha256(convert_to(m::text, 'UTF8')), 'hex')`

// Usable: mindestens eine Signatur lässt sich auswählen.
func (v *sigImportView) Usable() bool {
	return slices.ContainsFunc(v.Items, func(i sigImportItem) bool { return i.Err == "" && !i.Own })
}

// readSignatureRules liest die Datei des Skripts.
func readSignatureRules(raw []byte) (*sigRuleFile, error) {
	text, err := decodeSignatureFile(raw)
	if err != nil {
		return nil, errors.New("Die Datei lässt sich nicht lesen")
	}
	var f sigRuleFile
	if json.Unmarshal([]byte(text), &f) != nil || f.Format != sigImportFormat {
		return nil, errors.New("Das ist keine Datei des PDH-Skripts „pdh-signaturen-lesen.ps1“")
	}
	if len(f.Rules) == 0 {
		return nil, errors.New("In der Datei steht keine Regel, die eine Signatur anhängt")
	}
	if len(f.Rules) > sigImportMaxItems {
		return nil, fmt.Errorf("Die Datei enthält zu viele Regeln (%d, höchstens %d)", len(f.Rules), sigImportMaxItems)
	}
	return &f, nil
}

// signatureFromRule übersetzt eine Transportregel. Was das PDH nicht abbildet, steht in den Hinweisen.
func signatureFromRule(r sigRuleJSON, have []mailSignatureRow, fixed map[string]string) sigImportItem {
	it := sigImportItem{Name: truncateRunes(strings.TrimSpace(strings.TrimPrefix(r.Name, sigRulePrefix)), 200), Origin: "exchange",
		OriginName: truncateRunes(r.Name, 250), Description: truncateRunes(strings.TrimSpace(r.Description), 4000)}
	raw, err := base64.StdEncoding.DecodeString(r.HTML)
	if err != nil {
		it.Err = "Der Inhalt der Regel ist nicht lesbar."
		return it
	}
	if len(raw) > sigRuleMaxRaw {
		it.Err = "Der Inhalt der Regel ist länger, als Exchange erlaubt."
		return it
	}
	src := string(raw)
	own := strings.HasPrefix(r.Name, sigRulePrefix) || sigMarkerRe.MatchString(src)
	if own {
		same := false
		for _, s := range have {
			if s.Origin != "" { // Übernommenes lässt sich immer auf den neuen Stand bringen
				continue
			}
			it.Own = it.Own || signatureRuleHTML(s.HTML, fixed) == src
			same = same || strings.EqualFold(s.Name, it.Name)
		}
		switch {
		case it.Own:
			it.Notes = append(it.Notes, "Diese Regel stammt aus dem PDH; die Signatur steht hier schon und wird nicht doppelt angelegt.")
		case same:
			it.Notes = append(it.Notes, "Diese Regel stammt aus dem PDH, ihr Inhalt weicht aber vom Stand im PDH ab. Übernehmen legt eine weitere Signatur an; die im PDH bleibt unverändert.")
		default:
			it.Notes = append(it.Notes, "Diese Regel stammt aus einem PDH; eine dort gestaltete Signatur mit diesem Namen gibt es hier nicht.")
		}
		src = sigMarkerRe.ReplaceAllString(src, "")
	}
	it.fill(src)
	if !strings.EqualFold(r.State, "Enabled") && r.State != "" {
		it.Notes = append(it.Notes, "In Exchange ist diese Regel ausgeschaltet.")
	}
	if r.Mode != "" && !strings.EqualFold(r.Mode, "Enforce") {
		it.Notes = append(it.Notes, "In Exchange läuft diese Regel nur im Testmodus ("+r.Mode+").")
	}
	if strings.EqualFold(r.Location, "Prepend") {
		it.Notes = append(it.Notes, "Exchange setzt diesen Text über die Mail, das PDH kennt nur darunter.")
	}
	patterns, words := r.Conditions["SenderADAttributeMatchesPatterns"], r.Conditions["SenderADAttributeContainsWords"]
	dept, exact, ok := departmentFromRule(patterns, words)
	if ok {
		it.Dept = truncateRunes(dept, 100)
		if !exact {
			it.Notes = append(it.Notes, "Exchange prüft, ob die Abteilung „"+dept+"“ enthält; das PDH vergleicht den ganzen Namen.")
		}
	}
	var other []string
	for k, v := range r.Conditions {
		joined := strings.Join(v, ", ")
		switch {
		case joined == "", k == "FromScope" && joined == "InOrganization",
			strings.HasPrefix(k, "SenderADAttribute") && ok,
			k == "ExceptIfSubjectOrBodyContainsWords" && joined == sigRuleMarker,
			k == "ExceptIfSenderADAttributeMatchesPatterns" && own:
			continue
		}
		other = append(other, k+" = "+truncateRunes(joined, 200))
	}
	if len(other) > 0 {
		slices.Sort(other)
		it.Notes = append(it.Notes, "Weitere Bedingungen der Regel, die das PDH nicht abbildet: "+strings.Join(other, "; "))
	}
	return it
}

// fill säubert und übersetzt den Inhalt.
func (it *sigImportItem) fill(src string) {
	clean, notes, err := cleanSignatureHTML(src)
	it.Notes = append(it.Notes, notes...)
	if err != nil {
		it.Err = err.Error()
		return
	}
	out, unknown := signatureFromExchange(clean)
	if len(unknown) > 0 {
		it.Notes = append(it.Notes, "Exchange-Felder ohne Platzhalter im PDH bleiben unverändert stehen: "+strings.Join(unknown, ", "))
	}
	bad := unknownSigPlaceholders(out)
	if it.Origin == "html" { // die übrigen nennt schon signatureFromCodeTwo
		bad = slices.DeleteFunc(bad, codeTwoRe.MatchString)
	}
	if len(bad) > 0 {
		it.Notes = append(it.Notes, "Kein Platzhalter des PDH, bleibt als Text stehen: "+strings.Join(bad, ", "))
	}
	it.HTML = out
}

// finishImport ergänzt, was vom Bestand abhängt: Vorschau, Länge, schon Übernommenes.
func (h *Handler) finishImport(ctx context.Context, v *sigImportView, have []mailSignatureRow, uid string) {
	values, _ := h.signatureValues(ctx, uid)
	fixed := companyFixedPlaceholders(h.company(ctx))
	// Ersetzbar ist Übernommenes, das seither niemand im PDH bearbeitet hat – und genau in dem Stand, den diese Seite zeigt.
	fresh := map[string]bool{}
	if rows, err := h.db.Query(ctx, `SELECT id::text, html, name, department, active, `+sigStampSQL+` FROM mail_signatures m
		WHERE origin <> '' AND origin_sum = encode(sha256(convert_to(html, 'UTF8')), 'hex')`); err == nil {
		stamps := map[mailSignatureRow]string{}
		for rows.Next() {
			var s mailSignatureRow
			var stamp string
			if rows.Scan(&s.ID, &s.HTML, &s.Name, &s.Department, &s.Active, &stamp) == nil {
				stamps[s] = stamp
			}
		}
		rows.Close()
		for _, s := range have {
			if st := stamps[mailSignatureRow{ID: s.ID, HTML: s.HTML, Name: s.Name, Department: s.Department, Active: s.Active}]; st != "" {
				fresh[s.ID] = true
				v.Replace = append(v.Replace, sigReplace{ID: s.ID, Name: s.Name, Imported: s.Imported, Active: s.Active, Value: s.ID + ":" + st})
			}
		}
	}
	for i := range v.Items {
		it := &v.Items[i]
		if it.Err != "" {
			continue
		}
		it.Preview = sigSafeFrame(it.HTML, values)
		it.Length = len(signatureRuleHTML(it.HTML, fixed))
		if it.Own {
			continue
		}
		if it.Origin == "html" { // der Dateiname sagt nicht, welche Signatur gemeint ist („Standard.htm“ gibt es an jedem Platz)
			if it.OriginName != "" && slices.ContainsFunc(have, func(s mailSignatureRow) bool { return s.Origin == "html" && s.OriginName == it.OriginName }) {
				it.Notes = append(it.Notes, "Eine Datei gleichen Namens wurde schon übernommen. Soll diese hier den alten Stand ersetzen, wähle ihn unter „Speichern als“.")
			}
		}
		matched := false
		for _, s := range have {
			if it.Origin == "exchange" && s.Origin == it.Origin && s.OriginName == it.OriginName {
				matched = true
				it.Name = s.Name
				if it.Dept == "" {
					it.Dept = s.Department
				}
				switch {
				case fresh[s.ID] && s.HTML == it.HTML:
					it.State = "unverändert seit der Übernahme vom " + s.Imported
					it.Into = s.ID
				case fresh[s.ID]:
					it.State = "geändert seit der Übernahme vom " + s.Imported
					it.Into = s.ID
				default:
					it.State = "schon übernommen am " + s.Imported + ", danach im PDH bearbeitet – sie bleibt unverändert"
				}
				break
			}
		}
		if !matched && slices.ContainsFunc(have, func(s mailSignatureRow) bool { return strings.EqualFold(s.Name, it.Name) }) {
			it.Notes = append(it.Notes, "Eine Signatur mit diesem Namen gibt es hier schon. Sie bleibt unverändert; vergib am besten einen anderen Namen.")
		}
	}
}

func sigSum(s string) string {
	b := sha256.Sum256([]byte(s))
	return hex.EncodeToString(b[:])
}

// ── Seiten ──────────────────────────────────────────────────

var errSignatureImportOff = errors.New("Zum Übernehmen zuerst im Reiter Einstellungen „Signaturen werden in Microsoft 365 gepflegt“ anhaken")

// signatureImportGate: Recht der Signaturverwaltung und eingeschalteter Schalter.
func (h *Handler) signatureImportGate(w http.ResponseWriter, r *http.Request) bool {
	if !h.canManageM365(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	if !h.signaturesFromM365(r.Context()) {
		m365Back(w, r, "signatures", "", "", errSignatureImportOff)
		return false
	}
	return true
}

// M365SignatureSourceWeb: POST /m365/signatures/source – der Schalter.
func (h *Handler) M365SignatureSourceWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageM365(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	v, msg := "", "Gespeichert: Die Signaturen werden im PDH gepflegt"
	if r.FormValue("m365") == "1" {
		v, msg = "m365", "Gespeichert: Die Signaturen werden in Microsoft 365 gepflegt. Übernehmen kannst du sie im Reiter Signaturen"
	}
	if err := h.setUpdateSetting(r.Context(), keySignaturesFromM365, v); err != nil {
		m365Back(w, r, "settings", "", "", errors.New(plainErr(err)))
		return
	}
	m365Back(w, r, "settings", "", msg, nil)
}

// M365SignatureImportBackWeb: Neuladen der Vorschau führt zurück zur Liste.
func (h *Handler) M365SignatureImportBackWeb(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/m365?tab=signatures", http.StatusSeeOther)
}

// M365SignatureImportWeb: POST /m365/signatures/import – einlesen und zeigen, gespeichert wird nichts.
func (h *Handler) M365SignatureImportWeb(w http.ResponseWriter, r *http.Request) {
	if !h.signatureImportGate(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, sigImportMaxFile+1<<20)
	fail := func(err error) { m365Back(w, r, "signatures", "", "", err) }
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		fail(fmt.Errorf("Die Datei ist zu groß oder nicht lesbar (höchstens %d MB)", sigImportMaxFile>>20))
		return
	}
	var raw []byte
	name := ""
	if f, hdr, err := r.FormFile("file"); err == nil {
		defer f.Close()
		if raw, err = io.ReadAll(io.LimitReader(f, sigImportMaxFile+1)); err != nil || len(raw) > sigImportMaxFile {
			fail(fmt.Errorf("Die Datei ist zu groß oder nicht lesbar (höchstens %d MB)", sigImportMaxFile>>20))
			return
		}
		name = truncateRunes(filepath.Base(strings.ReplaceAll(hdr.Filename, `\`, "/")), 200)
	}
	ctx := r.Context()
	have := h.loadSignatures(ctx)
	v := &sigImportView{}
	if r.FormValue("kind") == "exchange" {
		if len(raw) == 0 {
			fail(errors.New("Bitte die Datei des Skripts auswählen"))
			return
		}
		f, err := readSignatureRules(raw)
		if err != nil {
			fail(err)
			return
		}
		v.Title, v.Created = "Signaturen aus Exchange", truncateRunes(f.Created, 40)
		fixed := companyFixedPlaceholders(h.company(ctx))
		for _, rule := range f.Rules {
			v.Items = append(v.Items, signatureFromRule(rule, have, fixed))
		}
	} else {
		src := r.FormValue("html")
		if len(raw) > 0 {
			if ext := strings.ToLower(filepath.Ext(name)); ext != ".htm" && ext != ".html" {
				fail(errors.New("Bitte eine .htm- oder .html-Datei auswählen"))
				return
			}
			var err error
			if src, err = decodeSignatureFile(raw); err != nil {
				fail(err)
				return
			}
		}
		if strings.TrimSpace(src) == "" {
			fail(errors.New("Bitte eine Datei auswählen oder HTML einfügen"))
			return
		}
		it := sigImportItem{Name: strings.TrimSuffix(name, filepath.Ext(name)), Origin: "html", OriginName: name}
		if it.Name == "" {
			it.Name = "Übernommene Signatur"
		}
		src, left := signatureFromCodeTwo(src)
		it.fill(src)
		if len(left) > 0 {
			it.Notes = append(it.Notes, "CodeTwo-Angaben ohne Platzhalter im PDH bleiben unverändert stehen: "+strings.Join(left, ", "))
		}
		if it.Err == "" && !sigPlaceholderRe.MatchString(it.HTML) {
			it.Notes = append(it.Notes, "Ohne Platzhalter: Name und Telefonnummer stehen fest im Text. Signaturen aus Outlook gelten meist nur für eine Person.")
		}
		v.Title, v.Items = "Signatur aus Outlook oder einem anderen Werkzeug", []sigImportItem{it}
	}
	h.finishImport(ctx, v, have, getUser(r).ID)
	h.renderM365(w, r, v)
}

// M365SignatureImportApplyWeb: POST /m365/signatures/import/apply – nur Ausgewähltes, immer inaktiv.
func (h *Handler) M365SignatureImportApplyWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, sigImportMaxFile)
	if !h.signatureImportGate(w, r) {
		return
	}
	fail := func(err error) { m365Back(w, r, "signatures", "", "", err) }
	if err := r.ParseForm(); err != nil {
		fail(errors.New("Die Auswahl ist zu groß. Bitte weniger Signaturen auf einmal übernehmen"))
		return
	}
	picks := r.PostForm["pick"]
	if len(picks) == 0 {
		fail(errors.New("Nichts übernommen: Es war keine Signatur ausgewählt"))
		return
	}
	if len(picks) > sigImportMaxItems {
		fail(errors.New("Zu viele Signaturen auf einmal"))
		return
	}
	targets := map[string]bool{}
	for _, p := range picks {
		if into, _, _ := strings.Cut(r.PostFormValue("into_"+p), ":"); into != "" {
			if targets[into] {
				fail(errors.New("Nichts übernommen: Zwei Signaturen sollten denselben Stand ersetzen. Bitte neu einlesen und je Ziel nur eine wählen"))
				return
			}
			targets[into] = true
		}
	}
	created, replaced, same := 0, 0, 0
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtext('mail_signature_import'))`); err != nil {
			return err
		}
		for _, p := range picks {
			if _, err := strconv.Atoi(p); err != nil {
				return errors.New("Ungültige Auswahl")
			}
			what, err := storeImportedSignature(r.Context(), tx, sigImportItem{Name: strings.TrimSpace(r.PostFormValue("name_" + p)), Dept: strings.TrimSpace(r.PostFormValue("dept_" + p)),
				HTML: r.PostFormValue("html_" + p), Origin: r.PostFormValue("origin_" + p), OriginName: r.PostFormValue("source_" + p), Into: r.PostFormValue("into_" + p)}, getUser(r).ID)
			if err != nil {
				return err
			}
			switch what {
			case "new":
				created++
			case "replaced":
				replaced++
			default:
				same++
			}
		}
		return nil
	})
	if err != nil {
		fail(fmt.Errorf("Nichts übernommen: %s", plainErr(err)))
		return
	}
	msg := fmt.Sprintf("Übernommen: %d neu, %d auf neuen Stand gebracht", created, replaced)
	if same > 0 {
		msg += fmt.Sprintf(", %d schon vorhanden", same)
	}
	m365Back(w, r, "signatures", "", msg+". In Microsoft 365 wurde nichts geändert", nil)
}

// storeImportedSignature säubert noch einmal (das Formular kommt aus dem Browser) und speichert inaktiv. Ersetzt wird nur
// eine früher übernommene Signatur, die noch genau so dasteht, wie die Vorschau sie gezeigt hat.
func storeImportedSignature(ctx context.Context, tx pgx.Tx, in sigImportItem, uid string) (string, error) {
	if in.Name == "" || len([]rune(in.Name)) > 200 || len([]rune(in.Dept)) > 100 || len([]rune(in.OriginName)) > 250 {
		return "", errors.New("Bitte jeder Signatur einen Namen geben (höchstens 200 Zeichen, Abteilung höchstens 100)")
	}
	if in.Origin != "exchange" && in.Origin != "html" {
		return "", errors.New("Ungültige Auswahl")
	}
	src, _, err := cleanSignatureHTML(in.HTML)
	if err != nil {
		return "", fmt.Errorf("„%s“: %w", in.Name, err)
	}
	sum := sigSum(src)
	if in.Into != "" {
		id, stamp, _ := strings.Cut(in.Into, ":")
		tag, err := tx.Exec(ctx, `UPDATE mail_signatures m SET name = $2, department = $3, html = $4, active = false, origin = $5, origin_name = $6, origin_sum = $7,
				imported_at = now(), updated_at = now(), updated_by = $8::uuid
			WHERE id::text = $1 AND origin <> '' AND origin_sum = encode(sha256(convert_to(html, 'UTF8')), 'hex') AND `+sigStampSQL+` = $9`,
			id, in.Name, in.Dept, src, in.Origin, in.OriginName, sum, uid, stamp)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() != 1 {
			return "", errors.New("„" + in.Name + "“ wurde inzwischen geändert, neu übernommen oder gelöscht. Bitte neu einlesen")
		}
		return "replaced", nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO mail_signatures (name, department, html, active, origin, origin_name, origin_sum, imported_at, updated_by)
		SELECT $1::text, $2::text, $3::text, false, $4::text, $5::text, $6::text, now(), $7::uuid
		WHERE NOT EXISTS (SELECT 1 FROM mail_signatures WHERE name = $1::text AND department = $2::text AND origin = $4::text AND origin_name = $5::text AND origin_sum = $6::text)`,
		in.Name, in.Dept, src, in.Origin, in.OriginName, sum, uid)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "same", nil
	}
	return "new", nil
}

// ── Skript zum Auslesen ─────────────────────────────────────

// sigRuleConditions: Bedingungen von Transportregeln, jede gibt es auch als Ausnahme (ExceptIf…).
var sigRuleConditions = strings.Fields("From FromMemberOf FromScope FromAddressContainsWords FromAddressMatchesPatterns SenderDomainIs SenderADAttributeContainsWords SenderADAttributeMatchesPatterns " +
	"SentTo SentToScope SentToMemberOf RecipientDomainIs RecipientAddressContainsWords RecipientAddressMatchesPatterns RecipientADAttributeContainsWords RecipientADAttributeMatchesPatterns " +
	"AnyOfToHeader AnyOfToHeaderMemberOf AnyOfCcHeader AnyOfCcHeaderMemberOf AnyOfToCcHeader AnyOfToCcHeaderMemberOf BetweenMemberOf1 BetweenMemberOf2 " +
	"SubjectContainsWords SubjectMatchesPatterns SubjectOrBodyContainsWords SubjectOrBodyMatchesPatterns HeaderContainsMessageHeader HeaderContainsWords HeaderMatchesMessageHeader HeaderMatchesPatterns MessageTypeMatches WithImportance")

// signatureReadScript: reines Lesen – außer der Anmeldung ruft es nur Get-TransportRule auf.
func signatureReadScript() string {
	names := make([]string, 0, len(sigRuleConditions))
	for _, n := range sigRuleConditions {
		names = append(names, "'"+n+"'")
	}
	s := `# PDH – E-Mail-Signaturen aus Exchange Online auslesen
# Dieses Skript ändert nichts. Es liest die Transportregeln, die HTML an Mails anhängen, und schreibt eine Datei.
# Ausführen in PowerShell mit dem Modul ExchangeOnlineManagement:
#   Connect-ExchangeOnline; .\pdh-signaturen-lesen.ps1
# Die Anmeldung braucht eine Rolle, die Transportregeln lesen darf.
# Danach die Datei ` + sigImportFormat + `-<Datum>.json im PDH unter Vorlagen & Signaturen hochladen.
$ErrorActionPreference = 'Stop'
if (-not (Get-Command Get-TransportRule -ErrorAction SilentlyContinue)) { Connect-ExchangeOnline }
function Enc([string]$s) { [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($s)) }
$names = @(` + strings.Join(names, ", ") + `)
$rules = @()
foreach ($r in @(Get-TransportRule -ResultSize Unlimited)) {
  $text = [string]$r.ApplyHtmlDisclaimerText
  if (-not $text) { continue }
  $conditions = @{}
  foreach ($n in $names) {
    foreach ($key in @($n, ('ExceptIf' + $n))) {
      $values = @($r.$key | Where-Object { $_ } | ForEach-Object { [string]$_ })
      if ($values.Count -gt 0) { $conditions[$key] = $values }
    }
  }
  $rules += @{
    name = [string]$r.Name
    state = [string]$r.State
    mode = [string]$r.Mode
    location = [string]$r.ApplyHtmlDisclaimerLocation
    description = [string]$r.Description
    html = (Enc $text)
    conditions = $conditions
  }
}
$out = @{ format = '` + sigImportFormat + `'; created = (Get-Date).ToString('dd.MM.yyyy HH:mm'); rules = @($rules) }
$path = Join-Path (Get-Location).ProviderPath ('` + sigImportFormat + `-' + (Get-Date).ToString('yyyyMMdd-HHmmss') + '.json')
if (Test-Path -LiteralPath $path) { throw ('Die Datei gibt es schon: ' + $path) }
[IO.File]::WriteAllText($path, (ConvertTo-Json -InputObject $out -Depth 6), (New-Object Text.UTF8Encoding $false))
Write-Host ('Gelesen: ' + $rules.Count + ' Regel(n) mit Signatur. Datei: ' + $path)
`
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// M365SignatureImportScriptWeb: GET /m365/signatures/import-script
func (h *Handler) M365SignatureImportScriptWeb(w http.ResponseWriter, r *http.Request) {
	if !h.signatureImportGate(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pdh-signaturen-lesen.ps1"`)
	_, _ = w.Write(append([]byte{0xEF, 0xBB, 0xBF}, signatureReadScript()...)) // BOM: Windows PowerShell 5.1 liest Umlaute richtig
}
