package extsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Übertragbare Vorlage eines Profils (0.82.94, Entwurf
// docs/superpowers/specs/2026-11-30-mcp-abgleich-design.md, Tabelle
// sync_templates). Die Vorlage enthält KEINE Kennungen: Verbindung, Abteilung
// und Anlagen sind am Zielsystem andere. Tabellen und Spalten stehen mit ihrem
// Namen darin; geprüft werden sie erst beim Anwenden gegen den gelesenen Aufbau
// der Fremddatenbank (CheckSource, CheckRowTarget, CheckMaps). Einträge der
// Zuordnungslisten nennen ihr Ziel im PDH als Pfad bzw. Namen („Halle 1 ›
// Presse 3“, „Elektrik“) und werden beim Anwenden nach dem Namen zugeordnet.
// Einzige Ausnahme: die Zuständigkeit an Einträgen der Liste „Kategorie“
// (TemplateMapEntry.GroupID …) – sie gilt nur, wenn es die Kennung am Zielsystem
// gibt und die Person sie wählen darf, sonst entfällt sie.
//
// Validate prüft nur das Format (bekannte Felder, Richtungen, Prüfungen, Größen),
// nie die Datenbank.

// TemplateFormat ist die Fassung des Formats; ältere Fassungen gibt es noch nicht.
const TemplateFormat = 1

// Grenzen einer Vorlage (Schutz vor Rieseneingaben, auch über den KI-Zugang).
const (
	TemplateMaxMaps       = 40
	TemplateMaxTranslate  = 200
	TemplateMaxMapEntries = 2000
	TemplateMaxNameLen    = 128 // Tabellen- und Spaltennamen (SQL Server: 128)
	TemplateMaxValueLen   = 500
	TemplateMaxBytes      = 512 << 10
)

// TemplatePayload beschreibt ein Profil ohne Kennungen.
type TemplatePayload struct {
	Format int `json:"format"`
	// TargetType: Grundziel ticket oder fault (Vorgaben und Pflichtfelder).
	TargetType string `json:"target_type"`
	// RowRule: Störungsregel (leer = TargetType gilt für alle Zeilen). Alte Form:
	// beim Anwenden wird daraus die Regel-Liste [{fault, row_rule}] mit Vorgabe
	// ticket. Nicht zusammen mit RowRules/RowDefault.
	RowRule *RowRule `json:"row_rule,omitempty"`
	// RowRules/RowDefault: Regel-Liste je Zielart mit Vorgabe-Art (0.82.101).
	RowRules   []TargetRule   `json:"row_rules,omitempty"`
	RowDefault string         `json:"row_default,omitempty"`
	Source     TemplateSource `json:"source"`
	// Lookups: Nachschlagetabellen (höchstens MaxLookups).
	Lookups []TemplateLookup `json:"lookups,omitempty"`
	// Maps: Feldzuordnungen mit Richtung und Übersetzung.
	Maps []TemplateMap `json:"maps,omitempty"`
	// Defaults: Vorgabewerte je PDH-Feld.
	Defaults     map[string]string     `json:"defaults,omitempty"`
	CommentTable *TemplateCommentTable `json:"comment_table,omitempty"`
	// CommentRules: Regeln auf Spalten der Kommentartabelle – Kommentar, Maßnahme
	// oder Ursache (0.82.101); nur mit comment_table.
	CommentRules []CommentRule `json:"comment_rules,omitempty"`
	// Feedback: Schritt „Rückmeldung“ (0.82.109) mit denselben Schlüsseln wie am
	// Profil. Fehlt die Angabe (ältere Vorlage), bleibt die Rückmeldung des Profils,
	// wie sie ist.
	Feedback *Feedback `json:"feedback,omitempty"`
	// AckReply: Eingangsbestätigung (0.82.337). Fehlt die Angabe (ältere Vorlage), bleibt
	// die des Profils, wie sie ist.
	AckReply *AckReply `json:"ack_reply,omitempty"`
	// MapEntries: Einträge der Zuordnungslisten (Nummer → Pfad bzw. Name im PDH).
	MapEntries      []TemplateMapEntry `json:"map_entries,omitempty"`
	FilterSQL       string             `json:"filter_sql,omitempty"`
	WindowDays      int                `json:"window_days,omitempty"`
	MaxNew          int                `json:"max_new,omitempty"`
	IntervalMinutes int                `json:"interval_minutes,omitempty"`
	TimeZone        string             `json:"time_zone,omitempty"`
}

// TemplateSource: Tabelle der Meldungen samt Schlüssel und Änderungserkennung.
// Schema leer = beim Anwenden die Tabelle mit diesem Namen in irgendeinem Schema
// (nur wenn es genau eine gibt).
type TemplateSource struct {
	Schema        string   `json:"schema,omitempty"`
	Table         string   `json:"table"`
	KeyColumns    []string `json:"key_columns"`
	ChangeKind    string   `json:"change_kind,omitempty"` // none | timestamp | rowversion
	ChangeColumn  string   `json:"change_column,omitempty"`
	CreatedColumn string   `json:"created_column,omitempty"`
}

// TemplateLookup: Nachschlagetabelle (Zahl in ForeignColumn → Text aus TextColumn).
type TemplateLookup struct {
	Label         string `json:"label,omitempty"`
	ForeignColumn string `json:"column"`
	Schema        string `json:"schema,omitempty"`
	Table         string `json:"table"`
	KeyColumn     string `json:"key_column"`
	TextColumn    string `json:"text_column"`
}

// TemplateMap: Feldzuordnung. Column ist eine Spalte der Quelle oder die
// virtuelle Spalte einer Nachschlagetabelle („nachschlag:<Spalte>“).
type TemplateMap struct {
	Field     string            `json:"field"`
	Column    string            `json:"column,omitempty"`
	Direction string            `json:"direction,omitempty"` // herein (Standard) | hinaus | beides
	Fixed     *string           `json:"fixed,omitempty"`
	Translate map[string]string `json:"translate,omitempty"`
}

// TemplateCommentTable: Kommentartabelle im Fremdsystem.
type TemplateCommentTable struct {
	Schema       string `json:"schema,omitempty"`
	Table        string `json:"table"`
	FKColumn     string `json:"fk_column"`
	TextColumn   string `json:"text_column"`
	AuthorColumn string `json:"author_column,omitempty"`
	TimeColumn   string `json:"time_column,omitempty"`
	// ResolvingColumn: Spalte für „Lösung“ (0.82.109). nil = ältere Vorlage ohne
	// diese Angabe (die Spalte des Profils bleibt), "" = keine Spalte.
	ResolvingColumn *string `json:"resolving_column,omitempty"`
}

// TemplateMapEntry: ein Eintrag einer Zuordnungsliste. Target ist der Pfad der
// Anlage („Werk › Halle 1 › Presse 3“) bzw. der Name der Kategorie oder des
// Stillstandsgrunds; leer = die Nummer ist bekannt, aber nicht zugeordnet.
//
// GroupID, UserID, ResponsibleID: Zuständigkeit des Eintrags (nur Liste
// „Kategorie“, Migration 245) als Kennungen dieses PDH. Auf einem anderen Server
// gibt es sie meist nicht – beim Anwenden entfallen unbekannte oder nicht
// erlaubte Kennungen still.
type TemplateMapEntry struct {
	Kind          string `json:"kind"`
	ForeignKey    string `json:"foreign_key"`
	Target        string `json:"target,omitempty"`
	GroupID       string `json:"group_id,omitempty"`
	UserID        string `json:"user_id,omitempty"`
	ResponsibleID string `json:"responsible_id,omitempty"`
}

// templateUUIDRe: Form einer Kennung in der Vorlage.
var templateUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ParseTemplate liest eine Vorlage aus JSON und prüft das Format. Unbekannte
// Angaben werden abgelehnt (Tippfehler wie „direktion“ fallen sonst still weg).
func ParseTemplate(raw []byte) (*TemplatePayload, error) {
	if len(raw) == 0 {
		return nil, errors.New("Vorlage ist leer")
	}
	if len(raw) > TemplateMaxBytes {
		return nil, fmt.Errorf("Vorlage ist zu groß (höchstens %d KB)", TemplateMaxBytes>>10)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var t TemplatePayload
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("Vorlage ist kein gültiges JSON im Vorlagenformat: %v", err)
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return &t, nil
}

// Validate prüft das Format: Zielart, bekannte PDH-Felder, Richtungen,
// Prüfungen der Störungsregel, Filter, Grenzen. Tabellen und Spalten prüft erst
// das Anwenden. Validate ergänzt fehlende Angaben (Format, Richtung herein,
// Änderungserkennung none) und räumt Leerzeichen am Rand auf.
func (t *TemplatePayload) Validate() error {
	if t == nil {
		return errors.New("Vorlage fehlt")
	}
	if t.Format == 0 {
		t.Format = TemplateFormat
	}
	if t.Format != TemplateFormat {
		return fmt.Errorf("Vorlagenformat %d wird nicht unterstützt (nur %d)", t.Format, TemplateFormat)
	}
	t.TargetType = strings.TrimSpace(t.TargetType)
	if Fields(t.TargetType) == nil {
		return errors.New("Zielart muss ticket oder fault sein")
	}
	name := func(what, v string, required bool) error {
		if required && v == "" {
			return fmt.Errorf("%s fehlt", what)
		}
		if len([]rune(v)) > TemplateMaxNameLen {
			return fmt.Errorf("%s ‚%s…‘ ist zu lang", what, string([]rune(v)[:20]))
		}
		return nil
	}
	s := &t.Source
	s.Schema, s.Table = strings.TrimSpace(s.Schema), strings.TrimSpace(s.Table)
	s.ChangeColumn, s.CreatedColumn = strings.TrimSpace(s.ChangeColumn), strings.TrimSpace(s.CreatedColumn)
	if err := name("Schema der Quelle", s.Schema, false); err != nil {
		return err
	}
	if err := name("Tabelle der Quelle", s.Table, true); err != nil {
		return err
	}
	if len(s.KeyColumns) == 0 {
		return errors.New("Schlüsselspalten der Quelle fehlen")
	}
	if len(s.KeyColumns) > 8 {
		return errors.New("Höchstens 8 Schlüsselspalten")
	}
	for i, k := range s.KeyColumns {
		s.KeyColumns[i] = strings.TrimSpace(k)
		if err := name("Schlüsselspalte", s.KeyColumns[i], true); err != nil {
			return err
		}
	}
	switch s.ChangeKind = strings.TrimSpace(s.ChangeKind); s.ChangeKind {
	case "":
		s.ChangeKind = changeKindNone
	case changeKindNone, changeKindTimestamp, changeKindRowVersion:
	default:
		return fmt.Errorf("Art der Änderungserkennung ‚%s‘ ist unbekannt (none, timestamp, rowversion)", s.ChangeKind)
	}
	if s.ChangeKind != changeKindNone && s.ChangeColumn == "" {
		return errors.New("Änderungsspalte fehlt")
	}
	if err := name("Änderungsspalte", s.ChangeColumn, false); err != nil {
		return err
	}
	if err := name("Anlagedatum-Spalte", s.CreatedColumn, false); err != nil {
		return err
	}

	if len(t.Lookups) > MaxLookups {
		return fmt.Errorf("Höchstens %d Nachschlagetabellen", MaxLookups)
	}
	lookupCols := map[string]bool{}
	for i := range t.Lookups {
		l := &t.Lookups[i]
		l.Label, l.ForeignColumn = strings.TrimSpace(l.Label), strings.TrimSpace(l.ForeignColumn)
		l.Schema, l.Table = strings.TrimSpace(l.Schema), strings.TrimSpace(l.Table)
		l.KeyColumn, l.TextColumn = strings.TrimSpace(l.KeyColumn), strings.TrimSpace(l.TextColumn)
		for _, c := range []struct{ what, v string }{{"Spalte der Quelle", l.ForeignColumn}, {"Nachschlagetabelle", l.Table},
			{"Nummernspalte", l.KeyColumn}, {"Textspalte", l.TextColumn}} {
			if err := name(fmt.Sprintf("Nachschlagen %d: %s", i+1, c.what), c.v, true); err != nil {
				return err
			}
		}
		if len([]rune(l.Label)) > 60 {
			return fmt.Errorf("Nachschlagen %d: Bezeichnung zu lang", i+1)
		}
		if lookupCols[l.ForeignColumn] {
			return fmt.Errorf("Nachschlagen: Spalte ‚%s‘ ist doppelt eingetragen", l.ForeignColumn)
		}
		lookupCols[l.ForeignColumn] = true
	}

	// Ziel je Zeile: die Regeln bestimmen, welche Felder zugeordnet werden dürfen.
	probe := &Profile{TargetType: t.TargetType}
	t.RowDefault = strings.TrimSpace(t.RowDefault)
	if len(t.RowRules) > 0 || t.RowDefault != "" {
		if t.RowRule != nil {
			return errors.New("Bitte entweder row_rule (alte Form) oder row_rules angeben, nicht beides")
		}
		t.RowRules = NormalizeTargetRules(t.RowRules)
		if err := ValidateTargetRules(t.RowRules, t.RowDefault, nil, nil); err != nil {
			return err
		}
		probe.RowRules, probe.RowDefault = t.RowRules, t.RowDefault
	} else if t.RowRule != nil {
		r := t.RowRule.Normalize()
		if err := r.Validate(nil, nil); err != nil {
			return err
		}
		if r.Empty() {
			t.RowRule = nil
		} else {
			t.RowRule = &r
			probe.RowRule = r
		}
	}
	fields := fieldIndex(CheckFields(probe))

	if len(t.Maps) > TemplateMaxMaps {
		return fmt.Errorf("Höchstens %d Feldzuordnungen", TemplateMaxMaps)
	}
	seen := map[string]bool{}
	for i := range t.Maps {
		m := &t.Maps[i]
		m.Field, m.Column, m.Direction = strings.TrimSpace(m.Field), strings.TrimSpace(m.Column), strings.TrimSpace(m.Direction)
		f, ok := fields[m.Field]
		if !ok {
			return fmt.Errorf("Feld ‚%s‘ gibt es im Ziel nicht", m.Field)
		}
		if seen[m.Field] {
			return fmt.Errorf("Feld ‚%s‘ ist mehrfach zugeordnet", f.Label)
		}
		seen[m.Field] = true
		switch m.Direction {
		case "":
			m.Direction = DirIn
		case DirIn, DirOut, DirBoth:
		default:
			return fmt.Errorf("%s: Richtung ‚%s‘ ist unbekannt (herein, hinaus, beides)", f.Label, m.Direction)
		}
		if m.Fixed != nil {
			v := strings.TrimSpace(*m.Fixed)
			if v == "" {
				m.Fixed = nil
			} else {
				m.Fixed = &v
			}
		}
		if m.Column == "" && m.Fixed == nil {
			return fmt.Errorf("%s: weder Spalte noch fester Wert", f.Label)
		}
		if strings.HasPrefix(m.Column, LookupFieldPrefix) && !lookupCols[strings.TrimPrefix(m.Column, LookupFieldPrefix)] {
			return fmt.Errorf("%s: Nachschlagetabelle für ‚%s‘ fehlt in der Vorlage", f.Label, strings.TrimPrefix(m.Column, LookupFieldPrefix))
		}
		if err := name(f.Label+": Spalte", strings.TrimPrefix(m.Column, LookupFieldPrefix), false); err != nil {
			return err
		}
		if len(m.Translate) > TemplateMaxTranslate {
			return fmt.Errorf("%s: höchstens %d Übersetzungen", f.Label, TemplateMaxTranslate)
		}
		for k, v := range m.Translate {
			if len([]rune(k)) > TemplateMaxValueLen || len([]rune(v)) > TemplateMaxValueLen {
				return fmt.Errorf("%s: Übersetzung zu lang", f.Label)
			}
			if f.Kind == fieldKindEnum {
				if _, ok := canonEnum(f, v); !ok {
					return fmt.Errorf("%s: Übersetzung ‚%s‘ → ‚%s‘ führt zu keinem gültigen Wert", f.Label, k, v)
				}
			}
		}
		if m.Fixed != nil {
			if m.Direction != DirIn {
				return fmt.Errorf("%s: ein fester Wert gilt nur hereinkommend", f.Label)
			}
			if f.Kind == fieldKindEnum {
				if _, ok := canonEnum(f, *m.Fixed); !ok {
					return fmt.Errorf("%s: fester Wert ‚%s‘ ist kein gültiger Wert", f.Label, *m.Fixed)
				}
			}
		}
	}

	for k, v := range t.Defaults {
		f, ok := fields[k]
		if !ok {
			return fmt.Errorf("Vorgabewert für unbekanntes Feld ‚%s‘", k)
		}
		v = strings.TrimSpace(v)
		if f.Kind == fieldKindEnum && v != "" {
			c, ok := canonEnum(f, v)
			if !ok {
				return fmt.Errorf("Vorgabewert für %s ist ungültig", f.Label)
			}
			v = c
		}
		if (f.MaxLen > 0 && len([]rune(v)) > f.MaxLen) || len([]rune(v)) > TemplateMaxValueLen {
			return fmt.Errorf("Vorgabewert für %s ist zu lang", f.Label)
		}
		if v == "" {
			delete(t.Defaults, k)
			continue
		}
		t.Defaults[k] = v
	}

	if ct := t.CommentTable; ct != nil {
		ct.Schema, ct.Table = strings.TrimSpace(ct.Schema), strings.TrimSpace(ct.Table)
		ct.FKColumn, ct.TextColumn = strings.TrimSpace(ct.FKColumn), strings.TrimSpace(ct.TextColumn)
		ct.AuthorColumn, ct.TimeColumn = strings.TrimSpace(ct.AuthorColumn), strings.TrimSpace(ct.TimeColumn)
		for _, c := range []struct {
			what, v string
			req     bool
		}{{"Kommentartabelle", ct.Table, true}, {"Kommentare: Verweis auf die Meldung", ct.FKColumn, true},
			{"Kommentare: Text", ct.TextColumn, true}, {"Kommentare: Verfasser", ct.AuthorColumn, false},
			{"Kommentare: Zeit", ct.TimeColumn, false}, {"Kommentare: Schema", ct.Schema, false}} {
			if err := name(c.what, c.v, c.req); err != nil {
				return err
			}
		}
	}
	if ct := t.CommentTable; ct != nil && ct.ResolvingColumn != nil {
		v := strings.TrimSpace(*ct.ResolvingColumn)
		ct.ResolvingColumn = &v
		if err := name("Kommentare: Lösung", v, false); err != nil {
			return err
		}
	}
	if t.Feedback != nil {
		t.Feedback = t.Feedback.normalized()
		f := t.Feedback
		for _, c := range []struct{ what, v string }{{"Rückmeldung: Erledigt", f.DoneColumn},
			{"Rückmeldung: Beendet am", f.EndColumn}, {"Rückmeldung: Beendet von", f.ByColumn}} {
			if err := name(c.what, c.v, false); err != nil {
				return err
			}
		}
		if len([]rune(f.DoneValue)) > TemplateMaxValueLen || len([]rune(f.OpenValue)) > TemplateMaxValueLen {
			return errors.New("Rückmeldung: Wert für erledigt oder offen ist zu lang")
		}
		if err := f.Only.Validate(nil, nil); err != nil {
			return fmt.Errorf("Rückmeldung: ‚Nur wenn …‘ – %v", err)
		}
	}
	if t.AckReply != nil {
		t.AckReply = t.AckReply.Normalized()
		if err := t.AckReply.Validate(); err != nil {
			return err
		}
	}
	if len(t.CommentRules) > 0 {
		if t.CommentTable == nil {
			return errors.New("comment_rules brauchen eine comment_table")
		}
		t.CommentRules = NormalizeCommentRules(t.CommentRules)
		if err := ValidateCommentRules(t.CommentRules, nil, nil); err != nil {
			return fmt.Errorf("Kommentar-Regeln: %v", err)
		}
	}

	if len(t.MapEntries) > TemplateMaxMapEntries {
		return fmt.Errorf("Höchstens %d Einträge in den Zuordnungslisten", TemplateMaxMapEntries)
	}
	seenEntry := map[[2]string]bool{}
	for i := range t.MapEntries {
		e := &t.MapEntries[i]
		e.Kind, e.ForeignKey, e.Target = strings.TrimSpace(e.Kind), strings.TrimSpace(e.ForeignKey), strings.TrimSpace(e.Target)
		if MapKindLabel(e.Kind) == e.Kind {
			return fmt.Errorf("Zuordnungsliste ‚%s‘ ist unbekannt (asset, asset_part, category, downtime_reason, setup_reason)", e.Kind)
		}
		if e.ForeignKey == "" || len([]rune(e.ForeignKey)) > TemplateMaxValueLen || len([]rune(e.Target)) > TemplateMaxValueLen {
			return fmt.Errorf("%s: Nummer fehlt oder ist zu lang", MapKindLabel(e.Kind))
		}
		for _, id := range []*string{&e.GroupID, &e.UserID, &e.ResponsibleID} {
			*id = strings.TrimSpace(*id)
			if *id == "" {
				continue
			}
			if e.Kind != KindCategory {
				return fmt.Errorf("%s: Zuständigkeit gibt es nur in der Liste Kategorie", MapKindLabel(e.Kind))
			}
			if !templateUUIDRe.MatchString(*id) {
				return fmt.Errorf("%s: Nummer ‚%s‘ – Zuständigkeit ist keine gültige Kennung", MapKindLabel(e.Kind), e.ForeignKey)
			}
		}
		k := [2]string{e.Kind, e.ForeignKey}
		if seenEntry[k] {
			return fmt.Errorf("%s: Nummer ‚%s‘ ist doppelt", MapKindLabel(e.Kind), e.ForeignKey)
		}
		seenEntry[k] = true
	}

	t.FilterSQL = strings.TrimSpace(t.FilterSQL)
	if err := ValidateFilter(t.FilterSQL); err != nil {
		return fmt.Errorf("Filter: %w", err)
	}
	if t.WindowDays < 0 || t.WindowDays > 3650 {
		return errors.New("Zeitfenster: 0 bis 3650 Tage")
	}
	if t.MaxNew < 0 || t.MaxNew > 10000 {
		return errors.New("Obergrenze neuer Meldungen: 1 bis 10000")
	}
	if t.IntervalMinutes != 0 && (t.IntervalMinutes < MinIntervalMinutes || t.IntervalMinutes > MaxIntervalMinutes) {
		return fmt.Errorf("Takt: %d bis %d Minuten", MinIntervalMinutes, MaxIntervalMinutes)
	}
	t.TimeZone = strings.TrimSpace(t.TimeZone)
	if _, err := (&Profile{TimeZone: t.TimeZone}).ForeignLocation(nil); err != nil {
		return err
	}
	return nil
}

// TemplateFromProfile bildet die Vorlage eines Profils (ohne Kennungen und ohne
// Zuordnungslisten – deren Ziele kennt nur die Oberfläche als Pfad).
func TemplateFromProfile(p *Profile, lookups []Lookup, maps []FieldMap) TemplatePayload {
	t := TemplatePayload{Format: TemplateFormat, TargetType: p.TargetType,
		Source: TemplateSource{Schema: p.SourceSchema, Table: p.SourceTable, KeyColumns: append([]string(nil), p.KeyColumns...),
			ChangeKind: p.ChangeKind, ChangeColumn: p.ChangeColumn, CreatedColumn: p.CreatedColumn},
		FilterSQL: p.FilterSQL, WindowDays: p.WindowDays, MaxNew: p.MaxNew, IntervalMinutes: p.IntervalMinutes, TimeZone: p.TimeZone}
	if len(p.RowRules) > 0 || p.RowDefault != "" {
		// Regel-Liste (0.82.101); Profile ohne Liste behalten die alte Form.
		rules, def := p.EffectiveRules()
		t.RowRules, t.RowDefault = copyTargetRules(rules), def
	} else if r := p.EffectiveRowRule(); !r.Empty() {
		t.RowRule = &r
	}
	for _, l := range lookups {
		t.Lookups = append(t.Lookups, TemplateLookup{Label: l.Label, ForeignColumn: l.ForeignColumn, Schema: l.Schema,
			Table: l.Table, KeyColumn: l.KeyColumn, TextColumn: l.TextColumn})
	}
	for _, m := range maps {
		tm := TemplateMap{Field: m.PDHField, Column: m.ForeignColumn, Direction: m.Direction}
		if m.FixedValue != nil && *m.FixedValue != "" {
			v := *m.FixedValue
			tm.Fixed = &v
		}
		if len(m.Translate) > 0 {
			tm.Translate = map[string]string{}
			for k, v := range m.Translate {
				tm.Translate[k] = v
			}
		}
		t.Maps = append(t.Maps, tm)
	}
	if len(p.Defaults) > 0 {
		t.Defaults = map[string]string{}
		for k, v := range p.Defaults {
			t.Defaults[k] = v
		}
	}
	if ct := p.CommentTable; ct != nil {
		t.CommentTable = &TemplateCommentTable{Schema: ct.Schema, Table: ct.Table, FKColumn: ct.FKColumn,
			TextColumn: ct.TextColumn, AuthorColumn: ct.AuthorColumn, TimeColumn: ct.TimeColumn}
		// Mit Rückmeldung immer genannt, auch leer (sonst gälte die Vorlage als älter); ohne
		// gespeicherte Rückmeldung nie – die Vorlage bleibt dann wie vor 0.82.109.
		if p.Feedback != nil {
			resolving := ct.ResolvingColumn
			t.CommentTable.ResolvingColumn = &resolving
		}
		t.CommentRules = copyCommentRules(p.CommentRules)
	}
	t.Feedback = p.Feedback.Copy()
	t.AckReply = p.AckReply.Copy()
	return t
}

// Copy liefert eine tiefe Kopie der Angaben (nil bleibt nil).
func (f *Feedback) Copy() *Feedback {
	if f == nil {
		return nil
	}
	c := *f
	c.Only = copyRowRule(f.Only)
	return &c
}

// copyRowRule liefert eine tiefe Kopie einer Bedingung (Werte eingeschlossen).
func copyRowRule(rule RowRule) RowRule {
	r := RowRule{}
	for _, g := range rule.Any {
		ng := RuleGroup{All: make([]RuleCond, 0, len(g.All))}
		for _, c := range g.All {
			c.Values = append([]string(nil), c.Values...)
			ng.All = append(ng.All, c)
		}
		r.Any = append(r.Any, ng)
	}
	return r
}

// FeedbackFor liefert die Rückmeldung der Vorlage für die gelesene Quelltabelle src:
// Spalten in der Schreibweise der Datenbank, was es nicht gibt, bleibt stehen und
// fällt bei der Prüfung auf. nil = die Vorlage nennt keine Rückmeldung.
func (t *TemplatePayload) FeedbackFor(src *TableInfo) *Feedback {
	f := t.Feedback.Copy()
	if f == nil {
		return nil
	}
	fix := func(col string) string {
		if n, ok := ColumnName(src, col); ok {
			return n
		}
		return col
	}
	f.DoneColumn, f.EndColumn, f.ByColumn = fix(f.DoneColumn), fix(f.EndColumn), fix(f.ByColumn)
	for gi := range f.Only.Any {
		for ci := range f.Only.Any[gi].All {
			f.Only.Any[gi].All[ci].Column = fix(f.Only.Any[gi].All[ci].Column)
		}
	}
	return f
}

// FindTable sucht eine Tabelle der Vorlage in der gelesenen Tabellenliste: mit
// Schema genau (Groß-/Kleinschreibung egal), ohne Schema nur, wenn es genau
// eine Tabelle dieses Namens gibt. Namen gelten nur aus der gelesenen Liste.
func FindTable(tables []TableInfo, schema, table string) (TableInfo, error) {
	var hits []TableInfo
	for _, t := range tables {
		if !strings.EqualFold(t.Name, table) {
			continue
		}
		if schema != "" && !strings.EqualFold(t.Schema, schema) {
			continue
		}
		hits = append(hits, t)
	}
	label := table
	if schema != "" {
		label = schema + "." + table
	}
	switch len(hits) {
	case 0:
		return TableInfo{}, fmt.Errorf("Tabelle ‚%s‘ gibt es in der Datenbank nicht", label)
	case 1:
		return hits[0], nil
	}
	// Mehrere Treffer: die genaue Schreibweise gewinnt, wenn sie eindeutig ist.
	var exact []TableInfo
	for _, h := range hits {
		if h.Name == table && (schema == "" || h.Schema == schema) {
			exact = append(exact, h)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	names := make([]string, 0, len(hits))
	for _, h := range hits {
		names = append(names, h.Schema+"."+h.Name)
	}
	sort.Strings(names)
	return TableInfo{}, fmt.Errorf("Tabelle ‚%s‘ ist mehrdeutig (%s) – bitte das Schema angeben", label, strings.Join(names, ", "))
}

// ColumnName liefert den Namen einer Spalte von t in der Schreibweise der
// Datenbank (Groß-/Kleinschreibung egal); ok = false, wenn es sie nicht gibt.
func ColumnName(t *TableInfo, col string) (string, bool) {
	if t == nil || col == "" {
		return "", false
	}
	if c, ok := findColumn(t, col); ok {
		return c.Name, true
	}
	for _, c := range t.Columns {
		if strings.EqualFold(c.Name, col) {
			return c.Name, true
		}
	}
	return "", false
}

// ApplyToProfile überträgt Quelle, Ziel, Regel, Vorgaben, Filter, Fenster,
// Obergrenze, Takt und Zeitzone der Vorlage auf p. src ist die gelesene
// Quelltabelle (Schema und Name aus der Datenbank). Spalten werden in die
// Schreibweise der Datenbank gebracht; was es nicht gibt, bleibt stehen und
// fällt bei CheckSource auf. Kommentartabelle und Nachschlagetabellen setzt der
// Aufrufer (sie brauchen weitere Tabellen).
func (t *TemplatePayload) ApplyToProfile(p *Profile, src *TableInfo) {
	fix := func(col string) string {
		if n, ok := ColumnName(src, col); ok {
			return n
		}
		return col
	}
	p.TargetType = t.TargetType
	p.SourceSchema, p.SourceTable = src.Schema, src.Name
	p.KeyColumns = nil
	for _, k := range t.Source.KeyColumns {
		p.KeyColumns = append(p.KeyColumns, fix(k))
	}
	p.ChangeKind = t.Source.ChangeKind
	p.ChangeColumn = ""
	if t.Source.ChangeKind != changeKindNone {
		p.ChangeColumn = fix(t.Source.ChangeColumn)
	}
	p.CreatedColumn = ""
	if t.Source.CreatedColumn != "" {
		p.CreatedColumn = fix(t.Source.CreatedColumn)
	}
	// Alte Angaben leeren; die Regeln kommen immer als Regel-Liste (0.82.101):
	// die alte Form row_rule wird zu [{fault, row_rule}] mit Vorgabe ticket.
	p.RowTargetColumn, p.RowTargetFaultValue, p.RowRule = "", "", RowRule{}
	p.RowRules, p.RowDefault = nil, ""
	fixRule := func(rule RowRule) RowRule {
		r := RowRule{}
		for _, g := range rule.Any {
			var ng RuleGroup
			for _, c := range g.All {
				if !strings.HasPrefix(c.Column, LookupFieldPrefix) {
					c.Column = fix(c.Column)
				}
				c.Values = append([]string(nil), c.Values...)
				ng.All = append(ng.All, c)
			}
			r.Any = append(r.Any, ng)
		}
		return r
	}
	switch {
	case len(t.RowRules) > 0 || t.RowDefault != "":
		for _, tr := range t.RowRules {
			p.RowRules = append(p.RowRules, TargetRule{Kind: tr.Kind, Rule: fixRule(tr.Rule)})
		}
		p.RowDefault = t.RowDefault
	case t.RowRule != nil && !t.RowRule.Empty():
		p.RowRules = []TargetRule{{Kind: RefFault, Rule: fixRule(*t.RowRule)}}
		p.RowDefault = RefTicket
	}
	p.Defaults = map[string]string{}
	for k, v := range t.Defaults {
		p.Defaults[k] = v
	}
	p.FilterSQL = t.FilterSQL
	p.WindowDays = t.WindowDays
	if t.MaxNew > 0 {
		p.MaxNew = t.MaxNew
	}
	if t.IntervalMinutes > 0 {
		p.IntervalMinutes = t.IntervalMinutes
	}
	p.TimeZone = t.TimeZone
}

// FieldMaps liefert die Feldzuordnungen der Vorlage für das Profil p (Spalten
// in der Schreibweise von src; virtuelle Spalten der Nachschlagetabellen bleiben).
func (t *TemplatePayload) FieldMaps(src *TableInfo) []FieldMap {
	out := make([]FieldMap, 0, len(t.Maps))
	for i, m := range t.Maps {
		col := m.Column
		if col != "" && !strings.HasPrefix(col, LookupFieldPrefix) {
			if n, ok := ColumnName(src, col); ok {
				col = n
			}
		} else if strings.HasPrefix(col, LookupFieldPrefix) {
			if n, ok := ColumnName(src, strings.TrimPrefix(col, LookupFieldPrefix)); ok {
				col = LookupFieldPrefix + n
			}
		}
		fm := FieldMap{PDHField: m.Field, ForeignColumn: col, Direction: m.Direction, Position: i}
		if fm.Direction == "" {
			fm.Direction = DirIn
		}
		if m.Fixed != nil {
			v := *m.Fixed
			fm.FixedValue = &v
		}
		if len(m.Translate) > 0 {
			fm.Translate = map[string]string{}
			for k, v := range m.Translate {
				fm.Translate[k] = v
			}
		}
		out = append(out, fm)
	}
	return out
}

// copyTargetRules liefert eine tiefe Kopie der Regel-Liste (Werte eingeschlossen).
func copyTargetRules(rules []TargetRule) []TargetRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]TargetRule, 0, len(rules))
	for _, tr := range rules {
		r := RowRule{}
		for _, g := range tr.Rule.Any {
			ng := RuleGroup{All: make([]RuleCond, 0, len(g.All))}
			for _, c := range g.All {
				c.Values = append([]string(nil), c.Values...)
				ng.All = append(ng.All, c)
			}
			r.Any = append(r.Any, ng)
		}
		out = append(out, TargetRule{Kind: tr.Kind, Rule: r})
	}
	return out
}
