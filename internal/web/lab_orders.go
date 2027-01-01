package web

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/internal/modules/attachments"
	"pdh/pkg/database"
)

// Labor: Prüfauftrag anlegen, Detailseite, Kurzansicht, Bewerten und Freigeben, Löschen, Protokoll-Dateien.

// labCellView: ein Feld der Wertetabelle.
type labCellView struct {
	FeatureID, Kind, Value, Err string
	Input                       bool  // von Hand einzugeben
	Within                      *bool // innerhalb der Grenzen (Zahlenmerkmal) bzw. i.O.
	Gauge                       string
}

type labMatrixRow struct {
	Piece int
	Cells []labCellView
}

type labFile struct {
	ID, Name, At string
}

type labEvent struct{ When, Text, By string }

// LabDetailData: Seite eines Prüfauftrags und das Formular „Neuer Prüfauftrag“.
type LabDetailData struct {
	BaseData
	O                                          labOrderRec
	New                                        bool
	Tab, Msg, Err                              string
	Features                                   []lab.Feature
	Rows                                       []labMatrixRow
	Verdicts                                   []labVerdictView
	Result                                     string // Vorschlag des PDH: ok, nok oder leer (unvollständig)
	Missing                                    int
	Brief                                      *labBrief
	CanTest, CanRelease, CanDelete             bool
	MayEdit, MayPropose, MayEvaluate           bool
	MayApprove, MayReject, MayReopen, MayProto bool
	SameAsProposer                             bool
	MaySaveMap                                 bool // Spaltenzuordnung am Plan merken (lab.edit am Plan)
	Files                                      []labFile
	Events                                     []labEvent
	Import                                     *labImportView
	Plans                                      []partnerOption
	Today                                      string
	Form                                       url.Values
	GaugeMarks                                 map[string]string // Feature-ID → Messmittel-Nummer (eine Spalte je Merkmal)
	InfraPath                                  string
	Apply                                      bool            // Formular „Prüfung beantragen“ (lab_flow.go)
	Targets                                    []partnerOption // Auswahl „Probe anfordern bei“
	Flow                                       *labFlowView    // Karte „Ablauf“ (nur neuer Rahmen)
	Take                                       bool            // Werte aus Verbindungen übernehmen (lab_conn.go)
	TakeAgain, TakeAgainPiece                  string          // Rückfrage „Gleichen Wert nochmal übernehmen“ (Stück:Kennung)
}

// labBriefFor: Kurzansicht samt der erlaubten Aktionen für die angemeldete Person.
func (h *Handler) labBriefFor(r *http.Request, o labOrderRec) *labBrief {
	b := &labBrief{O: o, Lang: h.requestLang(r)}
	b.CanTest = h.labCan(r, permLabTest, o.ID)
	b.CanRelease = h.labCan(r, permLabRelease, o.ID)
	ctx := r.Context()
	feats, err := loadLabFeatures(ctx, h.db, "lab_order_features", "order_id", o.ID)
	if err != nil {
		return b
	}
	b.Features = len(feats)
	if vs, err := loadLabValues(ctx, h.db, o.ID, feats, o.Pieces); err == nil {
		out := lab.Evaluate(feats, o.Pieces, vs.Cells, o.EvalMode, o.MinCpk)
		b.Missing, b.Filled = out.Missing, vs.Count
	}
	return b
}

// LabBrief: GET /lab/{id}/brief – Kurzansicht (Fragment).
func (h *Handler) LabBrief(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabView, id) {
		http.NotFound(w, r)
		return
	}
	o, err := h.loadLabOrder(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b := h.baseData(r, "lab", "Prüfaufträge", "Labor")
	o.InfraPath = h.labShownPath(r, b.NewFrame, h.infraTreeFor(r), o.InfraID, b.Lang)
	br := h.labBriefFor(r, o)
	if b.NewFrame { // Kurzansicht unter der Zeile: Tasten im Menüband
		br.Frame = true
		b.Lab = h.labOrderFrame(r, b.Lang, "list", &o)
		br.Groups = labBriefGroups(&b)
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "lab-brief", br)
}

// labShownPath: der Anlagenpfad eines Auftrags oder Plans; im neuen Rahmen ohne die Namen fremder
// Anlagen, auch nicht als Vorfahr (lab_tree.go).
func (h *Handler) labShownPath(r *http.Request, newFrame bool, nodes []InfraNodeView, infra, lang string) string {
	if infra == "" {
		return ""
	}
	if !newFrame {
		return infraPathByID(nodes)[infra]
	}
	sight, err := h.labSight(r)
	if err != nil {
		sight = stockScope{}
	}
	return h.labPlacesFor(r.Context(), sight, nodes).shownPaths(lang)[infra]
}

// labPlanOptions: die Pläne, die die Person sehen und von Hand anlegen darf (aktiv).
func (h *Handler) labPlanOptions(r *http.Request) []partnerOption {
	return h.labPlanChoices(r, permLabView, "p.trig_manual")
}

// labPlanChoices: aktive Pläne in der Sicht von perm mit der Bedingung cond.
func (h *Handler) labPlanChoices(r *http.Request, perm, cond string) []partnerOption {
	sight, err := h.stockScopeFor(r, perm)
	if err != nil || sight.None() {
		return nil
	}
	rows, err := h.db.Query(r.Context(), `SELECT p.id::text, p.name FROM lab_plans p WHERE p.active AND `+cond+` AND `+labPlanVisibleSQL("p", 1)+` ORDER BY lower(p.name)`, sight.Arg())
	if err != nil {
		componentLog("labor").Warn().Err(err).Msg("pläne laden")
		return nil
	}
	defer rows.Close()
	var out []partnerOption
	for rows.Next() {
		var o partnerOption
		if rows.Scan(&o.Value, &o.Label) == nil {
			out = append(out, o)
		}
	}
	return out
}

// LabNewPage: GET /lab/new – Formular „Neuer Prüfauftrag“.
func (h *Handler) LabNewPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permLabTest) || h.db == nil {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d := LabDetailData{BaseData: h.baseData(r, "lab", "Neuer Prüfauftrag", "Labor"), New: true, Tab: "overview", Today: gaugeToday().Format("2006-01-02")}
	d.O = labOrderRec{Pieces: 1}
	d.Msg, d.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("fehler")
	d.Plans = h.labPlanOptions(r)
	if d.NewFrame {
		d.Targets = h.labTargetOptions(r.Context(), d.Lang)
	}
	if p := r.URL.Query().Get("plan"); isUUIDString(p) {
		d.O.PlanID = p
	}
	if a := r.URL.Query().Get("anlage"); d.NewFrame && isUUIDString(a) && h.canViewRec(r, "infrastructure", a) {
		d.O.InfraID, d.InfraPath = a, h.labShownPath(r, true, h.infraTreeFor(r), a, d.Lang)
	}
	if d.NewFrame {
		h.attachLabOrderDetail(r, &d.BaseData, "new", nil)
	}
	h.render(w, "lab_detail", d)
}

// LabCreateWeb: POST /lab – Prüfauftrag nach einem Plan anlegen; die Merkmale werden fest kopiert.
func (h *Handler) LabCreateWeb(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) {
		http.Redirect(w, r, "/lab/new?fehler="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	if !h.hasPerm(r, permLabTest) || h.db == nil {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		fail("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	in, msg := labOrderInput(r)
	// „Probe anfordern“ statt „Probe liegt vor“ (Auswahl nur im neuen Rahmen)
	ask := r.FormValue("sample_mode") == "ask"
	if msg == "" && ask {
		if t, ok := labTargetFrom(r.FormValue("sample")); !ok {
			msg = "Die gewählte Gruppe oder Abteilung gibt es nicht mehr"
		} else if !t.Empty() {
			in.Sample = &t
		}
	}
	if msg != "" {
		fail(msg)
		return
	}
	check, ok := h.labAskDue(w, r, &in)
	if !ok {
		return
	}
	uid := getUser(r).ID
	in.Status, in.Trig, in.UID = "in_test", "manual", uid
	if ask {
		in.Status = "requested"
	}
	id, number, msg, status := h.labCreate(r, in, permLabTest, "trig_manual", "Dieser Prüfplan ist nicht für das Anlegen von Hand freigegeben.", check)
	if status != 0 {
		http.Error(w, "Keine Berechtigung", status)
		return
	}
	if msg != "" {
		fail(msg)
		return
	}
	ctx := r.Context()
	var planName string
	_ = h.db.QueryRow(ctx, `SELECT plan_name FROM lab_orders WHERE id = $1::uuid`, id).Scan(&planName)
	h.addHistory(ctx, labOrderRef, id, "created", "", "", "", "Prüfauftrag "+number+" nach Plan „"+planName+"“ angelegt", uid)
	if ask {
		labBack(w, r, id, "", "Prüfauftrag "+number+" angelegt. Probe angefordert"+h.labSendNotices(id).Ask(), "")
		return
	}
	http.Redirect(w, r, "/lab/"+id+"?tab=values&msg="+url.QueryEscape("Prüfauftrag "+number+" angelegt"), http.StatusSeeOther)
}

// labDetailData lädt alles für die Detailseite; ok = false: nicht gefunden.
func (h *Handler) labDetailData(r *http.Request, id, tab string) (LabDetailData, bool) {
	ctx, q := r.Context(), r.URL.Query()
	o, err := h.loadLabOrder(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("labor").Error().Err(err).Msg("prüfauftrag laden")
		}
		return LabDetailData{}, false
	}
	nodes := h.infraTreeFor(r)
	bd := h.baseData(r, "lab", o.Number+" · "+o.Title, "Labor")
	o.InfraPath = h.labShownPath(r, bd.NewFrame, nodes, o.InfraID, bd.Lang)
	d := LabDetailData{BaseData: bd, O: o, Tab: tab, Msg: q.Get("msg"), Err: q.Get("fehler"),
		Today: gaugeToday().Format("2006-01-02"), InfraPath: o.InfraPath}
	switch d.Tab {
	case "values", "import", "protocol", "history":
	default:
		d.Tab = "overview"
	}
	d.CanTest = h.labCan(r, permLabTest, id)
	d.CanRelease = h.labCan(r, permLabRelease, id)
	d.CanDelete = h.labCan(r, permLabAdmin, id)
	d.MayEdit = d.CanTest && labEditable(o.Status)
	d.MayPropose = d.CanTest && o.FourEyes && labEditable(o.Status)
	d.MayEvaluate = d.CanRelease && !o.FourEyes && labEditable(o.Status)
	uid := getUser(r).ID
	d.SameAsProposer = o.Status == "review" && (o.ProposedByID == uid || (o.CreatedByID != "" && o.CreatedByID == uid))
	d.MayApprove = d.CanRelease && o.Status == "review" && !d.SameAsProposer
	d.MayReject = d.MayApprove
	d.MayReopen = d.CanRelease && (o.Status == "done" || o.Status == "review")
	d.MayProto = d.CanRelease && o.Status == "done"
	if d.Tab == "import" && !d.MayEdit {
		d.Tab = "overview"
	}
	if d.Tab == "import" {
		d.MaySaveMap = h.labMayEditPlanOf(r, id)
	}
	feats, err := loadLabFeatures(ctx, h.db, "lab_order_features", "order_id", id)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("merkmale laden")
		d.Err = "Die Merkmale konnten nicht geladen werden."
		return d, true
	}
	d.Features = feats
	vs, err := loadLabValues(ctx, h.db, id, feats, o.Pieces)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("werte laden")
		d.Err = "Die Werte konnten nicht geladen werden."
		return d, true
	}
	out := lab.Evaluate(feats, o.Pieces, vs.Cells, o.EvalMode, o.MinCpk)
	d.Result, d.Missing = out.Result, out.Missing
	d.Verdicts = labVerdictViews(out)
	d.GaugeMarks = map[string]string{}
	for p := 0; p < o.Pieces; p++ {
		row := labMatrixRow{Piece: p + 1}
		for _, f := range feats {
			c := vs.Cells[f.Key][p]
			cv := labCellView{FeatureID: f.ID, Kind: f.Kind, Value: c.Raw, Err: c.Err, Input: f.Kind != lab.KindCalc, Gauge: vs.Gauge[f.Key][p]}
			cv.Value = labCellDisplay(f, c)
			switch {
			case c.Num != nil && f.Numeric():
				ok := lab.Within(*c.Num, f.Lower, f.Upper)
				cv.Within = &ok
			case c.OK != nil:
				cv.Within = c.OK
			}
			if cv.Gauge != "" && d.GaugeMarks[f.ID] == "" {
				d.GaugeMarks[f.ID] = cv.Gauge
			}
			row.Cells = append(row.Cells, cv)
		}
		d.Rows = append(d.Rows, row)
	}
	d.Brief = &labBrief{O: o, Lang: d.Lang, Frame: d.NewFrame, OnDetail: true, CanTest: d.CanTest, CanRelease: d.CanRelease, Missing: out.Missing, Features: len(feats), Filled: vs.Count}
	if d.NewFrame && d.Tab == "overview" {
		d.Flow = h.labFlowFor(r, d.Lang, id)
	}
	if d.NewFrame && d.MayEdit {
		for _, f := range feats {
			d.Take = d.Take || f.Source != ""
		}
		if p, again, ok := labTakePiece(q.Get("nochmal"), o.Pieces); ok && again != "" && d.Take {
			d.TakeAgain, d.TakeAgainPiece = q.Get("nochmal"), strconv.Itoa(p)
		}
	}
	if d.Tab == "protocol" || d.Tab == "overview" {
		d.Files = h.labFiles(ctx, id)
	}
	if d.Tab == "history" {
		d.Events = h.labEvents(r, id, h.labHiddenActions(r, id))
	}
	return d, true
}

// labFiles: die Protokolle eines Auftrags, neueste zuerst.
func (h *Handler) labFiles(ctx context.Context, id string) []labFile {
	rows, err := h.db.Query(ctx, `SELECT id::text, filename, created_at FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid ORDER BY created_at DESC`, refLabOrder, id)
	if err != nil {
		componentLog("labor").Warn().Err(err).Msg("protokolle laden")
		return nil
	}
	defer rows.Close()
	var out []labFile
	for rows.Next() {
		var f labFile
		var at time.Time
		if rows.Scan(&f.ID, &f.Name, &at) == nil {
			f.At = at.In(workLocation).Format("02.01.2006 15:04")
			out = append(out, f)
		}
	}
	return out
}

// labHiddenActions: Einträge des Verlaufs, die auf einen Vorgang hinweisen, den die Person nicht sehen darf.
func (h *Handler) labHiddenActions(r *http.Request, id string) []string {
	v := h.labFlowFor(r, "de", id)
	hide := []string{}
	if v == nil || !v.TicketSeen {
		hide = append(hide, "ticket")
	}
	return hide
}

// labEvents: der Verlauf ohne die Einträge hide. Einträge über eine andere Prüfung der Reihe („Nachprüfung angelegt“, früher mit
// Nummer; „Nachprüfung zu LA-… angelegt“) sieht nur, wer genau diese Prüfung sehen darf. Ohne Nummer gehören Eintrag und
// Nachprüfung über den gemeinsamen Zeitpunkt ihrer Transaktion zusammen; ist sie nicht (mehr) zu finden, entfällt der Eintrag.
func (h *Handler) labEvents(r *http.Request, id string, hide []string) []labEvent {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT rh.created_at, rh.message, COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
			(rh.action = 'recheck' OR (rh.action = 'created' AND rh.message LIKE 'Nachprüfung zu %')),
			COALESCE((SELECT x.id::text FROM lab_orders x WHERE rh.action IN ('recheck', 'created') AND CASE WHEN rh.message ~ 'LA-[0-9]+' THEN x.number = substring(rh.message FROM 'LA-[0-9]+')
				ELSE x.trig = 'recheck' AND x.created_at = rh.created_at AND `+labFamilySQL("o", "x")+` END LIMIT 1), '')
		FROM record_history rh JOIN lab_orders o ON o.id = rh.ref_id LEFT JOIN users u ON u.id = rh.created_by
		WHERE rh.ref_type = $1 AND rh.ref_id = $2::uuid AND rh.action <> ALL($3::text[]) ORDER BY rh.created_at DESC LIMIT 200`, labOrderRef, id, hide)
	if err != nil {
		componentLog("labor").Warn().Err(err).Msg("verlauf laden")
		return nil
	}
	type event struct {
		labEvent
		linked bool
		other  string
	}
	list, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (e event, err error) {
		var at time.Time
		err = x.Scan(&at, &e.Text, &e.By, &e.linked, &e.other)
		e.When = at.In(workLocation).Format("02.01.2006 15:04")
		return e, err
	})
	if err != nil {
		componentLog("labor").Warn().Err(err).Msg("verlauf laden")
		return nil
	}
	var out []labEvent
	for _, e := range list {
		if !e.linked || e.other != "" && h.labCan(r, permLabView, e.other) {
			out = append(out, e.labEvent)
		}
	}
	return out
}

// LabOrderPage: GET /lab/{id} – ein Prüfauftrag.
func (h *Handler) LabOrderPage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	if !h.labCan(r, permLabView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d, ok := h.labDetailData(r, id, r.URL.Query().Get("tab"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if d.NewFrame {
		h.attachLabOrderDetail(r, &d.BaseData, "detail", &d.O)
	}
	h.render(w, "lab_detail", d)
}

// ── Bewerten, Freigeben, Zurückweisen, Wieder öffnen ──

// labTx: Auftrag sperren und Zustand lesen; leere Meldung = weiter.
type labLocked struct {
	Status, Result, ProposedResult, ProposedBy string
	CreatedBy, ProposedRev                     string // ProposedRev: Zeitpunkt des Vorschlags (µs), bindet die Freigabe an diese Fassung
	FourEyes                                   bool
	Pieces                                     int
	EvalMode                                   string
	MinCpk                                     float64
}

// labRev: Fassung eines Vorschlags (Zeitpunkt in µs); leer ohne Vorschlag.
func labRev(t *time.Time) string {
	if t == nil {
		return ""
	}
	return strconv.FormatInt(t.UnixMicro(), 10)
}

func labLock(ctx context.Context, tx pgx.Tx, id string) (labLocked, error) {
	var l labLocked
	var at *time.Time
	err := tx.QueryRow(ctx, `SELECT status, COALESCE(result, ''), COALESCE(proposed_result, ''), COALESCE(proposed_by::text, ''), COALESCE(created_by::text, ''),
			proposed_at, four_eyes, pieces, eval_mode, min_cpk
		FROM lab_orders WHERE id = $1::uuid FOR UPDATE`, id).Scan(&l.Status, &l.Result, &l.ProposedResult, &l.ProposedBy, &l.CreatedBy, &at, &l.FourEyes, &l.Pieces, &l.EvalMode, &l.MinCpk)
	l.ProposedRev = labRev(at)
	return l, err
}

// labDecide führt eine der Bewertungs-Aktionen unter der Sperre aus. step: propose, evaluate, approve, reject, reopen.
func (h *Handler) labDecide(w http.ResponseWriter, r *http.Request, step string) {
	id := chi.URLParam(r, "id")
	perm := permLabRelease
	if step == "propose" {
		perm = permLabTest
	}
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, perm, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		labBack(w, r, id, "", "", "Die Eingabe konnte nicht gelesen werden.")
		return
	}
	ctx := r.Context()
	uid := getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		labBack(w, r, id, "", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	l, err := labLock(ctx, tx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		labBack(w, r, id, "", "", plainErr(err))
		return
	}
	if !h.labCan(r, perm, id) { // unter der Sperre noch einmal
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	outcome := func() (lab.Outcome, error) {
		feats, err := loadLabFeatures(ctx, tx, "lab_order_features", "order_id", id)
		if err != nil {
			return lab.Outcome{}, err
		}
		vs, err := loadLabValues(ctx, tx, id, feats, l.Pieces)
		if err != nil {
			return lab.Outcome{}, err
		}
		return lab.Evaluate(feats, l.Pieces, vs.Cells, l.EvalMode, l.MinCpk), nil
	}
	refuse := func(msg string) { labBack(w, r, id, "", "", msg) }
	var msg, history, next, nextNumber string
	nok := false
	switch step {
	case "propose", "evaluate":
		switch {
		case !labEditable(l.Status):
			refuse("Der Auftrag ist nicht in Prüfung.")
			return
		case step == "propose" && !l.FourEyes:
			refuse("Dieser Prüfplan hat keine Vier-Augen-Freigabe – bewerten geht direkt.")
			return
		case step == "evaluate" && l.FourEyes:
			refuse("Dieser Prüfplan verlangt die Vier-Augen-Freigabe: erst die Bewertung vorschlagen, dann gibt eine andere Person frei.")
			return
		}
		out, err := outcome()
		if err != nil {
			refuse(plainErr(err))
			return
		}
		if out.Result == "" {
			refuse(fmt.Sprintf("Es fehlen noch %d Werte – erst alle Werte erfassen.", out.Missing))
			return
		}
		if step == "propose" {
			_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'review', proposed_result = $2, proposed_by = NULLIF($3,'')::uuid, proposed_at = NOW(),
				reject_reason = '', updated_at = NOW(), updated_by = NULLIF($3,'')::uuid WHERE id = $1::uuid`, id, out.Result, uid)
			msg, history = "Bewertung vorgeschlagen – jetzt muss eine andere Person freigeben", "Bewertung "+labResultLabels[out.Result]+" zur Freigabe vorgeschlagen"
		} else {
			_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'done', result = $2, evaluated_by = NULLIF($3,'')::uuid, evaluated_at = NOW(),
				updated_at = NOW(), updated_by = NULLIF($3,'')::uuid WHERE id = $1::uuid`, id, out.Result, uid)
			msg, history = "Bewertet: "+labResultLabels[out.Result], "Bewertet: "+labResultLabels[out.Result]
			nok = out.Result == "nok"
		}
		if err != nil {
			refuse(plainErr(err))
			return
		}
	case "approve", "reject":
		switch {
		case l.Status != "review":
			refuse("Der Auftrag wartet nicht auf eine Freigabe.")
			return
		case l.ProposedBy == uid:
			refuse("Eine andere Person muss freigeben – du hast die Bewertung selbst vorgeschlagen.")
			return
		case l.CreatedBy != "" && l.CreatedBy == uid:
			refuse("Eine andere Person muss freigeben – du hast den Prüfauftrag selbst angelegt.")
			return
		case r.PostFormValue("rev") == "" || r.PostFormValue("rev") != l.ProposedRev:
			http.Error(w, "Der Vorschlag hat sich geändert, bitte die Seite neu laden und noch einmal prüfen.", http.StatusConflict)
			return
		}
		if step == "approve" {
			_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'done', result = proposed_result, evaluated_by = NULLIF($2,'')::uuid, evaluated_at = NOW(),
				updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, uid)
			msg, history = "Freigegeben: "+labResultLabels[l.ProposedResult], "Freigegeben: "+labResultLabels[l.ProposedResult]
			nok = l.ProposedResult == "nok"
		} else {
			reason := strings.TrimSpace(r.PostFormValue("reason"))
			if reason == "" || len([]rune(reason)) > 1000 {
				refuse("Bitte einen Grund für die Zurückweisung angeben (höchstens 1000 Zeichen).")
				return
			}
			_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'in_test', result = NULL, proposed_result = NULL, proposed_by = NULL, proposed_at = NULL,
				reject_reason = $2, updated_at = NOW(), updated_by = NULLIF($3,'')::uuid WHERE id = $1::uuid`, id, reason, uid)
			msg, history = "Zurückgewiesen – der Auftrag ist wieder in Prüfung", "Freigabe zurückgewiesen: "+reason
		}
		if err != nil {
			refuse(plainErr(err))
			return
		}
	case "reopen":
		if l.Status != "done" && l.Status != "review" {
			refuse("Nur ein bewerteter Auftrag lässt sich wieder öffnen.")
			return
		}
		if _, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'in_test', result = NULL, proposed_result = NULL, proposed_by = NULL, proposed_at = NULL,
			evaluated_by = NULL, evaluated_at = NULL, warn_settled = false, updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, uid); err != nil {
			refuse(plainErr(err))
			return
		}
		msg, history = "Wieder geöffnet – Werte können geändert werden", "Wieder geöffnet (bisherige Protokolle bleiben am Auftrag)"
	}
	if nok { // Nachprüfung in derselben Transaktion, ohne Anleger (Vier-Augen zählt sonst gegen die prüfende Person)
		var f labFlowRec
		if f, err = loadLabFlow(ctx, tx, id); err == nil && f.OnRecheck {
			next, nextNumber, _, err = labRecheckTx(ctx, tx, id, "", uid)
		}
		if err == nil && f.OnNotify {
			err = labNoticeAdd(ctx, tx, id, "nok", uid)
		}
		if err != nil {
			refuse(plainErr(err))
			return
		}
		if next != "" {
			msg += ". Nachprüfung " + nextNumber + " angelegt"
		}
	}
	if err = tx.Commit(ctx); err != nil {
		refuse(plainErr(err))
		return
	}
	h.addHistory(ctx, labOrderRef, id, step, "", "", "", history, uid)
	if nok {
		h.labSendNotices(id)
		if next != "" {
			h.labSendNotices(next)
		}
	}
	labBack(w, r, id, "", msg, "")
}

func (h *Handler) LabProposeWeb(w http.ResponseWriter, r *http.Request) { h.labDecide(w, r, "propose") }
func (h *Handler) LabEvaluateWeb(w http.ResponseWriter, r *http.Request) {
	h.labDecide(w, r, "evaluate")
}
func (h *Handler) LabApproveWeb(w http.ResponseWriter, r *http.Request) { h.labDecide(w, r, "approve") }
func (h *Handler) LabRejectWeb(w http.ResponseWriter, r *http.Request)  { h.labDecide(w, r, "reject") }
func (h *Handler) LabReopenWeb(w http.ResponseWriter, r *http.Request)  { h.labDecide(w, r, "reopen") }

// ── Dateien und Löschen ──

// labFilePath: Pfad einer Datei unter uploads/lab_order – nie außerhalb.
func labFilePath(fp string) (string, bool) {
	rel := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(fp, `\`, "/")))
	if !filepath.IsLocal(rel) || strings.Split(filepath.ToSlash(rel), "/")[0] != refLabOrder {
		return "", false
	}
	return filepath.Join(attachments.UploadDir, rel), true
}

// LabFileWeb: GET /lab/{id}/files/{aid} – ein Protokoll, nur mit lab.view für diesen Auftrag.
func (h *Handler) LabFileWeb(w http.ResponseWriter, r *http.Request) {
	id, aid := chi.URLParam(r, "id"), chi.URLParam(r, "aid")
	if !bareUUIDRe.MatchString(id) || !bareUUIDRe.MatchString(aid) || h.db == nil || !h.labCan(r, permLabView, id) {
		http.NotFound(w, r)
		return
	}
	var name, fp string
	err := h.db.QueryRow(r.Context(), `SELECT filename, filepath FROM attachments WHERE id = $1::uuid AND ref_type = $2 AND ref_id = $3::uuid`,
		aid, refLabOrder, id).Scan(&name, &fp)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("labor").Error().Err(err).Msg("protokoll lesen")
		}
		http.NotFound(w, r)
		return
	}
	full, ok := labFilePath(fp)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", obligationDisposition(name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, name, time.Time{}, f)
}

// LabDeleteWeb: POST /lab/{id}/delete – endgültig löschen, nur Bereichsadministrator.
func (h *Handler) LabDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabAdmin, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		labBack(w, r, id, "", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	// erst die Nachprüfungen, dann der Auftrag (Reihenfolge wie labRecheckTx)
	if _, err = tx.Exec(ctx, `SELECT 1 FROM lab_orders WHERE origin_order_id = $1::uuid ORDER BY id FOR UPDATE`, id); err != nil {
		labBack(w, r, id, "", "", plainErr(err))
		return
	}
	var number string
	if err = tx.QueryRow(ctx, `SELECT number FROM lab_orders WHERE id = $1::uuid FOR UPDATE`, id).Scan(&number); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		labBack(w, r, id, "", "", plainErr(err))
		return
	}
	if !h.labCan(r, permLabAdmin, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	var paths []string
	rows, qerr := tx.Query(ctx, `DELETE FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid RETURNING filepath`, refLabOrder, id)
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
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid`, labOrderRef, id)
	}
	if err == nil {
		err = labBeforeDelete(ctx, tx, id)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM lab_orders WHERE id = $1::uuid`, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("prüfauftrag löschen")
		http.Redirect(w, r, "/lab/"+id+"?fehler="+url.QueryEscape(database.UserError(err).Error()), http.StatusSeeOther)
		return
	}
	for _, fp := range paths {
		if full, ok := labFilePath(fp); ok {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				componentLog("labor").Error().Err(err).Str("pfad", fp).Msg("protokoll entfernen")
			}
			_ = os.Remove(filepath.Dir(full))
		}
	}
	http.Redirect(w, r, "/lab?msg="+url.QueryEscape("Prüfauftrag "+number+" gelöscht"), http.StatusSeeOther)
}

// CellClass: Farbklasse eines Feldes der Wertetabelle.
func (c labCellView) CellClass() string {
	switch {
	case c.Err != "":
		return "lab-err"
	case c.Within == nil:
		return ""
	case *c.Within:
		return "lab-ok"
	}
	return "lab-bad"
}
