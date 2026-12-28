package web

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"time"
)

// Baustein „Liste“ (Entwurf 2026-11-30-vorlagen-buchung, Abschnitt 3 und 4.2): was
// jede Liste gleich macht – freier Zeitraum, Gruppen nach Infrastruktur in der
// Reihenfolge des Anlagenbaums, Export der gefilterten Zeilen als CSV und die
// Gruppe „Liste“ im Menüband mit den Tasten aus dem Seitenaufbau. Filter-Reiter
// (list_tabs.go) und Sortierung (list_sort.go) bleiben, wo sie sind.

// listDateRange: Zeitraum von–bis aus ?von=&bis= (JJJJ-MM-TT, Ortszeit der Firma);
// fehlt ein Wert, gilt die Vorgabe. bis liegt nie vor von, die Spanne höchstens
// maxDays Tage (sonst wird von nachgezogen). Beide Werte sind Tagesanfänge; das Ende
// des Zeitraums ist to + 1 Tag (ausschließlich).
func listDateRange(q url.Values, defFrom, defTo time.Time, maxDays int) (from, to time.Time) {
	parse := func(s string, def time.Time) time.Time {
		if t, err := time.ParseInLocation("2006-01-02", s, workLocation); err == nil {
			return t
		}
		return def
	}
	from = parse(q.Get("von"), defFrom)
	to = parse(q.Get("bis"), defTo)
	if to.Before(from) {
		from, to = to, from
	}
	if maxDays > 0 && to.Sub(from) > time.Duration(maxDays)*24*time.Hour {
		from = to.AddDate(0, 0, -maxDays)
	}
	return from, to
}

// listToday: heutiger Tagesanfang in der Ortszeit der Firma.
func listToday() time.Time {
	now := time.Now().In(workLocation)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, workLocation)
}

// sqlDayStart: Beginn des Ortstags heute+n als SQL-Zeitpunkt. „überfällig“ rechnet wie die Liste nach der Ortszeit
// der Firma, nicht nach CURRENT_DATE der Datenbank-Sitzung.
func sqlDayStart(n int) string { return sqlDayAt(listToday(), n) }

// sqlDayAt: wie sqlDayStart, mit festem „heute“ – für Abfragen mit zwei Grenzen.
func sqlDayAt(today time.Time, n int) string {
	return "'" + today.AddDate(0, 0, n).Format(time.RFC3339) + "'::timestamptz"
}

// sqlLocalToday: der heutige Ortstag für Datumsspalten.
func sqlLocalToday() string { return "'" + listToday().Format("2006-01-02") + "'::date" }

// listGroup: eine Gruppe einer Liste – eine Anlage (Unteranlagen eigene Gruppe
// darunter), Anlagen außerhalb des Baums danach, „Ohne Anlage“ zuletzt.
type listGroup[T any] struct {
	Key   string // Anlagen-ID ("" = ohne Anlage)
	Label string
	Path  string // „Halle A › Linie 1 › Presse“
	Icon  string
	Depth int // Einrückung: 0 = oberste Ebene
	Count int
	Items []T
	URL   string // Liste, gefiltert auf diese Anlage
	Sum   string // Summe der Gruppe (z. B. Dauer), leer = keine
}

// Pad: Einrückung des Gruppenkopfs in Pixeln.
func (g listGroup[T]) Pad() int { return 14 * g.Depth }

// groupRowsByInfra: Zeilen nach Anlage gruppieren – ohne Datenbank, damit es sich
// ohne DB prüfen lässt. infra liefert ID und (Rückfall-)Namen der Anlage einer Zeile.
// Die Reihenfolge innerhalb einer Gruppe bleibt die der Eingabe.
func groupRowsByInfra[T any](items []T, infra func(T) (id, name string), nodes []InfraNodeView) []listGroup[T] {
	if len(items) == 0 {
		return nil
	}
	flat := infraFlat(nodes)
	depths := infraDepths(flat)
	byInfra := make(map[string][]T, len(flat))
	names := map[string]string{}
	var without []T
	for _, it := range items {
		id, name := infra(it)
		if id == "" {
			without = append(without, it)
			continue
		}
		byInfra[id] = append(byInfra[id], it)
		if _, ok := names[id]; !ok {
			names[id] = name
		}
	}
	groups := make([]listGroup[T], 0, len(byInfra)+1)
	for _, n := range flat {
		rows, ok := byInfra[n.ID]
		if !ok {
			continue
		}
		delete(byInfra, n.ID)
		groups = append(groups, listGroup[T]{Key: n.ID, Label: n.Name, Path: n.Path, Icon: n.TypeIcon,
			Depth: depths[n.ID], Count: len(rows), Items: rows})
	}
	// Anlagen außerhalb des Baums (gelöscht oder Baum nicht geladen)
	rest := make([]string, 0, len(byInfra))
	for id := range byInfra {
		rest = append(rest, id)
	}
	sort.Strings(rest)
	for _, id := range rest {
		rows := byInfra[id]
		label := names[id]
		if label == "" {
			label = "Unbekannte Anlage"
		}
		groups = append(groups, listGroup[T]{Key: id, Label: label, Path: label, Icon: "ti-building-factory-2", Count: len(rows), Items: rows})
	}
	if len(without) > 0 {
		groups = append(groups, listGroup[T]{Label: "Ohne Anlage", Path: "Ohne Anlage", Icon: "ti-building-off", Count: len(without), Items: without})
	}
	return groups
}

// writeListCSV: gefilterte Zeilen als CSV (UTF-8 mit BOM, Semikolon – öffnet in
// Excel richtig); Zellen, die eine Formel einleiten würden, bekommen ein ' davor.
func writeListCSV(w http.ResponseWriter, filename string, head []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	_ = cw.Write(head)
	for _, rec := range rows {
		out := make([]string, len(rec))
		for i, v := range rec {
			out[i] = listCSVCell(v)
		}
		_ = cw.Write(out)
	}
	cw.Flush()
}

// csvNumber: reine Zahl (auch negativ, mit Komma oder Punkt) – bleibt im Export eine Zahl.
var csvNumber = regexp.MustCompile(`^-?[0-9]+(?:[.,][0-9]+)?$`)

// listCSVCell: Zahlen unverändert, sonst Schutz vor Formeln (csvSafe).
func listCSVCell(v string) string {
	if csvNumber.MatchString(v) {
		return v
	}
	return csvSafe([]string{v})[0]
}

// listURL: Adresse der Liste mit geänderten Parametern (leerer Wert entfernt ihn).
func listURL(base string, q url.Values, set map[string]string) string {
	v := url.Values{}
	for k, vals := range q {
		v[k] = append([]string(nil), vals...)
	}
	for k, val := range set {
		if val == "" {
			v.Del(k)
		} else {
			v.Set(k, val)
		}
	}
	if s := v.Encode(); s != "" {
		return base + "?" + s
	}
	return base
}

// listButtonActions: die Tasten der Gruppe „Liste“ – Beschriftung wie im
// Seitenaufbau (Vorlage Liste), Aktion in pdh-frame.js bzw. Link.
var listButtonActions = map[string]string{"Exportieren": "", "Drucken": "list-print", "Spalten": "list-cols"}

// listBandGroup: Gruppe „Liste“ im Menüband einer Liste. Die Tasten kommen aus
// den Standardtasten der Vorlage Liste (pageTemplateDefs) – nur die, die eine
// Liste selbst ausführt; „Exportieren“ lädt die gefilterte Liste als CSV.
func listBandGroup(b *BaseData, exportHref string) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	def, _ := pageTemplateDef(tplListe)
	icons := map[string]string{"Exportieren": "ti-file-export", "Drucken": "ti-printer", "Spalten": "ti-columns"}
	g := ribbonGroup{Label: l("Liste")}
	for _, name := range def.Buttons {
		act, ok := listButtonActions[name]
		if !ok {
			continue
		}
		it := ribbonItem{Key: "list-" + icons[name][3:], Label: l(name), Icon: icons[name]}
		if act == "" {
			if exportHref == "" {
				continue
			}
			it.Href, it.Tip = exportHref, l("Die gefilterte Liste als CSV herunterladen")
		} else {
			it.Action = act
		}
		g.Items = append(g.Items, it)
	}
	return g
}

// listGroupingGroup: Gruppe „Ansichten“ – gruppiert nach Infrastruktur oder ohne Gruppen.
func listGroupingGroup(b *BaseData, base string, grouped bool) ribbonGroup {
	l := func(s string) string { return tr(b.Lang, s) }
	q := b.reqQuery
	by := ribbonItem{Key: "list-group-infra", Label: l("Gruppieren: Infrastruktur"), Icon: "ti-hierarchy-2", Href: listURL(base, q, map[string]string{"gruppe": ""})}
	none := ribbonItem{Key: "list-group-none", Label: l("Gruppieren: keine"), Icon: "ti-list", Href: listURL(base, q, map[string]string{"gruppe": "keine"})}
	if grouped {
		by.Primary = true
	} else {
		none.Primary = true
	}
	return ribbonGroup{Label: l("Ansichten"), Items: []ribbonItem{by, none}}
}

// deptSubtree: die Abteilungen samt aller Unterabteilungen (für Abfragen mit
// = ANY). Ein Fehler wird zurückgegeben – die Aufrufer zeigen dann nichts statt alles.
func (h *Handler) deptSubtree(ctx context.Context, roots []string) ([]string, error) {
	return deptSubtreeOf(ctx, h.db, roots)
}

// deptSubtreeOf wie deptSubtree, auch innerhalb einer Transaktion.
func deptSubtreeOf(ctx context.Context, q rowQuerier, roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	var out []string
	err := q.QueryRow(ctx, `WITH RECURSIVE d AS (
			SELECT id, 0 AS depth FROM departments WHERE id::text = ANY($1::text[])
			UNION ALL
			SELECT c.id, d.depth + 1 FROM departments c JOIN d ON c.parent_id = d.id WHERE d.depth < 50
		) SELECT COALESCE(array_agg(DISTINCT id::text), '{}') FROM d`, roots).Scan(&out)
	return out, err
}

// listTools: Werkzeugleiste über einer Liste. Im neuen Rahmen stehen die Tasten im
// Menüband (listBandGroup, listGroupingGroup) – dann zeigt die Leiste nur den
// Hinweis; im klassischen Rahmen dieselben Tasten auf der Seite.
type listTools struct {
	Info              string
	ExportURL         string
	GroupOn, GroupOff string // Adressen „Gruppieren: Infrastruktur / keine“ ("" = keine Gruppierung)
	Grouped           bool
	Buttons           bool   // Tasten auf der Seite (klassischer Rahmen)
	MonthURL          string // Zeitbuchungen: Monatsauswertung (CSV), leer = keine
}

func listToolsFor(b *BaseData, base string, q url.Values, grouped, groupable bool, exportURL, info string) listTools {
	t := listTools{Info: info, ExportURL: exportURL, Grouped: grouped, Buttons: !b.NewFrame}
	if groupable {
		t.GroupOn = listURL(base, q, map[string]string{"gruppe": "", "export": ""})
		t.GroupOff = listURL(base, q, map[string]string{"gruppe": "keine", "export": ""})
	}
	return t
}
