package web

// E-Mail-Eingang, Paket E2: Aufbewahrung und Löschlauf, Sperrliste. Der Löschlauf fasst nur Daten des E-Mail-Eingangs an
// (Tabellen mailin_*, Ordner uploads/mailin/<Mail-Id>); Anhänge, die schon an einem Ticket oder einer Störung hängen, bleiben.
// Er läuft einmal am Tag im Takt der Abholung (mailinTick) und auf Knopfdruck in den Einstellungen, jeweils mit einer Zeile im
// Server-Protokoll und dem Stand in app_settings (mailin.purge_last).

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pdh/internal/core/mailin"
	"pdh/internal/modules/attachments"
)

const (
	keyKeepReview    = "mailin.keep_review_days"    // offene Mails der Prüfliste: nach so vielen Tagen verworfen (0 = nie)
	keyKeepDiscarded = "mailin.keep_discarded_days" // verworfene Mails: nach so vielen Tagen gelöscht (0 = nie)
	keyKeepCreated   = "mailin.keep_created_days"   // Nachweis angelegter Mails samt Text und Dateien: nach so vielen Tagen gelöscht (0 = nie)
	keyPurgeAt       = "mailin.purge_at"            // Zeitpunkt des letzten Laufs (Anspruch gegen doppelte Läufe)
	keyPurgeLast     = "mailin.purge_last"          // Ergebnis des letzten Laufs: Zeit;verworfen;gelöscht;Nachweise;verwaist

	mailinKeepMax   = 3650
	mailinPurgeStep = 200
	mailinPurgeRuns = 25 // Durchgänge je Lauf und Art, damit ein Lauf nicht endlos dauert
)

// mailinKeep: Fristen in Tagen (0 = nie).
type mailinKeep struct{ ReviewDays, DiscardedDays, CreatedDays int }

func defaultMailinKeep() mailinKeep { return mailinKeep{ReviewDays: 30, DiscardedDays: 30, CreatedDays: 365} }

func (h *Handler) mailinKeepSettings(ctx context.Context) mailinKeep {
	k := defaultMailinKeep()
	num := func(key string, def int) int {
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(h.appSetting(ctx, key, "")), "%d", &n); err != nil || n < 0 || n > mailinKeepMax {
			return def
		}
		return n
	}
	k.ReviewDays = num(keyKeepReview, k.ReviewDays)
	k.DiscardedDays = num(keyKeepDiscarded, k.DiscardedDays)
	k.CreatedDays = num(keyKeepCreated, k.CreatedDays)
	return k
}

// mailinPurgeResult: was ein Löschlauf getan hat.
type mailinPurgeResult struct{ Expired, Discarded, Created, Orphans int }

// mailinRemovePaths entfernt Dateien unter uploads/mailin (nur dort; alles andere wird übergangen).
func mailinRemovePaths(paths []string) {
	for _, p := range paths {
		if p = filepath.ToSlash(p); strings.HasPrefix(p, mailinDir+"/") && !strings.Contains(p, "..") {
			_ = os.Remove(filepath.Join(attachments.UploadDir, filepath.FromSlash(p)))
		}
	}
}

// mailinRemoveDirs entfernt die Ordner uploads/mailin/<Id> der genannten Mails.
func mailinRemoveDirs(ids []string) {
	for _, id := range ids {
		if mailinIDRe.MatchString(id) {
			_ = os.RemoveAll(filepath.Join(attachments.UploadDir, mailinDir, id))
		}
	}
}

// mailinPurge führt den Löschlauf aus: (1) offene Mails über der Frist der Prüfliste werden verworfen (Text und Dateien weg),
// (2) verworfene und (3) angelegte Mails über ihrer Frist samt Anhängen und Ordnern gelöscht, (4) Ordner ohne Mail werden entfernt.
func (h *Handler) mailinPurge(ctx context.Context) (res mailinPurgeResult, err error) {
	keep := h.mailinKeepSettings(ctx)
	if keep.ReviewDays > 0 {
		for i := 0; i < mailinPurgeRuns; i++ {
			n, e := h.mailinExpireBatch(ctx, keep.ReviewDays)
			res.Expired += n
			if e != nil {
				return res, e
			}
			if n < mailinPurgeStep {
				break
			}
		}
	}
	for _, c := range []struct {
		status string
		days   int
		count  *int
	}{{mailinStatusOut, keep.DiscardedDays, &res.Discarded}, {mailinStatusOK, keep.CreatedDays, &res.Created}} {
		if c.days <= 0 {
			continue
		}
		for i := 0; i < mailinPurgeRuns; i++ {
			rows, e := h.db.Query(ctx, `DELETE FROM mailin_messages WHERE id IN (
					SELECT id FROM mailin_messages WHERE status = $1 AND COALESCE(decided_at, created_at) < now() - make_interval(days => $2)
					ORDER BY created_at LIMIT $3) RETURNING id::text`, c.status, c.days, mailinPurgeStep)
			if e != nil {
				return res, e
			}
			var ids []string
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			rows.Close()
			if e := rows.Err(); e != nil {
				return res, e
			}
			mailinRemoveDirs(ids)
			*c.count += len(ids)
			if len(ids) < mailinPurgeStep {
				break
			}
		}
	}
	res.Orphans = h.mailinSweepOrphans(ctx)
	return res, nil
}

// mailinExpireBatch verwirft bis zu mailinPurgeStep offene Mails, die länger als days Tage in der Prüfliste liegen.
func (h *Handler) mailinExpireBatch(ctx context.Context, days int) (int, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	rows, err := tx.Query(ctx, `SELECT id::text FROM mailin_messages WHERE status = 'review' AND created_at < now() - make_interval(days => $1)
		ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED`, days, mailinPurgeStep)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE mailin_messages SET status = 'discarded', reason = $2, body = '', subject = '', from_name = '', decided_at = now()
		WHERE id = ANY($1::uuid[])`, ids, mailin.ReasonExpired); err != nil {
		return 0, err
	}
	prow, err := tx.Query(ctx, `UPDATE mailin_attachments SET filepath = '' WHERE message_id = ANY($1::uuid[]) AND filepath <> '' RETURNING filepath`, ids)
	if err != nil {
		return 0, err
	}
	var paths []string
	for prow.Next() {
		var p string
		if prow.Scan(&p) == nil {
			paths = append(paths, p)
		}
	}
	prow.Close()
	if err := prow.Err(); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	mailinRemovePaths(paths)
	mailinRemoveDirs(ids)
	return len(ids), nil
}

// mailinSweepOrphans entfernt Ordner unter uploads/mailin, zu denen es keine Mail gibt (z. B. nach einem abgebrochenen Eingang).
// Nur Ordner mit einer Mail-Id als Namen, die mindestens zwei Tage alt sind.
func (h *Handler) mailinSweepOrphans(ctx context.Context) int {
	entries, err := os.ReadDir(filepath.Join(attachments.UploadDir, mailinDir))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if n >= 500 || ctx.Err() != nil {
			break
		}
		if !e.IsDir() || !mailinIDRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < 48*time.Hour {
			continue
		}
		var exists bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailin_messages WHERE id = $1::uuid)`, e.Name()).Scan(&exists); err != nil || exists {
			continue
		}
		if os.RemoveAll(filepath.Join(attachments.UploadDir, mailinDir, e.Name())) == nil {
			n++
		}
	}
	return n
}

// mailinPurgeRun führt den Löschlauf aus, schreibt das Protokoll und merkt das Ergebnis.
func (h *Handler) mailinPurgeRun(ctx context.Context) (mailinPurgeResult, error) {
	res, err := h.mailinPurge(ctx)
	ev := componentLog("mailin").Info()
	if err != nil {
		ev = componentLog("mailin").Error().Err(err)
	}
	ev.Int("verworfen", res.Expired).Int("geloescht_verworfene", res.Discarded).Int("geloescht_nachweise", res.Created).
		Int("verwaiste_ordner", res.Orphans).Msg("aufbewahrung: löschlauf")
	_ = h.setAppSetting(ctx, keyPurgeLast, fmt.Sprintf("%d;%d;%d;%d;%d", time.Now().Unix(), res.Expired, res.Discarded, res.Created, res.Orphans))
	return res, err
}

// mailinPurgeTick: höchstens einmal je 23 Stunden; der Anspruch wird in der Datenbank erhoben, so läuft er auch bei zwei
// Programmen nur einmal.
func (h *Handler) mailinPurgeTick(ctx context.Context) {
	if h.testCopyActive(ctx) { // eine Testkopie räumt nichts auf
		return
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, 'x', now())
		ON CONFLICT (key) DO UPDATE SET updated_at = now() WHERE app_settings.updated_at < now() - interval '23 hours'`, keyPurgeAt)
	if err != nil || tag.RowsAffected() != 1 {
		return
	}
	_, _ = h.mailinPurgeRun(ctx)
}

// mailinPurgeLastText: Ergebnis des letzten Laufs für die Einstellungsseite ("" ohne Lauf).
func (h *Handler) mailinPurgeLastText(ctx context.Context, lang string) string {
	var ts int64
	var a, b, c, d int
	if _, err := fmt.Sscanf(h.appSetting(ctx, keyPurgeLast, ""), "%d;%d;%d;%d;%d", &ts, &a, &b, &c, &d); err != nil || ts == 0 {
		return ""
	}
	return fmt.Sprintf(tr(lang, "Letzter Lauf %s: %d offene Mails verworfen, %d verworfene und %d angelegte Mails gelöscht, %d verwaiste Ordner entfernt."),
		time.Unix(ts, 0).In(workLocation).Format("02.01.2006 15:04"), a, b, c, d)
}

// ── Sperrliste ──────────────────────────────────────────────

func (h *Handler) mailinBlockedList(ctx context.Context) ([]mailinBlockedRow, error) {
	rows, err := h.db.Query(ctx, `SELECT b.address, b.reason, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), ''), b.created_at
		FROM mailin_blocked b LEFT JOIN users u ON u.id = b.created_by ORDER BY b.created_at DESC, b.address LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mailinBlockedRow
	for rows.Next() {
		var r mailinBlockedRow
		var at time.Time
		if err := rows.Scan(&r.Key, &r.Reason, &r.By, &at); err != nil {
			return nil, err
		}
		r.Domain = mailin.IsDomainKey(r.Key)
		r.Shown = r.Key
		if r.Domain {
			r.Shown = "*" + r.Key
		}
		r.When = at.In(workLocation).Format("02.01.2006")
		out = append(out, r)
	}
	return out, rows.Err()
}

// MailinKeepSave: POST /mailin/settings/keep – die drei Fristen.
func (h *Handler) MailinKeepSave(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.mailinMayAdmin(r) {
		http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	k := mailinKeep{ReviewDays: mailinFormInt(r, "keep_review_days", -1), DiscardedDays: mailinFormInt(r, "keep_discarded_days", -1),
		CreatedDays: mailinFormInt(r, "keep_created_days", -1)}
	for _, n := range []int{k.ReviewDays, k.DiscardedDays, k.CreatedDays} {
		if n < 0 || n > mailinKeepMax {
			h.renderMailinSettings(w, r, nil, http.StatusConflict, tr(lang, "Die Fristen liegen zwischen 0 (nie) und 3650 Tagen."))
			return
		}
	}
	for key, n := range map[string]int{keyKeepReview: k.ReviewDays, keyKeepDiscarded: k.DiscardedDays, keyKeepCreated: k.CreatedDays} {
		if err := h.setAppSetting(r.Context(), key, fmt.Sprint(n)); err != nil {
			h.renderMailinSettings(w, r, nil, http.StatusInternalServerError, tr(lang, plainErr(err)))
			return
		}
	}
	http.Redirect(w, r, "/mailin/settings?ok=saved", http.StatusSeeOther)
}

// MailinPurgeNow: POST /mailin/settings/purge – Löschlauf sofort.
func (h *Handler) MailinPurgeNow(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.mailinMayAdmin(r) {
		http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	if _, err := h.mailinPurgeRun(r.Context()); err != nil {
		h.renderMailinSettings(w, r, nil, http.StatusBadGateway, tr(lang, plainErr(err)))
		return
	}
	http.Redirect(w, r, "/mailin/settings?ok=purged", http.StatusSeeOther)
}

// MailinBlockAdd: POST /mailin/settings/blocked – Adresse oder ganze Domain sperren.
func (h *Handler) MailinBlockAdd(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.mailinMayAdmin(r) {
		http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	key, err := mailin.BlockKey(r.PostFormValue("address"))
	if err != nil {
		msg := tr(lang, "Das ist keine gültige E-Mail-Adresse.")
		switch err {
		case mailin.ErrBlockEmpty:
			msg = tr(lang, "Bitte eine Adresse oder eine Domain angeben.")
		case mailin.ErrBlockDomain:
			msg = tr(lang, "Das ist keine gültige Domain (z. B. firma.de).")
		}
		h.renderMailinSettings(w, r, nil, http.StatusConflict, msg)
		return
	}
	reason := truncRunes(strings.TrimSpace(mailin.CleanLine(r.PostFormValue("reason"))), 200)
	if reason == "" {
		reason = "Von Hand gesperrt"
	}
	if _, err := h.db.Exec(r.Context(), `INSERT INTO mailin_blocked (address, reason, created_by) VALUES ($1, $2, $3::uuid) ON CONFLICT (address) DO NOTHING`,
		key, reason, getUser(r).ID); err != nil {
		h.renderMailinSettings(w, r, nil, http.StatusInternalServerError, tr(lang, plainErr(err)))
		return
	}
	http.Redirect(w, r, "/mailin/settings?ok=blocked", http.StatusSeeOther)
}

// MailinBlockDelete: POST /mailin/settings/blocked/delete – Sperre aufheben.
func (h *Handler) MailinBlockDelete(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.mailinMayAdmin(r) {
		http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	key := strings.ToLower(strings.TrimSpace(r.PostFormValue("address")))
	if key == "" {
		http.NotFound(w, r)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM mailin_blocked WHERE address = $1`, key); err != nil {
		h.renderMailinSettings(w, r, nil, http.StatusInternalServerError, tr(lang, plainErr(err)))
		return
	}
	http.Redirect(w, r, "/mailin/settings?ok=unblocked", http.StatusSeeOther)
}
