//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run "DocDraftsWidget" ./internal/web/
package web

import (
	"context"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/document"
)

func TestDocDraftsWidgetSight(t *testing.T) {
	e := newFDEnv(t)
	writer, reader := e.atEnv.user("dws", "viewer", false), e.atEnv.user("dwl", "viewer", false)
	e.grant(writer, "forms.view", "", true)
	e.grant(writer, "forms.create", "", true)
	e.grant(reader, "forms.view", "", true)
	e.warm()
	listed := func(uid string) bool {
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: uid, Role: users.Role("viewer")}) //nolint:staticcheck // Schlüssel wie getUser
		out, err := loadListDocDrafts(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := out.([]listItem)
		for _, it := range items {
			if strings.Contains(it.URL, e.docID) {
				return true
			}
		}
		return false
	}
	if listed(writer) {
		t.Fatal("ohne offenen Entwurf steht die Vorlage im Widget")
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	_, err = e.h.docStore().NewRevision(e.ctx, tx, e.docID, "Änderung", document.Actor{ID: e.adm, Name: "Admin"})
	e.must(err)
	e.must(tx.Commit(e.ctx))
	if !listed(writer) || listed(reader) {
		t.Fatalf("Sicht: gestaltet %v, liest nur %v", listed(writer), listed(reader))
	}
}

// In Prüfung: wer selbst bearbeitet oder eingereicht hat, darf nicht freigeben (Vier-Augen) und sieht die Vorlage nicht.
func TestDocDraftsWidgetFourEyes(t *testing.T) {
	e := newFDEnv(t)
	own, other := e.atEnv.user("dwo", "viewer", false), e.atEnv.user("dwa", "viewer", false)
	for _, u := range []string{own, other} {
		e.grant(u, "forms.view", "", true)
		e.grant(u, "forms.release", "", true)
	}
	e.warm()
	a := document.Actor{ID: own, Name: "Eigen"}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck // nach Commit wirkungslos
	rev, err := e.h.docStore().NewRevision(e.ctx, tx, e.docID, "Änderung", a)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE document_revisions SET state = 'review', submitted_by = $2::uuid, fingerprint = repeat('a', 64) WHERE id = $1::uuid`, rev.ID, own)
	e.must(err)
	_, err = tx.Exec(e.ctx, `UPDATE documents SET department_id = NULL, scope = 'company' WHERE id = $1::uuid`, e.docID)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	listed := func(uid string) bool {
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: uid, Role: users.Role("viewer")}) //nolint:staticcheck // Schlüssel wie getUser
		out, err := loadListDocDrafts(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := out.([]listItem)
		for _, it := range items {
			if strings.Contains(it.URL, e.docID) {
				return true
			}
		}
		return false
	}
	if listed(own) || !listed(other) {
		t.Fatalf("Vier-Augen: selbst %v, andere %v", listed(own), listed(other))
	}
}

// Ableitungen, deren Firmenvorlage sich geändert hat („bitte prüfen“), stehen auch ohne offenen Entwurf im Widget.
func TestDocDraftsWidgetBaseReview(t *testing.T) {
	e := newFDEnv(t)
	writer, reader := e.atEnv.user("dwb", "viewer", false), e.atEnv.user("dwc", "viewer", false)
	e.grant(writer, "forms.view", "", true)
	e.grant(writer, "forms.create", "", true)
	e.grant(reader, "forms.view", "", true)
	e.warm()
	e.atEnv.exec(`UPDATE documents SET base_review = true, base_review_note = 'x' WHERE id = $1::uuid`, e.docID)
	listed := func(uid string) string {
		ctx := context.WithValue(e.ctx, "user", &users.User{ID: uid, Role: users.Role("viewer")}) //nolint:staticcheck // Schlüssel wie getUser
		out, err := loadListDocDrafts(e.h, ctx, uid, WidgetInstance{}, nil)
		e.must(err)
		items, _ := out.([]listItem)
		for _, it := range items {
			if strings.Contains(it.URL, e.docID) {
				return it.Badge
			}
		}
		return ""
	}
	if got := listed(writer); got != "bitte prüfen" {
		t.Errorf("Bearbeiter: %q", got)
	}
	if got := listed(reader); got != "" {
		t.Errorf("nur lesend: %q", got)
	}
}
