package web

import "testing"

func TestLabCleanSubfolder(t *testing.T) {
	for in, want := range map[string]string{"": "", "Pruefung/2026": "Pruefung/2026", `A\B`: "A/B", " /./X/ ": "X"} {
		if got, err := labCleanSubfolder(in); err != nil || got != want {
			t.Errorf("%q → %q, %v (erwartet %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"../x", "a/../../b"} {
		if _, err := labCleanSubfolder(bad); err == nil {
			t.Errorf("%q wurde nicht abgelehnt", bad)
		}
	}
}
