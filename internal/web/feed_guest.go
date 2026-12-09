package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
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

// feedGuestMaxRefs: Verweise je Anfrage an /global/unseen (Gäste); feedSeenMaxRefs gilt für Angemeldete.
const feedGuestMaxRefs = 50

var (
	feedGuestMinute = newFeedLimiter(10, time.Minute)  // Schreiben je Absenderadresse
	feedGuestHourly = newFeedLimiter(200, time.Hour)   // Schreiben, alle Gäste zusammen
	feedGuestRead   = newFeedLimiter(120, time.Minute) // Lesen (Meldungen, „Neu“) je Absenderadresse
)

// guestAllowRead: Lesewege für Gäste je Absenderadresse begrenzen – vor jeder Datenbankabfrage.
// Die Adresse kommt aus easyClient: X-Forwarded-For zählt nur, wenn die Anfrage vom eigenen
// Rechner (nginx, Cloudflare-Tunnel) kommt, sonst die Verbindungsadresse.
func guestAllowRead(w http.ResponseWriter, r *http.Request) bool {
	if feedGuestRead.allow(guestKey(r), time.Now()) {
		return true
	}
	http.Error(w, "Zu viele Anfragen – bitte kurz warten.", http.StatusTooManyRequests)
	return false
}

// guestKey: Schlüssel der Begrenzung je Absender. IPv6 zählt je /64 (ein Anschluss hat das ganze Netz),
// IPv4 je Adresse. Fehlt eine Adresse, teilen sich alle Unbekannten einen Schlüssel.
func guestKey(r *http.Request) string {
	ip := easyClient(r)
	if a, err := netip.ParseAddr(ip); err == nil {
		if a.Is4In6() {
			a = a.Unmap()
		}
		if a.Is6() {
			if p, err := a.Prefix(64); err == nil {
				return p.String()
			}
		}
		return a.String()
	}
	return "unbekannt"
}

// guestWriteGate: Middleware der öffentlichen Schreibroute, vor RequestOnceMiddleware und vor jeder
// Datenbankarbeit: erst Herkunft der Anfrage (fremde Seite im Browser), dann die Grenze je Absender.
// Das gemeinsame Stundenkontingent zählt erst, wenn die Meldung gültig ist (guestChargeAll).
func (h *Handler) guestWriteGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.refuseForeignOrigin(w, r) {
			return
		}
		if !feedGuestMinute.allow(guestKey(r), time.Now()) {
			log.Warn().Str("absender", guestKey(r)).Msg("Meldung über Link ohne Anmeldung: zu viele")
			http.Error(w, tr(h.requestLang(r), "Zu viele Meldungen – bitte kurz warten."), http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// guestChargeAll zählt eine gültige Meldung gegen das Stundenkontingent aller Gäste.
func guestChargeAll() bool { return feedGuestHourly.allow("alle", time.Now()) }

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
	// ?b= ist Pflicht: kein Rückfall auf Cookie oder Standard-Leitstand (Gäste wählen eine aktive Tafel)
	slug := r.URL.Query().Get("b")
	if slug == "" {
		return nil
	}
	b := h.boardBySlug(r, slug)
	if b != nil && !b.Active && !b.IsDefault {
		b = nil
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

// guestShortName kürzt einen Namen für Gäste auf „Vorname + Initiale“ („Michael Strobl“ → „Michael S.“).
// Ein einzelnes Wort bleibt, wie es ist; bei mehreren Namen zählt das letzte Wort als Nachname.
func guestShortName(full string) string {
	f := strings.Fields(full)
	if len(f) < 2 {
		return strings.TrimSpace(full)
	}
	last := []rune(f[len(f)-1])
	return f[0] + " " + strings.ToUpper(string(last[0])) + "."
}

// guestShortNames kürzt die Verfasser echter Personen (nicht „Gast“ und nicht „Unbekannt“) – der
// Server liefert Gästen nie den vollen Namen, die Kürzung ist keine Anzeige im Browser.
func guestShortNames(es []feedEntry) {
	for i := range es {
		if !es[i].Guest && es[i].Who != "Unbekannt" && es[i].Who != "" {
			es[i].Who = guestShortName(es[i].Who)
		}
	}
}

// guestWho: Zuständige im Kopf des Vorgangs. Namen von Personen werden gekürzt, Gruppennamen
// bleiben (sie werden gegen die Benutzer geprüft, nicht geraten).
func (h *Handler) guestWho(ctx context.Context, who string) string {
	if strings.TrimSpace(who) == "" || h.db == nil {
		return who
	}
	parts := strings.Split(who, ", ")
	rows, err := h.db.Query(ctx, `SELECT DISTINCT TRIM(first_name || ' ' || last_name) FROM users WHERE TRIM(first_name || ' ' || last_name) = ANY($1::text[])`, parts)
	if err != nil {
		return ""
	}
	defer rows.Close()
	person := map[string]bool{}
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			person[n] = true
		}
	}
	if rows.Err() != nil {
		return ""
	}
	for i, p := range parts {
		if person[p] {
			parts[i] = guestShortName(p)
		}
	}
	return strings.Join(parts, ", ")
}

// feedGuestSeesBatch: wie feedGuestSeesOn für viele Vorgänge einer Art mit einer Mengenabfrage;
// Abteilungssicht und Bau-Sperre werden je Art einmal bestimmt.
func (h *Handler) feedGuestSeesBatch(r *http.Request, gb *guestBoardView, k workKind, ids []string) []string {
	if h.db == nil || k.Key == "setup" || gb == nil || len(ids) == 0 {
		return nil
	}
	ctx := r.Context()
	cand := []string{}
	for _, id := range ids {
		if boardShowsKind(gb.board, gb.ids, k.Key, id) {
			cand = append(cand, id)
		}
	}
	if len(cand) == 0 {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM `+k.Table+` WHERE id = ANY($1::uuid[]) AND archived_at IS NULL
		AND status::text = ANY($2::text[])`, cand, k.OpenStatuses)
	if err != nil {
		return nil
	}
	defer rows.Close()
	open := []string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			open = append(open, id)
		}
	}
	if rows.Err() != nil {
		return nil
	}
	var sight *idSight
	sc := h.deptScopeFor(ctx, "", "")
	if sc != nil {
		sight = h.allowedIDsFor(ctx, sc, k.Module)
	}
	lockable := constructionLockable(refAlias(k.Module)) && h.constructionSightFor(ctx, "", "").Active()
	out := []string{}
	for _, id := range open {
		if sc != nil && !sight.OK(id) {
			continue
		}
		if lockable && h.recordLocked(ctx, "", "", k.Module, id) {
			continue
		}
		out = append(out, id)
	}
	return out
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
	d.Who = h.guestWho(r.Context(), d.Who)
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
	guestShortNames(acts)
	d.Sections = append(d.Sections, feedSection{Key: "actions", Title: "Maßnahmen", Total: total, Entries: acts})
	if cm, ok := commentModules[k.Module]; ok {
		coms, total, err := h.feedBlock(ctx, d.Lang, cm.CommentsTable, cm.FK, "text", "user_id", id, "comment", n)
		if err != nil {
			return d, err
		}
		guestShortNames(coms)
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
	var gb *guestBoardView
	if h.sessionUser(r) == nil {
		gb = h.guestBoard(r) // einmal je Anfrage
	}
	// höchstens feedGuestMaxRefs Verweise, ohne Doppelte, je Art eine Mengenabfrage
	byKind := map[string][]string{}
	order := []string{}
	seen := map[string]bool{}
	n := 0
	for _, ref := range r.URL.Query()["r"] {
		kind, id, ok := strings.Cut(ref, ":")
		k, valid := seenKind(kind)
		if !ok || !valid || !bareUUIDRe.MatchString(id) || seen[ref] {
			continue
		}
		if n++; n > feedGuestMaxRefs {
			break
		}
		seen[ref] = true
		if _, ok := byKind[k.Key]; !ok {
			order = append(order, k.Key)
		}
		byKind[k.Key] = append(byKind[k.Key], id)
	}
	if gb != nil {
		for _, key := range order {
			k := workKinds[key]
			ids := h.feedGuestSeesBatch(r, gb, k, byKind[key])
			if len(ids) == 0 {
				continue
			}
			if m, err := h.feedUnseen(r.Context(), "", k, ids); err == nil {
				for id := range m { // Schlüssel sind schon „art:kennung“
					res = append(res, id)
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"new": res})
}
