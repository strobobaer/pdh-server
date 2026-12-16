package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"
)

// „Neu“ auf Kacheln (0.82.139, Entwurf 2026-12-09-lesebereich-spalten, Abschnitt 7): eine Kachel
// leuchtet (--info-soft, Marke „Neu“), wenn seit dem letzten Öffnen durch diese Person eine fremde
// Meldung (Maßnahme, Kommentar) am Vorgang eingegangen ist oder der Vorgang selbst von jemand anderem
// angelegt wurde. Gespeichert wird je Person am Server (record_seen, Migration 272). Fehlt die Zeile,
// gilt alles, was älter als 24 Stunden ist, als gesehen. Gerätekonten und Gäste: neu = jünger als
// 30 Minuten, nichts wird gespeichert.

const (
	feedSeenFirstWindow = 24 * time.Hour
	feedSeenDeviceAge   = 30 * time.Minute
	feedSeenMaxRefs     = 200
)

// seenModule: die Art in record_seen (= Modul des Vorgangs).
func seenKind(kind string) (workKind, bool) {
	k, ok := workKinds[kind]
	if !ok || k.Key == "setup" {
		return k, false
	}
	if _, ok := workActionTables[k.Key]; !ok {
		return k, false
	}
	return k, true
}

// markSeen merkt: diese Person hat den Vorgang jetzt geöffnet. Fehler stören das Öffnen nie.
func (h *Handler) markSeen(ctx context.Context, uid, module, id string) {
	if h.db == nil || uid == "" || id == "" {
		return
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO record_seen (user_id, ref_type, ref_id, seen_at) VALUES ($1::uuid, $2, $3::uuid, now())
		ON CONFLICT (user_id, ref_type, ref_id) DO UPDATE SET seen_at = now()`, uid, module, id); err != nil {
		log.Debug().Err(err).Msg("gesehen merken")
	}
}

// markSeenRequest: nur für persönlich Angemeldete (kein Gerätekonto, kein Gast).
func (h *Handler) markSeenRequest(r *http.Request, module, id string) {
	u := getUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser || !bareUUIDRe.MatchString(id) {
		return
	}
	h.markSeen(r.Context(), u.ID, module, id)
}

// seenOnOpen merkt das Öffnen der Detailseite (nur bei Erfolg, 2xx).
func (h *Handler) seenOnOpen(module string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := &seenWriter{ResponseWriter: w}
		next(sw, r)
		if !sw.fail {
			h.markSeenRequest(r, module, chi.URLParam(r, "id"))
		}
	}
}

// seenWriter merkt den Statuscode (Umleitung oder Fehler: nichts gesehen).
type seenWriter struct {
	http.ResponseWriter
	fail bool
}

func (s *seenWriter) WriteHeader(c int) {
	if c >= 300 {
		s.fail = true
	}
	s.ResponseWriter.WriteHeader(c)
}
func (s *seenWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// feedUnseen: welche der Vorgänge (Schlüssel „art:kennung“) sind für diese Person neu?
// uid == "" (Gerätekonto): jünger als 30 Minuten, ohne Speicher.
func (h *Handler) feedUnseen(ctx context.Context, uid string, kind workKind, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	at, ok := workActionTables[kind.Key]
	if !ok || h.db == nil || len(ids) == 0 {
		return out, nil
	}
	var base string // Zeitpunkt, ab dem etwas neu ist
	var join, ownC, ownA, ownR string
	args := []any{ids}
	if uid == "" {
		base = "now() - make_interval(secs => $2)"
		args = append(args, feedSeenDeviceAge.Seconds())
	} else {
		base = "COALESCE(s.seen_at, now() - make_interval(secs => $3))"
		join = ` LEFT JOIN record_seen s ON s.user_id = $2::uuid AND s.ref_type = '` + kind.Module + `' AND s.ref_id = r.id`
		args = append(args, uid, feedSeenFirstWindow.Seconds())
		ownR = ` AND r.created_by IS DISTINCT FROM $2::uuid`
		ownA = ` AND a.created_by IS DISTINCT FROM $2::uuid`
		ownC = ` AND c.user_id IS DISTINCT FROM $2::uuid`
	}
	q := `SELECT r.id::text FROM ` + kind.Table + ` r` + join + ` WHERE r.id = ANY($1::uuid[]) AND (
		(r.created_at > ` + base + ownR + `)
		OR EXISTS (SELECT 1 FROM ` + at[0] + ` a WHERE a.` + at[1] + ` = r.id AND a.created_at > ` + base + ownA + `)`
	if cm, ok := commentModules[kind.Module]; ok {
		q += `
		OR EXISTS (SELECT 1 FROM ` + cm.CommentsTable + ` c WHERE c.` + cm.FK + ` = r.id AND c.created_at > ` + base + ownC + `)`
	}
	q += `)`
	rows, err := h.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[kind.Key+":"+id] = true
	}
	return out, rows.Err()
}

// WorkUnseen: GET /work/unseen?r=art:kennung&r=… (höchstens 200) – welche sind neu? Nur Vorgänge,
// die die Person sehen darf; alles andere fehlt in der Antwort (kein Hinweis auf fremde Vorgänge).
func (h *Handler) WorkUnseen(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" {
		http.NotFound(w, r)
		return
	}
	byKind := map[string][]string{}
	n := 0
	for _, ref := range r.URL.Query()["r"] {
		kind, id, ok := strings.Cut(ref, ":")
		if _, valid := seenKind(kind); !valid || !ok || !bareUUIDRe.MatchString(id) {
			continue
		}
		if n++; n > feedSeenMaxRefs {
			break
		}
		byKind[kind] = append(byKind[kind], id)
	}
	uid := u.ID
	if h.feedDevice(r) {
		uid = ""
	}
	res := []string{}
	for kind, ids := range byKind {
		k := workKinds[kind]
		vis := ids[:0:0]
		for _, id := range ids {
			if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, k.Module, id) {
				continue
			}
			if h.canViewRec(r, k.Module, id) {
				vis = append(vis, id)
			}
		}
		m, err := h.feedUnseen(r.Context(), uid, k, vis)
		if err != nil && err != pgx.ErrNoRows {
			log.Error().Err(err).Msg("neu markieren")
			continue
		}
		for key := range m {
			res = append(res, key)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"new": res})
}
