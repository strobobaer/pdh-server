package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"pdh/internal/core/readings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/extsync"
)

// Feldsätze über den KI-Zugang (MCP, 0.82.94, Entwurf
// docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md, Abschnitt „Zusatzangaben an
// Anlagen und Anlagenteilen“). Die KI legt nie selbst Feldsätze an: fieldset_propose
// speichert einen Vorschlag (mcp_proposals, kind 'fieldset') und liefert einen Link
// /ki-vorschlag/{id}; angelegt wird erst, wenn ein Mensch mit fieldsets.manage dort
// „Anlegen“ drückt. Der Feldsatz merkt sich das Fremdsystem (field_sets.source_ref,
// source_label) und erscheint an der Anlage als „Felder aus <System>“.
// fieldset_values_set setzt Werte an Anlagen (infrastructure.edit an jeder Anlage,
// Feldsatz muss für die Anlage gelten – zugeordnet oder automatisch).

const (
	mcpProposalFieldset = "fieldset"

	fsPropMaxFields  = 100
	fsPropMaxOptions = 200
	fsValuesMaxItems = 200
	fsValuesMaxPer   = 100
)

// fieldsetProposal: Inhalt eines Feldsatz-Vorschlags (mcp_proposals.payload).
type fieldsetProposal struct {
	Module      string                  `json:"module"`
	Name        string                  `json:"name"`
	Description string                  `json:"description,omitempty"`
	AutoMatch   string                  `json:"auto_match,omitempty"`
	SourceRef   string                  `json:"source_ref,omitempty"`
	SourceLabel string                  `json:"source_label,omitempty"`
	Fields      []fieldsetProposalField `json:"fields"`
}

type fieldsetProposalField struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Unit     string   `json:"unit,omitempty"`
	Help     string   `json:"help,omitempty"`
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
}

var fsSourceRefRe = regexp.MustCompile(`^(sync_profile|connection):(` + uuidRe[1:len(uuidRe)-1] + `)$`)

func init() {
	mcpRegister(mcpTool{
		Name: "fieldsets_list",
		Description: "Feldsätze (frei definierbare Zusatzfelder) lesen: je Feldsatz Name, Modul, Fremdsystem " +
			"(source_ref/source_label), automatische Zuordnung und Felder mit Typ, Einheit und Auswahlwerten. " +
			"Mit record_id nur die Feldsätze, die für diesen Datensatz gelten, samt aktuellen Werten.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"module":           map[string]any{"type": "string", "description": "Modul, Standard infrastructure (Anlagen und Anlagenteile). Weitere: " + fsModuleKeys()},
			"source_ref":       map[string]any{"type": "string", "description": "Nur Feldsätze dieses Fremdsystems, z. B. sync_profile:<id> oder connection:<id>"},
			"record_id":        map[string]any{"type": "string", "description": "ID eines Datensatzes (z. B. einer Anlage): nur geltende Feldsätze mit Werten"},
			"include_inactive": map[string]any{"type": "boolean", "description": "Auch abgeschaltete Feldsätze und Felder"},
		}},
		ReadOnly: true, Idempotent: true,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpFieldsetsList(r, args)
		},
	})
	mcpRegister(mcpTool{
		Name: "fieldset_propose",
		Description: "Feldsatz vorschlagen (legt NICHTS an): speichert einen Vorschlag und liefert einen Link. " +
			"Angelegt wird erst, wenn eine Person mit dem Recht „Feldsätze verwalten“ im PDH bestätigt; der Name ist " +
			"dort noch änderbar. Name standardmäßig nach dem Fremdsystem (link_ref = sync_profile:<id> oder connection:<id>). " +
			"Feldtypen: text, textarea, number, date, select (mit options), checkbox, url. Legt keine Tabellen oder Spalten an.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"module":      map[string]any{"type": "string", "description": "Modul, Standard infrastructure"},
			"name":        map[string]any{"type": "string", "description": "Name des Feldsatzes; leer = Name des Fremdsystems aus link_ref"},
			"description": map[string]any{"type": "string"},
			"link_ref":    map[string]any{"type": "string", "description": "Fremdsystem: sync_profile:<id> oder connection:<id>"},
			"auto_match":  map[string]any{"type": "string", "description": "Automatisch zuordnen: Typ bzw. Kategorie (z. B. plant), * = allen Datensätzen, leer = nur von Hand"},
			"fields": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
				"name":     map[string]any{"type": "string"},
				"type":     map[string]any{"type": "string", "enum": fieldTypeOrder},
				"unit":     map[string]any{"type": "string"},
				"help":     map[string]any{"type": "string"},
				"required": map[string]any{"type": "boolean"},
				"options":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Auswahlwerte (nur bei select)"},
			}, "required": []string{"name"}}},
		}, "required": []string{"fields"}},
		Write: true,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpFieldsetPropose(r, args)
		},
	})
	mcpRegister(mcpTool{
		Name: "fieldset_values_set",
		Description: "Feldwerte an Anlagen und Anlagenteilen setzen. Der Feldsatz muss bestehen und für jede Anlage gelten " +
			"(zugeordnet oder automatisch); Recht „Infrastruktur bearbeiten“ an jeder Anlage. Felder per Name oder ID; " +
			"leerer Wert oder null löscht den Wert. Bei einem Fehler wird nichts gespeichert.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"fieldset_id": map[string]any{"type": "string"},
			"items": map[string]any{"type": "array", "maxItems": fsValuesMaxItems, "items": map[string]any{"type": "object", "properties": map[string]any{
				"infrastructure_id": map[string]any{"type": "string"},
				"values":            map[string]any{"type": "object", "description": "Feldname (oder Feld-ID) → Wert"},
			}, "required": []string{"infrastructure_id", "values"}}},
		}, "required": []string{"fieldset_id", "items"}},
		Write: true, Destructive: true, Idempotent: true,
		Needs: func(h *Handler, r *http.Request) bool { return h.hasPerm(r, "infrastructure.edit") },
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpFieldsetValuesSet(r, args)
		},
	})
}

func fsModuleKeys() string {
	keys := make([]string, 0, len(fieldModules))
	for _, m := range fieldModules {
		keys = append(keys, m.Key)
	}
	return strings.Join(keys, ", ")
}

func mcpJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ── fieldsets_list ───────────────────────────────────────────

// mcpFieldsetPerms: Lese- und Bearbeiten-Recht eines Moduls für den KI-Zugang. Wo das
// Modul im PDH kein eigenes Leserecht hat (Infrastruktur, Lagerplätze), gilt das
// Ansichtsrecht des Bereichs – ein leeres Recht ließe sonst jeden durch.
func mcpFieldsetPerms(m fieldModule) (view, edit string) {
	view, edit = m.ViewPerm, m.EditPerm
	switch m.Key {
	case "infrastructure":
		view, edit = "infrastructure.view", "infrastructure.edit"
	case "storage":
		if view == "" {
			view = "inventory.view"
		}
	}
	return view, edit
}

// mcpFieldsetCanViewRecord: darf die Person die Feldwerte dieses Datensatzes lesen?
// Je Datensatz mit Abteilung (hasPermRec bzw. assetGuardFor), nicht nur „irgendwo“, und nur innerhalb der Abteilung
// der Rolle.
func (h *Handler) mcpFieldsetCanViewRecord(r *http.Request, m fieldModule, id string) bool {
	if !h.recordInScope(r.Context(), h.requestScope(r), refAlias(m.Key), id) {
		return false
	}
	if m.Key == "user" {
		return h.canViewRecord(r, m, id)
	}
	if _, ok := viewRights[m.Key]; ok { // Projekt, KVP: Abteilung oder beteiligt
		return h.canViewRec(r, m.Key, id)
	}
	view, edit := mcpFieldsetPerms(m)
	if m.Key == "infrastructure" {
		return h.assetGuardFor(r, view)(id) || h.assetGuardFor(r, edit)(id)
	}
	return (view != "" && h.hasPermRec(r, view, m.Key, id)) || (edit != "" && h.hasPermRec(r, edit, m.Key, id))
}

func (h *Handler) mcpFieldsetsList(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	if h.db == nil {
		return "", errors.New("keine Datenbank")
	}
	ctx := r.Context()
	key := a.Str("module")
	if key == "" {
		key = "infrastructure"
	}
	m, ok := fieldModuleByKey(key)
	if !ok {
		return "", fmt.Errorf("unbekanntes Modul „%s“ – möglich: %s", key, fsModuleKeys())
	}
	recordID, match := a.Str("record_id"), ""
	viewPerm, editPerm := mcpFieldsetPerms(m)
	if recordID == "" && !h.canManageFieldSets(r) && !h.hasPerm(r, viewPerm) && !h.hasPerm(r, editPerm) {
		return "", fmt.Errorf("keine Berechtigung für das Modul %s", m.Label)
	}
	if recordID != "" {
		if !appUUIDRe.MatchString(recordID) {
			return "", errors.New("record_id ist keine gültige ID")
		}
		if !h.mcpFieldsetCanViewRecord(r, m, recordID) {
			return "", errors.New("keine Berechtigung für diesen Datensatz")
		}
		var found bool
		if match, found = h.recordMatchValue(ctx, m, recordID); !found {
			return "", errors.New("Datensatz nicht gefunden")
		}
	}
	inactive := a.Bool("include_inactive") && recordID == ""
	sets, err := h.loadFieldSets(ctx, m.Key, recordID, match, false, inactive)
	if err != nil {
		return "", err
	}
	srcFilter := a.Str("source_ref")
	type outField struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Type     string   `json:"type"`
		Unit     string   `json:"unit,omitempty"`
		Help     string   `json:"help,omitempty"`
		Required bool     `json:"required,omitempty"`
		Inactive bool     `json:"inactive,omitempty"`
		Options  []string `json:"options,omitempty"`
		Value    *string  `json:"value,omitempty"`
	}
	type outSet struct {
		ID          string     `json:"id"`
		Name        string     `json:"name"`
		Description string     `json:"description,omitempty"`
		AutoMatch   string     `json:"auto_match,omitempty"`
		SourceRef   string     `json:"source_ref,omitempty"`
		SourceLabel string     `json:"source_label,omitempty"`
		Inactive    bool       `json:"inactive,omitempty"`
		Applies     string     `json:"applies,omitempty"` // bei record_id: assigned | auto
		Fields      []outField `json:"fields"`
	}
	out := struct {
		Module     string   `json:"module"`
		MatchLabel string   `json:"match_label,omitempty"`
		RecordID   string   `json:"record_id,omitempty"`
		Sets       []outSet `json:"field_sets"`
	}{Module: m.Key, MatchLabel: m.MatchLabel, RecordID: recordID, Sets: []outSet{}}
	for _, s := range sets {
		if srcFilter != "" && s.SourceRef != srcFilter {
			continue
		}
		oset := outSet{ID: s.ID, Name: s.Name, Description: s.Description, AutoMatch: s.AutoMatch,
			SourceRef: s.SourceRef, SourceLabel: s.SourceLabel, Inactive: !s.Active, Fields: []outField{}}
		if recordID != "" {
			oset.Applies = "assigned"
			if s.Auto {
				oset.Applies = "auto"
			}
		}
		for _, f := range s.Fields {
			of := outField{ID: f.ID, Name: f.Name, Type: f.Type, Unit: f.Unit, Help: f.Help, Required: f.Required, Inactive: !f.Active}
			for _, o := range f.Options {
				of.Options = append(of.Options, o.Value)
			}
			if recordID != "" {
				v := f.Value
				of.Value = &v
			}
			oset.Fields = append(oset.Fields, of)
		}
		out.Sets = append(out.Sets, oset)
	}
	return mcpJSON(out)
}

// ── fieldset_propose ─────────────────────────────────────────

// fsResolveSource: Name des Fremdsystems zu link_ref – nur, wenn die Person es sehen darf.
func (h *Handler) fsResolveSource(r *http.Request, ref string) (string, error) {
	m := fsSourceRefRe.FindStringSubmatch(ref)
	if m == nil {
		return "", errors.New("link_ref muss sync_profile:<id> oder connection:<id> sein")
	}
	ctx := r.Context()
	var name string
	switch m[1] {
	case "sync_profile":
		if !h.syncCan(r, permSyncView, m[2]) {
			return "", errors.New("keine Berechtigung für dieses Abgleich-Profil")
		}
		if err := h.db.QueryRow(ctx, `SELECT name FROM sync_profiles WHERE id = $1::uuid`, m[2]).Scan(&name); err != nil {
			return "", errors.New("Abgleich-Profil nicht gefunden")
		}
	case "connection":
		var dir string
		if err := h.db.QueryRow(ctx, `SELECT name, direction FROM import_export_connections WHERE id = $1::uuid`, m[2]).Scan(&name, &dir); err != nil {
			return "", errors.New("Verbindung nicht gefunden")
		}
		if !h.canConnectionRead(r, dir) && !h.canConnectionWrite(r, dir) {
			return "", errors.New("keine Berechtigung für diese Verbindung")
		}
	}
	return strings.TrimSpace(name), nil
}

// validateFieldsetProposal prüft und bereinigt einen Vorschlag (beim Vorschlagen und
// noch einmal beim Anlegen).
func validateFieldsetProposal(p *fieldsetProposal) error {
	m, ok := fieldModuleByKey(p.Module)
	if !ok {
		return fmt.Errorf("unbekanntes Modul „%s“ – möglich: %s", p.Module, fsModuleKeys())
	}
	p.Name = strings.Join(strings.Fields(p.Name), " ")
	if p.Name == "" {
		return errors.New("Name fehlt – name oder link_ref angeben")
	}
	if utf8.RuneCountInString(p.Name) > 100 {
		return errors.New("Name zu lang – höchstens 100 Zeichen")
	}
	p.Description = strings.TrimSpace(p.Description)
	if utf8.RuneCountInString(p.Description) > 1000 {
		return errors.New("Beschreibung zu lang – höchstens 1000 Zeichen")
	}
	p.AutoMatch = strings.TrimSpace(p.AutoMatch)
	if utf8.RuneCountInString(p.AutoMatch) > 100 {
		return errors.New("auto_match zu lang")
	}
	if m.MatchExpr == "''" && p.AutoMatch != "" && p.AutoMatch != "*" {
		return fmt.Errorf("Modul %s kennt keine Zuordnung nach Typ – auto_match nur leer oder *", m.Key)
	}
	if len(p.Fields) == 0 {
		return errors.New("keine Felder angegeben")
	}
	if len(p.Fields) > fsPropMaxFields {
		return fmt.Errorf("zu viele Felder – höchstens %d", fsPropMaxFields)
	}
	seen := map[string]bool{}
	for i := range p.Fields {
		f := &p.Fields[i]
		f.Name = strings.Join(strings.Fields(f.Name), " ")
		if f.Name == "" || utf8.RuneCountInString(f.Name) > 100 {
			return fmt.Errorf("Feld %d: Name fehlt oder ist zu lang", i+1)
		}
		low := strings.ToLower(f.Name)
		if seen[low] {
			return fmt.Errorf("Feld „%s“ doppelt", f.Name)
		}
		seen[low] = true
		f.Type = strings.ToLower(strings.TrimSpace(f.Type))
		if f.Type == "" {
			f.Type = "text"
		}
		if _, ok := fieldTypeLabels[f.Type]; !ok {
			return fmt.Errorf("Feld „%s“: unbekannter Typ „%s“ – möglich: %s", f.Name, f.Type, strings.Join(fieldTypeOrder, ", "))
		}
		f.Unit, f.Help = strings.TrimSpace(f.Unit), strings.TrimSpace(f.Help)
		if utf8.RuneCountInString(f.Unit) > 40 || utf8.RuneCountInString(f.Help) > 500 {
			return fmt.Errorf("Feld „%s“: Einheit oder Hilfe zu lang", f.Name)
		}
		var opts []string
		oseen := map[string]bool{}
		for _, o := range f.Options {
			o = strings.TrimSpace(o)
			if o == "" || oseen[o] {
				continue
			}
			if utf8.RuneCountInString(o) > 200 {
				return fmt.Errorf("Feld „%s“: Auswahlwert zu lang", f.Name)
			}
			oseen[o] = true
			opts = append(opts, o)
		}
		if f.Type != "select" {
			opts = nil
		} else if len(opts) == 0 {
			return fmt.Errorf("Feld „%s“: Auswahlliste ohne Auswahlwerte (options)", f.Name)
		} else if len(opts) > fsPropMaxOptions {
			return fmt.Errorf("Feld „%s“: zu viele Auswahlwerte – höchstens %d", f.Name, fsPropMaxOptions)
		}
		f.Options = opts
	}
	return nil
}

func (h *Handler) mcpFieldsetPropose(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	if h.db == nil {
		return "", errors.New("keine Datenbank")
	}
	ctx := r.Context()
	p := fieldsetProposal{Module: a.Str("module"), Name: a.Str("name"), Description: a.Str("description"), AutoMatch: a.Str("auto_match")}
	if p.Module == "" {
		p.Module = "infrastructure"
	}
	if ref := a.Str("link_ref"); ref != "" {
		label, err := h.fsResolveSource(r, ref)
		if err != nil {
			return "", err
		}
		p.SourceRef, p.SourceLabel = ref, label
		if p.Name == "" {
			p.Name = label
		}
	}
	if fr := a.Raw("fields"); fr != nil {
		if err := json.Unmarshal(fr, &p.Fields); err != nil {
			return "", errors.New("fields muss eine Liste von Feldern sein (name, type, unit, help, required, options)")
		}
	}
	if err := validateFieldsetProposal(&p); err != nil {
		return "", err
	}
	payload, _ := json.Marshal(p)
	m, _ := fieldModuleByKey(p.Module)
	summary := fmt.Sprintf("Feldsatz „%s“ (%s, %d Felder)", p.Name, m.Label, len(p.Fields))
	u := getUser(r)
	var id string
	if err := h.db.QueryRow(ctx, `INSERT INTO mcp_proposals (kind, user_id, payload, summary, link_ref)
		VALUES ($1, $2::uuid, $3, $4, $5) RETURNING id::text`,
		mcpProposalFieldset, u.ID, payload, summary, p.SourceRef).Scan(&id); err != nil {
		return "", err
	}
	mcpAddRef(r, "mcp_proposal:"+id)
	var exists bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM field_sets WHERE module = $1 AND lower(name) = lower($2))`, p.Module, p.Name).Scan(&exists)
	var b strings.Builder
	fmt.Fprintf(&b, "Vorschlag gespeichert: %s. Noch nichts angelegt.\n", summary)
	fmt.Fprintf(&b, "Zum Bestätigen öffnen: %s/ki-vorschlag/%s (gültig 7 Tage).\n", h.publicBaseURL(r), id)
	if exists {
		b.WriteString("Hinweis: Einen Feldsatz mit diesem Namen gibt es in diesem Modul schon – beim Bestätigen einen anderen Namen wählen.\n")
	}
	if !h.canManageFieldSets(r) {
		b.WriteString("Anlegen darf nur, wer Feldsätze verwalten darf – diese Person sieht den Vorschlag im PDH unter Verwaltung → KI-Vorschläge.\n")
	}
	fmt.Fprintf(&b, "proposal_id: %s", id)
	return b.String(), nil
}

// ── fieldset_values_set ──────────────────────────────────────

// fsValueText: Wert aus JSON als Eingabetext (wie aus dem Formular).
func fsValueText(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case bool:
		if x {
			return "1", nil
		}
		return "", nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	}
	return "", errors.New("Wert muss Text, Zahl, Ja/Nein oder null sein")
}

func (h *Handler) mcpFieldsetValuesSet(r *http.Request, raw json.RawMessage) (string, error) {
	a, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	if h.db == nil {
		return "", errors.New("keine Datenbank")
	}
	ctx := r.Context()
	setID := a.Str("fieldset_id")
	if !appUUIDRe.MatchString(setID) {
		return "", errors.New("fieldset_id ist keine gültige ID")
	}
	var module, setName string
	var active bool
	if err := h.db.QueryRow(ctx, `SELECT module, name, active FROM field_sets WHERE id = $1::uuid`, setID).Scan(&module, &setName, &active); err != nil {
		return "", errors.New("Feldsatz nicht gefunden")
	}
	if module != "infrastructure" {
		return "", errors.New("Dieser Feldsatz gehört nicht zur Infrastruktur")
	}
	if !active {
		return "", fmt.Errorf("Feldsatz „%s“ ist abgeschaltet", setName)
	}
	var items []struct {
		InfraID string         `json:"infrastructure_id"`
		Values  map[string]any `json:"values"`
	}
	if ir := a.Raw("items"); ir != nil {
		if err := json.Unmarshal(ir, &items); err != nil {
			return "", errors.New("items muss eine Liste aus {infrastructure_id, values} sein")
		}
	}
	if len(items) == 0 {
		return "", errors.New("keine items angegeben")
	}
	if len(items) > fsValuesMaxItems {
		return "", fmt.Errorf("zu viele items – höchstens %d je Aufruf", fsValuesMaxItems)
	}
	m, _ := fieldModuleByKey("infrastructure")
	editPerm := masterEditPerm(m)

	type change struct {
		infra    string
		f        *FieldView
		old, new string
	}
	var changes []change
	var problems []string
	unchanged := 0
	seenInfra := map[string]bool{}
	for i, it := range items {
		id := strings.TrimSpace(it.InfraID)
		where := fmt.Sprintf("Eintrag %d", i+1)
		if !appUUIDRe.MatchString(id) {
			problems = append(problems, where+": infrastructure_id ungültig")
			continue
		}
		id = strings.ToLower(id)
		if seenInfra[id] {
			problems = append(problems, where+": Anlage doppelt")
			continue
		}
		seenInfra[id] = true
		if len(it.Values) == 0 || len(it.Values) > fsValuesMaxPer {
			problems = append(problems, fmt.Sprintf("%s: 1 bis %d Werte angeben", where, fsValuesMaxPer))
			continue
		}
		if !h.hasPermRec(r, editPerm, m.Key, id) {
			problems = append(problems, where+": keine Berechtigung an dieser Anlage")
			continue
		}
		match, found := h.recordMatchValue(ctx, m, id)
		if !found {
			problems = append(problems, where+": Anlage nicht gefunden")
			continue
		}
		sets, err := h.loadFieldSets(ctx, m.Key, id, match, false, false)
		if err != nil {
			return "", err
		}
		var set *FieldSetView
		for _, s := range sets {
			if s.ID == setID {
				set = s
			}
		}
		if set == nil {
			problems = append(problems, fmt.Sprintf("%s: Feldsatz „%s“ gilt für diese Anlage nicht (erst zuordnen)", where, setName))
			continue
		}
		// Feste Reihenfolge (Meldungen wiederholbar); dasselbe Feld über Kennung und
		// Namen zweimal ist ein Fehler – sonst entschiede der Zufall der Reihenfolge.
		keys := make([]string, 0, len(it.Values))
		for k := range it.Values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		seenField := map[string]bool{}
		for _, k := range keys {
			v := it.Values[k]
			var f *FieldView
			for _, cand := range set.Fields {
				if cand.ID == k || strings.EqualFold(cand.Name, strings.TrimSpace(k)) {
					f = cand
					break
				}
			}
			if f == nil {
				problems = append(problems, fmt.Sprintf("%s: Feld „%s“ gibt es im Feldsatz nicht", where, truncateUTF8(k, 60)))
				continue
			}
			if seenField[f.ID] {
				problems = append(problems, fmt.Sprintf("%s: Feld „%s“ ist doppelt angegeben (Kennung und Name meinen dasselbe Feld)", where, f.Name))
				continue
			}
			seenField[f.ID] = true
			txt, err := fsValueText(v)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %s: %s", where, f.Name, err.Error()))
				continue
			}
			nv, err := normalizeFieldValue(f, txt)
			if err != nil {
				problems = append(problems, where+": "+err.Error())
				continue
			}
			if nv == f.Value {
				unchanged++
				continue
			}
			changes = append(changes, change{id, f, f.Value, nv})
		}
	}
	if len(problems) > 0 {
		msg := "Nichts gespeichert. " + strings.Join(problems[:min(3, len(problems))], " · ")
		if len(problems) > 3 {
			msg += fmt.Sprintf(" (und %d weitere)", len(problems)-3)
		}
		return "", errors.New(truncateUTF8(msg, 290))
	}
	if len(changes) == 0 {
		return fmt.Sprintf("Keine Änderungen – alle %d Werte stimmen schon.", unchanged), nil
	}
	u := getUser(r)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	changedInfra := map[string]bool{}
	written := 0
	var readingIDs []string
	for _, c := range changes {
		// Altwert unter Zeilensperre in der Transaktion lesen: die Historie nennt den
		// Wert, der wirklich ersetzt wird (nicht den beim Prüfen gelesenen).
		old := ""
		if err := tx.QueryRow(ctx, `SELECT value FROM record_field_values WHERE module = $1 AND record_id = $2::uuid AND field_id = $3::uuid FOR UPDATE`,
			m.Key, c.infra, c.f.ID).Scan(&old); err != nil && !isNoRows(err) {
			return "", err
		}
		if old == c.new {
			unchanged++
			continue
		}
		c.old = old
		var measure bool
		if m.Key == "infrastructure" {
			if _, err := readings.Get(ctx, tx, c.infra, c.f.ID); err == nil {
				measure = true
			} else if !errors.Is(err, readings.ErrNoMeasure) {
				return "", err
			}
		}
		if measure && c.new != "" { // Messgröße: über den Verlauf, sonst entstünden Lücken
			value := c.new
			switch c.f.Type {
			case "checkbox":
				value = "Ja"
			case "number":
				value = strings.Replace(value, ".", ",", 1)
			}
			var rid string
			rid, err = readings.Write(ctx, tx, readings.Entry{InfraID: c.infra, FieldID: c.f.ID, Value: value, By: u.ID, Source: "manual", PlausMarkOnly: true})
			readingIDs = append(readingIDs, rid)
		} else if c.new == "" {
			_, err = tx.Exec(ctx, `DELETE FROM record_field_values WHERE module = $1 AND record_id = $2::uuid AND field_id = $3::uuid`, m.Key, c.infra, c.f.ID)
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO record_field_values (module, record_id, field_id, value, updated_by, updated_at)
				VALUES ($1, $2::uuid, $3::uuid, $4, $5, NOW())
				ON CONFLICT (module, record_id, field_id) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
				m.Key, c.infra, c.f.ID, c.new, nullID(u.ID))
		}
		if err != nil {
			return "", err
		}
		if _, err = tx.Exec(ctx, `
			INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, created_by, message)
			VALUES ($1, $2::uuid, 'update', $3, $4, $5, $6, 'Feld geändert (KI-Zugang)')`,
			m.Key, c.infra, c.f.Name, c.old, c.new, nullID(u.ID)); err != nil {
			return "", err
		}
		changedInfra[c.infra] = true
		written++
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	for _, rid := range readingIDs {
		h.afterReading(context.WithoutCancel(ctx), rid, u.ID)
	}
	for id := range changedInfra {
		mcpAddRef(r, "infrastructure:"+id)
	}
	return fmt.Sprintf("Gespeichert: %d Werte an %d Anlagen im Feldsatz „%s“ geändert, %d unverändert.",
		written, len(changedInfra), setName, unchanged), nil
}

// ── Seite /ki-vorschlag/{id} ─────────────────────────────────

// mcpProposalRow: ein Vorschlag des KI-Zugangs. Payload gilt für Feldsätze, Map und
// Profile für die Zuordnungsliste eines Abgleichs (mcp_syncmap_page.go).
type mcpProposalRow struct {
	ID, Kind, UserID, OwnerName, Summary, LinkRef string
	Payload                                       fieldsetProposal
	Map                                           *syncMapProposal
	Profile                                       *extsync.Profile // nil = gelöscht
	Setup                                         *setupProposal   // nur kind „setup“
	Booking                                       *bookingProposal // nur kind „time“ und „stock“
	Live                                          bool             // Buchungsvorschlag wartet noch (mcpBookingOpenSQL)
	Created, Expires                              time.Time
	AppliedAt                                     *time.Time
	AppliedByName                                 string
}

var errMCPProposalGone = errors.New("Vorschlag nicht gefunden")

func (h *Handler) loadMCPProposal(ctx context.Context, id string) (*mcpProposalRow, error) {
	if !appUUIDRe.MatchString(id) || h.db == nil {
		return nil, errMCPProposalGone
	}
	p := &mcpProposalRow{}
	var payload []byte
	err := h.db.QueryRow(ctx, `
		SELECT p.id::text, p.kind, COALESCE(p.user_id::text, ''),
		       COALESCE(NULLIF(TRIM(COALESCE(u.first_name,'') || ' ' || COALESCE(u.last_name,'')), ''), u.username, ''),
		       p.summary, p.link_ref, p.payload, p.created_at, p.expires_at, p.applied_at,
		       COALESCE(NULLIF(TRIM(COALESCE(a.first_name,'') || ' ' || COALESCE(a.last_name,'')), ''), a.username, '')
		FROM mcp_proposals p
		LEFT JOIN users u ON u.id = p.user_id
		LEFT JOIN users a ON a.id = p.applied_by
		WHERE p.id = $1::uuid`, id).Scan(&p.ID, &p.Kind, &p.UserID, &p.OwnerName, &p.Summary, &p.LinkRef, &payload,
		&p.Created, &p.Expires, &p.AppliedAt, &p.AppliedByName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errMCPProposalGone
	}
	if err != nil {
		return nil, err
	}
	switch p.Kind {
	case mcpProposalFieldset:
		err = json.Unmarshal(payload, &p.Payload)
	case mcpProposalSyncMap:
		p.Map = &syncMapProposal{}
		if err = json.Unmarshal(payload, p.Map); err == nil {
			if p.Profile, err = h.syncStore().GetProfile(ctx, p.Map.ProfileID); errors.Is(err, extsync.ErrNotFound) {
				p.Profile, err = nil, nil
			}
		}
	case mcpProposalSetup:
		p.Setup = &setupProposal{}
		err = json.Unmarshal(payload, p.Setup)
	case mcpProposalTime, mcpProposalStock:
		p.Booking = &bookingProposal{}
		if err = json.Unmarshal(payload, p.Booking); err == nil && (p.Booking.Time == nil) == (p.Booking.Stock == nil) {
			err = errMCPProposalGone
		}
		if err == nil {
			err = h.db.QueryRow(ctx, `SELECT `+mcpBookingOpenSQL+` FROM mcp_proposals p WHERE p.id = $1::uuid`, id).Scan(&p.Live)
		}
	default:
		err = errMCPProposalGone
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// MCPProposalData: Seite „KI-Vorschlag“ (mcp_proposal.gohtml).
type MCPProposalData struct {
	BaseData
	P           *mcpProposalRow
	ModuleLabel string
	MatchLabel  string
	Name        string // Eingabe (änderbar)
	Fields      []mcpProposalFieldView
	Pending     bool
	Expired     bool
	CanApply    bool
	CanDiscard  bool
	CanList     bool // Verweis auf die Liste „KI-Vorschläge“
	Error       string
}

type mcpProposalFieldView struct {
	fieldsetProposalField
	TypeLabel string
}

// mcpProposalAccess: darf die Person diesen Vorschlag ansehen? Die Regel steht in
// mcpProposalVisible (mcp_proposals.go) und gilt ebenso für die Liste „KI-Vorschläge“.
func (h *Handler) mcpProposalAccess(r *http.Request, p *mcpProposalRow) bool {
	return h.mcpProposalVisible(r, p.Kind, p.UserID, p.Profile != nil, mcpSyncDeptOf(p.Profile), p.LinkRef)
}

func (h *Handler) renderMCPProposal(w http.ResponseWriter, r *http.Request, p *mcpProposalRow, status int, name, errText string) {
	m, _ := fieldModuleByKey(p.Payload.Module)
	d := MCPProposalData{
		BaseData: h.baseData(r, "mcp-proposals", "KI-Vorschlag", "KI-Zugang (MCP)"),
		CanList:  h.canOpenMCPProposals(r),
		P:        p, ModuleLabel: m.Label, MatchLabel: m.MatchLabel, Name: name, Error: errText,
	}
	if d.Name == "" {
		d.Name = p.Payload.Name
	}
	for _, f := range p.Payload.Fields {
		d.Fields = append(d.Fields, mcpProposalFieldView{f, fieldTypeLabels[f.Type]})
	}
	d.Pending = p.AppliedAt == nil
	d.Expired = d.Pending && time.Now().After(p.Expires)
	d.CanApply = d.Pending && !d.Expired && h.canManageFieldSets(r)
	d.CanDiscard = d.Pending
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "mcp_proposal", d)
}

// mcpProposalFromRequest lädt den Vorschlag der Adresse und prüft die Sicht. Beim Öffnen (GET)
// geht es ohne sichtbaren Vorschlag zur Liste – mit derselben Meldung, ob es ihn nicht mehr gibt
// oder die Person ihn nicht sehen darf. Die Tasten (POST) und Personen, die die Liste nicht
// öffnen dürfen, bekommen einen Fehler.
func (h *Handler) mcpProposalFromRequest(w http.ResponseWriter, r *http.Request) (*mcpProposalRow, bool) {
	p, err := h.loadMCPProposal(r.Context(), chi.URLParam(r, "id"))
	if hidden := errors.Is(err, errMCPProposalGone) || (err == nil && !h.mcpProposalAccess(r, p)); hidden &&
		r.Method == http.MethodGet && h.canOpenMCPProposals(r) {
		http.Redirect(w, r, mcpProposalsPath+"?msg=gone", http.StatusSeeOther)
		return nil, false
	}
	if errors.Is(err, errMCPProposalGone) {
		http.Error(w, "Vorschlag nicht gefunden – vielleicht schon verworfen.", http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		componentLog("mcp").Error().Err(err).Msg("mcp: vorschlag laden")
		http.Error(w, "Der Vorschlag konnte nicht gelesen werden", http.StatusInternalServerError)
		return nil, false
	}
	if !h.mcpProposalAccess(r, p) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return nil, false
	}
	return p, true
}

// MCPProposalPage: GET /ki-vorschlag/{id}.
func (h *Handler) MCPProposalPage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.mcpProposalFromRequest(w, r)
	if !ok {
		return
	}
	if p.Kind == mcpProposalSyncMap {
		h.renderSyncMapProposal(w, r, p, http.StatusOK, nil, "")
		return
	}
	if p.Kind == mcpProposalSetup {
		h.renderSetupProposal(w, r, p, http.StatusOK, "")
		return
	}
	if p.Booking != nil {
		h.renderBookingProposal(w, r, p, http.StatusOK, "")
		return
	}
	h.renderMCPProposal(w, r, p, http.StatusOK, "", "")
}

// MCPProposalActionGet: GET auf eine der Tasten (neu laden, Verlauf, nach der Anmeldung) zeigt den Vorschlag.
func (h *Handler) MCPProposalActionGet(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/ki-vorschlag/"+id, http.StatusSeeOther)
}

// MCPProposalApplyWeb: POST /ki-vorschlag/{id} – Feldsatz anlegen (fieldsets.manage, auch
// in gateRules). Der Name ist änderbar; alles andere kommt aus dem Vorschlag. Vorschläge für
// Zuordnungslisten haben ihre eigene Route mit ihrem Recht (MCPSyncMapApplyWeb).
func (h *Handler) MCPProposalApplyWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.mcpProposalFromRequest(w, r)
	if !ok {
		return
	}
	if p.Kind != mcpProposalFieldset {
		http.Error(w, "Vorschlag nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.canManageFieldSets(r) {
		http.Error(w, "Keine Berechtigung: dafür brauchst du das Recht „Feldsätze verwalten“", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if p.AppliedAt != nil {
		h.renderMCPProposal(w, r, p, http.StatusConflict, name, "Der Vorschlag ist bereits angelegt.")
		return
	}
	if time.Now().After(p.Expires) {
		h.renderMCPProposal(w, r, p, http.StatusGone, name, "Der Vorschlag ist abgelaufen – bitte die KI einen neuen machen lassen.")
		return
	}
	if h.MaintLocked() {
		h.renderMCPProposal(w, r, p, http.StatusServiceUnavailable, name, "Wartung läuft – bitte nach der Wartung anlegen.")
		return
	}
	prop := p.Payload
	if name != "" {
		prop.Name = name
	}
	if err := validateFieldsetProposal(&prop); err != nil {
		h.renderMCPProposal(w, r, p, http.StatusBadRequest, name, err.Error())
		return
	}
	setID, err := h.applyFieldsetProposal(r.Context(), p.ID, prop, getUser(r).ID)
	switch {
	case errors.Is(err, errMCPProposalGone):
		h.renderMCPProposal(w, r, p, http.StatusConflict, name, "Der Vorschlag ist inzwischen angelegt oder verworfen.")
		return
	case err != nil:
		h.renderMCPProposal(w, r, p, http.StatusBadRequest, name, friendlyFieldError(err))
		return
	}
	componentLog("mcp").Info().Str("user", getUser(r).ID).Str("vorschlag", p.ID).Str("feldsatz", setID).Msg("mcp: feldsatz aus vorschlag angelegt")
	http.Redirect(w, r, "/core/fieldsets?ki=1&module="+url.QueryEscape(prop.Module)+"&msg="+
		url.QueryEscape(fmt.Sprintf("Feldsatz „%s“ angelegt", prop.Name)), http.StatusSeeOther)
}

// applyFieldsetProposal legt Feldsatz, Felder und Auswahlwerte in einem Schritt an und
// markiert den Vorschlag als angelegt (nur einmal, auch bei zwei gleichzeitigen Klicks).
func (h *Handler) applyFieldsetProposal(ctx context.Context, proposalID string, p fieldsetProposal, userID string) (string, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	tag, err := tx.Exec(ctx, `UPDATE mcp_proposals SET applied_at = now(), applied_by = $2
		WHERE id = $1::uuid AND applied_at IS NULL AND expires_at > now()`, proposalID, nullID(userID))
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errMCPProposalGone
	}
	var setID string
	if err := tx.QueryRow(ctx, `INSERT INTO field_sets (module, name, description, auto_match, sort_order, source_ref, source_label)
		VALUES ($1, $2, $3, $4, 100, NULLIF($5, ''), NULLIF($6, '')) RETURNING id::text`,
		p.Module, p.Name, p.Description, p.AutoMatch, p.SourceRef, p.SourceLabel).Scan(&setID); err != nil {
		return "", err
	}
	for i, f := range p.Fields {
		var fid string
		if err := tx.QueryRow(ctx, `INSERT INTO field_defs (field_set_id, name, field_type, unit, required, help, sort_order)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
			setID, f.Name, f.Type, f.Unit, f.Required, f.Help, (i+1)*10).Scan(&fid); err != nil {
			return "", err
		}
		for j, o := range f.Options {
			if _, err := tx.Exec(ctx, `INSERT INTO field_options (field_id, value, sort_order) VALUES ($1::uuid, $2, $3) ON CONFLICT DO NOTHING`,
				fid, o, 100+j); err != nil {
				return "", err
			}
		}
	}
	return setID, tx.Commit(ctx)
}

// MCPProposalDiscardWeb: POST /ki-vorschlag/{id}/verwerfen – wer den Vorschlag gemacht hat
// oder übernehmen dürfte (mcpProposalAccess). Ein angelegter Vorschlag bleibt (er ist der
// Nachweis).
func (h *Handler) MCPProposalDiscardWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.mcpProposalFromRequest(w, r)
	if !ok {
		return
	}
	fail := func(status int, msg string) {
		if p.Kind == mcpProposalSyncMap {
			h.renderSyncMapProposal(w, r, p, status, nil, msg)
			return
		}
		if p.Kind == mcpProposalSetup {
			h.renderSetupProposal(w, r, p, status, msg)
			return
		}
		if p.Booking != nil {
			h.renderBookingProposal(w, r, p, status, msg)
			return
		}
		h.renderMCPProposal(w, r, p, status, "", msg)
	}
	if p.AppliedAt != nil && p.Booking != nil {
		fail(http.StatusConflict, tr(h.requestLang(r), "Der Vorschlag ist bereits gebucht."))
		return
	}
	if p.AppliedAt != nil {
		fail(http.StatusConflict, "Der Vorschlag ist bereits angelegt und lässt sich nicht mehr verwerfen.")
		return
	}
	tag, err := h.db.Exec(r.Context(), `DELETE FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, p.ID)
	if err != nil {
		fail(http.StatusInternalServerError, "Verwerfen fehlgeschlagen.")
		return
	}
	if tag.RowsAffected() == 0 { // jemand war schneller
		const msg = "Der Vorschlag ist inzwischen übernommen oder verworfen."
		now, lerr := h.loadMCPProposal(r.Context(), p.ID)
		if lerr != nil {
			http.Error(w, msg, http.StatusConflict)
			return
		}
		p = now
		fail(http.StatusConflict, msg)
		return
	}
	if !h.canOpenMCPProposals(r) { // eigener Vorschlag, die Rechte sind inzwischen weg
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, mcpProposalsPath+"?msg=discarded", http.StatusSeeOther)
}
