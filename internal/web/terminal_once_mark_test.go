package web

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Wächter der Schreibgrenze (Korrekturrunde 3, H2): In den Wegen des Terminals (terminal_*.go, setup_easy.go) steht vor
// jedem schreibenden Aufruf am Rüst- oder Stillstandsspeicher unmittelbar terminalOnceWriting(…). Der Speicher ist dann
// schon aufgelöst (Empfänger ist ein Name, kein h.downtimeStore()), und die Argumente enthalten keinen Aufruf mehr
// (Formularwerte usw. sind vorher gelesen) – eine Panik davor gibt die Einmal-Kennung frei, danach bleibt sie offen.

// onceMarkReads: lesende Methoden der Speicher (ruesten.Store, stillstand.Store); alles andere gilt als schreibend.
var onceMarkReads = map[string]bool{
	"InfraButtons": true, "Running": true, "InfraReasons": true, "OwnReasons": true, "Get": true, "List": true,
	"Reasons": true, "Buttons": true, "GlobalMax": true, "Grace": true, "EffectiveMax": true, "Uses": true,
	"IntervalsSince": true, "StatsByReason": true, "RunningCount": true, "Overdue": true, "Responsibles": true,
}

// onceMarkGaps meldet je schreibendem Speicheraufruf ohne Marke davor eine Zeile „datei:zeile Methode: Grund“.
func onceMarkGaps(name, src string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, err
	}
	isStore := func(e ast.Expr) bool { // h.setupStore() / h.downtimeStore()
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return false
		}
		s, ok := c.Fun.(*ast.SelectorExpr)
		return ok && (s.Sel.Name == "setupStore" || s.Sel.Name == "downtimeStore")
	}
	// Namen, denen ein Speicher zugewiesen wird – auch über andere Namen (alias := st, var zwei = alias); wiederholt, bis
	// nichts mehr dazukommt
	vars := map[string]bool{}
	storeOrAlias := func(e ast.Expr) bool {
		if id, ok := e.(*ast.Ident); ok {
			return vars[id.Name]
		}
		return isStore(e)
	}
	for grown := true; grown; {
		grown = false
		add := func(lhs ast.Expr, rhs ast.Expr) {
			if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" && !vars[id.Name] && storeOrAlias(rhs) {
				vars[id.Name], grown = true, true
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch a := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range a.Rhs {
					if i < len(a.Lhs) {
						add(a.Lhs[i], rhs)
					}
				}
			case *ast.ValueSpec:
				for i, rhs := range a.Values {
					if i < len(a.Names) {
						add(a.Names[i], rhs)
					}
				}
			}
			return true
		})
	}
	isMark := func(s ast.Stmt) bool {
		es, ok := s.(*ast.ExprStmt)
		if !ok {
			return false
		}
		c, ok := es.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		id, ok := c.Fun.(*ast.Ident)
		return ok && id.Name == "terminalOnceWriting"
	}
	var gaps []string
	ast.Inspect(f, func(n ast.Node) bool {
		b, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		for i, st := range b.List {
			ast.Inspect(st, func(m ast.Node) bool {
				switch m.(type) {
				case *ast.BlockStmt, *ast.FuncLit: // eigene Blöcke prüft die äußere Schleife
					return m == st
				}
				c, ok := m.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || onceMarkReads[sel.Sel.Name] {
					return true
				}
				id, isIdent := sel.X.(*ast.Ident)
				direct := isStore(sel.X)
				if !direct && !(isIdent && vars[id.Name]) {
					return true
				}
				where := fmt.Sprintf("%s:%d %s", filepath.Base(name), fset.Position(c.Pos()).Line, sel.Sel.Name)
				switch {
				case direct:
					gaps = append(gaps, where+": Speicher erst nach der Marke aufgelöst")
				case i == 0 || !isMark(b.List[i-1]):
					gaps = append(gaps, where+": keine Marke terminalOnceWriting unmittelbar davor")
				}
				for _, a := range c.Args {
					call := false
					ast.Inspect(a, func(x ast.Node) bool {
						if _, ok := x.(*ast.CallExpr); ok {
							call = true
						}
						return !call
					})
					if call {
						gaps = append(gaps, where+": Argument wird erst nach der Marke berechnet")
						break
					}
				}
				return true
			})
		}
		return true
	})
	return gaps, nil
}

func TestTerminalOnceWritingMark(t *testing.T) {
	files, err := filepath.Glob("terminal_*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "setup_easy.go")
	sort.Strings(files)
	marks := 0
	for _, fn := range files {
		if strings.HasSuffix(fn, "_test.go") {
			continue
		}
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		marks += strings.Count(string(b), "terminalOnceWriting(ctx)")
		gaps, err := onceMarkGaps(fn, string(b))
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range gaps {
			t.Error(g)
		}
	}
	// die fünf Schreibwege des Assistenten (Rüsten starten, beenden, nachtragen; Stillstand beginnen, beenden)
	if marks < 5 {
		t.Errorf("nur %d Marken terminalOnceWriting(ctx) gefunden, erwartet mindestens 5", marks)
	}
}

// Der Wächter greift: ein neuer Weg ohne Marke, mit Speicher nach der Marke, mit einem Formularwert im Aufruf oder über
// einen anderen Namen für den Speicher (alias := st, var zwei = alias) ist rot.
func TestTerminalOnceWritingMarkCatches(t *testing.T) {
	src := `package web
func (h *Handler) neuOhneMarke(ctx context.Context) {
	st := h.setupStore()
	_, _ = st.Running(ctx, "a")
	_, _ = st.StartBy(ctx, "a", "b", "c", "d", "e")
}
func (h *Handler) speicherDanach(r *http.Request) {
	terminalOnceWriting(r.Context())
	_, _ = h.downtimeStore().Start(r.Context(), "a", "b", "c", "d", "e")
}
func (h *Handler) formularDanach(ctx context.Context, r *http.Request) {
	st := h.setupStore()
	terminalOnceWriting(ctx)
	_ = st.Finish(ctx, "a", "b", r.FormValue("note"))
}
func (h *Handler) richtig(ctx context.Context) {
	st := h.setupStore()
	terminalOnceWriting(ctx)
	_ = st.Finish(ctx, "a", "b", "c")
}
func (h *Handler) aliasOhneMarke(ctx context.Context) {
	st := h.setupStore()
	alias := st
	var zwei = alias
	_ = alias.Finish(ctx, "a", "b", "c")
	terminalOnceWriting(ctx)
	_, _ = zwei.Create(ctx, nil, "u")
	_ = zwei.Delete(ctx, "x")
}`
	gaps, err := onceMarkGaps("probe.go", src)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"probe.go:5 StartBy: keine Marke terminalOnceWriting unmittelbar davor",
		"probe.go:9 Start: Speicher erst nach der Marke aufgelöst",
		"probe.go:9 Start: Argument wird erst nach der Marke berechnet",
		"probe.go:14 Finish: Argument wird erst nach der Marke berechnet",
		"probe.go:25 Finish: keine Marke terminalOnceWriting unmittelbar davor",
		"probe.go:28 Delete: keine Marke terminalOnceWriting unmittelbar davor",
	}
	if strings.Join(gaps, "\n") != strings.Join(want, "\n") {
		t.Errorf("Befunde:\n%s\nerwartet:\n%s", strings.Join(gaps, "\n"), strings.Join(want, "\n"))
	}
}
