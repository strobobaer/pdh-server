package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Die Sicht gilt je lesender Anfrage; schreibende Anfragen, neue Anfragen und Fehler bilden sie neu.
func TestScopeCachePerRequest(t *testing.T) {
	built := 0
	var fail error
	build := func() (*deptScope, error) { built++; return &deptScope{UserID: "u"}, fail }
	get := func(r *http.Request) { _, _ = cachedScope(r.Context(), "u", "r", build) }
	want := func(n int, what string) {
		t.Helper()
		if built != n {
			t.Errorf("%s: %d mal gebildet, erwartet %d", what, built, n)
		}
	}
	r := withScopeCache(httptest.NewRequest(http.MethodGet, "/x", nil))
	get(r)
	get(r)
	want(1, "dieselbe Anfrage")
	get(withScopeCache(httptest.NewRequest(http.MethodGet, "/x", nil)))
	want(2, "neue Anfrage")
	p := withScopeCache(httptest.NewRequest(http.MethodPost, "/x", nil))
	get(p)
	get(p)
	want(4, "schreibende Anfrage")
	fail = errors.New("x")
	e := withScopeCache(httptest.NewRequest(http.MethodGet, "/x", nil))
	get(e)
	get(e)
	want(6, "Fehler")
}
