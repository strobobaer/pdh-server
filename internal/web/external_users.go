package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/users"
)

// Zeitarbeitskräfte: abgespeckter Benutzerstamm ohne E-Mail-Pflicht.
//
// Eine Zeitarbeitskraft (users.is_external) hat Vorname, Nachname, Benutzername, Zeitarbeitsfirma, Abteilung,
// Rolle, Karte und Einsatzende – keine E-Mail, kein Telefon, keine Privatdaten. Die Anmeldeart (Kennwort,
// Karte oder beides) gilt auf jedem Weg, der ein Kennwort oder eine Karte prüft (auth_check.go ruft
// externalAllows). Nach dem Einsatzende (Ortstag, valid_until) ist das Konto gesperrt: Anmeldung abgewiesen,
// bestehende Sitzungen enden mit dem nächsten Aufruf (userByID), und der Tageslauf legt das Konto still.
// Rechte wie beim normalen Anlegen: „Benutzer verwalten“ und höherer Rang als die vergebene Rolle.

const (
	externalAgencyMax   = 100
	externalExpiryWarn  = 7 * 24 * time.Hour // Hinweis in der Liste: so viele Tage vor dem Einsatzende
	externalExpiryEvery = time.Hour          // Wie oft der Lauf nach abgelaufenen Konten sieht (der erste ist der Start)
)

// externalAllows: darf sich u jetzt mit Kennwort (card=false) bzw. Karte (card=true) anmelden? Für normale
// Konten immer ja (ihre Anmeldeart ist nicht eingeschränkt). why steht im Anmeldeprotokoll.
func externalAllows(u *users.User, card bool) (bool, string) {
	if u == nil || !u.IsExternal {
		return true, ""
	}
	if u.Expired() {
		return false, "einsatzende überschritten"
	}
	if card && !u.AllowsCard() {
		return false, "anmeldeart: nur kennwort"
	}
	if !card && !u.AllowsPassword() {
		return false, "anmeldeart: nur karte"
	}
	return true, ""
}

// externalDateField: Einsatzende für ein Datumsfeld (JJJJ-MM-TT) oder "".
func externalDateField(u *users.User) string {
	if u == nil || !u.IsExternal || u.ValidUntil == nil {
		return ""
	}
	return u.ValidUntil.Format("2006-01-02")
}

// externalExpiresText: „läuft ab am …“ in den 7 Tagen vor dem Einsatzende (und am Tag selbst), sonst "".
func externalExpiresText(lang string, u *users.User) string {
	if u == nil || !u.IsExternal || u.ValidUntil == nil || u.Expired() {
		return ""
	}
	if u.ValidUntil.Sub(users.Today()) > externalExpiryWarn {
		return ""
	}
	return fmt.Sprintf(tr(lang, "läuft ab am %s"), u.ValidUntil.Format("02.01.2006"))
}

// externalForm: die geprüften Eingaben des Formulars.
type externalForm struct {
	First, Last, Username, Agency, Department, Role string
	Mode, Password, Card                            string
	ValidUntil                                      time.Time
}

// externalRead liest und prüft das Formular. creating: Benutzername und Kennwort gehören dazu. msg: Fehlertext
// für die Person ("" = in Ordnung). current: bei Änderung das bestehende Konto.
func (h *Handler) externalRead(r *http.Request, creating bool, current *users.User) (f externalForm, msg string) {
	ctx := r.Context()
	f.First = strings.TrimSpace(r.FormValue("first_name"))
	f.Last = strings.TrimSpace(r.FormValue("last_name"))
	f.Username = strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	f.Agency = strings.TrimSpace(r.FormValue("agency_name"))
	f.Department = strings.TrimSpace(r.FormValue("department"))
	f.Role = strings.TrimSpace(r.FormValue("role"))
	f.Mode = strings.TrimSpace(r.FormValue("login_mode"))
	f.Password = r.FormValue("password")
	f.Card = strings.TrimSpace(r.FormValue("rfid_uid"))
	if current != nil && current.RFIDUID != nil && *current.RFIDUID != "" && f.Card == maskUID(*current.RFIDUID) {
		f.Card = *current.RFIDUID // Formular zeigt die Karte nur maskiert: unverändert lassen
	}
	if f.First == "" || f.Last == "" || f.Agency == "" || (creating && f.Username == "") {
		return f, "Vorname, Nachname, Benutzername und Zeitarbeitsfirma sind Pflichtfelder"
	}
	if utf8.RuneCountInString(f.First) > 100 || utf8.RuneCountInString(f.Last) > 100 || utf8.RuneCountInString(f.Agency) > externalAgencyMax {
		return f, "Eine Eingabe ist zu lang"
	}
	if creating {
		// Anmeldename = E-Mail ODER Benutzername: ein Benutzername mit „@“ könnte eine fremde E-Mail-Adresse
		// nachahmen und die Anmeldung mehrdeutig machen.
		if utf8.RuneCountInString(f.Username) > 50 || strings.ContainsAny(f.Username, "@ \t") {
			return f, "Der Benutzername darf höchstens 50 Zeichen haben und kein „@“ oder Leerzeichen enthalten"
		}
		var taken bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE lower(username) = $1 OR lower(email) = $1)`, f.Username).Scan(&taken); err != nil {
			return f, "Der Benutzername konnte nicht geprüft werden"
		}
		if taken {
			return f, "Dieser Benutzername ist schon vergeben"
		}
	}
	if !users.ValidLoginMode(f.Mode) {
		return f, "Bitte die Anmeldeart wählen (Kennwort, Karte oder beides)"
	}
	if f.Mode != users.LoginPassword {
		if f.Card == "" {
			// schon angelernte Karten der Person genügen (das Formular zeigt nur das alte Feld)
			var has bool
			if current != nil {
				_ = h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_cards WHERE user_id = $1::uuid)`, current.ID).Scan(&has)
			}
			if !has {
				return f, "Für die Anmeldung mit Karte bitte die Kartennummer eintragen"
			}
		}
		if utf8.RuneCountInString(f.Card) > authCardMax {
			return f, "Die Kartennummer ist zu lang"
		}
		var other bool
		self := ""
		if current != nil {
			self = current.ID
		}
		if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE upper(btrim(rfid_uid)) = upper(btrim($1)) AND ($2 = '' OR id::text <> $2))
				OR EXISTS(SELECT 1 FROM user_cards WHERE uid_hash = pdh_card_hash($1) AND ($2 = '' OR user_id::text <> $2))`,
			f.Card, self).Scan(&other); err != nil {
			return f, "Die Karte konnte nicht geprüft werden"
		}
		if other {
			return f, users.ErrCardTaken.Error() // sagt nie, bei wem
		}
	} else {
		f.Card = "" // nur Kennwort: eine Karte gilt hier nicht
	}
	if f.Mode != users.LoginCard {
		hasPassword := current != nil && current.PasswordHash != ""
		if f.Password == "" && !hasPassword {
			return f, "Für die Anmeldung mit Kennwort bitte ein Kennwort vergeben"
		}
	} else {
		f.Password = "" // nur Karte: kein Kennwort
	}
	vu, err := time.Parse("2006-01-02", strings.TrimSpace(r.FormValue("valid_until")))
	if err != nil {
		return f, "Bitte das Einsatzende eintragen"
	}
	if creating && vu.Before(users.Today()) {
		return f, "Das Einsatzende darf nicht in der Vergangenheit liegen"
	}
	f.ValidUntil = vu
	if f.Department != "" {
		known := false
		for _, d := range h.departmentNames(ctx) {
			if d == f.Department {
				known = true
				break
			}
		}
		if !known {
			return f, "Diese Abteilung gibt es nicht"
		}
	}
	if f.Role == "" {
		return f, "Bitte eine Rolle auswählen"
	}
	return f, ""
}

// externalRoleOK: darf die angemeldete Person diese Rolle vergeben? Wie beim normalen Anlegen: nur Rollen
// unter dem eigenen Rang, die Administratorrolle nur ein Administrator, und die Rolle muss es geben.
func (h *Handler) externalRoleOK(r *http.Request, role string) (bool, string) {
	roles, err := h.rbac.ListRoles(r.Context())
	if err != nil {
		return false, "Die Rollen konnten nicht gelesen werden"
	}
	found := false
	for _, ro := range roles {
		if ro.Key == role {
			found = true
			break
		}
	}
	if !found {
		return false, "Diese Rolle gibt es nicht"
	}
	if !h.outranksRole(r, role) {
		return false, "keine berechtigung für diese Rolle"
	}
	if users.Role(role) == users.RoleAdmin && !h.actorIsAdmin(r) {
		return false, "nur Administratoren dürfen die Admin-Rolle vergeben"
	}
	return true, ""
}

func externalParse(w http.ResponseWriter, r *http.Request) bool {
	if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return false
	}
	return true
}

// UserExternalCreateWeb: POST /users/external/save-web – Zeitarbeitskraft anlegen. Antwort: JSON {"id": …}.
func (h *Handler) UserExternalCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !externalParse(w, r) {
		return
	}
	if err := h.constructionGuardForm(r); err != nil {
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	// Anlegen bleibt wie bei normalen Benutzern der Benutzerverwaltung vorbehalten.
	if !h.canManageUsers(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	f, msg := h.externalRead(r, true, nil)
	if msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	if h.extraUserGuardRole(w, r, "", &f.Department, f.Role) { // Zusatz-Administrator: nur in Abteilungen seines Baums
		return
	}
	if ok, why := h.externalRoleOK(r, f.Role); !ok {
		http.Error(w, why, http.StatusForbidden)
		return
	}
	var card *string
	if f.Card != "" {
		card = &f.Card
	}
	vu := f.ValidUntil
	u, err := h.users.Register(r.Context(), &users.CreateUserInput{
		Username: f.Username, Password: f.Password, FirstName: f.First, LastName: f.Last, Role: users.Role(f.Role),
		Department: f.Department, RFIDUID: card,
		IsExternal: true, AgencyName: f.Agency, ValidUntil: &vu, LoginMode: f.Mode,
	})
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			http.Error(w, "Benutzername oder Karte sind schon vergeben", http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.addHistory(r.Context(), "user", u.ID, "create", "", "", "",
		"Zeitarbeitskraft angelegt (Firma "+f.Agency+", Einsatzende "+vu.Format("02.01.2006")+", Anmeldeart "+externalModeLabel(f.Mode)+")", getUser(r).ID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": u.ID})
}

// UserExternalSaveWeb: POST /users/{id}/external – Zeitarbeitskraft ändern (Name, Firma, Abteilung, Rolle,
// Anmeldeart, Karte, Einsatzende, neues Kennwort). Der Benutzername bleibt, E-Mail und Telefon gibt es nicht.
func (h *Handler) UserExternalSaveWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !externalParse(w, r) {
		return
	}
	cur, err := h.users.GetByID(ctx, id)
	if err != nil || cur == nil || !cur.IsExternal {
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			componentLog("benutzer").Error().Err(err).Str("user", id).Msg("zeitarbeitskraft laden")
		}
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if _, _, manage, _ := h.userAccess(r, id, string(cur.Role)); !manage {
		http.Error(w, "keine berechtigung, diesen Benutzer zu bearbeiten", http.StatusForbidden)
		return
	}
	back := func(msg string, e error) { userRedirect(w, r, id, "master", msg, e) }
	f, msg := h.externalRead(r, false, cur)
	if msg != "" {
		back("", errors.New(msg))
		return
	}
	if h.extraUserGuardRole(w, r, id, &f.Department, f.Role) { // Zusatz-Administrator: Person und neue Abteilung im eigenen Baum
		return
	}
	hadExtra := h.extraKindOf(ctx, id) != "" // nur wer eine Zusatzrolle trug, braucht danach ein Neuladen der Rechte
	role := cur.Role
	if f.Role != string(cur.Role) {
		if ok, why := h.externalRoleOK(r, f.Role); !ok {
			back("", errors.New(why))
			return
		}
		role = users.Role(f.Role)
	}
	var card *string
	if f.Card != "" {
		card = &f.Card
	}
	vu := f.ValidUntil
	upd := *cur
	upd.FirstName, upd.LastName, upd.Department, upd.Role = f.First, f.Last, f.Department, role
	upd.RFIDUID, upd.AgencyName, upd.ValidUntil, upd.LoginMode = card, f.Agency, &vu, f.Mode
	ok, err := h.users.UpdateExternal(ctx, &upd, f.Password)
	if err != nil {
		back("", err)
		return
	}
	if !ok {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if hadExtra {
		h.extraRefresh(ctx) // ein Abteilungswechsel entzieht die Zusatzrolle (Migration 430): Rechte neu laden
	}
	h.addHistory(ctx, "user", id, "update", "", "", "",
		"Zeitarbeitskraft geändert (Firma "+f.Agency+", Einsatzende "+vu.Format("02.01.2006")+", Anmeldeart "+externalModeLabel(f.Mode)+")", getUser(r).ID)
	back("Gespeichert.", nil)
}

func externalModeLabel(m string) string {
	switch m {
	case users.LoginCard:
		return "Karte"
	case users.LoginBoth:
		return "Kennwort und Karte"
	}
	return "Kennwort"
}

// externalExpireRun legt alle Zeitarbeitskräfte still, deren Einsatzende vor heute liegt (Ortstag), und
// vermerkt es im Verlauf der Person und im Server-Protokoll. Gibt die Zahl der gesperrten Konten zurück.
func (h *Handler) externalExpireRun(ctx context.Context) (int, error) {
	list, err := h.users.ExpireDue(ctx)
	if err != nil {
		return 0, err
	}
	for _, e := range list {
		h.addHistory(ctx, "user", e.ID, "update", "active", "true", "false",
			"Einsatzende "+e.ValidUntil.Format("02.01.2006")+" erreicht – Konto gesperrt", pdhSystemUserID)
		componentLog("benutzer").Info().Str("user", e.ID).Str("benutzer", e.Username).Str("firma", e.Agency).
			Msg("zeitarbeitskraft: einsatzende erreicht, konto gesperrt")
	}
	if len(list) > 0 {
		names := make([]string, 0, len(list))
		for _, e := range list {
			names = append(names, e.Name+" ("+e.Agency+")")
		}
		h.notifyAdmins(ctx, "Einsatzende erreicht, Konto gesperrt: "+strings.Join(names, ", "))
	}
	return len(list), nil
}

// StartExternalExpiry sperrt abgelaufene Zeitarbeitskräfte beim Start und danach stündlich (nur am aktiven
// Server, nicht in der Wartungssperre). Die Anmeldung ist auch ohne den Lauf schon ab dem Folgetag des
// Einsatzendes gesperrt (externalAllows, userByID); der Lauf legt das Konto still und hinterlässt den Vermerk.
func (h *Handler) StartExternalExpiry(ctx context.Context) {
	if h.db == nil || h.users == nil {
		return
	}
	run := func() {
		if h.maintSkip("zeitarbeit-ablauf") {
			return
		}
		c, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if _, err := h.externalExpireRun(c); err != nil {
			componentLog("benutzer").Error().Err(err).Msg("zeitarbeitskräfte: einsatzende prüfen")
		}
	}
	go func() {
		t := time.NewTimer(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
				t.Reset(externalExpiryEvery)
			}
		}
	}()
}
