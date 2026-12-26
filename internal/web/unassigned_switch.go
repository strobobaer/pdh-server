package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Schalter „Vorgänge ohne Zuständigen für alle sichtbar“ (Anwender 26.12.2026). Aus (Vorgabe): Störungen,
// Tickets, Aufgaben und Wartungen ohne Person und Gruppe sieht, schließt und bebucht nur, wer das
// Ansichtsrecht hat, beteiligt ist oder sie verteilt (Broker). An: jede angemeldete Person. Abteilung der
// Rolle, Stammabteilung der Administratoren, Verbot an der Person und Bau-Sperre gelten in beiden Fällen.
// Wirkung allein über die Sicht (viewCond).
const unassignedSetting = "rights.unassigned_open"

var unassignedCache = struct {
	sync.Mutex
	on    bool
	gen   int       // zählt jedes Leeren: eine vorher begonnene Abfrage schreibt nicht zurück
	until time.Time // zehn Sekunden; ein zweiter Server im Verbund liest so den gespiegelten Stand
}{}

func unassignedCacheClear() {
	unassignedCache.Lock()
	unassignedCache.until = time.Time{}
	unassignedCache.gen++
	unassignedCache.Unlock()
}

// unassignedOpen: steht der Schalter auf „an“? Fehlt die Zeile oder ist sie nicht lesbar: nein.
func (h *Handler) unassignedOpen(ctx context.Context) bool {
	unassignedCache.Lock()
	on, until, gen := unassignedCache.on, unassignedCache.until, unassignedCache.gen
	unassignedCache.Unlock()
	if time.Now().Before(until) {
		return on
	}
	var v string // Abfrage ohne Sperre: eine langsame Datenbank darf nicht alle Anfragen aufreihen
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, unassignedSetting).Scan(&v); err != nil && !isNoRows(err) {
		componentLog("rechte").Error().Err(err).Msg("schalter rights.unassigned_open nicht lesbar – im Zweifel aus")
		return false
	}
	on = v == "on"
	unassignedCache.Lock()
	if unassignedCache.gen == gen {
		unassignedCache.on, unassignedCache.until = on, time.Now().Add(10*time.Second)
	}
	unassignedCache.Unlock()
	return on
}

// UnassignedSwitch: POST /admin/security/unassigned-open (open=on|"").
func (h *Handler) UnassignedSwitch(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.securityAllowed(w, r) {
		return
	}
	back := func(code string) {
		http.Redirect(w, r, "/admin/security?msg="+url.QueryEscape(code)+"#unassigned", http.StatusSeeOther)
	}
	if h.Mirror().On || h.db == nil {
		back("mirror")
		return
	}
	_ = r.ParseForm()
	value := "off"
	if r.FormValue("open") == "on" {
		value = "on"
	}
	var old *string
	if err := h.db.QueryRow(r.Context(), `
		WITH old AS (SELECT value FROM app_settings WHERE key = $1)
		INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
		RETURNING (SELECT value FROM old)`, unassignedSetting, value).Scan(&old); err != nil {
		componentLog("rechte").Error().Err(err).Msg("schalter rights.unassigned_open speichern")
		back("error")
		return
	}
	unassignedCacheClear()
	if (old != nil && *old == "on") == (value == "on") {
		back("saved")
		return
	}
	if u := getUser(r); u != nil {
		note := "„Vorgänge ohne Zuständigen für alle sichtbar“ umgeschaltet: " + map[string]string{"on": "Aus → An", "off": "An → Aus"}[value]
		authLog(r, true, "vorgang-sicht", "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), note)
		componentLog("rechte").Warn().Str("person", u.ID).Str("nachher", value).Msg("Vorgänge ohne Zuständigen umgeschaltet")
	}
	back("saved")
}
