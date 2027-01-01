package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/lab"
)

// Labor Teil 2 (0.82.537): der Weg eines Auftrags bis zur Prüfung – Antrag der Produktion, Annahme oder
// Ablehnung im Labor, Anforderung der Probe und „Probe geliefert“ – samt den Nachrichten dazu. Weitere Teile:
//
//	lab_trigger.go  Aufträge von selbst (Intervall, nach Rüsten, Wartung, Störung, Anlauf)
//	lab_nok.go      Folgen bei n.i.O. (Nachprüfung, Warnhinweis, Ticket, Nachricht), Reiter an der Anlage
//	lab_conn.go     Werte aus Verbindungen übernehmen
//
// Nachrichten gehen erst nach dem Commit hinaus und nur an Personen, die den Auftrag sehen dürfen.

var (
	errLabNoPlan     = errors.New("Den Prüfplan gibt es nicht oder er ist abgeschaltet")
	errLabNoFeatures = errors.New("Der Prüfplan hat noch keine Merkmale")
)

// labTarget: wer die Probe bringt – eine Gruppe oder eine Abteilung (leer = niemand festgelegt).
type labTarget struct{ Group, Dept string }

func (t labTarget) Empty() bool { return t.Group == "" && t.Dept == "" }

// Value: Wert des Auswahlfelds („g:<id>“, „d:<id>“).
func (t labTarget) Value() string {
	switch {
	case t.Group != "":
		return "g:" + t.Group
	case t.Dept != "":
		return "d:" + t.Dept
	}
	return ""
}

func labTargetFrom(v string) (labTarget, bool) {
	v = strings.TrimSpace(v)
	kind, id, _ := strings.Cut(v, ":")
	switch {
	case v == "":
		return labTarget{}, true
	case !bareUUIDRe.MatchString(id):
		return labTarget{}, false
	case kind == "g":
		return labTarget{Group: id}, true
	case kind == "d":
		return labTarget{Dept: id}, true
	}
	return labTarget{}, false
}

// labTargetExists: gibt es die Gruppe bzw. Abteilung (noch)?
func labTargetExists(ctx context.Context, q rowQuerier, t labTarget) bool {
	ok := t.Empty()
	if !ok {
		_ = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_groups WHERE active AND id::text = $1) OR EXISTS (SELECT 1 FROM departments WHERE active AND id::text = $2)`,
			t.Group, t.Dept).Scan(&ok)
	}
	return ok
}

// labTargetOptions: Auswahl „Probe anfordern bei“.
func (h *Handler) labTargetOptions(ctx context.Context, lang string) []partnerOption {
	out := h.simpleOptions(ctx, `SELECT 'g:' || id::text, name FROM user_groups WHERE active ORDER BY lower(name), id`)
	for i := range out {
		out[i].Label = fmt.Sprintf(tr(lang, "Gruppe %s"), out[i].Label)
	}
	depts := h.simpleOptions(ctx, `SELECT 'd:' || id::text, name FROM departments WHERE active ORDER BY lower(name), id`)
	for i := range depts {
		depts[i].Label = fmt.Sprintf(tr(lang, "Abteilung %s"), depts[i].Label)
	}
	return append(out, depts...)
}

// labTargetName: Anzeige einer Gruppe oder Abteilung.
func (h *Handler) labTargetName(ctx context.Context, lang string, t labTarget) string {
	if t.Empty() || h.db == nil {
		return ""
	}
	sql, id, label := `SELECT name FROM user_groups WHERE id = $1::uuid`, t.Group, "Gruppe %s"
	if t.Group == "" {
		sql, id, label = `SELECT name FROM departments WHERE id = $1::uuid`, t.Dept, "Abteilung %s"
	}
	var name string
	if h.db.QueryRow(ctx, sql, id).Scan(&name) != nil {
		return ""
	}
	return fmt.Sprintf(tr(lang, label), name)
}

// labTargetMembers: aktive Personen einer Gruppe bzw. einer Abteilung samt Unterabteilungen.
func labTargetMembers(ctx context.Context, q labQuerier, t labTarget) ([]string, error) {
	if t.Empty() {
		return nil, nil
	}
	rows, err := q.Query(ctx, `WITH RECURSIVE sub AS (SELECT id, 0 AS depth FROM departments WHERE id::text = $2
			UNION ALL SELECT d.id, s.depth + 1 FROM departments d JOIN sub s ON d.parent_id = s.id WHERE s.depth < 50)
		SELECT u.id::text FROM users u WHERE u.active AND NOT u.is_bot AND (u.department_id IN (SELECT id FROM sub)
			OR u.id IN (SELECT m.user_id FROM user_group_members m JOIN user_groups g ON g.id = m.group_id WHERE g.active AND g.id::text = $1))
		ORDER BY u.id`, t.Group, t.Dept)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// labFlowRec: was ein Auftrag über seinen Ablauf weiß.
type labFlowRec struct {
	Trig, Reason             string
	Sample                   labTarget
	LabGroup                 string
	AppliedBy                string // Antragsteller
	InfraID, Number, Title   string
	Status                   string
	Origin, OriginNumber     string // Ursprungsauftrag einer Nachprüfung
	Ticket, TicketNumber     string
	OnTicket, OnWarn         bool
	OnRecheck, OnNotify      bool
	DeliveredAt, EvaluatedAt *time.Time
}

func loadLabFlow(ctx context.Context, q rowQuerier, id string) (labFlowRec, error) {
	var f labFlowRec
	var ticketNo *int
	err := q.QueryRow(ctx, `SELECT o.trig, o.trig_reason, COALESCE(o.sample_group_id::text,''), COALESCE(o.sample_department_id::text,''), COALESCE(o.lab_group_id::text,''),
			COALESCE(o.applied_by::text,''), COALESCE(o.infrastructure_id::text,''), o.number, o.title, o.status,
			COALESCE(o.origin_order_id::text,''), COALESCE(oo.number,''), COALESCE(o.ticket_id::text,''), t.number,
			o.on_nok_ticket, o.on_nok_warn, o.on_nok_recheck, o.on_nok_notify, o.delivered_at, o.evaluated_at
		FROM lab_orders o LEFT JOIN lab_orders oo ON oo.id = o.origin_order_id LEFT JOIN tickets t ON t.id = o.ticket_id WHERE o.id = $1::uuid`, id).
		Scan(&f.Trig, &f.Reason, &f.Sample.Group, &f.Sample.Dept, &f.LabGroup, &f.AppliedBy, &f.InfraID, &f.Number, &f.Title, &f.Status,
			&f.Origin, &f.OriginNumber, &f.Ticket, &ticketNo, &f.OnTicket, &f.OnWarn, &f.OnRecheck, &f.OnNotify, &f.DeliveredAt, &f.EvaluatedAt)
	if ticketNo != nil {
		f.TicketNumber = vorgNr("ticket", *ticketNo)
	}
	return f, err
}

// labTrigLabels: Anlass eines Auftrags.
var labTrigLabels = map[string]string{
	"manual": "Von Hand", "request": "Antrag", "interval": "Intervall", "setup": "Nach Rüsten", "maint": "Nach Wartung",
	"fault": "Nach Störung", "start": "Nach Stillstand (Anlauf)", "recheck": "Nachprüfung",
}

// ── Anlegen ──────────────────────────────────────────────

// labNew: ein neuer Auftrag nach einem Plan.
type labNew struct {
	PlanID, Infra, Title, Charge string
	Pieces                       int
	Due                          *time.Time
	Status, Trig, Reason         string
	UID                          string     // legt an ("" = das PDH selbst)
	Applied                      string     // Antragsteller
	Sample                       *labTarget // nil = wie am Plan
}

// labInsertOrder legt den Auftrag samt fester Kopie der Merkmale und Folgen an. Der Aufrufer hält den Plan gesperrt.
// Abteilung: die der Anlage, sonst die des Plans (Trigger in Migration 273) – nie die des Anlegers.
func labInsertOrder(ctx context.Context, tx pgx.Tx, in labNew) (id, number string, err error) {
	set, target := false, labTarget{}
	if in.Sample != nil {
		set, target = true, *in.Sample
	}
	err = tx.QueryRow(ctx, `INSERT INTO lab_orders (plan_id, plan_name, title, infrastructure_id, pieces, charge, due_on, four_eyes, eval_mode, min_cpk,
			drive_id, drive_subfolder, created_by, updated_by, status, trig, trig_reason, applied_by, sample_group_id, sample_department_id, lab_group_id,
			on_nok_ticket, on_nok_warn, on_nok_recheck, on_nok_notify)
		SELECT p.id, p.name, CASE WHEN $2::text = '' THEN p.name ELSE $2::text END, $3::uuid, $4, $5, $6, p.four_eyes, p.eval_mode, p.min_cpk,
			p.drive_id, p.drive_subfolder, NULLIF($7::text,'')::uuid, NULLIF($7::text,'')::uuid, $8, $9, $10, NULLIF($11::text,'')::uuid,
			CASE WHEN $12::bool THEN NULLIF($13::text,'')::uuid ELSE p.sample_group_id END,
			CASE WHEN $12::bool THEN NULLIF($14::text,'')::uuid ELSE p.sample_department_id END, p.lab_group_id,
			p.on_nok_ticket, p.on_nok_warn, p.on_nok_recheck, p.on_nok_notify
		FROM lab_plans p WHERE p.id = $1::uuid AND p.active RETURNING id::text, number`,
		in.PlanID, in.Title, in.Infra, in.Pieces, in.Charge, in.Due, in.UID, in.Status, in.Trig, in.Reason, in.Applied,
		set, target.Group, target.Dept).Scan(&id, &number)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", errLabNoPlan
	}
	if err != nil {
		return "", "", err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO lab_order_features (order_id, position, key, name, kind, unit, nominal, lower_limit, upper_limit, decimals, formula, gauge_required, eval_mode, source_mapping_id)
		SELECT $1::uuid, position, key, name, kind, unit, nominal, lower_limit, upper_limit, decimals, formula, gauge_required, eval_mode, source_mapping_id
		FROM lab_plan_features WHERE plan_id = $2::uuid`, id, in.PlanID)
	if err == nil && tag.RowsAffected() == 0 {
		err = errLabNoFeatures
	}
	return id, number, err
}

// labOrderInput: die gemeinsamen Felder von „Neuer Prüfauftrag“ und „Prüfung beantragen“.
func labOrderInput(r *http.Request) (labNew, string) {
	in := labNew{PlanID: strings.TrimSpace(r.FormValue("plan_id")), Infra: strings.TrimSpace(r.FormValue("infrastructure_id")),
		Title: strings.TrimSpace(r.FormValue("title")), Charge: strings.TrimSpace(r.FormValue("charge")), Pieces: 1}
	switch {
	case !isUUIDString(in.PlanID):
		return in, "Bitte einen Prüfplan wählen"
	case in.Infra != "" && !isUUIDString(in.Infra):
		return in, "Ungültige Anlage"
	case len([]rune(in.Title)) > 200 || len([]rune(in.Charge)) > 120:
		return in, "Ein Text ist zu lang"
	}
	if v := strings.TrimSpace(r.FormValue("pieces")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > lab.MaxPieces {
			return in, fmt.Sprintf("Die Anzahl der Stücke muss zwischen 1 und %d liegen", lab.MaxPieces)
		}
		in.Pieces = n
	}
	due, err := parseISODate(r.FormValue("due_on"))
	if err != nil {
		return in, "Die Fälligkeit ist ungültig"
	}
	in.Due = due
	return in, ""
}

// labAskDue: von Hand gewählte Fälligkeit an einem freien Tag – Rückfrage wie überall. ok = false: schon beantwortet.
func (h *Handler) labAskDue(w http.ResponseWriter, r *http.Request, in *labNew) (duedate.HandResult, bool) {
	if in.Due == nil {
		return duedate.HandResult{}, true
	}
	day, res, ok := h.askISO(w, r, duedate.HandInput{RefType: duedate.LabOrder}, in.Due.Format(dayISO))
	if !ok {
		return res, false
	}
	if d, err := parseISODate(day); err == nil {
		in.Due = d
	}
	return res, true
}

// LabApplyPage: GET /lab/apply – „Prüfung beantragen“ (lab.request).
func (h *Handler) LabApplyPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permLabRequest) || h.db == nil {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d := LabDetailData{BaseData: h.baseData(r, "lab-apply", "Prüfung beantragen", "Labor"), New: true, Apply: true, Tab: "overview", Today: gaugeToday().Format(dayISO)}
	d.Msg, d.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("fehler")
	d.Plans = h.labPlanChoices(r, permLabRequest, "p.trig_request")
	if p := r.URL.Query().Get("plan"); isUUIDString(p) {
		d.O.PlanID = p
	}
	if a := r.URL.Query().Get("anlage"); isUUIDString(a) && h.canViewRec(r, "infrastructure", a) {
		d.O.InfraID, d.InfraPath = a, h.labShownPath(r, true, h.infraTreeFor(r), a, d.Lang)
	}
	if d.NewFrame {
		var items []ribbonItem
		if h.hasPerm(r, permLabView) {
			items = append(items, ribbonItem{Key: "lab-list", Label: tr(d.Lang, "Prüfaufträge"), Icon: "ti-flask", Href: "/lab"})
		}
		attachAreaBand(&d.BaseData, "lab-apply", tplAktion, areaStd{None: true}, ribbonGroup{Label: tr(d.Lang, "Labor"), Items: items})
	}
	h.render(w, "lab_detail", d)
}

// LabApplyWeb: POST /lab/apply – Antrag stellen; das Labor nimmt ihn an oder lehnt ihn ab.
func (h *Handler) LabApplyWeb(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) {
		http.Redirect(w, r, "/lab/apply?fehler="+url.QueryEscape(msg), http.StatusSeeOther)
	}
	if !h.hasPerm(r, permLabRequest) || h.db == nil {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		fail("Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.")
		return
	}
	in, msg := labOrderInput(r)
	note := strings.TrimSpace(r.FormValue("note"))
	if msg == "" && len([]rune(note)) > 1000 {
		msg = "Der Grund ist zu lang (höchstens 1000 Zeichen)"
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
	in.Status, in.Trig, in.Reason, in.UID, in.Applied = "applied", "request", note, uid, uid
	id, number, msg, status := h.labCreate(r, in, permLabRequest, "trig_request", "Nach diesem Prüfplan lassen sich keine Prüfungen beantragen.", check)
	if status != 0 {
		http.Error(w, "Keine Berechtigung", status)
		return
	}
	if msg != "" {
		fail(msg)
		return
	}
	ctx := r.Context()
	h.addHistory(ctx, labOrderRef, id, "applied", "", "", "", "Prüfung beantragt"+labColon(note), uid)
	f, err := loadLabFlow(ctx, h.db, id)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("antrag melden")
	}
	n := h.labNotify(ctx, id, f.InfraID, labTarget{Group: f.LabGroup}, nil, uid, "Prüfung beantragt: "+joinSub(number, f.Title)+labLine(note)+"\nBitte im Labor annehmen oder ablehnen.")
	text := "Antrag " + number + " gestellt"
	if n == 0 {
		text += ". Am Prüfplan ist keine Laborgruppe erreichbar – bitte dem Labor selbst Bescheid geben"
	}
	target := "/lab/" + id + "?msg="
	if !h.labCan(r, permLabView, id) { // beantragen darf auch, wer die Aufträge nicht sieht
		target = "/lab/apply?msg="
	}
	http.Redirect(w, r, target+url.QueryEscape(text), http.StatusSeeOther)
}

func labColon(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

func labLine(s string) string {
	if s == "" {
		return ""
	}
	return "\n" + s
}

// labCreate: Plan sperren, Rechte unter der Sperre prüfen, Auftrag anlegen. perm gilt am Plan und an der Anlage;
// flag ist der Auslöser, der am Plan eingeschaltet sein muss. msg = Ablehnung, status ≠ 0 = HTTP-Fehler.
func (h *Handler) labCreate(r *http.Request, in labNew, perm, flag, flagWhy string, check duedate.HandResult) (id, number, msg string, status int) {
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", "", plainErr(err), 0
	}
	defer tx.Rollback(ctx)
	// Änderungen am Plan (Abteilung, Anlage, Abschalten) warten, bis der Auftrag angelegt ist.
	var planInfra string
	var active, allowed bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, ''), active, CASE WHEN $2::text = 'trig_request' THEN trig_request ELSE trig_manual END
		FROM lab_plans WHERE id = $1::uuid FOR SHARE`, in.PlanID, flag).Scan(&planInfra, &active, &allowed); err != nil || !active {
		return "", "", errLabNoPlan.Error(), 0
	}
	planPerm := permLabView
	if perm == permLabRequest {
		planPerm = permLabRequest
	}
	if !h.hasPermRec(r, planPerm, labPlanRef, in.PlanID) {
		return "", "", "", http.StatusForbidden
	}
	if !allowed {
		return "", "", flagWhy, 0
	}
	if in.Infra == "" {
		in.Infra = planInfra
	}
	if in.Infra == "" {
		return "", "", "Bitte die Anlage wählen, an der geprüft wird", 0
	}
	if !h.hasPermRec(r, perm, "infrastructure", in.Infra) { // das Recht gilt auch für die Anlage (Abteilung)
		return "", "", "Dafür fehlt dir das Recht in der Abteilung dieser Anlage.", 0
	}
	if in.Sample != nil && !labTargetExists(ctx, tx, *in.Sample) {
		return "", "", "Die gewählte Gruppe oder Abteilung gibt es nicht mehr", 0
	}
	if id, number, err = labInsertOrder(ctx, tx, in); err == nil && in.Due != nil {
		err = rememberDay(ctx, tx, duedate.LabOrder, id, check, in.UID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		if errors.Is(err, errLabNoPlan) || errors.Is(err, errLabNoFeatures) {
			return "", "", err.Error(), 0
		}
		componentLog("labor").Error().Err(err).Msg("prüfauftrag anlegen")
		return "", "", plainErr(err), 0
	}
	return id, number, "", 0
}

// ── Nachrichten ──────────────────────────────────────────

// labNotify schickt text (samt Anlage und Verweis) an die Mitglieder von to und an extra – nur an Personen, die den
// Auftrag sehen dürfen, nie an except. Den Namen der Anlage bekommt nur, wer die Anlage sieht. Zahl der Empfänger.
func (h *Handler) labNotify(ctx context.Context, orderID, infraID string, to labTarget, extra []string, except, text string) int {
	ids, err := labTargetMembers(ctx, h.db, to)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("empfänger laden")
	}
	infra := ""
	if infraID != "" {
		_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, infraID).Scan(&infra)
	}
	n := 0
	for _, uid := range uniqueStrings(append(slices.Clone(ids), extra...)) {
		if uid == "" || uid == except {
			continue
		}
		r, ok := h.toolingAsUser(ctx, uid)
		if !ok || !h.labCan(r, permLabView, orderID) {
			continue
		}
		body := text
		if infra != "" && h.canViewRec(r, "infrastructure", infraID) {
			body += "\nAnlage: " + infra
		}
		h.systemNotify(ctx, []string{uid}, body+"\n/lab/"+orderID)
		n++
	}
	return n
}

// labAskSample: die Probe ist angefordert – Nachricht an die Zuständigen und Eintrag im Verlauf. Zurück: Zusatz für
// die Meldung auf der Seite.
func (h *Handler) labAskSample(ctx context.Context, id, uid string) string {
	f, err := loadLabFlow(ctx, h.db, id)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("probe anfordern")
		return ""
	}
	to := f.Sample
	name := h.labTargetName(ctx, "de", to)
	if to.Empty() { // niemand festgelegt: wenigstens das Labor weiß davon
		to = labTarget{Group: f.LabGroup}
	}
	n := h.labNotify(ctx, id, f.InfraID, to, nil, uid, "Probe angefordert: "+joinSub(f.Number, f.Title)+labLine(f.Reason)+
		"\nBitte die Probe ins Labor bringen und im Auftrag „Probe geliefert“ melden.")
	hist := "Probe angefordert"
	if name != "" {
		hist += " bei " + name
	}
	h.addHistory(ctx, labOrderRef, id, "requested", "", "", "", fmt.Sprintf("%s (%d Personen benachrichtigt)", hist, n), uid)
	switch {
	case f.Sample.Empty():
		return " – es ist niemand festgelegt, der die Probe bringt. Bitte selbst Bescheid geben"
	case n == 0:
		return " – niemand aus „" + name + "“ kann den Auftrag sehen, es ging keine Nachricht hinaus"
	}
	return fmt.Sprintf(" bei %s (%d Personen benachrichtigt)", name, n)
}

// ── Annehmen, Ablehnen, Probe geliefert ─────────────────

// labMayDeliver: „Probe geliefert“ melden – wer prüft, oder wer beantragen darf und zu den Angesprochenen gehört
// (ohne Angesprochene jede Person mit lab.request am Auftrag).
func (h *Handler) labMayDeliver(r *http.Request, id string, t labTarget) bool {
	if h.labCan(r, permLabTest, id) {
		return true
	}
	if !h.labCan(r, permLabRequest, id) || !h.labCan(r, permLabView, id) {
		return false
	}
	if t.Empty() {
		return true
	}
	ids, err := labTargetMembers(r.Context(), h.db, t)
	return err == nil && slices.Contains(ids, getUser(r).ID)
}

// labStep: ein Schritt des Ablaufs unter der Sperre. step: accept, decline, deliver.
func (h *Handler) labStep(w http.ResponseWriter, r *http.Request, step string) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil {
		http.NotFound(w, r)
		return
	}
	may := func(t labTarget) bool {
		if step == "deliver" {
			return h.labMayDeliver(r, id, t)
		}
		return h.labCan(r, permLabTest, id)
	}
	if !h.labCan(r, permLabView, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	refuse := func(msg string) { labBack(w, r, id, "", "", msg) }
	if err := r.ParseForm(); err != nil {
		refuse("Die Eingabe konnte nicht gelesen werden.")
		return
	}
	ctx, uid := r.Context(), getUser(r).ID
	tx, err := h.db.Begin(ctx)
	if err != nil {
		refuse(plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	l, err := labLock(ctx, tx, id)
	var f labFlowRec
	if err == nil {
		f, err = loadLabFlow(ctx, tx, id)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		refuse(plainErr(err))
		return
	}
	if !may(f.Sample) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	var hist, msg string
	ask := false
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	switch step {
	case "accept":
		if l.Status != "applied" {
			refuse("Nur ein Antrag lässt sich annehmen.")
			return
		}
		t, ok := labTargetFrom(r.PostFormValue("sample"))
		if !ok || !labTargetExists(ctx, tx, t) {
			refuse("Die gewählte Gruppe oder Abteilung gibt es nicht mehr")
			return
		}
		status := "requested"
		if ask = r.PostFormValue("present") == ""; !ask {
			status = "in_test"
		}
		_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = $2::text, sample_group_id = NULLIF($3,'')::uuid, sample_department_id = NULLIF($4,'')::uuid,
			delivered_at = CASE WHEN $2::text = 'in_test' THEN NOW() END, delivered_by = CASE WHEN $2::text = 'in_test' THEN NULLIF($5,'')::uuid END,
			updated_at = NOW(), updated_by = NULLIF($5,'')::uuid WHERE id = $1::uuid`, id, status, t.Group, t.Dept, uid)
		hist, msg = "Antrag angenommen", "Antrag angenommen"
		if !ask {
			hist += ", Probe liegt vor"
		}
	case "decline":
		switch {
		case l.Status != "applied" && l.Status != "requested":
			refuse("Ablehnen geht nur, solange keine Probe da ist.")
			return
		case reason == "" || len([]rune(reason)) > 1000:
			refuse("Bitte einen Grund für die Ablehnung angeben (höchstens 1000 Zeichen).")
			return
		}
		_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'rejected', reject_reason = $2, updated_at = NOW(), updated_by = NULLIF($3,'')::uuid WHERE id = $1::uuid`, id, reason, uid)
		hist, msg = "Abgelehnt: "+reason, "Abgelehnt"
	case "deliver":
		if l.Status != "requested" {
			refuse("Es ist keine Probe angefordert.")
			return
		}
		_, err = tx.Exec(ctx, `UPDATE lab_orders SET status = 'delivered', delivered_at = NOW(), delivered_by = NULLIF($2,'')::uuid, updated_at = NOW(),
			updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, id, uid)
		hist, msg = "Probe geliefert", "Probe geliefert – das Labor kann prüfen"
	}
	if err == nil {
		err = writeHistory(ctx, tx, labOrderRef, id, step, "", "", "", hist, uid)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		refuse(plainErr(err))
		return
	}
	head := joinSub(f.Number, f.Title)
	switch step {
	case "accept":
		h.labNotify(ctx, id, f.InfraID, labTarget{}, []string{f.AppliedBy}, uid, "Dein Antrag ist angenommen: "+head)
		if ask {
			msg += ". Probe angefordert" + h.labAskSample(ctx, id, uid)
		}
	case "decline":
		h.labNotify(ctx, id, f.InfraID, labTarget{}, []string{f.AppliedBy}, uid, "Prüfung abgelehnt: "+head+labLine("Grund: "+reason))
	case "deliver":
		h.labNotify(ctx, id, f.InfraID, labTarget{Group: f.LabGroup}, nil, uid, "Probe geliefert: "+head+"\nDie Prüfung kann beginnen.")
	}
	labBack(w, r, id, "", msg, "")
}

func (h *Handler) LabAcceptWeb(w http.ResponseWriter, r *http.Request)  { h.labStep(w, r, "accept") }
func (h *Handler) LabDeclineWeb(w http.ResponseWriter, r *http.Request) { h.labStep(w, r, "decline") }
func (h *Handler) LabDeliverWeb(w http.ResponseWriter, r *http.Request) { h.labStep(w, r, "deliver") }

// labFlowView: Karte „Ablauf“ der Detailseite (nur neuer Rahmen).
type labFlowView struct {
	F                      labFlowRec
	TrigLabel, SampleName  string
	LabGroupName           string
	Targets                []partnerOption
	MayAccept, MayDecline  bool
	MayDeliver, MayRecheck bool
	MayTicket, TicketSeen  bool
	OriginSeen, Warn       bool
	Rechecks               []labOrderRec
}

func (v labFlowView) DeliveredText() string { return fmtStamp(v.F.DeliveredAt) }

func (h *Handler) labFlowFor(r *http.Request, lang, id string) *labFlowView {
	ctx := r.Context()
	f, err := loadLabFlow(ctx, h.db, id)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("ablauf laden")
		return nil
	}
	v := &labFlowView{F: f, TrigLabel: labTrigLabels[f.Trig], SampleName: h.labTargetName(ctx, lang, f.Sample), LabGroupName: h.labTargetName(ctx, lang, labTarget{Group: f.LabGroup})}
	test := h.labCan(r, permLabTest, id)
	v.MayAccept = test && f.Status == "applied"
	v.MayDecline = test && (f.Status == "applied" || f.Status == "requested")
	v.MayDeliver = f.Status == "requested" && h.labMayDeliver(r, id, f.Sample)
	if v.MayAccept {
		v.Targets = h.labTargetOptions(ctx, lang)
	}
	v.OriginSeen = f.Origin != "" && h.labCan(r, permLabView, f.Origin)
	v.TicketSeen = f.Ticket != "" && h.canViewRec(r, "ticket", f.Ticket)
	var result string
	var open bool
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(o.result,''), `+labWarnSQL("o")+`, `+labFamilyOpenSQL("o")+` FROM lab_orders o WHERE o.id = $1::uuid`, id).Scan(&result, &v.Warn, &open); err != nil {
		componentLog("labor").Error().Err(err).Msg("folgen laden")
		return v
	}
	nok := f.Status == "done" && result == "nok"
	v.MayRecheck = test && nok && !open
	v.MayTicket = nok && f.OnTicket && f.Ticket == "" && h.labMayTicket(r, id, f.InfraID)
	rows, err := h.db.Query(ctx, labSelect+` WHERE o.origin_order_id = $1::uuid ORDER BY o.created_at`, id)
	if err != nil {
		return v
	}
	var list []labOrderRec
	for rows.Next() {
		if o, err := scanLabOrder(rows); err == nil {
			list = append(list, o)
		}
	}
	rows.Close()
	for _, o := range list {
		if h.labCan(r, permLabView, o.ID) {
			v.Rechecks = append(v.Rechecks, o)
		}
	}
	return v
}
