package extsync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"
)

// Hereinkommender Abgleich – Regeln (verbindlich, siehe Entwurf und Entscheidungen R12–R18):
//
//   - Fortschrittsmarke: Eine gelesene Zeile zählt für den Cursor erst, wenn sie
//     bearbeitet ist ODER ihre Verknüpfung dauerhaft einen Fehler trägt (wird über
//     RetryLinks wiederholt). Geht beides nicht (PDH-Datenbank weg, Kontext
//     abgebrochen), endet der Lauf und der Cursor bleibt vor dieser Zeile.
//   - Ausgangswert (Link.WrittenValues), nach JEDER Bearbeitung eines
//     hereinkommenden Felds: seen[f] = Fremdwert; ist der tatsächliche PDH-Wert
//     danach gleich dem Fremdwert, wird written[f] entfernt; hat der Abgleich den
//     PDH-Wert in dieser Bearbeitung gesetzt oder bewusst behalten (Vorgabe, leerer
//     Fremdwert übergangen, closed→resolved, Lösungstext), gilt written[f] = der
//     tatsächliche PDH-Wert; bei einem Widerspruch (PDH gewinnt) bleibt written[f]
//     unverändert. Nie "" nur um einen Eintrag zu haben.
//   - Verknüpfung, Widerspruchsvermerke und Wartelisteneintrag werden in EINER
//     Transaktion gespeichert (Store.SaveInbound); eine Wiederholung schreibt
//     nichts doppelt.
//   - Endzustände (LinkErrRecordGone, LinkErrForeignGone, LinkErrBadKey) werden
//     einmal gemeldet und nicht wiederholt.
//
// Rückwirkende Meldungen (Spec 4.10):
//   - Neu und rückwirkend ist eine Zeile, deren Anlagedatum (Profile.CreatedColumn)
//     vor dem festen Stichtag des Profils liegt (Profile.NotifyFrom, Tagesbeginn
//     des ersten Scharfschaltens, R24; IsBackfill). Nie "vor heute": sonst würden
//     echte neue Meldungen nach Mitternacht, nach einem Ausfall oder nach einem
//     Anhalten still angelegt. Ohne Stichtag (Probelauf vor dem ersten
//     Scharfschalten) gilt der heutige Tagesbeginn; gespeichert wird dabei nichts.
//     Ohne Anlagedatum-Spalte, bei NULL oder unlesbarem Wert gilt sie als neu.
//     Eine Anlagedatum-Spalte ohne Uhrzeit wird als Kalendertag mit dem Tag des
//     Stichtags am Ort des Servers verglichen; ihre Anlagezeit ist Mitternacht
//     am Ort des Fremdsystems (R28).
//   - Neue Zeilen benachrichtigen wie gewohnt und zählen für die Obergrenze
//     (Anhalten bei zu vielen). Rückwirkende werden still angelegt (CreateOptions.
//     Silent), mit dem fremden Anlagedatum als Anlagezeit; abgeschlossene werden
//     gleich erledigt angelegt (CreateOptions.Archive; archiviert erst der
//     Tageslauf nach der Frist). Sie halten das
//     Profil nie an: je Lauf werden höchstens backfillCap() angelegt, die übrigen
//     als Verknüpfung ohne Datensatz mit LinkErrBackfillWaiting vorgemerkt (zählt
//     als bearbeitet für den Cursor, nicht als Fehler) und von späteren Läufen
//     über BackfillLinks angelegt.
//   - Ausgangswert, Vorabeintrag, Wiederholung und Endzustände gelten für
//     rückwirkende Zeilen unverändert.
//
// Zeitzone des Fremdsystems (Spec 4.11, R26, R28): Datums-/Zeitwerte des
// Anlagedatums und der Spalten zugeordneter Zeitfelder werden beim Lesen mit
// ForeignWallToInstant in den wirklichen Zeitpunkt umgerechnet, BEVOR ToPDH und
// die Entscheidung "rückwirkend" sie sehen; seen_values halten damit den
// wirklichen Zeitpunkt. Eine reine Datumsspalte eines Zeitfelds gilt als
// Mitternacht am Ort des Fremdsystems (R28; das Hinausschreiben schreibt den
// Kalendertag am selben Ort, hin und zurück ändert also nichts). Für die
// Entscheidung "rückwirkend" bleibt eine Anlagedatum-Spalte vom Typ date ein
// Kalendertag; ihre Anlagezeit ist Mitternacht am Ort des Fremdsystems. Werte,
// die als Text ankommen, liest ToPDH unverändert (als UTC). Schlüssel, Cursor,
// Änderungsspalte und Änderungsmarke nutzen immer die rohe Zeile.
//
// Gekürzte Werte (R29): Das Hinausschreiben kürzt Texte auf die Länge der
// Fremdspalte. Hält das Fremdsystem bei einem Feld "beides" (Text, ohne
// Übersetzung, Spalte mit Höchstlänge) genau die gekürzte Form des aktuellen
// PDH-Werts, gilt das als derselbe Wert (foldTruncated) – sonst würde der
// gekürzte Text den langen PDH-Wert überschreiben.

// ── Zugriff auf die Fremddatenbank ───────────────────────────────────────

// Foreign führt die Befehle des Dialekts aus: im Betrieb *sql.DB, im Test eine
// Attrappe. Der hereinkommende Lauf ruft Exec nie auf.
type Foreign interface {
	Describe(ctx context.Context, schema, table string) (*TableInfo, error)
	Query(ctx context.Context, st Stmt) ([]map[string]any, error)
	Exec(ctx context.Context, st Stmt) (affected int64, err error)
}

// defaultForeignTimeout gilt, wenn NewSQLForeign keine Zeitgrenze bekommt.
const defaultForeignTimeout = 30 * time.Second

type sqlForeign struct {
	db      *sql.DB
	d       Dialect
	timeout time.Duration
}

// NewSQLForeign führt Befehle über db aus; jeder Aufruf hat die Zeitgrenze timeout
// (0 = 30 Sekunden). Zeilen kommen als Map Spaltenname -> Wert.
func NewSQLForeign(db *sql.DB, d Dialect, timeout time.Duration) Foreign {
	if timeout <= 0 {
		timeout = defaultForeignTimeout
	}
	return &sqlForeign{db: db, d: d, timeout: timeout}
}

func (f *sqlForeign) Describe(ctx context.Context, schema, table string) (*TableInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	return f.d.Describe(ctx, f.db, schema, table)
}

func (f *sqlForeign) Query(ctx context.Context, st Stmt) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	rows, err := f.db.QueryContext(ctx, st.SQL, st.Args...)
	if err != nil {
		return nil, err
	}
	return scanRowMaps(rows)
}

// scanRowMaps liest alle Zeilen als Map Spaltenname -> Wert und schließt rows.
func scanRowMaps(rows *sql.Rows) ([]map[string]any, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		// Scan in *any kopiert []byte, die Werte bleiben nach Next gültig.
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			m[c] = vals[i]
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (f *sqlForeign) Exec(ctx context.Context, st Stmt) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	res, err := f.db.ExecContext(ctx, st.SQL, st.Args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ── Hereinkommender Lauf ─────────────────────────────────────────────────

// Inbound übernimmt neue und geänderte Zeilen der Fremdtabelle ins PDH. Die
// Sperre gegen gleichzeitige Läufe eines Profils nutzt den Pool des Store.
type Inbound struct {
	Store      *Store
	Targets    map[string]Target // nach Profile.TargetType
	SystemUser string            // Akteur aller Änderungen
	// Now liefert die Uhrzeit für die Entscheidung "rückwirkend" (nil = time.Now).
	Now func() time.Time
	// Location ist der Ort des Servers für den Tagesbeginn (nil = time.Local).
	Location *time.Location
	pageSize int // 0 = defaultPageSize; Tests setzen kleinere Seiten
	// dryCountCap ist nur für Tests: Zeilengrenze des Probelaufs (0 = dryCountLimit).
	dryCountCap int
	// afterLock ist nur für Tests: läuft, sobald die Sperre gehalten wird.
	afterLock func()
	// testFail ist nur für Tests: Fehler an benannten Schritten einschleusen
	// ("reserve", "linkerror", "commit").
	testFail func(step, fk string) error
}

// RunOptions steuert einen Lauf.
type RunOptions struct {
	// Dry: Probelauf. Liest, schreibt nichts (keine Verknüpfung, kein Lauf,
	// kein Verlauf, kein Zustand) und hält nie an; liefert die Vorschau.
	Dry bool
	// Limit: 0 = Seiten zu 200 Zeilen bis zum Ende. Sonst (Überlastung) genau
	// eine Seite mit höchstens Limit Zeilen; im Probelauf die Größe der Vorschau.
	Limit int
}

// Preview ist eine Zeile der Vorschau eines Probelaufs: bei neuen Zeilen alle
// Werte des anzulegenden Datensatzes, bei geänderten die zu übernehmenden.
type Preview struct {
	ForeignKey string
	Values     map[string]string
	Errors     []RunError
	IsNew      bool
	// Reporter: Anzeigename des erkannten Meldenden ("" = keiner erkannt); der
	// Lauf trägt ihn als Ersteller ein und benachrichtigt ihn.
	Reporter string
	// Backfill: neue Zeile, die still als rückwirkende Meldung angelegt würde.
	// Archive: davon gleich erledigt angelegt (Status abgeschlossen; archiviert
	// erst der Tageslauf nach der Frist).
	Backfill bool
	Archive  bool
	// Target: Zielart dieser Zeile; Rule: zutreffende Regel der Regel-Liste (ab
	// 1, 0 = keine – Vorgabe-Art – oder ohne Regel-Modus); RuleGroup: zutreffende
	// Gruppe in dieser Regel (ab 1, 0 = keine).
	Target    string
	Rule      int
	RuleGroup int
	// Kept: Zielart der Verknüpfung beibehalten, obwohl die Regel anders entscheidet.
	Kept bool
	// Umbau: Zeile gilt wegen des Wortes „Umbau“ im Meldetext als Rüstzeit (SetupWordNote).
	Umbau bool
}

// DayStart liefert den Beginn des Tages von now am Ort loc (nil = time.Local),
// auch an den Tagen der Zeitumstellung.
func DayStart(now time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	n := now.In(loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
}

// IsBackfill sagt, ob eine Meldung mit Anlagedatum created rückwirkend ist, d. h.
// vor dem Stichtag cutoff liegt (Profile.NotifyFrom bzw. DayStart). isDate: die
// Spalte ist ein reines Datum (kommt als Mitternacht UTC); dann wird ihr
// Kalendertag mit dem Kalendertag des Stichtags in loc verglichen, sonst die
// Zeitpunkte. Die Nullzeit ist nie rückwirkend; loc nil = time.Local.
func IsBackfill(created time.Time, isDate bool, cutoff time.Time, loc *time.Location) bool {
	if created.IsZero() {
		return false
	}
	if loc == nil {
		loc = time.Local
	}
	if isDate {
		u := created.UTC()
		c := cutoff.In(loc)
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).
			Before(time.Date(c.Year(), c.Month(), c.Day(), 0, 0, 0, 0, time.UTC))
	}
	return created.Before(cutoff)
}

// createdTime liest das Anlagedatum einer Fremdzeile. Zeitspalten kommen als
// Zeitpunkt (UTC); eine reine Datumsspalte kommt als Mitternacht UTC und meint
// den Kalendertag am Ort loc – sie wird als dessen Tagesbeginn in loc gelesen
// (der Lauf gibt den Ort des Fremdsystems, R28).
// NULL und andere Typen: ok = false (die Zeile gilt als neu).
func createdTime(v any, dateOnly bool, loc *time.Location) (time.Time, bool) {
	tm, ok := v.(time.Time)
	if !ok || tm.IsZero() {
		return time.Time{}, false
	}
	if dateOnly {
		if loc == nil {
			loc = time.Local
		}
		u := tm.UTC()
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, loc), true
	}
	return tm, true
}

const (
	defaultPageSize = 200
	// dryCountLimit: so viele Zeilen liest ein Probelauf höchstens zum Zählen
	// (danach Run.CountTruncated).
	dryCountLimit = 100000
	// retryLimit: so viele fehlerhafte oder reservierte Verknüpfungen versucht ein Lauf erneut
	// (wartende rückwirkende Meldungen nicht mitgezählt, siehe backfillCap).
	retryLimit = 50
	// lockAcquireTimeout: so lange wartet ein Lauf höchstens auf eine freie Datenbankverbindung.
	lockAcquireTimeout = 5 * time.Second
	// SkippedBusy steht im Lauf, wenn das Profil schon von einem anderen Lauf bearbeitet wird.
	SkippedBusy = "Profil läuft bereits"
	// SkippedNoConn steht im Lauf, wenn keine Datenbankverbindung für die Sperre frei war.
	SkippedNoConn = "Keine freie Datenbankverbindung"
)

// Zustand einer gelesenen Zeile für die Fortschrittsmarke.
const (
	rowOK      = iota // bearbeitet oder mit Fehler an der Verknüpfung festgehalten
	rowPending        // noch nicht (dauerhaft) bearbeitet: hält die Marke auf
)

type rowPos struct {
	cursor string
	state  int
}

// candidate ist eine gelesene Zeile, die (vielleicht) etwas zu tun hat.
type candidate struct {
	pos     int // Index in positions, -1 ohne Marke (none, Wiederholung)
	keyVals []string
	fk      string
	mapped  map[string]string
	errs    []RunError
	mark    string
	// backfill: rückwirkende Meldung (still anlegen); created ist dann ihr Anlagezeitpunkt.
	backfill bool
	created  time.Time
	// rowCreated: Anlagezeitpunkt der Zeile (Anlagedatum-Spalte, auch wenn die
	// Zeile nicht rückwirkend ist); Nullzeit = keiner. Rückfall für den Beginn von
	// Rüstzeit, Ordnung & Sauberkeit und Stillstand.
	rowCreated time.Time
	// target: Zielart dieser Zeile. Ohne Regel-Modus immer die des Profils.
	// rule/ruleGroup: zutreffende Regel der Regel-Liste und Gruppe darin (ab 1,
	// 0 = keine), für die Vorschau des Probelaufs.
	target    string
	rule      int
	ruleGroup int
	// kept: schon verknüpft, die Regeln ergäben eine andere Zielart; target ist
	// die der Verknüpfung (rule/ruleGroup bleiben die zutreffenden).
	kept bool
	// umbau: Zielart Rüstzeit wegen des Wortes „Umbau“ im Meldetext (setup_words.go).
	umbau bool
	// assign: Zuständigkeit aus dem Eintrag der Zuordnungsliste „Kategorie“
	// (resolveRefs); geht vor die Angaben der Kategorie (Festlegung 10).
	assign MapTarget
}

type inboundRun struct {
	in        *Inbound
	p         *Profile
	maps      []FieldMap
	fields    []PDHField
	target    Target
	d         Dialect
	t         *TableInfo
	opt       RunOptions
	run       *Run
	previews  []Preview
	positions []rowPos
	pending   []candidate
	done      map[string]bool // in der Wiederholung schon bearbeitete Schlüssel
	newCount  int
	paused    bool
	// Rückwirkende Meldungen: Uhr, Ort und Stichtag des Laufs (einmal festgelegt),
	// Art der Anlagedatum-Spalte und Zahl der in diesem Lauf zum Anlegen vorgemerkten.
	now          time.Time
	loc          *time.Location
	cutoff       time.Time
	createdDate  bool // Anlagedatum-Spalte ist reines Datum
	createdZoned bool // Anlagedatum-Spalte trägt ihre Zone selbst (datetimeoffset)
	fLoc         *time.Location
	// wallCols: umzurechnende Spalten zugeordneter Zeitfelder – zonenlose
	// Datums-/Zeitspalten und date (Mitternacht am Ort des Fremdsystems);
	// datetimeoffset, time, Text und fehlende Spalten nie (siehe wallColumns).
	wallCols      []string
	backfillCount int
	// truncCols: Feld -> Fremdspalte (mit Höchstlänge) für Felder, die das
	// Hinausschreiben kürzen kann (siehe truncatableFields, foldTruncated).
	truncCols map[string]Column
	// lookups: Nachschlagetabellen des Profils (einmal je Lauf geladen).
	// lookupsSet: vom Aufrufer übergeben (RetroWithLookups) – nicht neu laden.
	lookups    []Lookup
	lookupsSet bool
	// perRow: die Regel-Liste rules (Vorgabe-Art def) entscheidet je Zeile über
	// die Zielart (Entwurf 3.2, 0.82.101).
	perRow bool
	rules  []TargetRule
	def    string
	// fieldsByTarget/mapsByTarget: Feldsatz und Zuordnungen je Zielart, für jede
	// Art mit eingerichtetem Ziel (auch für schon verknüpfte Zeilen einer Art,
	// die die Regeln nicht mehr nennen). Ohne Regel-Modus gilt für die Art des
	// Profils dessen voller Satz.
	fieldsByTarget map[string][]PDHField
	mapsByTarget   map[string][]FieldMap
	// baseFields/baseMaps/baseTarget: Feldsatz, Zuordnungen und Ziel des
	// Profils, einmal vor den Zeilen festgehalten (Rückfall, nie der Satz der
	// zuletzt bearbeiteten Zeile).
	baseFields []PDHField
	baseMaps   []FieldMap
	baseTarget Target
	// lookupMissing merkt fehlende Nummern, damit der Hinweis je Nummer einmal
	// im Lauf steht (nicht je Zeile).
	lookupMissing map[string]bool
	// mapTargets: Zuordnungslisten des Profils (Art -> Nummer -> Ziel samt
	// Zuständigkeit), einmal je Lauf geladen (Entwurf 3.9: keine Abfrage je Zeile).
	mapTargets map[string]map[string]MapTarget
	// refIDs: im Katalog nachgeschlagene Werte (Art:Wert -> Kennung, "" = keine);
	// refDefaults: aufgelöste Vorgabewerte der Kennungsfelder.
	refIDs, refDefaults map[string]string
	// partOnly: nur „Anlagenteil“ ist zugeordnet, die Anlage folgt daraus (assetFromPart).
	partOnly bool
	// curTarget ist die Zielart der gerade bearbeiteten Zeile.
	curTarget string
	// commentChild ist der Aufbau der Kommentartabelle, einmal je Lauf gelesen
	// (Entwurf 3.7); nil = keine Kommentartabelle oder nicht lesbar.
	commentChild *TableInfo
	commentsIn   int // übernommene Kommentare (für den Hinweis am Ende)
	// commentsChanged: übernommene Kommentare mit geändertem Text (Hinweis am Ende).
	commentsChanged int
	// commentsMoved: beim rückwirkenden Anwenden neu eingeordnete Kommentare.
	commentsMoved int
	// retro: rückwirkendes Anwenden (Retro) – nie überspringen, umwandeln,
	// still; nil im normalen Lauf.
	retro *retroState
}

// hint nimmt einen Hinweis in den Lauf (z. B. eine Nummer ohne Eintrag in der
// Nachschlagetabelle). Er zählt NICHT als fehlgeschlagene Zeile.
func (r *inboundRun) hint(field, msg string) {
	r.run.Errors = append(r.run.Errors, RunError{Field: field, Message: msg})
}

// resolveLookups setzt die aufgelösten Texte in die Zeilen einer Seite und merkt
// fehlende Nummern einmal im Lauf (Entwurf 3.1). Fehler beenden den Lauf.
func (r *inboundRun) resolveLookups(ctx context.Context, f Foreign, rows []map[string]any) error {
	if len(r.lookups) == 0 || len(rows) == 0 {
		return nil
	}
	missing, err := ResolveLookups(ctx, f, r.d, r.lookups, rows)
	if err != nil {
		return err
	}
	for _, m := range missing {
		if r.lookupMissing[m] {
			continue
		}
		r.lookupMissing[m] = true
		r.hint("lookup", "Nachschlagetabelle: "+m+" ist nicht eingetragen – der Text bleibt leer")
	}
	return nil
}

// assetFromPart (rückwirkendes Anwenden): Ist nur „Anlagenteil“ zugeordnet, zählt auch
// „Anlage“ als zugeordnet – mit dem aufgelösten Teil bzw. der Vorgabe als Wert. Sonst käme
// sie nur beim Anlegen an und ließe sich nicht berichtigen.
func (r *inboundRun) assetFromPart() {
	has := map[string]bool{}
	for _, m := range r.baseMaps {
		has[m.PDHField] = has[m.PDHField] || m.FixedValue != nil || m.Direction == DirIn || m.Direction == DirBoth
	}
	if !has["asset_part_id"] || has["infrastructure_id"] {
		return
	}
	r.partOnly = true
	asset := FieldMap{PDHField: "infrastructure_id", Direction: DirIn}
	r.baseMaps = append(r.baseMaps[:len(r.baseMaps):len(r.baseMaps)], asset)
	r.maps = r.baseMaps
	for k, m := range r.mapsByTarget {
		r.mapsByTarget[k] = append(m[:len(m):len(m)], asset)
	}
}

// resolveRefs übersetzt die Nummern bzw. Namen der Zuordnungsfelder (Anlage, Anlagenteil,
// Kategorie, Stillstands- und Rüstgrund) in PDH-Kennungen: über die Zuordnungsliste, sonst
// über den Katalog (refnames.go). Ein Wert ohne Zuordnung ist kein Fehler: das Feld
// bleibt leer (die Meldung kommt ohne Anlage/Kategorie/Grund), der Lauf nennt ihn einmal
// und er erscheint in der Liste „nicht zugeordnet“. Ein zugeordnetes Anlagenteil hat
// Vorrang vor der Anlage (Entwurf 3.3): die Meldung hängt dann an der Unteranlage. cat ist
// der Eintrag der Liste „Kategorie“ (samt Zuständigkeit), leer ohne Kategorie. errs: der
// Katalog war nicht lesbar – die Zeile scheitert, statt ohne Angabe übernommen zu werden.
func (r *inboundRun) resolveRefs(ctx context.Context, mapped map[string]string) (cat MapTarget, errs []RunError) {
	unmapped := map[string][]string{}
	for _, f := range r.fields {
		if f.Kind != fieldKindRef {
			continue
		}
		raw := strings.TrimSpace(mapped[f.Key])
		if raw == "" {
			continue
		}
		t := r.mapTargets[f.RefKind][raw]
		if t.ID == "" {
			id, err := r.catalogID(ctx, f.RefKind, raw)
			if err != nil {
				errs = append(errs, RunError{Field: f.Key, Message: err.Error()})
				continue
			}
			t = MapTarget{ID: id}
		}
		if t.ID != "" {
			mapped[f.Key] = t.ID
			if f.RefKind == KindCategory {
				cat = t
			}
			continue
		}
		delete(mapped, f.Key)
		unmapped[f.RefKind] = append(unmapped[f.RefKind], raw)
		r.refMissing(f, raw)
	}
	// Anlagenteil gewinnt gegen die Anlage; die Anlage bleibt als Rückfall.
	if part := strings.TrimSpace(mapped["asset_part_id"]); part != "" {
		mapped["infrastructure_id"] = part
	}
	delete(mapped, "asset_part_id")
	if r.partOnly && strings.TrimSpace(mapped["infrastructure_id"]) == "" {
		delete(mapped, "infrastructure_id") // leere Teilespalte ohne Vorgabe: keine Angabe
	}
	if r.opt.Dry {
		return cat, errs
	}
	for kind, keys := range unmapped {
		r.in.Store.NoteMapSeen(ctx, r.p.ID, kind, keys)
	}
	return cat, errs
}

// fieldsOf liefert den Feldsatz einer Zielart (Rückfall: der des Profils).
func (r *inboundRun) fieldsOf(target string) []PDHField {
	if f, ok := r.fieldsByTarget[target]; ok {
		return f
	}
	return r.baseFields
}

// mapsOf liefert die Zuordnungen einer Zielart (Rückfall: die des Profils).
func (r *inboundRun) mapsOf(target string) []FieldMap {
	if m, ok := r.mapsByTarget[target]; ok {
		return m
	}
	return r.baseMaps
}

// targetOf liefert das Ziel einer Zielart (Rückfall: das des Profils).
func (r *inboundRun) targetOf(target string) Target {
	if t := r.in.Targets[target]; t != nil {
		return t
	}
	return r.baseTarget
}

// umbauKind wendet die Regel „Umbau im Meldetext = Rüstzeit“ auf eine Zeile an,
// deren Regeln die Zielart kind ergaben. Meldetext: die auf Titel und
// Beschreibung abgebildeten Spalten (Kommentare zählen nicht). Instandhaltung:
// die auf die Kategorie abgebildete Spalte (Rohwert und übersetzter Wert) nennt
// Instandhaltung, elektrisch oder mechanisch. Ohne eingerichtetes Rüstzeit-Ziel
// bleibt die Art.
func (r *inboundRun) umbauKind(row map[string]any, kind string) (string, bool) {
	if kind != RefFault && kind != RefTicket {
		return kind, false
	}
	if !r.kindReady(RefSetup) || !r.setupFeasible() {
		return kind, false
	}
	var report, assign []string
	for _, m := range r.baseMaps {
		if m.FixedValue != nil || (m.Direction != DirIn && m.Direction != DirBoth) {
			continue
		}
		switch m.PDHField {
		case "title", "description":
			report = append(report, foreignText(row[m.ForeignColumn]))
		case "category_id":
			raw := foreignText(row[m.ForeignColumn])
			assign = append(assign, raw)
			if v, hit := lookupTranslate(m.Translate, raw); hit {
				assign = append(assign, v)
			}
		}
	}
	return umbauKind(kind, report, assign)
}

// setupFeasible sagt, ob das Profil die Pflichtangaben einer Rüstzeit liefern kann:
// Rüstgrund, Anlage (Zuordnung oder Vorgabewert) und Beginn (Zuordnung, Vorgabe
// oder Anlagedatum-Spalte). Fehlt eine, bleibt es bei Störmeldung/Ticket – sonst
// würden bisher gut laufende Zeilen mit „Umbau“ im Text zu Zeilenfehlern.
func (r *inboundRun) setupFeasible() bool {
	have := map[string]bool{}
	for _, m := range r.mapsOf(RefSetup) {
		if m.FixedValue != nil || m.Direction == DirIn || m.Direction == DirBoth {
			have[m.PDHField] = true
		}
	}
	has := func(key string) bool { return have[key] || strings.TrimSpace(r.p.Defaults[key]) != "" }
	return has("setup_reason_id") && (has("infrastructure_id") || has("asset_part_id")) &&
		(has("started_at") || r.p.CreatedColumn != "")
}

// kindReady sagt, ob Zeilen der Zielart kind in diesem Lauf bearbeitet werden
// können: Ziel eingerichtet und Feldsatz bekannt. Sonst darf die Zeile nicht
// mit dem Ziel oder Feldsatz einer anderen Art bearbeitet werden.
func (r *inboundRun) kindReady(kind string) bool {
	_, ok := r.fieldsByTarget[kind]
	return ok && r.in.Targets[kind] != nil
}

// rowTarget sagt, welche Zielart eine Zeile ergibt (Entwurf 3.2, 0.82.101):
// ohne Regel-Modus das Ziel des Profils; sonst die Art der ersten zutreffenden
// Regel (rule = deren Nummer ab 1, group = Gruppe darin), sonst die Vorgabe-Art
// – auch bei leeren Werten.
func (r *inboundRun) rowTarget(row map[string]any) (target string, rule, group int) {
	if !r.perRow {
		return r.p.TargetType, 0, 0
	}
	return MatchTarget(r.rules, r.def, row)
}

// Ja/Nein-Werte der Quelle: SQL Server liefert bit als bool (foreignText macht
// daraus „1“/„0“), andere Spalten tragen Text oder Zahlen. Verglichen wird
// deshalb über eine gemeinsame Normalform – „true“, „1“, „ja“ und „wahr“
// bedeuten dasselbe, ebenso „false“, „0“, „nein“ und „falsch“.
var (
	flagTrueWords  = []string{"true", "1", "ja", "yes", "wahr", "x"}
	flagFalseWords = []string{"false", "0", "nein", "no", "falsch"}
)

func sameFlagValue(v any, want string) bool {
	got := strings.ToLower(strings.TrimSpace(foreignText(v)))
	want = strings.ToLower(strings.TrimSpace(want))
	if got == want {
		return true
	}
	if containsStr(flagTrueWords, want) {
		return containsStr(flagTrueWords, got)
	}
	if containsStr(flagFalseWords, want) {
		return containsStr(flagFalseWords, got)
	}
	return false
}

// keepRowFields entfernt Zuordnungen, deren PDH-Feld es im Ziel dieser Zeile nicht
// gibt: bei „Ziel je Zeile“ steht z. B. „Priorität“ nur am Ticket, „Schweregrad“
// nur an der Störung – die jeweils andere Zuordnung gilt für diese Zeile nicht.
func keepRowFields(maps []FieldMap, fields []PDHField) []FieldMap {
	idx := fieldIndex(fields)
	out := make([]FieldMap, 0, len(maps))
	for _, m := range maps {
		if _, ok := idx[m.PDHField]; ok {
			out = append(out, m)
		}
	}
	return out
}

// applyRow stellt Feldsatz, Zuordnungen und Ziel auf die Zielart dieser Zeile um.
// Alle weiteren Schritte (ToPDH, Decide, Pflichtfelder, Vorgaben, Verlauf) arbeiten
// danach mit genau dem Feldsatz, der für die Zeile gilt.
func (r *inboundRun) applyRow(c candidate) {
	if c.target == "" {
		return
	}
	r.curTarget = c.target
	r.target = r.targetOf(c.target)
	r.maps = r.mapsOf(c.target)
	r.fields = r.fieldsOf(c.target)
}

// lockKey bildet aus der Profil-ID die Nummer der Postgres-Beratungssperre.
func lockKey(profileID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("extsync-inbound:" + profileID))
	return int64(h.Sum64())
}

// profileLock holt die Sitzungssperre je Profil (eigene Verbindung des Pools,
// gemeinsam für Run und Retro). why: SkippedNoConn (keine Verbindung binnen
// lockAcquireTimeout) oder SkippedBusy (Profil läuft schon) – dann ist nichts
// gesperrt. release gibt Sperre und Verbindung frei, auch nach abgebrochenem
// Kontext.
func (in *Inbound) profileLock(ctx context.Context, profileID string) (release func(), why string, err error) {
	actx, cancel := context.WithTimeout(ctx, lockAcquireTimeout)
	conn, lerr := in.Store.db.Acquire(actx)
	timedOut := errors.Is(actx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
	cancel()
	if lerr != nil {
		if timedOut {
			return nil, SkippedNoConn, nil
		}
		return nil, "", fmt.Errorf("abgleich: sperre holen: %w", lerr)
	}
	key := lockKey(profileID)
	var got bool
	if lerr := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&got); lerr != nil {
		conn.Release()
		return nil, "", fmt.Errorf("abgleich: sperre holen: %w", lerr)
	}
	if !got {
		conn.Release()
		return nil, SkippedBusy, nil
	}
	return func() {
		if _, uerr := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, key); uerr != nil {
			// Ohne Freigabe darf die Verbindung nicht in den Pool zurück (Sperre bliebe).
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
		}
		conn.Release()
	}, "", nil
}

// Run fährt einen hereinkommenden Lauf für das Profil p. Ergebnis ist der Lauf
// mit Zählern und neuer Fortschrittsmarke (Run.Cursor, vom Aufrufer auch nach
// einem Fehler zu speichern). Ein Fehler einer Zeile betrifft nur sie; ein Fehler
// des ganzen Laufs (Fremddatenbank nicht erreichbar, Einstellung falsch, PDH-
// Datenbank weg, Kontext abgebrochen) schließt den Lauf mit dem Grund ab und
// kommt als err zurück. Läuft das Profil schon (SkippedBusy) oder ist binnen
// lockAcquireTimeout keine Datenbankverbindung frei (SkippedNoConn), geschieht
// nichts: kein Eintrag in sync_runs, err == nil. Kein Absturz verlässt Run.
//
// Voraussetzung: Ein Lauf (nicht Probelauf) hält für seine ganze Dauer eine
// eigene Verbindung des Pools (Sperre) und braucht weitere für Store, Ziel und
// QuickResolve. Der Aufrufer startet höchstens zwei Läufe gleichzeitig (R19),
// sonst können die Läufe den Pool erschöpfen.
func (in *Inbound) Run(ctx context.Context, p *Profile, maps []FieldMap, f Foreign, d Dialect, opt RunOptions) (run *Run, previews []Preview, err error) {
	if p == nil {
		return nil, nil, errors.New("abgleich: profil fehlt")
	}
	start := p.Cursor
	if p.ChangeKind == changeKindNone || p.ChangeKind == "" {
		start = ""
	}
	run = &Run{ProfileID: p.ID, Direction: DirIn, StartedAt: time.Now(), Cursor: start}
	skip := func(reason string) (*Run, []Preview, error) {
		run.SkippedReason = reason
		now := time.Now()
		run.FinishedAt = &now
		return run, nil, nil
	}
	if !opt.Dry {
		// Sitzungssperre je Profil für den ganzen Lauf (eigene Verbindung des Pools).
		release, why, lerr := in.profileLock(ctx, p.ID)
		if lerr != nil {
			return run, nil, lerr
		}
		if why != "" {
			return skip(why)
		}
		defer release()
		if in.afterLock != nil {
			in.afterLock()
		}
		id, serr := in.Store.StartRun(ctx, p.ID, DirIn)
		if serr != nil {
			return run, nil, serr
		}
		run.ID = id
	}
	r := &inboundRun{in: in, p: p, maps: maps, d: d, opt: opt, run: run, done: map[string]bool{},
		now: time.Now(), loc: in.Location}
	if in.Now != nil {
		r.now = in.Now()
	}
	if r.loc == nil {
		r.loc = time.Local
	}
	// Stichtag: fest je Profil (R24). Fehlt er (nie scharf, z. B. Probelauf vor dem
	// ersten Scharfschalten oder Altbestand), gilt der heutige Tagesbeginn – nur
	// für diesen Lauf; gesetzt wird notify_from allein über Store.Arm.
	r.cutoff = DayStart(r.now, r.loc)
	if p.NotifyFrom != nil {
		r.cutoff = *p.NotifyFrom
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("abgleich: interner Fehler im Lauf: %v", rec)
			run.Cursor = start
			previews = nil
		}
		if err != nil && run.SkippedReason == "" {
			run.SkippedReason = err.Error()
		}
		now := time.Now()
		run.FinishedAt = &now
		if run.ID != "" {
			// Auch bei abgebrochenem Kontext den Lauf abschließen.
			if ferr := in.Store.FinishRun(context.WithoutCancel(ctx), run); ferr != nil && err == nil {
				err = ferr
			}
		}
	}()
	err = r.exec(ctx, f)
	if !opt.Dry {
		run.Cursor = r.cursor(start)
	}
	return run, r.previews, err
}

// cursor: Marke der letzten Zeile vor der ersten nicht (dauerhaft) bearbeiteten
// Zeile; ohne Änderungsspalte leer.
func (r *inboundRun) cursor(start string) string {
	if r.p.ChangeKind == changeKindNone || r.p.ChangeKind == "" {
		return ""
	}
	cur := start
	for _, ps := range r.positions {
		if ps.state != rowOK {
			break
		}
		cur = ps.cursor
	}
	return cur
}

func (r *inboundRun) hook(step, fk string) error {
	if r.in.testFail != nil {
		return r.in.testFail(step, fk)
	}
	return nil
}

func stopped(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("Lauf abgebrochen: %w", err)
	}
	return nil
}

func (r *inboundRun) exec(ctx context.Context, f Foreign) error {
	p := r.p
	r.fields = Fields(p.TargetType)
	if r.fields == nil {
		return fmt.Errorf("Ziel %q ist unbekannt", p.TargetType)
	}
	r.target = r.in.Targets[p.TargetType]
	if r.target == nil {
		return fmt.Errorf("Ziel %q ist nicht eingerichtet", p.TargetType)
	}
	r.baseFields, r.baseMaps, r.baseTarget = r.fields, r.maps, r.target
	// Regel-Modus (Entwurf 3.2, 0.82.101): Feldsätze und Zuordnungen jeder
	// Zielart mit eingerichtetem Ziel bereitstellen – nicht nur der benutzten:
	// eine schon verknüpfte Zeile behält ihre Art, auch wenn die Regeln sie
	// nicht mehr nennen, und braucht dann deren Feldsatz.
	r.rules, r.def = p.EffectiveRules()
	r.perRow = r.def != ""
	r.fieldsByTarget = map[string][]PDHField{}
	r.mapsByTarget = map[string][]FieldMap{}
	for _, tt := range TargetKinds {
		fs := Fields(tt)
		if r.in.Targets[tt] == nil || fs == nil {
			continue
		}
		r.fieldsByTarget[tt] = fs
		r.mapsByTarget[tt] = keepRowFields(r.baseMaps, fs)
	}
	if !r.perRow {
		// Ohne Regel-Modus gilt für die Art des Profils der volle Satz wie bisher.
		r.fieldsByTarget[p.TargetType] = r.baseFields
		r.mapsByTarget[p.TargetType] = r.baseMaps
	}
	if r.perRow {
		for _, tt := range RuleKinds(r.rules, r.def) {
			if r.in.Targets[tt] == nil {
				return fmt.Errorf("Ziel %q ist nicht eingerichtet", tt)
			}
			if _, ok := r.fieldsByTarget[tt]; !ok {
				return fmt.Errorf("Ziel %q ist unbekannt", tt)
			}
		}
	}
	if r.retro != nil {
		r.assetFromPart()
	}
	if r.lookupMissing == nil {
		r.lookupMissing = map[string]bool{}
	}
	if !r.opt.Dry && r.in.SystemUser == "" {
		return errors.New("Systembenutzer fehlt")
	}
	if !r.lookupsSet {
		lookups, err := r.in.Store.Lookups(ctx, p.ID)
		if err != nil {
			return err
		}
		r.lookups = lookups
	}
	var err error
	// Zuordnungslisten einmal je Lauf (Entwurf 3.9).
	if r.mapTargets, err = r.in.Store.MapTargets(ctx, p.ID); err != nil {
		return err
	}
	if err = r.resolveDefaults(ctx); err != nil {
		return err
	}
	if r.curTarget == "" {
		r.curTarget = p.TargetType
	}
	t, err := f.Describe(ctx, p.SourceSchema, p.SourceTable)
	if err != nil {
		return fmt.Errorf("Aufbau der Tabelle %s.%s lesen: %w", p.SourceSchema, p.SourceTable, err)
	}
	r.t = t
	if r.fLoc, err = p.ForeignLocation(r.loc); err != nil {
		return err
	}
	r.wallCols = wallColumns(t, r.d, r.maps, r.fields)
	r.truncCols = truncatableFields(t, r.maps, r.fields)
	cols := inboundColumns(r.maps)
	if p.CreatedColumn != "" {
		col, ok := findColumn(t, p.CreatedColumn)
		if !ok {
			return fmt.Errorf("Anlagedatum-Spalte ‚%s‘ gibt es in der Tabelle nicht", p.CreatedColumn)
		}
		isTime, dateOnly := r.d.TimeColumn(*col)
		r.createdZoned = r.d.InstantColumn(*col) // Zeit mit Zone: nie umrechnen
		if !isTime && !r.createdZoned {
			return errors.New("Anlagedatum-Spalte ist keine Datumsspalte")
		}
		r.createdDate = dateOnly
		// Mitgelesen, aber kein zugeordnetes Feld: nie in seen_values oder RowMark.
		if !containsStr(cols, p.CreatedColumn) {
			cols = append(cols, p.CreatedColumn)
		}
	}
	if !r.opt.Dry && r.retro == nil {
		if err := r.retry(ctx, f, cols); err != nil {
			return err
		}
		if err := r.retryBackfill(ctx, f, cols); err != nil {
			return err
		}
	}

	pageSize := r.in.pageSize
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	if r.opt.Limit > 0 {
		pageSize = r.opt.Limit
	}
	onePage := r.opt.Limit > 0
	// Probelauf: liest und zählt bis zum Ende (Vorschau höchstens previewLimit
	// Zeilen), begrenzt durch dryCountLimit und den Kontext; bei Überlastung genau
	// eine Seite. Ist das Ende nicht erreicht, steht Run.CountTruncated.
	countCap := dryCountLimit
	if r.in.dryCountCap > 0 {
		countCap = r.in.dryCountCap
	}
	read := 0
	cursor := r.run.Cursor
	for !r.paused {
		limit := pageSize
		if r.opt.Dry && onePage {
			limit = pageSize + 1 // eine Zeile mehr: gibt es noch weitere?
		}
		st, err := r.d.SelectRows(t, cols, p.KeyColumns, p.ChangeColumn, p.ChangeKind, cursor, p.FilterSQL, p.WindowDays, limit)
		if err != nil {
			return err
		}
		rows, err := f.Query(ctx, st)
		if err != nil {
			if r.opt.Dry && ctx.Err() != nil {
				r.run.CountTruncated = true
				return nil
			}
			return fmt.Errorf("Fremddatenbank lesen: %w", err)
		}
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			r.run.CountTruncated = true
		}
		// Nachschlagetabellen: eine Abfrage je Tabelle und Seite (Entwurf 3.1).
		if err := r.resolveLookups(ctx, f, rows); err != nil {
			return err
		}
		for _, row := range rows {
			if err := stopped(ctx); err != nil {
				if r.opt.Dry {
					r.run.CountTruncated = true
					return nil
				}
				return err
			}
			if err := r.readRow(ctx, row); err != nil {
				return err
			}
			if r.paused {
				break
			}
		}
		// Rückwirkend: schon übernommene Kommentare nach den Regeln neu einordnen.
		if r.retro != nil {
			r.retroComments(ctx, f, rows)
		}
		read += len(rows)
		if r.paused || len(rows) < pageSize || onePage {
			break
		}
		if r.opt.Dry && r.retro == nil && read >= countCap {
			r.run.CountTruncated = true
			break
		}
		if cursor, err = r.d.NextCursor(t, p.KeyColumns, p.ChangeColumn, p.ChangeKind, rows[len(rows)-1]); err != nil {
			return err
		}
	}
	if r.opt.Dry {
		return nil
	}
	if r.paused {
		msg := fmt.Sprintf("Zu viele neue Meldungen: mindestens %d (Obergrenze %d)", r.newCount, r.maxNew())
		r.run.SkippedReason = msg
		return r.in.Store.SetState(ctx, p.ID, StateHalted, msg)
	}
	// Erst jetzt steht fest, dass die Obergrenze hält: neue Zeilen anlegen.
	for _, c := range r.pending {
		if err := stopped(ctx); err != nil {
			return err
		}
		if err := r.processNew(ctx, c); err != nil {
			return err
		}
		r.setState(c.pos, rowOK)
	}
	// Kommentare zu allen verknüpften Vorgängen (auch den eben angelegten).
	if r.retro == nil {
		if err := r.importAllComments(ctx, f); err != nil {
			return err
		}
	}
	if r.commentsIn > 0 {
		r.hint("comment", fmt.Sprintf("%d Kommentar(e) aus dem Fremdsystem übernommen", r.commentsIn))
	}
	if r.commentsChanged > 0 {
		r.hint("comment", fmt.Sprintf("%d Kommentar(e) im Fremdsystem geändert und nachgezogen", r.commentsChanged))
	}
	return nil
}

// retry versucht Verknüpfungen erneut, die reserviert (ohne Datensatz, z. B.
// nach einem Abbruch) oder mit Fehler stehen: die Zeile wird einzeln gelesen
// und wie eine Zeile einer Seite behandelt. Reservierte zählen als neu.
func (r *inboundRun) retry(ctx context.Context, f Foreign, cols []string) error {
	links, err := r.in.Store.RetryLinks(ctx, r.p.ID, retryLimit)
	if err != nil {
		return err
	}
	return r.retryLinks(ctx, f, cols, links)
}

// retryBackfill legt wartende rückwirkende Meldungen an (LinkErrBackfillWaiting),
// höchstens so viele, wie in diesem Lauf noch unter backfillCap passen. Eigener
// Durchgang neben retry: die Grenze 50 der Fehler-Wiederholung gilt hier nicht.
func (r *inboundRun) retryBackfill(ctx context.Context, f Foreign, cols []string) error {
	room := r.backfillCap() - r.backfillCount
	if room <= 0 || r.paused {
		return nil
	}
	links, err := r.in.Store.BackfillLinks(ctx, r.p.ID, room)
	if err != nil {
		return err
	}
	return r.retryLinks(ctx, f, cols, links)
}

// retryLinks liest jede Verknüpfung einzeln und behandelt sie wie eine Zeile.
func (r *inboundRun) retryLinks(ctx context.Context, f Foreign, cols []string, links []Link) error {
	p := r.p
	if len(links) == 0 {
		return nil
	}
	one := cols
	if p.ChangeColumn != "" && p.ChangeKind != changeKindNone {
		one = append(append([]string{}, cols...), p.ChangeColumn) // für die Änderungsmarke
	}
	for i := range links {
		l := &links[i]
		if r.paused {
			return nil
		}
		if err := stopped(ctx); err != nil {
			return err
		}
		kv, err := DecodeKey(l.ForeignKey)
		if err != nil {
			if err := r.terminal(ctx, l.ID, l.ForeignKey, nil, LinkErrBadKey); err != nil {
				return err
			}
			continue
		}
		st, err := r.d.SelectOne(r.t, one, p.KeyColumns, kv)
		if err != nil {
			return err
		}
		rows, err := f.Query(ctx, st)
		if err != nil {
			return fmt.Errorf("Fremddatenbank lesen: %w", err)
		}
		if err := r.resolveLookups(ctx, f, rows); err != nil {
			return err
		}
		r.done[l.ForeignKey] = true
		if len(rows) == 0 {
			if err := r.terminal(ctx, l.ID, l.ForeignKey, nil, LinkErrForeignGone); err != nil {
				return err
			}
			continue
		}
		if err := r.handleRow(ctx, rows[0], -1, l, true); err != nil {
			return err
		}
	}
	return nil
}

func (r *inboundRun) maxNew() int {
	if r.p.MaxNew <= 0 {
		return DefaultMaxNew
	}
	return r.p.MaxNew
}

// backfillCap: so viele rückwirkende Meldungen legt ein Lauf höchstens an –
// die Obergrenze des Profils, bei Überlastung (RunOptions.Limit) höchstens Limit.
func (r *inboundRun) backfillCap() int {
	c := r.maxNew()
	if r.opt.Limit > 0 && r.opt.Limit < c {
		c = r.opt.Limit
	}
	return c
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (r *inboundRun) previewLimit() int {
	if r.opt.Limit > 0 {
		return r.opt.Limit
	}
	return defaultPageSize
}

// inboundColumns: die Fremdspalten, die der Lauf liest (Schlüssel und
// Änderungsspalte ergänzt der Dialekt).
func inboundColumns(maps []FieldMap) []string {
	seen := map[string]bool{}
	var cols []string
	for _, m := range maps {
		if m.FixedValue != nil || m.ForeignColumn == "" || (m.Direction != DirIn && m.Direction != DirBoth) {
			continue
		}
		// Virtuelle Spalte einer Nachschlagetabelle: keine Spalte der Quelle.
		if strings.HasPrefix(m.ForeignColumn, LookupFieldPrefix) {
			continue
		}
		if !seen[m.ForeignColumn] {
			seen[m.ForeignColumn] = true
			cols = append(cols, m.ForeignColumn)
		}
	}
	return cols
}

// inboundFields: PDH-Felder, die Decide abgleicht (herein/beides, kein fester Wert).
func (r *inboundRun) inboundFields() []string {
	var out []string
	for _, m := range r.maps {
		if m.FixedValue == nil && m.PDHField != "" && (m.Direction == DirIn || m.Direction == DirBoth) {
			out = append(out, m.PDHField)
		}
	}
	return out
}

func (r *inboundRun) setState(pos, state int) {
	if pos >= 0 {
		r.positions[pos].state = state
	}
}

// fail zählt die Zeile als gescheitert und nimmt ihre Fehler in den Lauf.
func (r *inboundRun) fail(fk string, errs ...RunError) {
	r.run.Failed++
	for _, e := range errs {
		e.ForeignKey = fk
		r.run.Errors = append(r.run.Errors, e)
	}
}

func joinErrs(errs []RunError) string {
	parts := make([]string, len(errs))
	for i, e := range errs {
		parts[i] = e.Message
	}
	return strings.Join(parts, "; ")
}

// rowFailed hält den Fehler dauerhaft an der Verknüpfung fest (wird wiederholt)
// und zählt die Zeile. Lässt sich der Fehler nicht speichern, endet der Lauf
// (der Cursor bleibt dann vor der Zeile).
//
// In der Transaktion der Zeile (rückwirkendes Anwenden) kommt der Fehler als
// retroRowError zurück: retroRow rollt die Zeile zurück und hält ihn danach fest.
func (r *inboundRun) rowFailed(ctx context.Context, linkID, fk string, errs ...RunError) error {
	if inRowTx(ctx) {
		return &retroRowError{errs: errs}
	}
	err := r.hook("linkerror", fk)
	if err == nil {
		err = r.in.Store.SetLinkError(ctx, linkID, joinErrs(errs))
	}
	if err != nil {
		return fmt.Errorf("Fehler der Zeile %s nicht gespeichert (%s): %w", fk, joinErrs(errs), err)
	}
	r.fail(fk, errs...)
	return nil
}

// terminal setzt einen Endzustand (einmal gemeldet, nicht wiederholt). mark wird
// mitgespeichert, damit Lesen ohne Änderungsspalte die Zeile überspringt.
func (r *inboundRun) terminal(ctx context.Context, linkID, fk string, mark *string, msg string) error {
	err := r.hook("linkerror", fk)
	if err == nil {
		err = r.in.Store.SaveInbound(ctx, linkID, InboundUpdate{SeenMark: mark, LastError: &msg})
	}
	if err != nil {
		return fmt.Errorf("Fehler der Zeile %s nicht gespeichert (%s): %w", fk, msg, err)
	}
	r.fail(fk, RunError{Message: msg})
	return nil
}

func kindNotReadyText(kind string) string {
	return fmt.Sprintf("Verknüpft als %s – diese Art kann der Abgleich hier nicht bearbeiten, die Zeile bleibt unverändert",
		TargetKindLabel(kind))
}

// kindNotReady meldet eine verknüpfte Zeile, deren Art in diesem Lauf nicht
// bearbeitet werden kann (Ziel nicht eingerichtet oder Feldsatz unbekannt): als
// Zeilenfehler an der Verknüpfung (kein Endzustand, nichts wird gelöscht oder
// angelegt). Steht derselbe Fehler schon an der Verknüpfung, bleibt es still.
func (r *inboundRun) kindNotReady(ctx context.Context, c candidate, link *Link, pos int, retried bool) error {
	msg := kindNotReadyText(c.target)
	errs := []RunError{{Message: msg}}
	if r.opt.Dry {
		r.run.Failed++
		r.run.Errors = append(r.run.Errors, withKey(c.fk, errs)...)
		r.addPreview(Preview{ForeignKey: c.fk, Errors: withKey(c.fk, errs), Target: c.target, Rule: c.rule,
			RuleGroup: c.ruleGroup, Kept: c.kept, Umbau: c.umbau})
		return nil
	}
	if !retried && link.LastError == msg {
		r.setState(pos, rowOK)
		return nil
	}
	if err := r.rowFailed(ctx, link.ID, c.fk, errs...); err != nil {
		return err
	}
	r.setState(pos, rowOK)
	return nil
}

// readRow ordnet eine Zeile einer Seite ein. Fehler hier beenden den Lauf.
func (r *inboundRun) readRow(ctx context.Context, row map[string]any) error {
	p := r.p
	pos := -1
	if p.ChangeKind != changeKindNone && p.ChangeKind != "" {
		cur, err := r.d.NextCursor(r.t, p.KeyColumns, p.ChangeColumn, p.ChangeKind, row)
		if err != nil {
			return err
		}
		// Zählt erst, wenn die Zeile dauerhaft bearbeitet ist (handleRow).
		r.positions = append(r.positions, rowPos{cursor: cur, state: rowPending})
		pos = len(r.positions) - 1
	}
	return r.handleRow(ctx, row, pos, nil, false)
}

// handleRow bearbeitet eine Zeile (aus einer Seite oder aus der Wiederholung).
// link ist bei der Wiederholung schon bekannt; retried erzwingt den Abgleich
// auch bei unveränderter Marke (damit ein Fehler am Link verschwindet). Ein
// Fehler beendet den Lauf; sonst ist die Zeile bearbeitet, festgehalten oder
// (neu) zum Anlegen vorgemerkt.
func (r *inboundRun) handleRow(ctx context.Context, row map[string]any, pos int, link *Link, retried bool) error {
	p := r.p
	kv, err := r.d.KeyValues(r.t, p.KeyColumns, row)
	if err != nil {
		return err
	}
	c := candidate{pos: pos, keyVals: kv, fk: EncodeKey(kv)}
	c.target, c.rule, c.ruleGroup = r.rowTarget(row)
	if !retried && r.done[c.fk] {
		r.setState(pos, rowOK) // schon in der Wiederholung bearbeitet
		return nil
	}
	if link == nil {
		link, err = r.in.Store.LinkByKey(ctx, p.ID, c.fk)
		if errors.Is(err, ErrNotFound) {
			link = nil
		} else if err != nil {
			return err
		}
	}
	// Nach „Importe verwalten“ gelöscht und gesperrt: nie neu anlegen, nie ändern.
	if link != nil && link.LastError == LinkErrPurged {
		r.setState(pos, rowOK)
		return nil
	}
	// „Umbau“ im Meldetext: neue Zeilen (und Zeilen, die schon als Rüstzeit
	// verknüpft sind) werden Rüstzeit. Eine bestehende Störung/ein bestehendes
	// Ticket bleibt, was es ist – die Verknüpfung bestimmt die Art.
	if link == nil || link.RefID == nil || link.RefType == RefSetup {
		if k, ok := r.umbauKind(row, c.target); ok {
			c.target, c.rule, c.ruleGroup, c.umbau = k, 0, 0, true
		}
	}
	if r.retro != nil {
		return r.retroRow(ctx, row, c, link, pos)
	}
	// Schon verknüpft, aber die Regeln ergeben jetzt eine andere Zielart (Wert
	// im Fremdsystem oder Regel geändert): Der Vorgang bleibt, was er ist – sonst
	// würde er im falschen Bestand gesucht und als gelöscht gemeldet. Das PDH
	// legt nichts doppelt an und nennt die Zeile als Hinweis (Entwurf 3.2);
	// umgestellt wird nur über „Auf alle bisherigen Importe anwenden“.
	if link != nil && link.RefID != nil && link.RefType != "" && link.RefType != c.target {
		r.hint("", fmt.Sprintf("Zeile %s: nach den Regeln jetzt %s, bleibt aber %s (schon verknüpft) – „Auf alle bisherigen Importe anwenden“ stellt um",
			c.fk, TargetKindLabel(c.target), TargetKindLabel(link.RefType)))
		c.target, c.kept = link.RefType, true
		if !r.kindReady(c.target) {
			// Für diese Art gibt es hier kein Ziel oder keinen Feldsatz: nie mit
			// einer anderen Art bearbeiten (sonst im falschen Bestand gesucht und
			// als gelöscht gemeldet). Zeilenfehler an der Verknüpfung, einmal je Stand.
			return r.kindNotReady(ctx, c, link, pos, retried)
		}
	}
	r.prepare(ctx, &c, row)

	if link != nil && link.RefID != nil {
		unchanged := link.SeenMark == c.mark
		switch {
		case !retried && unchanged && link.LastError == LinkErrRecordGone:
			// Endzustand, schon gemeldet: erst eine neue Änderung meldet erneut.
			r.setState(pos, rowOK)
			return nil
		case !retried && unchanged && r.seenComplete(link) && link.LastError != LinkErrForeignGone:
			r.setState(pos, rowOK) // unverändert
			return nil
		}
		if r.opt.Dry {
			return r.previewChanged(ctx, c, link)
		}
		if err := r.processChanged(ctx, c, link); err != nil {
			return err
		}
		r.setState(pos, rowOK)
		return nil
	}
	// Neu (oder reserviert ohne Datensatz).
	if r.opt.Dry {
		r.previewNew(ctx, c)
		return nil
	}
	if c.backfill {
		// Rückwirkend: zählt nicht für das Anhalten; über der Grenze je Lauf vormerken.
		r.backfillCount++
		if r.backfillCount > r.backfillCap() {
			return r.park(ctx, c, link)
		}
		r.pending = append(r.pending, c) // Zustand bleibt rowPending bis zum Anlegen
		return nil
	}
	r.newCount++
	if r.newCount > r.maxNew() {
		r.paused = true
	}
	r.pending = append(r.pending, c) // Zustand bleibt rowPending bis zum Anlegen
	return nil
}

// prepare liest die Werte der Zeile für die Zielart c.target: Feldsatz und
// Zuordnungen dieser Art (bei „Ziel je Zeile“ je Art ein Satz), Nummern der
// Zuordnungslisten als PDH-Kennungen (Anlage, Anlagenteil, Kategorie,
// Stillstandsgrund), Änderungsmarke und Anlagezeitpunkt.
func (r *inboundRun) prepare(ctx context.Context, c *candidate, row map[string]any) {
	p := r.p
	r.applyRow(*c)
	c.mapped, c.errs = foreignPDH(r.maps, r.fields, row, r.wallCols, r.fLoc, p.Defaults)
	var refErrs []RunError
	c.assign, refErrs = r.resolveRefs(ctx, c.mapped)
	c.errs = append(c.errs, refErrs...)
	var changeVal any
	if p.ChangeColumn != "" {
		changeVal = row[p.ChangeColumn]
	}
	c.mark = RowMark(p.ChangeKind, changeVal, c.mapped)
	c.backfill, c.created, c.rowCreated = false, time.Time{}, time.Time{}
	if p.CreatedColumn != "" {
		if tm, ok := row[p.CreatedColumn].(time.Time); ok && !tm.IsZero() {
			tm = createdInstant(tm, r.createdDate, r.createdZoned, r.fLoc)
			c.rowCreated, _ = createdTime(tm, r.createdDate, r.fLoc)
			if IsBackfill(tm, r.createdDate, r.cutoff, r.loc) {
				c.backfill = true
				// Datumsspalte: Mitternacht am Ort des Fremdsystems (R28; vorher am Ort des Servers).
				c.created, _ = createdTime(tm, r.createdDate, r.fLoc)
			}
		}
	}
}

// park merkt eine rückwirkende Meldung über der Grenze je Lauf für einen
// späteren Lauf vor (Verknüpfung ohne Datensatz, LinkErrBackfillWaiting). Die
// Zeile gilt damit als bearbeitet (Cursor) und nicht als fehlgeschlagen. Gibt es
// schon eine Verknüpfung ohne Datensatz, bleibt sie (sie wird ohnehin wiederholt).
func (r *inboundRun) park(ctx context.Context, c candidate, link *Link) error {
	if link == nil {
		err := r.hook("park", c.fk)
		if err == nil {
			_, err = r.in.Store.ParkLink(ctx, r.p.ID, c.fk, c.target)
		}
		if err != nil {
			return fmt.Errorf("Rückwirkende Meldung %s nicht vorgemerkt: %w", c.fk, err)
		}
	}
	r.setState(c.pos, rowOK)
	return nil
}

// wallColumns: Spalten zugeordneter Zeitfelder (herein/beides, ohne festen
// Wert), deren Werte mit der Zeitzone des Profils umgerechnet werden. Regel:
// zonenlose Datums-/Zeitspalten und reine Datumsspalten (TimeColumn: isTime)
// werden umgerechnet – date kommt als Mitternacht UTC und wird so Mitternacht
// am Ort des Fremdsystems (R28); alles andere bleibt unberührt –
// datetimeoffset (trägt die Zone selbst, der Treiber liefert den richtigen
// Zeitpunkt), time, Text und Spalten, die im Aufbau fehlen (ob das ein Fehler
// ist, entscheidet die Spaltenprüfung des Dialekts).
func wallColumns(t *TableInfo, d Dialect, maps []FieldMap, fields []PDHField) []string {
	kinds := fieldIndex(fields)
	var out []string
	for _, m := range maps {
		if m.FixedValue != nil || m.ForeignColumn == "" || (m.Direction != DirIn && m.Direction != DirBoth) ||
			kinds[m.PDHField].Kind != fieldKindTime || containsStr(out, m.ForeignColumn) {
			continue
		}
		col, ok := findColumn(t, m.ForeignColumn)
		if !ok {
			continue
		}
		if isTime, _ := d.TimeColumn(*col); isTime {
			out = append(out, m.ForeignColumn)
		}
	}
	return out
}

// truncatableFields: Felder "beides" (Text, ohne festen Wert und Übersetzung),
// deren Fremdspalte eine Höchstlänge hat – dort kürzt das Hinausschreiben.
func truncatableFields(t *TableInfo, maps []FieldMap, fields []PDHField) map[string]Column {
	idx := fieldIndex(fields)
	out := map[string]Column{}
	for _, m := range maps {
		if m.Direction != DirBoth || m.FixedValue != nil || m.ForeignColumn == "" || len(m.Translate) > 0 {
			continue
		}
		if f, ok := idx[m.PDHField]; !ok || f.Kind == fieldKindEnum || f.Kind == fieldKindTime {
			continue
		}
		if c, ok := findColumn(t, m.ForeignColumn); ok && c.MaxLen > 0 {
			out[m.PDHField] = *c
		}
	}
	return out
}

// truncatedForm ist die EINE Normalform für gekürzte Werte (R29, I2, R33): der
// Text, den die Fremdspalte c hält, nachdem der PDH-Wert pdh hinausging –
// getrimmt wie ToForeign, gekürzt nach dem Maß des Dialekts, gelesen wieder
// getrimmt wie ToPDH. Hinaus (truncateForColumns), herein (foldTruncated) und
// beim Lesen vor dem Ändern (R32) wird damit verglichen.
func truncatedForm(d Dialect, c Column, field, pdh string) string {
	return strings.TrimSpace(truncateField(d, c, field, strings.TrimSpace(pdh)))
}

// foldTruncated: Hält das Fremdsystem genau die gekürzte Form des aktuellen
// PDH-Werts, gilt der Fremdwert als der PDH-Wert; sonst, hält es die gekürzte
// Form des zuletzt gesehenen Werts, gilt er als der gesehene Wert (R29, I2). So
// ist das Zurücklesen eines gekürzten Werts ein Echo, gesehen wird der volle
// Wert, ein später geänderter PDH-Wert erzeugt keinen erfundenen Widerspruch,
// und eine echte Änderung im Fremdsystem entscheidet Decide wie sonst.
//
// Beim Lösungsverlauf (truncateHistory) ändert jeder neue Eintrag die gekürzte Form:
// Deshalb zählt auch der zuletzt geschriebene Wert (written), falls er noch nicht
// gesehen wurde. Ebenso gilt die hinten gekürzte Form (vor 0.82.419 geschrieben).
func (r *inboundRun) foldTruncated(mapped, pdhNow, seen, written map[string]string) map[string]string {
	if len(r.truncCols) == 0 {
		return mapped
	}
	out := make(map[string]string, len(mapped))
	for k, v := range mapped {
		out[k] = v
	}
	for k, c := range r.truncCols {
		f, ok := mapped[k]
		if !ok {
			continue
		}
		tf := strings.TrimSpace(f)
		fulls := []string{pdhNow[k], seen[k]}
		if k == "resolution" {
			fulls = append(fulls, written[k])
		}
		for _, full := range fulls {
			tfull := strings.TrimSpace(full)
			if full == "" || tf == tfull {
				continue
			}
			if truncatedForm(r.d, c, k, full) == tf || k == "resolution" && strings.TrimSpace(r.d.TruncateText(c, tfull)) == tf {
				out[k] = full
				break
			}
		}
	}
	return out
}

// foreignPDH wandelt eine Fremdzeile in PDH-Form – genau so, wie der
// hereinkommende Lauf liest: Zeitwerte der Spalten wallCols (siehe
// wallColumns) als wirklicher Zeitpunkt am Ort loc, ToPDH mit den Vorgaben,
// Status normalisiert. Die rohe Zeile bleibt unverändert (Schlüssel, Cursor,
// Änderungsmarke). Auch das Hinausschreiben liest damit (R32).
func foreignPDH(maps []FieldMap, fields []PDHField, row map[string]any, wallCols []string, loc *time.Location, defaults map[string]string) (map[string]string, []RunError) {
	if len(wallCols) > 0 {
		cp := make(map[string]any, len(row))
		for k, v := range row {
			cp[k] = v
		}
		for _, c := range wallCols {
			if tm, ok := cp[c].(time.Time); ok {
				cp[c] = ForeignWallToInstant(tm, loc)
			}
		}
		row = cp
	}
	mapped, errs := ToPDH(maps, fields, row, defaults)
	if v, ok := mapped["status"]; ok {
		mapped["status"] = normalizeStatus(v)
	}
	return mapped, errs
}

// seenComplete: Für jedes hereinkommende Feld gibt es einen gesehenen Wert.
// Fehlt einer (Feld später zugeordnet), wird die Zeile abgeglichen, auch wenn
// sich ihre Marke nicht geändert hat.
func (r *inboundRun) seenComplete(l *Link) bool {
	for _, k := range r.inboundFields() {
		if _, ok := l.SeenValues[k]; !ok {
			return false
		}
	}
	return true
}

// complete ergänzt Vorgaben für Katalogfelder ohne Zuordnung und prüft Pflichtfelder.
func (r *inboundRun) complete(mapped map[string]string) (map[string]string, []RunError) {
	values := make(map[string]string, len(mapped))
	for k, v := range mapped {
		values[k] = v
	}
	inMapped := map[string]bool{}
	for _, m := range r.maps {
		if m.FixedValue != nil || m.Direction == DirIn || m.Direction == DirBoth {
			inMapped[m.PDHField] = true
		}
	}
	var errs []RunError
	for _, f := range r.fields {
		if !inMapped[f.Key] {
			if d := strings.TrimSpace(r.p.Defaults[f.Key]); d != "" {
				if f.Kind == fieldKindRef { // Kennung, beim Start des Laufs aufgelöst
					if id := r.refDefaults[f.Key]; id != "" && f.RefKind == KindAssetPart {
						values["infrastructure_id"] = id
					} else if id != "" {
						values[f.Key] = id
					}
					continue
				}
				v, e := finishPDHValue(f, d)
				if e != nil {
					errs = append(errs, *e)
					continue
				}
				if f.Key == "status" {
					v = normalizeStatus(v)
				}
				values[f.Key] = v
			}
		}
		if f.Required && strings.TrimSpace(values[f.Key]) == "" {
			errs = append(errs, RunError{Field: f.Key, Message: fmt.Sprintf("Pflichtfeld ‚%s‘ ist leer", f.Label)})
		}
	}
	return values, errs
}

// isTimeKind: Zielarten mit Anlage und Beginn statt Status (Rüstzeit, Ordnung &
// Sauberkeit, Stillstand).
func isTimeKind(kind string) bool { return kind == RefSetup || kind == RefClean || kind == RefDowntime }

// Zeilenfehler bei fehlenden Pflichtangaben (Festlegung 6): die Zeile wird nicht
// angelegt und beim nächsten Lauf erneut versucht.
const (
	errKindNoAsset  = "Anlage fehlt (keine Nummer oder Nummer nicht zugeordnet) – die Zeile wird beim nächsten Lauf erneut versucht"
	errKindNoReason = "Rüstgrund fehlt (keine Nummer oder Nummer nicht zugeordnet) – die Zeile wird beim nächsten Lauf erneut versucht"
	errKindNoStart  = "Beginn fehlt (keine Spalte zugeordnet, Wert und Anlagedatum leer) – die Zeile wird beim nächsten Lauf erneut versucht"
)

// kindRequired prüft die Pflichtangaben von Rüstzeit, Ordnung & Sauberkeit und
// Stillstand vor dem Anlegen und ergänzt values um den Rückfall für den Beginn:
// ohne Wert gilt der Anlagezeitpunkt der Zeile (Anlagedatum-Spalte). Andere
// Zielarten bleiben unberührt.
func (r *inboundRun) kindRequired(c candidate, values map[string]string) []RunError {
	if !isTimeKind(r.curTarget) {
		return nil
	}
	if strings.TrimSpace(values["started_at"]) == "" && !c.rowCreated.IsZero() {
		values["started_at"] = canonTime(c.rowCreated)
	}
	var errs []RunError
	if strings.TrimSpace(values["infrastructure_id"]) == "" {
		errs = append(errs, RunError{Field: "infrastructure_id", Message: errKindNoAsset})
	}
	if r.curTarget == RefSetup && strings.TrimSpace(values["setup_reason_id"]) == "" {
		errs = append(errs, RunError{Field: "setup_reason_id", Message: errKindNoReason})
	}
	if strings.TrimSpace(values["started_at"]) == "" {
		errs = append(errs, RunError{Field: "started_at", Message: errKindNoStart})
	}
	return errs
}

// ── Ausgangswerte (R17, R22, R23) ────────────────────────────────────────
//
// Werte, die der Abgleich abweichend vom Fremdwert ins PDH setzt, werden VOR
// dem Schreiben festgelegt (planApply/planCreate) und vorab als Ausgangswert
// gespeichert (Vorabeintrag mit LinkErrInterrupted). So stimmt die Einordnung
// durch Decide (p == w) auch nach einem Teilfehler. Ein Vorabeintrag, dessen
// Schreiben nie geschah, schadet nicht: der nächste Fremdwert gewinnt über
// p == s. Nie wird ein Unterschied zweier Lesevorgänge als Ausgangswert
// genommen (sonst würde eine Benutzeränderung geschluckt) – außer beim Anlegen,
// wo es vorher keinen Datensatz gab (Vorgaben des Dienstes wie die Fälligkeit).

// keepsWhenEmpty: Felder, die das Ziel bei leerem Wert unverändert lässt.
func keepsWhenEmpty(k string) bool {
	return k == "title" || k == "status" || k == "priority" || k == "severity"
}

func (r *inboundRun) levelKey() string {
	for _, f := range r.fields {
		if f.Key == "priority" || f.Key == "severity" {
			return f.Key
		}
	}
	return "priority"
}

// defaultStatusOf: Grundstatus eines neuen Datensatzes; Rüstzeit, Ordnung &
// Sauberkeit und Stillstand haben keinen Status ("").
func defaultStatusOf(targetType string) string {
	switch {
	case targetType == RefFault:
		return "detected"
	case isTimeKind(targetType):
		return ""
	}
	return "open"
}

// hasField sagt, ob der Feldsatz der Zeile das Feld kennt.
func (r *inboundRun) hasField(key string) bool {
	for _, f := range r.fields {
		if f.Key == key {
			return true
		}
	}
	return false
}

// closes: „Beendet am“ ist gesetzt und schließt einen Vorgang (Ticket,
// Störmeldung) ab – Rüstzeit, Ordnung & Sauberkeit und Stillstand bekommen nur
// ein Ende.
func (r *inboundRun) closes(vals map[string]string) bool {
	return !isTimeKind(r.curTarget) && strings.TrimSpace(vals["closed_at"]) != ""
}

// planApply: was ans Ziel geht (vals) und welcher PDH-Wert je Feld danach
// beabsichtigt ist (intended). Beim Abschließen ohne Lösung (Status erledigt
// oder „Beendet am“) legt der Abgleich den Lösungstext selbst fest (das Ziel
// erfindet keine Werte). Wird „Beendet am“ geleert, während der zugeordnete
// Status im Fremdsystem „erledigt“ sagt (foreign), geht dieser Status mit:
// der Vorgang bleibt erledigt (Festlegung 9).
func (r *inboundRun) planApply(apply, current, foreign map[string]string) (vals, intended, notes map[string]string) {
	vals = make(map[string]string, len(apply)+1)
	for k, v := range apply {
		vals[k] = v
	}
	notes = map[string]string{}
	if v, ok := vals["closed_at"]; ok && strings.TrimSpace(v) == "" && current["closed_at"] != "" {
		if fs := normalizeStatus(strings.TrimSpace(foreign["status"])); isFinalStatus(fs) && strings.TrimSpace(vals["status"]) == "" {
			vals["status"] = fs
		}
	}
	// Ein offener Fremdstatus öffnet einen erledigten Vorgang nicht wieder,
	// solange „Beendet am“ im Fremdsystem gesetzt ist – auch unverändert und
	// deshalb nicht im Schreibsatz: „Beendet am“ gewinnt (Schlusskorrektur A5).
	if v := normalizeStatus(strings.TrimSpace(vals["status"])); v != "" && !isFinalStatus(v) && isFinalStatus(current["status"]) &&
		!isTimeKind(r.curTarget) && containsStr(r.inboundFields(), "closed_at") {
		if _, has := vals["closed_at"]; !has && strings.TrimSpace(foreign["closed_at"]) != "" {
			delete(vals, "status")
		}
	}
	newStatus := current["status"]
	if v := strings.TrimSpace(vals["status"]); v != "" {
		newStatus = v
	}
	// Schließt der Status ab und hat das Fremdsystem ein „Beendet am“ (auch
	// unverändert), geht es mit: das Datum gewinnt für die Lösungszeit
	// (Entwurf 2), statt „jetzt“ über den Status-Weg.
	if _, has := vals["closed_at"]; !has && isFinalStatus(newStatus) && !isFinalStatus(current["status"]) &&
		!isTimeKind(r.curTarget) && containsStr(r.inboundFields(), "closed_at") {
		if fc := strings.TrimSpace(foreign["closed_at"]); fc != "" {
			vals["closed_at"] = fc
		}
	}
	if (isFinalStatus(newStatus) || r.closes(vals)) && !isFinalStatus(current["status"]) {
		res := current["resolution"]
		if v, ok := vals["resolution"]; ok {
			res = v
		}
		if strings.TrimSpace(res) == "" {
			vals["resolution"] = resolvedText
			notes["resolution"] = noteResolvedText
		}
	}
	intended = make(map[string]string, len(vals))
	for k, v := range vals {
		v = strings.TrimSpace(v)
		switch {
		case v == "" && keepsWhenEmpty(k):
			intended[k] = current[k] // leer: PDH-Wert bleibt
		case k == "status" && isFinalStatus(v) && isFinalStatus(current[k]):
			intended[k] = current[k]
		default:
			intended[k] = v
		}
	}
	return vals, intended, notes
}

// planCreate: Werte für das Anlegen samt den Vorgaben, die der Abgleich selbst setzt.
func (r *inboundRun) planCreate(values map[string]string) (vals, intended map[string]string) {
	vals = make(map[string]string, len(values)+2)
	for k, v := range values {
		vals[k] = v
	}
	// Stufe nur, wo es sie gibt (Rüstzeit und Stillstand haben keine).
	if lk := r.levelKey(); r.hasField(lk) && strings.TrimSpace(vals[lk]) == "" {
		vals[lk] = "medium"
	}
	if (isFinalStatus(vals["status"]) || r.closes(vals)) && strings.TrimSpace(vals["resolution"]) == "" {
		vals["resolution"] = resolvedText
	}
	intended = make(map[string]string, len(vals)+1)
	for k, v := range vals {
		intended[k] = v
	}
	if def := defaultStatusOf(r.curTarget); def != "" && strings.TrimSpace(vals["status"]) == "" {
		intended["status"] = def
	}
	return vals, intended
}

// deviations: hereinkommende Felder, deren beabsichtigter PDH-Wert vom Fremdwert abweicht.
func (r *inboundRun) deviations(intended, foreign map[string]string) map[string]string {
	dev := map[string]string{}
	for _, k := range r.inboundFields() {
		if iv, ok := intended[k]; ok && strings.TrimSpace(iv) != strings.TrimSpace(foreign[k]) {
			dev[k] = iv
		}
	}
	return dev
}

// finalWritten: feldweise Änderung der Ausgangswerte nach dem Schreiben. set
// sind die vorab festgelegten Abweichungen; gelöscht wird nur, wo der PDH-Wert
// jetzt gleich dem Fremdwert ist und ein bekannter Eintrag (aus dem geladenen
// Stand oder dem Vorabeintrag) besteht – nur wenn er noch unverändert ist.
// Behaltene und zurückgehaltene Felder bleiben unberührt.
func (r *inboundRun) finalWritten(snapshot, ahead, set, foreign, actual map[string]string, dec Decision) (map[string]string, map[string]string) {
	outSet := map[string]string{}
	for k, v := range set {
		outSet[k] = v
	}
	del := map[string]string{}
	for _, k := range r.inboundFields() {
		if _, ok := dec.KeepPDH[k]; ok || dec.Held[k] {
			continue
		}
		if strings.TrimSpace(actual[k]) != strings.TrimSpace(foreign[k]) {
			continue
		}
		delete(outSet, k)
		if v, ok := ahead[k]; ok {
			del[k] = v
		} else if v, ok := snapshot[k]; ok {
			del[k] = v
		}
	}
	return outSet, del
}

// derivedFields: Felder, deren PDH-Wert der Abgleich auch dann ändert, wenn
// sie selbst nicht übernommen werden – „Beendet am“ folgt der Lösungszeit, die
// der Status-Weg setzt (erledigt = jetzt) oder leert (wieder geöffnet).
var derivedFields = []string{"closed_at"}

// markDerived hält eine solche Änderung als Ausgangswert fest (set), damit
// Decide den späteren Fremdwert über „p == w“ übernimmt, statt den
// PDH-Wert zu behalten und hinauszuschreiben. Nur, wenn das Feld herein
// zugeordnet ist, in diesem Lauf weder übernommen noch behalten wurde, sich
// durch das Schreiben geändert hat und nicht schon dem Fremdwert entspricht.
func (r *inboundRun) markDerived(set, del, before, after, foreign map[string]string, dec Decision) {
	inbound := r.inboundFields()
	for _, k := range derivedFields {
		if !containsStr(inbound, k) {
			continue
		}
		if _, ok := dec.Apply[k]; ok {
			continue
		}
		if _, ok := dec.KeepPDH[k]; ok || dec.Held[k] {
			continue
		}
		a := strings.TrimSpace(after[k])
		if a == strings.TrimSpace(before[k]) || a == strings.TrimSpace(foreign[k]) {
			continue
		}
		set[k] = after[k]
		delete(del, k)
	}
}

// writeAhead speichert Abweichungen vor dem Schreiben samt Wiederholungsmarke.
func (r *inboundRun) writeAhead(ctx context.Context, linkID string, dev map[string]string) error {
	if len(dev) == 0 {
		return nil
	}
	msg := LinkErrInterrupted
	return r.in.Store.SaveInbound(ctx, linkID, InboundUpdate{WrittenSet: dev, LastError: &msg})
}

func (r *inboundRun) originNote(c candidate) string {
	return fmt.Sprintf("%s|%s|Aus %s, Nummer %s", r.p.ID, c.fk, r.p.Name, strings.Join(c.keyVals, ", "))
}

// findOrigin sucht den schon angelegten Datensatz einer vorgemerkten Zeile über seinen
// Herkunftseintrag: erst in der Zielart der Zeile, dann in allen anderen (die Regeln können
// sich seit dem Anlegen geändert haben). id leer = keiner.
func (r *inboundRun) findOrigin(ctx context.Context, fk string) (id, kind string, err error) {
	for _, k := range append([]string{r.curTarget}, TargetKinds...) {
		t := r.in.Targets[k]
		if t == nil {
			continue
		}
		id, found, err := t.FindOrigin(ctx, r.p.ID, fk)
		if err != nil {
			return "", "", err
		}
		if found {
			return id, k, nil
		}
	}
	return "", "", nil
}

// processNew legt den Datensatz genau einmal an: reservieren, anlegen samt
// Herkunft (eine Transaktion), anbinden. Scheitert die Zeile, bleibt die
// reservierte Verknüpfung mit Fehler stehen und wird später wiederholt. Ein
// Fehler als Rückgabe beendet den Lauf.
func (r *inboundRun) processNew(ctx context.Context, c candidate) error {
	st := r.in.Store
	// Zielart und Feldsatz dieser Zeile (bei „Ziel je Zeile“ je Zeile anders).
	r.applyRow(c)
	err := r.hook("reserve", c.fk)
	var link *Link
	var created bool
	if err == nil {
		link, created, err = st.ReserveLink(ctx, r.p.ID, c.fk, r.curTarget)
	}
	if err != nil {
		return fmt.Errorf("Verknüpfung für %s nicht reserviert: %w", c.fk, err)
	}
	if !created {
		if link.RefID != nil {
			return r.processChanged(ctx, c, link)
		}
		// Reserviert, aber nicht angebunden (Abbruch nach dem Commit des Anlegens?).
		id, kind, err := r.findOrigin(ctx, c.fk)
		if err != nil {
			return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
		}
		if id != "" {
			empty := ""
			u := InboundUpdate{RefID: &id, RefType: kind, SeenMark: &empty, Seen: map[string]string{}}
			if kind != r.curTarget {
				// Angelegt als eine andere Art, die Regeln haben sich seitdem geändert: mit
				// der Art des Datensatzes anbinden, der nächste Lauf gleicht ihn ab.
				msg := LinkErrInterrupted
				u.LastError = &msg
				if err := st.SaveInbound(ctx, link.ID, u); err != nil {
					return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
				}
				return nil
			}
			if err := st.SaveInbound(ctx, link.ID, u); err != nil {
				return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
			}
			link.RefType = kind
			link.RefID, link.SeenMark, link.SeenValues = &id, "", map[string]string{}
			return r.processChanged(ctx, c, link)
		}
	}
	errs := c.errs
	var values map[string]string
	if len(errs) == 0 {
		values, errs = r.complete(c.mapped)
	}
	if len(errs) == 0 {
		errs = r.kindRequired(c, values)
	}
	if len(errs) > 0 {
		return r.rowFailed(ctx, link.ID, c.fk, errs...)
	}
	vals, intended := r.planCreate(values)
	// Meldender erkennen (Entwurf 3.6): Passt der Text auf genau einen aktiven
	// Benutzer, wird er der Ersteller des Vorgangs; der Text steht in jedem Fall
	// als „Gemeldet von“ am Datensatz. Ein Fehler beim Suchen hält den Lauf
	// nicht an – der Text bleibt dann als externer Meldender stehen.
	if name := strings.TrimSpace(vals["reporter_name"]); name != "" {
		uid, ok, rerr := FindReporter(ctx, r.in.Store.db, name)
		switch {
		case rerr != nil:
			r.hint("reporter_name", "Meldender ‚"+name+"‘ nicht geprüft: "+rerr.Error())
		case ok:
			vals["reporter_user"] = uid
		}
	}
	// Zuständigkeit aus der Zuordnungsliste „Kategorie“ (vor der Kategorie selbst,
	// die Create ergänzt; Festlegung 10).
	setAssignValues(vals, c.assign)
	ahead := r.deviations(intended, c.mapped)
	if err := r.writeAhead(ctx, link.ID, ahead); err != nil {
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	var opt CreateOptions
	if c.backfill {
		created := c.created
		opt = CreateOptions{Silent: true, CreatedAt: &created, Archive: isFinalStatus(vals["status"]) || r.closes(vals)}
	}
	id, err := r.target.Create(ctx, vals, r.in.SystemUser, r.originNote(c), opt)
	if err != nil {
		if id != "" {
			// Datensatz samt Herkunft existiert, eine Nacharbeit fehlte: anbinden ohne
			// gesehenen Stand, damit der nächste Versuch die Felder abgleicht.
			empty := ""
			_ = st.SaveInbound(ctx, link.ID, InboundUpdate{RefID: &id, RefType: r.curTarget, SeenMark: &empty, Seen: map[string]string{}})
		}
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	// Tatsächliche Werte samt Vorgaben des Dienstes (z. B. Fälligkeit): der
	// Datensatz ist neu, kein Benutzer kann ihn schon geändert haben.
	actual, err := r.target.Read(ctx, id)
	if err != nil {
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	set := r.deviations(actual, c.mapped)
	set, del := r.finalWritten(link.WrittenValues, ahead, set, c.mapped, actual, Decision{})
	noErr := ""
	err = r.hook("commit", c.fk)
	if err == nil {
		err = st.SaveInbound(ctx, link.ID, InboundUpdate{RefID: &id, RefType: r.curTarget, SeenMark: &c.mark, Seen: c.mapped,
			WrittenSet: set, WrittenDel: del, LastError: &noErr})
	}
	if err != nil {
		// Der Datensatz hat seinen Herkunftseintrag: die Wiederholung bindet ihn an.
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	if !c.backfill {
		r.sendAck(ctx, c, link, id, vals)
	}
	switch {
	case !c.backfill:
		r.run.New++
	case opt.Archive:
		r.run.Backfilled++
		r.run.Archived++
	default:
		r.run.Backfilled++
	}
	return nil
}

// processChanged gleicht eine verknüpfte Zeile ab. Ein Fehler als Rückgabe
// beendet den Lauf; Zeilenfehler stehen danach an der Verknüpfung.
func (r *inboundRun) processChanged(ctx context.Context, c candidate, link *Link) error {
	st := r.in.Store
	user := r.in.SystemUser
	// Zielart und Feldsatz dieser Zeile (bei „Ziel je Zeile“ je Zeile anders).
	r.applyRow(c)
	if len(c.errs) > 0 {
		return r.rowFailed(ctx, link.ID, c.fk, c.errs...)
	}
	id := *link.RefID
	pdhNow, err := r.target.Read(ctx, id)
	if errors.Is(err, ErrNotFound) {
		// Nicht neu anlegen; Endzustand bis zur nächsten Änderung der Fremdzeile.
		return r.terminal(ctx, link.ID, c.fk, &c.mark, LinkErrRecordGone)
	}
	if err != nil {
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	dec, mapped, stays, err := r.decide(ctx, c, link, pdhNow)
	if err != nil {
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	c.mapped = mapped // Marke bleibt die der rohen Werte
	if stays {
		r.retro.blockSame(c.fk, c.target, retroWhyStaysClosed)
	}
	seen := c.mapped
	actual := pdhNow
	var ahead map[string]string
	if len(dec.Apply) > 0 {
		actx := ctx
		if r.closeFeedback() && ownEndCleared(dec, link) {
			actx = withOwnEnd(ctx)
		}
		vals, intended, notes := r.planApply(dec.Apply, pdhNow, c.mapped)
		for k, v := range dec.Apply {
			if _, seen := link.SeenValues[k]; !seen && pdhNow[k] != "" && pdhNow[k] != v {
				notes[k] = noteFirstSync // überschriebener PDH-Wert steht so im Verlauf
			}
		}
		if r.retro != nil {
			if err := r.retroReopen(ctx, c, link, pdhNow, vals, intended, notes); err != nil {
				return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
			}
		}
		ahead = r.deviations(intended, c.mapped)
		if err := r.writeAhead(ctx, link.ID, ahead); err != nil {
			return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
		}
		// Eine Wiederholung nach Teilfehler übernimmt dieselben Werte erneut:
		// Apply schreibt gleiche Werte nicht noch einmal (kein doppelter Verlauf).
		if err := r.target.Apply(actx, id, vals, notes, user); err != nil {
			return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
		}
		err := r.hook("postread", c.fk)
		if err == nil {
			// Nur für das Aufräumen (PDH gleich Fremdwert), nie als Ausgangswert.
			actual, err = r.target.Read(ctx, id)
		}
		if err == nil && r.retro == nil {
			seen, err = r.seenAfterSkip(ctx, id, dec, c.mapped, pdhNow, actual)
		}
		if err != nil {
			return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
		}
	}
	set, del := r.finalWritten(link.WrittenValues, ahead, ahead, c.mapped, actual, dec)
	r.markDerived(set, del, pdhNow, actual, c.mapped, dec)
	lastErr := ""
	if len(dec.Held) > 0 {
		lastErr = LinkErrFeedbackWaiting
	}
	u := InboundUpdate{SeenMark: &c.mark, Seen: heldSeen(seen, link.SeenValues, dec.Held), WrittenSet: set, WrittenDel: del, LastError: &lastErr,
		Reopened: link.CloseState != nil && isOpen(r.curTarget, actual)}
	// Rückwirkend (still): kein Vermerk und nichts hinaus ins Fremdsystem – der
	// PDH-Wert bleibt; Vermerk und Hinausschreiben gehören zum normalen Lauf.
	if len(dec.KeepPDH) > 0 && r.retro == nil {
		keys := make([]string, 0, len(dec.KeepPDH))
		for k := range dec.KeepPDH {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		// Nur Tickets und Störmeldungen gehen hinaus (Festlegung 14): bei den
		// anderen Arten bleibt es beim Vermerk, ohne Wartelisteneintrag.
		out := outboundKind(linkRefType(link, r.p))
		if out {
			u.Outbox = map[string]string{}
		}
		for _, k := range keys {
			lost := dec.ForeignLost[k]
			u.Notes = append(u.Notes, HistoryNote{RefType: linkHistoryRef(link, r.p), RefID: id, Action: actionSync, Field: k,
				OldValue: dec.KeepPDH[k], NewValue: lost, CreatedBy: user,
				Message: fmt.Sprintf("Wert im Fremdsystem ‚%s‘ nicht übernommen, PDH-Wert bleibt", lost)})
			if out {
				u.Outbox[k] = dec.KeepPDH[k]
			}
		}
	}
	// Verknüpfung, Vermerke und Wartelisteneintrag gemeinsam (eine Transaktion).
	err = r.hook("commit", c.fk)
	if err == nil {
		err = st.SaveInbound(ctx, link.ID, u)
	}
	if err != nil {
		return r.rowFailed(ctx, link.ID, c.fk, RunError{Message: err.Error()})
	}
	if len(dec.Apply) > 0 || len(dec.KeepPDH) > 0 {
		r.run.Changed++
	}
	return nil
}

func (r *inboundRun) addPreview(pv Preview) {
	if len(r.previews) < r.previewLimit() {
		r.previews = append(r.previews, pv)
	}
}

func withKey(fk string, errs []RunError) []RunError {
	out := make([]RunError, len(errs))
	for i, e := range errs {
		e.ForeignKey = fk
		out[i] = e
	}
	return out
}

func (r *inboundRun) previewNew(ctx context.Context, c candidate) {
	r.applyRow(c)
	values, errs := c.mapped, c.errs
	if len(errs) == 0 {
		values, errs = r.complete(c.mapped)
	}
	if len(errs) == 0 {
		errs = r.kindRequired(c, values)
	}
	archive := c.backfill && len(errs) == 0 && (isFinalStatus(values["status"]) || r.closes(values))
	switch {
	case len(errs) > 0:
		r.run.Failed++
		r.run.Errors = append(r.run.Errors, withKey(c.fk, errs)...)
	case !c.backfill:
		r.run.New++
	default:
		r.run.Backfilled++
		if archive {
			r.run.Archived++
		}
	}
	// Meldender zeigen (Entwurf 3.6): Wen der Lauf als Ersteller eintragen würde.
	var reporter string
	if len(errs) == 0 {
		if name := strings.TrimSpace(values["reporter_name"]); name != "" {
			if label, rerr := ReporterLabel(ctx, r.in.Store.db, name); rerr == nil {
				reporter = label
			}
		}
	}
	r.addPreview(Preview{ForeignKey: c.fk, Values: values, Errors: withKey(c.fk, errs), IsNew: true,
		Backfill: c.backfill, Archive: archive, Reporter: reporter, Target: c.target, Rule: c.rule, RuleGroup: c.ruleGroup, Kept: c.kept, Umbau: c.umbau})
}

func (r *inboundRun) previewChanged(ctx context.Context, c candidate, link *Link) error {
	r.applyRow(c)
	errs := c.errs
	var apply map[string]string
	if len(errs) == 0 {
		pdhNow, err := r.target.Read(ctx, *link.RefID)
		switch {
		case errors.Is(err, ErrNotFound):
			errs = []RunError{{Message: LinkErrRecordGone}}
		case err != nil:
			return err
		default:
			dec, _, _, err := r.decide(ctx, c, link, pdhNow)
			if err != nil {
				return err
			}
			if len(dec.Apply) == 0 && len(dec.KeepPDH) == 0 {
				return nil
			}
			apply = dec.Apply
		}
	}
	if len(errs) > 0 {
		r.run.Failed++
		r.run.Errors = append(r.run.Errors, withKey(c.fk, errs)...)
	} else {
		r.run.Changed++
	}
	r.addPreview(Preview{ForeignKey: c.fk, Values: apply, Errors: withKey(c.fk, errs), IsNew: false,
		Target: c.target, Rule: c.rule, RuleGroup: c.ruleGroup, Kept: c.kept, Umbau: c.umbau})
	return nil
}
