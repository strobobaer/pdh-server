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
