//go:build integration

// Erweiterte Korrektur einer Zeile der Betriebsmittelausgabe: Person, Kostenstelle, Anlage. Kein
// Bestand, keine Bewegung; die alte Zeile bleibt als ersetzt stehen.
package inventory

import (
	"context"
	"errors"
	"testing"
)

// row: die gültige Zeile zu einer Bewegung.
func (e *bmEnv) row(t *testing.T, move string) (id, person, kst string) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT id::text, person_id::text, COALESCE(cost_center_id::text, '')
		FROM bm_issues_valid WHERE movement_id = $1::uuid`, move).Scan(&id, &person, &kst); err != nil {
		t.Fatal(err)
	}
	return
}

func (e *bmEnv) correct(id, person, kst, reason string) error {
	return e.svc.BMCorrect(context.Background(), id, BMCorrection{PersonID: person, CostCenterID: kst, Reason: reason}, e.uid, nil)
}

func TestBMCorrectPersonAndCostCenter(t *testing.T) {
	e := newBMEnv(t)
	other := e.person(t, "bmneu")
	e.put(t, e.part, e.n1, 5)
	out := e.bm(t, BMIssue, 2, e.kst)
	moves := e.moveCount(t, e.part)
	id, _, _ := e.row(t, out.Move.ID)

	if err := e.correct(id, other, e.kst, " "); !errors.Is(err, ErrBMCorrectReason) {
		t.Errorf("ohne Grund: %v", err)
	}
	if err := e.correct(id, e.who, e.kst, "nichts geändert"); !errors.Is(err, ErrBMCorrectNothing) {
		t.Errorf("ohne Änderung: %v", err)
	}
	denied := errors.New("kein Recht")
	var gotPart, gotNode string
	err := e.svc.BMCorrect(context.Background(), id, BMCorrection{PersonID: other, CostCenterID: e.kst, Reason: "falsche Person"}, e.uid,
		func(part, node string) error { gotPart, gotNode = part, node; return denied })
	if !errors.Is(err, denied) || gotPart != e.part || gotNode != e.n1 {
		t.Errorf("Prüfung: %v (%s %s)", err, gotPart, gotNode)
	}
	if err := e.correct(id, other, e.kst2, "falsche Person"); err != nil {
		t.Fatal(err)
	}
	nid, person, kst := e.row(t, out.Move.ID)
	if nid == id || person != other || kst != e.kst2 {
		t.Errorf("neue Zeile: %s %s %s", nid, person, kst)
	}
	// Menge, Preis, Kosten und Bestand bleiben; keine neue Bewegung
	got := e.text(t, `SELECT qty::text || ' ' || unit_price::text || ' ' || cost::text FROM bm_issues_valid WHERE id = $1::uuid`, nid)
	if got != "2.000 1.99 3.98" || e.moveCount(t, e.part) != moves {
		t.Errorf("Werte %q, Bewegungen %d (vorher %d)", got, e.moveCount(t, e.part), moves)
	}
	e.wantStock(t, "nach der Berichtigung", e.part, e.n1, 3)
	old := e.text(t, `SELECT o.person_id::text || ' ' || o.superseded_by::text || ' ' || o.superseded_reason
		FROM bm_issues n JOIN bm_issues o ON o.id = n.replaces_id WHERE n.id = $1::uuid AND o.superseded_at IS NOT NULL`, nid)
	if old != e.who+" "+e.uid+" falsche Person" {
		t.Errorf("alte Zeile: %q", old)
	}
	e.wantOpen(t, "alte Person", 0, 0)
	// die ersetzte Zeile lässt sich nicht noch einmal berichtigen
	if err := e.correct(id, e.who, e.kst, "nochmal"); !errors.Is(err, ErrBMCorrectGone) {
		t.Errorf("ersetzte Zeile: %v", err)
	}
	// zurück (zweite Berichtigung derselben Bewegung) und dann Storno: trifft die gültige Zeile
	if err := e.correct(nid, e.who, e.kst, "doch richtig"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.storno(out.Move.ID); err != nil {
		t.Fatal(err)
	}
	e.wantOpen(t, "nach dem Storno", 0, 0)
	last := e.text(t, `SELECT id::text FROM bm_issues WHERE movement_id = $1::uuid AND superseded_at IS NULL`, out.Move.ID)
	if err := e.correct(last, other, e.kst, "nach dem Storno"); !errors.Is(err, ErrBMCorrectGone) {
		t.Errorf("stornierte Zeile: %v", err)
	}
}

func TestBMCorrectRefused(t *testing.T) {
	e := newBMEnv(t)
	other := e.person(t, "bmneu")
	gone := e.person(t, "bmweg")
	if _, err := e.pool.Exec(context.Background(), `UPDATE users SET active = false WHERE id = $1::uuid`, gone); err != nil {
		t.Fatal(err)
	}
	e.put(t, e.part, e.n1, 5)
	out := e.bm(t, BMIssue, 2, e.kst)
	ret := e.bm(t, BMReturn, 1, e.kst)
	outID, _, _ := e.row(t, out.Move.ID)
	retID, _, _ := e.row(t, ret.Move.ID)

	for name, err := range map[string]error{
		"Ausgabe auf andere Person":          e.correct(outID, other, e.kst, "Korrektur"),
		"Ausgabe auf andere Kostenstelle":    e.correct(outID, e.who, e.kst2, "Korrektur"),
		"Rückgabe auf Person ohne Ausgabe":   e.correct(retID, other, e.kst, "Korrektur"),
		"Rückgabe auf Ziel ohne Ausgabe":     e.correct(retID, e.who, e.kst2, "Korrektur"),
	} {
		if !errors.Is(err, ErrBMCorrectReturned) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := e.correct(outID, gone, e.kst, "Korrektur"); err == nil || errors.Is(err, ErrBMCorrectReturned) {
		t.Errorf("inaktive Person: %v", err)
	}
	e.wantOpen(t, "nach den Ablehnungen", 1, 1.99)
}

// Die Anlage geht vor: hat sie eine Kostenstelle, gilt diese, sonst die gewählte.
func TestBMCorrectPlantCostCenter(t *testing.T) {
	e := newBMEnv(t)
	e.put(t, e.part, e.n1, 5)
	with := e.text(t, `INSERT INTO infrastructure (name, type, cost_center_id) VALUES ('BMK ' || gen_random_uuid()::text, 'plant', $1::uuid) RETURNING id::text`, e.kst2)
	without := e.text(t, `INSERT INTO infrastructure (name, type) VALUES ('BMO ' || gen_random_uuid()::text, 'plant') RETURNING id::text`)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = ANY($1::uuid[])`, []string{with, without})
	})
	out := e.bm(t, BMIssue, 1, e.kst)
	for _, c := range []struct{ infra, chosen, want string }{{with, e.kst, e.kst2}, {without, e.kst, e.kst}} {
		id, _, _ := e.row(t, out.Move.ID)
		if err := e.svc.BMCorrect(context.Background(), id, BMCorrection{PersonID: e.who, CostCenterID: c.chosen, InfraID: c.infra, Reason: "andere Anlage"}, e.uid, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, kst := e.row(t, out.Move.ID); kst != c.want {
			t.Errorf("Kostenstelle %s, erwartet %s", kst, c.want)
		}
	}
}
