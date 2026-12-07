package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

// sessionCookieWriters: die einzigen Deklarationen, in denen der Name des Sitzungs-Cookies (das Literal "pdh_token"
// oder sessionCookieName) anders als zum Lesen (….Cookie(name)) vorkommt – Datei:Deklaration wie jwtCheckCalls.
var sessionCookieWriters = map[string]string{
	"internal/web/session_cookie.go:var sessionCookieName":     "die Konstante selbst",
	"internal/web/session_cookie.go:setSessionCookieKeepSaver": "setzt das Cookie (alle anderen Wege über setSessionCookie)",
	"internal/web/session_cookie.go:clearSessionCookies":       "löscht das Cookie (Abmelden über endSessionCookies)",
}

// sessionCookieKeepSaver: Wer die Varianten aufruft, die den Ausweis des Bildschirmschoners stehen lassen
// (setSessionCookieKeepSaver, clearSessionCookies) – je mit Begründung. Alle anderen Wege nehmen setSessionCookie
// bzw. endSessionCookies, die den Ausweis löschen.
var sessionCookieKeepSaver = map[string]string{
	"internal/web/session_cookie.go:setSessionCookie":  "löscht den Ausweis gleich danach",
	"internal/web/session_cookie.go:endSessionCookies": "löscht den Ausweis gleich danach",
	"internal/web/screensaver_unlock.go:SaverUnlock":   "setzt selbst den neuen Ausweis ohne Sperre",
	"internal/web/screensaver.go:SaverStart":           "setzt selbst den Ausweis (Start des Schoners)",
	"internal/web/screensaver.go:saverStartRepeat":     "setzt selbst den Ausweis (zweiter, wartender Start derselben Sitzung)",
	"internal/web/handler.go:authMiddleware": "räumt eine ungültige Sitzung auf – kein Abmelden, keine Anmeldung; " +
		"Hintergrundabfragen anderer Fenster während der Sperre dürfen sie nicht aufheben",
	"internal/web/maint_lock.go:MaintLockMiddleware": "Wartung räumt Sitzungen auf – keine Anmeldung; die Sperre bleibt, " +
		"der Ausweis verschafft keinen Zugang",
	"internal/web/mirror.go:mirrorGate": "Spiegel räumt eine nicht zugelassene Sitzung auf – keine Anmeldung",
}

// sessionCookieSites zählt in einer Datei je Deklaration (Schlüssel wie jwtCheckCalls): writes = Vorkommen des
// Cookie-Namens außerhalb von ….Cookie(name), keep = Aufrufe von setSessionCookieKeepSaver und clearSessionCookies.
func sessionCookieSites(f *ast.File) (writes, keep map[string]int) {
	writes, keep = map[string]int{}, map[string]int{}
	count := func(key string, root ast.Node) {
		reads := map[ast.Node]bool{}
		ast.Inspect(root, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Cookie" && len(x.Args) == 1 {
					reads[x.Args[0]] = true
				}
				if id, ok := x.Fun.(*ast.Ident); ok && (id.Name == "setSessionCookieKeepSaver" || id.Name == "clearSessionCookies") {
					keep[key]++
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING && !reads[x] {
					if s, err := strconv.Unquote(x.Value); err == nil && s == sessionCookieName {
						writes[key]++
					}
				}
			case *ast.Ident:
				if x.Name == "sessionCookieName" && !reads[x] {
					writes[key]++
				}
			}
			return true
		})
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			count(d.Name.Name, d)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					names := make([]string, 0, len(s.Names))
					for _, n := range s.Names {
						names = append(names, n.Name)
					}
					key := "var " + strings.Join(names, ",")
					// der Name der Konstante selbst zählt nicht als Vorkommen
					for _, v := range s.Values {
						count(key, v)
					}
				case *ast.TypeSpec:
					count("type "+s.Name.Name, s)
				}
			}
		}
	}
	return writes, keep
}

// Gegenprobe des Zählers: ein direktes Setzen, ein Löschen in einer Schleife, eine Konstante, ein Aufruf der
// Variante ohne Löschen – und Lesen zählt nicht.
func TestSessionCookieSitesCountsEveryWrite(t *testing.T) {
	const src = `package x

import "net/http"

const eigen = "pdh_token"

func direkt(w http.ResponseWriter) { http.SetCookie(w, &http.Cookie{Name: "pdh_token", Value: "t"}) }

func schleife(w http.ResponseWriter) {
	for _, n := range []string{"pdh_token", "pdh_user_id"} {
		http.SetCookie(w, &http.Cookie{Name: n, MaxAge: -1})
	}
}

func lesen(r *http.Request) { _, _ = r.Cookie("pdh_token"); _, _ = r.Cookie(sessionCookieName) }

func ueberName(w http.ResponseWriter) { http.SetCookie(w, &http.Cookie{Name: sessionCookieName}) }

func behalten(w http.ResponseWriter) { clearSessionCookies(w); setSessionCookieKeepSaver(w, nil) }
`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	writes, keep := sessionCookieSites(f)
	wantW := map[string]int{"var eigen": 1, "direkt": 1, "schleife": 1, "ueberName": 1}
	if len(writes) != len(wantW) {
		t.Errorf("Schreibstellen %v, want %v", writes, wantW)
	}
	for k, n := range wantW {
		if writes[k] != n {
			t.Errorf("%s: %d, want %d (%v)", k, writes[k], n, writes)
		}
	}
	if len(keep) != 1 || keep["behalten"] != 2 {
		t.Errorf("Aufrufe ohne Löschen des Ausweises: %v, want behalten: 2", keep)
	}
}

// Wächter: Das Sitzungs-Cookie wird nur in session_cookie.go gesetzt oder gelöscht, und nur die begründeten Stellen
// lassen dabei den Ausweis des Bildschirmschoners stehen. Ein neuer Weg, der pdh_token selbst setzt (oder
// clearSessionCookies/setSessionCookieKeepSaver ruft), macht den Test rot: dann setSessionCookie bzw.
// endSessionCookies nehmen – sonst überdauert eine Sperre die neue Anmeldung.
func TestSessionCookieWritesCentral(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	writes, keep := map[string]int{}, map[string]int{}
	fset := token.NewFileSet()
	for _, dir := range []string{"internal", "pkg", "cmd"} {
		err = filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			wr, kp := sessionCookieSites(f)
			for k, n := range wr {
				writes[rel+":"+k] += n
			}
			for k, n := range kp {
				keep[rel+":"+k] += n
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(found map[string]int, known map[string]string, what string) {
		var unknown, gone []string
		for k := range found {
			if _, ok := known[k]; !ok {
				unknown = append(unknown, k)
			}
		}
		for k := range known {
			if found[k] == 0 {
				gone = append(gone, k)
			}
		}
		sort.Strings(unknown)
		sort.Strings(gone)
		for _, k := range unknown {
			t.Errorf("%s: %s – setSessionCookie bzw. endSessionCookies nehmen (löschen den Ausweis des Bildschirmschoners) oder mit Begründung eintragen", what, k)
		}
		for _, k := range gone {
			t.Errorf("%s: %s steht in der Liste, kommt aber nicht mehr vor – austragen", what, k)
		}
	}
	check(writes, sessionCookieWriters, "setzt oder löscht pdh_token selbst")
	check(keep, sessionCookieKeepSaver, "lässt den Ausweis des Bildschirmschoners stehen")
}

// respCookieNamed: erstes Cookie name der Antwort (nil = keins).
func respCookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// saverCleared: Die Antwort löscht den Ausweis des Bildschirmschoners (gleiche Merkmale wie beim Setzen).
func saverCleared(t *testing.T, name string, w *httptest.ResponseRecorder) {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == saverPassCookie {
			if c.MaxAge >= 0 || c.Value != "" || c.Path != saverPassPath {
				t.Errorf("%s: Ausweis nicht gelöscht (%+v)", name, c)
			}
			return
		}
	}
	t.Errorf("%s: Antwort löscht den Ausweis des Bildschirmschoners nicht", name)
}

// Rückkehr zum Systemnutzer (Rückkehr-Token) und Ende einer PDH-Sitzung am Terminal ohne Rückkehr-Cookie löschen den
// Ausweis – ohne Datenbank.
func TestSessionWaysClearSaverPassNoDB(t *testing.T) {
	h := &Handler{jwtSecret: "test-geheim"}
	sys := testSessionToken(t, h.jwtSecret, "term1", "system", nil)
	person := testSessionToken(t, h.jwtSecret, "u1", "kurz", jwt.MapClaims{"override": true})
	pass := &http.Cookie{Name: saverPassCookie, Value: "egal"}

	req := httptest.NewRequest(http.MethodPost, "/override-logout", nil)
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: person})
	req.AddCookie(&http.Cookie{Name: "pdh_return_token", Value: sys})
	req.AddCookie(pass)
	w := httptest.NewRecorder()
	h.OverrideLogoutWeb(w, req)
	if c := respCookieNamed(w, "pdh_token"); c == nil || c.Value != sys {
		t.Fatalf("Rückkehr setzt nicht das Systemnutzer-Token")
	}
	saverCleared(t, "Rückkehr-Token", w)

	// PDH-Sitzung am Terminal, eine Terminalseite ohne Rückkehr-Cookie: Sitzung endet
	tsess := testSessionToken(t, h.jwtSecret, "u1", "tsess", jwt.MapClaims{"override": true, "tsess": "01a18200-0000-7000-8000-0000000000b1", "tdev": "d1"})
	req = httptest.NewRequest(http.MethodGet, "/terminal", nil)
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tsess})
	req.AddCookie(pass)
	w = httptest.NewRecorder()
	if !h.pdhHandoffLeave(w, req) {
		t.Fatal("PDH-Sitzung am Terminal nicht beendet")
	}
	if c := respCookieNamed(w, "pdh_token"); c == nil || c.MaxAge >= 0 {
		t.Fatal("Sitzung nicht gelöscht")
	}
	saverCleared(t, "Ende der PDH-Sitzung am Terminal", w)

	// Ende einer Kurzsitzung am Leitstand
	w = httptest.NewRecorder()
	endBoardVisit(w, httptest.NewRequest(http.MethodGet, "/global/", nil))
	saverCleared(t, "Ende der Kurzsitzung am Leitstand", w)
}
