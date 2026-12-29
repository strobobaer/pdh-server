package web

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLabelHTML: Etiketten nach einem Layout als eigenständige Seite (für die Vergleichsbilder).
func writeLabelHTML(t *testing.T, file string, s labelSize, l labelLayout, items []labelItem, logo string) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, `<!DOCTYPE html><meta charset="utf-8"><style>*{box-sizing:border-box;margin:0;padding:0}body{font-family:Arial,Helvetica,sans-serif;background:#e5e7eb;padding:16px;display:flex;gap:12px;align-items:flex-start;flex-wrap:wrap}
.lx{position:relative;width:%gmm;height:%gmm;background:#fff;overflow:hidden;outline:1px solid #ccc}
.lx-f{position:absolute;overflow:hidden;line-height:1.12;color:#000}.lx-t{display:-webkit-box;-webkit-box-orient:vertical;word-break:break-word}
.lx-qr svg,.lx-svg svg{width:100%%;height:100%%;display:block}.lx-logo{object-fit:contain;object-position:left top}</style>`, s.W, s.H)
	for _, it := range items {
		b.WriteString(`<div class="lx">`)
		for _, p := range l.parts(it, logo) {
			switch p.Kind {
			case "qr":
				fmt.Fprintf(&b, `<div class="lx-f lx-qr" style="%s">%s</div>`, p.Style, it.QR)
			case "logo":
				fmt.Fprintf(&b, `<img class="lx-f lx-logo" style="%s" src="%s">`, p.Style, logo)
			case "html":
				fmt.Fprintf(&b, `<div class="lx-f lx-svg" style="%s">%s</div>`, p.Style, p.HTML)
			default:
				fmt.Fprintf(&b, `<div class="lx-f lx-t" style="%s">%s</div>`, p.Style, strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(p.Text))
			}
		}
		b.WriteString(`</div>`)
	}
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLabelPictures legt die Etiketten als Seiten zum Ansehen ab: PDH_LABEL_PICTURES=<Ordner> go test -run TestLabelPictures
// Die PDF-Seite ist so groß wie das Etikett: Quer lag sie bis 0.82.496 hochkant, der Text neben dem QR-Code fehlte im Druck.
func TestLabelsPDFPageSize(t *testing.T) {
	for _, key := range []string{"62x29", "29x62", "100x50"} {
		s := labelSizeByKey(key)
		pdf, err := labelsPDF([]labelItem{labelTextItem("part", "typisch")}, s, 1, 0, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("/MediaBox [0 0 %.2f %.2f]", s.W/labelPtMM, s.H/labelPtMM); !strings.Contains(string(pdf), want) {
			t.Errorf("%s: %s fehlt", key, want)
		}
	}
}

func TestLabelPictures(t *testing.T) {
	dir := os.Getenv("PDH_LABEL_PICTURES")
	if dir == "" {
		t.Skip("nur mit PDH_LABEL_PICTURES")
	}
	const logo = "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 120 36'%3E%3Crect width='120' height='36' fill='%23999'/%3E%3C/svg%3E"
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			var its []labelItem
			for _, set := range labelTextSets {
				it := labelTextItem(k.Key, set)
				it.QR, _ = qrSVG(it.URL)
				its = append(its, it)
			}
			name := fmt.Sprintf("nachher-%s-%gx%g", k.Key, s.W, s.H)
			l := defaultKindLayout(k.Key, s)
			writeLabelHTML(t, filepath.Join(dir, name+".html"), s, l, its, logo)
			one := s
			one.Sheet = false
			pdf, err := labelsPDF(its, one, 1, 0, true, labelLayouts{k.Key: &l})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".pdf"), pdf, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
