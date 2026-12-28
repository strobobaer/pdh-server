package web

import (
	"context"
	"encoding/json"
	"html/template"
	"sort"
	"strings"
	"sync"
)

// Rastermodus (Baum und Detail Paket 4, Entwurf 2026-12-01-seitenaufbau-baum-detail Abschnitt 5
// und Entscheidung A): Auf jeder Seite mit Baum (frame.gohtml, .wt) lassen sich Baum, Inhalt
// und weitere Bausteine im Menüband unter „Ansicht › Seite anpassen“ frei auf einem Raster mit
// zwölf Spalten anordnen – verschieben, Größe ändern, ausblenden. Gespeichert wird je Seite
// (BaseData.Page) und Person in user_widget_layouts (page = "raster-<seite>"), die Firmenvorgabe
// in app_settings ("defaults.raster.<seite>", Recht system.ui_defaults überall). Ohne eigene
// Anordnung gilt die Firmenvorgabe, sonst die feste Grundanordnung (Baum links, Inhalt rechts,
// mit Griff für die Breite); ohne eigene oder Firmenanordnung bekommt .wt weder Klasse noch Stil
// des Rasters, die Seite sieht aus wie vor dem Rastermodus (Byte für Byte gleich bleibt nur der
// klassische Rahmen, der kein Raster hat – im neuen Rahmen kommen Daten und Skript für das
// Anordnen dazu). Ab 1024 px gilt das Raster, darunter die Grundanordnung. Am Handy (bis 760 px)
// gilt das Raster nicht: Baum und Inhalt bleiben eigene Seiten, eingeblendete Bausteine stehen
// in fester Reihenfolge darüber (worktree.css). Der Inhalt ist der Mindestbaustein und lässt
// sich nie ausblenden – eine leere Seite gibt es nicht.

const (
	rasterCols    = 12
	rasterMaxRows = 12 // höchstens zwölf Zeilen; die Zeilen teilen sich die Höhe der Seite
	rasterRows    = 6  // Grundanordnung: sechs Zeilen
	// rasterPagePrefix: Kennung in user_widget_layouts (CHECK page ~ '^[a-z][a-z0-9-]{0,39}$')
	rasterPagePrefix = "raster-"
	keyRasterDefault = "defaults.raster."
)

// rasterBlock: Lage eines Bausteins (gespeichert als JSON).
type rasterBlock struct {
	Key    string `json:"key"`
	Col    int    `json:"col"`
	Row    int    `json:"row"`
	Span   int    `json:"span"`
	Height int    `json:"height"`
	Hidden bool   `json:"hidden,omitempty"`
}

// rasterDef: ein Baustein, den eine Seite haben kann. Fixed = Mindestbaustein (nie ausgeblendet).
type rasterDef struct {
	Key, Label, Icon     string
	MinSpan, MinHeight   int
	Fixed, On            bool // On: in der Grundanordnung sichtbar
	Col, Row, Span, High int  // Lage in der Grundanordnung
}

// rasterDefs: alle Bausteine in fester Reihenfolge (auch Reihenfolge am Handy und im JSON).
var rasterDefs = []rasterDef{
	{Key: "tree", Label: "Baum", Icon: "ti-binary-tree", MinSpan: 2, MinHeight: 2, On: true, Col: 1, Row: 1, Span: 3, High: rasterRows},
	{Key: "detail", Label: "Inhalt", Icon: "ti-layout-sidebar-right", MinSpan: 4, MinHeight: 2, Fixed: true, On: true, Col: 4, Row: 1, Span: 9, High: rasterRows},
	{Key: "kennzahlen", Label: "Kennzahlen", Icon: "ti-chart-bar", MinSpan: 2, MinHeight: 1, Col: 1, Row: 1, Span: 3, High: 2},
	{Key: "schnellstart", Label: "Schnellstart", Icon: "ti-bolt", MinSpan: 2, MinHeight: 1, Col: 1, Row: 1, Span: 3, High: 2},
}

func rasterDefByKey(key string) (rasterDef, bool) {
	for _, list := range [][]rasterDef{rasterDefs, rasterStammDefs} {
		for _, d := range list {
			if d.Key == key {
				return d, true
			}
		}
	}
	return rasterDef{}, false
}

// ── Stammseiten mit Kombinationsansicht (0.82.368) ─────────────────────────────────
// Auf Stammseiten (Anlage, Störung, Ticket, Aufgabe, Projekt, KVP, Rüstvorgang, Ersatzteil,
// Benutzer, Wartungsauftrag, Lagerort, Hersteller, Messmittel, Prüfauftrag) zerfällt der
// Baustein „Inhalt“ im Raster in drei eigene Bausteine: Kopfbereich (Seitenkopf, Meldungen,
// Reiterleiste), Info (alle mit Haken angezeigten Reiter) und Allgemein (der geöffnete Reiter).
// Die Vorgabe sieht aus wie bisher: Kopf oben durchgehend, links Info, rechts Allgemein. Das
// Zerlegen der Seite macht pdh-stamm.js; ohne eigene oder Firmenanordnung bleibt alles wie vor
// dem Rastermodus. Zwölf Zeilen, damit der Kopf nur einen Teil der Höhe nimmt.
const rasterStammRows = 12

// rasterStammDefs: Bausteine einer Stammseite (statt „Inhalt“). Der Kopfbereich ist der
// Mindestbaustein und lässt sich nie ausblenden.
var rasterStammDefs = []rasterDef{
	{Key: "tree", Label: "Baum", Icon: "ti-binary-tree", MinSpan: 2, MinHeight: 2, On: true, Col: 1, Row: 1, Span: 3, High: rasterStammRows},
	{Key: "kopf", Label: "Kopfbereich", Icon: "ti-layout-navbar", MinSpan: 4, MinHeight: 1, Fixed: true, On: true, Col: 4, Row: 1, Span: 9, High: 3},
	{Key: "info", Label: "Info (angehakte Reiter)", Icon: "ti-layout-sidebar", MinSpan: 2, MinHeight: 2, On: true, Col: 4, Row: 4, Span: 4, High: 9},
	{Key: "allgemein", Label: "Allgemein", Icon: "ti-forms", MinSpan: 3, MinHeight: 2, On: true, Col: 8, Row: 4, Span: 5, High: 9},
	{Key: "kennzahlen", Label: "Kennzahlen", Icon: "ti-chart-bar", MinSpan: 2, MinHeight: 1, Col: 1, Row: 1, Span: 3, High: 2},
	{Key: "schnellstart", Label: "Schnellstart", Icon: "ti-bolt", MinSpan: 2, MinHeight: 1, Col: 1, Row: 1, Span: 3, High: 2},
}

// rasterStammPages: Seitenkennungen (rasterKeyOf von BaseData.Page), deren Detailansichten die
// Reiterleiste mit Haken tragen (Vorlage „rec-pins“). TestRasterStammPages hält die Liste mit den
// Vorlagen zusammen.
var rasterStammPages = map[string]bool{
	"infrastructure": true, "faults": true, "tickets": true, "tasks": true, "projects": true, "kvp": true,
	"setup": true, "inventory": true, "users": true, "maintenance": true, "storage": true, "directory": true,
	"gauges": true, "lab": true, "tooling": true,
}

// rasterStammSplit: hat die Seite die geteilte Anordnung (Kopf, Info, Allgemein statt Inhalt)?
func rasterStammSplit(key string) bool { return rasterStammPages[key] }

// rasterDefsFor: die Bausteine der Seite (Kennung wie rasterPageKey).
func rasterDefsFor(key string) []rasterDef {
	if rasterStammSplit(key) {
		return rasterStammDefs
	}
	return rasterDefs
}

// rasterIsContent: gehört der Baustein zum Inhalt (nicht zu den Zusatzbausteinen)?
func rasterIsContent(key string) bool {
	switch key {
	case "tree", "detail", "kopf", "info", "allgemein":
		return true
	}
	return false
}

// rasterUpgrade: eine ältere Anordnung mit dem einen Baustein „Inhalt“ (detail) wird auf einer
// Stammseite in Kopf, Info und Allgemein zerlegt – im selben Rechteck: oben der Kopf, darunter
// links Info und rechts Allgemein. Enthält die Liste schon den Kopfbereich, bleibt sie unverändert.
func rasterUpgrade(list []rasterBlock, avail []rasterDef) []rasterBlock {
	has := map[string]bool{}
	for _, d := range avail {
		has[d.Key] = true
	}
	if !has["kopf"] {
		return list
	}
	var det *rasterBlock
	for i := range list {
		switch list[i].Key {
		case "kopf":
			return list
		case "detail":
			det = &list[i]
		}
	}
	if det == nil {
		return list
	}
	d := *det
	kh := d.Height / 4
	if kh < 1 {
		kh = 1
	}
	if d.Height-kh < 2 {
		kh = 1
	}
	is := d.Span * 4 / 9
	if d.Span-is < 3 {
		is = d.Span - 3
	}
	if is < 2 {
		is = 2
	}
	out := make([]rasterBlock, 0, len(list)+2)
	for _, b := range list {
		if b.Key == "detail" {
			continue
		}
		out = append(out, b)
	}
	return append(out,
		rasterBlock{Key: "kopf", Col: d.Col, Row: d.Row, Span: d.Span, Height: kh},
		rasterBlock{Key: "info", Col: d.Col, Row: d.Row + kh, Span: is, Height: d.Height - kh},
		rasterBlock{Key: "allgemein", Col: d.Col + is, Row: d.Row + kh, Span: d.Span - is, Height: d.Height - kh})
}

// rasterDetailUnion: das Rechteck aller sichtbaren Inhaltsbausteine einer Stammseite. Ohne
// Aufteilung der Seite (z. B. die Liste ohne gewählten Eintrag) füllt der Inhalt dieses Rechteck.
func rasterDetailUnion(list []rasterBlock) (rasterBlock, bool) {
	var u rasterBlock
	ok := false
	c2, r2 := 0, 0
	for _, b := range list {
		if b.Hidden || (b.Key != "kopf" && b.Key != "info" && b.Key != "allgemein") {
			continue
		}
		if !ok {
			u, c2, r2, ok = b, b.Col+b.Span, b.Row+b.Height, true
			continue
		}
		if b.Col < u.Col {
			u.Col = b.Col
		}
		if b.Row < u.Row {
			u.Row = b.Row
		}
		if e := b.Col + b.Span; e > c2 {
			c2 = e
		}
		if e := b.Row + b.Height; e > r2 {
			r2 = e
		}
	}
	if !ok {
		return rasterBlock{}, false
	}
	u.Key, u.Span, u.Height = "detail", c2-u.Col, r2-u.Row
	return u, true
}

// rasterProgram: Grundanordnung (die feste Lage vor dem Rastermodus) für die verfügbaren Bausteine.
func rasterProgram(avail []rasterDef) []rasterBlock {
	out := make([]rasterBlock, 0, len(avail))
	for _, d := range avail {
		out = append(out, rasterBlock{Key: d.Key, Col: d.Col, Row: d.Row, Span: d.Span, Height: d.High, Hidden: !d.On})
	}
	return rasterPack(out, avail, "")
}

// rasterNormalize: bekannte und verfügbare Bausteine je einmal, Werte im Raster, fehlende in der
// Grundlage (ausgeblendet, außer Baum und Inhalt), der Inhalt immer sichtbar, dann gepackt.
func rasterNormalize(list []rasterBlock, avail []rasterDef) []rasterBlock {
	have := map[string]bool{}
	for _, d := range avail {
		have[d.Key] = true
	}
	seen := map[string]bool{}
	var out []rasterBlock
	for _, b := range list {
		if !have[b.Key] || seen[b.Key] {
			continue
		}
		seen[b.Key] = true
		out = append(out, b)
	}
	for _, d := range avail {
		if !seen[d.Key] {
			out = append(out, rasterBlock{Key: d.Key, Col: d.Col, Row: d.Row, Span: d.Span, Height: d.High, Hidden: !d.On})
		}
	}
	return rasterPack(out, avail, "")
}

// rasterClamp: Breite, Höhe und Lage in die Grenzen des Rasters und des Bausteins.
func rasterClamp(b rasterBlock, d rasterDef) rasterBlock {
	clamp := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	b.Span = clamp(b.Span, d.MinSpan, rasterCols)
	b.Height = clamp(b.Height, d.MinHeight, rasterMaxRows)
	b.Col = clamp(b.Col, 1, rasterCols-b.Span+1)
	b.Row = clamp(b.Row, 1, rasterMaxRows-b.Height+1)
	if d.Fixed {
		b.Hidden = false
	}
	return b
}

// rasterPack: setzt jeden sichtbaren Baustein auf seine Lage, wenn sie frei ist; sonst schmaler
// bzw. niedriger innerhalb seiner bisherigen Fläche; sonst auf den ersten freien Platz; passt er
// nicht, in Mindestgröße; sonst wird er ausgeblendet (der Inhalt nie). Reihenfolge: first (der gerade bewegte Baustein), dann der Inhalt, dann nach Lage (Zeile,
// Spalte). Ergebnis in der Reihenfolge von rasterDefs. Gleiche Regeln wie pack() in pdh-raster.js.
func rasterPack(list []rasterBlock, avail []rasterDef, first string) []rasterBlock {
	defs := map[string]rasterDef{}
	for _, d := range avail {
		defs[d.Key] = d
	}
	work := make([]rasterBlock, 0, len(list))
	for _, b := range list {
		d, ok := defs[b.Key]
		if !ok {
			continue
		}
		work = append(work, rasterClamp(b, d))
	}
	prio := func(b rasterBlock) int {
		switch {
		case first != "" && b.Key == first:
			return 0
		case defs[b.Key].Fixed:
			return 1
		}
		return 2
	}
	idx := make([]int, len(work))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, c int) bool {
		x, y := work[idx[a]], work[idx[c]]
		if px, py := prio(x), prio(y); px != py {
			return px < py
		}
		if x.Row != y.Row {
			return x.Row < y.Row
		}
		return x.Col < y.Col
	})
	var g [rasterMaxRows + 1][rasterCols + 1]bool
	fits := func(r, c, s, h int) bool {
		if r < 1 || c < 1 || c+s-1 > rasterCols || r+h-1 > rasterMaxRows {
			return false
		}
		for y := r; y < r+h; y++ {
			for x := c; x < c+s; x++ {
				if g[y][x] {
					return false
				}
			}
		}
		return true
	}
	take := func(r, c, s, h int) {
		for y := r; y < r+h; y++ {
			for x := c; x < c+s; x++ {
				g[y][x] = true
			}
		}
	}
	free := func(s, h int) (int, int) {
		for r := 1; r+h-1 <= rasterMaxRows; r++ {
			for c := 1; c+s-1 <= rasterCols; c++ {
				if fits(r, c, s, h) {
					return r, c
				}
			}
		}
		return 0, 0
	}
	// shrink: innerhalb der bisherigen Fläche die breiteste freie Lage in derselben Zeile, erst in
	// voller Höhe, dann niedriger – so weicht ein Nachbar zur Seite aus, statt nach unten zu springen.
	shrink := func(b *rasterBlock, d rasterDef) (int, int, int, bool) {
		for h := b.Height; h >= d.MinHeight; h-- {
			for s := b.Span; s >= d.MinSpan; s-- {
				for c := b.Col; c+s <= b.Col+b.Span; c++ {
					if fits(b.Row, c, s, h) {
						return s, c, h, true
					}
				}
			}
		}
		return 0, 0, 0, false
	}
	for _, i := range idx {
		b := &work[i]
		if b.Hidden {
			continue
		}
		d := defs[b.Key]
		if !fits(b.Row, b.Col, b.Span, b.Height) {
			if s, c, h, ok := shrink(b, d); ok { // erst an Ort und Stelle schmaler bzw. niedriger
				b.Span, b.Col, b.Height = s, c, h
			} else if r, c := free(b.Span, b.Height); r > 0 {
				b.Row, b.Col = r, c
			} else if r, c := free(d.MinSpan, d.MinHeight); r > 0 {
				b.Row, b.Col, b.Span, b.Height = r, c, d.MinSpan, d.MinHeight
			} else if d.Fixed { // kann nur bei zerstörten Daten passieren: dann eben oben links
				b.Row, b.Col = 1, 1
			} else {
				b.Hidden = true
				continue
			}
		}
		take(b.Row, b.Col, b.Span, b.Height)
	}
	out := make([]rasterBlock, 0, len(work))
	for _, d := range avail {
		for _, b := range work {
			if b.Key == d.Key {
				out = append(out, b)
			}
		}
	}
	return out
}

// rasterRowsUsed: unterste belegte Zeile (mindestens 1).
func rasterRowsUsed(list []rasterBlock) int {
	n := 1
	for _, b := range list {
		if !b.Hidden && b.Row+b.Height-1 > n {
			n = b.Row + b.Height - 1
		}
	}
	return n
}

// rasterStyle: Lage aller Bausteine als CSS-Variablen am Raster (.wt). Nur Zahlen und bekannte
// Schlüssel aus dem geprüften Modell – deshalb ein fester, vertrauenswürdiger Stil.
func rasterStyle(list []rasterBlock) template.CSS {
	var sb strings.Builder
	sb.WriteString("--wt-rows:" + itoa(rasterRowsUsed(list)))
	for _, b := range list {
		if _, ok := rasterDefByKey(b.Key); !ok || b.Hidden {
			continue
		}
		sb.WriteString(";--rb-" + b.Key + "-c:" + itoa(b.Col) + " / span " + itoa(b.Span))
		sb.WriteString(";--rb-" + b.Key + "-r:" + itoa(b.Row) + " / span " + itoa(b.Height))
	}
	if u, ok := rasterDetailUnion(list); ok { // Stammseite: ungeteilter Inhalt füllt das Rechteck der drei Bausteine
		sb.WriteString(";--rb-detail-c:" + itoa(u.Col) + " / span " + itoa(u.Span))
		sb.WriteString(";--rb-detail-r:" + itoa(u.Row) + " / span " + itoa(u.Height))
	}
	return template.CSS(sb.String())
}

// rasterClass: Klassen am Raster: wt-raster, je ausgeblendeten Baustein wt-rno-<schlüssel> und
// wt-rextra, wenn ein Zusatzbaustein (nicht Baum, nicht Inhalt) sichtbar ist – nur dann stellt
// das Handy die Seite untereinander (worktree.css).
func rasterClass(list []rasterBlock) string {
	s := " wt-raster"
	extra := false
	for _, b := range list {
		if b.Hidden {
			s += " wt-rno-" + b.Key
		} else if !rasterIsContent(b.Key) {
			extra = true
		}
	}
	if extra {
		s += " wt-rextra"
	}
	return s
}

// ── Seitenkennung ───────────────────────────────────────────────────────────────

// rasterPageKey: Kennung der Seite für den Speicher – BaseData.Page klein, „_“ als „-“; nur
// Seiten aus dem Register der Seitenvorlagen (Menüeinträge und weitere Seiten), sonst "".
func rasterPageKey(page string) string {
	k := rasterKeyOf(page)
	if _, ok := rasterKnownPages()[k]; k == "" || !ok {
		return ""
	}
	return k
}

// rasterMetaKey: Schlüssel für „wer und wann“ (setUIMeta) – derselbe, unter dem templateTipFor
// liest (Menüschlüssel der Seite, sonst BaseData.Page), nicht die Raster-Kennung.
func rasterMetaKey(key string) string {
	page := rasterKnownPages()[key]
	if k := navKeyForPage(page); k != "" {
		return k
	}
	if page != "" {
		return page
	}
	return key
}

func rasterKeyOf(page string) string {
	k := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(page)), "_", "-")
	if k == "" || len(rasterPagePrefix)+len(k) > 40 || k[0] < 'a' || k[0] > 'z' {
		return ""
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return ""
		}
	}
	return k
}

// rasterKnownPages: alle Seitenkennungen der Menüeinträge und weiteren Seiten (page_templates.go),
// einmal gebildet.
// Wert: die Seite (BaseData.Page) zur Kennung, die erste gewinnt.
var rasterKnownPages = sync.OnceValue(func() map[string]string {
	m := map[string]string{}
	add := func(page string) {
		if k := rasterKeyOf(page); k != "" {
			if _, ok := m[k]; !ok {
				m[k] = page
			}
		}
	}
	for _, d := range navDefs {
		add(d.Page)
	}
	for _, u := range pageExtraUses {
		add(u.Page)
	}
	return m
})

// ── Daten je Seite für Rahmen, Menüband und Skript ───────────────────────────────

// rasterSlot: hängt an BaseData (nur im neuen Rahmen für angemeldete Personen, nicht am Terminal
// des Systembenutzers und nicht in der Kurzsitzung am Leitstand). Liest die Anordnung erst, wenn
// eine Seite mit Baum sie braucht, und nur einmal je Anfrage.
type rasterSlot struct {
	firmOK bool // Firmenvorgabe setzen und entfernen (system.ui_defaults überall)
	load   func(page string) (own, firm []byte, err error)
	key    string
	done   bool
	view   rasterView
}

// rasterView: alles, was frame.gohtml, das Menüband und pdh-raster.js brauchen.
type rasterView struct {
	On      bool         // eigene oder Firmenanordnung gilt (sonst die feste Grundanordnung)
	Edit    bool         // die Person darf die Seite anordnen
	Class   string       // "" oder " wt-raster wt-rno-…"
	Style   template.CSS // CSS-Variablen der Lage
	Extras  []rasterExtra
	HasOwn  bool
	HasFirm bool
	CanFirm bool
	Boot    rasterBoot
}

// rasterExtra: ein weiterer Baustein mit Inhalt (Kennzahlen, Schnellstart).
type rasterExtra struct {
	Key, Label, Icon string
	Chips            []workChip
	Total            int
	Plural, Summary  string
	Quick            []ribbonItem
}

// rasterBoot: Datenblock für pdh-raster.js (frame.gohtml, id="pdh-raster").
type rasterBoot struct {
	Page     string          `json:"page"`
	Blocks   []rasterBlock   `json:"blocks"`
	Program  []rasterBlock   `json:"program"`
	Fallback []rasterBlock   `json:"fallback"` // ohne eigene Anordnung: Firma, sonst Programm
	Defs     []rasterBootDef `json:"defs"`
	Source   string          `json:"source"` // own, firm, program
	CanFirm  bool            `json:"canFirm"`
	HasFirm  bool            `json:"hasFirm"`
	SaveURL  string          `json:"saveURL"`
	FirmURL  string          `json:"firmURL"`
}

type rasterBootDef struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Icon      string `json:"icon"`
	MinSpan   int    `json:"minSpan"`
	MinHeight int    `json:"minHeight"`
	Fixed     bool   `json:"fixed"`
}

// Raster: Anordnung der Seite mit Baum (frame.gohtml). Ohne Baum, ohne Berechtigung zum Anordnen
// oder für unbekannte Seiten: leer (Grundanordnung, kein Anpassen).
func (b BaseData) Raster() rasterView {
	tv := b.SideTree()
	if tv == nil || b.raster == nil || b.IsSystemUser || b.IsBoardVisit {
		return rasterView{}
	}
	key := rasterPageKey(b.Page)
	if key == "" {
		return rasterView{}
	}
	s := b.raster
	if s.done && s.key == key {
		return s.view
	}
	var own, firm []byte
	if s.load != nil {
		var err error
		own, firm, err = s.load(key)
		if err != nil { // Lesefehler: feste Grundanordnung, Anpassen aus (nie still die Vorgabe überschreiben)
			componentLog("system").Warn().Err(err).Str("seite", key).Msg("raster laden")
			s.key, s.done, s.view = key, true, rasterView{}
			return s.view
		}
	}
	s.key, s.done, s.view = key, true, buildRasterView(&b, tv, key, own, firm, s.firmOK)
	return s.view
}

// rasterAvail: Bausteine, die diese Seite hat – Baum und Inhalt immer, Kennzahlen mit Ansichten
// (Zahlen des Baums, schon nach Recht gefiltert), Schnellstart mit Einträgen des Bereichs (nach
// Recht, quickGroup).
func rasterAvail(b *BaseData, tv *treeView) ([]rasterDef, []rasterExtra) {
	var avail []rasterDef
	var extras []rasterExtra
	for _, d := range rasterDefsFor(rasterPageKey(b.Page)) {
		switch d.Key {
		case "tree", "detail", "kopf", "info", "allgemein":
			avail = append(avail, d)
		case "kennzahlen":
			if len(tv.Chips) > 0 {
				avail = append(avail, d)
				extras = append(extras, rasterExtra{Key: d.Key, Label: tr(b.Lang, d.Label), Icon: d.Icon, Chips: tv.Chips,
					Total: tv.Total, Plural: tv.Plural, Summary: tv.Summary})
			}
		case "schnellstart":
			if g, ok := quickGroup(b); ok {
				avail = append(avail, d)
				// Kopie ohne „aktiv“: aria-current="page" steht schon im Band (kein zweites)
				quick := make([]ribbonItem, len(g.Items))
				for i, q := range g.Items {
					q.On = false
					quick[i] = q
				}
				extras = append(extras, rasterExtra{Key: d.Key, Label: tr(b.Lang, d.Label), Icon: d.Icon, Quick: quick})
			}
		}
	}
	return avail, extras
}

func buildRasterView(b *BaseData, tv *treeView, key string, own, firm []byte, canFirm bool) rasterView {
	avail, extras := rasterAvail(b, tv)
	program := rasterProgram(avail)
	parse := func(raw []byte) ([]rasterBlock, bool) {
		if len(raw) == 0 {
			return nil, false
		}
		var l []rasterBlock
		if json.Unmarshal(raw, &l) != nil || len(l) == 0 {
			return nil, false
		}
		return rasterNormalize(rasterUpgrade(l, avail), avail), true
	}
	v := rasterView{Edit: true, CanFirm: canFirm, Extras: extras}
	fallback, source := program, "program"
	if l, ok := parse(firm); ok {
		fallback, source, v.HasFirm = l, "firm", true
	}
	cur := fallback
	if l, ok := parse(own); ok {
		cur, source, v.HasOwn = l, "own", true
	}
	if source != "program" {
		v.On, v.Class, v.Style = true, rasterClass(cur), rasterStyle(cur)
	}
	defs := make([]rasterBootDef, 0, len(avail))
	for _, d := range avail {
		defs = append(defs, rasterBootDef{Key: d.Key, Label: tr(b.Lang, d.Label), Icon: d.Icon, MinSpan: d.MinSpan, MinHeight: d.MinHeight, Fixed: d.Fixed})
	}
	v.Boot = rasterBoot{Page: key, Blocks: cur, Program: program, Fallback: fallback, Defs: defs, Source: source,
		CanFirm: canFirm, HasFirm: v.HasFirm, SaveURL: "/ui/raster/" + key, FirmURL: "/ui/raster/" + key + "/firm"}
	return v
}

// rasterGroup: Gruppe „Seite anordnen“ im Band Ansicht (nur auf Seiten mit Baum, die die Person
// anordnen darf). Bausteine, Zurücksetzen, Speichern und Verwerfen gelten nur, während die Seite
// angeordnet wird (data-when="raster", Klasse html.pdh-raster-edit) – eigener Zustand, weil
// Einstellseiten schon beim Laden eine Bearbeitung von pdh-edit.js offen halten. Die Firmenvorgabe
// nur mit system.ui_defaults überall, sonst grau mit Grund.
func rasterGroup(b *BaseData) (ribbonGroup, bool) {
	rv := b.Raster()
	if !rv.Edit {
		return ribbonGroup{}, false
	}
	l := func(s string) string { return tr(b.Lang, s) }
	it := func(key, label, icon, action, arg, when string) ribbonItem {
		return ribbonItem{Key: key, Label: l(label), Icon: icon, Action: action, Arg: arg, When: when}
	}
	start := it("raster-start", "Anordnen", "ti-layout-grid-add", "raster-edit", "", "raster-idle")
	start.Tip = l("Baum, Inhalt und Bausteine dieser Seite auf dem Raster anordnen")
	blocks := it("raster-blocks", "Bausteine", "ti-layout-list", "", "", "raster")
	blocks.Tip = l("Bausteine ein- oder ausblenden – der Inhalt bleibt immer")
	hidden := map[string]bool{}
	for _, x := range rv.Boot.Blocks {
		hidden[x.Key] = x.Hidden
	}
	for _, d := range rv.Boot.Defs {
		if d.Fixed {
			continue
		}
		t := it("raster-toggle-"+d.Key, d.Label, d.Icon, "raster-toggle", d.Key, "")
		t.On = !hidden[d.Key]
		blocks.Menu = append(blocks.Menu, t)
	}
	reset := it("raster-reset", "Zurücksetzen", "ti-restore", "raster-reset", "", "raster")
	reset.Tip = l("Auf die Vorgabe der Firma bzw. die Grundanordnung zurück – bis zum Speichern rückgängig zu machen")
	save := it("raster-save", "Speichern", "ti-device-floppy", "raster-save", "", "raster")
	save.Primary = true
	cancel := it("raster-cancel", "Verwerfen", "ti-x", "raster-cancel", "", "raster")
	firm := it("raster-firm", "Als Firmenvorgabe", "ti-building", "raster-firm", "", "")
	firm.Tip = l("Diesen Seitenaufbau als Vorgabe für alle setzen")
	if !rv.CanFirm {
		firm.Why = l("Nur mit dem Recht „Oberfläche: Vorgaben für Firma und Rollen“ überall.")
	}
	items := []ribbonItem{start, blocks, reset, save, cancel, firm}
	if rv.HasFirm && rv.CanFirm {
		fr := it("raster-firm-reset", "Firmenvorgabe entfernen", "ti-building-off", "raster-firm-reset", "", "raster-idle")
		items = append(items, fr)
	}
	return ribbonGroup{Label: l("Seite anordnen"), Items: items}, true
}

// rasterRead: eigene Anordnung und Firmenvorgabe einer Seite in einer Abfrage.
func (h *Handler) rasterRead(ctx context.Context, uid, key string) (own, firm []byte, err error) {
	if h.db == nil || uid == "" {
		return nil, nil, nil
	}
	var f *string
	err = h.db.QueryRow(ctx, `SELECT (SELECT widgets FROM user_widget_layouts WHERE user_id = $1::uuid AND page = $2),
		(SELECT value FROM app_settings WHERE key = $3)`, uid, rasterPagePrefix+key, keyRasterDefault+key).Scan(&own, &f)
	if err != nil {
		return nil, nil, err
	}
	if f != nil {
		firm = []byte(*f)
	}
	return own, firm, nil
}
