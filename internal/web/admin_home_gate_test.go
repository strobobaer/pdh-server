package web

import (
	"net/http/httptest"
	"testing"
)

func init() { adminHomeCacheTTL = 0 }

func TestAdminGateMissing(t *testing.T) {
	recs := []string{"d1", "d2"}
	if m := adminHomeMissing([]string{"d1", "d2", "d3"}, recs); m != "" {
		t.Fatalf("alles erlaubt, fehlt %q", m)
	}
	if m := adminHomeMissing([]string{"d1"}, recs); m != "" {
		t.Fatalf("eine erlaubte Abteilung genügt, ist %q", m)
	}
	if m := adminHomeMissing([]string{"d9"}, recs); m != "d1" {
		t.Fatalf("d1 fehlt, ist %q", m)
	}
	if m := adminHomeMissing([]string{"d9"}, nil); m != "" {
		t.Fatalf("ohne Abteilung nie gesperrt, ist %q", m)
	}
}

func TestAdminGateTargets(t *testing.T) {
	id := "0198f3a0-1111-7222-8333-444455556666"
	got := adminHomeGateTargets(httptest.NewRequest("POST", "/Infrastructure/"+id+"/edit", nil))
	if len(got) != 1 || got[0].id != id || got[0].refType != "infrastructure" {
		t.Fatalf("Datensatz aus der Adresse: %+v", got)
	}
	// Filter nur beim Lesen
	if g := adminHomeGateTargets(httptest.NewRequest("POST", "/faults?infra="+id, nil)); len(g) != 0 {
		t.Fatalf("Schreibweg liest keine Filter: %+v", g)
	}
	if g := adminHomeGateTargets(httptest.NewRequest("GET", "/faults?infra="+id, nil)); len(g) != 1 {
		t.Fatalf("Listenfilter: %+v", g)
	}
	// Seiten ohne Abteilung
	if g := adminHomeGateTargets(httptest.NewRequest("GET", "/users?abteilung="+id, nil)); len(g) != 0 {
		t.Fatalf("Benutzerseite fragt nie: %+v", g)
	}
}
