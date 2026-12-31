// Package protocol: Protokolle als eigene Einträge – Vorlagen (Daten), PDF-Ausgabe,
// Speicher und Zeitschlitze der Regeln. Ohne Web und ohne Rechte; die liegen in
// internal/web/protocol_*.go.
package protocol

import "slices"

// Kind ist die Protokollart. Jede Art hat eine eigene
// mitgelieferte Vorlage.
type Kind string

const (
	KindMaintenance Kind = "maintenance"
	KindTime        Kind = "time"
	KindWeek        Kind = "week"     // Wochenbericht Vorgänge
	KindPlanning    Kind = "planning" // Vorgangsplanung (Blick nach vorn)
	KindProject     Kind = "project"  // Projekt- bzw. Meilensteinprotokoll
)

// Kinds: alle Arten in der Reihenfolge der Oberfläche.
var Kinds = []Kind{KindMaintenance, KindTime, KindWeek, KindPlanning, KindProject}

// Report: Berichte über viele Vorgänge eines Bereichs (Wochenbericht, Planung).
func (k Kind) Report() bool { return k == KindWeek || k == KindPlanning }

// Label der Art (deutsch; die Oberfläche übersetzt).
func (k Kind) Label() string {
	switch k {
	case KindMaintenance:
		return "Wartungsprotokoll"
	case KindTime:
		return "Zeitprotokoll"
	case KindWeek:
		return "Wochenbericht Vorgänge"
	case KindPlanning:
		return "Vorgangsplanung"
	case KindProject:
		return "Projektprotokoll"
	}
	return string(k)
}

// Prefix des Nummernkreises.
func (k Kind) Prefix() string {
	switch k {
	case KindMaintenance:
		return "WP"
	case KindTime:
		return "ZP"
	case KindWeek:
		return "WB"
	case KindPlanning:
		return "VP"
	case KindProject:
		return "PP"
	}
	return "PR"
}

// Valid: Art, die es in diesem Stand gibt.
func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

// Elementarten einer Vorlage.
const (
	ElText      = "text"      // Text mit {Platzhaltern}
	ElField     = "field"     // Bezeichnung (Text) und Wert (Field)
	ElTable     = "table"     // Zeilen aus Source, Columns wählbar
	ElKPI       = "kpi"       // Zahl groß, Bezeichnung darunter
	ElImage     = "image"     // Bild aus Data.Images[Field]
	ElPhotos    = "photos"    // Fotoreihe aus Data.Photos[Source]
	ElLine      = "line"      // waagrechte Linie
	ElBox       = "box"       // Kasten
	ElSignature = "signature" // Unterschriftslinien, Beschriftungen mit | getrennt
	ElLive      = "live"      // Live-Objekt einer Folie: Daten, die beim Anzeigen frisch gelesen werden (Live)
	ElQR        = "qr"        // QR-Code (nur Etiketten): Field nennt das Feld der Art
	ElClock     = "clock"     // Uhr oder Datum (nur Folien): Field nennt das Format (document.ClockFormats), läuft am Bildschirm mit
	ElValue     = "value"     // Kennzahl/Messwert (nur Folien, Paket 2): Value nennt die Quelle; der Wert wird beim Anzeigen frisch gelesen
	ElBarcode   = "barcode"   // Strichcode Code 128 (nur Etiketten, Paket 3): Field nennt das Feld der Art, sonst gilt Text; Hri = Klartext darunter
	ElRepeat    = "repeat"    // Wiederholbereich: die Objekte innerhalb des Rahmens einmal je Zeile der Quelle (Source), siehe repeat.go

	// Eingabeobjekte der Ausfüllformulare (Dokumentart form.fill, D9a). Jedes trägt eine Input-Beschreibung.
	ElInText   = "in.text"   // Text, kurz oder mehrzeilig
	ElInNumber = "in.number" // Zahl mit Einheit, Min und Max
	ElInDate   = "in.date"   // Datum
	ElInChoice = "in.choice" // Auswahl aus fester Liste (einfach oder mehrfach, auch Ja/Nein)
	ElInCheck  = "in.check"  // Haken
	ElInPhoto  = "in.photo"  // Foto, eines bis mehrere
	ElInSign   = "in.sign"   // Unterschrift (wird jedes Mal frisch gezeichnet)
	ElInRef    = "in.ref"    // Bezug auf Anlage, Messmittel, Teil, Person oder Lagerort
)

// InputTypes: die Eingabeobjekte in fester Reihenfolge.
var InputTypes = []string{ElInText, ElInNumber, ElInDate, ElInChoice, ElInCheck, ElInPhoto, ElInSign, ElInRef}

// IsInput: ist der Objekttyp ein Eingabeobjekt?
func IsInput(t string) bool {
	for _, x := range InputTypes {
		if x == t {
			return true
		}
	}
	return false
}

// Input beschreibt ein Eingabeobjekt. Die Schlüsselkennung bleibt über Revisionen stabil: die Antworten einer
// Instanz hängen an ihr.
type Input struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Required  bool     `json:"required,omitempty"`
	Help      string   `json:"help,omitempty"`
	Multiline bool     `json:"multiline,omitempty"`  // in.text
	Unit      string   `json:"unit,omitempty"`       // in.number
	Min       *float64 `json:"min,omitempty"`        // in.number
	Max       *float64 `json:"max,omitempty"`        // in.number
	Options   []string `json:"options,omitempty"`    // in.choice
	Multi     bool     `json:"multi,omitempty"`      // in.choice: Mehrfachauswahl
	Ref       string   `json:"ref,omitempty"`        // in.ref: asset, gauge, part, person, storage
	MaxPhotos int      `json:"max_photos,omitempty"` // in.photo: 1 bis 10
	Counter   bool     `json:"counter,omitempty"`    // in.sign: Gegenzeichnung durch eine andere Person
	ShowIf    *ShowIf  `json:"show_if,omitempty"`    // sichtbar nur, wenn ein früheres Feld passt
}

// ShowIf: Bedingung „sichtbar wenn“ auf ein früheres Eingabeobjekt (Op: eq, ne, set, unset).
type ShowIf struct {
	Key   string `json:"key"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

// Template ist eine Vorlage. Maße in Millimetern; X und Y zählen vom linken Rand
// und vom Anfang des jeweiligen Bereichs (Kopf, Inhalt, Fuß).
type Template struct {
	Key     string    `json:"key"`
	Kind    Kind      `json:"kind"`
	Name    string    `json:"name"`
	Margin  float64   `json:"margin"`
	HeaderH float64   `json:"header_h"`
	FooterH float64   `json:"footer_h"`
	Header  []Element `json:"header"`
	Body    []Element `json:"body"`
	Footer  []Element `json:"footer"`
	// Firmenweiter Kopf und Fuß (letterhead.go). HeadMode/FootMode: Wahl des Dokuments; die übrigen setzt der Aufbau.
	HeadMode   string  `json:"head_mode,omitempty"`
	FootMode   string  `json:"foot_mode,omitempty"`
	HeadMargin float64 `json:"head_margin,omitempty"`  // Rand des Kopfs, wenn er vom Inhalt abweicht
	FootMargin float64 `json:"foot_margin,omitempty"`  // ebenso für den Fuß
	DocHeaderH float64 `json:"doc_header_h,omitempty"` // Höhe des Dokumentenkopfs (erstes Element des Kopfs)
	Landscape  bool    `json:"landscape,omitempty"`    // A4 quer (Vorschau des Firmenkopfs im Querformat)
	// More: weitere Seitenarten; jede beginnt ein neues Blatt mit eigenem Kopf, Fuß und Rand (pages.go).
	More []PageSet `json:"more,omitempty"`
}

// Element einer Vorlage. Elemente, deren Höhenbereiche sich überlappen, stehen
// nebeneinander; wächst eines, rückt alles darunter nach.
type Element struct {
	Type      string   `json:"type"`
	Text      string   `json:"text,omitempty"`
	Field     string   `json:"field,omitempty"`
	Source    string   `json:"source,omitempty"`
	X         float64  `json:"x"`
	Y         float64  `json:"y"`
	W         float64  `json:"w"`
	H         float64  `json:"h"`
	Columns   []Column `json:"columns,omitempty"`
	Style     Style    `json:"style,omitempty"`
	HideEmpty bool     `json:"hide_empty,omitempty"` // ohne Inhalt entfällt samt Höhe
	When      string   `json:"when,omitempty"`       // nur, wenn Feld oder Tabelle Inhalt hat
	Lock      bool     `json:"lock,omitempty"`       // von der Firmenvorlage gesperrt: Ableitungen dürfen das Objekt nicht ändern
	// Nur Wiederholbereich: Spalten nebeneinander (0 = 1) und Abstand zwischen den Wiederholungen in mm.
	Cols int     `json:"cols,omitempty"`
	Gap  float64 `json:"gap,omitempty"`
	// Tabelle und Wiederholbereich: Spalte, nach der gruppiert wird, und Spalte mit Zwischensumme je Gruppe (group.go).
	GroupBy  string `json:"group_by,omitempty"`
	GroupSum string `json:"group_sum,omitempty"`
	Live      *Live    `json:"live,omitempty"`       // nur bei Type „live“ (Folien)
	// Nur Etiketten (Dokumentarten label.*): Zeilenzahl, Zeichengrenze, Vorsatz, ausgeblendet.
	Lines  int    `json:"lines,omitempty"`
	// MinSize: kleinste Schrift in pt – der Text bricht um und wird bis dahin kleiner, statt abgeschnitten zu werden (0 = aus)
	MinSize float64 `json:"min_size,omitempty"`
	Max    int    `json:"max,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
	Hri    bool   `json:"hri,omitempty"` // nur Barcode: Klartext unter den Strichen
	// Nur Ausfüllformulare (Dokumentart form.fill): Beschreibung des Eingabeobjekts.
	Input *Input `json:"input,omitempty"`
	// Gemeinsamer Designer (Schema 1, alles optional; Prüfung in document/profile.go): stabile Kennung, Ebene,
	// im Designer gesperrt, Anzeigename, Drehung in Grad, Text als Abschnitte, Bild-Asset samt Anpassung und Alternativtext.
	ID     string `json:"id,omitempty"`
	Z      int    `json:"z,omitempty"`
	Locked bool   `json:"locked,omitempty"`
	Name   string `json:"name,omitempty"`
	Rot    int    `json:"rot,omitempty"`
	Runs   []Run  `json:"runs,omitempty"`
	Asset  string `json:"asset,omitempty"`
	Fit    string `json:"fit,omitempty"`
	Alt    string `json:"alt,omitempty"`
	// Nur Folien (Paket 2): Kennzahl/Messwert (Type „value“).
	Value *ValueSpec `json:"value,omitempty"`

	kids []Element // Objekte eines Wiederholbereichs beim Zeichnen (splitRepeats)
}

// Quellen eines Messwert-Objekts einer Folie.
const (
	ValueSrcMeter   = "meter"   // Messstelle der Energiedaten (Ref = Messstelle)
	ValueSrcMeasure = "measure" // Messgröße einer Anlage (Ref = Anlage, Field = Messgröße)
	ValueSrcMapping = "mapping" // Wert einer Import-Zuordnung, z. B. aus dem Explorer (Ref = Zuordnung, an eine Anlage gebunden)
)

// ValueSpec beschreibt ein Messwert-Objekt: woher der Wert kommt und wie er angezeigt wird. Der Wert steht nicht im Dokument; er wird
// bei jedem Anzeigen mit den Rechten des Betrachters gelesen (an der Anlage der Quelle). Warn und Crit sind Schwellen (Richtung
// Dir: „above“ = ab dem Wert, „below“ = bis zum Wert); StaleMin: nach so vielen Minuten ohne neuen Wert wird er grau (0 = nie).
type ValueSpec struct {
	Src      string   `json:"src"`
	Ref      string   `json:"ref"`
	Field    string   `json:"field,omitempty"`
	Label    string   `json:"label,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Decimals int      `json:"decimals,omitempty"`
	Warn     *float64 `json:"warn,omitempty"`
	Crit     *float64 `json:"crit,omitempty"`
	Dir      string   `json:"dir,omitempty"`
	StaleMin int      `json:"stale_min,omitempty"`
}

// Run: ein Textabschnitt eines Textobjekts (kein HTML). Para ist die Absatzart (p, h1, h2, li, ol) und gilt ab dem
// Abschnitt bis zum nächsten Abschnitt mit eigener Absatzart; Size ist die Schriftgröße in Punkt (0 = die des Objekts).
type Run struct {
	Text   string  `json:"text"`
	Para   string  `json:"para,omitempty"`
	Bold   bool    `json:"b,omitempty"`
	Italic bool    `json:"i,omitempty"`
	Under  bool    `json:"u,omitempty"`
	Fg     string  `json:"fg,omitempty"`
	Hl     string  `json:"hl,omitempty"`
	Size   float64 `json:"size,omitempty"`
}

// Live beschreibt ein Live-Objekt einer Folie: die Art (Vorgänge, Statistik, Planung, Aufgaben …) und ihre
// Einstellungen. Die Daten stehen nicht im Dokument – sie werden bei jedem Anzeigen mit den Rechten des
// anzeigenden Betrachters frisch gelesen.
type Live struct {
	Kind          string   `json:"kind"`
	Title         string   `json:"title,omitempty"`
	Body          string   `json:"body,omitempty"`
	InfraIDs      []string `json:"infra_ids,omitempty"`
	ShowFaults    bool     `json:"show_faults,omitempty"`
	ShowTickets   bool     `json:"show_tickets,omitempty"`
	StatsDays     int      `json:"stats_days,omitempty"`
	URL           string   `json:"url,omitempty"`
	ReloadMinutes int      `json:"reload_minutes,omitempty"`
	PlanRange     string   `json:"plan_range,omitempty"`
	PlanDays      int      `json:"plan_days,omitempty"`
	DepartmentIDs []string `json:"department_ids,omitempty"`
	ShiftPlanID   string   `json:"shift_plan_id,omitempty"`
	TaskRange     string   `json:"task_range,omitempty"`
	TaskUntil     string   `json:"task_until,omitempty"`
	YearMode      string   `json:"year_mode,omitempty"`
	OnlyActive    bool     `json:"only_active,omitempty"`
	ProjectID     string   `json:"project_id,omitempty"` // Folie „Meilensteine eines Projekts“
}

// Column einer Tabelle.
type Column struct {
	Key   string  `json:"key"`
	Title string  `json:"title,omitempty"`
	W     float64 `json:"w"`
	Align string  `json:"align,omitempty"` // L, C, R
}

// Style eines Elements.
type Style struct {
	Size         float64 `json:"size,omitempty"`
	Bold         bool    `json:"bold,omitempty"`
	Italic       bool    `json:"italic,omitempty"`
	Gray         int     `json:"gray,omitempty"` // Schriftgrau 0 (schwarz) bis 200
	Align        string  `json:"align,omitempty"`
	Underline    bool    `json:"underline,omitempty"` // Linie unter dem Element
	Grid         bool    `json:"grid,omitempty"`      // Tabelle mit Rahmen und Kopfzeile
	KeepWithNext bool    `json:"keep_with_next,omitempty"`
	Mono         bool    `json:"mono,omitempty"` // Festbreite (Etiketten)
	// Gemeinsamer Designer (optional): Schrift- und Hintergrundfarbe (#rrggbb), Schriftart (Schlüssel der festen Liste),
	// Zeilenabstand (Faktor), senkrechte Ausrichtung, Rand (Breite, Farbe), Ecken, Deckkraft 0 bis 100 (0 = voll).
	Fg          string  `json:"fg,omitempty"`
	Bg          string  `json:"bg,omitempty"`
	Font        string  `json:"font,omitempty"`
	LineH       float64 `json:"line,omitempty"`
	VAlign      string  `json:"valign,omitempty"`
	BorderW     float64 `json:"border,omitempty"`
	BorderColor string  `json:"border_color,omitempty"`
	Radius      float64 `json:"radius,omitempty"`
	Opacity     int     `json:"opacity,omitempty"`
}

// Data ist der Stand, aus dem ein Protokoll gedruckt wird.
type Data struct {
	Fields map[string]string   `json:"fields,omitempty"`
	Images map[string]string   `json:"images,omitempty"` // Dateipfade
	Tables map[string]Table    `json:"tables,omitempty"`
	Photos map[string][]string `json:"photos,omitempty"`
	// Answers: die Antworten eines ausgefüllten Formulars (D9b), je Schlüsselkennung des Eingabefelds. Fehlt die Liste
	// ganz, zeichnet das PDF leere Felder (Vorschau der Vorlage).
	Answers map[string]Answer `json:"answers,omitempty"`
}

// Answer: die Antwort auf ein Eingabefeld, so wie sie im PDF steht. Text und Auswahl sind schon fertig formatiert;
// Fotos und Unterschrift sind Dateipfade (PNG oder JPEG).
type Answer struct {
	Text      string   `json:"text,omitempty"`    // Text, Zahl, Datum, Bezug
	Chosen    []string `json:"chosen,omitempty"`  // gewählte Einträge einer Auswahl
	Checked   bool     `json:"checked,omitempty"` // Haken
	Photos    []string `json:"photos,omitempty"`
	SignImage string   `json:"sign_image,omitempty"`
	SignedBy  string   `json:"signed_by,omitempty"`
	SignedAt  string   `json:"signed_at,omitempty"`
	Number    *float64 `json:"-"` // Zahl als Zahl (Export nach Excel)
}

// Table: Zeilen einer Quelle; Empty steht da, wenn es keine gibt.
type Table struct {
	Rows  []Row  `json:"rows,omitempty"`
	Empty string `json:"empty,omitempty"`
	// RepeatGroup: Beginnt mitten in einer Gruppe eine neue Seite, steht deren Zwischenüberschrift dort noch einmal
	RepeatGroup bool `json:"repeat_group,omitempty"`
}

// Row einer Tabelle.
type Row struct {
	Cells  map[string]string `json:"cells,omitempty"`
	Group  string            `json:"group,omitempty"` // Zwischenüberschrift über die ganze Breite
	Sum    bool              `json:"sum,omitempty"`
	Muted  bool              `json:"muted,omitempty"`
	Tone   string            `json:"tone,omitempty"` // ok, bad – färbt die Spalte „rating“
	Sub    string            `json:"sub,omitempty"`  // kleine zweite Zeile unter der ersten Spalte
	Photos []string          `json:"photos,omitempty"`

	footer string // Zwischensumme einer Gruppe als eine Zeile, für den Wiederholbereich (group.go)
}
