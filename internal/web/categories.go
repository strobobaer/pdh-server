package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"
)

// Kategorien (#): frei pflegbare Schlagworte (Standard: Energie,
// Optimierung, Zufriedenheit, Versuch, Produktiv, Efficio), die an jedem
// Vorgang und Stammdatensatz vergeben werden koennen. Die Kopfleiste jeder
// Detailseite laedt sie ueber
//   {{template "record-meta-slot" (dict "Module" "ticket" "ID" .Ticket.ID)}}
// Die Seite /categories zeigt je Kategorie alle Datensaetze modulweit.

type categoryChip struct {
	ID, Name, Color, Icon string
	On, Active            bool
}

func (h *Handler) recordCategoryChips(ctx context.Context, module, id string) []categoryChip {
	rows, err := h.db.Query(ctx, `
		SELECT c.id::text, c.name, c.color, c.icon, rc.category_id IS NOT NULL, c.active
		  FROM categories c
		  LEFT JOIN record_categories rc ON rc.category_id = c.id AND rc.module = $1 AND rc.record_id = $2::uuid
		 WHERE c.active OR rc.category_id IS NOT NULL
		 ORDER BY c.sort_order, lower(c.name)`, module, id)
	if err != nil {
		log.Error().Err(err).Msg("kategorien laden")
		return nil
	}
	defer rows.Close()
	var out []categoryChip
	for rows.Next() {
		var c categoryChip
		if rows.Scan(&c.ID, &c.Name, &c.Color, &c.Icon, &c.On, &c.Active) == nil {
			out = append(out, c)
		}
	}
	return out
}

// RecordCategoryToggleWeb: POST /records/categories/{module}/{id} (category_id, on=1|0)
func (h *Handler) RecordCategoryToggleWeb(w http.ResponseWriter, r *http.Request) {
	m, id, ok := h.recordMetaContext(w, r)
	if !ok {
		return
	}
	if !h.hasPermRec(r, masterEditPerm(m), m.Key, id) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	u := getUser(r)
	catID := r.FormValue("category_id")
	var name string
	if err := h.db.QueryRow(ctx, `SELECT name FROM categories WHERE id = $1::uuid`, catID).Scan(&name); err != nil {
		h.renderRecordMeta(w, r, m, id, "", "Kategorie nicht gefunden")
		return
	}
	var err error
	if r.FormValue("on") == "1" {
		_, err = h.db.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id, created_by) VALUES ($1, $2::uuid, $3::uuid, $4)
			ON CONFLICT DO NOTHING`, m.Key, id, catID, nullID(u.ID))
		h.addHistory(ctx, historyRefType(m.Key), id, "category", "category", "", "#"+name, "Kategorie #"+name+" hinzugefügt", u.ID)
	} else {
		_, err = h.db.Exec(ctx, `DELETE FROM record_categories WHERE module = $1 AND record_id = $2::uuid AND category_id = $3::uuid`, m.Key, id, catID)
		h.addHistory(ctx, historyRefType(m.Key), id, "category", "category", "#"+name, "", "Kategorie #"+name+" entfernt", u.ID)
	}
	if err != nil {
		h.renderRecordMeta(w, r, m, id, "", err.Error())
		return
	}
	h.renderRecordMeta(w, r, m, id, "", "")
}

// ── Uebersichtsseite ─────────────────────────────────────────

type categoryView struct {
	ID, Name, Color, Icon string
	SortOrder, Count      int
	Active                bool
	// Zuständigkeit (Migration 245): Gruppe, Person, Verantwortliche ("" = keine).
	GroupID, UserID, ResponsibleID string
}

// assign: Zuständigkeit der Kategorie.
func (c categoryView) assign() assignValues {
	return assignValues{Group: c.GroupID, User: c.UserID, Responsible: c.ResponsibleID}
}

// categoryAssignNames: Feldnamen der drei Auswahlen im Formular der Kategorie.
var categoryAssignNames = [3]string{"assign_group_id", "assign_user_id", "responsible_user_id"}

type categoryRecord struct {
	Title, URL string
}

type categoryGroup struct {
	Module, Label, Icon string
	Items               []categoryRecord
}

type CategoriesPageData struct {
	BaseData
	Categories []categoryView
	Selected   *categoryView
	Groups     []categoryGroup
	CanManage  bool
	Icons      []string
	Msg, Err   string
	// Assign: Auswahlen der Zuständigkeit (nur mit CanManage).
	Assign []assignPick
}

var categoryIcons = []string{"ti-hash", "ti-bolt", "ti-trending-up", "ti-mood-smile", "ti-flask", "ti-player-play", "ti-rocket",
	"ti-leaf", "ti-shield-check", "ti-coin", "ti-clock", "ti-star", "ti-flag", "ti-bulb", "ti-recycle", "ti-users"}

func (h *Handler) canManageCategories(r *http.Request) bool { return h.hasPerm(r, "categories.manage") }

func (h *Handler) CategoriesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	d := CategoriesPageData{
		BaseData:  h.baseData(r, "categories", "Kategorien", "Kategorien"),
		CanManage: h.canManageCategories(r), Icons: categoryIcons, Msg: q.Get("msg"), Err: q.Get("err"),
	}
	rows, err := h.db.Query(ctx, `
		SELECT c.id::text, c.name, c.color, c.icon, c.sort_order, c.active,
		       (SELECT COUNT(*) FROM record_categories rc WHERE rc.category_id = c.id),
		       COALESCE(c.assign_group_id::text, ''), COALESCE(c.assign_user_id::text, ''), COALESCE(c.responsible_user_id::text, '')
		  FROM categories c ORDER BY c.active DESC, c.sort_order, lower(c.name)`)
	if err != nil {
		d.Err = err.Error()
	} else {
		for rows.Next() {
			var c categoryView
			if rows.Scan(&c.ID, &c.Name, &c.Color, &c.Icon, &c.SortOrder, &c.Active, &c.Count, &c.GroupID, &c.UserID, &c.ResponsibleID) == nil {
				d.Categories = append(d.Categories, c)
			}
		}
		rows.Close()
		// Zähler nur über Datensätze, die die Person sieht
		for module := range recordModules {
			hidden, ok := h.hiddenCategoryCounts(r, module)
			if !ok { // nie Rohzahlen zeigen
				for i := range d.Categories {
					d.Categories[i].Count = -1
				}
				break
			}
			for i := range d.Categories {
				d.Categories[i].Count -= hidden[d.Categories[i].ID]
			}
		}
	}
	sel := q.Get("c")
	for i := range d.Categories {
		if d.Categories[i].ID == sel || (sel == "" && i == 0 && d.Categories[i].Active) {
			d.Selected = &d.Categories[i]
		}
	}
	if d.CanManage {
		var cur assignValues
		if d.Selected != nil {
			cur = d.Selected.assign()
		}
		set := h.assignOptionSetFor(r)
		d.Assign = assignPicks(categoryAssignNames, cur, set, h.assignLabels(ctx, assignMissingIDs(set, cur)), false)
	}
	if d.Selected != nil {
		for _, module := range recordModuleOrder {
			fm, ok := fieldModuleByKey(module)
			if !ok {
				continue
			}
			// Projekt und KVP: je Datensatz Ansichtsrecht (Abteilung) oder beteiligt; „bearbeiten“
			// zeigt keine Titel (view_rights.go). Alle anderen Module wie bisher nach Recht.
			var canView func(string) bool
			if _, viewed := viewRights[module]; viewed {
				canView = h.viewFilter(r, module)
			} else if !(h.hasPerm(r, fm.ViewPerm) || h.hasPerm(r, fm.EditPerm)) {
				continue
			}
			mi := recordModules[module]
			g := categoryGroup{Module: module, Label: mi.Label, Icon: recordIcon(module)}
			// Mit Sichtfilter ohne SQL-Grenze lesen und nach dem Filtern bei 300 sichtbaren Einträgen
			// abbrechen – sonst zählten unsichtbare Datensätze gegen die Grenze.
			limitSQL := "LIMIT 300"
			if canView != nil {
				limitSQL = ""
			}
			rs, err := h.db.Query(ctx, fmt.Sprintf(`
				SELECT t.id::text, COALESCE(%s, '') FROM record_categories rc JOIN %s t ON t.id = rc.record_id
				 WHERE rc.module = $1 AND rc.category_id = $2::uuid ORDER BY rc.created_at DESC `+limitSQL, mi.TitleExpr, mi.Table),
				module, d.Selected.ID)
			if err != nil {
				log.Error().Err(err).Str("module", module).Msg("kategorie-datensaetze")
				continue
			}
			for rs.Next() && len(g.Items) < 300 {
				var id, title string
				if rs.Scan(&id, &title) == nil && (canView == nil || canView(id)) {
					g.Items = append(g.Items, categoryRecord{Title: title, URL: mi.Path + id})
				}
			}
			rs.Close()
			if len(g.Items) > 0 {
				d.Groups = append(d.Groups, g)
			}
		}
	}
	h.render(w, "categories", d)
}

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// CategorySaveWeb: POST /categories (id leer = neu)
func (h *Handler) CategorySaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageCategories(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := r.FormValue("id")
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(r.FormValue("name")), "#"))
	color := r.FormValue("color")
	icon := r.FormValue("icon")
	sort := formInt(r, "sort_order", 100)
	ctx := r.Context()
	// Zuständigkeit: nur Personen/Gruppen aus Abteilungen mit Bearbeiten-Recht
	// der Arten; ein unveränderter fremder Wert bleibt (Entwurf Abschnitt 4).
	// Lesen, Prüfen und Schreiben in einer Transaktion (SELECT … FOR UPDATE):
	// ein gleichzeitiges Speichern überschreibt nichts mit einem alten Stand, und
	// ist der bisherige Stand nicht lesbar, wird nichts gespeichert (ausgelassene
	// Felder würden sonst geleert).
	denied := false
	err := func() error {
		if err := checkCategoryName(name); err != nil {
			return err
		}
		if !colorRe.MatchString(color) {
			color = "#6366f1"
		}
		if !categoryIconOK(icon) {
			icon = "ti-hash"
		}
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return errCategoryNotSaved
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		var cur assignValues
		if id != "" {
			if !bareUUIDRe.MatchString(id) {
				return errCategoryNotFound
			}
			err := tx.QueryRow(ctx, `SELECT COALESCE(assign_group_id::text, ''), COALESCE(assign_user_id::text, ''),
				COALESCE(responsible_user_id::text, '') FROM categories WHERE id = $1::uuid FOR UPDATE`, id).Scan(&cur.Group, &cur.User, &cur.Responsible)
			if errors.Is(err, pgx.ErrNoRows) {
				return errCategoryNotFound
			}
			if err != nil {
				log.Error().Err(err).Str("kategorie", id).Msg("kategorie: bisherigen stand lesen")
				return errCategoryNotSaved
			}
		}
		next := assignFromForm(r, categoryAssignNames, cur)
		if !h.mayChangeAssign(ctx, tx, r, cur, next) {
			denied = true
			return errCategoryAssignDenied
		}
		if id, err = storeCategory(ctx, tx, id, name, color, icon, sort, next); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}()
	if denied && r.Header.Get("HX-Request") == "true" {
		http.Error(w, errCategoryAssignDenied.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "idx_categories_name") {
			msg = "Eine Kategorie mit diesem Namen gibt es bereits."
		}
		http.Redirect(w, r, "/categories?c="+url.QueryEscape(id)+"&err="+url.QueryEscape(msg), http.StatusSeeOther)
		return
	}
	h.iconChoicesChanged() // gewähltes Symbol sofort in die Symbol-Stildatei einbetten
	http.Redirect(w, r, "/categories?c="+url.QueryEscape(id)+"&msg="+url.QueryEscape("Kategorie #"+name+" gespeichert."), http.StatusSeeOther)
}

// checkCategoryName, categoryIconOK, storeCategory: gemeinsamer Prüf- und Speicherweg der Seite
// „Kategorien“ und des KI-Zugangs (mcp_setup.go).
func checkCategoryName(name string) error {
	if name == "" || len([]rune(name)) > 60 {
		return errors.New("Bitte einen Namen (max. 60 Zeichen) angeben.")
	}
	return nil
}

func categoryIconOK(icon string) bool {
	return strings.HasPrefix(icon, "ti-") && !strings.ContainsAny(icon, " \"'<>")
}

// storeCategory legt an (id leer) oder ändert; liefert die Kennung.
func storeCategory(ctx context.Context, tx pgx.Tx, id, name, color, icon string, sort int, next assignValues) (string, error) {
	if id == "" {
		err := tx.QueryRow(ctx, `INSERT INTO categories (name, color, icon, sort_order, assign_group_id, assign_user_id, responsible_user_id)
			VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid, NULLIF($6, '')::uuid, NULLIF($7, '')::uuid) RETURNING id::text`,
			name, color, icon, sort, next.Group, next.User, next.Responsible).Scan(&id)
		return id, err
	}
	_, err := tx.Exec(ctx, `UPDATE categories SET name = $2, color = $3, icon = $4, sort_order = $5,
		assign_group_id = NULLIF($6, '')::uuid, assign_user_id = NULLIF($7, '')::uuid, responsible_user_id = NULLIF($8, '')::uuid
		WHERE id = $1::uuid`, id, name, color, icon, sort, next.Group, next.User, next.Responsible)
	return id, err
}

var (
	errCategoryAssignDenied = errors.New("Diese Gruppe oder Person darfst du nicht zuweisen (Abteilung ohne „Tickets bearbeiten“ bzw. „Störungen bearbeiten“)")
	errCategoryNotFound     = errors.New("Kategorie nicht gefunden – bitte die Seite neu laden.")
	errCategoryNotSaved     = errors.New("Die Kategorie konnte nicht gespeichert werden – bitte erneut versuchen.")
)

// CategoryToggleWeb: POST /categories/{id}/toggle - aktiv/inaktiv (Zuordnungen bleiben erhalten)
func (h *Handler) CategoryToggleWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canManageCategories(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	_, _ = h.db.Exec(r.Context(), `UPDATE categories SET active = NOT active WHERE id = $1::uuid`, id)
	http.Redirect(w, r, "/categories?c="+url.QueryEscape(id), http.StatusSeeOther)
}

// ── Listenfilter ─────────────────────────────────────────────
//
// Jede Liste kann per ?tag=<Kategorie-ID> gefiltert werden. Die Chip-Leiste
// dazu laedt das Widget "category-filter-slot" von /categories/filter/{module}.

// categoryFilterIDs liefert die Datensatz-IDs des Moduls mit der Kategorie
// aus ?tag= - oder nil, wenn nicht gefiltert wird.
func (h *Handler) categoryFilterIDs(r *http.Request, module string) map[string]bool {
	tag := r.URL.Query().Get("tag")
	if tag == "" || h.db == nil {
		return nil
	}
	ids := map[string]bool{}
	rows, err := h.db.Query(r.Context(), `SELECT record_id::text FROM record_categories WHERE module = $1 AND category_id::text = $2`, module, tag)
	if err != nil {
		return ids
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids[id] = true
		}
	}
	return ids
}

type categoryFilterChip struct {
	Name, Color, Icon, URL string
	Count                  int
	Active                 bool
	id                     string // Kategorie-ID (für die Zähler nach Sichtrecht)
}

type categoryFilterData struct {
	Chips    []categoryFilterChip
	AllURL   string
	Filtered bool
}

// CategoryFilterWeb: GET /categories/filter/{module}?url=<aktuelle Liste>
func (h *Handler) CategoryFilterWeb(w http.ResponseWriter, r *http.Request) {
	module := chi.URLParam(r, "module")
	if _, ok := recordModules[module]; !ok {
		http.Error(w, "unbekanntes Modul", http.StatusNotFound)
		return
	}
	u, err := url.Parse(r.URL.Query().Get("url"))
	if err != nil || u.IsAbs() || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		u = &url.URL{Path: "/"}
	}
	current := u.Query().Get("tag")
	link := func(tag string) string {
		q := u.Query()
		if tag == "" {
			q.Del("tag")
		} else {
			q.Set("tag", tag)
		}
		out := url.URL{Path: u.Path, RawQuery: q.Encode()}
		return out.String()
	}
	d := categoryFilterData{AllURL: link(""), Filtered: current != ""}
	rows, err := h.db.Query(r.Context(), `
		SELECT c.id::text, c.name, c.color, c.icon, COUNT(rc.record_id)
		  FROM categories c
		  LEFT JOIN record_categories rc ON rc.category_id = c.id AND rc.module = $1
		 WHERE c.active OR c.id::text = $2
		 GROUP BY c.id ORDER BY c.sort_order, lower(c.name)`, module, current)
	if err == nil {
		for rows.Next() {
			var id string
			var c categoryFilterChip
			if rows.Scan(&id, &c.Name, &c.Color, &c.Icon, &c.Count) == nil {
				c.id = id
				c.Active = id == current
				if c.Active {
					c.URL = link("")
				} else {
					c.URL = link(id)
				}
				d.Chips = append(d.Chips, c)
			}
		}
		rows.Close()
	}
	hidden, ok := h.hiddenCategoryCounts(r, module)
	for i := range d.Chips {
		if !ok { // nie Rohzahlen zeigen
			d.Chips[i].Count = -1
			continue
		}
		d.Chips[i].Count -= hidden[d.Chips[i].id]
	}
	h.renderFragment(w, "category-filter", d)
}

func pruneInfraTree(nodes []InfraNodeView, ids map[string]bool) []InfraNodeView {
	var out []InfraNodeView
	for _, n := range nodes {
		n.Children = pruneInfraTree(n.Children, ids)
		if ids[n.ID] || len(n.Children) > 0 {
			out = append(out, n)
		}
	}
	return out
}

func pruneStorageTree(nodes []StorageNodeView, ids map[string]bool) []StorageNodeView {
	var out []StorageNodeView
	for _, n := range nodes {
		n.Children = pruneStorageTree(n.Children, ids)
		if ids[n.ID] || len(n.Children) > 0 {
			out = append(out, n)
		}
	}
	return out
}
