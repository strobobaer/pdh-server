package web

import "testing"

// TestStrictScopeCoversTeam: Für gelöschte Vorgänge gilt keine Ausnahme „ohne Zuständigen“ oder „verteilt die Vorgänge“ – auch
// nicht über die Sicht einer der am Team-Gerät gewählten Personen (deptScope.And). Die Sicht der Anfrage bleibt unverändert.
func TestStrictScopeCoversTeam(t *testing.T) {
	one := func() *deptScope { return &deptScope{Ownerless: []string{"ticket"}, Broker: []string{"ticket"}} }
	s := one()
	s.And = []*deptScope{one(), one()}
	got := s.strict()
	for _, x := range append([]*deptScope{got}, got.And...) {
		if len(x.Ownerless)+len(x.Broker) != 0 {
			t.Errorf("Ausnahme gilt noch: %v %v", x.Ownerless, x.Broker)
		}
	}
	if len(got.And) != 2 || len(s.And[0].Ownerless) != 1 || len(s.Broker) != 1 {
		t.Error("Sicht der Anfrage verändert")
	}
	if (*deptScope)(nil).strict() != nil {
		t.Error("ohne Einschränkung bleibt ohne Einschränkung")
	}
}
