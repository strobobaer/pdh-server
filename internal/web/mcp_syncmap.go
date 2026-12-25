package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/extsync"
)

// KI-Vorschlag für Unteranlagen und Zuordnungsliste (0.82.105, Entwurf
// docs/superpowers/specs/2026-12-04-ki-zuordnung-design.md): sync_map_propose speichert,
// welche Nummern eines Abgleich-Profils künftig auf welche Anlage, Kategorie oder welchen
// Grund zeigen und welche Anlagen dafür fehlen (mcp_proposals, kind 'sync_map'). Am
// Abgleich und an den Anlagen ändert es nichts. Angelegt und geändert wird erst, wenn eine
// Person den Vorschlag auf /ki-vorschlag/{id} übernimmt (mcp_syncmap_page.go).

const (
	mcpProposalSyncMap = "sync_map"

	syncPropMaxEntries = 500
	syncPropMaxAssets  = 100
	syncPropMaxLevels  = 3 // neue Ebenen untereinander
	syncPropMaxReason  = 500
)

// syncMapProposal: Inhalt eines Vorschlags (mcp_proposals.payload).
type syncMapProposal struct {
	ProfileID   string             `json:"profile_id"`
	ProfileName string             `json:"profile_name"`
	Reason      string             `json:"reason,omitempty"`
	Template    string             `json:"template,omitempty"` // Name der Vorlage (template_id)
	Assets      []syncPropAsset    `json:"assets,omitempty"`   // Elternknoten vor ihren Unteranlagen
	Entries     []syncPropEntry    `json:"entries"`
	Unchanged   int                `json:"unchanged,omitempty"`
	Result      *syncMapPropResult `json:"result,omitempty"` // nach dem Übernehmen
}

// syncPropAsset: eine neue Anlage unter einer vorhandenen (Parent) oder unter einer neuen
// (ParentNew: deren Platz in der Liste, ab 1).
type syncPropAsset struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Parent    string `json:"parent,omitempty"`
	ParentNew int    `json:"parent_new,omitempty"`
}

// syncPropEntry: eine Nummer zeigt künftig auf Target oder auf die neue Anlage Asset (Platz
// in der Liste, ab 1). Old: Ziel beim Vorschlagen ("" = nicht zugeordnet).
type syncPropEntry struct {
	Kind       string `json:"kind"`
	ForeignKey string `json:"foreign_key"`
	Old        string `json:"old,omitempty"`
	Target     string `json:"target,omitempty"`
	Asset      int    `json:"asset,omitempty"`
}

// syncMapPropResult: was beim Übernehmen geschehen ist (Nachweis).
type syncMapPropResult struct {
	Assets  []syncPropDoneAsset `json:"assets,omitempty"`
	Entries []syncPropDoneEntry `json:"entries,omitempty"`
	Dropped int                 `json:"dropped,omitempty"` // Nummern ohne ihre abgewählte neue Anlage
}

type syncPropDoneAsset struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type syncPropDoneEntry struct {
	Kind       string `json:"kind"`
	ForeignKey string `json:"foreign_key"`
	Old        string `json:"old,omitempty"`
	Target     string `json:"target"`
}

func init() {
	types := make([]any, 0, len(infraTypes))
	for _, t := range infraTypes {
		types = append(types, t.Key)
	}
	kinds := make([]any, 0, len(extsync.MapKinds))
	for _, k := range extsync.MapKinds {
		kinds = append(kinds, k)
	}
	mcpRegister(mcpTool{Name: "sync_map_propose", Write: true, Needs: mcpSyncCanEdit,
		Description: "Einträge der Zuordnungslisten eines Abgleich-Profils ändern und fehlende Unteranlagen anlegen – als VORSCHLAG: ändert nichts am Abgleich und an den Anlagen, " +
			"sondern speichert den Vorschlag und liefert einen Link (7 Tage gültig). Eine Person sieht dort alle neuen Anlagen und geänderten Nummern (bisher → neu), kann Zeilen abwählen und übernimmt alles zusammen. " +
			"Geht auch bei einem scharfen Profil; nach dem Übernehmen ist es wieder ein Entwurf und muss neu getestet werden. Nur Nummern nennen, die sich ändern sollen; alle anderen bleiben. " +
			"Bei einem Fehler wird nichts gespeichert, die Antwort nennt alle betroffenen Einträge.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"profile_id": mcpSyncIDProp,
			"reason":     map[string]any{"type": "string", "maxLength": syncPropMaxReason, "description": "Kurze Begründung für die Person, die bestätigt"},
			"entries": map[string]any{"type": "array", "maxItems": syncPropMaxEntries, "items": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"kind":        map[string]any{"type": "string", "enum": kinds, "description": "Liste: asset = Anlage, asset_part = Anlagenteil, category = Kategorie, downtime_reason = Stillstandsgrund, setup_reason = Rüstgrund"},
				"foreign_key": map[string]any{"type": "string", "description": "Nummer (oder Text) im Fremdsystem"},
				"target":      map[string]any{"type": "string", "description": "Ganzer Pfad der Anlage mit „ › “ („Werk › Halle 1 › Presse 3“) bzw. genauer Name der Kategorie oder des Grundes"},
				"create_type": map[string]any{"type": "string", "enum": types, "description": "Nur asset und asset_part: Typ, falls es die Anlage noch nicht gibt – sie wird dann beim Übernehmen angelegt. Der Elternpfad muss vorhanden sein oder in einem anderen Eintrag selbst mit create_type stehen (höchstens drei neue Ebenen)"},
			}, "required": []any{"kind", "foreign_key", "target"}}},
			"template_id": map[string]any{"type": "string", "description": "Statt entries: die Liste aus einer gespeicherten Abgleich-Vorlage nehmen (sync_template_list). Fehlende Anlagen darin sind Fehler."},
		}, "required": []any{"profile_id"}},
		Run: (*Handler).mcpSyncMapPropose})
}

// ── Anlagenbaum und Kataloge ────────────────────────────────

// syncMapReader: Datenbank oder Transaktion.
type syncMapReader interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// syncAssetNode: eine Anlage samt Rechten der Person. Live: aktiv und nicht ausgeblendet.
type syncAssetNode struct {
	ID, ParentID, Name, Path, Type string
	Live, View, Edit               bool
}

// syncAssetTree: alle Anlagen mit Pfad; kids und paths nur mit aktiven, nicht
// ausgeblendeten Anlagen.
type syncAssetTree struct {
	nodes map[string]*syncAssetNode
	kids  map[string][]*syncAssetNode
	paths map[string][]*syncAssetNode
	// editGone: darf die Person eine Zuordnung auf eine Anlage ändern, die es nicht mehr
	// gibt (wie syncMayEditAsset: Recht in irgendeiner Abteilung)?
	editGone bool
}

// syncPathSegs: Pfad in seine Abschnitte („Werk › Halle 1“), Leerzeichen bereinigt.
func syncPathSegs(path string) []string {
	segs := strings.Split(path, "›")
	for i, s := range segs {
		segs[i] = strings.Join(strings.Fields(s), " ")
	}
	return segs
}

// syncPathKey: Vergleichsform eines Pfades (ohne Groß/Klein).
func syncPathKey(segs []string) string { return strings.ToLower(strings.Join(segs, "\x1f")) }

// syncLoadAssets liest den Anlagenbaum mit den Rechten der Person – „sehen“ und
// „bearbeiten“ je Abteilung wie syncMayViewAsset und syncMayEditAsset, aber in einer
// Abfrage. Ein Fehler beim Lesen heißt nie „erlaubt“.
func (h *Handler) syncLoadAssets(ctx context.Context, q syncMapReader, r *http.Request) (*syncAssetTree, error) {
	right := func(perm string) func(id, dept string) bool {
		if h.assetGuardHook != nil { // nur Tests: Prüfung je Anlage
			return func(id, _ string) bool { return h.assetGuardHook(r, perm, id) }
		}
		if h.hasPermHook != nil || h.rbac == nil { // nur Tests: kein Rechtedienst für Abteilungen
			ok := h.hasPermHook == nil || h.hasPermHook(r, perm)
			return func(string, string) bool { return ok }
		}
		any, byDept := h.hasPerm(r, perm), map[string]bool{}
		return func(_, dept string) bool {
			if !any {
				return false
			}
			ok, seen := byDept[dept]
			if !seen {
				var depts []string
				if dept != "" {
					depts = []string{dept}
				}
				ok = h.hasPermIn(r, perm, depts)
				byDept[dept] = ok
			}
			return ok
		}
	}
	view, edit := right("infrastructure.view"), right("infrastructure.edit")
	cs := h.constructionSight(r) // Anlagen im Bau nur für Beteiligte
	rows, err := q.Query(ctx, `SELECT i.id::text, COALESCE(i.parent_id::text, ''), i.name, i.type::text, i.active AND i.hidden_at IS NULL, COALESCE(d.department_id::text, '')
		FROM infrastructure i LEFT JOIN infrastructure_department d ON d.infrastructure_id = i.id ORDER BY i.name, i.id`)
	if err != nil {
		return nil, fmt.Errorf("anlagen laden: %w", err)
	}
	defer rows.Close()
	t := &syncAssetTree{nodes: map[string]*syncAssetNode{}, kids: map[string][]*syncAssetNode{}, paths: map[string][]*syncAssetNode{}, editGone: edit("", "")}
	var order []*syncAssetNode
	for rows.Next() {
		n := &syncAssetNode{}
		var dept string
		if err := rows.Scan(&n.ID, &n.ParentID, &n.Name, &n.Type, &n.Live, &dept); err != nil {
			return nil, fmt.Errorf("anlagen laden: %w", err)
		}
		n.Edit = !cs.Locked(n.ID) && edit(n.ID, dept)
		n.View = !cs.Locked(n.ID) && (n.Edit || view(n.ID, dept))
		t.nodes[n.ID] = n
		order = append(order, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("anlagen laden: %w", err)
	}
	for _, n := range order {
		path := n.Name
		for p, depth := t.nodes[n.ParentID], 0; p != nil && depth < 50; p, depth = t.nodes[p.ParentID], depth+1 {
			path = p.Name + " › " + path
		}
		n.Path = path
		if n.Live {
			t.kids[n.ParentID] = append(t.kids[n.ParentID], n)
			k := syncPathKey(syncPathSegs(path))
			t.paths[k] = append(t.paths[k], n)
		}
	}
	return t, nil
}

// child: Unteranlagen mit diesem Namen (ohne Groß/Klein).
func (t *syncAssetTree) child(parentID, name string) []*syncAssetNode {
	var out []*syncAssetNode
	for _, n := range t.kids[parentID] {
		if syncMapNorm(n.Name) == syncMapNorm(name) {
			out = append(out, n)
		}
	}
	return out
}

// visible: die Anlagen, die die Person sehen darf.
func (t *syncAssetTree) visible(list []*syncAssetNode) []*syncAssetNode {
	var out []*syncAssetNode
	for _, n := range list {
		if n.View {
			out = append(out, n)
		}
	}
	return out
}

// syncCatalogSQL: wählbare Einträge je Katalog (auch Auswahl im Schritt „Zuordnungen“).
var syncCatalogSQL = map[string]string{
	extsync.KindCategory:       `SELECT id::text, name FROM categories WHERE active ORDER BY sort_order, lower(name) LIMIT 2000`,
	extsync.KindDowntimeReason: `SELECT id::text, name FROM downtime_reasons WHERE active ORDER BY sort, lower(name) LIMIT 500`,
	// Rüstgrund: nur Gründe der Rüstzeit (Ordnung & Sauberkeit hat ihren eigenen Grund).
	extsync.KindSetupReason: `SELECT id::text, name FROM setup_reasons WHERE active AND grp = 'setup' ORDER BY sort, lower(name) LIMIT 500`,
}

// syncCatalogNames: Namen aller Einträge der Kataloge, auch abgeschalteter („bisher“).
const syncCatalogNames = `SELECT id::text, name FROM categories UNION ALL SELECT id::text, name FROM downtime_reasons UNION ALL SELECT id::text, name FROM setup_reasons`

// syncLoadOptions: Kennung und Name aus einer Abfrage, mit Fehler.
func syncLoadOptions(ctx context.Context, q syncMapReader, sql string) ([]syncOption, error) {
	rows, err := q.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("katalog laden: %w", err)
	}
	defer rows.Close()
	var out []syncOption
	for rows.Next() {
		var o syncOption
		if err := rows.Scan(&o.Value, &o.Label); err != nil {
			return nil, fmt.Errorf("katalog laden: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ── Vorschlagen ─────────────────────────────────────────────

// syncPropInput: ein Eintrag der Eingabe.
type syncPropInput struct {
	Kind       string `json:"kind"`
	ForeignKey any    `json:"foreign_key"` // Text oder Zahl
	Target     string `json:"target"`
	CreateType string `json:"create_type"`
}

func (in syncPropInput) key() string {
	switch v := in.ForeignKey.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	}
	return ""
}

func syncPropInputs(raw json.RawMessage) ([]syncPropInput, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	var out []syncPropInput
	if err := dec.Decode(&out); err != nil {
		return nil, errors.New("entries muss eine Liste aus {kind, foreign_key, target, create_type} sein (andere Angaben gibt es nicht)")
	}
	return out, nil
}

func (h *Handler) mcpSyncMapPropose(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	ctx := r.Context()
	p, err := h.mcpSyncLoad(r, a.Str("profile_id"), permSyncEdit)
	if err != nil {
		return "", err
	}
	if p.SourceTable == "" {
		return "", errors.New("Das Profil hat noch keine Quelle – bitte zuerst im Schritt Quelle eine Tabelle wählen")
	}
	prop := syncMapProposal{ProfileID: p.ID, ProfileName: p.Name, Reason: strings.Join(strings.Fields(a.Str("reason")), " ")}
	if utf8.RuneCountInString(prop.Reason) > syncPropMaxReason {
		return "", fmt.Errorf("reason ist zu lang – höchstens %d Zeichen", syncPropMaxReason)
	}
	var in []syncPropInput
	tid := a.Str("template_id")
	switch {
	case tid != "" && a.Has("entries"):
		return "", errors.New("Bitte entweder entries oder template_id angeben, nicht beides")
	case tid != "":
		t, err := h.syncTemplateByID(ctx, r, tid)
		if err != nil {
			return "", err
		}
		if err := h.syncTemplateDeptForProfile(r, t, mcpSyncDeptOf(p)); err != nil {
			return "", err
		}
		prop.Template = t.Name
		for _, e := range t.Payload.MapEntries {
			if e.Target != "" { // nur bekannte, nicht zugeordnete Nummer: nichts zu tun
				in = append(in, syncPropInput{Kind: e.Kind, ForeignKey: e.ForeignKey, Target: e.Target})
			}
		}
	case a.Has("entries"):
		// aus dem Original lesen: lange Nummern verlören als Gleitkommazahl Stellen
		var args struct {
			Entries json.RawMessage `json:"entries"`
		}
		_ = json.Unmarshal(raw, &args)
		if in, err = syncPropInputs(args.Entries); err != nil {
			return "", err
		}
	}
	if len(in) == 0 {
		return "", errors.New("Keine Einträge angegeben – entries oder template_id mit zugeordneten Nummern")
	}
	if tid == "" && len(in) > syncPropMaxEntries {
		return "", fmt.Errorf("zu viele Einträge – höchstens %d je Vorschlag", syncPropMaxEntries)
	}

	tree, err := h.syncLoadAssets(ctx, h.db, r)
	if err != nil {
		return "", err
	}
	catalogs := map[string][]syncOption{}
	for kind, sql := range syncCatalogSQL {
		if catalogs[kind], err = syncLoadOptions(ctx, h.db, sql); err != nil {
			return "", err
		}
	}
	stored := map[[2]string]string{}
	entries, err := h.syncStore().ListMapEntries(ctx, p.ID, "")
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.Mapped() {
			stored[[2]string{e.Kind, e.ForeignKey}] = *e.TargetID
		}
	}
	if problems := prop.fill(in, tree, catalogs, stored); len(problems) > 0 {
		msg := fmt.Sprintf("Nichts gespeichert – %d von %d Einträgen passen nicht.", len(problems), len(in))
		if tid != "" && !h.hasPerm(r, permMCPReadExternal) {
			// Nummern und Ziele der Vorlage sind Daten des Fremdsystems.
			return "", errors.New(msg + " Welche das sind, steht nur mit dem Recht „Fremddatenbanken lesen“ hier.")
		}
		return "", &mcpDetailError{msg: msg, detail: truncateUTF8(strings.Join(problems, "\n"), 60<<10)}
	}
	switch {
	case len(prop.Entries) > syncPropMaxEntries:
		return "", fmt.Errorf("zu viele Änderungen (%d) – höchstens %d je Vorschlag", len(prop.Entries), syncPropMaxEntries)
	case len(prop.Assets) > syncPropMaxAssets:
		return "", fmt.Errorf("zu viele neue Anlagen (%d) – höchstens %d je Vorschlag", len(prop.Assets), syncPropMaxAssets)
	case len(prop.Entries) == 0:
		return mcpSyncJSON(map[string]any{"unchanged": prop.Unchanged, "note": "Keine Änderungen – alle genannten Nummern sind schon so zugeordnet. Es gibt keinen Vorschlag."})
	}
	payload, err := json.Marshal(prop)
	if err != nil {
		return "", err
	}
	summary := fmt.Sprintf("Abgleich „%s“: %s, %s", p.Name, syncCountAssets(len(prop.Assets)), syncCountNumbers(len(prop.Entries)))
	var id string
	if err := h.db.QueryRow(ctx, `INSERT INTO mcp_proposals (kind, user_id, payload, summary, link_ref)
		VALUES ($1, $2::uuid, $3, $4, $5) RETURNING id::text`,
		mcpProposalSyncMap, nullID(getUser(r).ID), payload, summary, syncRef+":"+p.ID).Scan(&id); err != nil {
		return "", err
	}
	mcpAddRef(r, "mcp_proposal:"+id)
	state, _ := syncStateLabel(p.State)
	return mcpSyncJSON(map[string]any{"proposal_id": id, "link": h.publicBaseURL(r) + "/ki-vorschlag/" + id, "valid_days": 7,
		"new_assets": len(prop.Assets), "changed_numbers": len(prop.Entries), "unchanged": prop.Unchanged, "profile_state": state,
		"note": "Nur ein Vorschlag – noch ist nichts geändert. Eine Person mit „Abgleich einrichten“ am Profil (für Anlagen zusätzlich „Infrastruktur bearbeiten“) öffnet ihn (Link oder im PDH Verwaltung → KI-Vorschläge) und übernimmt ihn. Danach ist das Profil wieder ein Entwurf und muss neu getestet werden."})
}

func syncCountAssets(n int) string {
	if n == 1 {
		return "1 neue Anlage"
	}
	return fmt.Sprintf("%d neue Anlagen", n)
}

func syncCountNumbers(n int) string {
	if n == 1 {
		return "1 Nummer"
	}
	return fmt.Sprintf("%d Nummern", n)
}

// fill löst die Einträge auf: vorhandene Anlagen nach Pfad (nur solche, die die Person sehen
// darf), Kataloge nach Name, der Rest mit create_type wird eine neue Anlage. Rückgabe: je
// Eintrag, der nicht passt, ein Satz.
func (p *syncMapProposal) fill(in []syncPropInput, tree *syncAssetTree, catalogs map[string][]syncOption, stored map[[2]string]string) []string {
	var problems []string
	bad := make([]bool, len(in))
	fail := func(i int, format string, args ...any) {
		if bad[i] {
			return
		}
		bad[i] = true
		problems = append(problems, fmt.Sprintf("Eintrag %d (%s, Nummer „%s“ → „%s“): ", i+1, extsync.MapKindLabel(in[i].Kind),
			truncateUTF8(in[i].key(), 120), truncateUTF8(in[i].Target, 400))+fmt.Sprintf(format, args...))
	}

	// 1. Form, doppelte Nummern, vorhandene Ziele
	target := make([]string, len(in)) // Kennung des vorhandenen Ziels
	newKey := make([]string, len(in)) // Pfad einer neuen Anlage
	type created struct {
		segs  []string
		typ   string
		first int // erster Eintrag mit create_type
		place int // Platz in p.Assets, ab 1
	}
	news := map[string]*created{}
	seen := map[[2]string]int{}
	for i, e := range in {
		key := e.key()
		in[i].Target = strings.TrimSpace(e.Target)
		known := false
		for _, k := range extsync.MapKinds {
			known = known || k == e.Kind
		}
		switch {
		case !known:
			fail(i, "unbekannte Liste „%s“ – möglich: %s", truncateUTF8(e.Kind, 40), strings.Join(extsync.MapKinds, ", "))
			continue
		case key == "":
			fail(i, "foreign_key fehlt")
			continue
		case utf8.RuneCountInString(key) > extsync.TemplateMaxValueLen:
			fail(i, "foreign_key ist zu lang")
			continue
		case in[i].Target == "":
			fail(i, "target fehlt")
			continue
		}
		if first, dup := seen[[2]string{e.Kind, key}]; dup {
			fail(i, "die Nummer steht schon in Eintrag %d", first+1)
			continue
		}
		seen[[2]string{e.Kind, key}] = i
		if !syncMapIsAsset(e.Kind) {
			if e.CreateType != "" {
				fail(i, "create_type gibt es nur bei asset und asset_part")
				continue
			}
			var hits []string
			for _, o := range catalogs[e.Kind] {
				if syncMapNorm(o.Label) == syncMapNorm(in[i].Target) {
					hits = append(hits, o.Value)
				}
			}
			switch len(hits) {
			case 0:
				fail(i, "den Eintrag gibt es im PDH nicht – bitte den genauen Namen angeben")
			case 1:
				target[i] = hits[0]
			default:
				fail(i, "den Namen gibt es im PDH mehrfach")
			}
			continue
		}
		if _, ok := infraTypeOf(e.CreateType); e.CreateType != "" && !ok {
			var keys []string
			for _, t := range infraTypes {
				keys = append(keys, t.Key)
			}
			fail(i, "unbekannter create_type „%s“ – möglich: %s", truncateUTF8(e.CreateType, 40), strings.Join(keys, ", "))
			continue
		}
		segs := syncPathSegs(in[i].Target)
		empty := false
		for _, s := range segs {
			empty = empty || s == ""
		}
		if empty {
			fail(i, "der Pfad hat einen leeren Abschnitt")
			continue
		}
		pk := syncPathKey(segs)
		hits := tree.visible(tree.paths[pk])
		if len(hits) == 0 && len(segs) == 1 { // nur der Name: wenn er eindeutig ist
			for _, n := range tree.nodes {
				if n.Live && n.View && syncMapNorm(n.Name) == syncMapNorm(segs[0]) {
					hits = append(hits, n)
				}
			}
		}
		switch {
		case len(hits) == 1:
			target[i] = hits[0].ID
		case len(hits) > 1:
			fail(i, "das passt auf %d Anlagen – bitte den ganzen Pfad angeben; liegen sie am selben Ort, vorher im PDH umbenennen", len(hits))
		case e.CreateType != "" && len(segs) == 1:
			fail(i, "für eine neue Anlage bitte den ganzen Pfad mit Elternknoten angeben („Werk › Halle 1 › …“)")
		case utf8.RuneCountInString(segs[len(segs)-1]) > 255:
			fail(i, "der Name der Anlage ist zu lang – höchstens 255 Zeichen")
		default:
			newKey[i] = pk
			if e.CreateType == "" {
				continue
			}
			if c := news[pk]; c == nil {
				news[pk] = &created{segs: segs, typ: e.CreateType, first: i}
			} else if c.typ != e.CreateType {
				fail(i, "dieselbe neue Anlage hat in Eintrag %d einen anderen Typ (%s)", c.first+1, c.typ)
			}
		}
	}

	// 2. Neue Anlagen von oben nach unten: der Elternknoten ist da oder selbst neu
	order := make([]*created, 0, len(news))
	for _, c := range news {
		order = append(order, c)
	}
	// Trennzeichen \x1f ist kleiner als jedes Zeichen im Namen: jede Anlage steht direkt vor
	// ihren Unteranlagen.
	sort.Slice(order, func(a, b int) bool { return syncPathKey(order[a].segs) < syncPathKey(order[b].segs) })
	level := map[int]int{} // Platz → neue Ebenen bis hier
	blocked := map[string]string{}
	assets := []syncPropAsset{}
	for _, c := range order {
		pk := syncPathKey(c.segs)
		parentSegs := c.segs[:len(c.segs)-1]
		parentKey := syncPathKey(parentSegs)
		na := syncPropAsset{Name: c.segs[len(c.segs)-1], Type: c.typ}
		hits := tree.visible(tree.paths[parentKey])
		lv := 1
		switch up := news[parentKey]; {
		case len(hits) == 1:
			na.Parent = hits[0].ID
		case len(hits) > 1:
			blocked[pk] = fmt.Sprintf("den Elternpfad „%s“ gibt es mehrfach", strings.Join(parentSegs, " › "))
		case up == nil:
			blocked[pk] = fmt.Sprintf("den Elternpfad „%s“ gibt es nicht – vorhandenen Pfad angeben oder auch dafür einen Eintrag mit create_type", strings.Join(parentSegs, " › "))
		case up.place == 0:
			blocked[pk] = fmt.Sprintf("der Elternknoten „%s“ lässt sich nicht anlegen (siehe Eintrag %d)", strings.Join(parentSegs, " › "), up.first+1)
		default:
			na.ParentNew = up.place
			if lv = level[up.place] + 1; lv > syncPropMaxLevels {
				blocked[pk] = fmt.Sprintf("mehr als %d neue Ebenen untereinander", syncPropMaxLevels)
			}
		}
		if blocked[pk] != "" {
			continue
		}
		assets = append(assets, na)
		c.place = len(assets)
		level[c.place] = lv
	}
	for i := range in {
		if newKey[i] == "" || bad[i] {
			continue
		}
		switch {
		case news[newKey[i]] == nil:
			fail(i, "die Anlage gibt es nicht (oder du darfst sie nicht sehen) – Pfad prüfen oder create_type angeben")
		case blocked[newKey[i]] != "":
			fail(i, "%s", blocked[newKey[i]])
		}
	}
	if len(problems) > 0 {
		return problems
	}

	// 3. Nur echte Änderungen
	p.Assets, p.Entries = assets, []syncPropEntry{}
	for i, e := range in {
		pe := syncPropEntry{Kind: e.Kind, ForeignKey: e.key(), Old: stored[[2]string{e.Kind, e.key()}], Target: target[i]}
		if newKey[i] != "" {
			pe.Asset = news[newKey[i]].place
		} else if pe.Old == pe.Target {
			p.Unchanged++
			continue
		}
		p.Entries = append(p.Entries, pe)
	}
	return nil
}
