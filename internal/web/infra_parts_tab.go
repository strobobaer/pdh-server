package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Reiter „Ersatzteile“ am Anlagenstamm (0.82.315, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md,
// Paket 3 „An der Anlage“):
//
//   - Stücklisten, die an dieser Anlage hängen (part_boms.infrastructure_id, Migration 434). Bei einem Gebäude zusätzlich die
//     der Linien darunter – nicht tiefer (infraBomScope).
//   - „Bisher verwendete Teile“ als Vorschlag: die Teile, die über Vorgänge dieser Anlage gebucht wurden – aus denselben
//     Lagerbewegungen und mit derselben Sicht wie die Ersatzteil-Auswertung der Anlagen-Historie (infraStockMovesSQL:
//     Entnahme, Rückbuchung, Storno, Verbrauch; Reservierungen zählen nicht; jede Bewegung einmal). Summe und Einzelbuchungen.
//   - Bestätigung durch die verantwortliche Person oder den Bereichsadministrator der Anlage als „Originalteil“ oder
//     „Alternativartikel“ (infra_part_confirmations). Der Vorschlag bucht und ändert nichts.
//
// Sicht: Wer die Anlage sieht (infrastructure.view am Datensatz), sieht die Stücklisten (Name, Zahl der Positionen) und die
// Summen. Die Einzelbuchungen anderer Personen sieht nur, wer Lagerbewegungen an der Abteilung der Anlage ansehen darf
// (inventory.view am Datensatz „infrastructure“, wie die Seite Lagerbewegungen); die eigenen sieht jede Person.

const (
	infraPartsMovesMax = 500 // Einzelbuchungen je Aufruf (neueste zuerst)
	infraPartsSubMax   = 200 // Linien unter einem Gebäude
)

var infraPartKindLabel = map[string]string{"original": "Originalteil", "alternative": "Alternativartikel"}

// infraBomRow: eine Stückliste an der Anlage.
type infraBomRow struct {
	ID, Name, Dept, Via string
	Items, Free         int
	Link                bool // die Person darf die Stückliste ansehen (inventory.view an ihrer Abteilung)
}

// infraPartMove: eine Einzelbuchung.
type infraPartMove struct{ When, Who, Qty, Title, URL string }

// infraUsedPart: ein bisher verwendetes (oder bestätigtes) Teil der Anlage.
type infraUsedPart struct {
	PartID, Number, Name, Unit, QtyText, Last string
	Records                                   int
	Kind, KindLabel, By                       string // Bestätigung: original | alternative | ""
	Link                                      bool
	Moves                                     []infraPartMove
}

// infraPartsData: der Reiter.
type infraPartsData struct {
	Lang, ID   string
	Boms       []infraBomRow
	Parts      []infraUsedPart
	CanAttach  bool // inventory.bom und infrastructure.edit an der Anlage: Stücklisten-Seite zum Anhängen
	CanConfirm bool // verantwortliche Person oder Bereichsadministrator der Anlage
	Others     bool // die Einzelbuchungen anderer Personen stehen mit da
	Err        string
}

func (d infraPartsData) Language() string { return d.Lang }

// infraBomScope: die Anlagen, deren Stücklisten der Reiter zeigt: die Anlage selbst, bei einem Gebäude zusätzlich die
// Gebäude und Linien darunter (nicht tiefer: Anlagen und Geräte unter einer Linie bleiben weg). Anlagen im Bau, die die
// Person nicht sieht, fehlen. Wert = Name der Unteranlage ("" für die Anlage selbst).
func infraBomScope(flat []InfraNodeView, root string) map[string]string {
	byID := make(map[string]InfraNodeView, len(flat))
	kids := map[string][]InfraNodeView{}
	for _, n := range flat {
		byID[n.ID] = n
		kids[n.ParentID] = append(kids[n.ParentID], n)
	}
	out := map[string]string{root: ""}
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		if depth > 16 || byID[id].Type != "building" {
			return
		}
		for _, c := range kids[id] {
			if c.Locked || out[c.ID] != "" || len(out) > infraPartsSubMax {
				continue
			}
			if c.Type == "line" || c.Type == "building" {
				out[c.ID] = c.Name
				walk(c.ID, depth+1)
			}
		}
	}
	walk(root, 0)
	return out
}

// mayConfirmInfraPart: Originalteil/Alternativartikel bestätigen darf, wer die Anlage bearbeiten darf (infrastructure.edit am
// Datensatz) und für sie verantwortlich ist, oder deren Bereichsadministrator.
func (h *Handler) mayConfirmInfraPart(r *http.Request, id string) bool {
	u := getUser(r)
	if u == nil || u.IsSystemUser || h.db == nil || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
		return false
	}
	if h.isAreaAdmin(r, "infrastructure", id) {
		return true
	}
	resp := h.infraEffectiveResp(r.Context(), id)
	return resp.ID != "" && resp.ID == u.ID
}

// InfraPartsTab: GET /infrastructure/{id}/parts-tab – Fragment des Reiters „Ersatzteile“.
func (h *Handler) InfraPartsTab(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.hasPermRec(r, "infrastructure.view", "infrastructure", id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d := infraPartsData{Lang: h.requestLang(r), ID: id}
	d.CanAttach = h.hasPerm(r, permPartBom) && h.hasPermRec(r, "infrastructure.edit", "infrastructure", id)
	d.CanConfirm = h.mayConfirmInfraPart(r, id)
	d.Others = h.hasPermRec(r, "inventory.view", "infrastructure", id)
	fail := func(err error, what string) {
		componentLog("lager").Error().Err(err).Str("anlage", id).Msg("anlage ersatzteile: " + what)
		d.Err = tr(d.Lang, "Die Ersatzteile konnten nicht geladen werden. Bitte erneut versuchen.")
		d.Boms, d.Parts = nil, nil
		w.Header().Set("Cache-Control", "no-store")
		h.renderFragment(w, "infra-parts", d)
	}
	var err error
	if d.Boms, err = h.infraPartsBoms(r, id); err != nil {
		fail(err, "stücklisten")
		return
	}
	if d.Parts, err = h.infraPartsUsed(r, id, d.Others); err != nil {
		fail(err, "verwendete teile")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "infra-parts", d)
}

// infraPartsBoms: die aktiven Stücklisten der Anlage (und der Linien darunter).
func (h *Handler) infraPartsBoms(r *http.Request, id string) ([]infraBomRow, error) {
	scope := infraBomScope(infraFlat(h.infraTreeFor(r)), id)
	var sub []string
	for k := range scope {
		if k != id {
			sub = append(sub, k)
		}
	}
	if u := getUser(r); len(sub) > 0 { // Unteranlagen nur, wenn die Person sie sieht
		keep := false
		if check, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), "infrastructure", sub); ok {
			for _, s := range sub {
				if !check(s, "infrastructure.view") {
					delete(scope, s)
				}
			}
			keep = true
		}
		if !keep {
			for _, s := range sub {
				delete(scope, s)
			}
		}
	}
	ids := make([]string, 0, len(scope))
	for k := range scope {
		ids = append(ids, k)
	}
	rows, err := h.db.Query(r.Context(), `SELECT b.id::text, b.name, COALESCE(dp.name, ''), b.infrastructure_id::text,
			count(i.id), count(i.id) FILTER (WHERE i.part_id IS NULL)
		FROM part_boms b LEFT JOIN departments dp ON dp.id = b.department_id LEFT JOIN part_bom_items i ON i.bom_id = b.id
		WHERE b.active AND b.infrastructure_id = ANY($1::uuid[])
		GROUP BY b.id, dp.name ORDER BY (b.infrastructure_id <> $2::uuid), lower(b.name), b.id LIMIT `+"500", ids, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []infraBomRow
	for rows.Next() {
		var b infraBomRow
		var at string
		if err := rows.Scan(&b.ID, &b.Name, &b.Dept, &at, &b.Items, &b.Free); err != nil {
			return nil, err
		}
		b.Via = scope[at]
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	bomIDs := make([]string, len(out))
	for i, b := range out {
		bomIDs[i] = b.ID
	}
	check := h.bomCheck(r, bomIDs)
	for i := range out {
		out[i].Link = check(out[i].ID, "inventory.view")
	}
	return out, nil
}

// infraPartsUsed: die bisher verwendeten Teile der Anlage (nur die Anlage selbst, ohne Unteranlagen) mit Summe, die
// Bestätigungen und – für die Einzelbuchungen – die Zeilen, die die Person sehen darf (eigene immer, fremde mit others).
func (h *Handler) infraPartsUsed(r *http.Request, id string, others bool) ([]infraUsedPart, error) {
	ctx := r.Context()
	sight := h.infraHistorySightOf(r, id)
	if sight.err != nil {
		return nil, sight.err
	}
	uid := ""
	if u := getUser(r); u != nil {
		uid = u.ID
	}
	base := append([]any{id, false, "", nil, nil}, sight.scopeArgs()...)
	with := `WITH RECURSIVE` + infraScopeCTE + `,` + infraHistoryTreeCTE(7) + `,` + infraStockMovesSQL(sight.scope, 6)
	filter := ` AND ($3::text = '' OR true) AND ($4::date IS NULL OR mv.created_at >= $4::date) AND ($5::date IS NULL OR mv.created_at < $5::date + 1)` +
		infraHistoryPartsHide(sight.allowed)

	rows, err := ctxQuery(h, ctx, with+`
		SELECT sp.id::text, sp.part_number, sp.name, sp.unit, SUM(mv.net_qty)::float8, COUNT(DISTINCT mv.record_id), MAX(mv.created_at)
		FROM moves mv JOIN spare_parts sp ON sp.id = mv.part_id
		WHERE TRUE`+filter+`
		GROUP BY sp.id, sp.part_number, sp.name, sp.unit
		HAVING SUM(mv.net_qty) <> 0
		ORDER BY SUM(mv.net_qty) DESC, sp.part_number, sp.id LIMIT 500`, base...)
	if err != nil {
		return nil, err
	}
	var out []infraUsedPart
	index := map[string]int{}
	for rows.Next() {
		var p infraUsedPart
		var qty float64
		var last time.Time
		if err := rows.Scan(&p.PartID, &p.Number, &p.Name, &p.Unit, &qty, &p.Records, &last); err != nil {
			rows.Close()
			return nil, err
		}
		p.QtyText, p.Last = formatQty(qty), last.In(workLocation).Format("02.01.2006")
		index[p.PartID] = len(out)
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Einzelbuchungen: eigene immer, die anderer nur mit dem Recht für Lagerbewegungen an der Anlage
	mrows, err := ctxQuery(h, ctx, with+`
		SELECT mv.part_id::text, mv.created_at, COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), 'System'),
		       mv.net_qty::float8, mv.parent_title, COALESCE(mv.kinds[1], ''), COALESCE(mv.record_id::text, '')
		FROM moves mv LEFT JOIN users u ON u.id = mv.created_by
		WHERE mv.net_qty <> 0 AND ($10::bool OR mv.created_by = NULLIF($11::text, '')::uuid)`+filter+`
		ORDER BY mv.created_at DESC, mv.id LIMIT `+"500", append(base, others, uid)...)
	if err != nil {
		return nil, err
	}
	for mrows.Next() {
		var part, who, title, kind, rec string
		var at time.Time
		var q float64
		if err := mrows.Scan(&part, &at, &who, &q, &title, &kind, &rec); err != nil {
			mrows.Close()
			return nil, err
		}
		i, ok := index[part]
		if !ok || len(out[i].Moves) >= 50 {
			continue
		}
		m := infraPartMove{When: at.In(workLocation).Format("02.01.2006 15:04"), Who: who, Qty: formatQty(q), Title: title}
		if ref, ok := infraCommentRefTypes[kind]; ok && bareUUIDRe.MatchString(rec) {
			m.URL = ref.URLPrefix + rec
		}
		out[i].Moves = append(out[i].Moves, m)
	}
	mrows.Close()
	if err := mrows.Err(); err != nil {
		return nil, err
	}

	// Bestätigungen (auch für Teile, die bisher nicht gebucht wurden)
	crows, err := ctxQuery(h, ctx, `SELECT sp.id::text, sp.part_number, sp.name, sp.unit, c.kind,
			COALESCE(NULLIF(TRIM(COALESCE(u.first_name, '') || ' ' || COALESCE(u.last_name, '')), ''), '')
		FROM infra_part_confirmations c JOIN spare_parts sp ON sp.id = c.part_id LEFT JOIN users u ON u.id = c.confirmed_by
		WHERE c.infrastructure_id = $1::uuid ORDER BY sp.part_number, sp.id`, id)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var p infraUsedPart
		if err := crows.Scan(&p.PartID, &p.Number, &p.Name, &p.Unit, &p.Kind, &p.By); err != nil {
			crows.Close()
			return nil, err
		}
		p.KindLabel = infraPartKindLabel[p.Kind]
		if i, ok := index[p.PartID]; ok {
			out[i].Kind, out[i].KindLabel, out[i].By = p.Kind, p.KindLabel, p.By
			continue
		}
		index[p.PartID] = len(out)
		out = append(out, p)
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return nil, err
	}

	if u := getUser(r); u != nil && len(out) > 0 {
		ids := make([]string, len(out))
		for i, p := range out {
			ids[i] = p.PartID
		}
		if check, ok := h.recordPermBatch(ctx, u.ID, string(u.Role), "part", ids); ok {
			for i := range out {
				out[i].Link = check(out[i].PartID, "inventory.view")
			}
		}
	}
	slices.SortStableFunc(out, func(a, b infraUsedPart) int { // bestätigte zuerst, sonst die Reihenfolge der Abfrage
		return infraPartRank(a.Kind) - infraPartRank(b.Kind)
	})
	return out, nil
}

func infraPartRank(kind string) int {
	switch kind {
	case "original":
		return 0
	case "alternative":
		return 1
	}
	return 2
}

// ctxQuery: h.db.Query mit dem Fehlertext „unbekannte Datenbank“ statt eines Absturzes ohne Datenbank.
func ctxQuery(h *Handler, ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	return h.db.Query(ctx, sql, args...)
}

// InfraPartConfirmWeb: POST /infrastructure/{id}/parts-confirm – ein Teil als Originalteil oder Alternativartikel der
// Anlage bestätigen (kind = original | alternative) oder die Bestätigung zurücknehmen (kind = clear). Das Recht
// infrastructure.edit prüft die Rechte-Regel (gateRules); hier kommt „verantwortlich oder Bereichsadministrator“ dazu.
func (h *Handler) InfraPartConfirmWeb(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	if foreignSite(r) || !bareUUIDRe.MatchString(id) || !h.mayConfirmInfraPart(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	back := "/infrastructure/" + url.PathEscape(id) + "?tab=parts"
	if err := r.ParseForm(); err != nil {
		infraRedirect(w, r, back, "Die Eingabe konnte nicht gelesen werden. Bitte noch einmal versuchen.", nil)
		return
	}
	part, kind := strings.ToLower(strings.TrimSpace(r.PostFormValue("part_id"))), strings.TrimSpace(r.PostFormValue("kind"))
	if !bareUUIDRe.MatchString(part) || (kind != "original" && kind != "alternative" && kind != "clear") {
		infraRedirect(w, r, back, "Bitte ein Teil und die Art der Bestätigung wählen.", nil)
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	var label, old string
	var one int
	if err = tx.QueryRow(ctx, `SELECT 1 FROM infrastructure WHERE id = $1::uuid FOR KEY SHARE`, id).Scan(&one); errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	err = tx.QueryRow(ctx, `SELECT sp.part_number || ' · ' || sp.name, COALESCE((SELECT kind FROM infra_part_confirmations
			WHERE infrastructure_id = $1::uuid AND part_id = sp.id), '') FROM spare_parts sp WHERE sp.id = $2::uuid`, id, part).Scan(&label, &old)
	if errors.Is(err, pgx.ErrNoRows) {
		infraRedirect(w, r, back, "Dieses Teil gibt es nicht.", nil)
		return
	} else if err != nil {
		infraRedirect(w, r, back, "", err)
		return
	}
	uid := getUser(r).ID
	msg := "Die Bestätigung ist zurückgenommen."
	if kind == "clear" {
		_, err = tx.Exec(ctx, `DELETE FROM infra_part_confirmations WHERE infrastructure_id = $1::uuid AND part_id = $2::uuid`, id, part)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO infra_part_confirmations (infrastructure_id, part_id, kind, confirmed_by) VALUES ($1::uuid, $2::uuid, $3, $4::uuid)
			ON CONFLICT (infrastructure_id, part_id) DO UPDATE SET kind = EXCLUDED.kind, confirmed_by = EXCLUDED.confirmed_by, confirmed_at = NOW()`,
			id, part, kind, uid)
		msg = "Das Teil ist als " + infraPartKindLabel[kind] + " bestätigt."
	}
	if err == nil && old != kindOrEmpty(kind) {
		err = historyTx(ctx, tx, "infrastructure", id, "update", "Ersatzteil", infraPartKindLabel[old], infraPartKindLabel[kindOrEmpty(kind)], msg+" "+label, uid)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Str("anlage", id).Msg("anlage ersatzteile: bestätigen")
		infraRedirect(w, r, back, "", err)
		return
	}
	infraRedirect(w, r, back, msg, nil)
}

func kindOrEmpty(kind string) string {
	if kind == "clear" {
		return ""
	}
	return kind
}

// bomInfraChangeOK: darf die Person die Stückliste von der Anlage from an die Anlage to hängen (beide "" = keine)? Verlangt
// infrastructure.edit am Datensatz jeder beteiligten Anlage; eine unbekannte oder für die Person gesperrte Anlage (im Bau)
// wird abgelehnt. Leer = in Ordnung, sonst der Fehlertext.
func (h *Handler) bomInfraChangeOK(r *http.Request, from, to string) string {
	sight := h.constructionSight(r)
	for _, id := range []string{from, to} {
		if id == "" {
			continue
		}
		if sight.Locked(id) || !h.hasPermRec(r, "infrastructure.edit", "infrastructure", id) {
			return "Dafür fehlt dir das Recht an dieser Anlage (Infrastruktur bearbeiten)."
		}
	}
	if to != "" {
		var ok bool
		if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM infrastructure WHERE id = $1::uuid)`, to).Scan(&ok); err != nil || !ok {
			return "Diese Anlage gibt es nicht."
		}
	}
	return ""
}

// bomInfraHistory: Vermerk im Änderungsverlauf der Anlage(n), wenn eine Stückliste angehängt oder gelöst wird.
func (h *Handler) bomInfraHistory(ctx context.Context, tx pgx.Tx, uid, bomName, from, to string) error {
	if from != "" {
		if err := historyTx(ctx, tx, "infrastructure", from, "update", "Stückliste", bomName, "", "Stückliste „"+bomName+"“ gelöst", uid); err != nil {
			return err
		}
	}
	if to != "" {
		return historyTx(ctx, tx, "infrastructure", to, "update", "Stückliste", "", bomName, "Stückliste „"+bomName+"“ angehängt", uid)
	}
	return nil
}

// bomInfraOptions: die Anlagen, an die die Person die Stückliste hängen darf (infrastructure.edit am Datensatz, nicht
// gesperrt), mit Pfad; die jetzige Anlage der Stückliste bleibt immer in der Liste.
func (h *Handler) bomInfraOptions(r *http.Request, cur *bomView) []partnerOption {
	flat := infraFlat(h.infraTreeFor(r))
	ids := make([]string, 0, len(flat))
	for _, n := range flat {
		if !n.Locked {
			ids = append(ids, n.ID)
		}
	}
	var out []partnerOption
	if u := getUser(r); u != nil && h.hasPerm(r, "infrastructure.edit") {
		if check, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), "infrastructure", ids); ok {
			for _, n := range flat {
				if n.Locked || !check(n.ID, "infrastructure.edit") || len(out) >= 1500 {
					continue
				}
				label := n.Path
				if label == "" {
					label = n.Name
				}
				out = append(out, partnerOption{Value: n.ID, Label: label})
			}
		}
	}
	if cur.InfraID != "" && !slices.ContainsFunc(out, func(o partnerOption) bool { return o.Value == cur.InfraID }) {
		label := cur.InfraPath
		if label == "" {
			label = cur.InfraID
		}
		out = append(out, partnerOption{Value: cur.InfraID, Label: label})
	}
	slices.SortFunc(out, func(a, b partnerOption) int { return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)) })
	return out
}
