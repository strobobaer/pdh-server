package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/mapsuggest"
	"pdh/internal/modules/calc"
)

// KI-Zugang (MCP, 0.82.94): Werkzeuge für Import und Export (Entwurf
// docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md, „Lesend (Import/Export)“ und
// io_mappings_create). Sie nutzen dieselben Wege wie die Copilot-Seitenleiste einer
// Verbindungsseite (copilot_mapping.go, calc_copilot.go) und laufen mit genau den Rechten
// der Person: Leserecht der Richtung, je Anlage die Abteilung. Jede Ausgabe und jede
// Fehlermeldung mit Verbindungsdaten geht durch redactSecrets.
//
// Nicht über MCP: Verbindungen anlegen, ändern oder prüfen, Export- und Efficio-Läufe,
// Explorer, Löschen, Übernehmen von Vorschlägen und berechnete Werte anlegen.

const (
	mcpIOLivePerMinute = 6                // Live-Lesen (Broker, OPC-UA-Server, Datei) je Schlüssel und Minute
	mcpIOOPCUALimit    = 10 * time.Second // OPC-UA durchsuchen
	mcpIOLiveLimit     = 15 * time.Second // übrige Live-Quellen (MQTT hört 3 s mit)
	mcpIOAssetMax      = 300
	mcpIOAssetDefault  = 100
	mcpIOUnitMax       = 20
	mcpIONoteMax       = 500
)

// mcpIOLiveBusy: je Verbindung höchstens ein Live-Lesen gleichzeitig.
var mcpIOLiveBusy sync.Map

func init() {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	limit := func(max int) map[string]any {
		return map[string]any{"type": "integer", "minimum": 1, "maximum": max, "description": fmt.Sprintf("höchstens so viele Zeilen (max. %d)", max)}
	}
	obj := func(props map[string]any, req ...string) map[string]any {
		s := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			s["required"] = req
		}
		return s
	}
	connID := str("ID der Verbindung aus io_connections")
	direction := map[string]any{"type": "string", "enum": []any{"import", "export"}, "description": "import oder export"}
	live := map[string]any{"type": "boolean", "description": "true = direkt am Gerät lesen (MQTT 3 s mithören, OPC-UA-Server durchsuchen, Datei lesen). Nur mit dem Recht „Import ausführen“ oder „Import verwalten“, höchstens 6 je Minute. Ohne Angabe: gespeicherte Werte."}

	readAny := func(h *Handler, r *http.Request) bool {
		return h.canConnectionRead(r, "import") || h.canConnectionRead(r, "export")
	}
	writeAny := func(h *Handler, r *http.Request) bool {
		return h.canConnectionWrite(r, "import") || h.canConnectionWrite(r, "export")
	}
	importRead := func(h *Handler, r *http.Request) bool { return h.canConnectionRead(r, "import") }

	mcpRegister(mcpTool{Name: "io_connections", ReadOnly: true, Idempotent: true, Needs: readAny,
		Description: "Import- und Export-Verbindungen: ID, Richtung, Art, Name, aktiv, Zahl der Zuordnungen und das Ergebnis der letzten Prüfung. Ausgangspunkt für alle anderen io_-Werkzeuge.",
		Schema:      obj(map[string]any{"direction": direction}),
		Run:         mcpIOConnections})
	mcpRegister(mcpTool{Name: "io_connection_info", ReadOnly: true, Idempotent: true, Needs: readAny,
		Description: "Eine Verbindung genau: Art, Einstellungen (Kennwörter nur als „gesetzt“ oder „leer“), Abfragen mit letztem Ergebnis und Meldung, letzte gespeicherte Prüfung. Für Fragen wie „warum kommt nichts an?“. Liest nur das PDH, nicht das Gerät.",
		Schema:      obj(map[string]any{"connection_id": connID}, "connection_id"),
		Run:         mcpIOViaConn("connection_info")})
	mcpRegister(mcpTool{Name: "io_mappings", ReadOnly: true, Idempotent: true, Needs: readAny,
		Description: "Vorhandene Zuordnungen einer Import-Verbindung bzw. Felder einer Export-Verbindung: ID, Quelle, Anlage, Bezeichnung, Notiz, letzter Wert und Zeitpunkt.",
		Schema:      obj(map[string]any{"connection_id": connID}, "connection_id"),
		Run:         mcpIOViaConn("mappings")})
	mcpRegister(mcpTool{Name: "io_source_values", ReadOnly: true, Needs: importRead,
		Description: "Quellwerte einer Import-Verbindung, die noch nicht zugeordnet sind: Kennung (source_ref), lesbarer Name und Beispielwert. Ohne live nur gespeicherte Abfrage-Ergebnisse.",
		Schema:      obj(map[string]any{"connection_id": connID, "query": str("Wörter aus Name oder Kennung; leer = alle"), "limit": limit(maxBulkMappings), "live": live}, "connection_id"),
		Run:         mcpIOSourceValues})
	mcpRegister(mcpTool{Name: "io_export_sources", ReadOnly: true, Idempotent: true,
		Needs: func(h *Handler, r *http.Request) bool {
			return h.canConnectionRead(r, "export") && h.canConnectionRead(r, "import")
		},
		Description: "Importwerte, die als Feld in eine Export-Verbindung aufgenommen werden können: ID (import_mapping_id), Anlage, Bezeichnung, letzter Wert, Herkunft und ob der Wert dort schon ein Feld ist.",
		Schema:      obj(map[string]any{"connection_id": connID, "query": str("Wörter aus Anlage, Bezeichnung oder Notiz; leer = alle"), "limit": limit(maxBulkMappings)}, "connection_id"),
		Run:         mcpIOViaConn("export_sources")})
	mcpRegister(mcpTool{Name: "io_asset_tree", ReadOnly: true, Idempotent: true, Needs: readAny,
		Description: "Anlagen und Anlagenteile mit ID und Pfad („Werk › Halle 2 › Presse 3“), nur aus den Abteilungen, die die Person für die Richtung sehen darf. „zuordnen“ sagt, ob sie dort Zuordnungen anlegen darf. Die ID wird für io_mappings_create gebraucht.",
		Schema:      obj(map[string]any{"direction": direction, "query": str("Wörter aus Name oder Pfad; leer = alle"), "limit": limit(mcpIOAssetMax)}),
		Run:         mcpIOAssetTree})
	mcpRegister(mcpTool{Name: "io_suggest_mappings", ReadOnly: true, Needs: writeAny,
		Description: "Vorschläge ohne Sprachmodell (wie der Knopf „Zuordnungen vorschlagen“): ordnet offene Quellwerte über Namen, Anlagennummer und Einheit einer Anlage zu bzw. bildet Feldnamen für einen Export. Es wird nichts angelegt – dafür io_mappings_create.",
		Schema:      obj(map[string]any{"connection_id": connID, "limit": limit(maxBulkMappings), "live": live}, "connection_id"),
		Run:         mcpIOSuggest})
	mcpRegister(mcpTool{Name: "calc_values", ReadOnly: true, Idempotent: true, Needs: importRead,
		Description: "Berechnete Werte (virtuelle Messwerte): ID, Bezeichnung, Anlage, Einheit, geltende Formel mit Eingangswerten, aktueller Wert oder der Grund für „kein Wert“ und geplante Fassungen. Angelegt und geändert werden sie nur im PDH auf der Seite „Berechnete Werte“.",
		Schema:      obj(map[string]any{"query": str("Wörter aus Bezeichnung oder Anlage; leer = alle")}),
		Run:         mcpIOCalc("calc_values")})
	mcpRegister(mcpTool{Name: "calc_inputs", ReadOnly: true, Idempotent: true, Needs: importRead,
		Description: "Werte, die als Eingangswert einer Formel wählbar sind: ID, Bezeichnung, Anlagenpfad, Verbindung, Wert von jetzt und sein Alter.",
		Schema:      obj(map[string]any{"query": str("Wörter aus Bezeichnung, Anlage oder Verbindung; leer = alle"), "limit": limit(200)}),
		Run:         mcpIOCalc("calc_inputs")})

	rowProps := map[string]any{
		"source_ref":        str("Import: Kennung des Quellwerts (source_ref aus io_source_values bzw. io_suggest_mappings)"),
		"infrastructure_id": str("Import: ID der Anlage oder des Anlagenteils aus io_asset_tree"),
		"name":              str("Import: Bezeichnung des Werts (2 bis 150 Zeichen)"),
		"unit":              str("Import: Einheit, z. B. °C (höchstens 20 Zeichen; steht in der Notiz)"),
		"import_mapping_id": str("Export: ID des Importwerts aus io_export_sources"),
		"field_name":        str("Export: Name des Zielfelds (2 bis 150 Zeichen)"),
		"note":              str("Notiz (höchstens 400 Zeichen; das PDH ergänzt „über KI-Zugang“)"),
	}
	mcpRegister(mcpTool{Name: "io_mappings_create", Write: true, Idempotent: false, Destructive: false, Needs: writeAny,
		Description: "Legt Zuordnungen an einer Import-Verbindung bzw. Felder an einer Export-Verbindung an – über denselben Weg wie „Ausgewählte übernehmen“ im PDH: jede Zeile einzeln geprüft (Angaben, Abteilung der Anlage), Vorhandenes wird übersprungen, gelöscht oder geändert wird nichts. " +
			"An einer eingeschalteten Export-Verbindung wird nichts angelegt; es entsteht ein Vorschlag, den ein Mensch im PDH übernimmt. " +
			"Nicht an der Efficio-Ausgabe und nicht an „Berechnete Werte“. Das Ergebnis nennt angelegte, übersprungene und abgelehnte Zeilen mit Grund.",
		Schema: obj(map[string]any{
			"connection_id": connID,
			"rows":          map[string]any{"type": "array", "minItems": 1, "maxItems": maxBulkMappings, "description": "höchstens 500 Zeilen", "items": obj(rowProps)},
		}, "connection_id", "rows"),
		Run: mcpIOMappingsCreate})
}

// ── Hilfen ──────────────────────────────────────────────────

// mcpIOData: Copilot-Daten der Person (für die Werkzeuge der Verbindungsseite).
func (h *Handler) mcpIOData(r *http.Request) *copilotData {
	u := getUser(r)
	uid := ""
	if u != nil {
		uid = u.ID
	}
	return &copilotData{h: h, userID: uid, scope: h.requestScope(r), can: func(p string) bool { return h.hasPerm(r, p) }}
}

// mcpIOConn: Verbindung mit der ID aus den Argumenten – Richtung aus der Datenbank,
// danach dieselben Prüfungen wie in der Seitenleiste (buildCopilotConn). Eine
// unbekannte und eine nicht lesbare Verbindung sehen gleich aus.
func (h *Handler) mcpIOConn(r *http.Request, id string) (*copilotConn, error) {
	id = strings.TrimSpace(id)
	if !copilotConnIDRe.MatchString(id) {
		return nil, errors.New("connection_id fehlt oder ist keine ID – die IDs nennt io_connections")
	}
	id = strings.ToLower(id) // wie id::text aus der Datenbank – sonst gingen Vergleiche in Listen fehl

	if h.db == nil {
		return nil, errors.New("Datenbank nicht verfügbar")
	}
	var direction string
	if err := h.db.QueryRow(r.Context(), `SELECT direction FROM import_export_connections WHERE id = $1::uuid`, id).Scan(&direction); err != nil {
		if isNoRows(err) {
			return nil, errors.New("Diese Verbindung gibt es nicht oder die Person darf sie nicht sehen")
		}
		return nil, err
	}
	c, err := h.buildCopilotConn(r.Context(), r, direction, id)
	if err != nil {
		if errors.Is(err, errCopilotConnDenied) {
			return nil, errors.New("Diese Verbindung gibt es nicht oder die Person darf sie nicht sehen")
		}
		return nil, err
	}
	return c, nil
}

// mcpIORedact: Ausgabe und Fehler ohne Geheimnisse der Verbindung (fertiger Text).
func mcpIORedact(config map[string]string, out string, err error) (string, error) {
	if err != nil {
		return "", errors.New(redactSecrets(err.Error(), config))
	}
	return redactSecrets(out, config), nil
}

// mcpIOOut: Antwort eines Werkzeugs ohne Geheimnisse der Verbindung. Geschwärzt wird
// vor der JSON-Kodierung – jeder Text im Wertebaum, auch Schlüssel (mcpDBRedactTree) –,
// damit ein Geheimnis mit Anführungszeichen, Backslash oder Zeilenumbruch nicht in
// seiner kodierten Form durchrutscht; danach wie bisher noch einmal der fertige Text.
func mcpIOOut(config map[string]string, v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return mcpIORedact(config, "", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // Zahlen unverändert
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return mcpIORedact(config, "", err)
	}
	tree = mcpDBRedactTree(&mcpDBConn{Cfg: config}, tree)
	out, err := jsonOut(tree)
	return mcpIORedact(config, out, err)
}

var errMCPIOCalc = errors.New("„Berechnete Werte“ ist die eingebaute Verbindung für Formeln – dafür calc_values und calc_inputs nehmen. Angelegt und geändert werden berechnete Werte nur im PDH auf ihrer Seite.")

// mcpIOViaConn: ein Werkzeug der Verbindungsseite (copilotConn.exec, mit redactSecrets).
func mcpIOViaConn(name string) func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	return func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
		a, err := mcpParseArgs(args)
		if err != nil {
			return "", err
		}
		c, err := h.mcpIOConn(r, a.Str("connection_id"))
		if err != nil {
			return "", err
		}
		if c.Kind == calc.Kind {
			return "", errMCPIOCalc
		}
		in := map[string]any{"query": a.Str("query")}
		if a.Has("limit") {
			in["limit"] = float64(a.Int("limit", 200, 1, maxBulkMappings))
		}
		c.ReadAllow = h.mcpIOReadAllow(r)
		out, known, err := c.exec(r.Context(), h.mcpIOData(r), name, in)
		if !known {
			return "", errors.New("Werkzeug unbekannt")
		}
		return out, err // exec schwärzt Ausgabe und Fehler
	}
}

// mcpIOReadAllow: Prüfung je Anlage für die Lesewerkzeuge (Fachrecht je Abteilung) –
// Zeilen mit Anlagen anderer Abteilungen gehen nicht an das KI-Werkzeug. Zeilen ohne
// Anlage nur mit dem Recht überall.
func (h *Handler) mcpIOReadAllow(r *http.Request) func(perm string, ids []string) map[string]bool {
	return func(perm string, ids []string) map[string]bool {
		uniq := make([]string, 0, len(ids))
		seen := map[string]bool{}
		empty := false
		for _, id := range ids {
			switch {
			case id == "":
				empty = true
			case !seen[id]:
				seen[id] = true
				uniq = append(uniq, id)
			}
		}
		out := h.mcpIOAllowed(r, perm, uniq)
		if empty {
			if h.rbac != nil && h.assetGuardHook == nil {
				out[""] = h.hasPermIn(r, perm, nil)
			} else {
				out[""] = h.assetGuardFor(r, perm)("")
			}
		}
		return out
	}
}

// mcpIOAllowed: welche Anlagen die Person mit perm bearbeiten darf – wie assetGuardFor
// (hasPermRec, Abteilung der Anlage samt übergeordneter), aber mit einer Abfrage für
// alle Anlagen. Bei einem Datenbankfehler je Anlage über assetGuardFor.
func (h *Handler) mcpIOAllowed(r *http.Request, perm string, ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	if len(ids) == 0 {
		return out
	}
	perAsset := func() map[string]bool {
		g := h.assetGuardFor(r, perm)
		for _, id := range ids {
			out[id] = g(id)
		}
		return out
	}
	if h.assetGuardHook != nil || h.rbac == nil || h.db == nil {
		return perAsset()
	}
	if !h.hasPerm(r, perm) {
		return out
	}
	rows, err := h.db.Query(r.Context(), `SELECT infrastructure_id::text, department_id::text FROM infrastructure_department
		WHERE infrastructure_id = ANY($1::uuid[]) AND department_id IS NOT NULL`, ids)
	if err != nil {
		return perAsset()
	}
	depts := map[string][]string{}
	for rows.Next() {
		var id, d string
		if rows.Scan(&id, &d) == nil && d != "" {
			depts[id] = append(depts[id], d)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return perAsset()
	}
	cs := h.constructionSight(r)
	for _, id := range ids {
		out[id] = !cs.Locked(constructionUUID(id)) && h.hasPermIn(r, perm, depts[id])
	}
	return out
}

// mcpIOAssets: sichtbare Anlagen, die die Person mit perm bearbeiten darf.
func (h *Handler) mcpIOAssets(r *http.Request, perm string) ([]mapsuggest.Asset, error) {
	all, err := h.assetList(r.Context())
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(all))
	for i, a := range all {
		ids[i] = a.ID
	}
	ok := h.mcpIOAllowed(r, perm, ids)
	out := all[:0]
	for _, a := range all {
		if ok[a.ID] {
			out = append(out, a)
		}
	}
	return out, nil
}

// mcpIOLive: Live-Lesen erlaubt? Liefert die Freigabe der Sperre je Verbindung.
func (h *Handler) mcpIOLive(r *http.Request, c *copilotConn) (func(), error) {
	if !c.CanWrite && !c.CanExecute {
		return nil, errors.New("Direkt am Gerät lesen darf nur, wer das Recht „Import ausführen“ oder „Import verwalten“ hat – ohne live kommen die gespeicherten Werte")
	}
	if h.MaintLocked() {
		return nil, errors.New("Wartung läuft – direkt am Gerät wird gerade nicht gelesen. Ohne live kommen die gespeicherten Werte")
	}
	key := ""
	if tok, ok := mcpTokenFrom(r); ok {
		key = tok.ID
	} else if u := getUser(r); u != nil {
		key = u.ID
	}
	if !mcpRate.allow("l:"+key, time.Now(), mcpIOLivePerMinute) {
		return nil, fmt.Errorf("Zu oft direkt am Gerät gelesen – höchstens %d je Minute. Bitte kurz warten oder ohne live fragen", mcpIOLivePerMinute)
	}
	if _, busy := mcpIOLiveBusy.LoadOrStore(c.ID, true); busy {
		return nil, errors.New("An dieser Verbindung wird gerade schon direkt gelesen – bitte kurz warten")
	}
	tok, _ := mcpTokenFrom(r)
	componentLog("mcp").Info().Str("schluessel", tok.Prefix).Str("verbindung", c.ID).Str("art", c.Kind).Msg("mcp live lesen")
	return func() { mcpIOLiveBusy.Delete(c.ID) }, nil
}

// mcpIOSources: offene Quellwerte – gespeichert oder (live) direkt am Gerät.
func (h *Handler) mcpIOSources(r *http.Request, c *copilotConn, live bool) (sourceSet, error) {
	if !live {
		return h.storedQuerySources(r.Context(), c.ID, c.Kind), nil
	}
	release, err := h.mcpIOLive(r, c)
	if err != nil {
		return sourceSet{}, err
	}
	defer release()
	limit := mcpIOLiveLimit
	if c.Kind == "opcua" {
		limit = mcpIOOPCUALimit
	}
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	return h.mappingSources(ctx, c.ID, c.Kind, c.Config), nil
}

// ── Werkzeuge ───────────────────────────────────────────────

func mcpIOConnections(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	var dirs []string
	for _, d := range []string{"import", "export"} {
		if want := a.Str("direction"); (want == "" || want == d) && h.canConnectionRead(r, d) {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return "", errors.New("Die Person darf keine Verbindungen dieser Richtung sehen")
	}
	if h.db == nil {
		return "", errors.New("Datenbank nicht verfügbar")
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT c.id::text, c.direction, c.kind, c.name, c.enabled,
		       c.last_check IS NOT NULL AND jsonb_typeof(c.last_check) = 'object',
		       CASE WHEN jsonb_typeof(c.last_check->'ok') = 'number' THEN (c.last_check->>'ok')::int ELSE 0 END,
		       CASE WHEN jsonb_typeof(c.last_check->'warn') = 'number' THEN (c.last_check->>'warn')::int ELSE 0 END,
		       CASE WHEN jsonb_typeof(c.last_check->'fail') = 'number' THEN (c.last_check->>'fail')::int ELSE 0 END,
		       COALESCE(to_char(c.last_check_at, 'DD.MM.YYYY HH24:MI'), '')
		FROM import_export_connections c
		WHERE c.direction = ANY($1::text[])
		ORDER BY c.direction DESC, c.kind, c.name`, dirs)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	type check struct {
		Am       string `json:"am,omitempty"`
		OK       int    `json:"in_ordnung"`
		Warn     int    `json:"warnungen"`
		Fehler   int    `json:"fehler"`
		Ergebnis string `json:"ergebnis"`
	}
	type row struct {
		ID          string `json:"connection_id"`
		Richtung    string `json:"richtung"`
		Art         string `json:"art"`
		ArtName     string `json:"art_name"`
		Name        string `json:"name"`
		Aktiv       bool   `json:"aktiv"`
		Zuordnungen int    `json:"zuordnungen"`
		Pruefung    *check `json:"letzte_pruefung,omitempty"`
		Hinweis     string `json:"hinweis,omitempty"`
	}
	list := []row{}
	for rows.Next() {
		var v row
		var has bool
		var c check
		if err := rows.Scan(&v.ID, &v.Richtung, &v.Art, &v.Name, &v.Aktiv, &has, &c.OK, &c.Warn, &c.Fehler, &c.Am); err != nil {
			return "", err
		}
		v.ArtName = connectionKindLabel(v.Richtung, v.Art)
		if has {
			c.Ergebnis = "in Ordnung"
			switch {
			case c.Fehler > 0:
				c.Ergebnis = "Fehler"
			case c.Warn > 0:
				c.Ergebnis = "Warnungen"
			}
			v.Pruefung = &c
		}
		switch {
		case v.Richtung == "import" && v.Art == calc.Kind:
			v.Hinweis = "eingebaut: berechnete Werte – calc_values und calc_inputs"
		case v.Richtung == "export" && v.Art == efficioKind:
			v.Hinweis = "Efficio-Ausgabe der Energiedaten – Felder kommen von den Messstellen, nicht über io_mappings_create"
		case v.Richtung == "export" && v.Art == fleetKind:
			v.Hinweis = "Tagesdatei der Betriebsmittel – Zeilen kommen von den Geräten und Fahrzeugen, nicht über io_mappings_create"
		}
		list = append(list, v)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	rows.Close()
	counts, err := h.mcpIOMappingCounts(r, dirs)
	if err != nil {
		return "", err
	}
	for i := range list {
		list[i].Zuordnungen = counts[list[i].ID]
	}
	return mcpIOOut(nil, map[string]any{"verbindungen": list})
}

// mcpIOMappingCounts: Zahl der Zuordnungen je Verbindung – nur über Anlagen, die die
// Person mit dem Leserecht der Richtung sehen darf (wie io_mappings: Import über die
// Anlage der Zuordnung, Export über die Anlage des Importwerts). Sonst ließe sich aus
// dem Vergleich mit io_mappings die Zahl fremder Zuordnungen ablesen.
func (h *Handler) mcpIOMappingCounts(r *http.Request, dirs []string) (map[string]int, error) {
	rows, err := h.db.Query(r.Context(), `
		SELECT 'import', m.connection_id::text, COALESCE(m.infrastructure_id::text, ''), count(*)
		FROM import_mappings m
		WHERE 'import' = ANY($1::text[]) AND m.connection_id IS NOT NULL
		GROUP BY 2, 3
		UNION ALL
		SELECT 'export', e.connection_id::text, COALESCE(im.infrastructure_id::text, ''), count(*)
		FROM export_mappings e
		JOIN import_mappings im ON im.id = e.import_mapping_id
		WHERE 'export' = ANY($1::text[])
		GROUP BY 2, 3`, dirs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type part struct {
		dir, conn, infra string
		n                int
	}
	var parts []part
	ids := map[string][]string{}
	for rows.Next() {
		var p part
		if err := rows.Scan(&p.dir, &p.conn, &p.infra, &p.n); err != nil {
			return nil, err
		}
		parts = append(parts, p)
		ids[p.dir] = append(ids[p.dir], p.infra)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	allow := h.mcpIOReadAllow(r)
	see := map[string]map[string]bool{}
	for dir, list := range ids {
		see[dir] = allow(dir+".read", list)
	}
	out := map[string]int{}
	for _, p := range parts {
		if see[p.dir][p.infra] {
			out[p.conn] += p.n
		}
	}
	return out, nil
}

func mcpIOSourceValues(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	c, err := h.mcpIOConn(r, a.Str("connection_id"))
	if err != nil {
		return "", err
	}
	if c.Kind == calc.Kind {
		return "", errMCPIOCalc
	}
	if c.Direction != "import" {
		return "", errors.New("Quellwerte gibt es nur bei Import-Verbindungen – für einen Export io_export_sources nehmen")
	}
	live := a.Bool("live")
	set, err := h.mcpIOSources(r, c, live)
	if err != nil {
		return mcpIORedact(c.Config, "", err)
	}
	ws := strings.Fields(a.Str("query"))
	max := a.Int("limit", 200, 1, maxBulkMappings)
	type row struct {
		Ref      string `json:"source_ref"`
		Name     string `json:"name"`
		Beispiel string `json:"beispiel,omitempty"`
	}
	list := []row{}
	more := 0
	for _, s := range set.Sources {
		if !matchWords(s.Label+" "+s.Ref, ws) {
			continue
		}
		if len(list) >= max {
			more++
			continue
		}
		// Beispielwerte sind schon gekürzt (mapping_sources.go) – ein Geheimnis an der
		// Kürzungsgrenze fände das Schwärzen in mcpIOOut nicht mehr.
		list = append(list, row{s.Ref, s.Label, redactSecretTail(s.Sample, c.Config)})
	}
	quelle := "gespeichert"
	if live {
		quelle = "live"
	}
	return mcpIOOut(c.Config, map[string]any{"quellwerte": list, "weitere": more, "quelle": quelle, "hinweise": set.Hints,
		"erklaerung": "Nur Quellwerte, die noch nicht zugeordnet sind. Schon Zugeordnetes zeigt io_mappings."})
}

func mcpIOAssetTree(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	dir := a.Str("direction")
	if dir == "" {
		dir = "import"
		if !h.canConnectionRead(r, "import") {
			dir = "export"
		}
	}
	if dir != "import" && dir != "export" {
		return "", errors.New("direction ist import oder export")
	}
	if !h.canConnectionRead(r, dir) {
		return "", errors.New("Die Person darf keine Verbindungen dieser Richtung sehen")
	}
	if h.db == nil {
		return "", errors.New("Datenbank nicht verfügbar")
	}
	all, err := h.assetList(r.Context())
	if err != nil {
		return "", err
	}
	ws := strings.Fields(a.Str("query"))
	var match []mapsuggest.Asset
	for _, x := range all {
		if matchWords(x.Path, ws) {
			match = append(match, x)
		}
	}
	ids := make([]string, len(match))
	for i, x := range match {
		ids[i] = x.ID
	}
	see := h.mcpIOAllowed(r, dir+".read", ids)
	edit := h.mcpIOAllowed(r, dir+".write", ids)
	type row struct {
		ID       string `json:"infrastructure_id"`
		Pfad     string `json:"pfad"`
		Zuordnen bool   `json:"zuordnen"`
	}
	max := a.Int("limit", mcpIOAssetDefault, 1, mcpIOAssetMax)
	list := []row{}
	more := 0
	for _, x := range match {
		if !see[x.ID] && !edit[x.ID] {
			continue
		}
		if len(list) >= max {
			more++
			continue
		}
		list = append(list, row{x.ID, x.Path, edit[x.ID]})
	}
	return jsonOut(map[string]any{"anlagen": list, "weitere": more})
}

func mcpIOSuggest(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	c, err := h.mcpIOConn(r, a.Str("connection_id"))
	if err != nil {
		return "", err
	}
	if c.Kind == calc.Kind {
		return "", errMCPIOCalc
	}
	if c.Direction == "export" && c.Kind == efficioKind {
		return "", errors.New("Die Efficio-Ausgabe hat keine Felder zum Zuordnen – ihre Werte kommen von den Messstellen der Energiedaten")
	}
	if c.Direction == "export" && c.Kind == fleetKind {
		return "", errMCPIOFleet
	}
	if !c.CanWrite {
		return "", errors.New("Vorschläge gibt es nur für Personen, die an dieser Verbindung Zuordnungen anlegen dürfen")
	}
	max := a.Int("limit", 200, 1, maxBulkMappings)
	if c.Direction == "import" {
		set, err := h.mcpIOSources(r, c, a.Bool("live"))
		if err != nil {
			return mcpIORedact(c.Config, "", err)
		}
		assets, err := h.mcpIOAssets(r, "import.write")
		if err != nil {
			return "", err
		}
		v := buildImportSuggestions(c.ID, set, assets)
		type row struct {
			Ref      string `json:"source_ref"`
			Quelle   string `json:"quelle"`
			Beispiel string `json:"beispiel,omitempty"`
			AnlageID string `json:"infrastructure_id,omitempty"`
			Anlage   string `json:"anlage,omitempty"`
			Name     string `json:"name"`
			Notiz    string `json:"note,omitempty"`
			Gefunden bool   `json:"anlage_gefunden"`
		}
		list := []row{}
		more := 0
		for _, s := range v.Rows {
			if len(list) >= max {
				more++
				continue
			}
			list = append(list, row{s.Ref, s.Label, redactSecretTail(s.Sample, c.Config), s.AssetID, s.AssetPath, s.Name, s.Note, s.Checked})
		}
		return mcpIOOut(c.Config, map[string]any{"vorschlaege": list, "weitere": more, "hinweise": v.Hints,
			"erklaerung": "Vorschläge nach Namen, Anlagennummer und Einheit; nur Anlagen, an denen die Person zuordnen darf. Ohne gefundene Anlage bitte selbst eine aus io_asset_tree wählen. Angelegt wird erst mit io_mappings_create."})
	}
	sources, err := h.availableExportSources(r.Context())
	if err != nil {
		return "", err
	}
	existing, err := h.exportMappings(r.Context(), c.ID)
	if err != nil {
		return "", err
	}
	exported := map[string]bool{}
	for _, e := range existing {
		exported[e.ImportMappingID] = true
	}
	ids := make([]string, 0, len(sources))
	for _, s := range sources {
		ids = append(ids, s.InfrastructureID)
	}
	// Vorschläge zeigen Beispielwert und Herkunft des Importwerts: nur an Anlagen, an
	// denen die Person Felder anlegen (export.write) und Importwerte sehen darf
	// (import.read) – wie io_export_sources.
	allow := h.mcpIOReadAllow(r)
	ok := allow("export.write", ids)
	see := allow("import.read", ids)
	allowed := sources[:0]
	for _, s := range sources {
		if ok[s.InfrastructureID] && see[s.InfrastructureID] {
			allowed = append(allowed, s)
		}
	}
	v := buildExportSuggestions(c.ID, allowed, exported)
	// Beispielwert neu aus dem vollen letzten Wert: erst schwärzen, dann kürzen.
	lastValue := make(map[string]string, len(allowed))
	for _, s := range allowed {
		lastValue[s.ID] = s.LastValue
	}
	type row struct {
		ID     string `json:"import_mapping_id"`
		Feld   string `json:"field_name"`
		Anlage string `json:"anlage"`
		Wert   string `json:"wert"`
		Herk   string `json:"verbindung,omitempty"`
		Bsp    string `json:"beispiel,omitempty"`
	}
	list := []row{}
	more := 0
	for _, s := range v.Rows {
		if len(list) >= max {
			more++
			continue
		}
		sample := redactSecretTail(s.Sample, c.Config)
		if full, ok := lastValue[s.ImportMappingID]; ok {
			sample = redactedSample(full, c.Config)
		}
		list = append(list, row{s.ImportMappingID, s.FieldName, s.AssetPath, s.Label, s.From, sample})
	}
	return mcpIOOut(c.Config, map[string]any{"vorschlaege": list, "weitere": more, "hinweise": v.Hints,
		"erklaerung": "Noch nicht exportierte Werte mit einem Feldnamen aus Anlage und Bezeichnung. Angelegt wird erst mit io_mappings_create."})
}

// mcpIOCalc: calc_values / calc_inputs an der eingebauten Verbindung „Berechnete Werte“.
func mcpIOCalc(name string) func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	return func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
		a, err := mcpParseArgs(args)
		if err != nil {
			return "", err
		}
		if h.db == nil {
			return "", errors.New("Datenbank nicht verfügbar")
		}
		var id string
		if err := h.db.QueryRow(r.Context(), `SELECT id::text FROM import_export_connections WHERE direction = 'import' AND kind = $1 ORDER BY created_at LIMIT 1`, calc.Kind).Scan(&id); err != nil {
			if isNoRows(err) {
				return "", errors.New("Die eingebaute Verbindung „Berechnete Werte“ fehlt")
			}
			return "", err
		}
		c, err := h.buildCopilotConn(r.Context(), r, "import", id)
		if err != nil {
			return "", err
		}
		in := map[string]any{"query": a.Str("query")}
		if a.Has("limit") {
			in["limit"] = float64(a.Int("limit", 50, 1, 200))
		}
		c.ReadAllow = h.mcpIOReadAllow(r)
		out, known, err := c.exec(r.Context(), h.mcpIOData(r), name, in)
		if !known {
			return "", errors.New("Werkzeug unbekannt")
		}
		return out, err
	}
}

// mcpIONote: Notiz mit Einheit und Herkunft „über KI-Zugang (Schlüssel …)“, höchstens
// 500 Zeichen – gekürzt wird die Angabe der KI, nie die Herkunft.
func mcpIONote(note, unit, prefix string) string {
	tag := "über KI-Zugang"
	if prefix = strings.TrimSpace(prefix); prefix != "" {
		tag += " (Schlüssel " + prefix + ")"
	}
	note = strings.TrimSpace(note)
	if unit = strings.TrimSpace(unit); unit != "" && !strings.Contains(strings.ToLower(note), strings.ToLower(unit)) {
		if note != "" {
			note += " · "
		}
		note += "Einheit " + unit
	}
	if note == "" {
		return tag
	}
	room := mcpIONoteMax - len([]rune(tag)) - len([]rune(" · "))
	if rs := []rune(note); len(rs) > room {
		note = strings.TrimSpace(string(rs[:room-1])) + "…"
	}
	return note + " · " + tag
}

func mcpIOMappingsCreate(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	c, err := h.mcpIOConn(r, a.Str("connection_id"))
	if err != nil {
		return "", err
	}
	switch {
	case c.Kind == calc.Kind:
		return "", errMCPIOCalc
	case c.Direction == "export" && c.Kind == efficioKind:
		return "", errors.New("An der Efficio-Ausgabe legt man keine Felder an – ihre Werte kommen von den Messstellen der Energiedaten")
	case c.Direction == "export" && c.Kind == fleetKind:
		return "", errMCPIOFleet
	case !h.canConnectionWrite(r, c.Direction) || !c.CanWrite:
		return "", errors.New("Die Person darf an dieser Verbindung keine Zuordnungen anlegen")
	case h.MaintLocked():
		return "", errors.New(errMaintApply)
	}
	raw, _ := a["rows"].([]any)
	switch {
	case len(raw) == 0:
		return "", errors.New("rows fehlt oder ist leer")
	case len(raw) > maxBulkMappings:
		return "", fmt.Errorf("Höchstens %d Zeilen auf einmal", maxBulkMappings)
	}
	tok, _ := mcpTokenFrom(r)
	u := getUser(r)
	uid := ""
	if u != nil {
		uid = u.ID
	}

	res := bulkResult{Errors: []bulkError{}}
	var index []int // Zeile der Eingabe je übergebener Zeile
	var run mcpIORun
	if c.Direction == "import" {
		var items []importMappingCreateInput
		for i, x := range raw {
			m, ok := x.(map[string]any)
			if !ok {
				res.fail(i, "Zeile ist kein Objekt")
				continue
			}
			row := mcpArgs(m)
			infra := mcpIOID(row.Str("infrastructure_id"))
			unit := row.Str("unit")
			switch {
			case infra != "" && !copilotConnIDRe.MatchString(infra):
				res.fail(i, "infrastructure_id ist keine ID – die IDs nennt io_asset_tree")
				continue
			case len([]rune(unit)) > mcpIOUnitMax:
				res.fail(i, fmt.Sprintf("Einheit höchstens %d Zeichen", mcpIOUnitMax))
				continue
			case len([]rune(row.Str("note"))) > 400:
				res.fail(i, "Notiz höchstens 400 Zeichen")
				continue
			}
			items = append(items, importMappingCreateInput{SourceRef: row.Str("source_ref"), InfrastructureID: infra,
				Name: row.Str("name"), Note: mcpIONote(row.Str("note"), unit, tok.Prefix)})
			index = append(index, i)
		}
		run = h.mcpIOEachRow(&res, index, func(j int) bulkResult {
			return h.bulkImportMappings(r.Context(), c.ID, uid, items[j:j+1], c.Allow)
		})
		if res.Created > 0 {
			h.reconcileMqttConsumer(c.ID)
			h.reconcileQueryPolls(context.WithoutCancel(r.Context()), c.ID)
		}
	} else {
		var items []exportMappingCreateInput
		for i, x := range raw {
			m, ok := x.(map[string]any)
			if !ok {
				res.fail(i, "Zeile ist kein Objekt")
				continue
			}
			row := mcpArgs(m)
			src := mcpIOID(row.Str("import_mapping_id"))
			switch {
			case src != "" && !copilotConnIDRe.MatchString(src):
				res.fail(i, "import_mapping_id ist keine ID – die IDs nennt io_export_sources")
				continue
			case len([]rune(row.Str("note"))) > 400:
				res.fail(i, "Notiz höchstens 400 Zeichen")
				continue
			}
			items = append(items, exportMappingCreateInput{ImportMappingID: src, FieldName: row.Str("field_name"),
				Note: mcpIONote(row.Str("note"), "", tok.Prefix)})
			index = append(index, i)
		}
		// Eingeschaltet geht ein neues Feld beim nächsten Lauf hinaus: dann nur als Vorschlag.
		var enabled bool
		if err := h.db.QueryRow(r.Context(), `SELECT enabled FROM import_export_connections WHERE id = $1::uuid`, c.ID).Scan(&enabled); err != nil {
			return "", errors.New(h.errText(r, err))
		}
		if enabled {
			return h.mcpIOProposeExport(r, c.ID, c.Config, c.Allow, items, index, &res)
		}
		// Ein direkt angegebener Importwert geht beim nächsten Lauf hinaus – nur, wenn die
		// Person ihn auch sehen darf (import.read an seiner Anlage, wie io_export_sources).
		// Geprüft je Zeile unmittelbar vor dem Schreiben, mit der Anlage, die der
		// Importwert dann hat (nicht einmal für den ganzen Stapel vorab).
		run = h.mcpIOEachRow(&res, index, func(j int) bulkResult {
			one := []exportMappingCreateInput{items[j]}
			keep, _, deny, err := h.mcpIOExportReadable(r, one, []int{0})
			switch {
			case err != nil:
				return bulkResult{Errors: []bulkError{{Error: "Importwert konnte nicht geprüft werden"}}}
			case deny[0] || len(keep) == 0:
				return bulkResult{Errors: []bulkError{{Error: "Diesen Importwert darf die Person nicht sehen"}}}
			}
			// Bis die Zeile steht, lässt sich die Verbindung nicht einschalten.
			ctx := context.WithoutCancel(r.Context())
			tx, err := h.db.Begin(ctx)
			if err != nil {
				return bulkResult{Errors: []bulkError{{Error: "Verbindung konnte nicht geprüft werden"}}}
			}
			defer tx.Rollback(ctx) //nolint:errcheck
			var on bool
			if err := tx.QueryRow(ctx, `SELECT enabled FROM import_export_connections WHERE id = $1::uuid FOR SHARE`, c.ID).Scan(&on); err != nil || on {
				return bulkResult{Errors: []bulkError{{Error: "Die Verbindung wurde inzwischen eingeschaltet – bitte erneut aufrufen, dann entsteht ein Vorschlag"}}}
			}
			got := h.bulkExportMappings(r.Context(), c.ID, uid, keep, c.Allow)
			if err := tx.Commit(ctx); err != nil {
				componentLog("mcp").Warn().Err(err).Msg("export-zuordnung: sperre lösen")
			}
			return got
		})
	}
	if res.Created > 0 {
		mcpAddRef(r, c.Direction+"_connection:"+c.ID)
	}
	type problem struct {
		Zeile int    `json:"zeile"`
		Grund string `json:"grund"`
	}
	problems := make([]problem, 0, len(res.Errors))
	for _, e := range res.Errors {
		problems = append(problems, problem{e.Index, e.Error})
	}
	if run.Aborted && len(run.Pending) == len(index) && len(res.Errors) == 0 {
		return "", errors.New(errMaintApply + " – es wurde nichts angelegt")
	}
	result := map[string]any{
		"angelegt": res.Created, "angelegte_zeilen": run.Created, "schon_vorhanden": res.Skipped, "abgelehnt": problems,
		"seite":   mcpIOLink(h, connectionBackPath(c.Direction, c.ID, "mappings", "", "")),
		"hinweis": "Zeilen zählen ab 0. Vorhandene Zuordnungen werden nie geändert oder gelöscht – das geht nur im PDH.",
	}
	if run.Aborted {
		result["abgebrochen"] = "Wartung hat begonnen (oder dieser Server ist zum Spiegel geworden) – das PDH hat danach keine Zeile mehr angelegt. Schon angelegt sind die Zeilen in angelegte_zeilen; die Zeilen in nicht_bearbeitet nach der Wartung erneut schicken."
		result["nicht_bearbeitet"] = run.Pending
	}
	return mcpIOOut(c.Config, result)
}

// mcpIOProposeExport: io_mappings_create an einer eingeschalteten Export-Verbindung. Geprüft wird
// je Zeile wie beim Anlegen; geschrieben wird erst, wenn ein Mensch den Vorschlag übernimmt.
func (h *Handler) mcpIOProposeExport(r *http.Request, connID string, config map[string]string, allow assetGuard,
	items []exportMappingCreateInput, index []int, res *bulkResult) (string, error) {
	ctx := r.Context()
	a := setupExportMappings()
	cur, err := h.setupLoad(ctx, a, h.db, connID)
	if err != nil {
		return "", h.setupErr(r, err)
	}
	have := map[string]bool{}
	list, _ := cur["fields"].([]any)
	for _, e := range list {
		have[setupStr(setupMap(e), "import_mapping_id")] = true
	}
	skipped := 0
	rows := []any{}
	for j, in := range items {
		if err := in.normalize(); err != nil {
			res.fail(index[j], err.Error())
			continue
		}
		keep, _, deny, err := h.mcpIOExportReadable(r, []exportMappingCreateInput{in}, []int{0})
		if err != nil {
			res.fail(index[j], "Importwert konnte nicht geprüft werden")
			continue
		}
		if deny[0] || len(keep) == 0 {
			res.fail(index[j], "Diesen Importwert darf die Person nicht sehen")
			continue
		}
		asset, err := h.exportSourceAsset(ctx, in.ImportMappingID)
		if err != nil {
			res.fail(index[j], errExportSourceGone)
			continue
		}
		if !allow(asset) {
			res.fail(index[j], errAssetDenied)
			continue
		}
		if have[in.ImportMappingID] {
			skipped++
			continue
		}
		have[in.ImportMappingID] = true
		rows = append(rows, map[string]any{"import_mapping_id": in.ImportMappingID, "field_name": in.FieldName, "note": in.Note})
	}
	type problem struct {
		Zeile int    `json:"zeile"`
		Grund string `json:"grund"`
	}
	problems := make([]problem, 0, len(res.Errors))
	for _, e := range res.Errors {
		problems = append(problems, problem{e.Index, e.Error})
	}
	result := map[string]any{"angelegt": 0, "schon_vorhanden": skipped, "abgelehnt": problems}
	if len(rows) > 0 {
		p := setupProposal{Area: a.Key, ID: connID, Title: setupTitle(a, cur), Stand: setupStand(cur),
			Changes: []setupProposalChange{{Field: "fields", Old: cur["fields"], New: rows}}}
		pid, err := h.setupStoreProposal(r, a, p)
		if err != nil {
			return "", err
		}
		result["vorgeschlagen"] = len(rows)
		result["vorschlag"] = mcpIOLink(h, "/ki-vorschlag/"+pid)
		result["hinweis"] = "Die Verbindung ist eingeschaltet: nichts angelegt. Ein Mensch übernimmt den Vorschlag im PDH unter „KI-Vorschläge“ (7 Tage gültig). Zeilen zählen ab 0."
	}
	return mcpIOOut(config, result)
}

// mcpIOExportReadable: behält nur Zeilen, deren Importwert (import_mapping_id) an
// einer Anlage liegt, an der die Person import.read hat. deny nennt die abgelehnten
// Zeilen der Eingabe. Unbekannte IDs bleiben – die meldet der Schreibhelfer.
func (h *Handler) mcpIOExportReadable(r *http.Request, items []exportMappingCreateInput, index []int) ([]exportMappingCreateInput, []int, map[int]bool, error) {
	deny := map[int]bool{}
	ids := []string{}
	for _, it := range items {
		if it.ImportMappingID != "" {
			ids = append(ids, it.ImportMappingID)
		}
	}
	if len(ids) == 0 {
		return items, index, deny, nil
	}
	if h.db == nil {
		return nil, nil, nil, errors.New("Datenbank nicht verfügbar")
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, COALESCE(infrastructure_id::text, '') FROM import_mappings WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, nil, nil, err
	}
	infraOf := map[string]string{}
	for rows.Next() {
		var id, infra string
		if err := rows.Scan(&id, &infra); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		infraOf[strings.ToLower(id)] = infra
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	infras := make([]string, 0, len(infraOf))
	for _, infra := range infraOf {
		infras = append(infras, infra)
	}
	see := h.mcpIOReadAllow(r)("import.read", infras)
	keepItems := items[:0]
	keepIndex := index[:0]
	for j, it := range items {
		if infra, known := infraOf[strings.ToLower(it.ImportMappingID)]; known && !see[infra] {
			deny[index[j]] = true
			continue
		}
		keepItems = append(keepItems, it)
		keepIndex = append(keepIndex, index[j])
	}
	return keepItems, keepIndex, deny, nil
}

// mcpIORun: Verlauf von io_mappings_create – welche Zeilen der Eingabe angelegt wurden
// und welche nach Beginn einer Wartung nicht mehr bearbeitet wurden.
type mcpIORun struct {
	Created []int
	Pending []int
	Aborted bool
}

// mcpIOBeforeRowHook: nur für Tests – läuft vor jeder Zeile von mcpIOEachRow (Zeile
// der Eingabe), nach der Prüfung der Wartungssperre.
var mcpIOBeforeRowHook func(row int)

// mcpIOEachRow: legt die Zeilen einzeln an und prüft vor jeder Zeile die
// Wartungssperre und den Spiegel – wie die Hintergrunddienste (MaintLocked), nur je
// Zeile statt einmal vorher. Beginnt die Wartung mitten im Stapel, bricht der Lauf ab; was bis dahin
// angelegt ist, bleibt (jede Zeile ist eine eigene Anlage, wie im PDH) und steht im
// Ergebnis. index: Zeile der Eingabe je übergebener Zeile; one legt Zeile j an.
func (h *Handler) mcpIOEachRow(res *bulkResult, index []int, one func(j int) bulkResult) mcpIORun {
	run := mcpIORun{Created: []int{}}
	for j := range index {
		if h.MaintLocked() || h.Mirror().On {
			run.Aborted = true
			run.Pending = append([]int{}, index[j:]...)
			break
		}
		if mcpIOBeforeRowHook != nil {
			mcpIOBeforeRowHook(index[j])
		}
		got := one(j)
		res.Created += got.Created
		res.Skipped += got.Skipped
		if got.Created > 0 {
			run.Created = append(run.Created, index[j])
		}
		for _, e := range got.Errors {
			res.fail(index[j], e.Error)
		}
	}
	return run
}

// mcpIOID: eine ID aus den Argumenten der KI in der Schreibweise der Datenbank
// (id::text liefert Kleinbuchstaben). Die Formatprüfung nimmt auch Großbuchstaben an;
// ohne Angleichen fände der Vergleich in Listen und Nachschlagetabellen die ID nicht, und
// eine Prüfung „nur für bekannte IDs“ ließe sie als unbekannt durch. Keine ID: unverändert.
func mcpIOID(s string) string {
	s = strings.TrimSpace(s)
	if copilotConnIDRe.MatchString(s) {
		return strings.ToLower(s)
	}
	return s
}

// mcpIOLink: Adresse einer PDH-Seite – mit der öffentlichen Adresse aus den
// Einstellungen (PDH_PUBLIC_URL), sonst nur der Pfad (nie aus dem Host-Kopf).
func mcpIOLink(h *Handler, path string) string {
	if base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/"); base != "" {
		return base + path
	}
	return path
}
