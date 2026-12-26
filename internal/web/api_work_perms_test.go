package web

import (
	"os"
	"reflect"
	"regexp"
	"testing"
)

// apiWorkViewPerms (Schnittstelle: wer Anhänge, Zeiten und Checklisten sieht) muss mit den Rechten
// übereinstimmen, mit denen der Menüpunkt der Seite erscheint (nav.go needs(...)).
func TestAPIWorkViewPermsMatchNav(t *testing.T) {
	b, err := os.ReadFile("nav.go")
	if err != nil {
		t.Fatal(err)
	}
	for module, navKey := range map[string]string{"ticket": "tickets", "fault": "faults", "task": "tasks", "maintenance_task": "maintenance"} {
		re := regexp.MustCompile(`navItem\{"` + navKey + `",[^\n]*needs(?:Kind\("[a-z_]+", |\()([^)]*)\)`)
		m := re.FindSubmatch(b)
		if m == nil {
			t.Fatalf("nav.go: Eintrag %q nicht gefunden", navKey)
		}
		var want []string
		for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(m[1], -1) {
			want = append(want, string(q[1]))
		}
		if got := apiWorkViewPerms[module]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: apiWorkViewPerms %v, nav.go verlangt %v", module, got, want)
		}
	}
}
