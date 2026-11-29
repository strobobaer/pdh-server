package web

import "testing"

func cardsFor(ids ...string) []workCard {
	var out []workCard
	for _, id := range ids {
		infra := ""
		if i := indexByte(id, '@'); i >= 0 {
			infra, id = id[i+1:], id[:i]
		}
		out = append(out, workCard{ID: id, Title: "Vorgang " + id, InfraID: infra, InfraName: "Anlage " + infra})
	}
	return out
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

// Reihenfolge folgt dem Baum: Halle A, Linie 1, Presse, Halle B; „Ohne Anlage“
// zuletzt. Unteranlagen sind eigene Gruppen unter ihrer Anlage (Entwurf 5.3).
func TestGroupByInfraOrder(t *testing.T) {
	items := cardsFor("1@p1", "2@p4", "3@h1", "4", "5@p1")
	groups := groupByInfra(items, testInfraTree())
	want := []struct {
		label string
		count int
		depth int
	}{
		{"Halle A", 1, 0},
		{"Presse", 2, 2},
		{"Säge", 1, 1},
		{"Ohne Anlage", 1, 0},
	}
	if len(groups) != len(want) {
		t.Fatalf("erwartet %d Gruppen, bekam %d: %+v", len(want), len(groups), groups)
	}
	for i, w := range want {
		if groups[i].Label != w.label || groups[i].Count != w.count || groups[i].Depth != w.depth {
			t.Fatalf("Gruppe %d: erwartet %+v, bekam %+v", i, w, groups[i])
		}
	}
	if groups[1].Path != "Halle A › Linie 1 › Presse" {
		t.Fatalf("Pfad: %q", groups[1].Path)
	}
	if got := groups[1].Pad(); got != 28 {
		t.Fatalf("Einrückung: %d", got)
	}
}

// Vorgänge ohne Treffer im Baum (gelöschte Anlage) kommen nach den bekannten
// Anlagen, alphabetisch, und behalten ihren Anlagennamen.
func TestGroupByInfraUnknownAsset(t *testing.T) {
	items := cardsFor("1@p1", "2@zzz", "3@aaa")
	groups := groupByInfra(items, testInfraTree())
	if len(groups) != 3 {
		t.Fatalf("erwartet 3 Gruppen, bekam %+v", groups)
	}
	if groups[1].Label != "Anlage aaa" || groups[2].Label != "Anlage zzz" {
		t.Fatalf("unbekannte Anlagen alphabetisch: %+v", groups)
	}
}

func TestGroupByInfraEmpty(t *testing.T) {
	if groups := groupByInfra(nil, testInfraTree()); groups != nil {
		t.Fatalf("ohne Vorgänge erwartet nil, bekam %+v", groups)
	}
}

// Ohne geladenen Baum bleibt die Liste brauchbar: alles unter „Ohne Anlage“
// wäre falsch, deshalb eine Gruppe „Anlage unbekannt“ je Anlage.
func TestGroupByInfraWithoutTree(t *testing.T) {
	groups := groupByInfra(cardsFor("1@p1", "2", "3@p1"), nil)
	if len(groups) != 2 {
		t.Fatalf("erwartet 2 Gruppen, bekam %+v", groups)
	}
	if groups[0].Count != 2 || groups[1].Label != "Ohne Anlage" {
		t.Fatalf("Gruppen ohne Baum: %+v", groups)
	}
}

// groupItems setzt die Adressen der Gruppen (Filter auf die Anlage).
func TestGroupItemsURL(t *testing.T) {
	a := workArea{Kind: workKinds["ticket"], Chip: "open", Group: "infra",
		Items: cardsFor("1@p1", "2")}
	a.groupItems(testInfraTree())
	if len(a.Groups) != 2 {
		t.Fatalf("erwartet 2 Gruppen, bekam %+v", a.Groups)
	}
	if a.Groups[0].URL == "" || !containsAll(a.Groups[0].URL, "infra=p1", "group=infra", "chip=open") {
		t.Fatalf("Adresse der Gruppe: %q", a.Groups[0].URL)
	}
	if a.Groups[1].URL != "" {
		t.Fatalf("„Ohne Anlage“ braucht keine Adresse: %q", a.Groups[1].URL)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		found := false
		for i := 0; i+len(p) <= len(s); i++ {
			if s[i:i+len(p)] == p {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
