package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
	"pdh/pkg/config"
	"pdh/pkg/datakey"
)

// Im Modus „none“ mit Anmeldung: STARTTLS geprüft; ohne STARTTLS nur abweisen, wenn der Server eine
// Anmeldung anbietet; ohne Anmeldung und am eigenen Rechner bleibt alles wie bisher.
func TestSMTPTLSChoice(t *testing.T) {
	withUser := config.MailConfig{Host: "mail.firma.de", User: "u", TLSMode: "none"}
	noUser := config.MailConfig{Host: "mail.firma.de", TLSMode: "none"}
	loop := config.MailConfig{Host: "127.0.0.1", User: "u", TLSMode: "none"}
	allowed := config.MailConfig{Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: true}
	cases := []struct {
		name         string
		c            config.MailConfig
		starttls, au bool
		want         smtpTLSStep
	}{
		{"Anmeldung, STARTTLS, AUTH", withUser, true, true, smtpTLSVerified},
		{"Anmeldung, STARTTLS, AUTH erst nach TLS", withUser, true, false, smtpTLSVerified},
		{"Anmeldung, kein TLS, AUTH angeboten", withUser, false, true, smtpTLSReject},
		{"Anmeldung, kein TLS, kein AUTH: nichts zu schützen", withUser, false, false, smtpTLSPlain},
		{"ohne Benutzer, STARTTLS", noUser, true, false, smtpTLSOpportunistic},
		{"ohne Benutzer, kein TLS", noUser, false, false, smtpTLSPlain},
		{"eigener Rechner, kein TLS, AUTH", loop, false, true, smtpTLSPlain},
		{"eigener Rechner, STARTTLS", loop, true, true, smtpTLSOpportunistic},
		{"ausdrücklich erlaubt, kein TLS, AUTH", allowed, false, true, smtpTLSPlain},
		{"ausdrücklich erlaubt, STARTTLS", allowed, true, true, smtpTLSOpportunistic},
	}
	for _, c := range cases {
		if got := smtpTLSChoice(c.c, c.starttls, c.au); got != c.want {
			t.Errorf("%s: %d statt %d", c.name, got, c.want)
		}
	}
}

// Die Karte warnt schon vor dem Aufbau, der beim Versand abgewiesen würde.
func TestMailWarnsBeforeRejectedSetup(t *testing.T) {
	h := &Handler{}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", From: "a@b.de"})
	w := h.mailInsecureWarnings()
	if len(w) != 1 || !strings.Contains(w[0], "abgewiesen") {
		t.Fatalf("Vorwarnung erwartet: %v", w)
	}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "127.0.0.1", User: "u", TLSMode: "none", From: "a@b.de"})
	if w := h.mailInsecureWarnings(); len(w) != 0 {
		t.Fatalf("eigener Rechner braucht keine Warnung: %v", w)
	}
}

func hbNode(id, ver, fp string, seen bool) haNode {
	return haNode{ID: id, Kind: "node", Version: ver, KeyFP: fp, Seen: seen}
}

// Einschalten im Verbund nur bei erreichbarem Partner mit neuer Fassung und gleicher Schlüssel-Kennung.
func TestDataKeyClusterCheck(t *testing.T) {
	const fp = "abcdef012345"
	mk := func(self string, peers ...haNode) haStatus {
		st := haStatus{Configured: true, Mode: "aktiv-passiv"}
		st.Self.KeyFP = self
		st.Peers = peers
		return st
	}
	cases := []struct {
		name string
		st   haStatus
		own  string
		want string // Teil der Fehlermeldung, "" = frei
	}{
		{"Einzelserver", haStatus{Configured: true, Mode: string(ha.Single)}, fp, ""},
		{"nicht eingerichtet", haStatus{}, fp, ""},
		{"alles passt", mk(fp, hbNode("b", "0.82.269", fp, true)), fp, ""},
		{"Zeuge zählt nicht", mk(fp, hbNode("b", "0.82.269", fp, true), haNode{ID: "z", Kind: "witness", Version: "0.82.100"}), fp, ""},
		{"eigener Ausfallschutz ohne Kennung", mk("", hbNode("b", "0.82.269", fp, true)), fp, "keine Schlüssel-Kennung"},
		{"Dienst und Ausfallschutz verschieden", mk(fp, hbNode("b", "0.82.269", fp, true)), "anderer", "verschiedene PDH_SETTINGS_KEY"},
		{"Partner nicht erreichbar", mk(fp, hbNode("b", "0.82.269", fp, false)), fp, "nicht erreichbar"},
		{"Partner zu alt", mk(fp, hbNode("b", "0.82.268", fp, true)), fp, "mindestens 0.82.269"},
		{"Partner ohne Kennung", mk(fp, hbNode("b", "0.82.269", "", true)), fp, "keine Schlüssel-Kennung"},
		{"anderer Schlüssel", mk(fp, hbNode("b", "0.82.270", "ffffffffffff", true)), fp, "anderen PDH_SETTINGS_KEY"},
	}
	for _, c := range cases {
		err := dataKeyClusterCheck(c.st, c.own)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: unerwartet abgelehnt: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: Ablehnung mit %q erwartet, bekam %v", c.name, c.want, err)
		}
	}
}

// Ohne Hauptschlüssel ist das Einschalten nicht möglich, mit ihm im Einzelbetrieb schon (ohne pdh-ha).
func TestDataKeyEnableCheckNeedsKey(t *testing.T) {
	h := &Handler{jwtSecret: "x"}
	t.Setenv(datakey.MasterEnv, "")
	if err := h.dataKeyEnableCheck(context.Background()); err == nil {
		t.Fatal("ohne Schlüssel muss die Umstellung abgelehnt werden")
	}
}

// Die Kennung desselben Schlüssels ist überall gleich (Dienst und Ausfallschutz).
func TestFingerprintOfMatchesEnv(t *testing.T) {
	t.Setenv(datakey.MasterEnv, sealTestKey)
	if datakey.Fingerprint() == "" || datakey.Fingerprint() != datakey.FingerprintOf(sealTestKey) {
		t.Fatal("Kennungen verschieden")
	}
	if datakey.FingerprintOf("kurz") != "" {
		t.Fatal("zu kurzer Schlüssel hat keine Kennung")
	}
}

// Ein nicht lesbares v2-Geheimnis wird nie durch ein neues ersetzt (der Wert wäre mit dem richtigen
// Schlüssel noch zu retten).
func TestFallbackNeverOverwritesV2(t *testing.T) {
	h := sealTestHandler(t)
	datakey.SetWriteV2(true)
	enc, err := encryptSecret(h.mailBridgeKey(), "brueckenpasswort0123456789abcdef")
	if err != nil || !datakey.IsV2(enc) {
		t.Fatalf("v2 erwartet: %q %v", enc, err)
	}
	t.Setenv(datakey.MasterEnv, "ein-ganz-anderer-hauptschluessel-0123456789") // Schlüssel verloren/ersetzt
	wrote := false
	_, err = h.bridgePasswordFrom(
		func(string) string { return enc },
		func(string, string) error { wrote = true; return nil })
	if err == nil || wrote || !strings.Contains(err.Error(), "PDH_SETTINGS_KEY") {
		t.Fatalf("Fehler mit Hinweis und kein Schreiben erwartet: err=%v wrote=%v", err, wrote)
	}
	// ESPPDH-Gerätekennwort: auch ohne eigene Fehlermeldung kein neues Kennwort
	e := enc
	var pw string
	_, err = h.esppdhLazyPassword(context.Background(), "", "web_password_enc", &e, &pw, "Spiegel", "")
	if err == nil || !strings.Contains(err.Error(), "PDH_SETTINGS_KEY") {
		t.Fatalf("v2-Gerätekennwort darf nie neu erzeugt werden: %v", err)
	}
	if e != enc {
		t.Fatal("gespeicherter Wert verändert")
	}
}

// Nach dem Ausschalten wird erst nach einem vollen Abfragetakt zurückgeschrieben.
func TestDataKeyGapLongerThanPoll(t *testing.T) {
	if dataKeyGap <= dataKeyPollEvery {
		t.Fatalf("Wartezeit %v muss größer sein als der Abfragetakt %v", dataKeyGap, dataKeyPollEvery)
	}
	if !sleepCtx(context.Background(), time.Millisecond) {
		t.Fatal("sleepCtx")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Hour) {
		t.Fatal("abgebrochener Kontext muss das Warten beenden")
	}
}

// Die Karte „Datenschlüssel“: Kennung, beide Zahlen, Warnung, Knöpfe je nach Zustand.
func TestDataKeyCardRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	render := func(k DataKeyStatus) string {
		k.Show = true
		return renderPage(t, tmpl, "server_config", ServerConfigData{Tab: "server", Groups: []envGroupView{{Key: "server", Label: "Server"}}, EnvFile: "/home/pdh/pdh/.env", FileWritable: true, DataKey: k})
	}
	has := func(name, out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: ohne %q", name, w)
			}
		}
	}
	lacks := func(name, out string, no ...string) {
		t.Helper()
		for _, w := range no {
			if strings.Contains(out, w) {
				t.Errorf("%s: unerwartet %q", name, w)
			}
		}
	}
	// aus, noch alles im alten Format: nur „umschreiben“
	out := render(DataKeyStatus{Present: true, Fingerprint: "abc123def456", Old: 7})
	has("aus", out, `id="datakey-card"`, "abc123def456", "7 Geheimnis(se) im alten, 0 im neuen Format", "unwiederbringlich verloren", "Ins neue Format umschreiben", "PDH_SETTINGS_KEY")
	lacks("aus", out, "Zurück zum alten Format", "Rest ins neue Format")
	// gesperrt: Knopf grau, Grund steht da
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", Old: 1, Blocked: "Der Server b ist gerade nicht erreichbar"})
	has("gesperrt", out, "Umstellen ist gerade nicht möglich", "nicht erreichbar", `type="submit" disabled`)
	// an, aber Reste im alten Format (gemischt): beide Richtungen
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", V2On: true, Old: 2, New: 5, Mixed: true})
	has("gemischt", out, "gemischter Bestand", "Zurück zum alten Format", "Rest ins neue Format umschreiben")
	// an und alles umgestellt: nur der Rückweg
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", V2On: true, New: 5})
	has("fertig", out, "Zurück zum alten Format")
	lacks("fertig", out, "Rest ins neue Format", "Ins neue Format umschreiben")
	// aus, aber v2-Werte da (Rückweg unvollständig): „abschließen“ wird angeboten
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", New: 3})
	has("Rückweg offen", out, "Zurück zum alten Format abschließen", "3 im neuen Format")
	// läuft: Fortschritt, keine Knöpfe
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", Running: true, Phase: "Wartet auf Nachzügler"})
	has("läuft", out, "Läuft im Hintergrund: Wartet auf Nachzügler")
	lacks("läuft", out, `action="/admin/server-config/datakey"`)
	// letzter Lauf und Fehler
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", LastMsg: "Geheimnisse umgestellt: 4 umgeschrieben, 0 nicht lesbar, 1 übersprungen, 0 Fehler.", LastErr: "Der Schalter konnte nicht gespeichert werden."})
	has("Ergebnis", out, "Letzter Lauf: Geheimnisse umgestellt", "1 übersprungen", "Der Schalter konnte nicht gespeichert werden.")
	// ohne Schlüssel
	out = render(DataKeyStatus{})
	has("ohne Schlüssel", out, "fehlt oder ist zu kurz")
	lacks("ohne Schlüssel", out, `action="/admin/server-config/datakey"`)
	// Warnung zu E-Mail steht auf der Karte
	out = render(DataKeyStatus{Present: true, Fingerprint: "abc", Insecure: []string{"SMTP: Anmeldung ohne geprüftes TLS ist erlaubt (PDH_SMTP_INSECURE)."}})
	has("SMTP-Warnung", out, "PDH_SMTP_INSECURE")
	// nicht gezeigt: keine Karte (Recht fehlt oder anderer Reiter)
	hidden := renderPage(t, tmpl, "server_config", ServerConfigData{Tab: "server", Groups: []envGroupView{{Key: "server", Label: "Server"}}, EnvFile: ".env", FileWritable: true})
	lacks("verborgen", hidden, "datakey-card")
}

// Ohne angemeldete Person gibt es weder Karte noch Aktion.
func TestMayDataKeyNeedsUser(t *testing.T) {
	h := &Handler{}
	if h.mayDataKey(httptest.NewRequest("POST", "/admin/server-config/datakey", nil)) {
		t.Fatal("ohne Person darf nichts erlaubt sein")
	}
}
