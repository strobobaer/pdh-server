package web

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/inet"
)

// Eine gescheiterte Rücknahme ist auf der Karte zu sehen und lässt sich von dort anstoßen.
func TestInternetFailedRestoreShown(t *testing.T) {
	f := inetWebEnv(t)
	f.st.State = &inetAgentState{ID: "abc", Phase: "restore_failed", Changed: time.Now(), Msg: "Das Eintragen ist gescheitert. Der vorige Stand ließ sich noch nicht herstellen. Der Server versucht es weiter."}
	b := f.post(f.h.InternetPanelWeb, nil).Body.String()
	for _, want := range []string{"versucht es weiter", "Zurücknehmen", `value="abc"`, "every 3s"} {
		if !strings.Contains(b, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	if strings.Contains(b, "Die Änderung läuft") {
		t.Error("Karte sagt, die Änderung laufe")
	}
}

// Reiter und Seite gelten wie die Knöpfe nur ohne Abteilungsgrenze.
func TestInternetTabNeedsRightEverywhere(t *testing.T) {
	if settingsLeafVisible("srv:internet", settingsCan{ServerConfig: true}) {
		t.Error("Reiter sichtbar, obwohl das Recht nur in einer Abteilung gilt")
	}
}

// Ein abgelehnter Auftrag steht auf der Karte, ohne den Stand zu verdecken.
func TestInternetNoteShown(t *testing.T) {
	f := inetWebEnv(t)
	f.st.State = &inetAgentState{Phase: "confirmed", Note: "Ein Zertifikat ist unbrauchbar. Es wurde nichts geändert.", NoteAt: time.Now()}
	if b := f.post(f.h.InternetPanelWeb, nil).Body.String(); !strings.Contains(b, "Ein Zertifikat ist unbrauchbar") || strings.Contains(b, "every 3s") {
		t.Error("Hinweis fehlt oder die Karte fragt weiter")
	}
}

func TestInternetDockerAndIntermediateHints(t *testing.T) {
	f := inetWebEnv(t)
	f.st.HasDocker = true
	f.st.Certs = []inet.Cert{{Name: "Zwischenstelle", Issuer: "Wurzel", Fingerprint: strings.Repeat("ab", 32), NotAfter: time.Now().Add(9000 * time.Hour)}}
	b := f.post(f.h.InternetPanelWeb, nil).Body.String()
	for _, want := range []string{"vertraut Docker dem Zertifikat weiter", "das oberste Zertifikat"} {
		if !strings.Contains(b, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	f.st.Certs[0].SelfSigned = true
	if b = f.post(f.h.InternetPanelWeb, nil).Body.String(); strings.Contains(b, "das oberste Zertifikat") {
		t.Error("Hinweis auch beim Stammzertifikat")
	}
}

func TestInternetWidgetUntested(t *testing.T) {
	f := inetWebEnv(t)
	ctx := context.WithValue(context.Background(), "user", &users.User{ID: "u", Role: users.RoleAdmin})
	text := func(rows ...inet.Result) string {
		raw, _ := json.Marshal(inetLastProbe{At: time.Now(), Rows: rows})
		f.h.inetLastHook = func() string { return string(raw) }
		d, err := loadInternetWidget(f.h, ctx, "u", WidgetInstance{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range d.(serverAccessData).Lines {
			out = append(out, l.Text)
		}
		return strings.Join(out, "\n")
	}
	if s := text(); strings.Contains(s, "Alle 0") || !strings.Contains(s, "noch nicht geprüft") {
		t.Errorf("leere Prüfung: %s", s)
	}
	if s := text(inet.Result{Key: "github", State: inet.StateNotTested}, inet.Result{Key: "go-sum", State: inet.StateOK}); strings.Contains(s, "Alle") || !strings.Contains(s, "1 Ziele nicht geprüft") {
		t.Errorf("ein Ziel nicht geprüft: %s", s)
	}
	if s := text(inet.Result{Key: "github", State: inet.StateOK}); !strings.Contains(s, "Alle 1 Ziele erreichbar") {
		t.Errorf("alles geprüft: %s", s)
	}
}

// Zwei Anfragen der Karte dürfen sich nicht überholen: Die spätere Antwort fände sonst keine Karte mehr.
func TestInternetFormsDoNotOverlap(t *testing.T) {
	raw, err := os.ReadFile("../../web/templates/widgets/internet_access.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	forms := regexp.MustCompile(`<form[^>]*hx-post="/admin/server-config/internet/([\w-]+)"[^>]*`).FindAllStringSubmatch(string(raw), -1)
	if len(forms) < 6 {
		t.Fatalf("nur %d Formulare gefunden", len(forms))
	}
	for _, f := range forms {
		if !strings.Contains(f[0], `hx-sync="#internet-panel:replace"`) {
			t.Errorf("%s ohne hx-sync", f[1])
		}
		if f[1] != "probe" && f[1] != "check" && f[1] != "proxy-check" && !strings.Contains(f[0], `hx-disabled-elt="#internet-panel button"`) {
			t.Errorf("%s sperrt die übrigen Knöpfe nicht", f[1])
		}
	}
}
