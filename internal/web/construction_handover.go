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
	msgHandoverReason  = "Es gibt offene Punkte – bitte einen Grund für die Übergabe angeben."
	msgHandoverClassic = "Es gibt offene Punkte – bitte in der neuen Oberfläche übergeben und dort einen Grund angeben."
	msgHandoverLong    = "Der Grund darf höchstens 500 Zeichen lang sein."
	handoverReasonMax  = 500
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
	// Hidden: die Person sieht keinen offenen Punkt, es gibt aber welche – Grund ist Pflicht, genannt wird nichts
	Hidden bool
}

// handoverSQL: Zahlen der Prüfliste zur Anlage $1 samt Unteranlagen. $2 = Anlagen, deren Cybersecurity-Einträge
// die Person sehen darf, $3 = deren übrige Nachweise; records = Unterabfragen der offenen Vorgänge.
func handoverSQL(records []string) string {
	return constructionSubtree + `, ob AS (
		SELECT o.kind, o.status, o.last_done,
		       (SELECT l.result FROM infra_obligation_log l WHERE l.obligation_id = o.id ORDER BY l.done_on DESC, l.created_at DESC LIMIT 1) AS result
		  FROM infra_obligations o WHERE o.infrastructure_id IN (SELECT id FROM sub) AND o.status <> 'superseded'
		   AND o.infrastructure_id = ANY(CASE WHEN o.kind = 'cybersecurity' THEN $2::uuid[] ELSE $3::uuid[] END))
	SELECT count(*) FILTER (WHERE kind = 'specification' AND status = 'accepted'),
	       count(*) FILTER (WHERE kind = 'specification' AND status <> 'accepted'),
	       count(*) FILTER (WHERE kind = 'risk_assessment' AND last_done IS NOT NULL),
	       count(*) FILTER (WHERE kind = 'acceptance' AND last_done IS NOT NULL),
	       count(*) FILTER (WHERE kind = 'acceptance' AND result = 'defects'),
	       count(*) FILTER (WHERE kind = 'cybersecurity' AND last_done IS NOT NULL),
	       ` + strings.Join(records, " + ") + `
	  FROM ob`
}

// handoverRights: die Anlagen des Teilbaums, deren Nachweise bzw. Cybersecurity-Einträge die Person sehen darf,
// und die Zahl der Anlagen im Teilbaum.
func (h *Handler) handoverRights(r *http.Request, q rowQuerier, infraID string) (plain, cyber []string, total int, err error) {
	var sub []string
	if err = q.QueryRow(r.Context(), constructionSubtree+` SELECT COALESCE(array_agg(id::text), '{}') FROM sub`, infraID).Scan(&sub); err != nil {
		return nil, nil, 0, err
	}
	plain, cyber = []string{}, []string{}
	u := getUser(r)
	if u == nil || h.rbac == nil || !h.canViewInfra(r) {
		return plain, cyber, len(sub), nil
	}
	check, batched := h.recordPermBatch(r.Context(), u.ID, string(u.Role), "infrastructure", sub)
	for _, id := range sub {
		has := func(p string) bool {
			if batched {
				return check(id, p)
			}
			return h.hasPermRec(r, p, "infrastructure", id)
		}
		if !has("infrastructure.view") && !has("infrastructure.edit") {
			continue
		}
		plain = append(plain, id)
		if has(permInfraCyber) {
			cyber = append(cyber, id)
		}
	}
	return plain, cyber, len(sub), nil
}

// handoverRecords: Unterabfragen „offene Vorgänge im Teilbaum“ mit der Sicht der Listen ab Platzhalter n+1;
// limited = die Person sieht womöglich nicht alle.
func (h *Handler) handoverRecords(r *http.Request, n int) (parts []string, args []any, limited bool) {
	sc := h.requestScope(r)
	limited = sc != nil && (sc.limitsSight() || len(sc.Views) > 0)
	for _, k := range []struct{ kind, ref string }{{"fault", "fault"}, {"ticket", "ticket"}, {"task", "task"},
		{"maintenance_task", "maintenance_task"}, {"setup", setupRef}} {
		cond := ""
		if k.kind == "setup" && !h.hasAnyPerm(r, permSetupView, permSetupEdit) {
			cond, limited = " AND FALSE", true
		} else {
			c, a := sightSQL(sc, k.ref, "hx", n+len(args))
			cond, args = c, append(args, a...)
		}
		parts = append(parts, `(SELECT count(*) FROM `+constructionKindTable(k.kind)+` hx WHERE `+constructionOpenCond(k.kind)+cond+`)`)
	}
	return parts, args, limited
}

// handoverAnyOpen: gibt es im Teilbaum überhaupt offene Punkte, unabhängig von der Sicht? Nur ja/nein, damit
// die Pflicht zum Grund nicht davon abhängt, wer übergibt.
func handoverAnyOpen(ctx context.Context, q rowQuerier, infraID string) (bool, error) {
	var parts []string
	for _, k := range []string{"fault", "ticket", "task", "maintenance_task", "setup"} {
		parts = append(parts, `(SELECT count(*) FROM `+constructionKindTable(k)+` hx WHERE `+constructionOpenCond(k)+`)`)
	}
	var sub []string
	if err := q.QueryRow(ctx, constructionSubtree+` SELECT COALESCE(array_agg(id::text), '{}') FROM sub`, infraID).Scan(&sub); err != nil {
		return false, err
	}
	var accepted, pending, gbu, acc, accDefects, sec, records int
	if err := q.QueryRow(ctx, handoverSQL(parts), infraID, sub, sub).
		Scan(&accepted, &pending, &gbu, &acc, &accDefects, &sec, &records); err != nil {
		return false, err
	}
	return accepted == 0 || pending > 0 || gbu == 0 || acc == 0 || accDefects > 0 || sec == 0 || records > 0, nil
}

// handoverChecks liest die Prüfliste nach der Sicht der Person: Gezählt wird nur, was sie sehen darf. Sieht sie
// nicht alle Unteranlagen, ist ein Punkt ohne sichtbaren Mangel „nicht vollständig prüfbar“ – das hängt nur an
// ihren Rechten und verrät nichts über verdeckte Einträge.
func (h *Handler) handoverChecks(r *http.Request, q rowQuerier, lang, infraID string) (handoverList, error) {
	var accepted, pending, gbu, acc, accDefects, sec, records int
	var out handoverList
	plain, cyber, total, err := h.handoverRights(r, q, infraID)
	if err != nil {
		return out, err
	}
	parts, args, limitedRecords := h.handoverRecords(r, 3)
	if err := q.QueryRow(r.Context(), handoverSQL(parts), append([]any{infraID, cyber, plain}, args...)...).
		Scan(&accepted, &pending, &gbu, &acc, &accDefects, &sec, &records); err != nil {
		return out, err
	}
	checks := "/infrastructure/" + infraID + "?tab=checks"
	partial := len(plain) < total
	partly := tr(lang, "nicht vollständig prüfbar – nicht alle Unteranlagen sind für dich sichtbar")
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
	case partial:
		spec.OK, spec.Unknown, spec.Detail = false, true, partly
	case accepted == 0:
		spec.Detail = tr(lang, "noch keines erfasst")
	}
	add(spec)
	exists := func(label string, found, part bool) handoverItem {
		it := handoverItem{Label: label, Link: checks, OK: found}
		switch {
		case found:
		case part:
			it.Unknown, it.Detail = true, partly
		default:
			it.Detail = tr(lang, "noch nicht als durchgeführt erfasst")
		}
		return it
	}
	add(exists(tr(lang, "Gefährdungsbeurteilung vorhanden"), gbu > 0, partial))
	a := exists(tr(lang, "Abnahme / Prüfung vor Inbetriebnahme (BetrSichV §14) erfasst"), acc > 0, partial)
	switch {
	case accDefects > 0:
		a.OK, a.Unknown, a.Detail = false, false, tr(lang, "mit Mängeln erfasst")
	case partial:
		a.OK, a.Unknown, a.Detail = false, true, partly
	}
	add(a)
	cy := exists(tr(lang, "Cybersecurity-Bewertung vorhanden"), sec > 0, len(cyber) < total)
	if len(cyber) == 0 {
		cy.OK, cy.Unknown, cy.Detail = false, true, tr(lang, "nicht prüfbar – dafür fehlt das Recht Cybersecurity")
	}
	cy.private = true
	add(cy)
	open := handoverItem{Label: tr(lang, "Keine offenen Vorgänge aus der Bauphase"), OK: records == 0}
	switch {
	case records > 0:
		open.Detail = tr(lang, "%d offen", records)
	case limitedRecords:
		open.Detail = tr(lang, "soweit für dich sichtbar")
	}
	add(open)
	if out.Open == 0 {
		if out.Hidden, err = handoverAnyOpen(r.Context(), q, infraID); err != nil {
			return out, err
		}
	}
	return out, nil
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
	list, err := h.handoverChecks(r, tx, "de", id)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	if (list.Open > 0 || list.Hidden) && reason == "" {
		msg := msgHandoverReason
		if !h.newFrameFor(r) {
			msg = msgHandoverClassic
		}
		infraRedirect(w, r, back, "", errors.New(msg))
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
	var unchecked []string
	for _, it := range list.Items {
		if it.Unknown && !it.private {
			unchecked = append(unchecked, it.Label)
		}
	}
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
	} else if list.Hidden {
		msg += ". Offene Punkte: weitere Punkte. Grund: " + reason
	} else if reason != "" {
		msg += ". Bemerkung: " + reason
	}
	if len(unchecked) > 0 {
		msg += ". Nicht vollständig prüfbar: " + strings.Join(unchecked, ", ")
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
