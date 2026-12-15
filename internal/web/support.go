package web

// Verwaltung → Support: das Modell (selbst betrieben kostenlos, Kosten nur mit Vertrag),
// Vertrag und Haftungsausschluss (support_docs.go) und das Formular „Supportvertrag
// anfragen“. Die Anfrage geht per Mail an den Anbieter, mit den Angaben des Formulars,
// PDH-Version und Benutzerzahl – sonst nichts aus dem System. Sie wird gespeichert
// (Migration 340) und ist keine Bestellung. Recht: support.manage.

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"pdh"
	"pdh/pkg/database"
)

const (
	permSupport    = "support.manage"
	supportMailTo  = "michael@strobl-home.net"
	supportPerHour = 3
)

type supportTier struct{ Key, Name, Users, Price, Reaction, Setup string }

var supportTiers = []supportTier{
	{"klein", "Klein", "1–50 aktive Benutzer", "290 €", "2 Werktage", "4.500 €"},
	{"mittel", "Mittel", "51–100 aktive Benutzer", "490 €", "1 Werktag", "7.000 €"},
	{"gross", "Groß", "ab 101 aktive Benutzer", "ab 890 €", "8 Stunden an Werktagen", "ab 10.000 €"},
}

// supportTierFor: Stufe zur Zahl aktiver Benutzer (§ 3 des Vertrags).
func supportTierFor(n int) string {
	switch {
	case n <= 50:
		return "klein"
	case n <= 100:
		return "mittel"
	}
	return "gross"
}

func supportTierByKey(key string) (supportTier, bool) {
	for _, t := range supportTiers {
		if t.Key == key {
			return t, true
		}
	}
	return supportTier{}, false
}

// ── Formular ────────────────────────────────────────────────

type supportRequest struct {
	Company, Contact, Email, Phone, Tier, Start, Message string
	Onboarding, ReadTerms, VPN                           bool
}

func supportRequestFromForm(r *http.Request) supportRequest {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	on := func(k string) bool { return r.PostFormValue(k) == "1" }
	return supportRequest{Company: v("firma"), Contact: v("person"), Email: v("email"), Phone: v("telefon"),
		Tier: v("stufe"), Start: v("beginn"), Message: strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("nachricht"), "\r\n", "\n")),
		Onboarding: r.PostFormValue("einfuehrung") == "1", ReadTerms: on("gelesen"), VPN: on("vpn")}
}

// Meldungen des Formulars (auch in i18n_test.go).
const (
	supportErrRequired = "Bitte Firma, Ansprechperson und E-Mail ausfüllen."
	supportErrLine     = "Ein Feld ist zu lang oder enthält Zeilenumbrüche."
	supportErrEmail    = "E-Mail: bitte genau eine gültige Adresse eingeben, z. B. name@firma.de."
	supportErrTier     = "Bitte eine Stufe wählen."
	supportErrStart    = "Gewünschter Beginn: bitte ein gültiges Datum eingeben."
	supportErrMessage  = "Die Nachricht ist zu lang (höchstens 2000 Zeichen)."
	supportErrRead     = "Bitte bestätigen, dass Vertrag und Haftungsausschluss gelesen sind."
	supportErrVPN      = "Bitte bestätigen, dass der Betrieb den Fernzugriff über VPN bereitstellt."
	supportErrLimit    = "Höchstens 3 Anfragen je Stunde. Bitte später erneut versuchen oder selbst an den Anbieter schreiben."
	supportErrStore    = "Die Anfrage konnte nicht gespeichert werden."
	supportNoMail      = "Kein Mailversand eingerichtet."
	// supportUnfinished steht, solange der Stand nach dem Versand nicht gespeichert ist:
	// ob die Mail draußen ist, ist dann unbekannt.
	supportUnfinished = "Versand nicht abgeschlossen"
)

var supportMessages = []string{supportErrRequired, supportErrLine, supportErrEmail, supportErrTier, supportErrStart,
	supportErrMessage, supportErrRead, supportErrVPN, supportErrLimit, supportErrStore, supportNoMail}

// validate: "" = in Ordnung, sonst die Meldung.
func (q *supportRequest) validate() string {
	q.Company, q.Contact, q.Email = strings.TrimSpace(q.Company), strings.TrimSpace(q.Contact), strings.TrimSpace(q.Email)
	if q.Company == "" || q.Contact == "" || q.Email == "" {
		return supportErrRequired
	}
	for _, f := range []struct {
		v   string
		max int
	}{{q.Company, 200}, {q.Contact, 200}, {q.Email, 200}, {q.Phone, 50}} {
		if utf8.RuneCountInString(f.v) > f.max || strings.ContainsFunc(f.v, unicode.IsControl) {
			return supportErrLine
		}
	}
	if !supportAddress(q.Email) {
		return supportErrEmail
	}
	if _, ok := supportTierByKey(q.Tier); !ok {
		return supportErrTier
	}
	if q.Start != "" {
		if d, err := time.Parse("2006-01-02", q.Start); err != nil || d.Year() < 2000 || d.Year() > 2100 {
			return supportErrStart
		}
	}
	if utf8.RuneCountInString(q.Message) > 2000 || strings.ContainsFunc(q.Message, func(c rune) bool {
		return unicode.IsControl(c) && c != '\n' && c != '\t'
	}) {
		return supportErrMessage
	}
	if !q.ReadTerms {
		return supportErrRead
	}
	if !q.VPN {
		return supportErrVPN
	}
	return ""
}

// supportAddress: eine einzelne Adresse ohne Anzeigenamen, nur ASCII (steht im Mailkopf).
func supportAddress(s string) bool {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return false
	}
	for _, c := range s {
		if c <= ' ' || c > '~' {
			return false
		}
	}
	return true
}

// ── Mail ────────────────────────────────────────────────────

// supportFields: die Angaben der Anfrage in Reihenfolge – für die Mail und den
// „selbst schreiben“-Verweis. users < 0 = unbekannt.
func supportFields(q supportRequest, version string, users int) [][2]string {
	yes := func(b bool) string {
		if b {
			return "ja"
		}
		return "nein"
	}
	tier := q.Tier
	if t, ok := supportTierByKey(q.Tier); ok {
		tier = t.Name + " (" + t.Users + ", " + t.Price + " je Monat netto)"
	}
	start := q.Start
	if d, err := time.Parse("2006-01-02", q.Start); err == nil {
		start = d.Format("02.01.2006")
	}
	count := "unbekannt"
	if users >= 0 {
		count = strconv.Itoa(users)
	}
	return [][2]string{
		{"Firma", q.Company}, {"Ansprechperson", q.Contact}, {"E-Mail", q.Email}, {"Telefon", q.Phone},
		{"Stufe", tier}, {"Gewünschter Beginn", start}, {"Einführung gewünscht", yes(q.Onboarding)},
		{"Vertrag und Haftungsausschluss gelesen", yes(q.ReadTerms)},
		{"Fernzugriff stellt der Betrieb über VPN bereit", yes(q.VPN)},
		{"PDH-Version", version}, {"Aktive Benutzer", count},
	}
}

func supportSubject(q supportRequest) string {
	s := "PDH Supportanfrage"
	if q.Company != "" {
		// eine Zeile: abgewiesene Eingaben können Zeilenumbrüche enthalten
		name := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, q.Company)), " ")
		// Go faltet Q-kodierte Betreffzeilen nicht; kurz halten, damit die Kopfzeile unter 998 Zeichen bleibt
		if r := []rune(name); len(r) > 60 {
			name = string(r[:60]) + "…"
		}
		s += ": " + name
	}
	if t, ok := supportTierByKey(q.Tier); ok {
		s += " (" + t.Name + ")"
	}
	return s
}

const supportNotContract = "Dies ist eine Anfrage, kein Vertragsschluss."

var supportMailTmpl = template.Must(template.New("support-mail").Parse(
	`<p>Anfrage zum Supportvertrag für PDH. {{.Note}}</p>
<table>{{range .Fields}}<tr><td valign="top"><b>{{index . 0}}</b></td><td>{{index . 1}}</td></tr>{{end}}</table>
<p><b>Nachricht</b></p><p style="white-space:pre-wrap">{{.Message}}</p>`))

// supportMail: Betreff und HTML der Anfrage.
func supportMail(q supportRequest, version string, users int) (string, string) {
	var b bytes.Buffer
	if err := supportMailTmpl.Execute(&b, map[string]any{"Note": supportNotContract, "Fields": supportFields(q, version, users), "Message": q.Message}); err != nil {
		componentLog("support").Error().Err(err).Msg("mail aufbauen")
	}
	return supportSubject(q), b.String()
}

// supportMailto: Verweis zum Selberschreiben, mit den Angaben vorausgefüllt.
func supportMailto(q supportRequest, version string, users int) template.URL {
	var b strings.Builder
	b.WriteString("Anfrage zum Supportvertrag für PDH. " + supportNotContract + "\n\n")
	if q.Company != "" {
		for _, f := range supportFields(q, version, users) {
			b.WriteString(f[0] + ": " + f[1] + "\n")
		}
		b.WriteString("\n" + q.Message)
	}
	esc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return template.URL("mailto:" + supportMailTo + "?subject=" + esc(supportSubject(q)) + "&body=" + esc(b.String())) //nolint:gosec // feste Adresse, Rest kodiert
}

// ── Speichern ───────────────────────────────────────────────

var errSupportLimit = errors.New(supportErrLimit)

// storeSupportRequest legt die Anfrage an (Stand „fehlgeschlagen“, bis die Mail draußen ist)
// und hält die Grenze je Stunde ein – über die Datenbank, damit sie auch nach einem
// Neustart und für gleichzeitige Klicks gilt.
func (h *Handler) storeSupportRequest(ctx context.Context, q supportRequest, userID, version string, users int) (string, error) {
	if h.db == nil {
		return "", errors.New("keine Datenbank")
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh.support_requests'))`); err != nil {
		return "", err
	}
	// Zeit erst nach der Sperre nehmen: now() wäre der Beginn vor dem Warten.
	var at time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
		return "", err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM support_requests WHERE created_at > $1::timestamptz - interval '1 hour'`, at).Scan(&n); err != nil {
		return "", err
	}
	if n >= supportPerHour {
		return "", errSupportLimit
	}
	var count *int
	if users >= 0 {
		count = &users
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO support_requests
		(created_by, company, contact, email, phone, tier, start_date, onboarding, message, version, active_users, error, created_at)
		VALUES (NULLIF($1,'')::uuid, $2, $3, $4, $5, $6, NULLIF($7,'')::date, $8, $9, $10, $11, $12, $13) RETURNING id::text`,
		userID, q.Company, q.Contact, q.Email, q.Phone, q.Tier, q.Start, q.Onboarding, q.Message, version, count,
		supportUnfinished, at).Scan(&id); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (h *Handler) finishSupportRequest(ctx context.Context, id string, sendErr error) {
	msg := ""
	if sendErr != nil {
		msg = upperFirst(database.UserError(sendErr).Error())
		if r := []rune(msg); len(r) > 300 {
			msg = string(r[:300]) + "…"
		}
	}
	if _, err := h.db.Exec(ctx, `UPDATE support_requests SET error = $2::text,
		sent_at = CASE WHEN $2::text = '' THEN now() END WHERE id = $1::uuid`, id, msg); err != nil {
		componentLog("support").Error().Err(err).Msg("stand der anfrage speichern")
	}
}

// supportUserCount: aktive Benutzer ohne System- und Terminalkonten (§ 3 Nr. 1).
func (h *Handler) supportUserCount(ctx context.Context) (int, bool) {
	if h.db == nil {
		return 0, false
	}
	var n int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE active
		AND NOT COALESCE(is_system_user, false) AND NOT COALESCE(is_bot, false)
		AND role::text NOT IN ('terminal', 'bildschirmschoner')`).Scan(&n); err != nil {
		componentLog("support").Error().Err(err).Msg("benutzer zählen")
		return 0, false
	}
	return n, true
}

// ── Seite ───────────────────────────────────────────────────

type supportTierView struct {
	supportTier
	Current bool
}

type supportDocView struct {
	Key, Title string
	HTML       template.HTML
}

type supportRow struct {
	ID, By                              string
	When, Company, Contact, Tier, Error string
	Sent, Unknown                       bool
	Mailto                              template.URL
}

// SupportData: Seite Support.
type SupportData struct {
	BaseData
	Tiers      []supportTierView
	Users      int
	UsersKnown bool
	Docs       []supportDocView
	Form       supportRequest
	Error      string
	Result     string // "gesendet" | "fehler" nach dem Absenden
	MailReady  bool
	MailTo     string
	Mailto     template.URL
	Requests   []supportRow
}

// supportPageData: der Teil der Seite ohne Datenbank.
func supportPageData(b BaseData, company companyProfile, users int, known bool) SupportData {
	d := SupportData{BaseData: b, Users: users, UsersKnown: known, MailTo: supportMailTo, MailReady: true}
	for _, t := range supportTiers {
		d.Tiers = append(d.Tiers, supportTierView{t, known && t.Key == supportTierFor(users)})
	}
	for _, doc := range supportDocs {
		d.Docs = append(d.Docs, supportDocView{doc.Key, doc.Title, supportDocHTML(doc.blocks(company))})
	}
	d.Mailto = supportMailto(supportRequest{}, pdh.Version(), -1)
	return d
}

func (h *Handler) supportRoutes(r chi.Router) {
	r.Get("/admin/support", h.SupportPage)
	r.Post("/admin/support/anfrage", h.SupportRequestWeb)
	r.Get("/admin/support/druck/{doc}", h.SupportPrintPage)
	r.Get("/admin/support/pdf/{doc}", h.SupportPDF)
}

func (h *Handler) supportAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !h.hasPermEverywhere(r, permSupport) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}

// SupportPage: GET /admin/support.
func (h *Handler) SupportPage(w http.ResponseWriter, r *http.Request) {
	if !h.supportAllowed(w, r) {
		return
	}
	q := r.URL.Query()
	form := supportRequest{Company: h.company(r.Context()).Name}
	if u := getUser(r); u != nil {
		if p := h.contactPersonFor(r.Context(), u.ID); p != nil {
			form.Contact, form.Email, form.Phone = p.Name, p.Email, p.Phone
		}
	}
	result := q.Get("ergebnis")
	if result != "gesendet" && result != "fehler" {
		result = ""
	}
	h.renderSupport(w, r, form, "", result, q.Get("anfrage"))
}

// renderSupport: result und id kommen aus der Adresse nach dem Absenden. Gemeldet wird nur,
// was zur gespeicherten Anfrage dieser Person passt.
func (h *Handler) renderSupport(w http.ResponseWriter, r *http.Request, form supportRequest, errMsg, result, id string) {
	ctx := r.Context()
	users, known := h.supportUserCount(ctx)
	d := supportPageData(h.baseData(r, "support", "Support", "Support"), h.company(ctx), users, known)
	if form.Tier == "" && known {
		form.Tier = supportTierFor(users)
	}
	d.Form, d.Error, d.MailReady = form, errMsg, h.mailConfigured()
	if errMsg != "" && form.Company != "" {
		d.Mailto = supportMailto(form, pdh.Version(), d.countOrUnknown())
	}
	d.Requests = h.supportRequests(ctx)
	// nach einem fehlgeschlagenen Versand trägt der Verweis die Angaben genau dieser Anfrage
	if u := getUser(r); u != nil && result != "" {
		for _, row := range d.Requests {
			if row.ID == id && row.By == u.ID && row.Sent == (result == "gesendet") && (result == "gesendet" || !row.Unknown) {
				d.Result = result
				if !row.Sent {
					d.Mailto = row.Mailto
				}
				break
			}
		}
	}
	h.render(w, "support", d)
}

func (d SupportData) countOrUnknown() int {
	if d.UsersKnown {
		return d.Users
	}
	return -1
}

func (h *Handler) supportRequests(ctx context.Context) []supportRow {
	if h.db == nil {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(created_by::text, ''), created_at, company, contact, email, phone, tier, COALESCE(to_char(start_date, 'YYYY-MM-DD'), ''),
		onboarding, message, version, COALESCE(active_users, -1), sent_at IS NOT NULL, error
		FROM support_requests ORDER BY created_at DESC, id DESC LIMIT 50`)
	if err != nil {
		componentLog("support").Error().Err(err).Msg("anfragen lesen")
		return nil
	}
	defer rows.Close()
	var out []supportRow
	for rows.Next() {
		var at time.Time
		var q supportRequest
		var version string
		var count int
		var row supportRow
		if err := rows.Scan(&row.ID, &row.By, &at, &q.Company, &q.Contact, &q.Email, &q.Phone, &q.Tier, &q.Start, &q.Onboarding, &q.Message,
			&version, &count, &row.Sent, &row.Error); err != nil {
			componentLog("support").Error().Err(err).Msg("anfrage lesen")
			return out
		}
		q.ReadTerms, q.VPN = true, true // ohne beides wird keine Anfrage gespeichert
		row.When, row.Company, row.Contact, row.Tier = at.In(workLocation).Format("02.01.2006 15:04"), q.Company, q.Contact, q.Tier
		if t, ok := supportTierByKey(q.Tier); ok {
			row.Tier = t.Name
		}
		row.Unknown = !row.Sent && row.Error == supportUnfinished
		if !row.Sent && !row.Unknown {
			row.Mailto = supportMailto(q, version, count)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		componentLog("support").Error().Err(err).Msg("anfragen lesen")
	}
	return out
}

// SupportRequestWeb: POST /admin/support/anfrage – speichern und verschicken.
func (h *Handler) SupportRequestWeb(w http.ResponseWriter, r *http.Request) {
	if !kioskSameOrigin(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.supportAllowed(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "ungültige eingabe", http.StatusBadRequest)
		return
	}
	q := supportRequestFromForm(r)
	if msg := q.validate(); msg != "" {
		h.renderSupport(w, r, q, msg, "", "")
		return
	}
	// Ab hier zu Ende führen, auch wenn der Browser die Verbindung abbricht.
	ctx := context.WithoutCancel(r.Context())
	users, known := h.supportUserCount(ctx)
	if !known {
		users = -1
	}
	userID := ""
	if u := getUser(r); u != nil {
		userID = u.ID
	}
	id, err := h.storeSupportRequest(ctx, q, userID, pdh.Version(), users)
	if errors.Is(err, errSupportLimit) {
		h.renderSupport(w, r, q, supportErrLimit, "", "")
		return
	}
	if err != nil {
		componentLog("support").Error().Err(err).Msg("anfrage speichern")
		h.renderSupport(w, r, q, supportErrStore, "", "")
		return
	}
	var sendErr error
	if h.mailConfigured() {
		subject, html := supportMail(q, pdh.Version(), users)
		sendErr = h.sendMailReplyTo([]string{supportMailTo}, q.Email, subject, html)
	} else {
		sendErr = errors.New(supportNoMail)
	}
	result := "gesendet"
	if sendErr != nil {
		result = "fehler"
		componentLog("support").Warn().Err(sendErr).Msg("anfrage nicht verschickt")
	}
	h.finishSupportRequest(ctx, id, sendErr)
	http.Redirect(w, r, "/admin/support?ergebnis="+result+"&anfrage="+id, http.StatusSeeOther)
}

// ── Druck und PDF ───────────────────────────────────────────

var supportPrintTmpl = template.Must(template.New("support-print").Parse(`<!doctype html>
<html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}} – PDH</title>
<style>
body{font-family:system-ui,sans-serif;font-size:11pt;line-height:1.45;max-width:180mm;margin:0 auto;padding:16px}
h3{font-size:15pt}h4{font-size:12pt;margin:14px 0 6px;break-after:avoid}
table{border-collapse:collapse;width:100%}th,td{border:1px solid;padding:3px 6px;text-align:left;vertical-align:top}
.bar{display:flex;gap:8px;flex-wrap:wrap}.bar button{min-height:44px;padding:0 16px}
@media print{.bar{display:none}body{padding:0;max-width:none}}
@page{size:A4;margin:18mm}
</style></head><body>
<div class="bar"><button type="button" onclick="window.print()">Drucken</button><button type="button" onclick="window.close()">Schließen</button></div>
{{.HTML}}
</body></html>`))

// SupportPrintPage: GET /admin/support/druck/{doc} – Druckansicht ohne Rahmen.
func (h *Handler) SupportPrintPage(w http.ResponseWriter, r *http.Request) {
	if !h.supportAllowed(w, r) {
		return
	}
	d, ok := supportDocByKey(chi.URLParam(r, "doc"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := supportPrintTmpl.Execute(w, map[string]any{"Title": d.Title, "HTML": supportDocHTML(d.blocks(h.company(r.Context())))}); err != nil {
		componentLog("support").Error().Err(err).Msg("druckansicht")
	}
}

var supportPDFNames = map[string]string{"vertrag": "Supportvertrag-PDH.pdf", "haftung": "Haftungsausschluss-PDH.pdf"}

// SupportPDF: GET /admin/support/pdf/{doc}.
func (h *Handler) SupportPDF(w http.ResponseWriter, r *http.Request) {
	if !h.supportAllowed(w, r) {
		return
	}
	d, ok := supportDocByKey(chi.URLParam(r, "doc"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	raw, err := supportDocPDF(d.Title, d.blocks(h.company(r.Context())), time.Now())
	if err != nil {
		componentLog("support").Error().Err(err).Msg("pdf")
		http.Error(w, "PDF konnte nicht erzeugt werden", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+supportPDFNames[d.Key]+`"`)
	_, _ = w.Write(raw)
}
