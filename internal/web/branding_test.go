package web

import (
	"bytes"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"image/png"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func testPNG(t *testing.T, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, x%h, color.RGBA{200, 30, 30, 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestValidateLogo(t *testing.T) {
	if ext, err := validateLogo(testPNG(t, 120, 40)); err != nil || ext != ".png" {
		t.Errorf("PNG: %q %v", ext, err)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)
	if _, err := validateLogo(svg); err == nil {
		t.Error("SVG akzeptiert")
	}
	if _, err := validateLogo(testPNG(t, 8, 8)); err == nil {
		t.Error("zu kleines Bild akzeptiert")
	}
	if _, err := validateLogo(nil); err == nil {
		t.Error("leere Datei akzeptiert")
	}
}

func TestExportsWithLogo(t *testing.T) {
	dir := t.TempDir()
	logo := filepath.Join(dir, "logo.png")
	if err := os.WriteFile(logo, testPNG(t, 300, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if w, h := imageSize(logo); w != 300 || h != 100 {
		t.Fatalf("imageSize %d×%d", w, h)
	}
	pdfPath := filepath.Join(dir, "a.pdf")
	if err := writePDFExport(pdfPath, "Bericht", "P", testExportMappings(), logo); err != nil {
		t.Fatalf("PDF mit Logo: %v", err)
	}
	withLogo, _ := os.Stat(pdfPath)
	plain := filepath.Join(dir, "b.pdf")
	_ = writePDFExport(plain, "Bericht", "P", testExportMappings(), "")
	without, _ := os.Stat(plain)
	if withLogo.Size() <= without.Size() {
		t.Errorf("Logo scheint im PDF zu fehlen (%d ≤ %d)", withLogo.Size(), without.Size())
	}
	// defektes Logo verhindert den Export nicht
	bad := filepath.Join(dir, "bad.png")
	_ = os.WriteFile(bad, []byte("kein bild"), 0o644)
	if err := writePDFExport(filepath.Join(dir, "c.pdf"), "x", "P", testExportMappings(), bad); err != nil {
		t.Errorf("defektes Logo: %v", err)
	}

	xlsx := filepath.Join(dir, "a.xlsx")
	if err := writeExcelExport(xlsx, "Werte", testExportMappings(), logo); err != nil {
		t.Fatalf("Excel mit Logo: %v", err)
	}
	f, err := excelize.OpenFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pics, err := f.GetPictures("Werte", "F1")
	if err != nil || len(pics) != 1 {
		t.Errorf("Excel-Logo fehlt: %d %v", len(pics), err)
	}
	if v, _ := f.GetCellValue("Werte", "A1"); v != "Feld" {
		t.Errorf("Tabelle verschoben: A1=%q", v)
	}
}

func TestBrandingInLayout(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := ServerConfigData{EnvFile: ".env", FileWritable: true}
	d.Brand = Branding{AppName: "Werk Süd", AppLogo: "/uploads/branding/app-1.png", ExportLogo: "/uploads/branding/app-1.png", ExportSame: true, PrintLogo: "/uploads/branding/print-1.png"}
	d.Title = "Server-Einstellungen"
	out := renderPage(t, tmpl, "server_config", d)
	for _, want := range []string{`class="logo-img" src="/uploads/branding/app-1.png"`, `rel="icon"`, "Werk Süd – Server-Einstellungen",
		`class="print-brand"`, "/uploads/branding/print-1.png", "Erscheinungsbild", "/admin/branding/export/upload", "wie App-Logo"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	// ohne Logo: wie bisher "P"
	out = renderPage(t, tmpl, "server_config", ServerConfigData{})
	if !strings.Contains(out, `<div class="logo-icon">P</div>`) || !strings.Contains(out, ">PDH<") {
		t.Error("Standard-Logo fehlt")
	}
}

func TestBackupPageShowsUpdateOption(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "backup", BackupPageData{Components: backupComponents, Weekdays: weekdayNames, OnUpdate: true, OnUpdateKeep: 5,
		Files: []backupFileView{{ID: "u1", Name: "pdh-backup-1-update.zip", Kind: "update", KindLabel: backupKindLabels["update"], Components: []string{"database"}}}})
	for _, want := range []string{"Automatisch bei jedem Update", "/admin/backup/update-settings", `name="keep" value="5"`, "Vor Update"} {
		if !strings.Contains(out, want) {
			t.Errorf("Datensicherung enthält %q nicht", want)
		}
	}
	if atoiDefault("x", 5) != 5 || atoiDefault("7", 5) != 7 || atoiDefault("0", 5) != 5 {
		t.Error("atoiDefault")
	}
}

func TestValidateLoginBG(t *testing.T) {
	if ext, err := validateLoginBG(testPNG(t, 640, 480)); err != nil || ext != ".png" {
		t.Errorf("PNG: %q %v", ext, err)
	}
	if ext, err := validateLoginBG(testJPEG(t, 640, 480)); err != nil || ext != ".jpg" {
		t.Errorf("JPEG: %q %v", ext, err)
	}
	var gifBuf bytes.Buffer
	_ = gif.Encode(&gifBuf, image.NewPaletted(image.Rect(0, 0, 640, 480), palette.Plan9), nil)
	for name, data := range map[string][]byte{
		"SVG":      []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`),
		"GIF":      gifBuf.Bytes(),
		"Text":     []byte("kein Bild"),
		"leer":     nil,
		"zu klein": testPNG(t, 100, 100),
		"zu groß":  append(testPNG(t, 640, 480), make([]byte, loginBGMaxBytes+1)...),
		"zu breit": testPNG(t, 7000, 320),
		"Skript":   []byte("GIF89a<script>"),
	} {
		if _, err := validateLoginBG(data); err == nil {
			t.Errorf("%s akzeptiert", name)
		}
	}
}

func TestLoginBGURLOnlyBrandingPath(t *testing.T) {
	good := "/uploads/branding/login-bg-0123abcd.jpg"
	if loginBGURL(good) != good {
		t.Error("gültiger Pfad abgelehnt")
	}
	for _, bad := range []string{"", "https://evil.example/x.png", "//evil.example/x.png", "/uploads/ticket/x.png",
		"/uploads/branding/../ticket/x.png", "/uploads/branding/a/b.png", "/uploads/branding/x.svg", "/uploads/branding/x.gif",
		"/uploads/branding/x.png?a=1", "/uploads/branding/x.png\")", "/uploads/branding/.png", "/uploads/branding/", "/uploads/branding%2f..%2fx.png",
		"javascript:alert(1)", "/uploads/branding/x y.png"} {
		if loginBGURL(bad) != "" {
			t.Errorf("%q nicht abgelehnt", bad)
		}
	}
}

func TestParseLoginBGDim(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "35": 35, "80": 80, " 50 ": 50} {
		if n, ok := parseLoginBGDim(in); !ok || n != want {
			t.Errorf("%q: %d %v", in, n, ok)
		}
	}
	for _, bad := range []string{"", "-1", "81", "100", "1e1", "35%", "abc", "3.5", "0x10", "99999"} {
		if _, ok := parseLoginBGDim(bad); ok {
			t.Errorf("%q akzeptiert", bad)
		}
	}
}

func TestLoginPageBackground(t *testing.T) {
	root := filepath.Join("..", "..", "web", "templates")
	lt, err := template.New("login.gohtml").Funcs(TemplateFuncs()).ParseFiles(filepath.Join(root, "login.gohtml"), filepath.Join(root, "widgets", "lang_switch.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	login := func(b Branding) string {
		var buf bytes.Buffer
		if err := lt.Execute(&buf, LoginData{Lang: defaultLang, Brand: b}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	out := login(Branding{AppName: "PDH", LoginBG: "/uploads/branding/login-bg-1.jpg", LoginBGDim: 50})
	for _, want := range []string{`class="login-bg"`, "/uploads/branding/login-bg-1.jpg", "black 50%"} {
		if !strings.Contains(out, want) {
			t.Errorf("Anmeldeseite mit Bild enthält %q nicht", want)
		}
	}
	out = login(Branding{AppName: "PDH", LoginBGDim: 35})
	if strings.Contains(out, "login-bg") || strings.Contains(out, "/uploads/branding/login") {
		t.Error("Anmeldeseite ohne Bild zeigt Hintergrund")
	}
	tmpl := loadTestTemplates(t)
	out = renderPage(t, tmpl, "server_config", ServerConfigData{})
	for _, want := range []string{"Anmelde-Hintergrund", "/admin/branding/login-bg/upload", "/admin/branding/login-bg/dim", `name="dim" min="0" max="80"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Server-Einstellungen enthalten %q nicht", want)
		}
	}
}

func TestLoginBGWritePathsGated(t *testing.T) {
	h := &Handler{}
	for name, fn := range map[string]http.HandlerFunc{"upload": h.BrandingLoginBGUploadWeb, "delete": h.BrandingLoginBGDeleteWeb, "dim": h.BrandingLoginBGDimWeb} {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest("POST", "/admin/branding/login-bg/"+name, nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, rec.Code)
		}
	}
}
