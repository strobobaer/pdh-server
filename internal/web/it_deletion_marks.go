package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/itdelete"
	"pdh/internal/modules/it"
)

// IT-Assets zum Löschen vormerken: gleiche Übersicht, gleicher Grund, gleiches Kennwort wie „Sofort löschen“; nach 30 Tagen
// löscht der Tageslauf das Gerät mit seinen Vorgängen. Aufheben geht bis zuletzt.
//
// Im Zweifel löscht der Lauf nicht: Er prüft Konto, Rolle und Recht der vormerkenden Person neu, verlangt den Bescheid vom Vortag und
// hält sich an das, was bestätigt wurde. Ein neuer Vorgang, ein anderes Ergebnis (gelöscht, archiviert, behalten), geänderter Inhalt (Text,
// Status, Kommentar, Datei, Zeit) oder neue Dateien und Zeiten am Gerät brauchen eine neue Bestätigung. Die Vormerkungen der übrigen Stammdaten (deletion_requests, record_state.go) kennt dieser Lauf nicht.

const itDelRunHour = 3 // Ortszeit: ab dann laufen Bescheide und Löschungen eines Tages

var errITDelNoMark = errors.New("Kein IT-Asset lässt sich vormerken. Die Gründe stehen bei den Geräten.")

func itDelDue(now time.Time) time.Time { return duedate.Day(now).AddDate(0, 0, itDelMarkDays) }

func itDelDay(t time.Time) string { return duedate.Day(t).Format("2006-01-02") }

func itDelKey(it itDelItem) string { return it.Kind + ":" + it.ID }

// confirmed: was mit dem Vormerken bestätigt ist – je Vorgang Ergebnis und Inhalt, dazu der Inhalt des Geräts.
func (p *itDelPlan) confirmed() map[string]string {
	out := map[string]string{"asset": p.Stand}
	for _, it := range p.Items {
		out[itDelKey(it)] = it.Outcome + " " + it.Stand
	}
	return out
}

// unconfirmed: warum die Planung neu bestätigt werden muss ("" = sie entspricht was). Laufende Arbeit zählt nicht: Sie hält den Lauf nur auf.
func (p *itDelPlan) unconfirmed(was map[string]string) string {
	for _, it := range p.Items {
		old, known := was[itDelKey(it)]
		outcome, stand, _ := strings.Cut(old, " ")
		switch {
		case !known:
			return "Seit der Vormerkung sind neue Vorgänge dazugekommen."
		case it.Outcome == itdelete.Blocked, it.Outcome == itdelete.Keep && outcome == itdelete.Keep:
			continue // läuft gerade bzw. bleibt wie bestätigt
		case it.Outcome != outcome:
			return "Ein Vorgang würde jetzt anders behandelt als bestätigt."
		case it.Stand != stand:
			return "Seit der Vormerkung wurde ein Vorgang geändert (Text, Status, Kommentar, Datei oder Zeit)."
		}
	}
	if p.Stand != was["asset"] {
		return "Seit der Vormerkung haben sich Dateien, Zeiten oder Kommentare am Gerät geändert."
	}
	return ""
}

// errITDelUnconfirmed: zwischen Prüfung und Auftrag geändert – das nächste Nachsehen meldet es.
var errITDelUnconfirmed = errors.New("Seit der Vormerkung geändert.")

// itDelMark merkt die Geräte einer Übersicht vor. Geprüft wird ohne freigegebene Abteilungen der Sitzung: In 30 Tagen gibt es sie nicht.
func (h *Handler) itDelMark(r *http.Request, id, reason string, now time.Time) error {
	ctx, u := r.Context(), getUser(r)
	acting, err := h.itDelActing(ctx, itDelActor{uid: u.ID, role: string(u.Role)})
	if err != nil {
		return err
	}
	list, _, err := h.itDelLoadWork(ctx, id)
	if err != nil {
		return err
	}
	due := itDelDue(now)
	type mark struct {
		a         *itDelAsset
		p         *itDelPlan
		confirmed []byte
	}
	var marks []mark
	why := map[string]string{} // Zeile → warum nicht
	for _, a := range list {
		p, err := h.itDelPlanFor(acting, a.id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			why[a.row] = itDelWhyGone
			continue
		case errors.Is(err, errITDelDenied):
			why[a.row] = itDelWhyDenied
			continue
		case err != nil:
			return err
		case p.Why != "":
			why[a.row] = p.Why
			continue
		case p.print() != a.print:
			why[a.row] = itDelWhyChanged
			continue
		}
		raw, err := json.Marshal(p.confirmed())
		if err != nil {
			return err
		}
		marks = append(marks, mark{a, p, raw})
	}
	if len(marks) == 0 {
		for row, w := range why {
			if _, err := h.db.Exec(ctx, `UPDATE it_deletion_assets SET why = $2 WHERE id = $1::uuid`, row, w); err != nil {
				return err
			}
		}
		return errITDelNoMark
	}
	slices.SortFunc(marks, func(x, y mark) int { return strings.Compare(x.a.id, y.a.id) }) // feste Sperrreihenfolge
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE it_deletions SET state = 'vorgemerkt', reason = $3, started_at = now(), finished_at = now()
			WHERE id = $1::uuid AND user_id = $2::uuid AND state = 'vorschau' AND expires_at > now()`, id, u.ID, reason)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errITDelUsed
		}
		for row, w := range why {
			if _, err := tx.Exec(ctx, `UPDATE it_deletion_assets SET state = 'bleibt', why = $2 WHERE id = $1::uuid`, row, w); err != nil {
				return err
			}
		}
		for _, m := range marks {
			var status string
			err := tx.QueryRow(ctx, `SELECT status::text FROM it_assets WHERE id = $1::uuid FOR UPDATE`, m.a.id).Scan(&status)
			if errors.Is(err, pgx.ErrNoRows) {
				if _, err := tx.Exec(ctx, `UPDATE it_deletion_assets SET state = 'bleibt', why = $2 WHERE id = $1::uuid`, m.a.row, itDelWhyGone); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			// Neu vorgemerkt zählt wieder von vorn; der Status von vor der ersten Vormerkung bleibt gemerkt.
			if _, err := tx.Exec(ctx, `INSERT INTO it_deletion_marks (asset_id, due_on, reason, prev_status, marked_by, marked_name, marked_role, confirmed)
				VALUES ($1::uuid, $2::date, $3, $4, $5::uuid, $6, $7, $8::jsonb)
				ON CONFLICT (asset_id) DO UPDATE SET due_on = EXCLUDED.due_on, reason = EXCLUDED.reason, marked_by = EXCLUDED.marked_by, marked_name = EXCLUDED.marked_name,
					marked_role = EXCLUDED.marked_role, marked_at = now(), confirmed = EXCLUDED.confirmed, told7_on = NULL, told1_on = NULL,
					version = pdh_uuid_v7(), telling_until = NULL, needs_confirm = false, hold = '', last_try = NULL`,
				m.a.id, itDelDay(due), reason, status, u.ID, ssoActorName(u), string(u.Role), string(m.confirmed)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE it_assets SET status = 'retired', updated_at = now() WHERE id = $1::uuid`, m.a.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE it_deletion_assets SET state = 'vorgemerkt' WHERE id = $1::uuid`, m.a.row); err != nil {
				return err
			}
			if err := writeHistory(ctx, tx, "it_asset", m.a.id, "state", "deletion", "", "vorgemerkt",
				"Zum Löschen vorgemerkt: wird am "+due.Format("02.01.2006")+" mit allen Vorgängen gelöscht. Grund: "+reason, u.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// ITUnmarkWeb: POST /it/{id}/unmark-web – Vormerkung aufheben; der alte Status kommt zurück, wenn ihn seither niemand geändert hat.
func (h *Handler) ITUnmarkWeb(w http.ResponseWriter, r *http.Request) {
	id, ctx := chi.URLParam(r, "id"), r.Context()
	if !bareUUIDRe.MatchString(id) || !h.isAreaAdmin(r, "it_asset", id) {
		refuseText(w, r, http.StatusForbidden, errITDelDenied.Error())
		return
	}
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		// Reihenfolge überall: erst das Gerät sperren, dann die Vormerkung.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM it_assets WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
			return err
		}
		var prev string
		err := tx.QueryRow(ctx, `DELETE FROM it_deletion_marks WHERE asset_id = $1::uuid RETURNING prev_status`, id).Scan(&prev)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // schon aufgehoben
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE it_assets SET status = $2::it_asset_status, updated_at = now() WHERE id = $1::uuid AND status = 'retired'`, id, prev); err != nil {
			return err
		}
		return writeHistory(ctx, tx, "it_asset", id, "state", "deletion", "vorgemerkt", "", "Vormerkung zum Löschen aufgehoben", getUser(r).ID)
	})
	if err != nil {
		itNetLog().Error().Err(err).Msg("vormerkung aufheben")
		refuseText(w, r, http.StatusConflict, plainErr(err))
		return
	}
	to := "/it/" + id
	if r.PostFormValue("back") == "list" {
		to = itDelURL
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ── Anzeige ──────────────────────────────────────────────────

type itDelMarkView struct {
	ID, Name, Due, By, Reason string
	NeedsConfirm              bool
	Hold                      string
	Day                       time.Time
}

const itDelMarkSQL = `SELECT m.asset_id::text, a.name, m.due_on, m.marked_name, m.reason, m.needs_confirm, m.hold FROM it_deletion_marks m JOIN it_assets a ON a.id = m.asset_id`

func scanITDelMark(row pgx.Row, lang string) (v itDelMarkView, err error) {
	err = row.Scan(&v.ID, &v.Name, &v.Day, &v.By, &v.Reason, &v.NeedsConfirm, &v.Hold)
	v.Due, v.Hold = v.Day.Format("02.01.2006"), tr(lang, v.Hold)
	return v, err
}

// itDelMarkOf: die Vormerkung eines Geräts (nil = keine). Wer das Gerät sieht, sieht auch, dass es gelöscht wird.
func (h *Handler) itDelMarkOf(ctx context.Context, lang, id string) *itDelMarkView {
	if h.db == nil {
		return nil
	}
	v, err := scanITDelMark(h.db.QueryRow(ctx, itDelMarkSQL+` WHERE m.asset_id::text = $1`, id), lang)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			itNetLog().Error().Err(err).Msg("vormerkung lesen")
		}
		return nil
	}
	return &v
}

// itDelMarks: vorgemerkte Geräte, für die die Person Bereichsadministrator IT ist – was sie neu bestätigen muss zuerst.
func (h *Handler) itDelMarks(r *http.Request) ([]itDelMarkView, error) {
	rows, err := h.db.Query(r.Context(), itDelMarkSQL+` ORDER BY m.needs_confirm DESC, m.due_on, lower(a.name)`)
	if err != nil {
		return nil, err
	}
	lang := h.requestLang(r)
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (itDelMarkView, error) { return scanITDelMark(row, lang) })
	return slices.DeleteFunc(list, func(v itDelMarkView) bool { return !h.isAreaAdmin(r, "it_asset", v.ID) }), err
}

// ── Tageslauf ────────────────────────────────────────────────

// StartITDeletionMarks: sieht alle 30 Minuten nach; jedes Gerät kommt höchstens einmal am Tag dran. Nicht am Spiegel und nicht in
// der Wartungssperre.
func (h *Handler) StartITDeletionMarks(ctx context.Context) {
	if h.db == nil {
		return
	}
	// Zwei Läufe: Ein hängender Löschauftrag hält die Bescheide nicht auf.
	h.itDelEvery(ctx, "bescheide", h.tellITDeletionMarks)
	h.itDelEvery(ctx, "löschen", h.dropITDeletionMarks)
}

func (h *Handler) itDelEvery(ctx context.Context, what string, run func(context.Context, time.Time) error) {
	go func() {
		timer := time.NewTimer(10 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if h.maintSkip("it-assets löschen") || h.Mirror().On {
					timer.Reset(time.Minute)
					continue
				}
				if now := time.Now(); now.In(workLocation).Hour() >= itDelRunHour {
					if err := run(context.WithoutCancel(ctx), now); err != nil {
						itNetLog().Error().Err(err).Msg("vorgemerkte it-assets: " + what)
					}
				}
				timer.Reset(30 * time.Minute)
			}
		}
	}()
}

type itDelDueMark struct {
	asset, version, name, by, byName, role, reason, hold string
	due                                                  time.Time
	confirmed                                            map[string]string
}

func (h *Handler) itDelDueMarks(ctx context.Context, cond string, day string) ([]*itDelDueMark, error) {
	rows, err := h.db.Query(ctx, `SELECT m.asset_id::text, m.version::text, a.name, COALESCE(m.marked_by::text, ''), m.marked_name, m.marked_role, m.reason, m.hold, m.due_on, m.confirmed
		FROM it_deletion_marks m JOIN it_assets a ON a.id = m.asset_id WHERE NOT m.needs_confirm AND `+cond+` ORDER BY m.due_on, m.asset_id`, day)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*itDelDueMark, error) {
		m := &itDelDueMark{}
		var raw []byte
		if err := row.Scan(&m.asset, &m.version, &m.name, &m.by, &m.byName, &m.role, &m.reason, &m.hold, &m.due, &raw); err != nil {
			return nil, err
		}
		return m, json.Unmarshal(raw, &m.confirmed)
	})
}

// runITDeletionMarks: beide Läufe nacheinander (Tests).
func (h *Handler) runITDeletionMarks(ctx context.Context, now time.Time) error {
	return errors.Join(h.dropITDeletionMarks(ctx, now), h.tellITDeletionMarks(ctx, now))
}

// dropITDeletionMarks löscht, was fällig ist und dessen Bescheid von gestern oder früher stammt: Zwischen Bescheid und Löschen liegt
// immer mindestens ein Tag.
func (h *Handler) dropITDeletionMarks(ctx context.Context, now time.Time) error {
	day := itDelDay(now)
	due, err := h.itDelDueMarks(ctx, `m.due_on <= $1::date AND m.told1_on < $1::date AND (m.last_try IS NULL OR m.last_try < $1::date)`, day)
	if err != nil {
		return err
	}
	byPerson := map[string][]*itDelDueMark{}
	var order []string
	for _, m := range due {
		k := m.by + " " + m.role
		if byPerson[k] == nil {
			order = append(order, k)
		}
		byPerson[k] = append(byPerson[k], m)
	}
	var failed []error
	for _, k := range order { // ein Fehler bei einer Person hält die anderen nicht auf
		failed = append(failed, h.itDelRunMarks(ctx, byPerson[k], day))
	}
	return errors.Join(failed...)
}

// tellITDeletionMarks: die Bescheide 1 und 7 Tage vorher.
func (h *Handler) tellITDeletionMarks(ctx context.Context, now time.Time) error {
	day := itDelDay(now)
	one, err := h.itDelDueMarks(ctx, `m.told1_on IS NULL AND m.due_on <= $1::date + 1`, day)
	if err != nil {
		return err
	}
	if err := h.itDelTell(ctx, one, "told1_on", now); err != nil {
		return err
	}
	seven, err := h.itDelDueMarks(ctx, `m.told7_on IS NULL AND m.told1_on IS NULL AND m.due_on <= $1::date + 7 AND m.due_on > $1::date + 1`, day)
	if err != nil {
		return err
	}
	return h.itDelTell(ctx, seven, "told7_on", now)
}

// itDelRunMarks: die fälligen Geräte einer Person als ein Auftrag.
func (h *Handler) itDelRunMarks(ctx context.Context, marks []*itDelDueMark, day string) error {
	who := itDelActor{uid: marks[0].by, role: marks[0].role}
	var r *http.Request
	err := errITDelDenied
	if who.uid != "" {
		r, err = h.itDelActing(ctx, who)
	}
	if errors.Is(err, errITDelDenied) {
		for _, m := range marks {
			if err := h.itDelAskAgain(ctx, m, "Das Konto der vormerkenden Person ist nicht mehr aktiv oder hat eine andere Rolle."); err != nil {
				return err
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	var ready []*itDelDueMark
	var ids []string
	for _, m := range marks {
		p, err := h.itDelPlanFor(r, m.asset)
		again := ""
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			continue
		case errors.Is(err, errITDelDenied):
			again = "Die vormerkende Person hat das Recht am Gerät nicht mehr."
		case err != nil:
			return err
		case p.Foreign > 0:
			again = "Am Gerät hängen Vorgänge, für die der vormerkenden Person das Recht fehlt."
		case p.Status != string(it.StatusRetired):
			again = "Das Gerät ist nicht mehr „Außer Dienst“."
		default:
			again = p.unconfirmed(m.confirmed)
		}
		if again != "" {
			if err := h.itDelAskAgain(ctx, m, again); err != nil {
				return err
			}
			continue
		}
		if p.Why != "" {
			if err := h.itDelHold(ctx, m, day, p.Why, p.Later); err != nil {
				return err
			}
			continue
		}
		ready, ids = append(ready, m), append(ids, m.asset)
	}
	if len(ready) == 0 {
		return nil
	}
	reasons := []string{}
	for _, m := range ready {
		if !slices.Contains(reasons, m.reason) {
			reasons = append(reasons, m.reason)
		}
	}
	was, version := map[string]map[string]string{}, map[string]string{}
	for _, m := range ready {
		was[m.asset], version[m.asset] = m.confirmed, m.version
	}
	// Der Auftrag plant neu; auch diese Planung muss der Bestätigung entsprechen. Ihr Fingerabdruck gilt dann bis zum Löschen.
	id, err := h.itDelPreview(r, itDelRequest{Origin: "vormerkung", Mode: "auswahl", IDs: ids, Check: func(p *itDelPlan) error {
		if p.unconfirmed(was[p.Asset.ID]) != "" {
			return errITDelUnconfirmed
		}
		return nil
	}})
	if errors.Is(err, errITDelUnconfirmed) || errors.Is(err, errITDelDenied) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := h.itDelClaim(ctx, id, who.uid, strings.Join(reasons, " · ")); err != nil {
		if errors.Is(err, errITDelBusy) {
			return nil // ein anderer Auftrag läuft: beim nächsten Nachsehen
		}
		return err
	}
	h.itDelRun(ctx, id, who, func(ctx context.Context, tx pgx.Tx, asset string) error {
		// Bis zuletzt aufhebbar: Die Zeile bleibt bis zum Ende der Transaktion gesperrt, „Aufheben“ wartet.
		var ok bool
		err := tx.QueryRow(ctx, `SELECT NOT needs_confirm AND due_on <= $2::date AND told1_on < $2::date FROM it_deletion_marks WHERE asset_id = $1::uuid AND version = $3::uuid FOR UPDATE`, asset, day, version[asset]).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !ok {
			return &itdelete.Stay{Msg: "Die Vormerkung wurde aufgehoben oder erneuert."}
		}
		return err
	})
	return h.itDelReport(ctx, id, ready, day)
}

// itDelReport meldet das Ergebnis und merkt vor, was stehen geblieben ist.
func (h *Handler) itDelReport(ctx context.Context, id string, marks []*itDelDueMark, day string) error {
	var state, msg string
	if err := h.db.QueryRow(ctx, `SELECT state, message FROM it_deletions WHERE id = $1::uuid`, id).Scan(&state, &msg); err != nil {
		return err
	}
	var gone []*itDelDueMark
	for _, m := range marks {
		var st, why string
		if err := h.db.QueryRow(ctx, `SELECT state, why FROM it_deletion_assets WHERE deletion_id = $1::uuid AND asset_id = $2::uuid`, id, m.asset).Scan(&st, &why); errors.Is(err, pgx.ErrNoRows) {
			continue // zwischen Prüfung und Auftrag verschwunden
		} else if err != nil {
			return err
		}
		switch {
		case st == "geloescht":
			gone = append(gone, m)
			continue
		case why == "":
			why = firstNonEmpty(msg, "Der Lauf wurde angehalten.")
		}
		if err := h.itDelHold(ctx, m, day, why, state != "fertig" || itdelete.Passing(why)); err != nil {
			return err
		}
	}
	if len(gone) == 0 {
		return nil
	}
	// Das Gerät gibt es nicht mehr: Empfänger über die Abteilungen im Protokoll.
	to := map[string][]string{}
	for _, m := range gone {
		var depts []string
		if err := h.db.QueryRow(ctx, `SELECT department_ids::text[] FROM it_deletion_assets WHERE deletion_id = $1::uuid AND asset_id = $2::uuid`, id, m.asset).Scan(&depts); err != nil {
			return err
		}
		for _, uid := range h.itDelPeople(ctx, m.by, func(r *http.Request) bool { return h.hasPermIn(r, itNetPermAdmin, depts) }) {
			to[uid] = append(to[uid], m.name)
		}
	}
	h.itDelSend(ctx, to, func(names string) string {
		return fmt.Sprintf("Automatisch gelöscht, weil vorgemerkt: IT-Asset %s samt Vorgängen. Protokoll: %s/%s", names, itDelURL, id)
	})
	return nil
}

// itDelHold: heute nicht gelöscht. later = der Grund vergeht von selbst (Arbeit läuft, Sicherung fehlte); sonst muss ihn jemand beheben.
// Nachgesehen wird in beiden Fällen täglich, derselbe Grund wird nur einmal gemeldet.
func (h *Handler) itDelHold(ctx context.Context, m *itDelDueMark, day, why string, later bool) error {
	tag, err := h.db.Exec(ctx, `UPDATE it_deletion_marks SET hold = $2, last_try = $3::date WHERE asset_id = $1::uuid AND version = $4::uuid`, m.asset, why, day, m.version)
	if err != nil || tag.RowsAffected() == 0 || why == m.hold {
		return err
	}
	next := "Der nächste Versuch ist morgen."
	if !later {
		next = "Gelöscht wird es erst, wenn das behoben ist. Bitte prüfen oder die Vormerkung aufheben."
	}
	h.itDelSay(ctx, m, fmt.Sprintf("IT-Asset „%s“ ist zum Löschen vorgemerkt, blieb heute aber stehen: %s %s\n/it/%s", m.name, itDelSentence(why), next, m.asset))
	return nil
}

// itDelAskAgain: Ohne neue Bestätigung wird das Gerät nicht mehr gelöscht.
func (h *Handler) itDelAskAgain(ctx context.Context, m *itDelDueMark, why string) error {
	tag, err := h.db.Exec(ctx, `UPDATE it_deletion_marks SET needs_confirm = true, hold = $2 WHERE asset_id = $1::uuid AND version = $3::uuid`, m.asset, why, m.version)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	h.itDelSay(ctx, m, fmt.Sprintf("IT-Asset „%s“ wird nicht gelöscht: %s Bitte neu vormerken oder die Vormerkung aufheben.\n/it/%s", m.name, itDelSentence(why), m.asset))
	return nil
}

func itDelSentence(s string) string {
	if s = strings.TrimSpace(s); s != "" && !strings.HasSuffix(s, ".") {
		s += "."
	}
	return upperFirst(s)
}

// itDelTell: Bescheid vor dem Löschen. Der Merker kommt nur, wenn ihn jemand bekommen hat, und nur an die Fassung der Vormerkung, für die
// er verschickt wurde. telling_until hält einen zweiten Server so lange ab; fällt dieser hier mittendrin aus, schickt der nächste Lauf
// danach neu – lieber zweimal als gar nicht.
func (h *Handler) itDelTell(ctx context.Context, marks []*itDelDueMark, col string, now time.Time) error {
	const claim = `UPDATE it_deletion_marks SET telling_until = clock_timestamp() + interval '10 minutes'
		WHERE asset_id = $1::uuid AND version = $2::uuid AND NOT needs_confirm AND COALESCE(telling_until, '-infinity') < clock_timestamp() AND `
	byDay := map[string][]*itDelDueMark{}
	var days []string
	for _, m := range marks {
		tag, err := h.db.Exec(ctx, claim+col+` IS NULL`, m.asset, m.version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue // aufgehoben, erneuert oder gerade bei einem anderen Server
		}
		on := duedate.Day(now).AddDate(0, 0, 1) // frühestens morgen, auch wenn der Server am Vortag aus war
		if d := time.Date(m.due.Year(), m.due.Month(), m.due.Day(), 0, 0, 0, 0, on.Location()); d.After(on) {
			on = d
		}
		k := on.Format("02.01.2006")
		if byDay[k] == nil {
			days = append(days, k)
		}
		byDay[k] = append(byDay[k], m)
	}
	for _, k := range days {
		to, people := map[string][]string{}, map[string][]string{}
		for _, m := range byDay[k] {
			people[m.asset] = h.itDelReceivers(ctx, m)
			for _, uid := range people[m.asset] {
				to[uid] = append(to[uid], m.name)
			}
		}
		got := h.itDelSend(ctx, to, func(names string) string {
			return fmt.Sprintf("Zum Löschen vorgemerkt: IT-Asset %s wird am %s mit allen Vorgängen gelöscht. Aufheben geht bis dahin: %s", names, k, itDelURL)
		})
		for _, m := range byDay[k] {
			sent := slices.ContainsFunc(people[m.asset], func(uid string) bool { return got[uid] })
			if _, err := h.db.Exec(ctx, `UPDATE it_deletion_marks SET telling_until = NULL, `+col+` = CASE WHEN $3 THEN $4::date ELSE `+col+` END
				WHERE asset_id = $1::uuid AND version = $2::uuid`, m.asset, m.version, sent, itDelDay(now)); err != nil {
				return err
			}
			if !sent {
				itNetLog().Error().Str("gerät", m.asset).Msg("bescheid vor dem löschen nicht zugestellt – es wird nicht gelöscht")
			}
		}
	}
	return nil
}

func (h *Handler) itDelReceivers(ctx context.Context, m *itDelDueMark) []string {
	return h.itDelPeople(ctx, m.by, func(r *http.Request) bool { return h.isAreaAdmin(r, "it_asset", m.asset) })
}

// itDelPeople: die vormerkende Person (solange ihr Konto aktiv ist) und die Bereichsadministratoren IT, für die may gilt.
func (h *Handler) itDelPeople(ctx context.Context, by string, may func(*http.Request) bool) []string {
	var out []string
	for _, uid := range uniqueStrings(append([]string{by}, h.usersWithPerm(ctx, itNetPermAdmin, "")...)) {
		if uid == "" {
			continue
		}
		u, err := h.loadPerson(ctx, uid)
		if err != nil || u == nil || !u.Active {
			continue
		}
		if uid == by || may(h.asUser(withAdminActor(ctx, uid, ""), u)) {
			out = append(out, uid)
		}
	}
	return out
}

// itDelSend schickt jeder Person eine Nachricht über alle ihre Geräte; got = zugestellt.
func (h *Handler) itDelSend(ctx context.Context, to map[string][]string, text func(names string) string) (got map[string]bool) {
	got = map[string]bool{}
	for uid, names := range to {
		more := ""
		if len(names) > 20 {
			more = fmt.Sprintf(" und %d weitere", len(names)-20)
			names = names[:20]
		}
		body := text("„" + strings.Join(names, "“, „") + "“" + more)
		if h.systemChat(ctx, []string{uid}, body) > 0 {
			got[uid] = true
		}
		h.mailSystemNotify(ctx, []string{uid}, body)
	}
	return got
}

func (h *Handler) itDelSay(ctx context.Context, m *itDelDueMark, body string) {
	h.systemNotify(ctx, h.itDelReceivers(ctx, m), body)
}

// ── Widget „IT: Löschungen“ ──────────────────────────────────

func loadListITDeletions(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, itNetPermAdmin)
	if r == nil || err != nil {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	marks, err := h.itDelMarks(r)
	if err != nil {
		return nil, err
	}
	var out []listItem
	for _, m := range marks[:min(len(marks), widgetRows-1)] {
		v := listItem{Icon: "ti-trash-x", Title: m.Name, Sub: tr(lang, "vorgemerkt von %s", m.By), URL: "/it/" + m.ID, Badge: m.Due, BadgeClass: "b-gray"}
		if m.NeedsConfirm {
			v.Badge, v.BadgeClass = tr(lang, "neu bestätigen"), "b-amber"
		} else if m.Hold != "" {
			v.Sub, v.BadgeClass = m.Hold, "b-amber"
		}
		out = append(out, v)
	}
	last, err := h.itDelLog(r, 1)
	if err != nil {
		return nil, err
	}
	for _, d := range last {
		out = append(out, listItem{Icon: "ti-history", Title: tr(lang, "Letzter Auftrag: %d von %d gelöscht", d.Done, d.Total), Sub: d.Created.In(workLocation).Format("02.01.2006 15:04"),
			URL: itDelURL + "/" + d.ID, Badge: d.StateLabel, BadgeClass: d.StateClass})
	}
	return out, nil
}
