package web

import (
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// nonceDiscard: Antwortschreiber, der alles verwirft (misst nur das Umschreiben).
type nonceDiscard struct{ h http.Header }

func (d *nonceDiscard) Header() http.Header         { return d.h }
func (d *nonceDiscard) Write(p []byte) (int, error) { return len(p), nil }
func (d *nonceDiscard) WriteHeader(int)             {}

// nonceSamplePage: etwa 260 KB HTML mit Skript-Blöcken, in rund 24 000 Stücken (wie html/template schreibt).
func nonceSamplePage() [][]byte {
	var sb strings.Builder
	for sb.Len() < 260<<10 {
		sb.WriteString(`<div class="row"><a href="/x/1" class="btn">Text</a><span>12</span></div><script>var a = 1;</script>` + "\n")
	}
	s := sb.String()
	var out [][]byte
	for len(s) > 0 {
		n := 11
		if n > len(s) {
			n = len(s)
		}
		out = append(out, []byte(s[:n]))
		s = s[n:]
	}
	return out
}

func BenchmarkNonceWriter(b *testing.B) {
	chunks := nonceSamplePage()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d := &nonceDiscard{h: http.Header{}}
		d.h.Set("Content-Type", "text/html")
		w := &nonceWriter{ResponseWriter: d, mode: cspScriptReport, nonce: "AAAAAAAAAAAAAAAAAAAAAA"}
		for _, c := range chunks {
			_, _ = w.Write(c)
		}
		w.finish()
	}
}

// nonceReference: das erwartete Ergebnis in einem Stück (Referenz für TestNonceWriterMatchesReference).
func nonceReference(s, nonce string) string {
	const key = "<script"
	var out strings.Builder
	i := 0
	for {
		j := -1
		for k := i; k+len(key) <= len(s); k++ {
			if s[k] == '<' && strings.EqualFold(s[k:k+len(key)], key) {
				j = k
				break
			}
		}
		if j < 0 {
			out.WriteString(s[i:])
			return out.String()
		}
		end := j + len(key)
		out.WriteString(s[i:end])
		if end < len(s) {
			switch s[end] {
			case ' ', '\t', '\r', '\n', '>', '/':
				out.WriteString(` nonce="` + nonce + `"`)
			}
		}
		i = end
	}
}

// Die Ausgabe ist für jede Zerlegung in Schreibblöcke gleich der Ausgabe in einem Stück.
func TestNonceWriterMatchesReference(t *testing.T) {
	const nonce = "AAAAAAAAAAAAAAAAAAAAAA"
	inputs := []string{
		`<p>a</p><script>1</script><SCRIPT src="/a.js"></script><scripts-no><scrip<script/><Script
>x</script><script`,
		`<<script><<<scr<script`,
		`plain text without tags`,
		"<script",
		"<scriptx><script\t>",
		"a<",
		strings.Repeat(`<script>x</script><b>`, 50),
	}
	rnd := rand.New(rand.NewSource(7))
	for _, in := range inputs {
		want := nonceReference(in, nonce)
		for round := 0; round < 400; round++ {
			d := &nonceCapture{h: http.Header{}}
			d.h.Set("Content-Type", "text/html")
			w := &nonceWriter{ResponseWriter: d, mode: cspScriptReport, nonce: nonce}
			rest := in
			for len(rest) > 0 {
				n := 1 + rnd.Intn(9)
				if round == 0 {
					n = 1 // Byte für Byte
				}
				if n > len(rest) {
					n = len(rest)
				}
				if got, err := w.Write([]byte(rest[:n])); err != nil || got != n {
					t.Fatalf("Write: %d %v", got, err)
				}
				rest = rest[n:]
			}
			w.finish()
			if d.b.String() != want {
				t.Fatalf("Eingabe %q Runde %d:\n got %q\nwant %q", in, round, d.b.String(), want)
			}
		}
	}
}

type nonceCapture struct {
	h http.Header
	b strings.Builder
}

func (c *nonceCapture) Header() http.Header         { return c.h }
func (c *nonceCapture) Write(p []byte) (int, error) { return c.b.Write(p) }
func (c *nonceCapture) WriteHeader(int)             {}

// Zielwert für die Leistung: eine Seite von 260 KB in 24 000 Stücken in unter 0,5 ms und mit wenigen Zuteilungen.
func TestNonceWriterPerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("kurz")
	}
	r := testing.Benchmark(BenchmarkNonceWriter)
	perOp := float64(r.NsPerOp()) / 1e6
	t.Logf("%.3f ms je Seite, %d Zuteilungen, %d Byte", perOp, r.AllocsPerOp(), r.AllocedBytesPerOp())
	if perOp > 0.5*4 { // Spielraum für langsame Prüfrechner; Messwert steht im Protokoll
		t.Errorf("zu langsam: %.3f ms je Seite", perOp)
	}
	if r.AllocsPerOp() > 100 {
		t.Errorf("zu viele Zuteilungen: %d", r.AllocsPerOp())
	}
}

// K1: Ein Skript-Tag in einer JavaScript-Zeichenkette würde vom Umschreiben verändert. Vorlagen und Go-Ausgaben
// dürfen so etwas nicht enthalten (sonst bricht eine Zeichenkette oder ein HTML-Text).
func TestNoScriptTagInStrings(t *testing.T) {
	re := regexp.MustCompile("(?i)[\"'`]<script")
	var bad []string
	scan := func(root string, exts ...string) {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ok := false
			for _, e := range exts {
				if strings.HasSuffix(p, e) {
					ok = true
				}
			}
			if !ok || strings.HasSuffix(p, "_test.go") || strings.Contains(filepath.ToSlash(p), "/vendor/") || strings.HasSuffix(p, ".min.js") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			// Go-Dateien, in denen ein echtes Skript-Tag als Go-Zeichenkette ausgegeben wird (HTML, nicht JavaScript):
			// Das Umschreiben setzt dort die Nonce, wie gewollt.
			switch filepath.Base(p) {
			case "csp_nonce.go", "iconcss.go", "terminal_pdh.go":
				return nil
			}
			if loc := re.FindIndex(b); loc != nil {
				bad = append(bad, filepath.ToSlash(p))
			}
			return nil
		})
	}
	scan("../../web/templates", ".gohtml")
	scan("../../web/static", ".js")
	scan(".", ".go")
	if len(bad) > 0 {
		t.Errorf("Skript-Tag in einer Zeichenkette (das Umschreiben der Nonce würde sie verändern): %v", bad)
	}
}

var _ = io.Discard
var _ = httptest.NewRecorder
