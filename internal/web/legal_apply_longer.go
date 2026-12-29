package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Rechtskataster: Eine vorhandene Prüfpflicht mit längerem Abstand, als die Pflicht verlangt, darf zugeordnet werden –
// aber nur mit ausdrücklicher Bestätigung. Das Kataster ändert den Abstand der Prüfpflicht nie.

// legalLonger: Warnung der Vorschau zu einer Möglichkeit (Value wie in legalPlantOption).
type legalLonger struct{ ID, Value, Title, Has, Wants string }

func legalLongerField(oid string) string { return "laenger_" + oid }

// legalChoiceID: Kennung der Prüfpflicht aus der Wahl „vorhandene zuordnen“ (o:<Kennung>, dahinter darf mehr stehen).
func legalChoiceID(choice string) string {
	rest, ok := strings.CutPrefix(choice, "o:")
	id, _, _ := strings.Cut(rest, ":")
	if !ok || !bareUUIDRe.MatchString(id) {
		return ""
	}
	return id
}

// legalLongerOf: Prüfpflichten mit längerem Abstand als d (einmalig zählt als länger), je mit Titel und Abstand.
func (h *Handler) legalLongerOf(ctx context.Context, d legalDuty, ids []string) (map[string]legalPlantTerm, error) {
	out := map[string]legalPlantTerm{}
	if d.Months <= 0 || len(ids) == 0 {
		return out, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, title, COALESCE(interval_months, 0) FROM infra_obligations
		WHERE id = ANY($1::uuid[]) AND (COALESCE(interval_months, 0) = 0 OR interval_months > $2)`, ids, d.Months)
	if err != nil {
		return nil, err
	}
	var id, title string
	var months int
	_, err = pgx.ForEachRow(rows, []any{&id, &title, &months}, func() error {
		out[id] = legalPlantTerm{title, months}
		return nil
	})
	return out, err
}

type legalPlantTerm struct {
	title  string
	months int
}

// legalMarkLonger ergänzt die Vorschau um die Warnungen.
func (h *Handler) legalMarkLonger(ctx context.Context, lang string, d legalDuty, plants []legalPlant) error {
	var ids []string
	for _, p := range plants {
		for _, o := range p.Options {
			if id := legalChoiceID(o.Value); id != "" {
				ids = append(ids, id)
			}
		}
	}
	long, err := h.legalLongerOf(ctx, d, ids)
	if err != nil {
		return err
	}
	for i, p := range plants {
		for _, o := range p.Options {
			id := legalChoiceID(o.Value)
			if t, ok := long[id]; ok {
				plants[i].Longer = append(plants[i].Longer, legalLonger{id, o.Value, t.title, legalTermText(lang, t.months, false, false), legalTermText(lang, d.Months, d.TermMax, false)})
			}
		}
	}
	return nil
}

// legalLongerConfirmed: Zuordnen einer Prüfpflicht mit längerem Abstand nur mit Haken in der Vorschau. Gezählt werden nur
// Prüfpflichten an Anlagen, an denen die Person sie pflegen darf – über andere sagt die Meldung nichts.
func (h *Handler) legalLongerConfirmed(r *http.Request, d legalDuty) error {
	var ids []string
	for _, plant := range r.PostForm["anlage"] {
		id := legalChoiceID(r.PostForm.Get("wahl_" + plant))
		if id != "" && r.PostForm.Get(legalLongerField(id)) != "1" && bareUUIDRe.MatchString(plant) && h.obligationRightsFn(r, plant)(d.Kind).Edit {
			ids = append(ids, id)
		}
	}
	long, err := h.legalLongerOf(r.Context(), d, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, ok := long[id]; ok {
			return inField(legalLongerField(id), uiError("Eine gewählte Prüfpflicht hat einen längeren Abstand, als die Pflicht verlangt. Bitte bestätigen, dass sie trotzdem zugeordnet werden soll, oder überspringen."))
		}
	}
	return nil
}
