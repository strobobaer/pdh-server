package web

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// Baum der Stillstände: Blätter an ihrer Anlage, Chips zählen, Filter bleiben in jedem Verweis,
// in der Auswertung filtern die Knoten die Auswertung, ein Blatt führt in die Liste.
func TestDowntimeTree(t *testing.T) {
	end := time.Now()
	entries := []downtimeEntry{
		{ID: "e1", InfraID: "a1", Reason: "Material fehlt", Start: end.Add(-time.Hour)},
		{ID: "e2", InfraID: "a1", Reason: "Kein Personal", Start: end.Add(-2 * time.Hour), End: &end},
	}
	places := labPlaces{Infra: []InfraNodeView{{ID: "a1", Name: "Presse", Path: "Presse"}}, Path: map[string]string{"a1": "Presse"}}
	q := url.Values{"days": {"30"}, "work": {"0"}}
	v := buildDowntimeTree(downtimeTreeInput{Places: places, Entries: entries, Report: true, Query: q, Lang: "de"})
	if v.Total != 2 || len(v.Nodes) != 1 || len(v.Nodes[0].Leaves) != 2 {
		t.Fatalf("Baum: %+v", v.Nodes)
	}
	if v.Chips[1].Count != 1 || v.Chips[2].Count != 1 {
		t.Errorf("Chips: %+v", v.Chips)
	}
	node, leaf := v.Nodes[0].URL, v.Nodes[0].Leaves[0].URL
	for _, want := range []string{"tab=report", "infra=a1", "days=30", "work=0"} {
		if !strings.Contains(node, want) {
			t.Errorf("Knoten ohne %q: %s", want, node)
		}
	}
	if strings.Contains(leaf, "tab=") || !strings.Contains(leaf, "open=e1") || !strings.Contains(leaf, "days=30") {
		t.Errorf("Blatt: %s", leaf)
	}
	// Status-Filter und Suche wirken nur in der Liste – die Auswertung führt dorthin
	if strings.Contains(v.Chips[1].URL, "tab=") || !strings.Contains(v.Chips[1].URL, "status=laufend") {
		t.Errorf("Chip: %s", v.Chips[1].URL)
	}
	for _, p := range v.Hidden {
		if p.Name == "tab" && p.Value != "list" {
			t.Errorf("Suche bleibt in der Auswertung: %+v", p)
		}
	}
	if got := downtimeSearch(entries, "personal"); len(got) != 1 || got[0].ID != "e2" {
		t.Errorf("Suche: %+v", got)
	}
}
