package web

// SMTP: Anmeldung ohne geprüftes TLS (früher nur die Umgebungsvariable PDH_SMTP_INSECURE).
// Gültig ist die gespeicherte Einstellung smtp.insecure_auth in app_settings („on“ = TLS-Prüfung
// ausgeschaltet, „off“ = Prüfung an). Ist sie noch nicht gesetzt und steht PDH_SMTP_INSECURE in der
// Einstellungsdatei, wird die Wahl einmalig übernommen (mit Verlaufseintrag und Protokollzeile);
// danach zählt nur noch die gespeicherte Einstellung. Geändert wird sie auf der Seite Security
// (Recht system.security, nur überall).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	keySMTPInsecure = "smtp.insecure_auth" // on | off
	keySMTPHistory  = "smtp.tls_history"   // letzte Änderungen, eine je Zeile
	keySMTPAdopted  = "smtp.insecure_adopted" // gesetzt, wenn die Wahl aus PDH_SMTP_INSECURE übernommen wurde (bis zur eigenen Wahl)
	smtpHistoryMax  = 20
	smtpTLSCacheTTL = 10 * time.Second
	smtpTLSErrTTL   = 5 * time.Second
)

// smtpTLSCache: gespeicherte Wahl, je Server kurz zwischengespeichert (zwei Server teilen die Datenbank,
// ein anderer Server sieht eine Änderung also bis zu smtpTLSCacheTTL später). Die Datenbank wird nie unter
// der Sperre abgefragt; Fehler werden kurz zwischengespeichert, damit nicht jede Anfrage wartet.
type smtpTLSCache struct {
	mu       sync.Mutex
	at       time.Time // letzte erfolgreiche Abfrage
	errUntil time.Time // bis dahin nicht erneut versuchen (nach einem Fehler)
	loading  bool
	everRead bool // schon einmal erfolgreich gelesen
	known    bool // Eintrag vorhanden (beim letzten Lesen)
	on       bool
	gen      uint64 // zählt jedes forget(): ein davor begonnenes Lesen gilt danach nicht als frisch
}

func (c *smtpTLSCache) forget() {
	c.mu.Lock()
	c.at = time.Time{}
	c.errUntil = time.Time{}
	c.gen++
	c.mu.Unlock()
}

// value: Ergebnis aus dem Gedächtnis. Unter der Sperre aufrufen.
// Nie gelesen und kein Wert: geprüft (fail-closed), auch wenn PDH_SMTP_INSECURE gesetzt ist.
func (c *smtpTLSCache) value(env bool) bool {
	switch {
	case c.everRead && c.known:
		return c.on
	case c.everRead:
		return env // noch keine gespeicherte Wahl
	}
	return false
}

// smtpInsecureAuth: gilt „Anmeldung ohne geprüftes TLS“? env = Wert aus PDH_SMTP_INSECURE.
// Ohne Datenbank gilt der Wert der Umgebung. Bei einem Lesefehler bleibt der zuletzt bekannte gespeicherte
// Wert; wurde nie etwas gelesen, gilt „geprüft“ (nie ungeprüft aus Unsicherheit).
func (h *Handler) smtpInsecureAuth(env bool) bool {
	if h.db == nil {
		return env
	}
	c := &h.smtpTLS
	c.mu.Lock()
	now := time.Now()
	if c.loading || (!c.at.IsZero() && now.Sub(c.at) < smtpTLSCacheTTL) || now.Before(c.errUntil) {
		v := c.value(env)
		c.mu.Unlock()
		return v
	}
	c.loading = true
	gen := c.gen
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var v string
	err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keySMTPInsecure).Scan(&v)
	absent := errors.Is(err, pgx.ErrNoRows)
	adopted := false
	if absent && env && !h.Mirror().On {
		// Noch keine gespeicherte Wahl: PDH_SMTP_INSECURE einmalig übernehmen (nicht am Spiegel).
		adopted = h.smtpAdopt(ctx)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.loading = false
	// Während des Lesens gespeichert: Das Ergebnis ist überholt – at bleibt leer, der nächste Aufruf liest neu.
	defer func() {
		if c.gen != gen {
			c.at, c.errUntil = time.Time{}, time.Time{}
		}
	}()
	switch {
	case err == nil:
		c.everRead, c.known, c.on, c.at = true, true, v == "on", time.Now()
	case absent && adopted:
		c.everRead, c.known, c.on, c.at = true, true, true, time.Now()
	case absent:
		c.everRead, c.known, c.on, c.at = true, false, false, time.Now()
		if env && !h.Mirror().On {
			c.at = time.Time{} // Übernahme gescheitert oder ein anderer Server war schneller: bald neu lesen
			c.errUntil = time.Now().Add(smtpTLSErrTTL)
		}
	default:
		c.errUntil = time.Now().Add(smtpTLSErrTTL) // Lesefehler: letzten Wert behalten
	}
	return c.value(env)
}

// smtpAdopt schreibt die Wahl aus der Umgebung einmalig in die Einstellung. true = hier übernommen.
func (h *Handler) smtpAdopt(ctx context.Context) bool {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, 'on', NOW())
		ON CONFLICT (key) DO NOTHING`, keySMTPInsecure)
	if err != nil || tag.RowsAffected() != 1 {
		return false
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, 'PDH_SMTP_INSECURE', NOW())
		ON CONFLICT (key) DO NOTHING`, keySMTPAdopted); err != nil {
		return false
	}
	if err := smtpAppendHistory(ctx, tx, "übernommen aus PDH_SMTP_INSECURE – TLS-Prüfung ausgeschaltet", "System"); err != nil {
		return false
	}
	if err := tx.Commit(ctx); err != nil {
		return false
	}
	componentLog("sicherheit").Warn().Msg("smtp: PDH_SMTP_INSECURE einmalig als Einstellung übernommen – die TLS-Prüfung für den Mailversand ist ausgeschaltet; auf der Seite Security wieder einschaltbar")
	return true
}

// smtpAppendHistory hängt eine Zeile an den Verlauf (höchstens smtpHistoryMax Zeilen).
func smtpAppendHistory(ctx context.Context, tx pgx.Tx, what, who string) error {
	var old string
	_ = tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keySMTPHistory).Scan(&old)
	lines := splitNonEmpty(old)
	lines = append(lines, fmt.Sprintf("%s | %s | %s", time.Now().Format("02.01.2006 15:04"), who, what))
	if len(lines) > smtpHistoryMax {
		lines = lines[len(lines)-smtpHistoryMax:]
	}
	_, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, keySMTPHistory, strings.Join(lines, "\n"))
	return err
}

func splitNonEmpty(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// SMTPCard: Daten der Karte auf der Seite Security.
type SMTPCard struct {
	Show     bool     // SMTP ist eingerichtet oder die Prüfung ist ausgeschaltet
	Insecure bool     // TLS-Prüfung ausgeschaltet
	Adopted  bool     // aus PDH_SMTP_INSECURE übernommen (erste Verlaufszeile)
	History  []string // neueste zuerst
}

func (h *Handler) smtpCard(ctx context.Context) SMTPCard {
	c := h.mailSendConfig()
	card := SMTPCard{Insecure: c.InsecureAuth}
	card.Show = (c.Host != "" && c.Transport != "graph") || c.InsecureAuth
	if h.db == nil {
		return card
	}
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keySMTPHistory).Scan(&v); err == nil {
		lines := splitNonEmpty(v)
		for i := len(lines) - 1; i >= 0; i-- {
			card.History = append(card.History, lines[i])
		}
	}
	var ad string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keySMTPAdopted).Scan(&ad); err == nil && ad != "" {
		card.Adopted = true
	}
	return card
}

// SMTPTLSSave: POST /admin/security/smtp-tls (tls=verify|skip) – Recht system.security nur überall.
func (h *Handler) SMTPTLSSave(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.securityAllowed(w, r) {
		return
	}
	back := func(code string) {
		http.Redirect(w, r, "/admin/security?msg="+code+"#smtp-tls", http.StatusSeeOther)
	}
	if h.Mirror().On || h.db == nil {
		back("mirror")
		return
	}
	_ = r.ParseForm()
	val, what := "off", "TLS-Prüfung eingeschaltet"
	switch r.FormValue("tls") {
	case "verify":
	case "skip":
		if r.FormValue("confirm") != "on" {
			back("smtp_confirm")
			return
		}
		val, what = "on", "TLS-Prüfung ausgeschaltet (Anmeldung ohne geprüftes TLS erlaubt)"
	default:
		back("invalid")
		return
	}
	who := "unbekannt"
	if u := getUser(r); u != nil {
		who = u.Username
	}
	err := h.smtpSet(r.Context(), val, what, who)
	if err != nil {
		componentLog("sicherheit").Error().Err(err).Msg("smtp: tls-einstellung speichern")
		back("error")
		return
	}
	componentLog("sicherheit").Warn().Str("user", who).Str("smtp_insecure_auth", val).Msg("smtp: tls-prüfung geändert")
	if val == "on" {
		back("smtp_off")
		return
	}
	back("smtp_on")
}

// smtpSet speichert die Wahl (on|off) samt Verlaufszeile in einer Transaktion.
func (h *Handler) smtpSet(ctx context.Context, val, what, who string) error {
	defer h.smtpTLS.forget()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, keySMTPInsecure, val); err != nil {
		return err
	}
	// Ab jetzt ist es die eigene Wahl: der Hinweis „übernommen aus PDH_SMTP_INSECURE“ entfällt. Erneut übernommen
	// wird nicht, denn die Einstellung selbst bleibt gespeichert.
	if _, err = tx.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, keySMTPAdopted); err != nil {
		return err
	}
	if err = smtpAppendHistory(ctx, tx, what, who); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (h *Handler) smtpTLSRoutes(r chi.Router) {
	r.Post("/admin/security/smtp-tls", h.SMTPTLSSave)
}
