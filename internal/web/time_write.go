package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/timecheck"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/database"
)

// Zeiterfassung in der Oberfläche (Zeit 1): Hilfen der Web-Schicht um die Schreibstelle timecheck.
// Ablehnungen kommen mit dem Satz und 409, beendete, vergessene und gekürzte Zeiten als Hinweis in der
// Kopfzeile X-PDH-Notice (die Statusleiste zeigt ihn, pdh-app.js). Nie der Wortlaut der Datenbank.

// timeWriter: die Schreibstelle der Zeiterfassung; ohne Modul (nur Tests) eine eigene über den Pool.
func (h *Handler) timeWriter() *timecheck.Writer {
	if h.time != nil {
		if w := h.time.Writer(); w != nil {
			return w
		}
	}
	return timecheck.New(h.db)
}

// timeLockPeople sperrt mehrere Personen in einer Transaktion in fester Reihenfolge (sortierte Kennungen, ohne
// Doppelte): Zwei Transaktionen mit denselben Personen warten so aufeinander, statt sich zu verklemmen. Erst danach
// Zeilen dieser Personen lesen oder schreiben (timecheck: erst die Person, dann die Zeile).
func timeLockPeople(ctx context.Context, tx pgx.Tx, ids []string) error {
	seen := map[string]bool{}
	var list []string
	for _, id := range ids {
		k := strings.ToLower(strings.TrimSpace(id))
		if k != "" && !seen[k] {
			seen[k] = true
			list = append(list, k)
		}
	}
	sort.Strings(list)
	for _, id := range list {
		if err := timecheck.Lock(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

// timeWriteStatus: HTTP-Status für einen Fehler der Schreibstelle. Ablehnung (Auslöser, Vorprüfung) und
// „Bestätigung nötig“ (Zeit 2) 409, unbekannte oder fremde Buchung 404, schon beendet 409, sonst 500.
func timeWriteStatus(err error) int {
	var rf *database.Refusal
	var cn *timecheck.ConfirmNeeded
	switch {
	case errors.As(database.Refused(err), &rf), errors.As(err, &cn):
		return http.StatusConflict
	case errors.Is(err, timecheck.ErrNotFound), errors.Is(err, timetracking.ErrEntryNotFound):
		return http.StatusNotFound
	case errors.Is(err, timecheck.ErrNotRunning):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// timeFail: Status und Satz für eine gescheiterte Zeitbuchung – archivierter Vorgang 423 mit dem Sperrtext,
// sonst timeWriteStatus und errText (nie der Wortlaut der Datenbank).
func (h *Handler) timeFail(r *http.Request, err error) (int, string) {
	if errors.Is(err, archive.ErrArchived) {
		return http.StatusLocked, h.archiveBlockMsg(r)
	}
	code := timeWriteStatus(err)
	if code == http.StatusInternalServerError {
		// F15 (C5.w5): ein Fehler ohne Satz für Anwender (z. B. aus dem Nachlauf der Schreibstelle) – nur der
		// allgemeine Satz, die Ursache steht im Protokoll; database.UserError ließe einen Go-Fehlertext durch.
		componentLog("zeit").Error().Err(err).Msg("zeitbuchung fehlgeschlagen, allgemein gemeldet")
		return code, upperFirst(tr(h.requestLang(r), database.GeneralText))
	}
	return code, h.errText(r, err)
}

// htmxRefusalStatus: Unter htmx (HX-Request) kommt eine Ablehnung mit 200 – htmx setzt den Baustein mit dem
// Satz nur bei Erfolg ein. Die Kopfzeile X-PDH-Error (setErrHead) macht die Antwort für die Statusleiste
// trotzdem zur Ablehnung, und pdh-app.js lässt dann die after-request-Handler der Vorlage aus (kein Neuladen,
// das den Satz wieder entfernte). Ohne htmx (fetch, Schnittstelle) bleibt der Status.
func htmxRefusalStatus(r *http.Request, code int) int {
	if r.Header.Get("HX-Request") == "true" {
		return http.StatusOK
	}
	return code
}

// htmxRefusalOnly: wie htmxRefusalStatus, aber nur für eine Ablehnung (*database.Refusal) – ein echter Fehler
// (500), „nicht gefunden“ oder ein archivierter Vorgang behalten ihren Status auch unter htmx.
func htmxRefusalOnly(r *http.Request, err error, code int) int {
	var rf *database.Refusal
	if errors.As(database.Refused(err), &rf) {
		return htmxRefusalStatus(r, code)
	}
	return code
}

// timeNote: Hinweise zu einer Schreibaktion für die Person – beendete laufende Zeiten und Terminal-Arbeit,
// vergessene Zeiten (nur bis zur Regelarbeitszeit oder gar nicht gebucht), gekürzte oder nicht gebuchte
// Zeit, schon laufende Zeit. Mehrere mit Leerzeichen verbunden, "" ohne.
func timeNote(lang string, res timecheck.Result) string {
	var out []string
	for _, st := range res.Stopped {
		title := strings.TrimSpace(st.Title)
		if title == "" {
			title = "…"
		}
		switch {
		case st.Work: // gebucht mit der freien Lücke (workStopForStart); vergessene Arbeit ohne Buchung
			out = append(out, tr(lang, "Die laufende Arbeit am Terminal „%s“ wurde beendet.", title))
			if st.Stale {
				out = append(out, tr(lang, "Sie war vergessen und ist ohne Zeitbuchung beendet. Bitte unter Zeitbuchungen im Reiter „Vergessen“ nachtragen."))
			} else if st.Skipped {
				out = append(out, tr(lang, "Keine Zeit gebucht – die Zeit war schon anders gebucht."))
			} else if st.Shortened {
				out = append(out, bookedOnlyText(lang, st.Minutes))
			}
		case st.Stale && st.Skipped:
			out = append(out, tr(lang, "Die Zeit „%s“ lief seit %s und war vergessen – es wurde keine Zeit gebucht, die Zeit war schon anders gebucht. Bitte das Ende nachtragen.",
				title, timeAt(lang, st)))
		case st.Stale:
			out = append(out, tr(lang, "Die Zeit „%s“ lief seit %s und war vergessen – gebucht wurden nur %s bis zur Regelarbeitszeit. Bitte das Ende nachtragen.",
				title, timeAt(lang, st), fmtHours(st.Minutes)))
		default:
			out = append(out, tr(lang, "Die laufende Zeit „%s“ wurde beendet.", title))
			// nach dem Beginn der neuen Zeit begonnen (0 Minuten) oder auf die freie Lücke gekürzt
			if st.Skipped {
				out = append(out, tr(lang, "Keine Zeit gebucht – die Zeit war schon anders gebucht."))
			} else if st.Shortened {
				out = append(out, bookedOnlyText(lang, st.Minutes))
			}
		}
	}
	switch {
	case res.Running:
		out = append(out, tr(lang, "Die Zeit läuft schon."))
	case res.Skipped:
		out = append(out, tr(lang, "Keine Zeit gebucht – die Zeit war schon anders gebucht."))
	case res.Shortened:
		out = append(out, bookedOnlyText(lang, res.Minutes))
	}
	return strings.Join(out, " ")
}

// timeAt: Beginn einer Zeit wie in den Sätzen der Schreibstelle („Di 01.12. 07:00“), Wochentag in der Sprache.
func timeAt(lang string, st timecheck.Stopped) string {
	l := st.StartedAt.In(workLocation)
	return fmt.Sprintf("%s %02d.%02d. %02d:%02d", shortWeekday(lang, l.Weekday()), l.Day(), int(l.Month()), l.Hour(), l.Minute())
}

// timeSpanText: gebuchte Strecke in Ortszeit des Betriebs (workLocation), Wochentag in der Sprache – am selben
// Tag „Sa 05.12. 08:00–11:00“, über Tage „Fr 04.12. 22:00 – Sa 05.12. 06:00“, laufend „ab Sa 05.12. 08:00“.
func timeSpanText(lang string, s time.Time, e *time.Time) string {
	at := func(t time.Time) string {
		l := t.In(workLocation)
		return fmt.Sprintf("%s %02d.%02d. %02d:%02d", shortWeekday(lang, l.Weekday()), l.Day(), int(l.Month()), l.Hour(), l.Minute())
	}
	if e == nil {
		return tr(lang, "ab %s", at(s))
	}
	ls, le := s.In(workLocation), e.In(workLocation)
	if ls.Year() == le.Year() && ls.YearDay() == le.YearDay() {
		return fmt.Sprintf("%s–%02d:%02d", at(s), le.Hour(), le.Minute())
	}
	return at(s) + " – " + at(*e)
}

// timeFitNote: Hinweis nach dem Einpassen einer korrigierten Zeit (timecheck.FitEdit) mit der gebuchten Strecke;
// "" ohne Einpassen.
func timeFitNote(lang string, res timecheck.Result) string {
	if !res.Shortened {
		return ""
	}
	return tr(lang, "Die Zeit wurde in die freie Lücke eingepasst: gebucht ist %s.", timeSpanText(lang, res.StartedAt, res.EndedAt))
}

// timeBookedSuffix: Zusatz für einen Verlauf, der die eingegebenen Zeiten nennt – hat die Schreibstelle die Zeit
// eingepasst oder gekürzt (res.Shortened), „ (gebucht: 02.12.2026 09:00–10:00)“ mit der gebuchten Strecke
// (timeEntryText, Ortszeit), sonst "". Anwesenheit (7b), Übernahme am Gehen-Fenster (7a).
func timeBookedSuffix(res timecheck.Result) string {
	if !res.Shortened || res.Skipped {
		return ""
	}
	return " (gebucht: " + timeEntryText(res.StartedAt, res.EndedAt) + ")"
}

// setNoticeHead: Hinweis in der Kopfzeile X-PDH-Notice – für die Statusleiste (pdh-app.js zeigt ihn bei
// einer erfolgreichen Antwort und merkt ihn für die Seite nach dem Neuladen). Leer = keine Kopfzeile.
func setNoticeHead(w http.ResponseWriter, msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	w.Header().Set("X-PDH-Notice", url.PathEscape(truncateRunes(msg, 300)))
}

// timeOptsFromForm: Angaben zur Schreibaktion aus dem Formular – wer bucht, dazu für Zeit 2 Bestätigung
// (confirm=1) und Grund (heute schickt keine Seite sie; in Zeit 1 ohne Wirkung).
func timeOptsFromForm(r *http.Request, actor string) timecheck.Opts {
	return timecheck.Opts{ActorID: actor, Confirm: r.FormValue("confirm") == "1", Reason: strings.TrimSpace(r.FormValue("reason"))}
}

// keepSameMinute: Das Formular kennt nur Minuten. Steht dort dieselbe Minute wie gespeichert, gilt die
// Zeit als unverändert und die gespeicherten Sekunden bleiben – sonst würde schon eine Textänderung die Zeit
// um bis zu 59 s verschieben (und an eine direkt anschließende Buchung stoßen).
func keepSameMinute(start time.Time, end *time.Time, oldStart time.Time, oldEnd *time.Time) (time.Time, *time.Time) {
	if start.Equal(oldStart.Truncate(time.Minute)) {
		start = oldStart
	}
	if end != nil && oldEnd != nil && end.Equal(oldEnd.Truncate(time.Minute)) {
		e := *oldEnd
		end = &e
	}
	return start, end
}

// timeTitles füllt Stopped.Title der beendeten Zeitbuchungen (Text wie in der Liste, ohne den Vermerk einer
// vergessenen Zeit). Die Schreibstelle lässt Title leer; Terminal-Arbeit (Work) benennt ihr WorkStopper.
// Nicht lesbar: Title bleibt leer (der Hinweis zeigt dann „…“).
func (h *Handler) timeTitles(ctx context.Context, res *timecheck.Result) {
	if h.db == nil || res == nil {
		return
	}
	var ids []string
	for _, st := range res.Stopped {
		if st.Title == "" && !st.Work && isUUIDString(st.ID) {
			ids = append(ids, st.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, COALESCE(description, ''), target_kind FROM time_entries WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		componentLog("zeit").Warn().Err(err).Msg("titel beendeter zeiten lesen")
		return
	}
	defer rows.Close()
	titles := map[string]string{}
	for rows.Next() {
		var id, desc string
		var kind *string
		if rows.Scan(&id, &desc, &kind) != nil {
			return
		}
		desc = strings.TrimSuffix(desc, " – "+timecheck.StaleNote)
		if desc == timecheck.StaleNote {
			desc = ""
		}
		titles[strings.ToLower(id)] = (&timetracking.TimeEntry{Description: desc, TargetKind: kind}).DisplayTitle()
	}
	for i := range res.Stopped {
		if t, ok := titles[strings.ToLower(res.Stopped[i].ID)]; ok && res.Stopped[i].Title == "" {
			res.Stopped[i].Title = t
		}
	}
}

// timeNoteFor: Titel nachlesen und den Hinweis in der Sprache der Anfrage bilden.
func (h *Handler) timeNoteFor(r *http.Request, res *timecheck.Result) string {
	h.timeTitles(r.Context(), res)
	return timeNote(h.requestLang(r), *res)
}

// bookedOnlyText: „Gebucht wurden nur n Minuten …“ – bei einer Minute in der Einzahl.
func bookedOnlyText(lang string, minutes int) string {
	if minutes == 1 {
		return tr(lang, "Gebucht wurde nur 1 Minute – der Rest war schon gebucht.")
	}
	return tr(lang, "Gebucht wurden nur %d Minuten – der Rest war schon gebucht.", minutes)
}
