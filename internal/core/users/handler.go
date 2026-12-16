package users

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"
	"pdh/internal/core/rbac"
	"pdh/pkg/middleware"
	"pdh/pkg/response"
)

type Handler struct {
	svc  *Service
	rbac *rbac.Service

	// Prüfer der Weboberfläche (internal/web/api_guard.go): Es gelten dieselben Regeln wie in der
	// Benutzerverwaltung, die Person kommt aus der Datenbank, nicht aus dem Rollen-Claim des Tokens.
	// status 0 = erlaubt, sonst Code und Text der Ablehnung. Ohne Prüfer wird abgelehnt.

	// ReadAllowed: Konto id lesen (leer = Liste aller Konten).
	ReadAllowed func(r *http.Request, id string) (status int, msg string)
	// RegisterAllowed: Konto anlegen; prüft die Eingabe und bereinigt sie (leere Kartennummer, Leerzeichen).
	RegisterAllowed func(r *http.Request, in *CreateUserInput) (status int, msg string)
	// DeactivateAllowed: Konto id deaktivieren; role ist die geprüfte Rolle des Kontos. release (bei Erfolg)
	// gibt eine Sperre frei, unter der Prüfung und Schreiben zusammen laufen; nach dem Schreiben aufrufen.
	DeactivateAllowed func(r *http.Request, id string) (role Role, release func(), status int, msg string)

	// LoginCheck prüft die Zugangsdaten mit Bremse gegen Raten und stellt das Token aus
	// (internal/web/auth_check.go, apiLoginCheck). status 0 = angemeldet, sonst Code und Text der
	// Ablehnung (401 falsch, 429 gebremst, 503 nicht möglich). Bei 429 nennt SetRetryAfter die Wartezeit.
	// Ohne Prüfer ist die Anmeldung nicht verfügbar – es gibt keinen Weg an der Bremse vorbei.
	LoginCheck func(r *http.Request, identifier, password string) (token string, u *User, status int, msg string)
	// LoginLog schreibt den Ausgang nach der Prüfung des Passwortstatus ins Anmeldeprotokoll
	// (internal/web/auth_check.go, apiLoginLog): ok = angemeldet, sonst reason. Ohne LoginLog eine
	// einfache Protokollzeile.
	LoginLog func(r *http.Request, ok bool, login string, u *User, reason string)
}

type retryAfterKey struct{}

// SetRetryAfter: LoginCheck meldet bei 429, wie lange die Person warten soll (Kopfzeile Retry-After).
func SetRetryAfter(r *http.Request, d time.Duration) {
	if p, ok := r.Context().Value(retryAfterKey{}).(*time.Duration); ok && p != nil {
		*p = d
	}
}

// msgNoPerm: eine Antwort für alle Ablehnungen – sie verrät nicht, ob es ein Konto gibt.
const msgNoPerm = "keine berechtigung"

func NewHandler(svc *Service, rb *rbac.Service) *Handler {
	return &Handler{svc: svc, rbac: rb}
}

// Routes - registriert alle User-Routen
func (h *Handler) Routes(jwtSecret string) chi.Router {
	r := chi.NewRouter()

	// Öffentliche Routen
	r.Post("/login", h.Login)
	// /register ist NICHT mehr oeffentlich: den ersten Administrator legt der
	// Einrichtungsassistent an, weitere Benutzer die Benutzerverwaltung.

	// Geschützte Routen
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth(jwtSecret))
		// Lesen: ReadAllowed (Benutzer verwalten oder das eigene Konto)
		r.Get("/", h.List)
		r.Get("/{id}", h.GetByID)
		// Konten ändern geht nur in der Oberfläche (Benutzerverwaltung, Mein Konto).

		// Nur mit "system.manage_users"-Berechtigung (frueher hart auf die
		// Rolle "admin" verdrahtet - jetzt ueber die Rollen-/Berechtigungs-
		// verwaltung konfigurierbar).
		r.Group(func(r chi.Router) {
			r.Use(h.rbac.RequirePermission("system.manage_users"))
			r.Delete("/{id}", h.Deactivate)
			r.Post("/register", h.Register)
		})
	})

	return r
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}

	if h.LoginCheck == nil {
		response.Error(w, http.StatusServiceUnavailable, "anmeldung nicht verfügbar")
		return
	}
	var wait time.Duration
	r = r.WithContext(context.WithValue(r.Context(), retryAfterKey{}, &wait))
	// Fehlversuche stehen im Protokoll, geschrieben von der Prüfung (checkPassword). Eine Antwort für
	// alle Gründe: Wer kein Konto hat, erfährt nicht, welche Namen es gibt.
	token, user, status, msg := h.LoginCheck(r, in.Email, in.Password)
	if status != 0 {
		if status == http.StatusTooManyRequests {
			secs := int((wait + time.Second - 1) / time.Second)
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
		response.Error(w, status, msg)
		return
	}
	if !user.IsSystemUser && h.svc.PasswordState(r.Context(), user.ID).Required() {
		// Pflichtwechsel (Erstanmeldung, vom Administrator gesetzt, abgelaufen): erst im Browser aendern
		if h.LoginLog != nil {
			h.LoginLog(r, false, in.Email, user, "passwortwechsel noetig")
		} else {
			log.Warn().Str("bereich", "auth").Str("verfahren", "api").Str("login", in.Email).Str("user", user.ID).Str("ip", r.RemoteAddr).Msg("anmeldung abgelehnt: passwortwechsel noetig")
		}
		response.Error(w, http.StatusForbidden, "passwort muss geändert werden – bitte zuerst im browser anmelden")
		return
	}
	if h.LoginLog != nil {
		h.LoginLog(r, true, in.Email, user, "")
	} else {
		log.Info().Str("bereich", "auth").Str("verfahren", "api").Str("login", in.Email).Str("user", user.ID).Str("ip", r.RemoteAddr).Msg("anmeldung erfolgreich")
	}

	response.JSON(w, http.StatusOK, map[string]interface{}{
		"token": token,
		"user":  user,
	})
}

func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	var in CreateUserInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		response.Error(w, http.StatusBadRequest, "ungültige eingabe")
		return
	}
	if h.RegisterAllowed == nil {
		response.Error(w, http.StatusForbidden, msgNoPerm)
		return
	}
	if code, msg := h.RegisterAllowed(r, &in); code != 0 {
		response.Error(w, code, msg)
		return
	}

	user, err := h.svc.Register(r.Context(), &in)
	if err != nil {
		response.Fail(w, http.StatusBadRequest, err) // z. B. Kennwort entspricht nicht der Richtlinie
		return
	}

	response.JSON(w, http.StatusCreated, user)
}

// readable beantwortet die Anfrage selbst, wenn die Person das Konto (leer = alle) nicht lesen darf.
func (h *Handler) readable(w http.ResponseWriter, r *http.Request, id string) bool {
	code, msg := http.StatusForbidden, msgNoPerm
	if h.ReadAllowed != nil {
		code, msg = h.ReadAllowed(r, id)
	}
	if code != 0 {
		response.Error(w, code, msg)
		return false
	}
	return true
}

func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	if !h.readable(w, r, "") {
		return
	}
	users, err := h.svc.List(r.Context())
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, users)
}

func (h *Handler) GetByID(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !h.readable(w, r, id) {
		return
	}
	user, err := h.svc.GetByID(r.Context(), id)
	if err != nil {
		response.Error(w, http.StatusNotFound, "benutzer nicht gefunden")
		return
	}
	response.JSON(w, http.StatusOK, user)
}

func (h *Handler) Deactivate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if h.DeactivateAllowed == nil {
		response.Error(w, http.StatusForbidden, msgNoPerm)
		return
	}
	role, release, code, msg := h.DeactivateAllowed(r, id)
	if release != nil {
		defer release()
	}
	if code != 0 {
		response.Error(w, code, msg)
		return
	}
	err := h.svc.Deactivate(r.Context(), id, role)
	if errors.Is(err, ErrRoleChanged) {
		response.Error(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		response.Fail(w, http.StatusInternalServerError, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]string{"status": "deaktiviert"})
}
