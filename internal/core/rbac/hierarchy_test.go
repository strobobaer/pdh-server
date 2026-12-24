package rbac

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func hierService(mode HierarchyMode) *Service {
	return &Service{
		hierMode: mode,
		permCache: map[string]map[string]string{
			"bearbeiter": {"tickets.edit": ""},
			"inA":        {"tickets.edit": "A"},
			"mix":        {"tickets.edit": "A", "tickets.view": "B"},
			"admA":       {"tickets.admin": "A"},
			"schliesser": {"maintenance.complete": ""},
			"netz":       {"system.network_admin": ""},
			"mcpadmin":   {"mcp.admin": ""},
		},
		userOverrides: map[string]map[string]Override{
			"u-noview":    {"tickets.view": {Granted: false}},
			"u-noedit":    {"tickets.edit": {Granted: false}},
			"u-view-in-b": {"tickets.view": {Granted: true, Department: "B"}},
		},
		deptParent: map[string]string{"A": "", "B": "", "A1": "A"},
	}
}

func TestHierarchyEditImpliesView(t *testing.T) {
	s := hierService(HierarchyOn)
	if !s.HasPermissionForUser("x", "bearbeiter", "tickets.view") {
		t.Fatal("tickets.edit überall muss tickets.view überall einschließen")
	}
	if s.HasPermissionForUser("x", "bearbeiter", "tasks.view") {
		t.Fatal("Bereiche schließen sich nichts ein")
	}
	if s.HasPermissionForUser("x", "schliesser", "maintenance.edit") {
		t.Fatal("Abschließen schließt Bearbeiten nicht ein")
	}
	if !s.HasPermissionForUser("x", "schliesser", "maintenance.view") {
		t.Fatal("Abschließen schließt Lesen ein")
	}
}

func TestHierarchyDepartment(t *testing.T) {
	s := hierService(HierarchyOn)
	if !s.HasPermissionInDepartment("x", "inA", "tickets.view", []string{"A1"}) {
		t.Fatal("Bearbeiten in A heißt Lesen in A und darunter")
	}
	if s.HasPermissionInDepartment("x", "inA", "tickets.view", []string{"B"}) {
		t.Fatal("Bearbeiten in A heißt nicht Lesen in B")
	}
	if !s.HasPermissionInDepartment("x", "mix", "tickets.view", []string{"A"}) || !s.HasPermissionInDepartment("x", "mix", "tickets.view", []string{"B"}) {
		t.Fatal("Bearbeiten in A + Lesen in B = Lesen in A und B")
	}
	if !s.HasPermissionInDepartment("x", "admA", "tickets.view", []string{"A"}) || !s.HasPermissionInDepartment("x", "admA", "tickets.edit", []string{"A"}) {
		t.Fatal("Bereichsadmin in A: Lesen und Bearbeiten in A")
	}
	if s.HasPermissionInDepartment("x", "admA", "tickets.view", []string{"B"}) {
		t.Fatal("Bereichsadmin in A nicht in B")
	}
}

func TestHierarchyDenyWins(t *testing.T) {
	s := hierService(HierarchyOn)
	if s.HasPermissionForUser("u-noview", "bearbeiter", "tickets.view") {
		t.Fatal("Verbot des Lesens geht der Ableitung aus Bearbeiten vor")
	}
	if s.HasPermissionForUser("u-noview", "admA", "tickets.view") {
		t.Fatal("Verbot des Lesens geht dem Bereichsadministrator vor")
	}
	if s.HasPermissionForUser("u-noedit", "bearbeiter", "tickets.edit") {
		t.Fatal("Verbot Bearbeiten wirkt")
	}
	if s.HasPermissionForUser("u-noedit", "bearbeiter", "tickets.view") {
		t.Fatal("ein verbotenes Bearbeiten leitet kein Lesen ab")
	}
	if !s.HasPermissionForUser("u-noedit", "admA", "tickets.view") {
		t.Fatal("Verbot eines Tätigkeitsrechts nimmt das Lesen nicht, wenn es von woanders kommt")
	}
}

func TestHierarchyExceptions(t *testing.T) {
	s := hierService(HierarchyOn)
	s.permCache["lab"] = map[string]string{"lab.request": ""}
	s.permCache["forms"] = map[string]string{"forms.admin": ""}
	s.permCache["dienste"] = map[string]string{"services.admin": ""}
	if s.HasPermissionForUser("x", "lab", "lab.view") {
		t.Fatal("lab.request schließt lab.view nicht ein")
	}
	if s.HasPermissionForUser("x", "forms", "forms.slides") || !s.HasPermissionForUser("x", "forms", "forms.view") {
		t.Fatal("forms.slides bleibt außerhalb des Bereichsadministrators")
	}
	if s.HasPermissionForUser("x", "dienste", "services.terminal") {
		t.Fatal("services.terminal bleibt ausgenommen")
	}
	if s.HasPermissionForUser("x", "mcpadmin", "mcp.read_external") {
		t.Fatal("mcp.admin schließt mcp.read_external nicht mehr ein (Migration 422 gibt es ausdrücklich)")
	}
	if !s.HasPermissionForUser("x", "mcpadmin", "mcp.write") {
		t.Fatal("mcp.admin schließt mcp.write weiter ein")
	}
	if !s.HasPermissionForUser("x", "netz", "system.network") {
		t.Fatal("system.network_admin schließt system.network ein")
	}
	if s.HasPermissionForUser("x", "netz", "system.security") {
		t.Fatal("kein Sammelrecht system.admin")
	}
}

func TestHierarchyModes(t *testing.T) {
	for _, m := range []HierarchyMode{HierarchyOff, HierarchyReport} {
		s := hierService(m)
		if s.HasPermissionForUser("x", "bearbeiter", "tickets.view") {
			t.Fatalf("Modus %s darf nichts ändern", m)
		}
		if !s.HasPermissionForUser("x", "admA", "tickets.view") {
			t.Fatalf("Modus %s: Bereichsadministrator wie bisher", m)
		}
	}
	s := hierService(HierarchyReport)
	s.HasPermissionForUser("x", "bearbeiter", "tickets.view")
	if len(s.reported) != 1 {
		t.Fatalf("Modus „nur melden“ soll genau eine Zeile merken, hat %d", len(s.reported))
	}
	s.HasPermissionForUser("x", "bearbeiter", "tickets.view")
	if len(s.reported) != 1 {
		t.Fatal("je Person und Recht nur einmal")
	}
	if ParseHierarchyMode("") != HierarchyReport || ParseHierarchyMode("on") != HierarchyOn || ParseHierarchyMode("off") != HierarchyOff {
		t.Fatal("ParseHierarchyMode")
	}
}

func TestImpliedVia(t *testing.T) {
	s := hierService(HierarchyOn)
	direct, via := s.ImpliedVia("x", "bearbeiter", "tickets.view")
	if direct || len(via) != 1 || via[0] != "tickets.edit" {
		t.Fatalf("direct=%v via=%v", direct, via)
	}
	direct, via = s.ImpliedVia("x", "bearbeiter", "tickets.edit")
	if !direct || len(via) != 0 {
		t.Fatalf("edit direct=%v via=%v", direct, via)
	}
	if _, via = s.ImpliedVia("u-noview", "bearbeiter", "tickets.view"); via != nil {
		t.Fatal("bei einem Verbot gibt es keine Ableitung")
	}
	s.SetHierarchyMode(HierarchyReport)
	if _, via = s.ImpliedVia("x", "bearbeiter", "tickets.view"); via != nil {
		t.Fatal("ohne wirkende Hierarchie keine Anzeige")
	}
}

func TestImpliers(t *testing.T) {
	got := Impliers("tickets.view")
	want := []string{"tickets.admin", "tickets.edit", "tickets.planned", "tickets.reopen", "tickets.resolve", "tickets.view"}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Impliers(tickets.view) = %v", got)
	}
	if strings.Join(Impliers("forms.slides"), ",") != "forms.slides" {
		t.Fatalf("forms.slides: %v", Impliers("forms.slides"))
	}
	s := hierService(HierarchyReport)
	if len(s.EffectiveImpliers("tickets.view")) != 1 {
		t.Fatal("ohne wirkende Hierarchie nur das Recht selbst")
	}
}

// Ketten sind sauber: keine Schleifen, kein Glied in einen anderen Bereich, kein Recht gleichzeitig Kette und eigenständig.
func TestPermHierarchyChainsClean(t *testing.T) {
	for from, tos := range permImplies {
		if _, ok := permStandalone[from]; ok {
			t.Errorf("%s steht in Kette und in permStandalone", from)
		}
		for _, to := range tos {
			if prefix(from) != prefix(to) {
				t.Errorf("%s -> %s verlässt den Bereich", from, to)
			}
			if strings.HasSuffix(to, ".admin") {
				t.Errorf("%s -> %s: der Bereichsadministrator folgt dem Präfix", from, to)
			}
			for _, back := range permImplies[to] {
				if back == from {
					t.Errorf("Schleife %s <-> %s", from, to)
				}
			}
		}
	}
	for _, k := range []string{"services.terminal", "forms.slides", "mcp.read_external", "lab.request"} {
		if len(impliedBy[k]) != 0 {
			t.Errorf("%s darf von nichts eingeschlossen werden", k)
		}
	}
}

func prefix(k string) string {
	if i := strings.IndexByte(k, '.'); i > 0 {
		return k[:i]
	}
	return k
}

// Jede Berechtigung ist eingeordnet: Glied einer Kette, Spitze (.admin) oder eigenständig mit Begründung.
func TestPermHierarchyCoversAllPermissions(t *testing.T) {
	files, err := filepath.Glob("../../../migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		t.Skip("keine Migrationen gefunden")
	}
	stmt := regexp.MustCompile(`(?is)INSERT\s+INTO\s+permissions\b(.*?);`)
	lit := regexp.MustCompile(`'([a-z][a-z_0-9]*\.[a-z_0-9.]+)'`)
	keys := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range stmt.FindAllStringSubmatch(string(b), -1) {
			for _, k := range lit.FindAllStringSubmatch(m[1], -1) {
				keys[k[1]] = filepath.Base(f)
			}
		}
	}
	if len(keys) < 150 {
		t.Fatalf("zu wenige Rechte gelesen: %d", len(keys))
	}
	checkSystemPerms(t, keys)
	inChain := map[string]bool{}
	for from, tos := range permImplies {
		inChain[from] = true
		for _, to := range tos {
			inChain[to] = true
		}
	}
	var missing []string
	for k, f := range keys {
		switch {
		case strings.HasSuffix(k, ".admin"), inChain[k], permStandalone[k] != "", standaloneByPrefix[prefix(k)] != "":
		default:
			missing = append(missing, k+" ("+f+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("nicht in internal/core/rbac/hierarchy.go eingeordnet (Kette, .admin oder permStandalone mit Begründung):\n%s", strings.Join(missing, "\n"))
	}
	for k := range inChain {
		if _, ok := keys[k]; !ok {
			t.Errorf("hierarchy.go nennt %s, das es in keiner Migration gibt", k)
		}
	}
	for k := range permStandalone {
		if _, ok := keys[k]; !ok {
			t.Errorf("permStandalone nennt %s, das es in keiner Migration gibt", k)
		}
	}
}

func BenchmarkScope(b *testing.B) {
	s := hierService(HierarchyOn)
	for i := 0; i < b.N; i++ {
		s.Scope("x", "inA", "tickets.view")
	}
}

// checkSystemPerms: Die ganze Gruppe system.* gilt als eigenständig (standaloneByPrefix). Damit ein neues
// system.*-Recht nicht still dort landet, muss es in testdata/system_perms.txt stehen – wer es einträgt, hat
// bewusst geprüft, ob es ein Tätigkeitsrecht mit Leserecht ist (dann in permImplies). Neu schreiben mit
// PDH_SYSTEM_PERMS_UPDATE=1.
func checkSystemPerms(t *testing.T, keys map[string]string) {
	t.Helper()
	var have []string
	for k := range keys {
		if prefix(k) == "system" {
			have = append(have, k)
		}
	}
	sort.Strings(have)
	const file = "testdata/system_perms.txt"
	if os.Getenv("PDH_SYSTEM_PERMS_UPDATE") == "1" {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(file, []byte(strings.Join(have, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%s fehlt: %v", file, err)
	}
	known := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			known[l] = true
		}
	}
	for _, k := range have {
		if !known[k] {
			t.Errorf("neues Recht %s: bitte prüfen, ob es ein Tätigkeitsrecht mit Leserecht ist (permImplies), und in %s eintragen (PDH_SYSTEM_PERMS_UPDATE=1)", k, file)
		}
	}
}
