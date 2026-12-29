package web

// Betriebliche Pflichten (legal_company.go): „Erledigt“ mit Nachweisdatei, Dateien nachreichen und abrufen.
//
//	POST /rechtsquellen/betrieb/{id}/erledigt        done_on, result, note, rev, stand, token, file…
//	POST /rechtsquellen/betrieb/{id}/nachweis/{log}  file… an einen vorhandenen Nachweis
//	GET  /rechtsquellen/betrieb/{id}/datei/{aid}     immer als Download, mit der Sicht der Pflicht
//
// Nachweis und Dateien entstehen zusammen oder gar nicht. Ein Nachweis lässt sich nicht ändern und nicht löschen.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/maintenance"
)

var (
	errCompanyFile     = uiError("Eine Datei konnte nicht gespeichert werden, deshalb ist nichts gespeichert. Erlaubt sind Bilder, PDF, Office-Dateien, Text und CSV bis 20 MB. Bitte die Dateien noch einmal wählen.")
	errCompanyNeedFile = inField("file", uiError("Für „vollständig erledigt“ braucht diese Pflicht eine Datei als Nachweis."))
	errCompanyRead     = uiError("Die Datei konnte nicht gelesen werden – sie ist zu groß (höchstens 64 MB je Vorgang) oder die Übertragung wurde unterbrochen.")
	errCompanySource   = uiError("Die Vorschrift wurde inzwischen geändert. Bitte den neuen Stand prüfen und den Nachweis noch einmal speichern.")
	errCompanyBooked   = uiError("Dieses Formular ist schon gespeichert, aber mit anderen Angaben. Bitte unten bei den Nachweisen nachsehen. Soll es ein weiterer Nachweis sein, die Datei neu wählen und noch einmal speichern.")
	errCompanyNoDone   = uiError("Erledigen dürfen die Zuständigen und wer das Rechtskataster in dieser Abteilung bearbeitet.")
)

// companyUploadForm: Pflicht, Recht und das Formular samt Dateien – gelesen, bevor eine Transaktion beginnt.
func (h *Handler) companyUploadForm(w http.ResponseWriter, r *http.Request) (d legalDuty, ok bool) {
	if d, ok = h.companyTarget(w, r); !ok {
		return d, false
	}
	if !d.CanDone {
		http.Error(w, tr(h.requestLang(r), errCompanyNoDone.Error()), http.StatusForbidden)
		return d, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, obligationUploadMax)
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		componentLog("rechtsquellen").Warn().Err(err).Msg("nachweis: formular lesen")
		h.companyFail(w, r, d.ID, companyDoneForm{}, http.StatusBadRequest, errCompanyRead)
		return d, false
	}
	if r.MultipartForm != nil {
		delete(r.MultipartForm.File, "files") // der Anhangs-Dienst nähme sie statt „file“
	}
	return d, true
}

func companyFiles(r *http.Request) []*multipart.FileHeader {
	if r.MultipartForm == nil {
		return nil
	}
	return r.MultipartForm.File["file"]
}

// fileSum: Prüfsumme des Inhalts.
func fileSum(open func() (io.ReadCloser, error)) (string, error) {
	f, err := open()
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := sha256.New()
	_, err = io.Copy(s, f)
	return hex.EncodeToString(s.Sum(nil)), err
}

func uploadSum(fh *multipart.FileHeader) (string, error) {
	return fileSum(func() (io.ReadCloser, error) { return fh.Open() })
}

// companyDoneSum: Prüfsumme von Tag, Ergebnis, Notiz und Dateien eines Nachweises.
func companyDoneSum(f companyDoneForm, files []*multipart.FileHeader) (string, error) {
	parts := []any{f.Day, f.Result, f.Note}
	for _, fh := range files {
		sum, err := uploadSum(fh)
		if err != nil {
			componentLog("rechtsquellen").Warn().Err(err).Msg("nachweis: datei lesen")
			return "", errCompanyRead
		}
		parts = append(parts, fh.Filename, sum)
	}
	return formSum(parts...), nil
}

// companyHasFile: hängt am Nachweis schon eine Datei mit diesem Namen und Inhalt?
func companyHasFile(ctx context.Context, tx pgx.Tx, logID string, fh *multipart.FileHeader) (bool, error) {
	rows, err := tx.Query(ctx, `SELECT filepath FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND filename = $3 AND size_bytes = $4`,
		refCompanyLog, logID, fh.Filename, fh.Size)
	if err != nil {
		return false, err
	}
	paths, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(paths) == 0 {
		return false, err
	}
	sum, err := uploadSum(fh)
	if err != nil {
		return false, errCompanyRead
	}
	for _, fp := range paths {
		full, ok := obligationFilePath(fp)
		if !ok {
			continue
		}
		have, err := fileSum(func() (io.ReadCloser, error) { return os.Open(full) })
		if err != nil { // nicht lesbar: lieber doppelt speichern als eine Datei verlieren
			componentLog("rechtsquellen").Warn().Err(err).Msg("nachweis: vorhandene datei lesen")
			continue
		}
		if have == sum {
			return true, nil
		}
	}
	return false, nil
}

// companyStore führt write in einer Transaktion aus und hängt danach alle Dateien der Anfrage an den Nachweis, den write
// liefert ("" = nichts mehr zu tun). Scheitert etwas, ist weder eine Zeile noch eine Datei gespeichert.
func (h *Handler) companyStore(r *http.Request, write func(tx pgx.Tx) (logID string, err error)) error {
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) // nach dem Commit ohne Wirkung
	xid, err := obligationXID(ctx, tx)
	if err != nil {
		return err
	}
	logID, err := write(tx)
	if err != nil {
		return err
	}
	var saved []*attachments.Attachment
	if n := len(companyFiles(r)); logID != "" && n > 0 {
		saved, err = attachments.NewService(attachments.NewRepositoryTx(tx)).Upload(ctx, refCompanyLog, logID, getUser(r).ID, r)
		if err != nil || len(saved) != n {
			if err != nil {
				componentLog("rechtsquellen").Warn().Err(err).Msg("nachweis: dateien speichern")
			}
			_ = tx.Rollback(ctx) // erst die Zeilen, dann die Dateien: nie eine Zeile ohne Datei
			removeObligationFiles(obligationPaths(saved))
			return errCompanyFile
		}
	}
	if err := obligationCommit(ctx, tx); err != nil {
		_ = tx.Rollback(ctx)
		h.removeObligationFilesAfterCommitErr(ctx, xid, saved)
		return err
	}
	return nil
}

// LegalCompanyDoneWeb: POST /rechtsquellen/betrieb/{id}/erledigt
func (h *Handler) LegalCompanyDoneWeb(w http.ResponseWriter, r *http.Request) {
	d, ok := h.companyUploadForm(w, r)
	if !ok {
		return
	}
	u := getUser(r)
	f := companyDoneForm{Day: strings.TrimSpace(r.PostFormValue("done_on")), Result: r.PostFormValue("result"), Note: strings.TrimSpace(r.PostFormValue("note")), Token: r.PostFormValue("token")}
	done, derr := time.Parse(dayISO, f.Day)
	kept := false
	err := func() error {
		switch {
		case !bareUUIDRe.MatchString(f.Token):
			f.Token = ""
			return errLegalDutyChanged
		case derr != nil || f.Day > listToday().Format(dayISO):
			return inField("done_on", uiError("Bitte bei „Erledigt am“ einen Tag angeben, der nicht in der Zukunft liegt."))
		case legalLabel(companyResults, f.Result) == "":
			return inField("result", uiError("Bitte wählen, ob die Pflicht vollständig oder teilweise erledigt ist."))
		case len([]rune(f.Note)) > 2000:
			return inField("note", uiError("Ein Text ist zu lang. Bitte kürzen."))
		}
		sum, err := companyDoneSum(f, companyFiles(r))
		if err != nil {
			return err
		}
		return h.companyStore(r, func(tx pgx.Tx) (id string, err error) {
			id, kept, err = h.companyDone(r.Context(), tx, d, companyFormRev(r), r.PostFormValue("stand"), f, done, len(companyFiles(r)), sum, u.ID)
			return id, err
		})
	}()
	if err != nil {
		if errors.Is(err, errCompanyBooked) {
			f.Token = "" // eine neue Kennung: noch einmal speichern ist dann ein weiterer Nachweis
		}
		h.companyFail(w, r, d.ID, f, http.StatusConflict, err)
		return
	}
	duedate.Apply(r.Context(), h.db, duedate.LegalDuty, d.ID, true)
	ok2 := "done"
	if kept {
		ok2 = "done-kept"
	}
	http.Redirect(w, r, companyURL+"/"+d.ID+"?ok="+ok2+"#nachweise", http.StatusSeeOther)
}

// companyDone bucht den Nachweis und rechnet die nächste Frist. "" ohne Fehler: dasselbe Formular ist schon gebucht.
// kept: Die bestehende Frist bleibt, weil die gerechnete davor läge (nachgetragener alter Nachweis).
func (h *Handler) companyDone(ctx context.Context, tx pgx.Tx, d legalDuty, rev int, stand string, f companyDoneForm, done time.Time, files int, sum, uid string) (id string, kept bool, err error) {
	// Vorschrift → Pflicht: Der Nachweis hält beides fest, keins darf sich bis zum Speichern ändern.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM legal_sources s JOIN legal_duties ld ON ld.source_id = s.id WHERE ld.id = $1::uuid FOR SHARE OF s`, d.ID); err != nil {
		return "", false, err
	}
	// Erst die Sperre, dann in neuer Anweisung die Kennung: Der zweite Klick wartet hier und findet den ersten.
	var now int
	var ended bool
	var last, due *time.Time
	if err := tx.QueryRow(ctx, `SELECT rev, ended_at IS NOT NULL, last_done, next_due FROM legal_duties WHERE id = $1::uuid AND scope = 'company' FOR UPDATE`, d.ID).
		Scan(&now, &ended, &last, &due); err != nil {
		return "", false, legalGone(err)
	}
	var was string
	err = tx.QueryRow(ctx, `SELECT form_sum, result = 'done' AND due_before IS NOT DISTINCT FROM due_after AND due_after IS NOT NULL FROM legal_duty_log
		WHERE token = $1::uuid AND duty_id = $2::uuid`, f.Token, d.ID).Scan(&was, &kept)
	switch {
	case err == nil && was == sum:
		return "", kept, nil
	case err == nil:
		return "", false, errCompanyBooked
	case !errors.Is(err, pgx.ErrNoRows):
		return "", false, err
	case now != rev || now != d.Rev:
		return "", false, errLegalDutyChanged
	case ended:
		return "", false, errCompanyEnded
	}
	// unter beiden Sperren neu gelesen: d stammt aus der Zeit vor dem Hochladen
	if d, err = scanLegalDuty(tx.QueryRow(ctx, legalDutySelect+` WHERE ld.id = $1::uuid`, d.ID)); err != nil {
		return "", false, legalGone(err)
	}
	switch {
	case stand != d.BasisStamp():
		return "", false, errCompanySource
	case f.Result == "done" && d.NeedsFile && files == 0:
		return "", false, errCompanyNeedFile
	}
	next, newLast := due, last
	if f.Result == "done" {
		base := done
		if !d.exactTerm() {
			if base, err = duedate.RhythmBase(ctx, tx, duedate.LegalDuty, d.ID, done); err != nil {
				return "", false, err
			}
		}
		calc := maintenance.ObligationNextDue(base, d.Months, d.MonthEnd && !d.exactTerm())
		kept = calc != nil && due != nil && calc.Before(*due)
		if last == nil || !done.Before(*last) { // ein nachgetragener älterer Nachweis ändert die Frist nicht
			newLast = &done
			if !kept {
				next = calc
			}
		}
	}
	day := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format(dayISO)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO legal_duty_log (duty_id, done_on, result, note, done_by, done_by_name, duty_title, duty_basis, due_before, due_after, token, form_sum)
		VALUES ($1::uuid, $2::date, $3, $4, NULLIF($5, '')::uuid, COALESCE((SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = NULLIF($5, '')::uuid), ''),
			$6, $7, NULLIF($8, '')::date, NULLIF($9, '')::date, $10::uuid, $11) RETURNING id::text`,
		d.ID, f.Day, f.Result, f.Note, uid, d.Title, joinSub(d.SourceTitle, d.Paragraph, d.SourceEdition), day(due), day(next), f.Token, sum).Scan(&id); err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE legal_duties SET last_done = NULLIF($2, '')::date, next_due = NULLIF($3, '')::date, `+companyMarkerSet("$3")+`, rev = rev + 1, updated_at = now() WHERE id = $1::uuid`,
		d.ID, day(newLast), day(next)); err != nil {
		return "", false, err
	}
	msg := "Erledigt am " + isoDay(f.Day)
	if f.Result == "partial" {
		msg = "Teilweise erledigt am " + isoDay(f.Day)
	}
	if kept {
		msg += " – Frist behalten, gerechnet läge sie früher"
	}
	return id, kept, writeHistory(ctx, tx, companyRef, d.ID, "done", "Nächste Frist", isoDay(day(due)), isoDay(day(next)), msg, uid)
}

// LegalCompanyProofFileWeb: POST /rechtsquellen/betrieb/{id}/nachweis/{log} – auch an einer beendeten Pflicht.
func (h *Handler) LegalCompanyProofFileWeb(w http.ResponseWriter, r *http.Request) {
	d, ok := h.companyUploadForm(w, r)
	if !ok {
		return
	}
	logID, ok := obligationUUID(chi.URLParam(r, "log"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := func() error {
		if len(companyFiles(r)) == 0 {
			return inField("file", uiError("Bitte eine Datei wählen."))
		}
		return h.companyStore(r, func(tx pgx.Tx) (string, error) {
			ctx := r.Context()
			if _, err := lockCompany(ctx, tx, d.ID, d.Rev); err != nil {
				return "", err
			}
			var known bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM legal_duty_log WHERE id = $1::uuid AND duty_id = $2::uuid)`, logID, d.ID).Scan(&known); err != nil {
				return "", err
			}
			if !known {
				return "", legalGone(pgx.ErrNoRows)
			}
			// Doppelklick: gleicher Name und gleicher Inhalt am selben Nachweis ist dieselbe Datei
			var fresh []*multipart.FileHeader
			var names []string
			for _, fh := range companyFiles(r) {
				have, err := companyHasFile(ctx, tx, logID, fh)
				if err != nil {
					return "", err
				}
				if !have {
					fresh, names = append(fresh, fh), append(names, fh.Filename)
				}
			}
			r.MultipartForm.File["file"] = fresh
			if len(fresh) == 0 {
				return "", nil
			}
			return logID, writeHistory(ctx, tx, companyRef, d.ID, "file", "Datei", "", strings.Join(names, ", "), "Datei zum Nachweis nachgereicht", getUser(r).ID)
		})
	}()
	if err != nil {
		h.companyFail(w, r, d.ID, companyDoneForm{}, http.StatusConflict, err)
		return
	}
	http.Redirect(w, r, companyURL+"/"+d.ID+"?ok=file#nachweise", http.StatusSeeOther)
}

// LegalCompanyFileWeb: GET /rechtsquellen/betrieb/{id}/datei/{aid} – Sicht auf die Pflicht und Anhang in einer Abfrage.
func (h *Handler) LegalCompanyFileWeb(w http.ResponseWriter, r *http.Request) {
	id, okID := obligationUUID(chi.URLParam(r, "id"))
	aid, okFile := obligationUUID(chi.URLParam(r, "aid"))
	if !okID || !okFile {
		obligationFileNotFound(w)
		return
	}
	var name, fp string
	sight, err := h.companySightFor(r)
	if err == nil {
		cond, args := sight.company("ld", 3)
		err = h.db.QueryRow(r.Context(), `SELECT a.filename, a.filepath FROM attachments a JOIN legal_duty_log l ON l.id = a.ref_id JOIN legal_duties ld ON ld.id = l.duty_id
			WHERE a.id = $1::uuid AND a.ref_type = 'legal_duty_log' AND ld.id = $2::uuid AND `+cond, append([]any{aid, id}, args...)...).Scan(&name, &fp)
	}
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("rechtsquellen").Error().Err(err).Msg("nachweis: datei lesen")
		}
		obligationFileNotFound(w)
		return
	}
	servePrivateFile(w, r, aid, name, fp)
}
