package web

import (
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
	feedGuestMinute = newFeedLimiter(10, time.Minute)  // Schreiben je Absenderadresse
	feedGuestHourly = newFeedLimiter(200, time.Hour)   // Schreiben, alle Gäste zusammen
	feedGuestRead   = newFeedLimiter(120, time.Minute) // Lesen (Meldungen, „Neu“) je Absenderadresse
)

// guestAllowRead: Lesewege für Gäste je Absenderadresse begrenzen – vor jeder Datenbankabfrage.
// Die Adresse kommt aus easyClient: X-Forwarded-For zählt nur, wenn die Anfrage vom eigenen
// Rechner (nginx, Cloudflare-Tunnel) kommt, sonst die Verbindungsadresse.
func guestAllowRead(w http.ResponseWriter, r *http.Request) bool {
	if feedGuestRead.allow(easyClient(r), time.Now()) {
		return true
	}
	http.Error(w, "Zu viele Anfragen – bitte kurz warten.", http.StatusTooManyRequests)
	return false
}

// guestAllowWrite: erst je Adresse, dann für alle Gäste. Eine je Adresse abgelehnte Anfrage zählt
// nicht ins gemeinsame Stundenfenster (sonst sperrt ein einzelner Absender alle).
func guestAllowWrite(r *http.Request) (string, bool) {
	ip := easyClient(r)
	if !feedGuestMinute.allow(ip, time.Now()) || !feedGuestHourly.allow("alle", time.Now()) {
		return ip, false
	}
	return ip, true
}

// guestBoardView: der Leitstand der Anfrage samt den Vorgängen, die er zeigt – einmal je Anfrage.
type guestBoardView struct {
	board *leitstand
	ids   map[string]map[string]bool
}

// guestBoard bestimmt den Leitstand des Gastes: ?b= (die Adresse des Links) muss einen bekannten,
// aktiven Leitstand nennen – ein unbekannter oder abgeschalteter ist kein Rückfall auf den
// Standard-Leitstand, sondern „nicht gefunden“ (nil). Ohne ?b= gilt der gemerkte (Cookie) oder der Standard.
func (h *Handler) guestBoard(r *http.Request) *guestBoardView {
	if h.db == nil {
		return nil
	}
	var b *leitstand
	if slug := r.URL.Query().Get("b"); slug != "" {
		b = h.boardBySlug(r, slug)
		if b != nil && !b.Active && !b.IsDefault {
			b = nil
		}
	} else {
		b = h.resolveLeitstand(r)
	}
	if b == nil {
		return nil
	}
	return &guestBoardView{board: b, ids: h.boardAllowedIDs(r.Context(), b)}
}

// feedGuestSees: zeigt der Leitstand dieser Anfrage den Vorgang (offen, nicht archiviert, in der
// Zuordnung des Leitstands, nicht gesperrt)? Dieselbe Regel wie /global/data für die öffentliche Tafel.
func (h *Handler) feedGuestSees(r *http.Request, k workKind, id string) bool {
	gb := h.guestBoard(r)
	return gb != nil && h.feedGuestSeesOn(r, gb, k, id)
}

func (h *Handler) feedGuestSeesOn(r *http.Request, gb *guestBoardView, k workKind, id string) bool {
	if h.db == nil || k.Key == "setup" || gb == nil {
		return false
	}
	ctx := r.Context()
	if !boardShowsKind(gb.board, gb.ids, k.Key, id) {
		return false
	}
	var ok bool
	// offen heißt je Art etwas anderes (Störung: detected, analyzing, in_progress, pending)
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+k.Table+` WHERE id = $1::uuid AND archived_at IS NULL
		AND status::text = ANY($2::text[]))`, id, k.OpenStatuses).Scan(&ok); err != nil || !ok {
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
	d.AllLoaded = all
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
	if !guestAllowRead(w, r) {
		return
	}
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
// Gegen fremde Seiten (Anfrage eines Browsers von einer anderen Adresse) und gegen Überlast schon vor
// jeder Abfrage geschützt: erst Herkunft der Anfrage, dann die Grenzen je Adresse und für alle Gäste.
func (h *Handler) GlobalFeedAdd(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignOrigin(w, r) {
		return
	}
	if ip, ok := guestAllowWrite(r); !ok {
		log.Warn().Str("absender", ip).Msg("Meldung über Link ohne Anmeldung: zu viele")
		http.Error(w, tr(h.requestLang(r), "Zu viele Meldungen – bitte kurz warten."), http.StatusTooManyRequests)
		return
	}
	h.feedAdd(w, r, true)
}

// feedOriginGuest: Herkunft einer Meldung, die ein Gast ueber den Link des Leitstands eingetragen hat
// (Spalte origin an den Massnahmen- und Kommentartabellen, Migration 272).
const feedOriginGuest = "guest_link"

// GlobalUnseen: GET /global/unseen?b=<Leitstand>&r=art:kennung&r=... - welche Vorgaenge der Tafel sind fuer
// Gaeste neu (juenger als 30 Minuten, nichts wird gespeichert; Entwurf Lesebereich, Abschnitt 7)? Nur
// Vorgaenge, die der Leitstand zeigt; angemeldete Personen fragen /work/unseen.
func (h *Handler) GlobalUnseen(w http.ResponseWriter, r *http.Request) {
	if !guestAllowRead(w, r) {
		return
	}
	res := []string{}
	n := 0
	var gb *guestBoardView
	if h.sessionUser(r) == nil {
		gb = h.guestBoard(r) // einmal je Anfrage
	}
	for _, ref := range r.URL.Query()["r"] {
		kind, id, ok := strings.Cut(ref, ":")
		k, valid := seenKind(kind)
		if !ok || !valid || !bareUUIDRe.MatchString(id) {
			continue
		}
		if n++; n > feedSeenMaxRefs {
			break
		}
		if gb == nil || !h.feedGuestSeesOn(r, gb, k, id) {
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