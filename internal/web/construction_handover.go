package web

// Projektmodus Teil C: Übergabe in den Betrieb (Entwurf 4.3). Die Karte „Projektmodus“ zeigt eine
// Prüfliste. Offene Punkte warnen; wer trotzdem übergibt, nennt einen Grund, der in der Historie steht –
// gesperrt wird nicht (Entscheidung 5). Mit der Übergabe endet der Projektmodus, die Inbetriebnahme wird
// eingetragen (falls leer) und die Wartungspläne laufen ab diesem Tag (maintenance.ResumeAfterHandover).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/pkg/database"
)

const (
	msgHandoverReason = "Es gibt offene Punkte – bitte einen Grund für die Übergabe angeben."
	msgHandoverLong   = "Der Grund darf höchstens 500 Zeichen lang sein."
	handoverReasonMax = 500
)

// handoverItem: ein Punkt der Prüfliste. Unknown: für die Person nicht prüfbar (zählt nicht als offen).
type handoverItem struct {
	Label, Detail, Link string
	OK, Unknown         bool
	private             bool // steht nie in der Historie (Cybersecurity ist dort für alle lesbar)
}

// handoverList: Prüfliste einer Anlage samt Unteranlagen.
type handoverList struct {
	Items []handoverItem
	Open  int // offene Punkte
}

// handoverSQL: Zahlen der Prüfliste zur Anlage $1 samt Unteranlagen.
func handoverSQL() string {
	var open []string
	for _, k := range []string{"fault", "ticket", "task", "maintenance_task", "setup"} {
		open = append(open, constructionOpenCount(k))
	}
	return constructionSubtree + `, ob AS (
		SELECT o.kind, o.status, o.last_done,
		       (SELECT l.result FROM infra_obligation_log l WHERE l.obligation_id = o.id ORDER BY l.done_on DESC, l.created_at DESC LIMIT 1) AS result
		  FROM infra_obligations o WHERE o.infrastructure_id IN (SELECT id FROM sub) AND o.status <> 'superseded')
	SELECT count(*) FILTER (WHERE kind = 'specification' AND status = 'accepted'),
	       count(*) FILTER (WHERE kind = 'specification' AND status <> 'accepted'),
	       count(*) FILTER (WHERE kind = 'risk_assessment' AND last_done IS NOT NULL),
	       count(*) FILTER (WHERE kind = 'acceptance' AND last_done IS NOT NULL),
	       count(*) FILTER (WHERE kind = 'acceptance' AND result = 'defects'),
	       count(*) FILTER (WHERE kind = 'cybersecurity' AND last_done IS NOT NULL),
	       ` + strings.Join(open, " + ") + `
	  FROM ob`
}

// constructionOpenCount: Unterabfrage „offene Vorgänge der Art im Teilbaum“.
func constructionOpenCount(kind string) string {
	return `(SELECT count(*) FROM ` + constructionKindTable(kind) + ` WHERE ` + constructionOpenCond(kind) + `)`
}

// handoverChecks liest die Prüfliste. cyber: Die Person darf Cybersecurity-Einträge der Anlage sehen.
func (h *Handler) handoverChecks(ctx context.Context, q rowQuerier, lang, infraID string, cyber bool) (handoverList, error) {
	var accepted, pending, gbu, acc, accDefects, sec, records int
	var out handoverList
	if err := q.QueryRow(ctx, handoverSQL(), infraID).Scan(&accepted, &pending, &gbu, &acc, &accDefects, &sec, &records); err != nil {
		return out, err
	}
	checks := "/infrastructure/" + infraID + "?tab=checks"
	add := func(it handoverItem) {
		if !it.OK && !it.Unknown {
			out.Open++
		}
		out.Items = append(out.Items, it)
	}
	spec := handoverItem{Label: tr(lang, "Pflichtenheft abgenommen"), Link: checks, OK: accepted > 0 && pending == 0}
	switch {
	case pending > 0:
		spec.Detail = tr(lang, "%d noch nicht abgenommen", pending)
	case accepted == 0:
		spec.Detail = tr(lang, "noch keines erfasst")
	}
	add(spec)
	missing := func(ok bool) string {
		if ok {
			return ""
		}
		return tr(lang, "noch nicht als durchgeführt erfasst")
	}
	add(handoverItem{Label: tr(lang, "Gefährdungsbeurteilung vorhanden"), Link: checks, OK: gbu > 0, Detail: missing(gbu > 0)})
	a := handoverItem{Label: tr(lang, "Abnahme / Prüfung vor Inbetriebnahme (BetrSichV §14) erfasst"), Link: checks,
		OK: acc > 0 && accDefects == 0, Detail: missing(acc > 0)}
	if accDefects > 0 {
		a.Detail = tr(lang, "mit Mängeln erfasst")
	}
	add(a)
	cy := handoverItem{Label: tr(lang, "Cybersecurity-Bewertung vorhanden"), Link: checks, private: true}
	if cyber {
		cy.OK, cy.Detail = sec > 0, missing(sec > 0)
	} else {
		cy.Unknown, cy.Detail = true, tr(lang, "nicht prüfbar – dafür fehlt das Recht Cybersecurity")
	}
	add(cy)
	open := handoverItem{Label: tr(lang, "Keine offenen Vorgänge aus der Bauphase"), OK: records == 0}
	if records > 0 {
		open.Detail = tr(lang, "%d offen", records)
	}
	add(open)
	return out, nil
}

// handoverCyber: darf die Person die Cybersecurity-Einträge der Anlage sehen?
func (h *Handler) handoverCyber(r *http.Request, infraID string) bool {
	return h.obligationRightsFn(r, infraID)("cybersecurity").View
}

// InfraConstructionOffWeb: POST /infrastructure/{id}/construction/off – „In Betrieb übergeben“: Projektmodus
// beenden. Offene Punkte der Prüfliste verlangen einen Grund (Feld reason).
func (h *Handler) InfraConstructionOffWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_ = r.ParseForm()
	if !h.constructionGate(w, r, id, true) {
		return
	}
	back := "/infrastructure/" + id + "?tab=master"
	reason := strings.TrimSpace(r.FormValue("reason"))
	if utf8.RuneCountInString(reason) > handoverReasonMax {
		infraRedirect(w, r, back, "", errors.New(msgHandoverLong))
		return
	}
	ctx := r.Context()
	u := getUser(r)
	cyber := h.handoverCyber(r, id)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := lockConstruction(ctx, tx); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	var projectID, projectName string
	err = tx.QueryRow(ctx, `SELECT i.construction_project_id::text, COALESCE(p.name, '') FROM infrastructure i
		LEFT JOIN projects p ON p.id = i.construction_project_id
		WHERE i.id = $1::uuid AND i.construction_project_id IS NOT NULL FOR UPDATE OF i`, id).Scan(&projectID, &projectName)
	if errors.Is(err, pgx.ErrNoRows) {
		infraRedirect(w, r, back, "", errors.New(msgConstructionNotOn))
		return
	} else if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	// Historie ist für alle lesbar und deutsch: die Prüfliste dafür immer in der Grundsprache
	list, err := h.handoverChecks(ctx, tx, "de", id, cyber)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if list.Open > 0 && reason == "" {
		infraRedirect(w, r, back, "", errors.New(msgHandoverReason))
		return
	}
	now := time.Now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	if _, err := tx.Exec(ctx, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL, construction_by = NULL,
		installed_at = COALESCE(installed_at, $2::date), updated_at = NOW() WHERE id = $1::uuid`, id, day.Format("2006-01-02")); err != nil {
		infraRedirect(w, r, back, "", database.Refused(err))
		return
	}
	var subtree []string
	if err := tx.QueryRow(ctx, constructionSubtree+` SELECT array_agg(id::text) FROM sub`, id).Scan(&subtree); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	var plans []string
	if h.maint != nil {
		if plans, err = h.maint.Repo().ResumeAfterHandover(ctx, tx, subtree, day, r.FormValue("year_plan") == "1"); err != nil {
			infraRedirect(w, r, back, "", err)
			return
		}
	}
	path := h.infraPathTx(ctx, tx, id)
	msg := "Projektmodus beendet – in Betrieb übergeben (Projekt „" + projectName + "“)"
	if list.Open > 0 {
		var points []string
		other := false
		for _, it := range list.Items {
			switch {
			case it.OK || it.Unknown:
			case it.private:
				other = true
			default:
				points = append(points, it.Label)
			}
		}
		if other {
			points = append(points, "weitere Punkte")
		}
		msg += ". Offene Punkte: " + strings.Join(points, ", ") + ". Grund: " + reason
	} else if reason != "" {
		msg += ". Bemerkung: " + reason
	}
	if err := historyTx(ctx, tx, "infrastructure", id, "update", "construction", projectName, "", msg, u.ID); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if err := historyTx(ctx, tx, "project", projectID, "update", "construction", path, "", "Projektmodus beendet an „"+path+"“ – in Betrieb übergeben", u.ID); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	h.forgetConstruction()
	// was mit der Übergabe schon fällig ist, sofort anlegen; sonst holt es der stündliche Abgleich
	for _, p := range plans {
		if err := h.maint.EnsurePlanTask(context.WithoutCancel(ctx), p, u.ID); err != nil {
			componentLog("wartung").Warn().Err(err).Str("plan", p).Msg("übergabe: auftrag nicht angelegt")
		}
	}
	h.handoverNotify(context.WithoutCancel(ctx), id, path, u.ID)
	done := "In Betrieb übergeben – die Anlage ist wieder für alle mit Recht sichtbar."
	if len(plans) > 0 {
		done += fmt.Sprintf(" %d Wartungspläne laufen ab heute.", len(plans))
	}
	done += " Ist das Projekt „" + projectName + "“ fertig, kannst du es auf der Projektseite abschließen."
	infraRedirect(w, r, back, done, nil)
}

// handoverNotify: Hinweis an die für die Anlage verantwortliche Person (auch geerbt).
func (h *Handler) handoverNotify(ctx context.Context, infraID, path, actor string) {
	to := h.infraEffectiveResp(ctx, infraID).ID
	if to == "" || strings.EqualFold(to, actor) {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/")
	h.systemNotify(ctx, []string{to}, "„"+path+"“ wurde in den Betrieb übergeben.\n"+base+"/infrastructure/"+infraID)
}

// infraProjectBandFor: Stand für die Gruppe „Projekt“ im Menüband; nil, solange der Schalter aus ist.
func (h *Handler) infraProjectBandFor(r *http.Request, id string, card constructionCard) *infraProjectBand {
	if !h.constructionSwitch || h.db == nil {
		return nil
	}
	p := &infraProjectBand{CanSwitch: card.CanSwitch, Own: card.On}
	snap, err := h.constructionSnap(r.Context())
	if err == nil && snap != nil {
		info := snap.Infra[strings.ToLower(id)]
		p.ProjectID = info.ProjectID
		p.Own = info.ProjectID != "" && strings.EqualFold(info.RootID, id)
	}
	return p
}
