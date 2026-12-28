package energie

import (
	"context"
	"errors"
	"testing"
)

// Vorschlag prüfen und übernehmen: CheckVersion schreibt nichts, SaveVersion mit
// Expect weist ab, sobald sich Messstelle oder Bezüge geändert haben.
func TestCheckVersionWritesNothing(t *testing.T) {
	pool, s, infra := versionEnv(t)
	ctx := context.Background()
	a, _ := source(t, pool, s, infra, KindCounter, 1, "100", m0)
	b, _ := source(t, pool, s, infra, KindCounter, 1, "50", m0)
	ak, bk := keyOf(t, s, a), keyOf(t, s, b)
	v, _ := virtual(t, s, infra, KindCounter, "["+ak+"]")
	in := VersionInput{MeterID: v, Formula: "[" + ak + "]+[" + bk + "]", ValidFrom: ymd(2026, 12, 1)}

	c, err := s.CheckVersion(ctx, in)
	must(t, err)
	if c.OldFormula != "["+ak+"]" || c.Unchanged || c.NextFrom != nil || c.Stand.Meter == "" || c.Stand.Refs == "" {
		t.Errorf("Prüfung: %+v", c)
	}
	if n := len(versionsOf(t, s, v)); n != 1 {
		t.Fatalf("die Prüfung hat geschrieben: %d Fassungen", n)
	}
	for _, day := range []int{14, 15} { // gestern und heute – auch mit Recalc nie
		_, err := s.CheckVersion(ctx, VersionInput{MeterID: v, Formula: in.Formula, ValidFrom: ymd(2026, 11, day), Recalc: true})
		if !errors.Is(err, ErrPastDate) {
			t.Errorf("%d.11.: %v, erwartet ErrPastDate", day, err)
		}
	}
	if c, err := s.CheckVersion(ctx, VersionInput{MeterID: v, Formula: "[" + ak + "]", ValidFrom: ymd(2026, 12, 1)}); err != nil || !c.Unchanged {
		t.Errorf("gleiche Formel: %+v %v", c, err)
	}
}

func TestSaveVersionExpect(t *testing.T) {
	pool, s, infra := versionEnv(t)
	ctx := context.Background()
	a, _ := source(t, pool, s, infra, KindCounter, 1, "100", m0)
	b, _ := source(t, pool, s, infra, KindCounter, 1, "50", m0)
	ak, bk := keyOf(t, s, a), keyOf(t, s, b)
	v, _ := virtual(t, s, infra, KindCounter, "["+ak+"]")
	in := func(day int, f string) VersionInput {
		return VersionInput{MeterID: v, Formula: f, ValidFrom: ymd(2026, 12, day)}
	}
	first, second := in(1, "["+ak+"]+["+bk+"]"), in(10, "["+ak+"]*2")
	c1, err := s.CheckVersion(ctx, first)
	must(t, err)
	c2, err := s.CheckVersion(ctx, second)
	must(t, err)

	first.Expect = &c1.Stand
	res, err := s.SaveVersion(ctx, first, "")
	must(t, err)
	second.Expect = &c2.Stand
	if _, err := s.SaveVersion(ctx, second, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("veralteter Stand: %v", err)
	}
	now, err := s.Stands(ctx, []VersionInput{second, {MeterID: "00000000-0000-7000-8000-000000000001"}})
	must(t, err)
	if now[0] == c2.Stand || now[1] != (Stand{}) {
		t.Errorf("Stand nach dem Speichern: %+v", now)
	}
	second.Expect = &now[0]
	_, err = s.SaveVersion(ctx, second, "")
	must(t, err)

	// Geplante Fassung ändern: bisher = diese Fassung, danach gilt die nächste.
	edit := in(2, "["+bk+"]")
	edit.VersionID = res.Version.ID
	c, err := s.CheckVersion(ctx, edit)
	must(t, err)
	if c.OldFormula != first.Formula || !c.OldFrom.Equal(first.ValidFrom) || c.NextFrom == nil || !c.NextFrom.Equal(second.ValidFrom) {
		t.Errorf("Änderung einer geplanten Fassung: %+v", c)
	}
	planned, err := s.PlannedVersions(ctx)
	must(t, err)
	if p := planned[v]; len(p) != 2 || p[0].ID != res.Version.ID || p[1].Formula != second.Formula {
		t.Errorf("geplante Fassungen: %+v", p)
	}
}

// Der Tageswechsel stellt die geltende Formel um – das macht einen Vorschlag nicht alt.
// Eine unter gleicher Kennung ersetzte Bezugsmessstelle dagegen schon.
func TestStandSurvivesMidnightNotSwappedRef(t *testing.T) {
	pool, s, infra := versionEnv(t)
	ctx := context.Background()
	a, _ := source(t, pool, s, infra, KindCounter, 1, "100", m0)
	b, _ := source(t, pool, s, infra, KindCounter, 1, "50", m0)
	ak, bk := keyOf(t, s, a), keyOf(t, s, b)
	v, _ := virtual(t, s, infra, KindCounter, "["+ak+"]")
	_, err := s.SaveVersion(ctx, VersionInput{MeterID: v, Formula: "[" + ak + "]*3", ValidFrom: ymd(2026, 11, 16)}, "")
	must(t, err)
	in := VersionInput{MeterID: v, Formula: "[" + ak + "]+[" + bk + "]", ValidFrom: ymd(2026, 12, 1)}
	before, err := s.CheckVersion(ctx, in)
	must(t, err)
	_, err = s.ApplyVersions(ctx, m0.AddDate(0, 0, 1))
	must(t, err)
	after, err := s.CheckVersion(ctx, in)
	must(t, err)
	if before.Stand != after.Stand {
		t.Error("der Tageswechsel darf den Stand nicht ändern")
	}
	must(t, s.Delete(ctx, b))
	_, err = s.Save(ctx, &Meter{Key: bk, Name: "Ersatz", InfraID: infra, Kind: KindCounter, Active: true}, "")
	must(t, err)
	in.Expect = &before.Stand
	if _, err := s.SaveVersion(ctx, in, ""); !errors.Is(err, ErrStale) {
		t.Errorf("anderer Zähler unter derselben Kennung: %v", err)
	}
}

// Alles, was das Ergebnis der neuen Formel ändert, macht den Vorschlag alt: Einheit, Faktor, Quelle
// und aktiv an der Messstelle und an den Bezügen, auch mittelbar, samt Fassungen der Bezüge.
func TestStandCoversMeterAndRefs(t *testing.T) {
	pool, s, infra := versionEnv(t)
	ctx := context.Background()
	a, _ := source(t, pool, s, infra, KindCounter, 1, "100", m0)
	_, otherMap := newMapping(t, pool, infra)
	mid, mk := virtual(t, s, infra, KindCounter, "["+keyOf(t, s, a)+"]")
	top, tk := virtual(t, s, infra, KindCounter, "["+mk+"]")
	v, _ := virtual(t, s, infra, KindCounter, "1")
	in := VersionInput{MeterID: v, Formula: "[" + tk + "]", ValidFrom: ymd(2026, 12, 1)}
	stand := func() Stand {
		t.Helper()
		c, err := s.CheckVersion(ctx, in)
		must(t, err)
		return c.Stand
	}
	last := stand()
	if stand() != last {
		t.Fatal("ohne Änderung ein anderer Stand")
	}
	changed := func(what string) {
		t.Helper()
		now := stand()
		if now == last {
			t.Errorf("%s: Stand unverändert", what)
		}
		last = now
	}
	for name, id := range map[string]string{"Messstelle": v, "Bezug": top, "mittelbarer Bezug": mid, "Quelle des Bezugs": a} {
		for _, set := range []string{"unit = 'MWh'", "factor = 7", "active = NOT active"} {
			_, err := pool.Exec(ctx, `UPDATE energy_meters SET `+set+` WHERE id = $1::uuid`, id)
			must(t, err)
			changed(name + ": " + set)
		}
	}
	_, err := pool.Exec(ctx, `UPDATE energy_meters SET import_mapping_id = $2::uuid WHERE id = $1::uuid`, a, otherMap)
	must(t, err)
	changed("andere Zuordnung")
	_, err = s.SaveVersion(ctx, VersionInput{MeterID: mid, Formula: "2", ValidFrom: ymd(2026, 12, 20)}, "")
	must(t, err)
	changed("geplante Fassung am mittelbaren Bezug")
}
