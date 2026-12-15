package web

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// peopleRender: der „content“-Block einer Personenseite; frame = neuer Rahmen (NewFrame und
// People gesetzt), sonst klassisch. Die Daten sind die Fälle aus people_classic_test.go.
func peopleRender(t *testing.T, page, name string, frame bool) string {
	t.Helper()
	var data any
	for _, c := range classicPeopleCases(t)[page] {
		if c.name == name {
			data = c.data
		}
	}
	if data == nil {
		t.Fatalf("Fall %s/%s fehlt", page, name)
	}
	if frame {
		pf := &peopleFrame{Kind: "people"}
		switch d := data.(type) {
		case UsersPageData:
			d.NewFrame, d.People = true, pf
			data = d
		case UserDetailData:
			d.NewFrame, d.People = true, pf
			data = d
		case OrgUnitsData:
			d.NewFrame, d.People = true, pf
			data = d
		case OrgChartPageData:
			d.NewFrame, d.People = true, pf
			data = d
		case RolesPageData:
			d.NewFrame, d.People = true, &peopleFrame{Kind: "roles"}
			data = d
		default:
			t.Fatalf("unbekannter Typ %T", data)
		}
	}
	base := loadTestTemplates(t)
	c, err := base.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", page+".gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "content", data); err != nil {
		t.Fatalf("%s/%s: %v", page, name, err)
	}
	return buf.String()
}

// Keine doppelte Überschrift im neuen Rahmen (Entwurf 2): die Kopfzeile trägt den Titel.
func TestUsersNewFrameNoH1(t *testing.T) {
	if got := peopleRender(t, "users", "full", true); strings.Contains(got, "<h1") {
		t.Error("users: <h1 im neuen Rahmen")
	}
	if got := peopleRender(t, "users", "full", false); !strings.Contains(got, "<h1") {
		t.Error("users: klassisch ohne <h1")
	}
}

// Zeilen der Liste: im neuen Rahmen Kurzansicht (data-wa-*), klassisch die aufklappbare Zeile (data-rx).
func TestUsersRowsBrief(t *testing.T) {
	n := peopleRender(t, "users", "full", true)
	if !strings.Contains(n, `data-wa-row="u1"`) || !strings.Contains(n, `data-wa-brief="/users/u1/brief"`) || !strings.Contains(n, `data-wa-detail="/users/u1"`) {
		t.Error("neuer Rahmen: Zeile ohne data-wa-row/-brief/-detail")
	}
	if strings.Contains(n, "data-rx") {
		t.Error("neuer Rahmen: data-rx an der Zeile")
	}
	c := peopleRender(t, "users", "full", false)
	if strings.Contains(c, "data-wa-row") || !strings.Contains(c, "data-rx") {
		t.Error("klassisch: Zeile verändert")
	}
}
