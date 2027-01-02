package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"
	"pdh/internal/modules/document"
	"pdh/pkg/config"
)

// Taeglicher Bestellvorschlag: alle aktiven Ersatzteile unter
// Mindestbestand, je Einkaeufer (spare_parts.buyer_id) und Lieferant
// gruppiert, mit vorgeschlagener Bestellmenge. Hersteller und Lieferant
// sind getrennt - bestellt wird beim bevorzugten (sonst guenstigsten)
// freigegebenen Lieferanten aus spare_part_suppliers.

const (
	keyPurchaseEnabled      = "purchase_report_enabled"
	keyPurchaseTime         = "purchase_report_time"
	keyPurchaseWeekdaysOnly = "purchase_report_weekdays_only"
	keyPurchaseDefaultBuyer = "purchase_report_default_buyer"
	keyPurchaseLastRun      = "purchase_report_last_run"
	purchaseCronID          = "purchase-report"
)

// ConfigureMail setzt SMTP-/Public-URL-Konfiguration (siehe config.MailConfig).
func (h *Handler) ConfigureMail(cfg config.MailConfig) {
	h.mailMu.Lock()
	h.mailCfg = cfg
	h.mailMu.Unlock()
}

// mailConfig: aktuelle Mailkonfiguration (Momentaufnahme). Wer sendet, liest sie je
// Mail frisch – so gilt ein geänderter Versandweg ohne Neustart.
func (h *Handler) mailConfig() config.MailConfig {
	h.mailMu.RLock()
	defer h.mailMu.RUnlock()
	return h.mailCfg
}

// mailSendConfig: wie mailConfig, aber mit der gültigen Wahl „Anmeldung ohne geprüftes TLS“
// (gespeicherte Einstellung, siehe smtp_tls.go). Nur die Versandwege und die Anzeige der Wahl nutzen sie;
// alles, was nur Adressen braucht, bleibt bei mailConfig (keine Datenbankabfrage).
func (h *Handler) mailSendConfig() config.MailConfig {
	c := h.mailConfig()
	c.InsecureAuth = h.smtpInsecureAuth(c.InsecureAuth)
	return c
}

// PurchaseLine ist eine Position des Bestellvorschlags.
type PurchaseLine struct {
	PartID, PartNumber, Name, Manufacturer, SupplierPartNo, Unit string
	Stock, MinQty, OrderQty, UnitPrice, LineTotal                string
	Critical                                                     bool
	total                                                        float64
}

// PurchaseSupplierGroup sind die Positionen eines Lieferanten.
type PurchaseSupplierGroup struct {
	PartnerID, Name, OrderEmail, OrderPhone, CustomerNo, ShopURL, LeadTime string
	Lines                                                                  []PurchaseLine
	Total                                                                  string
	total                                                                  float64
}

// PurchaseBuyerGroup ist der Bestellvorschlag eines Einkaeufers.
type PurchaseBuyerGroup struct {
	BuyerID, BuyerName, BuyerEmail string
	Suppliers                      []*PurchaseSupplierGroup
	Positions                      int
	Total                          string
}

func roundUpTo(qty, step float64) float64 {
	if step <= 0 {
		return qty
	}
	return math.Ceil(qty/step-1e-9) * step
}

// suggestOrderQty: Bestellmenge (reorder_qty) - reicht sie nicht, um
// ueber den Mindestbestand zu kommen, wird die Fehlmenge aufgeschlagen;
// danach auf die Mindestabnahme des Lieferanten aufgerundet.
func suggestOrderQty(stock, minQty, reorderQty, supplierMin float64) float64 {
	qty := reorderQty
	if stock+qty <= minQty {
		qty = minQty - stock + reorderQty
	}
	if qty <= 0 {
		qty = math.Max(minQty-stock, 1)
	}
	if supplierMin > 0 && qty < supplierMin {
		qty = supplierMin
	}
	return roundUpTo(qty, 1)
}

func (h *Handler) appSetting(ctx context.Context, key, fallback string) string {
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&v); err != nil {
		return fallback
	}
	return v
}

func (h *Handler) setAppSetting(ctx context.Context, key, value string) error {
	_, err := h.db.Exec(ctx, `
		INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, key, value)
	return err
}

// buildPurchaseSuggestions liefert die Bestellvorschlaege je Einkaeufer.
// Teile ohne Einkaeufer landen beim Standard-Einkaeufer (falls gesetzt),
// sonst in einer Gruppe "Ohne Einkäufer".
func (h *Handler) buildPurchaseSuggestions(ctx context.Context) ([]*PurchaseBuyerGroup, error) {
	defaultBuyer := h.appSetting(ctx, keyPurchaseDefaultBuyer, "")
	rows, err := h.db.Query(ctx, `
		SELECT sp.id::text, sp.part_number, sp.name, sp.unit,
		       sp.stock_qty::float8, sp.min_qty::float8, sp.reorder_qty::float8, sp.critical_qty::float8, sp.price::float8,
		       COALESCE(sp.buyer_id::text, ''), COALESCE(NULLIF(mf.name, ''), sp.manufacturer, ''),
		       COALESCE(sup.partner_id::text, ''), COALESCE(sup.supplier_part_no, ''),
		       sup.price::float8, sup.min_order_qty::float8, sup.lead_time_days
		FROM spare_parts sp
		LEFT JOIN business_partners mf ON mf.id = sp.manufacturer_id
		LEFT JOIN LATERAL (
			SELECT s.partner_id, s.supplier_part_no, s.price, s.min_order_qty, s.lead_time_days
			FROM spare_part_suppliers s JOIN business_partners b ON b.id = s.partner_id
			WHERE s.part_id = sp.id AND b.active AND b.approval_status <> 'blocked'
			ORDER BY s.preferred DESC, s.price NULLS LAST, s.created_at
			LIMIT 1) sup ON true
		WHERE sp.active AND sp.min_qty > 0 AND sp.stock_qty <= sp.min_qty
		  -- Kanban-Teile bestellt der Regelkreis (leere Karten), nicht der Mindestbestand
		  AND NOT EXISTS (SELECT 1 FROM kanban_loops k WHERE k.part_id = sp.id AND k.active)
		ORDER BY sp.name`)
	if err != nil {
		return nil, err
	}
	type partRow struct {
		line      PurchaseLine
		buyerID   string
		partnerID string
		lead      *int
	}
	var parts []partRow
	partnerIDs := map[string]bool{}
	buyerIDs := map[string]bool{}
	for rows.Next() {
		var pr partRow
		var stock, minQty, reorder, critical, price float64
		var sPrice, sMin *float64
		if err := rows.Scan(&pr.line.PartID, &pr.line.PartNumber, &pr.line.Name, &pr.line.Unit,
			&stock, &minQty, &reorder, &critical, &price, &pr.buyerID, &pr.line.Manufacturer,
			&pr.partnerID, &pr.line.SupplierPartNo, &sPrice, &sMin, &pr.lead); err != nil {
			continue
		}
		if pr.buyerID == "" {
			pr.buyerID = defaultBuyer
		}
		unitPrice := price
		if sPrice != nil {
			unitPrice = *sPrice
		}
		supplierMin := 0.0
		if sMin != nil {
			supplierMin = *sMin
		}
		qty := suggestOrderQty(stock, minQty, reorder, supplierMin)
		pr.line.Stock, pr.line.MinQty, pr.line.OrderQty = formatQty(stock), formatQty(minQty), formatQty(qty)
		pr.line.UnitPrice = formatEuro(unitPrice)
		pr.line.total = qty * unitPrice
		pr.line.LineTotal = formatEuro(pr.line.total)
		pr.line.Critical = stock <= critical
		parts = append(parts, pr)
		if pr.partnerID != "" {
			partnerIDs[pr.partnerID] = true
		}
		if pr.buyerID != "" {
			buyerIDs[pr.buyerID] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Lieferanten-Stammdaten (Bestellkontakt, Kundennr., Shop-Link)
	suppliers := map[string]PurchaseSupplierGroup{}
	if len(partnerIDs) > 0 {
		ids := make([]string, 0, len(partnerIDs))
		for id := range partnerIDs {
			ids = append(ids, id)
		}
		prow, err := h.db.Query(ctx, `
			SELECT bp.id::text, bp.name,
			       COALESCE(NULLIF(bp.spare_parts_email, ''), NULLIF(bp.order_email, ''), bp.email),
			       COALESCE(NULLIF(bp.spare_parts_phone, ''), bp.phone), bp.customer_no,
			       COALESCE((SELECT l.url FROM business_partner_links l WHERE l.partner_id = bp.id AND l.kind = 'shop'
			                 ORDER BY l.created_at LIMIT 1), '')
			FROM business_partners bp WHERE bp.id::text = ANY($1)`, ids)
		if err == nil {
			for prow.Next() {
				var s PurchaseSupplierGroup
				if prow.Scan(&s.PartnerID, &s.Name, &s.OrderEmail, &s.OrderPhone, &s.CustomerNo, &s.ShopURL) == nil {
					suppliers[s.PartnerID] = s
				}
			}
			prow.Close()
		}
	}
	type buyerInfo struct{ name, email string }
	buyers := map[string]buyerInfo{}
	if len(buyerIDs) > 0 {
		ids := make([]string, 0, len(buyerIDs))
		for id := range buyerIDs {
			ids = append(ids, id)
		}
		brow, err := h.db.Query(ctx, `
			SELECT id::text, TRIM(first_name || ' ' || last_name), COALESCE(email, '')
			FROM users WHERE id::text = ANY($1) AND active`, ids)
		if err == nil {
			for brow.Next() {
				var id string
				var b buyerInfo
				if brow.Scan(&id, &b.name, &b.email) == nil {
					buyers[id] = b
				}
			}
			brow.Close()
		}
	}

	var result []*PurchaseBuyerGroup
	byBuyer := map[string]*PurchaseBuyerGroup{}
	bySupplier := map[string]*PurchaseSupplierGroup{}
	for _, pr := range parts {
		buyerKey := pr.buyerID
		if _, ok := buyers[buyerKey]; !ok {
			buyerKey = "" // Einkaeufer inaktiv/geloescht -> ohne Einkaeufer
		}
		bg := byBuyer[buyerKey]
		if bg == nil {
			bg = &PurchaseBuyerGroup{BuyerID: buyerKey, BuyerName: "Ohne Einkäufer"}
			if b, ok := buyers[buyerKey]; ok {
				bg.BuyerName, bg.BuyerEmail = b.name, b.email
			}
			byBuyer[buyerKey] = bg
			result = append(result, bg)
		}
		sKey := buyerKey + "|" + pr.partnerID
		sg := bySupplier[sKey]
		if sg == nil {
			if s, ok := suppliers[pr.partnerID]; ok {
				cp := s
				sg = &cp
			} else {
				sg = &PurchaseSupplierGroup{Name: "Kein Lieferant hinterlegt"}
			}
			bySupplier[sKey] = sg
			bg.Suppliers = append(bg.Suppliers, sg)
		}
		if pr.lead != nil {
			sg.LeadTime = strconv.Itoa(*pr.lead) + " Tage"
		}
		sg.Lines = append(sg.Lines, pr.line)
		sg.total += pr.line.total
		sg.Total = formatEuro(sg.total)
		bg.Positions++
	}
	for _, bg := range result {
		var t float64
		for _, s := range bg.Suppliers {
			t += s.total
		}
		bg.Total = formatEuro(t)
	}
	return result, nil
}

// ── Mailversand ──────────────────────────────────────────────

func (h *Handler) mailConfigured() bool {
	c := h.mailSendConfig()
	if h.mailViaGraph() {
		return c.From != "" && h.microsoftAppConfigured()
	}
	return c.Host != "" && c.From != ""
}

// smtpAuthFor waehlt das Anmeldeverfahren nach dem AUTH-Angebot des
// Servers: PLAIN, sonst LOGIN (z. B. Microsoft 365 / smtp.office365.com
// bietet nur LOGIN und XOAUTH2 an).
func smtpAuthFor(client *smtp.Client, c config.MailConfig) smtp.Auth {
	if ok, mechs := client.Extension("AUTH"); ok {
		offered := strings.Fields(strings.ToUpper(mechs))
		hasPlain, hasLogin := false, false
		for _, m := range offered {
			hasPlain = hasPlain || m == "PLAIN"
			hasLogin = hasLogin || m == "LOGIN"
		}
		if hasLogin && !hasPlain {
			return &loginAuth{user: c.User, password: c.Password}
		}
	}
	return &plainAuth{user: c.User, password: c.Password}
}

// plainAuth: SMTP AUTH PLAIN. Anders als smtp.PlainAuth verweigert es die
// Anmeldung ohne TLS nicht: ob verschlüsselt wird, bestimmt der Betreiber mit
// dem Verschlüsselungsmodus (starttls, tls oder none für einen Relais im Haus).
type plainAuth struct{ user, password string }

func (a *plainAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.password), nil
}

func (a *plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unerwartete SMTP-PLAIN-Rückfrage")
	}
	return nil, nil
}

// loginAuth: SMTP AUTH LOGIN (Benutzer und Passwort nacheinander, Base64
// erledigt net/smtp). Einen TLS-Zwang gibt es hier nicht: sendRawSMTP
// verschluesselt, sobald der Server STARTTLS anbietet oder der Modus tls ist.
type loginAuth struct {
	user, password string
}

func (a *loginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(fromServer))) {
	case "username:", "user name", "username":
		return []byte(a.user), nil
	case "password:", "password":
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("unerwartete SMTP-LOGIN-Rückfrage: %q", fromServer)
}

// errSMTPAuthPlain: Anmeldung ohne TLS wird nicht gesendet.
var errSMTPAuthPlain = errors.New("SMTP-Anmeldung verweigert: der Mailserver bietet kein TLS (STARTTLS) an. " +
	"Verschlüsselung auf starttls oder tls stellen; nur für ein Relais im Haus ohne TLS die TLS-Prüfung unter Verwaltung › Server › Security ausschalten")

// smtpLoopbackHost: der eigene Rechner (Mail-Brücke, lokales Relais) – dort geht nichts übers Netz.
func smtpLoopbackHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// smtpNeedsVerifiedTLS: Mit Anmeldung geht ohne Verschlüsselung (Modus none) nichts raus, außer ausdrücklich
// erlaubt (Einstellung „TLS-Prüfung ausgeschaltet“, früher PDH_SMTP_INSECURE) oder am eigenen Rechner. Modus starttls/tls prüfen das Zertifikat ohnehin.
func smtpNeedsVerifiedTLS(c config.MailConfig) bool {
	return c.User != "" && !c.InsecureAuth && !smtpLoopbackHost(c.Host)
}

// mailInsecureWarnings: Hinweise für die Server-Einstellungen, wo Kennwörter unverschlüsselt gehen.
func (h *Handler) mailInsecureWarnings() []string {
	c := h.mailSendConfig()
	var out []string
	if c.Host == "" || h.mailViaGraph() {
		return out
	}
	mode := strings.ToLower(strings.TrimSpace(c.TLSMode))
	if mode == "none" && c.User != "" && !smtpLoopbackHost(c.Host) {
		if c.InsecureAuth {
			out = append(out, "SMTP: Die TLS-Prüfung ist ausgeschaltet (Verwaltung › Server › Security). Das Kennwort kann im Netz mitgelesen werden.")
		} else {
			out = append(out, "SMTP: Verschlüsselung „none“ mit Anmeldung – der Versand wird abgewiesen, sobald der Server eine Anmeldung verlangt, aber kein geprüftes TLS bietet. Auf starttls oder tls stellen (oder bewusst die TLS-Prüfung unter Security ausschalten).")
		}
	}
	return out
}

type smtpTLSStep int

const (
	smtpTLSPlain         smtpTLSStep = iota // kein STARTTLS (wie bisher)
	smtpTLSVerified                         // STARTTLS mit Zertifikatsprüfung (Anmeldung folgt)
	smtpTLSOpportunistic                    // STARTTLS ohne Prüfung (nur Mitlesen erschweren)
	smtpTLSReject                           // Server will eine Anmeldung, bietet aber kein TLS
)

// smtpTLSChoice entscheidet im Modus „none“ nach der Antwort des Servers (EHLO) über TLS.
// Mit Anmeldung ohne Ausnahme (smtpNeedsVerifiedTLS): STARTTLS geprüft; ohne STARTTLS nur dann
// abweisen, wenn der Server überhaupt eine Anmeldung anbietet – sonst geht kein Kennwort raus.
func smtpTLSChoice(c config.MailConfig, startTLS, authOffered bool) smtpTLSStep {
	if smtpNeedsVerifiedTLS(c) {
		switch {
		case startTLS:
			return smtpTLSVerified
		case authOffered:
			return smtpTLSReject
		}
		return smtpTLSPlain
	}
	if startTLS {
		return smtpTLSOpportunistic
	}
	return smtpTLSPlain
}

// smtpRootCAs: zusätzliche Vertrauensanker für die TLS-Prüfung (nur Tests; sonst nil = System).
var smtpRootCAs *x509.CertPool

// smtpPortFor: eingetragener Port, sonst der übliche je Verschlüsselung
// (starttls 587, tls 465, none 25).
func smtpPortFor(c config.MailConfig) int {
	if c.Port != 0 {
		return c.Port
	}
	switch strings.ToLower(strings.TrimSpace(c.TLSMode)) {
	case "tls":
		return 465
	case "none":
		return 25
	}
	return 587
}

// mailAddrOnly: reine Adresse aus „Name <adresse>“ bzw. „adresse“ (Umschlag-Absender).
func mailAddrOnly(s string) string {
	s = strings.TrimSpace(s)
	if a, err := mail.ParseAddress(s); err == nil {
		return a.Address
	}
	return s
}

// sendRawSMTP liefert eine fertige Nachricht (Rohtext mit Kopfzeilen) über den
// SMTP-Weg des PDH aus – STARTTLS, implizites TLS (465) oder unverschlüsselt,
// mit und ohne Anmeldung. PDH-Mails (sendMail) und die Mail-Brücke für
// Nextcloud nutzen genau diese Funktion, damit sie sich gleich verhalten.
func (h *Handler) sendRawSMTP(from string, to []string, raw []byte) error {
	if h.testCopyActive(context.Background()) {
		return errTestCopyMail
	}
	if h.mailRawSMTPFn != nil {
		return h.mailRawSMTPFn(from, to, raw)
	}
	c := h.mailSendConfig()
	if c.Host == "" || c.From == "" {
		return errors.New("SMTP ist nicht konfiguriert (PDH_SMTP_HOST / PDH_SMTP_FROM)")
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(smtpPortFor(c)))
	tlsCfg := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12, RootCAs: smtpRootCAs}
	mode := strings.ToLower(strings.TrimSpace(c.TLSMode))

	var conn net.Conn
	var err error
	if mode == "tls" {
		conn, err = tls.DialWithDialer(&net.Dialer{Timeout: 20 * time.Second}, "tcp", addr, tlsCfg)
	} else {
		conn, err = net.DialTimeout("tcp", addr, 20*time.Second)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Minute))
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer client.Close()
	switch mode {
	case "tls":
		// schon verschlüsselt (implizites TLS)
	case "none":
		// Ohne Pflicht zu TLS trotzdem verschlüsseln, wenn der Server STARTTLS anbietet – so
		// geht kein Passwort im Klartext über die Leitung, wo TLS möglich ist. Das Zertifikat
		// wird dabei nicht geprüft (Relais im Haus tragen oft selbst ausgestellte).
		stOK, _ := client.Extension("STARTTLS")
		authOffered, _ := client.Extension("AUTH")
		switch smtpTLSChoice(c, stOK, authOffered) {
		case smtpTLSVerified:
			// Anmeldung nur über geprüftes TLS (Kennwort nie im Klartext, nie an ein falsches Zertifikat).
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("%w (Zertifikat des Mailservers nicht vertrauenswürdig?): %v", errSMTPAuthPlain, err)
			}
		case smtpTLSReject:
			// Der Server verlangt eine Anmeldung, bietet aber kein TLS: das Kennwort ginge im Klartext raus.
			return errSMTPAuthPlain
		case smtpTLSOpportunistic:
			opportunistic := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: true} //nolint:gosec // bewusst: nur Mitlesen verhindern
			if err := client.StartTLS(opportunistic); err != nil {
				return err
			}
		}
	default:
		if err := client.StartTLS(tlsCfg); err != nil {
			return err
		}
	}
	// Anmelden nur, wenn der Server AUTH anbietet (viele Relais im Haus tun das nicht).
	if ok, _ := client.Extension("AUTH"); ok && c.User != "" {
		if err := client.Auth(smtpAuthFor(client, c)); err != nil {
			return err
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(raw); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) {
			return err // der Server hat abgelehnt
		}
		return &mailUnclearError{err}
	}
	_ = client.Quit() // die Nachricht ist angenommen
	return nil
}

// sendMail verschickt eine HTML-Mail: über Microsoft Graph oder per SMTP
// (STARTTLS, implizites TLS oder unverschluesselt je nach PDH_SMTP_TLS).
// Mit Fußzeile der Firma (ohne auslösende Person, siehe sendMailBy).
func (h *Handler) sendMail(to []string, subject, html string) error {
	return h.sendMailBy(to, subject, html, "")
}

// sendMailRaw: Versand ohne Fußzeile; Absendername aus den Firmenstammdaten (nur SMTP –
// bei Graph bestimmt das Postfach den Namen).
func (h *Handler) sendMailRaw(to []string, subject, html string) error {
	return h.sendMailMessage(to, "", true, subject, html)
}

// sendMailReplyTo: wie sendMailRaw mit Antwortadresse, ohne Angaben aus den Stammdaten
// (Supportanfrage, support.go). replyTo muss eine einzelne Adresse sein.
func (h *Handler) sendMailReplyTo(to []string, replyTo, subject, html string) error {
	if !supportAddress(replyTo) {
		return errors.New("Antwortadresse ist keine gültige E-Mail-Adresse")
	}
	return h.sendMailMessage(to, replyTo, false, subject, html)
}

// sendMailMessage verschickt über Graph oder SMTP; companyName (Absendername aus den
// Stammdaten) gilt nur bei SMTP und wird auch erst dort gelesen. imgs: eingebettete Bilder der Signatur.
func (h *Handler) sendMailMessage(to []string, replyTo string, companyName bool, subject, html string, imgs ...mailImage) error {
	c := h.mailSendConfig()
	if h.mailViaGraph() {
		return h.sendMailGraphImages(context.Background(), to, subject, html, imgs, replyTo)
	}
	if !h.mailConfigured() {
		return errors.New("SMTP ist nicht konfiguriert (PDH_SMTP_HOST / PDH_SMTP_FROM)")
	}
	from := c.From
	if companyName && h.mailSpecFor(context.Background(), document.KindMailGeneral).Sender {
		from = mailFromHeader(c.From, h.company(context.Background()).Name)
	}
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n",
		from, strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z))
	if replyTo != "" {
		fmt.Fprintf(&msg, "Reply-To: %s\r\n", replyTo)
	}
	if len(imgs) > 0 {
		contentType, data, err := mailRelated(html, imgs)
		if err != nil {
			return err
		}
		fmt.Fprintf(&msg, "Content-Type: %s\r\n\r\n", contentType)
		msg.Write(data)
		return h.sendRawSMTP(mailAddrOnly(c.From), to, msg.Bytes())
	}
	msg.WriteString("Content-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(html))
	for len(enc) > 76 {
		msg.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	msg.WriteString(enc + "\r\n")
	return h.sendRawSMTP(mailAddrOnly(c.From), to, msg.Bytes())
}

// sendPurchaseReports verschickt je Einkaeufer eine Mail. Gruppen ohne
// Einkaeufer bzw. ohne E-Mail werden nicht versendet (erscheinen aber in
// der Web-Ansicht). Rueckgabe: Anzahl versendeter Mails.
func (h *Handler) sendPurchaseReports(ctx context.Context) (int, []string, error) {
	groups, err := h.buildPurchaseSuggestions(ctx)
	if err != nil {
		return 0, nil, err
	}
	sent := 0
	var problems []string
	for _, g := range groups {
		if g.BuyerEmail == "" {
			if g.Positions > 0 {
				problems = append(problems, fmt.Sprintf("%d Position(en) ohne Einkäufer/E-Mail (%s)", g.Positions, g.BuyerName))
			}
			continue
		}
		var body bytes.Buffer
		t, err := h.tmpl.Clone()
		if err != nil {
			return sent, problems, err
		}
		if err := t.ExecuteTemplate(&body, "purchase-report-mail", map[string]interface{}{
			"Group": g, "BaseURL": strings.TrimRight(h.mailConfig().PublicURL, "/"), "Date": time.Now().Format("02.01.2006"),
			"Logo": h.branding().PrintLogo, "BrandName": h.branding().AppName,
		}); err != nil {
			return sent, problems, err
		}
		subject := fmt.Sprintf("%s Bestellvorschlag %s – %d Position(en)", h.branding().AppName, time.Now().Format("02.01.2006"), g.Positions)
		if err := h.sendMail([]string{g.BuyerEmail}, subject, body.String()); err != nil {
			problems = append(problems, g.BuyerName+": "+err.Error())
			continue
		}
		sent++
	}
	_ = h.setAppSetting(ctx, keyPurchaseLastRun, fmt.Sprintf("%s · %d Mail(s)", time.Now().Format("02.01.2006 15:04"), sent))
	return sent, problems, nil
}

// purchaseCronSpec baut aus Uhrzeit (HH:MM) und Werktag-Option den
// Cron-Ausdruck; leer = deaktiviert.
func purchaseCronSpec(enabled bool, hhmm string, weekdaysOnly bool) string {
	if !enabled {
		return ""
	}
	t, err := time.Parse("15:04", strings.TrimSpace(hhmm))
	if err != nil {
		t, _ = time.Parse("15:04", "06:00")
	}
	days := "*"
	if weekdaysOnly {
		days = "1-5"
	}
	return fmt.Sprintf("%d %d * * %s", t.Minute(), t.Hour(), days)
}

// StartPurchaseReportSchedule plant den taeglichen Versand gemaess den
// App-Einstellungen ein (auch nach Aenderung der Einstellungen aufrufen).
func (h *Handler) StartPurchaseReportSchedule(ctx context.Context) {
	if h.db == nil || h.exportCron == nil {
		return
	}
	spec := purchaseCronSpec(h.appSetting(ctx, keyPurchaseEnabled, "1") == "1",
		h.appSetting(ctx, keyPurchaseTime, "06:00"), h.appSetting(ctx, keyPurchaseWeekdaysOnly, "1") == "1")
	if !h.mailConfigured() {
		spec = ""
		log.Info().Msg("bestellvorschlag: kein SMTP konfiguriert - automatischer versand inaktiv")
	}
	if err := h.exportCron.Schedule(purchaseCronID, spec, func() {
		runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		sent, problems, err := h.sendPurchaseReports(runCtx)
		if err != nil {
			log.Error().Err(err).Msg("bestellvorschlag fehlgeschlagen")
			return
		}
		log.Info().Int("sent", sent).Strs("problems", problems).Msg("bestellvorschlag versendet")
	}); err != nil {
		log.Error().Err(err).Str("spec", spec).Msg("bestellvorschlag einplanen fehlgeschlagen")
	}
}

// ── Web ──────────────────────────────────────────────────────

type PurchaseReportData struct {
	BaseData
	Groups         []*PurchaseBuyerGroup
	CanEdit        bool
	MailConfigured bool
	Enabled        bool
	Time           string
	WeekdaysOnly   bool
	DefaultBuyer   string
	LastRun        string
	Users          []UserOption
	OnlyMine       bool
	Message, Error string
}

func (h *Handler) PurchaseReportPage(w http.ResponseWriter, r *http.Request) {
	if !h.canViewPartners(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	data := PurchaseReportData{
		BaseData:       h.baseData(r, "directory", "Bestellvorschlag", "Einkauf"),
		CanEdit:        h.canEditPartners(r),
		MailConfigured: h.mailConfigured(),
		Enabled:        h.appSetting(ctx, keyPurchaseEnabled, "1") == "1",
		Time:           h.appSetting(ctx, keyPurchaseTime, "06:00"),
		WeekdaysOnly:   h.appSetting(ctx, keyPurchaseWeekdaysOnly, "1") == "1",
		DefaultBuyer:   h.appSetting(ctx, keyPurchaseDefaultBuyer, ""),
		LastRun:        h.appSetting(ctx, keyPurchaseLastRun, ""),
		OnlyMine:       q.Get("mine") == "1",
		Message:        q.Get("msg"),
		Error:          q.Get("err"),
	}
	groups, err := h.buildPurchaseSuggestions(ctx)
	if err != nil {
		data.Error = err.Error()
	}
	me := getUser(r).ID
	for _, g := range groups {
		if !data.OnlyMine || g.BuyerID == me {
			data.Groups = append(data.Groups, g)
		}
	}
	if data.CanEdit {
		data.Users = h.userOptions(ctx)
	}
	h.render(w, "purchase_report", data)
}

func (h *Handler) PurchaseReportSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canEditPartners(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	ctx := r.Context()
	hhmm := strings.TrimSpace(r.FormValue("time"))
	if _, err := time.Parse("15:04", hhmm); err != nil {
		http.Redirect(w, r, "/directory/purchase-report?err="+url.QueryEscape("Ungültige Uhrzeit"), http.StatusSeeOther)
		return
	}
	boolStr := func(k string) string {
		if r.FormValue(k) == "on" {
			return "1"
		}
		return "0"
	}
	var err error
	for k, v := range map[string]string{
		keyPurchaseEnabled: boolStr("enabled"), keyPurchaseTime: hhmm,
		keyPurchaseWeekdaysOnly: boolStr("weekdays_only"), keyPurchaseDefaultBuyer: strings.TrimSpace(r.FormValue("default_buyer")),
	} {
		if err == nil {
			err = h.setAppSetting(ctx, k, v)
		}
	}
	if err != nil {
		http.Redirect(w, r, "/directory/purchase-report?err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	h.StartPurchaseReportSchedule(context.Background())
	http.Redirect(w, r, "/directory/purchase-report?msg="+url.QueryEscape("Einstellungen gespeichert"), http.StatusSeeOther)
}

func (h *Handler) PurchaseReportSendWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canEditPartners(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	sent, problems, err := h.sendPurchaseReports(r.Context())
	target := "/directory/purchase-report?"
	switch {
	case err != nil:
		target += "err=" + url.QueryEscape(err.Error())
	case len(problems) > 0:
		target += "msg=" + url.QueryEscape(fmt.Sprintf("%d Mail(s) versendet", sent)) + "&err=" + url.QueryEscape(strings.Join(problems, " · "))
	default:
		target += "msg=" + url.QueryEscape(fmt.Sprintf("%d Mail(s) versendet", sent))
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// PartPurchasingWeb setzt den Einkaeufer eines Ersatzteils.
func (h *Handler) PartPurchasingWeb(w http.ResponseWriter, r *http.Request) {
	partID := chi.URLParam(r, "id")
	u := getUser(r)
	if !h.canEditPartners(r) && !h.rbac.HasPermissionForUser(u.ID, string(u.Role), "inventory.edit") {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	r.ParseForm()
	back := "/inventory/" + partID
	if _, err := h.db.Exec(r.Context(), `UPDATE spare_parts SET buyer_id = NULLIF($1, '')::uuid, updated_at = NOW() WHERE id = $2`,
		strings.TrimSpace(r.FormValue("buyer_id")), partID); err != nil {
		back += "?err=" + url.QueryEscape(friendlyDBError(err))
	}
	http.Redirect(w, r, withTab(back, "purchasing"), http.StatusSeeOther)
}
