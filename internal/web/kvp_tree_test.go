package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestBuildKVPTree(t *testing.T) {
	places := labPlaces{Infra: []InfraNodeView{{ID: "a1", Name: "Presse"}}, Path: map[string]string{"a1": "Presse"},
		Hidden: map[string]bool{}, Depts: map[string]string{}}
	ideas := []kvpIdea{
		{ID: "k1", Number: 1, Title: "Regal", Status: "submitted", InfraID: "a1"},
		{ID: "k2", Number: 2, Title: "Licht", Status: "do"},
	}
	q := url.Values{"category": {"safety"}, "q": {"re"}}
	v := buildKVPTree(kvpTreeInput{Places: places, Ideas: ideas, Query: q, Lang: "de", SelID: "k2"})
	if v.Total != 2 {
		t.Fatalf("Total = %d, erwartet 2", v.Total)
	}
	var out strings.Builder
	if v.NoInfra == nil {
		t.Fatal("Gruppe ohne Anlage fehlt")
	}
	for _, n := range append(v.Nodes, *v.NoInfra) {
		out.WriteString(n.Name + ";")
		for _, l := range n.Leaves {
			out.WriteString(l.Title + "=" + l.URL + ";")
		}
	}
	for _, want := range []string{"Presse", "Regal", "Ohne Anlage", "Licht", "category=safety", "q=re", "open=k1", "ort=ohne"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("Baum ohne %q: %s", want, out.String())
		}
	}
}

func TestKVPKeepFilters(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/kvp/x/plan", nil)
	r.Header.Set("Referer", "http://"+r.Host+"/kvp/x?status=do&ort=a1&msg=alt")
	got := kvpKeepFilters(r, "/kvp/x?tab=pdca")
	if !strings.Contains(got, "status=do") || !strings.Contains(got, "ort=a1") || strings.Contains(got, "msg=alt") {
		t.Errorf("Filter nicht uebernommen: %s", got)
	}
	r.Header.Set("Referer", "http://fremd.example/kvp?status=do")
	if got := kvpKeepFilters(r, "/kvp/x?tab=pdca"); got != "/kvp/x?tab=pdca" {
		t.Errorf("fremder Referer uebernommen: %s", got)
	}
}
