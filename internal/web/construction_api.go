// Projektmodus B2: Schnittstelle, App, Copilot/KI-Zugang, Abgleich und Messwerte. Regel wie überall:
// Anlagen im Bau kennt nur, wer beteiligt ist oder das Sonderrecht hat; bei Ladefehlern gesperrt.
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/calc"
	"pdh/internal/modules/maintenance"
)

// constructionCtxSight: Bau-Sicht der Person im Kontext (Web, Copilot, KI-Zugang). Ohne Person
// (Hintergrundläufe wie Abruf und zeitgesteuerter Export) ok = false: dort wird nicht gefiltert.
func (h *Handler) constructionCtxSight(ctx context.Context) (constructionSight, bool) {
	u, ok := ctx.Value("user").(*users.User)
	if !ok || u == nil {
		return constructionSight{}, false
	}
	cs := h.constructionSightFor(ctx, u.ID, string(u.Role))
	return cs, cs.Active()
}

// APIInfraList: Treffer- und Kinderlisten von /api/v1/infrastructure. Gesperrt bleibt nur der oberste
// Knoten im Bau, ohne Angaben; alles darunter fällt weg (wie der Baum).
func (h *Handler) APIInfraList(r *http.Request, items []*infrastructure.Infrastructure) []*infrastructure.Infrastructure {
	req, code, _ := h.apiReq(r, apiNoPerm)
	if code != 0 {
		req = r
	}
	cs, _ := h.constructionTreeSight(req)
	if !cs.Active() {
		return markAPIConstruction(items, cs)
	}
	kept := make([]*infrastructure.Infrastructure, 0, len(items))
	for _, i := range items {
		if i != nil && (!cs.Locked(i.ID) || (!cs.Broken && cs.Root[i.ID] == i.ID)) {
			kept = append(kept, i)
		}
	}
	return markAPIConstruction(kept, cs)
}

// APIInfraStats: Zählung nach Art ohne die für die Person gesperrten Unteranlagen.
func (h *Handler) APIInfraStats(r *http.Request, stats map[string]int) map[string]int {
	req, code, _ := h.apiReq(r, apiNoPerm)
	if code != 0 {
		req = r
	}
	cs := h.constructionSight(req)
	if !cs.Active() {
		return stats
	}
	if cs.Broken || h.db == nil {
		return map[string]int{}
	}
	var hide []string
	for _, id := range cs.blockedIDs() {
		if cs.Root[id] != id {
			hide = append(hide, id)
		}
	}
	rows, err := h.db.Query(r.Context(), `SELECT type::text, COUNT(*) FROM infrastructure
		WHERE active AND id <> ALL($1::uuid[]) GROUP BY type`, append([]string{}, hide...))
	if err != nil {
		return map[string]int{}
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var t string
		var n int
		if rows.Scan(&t, &n) != nil {
			return map[string]int{}
		}
		out[t] = n
	}
	return out
}

// constructionExportName: Anlagenname in Exporten der Schnittstelle (CSV der eigenen Zeiten).
func (h *Handler) constructionExportName(r *http.Request, infraID, name string) string {
	if infraID == "" {
		return name
	}
	sight, valid := h.constructionAPISight(r)
	if valid && sight.Locked(constructionUUID(infraID)) {
		return tr(h.requestLang(r), constructionNeutralName)
	}
	return name
}

var (
	apiTimeStartRe = regexp.MustCompile(`^/time/?$`)
	apiStepRe      = regexp.MustCompile(`^/maintenance/tasks/` + uuidRe + `/steps/([^/]+)/?$`)
)

// constructionAPIWriteDenied: schreibende Wege ohne Anlagenfeld, deren Ziel an einer Anlage im Bau
// hängt – Zeit auf einen Vorgang starten, Wert an einer Station eines Rundgangs.
func (h *Handler) constructionAPIWriteDenied(r *http.Request, path string) bool {
	m := apiStepRe.FindStringSubmatch(path)
	isTime := apiTimeStartRe.MatchString(path)
	if r.Method != http.MethodPost || (!isTime && m == nil) {
		return false
	}
	uid, valid := h.apiTokenUser(r)
	if !valid {
		return false // die Anmeldung der Route antwortet selbst
	}
	sight, _ := h.constructionAPISight(r)
	if !sight.Active() {
		return false
	}
	if m != nil {
		return h.constructionStepLocked(r.Context(), sight, strings.ToLower(m[1]), m[2])
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var in struct {
		RefType string `json:"ref_type"`
		RefID   string `json:"ref_id"`
	}
	if json.NewDecoder(bytes.NewReader(raw)).Decode(&in) != nil || in.RefID == "" {
		return false // ohne Vorgang prüft das Schreibnetz das Anlagenfeld
	}
	role := ""
	if h.users != nil {
		if u, err := h.users.GetByID(r.Context(), uid); err == nil && u != nil {
			role = string(u.Role)
		}
	}
	return h.recordLocked(r.Context(), uid, role, refAlias(in.RefType), in.RefID)
}

// constructionStepLocked: gehört der Schritt zu einer Station an einer gesperrten Anlage im Bau?
// Fehler beim Lesen sperren.
func (h *Handler) constructionStepLocked(ctx context.Context, cs constructionSight, taskID, ref string) bool {
	if !cs.Active() {
		return false
	}
	if h.maint == nil {
		return true
	}
	steps, err := h.maint.Steps(ctx, taskID)
	if err != nil {
		return true
	}
	find := func(id string) (locked, found bool) {
		for _, s := range steps {
			if s != nil && strings.EqualFold(s.ID, id) {
				return s.StationInfraID != "" && cs.Locked(s.StationInfraID), true
			}
		}
		return false, false
	}
	if locked, found := find(ref); found {
		return locked
	}
	// Vorschau-, Messwert- und Alias-Kennungen so auflösen wie beim Speichern
	id, err := h.maint.ResolveStep(ctx, taskID, ref)
	if errors.Is(err, maintenance.ErrStepNotFound) || errors.Is(err, maintenance.ErrStepGone) {
		return false // das Speichern lehnt selbst ab
	}
	if err != nil {
		return true
	}
	if steps, err = h.maint.Steps(ctx, taskID); err != nil {
		return true
	}
	locked, found := find(id)
	return locked || !found
}

// blankStep: Werte einer Station im Bau (Wert, Personen, Zeit, Bilder) nicht ausliefern.
func blankStep(s *maintenance.TaskStep) {
	s.Value, s.InRange, s.CheckedAt, s.CheckedBy, s.UpdatedBy = "", nil, nil, "", ""
	s.RefImages, s.DocImages = []maintenance.ChecklistImage{}, []maintenance.ChecklistImage{}
}

// constructionStepKeys: dieselben Felder in JSON-Antworten des Wartungsmoduls.
var constructionStepKeys = []string{"value", "in_range", "checked_at", "checked_by", "updated_by", "ref_images", "doc_images"}

// constructionMappingsLocked: nennt eine der Import-Zuordnungen eine gesperrte Anlage? Fehler: ja.
func (h *Handler) constructionMappingsLocked(ctx context.Context, cs constructionSight, mappingIDs []string) bool {
	if !cs.Active() {
		return false
	}
	ids := []string{}
	for _, id := range mappingIDs {
		if u := constructionUUID(id); u != "" {
			ids = append(ids, u)
		}
	}
	if len(ids) == 0 {
		return false
	}
	if cs.Broken || h.db == nil {
		return true
	}
	rows, err := h.db.Query(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM import_mappings WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return true
	}
	defer rows.Close()
	for rows.Next() {
		var infra string
		if rows.Scan(&infra) != nil || cs.Locked(infra) {
			return true
		}
	}
	return rows.Err() != nil
}

// ── Messwerte: Zuordnungen, berechnete Werte, Vorschläge ──

// constructionInputsLocked: greift eine Formel auf einen Wert einer gesperrten Anlage zu?
func (h *Handler) constructionInputsLocked(ctx context.Context, inputs []calc.InputRef) bool {
	cs, active := h.constructionCtxSight(ctx)
	if !active {
		return false
	}
	ids := make([]string, 0, len(inputs))
	for _, in := range inputs {
		ids = append(ids, in.MappingID)
	}
	return h.constructionMappingsLocked(ctx, cs, ids)
}

// calcValuesFor: berechnete Werte ohne die der gesperrten Anlagen. Rechnet ein sichtbarer Wert mit
// einem gesperrten, fehlen dessen Name und Stand sowie das Ergebnis.
func (h *Handler) calcValuesFor(ctx context.Context, values []calc.Value) []calc.Value {
	cs, active := h.constructionCtxSight(ctx)
	if !active {
		return values
	}
	out := make([]calc.Value, 0, len(values))
	for _, v := range values {
		if cs.Locked(constructionUUID(v.InfraID)) {
			continue
		}
		locked := false
		versions := append([]calc.Version(nil), v.Versions...)
		for i := range versions {
			inputs := append([]calc.Input(nil), versions[i].Inputs...)
			for k := range inputs {
				if h.constructionMappingsLocked(ctx, cs, []string{inputs[k].MappingID}) {
					inputs[k].Label, inputs[k].Value, inputs[k].ReceivedAt, inputs[k].NoValue = constructionNeutralName, "", nil, true
					locked = true
				}
			}
			versions[i].Inputs = inputs
		}
		v.Versions = versions
		if locked {
			v.LastValue, v.LastAt, v.Reason = "", nil, ""
		}
		out = append(out, v)
	}
	return out
}

// calcCandidatesFor: wählbare Eingangswerte ohne die der gesperrten Anlagen.
func (h *Handler) calcCandidatesFor(ctx context.Context, list []calc.Candidate) []calc.Candidate {
	cs, active := h.constructionCtxSight(ctx)
	if !active {
		return list
	}
	out := make([]calc.Candidate, 0, len(list))
	for _, c := range list {
		if !cs.Locked(constructionUUID(c.InfraID)) {
			out = append(out, c)
		}
	}
	return out
}
