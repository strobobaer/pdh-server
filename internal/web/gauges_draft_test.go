package web

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// Gemerkte Eingaben: nur für dieselbe Person und dasselbe Messmittel, mit Ablauf und Obergrenze.
func TestGaugeDraftBinding(t *testing.T) {
	in := url.Values{"name": {"Uhr"}, "notes": {strings.Repeat("a", gaugeDraftRunes+5)}, "fremd": {"x"}}
	tok := gaugeDraftPut("u1", "g1", in)
	v := gaugeDraftGet(tok, "u1", "g1")
	if v.Get("name") != "Uhr" || v.Has("fremd") || len(v.Get("notes")) != gaugeDraftRunes {
		t.Errorf("Eingaben: %q, fremd=%v, Notiz %d", v.Get("name"), v.Has("fremd"), len(v.Get("notes")))
	}
	for _, c := range [][3]string{{tok, "u2", "g1"}, {tok, "u1", "g2"}, {tok, "u1", ""}, {"", "u1", "g1"}} {
		if gaugeDraftGet(c[0], c[1], c[2]) != nil {
			t.Errorf("Eingaben für %v ausgegeben", c)
		}
	}
	gaugeDrafts.Lock()
	d := gaugeDrafts.m[tok]
	d.at = time.Now().Add(-gaugeDraftTTL - time.Second)
	gaugeDrafts.m[tok] = d
	gaugeDrafts.Unlock()
	if gaugeDraftGet(tok, "u1", "g1") != nil {
		t.Error("abgelaufene Eingaben ausgegeben")
	}
	for i := 0; i < gaugeDraftMax+10; i++ {
		gaugeDraftPut("u1", "", url.Values{"name": {"n"}})
	}
	gaugeDrafts.Lock()
	n := len(gaugeDrafts.m)
	gaugeDrafts.Unlock()
	if n > gaugeDraftMax {
		t.Errorf("%d gemerkte Formulare, höchstens %d", n, gaugeDraftMax)
	}
}

// Kurzansicht: zweispaltig auch auf der Detailseite (pdh.css, nicht nur beim Baum); dort ohne „Öffnen“.
func TestGaugeBriefOnDetail(t *testing.T) {
	css := uiFile(t, "pdh.css")
	for _, want := range []string{".wa-brief-props{", ".wa-brief-acts ul{", ".bk-files td"} {
		if !strings.Contains(css, want) {
			t.Errorf("pdh.css ohne %q", want)
		}
	}
	tmpl := loadTestTemplates(t)
	for _, onDetail := range []bool{false, true} {
		var out strings.Builder
		b := &gaugeBrief{G: gaugeRec{ID: "g1"}, Lang: "de", OnDetail: onDetail}
		if err := bindLang(tmpl, "de").ExecuteTemplate(&out, "gauge-brief", b); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), `href="/gauges/g1"`); got == onDetail {
			t.Errorf("Detailseite=%v: Knopf Öffnen=%v", onDetail, got)
		}
	}
}
