package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"pdh/internal/modules/extsync"
)

// syncLookupSlots: so viele leere Zeilen zeigt die Karte zum Anlegen.
const syncLookupSlots = 2

// syncCheckRowTarget prüft die Störungsregel gegen die Quelltabelle und die
// Nachschlagetabellen des Profils. Ohne Regel geschieht nichts; sonst wird die
// Tabelle einmal gelesen.
func (h *Handler) syncCheckRowTarget(ctx context.Context, p *extsync.Profile) error {
	if !p.PerRowTarget() {
		return nil
	}
	if p.SourceTable == "" {
		return fmt.Errorf("Bitte zuerst im Schritt Quelle eine Tabelle wählen")
	}
	rd, _, _, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		return err
	}
	t, err := rd.Describe(ctx, p.SourceSchema, p.SourceTable)
	if err != nil {
		return fmt.Errorf("Tabelle %s nicht lesbar: %w", syncTableKey(p.SourceSchema, p.SourceTable), err)
	}
	lookups, err := h.syncStore().Lookups(ctx, p.ID)
	if err != nil {
		return fmt.Errorf("Nachschlagetabellen nicht lesbar: %w", err)
	}
	return extsync.CheckRowTarget(t, p, lookups...)
}

// syncLookupsFromForm liest die Karte „Nachschlagen“ aus dem Quellen-Formular
// (Entwurf 3.1). Je Zeile: Bezeichnung, Spalte der Quelle, Tabelle, Nummern-
// und Textspalte. Jede Angabe wird gegen die gelesene Quelle und die gewählte
// Nachschlagetabelle geprüft – Namen aus dem Formular gelten nie ungeprüft.
func syncLookupsFromForm(ctx context.Context, rd syncReader, src *extsync.TableInfo, r *http.Request) ([]extsync.Lookup, error) {
	tables, err := rd.Tables(ctx)
	if err != nil {
		return nil, fmt.Errorf("Tabellen nicht lesbar: %w", err)
	}
	type ref struct{ schema, name string }
	byKey := make(map[string]ref, len(tables))
	for _, t := range tables {
		byKey[syncTableKey(t.Schema, t.Name)] = ref{schema: t.Schema, name: t.Name}
	}
	srcCols := make(map[string]bool, len(src.Columns))
	for _, c := range src.Columns {
		srcCols[c.Name] = true
	}

	labels, cols := r.Form["lk_label"], r.Form["lk_column"]
	tbls, keys, texts := r.Form["lk_table"], r.Form["lk_key"], r.Form["lk_text"]
	lines := len(cols)
	lines = max(lines, len(tbls))
	lines = max(lines, len(keys))
	lines = max(lines, len(texts))

	var out []extsync.Lookup
	seen := map[string]bool{}
	for i := 0; i < lines; i++ {
		at := func(list []string) string {
			if i >= len(list) {
				return ""
			}
			return strings.TrimSpace(list[i])
		}
		label, col, tbl, key, text := at(labels), at(cols), at(tbls), at(keys), at(texts)
		if col == "" && tbl == "" && key == "" && text == "" {
			continue // leere Zeile
		}
		if col == "" || tbl == "" || key == "" || text == "" {
			return nil, fmt.Errorf("Nachschlagen Zeile %d: Spalte der Quelle, Tabelle, Nummern- und Textspalte sind alle nötig", i+1)
		}
		if !srcCols[col] {
			return nil, fmt.Errorf("Nachschlagen: Spalte ‚%s‘ gibt es in der Quelle nicht", col)
		}
		if seen[col] {
			return nil, fmt.Errorf("Nachschlagen: Spalte ‚%s‘ ist doppelt eingetragen", col)
		}
		seen[col] = true
		rf, ok := byKey[tbl]
		if !ok {
			return nil, fmt.Errorf("Nachschlagen: Tabelle ‚%s‘ gibt es nicht", tbl)
		}
		info, err := rd.Describe(ctx, rf.schema, rf.name)
		if err != nil {
			return nil, fmt.Errorf("Nachschlagen: Tabelle ‚%s‘ nicht lesbar: %w", tbl, err)
		}
		have := make(map[string]bool, len(info.Columns))
		for _, c := range info.Columns {
			have[c.Name] = true
		}
		if !have[key] {
			return nil, fmt.Errorf("Nachschlagen: Nummernspalte ‚%s‘ gibt es in ‚%s‘ nicht", key, tbl)
		}
		if !have[text] {
			return nil, fmt.Errorf("Nachschlagen: Textspalte ‚%s‘ gibt es in ‚%s‘ nicht", text, tbl)
		}
		out = append(out, extsync.Lookup{
			Position: len(out), Label: label, ForeignColumn: col,
			Schema: rf.schema, Table: rf.name, KeyColumn: key, TextColumn: text,
		})
	}
	if len(out) > extsync.MaxLookups {
		return nil, fmt.Errorf("Nachschlagen: höchstens %d Tabellen je Profil", extsync.MaxLookups)
	}
	return out, nil
}

// syncLookupsView baut die Zeilen der Karte „Nachschlagen“: die gespeicherten
// Tabellen, ihre Auswahlmöglichkeiten und leere Zeilen zum Anlegen weiterer.
// Bei der Vorlage „Störmeldung …“ (Entwurf 3.8) sind die ersten vier Zeilen mit
// ihrer Bezeichnung vorbereitet – Anlage, Anlagenteil, Grund, Art –, solange
// noch keine Nachschlagetabelle gespeichert ist; gewählt werden dort nur noch
// Tabelle und Spalten.
func syncLookupsView(ctx context.Context, rd syncReader, src *extsync.TableInfo, tables []extsync.TableInfo, saved []extsync.Lookup, template string) []syncLookupRow {
	var tableKeys []string
	for _, t := range tables {
		tableKeys = append(tableKeys, syncTableKey(t.Schema, t.Name))
	}
	var srcColumns []string
	if src != nil {
		for _, c := range src.Columns {
			srcColumns = append(srcColumns, c.Name)
		}
	}
	row := func(l extsync.Lookup) syncLookupRow {
		r := syncLookupRow{
			Label: l.Label, Column: l.ForeignColumn, Key: l.KeyColumn, Text: l.TextColumn,
			Tables: tableKeys, Columns: srcColumns,
		}
		if l.Table != "" {
			r.Table = syncTableKey(l.Schema, l.Table)
		}
		if rd != nil && l.Table != "" {
			// Spalten der gewählten Nachschlagetabelle als Vorschläge für
			// Nummern- und Textspalte (datalist im Formular).
			if info, err := rd.Describe(ctx, l.Schema, l.Table); err == nil {
				for _, c := range info.Columns {
					r.KeyColumns = append(r.KeyColumns, c.Name)
				}
				r.TextColumns = r.KeyColumns
			}
		}
		return r
	}
	var prepared []string
	if len(saved) == 0 && template == extsync.TemplateFault {
		prepared = extsync.TemplateLookupLabels
	}
	out := make([]syncLookupRow, 0, len(saved)+len(prepared)+syncLookupSlots)
	for _, l := range saved {
		out = append(out, row(l))
	}
	for i := 0; i < len(prepared)+syncLookupSlots && len(saved)+i < extsync.MaxLookups; i++ {
		r := syncLookupRow{Tables: tableKeys, Columns: srcColumns}
		if i < len(prepared) {
			r.Label = prepared[i]
		}
		out = append(out, r)
	}
	return out
}
