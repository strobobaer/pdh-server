package web

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// recordPermDecide: Recht an einem einzelnen Datensatz bei geladener Sicht der Anlagen im Bau.
func TestRecordPermForMatrix(t *testing.T) {
	cs := constructionSight{
		Blocked: map[string]bool{"gesperrt": true},
		Member:  map[string]bool{"offen": true, "mitglied": true},
		Open:    map[string]bool{"offen": true},
		Root:    map[string]string{},
	}
	broken := constructionSight{Broken: true}
	depts := []string{"A"}
	errDB := errors.New("kaputt")
	cases := []struct {
		name    string
		cs      constructionSight
		infra   string
		refType string
		err     error
		want    bool     // Ergebnis, wenn has(...) true liefert
		asked   bool     // wurde has gefragt?
		got     []string // Abteilungen, mit denen has gefragt wurde
	}{
		{"gesperrt", cs, "gesperrt", "fault", nil, false, false, nil},
		{"gesperrt, Ticket", cs, "gesperrt", "ticket", nil, false, false, nil},
		{"gesperrt, Anlage selbst", cs, "gesperrt", "infrastructure", nil, false, false, nil},
		{"Investitionen: ohne Abteilungsgrenze", cs, "offen", "fault", nil, true, true, nil},
		{"Mitglied ohne Investitionen: wie bisher", cs, "mitglied", "fault", nil, true, true, depts},
		{"Anlage nicht im Bau", cs, "normal", "fault", nil, true, true, depts},
		{"Datensatz ohne Anlage", cs, "", "fault", nil, true, true, depts},
		{"Fehler bei aktiver Sicht", cs, "", "fault", errDB, false, false, nil},
		{"Fehler, Anlage offen", cs, "offen", "fault", errDB, false, false, nil},
		{"Stand nicht ladbar", broken, "normal", "fault", nil, false, false, nil},
		{"Stand nicht ladbar, ohne Anlage", broken, "", "fault", nil, true, true, depts},
		{"Projekt an gesperrter Anlage", cs, "gesperrt", "project", nil, true, true, depts},
		{"IT-Gerät an gesperrter Anlage", cs, "gesperrt", "it_asset", nil, true, true, depts},
		{"Messstelle an gesperrter Anlage", cs, "gesperrt", meterRef, nil, true, true, depts},
		{"IT-Gerät, Stand nicht ladbar", broken, "gesperrt", "it_asset", nil, true, true, depts},
		{"IT-Gerät, Abteilung nicht lesbar: bisheriger Weg", cs, "", "it_asset", errDB, true, true, nil},
		{"IT-Gerät an offener Anlage: eigene Rechte samt Abteilung", cs, "offen", "it_asset", nil, true, true, depts},
		{"ESPPDH-Gerät an gesperrter Anlage", cs, "gesperrt", esppdhRef, nil, false, false, nil},
		{"Stillstand an gesperrter Anlage", cs, "gesperrt", "downtime", nil, false, false, nil},
	}
	for _, c := range cases {
		asked := false
		var got []string
		has := func(d []string) bool { asked, got = true, d; return true }
		d := depts
		if c.err != nil {
			d = nil
		}
		if res := recordPermDecide(c.cs, c.infra, c.refType, d, c.err, has); res != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, res, c.want)
		}
		if asked != c.asked || (asked && !reflect.DeepEqual(got, c.got)) {
			t.Errorf("%s: gefragt %v mit %v, erwartet %v mit %v", c.name, asked, got, c.asked, c.got)
		}
	}
	// ohne Recht bleibt es beim Nein – auch an der offenen Anlage
	if recordPermDecide(cs, "offen", "fault", depts, nil, func([]string) bool { return false }) {
		t.Error("Investitionen ersetzen das Fachrecht nicht")
	}
}

// recordPermAllowedFiles: Dateien, in denen Abteilungen eines Datensatzes und die
// Abteilungsprüfung eines Rechts zusammen stehen dürfen (Quelle der Regel).
var recordPermAllowedFiles = map[string]bool{"perm_gate.go": true, "view_rights.go": true, "construction_sight.go": true}

var (
	// Abteilungen eines oder vieler Datensätze laden
	recordPermDeptCalls = []string{"recordDepartments(", "recordDepartmentsErr(", "recordDepartmentsBatch("}
	// ein Recht in Abteilungen prüfen – auch über den Helfer workPermFuncs (can = hasPermIn)
	recordPermInCalls = []string{"hasPermIn(", "HasPermissionInDepartment(", "workPermFuncs("}
)

// recordPermFuncs: Funktionen in src, die die Abteilungen eines Datensatzes laden und selbst ein
// Recht in Abteilungen prüfen (statt recordPermFor/hasPermRec/recordPermBatch) – ohne reine
// Kommentarzeilen. Steht beides in derselben Datei, aber in verschiedenen Funktionen (verteiltes
// Muster: eine lädt, eine andere prüft), meldet es eine Zeile „verteilt: … lädt, … prüft“.
func recordPermFuncs(fset *token.FileSet, name, src string) ([]string, error) {
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out, loaders, checkers []string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		body := stripLineComments(src[fset.Position(fd.Pos()).Offset:fset.Position(fd.End()).Offset])
		load, check := containsAny(body, recordPermDeptCalls), containsAny(body, recordPermInCalls)
		switch {
		case load && check:
			out = append(out, fd.Name.Name)
		case load:
			loaders = append(loaders, fd.Name.Name)
		case check:
			checkers = append(checkers, fd.Name.Name)
		}
	}
	code := stripLineComments(src)
	if len(out) == 0 && containsAny(code, recordPermDeptCalls) && containsAny(code, recordPermInCalls) {
		if len(loaders) == 0 {
			loaders = []string{"(außerhalb einer Funktion)"}
		}
		if len(checkers) == 0 {
			checkers = []string{"(außerhalb einer Funktion)"}
		}
		out = append(out, "verteilt: "+strings.Join(loaders, "/")+" lädt, "+strings.Join(checkers, "/")+" prüft")
	}
	return out, nil
}

// recordPermNeeds: Dateien (ohne _test.go und ohne die Quelle der Regel) mit solchen Funktionen –
// sie brauchen eine Zeile in testdata/construction_allow.txt.
func recordPermNeeds(t *testing.T, files []string) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	out := map[string][]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || recordPermAllowedFiles[f] {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		fns, err := recordPermFuncs(fset, f, string(b))
		if err != nil {
			t.Fatal(err)
		}
		if len(fns) > 0 {
			out[f] = fns
		}
	}
	return out
}

// TestRecordPermThroughSight: Recht an einem einzelnen Datensatz (Abteilung und Bau-Sperre) gibt
// es nur über recordPermFor/hasPermRec (viele Datensätze: recordPermBatch, Menüband:
// workRecPermFuncs). Wer selbst die Abteilungen eines oder vieler Datensätze lädt
// (recordDepartments/recordDepartmentsErr/recordDepartmentsBatch) und in derselben Datei ein Recht
// in Abteilungen prüft (hasPermIn/HasPermissionInDepartment/workPermFuncs), umgeht die Sperre –
// erlaubt nur in der Quelle der Regel oder mit Zeile (Ziel und Grund) in
// testdata/construction_allow.txt. Veraltete Zeilen meldet TestSightSQLEverywhere (beide Wächter
// teilen die Liste).
func TestRecordPermThroughSight(t *testing.T) {
	all, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(all)
	allow := constructionAllow(t)
	needs := recordPermNeeds(t, all)
	var files []string
	for f := range needs {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		if !allowedFile(allow, f) {
			t.Errorf("%s: Funktion(en) %s laden die Abteilungen eines Datensatzes und prüfen das Recht selbst – recordPermFor/hasPermRec/recordPermBatch nehmen (Bau-Sperre) oder Zeile in testdata/construction_allow.txt", f, strings.Join(needs[f], ", "))
		}
	}
}

// Der Wächter selbst: er findet das Paar in einer Funktion (benannt) und verteilt über eine Datei
// (eine Zeile „verteilt“), nicht in Kommentaren und nicht, wenn nur eine Hälfte vorkommt.
func TestRecordPermThroughSightDetects(t *testing.T) {
	src := `package web
func (h *Handler) a(r *http.Request, id string) bool {
	return h.hasPermIn(r, "x", h.recordDepartments(r.Context(), "fault", id))
}
func (h *Handler) b(ctx context.Context, uid, role, id string) bool {
	d, _ := h.recordDepartmentsErr(ctx, "infrastructure", id)
	return h.rbac.HasPermissionInDepartment(uid, role, "x", d)
}
func (h *Handler) onlyDepts(ctx context.Context, id string) []string { return h.recordDepartments(ctx, "fault", id) }
func (h *Handler) onlyPerm(r *http.Request, d []string) bool { return h.hasPermIn(r, "x", d) }
func (h *Handler) comment(r *http.Request, id string) bool {
	// früher: h.hasPermIn(r, "x", h.recordDepartments(r.Context(), "fault", id))
	return h.recordPermFor(r.Context(), "", "", "x", "fault", id)
}
`
	got, err := recordPermFuncs(token.NewFileSet(), "probe.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("erkannt: %v", got)
	}

	// Sammelabfrage und der Helfer workPermFuncs zählen mit
	batch := `package web
func (h *Handler) board(r *http.Request, ids []string) {
	depts, _ := h.recordDepartmentsBatch(r.Context(), "fault", ids)
	_ = h.hasPermIn(r, "x", depts[ids[0]])
}
func (h *Handler) menu(r *http.Request, id string) {
	can, _ := h.workPermFuncs(r, h.recordDepartments(r.Context(), "fault", id))
	_ = can
}
func (h *Handler) fine(r *http.Request, id string) {
	can, _, _ := h.workRecPermFuncs(r, "fault", id)
	_ = can
}
`
	if got, err := recordPermFuncs(token.NewFileSet(), "batch.go", batch); err != nil || !reflect.DeepEqual(got, []string{"board", "menu"}) {
		t.Fatalf("Sammelabfrage/Helfer erkannt: %v (%v)", got, err)
	}

	// verteilt: eine Funktion lädt, eine andere prüft
	spread := `package web
func (h *Handler) load(ctx context.Context, id string) []string { return h.recordDepartments(ctx, "fault", id) }
func (h *Handler) decide(r *http.Request, d []string) bool { return h.hasPermIn(r, "x", d) }
func (h *Handler) other() {}
`
	got, err = recordPermFuncs(token.NewFileSet(), "spread.go", spread)
	if err != nil || len(got) != 1 || got[0] != "verteilt: load lädt, decide prüft" {
		t.Fatalf("verteilt erkannt: %v (%v)", got, err)
	}

	// nur laden oder nur prüfen: nichts zu melden
	for _, s := range []string{
		"package web\nfunc (h *Handler) l(ctx context.Context) { _ = h.recordDepartmentsBatch(ctx, \"fault\", nil) }\n",
		"package web\nfunc (h *Handler) c(r *http.Request) { _ = h.hasPermIn(r, \"x\", nil) }\n",
	} {
		if got, err := recordPermFuncs(token.NewFileSet(), "one.go", s); err != nil || len(got) != 0 {
			t.Fatalf("nur eine Hälfte gemeldet: %v (%v)", got, err)
		}
	}
}
