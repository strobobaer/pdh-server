//go:build integration

// Stammdaten speichern ist ganz oder gar nicht: scheitert ein späterer Schritt (hier ein
// unbekannter Lieferant), bleiben auch Übergeordnet, Typ, Datum und Name unverändert –
// die Anlage ist trotz Fehlermeldung nicht schon verschoben.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestInfraMasterAtomic ./internal/web/
package web

import (
	"net/url"
	"testing"

	"pdh/internal/core/users"
)

func TestInfraMasterAtomic(t *testing.T) {
	e := newInfraParentEnv(t)
	a1 := e.infra("IMATA ", "", "")
	b1 := e.infra("IMATB ", "", "")
	kid := e.infra("IMATKind ", "", a1)
	admin := &users.User{ID: e.user("imatadm", "admin", false), Role: "admin"}
	e.warm()

	state := func() string {
		return e.id(`SELECT COALESCE(parent_id::text, '') || '|' || type::text || '|' || COALESCE(installed_at::text, '') || '|' || name
			FROM infrastructure WHERE id = $1::uuid`, kid)
	}
	before := state()

	// Lieferant, den es nicht gibt: Fremdschlüssel scheitert nach Typ/Übergeordnet/Name
	rec := e.post(admin, "/infrastructure/"+kid+"/edit", url.Values{
		"name": {"IMATKindNeu " + e.sfx}, "type": {"device"}, "installed_at": {"2026-01-02"},
		"parent_id": {b1}, "parent_from": {a1},
		"supplier_id": {"00000000-0000-7000-8000-000000000001"}, "service_partner_id": {""},
	})
	if !redirectErr(rec) {
		t.Fatalf("Fehler erwartet: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if after := state(); after != before {
		t.Errorf("teilweise gespeichert: vorher %q, nachher %q", before, after)
	}

	// ohne den Fehler wird alles gespeichert
	rec = e.post(admin, "/infrastructure/"+kid+"/edit", url.Values{
		"name": {"IMATKindNeu " + e.sfx}, "type": {"device"}, "installed_at": {"2026-01-02"},
		"parent_id": {b1}, "parent_from": {a1}, "supplier_id": {""}, "service_partner_id": {""},
	})
	if !redirectOK(rec) {
		t.Fatalf("nicht gespeichert: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if want := b1 + "|device|2026-01-02|IMATKindNeu " + e.sfx; state() != want {
		t.Errorf("gespeichert %q, erwartet %q", state(), want)
	}
}
