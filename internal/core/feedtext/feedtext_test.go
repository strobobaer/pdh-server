package feedtext

import (
	"strings"
	"testing"
	"time"
)

func TestMergeResolution(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 5, 0, 0, time.UTC)
	if got := MergeResolution("", "Neu", "Anna", now); got != "Neu" {
		t.Errorf("leer: %q", got)
	}
	if got := MergeResolution("Alt", "", "Anna", now); got != "Alt" {
		t.Errorf("ohne neuen Text: %q", got)
	}
	got := MergeResolution("Alt", "Neu", "Anna", now)
	if !strings.HasPrefix(got, "Alt") || !strings.Contains(got, "Anna: Neu") || !strings.Contains(got, "08.12.2026 09:05") {
		t.Errorf("anhängen: %q", got)
	}
	if again := MergeResolution(got, "Neu", "Anna", now); again != got {
		t.Errorf("gleicher Text darf nicht doppelt stehen: %q", again)
	}
}