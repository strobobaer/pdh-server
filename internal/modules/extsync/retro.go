package extsync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"pdh/internal/core/archive"
	"pdh/internal/core/recmove"

	"github.com/jackc/pgx/v5"
)

// „Auf alle bisherigen Importe anwenden“ (Entwurf Abschnitt 3, Festlegungen 7,
// 12, 13): alle Zeilen der Quelle werden neu gelesen – ohne Überspringen
// unveränderter Zeilen –, verknüpfte Vorgänge einer anderen Zielart werden per
// recmove.Convert umgewandelt, danach wird die Zeile wie in einem normalen Lauf
// abgeglichen. Das gilt auch für automatisch archivierte Vorgänge (0.82.104, siehe
// retro_archive.go). Alles still: jede schreibende Transaktion setzt pdh.sync_silent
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
// Same: es ging nicht um eine andere Art – der Vorgang bleibt insgesamt, wie er ist
// (Archiv, von einer Person abgeschlossen).
type RetroBlocked struct {
	ForeignKey, Kind, Reason string
	Same                     bool
}

// RetroSummary: Ergebnis des rückwirkenden Anwendens. To zählt je neuer Art die
// umgestellten Vorgänge, Kept die, deren Art bleibt; Closed die, die ein
// „Beendet am“ bekommen; Reopened die, die wieder offen sind; Reassigned die mit
// neuer Zuständigkeit; NotInSource verknüpfte Vorgänge, deren Zeile die Quelle nicht
// mehr liefert (unverändert). FromArchive zählt die geänderten unter den automatisch
// archivierten Vorgängen, Unarchived die davon, die das Archiv verlassen (wieder offen).
type RetroSummary struct {
	To                                              map[string]int
	Kept, Closed, Reopened, Reassigned, NotInSource int
	FromArchive, Unarchived                         int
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

// clone: Kopie für das Zurücksetzen nach einer gescheiterten Zeile.
func (s *RetroSummary) clone() RetroSummary {
	c := *s
	c.To = maps.Clone(s.To)
	return c
}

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
	if s.FromArchive > 0 {
		parts = append(parts, fmt.Sprintf("davon aus dem Archiv: %d geändert, %d wieder offen", s.FromArchive, s.Unarchived))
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
	kindOf map[string]string
	// protected: Verknüpfungen, deren Vorgang unberührt bleibt (retroKeep).
	protected map[string]bool
	// running: in der Vorschau schon laufende Zeiten je Art und Anlage (retroRunning).
	running map[string]bool
	// freed: in der Vorschau frei gewordene Zeiten je Tabelle (retroFree).
	freed map[string][]string
	// guard: Archiv- und Abschlusszustand der Zeile in Arbeit.
	guard    *retroGuard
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

func (s *retroState) block(fk, kind, reason string) { s.addBlocked(fk, kind, reason, false) }

// blockSame: die Art bleibt ohnehin, aber auch sonst wird nichts geändert (RetroBlocked.Same).
func (s *retroState) blockSame(fk, kind, reason string) { s.addBlocked(fk, kind, reason, true) }

func (s *retroState) addBlocked(fk, kind, reason string, same bool) {
	if len(s.sum.Blocked) >= MaxRetroBlocked {
		s.sum.BlockedMore++
		return
	}
	s.sum.Blocked = append(s.sum.Blocked, RetroBlocked{ForeignKey: fk, Kind: kind, Reason: reason, Same: same})
}

// Retro wendet die Einrichtung des Profils auf alle bisherigen Importe an.
// dry = Vorschau: ändert nichts (jede Zeile läuft wie in der Ausführung in einer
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
		retro: &retroState{sum: sum, visited: map[string]bool{}, kindOf: map[string]string{},
			protected: map[string]bool{}, running: map[string]bool{}, freed: map[string][]string{}, progress: progress}}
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
				if !b.Same && !strings.Contains(msg, "umgestellt") {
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
// übersprungen, in einer Transaktion (siehe retro_archive.go). Vorschau und
// Ausführung laufen durch denselben Code, die Vorschau rollt zurück. Scheitert die
// Zeile, bleibt der Vorgang, wie er war (auch im Archiv), und der Fehler steht an der
// Verknüpfung.
func (r *inboundRun) retroRow(ctx context.Context, row map[string]any, c candidate, link *Link, pos int) error {
	r.setState(pos, rowOK) // die Fortschrittsmarke wird hier nicht gespeichert
	rs := r.retro
	if link == nil || link.RefID == nil || rs.visited[link.ID] {
		return nil // neu oder nur reserviert: legt der normale Lauf an
	}
	rs.visited[link.ID] = true
	defer rs.tick()
	// Zähler vor der Zeile: was eine gescheiterte Zeile schon gezählt hat, gilt nicht.
	sum, changed, failed, nerr := rs.sum.clone(), r.run.Changed, r.run.Failed, len(r.run.Errors)
	err := r.retroTx(ctx, func(ctx context.Context, tx pgx.Tx) error { return r.retroApply(ctx, tx, row, c, link) })
	rs.guard = nil
	var re *retroRowError
	if !errors.As(err, &re) {
		return err
	}
	*rs.sum, r.run.Changed, r.run.Failed, r.run.Errors = sum, changed, failed, r.run.Errors[:nerr]
	rs.kindOf[link.ID] = linkRefType(link, r.p)
	if r.opt.Dry {
		r.fail(c.fk, re.errs...)
		return nil
	}
	return r.rowFailed(ctx, link.ID, c.fk, re.errs...)
}

// retroTx führt fn in der stillen Transaktion der Zeile aus (nichts ins Fremdsystem,
// keine Hinweise); Vorschau und Fehler: zurückgerollt.
func (r *inboundRun) retroTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := r.in.Store.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_silent', '1', true), set_config('pdh.sync_origin', '1', true)`); err != nil {
		return err
	}
	if err := fn(withRowTx(ctx, tx), tx); err != nil || r.opt.Dry {
		return err
	}
	return tx.Commit(ctx)
}

// retroApply bearbeitet die Zeile in ihrer Transaktion: Ergibt die Einrichtung eine
// andere Zielart als die der Verknüpfung, wird umgewandelt (gesperrt: bleibt und steht
// im Ergebnis), dann abgeglichen. Automatisch Archiviertes wird dafür aus dem Archiv
// gehoben und kommt erledigt wieder hinein; was eine Person ins Archiv gelegt hat, bleibt
// unberührt. Gezählt wird, was danach wirklich anders ist.
func (r *inboundRun) retroApply(ctx context.Context, tx pgx.Tx, row map[string]any, c candidate, link *Link) error {
	rs := r.retro
	have, want := linkRefType(link, r.p), c.target
	id := *link.RefID
	g, err := loadRetroGuard(ctx, tx, have, id)
	if err != nil {
		return err
	}
	rs.guard = g
	if why := g.why(); why != "" {
		return r.retroKeep(ctx, row, c, link, why)
	}
	if err := r.retroFree(ctx, tx); err != nil {
		return err
	}
	slot, err := r.retroSlot(ctx, tx, have, id)
	if err != nil {
		return err
	}
	if err := g.lift(ctx, tx, id); err != nil {
		return err
	}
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
	converted, reassigned := false, false
	// Was am bisherigen Vorgang gegen das Fremdsystem bleibt, bleibt auch beim Umwandeln und
	// bei der Zuständigkeit aus der Kategorie.
	kept, err := r.retroKept(ctx, row, c, link, have, before)
	if err != nil {
		return err
	}
	if kind != have {
		r.prepare(ctx, &cw, row)
		if len(cw.errs) > 0 {
			rs.block(c.fk, kind, joinErrs(cw.errs))
		} else {
			// Zuständigkeit gleich mit: sie zählt in der Vorschau, ohne dass etwas bleibt.
			res, cerr := r.convert(ctx, have, id, kind, r.retroNeed(cw, kept), func(tx pgx.Tx, newID string) error {
				if err := r.retroRunningTwice(ctx, tx, kind, newID); err != nil {
					return err
				}
				var err error
				reassigned, err = r.retroAssign(ctx, tx, kind, newID, withoutCategory(cw, kept))
				return err
			})
			switch {
			case errors.Is(cerr, errRunningTwice):
				rs.block(c.fk, kind, "An der Anlage läuft schon "+runningArticle(kind)+" – nicht umgestellt")
			case cerr != nil:
				rs.block(c.fk, kind, "Umstellen fehlgeschlagen: "+cerr.Error())
			case res.Blocked != "":
				rs.block(c.fk, kind, res.Blocked)
			default:
				converted, id = true, res.NewID
				rs.sum.To[kind]++
			}
		}
		if !converted {
			reassigned = false
			cw = c
			cw.target, cw.kept = have, false
		}
	} else if want == have {
		rs.sum.Kept++
	}
	rs.kindOf[link.ID] = cw.target
	if !r.kindReady(cw.target) {
		return &retroRowError{errs: []RunError{{Message: kindNotReadyText(cw.target)}}}
	}
	if !converted {
		r.prepare(ctx, &cw, row)
		if before != nil {
			// Leere Zuständigkeit nachfüllen (Festlegung 10), vor dem Abgleich der
			// Zeile: der Auslöser an record_categories findet sie dann gefüllt.
			if reassigned, err = r.retroAssign(ctx, tx, cw.target, id, withoutCategory(cw, kept)); err != nil {
				return err
			}
		}
	}
	if converted {
		if link, err = r.in.Store.LinkByID(ctx, link.ID); err != nil {
			return err
		}
	}
	n0 := r.run.Changed
	if err := r.processChanged(ctx, cw, link); err != nil {
		return err
	}
	if converted && r.run.Changed == n0 {
		r.run.Changed++ // umgestellt zählt als geändert
	}
	if before == nil {
		return nil
	}
	return r.retroCount(ctx, tx, cw, id, g, slot, before, converted, reassigned)
}

// retroCount bringt den Vorgang zurück ins Archiv, wenn er dort war und erledigt blieb,
// und zählt, was die Zeile wirklich geändert hat.
func (r *inboundRun) retroCount(ctx context.Context, tx pgx.Tx, c candidate, id string, g *retroGuard, slot *runSlot, before map[string]string, converted, reassigned bool) error {
	s := r.retro.sum
	after, err := r.in.Targets[c.target].Read(ctx, id)
	if err != nil {
		return err
	}
	done, left, err := g.restore(ctx, tx, c.target, id, r.in.SystemUser)
	if err != nil {
		return err
	}
	now, err := r.retroSlot(ctx, tx, c.target, id)
	if err != nil {
		return err
	}
	if !r.retroMoveSlot(slot, now, isTimeKind(c.target)) {
		return &retroRowError{errs: []RunError{{Message: runningError(c.target)}}}
	}
	if reassigned {
		s.Reassigned++
	}
	if before["closed_at"] == "" && after["closed_at"] != "" && strings.TrimSpace(c.mapped["closed_at"]) != "" {
		s.Closed++
	}
	if g.done && !done {
		s.Reopened++
	}
	if g.archived && (converted || reassigned || !maps.Equal(before, after)) {
		s.FromArchive++
	}
	if left {
		s.Unarchived++
	}
	return nil
}

// retroKeep: ein Vorgang, den eine Person ins Archiv gelegt hat, bleibt ganz unberührt
// (auch die Verknüpfung). Änderte das Anwenden etwas, steht er in der Liste.
func (r *inboundRun) retroKeep(ctx context.Context, row map[string]any, c candidate, link *Link, why string) error {
	rs := r.retro
	have := linkRefType(link, r.p)
	rs.kindOf[link.ID] = have
	rs.protected[link.ID] = true
	if c.target != have {
		rs.block(c.fk, c.target, why)
		return nil
	}
	rs.sum.Kept++
	if !r.kindReady(have) {
		return nil
	}
	r.prepare(ctx, &c, row)
	r.applyRow(c)
	if len(c.errs) > 0 {
		return nil
	}
	pdhNow, err := r.target.Read(ctx, *link.RefID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	dec, _, stays, err := r.decide(ctx, c, link, pdhNow)
	if err != nil {
		return err
	}
	for k, v := range dec.Apply {
		if strings.TrimSpace(v) != strings.TrimSpace(pdhNow[k]) {
			stays = true
		}
	}
	if stays {
		rs.blockSame(c.fk, have, why)
	}
	return nil
}

// ── Zwei laufende Zeiten an einer Anlage ─────────────────────────────────
//
// An einer Anlage läuft höchstens eine Rüstzeit, eine Ordnung & Sauberkeit und ein
// Stillstand. In der Ausführung lehnt die Datenbank die zweite ab; die Vorschau rollt
// jede Zeile zurück und merkt sich deshalb selbst, was schon laufen würde (running) und wo
// eine frühere Zeile Platz gemacht hätte (freed: beendet, umgewandelt, andere Anlage).

var errRunningTwice = errors.New("an der Anlage läuft schon eine Zeit dieser Art")

func runningArticle(kind string) string {
	if kind == RefDowntime {
		return "ein " + TargetKindLabel(kind)
	}
	return "eine " + TargetKindLabel(kind)
}

// runningError: derselbe Zeilenfehler wie beim Schreiben (setupTarget, downtimeTarget).
func runningError(kind string) string {
	switch kind {
	case RefClean:
		return errCleanRunning
	case RefDowntime:
		return errDowntimeRunning
	}
	return errSetupRunning
}

// runSlot: der Vorgang (bzw. der Stillstand seiner Störmeldung) läuft gerade an einer Anlage.
type runSlot struct{ key, table, id string }

// retroSlot (nur Vorschau): was gerade läuft, nil = nichts. Ein archivierter Stillstand
// belegt die Anlage nicht (uq_downtimes_running).
func (r *inboundRun) retroSlot(ctx context.Context, tx pgx.Tx, kind, id string) (*runSlot, error) {
	if !r.opt.Dry || !isTimeKind(kind) && kind != RefFault {
		return nil, nil
	}
	s := runSlot{table: "downtimes"}
	sql := `SELECT 'downtime|' || infrastructure_id, id::text FROM downtimes WHERE id = $1::uuid AND ended_at IS NULL AND archived_at IS NULL`
	switch kind {
	case RefSetup, RefClean:
		s.table, sql = "setup_times", `SELECT kind || '|' || infrastructure_id, id::text FROM setup_times WHERE id = $1::uuid AND status = 'running'`
	case RefFault:
		sql = `SELECT 'downtime|' || infrastructure_id, id::text FROM downtimes WHERE fault_id = $1::uuid AND ended_at IS NULL AND archived_at IS NULL LIMIT 1`
	}
	err := tx.QueryRow(ctx, sql, id).Scan(&s.key, &s.id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &s, err
}

// retroMoveSlot (nur Vorschau) merkt sich, was die Zeile an laufenden Zeiten ändert. false:
// strict, und an der Anlage liefe schon eine frühere Zeile der Vorschau.
func (r *inboundRun) retroMoveSlot(before, now *runSlot, strict bool) bool {
	if before != nil && now != nil && *before == *now || before == nil && now == nil {
		return true
	}
	if now != nil {
		if strict && r.retro.running[now.key] {
			return false
		}
		r.retro.running[now.key] = true
	}
	if before != nil {
		r.retro.freed[before.table] = append(r.retro.freed[before.table], before.id)
	}
	return true
}

// retroFree (nur Vorschau) beendet in der Transaktion der Zeile, die zurückgerollt wird, was
// frühere Zeilen schon beendet, umgewandelt oder verschoben hätten.
func (r *inboundRun) retroFree(ctx context.Context, tx pgx.Tx) error {
	for table, set := range map[string]string{"setup_times": `status = 'done', ended_at = started_at + interval '1 second'`,
		"downtimes": `ended_at = started_at + interval '1 second'`} {
		if ids := r.retro.freed[table]; len(ids) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET `+set+` WHERE id = ANY($1::uuid[]) AND ended_at IS NULL`, ids); err != nil {
				return err
			}
		}
	}
	return nil
}

// retroKept: gefüllte Felder des bisherigen Vorgangs, die der Abgleich dort nicht mit dem
// Fremdwert überschriebe (dieselbe Entscheidung wie beim Abgleich, decide).
func (r *inboundRun) retroKept(ctx context.Context, row map[string]any, c candidate, link *Link, have string, before map[string]string) (map[string]bool, error) {
	if before == nil || !r.kindReady(have) {
		return nil, nil
	}
	c.target, c.kept = have, false
	r.prepare(ctx, &c, row)
	dec, _, _, err := r.decide(ctx, c, link, before)
	if err != nil {
		return nil, err
	}
	kept := map[string]bool{}
	for _, k := range r.inboundFields() {
		if _, ok := dec.Apply[k]; !ok && strings.TrimSpace(before[k]) != "" {
			kept[k] = true
		}
	}
	return kept, nil
}

// withoutCategory: bleibt die Kategorie am Vorgang, richtet sich die Zuständigkeit nach ihr,
// nicht nach der aus dem Fremdsystem.
func withoutCategory(c candidate, kept map[string]bool) candidate {
	if kept["category_id"] {
		c.mapped = maps.Clone(c.mapped)
		delete(c.mapped, "category_id")
	}
	return c
}

// retroRunningTwice (nur Vorschau): liefe der Vorgang, obwohl eine frühere Zeile der
// Vorschau an derselben Anlage schon liefe?
func (r *inboundRun) retroRunningTwice(ctx context.Context, tx pgx.Tx, kind, id string) error {
	if !r.opt.Dry || !isTimeKind(kind) || len(r.retro.running) == 0 {
		return nil
	}
	ak, _ := archive.KindOf(kind)
	var infra string
	var open bool
	if err := tx.QueryRow(ctx, `SELECT infrastructure_id::text, ended_at IS NULL FROM `+archive.Kinds[ak].Table+` WHERE id = $1::uuid`, id).
		Scan(&infra, &open); err != nil {
		return err
	}
	if open && r.retro.running[kind+"|"+infra] {
		return errRunningTwice
	}
	return nil
}

// retroNeed: Pflichtangaben der Zielart aus den Werten der Zeile (Anlage,
// Beginn – sonst Anlagedatum der Zeile –, Ende, Gründe). Fehlt etwas, nimmt
// recmove.Convert die Werte des alten Vorgangs oder sperrt mit Klartext. Ebenso für kept:
// was am alten Vorgang bleibt (z. B. eine von Hand gesetzte Anlage), gilt auch am neuen.
func (r *inboundRun) retroNeed(c candidate, kept map[string]bool) map[string]string {
	values, _ := r.complete(c.mapped)
	_ = r.kindRequired(c, values) // ergänzt den Beginn aus dem Anlagedatum
	need := map[string]string{}
	for _, k := range []string{recmove.NeedInfra, recmove.NeedStart, recmove.NeedClosed, recmove.NeedSetupReason, recmove.NeedDowntimeReason} {
		if v := strings.TrimSpace(values[k]); v != "" && !kept[k] {
			need[k] = v
		}
	}
	return need
}

// convert wandelt in der Transaktion der Zeile um (Sicherungspunkt; recmove.Convert
// setzt pdh.sync_silent und pdh.sync_origin selbst). Gesperrte Zeilen und Fehler:
// Rücknahme bis zum Sicherungspunkt, der Vorgang ist unverändert.
// after (darf nil sein) läuft nach einem gelungenen Umwandeln (Zuständigkeit,
// retroAssign).
func (r *inboundRun) convert(ctx context.Context, from, id, to string, need map[string]string, after func(tx pgx.Tx, newID string) error) (recmove.Result, error) {
	tx, err := connOf(ctx, r.in.Store.db).Begin(ctx)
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
		if link == nil || link.RefID == nil || r.retro.protected[link.ID] {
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
