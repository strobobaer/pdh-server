package web

import (
	"regexp"
	"strings"
	"testing"
)

// Leiste im Formular (0.82.145, widgets/form_bar.gohtml): dieselben Tasten wie die Gruppe im Band.

func stdRenderedKeys(html string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-ribbon-action="(std-[a-z]+)"|data-std="([a-z]+)"`).FindAllStringSubmatch(html, -1) {
		if m[1] != "" {
			out = append(out, m[1])
		}
	}
	return out
}

func TestFormBarRenderedOnce(t *testing.T) {
	d := frameData(t, func(b *BaseData) { b.Page = "infrastructure" })
	out := renderFrameForTest(t, "server_config", d)
	if n := strings.Count(out, `data-fbar`); n != 1 {
		t.Fatalf("Leiste %d-mal im neuen Rahmen", n)
	}
	if n := strings.Count(out, `data-std-group`); n != 1 {
		t.Errorf("Gruppe im Band %d-mal", n)
	}
	classic := frameTestData(false)
	if strings.Contains(renderFrameForTest(t, "server_config", classic), `data-fbar`) {
		t.Error("Leiste im klassischen Rahmen")
	}
}

func TestFormBarMatchesBand(t *testing.T) {
	d := frameData(t, func(b *BaseData) { b.Page = "infrastructure"; b.CanEditInfra = true })
	out := renderFrameForTest(t, "server_config", d)
	i := strings.Index(out, `data-fbar`)
	j := strings.Index(out, `data-std-group`)
	if i < 0 || j < 0 {
		t.Fatal("Leiste oder Gruppe fehlt")
	}
	bar := out[i:]
	if k := strings.Index(bar, "</div>"); k > 0 {
		bar = bar[:k]
	}
	band := out[j:]
	if k := strings.Index(band, `class="ribbon-group"`); k > 0 {
		band = band[:k]
	}
	// beide Seiten tragen alle acht Tasten in derselben Reihenfolge
	want := "std-new,std-save,std-copy,std-paste,std-bulk,std-cancel,std-cut,std-mark"
	for name, part := range map[string]string{"Leiste": bar, "Band": band} {
		got := strings.Join(stdRenderedKeys(part), ",")
		if got != want {
			t.Errorf("%s: %s, erwartet %s", name, got, want)
		}
	}
}

// Bis 1180 px zeigt der Rahmen die Leiste und blendet die Gruppe im Band aus – nie beides.
func TestStdBreakpointHidesGroup(t *testing.T) {
	css := uiFile(t, "frame.css")
	if !strings.Contains(css, ".fbar{display:none}") {
		t.Error("Leiste ist über 1180 px nicht ausgeblendet")
	}
	i := strings.Index(css, "@media (max-width:1180px)")
	if i < 0 {
		t.Fatal("kein Umbruch bei 1180 px")
	}
	blk := css[i:]
	if k := strings.Index(blk, "@media (max-width:480px)"); k > 0 {
		blk = blk[:k]
	}
	if !strings.Contains(blk, ".fbar{display:flex") || !strings.Contains(blk, `.ribbon-group[data-std-group]{display:none}`) {
		t.Error("unter 1180 px nicht Leiste statt Gruppe")
	}
	if !strings.Contains(css, "html.pdh-embedded .fbar{display:none}") {
		t.Error("Leiste im eingebetteten Rahmen nicht ausgeblendet")
	}
}

// frame.css: nur Gestaltungswerte aus tokens.css (Gestaltungsgrundlage).
func TestFormBarUsesTokens(t *testing.T) {
	css := uiFile(t, "frame.css")
	i := strings.Index(css, ".fbar{display:none}")
	if i < 0 {
		t.Fatal("kein Leistenblock")
	}
	if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`).FindString(css[i:]); m != "" {
		t.Errorf("fester Farbwert %q in den Regeln der Leiste", m)
	}
}
