package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Die abgelösten Protokoll-Rechte werden im Quelltext nirgends mehr geprüft.
func TestNoRetiredPermChecks(t *testing.T) {
	re := regexp.MustCompile(`"protocols\.(view|create|release|send|admin)|labels\.design"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if f == "forms_rights.go" || f == "forms_rights_test.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if loc := re.FindIndex(b); loc != nil {
			t.Errorf("%s prüft ein abgelöstes Recht: %s", f, b[loc[0]:loc[1]])
		}
	}
	for _, k := range retiredPerms {
		if !isRetiredPerm(k) {
			t.Errorf("%s nicht als abgelöst erkannt", k)
		}
	}
}
