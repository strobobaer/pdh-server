package web

// Schlauchliste an der Maschine (Betriebsmittel Teil 2, Entwurf 2026-12-08, Abschnitt 9):
// Schläuche sind Anlagen vom Typ „hose“ unter der Maschine (oder liegen woanders und
// „gehören“ zu ihr). Die Liste steht im Reiter „Verknüpfungen“; „Schläuche erfassen“ legt
// mehrere samt Angaben, Lagerartikel und Fristen in einer Transaktion an; nach einem Wechsel
// entsteht der Nachfolger aus den Daten des alten Schlauchs.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/modules/maintenance"
)

const (
	hoseMaxRows        = 100
	hoseInspMonths     = 12 // Vorlage Sichtprüfung
	hoseReplaceMonths  = 72 // Vorlage Wechsel
	hoseRemindDays     = 30
	hoseFieldMade      = "Herstelldatum"
	hoseFieldInstalled = "Einbaudatum"
	hoseFieldCharge    = "Hersteller-/Chargennummer"
)

// hoseRow: eine Zeile der Schlauchliste.
type hoseRow struct {
	ID, Name, Position, Article, Installed string
	Inspection, Replacement                string // TT.MM.JJJJ
	StateLabel, StateClass                 string
}

// hoseView: Schlauchliste und Erfassen an der Anlage (nil = nicht zeigen).
type hoseView struct {
	Rows          []hoseRow
	Hidden        int // Schläuche, die die Person nicht sehen darf
	CanAdd        bool
	Successor     bool // die Seite ist ein Schlauch: Nachfolger anlegen anbieten
	Open          bool // „?nachfolger=1“: Nachfolger-Formular gleich offen
	Forms         []string
	Users         []UserOption
	Token         string
	Name          string // Kennung des Schlauchs (Vorbelegung beim Nachfolger)
	LabelsURL     string // Etiketten der eben angelegten Schläuche
	InspMonths    int
	ReplaceMonths int
	Today         string
}

// loadHoses: Liste und Formulare für die Seite der Anlage nodeType.
func (h *Handler) loadHoses(r *http.Request, nodeID, nodeType, parentID string) (*hoseView, error) {
	ctx := r.Context()
	view := &hoseView{InspMonths: hoseInspMonths, ReplaceMonths: hoseReplaceMonths, Today: time.Now().Format("2006-01-02")}
	canEdit := !h.Mirror().On && h.hasPermRec(r, "infrastructure.edit", "infrastructure", nodeID)
	if nodeType == "hose" {
		view.Successor = canEdit && parentID != "" && h.hasPermRec(r, "infrastructure.edit", "infrastructure", parentID)
		view.Open = view.Successor && r.URL.Query().Get("nachfolger") != ""
		view.Token = uuid.NewString()
		if !view.Successor {
			return nil, nil
		}
		return view, nil
	}
	rows, err := h.db.Query(ctx, `SELECT i.id::text, i.name,
			COALESCE(NULLIF(l.position, ''), i.location, ''),
			COALESCE((SELECT v.value FROM record_field_values v JOIN field_defs d ON d.id = v.field_id
				WHERE v.module = 'infrastructure' AND v.record_id = i.id AND d.name = $2 LIMIT 1), ''),
			(SELECT min(o.next_due) FROM infra_obligations o WHERE o.infrastructure_id = i.id AND o.kind = 'inspection' AND o.status <> 'superseded'),
			(SELECT min(o.next_due) FROM infra_obligations o WHERE o.infrastructure_id = i.id AND o.kind = 'replacement' AND o.status <> 'superseded')
		FROM infrastructure i
		LEFT JOIN asset_links l ON l.from_kind = 'infrastructure' AND l.from_id = i.id AND l.role = 'part_of'
			AND l.to_kind = 'infrastructure' AND l.to_id = $1::uuid
		WHERE i.type::text = 'hose' AND i.active AND i.hidden_at IS NULL AND (i.parent_id = $1::uuid OR l.id IS NOT NULL)`,
		nodeID, hoseFieldInstalled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	today := time.Now()
	var all []hoseRow
	for rows.Next() {
		var x hoseRow
		var insp, repl *time.Time
		if err := rows.Scan(&x.ID, &x.Name, &x.Position, &x.Installed, &insp, &repl); err != nil {
			return nil, err
		}
		if d, err := time.Parse("2006-01-02", x.Installed); err == nil {
			x.Installed = d.Format("02.01.2006")
		}
		next := insp
		if repl != nil && (next == nil || repl.Before(*next)) {
			next = repl
		}
		if insp != nil {
			x.Inspection = insp.Format("02.01.2006")
		}
		if repl != nil {
			x.Replacement = repl.Format("02.01.2006")
		}
		state, days := obligationState(next, hoseRemindDays, today)
		x.StateLabel, x.StateClass = obligationStateLabel(state, days)
		if state == "ok" {
			x.StateLabel = "in Ordnung"
		}
		all = append(all, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, x := range all {
		if !h.syncMayViewAsset(r, x.ID) {
			view.Hidden++
			continue
		}
		view.Rows = append(view.Rows, x)
	}
	sort.SliceStable(view.Rows, func(i, j int) bool {
		if view.Rows[i].Position != view.Rows[j].Position {
			return view.Rows[i].Position < view.Rows[j].Position
		}
		return view.Rows[i].Name < view.Rows[j].Name
	})
	h.fillHoseArticles(r, view.Rows)
	// Erfassen nur an Maschinen und Geräten, nicht an Ordnern und Gebäuden
	view.CanAdd = canEdit && infraTypeGroup(nodeType) != "building" && nodeType != "group"
	if len(view.Rows) == 0 && view.Hidden == 0 && !view.CanAdd {
		return nil, nil
	}
	if view.CanAdd {
		view.Forms = h.hoseConnectorForms(ctx)
		view.Token = uuid.NewString()
		if ids := hoseIDList(r.URL.Query().Get("neu")); len(ids) > 0 {
			view.LabelsURL = "/a/labels?" + url.Values{"infra": ids}.Encode()
		}
	}
	return view, nil
}

func hoseIDList(s string) []string {
	var out []string
	for _, id := range strings.Split(s, ",") {
		if isUUIDString(id) && len(out) < hoseMaxRows {
			out = append(out, id)
		}
	}
	return out
}

// fillHoseArticles trägt den verwendeten Lagerartikel ein, soweit die Person das Teil sehen darf.
func (h *Handler) fillHoseArticles(r *http.Request, rows []hoseRow) {
	if len(rows) == 0 {
		return
	}
	ids := make([]string, len(rows))
	at := map[string]int{}
	for i, x := range rows {
		ids[i], at[x.ID] = x.ID, i
	}
	res, err := h.db.Query(r.Context(), `SELECT l.from_id::text, sp.id::text, sp.part_number, sp.name FROM asset_links l
		JOIN spare_parts sp ON sp.id = l.to_id AND sp.hidden_at IS NULL
		WHERE l.from_kind = 'infrastructure' AND l.role = 'uses_part' AND l.from_id = ANY($1::uuid[]) ORDER BY sp.name`, ids)
	if err != nil {
		componentLog("infrastruktur").Warn().Err(err).Msg("schlauchliste: artikel")
		return
	}
	type art struct{ hose, part, text string }
	var list []art
	for res.Next() {
		var a art
		var num, name string
		if res.Scan(&a.hose, &a.part, &num, &name) == nil {
			a.text = strings.TrimSpace(num + " " + name)
			list = append(list, a)
		}
	}
	res.Close()
	seen := map[string]bool{}
	for _, a := range list {
		v, ok := seen[a.part]
		if !ok {
			v = h.canSeePart(r, a.part)
			seen[a.part] = v
		}
		if !v {
			continue
		}
		x := &rows[at[a.hose]]
		if x.Article != "" {
			x.Article += ", "
		}
		x.Article += a.text
	}
}

// hoseConnectorForms: Auswahlwerte der Anschluss-Bauform aus dem Feldsatz.
func (h *Handler) hoseConnectorForms(ctx context.Context) []string {
	rows, err := h.db.Query(ctx, `SELECT o.value FROM field_options o JOIN field_defs d ON d.id = o.field_id
		JOIN field_sets s ON s.id = d.field_set_id
		WHERE s.module = 'infrastructure' AND s.auto_match = 'hose' AND d.name = 'Anschluss A Bauform' ORDER BY o.sort_order, o.value`)
	if err != nil {
		return nil
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil
	}
	return out
}

// hoseInput: eine Zeile aus „Schläuche erfassen“ bzw. „Nachfolger anlegen“.
type hoseInput struct {
	Name, Position, PartID, Charge, AForm, ASize, BForm, BSize string
	Made, Installed                                            *time.Time
}

// parseHoseRows liest die Zeilen; ganz leere Zeilen zählen nicht.
func parseHoseRows(form url.Values) ([]hoseInput, error) {
	at := func(key string, i int) string {
		if v := form[key]; i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	n := len(form["name"])
	var out []hoseInput
	for i := 0; i < n; i++ {
		x := hoseInput{Name: at("name", i), Position: at("position", i), PartID: at("part_id", i), Charge: at("charge", i),
			AForm: at("a_form", i), ASize: at("a_size", i), BForm: at("b_form", i), BSize: at("b_size", i)}
		made, installed := at("made", i), at("installed", i)
		if x.Name+x.Position+x.PartID+x.Charge+x.ASize+x.BSize+x.AForm+x.BForm+made == "" {
			continue // nur vorbelegte Felder
		}
		row := "Zeile " + strconv.Itoa(i+1) + ": "
		if x.Name == "" {
			return nil, errors.New(row + "Bitte eine Kennung angeben")
		}
		for _, s := range []string{x.Name, x.Position, x.Charge, x.ASize, x.BSize, x.AForm, x.BForm} {
			if len([]rune(s)) > 200 {
				return nil, errors.New(row + "höchstens 200 Zeichen je Feld")
			}
		}
		var err error
		if x.Made, err = parseISODate(made); err != nil {
			return nil, errors.New(row + err.Error())
		}
		if x.Installed, err = parseISODate(installed); err != nil {
			return nil, errors.New(row + err.Error())
		}
		out = append(out, x)
	}
	if len(out) == 0 {
		return nil, errors.New("Bitte mindestens eine Zeile ausfüllen")
	}
	if len(out) > hoseMaxRows {
		return nil, errors.New("Höchstens 100 Schläuche auf einmal")
	}
	return out, nil
}

// base: ab wann die Fristen zählen (Einbau, sonst Herstellung, sonst heute).
func (x hoseInput) base() time.Time {
	switch {
	case x.Installed != nil:
		return *x.Installed
	case x.Made != nil:
		return *x.Made
	}
	return localDate(time.Now())
}

// saveHoseFields schreibt die Angaben in den Feldsatz „Schlauchleitung“.
func saveHoseFields(ctx context.Context, tx pgx.Tx, id, userID string, x hoseInput) error {
	day := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format("2006-01-02")
	}
	for name, v := range map[string]string{
		hoseFieldMade: day(x.Made), hoseFieldInstalled: day(x.Installed), hoseFieldCharge: x.Charge,
		"Anschluss A Bauform": x.AForm, "Anschluss A Größe/Gewinde": x.ASize,
		"Anschluss B Bauform": x.BForm, "Anschluss B Größe/Gewinde": x.BSize,
	} {
		if v == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO record_field_values (module, record_id, field_id, value, updated_by, updated_at)
			SELECT 'infrastructure', $1::uuid, d.id, $3, NULLIF($4, '')::uuid, NOW()
			FROM field_defs d JOIN field_sets s ON s.id = d.field_set_id
			WHERE s.module = 'infrastructure' AND s.auto_match = 'hose' AND s.active AND d.name = $2
			ON CONFLICT (module, record_id, field_id) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
			id, name, v, userID); err != nil {
			return err
		}
	}
	return nil
}

// hoseOptions: gemeinsame Fristen für alle Zeilen.
type hoseOptions struct {
	Insp, Replace int // Monate, 0 = keine Pflicht
	Responsible   string
	CreateTask    bool
}

var errHoseAlreadySaved = errors.New("Diese Eingabe ist schon gespeichert")

// createHoses legt alle Zeilen in einer Transaktion an; die Einmal-Kennung verhindert Doppeltes.
func (h *Handler) createHoses(r *http.Request, machineID, token string, rows []hoseInput, opt hoseOptions) ([]string, error) {
	ctx := r.Context()
	uid := getUser(r).ID
	for i := range rows { // Lagersicht vor der Sperre
		if p := rows[i].PartID; p != "" && (!isUUIDString(p) || !h.canSeePart(r, p)) {
			return nil, errors.New("Zeile " + strconv.Itoa(i+1) + ": Keine Berechtigung für das Ersatzteil")
		}
	}
	release, err := h.infraWriteLock(r, func() error {
		if err := h.infraParentAllowed(r, machineID); err != nil {
			return err
		}
		return h.assetLinkLockCheck(r)(machineID)
	})
	if err != nil {
		return nil, err
	}
	defer release()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3) ON CONFLICT (token) DO NOTHING`,
		token, uid, "/infrastructure/"+machineID+"/hoses")
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, errHoseAlreadySaved
	}
	var ids []string
	for _, x := range rows {
		node, err := h.infra.CreateTx(ctx, tx, &infrastructure.CreateInput{ParentID: &machineID, Name: x.Name,
			Type: infrastructure.InfraType("hose"), Location: x.Position})
		if err != nil {
			return nil, err
		}
		if err := historyTx(ctx, tx, "infrastructure", node.ID, "create", "", "", x.Name, "Schlauch erfasst", uid); err != nil {
			return nil, err
		}
		if err := saveHoseFields(ctx, tx, node.ID, uid, x); err != nil {
			return nil, err
		}
		if x.PartID != "" {
			tag, err := tx.Exec(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, position, created_by, updated_by)
				SELECT 'infrastructure', $1::uuid, 'spare_part', sp.id, 'uses_part', '', $3::uuid, $3::uuid
				FROM spare_parts sp WHERE sp.id = $2::uuid AND sp.active AND sp.hidden_at IS NULL`, node.ID, x.PartID, uid)
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() == 0 {
				return nil, errors.New("Ersatzteil nicht gefunden")
			}
		}
		for _, o := range []struct {
			kind, title string
			months      int
		}{{"inspection", "Sichtprüfung Schlauchleitung", opt.Insp}, {"replacement", "Wechsel Schlauchleitung", opt.Replace}} {
			if o.months <= 0 {
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO infra_obligations (infrastructure_id, kind, title, interval_months, next_due, remind_days,
					responsible_to, created_by, create_task)
				VALUES ($1::uuid, $2, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8::uuid, $9)`,
				node.ID, o.kind, o.title, o.months, maintenance.ObligationNextDue(x.base(), o.months, false), hoseRemindDays,
				opt.Responsible, uid, opt.CreateTask); err != nil {
				return nil, err
			}
		}
		ids = append(ids, node.ID)
	}
	return ids, tx.Commit(ctx)
}

func hoseBack(id string) string { return "/infrastructure/" + id + "?tab=links" }

// InfraHosesCreateWeb: POST /infrastructure/{id}/hoses – „Schläuche erfassen“.
func (h *Handler) InfraHosesCreateWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	back := hoseBack(id)
	if !isUUIDString(id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "keine berechtigung (Infrastruktur bearbeiten)", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		infraRedirect(w, r, back, "", errors.New("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen."))
		return
	}
	months := func(key string) (int, error) {
		n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue(key)))
		if err != nil || n < 0 || n > 240 {
			return 0, errors.New("Intervall: 0 bis 240 Monate (0 = einmalig)")
		}
		return n, nil
	}
	opt := hoseOptions{Responsible: strings.TrimSpace(r.PostFormValue("responsible_to")), CreateTask: r.PostFormValue("create_task") != ""}
	var err error
	if opt.Insp, err = months("insp_months"); err == nil {
		opt.Replace, err = months("replace_months")
	}
	var rows []hoseInput
	if err == nil {
		rows, err = parseHoseRows(r.PostForm)
	}
	token := r.PostFormValue("token")
	if err == nil && (!isUUIDString(token) || (opt.Responsible != "" && !isUUIDString(opt.Responsible))) {
		err = errors.New("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
	}
	var ids []string
	if err == nil {
		ids, err = h.createHoses(r, id, token, rows, opt)
	}
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	h.addHistory(r.Context(), "infrastructure", id, "update", "Schläuche", "", strconv.Itoa(len(ids)), "Schläuche erfasst", getUser(r).ID)
	infraRedirect(w, r, back+"&neu="+strings.Join(ids, ","), strconv.Itoa(len(ids))+" Schläuche angelegt", nil)
}

// InfraHoseSuccessorWeb: POST /infrastructure/{id}/hose-successor – neuer Schlauch anstelle
// des gewechselten: gleiche Stammdaten, Feldwerte, Verknüpfungen und Fristen; der alte wird
// inaktiv.
func (h *Handler) InfraHoseSuccessorWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	back := hoseBack(id)
	if !isUUIDString(id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		http.Error(w, "keine berechtigung (Infrastruktur bearbeiten)", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		infraRedirect(w, r, back, "", errors.New("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen."))
		return
	}
	form := url.Values{}
	for _, k := range []string{"name", "made", "installed", "charge"} {
		form.Set(k, r.PostFormValue(k))
	}
	rows, err := parseHoseRows(form)
	token := r.PostFormValue("token")
	if err == nil && !isUUIDString(token) {
		err = errors.New("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
	}
	var newID string
	if err == nil {
		newID, err = h.createHoseSuccessor(r, id, token, rows[0])
	}
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	infraRedirect(w, r, "/infrastructure/"+newID+"?tab=checks", "Nachfolger angelegt, der alte Schlauch ist inaktiv", nil)
}

func (h *Handler) createHoseSuccessor(r *http.Request, oldID, token string, x hoseInput) (string, error) {
	ctx := r.Context()
	uid := getUser(r).ID
	var parent string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(parent_id::text, '') FROM infrastructure WHERE id = $1::uuid AND type::text = 'hose'`, oldID).Scan(&parent); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", errors.New("Den Schlauch gibt es nicht (mehr)")
		}
		return "", err
	}
	release, err := h.infraWriteLock(r, func() error {
		if err := h.infraParentAllowed(r, parent); err != nil {
			return err
		}
		return h.assetLinkLockCheck(r)(oldID)
	})
	if err != nil {
		return "", err
	}
	defer release()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3) ON CONFLICT (token) DO NOTHING`,
		token, uid, "/infrastructure/"+oldID+"/hose-successor")
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", errHoseAlreadySaved
	}
	// Der Nachfolger übernimmt die Verknüpfung ins Rechtskataster: Pflichten vor der Anlage sperren (lockLegalDuty)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM legal_duties WHERE id IN (SELECT legal_duty_id FROM infra_obligations WHERE infrastructure_id = $1::uuid)
		ORDER BY id FOR KEY SHARE`, oldID); err != nil {
		return "", err
	}
	var active bool
	var oldName, location, description, parentNow string
	var manufacturer, costCenter *string
	if err := tx.QueryRow(ctx, `SELECT active, name, COALESCE(location, ''), COALESCE(description, ''), manufacturer_id::text, cost_center_id::text,
			COALESCE(parent_id::text, '')
		FROM infrastructure WHERE id = $1::uuid FOR UPDATE`, oldID).Scan(&active, &oldName, &location, &description, &manufacturer, &costCenter, &parentNow); err != nil {
		return "", err
	}
	// die Rechteprüfung galt der vorher gelesenen Maschine
	if parentNow != parent {
		return "", errors.New("Der Schlauch wurde inzwischen umgehängt – bitte die Seite neu laden")
	}
	if !active {
		return "", errors.New("Der Schlauch ist schon außer Betrieb")
	}
	var parentPtr *string
	if parent != "" {
		parentPtr = &parent
	}
	node, err := h.infra.CreateTx(ctx, tx, &infrastructure.CreateInput{ParentID: parentPtr, Name: x.Name, Type: infrastructure.InfraType("hose"),
		Location: location, Description: description, ManufacturerID: manufacturer, CostCenterID: costCenter})
	if err != nil {
		return "", err
	}
	// Feldwerte: alles außer den Angaben, die zum einzelnen Stück gehören
	if _, err := tx.Exec(ctx, `INSERT INTO record_field_values (module, record_id, field_id, value, updated_by, updated_at)
		SELECT v.module, $2::uuid, v.field_id, v.value, $3::uuid, NOW() FROM record_field_values v JOIN field_defs d ON d.id = v.field_id
		WHERE v.module = 'infrastructure' AND v.record_id = $1::uuid AND d.name <> ALL($4::text[])`,
		oldID, node.ID, uid, []string{hoseFieldMade, hoseFieldInstalled, hoseFieldCharge}); err != nil {
		return "", err
	}
	if err := saveHoseFields(ctx, tx, node.ID, uid, x); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, position, qty, created_by, updated_by)
		SELECT from_kind, $2::uuid, to_kind, to_id, role, position, qty, $3::uuid, $3::uuid FROM asset_links
		WHERE from_kind = 'infrastructure' AND from_id = $1::uuid`, oldID, node.ID, uid); err != nil {
		return "", err
	}
	// Fristen neu ab Einbau
	obs, err := tx.Query(ctx, `SELECT id::text, interval_months, month_end FROM infra_obligations
		WHERE infrastructure_id = $1::uuid AND kind IN ('inspection', 'replacement') AND status <> 'superseded'`, oldID)
	if err != nil {
		return "", err
	}
	type ob struct {
		ID       string
		Months   int
		MonthEnd bool
	}
	list, err := pgx.CollectRows(obs, pgx.RowToStructByPos[ob])
	if err != nil {
		return "", err
	}
	for _, o := range list {
		if _, err := tx.Exec(ctx, `INSERT INTO infra_obligations (infrastructure_id, kind, title, basis, inspector, notes, interval_months,
				next_due, remind_days, responsible_to, created_by, create_task, month_end, legal_duty_id)
			SELECT $2::uuid, kind, title, basis, inspector, notes, interval_months, $3, remind_days, responsible_to, $4::uuid, create_task, month_end, legal_duty_id
			FROM infra_obligations WHERE id = $1::uuid`,
			o.ID, node.ID, maintenance.ObligationNextDue(x.base(), o.Months, o.MonthEnd), uid); err != nil {
			return "", err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE infrastructure SET active = FALSE, updated_at = NOW() WHERE id = $1::uuid`, oldID); err != nil {
		return "", err
	}
	// offene Aufträge aus Pflichten des alten Schlauchs sind hinfällig (außer mit Material)
	if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks t SET status = 'skipped', updated_at = NOW()
		WHERE t.infrastructure_id = $1::uuid AND t.obligation_id IS NOT NULL AND t.status IN ('open', 'in_progress', 'pending')
		  AND NOT EXISTS (SELECT 1 FROM maintenance_task_pending_parts p WHERE p.task_id = t.id)`, oldID); err != nil {
		return "", err
	}
	// Lageplan: Flächen auf den alten Eintrag und sein eigener Plan gehen auf den Nachfolger
	if _, err := tx.Exec(ctx, `UPDATE infra_plan_areas SET target_id = $2::uuid WHERE target_id = $1::uuid`, oldID, node.ID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE infra_plans SET infrastructure_id = $2::uuid, rev = nextval('infra_plans_rev') WHERE infrastructure_id = $1::uuid`, oldID, node.ID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE infra_plans p SET rev = nextval('infra_plans_rev') WHERE EXISTS (SELECT 1 FROM infra_plan_areas a WHERE a.plan_id = p.id AND a.target_id = $1::uuid)`, node.ID); err != nil {
		return "", err
	}
	if err := historyTx(ctx, tx, "infrastructure", node.ID, "create", "", "", x.Name, "Schlauch als Nachfolger von „"+oldName+"“ angelegt", uid); err != nil {
		return "", err
	}
	if err := historyTx(ctx, tx, "infrastructure", oldID, "update", "Aktiv", "ja", "nein", "Schlauch gewechselt, Nachfolger „"+x.Name+"“", uid); err != nil {
		return "", err
	}
	return node.ID, tx.Commit(ctx)
}
