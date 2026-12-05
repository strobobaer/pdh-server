package web

import "testing"

func TestSaverNormID(t *testing.T) {
	const want = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	for _, in := range []string{
		want, "a0eebc999c0b4ef8bb6d6bb9bd380a11", "{" + want + "}", "A0EEBC99-9C0B-4EF8-BB6D-6BB9BD380A11",
		"a0eebc99-9c0b4ef8-bb6d6bb9-bd380a11", "a0ee-bc99-9c0b-4ef8-bb6d-6bb9-bd38-0a11", "  " + want + " ",
	} {
		if got, ok := saverNormID(in); !ok || got != want {
			t.Errorf("saverNormID(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"me", "save-web", "", "a0eebc999c0b4ef8bb6d6bb9bd380a1", "g0eebc999c0b4ef8bb6d6bb9bd380a11", "{" + want, want + "}"} {
		if got, ok := saverNormID(in); ok {
			t.Errorf("saverNormID(%q) = %q, want keine Kennung", in, got)
		}
	}
}
