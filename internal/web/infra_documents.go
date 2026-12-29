package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Dokumente der Anlage als Baum (0.82.134): Art › (Unter-)Anlage › Datei nach Datum. Quellen sind
// die Anhänge der Anlage und aller sichtbaren Unteranlagen sowie die Anhänge ihrer Vorgänge
// (Störung, Ticket, Aufgabe, Wartung, Rüstzeit). Sicht und Abteilung kommen aus derselben
// Abfrage wie im Reiter „Vorgänge“ (infraRecordsCTE): je Anlage und Art einmal, keine Prüfung
// je Datei. Je Art zuerst die neuesten 200, „Weitere laden“ hängt über eine Seitenmarke
// (Zeitpunkt, Kennung) die nächsten an.

const infraDocsLimit = 200 // Dateien je Art und Schritt

// infraDocKinds: Reihenfolge und Schlüssel der Dokumentarten.
var infraDocKinds = []string{"protocol", "photo", "datasheet", "manual", "other"}

// infraDocKindSQL: Art einer Datei (a = attachments).
const infraDocKindSQL = `CASE WHEN a.doc_kind IN ('protocol','datasheet','manual') THEN a.doc_kind
	WHEN lower(COALESCE(a.mimetype,'')) LIKE 'image/%' THEN 'photo' ELSE 'other' END`

// infraDocsFilter: Filter der Teilansicht.
type infraDocsFilter struct {
	Kind     string // leer = alle Arten
	Search   string // LIKE-Muster für Dateiname und Beschriftung
	From, To *time.Time
	Oldest   bool // älteste zuerst
}

func parseInfraDocsFilter(r *http.Request) infraDocsFilter {
	q := r.URL.Query()
	var f infraDocsFilter
	for _, k := range infraDocKinds {
		if q.Get("kind") == k {
			f.Kind = k
		}
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		f.Search = likePattern(v)
	}
	// Grenzen als Ortstag [von 00:00, bis + 1 Tag 00:00) in der Zeitzone des Programms – wie die
	// Anzeige (time.Local), nicht nach der Sitzungszeitzone der Datenbank
	if t, err := time.ParseInLocation("2006-01-02", q.Get("from"), time.Local); err == nil {
		f.From = &t
	}
	if t, err := time.ParseInLocation("2006-01-02", q.Get("to"), time.Local); err == nil {
		next := t.AddDate(0, 0, 1)
		f.To = &next
	}
	f.Oldest = q.Get("order") == "old"
	return f
}

// infraDocsMark: Seitenmarke „Zeitpunkt|Kennung“ der letzten gezeigten Datei.
type infraDocsMark struct {
	At *time.Time // nil = von vorn
	ID string
}

func (m infraDocsMark) String() string {
	return m.At.UTC().Format(time.RFC3339Nano) + "|" + m.ID
}

func parseInfraDocsMark(s string) infraDocsMark {
	p := strings.Split(s, "|")
	if len(p) != 2 || !bareUUIDRe.MatchString(p[1]) {
		return infraDocsMark{}
	}
	at, err := time.Parse(time.RFC3339Nano, p[0])
	if err != nil {
		return infraDocsMark{}
	}
	return infraDocsMark{At: &at, ID: p[1]}
}

// InfraDocRow: eine Datei der Liste.
type InfraDocRow struct {
	ID, Name, Caption, Mime, URL string
	Date                         string // TT.MM.JJJJ
	Size                         string
	Icon                         string
	InfraID                      string
	at                           time.Time
	OriginKind, OriginTitle      string // Vorgangsart und Titel; leer = Datei hängt an der Anlage selbst
	OriginURL                    string
}

// InfraDocGroup: Dateien einer (Unter-)Anlage innerhalb einer Art.
type InfraDocGroup struct {
	InfraID string
	Path    string
	Rows    []InfraDocRow
}

// InfraDocKind: eine Art mit Gesamtzahl, Gruppen und „Weitere laden“.
type InfraDocKind struct {
	Key, Label, Icon string
	Total            int
	Shown            int
	Groups           []InfraDocGroup
	MoreURL          string
	Open             bool
}

// InfraDocsResult: Daten der Fragmente „infra-documents-results“ und „infra-documents-more“.
type InfraDocsResult struct {
	Lang   string
	Kinds  []InfraDocKind // Ersteinblick: alle Arten mit Dateien
	More   InfraDocKind   // „Weitere laden“: nur eine Art
	Next   bool
	Failed bool
	Total  int
}

// Language für die Übersetzung im Fragment.
func (r *InfraDocsResult) Language() string { return r.Lang }

var infraDocKindMeta = map[string][2]string{
	"protocol":  {"Wartungsprotokolle", "ti-clipboard-check"},
	"photo":     {"Fotos", "ti-photo"},
	"datasheet": {"Datenblätter", "ti-file-description"},
	"manual":    {"Handbücher", "ti-book"},
	"other":     {"Sonstige Dokumente", "ti-file"},
}

// infraDocsCTE hängt an die Vorgangs-CTE (infraRecordsCTE) die Dokumentquellen an. Parameter wie
// dort ($1 Anlage, $2 Unteranlagen = true, $6 sichtbare Vorgangsarten); danach die Argumente der
// Sicht. Die Filter ($n+1 …) kommen im Aufruf. Rückgabe: SQL und die Argumente der Sicht.
func infraDocsCTE(s *deptScope) (string, []any) {
	cte, sargs := infraRecordsCTE(s)
	visible := "vis"
	if s == nil {
		visible = "scope"
	}
	cte += `,
dvis AS MATERIALIZED (SELECT id FROM ` + visible + `),
docs AS (
	SELECT a.id, a.filename, COALESCE(a.caption,'') AS caption, COALESCE(a.mimetype,'') AS mimetype, a.filepath,
	       COALESCE(a.size_bytes,0) AS size_bytes, a.created_at, ` + infraDocKindSQL + ` AS dkind,
	       d.id AS infra, COALESCE(p.kind, '')::text AS okind, COALESCE(p.title, '')::text AS otitle, COALESCE(p.url, '')::text AS ourl
	  FROM dvis d JOIN attachments a ON a.ref_type = 'infrastructure' AND a.ref_id = d.id
	  -- Anlagen-Kopie eines Wartungsprotokolls: Herkunft aus protocol_task_id (maintenance_protocol.go),
	  -- nur wenn die Person den Auftrag sehen darf (er steht in hits)
	  LEFT JOIN hits p ON a.protocol_task_id IS NOT NULL AND p.kind = 'maintenance_task' AND p.id::uuid = a.protocol_task_id AND p.infra = d.id
	UNION ALL
	SELECT a.id, a.filename, COALESCE(a.caption,''), COALESCE(a.mimetype,''), a.filepath,
	       COALESCE(a.size_bytes,0), a.created_at, ` + infraDocKindSQL + `,
	       h.infra, h.kind, h.title, h.url
	  FROM hits h JOIN attachments a ON a.ref_type = h.kind AND a.ref_id = h.id::uuid
	 WHERE h.kind <> 'downtime'
	   AND NOT (a.doc_kind = 'protocol' AND h.kind = 'maintenance_task' AND EXISTS (SELECT 1 FROM attachments i
	        WHERE i.ref_type = 'infrastructure' AND i.ref_id = h.infra AND i.ref_id IN (SELECT id FROM dvis)
	          AND i.protocol_task_id = h.id::uuid AND i.doc_kind = 'protocol' AND i.filename = a.filename
          AND COALESCE(i.size_bytes,0) = COALESCE(a.size_bytes,0)))
)`
	return cte, sargs
}

// infraDocsWhere: Filter auf „docs“; Platzhalter ab $n+1 (Suche, von, bis, Art).
func infraDocsWhere(n int) string {
	return fmt.Sprintf(`($%d::text = '' OR filename ILIKE $%[1]d::text OR caption ILIKE $%[1]d::text)
	   AND ($%d::timestamptz IS NULL OR created_at >= $%[2]d::timestamptz)
	   AND ($%d::timestamptz IS NULL OR created_at < $%[3]d::timestamptz)
	   AND ($%d::text = '' OR dkind = $%[4]d::text)`, n+1, n+2, n+3, n+4)
}

func infraDocsSQLOrder(oldest bool) (cmp, dir string) {
	if oldest {
		return ">", "ASC"
	}
	return "<", "DESC"
}

// loadInfraDocs lädt die Dokumente der Anlage: beim ersten Schritt alle Arten (je Art die ersten
// 200), mit Marke eine Art weiter.
func (h *Handler) loadInfraDocs(ctx context.Context, r *http.Request, infraID string) (*InfraDocsResult, error) {
	return h.loadInfraDocsOf(ctx, r, infraID, func(string) bool { return true })
}

// loadInfraDocsOf: wie loadInfraDocs, aber nur mit Dateien von Vorgangsarten, die keep zulässt (PDH-App:
// Freigabe des Geräts). Dateien an der Anlage selbst sind immer dabei.
func (h *Handler) loadInfraDocsOf(ctx context.Context, r *http.Request, infraID string, keep func(kind string) bool) (*InfraDocsResult, error) {
	f := parseInfraDocsFilter(r)
	visible := h.infraRecordKindsVisible(r, infraID)
	kindList := []string{}
	for _, k := range infraRecordKinds {
		if visible[k] && k != "downtime" && keep(k) {
			kindList = append(kindList, k)
		}
	}
	cte, sargs := infraDocsCTE(h.requestScope(r))
	args := append([]any{infraID, true, "", (*time.Time)(nil), (*time.Time)(nil), kindList, ""}, sargs...)
	n := len(args)
	args = append(args, f.Search, f.From, f.To, f.Kind)
	hidden, err := h.hiddenProtocolFiles(ctx, h.constructionSight(r))
	if err != nil {
		return nil, err
	}
	hiddenIDs := []string{}
	for k := range hidden {
		if bareUUIDRe.MatchString(k) {
			hiddenIDs = append(hiddenIDs, k)
		}
	}
	args = append(args, hiddenIDs)
	where := infraDocsWhere(n) + fmt.Sprintf(" AND NOT (id = ANY($%d::uuid[]))", n+5)
	mark := parseInfraDocsMark(r.URL.Query().Get("after"))
	res := &InfraDocsResult{Lang: h.requestLang(r), Next: mark.At != nil && f.Kind != ""}
	cmp, dir := infraDocsSQLOrder(f.Oldest)
	var rows []InfraDocRow
	counts := map[string]int{}
	byKind := map[string][]InfraDocRow{}
	err = h.queryWithoutJIT(ctx, func(tx pgx.Tx) error {
		if !res.Next {
			cr, err := tx.Query(ctx, cte+` SELECT dkind, count(*)::int FROM docs WHERE `+where+` GROUP BY dkind`, args...)
			if err != nil {
				return err
			}
			for cr.Next() {
				var k string
				var c int
				if err := cr.Scan(&k, &c); err != nil {
					cr.Close()
					return err
				}
				counts[k] = c
				res.Total += c
			}
			cr.Close()
			if err := cr.Err(); err != nil {
				return err
			}
		}
		var markID any
		if mark.At != nil {
			markID = mark.ID
		}
		qargs := append(append([]any{}, args...), mark.At, markID, infraDocsLimit+1)
		m := n + 6
		sqlText := cte + fmt.Sprintf(`
SELECT dkind, id::text, filename, caption, mimetype, filepath, size_bytes, created_at, infra::text, okind, otitle, ourl FROM (
	SELECT *, row_number() OVER (PARTITION BY dkind ORDER BY created_at %[1]s, id %[1]s) AS rn
	  FROM docs WHERE `+where+`
	   AND ($%[2]d::timestamptz IS NULL OR (created_at, id) %[3]s ($%[2]d::timestamptz, $%[4]d::uuid))
) x WHERE rn <= $%[5]d
 ORDER BY dkind, created_at %[1]s, id %[1]s`, dir, m, cmp, m+1, m+2)
		dr, err := tx.Query(ctx, sqlText, qargs...)
		if err != nil {
			return err
		}
		defer dr.Close()
		for dr.Next() {
			var k string
			var row InfraDocRow
			var at time.Time
			var size int64
			var fp string
			if err := dr.Scan(&k, &row.ID, &row.Name, &row.Caption, &row.Mime, &fp, &size, &at, &row.InfraID,
				&row.OriginKind, &row.OriginTitle, &row.OriginURL); err != nil {
				return err
			}
			row.at = at
			row.URL = infraDocURL(fp)
			row.Date = at.Local().Format("02.01.2006")
			row.Size = infraDocSize(size)
			row.Icon = infraDocKindMeta[k][1]
			row.Caption = strings.TrimSpace(row.Caption)
			byKind[k] = append(byKind[k], row)
			rows = append(rows, row)
		}
		return dr.Err()
	})
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, row := range rows {
		ids[row.InfraID] = true
	}
	paths := h.infraDocPaths(ctx, infraID, ids)
	q := r.URL.Query()
	shownBefore, _ := strconv.Atoi(q.Get("shown"))
	totalBefore, _ := strconv.Atoi(q.Get("total"))
	for _, k := range infraDocKinds {
		list := byKind[k]
		if len(list) == 0 && !(res.Next && f.Kind == k) {
			continue
		}
		kd := InfraDocKind{Key: k, Label: infraDocKindMeta[k][0], Icon: infraDocKindMeta[k][1], Total: counts[k]}
		if res.Next {
			kd.Total = totalBefore
		}
		if len(list) > infraDocsLimit {
			list = list[:infraDocsLimit]
			last := list[len(list)-1]
			kd.MoreURL = infraDocsMark{At: &last.at, ID: last.ID}.String()
		}
		kd.Shown = len(list)
		if res.Next {
			kd.Shown += shownBefore
		}
		kd.Groups = groupInfraDocs(list, paths)
		kd.Open = f.Kind != "" || len(counts) == 1
		res.Kinds = append(res.Kinds, kd)
	}
	return res, nil
}

// groupInfraDocs ordnet die Dateien (schon nach Datum sortiert) nach Anlage; die Anlagen stehen
// in der Reihenfolge ihrer ersten Datei.
func groupInfraDocs(list []InfraDocRow, paths map[string]string) []InfraDocGroup {
	var groups []InfraDocGroup
	idx := map[string]int{}
	for _, row := range list {
		i, ok := idx[row.InfraID]
		if !ok {
			i = len(groups)
			idx[row.InfraID] = i
			groups = append(groups, InfraDocGroup{InfraID: row.InfraID, Path: paths[row.InfraID]})
		}
		groups[i].Rows = append(groups[i].Rows, row)
	}
	return groups
}

// infraDocPaths: Pfad der Anlagen ab der gezeigten Anlage („Linie 2 › Presse 3“) – nur
// Anlagen unterhalb davon, also keine Namen darüber.
func (h *Handler) infraDocPaths(ctx context.Context, root string, ids map[string]bool) map[string]string {
	out := map[string]string{}
	if len(ids) == 0 || h.db == nil {
		return out
	}
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	rows, err := h.db.Query(ctx, `WITH RECURSIVE p(id, path) AS (
			SELECT id, name::text FROM infrastructure WHERE id = $1::uuid
			UNION ALL
			SELECT i.id, p.path || ' › ' || i.name FROM infrastructure i JOIN p ON i.parent_id = p.id)
		SELECT id::text, path FROM p WHERE id = ANY($2::uuid[])`, root, list)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, path string
		if rows.Scan(&id, &path) == nil {
			out[id] = path
		}
	}
	return out
}

// infraDocURL: Adresse der Datei im Ordner uploads (wie in der Bilderleiste).
func infraDocURL(fp string) string {
	parts := strings.Split(strings.TrimPrefix(fp, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "/uploads/" + strings.Join(parts, "/")
}

func infraDocSize(b int64) string {
	switch {
	case b <= 0:
		return ""
	case b < 1024*1024:
		return fmt.Sprintf("%d KB", (b+1023)/1024)
	}
	return strings.Replace(fmt.Sprintf("%.1f MB", float64(b)/(1024*1024)), ".", ",", 1)
}

func infraDocsURL(infraID string, q url.Values) string {
	return "/infrastructure/" + url.PathEscape(infraID) + "/documents?" + q.Encode()
}

// InfraDocsWeb liefert das Fragment der Dokumente (htmx).
func (h *Handler) InfraDocsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if h.db == nil {
		fmt.Fprint(w, `<div class="li-sub">Keine Datenbank</div>`)
		return
	}
	id := chi.URLParam(r, "id")
	res, err := h.loadInfraDocs(r.Context(), r, id)
	if err != nil {
		componentLog("anlagen").Error().Err(err).Str("anlage", id).Msg("anlagen-dokumente laden")
		res := &InfraDocsResult{Lang: h.requestLang(r), Failed: true}
		if parseInfraDocsMark(r.URL.Query().Get("after")).At != nil {
			res.Next = true
			res.More = InfraDocKind{MoreURL: infraDocsURL(id, r.URL.Query())}
			h.renderFragment(w, "infra-documents-more", res)
			return
		}
		h.renderFragment(w, "infra-documents-results", res)
		return
	}
	if res.Next {
		if len(res.Kinds) > 0 {
			res.More = res.Kinds[0]
		}
		if res.More.MoreURL != "" {
			q := r.URL.Query()
			q.Set("after", res.More.MoreURL)
			q.Set("shown", strconv.Itoa(res.More.Shown))
			q.Set("total", strconv.Itoa(res.More.Total))
			res.More.MoreURL = infraDocsURL(id, q)
		}
		h.renderFragment(w, "infra-documents-more", res)
		return
	}
	for i := range res.Kinds {
		if res.Kinds[i].MoreURL != "" {
			q := r.URL.Query()
			q.Set("kind", res.Kinds[i].Key)
			q.Set("after", res.Kinds[i].MoreURL)
			q.Set("shown", strconv.Itoa(res.Kinds[i].Shown))
			q.Set("total", strconv.Itoa(res.Kinds[i].Total))
			res.Kinds[i].MoreURL = infraDocsURL(id, q)
		}
	}
	h.renderFragment(w, "infra-documents-results", res)
}
