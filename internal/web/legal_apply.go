package web

// Rechtskataster: eine Pflicht auf Anlagen anwenden (Etappe 2).
//
//	GET  /rechtsquellen/pflicht/{id}/anwenden   Anlagen ankreuzen und Angaben für alle
//	POST  … schritt=vorschau                    je Anlage: neu anlegen, zuordnen oder überspringen (schreibt nichts)
//	POST  … schritt=anlegen                     anlegen und zuordnen
//
// Es entstehen gewöhnliche Prüfpflichten. Sperre auf der Pflicht und INSERT nur, wenn die Anlage sie noch nicht hat:
// Doppelklick, Wiederholung und zwei Personen gleichzeitig legen nichts doppelt an. An vorhandenen Prüfpflichten
// ändert „zuordnen“ nur die Verknüpfung. Das Recht wird je Anlage geprüft, beim Anlegen noch einmal.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/maintenance"
)

func legalApplyURL(id string) string { return legalURL + "/pflicht/" + id + "/anwenden" }

// canApplyDuties: darf irgendwo Prüfpflichten anlegen; je Anlage prüft obligationRightsFn.
func (h *Handler) canApplyDuties(r *http.Request) bool {
	return h.canLegalView(r) && h.canViewInfra(r) && h.canInfraObligations(r)
}

// legalPlant: eine Anlage der Auswahl und der Vorschau.
type legalPlant struct {
	ID, Name, Path, TypeLabel string
	Has                       bool // hat diese Pflicht schon
	Checked                   bool
	Same                      bool // gleicher Titel ist schon da
	Options                   []legalPlantOption
	Longer                    []legalLonger
	Choice                    string // neu, skip oder legalLinkChoice
}

type legalPlantOption struct{ Value, Label string }

// legalLinkChoice: Wahl „vorhandene zuordnen“ mit der Bezeichnung, die die Vorschau gezeigt hat (o:<Kennung>:<Prüfsumme>).
func legalLinkChoice(oid, title string) string {
	sum := sha256.Sum256([]byte(title))
	return "o:" + oid + ":" + hex.EncodeToString(sum[:8])
}

// legalLinkID: Kennung der Prüfpflicht aus der Wahl; leer = keine Zuordnung.
func legalLinkID(choice string) string {
	rest, ok := strings.CutPrefix(choice, "o:")
	id, _, _ := strings.Cut(rest, ":")
	if !ok || !bareUUIDRe.MatchString(id) {
		return ""
	}
	return strings.ToLower(id) // die Datenbank liefert Kleinbuchstaben; sonst ginge der Vergleich ins Leere
}

// legalApplyForm: Angaben, die für alle gewählten Anlagen gelten.
type legalApplyForm struct {
	Months, Remind       string
	LastDone, NextDue    string // JJJJ-MM-TT
	Inspector, Person    string
	MonthEnd, CreateTask bool
	months, remind       int
	last, next           *time.Time
}

type LegalApplyData struct {
	BaseData
	Duty        legalDuty
	Form        legalApplyForm
	Plants      []legalPlant
	People      []UserOption
	Preview     bool
	Longer      bool // Turnus länger als die Pflicht nennt
	NoDate      bool // ohne Frist: es wird nicht erinnert
	NewCount    int
	DueText     string
	PersonName  string
	Error, Info string
	ErrorField  string
}

func parseLegalApply(v url.Values, d legalDuty) (legalApplyForm, error) {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	f := legalApplyForm{Months: get("interval_months"), Remind: get("remind_days"), LastDone: get("last_done"), NextDue: get("next_due"),
		Inspector: get("inspector"), Person: get("responsible_to"), MonthEnd: get("month_end") != "", CreateTask: get("create_task") != ""}
	var err error
	if f.months, err = strconv.Atoi(f.Months); err != nil || f.months < 0 || f.months > 240 {
		return f, inField("interval_months", uiError("Bitte den Turnus angeben: 0 bis 240 Monate (0 = einmalig)."))
	}
	if f.remind, err = strconv.Atoi(f.Remind); err != nil || f.remind < 0 || f.remind > 365 {
		return f, inField("remind_days", uiError("Die Erinnerung ist eine Zahl von 0 bis 365 Tagen."))
	}
	if len([]rune(f.Inspector)) > 200 {
		return f, inField("inspector", uiError("Ein Text ist zu lang. Bitte kürzen."))
	}
	if f.Person != "" && !bareUUIDRe.MatchString(f.Person) {
		return f, inField("responsible_to", uiError("Bitte eine Person aus der Liste wählen."))
	}
	if f.last, err = parseISODate(f.LastDone); err == nil {
		f.next, err = parseISODate(f.NextDue)
	}
	if err != nil {
		return f, err
	}
	if f.last != nil && f.last.Format("2006-01-02") > listToday().Format("2006-01-02") {
		return f, inField("last_done", uiError("„Zuletzt erledigt“ kann nicht in der Zukunft liegen."))
	}
	if !obligationHasOrders(d.Kind) { // wie im Formular der Anlage: nur Prüfung und Wechsel
		f.CreateTask, f.MonthEnd = false, false
	}
	if f.next == nil && f.last != nil {
		f.next = maintenance.ObligationNextDue(*f.last, f.months, f.MonthEnd)
	} else if f.next != nil && f.MonthEnd {
		end := maintenance.MonthEnd(*f.next)
		f.next = &end
	}
	if f.next != nil && f.last != nil && f.next.Before(*f.last) {
		return f, inField("next_due", uiError("Die nächste Fälligkeit liegt vor „Zuletzt erledigt“. Bitte prüfen."))
	}
	return f, nil
}

// legalPlants: Anlagen, an denen die Person diese Art von Prüfpflicht anlegen darf (Baumreihenfolge).
func (h *Handler) legalPlants(r *http.Request, d legalDuty) ([]legalPlant, error) {
	ctx, u := r.Context(), getUser(r)
	tree, err := h.infraTreeForErr(r)
	if err != nil {
		return nil, err
	}
	flat := infraFlat(tree)
	var open []string
	for _, n := range flat {
		if !n.Locked {
			open = append(open, n.ID)
		}
	}
	allowed, err := h.infraScopeAllowed(ctx, u, open, "infrastructure.obligations", "infrastructure.edit")
	if err != nil {
		return nil, err
	}
	has, err := h.legalPlantsWith(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	var out []legalPlant
	for _, n := range flat {
		if allowed[n.ID] && !n.Locked {
			out = append(out, legalPlant{ID: n.ID, Name: n.Name, Path: n.Path, TypeLabel: n.TypeLabel, Has: has[n.ID]})
		}
	}
	return out, nil
}

func (h *Handler) legalPlantsWith(ctx context.Context, duty string) (map[string]bool, error) {
	rows, err := h.db.Query(ctx, `SELECT DISTINCT o.infrastructure_id::text FROM infra_obligations o WHERE o.legal_duty_id = $1::uuid AND `+obligationNotSuperseded("o"), duty)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// legalPlantChoices ergänzt die gewählten Anlagen um die Möglichkeiten der Vorschau: vorhandene Prüfpflichten
// derselben Art ohne Verknüpfung lassen sich zuordnen; bei gleichem Titel ist „überspringen“ vorgewählt.
func (h *Handler) legalPlantChoices(r *http.Request, lang string, d legalDuty, plants []legalPlant) error {
	at, ids := map[string]int{}, []string{}
	for i, p := range plants {
		at[p.ID] = i
		ids = append(ids, p.ID)
		plants[i].Choice = "neu"
	}
	rows, err := h.db.Query(r.Context(), `SELECT o.id::text, o.infrastructure_id::text, o.title, COALESCE(to_char(o.next_due, 'DD.MM.YYYY'), ''), lower(btrim(o.title)) = lower(btrim($3))
		FROM infra_obligations o WHERE o.infrastructure_id = ANY($1::uuid[]) AND o.kind = $2 AND o.legal_duty_id IS NULL AND `+obligationNotSuperseded("o")+`
		ORDER BY 5 DESC, o.title, o.id`, ids, d.Kind, d.Title)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, plant, title, due string
		var same bool
		if err := rows.Scan(&id, &plant, &title, &due, &same); err != nil {
			return err
		}
		p := &plants[at[plant]]
		if same {
			p.Same, p.Choice = true, "skip"
		}
		label := tr(lang, "Vorhandene zuordnen") + ": " + title
		if due != "" {
			label += " (" + tr(lang, "fällig") + " " + due + ")"
		}
		p.Options = append(p.Options, legalPlantOption{legalLinkChoice(id, title), label})
	}
	return rows.Err()
}

// legalApplyGate: Rechte und Pflicht; false = schon beantwortet.
func (h *Handler) legalApplyGate(w http.ResponseWriter, r *http.Request) (legalDuty, bool) {
	lang := h.requestLang(r)
	if !h.canApplyDuties(r) {
		http.Error(w, tr(lang, "Keine Berechtigung: Zum Anwenden brauchst du das Recht, Prüfpflichten an Anlagen zu pflegen, und die Sicht auf das Rechtskataster."), http.StatusForbidden)
		return legalDuty{}, false
	}
	d, err := h.legalDutyByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return d, false
	}
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("pflicht lesen")
		http.Error(w, tr(lang, "Die Pflicht konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
		return d, false
	}
	if !d.Usable() {
		h.renderLegalPage(w, r, legalView{sel: d.SourceID, status: http.StatusConflict, err: tr(lang, plainErr(errLegalNotForUs))})
		return d, false
	}
	return d, true
}

func (h *Handler) renderLegalApply(w http.ResponseWriter, r *http.Request, d LegalApplyData, status int) {
	ctx := r.Context()
	d.BaseData = h.baseData(r, "legal", "Pflicht auf Anlagen anwenden", "Wissen")
	l := func(s string) string { return tr(d.Lang, s) }
	people, err := h.legalPeople(ctx)
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("personen lesen")
	}
	d.People = people
	for _, p := range people {
		if p.ID == d.Form.Person {
			d.PersonName = p.Name
		}
	}
	back := ribbonItem{Key: "legal-back", Label: l("Zur Pflicht"), Icon: "ti-arrow-left", Href: legalURL + "?id=" + d.Duty.SourceID}
	attachAreaFrame(&d.BaseData, &areaFrame{Key: "legal", Acts: pageActs{Band: []ribbonGroup{{Label: l("Kataster"), Items: []ribbonItem{back}}}}})
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "legal_apply", d)
}

// LegalApplyPage: GET /rechtsquellen/pflicht/{id}/anwenden
func (h *Handler) LegalApplyPage(w http.ResponseWriter, r *http.Request) {
	duty, ok := h.legalApplyGate(w, r)
	if !ok {
		return
	}
	d := LegalApplyData{Duty: duty, Form: legalApplyForm{Months: duty.MonthsText(), Remind: strconv.Itoa(duty.Remind), Inspector: duty.Inspector,
		Person: duty.ResponsibleID, MonthEnd: duty.MonthEnd}}
	var err error
	if d.Plants, err = h.legalPlants(r, duty); err != nil {
		h.legalApplyFail(w, r, d, err)
		return
	}
	h.renderLegalApply(w, r, d, http.StatusOK)
}

// legalPersonValid: Wer nicht (mehr) aktiv ist, bekommt keine Erinnerung – das fällt sonst niemandem auf.
func (h *Handler) legalPersonValid(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	people, err := h.legalPeople(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(people, func(p UserOption) bool { return p.ID == id }) {
		return nil
	}
	return inField("responsible_to", uiError("Die verantwortliche Person ist nicht mehr aktiv oder gibt es nicht mehr. Bitte eine andere wählen."))
}

func (h *Handler) legalApplyFail(w http.ResponseWriter, r *http.Request, d LegalApplyData, err error) {
	componentLog("rechtsquellen").Error().Err(err).Msg("pflicht anwenden")
	d.Error = tr(h.requestLang(r), "Die Anlagen konnten gerade nicht gelesen werden. Bitte später erneut versuchen.")
	h.renderLegalApply(w, r, d, http.StatusInternalServerError)
}

// LegalApplyWeb: POST /rechtsquellen/pflicht/{id}/anwenden (schritt=vorschau|anlegen)
func (h *Handler) LegalApplyWeb(w http.ResponseWriter, r *http.Request) {
	duty, ok := h.legalApplyGate(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	d := LegalApplyData{Duty: duty}
	form, ferr := parseLegalApply(r.PostForm, duty)
	d.Form = form
	if ferr == nil {
		ferr = h.legalPersonValid(r.Context(), form.Person)
	}
	all, err := h.legalPlants(r, duty)
	if err != nil {
		h.legalApplyFail(w, r, d, err)
		return
	}
	var chosen []legalPlant
	for i := range all {
		if slices.Contains(r.PostForm["anlage"], all[i].ID) && !all[i].Has {
			all[i].Checked = true
			chosen = append(chosen, all[i])
		}
	}
	if r.PostFormValue("schritt") == "anlegen" {
		// auch Anlagen, die inzwischen versorgt sind: das Ergebnis nennt sie als übersprungen
		h.legalApplyWrite(w, r, d, chosen, ferr)
		return
	}
	if ferr == nil && len(chosen) == 0 {
		ferr = inField("anlage", uiError("Bitte mindestens eine Anlage ankreuzen."))
	}
	if ferr != nil {
		d.Plants, d.Error, d.ErrorField = all, tr(lang, plainErr(ferr)), errField(ferr)
		h.renderLegalApply(w, r, d, http.StatusBadRequest)
		return
	}
	h.legalApplyPreview(w, r, d, chosen, nil)
}

// legalApplyPreview zeigt die Vorschau. why = Ablehnung beim Anlegen: Die Vorschau kommt mit Meldung wieder, Auswahl und
// Haken bleiben, wie sie waren.
func (h *Handler) legalApplyPreview(w http.ResponseWriter, r *http.Request, d LegalApplyData, chosen []legalPlant, why error) {
	lang, duty, form := h.requestLang(r), d.Duty, d.Form
	if err := h.legalPlantChoices(r, lang, duty, chosen); err != nil {
		h.legalApplyFail(w, r, d, err)
		return
	}
	if err := h.legalMarkLonger(r.Context(), lang, duty, chosen); err != nil {
		h.legalApplyFail(w, r, d, err)
		return
	}
	status := http.StatusOK
	if why != nil {
		status, d.Error, d.ErrorField = http.StatusConflict, tr(lang, plainErr(why)), errField(why)
		for i := range chosen {
			chosen[i].keep(r.PostForm)
		}
	}
	for _, p := range chosen {
		if p.Choice == "neu" {
			d.NewCount++
		}
	}
	d.Plants, d.Preview = chosen, true
	d.Longer = duty.Months > 0 && (form.months > duty.Months || form.months == 0)
	if d.NoDate = form.next == nil; !d.NoDate {
		d.DueText = form.next.Format("02.01.2006")
	}
	h.renderLegalApply(w, r, d, status)
}

// keep übernimmt Wahl und Haken aus der abgeschickten Vorschau, soweit es die Möglichkeit noch gibt.
func (p *legalPlant) keep(v url.Values) {
	was := v.Get("wahl_" + p.ID)
	if was == "skip" || was == map[bool]string{false: "neu", true: "zusatz"}[p.Same] ||
		slices.ContainsFunc(p.Options, func(o legalPlantOption) bool { return o.Value == was }) {
		p.Choice = was
	}
	for i, l := range p.Longer {
		p.Longer[i].Confirmed = v.Get(legalLongerField(l.ID)) == "1"
	}
}

// legalApplyWrite: ferr = Fehler der gemeinsamen Angaben, chosen = angekreuzte Anlagen, die die Pflicht noch nicht haben.
func (h *Handler) legalApplyWrite(w http.ResponseWriter, r *http.Request, d LegalApplyData, chosen []legalPlant, ferr error) {
	lang, ctx, uid, duty, f := h.requestLang(r), r.Context(), getUser(r).ID, d.Duty, d.Form
	fail := func(err error) {
		if strings.HasPrefix(errField(err), legalLongerField("")) && len(chosen) > 0 { // es fehlt nur ein Haken
			h.legalApplyPreview(w, r, d, chosen, err)
			return
		}
		h.renderLegalPage(w, r, legalView{sel: duty.SourceID, status: http.StatusConflict, err: tr(lang, plainErr(err)), field: errField(err)})
	}
	unconfirmed := h.legalUnconfirmed(r, duty)
	if ferr == nil {
		ferr = legalLongerConfirmed(ctx, h.db, duty, unconfirmed)
	}
	if ferr != nil {
		fail(ferr)
		return
	}
	// nur Anlagen mit Recht; eine fremde oder erfundene Kennung zählt als abgelehnt
	type todo struct{ plant, choice string }
	var list []todo
	denied, adds := 0, false
	seen := map[string]bool{}
	for _, id := range r.PostForm["anlage"] {
		if seen[id] {
			continue
		}
		seen[id] = true
		choice := r.PostFormValue("wahl_" + id)
		if choice == "skip" {
			list = append(list, todo{id, choice})
			continue
		}
		if !bareUUIDRe.MatchString(id) || !h.obligationRightsFn(r, id)(duty.Kind).Edit {
			denied++
			continue
		}
		adds = adds || choice == "neu" || choice == "zusatz"
		list = append(list, todo{id, choice})
	}
	if len(list)+denied == 0 {
		fail(uiError("Bitte mindestens eine Anlage ankreuzen."))
		return
	}
	// feste Reihenfolge der Sperren: Zwei Personen mit überlappender Auswahl blockieren sich nicht gegenseitig
	slices.SortFunc(list, func(a, b todo) int { return strings.Compare(a.plant, b.plant) })
	// freier Tag bei einer von Hand eingetragenen Frist: eine Rückfrage für alle Anlagen
	var check duedate.HandResult
	if adds && f.next != nil && f.NextDue != "" {
		people := []string{}
		if f.Person != "" {
			people = append(people, f.Person)
		}
		var ok bool
		if check, ok = h.askDay(w, r, duedate.HandInput{RefType: duedate.Obligation, People: people, Day: *f.next}); !ok {
			return
		}
		if y, m, day := check.Day.Date(); !check.Day.Equal(duedate.Day(*f.next)) {
			use := time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
			f.next = &use
		}
	}
	created, linked, skipped, renamed := 0, 0, 0, 0
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		created, linked, skipped, renamed = 0, 0, 0, 0
		now, err := lockLegalDuty(ctx, tx, duty.ID)
		switch {
		case err != nil:
			return err
		case now.Kind != duty.Kind || now.Stamp != r.PostFormValue("stand"): // Rechte und Vorschau galten dem vorigen Stand
			return errLegalDutyChanged
		case !now.Usable:
			return errLegalNotForUs
		}
		// Danach die Anlagen, dann erst die Prüfpflichten: Wer eine Anlage gerade stilllegt, ist vorher fertig
		var plants []string
		for _, t := range list {
			if t.choice != "skip" {
				plants = append(plants, t.plant)
			}
		}
		rows, err := tx.Query(ctx, `SELECT id::text FROM infrastructure WHERE id = ANY($1::uuid[]) AND active ORDER BY id FOR SHARE`, plants)
		if err != nil {
			return err
		}
		active, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		// Zuletzt die gewählten Prüfpflichten: Der Abstand kann seit der ersten Prüfung länger geworden sein
		if len(unconfirmed) > 0 {
			if _, err := tx.Exec(ctx, `SELECT 1 FROM infra_obligations WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, unconfirmed); err != nil {
				return err
			}
			if err := legalLongerConfirmed(ctx, tx, duty, unconfirmed); err != nil {
				return err
			}
		}
		for _, t := range list {
			if t.choice == "skip" || !slices.Contains(active, t.plant) {
				skipped++
				continue
			}
			var oid, msg string
			var err error
			switch {
			case t.choice == "neu" || t.choice == "zusatz":
				// „neu“ legt nicht an, wenn inzwischen eine Prüfpflicht mit demselben Titel da ist
				err = tx.QueryRow(ctx, `INSERT INTO infra_obligations (infrastructure_id, kind, title, basis, inspector, interval_months, last_done, next_due, remind_days,
						responsible_to, created_by, create_task, month_end, legal_duty_id)
					SELECT i.id, ld.kind, ld.title, left(ld.paragraph, 200), $3, $4, $5, $6, $7, NULLIF($8, '')::uuid, NULLIF($9, '')::uuid, $10, $11, ld.id
					FROM infrastructure i JOIN legal_duties ld ON ld.id = $2::uuid
					WHERE i.id = $1::uuid
					  AND NOT EXISTS (SELECT 1 FROM infra_obligations o WHERE o.infrastructure_id = i.id AND `+obligationNotSuperseded("o")+`
					      AND (o.legal_duty_id = ld.id OR (NOT $12::bool AND o.kind = ld.kind AND lower(btrim(o.title)) = lower(btrim(ld.title)))))
					RETURNING id::text`, t.plant, duty.ID, f.Inspector, f.months, f.last, f.next, f.remind, f.Person, uid, f.CreateTask, f.MonthEnd, t.choice == "zusatz").Scan(&oid)
				msg = "Aus dem Rechtskataster angelegt: " + duty.Title
				if err == nil {
					created++
					err = rememberDay(ctx, tx, duedate.Obligation, oid, check, uid)
				}
			case legalLinkID(t.choice) != "":
				// Unter der Sperre vergleichen: Wer die Prüfpflicht seit der Vorschau umbenannt hat, meint vielleicht etwas anderes
				link, title := legalLinkID(t.choice), ""
				if err = tx.QueryRow(ctx, `SELECT title FROM infra_obligations WHERE id = $1::uuid AND infrastructure_id = $2::uuid FOR UPDATE`, link, t.plant).Scan(&title); err == nil && legalLinkChoice(link, title) != t.choice {
					renamed++
					continue
				}
				if err != nil {
					break
				}
				err = tx.QueryRow(ctx, `UPDATE infra_obligations o SET legal_duty_id = ld.id FROM legal_duties ld
					WHERE o.id = $1::uuid AND o.infrastructure_id = $2::uuid AND ld.id = $3::uuid AND o.kind = ld.kind AND o.legal_duty_id IS NULL AND `+obligationNotSuperseded("o")+`
					  AND NOT EXISTS (SELECT 1 FROM infra_obligations x WHERE x.infrastructure_id = o.infrastructure_id AND x.legal_duty_id = ld.id AND `+obligationNotSuperseded("x")+`)
					RETURNING o.id::text`, link, t.plant, duty.ID).Scan(&oid)
				msg = "Dem Rechtskataster zugeordnet: " + duty.Title
				if err == nil {
					linked++
				}
			default:
				err = pgx.ErrNoRows
			}
			if errors.Is(err, pgx.ErrNoRows) {
				skipped++
				continue
			}
			if err != nil {
				return err
			}
			if err := writeHistory(ctx, tx, "infrastructure", t.plant, "update", obligationKinds[duty.Kind], "", duty.Title, msg, uid); err != nil {
				return err
			}
		}
		if created+linked == 0 {
			return nil
		}
		return writeHistory(ctx, tx, legalRefType, duty.SourceID, "duty_applied", "Anlagen", "", strconv.Itoa(created+linked), "Pflicht auf Anlagen angewendet: "+duty.Title, uid)
	})
	if err != nil {
		componentLog("rechtsquellen").Error().Err(err).Msg("pflicht anwenden")
		fail(err)
		return
	}
	q := url.Values{"id": {duty.SourceID}, "ok": {"angewendet"}, "n": {strconv.Itoa(created)}, "z": {strconv.Itoa(linked)}, "u": {strconv.Itoa(skipped)}, "r": {strconv.Itoa(denied)}, "b": {strconv.Itoa(renamed)}}
	http.Redirect(w, r, legalURL+"?"+q.Encode()+"#pflicht-"+duty.ID, http.StatusSeeOther)
}

// legalAppliedText: Ergebnis des Anwendens.
func legalAppliedText(lang string, q url.Values) string {
	n := func(k string) int { v, _ := strconv.Atoi(q.Get(k)); return max(v, 0) }
	s := tr(lang, "%d neu angelegt, %d zugeordnet, %d übersprungen.", n("n"), n("z"), n("u"))
	if v := n("r"); v > 0 {
		s += " " + tr(lang, "%d ohne Recht abgelehnt.", v)
	}
	if v := n("b"); v > 0 {
		s += " " + tr(lang, "%d nicht zugeordnet, weil die Prüfpflicht seit der Vorschau umbenannt wurde.", v)
	}
	return s
}
