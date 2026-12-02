package extsync

import (
	"context"
	"testing"
)

// Zuständigkeit nach Kategorie (0.82.101, Entwurf Abschnitt 4, Festlegung 10):
// der Auslöser an record_categories füllt leere Felder (nie überschreiben, still
// im Abgleich), der Abgleich rechnet vor dem Anlegen (Zuordnungsliste vor
// Kategorie vor Anlagenverantwortlichem) und das rückwirkende Anwenden füllt
// leere Felder bestehender Vorgänge nach.

// assignFix: Personen, Gruppe, Kategorien und eine Anlage mit Verantwortlichem.
type assignFix struct {
	*inFix
	p, q, r, x string // Personen: Kategorie, Zuordnungsliste, Anlage, von Hand
	g          string // Gruppe
	catA, catB string // Kategorie A (Gruppe G, Person P), B (nichts)
	infra      string
}

func newAssignFix(t *testing.T) *assignFix {
	t.Helper()
	info := fakeMeldungenInfo(true)
	info.Columns = append(info.Columns, Column{Name: "Kat", Type: "nvarchar", Nullable: true},
		Column{Name: "Anl", Type: "nvarchar", Nullable: true})
	maps := append(stdMaps(RefTicket),
		FieldMap{ForeignColumn: "Kat", PDHField: "category_id", Direction: DirIn, Position: 4},
		FieldMap{ForeignColumn: "Anl", PDHField: "infrastructure_id", Direction: DirIn, Position: 5})
	f := newInFix(t, fixOpt{target: RefTicket, info: info, maps: maps})
	a := &assignFix{inFix: f}
	ctx := context.Background()
	pool := f.sf.pool
	user := func(name string) string {
		var id string
		must(t, pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
			VALUES ($1::text, $1::text || '@x', 'x', $2, 'Zust', '', '') RETURNING id::text`, name+f.tag, name).Scan(&id))
		return id
	}
	a.p, a.q, a.r, a.x = user("pia"), user("quirin"), user("rolf"), user("xaver")
	must(t, pool.QueryRow(ctx, `INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "Gruppe G "+f.tag).Scan(&a.g))
	must(t, pool.QueryRow(ctx, `INSERT INTO categories (name, assign_group_id, assign_user_id) VALUES ($1, $2::uuid, $3::uuid) RETURNING id::text`,
		"KatA"+f.tag, a.g, a.p).Scan(&a.catA))
	must(t, pool.QueryRow(ctx, `INSERT INTO categories (name) VALUES ($1) RETURNING id::text`, "KatB"+f.tag).Scan(&a.catB))
	must(t, pool.QueryRow(ctx, `INSERT INTO infrastructure (name, type, responsible_to) VALUES ($1, 'plant', $2::uuid) RETURNING id::text`,
		"Zust-Anlage "+f.tag, a.r).Scan(&a.infra))
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM record_categories WHERE category_id IN ($1::uuid, $2::uuid)`, a.catA, a.catB)
		_, _ = pool.Exec(c, `DELETE FROM record_history WHERE ref_type IN ('ticket', 'fault') AND ref_id IN (
			SELECT id FROM tickets WHERE title LIKE '%' || $1 UNION SELECT id FROM faults WHERE title LIKE '%' || $1)`, " "+f.tag)
		_, _ = pool.Exec(c, `DELETE FROM record_change_queue WHERE record_id IN (SELECT id FROM tickets WHERE title LIKE '%' || $1)`, " "+f.tag)
		_, _ = pool.Exec(c, `DELETE FROM tickets WHERE title LIKE '%' || $1`, " "+f.tag)
		_, _ = pool.Exec(c, `DELETE FROM faults WHERE title LIKE '%' || $1`, " "+f.tag)
		_, _ = pool.Exec(c, `DELETE FROM categories WHERE id IN ($1::uuid, $2::uuid)`, a.catA, a.catB)
		_, _ = pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, a.infra)
		_, _ = pool.Exec(c, `DELETE FROM user_groups WHERE id = $1::uuid`, a.g)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id IN ($1::uuid, $2::uuid, $3::uuid, $4::uuid)`, a.p, a.q, a.r, a.x)
	})
	return a
}

// ticket legt ein Ticket ohne Zuständigkeit direkt an (wie ein Formular).
func (a *assignFix) ticket(title string, assignedTo any) string {
	a.t.Helper()
	var id string
	must(a.t, a.sf.pool.QueryRow(context.Background(), `INSERT INTO tickets (title, description, priority, status, created_by, assigned_to)
		VALUES ($1, '', 'medium', 'open', $2::uuid, $3::uuid) RETURNING id::text`, a.title(title), a.x, assignedTo).Scan(&id))
	return id
}

// people: Gruppe, Person und Verantwortliche eines Tickets ("" = leer).
func (a *assignFix) people(id string) (group, assigned, responsible string) {
	a.t.Helper()
	must(a.t, a.sf.pool.QueryRow(context.Background(), `SELECT COALESCE(assigned_group_id::text, ''), COALESCE(assigned_to::text, ''),
		COALESCE(responsible_to::text, '') FROM tickets WHERE id = $1::uuid`, id).Scan(&group, &assigned, &responsible))
	return
}

func (a *assignFix) addCategory(id, cat string) {
	a.t.Helper()
	_, err := a.sf.pool.Exec(context.Background(), `INSERT INTO record_categories (module, record_id, category_id, created_by)
		VALUES ('ticket', $1::uuid, $2::uuid, $3::uuid)`, id, cat, a.x)
	must(a.t, err)
}

func TestCategoryAssignFillsEmpty(t *testing.T) {
	a := newAssignFix(t)
	id := a.ticket("leer", nil)
	a.addCategory(id, a.catA)
	g, p, _ := a.people(id)
	if g != a.g || p != a.p {
		t.Fatalf("Gruppe %q Person %q, erwartet %q %q", g, p, a.g, a.p)
	}
	h := a.history(id, "assign")
	if len(h) != 1 || h[0].msg != "Zuständigkeit aus Kategorie „KatA"+a.tag+"“" {
		t.Fatalf("Verlauf: %+v", h)
	}
	// Kategorie ohne Angaben: nichts geändert, kein weiterer Eintrag.
	id2 := a.ticket("ohne", nil)
	a.addCategory(id2, a.catB)
	if g, p, _ := a.people(id2); g != "" || p != "" {
		t.Fatalf("Kategorie ohne Angaben hat gesetzt: %q %q", g, p)
	}
	if h := a.history(id2, "assign"); len(h) != 0 {
		t.Fatalf("Verlauf ohne Änderung: %+v", h)
	}
}

func TestCategoryAssignNeverOverwrites(t *testing.T) {
	a := newAssignFix(t)
	id := a.ticket("hand", a.x)
	a.addCategory(id, a.catA)
	g, p, _ := a.people(id)
	if p != a.x || g != a.g {
		t.Fatalf("Person %q (erwartet %q bleibt), Gruppe %q (erwartet %q)", p, a.x, g, a.g)
	}
	// Alles schon gefüllt: kein Verlaufseintrag.
	id2 := a.ticket("voll", a.x)
	_, err := a.sf.pool.Exec(context.Background(), `UPDATE tickets SET assigned_group_id = $2::uuid WHERE id = $1::uuid`, id2, a.g)
	must(t, err)
	a.addCategory(id2, a.catA)
	if h := a.history(id2, "assign"); len(h) != 0 {
		t.Fatalf("Verlauf, obwohl nichts gefüllt wurde: %+v", h)
	}
}

func TestCategoryAssignSilentInSync(t *testing.T) {
	a := newAssignFix(t)
	ctx := context.Background()
	id := a.ticket("still", nil)
	_, err := a.sf.pool.Exec(ctx, `DELETE FROM record_change_queue WHERE record_id = $1::uuid`, id)
	must(t, err)
	tx, err := a.sf.pool.Begin(ctx)
	must(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`)
	must(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ('ticket', $1::uuid, $2::uuid)`, id, a.catA)
	must(t, err)
	must(t, tx.Commit(ctx))
	if g, _, _ := a.people(id); g != a.g {
		t.Fatalf("Gruppe %q, erwartet %q", g, a.g)
	}
	if n := a.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid`, id); n != 0 {
		t.Fatalf("%d Änderungshinweise trotz sync_silent", n)
	}
	// Ohne Stille gibt es den Hinweis (Gegenprobe).
	id2 := a.ticket("laut", nil)
	_, err = a.sf.pool.Exec(ctx, `DELETE FROM record_change_queue WHERE record_id = $1::uuid`, id2)
	must(t, err)
	a.addCategory(id2, a.catA)
	if n := a.count(`SELECT count(*) FROM record_change_queue WHERE record_id = $1::uuid AND kind = 'update'`, id2); n != 1 {
		t.Fatalf("%d Änderungshinweise ohne Stille, erwartet 1", n)
	}
}

// setEntry ordnet die Nummer einer Kategorie zu, mit Person der Zuordnungsliste.
func (a *assignFix) setEntry(key, cat string, user any) {
	a.t.Helper()
	ctx := context.Background()
	must(a.t, a.s.SetMapEntry(ctx, a.inFix.p.ID, KindCategory, key, cat))
	_, err := a.sf.pool.Exec(ctx, `UPDATE sync_map_entries SET assign_user_id = $3::uuid
		WHERE profile_id = $1::uuid AND kind = 'category' AND foreign_key = $2`, a.inFix.p.ID, key, user)
	must(a.t, err)
}

func (a *assignFix) katRow(nr int64, kat string) {
	a.ff.put(map[string]any{"Nr": nr, "Titel": a.title("Z" + kat), "Beschreibung": "Text", "Prio": "hoch", "Zustand": "offen",
		"Kat": kat, "Anl": "A1"})
}

func TestSyncAssignOrder(t *testing.T) {
	a := newAssignFix(t)
	ctx := context.Background()
	must(t, a.s.SetMapEntry(ctx, a.inFix.p.ID, KindAsset, "A1", a.infra))
	a.setEntry("1", a.catA, a.q) // Zuordnungsliste: Person Q
	a.setEntry("2", a.catA, nil) // nur Kategorie: Person P
	a.setEntry("3", a.catB, nil) // weder noch: Anlagenverantwortlicher R bleibt
	must(t, a.s.SetMapEntry(ctx, a.inFix.p.ID, KindCategory, "4", a.catA))
	_, err := a.sf.pool.Exec(ctx, `UPDATE categories SET responsible_user_id = $2::uuid WHERE id = $1::uuid`, a.catA, a.p)
	must(t, err)
	_, err = a.sf.pool.Exec(ctx, `UPDATE sync_map_entries SET responsible_user_id = $3::uuid
		WHERE profile_id = $1::uuid AND kind = 'category' AND foreign_key = $2`, a.inFix.p.ID, "4", a.q)
	must(t, err)
	for nr, kat := range map[int64]string{1: "1", 2: "2", 3: "3", 4: "4"} {
		a.katRow(nr, kat)
	}
	if r := a.mustRun(); r.New != 4 {
		t.Fatalf("Lauf: %+v", r)
	}
	type want struct{ g, p, r string }
	for key, w := range map[string]want{
		k(1): {a.g, a.q, a.p}, // Liste vor Kategorie; Verantwortliche aus der Kategorie vor der Anlage
		k(2): {a.g, a.p, a.p}, // Kategorie
		k(3): {"", "", a.r},   // Anlagenverantwortlicher
		k(4): {a.g, a.p, a.q}, // Verantwortliche der Liste vor der Kategorie
	} {
		id := *a.link(key).RefID
		g, p, r := a.people(id)
		if g != w.g || p != w.p || r != w.r {
			t.Errorf("%s: Gruppe %q Person %q Verantwortliche %q, erwartet %q %q %q", key, g, p, r, w.g, w.p, w.r)
		}
	}
}

func TestRetroReassigns(t *testing.T) {
	a := newAssignFix(t)
	ctx := context.Background()
	// Kategorie B hat zunächst nichts; beide Tickets kommen ohne Zuständigkeit.
	must(t, a.s.SetMapEntry(ctx, a.inFix.p.ID, KindCategory, "B", a.catB))
	a.katRow(1, "B")
	a.katRow(2, "B")
	if r := a.mustRun(); r.New != 2 {
		t.Fatalf("erster Lauf: %+v", r)
	}
	id1, id2 := *a.link(k(1)).RefID, *a.link(k(2)).RefID
	a.pdhUpdate(id2, "assigned_group_id = $2::uuid", a.g) // von Hand zugewiesen
	var other string
	must(t, a.sf.pool.QueryRow(ctx, `INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "Gruppe H "+a.tag).Scan(&other))
	t.Cleanup(func() {
		_, _ = a.sf.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, other)
	})
	_, err := a.sf.pool.Exec(ctx, `UPDATE categories SET assign_group_id = $2::uuid WHERE id = $1::uuid`, a.catB, other)
	must(t, err)
	a.clearQueue([]string{id1, id2})

	pv := a.retro(true)
	if pv.Retro.Reassigned != 1 {
		t.Fatalf("Vorschau: %+v", pv.Retro)
	}
	if g, _, _ := a.people(id1); g != "" {
		t.Fatalf("Vorschau hat geschrieben: %q", g)
	}
	r := a.retro(false)
	if r.Retro.Reassigned != 1 {
		t.Fatalf("Ausführung: %+v", r.Retro)
	}
	if g, _, _ := a.people(id1); g != other {
		t.Fatalf("Ticket 1: Gruppe %q, erwartet %q", g, other)
	}
	if g, _, _ := a.people(id2); g != a.g {
		t.Fatalf("Ticket 2 überschrieben: %q", g)
	}
	if n := a.queued([]string{id1, id2}); n != 0 {
		t.Fatalf("%d Änderungshinweise beim rückwirkenden Anwenden", n)
	}
	// Zweites Mal: nichts mehr zu tun.
	if r := a.retro(true); r.Retro.Reassigned != 0 {
		t.Fatalf("zweite Vorschau: %+v", r.Retro)
	}
}
