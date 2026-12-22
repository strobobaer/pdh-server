package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Nachrichten archivieren und endgültig löschen (0.82.338).
//
// Eine Nachricht gehört allen Mitgliedern der Unterhaltung. Archiviert wird deshalb
// nur in der Sicht der eigenen Person (Tabelle chat_message_hidden, eine Zeile je
// Person und Nachricht): Die Nachricht verschwindet aus dem Verlauf, den Suchtreffern
// und der Dateiliste dieser Person, bei den anderen ändert sich nichts.
//
//	archiviert   = archived_at gesetzt, purged_at leer – im Archiv, wiederherstellbar
//	gelöscht     = purged_at gesetzt – für diese Person endgültig weg
//
// Endgültig löschen geht nur aus dem Archiv heraus (serverseitig erzwungen). Die
// Nachricht selbst samt Dateien wird erst entfernt, wenn alle aktiven Mitglieder sie
// gelöscht haben – Beiträge anderer verschwinden nie für andere.
//
// Recht: chat.use genügt, denn jede Person ändert nur ihre eigene Sicht
// (Mitgliedschaft wird je Aufruf geprüft). Einzelne Nachrichten lassen sich seit 0.82.338 nicht mehr
// direkt löschen – endgültig weg geht nur aus dem Archiv.

// chatArchiveBatch: Obergrenze je Aufruf; der Rest kommt per Wiederholung.
const chatArchiveBatch = 5000

// chatNotHidden: Bedingung „Nachricht ist für die Person nicht archiviert/gelöscht“.
// %s ist der Platzhalter der Personen-Kennung (z. B. $1::uuid), m die Nachrichtentabelle.
func chatNotHidden(userParam string) string {
	return ` AND NOT EXISTS (SELECT 1 FROM chat_message_hidden xh WHERE xh.message_id = m.id AND xh.user_id = ` + userParam + `)`
}

type chatArchiveReq struct {
	IDs    []string `json:"ids"`
	All    bool     `json:"all"`
	Expect *int     `json:"expect,omitempty"` // Anzahl, die die Person bestätigt hat (nur „Archiv leeren“)
}

// chatArchiveGuard: wirft alle Aufrufe ohne aktive Mitgliedschaft hinaus (404).
func (h *Handler) chatArchiveGuard(w http.ResponseWriter, r *http.Request) (me, convID string, ok bool) {
	me, ok = h.chatGuard(w, r)
	if !ok {
		return "", "", false
	}
	convID = chi.URLParam(r, "id")
	if _, _, _, member := h.chatMembership(r.Context(), convID, me); !member {
		chatError(w, http.StatusNotFound, "Unterhaltung nicht gefunden")
		return "", "", false
	}
	return me, convID, true
}

func (h *Handler) chatArchiveChanged(me, convID string) {
	h.chat().send([]string{me}, chatEvent{Type: "archive", Data: map[string]string{"conversation_id": convID}})
}

// ChatArchiveMessages: alle sichtbaren Nachrichten der Unterhaltung ins eigene Archiv.
func (h *Handler) ChatArchiveMessages(w http.ResponseWriter, r *http.Request) {
	me, convID, ok := h.chatArchiveGuard(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var n int64
	remaining := false
	err := h.chatTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO chat_message_hidden (message_id, user_id, conversation_id)
			SELECT m.id, $2::uuid, m.conversation_id FROM chat_messages m
			WHERE m.conversation_id = $1::uuid`+chatNotHidden("$2::uuid")+`
			ORDER BY m.created_at LIMIT `+strconv.Itoa(chatArchiveBatch)+`
			ON CONFLICT DO NOTHING`, convID, me)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM chat_messages m WHERE m.conversation_id = $1::uuid`+
			chatNotHidden("$2::uuid")+`)`, convID, me).Scan(&remaining)
	})
	if err != nil {
		componentLog("chat").Error().Err(err).Msg("Nachrichten archivieren")
		chatError(w, http.StatusInternalServerError, "Die Nachrichten konnten nicht archiviert werden.")
		return
	}
	componentLog("chat").Info().Str("person", me).Str("chat", convID).Int64("anzahl", n).Msg("Chat-Nachrichten archiviert")
	h.chatArchiveChanged(me, convID)
	writeJSON(w, http.StatusOK, map[string]interface{}{"archived": n, "remaining": remaining})
}

// ChatArchiveList: das eigene Archiv der Unterhaltung (neueste zuerst, seitenweise).
func (h *Handler) ChatArchiveList(w http.ResponseWriter, r *http.Request) {
	me, convID, ok := h.chatArchiveGuard(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var before interface{}
	if b := r.URL.Query().Get("before"); b != "" {
		if t, err := time.Parse(time.RFC3339Nano, b); err == nil {
			before = t
		}
	}
	var total int
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM chat_message_hidden WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL`,
		me, convID).Scan(&total)
	rows, err := h.db.Query(ctx, `
		SELECT `+chatMessageColumns+` FROM chat_messages m
		JOIN chat_message_hidden x ON x.message_id = m.id AND x.user_id = $2::uuid AND x.purged_at IS NULL
		WHERE m.conversation_id = $1::uuid AND ($3::timestamptz IS NULL OR m.created_at < $3::timestamptz)
		ORDER BY m.created_at DESC LIMIT `+strconv.Itoa(chatPageSize+1), convID, me, before)
	if err != nil {
		chatError(w, http.StatusInternalServerError, "Das Archiv konnte nicht geladen werden.")
		return
	}
	msgs, err := scanChatMessages(rows)
	if err != nil {
		chatError(w, http.StatusInternalServerError, "Das Archiv konnte nicht geladen werden.")
		return
	}
	hasMore := len(msgs) > chatPageSize
	if hasMore {
		msgs = msgs[:chatPageSize]
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].CreatedAt.Before(msgs[j].CreatedAt) })
	h.chatEnrich(ctx, me, msgs)
	writeJSON(w, http.StatusOK, map[string]interface{}{"messages": msgs, "has_more": hasMore, "count": total})
}

// chatArchivedIDs: die Auswahl der Anfrage, begrenzt auf archivierte (nicht gelöschte)
// Nachrichten der Person in dieser Unterhaltung. missing = Zahl der genannten Kennungen,
// die nicht im Archiv liegen.
func (h *Handler) chatArchivedIDs(ctx context.Context, me, convID string, req chatArchiveReq) (ids []string, missing int, err error) {
	var rows pgx.Rows
	if req.All {
		rows, err = h.db.Query(ctx, `SELECT message_id::text FROM chat_message_hidden
			WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL
			ORDER BY archived_at LIMIT `+strconv.Itoa(chatArchiveBatch), me, convID)
	} else {
		if len(req.IDs) > chatArchiveBatch {
			req.IDs = req.IDs[:chatArchiveBatch]
		}
		rows, err = h.db.Query(ctx, `SELECT message_id::text FROM chat_message_hidden
			WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL AND message_id = ANY($3::uuid[])`,
			me, convID, req.IDs)
	}
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if !req.All {
		missing = len(uniqueStrings(req.IDs)) - len(ids)
	}
	return ids, missing, nil
}

// chatArchiveParse liest die Anfrage; ids ungültiger Form (keine UUID) lehnt die Datenbank ab,
// deshalb vorher prüfen.
func chatArchiveParse(r *http.Request) (chatArchiveReq, bool) {
	var in chatArchiveReq
	if err := decodeJSON(r, &in); err != nil {
		return in, false
	}
	for _, id := range in.IDs {
		if !chatIsUUID(id) {
			return in, false
		}
	}
	return in, in.All || len(in.IDs) > 0
}

func chatIsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// ChatRestoreMessages: archivierte Nachrichten zurück in den Verlauf.
func (h *Handler) ChatRestoreMessages(w http.ResponseWriter, r *http.Request) {
	me, convID, ok := h.chatArchiveGuard(w, r)
	if !ok {
		return
	}
	in, valid := chatArchiveParse(r)
	if !valid {
		chatError(w, http.StatusBadRequest, "Bitte Nachrichten auswählen.")
		return
	}
	ctx := r.Context()
	ids, _, err := h.chatArchivedIDs(ctx, me, convID, in)
	if err != nil {
		chatError(w, http.StatusInternalServerError, "Die Nachrichten konnten nicht wiederhergestellt werden.")
		return
	}
	var n int64
	if len(ids) > 0 {
		tag, err := h.db.Exec(ctx, `DELETE FROM chat_message_hidden
			WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL AND message_id = ANY($3::uuid[])`, me, convID, ids)
		if err != nil {
			chatError(w, http.StatusInternalServerError, "Die Nachrichten konnten nicht wiederhergestellt werden.")
			return
		}
		n = tag.RowsAffected()
	}
	componentLog("chat").Info().Str("person", me).Str("chat", convID).Int64("anzahl", n).Msg("Chat-Nachrichten wiederhergestellt")
	h.chatArchiveChanged(me, convID)
	writeJSON(w, http.StatusOK, map[string]interface{}{"restored": n})
}

// ChatPurgeArchive: archivierte Nachrichten endgültig löschen. Nur Archiviertes – eine
// Auswahl mit nicht archivierten Nachrichten wird ganz abgelehnt (409), nichts wird gelöscht.
func (h *Handler) ChatPurgeArchive(w http.ResponseWriter, r *http.Request) {
	me, convID, ok := h.chatArchiveGuard(w, r)
	if !ok {
		return
	}
	in, valid := chatArchiveParse(r)
	if !valid {
		chatError(w, http.StatusBadRequest, "Bitte Nachrichten aus dem Archiv auswählen.")
		return
	}
	ctx := r.Context()
	ids, missing, err := h.chatArchivedIDs(ctx, me, convID, in)
	if err != nil {
		chatError(w, http.StatusInternalServerError, "Die Nachrichten konnten nicht gelöscht werden.")
		return
	}
	if missing > 0 {
		chatError(w, http.StatusConflict, "Nur archivierte Nachrichten können endgültig gelöscht werden. Es wurde nichts gelöscht.")
		return
	}
	if in.All && in.Expect != nil {
		var total int
		_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM chat_message_hidden WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL`,
			me, convID).Scan(&total)
		if total != *in.Expect {
			chatError(w, http.StatusConflict, "Das Archiv hat sich inzwischen geändert. Bitte die Anzahl noch einmal prüfen.")
			return
		}
	}
	var purged, removed int
	var files []string
	if len(ids) > 0 {
		err = h.chatTx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE chat_message_hidden SET purged_at = NOW()
				WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL AND message_id = ANY($3::uuid[])`, me, convID, ids)
			if err != nil {
				return err
			}
			purged = int(tag.RowsAffected())
			gone, err := chatFullyPurged(ctx, tx, convID, ids)
			if err != nil {
				return err
			}
			removed = len(gone)
			if len(gone) == 0 {
				return nil
			}
			frows, err := tx.Query(ctx, `DELETE FROM chat_files WHERE message_id = ANY($1::uuid[]) RETURNING storage_path`, gone)
			if err != nil {
				return err
			}
			for frows.Next() {
				var rel string
				if frows.Scan(&rel) == nil {
					files = append(files, rel)
				}
			}
			frows.Close()
			if err := frows.Err(); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `DELETE FROM chat_messages WHERE id = ANY($1::uuid[])`, gone)
			return err
		})
		if err != nil {
			componentLog("chat").Error().Err(err).Msg("Archiv leeren")
			chatError(w, http.StatusInternalServerError, "Die Nachrichten konnten nicht gelöscht werden.")
			return
		}
	}
	// Dateien erst nach dem Festschreiben von der Platte nehmen (Anhänge hängen an den Nachrichten)
	for _, rel := range files {
		_ = os.Remove(filepath.Join(chatFileDir, filepath.FromSlash(rel)))
	}
	var left int
	_ = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM chat_message_hidden WHERE user_id = $1::uuid AND conversation_id = $2::uuid AND purged_at IS NULL`,
		me, convID).Scan(&left)
	componentLog("chat").Info().Str("person", me).Str("chat", convID).Int("geloescht", purged).Int("entfernt", removed).
		Msg("Chat-Archiv: Nachrichten endgültig gelöscht")
	h.chatArchiveChanged(me, convID)
	writeJSON(w, http.StatusOK, map[string]interface{}{"purged": purged, "removed": removed, "remaining": left})
}

// chatFullyPurged liefert aus ids die Nachrichten, die jedes aktive Mitglied der Unterhaltung
// endgültig gelöscht hat und die keine Antworten haben, die noch gebraucht werden. Nur diese
// dürfen physisch (samt Dateien) verschwinden. Der Systembenutzer „Service“ und gesperrte
// Konten halten eine Nachricht nicht fest.
func chatFullyPurged(ctx context.Context, tx pgx.Tx, convID string, ids []string) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT m.id::text FROM chat_messages m
		WHERE m.id = ANY($1::uuid[]) AND m.conversation_id = $2::uuid
		  AND NOT EXISTS (
		    SELECT 1 FROM chat_members cm JOIN users u ON u.id = cm.user_id
		    WHERE cm.conversation_id = m.conversation_id AND cm.left_at IS NULL AND u.active AND u.id <> $3::uuid
		      AND NOT EXISTS (SELECT 1 FROM chat_message_hidden h
		                      WHERE h.message_id = m.id AND h.user_id = cm.user_id AND h.purged_at IS NOT NULL))`,
		ids, convID, pdhSystemUserID)
	if err != nil {
		return nil, err
	}
	cand := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		cand[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cand) == 0 {
		return nil, nil
	}
	// Ein Beitrag mit Antworten, die nicht mitgehen, bleibt stehen (sonst fielen die Antworten
	// für andere weg).
	list := make([]string, 0, len(cand))
	for id := range cand {
		list = append(list, id)
	}
	crow, err := tx.Query(ctx, `SELECT parent_id::text, id::text FROM chat_messages WHERE parent_id = ANY($1::uuid[])`, list)
	if err != nil {
		return nil, err
	}
	for crow.Next() {
		var parent, child string
		if crow.Scan(&parent, &child) == nil && !cand[child] {
			delete(cand, parent)
		}
	}
	crow.Close()
	if err := crow.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(cand))
	for id := range cand {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// chatTx führt fn in einer Transaktion aus (bei Fehler zurückgerollt).
func (h *Handler) chatTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}