package web

import (
	"regexp"
	"slices"
	"strings"
)

// grafanaStatSchemas: geprüfte Sichten ohne Zahlen der Fachbereiche. Ihre Leserollen kennen keine Tabellen, und die
// Leserollen von „PDH“ kennen umgekehrt diese Sichten nicht.
var grafanaStatSchemas = []string{"stat", "stat_person", "stat_load"}

var grafanaDollarQuoteRe = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)?\$`)

func sqlWords(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var (
	// grafanaSQLFuncs: harmlose Funktionen – sie rechnen nur mit ihren Argumenten. Jede andere macht die Herkunft unklar:
	// query_to_xml und Verwandte führen Abfragen aus, die als Text übergeben werden.
	grafanaSQLFuncs = sqlWords(`count sum avg min max stddev stddev_pop stddev_samp variance var_pop var_samp percentile_cont percentile_disc
		mode bool_and bool_or every string_agg array_agg
		row_number rank dense_rank percent_rank cume_dist ntile lag lead first_value last_value nth_value
		coalesce nullif greatest least cast abs round ceil ceiling floor trunc mod div power sqrt ln log exp sign width_bucket
		now date_trunc date_part date_bin extract age to_char to_timestamp to_date to_number make_date make_time make_interval
		make_timestamp make_timestamptz timezone justify_days justify_hours justify_interval
		lower upper initcap length char_length substr substring left right trim ltrim rtrim btrim replace concat concat_ws split_part
		position strpos lpad rpad repeat reverse overlay translate format regexp_replace starts_with
		unnest generate_series array_to_string string_to_array array_position array_length array_remove cardinality
		$__time $__timeepoch $__timefilter $__timefrom $__timeto $__timegroup $__timegroupalias
		$__unixepochfilter $__unixepochfrom $__unixepochto $__unixepochgroup $__unixepochgroupalias`)
	// grafanaSQLParen: Schlüsselwörter und Typen, hinter denen eine Klammer kein Aufruf ist.
	grafanaSQLParen = sqlWords(`select distinct all from join lateral on using where having by group rollup cube sets limit offset union intersect except
		and or not in exists any some between symmetric like ilike is case when then else over filter array row values interval
		numeric decimal varchar char character varying timestamp timestamptz time timetz`)
	// grafanaSQLFrom: die einzigen Funktionen, die statt einer Sicht stehen dürfen (so in den mitgelieferten Dashboards).
	grafanaSQLFrom = sqlWords(`unnest generate_series stat_load.series`)
)

// sqlToken: Wort (klein geschrieben), "Name" in Anführungszeichen, Text ('…', ohne Inhalt) oder ein einzelnes Zeichen.
type sqlToken struct {
	kind byte // w, q, s oder das Zeichen selbst
	text string
}

// word: das Wort, "" bei allem anderen – auch bei Namen in Anführungszeichen, die nie Schlüsselwort sind.
func (t sqlToken) word() string {
	if t.kind == 'w' {
		return t.text
	}
	return ""
}

func (t sqlToken) name() bool { return t.kind == 'w' || t.kind == 'q' }

// sqlTokens zerlegt eine PostgreSQL-Abfrage; Kommentare fallen weg. ok = false: nicht sicher lesbar.
func sqlTokens(s string) (out []sqlToken, ok bool) {
	letter := func(c byte) bool { return c == '_' || c >= 0x80 || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case strings.HasPrefix(s[i:], "--"):
			n := strings.IndexAny(s[i:], "\r\n")
			if n < 0 {
				return out, true
			}
			i += n
		case strings.HasPrefix(s[i:], "/*"): // auch verschachtelt
			depth := 0
			for {
				switch {
				case i >= len(s):
					return nil, false
				case strings.HasPrefix(s[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(s[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
				if depth == 0 {
					break
				}
			}
		case strings.IndexByte(" \t\r\n\f\v", c) >= 0:
			i++
		case c == '\'' || c == '"':
			// E'…' kennt den umgekehrten Schrägstrich
			escapes := c == '\'' && i > 0 && (s[i-1] == 'e' || s[i-1] == 'E') && len(out) > 0 && out[len(out)-1].word() == "e"
			var b strings.Builder
			for i++; ; i++ {
				if i >= len(s) {
					return nil, false
				}
				if escapes && s[i] == '\\' {
					i++
					continue
				}
				if s[i] == c {
					if i+1 < len(s) && s[i+1] == c {
						i++
					} else {
						i++
						break
					}
				}
				b.WriteByte(s[i])
			}
			if c == '"' {
				out = append(out, sqlToken{'q', b.String()})
			} else {
				out = append(out, sqlToken{kind: 's'})
			}
		case c == '$' && grafanaDollarQuoteRe.MatchString(s[i:]):
			return nil, false
		case letter(c) || c == '$': // $ beginnt auch Platzhalter von Grafana
			n := i + 1
			for n < len(s) && (letter(s[n]) || s[n] >= '0' && s[n] <= '9' || s[n] == '$') {
				n++
			}
			out = append(out, sqlToken{'w', strings.ToLower(s[i:n])})
			i = n
		case c >= '0' && c <= '9':
			n := i + 1
			for n < len(s) && (letter(s[n]) || s[n] >= '0' && s[n] <= '9' || s[n] == '.') {
				n++
			}
			out = append(out, sqlToken{kind: '0'})
			i = n
		default:
			out = append(out, sqlToken{kind: c})
			i++
		}
	}
	return out, true
}

// sqlLevel: Stand innerhalb einer Klammer.
type sqlLevel struct {
	first  bool // noch kein Wort gelesen
	join   bool // Klammer an der Stelle einer Tabelle: Unterabfrage oder geklammerter Join
	plain  bool // extract(… FROM …) und Verwandte: FROM ist keine Tabelle
	from   bool // in der FROM-Liste
	expect bool // hier muss eine Tabelle stehen
	with   bool // in den Definitionen hinter WITH
	rec    bool
	cte    string   // Name der Definition, die gerade beginnt
	def    string   // diese Klammer ist der Inhalt der Definition
	ctes   []string // bis hierher fertige Definitionen
}

// grafanaStatOnly: liest die Abfrage ausschließlich geprüfte Sichten (mindestens eine)? Es zählt nur, was wirklich als
// Tabelle gelesen wird – nicht Kommentare, Texte oder Kürzel. Im Zweifel nein.
func grafanaStatOnly(sql string) bool {
	toks, ok := sqlTokens(sql)
	for ok && len(toks) > 0 && toks[len(toks)-1].kind == ';' {
		toks = toks[:len(toks)-1]
	}
	if !ok || len(toks) == 0 || !slices.Contains([]string{"select", "with"}, toks[0].word()) && toks[0].kind != '(' {
		return false
	}
	at := func(i int) sqlToken {
		if i < 0 || i >= len(toks) {
			return sqlToken{}
		}
		return toks[i]
	}
	stack := []*sqlLevel{{first: true}}
	known := func(name string) bool {
		return slices.ContainsFunc(stack, func(l *sqlLevel) bool { return slices.Contains(l.ctes, name) })
	}
	found, called := false, -1 // called: Klammer einer schon geprüften Funktion in der FROM-Liste
	// harmless: Ist die Klammer an Stelle i kein Aufruf oder der einer harmlosen Funktion?
	harmless := func(i int, l *sqlLevel) bool {
		p, before := at(i-1), at(i-2)
		switch {
		case i == called || !p.name():
			return true
		case before.kind == '.': // mit Schema genannt
			return false
		case before.word() == "as" || l.from && before.kind == ')' || l.with && l.cte == p.text: // Kürzel mit Spaltenliste, Typ
			return true
		}
		return grafanaSQLFuncs[p.word()] || grafanaSQLParen[p.word()] || l.with && (p.word() == "as" || p.word() == "materialized")
	}
	for i := 0; i < len(toks); i++ {
		t, l := toks[i], stack[len(stack)-1]
		first := l.first
		l.first = false
		w := t.word()
		if first && (w == "select" || w == "with" || w == "values") {
			l.plain, l.expect, l.from = false, false, false
		}
		switch {
		case t.kind == ';':
			return false // mehrere Anweisungen
		case t.kind == '(':
			if !l.expect && !harmless(i, l) {
				return false
			}
			n := &sqlLevel{first: true}
			prev := at(i - 1).word()
			switch {
			case l.expect:
				n.join, n.expect, n.from = true, true, true
				l.expect = false
			case l.with && l.cte != "" && (prev == "as" || prev == "materialized"):
				n.def = l.cte
				if l.rec {
					l.ctes = append(l.ctes, l.cte)
				}
			default:
				n.plain = slices.Contains([]string{"extract", "substring", "trim", "overlay", "position"}, prev)
			}
			stack = append(stack, n)
		case t.kind == ')':
			if len(stack) == 1 || l.expect {
				return false
			}
			stack = stack[:len(stack)-1]
			if up := stack[len(stack)-1]; l.def != "" {
				up.ctes, up.cte = append(up.ctes, l.def), ""
			}
		case l.expect:
			if w == "only" || w == "lateral" {
				continue
			}
			if !t.name() {
				return false
			}
			l.expect = false
			switch {
			case at(i+1).kind == '.':
				if !slices.Contains(grafanaStatSchemas, t.text) || !at(i+2).name() || at(i+3).kind == '.' {
					return false
				}
				if at(i+3).kind == '(' {
					if !grafanaSQLFrom[t.text+"."+at(i+2).text] {
						return false
					}
					called = i + 3
				}
				found = true
				i += 2
			case at(i+1).kind == '(':
				if !grafanaSQLFrom[t.word()] {
					return false
				}
				called = i + 1
			case !known(t.text):
				return false
			}
		case t.kind == ',':
			l.expect = l.from
		case w == "with" && first:
			l.with = true
		case l.with && w == "recursive":
			l.rec = true
		case w == "table":
			return false // TABLE x liest x
		case w == "select":
			l.with, l.from = false, false
		case w == "join":
			l.from, l.expect = true, true
		case w == "from":
			// „IS DISTINCT FROM“ vergleicht nur
			if distinct := at(i-1).word() == "distinct" && (at(i-2).word() == "is" || at(i-2).word() == "not"); !l.plain && !distinct {
				l.from, l.expect = true, true
			}
		case slices.Contains([]string{"where", "group", "having", "order", "limit", "offset", "fetch", "window", "union", "intersect", "except", "for"}, w):
			l.from = false
		case l.with && t.name() && (at(i-1).kind == ',' || at(i-1).word() == "with" || at(i-1).word() == "recursive"):
			l.cte = t.text
		}
	}
	return found && len(stack) == 1 && !stack[0].expect
}
