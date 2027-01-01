package web

import (
	"net/url"
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// Sortierung der Vorgangslisten über den Spaltenkopf (nur neuer Rahmen): ?sort=<Spalte> aufsteigend,
// ?sort=-<Spalte> absteigend. Ohne Angabe gilt die Dringlichkeit (internal/core/urgency) bzw. bei
// „Erledigt“ und „Archiv“ das Abschlussdatum. In Gruppen wird nur innerhalb der Anlage sortiert.
// Zeilen ohne Angabe (niemand zuständig, kein Termin) stehen in beiden Richtungen zuletzt, gerade
// Gelöstes immer nach den offenen.

// workSortCols: erlaubte Spalten; true = der erste Klick sortiert absteigend (Dringendstes bzw. Neuestes zuerst).
var workSortCols = map[string]bool{"nr": false, "who": false, "status": false, "prio": true, "due": false, "closed": true}

type workSort struct {
	Col  string
	Desc bool
}

// Param: Wert für die Adresse („“ = Vorgabe).
func (s workSort) Param() string {
	if s.Col != "" && s.Desc {
		return "-" + s.Col
	}
	return s.Col
}

// parseWorkSort liest ?sort=; Unbekanntes und Spalten, die die Liste nicht hat, gelten als Vorgabe.
func parseWorkSort(v string, k workKind, closed bool) workSort {
	s := workSort{Col: strings.TrimPrefix(v, "-"), Desc: strings.HasPrefix(v, "-")}
	_, ok := workSortCols[s.Col]
	switch {
	case !ok,
		s.Col == "prio" && k.NoPrio,
		s.Col == "due" && (closed || k.NoDue),
		s.Col == "closed" && !closed:
		return workSort{}
	}
	return s
}

// next: Sortierung nach einem Klick auf col – erste Richtung, Gegenrichtung, wieder die Vorgabe.
func (s workSort) next(col string) workSort {
	first := workSortCols[col]
	switch {
	case s.Col != col:
		return workSort{Col: col, Desc: first}
	case s.Desc == first:
		return workSort{Col: col, Desc: !first}
	}
	return workSort{}
}

// workSortHead: Spaltenkopf einer Vorgangsliste (Vorlage „wa-th“).
type workSortHead struct {
	Label, URL string // URL leer = nicht sortierbar (klassischer Rahmen)
	Aria       string // ascending | descending | none
	Icon, Tip  string // Tip: Erklärung im Tooltip (die Vorlage übersetzt)
}

// SortHead: Kopf der Spalte col. Nur im Baum-Modus (neuer Rahmen) mit Verweis; die Filter bleiben, Blättern
// beginnt wieder auf Seite 1.
func (a workArea) SortHead(col, label string) workSortHead {
	h := workSortHead{Label: label}
	if !a.TreeMode || a.sortQuery == nil {
		return h
	}
	n := a.Sort.next(col)
	h.URL = listURL(a.Kind.Base, a.sortQuery, map[string]string{"sort": n.Param(), "page": "", "open": "", "export": ""})
	h.Aria, h.Icon = "none", "ti-arrows-sort"
	if a.Sort.Col == col {
		h.Aria, h.Icon = "ascending", "ti-sort-ascending"
		if a.Sort.Desc {
			h.Aria, h.Icon = "descending", "ti-sort-descending"
		}
	}
	switch {
	case n.Col == "" && workClosedChip(a.Chip):
		h.Tip = "Wieder nach Abschluss sortieren"
	case n.Col == "":
		h.Tip = "Wieder nach Dringlichkeit sortieren"
	case n.Desc:
		h.Tip = "Absteigend sortieren"
	default:
		h.Tip = "Aufsteigend sortieren"
	}
	return h
}

// workStatusRank: Reihenfolge der Status wie im Ablauf (Flow), danach die abgeschlossenen.
func workStatusRank(k workKind) []string {
	var out []string
	for _, s := range k.Flow {
		out = append(out, s.Key)
	}
	for _, list := range [][]string{k.OpenStatuses, workClosedStatuses(k)} {
		for _, s := range list {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// sortCards ordnet geladene Karten nach s (stabil: bei Gleichstand bleibt die Dringlichkeit).
func (s workSort) sortCards(cards []workCard, k workKind) {
	if s.Col == "" {
		return
	}
	rank := map[string]int{}
	for i, st := range workStatusRank(k) {
		rank[st] = i
	}
	col := collate.New(language.German, collate.IgnoreCase, collate.Numeric)
	// cmp: -1, 0, 1 in aufsteigender Richtung; empty: ohne Angabe
	empty := func(c workCard) bool {
		return s.Col == "who" && c.Who == "" || s.Col == "due" && c.dueAt.IsZero()
	}
	cmp := func(a, b workCard) int {
		switch s.Col {
		case "nr": // der Titel beginnt mit der Vorgangsnummer
			return col.CompareString(a.Title, b.Title)
		case "who":
			return col.CompareString(a.Who, b.Who)
		case "status":
			return rank[a.Status] - rank[b.Status]
		case "prio":
			return prioRank(b.Priority) - prioRank(a.Priority) // niedrig zuerst
		case "due":
			return a.dueAt.Compare(b.dueAt)
		}
		return 0
	}
	sort.SliceStable(cards, func(i, j int) bool {
		a, b := cards[i], cards[j]
		if a.Recent != b.Recent {
			return b.Recent
		}
		if ea, eb := empty(a), empty(b); ea || eb {
			return !ea && eb
		}
		n := cmp(a, b)
		if s.Desc {
			n = -n
		}
		return n < 0
	})
}

// orderSQL: dieselbe Wahl für „Erledigt“ und „Archiv“ (seitenweise in der Abfrage). who ist der
// Ausdruck der Spalte „Zuständig“. Alle Teile sind feste Texte, nie Eingaben. Ohne Wahl wie bisher.
func (s workSort) orderSQL(k workKind, who string) string {
	def := k.ClosedExpr + ` DESC`
	var e string
	switch s.Col {
	case "nr":
		e = `r.number`
	case "who":
		e = `NULLIF(lower(` + who + `), '')`
	case "status":
		e = `array_position(ARRAY[` + quotedList(workStatusRank(k)) + `]::text[], r.status::text)`
	case "prio":
		e = `CASE ` + k.PrioExpr + ` WHEN 'critical' THEN 3 WHEN 'high' THEN 2 WHEN 'medium' THEN 1 ELSE 0 END`
	case "closed":
		e = k.ClosedExpr
	default:
		return def
	}
	dir := ` ASC`
	if s.Desc {
		dir = ` DESC`
	}
	return e + dir + ` NULLS LAST, ` + def + `, r.id`
}

// keepSort: die gewählte Sortierung in einer Adresse der Liste mitnehmen.
func (a workArea) keepSort(v url.Values) {
	if p := a.Sort.Param(); p != "" {
		v.Set("sort", p)
	}
}
