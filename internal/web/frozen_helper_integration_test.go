//go:build integration

package web

import (
	"context"
	"testing"

	"pdh/pkg/testdb"
)

// execFrozen ändert Testdaten an festgeschriebenen Zeilen (Auslöser dabei aus).
func execFrozen(t *testing.T, db testdb.Beginner, q string, args ...any) {
	t.Helper()
	if err := testdb.ExecFrozen(context.Background(), db, q, args...); err != nil {
		t.Fatal(err)
	}
}
