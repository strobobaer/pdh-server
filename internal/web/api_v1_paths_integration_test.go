//go:build integration

// Schreibweisen von Pfaden: Keine darf an der Rechte-Sperre vorbei einen schreibenden Handler erreichen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run APIV1 ./internal/web/
package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// reached: Antwortcode des Platzhalters hinter der Sperre.
const reached = 299

// sentinelRouter: dieselben Wege hinter denselben Sperren wie main.go, aber statt der Handler ein
// Platzhalter, der seinen Weg nennt. So zeigt sich genau, was die Sperren durchlassen.
func (e *apiEnv) sentinelRouter() (chi.Router, map[string]bool) {
	e.t.Helper()
	_, _, mounts := newAPIV1(e.pool, e.rb)
	routes := map[string]bool{}
	root := chi.NewRouter()
	root.Use(apiV1Middlewares(e.h)...)
	root.Route("/api/v1", func(r chi.Router) {
		r.Use(e.h.APIDepartmentScope)
		for prefix, rt := range mounts {
			sub := chi.NewRouter()
			e.must(chi.Walk(rt, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
				key := method + " " + strings.TrimSuffix(prefix+route, "/")
				routes[key] = true
				sub.MethodFunc(method, route, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("X-Weg", key)
					w.WriteHeader(reached)
				})
				return nil
			}))
			r.Mount(prefix, sub)
		}
	})
	return root, routes
}

// pathVariants: andere Schreibweisen desselben Pfads (roh, wie sie in der Anfragezeile stehen).
func pathVariants(p string) map[string]string {
	segs := strings.Split(strings.TrimPrefix(p, "/api/v1/"), "/")
	last := segs[len(segs)-1]
	join := func(s []string) string { return "/api/v1/" + strings.Join(s, "/") }
	with := func(i int, v string) string {
		c := append([]string(nil), segs...)
		c[i] = v
		return join(c)
	}
	enc := func(s string, i int) string { return fmt.Sprintf("%s%%%02x%s", s[:i], s[i], s[i+1:]) }
	out := map[string]string{
		"Schrägstrich am Ende":       p + "/",
		"zwei Schrägstriche am Ende": p + "//",
		"doppelt am Anfang":          "/" + p,
		"doppelt nach api":           strings.Replace(p, "/api/", "/api//", 1),
		"doppelt nach v1":            strings.Replace(p, "/v1/", "/v1//", 1),
		"groß":                       strings.ToUpper(p),
		"api groß":                   strings.Replace(p, "/api/v1/", "/API/v1/", 1),
		"api kodiert":                strings.Replace(p, "/api/", "/%61pi/", 1),
		"Modul groß":                 with(0, strings.ToUpper(segs[0])),
		"Schrägstrich kodiert":       strings.Replace(p, "/v1/", "/v1%2F", 1),
		"Punkt davor":                strings.Replace(p, "/v1/", "/v1/./", 1),
		"Punkte davor":               strings.Replace(p, "/v1/", "/v1/x/../", 1),
	}
	for name, suffix := range map[string]string{"%0A": "%0A", "%0D": "%0D", "%00": "%00", "%20": "%20", "%2F": "%2F", "%2f": "%2f", "%5C": "%5C", "%2Fx": "%2Fx", "/%0A": "/%0A", "/%2F": "/%2F", ";x": ";x", "%3Fx": "%3Fx", "%23": "%23"} {
		out["Ende "+name] = p + suffix
	}
	for i, s := range segs {
		out[fmt.Sprintf("Teil %d: erster Buchstabe kodiert", i)] = with(i, enc(s, 0))
		out[fmt.Sprintf("Teil %d: letzter Buchstabe kodiert", i)] = with(i, enc(s, len(s)-1))
		out[fmt.Sprintf("Teil %d: Zeilenumbruch dahinter", i)] = with(i, s+"%0A")
		out[fmt.Sprintf("Teil %d: Zeilenumbruch davor", i)] = with(i, "%0A"+s)
		out[fmt.Sprintf("Teil %d: kodierter Schrägstrich dahinter", i)] = with(i, s+"%2F")
		out[fmt.Sprintf("Teil %d: kodierter Schrägstrich davor", i)] = with(i, "%2F"+s)
		out[fmt.Sprintf("Teil %d: leer davor", i)] = with(i, "/"+s)
		out[fmt.Sprintf("Teil %d: groß", i)] = with(i, strings.ToUpper(s))
	}
	out["letzter Teil %2F statt /"] = strings.TrimSuffix(p, "/"+last) + "%2F" + last
	return out
}

// TestAPIV1PathVariantsStayGuarded: ein Konto ohne Rechte, jeder Weg mit Regel in gateRules, viele
// Schreibweisen. Erlaubt sind Ablehnung, „nicht gefunden“ und Umleitung; keine Schreibweise erreicht
// einen Handler, dessen Weg ein Recht verlangt, und keine löst eine Löschvormerkung aus.
func TestAPIV1PathVariantsStayGuarded(t *testing.T) {
	e := newAPIEnv(t)
	tech := e.user("apipfad", e.roleTech, false)
	tok := e.token(tech, e.roleTech)
	root, routes := e.sentinelRouter()
	srv := httptest.NewServer(root) // echter Server: Path und RawPath wie im Betrieb
	defer srv.Close()
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	param := regexp.MustCompile(`\{[^}]+\}`)
	marks := func() string { return e.id(`SELECT count(*)::text FROM deletion_requests`) }
	before := marks()
	do := func(method, raw string) (int, string) {
		u, err := url.Parse(srv.URL)
		e.must(err)
		req, err := http.NewRequest(method, srv.URL, strings.NewReader(`{}`))
		e.must(err)
		req.URL = &url.URL{Scheme: u.Scheme, Host: u.Host, Opaque: "//" + u.Host + raw} // Pfad unverändert senden
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := cl.Do(req)
		e.must(err)
		res.Body.Close()
		return res.StatusCode, res.Header.Get("X-Weg")
	}
	closed, tried := 0, 0
	for key := range routes {
		method, pattern, _ := strings.Cut(key, " ")
		if method == http.MethodGet {
			continue
		}
		if _, open := apiV1OpenWrites[key]; open {
			continue
		}
		closed++
		path := "/api/v1" + param.ReplaceAllString(pattern, "01900000-0000-7000-8000-0000000000ab")
		if code, _ := do(method, path); code != http.StatusForbidden {
			t.Errorf("%s: ohne Recht %d, erwartet 403", key, code)
		}
		for name, raw := range pathVariants(path) {
			tried++
			code, way := do(method, raw)
			if code == reached {
				if _, open := apiV1OpenWrites[way]; !open {
					t.Errorf("%s (%s): %s erreicht den Handler von %s", key, name, raw, way)
				}
				continue
			}
			switch code {
			case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusPermanentRedirect:
			default:
				t.Errorf("%s (%s): %s antwortet %d", key, name, raw, code)
			}
		}
	}
	if closed < 50 {
		t.Errorf("nur %d Wege geprüft", closed)
	}
	if after := marks(); after != before {
		t.Errorf("Löschvormerkungen: vorher %s, nachher %s", before, after)
	}
	t.Logf("%d Wege, %d Schreibweisen", closed, tried)
}
