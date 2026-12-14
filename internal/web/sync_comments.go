package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"pdh/internal/modules/extsync"
)

// Reiter „Kommentare“ des Abgleich-Profils (0.82.101, Entwurf Abschnitt 7):
// Kommentartabelle im Fremdsystem (bis 0.82.100 im Reiter „Zuordnungen“) und die
// Regel-Liste, die je Kommentarzeile Kommentar, Maßnahme oder Ursache wählt.
// Speichern über POST /sync/{id}/comments-web (sync.edit, gateRules).

// SyncCommentsView: Daten des Reiters „Kommentare“.
type SyncCommentsView struct {
	Tables      []string // Tabellen der Fremddatenbank (ohne die Quelle)
	Comments    extsync.CommentTable
	HasComments bool
	CommentsOff string // Grund, warum Kommentare nicht möglich sind
	// ReadOnlyNote: Kommentare werden nur gelesen (0.82.174) – warum.
	ReadOnlyNote string
	Columns      []string // Spalten der Kommentartabelle (Auswahl der Felder)
	ReadErr      string   // Kommentartabelle nicht lesbar
	Rule         *syncRuleEditView
	// Resolving: gespeicherte Spalte für „Lösung“ (0.82.109); ResolvingLocked: Der Schritt
	// „Rückmeldung“ ist nie gespeichert – das Feld ist gesperrt, weil die Spalte zu ihm gehört.
	// ResolvingSuggest: Vorschlag IsResolvingComment in diesem Fall – nur als Platzhalter und
	// Hinweis, nie als Wert: Speichern des Reiters änderte sonst den Kommentar-Befehl.
	Resolving        string
	ResolvingLocked  bool
	ResolvingSuggest string
}

// syncCommentTargetOptions: Ziele eines Kommentars zur Auswahl.
func syncCommentTargetOptions() []syncOption {
	out := make([]syncOption, 0, len(extsync.CommentTargets))
	for _, k := range extsync.CommentTargets {
		out = append(out, syncOption{Value: k, Label: extsync.CommentTargetLabel(k)})
	}
	return out
}

// syncCommentsView baut den Reiter. rd darf nil sein (nur Ansicht oder
// Datenbank nicht erreichbar): dann zeigt er das Gespeicherte.
func syncCommentsView(ctx context.Context, rd syncReader, p *extsync.Profile, table *extsync.TableInfo, tables []extsync.TableInfo, allowWrite bool) *SyncCommentsView {
	cv := &SyncCommentsView{}
	for _, t := range tables {
		if table != nil && t.Schema == table.Schema && t.Name == table.Name {
			continue
		}
		cv.Tables = append(cv.Tables, syncTableKey(t.Schema, t.Name))
	}
	var child *extsync.TableInfo
	if ct := p.CommentTable; ct != nil {
		cv.Comments, cv.HasComments = *ct, true
		if rd != nil {
			var err error
			if child, err = rd.Describe(ctx, ct.Schema, ct.Table); err != nil {
				child = nil
				cv.ReadErr = fmt.Sprintf("Tabelle %s nicht lesbar: %v", syncTableKey(ct.Schema, ct.Table), err)
			}
		}
	}
	switch {
	case len(p.KeyColumns) != 1:
		cv.CommentsOff = "Kommentare gehen nur bei genau einer Schlüsselspalte."
	case !allowWrite:
		cv.ReadOnlyNote = "Schreiben ist an der Verbindung nicht erlaubt – die Kommentare werden nur gelesen. Kommentare aus dem PDH gehen nicht ins Fremdsystem."
	case p.CommentTable != nil && p.CommentTable.ReadOnly:
		cv.ReadOnlyNote = "Die Kommentartabelle ist nur zum Lesen gespeichert. Damit Kommentare aus dem PDH ins Fremdsystem gehen, diesen Schritt neu speichern."
	}
	ev := &syncRuleEditView{NoSource: child == nil, Kinds: syncCommentTargetOptions(), Default: extsync.CommentToComment,
		ValuesSrc: "comments"}
	cv.Resolving, cv.ResolvingLocked = cv.Comments.ResolvingColumn, p.Feedback == nil
	if child != nil {
		for _, c := range child.Columns {
			cv.Columns = append(cv.Columns, c.Name)
			ev.Columns = append(ev.Columns, syncOption{Value: c.Name, Label: c.Name})
			if p.Feedback == nil && cv.Resolving == "" && strings.EqualFold(c.Name, "IsResolvingComment") {
				cv.ResolvingSuggest = c.Name
			}
		}
	}
	rules := make([]extsync.TargetRule, 0, len(p.CommentRules))
	for _, cr := range p.CommentRules {
		rules = append(rules, extsync.TargetRule{Kind: cr.Target, Rule: cr.Rule})
	}
	syncRuleCards(ev, rules, child != nil, func(c string) string { return c }, extsync.CommentToAction,
		extsync.MaxCommentRules, extsync.CommentTargetLabel)
	cv.Rule = ev
	return cv
}

// syncCommentRulesFromForm liest die Kommentar-Regeln (gleiche Felder wie die
// Regel-Liste der Zielart: r<N>_kind ist das Ziel).
func syncCommentRulesFromForm(r *http.Request) []extsync.CommentRule {
	rules, _ := syncRulesFromForm(r)
	out := make([]extsync.CommentRule, 0, len(rules))
	for _, tr := range rules {
		out = append(out, extsync.CommentRule{Target: tr.Kind, Rule: tr.Rule})
	}
	return extsync.NormalizeCommentRules(out)
}

// SyncCommentsWeb: POST /sync/{id}/comments-web – Kommentartabelle und
// Kommentar-Regeln speichern. Ohne Tabelle entfallen auch die Regeln.
func (h *Handler) SyncCommentsWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	fail := func(msg string) { http.Redirect(w, r, syncBack(p.ID, "comments", "", msg), http.StatusSeeOther) }
	if p.SourceTable == "" {
		fail("Bitte zuerst im Schritt Quelle eine Tabelle wählen")
		return
	}
	rd, _, cfg, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		fail(err.Error())
		return
	}
	t, err := rd.Describe(ctx, p.SourceSchema, p.SourceTable)
	if err != nil {
		fail("Tabelle " + syncTableKey(p.SourceSchema, p.SourceTable) + " nicht lesbar: " + err.Error())
		return
	}
	// Gesperrte Felder (keine Schreiberlaubnis, kein einzelner Schlüssel) sendet
	// der Browser nicht: ohne das Feld ct_table bleibt alles, wie es ist – sonst
	// wären Kommentartabelle und Regeln still gelöscht.
	if _, sent := r.Form["ct_table"]; !sent {
		fail("Nichts gespeichert: die Kommentartabelle lässt sich gerade nicht ändern")
		return
	}
	var comments *extsync.TableInfo
	old := p.CommentTable
	p.CommentTable, p.CommentRules = nil, nil
	if key := r.FormValue("ct_table"); key != "" {
		tables, terr := rd.Tables(ctx)
		if terr != nil {
			fail("Tabellen nicht lesbar: " + terr.Error())
			return
		}
		schema, table, found := syncFindTable(tables, key)
		if !found {
			fail("Kommentartabelle ‚" + key + "‘ gibt es in der Datenbank nicht")
			return
		}
		p.CommentTable = &extsync.CommentTable{Schema: schema, Table: table,
			FKColumn: strings.TrimSpace(r.FormValue("ct_fk")), TextColumn: strings.TrimSpace(r.FormValue("ct_text")),
			AuthorColumn: strings.TrimSpace(r.FormValue("ct_author")), TimeColumn: strings.TrimSpace(r.FormValue("ct_time"))}
		comments, _ = rd.Describe(ctx, schema, table)
		// Die Spalte für „Lösung“ gehört zum Schritt „Rückmeldung“: Ist er nie gespeichert,
		// bleibt sie leer (das Feld ist gesperrt; ein trotzdem gesendeter Wert zählt nicht).
		if _, sent := r.Form["ct_resolving"]; p.Feedback != nil && sent {
			// Gesendet (auch leer = keine Spalte): in der Schreibweise der Datenbank.
			col := strings.TrimSpace(r.FormValue("ct_resolving"))
			if n, ok := extsync.ColumnName(comments, col); ok {
				col = n
			}
			p.CommentTable.ResolvingColumn = col
		} else if p.Feedback != nil {
			p.CommentTable.KeepResolving(old) // ältere Formulare kennen das Feld nicht
		}
		p.CommentRules = syncCommentRulesFromForm(r)
	}
	allowWrite := cfg["allow_write"] == "true"
	if p.CommentTable != nil {
		p.CommentTable.ReadOnly = !allowWrite // ohne Schreiberlaubnis: nur lesen
	}
	errs := extsync.CheckCommentTable(t, comments, p, allowWrite)
	if len(errs) == 0 {
		// Die Rückmeldung hängt an der Kommentartabelle (Maßnahmen brauchen eine).
		maps, merr := h.syncStore().ListMaps(ctx, p.ID)
		if merr != nil {
			fail("Zuordnungen konnten nicht geladen werden")
			return
		}
		errs = extsync.CheckFeedback(t, p, maps, allowWrite)
	}
	if len(errs) > 0 {
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, e.Message)
		}
		fail(strings.Join(msgs, " · "))
		return
	}
	if err := h.syncStore().SaveProfile(ctx, p, getUser(r).ID); err != nil {
		fail(syncUserMessage(err))
		return
	}
	http.Redirect(w, r, syncBack(p.ID, "comments", "Kommentare gespeichert", ""), http.StatusSeeOther)
}

// syncCommentRuleValues: Werte einer Spalte der Kommentartabelle zum Ankreuzen
// („Werte aus der Quelle laden“ im Reiter „Kommentare“). Gelesen wird die
// gespeicherte Kommentartabelle.
func (h *Handler) syncCommentRuleValues(r *http.Request, p *extsync.Profile, col string, v *syncRuleValuesView, chosen map[string]bool) {
	col = strings.TrimSpace(col)
	ct := p.CommentTable
	switch {
	case col == "":
		v.Err = "Bitte zuerst eine Spalte wählen."
		return
	case ct == nil:
		v.Err = "Bitte zuerst die Kommentartabelle speichern."
		return
	}
	ctx := r.Context()
	rd, d, _, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		v.Err = err.Error()
		return
	}
	t, err := rd.Describe(ctx, ct.Schema, ct.Table)
	if err != nil {
		v.Err = fmt.Sprintf("Tabelle %s nicht lesbar: %v", syncTableKey(ct.Schema, ct.Table), err)
		return
	}
	if len(t.UniqueKeys) == 0 {
		v.Err = "Die Kommentartabelle hat keinen eindeutigen Schlüssel – Werte bitte unten von Hand eintragen."
		return
	}
	st, err := d.SelectRows(t, []string{col}, t.UniqueKeys[0], "", "none", "", "", 0, syncRuleValuesRows)
	if err != nil {
		v.Err = err.Error()
		return
	}
	rows, err := rd.Query(ctx, st)
	if err != nil {
		v.Err = "Werte nicht lesbar: " + err.Error()
		return
	}
	v.Note = fmt.Sprintf("Werte aus den ersten %d Zeilen der Kommentartabelle.", syncRuleValuesRows)
	v.Values = syncDistinctValues(rows, col, chosen)
	if len(v.Values) == 0 {
		v.Note += " Keine Werte gefunden – Werte lassen sich unten von Hand eintragen."
	}
}
