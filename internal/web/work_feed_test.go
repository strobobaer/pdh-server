package web

import "testing"

func TestFeedSplitCause(t *testing.T) {
	got := feedSplitCause("Lösung", "08.12.2026 10:15 Anna Muster: Lager getauscht\nzweite Zeile\n\nohne Kopf\n\n  \n")
	if len(got) != 2 {
		t.Fatalf("%d Einträge: %+v", len(got), got)
	}
	if got[0].When != "08.12.2026 10:15" || got[0].Who != "Anna Muster" || got[0].Text != "Lager getauscht\nzweite Zeile" || got[0].Part != "Lösung" {
		t.Errorf("Eintrag 1: %+v", got[0])
	}
	if got[1].Who != "" || got[1].Text != "ohne Kopf" {
		t.Errorf("Eintrag 2: %+v", got[1])
	}
	if len(feedSplitCause("Ursache", "  ")) != 0 {
		t.Error("leerer Text ergibt Einträge")
	}
}
