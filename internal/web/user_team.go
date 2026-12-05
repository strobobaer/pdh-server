package web

import (
	"net/http"
	"net/url"
	"strings"

	"pdh/internal/core/users"
	"pdh/pkg/database"
)

// Vorgesetzte und die Konten ihrer direkten und indirekten Mitarbeitenden (users.manager_id). Ohne
// Verwaltungsrecht an diesem Konto (mayManageAccount) ändern sie nur Vor- und Nachname, Telefon,
// Abteilung, Vorgesetzten und die Dienst-Kennzeichen. Alles andere bleibt auf dem gespeicherten Stand –
// vor allem, womit man sich als die Person anmelden oder ihre Rechte ändern könnte. Beide Speicherwege
// (UserSaveWeb, UserMasterSaveWeb) gehen durch teamFieldsOK und schreiben nur die erlaubten Spalten.

// teamLockedField: Formularfeld, das für Vorgesetzte gesperrt ist.
type teamLockedField struct {
	key, label, stored string
	marker             string // nur Kästchen: dieses Feld ist immer dabei – fehlt dann key, ist der Haken weg
	box                bool
}

func boxValue(on bool) string {
	if on {
		return "on"
	}
	return ""
}

// teamLockedFields: alle gesperrten Felder mit ihrem gespeicherten Wert. Neue Felder im Reiter
// Stammdaten gehören hierher, außer Vorgesetzte sollen sie ausdrücklich ändern.
func teamLockedFields(u *users.User, m userMaster, nextcloudAdmin bool) []teamLockedField {
	return []teamLockedField{
		{key: "username", label: "Benutzername", stored: u.Username},
		{key: "email", label: "E-Mail", stored: u.Email},
		{key: "password", label: "Passwort"}, // leer = unverändert
		{key: "role", label: "Rolle", stored: string(u.Role)},
		{key: "rfid_uid", label: "RFID-Karte", stored: derefOr(u.RFIDUID, "")},
		{key: "nextcloud_user_id", label: "Nextcloud-Benutzer", stored: u.NextcloudUserID},
		{key: "nextcloud_admin", label: "Administrator in Nextcloud", stored: boxValue(nextcloudAdmin), box: true, marker: "nextcloud_admin_shown"},
		{key: "is_system_user", label: "Systemnutzer", stored: boxValue(u.IsSystemUser), box: true},
		{key: "personnel_no", label: "Personalnummer", stored: m.PersonnelNo},
		{key: "job_title", label: "Funktion / Stelle", stored: m.JobTitle},
		{key: "cost_center_id", label: "Kostenstelle", stored: m.CostCenterID},
		{key: "work_location", label: "Arbeitsort / Standort", stored: m.WorkLocation},
		{key: "entry_date", label: "Eintritt", stored: m.EntryDate},
		{key: "exit_date", label: "Austritt", stored: m.ExitDate},
		{key: "language", label: "Sprache", stored: m.Language},
		{key: "live_translate", label: "Live-Übersetzung", stored: boxValue(m.LiveTranslate), box: true, marker: "lt_submitted"},
		{key: "translate_lang", label: "Live-Übersetzung", stored: m.TranslateLang},
		{key: "notes", label: "Notizen (dienstlich)", stored: m.Notes},
		{key: "broker_tickets", label: "Broker für Tickets", stored: boxValue(m.BrokerTickets), box: true},
		{key: "broker_faults", label: "Broker für Störungen", stored: boxValue(m.BrokerFaults), box: true},
		{key: "broker_tasks", label: "Broker für Aufgaben", stored: boxValue(m.BrokerTasks), box: true},
		{key: "broker_maintenance", label: "Broker für Wartungen", stored: boxValue(m.BrokerMaintenance), box: true},
	}
}

// teamDenied: Beschriftung des ersten gesperrten Feldes, das die Anfrage ändern will ("" = keines).
// Ein fehlendes Feld ändert nichts, der gespeicherte Wert darf mitkommen (noch offenes altes Formular).
func teamDenied(form url.Values, fields []teamLockedField) string {
	norm := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	for _, f := range fields {
		sent := form[f.key]
		if _, ok := form[f.marker]; f.marker != "" && ok && len(sent) == 0 {
			sent = []string{""}
		}
		for _, v := range sent {
			if f.box && v != "on" {
				v = ""
			}
			if f.key == "password" && v != "" || norm(v) != norm(f.stored) {
				return f.label
			}
		}
	}
	// Terminal des Systembenutzers (Anmeldeart, freier Benutzer, Auswahl …): kein Feld davon
	for k := range form {
		if strings.HasPrefix(k, "terminal_") {
			return "Terminal"
		}
	}
	if _, ok := form["leitstand_id"]; ok {
		return "Leitstand"
	}
	return ""
}

// teamFieldsOK prüft das Formular eines Vorgesetzten, bevor etwas gespeichert wird. Bei einem
// gesperrten Feld mit anderem Wert antwortet sie mit 403 und dem Namen des Feldes.
func (h *Handler) teamFieldsOK(w http.ResponseWriter, r *http.Request, u *users.User) bool {
	m, err := h.loadUserMasterErr(r.Context(), u.ID)
	if err != nil {
		http.Error(w, database.UserError(err).Error(), http.StatusInternalServerError)
		return false
	}
	label := teamDenied(r.Form, teamLockedFields(u, m, h.userNextcloudAdmin(r.Context(), u.ID)))
	if label == "" {
		return true
	}
	componentLog("rechte").Info().Str("user", getUser(r).ID).Str("konto", u.ID).Str("feld", label).Msg("vorgesetzter: gesperrtes feld abgelehnt")
	http.Error(w, tr(h.requestLang(r), "„%s“ ändert bei dieser Person nur die Benutzerverwaltung. Es wurde nichts gespeichert.", label), http.StatusForbidden)
	return false
}

// saveTeamProfile speichert, was Vorgesetzte ändern dürfen. Fehlt ein Textfeld im Formular, bleibt sein
// Wert; ein fehlendes Kästchen heißt wie überall „kein Haken“.
func (h *Handler) saveTeamProfile(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !h.teamFieldsOK(w, r, u) {
		return
	}
	for k, dst := range map[string]*string{"first_name": &u.FirstName, "last_name": &u.LastName, "department": &u.Department, "phone": &u.Phone} {
		if _, ok := r.Form[k]; ok {
			*dst = strings.TrimSpace(r.FormValue(k))
		}
	}
	if u.FirstName == "" || u.LastName == "" {
		http.Error(w, tr(h.requestLang(r), "Vorname und Nachname sind Pflichtfelder"), http.StatusBadRequest)
		return
	}
	if _, ok := r.Form["manager_id"]; ok {
		managerID, err := h.validatedManagerID(r.Context(), u.ID, r.FormValue("manager_id"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		u.ManagerID = managerID
	}
	for k, dst := range map[string]*bool{"on_call_duty": &u.OnCallDuty, "shift_locksmith_1": &u.ShiftLocksmith1, "shift_locksmith_2": &u.ShiftLocksmith2,
		"sharpening": &u.Sharpening, "heating_fill": &u.HeatingFill, "shift_leader": &u.ShiftLeader} {
		*dst = r.FormValue(k) == "on"
	}
	if err := h.users.UpdateTeamProfile(r.Context(), u); err != nil {
		http.Error(w, database.UserError(err).Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// saveTeamPhones: dienstliche Rufnummern aus dem Reiter Stammdaten (nur gesendete Felder).
func (h *Handler) saveTeamPhones(r *http.Request, id string) error {
	val := func(k string) any {
		if _, ok := r.Form[k]; !ok {
			return nil
		}
		return strings.TrimSpace(r.FormValue(k))
	}
	_, err := h.db.Exec(r.Context(), `UPDATE users SET phone_internal = COALESCE($1::text, phone_internal), phone_mobile = COALESCE($2::text, phone_mobile),
		updated_at = NOW() WHERE id = $3::uuid`, val("phone_internal"), val("phone_mobile"), id)
	return database.UserError(err)
}
