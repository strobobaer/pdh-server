//go:build integration

// Einträge „Prüfungen & Nachweise“ in Listen über mehrere Anlagen: nur, was die Person sehen darf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/web -run TestObligationSight
package web

import (
	"context"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// sightTitles: die Titel dieses Testlaufs (ohne Zusatz), sortiert.
func (e *obEnv) sightTitles(titles []string) []string {
	var out []string
	for _, t := range titles {
		if strings.HasPrefix(t, "SI-") && strings.HasSuffix(t, e.sfx) {
			out = append(out, strings.TrimSuffix(t, e.sfx))
		}
	}
	sort.Strings(out)
	return out
}

func sameList(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func TestObligationSightLists(t *testing.T) {
	e := newObEnv(t)
	deptA, deptB := e.dept("SI-A"), e.dept("SI-B")
	infraA := e.infra("SI-Anlage-A", deptA, "")
	infraB := e.infra("SI-Anlage-B", deptB, "")
	uV := e.user("siv", "viewer", false)
	uVC := e.user("sic", "viewer", false)
	uAdmin := e.user("sia", "admin", false)
	e.grant(uV, "infrastructure.view", deptA, true)
	e.grant(uVC, "infrastructure.view", deptA, true)
	e.grant(uVC, permInfraCyber, deptA, true)
	e.warm()
	e.cleanupObligations(infraA, infraB)

	due := func(infra, kind, title, status string) {
		e.exec(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due, remind_days)
			VALUES ($1::uuid, $2, $3, $4, CURRENT_DATE, 30)`, infra, kind, title+e.sfx, status)
	}
	due(infraA, "inspection", "SI-PA", "")
	due(infraA, "cybersecurity", "SI-CA", "")
	due(infraB, "inspection", "SI-PB", "")
	due(infraB, "cybersecurity", "SI-CB", "")
	// ersetzte, fällige Fassung in A: erscheint nirgends
	due(infraA, "specification", "SI-SA", "superseded")
	setResp := func(uid string) {
		e.exec(`UPDATE infra_obligations SET responsible_to = NULLIF($1, '')::uuid WHERE title LIKE 'SI-%' || $2`, uid, e.sfx)
	}

	h := &Handler{db: e.pool, rbac: e.rb, users: users.NewService(users.NewRepository(e.pool), "test-secret", 1), jwtSecret: "test-geheim"}

	type surface struct {
		name string
		get  func(u *users.User) []string
	}
	surfaces := []surface{
		{"Überblick", func(u *users.User) []string {
			var out []string
			for _, o := range h.dueObligationsFor(withUser(httptest.NewRequest("GET", "/infrastructure", nil), u)) {
				out = append(out, o.Title)
			}
			return out
		}},
		{"Kalender", func(u *users.User) []string {
			d := h.buildCalendar(withUser(httptest.NewRequest("GET", "/calendar?show=obligation", nil), u), nil)
			var out []string
			for _, row := range d.Rows {
				for _, c := range row.Cells {
					for _, it := range c.Items {
						out = append(out, it.Title)
					}
				}
			}
			return out
		}},
		{"Planer", func(u *users.User) []string {
			d := h.maintTab(withUser(httptest.NewRequest("GET", "/planner?tab=maintenance", nil), u))
			var out []string
			for _, wk := range d.Weeks {
				for _, day := range wk {
					for _, it := range day.Items {
						out = append(out, it.Title)
					}
				}
			}
			return out
		}},
		{"Mein Kalender", func(u *users.User) []string {
			ctx := context.WithValue(context.Background(), "user", u)
			v, err := loadMyCalendar(h, ctx, u.ID, WidgetInstance{}, func(string) bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, day := range v.([]calWidgetDay) {
				for _, it := range day.Items {
					out = append(out, it.Title)
				}
			}
			return out
		}},
	}

	cases := []struct {
		who  string
		user *users.User
		want []string
	}{
		{"nur Ansehen in A", &users.User{ID: uV, Role: "viewer"}, []string{"SI-PA"}},
		{"mit Cybersecurity in A", &users.User{ID: uVC, Role: "viewer"}, []string{"SI-CA", "SI-PA"}},
		{"Administrator", &users.User{ID: uAdmin, Role: users.RoleAdmin}, []string{"SI-CA", "SI-CB", "SI-PA", "SI-PB"}},
	}
	for _, c := range cases {
		for _, s := range surfaces {
			// „Mein Kalender“ zeigt nur Einträge, für die man verantwortlich ist; sonst ohne Person
			if s.name == "Mein Kalender" {
				setResp(c.user.ID)
			} else {
				setResp("")
			}
			got := e.sightTitles(s.get(c.user))
			if !sameList(got, c.want) {
				t.Errorf("%s, %s: %v, erwartet %v", s.name, c.who, got, c.want)
			}
		}
	}

	// Kalenderzeile nennt die Art
	setResp("")
	d := h.buildCalendar(withUser(httptest.NewRequest("GET", "/calendar?show=obligation", nil), &users.User{ID: uAdmin, Role: users.RoleAdmin}), nil)
	tips := map[string]string{}
	for _, row := range d.Rows {
		for _, c := range row.Cells {
			for _, it := range c.Items {
				tips[strings.TrimSuffix(it.Title, e.sfx)] = it.Tip
			}
		}
	}
	if !strings.HasPrefix(tips["SI-PA"], "Prüfpflicht: ") || !strings.HasPrefix(tips["SI-CA"], "Cybersecurity: ") {
		t.Errorf("Kalenderzeile ohne Art: %q / %q", tips["SI-PA"], tips["SI-CA"])
	}

	// Erinnerung: ungefilterte Liste, aber ohne ersetzte Fassung
	var reminded []string
	for _, o := range h.dueObligations(e.ctx) {
		reminded = append(reminded, o.Title)
	}
	if got := e.sightTitles(reminded); !sameList(got, []string{"SI-CA", "SI-CB", "SI-PA", "SI-PB"}) {
		t.Errorf("Erinnerung: %v", got)
	}
}

func TestObligationSightFailClosed(t *testing.T) {
	e := newObEnv(t)
	h := &Handler{db: e.pool, rbac: nil, jwtSecret: "test-geheim"}
	if _, _, ok := h.obligationSightOf(e.ctx, &users.User{ID: "x", Role: "viewer"}, "o", 0); ok {
		t.Errorf("ohne Rechteverwaltung darf es keine Sicht geben")
	}
	h.rbac = e.rb
	u := e.user("sif", "viewer", false)
	e.grant(u, "infrastructure.view", "", false) // die Rolle Betrachter darf es sonst überall
	e.warm()
	if _, _, ok := h.obligationSightOf(e.ctx, &users.User{ID: u, Role: "viewer"}, "o", 0); ok {
		t.Errorf("ohne eines der Rechte darf es keine Sicht geben")
	}
}

// Die Schnellübersicht zählt weder Cybersecurity noch ersetzte Fassungen als überfällig.
func TestObligationSightPlantWatch(t *testing.T) {
	e := newObEnv(t)
	infra := e.infra("SI-Watch", "", "")
	e.cleanupObligations(infra)
	over := func(kind, title, status string) {
		e.exec(`INSERT INTO infra_obligations (infrastructure_id, kind, title, status, next_due)
			VALUES ($1::uuid, $2, $3, $4, CURRENT_DATE - 5)`, infra, kind, title+e.sfx, status)
	}
	over("cybersecurity", "SI-WC", "")
	over("specification", "SI-WS", "superseded")
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim"}
	if n := h.watchStatsFor(e.ctx, []string{infra}, constructionSight{})[infra].ObligOverdue; n != 0 {
		t.Errorf("Kasten zählt %d überfällige Einträge, erwartet 0", n)
	}
	over("inspection", "SI-WP", "")
	if n := h.watchStatsFor(e.ctx, []string{infra}, constructionSight{})[infra].ObligOverdue; n != 1 {
		t.Errorf("Kasten zählt %d überfällige Einträge, erwartet 1 (die Prüfpflicht)", n)
	}
}
