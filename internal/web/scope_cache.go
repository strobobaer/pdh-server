package web

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Die Sicht (deptScope) wird je lesender Anfrage einmal gebildet und nur in deren Kontext gehalten –
// nie darüber hinaus. Schreibende Anfragen bilden sie jedes Mal neu (sie können sie selbst ändern),
// lang laufende Verbindungen nach scopeCacheTTL.

const scopeCacheTTL = 5 * time.Second

type scopeCacheKey struct{}

type scopeCache struct {
	sync.Mutex
	m map[string]scopeCached
}

type scopeCached struct {
	s  *deptScope
	at time.Time
}

// withScopeCache hängt den Zwischenspeicher an eine lesende Anfrage.
func withScopeCache(r *http.Request) *http.Request {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return r
	}
	if _, ok := r.Context().Value(scopeCacheKey{}).(*scopeCache); ok {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), scopeCacheKey{}, &scopeCache{m: map[string]scopeCached{}}))
}

// cachedScope: die Sicht aus der Anfrage, sonst neu. Schlüssel: Person, Rolle und handelnde Person
// (die Stammabteilung eines Administrators gilt nur für sie). Fehler werden nie gehalten.
func cachedScope(ctx context.Context, userID, role string, build func() (*deptScope, error)) (*deptScope, error) {
	c, ok := ctx.Value(scopeCacheKey{}).(*scopeCache)
	if !ok {
		return build()
	}
	act, _ := adminActorOf(ctx)
	key := fmt.Sprintf("%s|%s|%s|%s", userID, role, act.uid, act.fp)
	c.Lock()
	defer c.Unlock()
	if v, ok := c.m[key]; ok && time.Since(v.at) < scopeCacheTTL {
		return v.s.copy(), nil
	}
	s, err := build()
	if err == nil {
		c.m[key] = scopeCached{s, time.Now()}
	}
	return s.copy(), err
}

// copy: eigene Kopie der Sicht (nil bleibt nil) – Aufrufer dürfen Felder setzen.
func (s *deptScope) copy() *deptScope {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}
