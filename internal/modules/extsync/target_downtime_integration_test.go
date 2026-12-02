package extsync

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/stillstand"
)

func TestInboundDowntimeTarget(t *testing.T) {
	f := newKindFix(t, "")
	ctx := context.Background()
	pool := f.sf.pool
	begin := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f.put(1, "D", int64(7), nil, begin)
	r := f.run(RunOptions{})
	if r.New != 1 || r.Failed != 0 {
		t.Fatalf("Lauf: %+v", r)
	}
	l := f.link(k(1))
	if l.RefType != RefDowntime || l.RefID == nil {
		t.Fatalf("Verknüpfung: %+v", l)
	}
	id := *l.RefID
	var infra, reason, name, origin, actor, note string
	var faultID *string
	var start time.Time
	var end *time.Time
	must(t, pool.QueryRow(ctx, `SELECT infrastructure_id::text, COALESCE(reason_id::text, ''), reason_name, origin,
			actor_name, note, fault_id::text, started_at, ended_at FROM downtimes WHERE id = $1::uuid`, id).
		Scan(&infra, &reason, &name, &origin, &actor, &note, &faultID, &start, &end))
	if infra != f.infra || reason != f.dtReason || name != "Luftmangel "+f.tag || origin != "sync" ||
		faultID != nil || !start.Equal(begin) || end != nil || actor != "Huber" || !strings.HasPrefix(note, "Zeile "+f.tag) {
		t.Fatalf("Stillstand: %s %s %q %s %q %q %v %v %v", infra, reason, name, origin, actor, note, faultID, start, end)
	}
	if n := f.count(`SELECT count(*) FROM record_history WHERE ref_type = 'downtime' AND ref_id = $1 AND action = 'sync_origin'`, id); n != 1 {
		t.Errorf("Herkunftseintrag: %d", n)
	}
	if r = f.run(RunOptions{}); r.Changed != 0 || r.Failed != 0 {
		t.Fatalf("zweiter Lauf: %+v", r)
	}
	// Beginn geändert: nachgeführt.
	f.ff.set(1, "Beginn", begin.Add(-10*time.Minute))
	if r = f.run(RunOptions{}); r.Changed != 1 || r.Failed != 0 {
		t.Fatalf("Lauf mit Änderung: %+v", r)
	}
	must(t, pool.QueryRow(ctx, `SELECT started_at FROM downtimes WHERE id = $1::uuid`, id).Scan(&start))
	if !start.Equal(begin.Add(-10 * time.Minute)) {
		t.Errorf("Beginn nicht nachgeführt: %v", start)
	}
	// Zweiter laufender Stillstand an derselben Anlage: Zeilenfehler, nichts angelegt.
	f.put(2, "D", int64(7), nil, begin)
	if r = f.run(RunOptions{}); r.New != 0 || r.Failed != 1 {
		t.Fatalf("Lauf zweiter Stillstand: %+v", r)
	}
	if l2 := f.link(k(2)); l2.RefID != nil || !strings.Contains(l2.LastError, "läuft schon") {
		t.Fatalf("Verknüpfung Zeile 2: %+v", l2)
	}

	// Ende setzen und wieder öffnen (Stillstand-Speicher in der Transaktion).
	st := stillstand.NewStore(pool)
	tx, err := pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	e := begin.Add(time.Hour)
	must(t, st.SetEndTx(ctx, tx, id, &e, systemUser))
	other, err := st.CreateTx(ctx, tx, stillstand.SyncInput{InfraID: f.infra, ReasonName: "Test", Start: begin.Add(2 * time.Hour)})
	must(t, err)
	if err := st.SetEndTx(ctx, tx, id, nil, systemUser); !errors.Is(err, stillstand.ErrAlreadyRunning) {
		t.Fatalf("Wieder öffnen bei laufendem: %v", err)
	}
	// Die Transaktion bleibt benutzbar (Sicherungspunkt).
	var n int
	must(t, tx.QueryRow(ctx, `SELECT count(*) FROM downtimes WHERE id IN ($1::uuid, $2::uuid)`, id, other).Scan(&n))
	if n != 2 {
		t.Fatalf("%d Stillstände in der Transaktion", n)
	}
	if _, err := st.CreateTx(ctx, tx, stillstand.SyncInput{InfraID: f.infra, Start: begin}); !errors.Is(err, stillstand.ErrAlreadyRunning) {
		t.Fatalf("zweiter laufender: %v", err)
	}
	must(t, tx.QueryRow(ctx, `SELECT count(*) FROM downtimes WHERE id = $1::uuid AND ended_at IS NOT NULL`, id).Scan(&n))
	if n != 1 {
		t.Fatal("Ende nicht gesetzt")
	}
}
