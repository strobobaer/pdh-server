package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Arten und Gründe (/werkzeuge/einstellungen). Beide gelten für alle Abteilungen und verlangen
// tooling.edit ohne Abteilungsgrenze (toolingKindEverywhere). Das „+“ neben den Auswahlfeldern schickt „value“ und
// bekommt JSON zurück (pdh-select-add.js).

type toolingKindRow struct {
	ID, Name, SizeLabel, Max, Min string
	Sharpenable, Active           bool
	Sort, Items                   int
	Units                         []toolingUnitRow // auswählbare Einheiten mit Intervall
	Days, Resp, Group             string
	Warn                          int
	Task                          bool
	Tracking                      string // Führung: single, quantity, both
	Build, Insert                 string // Vorgabe der Ausführung; bei Köpfen Art der passenden Messer
	Auto                          string // Schärfauftrag von selbst ab so vielen wartenden Werkzeugen
	ReadyWarn                     bool   // Kleinteile: Warnung „zu wenig einsatzbereit“
	ReadyMin                      string
}

type toolingReasonRow struct {
	ID, Use, Name string
	Active        bool
	Sort          int
}

// toolingRoleRow: ein Lagerort mit Aufgabe für Kleinteile.
type toolingRoleRow struct{ ID, Department, Role, Node, Path string }

func (x toolingRoleRow) Label() string { return toolingRoleLabels[x.Role] }

type toolingSettingsData struct {
	BaseData
	Kinds         []toolingKindRow
	Reasons       []toolingReasonRow
	Units         []toolingUnitRow
	Users         []UserOption
	Groups        []partnerOption
	Roles         []toolingRoleRow
	Builds        []partnerOption
	Depts         []partnerOption
	Storages      []partnerOption
	CanEdit       bool
	CanAddStorage bool
	Msg, Err      string
}

// ToolingSettingsPage: GET /werkzeuge/einstellungen.
func (h *Handler) ToolingSettingsPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.toolingMay(r, permToolingEdit) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := toolingSettingsData{BaseData: h.baseData(r, "tooling-settings", "Arten und Gründe", tr(lang, "Werkzeuge")), CanEdit: h.toolingKindEverywhere(r), Builds: toolingBuilds, Msg: q.Get("msg"), Err: q.Get("fehler")}
	if d.Err != "" && toolingFieldRe.MatchString(q.Get("feld")) {
		d.ErrField = q.Get("feld")
	}
	if err := h.toolingSettingsLoad(r, &d); err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("einstellungen laden")
		d.Err = tr(lang, "Die Einstellungen konnten gerade nicht geladen werden.")
	}
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplListe, areaStd{None: true}, band)
	h.toolingRenderStatus(w, http.StatusOK, "tooling_settings", d)
}

func (h *Handler) toolingSettingsLoad(r *http.Request, d *toolingSettingsData) error {
	ctx := r.Context()
	sight, err := h.toolingSight(r)
	if err != nil {
		return err
	}
	rows, err := h.db.Query(ctx, `SELECT k.id::text, k.name, k.sharpenable, k.max_sharpenings, k.min_size::float8, k.min_size_label, k.active, k.sort,
			k.tracking, k.every_days, k.warn_percent, k.make_task, k.auto_order_from, k.ready_warn, k.ready_min::float8, COALESCE(k.responsible_to::text, ''), COALESCE(k.responsible_group_id::text, ''), k.build, COALESCE(k.insert_kind_id::text, ''),
			(SELECT COUNT(*) FROM tooling_items i WHERE i.kind_id = k.id AND `+toolingVisibleSQL("i", 1)+`) FROM tooling_kinds k ORDER BY k.active DESC, k.sort, lower(k.name)`, sight.Arg())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k toolingKindRow
		var most, days, auto *int
		var least, ready *float64
		if err := rows.Scan(&k.ID, &k.Name, &k.Sharpenable, &most, &least, &k.SizeLabel, &k.Active, &k.Sort,
			&k.Tracking, &days, &k.Warn, &k.Task, &auto, &k.ReadyWarn, &ready, &k.Resp, &k.Group, &k.Build, &k.Insert, &k.Items); err != nil {
			return err
		}
		if k.Min = toolingNum(least); most != nil {
			k.Max = strconv.Itoa(*most)
		}
		k.Days, k.Auto, k.ReadyMin = toolingInt(days), toolingInt(auto), toolingNum(ready)
		d.Kinds = append(d.Kinds, k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if d.Units, err = h.toolingUnits(ctx); err != nil {
		return err
	}
	if err := h.toolingKindUnits(ctx, d.Units, d.Kinds); err != nil {
		return err
	}
	d.Users, d.Groups = h.userOptions(ctx), h.plannerGroupOptions(ctx)
	rs, err := h.db.Query(ctx, `SELECT id::text, use, name, active, sort FROM tooling_reasons ORDER BY use, active DESC, sort, lower(name)`)
	if err != nil {
		return err
	}
	if d.Reasons, err = pgx.CollectRows(rs, pgx.RowToStructByPos[toolingReasonRow]); err != nil {
		return err
	}
	return h.toolingRoles(r, sight, d)
}

// toolingRoles: Lagerorte für Kleinteile, „für alle“ zuerst.
func (h *Handler) toolingRoles(r *http.Request, sight stockScope, d *toolingSettingsData) error {
	ctx := r.Context()
	var paths map[string]string
	var hidden map[string]bool
	d.Storages, paths, hidden = h.stockVisiblePaths(ctx, sight)
	d.CanAddStorage = h.stockPermAll(r, "inventory.create")
	d.Depts = h.simpleOptions(ctx, `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`)
	rows, err := h.db.Query(ctx, `SELECT s.id::text, COALESCE(d.name, ''), s.role, s.storage_node_id::text, '' FROM tooling_stock_roles s LEFT JOIN departments d ON d.id = s.department_id
		ORDER BY s.department_id IS NOT NULL, lower(d.name), array_position(ARRAY['in_use', 'blunt', 'away'], s.role::text)`)
	if err != nil {
		return err
	}
	d.Roles, err = pgx.CollectRows(rows, pgx.RowToStructByPos[toolingRoleRow])
	for i := range d.Roles {
		x := &d.Roles[i]
		if x.Path = stockNodePath(d.Lang, x.Node, paths, hidden); x.Path == "" {
			x.Path = tr(d.Lang, "Lagerort nicht mehr vorhanden")
		}
	}
	return err
}

// ToolingRoleWeb: POST /werkzeuge/lagerorte und /werkzeuge/lagerorte/{id} – Lagerort für „im Einsatz“, „stumpf“ oder „außer Haus“.
func (h *Handler) ToolingRoleWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.toolingListGate(w, r)
	if !ok {
		return
	}
	get := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	in := tooling.RoleInput{ID: id, DepartmentID: get("department_id"), Role: get("role"), NodeID: get("storage_node_id"), By: getUser(r).ID}
	var err error
	for _, v := range []string{in.DepartmentID, in.NodeID} {
		if v != "" && !bareUUIDRe.MatchString(v) {
			err = errors.New("Ungültige Auswahl.")
		}
	}
	if err == nil {
		err = h.toolingTx(r.Context(), nil, func(tx pgx.Tx) error { return tooling.SetRole(r.Context(), tx, in) })
	}
	h.toolingListDone(w, r, id, "", "", err)
}

// ToolingRoleDropWeb: POST /werkzeuge/lagerorte/{id}/delete.
func (h *Handler) ToolingRoleDropWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.toolingListGate(w, r)
	if !ok {
		return
	}
	h.toolingListDone(w, r, id, "", "", h.toolingTx(r.Context(), nil, func(tx pgx.Tx) error { return tooling.DropRole(r.Context(), tx, id) }))
}

// toolingListName prüft den Namen einer Art oder eines Grundes.
func toolingListName(v string) (string, error) {
	v = strings.Join(strings.Fields(v), " ")
	switch {
	case v == "":
		return "", inField("name", errors.New("Bitte einen Namen eingeben"))
	case len([]rune(v)) > 80:
		return "", inField("name", errors.New("Der Name ist zu lang (höchstens 80 Zeichen)"))
	}
	return v, nil
}

func toolingListErr(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return inField("name", errors.New("Diesen Eintrag gibt es schon"))
	}
	return err
}

// toolingListDone: Antwort auf Arten und Gründe – JSON für das „+“, sonst zurück auf die Seite. Kein Sprungziel in der Adresse:
// Nach dem Speichern bleibt die Seite an derselben Stelle (pdh-stay.js), die Meldung steht auch in der Statusleiste.
func (h *Handler) toolingListDone(w http.ResponseWriter, r *http.Request, id, name, anchor string, err error) {
	lang := h.requestLang(r)
	if r.PostForm.Has("value") { // „+“ neben einem Auswahlfeld
		if err != nil {
			http.Error(w, toolingErr(lang, err), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"key": id, "value": name})
		return
	}
	q := url.Values{"msg": {tr(lang, "Gespeichert.")}}
	if err != nil {
		q = toolingFail(lang, err, "")
	}
	http.Redirect(w, r, toolingSettingsURL+"?"+q.Encode(), http.StatusSeeOther)
}

func (h *Handler) toolingListGate(w http.ResponseWriter, r *http.Request) (id string, ok bool) {
	lang := h.requestLang(r)
	if !h.toolingKindEverywhere(r) {
		http.Error(w, tr(lang, "Arten und Gründe gelten für alle Abteilungen. Dafür brauchst du das Recht „Werkzeuge bearbeiten“ ohne Abteilungsgrenze."), http.StatusForbidden)
		return "", false
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return "", false
	}
	id = chi.URLParam(r, "id")
	if id != "" && !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return "", false
	}
	return id, true
}

func toolingSort(v string) (int, error) {
	if strings.TrimSpace(v) == "" {
		return 100, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > 100000 {
		return 0, inField("sort", errors.New("Die Reihenfolge ist keine gültige Zahl."))
	}
	return n, nil
}

// ToolingKindWeb: POST /werkzeuge/arten und /werkzeuge/arten/{id}.
func (h *Handler) ToolingKindWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.toolingListGate(w, r)
	if !ok {
		return
	}
	f, ctx := r.PostForm, r.Context()
	if f.Has("value") {
		name, err := toolingListName(f.Get("value"))
		if err == nil {
			err = h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
				if err := tx.QueryRow(ctx, `INSERT INTO tooling_kinds (name) VALUES ($1) RETURNING id::text`, name).Scan(&id); err != nil {
					return toolingListErr(err)
				}
				_, err := tx.Exec(ctx, toolingFirstUnit, id)
				return err
			})
		}
		h.toolingListDone(w, r, id, name, "arten", err)
		return
	}
	name, err := toolingListName(f.Get("name"))
	var most *int
	var least *float64
	var order int
	if err == nil {
		most, err = toolingCount(f.Get("max_sharpenings"), "Höchstzahl der Schärfungen")
		err = inField("max_sharpenings", err)
	}
	if err == nil {
		least, err = toolingPosNum(f.Get("min_size"), "Kleinstes Maß")
		err = inField("min_size", err)
	}
	if err == nil {
		order, err = toolingSort(f.Get("sort"))
	}
	label := strings.TrimSpace(f.Get("min_size_label"))
	if err == nil && len([]rune(label)) > 80 {
		err = inField("min_size_label", errors.New("Ein Text ist zu lang."))
	}
	if most != nil && *most == 0 {
		most = nil
	}
	if least != nil && *least == 0 {
		least = nil
	}
	sharp := f.Get("sharpenable") == "1"
	var due toolingKindDue
	if err == nil {
		due, err = toolingKindDueForm(f)
	}
	track := f.Get("tracking")                                                  // leer = unverändert
	build, insert := f.Get("build"), strings.TrimSpace(f.Get("insert_kind_id")) // ebenso
	if err == nil && ((build != "" && toolingBuildLabel(build) == "") || (insert != "" && !bareUUIDRe.MatchString(insert))) {
		err = errors.New("Ungültige Auswahl.")
	}
	units := f.Has("einheiten") // ohne diesen Teil des Formulars bleiben Einheiten und Intervalle, wie sie sind
	if err == nil {
		err = h.toolingTx(ctx, nil, func(tx pgx.Tx) error {
			if id == "" {
				if err := tx.QueryRow(ctx, `INSERT INTO tooling_kinds (name, sharpenable, max_sharpenings, min_size, min_size_label, sort)
					VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`, name, sharp, most, least, label, order).Scan(&id); err != nil {
					return toolingListErr(err)
				}
				if track != "" {
					if err := tooling.SetTracking(ctx, tx, id, track); err != nil {
						return err
					}
				}
				if err := toolingKindBuild(ctx, tx, id, build, insert); err != nil {
					return err
				}
				if units {
					return due.save(ctx, tx, id)
				}
				_, err := tx.Exec(ctx, toolingFirstUnit, id)
				return err
			}
			if !sharp { // sonst hingen Werkzeuge in einem Zustand fest, den es bei der Art nicht mehr gibt
				var waiting bool
				if _, err := tx.Exec(ctx, `SELECT 1 FROM tooling_kinds WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
					return err
				}
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tooling_items WHERE kind_id = $1::uuid AND (status IN ('sharpening_int', 'sharpening_ext') OR (status = 'waiting' AND parent_id IS NULL)))`, id).Scan(&waiting); err != nil {
					return err
				}
				if waiting {
					return errors.New("Von dieser Art warten noch Werkzeuge auf Schärfen. Bitte erst diese abschließen.")
				}
				if blunt, err := tooling.BluntParts(ctx, tx, id); err != nil {
					return err
				} else if blunt {
					return errors.New("Von dieser Art sind noch Kleinteile stumpf oder außer Haus. Bitte erst diese abschließen.")
				}
			}
			tag, err := tx.Exec(ctx, `UPDATE tooling_kinds SET name = $2, sharpenable = $3, max_sharpenings = $4, min_size = $5, min_size_label = $6, sort = $7,
				active = $8, updated_at = NOW() WHERE id = $1::uuid`, id, name, sharp, most, least, label, order, f.Get("active") == "1")
			if err == nil && tag.RowsAffected() == 0 {
				return errors.New("Diese Art gibt es nicht mehr.")
			}
			if err == nil && track != "" {
				if err := tooling.SetTracking(ctx, tx, id, track); err != nil {
					return err
				}
			}
			if err == nil {
				err = toolingKindBuild(ctx, tx, id, build, insert)
			}
			if err == nil && units {
				return due.save(ctx, tx, id)
			}
			return toolingListErr(err)
		})
	}
	h.toolingListDone(w, r, id, name, "arten", err)
}

// toolingKindBuild: Vorgabe der Ausführung; nur Köpfe nennen die Art ihrer Messer.
func toolingKindBuild(ctx context.Context, tx pgx.Tx, id, build, insert string) error {
	switch {
	case build == "":
		return nil
	case build != tooling.BuildHead:
		insert = ""
	case insert == id:
		return errors.New("Die Messer brauchen eine eigene Art.")
	}
	_, err := tx.Exec(ctx, `UPDATE tooling_kinds SET build = $2, insert_kind_id = NULLIF($3, '')::uuid WHERE id = $1::uuid`, id, build, insert)
	return err
}

// ToolingReasonWeb: POST /werkzeuge/gruende und /werkzeuge/gruende/{id}; use=change|retire beim Anlegen (auch in der Adresse).
func (h *Handler) ToolingReasonWeb(w http.ResponseWriter, r *http.Request) {
	id, ok := h.toolingListGate(w, r)
	if !ok {
		return
	}
	f, ctx := r.PostForm, r.Context()
	raw := f.Get("name")
	if f.Has("value") {
		raw = f.Get("value")
	}
	name, err := toolingListName(raw)
	var order int
	if err == nil {
		order, err = toolingSort(f.Get("sort"))
	}
	use := r.FormValue("use")
	switch {
	case err != nil:
	case id == "" && use != "change" && use != "retire":
		err = errors.New("Ungültige Auswahl.")
	case id == "":
		err = toolingListErr(h.db.QueryRow(ctx, `INSERT INTO tooling_reasons (use, name, sort) VALUES ($1, $2, $3) RETURNING id::text`, use, name, order).Scan(&id))
	default:
		var tag pgconn.CommandTag
		tag, err = h.db.Exec(ctx, `UPDATE tooling_reasons SET name = $2, sort = $3, active = $4 WHERE id = $1::uuid`, id, name, order, f.Get("active") == "1")
		if err = toolingListErr(err); err == nil && tag.RowsAffected() == 0 {
			err = errors.New("Diesen Grund gibt es nicht mehr.")
		}
	}
	h.toolingListDone(w, r, id, name, "gruende", err)
}
