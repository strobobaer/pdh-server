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

// Jeder Feldname, der „infra“ enthält und aus Formular oder JSON gelesen wird, ist dem
// Schreibnetz bekannt: geprüft, bewusst ausgenommen (mit Grund) oder parent_id.
func TestConstructionWriteFieldsKnown(t *testing.T) {
	re := regexp.MustCompile(`(?:FormValue\("([^"]*)"\)|PostFormValue\("([^"]*)"\)|Form\["([^"]*)"\]|json:"([^",]*)[,"])`)
	known := map[string]bool{"parent_id": true}
	for _, f := range constructionWriteFields {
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
	unknown := map[string][]string{}
	for _, p := range constructionGoFiles(t) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			name := m[1] + m[2] + m[3] + m[4]
			if !strings.Contains(strings.ToLower(name), "infra") || known[name] {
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
	want("parent_id nur unter /infrastructure", read(form("/storage", "parent_id="+a)))
	want("parent_id unter /infrastructure", read(form("/infrastructure", "parent_id="+a)), a)
	want("parent_id unter /api/v1/infrastructure", read(jsonReq("/api/v1/infrastructure", "application/json", `{"parent_id":"`+a+`"}`)), a)
	want("ausgenommene Felder", read(form("/faults", "infra_name="+a+"&clear_infrastructure=1")))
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
