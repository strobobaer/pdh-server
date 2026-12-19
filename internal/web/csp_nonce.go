package web

// Sicherheitspaket 8: strenge Skript-Regel (Content-Security-Policy) mit Nonce – zunächst nur melden.
//
// Ziel ist eine Regel „script-src 'self' 'nonce-…'“ ohne 'unsafe-inline'. Die Seiten tragen heute rund 160 eigene
// Skript-Blöcke und viele Ereignis-Attribute (onclick=…); beides lässt sich nicht in einem Schritt umstellen.
// Deshalb wirkt die Regel in zwei Stufen und wird nie durchgesetzt, solange die Meldungen nicht leer sind:
//
//	off         keine zusätzliche Regel
//	report      (Vorgabe) script-src-elem: Skript-Blöcke und Skript-Dateien; nur melden
//	report-all  zusätzlich script-src-attr: Ereignis-Attribute (onclick=…); nur melden
//
// Jede HTML-Antwort bekommt dazu eine eigene Nonce; die Antwort wird auf dem Weg nach draußen so umgeschrieben, dass
// jedes „<script“ diese Nonce trägt (csp_nonce.go, nonceWriter). Die Regel steht als zweite Content-Security-Policy-
// Report-Only-Kopfzeile neben den Grundregeln aus security.go; die Meldungen laufen über denselben Sammelweg
// (secReportPath) und stehen auf Verwaltung › Security. Skripte, die htmx aus nachgeladenen Teilseiten ausführt,
// tragen die Nonce der Teilseite, nicht der Seite – sie werden bis zur Umstellung gemeldet.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
)

// Werte von security.csp_script_mode.
const (
	cspScriptOff       = "off"
	cspScriptReport    = "report"
	cspScriptReportAll = "report-all"
)

// cspNonceSkip: Wege, die nie HTML des PDH liefern (Weiterleitung zu anderen Diensten, Dateien, Schnittstellen).
var cspNonceSkip = []string{"/uploads/", "/api/", "/mcp", "/grafana", "/n8n", "/pgadmin", "/code", "/vendor/", "/static/", "/terminal/events", "/chat/"}

// cspNonceWanted: ist für diese Anfrage mit einer HTML-Antwort des PDH zu rechnen? Streams (SSE), Upgrades
// (WebSocket) und Wege ohne HTML werden nie umhüllt.
func cspNonceWanted(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return false
	}
	if r.Header.Get("Upgrade") != "" {
		return false
	}
	for _, p := range cspNonceSkip {
		if strings.HasPrefix(r.URL.Path, p) {
			return false
		}
	}
	a := r.Header.Get("Accept")
	if strings.Contains(a, "text/event-stream") {
		return false
	}
	if r.Header.Get("HX-Request") != "" || strings.Contains(a, "text/html") || a == "" || strings.Contains(a, "*/*") {
		return true
	}
	return false
}

// cspScriptPolicy: die strenge Regel (nur für „Report-Only“).
func cspScriptPolicy(mode, nonce string) string {
	src := "'self' 'nonce-" + nonce + "'"
	p := "script-src-elem " + src
	if mode == cspScriptReportAll {
		p += "; script-src-attr 'none'"
	}
	return p + "; report-uri " + secReportPath
}

func newCSPNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawStdEncoding.EncodeToString(b)
}

// nonceWriter schreibt HTML-Antworten um: vor „<script“ kommt ` nonce="…"`, und die zweite Report-Only-Regel wird
// gesetzt. Alles andere (nicht HTML, eigene Content-Security-Policy der Seite mit default-src, komprimierte Antworten) geht
// unverändert durch.
type nonceWriter struct {
	http.ResponseWriter
	mode, nonce string
	decided     bool
	rewrite     bool
	carry       []byte // Ende des letzten Stücks, das der Anfang von „<script“ sein könnte
}

func (w *nonceWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *nonceWriter) decide(code int, sniff []byte) {
	if w.decided {
		return
	}
	w.decided = true
	hd := w.Header()
	ct := strings.ToLower(hd.Get("Content-Type"))
	if ct == "" && len(sniff) > 0 {
		ct = strings.ToLower(http.DetectContentType(sniff))
	}
	if !strings.HasPrefix(ct, "text/html") || hd.Get("Content-Encoding") != "" || strings.Contains(hd.Get("Content-Security-Policy"), "default-src") ||
		code == http.StatusNoContent || code == http.StatusNotModified || (code >= 100 && code < 200) {
		return
	}
	w.rewrite = true
	hd.Del("Content-Length") // die Länge ändert sich
	hd.Add("Content-Security-Policy-Report-Only", cspScriptPolicy(w.mode, w.nonce))
}

func (w *nonceWriter) WriteHeader(code int) {
	w.decide(code, nil)
	w.ResponseWriter.WriteHeader(code)
}

func (w *nonceWriter) Write(p []byte) (int, error) {
	if !w.decided {
		w.decide(http.StatusOK, p)
	}
	if !w.rewrite {
		return w.ResponseWriter.Write(p)
	}
	out := w.process(p)
	if len(out) > 0 {
		if _, err := w.ResponseWriter.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// process: setzt die Nonce hinter jedes „<script“ (gefolgt von Leerraum, „>“ oder „/“) und hält ein mögliches
// halbes Stichwort am Ende des Stücks zurück.
func (w *nonceWriter) process(p []byte) []byte {
	data := p
	if len(w.carry) > 0 {
		data = append(append([]byte{}, w.carry...), p...)
		w.carry = nil
	}
	const key = "<script"
	attr := []byte(` nonce="` + w.nonce + `"`)
	var out bytes.Buffer
	out.Grow(len(data) + 64)
	i := 0
	for {
		j := indexFold(data[i:], key)
		if j < 0 {
			break
		}
		j += i
		end := j + len(key)
		if end >= len(data) { // das Zeichen danach fehlt noch
			out.Write(data[i:j])
			w.carry = append([]byte{}, data[j:]...)
			return out.Bytes()
		}
		out.Write(data[i:end])
		switch data[end] {
		case ' ', '\t', '\r', '\n', '>', '/':
			out.Write(attr)
		}
		i = end
	}
	// Rest: ein mögliches Stichwort-Anfang am Ende zurückhalten
	rest := data[i:]
	keep := 0
	for n := len(key) - 1; n >= 1; n-- {
		if len(rest) >= n && strings.EqualFold(string(rest[len(rest)-n:]), key[:n]) {
			keep = n
			break
		}
	}
	out.Write(rest[:len(rest)-keep])
	if keep > 0 {
		w.carry = append([]byte{}, rest[len(rest)-keep:]...)
	}
	return out.Bytes()
}

// indexFold: wie bytes.Index, ohne Rücksicht auf Groß-/Kleinschreibung (key ist klein).
func indexFold(b []byte, key string) int {
	n := len(key)
	for i := 0; i+n <= len(b); i++ {
		if b[i] != '<' {
			continue
		}
		if strings.EqualFold(string(b[i:i+n]), key) {
			return i
		}
	}
	return -1
}

// finish schreibt das zurückgehaltene Ende.
func (w *nonceWriter) finish() {
	if len(w.carry) > 0 {
		_, _ = w.ResponseWriter.Write(w.carry)
		w.carry = nil
	}
}

func (w *nonceWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *nonceWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}
