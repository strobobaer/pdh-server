package web

import (
	"os"
	"regexp"
	"testing"
)

// Die Rechte „aus dem Archiv zurückholen“ (Migration 248) liegen in Kategorien,
// die die Rechte-Matrix kennt – sonst rutschen sie ans Ende der Liste.
func TestArchiveReopenRightsCategoryOrdered(t *testing.T) {
	src, err := os.ReadFile("../../migrations/248_archive_reopen.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\('([a-z_]+\.reopen)',\s*'[^']*',\s*'([^']*)'\)`)
	known := map[string]bool{}
	for _, c := range permCategoryOrder {
		known[c] = true
	}
	found := re.FindAllStringSubmatch(string(src), -1)
	if len(found) != 6 {
		t.Fatalf("%d Rechte *.reopen in Migration 248 gefunden, erwartet 6", len(found))
	}
	for _, m := range found {
		if !known[m[2]] {
			t.Errorf("%s: Kategorie %q fehlt in permCategoryOrder", m[1], m[2])
		}
	}
}
