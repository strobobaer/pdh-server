package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94): Fremddatenbanken lesen (Entwurf
// docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md, Entscheidung 2).
//
// Werkzeuge: db_tables, db_describe, db_preview, db_distinct, db_query. Alle brauchen
// mcp.read_external (RateClass "external": Protokoll, eigener Takt, nicht am Spiegel) und
// import.read; Export-Verbindungen zusätzlich export.read.
//
//   - db_preview und db_distinct bauen die Abfrage selbst: Tabellen und Spalten nur aus dem
//     gelesenen Katalog (in Anführung), der Filter läuft durch extsync.ValidateFilter.
//   - db_query nimmt frei geschriebenes SQL nur an, wenn die Verbindung nachweislich nur
//     lesen kann: SQL Server nur mit einer Anmeldung ohne Schreib-, ALTER-, CONTROL- und
//     EXECUTE-Rechte (mcpMssqlReadOnly) und ohne Namen anderer Datenbanken in der Abfrage
//     (mcpDBCheckCrossDB), MySQL ohne Namen anderer Datenbanken und nur mit einer Anmeldung, die laut SHOW GRANTS nur USAGE,
//     SELECT und SHOW VIEW hat (mcpMysqlGrantsWhy), dazu in einer READ-ONLY-Transaktion,
//     SQLite mit mode=ro. Dazu genau eine Anweisung und die erweiterte Sperrliste
//     (lexSelectSQL). Die Anmeldung wird bei jeder Abfrage frisch geprüft.
//   - Sichten liest der KI-Zugang nur, wenn ihre Definition (samt der Sichten, die sie
//     liest) keine Spalte nennt, die nach Kennwort, Token oder PIN klingt (sonst käme
//     der Wert unter einem unauffälligen Namen heraus), und nicht „*“ mit eigener
//     Spaltenliste oder über eine Tabelle mit solcher Spalte liest (mcpDBViewCheck).
//   - Jede Abfrage höchstens 10 s, höchstens 200 Zeilen, 80 Spalten, Zellen 500 Zeichen.
//     Spalten, deren Name nach Kennwort, Token, Geheimnis oder PIN klingt, werden nie
//     gelesen bzw. ihre Werte ausgeblendet, und sie dürfen in Filter und Abfrage nicht
//     vorkommen (sonst ließe sich ihr Inhalt über WHERE … LIKE erraten).
//   - Alle Texte gehen über redactSecrets mit der Konfiguration der Verbindung.

const (
	mcpDBQueryTimeout = 10 * time.Second
	mcpDBMaxRows      = 200
	mcpDBMaxCols      = 80
	mcpDBMaxCell      = 500
	mcpDBMaxPreview   = 20
	mcpDBMaxDistinct  = 50
	mcpDBMaxOutput    = 256 << 10 // Antwort höchstens 256 KB
	mcpDBViewDepth    = 8         // Sichten, die Sichten lesen: so tief geprüft
	mcpDBHiddenValue  = "(ausgeblendet)"
)

// mcpDBConn: eine geöffnete Fremddatenbank.
type mcpDBConn struct {
	ID, Name, Kind, Direction string
	Cfg                       map[string]string
	DB                        *sql.DB
	// hiddenCols: geschützte Spalten (klein geschrieben) der Objekte, die die laufende
	// Abfrage liest – mcpDBRead blendet Ergebnisspalten mit diesem Namen ohne
	// Groß-/Kleinschreibung aus.
	hiddenCols map[string]bool
	// dbName: aktuelle Datenbank (MySQL, DATABASE()), gelesen mit dem Katalog. Nur
	// Objekte mit genau diesem Datenbanknamen gelten als Objekte des Katalogs.
	dbName string
}

func (c *mcpDBConn) Close() {
	if c != nil && c.DB != nil {
		_ = c.DB.Close()
	}
}

// redact: Text ohne Geheimnisse der Verbindung.
func (c *mcpDBConn) redact(s string) string {
	if c == nil {
		return s
	}
	return redactSecrets(s, c.Cfg)
}

func (c *mcpDBConn) err(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("Zeitlimit von 10 Sekunden überschritten – bitte die Abfrage enger fassen")
	}
	return errors.New(c.redact(err.Error()))
}

// mcpDBConnHook ersetzt in Tests das Laden der Verbindung aus der PDH-Datenbank.
var mcpDBConnHook func(h *Handler, r *http.Request, id string) (*mcpDBConn, error)

// mcpDBOpen lädt die Verbindung, prüft Rechte, Art und Weg und öffnet die Datenbank.
func (h *Handler) mcpDBOpen(r *http.Request, id string) (*mcpDBConn, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("connection_id fehlt")
	}
	if mcpDBConnHook != nil {
		return mcpDBConnHook(h, r, id)
	}
	if h.db == nil {
		return nil, errors.New("Verbindung nicht gefunden")
	}
	ctx := r.Context()
	c := &mcpDBConn{ID: id}
	var enabled bool
	var raw []byte
	err := h.db.QueryRow(ctx, `SELECT name, kind, direction, enabled, config FROM import_export_connections WHERE id::text = $1`, id).
		Scan(&c.Name, &c.Kind, &c.Direction, &enabled, &raw)
	if isNoRows(err) {
		return nil, errors.New("Verbindung nicht gefunden")
	}
	if err != nil {
		return nil, errors.New("Verbindung nicht lesbar")
	}
	if c.Direction == "export" && !h.canConnectionRead(r, "export") {
		return nil, errors.New("Keine Berechtigung für Export-Verbindungen (export.read)")
	}
	if !sqlBrowsableKind(c.Kind) {
		return nil, errors.New("Die Verbindung ist keine SQL-Datenbank (SQLite, MySQL, SQL Server)")
	}
	if !enabled {
		return nil, errors.New("Verbindung ist deaktiviert")
	}
	if c.Cfg, err = h.openConnJSON(raw); err != nil {
		return nil, errors.New("Kennwort der Verbindung nicht lesbar")
	}
	if ok, why := h.connRouteReady(ctx, c.Kind, c.Cfg); !ok {
		return nil, errors.New("Weg nicht bereit: " + why)
	}
	db, _, err := openSQLConnection(c.Kind, c.Cfg)
	if err != nil {
		return nil, c.err(fmt.Errorf("Datenbank nicht erreichbar: %w", err))
	}
	c.DB = db
	return c, nil
}

// ── Ausgeblendete Spalten ───────────────────────────────────

// mcpDBHiddenName: Spaltenname, der nach Kennwort, Token, Geheimnis oder PIN klingt
// (dazu authentication_string – die Kennwort-Hashes in mysql.user).
// Groß-/Kleinschreibung zählt nicht: SQL Server und MySQL lösen Namen meist ohne sie auf,
// „userpin“ trifft dieselbe Spalte wie „UserPin“. Deshalb gilt ein Teil (zwischen
// Trennzeichen) als PIN, wenn er pin/pins/pass/pw ist, auf „pin“/„pins“ endet (nicht
// „spin“) oder mit „pin“ und code/nr/nummer/no/hash bzw. Ziffern beginnt – „Spindel“,
// „Pinsel“ und „Opinion“ bleiben lesbar. Zusätzlich zerlegt nach Großbuchstaben
// („UserPinHash“ → user, pin, hash); was nur so erkannt wird, prüfen die Abfragen über den
// Katalog ohne Groß-/Kleinschreibung (mcpDBHiddenCatalog).
func mcpDBHiddenName(name string) bool {
	low := mcpDBFold(name)
	for _, s := range []string{"password", "passwort", "kennwort", "passwd", "pwd", "token", "secret", "geheim", "credential", "apikey", "api_key", "authentication_string"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	notAlnum := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	for _, p := range strings.FieldsFunc(low, notAlnum) {
		if mcpDBHiddenPart(p) {
			return true
		}
	}
	var parts []string
	var cur []rune
	prevLower := false
	for _, r := range name {
		switch {
		case notAlnum(r):
			if len(cur) > 0 {
				parts = append(parts, string(cur))
			}
			cur, prevLower = nil, false
			continue
		case unicode.IsUpper(r) && prevLower:
			parts = append(parts, string(cur))
			cur = nil
		}
		cur = append(cur, r)
		prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
	}
	if len(cur) > 0 {
		parts = append(parts, string(cur))
	}
	for _, p := range parts {
		switch mcpDBFold(p) {
		case "pin", "pins", "pass", "pw":
			return true
		}
	}
	return false
}

// mcpDBFold: Name zum Vergleichen ohne Groß-/Kleinschreibung, Akzente und Zeichenbreite
// (Unicode NFKD, Zeichen zum Kombinieren entfernt, klein; ß → ss usw.). SQL Server löst
// Namen je nach Kollation auch so auf („Kénnwort“ oder „Ｋｅｎｎｗｏｒｔ“ trifft „Kennwort“) –
// im Zweifel gilt der Name als gleich und bleibt gesperrt (Codex Runde 4).
func mcpDBFold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		switch r {
		case 'ß', 'ẞ':
			b.WriteString("ss")
			continue
		case 'æ', 'Æ':
			b.WriteString("ae")
			continue
		case 'œ', 'Œ':
			b.WriteString("oe")
			continue
		case 'ø', 'Ø':
			r = 'o'
		case 'đ', 'Đ', 'ð', 'Ð':
			r = 'd'
		case 'ł', 'Ł':
			r = 'l'
		case 'ı', 'İ':
			r = 'i'
		case 'þ', 'Þ':
			b.WriteString("th")
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// mcpDBFoldSet: Schlüssel einer Menge geschützter Namen, gefaltet wie mcpDBFold.
func mcpDBFoldSet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v {
			out[mcpDBFold(k)] = true
		}
	}
	return out
}

// mcpDBHiddenPart: ein klein geschriebener Teil eines Namens, der nach PIN oder Kennwort klingt.
func mcpDBHiddenPart(p string) bool {
	switch p {
	case "pin", "pins", "pass", "pw":
		return true
	}
	for _, suf := range []string{"pin", "pins"} {
		if strings.HasSuffix(p, suf) && !strings.HasSuffix(p, "s"+suf) {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(p, "pin"); ok {
		switch rest {
		case "code", "nr", "nummer", "no", "hash":
			return true
		}
		if rest != "" && strings.Trim(rest, "0123456789") == "" {
			return true
		}
	}
	return false
}

// mcpDBQueryForbidden: Schreibweisen in db_query, mit denen Werte ausgeblendeter Spalten
// unter anderem Namen zurückkämen (Mengen-Verknüpfung, FOR JSON/XML in SQL Server).
var mcpDBQueryForbidden = regexp.MustCompile(`(?i)\b(UNION|INTERSECT|EXCEPT|FOR\s+JSON|FOR\s+XML)\b`)

var mcpDBTokenRe = regexp.MustCompile(`[\p{L}\p{N}_@#$]+|\S`)

// mcpDBCheckQueryShape: db_query nennt Spalten einzeln – kein „*“ (auch nicht „t.*“),
// keine Mengen-Verknüpfung, kein FOR JSON/XML. COUNT(*) und Rechnungen wie „a * b“
// bleiben erlaubt. So lesen ausgeblendete Spalten (Kennwort, Token, PIN) auch nicht
// unter einem anderen Namen heraus.
func mcpDBCheckQueryShape(lx sqlLexed) error {
	if m := mcpDBQueryForbidden.FindString(lx.clean); m != "" {
		return fmt.Errorf("„%s“ ist in frei geschriebenen Abfragen nicht erlaubt – bitte eine einfache SELECT-Abfrage mit einzeln genannten Spalten", strings.ToUpper(strings.Join(strings.Fields(m), " ")))
	}
	if mcpDBHasStar(lx) {
		return errors.New("„*“ ist in frei geschriebenen Abfragen nicht erlaubt – bitte die Spalten einzeln nennen (oder db_preview nehmen, das ausgeblendete Spalten auslässt)")
	}
	return nil
}

// mcpDBHasStar: Die Abfrage liest Spalten mit „*“ oder „t.*“ (nicht COUNT(*), nicht „a * b“).
func mcpDBHasStar(lx sqlLexed) bool {
	toks := mcpDBTokenRe.FindAllString(lx.clean, -1)
	for i, t := range toks {
		if t != "*" {
			continue
		}
		prev, next := "", ""
		if i > 0 {
			prev = strings.ToUpper(toks[i-1])
		}
		if i+1 < len(toks) {
			next = strings.ToUpper(toks[i+1])
		}
		if prev == "(" && next == ")" { // COUNT(*)
			continue
		}
		switch {
		case prev == "SELECT", prev == ",", prev == ".", prev == "DISTINCT", prev == "ALL",
			next == "FROM", next == ",", next == "", next == ")":
			return true
		}
	}
	return false
}

// mcpDBNames: alle Namen einer zerlegten Abfrage – in Anführung und frei geschrieben.
func mcpDBNames(lx sqlLexed) []string {
	names := append([]string(nil), lx.idents...)
	f := func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '@' && r != '#' && r != '$'
	}
	return append(names, strings.FieldsFunc(lx.clean, f)...)
}

// mcpDBHiddenRef: erster Name, der nach Kennwort, Token oder PIN klingt ("" = keiner).
func mcpDBHiddenRef(lx sqlLexed) string {
	for _, n := range mcpDBNames(lx) {
		if mcpDBHiddenName(n) {
			return n
		}
	}
	return ""
}

// mcpDBCheckHiddenRefs: In Filter oder Abfrage darf keine ausgeblendete Spalte vorkommen.
func mcpDBCheckHiddenRefs(lx sqlLexed) error {
	if n := mcpDBHiddenRef(lx); n != "" {
		return fmt.Errorf("„%s“ klingt nach Kennwort, Token oder PIN – solche Spalten liest der KI-Zugang nicht", n)
	}
	return nil
}

// ── Gelesene Objekte ────────────────────────────────────────

// mcpDBObjRef: ein Objekt, das eine Abfrage oder Sichtdefinition liest (nach FROM, JOIN,
// APPLY oder einem Komma in der FROM-Liste, auch in Unterabfragen).
type mcpDBObjRef struct {
	Parts []string // Teile des Namens, z. B. [dbo Meldungen]
	Fn    bool     // mit „(“ dahinter: Funktion, keine Tabelle
}

func (o mcpDBObjRef) String() string { return strings.Join(o.Parts, ".") }

// mcpDBRefObjects: alle Objekte, die raw (zerlegt als lx) liest – ohne Namen aus WITH.
// ok = false, wenn sich das nicht sicher feststellen lässt (dann gilt die Abfrage bzw.
// Sicht als nicht prüfbar): die Namen in Anführung lassen sich den Platzhaltern nicht
// eindeutig zuordnen (MySQL-Text in "…", ein Name „_q_“ im Text).
func mcpDBRefObjects(raw string, lx sqlLexed) (refs []mcpDBObjRef, ok bool) {
	toks := mcpDBTokenRe.FindAllString(lx.clean, -1)
	q := 0
	for _, t := range toks {
		if t == "_q_" {
			q++
		}
	}
	if q != len(lx.idents) || strings.Contains(strings.ToLower(raw), "_q_") {
		return nil, false
	}
	val := make([]string, len(toks))
	q = 0
	for i, t := range toks {
		val[i] = t
		if t == "_q_" {
			val[i] = lx.idents[q]
			q++
		}
	}
	upper := func(i int) string {
		if i < 0 || i >= len(toks) || toks[i] == "_q_" {
			return ""
		}
		return strings.ToUpper(toks[i])
	}
	// Namen aus WITH: „name AS (“ bzw. „name (a, b) AS (“.
	cte := map[string]bool{}
	for i := range toks {
		if !mcpDBNameStart(toks[i]) {
			continue
		}
		j := i + 1
		if j < len(toks) && toks[j] == "(" {
			depth := 0
			for ; j < len(toks); j++ {
				if toks[j] == "(" {
					depth++
				} else if toks[j] == ")" {
					if depth--; depth == 0 {
						break
					}
				}
			}
			j++
		}
		if upper(j) == "AS" && j+1 < len(toks) && toks[j+1] == "(" {
			cte[strings.ToLower(val[i])] = true
		}
	}
	type level struct{ fn, from bool }
	stack := []level{{}}
	expect := false
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		up := upper(i)
		cur := &stack[len(stack)-1]
		switch {
		case t == "(":
			if expect {
				switch upper(i + 1) {
				case "SELECT", "WITH", "VALUES":
					stack = append(stack, level{})
					expect = false
				default: // „FROM (t1 JOIN t2 …)“
					stack = append(stack, level{from: true})
				}
				continue
			}
			fn := i > 0 && mcpDBNameStart(toks[i-1]) && !mcpDBSQLKeywordsBeforeParen[upper(i-1)]
			stack = append(stack, level{fn: fn})
			continue
		case t == ")":
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			expect = false
			continue
		case up == "FROM" && upper(i-1) == "DISTINCT" && (upper(i-2) == "IS" || upper(i-2) == "NOT"):
			continue // „a IS [NOT] DISTINCT FROM b“
		case up == "FROM" || up == "JOIN" || up == "STRAIGHT_JOIN" || up == "APPLY":
			if !cur.fn {
				cur.from, expect = true, true
			}
			continue
		case expect && (up == "LATERAL" || up == "ONLY"):
			continue
		case up == "SELECT": // Unterabfrage, auch direkt in einer Klammer nach einem Namen
			cur.fn, cur.from, expect = false, false, false
			continue
		case mcpDBFromEnd[up]:
			cur.from, expect = false, false
			continue
		case up == "ON" || up == "USING":
			expect = false
			continue
		case t == ",":
			expect = cur.from
			continue
		}
		if !expect || !mcpDBNameStart(t) {
			expect = false
			continue
		}
		_, j := mcpDBNameParts(toks, i)
		var parts []string
		for k := i; k < j; k++ {
			if toks[k] != "." {
				parts = append(parts, val[k])
			} else if k+1 < j && toks[k+1] == "." {
				parts = append(parts, "") // „db..t“
			}
		}
		ref := mcpDBObjRef{Parts: parts, Fn: j < len(toks) && toks[j] == "("}
		if !(len(parts) == 1 && cte[strings.ToLower(parts[0])] && !ref.Fn) {
			refs = append(refs, ref)
		}
		expect = false
		i = j - 1
	}
	return refs, true
}

// mcpDBResolveRef: Objekte des Katalogs, die ref meinen kann (leer = nicht auffindbar).
// Im Zweifel alle passenden (SQL Server ohne Schema: jedes Schema). Ein qualifizierter
// Name muss auch im Schema bzw. in der Datenbank zum Katalogeintrag passen: bei SQL
// Server das Schema, bei MySQL genau die aktuelle Datenbank (curDB), bei SQLite „main“.
// Sonst gilt das Objekt als unsichtbar – eine Sicht mit SQL SECURITY DEFINER könnte ein
// gleichnamiges Objekt einer anderen Datenbank lesen (Codex Runde 4).
func mcpDBResolveRef(kind, curDB string, tables []mcpDBTable, ref mcpDBObjRef) []mcpDBTable {
	if ref.Fn || len(ref.Parts) == 0 {
		return nil
	}
	name := ref.Parts[len(ref.Parts)-1]
	schema := ""
	if len(ref.Parts) >= 2 {
		schema = ref.Parts[len(ref.Parts)-2]
	}
	switch {
	case len(ref.Parts) > 2:
		return nil // andere Datenbank (SQL Server) bzw. nicht prüfbar
	case len(ref.Parts) == 2 && schema == "":
		return nil
	case len(ref.Parts) == 2 && kind == "mysql" && (curDB == "" || schema != curDB):
		return nil
	case len(ref.Parts) == 2 && kind == "sqlite" && !strings.EqualFold(schema, "main"):
		return nil
	case len(ref.Parts) == 2 && kind != "mssql" && kind != "mysql" && kind != "sqlite":
		return nil
	}
	var out []mcpDBTable
	for _, t := range tables {
		if !strings.EqualFold(t.Name, name) {
			continue
		}
		if kind == "mssql" && schema != "" && !strings.EqualFold(t.Schema, schema) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// mcpDBHiddenCatalog: geschützte Spalten (klein geschrieben) der gelesenen Objekte. Jedes
// gelesene Objekt muss im Katalog des Verbindungsbenutzers stehen und seine Spalten
// müssen lesbar sein – sonst Fehler (im Zweifel gesperrt). views erhält die gelesenen Sichten.
func mcpDBHiddenCatalog(ctx context.Context, c *mcpDBConn, tables []mcpDBTable, refs []mcpDBObjRef) (hidden map[string]bool, views []mcpDBTable, err error) {
	hidden = map[string]bool{}
	seen := map[string]bool{}
	for _, r := range refs {
		hits := mcpDBResolveRef(c.Kind, c.dbName, tables, r)
		if len(hits) == 0 {
			if r.Fn {
				return nil, nil, fmt.Errorf("liest „%s(…)“ – Funktionen als Quelle lassen sich nicht prüfen", r)
			}
			return nil, nil, fmt.Errorf("liest „%s“, das im Katalog dieser Anmeldung nicht auffindbar ist", r)
		}
		for _, o := range hits {
			key := o.Ref() // genaue Schreibweise: bei MySQL (lower_case_table_names=0) sind „A“ und „a“ verschiedene Objekte
			if seen[key] {
				continue
			}
			seen[key] = true
			cols, err := mcpDBObjectColumns(ctx, c, o)
			if err != nil {
				return nil, nil, fmt.Errorf("liest „%s“, deren Spalten sich nicht lesen lassen", o.Ref())
			}
			for _, n := range cols {
				if mcpDBHiddenName(n) {
					hidden[strings.ToLower(n)] = true
				}
			}
			if o.Type == "Sicht" {
				views = append(views, o)
			}
		}
	}
	return hidden, views, nil
}

// mcpDBHiddenNameIn: erster Name der Abfrage, der eine geschützte Spalte meint (ohne
// Groß-/Kleinschreibung, Akzente und Zeichenbreite – mcpDBFold).
func mcpDBHiddenNameIn(lx sqlLexed, hidden map[string]bool) string {
	if len(hidden) == 0 {
		return ""
	}
	folded := mcpDBFoldSet(hidden)
	for _, n := range mcpDBNames(lx) {
		if folded[mcpDBFold(n)] {
			return n
		}
	}
	return ""
}

// mcpDBNameStart: Wort, das ein Name sein kann (nicht Zahl, nicht Zeichen); "_q_" steht
// für einen Namen in Anführung.
func mcpDBNameStart(tok string) bool {
	if tok == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(tok)
	return unicode.IsLetter(r) || r == '_' || r == '@' || r == '#' || r == '$'
}

// mcpDBCheckCrossDB: frei geschriebene Abfragen lesen nur Tabellen der Datenbank der
// Verbindung – die Prüfung der Anmeldung und der Sichten gilt nur für sie.
//   - SQL Server: keine Namen aus drei oder vier Teilen (Datenbank.Schema.Tabelle,
//     [db].[s].[t], db..t, Server.db.s.t). Auch Spalten mit drei Teilen
//     (Schema.Tabelle.Spalte) werden abgelehnt; ein Kurzname (Alias) hilft.
//   - MySQL: keine Namen aus drei Teilen, kein zweiteiliger Name als Tabelle (nach FROM,
//     JOIN oder Komma in der FROM-Liste, auch in Unterabfragen) und kein Name der
//     Systemdatenbanken (information_schema, mysql, performance_schema, sys). Namen anderer
//     Datenbanken, die die Anmeldung sieht, prüft mcpDBCheckMysqlOtherDBs.
func mcpDBCheckCrossDB(kind string, lx sqlLexed) error {
	switch kind {
	case "mssql":
	case "mysql":
		return mcpDBCheckMysqlCrossDB(lx)
	default:
		return nil
	}
	toks := mcpDBTokenRe.FindAllString(lx.clean, -1)
	for i := 0; i < len(toks); i++ {
		if !mcpDBNameStart(toks[i]) {
			continue
		}
		parts, j := mcpDBNameParts(toks, i)
		if parts >= 3 {
			return errors.New("Namen aus drei oder mehr Teilen (z. B. Datenbank.Schema.Tabelle oder db..Tabelle) sind in frei geschriebenen Abfragen nicht erlaubt – nur Tabellen dieser Datenbank, als Schema.Tabelle; für Spalten bitte einen Kurznamen (Alias) nehmen")
		}
		i = j - 1
	}
	return nil
}

// mcpDBNameParts: Teile des Namens ab toks[i] („a.b.c“ = 3, „db..t“ = 3) und die Stelle
// danach.
func mcpDBNameParts(toks []string, i int) (parts, next int) {
	parts, j := 1, i+1
	for j < len(toks) && toks[j] == "." {
		parts++
		j++
		if j < len(toks) && toks[j] == "." { // „db..t“: leerer Teil
			continue
		}
		if j < len(toks) && mcpDBNameStart(toks[j]) {
			j++
		}
	}
	return parts, j
}

// mcpDBMysqlSystemDBs: Datenbanken, die in einer frei geschriebenen MySQL-Abfrage nie
// vorkommen dürfen.
var mcpDBMysqlSystemDBs = map[string]bool{"information_schema": true, "mysql": true, "performance_schema": true, "sys": true}

const mcpDBMysqlCrossDBMsg = "Bei MySQL lesen frei geschriebene Abfragen nur Tabellen dieser Datenbank – bitte Tabellen ohne Datenbanknamen schreiben (nicht datenbank.tabelle)"

// mcpDBSQLKeywordsBeforeParen: Wörter, nach denen „(“ eine Unterabfrage oder Liste
// beginnt und keinen Funktionsaufruf.
var mcpDBSQLKeywordsBeforeParen = map[string]bool{"IN": true, "EXISTS": true, "FROM": true, "JOIN": true, "STRAIGHT_JOIN": true,
	"AS": true, "ANY": true, "ALL": true, "SOME": true, "ON": true, "WHERE": true, "AND": true, "OR": true, "NOT": true,
	"SELECT": true, "LATERAL": true, "USING": true, "VALUES": true, "HAVING": true, "WITH": true, "THEN": true, "ELSE": true, "WHEN": true}

// mcpDBFromEnd: Wörter, die eine FROM-Liste beenden. ON und USING beenden sie nicht – nach
// der Bedingung kann ein Komma weitere Tabellen anhängen.
var mcpDBFromEnd = map[string]bool{"WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true,
	"UNION": true, "WINDOW": true, "SELECT": true, "INTO": true, "FOR": true, "LOCK": true, "PARTITION": true}

func mcpDBCheckMysqlCrossDB(lx sqlLexed) error {
	for _, n := range mcpDBNames(lx) {
		if mcpDBMysqlSystemDBs[strings.ToLower(n)] {
			return fmt.Errorf("„%s“ ist eine Systemdatenbank – %s", n, mcpDBMysqlCrossDBMsg)
		}
	}
	toks := mcpDBTokenRe.FindAllString(lx.clean, -1)
	type level struct{ fn, from bool }
	stack := []level{{}}
	expect := false // als Nächstes kommt ein Tabellenname
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		up := strings.ToUpper(t)
		cur := &stack[len(stack)-1]
		switch {
		case t == "(":
			fn := false
			if i > 0 && mcpDBNameStart(toks[i-1]) && !mcpDBSQLKeywordsBeforeParen[strings.ToUpper(toks[i-1])] {
				fn = true // Funktionsaufruf, z. B. EXTRACT(YEAR FROM d)
			}
			stack = append(stack, level{fn: fn})
			expect = false
			continue
		case t == ")":
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			expect = false
			continue
		case up == "FROM" || up == "JOIN" || up == "STRAIGHT_JOIN":
			if !cur.fn {
				cur.from, expect = true, true
			}
			continue
		case mcpDBFromEnd[up]:
			cur.from, expect = false, false
			continue
		case up == "ON" || up == "USING":
			expect = false // Bedingung; ein Komma danach hängt weitere Tabellen an
			continue
		case t == ",":
			expect = cur.from
			continue
		}
		if !mcpDBNameStart(t) {
			expect = false
			continue
		}
		parts, j := mcpDBNameParts(toks, i)
		if parts >= 3 || (expect && parts >= 2) {
			return errors.New(mcpDBMysqlCrossDBMsg)
		}
		expect = false
		i = j - 1
	}
	return nil
}

// mcpDBMysqlOtherDBs: Namen der anderen Datenbanken, die die Anmeldung sieht (MySQL).
func mcpDBMysqlOtherDBs(ctx context.Context, c *mcpDBConn) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpDBQueryTimeout)
	defer cancel()
	rows, err := c.DB.QueryContext(ctx, `SELECT schema_name FROM information_schema.schemata WHERE schema_name <> DATABASE()`)
	if err != nil {
		return nil, c.err(fmt.Errorf("Datenbanken des Servers nicht lesbar: %w", err))
	}
	defer rows.Close()
	out := map[string]bool{}
	for k := range mcpDBMysqlSystemDBs {
		out[k] = true
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, c.err(err)
		}
		out[strings.ToLower(n)] = true
	}
	return out, c.err(rows.Err())
}

// mcpDBCheckMysqlOtherDBs: Kein Name der Abfrage (oder einer Sichtdefinition) ist der Name
// einer anderen Datenbank – im Zweifel abgelehnt, auch wenn er nur eine Spalte meint.
func mcpDBCheckMysqlOtherDBs(lx sqlLexed, other map[string]bool) error {
	for _, n := range mcpDBNames(lx) {
		if other[strings.ToLower(n)] {
			return fmt.Errorf("„%s“ ist der Name einer anderen Datenbank – %s", n, mcpDBMysqlCrossDBMsg)
		}
	}
	return nil
}

// mcpDBCheckFilter: Filter für db_preview und db_distinct.
func mcpDBCheckFilter(kind, filter string) (string, error) {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return "", nil
	}
	if err := extsync.ValidateFilter(filter); err != nil {
		return "", err
	}
	// ValidateFilter liest nach den Regeln von SQL Server. Was andere Datenbanken anders
	// lesen, ist im Filter verboten: „#“ beginnt in MySQL einen Kommentar, „]]“ ist in
	// SQLite kein verdoppeltes Zeichen.
	switch {
	case kind == "mysql" && strings.Contains(filter, "#"):
		return "", errors.New("Filter darf bei MySQL kein „#“ enthalten")
	case kind == "sqlite" && strings.Contains(filter, "]]"):
		return "", errors.New("Filter darf bei SQLite kein „]]“ enthalten")
	}
	lx, err := sqlLex(kind, filter)
	if err != nil {
		return "", fmt.Errorf("Filter: %w", err)
	}
	// Dieselben Wörter (SELECT, UNION, xp_ …) auch im Text, wie diese Datenbank ihn liest.
	if err := extsync.CheckFilterWords(lx.clean); err != nil {
		return "", err
	}
	for _, re := range []interface{ FindString(string) string }{sqlForbidden, sqlForbiddenProc, sqlForbiddenPhrase} {
		if m := re.FindString(lx.clean); m != "" {
			return "", fmt.Errorf("Filter darf „%s“ nicht enthalten", strings.ToUpper(m))
		}
	}
	if strings.Contains(lx.clean, ";") {
		return "", errors.New("Filter darf „;“ nicht enthalten")
	}
	if err := mcpDBCheckHiddenRefs(lx); err != nil {
		return "", err
	}
	return filter, nil
}

// ── Katalog ─────────────────────────────────────────────────

type mcpDBTable struct {
	Schema string `json:"schema,omitempty"`
	Name   string `json:"name"`
	Type   string `json:"type"` // "Tabelle" oder "Sicht"
}

// Ref: wie die Tabelle in Zuordnungen und im Abgleich heißt (SQL Server mit Schema).
func (t mcpDBTable) Ref() string {
	if t.Schema != "" {
		return t.Schema + "." + t.Name
	}
	return t.Name
}

func (t mcpDBTable) quoted(kind string) string {
	if t.Schema != "" {
		return quoteIdent(kind, t.Schema) + "." + quoteIdent(kind, t.Name)
	}
	return quoteIdent(kind, t.Name)
}

func mcpDBTables(ctx context.Context, c *mcpDBConn) ([]mcpDBTable, error) {
	var q string
	switch c.Kind {
	case "mssql":
		q = `SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE FROM INFORMATION_SCHEMA.TABLES
			ORDER BY CASE WHEN TABLE_SCHEMA = 'dbo' THEN 0 ELSE 1 END, TABLE_SCHEMA, TABLE_NAME`
	case "mysql":
		q = `SELECT '', table_name, table_type FROM information_schema.tables WHERE table_schema = DATABASE() ORDER BY table_name`
	case "sqlite":
		q = `SELECT '', name, type FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`
	default:
		return nil, errors.New("Datenbankart nicht unterstützt")
	}
	ctx, cancel := context.WithTimeout(ctx, mcpDBQueryTimeout)
	defer cancel()
	rows, err := c.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, c.err(fmt.Errorf("Tabellen nicht lesbar: %w", err))
	}
	defer rows.Close()
	var out []mcpDBTable
	for rows.Next() {
		var t mcpDBTable
		if err := rows.Scan(&t.Schema, &t.Name, &t.Type); err != nil {
			return nil, c.err(err)
		}
		if strings.Contains(strings.ToUpper(t.Type), "VIEW") {
			t.Type = "Sicht"
		} else {
			t.Type = "Tabelle"
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, c.err(err)
	}
	if c.Kind == "mysql" {
		var db sql.NullString
		if err := c.DB.QueryRowContext(ctx, `SELECT DATABASE()`).Scan(&db); err != nil {
			return nil, c.err(fmt.Errorf("aktuelle Datenbank nicht lesbar: %w", err))
		}
		c.dbName = db.String
	}
	return out, nil
}

// mcpDBFindTable: Tabelle aus dem Katalog – genau, dann ohne Groß-/Kleinschreibung; bei
// SQL Server auch ohne Schema, wenn der Name eindeutig ist (dbo zuerst).
func mcpDBFindTable(tables []mcpDBTable, ref string) (mcpDBTable, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return mcpDBTable{}, errors.New("table fehlt")
	}
	for _, t := range tables {
		if t.Ref() == ref {
			return t, nil
		}
	}
	var hits []mcpDBTable
	for _, t := range tables {
		if strings.EqualFold(t.Ref(), ref) {
			hits = append(hits, t)
		}
	}
	if len(hits) == 0 {
		for _, t := range tables {
			if t.Schema != "" && strings.EqualFold(t.Name, ref) {
				hits = append(hits, t)
			}
		}
		if len(hits) > 1 && strings.EqualFold(hits[0].Schema, "dbo") {
			hits = hits[:1]
		}
	}
	switch len(hits) {
	case 0:
		return mcpDBTable{}, fmt.Errorf("Tabelle „%s“ gibt es nicht – db_tables zeigt die vorhandenen", ref)
	case 1:
		return hits[0], nil
	}
	names := make([]string, len(hits))
	for i, t := range hits {
		names[i] = t.Ref()
	}
	return mcpDBTable{}, fmt.Errorf("„%s“ ist mehrdeutig: %s", ref, strings.Join(names, ", "))
}

type mcpDBColumn struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Nullable   bool   `json:"nullable"`
	MaxLen     int64  `json:"max_len,omitempty"`
	Key        bool   `json:"primary_key,omitempty"`
	Identity   bool   `json:"identity,omitempty"`
	Computed   bool   `json:"computed,omitempty"`
	RowVersion bool   `json:"rowversion,omitempty"`
	OnUpdate   bool   `json:"on_update_now,omitempty"` // MySQL: ON UPDATE CURRENT_TIMESTAMP
	Hidden     bool   `json:"hidden,omitempty"`
}

type mcpDBDesc struct {
	Table      string        `json:"table"`
	Type       string        `json:"type"`
	Columns    []mcpDBColumn `json:"columns"`
	PrimaryKey []string      `json:"primary_key,omitempty"`
	UniqueKeys [][]string    `json:"unique_keys,omitempty"`
	Triggers   []string      `json:"triggers,omitempty"`
	Notes      []string      `json:"hinweise,omitempty"`

	tbl    mcpDBTable
	tables []mcpDBTable // Katalog (für die Prüfung von Sichten)
}

// column: Spalte ohne Groß-/Kleinschreibung.
func (d *mcpDBDesc) column(name string) (mcpDBColumn, bool) {
	name = strings.TrimSpace(name)
	for _, c := range d.Columns {
		if c.Name == name {
			return c, true
		}
	}
	for _, c := range d.Columns {
		if strings.EqualFold(c.Name, name) {
			return c, true
		}
	}
	return mcpDBColumn{}, false
}

// mcpDBDescribe: Spalten, Schlüssel und Auslöser einer Tabelle oder Sicht.
func mcpDBDescribe(ctx context.Context, c *mcpDBConn, ref string) (*mcpDBDesc, error) {
	tables, err := mcpDBTables(ctx, c)
	if err != nil {
		return nil, err
	}
	t, err := mcpDBFindTable(tables, ref)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, mcpDBQueryTimeout)
	defer cancel()
	d := &mcpDBDesc{Table: t.Ref(), Type: t.Type, tbl: t, tables: tables}
	switch c.Kind {
	case "mssql":
		err = mcpDescribeMssql(ctx, c.DB, d)
	case "mysql":
		err = mcpDescribeMysql(ctx, c.DB, d)
	case "sqlite":
		err = mcpDescribeSqlite(ctx, c.DB, d)
	default:
		err = errors.New("Datenbankart nicht unterstützt")
	}
	if err != nil {
		return nil, c.err(fmt.Errorf("Aufbau von %s nicht lesbar: %w", t.Ref(), err))
	}
	if len(d.Columns) == 0 {
		return nil, fmt.Errorf("Tabelle „%s“ hat keine lesbaren Spalten", t.Ref())
	}
	hidden := 0
	for i := range d.Columns {
		if mcpDBHiddenName(d.Columns[i].Name) {
			d.Columns[i].Hidden = true
			hidden++
		}
		if d.Columns[i].Key {
			d.PrimaryKey = append(d.PrimaryKey, d.Columns[i].Name)
		}
	}
	if hidden > 0 {
		d.Notes = append(d.Notes, fmt.Sprintf("%d Spalte(n) mit Namen wie Kennwort/Token/PIN: Werte liest der KI-Zugang nie.", hidden))
	}
	if len(d.Triggers) > 0 {
		d.Notes = append(d.Notes, "Die Tabelle hat eigene Auslöser (Trigger): Testläufe des Abgleichs bestätigt eine Person im PDH.")
	}
	return d, nil
}

func mcpDescribeMssql(ctx context.Context, db *sql.DB, d *mcpDBDesc) error {
	if d.tbl.Type == "Tabelle" {
		dl, err := extsync.DialectFor("mssql")
		if err != nil {
			return err
		}
		ti, err := dl.Describe(ctx, db, d.tbl.Schema, d.tbl.Name)
		if err == nil {
			for _, col := range ti.Columns {
				d.Columns = append(d.Columns, mcpDBColumn{Name: col.Name, Type: col.Type, Nullable: col.Nullable, MaxLen: int64(col.MaxLen),
					Key: col.IsKey, Identity: col.IsIdentity, Computed: col.IsComputed, RowVersion: col.IsRowVersion})
			}
			d.Triggers, d.UniqueKeys = ti.Triggers, ti.UniqueKeys
			return nil
		}
		if !errors.Is(err, extsync.ErrNotFound) {
			return err
		}
	}
	// Sicht (oder Tabelle, die sys.tables nicht zeigt): Spalten aus sys.columns.
	rows, err := db.QueryContext(ctx,
		`SELECT c.name, ty.name, c.is_nullable, c.max_length, c.is_identity, c.is_computed
		 FROM sys.columns c
		 JOIN sys.objects o ON o.object_id = c.object_id
		 JOIN sys.schemas s ON s.schema_id = o.schema_id
		 JOIN sys.types ty ON ty.user_type_id = c.user_type_id
		 WHERE s.name = @p1 AND o.name = @p2
		 ORDER BY c.column_id`, d.tbl.Schema, d.tbl.Name)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var col mcpDBColumn
		var maxBytes int64
		if err := rows.Scan(&col.Name, &col.Type, &col.Nullable, &maxBytes, &col.Identity, &col.Computed); err != nil {
			return err
		}
		col.RowVersion = col.Type == "timestamp" || col.Type == "rowversion"
		switch {
		case maxBytes < 0:
		case col.Type == "nvarchar" || col.Type == "nchar":
			col.MaxLen = maxBytes / 2
		case col.Type == "varchar" || col.Type == "char" || col.Type == "varbinary" || col.Type == "binary":
			col.MaxLen = maxBytes
		}
		d.Columns = append(d.Columns, col)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	trows, err := db.QueryContext(ctx,
		`SELECT tr.name FROM sys.triggers tr
		 JOIN sys.objects o ON o.object_id = tr.parent_id
		 JOIN sys.schemas s ON s.schema_id = o.schema_id
		 WHERE s.name = @p1 AND o.name = @p2 ORDER BY tr.name`, d.tbl.Schema, d.tbl.Name)
	if err != nil {
		return err
	}
	defer trows.Close()
	for trows.Next() {
		var n string
		if err := trows.Scan(&n); err != nil {
			return err
		}
		d.Triggers = append(d.Triggers, n)
	}
	return trows.Err()
}

func mcpDescribeMysql(ctx context.Context, db *sql.DB, d *mcpDBDesc) error {
	rows, err := db.QueryContext(ctx,
		`SELECT column_name, column_type, is_nullable, COALESCE(character_maximum_length, 0), column_key, extra
		 FROM information_schema.columns
		 WHERE table_schema = DATABASE() AND table_name = ?
		 ORDER BY ordinal_position`, d.tbl.Name)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var col mcpDBColumn
		var nullable, key, extra string
		if err := rows.Scan(&col.Name, &col.Type, &nullable, &col.MaxLen, &key, &extra); err != nil {
			return err
		}
		ex := strings.ToLower(extra)
		col.Nullable = strings.EqualFold(nullable, "YES")
		col.Key = key == "PRI"
		col.Identity = strings.Contains(ex, "auto_increment")
		col.Computed = strings.Contains(ex, "generated")
		col.OnUpdate = strings.Contains(ex, "on update")
		d.Columns = append(d.Columns, col)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	urows, err := db.QueryContext(ctx,
		`SELECT index_name, column_name FROM information_schema.statistics
		 WHERE table_schema = DATABASE() AND table_name = ? AND non_unique = 0
		 ORDER BY CASE WHEN index_name = 'PRIMARY' THEN 0 ELSE 1 END, index_name, seq_in_index`, d.tbl.Name)
	if err != nil {
		return err
	}
	defer urows.Close()
	cur, curName := []string(nil), "\x00"
	for urows.Next() {
		var idx, col string
		if err := urows.Scan(&idx, &col); err != nil {
			return err
		}
		if idx != curName {
			if len(cur) > 0 {
				d.UniqueKeys = append(d.UniqueKeys, cur)
			}
			cur, curName = nil, idx
		}
		cur = append(cur, col)
	}
	if len(cur) > 0 {
		d.UniqueKeys = append(d.UniqueKeys, cur)
	}
	if err := urows.Err(); err != nil {
		return err
	}
	trows, err := db.QueryContext(ctx,
		`SELECT trigger_name FROM information_schema.triggers
		 WHERE event_object_schema = DATABASE() AND event_object_table = ? ORDER BY trigger_name`, d.tbl.Name)
	if err != nil {
		return err
	}
	defer trows.Close()
	for trows.Next() {
		var n string
		if err := trows.Scan(&n); err != nil {
			return err
		}
		d.Triggers = append(d.Triggers, n)
	}
	return trows.Err()
}

func mcpDescribeSqlite(ctx context.Context, db *sql.DB, d *mcpDBDesc) error {
	rows, err := db.QueryContext(ctx, `SELECT name, type, "notnull", pk, hidden FROM pragma_table_xinfo(?) ORDER BY cid`, d.tbl.Name)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pkCol struct {
		name string
		pos  int
	}
	var pks []pkCol
	for rows.Next() {
		var col mcpDBColumn
		var notNull, pk, hidden int
		if err := rows.Scan(&col.Name, &col.Type, &notNull, &pk, &hidden); err != nil {
			return err
		}
		if hidden == 1 { // verborgene Spalte einer virtuellen Tabelle
			continue
		}
		col.Nullable = notNull == 0 && pk == 0
		col.Key = pk > 0
		col.Computed = hidden == 2 || hidden == 3
		if pk > 0 {
			pks = append(pks, pkCol{col.Name, pk})
		}
		d.Columns = append(d.Columns, col)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	sort.Slice(pks, func(i, j int) bool { return pks[i].pos < pks[j].pos })
	if len(pks) == 1 {
		for i := range d.Columns {
			if d.Columns[i].Name == pks[0].name && strings.EqualFold(d.Columns[i].Type, "INTEGER") {
				d.Columns[i].Identity = true // Ersatz für rowid, zählt selbst hoch
			}
		}
	}
	if len(pks) > 0 {
		k := make([]string, len(pks))
		for i, p := range pks {
			k[i] = p.name
		}
		d.UniqueKeys = append(d.UniqueKeys, k)
	}
	irows, err := db.QueryContext(ctx, `SELECT name FROM pragma_index_list(?) WHERE "unique" = 1 AND partial = 0 AND origin <> 'pk' ORDER BY seq`, d.tbl.Name)
	if err != nil {
		return err
	}
	var idx []string
	for irows.Next() {
		var n string
		if err := irows.Scan(&n); err != nil {
			irows.Close()
			return err
		}
		idx = append(idx, n)
	}
	irows.Close()
	for _, n := range idx {
		crows, err := db.QueryContext(ctx, `SELECT name FROM pragma_index_info(?) ORDER BY seqno`, n)
		if err != nil {
			return err
		}
		var k []string
		for crows.Next() {
			var c sql.NullString
			if err := crows.Scan(&c); err != nil {
				crows.Close()
				return err
			}
			k = append(k, c.String)
		}
		crows.Close()
		if len(k) > 0 {
			d.UniqueKeys = append(d.UniqueKeys, k)
		}
	}
	trows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = ? ORDER BY name`, d.tbl.Name)
	if err != nil {
		return err
	}
	defer trows.Close()
	for trows.Next() {
		var n string
		if err := trows.Scan(&n); err != nil {
			return err
		}
		d.Triggers = append(d.Triggers, n)
	}
	return trows.Err()
}

// ── Sichten ─────────────────────────────────────────────────

// mcpDBViewDef: Definition einer Sicht ("" = nicht lesbar, z. B. ohne VIEW DEFINITION
// bzw. SHOW VIEW).
func mcpDBViewDef(ctx context.Context, c *mcpDBConn, t mcpDBTable) (string, error) {
	var q string
	var arg any
	switch c.Kind {
	case "mssql":
		q, arg = `SELECT OBJECT_DEFINITION(OBJECT_ID(@p1))`, t.quoted("mssql")
	case "mysql":
		q, arg = `SELECT VIEW_DEFINITION FROM information_schema.VIEWS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?`, t.Name
	case "sqlite":
		q, arg = `SELECT sql FROM sqlite_master WHERE type = 'view' AND name = ?`, t.Name
	default:
		return "", errors.New("Datenbankart nicht unterstützt")
	}
	var def sql.NullString
	err := c.DB.QueryRowContext(ctx, q, arg).Scan(&def)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return def.String, err
}

// mcpDBViewCheck: Eine Sicht darf keine Spalte lesen, deren Name nach Kennwort, Token
// oder PIN klingt – sonst gäbe sie deren Wert unter einem unauffälligen Namen aus
// („SELECT Kennwort AS Info FROM Benutzer“). Geprüft wird der Text der Definition samt
// aller Sichten aus dem Katalog, die darin vorkommen (bis mcpDBViewDepth tief). Gesperrt
// ist eine Sicht außerdem (im Zweifel immer gesperrt),
//   - wenn ihre Definition nicht lesbar oder nicht prüfbar ist,
//   - wenn sie „*“ (auch „t.*“) liest und dabei ihre Spalten selbst benennt
//     („CREATE VIEW v (a, b) AS SELECT * …“ – so käme eine geschützte Spalte umbenannt heraus),
//   - wenn sie „*“ über eine Tabelle oder Sicht liest, die eine geschützte Spalte hat,
//   - bei SQL Server, wenn die von ihr gelesenen Spalten (sys.dm_sql_referenced_entities)
//     eine geschützte Spalte enthalten oder sich nicht ermitteln lassen,
//   - bei MySQL, wenn sie eine andere Datenbank nennt.
func mcpDBViewCheck(ctx context.Context, c *mcpDBConn, tables []mcpDBTable, t mcpDBTable) error {
	ctx, cancel := context.WithTimeout(ctx, mcpDBQueryTimeout)
	defer cancel()
	var otherDBs map[string]bool
	if c.Kind == "mysql" {
		var err error
		if otherDBs, err = mcpDBMysqlOtherDBs(ctx, c); err != nil {
			return err
		}
	}
	blocked := func(v mcpDBTable, why string) error {
		return fmt.Errorf("Die Sicht „%s“ %s – solche Sichten liest der KI-Zugang nicht", v.Ref(), why)
	}
	seen := map[string]bool{}
	var walk func(v mcpDBTable, depth int) error
	walk = func(v mcpDBTable, depth int) error {
		key := strings.ToLower(v.Ref())
		if seen[key] {
			return nil
		}
		seen[key] = true
		if depth > mcpDBViewDepth {
			return fmt.Errorf("Sicht „%s“ liest zu tief verschachtelte Sichten – der KI-Zugang liest sie nicht", t.Ref())
		}
		def, err := mcpDBViewDef(ctx, c, v)
		if err != nil {
			return c.err(fmt.Errorf("Definition der Sicht „%s“ nicht lesbar: %w", v.Ref(), err))
		}
		if strings.TrimSpace(def) == "" {
			hint := ""
			switch c.Kind {
			case "mssql":
				hint = " (die Anmeldung braucht dafür VIEW DEFINITION)"
			case "mysql":
				hint = " (die Anmeldung braucht dafür SHOW VIEW)"
			}
			return fmt.Errorf("Die Definition der Sicht „%s“ ist nicht lesbar%s – ohne Prüfung, ob sie Kennwörter oder PINs ausgibt, liest der KI-Zugang die Sicht nicht", v.Ref(), hint)
		}
		lx, err := sqlLex(c.Kind, def)
		if err != nil {
			return fmt.Errorf("Die Definition der Sicht „%s“ lässt sich nicht prüfen – der KI-Zugang liest die Sicht nicht", v.Ref())
		}
		if n := mcpDBHiddenRef(lx); n != "" {
			return fmt.Errorf("Die Sicht „%s“ liest „%s“ (klingt nach Kennwort, Token oder PIN) – solche Sichten liest der KI-Zugang nicht", t.Ref(), n)
		}
		if otherDBs != nil {
			if err := mcpDBCheckMysqlOtherDBs(lx, otherDBs); err != nil {
				return blocked(v, "liest eine andere Datenbank")
			}
		}
		star := mcpDBHasStar(lx)
		if star && mcpDBViewColumnList(lx) {
			return blocked(v, "liest „*“ und benennt ihre Spalten selbst – ob darunter ein Kennwort, Token oder PIN steckt, lässt sich nicht prüfen")
		}
		if c.Kind == "mssql" {
			cols, err := mcpDBMssqlReferencedColumns(ctx, c, v)
			if err != nil {
				return blocked(v, "lässt sich nicht prüfen (die gelesenen Spalten sind nicht ermittelbar)")
			}
			for _, n := range cols {
				if mcpDBHiddenName(n) {
					return fmt.Errorf("Die Sicht „%s“ liest „%s“ (klingt nach Kennwort, Token oder PIN) – solche Sichten liest der KI-Zugang nicht", t.Ref(), n)
				}
			}
		}
		// Jedes gelesene Objekt muss im Katalog dieser Anmeldung stehen und lesbare Spalten
		// haben (im Zweifel gesperrt): Bei MySQL kann eine Sicht mit SQL SECURITY DEFINER
		// Objekte lesen, die diese Anmeldung nicht sieht.
		refs, ok := mcpDBRefObjects(def, lx)
		if !ok {
			return blocked(v, "lässt sich nicht prüfen (Namen in Anführung nicht eindeutig)")
		}
		own := refs[:0:0]
		for _, r := range refs {
			if hits := mcpDBResolveRef(c.Kind, c.dbName, tables, r); len(hits) == 1 && strings.EqualFold(hits[0].Ref(), v.Ref()) {
				continue
			}
			own = append(own, r)
		}
		hiddenCols, refViews, err := mcpDBHiddenCatalog(ctx, c, tables, own)
		if err != nil {
			return blocked(v, err.Error())
		}
		if n := mcpDBHiddenNameIn(lx, hiddenCols); n != "" {
			return fmt.Errorf("Die Sicht „%s“ liest „%s“ (klingt nach Kennwort, Token oder PIN) – solche Sichten liest der KI-Zugang nicht", t.Ref(), n)
		}
		for _, o := range refViews {
			if err := walk(o, depth+1); err != nil {
				return err
			}
		}
		names := map[string]bool{}
		for _, n := range mcpDBNames(lx) {
			names[mcpDBFold(n)] = true
		}
		for _, o := range tables {
			if !names[mcpDBFold(o.Name)] || strings.EqualFold(o.Ref(), v.Ref()) {
				continue
			}
			if star {
				cols, err := mcpDBObjectColumns(ctx, c, o)
				if err != nil {
					return blocked(v, "liest „*“ über „"+o.Ref()+"“, deren Spalten sich nicht prüfen lassen")
				}
				for _, n := range cols {
					if mcpDBHiddenName(n) {
						return blocked(v, "liest „*“ über „"+o.Ref()+"“, die eine Spalte wie Kennwort, Token oder PIN hat")
					}
				}
			}
			if o.Type == "Sicht" {
				if err := walk(o, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(t, 0)
}

// mcpDBViewColumnList: Die Definition benennt die Spalten der Sicht selbst
// („CREATE [OR ALTER] VIEW [IF NOT EXISTS] name (a, b, …) AS …“).
func mcpDBViewColumnList(lx sqlLexed) bool {
	toks := mcpDBTokenRe.FindAllString(lx.clean, -1)
	for i := 0; i < len(toks); i++ {
		if !strings.EqualFold(toks[i], "VIEW") {
			continue
		}
		j := i + 1
		for j+2 < len(toks) && strings.EqualFold(toks[j], "IF") && strings.EqualFold(toks[j+1], "NOT") && strings.EqualFold(toks[j+2], "EXISTS") {
			j += 3
		}
		if j >= len(toks) || !mcpDBNameStart(toks[j]) {
			return false
		}
		_, j = mcpDBNameParts(toks, j)
		return j < len(toks) && toks[j] == "("
	}
	return false
}

// mcpDBMssqlReferencedColumns: Spalten, die eine Sicht in SQL Server liest (auch über „*“).
func mcpDBMssqlReferencedColumns(ctx context.Context, c *mcpDBConn, v mcpDBTable) ([]string, error) {
	rows, err := c.DB.QueryContext(ctx, `SELECT DISTINCT referenced_minor_name FROM sys.dm_sql_referenced_entities(@p1, 'OBJECT')
		WHERE referenced_minor_name IS NOT NULL`, v.quoted("mssql"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// mcpDBObjectColumns: Spaltennamen einer Tabelle oder Sicht aus dem Katalog.
func mcpDBObjectColumns(ctx context.Context, c *mcpDBConn, o mcpDBTable) ([]string, error) {
	var q string
	var args []any
	switch c.Kind {
	case "mssql":
		q, args = `SELECT c.name FROM sys.columns c JOIN sys.objects o ON o.object_id = c.object_id
			JOIN sys.schemas s ON s.schema_id = o.schema_id WHERE s.name = @p1 AND o.name = @p2`, []any{o.Schema, o.Name}
	case "mysql":
		q, args = `SELECT column_name FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ?`, []any{o.Name}
	case "sqlite":
		q, args = `SELECT name FROM pragma_table_xinfo(?)`, []any{o.Name}
	default:
		return nil, errors.New("Datenbankart nicht unterstützt")
	}
	rows, err := c.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("keine Spalten lesbar")
	}
	return out, nil
}

// mcpDBCheckQueryViews: Objekte einer frei geschriebenen Abfrage. Jedes gelesene Objekt
// muss im Katalog stehen (sonst abgelehnt); Sichten prüft mcpDBViewCheck; kein Name der
// Abfrage darf – ohne Groß-/Kleinschreibung – eine geschützte Spalte der gelesenen Objekte
// meinen. Die geschützten Spalten merkt sich c für mcpDBRead.
func mcpDBCheckQueryViews(ctx context.Context, c *mcpDBConn, q string, lx sqlLexed) error {
	tables, err := mcpDBTables(ctx, c)
	if err != nil {
		return err
	}
	refs, ok := mcpDBRefObjects(q, lx)
	if !ok {
		return errors.New("Die Abfrage lässt sich nicht prüfen – bitte Texte in einfachen Hochkommas schreiben und keinen Namen „_q_“ verwenden")
	}
	hidden, views, err := mcpDBHiddenCatalog(ctx, c, tables, refs)
	if err != nil {
		return errors.New("Die Abfrage " + err.Error() + " – der KI-Zugang liest nur Tabellen und Sichten aus db_tables")
	}
	checked := map[string]bool{}
	for _, v := range views {
		checked[strings.ToLower(v.Ref())] = true
		if err := mcpDBViewCheck(ctx, c, tables, v); err != nil {
			return err
		}
	}
	names := map[string]bool{}
	for _, n := range mcpDBNames(lx) {
		names[mcpDBFold(n)] = true
	}
	for _, t := range tables {
		if t.Type == "Sicht" && names[mcpDBFold(t.Name)] && !checked[strings.ToLower(t.Ref())] {
			if err := mcpDBViewCheck(ctx, c, tables, t); err != nil {
				return err
			}
		}
	}
	if n := mcpDBHiddenNameIn(lx, hidden); n != "" {
		return fmt.Errorf("„%s“ ist eine Spalte wie Kennwort, Token oder PIN – solche Spalten liest der KI-Zugang nicht", n)
	}
	c.hiddenCols = hidden
	return nil
}

// mcpDBCheckFilterCols: Der Filter von db_preview/db_distinct nennt keine geschützte
// Spalte der Tabelle – auch nicht in anderer Groß-/Kleinschreibung.
func mcpDBCheckFilterCols(kind, filter string, d *mcpDBDesc) error {
	if filter == "" {
		return nil
	}
	lx, err := sqlLex(kind, filter)
	if err != nil {
		return fmt.Errorf("Filter: %w", err)
	}
	hidden := map[string]bool{}
	for _, col := range d.Columns {
		if col.Hidden {
			hidden[strings.ToLower(col.Name)] = true
		}
	}
	if n := mcpDBHiddenNameIn(lx, hidden); n != "" {
		return fmt.Errorf("„%s“ klingt nach Kennwort, Token oder PIN – solche Spalten liest der KI-Zugang nicht", n)
	}
	return nil
}

// mcpDBCheckDescView: db_preview und db_distinct an einer Sicht.
func mcpDBCheckDescView(ctx context.Context, c *mcpDBConn, d *mcpDBDesc) error {
	if d.Type != "Sicht" {
		return nil
	}
	return mcpDBViewCheck(ctx, c, d.tables, d.tbl)
}

// ── Lesen ───────────────────────────────────────────────────

type mcpDBResult struct {
	Columns       []string `json:"columns"`
	Rows          [][]any  `json:"rows"`
	Truncated     bool     `json:"truncated,omitempty"`      // mehr Zeilen, als geliefert
	ColsTruncated bool     `json:"cols_truncated,omitempty"` // mehr als 80 Spalten
	Hidden        []string `json:"hidden_columns,omitempty"`
}

// mcpDBCell: Wert für die Ausgabe – Zugangsdaten der Verbindung geschwärzt, erst danach
// Text auf 500 Zeichen gekürzt (sonst bliebe ein angeschnittener Zugangswert stehen, den
// die spätere Schwärzung nicht mehr findet); Binärdaten nur als „(Binärwert, N Byte)“.
func mcpDBCell(c *mcpDBConn, v any) any {
	var s string
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		if !utf8.Valid(x) {
			return mcpDBBinary(len(x))
		}
		s = string(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case string:
		if !utf8.ValidString(x) {
			return mcpDBBinary(len(x))
		}
		s = x
	case bool, int64, float64, int32, int, float32:
		return x
	default:
		s = fmt.Sprintf("%v", x)
	}
	s = c.redact(s)
	if utf8.RuneCountInString(s) > mcpDBMaxCell {
		return string([]rune(s)[:mcpDBMaxCell]) + "…"
	}
	return s
}

// mcpDBBinary: Binärwerte gehen nie hinaus, auch nicht als Hex – darin fände die
// Schwärzung einen gespeicherten Zugangswert nicht.
func mcpDBBinary(n int) string { return fmt.Sprintf("(Binärwert, %d Byte)", n) }

// mcpDBRead führt eine fertige Leseabfrage aus: höchstens 10 s, immer zurückgerollt
// (MySQL READ ONLY), höchstens maxRows Zeilen und 80 Spalten, ausgeblendete Spalten ohne Wert.
func mcpDBRead(ctx context.Context, c *mcpDBConn, q string, args []any, maxRows int) (*mcpDBResult, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpDBQueryTimeout)
	defer cancel()
	tx, err := c.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: c.Kind == "mysql"})
	if err != nil {
		return nil, c.err(fmt.Errorf("Verbindung fehlgeschlagen: %w", err))
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, c.err(fmt.Errorf("Abfrage fehlgeschlagen: %w", err))
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, c.err(err)
	}
	res := &mcpDBResult{Rows: [][]any{}}
	n := len(cols)
	if n > mcpDBMaxCols {
		n, res.ColsTruncated = mcpDBMaxCols, true
	}
	res.Columns = cols[:n]
	hidden := make([]bool, n)
	hiddenFolded := mcpDBFoldSet(c.hiddenCols)
	for i := 0; i < n; i++ {
		if mcpDBHiddenName(cols[i]) || hiddenFolded[mcpDBFold(cols[i])] {
			hidden[i] = true
			res.Hidden = append(res.Hidden, cols[i])
		}
	}
	size := 0
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if len(res.Rows) >= maxRows || size > mcpDBMaxOutput {
			res.Truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, c.err(err)
		}
		row := make([]any, n)
		for i := 0; i < n; i++ {
			if hidden[i] {
				if vals[i] != nil {
					row[i] = mcpDBHiddenValue
				}
				continue
			}
			row[i] = mcpDBCell(c, vals[i])
			if s, ok := row[i].(string); ok {
				size += len(s) + 4
			} else {
				size += 8
			}
		}
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, c.err(err)
	}
	return res, nil
}

// mcpDBSelectExpr: Spalte für die Auswahlliste; GUIDs in SQL Server als Text.
func mcpDBSelectExpr(kind string, col mcpDBColumn) string {
	q := quoteIdent(kind, col.Name)
	if kind == "mssql" && strings.EqualFold(col.Type, "uniqueidentifier") {
		return "LOWER(CONVERT(nvarchar(36), " + q + ")) AS " + q
	}
	return q
}

// mcpDBPreviewSQL baut die Abfrage für db_preview.
func mcpDBPreviewSQL(kind string, d *mcpDBDesc, cols []mcpDBColumn, filter string, limit int) string {
	exprs := make([]string, len(cols))
	for i, col := range cols {
		exprs[i] = mcpDBSelectExpr(kind, col)
	}
	var b strings.Builder
	b.WriteString("SELECT ")
	if kind == "mssql" {
		fmt.Fprintf(&b, "TOP (%d) ", limit)
	}
	b.WriteString(strings.Join(exprs, ", "))
	b.WriteString(" FROM " + d.tbl.quoted(kind))
	if filter != "" {
		b.WriteString(" WHERE (" + filter + ")")
	}
	if len(d.PrimaryKey) > 0 {
		ks := make([]string, len(d.PrimaryKey))
		for i, k := range d.PrimaryKey {
			ks[i] = quoteIdent(kind, k)
		}
		b.WriteString(" ORDER BY " + strings.Join(ks, ", "))
	}
	if kind != "mssql" {
		fmt.Fprintf(&b, " LIMIT %d", limit)
	}
	return b.String()
}

// mcpDBDistinctSQL baut die Abfrage für db_distinct (häufigste Werte zuerst).
func mcpDBDistinctSQL(kind string, d *mcpDBDesc, col mcpDBColumn, filter string, limit int) string {
	q := quoteIdent(kind, col.Name)
	expr := q
	if kind == "mssql" && strings.EqualFold(col.Type, "uniqueidentifier") {
		expr = "LOWER(CONVERT(nvarchar(36), " + q + "))"
	}
	var b strings.Builder
	b.WriteString("SELECT ")
	if kind == "mssql" {
		fmt.Fprintf(&b, "TOP (%d) ", limit)
	}
	b.WriteString(expr + " AS wert, COUNT(*) AS anzahl FROM " + d.tbl.quoted(kind))
	if filter != "" {
		b.WriteString(" WHERE (" + filter + ")")
	}
	b.WriteString(" GROUP BY " + q + " ORDER BY COUNT(*) DESC, " + q)
	if kind != "mssql" {
		fmt.Fprintf(&b, " LIMIT %d", limit)
	}
	return b.String()
}

// ── Nur-lesen-Anmeldung (SQL Server, MySQL) ─────────────────

// mcpDBReadOnlyCheck: Darf die Anmeldung der Verbindung nur lesen? why erklärt, warum nicht.
// SQLite (mode=ro) gilt immer als nur lesend; SQL Server und MySQL werden bei jedem Aufruf
// von db_query frisch geprüft (kein Zwischenspeicher – eine Rechteänderung wirkt sofort).
// MySQL läuft zusätzlich in einer READ-ONLY-Transaktion.
func mcpDBReadOnlyCheck(ctx context.Context, c *mcpDBConn) (why string) {
	var check func(context.Context, *sql.DB) string
	switch c.Kind {
	case "mssql":
		check = mcpMssqlReadOnly
	case "mysql":
		check = mcpMysqlReadOnly
	case "sqlite":
		return ""
	default:
		return "Datenbankart nicht unterstützt."
	}
	ctx, cancel := context.WithTimeout(ctx, mcpDBQueryTimeout)
	defer cancel()
	if why = check(ctx, c.DB); why != "" {
		why = c.redact(why)
	}
	return why
}

// mcpMysqlReadOnly: Rechte der Anmeldung laut SHOW GRANTS FOR CURRENT_USER().
func mcpMysqlReadOnly(ctx context.Context, db *sql.DB) string {
	rows, err := db.QueryContext(ctx, `SHOW GRANTS FOR CURRENT_USER()`)
	if err != nil {
		return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
		}
		lines = append(lines, l)
	}
	if err := rows.Err(); err != nil {
		return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
	}
	return mcpMysqlGrantsWhy(lines)
}

var (
	mcpMysqlGrantRe  = regexp.MustCompile(`(?is)^\s*GRANT\s+(.+?)\s+ON\s+(.+?)\s+TO\s+(.+)$`)
	mcpMysqlParenRe  = regexp.MustCompile(`\([^()]*\)`)
	mcpMysqlGrantOpt = regexp.MustCompile(`(?i)\bWITH\s+GRANT\s+OPTION\b`)
)

// mcpMysqlGrantsWhy wertet die Zeilen von SHOW GRANTS aus: Erlaubt sind nur USAGE, SELECT
// (auch je Spalte) und SHOW VIEW, ohne GRANT OPTION. Alles andere – ALL, INSERT, UPDATE,
// DELETE, CREATE, DROP, ALTER, EXECUTE, FILE, SUPER, PROXY, dynamische Rechte – und jede
// Zeile, die sich so nicht lesen lässt (z. B. eine zugewiesene Rolle), gilt als „mehr als
// lesen“. Leer = nur lesen. Die Meldung nennt nur Rechte, nie den Rest der Zeile (MariaDB
// schreibt dort den Kennwort-Hash hinein).
func mcpMysqlGrantsWhy(lines []string) string {
	if len(lines) == 0 {
		return "Rechte der Anmeldung nicht prüfbar (SHOW GRANTS ohne Angaben)."
	}
	var bad []string
	seen := map[string]bool{}
	for _, l := range lines {
		m := mcpMysqlGrantRe.FindStringSubmatch(mcpMysqlParenRe.ReplaceAllString(l, ""))
		if m == nil {
			return "Die Anmeldung hat Rollen oder Rechte, die sich nicht als „nur lesen“ prüfen lassen."
		}
		if mcpMysqlGrantOpt.MatchString(m[3]) {
			return "Die Anmeldung darf Rechte weitergeben (WITH GRANT OPTION) und darf damit mehr als lesen."
		}
		for _, p := range strings.Split(m[1], ",") {
			p = strings.ToUpper(strings.Join(strings.Fields(p), " "))
			switch p {
			case "USAGE", "SELECT", "SHOW VIEW":
				continue
			}
			if !seen[p] {
				seen[p] = true
				bad = append(bad, p)
			}
		}
	}
	if len(bad) == 0 {
		return ""
	}
	sort.Strings(bad)
	if len(bad) > 5 {
		bad = append(bad[:5], "…")
	}
	return fmt.Sprintf("Die Anmeldung hat mehr als Leserechte (%s) – frei geschriebene Abfragen gehen nur mit einer Anmeldung, die nur SELECT (und SHOW VIEW) hat.", strings.Join(bad, ", "))
}

// mcpMssqlAllowedPerm: Rechte, die nur lesen oder ansehen.
func mcpMssqlAllowedPerm(scope, p string) bool {
	p = strings.ToUpper(strings.TrimSpace(p))
	if strings.HasPrefix(p, "VIEW ") {
		return true
	}
	if scope == "SERVER" {
		return p == "CONNECT SQL" || p == "CONNECT ANY DATABASE"
	}
	return p == "CONNECT" || p == "SELECT" || p == "SHOWPLAN" || p == "REFERENCES"
}

// mcpMssqlReadOnly prüft die Anmeldung: keine Rolle mit Schreib- oder Verwaltungsrechten,
// auf Server- und Datenbankebene nur Lese- und Ansichtsrechte, an keiner Tabelle, Sicht,
// Prozedur, Funktion oder Sequenz INSERT, UPDATE, DELETE, ALTER, CONTROL, TAKE OWNERSHIP
// oder EXECUTE, an keinem Schema ALTER/CONTROL/Schreibrechte (ohne die leeren Schemas der
// festen Datenbankrollen, die deren Mitgliedern gehören). Leer = nur lesen. Nicht
// prüfbar zählt als „nicht nur lesen“.
func mcpMssqlReadOnly(ctx context.Context, db *sql.DB) string {
	srvRoles := []string{"sysadmin", "serveradmin", "securityadmin", "setupadmin", "processadmin", "diskadmin", "dbcreator", "bulkadmin"}
	dbRoles := []string{"db_owner", "db_datawriter", "db_ddladmin", "db_securityadmin", "db_accessadmin", "db_backupoperator"}
	var sel []string
	for _, r := range srvRoles {
		sel = append(sel, "ISNULL(IS_SRVROLEMEMBER('"+r+"'), 0)")
	}
	for _, r := range dbRoles {
		sel = append(sel, "ISNULL(IS_MEMBER('"+r+"'), 0)")
	}
	vals := make([]int, len(sel))
	ptrs := make([]any, len(sel))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := db.QueryRowContext(ctx, "SELECT "+strings.Join(sel, ", ")).Scan(ptrs...); err != nil {
		return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
	}
	var roles []string
	for i, v := range vals {
		if v == 1 {
			if i < len(srvRoles) {
				roles = append(roles, srvRoles[i])
			} else {
				roles = append(roles, dbRoles[i-len(srvRoles)])
			}
		}
	}
	if len(roles) > 0 {
		return "Die Anmeldung ist Mitglied von " + strings.Join(roles, ", ") + " und darf mehr als lesen."
	}
	for _, scope := range []string{"SERVER", "DATABASE"} {
		rows, err := db.QueryContext(ctx, `SELECT permission_name FROM fn_my_permissions(NULL, '`+scope+`')`)
		if err != nil {
			return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
		}
		var bad []string
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
			}
			if !mcpMssqlAllowedPerm(scope, p) {
				bad = append(bad, p)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
		}
		if len(bad) > 0 {
			sort.Strings(bad)
			where := "auf dem Server"
			if scope == "DATABASE" {
				where = "in der Datenbank"
			}
			if len(bad) > 5 {
				bad = append(bad[:5], "…")
			}
			return fmt.Sprintf("Die Anmeldung hat %s mehr als Leserechte (%s).", where, strings.Join(bad, ", "))
		}
	}
	perms := []string{"INSERT", "UPDATE", "DELETE", "ALTER", "CONTROL", "TAKE OWNERSHIP", "EXECUTE"}
	cond := func(nameExpr, class string) string {
		parts := make([]string, len(perms))
		for i, p := range perms {
			parts[i] = "HAS_PERMS_BY_NAME(" + nameExpr + ", '" + class + "', '" + p + "') = 1"
		}
		return strings.Join(parts, " OR ")
	}
	var obj sql.NullString
	err := db.QueryRowContext(ctx, `SELECT TOP (1) QUOTENAME(SCHEMA_NAME(o.schema_id)) + '.' + QUOTENAME(o.name)
		FROM sys.objects o
		WHERE o.is_ms_shipped = 0 AND o.type IN ('U', 'V', 'P', 'PC', 'X', 'FN', 'IF', 'TF', 'FS', 'FT', 'SO', 'SN')
		  AND (`+cond("QUOTENAME(SCHEMA_NAME(o.schema_id)) + '.' + QUOTENAME(o.name)", "OBJECT")+`)`).Scan(&obj)
	switch {
	case err == nil:
		return "Die Anmeldung darf " + obj.String + " ändern oder ausführen – frei geschriebene Abfragen gehen nur mit einer Anmeldung, die nur lesen darf (z. B. nur db_datareader)."
	case !errors.Is(err, sql.ErrNoRows):
		return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
	}
	var sch sql.NullString
	err = db.QueryRowContext(ctx, `SELECT TOP (1) QUOTENAME(name) FROM sys.schemas
		WHERE schema_id NOT BETWEEN 16384 AND 16399 AND (`+cond("QUOTENAME(name)", "SCHEMA")+`)`).Scan(&sch)
	switch {
	case err == nil:
		return "Die Anmeldung hat am Schema " + sch.String + " mehr als Leserechte."
	case !errors.Is(err, sql.ErrNoRows):
		return "Rechte der Anmeldung nicht prüfbar: " + err.Error()
	}
	return ""
}

// ── Werkzeuge ───────────────────────────────────────────────

func mcpDBNeeds(h *Handler, r *http.Request) bool { return h.canConnectionRead(r, "import") }

// mcpDBJSON: Ausgabe als JSON. Geschwärzt wird vor der Kodierung – an jedem Text (Werte,
// Spalten- und Tabellennamen, Schlüssel) –, denn die Kodierung maskiert Zeichen
// (z. B. „<“ als <), und ein Zugangswert stünde dann nicht mehr wörtlich im Text.
// Danach noch einmal über den fertigen Text.
func mcpDBJSON(c *mcpDBConn, v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // Zahlen unverändert
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return "", err
	}
	if b, err = json.Marshal(mcpDBRedactTree(c, tree)); err != nil {
		return "", err
	}
	return c.redact(string(b)), nil
}

// mcpDBRedactTree schwärzt alle Texte eines gelesenen JSON-Baums.
func mcpDBRedactTree(c *mcpDBConn, v any) any {
	switch x := v.(type) {
	case string:
		return c.redact(x)
	case []any:
		for i := range x {
			x[i] = mcpDBRedactTree(c, x[i])
		}
		return x
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			m[c.redact(k)] = mcpDBRedactTree(c, val)
		}
		return m
	}
	return v
}

// mcpDBWith: Verbindung öffnen, fn ausführen, schließen; Fehler ohne Geheimnisse.
func (h *Handler) mcpDBWith(r *http.Request, args json.RawMessage, fn func(ctx context.Context, a mcpArgs, c *mcpDBConn) (any, error)) (string, error) {
	a, err := mcpParseArgs(args)
	if err != nil {
		return "", err
	}
	c, err := h.mcpDBOpen(r, a.Str("connection_id"))
	if err != nil {
		return "", err
	}
	defer c.Close()
	mcpAddRef(r, "connection:"+c.ID)
	out, err := fn(r.Context(), a, c)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", c.err(err)
		}
		return "", errors.New(c.redact(err.Error()))
	}
	return mcpDBJSON(c, out)
}

var mcpDBConnProp = map[string]any{"type": "string", "description": "Kennung der SQL-Verbindung (SQLite, MySQL oder SQL Server), z. B. aus io_connections."}
var mcpDBTableProp = map[string]any{"type": "string", "description": "Tabelle oder Sicht wie in db_tables (SQL Server mit Schema, z. B. dbo.Meldungen)."}
var mcpDBFilterProp = map[string]any{"type": "string", "description": "Bedingung für WHERE, z. B. Werk = 'H2' AND Status IN ('offen','neu'). Erlaubt: Vergleiche, AND/OR/NOT, IN, LIKE, IS NULL, Klammern; kein SELECT, kein ;."}

func init() {
	mcpRegister(mcpTool{
		Name:        "db_tables",
		Description: "Fremddatenbank: Tabellen und Sichten einer SQL-Verbindung (bei SQL Server mit Schema). Daten gehen an den KI-Anbieter.",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"connection_id": mcpDBConnProp}, "required": []string{"connection_id"}},
		ReadOnly:    true, Idempotent: true, RateClass: mcpRateExternal, Needs: mcpDBNeeds,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpDBWith(r, args, func(ctx context.Context, _ mcpArgs, c *mcpDBConn) (any, error) {
				tables, err := mcpDBTables(ctx, c)
				if err != nil {
					return nil, err
				}
				out := make([]map[string]string, 0, len(tables))
				for _, t := range tables {
					out = append(out, map[string]string{"table": t.Ref(), "type": t.Type})
				}
				return map[string]any{"connection": c.Name, "kind": sqlKindLabel(c.Kind), "tables": out}, nil
			})
		},
	})
	mcpRegister(mcpTool{
		Name:        "db_describe",
		Description: "Fremddatenbank: Aufbau einer Tabelle – Spalten, Typen, Primärschlüssel, eindeutige Schlüssel, Auslöser (Trigger), Identity-, berechnete und rowversion-Spalten. Spalten wie Kennwort/Token/PIN sind als hidden markiert.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"connection_id": mcpDBConnProp, "table": mcpDBTableProp},
			"required": []string{"connection_id", "table"}},
		ReadOnly: true, Idempotent: true, RateClass: mcpRateExternal, Needs: mcpDBNeeds,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpDBWith(r, args, func(ctx context.Context, a mcpArgs, c *mcpDBConn) (any, error) {
				return mcpDBDescribe(ctx, c, a.Str("table"))
			})
		},
	})
	mcpRegister(mcpTool{
		Name:        "db_preview",
		Description: "Fremddatenbank: Beispielzeilen einer Tabelle (höchstens 20). Die Abfrage baut das PDH; Spalten nur aus db_describe, optional mit Filter. Daten gehen an den KI-Anbieter.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"connection_id": mcpDBConnProp, "table": mcpDBTableProp,
			"columns": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Spalten (leer = alle lesbaren, höchstens 80)."},
			"filter":  mcpDBFilterProp,
			"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": mcpDBMaxPreview, "description": "Zeilen (Standard 10, höchstens 20)."},
		}, "required": []string{"connection_id", "table"}},
		ReadOnly: true, Idempotent: true, RateClass: mcpRateExternal, Needs: mcpDBNeeds,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpDBWith(r, args, func(ctx context.Context, a mcpArgs, c *mcpDBConn) (any, error) {
				filter, err := mcpDBCheckFilter(c.Kind, a.Str("filter"))
				if err != nil {
					return nil, err
				}
				d, err := mcpDBDescribe(ctx, c, a.Str("table"))
				if err != nil {
					return nil, err
				}
				if err := mcpDBCheckDescView(ctx, c, d); err != nil {
					return nil, err
				}
				if err := mcpDBCheckFilterCols(c.Kind, filter, d); err != nil {
					return nil, err
				}
				var cols []mcpDBColumn
				var skipped []string
				if want := a.StrList("columns"); len(want) > 0 {
					for _, w := range want {
						col, ok := d.column(w)
						switch {
						case !ok:
							return nil, fmt.Errorf("Spalte „%s“ gibt es in %s nicht", w, d.Table)
						case col.Hidden:
							return nil, fmt.Errorf("Spalte „%s“ klingt nach Kennwort, Token oder PIN – solche Spalten liest der KI-Zugang nicht", col.Name)
						}
						cols = append(cols, col)
					}
				} else {
					for _, col := range d.Columns {
						if col.Hidden {
							skipped = append(skipped, col.Name)
							continue
						}
						cols = append(cols, col)
					}
				}
				if len(cols) == 0 {
					return nil, errors.New("Keine lesbare Spalte")
				}
				colsCut := len(cols) > mcpDBMaxCols
				if colsCut {
					cols = cols[:mcpDBMaxCols]
				}
				limit := a.Int("limit", 10, 1, mcpDBMaxPreview)
				res, err := mcpDBRead(ctx, c, mcpDBPreviewSQL(c.Kind, d, cols, filter, limit+1), nil, limit)
				if err != nil {
					return nil, err
				}
				res.ColsTruncated = res.ColsTruncated || colsCut
				res.Hidden = append(res.Hidden, skipped...)
				return map[string]any{"table": d.Table, "result": res}, nil
			})
		},
	})
	mcpRegister(mcpTool{
		Name:        "db_distinct",
		Description: "Fremddatenbank: die häufigsten Werte einer Spalte mit Anzahl (höchstens 50), optional mit Filter – z. B. für Zuordnungslisten und Störungsregeln.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"connection_id": mcpDBConnProp, "table": mcpDBTableProp,
			"column": map[string]any{"type": "string", "description": "Spalte aus db_describe."},
			"filter": mcpDBFilterProp,
			"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": mcpDBMaxDistinct, "description": "Werte (Standard 50)."},
		}, "required": []string{"connection_id", "table", "column"}},
		ReadOnly: true, Idempotent: true, RateClass: mcpRateExternal, Needs: mcpDBNeeds,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpDBWith(r, args, func(ctx context.Context, a mcpArgs, c *mcpDBConn) (any, error) {
				filter, err := mcpDBCheckFilter(c.Kind, a.Str("filter"))
				if err != nil {
					return nil, err
				}
				d, err := mcpDBDescribe(ctx, c, a.Str("table"))
				if err != nil {
					return nil, err
				}
				if err := mcpDBCheckDescView(ctx, c, d); err != nil {
					return nil, err
				}
				if err := mcpDBCheckFilterCols(c.Kind, filter, d); err != nil {
					return nil, err
				}
				col, ok := d.column(a.Str("column"))
				switch {
				case a.Str("column") == "":
					return nil, errors.New("column fehlt")
				case !ok:
					return nil, fmt.Errorf("Spalte „%s“ gibt es in %s nicht", a.Str("column"), d.Table)
				case col.Hidden:
					return nil, fmt.Errorf("Spalte „%s“ klingt nach Kennwort, Token oder PIN – solche Spalten liest der KI-Zugang nicht", col.Name)
				}
				limit := a.Int("limit", mcpDBMaxDistinct, 1, mcpDBMaxDistinct)
				res, err := mcpDBRead(ctx, c, mcpDBDistinctSQL(c.Kind, d, col, filter, limit+1), nil, limit)
				if err != nil {
					return nil, err
				}
				return map[string]any{"table": d.Table, "column": col.Name, "result": res}, nil
			})
		},
	})
	mcpRegister(mcpTool{
		Name: "db_query",
		Description: "Fremddatenbank: frei geschriebene Leseabfrage (eine SELECT- oder WITH-Anweisung, höchstens 200 Zeilen, 10 Sekunden). " +
			"Nur, wenn die Verbindung nachweislich nur lesen kann – bei SQL Server eine Anmeldung nur mit Leserechten (z. B. nur db_datareader), bei MySQL nur SELECT/SHOW VIEW. " +
			"Nur Tabellen dieser Datenbank (bei SQL Server keine Namen wie Datenbank.Schema.Tabelle, bei MySQL Tabellen ohne Datenbanknamen). " +
			"Spalten einzeln nennen: kein „*“, kein UNION/INTERSECT/EXCEPT, kein FOR JSON/XML. " +
			"Wo möglich db_preview oder db_distinct nehmen. Daten gehen an den KI-Anbieter.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"connection_id": mcpDBConnProp,
			"sql":           map[string]any{"type": "string", "description": "Eine Leseabfrage (SELECT … oder WITH … SELECT …), in der Sprache der Datenbank (SQL Server: TOP statt LIMIT)."},
			"limit":         map[string]any{"type": "integer", "minimum": 1, "maximum": mcpDBMaxRows, "description": "Zeilen (Standard 50, höchstens 200)."},
		}, "required": []string{"connection_id", "sql"}},
		ReadOnly: true, RateClass: mcpRateExternal, Needs: mcpDBNeeds,
		Run: func(h *Handler, r *http.Request, args json.RawMessage) (string, error) {
			return h.mcpDBWith(r, args, func(ctx context.Context, a mcpArgs, c *mcpDBConn) (any, error) {
				q := a.Str("sql")
				lx, err := lexSelectSQL(c.Kind, q)
				if err != nil {
					return nil, err
				}
				if err := mcpDBCheckHiddenRefs(lx); err != nil {
					return nil, err
				}
				if err := mcpDBCheckQueryShape(lx); err != nil {
					return nil, err
				}
				if err := mcpDBCheckCrossDB(c.Kind, lx); err != nil {
					return nil, err
				}
				if why := mcpDBReadOnlyCheck(ctx, c); why != "" {
					return nil, errors.New("Frei geschriebene Abfragen sind an dieser Verbindung gesperrt: " + why + " Bitte db_preview oder db_distinct nehmen.")
				}
				if c.Kind == "mysql" {
					other, err := mcpDBMysqlOtherDBs(ctx, c)
					if err != nil {
						return nil, err
					}
					if err := mcpDBCheckMysqlOtherDBs(lx, other); err != nil {
						return nil, err
					}
				}
				if err := mcpDBCheckQueryViews(ctx, c, q, lx); err != nil {
					return nil, err
				}
				limit := a.Int("limit", 50, 1, mcpDBMaxRows)
				res, err := mcpDBRead(ctx, c, strings.TrimSuffix(strings.TrimSpace(q), ";"), nil, limit)
				if err != nil {
					return nil, err
				}
				return map[string]any{"result": res}, nil
			})
		},
	})
}
