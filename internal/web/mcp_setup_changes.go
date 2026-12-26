package web

// „Einrichten“: gemerkter alter Stand (mcp_setup_changes, 90 Tage) mit „Vorher → Nachher“ und
// „Zurücknehmen“ auf der Seite KI-Zugang, und das Übernehmen eines Vorschlags (kind „setup“).
// Sehen und zurücknehmen darf, wer die Seite des Bereichs selbst bearbeiten darf.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const setupChangesPath = "/mcp-zugang?bereich=aenderungen"

// setupRemember: Zeile mit dem alten Stand, bevor geschrieben wird.
func (h *Handler) setupRemember(ctx context.Context, r *http.Request, a setupArea, id string, created bool, before map[string]any) (string, error) {
	b, err := json.Marshal(before)
	if err != nil {
		return "", err
	}
	tokID := any(nil)
	if t, ok := mcpTokenFrom(r); ok && t.ID != "" {
		tokID = t.ID
	}
	var cid string
	err = h.db.QueryRow(ctx, `INSERT INTO mcp_setup_changes (token_id, user_id, area, record_id, created, before)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6::jsonb) RETURNING id::text`,
		tokID, getUser(r).ID, a.Key, id, created, string(b)).Scan(&cid)
	return cid, err
}

func (h *Handler) setupRemembered(ctx context.Context, changeID, recordID, title string, after map[string]any) {
	b, err := json.Marshal(after)
	if err == nil {
		_, err = h.db.Exec(ctx, `UPDATE mcp_setup_changes SET record_id = $2, title = $3, after = $4::jsonb WHERE id = $1::uuid`,
			changeID, recordID, title, string(b))
	}
	if err != nil {
		componentLog("mcp").Error().Err(err).Str("aenderung", changeID).Msg("einrichten: neuen stand merken")
	}
}

func (h *Handler) setupForget(ctx context.Context, changeID string) {
	if _, err := h.db.Exec(ctx, `DELETE FROM mcp_setup_changes WHERE id = $1::uuid`, changeID); err != nil {
		componentLog("mcp").Warn().Err(err).Msg("einrichten: leere änderung entfernen")
	}
}

// setupDiffLine: ein Feld in „Vorher → Nachher“.
type setupDiffLine struct{ Label, Old, New string }

// setupValueText: Wert für die Anzeige.
func setupValueText(f setupField, v any) string {
	switch x := v.(type) {
	case nil:
		return "–"
	case bool:
		if x {
			return "ja"
		}
		return "nein"
	case string:
		if x == "" {
			return "–"
		}
		return truncateRunes(x, 600)
	case float64:
		return fmt.Sprint(x)
	case []any:
		var lines []string
		for i, e := range x {
			m := setupMap(e)
			var parts []string
			for _, sf := range f.Items {
				if sf.Key == "id" {
					continue
				}
				if s := setupValueText(sf, m[sf.Key]); s != "–" && s != "nein" {
					parts = append(parts, sf.Label+": "+s)
				}
			}
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, strings.Join(parts, " · ")))
		}
		if len(lines) == 0 {
			return "–"
		}
		return truncateRunes(strings.Join(lines, "\n"), 4000)
	}
	return fmt.Sprint(v)
}

func setupDiff(a setupArea, before, after map[string]any) []setupDiffLine {
	var out []setupDiffLine
	for _, f := range a.Fields {
		if f.ReadOnly || reflect.DeepEqual(before[f.Key], after[f.Key]) {
			continue
		}
		out = append(out, setupDiffLine{Label: f.Label, Old: setupValueText(f, before[f.Key]), New: setupValueText(f, after[f.Key])})
	}
	return out
}

// setupChangeView: eine Zeile auf der Seite KI-Zugang.
type setupChangeView struct {
	ID, AreaLabel, Title, TokenName, UserName string
	Created                                   time.Time
	New                                       bool
	Lines                                     []setupDiffLine
	UndoneAt                                  *time.Time
}

const setupChangeLimit = 100

// listSetupChanges: die neuesten Änderungen, deren Bereich die Person selbst bearbeiten darf.
func (h *Handler) listSetupChanges(r *http.Request) ([]setupChangeView, error) {
	rows, err := h.db.Query(r.Context(), `SELECT c.id::text, c.area, c.record_id, c.title, c.created, c.before, c.after, c.created_at, c.undone_at,
		COALESCE(t.name, ''), COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username, '')
		FROM mcp_setup_changes c
		LEFT JOIN mcp_tokens t ON t.id = c.token_id
		LEFT JOIN users u ON u.id = c.user_id
		WHERE c.after IS NOT NULL AND c.created_at > now() - make_interval(days => $1)
		ORDER BY c.created_at DESC, c.id DESC LIMIT 500`, setupChangeKeep)
	if err != nil {
		return nil, err
	}
	type row struct {
		v             setupChangeView
		area, record  string
		before, after []byte
	}
	var all []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.v.ID, &x.area, &x.record, &x.v.Title, &x.v.New, &x.before, &x.after, &x.v.Created, &x.v.UndoneAt,
			&x.v.TokenName, &x.v.UserName); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []setupChangeView
	for _, x := range all {
		a, ok := setupAreaByKey(x.area)
		if !ok || len(out) >= setupChangeLimit || !a.Can(h, r, x.record) {
			continue
		}
		before, after := map[string]any{}, map[string]any{}
		_ = json.Unmarshal(x.before, &before)
		_ = json.Unmarshal(x.after, &after)
		x.v.AreaLabel, x.v.Lines = a.Label, setupDiff(a, before, after)
		out = append(out, x.v)
	}
	return out, nil
}

// setupUndo nimmt eine Änderung zurück; nur, solange niemand danach etwas geändert hat.
func (h *Handler) setupUndo(r *http.Request, changeID string) error {
	ctx := r.Context()
	var area, record string
	var created bool
	var rawBefore, rawAfter []byte
	err := h.db.QueryRow(ctx, `SELECT area, record_id, created, before, after FROM mcp_setup_changes
		WHERE id = $1::uuid AND undone_at IS NULL AND after IS NOT NULL AND created_at > now() - make_interval(days => $2)`,
		changeID, setupChangeKeep).Scan(&area, &record, &created, &rawBefore, &rawAfter)
	if err != nil {
		if isNoRows(err) {
			return uiError("Diese Änderung gibt es nicht mehr oder sie ist schon zurückgenommen.")
		}
		return err
	}
	a, ok := setupAreaByKey(area)
	if !ok || setupViewer(r) || !a.Can(h, r, record) {
		return errKISetupDenied
	}
	lock := mcpWorkLock("setup:"+a.Key, record)
	lock.Lock()
	defer lock.Unlock()
	before, after := map[string]any{}, map[string]any{}
	if err := json.Unmarshal(rawBefore, &before); err != nil {
		before = map[string]any{}
	}
	if err := json.Unmarshal(rawAfter, &after); err != nil {
		return err
	}
	cur, err := h.setupLoad(ctx, a, record)
	if err != nil {
		if errors.Is(err, errKISetupNotFound) {
			return uiError("Den Datensatz gibt es nicht mehr.")
		}
		return err
	}
	if diff := setupDiffKeys(a, cur, after); len(diff) > 0 {
		return uiError("Nicht zurückgenommen – danach wurde etwas geändert: " + setupLabels(a, diff))
	}
	changed := map[string]any{}
	if !created {
		for _, k := range setupDiffKeys(a, before, after) {
			if f, _ := a.field(k); !f.ReadOnly && !f.Propose {
				changed[k] = before[k]
			}
		}
		keys := make([]string, 0, len(changed))
		for k := range changed {
			keys = append(keys, k)
		}
		if err := h.setupFieldsAllowed(r, a, keys); err != nil {
			return err
		}
	}
	// Erst belegen, damit zwei gleichzeitige Klicks nicht zweimal schreiben.
	bg := context.WithoutCancel(ctx)
	tag, err := h.db.Exec(bg, `UPDATE mcp_setup_changes SET undone_at = now(), undone_by = $2::uuid WHERE id = $1::uuid AND undone_at IS NULL`,
		changeID, getUser(r).ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return uiError("Diese Änderung gibt es nicht mehr oder sie ist schon zurückgenommen.")
	}
	switch {
	case created:
		err = a.Off(h, r, record)
	case len(changed) > 0:
		_, err = a.Save(h, r, record, cur, changed)
	}
	if err != nil {
		if _, uerr := h.db.Exec(bg, `UPDATE mcp_setup_changes SET undone_at = NULL, undone_by = NULL WHERE id = $1::uuid`, changeID); uerr != nil {
			componentLog("mcp").Error().Err(uerr).Msg("einrichten: zurücknehmen freigeben")
		}
		return err
	}
	componentLog("mcp").Info().Str("user", getUser(r).ID).Str("bereich", a.Key).Str("id", record).Msg("einrichten: änderung zurückgenommen")
	return nil
}

// MCPSetupUndoWeb: POST /mcp-zugang/aenderung/{id}/zuruecknehmen.
func (h *Handler) MCPSetupUndoWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canOpenMCPAccess(r) || foreignSite(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if h.MaintLocked() {
		http.Error(w, errMaintLater, http.StatusServiceUnavailable)
		return
	}
	if err := h.setupUndo(r, id); err != nil {
		if errors.Is(err, errKISetupDenied) {
			http.Error(w, errKISetupDenied.Error(), http.StatusForbidden)
			return
		}
		d := h.mcpAccessData(r)
		d.Msg = h.errText(r, err)
		h.mcpShowPage(w, r, &d, "aenderungen")
		return
	}
	http.Redirect(w, r, setupChangesPath+"&msg=set_undone", http.StatusSeeOther)
}

// ── Vorschläge ──────────────────────────────────────────────

// setupProposalVisibleRef: darf die Person den Datensatz des Vorschlags bearbeiten?
func (h *Handler) setupProposalVisibleRef(r *http.Request, linkRef string) bool {
	parts := strings.SplitN(linkRef, ":", 3)
	if len(parts) != 3 || parts[0] != "setup" {
		return false
	}
	a, ok := setupAreaByKey(parts[1])
	return ok && a.Can(h, r, parts[2])
}

type setupProposalRowView struct {
	Field, Label, Old, New string
	Allowed                bool // die Person darf dieses Feld übernehmen
}

// MCPSetupProposalData: Seite „KI-Vorschlag: Einrichten“.
type MCPSetupProposalData struct {
	BaseData
	P        *mcpProposalRow
	Area     string
	Rows     []setupProposalRowView
	Pending  bool
	Expired  bool
	CanApply bool
	CanList  bool
	Error    string
}

func (h *Handler) renderSetupProposal(w http.ResponseWriter, r *http.Request, p *mcpProposalRow, status int, errText string) {
	d := MCPSetupProposalData{BaseData: h.baseData(r, "mcp-proposals", "KI-Vorschlag", "KI-Zugang (MCP)"),
		P: p, CanList: h.canOpenMCPProposals(r), Error: errText}
	a, ok := setupAreaByKey(p.Setup.Area)
	may := ok && !setupViewer(r) && a.Can(h, r, p.Setup.ID)
	if ok {
		d.Area = a.Label
		for _, c := range p.Setup.Changes {
			f, _ := a.field(c.Field)
			allowed := may && (a.FieldCan == nil || a.FieldCan(h, r, c.Field))
			d.CanApply = d.CanApply || allowed
			d.Rows = append(d.Rows, setupProposalRowView{Field: c.Field, Label: f.Label, Old: setupValueText(f, c.Old),
				New: setupValueText(f, c.New), Allowed: allowed})
		}
	}
	d.Pending = p.AppliedAt == nil
	d.Expired = d.Pending && time.Now().After(p.Expires)
	d.CanApply = d.CanApply && d.Pending && !d.Expired
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "mcp_setup_proposal", d)
}

// MCPSetupApplyWeb: POST /ki-vorschlag/{id}/einrichten (field …) – die angehakten Felder
// übernehmen. Es gilt das Recht der Person, die übernimmt, und der Bestand darf sich nicht
// geändert haben.
func (h *Handler) MCPSetupApplyWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.mcpProposalFromRequest(w, r)
	if !ok {
		return
	}
	if p.Kind != mcpProposalSetup || foreignSite(r) {
		http.Error(w, "Vorschlag nicht gefunden", http.StatusNotFound)
		return
	}
	a, known := setupAreaByKey(p.Setup.Area)
	if !known || setupViewer(r) || !a.Can(h, r, p.Setup.ID) {
		http.Error(w, "Keine Berechtigung: dafür fehlt dir das Recht der Seite", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	chosen := map[string]bool{}
	for _, f := range r.Form["field"] {
		chosen[f] = true
	}
	var changes []setupProposalChange
	var keys []string
	for _, c := range p.Setup.Changes {
		if chosen[c.Field] {
			changes = append(changes, c)
			keys = append(keys, c.Field)
		}
	}
	switch {
	case p.AppliedAt != nil:
		h.renderSetupProposal(w, r, p, http.StatusConflict, "Der Vorschlag ist bereits übernommen.")
		return
	case time.Now().After(p.Expires):
		h.renderSetupProposal(w, r, p, http.StatusGone, "Der Vorschlag ist abgelaufen – bitte die KI einen neuen machen lassen.")
		return
	case h.MaintLocked():
		h.renderSetupProposal(w, r, p, http.StatusServiceUnavailable, errMaintLater)
		return
	case len(changes) == 0:
		h.renderSetupProposal(w, r, p, http.StatusBadRequest, "Bitte mindestens eine Änderung ankreuzen.")
		return
	}
	if err := h.setupFieldsAllowed(r, a, keys); err != nil {
		http.Error(w, "Keine Berechtigung: "+err.Error(), http.StatusForbidden)
		return
	}
	lock := mcpWorkLock("setup:"+a.Key, p.Setup.ID)
	lock.Lock()
	defer lock.Unlock()
	ctx := r.Context()
	cur, err := h.setupLoad(ctx, a, p.Setup.ID)
	if err != nil {
		h.renderSetupProposal(w, r, p, http.StatusConflict, h.errText(r, err))
		return
	}
	for _, c := range changes {
		if !reflect.DeepEqual(cur[c.Field], c.Old) {
			f, _ := a.field(c.Field)
			h.renderSetupProposal(w, r, p, http.StatusConflict, "Nicht übernommen – inzwischen geändert: "+f.Label)
			return
		}
	}
	bg := context.WithoutCancel(ctx)
	tag, err := h.db.Exec(bg, `UPDATE mcp_proposals SET applied_at = now(), applied_by = $2::uuid
		WHERE id = $1::uuid AND applied_at IS NULL AND expires_at > now()`, p.ID, getUser(r).ID)
	if err != nil {
		h.renderSetupProposal(w, r, p, http.StatusInternalServerError, h.errText(r, err))
		return
	}
	if tag.RowsAffected() != 1 {
		h.renderSetupProposal(w, r, p, http.StatusConflict, "Der Vorschlag ist inzwischen übernommen oder verworfen.")
		return
	}
	for i, c := range changes {
		if err := a.Apply(h, r, p.Setup.ID, c.Field, c.New); err != nil {
			if i == 0 { // nichts geschrieben: Vorschlag bleibt offen
				_, _ = h.db.Exec(bg, `UPDATE mcp_proposals SET applied_at = NULL, applied_by = NULL WHERE id = $1::uuid`, p.ID)
			}
			h.renderSetupProposal(w, r, p, http.StatusBadRequest, h.errText(r, err))
			return
		}
	}
	componentLog("mcp").Info().Str("user", getUser(r).ID).Str("vorschlag", p.ID).Str("bereich", a.Key).Msg("einrichten: vorschlag übernommen")
	http.Redirect(w, r, "/ki-vorschlag/"+p.ID, http.StatusSeeOther)
}
