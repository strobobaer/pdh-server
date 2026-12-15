package web

import (
	"testing"

	"pdh/internal/modules/maintenance"
)

// Mit Karte am Leitstand oder Terminal gibt es keine Sitzung: der Verweis muss
// dann auf den Dienst selbst zeigen, sonst auf den PDH-Rahmen.
func TestServiceLinksForSteps(t *testing.T) {
	list := []uiService{
		{ID: "a", Name: "Grafana", URL: "https://grafana.example.org", Embed: true},
		{ID: "b", Name: "Wiki", URL: "https://wiki.example.org"},
		{ID: "c", Name: "Ohne Verweis", URL: "https://x.example.org"},
	}
	steps := []*maintenance.TaskStep{{ServiceID: "a"}, {ServiceID: "b"}, {ServiceID: "unsichtbar"}, {}, nil}

	got := serviceLinksFor(list, steps, "pdh.example.org", false)
	if len(got) != 2 || got["a"].Href != "/dienste/a" || got["b"].Href != "https://wiki.example.org" {
		t.Fatalf("mit Sitzung: %#v", got)
	}
	got = serviceLinksFor(list, steps, "pdh.example.org", true)
	if len(got) != 2 || got["a"].Href != "https://grafana.example.org" {
		t.Fatalf("mit Karte: %#v", got)
	}
}
