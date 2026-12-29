//go:build integration

package web

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func sqlParamFault(code string) bool { return code == "42P08" || code == "42P18" }

// Jede fest im Programm stehende Abfrage wird von PostgreSQL nur vorbereitet, nicht ausgeführt. Steht derselbe Parameter
// einmal in einer varchar-Spalte und einmal in einem Vergleich, kennt PostgreSQL zwei Typen und lehnt die Abfrage immer ab
// (42P08); einen Parameter ohne erkennbaren Typ ebenso (42P18) – so ließ sich lange kein Drucker anlegen. Zusammengesetzte Abfragen (Platzhalter, +) prüft der Test nicht.
func TestSQLParameterTypes(t *testing.T) {
	e := newATEnv(t)
	conn, err := e.pool.Acquire(e.ctx)
	e.must(err)
	defer conn.Release()
	for _, q := range []string{"SELECT $1 IS NULL", "UPDATE users SET username = $1, first_name = CASE WHEN $1 = '' THEN '' ELSE first_name END"} { // Gegenprobe
		_, err := conn.Conn().PgConn().Prepare(e.ctx, "", q, nil)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || !sqlParamFault(pe.Code) {
			t.Errorf("Gegenprobe %q: %v", q, err)
		}
	}
	head := regexp.MustCompile(`(?is)^\s*(--[^\n]*\n\s*)*(INSERT|UPDATE|DELETE|SELECT|WITH)\b`)
	checked, skipped := 0, map[string]int{}
	for _, root := range []string{"../../internal", "../../cmd", "../../pkg"} {
		e.must(filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || !strings.Contains(lit.Value, "$1") {
					return true
				}
				q, err := strconv.Unquote(lit.Value)
				if err != nil || !head.MatchString(q) {
					return true
				}
				_, err = conn.Conn().PgConn().Prepare(e.ctx, "", q, nil)
				var pe *pgconn.PgError
				switch {
				case err == nil:
					checked++
				case errors.As(err, &pe):
					skipped[pe.Code]++
					if sqlParamFault(pe.Code) || (pe.Code == "42804" && strings.Contains(pe.Message, "but expression is of type")) {
						t.Errorf("%s: %s\n%s", set.Position(lit.Pos()), pe.Message, q)
					} else if pe.Code != "42601" {
						t.Logf("%s: %s %s", set.Position(lit.Pos()), pe.Code, pe.Message)
					}
				default:
					t.Fatal(err)
				}
				return true
			})
			return nil
		}))
	}
	t.Logf("%d Abfragen vorbereitet, nicht prüfbar: %v", checked, skipped)
	if checked < 3000 {
		t.Errorf("nur %d Abfragen geprüft", checked)
	}
}
