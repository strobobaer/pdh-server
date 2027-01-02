package web

// Geschäftsjahr-Beginn in den Firmenstammdaten (Inventur-Nachweis, B1/FE-1): Kalender mit
// „gilt ab“, nie rückwirkend; Verlauf in record_history (ref_type 'company').
// POST /infrastructure/company/fiscal, Teil der Vorlage company-panel.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// companyRefID: die Firma ist ein einziger Datensatz ohne eigene Kennung.
const companyRefID = "00000000-0000-0000-0000-000000000000"

const fiscalField = "Geschäftsjahr"

type fiscalChange struct{ Old, New, By, At string }

type companyFiscal struct {
	Loaded          bool
	Start           string // „01.01.“ – jetzt gültiger Beginn
	Label, From, To string // laufendes Geschäftsjahr
	Pending         string // vorgemerkter Beginn („01.07.“) oder ""
	PendingFrom     string // ab wann er gilt
	Day, Month      int    // Vorbelegung des Formulars
	Year            int
	Days, Months    []int
	Years           []int
	History         []fiscalChange
}

func fiscalDayMonth(month, day int) string { return fmt.Sprintf("%02d.%02d.", day, month) }

func (h *Handler) companyFiscalView(ctx context.Context) companyFiscal {
	var f companyFiscal
	if h.db == nil {
		return f
	}
	log := func(err error) {
		componentLog("firma").Warn().Err(err).Msg("geschäftsjahr laden")
	}
	var today, start, end time.Time
	var m, d int
	err := h.db.QueryRow(ctx, `
		SELECT pdh_local_day(now()), p.label, p.start_date, p.end_date, c.start_month, c.start_day
		FROM pdh_fiscal_period(now()) p,
		     LATERAL (SELECT start_month, start_day FROM company_fiscal_calendar
		              WHERE valid_from <= pdh_local_day(now()) ORDER BY valid_from DESC LIMIT 1) c`).
		Scan(&today, &f.Label, &start, &end, &m, &d)
	if err != nil {
		log(err)
		return companyFiscal{}
	}
	f.Loaded = true
	f.Start, f.From, f.To = fiscalDayMonth(m, d), start.Format("02.01.2006"), end.Format("02.01.2006")
	f.Day, f.Month, f.Year = d, m, today.Year()+1
	var from time.Time
	var pm, pd int
	err = h.db.QueryRow(ctx, `SELECT valid_from, start_month, start_day FROM company_fiscal_calendar
		WHERE valid_from > pdh_local_day(now()) ORDER BY valid_from LIMIT 1`).Scan(&from, &pm, &pd)
	switch {
	case err == nil:
		f.Pending, f.PendingFrom = fiscalDayMonth(pm, pd), from.Format("02.01.2006")
		f.Day, f.Month, f.Year = pd, pm, from.Year()
	case !errors.Is(err, pgx.ErrNoRows):
		log(err)
	}
	for i := 1; i <= 28; i++ {
		f.Days = append(f.Days, i)
	}
	for i := 1; i <= 12; i++ {
		f.Months = append(f.Months, i)
	}
	for i := 0; i <= 5; i++ {
		f.Years = append(f.Years, today.Year()+i)
	}
	rows, err := h.db.Query(ctx, `
		SELECT COALESCE(r.old_value, ''), COALESCE(r.new_value, ''),
		       COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), r.created_at
		FROM record_history r LEFT JOIN users u ON u.id = r.created_by
		WHERE r.ref_type = 'company' AND r.ref_id = $1::uuid AND r.field_name = $2
		ORDER BY r.created_at DESC LIMIT 20`, companyRefID, fiscalField)
	if err != nil {
		log(err)
		return f
	}
	defer rows.Close()
	for rows.Next() {
		var c fiscalChange
		var at time.Time
		if rows.Scan(&c.Old, &c.New, &c.By, &at) == nil {
			c.At = at.Local().Format("02.01.2006 15:04")
			f.History = append(f.History, c)
		}
	}
	return f
}

// errFiscalInput: Ablehnung mit Text für den Anwender; alle anderen Fehler sind technisch.
type errFiscalInput struct{ text string }

func (e errFiscalInput) Error() string { return e.text }

// saveFiscalStart merkt den neuen Beginn ab year vor und ersetzt eine noch nicht geltende
// Vormerkung. Entspricht er dem geltenden Beginn, wird nur die Vormerkung zurückgenommen.
func (h *Handler) saveFiscalStart(ctx context.Context, lang string, day, month, year int, userID string) (string, error) {
	if h.db == nil {
		return "", errors.New("keine Datenbank")
	}
	if day < 1 || day > 28 || month < 1 || month > 12 {
		return "", errFiscalInput{tr(lang, "Bitte Tag (1 bis 28) und Monat wählen.")}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE company_fiscal_calendar IN EXCLUSIVE MODE`); err != nil {
		return "", err
	}
	var today time.Time
	var curM, curD int
	if err := tx.QueryRow(ctx, `SELECT d.today, c.start_month, c.start_day FROM company_fiscal_calendar c,
		(SELECT pdh_local_day(clock_timestamp()) AS today) d
		WHERE c.valid_from <= d.today ORDER BY valid_from DESC LIMIT 1`).Scan(&today, &curM, &curD); err != nil {
		return "", err
	}
	var pendingFrom time.Time
	var pm, pd int
	err = tx.QueryRow(ctx, `SELECT valid_from, start_month, start_day FROM company_fiscal_calendar
		WHERE valid_from > $1 ORDER BY valid_from LIMIT 1`, today).Scan(&pendingFrom, &pm, &pd)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	pending := err == nil
	old := fiscalDayMonth(curM, curD)
	if pending {
		old = fiscalDayMonth(pm, pd) + " ab " + pendingFrom.Format("02.01.2006")
	}
	keep := month == curM && day == curD
	from := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	switch {
	case keep && !pending:
		return "", errFiscalInput{fmt.Sprintf(tr(lang, "Das Geschäftsjahr beginnt bereits am %s"), fiscalDayMonth(curM, curD))}
	case !keep && (year > today.Year()+10 || !from.After(today)):
		return "", errFiscalInput{tr(lang, "„Gilt ab“ muss in der Zukunft liegen – das Geschäftsjahr wird nie rückwirkend geändert.")}
	case !keep && pending && month == pm && day == pd && from.Equal(pendingFrom):
		return "", errFiscalInput{tr(lang, "Genau diese Änderung ist bereits vorgemerkt.")}
	}
	// nur Vormerkungen, die noch nicht gelten – vergangene Einträge bleiben unberührt
	if _, err := tx.Exec(ctx, `DELETE FROM company_fiscal_calendar WHERE valid_from > $1`, today); err != nil {
		return "", err
	}
	next := fiscalDayMonth(month, day)
	msg := tr(lang, "Die vorgemerkte Änderung des Geschäftsjahrs ist zurückgenommen.")
	if !keep {
		if _, err := tx.Exec(ctx, `INSERT INTO company_fiscal_calendar (valid_from, start_month, start_day)
			VALUES ($1, $2, $3)`, from, month, day); err != nil {
			return "", err
		}
		next += " ab " + from.Format("02.01.2006")
		msg = fmt.Sprintf(tr(lang, "Gespeichert: Der neue Beginn %s gilt ab %s."), fiscalDayMonth(month, day), from.Format("02.01.2006"))
	}
	var by any
	if userID != "" {
		by = userID
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('company', $1::uuid, 'updated', $2, $3, $4, $5, $6::uuid)`,
		companyRefID, fiscalField, old, next, fiscalField+": "+old+" → "+next, by); err != nil {
		return "", err
	}
	return msg, tx.Commit(ctx)
}

// CompanyFiscalSaveWeb: POST /infrastructure/company/fiscal
func (h *Handler) CompanyFiscalSaveWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.canEditCompany(r) {
		http.Error(w, "keine berechtigung – „Firmenstammdaten bearbeiten“ muss überall gelten, nicht nur in einer Abteilung", http.StatusForbidden)
		return
	}
	num := func(k string) int { n, _ := strconv.Atoi(r.FormValue(k)); return n }
	uid := ""
	if u := getUser(r); u != nil {
		uid = u.ID
	}
	msg, err := h.saveFiscalStart(r.Context(), lang, num("day"), num("month"), num("year"), uid)
	errText := ""
	if err != nil {
		var in errFiscalInput
		if errors.As(err, &in) {
			errText = in.text
		} else {
			componentLog("firma").Error().Err(err).Msg("geschäftsjahr speichern")
			errText = tr(lang, "Nicht gespeichert – bitte erneut versuchen.")
		}
		msg = ""
	}
	h.renderCompanyPanel(w, h.companyPanel(r, h.company(r.Context()), msg, errText))
}
