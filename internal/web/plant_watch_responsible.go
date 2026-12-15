package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// „Zuständig“ unter den Karten der Schnellübersicht: das Feld „Verantwortlich“ der Anlage
// (Migration 127). Ohne eigene Angabe gilt die Person des nächsten übergeordneten Elements.
// Ein Ticket aus einer nOK-Meldung wird der wirksamen Person zugewiesen.

// watchResp: eigene und wirksame zuständige Person einer Anlage.
type watchResp struct {
	Own, OwnName string // Angabe an der Anlage selbst
	Name, From   string // wirksame Person; From = Element, von dem sie geerbt ist
	Inactive     bool   // die wirksame Person ist gesperrt
}

// watchRespFor: zuständige Personen der Karten in einer Abfrage.
func (h *Handler) watchRespFor(ctx context.Context, ids []string) map[string]watchResp {
	out := map[string]watchResp{}
	if len(ids) == 0 || h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT i.id::text, COALESCE(i.responsible_to::text, ''), COALESCE(TRIM(o.first_name || ' ' || o.last_name), ''),
			COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), COALESCE(NOT u.active, FALSE),
			CASE WHEN x.source_id <> i.id THEN COALESCE(s.name, '') ELSE '' END
		FROM infrastructure i
		LEFT JOIN users o ON o.id = i.responsible_to
		LEFT JOIN infrastructure_responsible x ON x.infrastructure_id = i.id
		LEFT JOIN users u ON u.id = x.responsible_to
		LEFT JOIN infrastructure s ON s.id = x.source_id
		WHERE i.id = ANY($1::text[]::uuid[])`, ids)
	if err != nil {
		componentLog("schnelluebersicht").Warn().Err(err).Msg("zustaendige laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var x watchResp
		if rows.Scan(&id, &x.Own, &x.OwnName, &x.Name, &x.Inactive, &x.From) == nil {
			out[id] = x
		}
	}
	return out
}

// nokAssignee: wirksame zuständige Person der Anlage, "" = keine oder gesperrt.
func nokAssignee(ctx context.Context, tx pgx.Tx, infraID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT u.id::text FROM infrastructure_responsible x
		JOIN users u ON u.id = x.responsible_to AND u.active
		WHERE x.infrastructure_id = $1::uuid`, infraID).Scan(&id)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	return id, err
}

// PlantWatchResponsibleWeb: POST /plant-watch/{id}/responsible (infra, responsible_to, from, only).
// Speichern darf nur, wer die Anlage bearbeiten darf (infrastructure.edit in ihrer Abteilung,
// Bau-Sperre). from = Angabe beim Öffnen; wurde sie inzwischen geändert, gibt es 409.
func (h *Handler) PlantWatchResponsibleWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	lang := h.requestLang(r)
	uid := getUser(r).ID
	if !h.canViewInfra(r) || uid == "" {
		infraForbidden(w)
		return
	}
	r.ParseForm()
	infraID := r.FormValue("infra")
	to := strings.TrimSpace(r.FormValue("responsible_to"))
	from := strings.TrimSpace(r.FormValue("from"))
	var b *watchBoard
	for _, x := range h.watchBoards(ctx, uid, h.canManageWatch(r)) {
		if x.ID == chi.URLParam(r, "id") {
			x := x
			b = &x
		}
	}
	if b == nil {
		http.Error(w, tr(lang, "Übersicht nicht gefunden oder nicht freigegeben"), http.StatusNotFound)
		return
	}
	h.loadWatchContent(ctx, b)
	cs := h.constructionSight(r)
	// Nur Anlagen, die diese Übersicht der Person zeigt.
	if watchShownName(h.watchBody(ctx, b, false, lang, cs), infraID) == "" {
		http.Error(w, tr(lang, "Anlage ist nicht Teil dieser Übersicht"), http.StatusBadRequest)
		return
	}
	if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID) {
		infraForbidden(w)
		return
	}
	fail := func(err error) {
		componentLog("schnelluebersicht").Error().Err(err).Msg("zustaendig speichern")
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
	}
	if to != from {
		var newName, oldName string
		if to != "" {
			err := h.db.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id::text = $1 AND active`, to).Scan(&newName)
			if err == pgx.ErrNoRows {
				http.Error(w, tr(lang, "Diese Person gibt es nicht (mehr)"), http.StatusBadRequest)
				return
			}
			if err != nil {
				fail(err)
				return
			}
		}
		_ = h.db.QueryRow(ctx, `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id::text = $1`, from).Scan(&oldName)
		tag, err := h.db.Exec(ctx, `UPDATE infrastructure SET responsible_to = NULLIF($2, '')::uuid, updated_at = NOW()
			WHERE id = $1::uuid AND active AND COALESCE(responsible_to::text, '') = $3`, infraID, to, from)
		if err != nil {
			fail(err)
			return
		}
		if tag.RowsAffected() == 0 {
			http.Error(w, tr(lang, "Inzwischen geändert – bitte neu laden"), http.StatusConflict)
			return
		}
		h.addHistory(ctx, "infrastructure", infraID, "update", "Verantwortlich", oldName, newName, "Verantwortlich geändert (Schnellübersicht)", uid)
	}
	body := h.watchBodyUnder(ctx, b, r.FormValue("only") == "1", lang, cs, h.watchNodeFor(r))
	h.watchRights(r, &body)
	h.watchUnmask(r, &body)
	h.renderFragment(w, "pw-cards", body)
}
