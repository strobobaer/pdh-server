package document

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestItems(t *testing.T) {
	for in, want := range map[string]int{
		``: 0, `{}`: 1, `[]`: 1, `[{},{},{}]`: 6, `[null,null]`: 2, `{"a":1,"b":2}`: 1, `{"a":"[{,\"{","b":[1,2,3]}`: 4,
	} {
		if got := Items([]byte(in)); got != want {
			t.Errorf("%s: %d statt %d", in, got, want)
		}
	}
}

// Zwei MB voller leerer Objekte dürfen keinen nennenswerten Speicher belegen.
func TestDecodeManyEmptyObjects(t *testing.T) {
	for _, el := range []string{"{}", "null"} {
		n := 2 << 20 / (len(el) + 1)
		raw := []byte(`{"schema":1,"masters":[],"pages":[{"body":[` + strings.Repeat(el+",", n) + el + `]}]}`)
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		_, err := Decode(raw)
		runtime.ReadMemStats(&b)
		if !errors.Is(err, ErrItems) {
			t.Errorf("%s: %v", el, err)
		}
		if used := b.TotalAlloc - a.TotalAlloc; used > 16<<20 {
			t.Errorf("%s: %d MB belegt", el, used>>20)
		}
	}
}
