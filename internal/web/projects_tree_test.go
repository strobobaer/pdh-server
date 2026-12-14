package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestBuildProjectTree(t *testing.T) {
	places := labPlaces{Infra: []InfraNodeView{{ID: "a1", Name: "Presse"}}, Path: map[string]string{"a1": "Presse"},
		Hidden: map[string]bool{}, Depts: map[string]string{}}
	views := []ProjectView{
		{ID: "p1", Name: "Umbau", Status: "active", InfraID: "a1"},
		{ID: "p2", Name: "Neubau", Status: "planning"},
	}
	q := url.Values{"tag": {"t1"}, "q": {"bau"}}
	v := buildProjectTree(projectTreeInput{Places: places, Projects: views, Query: q, Lang: "de", SelID: "p2"})
	if v.Total != 2 || v.NoInfra == nil {
		t.Fatalf("Total = %d, Gruppe ohne Anlage %v", v.Total, v.NoInfra)
	}
	var out strings.Builder
	for _, n := range append(v.Nodes, *v.NoInfra) {
		out.WriteString(n.Name + ";")
		for _, l := range n.Leaves {
			out.WriteString(l.Title + "=" + l.URL + ";")
		}
	}
	for _, want := range []string{"Presse", "Umbau", "Ohne Anlage", "Neubau", "tag=t1", "q=bau", "open=p1", "ort=ohne"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("Baum ohne %q: %s", want, out.String())
		}
	}
}

func TestProjectKeepFiltersAndMatch(t *testing.T) {
	r := httptest.NewRequest("POST", "/projects/x/members", nil)
	r.Header.Set("Referer", "http://"+r.Host+"/projects/x?status=active&ort=a1&create=1")
	got := projectKeepFilters(r, "/projects/x")
	if !strings.Contains(got, "status=active") || !strings.Contains(got, "ort=a1") || strings.Contains(got, "create") {
		t.Errorf("Filter nicht uebernommen: %s", got)
	}
	r.Header.Set("Referer", "http://fremd.example/projects?status=active")
	if got := projectKeepFilters(r, "/projects/x"); got != "/projects/x" {
		t.Errorf("fremder Referer uebernommen: %s", got)
	}
	v := ProjectView{Name: "Umbau Halle", Description: "Presse"}
	if !projectMatches(v, "halle") || !projectMatches(v, "PRESSE") || projectMatches(v, "kran") {
		t.Error("Suche in Name und Beschreibung")
	}
}
