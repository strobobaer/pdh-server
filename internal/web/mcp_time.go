package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/assignees"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/timetracking"
)

// Eigene Zeiten über den KI-Zugang: lesen (time_day) und vorschlagen (time_book, dazu die Minuten aus
// work_finish und maint_finish). Es geht immer um die angemeldete Person – einen Parameter für eine andere gibt
// es nicht, auch nicht für Vorgesetzte. „War dabei“ trägt Kolleginnen und Kollegen erst beim Bestätigen ein, und
// zwar unbestätigt (vorhandener Weg, jede Person bestätigt selbst). Ob sie zu der Zeit schon gebucht haben, erfährt
// die KI nicht; das prüft erst die Bestätigung im Browser.

const (
	mcpTimeLayout  = "2006-01-02T15:04"
	mcpTimeDaysMax = 7
	mcpTimePeople  = 50
)

// timeProposal: eine vorgeschlagene Zeit. Text und Kennungen, keine fertige Beschreibung: Titel werden beim
// Anzeigen und Buchen neu gelesen, damit nach entzogener Sicht nichts stehen bleibt.
type timeProposal struct {
	Kind       string    `json:"kind"` // fault, ticket, task, maintenance, plant, it_asset, other
	ID         string    `json:"id,omitempty"`
	Text       string    `json:"text,omitempty"`
	Activity   string    `json:"activity,omitempty"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Colleagues []string  `json:"colleagues,omitempty"`
	Finish     bool      `json:"finish,omitempty"` // aus work_finish/maint_finish
}

func (t timeProposal) link() string {
	if t.ID == "" {
		return ""
	}
	return t.Kind + ":" + t.ID
}

func (t timeProposal) minutes() int { return int(t.End.Sub(t.Start).Minutes()) }

// timeProposalInput prüft Ziel, Sicht und Archiv und liefert die Buchung (Beschreibung wie im PDH).
func (h *Handler) timeProposalInput(r *http.Request, t timeProposal) (*timetracking.CreateEntryInput, error) {
	ctx, u := r.Context(), getUser(r)
	end := t.End
	in := &timetracking.CreateEntryInput{StartedAt: t.Start, EndedAt: &end, Description: t.Text}
	text, fine := zeitText(t.Text)
	if !fine {
		return nil, uiError("Der Text ist zu lang (höchstens 200 Zeichen).")
	}
	if !timeRefKnown(t.Kind) {
		in.TargetKind = t.Kind
		id := t.ID
		switch t.Kind {
		case timetracking.TargetPlant:
			in.InfrastructureID = &id
		case timetracking.TargetITAsset:
			in.ITAssetID = &id
			if h.recordLocked(ctx, u.ID, string(u.Role), "it_asset", id) {
				return nil, uiError("IT-Asset nicht gefunden.")
			}
		}
		if code, msg := h.ResolveTimeTarget(r, u.ID, string(u.Role), in); code != 0 {
			return nil, errors.New(msg) // Texte aus ResolveTimeTarget: siehe mcpForeignReasons
		}
		return in, nil
	}
	no := uiError("Vorgang nicht gefunden oder keine Berechtigung.")
	if !isUUIDString(t.ID) || h.recordLocked(ctx, u.ID, string(u.Role), t.Kind, t.ID) {
		return nil, no
	}
	title, ok := h.timeRefVisible(r, t.Kind, t.ID)
	if !ok {
		return nil, no
	}
	// Zeit aus dem Abschluss gehört zu Arbeit vor dem Archivieren – sie darf auch danach bestätigt werden.
	if !t.Finish {
		switch err := h.recordWritable(ctx, t.Kind, t.ID); {
		case errors.Is(err, archive.ErrArchived):
			return nil, uiError("Der Vorgang ist archiviert – erst im PDH aus dem Archiv zurückholen.")
		case err != nil:
			return nil, errors.New(h.errText(r, err))
		}
	}
	in.RefType, in.RefID = timetracking.RefType(t.Kind), t.ID
	desc := timeRefLabel(in.RefType) + ": " + strings.Join(strings.Fields(title), " ")
	if text != "" {
		desc += " – " + text
		if utf8.RuneCountInString(desc) > zeitTextMax {
			return nil, uiError("Der Text ist zusammen mit dem Titel des Vorgangs zu lang (höchstens 200 Zeichen).")
		}
	}
	in.Description = desc
	return in, nil
}

// mcpColleagues: „war dabei“ – nur Personen, die der Assistent im PDH zur Wahl stellt (completionColleagues).
// Fehlen kann eine Person, die es nicht gibt, die gesperrt ist oder die eigene; das beurteilt der Aufrufer.
func (h *Handler) mcpColleagues(ctx context.Context, ids []string, self string) ([]UserOption, error) {
	ids = assignees.Normalize(ids)
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > mcpTimePeople {
		return nil, trErrorf("Höchstens %d Mitarbeitende.", mcpTimePeople)
	}
	for _, id := range ids {
		if !isUUIDString(id) {
			return nil, errMCPColleague
		}
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name) FROM users
		WHERE id = ANY($1::uuid[]) AND active AND NOT is_bot AND NOT is_system_user AND id <> $2::uuid ORDER BY last_name, first_name, id`, ids, self)
	if err != nil {
		return nil, uiError("Die Personen konnten nicht geprüft werden.")
	}
	defer rows.Close()
	var out []UserOption
	for rows.Next() {
		var o UserOption
		if err := rows.Scan(&o.ID, &o.Name); err != nil {
			return nil, uiError("Die Personen konnten nicht geprüft werden.")
		}
		out = append(out, o)
	}
	if rows.Err() != nil {
		return nil, uiError("Die Personen konnten nicht geprüft werden.")
	}
	return out, nil
}

var errMCPColleague = uiError("Eine der eingetragenen Personen gibt es nicht, sie ist gesperrt oder es ist die eigene Person.")

var errMCPTimeMonth = uiError("Die Zeit beginnt im Vormonat. Über die KI wird nur im laufenden Monat gebucht – bitte direkt im PDH abschließen bzw. eintragen. Nichts geändert.")

// timeProposalMonthBad: Ein Vorschlag beginnt nie vor dem Monat, in dem er entstand – auch nicht die Nachtschicht am
// Monatsersten und auch nicht beim Abschließen (Anwender 01.01.2027), selbst wenn die Person im PDH mehr darf.
// Ein Vorschlag vom Monatsletzten bleibt nach Mitternacht gültig.
func timeProposalMonthBad(start, asked time.Time) bool {
	return start.Before(timeProposalMonth(asked))
}

// timeProposalMonth: Beginn des Monats; nur Tests setzen ihn um (sonst wären sie am Monatsersten nachts rot).
var timeProposalMonth = monthStart

// timeProposalCheck: alles außer der Überschneidung. asked: wann der Vorschlag entstand; leer = er entsteht gerade.
// Danach richtet sich die Monatsgrenze – sonst verfiele ein Vorschlag vom Monatsletzten vor „Gültig bis“. Wer von
// „war dabei“ inzwischen fehlt, ist beim Vorschlagen ein Fehler, beim Bestätigen steht er nur nicht mehr in people.
func (h *Handler) timeProposalCheck(r *http.Request, t timeProposal, asked time.Time) (*timetracking.CreateEntryInput, []UserOption, error) {
	ctx, u := r.Context(), getUser(r)
	if u.Role.Base() == "viewer" {
		return nil, nil, uiError("Keine Berechtigung: Als Betrachter kann nichts gebucht werden.")
	}
	end := t.End
	if !end.After(t.Start) {
		return nil, nil, uiError("Das Ende muss nach dem Beginn liegen.")
	}
	if t.minutes() > mcpWorkMaxMinutes {
		return nil, nil, uiError("Höchstens 24 Stunden je Buchung.")
	}
	if err := timecheck.Validate(t.Start, &end); err != nil {
		return nil, nil, errors.New(h.errText(r, err))
	}
	fresh := asked.IsZero()
	if fresh {
		asked = time.Now()
	}
	if timeProposalMonthBad(t.Start, asked) {
		return nil, nil, errMCPTimeMonth
	}
	in, err := h.timeProposalInput(r, t)
	if err != nil {
		return nil, nil, err
	}
	if t.Activity != "" && !h.activityExists(ctx, t.Activity) {
		return nil, nil, uiError("Tätigkeit nicht gefunden – Kennungen aus time_day verwenden.")
	}
	people, err := h.mcpColleagues(ctx, t.Colleagues, u.ID)
	if err != nil {
		return nil, nil, err
	}
	if fresh && len(people) != len(assignees.Normalize(t.Colleagues)) {
		return nil, nil, errMCPColleague
	}
	if len(t.Colleagues) > 0 && !timeRefKnown(t.Kind) {
		return nil, nil, uiError("„War dabei“ gibt es nur bei Störung, Ticket, Aufgabe und Wartung.")
	}
	return in, people, nil
}

// mcpTimePlan: Prüfung beim Vorschlagen – dazu die eigene Belegung und eigene wartende Vorschläge. Uhrzeiten
// und Titel stehen nur in den Einzelheiten für die KI, nie im Protokoll.
func (h *Handler) mcpTimePlan(r *http.Request, t timeProposal) error {
	in, _, err := h.timeProposalCheck(r, t, time.Time{})
	if err != nil {
		return err
	}
	ctx, uid := r.Context(), getUser(r).ID
	ent := timecheck.Entry{UserID: uid, RefType: string(in.RefType), RefID: in.RefID, StartedAt: t.Start, EndedAt: in.EndedAt}
	if err := h.timeWriter().Check(ctx, h.db, ent, timecheck.Opts{Mode: timecheck.Strict, ActorID: uid}); err != nil {
		_, msg := h.timeFail(r, err)
		return &mcpDetailError{msg: "Die Zeit passt nicht zu den eigenen Buchungen. Nichts gebucht.", detail: msg}
	}
	open, err := h.mcpBookingOpen(ctx, uid, mcpProposalTime, "")
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("wartende zeitvorschläge lesen")
		return errors.New("Die wartenden Vorschläge konnten nicht gelesen werden – bitte später erneut versuchen. Nichts gebucht.")
	}
	for id, p := range open {
		if o := p.Time; o != nil && o.Start.Before(t.End) && o.End.After(t.Start) {
			return &mcpDetailError{msg: "Die Zeit überschneidet sich mit einem eigenen Vorschlag, der noch auf Bestätigung wartet. Nichts gebucht.",
				detail: fmt.Sprintf("Wartend: %s–%s, %s", o.Start.In(workLocation).Format("02.01.2006 15:04"), mcpClock(o.End), h.mcpBookingURL(r, id))}
		}
	}
	return nil
}

func (h *Handler) mcpBookingURL(r *http.Request, id string) string {
	return h.publicBaseURL(r) + "/ki-vorschlag/" + id
}

// mcpTimeAdd legt den geprüften Vorschlag an (mcpTimePlan vorher aufrufen).
func (h *Handler) mcpTimeAdd(r *http.Request, area string, t timeProposal) (string, error) {
	b := bookingProposal{Area: area, Time: &t}
	if len(t.Colleagues) > 0 && area != mcpAreaTime {
		b.Also = mcpAreaTime // Kolleginnen und Kollegen nur, solange auch „Zeiten“ eingeschaltet ist
	}
	s := t.Start.In(workLocation)
	return h.mcpBookingAdd(r, mcpProposalTime, t.link(), "Zeit "+s.Format("02.01.2006 15:04")+"–"+mcpClock(t.End)+" ("+durationText(t.minutes())+")", b)
}

// mcpFinishTime: Zeit zu einem Abschluss. nil = nichts vorzuschlagen (schon gebucht oder wartet schon).
func (h *Handler) mcpFinishTime(r *http.Request, a mcpArgs, kind, id string) (*timeProposal, error) {
	ctx, uid := r.Context(), getUser(r).ID
	var booked, running bool
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(bool_or(ended_at IS NOT NULL AND NOT pending AND duration_min > 0), false), COALESCE(bool_or(ended_at IS NULL), false)
		FROM time_entries WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid`, uid, completionKinds[kind].RefType, id).Scan(&booked, &running); err != nil {
		componentLog("mcp").Error().Err(err).Msg("eigene zeit am vorgang lesen")
		return nil, errors.New("Die Zeiten konnten nicht gelesen werden – bitte später erneut versuchen. Nichts geändert.")
	}
	if running {
		return nil, errors.New("Auf dem Vorgang läuft noch die eigene Zeit. Die Person muss sie zuerst im PDH stoppen. Nichts geändert.")
	}
	people := a.StrList("colleagues")
	min := a.Int("minutes", 0, 0, mcpWorkMaxMinutes)
	if min == 0 {
		if len(people) > 0 {
			return nil, errors.New("Für „war dabei“ bitte die gemeinsame Arbeitszeit angeben (minutes). Nichts geändert.")
		}
		if booked {
			return nil, nil
		}
		open, err := h.mcpBookingOpen(ctx, uid, mcpProposalTime, kind+":"+strings.ToLower(id))
		if err != nil || len(open) == 0 {
			return nil, errors.New("Bitte die Arbeitszeit angeben (minutes). Nichts geändert.")
		}
		return nil, nil
	}
	if len(people) > 0 {
		if !h.mcpAreaOn(ctx, mcpAreaTime) {
			return nil, errors.New(mcpAreaOff(mcpAreaTime))
		}
		if !h.hasPerm(r, permMCPTime) {
			return nil, errors.New("Keine Berechtigung, Zeiten über den KI-Zugang einzutragen – colleagues weglassen. Nichts geändert.")
		}
	}
	end := time.Now().In(workLocation).Truncate(time.Minute)
	t := timeProposal{Kind: kind, ID: strings.ToLower(id), Start: end.Add(-time.Duration(min) * time.Minute), End: end,
		Colleagues: assignees.Normalize(people), Finish: true}
	if s := a.Str("start"); s != "" {
		from, err := time.ParseInLocation(mcpTimeLayout, s, workLocation)
		if err != nil {
			return nil, errors.New("Beginn als JJJJ-MM-TTTHH:MM angeben (start). Nichts geändert.")
		}
		t.Start, t.End = from, from.Add(time.Duration(min)*time.Minute)
	}
	if err := h.mcpTimePlan(r, t); err != nil {
		var d *mcpDetailError
		if errors.As(err, &d) {
			return nil, &mcpDetailError{msg: d.msg, detail: d.detail + " Die Person fragen, wann sie gearbeitet hat, und start mitgeben."}
		}
		return nil, err
	}
	return &t, nil
}

// ── Bestätigen ──────────────────────────────────────────────

func (h *Handler) timeProposalView(r *http.Request, p *mcpProposalRow, d *MCPBookingData) error {
	t, lang := *p.Booking.Time, h.requestLang(r)
	s := t.Start.In(workLocation)
	fact := func(label, value string) { d.Facts = append(d.Facts, bookingFact{tr(lang, label), value}) }
	fact("Tag", s.Format("02.01.2006"))
	fact("Von – bis", s.Format("15:04")+" – "+mcpClock(t.End)+" ("+durationText(t.minutes())+")")
	in, people, err := h.timeProposalCheck(r, t, p.Created)
	if in != nil {
		fact("Beschreibung", in.Description)
	}
	if t.Activity != "" {
		var name string
		if h.db.QueryRow(r.Context(), `SELECT TRIM(number || ' ' || name) FROM cost_activities WHERE id = $1::uuid`, t.Activity).Scan(&name) == nil {
			fact("Tätigkeit", name)
		}
	}
	d.People = people
	if p.AppliedAt != nil {
		return err
	}
	if err != nil {
		return errors.New(trErr(lang, err))
	}
	if len(people) < len(t.Colleagues) {
		d.Warnings = append(d.Warnings, tr(lang, "Nicht alle vorgeschlagenen Personen haben noch ein gültiges Konto. Für die fehlenden wird keine Zeit eingetragen."))
	}
	uid := getUser(r).ID
	if err := h.timeWriter().Check(r.Context(), h.db, timecheck.Entry{UserID: uid, RefType: string(in.RefType), RefID: in.RefID, StartedAt: t.Start, EndedAt: in.EndedAt},
		timecheck.Opts{Mode: timecheck.Strict, ActorID: uid}); err != nil {
		_, msg := h.timeFail(r, err)
		return errors.New(msg)
	}
	if same, err := h.timeSameDay(r, t, p.ID); err == nil && len(same) > 0 {
		d.Warnings = append(d.Warnings, tr(lang, "Auf dasselbe Ziel hast du an diesem Tag schon Zeit gebucht: %s", strings.Join(same, ", ")))
	}
	return nil
}

// timeSameDay: eigene Buchungen und wartende Vorschläge desselben Tages auf dasselbe Ziel (ohne Vorschlag skip).
func (h *Handler) timeSameDay(r *http.Request, t timeProposal, skip string) ([]string, error) {
	if t.ID == "" {
		return nil, nil
	}
	ctx, uid := r.Context(), getUser(r).ID
	from, to := timeDayBounds(t.Start)
	ref := t.Kind
	if !timeRefKnown(ref) {
		ref = string(timetracking.RefProduction)
	}
	rows, err := h.db.Query(ctx, `SELECT started_at, COALESCE(ended_at, clock_timestamp()) FROM time_entries
		WHERE user_id = $1::uuid AND ref_type::text = $2 AND ref_id = $3::uuid AND started_at < $5 AND COALESCE(ended_at, 'infinity') > $4 ORDER BY started_at`,
		uid, ref, t.ID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s, e time.Time
		if err := rows.Scan(&s, &e); err != nil {
			return nil, err
		}
		out = append(out, mcpClock(s)+"–"+mcpClock(e))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	open, err := h.mcpBookingOpen(ctx, uid, mcpProposalTime, t.link())
	if err != nil {
		return nil, err
	}
	for id, p := range open {
		if id != skip && p.Time != nil && p.Time.Start.Before(to) && p.Time.End.After(from) {
			out = append(out, mcpClock(p.Time.Start)+"–"+mcpClock(p.Time.End)+" ("+tr(h.mcpLang(r), "Vorschlag")+")")
		}
	}
	return out, nil
}

// applyTimeProposal bucht die eigene Zeit und die unbestätigten Zeiten der angehakten Mitarbeitenden, zusammen
// mit „Vorschlag erledigt“ in einer Transaktion. missing: angehakte Personen, deren Konto inzwischen gesperrt ist –
// für sie wird nichts eingetragen.
func (h *Handler) applyTimeProposal(r *http.Request, p *mcpProposalRow, persons []string) (missing int, err error) {
	ctx, u := r.Context(), getUser(r)
	t := *p.Booking.Time
	keep := map[string]bool{}
	for _, id := range persons {
		keep[strings.ToLower(id)] = true
	}
	var chosen []string
	for _, id := range t.Colleagues {
		if keep[id] {
			chosen = append(chosen, id)
		}
	}
	t.Colleagues = chosen
	me := strings.TrimSpace(u.FirstName + " " + u.LastName)
	tw := h.timeWriter()
	var refused error
	err = tw.InTx(ctx, func(tx pgx.Tx) error {
		// mit gesperrtem Vorschlag und Vorgang prüfen, nicht vorher: Bis hierher kann sich alles geändert haben
		now, err := h.mcpBookingClaim(ctx, tx, r, p)
		if err != nil {
			refused = err
			return err
		}
		in, people, err := h.timeProposalCheck(now, t, p.Created)
		if err != nil {
			refused = err
			return err
		}
		missing = len(t.Colleagues) - len(people)
		t.Colleagues = t.Colleagues[:0:0]
		for _, o := range people {
			t.Colleagues = append(t.Colleagues, o.ID)
		}
		if t.Finish && t.Kind == "maintenance" { // Dauer am Auftrag, wie sie der Assistent beim Abschließen einträgt
			if _, err := tx.Exec(ctx, `UPDATE maintenance_tasks SET duration_min = COALESCE(duration_min, 0) + $2, updated_at = now()
				WHERE id = $1::uuid AND completed_at IS NOT NULL AND archived_at IS NULL`, t.ID, t.minutes()); err != nil {
				return err
			}
		}
		if err := timeLockPeople(ctx, tx, append([]string{u.ID}, t.Colleagues...)); err != nil {
			return err
		}
		e := timecheck.Entry{UserID: u.ID, RefType: string(in.RefType), RefID: in.RefID, Description: in.Description, StartedAt: in.StartedAt,
			EndedAt: in.EndedAt, TargetKind: in.TargetKind, OriginVia: mcpOriginVia}
		if in.InfrastructureID != nil {
			e.InfrastructureID = *in.InfrastructureID
		}
		if in.ITAssetID != nil {
			e.ITAssetID = *in.ITAssetID
		}
		o := timecheck.Opts{Mode: timecheck.Strict, ActorID: u.ID}
		res, err := tw.Create(ctx, tx, e, o)
		if err != nil {
			return err
		}
		if t.Activity != "" || in.TargetKind != "" {
			if err := setTimeActivityQ(ctx, tx, res.ID, t.Activity); err != nil {
				return err
			}
		}
		for _, c := range t.Colleagues {
			ce := e
			ce.UserID, ce.Pending, ce.PendingFrom = c, true, u.ID
			ce.Description += " (eingetragen von " + me + ")"
			if _, err := tw.Create(ctx, tx, ce, o); err != nil {
				return err
			}
		}
		return nil
	})
	if refused != nil {
		return 0, refused
	}
	if err != nil {
		_, msg := h.timeFail(r, err)
		return 0, errors.New(msg)
	}
	if len(t.Colleagues) > 0 {
		k := completionKinds[t.Kind]
		title, _ := h.timeRefVisible(r, t.Kind, t.ID)
		h.completionNotifyShared(context.WithoutCancel(ctx), k, t.ID, t.Colleagues, fmt.Sprintf("⏱ %s hat dich bei %s „%s“ als beteiligt eingetragen: %s–%s (%s). Bitte in der Zeiterfassung bestätigen: /time",
			me, k.Label, title, t.Start.In(workLocation).Format("02.01. 15:04"), mcpClock(t.End), durationText(t.minutes())))
	}
	return missing, nil
}

// ── Werkzeuge ───────────────────────────────────────────────

// mcpTimeDay: eigene Buchungen, Lücken und Tätigkeiten – derselbe Weg wie das Fenster „Zeit manuell erfassen“.
func (h *Handler) mcpTimeDay(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	today, _ := timeDayBounds(time.Now())
	day := today
	if v := a.Str("date"); v != "" {
		if day, err = time.ParseInLocation("2006-01-02", v, workLocation); err != nil {
			return "", errors.New("Datum als JJJJ-MM-TT angeben.")
		}
	}
	if day.After(today) {
		return "", errors.New("Tage in der Zukunft lassen sich nicht buchen.")
	}
	type entry struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Title    string `json:"title"`
		Kind     string `json:"kind"`
		Running  bool   `json:"running,omitempty"`
		Pending  bool   `json:"unconfirmed,omitempty"`
		Terminal bool   `json:"terminal,omitempty"`
	}
	type dayOut struct {
		Date    string       `json:"date"`
		Entries []entry      `json:"entries"`
		Free    []timeDayGap `json:"free"`
		Note    string       `json:"note,omitempty"`
	}
	days := []dayOut{}
	var activities []activityGroup
	for i, n := 0, a.Int("days", 1, 1, mcpTimeDaysMax); i < n && !day.After(today); i, day = i+1, day.AddDate(0, 0, 1) {
		req := r.Clone(r.Context())
		req.URL = &url.URL{Path: "/time/day", RawQuery: url.Values{"d": {day.Format("2006-01-02")}}.Encode()}
		rec := &mcpRecorder{code: http.StatusOK, header: http.Header{}}
		h.TimeDayWeb(rec, req)
		var res timeDayResp
		if rec.code != http.StatusOK || json.Unmarshal(rec.body.Bytes(), &res) != nil {
			return "", errors.New("Die eigenen Zeiten konnten nicht gelesen werden – bitte später erneut versuchen.")
		}
		o := dayOut{Date: res.Day, Entries: []entry{}, Free: res.Free}
		for _, e := range res.Entries {
			o.Entries = append(o.Entries, entry{e.From, e.To, mcpPlain(e.Title), e.Kind, e.Running, e.Pending, e.Terminal})
		}
		if res.DST {
			o.Note = "Tag mit Zeitumstellung: freie Zeiten werden nicht berechnet."
		}
		activities = res.Activities
		days = append(days, o)
	}
	out := map[string]any{"days": days, "activities": activities}
	open, err := h.mcpBookingOpen(r.Context(), getUser(r).ID, mcpProposalTime, "")
	if err != nil {
		return "", errors.New("Die wartenden Vorschläge konnten nicht gelesen werden – bitte später erneut versuchen.")
	}
	waiting := []map[string]string{}
	for id, p := range open {
		if p.Time != nil {
			waiting = append(waiting, map[string]string{"from": p.Time.Start.In(workLocation).Format(mcpTimeLayout), "to": p.Time.End.In(workLocation).Format(mcpTimeLayout),
				"url": h.mcpBookingURL(r, id)})
		}
	}
	out["waiting_for_confirmation"] = waiting
	b, err := json.Marshal(out)
	return string(b), err
}

func (h *Handler) mcpTimeBook(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	t := timeProposal{Kind: a.Str("type"), ID: strings.ToLower(a.Str("id")), Text: a.Str("text"), Activity: strings.ToLower(a.Str("activity_id")),
		Colleagues: assignees.Normalize(a.StrList("colleagues"))}
	if !timeRefKnown(t.Kind) && !timetracking.ValidTarget(t.Kind) {
		return "", errors.New("Bitte type angeben: fault, ticket, task, maintenance, plant (Anlage), it_asset (IT-Gerät) oder other (Sonstiges mit text).")
	}
	if t.Kind == timetracking.TargetOther {
		t.ID = ""
	} else if !isUUIDString(t.ID) {
		return "", errors.New("Bitte die Kennung des Ziels angeben (id aus search). Nichts gebucht.")
	}
	for _, x := range []struct {
		key, name string
		dst       *time.Time
	}{{"start", "Beginn", &t.Start}, {"end", "Ende", &t.End}} {
		v := a.Str(x.key)
		if v == "" {
			return "", errors.New(x.name + " fehlt (" + x.key + "). Die Person fragen, von wann bis wann – nie schätzen. Freie Zeiten nennt time_day. Nichts gebucht.")
		}
		if *x.dst, err = time.ParseInLocation(mcpTimeLayout, v, workLocation); err != nil {
			return "", errors.New(x.name + " als JJJJ-MM-TTTHH:MM angeben (" + x.key + "). Nichts gebucht.")
		}
	}
	if t.Start.Before(correctMonthStart()) {
		return "", errors.New("Über die KI wird nur im laufenden Monat gebucht. Ältere Zeiten bitte im PDH klären. Nichts gebucht.")
	}
	if err := h.mcpTimePlan(r, t); err != nil {
		return "", err
	}
	if !a.Bool("confirm_same_day") {
		same, err := h.timeSameDay(r, t, "")
		if err != nil {
			componentLog("mcp").Error().Err(err).Msg("zeiten desselben tages lesen")
			return "", errors.New("Die eigenen Zeiten konnten nicht gelesen werden – bitte später erneut versuchen. Nichts gebucht.")
		}
		if len(same) > 0 {
			return "", &mcpDetailError{msg: "Auf dieses Ziel gibt es an dem Tag schon eigene Zeit. Nichts gebucht.",
				detail: "Vorhanden: " + strings.Join(same, ", ") + ". Die Person fragen, ob die neue Zeit zusätzlich ist, und dann mit confirm_same_day=true senden."}
		}
	}
	id, err := h.mcpTimeAdd(r, mcpAreaTime, t)
	if err != nil {
		return "", err
	}
	if t.link() != "" {
		mcpAddRef(r, t.link())
	}
	return mcpBookingAnswer(h.mcpBookingURL(r, id), "Vorschlag angelegt. Die Zeit ist noch NICHT gebucht – die Person muss ihn innerhalb von 24 Stunden im PDH bestätigen.")
}

// mcpBookingAnswer: Antwort ohne Uhrzeiten, Namen und Mengen – sie wird mit der request_id gespeichert.
func mcpBookingAnswer(url, text string) (string, error) {
	b, err := json.Marshal(map[string]any{"ok": true, "booked": false, "waiting_for_confirmation": true, "url": url, "text": text})
	return string(b), err
}

func init() {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	mcpRegister(mcpTool{Name: "time_day", ReadOnly: true, Idempotent: true, Area: mcpAreaTime, WriteKey: true,
		Description: "Eigene Zeitbuchungen der angemeldeten Person an einem Tag oder bis zu 7 Tagen, mit freien Zeiten, wählbaren Tätigkeiten und wartenden Vorschlägen. Zeiten anderer Personen sind nicht abrufbar.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"date": str("erster Tag JJJJ-MM-TT (Vorgabe heute)"),
			"days": map[string]any{"type": "integer", "minimum": 1, "maximum": mcpTimeDaysMax, "description": "Anzahl Tage ab date (1–7)"}}},
		Needs: func(h *Handler, r *http.Request) bool { return h.hasPerm(r, permMCPTime) },
		Run:   (*Handler).mcpTimeDay})
	mcpRegister(mcpTool{Name: "time_book", Write: true, WritePerm: permMCPTime, Area: mcpAreaTime, NeedID: true,
		Description: "Arbeitszeit der angemeldeten Person VORSCHLAGEN. Gebucht wird erst, wenn die Person den Vorschlag im PDH bestätigt – das immer dazusagen. " +
			"Beginn und Ende müssen von der Person kommen; bei „zwei Stunden an der Presse“ fragen, von wann bis wann, und freie Zeiten aus time_day anbieten. Nur laufender Monat, nie in der Zukunft.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"type":             map[string]any{"type": "string", "enum": append(append([]string{}, timeRefKinds...), "plant", "it_asset", "other"), "description": "Ziel: Störung, Ticket, Aufgabe, Wartung, Anlage, IT-Gerät oder Sonstiges"},
			"id":               str("Kennung des Ziels aus search (bei other weglassen)"),
			"text":             str("was gemacht wurde (bei other Pflicht)"),
			"start":            str("Beginn JJJJ-MM-TTTHH:MM (Ortszeit)"),
			"end":              str("Ende JJJJ-MM-TTTHH:MM (Ortszeit)"),
			"activity_id":      str("Tätigkeit aus time_day"),
			"colleagues":       mcpColleaguesArg,
			"confirm_same_day": map[string]any{"type": "boolean", "description": "zusätzliche Zeit auf dasselbe Ziel am selben Tag – nur nach Rückfrage bei der Person"},
		}, "required": []string{"type", "start", "end"}},
		Run: (*Handler).mcpTimeBook})
}

var (
	mcpNoPartsArg = map[string]any{"type": "boolean", "description": "kein Material verwendet, oder es ist schon als Entnahme gebucht (nur wenn die Person das sagt). Ist am Vorgang noch Material reserviert, schließt nur die Person im PDH ab"}
	mcpMinutesArg = map[string]any{"type": "integer", "description": "Arbeitszeit in Minuten; 0, wenn sie schon gebucht oder vorgeschlagen ist"}
	mcpStartArg   = map[string]any{"type": "string", "description": "Beginn der Arbeitszeit JJJJ-MM-TTTHH:MM (Ortszeit); ohne Angabe endet sie jetzt"}
)

// mcpColleaguesArg: Angabe „war dabei“ in den Werkzeugen.
var mcpColleaguesArg = map[string]any{"type": "array", "items": map[string]any{"type": "string"},
	"description": "„War dabei“: Kennungen aus work_options, nur bei Störung, Ticket, Aufgabe und Wartung und nur, wenn die Person sie nennt. Ihre Zeit entsteht unbestätigt, erst nach der Bestätigung der angemeldeten Person; jede Person bestätigt ihre Zeit selbst."}
