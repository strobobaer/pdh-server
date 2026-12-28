package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/attachments"
)

// Anhänge gelöschter Vorgänge aufräumen (0.82.488). Vor 0.82.449 blieben beim endgültigen Löschen eines Vorgangs Zeile
// und Datei des Anhangs liegen. Diese Seite zeigt sie und löscht nur, was jemand auswählt; es gibt keinen Lauf von selbst.
//
// Im Zweifel nie löschen: Es zählen nur Anhänge der Vorgangsarten in attachCleanupKinds. Alles andere (Anlage, Teil,
// Lagerort, Dokument, Foto an einem Prüfpunkt, unbekannte Arten) gilt hier nie als verwaist.
//
// Ein verwaister Anhang gehört zu keiner Abteilung mehr, die sich feststellen ließe. Deshalb dürfen das nur
// Administratoren mit dem Recht überall, nie jemand mit der Grenze der Stammabteilung.

const (
	permAttachCleanup    = "system.attachments_cleanup"
	attachCleanupURL     = "/admin/anhaenge"
	attachCleanupMax     = 100 // so viele zeigt die Seite, und so viele gehen auf einmal
	attachCleanupHistRef = "attachment"
)

type attachCleanupKind struct{ Ref, Table, Label string }

// attachCleanupKinds: Vorgangsarten, deren Anhänge aufgeräumt werden dürfen.
var attachCleanupKinds = []attachCleanupKind{
	{"ticket", "tickets", "Ticket"},
	{"fault", "faults", "Störung"},
	{"task", "tasks", "Aufgabe"},
	{"maintenance_task", "maintenance_tasks", "Wartungsauftrag"},
	{setupRef, "setup_times", "Rüstzeit"},
	{"project", "projects", "Projekt"},
	{"kvp", "kvp_ideas", "KVP-Vorschlag"},
}

func attachCleanupLabel(ref string) string {
	for _, k := range attachCleanupKinds {
		if k.Ref == ref {
			return k.Label
		}
	}
	return ref
}

// attachCleanupSQL: Abfrage aller verwaisten Anhänge als Tabelle „orphan“; one: nur der Anhang $1. Verwaist heißt: Den
// Vorgang gibt es unter keiner Art mehr, er wurde nicht umgewandelt, und nichts anderes nennt den Anhang oder seine Datei.
func attachCleanupSQL(one bool) string {
	var refs, gone []string
	for _, k := range attachCleanupKinds {
		refs = append(refs, "'"+k.Ref+"'")
		gone = append(gone, "NOT EXISTS (SELECT 1 FROM "+k.Table+" x WHERE x.id = a.ref_id)")
	}
	// Umwandeln: auch ein Stillstand kann aus einem Vorgang entstanden sein
	gone = append(gone, "NOT EXISTS (SELECT 1 FROM downtimes x WHERE x.id = a.ref_id)")
	only := ""
	if one {
		only = "a.id = $1::uuid AND "
	}
	return `WITH candidate AS MATERIALIZED (
		SELECT a.id, a.ref_type, a.ref_id, a.filename, a.filepath, a.size_bytes, a.created_at,
			regexp_replace(replace(a.filepath, E'\\', '/'), '^/?(uploads/)?', '') AS rel
		  FROM attachments a
		 WHERE ` + only + `a.ref_type IN (` + strings.Join(refs, ", ") + `)
		   AND a.created_at < now() - interval '1 day'
		   AND COALESCE(a.doc_kind, '') NOT LIKE 'stocktake\_%'
		   AND ` + strings.Join(gone, "\n\t\t   AND ") + `
		   AND NOT EXISTS (SELECT 1 FROM record_moved m WHERE m.old_id = a.ref_id)
		   AND NOT EXISTS (SELECT 1 FROM maintenance_tasks x WHERE x.id = a.protocol_task_id)
	), orphan AS (
		SELECT c.* FROM candidate c
		 WHERE NOT EXISTS (SELECT 1 FROM protocols p WHERE p.task_attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM protocols p WHERE p.infra_attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM form_instances f WHERE f.pdf_attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM mailin_attachments m WHERE m.attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM tickets x WHERE x.record_image_attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM faults x WHERE x.record_image_attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM maintenance_tasks x WHERE x.record_image_attachment_id = c.id)
		   AND NOT EXISTS (SELECT 1 FROM mailin_attachments m WHERE c.rel <> '' AND strpos(replace(m.filepath, E'\\', '/'), c.rel) > 0)
		   AND NOT EXISTS (SELECT 1 FROM spare_parts s WHERE c.rel <> '' AND (strpos(COALESCE(s.image_url, ''), c.rel) > 0 OR strpos(COALESCE(s.description, ''), c.rel) > 0))
		   AND NOT EXISTS (SELECT 1 FROM users u WHERE c.rel <> '' AND strpos(replace(COALESCE(u.avatar_path, ''), E'\\', '/'), c.rel) > 0)
	) `
}

// mayAttachCleanup: nur Administratoren mit dem Recht überall und ohne Grenze der Stammabteilung.
func (h *Handler) mayAttachCleanup(r *http.Request) bool {
	return getUser(r) != nil && h.actorIsAdmin(r) && h.hasPermEverywhere(r, permAttachCleanup) && !h.adminHomeRestricted(r)
}

type attachCleanupRow struct {
	ID, Name, Kind, Size, URL string
	At                        time.Time
}

type attachCleanupDone struct {
	Text, By string
	At       time.Time
}

// AttachCleanupData: Seite „Anhänge aufräumen“.
type AttachCleanupData struct {
	BaseData
	Rows     []attachCleanupRow
	Total    int
	Size     string
	Done     []attachCleanupDone
	Mirror   bool
	Max      int
	Msg, Err string
}

// attachCleanupTotal: Zahl und Größe aller verwaisten Anhänge.
func (h *Handler) attachCleanupTotal(ctx context.Context) (n int, size int64, err error) {
	err = h.db.QueryRow(ctx, attachCleanupSQL(false)+`SELECT count(*), COALESCE(sum(size_bytes::bigint), 0) FROM orphan`).Scan(&n, &size)
	return n, size, err
}

func (h *Handler) attachCleanupData(r *http.Request) (AttachCleanupData, error) {
	ctx := r.Context()
	lang := h.requestLang(r)
	d := AttachCleanupData{BaseData: h.baseData(r, "attachments-cleanup", "Anhänge aufräumen", "Anhänge aufräumen"),
		Mirror: h.Mirror().On, Max: attachCleanupMax, Msg: r.URL.Query().Get("msg"), Err: r.URL.Query().Get("err")}
	n, size, err := h.attachCleanupTotal(ctx)
	if err != nil {
		return d, err
	}
	d.Total, d.Size = n, humanSize(size)
	rows, err := h.db.Query(ctx, attachCleanupSQL(false)+`SELECT id::text, filename, ref_type, size_bytes::bigint, rel, created_at
		FROM orphan ORDER BY created_at, id LIMIT $1`, attachCleanupMax)
	if err != nil {
		return d, err
	}
	if d.Rows, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (x attachCleanupRow, err error) {
		var ref, rel string
		var b int64
		err = row.Scan(&x.ID, &x.Name, &ref, &b, &rel, &x.At)
		x.Kind, x.Size = tr(lang, attachCleanupLabel(ref)), humanSize(b)
		x.URL = (&url.URL{Path: "/uploads/" + rel}).String()
		return x, err
	}); err != nil {
		return d, err
	}
	rows, err = h.db.Query(ctx, `SELECT COALESCE(v.message, ''), COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username, ''), v.created_at
		FROM record_history v LEFT JOIN users u ON u.id = v.created_by
		WHERE v.ref_type = $1 AND v.action = 'attachment_cleanup' ORDER BY v.created_at DESC, v.id DESC LIMIT 20`, attachCleanupHistRef)
	if err != nil {
		return d, err
	}
	d.Done, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (x attachCleanupDone, err error) {
		return x, row.Scan(&x.Text, &x.By, &x.At)
	})
	return d, err
}

// AttachCleanupPage: GET /admin/anhaenge.
func (h *Handler) AttachCleanupPage(w http.ResponseWriter, r *http.Request) {
	if !h.mayAttachCleanup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d, err := h.attachCleanupData(r)
	if err != nil {
		componentLog("bereinigung").Error().Err(err).Msg("anhänge aufräumen: liste")
		d.Err = h.errText(r, err)
	}
	h.render(w, "attachments_cleanup", d)
}

// attachCleanupOne löscht einen Anhang, wenn er unter der Sperre immer noch verwaist ist (sonst pgx.ErrNoRows). shared:
// Ein anderer Anhang desselben früheren Vorgangs heißt genauso und teilt sich die Kopie in Nextcloud.
func (h *Handler) attachCleanupOne(ctx context.Context, id, uid string) (a attachments.Attachment, shared bool, err error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return a, false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach dem Commit ohne Wirkung
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return a, false, err
	}
	// Solange kommt kein Anhang dazu und keiner wechselt den Vorgang (Umwandeln)
	if _, err := tx.Exec(ctx, `LOCK TABLE attachments IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return a, false, err
	}
	a.ID = id
	if err := tx.QueryRow(ctx, attachCleanupSQL(true)+`SELECT ref_type, ref_id::text, filename, filepath, size_bytes FROM orphan`, id).
		Scan(&a.RefType, &a.RefID, &a.Filename, &a.Filepath, &a.SizeBytes); err != nil {
		return a, false, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM attachments WHERE id = $1::uuid`, id); err != nil {
		return a, false, err
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND filename = $3)`,
		a.RefType, a.RefID, a.Filename).Scan(&shared); err != nil {
		return a, false, err
	}
	if err := writeHistory(ctx, tx, attachCleanupHistRef, id, "attachment_cleanup", "Anhang", a.Filename, "",
		a.Filename+" ("+attachCleanupLabel(a.RefType)+", "+humanSize(int64(a.SizeBytes))+")", uid); err != nil {
		return a, false, err
	}
	return a, shared, tx.Commit(ctx)
}

// AttachCleanupWeb: POST /admin/anhaenge – die gewählten Anhänge (Felder id) endgültig löschen.
func (h *Handler) AttachCleanupWeb(w http.ResponseWriter, r *http.Request) {
	if !h.mayAttachCleanup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	lang := h.requestLang(r)
	if h.Mirror().On {
		http.Error(w, tr(lang, "Dieser Server ist gerade nicht der aktive. Bitte am aktiven Server aufräumen."), http.StatusConflict)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden"), http.StatusBadRequest)
		return
	}
	back := func(key, msg string) {
		http.Redirect(w, r, attachCleanupURL+"?"+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	ids := slices.Compact(slices.Sorted(slices.Values(r.PostForm["id"])))
	switch {
	case len(ids) == 0:
		back("err", tr(lang, "Bitte mindestens einen Anhang auswählen."))
		return
	case len(ids) > attachCleanupMax:
		back("err", tr(lang, "Höchstens %d Anhänge auf einmal.", attachCleanupMax))
		return
	case slices.ContainsFunc(ids, func(id string) bool { return !bareUUIDRe.MatchString(id) }):
		http.Error(w, tr(lang, "Ungültige Auswahl."), http.StatusBadRequest)
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	var size int64
	done, kept := 0, 0
	var failed error
	for _, id := range ids {
		a, shared, err := h.attachCleanupOne(ctx, id, uid)
		if errors.Is(err, pgx.ErrNoRows) {
			kept++
			continue
		}
		if err != nil {
			failed = err
			break
		}
		// Die Datei geht erst jetzt, nach dem Commit; sie bleibt, wenn ein anderer Anhang sie nennt.
		if shared {
			attachments.RemoveUnusedFile(context.WithoutCancel(ctx), h.db, a.Filepath)
		} else {
			attachments.RemoveFiles(ctx, h.db, attachments.Removed{a})
		}
		done++
		size += int64(a.SizeBytes)
		componentLog("bereinigung").Info().Str("anhang", id).Str("art", a.RefType).Str("vorgang", a.RefID).Str("benutzer", uid).Msg("verwaister anhang gelöscht")
	}
	msg := tr(lang, "Gelöscht: %d (%s).", done, humanSize(size))
	if kept > 0 {
		msg += " " + tr(lang, "Nicht gelöscht: %d – noch gebraucht oder schon weg.", kept)
	}
	if failed != nil {
		componentLog("bereinigung").Error().Err(failed).Msg("anhänge aufräumen")
		back("err", msg+" "+tr(lang, "Danach abgebrochen:")+" "+h.errText(r, failed))
		return
	}
	back("msg", msg)
}

// loadStatAttachCleanup: Widget „Anhänge gelöschter Vorgänge“; Zahlen nur für die, die auch die Seite öffnen dürfen.
func loadStatAttachCleanup(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permAttachCleanup)
	if err != nil {
		return nil, err
	}
	if r == nil || !h.mayAttachCleanup(r) {
		return statData{Value: "–", Sub: tr(ctxLang(ctx), "nur für Administratoren"), Color: "accent"}, nil
	}
	n, size, err := h.attachCleanupTotal(ctx)
	if err != nil {
		return nil, err
	}
	return statData{Value: strconv.Itoa(n), Sub: humanSize(size), Color: "accent", URL: attachCleanupURL}, nil
}
