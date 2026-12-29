package tooling

import (
	"math"
	"testing"
)

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		total float64
		n     int
		first float64
		last  float64
	}{{100, 3, 33.34, 33.33}, {0.02, 3, 0.01, 0}, {60, 4, 15, 15}, {0, 2, 0, 0}} {
		got := Split(c.total, c.n)
		sum := 0.0
		for _, v := range got {
			sum += v
		}
		if len(got) != c.n || got[0] != c.first || got[c.n-1] != c.last || math.Abs(sum-c.total) > 0.001 {
			t.Errorf("Split(%v, %d) = %v", c.total, c.n, got)
		}
	}
	if Split(5, 0) != nil {
		t.Error("ohne Werkzeuge gibt es nichts zu verteilen")
	}
}
