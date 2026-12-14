package testdb

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Seit Migration 282 sind Lagerbuchungen und Inventuren festgeschrieben. Aufräumen in Tests
// geht nur über PurgeStock; Produktivcode darf Buchungen nie löschen oder ändern.
var frozenSQL = regexp.MustCompile("(?i)\\b(DELETE\\s+FROM\\s+(stock_movements|inventory_sessions)\\b|UPDATE\\s+stock_movements\\b)")

// allowed: Pfade (mit /) relativ zur Projektwurzel, die solche Anweisungen enthalten dürfen.
var allowed = map[string]string{
	"pkg/testdb/purge.go":                                              "der Helfer selbst",
	"pkg/testdb/guard_test.go":                                         "dieser Wächter",
	"pkg/database/inventur_nachweis_integration_test.go":               "prüft gerade, dass die Festschreibung ablehnt",
	"internal/modules/inventory/nachweis_pruefung_integration_test.go": "stellt mit abgeschalteten Auslösern Umbuchungen von vor transfer_pos nach",
	"internal/core/ledger/ledger_integration_test.go":                  "Eingriff in eigener Wegwerf-Datenbank: das Siegel muss ihn erkennen",
	"internal/web/restore_ledger_integration_test.go":                  "prüft in eigener Wegwerf-Datenbank, dass nach der Wiederherstellung abgelehnt wird",
	"internal/core/recmove/recmove.go":                                 "Umhängen beim Umwandeln, freigegeben mit pdh.movement_relink",

	"internal/modules/inventory/stocktake.go": "TODO Aufgabe 4: Inventur buchen über stocktake_id",
}

func TestNoFrozenStockSQLOutsideHelper(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".superpowers":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if _, ok := allowed[rel]; ok {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if m := frozenSQL.Find(b); m != nil {
			t.Errorf("%s enthält %q – Lagerbuchungen und Inventuren sind festgeschrieben, in Tests testdb.PurgeStock verwenden", rel, strings.Join(strings.Fields(string(m)), " "))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
