package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Das Benutzermenü zeigt „Meine Karten“ nur mit CanEnrollCard – in beiden Rahmen.
func TestUserMenuCardsEntry(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		d := frameTestData(newFrame)
		if out := renderFrameForTest(t, "server_config", d); strings.Contains(out, `href="/account/cards"`) {
			t.Errorf("newFrame=%v: Eintrag ohne CanEnrollCard sichtbar", newFrame)
		}
		d.CanEnrollCard = true
		if out := renderFrameForTest(t, "server_config", d); !strings.Contains(out, `href="/account/cards"`) {
			t.Errorf("newFrame=%v: Eintrag fehlt", newFrame)
		}
	}
}

func TestCardValid(t *testing.T) {
	ok := []string{"04A1B2C3", "0004711", "ZZ-K1", "  x "}
	bad := []string{"", "a\x00b", "a\nb", "a\tb", strings.Repeat("9", 101), "\xff\xfe"}
	for _, s := range ok {
		if !cardValid(strings.TrimSpace(s)) {
			t.Errorf("%q sollte gültig sein", s)
		}
	}
	for _, s := range bad {
		if cardValid(s) {
			t.Errorf("%q sollte ungültig sein", s)
		}
	}
}

// Ohne Terminal-Sitzung (keine Datenbank, kein Hook) gibt es nie ein Anlernen und keinen Menüeintrag.
func TestCanEnrollCardHereNeedsTerminal(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest("GET", "/account/cards", nil)
	if h.canEnrollCardHere(r, &users.User{ID: "u1", PasswordHash: "x"}) {
		t.Fatal("ohne Terminal erlaubt")
	}
	h.cardEnrollFn = func(*http.Request) (string, bool) { return "d1", true }
	if !h.canEnrollCardHere(r, &users.User{ID: "u1"}) {
		t.Fatal("freigegebenes Terminal, Person: erwartet erlaubt")
	}
	if h.canEnrollCardHere(r, &users.User{ID: "u2", IsSystemUser: true}) {
		t.Fatal("Systembenutzer darf nie anlernen")
	}
	if h.canEnrollCardHere(r, nil) || h.canEnrollCardHere(r, &users.User{}) {
		t.Fatal("ohne Person erlaubt")
	}
}

// Löschen einer Karte hat eine Regel mit dem Löschrecht; das Anlernen bewusst keine (Terminal, Kennwort, eigenes Konto im Handler).
func TestCardDeleteGateRule(t *testing.T) {
	_, perm, _, _, ok := matchGate("POST", "/cards/8f7c3f0e-6b0a-4b57-9b1a-0a2d3c4e5f60/delete")
	if !ok || perm != permCardsDelete {
		t.Fatalf("Löschregel: ok=%v perm=%q", ok, perm)
	}
	if _, _, _, _, ok := matchGate("POST", "/account/cards"); ok {
		t.Error("Anlernen soll keine Gate-Regel haben (Prüfung im Handler)")
	}
	if _, _, _, _, ok := matchGate("POST", "/account/cards/8f7c3f0e-6b0a-4b57-9b1a-0a2d3c4e5f60/delete"); ok {
		t.Error("Die eigene Karte löschen soll keine Gate-Regel haben (eigene Zeile, Prüfung im Handler)")
	}
	// Karten für andere anlernen: Recht people.cards.add, Abteilung der Person prüft der Handler
	if _, perm, _, _, ok := matchGate("POST", "/users/8f7c3f0e-6b0a-4b57-9b1a-0a2d3c4e5f60/cards"); !ok || perm != permCardsAdd {
		t.Errorf("Anlernen für andere: ok=%v perm=%q", ok, perm)
	}
}

func TestCardRightsInHierarchy(t *testing.T) {
	if got := rbac.AreaAdminKey(permCardsView); got != "people.admin" {
		t.Errorf("Bereichsadministrator: %q", got)
	}
	found := false
	for _, p := range rbac.Impliers(permCardsView) {
		if p == permCardsDelete {
			found = true
		}
	}
	if !found {
		t.Error("people.cards.delete muss people.cards.view einschließen")
	}
}

// Die Seiten zeigen nie einen Karteninhalt: weder ein Feld dafür noch Hash oder Nummer.
func TestCardPagesShowNoCardContent(t *testing.T) {
	d := CardsPageData{People: []cardPerson{{UserID: "u1", Name: "Karl Karte", Count: 2, LastUsed: "nie", CanDelete: true,
		Cards: []cardRow{{ID: "11111111-1111-4111-8111-111111111111", Enrolled: "01.01.2027 10:00", LastUsed: "nie", PersonName: "Karl Karte", CanDelete: true}}}},
		Total: 2, CanDelete: true}
	d.Title = "Karten"
	out := renderPage(t, loadTestTemplates(t), "cards", d)
	for _, bad := range []string{"uid_hash", "pdh-card:"} {
		if strings.Contains(strings.ToLower(out), bad) {
			t.Errorf("Seite Karten enthält %q", bad)
		}
	}
	if !strings.Contains(out, "Karl Karte") || !strings.Contains(out, "/cards/11111111-1111-4111-8111-111111111111/delete") {
		t.Error("Person oder Löschknopf fehlt")
	}
	d.CanDelete = false
	d.People[0].CanDelete, d.People[0].Cards[0].CanDelete = false, false
	if out := renderPage(t, loadTestTemplates(t), "cards", d); strings.Contains(out, "/delete") {
		t.Error("Löschknopf ohne Recht sichtbar")
	}
	a := AccountCardsData{Count: 1, Max: cardsPerPerson,
		Cards: []accountCard{{ID: "22222222-2222-4222-8222-222222222222", Enrolled: "01.01.2027 10:00", LastUsed: "nie"}}}
	a.Title = "Meine Karten"
	out = renderPage(t, loadTestTemplates(t), "account_cards", a)
	if !strings.Contains(out, `name="card"`) || !strings.Contains(out, `name="password"`) {
		t.Error("Anlernformular unvollständig")
	}
	// Personen löschen ihre eigenen Karten selbst – nur die eigene Zeile, nie ein Karteninhalt
	if !strings.Contains(out, `/account/cards/22222222-2222-4222-8222-222222222222/delete`) {
		t.Error("Löschknopf der eigenen Karte fehlt")
	}
	for _, bad := range []string{"uid_hash", "pdh-card:"} {
		if strings.Contains(strings.ToLower(out), bad) {
			t.Errorf("Seite Meine Karten enthält %q", bad)
		}
	}
	a.Cards, a.Count = nil, 0
	if out := renderPage(t, loadTestTemplates(t), "account_cards", a); strings.Contains(out, "/delete") {
		t.Error("Löschknopf ohne Karte sichtbar")
	}
}

// Wächter: user_cards.go schreibt die Karten-ID nie in Protokoll oder Verlauf.
func TestUserCardsSourceNeverLogsCard(t *testing.T) {
	src, err := os.ReadFile("user_cards.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(src), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "//") {
			continue
		}
		isLog := strings.Contains(l, "authLog(") || strings.Contains(l, "addHistory(") || strings.Contains(l, "componentLog(")
		if isLog && (strings.Contains(l, "card)") || strings.Contains(l, ", card,") || strings.Contains(l, "Str(\"card\"") || strings.Contains(l, "Str(\"uid\"")) {
			t.Errorf("user_cards.go:%d protokolliert vielleicht die Karte: %s", i+1, l)
		}
	}
	for _, f := range []string{"account_cards.gohtml", "cards.gohtml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", f))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(bytes.ToLower(b), []byte("uid_hash")) || bytes.Contains(b, []byte(".UID")) {
			t.Errorf("%s gibt Kartendaten aus", f)
		}
	}
}
