package web

import "testing"

// Leere Angaben im Dateinamen hinterlassen keine mehrfachen Leerzeichen („Arbeitsschein AU-0078   ZZ“).
func TestSafeFileNameSpaces(t *testing.T) {
	for in, want := range map[string]string{"Arbeitsschein AU-0078   ZZ": "Arbeitsschein AU-0078 ZZ", "  A\t B ": "A B"} {
		if got := safeFileName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
