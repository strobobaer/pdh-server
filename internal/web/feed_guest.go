package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"
)

// Gäste über den Link des Leitstands (Entwurf 2026-12-09-lesebereich-spalten, Abschnitt 5):
// wer den Link hat und nicht angemeldet ist, sieht Infos und Meldungen der Vorgänge, die der
// Leitstand ohnehin zeigt, und darf Maßnahmen und Kommentare eintragen – als „Gast“ und mit
// sichtbarem Kennzeichen. Ursache und Lösung, Verlauf, Verknüpfungen und Chat gibt es für Gäste nicht.
//
//	GET  /global/feed/{kind}/{id}[?b=<Leitstand>]
//	POST /global/feed/{kind}/{id}[?b=<Leitstand>]

const feedGuestMaxLen = 2000 // Zeichen je Meldung eines Gastes

var (
	feedGuestMinute = newFeedLimiter(10, time.Minute) // je Absenderadresse
	feedGuestHourly = newFeedLimiter(200, time.Hour)  // alle Gäste zusammen
)

// feedGuestSees: zeigt der Leitstand dieser Anfrage den Vorgang (offen, nicht archiviert, in der
// Zuordnung des Leitstands, nicht gesperrt)? Dieselbe Regel wie /global/data für die öffentliche Tafel.
func (h *Handler) feedGuestSees(r *http.Request, k workKind, id string) bool {
	if h.db == nil || k.Key == "setup" {
		return false
	}
	ctx := r.Context()
	board := h.resolveLeitstand(r)
	if slug := r.URL.Query().Get("b"); slug != "" {
		if b := h.boardBySlug(r, slug); b != nil {
			board = b
		}
	}
	if board == nil || !boardShowsKind(board, h.boardAllowedIDs(ctx, board), k.Key, id) {
		return false
	}
	var ok bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+k.Table+` WHERE id = $1::uuid AND archived_at IS NULL
		AND status IN ('open', 'in_progress', 'pending'))`, id).Scan(&ok); err != nil || !ok {
		return false
	}
	if sc := h.deptScopeFor(ctx, "", ""); sc != nil && !h.allowedIDsFor(ctx, sc, k.Module).OK(id) {
		return false
	}
	return !h.recordLocked(ctx, "", "", k.Module, id)
}

// loadGuestFeed: der Baustein für Gäste – Infos und Meldungen (Maßnahmen, Kommentare), nie Verlauf.
func (h *Handler) loadGuestFeed(r *http.Request, k workKind, id string) (workFeedData, error) {
	var d workFeedData
	if _, ok := workActionTables[k.Key]; !ok || h.db == nil || !bareUUIDRe.MatchString(id) || h.sessionUser(r) != nil || !h.feedGuestSees(r, k, id) {
		return d, errFeedNotFound
	}
	ctx := r.Context()
	peek, err := h.workPeekRow(r, k, id)
	if err != nil {
		return d, errFeedNotFound
	}
	d.workPeekData = peek
	d.Lang = h.requestLang(r)
	d.Guest, d.Reload = true, true
	d.PostURL = "/global/feed/" + k.Key + "/" + id
	if b := r.URL.Query().Get("b"); leitstandSlugRe.MatchString(b) {
		d.PostURL += "?b=" + b
	}
	d.MaxLen = feedGuestMaxLen
	d.Open = workStatusOpen(k, peek.Status)
	d.Archived = h.recordArchived(ctx, k.Module, id)
	var desc string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(`+exprOr(k.DescExpr, `r.description`)+`, '') FROM `+k.Table+` r WHERE r.id = $1::uuid`, id).Scan(&desc); err == nil {
		d.Desc = strings.TrimSpace(desc)
	}
	if h.feedGuestLinkOn(ctx) && d.Open && !d.Archived {
		d.CanWrite = true
		d.Kinds = []feedWriteKind{{"action", "Maßnahme"}, {"comment", "Kommentar"}}
	}
	all := r.URL.Query().Get("all")
	n := feedStep
	if all != "" {
		n = feedAllRows
	}
	acts, total, err := h.feedBlock(ctx, d.Lang, workActionTables[k.Key][0], workActionTables[k.Key][1], "description", "created_by", id, "action", n)
	if err != nil {
		return d, err
	}
	d.Sections = append(d.Sections, feedSection{Key: "actions", Title: "Maßnahmen", Total: total, Entries: acts})
	if cm, ok := commentModules[k.Module]; ok {
		coms, total, err := h.feedBlock(ctx, d.Lang, cm.CommentsTable, cm.FK, "text", "user_id", id, "comment", n)
		if err != nil {
			return d, err
		}
		d.Sections = append(d.Sections, feedSection{Key: "comments", Title: "Kommentare", Total: total, Entries: coms})
	}
	d.Rows = feedRowsResolve(0, h.feedFirmRows(ctx))
	msgRows := d.Rows
	if all == "msgs" {
		msgRows = feedAllRows
	}
	a, cm := d.sec("actions"), d.sec("comments")
	d.MsgTotal = a.Total + cm.Total
	d.Msgs, d.MsgMore = feedMerge(msgRows, d.MsgTotal, a.Entries, cm.Entries)
	return d, nil
}

// GlobalFeed: GET /global/feed/{kind}/{id}. Nicht sichtbar oder angemeldet: 404.
func (h *Handler) GlobalFeed(w http.ResponseWriter, r *http.Request) {
	k, ok := workKinds[chi.URLParam(r, "kind")]
	id := chi.URLParam(r, "id")
	if !ok || h.db == nil || !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	d, err := h.loadGuestFeed(r, k, id)
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Error().Err(err).Msg("Meldungen des Vorgangs (Gast)")
		http.Error(w, "Die Meldungen konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "wa-feed", d)
}

// GlobalFeedAdd: POST /global/feed/{kind}/{id}.
func (h *Handler) GlobalFeedAdd(w http.ResponseWriter, r *http.Request) { h.feedAdd(w, r, true) }

// feedOriginGuest: Herkunft einer Meldung, die ein Gast ueber den Link des Leitstands eingetragen hat
// (Spalte origin an den Massnahmen- und Kommentartabellen, Migration 272).
const feedOriginGuest = "guest_link"

// feedTagGuest setzt die Herkunft an der soeben eingetragenen Meldung des Gastes (Systemkonto, gleicher
// Text, noch ohne Herkunft, juengste zuerst). Fehler stoeren nichts - die Meldung steht dann ohne Kennzeichen.
func (h *Handler) feedTagGuest(ctx context.Context, k workKind, art, id, text string) {
	table, fk, textCol, userCol := "", "", "text", "user_id"
	switch art {
	case "comment":
		cm, ok := commentModules[k.Module]
		if !ok {
			return
		}
		table, fk = cm.CommentsTable, cm.FK
	case "action":
		at, ok := workActionTables[k.Key]
		if !ok {
			return
		}
		table, fk, textCol, userCol = at[0], at[1], "description", "created_by"
	default:
		return
	}
	if _, err := h.db.Exec(ctx, `UPDATE `+table+` SET origin = $4 WHERE id = (SELECT id FROM `+table+`
		WHERE `+fk+` = $1::uuid AND `+userCol+` = $2::uuid AND `+textCol+` = $3 AND origin IS NULL
		ORDER BY created_at DESC, id DESC LIMIT 1)`, id, pdhSystemUserID, text, feedOriginGuest); err != nil {
		log.Error().Err(err).Msg("Herkunft der Gast-Meldung")
	}
}
// GlobalUnseen: GET /global/unseen?b=<Leitstand>&r=art:kennung&r=... - welche Vorgaenge der Tafel sind fuer
// Gaeste neu (juenger als 30 Minuten, nichts wird gespeichert; Entwurf Lesebereich, Abschnitt 7)? Nur
// Vorgaenge, die der Leitstand zeigt; angemeldete Personen fragen /work/unseen.
func (h *Handler) GlobalUnseen(w http.ResponseWriter, r *http.Request) {
	res := []string{}
	n := 0
	for _, ref := range r.URL.Query()["r"] {
		kind, id, ok := strings.Cut(ref, ":")
		k, valid := seenKind(kind)
		if !ok || !valid || !bareUUIDRe.MatchString(id) {
			continue
		}
		if n++; n > feedSeenMaxRefs {
			break
		}
		if h.sessionUser(r) != nil || !h.feedGuestSees(r, k, id) {
			continue
		}
		if m, err := h.feedUnseen(r.Context(), "", k, []string{id}); err == nil {
			for key := range m {
				res = append(res, key)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"new": res})
}