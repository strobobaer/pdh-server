package extsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Rückmeldung ins Fremdsystem (0.82.109): die Einträge „close“ und „reopen“ der
// Warteliste und das Zurückhalten von Maßnahmen. Was geschrieben wird, entscheiden
// allein PlanClose und PlanReopen; die Regeln des Ausgangs (outbound.go) gelten auch hier.
//
// Beenden, der Reihe nach: Stand „sending“ → eine Änderung an der Fremdzeile → Stand
// „written“ samt Lösungskommentar in der Warteliste (Store.FinishClose). Bricht ein
// Versuch dazwischen ab, erkennt der nächste die Zeile als eigene und holt nur das
// Festhalten nach. Maßgeblich ist immer der Vorgang, wie er jetzt ist: Mehrere Wechsel,
// die vor dem ersten Versuch liegen, führen zu einem Befehl und einem Lösungskommentar.
//
// Geschrieben wird immer bedingt (Dialect.UpdateRowIf): nur, solange die Spalten der
// Rückmeldung noch die gelesenen Werte tragen. Ändert dort jemand die Meldung zwischen Lesen
// und Schreiben, trifft der Befehl keine Zeile; der Stand wird zurückgesetzt und die Zeile
// sofort neu bewertet – wie eine, die im Fremdsystem nachbearbeitet wurde.

// resolvingText steht im Lösungskommentar, wenn der Vorgang keinen Lösungstext hat.
const resolvingText = "Im PDH erledigt"

// feedbackChanged: Die Meldung wurde zweimal hintereinander zwischen Lesen und Schreiben
// geändert; der Eintrag wird später wiederholt.
const feedbackChanged = "Rückmeldung: Die Meldung wurde im Fremdsystem gerade geändert – der nächste Versuch prüft neu"

// feedbackClose meldet das Beenden des Vorgangs an die Fremdzeile.
func (o *Outbound) feedbackClose(ctx context.Context, item OutboxItem, link *Link, p *Profile, f Foreign, d Dialect, kv []string, allowWrite bool) (OutResult, error) {
	if link.RefID == nil {
		return done("")
	}
	if st := link.CloseState; st != nil && st.Phase == closeWritten && st.ItemID == item.ID {
		return done("") // schon festgehalten, nur das Erledigen fehlte
	}
	if p.Feedback == nil || !p.Feedback.Close {
		return o.withoutClose(ctx, item, link, "")
	}
	rec, err := o.feedbackRecord(ctx, link, p)
	if errors.Is(err, ErrNotFound) {
		return done(LinkErrRecordGone)
	}
	if err != nil {
		return OutResult{}, err
	}
	if !rec.Closed || rec.System {
		// Wieder offen: Das Wiederöffnen steht auch in der Warteliste und nimmt zurück,
		// was ein abgebrochener Versuch vielleicht schon geschrieben hat.
		return o.withoutClose(ctx, item, link, "")
	}
	if staleClose(item, rec) {
		return o.staleClose(ctx, item, link, p, f, d, kv)
	}
	if !allowWrite {
		return OutResult{}, ErrWriteNotAllowed
	}
	for try := 0; ; try++ {
		res, again, err := o.closeOnce(ctx, item, link, p, f, d, kv, rec)
		if err != nil || !again {
			return res, err
		}
		if try > 0 {
			return OutResult{}, errors.New(feedbackChanged)
		}
	}
}

// closeOnce ist ein Durchgang des Beendens. again = true: Die Meldung wurde zwischen Lesen
// und Schreiben im Fremdsystem geändert, nichts ist geschrieben und der Stand wie vorher –
// ein neuer Durchgang bewertet die Zeile neu.
func (o *Outbound) closeOnce(ctx context.Context, item OutboxItem, link *Link, p *Profile, f Foreign, d Dialect, kv []string, rec FeedbackRecord) (res OutResult, again bool, err error) {
	t, sel, row, err := o.feedbackRow(ctx, p, f, d, kv)
	if err != nil {
		return OutResult{}, false, err
	}
	if row == nil {
		res, err = o.rowGone(ctx, link, p)
		return res, false, err
	}
	loc, err := p.ForeignLocation(o.loc())
	if err != nil {
		return OutResult{}, false, err
	}
	plan, err := PlanClose(p.Feedback, t, d, row, rec, link.CloseState, loc)
	if err != nil {
		return OutResult{}, false, err
	}
	if plan.Skip != "" {
		res, err = o.closeSkipped(ctx, item, link, rec, plan)
		return res, false, err
	}
	// Vor dem Befehl geladen: Danach soll nichts mehr scheitern, was nicht muss.
	fieldMaps, err := o.Store.ListMaps(ctx, p.ID)
	if err != nil {
		return OutResult{}, false, err
	}
	pdhNow, err := o.pdhValues(ctx, link, p)
	if err != nil {
		return OutResult{}, false, err
	}
	if isOpen(linkRefType(link, p), pdhNow) {
		pdhNow = nil // gerade wieder geöffnet, das steht auch schon in der Warteliste
	}
	// Bewusst der aktuelle Lösungstext, auch beim Wiederanlauf desselben Beendens (plan.Own): Der
	// Lösungskommentar ist noch nicht im Fremdsystem, und für denselben Abschluss gilt der heutige
	// Lösungstext des Vorgangs. Der gespeicherte (st.Comment) ist nur für ein veraltetes Beenden
	// da (staleClose), dessen Vorgang schon weiter ist.
	comment := resolvingComment(p, rec)
	st := CloseState{Values: plan.Text, EndOwn: plan.EndOwn, ItemID: item.ID, Comment: comment}
	var cols []string
	if plan.Own {
		// Set und Text sind leer: FinishClose behält die Werte des ersten Versuchs.
		cols = slices.Collect(maps.Keys(link.CloseState.Values))
	} else {
		cols = slices.Collect(maps.Keys(plan.Set))
		if err := o.storedForms(ctx, p, f, d, t, kv, plan); err != nil {
			return OutResult{}, false, err
		}
		upd, err := d.UpdateRowIf(t, p.KeyColumns, kv, plan.Set, expectedValues(p.Feedback, row))
		if err != nil {
			return OutResult{}, false, err
		}
		res, written, changed, err := o.writeClose(ctx, link, p, f, d, kv, st, upd)
		if err != nil || !written {
			return res, changed, err
		}
		if back, ok := o.readBack(ctx, p.Feedback, f, t, sel); ok {
			row = back
			for _, c := range cols {
				st.Values[c] = foreignText(row[c])
			}
		} else {
			// Nicht zurückgelesen: Es gilt, was die Spalten laut StoredForm ablegen (st.Values).
			row = maps.Clone(row)
			maps.Copy(row, plan.Set)
		}
	}
	return o.finishClose(ctx, link, p, t, d, row, cols, loc, fieldMaps, pdhNow, st, comment)
}

// finishClose hält das Beenden fest, sobald es im Fremdsystem steht (row: die Zeile danach,
// cols: die geschriebenen Spalten).
func (o *Outbound) finishClose(ctx context.Context, link *Link, p *Profile, t *TableInfo, d Dialect, row map[string]any, cols []string, loc *time.Location, fieldMaps []FieldMap, pdhNow map[string]string, st CloseState, comment *CommentPayload) (OutResult, bool, error) {
	// Ab hier steht es im Fremdsystem: Ein Halt des PDH soll das Festhalten nicht treffen.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commentInsertTimeout)
	defer cancel()
	seen, written := agreedValues(writtenBack(t, d, fieldMaps, Fields(linkRefType(link, p)), row, cols, loc, p.Defaults), pdhNow)
	if err := o.Store.FinishClose(fctx, link.ID, st, seen, written, comment); err != nil {
		return OutResult{}, false, err
	}
	return OutResult{Done: true, Written: len(cols)}, false, nil
}

// staleClose: Der Eintrag gehört zu einem früheren Abschluss – der Vorgang wurde inzwischen
// wieder geöffnet und neu beendet, das spätere Beenden steht selbst in der Warteliste. Er
// schreibt nichts Neues. Hing sein eigener Versuch („sending“), wird nur nachgesehen: Steht die
// Zeile dort wie geschrieben, wird das Beenden mit dem Lösungskommentar DIESES Abschlusses
// festgehalten, sonst der Stand vergessen. Seine zurückgehaltenen Maßnahmen gehen an das
// spätere Beenden über (supersedeClose), ohne ein solches als gewöhnliche Kommentare.
func (o *Outbound) staleClose(ctx context.Context, item OutboxItem, link *Link, p *Profile, f Foreign, d Dialect, kv []string) (OutResult, error) {
	if st := link.CloseState; st != nil && st.Phase == closeSending && st.ItemID == item.ID {
		t, _, row, err := o.feedbackRow(ctx, p, f, d, kv)
		if err != nil {
			return OutResult{}, err
		}
		if row == nil {
			return o.rowGone(ctx, link, p)
		}
		if ownRow(t, row, st) {
			loc, err := p.ForeignLocation(o.loc())
			if err != nil {
				return OutResult{}, err
			}
			fieldMaps, err := o.Store.ListMaps(ctx, p.ID)
			if err != nil {
				return OutResult{}, err
			}
			pdhNow, err := o.pdhValues(ctx, link, p)
			if err != nil {
				return OutResult{}, err
			}
			cols := slices.Collect(maps.Keys(st.Values))
			res, _, err := o.finishClose(ctx, link, p, t, d, row, cols, loc, fieldMaps, pdhNow, CloseState{ItemID: item.ID}, st.Comment)
			return res, err
		}
		if err := o.Store.ClearClose(ctx, link.ID); err != nil {
			return OutResult{}, err
		}
	}
	ok, err := o.Store.supersedeClose(ctx, item.ID)
	if err != nil {
		return OutResult{}, err
	}
	if !ok {
		return o.withoutClose(ctx, item, link, "")
	}
	return done("")
}

// staleClose sagt, ob der Eintrag einen anderen Abschluss meldet als den jetzigen: Der
// Auslöser legt in payload.closed_seen_at ab, wann der Vorgang dafür erledigt wurde. Ohne
// Angabe gilt der Eintrag.
func staleClose(item OutboxItem, rec FeedbackRecord) bool {
	var pl struct {
		ClosedSeenAt *time.Time `json:"closed_seen_at"`
	}
	if json.Unmarshal(item.Payload, &pl) != nil || pl.ClosedSeenAt == nil {
		return false
	}
	return !pl.ClosedSeenAt.Equal(rec.Seen)
}

// expectedValues: die gelesenen Werte der Spalten der Rückmeldung, für das bedingte Schreiben.
func expectedValues(fb *Feedback, row map[string]any) map[string]any {
	out := map[string]any{}
	for _, c := range fb.Columns() {
		out[c] = row[c]
	}
	return out
}

// storedForms setzt in plan.Text die Werte der Textspalten so, wie die Fremdspalte sie
// ablegt (Dialect.StoredForm): Eine Spalte ohne Unicode verändert etwa einen Namen. Daran
// erkennt der nächste Versuch die Zeile als eigene, auch wenn nach einem Abbruch das
// Zurücklesen fehlt. Ist die Zeile verschwunden, bleibt alles (das Schreiben merkt es).
func (o *Outbound) storedForms(ctx context.Context, p *Profile, f Foreign, d Dialect, t *TableInfo, kv []string, plan ClosePlan) error {
	vals := map[string]any{}
	for col, v := range plan.Set {
		c, ok := findColumn(t, col)
		if _, text := v.(string); ok && text && isTextColumn(c) && !isLongText(c) {
			vals[col] = v
		}
	}
	if len(vals) == 0 {
		return nil
	}
	st, err := d.StoredForm(t, p.KeyColumns, kv, vals)
	if err != nil {
		return err
	}
	rows, err := f.Query(ctx, st)
	if err != nil {
		return fmt.Errorf("Fremddatenbank lesen: %w", err)
	}
	if len(rows) > 0 {
		for col := range vals {
			plan.Text[col] = foreignText(rows[0][col])
		}
	}
	return nil
}

// isLongText: text und ntext lassen sich nicht vergleichen.
func isLongText(c *Column) bool {
	return strings.EqualFold(c.Type, "text") || strings.EqualFold(c.Type, "ntext")
}

// writeClose merkt den Stand „sending“ und führt die bedingte Änderung upd aus. written =
// false ohne Fehler: res ist das Ergebnis des Eintrags (die Zeile ist verschwunden oder der
// Eintrag schon festgehalten), oder changed = true – die Zeile wurde inzwischen geändert, der
// Stand vor BeginClose ist wiederhergestellt.
func (o *Outbound) writeClose(ctx context.Context, link *Link, p *Profile, f Foreign, d Dialect, kv []string, st CloseState, upd Stmt) (res OutResult, written, changed bool, err error) {
	if err := ctx.Err(); err != nil {
		return OutResult{}, false, false, err // abgebrochen: nichts gemerkt, nichts gesendet
	}
	began, err := o.Store.BeginClose(ctx, link.ID, st)
	if err != nil {
		return OutResult{}, false, false, err
	}
	if !began {
		return OutResult{Done: true}, false, false, nil
	}
	n, err := execFeedback(ctx, f, upd)
	if err != nil && uncertainExec(err) {
		// Vielleicht geschrieben: „sending“ bleibt, der nächste Versuch sieht nach.
		return OutResult{}, false, false, fmt.Errorf("Fremddatenbank schreiben: %w", err)
	}
	if err != nil {
		// Sicher nichts geschrieben: Sonst hielte der nächste Versuch fremde Werte für eigene.
		if cerr := o.Store.ResetClose(context.WithoutCancel(ctx), link.ID, st.ItemID, link.CloseState); cerr != nil {
			return OutResult{}, false, false, fmt.Errorf("Fremddatenbank schreiben: %w (Stand nicht zurückgesetzt: %v)", err, cerr)
		}
		return OutResult{}, false, false, fmt.Errorf("Fremddatenbank schreiben: %w", err)
	}
	if n == 0 {
		// Nichts geschrieben: verschwunden oder inzwischen geändert.
		if err := o.Store.ResetClose(context.WithoutCancel(ctx), link.ID, st.ItemID, link.CloseState); err != nil {
			return OutResult{}, false, false, err
		}
		gone, err := o.rowMissing(ctx, p, f, d, kv)
		if err != nil || !gone {
			return OutResult{}, false, err == nil, err
		}
		res, err = o.rowGone(ctx, link, p)
		return res, false, false, err
	}
	if err := o.hook("written"); err != nil {
		return OutResult{}, false, false, err
	}
	return OutResult{}, true, false, nil
}

// rowMissing liest nach einem Befehl ohne getroffene Zeile, ob es die Fremdzeile noch gibt.
func (o *Outbound) rowMissing(ctx context.Context, p *Profile, f Foreign, d Dialect, kv []string) (bool, error) {
	_, _, row, err := o.feedbackRow(ctx, p, f, d, kv)
	return err == nil && row == nil, err
}

// closeSkipped: An der Fremdzeile ist nichts zu tun (Bedingung trifft nicht zu oder dort
// schon beendet), es gibt keinen Lösungskommentar.
func (o *Outbound) closeSkipped(ctx context.Context, item OutboxItem, link *Link, rec FeedbackRecord, plan ClosePlan) (OutResult, error) {
	st := link.CloseState
	switch {
	case st != nil && st.Phase != closeWritten:
		// Der abgebrochene Versuch kam nicht an, oder dort steht inzwischen anderes.
		if err := o.Store.ClearClose(ctx, link.ID); err != nil {
			return OutResult{}, err
		}
	case st != nil && plan.Skip == "already":
		// Von uns beendet, im PDH wieder geöffnet und erneut beendet, ehe das Wiederöffnen
		// hinausging. Stand derselbe Text schon im Lösungskommentar, fehlen dort nur
		// zurückgehaltene Maßnahmen mit anderem Text.
		last, err := o.Store.lastResolving(ctx, link.ID)
		if err != nil {
			return OutResult{}, err
		}
		if last != "" && last == *resolvingPayload(rec).Text {
			return o.withoutClose(ctx, item, link, last)
		}
	}
	return o.withoutClose(ctx, item, link, "")
}

// withoutClose erledigt ein Beenden ohne neuen Lösungskommentar. Zurückgehaltene Maßnahmen
// gehen dann als gewöhnliche Kommentare hinaus, außer sie stecken in dem schon gesendeten
// Lösungstext resolving ("" = keiner).
func (o *Outbound) withoutClose(ctx context.Context, item OutboxItem, link *Link, resolving string) (OutResult, error) {
	if err := o.Store.releaseActions(ctx, o.Store.db, link.ID, item.ID, resolving); err != nil {
		return OutResult{}, err
	}
	return done("")
}

// feedbackReopen nimmt zurück, was das Beenden in die Fremdzeile geschrieben hat.
func (o *Outbound) feedbackReopen(ctx context.Context, item OutboxItem, link *Link, p *Profile, f Foreign, d Dialect, kv []string, allowWrite bool) (OutResult, error) {
	if link.RefID == nil || link.CloseState == nil || p.Feedback == nil || !p.Feedback.Close {
		return done("") // nie zurückgemeldet oder ausgeschaltet
	}
	rec, err := o.feedbackRecord(ctx, link, p)
	if errors.Is(err, ErrNotFound) {
		return done(LinkErrRecordGone)
	}
	if err != nil {
		return OutResult{}, err
	}
	if rec.Closed {
		return done("") // der spätere Eintrag „close“ stellt den Stand her
	}
	if !allowWrite {
		return OutResult{}, ErrWriteNotAllowed
	}
	for try := 0; ; try++ {
		res, again, err := o.reopenOnce(ctx, link, p, f, d, kv)
		if err != nil || !again {
			return res, err
		}
		if try > 0 {
			return OutResult{}, errors.New(feedbackChanged)
		}
	}
}

// reopenOnce ist ein Durchgang des Wiederöffnens; again wie bei closeOnce.
func (o *Outbound) reopenOnce(ctx context.Context, link *Link, p *Profile, f Foreign, d Dialect, kv []string) (res OutResult, again bool, err error) {
	t, _, row, err := o.feedbackRow(ctx, p, f, d, kv)
	if err != nil {
		return OutResult{}, false, err
	}
	if row == nil {
		res, err = o.rowGone(ctx, link, p)
		return res, false, err
	}
	set, err := PlanReopen(p.Feedback, t, d, row, link.CloseState)
	if err != nil {
		return OutResult{}, false, err
	}
	// Vor dem Befehl geladen: Danach soll nichts mehr scheitern, was nicht muss.
	loc, err := p.ForeignLocation(o.loc())
	if err != nil {
		return OutResult{}, false, err
	}
	fieldMaps, err := o.Store.ListMaps(ctx, p.ID)
	if err != nil {
		return OutResult{}, false, err
	}
	pdhNow, err := o.pdhValues(ctx, link, p)
	if err != nil {
		return OutResult{}, false, err
	}
	if len(set) > 0 {
		upd, err := d.UpdateRowIf(t, p.KeyColumns, kv, set, expectedValues(p.Feedback, row))
		if err != nil {
			return OutResult{}, false, err
		}
		if err := ctx.Err(); err != nil {
			return OutResult{}, false, err
		}
		n, err := execFeedback(ctx, f, upd)
		if err != nil {
			return OutResult{}, false, fmt.Errorf("Fremddatenbank schreiben: %w", err)
		}
		if n == 0 {
			// Verschwunden oder inzwischen geändert: dann neu bewerten.
			gone, err := o.rowMissing(ctx, p, f, d, kv)
			if err != nil || !gone {
				return OutResult{}, err == nil, err
			}
			res, err = o.rowGone(ctx, link, p)
			return res, false, err
		}
		// Bricht es hier ab, findet der nächste Versuch die Zeile schon offen und räumt nur auf.
		if err := o.hook("written"); err != nil {
			return OutResult{}, false, err
		}
	}
	row = maps.Clone(row)
	maps.Copy(row, set)
	cols := slices.Collect(maps.Keys(link.CloseState.Values))
	vals := writtenBack(t, d, fieldMaps, Fields(linkRefType(link, p)), row, cols, loc, p.Defaults)
	fields := slices.Collect(maps.Keys(vals))
	// Steht die Meldung dort weiter als beendet (jemand hat weitergearbeitet), gilt, was der
	// letzte Lauf gesehen hat.
	maps.DeleteFunc(vals, func(k, v string) bool { return k == "closed_at" && v != "" || k == "status" && isFinalStatus(v) })
	seen, written := agreedValues(vals, pdhNow)
	maps.DeleteFunc(written, func(k, v string) bool { return v == seen[k] })
	if err := o.Store.FinishReopen(context.WithoutCancel(ctx), link.ID, fields, seen, written); err != nil {
		return OutResult{}, false, err
	}
	return OutResult{Done: true, Written: len(set)}, false, nil
}

// pdhValues liest den Vorgang der Verknüpfung, wie ihn der hereinkommende Lauf sieht.
func (o *Outbound) pdhValues(ctx context.Context, link *Link, p *Profile) (map[string]string, error) {
	kind := linkRefType(link, p)
	t := o.Targets[kind]
	if t == nil {
		return nil, fmt.Errorf("Ziel %q ist nicht eingerichtet", kind)
	}
	return t.Read(ctx, *link.RefID)
}

// foldAction sagt, ob die Maßnahme text nicht hinausgeht, weil ein Lösungskommentar sie
// enthält: einer, der nach ihr entstanden ist, oder der des wartenden Beendens (der
// Assistent speichert beides mit demselben Text) – das merkt es am Eintrag.
func (o *Outbound) foldAction(ctx context.Context, item OutboxItem, link *Link, p *Profile, text string) (bool, error) {
	if sent, err := o.Store.actionSent(ctx, item.ID, text); err != nil || sent {
		return sent, err
	}
	if link.RefID == nil || !p.Feedback.Close {
		return false, nil
	}
	rec, err := o.feedbackRecord(ctx, link, p)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !rec.Closed || rec.System {
		return false, nil
	}
	prev, err := o.Store.lastResolving(ctx, link.ID)
	if err != nil || !foldsIntoClose(text, rec.Resolution, prev) {
		return false, err
	}
	return o.Store.foldAction(ctx, item.ID)
}

// feedbackRecord liest den Vorgang der Verknüpfung. Besteht der Vermerk einer Rüstzeit
// oder eines Stillstands nur aus Titel und Beschreibung der Meldung, hat niemand eine
// Lösung eingetragen: Er ginge sonst als „Lösung“ an die Meldung zurück.
func (o *Outbound) feedbackRecord(ctx context.Context, link *Link, p *Profile) (FeedbackRecord, error) {
	kind := linkRefType(link, p)
	rec, err := o.Store.FeedbackRecord(ctx, kind, *link.RefID, o.SystemUser)
	if err == nil && isTimeKind(kind) && rec.Resolution == composeNote(link.SeenValues["title"], link.SeenValues["description"]) {
		rec.Resolution = ""
	}
	return rec, err
}

// feedbackRow liest Aufbau und Fremdzeile mit allen Spalten der Rückmeldung (row nil =
// verschwunden). sel ist der Lesebefehl, für das Zurücklesen.
func (o *Outbound) feedbackRow(ctx context.Context, p *Profile, f Foreign, d Dialect, kv []string) (t *TableInfo, sel Stmt, row map[string]any, err error) {
	if t, err = f.Describe(ctx, p.SourceSchema, p.SourceTable); err != nil {
		return nil, Stmt{}, nil, fmt.Errorf("Aufbau der Tabelle %s.%s lesen: %w", p.SourceSchema, p.SourceTable, err)
	}
	if sel, err = d.SelectOne(t, p.Feedback.Columns(), p.KeyColumns, kv); err != nil {
		return nil, Stmt{}, nil, err
	}
	rows, err := f.Query(ctx, sel)
	if err != nil {
		return nil, Stmt{}, nil, fmt.Errorf("Fremddatenbank lesen: %w", err)
	}
	if len(rows) == 0 {
		return t, sel, nil, nil
	}
	return t, sel, rows[0], nil
}

// execFeedback führt eine Änderung ohne den Abbruch des Aufrufers aus (eigene
// Zeitgrenze, wie das Einfügen eines Kommentars).
func execFeedback(ctx context.Context, f Foreign, st Stmt) (int64, error) {
	ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commentInsertTimeout)
	defer cancel()
	return f.Exec(ectx, st)
}

// readBack liest die Zeile nach dem Schreiben noch einmal, so wie das Fremdsystem sie
// abgelegt hat. ok = false: Das Lesen gelang nicht, oder „Erledigt“ ist nicht mehr unser Wert
// (dort hat schon jemand weitergearbeitet, seine Angaben sind keine eigenen) – dann gilt, was
// die Spalten laut StoredForm ablegen. Das Beenden ist geschehen und soll daran nicht scheitern.
func (o *Outbound) readBack(ctx context.Context, fb *Feedback, f Foreign, t *TableInfo, sel Stmt) (map[string]any, bool) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commentInsertTimeout)
	defer cancel()
	if rows, err := f.Query(rctx, sel); err == nil && len(rows) > 0 {
		c, ok := findColumn(t, fb.DoneColumn)
		if !ok || cellIs(c, rows[0][fb.DoneColumn], fb.DoneValue) {
			return rows[0], true
		}
	}
	return nil, false
}

// writtenBack: Status und „Beendet am“ (closeFields), soweit sie aus den geschriebenen
// Spalten cols hereinkommen, in der Form, in der der nächste Lauf sie liest. So erkennt er
// sie als selbst geschrieben. Nur diese beiden sind zwischen PDH und Fremdsystem schon
// einig: Speist dieselbe Spalte ein weiteres Feld (z. B. „Stillstand Ende“ der Störung),
// muss der nächste Lauf es noch übernehmen.
func writtenBack(t *TableInfo, d Dialect, fieldMaps []FieldMap, fields []PDHField, row map[string]any, cols []string, loc *time.Location, defaults map[string]string) map[string]string {
	var in []FieldMap
	for _, m := range fieldMaps {
		if (m.Direction == DirIn || m.Direction == DirBoth) && m.FixedValue == nil &&
			slices.Contains(closeFields, m.PDHField) && slices.Contains(cols, m.ForeignColumn) {
			in = append(in, m)
		}
	}
	vals, _ := foreignPDH(in, fields, row, wallColumns(t, d, in, fields), loc, defaults)
	out := map[string]string{}
	for _, m := range in {
		if v, ok := vals[m.PDHField]; ok {
			out[m.PDHField] = v
		}
	}
	return out
}

// resolvingComment ist der Lösungskommentar für die Warteliste (nil ohne Kommentartabelle).
func resolvingComment(p *Profile, rec FeedbackRecord) *CommentPayload {
	if ct := p.EffectiveCommentTable(); ct == nil || ct.Table == "" || ct.FKColumn == "" || ct.TextColumn == "" {
		return nil
	}
	return resolvingPayload(rec)
}

func resolvingPayload(rec FeedbackRecord) *CommentPayload {
	text := strings.TrimSpace(rec.Resolution)
	if text == "" {
		text = resolvingText
	}
	at := rec.ClosedAt.UTC().Format(time.RFC3339Nano)
	c := &CommentPayload{Text: &text, CreatedAt: &at, Author: rec.Actor.Name, Resolving: true}
	if rec.Actor.UserID != "" {
		c.UserID = &rec.Actor.UserID
	}
	return c
}
