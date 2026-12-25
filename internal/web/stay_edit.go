package web

// Nach dem Speichern im Bearbeiten an derselben Stelle bleiben (0.82.415, nur neuer Rahmen):
// Leitet ein Speichern auf die Seite zurück, von der es kam, und hatte deren Adresse den
// Bearbeiten-Zustand (?edit=, ?bearbeiten=) oder eine Stelle (?tab=, ?sel=), werden diese
// Angaben an die Weiterleitung angehängt, soweit sie dort fehlen. Andere Ziele bleiben, wie
// der Handler sie wählt. Scrollstand, Aufgeklapptes und Bearbeiten ohne Adresse hält
// web/static/ui/pdh-stay.js.

import (
	"bufio"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var stayParams = []string{"edit", "bearbeiten", "tab", "sel"}

// stayCreatedHeader: ein Handler nennt die Kennung des gerade Angelegten – kam das Speichern
// aus ?edit=new, bleibt genau dieser Datensatz im Bearbeiten. Wird nie ausgeliefert.
const stayCreatedHeader = "X-Pdh-Created"

// stayDeleteRe: Wege, nach denen der bearbeitete Datensatz weg ist.
var stayDeleteRe = regexp.MustCompile(`(?i)/(delete|loeschen|remove|purge)[^/]*$`)

// stayLocation: Ziel der Weiterleitung nach dem Speichern. ref: Adresse der Seite, von der
// gespeichert wurde; action: Pfad der Anfrage.
func stayLocation(ref *url.URL, action, location, created string) string {
	if ref == nil || !strings.HasPrefix(location, "/") || strings.HasPrefix(location, "//") {
		return location
	}
	to, err := url.Parse(location)
	if err != nil || to.Path != ref.Path {
		return location
	}
	have, from := to.Query(), ref.Query()
	add := url.Values{}
	for _, k := range stayParams {
		v := from.Get(k)
		if k == "edit" && v == "new" && created != "" {
			v = created
		}
		if v == "" || have.Has(k) {
			continue
		}
		// „neu“ nie wieder öffnen; ein gelöschter Datensatz wird nicht weiter bearbeitet
		if k == "edit" && (v == "new" || v != "1" && stayDeleteRe.MatchString(action)) {
			continue
		}
		add.Set(k, v)
	}
	if len(add) == 0 {
		return location
	}
	if to.RawQuery != "" {
		to.RawQuery += "&"
	}
	to.RawQuery += add.Encode()
	return to.String()
}

type stayWriter struct {
	http.ResponseWriter
	fix   func(location, created string) string
	wrote bool
}

func (s *stayWriter) WriteHeader(code int) {
	if !s.wrote {
		s.wrote = code >= 200
		created := s.Header().Get(stayCreatedHeader)
		s.Header().Del(stayCreatedHeader)
		for _, k := range []string{"Location", "HX-Redirect"} {
			if k == "Location" && (code < 300 || code > 399) {
				continue
			}
			if v := s.Header().Get(k); v != "" {
				s.Header().Set(k, s.fix(v, created))
			}
		}
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *stayWriter) Write(b []byte) (int, error) {
	if !s.wrote {
		s.WriteHeader(http.StatusOK)
	}
	return s.ResponseWriter.Write(b)
}

func (s *stayWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *stayWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *stayWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(s.ResponseWriter).Hijack()
}

// stayRef: die Seite der schreibenden Anfrage, wenn sie Angaben hat, die erhalten bleiben sollen.
func stayRef(r *http.Request) *url.URL {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return nil
	}
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Path == "" {
		return nil
	}
	q := ref.Query()
	for _, k := range stayParams {
		if q.Get(k) != "" {
			return ref
		}
	}
	return nil
}

// StayInEditMiddleware: siehe Dateikopf. Der klassische Rahmen bleibt, wie er war.
func (h *Handler) StayInEditMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ref := stayRef(r); ref != nil && h.newFrameFor(r) {
			action := r.URL.Path
			w = &stayWriter{ResponseWriter: w, fix: func(to, created string) string { return stayLocation(ref, action, to, created) }}
		}
		next.ServeHTTP(w, r)
	})
}

// stayNew: nach dem Anlegen im neuen Rahmen gleich im Bearbeiten bleiben – an die Adresse des
// neuen Datensatzes kommt ?edit=1 (andere Seite als die, von der gespeichert wurde).
func (h *Handler) stayNew(r *http.Request, location string) string {
	if !h.newFrameFor(r) {
		return location
	}
	sep := "?"
	if strings.Contains(location, "?") {
		sep = "&"
	}
	return location + sep + "edit=1"
}
