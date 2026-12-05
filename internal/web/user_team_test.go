package web

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

func teamTestDetail(account bool) UserDetailData {
	return UserDetailData{
		User: UserView{ID: "u1", Username: "eva", FirstName: "Eva", LastName: "Muster", Email: "eva@firma.example", RoleValue: "worker", RoleLabel: "Werker",
			RFIDUID: "KARTE-4711", HasCard: true, NextcloudUserID: "nc-eva"},
		Master: userMaster{Language: "de", PersonnelNo: "P-1"}, CanEditMaster: true, CanAccount: account,
		AllGroups: []groupView{{ID: "g1", Name: "Ersthelfer"}},
	}
}

// Stammdaten für Vorgesetzte: Kartennummer, Kennwortfeld und die übrigen Anmeldedaten stehen nicht im HTML.
func TestUserMasterFormForSupervisor(t *testing.T) {
	tmpl := loadTestTemplates(t)
	out := renderPage(t, tmpl, "user_detail", teamTestDetail(false))
	form := masterForm(t, out)
	for _, bad := range []string{"KARTE-4711", "nc-eva", `type="password"`, `name="password"`, `name="rfid_uid"`, `name="role"`, "/users/u1/groups", "/password-change"} {
		if strings.Contains(form, bad) || bad != `type="password"` && strings.Contains(out, bad) {
			t.Errorf("Seite für Vorgesetzte enthält %q", bad)
		}
	}
	if !strings.Contains(form, "Anmeldedaten ändert die Benutzerverwaltung.") || !strings.Contains(form, `value="eva@firma.example" disabled`) {
		t.Error("Hinweis oder E-Mail nur zum Lesen fehlt")
	}
	// Genau die erlaubten Felder. Ein neues Feld im Formular gehört hinter CanAccount und in teamLockedFields.
	allowed := map[string]bool{"core_submitted": true, "duties_submitted": true, "first_name": true, "last_name": true, "department": true, "manager_id": true,
		"phone": true, "phone_internal": true, "phone_mobile": true, "shift_leader": true, "on_call_duty": true,
		"shift_locksmith_1": true, "shift_locksmith_2": true, "sharpening": true, "heating_fill": true}
	sent := formNames(form)
	for n := range sent {
		if !allowed[n] {
			t.Errorf("Formular für Vorgesetzte sendet %q", n)
		}
	}
	for n := range allowed {
		if !sent[n] {
			t.Errorf("Formular für Vorgesetzte: %q fehlt", n)
		}
	}
	// Jedes Feld der Verwaltung ist für Vorgesetzte erlaubt oder wird am Server abgelehnt (orig_…: nur
	// Vergleichswerte der Terminal-Schalter, ohne terminal_fn_sent wirkungslos).
	locked := map[string]bool{}
	for _, f := range teamLockedFields(&users.User{}, userMaster{}, false) {
		locked[f.key], locked[f.marker] = true, true
	}
	for n := range formNames(masterForm(t, renderPage(t, tmpl, "user_detail", teamTestDetail(true)))) {
		if !allowed[n] && !locked[n] && n != "leitstand_id" && !strings.HasPrefix(n, "terminal_") && !strings.HasPrefix(n, "orig_") {
			t.Errorf("Feld %q ist für Vorgesetzte weder erlaubt noch gesperrt (user_team.go)", n)
		}
	}
}

func masterForm(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `action="/users/u1/master"`)
	if i < 0 {
		t.Fatal("Stammdaten-Formular fehlt")
	}
	return page[i : i+strings.Index(page[i:], "</form>")]
}

func formNames(form string) map[string]bool {
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`<(?:input|select|textarea)\b[^>]*?\sname="([^"]+)"`).FindAllStringSubmatch(form, -1) {
		out[m[1]] = true
	}
	return out
}

// Benutzerliste: Anmeldedaten nur bei Konten, die man verwalten darf; Vorgesetzte haben kein Bearbeiten-Fenster.
func TestUsersListHidesLogin(t *testing.T) {
	tmpl := loadTestTemplates(t)
	u := UserView{ID: "u3", FullName: "Eva Muster", FirstName: "Eva", Username: "eva", CanEditProfile: true, Active: true, HasCard: true, RFIDUID: "KARTE-4711", NextcloudUserID: "nc-eva"}
	out := renderPage(t, tmpl, "users", UsersPageData{ScopedToOwnTeam: true, Users: []UserView{u}})
	for _, bad := range []string{"KARTE-4711", "nc-eva", `name="password"`, `id="user-form"`, "data-rfid", "openNewUserModal"} {
		if strings.Contains(out, bad) {
			t.Errorf("Benutzerliste für Vorgesetzte enthält %q", bad)
		}
	}
	if !strings.Contains(out, `data-id="u3"`) || !strings.Contains(out, "Anmeldedaten ändert die Benutzerverwaltung.") {
		t.Error("Zeile oder Hinweis fehlt")
	}
	u.CanAccount, u.CanManage = true, true
	out = renderPage(t, tmpl, "users", UsersPageData{Users: []UserView{u}})
	for _, want := range []string{`data-rfid="KARTE-4711"`, `data-account="true"`, `id="user-form"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Benutzerliste der Verwaltung: %q fehlt", want)
		}
	}
}

func TestTeamDenied(t *testing.T) {
	card := "K1"
	fields := teamLockedFields(&users.User{Username: "eva", Email: "a@b.example", RFIDUID: &card, IsSystemUser: true}, userMaster{Notes: "Zeile 1\nZeile 2", LiveTranslate: true}, false)
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{url.Values{}, ""},
		{url.Values{"first_name": {"Neu"}, "password": {""}}, ""},
		{url.Values{"email": {" a@b.example "}, "is_system_user": {"on"}, "notes": {"Zeile 1\r\nZeile 2"}}, ""},
		{url.Values{"email": {"a@b.example", "x@b.example"}}, "E-Mail"}, // zweiter Wert darf nicht durchrutschen
		{url.Values{"email": {""}}, "E-Mail"},
		{url.Values{"password": {" "}}, "Passwort"},
		{url.Values{"rfid_uid": {""}}, "RFID-Karte"},
		{url.Values{"rfid_uid": {"K1"}}, "RFID-Karte"}, // der richtige Wert wie ein falscher
		{url.Values{"nextcloud_user_id": {""}}, ""},
		{url.Values{"nextcloud_user_id": {"irgendwas"}}, "Nextcloud-Benutzer"},
		{url.Values{"nextcloud_admin": {"on"}}, "Administrator in Nextcloud"},
		{url.Values{"lt_submitted": {"1"}}, "Live-Übersetzung"},
		{url.Values{"terminal_free_sent": {"1"}}, "Terminal"},
		{url.Values{"leitstand_id": {""}}, "Leitstand"},
	} {
		if got := teamDenied(c.form, fields); got != c.want {
			t.Errorf("%v: %q, erwartet %q", c.form, got, c.want)
		}
	}
}

// Die Meldung nennt das Feld in der Sprache der Person: jede Beschriftung steht in allen Katalogen.
func TestTeamLabelsTranslated(t *testing.T) {
	labels := []string{"Terminal", "Leitstand"}
	for _, n := range userNotes {
		labels = append(labels, n)
	}
	for _, f := range teamLockedFields(&users.User{}, userMaster{}, false) {
		labels = append(labels, f.label)
	}
	for _, lang := range []string{"en", "ro", "tr", "mk"} {
		b, err := os.ReadFile("../../web/i18n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var cat map[string]string
		if err := json.Unmarshal(b, &cat); err != nil {
			t.Fatal(err)
		}
		for _, l := range labels {
			if cat[l] == "" {
				t.Errorf("%s: %q fehlt", lang, l)
			}
		}
	}
}

// Kennungen zählen in Standardform: Groß- oder Klammerschreibweise der eigenen Kennung ist kein Ausweg.
func TestValidManagerIDCanonical(t *testing.T) {
	const self, other = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"
	never := func(string, string) (bool, error) { return false, nil }
	for _, c := range []struct{ user, raw string }{
		{self, strings.ToUpper(self)},
		{self, "{" + self + "}"},
		{self, " urn:uuid:" + self + " "},
		{strings.ToUpper(self), self},
	} {
		if got, err := validManagerID(c.user, c.raw, never); err == nil || !strings.Contains(err.Error(), "eigener") {
			t.Errorf("%q als Vorgesetzte/r von %q: %v %v", c.raw, c.user, got, err)
		}
	}
	for _, raw := range []string{"kein-uuid", self + "x", "'; DROP TABLE users; --"} {
		if got, err := validManagerID(self, raw, never); err == nil || !strings.Contains(err.Error(), "ungültig") {
			t.Errorf("%q: %v %v", raw, got, err)
		}
	}
	var asked [2]string
	got, err := validManagerID(strings.ToUpper(self), " "+strings.ToUpper(other)+" ", func(m, s string) (bool, error) {
		asked = [2]string{m, s}
		return false, nil
	})
	if err != nil || got == nil || *got != other || asked != [2]string{self, other} {
		t.Errorf("Standardform: %v %v, gefragt %v", got, err, asked)
	}
	if got, err := validManagerID(self, "  ", never); got != nil || err != nil {
		t.Errorf("leer: %v %v", got, err)
	}
}
