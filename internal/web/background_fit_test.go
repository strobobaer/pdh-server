package web

import (
	"bytes"
	"html/template"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const testLoginBG, testWorkBG = "/uploads/branding/login-bg-ab12.jpg", "/uploads/branding/work-bg-cd34.webp"

// Es gilt die Darstellung des Bilds, das gezeigt wird: Das Anmeldebild als Ersatz auf der Arbeitsfläche behält seine eigene.
func TestWorkFitFollowsShownImage(t *testing.T) {
	for _, c := range []struct {
		b    Branding
		want bool
	}{
		{Branding{LoginBG: testLoginBG}, false},
		{Branding{LoginBG: testLoginBG, LoginBGFit: true}, true},
		{Branding{LoginBG: testLoginBG, WorkBGFit: true}, false},
		{Branding{LoginBG: testLoginBG, LoginBGFit: true, WorkBG: testWorkBG}, false},
		{Branding{WorkBG: testWorkBG, WorkBGFit: true}, true},
	} {
		if got := c.b.WorkFit(); got != c.want {
			t.Errorf("%+v: %v", c.b, got)
		}
	}
}

// Anmeldeseite, Hinweisseite des Leitstands und Arbeitsfläche: Vorgabe füllt die Fläche, „ganz sichtbar“ schneidet nie ab und dunkelt
// nur das Bild ab, nicht die freien Ränder.
func TestBackgroundFitPages(t *testing.T) {
	root := filepath.Join("..", "..", "web", "templates")
	lt, err := template.New("login.gohtml").Funcs(TemplateFuncs()).ParseFiles(filepath.Join(root, "login.gohtml"), filepath.Join(root, "widgets", "lang_switch.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	pages := map[string]func(Branding) string{
		"Anmeldung": func(b Branding) string {
			var buf bytes.Buffer
			if err := lt.Execute(&buf, LoginData{Lang: defaultLang, Brand: b}); err != nil {
				t.Fatal(err)
			}
			return buf.String()
		},
		"Leitstand": func(b Branding) string {
			brandMu.Lock()
			brandCache = &b
			brandMu.Unlock()
			defer resetBrandingCache()
			w := httptest.NewRecorder()
			(&Handler{}).renderLeitstandHidden(w, httptest.NewRequest("GET", "/leitstand", nil))
			return w.Body.String()
		},
	}
	for name, page := range pages {
		if out := page(Branding{LoginBG: testLoginBG, LoginBGDim: 40}); !strings.Contains(out, "center/cover no-repeat fixed") || strings.Contains(out, "center/contain") {
			t.Errorf("%s: Vorgabe füllt die Fläche nicht wie bisher", name)
		}
		out := page(Branding{LoginBG: testLoginBG, LoginBGDim: 40, LoginBGFit: true})
		if !strings.Contains(out, "center/contain no-repeat") || !strings.Contains(out, "brightness(calc(100% - 40%))") || strings.Contains(out, "center/cover") || strings.Contains(out, "black 40%") {
			t.Errorf("%s: Bild nicht eingepasst", name)
		}
	}

	frame := func(b Branding) string {
		d := InventoryListData{Total: 1}
		d.Brand = b
		d.Look = d.Brand.DefaultLook()
		d.NewFrame = true
		d.Stock = &stockFrame{Page: "parts", Tree: stockTreeRenderView()}
		return renderFrameForTest(t, "inventory", d)
	}
	if out := frame(Branding{WorkBG: testWorkBG}); strings.Contains(out, "--wt-bg-s") {
		t.Error("Arbeitsfläche: Vorgabe verändert")
	}
	mustContain(t, "Arbeitsfläche", frame(Branding{WorkBG: testWorkBG, WorkBGFit: true}), "--wt-bg-s:contain")
}

func TestBackgroundFitSettings(t *testing.T) {
	d := frameTestData(true)
	d.Brand = Branding{LoginBG: testLoginBG, WorkBG: testWorkBG, LoginBGFit: true}
	out := renderFrameForTest(t, "server_config", d)
	mustContain(t, "Server-Einstellungen", out, `id="login-bg-fit" name="fit"`, `id="work-bg-fit" name="fit"`, `<option value="contain" selected>`)
	if n := strings.Count(out, `<option value="contain" selected>`); n != 1 {
		t.Errorf("%d Karten auf „ganz sichtbar“ statt 1", n)
	}
}
