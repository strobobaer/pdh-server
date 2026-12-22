package extsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Zustände eines Profils.
const (
	StateDraft  = "entwurf"
	StateTested = "getestet"
	StateArmed  = "scharf"
	StateHalted = "angehalten"
)

// Richtungen einer Feldzuordnung.
const (
	DirIn   = "herein"
	DirOut  = "hinaus"
	DirBoth = "beides"
)

// Arten der Wartelisten-Einträge.
const (
	KindUpdate  = "update"
	KindComment = "comment"
	// Rückmeldung (0.82.109): im PDH beendet bzw. wieder geöffnet. Eingestellt
	// allein von den Auslösern der Migration 253.
	KindClose  = "close"
	KindReopen = "reopen"
)

// Arten des Ziel-Datensatzes.
const (
	RefTicket = "ticket"
	RefFault  = "fault"
)

// TemplateFault ist die Vorlage „Störmeldung mit Anlage, Anlagenteil, Grund,
// Art und Kommentaren“ (Entwurf 3.8). Sie wird beim Anlegen eines Profils
// gewählt und bestimmt, welche Nachschlagetabellen der Schritt Quelle
// vorbereitet anbietet.
const TemplateFault = "sturmeldung"

// TemplateLookupLabels: die Nachschlagetabellen, die die Vorlage TemplateFault
// vorbereitet – in dieser Reihenfolge, mit ihrer Bezeichnung.
var TemplateLookupLabels = []string{"Anlage", "Anlagenteil", "Grund", "Art"}

// Standardwerte eines neuen Profils.
const (
	DefaultIntervalMinutes = 5
	DefaultMaxNew          = 200
)

// Fehlertexte an Verknüpfungen (sync_links.last_error), nach denen gesucht wird.
const (
	// LinkErrRecordGone: der verknüpfte PDH-Datensatz wurde gelöscht. Solche
	// Verknüpfungen werden nicht wiederholt (RetryLinks), nichts wird neu angelegt.
	LinkErrRecordGone = "Datensatz im PDH nicht mehr vorhanden"
	// LinkErrForeignGone: die Fremdzeile ist beim erneuten Versuch verschwunden.
	LinkErrForeignGone = "Meldung im Fremdsystem nicht mehr vorhanden"
	// LinkErrBadKey: der gespeicherte Schlüssel der Verknüpfung ist nicht lesbar.
	LinkErrBadKey = "Schlüssel der Verknüpfung ist ungültig"
	// LinkErrInterrupted: Ausgangswerte sind vorab gespeichert, das Schreiben ins
	// PDH ist noch nicht bestätigt. KEIN Endzustand: wird wiederholt.
	LinkErrInterrupted = "Übernahme unterbrochen"
	// LinkErrBackfillWaiting: rückwirkende Meldung, die über der Obergrenze je
	// Lauf lag; reserviert ohne Datensatz, ein späterer Lauf legt sie an. KEIN
	// Fehler und kein Endzustand: zählt nicht als fehlgeschlagen.
	LinkErrBackfillWaiting = "Rückwirkend, wartet auf Übernahme"
	// LinkErrFeedbackWaiting: Status oder Ende der Fremdzeile sind noch nicht verglichen,
	// weil die Rückmeldung einer Person wartet (feedback_in.go). KEIN Fehler: Ist sie
	// erledigt, liest RetryLinks die Zeile noch einmal, auch wenn sie sich nicht mehr ändert.
	LinkErrFeedbackWaiting = "Rückmeldung ins Fremdsystem wartet"
	// LinkErrPurged: der Vorgang wurde mit „Importe verwalten“ gelöscht, die Verknüpfung bleibt
	// als Sperre stehen, damit die Zeile nicht von selbst neu angelegt wird (Endzustand).
	LinkErrPurged = "Vorgang im PDH gelöscht – wird nicht neu eingelesen"
)

// ErrNotFound meldet, dass ein Datensatz nicht existiert.
var ErrNotFound = errors.New("abgleich: nicht gefunden")

// ErrSourceLocked: Verbindung, Schema, Tabelle und Schlüsselspalten eines
// Profils sind fest, sobald es eine Verknüpfung gibt (R31).
var ErrSourceLocked = errors.New("Quelle kann nicht mehr geändert werden, weil bereits Meldungen verknüpft sind – bitte ein neues Profil anlegen")

// ErrFeedbackNoComments: Die Rückmeldung überträgt Maßnahmen als Kommentar, das Profil
// hat aber keine Kommentartabelle – so ließe sich nichts hinausschreiben (0.82.109).
var ErrFeedbackNoComments = errors.New("Rückmeldung: Maßnahmen brauchen eine Kommentartabelle – lege sie im Schritt „Kommentare“ fest oder schalte im Schritt „Rückmeldung“ die Maßnahmen aus")

// Profile ordnet eine Fremdtabelle einem Ticket- oder Störmeldungsbestand zu.
type Profile struct {
	ID, Name, ConnectionID string
	DepartmentID           *string
	TargetType             string
	// RowTargetColumn: Ja/Nein-Spalte der Quelle, die JE ZEILE entscheidet, ob eine
	// Störung (Wert gleich RowTargetFaultValue) oder ein Ticket entsteht (Entwurf
	// 3.2). Leer = TargetType gilt für alle Zeilen. Ist sie gesetzt, gilt TargetType
	// weiter als Grundziel (Vorgabe für Vorgaben und Pflichtfelder), erzeugt aber
	// nur dann Datensätze, wenn die Spalte fehlt oder leer ist.
	RowTargetColumn, RowTargetFaultValue string
	// RowRule: Störungsregel (0.82.80) – Gruppen mit UND, untereinander ODER.
	// Ist sie gesetzt, gilt sie statt RowTargetColumn/RowTargetFaultValue; die
	// geltende Regel liefert EffectiveRowRule.
	RowRule RowRule
	// RowRules/RowDefault: Regel-Liste je Zielart (0.82.101) – die erste
	// zutreffende Regel bestimmt die Art der Zeile, sonst RowDefault. RowDefault
	// leer (und keine Regeln) = Regel-Modus aus. Sind sie gesetzt, gelten sie
	// statt RowRule und der Ja/Nein-Spalte (die alten Angaben werden beim
	// Speichern geleert); die geltende Liste liefert EffectiveRules.
	RowRules   []TargetRule
	RowDefault string
	// Template: die beim Anlegen gewählte Vorlage (Entwurf 3.8), z. B.
	// TemplateFault. Sie bestimmt, welche Nachschlagetabellen der Schritt
	// Quelle vorbereitet anbietet. Leer = ohne Vorlage angelegt.
	Template     string
	SourceSchema string
	SourceTable  string
	KeyColumns   []string
	ChangeColumn string
	ChangeKind   string // none | timestamp | rowversion
	// CreatedColumn: Anlagedatum-Spalte der Fremdtabelle (Datum oder Zeit, leer =
	// keine). Neue Zeilen mit Anlagedatum vor NotifyFrom sind rückwirkend (Spec
	// 4.10, R24). Kein zugeordnetes Feld, nie Teil von seen_values.
	CreatedColumn string
	FilterSQL     string
	WindowDays    int
	Defaults      map[string]string
	CommentTable  *CommentTable
	// CommentRules: Regel-Liste auf Spalten der Kommentartabelle (0.82.101) –
	// je Kommentarzeile Kommentar, Maßnahme oder Ursache (MatchComment).
	CommentRules           []CommentRule
	IntervalMinutes        int
	MaxNew                 int
	State, StateNote       string
	TestDryAt, TestWriteAt *time.Time
	// NotifyFrom ist der feste Stichtag für "rückwirkend" (R24): Tagesbeginn am
	// Ort des Servers des Tages, an dem das Profil ZUM ERSTEN MAL scharf wurde.
	// Gesetzt allein durch Store.Arm, genau einmal (nil -> Tagesbeginn). Weder
	// ein späteres Zurücksetzen auf Entwurf noch erneutes Scharfschalten noch
	// eine andere Anlagedatum-Spalte verschiebt ihn: alles seit dem ersten
	// Scharfschalten bleibt "neu" und benachrichtigt. nil = nie scharf gewesen.
	NotifyFrom *time.Time
	// CommentsFrom (Migration 247): Kommentare vor diesem Zeitpunkt kommen still
	// herein (der spätere von NotifyFrom und CommentsFrom gilt). Gesetzt beim
	// Update auf 0.82.101 für schon scharfe Profile – vorher kam kein Kommentar
	// herein, der erste Lauf bringt die ganze Geschichte. nil = nur NotifyFrom.
	CommentsFrom *time.Time
	// Feedback: Schritt „Rückmeldung“ (0.82.109) – Beenden und Maßnahmen gehen ins
	// Fremdsystem. nil = der Schritt wurde nie gespeichert.
	Feedback *Feedback
	// FeedbackFrom: seit wann die Rückmeldung eingeschaltet ist (nil = aus). Allein
	// SaveProfile/WriteProfile setzen den Wert, was hier steht, wird beim Speichern
	// nicht übernommen. Die Auslöser (Migration 253) stellen nur Einträge ein,
	// solange er gesetzt ist – vorher Erledigtes geht nie hinaus.
	FeedbackFrom *time.Time
	// AckReply: Eingangsbestätigung (0.82.337) – ein Kommentar am neu angelegten
	// Vorgang. nil = nie eingerichtet (aus). Ändern setzt das Profil nicht auf Entwurf.
	AckReply *AckReply
	// TimeZone: Zeitzone der Datums-/Zeitwerte im Fremdsystem (Spec 4.11): '' =
	// Ortszeit des PDH-Servers, 'UTC' oder ein IANA-Name. Gilt für das
	// Anlagedatum und zugeordnete Zeitfelder, nicht für reine Datumsspalten und
	// nie für Änderungsspalte, Cursor oder Änderungsmarke (siehe ForeignLocation).
	// Eine Änderung setzt das Profil auf Entwurf und lässt jede Zeile einmal neu
	// vergleichen (seen_mark der Verknüpfungen wird geleert).
	TimeZone  string
	NextRunAt *time.Time
	Cursor    string
	FailCount int
}

// CommentTable beschreibt die Kommentartabelle im Fremdsystem.
type CommentTable struct {
	Schema, Table, FKColumn, TextColumn, AuthorColumn, TimeColumn string
	// ResolvingColumn: Ja/Nein- oder Zahlenspalte, die einen Kommentar als Lösung
	// kennzeichnet (0.82.109, leer = keine). Leer weggelassen, damit gespeicherte
	// Angaben und Fingerabdruck alter Profile gleich bleiben.
	ResolvingColumn string `json:",omitempty"`
	// ReadOnly: gespeichert ohne „Schreiben erlaubt“ – Kommentare werden nur
	// geholt, nichts geht ins Fremdsystem (auch nicht nach dem Einschalten des
	// Schreibens, bis der Schritt „Kommentare“ neu gespeichert ist).
	ReadOnly bool `json:",omitempty"`
}

// MaxLookups: so viele Nachschlagetabellen darf ein Profil haben (Entwurf 3.1).
const MaxLookups = 8

// LookupFieldPrefix leitet die virtuelle Spalte einer Nachschlagetabelle ein.
// FieldMap.ForeignColumn trägt "<Präfix><Fremdspalte der Quelle>"; gelesen wird
// je Seite einmal aus der Nachschlagetabelle, nicht je Zeile.
const LookupFieldPrefix = "nachschlag:"

// Lookup löst die Werte einer Zahlenspalte der Quelle über eine Nachschlagetabelle
// in Text auf: Zahl in KeyColumn → Text aus TextColumn (Entwurf 3.1).
type Lookup struct {
	ID, ProfileID string
	Position      int
	// Label ist der Anzeigename (z. B. „Anlage“); leer = Tabellenname.
	Label string
	// ForeignColumn ist die Spalte der QUELLE mit der Nummer.
	ForeignColumn string
	// Schema/Table/KeyColumn/TextColumn benennen die Nachschlagetabelle.
	Schema, Table, KeyColumn, TextColumn string
}

// FieldKey ist der Wert, der in FieldMap.ForeignColumn steht (virtuelle Spalte).
func (l Lookup) FieldKey() string { return LookupFieldPrefix + l.ForeignColumn }

// DisplayName ist der Name der virtuellen Spalte in der Oberfläche: „Anlage.Name“.
func (l Lookup) DisplayName() string {
	label := strings.TrimSpace(l.Label)
	if label == "" {
		label = l.Table
	}
	return label + "." + l.TextColumn
}

// FieldMap ordnet eine Fremdspalte einem PDH-Feld zu.
type FieldMap struct {
	ID, ProfileID, ForeignColumn, PDHField, Direction string
	Translate                                         map[string]string
	FixedValue                                        *string
	Position                                          int
}

// Link verbindet eine Fremdzeile mit einem PDH-Datensatz. RefID nil = reserviert.
type Link struct {
	ID, ProfileID, ForeignKey, RefType string
	RefID                              *string
	SeenMark                           string
	// SeenValues: zuletzt gesehene Fremdwerte (PDH-Form) aller hereinkommenden Felder.
	// WrittenValues: Ausgangswert im PDH je Feld – der PDH-Wert, den der Abgleich
	// selbst festgelegt hat, wo er vom Fremdwert abweicht (Vorgabe ergänzt, leerer
	// Fremdwert übergangen, Umsetzung wie closed→resolved, Lösungstext von
	// QuickResolve) bzw. den das Hinausschreiben zuletzt geschrieben hat. Ein
	// fehlender Schlüssel heißt "kein Ausgangswert"; ist der PDH-Wert gleich dem
	// Fremdwert, wird der Eintrag entfernt. Decide prüft damit "p == w": PDH ist
	// seitdem nicht von einem Benutzer geändert worden.
	SeenValues, WrittenValues map[string]string
	LastError                 string
	// CloseState: was die Rückmeldung in die Fremdzeile geschrieben hat (nil = nie
	// zurückgemeldet).
	CloseState *CloseState
}

// OutboxItem ist ein Eintrag der Warteliste (PDH -> Fremdsystem).
type OutboxItem struct {
	ID        int64
	LinkID    string
	Kind      string
	Payload   json.RawMessage
	Attempts  int
	LastError string
}

// Run ist ein Protokolleintrag eines Laufs.
type Run struct {
	ID, ProfileID, Direction string
	StartedAt                time.Time
	FinishedAt               *time.Time
	// New: neu angelegte Datensätze mit Benachrichtigung (Anlagedatum ab dem
	// Stichtag oder unbekannt). Backfilled: still angelegte rückwirkende
	// Datensätze (nicht in New). Archived: davon gleich erledigt angelegt (seit
	// 0.82.102 nicht mehr sofort archiviert – das macht der Tageslauf; der Name
	// bleibt wegen der Spalte n_archived).
	// Alle drei stehen in sync_runs (n_new, n_backfill, n_archived).
	// CountTruncated (nur Probelauf, nur im Speicher): die Zähler sind nicht
	// vollständig (Zeilengrenze dryCountCap, Kontext beendet oder Überlastung mit
	// RunOptions.Limit) – die Oberfläche zeigt "mindestens".
	New, Changed, Written int
	Backfilled, Archived  int
	CountTruncated        bool
	Failed                int
	SkippedReason         string
	Errors                []RunError
	// Cursor ist die Fortschrittsmarke nach einem hereinkommenden Lauf; der
	// Aufrufer speichert sie (SetSchedule), sync_runs kennt sie nicht. Bei
	// Änderungserkennung "none" immer leer.
	Cursor string
	// Retro: Ergebnis des rückwirkenden Anwendens (nur Richtung DirRetro, nur
	// im Speicher; im Protokoll steht es als Zusammenfassung in Errors).
	Retro *RetroSummary
}

// RunError beschreibt einen einzelnen Fehler in einem Lauf.
type RunError struct {
	ForeignKey, Field, Message string
}

// PDHField beschreibt ein Feld, das mit dem Fremdsystem abgeglichen werden kann.
type PDHField struct {
	Key, Label string
	Required   bool
	MaxLen     int    // 0 = unbegrenzt
	Kind       string // text | enum | time | ref
	Values     []string
	// RefKind nennt bei Kind „ref“ die Zuordnungsliste, über die die Nummer des
	// Fremdsystems in eine PDH-Kennung übersetzt wird (KindAsset, KindAssetPart,
	// KindCategory, KindDowntimeReason, KindSetupReason).
	RefKind string
}

var (
	priorityValues     = []string{"low", "medium", "high", "critical"}
	ticketStatusValues = []string{"open", "in_progress", "pending", "resolved", "closed"}
	faultStatusValues  = []string{"detected", "analyzing", "in_progress", "pending", "resolved", "closed"}
)

// Fields liefert den Feldkatalog einer Zielart; unbekannt: nil.
// Ticket und Störmeldung entsprechen den Tabellen tickets/faults (Migrationen
// 001, 002, 034, 044, 098); Rüstzeit, Ordnung & Sauberkeit und Stillstand siehe
// kindFields.
func Fields(targetType string) []PDHField {
	var level PDHField
	var status PDHField
	switch targetType {
	case RefTicket:
		level = PDHField{Key: "priority", Label: "Priorität", Kind: "enum", Values: priorityValues}
		status = PDHField{Key: "status", Label: "Status", Kind: "enum", Values: ticketStatusValues}
	case RefFault:
		level = PDHField{Key: "severity", Label: "Schweregrad", Kind: "enum", Values: priorityValues}
		status = PDHField{Key: "status", Label: "Status", Kind: "enum", Values: faultStatusValues}
	case RefSetup, RefClean, RefDowntime:
		return kindFields(targetType)
	default:
		return nil
	}
	return append(appendFaultOnly([]PDHField{
		{Key: "title", Label: "Titel", Required: true, MaxLen: 255, Kind: "text"},
		{Key: "description", Label: "Beschreibung", Kind: "text"},
		level,
		status,
		{Key: "due_date", Label: "Fällig am", Kind: "time"},
		{Key: "resolution", Label: "Lösung", Kind: "text"},
		{Key: "root_cause", Label: "Ursache", Kind: "text"},
		{Key: "reporter_name", Label: "Gemeldet von", MaxLen: 255, Kind: "text"},
		{Key: "infrastructure_id", Label: "Anlage", Kind: "ref", RefKind: KindAsset},
		{Key: "asset_part_id", Label: "Anlagenteil", Kind: "ref", RefKind: KindAssetPart},
		{Key: "category_id", Label: "Kategorie", Kind: "ref", RefKind: KindCategory},
	}, targetType), closedAtField)
}

// closedAtField: „Beendet am“ aus dem Fremdsystem (0.82.101, Entwurf Abschnitt 2)
// für alle Zielarten. Ticket und Störmeldung: gesetzt = erledigt mit diesem
// Datum als Abschlusszeit (ohne Material- und Zeitbuchung, ohne Pflichtprüfung),
// geleert = wieder geöffnet (Festlegung 9). Rüstzeit, Ordnung & Sauberkeit und
// Stillstand: das Ende. Gelesen wird resolved_at (nur bei erledigtem Status)
// bzw. ended_at.
var closedAtField = PDHField{Key: "closed_at", Label: "Beendet am", Kind: "time"}

// appendFaultOnly ergänzt Felder, die es nur an der Störung gibt: den
// Stillstandsgrund (Katalog downtime_reasons). Am Ticket bleibt der Grund ein
// Text in der Beschreibung (Entwurf 3.5).
func appendFaultOnly(fields []PDHField, targetType string) []PDHField {
	if targetType != RefFault {
		return fields
	}
	return append(fields, PDHField{Key: "downtime_reason_id", Label: "Stillstandsgrund",
		Kind: "ref", RefKind: KindDowntimeReason},
		// Stillstand in der Stillstandserfassung der Anlage (0.82.81).
		PDHField{Key: "downtime_start", Label: "Stillstand Beginn", Kind: "time"},
		PDHField{Key: "downtime_end", Label: "Stillstand Ende", Kind: "time"})
}

// kindFields: Feldsatz von Rüstzeit, Ordnung & Sauberkeit (Tabelle setup_times)
// und Stillstand (downtimes). Titel und Beschreibung stehen zusammen im Vermerk
// (Titel davor, höchstens 1000 Zeichen); „Gemeldet von“ ist das Kürzel
// (operator_name bzw. actor_name). Anlage (oder Anlagenteil), Beginn und bei der
// Rüstzeit der Rüstgrund sind Pflicht – geprüft je Zeile (kindRequired), nicht
// über Required: die Anlage kommt erst über die Zuordnungsliste, der Beginn
// notfalls aus dem Anlagedatum der Zeile.
func kindFields(kind string) []PDHField {
	reporterLen := 80
	if kind == RefDowntime {
		reporterLen = 40
	}
	out := []PDHField{
		{Key: "title", Label: "Titel", MaxLen: 255, Kind: "text"},
		{Key: "description", Label: "Beschreibung", Kind: "text"},
		{Key: "reporter_name", Label: "Gemeldet von", MaxLen: reporterLen, Kind: "text"},
		{Key: "infrastructure_id", Label: "Anlage", Kind: "ref", RefKind: KindAsset},
		{Key: "asset_part_id", Label: "Anlagenteil", Kind: "ref", RefKind: KindAssetPart},
	}
	// Ordnung & Sauberkeit hat keinen Rüstgrund: immer clean_default.
	switch kind {
	case RefDowntime:
		out = append(out, PDHField{Key: "downtime_reason_id", Label: "Stillstandsgrund", Kind: "ref", RefKind: KindDowntimeReason})
	case RefSetup:
		out = append(out, PDHField{Key: "setup_reason_id", Label: "Rüstgrund", Kind: "ref", RefKind: KindSetupReason})
	}
	return append(out,
		PDHField{Key: "started_at", Label: "Beginn", Kind: "time"},
		closedAtField,
		PDHField{Key: "category_id", Label: "Kategorie", Kind: "ref", RefKind: KindCategory})
}

// CheckFields liefert die Felder, die Zuordnungen haben dürfen: ohne Regel-Modus
// die des Profilziels, sonst die Vereinigung der Feldsätze aller benutzten
// Zielarten (RuleKinds; eine Zeile kann jede davon werden). Das Profilziel kommt
// zuerst, wenn es darunter ist.
func CheckFields(p *Profile) []PDHField {
	if p == nil {
		return nil
	}
	rules, def := p.EffectiveRules()
	if def == "" {
		return Fields(p.TargetType)
	}
	kinds := RuleKinds(rules, def)
	if containsStr(kinds, p.TargetType) {
		ordered := []string{p.TargetType}
		for _, k := range kinds {
			if k != p.TargetType {
				ordered = append(ordered, k)
			}
		}
		kinds = ordered
	}
	var out []PDHField
	seen := map[string]bool{}
	for _, k := range kinds {
		for _, f := range Fields(k) {
			if !seen[f.Key] {
				seen[f.Key] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// EncodeKey bildet die Schlüsselwerte einer Fremdzeile eindeutig als JSON-Feld ab,
// auch bei mehreren Spalten und Sonderzeichen: ["17"], ["a b","x|y"].
func EncodeKey(values []string) string {
	if values == nil {
		values = []string{}
	}
	b, _ := json.Marshal(values)
	return string(b)
}

// DecodeKey kehrt EncodeKey um und lehnt alles ab, was kein JSON-Feld aus Texten ist.
func DecodeKey(key string) ([]string, error) {
	var raw []*string
	if err := json.Unmarshal([]byte(key), &raw); err != nil {
		return nil, fmt.Errorf("abgleich: schlüssel ungültig: %w", err)
	}
	out := make([]string, len(raw))
	for i, v := range raw {
		if v == nil {
			return nil, errors.New("abgleich: schlüssel ungültig: null-Wert")
		}
		out[i] = *v
	}
	return out, nil
}
