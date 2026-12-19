package document

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"pdh/internal/modules/protocol"
)

// Gemeinsamer Datensatz für Server (hier) und Browser (internal/web, node): dieselbe Normalisierung der Antworten.
func TestFillNormalizationShared(t *testing.T) {
	b, err := os.ReadFile("testdata/fill_norm.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name      string   `json:"name"`
		Type      string   `json:"type"`
		Multi     bool     `json:"multi"`
		Multiline bool     `json:"multiline"`
		Options   []string `json:"options"`
		Raw       []string `json:"raw"`
		Out       []string `json:"out"`
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		s := FillSchema{Inputs: []InputEntry{{Type: c.Type, Input: protocol.Input{Key: "x", Label: "X", Multi: c.Multi, Multiline: c.Multiline, Options: c.Options}}}}
		a, _ := ParseForm(s, func(n string) []string {
			if n == FieldPrefix+"x" {
				return c.Raw
			}
			return nil
		})
		got := answerValues(a["x"])
		if len(got) == 0 && len(c.Out) == 0 {
			continue
		}
		if !slices.Equal(got, c.Out) {
			t.Errorf("%s: %q, erwartet %q", c.Name, got, c.Out)
		}
	}
}
