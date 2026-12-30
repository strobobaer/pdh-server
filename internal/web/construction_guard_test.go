package web

// Projektmodus B1, Aufgabe 5: Schreibnetz für Anlagen im Bau (ohne Datenbank).

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// constructionGoFiles: alle Go-Dateien unter internal/ ohne Tests.
func constructionGoFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join("..", "..", "internal"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 100 {
		t.Fatalf("nur %d Dateien gefunden – Suche kaputt?", len(files))
	}
	return files
}

// constructionAnlageFieldRe: Feldnamen ohne „infra“, die eine Anlage nennen können (Übergeordnetes,
// Ziel, Anlage/Asset/Maschine/Station) – K2 der Prüfung von Aufgabe 5.
var constructionAnlageFieldRe = regexp.MustCompile(`(?i)(^|_)(parent|asset|anlage|plant|machine|maschine|station)(_|$)|^target_id$`)

// constructionKnownFields: dem Schreibnetz bekannte Felder (geprüft, nur auf Wegen der
// Infrastruktur geprüft, bewusst ausgenommen mit Grund).
func constructionKnownFields(t *testing.T) map[string]bool {
	t.Helper()
	known := map[string]bool{}
	for _, f := range constructionWriteFields {
		known[f] = true
	}
	for _, f := range constructionParentFields {
		if known[f] {
			t.Errorf("%q steht in constructionWriteFields und constructionParentFields", f)
		}
		known[f] = true
	}
	for f, why := range constructionWriteFieldsIgnore {
		if strings.TrimSpace(why) == "" {
			t.Errorf("Ausnahme %q ohne Grund", f)
		}
		if known[f] {
			t.Errorf("%q ist geprüft und zugleich ausgenommen", f)
		}
		known[f] = true
	}
	return known
}

// Jeder Feldname, der „infra“ enthält oder nach einer Anlage klingt (constructionAnlageFieldRe) und
// aus Formular oder JSON gelesen wird, ist dem Schreibnetz bekannt: geprüft, nur auf den Wegen der
// Infrastruktur geprüft (constructionParentFields) oder bewusst ausgenommen (mit Grund).
func TestConstructionWriteFieldsKnown(t *testing.T) {
	re := regexp.MustCompile(`(?:FormValue\("([^"]*)"\)|PostFormValue\("([^"]*)"\)|Form\["([^"]*)"\]|json:"([^",]*)[,"])`)
	known := constructionKnownFields(t)
	unknown := map[string][]string{}
	for _, p := range constructionGoFiles(t) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			name := m[1] + m[2] + m[3] + m[4]
			if known[name] || (!strings.Contains(strings.ToLower(name), "infra") && !constructionAnlageFieldRe.MatchString(name)) {
				continue
			}
			unknown[name] = append(unknown[name], filepath.Base(p))
		}
	}
	var names []string
	for n := range unknown {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t.Errorf("Feld %q (%s) fehlt in constructionWriteFields oder constructionWriteFieldsIgnore", n, strings.Join(unknown[n], ", "))
	}
}

// constructionAnlageCalls: Aufrufe, deren Argumente eine Anlage nennen (Recht am übergeordneten
// Element, Verschieben, Stammdaten, Kopieren) – wie jeder Aufruf mit dem Typ "infrastructure".
var constructionAnlageCalls = map[string]bool{"infraParentAllowed": true, "infraMove": true, "infraMasterAllowed": true,
	"infraConstructionMoveAllowed": true, "infraCopyConstructionAllowed": true, "infraBulkReuseAllowed": true}

// Feldwächter über den Fluss (K2): Wandert ein Formularfeld – gleich welchen Namens – in einer
// Funktion in eine Prüfung oder Änderung an einer Anlage (Aufruf mit "infrastructure" oder aus
// constructionAnlageCalls), muss das Schreibnetz es kennen. So fällt auch ein neues Anlagenfeld auf,
// dessen Name nicht nach einer Anlage klingt.
func TestConstructionFieldFlowKnown(t *testing.T) {
	known := constructionKnownFields(t)
	formField := func(e ast.Expr) string { // r.FormValue("x"), auch in strings.TrimSpace(…)
		var name string
		ast.Inspect(e, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || name != "" {
				return name == ""
			}
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "FormValue" || sel.Sel.Name == "PostFormValue") && len(c.Args) == 1 {
				if lit, ok := c.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					name, _ = strconv.Unquote(lit.Value)
				}
			}
			return name == ""
		})
		return name
	}
	var found []string
	checked := 0
	dir := "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		if en.IsDir() || !strings.HasSuffix(en.Name(), ".go") || strings.HasSuffix(en.Name(), "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, filepath.Join(dir, en.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			vars := map[string]string{} // Variable -> Formularfeld
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch s := n.(type) {
				case *ast.AssignStmt:
					if len(s.Lhs) == len(s.Rhs) {
						for i, l := range s.Lhs {
							if id, ok := l.(*ast.Ident); ok {
								if f := formField(s.Rhs[i]); f != "" {
									vars[id.Name] = f
								}
							}
						}
					}
				case *ast.CallExpr:
					anlage := false
					if sel, ok := s.Fun.(*ast.SelectorExpr); ok && constructionAnlageCalls[sel.Sel.Name] {
						anlage = true
					}
					for _, a := range s.Args {
						if lit, ok := a.(*ast.BasicLit); ok && lit.Value == `"infrastructure"` {
							anlage = true
						}
					}
					if !anlage {
						return true
					}
					checked++
					for _, a := range s.Args {
						f := formField(a)
						if id, ok := a.(*ast.Ident); ok && f == "" {
							f = vars[id.Name]
						}
						if f != "" && !known[f] {
							found = append(found, en.Name()+":"+fn.Name.Name+": "+f)
						}
					}
				}
				return true
			})
		}
	}
	if checked < 50 {
		t.Fatalf("nur %d Aufrufe an Anlagen gefunden – Suche kaputt?", checked)
	}
	sort.Strings(found)
	for _, f := range found {
		t.Errorf("Formularfeld fließt in eine Anlage, ist dem Schreibnetz aber unbekannt (constructionWriteFields, constructionParentFields oder constructionWriteFieldsIgnore mit Grund): %s", f)
	}
}

// Übergeordnetes beim Anlegen, Bearbeiten und Ziehen (parent_id, parent) prüft das Schreibnetz auf
// den Wegen der Infrastruktur, nicht beim Lager (dort ist es ein Lagerort).
func TestConstructionParentFieldsByPath(t *testing.T) {
	const id = "01a24ee2-626a-7f37-a101-acad789ba20a"
	has := func(path, f string) bool {
		for _, x := range constructionFieldsFor(path) {
			if x == f {
				return true
			}
		}
		return false
	}
	for _, p := range []string{"/infrastructure", "/infrastructure/bulk", "/infrastructure/" + id + "/move", "/infrastructure/" + id + "/edit", "/api/v1/infrastructure"} {
		for _, f := range []string{"parent", "parent_id", "target_id"} {
			if !has(p, f) {
				t.Errorf("%s: %s nicht geprüft", p, f)
			}
		}
	}
	for _, p := range []string{"/storage/" + id + "/move", "/storage", "/tickets"} {
		for _, f := range []string{"parent", "parent_id"} {
			if has(p, f) {
				t.Errorf("%s: %s als Anlage geprüft", p, f)
			}
		}
	}
}

// constructionCallers: alle Funktionen (ohne Tests) im Ordner dir, die name( aufrufen, und
// darunter die, die constructionGuardForm nicht aufrufen.
func constructionCallers(t *testing.T, dir, name string) (callers, unguarded []string) {
	t.Helper()
	call := regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])` + regexp.QuoteMeta(name) + `\(`)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !call.Match(src) {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == name {
				continue
			}
			body := string(src[fset.Position(fn.Body.Pos()).Offset:fset.Position(fn.Body.End()).Offset])
			if !call.MatchString(body) {
				continue
			}
			callers = append(callers, fn.Name.Name)
			if !strings.Contains(body, "constructionGuardForm(") {
				unguarded = append(unguarded, e.Name()+":"+fn.Name.Name)
			}
		}
	}
	return callers, unguarded
}

// constructionMultipartExempt: Dateien, deren ParseMultipartForm keine Anlage liest.
var constructionMultipartExempt = map[string]string{
	"backup.go": "liest nur die Sicherungsdatei (MultipartReader), kein Anlagenfeld",
}

// Jede Funktion mit ParseMultipartForm in einer Datei, die ein geprüftes Anlagenfeld liest,
// prüft danach selbst (constructionGuardForm) – das Schreibnetz liest große multipart-Körper nicht.
func TestConstructionMultipartGuarded(t *testing.T) {
	var access []*regexp.Regexp
	for _, f := range constructionWriteFields {
		q := regexp.QuoteMeta(f)
		access = append(access, regexp.MustCompile(`(?:FormValue\("`+q+`"\)|PostFormValue\("`+q+`"\)|Form\["`+q+`"\]|v\("`+q+`"\))`))
	}
	for f, why := range constructionMultipartExempt {
		if strings.TrimSpace(why) == "" {
			t.Errorf("Ausnahme %s ohne Grund", f)
		}
	}
	checked := 0
	for _, p := range constructionGoFiles(t) {
		if _, ok := constructionMultipartExempt[filepath.Base(p)]; ok {
			continue
		}
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(src, []byte("ParseMultipartForm(")) {
			continue
		}
		reads := ""
		for i, re := range access {
			if re.Match(src) {
				reads = constructionWriteFields[i]
				break
			}
		}
		if reads == "" {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			body := string(src[fset.Position(fn.Body.Pos()).Offset:fset.Position(fn.Body.End()).Offset])
			if !strings.Contains(body, "ParseMultipartForm(") {
				continue
			}
			checked++
			if strings.Contains(body, "constructionGuardForm(") {
				continue
			}
			// Eine freie Hilfsfunktion (ohne Handler) darf die Prüfung ihren Aufrufern
			// überlassen – dann muss aber jeder Aufrufer im Paket sie selbst aufrufen.
			if fn.Recv == nil {
				callers, unguarded := constructionCallers(t, filepath.Dir(p), fn.Name.Name)
				if len(callers) > 0 && len(unguarded) == 0 {
					continue
				}
				if len(callers) > 0 {
					t.Errorf("%s: %s liest multipart (Datei nutzt %q); diese Aufrufer prüfen nicht mit constructionGuardForm: %s",
						filepath.Base(p), fn.Name.Name, reads, strings.Join(unguarded, ", "))
					continue
				}
			}
			t.Errorf("%s: %s liest multipart (Datei nutzt %q), ruft aber constructionGuardForm nicht auf", filepath.Base(p), fn.Name.Name, reads)
		}
	}
	if checked == 0 {
		t.Fatal("keine Funktion mit ParseMultipartForm und Anlagenfeld gefunden – Suche kaputt?")
	}
}

func TestConstructionKeep(t *testing.T) {
	const a, b = "0190a1b2-0000-7000-8000-000000000001", "0190a1b2-0000-7000-8000-000000000002"
	cases := []struct {
		name         string
		locked       bool
		sent, stored string
		loadErr      error
		want         bool
	}{
		{"nicht gesperrt", false, a, b, nil, true},
		{"nicht gesperrt, Ladefehler egal", false, a, "", errors.New("x"), true},
		{"gesperrt, gleich gespeichert", true, a, a, nil, true},
		{"gesperrt, gleich in anderer Schreibweise", true, strings.ToUpper(a), a, nil, true},
		{"gesperrt, anders", true, a, b, nil, false},
		{"gesperrt, bisher ohne Anlage", true, a, "", nil, false},
		{"gesperrt, Ladefehler", true, a, a, errors.New("x"), false},
	}
	for _, c := range cases {
		if got := constructionKeepDecide(c.locked, c.sent, c.stored, c.loadErr); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

// Kennungen in jeder Schreibweise, die PostgreSQL annimmt, werden erkannt.
func TestConstructionUUIDForms(t *testing.T) {
	const id = "0190a1b2-c3d4-7e5f-8a6b-1c2d3e4f5a6b"
	for _, in := range []string{id, strings.ToUpper(id), " " + id + " ", "{" + id + "}", "urn:uuid:" + id, strings.ReplaceAll(id, "-", ""),
		"0190A1B2C3D47E5F8A6B1C2D3E4F5A6B", "0190-a1b2-c3d4-7e5f-8a6b-1c2d-3e4f-5a6b"} {
		if got := constructionUUID(in); got != id {
			t.Errorf("%q -> %q", in, got)
		}
	}
	for _, in := range []string{"", "Halle", "0190a1b2", id + "0"} {
		if got := constructionUUID(in); got != "" {
			t.Errorf("%q -> %q, erwartet leer", in, got)
		}
	}
}

// Felder aus Abfrage-Teil, Formular, JSON (auch Groß-/Kleinschreibung und Arrays) und kleinem
// multipart-Körper; der Körper bleibt für den Handler lesbar.
func TestConstructionRequestValues(t *testing.T) {
	const a, b, c = "0190a1b2-0000-7000-8000-00000000000a", "0190a1b2-0000-7000-8000-00000000000b", "0190a1b2-0000-7000-8000-00000000000c"
	read := func(req *http.Request) []string {
		t.Helper()
		in, ok := constructionRequestValues(req, constructionFieldsFor(req.URL.Path), "")
		if !ok {
			t.Fatalf("%s: nicht lesbar", req.URL)
		}
		var out []string
		for _, v := range in.ids {
			out = append(out, v)
		}
		sort.Strings(out)
		if req.Body != nil {
			rest, _ := io.ReadAll(req.Body)
			if len(rest) == 0 && req.ContentLength > 0 {
				t.Errorf("%s: Körper nicht wiederhergestellt", req.URL)
			}
		}
		return out
	}
	want := func(name string, got []string, exp ...string) {
		t.Helper()
		sort.Strings(exp)
		if strings.Join(got, ",") != strings.Join(exp, ",") {
			t.Errorf("%s: %v, erwartet %v", name, got, exp)
		}
	}
	form := func(path, body string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	}
	jsonReq := func(path, ct, body string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		return r
	}
	want("Formular", read(form("/faults", "title=x&infrastructure_id="+a+"&infra_name=Halle")), a)
	want("Abfrage-Teil", read(form("/faults?infra="+b, "title=x")), b)
	want("Liste mit Komma", read(form("/terminal/slides", "infra_ids="+a+","+b+"&sf_infra_pick="+c)), a, b, c)
	want("JSON", read(jsonReq("/api/v1/faults", "application/json", `{"title":"x","infrastructure_id":"`+a+`"}`)), a)
	want("JSON andere Schreibweise des Schlüssels", read(jsonReq("/api/v1/faults", "application/json", `{"Infrastructure_ID":"`+strings.ToUpper(a)+`"}`)), a)
	want("JSON ohne Content-Type", read(jsonReq("/api/v1/faults", "", `{"infraId":"`+a+`"}`)), a)
	want("JSON als Formular ausgegeben", read(jsonReq("/api/v1/faults", "application/x-www-form-urlencoded", `{"infrastructure_id":"`+a+`"}`)), a)
	want("JSON-Liste von Objekten", read(jsonReq("/api/v1/x", "application/json", `[{"infrastructure_id":"`+a+`"},{"station_infra_id":"`+b+`"}]`)), a, b)
	want("JSON-Liste von Kennungen", read(jsonReq("/api/v1/x", "application/json", `{"infra_ids":["`+a+`","`+b+`"]}`)), a, b)
	// A1 (Prüfung von Aufgabe 6): Anlagenfelder in jeder Tiefe – Rundgang-Stationen. Bekannte Grenze
	// (N4): ein Objekt als Wert eines Anlagenfelds ({"infrastructure":{"id":"…"}}) gilt nicht als
	// Anlage – kein Handler nimmt diese Form an; kommt eine solche Form dazu, hier einen Fall ergänzen.
	want("JSON verschachtelt (Rundgang-Stationen)", read(jsonReq("/api/v1/maintenance/plans", "application/json",
		`{"name":"R","infrastructure_id":"`+a+`","checklists":[{"template_id":"t","infrastructure_id":"`+b+`"}]}`)), a, b)
	want("JSON tief verschachtelt", read(jsonReq("/api/v1/x", "application/json", `{"a":{"b":[[{"c":{"infraId":"`+c+`"}}]]}}`)), c)
	want("JSON-Liste mit verschachtelter Liste", read(jsonReq("/api/v1/x", "application/json", `[[{"infrastructure_id":"`+a+`"}]]`)), a)
	deep := strings.Repeat(`{"x":`, constructionJSONMaxDepth+2) + `{"infrastructure_id":"` + a + `"}` + strings.Repeat("}", constructionJSONMaxDepth+2)
	if _, ok := constructionRequestValues(jsonReq("/api/v1/x", "application/json", deep), constructionFieldsFor("/api/v1/x"), ""); ok {
		t.Error("zu tief verschachteltes JSON gilt als lesbar")
	}
	want("parent_id nur unter /infrastructure", read(form("/storage", "parent_id="+a)))
	want("parent_id unter /infrastructure", read(form("/infrastructure", "parent_id="+a)), a)
	want("parent_id unter /api/v1/infrastructure", read(jsonReq("/api/v1/infrastructure", "application/json", `{"parent_id":"`+a+`"}`)), a)
	want("ausgenommene Felder", read(form("/faults", "infra_name="+a+"&clear_infrastructure=1")))
	// Aufgabe 6 (K2): Anlagenfelder ohne „infra“ im Namen
	want("parent beim Ziehen unter /infrastructure", read(form("/infrastructure/"+c+"/move", "parent="+a+"&from="+b)), a)
	want("parent beim Ziehen im Lager", read(form("/storage/"+c+"/move", "parent="+a)))
	want("Meldetext einer Anlage zuordnen", read(form("/infrastructure/easy-texts", "text=x&assign="+a)), a)
	want("Störung aus der App", read(jsonReq("/api/app/v1/faults", "application/json", `{"asset_id":"`+a+`","title":"x"}`)), a)
	want("Ziel beim Kopieren", read(form("/infrastructure/"+c+"/copy", "target_id="+a+"&children=1")), a)
	want("JSON mit multipart-Kopf", read(jsonReq("/api/v1/faults", "multipart/form-data; boundary=x", `{"infrastructure_id":"`+a+`"}`)), a)

	// kleiner multipart-Körper (FormData ohne Datei) wird gelesen
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("infrastructure_id", b)
	fw, _ := mw.CreateFormFile("files", "foto.jpg")
	_, _ = fw.Write([]byte("jpg"))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/time/start-web", bytes.NewReader(mp.Bytes()))
	r.Header.Set("Content-Type", mw.FormDataContentType())
	want("kleiner multipart-Körper", read(r), b)

	// zu großer Körper: nicht lesbar (das Netz lehnt dann ab)
	big := form("/faults", "x="+strings.Repeat("a", constructionGuardMaxBody)+"&infrastructure_id="+a)
	if _, ok := constructionRequestValues(big, constructionFieldsFor("/faults"), ""); ok {
		t.Error("zu großer Körper gilt als lesbar")
	}
	// großer multipart-Körper (Datei): nicht gelesen, aber erlaubt – der Handler prüft selbst
	mp.Reset()
	mw = multipart.NewWriter(&mp)
	fw, _ = mw.CreateFormFile("files", "foto.jpg")
	_, _ = fw.Write(bytes.Repeat([]byte("x"), constructionGuardMaxBody+10))
	_ = mw.WriteField("infrastructure_id", b)
	_ = mw.Close()
	size := mp.Len()
	r = httptest.NewRequest(http.MethodPost, "/time/start-web", bytes.NewReader(mp.Bytes()))
	r.Header.Set("Content-Type", mw.FormDataContentType())
	in, ok := constructionRequestValues(r, constructionFieldsFor("/time/start-web"), "")
	if !ok || len(in.ids) != 0 {
		t.Errorf("großer multipart-Körper: ok=%v, %v", ok, in.ids)
	}
	if rest, _ := io.ReadAll(r.Body); len(rest) != size {
		t.Errorf("großer multipart-Körper: %d von %d Bytes übrig", len(rest), size)
	}
}

// W2: Die Kennung eines Keep-Wegs mit IDField kommt nur aus dem obersten JSON-Objekt – nie aus dem
// Abfrage-Teil oder einem Formular, nie aus Listen; mehrere Schlüssel dafür sind unbestimmt.
func TestConstructionKeepIDSource(t *testing.T) {
	const a, b, c = "0190a1b2-0000-7000-8000-00000000000a", "0190a1b2-0000-7000-8000-00000000000b", "0190a1b2-0000-7000-8000-00000000000c"
	const path = "/energy/meters/save-web"
	keep, _ := constructionKeepFor(path)
	if keep == nil || keep.IDField != "id" {
		t.Fatalf("Keep-Weg %s fehlt oder ohne IDField", path)
	}
	read := func(name, target, ct, body string) constructionInput {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		in, ok := constructionRequestValues(r, constructionFieldsFor(path), keep.IDField)
		if !ok {
			t.Fatalf("%s: nicht lesbar", name)
		}
		return in
	}
	check := func(name string, in constructionInput, recID string, ambiguous bool) {
		t.Helper()
		if in.recID != recID || in.recAmbiguous != ambiguous {
			t.Errorf("%s: recID=%q unbestimmt=%v, erwartet %q/%v", name, in.recID, in.recAmbiguous, recID, ambiguous)
		}
	}
	body := `{"id":"` + b + `","infrastructure_id":"` + c + `"}`
	check("Abfrage-Teil zählt nicht", read("q", path+"?id="+a, "application/json", body), b, false)
	check("nur Abfrage-Teil", read("q2", path+"?id="+a, "application/json", `{"infrastructure_id":"`+c+`"}`), "", false)
	check("Formular zählt nicht", read("f", path, "application/x-www-form-urlencoded", "id="+a+"&infrastructure_id="+c), "", false)
	check("id und ID", read("d", path, "application/json", `{"id":"`+a+`","ID":"`+b+`","infrastructure_id":"`+c+`"}`), "", true)
	check("ID allein", read("u", path, "application/json", `{"ID":"`+a+`","infrastructure_id":"`+c+`"}`), a, false)
	check("Liste", read("l", path, "application/json", `[{"id":"`+a+`","infrastructure_id":"`+c+`"}]`), "", false)
	check("zweiter Wert zählt nicht", read("z", path, "application/json", body+` {"id":"`+a+`"}`), b, false)
}

// W3: durchgereichte Dienste prüft das Schreibnetz nicht – nur genau ihre Wege.
func TestConstructionProxyPath(t *testing.T) {
	for _, p := range []string{"/n8n", "/n8n/webhook/abc", "/pgadmin/browser/", "/grafana", "/grafana/api/ds/query", "/code/x"} {
		if !constructionProxyPath(p) {
			t.Errorf("%s gilt nicht als Dienst", p)
		}
	}
	for _, p := range []string{"/n8nx", "/codes", "/api/v1/grafana", "/faults", "/", "/infrastructure/code"} {
		if constructionProxyPath(p) {
			t.Errorf("%s gilt als Dienst", p)
		}
	}
}

// Die Liste der durchgereichten Dienste deckt sich mit den Proxy-Wegen in main.go und handler.go;
// ein neuer ReverseProxy fällt auf.
func TestConstructionProxyPrefixesComplete(t *testing.T) {
	want := map[string]bool{}
	mainSrc, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`range \[\]string\{([^}]*)\} \{\s*r\.Handle\("/"\+tool, webHandler\.AdminToolProxy\(tool\)\)`).FindSubmatch(mainSrc)
	if m == nil {
		t.Fatal("Schleife der AdminToolProxy-Wege in main.go nicht gefunden")
	}
	for _, s := range regexp.MustCompile(`"([a-z0-9]+)"`).FindAllSubmatch(m[1], -1) {
		want["/"+string(s[1])] = true
	}
	handlerSrc, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range regexp.MustCompile(`r\.Handle\("(/[a-z0-9]+)", http\.HandlerFunc\(h\.[A-Za-z]*Proxy\)\)`).FindAllSubmatch(handlerSrc, -1) {
		want[string(s[1])] = true
	}
	have := map[string]bool{}
	for _, p := range constructionProxyPrefixes {
		have[p] = true
	}
	for p := range want {
		if !have[p] {
			t.Errorf("Proxy-Weg %s fehlt in constructionProxyPrefixes", p)
		}
	}
	for p := range have {
		if !want[p] {
			t.Errorf("%s in constructionProxyPrefixes ist kein Proxy-Weg", p)
		}
	}
	// Jeder ReverseProxy gehört zu einem der bekannten Dienste.
	known := map[string]bool{"admin_tools_proxy.go": true, "codeserver_proxy.go": true, "grafana_proxy.go": true,
		"relay.go": true} // internal/inet: läuft als eigener Dienst des Servers (Internetzugang), kein Weg im PDH
	for _, p := range constructionGoFiles(t) {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(src, []byte("httputil.ReverseProxy")) || bytes.Contains(src, []byte("NewSingleHostReverseProxy")) {
			if !known[filepath.Base(p)] {
				t.Errorf("%s baut einen ReverseProxy – Weg in constructionProxyPrefixes aufnehmen oder bewusst prüfen", p)
			}
		}
	}
}

// W3: Jeder eigene Handler, der einen Körper ohne multipart begrenzt, nimmt höchstens so viel an,
// wie das Schreibnetz liest (constructionGuardMaxBody) – sonst sperrte das Netz Erlaubtes als „zu groß“.
func TestConstructionGuardReadsOwnLimits(t *testing.T) {
	// Konstanten aller Pakete unter internal/ („paket.Name“ und im eigenen Paket „Name“)
	type constDecl struct {
		pkg  string
		expr ast.Expr
	}
	decls := map[string]constDecl{}
	type limitCall struct {
		pkg, where string
		expr       ast.Expr
	}
	var calls []limitCall
	for _, p := range constructionGoFiles(t) {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		pkg := file.Name.Name
		for _, d := range file.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.CONST {
				for _, s := range g.Specs {
					vs := s.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							decls[pkg+"."+n.Name] = constDecl{pkg, vs.Values[i]}
						}
					}
				}
			}
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == "secLimitBody" {
				continue // secLimitBody: einstellbare äußere Grenze (Vorgabe 5 MB)
			}
			body := string(src[fset.Position(fn.Body.Pos()).Offset:fset.Position(fn.Body.End()).Offset])
			if strings.Contains(body, "ParseMultipartForm(") || strings.Contains(body, "MultipartReader(") || strings.Contains(body, "FormFile(") ||
				(strings.Contains(body, "attachments.NewService(") && strings.Contains(body, ").Upload(")) {
				continue // Dateien (attachments.Upload liest multipart): prüft der Handler selbst (TestConstructionMultipartGuarded)
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				ce, ok := n.(*ast.CallExpr)
				if !ok || len(ce.Args) != 3 {
					return true
				}
				if sel, ok := ce.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "MaxBytesReader" {
					calls = append(calls, limitCall{pkg, filepath.Base(p) + ":" + fn.Name.Name, ce.Args[2]})
				}
				return true
			})
		}
	}
	var eval func(pkg string, e ast.Expr) (int64, bool)
	eval = func(pkg string, e ast.Expr) (int64, bool) {
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind != token.INT {
				return 0, false
			}
			v, err := strconv.ParseInt(x.Value, 0, 64)
			return v, err == nil
		case *ast.ParenExpr:
			return eval(pkg, x.X)
		case *ast.Ident:
			d, ok := decls[pkg+"."+x.Name]
			if !ok {
				return 0, false
			}
			return eval(d.pkg, d.expr)
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			if !ok {
				return 0, false
			}
			d, ok := decls[id.Name+"."+x.Sel.Name]
			if !ok {
				return 0, false
			}
			return eval(d.pkg, d.expr)
		case *ast.BinaryExpr:
			l, ok1 := eval(pkg, x.X)
			r, ok2 := eval(pkg, x.Y)
			if !ok1 || !ok2 {
				return 0, false
			}
			switch x.Op {
			case token.ADD:
				return l + r, true
			case token.SUB:
				return l - r, true
			case token.MUL:
				return l * r, true
			case token.SHL:
				return l << r, true
			}
		}
		return 0, false
	}
	if len(calls) < 20 {
		t.Fatalf("nur %d Grenzen gefunden – Suche kaputt?", len(calls))
	}
	for _, c := range calls {
		v, ok := eval(c.pkg, c.expr)
		switch {
		case !ok:
			t.Errorf("%s: Grenze nicht bestimmbar", c.where)
		case v > constructionGuardMaxBody:
			t.Errorf("%s: nimmt %d Bytes ohne multipart an, das Schreibnetz liest %d", c.where, v, constructionGuardMaxBody)
		}
	}
}
