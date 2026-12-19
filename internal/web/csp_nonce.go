package web

// Sicherheitspaket 8: Inventur der Inline-Skripte mit Nonce – zunächst nur melden.
//
// Ziel ist später eine Regel „script-src 'self' 'nonce-…'“ ohne 'unsafe-inline'. Die Seiten tragen heute rund 160
// eigene Skript-Blöcke und viele Ereignis-Attribute (onclick=…); beides lässt sich nicht in einem Schritt umstellen.
// Diese Version setzt nichts durch, sie meldet nur, was es noch gibt (eine Inventur für die spätere Umstellung):
//
//	off         keine zusätzliche Regel
//	report      (Vorgabe) script-src-elem: Skript-Blöcke und Skript-Dateien; nur melden
//	report-all  zusätzlich script-src-attr: Ereignis-Attribute (onclick=…); nur melden
//
// Jede HTML-Antwort bekommt dazu eine eigene Nonce; die Antwort wird auf dem Weg nach draußen so umgeschrieben, dass
// jedes „<script“ diese Nonce trägt (nonceWriter). Weil die Nonce hinter jedes „<script“ gesetzt wird, auch hinter ein
// eingeschleustes, schützt diese Umschreibung noch nicht vor eingeschleusten Skript-Blöcken. Sinnvoll durchsetzen lässt
// sich die Regel erst, wenn die Vorlagen die Nonce selbst setzen (Vorlagenfunktion statt Umschreiben) und die
// Ereignis-Attribute entfallen. Die Regel steht als zweite Content-Security-Policy-Report-Only-Kopfzeile neben den
// Grundregeln aus security.go; die Meldungen laufen über denselben Sammelweg (secReportPath) und stehen auf
// Verwaltung › Security. Skripte, die htmx aus nachgeladenen Teilseiten ausführt, tragen die Nonce der Teilseite, nicht
// der Seite – sie werden bis zur Umstellung gemeldet.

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

// nonceWriter schreibt HTML-Antworten um: hinter „<script“ kommt ` nonce="…"`, und die zweite Report-Only-Regel wird
// gesetzt. Alles andere (nicht HTML, eigene Content-Security-Policy der Seite mit default-src, komprimierte Antworten)
// geht unverändert durch.
type nonceWriter struct {
	http.ResponseWriter
	mode, nonce string
	decided     bool
	rewrite     bool
	attr        []byte  // das Attribut, einmal je Antwort angelegt
	carry       [8]byte // Ende des letzten Stücks, das der Anfang von „<script“ sein könnte
	nCarry      int
	join        [8]byte // Arbeitsfeld fuer das Klaeren des zurueckgehaltenen Stichworts
	buf         []byte  // Ausgabe eines Aufrufs, wird wiederverwendet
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
	w.attr = []byte(" nonce=\"" + w.nonce + "\"")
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
	if w.nCarry == 0 && bytes.IndexByte(p, '<') < 0 { // schneller Weg: nichts zu tun
		return w.ResponseWriter.Write(p)
	}
	w.buf = w.buf[:0]
	w.process(p)
	if len(w.buf) > 0 {
		if _, err := w.ResponseWriter.Write(w.buf); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

const nonceKey = "<script"

// nonceMatch: wie viele Anfangsbytes von b passen zu „<script“ (ohne Rücksicht auf Groß-/Kleinschreibung), höchstens 7.
func nonceMatch(b []byte) int {
	n := len(b)
	if n > len(nonceKey) {
		n = len(nonceKey)
	}
	for i := 0; i < n; i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != nonceKey[i] {
			return i
		}
	}
	return n
}

func nonceDelim(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '>' || c == '/'
}

// out sammelt ein Stück der Ausgabe dieses Aufrufs (ein einziger Aufruf an den eigentlichen Schreiber).
func (w *nonceWriter) out(b []byte) { w.buf = append(w.buf, b...) }

// process: setzt die Nonce hinter jedes „<script“ (gefolgt von Leerraum, „>“ oder „/“). Ein mögliches halbes Stichwort
// am Ende eines Stücks (höchstens 7 Byte) wird bis zum nächsten Stück zurückgehalten. Die Stücke gehen ohne
// Zwischenpuffer direkt weiter.
func (w *nonceWriter) process(p []byte) {
	i := 0
	if w.nCarry > 0 { // zurückgehaltenes Stichwort zuerst klären
		j := &w.join
		n := w.nCarry
		copy(j[:], w.carry[:n])
		take := 8 - n
		if take > len(p) {
			take = len(p)
		}
		copy(j[n:], p[:take])
		total := n + take
		cmp := total
		if cmp > 7 {
			cmp = 7
		}
		switch {
		case nonceMatch(j[:cmp]) < cmp: // war doch kein Stichwort
			w.out(w.carry[:n])
			w.nCarry = 0
		case total < 8: // noch unklar
			copy(w.carry[:], j[:total])
			w.nCarry = total
			return
		default: // „<script“ plus Zeichen danach
			w.out(j[:7])
			if nonceDelim(j[7]) {
				w.out(w.attr)
			}
			w.nCarry = 0
			i = 7 - n
		}
	}
	for i < len(p) {
		k := bytes.IndexByte(p[i:], '<')
		if k < 0 {
			w.out(p[i:])
			break
		}
		pos := i + k
		rest := p[pos:]
		m := nonceMatch(rest)
		switch {
		case m == 7 && len(rest) > 7:
			w.out(p[i : pos+7])
			if nonceDelim(rest[7]) {
				w.out(w.attr)
			}
			i = pos + 7
		case m == len(rest): // Stichwort oder sein Anfang reicht bis ans Ende des Stücks
			w.out(p[i:pos])
			copy(w.carry[:], rest)
			w.nCarry = len(rest)
			return
		default:
			w.out(p[i : pos+1])
			i = pos + 1
		}
	}
}

// finish schreibt das zurückgehaltene Ende.
func (w *nonceWriter) finish() {
	if w.nCarry > 0 {
		_, _ = w.ResponseWriter.Write(w.carry[:w.nCarry])
		w.nCarry = 0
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
