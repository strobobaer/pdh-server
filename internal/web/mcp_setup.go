package web

// KI-Zugang „Einrichten“ (Paket 3 Teil a, Entwurf 2026-12-05-mcp-connector-schreiben-design.md):
// vier Werkzeuge über eine feste Liste von Bereichen (mcp_setup_areas.go). Es gibt kein Werkzeug
// für beliebige Einstellungen; ein Bereich nennt Felder, Grenzen und Recht selbst, und geprüft
// wie gespeichert wird auf demselben Weg wie auf seiner Seite.
//
// Die Werkzeuge brauchen den eigenen Haken „Einrichten“ am Zugang, das Recht mcp.setup und das
// Recht der Seite (samt Abteilung). Direkte Änderungen merken den alten Stand
// (mcp_setup_changes, 90 Tage, „Zurücknehmen“ auf der Seite KI-Zugang); Felder mit Wirkung auf
// viele Vorgänge gehen nur als Vorschlag (mcp_proposals, kind „setup“).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	permMCPSetup = "mcp.setup" // Einrichten über den KI-Zugang

	mcpProposalSetup = "setup"
	setupChangeKeep  = 90 // Tage, so lange bleibt der alte Stand
)

// setupField: ein Feld eines Bereichs mit seinen Grenzen.
type setupField struct {
	Key, Label string
	Type       string // text, int, number, bool, enum, date, list, strings, map
	Help       string
	Min, Max   int // text: Länge (Max), int: Werte, list/strings: Anzahl (Max)
	Options    []string
	Items      []setupField // list: Felder eines Eintrags
	Nullable   bool         // null = leer bzw. Vorgabe
	ReadOnly   bool         // wird nur angezeigt
	Propose    bool         // ändert nur ein Mensch (setup_propose)
	CreateOnly bool         // nur beim Anlegen
	// Merge: in der Liste (Einträge mit id) bleiben nicht genannte Einträge; die Anzeige zeigt
	// nur, was sich ändert.
	Merge bool
}

// setupItem: ein Eintrag der Auswahlliste eines Bereichs.
type setupItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// setupArea: ein angemeldeter Bereich.
type setupArea struct {
	Key, Label string
	Right      string // Recht der Seite (Anzeige)
	Help       string
	Fields     []setupField
	NoCreate   bool
	Singleton  bool // genau ein Datensatz ohne Kennung

	// Can: darf die Person diesen Datensatz bearbeiten? id "" = überhaupt (bzw. anlegen).
	Can func(h *Handler, r *http.Request, id string) bool
	// FieldCan: zusätzliches Recht je Feld (nil = keines).
	FieldCan func(h *Handler, r *http.Request, field string) bool
	List     func(h *Handler, r *http.Request) ([]setupItem, error)
	// Lock sperrt den Datensatz bis zum Ende der Transaktion, auch gegen die Fachseite.
	Lock func(h *Handler, ctx context.Context, tx pgx.Tx, id string) error
	// Load: jetziger Stand, nur angemeldete Felder; errKISetupNotFound, wenn es ihn nicht gibt.
	Load func(h *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error)
	// Save: legt an (id "", cur nil) oder ändert die Felder aus changed und liefert die Kennung.
	// Alles über tx: scheitert etwas, bleibt nichts stehen.
	Save func(h *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error)
	// Off: nimmt ein Anlegen zurück (ausschalten; ohne Schalter löschen, wenn unbenutzt).
	Off func(h *Handler, r *http.Request, tx pgx.Tx, id string) error
	// Apply: übernimmt ein Feld eines Vorschlags.
	Apply func(h *Handler, r *http.Request, tx pgx.Tx, id, field string, v any) error
	// After: was erst nach dem Festschreiben geschehen darf (Auftrag samt Nachricht).
	After func(h *Handler, r *http.Request, id string, changed map[string]any) error
	// Visible: zusätzliche Sicht auf gemerkte Stände (nil = keine).
	Visible func(h *Handler, r *http.Request, states ...map[string]any) bool
	// URL: Seite des Datensatzes (nil = keine eigene).
	URL func(id string) string
	// ProposeOnly: alles in diesem Bereich nur als Vorschlag, auch das Anlegen.
	ProposeOnly bool
	// NeedsProposal: Grund, warum diese Änderung (cur nil = Anlegen) nur als Vorschlag geht,
	// "" = direkt. Wird unter der Sperre des Datensatzes gefragt.
	NeedsProposal func(cur, changed map[string]any) string
	// Choices: erlaubte Kennungen (Abteilungen, Gruppen …) als Hilfe beim Ausfüllen.
	Choices func(h *Handler, r *http.Request) (map[string][]setupItem, error)
	// Shown: der Stand, wie ihn diese Person sehen darf (nil = ganz).
	Shown func(h *Handler, r *http.Request, id string, state map[string]any) map[string]any
}

// setupDB: Pool oder Transaktion.
type setupDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// setupTx: eine Transaktion je Vorgang. Mit lock ist der Datensatz bis zum Festschreiben gesperrt –
// Prüfen, Schreiben, Nachlesen und Merken sehen denselben Stand. Fehler aus fn sind schon für die
// Anzeige, eigene werden übersetzt.
func (h *Handler) setupTx(r *http.Request, a setupArea, id string, lock bool, fn func(context.Context, pgx.Tx) error) error {
	ctx := context.WithoutCancel(r.Context())
	fail := func(err error) error {
		componentLog("mcp").Error().Err(err).Str("bereich", a.Key).Msg("einrichten: speichern")
		return errors.New(h.errText(r, err))
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return fail(err)
	}
	if lock && a.Lock != nil {
		if err := a.Lock(h, ctx, tx, id); err != nil {
			return fail(err)
		}
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return nil
}

var (
	errKISetupNotFound = errors.New("Nicht gefunden oder keine Berechtigung.")
	errKISetupDenied   = errors.New("Keine Berechtigung für diesen Bereich.")
)

func setupAreaByKey(key string) (setupArea, bool) {
	for _, a := range setupAreas() {
		if a.Key == key {
			return a, true
		}
	}
	return setupArea{}, false
}

func (a setupArea) field(key string) (setupField, bool) {
	for _, f := range a.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return setupField{}, false
}

// check: nur angemeldete Felder mit passender Art und innerhalb der Grenzen; propose = die
// Werte sind für einen Vorschlag. Bei Bereichen mit NeedsProposal entscheidet erst der Stand.
func (a setupArea) check(values map[string]any, propose bool) error {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		f, ok := a.field(k)
		switch {
		case !ok:
			return fmt.Errorf("Unbekanntes Feld „%s“ – die Felder nennt setup_areas.", k)
		case f.ReadOnly:
			return fmt.Errorf("„%s“ lässt sich über den KI-Zugang nicht ändern.", f.Label)
		case (f.Propose || a.ProposeOnly) && !propose:
			return fmt.Errorf("„%s“ geht nur als Vorschlag (setup_propose) – ein Mensch übernimmt ihn.", f.Label)
		case propose && !f.Propose && !a.ProposeOnly && a.NeedsProposal == nil:
			return fmt.Errorf("„%s“ wird direkt geändert (setup_change), nicht als Vorschlag.", f.Label)
		}
		if err := f.check(values[k]); err != nil {
			return err
		}
		if err := setupNoSecrets(f.Label, values[k]); err != nil {
			return err
		}
	}
	return nil
}

// Adressen mit eingebetteten Zugangsdaten (Benutzer:Kennwort@…, ?token=…, signierte Adressen).
// Solche Werte nimmt „Einrichten“ weder an noch zeigt es sie.
var (
	setupUserinfoRe = regexp.MustCompile(`(?i)([a-z][a-z0-9+.\-]*://|(?:^|["'(=\s])//)[^/\s"'<>?#]*@`)
	// Parametername einer Adresse (auch prozentkodiert); der Wert beginnt hinter dem „=“.
	setupParamRe    = regexp.MustCompile(`[?&;#]([^=&;#?/\s"'<>]+)=`)
	setupParamEndRe = regexp.MustCompile(`[&#\s"'<>]`)
	setupPercentRe  = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
	// Namen, die Zugangsdaten tragen: die ersten überall am Ende, die kurzen nur als eigenes Wort.
	setupSecretParamRe = regexp.MustCompile(`(token|secret|password|passwd|kennwort|signature|api_?key|access_?key(_?id)?|private_?key|credentials?|authorization|community)$|(^|[_.])(sig|key|auth|pwd|pass|pw|jwt|sas|hmac)$`)
)

const setupRedacted = "•••"

// setupUnescape: Prozentkodierung auflösen (auch doppelte); einzelne „%“ bleiben stehen.
func setupUnescape(s string) string {
	for range 3 {
		s = setupPercentRe.ReplaceAllStringFunc(s, func(x string) string {
			n, _ := strconv.ParseUint(x[1:], 16, 8)
			return string([]byte{byte(n)})
		})
	}
	return s
}

// setupSecretSpans: Stellen der Werte geheimer Parameter. Eine Azure-SAS ohne „sig“ erkennt man
// an „sv“ zusammen mit „se“.
func setupSecretSpans(s string) [][2]int {
	found := setupParamRe.FindAllStringSubmatchIndex(s, -1)
	names := make([]string, len(found))
	for i, m := range found {
		// Ränder wie bei „__token__“ oder „token[]“ zählen nicht.
		names[i] = strings.Trim(strings.ReplaceAll(strings.ToLower(setupUnescape(s[m[2]:m[3]])), "-", "_"), "_.[] ")
	}
	sas := slices.Contains(names, "sv") && slices.Contains(names, "se")
	var out [][2]int
	for i, m := range found {
		if !setupSecretParamRe.MatchString(names[i]) && !(sas && (names[i] == "sv" || names[i] == "se")) {
			continue
		}
		from, to := m[1], len(s)
		if end := setupParamEndRe.FindStringIndex(s[from:]); end != nil {
			to = from + end[0]
		}
		if to > from && (len(out) == 0 || from >= out[len(out)-1][1]) {
			out = append(out, [2]int{from, to})
		}
	}
	return out
}

// setupHasSecret: auch hinter HTML-Zeichen und Prozentkodierung.
func setupHasSecret(s string) bool {
	u := html.UnescapeString(s)
	for _, v := range []string{s, u, setupUnescape(u)} {
		if setupUserinfoRe.MatchString(v) || len(setupSecretSpans(v)) > 0 {
			return true
		}
	}
	return false
}

// setupRedactString: Werte ausblenden; geht das an der Stelle nicht (verschlüsselt geschrieben),
// den ganzen Wert.
func setupRedactString(s string) string {
	s = setupUserinfoRe.ReplaceAllString(s, "${1}"+setupRedacted+"@")
	spans := setupSecretSpans(s)
	for i := len(spans) - 1; i >= 0; i-- {
		s = s[:spans[i][0]] + setupRedacted + s[spans[i][1]:]
	}
	// Was schon ausgeblendet ist, zählt nicht mehr.
	rest := strings.ReplaceAll(strings.ReplaceAll(s, setupRedacted+"@", ""), "="+setupRedacted, "=")
	if setupHasSecret(rest) {
		return setupRedacted
	}
	return s
}

func setupNoSecrets(label string, v any) error {
	switch x := v.(type) {
	case string:
		if strings.Contains(x, setupRedacted) {
			return fmt.Errorf("„%s“: enthält ausgeblendete Zugangsdaten – das geht nur auf der Seite.", label)
		}
		if setupHasSecret(x) {
			return fmt.Errorf("„%s“: Adressen mit Zugangsdaten (Benutzer, Kennwort, Token) nimmt der KI-Zugang nicht an.", label)
		}
	case []any:
		for _, e := range x {
			if err := setupNoSecrets(label, e); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, e := range x {
			if err := setupNoSecrets(label, e); err != nil {
				return err
			}
		}
	}
	return nil
}

// setupRedact: vorhandene Zugangsdaten in Adressen ausblenden, bevor etwas angezeigt wird.
func setupRedact(v any) any {
	switch x := v.(type) {
	case string:
		return setupRedactString(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = setupRedact(e)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = setupRedact(e)
		}
		return out
	}
	return v
}

func (f setupField) check(v any) error {
	bad := func(what string) error { return fmt.Errorf("„%s“: %s.", f.Label, what) }
	if v == nil {
		if f.Nullable {
			return nil
		}
		return bad("fehlt")
	}
	switch f.Type {
	case "text", "date", "enum":
		s, ok := v.(string)
		if !ok {
			return bad("Text angeben")
		}
		switch f.Type {
		case "enum":
			for _, o := range f.Options {
				if s == o {
					return nil
				}
			}
			return bad("erlaubt: " + strings.Join(f.Options, ", "))
		case "date":
			if _, err := time.Parse("2006-01-02", s); err != nil {
				return bad("Datum als JJJJ-MM-TT angeben")
			}
		default:
			if f.Max > 0 && utf8.RuneCountInString(s) > f.Max {
				return bad(fmt.Sprintf("höchstens %d Zeichen", f.Max))
			}
		}
	case "int":
		n, ok := v.(float64)
		if !ok || n != math.Trunc(n) || n < float64(f.Min) || n > float64(f.Max) {
			return bad(fmt.Sprintf("ganze Zahl von %d bis %d angeben", f.Min, f.Max))
		}
	case "number":
		if _, ok := v.(float64); !ok {
			return bad("Zahl angeben")
		}
	case "bool":
		if _, ok := v.(bool); !ok {
			return bad("true oder false angeben")
		}
	case "strings":
		l, ok := v.([]any)
		if !ok || len(l) > f.listMax() {
			return bad(fmt.Sprintf("Liste mit höchstens %d Einträgen angeben", f.listMax()))
		}
		for _, e := range l {
			s, ok := e.(string)
			if !ok || utf8.RuneCountInString(s) > 200 {
				return bad("jeder Eintrag ist ein Text")
			}
			if len(f.Options) > 0 && !slices.Contains(f.Options, s) {
				return bad("erlaubt: " + strings.Join(f.Options, ", "))
			}
		}
	case "map":
		m, ok := v.(map[string]any)
		if !ok || len(m) > 40 {
			return bad("Objekt mit Text-Werten angeben")
		}
		for _, e := range m {
			if s, ok := e.(string); !ok || utf8.RuneCountInString(s) > 4000 {
				return bad("alle Werte sind Text (höchstens 4000 Zeichen)")
			}
		}
	case "list":
		l, ok := v.([]any)
		if !ok || len(l) > f.listMax() {
			return bad(fmt.Sprintf("Liste mit höchstens %d Einträgen angeben", f.listMax()))
		}
		for _, e := range l {
			m, ok := e.(map[string]any)
			if !ok {
				return bad("jeder Eintrag ist ein Objekt")
			}
			sub := setupArea{Fields: f.Items}
			for k, x := range m {
				sf, known := sub.field(k)
				if !known {
					return bad("unbekanntes Feld „" + k + "“")
				}
				if err := sf.check(x); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (f setupField) listMax() int {
	if f.Max > 0 {
		return f.Max
	}
	return 200
}

// setupNorm: Werte so, wie sie aus JSON kommen – damit sie sich vergleichen lassen.
func setupNorm(m map[string]any) map[string]any {
	b, err := json.Marshal(m)
	if err != nil {
		return m
	}
	out := map[string]any{}
	if json.Unmarshal(b, &out) != nil {
		return m
	}
	return out
}

func (h *Handler) setupLoad(ctx context.Context, a setupArea, q setupDB, id string) (map[string]any, error) {
	m, err := a.Load(h, ctx, q, id)
	if err != nil {
		return nil, err
	}
	return setupNorm(m), nil
}

// setupStand: Prüfwert über den Stand eines Datensatzes.
func setupStand(state map[string]any) string {
	b, _ := json.Marshal(state)
	return mcpHash(string(b))[:16]
}

// setupDiffKeys: Felder, in denen sich zwei Stände unterscheiden (Reihenfolge des Bereichs).
func setupDiffKeys(a setupArea, x, y map[string]any) []string {
	var out []string
	for _, f := range a.Fields {
		if !reflect.DeepEqual(x[f.Key], y[f.Key]) {
			out = append(out, f.Key)
		}
	}
	return out
}

func setupLabels(a setupArea, keys []string) string {
	var out []string
	for _, k := range keys {
		f, _ := a.field(k)
		out = append(out, f.Label)
	}
	return strings.Join(out, ", ")
}

func setupTitle(a setupArea, state map[string]any) string {
	for _, k := range []string{"name", "text", "title"} {
		if s, ok := state[k].(string); ok && s != "" {
			return truncateRunes(s, 120)
		}
	}
	return a.Label
}

// setupOpen: hat die Person irgendein Recht in diesem Bereich?
func (h *Handler) setupOpen(r *http.Request, a setupArea) bool {
	return a.Can(h, r, "")
}

// setupAny: kann die Person überhaupt etwas einrichten?
func (h *Handler) setupAny(r *http.Request) bool {
	for _, a := range setupAreas() {
		if h.setupOpen(r, a) {
			return true
		}
	}
	return false
}

// setupFieldsAllowed: Rechte je Feld.
func (h *Handler) setupFieldsAllowed(r *http.Request, a setupArea, keys []string) error {
	if a.FieldCan == nil {
		return nil
	}
	for _, k := range keys {
		if !a.FieldCan(h, r, k) {
			f, _ := a.field(k)
			return fmt.Errorf("„%s“: keine Berechtigung.", f.Label)
		}
	}
	return nil
}

// setupShown: Stand, wie die Person ihn sehen darf – ohne Felder ohne Recht und ohne
// Zugangsdaten in Adressen.
func (h *Handler) setupShown(r *http.Request, a setupArea, id string, state map[string]any) map[string]any {
	if a.Shown != nil {
		state = a.Shown(h, r, id, state)
	}
	out := map[string]any{}
	for k, v := range state {
		if a.FieldCan == nil || a.FieldCan(h, r, k) {
			out[k] = setupRedact(v)
		}
	}
	return out
}

func setupViewer(r *http.Request) bool {
	u := getUser(r)
	return u == nil || u.Role.Base() == "viewer"
}

// ── Werkzeuge ───────────────────────────────────────────────

func mcpSetupNeeds(h *Handler, r *http.Request) bool { return h.setupAny(r) }

func init() {
	areaProp := map[string]any{"type": "string", "description": "Bereich aus setup_areas"}
	idProp := map[string]any{"type": "string", "description": "Kennung aus setup_get; leer lassen bei Bereichen mit nur einem Datensatz"}
	standProp := map[string]any{"type": "string", "description": "„stand“ aus setup_get"}
	valuesProp := map[string]any{"type": "object", "description": "Nur die Felder, die sich ändern (Namen aus setup_areas). Listen immer vollständig."}
	mcpRegister(mcpTool{Name: "setup_areas", ReadOnly: true, Idempotent: true, Setup: true, Needs: mcpSetupNeeds,
		Description: "Einrichten: die Bereiche, die du für die Person ändern darfst, mit Feldern und Grenzen.",
		Run:         (*Handler).mcpSetupAreas})
	mcpRegister(mcpTool{Name: "setup_get", ReadOnly: true, Idempotent: true, Setup: true, Needs: mcpSetupNeeds,
		Description: "Einrichten lesen: ohne id die Liste eines Bereichs, mit id die Werte und der „stand“.",
		Schema:      map[string]any{"properties": map[string]any{"area": areaProp, "id": idProp}, "required": []string{"area"}},
		Run:         (*Handler).mcpSetupGet})
	mcpRegister(mcpTool{Name: "setup_change", Write: true, Setup: true, Needs: mcpSetupNeeds,
		Description: "Einrichten: direkt anlegen (ohne id) oder ändern (mit id und stand). Die Person kann es im PDH zurücknehmen. Neue Wartungspläne sind ausgeschaltet. Löschen geht nicht. Was nur als Vorschlag geht (z. B. bei Internetadressen oder eingeschalteten Verbindungen), sagt das Werkzeug.",
		Schema: map[string]any{"properties": map[string]any{"area": areaProp, "id": idProp, "stand": standProp, "values": valuesProp},
			"required": []string{"area", "values"}},
		Run: (*Handler).mcpSetupChange})
	mcpRegister(mcpTool{Name: "setup_propose", Write: true, Setup: true, Needs: mcpSetupNeeds,
		Description: "Einrichten: eine Änderung vorschlagen, die nur ein Mensch übernehmen darf (z. B. Wartungsplan einschalten, Folie mit Internetadresse, neue Export-Verbindung, Signaturen, Firmenstammdaten). Geändert wird dabei nichts.",
		Schema: map[string]any{"properties": map[string]any{"area": areaProp, "id": idProp, "stand": standProp, "values": valuesProp},
			"required": []string{"area", "values"}},
		Run: (*Handler).mcpSetupPropose})
}

func setupFieldInfo(fs []setupField) []map[string]any {
	var out []map[string]any
	for _, f := range fs {
		m := map[string]any{"field": f.Key, "label": f.Label, "type": f.Type}
		switch {
		case f.Type == "int":
			m["min"], m["max"] = f.Min, f.Max
		case f.Max > 0:
			m["max_length"] = f.Max
		}
		if f.Type == "list" || f.Type == "strings" {
			delete(m, "max_length")
			m["max_items"] = f.listMax()
		}
		if f.CreateOnly {
			m["only_on_create"] = true
		}
		if len(f.Options) > 0 {
			m["options"] = f.Options
		}
		if f.Help != "" {
			m["help"] = f.Help
		}
		if f.ReadOnly {
			m["read_only"] = true
		}
		if f.Propose {
			m["only_as_proposal"] = true
		}
		if f.Items != nil {
			m["items"] = setupFieldInfo(f.Items)
		}
		out = append(out, m)
	}
	return out
}

func (h *Handler) mcpSetupAreas(r *http.Request, _ json.RawMessage) (string, error) {
	out := []map[string]any{}
	for _, a := range setupAreas() {
		if !h.setupOpen(r, a) {
			continue
		}
		m := map[string]any{"area": a.Key, "name": a.Label, "right": a.Right, "fields": setupFieldInfo(a.Fields),
			"create": !a.NoCreate && !a.Singleton, "single": a.Singleton}
		if a.ProposeOnly {
			m["only_as_proposal"] = true
		}
		if a.Help != "" {
			m["help"] = a.Help
		}
		out = append(out, m)
	}
	return mcpJSON(out)
}

// mcpSetupTarget: Bereich, Kennung und Recht; unbekannt und nicht erlaubt lauten gleich.
func (h *Handler) mcpSetupTarget(r *http.Request, args mcpArgs) (a setupArea, id string, err error) {
	a, ok := setupAreaByKey(args.Str("area"))
	if !ok || !h.setupOpen(r, a) {
		return a, "", errors.New("Diesen Bereich gibt es nicht oder dir fehlt das Recht – setup_areas nennt die möglichen.")
	}
	if a.Singleton {
		return a, "", nil
	}
	id = strings.ToLower(args.Str("id"))
	if id != "" && (!isUUIDString(id) || !a.Can(h, r, id)) {
		return a, "", errKISetupNotFound
	}
	return a, id, nil
}

func (h *Handler) mcpSetupGet(r *http.Request, raw json.RawMessage) (string, error) {
	args, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	a, id, err := h.mcpSetupTarget(r, args)
	if err != nil {
		return "", err
	}
	if id == "" && !a.Singleton {
		items, err := a.List(h, r)
		if err != nil {
			return "", errors.New(h.errText(r, err))
		}
		if items == nil {
			items = []setupItem{}
		}
		return h.setupGetJSON(r, a, map[string]any{"area": a.Key, "items": items})
	}
	state, err := h.setupLoad(r.Context(), a, h.db, id)
	if err != nil {
		return "", h.setupErr(r, err)
	}
	return h.setupGetJSON(r, a, map[string]any{"area": a.Key, "id": id, "values": h.setupShown(r, a, id, state), "stand": setupStand(state)})
}

// setupGetJSON: Antwort von setup_get samt den Auswahlwerten des Bereichs.
func (h *Handler) setupGetJSON(r *http.Request, a setupArea, out map[string]any) (string, error) {
	if a.Choices != nil {
		c, err := a.Choices(h, r)
		if err != nil {
			return "", errors.New(h.errText(r, err))
		}
		out["choices"] = c
	}
	return mcpJSON(out)
}

// setupErr: Fehler für die Anzeige – nie ein Text der Datenbank.
func (h *Handler) setupErr(r *http.Request, err error) error {
	if errors.Is(err, errKISetupNotFound) {
		return errKISetupNotFound
	}
	return errors.New(h.errText(r, err))
}

func mcpSetupValues(args mcpArgs) (map[string]any, error) {
	v := args.Obj("values")
	if len(v) == 0 {
		return nil, errors.New("Bitte unter values die Felder angeben, die sich ändern.")
	}
	return map[string]any(v), nil
}

// setupCurrent: Stand lesen und mit dem mitgegebenen vergleichen.
func (h *Handler) setupCurrent(r *http.Request, a setupArea, q setupDB, id, given string) (map[string]any, error) {
	cur, err := h.setupLoad(r.Context(), a, q, id)
	if err != nil {
		return nil, h.setupErr(r, err)
	}
	now := setupStand(cur)
	if given == "" {
		return nil, errors.New("Bitte zuerst mit setup_get lesen und dessen „stand“ mitgeben. Nichts geändert.")
	}
	if given != now {
		return nil, errors.New("Das wurde inzwischen geändert – nichts geschrieben. Bitte mit setup_get neu lesen. Neuer stand: " + now)
	}
	return cur, nil
}

func (h *Handler) mcpSetupChange(r *http.Request, raw json.RawMessage) (string, error) {
	args, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	a, id, err := h.mcpSetupTarget(r, args)
	if err != nil {
		return "", err
	}
	if setupViewer(r) {
		return "", errors.New("Keine Berechtigung: Als Betrachter kann nichts geändert werden.")
	}
	values, err := mcpSetupValues(args)
	if err != nil {
		return "", err
	}
	if err := a.check(values, false); err != nil {
		return "", err
	}
	create := id == "" && !a.Singleton
	if create && a.NoCreate {
		return "", errors.New("In diesem Bereich lässt sich nichts anlegen.")
	}
	if a.ProposeOnly {
		return "", errKISetupProposeOnly
	}
	lock := mcpWorkLock("setup:"+a.Key, id)
	lock.Lock()
	defer lock.Unlock()

	given := args.Str("stand")
	var newID string
	var after, changed map[string]any
	err = h.setupTx(r, a, id, !create, func(ctx context.Context, tx pgx.Tx) error {
		// Erst unter der Sperre gilt das Recht: bis hierher kann sich der Datensatz verschoben haben.
		if !a.Can(h, r, id) {
			return errKISetupNotFound
		}
		var cur map[string]any
		changed = setupNorm(values)
		if !create {
			var err error
			if cur, err = h.setupCurrent(r, a, tx, id, given); err != nil {
				return err
			}
			if err := a.checkChanged(cur, changed); err != nil {
				return err
			}
			if len(changed) == 0 {
				return errors.New("Nichts zu ändern – die Werte stehen schon so.")
			}
		}
		if a.NeedsProposal != nil {
			if why := a.NeedsProposal(cur, changed); why != "" {
				return errors.New(why + " Bitte mit setup_propose vorschlagen – ein Mensch übernimmt es. Nichts geändert.")
			}
		}
		keys := make([]string, 0, len(changed))
		for k := range changed {
			keys = append(keys, k)
		}
		if err := h.setupFieldsAllowed(r, a, keys); err != nil {
			return err
		}
		var err error
		if newID, err = a.Save(h, r, tx, id, cur, changed); err != nil {
			return h.setupErr(r, err)
		}
		if newID == "" {
			newID = id
		}
		if after, err = h.setupLoad(ctx, a, tx, newID); err != nil {
			componentLog("mcp").Error().Err(err).Str("bereich", a.Key).Msg("einrichten: neuen stand lesen")
			return errors.New("Der neue Stand ließ sich nicht lesen – nichts geändert.")
		}
		if err := h.setupRemember(ctx, r, tx, a, newID, create, cur, after); err != nil {
			componentLog("mcp").Error().Err(err).Str("bereich", a.Key).Msg("einrichten: alten stand merken")
			return errors.New("Der alte Stand ließ sich nicht merken – nichts geändert.")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	h.setupAfter(r, a, newID, changed)
	mcpAddRef(r, "setup:"+a.Key+":"+newID)
	componentLog("mcp").Info().Str("user", getUser(r).ID).Str("bereich", a.Key).Str("id", newID).Msg("einrichten " + mcpVia(r))
	return mcpJSON(map[string]any{"ok": true, "area": a.Key, "id": newID, "undo_url": setupChangesPath,
		"values": h.setupShown(r, a, newID, after), "stand": setupStand(after)})
}

var errKISetupProposeOnly = errors.New("Dieser Bereich geht nur als Vorschlag (setup_propose) – ein Mensch übernimmt ihn. Nichts geändert.")

// checkChanged: unveränderte Werte fallen weg; Felder nur fürs Anlegen bleiben, wie sie sind.
func (a setupArea) checkChanged(cur, changed map[string]any) error {
	for k, v := range changed {
		if reflect.DeepEqual(cur[k], v) {
			delete(changed, k)
		} else if f, ok := a.field(k); ok && f.CreateOnly {
			return fmt.Errorf("„%s“ lässt sich nur beim Anlegen setzen.", f.Label)
		}
	}
	return nil
}

// setupAfter: Folgen nach dem Festschreiben. Gespeichert ist schon; ein Fehler hier holt der
// Abgleich der Wartung nach und wird nur protokolliert.
func (h *Handler) setupAfter(r *http.Request, a setupArea, id string, changed map[string]any) {
	if a.After == nil {
		return
	}
	if err := a.After(h, r, id, changed); err != nil {
		componentLog("mcp").Error().Err(err).Str("bereich", a.Key).Str("id", id).Msg("einrichten: folgen nach dem speichern")
	}
}

// setupDryRun: Speichern in einer Transaktion, die immer verworfen wird.
func (h *Handler) setupDryRun(r *http.Request, a setupArea, id string, cur, changed map[string]any) error {
	create := id == "" && !a.Singleton
	err := h.setupTx(r, a, id, !create, func(ctx context.Context, tx pgx.Tx) error {
		if !a.Can(h, r, id) {
			return errKISetupNotFound
		}
		if _, err := a.Save(h, r, tx, id, cur, changed); err != nil {
			return h.setupErr(r, err)
		}
		return errKISetupDryRun
	})
	if errors.Is(err, errKISetupDryRun) {
		return nil
	}
	return err
}

var errKISetupDryRun = errors.New("probelauf")

// setupProposal: Inhalt eines Vorschlags (mcp_proposals.payload).
type setupProposal struct {
	Area    string                `json:"area"`
	ID      string                `json:"id"`
	Title   string                `json:"title"`
	Stand   string                `json:"stand,omitempty"` // Stand beim Vorschlagen
	Changes []setupProposalChange `json:"changes"`
}

type setupProposalChange struct {
	Field string `json:"field"`
	Old   any    `json:"old"`
	New   any    `json:"new"`
}

func setupLinkRef(area, id string) string { return "setup:" + area + ":" + id }

// setupStoreProposal: Vorschlag für „KI-Vorschläge“ ablegen (7 Tage).
func (h *Handler) setupStoreProposal(r *http.Request, a setupArea, p setupProposal) (string, error) {
	var keys []string
	for _, c := range p.Changes {
		keys = append(keys, c.Field)
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	summary := p.Title + ": " + setupLabels(a, keys)
	if p.Title != a.Label {
		summary = a.Label + " „" + p.Title + "“: " + setupLabels(a, keys)
	}
	var pid string
	if err := h.db.QueryRow(r.Context(), `INSERT INTO mcp_proposals (kind, user_id, payload, summary, link_ref)
		VALUES ($1, $2::uuid, $3::jsonb, $4, $5) RETURNING id::text`,
		mcpProposalSetup, getUser(r).ID, string(payload), summary, setupLinkRef(a.Key, p.ID)).Scan(&pid); err != nil {
		return "", errors.New(h.errText(r, err))
	}
	mcpAddRef(r, "proposal:"+pid)
	return pid, nil
}

func (h *Handler) mcpSetupPropose(r *http.Request, raw json.RawMessage) (string, error) {
	args, err := mcpParseArgs(raw)
	if err != nil {
		return "", err
	}
	a, id, err := h.mcpSetupTarget(r, args)
	if err != nil {
		return "", err
	}
	if setupViewer(r) {
		return "", errors.New("Keine Berechtigung: Als Betrachter kann nichts geändert werden.")
	}
	values, err := mcpSetupValues(args)
	if err != nil {
		return "", err
	}
	if err := a.check(values, true); err != nil {
		return "", err
	}
	create := id == "" && !a.Singleton
	whole := a.ProposeOnly || a.NeedsProposal != nil // der Bereich prüft beim Übernehmen als Ganzes
	if create && (a.NoCreate || !whole) {
		return "", errors.New("Bitte die id aus setup_get angeben.")
	}
	var cur map[string]any
	if !create {
		if cur, err = h.setupCurrent(r, a, h.db, id, args.Str("stand")); err != nil {
			return "", err
		}
	}
	next := setupNorm(values)
	if !create {
		if err := a.checkChanged(cur, next); err != nil {
			return "", err
		}
	}
	p := setupProposal{Area: a.Key, ID: id, Title: setupTitle(a, setupMerge(cur, next))}
	if !create {
		p.Stand = setupStand(cur)
	}
	var keys []string
	for _, f := range a.Fields {
		if v, ok := next[f.Key]; ok {
			p.Changes = append(p.Changes, setupProposalChange{Field: f.Key, Old: cur[f.Key], New: v})
			keys = append(keys, f.Key)
		}
	}
	if len(keys) == 0 {
		return "", errors.New("Nichts vorzuschlagen – die Werte stehen schon so.")
	}
	if a.NeedsProposal != nil && a.NeedsProposal(cur, next) == "" {
		return "", errors.New("Das lässt sich direkt ändern (setup_change) – dafür braucht es keinen Vorschlag.")
	}
	if err := h.setupFieldsAllowed(r, a, keys); err != nil {
		return "", err
	}
	// Derselbe Prüfweg wie beim Speichern: einmal ganz durchlaufen und verwerfen.
	if whole {
		if err := h.setupDryRun(r, a, id, cur, next); err != nil {
			return "", err
		}
	}
	pid, err := h.setupStoreProposal(r, a, p)
	if err != nil {
		return "", err
	}
	return mcpJSON(map[string]any{"ok": true, "url": "/ki-vorschlag/" + pid,
		"text": "Vorschlag gespeichert. Geändert ist noch nichts – ein Mensch übernimmt ihn im PDH unter „KI-Vorschläge“ (7 Tage gültig)."})
}
