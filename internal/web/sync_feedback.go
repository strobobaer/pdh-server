package web

import (
	"net/http"
	"strings"

	"pdh/internal/modules/extsync"
)

// Schritt „Rückmeldung“ des Abgleich-Profils (0.82.109, Entwurf Teil A): Wer im PDH
// einen verknüpften Vorgang beendet, beendet ihn auch im Fremdsystem (Erledigt,
// Beendet am, Beendet von, „Nur wenn …“); Maßnahmen gehen als Kommentar hinaus.
// Speichern über POST /sync/{id}/feedback-web (sync.edit am Profil, gateRules).

// syncFeedbackOffMsg: Meldung nach dem reinen Ausschalten – das Profil behält seinen
// Zustand (Entscheidung des Anwenders 05.12.2026).
const syncFeedbackOffMsg = "Rückmeldung ausgeschaltet – das Profil läuft unverändert weiter"

// SyncFeedbackView: Daten des Reiters „Rückmeldung“.
type SyncFeedbackView struct {
	FB extsync.Feedback // angezeigte Angaben (gespeichert oder Vorbelegung)
	// Saved: der Schritt ist schon einmal gespeichert (sonst Vorbelegung, wirkt erst
	// nach dem Speichern); Suggested: die Vorbelegung enthält Vorschläge aus Spalten.
	Saved, Suggested bool
	Active           bool   // gespeichert und eingeschaltet
	Off              string // Grund, warum der Schritt gesperrt ist (dann geht nur Ausschalten)
	HasComments      bool   // Kommentartabelle festgelegt (für Maßnahmen nötig)
	NoSource         bool   // Aufbau der Quelle nicht gelesen
	Columns          []syncOption
	Rule             *syncRuleEditView // „Nur wenn …“
}

// syncFeedbackSuggest: Vorbelegung eines nie gespeicherten Schritts – nur Spalten,
// die es in der Quelle gibt (Groß-/Kleinschreibung egal, Name wie in der Datenbank).
func syncFeedbackSuggest(t *extsync.TableInfo, fb *extsync.Feedback) bool {
	if t == nil {
		return false
	}
	found := false
	col := func(name string) (string, *extsync.Column) {
		for i := range t.Columns {
			if strings.EqualFold(t.Columns[i].Name, name) {
				found = true
				return t.Columns[i].Name, &t.Columns[i]
			}
		}
		return "", nil
	}
	if n, c := col("Resolved"); c != nil {
		fb.DoneColumn = n
		if strings.EqualFold(c.Type, "bit") {
			fb.DoneValue, fb.OpenValue = "1", "0"
		}
	}
	fb.EndColumn, _ = col("FaultEnd")
	fb.ByColumn, _ = col("ResolvedBy")
	if n, _ := col("NeedsResolvement"); n != "" {
		fb.Only = extsync.RowRule{Any: []extsync.RuleGroup{{All: []extsync.RuleCond{{Column: n, Op: extsync.RuleTrue}}}}}
	}
	return found
}

// syncFeedbackView baut den Reiter aus dem Profil und dem gelesenen Aufbau der
// Quelle (table nil: nicht gelesen).
func syncFeedbackView(p *extsync.Profile, table *extsync.TableInfo, allowWrite bool) *SyncFeedbackView {
	fv := &SyncFeedbackView{NoSource: table == nil, Active: p.Feedback.Active(),
		HasComments: p.CommentTable != nil && p.CommentTable.Table != "" && !p.CommentTable.ReadOnly}
	if p.Feedback != nil {
		fv.FB, fv.Saved = *p.Feedback.Copy(), true
	} else {
		// Nie gespeichert: Maßnahmen an, Beenden aus – gilt erst nach dem Speichern.
		fv.FB = extsync.Feedback{Actions: true}
		fv.Suggested = syncFeedbackSuggest(table, &fv.FB)
	}
	if !allowWrite {
		fv.Off = "Schreiben ist an der Verbindung nicht erlaubt – die Rückmeldung lässt sich nicht einschalten."
	}
	known := map[string]bool{}
	if table != nil {
		for _, c := range table.Columns {
			fv.Columns = append(fv.Columns, syncOption{Value: c.Name, Label: c.Name})
			known[c.Name] = true
		}
	}
	// Gespeicherte Spalten bleiben wählbar, auch wenn es sie (gerade) nicht gibt.
	for _, c := range []string{fv.FB.DoneColumn, fv.FB.EndColumn, fv.FB.ByColumn} {
		if c == "" || known[c] {
			continue
		}
		lbl := c
		if table != nil {
			lbl += " (fehlt in der Quelle)"
		}
		fv.Columns = append(fv.Columns, syncOption{Value: c, Label: lbl})
		known[c] = true
	}
	ev := &syncRuleEditView{NoSource: table == nil, Single: true, Columns: syncRuleColumns(table, nil)}
	var rules []extsync.TargetRule
	if !fv.FB.Only.Empty() {
		rules = append(rules, extsync.TargetRule{Rule: fv.FB.Only})
	}
	syncRuleCards(ev, rules, table != nil, func(c string) string { return c }, "", 1,
		func(string) string { return "Beenden wird zurückgemeldet" })
	fv.Rule = ev
	return fv
}

// SyncFeedbackWeb: POST /sync/{id}/feedback-web – Schritt „Rückmeldung“ speichern.
// fb_off=1 schaltet eine eingeschaltete Rückmeldung aus (auch ohne „Schreiben
// erlaubt“); die Angaben bleiben dabei stehen. Ausschalten (fb_off oder alle Haken
// heraus) fragt die Fremddatenbank nie – nur Einschalten und Ändern werden geprüft.
func (h *Handler) SyncFeedbackWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	fail := func(msg string) { http.Redirect(w, r, syncBack(p.ID, "feedback", "", msg), http.StatusSeeOther) }
	if r.FormValue("fb_off") == "1" {
		if p.Feedback.Active() {
			f := p.Feedback.Copy()
			f.Close, f.Actions = false, false
			p.Feedback = f
			// Nur ausschalten: Das Profil bleibt in seinem Zustand, offene Rückmeldungen
			// werden verworfen (Store.SaveProfile, Anwender 05.12.2026).
			if err := h.syncStore().SaveProfile(ctx, p, getUser(r).ID); err != nil {
				fail(syncUserMessage(err))
				return
			}
		}
		http.Redirect(w, r, syncBack(p.ID, "feedback", syncFeedbackOffMsg, ""), http.StatusSeeOther)
		return
	}
	if p.SourceTable == "" {
		fail("Bitte zuerst im Schritt Quelle eine Tabelle wählen")
		return
	}
	// Gesperrte Felder sendet der Browser nicht: ohne fb_sent bleibt alles, wie es
	// ist – sonst wäre die Rückmeldung still ausgeschaltet.
	if _, sent := r.Form["fb_sent"]; !sent {
		fail("Nichts gespeichert: die Rückmeldung lässt sich gerade nicht ändern")
		return
	}
	// Alle Haken heraus: ausschalten ohne Fremddatenbank. Die gesendeten Angaben bleiben
	// so stehen, wie sie kamen (sie wirken erst nach dem Einschalten, das prüft).
	if r.FormValue("fb_close") != "1" && r.FormValue("fb_actions") != "1" {
		trim := strings.TrimSpace
		only := syncRuleFromPrefix(r, 1)
		old := p.Feedback
		wasActive := old.Active()
		p.Feedback = &extsync.Feedback{DoneColumn: trim(r.FormValue("fb_done_col")), DoneValue: trim(r.FormValue("fb_done_value")),
			OpenValue: trim(r.FormValue("fb_open_value")), EndColumn: trim(r.FormValue("fb_end_col")), ByColumn: trim(r.FormValue("fb_by_col")),
			Only: only}
		if err := h.syncStore().SaveProfile(ctx, p, getUser(r).ID); err != nil {
			fail(syncUserMessage(err))
			return
		}
		msg := "Rückmeldung gespeichert"
		if wasActive {
			// Nur ausgeschaltet: Zustand bleibt. Mit geänderten Angaben wird es ein Entwurf
			// (auch wenn es schon einer war) – der Text folgt der Änderung, nicht dem Zustand.
			msg = "Rückmeldung ausgeschaltet und Angaben geändert – das Profil ist danach ein Entwurf"
			if extsync.FeedbackOnlyOff(old, p.Feedback) {
				msg = syncFeedbackOffMsg
			}
		}
		http.Redirect(w, r, syncBack(p.ID, "feedback", msg, ""), http.StatusSeeOther)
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
	fix := func(c string) string {
		c = strings.TrimSpace(c)
		if n, ok := extsync.ColumnName(t, c); ok {
			return n
		}
		return c
	}
	only := syncRuleFromPrefix(r, 1)
	for gi := range only.Any {
		for ci := range only.Any[gi].All {
			only.Any[gi].All[ci].Column = fix(only.Any[gi].All[ci].Column)
		}
	}
	p.Feedback = &extsync.Feedback{
		Close:      r.FormValue("fb_close") == "1",
		DoneColumn: fix(r.FormValue("fb_done_col")), DoneValue: strings.TrimSpace(r.FormValue("fb_done_value")),
		OpenValue: strings.TrimSpace(r.FormValue("fb_open_value")),
		EndColumn: fix(r.FormValue("fb_end_col")), ByColumn: fix(r.FormValue("fb_by_col")),
		Only: only, Actions: r.FormValue("fb_actions") == "1",
	}
	maps, err := h.syncStore().ListMaps(ctx, p.ID)
	if err != nil {
		fail("Zuordnungen konnten nicht geladen werden")
		return
	}
	// Volle Prüfung mit Kommentartabelle: Maßnahmen brauchen eine.
	if errs := extsync.CheckFeedback(t, p, maps, syncAllowWrite(cfg)); len(errs) > 0 {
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
	http.Redirect(w, r, syncBack(p.ID, "feedback", "Rückmeldung gespeichert", ""), http.StatusSeeOther)
}
