package web

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Klänge (sounds.go): Prüfung der Dateien am Inhalt, Wahl je Person, Recht, Karte und Skript.

func wavBytes(n int) []byte {
	b := make([]byte, 44+n)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+n))
	copy(b[8:], "WAVEfmt ")
	return b
}

func TestValidateSound(t *testing.T) {
	pad := func(prefix string) []byte { return append([]byte(prefix), make([]byte, 80)...) }
	for _, c := range []struct {
		name string
		data []byte
		ext  string
		err  bool
	}{
		{"wav", wavBytes(100), ".wav", false},
		{"ogg", pad("OggS"), ".ogg", false},
		{"mp3 mit ID3", pad("ID3"), ".mp3", false},
		{"mp3 ohne ID3", append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 80)...), ".mp3", false},
		{"leer", nil, "", true},
		{"zu groß", append(wavBytes(0), make([]byte, soundMaxBytes)...), "", true},
		{"png als Klang", append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 80)...), "", true},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "", true},
		{"html", []byte("<html><script>alert(1)</script></html>" + strings.Repeat(" ", 80)), "", true},
		{"RIFF ohne WAVE", append([]byte("RIFFxxxxAVI LIST"), make([]byte, 80)...), "", true},
	} {
		ext, err := validateSound(c.data)
		if (err != nil) != c.err || ext != c.ext {
			t.Errorf("%s: %q, %v (erwartet %q, Fehler %v)", c.name, ext, err, c.ext, c.err)
		}
	}
}

func TestSoundFileURL(t *testing.T) {
	for u, want := range map[string]string{
		"/uploads/branding/sound-welcome-ab12.mp3":     "/uploads/branding/sound-welcome-ab12.mp3",
		"/uploads/branding/x.WAV":                      "/uploads/branding/x.WAV",
		"/uploads/branding/x.ogg":                      "/uploads/branding/x.ogg",
		"/uploads/branding/x.png":                      "",
		"/uploads/branding/../x.mp3":                   "",
		"/uploads/branding/a/b.mp3":                    "",
		"/uploads/branding/.hidden.mp3":                "",
		"/uploads/ticket/x.mp3":                        "",
		"https://fremd.example/uploads/branding/x.mp3": "",
		"javascript:alert(1).mp3":                      "",
		"":                                             "",
	} {
		if got := soundFileURL(u); got != want {
			t.Errorf("soundFileURL(%q) = %q, want %q", u, got, want)
		}
	}
}

func TestSoundModesAndPrefs(t *testing.T) {
	if normWelcome("") != soundWelcomeLogin || normWelcome("x") != soundWelcomeLogin || normWelcome("day") != soundWelcomeDay || normWelcome("off") != soundWelcomeOff {
		t.Error("Willkommen: Vorgabe oder Auswahl falsch")
	}
	if normFault("") != soundFaultOff || normFault("x") != soundFaultOff || normFault("all") != soundFaultAll || normFault("maint") != soundFaultMaint {
		t.Error("Störung: Vorgabe oder Auswahl falsch")
	}
	// gespeichert wird nur, was von der Vorgabe abweicht; Unbekanntes fällt weg
	p := sanitizeAreaPrefs(uiAreaPrefs{SndWelcome: "day", SndFault: "maint"})
	if p.SndWelcome != "day" || p.SndFault != "maint" {
		t.Errorf("Wahl verloren: %+v", p)
	}
	p = sanitizeAreaPrefs(uiAreaPrefs{SndWelcome: "login", SndFault: "<script>"})
	if p.SndWelcome != "" || p.SndFault != "" {
		t.Errorf("Vorgabe oder Unbekanntes gespeichert: %+v", p)
	}
	b, _ := json.Marshal(sanitizeAreaPrefs(uiAreaPrefs{SndWelcome: "off"}))
	if !strings.Contains(string(b), `"sndw":"off"`) || strings.Contains(string(b), "sndf") {
		t.Errorf("JSON: %s", b)
	}
}

// Wer nicht angemeldet oder ein Systembenutzer (Terminal, Handscanner) ist, bekommt keinen Klang.
func TestSoundBootSilentPlaces(t *testing.T) {
	h := &Handler{}
	own := uiAreaPrefs{SndWelcome: "day", SndFault: "all"}
	mk := func(path string, u *users.User, mod func(*BaseData)) soundBoot {
		r := httptest.NewRequest("GET", path, nil)
		if u != nil {
			r = saverReq("GET", path, u)
		}
		d := &BaseData{Page: "dashboard"}
		if mod != nil {
			mod(d)
		}
		return h.soundBootFor(r, d, own)
	}
	person := &users.User{ID: "u1", Role: "viewer"}
	if got := mk("/", person, nil); got.Welcome != "day" || got.Fault != "all" || got.WelcomeURL == "" || got.FaultURL == "" {
		t.Errorf("normale Seite: %+v", got)
	}
	for name, got := range map[string]soundBoot{
		"Gast":        mk("/", nil, nil),
		"Systemuser":  mk("/", &users.User{ID: "u2", IsSystemUser: true}, nil),
		"Terminal":    mk("/terminal/x", person, nil),
		"global":      mk("/global/x", person, nil),
		"Leitstand":   mk("/", person, func(d *BaseData) { d.Page = "leitstand" }),
		"Druck":       mk("/?print=1", person, nil),
		"Standort":    mk("/", person, func(d *BaseData) { d.TerminalInfraID = "a1" }),
		"Testansicht": mk("/", person, func(d *BaseData) { d.TestTerminal = "T1" }),
		"Kurzsitzung": mk("/", person, func(d *BaseData) { d.IsOverrideSession = true }),
	} {
		if got != (soundBoot{}) {
			t.Errorf("%s: Klang trotz Ausschluss: %+v", name, got)
		}
	}
}

// Recht: Hochladen und Entfernen nur mit branding.sounds überall; Rechte-Sperre, Spiegel, Handler.
func TestSoundRoutesGuarded(t *testing.T) {
	for _, p := range []string{"/admin/gestaltung/klaenge/welcome", "/admin/gestaltung/klaenge/fault",
		"/admin/gestaltung/klaenge/welcome/delete", "/admin/gestaltung/klaenge/fault/delete"} {
		_, perm, ref, _, hit := matchGate("POST", p)
		if !hit || perm != permBrandingSounds || ref != gateEverywhere {
			t.Errorf("%s: Rechte-Sperre %v %q %q, want %q überall", p, hit, perm, ref, permBrandingSounds)
		}
		if mirrorAllowedWrite(p) {
			t.Errorf("%s: am Spiegel erlaubt", p)
		}
	}
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	u := &users.User{ID: "u1", Role: "viewer"}
	for _, fn := range []http.HandlerFunc{h.SoundUploadWeb, h.SoundDeleteWeb} {
		rec := httptest.NewRecorder()
		fn(rec, saverReq("POST", "/admin/gestaltung/klaenge/welcome", u))
		if rec.Code != http.StatusForbidden {
			t.Errorf("ohne Recht: HTTP %d, want 403", rec.Code)
		}
	}
}

// Karte unter Gestaltung: Player je Platz, Hochladen nur mit Recht, Meldungen aus festen Texten.
func TestSoundCardRenders(t *testing.T) {
	d := UICatalogData{BaseData: frameTestData(false).BaseData}
	d.SoundCard = soundCardData{CanEdit: true, Msg: soundCardMsgs["gespeichert"].Text, Rows: []soundCardRow{
		{Key: "welcome", Label: "Willkommensklang", URL: "/vendor/1/ui/pdh-welcome.wav"},
		{Key: "fault", Label: "Störungsklang", URL: "/uploads/branding/sound-fault-ab.mp3", Custom: true}}}
	out := renderPage(t, loadTestTemplates(t), "ui_catalog", d)
	card := between(out, `<section class="card" id="klaenge"`, `</section>`)
	if card == "" {
		t.Fatal("Karte „Klänge“ fehlt")
	}
	for _, want := range []string{`action="/admin/gestaltung/klaenge/welcome"`, `action="/admin/gestaltung/klaenge/fault"`,
		`enctype="multipart/form-data"`, `name="sound"`, `<audio controls`, `/uploads/branding/sound-fault-ab.mp3`,
		`action="/admin/gestaltung/klaenge/fault/delete"`, "Klang gespeichert."} {
		if !strings.Contains(card, want) {
			t.Errorf("Karte ohne %q", want)
		}
	}
	if strings.Contains(card, `/klaenge/welcome/delete`) {
		t.Error("Standardklang hat einen Entfernen-Knopf")
	}
	if strings.Contains(out, "ZgotmplZ") {
		t.Error("Angabe von html/template verworfen (ZgotmplZ)")
	}
	d.SoundCard.CanEdit = false
	ro := between(renderPage(t, loadTestTemplates(t), "ui_catalog", d), `<section class="card" id="klaenge"`, `</section>`)
	if strings.Contains(ro, "<form") || !strings.Contains(ro, "<audio controls") || !strings.Contains(ro, "für alle Abteilungen") {
		t.Error("ohne Recht: Formulare sichtbar oder Player/Hinweis fehlt")
	}
}

// pdh-boot trägt den Eintrag "sound" in beiden Rahmen; das Skript ist eingebunden und hat keine Vorlagen-Syntax.
func TestSoundBootAndScript(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		d := frameTestData(newFrame)
		d.Sound = soundBoot{Welcome: "day", Fault: "all", WelcomeURL: "/vendor/1/ui/pdh-welcome.wav", FaultURL: "/vendor/1/ui/pdh-fault.wav"}
		page := renderFrameForTest(t, "server_config", d)
		m := bootBlockRe.FindStringSubmatch(page)
		if m == nil {
			t.Fatal("Seite ohne pdh-boot")
		}
		var boot struct {
			Sound map[string]any `json:"sound"`
		}
		if err := json.Unmarshal([]byte(m[1]), &boot); err != nil {
			t.Fatalf("pdh-boot: %v", err)
		}
		if boot.Sound["welcome"] != "day" || boot.Sound["fault"] != "all" || boot.Sound["faultURL"] == nil {
			t.Errorf("neuer Rahmen %v: sound = %v", newFrame, boot.Sound)
		}
		if !strings.Contains(page, "pdh-sounds.js") {
			t.Errorf("neuer Rahmen %v: Skript nicht eingebunden", newFrame)
		}
	}
	js, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-sounds.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "{{") {
		t.Error("pdh-sounds.js enthält Vorlagen-Syntax")
	}
	for _, want := range []string{"PDH_BOOT", "/api/klang/stoerung", "pdh_welcome", "visibilityState"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("pdh-sounds.js ohne %q", want)
		}
	}
	// Standardklänge liegen mit und sind echte wav-Dateien
	for _, f := range []string{"pdh-welcome.wav", "pdh-fault.wav"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", f))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := validateSound(b); err != nil || len(b) > soundMaxBytes {
			t.Errorf("%s: %v (%d Byte)", f, err, len(b))
		}
		if !bytes.Contains(b[:44], []byte("WAVE")) {
			t.Errorf("%s: kein WAVE-Kopf", f)
		}
	}
	if uiTypes[".wav"] == "" {
		t.Error("uiTypes ohne .wav: Standardklänge würden nicht ausgeliefert")
	}
}

// Ohne Leserecht für Störungen gibt es keine Störungen zu läuten.
func TestSoundFaultPollNeedsFaultRight(t *testing.T) {
	granted := map[string]bool{}
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return granted[p] }}
	r := saverReq("GET", "/api/klang/stoerung", &users.User{ID: "u1"})
	if h.soundMaySeeFaults(r) {
		t.Fatal("ohne Recht darf keine Störung sichtbar sein")
	}
	for _, p := range []string{"faults.view", "faults.edit", "faults.resolve"} {
		granted = map[string]bool{p: true}
		if !h.soundMaySeeFaults(r) {
			t.Errorf("%s müsste genügen", p)
		}
	}
	granted = map[string]bool{"tickets.view": true}
	if h.soundMaySeeFaults(r) {
		t.Error("ein fremdes Recht darf nicht genügen")
	}
}

// Klangdateien unter /uploads kommen mit festem Audio-Typ und nosniff.
func TestSoundUploadsDelivery(t *testing.T) {
	for ext, mime := range map[string]string{".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".wav": "audio/wav"} {
		w := httptest.NewRecorder()
		uploadsHeaders(w, "/uploads/branding/sound-welcome-ab12"+ext)
		if got := w.Header().Get("Content-Type"); got != mime {
			t.Errorf("%s: Typ %q, erwartet %q", ext, got, mime)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: nosniff fehlt", ext)
		}
	}
}