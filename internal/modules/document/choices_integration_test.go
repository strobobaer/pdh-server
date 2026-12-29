//go:build integration

package document

import (
	"errors"
	"slices"
	"testing"

	"pdh/internal/modules/protocol"
)

// Vorlagenwahl der Druckvorschau: freigegebene Firmendokumente und die eigenen, nie fremde persönliche oder Entwürfe.
func TestChoicesOnlyUsable(t *testing.T) {
	s, ctx := testStore(t)
	base := companyDoc(t, s, ctx, nil)
	publishBinding(t, s, base, KindProtocolMaintenance)
	mine, draft := derive(t, s, ctx, base), derive(t, s, ctx, base)
	if err := saveDef(t, s, ctx, mine.ID, func(d *Definition) {
		d.Pages[0].Body = append(d.Pages[0].Body, protocol.Element{Type: "text", Text: "mein", X: 1, Y: 1, W: 20, H: 5})
	}); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, rev(t, s, ctx, mine.ID, 1))
	ids := func(uid string) (out []string) {
		list, err := s.Choices(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: uid})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range list {
			out = append(out, d.ID)
		}
		return out
	}
	const other = "00000000-0000-4000-8000-00000000d0d2"
	own, others := ids(systemUser), ids(other)
	if !slices.Contains(own, base.ID) || !slices.Contains(own, mine.ID) || slices.Contains(own, draft.ID) {
		t.Errorf("eigene Auswahl: %v", own)
	}
	if !slices.Contains(others, base.ID) || slices.Contains(others, mine.ID) {
		t.Errorf("Auswahl einer anderen Person: %v", others)
	}
	d, r, err := s.Chosen(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: systemUser}, mine.ID)
	if err != nil || d.ID != mine.ID || !slices.ContainsFunc(r.Def.Pages[0].Body, func(e protocol.Element) bool { return e.Text == "mein" }) {
		t.Errorf("gewählte Vorlage: %v %v", d, err)
	}
	for _, id := range []string{mine.ID, draft.ID} {
		if _, _, err := s.Chosen(ctx, s.DB, KindProtocolMaintenance, Scope{UserID: other}, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("fremde Vorlage %s: %v", id, err)
		}
	}
}
