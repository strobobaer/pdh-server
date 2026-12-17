package document

import (
	"errors"
	"testing"

	"pdh/internal/modules/protocol"
)

func TestCheckLimits(t *testing.T) {
	d := Definition{Schema: 1, Masters: []Master{{Key: "standard"}}, Pages: []Page{{Master: "standard"}}}
	el := func(x, size float64) Definition {
		c := d
		c.Pages = []Page{{Master: "standard", Body: []protocol.Element{{Type: "text", X: x, W: 10, H: 5, Style: protocol.Style{Size: size}}}}}
		return c
	}
	for name, def := range map[string]Definition{"weit weg": el(5000, 10), "zu klein": el(0, 2), "zu groß": el(0, 200)} {
		var le LimitError
		if err := CheckLimits(def); !errors.As(err, &le) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckLimits(el(10, 10)); err != nil {
		t.Errorf("gültig: %v", err)
	}
}
