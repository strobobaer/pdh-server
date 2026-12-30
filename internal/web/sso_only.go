package web

// „Nur SSO“: die Kennwort-Anmeldung normaler Benutzer ist abgeschaltet (Entwurf 7.16 bis 7.18, Abschnitt 12).
// Dazu der Hintergrund-Prüflauf, der bei einem Ausfall des Anbieters die Kennwort-Anmeldung vorsichtig
// wieder öffnet (Festlegung F3).

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
)

const (
	ssoSettingOutageSince = "sso_outage_since"
	ssoSettingOutageOpen  = "sso_outage_open"
	ssoSettingOutageFails = "sso_outage_fails"
	ssoOutageMinFails     = 3
	ssoOutageAfter        = 5 * time.Minute
	ssoWatchEvery         = time.Minute
)

// ssoPasswordRules: Kennwort-Wege (method im Anmeldeprotokoll) und ob „Nur SSO“ sie sperrt.
// true = gilt (gesperrt bei „Nur SSO“), false = ausgenommen (Festlegung F1). Wächter-Test
// TestSSOPasswordMethodsListed: jeder Aufrufer von checkPassword & Co. steht hier.
var ssoPasswordRules = map[string]bool{
	"passwort":             true,  // Anmeldeseite
	"api":                  true,  // POST /api/v1/users/login
	"wartung":              true,  // Anmeldung während der Wartung (Inhaber müssen Ausnahme sein, 7.15)
	"override":             true,  // Override mit Benutzer und Kennwort ergibt ein volles Web-Token – gesperrt (Korrekturrunde 1; Karte bleibt)
	"passwort-aendern":     false, // Mein Konto: Kennwort ändern
	"karte-anlernen":       true,  // Karte am Terminal anlernen (user_cards.go): Kennwortabfrage, bei „Nur SSO“ nur für Ausnahmen
	ssoReauthMethod:        true,  // Bestätigung vor Verbinden/Lösen (sso_reauth.go): bei „Nur SSO“ nur für Ausnahmen
	saverUnlockMethod:      false, // Bildschirmschoner entsperren (F1)
	adminHomeMethod:        false, // Abteilung freigeben (admin_home.go): bestätigt nur die eigene, schon angemeldete Sitzung
	"connector-freigabe":   true,  // Claude verbinden (mcp_oauth.go): Freigabe mit Kennwort, bei „Nur SSO“ nur für Ausnahmen
	"ki-loeschung":         true,  // Löschantrag der KI bestätigen (mcp_delete.go): Kennwort jedes Mal, bei „Nur SSO“ nur Ausnahmen
	"cloudflare-geraete":   true,  // Zugang für Cloudflare-Geräte schalten, Personen zulassen (warp_page.go); wie „it-loeschung“
	"it-loeschung":         true,  // IT-Assets löschen oder vormerken (it_deletion_web.go); bei „Nur SSO“ nur Ausnahmen, sonst frische Anmeldung
	vaultMethod:            true,  // Kennwort-Tresor: Konto löschen, zweiten Faktor zurücksetzen (vault_people_web.go); bei „Nur SSO“ nur Ausnahmen, sonst frische Anmeldung
	hostTermPasswordMethod: true,  // Terminal zum Host: Kennwort vor jedem Öffnen; bei „Nur SSO“ nur Ausnahmen, sonst SSO-Neuanmeldung
}

// ssoMethodSubject: sperrt „Nur SSO“ dieses Verfahren? Unbekannte gelten als gesperrt; die Verfahren des
// Anlagenterminals („terminal-<art>“) sind ausgenommen.
func ssoMethodSubject(method string) bool {
	if strings.HasPrefix(method, "terminal-") {
		return false
	}
	v, ok := ssoPasswordRules[method]
	return !ok || v
}

// ssoEnvOff: PDH_AUTH_SSO_ONLY=off in der Prozess-Umgebung – der Notfallweg (7.18). Nur os.Getenv,
// nicht die Kopie in server_settings.
func ssoEnvOff() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("PDH_AUTH_SSO_ONLY")), "off")
}

// ssoOnlyFlag: der eingestellte Schalter (ohne Prüfung, ob ein Anbieter angeboten wird oder ein Ausfall besteht).
func (h *Handler) ssoOnlyFlag(ctx context.Context) bool {
	if ssoEnvOff() || h.db == nil {
		return false
	}
	// Fail-closed: Lässt sich der Schalter nicht lesen (Datenbankfehler), gilt er als AN. Nur „nicht gesetzt“ heißt aus.
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, ssoSettingOnly).Scan(&v); err != nil {
		if isNoRows(err) {
			return false
		}
		componentLog("sso").Error().Err(err).Msg("sso: schalter „nur sso“ nicht lesbar – gilt als eingeschaltet")
		return true
	}
	return v == "1"
}

// ssoOutageEnabled: „Kennwort bei Ausfall des Anbieters öffnen“ (Vorgabe an).
func (h *Handler) ssoOutageEnabled(ctx context.Context) bool {
	return h.appSetting(ctx, ssoSettingOutage, "1") != "0"
}

// ssoOutageOpen: Die Kennwort-Anmeldung ist wegen eines bestätigten Ausfalls geöffnet.
func (h *Handler) ssoOutageOpen(ctx context.Context) bool {
	return h.appSetting(ctx, ssoSettingOutageOpen, "") == "1" && h.ssoOutageEnabled(ctx)
}

// ssoOnly: „Nur SSO“ gilt gerade. Einzige Stelle, die den Schalter für die Sperre liest (7.18).
// Wirkt nur, solange ein Anbieter angeboten ist und kein bestätigter Ausfall besteht.
func (h *Handler) ssoOnly(ctx context.Context) bool {
	if !h.ssoOnlyFlag(ctx) {
		return false
	}
	// Fail-closed: Lese- oder Entschlüsselungsfehler der Anbieter und ein fehlender Anbieter öffnen nie still.
	// Geöffnet wird nur durch einen echten, vom Prüflauf erkannten Ausfall; sonst helfen die Ausnahmen oder PDH_AUTH_SSO_ONLY=off.
	// Ein offener Ausfall-Merker gilt nur, solange noch ein Anbieter angeboten wird; sonst bleibt das Kennwort zu.
	if len(h.ssoOffered(ctx)) == 0 {
		componentLog("sso").Error().Msg("sso: „Nur SSO“ ist an, aber kein Anbieter ist nutzbar (nicht lesbar, nicht entschlüsselbar oder abgeschaltet) – Kennwort bleibt gesperrt, nur Ausnahmen kommen herein")
		return true
	}
	return !h.ssoOutageOpen(ctx)
}

// ssoExempt: die Person darf sich bei „Nur SSO“ mit Kennwort anmelden.
func (h *Handler) ssoExempt(ctx context.Context, uid string) bool {
	var ex bool
	if err := h.db.QueryRow(ctx, `SELECT sso_password_exempt FROM users WHERE id = $1::uuid`, uid).Scan(&ex); err != nil {
		return false
	}
	return ex
}

// ssoPasswordDenied: Bei „Nur SSO“ gilt das Kennwort dieser Person auf diesem Weg nicht. Wird in
// verifyPassword vor dem Vergleich ausgewertet und hängt nicht von dessen Ergebnis ab.
func (h *Handler) ssoPasswordDenied(ctx context.Context, u *users.User, method string) bool {
	if u == nil || h.db == nil || u.IsSystemUser || !ssoMethodSubject(method) {
		return false
	}
	if !h.ssoOnly(ctx) {
		return false
	}
	return !h.ssoExempt(ctx, u.ID)
}

// ── Prüflauf bei Ausfall des Anbieters (F3) ───────────────────

var ssoWatchMu sync.Mutex

// StartSSOWatch startet den Hintergrund-Prüflauf. Er läuft nur am aktiven Server und nur, solange „Nur SSO“
// eingeschaltet ist; Anfragen von außen lösen nichts aus.
func (h *Handler) StartSSOWatch(ctx context.Context) {
	go func() {
		t := time.NewTicker(ssoWatchEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				func() {
					defer func() {
						if rec := recover(); rec != nil {
							componentLog("sso").Error().Interface("panic", rec).Msg("sso: prüflauf abgestürzt")
						}
					}()
					h.ssoWatchOnce(ctx, now)
				}()
			}
		}
	}()
}

// ssoProbe: ein Abruf der Discovery und des Schlüsselsatzes. nil = erreichbar (auch bei einer Antwort, die kein
// Ausfall ist). Als Ausfall (Outage) gilt nur ein Verbindungsfehler; HTTP 5xx zählt nur, wenn Discovery UND
// Schlüsselsatz so antworten. Der Token-Endpunkt wird nicht geprüft: ohne Anmeldung ließe sich nur eine ungültige
// Anfrage an den Anbieter schicken, die dort als Fehlversuch gezählt würde (steht so im Handbuch).
func (h *Handler) ssoProbe(ctx context.Context, p ssoProvider) error {
	if h.ssoProbeFn != nil {
		return h.ssoProbeFn(ctx, p)
	}
	pctx, cancel := context.WithTimeout(ctx, ssoHTTPTimeout+2*time.Second)
	defer cancel()
	jwks := ""
	d, err := ssoFetchDiscovery(pctx, p.Issuer)
	if err != nil {
		var fe *ssoFetchError
		if !errors.As(err, &fe) || fe.Outage || fe.Status < 500 {
			return err // Verbindungsfehler: Ausfall; alles andere: kein Ausfall
		}
		// Discovery meldet 5xx: nur zusammen mit dem Schlüsselsatz (Adresse aus dem Zwischenspeicher) ein Ausfall.
		ssoDiscCache.mu.Lock()
		if e := ssoDiscCache.m[p.ID+"|"+p.Issuer]; e != nil && e.disc != nil {
			jwks = e.disc.JWKSURI
		}
		ssoDiscCache.mu.Unlock()
		if jwks == "" || !ssoEndpointOK(p.Issuer, jwks) {
			return err // ohne bekannte Schlüsseladresse bleibt ein einzelnes 5xx ein Hinweis
		}
		derr := err
		if kerr := h.ssoProbeKeys(pctx, p, jwks); kerr != nil {
			var ke *ssoFetchError
			if errors.As(kerr, &ke) && (ke.Outage || ke.Status >= 500) {
				return &ssoFetchError{Outage: true, Status: fe.Status, Msg: "discovery und schlüssel melden einen fehler"}
			}
			return kerr
		}
		return derr
	}
	if !ssoEndpointOK(p.Issuer, d.JWKSURI) {
		return &ssoFetchError{Msg: "jwks-adresse nicht erlaubt"}
	}
	if kerr := h.ssoProbeKeys(pctx, p, d.JWKSURI); kerr != nil {
		var ke *ssoFetchError
		if errors.As(kerr, &ke) && ke.Status >= 500 && !ke.Outage {
			return kerr // nur der Schlüsselsatz meldet 5xx, die Discovery antwortet: kein Ausfall
		}
		return kerr
	}
	return nil
}

// ssoProbeKeys ruft den Schlüsselsatz ab.
func (h *Handler) ssoProbeKeys(ctx context.Context, p ssoProvider, jwks string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwks, nil)
	if err != nil {
		return &ssoFetchError{Msg: "adresse ungültig"}
	}
	resp, err := ssoClient().Do(req)
	if err != nil {
		return &ssoFetchError{Outage: ssoNetworkErr(err), Msg: "schlüssel nicht erreichbar"}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return &ssoFetchError{Status: resp.StatusCode, Msg: "schlüssel: anbieter meldet http " + strconv.Itoa(resp.StatusCode)}
	}
	return nil
}

// ssoWatchOnce: ein Durchlauf. Ausfall zählt nur bei Verbindungsfehler oder HTTP 5xx, und nur, wenn
// alle angebotenen Anbieter betroffen sind; geöffnet wird nach 5 Minuten durchgehend, geschlossen sofort.
func (h *Handler) ssoWatchOnce(ctx context.Context, now time.Time) {
	if h.db == nil || h.Mirror().On {
		return
	}
	ssoWatchMu.Lock()
	defer ssoWatchMu.Unlock()
	since := h.appSetting(ctx, ssoSettingOutageSince, "")
	open := h.appSetting(ctx, ssoSettingOutageOpen, "") == "1"
	reset := func() {
		if since != "" {
			_ = h.setAppSetting(ctx, ssoSettingOutageSince, "")
		}
		if h.appSetting(ctx, ssoSettingOutageFails, "") != "" {
			_ = h.setAppSetting(ctx, ssoSettingOutageFails, "")
		}
	}
	// Übersprungene Läufe (Wartung, Schalter aus, kein Anbieter) lassen keinen halben Ausfall stehen.
	if h.MaintLocked() {
		reset()
		return
	}
	if !h.ssoOnlyFlag(ctx) {
		reset()
		if open {
			_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "")
		}
		return
	}
	offered := h.ssoOffered(ctx)
	if len(offered) == 0 {
		// Kein Anbieter nutzbar (Secret unlesbar, Entra ungeprüft …): ein offener Ausfall-Merker wird zurückgesetzt, das
		// Kennwort ist dann wieder zu (nur Ausnahmen). Die Verwaltungsseite zeigt dazu einen Hinweis.
		reset()
		if open {
			_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "")
			componentLog("sso").Warn().Msg("sso: kein anbieter nutzbar – ausfall-merker zurückgesetzt, kennwort-anmeldung wieder geschlossen")
		}
		return
	}
	down := 0
	for _, p := range offered {
		if err := h.ssoProbe(ctx, p); err != nil && ssoIsOutage(err) {
			down++
		}
	}
	if down < len(offered) { // mindestens ein Anbieter antwortet: kein Ausfall
		reset()
		if open {
			_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "")
			componentLog("sso").Warn().Msg("sso: anbieter wieder erreichbar – kennwort-anmeldung wieder geschlossen")
			h.ssoOutageNotify(ctx, "Der Anmeldeanbieter ist wieder erreichbar. „Nur SSO“ gilt wieder – die Kennwort-Anmeldung ist wieder geschlossen (Ausnahmen gelten weiter).")
		}
		return
	}
	fails, _ := strconv.Atoi(h.appSetting(ctx, ssoSettingOutageFails, "0"))
	fails++
	_ = h.setAppSetting(ctx, ssoSettingOutageFails, strconv.Itoa(fails))
	if since == "" {
		_ = h.setAppSetting(ctx, ssoSettingOutageSince, now.UTC().Format(time.RFC3339))
		componentLog("sso").Warn().Msg("sso: anbieter nicht erreichbar – beobachte weiter")
		return
	}
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		_ = h.setAppSetting(ctx, ssoSettingOutageSince, now.UTC().Format(time.RFC3339))
		return
	}
	// Mindestens ssoOutageMinFails Fehlversuche in Folge und mindestens 5 Minuten – ein einzelner Aussetzer öffnet nichts.
	if !open && h.ssoOutageEnabled(ctx) && now.Sub(t) >= ssoOutageAfter && fails >= ssoOutageMinFails {
		_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "1")
		componentLog("sso").Warn().Time("seit", t).Msg("sso: anbieter seit über 5 minuten nicht erreichbar – kennwort-anmeldung geöffnet")
		h.ssoOutageNotify(ctx, "Der Anmeldeanbieter ist seit mehr als 5 Minuten nicht erreichbar. Die Kennwort-Anmeldung ist deshalb wieder geöffnet. Sie schließt von selbst, sobald der Anbieter wieder antwortet.")
	}
}

func (h *Handler) ssoOutageNotify(ctx context.Context, body string) {
	if h.ssoNoticeFn != nil {
		h.ssoNoticeFn(body)
		return
	}
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	ids := h.ssoHolders(nctx)
	if len(ids) == 0 {
		ids = h.adminIDs(nctx)
	}
	h.systemNotify(nctx, ids, "Anmeldung per SSO: "+body)
}
