package web

import (
	"strings"
	"testing"
	"time"

	"pdh/internal/core/textmatch"
)

// K5: Vorschlagsabfragen ohne Marke (Schulungen) bekommen bei aktiver Bau-Sperre keine Argumente ohne
// Platzhalter; der Vorschlagsindex wird beim Umschalten einer Anlage im Bau verworfen.
func TestConstructionFinal3Suggest(t *testing.T) {
	s := &deptScope{All: true, Blocked: []string{"a"}}
	for kind, k := range suggestKinds {
		q, args := suggestSQL(k.sql, s)
		has := strings.Contains(q, "$1")
		if has != (len(args) > 0) {
			t.Errorf("%s: Platzhalter %v, Argumente %d", kind, has, len(args))
		}
	}
	suggestions.mu.Lock()
	suggestions.idx["title"], suggestions.built["title"] = textmatch.NewSuggester(nil, false, time.Now()), time.Now()
	suggestions.mu.Unlock()
	h := &Handler{}
	h.construction = &constructionCache{}
	h.forgetConstruction()
	suggestions.mu.Lock()
	_, ok := suggestions.idx["title"]
	suggestions.mu.Unlock()
	if ok {
		t.Errorf("Vorschlagsindex nach dem Umschalten einer Anlage im Bau nicht verworfen")
	}
}
