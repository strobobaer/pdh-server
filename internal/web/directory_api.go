package web

// Schnittstelle domainctl ↔ PDH: die Adressen unter /api/directory/v1.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh"
)

const directoryBodyMax = 64 << 10

// DirectoryAPI: Router für /api/directory/v1. Jede Anfrage – auch an unbekannte Adressen – läuft zuerst
// durch directoryGate.
func (h *Handler) DirectoryAPI() http.Handler {
	rt := chi.NewRouter()
	rt.NotFound(func(w http.ResponseWriter, _ *http.Request) { directoryNotFound(w) })
	rt.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) { directoryNotFound(w) })
	rt.Get("/stand", h.directoryStandAPI)
	rt.Post("/benutzer", h.directoryCreateAPI)
	rt.Patch("/benutzer/{id}", h.directoryPatchAPI)
	rt.Put("/benutzer/{id}/verknuepfung", h.directoryLinkAPI)
	rt.Delete("/benutzer/{id}/verknuepfung", h.directoryUnlinkAPI)
	return h.directoryGate(rt)
}

// directoryGate: aus → 404; fremde Herkunft → 404 (auch mit richtigem Schlüssel); zu viele Fehlversuche → 429;
// falscher Schlüssel → 401; Schreiben am Spiegel oder während einer Wartung → 503.
func (h *Handler) directoryGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx := r.Context()
		if !h.directoryOn(ctx) || !directoryOriginOK(r, h.authNets(ctx)) {
			directoryNotFound(w)
			return
		}
		// eigene Zählung: Fehlversuche hier sperren keine Anmeldung derselben Adresse
		sender := "verzeichnis:" + senderKey(h.requestOrigin(r))
		now := time.Now()
		if until, err := h.throttle().Blocked(ctx, sender, now); err != nil {
			directoryFail(w, http.StatusServiceUnavailable, "Das PDH kann die Anfrage gerade nicht prüfen.", "")
			return
		} else if until.After(now) {
			w.Header().Set("Retry-After", strconv.Itoa(int(until.Sub(now).Seconds())+1))
			directoryFail(w, http.StatusTooManyRequests, "Zu viele falsche Schlüssel. Bitte später noch einmal.", "")
			return
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !directoryKeyMatches(h.getUpdateSetting(ctx, keyDirectoryKey, ""), strings.TrimSpace(key)) {
			if _, err := h.throttle().FailSender(ctx, sender, now); err != nil {
				componentLog("domainctl").Warn().Err(err).Msg("fehlversuch nicht gezählt")
			}
			componentLog("domainctl").Warn().Str("pfad", r.URL.Path).Msg("falscher oder fehlender schlüssel")
			directoryFail(w, http.StatusUnauthorized, "Schlüssel fehlt oder ist falsch.", "")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !h.directoryWritable() {
			directoryFail(w, http.StatusServiceUnavailable, "Dieser Server nimmt gerade keine Änderungen an (Spiegel oder Wartung).", "")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) directoryWritable() bool { return !h.Mirror().On && !h.MaintLocked() }

func directoryNotFound(w http.ResponseWriter) {
	directoryFail(w, http.StatusNotFound, "Nicht gefunden.", "")
}

func directoryJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func directoryFail(w http.ResponseWriter, status int, msg, field string) {
	body := map[string]string{"fehler": msg}
	if field != "" {
		body["feld"] = field
	}
	directoryJSON(w, status, body)
}

// directoryError: Fehler eines Schreibwegs als Antwort; Datenbanktexte bleiben im Protokoll.
func directoryError(w http.ResponseWriter, err error) {
	var de *dirError
	if errors.As(err, &de) {
		directoryFail(w, de.status, de.msg, de.field)
		return
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		directoryFail(w, http.StatusConflict, "Diesen Wert gibt es im PDH schon.", "")
		return
	}
	componentLog("domainctl").Error().Err(err).Msg("anfrage gescheitert")
	directoryFail(w, http.StatusInternalServerError, "Das hat im PDH nicht geklappt.", "")
}

// directoryBody liest das JSON einer Anfrage; unbekannte Felder sind ein Fehler, damit nichts still verfällt.
func directoryBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, directoryBodyMax))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var field string
		if msg := err.Error(); strings.HasPrefix(msg, `json: unknown field "`) {
			field = strings.TrimSuffix(strings.TrimPrefix(msg, `json: unknown field "`), `"`)
			directoryFail(w, http.StatusUnprocessableEntity, "Dieses Feld kann die Schnittstelle nicht ändern.", field)
			return false
		}
		directoryFail(w, http.StatusBadRequest, "Die Anfrage ist kein gültiges JSON.", "")
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		directoryFail(w, http.StatusBadRequest, "Die Anfrage ist kein gültiges JSON.", "")
		return false
	}
	return true
}

func (h *Handler) directoryStandAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, err := h.directoryUsers(ctx, h.db, "")
	if err != nil {
		directoryError(w, err)
		return
	}
	roles, err := h.directoryRoles(ctx, h.db)
	if err != nil {
		directoryError(w, err)
		return
	}
	groups, err := h.directoryGroups(ctx, h.db)
	if err != nil {
		directoryError(w, err)
		return
	}
	body, err := json.Marshal(struct {
		Schnittstelle int        `json:"schnittstelle"`
		Version       string     `json:"version"`
		Server        string     `json:"server"`
		Schreibbar    bool       `json:"schreibbar"`
		Benutzer      []dirUser  `json:"benutzer"`
		Rollen        []dirRole  `json:"rollen"`
		Gruppen       []dirGroup `json:"gruppen"`
	}{1, pdh.Version(), h.getUpdateSetting(ctx, keyDirectoryServer, ""), h.directoryWritable(), users, roles, groups})
	if err != nil {
		directoryError(w, err)
		return
	}
	etag := `"` + directoryKeyHash(string(body))[:32] + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}

func directoryReply(w http.ResponseWriter, status int, u dirUser) {
	w.Header().Set("ETag", `"`+u.Stand+`"`)
	directoryJSON(w, status, u)
}

// directoryChanged: nach einem gelungenen Schreibweg wie nach einer Änderung von Hand.
func (h *Handler) directoryChanged(_ context.Context, id string) {
	h.apiAcc.forget(id)
	h.forgetConstruction()
	ncSyncSoon()
}

func (h *Handler) directoryCreateAPI(w http.ResponseWriter, r *http.Request) {
	var in dirCreate
	if !directoryBody(w, r, &in) {
		return
	}
	u, created, err := h.directoryCreateUser(r.Context(), in)
	if err != nil {
		directoryError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		h.directoryChanged(r.Context(), u.ID)
	}
	directoryReply(w, status, u)
}

func (h *Handler) directoryPatchAPI(w http.ResponseWriter, r *http.Request) {
	var in dirPatch
	if !directoryBody(w, r, &in) {
		return
	}
	match := r.Header.Get("If-Match")
	stand := ""
	if len(match) > 2 && strings.HasPrefix(match, `"`) && strings.HasSuffix(match, `"`) {
		stand = match[1 : len(match)-1]
	}
	id := chi.URLParam(r, "id")
	u, err := h.directoryPatchUser(r.Context(), id, stand, in)
	if err != nil {
		directoryError(w, err)
		return
	}
	h.directoryChanged(r.Context(), u.ID)
	directoryReply(w, http.StatusOK, u)
}

func (h *Handler) directoryLinkAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kennung string `json:"kennung"`
	}
	if !directoryBody(w, r, &in) {
		return
	}
	u, err := h.directoryLinkUser(r.Context(), chi.URLParam(r, "id"), in.Kennung)
	if err != nil {
		directoryError(w, err)
		return
	}
	directoryReply(w, http.StatusOK, u)
}

func (h *Handler) directoryUnlinkAPI(w http.ResponseWriter, r *http.Request) {
	u, err := h.directoryUnlinkUser(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		directoryError(w, err)
		return
	}
	directoryReply(w, http.StatusOK, u)
}
