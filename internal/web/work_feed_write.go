package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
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
	k, ok := workKinds[chi.URLParam(r, "kind")]
	id := chi.URLParam(r, "id")
	u := getUser(r)
	if !ok || h.db == nil || !bareUUIDRe.MatchString(id) || u.ID == "" {
		http.NotFound(w, r)
		return
	}
	// Sicht wie die Kurzansicht: nicht sichtbar = 404, nie ein Inhalt
	d, err := h.loadWorkFeed(r, k, id, nil)
	if err != nil {
		if errors.Is(err, errFeedNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Error().Err(err).Msg("Meldung ergänzen: lesen")
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	refuse := func(code int, msg, draft, art string) {
		if r.Header.Get("HX-Request") == "true" {
			d.Error, d.Draft, d.DraftKind, d.Focus = msg, draft, art, true
			w.Header().Set("Cache-Control", "no-store")
			h.renderFragment(w, "wa-feed", d)
			return
		}
		http.Error(w, msg, code)
	}
	if d.Archived {
		refuse(http.StatusLocked, h.archiveBlockMsg(r), "", "")
		return
	}
	if !h.canWriteAction(r, k.Module, id) {
		refuse(http.StatusForbidden, "Dafür fehlt die Berechtigung.", "", "")
		return
	}
	text, raw, code, msg := blockText(w, r, "text", feedMaxLen, "Bitte eine Meldung eingeben.", "Die Meldung darf höchstens %d Zeichen haben.")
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
	if !feedKindAllowed(d.Kinds, art) {
		refuse(http.StatusConflict, "Diese Art von Meldung gibt es hier nicht.", raw, art)
		return
	}
	text = feedNormalize(text)
	ctx := r.Context()
	var werr error
	switch art {
	case "comment":
		cm := commentModules[k.Module]
		if cm.Add == nil {
			refuse(http.StatusConflict, "Hier können keine Kommentare eingetragen werden.", raw, art)
			return
		}
		werr = cm.Add(h, ctx, id, u.ID, text)
	case "action":
		am := actionModules[k.Module]
		switch {
		case am.Add != nil:
			if !am.Input(d.Status) {
				refuse(http.StatusConflict, "Hier können keine Maßnahmen eingetragen werden.", raw, art)
				return
			}
			werr = am.Add(h, ctx, id, text, u.ID)
		case am.ActionsTable != "": // Wartung: kein Dienst, Eintrag wie beim Abschließen
			_, werr = h.db.Exec(ctx, `INSERT INTO `+am.ActionsTable+` (`+am.FK+`, description, created_by) VALUES ($1::uuid, $2, $3::uuid)`, id, text, u.ID)
		default:
			refuse(http.StatusConflict, "Hier können keine Maßnahmen eingetragen werden.", raw, art)
			return
		}
	default: // cause | resolution
		col, label := "root_cause", "Ursache"
		if art == "resolution" {
			col, label = "resolution", "Lösung"
		}
		werr = h.feedAppendCause(ctx, k, id, col, label, h.feedUserName(ctx, u.ID, u.Username), text, u.ID)
	}
	if werr != nil {
		log.Error().Err(werr).Str("art", art).Str("datensatz", id).Msg("Meldung ergänzen")
		refuse(http.StatusInternalServerError, "Die Meldung konnte nicht gespeichert werden.", raw, art)
		return
	}
	nd, err := h.loadWorkFeed(r, k, id, nil)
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
	h.renderFragment(w, "wa-feed", nd)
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
func (h *Handler) feedAppendCause(ctx context.Context, k workKind, id, col, label, name, text, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := appendFeedText(ctx, tx, k.Table, col, id, name, text, time.Now()); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, message, created_by)
		VALUES ($1, $2::uuid, 'update', $3, $4, $5, $6::uuid)`, k.Module, id, col, text, label+" ergänzt", uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
