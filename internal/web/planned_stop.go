package web

// Geplanter Stillstand bei Wartung und Aufgabe (0.82.414, Migration 468, Entwurf
// 2026-12-25-geplanter-stillstand-design.md).
//
// Der Vorgang trägt den Zeitraum „Anlage steht dafür“ (stop_from/stop_to). Ein echter Stillstand entsteht erst auf die
// Antwort „Ja“. Die Fragen werden aus dem Stand abgeleitet (nicht an die einzelnen Start- und Abschlusswege gehängt):
//   - „Steht die Anlage jetzt?“: Zeitraum und Anlage, an dem Vorgang wird gearbeitet, noch kein Stillstand dazu, an
//     der Anlage läuft keiner.
//   - „Läuft sie wieder?“: Vorgang abgeschlossen, sein Stillstand läuft noch.
// Deshalb hält die Frage nie eine Aktion auf, und jeder Weg (Assistent, Liste, Schnittstelle, App) ist erfasst.
//
//	GET  /planned-stop/ask[?ref=<art>/<id>]
//	POST /planned-stop/{kind}/{id}/period      on, from, to
//	POST /planned-stop/{kind}/{id}/{phase}     phase = start|end, answer = yes|no
//
// Recht: Zeitraum = Bearbeiten der Art; Fragen und Antworten = Vorgang sehen und downtime.edit an der Anlage.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/stillstand"
	"pdh/pkg/database"
)

type plannedStopKind struct{ Table, Ref, View, Edit, Detail, Label string }

// plannedStopKinds: die Art ist zugleich ref_type der Zeitbuchungen und planned_kind am Stillstand.
var plannedStopKinds = map[string]plannedStopKind{
	"maintenance": {"maintenance_tasks", "maintenance_task", "maintenance.view", "maintenance.edit", "/maintenance/tasks/", "Wartung"},
	"task":        {"tasks", "task", "tasks.view", "tasks.edit", "/tasks/", "Aufgabe"},
}

// plannedStopMax: längster planbarer Zeitraum.
const plannedStopMax = 366 * 24 * time.Hour

// plannedStopRows: beide Arten in einer Form (nur feste Bezeichner); der Titel beginnt mit der Vorgangsnummer.
var plannedStopRows = `(
	SELECT 'maintenance' AS kind, id, (` + vorgnr.SQLTitle(vorgnr.Wartung, "", "title") + `)::text AS title, infrastructure_id, stop_from, stop_to,
	       status::text IN ('done', 'skipped') AS closed, status::text = 'in_progress' AS working, archived_at IS NOT NULL AS archived, assigned_to
	  FROM maintenance_tasks
	UNION ALL
	SELECT 'task', id, (` + vorgnr.SQLTitle(vorgnr.Aufgabe, "", "title") + `)::text, infrastructure_id, stop_from, stop_to,
	       status::text IN ('resolved', 'closed'), status::text = 'in_progress', archived_at IS NOT NULL, assigned_to
	  FROM tasks)`

// plannedStopEntry: ein geplanter Zeitraum eines offenen Vorgangs.
type plannedStopEntry struct {
	Kind, ID, Title, InfraID, InfraName string
	From, To                            time.Time
}

func (e plannedStopEntry) URL() string   { return plannedStopKinds[e.Kind].Detail + e.ID }
func (e plannedStopEntry) Label() string { return plannedStopKinds[e.Kind].Label }
func (e plannedStopEntry) Range() string { return plannedStopRange(e.From, e.To) }

func plannedStopRange(from, to time.Time) string {
	from, to = from.In(time.Local), to.In(time.Local)
	if from.Format(dayISO) == to.Format(dayISO) {
		return from.Format("02.01.2006 15:04") + " – " + to.Format("15:04")
	}
	return from.Format("02.01.2006 15:04") + " – " + to.Format("02.01.2006 15:04")
}

// plannedStops: geplante Zeiträume offener Vorgänge, die from–to berühren; infra nil = alle Anlagen.
// Die Sicht (Rechte auf die Vorgänge) prüft der Aufrufer.
func (h *Handler) plannedStops(ctx context.Context, infra []string, from, to time.Time) ([]plannedStopEntry, error) {
	rows, err := h.db.Query(ctx, `SELECT s.kind, s.id::text, s.title, i.id::text, i.name, s.stop_from, s.stop_to
		  FROM `+plannedStopRows+` s JOIN infrastructure i ON i.id = s.infrastructure_id
		 WHERE s.stop_from IS NOT NULL AND NOT s.closed AND NOT s.archived AND s.stop_to >= $2 AND s.stop_from <= $3
		   AND ($1::uuid[] IS NULL OR i.id = ANY($1::uuid[]))
		 ORDER BY s.stop_from, s.title LIMIT 500`, infra, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []plannedStopEntry
	for rows.Next() {
		var e plannedStopEntry
		if err := rows.Scan(&e.Kind, &e.ID, &e.Title, &e.InfraID, &e.InfraName, &e.From, &e.To); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// plannedStopQuestion: eine offene Frage.
type plannedStopQuestion struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Phase   string `json:"phase"` // start | end
	InfraID string `json:"-"`
	Heading string `json:"heading"`
	Text    string `json:"text"`
	Yes     string `json:"yes"`
	No      string `json:"no"`
	URL     string `json:"url"` // Antwort: POST answer=yes|no
}

// plannedStopQuestions: offene Fragen der Person uid. only = nur dieser Vorgang (Detailseite), all = ohne Bezug zur
// Person (Terminal); sonst nur Vorgänge, an denen sie arbeitet (laufende Zeit, oder „In Arbeit“ und ihr zugewiesen)
// bzw. gearbeitet hat. Rechte prüft der Aufrufer.
func (h *Handler) plannedStopQuestions(ctx context.Context, lang, uid, onlyKind, onlyID string, all bool) ([]plannedStopQuestion, error) {
	if onlyID != "" {
		all = true
	}
	rows, err := h.db.Query(ctx, `WITH s AS (SELECT * FROM `+plannedStopRows+` x
			WHERE x.infrastructure_id IS NOT NULL AND ($2 = '' OR (x.kind = $2 AND x.id = NULLIF($3, '')::uuid))),
		q AS (
			SELECT s.*, 'start'::text AS phase FROM s
			 WHERE s.stop_from IS NOT NULL AND NOT s.closed AND NOT s.archived
			   AND NOT EXISTS (SELECT 1 FROM downtimes d WHERE d.planned_id = s.id)
			   AND NOT EXISTS (SELECT 1 FROM downtimes d WHERE d.infrastructure_id = s.infrastructure_id AND d.ended_at IS NULL AND d.archived_at IS NULL)
			   AND ((s.working AND ($4 OR s.assigned_to = $1::uuid
			                 OR EXISTS (SELECT 1 FROM record_assignees ra WHERE ra.ref_id = s.id AND ra.user_id = $1::uuid)
			                 OR EXISTS (SELECT 1 FROM task_assignees ta WHERE ta.task_id = s.id AND ta.user_id = $1::uuid))) OR EXISTS (SELECT 1 FROM time_entries t WHERE t.ref_type::text = s.kind AND t.ref_id = s.id
			                 AND t.ended_at IS NULL AND ($4 OR t.user_id = $1::uuid)))
			UNION ALL
			SELECT s.*, 'end' FROM s
			 WHERE s.closed
			   AND EXISTS (SELECT 1 FROM downtimes d WHERE d.planned_id = s.id AND d.planned_kind = s.kind AND d.ended_at IS NULL AND d.archived_at IS NULL
			                AND ($4 OR d.created_by = $1::uuid
			                     OR EXISTS (SELECT 1 FROM time_entries t WHERE t.ref_type::text = s.kind AND t.ref_id = s.id AND t.user_id = $1::uuid))))
		SELECT q.kind, q.id::text, q.phase, q.title, i.id::text, i.name FROM q JOIN infrastructure i ON i.id = q.infrastructure_id
		 WHERE NOT EXISTS (SELECT 1 FROM planned_stop_answers a WHERE a.record_kind = q.kind AND a.record_id = q.id
		                    AND a.phase = q.phase AND a.user_id = $1::uuid)
		 ORDER BY q.phase, i.name, q.title LIMIT 50`, uid, onlyKind, onlyID, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []plannedStopQuestion
	for rows.Next() {
		var q plannedStopQuestion
		var title, infra string
		if err := rows.Scan(&q.Kind, &q.ID, &q.Phase, &title, &q.InfraID, &infra); err != nil {
			return nil, err
		}
		k := plannedStopKinds[q.Kind]
		if q.Phase == "start" {
			q.Heading = tr(lang, "Steht die Anlage jetzt?")
			q.Yes, q.No = tr(lang, "Ja, Stillstand beginnt"), tr(lang, "Nein, läuft weiter")
		} else {
			q.Heading = tr(lang, "Läuft sie wieder?")
			q.Yes, q.No = tr(lang, "Ja, Stillstand beenden"), tr(lang, "Nein, steht noch")
		}
		q.Text = infra + " · " + tr(lang, k.Label) + ": " + title
		q.URL = "/planned-stop/" + q.Kind + "/" + q.ID + "/" + q.Phase
		out = append(out, q)
	}
	return out, rows.Err()
}

// plannedStopMay: Vorgang sehen (oder bearbeiten) und Stillstände an der Anlage erfassen – beides mit Abteilung.
func (h *Handler) plannedStopMay(r *http.Request, kind, id, infra string) bool {
	k, ok := plannedStopKinds[kind]
	return ok && infra != "" && h.hasPermRec(r, permDowntimeEdit, "infrastructure", infra) &&
		(h.hasPermRec(r, k.View, k.Ref, id) || h.hasPermRec(r, k.Edit, k.Ref, id))
}

func (h *Handler) plannedStopRoutes(r chi.Router) {
	r.Get("/planned-stop/ask", h.PlannedStopAskWeb)
	r.Post("/planned-stop/{kind}/{id}/period", h.PlannedStopPeriodWeb)
	r.Post("/planned-stop/{kind}/{id}/{phase}", h.PlannedStopAnswerWeb)
}

// PlannedStopAskWeb: GET /planned-stop/ask[?ref=<art>/<id>].
func (h *Handler) PlannedStopAskWeb(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	out := []plannedStopQuestion{}
	kind, id, _ := strings.Cut(r.URL.Query().Get("ref"), "/")
	if _, ok := plannedStopKinds[kind]; !ok || !isUUIDString(id) {
		kind, id = "", ""
	}
	u := getUser(r)
	if h.db != nil && u != nil && !h.Mirror().On {
		list, err := h.plannedStopQuestions(r.Context(), h.requestLang(r), u.ID, kind, id, false)
		if err != nil {
			componentLog("stillstand").Warn().Err(err).Msg("offene stillstandsfragen")
		}
		for _, q := range list {
			if h.plannedStopMay(r, q.Kind, q.ID, q.InfraID) {
				out = append(out, q)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": out, "later": tr(h.requestLang(r), "Später")})
}

// plannedStopRecord liest den Vorgang; ok = false: die Antwort ist geschrieben.
type plannedStopRecord struct {
	Kind, ID, Infra          string
	Closed, Archived, Period bool
}

func (h *Handler) plannedStopLoad(w http.ResponseWriter, r *http.Request) (plannedStopRecord, bool) {
	lang := h.requestLang(r)
	rec := plannedStopRecord{Kind: chi.URLParam(r, "kind"), ID: chi.URLParam(r, "id")}
	k, ok := plannedStopKinds[rec.Kind]
	switch {
	case !ok || !isUUIDString(rec.ID) || h.db == nil:
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return rec, false
	case h.Mirror().On:
		reopenFail(w, r, http.StatusConflict, tr(lang, "Dieser Server ist der Spiegel – nur lesen. Änderungen bitte am aktiven Server."))
		return rec, false
	case h.MaintLocked():
		reopenFail(w, r, http.StatusServiceUnavailable, tr(lang, "Wartung läuft – bitte später erneut versuchen."))
		return rec, false
	}
	err := h.db.QueryRow(r.Context(), `SELECT COALESCE(s.infrastructure_id::text, ''), s.closed, s.archived, s.stop_from IS NOT NULL
		  FROM `+plannedStopRows+` s WHERE s.kind = $1 AND s.id = $2::uuid`, rec.Kind, rec.ID).Scan(&rec.Infra, &rec.Closed, &rec.Archived, &rec.Period)
	if err == nil {
		// wie die Detailseite: fremde Abteilung = nicht vorhanden
		if s := h.requestScope(r); s != nil && !h.recordInScope(r.Context(), s, k.Ref, rec.ID) {
			err = pgx.ErrNoRows
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		reopenFail(w, r, http.StatusNotFound, tr(lang, "Vorgang nicht gefunden."))
		return rec, false
	}
	if err != nil {
		componentLog("stillstand").Error().Err(err).Msg("vorgang für geplanten stillstand")
		reopenFail(w, r, http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."))
		return rec, false
	}
	return rec, true
}

// plannedStopDone: JSON für Skripte, sonst zurück zur Seite (nur eigene Pfade).
func plannedStopDone(w http.ResponseWriter, r *http.Request, kind, id, message string) {
	if reopenWantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": message})
		return
	}
	dest := plannedStopKinds[kind].Detail + url.PathEscape(id)
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host {
		if p := ref.RequestURI(); strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.Contains(p, `\`) {
			dest = p
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

// PlannedStopPeriodWeb: POST /planned-stop/{kind}/{id}/period (on=1, from, to; ohne on: Zeitraum entfernen).
func (h *Handler) PlannedStopPeriodWeb(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.plannedStopLoad(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	k := plannedStopKinds[rec.Kind]
	if !h.mayOnRecord(r, k.Edit, k.Ref, rec.ID) {
		reopenFail(w, r, http.StatusForbidden, tr(lang, "Keine Berechtigung: Diesen Vorgang darfst du nicht bearbeiten."))
		return
	}
	if rec.Archived {
		reopenFail(w, r, http.StatusLocked, tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen."))
		return
	}
	var from, to any
	message, history := tr(lang, "Geplanter Stillstand entfernt."), "Geplanter Stillstand entfernt"
	if r.FormValue("on") == "1" {
		if rec.Infra == "" {
			reopenFail(w, r, http.StatusBadRequest, tr(lang, "Ohne Anlage gibt es keinen Stillstand – bitte zuerst die Anlage eintragen."))
			return
		}
		a, errA := parseDateTimeLocal(r.FormValue("from"))
		b, errB := parseDateTimeLocal(r.FormValue("to"))
		if errA != nil || errB != nil || a.IsZero() || !b.After(a) || b.Sub(a) > plannedStopMax {
			reopenFail(w, r, http.StatusBadRequest, tr(lang, "Bitte Beginn und Ende angeben (Ende nach Beginn, höchstens ein Jahr)."))
			return
		}
		from, to = a, b
		message = tr(lang, "Geplanter Stillstand gespeichert.")
		history = "Geplanter Stillstand: " + plannedStopRange(a, b)
	}
	ctx := r.Context()
	err := func() error {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		if _, err := tx.Exec(ctx, `UPDATE `+k.Table+` SET stop_from = $2, stop_to = $3, updated_at = now() WHERE id = $1::uuid`, rec.ID, from, to); err != nil {
			return err
		}
		// neuer Zeitraum: ein früheres „Nein“ gilt nicht mehr
		if _, err := tx.Exec(ctx, `DELETE FROM planned_stop_answers WHERE record_kind = $1 AND record_id = $2::uuid AND phase = 'start'`, rec.Kind, rec.ID); err != nil {
			return err
		}
		if err := historyTx(ctx, tx, k.Ref, rec.ID, "update", "planned_stop", "", "", history, getUser(r).ID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		componentLog("stillstand").Error().Err(err).Msg("geplanten zeitraum speichern")
		reopenFail(w, r, http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."))
		return
	}
	// mit geplantem Stillstand bleibt die Fälligkeit, ohne gilt wieder die Arbeitstags-Regel
	duedate.Apply(ctx, h.db, k.Ref, rec.ID, false)
	plannedStopDone(w, r, rec.Kind, rec.ID, message)
}

// PlannedStopAnswerWeb: POST /planned-stop/{kind}/{id}/{start|end} (answer=yes|no).
func (h *Handler) PlannedStopAnswerWeb(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.plannedStopLoad(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	phase, answer := chi.URLParam(r, "phase"), r.FormValue("answer")
	if (phase != "start" && phase != "end") || (answer != "yes" && answer != "no") {
		reopenFail(w, r, http.StatusBadRequest, tr(lang, "Ungültige Eingabe."))
		return
	}
	if !h.plannedStopMay(r, rec.Kind, rec.ID, rec.Infra) {
		reopenFail(w, r, http.StatusForbidden, tr(lang, "Keine Berechtigung für den Stillstand an dieser Anlage."))
		return
	}
	message, err := h.plannedStopAnswer(r.Context(), lang, rec, phase, answer == "yes", getUser(r).ID, getUser(r).ID, stillstand.OriginManual)
	if err != nil {
		componentLog("stillstand").Error().Err(err).Str("vorgang", rec.ID).Msg("antwort zum geplanten stillstand")
		reopenFail(w, r, http.StatusInternalServerError, tr(lang, "Nicht gespeichert – bitte später erneut versuchen."))
		return
	}
	plannedStopDone(w, r, rec.Kind, rec.ID, message)
}

// plannedStopAnswer führt die Antwort aus (Web und Terminal). userID merkt das „Nein“, actorID steht am Stillstand.
// Was schon erledigt ist (läuft schon, läuft nicht mehr), ist kein Fehler – nur ein anderer Satz.
func (h *Handler) plannedStopAnswer(ctx context.Context, lang string, rec plannedStopRecord, phase string, yes bool, userID, actorID, origin string) (string, error) {
	if !yes {
		_, err := h.db.Exec(ctx, `INSERT INTO planned_stop_answers (record_kind, record_id, phase, user_id)
			VALUES ($1, $2::uuid, $3, $4::uuid) ON CONFLICT DO NOTHING`, rec.Kind, rec.ID, phase, userID)
		return tr(lang, "Gemerkt – es wird nicht noch einmal gefragt."), err
	}
	st := h.downtimeStore()
	if st == nil {
		return "", errors.New("stillstandsspeicher fehlt")
	}
	var err error
	done, history := "", ""
	if phase == "start" {
		if rec.Closed || rec.Archived || !rec.Period {
			return tr(lang, "Zu diesem Vorgang ist kein Stillstand mehr geplant."), nil
		}
		err = st.StartPlanned(ctx, rec.Infra, rec.Kind, rec.ID, actorID, origin)
		if errors.Is(err, stillstand.ErrAlreadyRunning) {
			return tr(lang, "An dieser Anlage läuft schon ein Stillstand."), nil
		}
		if database.IsRefusal(err) { // inzwischen gelöscht
			return tr(lang, "Zu diesem Vorgang ist kein Stillstand mehr geplant."), nil
		}
		done, history = tr(lang, "Stillstand gemeldet."), "Geplanter Stillstand begonnen"
	} else {
		err = st.FinishPlanned(ctx, rec.Kind, rec.ID, actorID)
		if errors.Is(err, stillstand.ErrNotRunning) {
			return tr(lang, "Zu diesem Vorgang läuft kein Stillstand."), nil
		}
		done, history = tr(lang, "Stillstand beendet."), "Geplanter Stillstand beendet"
	}
	if err != nil {
		return "", err
	}
	// Verlauf nach dem Buchen: sein Fehler ändert am Stillstand nichts
	if tx, herr := h.db.Begin(ctx); herr == nil {
		if herr = historyTx(ctx, tx, plannedStopKinds[rec.Kind].Ref, rec.ID, "update", "planned_stop", "", "", history, actorID); herr == nil {
			herr = tx.Commit(ctx)
		}
		_ = tx.Rollback(ctx)
		if herr != nil {
			componentLog("stillstand").Warn().Err(herr).Msg("verlauf zum geplanten stillstand")
		}
	}
	return done, nil
}

// plannedStopView: Karte „Anlage steht dafür“ der Detailseite.
type plannedStopView struct {
	Ref, Base                    string // „art/kennung“, „/planned-stop/art/kennung“
	Has, HasInfra, MayEdit       bool
	Range, FromISO, ToISO        string
	Running, MayStart, MayFinish bool
	Since, OtherSince            string // eigener bzw. anderer laufender Stillstand
}

// plannedStopFor: das Leserecht am Vorgang prüft der Aufrufer (Detailseite).
func (h *Handler) plannedStopFor(r *http.Request, kind, id string, archived bool) *plannedStopView {
	k, ok := plannedStopKinds[kind]
	if !ok || h.db == nil {
		return nil
	}
	ctx := r.Context()
	v := &plannedStopView{Ref: kind + "/" + id, Base: "/planned-stop/" + kind + "/" + id}
	var infra string
	var from, to, own, other *time.Time
	var closed bool
	err := h.db.QueryRow(ctx, `SELECT COALESCE(s.infrastructure_id::text, ''), s.stop_from, s.stop_to, s.closed,
			(SELECT d.started_at FROM downtimes d WHERE d.planned_kind = s.kind AND d.planned_id = s.id AND d.ended_at IS NULL AND d.archived_at IS NULL LIMIT 1),
			(SELECT d.started_at FROM downtimes d WHERE d.infrastructure_id = s.infrastructure_id AND d.ended_at IS NULL AND d.archived_at IS NULL
			   AND d.planned_id IS DISTINCT FROM s.id LIMIT 1)
		  FROM `+plannedStopRows+` s WHERE s.kind = $1 AND s.id = $2::uuid`, kind, id).Scan(&infra, &from, &to, &closed, &own, &other)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("stillstand").Warn().Err(err).Msg("karte geplanter stillstand")
		}
		return nil
	}
	v.HasInfra = infra != ""
	v.MayEdit = !archived && h.mayOnRecord(r, k.Edit, k.Ref, id)
	if from != nil && to != nil {
		v.Has, v.Range = true, plannedStopRange(*from, *to)
		v.FromISO, v.ToISO = from.In(time.Local).Format("2006-01-02T15:04"), to.In(time.Local).Format("2006-01-02T15:04")
	}
	may := v.HasInfra && h.plannedStopMay(r, kind, id, infra)
	if own != nil {
		v.Running, v.Since = true, own.In(time.Local).Format("02.01. 15:04")
		v.MayFinish = may
	} else if other != nil {
		v.OtherSince = other.In(time.Local).Format("02.01. 15:04")
	}
	v.MayStart = may && v.Has && own == nil && other == nil && !closed && !archived
	return v
}

// plannedStopsFor: kommende und laufende geplante Stillstände der Anlagen ids, nur Vorgänge, die die Person sieht.
func (h *Handler) plannedStopsFor(r *http.Request, ids []string) []plannedStopEntry {
	if h.db == nil || len(ids) == 0 {
		return nil
	}
	list, err := h.plannedStops(r.Context(), ids, time.Now(), time.Now().AddDate(5, 0, 0))
	if err != nil {
		componentLog("stillstand").Warn().Err(err).Msg("geplante stillstände der anlage")
		return nil
	}
	return h.plannedStopsVisible(r, list)
}

func (h *Handler) plannedStopsVisible(r *http.Request, list []plannedStopEntry) []plannedStopEntry {
	// dieselbe Menge wie die Listen der Vorgänge (view_scope.go): Ansichtsrecht oder beteiligt
	ids := map[string][]string{}
	for _, e := range list {
		ref := plannedStopKinds[e.Kind].Ref
		ids[ref] = append(ids[ref], e.ID)
	}
	seen := map[string]map[string]bool{}
	for ref, l := range ids {
		if h.db != nil && h.rbac != nil && h.hasPermHook == nil {
			seen[ref] = h.sightIDs(r.Context(), h.requestScope(r), ref, l)
		}
	}
	out := list[:0]
	for _, e := range list {
		k := plannedStopKinds[e.Kind]
		if m, ok := seen[k.Ref]; ok {
			if m[e.ID] {
				out = append(out, e)
			}
		} else if h.hasPermRec(r, k.View, k.Ref, e.ID) || h.hasPermRec(r, k.Edit, k.Ref, e.ID) {
			out = append(out, e)
		}
	}
	return out
}

// plannedStopDay: Ortstag (Mitternacht) eines Zeitpunkts, für die Chips im Kalender.
func plannedStopDay(t time.Time) time.Time {
	t = t.In(time.Local)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}
