package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/attachments"
	"pdh/pkg/database"
)

// Messmittel: Detailseite, Anlegen, Ändern, Löschen, Art mit „+“ (gauges.go beschreibt das Ganze).

// gaugeResultLabels: Ergebnis einer Kalibrierung.
var gaugeResultLabels = map[string]string{
	"ok":               "In Ordnung",
	"out_of_tolerance": "Außerhalb der Toleranz",
	"not_calibratable": "Nicht kalibrierbar",
}

// gaugeValue: eine Messreihe der Kalibrierung (Soll, Ist, Abweichung, Einheit).
type gaugeValue struct {
	Soll, Ist, Abweichung, Einheit string
}

// gaugeFile: ein Kalibrierschein.
type gaugeFile struct{ ID, Name string }

// gaugeCalibRow: eine Kalibrierung für die Anzeige.
type gaugeCalibRow struct {
	ID, DoneOn, Result, ResultLabel, By, Partner, Note, TaskID, Creator, TicketID string
	Internal                                                                      bool // Partner = interne Prüfstelle
	Values                                                                        []gaugeValue
	Files                                                                         []gaugeFile
}

// gaugeMoveRow: eine Zeile des Verlaufs „wer, wann, an wen“.
type gaugeMoveRow struct {
	ID, At, Action, ActionLabel, Person, Partner, Note, By string
	Internal                                               bool // Partner = interne Prüfstelle
}

var gaugeActionLabels = map[string]string{
	"issue": "Ausgegeben", "return": "Zurückgenommen", "send": "An Kalibrierstelle versendet",
	"receive": "Von Kalibrierstelle zurück", "retire": "Ausgemustert",
}

// gaugeEvent: ein Ereignis der Historie (Anlegen, Ausgabe, Kalibrierung …), neueste zuerst.
type gaugeEvent struct {
	At   time.Time
	When string
	Icon string
	Text string
}

// GaugeDetailData: Seite eines Messmittels (Reiter Übersicht, Stammdaten, Kalibrierungen,
// Ausgaben & Verlauf, Dokumente, Historie) und das Formular „Neues Messmittel“.
type GaugeDetailData struct {
	BaseData
	G            gaugeRec
	New          bool
	Tab, Action  string
	Msg, Err     string
	Brief        *gaugeBrief
	CanDelete    bool
	Kinds        []partnerOption
	Users        []UserOption
	Storages     []partnerOption
	Depts        []partnerOption
	Partners     []partnerOption // externe Kalibrierstellen (Prüfdienst)
	Labs         []partnerOption // interne Prüfstellen
	InfraPath    string
	Calibrations []gaugeCalibRow
	Moves        []gaugeMoveRow
	CanForm      bool // „Formulare drucken“: Link „Beleg“ in der Verlaufsliste
	Events       []gaugeEvent
	Files        []gaugeCalibRow // Kalibrierungen mit Schein (Reiter Dokumente)
	TaskTitle    string
	WorkDay      string // Prüftermin an einem Arbeitstag vor der Frist (leer: am Tag der Frist)
	TicketID     string // Ticket zur jüngsten Kalibrierung „außerhalb der Toleranz“
	MayTicket    bool   // Knopf „Ticket anlegen“ zeigen
	Today        string
	ResultKeys   []partnerOption
	Form         url.Values // Eingaben nach einem Fehler (gauges_draft.go)
	HeadName     string     // gespeicherte Bezeichnung für die Überschrift
}

// Language: für Fragmente (renderFragment).
func (b gaugeBrief) Language() string { return b.Lang }

// gaugeCan: Recht für genau dieses Messmittel (Abteilung beachtet).
// Einsatzort im Bau (B2): Wer ihn nicht sieht, ändert das Messmittel nicht (nur ansehen).
func (h *Handler) gaugeCan(r *http.Request, perm, id string) bool {
	return h.hasPermRec(r, perm, gaugeRef, id) && (perm == permGaugesView || !h.gaugeInfraLocked(r, id))
}

// gaugeInfraLocked: liegt der gespeicherte Einsatzort des Messmittels in einer gesperrten Anlage? Fehler: ja.
func (h *Handler) gaugeInfraLocked(r *http.Request, id string) bool {
	cs := h.constructionSight(r)
	if !cs.Active() {
		return false
	}
	var infra string
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(infrastructure_id::text, '') FROM gauges WHERE id = $1::uuid`, id).Scan(&infra)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("messmittel").Error().Err(err).Msg("einsatzort laden")
		return true
	}
	return cs.Locked(infra)
}

// gaugeBriefFor: Kurzansicht samt der erlaubten Aktionen für die angemeldete Person.
func (h *Handler) gaugeBriefFor(r *http.Request, g gaugeRec) *gaugeBrief {
	b := h.gaugeBriefBase(r, g)
	b.Calibrations = h.gaugeCalibrations(r.Context(), g.ID, 3)
	return b
}

// gaugeBriefBase: wie gaugeBriefFor, aber ohne die jüngsten Kalibrierungen (die Detailseite lädt sie selbst).
func (h *Handler) gaugeBriefBase(r *http.Request, g gaugeRec) *gaugeBrief {
	b := &gaugeBrief{G: g, Lang: h.requestLang(r)}
	b.CanEdit = h.gaugeCan(r, permGaugesEdit, g.ID)
	b.CanIssue = h.gaugeCan(r, permGaugesIssue, g.ID)
	b.CanCalibrate = h.gaugeCan(r, permGaugesCalibrate, g.ID)
	today := gaugeToday()
	b.MayIssue = b.CanIssue && gaugeIssuable(g.Status, g.NextDue, today)
	b.MayReturn = b.CanIssue && g.Status == "issued"
	b.MaySend = b.CanIssue && g.Status == "available"
	b.MayReceive = b.CanIssue && g.Status == "external"
	b.MayRetire = b.CanEdit && g.Status != "retired"
	b.MayCalibrate = b.CanCalibrate && g.Status != "retired"
	if g.TaskID != "" && !h.canViewRec(r, "task", g.TaskID) {
		b.G.TaskID = "" // Kalibrieraufgabe ohne Sicht (auch an einer Anlage im Bau): weder Titel noch Verweis
	} else if g.TaskID != "" {
		_ = h.db.QueryRow(r.Context(), `SELECT title FROM tasks WHERE id = $1::uuid AND status NOT IN ('resolved', 'closed')`, g.TaskID).Scan(&b.TaskTitle)
	}
	return b
}

// gaugeStoragePath: Pfad des Aufbewahrungsorts für die Anzeige – ein Ort einer anderen Abteilung
// erscheint ohne Pfad (Lagersicht der Person, wie im Lager).
func (h *Handler) gaugeStoragePath(r *http.Request, id string) string {
	if id == "" {
		return ""
	}
	sight, err := h.gaugeSight(r)
	if err != nil {
		return ""
	}
	_, byID, foreign := h.stockVisiblePaths(r.Context(), sight)
	return stockNodePath(h.requestLang(r), id, byID, foreign)
}

// gaugeFillPaths: Anlagenpfad und Aufbewahrungsort eines Messmittels für die Anzeige.
func (h *Handler) gaugeFillPaths(r *http.Request, g *gaugeRec, nodes []InfraNodeView) {
	g.InfraPath = infraPathByID(nodes)[g.InfraID]
	g.StoragePath = h.gaugeStoragePath(r, g.StorageID)
	if g.Fixed {
		sight, err := h.gaugeSight(r)
		if err != nil {
			sight = stockScope{}
		}
		gaugePlace(g, h.requestLang(r), sight)
	}
}

// GaugeBrief: GET /gauges/{id}/brief – Kurzansicht (Fragment).
func (h *Handler) GaugeBrief(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.gaugeCan(r, permGaugesView, id) {
		http.NotFound(w, r)
		return
	}
	g, err := h.loadGauge(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b := h.baseData(r, "gauges", "Messmittel", "Messmittel")
	nodes := h.infraTreeFor(r)
	h.gaugeFillPaths(r, &g, nodes)
	if b.NewFrame {
		h.gaugeMaskInfra(r, &g, nodes)
	}
	br := h.gaugeBriefFor(r, g)
	if b.NewFrame { // Kurzansicht unter der Zeile: Tasten im Menüband, Anlage ohne Zugang ohne Namen
		br.Frame = true
		fr := h.gaugeFrameFor(r, b.Lang, "list", &g)
		b.Gauge = fr
		br.Groups = gaugeBriefGroups(&b)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "gauge-brief", br)
}

// gaugeMaskInfra (neuer Rahmen): der Einsatzort, wie die Person ihn lesen darf – wie in der Liste
// ohne die Namen fremder Anlagen, auch nicht als Vorfahr im Pfad.
func (h *Handler) gaugeMaskInfra(r *http.Request, g *gaugeRec, nodes []InfraNodeView) {
	if g.InfraID == "" {
		return
	}
	sight, err := h.gaugeSight(r)
	if err != nil {
		sight = stockScope{}
	}
	lang := h.requestLang(r)
	g.InfraPath = h.gaugePlacesFor(r.Context(), sight, nodes).shownPaths(lang)[g.InfraID]
	gaugePlace(g, lang, sight) // fest verbaut: Aufbewahrungsort aus dem bereinigten Pfad
}

// gaugeCalibrations: Kalibrierungen eines Messmittels samt Scheinen, neueste zuerst (limit 0 = alle).
func (h *Handler) gaugeCalibrations(ctx context.Context, id string, limit int) []gaugeCalibRow {
	lim := ""
	if limit > 0 {
		lim = " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := h.db.Query(ctx, `SELECT c.id::text, c.done_on, c.result, c.performed_by, COALESCE(p.name, cd.name, c.calib_department_name),
			c.calib_department_id IS NOT NULL OR c.calib_department_name <> '', c."values", c.note,
			COALESCE(c.task_id::text, ''), COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), COALESCE(c.ticket_id::text, '')
		FROM gauge_calibrations c
		LEFT JOIN business_partners p ON p.id = c.partner_id
		LEFT JOIN departments cd ON cd.id = c.calib_department_id
		LEFT JOIN users u ON u.id = c.created_by
		WHERE c.gauge_id = $1::uuid ORDER BY c.done_on DESC, c.created_at DESC`+lim, id)
	if err != nil {
		componentLog("messmittel").Warn().Err(err).Msg("kalibrierungen laden")
		return nil
	}
	defer rows.Close()
	var out []gaugeCalibRow
	var ids []string
	for rows.Next() {
		var c gaugeCalibRow
		var done time.Time
		var raw []byte
		if rows.Scan(&c.ID, &done, &c.Result, &c.By, &c.Partner, &c.Internal, &raw, &c.Note, &c.TaskID, &c.Creator, &c.TicketID) != nil {
			continue
		}
		c.DoneOn = done.Format("02.01.2006")
		c.ResultLabel = gaugeResultLabels[c.Result]
		var vals []map[string]string
		_ = json.Unmarshal(raw, &vals)
		for _, v := range vals {
			c.Values = append(c.Values, gaugeValue{v["soll"], v["ist"], v["abweichung"], v["einheit"]})
		}
		out = append(out, c)
		ids = append(ids, c.ID)
	}
	if len(ids) == 0 {
		return out
	}
	frows, err := h.db.Query(ctx, `SELECT a.id::text, a.ref_id::text, a.filename FROM attachments a
		WHERE a.ref_type = $1 AND a.ref_id = ANY($2::uuid[]) ORDER BY a.created_at`, refGaugeCalibration, ids)
	if err != nil {
		componentLog("messmittel").Warn().Err(err).Msg("kalibrierscheine laden")
		return out
	}
	defer frows.Close()
	byCal := map[string][]gaugeFile{}
	for frows.Next() {
		var f gaugeFile
		var ref string
		if frows.Scan(&f.ID, &ref, &f.Name) == nil {
			byCal[ref] = append(byCal[ref], f)
		}
	}
	for i := range out {
		out[i].Files = byCal[out[i].ID]
	}
	return out
}

// gaugeMoves: Verlauf der Ausgaben, Rücknahmen, Versendungen.
func (h *Handler) gaugeMoves(ctx context.Context, id, lang string) ([]gaugeMoveRow, []gaugeEvent) {
	rows, err := h.db.Query(ctx, `SELECT m.id::text, m.created_at, m.action, COALESCE(TRIM(pu.first_name || ' ' || pu.last_name), ''),
			COALESCE(pp.name, cd.name, m.calib_department_name), m.calib_department_id IS NOT NULL OR m.calib_department_name <> '',
			m.note, COALESCE(TRIM(cu.first_name || ' ' || cu.last_name), '')
		FROM gauge_moves m
		LEFT JOIN departments cd ON cd.id = m.calib_department_id
		LEFT JOIN users pu ON pu.id = m.person_id
		LEFT JOIN business_partners pp ON pp.id = m.partner_id
		LEFT JOIN users cu ON cu.id = m.created_by
		WHERE m.gauge_id = $1::uuid ORDER BY m.created_at DESC, m.id DESC`, id)
	if err != nil {
		componentLog("messmittel").Warn().Err(err).Msg("verlauf laden")
		return nil, nil
	}
	defer rows.Close()
	var out []gaugeMoveRow
	var ev []gaugeEvent
	for rows.Next() {
		var at time.Time
		var m gaugeMoveRow
		if rows.Scan(&m.ID, &at, &m.Action, &m.Person, &m.Partner, &m.Internal, &m.Note, &m.By) != nil {
			continue
		}
		m.At = at.In(workLocation).Format("02.01.2006 15:04")
		m.ActionLabel = gaugeActionLabels[m.Action]
		m.Note = tr(lang, m.Note) // Vermerke des PDH selbst (z. B. „Zurück ohne Kalibrierung“) übersetzt, eigene Texte bleiben
		if m.Internal && m.Partner != "" {
			m.Partner += " (" + tr(lang, "intern") + ")"
		}
		out = append(out, m)
		text := tr(lang, m.ActionLabel)
		if m.Person != "" {
			text += ": " + m.Person
		}
		if m.Partner != "" {
			text += ": " + m.Partner
		}
		ev = append(ev, gaugeEvent{At: at, When: m.At, Icon: "ti-arrows-exchange", Text: text})
	}
	return out, ev
}

// gaugeFormOptions: Auswahllisten des Formulars.
func (h *Handler) gaugeFormOptions(r *http.Request, d *GaugeDetailData) {
	ctx := r.Context()
	d.Kinds = h.simpleOptions(ctx, `SELECT id::text, name FROM gauge_kinds WHERE active ORDER BY lower(name)`)
	d.Users = h.userOptions(ctx)
	d.Depts = h.simpleOptions(ctx, `SELECT id::text, name FROM departments WHERE active ORDER BY lower(name), id`)
	d.Partners, d.Labs = h.gaugePartnerOptions(ctx, d.G.CalibPartnerID), h.gaugeLabOptions(ctx, d.G.CalibDeptID, "")
	if sc, err := h.stockScopeFor(r, permGaugesEdit); err == nil {
		d.Storages, _, _ = h.stockVisiblePaths(ctx, sc)
	}
}

// GaugeNewPage: GET /gauges/new – Formular „Neues Messmittel“.
func (h *Handler) GaugeNewPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permGaugesEdit) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d := GaugeDetailData{BaseData: h.baseData(r, "gauges", "Neues Messmittel", "Messmittel"), New: true, Tab: "master", Today: gaugeToday().Format("2006-01-02")}
	d.G = gaugeRec{IntervalMonths: 12, LeadDays: 30, Active: true, Status: "available"}
	d.Msg, d.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("fehler")
	h.gaugeFormOptions(r, &d)
	h.gaugeApplyDraft(r, &d, "")
	h.attachGaugeDetail(r, &d.BaseData, "new", nil)
	h.render(w, "gauge_detail", d)
}

// GaugePage: GET /gauges/{id} – ein Messmittel.
func (h *Handler) GaugePage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	if !h.gaugeCan(r, permGaugesView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	g, err := h.loadGauge(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		componentLog("messmittel").Error().Err(err).Msg("messmittel laden")
		http.Error(w, "Das Messmittel konnte nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	nodes := h.infraTreeFor(r)
	h.gaugeFillPaths(r, &g, nodes)
	bd := h.baseData(r, "gauges", g.Number+" · "+g.Name, "Messmittel")
	if bd.NewFrame {
		h.gaugeMaskInfra(r, &g, nodes)
	}
	d := GaugeDetailData{BaseData: bd, G: g, Tab: q.Get("tab"), Action: q.Get("aktion"),
		Msg: q.Get("msg"), Err: q.Get("fehler"), InfraPath: g.InfraPath, Today: gaugeToday().Format("2006-01-02")}
	switch d.Tab {
	case "master", "calib", "moves", "docs", "history":
	default:
		d.Tab = "overview"
	}
	d.HeadName = g.Name
	if g.NextDue != nil {
		day, err := duedate.EffectiveDay(r.Context(), h.db, duedate.Gauge, id)
		if err == nil && !day.IsZero() && day.Format(dayISO) != fmtDayISO(g.NextDue) {
			d.WorkDay = day.Format("02.01.2006")
		}
	}
	d.Brief = h.gaugeBriefBase(r, g)
	d.Brief.OnDetail = true // "Öffnen" führte auf dieselbe Seite
	d.Brief.Frame = d.NewFrame
	if d.Tab == "master" && !d.Brief.CanEdit { // Stammdaten nur mit gauges.edit an diesem Messmittel
		d.Tab = "overview"
	}
	d.CanDelete = h.gaugeCan(r, permGaugesAdmin, id)
	d.TaskTitle = d.Brief.TaskTitle
	d.ResultKeys = []partnerOption{{"ok", "In Ordnung"}, {"out_of_tolerance", "Außerhalb der Toleranz"}, {"not_calibratable", "Nicht kalibrierbar"}}
	switch d.Tab {
	case "master":
		h.gaugeFormOptions(r, &d)
		h.gaugeApplyDraft(r, &d, id)
	case "calib", "docs", "history":
		d.Calibrations = h.gaugeCalibrations(ctx, id, 0) // einmal, mit allen Scheinen
		for _, c := range d.Calibrations {
			if len(c.Files) > 0 {
				d.Files = append(d.Files, c)
			}
		}
		if d.Tab == "calib" && d.Brief.MayCalibrate { // interne Prüfstellen nur, wo die Person eintragen darf
			officer := getUser(r).ID
			if h.gaugeCan(r, permGaugesAdmin, id) {
				officer = ""
			}
			d.Partners, d.Labs = h.gaugePartnerOptions(ctx, g.CalibPartnerID), h.gaugeLabOptions(ctx, g.CalibDeptID, officer)
		}
		if d.Tab == "calib" && len(d.Calibrations) > 0 {
			d.TicketID = d.Calibrations[0].TicketID
			d.MayTicket = d.TicketID == "" && d.Calibrations[0].Result == "out_of_tolerance" && h.gaugeMayTicket(r, g)
		}
	case "moves":
		if d.Brief.MayIssue { // Auswahl der Person nur, wenn ausgegeben werden darf
			d.Users = h.userOptions(ctx)
		}
		if d.Brief.MaySend {
			d.Partners, d.Labs = h.gaugePartnerOptions(ctx, g.CalibPartnerID), h.gaugeLabOptions(ctx, g.CalibDeptID, "")
		}
	default:
		d.Brief.Calibrations = h.gaugeCalibrations(ctx, id, 3)
	}
	if d.Tab == "moves" || d.Tab == "history" {
		d.Moves, d.Events = h.gaugeMoves(ctx, id, d.Lang)
		d.CanForm = h.hasPermRec(r, permFormsPrint, gaugeRef, d.G.ID)
	}
	if d.Tab == "history" {
		for _, c := range d.Calibrations {
			var at time.Time
			if t, err := time.ParseInLocation("02.01.2006", c.DoneOn, workLocation); err == nil {
				at = t
			}
			text := tr(d.Lang, "Kalibrierung") + ": " + tr(d.Lang, c.ResultLabel)
			if c.By != "" {
				text += " (" + c.By + ")"
			}
			if c.Internal && c.Partner != "" {
				text += " · " + c.Partner + " (" + tr(d.Lang, "intern") + ")"
			}
			d.Events = append(d.Events, gaugeEvent{At: at, When: c.DoneOn, Icon: "ti-ruler-measure", Text: text})
		}
		var created time.Time
		var by string
		_ = h.db.QueryRow(ctx, `SELECT g.created_at, COALESCE(TRIM(u.first_name || ' ' || u.last_name), '') FROM gauges g LEFT JOIN users u ON u.id = g.created_by WHERE g.id = $1::uuid`, id).Scan(&created, &by)
		txt := tr(d.Lang, "Angelegt")
		if by != "" {
			txt += " " + tr(d.Lang, "von") + " " + by
		}
		d.Events = append(d.Events, gaugeEvent{At: created, When: created.In(workLocation).Format("02.01.2006 15:04"), Icon: "ti-plus", Text: txt})
		sort.SliceStable(d.Events, func(i, j int) bool { return d.Events[i].At.After(d.Events[j].At) })
	}
	h.attachGaugeDetail(r, &d.BaseData, "detail", &g)
	h.render(w, "gauge_detail", d)
}

// gaugeMayTicket: darf die Person zu einer Kalibrierung ein Ticket anlegen? Mit tickets.edit am Einsatzort
// (Abteilung der Anlage).
// Ohne Einsatzort zählt die Abteilung des Messmittels (ohne Abteilung nur tickets.edit überall).
// Eine Regel für Knopf und Handler: zusätzlich gauges.calibrate an diesem Messmittel.
func (h *Handler) gaugeMayTicket(r *http.Request, g gaugeRec) bool {
	if !h.gaugeCan(r, permGaugesCalibrate, g.ID) {
		return false
	}
	if g.InfraID != "" {
		return h.hasPermRec(r, "tickets.edit", "infrastructure", g.InfraID)
	}
	return h.hasPermRec(r, "tickets.edit", "gauge", g.ID)
}

// gaugeInfraData: Reiter „Messmittel“ an der Anlage (Fragment gauge-infra-list).
type gaugeInfraData struct {
	Lang    string
	Rows    []gaugeRec
	CanEdit bool
	Capped  bool
	InfraID string
}

// Language: für renderFragment.
func (d gaugeInfraData) Language() string { return d.Lang }

// infraGaugeTab: Reiter „Messmittel“ an der Anlage zeigen – mit gauges.view für diese Anlage (Abteilung).
func (h *Handler) infraGaugeTab(r *http.Request, infraID string) bool {
	return h.db != nil && h.hasPermRec(r, permGaugesView, "infrastructure", infraID)
}

// InfraGaugesWeb: GET /infrastructure/{id}/gauges – Messmittel dieses Einsatzorts (htmx).
func (h *Handler) InfraGaugesWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || !h.infraGaugeTab(r, id) || !h.hasPermRec(r, "infrastructure.view", "infrastructure", id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	sight, err := h.gaugeSight(r)
	if err != nil {
		http.Error(w, "Die Daten konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	ids := []string{id} // die Anlage und ihr ganzer Teilbaum
	for sub := range infraSubtreeIDs(h.infraTreeFor(r), id) {
		if sub != id {
			ids = append(ids, sub)
		}
	}
	f := gaugeFilter{infra: id, infraIDs: ids, sight: sight, today: gaugeToday()}
	rows, err := h.loadGauges(r.Context(), f, gaugeShowLimit+1)
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("messmittel der anlage laden")
		http.Error(w, "Die Messmittel konnten nicht geladen werden.", http.StatusInternalServerError)
		return
	}
	d := gaugeInfraData{Lang: h.requestLang(r), InfraID: id, CanEdit: h.hasPermRec(r, permGaugesEdit, "infrastructure", id)}
	if len(rows) > gaugeShowLimit {
		rows, d.Capped = rows[:gaugeShowLimit], true
	}
	d.Rows = rows
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "gauge-infra-list", d)
}

// gaugeTargetOK: darf die Person ein Messmittel mit diesen Angaben anlegen oder ändern? Abteilung,
// Einsatzort (Anlage) und Aufbewahrungsort (Lagerort) werden einzeln geprüft (gauges.edit in jeder dieser
// Abteilungen), nie über die Vereinigung. Ohne jede Abteilung gilt nur das Recht überall.
func (h *Handler) gaugeTargetOK(r *http.Request, dept, infra, node string) (bool, error) {
	ctx := r.Context()
	var parts [][]string
	if dept != "" {
		parts = append(parts, []string{dept})
	}
	for _, c := range [][2]string{{"infrastructure", infra}, {"storage", node}} {
		if c[1] == "" {
			continue
		}
		ds, err := h.recordDepartmentsErr(ctx, c[0], c[1])
		if err != nil {
			return false, err
		}
		if len(ds) > 0 {
			parts = append(parts, ds)
		}
	}
	if len(parts) == 0 {
		all, _ := h.scopeHome(r, permGaugesEdit)
		return all, nil
	}
	for _, ds := range parts {
		if !h.hasPermIn(r, permGaugesEdit, ds) {
			return false, nil
		}
	}
	return true, nil
}

// gaugeForm: die gelesenen Felder des Formulars.
type gaugeForm struct {
	name, kindID, newKind, manufacturer, serial, rng, resolution, accuracy string
	infra, node, dept, responsible, notes                                  string
	station                                                                gaugeStationRef
	fixed                                                                  bool
	interval, lead                                                         int
	last, next                                                             *time.Time
}

func gaugeFormFrom(r *http.Request) (gaugeForm, string) {
	f := gaugeForm{
		name: strings.TrimSpace(r.FormValue("name")), kindID: strings.TrimSpace(r.FormValue("kind_id")), newKind: strings.TrimSpace(r.FormValue("new_kind")),
		manufacturer: strings.TrimSpace(r.FormValue("manufacturer_id")), serial: strings.TrimSpace(r.FormValue("serial_no")),
		rng: strings.TrimSpace(r.FormValue("range_text")), resolution: strings.TrimSpace(r.FormValue("resolution_text")),
		accuracy: strings.TrimSpace(r.FormValue("accuracy_text")), infra: strings.TrimSpace(r.FormValue("infrastructure_id")),
		node: strings.TrimSpace(r.FormValue("storage_node_id")), dept: strings.TrimSpace(r.FormValue("department_id")),
		responsible: strings.TrimSpace(r.FormValue("responsible_to")),
		notes:       strings.TrimSpace(r.FormValue("notes")), interval: 12, lead: 30,
	}
	if f.name == "" {
		return f, "Bitte eine Bezeichnung angeben"
	}
	if len([]rune(f.name)) > 200 || len([]rune(f.serial)) > 120 || len([]rune(f.rng)) > 200 || len([]rune(f.resolution)) > 200 ||
		len([]rune(f.accuracy)) > 200 || len([]rune(f.newKind)) > 80 || len([]rune(f.notes)) > 4000 {
		return f, "Ein Text ist zu lang"
	}
	if f.node == gaugeAtSite {
		f.node, f.fixed = "", true
	}
	for _, id := range []*string{&f.kindID, &f.manufacturer, &f.infra, &f.node, &f.dept, &f.responsible} {
		if *id != "" && !isUUIDString(*id) {
			return f, "Ungültige Auswahl"
		}
	}
	if f.fixed && f.infra == "" && f.dept == "" {
		return f, "„Einsatzort (fest verbaut)“ geht nur mit gewählter Anlage oder Abteilung"
	}
	var smsg string
	if f.station, smsg = gaugeStationFrom(r, "calib_partner_id"); smsg != "" {
		return f, smsg
	}
	if v := strings.TrimSpace(r.FormValue("interval_months")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 240 {
			return f, "Das Kalibrierintervall muss zwischen 1 und 240 Monaten liegen"
		}
		f.interval = n
	}
	if v := strings.TrimSpace(r.FormValue("lead_days")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 365 {
			return f, "Der Vorlauf muss zwischen 0 und 365 Tagen liegen"
		}
		f.lead = n
	}
	var err error
	if f.last, err = parseISODate(r.FormValue("last_calibrated")); err != nil {
		return f, "Das Datum der letzten Kalibrierung ist ungültig"
	}
	if f.next, err = parseISODate(r.FormValue("next_due")); err != nil {
		return f, "Die nächste Frist ist ungültig"
	}
	if f.next == nil && f.last != nil {
		n := gaugeAddMonths(*f.last, f.interval)
		f.next = &n
	}
	return f, ""
}

// GaugeSaveWeb: POST /gauges (anlegen) und POST /gauges/{id}/edit (ändern).
func (h *Handler) GaugeSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	creating, id0 := id == "", id // id0: id wird beim Anlegen später gesetzt
	fail := func(msg string) {
		target := "/gauges/new"
		if !creating {
			target = "/gauges/" + id + "?tab=master"
		}
		target += sepFor(target) + "fehler=" + url.QueryEscape(msg)
		if r.PostForm != nil { // die Eingaben behalten
			target += "&entwurf=" + gaugeDraftPut(getUser(r).ID, id0, r.PostForm)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
	if !creating && (!bareUUIDRe.MatchString(id) || !h.gaugeCan(r, permGaugesEdit, id)) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if creating && !h.hasPerm(r, permGaugesEdit) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		fail("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	f, msg := gaugeFormFrom(r)
	if msg != "" {
		fail(msg)
		return
	}
	ctx := r.Context()
	// Das Recht gilt auch für das Ziel: Abteilung, Anlage und Lagerort einzeln (nie über die Vereinigung).
	okTarget, err := h.gaugeTargetOK(r, f.dept, f.infra, f.node)
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("abteilungen des ziels")
		fail("Die Abteilung konnte gerade nicht geprüft werden.")
		return
	}
	if !okTarget {
		fail("Dafür fehlt dir das Recht in dieser Abteilung.")
		return
	}
	// freier Tag bei einer beim Anlegen eingetragenen Frist: Rückfrage
	var check duedate.HandResult
	if creating && f.next != nil && strings.TrimSpace(r.FormValue("next_due")) != "" {
		people := []string{}
		if bareUUIDRe.MatchString(f.responsible) {
			people = []string{f.responsible}
		}
		var ok bool
		if check, ok = h.askDay(w, r, duedate.HandInput{RefType: duedate.Gauge, People: people, Day: *f.next}); !ok {
			return
		}
		if y, m, d := check.Day.Date(); !check.Day.Equal(duedate.Day(*f.next)) {
			use := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			f.next = &use
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	kindID := f.kindID
	if f.newKind != "" {
		if err = tx.QueryRow(ctx, `INSERT INTO gauge_kinds (name) VALUES ($1)
			ON CONFLICT ((lower(name))) DO UPDATE SET active = true RETURNING id::text`, f.newKind).Scan(&kindID); err != nil {
			fail(plainErr(err))
			return
		}
	}
	uid := getUser(r).ID
	if creating {
		if msg := gaugeStationIgnored(r, "calib_partner_id", gaugeStationRef{}); msg != "" {
			fail(msg)
			return
		}
		if msg, cerr := gaugeStationCheck(ctx, tx, f.station, gaugeStationRef{}); cerr != nil || msg != "" {
			if cerr != nil {
				msg = plainErr(cerr)
			}
			fail(msg)
			return
		}
		err = tx.QueryRow(ctx, `INSERT INTO gauges (name, kind_id, manufacturer_id, serial_no, range_text, resolution_text, accuracy_text,
				infrastructure_id, storage_node_id, department_id, responsible_to, interval_months, lead_days, calib_partner_id,
				last_calibrated, next_due, notes, created_by, updated_by, fixed_in_place, calib_department_id)
			VALUES ($1, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid, $4, $5, $6, $7, NULLIF($8,'')::uuid, NULLIF($9,'')::uuid, NULLIF($10,'')::uuid,
				NULLIF($11,'')::uuid, $12, $13, NULLIF($14,'')::uuid, $15, $16, $17, NULLIF($18,'')::uuid, NULLIF($18,'')::uuid, $19, NULLIF($20,'')::uuid) RETURNING id::text`,
			f.name, kindID, f.manufacturer, f.serial, f.rng, f.resolution, f.accuracy, f.infra, f.node, f.dept, f.responsible,
			f.interval, f.lead, f.station.Partner, f.last, f.next, f.notes, uid, f.fixed, f.station.Dept).Scan(&id)
		if err == nil {
			err = rememberDay(ctx, tx, duedate.Gauge, id, check, uid)
		}
	} else {
		// Zeile sperren, dann das Recht noch einmal an der jetzigen Abteilung prüfen (sie kann sich geändert haben)
		var keep gaugeStationRef
		var status string
		if err = tx.QueryRow(ctx, `SELECT COALESCE(calib_partner_id::text, ''), COALESCE(calib_department_id::text, ''), status FROM gauges
			WHERE id = $1::uuid AND hidden_at IS NULL FOR UPDATE`, id).Scan(&keep.Partner, &keep.Dept, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			fail(plainErr(err))
			return
		}
		if !h.gaugeCan(r, permGaugesEdit, id) {
			http.Error(w, "Keine Berechtigung", http.StatusForbidden)
			return
		}
		// Solange es bei der internen Pruefstelle liegt, bleibt sie stehen - sonst waere die Regel
		// "nur Pruefverantwortliche" durch Aendern der Stammdaten zu umgehen.
		if status == "external" && keep.Dept != "" && !strings.EqualFold(f.station.Dept, keep.Dept) && !h.gaugeCan(r, permGaugesAdmin, id) {
			fail("Das Messmittel liegt bei der internen Prüfstelle. Die Kalibrierstelle lässt sich erst nach der Rückkehr ändern.")
			return
		}
		if msg := gaugeStationIgnored(r, "calib_partner_id", keep); msg != "" {
			fail(msg)
			return
		}
		if msg, cerr := gaugeStationCheck(ctx, tx, f.station, keep); cerr != nil || msg != "" {
			if cerr != nil {
				msg = plainErr(cerr)
			}
			fail(msg)
			return
		}
		var tag int64
		tag, err = gaugeExec(ctx, tx, `UPDATE gauges SET name = $2, kind_id = NULLIF($3,'')::uuid, manufacturer_id = NULLIF($4,'')::uuid, serial_no = $5,
				range_text = $6, resolution_text = $7, accuracy_text = $8, infrastructure_id = NULLIF($9,'')::uuid, storage_node_id = NULLIF($10,'')::uuid,
				department_id = NULLIF($11,'')::uuid, responsible_to = NULLIF($12,'')::uuid, interval_months = $13, lead_days = $14,
				calib_partner_id = NULLIF($15,'')::uuid, notes = $16, updated_at = NOW(), updated_by = NULLIF($17,'')::uuid,
				fixed_in_place = $18, calib_department_id = NULLIF($19,'')::uuid
			WHERE id = $1::uuid AND hidden_at IS NULL`,
			id, f.name, kindID, f.manufacturer, f.serial, f.rng, f.resolution, f.accuracy, f.infra, f.node, f.dept, f.responsible,
			f.interval, f.lead, f.station.Partner, f.notes, uid, f.fixed, f.station.Dept) // Frist und letzte Kalibrierung ändern sich nur durch eine Kalibrierung
		if err == nil && tag == 0 {
			err = pgx.ErrNoRows
		}
		if err == nil { // die offene Aufgabe folgt der Zuständigkeit und dem Einsatzort
			_, err = tx.Exec(ctx, `UPDATE tasks SET responsible_to = NULLIF($2,'')::uuid, infrastructure_id = NULLIF($3,'')::uuid, updated_at = NOW()
				WHERE id = (SELECT calib_task_id FROM gauges WHERE id = $1::uuid) AND status NOT IN ('resolved', 'closed')`, id, f.responsible, f.infra)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		componentLog("messmittel").Error().Err(err).Msg("messmittel speichern")
		fail(plainErr(err))
		return
	}
	msg = "Messmittel gespeichert"
	if creating {
		msg = "Messmittel angelegt"
	}
	http.Redirect(w, r, "/gauges/"+id+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func sepFor(u string) string {
	if strings.Contains(u, "?") {
		return "&"
	}
	return "?"
}

// gaugeExec: Exec mit Zeilenzahl.
func gaugeExec(ctx context.Context, tx pgx.Tx, sql string, args ...any) (int64, error) {
	tag, err := tx.Exec(ctx, sql, args...)
	return tag.RowsAffected(), err
}

// GaugeKindAddWeb: POST /gauges/kinds – neue Art am Auswahlfeld („+“); gauges.edit.
func (h *Handler) GaugeKindAddWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permGaugesEdit) {
		writeJSON(w, http.StatusForbidden, map[string]any{"success": false, "error": "Keine Berechtigung"})
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len([]rune(name)) > 80 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "Bitte einen Namen bis 80 Zeichen angeben"})
		return
	}
	var id string
	if err := h.db.QueryRow(r.Context(), `INSERT INTO gauge_kinds (name) VALUES ($1)
		ON CONFLICT ((lower(name))) DO UPDATE SET active = true RETURNING id::text`, name).Scan(&id); err != nil {
		componentLog("messmittel").Error().Err(err).Msg("art anlegen")
		writeJSON(w, http.StatusInternalServerError, map[string]any{"success": false, "error": plainErr(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "id": id, "name": name})
}

// gaugeFilePath: Pfad einer Datei unter uploads/gauge_calibration – nie außerhalb.
func gaugeFilePath(fp string) (string, bool) {
	rel := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(fp, `\`, "/")))
	if !filepath.IsLocal(rel) || strings.Split(filepath.ToSlash(rel), "/")[0] != refGaugeCalibration {
		return "", false
	}
	return filepath.Join(attachments.UploadDir, rel), true
}

// GaugeDeleteWeb: POST /gauges/{id}/delete – endgültig löschen, nur Bereichsadministrator.
func (h *Handler) GaugeDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || !h.gaugeCan(r, permGaugesAdmin, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		http.Redirect(w, r, "/gauges/"+id+"?fehler="+url.QueryEscape(plainErr(err)), http.StatusSeeOther)
		return
	}
	defer tx.Rollback(ctx)
	var number string
	var task *string
	if err = tx.QueryRow(ctx, `SELECT number, calib_task_id::text FROM gauges WHERE id = $1::uuid FOR UPDATE`, id).Scan(&number, &task); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/gauges/"+id+"?fehler="+url.QueryEscape(plainErr(err)), http.StatusSeeOther)
		return
	}
	if !h.gaugeCan(r, permGaugesAdmin, id) { // unter der Sperre noch einmal: die Abteilung kann sich geändert haben
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	var paths []string
	rows, qerr := tx.Query(ctx, `DELETE FROM attachments a WHERE a.ref_type = $1 AND a.ref_id IN
		(SELECT c.id FROM gauge_calibrations c WHERE c.gauge_id = $2::uuid) RETURNING a.filepath`, refGaugeCalibration, id)
	if qerr == nil {
		for rows.Next() {
			var fp string
			if rows.Scan(&fp) == nil {
				paths = append(paths, fp)
			}
		}
		rows.Close()
		qerr = rows.Err()
	}
	err = qerr
	if err == nil && task != nil { // die offene Kalibrieraufgabe schließen: es gibt nichts mehr zu kalibrieren
		_, err = tx.Exec(ctx, `UPDATE tasks SET status = 'closed', resolution = 'Das Messmittel wurde gelöscht.', resolved_at = NOW(), updated_at = NOW()
			WHERE id = $1::uuid AND status NOT IN ('resolved', 'closed')`, *task)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM gauges WHERE id = $1::uuid`, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("messmittel").Error().Err(err).Msg("messmittel löschen")
		http.Redirect(w, r, "/gauges/"+id+"?fehler="+url.QueryEscape(database.UserError(err).Error()), http.StatusSeeOther)
		return
	}
	for _, fp := range paths {
		if full, ok := gaugeFilePath(fp); ok {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				componentLog("messmittel").Error().Err(err).Str("pfad", fp).Msg("schein entfernen")
			}
			_ = os.Remove(filepath.Dir(full))
		}
	}
	http.Redirect(w, r, "/gauges?msg="+url.QueryEscape(number+" gelöscht"), http.StatusSeeOther)
}
