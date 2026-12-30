package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkImageFallback(t *testing.T) {
	own, login := "/uploads/branding/work-bg-1.png", "/uploads/branding/login-bg-1.jpg"
	for _, c := range []struct {
		b    Branding
		want string
	}{
		{Branding{}, ""},
		{Branding{LoginBG: login}, login},
		{Branding{WorkBG: own}, own},
		{Branding{WorkBG: own, LoginBG: login}, own},
	} {
		if got := c.b.WorkImage(); got != c.want {
			t.Errorf("%+v: %q statt %q", c.b, got, c.want)
		}
	}
}

func TestParseWorkBGTransp(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "85": 85, " 100 ": 100} {
		if n, ok := parseWorkBGTransp(in); !ok || n != want {
			t.Errorf("%q: %d %v", in, n, ok)
		}
	}
	for _, bad := range []string{"", "-1", "101", "1.5", "abc", "0100"} {
		if _, ok := parseWorkBGTransp(bad); ok {
			t.Errorf("%q angenommen", bad)
		}
	}
}

// Neue Oberfläche: Bild und Transparenz nur neben einem Baum und nur, wenn es ein Bild gibt.
func TestFrameWorkBackground(t *testing.T) {
	render := func(b Branding) string {
		d := InventoryListData{Total: 1}
		d.Title = "Ersatzteillager"
		d.Brand = b
		d.Look = d.Brand.DefaultLook()
		d.NewFrame = true
		d.Stock = &stockFrame{Page: "parts", Tree: stockTreeRenderView()}
		return renderFrameForTest(t, "inventory", d)
	}
	out := render(Branding{LoginBG: "/uploads/branding/login-bg-ab12.jpg", WorkBGTransp: 85})
	mustContain(t, "Anmeldebild als Ersatz", out, `<div class="wt wt-bg" data-wt-kind="lager"`, "--wt-bg:url(", "login-bg-ab12.jpg", "--wt-bg-t:85%")
	out = render(Branding{LoginBG: "/uploads/branding/login-bg-ab12.jpg", WorkBG: "/uploads/branding/work-bg-cd34.webp", WorkBGTransp: 0})
	mustContain(t, "eigenes Bild", out, "work-bg-cd34.webp", "--wt-bg-t:0%")
	if strings.Contains(out, "login-bg-ab12") || strings.Contains(out, "ZgotmplZ") {
		t.Error("eigenes Bild: Anmeldebild oder verworfener Wert in der Seite")
	}
	out = render(Branding{WorkBGTransp: 85})
	if strings.Contains(out, "wt-bg") {
		t.Error("ohne Bild: Hintergrund in der Seite")
	}
}

func TestWorkBGStyles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "worktree.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	mustContain(t, "worktree.css", css,
		`.wt.wt-bg[data-wt-view="tree"]>.wt-main`,
		`.wt.wt-bg:not([data-wt-view="detail"])>.wt-main:has(.lb-empty,.mt-empty)`,
		"var(--wt-bg-t", "var(--wt-bg) center/var(--wt-bg-s,cover) no-repeat",
		"@media print{.wt.wt-bg>.wt-main{background:none!important}}")
}

func TestServerConfigWorkBG(t *testing.T) {
	out := renderFrameForTest(t, "server_config", frameTestData(true))
	mustContain(t, "Server-Einstellungen", out, "/admin/branding/work-bg/upload", "/admin/branding/work-bg/transparency",
		`name="transp" min="0" max="100"`)
	if strings.Contains(renderFrameForTest(t, "server_config", frameTestData(false)), "work-bg") {
		t.Error("klassischer Rahmen zeigt die neue Karte")
	}
}

func TestWorkBGWritePathsGated(t *testing.T) {
	h := &Handler{}
	for name, fn := range map[string]http.HandlerFunc{"upload": h.BrandingWorkBGUploadWeb, "delete": h.BrandingWorkBGDeleteWeb, "transparency": h.BrandingWorkBGTranspWeb} {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest("POST", "/admin/branding/work-bg/"+name, nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s ohne Recht: %d", name, rec.Code)
		}
	}
}
