package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Regeln für die Abteilung eines Lagerorts (Plan 2026-12-02 Paket 2 Material, Architektur 6).
func TestStorageDeptChangeOK(t *testing.T) {
	const a, b = "dept-a", "dept-b"
	only := func(ds ...string) func(string) bool {
		return func(d string) bool {
			for _, x := range ds {
				if x == d {
					return true
				}
			}
			return false
		}
	}
	cases := []struct {
		name                string
		all                 bool
		canIn               func(string) bool
		oldEff, newOwn, eff string
		ok                  bool
		whyContains         string
	}{
		{"keine Abteilungen: ok, auch ohne jedes Recht", false, only(), "", "", "", true, ""},
		{"eigene setzen mit Recht dort", false, only(a), "", a, a, true, ""},
		{"eigene setzen ohne Recht dort", false, only(b), "", a, a, false, "fehlt das Recht"},
		{"eigene bleibt gleich (Name ändern)", false, only(a), a, a, a, true, ""},
		{"leer werden ohne Recht überall", false, only(a), a, "", "", false, "überall"},
		{"leer werden mit Recht überall", true, only(), a, "", "", true, ""},
		{"in fremde Abteilung schieben (geerbt)", false, only(a), a, "", b, false, "Abteilung"},
		{"in eigene Abteilung schieben (geerbt)", false, only(a, b), a, "", b, true, ""},
		{"von ohne in fremde Abteilung", false, only(a), "", "", b, false, "Abteilung"},
		{"Recht überall darf alles", true, only(), a, b, b, true, ""},
	}
	for _, c := range cases {
		ok, why := storageDeptChangeOK(c.all, c.canIn, c.oldEff, c.newOwn, c.eff)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, erwartet %v (%q)", c.name, ok, c.ok, why)
			continue
		}
		if ok && why != "" {
			t.Errorf("%s: erlaubt, aber Grund %q", c.name, why)
		}
		if !ok && (why == "" || !strings.Contains(why, c.whyContains)) {
			t.Errorf("%s: Grund %q enthält nicht %q", c.name, why, c.whyContains)
		}
	}
}

// Die Bedingungen nutzen nur den genannten Platzhalter und den Alias.
func TestStockPartVisibleSQLPlaceholders(t *testing.T) {
	ph := regexp.MustCompile(`\$\d+`)
	check := func(name, sql, alias string, p string) {
		t.Helper()
		for _, m := range ph.FindAllString(sql, -1) {
			if m != p {
				t.Errorf("%s: fremder Platzhalter %s in %s", name, m, sql)
			}
		}
		if !strings.Contains(sql, p+"::uuid[]") || !strings.Contains(sql, alias+".id") {
			t.Errorf("%s: %s oder %s.id fehlt: %s", name, p, alias, sql)
		}
		if strings.Count(sql, "(") != strings.Count(sql, ")") {
			t.Errorf("%s: Klammern unausgeglichen: %s", name, sql)
		}
	}
	part := stockPartVisibleSQL("sp", 4)
	check("Teil", part, "sp", "$4")
	if !strings.Contains(part, "pdept") || !strings.Contains(stockPartDeptCTE, "spare_part_department") ||
		!strings.HasPrefix(stockPartDeptCTE, "pdept AS MATERIALIZED") {
		t.Errorf("Teil: pdept/CTE passt nicht: %s | %s", part, stockPartDeptCTE)
	}
	node := stockNodeVisibleSQL("n", 2)
	check("Lagerort", node, "n", "$2")
	if !strings.Contains(node, "storage_department") {
		t.Errorf("Lagerort ohne storage_department: %s", node)
	}
	if got := stockPartVisibleSQL("", 1); !strings.Contains(got, "(id NOT IN") || strings.Contains(got, ".id") {
		t.Errorf("ohne Alias: %s", got)
	}
	// Wert des Platzhalters: überall = NULL, keine Sicht = leeres Feld (nie NULL)
	if (stockScope{All: true}).sqlDepts() != nil {
		t.Error("überall: Argument muss NULL sein")
	}
	if v, ok := (stockScope{}).sqlDepts().([]string); !ok || v == nil || len(v) != 0 {
		t.Errorf("keine Sicht: leeres Feld erwartet, %#v", (stockScope{}).sqlDepts())
	}
}

// Ohne Rechtedienst sieht niemand etwas – auch der Administrator nicht.
func TestStockScopeNoRBACSeesNothing(t *testing.T) {
	h := &Handler{}
	for _, role := range []users.Role{users.RoleAdmin, "viewer"} {
		r := httptest.NewRequest(http.MethodGet, "/inventory", nil)
		r = withUserCtx(r, &users.User{ID: "00000000-0000-0000-0000-000000000001", Role: role})
		sc, err := h.stockScopeFor(r)
		if err != nil || sc.All || len(sc.Depts) != 0 || !sc.none() {
			t.Errorf("%s: stockScopeFor = %+v, %v", role, sc, err)
		}
		if sc.seesDepts(nil, deptListHas) || sc.seesDepts([]string{"a"}, deptListHas) {
			t.Errorf("%s: seesDepts ohne Sicht", role)
		}
		id := "00000000-0000-0000-0000-0000000000aa"
		if h.canSeePart(r, id) || h.canSeeStorage(r, id) || h.mayAssignStorageDept(r, "") {
			t.Errorf("%s: canSee/mayAssign ohne Rechtedienst", role)
		}
	}
	// seesDepts rein: überall, ohne Abteilung, passende und fremde Abteilung
	sc := stockScope{Depts: []string{"a", "a1"}}
	if !(stockScope{All: true}).seesDepts([]string{"x"}, deptListHas) || !sc.seesDepts(nil, deptListHas) ||
		!sc.seesDepts([]string{"x", "a1"}, deptListHas) || sc.seesDepts([]string{"x"}, deptListHas) {
		t.Error("seesDepts: Regeln verletzt")
	}
}

func withUserCtx(r *http.Request, u *users.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), "user", u)) //nolint:staticcheck // Schlüssel wie getUser
}
