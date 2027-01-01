package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/pkg/database"
)

// Labor: Prüfpläne (Merkmale, Auswertung, Vier-Augen-Freigabe, Ablage der Protokolle).

// labPlanRec: ein Prüfplan für Liste und Formular.
type labPlanRec struct {
	ID, Name, Description         string
	InfraID, InfraPath, DeptID    string
	DriveID, DriveName, Subfolder string
	EvalMode                      string
	FourEyes, Active              bool
	MinCpk                        float64
	Features, Orders              int
	ModeLabel                     string
	Frame                         bool // Zeile im neuen Rahmen
	NoManual                      bool // nicht für das Anlegen von Hand freigegeben (Auslöser)
}

// labFeatureForm: eine Zeile des Merkmal-Formulars (Texte, wie sie im Feld stehen).
type labFeatureForm struct {
	Name, Key, Kind, Unit, Nominal, Lower, Upper, Decimals, Formula, Mode string
	Gauge                                                                 bool
	KindLabel                                                             string
	Source                                                                string // Zuordnung einer Verbindung (lab_conn.go)
}

// LabPlanData: Seite „Prüfpläne“ (Liste) und Formular eines Plans.
type LabPlanData struct {
	// Editing: neuer Rahmen, der Stift (?edit=1) hat das Formular geöffnet (lab_plan.gohtml).
	Editing bool
	BaseData
	Plans              []labPlanRec
	P                  labPlanRec
	New                bool
	CanEdit, CanDelete bool
	Rows               []labFeatureForm
	Drives, Depts      []partnerOption
	Msg, Err           string
	Search             string
	MinCpkText         string
	CanCreateOrder     bool

	Groups                    []listGroup[labPlanRec]
	Grouped                   bool
	Node, NodeLabel, ResetURL string // neuer Rahmen: gewählter Knoten des Baums (?ort=)

	Flow       labPlanFlow // Auslöser, Probe und Folgen (lab_trigger.go, nur neuer Rahmen)
	Targets    []partnerOption
	LabGroups  []partnerOption
	Sources    []partnerOption // Verbindungswerte der Anlage
	SampleName string
	GroupName  string
}

// labPlanSelect: Auswahl eines Plans; die Zahl der Aufträge zählt nur die für die Person sichtbaren
// (sightPH = Nummer des Platzhalters mit Sight.Arg()).
func labPlanSelect(sightPH int, lockCond string) string {
	return `SELECT p.id::text, p.name, p.description, COALESCE(p.infrastructure_id::text, ''), COALESCE(p.department_id::text, ''),
		COALESCE(p.drive_id::text, ''), COALESCE(d.name, ''), p.drive_subfolder, p.eval_mode, p.four_eyes, p.active, p.min_cpk, NOT p.trig_manual,
		(SELECT COUNT(*) FROM lab_plan_features f WHERE f.plan_id = p.id),
		(SELECT COUNT(*) FROM lab_orders o WHERE o.plan_id = p.id AND ` + labOrderVisibleSQL("o", sightPH) + lockCond + `)
	FROM lab_plans p LEFT JOIN network_drives d ON d.id = p.drive_id`
}

func scanLabPlan(row pgxRowScanner) (labPlanRec, error) {
	var p labPlanRec
	err := row.Scan(&p.ID, &p.Name, &p.Description, &p.InfraID, &p.DeptID, &p.DriveID, &p.DriveName, &p.Subfolder, &p.EvalMode,
		&p.FourEyes, &p.Active, &p.MinCpk, &p.NoManual, &p.Features, &p.Orders)
	p.ModeLabel = labModeLabels[p.EvalMode]
	return p, err
}

// labPlanCan: Recht für genau diesen Plan (Abteilung beachtet).
func (h *Handler) labPlanCan(r *http.Request, perm, id string) bool {
	return h.hasPermRec(r, perm, labPlanRef, id)
}

// LabPlansPage: GET /lab/plans – Liste der Prüfpläne.
func (h *Handler) LabPlansPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permLabView) || h.db == nil {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	sight, err := h.labSight(r)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("abteilungen für prüfpläne")
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if rs := []rune(q); len(rs) > 100 {
		q = string(rs[:100])
	}
	d := LabPlanData{BaseData: h.baseData(r, "lab-plans", "Prüfpläne", "Labor"), Search: q, CanEdit: h.hasPerm(r, permLabEdit),
		CanCreateOrder: h.hasPerm(r, permLabTest), Msg: r.URL.Query().Get("msg"), Err: r.URL.Query().Get("fehler")}
	plans, err := h.labPlanRows(r, sight, q)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("prüfpläne laden")
		d.Err = "Die Prüfpläne konnten nicht geladen werden."
	}
	nodes := h.infraTreeFor(r)
	if !d.NewFrame {
		paths := infraPathByID(nodes)
		for i := range plans {
			plans[i].InfraPath = paths[plans[i].InfraID]
		}
		d.Plans = plans
		h.render(w, "lab_plans", d)
		return
	}
	h.labPlanList(r, &d, plans, nodes, sight, err != nil)
	h.render(w, "lab_plans", d)
}

// labPlanList (neuer Rahmen): Liste, Gruppen, Baum und Menüband der Prüfpläne.
func (h *Handler) labPlanList(r *http.Request, d *LabPlanData, plans []labPlanRec, nodes []InfraNodeView, sight stockScope, failed bool) {
	ctx, query := r.Context(), r.URL.Query()
	places := h.labPlacesFor(ctx, sight, nodes)
	places.Depts = h.labPlanDeptNames(ctx, plans)
	paths := places.shownPaths(d.Lang)
	d.Grouped, d.ResetURL = query.Get("gruppe") != "keine", "/lab/plans"
	d.Node = labNodeParam(query.Get("ort"))
	var in map[string]bool
	if d.Node != "" {
		in = places.under(d.Node, d.Lang)
		for _, n := range places.flatNodes(d.Lang) {
			if n.ID == d.Node {
				d.NodeLabel = n.Path
			}
		}
		if d.Node == labNodeNone {
			d.NodeLabel = tr(d.Lang, "Ohne Anlage")
		}
	}
	open := ""
	for i := range plans {
		plans[i].InfraPath, plans[i].Frame = paths[plans[i].InfraID], true
		if in != nil && !in[places.planNode(plans[i].InfraID, plans[i].DeptID)] {
			continue
		}
		d.Plans = append(d.Plans, plans[i])
		if plans[i].ID == query.Get("open") && query.Get("embed") != "1" {
			open = plans[i].ID
		}
	}
	if d.Grouped {
		d.Groups = labGroups(places, d.Plans, func(p labPlanRec) string { return places.planNode(p.InfraID, p.DeptID) }, d.Lang)
		for i := range d.Groups {
			if k := d.Groups[i].Key; k != "" {
				d.Groups[i].URL = listURL("/lab/plans", query, map[string]string{"ort": k, "open": ""})
			}
		}
	}
	fr := h.labPlanFrame(r, d.Lang, "list", nil) // Band ohne Auswahl, siehe LabPage
	if query.Get("embed") != "1" {
		tq := url.Values{}
		for k, v := range query {
			tq[k] = v
		}
		tq.Set("q", d.Search)
		v := buildLabPlanTree(labTreeInput{Places: places, Plans: plans, Node: d.Node, SelID: open, Query: tq, Lang: d.Lang})
		v.View = "tree"
		for _, k := range []string{"ort", "open", "q"} {
			if query.Get(k) != "" {
				v.View = "list"
			}
		}
		if failed {
			labTreeFailed(&v, d.Lang)
		}
		fr.Tree = &v
	}
	attachLabFrame(&d.BaseData, fr)
}

// labDriveAllowed: Netzlaufwerke legt wie überall im PDH nur fest, wer sie verwalten darf; alle anderen
// behalten ein schon eingetragenes Laufwerk unverändert (current).
func (h *Handler) labDriveAllowed(r *http.Request, id, current string) bool {
	return id == "" || id == current || h.canManageRoles(r)
}

func (h *Handler) labPlanOptions2(r *http.Request, current string) (drives, depts []partnerOption) {
	ctx := r.Context()
	for _, dr := range h.loadDrives(ctx) {
		if !dr.ReadOnly && h.labDriveAllowed(r, dr.ID, current) {
			drives = append(drives, partnerOption{dr.ID, dr.Name})
		}
	}
	depts = h.simpleOptions(ctx, `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`)
	return
}

func labFormNum(p *float64) string {
	if p == nil {
		return ""
	}
	return labFmtNum(*p, 0, false)
}

// LabPlanPage: GET /lab/plans/new und GET /lab/plans/{id} – Formular (ohne Recht zum Bearbeiten nur Ansicht).
func (h *Handler) LabPlanPage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	creating := id == ""
	if h.db == nil {
		http.Error(w, "Keine Datenbank", http.StatusServiceUnavailable)
		return
	}
	if creating && !h.hasPerm(r, permLabEdit) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if !creating && (!bareUUIDRe.MatchString(id) || !h.labPlanCan(r, permLabView, id)) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	d := LabPlanData{New: creating, Msg: q.Get("msg"), Err: q.Get("fehler"), Editing: q.Get("edit") == "1"}
	d.P = labPlanRec{EvalMode: lab.ModeEach, MinCpk: lab.DefaultMinCpk, Active: true}
	var feats []lab.Feature
	if !creating {
		sight, err := h.labSight(r)
		if err != nil {
			componentLog("labor").Error().Err(err).Msg("abteilungen für prüfplan")
			http.Error(w, "Der Prüfplan konnte nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		lockSQL, lockArgs := sightLockCond(h.labLockScope(r), "o", 2)
		if lockSQL != "" {
			lockSQL = " AND " + lockSQL
		}
		p, err := scanLabPlan(h.db.QueryRow(ctx, labPlanSelect(2, lockSQL)+` WHERE p.id = $1::uuid`, append([]any{id, sight.Arg()}, lockArgs...)...))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			componentLog("labor").Error().Err(err).Msg("prüfplan laden")
			http.Error(w, "Der Prüfplan konnte nicht geladen werden.", http.StatusInternalServerError)
			return
		}
		d.P = p
		d.P.InfraPath = h.labShownPath(r, h.newFrameFor(r), h.infraTreeFor(r), p.InfraID, h.requestLang(r))
		if feats, err = loadLabFeatures(ctx, h.db, "lab_plan_features", "plan_id", id); err != nil {
			componentLog("labor").Error().Err(err).Msg("merkmale laden")
		}
		d.CanEdit = h.labPlanCan(r, permLabEdit, id)
		d.CanDelete = h.labPlanCan(r, permLabAdmin, id)
		d.CanCreateOrder = h.hasPerm(r, permLabTest)
	} else {
		d.CanEdit = true
	}
	title := "Prüfplan"
	if creating {
		title = "Neuer Prüfplan"
	} else {
		title = d.P.Name
	}
	d.BaseData = h.baseData(r, "lab-plans", title, "Labor")
	d.MinCpkText = labFmtNum(d.P.MinCpk, 0, false)
	for _, f := range feats {
		d.Rows = append(d.Rows, labFeatureForm{Name: f.Name, Key: f.Key, Kind: f.Kind, Unit: f.Unit, Nominal: labFormNum(f.Nominal),
			Lower: labFormNum(f.Lower), Upper: labFormNum(f.Upper), Decimals: strconv.Itoa(f.Decimals), Formula: f.Formula, Mode: f.Mode, Gauge: f.GaugeRequired, KindLabel: labKindLabels[f.Kind], Source: f.Source})
	}
	if d.CanEdit {
		for i := 0; i < 3 && len(d.Rows) < lab.MaxFeatures; i++ { // leere Zeilen zum Ergänzen
			d.Rows = append(d.Rows, labFeatureForm{Kind: lab.KindMeasure, Decimals: "2"})
		}
		d.Drives, d.Depts = h.labPlanOptions2(r, d.P.DriveID)
	}
	if d.NewFrame {
		h.labPlanFlowView(r, &d)
		if creating {
			h.attachLabPlanDetail(r, &d.BaseData, "new", nil)
		} else {
			h.attachLabPlanDetail(r, &d.BaseData, "detail", &d.P)
		}
	}
	h.render(w, "lab_plan", d)
}

// labKeyFrom: Kürzel aus dem Namen (klein, ohne Umlaute und Sonderzeichen, höchstens 20 Zeichen).
func labKeyFrom(name string) string {
	r := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "ae", "Ö", "oe", "Ü", "ue")
	var sb strings.Builder
	for _, c := range strings.ToLower(r.Replace(name)) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			sb.WriteRune(c)
		default:
			if s := sb.String(); s != "" && !strings.HasSuffix(s, "_") {
				sb.WriteByte('_')
			}
		}
	}
	k := strings.Trim(sb.String(), "_")
	if k == "" || (k[0] >= '0' && k[0] <= '9') {
		k = "m_" + k
	}
	k = strings.TrimRight(k, "_")
	if len(k) > 20 {
		k = strings.TrimRight(k[:20], "_")
	}
	return k
}

// labPlanForm: die gelesenen Felder des Formulars.
type labPlanFormValues struct {
	name, desc, infra, dept, drive, sub, mode string
	fourEyes                                  bool
	minCpk                                    float64
	feats                                     []lab.Feature
	flow                                      *labPlanFlow // nil = nicht im Formular (klassischer Rahmen): Gespeichertes bleibt
}

func labParseOptNum(s string) (*float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	v, err := lab.ParseNumber(s)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func labPlanFormFrom(r *http.Request) (labPlanFormValues, string) {
	f := labPlanFormValues{name: strings.TrimSpace(r.FormValue("name")), desc: strings.TrimSpace(r.FormValue("description")),
		infra: strings.TrimSpace(r.FormValue("infrastructure_id")), dept: strings.TrimSpace(r.FormValue("department_id")),
		drive: strings.TrimSpace(r.FormValue("drive_id")), mode: strings.TrimSpace(r.FormValue("eval_mode")),
		fourEyes: r.FormValue("four_eyes") != "", minCpk: lab.DefaultMinCpk}
	if f.name == "" {
		return f, "Bitte einen Namen angeben"
	}
	if len([]rune(f.name)) > 200 || len([]rune(f.desc)) > 4000 {
		return f, "Ein Text ist zu lang"
	}
	for _, id := range []*string{&f.infra, &f.dept, &f.drive} {
		if *id != "" && !isUUIDString(*id) {
			return f, "Ungültige Auswahl"
		}
	}
	switch f.mode {
	case "":
		f.mode = lab.ModeEach
	case lab.ModeEach, lab.ModeMean, lab.ModeStats:
	default:
		return f, "Unbekannte Auswertungsart"
	}
	if s := strings.TrimSpace(r.FormValue("min_cpk")); s != "" {
		v, err := lab.ParseNumber(s)
		if err != nil || v <= 0 || v > 100 {
			return f, "Der Mindest-Cpk muss eine Zahl über 0 (höchstens 100) sein"
		}
		f.minCpk = v
	}
	sub, err := labCleanSubfolder(r.FormValue("drive_subfolder"))
	if err != nil {
		return f, err.Error()
	}
	f.sub = sub
	names, keys, kinds := r.Form["f_name"], r.Form["f_key"], r.Form["f_kind"]
	get := func(field string, i int) string {
		v := r.Form[field]
		if i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	used := map[string]bool{}
	for i := range names {
		name := strings.TrimSpace(names[i])
		key := ""
		if i < len(keys) {
			key = strings.TrimSpace(keys[i])
		}
		if name == "" && key == "" && get("f_formula", i) == "" && get("f_lower", i) == "" && get("f_upper", i) == "" {
			continue // leere Zeile
		}
		kind := lab.KindMeasure
		if i < len(kinds) && kinds[i] != "" {
			kind = kinds[i]
		}
		src := get("f_source", i)
		if src != "" && !isUUIDString(src) {
			return f, "„" + name + "“: Die Quelle ist ungültig"
		}
		ft := lab.Feature{Source: src, Name: name, Key: key, Kind: kind, Unit: get("f_unit", i), Formula: get("f_formula", i), Mode: get("f_mode", i)}
		if ft.Key == "" {
			ft.Key = labKeyFrom(name)
			for n := 2; used[ft.Key]; n++ { // automatische Kürzel nie doppelt
				ft.Key = labKeyFrom(name) + strconv.Itoa(n)
			}
		}
		used[ft.Key] = true
		if len([]rune(ft.Name)) > 120 || len([]rune(ft.Unit)) > 30 {
			return f, "Ein Text bei einem Merkmal ist zu lang"
		}
		var perr error
		if ft.Nominal, perr = labParseOptNum(get("f_nominal", i)); perr != nil {
			return f, "„" + name + "“: Der Sollwert ist keine Zahl"
		}
		if ft.Lower, perr = labParseOptNum(get("f_lower", i)); perr != nil {
			return f, "„" + name + "“: Die untere Grenze ist keine Zahl"
		}
		if ft.Upper, perr = labParseOptNum(get("f_upper", i)); perr != nil {
			return f, "„" + name + "“: Die obere Grenze ist keine Zahl"
		}
		ft.Decimals = 2
		if s := get("f_dec", i); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 || n > 8 {
				return f, "„" + name + "“: Nachkommastellen 0 bis 8"
			}
			ft.Decimals = n
		}
		ft.GaugeRequired = get("f_gauge", i) == "1" && ft.Kind == lab.KindMeasure
		f.feats = append(f.feats, ft)
	}
	if err := lab.ValidateFeatures(f.feats); err != nil {
		return f, err.Error()
	}
	if r.FormValue("flow") == "1" {
		flow, msg := labPlanFlowFrom(r)
		if msg == "" && f.infra == "" && flow.Auto() {
			msg = "Auslöser: Automatische Prüfaufträge brauchen eine Anlage am Prüfplan"
		}
		if msg != "" {
			return f, msg
		}
		f.flow = &flow
	}
	return f, ""
}

// labTargetOK: darf die Person einen Plan mit dieser Abteilung und Anlage anlegen oder ändern? Beide werden
// einzeln geprüft (lab.edit in jeder dieser Abteilungen); ohne jede Abteilung gilt nur das Recht überall.
func (h *Handler) labTargetOK(r *http.Request, perm, dept, infra string) (bool, error) {
	ctx := r.Context()
	var parts [][]string
	if dept != "" {
		parts = append(parts, []string{dept})
	}
	if infra != "" {
		ds, err := h.recordDepartmentsErr(ctx, "infrastructure", infra)
		if err != nil {
			return false, err
		}
		if len(ds) > 0 {
			parts = append(parts, ds)
		}
	}
	if len(parts) == 0 {
		all, _ := h.scopeHome(r, perm)
		return all, nil
	}
	for _, ds := range parts {
		if !h.hasPermIn(r, perm, ds) {
			return false, nil
		}
	}
	return true, nil
}

// LabPlanSaveWeb: POST /lab/plans (anlegen) und POST /lab/plans/{id}/edit (ändern).
func (h *Handler) LabPlanSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	creating := id == ""
	fail := func(msg string) {
		target := "/lab/plans/new"
		if !creating {
			target = "/lab/plans/" + id + "?edit=1&" // Fehler beim Speichern: im Formular bleiben
		} else {
			target += "?"
		}
		http.Redirect(w, r, target+"fehler="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	if h.db == nil || (!creating && (!bareUUIDRe.MatchString(id) || !h.labPlanCan(r, permLabEdit, id))) || (creating && !h.hasPerm(r, permLabEdit)) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		fail("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	f, msg := labPlanFormFrom(r)
	if msg != "" {
		fail(msg)
		return
	}
	ctx := r.Context()
	okTarget, err := h.labTargetOK(r, permLabEdit, f.dept, f.infra)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("abteilungen des ziels")
		fail("Die Abteilung konnte gerade nicht geprüft werden.")
		return
	}
	if !okTarget {
		fail("Dafür fehlt dir das Recht in dieser Abteilung.")
		return
	}
	// Laufwerk und Zielordner werden gegen den gesperrten Stand geprüft (nicht gegen einen früher gelesenen).
	driveProblem := func(current, currentSub string) string {
		if f.drive == "" {
			// ein eingetragenes Laufwerk zu entfernen braucht dasselbe Recht wie es zu setzen
			if current != "" && !h.canManageRoles(r) {
				return "Das Netzlaufwerk der Ablage entfernen nur Personen, die Netzlaufwerke verwalten dürfen."
			}
			return ""
		}
		if !h.labDriveAllowed(r, f.drive, current) {
			return "Ein Netzlaufwerk für die Ablage legen nur Personen fest, die Netzlaufwerke verwalten dürfen."
		}
		// auch der Zielordner am schon eingetragenen Laufwerk: nur wer Netzlaufwerke verwalten darf
		if f.drive == current && f.sub != currentSub && !h.canManageRoles(r) {
			return "Den Zielordner am Netzlaufwerk ändern nur Personen, die Netzlaufwerke verwalten dürfen."
		}
		if dr, err := h.loadDrive(ctx, f.drive); err != nil || (dr.ReadOnly && f.drive != current) {
			return "Das Netzlaufwerk gibt es nicht oder es ist nur lesbar"
		}
		return ""
	}
	// Quellen der Merkmale: schon gespeicherte bleiben erlaubt, neue nur mit Recht an der Anlage der Verbindung
	oldSource, kept := map[string]string{}, map[string]bool{}
	if !creating {
		cur, err := loadLabFeatures(ctx, h.db, "lab_plan_features", "plan_id", id)
		if err != nil {
			fail(plainErr(err))
			return
		}
		var curInfra string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM lab_plans WHERE id = $1::uuid`, id).Scan(&curInfra); err != nil {
			fail(plainErr(err))
			return
		}
		for _, ft := range cur {
			oldSource[ft.Key] = ft.Source
			if curInfra == f.infra { // mit neuer Anlage wird jede Quelle neu geprüft
				kept[ft.Source] = true
			}
		}
	}
	if f.flow == nil { // klassischer Rahmen: Quellen stehen nicht im Formular und bleiben am Kürzel
		for i := range f.feats {
			if f.feats[i].Kind == lab.KindMeasure {
				f.feats[i].Source = oldSource[f.feats[i].Key]
				kept[f.feats[i].Source] = true
			}
		}
	} else {
		if msg := h.labSourceCheck(r, f.infra, f.feats, kept); msg != "" {
			fail(msg)
			return
		}
		if !labTargetExists(ctx, h.db, f.flow.Sample) || !labTargetExists(ctx, h.db, labTarget{Group: f.flow.LabGroup}) {
			fail("Die gewählte Gruppe oder Abteilung gibt es nicht mehr")
			return
		}
	}
	uid := getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	var oldDept, oldInfra string
	if creating {
		if msg := driveProblem("", ""); msg != "" {
			fail(msg)
			return
		}
		err = tx.QueryRow(ctx, `INSERT INTO lab_plans (name, description, infrastructure_id, department_id, drive_id, drive_subfolder, four_eyes, eval_mode, min_cpk, created_by, updated_by)
			VALUES ($1, $2, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, NULLIF($5,'')::uuid, $6, $7, $8, $9, NULLIF($10,'')::uuid, NULLIF($10,'')::uuid) RETURNING id::text`,
			f.name, f.desc, f.infra, f.dept, f.drive, f.sub, f.fourEyes, f.mode, f.minCpk, uid).Scan(&id)
	} else {
		var locked, curDrive, curSub string
		var wasActive bool
		if err = tx.QueryRow(ctx, `SELECT id::text, COALESCE(department_id::text,''), COALESCE(infrastructure_id::text,''), COALESCE(drive_id::text,''), drive_subfolder, active FROM lab_plans WHERE id = $1::uuid FOR UPDATE`, id).Scan(&locked, &oldDept, &oldInfra, &curDrive, &curSub, &wasActive); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			fail(plainErr(err))
			return
		}
		if !h.labPlanCan(r, permLabEdit, id) { // unter der Sperre noch einmal
			http.Error(w, "Keine Berechtigung", http.StatusForbidden)
			return
		}
		if msg := driveProblem(curDrive, curSub); msg != "" {
			fail(msg)
			return
		}
		active := wasActive // das klassische Formular kennt den Schalter nicht: Gespeichertes bleibt
		if f.flow != nil || r.FormValue("inactive") != "" {
			active = r.FormValue("inactive") == ""
		}
		_, err = tx.Exec(ctx, `UPDATE lab_plans SET name = $2, description = $3, infrastructure_id = NULLIF($4,'')::uuid, department_id = NULLIF($5,'')::uuid,
				drive_id = NULLIF($6,'')::uuid, drive_subfolder = $7, four_eyes = $8, eval_mode = $9, min_cpk = $10, active = $11,
				updated_at = NOW(), updated_by = NULLIF($12,'')::uuid WHERE id = $1::uuid`,
			id, f.name, f.desc, f.infra, f.dept, f.drive, f.sub, f.fourEyes, f.mode, f.minCpk, active, uid)
		if err == nil && (oldInfra != f.infra || (active && !wasActive)) { // andere Anlage oder wieder eingeschaltet: Anlässe zählen erst ab jetzt
			_, err = tx.Exec(ctx, `UPDATE lab_plans SET trig_since = NOW(), trig_slot = NULL WHERE id = $1::uuid`, id)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `DELETE FROM lab_plan_features WHERE plan_id = $1::uuid`, id)
		}
	}
	for i, ft := range f.feats {
		if err != nil {
			break
		}
		_, err = tx.Exec(ctx, `INSERT INTO lab_plan_features (plan_id, position, key, name, kind, unit, nominal, lower_limit, upper_limit, decimals, formula, gauge_required, eval_mode, source_mapping_id)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NULLIF($14,'')::uuid)`,
			id, i, ft.Key, ft.Name, ft.Kind, ft.Unit, ft.Nominal, ft.Lower, ft.Upper, ft.Decimals, ft.Formula, ft.GaugeRequired, ft.Mode, ft.Source)
	}
	if err == nil && f.flow != nil {
		err = labPlanFlowSave(ctx, tx, id, *f.flow)
	}
	// Abteilung festhalten: sie wird beim Anlegen gesetzt und nur geändert, wenn jemand Abteilung oder Anlage
	// des Plans selbst ändert – ein Wechsel der Anlagenabteilung erweitert die Sicht nie.
	if err == nil && (creating || oldDept != f.dept || oldInfra != f.infra) {
		_, err = tx.Exec(ctx, `UPDATE lab_plans p SET dept_ids = COALESCE(
				CASE WHEN p.department_id IS NOT NULL THEN ARRAY[p.department_id] END,
				(SELECT array_agg(d.department_id) FROM infrastructure_department d WHERE d.infrastructure_id = p.infrastructure_id), '{}')
			WHERE p.id = $1::uuid`, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("prüfplan speichern")
		fail(database.UserError(err).Error())
		return
	}
	text := "Prüfplan gespeichert"
	if creating {
		text = "Prüfplan angelegt"
	}
	target := "/lab/plans/" + id + "?msg=" + url.QueryEscape(text)
	if creating { // neu angelegt: gleich im Bearbeiten bleiben (stay_edit.go)
		target = h.stayNew(r, target)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// LabPlanDeleteWeb: POST /lab/plans/{id}/delete – nur Bereichsadministrator. Bestehende Aufträge behalten ihre Kopie.
func (h *Handler) LabPlanDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labPlanCan(r, permLabAdmin, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	// Sperrreihenfolge überall: erst der Plan, dann seine Aufträge (die Aufträge werden hier beim Löschen
	// des Plans von der Datenbank angefasst) – so verklemmt sich das Löschen nicht mit dem Import.
	ctx := r.Context()
	var name string
	fail := func(err error) {
		componentLog("labor").Error().Err(err).Msg("prüfplan löschen")
		http.Redirect(w, r, "/lab/plans/"+id+"?fehler="+url.QueryEscape(database.UserError(err).Error()), http.StatusSeeOther)
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(err)
		return
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `SELECT name FROM lab_plans WHERE id = $1::uuid FOR UPDATE`, id).Scan(&name); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		fail(err)
		return
	}
	if !h.labPlanCan(r, permLabAdmin, id) { // unter der Sperre noch einmal
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM lab_plans WHERE id = $1::uuid`, id); err != nil {
		fail(err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(err)
		return
	}
	http.Redirect(w, r, "/lab/plans?msg="+url.QueryEscape(fmt.Sprintf("Prüfplan „%s“ gelöscht", name)), http.StatusSeeOther)
}
