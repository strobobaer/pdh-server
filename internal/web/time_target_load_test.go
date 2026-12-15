package web

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// Der Zeit-Baustein lädt mit hx-trigger="load" (0.82.144): "revealed" feuert nicht, wenn die Seite in einem
// inneren Container scrollt (IT-Gerät am Handy blieb auf „Wird geladen …“).
func TestTimeTargetIncludesLoadOnPageLoad(t *testing.T) {
	re := regexp.MustCompile(`<div[^>]*hx-get="/time/ziel/[^"]*"[^>]*>`)
	n := 0
	for _, f := range []string{"fault_detail", "infra_detail", "it_detail", "maintenance_detail", "task_detail", "ticket_detail"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", f+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		m := re.FindAll(b, -1)
		if len(m) == 0 {
			t.Fatalf("%s: keine Einbindung des Zeit-Bausteins", f)
		}
		for _, s := range m {
			n++
			if !regexp.MustCompile(`hx-trigger="load"`).Match(s) {
				t.Errorf("%s: Zeit-Baustein ohne hx-trigger=\"load\": %s", f, s)
			}
		}
	}
	if n < 6 {
		t.Fatalf("nur %d Einbindungen", n)
	}
}