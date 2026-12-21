package extsync

import "testing"

func TestMentionsDowntime(t *testing.T) {
	yes := []string{"Anlage im Stillstand", "Anlagenstillstand seit 6 Uhr", "Maschine steht still", "STILLSTAND", "Produktionsstopp", "Linie stillgelegt"}
	no := []string{"", "Klimagerät defekt", "Lager klemmt, Austausch geplant", "Stille Reserve"}
	for _, s := range yes {
		if !mentionsDowntime("x", s) {
			t.Errorf("%q müsste als Stillstand gelten", s)
		}
	}
	for _, s := range no {
		if mentionsDowntime(s) {
			t.Errorf("%q darf nicht als Stillstand gelten", s)
		}
	}
}
