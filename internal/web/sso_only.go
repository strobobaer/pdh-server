package web

// „Nur SSO“: die Kennwort-Anmeldung normaler Benutzer ist abgeschaltet (Entwurf 7.16 bis 7.18, Abschnitt 12).
// Dazu der Hintergrund-Prüflauf, der bei einem Ausfall des Anbieters die Kennwort-Anmeldung vorsichtig
// wieder öffnet (Festlegung F3).

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
)

const (
	ssoSettingOutageSince = "sso_outage_since"
	ssoSettingOutageOpen  = "sso_outage_open"
	ssoOutageAfter        = 5 * time.Minute
	ssoWatchEvery         = time.Minute
)

// ssoPasswordRules: Kennwort-Wege (method im Anmeldeprotokoll) und ob „Nur SSO“ sie sperrt.
// true = gilt (gesperrt bei „Nur SSO“), false = ausgenommen (Festlegung F1). Wächter-Test
// TestSSOPasswordMethodsListed: jeder Aufrufer von checkPassword & Co. steht hier.
var ssoPasswordRules = map[string]bool{
	"passwort":         true,  // Anmeldeseite
	"api":              true,  // POST /api/v1/users/login
	"wartung":          true,  // Anmeldung während der Wartung (Inhaber müssen Ausnahme sein, 7.15)
	"override":         false, // Anlagenterminal: Override mit Benutzer und Kennwort (F1)
	"passwort-aendern": false, // Mein Konto: Kennwort ändern
	saverUnlockMethod:  false, // Bildschirmschoner entsperren (F1)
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
	return h.appSetting(ctx, ssoSettingOnly, "0") == "1"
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
	if len(h.ssoOffered(ctx)) == 0 {
		componentLog("sso").Warn().Msg("sso: „Nur SSO“ ist an, aber kein Anbieter wird angeboten – Kennwort-Anmeldung bleibt offen")
		return false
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

// ssoProbe: ein Abruf der Discovery. nil = erreichbar (auch bei einer Antwort, die kein Ausfall ist).
func (h *Handler) ssoProbe(ctx context.Context, p ssoProvider) error {
	if h.ssoProbeFn != nil {
		return h.ssoProbeFn(ctx, p)
	}
	pctx, cancel := context.WithTimeout(ctx, ssoHTTPTimeout+2*time.Second)
	defer cancel()
	_, err := ssoFetchDiscovery(pctx, p.Issuer)
	return err
}

// ssoWatchOnce: ein Durchlauf. Ausfall zählt nur bei Verbindungsfehler oder HTTP 5xx, und nur, wenn
// alle angebotenen Anbieter betroffen sind; geöffnet wird nach 5 Minuten durchgehend, geschlossen sofort.
func (h *Handler) ssoWatchOnce(ctx context.Context, now time.Time) {
	if h.db == nil || h.Mirror().On || h.MaintLocked() {
		return
	}
	ssoWatchMu.Lock()
	defer ssoWatchMu.Unlock()
	since := h.appSetting(ctx, ssoSettingOutageSince, "")
	open := h.appSetting(ctx, ssoSettingOutageOpen, "") == "1"
	if !h.ssoOnlyFlag(ctx) {
		if since != "" || open {
			_ = h.setAppSetting(ctx, ssoSettingOutageSince, "")
			_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "")
		}
		return
	}
	offered := h.ssoOffered(ctx)
	if len(offered) == 0 {
		return
	}
	down := 0
	for _, p := range offered {
		if err := h.ssoProbe(ctx, p); err != nil && ssoIsOutage(err) {
			down++
		}
	}
	if down < len(offered) { // mindestens ein Anbieter antwortet: kein Ausfall
		if since != "" {
			_ = h.setAppSetting(ctx, ssoSettingOutageSince, "")
		}
		if open {
			_ = h.setAppSetting(ctx, ssoSettingOutageOpen, "")
			componentLog("sso").Warn().Msg("sso: anbieter wieder erreichbar – kennwort-anmeldung wieder geschlossen")
			h.ssoOutageNotify(ctx, "Der Anmeldeanbieter ist wieder erreichbar. „Nur SSO“ gilt wieder – die Kennwort-Anmeldung ist wieder geschlossen (Ausnahmen gelten weiter).")
		}
		return
	}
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
	if !open && h.ssoOutageEnabled(ctx) && now.Sub(t) >= ssoOutageAfter {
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
	ids := h.usersWithPerm(nctx, "system.sso", "")
	if len(ids) == 0 {
		ids = h.adminIDs(nctx)
	}
	h.systemNotify(nctx, ids, "Anmeldung per SSO: "+body)
}
