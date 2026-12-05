package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDialogMessages(t *testing.T) {
	long := strings.Repeat("ä", 201)
	ok200 := strings.Repeat("ä", 200)
	good := []struct {
		raw  string
		want dialogMsg
	}{
		{`{"tat":"koppeln","server":"https://PDH.firma.de/","code":" AB12-CD34 ","name":"PC-01","nurHaupt":true}`,
			dialogMsg{Tat: "koppeln", Server: "https://pdh.firma.de", Code: "AB12-CD34", Name: "PC-01", NurHaupt: true}},
		{`{"tat":"koppeln","server":"https://pdh.firma.de:8443","code":"X","name":""}`,
			dialogMsg{Tat: "koppeln", Server: "https://pdh.firma.de:8443", Code: "X"}},
		{`{"tat":"koppeln","server":"https://pdh.firma.de","code":"X","name":"` + ok200 + `"}`,
			dialogMsg{Tat: "koppeln", Server: "https://pdh.firma.de", Code: "X", Name: ok200}},
		{`{"tat":"ablegen"}`, dialogMsg{Tat: "ablegen"}},
		{`{"tat":"entfernen"}`, dialogMsg{Tat: "entfernen"}},
		{`{"tat":"speichern","nurHaupt":true}`, dialogMsg{Tat: "speichern", NurHaupt: true}},
		{`{"tat":"speichern","nurHaupt":false}`, dialogMsg{Tat: "speichern"}},
	}
	for _, g := range good {
		got, err := parseDialogMessage(g.raw, false)
		if err != nil || got != g.want {
			t.Errorf("%s: %+v %v, erwartet %+v", g.raw, got, err, g.want)
		}
	}
	bad := []string{
		``,
		`nicht json`,
		`[]`,
		`{"tat":"formatieren"}`,
		`{"tat":""}`,
		`{"tat":"KOPPELN","server":"https://pdh.firma.de","code":"X"}`,
		`{"tat":"ablegen","pfad":"C:\\Windows"}`,                      // unbekanntes Feld
		`{"tat":"ablegen"} {"tat":"entfernen"}`,                       // zwei Nachrichten
		`{"tat":"ablegen","server":"https://pdh.firma.de"}`,           // Feld gehört nicht zur Aktion
		`{"tat":"speichern","name":"x"}`,                              // ebenso
		`{"tat":"speichern","nurHaupt":"ja"}`,                         // falscher Typ
		`{"tat":"koppeln","server":"http://pdh.firma.de","code":"X"}`, // http nur im Laborbau
		`{"tat":"koppeln","server":"pdh.firma.de","code":"X"}`,        // ohne Schema
		`{"tat":"koppeln","server":"ftp://pdh.firma.de","code":"X"}`,  // anderes Schema
		`{"tat":"koppeln","server":"https://pdh.firma.de/pfad","code":"X"}`,
		`{"tat":"koppeln","server":"https://a@pdh.firma.de","code":"X"}`,
		`{"tat":"koppeln","server":"https://.firma.de","code":"X"}`,
		`{"tat":"koppeln","server":"https://pdh.firma.de","code":""}`, // ohne Code
		`{"tat":"koppeln","server":"https://pdh.firma.de","code":"   "}`,
		`{"tat":"koppeln","server":"","code":"X"}`,
		`{"tat":"koppeln","server":"https://pdh.firma.de","code":"X","name":"` + long + `"}`,
		`{"tat":"koppeln","server":"https://pdh.firma.de","code":"` + long + `"}`,
		`{"tat":"koppeln","server":"https://pdh.firma.de/` + long + `","code":"X"}`,
		`{"tat":"koppeln","server":"https://pdh.firma.de","code":"X","name":"PC\n01"}`, // Steuerzeichen
		`{"tat":"koppeln","server":"https://pdh.firma.de","code":"X\u0000","name":"PC"}`,
		`{"tat":"ablegen","x":"` + strings.Repeat("a", maxDialogMessage) + `"}`, // zu lang
	}
	for _, raw := range bad {
		if m, err := parseDialogMessage(raw, false); err == nil {
			t.Errorf("angenommen: %.80s → %+v", raw, m)
		}
	}

	// http nur mit laborBuild: der Aufruf im Programm übergibt laborBuild
	httpMsg := `{"tat":"koppeln","server":"http://127.0.0.1:8090","code":"X","name":"PC"}`
	if _, err := parseDialogMessage(httpMsg, true); err != nil {
		t.Errorf("Laborbau lehnt http ab: %v", err)
	}
	if _, err := parseDialogMessage(httpMsg, laborBuild); (err == nil) != laborBuild {
		t.Errorf("http mit laborBuild=%v: %v", laborBuild, err)
	}
}

func TestDialogPair(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	type saved struct {
		c      config
		secret string
	}
	run := func(e pairEnv, f *fakeConn, m dialogMsg) (config, string, error, []saved, []string) {
		var s []saved
		var dialed []string
		if e.save == nil {
			e.save = func(c config, secret string) error { s = append(s, saved{c, secret}); return nil }
		}
		e.dial = func(server string) (connector, error) { dialed = append(dialed, server); return f, nil }
		e.now = func() time.Time { return now }
		c, sec, err := dialogPair(context.Background(), e, m)
		return c, sec, err, s, dialed
	}
	m := dialogMsg{Tat: "koppeln", Server: "https://pdh.example", Code: "ABCD", Name: "PC-01", NurHaupt: true}

	t.Run("neu koppeln", func(t *testing.T) {
		f := &fakeConn{}
		c, sec, err, s, dialed := run(pairEnv{osInfo: "Windows 11"}, f, m)
		if err != nil || sec != "neues-geheimnis" || len(dialed) != 1 || dialed[0] != "https://pdh.example" {
			t.Fatalf("%+v %q %v %v", c, sec, err, dialed)
		}
		want := config{Server: "https://pdh.example", DeviceID: "neu-1", Name: "PC-01", MainOnly: true, Profile: "P", PairedAt: "2026-12-05T09:30:00Z"}
		if len(s) != 1 || s[0].c.Server != want.Server || s[0].c.DeviceID != want.DeviceID || s[0].c.Name != want.Name ||
			!s[0].c.MainOnly || s[0].c.Profile != "P" || s[0].c.PairedAt != want.PairedAt || s[0].secret != "neues-geheimnis" {
			t.Fatalf("gespeichert: %+v", s)
		}
		if f.pairs[0].PrevDeviceID != "" || f.pairs[0].PrevSecret != "" || f.pairs[0].Name != "PC-01" || f.pairs[0].OS != "Windows 11" {
			t.Fatalf("Kopplung: %+v", f.pairs)
		}
	})

	t.Run("derselbe Server: alte Kennung mitgeben", func(t *testing.T) {
		f := &fakeConn{}
		e := pairEnv{cfg: config{Server: "https://PDH.example:443", DeviceID: "alt-1"}, secret: "altes"}
		if _, _, err, _, _ := run(e, f, m); err != nil {
			t.Fatal(err)
		}
		if f.pairs[0].PrevDeviceID != "alt-1" || f.pairs[0].PrevSecret != "altes" {
			t.Fatalf("Kopplung: %+v", f.pairs)
		}
	})

	t.Run("anderer Server: alte Kennung nie mitgeben", func(t *testing.T) {
		f := &fakeConn{}
		e := pairEnv{cfg: config{Server: "https://anders.example", DeviceID: "alt-1"}, secret: "altes"}
		if _, _, err, _, _ := run(e, f, m); err != nil {
			t.Fatal(err)
		}
		if f.pairs[0].PrevDeviceID != "" || f.pairs[0].PrevSecret != "" {
			t.Fatalf("altes Geheimnis an fremden Server: %+v", f.pairs)
		}
	})

	t.Run("von Hand gesperrt: nichts speichern, nichts löschen", func(t *testing.T) {
		f := &fakeConn{pairErr: errLocked}
		old := config{Server: "https://pdh.example", DeviceID: "alt-1", Name: "Büro"}
		c, sec, err, s, _ := run(pairEnv{cfg: old, secret: "altes"}, f, m)
		if !errors.Is(err, errLocked) || len(s) != 0 || !reflect.DeepEqual(c, old) || sec != "altes" {
			t.Fatalf("%+v %q %v %v", c, sec, err, s)
		}
		if title, _ := stateText(stateLocked, "de"); dialogPairError(err, "de") != title+" – Bitte an die IT wenden." {
			t.Errorf("Meldung: %q", dialogPairError(err, "de"))
		}
	})

	t.Run("nicht speicherbar: gar nicht koppeln", func(t *testing.T) {
		f := &fakeConn{}
		_, _, err, s, dialed := run(pairEnv{canSave: func() error { return errors.New("Ordner gesperrt") }}, f, m)
		if !errors.Is(err, errSaveFailed) || len(s) != 0 || len(dialed) != 0 || len(f.pairs) != 0 {
			t.Fatalf("%v %v %v %v", err, s, dialed, f.pairs)
		}
	})

	t.Run("Speichern scheitert", func(t *testing.T) {
		f := &fakeConn{}
		old := config{Name: "x"}
		c, sec, err, _, _ := run(pairEnv{cfg: old, save: func(config, string) error { return errors.New("voll") }}, f, m)
		if !errors.Is(err, errSaveFailed) || !reflect.DeepEqual(c, old) || sec != "" {
			t.Fatalf("%+v %q %v", c, sec, err)
		}
	})

	t.Run("Kopplung abgelehnt", func(t *testing.T) {
		for _, perr := range []error{errCode, errFull, errOffline, errOutside, errMirror} {
			f := &fakeConn{pairErr: perr}
			_, _, err, s, _ := run(pairEnv{}, f, m)
			if !errors.Is(err, perr) || len(s) != 0 {
				t.Errorf("%v: %v %v", perr, err, s)
			}
			if txt := dialogPairError(err, "de"); txt == "" || strings.Contains(txt, "neues-geheimnis") {
				t.Errorf("%v: Meldung %q", perr, txt)
			}
		}
	})
}

func TestSetupHints(t *testing.T) {
	notUs := "Windows startet den PDH-Bildschirmschoner noch nicht – im Explorer Rechtsklick → Installieren, oder die IT legt ihn per Richtlinie fest"
	notSecure := "Nach dem Schoner ist der PC nicht gesperrt – bitte die IT fragen"
	has := func(list []string, s string) bool {
		for _, l := range list {
			if strings.HasPrefix(l, s) {
				return true
			}
		}
		return false
	}
	h := setupHints(saverSetup{}, "de")
	if !has(h, notUs) || !has(h, notSecure) || has(h, "Von der IT festgelegt") {
		t.Errorf("nichts eingerichtet: %q", h)
	}
	h = setupHints(saverSetup{IsUs: true, SecureOn: true, TimeoutSec: 600}, "de")
	if has(h, notUs) || has(h, notSecure) {
		t.Errorf("alles eingerichtet: %q", h)
	}
	h = setupHints(saverSetup{IsUs: true, ByPolicy: true, SecureOn: true}, "de")
	if !has(h, "Von der IT festgelegt") {
		t.Errorf("Richtlinie: %q", h)
	}
	h = setupHints(saverSetup{ByPolicy: true, Selected: `C:\Windows\System32\Bubbles.scr`, SecureOn: true}, "de")
	if !has(h, "Von der IT festgelegt") || has(h, notUs) {
		t.Errorf("Richtlinie mit anderem Schoner: %q", h)
	}
	if h := setupHints(saverSetup{}, "en"); len(h) == 0 || has(h, notUs) {
		t.Errorf("englisch: %q", h)
	}
}

func TestDialogStatusLine(t *testing.T) {
	c := config{Server: "https://pdh.example", DeviceID: "d", Profile: "Empfang", PairedAt: "2026-12-05T09:30:00Z"}
	if got := pairedLine(c, true, nil, "de"); got != "Gekoppelt mit Profil „Empfang“ seit 05.12.2026" {
		t.Errorf("de: %q", got)
	}
	if got := pairedLine(c, true, nil, "en"); got != "Paired with profile “Empfang” since 2026-12-05" {
		t.Errorf("en: %q", got)
	}
	if got := pairedLine(config{}, false, nil, "de"); got != "Nicht gekoppelt" {
		t.Errorf("leer: %q", got)
	}
	if got := pairedLine(config{Server: "https://pdh.example", DeviceID: "d"}, true, nil, "de"); got != "Gekoppelt mit https://pdh.example" {
		t.Errorf("ohne Profil: %q", got)
	}
	if got := pairedLine(config{}, false, errors.New("x"), "de"); !strings.HasPrefix(got, "Einstellungen nicht lesbar") {
		t.Errorf("unlesbar: %q", got)
	}
}

func TestDialogPage(t *testing.T) {
	st := dialogState{Lang: "de", Server: `</script><script>alert(1)</script>`, Hinweise: []string{"<b>x</b>"}}
	page := dialogHTML(st)
	if strings.Contains(page, "<script>alert(1)") || strings.Contains(page, "<b>x</b>") {
		t.Fatal("Zustand nicht maskiert in der Seite")
	}
	if !strings.Contains(page, `default-src 'none'`) {
		t.Fatal("Seite ohne Content-Security-Policy")
	}
	for _, src := range []string{"src=\"http", "src='http", "href=\"http", "url(http", "@import"} {
		if strings.Contains(page, src) {
			t.Errorf("Seite lädt von außen: %s", src)
		}
	}
	if strings.Contains(dialogScript, "postMessage(\"ende\")") {
		t.Error("Seitenskript des Dialogs beendet bei Eingaben")
	}
	if !strings.Contains(dialogScript, "RTCPeerConnection") || !strings.Contains(dialogScript, "WebSocket") {
		t.Error("Seitenskript des Dialogs ohne Netzsperre")
	}
}

// I2/M12: die Meldung nach dem Entfernen ergibt sich aus Feldern des Ergebnisses, nicht aus dem Fehlertext.
func TestRemovedText(t *testing.T) {
	cases := []struct {
		res          uninstallResult
		lang         string
		want, reject []string
	}{
		{uninstallResult{}, "de", []string{"wurde entfernt"}, []string{"gesperrt", "Abmelden"}},
		{uninstallResult{Locked: true}, "de", []string{"gesperrt", "Kopplung bleibt gespeichert", "IT"}, []string{"Abmelden am PDH gelang nicht"}},
		{uninstallResult{Locked: true}, "en", []string{"locked", "pairing stays stored", "IT"}, []string{"gesperrt"}},
		{uninstallResult{LogoutErr: errLogout}, "de", []string{"Abmelden am PDH gelang nicht"}, []string{"gesperrt"}},
		{uninstallResult{LogoutErr: errLogout}, "en", []string{"Signing off at PDH failed"}, nil},
		{uninstallResult{Err: errors.New("Programmdatei: belegt\nzweite Zeile"), LogoutErr: errLogout}, "de", []string{"Nicht alles", "belegt", "Abmelden am PDH gelang nicht"}, nil},
		{uninstallResult{Err: errors.New("x"), Locked: true}, "de", []string{"Nicht alles", "Kopplung bleibt gespeichert"}, nil},
		{uninstallResult{StillSelected: true}, "de", []string{"anderen Bildschirmschoner"}, nil},
		{uninstallResult{StillSelected: true}, "en", []string{"different screen saver"}, nil},
	}
	for i, c := range cases {
		got := removedText(c.res, c.lang)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%d: %q ohne %q", i, got, w)
			}
		}
		for _, r := range c.reject {
			if strings.Contains(got, r) {
				t.Errorf("%d: %q enthält %q", i, got, r)
			}
		}
	}
}
