package web

import (
	"math"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Hilfe-Reiter: Das Kapitel zum offenen Reiter geht vor; ohne passendes bleibt das allgemeine.
func TestHelpChapterForTab(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node fehlt")
	}
	_, js, ok := strings.Cut(uiFile(t, "pdh-viewer.js"), "function pdhHelpChapter(")
	js, _, end := strings.Cut(js, "\n}\n")
	if !ok || !end {
		t.Fatal("pdhHelpChapter fehlt")
	}
	help := readTemplate(t, "help.gohtml")
	var list strings.Builder
	for _, m := range regexp.MustCompile(`<section class="hb-ch" id="([a-z-]+)"[^>]*data-pages="([^"]*)"(?: data-tabs="([^"]*)")?`).FindAllStringSubmatch(help, -1) {
		list.WriteString("{id:" + strconv.Quote(m[1]) + ",dataset:{pages:" + strconv.Quote(m[2]) + ",tabs:" + strconv.Quote(m[3]) + "}},")
	}
	cases := [][3]string{{"server-config", "", "server"}, {"server-config", "cloudflare", "server"}, {"server-config", "mail", "server"}, {"server-config", "internet", "internetzugang"},
		{"server-config", "vpn", "vpn"}, {"server-config", "dr", "ausfallschutz"}, {"server-config", "cache", "zwischenspeicher"}, {"server-config", "vault", "kennwort-tresor"},
		{"server-config", "esppdh", "esppdh"}, {"esppdh", "", "esppdh"}, {"vpn", "", "vpn"}, {"server-logs", "", "server"}, {"gibt-es-nicht", "vpn", "undefined"}}
	src := "function pdhHelpChapter(" + js + "\n}\nconst l=[" + list.String() + "];\n"
	want := ""
	for _, c := range cases {
		src += "console.log(String((pdhHelpChapter(l," + strconv.Quote(c[0]) + "," + strconv.Quote(c[1]) + ")||{}).id));\n"
		want += c[2] + "\n"
	}
	out, err := exec.Command(node, "-e", src).CombinedOutput()
	if got := strings.ReplaceAll(string(out), "\r", ""); err != nil || got != want {
		t.Errorf("Kapitel:\n%s\nerwartet:\n%s%v", got, want, err)
	}
	// Reiter Cloudflare: Tunnel, DNS und SSH stehen oben
	for _, id := range []string{"hb-cloudflare-api", "hb-ssh-cloudflare", "hb-ssh-verbund"} {
		if !strings.Contains(help, `id="`+id+`" data-tabs="cloudflare"`) {
			t.Errorf("%s gehört nicht zum Reiter Cloudflare", id)
		}
	}
}

func brow534Mix(t *testing.T, a, b string, percent float64) string {
	t.Helper()
	x, e1 := strconv.ParseUint(a[1:], 16, 32)
	y, e2 := strconv.ParseUint(b[1:], 16, 32)
	if e1 != nil || e2 != nil {
		t.Fatal(a, b)
	}
	var out uint64
	for _, s := range []uint{16, 8, 0} {
		out |= uint64(math.Round(float64(x>>s&255)*percent/100+float64(y>>s&255)*(1-percent/100))) << s
	}
	return "#" + strconv.FormatUint(1<<24|out, 16)[1:]
}

// Farbige Wörter und Abzeichen im Handbuch: mindestens 4,5 : 1 auf jeder Fläche, in beiden Stilen, hell und dunkel.
func TestHelpColoredTextContrast(t *testing.T) {
	css := uiFile(t, "tokens.css")
	part := map[string]float64{}
	for _, m := range regexp.MustCompile(`--(ok|warn|err)-text:color-mix\(in srgb,var\(--(?:ok|warn|err)\) (\d+)%,var\(--text\)\)`).FindAllStringSubmatch(css, -1) {
		part[m[1]], _ = strconv.ParseFloat(m[2], 64)
	}
	if len(part) != 3 {
		t.Fatalf("Schriftfarben in tokens.css: %v", part)
	}
	for _, th := range []struct {
		name, text string
		base       map[string]string
		bg         []string
	}{
		{"hell Fluent", "#1b1b1b", map[string]string{"ok": "#059669", "warn": "#d97706", "err": "#dc2626"}, []string{"#ffffff", "#f3f3f3", "#f9f9f9", "#fafafa"}},
		{"hell Fiori", "#1d2d3e", map[string]string{"ok": "#059669", "warn": "#d97706", "err": "#dc2626"}, []string{"#ffffff", "#f5f6f7", "#eff1f2"}},
		{"dunkel Fluent", "#f3f3f3", map[string]string{"ok": "#10b981", "warn": "#f59e0b", "err": "#ef4444"}, []string{"#202020", "#2b2b2b", "#323232", "#272727"}},
		{"dunkel Fiori", "#eaecee", map[string]string{"ok": "#10b981", "warn": "#f59e0b", "err": "#ef4444"}, []string{"#12171c", "#1d232a", "#242c35"}},
	} {
		for k, c := range th.base {
			for _, v := range []string{c, th.text} {
				if !strings.Contains(css, v) {
					t.Errorf("%s steht nicht mehr in tokens.css", v)
				}
			}
			fg := contrastWhite(brow534Mix(t, c, th.text, part[k]))
			for _, bg := range th.bg {
				for _, on := range []string{bg, brow534Mix(t, c, bg, 16)} { // auch auf der blassen Fläche eines Abzeichens
					r := contrastWhite(on) / fg
					if r = max(r, 1/r); r < 4.5 {
						t.Errorf("%s: %s auf %s nur %.2f", th.name, k, on, r)
					}
				}
			}
		}
	}
	help := readTemplate(t, "help.gohtml")
	if m := regexp.MustCompile(`style="color:var\(--(?:green|amber|red|ok|warn|err)\)"`).FindString(help); m != "" {
		t.Errorf("Handbuch: blasse Schrift %s – die Farben --ok-text, --warn-text, --err-text nehmen", m)
	}
	figs := readTemplate(t, "widgets/help_figures.gohtml")
	if m := regexp.MustCompile(`<text[^>]*fill:var\(--(?:green|amber|red|ok|warn|err)\)`).FindString(figs); m != "" {
		t.Errorf("Skizzen: blasse Schrift %s", m)
	}
	if !strings.Contains(figs, "background:var(--ok-soft);color:var(--ok-text)") || !strings.Contains(uiFile(t, "pdh.css"), ".res-q{color:var(--warn-text)") {
		t.Error("„installiert“ oder „reserviert“ ohne lesbare Farbe")
	}
}

func TestWarpTerminalPickEmpty(t *testing.T) {
	show := func(d warpPageData) string {
		d.CanOff, d.Term = true, warpLaneView{Term: true, Can: true}
		return renderArea5bContent(t, "warp", d)
	}
	const form = "/terminalgeben"
	brow534Body(t, "keines", show(warpPageData{}), []string{"Noch kein Terminal gekoppelt", `href="/help#terminal"`, "in den letzten 10 Minuten"}, []string{form})
	brow534Body(t, "alle versorgt", show(warpPageData{TermPaired: true}), []string{"hat schon einen eigenen Zugang"}, []string{form, "Noch kein Terminal gekoppelt"})
	brow534Body(t, "nicht lesbar", show(warpPageData{TermsErr: true}), []string{"gerade nicht lesbar"}, []string{form, "Noch kein Terminal gekoppelt"})
	brow534Body(t, "Auswahl", show(warpPageData{TermPaired: true, TermPick: []warpPick{{ID: "x", Name: "Halle 1"}}}), []string{form, "Halle 1"}, []string{"wp-term-none"})
}

func TestTailnetNamesCardSwitchCondition(t *testing.T) {
	const hint = "in den letzten 10 Minuten über Cloudflare gemeldet"
	show := func(m cardModeView) string {
		m.CanSet, m.Lang = true, "de"
		return renderPage(t, loadTestTemplates(t), "tailnet", tailnetPageData{Lang: "de", CanNet: true, CardMode: m})
	}
	for name, m := range map[string]cardModeView{"ohne Terminal": {Reason: "GRUND"}, "nur Tailnet möglich": {CanOn: true}, "nur Tailnet an": {TailnetOnly: true}} {
		brow534Body(t, name, show(m), []string{hint, `href="/admin/network/cloudflare-geraete"`}, []string{`name="on" value="2"`})
	}
	for name, m := range map[string]cardModeView{"möglich": {CanCF: true}, "möglich, nur Tailnet an": {CanCF: true, TailnetOnly: true}} {
		brow534Body(t, name, show(m), []string{`name="on" value="2"`}, []string{hint})
	}
	brow534Body(t, "schon an", show(cardModeView{TailnetOnly: true, CF: true}), nil, []string{hint})
}

func TestChamberPeriodCheck(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"":                              "2026-01-01 2026-12-31 false false",
		"von=quatsch&bis=1999-01-01":    "2026-01-01 2026-12-31 false false",
		"von=2026-05-02&bis=2026-05-01": "2026-05-01 2026-05-02 true false",
		"von=2010-01-01&bis=2026-05-01": "2021-05-01 2026-05-01 false true",
		"monate=60":                     "2022-01-01 2026-12-31 false false",
	} {
		q, _ := url.ParseQuery(in)
		p, swapped, cut := chamberPeriodCheck(q, now)
		if got := p.From.Format(chamberDay) + " " + p.To.Format(chamberDay) + " " + strconv.FormatBool(swapped) + " " + strconv.FormatBool(cut); got != want {
			t.Errorf("%q: %s, erwartet %s", in, got, want)
		}
	}
}

func brow534Body(t *testing.T, what, body string, has, lacks []string) {
	t.Helper()
	for _, s := range has {
		if !strings.Contains(body, s) {
			t.Errorf("%s: %q fehlt", what, s)
		}
	}
	for _, s := range lacks {
		if strings.Contains(body, s) {
			t.Errorf("%s: %q steht da", what, s)
		}
	}
}
