package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/duedate"
	"pdh/internal/core/listsort"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/maintenance"
)

// Prüfpflichten und Gefährdungsbeurteilungen je Anlage (migrations/109):
// Reiter „Prüfungen & GBU“ der Anlage, Überblick auf der Infrastruktur-Seite
// und Erinnerung per PDH-System-Chat – remind_days vor der Fälligkeit und
// noch einmal, wenn sie überschritten ist.

// obligationFile: ein Anhang an einem Eintrag oder Nachweis (Anzeige).
type obligationFile struct{ ID, Name, Size string }

type obligationLog struct {
	ID                           string
	DoneOn, Result, Note, DoneBy string
	Defects                      bool
	Files                        []obligationFile
}

type obligationView struct {
	ID, InfraID, InfraName, Kind, KindLabel string
	Title, Basis, Inspector, Notes          string
	IntervalMonths, RemindDays              int
	LastDone, NextDue                       string // TT.MM.JJJJ
	LastDoneISO, NextDueISO                 string // JJJJ-MM-TT (Formulare)
	ResponsibleID, ResponsibleName          string
	State, StateLabel, StateClass           string // overdue | soon | ok | none
	DaysLeft                                int
	Log                                     []obligationLog
	Status, StatusLabel, Version            string // Status nur beim Pflichtenheft
	PartnerID, PartnerName                  string
	ReleasedBy, ReleasedOn                  string
	Details                                 map[string]string
	Files                                   []obligationFile
	CreateTask, MonthEnd                    bool   // Schalter „Wartungsauftrag erzeugen“, „zum Monatsende“
	OpenTaskID                              string // offener Wartungsauftrag der Pflicht
	WorkDay                                 string // Prüftermin an einem Arbeitstag vor der Frist (TT.MM.JJJJ)
	DutyID, DutyTitle, DutySource           string // Pflicht aus dem Rechtskataster und deren Vorschrift (legal_duties.go)
	DutyChanged                             bool   // Vorschrift geändert – bitte prüfen
	DutySourceState                         string // no = gilt laut Kataster nicht für uns, replaced = ersetzt
}

// obligationHasOrders: Arten mit Frist, aus denen ein Wartungsauftrag entstehen kann.
func obligationHasOrders(kind string) bool { return kind == "inspection" || kind == "replacement" }

// obligationKindDef beschreibt eine Art von Eintrag (Reiter „Prüfungen & Pflichten“).
type obligationKindDef struct {
	Key, Label, Plural, Icon, Empty string
	Cyber, HasStatus                bool
}

// obligationKindDefs: die Arten in der Reihenfolge der Anzeige.
var obligationKindDefs = []obligationKindDef{
	{Key: "inspection", Label: "Prüfpflicht", Plural: "Prüfpflichten", Icon: "ti-clipboard-check",
		Empty: "Noch keine Prüfpflichten – z. B. DGUV V3, UVV-Prüfung, Druckbehälter, Leitern und Tritte."},
	{Key: "replacement", Label: "Wechselfrist", Plural: "Wechselfristen", Icon: "ti-refresh",
		Empty: "Noch keine Wechselfristen – z. B. Schlauchleitungen nach Ablauf der Verwendungsdauer tauschen."},
	{Key: "risk_assessment", Label: "Gefährdungsbeurteilung", Plural: "Gefährdungsbeurteilungen", Icon: "ti-shield-check",
		Empty: "Noch keine Gefährdungsbeurteilung – nach ArbSchG §5 für jede Anlage bzw. jeden Arbeitsplatz."},
	{Key: "cybersecurity", Label: "Cybersecurity", Plural: "Cybersecurity", Icon: "ti-shield-lock", Cyber: true,
		Empty: "Noch keine Cybersecurity-Bewertung – z. B. nach IEC 62443 oder NIS-2: Fernzugang, Netz, Patchstand."},
	{Key: "specification", Label: "Pflichtenheft", Plural: "Pflichtenhefte", Icon: "ti-file-description", HasStatus: true,
		Empty: "Noch kein Pflichtenheft – Lastenheft oder Pflichtenheft der Anlage (z. B. nach VDI 2519) hier ablegen."},
	{Key: "acceptance", Label: "Abnahme", Plural: "Abnahmen", Icon: "ti-certificate",
		Empty: "Noch keine Abnahme – Abnahme oder Prüfung vor Inbetriebnahme (z. B. nach BetrSichV §14) hier erfassen."},
}

// obligationKinds: Schlüssel → Bezeichnung (aus obligationKindDefs).
var obligationKinds = func() map[string]string {
	m := make(map[string]string, len(obligationKindDefs))
	for _, d := range obligationKindDefs {
		m[d.Key] = d.Label
	}
	return m
}()

func obligationKindDefOf(key string) (obligationKindDef, bool) {
	for _, d := range obligationKindDefs {
		if d.Key == key {
			return d, true
		}
	}
	return obligationKindDef{}, false
}

// permInfraCyber: Cybersecurity-Einträge ansehen und pflegen.
const permInfraCyber = "infrastructure.cyber"

// obligationStatusLabels: Status des Pflichtenhefts.
var obligationStatusLabels = map[string]string{"draft": "Entwurf", "released": "Freigegeben", "accepted": "Abgenommen", "superseded": "Ersetzt"}

// obligationNextDue: nächste Fälligkeit nach einer Durchführung (0 Monate = einmalig).
func obligationNextDue(done time.Time, months int) *time.Time {
	return maintenance.ObligationNextDue(done, months, false)
}

// obligationState bewertet die Fälligkeit gegen heute.
func obligationState(next *time.Time, remindDays int, today time.Time) (state string, daysLeft int) {
	if next == nil {
		return "none", 0
	}
	d0 := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	n0 := time.Date(next.Year(), next.Month(), next.Day(), 0, 0, 0, 0, time.UTC)
	daysLeft = int(n0.Sub(d0).Hours() / 24)
	switch {
	case daysLeft < 0:
		return "overdue", daysLeft
	case daysLeft <= remindDays:
		return "soon", daysLeft
	}
	return "ok", daysLeft
}

func obligationStateLabel(state string, days int) (string, string) {
	switch state {
	case "overdue":
		return fmt.Sprintf("seit %d Tagen überfällig", -days), "b-red"
	case "soon":
		if days == 0 {
			return "heute fällig", "b-amber"
		}
		return fmt.Sprintf("in %d Tagen fällig", days), "b-amber"
	case "ok":
		return "erledigt", "b-green"
	}
	return "ohne Termin", "b-gray"
}

const obligationSelect = `SELECT o.id::text, o.infrastructure_id::text, COALESCE(i.name, ''), o.kind, o.title, o.basis, o.inspector, o.notes,
	o.interval_months, o.remind_days, o.last_done, o.next_due, COALESCE(o.responsible_to::text, ''),
	COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), ''),
	o.status, o.version, COALESCE(o.partner_id::text, ''), COALESCE(bp.name, ''), o.details,
	COALESCE(NULLIF(TRIM(ru.first_name || ' ' || ru.last_name), ''), ''), o.released_at, o.create_task, o.month_end,
	COALESCE((SELECT t.id::text FROM maintenance_tasks t WHERE t.obligation_id = o.id AND t.status IN ('open', 'in_progress', 'pending') LIMIT 1), ''),
	COALESCE((SELECT to_char(s.set_day, 'DD.MM.YYYY') FROM due_shifts s WHERE s.ref_type = 'obligation' AND s.ref_id = o.id
		AND s.planned_day = o.next_due AND s.set_day <> s.planned_day), ''),
	COALESCE(ld.id::text, ''), COALESCE(ld.title, ''), COALESCE(s.id::text, ''), COALESCE(` + legalDutyChangedSQL + `, FALSE),
	CASE WHEN s.applies = 'no' THEN 'no' WHEN s.replaced_by IS NOT NULL THEN 'replaced' ELSE '' END
	FROM infra_obligations o
	LEFT JOIN legal_duties ld ON ld.id = o.legal_duty_id
	LEFT JOIN legal_sources s ON s.id = ld.source_id
	JOIN infrastructure i ON i.id = o.infrastructure_id
	LEFT JOIN users u ON u.id = o.responsible_to
	LEFT JOIN business_partners bp ON bp.id = o.partner_id
	LEFT JOIN users ru ON ru.id = o.released_by`

func (h *Handler) scanObligations(ctx context.Context, where string, args ...any) []obligationView {
	rows, err := h.db.Query(ctx, obligationSelect+` WHERE `+where+` ORDER BY o.next_due NULLS LAST, o.title`, args...)
	if err != nil {
		componentLog("pruefpflichten").Warn().Err(err).Msg("laden")
		return nil
	}
	defer rows.Close()
	today := time.Now()
	var out []obligationView
	for rows.Next() {
		var o obligationView
		var last, next, released *time.Time
		var details map[string]string
		if rows.Scan(&o.ID, &o.InfraID, &o.InfraName, &o.Kind, &o.Title, &o.Basis, &o.Inspector, &o.Notes,
			&o.IntervalMonths, &o.RemindDays, &last, &next, &o.ResponsibleID, &o.ResponsibleName,
			&o.Status, &o.Version, &o.PartnerID, &o.PartnerName, &details, &o.ReleasedBy, &released,
			&o.CreateTask, &o.MonthEnd, &o.OpenTaskID, &o.WorkDay,
			&o.DutyID, &o.DutyTitle, &o.DutySource, &o.DutyChanged, &o.DutySourceState) != nil {
			continue
		}
		o.KindLabel = obligationKinds[o.Kind]
		o.StatusLabel = obligationStatusLabels[o.Status]
		if details == nil {
			details = map[string]string{}
		}
		o.Details = details
		if released != nil {
			o.ReleasedOn = released.Format("02.01.2006")
		}
		if last != nil {
			o.LastDone, o.LastDoneISO = last.Format("02.01.2006"), last.Format("2006-01-02")
		}
		if next != nil {
			o.NextDue, o.NextDueISO = next.Format("02.01.2006"), next.Format("2006-01-02")
		}
		o.State, o.DaysLeft = obligationState(next, o.RemindDays, today)
		o.StateLabel, o.StateClass = obligationStateLabel(o.State, o.DaysLeft)
		out = append(out, o)
	}
	return out
}

// obligationLogOrder: ORDER BY der Nachweise (Alias l, u); Art ist das Ergebnis (ohne
// Mängel / mit Mängeln), fester Gleichstand: Erfassungszeit und Kennung.
func obligationLogOrder(m listsort.Mode) string {
	// Gleichstand in Richtung der Art: nur „Älteste zuerst“ aufsteigend, sonst absteigend wie vor dem Sortieren
	dir := " DESC"
	if m == listsort.Oldest {
		dir = " ASC"
	}
	return logOrderSQL(m, "l.done_on", "NULLIF(TRIM(u.first_name || ' ' || u.last_name), '')", "l.result") + ", l.created_at" + dir + ", l.id" + dir
}

// infraObligations: alle Einträge einer Anlage mit den letzten Nachweisen.
func (h *Handler) infraObligations(ctx context.Context, infraID string, mode listsort.Mode) []obligationView {
	list := h.scanObligations(ctx, `o.infrastructure_id = $1::uuid`, infraID)
	h.loadObligationLogs(ctx, list, mode, true) // ohne Personenbezug (Tests, Sortierung): alle Arten
	return list
}

// loadObligationLogs hängt die letzten Nachweise an die Einträge (in der Reihenfolge der Sortierung). Nachweise
// von Cybersecurity-Einträgen kommen nur mit cyberOK – geprüft an der Art des Eintrags zum Zeitpunkt der Abfrage.
func (h *Handler) loadObligationLogs(ctx context.Context, list []obligationView, mode listsort.Mode, cyberOK bool) {
	for i := range list {
		rows, err := h.db.Query(ctx, `SELECT l.id::text, l.done_on, l.result, l.note, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), '')
			FROM infra_obligation_log l JOIN infra_obligations o ON o.id = l.obligation_id LEFT JOIN users u ON u.id = l.done_by
			WHERE l.obligation_id = $1::uuid AND (o.kind <> 'cybersecurity' OR $2::bool) ORDER BY `+obligationLogOrder(mode)+` LIMIT 10`, list[i].ID, cyberOK)
		if err != nil {
			continue
		}
		for rows.Next() {
			var l obligationLog
			var d time.Time
			if rows.Scan(&l.ID, &d, &l.Result, &l.Note, &l.DoneBy) == nil {
				l.DoneOn, l.Defects = d.Format("02.01.2006"), l.Result == "defects"
				list[i].Log = append(list[i].Log, l)
			}
		}
		rows.Close()
	}
}

// dueObligations: überfällig oder im Erinnerungsvorlauf – für den Überblick.
// Ersetzte Fassungen sind nie fällig. Ohne Rechteprüfung (Erinnerungen); für Anzeigen
// dueObligationsFor (infra_obligation_sight.go).
func (h *Handler) dueObligations(ctx context.Context) []obligationView {
	return h.scanObligations(ctx, obligationDueCond)
}

const obligationDueCond = `o.next_due IS NOT NULL AND o.next_due - o.remind_days <= CURRENT_DATE AND i.active AND o.status <> 'superseded'`

// ── Bearbeiten ───────────────────────────────────────────────

func obligationBack(infraID, msg string, err error) string {
	u := "/infrastructure/" + infraID + "?tab=checks"
	if err != nil {
		return u + "&err=" + url.QueryEscape(err.Error())
	}
	return u + "&msg=" + url.QueryEscape(msg)
}

func parseISODate(s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return nil, errors.New("Ungültiges Datum")
	}
	return &t, nil
}

// obligationForm liest die Stammdaten aus dem Formular.
type obligationInput struct {
	kind, title, basis, inspector, notes string
	interval, remind                     int
	responsible                          string
	lastDone, nextDue                    *time.Time
	version, partnerID                   string
	details                              map[string]string
	createTask, monthEnd                 bool
}

// obligationDetailMax: längster Freitext in den Angaben je Art.
const obligationDetailMax = 200

// readObligationDetails liest die Angaben je Art aus dem Formular und prüft sie.
func readObligationDetails(kind string, r *http.Request) (map[string]string, error) {
	out := map[string]string{}
	pick := func(key, label string, allowed ...string) error {
		v := strings.TrimSpace(r.FormValue(key))
		if v != "" {
			ok := false
			for _, a := range allowed {
				ok = ok || v == a
			}
			if !ok {
				return errors.New(label + ": bitte aus der Liste wählen")
			}
		}
		out[key] = v
		return nil
	}
	text := func(key, label string) error {
		v := strings.TrimSpace(r.FormValue(key))
		if len([]rune(v)) > obligationDetailMax {
			return fmt.Errorf("%s: höchstens %d Zeichen", label, obligationDetailMax)
		}
		out[key] = v
		return nil
	}
	switch kind {
	case "cybersecurity":
		for _, err := range []error{
			pick("protection", "Schutzbedarf", "normal", "high", "very_high"),
			pick("remote", "Fernzugang", "none", "vpn", "vendor", "other"),
			text("remote_note", "Fernzugang-Hinweis"),
			text("network", "Netz"),
			text("firmware", "Firmware-/Patchstand"),
		} {
			if err != nil {
				return nil, err
			}
		}
	case "specification":
		v := strings.TrimSpace(r.FormValue("doc_type"))
		if v != "lastenheft" && v != "pflichtenheft" {
			return nil, errors.New("Bitte Lastenheft oder Pflichtenheft wählen")
		}
		out["doc_type"] = v
	}
	return out, nil
}

func readObligationForm(r *http.Request) (obligationInput, error) {
	var in obligationInput
	in.kind = r.FormValue("kind")
	if obligationKinds[in.kind] == "" {
		return in, errors.New("Bitte die Art wählen")
	}
	// Fassung und Lieferant gibt es nur beim Pflichtenheft; bei den anderen Arten werden sie hier geleert
	// (nicht nur im Formular ausgeblendet), der Status kommt nie aus dem Formular.
	if in.kind == "specification" {
		in.version = strings.TrimSpace(r.FormValue("version"))
		if len([]rune(in.version)) > 40 {
			return in, errors.New("Fassung: höchstens 40 Zeichen")
		}
		if in.partnerID = strings.TrimSpace(r.FormValue("partner_id")); in.partnerID != "" {
			if _, perr := uuid.Parse(in.partnerID); perr != nil {
				return in, errors.New("Ungültiger Lieferant")
			}
		}
	}
	var derr error
	if in.details, derr = readObligationDetails(in.kind, r); derr != nil {
		return in, derr
	}
	in.title = strings.TrimSpace(r.FormValue("title"))
	if in.title == "" || len([]rune(in.title)) > 200 {
		return in, errors.New("Bitte eine Bezeichnung angeben (höchstens 200 Zeichen)")
	}
	in.basis, in.inspector, in.notes = strings.TrimSpace(r.FormValue("basis")), strings.TrimSpace(r.FormValue("inspector")), strings.TrimSpace(r.FormValue("notes"))
	var err error
	if in.interval, err = strconv.Atoi(r.FormValue("interval_months")); err != nil || in.interval < 0 || in.interval > 240 {
		return in, errors.New("Intervall: 0 bis 240 Monate (0 = einmalig)")
	}
	if in.remind, err = strconv.Atoi(r.FormValue("remind_days")); err != nil || in.remind < 0 || in.remind > 365 {
		return in, errors.New("Erinnerung: 0 bis 365 Tage vorher")
	}
	in.responsible = strings.TrimSpace(r.FormValue("responsible_to"))
	if in.lastDone, err = parseISODate(r.FormValue("last_done")); err != nil {
		return in, err
	}
	if in.nextDue, err = parseISODate(r.FormValue("next_due")); err != nil {
		return in, err
	}
	// Wartungsauftrag und Monatsende gibt es nur bei Prüfung und Wechsel
	if obligationHasOrders(in.kind) {
		in.createTask, in.monthEnd = r.FormValue("create_task") != "", r.FormValue("month_end") != ""
	}
	// ohne eigene Fälligkeit: aus „zuletzt erledigt“ + Intervall
	if in.nextDue == nil && in.lastDone != nil {
		in.nextDue = maintenance.ObligationNextDue(*in.lastDone, in.interval, in.monthEnd)
	} else if in.nextDue != nil && in.monthEnd {
		end := maintenance.MonthEnd(*in.nextDue)
		in.nextDue = &end
	}
	return in, nil
}

// InfraObligationSaveWeb: POST /infrastructure/{id}/obligations[/{oid}] – anlegen bzw. ändern.
// Jeder Weg prüft das Recht an der Anlage (mit Abteilung) für die Art des Eintrags; beim
// Ändern für die alte und die neue Art, damit niemand über die Art an Cybersecurity
// kommt oder sie wegschiebt. Der Status kommt nie aus dem Formular.
func (h *Handler) InfraObligationSaveWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid := chi.URLParam(r, "id"), chi.URLParam(r, "oid")
	back := func(err error) {
		http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
	}
	r.ParseForm()
	oldKind := ""
	rightsFor := func(string) obligationRights { return obligationRights{} }
	if oid != "" {
		acc, err := h.obligationAccess(r, infraID, oid, func(rt obligationRights) bool { return rt.Edit })
		if err != nil {
			back(err)
			return
		}
		oldKind, rightsFor = acc.Kind, acc.RightsFor
	} else {
		rightsFor = h.obligationRightsFn(r, infraID)
	}
	in, err := readObligationForm(r)
	if err != nil {
		back(err)
		return
	}
	if !rightsFor(in.kind).Edit {
		back(errObligationDenied)
		return
	}
	// freier Tag bei einer von Hand eingetragenen Fälligkeit: Rückfrage
	var check duedate.HandResult
	if in.nextDue != nil && strings.TrimSpace(r.FormValue("next_due")) != "" {
		people := []string{}
		if in.responsible != "" {
			if _, perr := uuid.Parse(in.responsible); perr == nil {
				people = []string{in.responsible}
			}
		}
		var ok bool
		if check, ok = h.askDay(w, r, duedate.HandInput{RefType: duedate.Obligation, ID: oid, People: people, Day: *in.nextDue}); !ok {
			return
		}
		if y, m, d := check.Day.Date(); !check.Day.Equal(duedate.Day(*in.nextDue)) {
			use := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			in.nextDue = &use
		}
	}
	detailsJSON, err := json.Marshal(in.details)
	if err != nil {
		back(errors.New("Die Angaben konnten nicht gespeichert werden"))
		return
	}
	ctx := r.Context()
	pick := h.dutyPick(r, in.kind) // Rechte vor der Transaktion prüfen
	if oid == "" {
		status := ""
		if in.kind == "specification" {
			status = "draft"
		}
		err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			link, err := pick.lock(ctx, tx, "")
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO infra_obligations (infrastructure_id, kind, title, basis, inspector, interval_months, last_done, next_due, remind_days, responsible_to, notes, created_by,
				version, partner_id, details, status, create_task, month_end)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10::uuid, $11, $12::uuid, $13, $14::uuid, $15::jsonb, $16, $17, $18) RETURNING id::text`,
				infraID, in.kind, in.title, in.basis, in.inspector, in.interval, in.lastDone, in.nextDue, in.remind, nullID(in.responsible), in.notes, nullID(getUser(r).ID),
				in.version, nullID(in.partnerID), string(detailsJSON), status, in.createTask, in.monthEnd).Scan(&oid); err != nil {
				return err
			}
			if err := link.write(ctx, tx, oid, in.kind, in.title, obligationBefore{}); err != nil {
				return err
			}
			return rememberDay(ctx, tx, duedate.Obligation, oid, check, getUser(r).ID)
		})
	} else {
		// Wechselt die Art von oder zu „Pflichtenheft“, beginnt der Status neu; sonst bleibt er.
		kindChanged := in.kind != oldKind
		newStatus := ""
		if in.kind == "specification" {
			newStatus = "draft"
		}
		// Der Eintrag wird unter Sperre gelesen und geschrieben. Eine gleichzeitige Erledigung oder ein Upload
		// hält dieselbe Sperre bis zu seinem Festschreiben (der Anhang entsteht in dessen Transaktion): wir
		// warten und sehen danach Nachweis bzw. Datei – so rutscht kein Cybersecurity-Eintrag mit Nachweis
		// in eine sichtbare Art.
		tx, terr := h.db.Begin(ctx)
		if terr != nil {
			back(obligationPlainErr(terr))
			return
		}
		defer tx.Rollback(ctx)
		link, terr := pick.lock(ctx, tx, oid) // vor der Prüfpflicht, siehe lockLegalDuty
		if terr != nil {
			tx.Rollback(ctx) // die Verbindung vor der Antwort freigeben
			back(obligationPlainErr(terr))
			return
		}
		old := obligationBefore{Kind: oldKind}
		if terr = tx.QueryRow(ctx, `SELECT title, COALESCE(legal_duty_id::text, '') FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $3 FOR UPDATE`,
			oid, infraID, oldKind).Scan(&old.Title, &old.Duty); terr != nil {
			if errors.Is(terr, pgx.ErrNoRows) {
				tx.Rollback(ctx)
				back(h.obligationLockedErr(ctx, oid))
				return
			}
			back(obligationReadErr(terr, "speichern: eintrag sperren"))
			return
		}
		// Weg von Cybersecurity: nur ohne Nachweise und Dateien – sonst würden Titel, Dateinamen und Nachweise
		// für Personen ohne das Cybersecurity-Recht sichtbar. Hin zu Cybersecurity bleibt erlaubt.
		if oldKind == "cybersecurity" && in.kind != "cybersecurity" {
			var has bool
			if terr = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infra_obligation_log l WHERE l.obligation_id = $1::uuid)
				OR EXISTS (SELECT 1 FROM attachments a WHERE `+strings.ReplaceAll(obligationAttachmentOwned, "$2", "$1")+`)`, oid).Scan(&has); terr != nil {
				back(obligationReadErr(terr, "speichern: nachweise prüfen"))
				return
			}
			if has {
				back(errObligationCyberEvidence)
				return
			}
		}
		var tag pgconn.CommandTag
		tag, err = tx.Exec(ctx, `UPDATE infra_obligations SET kind = $3, title = $4, basis = $5, inspector = $6, interval_months = $7, last_done = $8, next_due = $9,
			remind_days = $10, responsible_to = $11::uuid, notes = $12, version = $13, partner_id = $14::uuid, details = $15::jsonb,
			status = CASE WHEN $16::bool THEN $17 ELSE status END,
			released_by = CASE WHEN $16::bool THEN NULL ELSE released_by END,
			released_at = CASE WHEN $16::bool THEN NULL ELSE released_at END,
			create_task = $19, month_end = $20,
			updated_at = NOW()
			WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $18
			AND NOT (kind = 'specification' AND status IN ('released', 'accepted', 'superseded'))`,
			oid, infraID, in.kind, in.title, in.basis, in.inspector, in.interval, in.lastDone, in.nextDue, in.remind, nullID(in.responsible), in.notes,
			in.version, nullID(in.partnerID), string(detailsJSON), kindChanged, newStatus, oldKind, in.createTask, in.monthEnd)
		if err == nil && tag.RowsAffected() == 0 {
			tx.Rollback(ctx)
			back(h.obligationLockedErr(ctx, oid))
			return
		}
		if err == nil {
			err = link.write(ctx, tx, oid, in.kind, in.title, old)
		}
		if err == nil {
			err = rememberDay(ctx, tx, duedate.Obligation, oid, check, getUser(r).ID)
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		componentLog("pruefpflichten").Error().Err(err).Msg("speichern")
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23503" && strings.Contains(pe.ConstraintName, "partner") {
			back(errors.New("Ungültiger Lieferant"))
			return
		}
		back(obligationPlainErr(err))
		return
	}
	h.obligationHistory(ctx, infraID, oid, obligationIsCyber(in.kind) || obligationIsCyber(oldKind), obligationKinds[in.kind], "", in.title, obligationKinds[in.kind]+" gespeichert", getUser(r).ID)
	http.Redirect(w, r, obligationBack(infraID, obligationKinds[in.kind]+" gespeichert", nil), http.StatusSeeOther)
}

// InfraObligationDoneWeb: POST /infrastructure/{id}/obligations/{oid}/done – Durchführung
// erfassen (Nachweis) und nächste Fälligkeit setzen.
func (h *Handler) InfraObligationDoneWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid := chi.URLParam(r, "id"), chi.URLParam(r, "oid")
	// Erst das Recht, dann der Körper: wer nichts darf, bringt das Programm nicht zum Lesen einer Datei.
	acc, err := h.obligationAccess(r, infraID, oid, func(rt obligationRights) bool { return rt.Edit })
	if err != nil {
		http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
		return
	}
	// Das Formular darf einen Prüfbericht mitschicken. Jeder Lesefehler bricht vor jedem Schreiben ab – nie wird aus einem kaputten Körper
	// ein Nachweis mit dem Datum aus der Adresse oder die Meldung „Datum fehlt“.
	r.Body = http.MaxBytesReader(w, r.Body, obligationUploadMax)
	// Nach dem Inhaltstyp getrennt: ParseMultipartForm verdeckt bei einem einfachen Formular einen Fehler von
	// ParseForm hinter ErrNotMultipart.
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		if perr := r.ParseMultipartForm(32 << 20); perr != nil {
			componentLog("pruefpflichten").Warn().Err(perr).Msg("erledigen: formular lesen")
			http.Redirect(w, r, obligationBack(infraID, "", errObligationFileUnreadable), http.StatusSeeOther)
			return
		}
	} else if perr := r.ParseForm(); perr != nil {
		componentLog("pruefpflichten").Warn().Err(perr).Msg("erledigen: einfaches formular lesen")
		http.Redirect(w, r, obligationBack(infraID, "", errObligationFormUnreadable), http.StatusSeeOther)
		return
	}
	kind := acc.Kind
	done, err := parseISODate(r.FormValue("done_on"))
	if err == nil && done == nil {
		err = errors.New("Bitte das Datum der Durchführung angeben")
	}
	if err == nil && done.After(time.Now()) {
		err = errors.New("Die Durchführung kann nicht in der Zukunft liegen")
	}
	result := r.FormValue("result")
	if result != "defects" {
		result = "ok"
	}
	ctx := r.Context()
	// Alles in einer Transaktion über eine Verbindung: Eintrag sperren, Nachweis einfügen, ein mitgeschickter
	// Prüfbericht in einem Sicherungspunkt, Fälligkeit setzen. Scheitert nur die Datei, wird nur der Sicherungspunkt
	// zurückgenommen: der Nachweis bleibt, die Meldung sagt es. Innerhalb gibt es keinen Aufruf über h.db.
	var savedFiles []*attachments.Attachment // Dateien dieses Aufrufs auf der Platte
	commitFailed := false
	xid := ""
	fileLost := false
	var title string
	closedTask, taskBlocked := "", false
	var tx pgx.Tx
	if err == nil {
		var dbe error
		if tx, dbe = h.db.Begin(ctx); dbe != nil {
			err = obligationPlainErr(dbe)
		} else if xid, dbe = obligationXID(ctx, tx); dbe != nil {
			err = obligationPlainErr(dbe)
		} else {
			var status string
			if qerr := tx.QueryRow(ctx, `SELECT title, status FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $3 FOR UPDATE`, oid, infraID, kind).Scan(&title, &status); qerr != nil {
				err = obligationReadErr(qerr, "erledigen lesen")
			} else if status == "superseded" {
				err = errObligationSuperseded
			}
		}
	}
	if err == nil {
		proof, dbe := maintenance.RecordProofTx(ctx, tx, maintenance.Proof{ObligationID: oid, Done: *done, Result: result,
			Note: r.FormValue("note"), UserID: getUser(r).ID})
		if dbe != nil {
			err = obligationPlainErr(dbe)
		} else if closedTask, taskBlocked, dbe = closeObligationOrder(ctx, tx, oid, proof.LogID); dbe != nil {
			err = obligationPlainErr(dbe)
		} else if obligationHasUpload(r) {
			var ferr error
			if fileLost, savedFiles, ferr = h.obligationLogUpload(ctx, tx, proof.LogID, getUser(r).ID, r); ferr != nil {
				err = obligationPlainErr(ferr)
			}
		}
	}
	if err == nil {
		if dbe := obligationCommit(ctx, tx); dbe != nil {
			err = obligationPlainErr(dbe)
			commitFailed = true
		}
	}
	if tx != nil {
		tx.Rollback(ctx) // nach dem Commit ohne Wirkung
	}
	if err != nil {
		if commitFailed {
			h.removeObligationFilesAfterCommitErr(ctx, xid, savedFiles) // Ausgang unklar: nur bei „aborted“
		} else {
			removeObligationFiles(obligationPaths(savedFiles)) // erst nach dem Zurückrollen: der Nachweis wurde nicht gespeichert, die Datei auch nicht
		}
		http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
		return
	}
	res := "ohne Mängel"
	if result == "defects" {
		res = "mit Mängeln"
	}
	h.obligationHistory(ctx, infraID, oid, obligationIsCyber(kind), obligationKinds[kind], "", title+" – "+done.Format("02.01.2006")+" "+res, obligationKinds[kind]+" durchgeführt", getUser(r).ID)
	msg := "Durchführung erfasst (" + res + ")"
	if closedTask != "" && !taskBlocked {
		h.addHistory(ctx, "maintenance_task", closedTask, "update", "Status", "", "Erledigt", "Erledigt durch Nachweis an der Anlage", getUser(r).ID)
		maintenance.NotifyCompleted(ctx, closedTask, getUser(r).ID)
		msg += " – der offene Wartungsauftrag ist damit erledigt"
	} else if taskBlocked {
		msg += " – der offene Wartungsauftrag hat Material und bleibt offen"
	}
	if fileLost {
		http.Redirect(w, r, obligationBack(infraID, "", errors.New("Die Durchführung ist erfasst, aber die Datei wurde nicht gespeichert – erlaubt sind Bilder, PDF, Office-Dateien, Text und CSV bis 20 MB")), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, obligationBack(infraID, msg, nil), http.StatusSeeOther)
}

// InfraObligationDeleteWeb: POST /infrastructure/{id}/obligations/{oid}/delete – endgültig
// löschen nur mit dem Recht des Bereichsadministrators an der Anlage.
func (h *Handler) InfraObligationDeleteWeb(w http.ResponseWriter, r *http.Request) {
	infraID, oid := chi.URLParam(r, "id"), chi.URLParam(r, "oid")
	acc, err := h.obligationAccess(r, infraID, oid, func(rt obligationRights) bool { return rt.Delete })
	if err != nil {
		http.Redirect(w, r, obligationBack(infraID, "", err), http.StatusSeeOther)
		return
	}
	kind := acc.Kind
	// Anhänge und Dateien des Eintrags und seiner Nachweise gehen mit: erst der Eintrag unter Sperre (kein
	// Upload mehr dazwischen), dann die Anhang-Zeilen, dann der Eintrag – alles in einer Transaktion.
	// Die Dateien folgen danach; scheitert das Entfernen, steht es im Protokoll, der Eintrag bleibt gelöscht.
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		http.Redirect(w, r, obligationBack(infraID, "", obligationPlainErr(err)), http.StatusSeeOther)
		return
	}
	defer tx.Rollback(ctx)
	var title string
	var paths []string
	if err = tx.QueryRow(ctx, `SELECT title FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid AND kind = $3 FOR UPDATE`, oid, infraID, kind).Scan(&title); err == nil {
		var rows pgx.Rows
		if rows, err = tx.Query(ctx, `DELETE FROM attachments a WHERE `+strings.ReplaceAll(obligationAttachmentOwned, "$2", "$1")+` RETURNING a.filepath`, oid); err == nil {
			for rows.Next() {
				var fp string
				if rows.Scan(&fp) == nil {
					paths = append(paths, fp)
				}
			}
			rows.Close()
			err = rows.Err()
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM infra_obligations WHERE id = $1::uuid`, oid)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		http.Redirect(w, r, obligationBack(infraID, "", obligationReadErr(err, "löschen")), http.StatusSeeOther)
		return
	}
	removeObligationFiles(paths)
	h.obligationHistory(r.Context(), infraID, oid, obligationIsCyber(kind), obligationKinds[kind], title, "", obligationKinds[kind]+" gelöscht", getUser(r).ID)
	http.Redirect(w, r, obligationBack(infraID, obligationKinds[kind]+" gelöscht", nil), http.StatusSeeOther)
}

// ── Erinnerung ───────────────────────────────────────────────

// StartObligationReminders prüft alle 6 Stunden die Fälligkeiten.
func (h *Handler) StartObligationReminders(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(3 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if h.maintSkip("pruefpflichten") {
					timer.Reset(time.Minute) // nach der Sperre bald nachholen
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				// Erst die Aufträge: ihre Meldung ersetzt die Vorlauf-Erinnerung
				if n, err := h.runObligationOrders(runCtx); err != nil {
					componentLog("pruefpflichten").Error().Err(err).Msg("wartungsaufträge")
				} else if n > 0 {
					componentLog("pruefpflichten").Info().Int("angelegt", n).Msg("wartungsaufträge aus prüfpflichten")
				}
				if n, err := h.runObligationReminders(runCtx); err != nil {
					componentLog("pruefpflichten").Error().Err(err).Msg("erinnerungen")
				} else if n > 0 {
					componentLog("pruefpflichten").Info().Int("erinnert", n).Msg("erinnerungen verschickt")
				}
				if n, err := h.runCompanyReminders(runCtx); err != nil {
					componentLog("rechtsquellen").Error().Err(err).Msg("erinnerungen an betriebliche pflichten")
				} else if n > 0 {
					componentLog("rechtsquellen").Info().Int("erinnert", n).Msg("erinnerungen an betriebliche pflichten verschickt")
				}
				cancel()
				timer.Reset(6 * time.Hour)
			}
		}
	}()
}

// obligationReminderText: Chat-Hinweis an die verantwortliche Person.
func obligationReminderText(o obligationView, base string) string {
	when := "ist fällig am " + o.NextDue
	switch {
	case o.State == "overdue":
		when = "ist seit " + o.NextDue + " überfällig"
	case o.DaysLeft > 0:
		when = fmt.Sprintf("ist in %d Tagen fällig (%s)", o.DaysLeft, o.NextDue)
	}
	text := "🔔 " + o.KindLabel + " „" + o.Title + "“ an " + o.InfraName + " " + when + "."
	if o.Basis != "" {
		text += "\nGrundlage: " + o.Basis
	}
	if o.Inspector != "" {
		text += "\nPrüfer: " + o.Inspector
	}
	return text + "\n" + base + "/infrastructure/" + o.InfraID + "?tab=checks"
}

// pendingObligationReminders: welche der fälligen Einträge werden jetzt erinnert (Stufe noch nicht
// verschickt)? Eine Abfrage für alle.
func (h *Handler) pendingObligationReminders(ctx context.Context, list []obligationView) (map[string]bool, error) {
	var due, overdue []string
	for _, o := range list {
		if o.State == "overdue" {
			overdue = append(overdue, o.ID)
		} else {
			due = append(due, o.ID)
		}
	}
	out := map[string]bool{}
	if len(list) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text FROM infra_obligations
		WHERE next_due IS NOT NULL AND ((id::text = ANY($1::text[]) AND reminded_due IS DISTINCT FROM next_due)
		   OR (id::text = ANY($2::text[]) AND overdue_reminded_due IS DISTINCT FROM next_due))`, due, overdue)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// runObligationReminders: einmal je Fälligkeit zu Beginn des Vorlaufs, einmal bei Überfälligkeit.
func (h *Handler) runObligationReminders(ctx context.Context) (int, error) {
	list := h.dueObligations(ctx)
	base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/") // ohne Eintrag: relativer Link
	pending, err := h.pendingObligationReminders(ctx, list)
	if err != nil {
		return 0, err
	}
	sent := 0
	var admins []string
	adminsLoaded := false
	for _, o := range list {
		if !pending[o.ID] {
			continue // schon erinnert: keine Empfänger ermitteln
		}
		// Empfänger zuerst: erst wenn sie feststehen, gilt die Erinnerung als verschickt. Ist der Stand
		// der Anlagen im Bau nicht lesbar, bleibt sie offen und kommt im nächsten Lauf.
		to := []string{o.ResponsibleID}
		if o.ResponsibleID == "" {
			if !adminsLoaded {
				admins, adminsLoaded = h.adminIDs(ctx), true // höchstens einmal je Lauf
			}
			to = admins
		}
		to, rerr := h.constructionRecipientsErr(ctx, "infrastructure", o.InfraID, to) // Anlage im Bau: nur wer sie sehen darf
		if rerr != nil {
			componentLog("benachrichtigung").Warn().Err(rerr).Str("pflicht", o.ID).Msg("erinnerung zurückgestellt - empfänger nicht ermittelbar")
			continue
		}
		col := "reminded_due"
		if o.State == "overdue" {
			col = "overdue_reminded_due"
		}
		// nur einmal je Stufe und Fälligkeit (atomar, auch bei mehreren Instanzen)
		tag, err := h.db.Exec(ctx, `UPDATE infra_obligations SET `+col+` = next_due
			WHERE id = $1::uuid AND next_due IS NOT NULL AND `+col+` IS DISTINCT FROM next_due`, o.ID)
		if err != nil {
			return sent, err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		h.systemNotify(ctx, to, obligationReminderText(o, base))
		h.messengerNotify(ctx, msgEvDue, "infrastructure", o.InfraID, o.ID+":"+o.State+":"+time.Now().Format("2006-01-02"), to)
		sent++
	}
	return sent, nil
}
