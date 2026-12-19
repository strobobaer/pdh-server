package web

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/rbac"
)

// TestAPIV1ReadsAreGuarded: jeder lesende Weg der Schnittstelle hat eine Prüfung in apiReadGuard
// oder steht mit Begründung in apiV1OpenReads (Gegenstück zu TestAPIV1WritesAreGuarded).
func TestAPIV1ReadsAreGuarded(t *testing.T) {
	const u = "01900000-0000-7000-8000-000000000001"
	param := regexp.MustCompile(`\{([^}:]+)(?::[^}]*)?\}`)
	special := map[string]string{"refType": "ticket", "type": "ticket", "slot": "1", "kind": "models", "date": "2026-01-05"}
	_, _, mounts := newAPIV1(nil, rbac.NewService(nil))
	used := map[string]bool{}
	seen := 0
	for prefix, rt := range mounts {
		err := chi.Walk(rt, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if method != http.MethodGet {
				return nil
			}
			seen++
			pattern := strings.TrimSuffix(prefix+route, "/")
			key := method + " " + pattern
			path := param.ReplaceAllStringFunc(pattern, func(p string) string {
				if v, ok := special[param.FindStringSubmatch(p)[1]]; ok {
					return v
				}
				return u
			})
			guarded := apiReadGuarded(method, path)
			reason, open := apiV1OpenReads[key]
			if open {
				used[key] = true
			}
			switch {
			case !guarded && !open:
				t.Errorf("%s: lesender Weg ohne Prüfung – in apiReadGuard (api_read_guard.go) prüfen oder in apiV1OpenReads begründen", key)
			case guarded && open:
				t.Errorf("%s: wird in apiReadGuard geprüft und steht trotzdem in apiV1OpenReads", key)
			case open && strings.TrimSpace(reason) == "":
				t.Errorf("%s: Ausnahme ohne Begründung", key)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 40 {
		t.Errorf("nur %d lesende Wege gefunden – läuft der Wächter noch über die echten Router?", seen)
	}
	// Direkt am Router von cmd/server/main.go eingehängte GETs unter /api/v1 (nicht über ein Modul):
	// jeder braucht einen begründeten Eintrag.
	src, err := os.ReadFile("../../cmd/server/main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if i := strings.Index(s, `r.Route("/api/v1"`); i >= 0 {
		blk := s[i:]
		if j := strings.Index(blk, "\n\t})"); j > 0 {
			blk = blk[:j]
		}
		for _, m := range regexp.MustCompile(`\.Get\("(/[^"]+)"`).FindAllStringSubmatch(blk, -1) {
			key := "GET " + m[1]
			if _, ok := apiV1OpenReads[key]; !ok {
				t.Errorf("%s: direkt unter /api/v1 eingehängter lesender Weg ohne begründeten Eintrag in apiV1OpenReads", key)
			}
			used[key] = true
		}
	} else {
		t.Error("Router /api/v1 in cmd/server/main.go nicht gefunden")
	}
	for key := range apiV1OpenReads {
		if !used[key] {
			t.Errorf("%s steht in apiV1OpenReads, den Weg gibt es aber nicht mehr", key)
		}
	}
}
