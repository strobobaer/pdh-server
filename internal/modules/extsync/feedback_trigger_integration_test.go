package extsync

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/rowtag"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
)

// Rückmeldung (0.82.109, Migration 253): Auslöser für Beenden, Wiederöffnen und
// Maßnahmen, dazu Speichern und Lesen der Angaben.

// fbKind: je Art Tabelle und die Änderungen, die sie erledigen und wieder öffnen.
type fbKind struct {
	ref, table            string
	insert                string // $1 = Anlage
	closeSet, reopenSet   string
	againSet, archiveSet  string // erledigt bleibt erledigt
	actionTable, actionFK string // nur Ticket und Störung
}

var fbKinds = []fbKind{
	{ref: RefTicket, table: "tickets",
		insert:   `INSERT INTO tickets (title, created_by, infrastructure_id) VALUES ('Rückmeldung', '` + systemUser + `', $1::uuid) RETURNING id::text`,
		closeSet: `status = 'resolved', resolved_at = now()`, reopenSet: `status = 'open', resolved_at = NULL`,
		againSet: `status = 'closed', resolved_at = now() - interval '1 hour'`, archiveSet: `archived_at = now()`,
		actionTable: "ticket_actions", actionFK: "ticket_id"},
	{ref: RefFault, table: "faults",
		insert:   `INSERT INTO faults (title, created_by, infrastructure_id) VALUES ('Rückmeldung', '` + systemUser + `', $1::uuid) RETURNING id::text`,
		closeSet: `status = 'resolved', resolved_at = now()`, reopenSet: `status = 'in_progress', resolved_at = NULL`,
		againSet: `status = 'closed', resolved_at = now() - interval '1 hour'`, archiveSet: `archived_at = now()`,
		actionTable: "fault_actions", actionFK: "fault_id"},
	{ref: RefSetup, table: "setup_times", insert: fbSetupInsert("setup"),
		closeSet: `status = 'done', ended_at = now()`, reopenSet: `status = 'running', ended_at = NULL`,
		againSet: `ended_at = now() - interval '1 hour'`, archiveSet: `archived_at = now()`},
	{ref: RefClean, table: "setup_times", insert: fbSetupInsert("clean"),
		closeSet: `status = 'done', ended_at = now()`, reopenSet: `status = 'running', ended_at = NULL`,
		againSet: `ended_at = now() - interval '1 hour'`, archiveSet: `archived_at = now()`},
	{ref: RefDowntime, table: "downtimes",
		insert:   `INSERT INTO downtimes (infrastructure_id, started_at, origin) VALUES ($1::uuid, now() - interval '3 hours', 'manual') RETURNING id::text`,
		closeSet: `ended_at = now()`, reopenSet: `ended_at = NULL`,
		againSet: `ended_at = now() - interval '1 hour'`, archiveSet: `archived_at = now()`},
}

func fbSetupInsert(kind string) string {
	return `INSERT INTO setup_times (infrastructure_id, started_at, reason_id, origin, status, max_minutes, grace_minutes, kind)
		SELECT $1::uuid, now() - interval '3 hours', id, 'manual', 'running', 60, 10, '` + kind + `' FROM setup_reasons ORDER BY sort, id LIMIT 1 RETURNING id::text`
}

type fbFix struct {
	*storeFixture
	t     *testing.T
	infra string
}

func newFbFix(t *testing.T) *fbFix {
	t.Helper()
	f := &fbFix{storeFixture: newStoreFixture(t), t: t}
	must(t, f.pool.QueryRow(context.Background(), `INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`,
		fmt.Sprintf("Rückmeldung %d", time.Now().UnixNano())).Scan(&f.infra))
	t.Cleanup(func() {
		c := context.Background()
		// Profil zuerst (Verknüpfungen und Warteliste gehen mit).
		_, _ = f.pool.Exec(c, `DELETE FROM sync_profiles WHERE connection_id = $1`, f.connID)
		for _, tbl := range []string{"setup_times", "downtimes", "tickets", "faults"} {
			_, _ = f.pool.Exec(c, `DELETE FROM `+tbl+` WHERE infrastructure_id = $1::uuid`, f.infra)
		}
		_, _ = f.pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, f.infra)
	})
	return f
}

// prof legt ein Profil mit dieser Rückmeldung an (nil = Schritt nie gespeichert).
func (f *fbFix) prof(fb *Feedback) *Profile {
	f.t.Helper()
	p := f.profile(f.t, fmt.Sprintf("rm-%d", time.Now().UnixNano()))
	if fb != nil {
		p.Feedback = fb
		must(f.t, f.s.SaveProfile(context.Background(), p, systemUser))
	}
	g, err := f.s.GetProfile(context.Background(), p.ID)
	must(f.t, err)
	return g
}

// record legt einen offenen Vorgang an und verknüpft ihn mit den Profilen.
func (f *fbFix) record(k fbKind, profiles ...*Profile) string {
	f.t.Helper()
	ctx := context.Background()
	if k.table == "setup_times" || k.table == "downtimes" { // je Anlage läuft nur eine
		_, err := f.pool.Exec(ctx, `DELETE FROM `+k.table+` WHERE infrastructure_id = $1::uuid`, f.infra)
		must(f.t, err)
	}
	var id string
	must(f.t, f.pool.QueryRow(ctx, k.insert, f.infra).Scan(&id))
	for _, p := range profiles {
		_, err := f.pool.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, ref_id) VALUES ($1, $2, $3, $4)`,
			p.ID, EncodeKey([]string{id}), k.ref, id)
		must(f.t, err)
	}
	return id
}

type fbEntry struct {
	Kind, Profile string
	Payload       map[string]any
	Wait          float64 // Sekunden bis zum ersten Versuch, ab Eintrag
}

// entries: Einträge der Warteliste zum Vorgang, ohne die Feldänderungen („update“).
func (f *fbFix) entries(q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, id string) []fbEntry {
	f.t.Helper()
	rows, err := q.Query(context.Background(), `SELECT o.kind, l.profile_id::text, o.payload, extract(epoch FROM o.next_try_at - o.created_at)::float8
		FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id
		WHERE l.ref_id = $1::uuid AND o.kind <> 'update' ORDER BY o.id`, id)
	must(f.t, err)
	defer rows.Close()
	out := []fbEntry{}
	for rows.Next() {
		var e fbEntry
		var raw []byte
		must(f.t, rows.Scan(&e.Kind, &e.Profile, &raw, &e.Wait))
		must(f.t, json.Unmarshal(raw, &e.Payload))
		out = append(out, e)
	}
	must(f.t, rows.Err())
	return out
}

func fbKindsOf(es []fbEntry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

func (f *fbFix) set(k fbKind, id, set string) {
	f.t.Helper()
	_, err := f.pool.Exec(context.Background(), `UPDATE `+k.table+` SET `+set+` WHERE id = $1::uuid`, id)
	must(f.t, err)
}

func (f *fbFix) want(id, what string, kinds ...string) []fbEntry {
	f.t.Helper()
	es := f.entries(f.pool, id)
	if got := fbKindsOf(es); !reflect.DeepEqual(got, append([]string{}, kinds...)) {
		f.t.Fatalf("%s: Einträge %v, erwartet %v", what, got, kinds)
	}
	return es
}

func TestFeedbackTriggers(t *testing.T) {
	f := newFbFix(t)
	ctx := context.Background()
	on := f.prof(&Feedback{Close: true, DoneColumn: "Resolved", DoneValue: "1", OpenValue: "0", Actions: true})
	off := f.prof(nil)
	if on.FeedbackFrom == nil || off.FeedbackFrom != nil || off.Feedback != nil {
		t.Fatalf("Ausgangslage: an %v, aus %v/%v", on.FeedbackFrom, off.Feedback, off.FeedbackFrom)
	}
	for _, k := range fbKinds {
		t.Run(k.ref, func(t *testing.T) {
			f := &fbFix{storeFixture: f.storeFixture, t: t, infra: f.infra}

			// Offen → erledigt → anders erledigt → archiviert → wieder offen.
			// Zwei Profile verknüpft: nur das eingeschaltete bekommt Einträge.
			id := f.record(k, off, on)
			f.set(k, id, k.closeSet)
			es := f.want(id, "beendet", KindClose)
			var seen time.Time
			must(t, f.pool.QueryRow(ctx, `SELECT closed_seen_at FROM `+k.table+` WHERE id = $1::uuid`, id).Scan(&seen))
			f.checkState(es[0], on, seen)
			f.set(k, id, k.againSet)
			f.set(k, id, k.archiveSet)
			f.want(id, "weiter erledigt, archiviert", KindClose)
			f.set(k, id, `archived_at = NULL`)
			f.set(k, id, k.reopenSet)
			es = f.want(id, "wieder geöffnet", KindClose, KindReopen)
			f.checkState(es[1], on, seen)
			f.set(k, id, k.closeSet)
			f.want(id, "erneut beendet", KindClose, KindReopen, KindClose)

			// Schritt nie gespeichert, keine Verknüpfung.
			id = f.record(k, off)
			f.set(k, id, k.closeSet)
			f.set(k, id, k.reopenSet)
			f.want(id, "ohne feedback_from")
			id = f.record(k)
			f.set(k, id, k.closeSet)
			f.want(id, "ohne Verknüpfung")

			// Was der Abgleich selbst setzt, geht nie hinaus.
			id = f.record(k, on)
			for _, set := range []string{k.closeSet, k.reopenSet} {
				tx, err := f.pool.Begin(ctx)
				must(t, err)
				_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`)
				must(t, err)
				_, err = tx.Exec(ctx, `UPDATE `+k.table+` SET `+set+` WHERE id = $1::uuid`, id)
				must(t, err)
				must(t, tx.Commit(ctx))
			}
			f.want(id, "pdh.sync_origin")

			// Ein Fehler im Auslöser lässt das Speichern durch.
			f.brokenOutbox(func(tx pgx.Tx) {
				_, err := tx.Exec(ctx, `UPDATE `+k.table+` SET `+k.closeSet+` WHERE id = $1::uuid`, id)
				must(t, err)
				var closed bool
				must(t, tx.QueryRow(ctx, `SELECT closed_seen_at IS NOT NULL FROM `+k.table+` WHERE id = $1::uuid`, id).Scan(&closed))
				if !closed {
					t.Error("Vorgang trotz Fehler im Auslöser nicht gespeichert")
				}
				if es := f.entries(tx, id); len(es) != 0 {
					t.Errorf("die verengte Prüfung hat nicht gegriffen: %v", fbKindsOf(es))
				}
			})
		})
	}
}

// brokenOutbox führt fn in einer Transaktion aus, in der die Warteliste nur
// Feldänderungen annimmt, und rollt sie zurück (das Labor bleibt unberührt).
func (f *fbFix) brokenOutbox(fn func(tx pgx.Tx)) {
	f.t.Helper()
	ctx := context.Background()
	tx, err := f.pool.Begin(ctx)
	must(f.t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `ALTER TABLE sync_outbox DROP CONSTRAINT sync_outbox_kind_check`)
	must(f.t, err)
	_, err = tx.Exec(ctx, `ALTER TABLE sync_outbox ADD CONSTRAINT sync_outbox_kind_check CHECK (kind = 'update') NOT VALID`)
	must(f.t, err)
	fn(tx)
}

func (f *fbFix) checkState(e fbEntry, p *Profile, seen time.Time) {
	f.t.Helper()
	if e.Profile != p.ID {
		f.t.Errorf("%s: Profil %s, erwartet %s", e.Kind, e.Profile, p.ID)
	}
	if e.Wait < 4.9 || e.Wait > 5.1 {
		f.t.Errorf("%s: Wartezeit %.1f s, erwartet 5", e.Kind, e.Wait)
	}
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(e.Payload["closed_seen_at"]))
	if err != nil || !at.Equal(seen) || len(e.Payload) != 1 {
		f.t.Errorf("%s: Nutzlast %v, erwartet closed_seen_at = %v (%v)", e.Kind, e.Payload, seen, err)
	}
}

// Schalter einzeln: nur Maßnahmen bzw. nur Beenden.
func TestFeedbackTriggersSwitches(t *testing.T) {
	f := newFbFix(t)
	onlyActions := f.prof(&Feedback{Actions: true})
	onlyClose := f.prof(&Feedback{Close: true, ByColumn: "ResolvedBy"})
	k := fbKinds[0]

	id := f.record(k, onlyActions)
	f.set(k, id, k.closeSet)
	f.set(k, id, k.reopenSet)
	f.want(id, "Beenden nicht eingeschaltet")

	id = f.record(k, onlyClose)
	f.action(f.pool, k, id, "Motor getauscht")
	f.want(id, "Maßnahmen nicht eingeschaltet")

	// Beenden später dazugeschaltet: vorher Erledigtes geht nicht nachträglich hinaus.
	old := f.record(k, onlyActions)
	f.set(k, old, k.closeSet)
	from := onlyActions.FeedbackFrom
	onlyActions.Feedback.Close, onlyActions.Feedback.ByColumn = true, "ResolvedBy"
	must(t, f.s.SaveProfile(context.Background(), onlyActions, systemUser))
	g, err := f.s.GetProfile(context.Background(), onlyActions.ID)
	must(t, err)
	if g.FeedbackFrom == nil || !g.FeedbackFrom.Equal(*from) {
		t.Errorf("feedback_from %v, erwartet unverändert %v", g.FeedbackFrom, from)
	}
	f.want(old, "vor dem Zuschalten erledigt")
	id = f.record(k, onlyActions)
	f.set(k, id, k.closeSet)
	f.want(id, "nach dem Zuschalten erledigt", KindClose)
}

// Von der Überwachung beendete Rüstzeit („Störung“ nach der Höchstdauer): keine
// Person hat sie beendet, nichts geht hinaus.
func TestFeedbackTriggersMonitorFault(t *testing.T) {
	f := newFbFix(t)
	on := f.prof(&Feedback{Close: true, ByColumn: "ResolvedBy"})
	for _, k := range fbKinds {
		if k.table != "setup_times" {
			continue
		}
		id := f.record(k, on)
		f.set(k, id, `status = 'fault', ended_at = now()`)
		f.want(id, k.ref+": Überwachung")
	}
}

// action trägt eine Maßnahme ein und liefert ihren Zeitpunkt.
func (f *fbFix) action(q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, k fbKind, id, text string) time.Time {
	f.t.Helper()
	var at time.Time
	must(f.t, q.QueryRow(context.Background(), `INSERT INTO `+k.actionTable+` (`+k.actionFK+`, description, created_by)
		VALUES ($1::uuid, $2, $3::uuid) RETURNING created_at`, id, text, systemUser).Scan(&at))
	return at
}

func TestFeedbackActionTriggers(t *testing.T) {
	f := newFbFix(t)
	ctx := context.Background()
	on := f.prof(&Feedback{Actions: true})
	off := f.prof(nil)
	for _, k := range fbKinds {
		if k.actionTable == "" {
			continue
		}
		t.Run(k.ref, func(t *testing.T) {
			f := &fbFix{storeFixture: f.storeFixture, t: t, infra: f.infra}
			id := f.record(k, off, on)
			at := f.action(f.pool, k, id, "Lager „vorn“ getauscht")
			es := f.want(id, "Maßnahme", KindComment)
			e := es[0]
			if e.Profile != on.ID || e.Wait < 4.9 || e.Wait > 5.1 {
				t.Errorf("Eintrag %+v: Profil %s und 5 s Wartezeit erwartet", e, on.ID)
			}
			got, err := time.Parse(time.RFC3339Nano, fmt.Sprint(e.Payload["created_at"]))
			if err != nil || !got.Equal(at) || len(e.Payload) != 4 || e.Payload["text"] != "Lager „vorn“ getauscht" ||
				e.Payload["user_id"] != systemUser || e.Payload["action"] != true {
				t.Errorf("Nutzlast %v", e.Payload)
			}

			id = f.record(k, off)
			f.action(f.pool, k, id, "ohne feedback_from")
			f.want(id, "ohne feedback_from")
			id = f.record(k)
			f.action(f.pool, k, id, "ohne Verknüpfung")
			f.want(id, "ohne Verknüpfung")

			id = f.record(k, on)
			tx, err := f.pool.Begin(ctx)
			must(t, err)
			_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`)
			must(t, err)
			f.action(tx, k, id, "vom Abgleich")
			must(t, tx.Commit(ctx))
			f.want(id, "pdh.sync_origin")

			f.brokenOutbox(func(tx pgx.Tx) {
				f.action(tx, k, id, "Auslöser scheitert")
				var n int
				must(t, tx.QueryRow(ctx, `SELECT count(*) FROM `+k.actionTable+` WHERE `+k.actionFK+` = $1::uuid`, id).Scan(&n))
				if es := f.entries(tx, id); n != 2 || len(es) != 0 {
					t.Errorf("%d Maßnahmen (erwartet 2), Einträge %v", n, fbKindsOf(es))
				}
			})
		})
	}
}

// Feldänderung vor Beenden: Die Warteliste arbeitet je Verknüpfung der Reihe nach,
// die 5 Sekunden dürfen eine zugeordnete Spalte nicht aufhalten.
func TestFeedbackAfterFieldUpdate(t *testing.T) {
	f := newFbFix(t)
	on := f.prof(&Feedback{Close: true, ByColumn: "ResolvedBy"})
	for _, k := range fbKinds[:2] {
		id := f.record(k, on)
		f.set(k, id, k.closeSet+`, resolution = 'Ok'`)
		rows, err := f.pool.Query(context.Background(), `SELECT o.kind FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id
			WHERE l.ref_id = $1::uuid ORDER BY o.id`, id)
		must(t, err)
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		must(t, err)
		if !reflect.DeepEqual(got, []string{KindUpdate, KindClose}) {
			t.Errorf("%s: Reihenfolge %v", k.ref, got)
		}
	}
}

// ── Speichern und Lesen ──────────────────────────────────────────────────

func TestFeedbackStore(t *testing.T) {
	f := newFbFix(t)
	ctx := context.Background()
	reload := func(p *Profile) *Profile {
		t.Helper()
		g, err := f.s.GetProfile(ctx, p.ID)
		must(t, err)
		return g
	}
	save := func(p *Profile) *Profile {
		t.Helper()
		must(t, f.s.SaveProfile(ctx, p, systemUser))
		return reload(p)
	}
	p := f.prof(nil)
	if p.Feedback != nil || p.FeedbackFrom != nil {
		t.Fatalf("nie gespeichert: %+v/%v", p.Feedback, p.FeedbackFrom)
	}

	// Rundlauf samt Spalte für „Lösung“; das Profil wird wieder Entwurf.
	// Die Spalte für „Lösung“ gilt erst mit gespeicherter Rückmeldung (B1).
	p.CommentTable = setupComments()
	p = save(p)
	f.arm(t, p.ID)
	p = reload(p)
	p.Feedback = fullFeedback()
	p.CommentTable.ResolvingColumn = "IstLsg"
	before := time.Now().Add(-time.Minute)
	p = save(p)
	if !reflect.DeepEqual(p.Feedback, fullFeedback()) || p.CommentTable.ResolvingColumn != "IstLsg" {
		t.Errorf("Rundlauf: %+v / %+v", p.Feedback, p.CommentTable)
	}
	if p.State != StateDraft {
		t.Errorf("Zustand %s, erwartet Entwurf", p.State)
	}
	if p.FeedbackFrom == nil || p.FeedbackFrom.Before(before) {
		t.Fatalf("feedback_from %v, erwartet jetzt", p.FeedbackFrom)
	}
	from := *p.FeedbackFrom

	// Nochmals gespeichert oder nur anders eingestellt: der Zeitpunkt bleibt, auch
	// wenn der Aufrufer ihn nicht mitbringt. Unverändert bleibt der Zustand.
	f.arm(t, p.ID)
	p.FeedbackFrom = nil
	p = save(p)
	if p.FeedbackFrom == nil || !p.FeedbackFrom.Equal(from) || p.State != StateArmed {
		t.Errorf("unverändert gespeichert: feedback_from %v (erwartet %v), Zustand %s", p.FeedbackFrom, from, p.State)
	}
	p.Feedback.Actions = false
	if p = save(p); p.FeedbackFrom == nil || !p.FeedbackFrom.Equal(from) || p.State != StateDraft {
		t.Errorf("Maßnahmen aus, Beenden an: %v, %s", p.FeedbackFrom, p.State)
	}

	// Aus: leer, die Angaben bleiben gemerkt. Wieder an: neuer Zeitpunkt.
	p.Feedback.Close = false
	if p = save(p); p.FeedbackFrom != nil || p.Feedback == nil || p.Feedback.DoneColumn != "Resolved" {
		t.Errorf("ausgeschaltet: %v, %+v", p.FeedbackFrom, p.Feedback)
	}
	p.Feedback.Close = true
	if p = save(p); p.FeedbackFrom == nil || !p.FeedbackFrom.After(from) {
		t.Errorf("wieder an: %v, erwartet nach %v", p.FeedbackFrom, from)
	}

	// WriteProfile (Vorlagen, KI-Zugang) geht denselben Weg; ohne Profil bleibt alles.
	from = *p.FeedbackFrom
	must(t, f.s.WriteProfile(ctx, ProfileWrite{ProfileID: p.ID, SetMaps: true}))
	if g := reload(p); g.FeedbackFrom == nil || !g.FeedbackFrom.Equal(from) || !reflect.DeepEqual(g.Feedback, p.Feedback) {
		t.Errorf("nur Zuordnungen geschrieben: %v, %+v", g.FeedbackFrom, g.Feedback)
	}
	fp := ProfileFingerprint(reload(p), nil, nil)
	p.Feedback.Close = false
	must(t, f.s.WriteProfile(ctx, ProfileWrite{Profile: p, UserID: systemUser, ExpectFingerprint: fp}))
	if g := reload(p); g.FeedbackFrom != nil {
		t.Errorf("WriteProfile aus: %v", g.FeedbackFrom)
	}
	n := &Profile{Name: "rm-neu", ConnectionID: f.connID, TargetType: RefFault, SourceTable: "T", KeyColumns: []string{"Id"}, Feedback: fullFeedback()}
	must(t, f.s.WriteProfile(ctx, ProfileWrite{Profile: n, UserID: systemUser}))
	if g := reload(n); g.FeedbackFrom == nil || !reflect.DeepEqual(g.Feedback, fullFeedback()) {
		t.Errorf("neu angelegt: %v, %+v", g.FeedbackFrom, g.Feedback)
	}
	list, err := f.s.ListProfiles(ctx)
	must(t, err)
	for _, x := range list {
		if x.ID == n.ID && x.Feedback == nil {
			t.Error("ListProfiles ohne Rückmeldung")
		}
	}
}

func TestLinkCloseState(t *testing.T) {
	f := newFbFix(t)
	ctx := context.Background()
	p := f.prof(nil)
	id := f.record(fbKinds[0], p)
	l, _, err := f.s.LinkByRef(ctx, RefTicket, id)
	must(t, err)
	if l.CloseState != nil {
		t.Fatalf("nie zurückgemeldet: %+v", l.CloseState)
	}
	want := &CloseState{Phase: "written", Values: map[string]string{"Resolved": "1", "ResolvedBy": "Erika"}, EndOwn: true, ItemID: 42}
	b, err := json.Marshal(want)
	must(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE sync_links SET close_state = $2::jsonb WHERE id = $1`, l.ID, b)
	must(t, err)
	// Das Hereinholen und Anbinden lässt den Stand stehen.
	must(t, f.s.UpdateLinkSeen(ctx, l.ID, "m", map[string]string{"title": "x"}))
	must(t, f.s.SaveInbound(ctx, l.ID, InboundUpdate{Seen: map[string]string{"title": "y"}}))
	for what, get := range map[string]func() (*Link, error){
		"LinkByID":  func() (*Link, error) { return f.s.LinkByID(ctx, l.ID) },
		"LinkByKey": func() (*Link, error) { return f.s.LinkByKey(ctx, p.ID, l.ForeignKey) },
		"ReserveLink": func() (*Link, error) {
			got, _, err := f.s.ReserveLink(ctx, p.ID, l.ForeignKey, RefTicket)
			return got, err
		},
		"LinksByRef": func() (*Link, error) {
			ls, err := f.s.LinksByRef(ctx, RefTicket, id)
			if err != nil || len(ls) != 1 {
				return nil, fmt.Errorf("%d Verknüpfungen: %v", len(ls), err)
			}
			return &ls[0], nil
		},
	} {
		got, err := get()
		must(t, err)
		if !reflect.DeepEqual(got.CloseState, want) {
			t.Errorf("%s: %+v, erwartet %+v", what, got.CloseState, want)
		}
	}
}

// Gäste-Meldungen über den Link (origin guest_link) gehen nie hinaus – auch nicht als Kopie in
// einem verknüpften Vorgang, die über AddActionDirect mit der Herkunft des Aufrufers entsteht.
func TestFeedbackGuestActionsNeverQueued(t *testing.T) {
	f := newFbFix(t)
	ctx := context.Background()
	on := f.prof(&Feedback{Actions: true})
	for _, k := range fbKinds {
		if k.actionTable == "" {
			continue
		}
		t.Run(k.ref, func(t *testing.T) {
			f := &fbFix{storeFixture: f.storeFixture, t: t, infra: f.infra}
			id := f.record(k, on)
			gctx := rowtag.WithOrigin(ctx, "guest_link")
			var err error
			if k.ref == RefTicket {
				err = tickets.NewRepository(f.pool).AddActionDirect(gctx, id, "Gast: Hinweis", systemUser)
			} else {
				err = faults.NewRepository(f.pool).AddActionDirect(gctx, id, "Gast: Hinweis", systemUser)
			}
			must(t, err)
			var origin string
			must(t, f.pool.QueryRow(ctx, `SELECT COALESCE(origin, '') FROM `+k.actionTable+` WHERE `+k.actionFK+` = $1::uuid`, id).Scan(&origin))
			if origin != "guest_link" {
				t.Errorf("Kopie ohne Herkunft: %q", origin)
			}
			f.want(id, "Gast-Maßnahme (Kopie)")
			// Gegenprobe: dieselbe Maßnahme einer Person geht hinaus.
			if k.ref == RefTicket {
				err = tickets.NewRepository(f.pool).AddActionDirect(ctx, id, "Person: Hinweis", systemUser)
			} else {
				err = faults.NewRepository(f.pool).AddActionDirect(ctx, id, "Person: Hinweis", systemUser)
			}
			must(t, err)
			f.want(id, "Maßnahme einer Person", KindComment)
		})
	}
}