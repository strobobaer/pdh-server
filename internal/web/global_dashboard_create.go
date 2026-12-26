package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// globalBoardCreateInput ist die Eingabe fuer die drei Touch-Felder im
// Leitstand ("+ Neues Ticket" / "+ Neue Aufgabe" / "+ Neue Störung").
// Anlegen ist bewusst fuer jeden moeglich (keine Anmeldung, keine
// RFID-Karte) - anders als Annehmen/Fertig/Verwerfen/Warten, die
// weiterhin eine RFID-Bestaetigung durch Instandhaltung/IT-Personal
// voraussetzen. Wer tatsaechlich gemeldet hat, wird stattdessen ueber
// ReporterID (Pflicht-Auswahl aus der Mitarbeiterliste) und optional
// ReporterName (schriftlicher Override, z.B. fuer Besucher ohne
// PDH-Konto) festgehalten - technisch bleibt ReporterID der Ersteller in
// der Datenbank (created_by ist dort ein Pflichtfeld auf ein echtes
// Konto), ReporterName wird als Vermerk in der Beschreibung ergaenzt.
type globalBoardCreateInput struct {
	Type             string   `json:"type"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Priority         string   `json:"priority"`
	Symptoms         []string `json:"symptoms"`
	InfrastructureID string   `json:"infrastructure_id"`
	ReporterID       string   `json:"reporter_id"` // nur mit der Rückfall-Einstellung (Auswahl); sonst zählt die Person im Token oder die Karte
	RFIDUID          string   `json:"rfid_uid"`    // Nachweis per Karte, wenn niemand angemeldet ist
	ReporterName     string   `json:"reporter_name"`
	DueDate          string   `json:"due_date"`
	MaintenanceType  string   `json:"maintenance_type"`
	PlantStopped     bool     `json:"plant_stopped"` // „Anlage steht“ (Störung/Ticket) – Push-Alarm bis zur Annahme
	ConfirmDue       bool     `json:"confirm_due"`
}

func globalBoardCreateTypeAllowed(t string) bool {
	switch t {
	case "ticket", "task", "fault", "maintenance":
		return true
	default:
		return false
	}
}

// globalBoardCreateTypeRestricted gilt fuer Aufgaben und Wartungen: deren
// Anlegen im Leitstand obliegt Administratoren und Managern, anders als
// Ticket/Störung, die bewusst fuer jeden ohne Anmeldung moeglich bleiben.
func globalBoardCreateTypeRestricted(t string) bool {
	return t == "task" || t == "maintenance"
}

// globalBoardDescriptionWordCount liefert die Anzahl durch Leerraum
// getrennter Woerter - Grundlage fuer die Mindestlaenge der Beschreibung
// (mehr als drei sinnvolle Woerter statt eines Stichworts).
func globalBoardDescriptionWordCount(s string) int {
	return len(strings.Fields(s))
}

// GlobalDashboardCreate legt ueber die Touch-Felder im Leitstand einen
// neuen Vorgang an - fuer jeden ohne Anmeldung nutzbar. Infrastruktur
// (bei Ticket/Störung) und eine aussagekraeftige Beschreibung sind
// Pflicht, damit auch ohne RFID-Bestaetigung ein Mindestmass an
// verwertbarer Information ankommt.
func (h *Handler) GlobalDashboardCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	lang := ctxLang(r.Context())
	// Fremde Seite im Browser und Menge je Absender, bevor irgendetwas gelesen oder geschrieben wird
	if h.refuseForeignOrigin(w, r) {
		return
	}
	if !boardCreateMinute.allow(guestKey(r), time.Now()) {
		writeGlobalBoardError(w, http.StatusTooManyRequests, tr(lang, "Zu viele Meldungen – bitte kurz warten."))
		return
	}
	var in globalBoardCreateInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Ungültige Eingabe"))
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	in.Priority = strings.ToLower(strings.TrimSpace(in.Priority))
	in.InfrastructureID = strings.TrimSpace(in.InfrastructureID)
	in.ReporterID = strings.TrimSpace(in.ReporterID)
	in.ReporterName = strings.TrimSpace(in.ReporterName)
	in.DueDate = strings.TrimSpace(in.DueDate)
	if !globalBoardCreateTypeAllowed(in.Type) {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Unbekannter Vorgangstyp"))
		return
	}
	if globalBoardCreateTypeRestricted(in.Type) && !h.isGlobalBoardAdminOrManager(r) {
		writeGlobalBoardError(w, http.StatusForbidden, tr(lang, "Aufgaben und Wartungen können im Leitstand nur von Administratoren und Managern angelegt werden"))
		return
	}
	if titleLen := len([]rune(in.Title)); titleLen < 3 || titleLen > 255 {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Der Titel muss 3 bis 255 Zeichen lang sein"))
		return
	}
	if globalBoardDescriptionWordCount(in.Description) <= 3 {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Die Beschreibung muss aus mehr als drei Wörtern bestehen"))
		return
	}
	if in.Type != "task" && in.InfrastructureID == "" {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Bitte eine Infrastruktur auswählen"))
		return
	}
	if in.Priority == "" {
		in.Priority = "medium"
	}
	switch in.Priority {
	case "low", "medium", "high", "critical":
	default:
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Ungültige Priorität"))
		return
	}
	in.MaintenanceType = strings.TrimSpace(in.MaintenanceType)
	if in.Type == "maintenance" {
		switch in.MaintenanceType {
		case "preventive", "inspection", "calibration", "cleaning":
		default:
			writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Bitte einen gültigen Wartungstyp auswählen"))
			return
		}
	}

	// Wer meldet: immer die Person mit Nachweis (Sitzung, Kurzsitzung, Karte), nie ein freies Formularfeld
	reporter, status, msg := h.boardCreator(r, in.RFIDUID, in.ReporterID)
	if reporter == nil {
		writeGlobalBoardError(w, status, msg)
		return
	}
	// Anlage im Bau: für Personen ohne Zugang gesperrt (Projektmodus), auch hier
	if in.InfrastructureID != "" {
		if h.recordLocked(r.Context(), reporter.ID, string(reporter.Role), "infrastructure", in.InfrastructureID) {
			writeGlobalBoardError(w, http.StatusForbidden, tr(lang, msgBoardNoRight))
			return
		}
		if in.Type == "maintenance" && !h.recordPermFor(r.Context(), reporter.ID, string(reporter.Role), "maintenance.edit", "infrastructure", in.InfrastructureID) {
			writeGlobalBoardError(w, http.StatusForbidden, tr(lang, msgBoardNoRight))
			return
		}
	}
	var err error
	var dueDate *time.Time
	if in.DueDate != "" {
		parsed, parseErr := time.Parse("2006-01-02", in.DueDate)
		if parseErr != nil {
			writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Ungültiger Termin"))
			return
		}
		dueDate = &parsed
	}
	description := in.Description
	if in.ReporterName != "" {
		description = "Gemeldet von: " + in.ReporterName + "\n\n" + description
	}
	var infrastructureID *string
	if in.InfrastructureID != "" {
		infrastructureID = &in.InfrastructureID
	}
	// Termin auf einem freien Tag: erst nachfragen (zählt nicht zur Stundengrenze)
	answer := duedate.AnswerFrom(r, in.ConfirmDue)
	ticketIn := &tickets.CreateInput{Title: in.Title, Description: description, Priority: tickets.Priority(in.Priority),
		InfrastructureID: infrastructureID, DueDate: dueDate, Origin: recorigin.Web, KeepDue: in.PlantStopped}
	taskIn := &tasks.CreateTaskInput{Title: in.Title, Description: description, Priority: tasks.Priority(in.Priority),
		DueDate: in.DueDate, InfrastructureID: infrastructureID}
	maintIn := &maintenance.CreateTaskInput{Title: in.Title, Description: description, Type: maintenance.PlanType(in.MaintenanceType),
		InfrastructureID: in.InfrastructureID, Priority: maintenance.Priority(in.Priority), DueDate: in.DueDate}
	switch in.Type {
	case "ticket":
		err = h.tickets.CheckDue(r.Context(), ticketIn, answer)
	case "task":
		err = h.tasks.CheckDue(r.Context(), taskIn, answer)
	case "maintenance":
		err = h.maint.CheckDue(r.Context(), maintIn, answer)
	}
	if duedate.WriteFreeDay(w, err) {
		return
	}
	// Stundengrenze je meldender Person; die gemeinsame Grenze gilt nur für Wege ohne Sitzung und Karte
	// (Auswahl mit dem Rückfallschalter). Erst jetzt – ungültige Eingaben zählen nicht.
	now := time.Now()
	userKey := "u:" + reporter.ID
	hourly, okHour := boardCreateHourly.charge(userKey, now)
	if !okHour {
		writeGlobalBoardError(w, http.StatusTooManyRequests, tr(lang, "Zu viele Meldungen – bitte kurz warten."))
		return
	}
	noProof := h.sessionUser(r) == nil && in.RFIDUID == ""
	var allHourly time.Time
	if noProof {
		var okAll bool
		allHourly, okAll = boardCreateAll.charge("alle", now)
		if !okAll {
			boardCreateHourly.refundAt(userKey, hourly)
			writeGlobalBoardError(w, http.StatusTooManyRequests, tr(lang, "Zu viele Meldungen – bitte kurz warten."))
			return
		}
	}

	// Vorgaenge aus dem Leitstand sind nie zugewiesen - sie gehen an die Broker.
	var brokerKind, brokerID string
	switch in.Type {
	case "ticket":
		var t *tickets.Ticket
		t, err = h.tickets.Create(r.Context(), ticketIn, reporter.ID)
		if err == nil {
			brokerKind, brokerID = "ticket", t.ID
		}
	case "task":
		var tk *tasks.Task
		tk, err = h.tasks.Create(r.Context(), taskIn, reporter.ID)
		if err == nil && tk != nil {
			brokerKind, brokerID = "task", tk.ID
		}
	case "maintenance":
		var mt *maintenance.MaintenanceTask
		mt, err = h.maint.CreateTask(r.Context(), maintIn, reporter.ID)
		if err == nil && mt != nil {
			brokerKind, brokerID = "maintenance_task", mt.ID
		}
	case "fault":
		symptoms := make([]string, 0, len(in.Symptoms))
		for _, s := range in.Symptoms {
			if s = strings.TrimSpace(s); s != "" {
				symptoms = append(symptoms, s)
			}
		}
		var f *faults.Fault
		f, err = h.faults.Create(r.Context(), &faults.CreateFaultInput{
			Title: in.Title, Description: description, Severity: faults.Severity(in.Priority), Symptoms: symptoms,
			InfrastructureID: infrastructureID, Origin: recorigin.Web,
		}, reporter.ID)
		if err == nil {
			brokerKind, brokerID = "fault", f.ID
		}
	}
	if err != nil {
		boardCreateHourly.refundAt(userKey, hourly)
		if noProof {
			boardCreateAll.refundAt("alle", allHourly)
		}
		writeGlobalBoardError(w, http.StatusInternalServerError, tr(lang, "Vorgang konnte nicht angelegt werden"))
		return
	}
	if in.PlantStopped && (brokerKind == "fault" || brokerKind == "ticket") {
		h.markPlantStopped(r.Context(), brokerKind, brokerID, reporter.ID)
	}
	broker := ""
	if brokerID != "" {
		broker = h.dispatchToBrokers(r.Context(), brokerKind, brokerID, in.Title, in.Priority, h.infraName(r.Context(), infrastructureID), reporter.ID)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// id + Schlüssel: Fotos aus dem Assistenten nachreichen (record_photos.go)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "broker": brokerMessage(lang, broker),
		"id": brokerID, "kind": brokerKind, "photo_token": h.photoToken(brokerKind, brokerID, time.Now())})
}

// GlobalDashboardMaintenanceStart startet eine im Wartungsmodul bereits
// angelegte, noch offene Wartung direkt aus der Wartungs-Auswahl im
// Leitstand heraus - anders als das ad-hoc-Anlegen ueber die Touch-Felder
// (GlobalDashboardCreate) setzt dies eine Anmeldung sowie Admin/Manager-
// Rechte voraus, da hierueber eine bestehende Planung tatsaechlich
// begonnen wird.
func (h *Handler) GlobalDashboardMaintenanceStart(w http.ResponseWriter, r *http.Request) {
	lang := ctxLang(r.Context())
	if h.refuseForeignOrigin(w, r) {
		return
	}
	if !h.isGlobalBoardAdminOrManager(r) {
		writeGlobalBoardError(w, http.StatusForbidden, tr(lang, "Wartungen können im Leitstand nur von Administratoren und Managern gestartet werden"))
		return
	}
	user := h.sessionUser(r)
	if user == nil {
		writeGlobalBoardError(w, http.StatusUnauthorized, tr(lang, "Bitte anmelden"))
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" || !uuidInPathRe.MatchString(id) || len(id) != 36 {
		writeGlobalBoardError(w, http.StatusBadRequest, tr(lang, "Ungültige Wartung"))
		return
	}
	// Recht, Abteilung und Bau-Sperre am einzelnen Auftrag
	if !h.boardMayAct(r.Context(), user, "maintenance", id, "start") {
		writeGlobalBoardError(w, http.StatusForbidden, tr(lang, msgBoardNoRight))
		return
	}
	if err := h.maint.StartTask(r.Context(), id, user.ID); err != nil {
		writeGlobalBoardError(w, http.StatusInternalServerError, tr(lang, "Wartung konnte nicht gestartet werden"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// brokerMessage uebersetzt die Rueckmeldung von dispatchToBrokers fuer den
// Assistenten (im Verlauf bleibt sie deutsch).
func brokerMessage(lang, msg string) string {
	if names, ok := strings.CutPrefix(msg, "An Broker verteilt: "); ok {
		return tr(lang, "An Broker verteilt: %s", names)
	}
	if msg == "Kein Broker hinterlegt – Vorgang bleibt unzugewiesen" {
		return tr(lang, "Kein Broker hinterlegt – Vorgang bleibt unzugewiesen")
	}
	return msg
}
