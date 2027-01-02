package web

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func testWebZIP(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testWebBuild() map[string]string {
	return map[string]string{
		"index.html":      `<html><head>` + appWebBaseTag + `</head><body></body></html>`,
		"version.json":    `{"package_name":"pdh_app","version":"1.9.0"}`,
		"main.dart.js":    string(bytes.Repeat([]byte("var a;"), 1000)),
		"assets/a/b.wasm": "x",
	}
}

func TestAppWebStore(t *testing.T) {
	t.Chdir(t.TempDir())
	b, err := appWebStore(bytes.NewReader(testWebZIP(t, testWebBuild())))
	if err != nil || b.Version != "1.9.0" || !appWebIDRe.MatchString(b.ID) {
		t.Fatalf("%+v %v", b, err)
	}
	for _, f := range []string{"index.html", "main.dart.js", "main.dart.js.gz", "assets/a/b.wasm"} {
		if _, err := os.Stat(filepath.Join(b.dir(), f)); err != nil {
			t.Error(err)
		}
	}
	_ = os.RemoveAll(b.dir())
	with := func(name, body string) []byte {
		m := testWebBuild()
		m[name] = body
		return testWebZIP(t, m)
	}
	for name, raw := range map[string][]byte{
		"kein ZIP":            []byte("hallo"),
		"andere App":          with("version.json", `{"package_name":"x","version":"1.9.0"}`),
		"Version falsch":      with("version.json", `{"package_name":"pdh_app","version":"x"}`),
		"falscher Pfad":       with("index.html", `<base href="/">`),
		"Ausbruch":            with("../../boese.txt", "x"),
		"absolut":             with("/etc/boese.txt", "x"),
		"Windows-Pfad":        with(`..\boese.txt`, "x"),
		"gepackt schon dabei": with("main.dart.js.gz", "x"),
	} {
		// „gepackt schon dabei“ scheitert je nach Reihenfolge beim ersten oder zweiten Schreiben
		if b, err := appWebStore(bytes.NewReader(raw)); !errors.Is(err, errAppWebBad) {
			t.Errorf("%s: %+v %v", name, b, err)
		}
	}
	if left, _ := os.ReadDir(filepath.Join("uploads", appWebDir)); len(left) != 0 {
		t.Errorf("abgewiesene Dateien blieben liegen: %d", len(left))
	}
}

func TestAppWebMiddleware(t *testing.T) {
	var got *http.Request
	srv := (&Handler{}).AppWebMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r }))
	for _, c := range []struct {
		name, method, path, site, want string
		web                            bool
		code                           int
	}{
		{"lesen", "GET", "/app/web/v1/work", "same-origin", "/api/app/v1/work", true, 200},
		{"schreiben", "POST", "/app/web/v1/faults", "same-origin", "/api/app/v1/faults", true, 200},
		{"schreiben von fremder Seite", "POST", "/app/web/v1/faults", "cross-site", "", false, 403},
		{"Einrichten gesperrt", "POST", "/app/web/v1/setup/x", "same-origin", "", false, 404},
		{"Anmeldung am PC gesperrt", "POST", "/app/web/v1/login-qr", "same-origin", "", false, 404},
		{"Gerät unverändert", "GET", "/api/app/v1/work", "", "/api/app/v1/work", false, 200},
		{"Seite unverändert", "GET", "/app/web/", "", "/app/web/", false, 200},
	} {
		got = nil
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Header.Set("Sec-Fetch-Site", c.site)
		r.Header.Set("Authorization", "PDHApp x")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		if rec.Code != c.code || (got == nil) != (c.want == "") {
			t.Errorf("%s: %d, weitergereicht %v", c.name, rec.Code, got != nil)
			continue
		}
		if got != nil && (got.URL.Path != c.want || appFromWeb(got) != c.web || c.web && got.Header.Get("Authorization") != "") {
			t.Errorf("%s: %s, web %v", c.name, got.URL.Path, appFromWeb(got))
		}
	}
}

func TestAppWebDBKey(t *testing.T) {
	a, b := &Handler{jwtSecret: "a"}, &Handler{jwtSecret: "b"}
	if k := a.appWebDBKey("1"); len(k) != 64 || k != a.appWebDBKey("1") || k == a.appWebDBKey("2") || k == b.appWebDBKey("1") {
		t.Error("schlüssel hängt nicht an person und server")
	}
}
