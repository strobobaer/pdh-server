package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// R3: scopePeople lehnt Aliase ab, die die Beteiligtenklausel selbst vergibt (task_assignees ta,
// project_members pm, user_group_members gm) – sonst entsteht „ta.task_id = ta.id“ und die Abfrage
// scheitert.
func TestScopePeopleRejectsInnerAlias(t *testing.T) {
	task := scopeTables["task"]
	if got := scopeInnerAliases(task); !strings.Contains(strings.Join(got, ","), "ta") {
		t.Fatalf("Aliase der Aufgaben-Beteiligten nicht erkannt: %v", got)
	}
	for kind, st := range scopeTables {
		for _, a := range scopeInnerAliases(st) {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("%s: scopePeople(%q) nimmt einen Alias der eigenen Beteiligtenklausel an", kind, a)
					}
				}()
				_ = scopePeople(st, a, 1)
			}()
		}
		// ein freier Alias geht, die Klausel bleibt ohne den fremden Alias
		if cond := scopePeople(st, "tk", 1); st.people != "" && !strings.Contains(cond, "tk.") {
			t.Errorf("%s: scopePeople(tk) = %q", kind, cond)
		}
	}
}

// R3: keine Stelle ruft die Sicht mit einem Alias auf, den eine Beteiligtenklausel selbst vergibt.
func TestNoSightCallWithInnerAlias(t *testing.T) {
	inner := map[string]bool{}
	for _, st := range scopeTables {
		for _, a := range scopeInnerAliases(st) {
			inner[strings.ToLower(a)] = true
		}
	}
	call := regexp.MustCompile(`\b(?:sightCond|sightSQL|partnerCond|sightInfraCond|sightLockCond|scopePeople|allowedIDsFor)\(([^)]*)\)`)
	lit := regexp.MustCompile(`"(\w+)"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range call.FindAllStringSubmatch(string(b), -1) {
			for _, l := range lit.FindAllStringSubmatch(m[1], -1) {
				if inner[strings.ToLower(l[1])] {
					t.Errorf("%s: %s – Alias %q ist in einer Beteiligtenklausel schon vergeben", f, strings.TrimSpace(m[0]), l[1])
				}
			}
		}
	}
}
