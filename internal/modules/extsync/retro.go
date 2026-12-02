package extsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pdh/internal/core/recmove"

	"github.com/jackc/pgx/v5"
)

// „Auf alle bisherigen Importe anwenden“ (Entwurf Abschnitt 3, Festlegungen 7,
// 12, 13): alle Zeilen der Quelle werden neu gelesen – ohne Überspringen
// unveränderter Zeilen –, verknüpfte Vorgänge einer anderen Zielart werden per
// recmove.Convert umgewandelt, danach wird die Zeile wie in einem normalen Lauf
// abgeglichen. Alles still: jede schreibende Transaktion setzt pdh.sync_silent
// und pdh.sync_origin (WithSilent), keine Hinweise, nichts geht ins
// Fremdsystem. Neue (noch nicht verknüpfte) Zeilen legt erst der normale Lauf
// an; neue Kommentare übernimmt weiter der normale Lauf. Schon übernommene
// Kommentare ordnet Retro nach den Kommentar-Regeln neu ein (retroComments).

// DirRetro ist die Richtung des Protokolleintrags (sync_runs.direction, Migration 242).
const DirRetro = "umstellen"

// RetroSummaryField: Feld des Protokolleintrags mit der Zusammenfassung des
// rückwirkenden Anwendens (in sync_runs.errors, kein Fehler).
const RetroSummaryField = "retro_summary"

// RetroBlockedField: Feld der Einträge gesperrter Zeilen im Protokoll.
const RetroBlockedField = "retro_blocked"

// ErrRetroIncomplete: die Vorschau hat die Quelle nicht bis zum Ende gelesen
// (Zeitgrenze, Abbruch) – sie gibt „Jetzt anwenden“ nicht frei.
var ErrRetroIncomplete = errors.New("Vorschau nicht vollständig – bitte erneut starten")

type silentKey struct{}

// WithSilent markiert den Kontext als still: jede schreibende Transaktion der
// Ziele setzt pdh.sync_silent = '1' (keine Einträge in record_change_queue) und
// schließt ohne QuickResolve ab (kein Ereignis).
func WithSilent(ctx context.Context) context.Context {
	return context.WithValue(ctx, silentKey{}, true)
}

// IsSilent sagt, ob der Kontext still ist (WithSilent).
func IsSilent(ctx context.Context) bool {
	v, _ := ctx.Value(silentKey{}).(bool)
	return v
}

// RetroBlocked ist eine Zeile, die nicht umgestellt werden konnte (sie bleibt,
// was sie ist, und wird mit der bisherigen Art abgeglichen).
type RetroBlocked struct {
	ForeignKey, Kind, Reason string
}

// RetroSummary: Ergebnis des rückwirkenden Anwendens. To zählt je neuer Art die
// umgestellten Vorgänge, Kept die, deren Art bleibt; Closed/Reopened die, die
// ein „Beendet am“ bekommen bzw. verlieren; Reassigned die mit neuer
// Zuständigkeit; NotInSource verknüpfte Vorgänge, deren Zeile die Quelle nicht
// mehr liefert (unverändert).
type RetroSummary struct {
	To                                              map[string]int
	Kept, Closed, Reopened, Reassigned, NotInSource int
	// CommentsMoved: schon übernommene Kommentare, die nach den Kommentar-Regeln
	// jetzt anderswohin gehören (Kommentar, Maßnahme, Ursache) und verschoben werden.
	CommentsMoved int
	// Blocked: gesperrte Zeilen, höchstens MaxRetroBlocked; BlockedMore zählt
	// die übrigen (Karte und Protokoll nennen sie als „… und N weitere“).
	Blocked     []RetroBlocked
	BlockedMore int
}

// MaxRetroBlocked: so viele gesperrte Zeilen stehen einzeln in Karte und Protokoll.
const MaxRetroBlocked = 200

// BlockedTotal: Zahl aller gesperrten Zeilen.
func (s *RetroSummary) BlockedTotal() int { return len(s.Blocked) + s.BlockedMore }

// Converted: Zahl aller umgestellten Vorgänge.
func (s *RetroSummary) Converted() int {
	n := 0
	for _, v := range s.To {
		n += v
	}
	return n
}

// TargetKindPlural: Bezeichnung einer Zielart in der Mehrzahl.
func TargetKindPlural(kind string) string {
	switch kind {
	case RefFault:
		return "Störmeldungen"
	case RefTicket:
		return "Tickets"
	case RefSetup:
		return "Rüstzeiten"
	case RefClean:
		return "Ordnung & Sauberkeit"
	case RefDowntime:
		return "Stillstände"
	}
	return kind
}

// Text: Zusammenfassung in Worten (für das Protokoll des Profils).
func (s *RetroSummary) Text() string {
	var to []string
	for _, k := range TargetKinds {
		if n := s.To[k]; n > 0 {
			to = append(to, fmt.Sprintf("%d zu %s", n, TargetKindPlural(k)))
		}
	}
	var parts []string
	if len(to) > 0 {
		parts = append(parts, "umgestellt: "+strings.Join(to, ", "))
	}
	parts = append(parts, fmt.Sprintf("%d bleiben", s.Kept))
	if s.Closed > 0 {
		parts = append(parts, fmt.Sprintf("%d bekommen ein Beendigungsdatum", s.Closed))
	}
	if s.Reopened > 0 {
		parts = append(parts, fmt.Sprintf("%d wieder geöffnet", s.Reopened))
	}
	if s.Reassigned > 0 {
		parts = append(parts, fmt.Sprintf("%d bekommen eine neue Zuständigkeit", s.Reassigned))
	}
	if s.NotInSource > 0 {
		parts = append(parts, fmt.Sprintf("%d nicht mehr in der Quelle – unverändert", s.NotInSource))
	}
	if s.CommentsMoved > 0 {
		parts = append(parts, fmt.Sprintf("%d Kommentare neu eingeordnet", s.CommentsMoved))
	}
	if n := s.BlockedTotal(); n > 0 {
		parts = append(parts, fmt.Sprintf("%d nicht umgestellt", n))
	}
	return strings.Join(parts, "; ")
}

// retroState: Zustand des rückwirkenden Anwendens im Lauf.
type retroState struct {
	// assignNone: weder eine Kategorie noch ein Listeneintrag trägt eine
	// Zuständigkeit – retroAssign entfällt (einmal je Lauf bestimmt).
	assignNone *bool
	sum        *RetroSummary
	visited    map[string]bool // Kennungen der bearbeiteten Verknüpfungen
	// kindOf: Zielart je Verknüpfung nach dem Umstellen – in der Vorschau wird
	// nichts umgestellt, die Kommentare zählen trotzdem nach der neuen Art.
	kindOf   map[string]string
	done     int
	total    int
	progress func(done, total int)
}

func (s *retroState) tick() {
	s.done++
	if s.done > s.total {
		s.total = s.done
	}
	if s.progress != nil {
		s.progress(s.done, s.total)
	}
}

func (s *retroState) block(fk, kind, reason string) {
	if len(s.sum.Blocked) >= MaxRetroBlocked {
		s.sum.BlockedMore++
		return
	}
	s.sum.Blocked = append(s.sum.Blocked, RetroBlocked{ForeignKey: fk, Kind: kind, Reason: reason})
}

// Retro wendet die Einrichtung des Profils auf alle bisherigen Importe an.
// dry = Vorschau: liest, schreibt nichts (Umwandlungen laufen in einer
// Transaktion, die zurückgerollt wird) und liefert dieselben Zähler aus
// demselben Code. Sonst hält Retro wie Run die Sperre des Profils (läuft es
// schon: SkippedBusy, nichts geschieht) und schreibt einen Protokolleintrag
// (Richtung DirRetro). progress (darf nil sein) meldet bearbeitete und alle
// verknüpften Zeilen. Fortschrittsmarke und Zeitplan des Profils bleiben.
func (in *Inbound) Retro(ctx context.Context, p *Profile, maps []FieldMap, f Foreign, d Dialect, dry bool, progress func(done, total int)) (run *Run, err error) {
	return in.retro(ctx, p, maps, nil, f, d, dry, progress)
}

// RetroWithLookups wie Retro, aber mit den schon geladenen Nachschlagetabellen:
// Profil, Zuordnungen und Nachschlagetabellen sind genau der Stand, dessen
// Fingerabdruck der Aufrufer geprüft hat – der Lauf lädt sie nicht neu.
func (in *Inbound) RetroWithLookups(ctx context.Context, p *Profile, maps []FieldMap, lookups []Lookup, f Foreign, d Dialect, dry bool, progress func(done, total int)) (*Run, error) {
	if lookups == nil {
		lookups = []Lookup{}
	}
	return in.retro(ctx, p, maps, lookups, f, d, dry, progress)
}

// retro: lookups == nil lädt die Nachschlagetabellen im Lauf.
func (in *Inbound) retro(ctx context.Context, p *Profile, maps []FieldMap, lookups []Lookup, f Foreign, d Dialect, dry bool, progress func(done, total int)) (run *Run, err error) {
	if p == nil {
		return nil, errors.New("abgleich: profil fehlt")
	}
	if in.SystemUser == "" {
		return nil, errors.New("Systembenutzer fehlt")
	}
	ctx = WithSilent(ctx)
	sum := &RetroSummary{To: map[string]int{}}
	run = &Run{ProfileID: p.ID, Direction: DirRetro, StartedAt: time.Now(), Retro: sum}
	if !dry {
		release, why, lerr := in.profileLock(ctx, p.ID)
		if lerr != nil {
			return run, lerr
		}
		if why != "" {
			run.SkippedReason = why
			now := time.Now()
			run.FinishedAt = &now
			return run, nil
		}
		defer release()
		if in.afterLock != nil {
			in.afterLock()
		}
		id, serr := in.Store.StartRun(ctx, p.ID, DirRetro)
		if serr != nil {
			return run, serr
		}
		run.ID = id
	}
	r := &inboundRun{in: in, p: p, maps: maps, d: d, opt: RunOptions{Dry: dry}, run: run, done: map[string]bool{},
		now: time.Now(), loc: in.Location,
		retro: &retroState{sum: sum, visited: map[string]bool{}, kindOf: map[string]string{}, progress: progress}}
	if lookups != nil {
		r.lookups, r.lookupsSet = lookups, true
	}
	if in.Now != nil {
		r.now = in.Now()
	}
	if r.loc == nil {
		r.loc = time.Local
	}
	r.cutoff = DayStart(r.now, r.loc)
	if p.NotifyFrom != nil {
		r.cutoff = *p.NotifyFrom
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("abgleich: interner Fehler beim rückwirkenden Anwenden: %v", rec)
		}
		if err != nil && run.SkippedReason == "" {
			run.SkippedReason = err.Error()
		}
		now := time.Now()
		run.FinishedAt = &now
		run.Cursor = p.Cursor
		if run.ID != "" {
			for _, b := range sum.Blocked {
				msg := b.Reason
				if !strings.Contains(msg, "umgestellt") {
					msg = "nicht in " + TargetKindLabel(b.Kind) + " umgestellt: " + msg
				}
				run.Errors = append(run.Errors, RunError{ForeignKey: b.ForeignKey, Field: RetroBlockedField, Message: msg})
			}
			if sum.BlockedMore > 0 {
				run.Errors = append(run.Errors, RunError{Field: RetroBlockedField, Message: fmt.Sprintf("… und %d weitere nicht umgestellt", sum.BlockedMore)})
			}
			run.Errors = append(run.Errors, RunError{Field: RetroSummaryField, Message: sum.Text()})
			if ferr := in.Store.FinishRun(context.WithoutCancel(ctx), run); ferr != nil && err == nil {
				err = ferr
			}
		}
	}()
	linked, err := in.Store.LinkedIDs(ctx, p.ID)
	if err != nil {
		return run, err
	}
	r.retro.total = len(linked)
	if progress != nil {
		progress(0, len(linked))
	}
	if err = r.exec(ctx, f); err != nil {
		return run, err
	}
	// Eine abgebrochene Vorschau (Zeitgrenze, Abbruch) hat nicht alle Zeilen
	// gesehen: „nicht mehr in der Quelle“ wäre zu hoch, „Jetzt anwenden“ darf es
	// darauf nicht geben.
	if dry && (run.CountTruncated || ctx.Err() != nil) {
		err = ErrRetroIncomplete
		return run, err
	}
	if err = stopped(ctx); err != nil {
		return run, err
	}
	for _, id := range linked {
		if !r.retro.visited[id] {
			sum.NotInSource++
		}
	}
	if progress != nil {
		progress(r.retro.total, r.retro.total)
	}
	return run, nil
}

// retroRow bearbeitet eine Zeile beim rückwirkenden Anwenden: nie
// übersprungen; ergibt die Einrichtung eine andere Zielart als die der
// Verknüpfung, wird umgewandelt (gesperrt: bleibt und steht im Ergebnis), dann
// abgeglichen. Was „Beendet am“ bewirkt, wird vor jedem Schreiben aus dem
// gelesenen Stand bestimmt – in Vorschau und Ausführung gleich.
func (r *inboundRun) retroRow(ctx context.Context, row map[string]any, c candidate, link *Link, pos int) error {
	r.setState(pos, rowOK) // die Fortschrittsmarke wird hier nicht gespeichert
	rs := r.retro
	if link == nil || link.RefID == nil || rs.visited[link.ID] {
		return nil // neu oder nur reserviert: legt der normale Lauf an
	}
	rs.visited[link.ID] = true
	defer rs.tick()
	have, want := linkRefType(link, r.p), c.target
	id := *link.RefID
	kind := have
	if want != have {
		if r.kindReady(want) {
			kind = want
		} else {
			rs.block(c.fk, want, "Für "+TargetKindLabel(want)+" ist auf diesem Server kein Ziel eingerichtet")
		}
	}
	// Stand vor dem rückwirkenden Anwenden (alte Art).
	var before map[string]string
	if t := r.in.Targets[have]; t != nil {
		var err error
		before, err = t.Read(ctx, id)
		switch {
		case errors.Is(err, ErrNotFound):
			before, kind = nil, have // Datensatz entfernt: wie im normalen Lauf melden
		case err != nil:
			return err
		}
	}
	cw := c
	cw.target, cw.kept = kind, false
	if kind != have && !r.kindReady(have) && before == nil {
		// Alte Art hier nicht lesbar: ohne gelesenen Stand nicht umstellen.
		rs.block(c.fk, kind, "Die bisherige Art "+TargetKindLabel(have)+" kann der Abgleich hier nicht lesen")
		cw.target, kind = have, have
	}
	converted := false
	if kind != have {
		r.prepare(ctx, &cw, row)
		if len(cw.errs) > 0 {
			rs.block(c.fk, kind, joinErrs(cw.errs))
		} else {
			// Zuständigkeit in derselben Transaktion wie das Umwandeln: in der
			// Vorschau zählt sie mit, ohne dass etwas bleibt.
			var reassigned bool
			res, cerr := r.convert(ctx, have, id, kind, r.retroNeed(cw), func(tx pgx.Tx, newID string) error {
				var err error
				reassigned, err = r.retroAssign(ctx, tx, kind, newID, cw)
				return err
			})
			switch {
			case cerr != nil:
				rs.block(c.fk, kind, "Umstellen fehlgeschlagen: "+cerr.Error())
			case res.Blocked != "":
				rs.block(c.fk, kind, res.Blocked)
			default:
				converted = true
				rs.sum.To[kind]++
				if reassigned {
					rs.sum.Reassigned++
				}
			}
		}
		if !converted {
			cw = c
			cw.target, cw.kept = have, false
		}
	} else if want == have {
		rs.sum.Kept++
	}
	rs.kindOf[link.ID] = cw.target
	if !r.kindReady(cw.target) {
		return r.kindNotReady(ctx, cw, link, pos, true)
	}
	if !converted {
		r.prepare(ctx, &cw, row)
		if before != nil {
			// Leere Zuständigkeit nachfüllen (Festlegung 10), vor dem Abgleich der
			// Zeile: der Auslöser an record_categories findet sie dann gefüllt.
			reassigned, err := r.retroAssign(ctx, nil, cw.target, id, cw)
			if err != nil {
				return err
			}
			if reassigned {
				rs.sum.Reassigned++
			}
		}
	}
	if before != nil {
		closed, reopened := r.retroClosing(cw, link, before)
		if closed {
			rs.sum.Closed++
		}
		if reopened {
			rs.sum.Reopened++
		}
	}
	switch {
	case converted && r.opt.Dry:
		r.run.Changed++
		return nil
	case converted:
		nl, err := r.in.Store.LinkByID(ctx, link.ID)
		if err != nil {
			return err
		}
		n0 := r.run.Changed
		if err := r.processChanged(ctx, cw, nl); err != nil {
			return err
		}
		if r.run.Changed == n0 {
			r.run.Changed++ // umgestellt zählt als geändert
		}
		return nil
	case r.opt.Dry:
		return r.previewChanged(ctx, cw, link)
	}
	return r.processChanged(ctx, cw, link)
}

// retroClosing: bekommt der Vorgang ein „Beendet am“ (closed) oder verliert er
// es (reopened)? Bestimmt mit Decide aus dem Stand vor dem Anwenden – dieselbe
// Rechnung in Vorschau und Ausführung. r muss auf die Art von c stehen (prepare).
func (r *inboundRun) retroClosing(c candidate, link *Link, before map[string]string) (closed, reopened bool) {
	if !containsStr(r.inboundFields(), "closed_at") || len(c.errs) > 0 {
		return false, false
	}
	dec := Decide(r.maps, link.SeenValues, link.WrittenValues, r.foldTruncated(c.mapped, before, link.SeenValues), before)
	v, ok := dec.Apply["closed_at"]
	if !ok {
		return false, false
	}
	b, v := strings.TrimSpace(before["closed_at"]), strings.TrimSpace(v)
	return b == "" && v != "", b != "" && v == ""
}

// retroNeed: Pflichtangaben der Zielart aus den Werten der Zeile (Anlage,
// Beginn – sonst Anlagedatum der Zeile –, Ende, Gründe). Fehlt etwas, nimmt
// recmove.Convert die Werte des alten Vorgangs oder sperrt mit Klartext.
func (r *inboundRun) retroNeed(c candidate) map[string]string {
	values, _ := r.complete(c.mapped)
	_ = r.kindRequired(c, values) // ergänzt den Beginn aus dem Anlagedatum
	need := map[string]string{}
	for _, k := range []string{recmove.NeedInfra, recmove.NeedStart, recmove.NeedClosed, recmove.NeedSetupReason, recmove.NeedDowntimeReason} {
		if v := strings.TrimSpace(values[k]); v != "" {
			need[k] = v
		}
	}
	return need
}

// convert wandelt in einer eigenen Transaktion um (recmove.Convert setzt
// pdh.sync_silent und pdh.sync_origin selbst). Vorschau und gesperrte Zeilen:
// Rücknahme, nichts bleibt geändert.
// after (darf nil sein) läuft nach einem gelungenen Umwandeln in derselben
// Transaktion (Zuständigkeit, retroAssign).
func (r *inboundRun) convert(ctx context.Context, from, id, to string, need map[string]string, after func(tx pgx.Tx, newID string) error) (recmove.Result, error) {
	tx, err := r.in.Store.db.Begin(ctx)
	if err != nil {
		return recmove.Result{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	res, err := recmove.Convert(ctx, tx, recmove.Request{FromKind: from, FromID: id, ToKind: to,
		ActorID: r.in.SystemUser, Need: need})
	if err != nil || res.Blocked != "" {
		return res, err
	}
	if after != nil {
		if err := after(tx, res.NewID); err != nil {
			return recmove.Result{}, err
		}
	}
	if r.opt.Dry {
		return res, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return recmove.Result{}, err
	}
	return res, nil
}

// retroComments ordnet die schon übernommenen Kommentare einer Seite nach den
// Kommentar-Regeln neu ein (Entwurf Abschnitt 7): ergibt MatchComment ein anderes
// Ziel als beim Übernehmen, wird der Eintrag verschoben (z. B. Kommentar →
// Maßnahme), still (WithSilent). Die Vorschau zählt nur. Arten ohne Maßnahmen und
// Ursache (Rüstzeit, Stillstand) nehmen alles als Verlaufseintrag – dort gibt es
// nichts zu verschieben. Neue Kommentare übernimmt weiter der normale Lauf.
func (r *inboundRun) retroComments(ctx context.Context, f Foreign, rows []map[string]any) {
	page, ok := r.readPageComments(ctx, f, rows)
	if !ok {
		return
	}
	for _, c := range page.comments {
		link := page.links[encodeSingle(c.ForeignKey)]
		if link == nil || link.RefID == nil {
			continue
		}
		ci := page.imported[link.ID][c.Key]
		if ci == nil {
			continue
		}
		kind := linkRefType(link, r.p)
		if k, ok := r.retro.kindOf[link.ID]; ok {
			kind = k
		}
		have := EffectiveCommentTarget(kind, ci.Target)
		want := EffectiveCommentTarget(kind, MatchComment(r.p.CommentRules, c.Row))
		if have == want {
			continue
		}
		if r.opt.Dry {
			r.retro.sum.CommentsMoved++
			continue
		}
		target := r.targetOf(link.RefType)
		if target == nil {
			continue
		}
		if err := r.in.Store.SetCommentImport(ctx, link.ID, c, want); err != nil {
			r.hint("comment", err.Error())
			continue
		}
		nid, err := target.MoveImported(ctx, *link.RefID, ci.CommentID, have, want, c, r.in.SystemUser)
		if err != nil {
			_ = r.in.Store.RestoreCommentImport(ctx, ci)
			r.hint("comment", "Kommentar zu "+c.ForeignKey+" nicht neu eingeordnet: "+err.Error())
			continue
		}
		if err := r.in.Store.FinishCommentImport(ctx, link.ID, c.Key, nid); err != nil {
			r.hint("comment", err.Error())
		}
		r.retro.sum.CommentsMoved++
	}
}
