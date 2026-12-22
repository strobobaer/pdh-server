package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"pdh/internal/core/rowtag"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
)

// „Meldung ergänzen“ im Baustein (work_feed.go, Plan 2026-12-08-vorgang-lesebereich, Aufgabe 4):
//
//	POST /work/{kind}/{id}/feed   Felder art (action|comment|cause|resolution) und text
//
// Maßnahme und Kommentar laufen über die vorhandenen Dienste der Detailseite (mit deren
// Nebenwirkungen), Ursache und Lösung werden in einer SQL-Anweisung angehängt – zwei
// gleichzeitige Meldungen behalten beide ihren Text. Die Doppel-Absende-Sperre
// (RequestOnceMiddleware) und der Schreibschutz des Spiegels laufen davor als Middleware.
// Antwort ist der neu gerenderte Baustein.

const feedMaxLen = 4000 // Zeichen je Meldung

// feedDeviceCauseMsg: Ursache und Lösung gehören einer Person (Gerätekonto: 403).
const feedDeviceCauseMsg = "Ursache und Lösung nur mit Anmeldung oder Karte."

// feedCauseSep trennt Einträge in Ursache/Lösung (feedSplitCause zerlegt an Leerzeilen).
const feedCauseSep = "\n\n"

// appendFeedText hängt „TT.MM.JJJJ HH:MM Name: Text“ an die Spalte col der Tabelle table an
// (Name und Spalte stammen aus festen Tabellen, nie aus der Eingabe). Eine einzelne
// UPDATE-Anweisung, kein Lesen-Ändern-Schreiben.
func appendFeedText(ctx context.Context, q feedExecer, table, col, id, userName, text string, now time.Time) error {
	text = feedNormalize(strings.TrimSpace(text))
	return appendFeedLine(ctx, q, table, col, id, now.Format("02.01.2006 15:04")+" "+userName+": "+text)
}

// feedExecer: Pool oder Transaktion.
type feedExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func appendFeedLine(ctx context.Context, q feedExecer, table, col, id, line string) error {
	_, err := q.Exec(ctx, `UPDATE `+table+` SET `+col+` = CASE WHEN COALESCE(`+col+`,'') = '' THEN $1
		ELSE `+col+` || E'\n\n' || $1 END WHERE id = $2::uuid`, line, id)
	return err
}

// feedNormalize: Leerzeilen im Text würden einen Eintrag teilen – sie werden zu einem Zeilenumbruch.
func feedNormalize(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for strings.Contains(text, "\n\n") {
		text = strings.ReplaceAll(text, "\n\n", "\n")
	}
	return text
}

// feedKindAllowed: gehört die Art zu den angebotenen (Rechte, Wartung ohne Ursache/Lösung)?
func feedKindAllowed(kinds []feedWriteKind, art string) bool {
	for _, k := range kinds {
		if k.Key == art {
			return true
		}
	}
	return false
}

// WorkFeedAdd: POST /work/{kind}/{id}/feed.
func (h *Handler) WorkFeedAdd(w http.ResponseWriter, r *http.Request) {
	if mk, ok := feedMoreKind(chi.URLParam(r, "kind")); ok { // Rüstzeit, Stillstand, KVP, Projekt (feed_more.go)
		h.moreFeedAdd(w, r, mk)
		return
	}
	h.feedAdd(w, r, false)
}

// feedAdd: gemeinsamer Weg für Personen und Geräte (guest=false) und für Gäste über den Link des
// Leitstands (guest=true, feed_guest.go: nur Maßnahme und Kommentar, Autor „Gast“, Grenzen).
func (h *Handler) feedAdd(w http.ResponseWriter, r *http.Request, guest bool) {
	k, ok := workKinds[chi.URLParam(r, "kind")]
	id := chi.URLParam(r, "id")
	u := getUser(r)
	if !ok || h.db == nil || !bareUUIDRe.MatchString(id) || (!guest && u.ID == "") {
		http.NotFound(w, r)
		return
	}
	load := func() (workFeedData, error) {
		if guest {
			return h.loadGuestFeed(r, k, id)
		}
		return h.loadWorkFeed(r, k, id, nil)
	}
	// Sicht wie die Kurzansicht: nicht sichtbar = 404, nie ein Inhalt
	d, err := load()
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Error().Err(err).Msg("Meldung ergänzen: lesen")
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	lang := h.requestLang(r)
	refuse := func(code int, msg, draft, art string) {
		msg = tr(lang, msg) // die Vorlage übersetzt noch einmal – harmlos
		if r.Header.Get("HX-Request") == "true" {
			d.Error, d.Draft, d.DraftKind, d.Focus = msg, draft, art, true
			w.Header().Set("Cache-Control", "no-store")
			if d.View == "side" { // Kartenreihe: Entwurf und Fehler gehören ins passende Feld
				d.Side = nil
				feedSideFill(&d)
			}
			h.renderFragment(w, feedFragmentName(d), d)
			return
		}
		http.Error(w, msg, code)
	}
	if d.Archived {
		refuse(http.StatusLocked, h.archiveBlockMsg(r), "", "")
		return
	}
	if guest && h.MaintLocked() {
		refuse(http.StatusServiceUnavailable, "Der Server ist gerade in Wartung – bitte gleich noch einmal versuchen.", "", "")
		return
	}
	if (guest && !d.CanWrite) || (!guest && !d.CanWrite) {
		refuse(http.StatusForbidden, "Dafür fehlt die Berechtigung.", "", "")
		return
	}
	maxLen := feedMaxLen
	if guest {
		maxLen = feedGuestMaxLen
	}
	text, raw, code, msg := blockText(w, r, "text", maxLen, tr(lang, "Bitte eine Meldung eingeben."), tr(lang, "Die Meldung darf höchstens %d Zeichen haben."))
	art := strings.TrimSpace(r.PostFormValue("art"))
	if art == "solution" {
		art = "resolution"
	}
	if msg != "" {
		refuse(code, msg, raw, art)
		return
	}
	if !d.Open {
		refuse(http.StatusConflict, "Der Vorgang ist abgeschlossen.", raw, art)
		return
	}
	if (art == "cause" || art == "resolution") && (guest || h.feedDevice(r)) {
		refuse(http.StatusForbidden, feedDeviceCauseMsg, raw, art)
		return
	}
	if !feedKindAllowed(d.Kinds, art) {
		refuse(http.StatusConflict, "Diese Art von Meldung gibt es hier nicht.", raw, art)
		return
	}
	text = feedNormalize(text)
	// Gerätekonto ohne Person (Leitstand, Systembenutzer des Terminals, Entwurf 2026-12-09): nur
	// Maßnahme und Kommentar; als Autor trägt der Vorgang die zugewiesene, sonst die verantwortliche
	// Person, sonst bleibt das Gerätekonto. „(am Gerät …)“ macht den Weg kenntlich.
	uid := u.ID
	// das gemeinsame Kontingent zählt nur eine gespeicherte Meldung: scheitert sie, geht der Zähler zurück
	var guestCharged, guestSaved bool
	var guestBooking guestTicket
	defer func() {
		if guestCharged && !guestSaved {
			guestBooking.refund() // genau die eigene Buchung, nur im selben Fenster
		}
	}()
	if guest {
		if art == "cause" || art == "resolution" {
			refuse(http.StatusForbidden, feedDeviceCauseMsg, raw, art)
			return
		}
		// Herkunft und Grenze je Absender prüft guestWriteGate vor jeder Abfrage; das gemeinsame
		// Stundenkontingent zählt erst jetzt, wo die Meldung gültig ist
		booking, charged := guestChargeAll()
		if !charged {
			refuse(http.StatusTooManyRequests, "Zu viele Meldungen – bitte kurz warten.", raw, art)
			return
		}
		guestCharged, guestBooking = true, booking
		uid = pdhGuestUserID
		log.Info().Str("absender", easyClient(r)).Str("art", art).Str("datensatz", id).Msg("Meldung über Link ohne Anmeldung")
	} else if h.feedDevice(r) {
		if art == "cause" || art == "resolution" {
			refuse(http.StatusForbidden, feedDeviceCauseMsg, raw, art)
			return
		}
		if !feedDeviceLimit.allow(u.ID, time.Now()) {
			refuse(http.StatusTooManyRequests, "Zu viele Meldungen von diesem Gerät – bitte kurz warten.", raw, art)
			return
		}
		text += feedDeviceSuffix(displayUserName(u.FirstName, u.LastName, u.Username))
	}
	// am Terminal gewählt, nicht selbst angemeldet: der Eintrag nennt es (wie der Assistent)
	if via := h.terminalViaNote(r); via != "" && !guest {
		text += " – " + via
	}
	ctx := r.Context()
	if guest { // Herkunft wandert im Kontext bis in den INSERT: dieselbe Anweisung wie die Meldung
		ctx = rowtag.WithOrigin(ctx, feedOriginGuest)
	}
	var werr error
	switch art {
	case "comment":
		if commentModules[k.Module].Add == nil {
			refuse(http.StatusConflict, "Hier können keine Kommentare eingetragen werden.", raw, art)
			return
		}
		werr = h.feedInsertComment(ctx, k, id, uid, text)
	case "action":
		am := actionModules[k.Module]
		switch {
		case am.Add != nil:
			if !am.Input(d.Status) {
				refuse(http.StatusConflict, "Hier können keine Maßnahmen eingetragen werden.", raw, art)
				return
			}
			if werr = h.feedRecheck(ctx, k, id); werr == nil {
				werr = feedGuardErr(am.Add(h, ctx, id, text, uid))
			}
		case am.ActionsTable != "": // Wartung: kein Dienst, Eintrag wie beim Abschließen
			werr = h.feedLocked(ctx, k, id, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `INSERT INTO `+am.ActionsTable+` (`+am.FK+`, description, created_by, origin) VALUES ($1::uuid, $2, $3::uuid, NULLIF($4, ''))`, id, text, uid, rowtag.Origin(ctx)); err != nil {
					return err
				}
				// Verlaufszeile wie bei Ursache und Lösung
				_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message, created_by)
					VALUES ($1, $2::uuid, 'update', 'action', $3, 'Maßnahme ergänzt', $4::uuid)`, k.Module, id, text, uid)
				return err
			})
		default:
			refuse(http.StatusConflict, "Hier können keine Maßnahmen eingetragen werden.", raw, art)
			return
		}
	default: // cause | resolution
		col, msgKey := "root_cause", "Ursache ergänzt"
		if art == "resolution" {
			col, msgKey = "resolution", "Lösung ergänzt"
		}
		werr = h.feedAppendCause(ctx, k, id, col, msgKey, h.feedUserName(ctx, u.ID, u.Username), text, u.ID)
	}
	switch {
	case errors.Is(werr, errFeedArchivedNow), errors.Is(werr, errFeedClosedNow):
		// frischer Stand statt des vor der Sperre geladenen: kein Eingabeformular mehr
		nd, err := load()
		if err != nil {
			// keine Sicht mehr (oder Lesefehler): nur die Meldung, nie Feed-Inhalt und kein alter Stand
			msg, code := tr(lang, "Dafür fehlt die Berechtigung."), http.StatusForbidden
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("Cache-Control", "no-store")
				fmt.Fprintf(w, `<div class="wa-feed"><p class="wa-feed-err" role="alert">%s</p></div>`, html.EscapeString(msg))
				return
			}
			http.Error(w, msg, code)
			return
		}
		d = nd
		if errors.Is(werr, errFeedArchivedNow) {
			refuse(http.StatusLocked, h.archiveBlockMsg(r), "", art)
		} else {
			refuse(http.StatusConflict, "Der Vorgang ist abgeschlossen.", "", art)
		}
		return
	}
	if werr != nil {
		log.Error().Err(werr).Str("art", art).Str("datensatz", id).Msg("Meldung ergänzen")
		refuse(http.StatusInternalServerError, "Die Meldung konnte nicht gespeichert werden.", raw, art)
		return
	}
	guestSaved = true // gespeichert: ab hier zählt die Meldung, auch wenn das Neuladen scheitert
	nd, err := load()
	if err != nil {
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	nd.Focus = true
	nd.Posted = art
	if art == "resolution" {
		nd.PostedText = text
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, feedFragmentName(nd), nd)
}

// feedInsertComment legt einen Kommentar an einem offenen Vorgang an – gemeinsam für „Meldung ergänzen“
// und den Kommentar aus dem Easy-Modus (easy_comment.go). Die Herkunft (z. B. guest_link) steht im Kontext
// (rowtag.WithOrigin). Ticket: über den Dienst (Verknüpfung), der den Vorgang selbst prüft; sonst direkt in
// die Kommentartabelle, mit gesperrtem, offenem und nicht archiviertem Vorgang (Wettlauf mit dem Archivieren
// und dem Abschluss zwischen Prüfung und Schreiben).
func (h *Handler) feedInsertComment(ctx context.Context, k workKind, id, uid, text string) error {
	cm := commentModules[k.Module]
	if cm.Add == nil {
		return errors.New("keine kommentare")
	}
	if k.Key == "ticket" {
		if err := h.feedRecheck(ctx, k, id); err != nil {
			return err
		}
		return feedGuardErr(cm.Add(h, ctx, id, uid, text))
	}
	return h.feedLocked(ctx, k, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO `+cm.CommentsTable+` (`+cm.FK+`, user_id, text, origin) VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, ''))`, id, uid, text, rowtag.Origin(ctx))
		return err
	})
}

// feedUserName: Anzeigename der Person für den Kopf eines Eintrags in Ursache/Lösung.
func (h *Handler) feedUserName(ctx context.Context, uid, fallback string) string {
	var n string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(TRIM(first_name || ' ' || last_name), '') FROM users WHERE id = $1::uuid`, uid).Scan(&n); err != nil || strings.TrimSpace(n) == "" {
		n = fallback
	}
	n = strings.ReplaceAll(strings.TrimSpace(n), ":", " ")
	if utf8.RuneCountInString(n) > 80 {
		n = string([]rune(n)[:80])
	}
	return n
}

// feedAppendCause hängt Ursache oder Lösung an und schreibt die Verlaufszeile in einer Transaktion.
func (h *Handler) feedAppendCause(ctx context.Context, k workKind, id, col, msg, name, text, uid string) error {
	return h.feedLocked(ctx, k, id, func(tx pgx.Tx) error {
		if err := appendFeedText(ctx, tx, k.Table, col, id, name, text, time.Now()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message, created_by)
			VALUES ($1, $2::uuid, 'update', $3, $4, $5, $6::uuid)`, k.Module, id, col, text, msg, uid)
		return err
	})
}

var (
	errFeedArchivedNow = errors.New("vorgang inzwischen archiviert")
	errFeedClosedNow   = errors.New("vorgang inzwischen abgeschlossen")
)

// feedLocked führt fn in einer Transaktion aus, nachdem die Zeile des Vorgangs gesperrt und
// erneut geprüft ist: offen und nicht archiviert. Ein Archivieren oder Abschließen, das zwischen
// der Prüfung der Anfrage und dem Schreiben passiert, lässt so nichts mehr an den Vorgang.
// feedBeforeLock: nur für Tests (Wettlauf zwischen Prüfung und Sperre).
var feedBeforeLock func(id string)

// feedAfterCheck: nur für Tests (Wettlauf zwischen Prüfung und Schreiben des Dienstes).
var feedAfterCheck func(id string)

// feedGuardErr übersetzt die Ablehnung des Datenbank-Auslösers pdh_guest_parent_guard (P0423: Vorgang
// inzwischen archiviert) in errFeedArchivedNow.
func feedGuardErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "P0423" {
		return errFeedArchivedNow
	}
	if strings.Contains(err.Error(), "SQLSTATE P0423") {
		return errFeedArchivedNow
	}
	return err
}

// feedRecheck: Stand des Vorgangs unmittelbar vor einem Dienstaufruf (Maßnahme, Ticket-Kommentar) noch
// einmal lesen. Die Dienste schreiben in eigenen Transaktionen und lassen sich nicht unter die Sperre
// von feedLocked stellen. Für Meldungen von Gästen schließt der Auslöser pdh_guest_parent_guard die
// Lücke: Er sperrt die Zeile des Vorgangs in der Transaktion des Schreibens und lehnt einen
// archivierten Vorgang ab (feedGuardErr). Für Angemeldete bleibt das Fenster klein, aber nicht null.
func (h *Handler) feedRecheck(ctx context.Context, k workKind, id string) error {
	if feedBeforeLock != nil {
		feedBeforeLock(id)
	}
	var status string
	var archived bool
	if err := h.db.QueryRow(ctx, `SELECT status::text, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid`, id).Scan(&status, &archived); err != nil {
		return err
	}
	switch {
	case archived:
		return errFeedArchivedNow
	case !workStatusOpen(k, status):
		return errFeedClosedNow
	}
	if feedAfterCheck != nil {
		feedAfterCheck(id)
	}
	return nil
}

func (h *Handler) feedLocked(ctx context.Context, k workKind, id string, fn func(tx pgx.Tx) error) error {
	if feedBeforeLock != nil {
		feedBeforeLock(id)
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var status string
	var archived bool
	if err := tx.QueryRow(ctx, `SELECT status::text, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&status, &archived); err != nil {
		return err
	}
	switch {
	case archived:
		return errFeedArchivedNow
	case !workStatusOpen(k, status):
		return errFeedClosedNow
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
