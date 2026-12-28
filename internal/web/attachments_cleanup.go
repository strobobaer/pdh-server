package web

import (
	"context"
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

// attachCleanupSQL: Abfrage der Anhänge ohne Vorgang als Tabelle „orphan“; some: nur die Anhänge $1 (uuid[]). Den Vorgang
// gibt es unter keiner Art mehr, er wurde nicht umgewandelt, und keine feste Spalte nennt den Anhang oder seine Datei.
// Ob ein Text, eine Folie oder ein Dokument darauf verweist, prüft zusätzlich attachments.Linked (teurer, deshalb nur für
// die gezeigten und die gewählten).
func attachCleanupSQL(some bool) string {
	var refs, gone []string
	for _, k := range attachCleanupKinds {
		refs = append(refs, "'"+k.Ref+"'")
		gone = append(gone, "NOT EXISTS (SELECT 1 FROM "+k.Table+" x WHERE x.id = a.ref_id)")
	}
	// Umwandeln: auch ein Stillstand kann aus einem Vorgang entstanden sein
	gone = append(gone, "NOT EXISTS (SELECT 1 FROM downtimes x WHERE x.id = a.ref_id)")
	only := ""
	if some {
		only = "a.id = ANY($1::uuid[]) AND "
	}
	return `WITH candidate AS MATERIALIZED (
		SELECT a.id, a.ref_type, a.ref_id, a.filename, a.filepath, a.size_bytes, a.created_at,
			` + attachments.NormPathSQL("a.filepath") + ` AS rel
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

// attachCleanupBatch, attachCleanupBatches: Die Liste prüft die ältesten Anhänge stapelweise auf Verweise, bis die Seite
// voll ist, höchstens so viele Stapel.
const (
	attachCleanupBatch   = 200
	attachCleanupBatches = 10
	attachCleanupTimeout = time.Minute
)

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
	Total    int // ohne Vorgang, noch ohne Prüfung auf Verweise
	Size     string
	Linked   int // davon beim Laden der Liste übersprungen, weil etwas auf sie verweist
	Files    []string
	Done     []attachCleanupDone
	Mirror   bool
	Max      int
	Msg, Err string
}

// attachCleanupTotal: Zahl und Größe aller Anhänge ohne Vorgang.
func (h *Handler) attachCleanupTotal(ctx context.Context) (n int, size int64, err error) {
	err = h.db.QueryRow(ctx, attachCleanupSQL(false)+`SELECT count(*), COALESCE(sum(size_bytes::bigint), 0) FROM orphan`).Scan(&n, &size)
	return n, size, err
}

// attachCleanupList: die ältesten verwaisten Anhänge, auf die auch kein Text verweist.
func (h *Handler) attachCleanupList(ctx context.Context, lang string) (out []attachCleanupRow, linked int, err error) {
	for n := 0; n < attachCleanupBatches; n++ {
		rows, err := h.db.Query(ctx, attachCleanupSQL(false)+`SELECT id::text, filename, ref_type, size_bytes::bigint, rel, created_at
			FROM orphan ORDER BY created_at, id LIMIT $1 OFFSET $2`, attachCleanupBatch, n*attachCleanupBatch)
		if err != nil {
			return nil, 0, err
		}
		var targets []attachments.LinkTarget
		batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (x attachCleanupRow, err error) {
			var ref, rel string
			var b int64
			err = row.Scan(&x.ID, &x.Name, &ref, &b, &rel, &x.At)
			x.Kind, x.Size = tr(lang, attachCleanupLabel(ref)), humanSize(b)
			x.URL = (&url.URL{Path: "/uploads/" + rel}).String()
			targets = append(targets, attachments.LinkTarget{ID: x.ID, Path: rel})
			return x, err
		})
		if err != nil {
			return nil, 0, err
		}
		used, err := attachments.Linked(ctx, h.db, targets)
		if err != nil {
			return nil, 0, err
		}
		for _, x := range batch {
			if used[x.ID] {
				linked++
			} else if out = append(out, x); len(out) == attachCleanupMax {
				return out, linked, nil
			}
		}
		if len(batch) < attachCleanupBatch {
			break
		}
	}
	return out, linked, nil
}

func (h *Handler) attachCleanupData(r *http.Request) (AttachCleanupData, error) {
	ctx, stop := context.WithTimeout(r.Context(), attachCleanupTimeout)
	defer stop()
	d := AttachCleanupData{BaseData: h.baseData(r, "attachments-cleanup", "Anhänge aufräumen", "Anhänge aufräumen"),
		Mirror: h.Mirror().On, Max: attachCleanupMax, Msg: r.URL.Query().Get("msg"), Err: r.URL.Query().Get("err")}
	n, size, err := h.attachCleanupTotal(ctx)
	if err != nil {
		return d, err
	}
	d.Total, d.Size = n, humanSize(size)
	if d.Rows, d.Linked, err = h.attachCleanupList(ctx, h.requestLang(r)); err != nil {
		return d, err
	}
	rows, err := h.db.Query(ctx, `SELECT filename FROM attachment_cleanup_files ORDER BY created_at, attachment_id LIMIT $1`, attachCleanupMax)
	if err != nil {
		return d, err
	}
	if d.Files, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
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

// attachCleanupRows löscht die Einträge der gewählten Anhänge, die immer noch verwaist sind, alle oder keinen. Je Eintrag
// bleibt eine Zeile in attachment_cleanup_files, bis auch die Datei weg ist.
func (h *Handler) attachCleanupRows(ctx context.Context, ids []string, uid string) (gone []attachments.Attachment, err error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // nach dem Commit ohne Wirkung
	load := func() (list []attachments.Attachment, targets []attachments.LinkTarget, err error) {
		rows, err := tx.Query(ctx, attachCleanupSQL(true)+`SELECT id::text, ref_type, ref_id::text, filename, filepath, size_bytes FROM orphan ORDER BY id`, ids)
		if err != nil {
			return nil, nil, err
		}
		list, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (a attachments.Attachment, err error) {
			err = row.Scan(&a.ID, &a.RefType, &a.RefID, &a.Filename, &a.Filepath, &a.SizeBytes)
			targets = append(targets, attachments.LinkTarget{ID: a.ID, Path: a.Filepath})
			return a, err
		})
		return list, targets, err
	}
	// Die Suche in allen Texten dauert; sie läuft vor der Sperre, damit währenddessen Hochladen weiter geht.
	_, targets, err := load()
	if err != nil {
		return nil, err
	}
	used, err := attachments.Linked(ctx, tx, targets)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return nil, err
	}
	// Ab jetzt kommt kein Anhang dazu und keiner wechselt den Vorgang (Umwandeln)
	if _, err := tx.Exec(ctx, `LOCK TABLE attachments IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, err
	}
	list, _, err := load()
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if used[a.ID] {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO attachment_cleanup_files (attachment_id, ref_type, ref_id, filename, filepath)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5)`, a.ID, a.RefType, a.RefID, a.Filename, a.Filepath); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM attachments WHERE id = $1::uuid`, a.ID); err != nil {
			return nil, err
		}
		if err := writeHistory(ctx, tx, attachCleanupHistRef, a.ID, "attachment_cleanup", "Anhang", a.Filename, "",
			a.Filename+" ("+attachCleanupLabel(a.RefType)+", "+humanSize(int64(a.SizeBytes))+")", uid); err != nil {
			return nil, err
		}
		gone = append(gone, a)
	}
	return gone, tx.Commit(ctx)
}

// attachCleanupFiles entfernt nach dem Commit die gemerkten Dateien samt Kopie in Nextcloud (die ältesten zuerst; ids leer
// = alle) und gibt die Namen derer zurück, die noch da sind. Zuvor sucht es noch einmal in allen Spalten nach Verweisen: Bis
// hierher konnte jemand die Datei neu verlinken. Es bleibt nur die Zeit zwischen dieser Suche und dem Löschen der Datei
// (Bruchteile einer Sekunde bis wenige Sekunden); gegen Zeilen in attachments schützt zusätzlich die Sperre in
// RemoveUnusedFile.
func (h *Handler) attachCleanupFiles(ctx context.Context, ids []string) (left []string, err error) {
	seen := []string{} // jeder Vermerk kommt je Aufruf einmal dran, auch wenn er stehen bleibt
	for {
		rows, err := h.db.Query(ctx, `SELECT attachment_id::text, ref_type, ref_id::text, filename, filepath FROM attachment_cleanup_files
			WHERE (cardinality($1::uuid[]) = 0 OR attachment_id = ANY($1::uuid[])) AND attachment_id <> ALL($3::uuid[])
			ORDER BY created_at, attachment_id LIMIT $2`, ids, attachCleanupMax, seen)
		if err != nil {
			return left, err
		}
		var targets []attachments.LinkTarget
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (a attachments.Attachment, err error) {
			err = row.Scan(&a.ID, &a.RefType, &a.RefID, &a.Filename, &a.Filepath)
			targets = append(targets, attachments.LinkTarget{ID: a.ID, Path: a.Filepath})
			return a, err
		})
		if err != nil || len(list) == 0 {
			return left, err
		}
		used, err := attachments.Linked(ctx, h.db, targets)
		if err != nil {
			return left, err
		}
		for _, a := range list {
			seen = append(seen, a.ID)
			if used[a.ID] || attachments.RemoveUnusedFile(ctx, h.db, a.Filepath) != nil || attachments.RemoveUnusedCopy(ctx, h.db, a) != nil {
				left = append(left, a.Filename)
				continue
			}
			if _, err := h.db.Exec(ctx, `DELETE FROM attachment_cleanup_files WHERE attachment_id = $1::uuid`, a.ID); err != nil {
				componentLog("bereinigung").Error().Err(err).Str("anhang", a.ID).Msg("anhänge aufräumen: vermerk")
			}
		}
	}
}

// AttachCleanupWeb: POST /admin/anhaenge – die gewählten Anhänge (Felder id) endgültig löschen; retry=1: übrige Dateien.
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
	retry := r.PostForm.Get("retry") == "1"
	switch {
	case retry:
		ids = []string{}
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
	uid := getUser(r).ID
	msg := ""
	if !retry {
		ctx, stop := context.WithTimeout(r.Context(), attachCleanupTimeout)
		defer stop()
		gone, err := h.attachCleanupRows(ctx, ids, uid)
		if err != nil {
			componentLog("bereinigung").Error().Err(err).Msg("anhänge aufräumen")
			back("err", tr(lang, "Es wurde nichts gelöscht:")+" "+h.errText(r, err))
			return
		}
		var size int64
		kept := len(ids) - len(gone)
		ids = ids[:0]
		for _, a := range gone {
			ids = append(ids, a.ID)
			size += int64(a.SizeBytes)
			componentLog("bereinigung").Info().Str("anhang", a.ID).Str("art", a.RefType).Str("vorgang", a.RefID).Str("benutzer", uid).Msg("verwaister anhang gelöscht")
		}
		msg = tr(lang, "Gelöscht: %d (%s).", len(gone), humanSize(size))
		if kept > 0 {
			msg += " " + tr(lang, "Nicht gelöscht: %d – noch gebraucht oder schon weg.", kept)
		}
		if len(gone) == 0 {
			back("msg", msg)
			return
		}
	}
	// Die Dateien gehen erst jetzt, nach dem Commit – auch wenn die Anfrage inzwischen abgebrochen ist.
	ctx, stop := context.WithTimeout(context.WithoutCancel(r.Context()), attachCleanupTimeout)
	defer stop()
	left, err := h.attachCleanupFiles(ctx, ids)
	switch {
	case err != nil:
		componentLog("bereinigung").Error().Err(err).Msg("anhänge aufräumen: dateien")
		back("err", strings.TrimSpace(msg+" "+tr(lang, "Einträge gelöscht, Dateien nicht:")+" "+h.errText(r, err)))
	case len(left) > 0:
		names := strings.Join(left[:min(len(left), 5)], ", ")
		if len(left) > 5 {
			names += " …"
		}
		back("err", strings.TrimSpace(msg+" "+tr(lang, "Eintrag gelöscht, Datei nicht: %s. Unten kannst du es noch einmal versuchen.", names)))
	case retry:
		back("msg", tr(lang, "Die übrigen Dateien sind weg."))
	default:
		back("msg", msg)
	}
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
