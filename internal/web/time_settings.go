package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"pdh/internal/core/users"
	"pdh/pkg/appsettings"
)

// permTimeAdmin: Zeiterfassung verwalten (Bereichsadministrator der Zeiterfassung, Migration 257).
const permTimeAdmin = "timetracking.admin"

var errRegularDayRange = errors.New("Die Regelarbeitszeit muss zwischen 1 und 16 Stunden liegen.")

var (
	regularDayDecimal = regexp.MustCompile(`^(\d{1,2})(?:[.,](\d{1,2}))?$`)
	regularDayClock   = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
)

// parseRegularDay: „8“, „7,5“, „7.5“ oder „7:30“ (Stunden) → Minuten; zwischen 1 und 16 Stunden,
// sonst errRegularDayRange.
func parseRegularDay(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	min := -1
	if m := regularDayClock.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		mm, _ := strconv.Atoi(m[2])
		if mm < 60 {
			min = h*60 + mm
		}
	} else if m := regularDayDecimal.FindStringSubmatch(s); m != nil {
		h, _ := strconv.Atoi(m[1])
		min = h * 60
		if m[2] != "" {
			f, _ := strconv.ParseFloat("0."+m[2], 64)
			min += int(f*60 + 0.5)
		}
	}
	if min < appsettings.MinTimeRegularDayMinutes || min > appsettings.MaxTimeRegularDayMinutes {
		return 0, errRegularDayRange
	}
	return min, nil
}

// fmtRegularDay: Minuten → „7:30“.
func fmtRegularDay(min int) string {
	return fmt.Sprintf("%d:%02d", min/60, min%60)
}

// timeAdminEverywhere: timetracking.admin gilt überall (nicht nur in einer Abteilung) – wie die
// Schranke gateEverywhere.
func (h *Handler) timeAdminEverywhere(r *http.Request) bool {
	u := getUser(r)
	if u == nil || h.rbac == nil {
		return false
	}
	if !h.rbac.HasPermissionForUser(u.ID, string(u.Role), permTimeAdmin) {
		return false
	}
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permTimeAdmin)
	return all || u.Role == users.RoleAdmin
}

// TimeSettingsWeb: POST /core/settings/time-web (regular_day) – Regelarbeitszeit je Tag, firmenweit.
func (h *Handler) TimeSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreTimeAdmin(r) { // wie der Abschnitt im Einstellbaum: auch nicht am Terminal und in der Kurzsitzung am Leitstand
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	back := "/core/settings?abschnitt=zeiterfassung&notice=" // neuer Rahmen: zurück zum Blatt im Einstellbaum
	min, err := parseRegularDay(r.FormValue("regular_day"))
	if err != nil {
		http.Redirect(w, r, back+url.QueryEscape(err.Error())+"#time", http.StatusSeeOther)
		return
	}
	if err := h.setUpdateSetting(r.Context(), appsettings.KeyTimeRegularDayMinutes, strconv.Itoa(min)); err != nil {
		componentLog("zeit").Error().Err(err).Msg("regelarbeitszeit speichern")
		http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, back+url.QueryEscape("Zeiterfassung: Einstellung gespeichert.")+"#time", http.StatusSeeOther)
}
