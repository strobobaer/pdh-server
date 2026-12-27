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
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const setupChangesPath = "/mcp-zugang?bereich=aenderungen"

// setupRemember merkt alten und neuen Stand in der Transaktion des Schreibens: ohne Eintrag zum
// Zurücknehmen wird nichts geschrieben.
func (h *Handler) setupRemember(ctx context.Context, r *http.Request, tx pgx.Tx, a setupArea, id string, created bool, before, after map[string]any) error {
	b, err := json.Marshal(before)
	if err != nil {
		return err
	}
	n, err := json.Marshal(after)
	if err != nil {
		return err
	}
	tokID := any(nil)
	if t, ok := mcpTokenFrom(r); ok && t.ID != "" {
		tokID = t.ID
	}
	_, err = tx.Exec(ctx, `INSERT INTO mcp_setup_changes (token_id, user_id, area, record_id, title, created, before, after)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8::jsonb)`,
		tokID, getUser(r).ID, a.Key, id, setupTitle(a, after), created, string(b), string(n))
	return err
}

// setupDiffLine: ein Feld in „Vorher → Nachher“.
type setupDiffLine struct{ Label, Old, New string }

// Längen der gekürzten Anzeige: ein Text, eine Liste.
const (
	setupTextCut = 600
	setupListCut = 4000
)

// setupValueText: Wert für die Anzeige, gekürzt (Liste der Änderungen).
func setupValueText(f setupField, v any) string {
	switch x := v.(type) {
	case string:
		return truncateRunes(setupValueFull(f, x), setupTextCut)
	case []any, map[string]any:
		return truncateRunes(setupValueFull(f, x), setupListCut)
	}
	return setupValueFull(f, v)
}

// setupValueFull: der ganze Wert – wer etwas freigibt, muss alles sehen können.
func setupValueFull(f setupField, v any) string {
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
		return x
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var lines []string
		for _, k := range keys {
			lines = append(lines, k+": "+setupValueFull(setupField{}, x[k]))
		}
		if len(lines) == 0 {
			return "–"
		}
		return strings.Join(lines, "\n")
	case float64:
		return fmt.Sprint(x)
	case []any:
		var lines []string
		if f.Items == nil {
			for _, e := range x {
				lines = append(lines, setupValueFull(setupField{}, e))
			}
			if len(lines) == 0 {
				return "–"
			}
			return strings.Join(lines, ", ")
		}
		for i, e := range x {
			m := setupMap(e)
			var parts []string
			for _, sf := range f.Items {
				if sf.Key == "id" {
					continue
				}
				if s := setupValueFull(sf, m[sf.Key]); s != "–" && s != "nein" {
					parts = append(parts, sf.Label+": "+s)
				}
			}
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, strings.Join(parts, " · ")))
		}
		if len(lines) == 0 {
			return "–"
		}
		return strings.Join(lines, "\n")
	}
	return fmt.Sprint(v)
}

// setupDiff: geänderte Felder; may = false lässt ein Feld samt Werten weg.
func setupDiff(a setupArea, before, after map[string]any, may func(field string) bool) []setupDiffLine {
	var out []setupDiffLine
	for _, f := range a.Fields {
		if f.ReadOnly || reflect.DeepEqual(before[f.Key], after[f.Key]) || !may(f.Key) {
			continue
		}
		old, neu := setupRedact(before[f.Key]), setupRedact(after[f.Key])
		if f.Merge {
			old, neu = setupMergeView(old, neu)
		}
		out = append(out, setupDiffLine{Label: f.Label, Old: setupValueText(f, old), New: setupValueText(f, neu)})
	}
	return out
}

// setupMergeView: bei Listen, in denen nicht Genanntes bleibt, nur das, was sich ändert.
func setupMergeView(before, after any) (old, neu []any) {
	b, _ := before.([]any)
	a, _ := after.([]any)
	byID := func(l []any) map[string]any {
		out := map[string]any{}
		for _, e := range l {
			if id := setupStr(setupMap(e), "id"); id != "" {
				out[id] = e
			}
		}
		return out
	}
	was, now := byID(b), byID(a)
	for _, e := range a {
		id := setupStr(setupMap(e), "id")
		o := was[id]
		if id != "" && o != nil && reflect.DeepEqual(o, e) {
			continue
		}
		neu = append(neu, e)
		if o != nil {
			old = append(old, o)
		}
	}
	// Entfernt (nur beim Zurücknehmen): steht vorher, aber nicht mehr nachher.
	if len(neu) == 0 {
		for _, e := range b {
			if now[setupStr(setupMap(e), "id")] == nil {
				old = append(old, e)
			}
		}
	}
	return old, neu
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
		if a.Visible != nil && !a.Visible(h, r, before, after) {
			continue
		}
		if a.Shown != nil {
			before, after = a.Shown(h, r, x.record, before), a.Shown(h, r, x.record, after)
		}
		x.v.AreaLabel, x.v.Lines = a.Label, setupDiff(a, before, after, func(k string) bool { return a.FieldCan == nil || a.FieldCan(h, r, k) })
		if a.FieldCan != nil && len(x.v.Lines) == 0 {
			continue
		}
		out = append(out, x.v)
	}
	return out, nil
}

// setupUndo nimmt eine Änderung zurück; nur, solange niemand danach etwas geändert hat. Prüfen,
// Zurückschreiben und Markieren stehen in einer Transaktion.
func (h *Handler) setupUndo(r *http.Request, changeID string) error {
	gone := uiError("Diese Änderung gibt es nicht mehr oder sie ist schon zurückgenommen.")
	var area, record string
	var created bool
	var rawBefore, rawAfter []byte
	err := h.db.QueryRow(r.Context(), `SELECT area, record_id, created, before, after FROM mcp_setup_changes
		WHERE id = $1::uuid AND undone_at IS NULL AND after IS NOT NULL AND created_at > now() - make_interval(days => $2)`,
		changeID, setupChangeKeep).Scan(&area, &record, &created, &rawBefore, &rawAfter)
	if err != nil {
		if isNoRows(err) {
			return gone
		}
		return err
	}
	a, ok := setupAreaByKey(area)
	if !ok || setupViewer(r) {
		return errKISetupDenied
	}
	before, after := map[string]any{}, map[string]any{}
	if err := json.Unmarshal(rawBefore, &before); err != nil {
		before = map[string]any{}
	}
	if err := json.Unmarshal(rawAfter, &after); err != nil {
		return err
	}
	lock := mcpWorkLock("setup:"+a.Key, record)
	lock.Lock()
	defer lock.Unlock()
	changed := map[string]any{}
	// Meldungen der Transaktion sind schon übersetzt (plain), eigene bleiben uiError.
	var shown error
	err = h.setupTx(r, a, record, true, func(ctx context.Context, tx pgx.Tx) error {
		fail := func(err error) error { shown = err; return err }
		// Rechte erst unter der Sperre prüfen: sie gelten für den Stand, der gleich geschrieben wird.
		if !a.Can(h, r, record) || (a.Visible != nil && !a.Visible(h, r, before, after)) {
			return fail(errKISetupDenied)
		}
		tag, err := tx.Exec(ctx, `UPDATE mcp_setup_changes SET undone_at = now(), undone_by = $2::uuid WHERE id = $1::uuid AND undone_at IS NULL`,
			changeID, getUser(r).ID)
		if err != nil {
			return fail(err)
		}
		if tag.RowsAffected() != 1 {
			return fail(gone)
		}
		cur, err := h.setupLoad(ctx, a, tx, record)
		if err != nil {
			if errors.Is(err, errKISetupNotFound) {
				return fail(uiError("Den Datensatz gibt es nicht mehr."))
			}
			return fail(err)
		}
		if diff := setupDiffKeys(a, cur, after); len(diff) > 0 {
			return fail(uiError("Nicht zurückgenommen – danach wurde etwas geändert: " + setupLabels(a, diff)))
		}
		if created {
			if err := a.Off(h, r, tx, record); err != nil {
				return fail(err)
			}
			return nil
		}
		for _, k := range setupDiffKeys(a, before, after) {
			if f, _ := a.field(k); !f.ReadOnly && !f.Propose && !f.CreateOnly {
				changed[k] = before[k]
			}
		}
		keys := make([]string, 0, len(changed))
		for k := range changed {
			keys = append(keys, k)
		}
		if err := h.setupFieldsAllowed(r, a, keys); err != nil {
			return fail(err)
		}
		if len(changed) > 0 {
			if _, err := a.Save(h, r.WithContext(context.WithValue(r.Context(), setupCtxUndo, true)), tx, record, cur, changed); err != nil {
				return fail(err)
			}
		}
		return nil
	})
	if shown != nil {
		return shown
	}
	if err != nil {
		return err
	}
	if !created {
		h.setupAfter(r, a, record, changed)
	} else {
		h.setupAfter(r, a, record, nil)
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
	OldFull, NewFull       string // nur gefüllt, wenn die Zeile oben gekürzt ist
	Allowed                bool // die Person darf dieses Feld übernehmen
	Hidden                 bool // ohne Recht am Feld: Werte nicht zeigen
}

// MCPSetupProposalData: Seite „KI-Vorschlag: Einrichten“.
type MCPSetupProposalData struct {
	BaseData
	P        *mcpProposalRow
	Area     string
	URL      string // Seite des Datensatzes
	Rows     []setupProposalRowView
	Pending  bool
	New      bool // Vorschlag legt etwas an
	Whole    bool // nur alles zusammen übernehmen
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
		if may && a.URL != nil && p.Setup.ID != "" {
			d.URL = a.URL(p.Setup.ID)
		}
		for _, c := range p.Setup.Changes {
			f, _ := a.field(c.Field)
			old, neu := c.Old, c.New
			if a.Shown != nil {
				old = a.Shown(h, r, p.Setup.ID, map[string]any{c.Field: c.Old})[c.Field]
				neu = a.Shown(h, r, p.Setup.ID, map[string]any{c.Field: c.New})[c.Field]
			}
			old, neu = setupRedact(old), setupRedact(neu)
			if f.Merge {
				old, neu = setupMergeView(old, neu)
			}
			allowed := may && (a.FieldCan == nil || a.FieldCan(h, r, c.Field))
			d.CanApply = d.CanApply || allowed
			row := setupProposalRowView{Field: c.Field, Label: f.Label, Allowed: allowed,
				Hidden: a.FieldCan != nil && !a.FieldCan(h, r, c.Field)}
			if !row.Hidden {
				row.Old, row.New = setupValueText(f, old), setupValueText(f, neu)
				if full := setupValueFull(f, old); full != row.Old {
					row.OldFull = full
				}
				if full := setupValueFull(f, neu); full != row.New {
					row.NewFull = full
				}
			}
			d.Rows = append(d.Rows, row)
		}
	}
	d.Pending = p.AppliedAt == nil
	// Ein neuer Eintrag entsteht nur als Ganzes.
	d.Whole = ok && p.Setup.ID == "" && !a.Singleton
	d.New = d.Whole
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
	create := p.Setup.ID == "" && !a.Singleton
	for _, c := range p.Setup.Changes {
		if chosen[c.Field] || create {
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
	newID := p.Setup.ID
	applied := map[string]any{}
	for _, c := range changes {
		applied[c.Field] = c.New
	}
	// Belegen, prüfen und alle Felder übernehmen in einer Transaktion: ganz oder gar nicht,
	// sonst bleibt der Vorschlag offen.
	status, msg := http.StatusBadRequest, ""
	err := h.setupTx(r, a, p.Setup.ID, !create, func(ctx context.Context, tx pgx.Tx) error {
		fail := func(code int, text string) error { status, msg = code, text; return errors.New(text) }
		// Recht am Datensatz erst unter der Sperre.
		var keys []string
		for _, c := range changes {
			keys = append(keys, c.Field)
		}
		if !a.Can(h, r, p.Setup.ID) {
			return fail(http.StatusForbidden, "Keine Berechtigung: dafür fehlt dir das Recht der Seite")
		}
		if err := h.setupFieldsAllowed(r, a, keys); err != nil {
			return fail(http.StatusForbidden, "Keine Berechtigung: "+err.Error())
		}
		tag, err := tx.Exec(ctx, `UPDATE mcp_proposals SET applied_at = now(), applied_by = $2::uuid
			WHERE id = $1::uuid AND applied_at IS NULL AND expires_at > now()`, p.ID, getUser(r).ID)
		if err != nil {
			return fail(http.StatusInternalServerError, h.errText(r, err))
		}
		if tag.RowsAffected() != 1 {
			return fail(http.StatusConflict, "Der Vorschlag ist inzwischen übernommen oder verworfen.")
		}
		var cur map[string]any
		if !create {
			var err error
			if cur, err = h.setupLoad(ctx, a, tx, p.Setup.ID); err != nil {
				return fail(http.StatusConflict, h.errText(r, err))
			}
			// Bei einem Datensatz zählt der ganze Stand (wer einen Plan einschaltet, schaltet ihn so
			// ein, wie er beim Vorschlag war); bei Einstellungen nur das Feld.
			if !a.Singleton && p.Setup.Stand != "" && setupStand(cur) != p.Setup.Stand {
				return fail(http.StatusConflict, "Nicht übernommen – inzwischen geändert. Bitte die KI einen neuen Vorschlag machen lassen.")
			}
			for _, c := range changes {
				if !reflect.DeepEqual(cur[c.Field], c.Old) {
					f, _ := a.field(c.Field)
					return fail(http.StatusConflict, "Nicht übernommen – inzwischen geändert: "+f.Label)
				}
			}
		}
		if a.Apply != nil {
			for _, c := range changes {
				if err := a.Apply(h, r, tx, p.Setup.ID, c.Field, c.New); err != nil {
					return fail(http.StatusBadRequest, h.errText(r, err))
				}
			}
			return nil
		}
		// Sonst wie beim Speichern der Seite, mit den Rechten der Person, die übernimmt.
		id, err := a.Save(h, r, tx, p.Setup.ID, cur, applied)
		if err != nil {
			return fail(http.StatusBadRequest, h.errText(r, err))
		}
		if id != "" {
			newID = id
		}
		return nil
	})
	if err != nil {
		if msg == "" {
			status, msg = http.StatusInternalServerError, err.Error()
		}
		h.renderSetupProposal(w, r, p, status, msg)
		return
	}
	h.setupAfter(r, a, newID, applied)
	componentLog("mcp").Info().Str("user", getUser(r).ID).Str("vorschlag", p.ID).Str("bereich", a.Key).Msg("einrichten: vorschlag übernommen")
	http.Redirect(w, r, "/ki-vorschlag/"+p.ID, http.StatusSeeOther)
}
