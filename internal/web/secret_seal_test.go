package web

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh/pkg/config"
	"pdh/pkg/datakey"
)

const sealTestKey = "0123456789abcdef0123456789abcdef-sealtest"

func sealTestHandler(t *testing.T) *Handler {
	t.Helper()
	t.Setenv(datakey.MasterEnv, sealTestKey)
	datakey.SetWriteV2(false)
	t.Cleanup(func() { datakey.SetWriteV2(false) })
	return &Handler{jwtSecret: "test-jwt-secret"}
}

// Ohne Freigabe entsteht weiter das alte Format; mit Freigabe das neue; beides ist lesbar.
func TestSecretFormatsReadAndWrite(t *testing.T) {
	h := sealTestHandler(t)
	k := h.pkiKey()
	old, err := encryptSecret(k, "alt-geheim")
	if err != nil || !strings.HasPrefix(old, "v1:") {
		t.Fatalf("ohne Freigabe v1 erwartet: %q %v", old, err)
	}
	datakey.SetWriteV2(true)
	neu, err := encryptSecret(k, "neu-geheim")
	if err != nil || !datakey.IsV2(neu) {
		t.Fatalf("mit Freigabe v2 erwartet: %q %v", neu, err)
	}
	// gemischter Bestand: beide lesbar
	if got, err := decryptSecret(k, old); err != nil || got != "alt-geheim" {
		t.Fatalf("v1 lesen: %q %v", got, err)
	}
	if got, err := decryptSecret(k, neu); err != nil || got != "neu-geheim" {
		t.Fatalf("v2 lesen: %q %v", got, err)
	}
	// Freigabe zurück: v2 bleibt lesbar, neue Werte wieder v1
	datakey.SetWriteV2(false)
	if got, err := decryptSecret(k, neu); err != nil || got != "neu-geheim" {
		t.Fatalf("v2 nach Rückschalten: %q %v", got, err)
	}
	if again, _ := encryptSecret(k, "x"); !strings.HasPrefix(again, "v1:") {
		t.Fatalf("nach Rückschalten v1 erwartet: %q", again)
	}
	if got, err := decryptSecret(k, ""); err != nil || got != "" {
		t.Fatalf("leer: %q %v", got, err)
	}
}

// Ein Geheimnis eines Zwecks öffnet nie mit dem Schlüssel eines anderen.
func TestSecretDomainSeparation(t *testing.T) {
	h := sealTestHandler(t)
	datakey.SetWriteV2(true)
	enc, _ := encryptSecret(h.vpnKey(), "vpn-geheim")
	if _, err := decryptSecret(h.pkiKey(), enc); !errors.Is(err, datakey.ErrWrongKey) {
		t.Fatalf("anderer Zweck: %v", err)
	}
	// v1: alte Schlüssel sind ebenfalls je Zweck getrennt
	datakey.SetWriteV2(false)
	old, _ := encryptSecret(h.vpnKey(), "vpn-geheim")
	if _, err := decryptSecret(h.pkiKey(), old); err == nil {
		t.Fatal("v1 eines anderen Zwecks darf nicht öffnen")
	}
}

// Falscher Hauptschlüssel: klare Meldung, kein Absturz, kein Klartext.
func TestSecretWrongMasterKey(t *testing.T) {
	h := sealTestHandler(t)
	datakey.SetWriteV2(true)
	enc, _ := encryptSecret(h.networkKey(), "wlan-geheim")
	t.Setenv(datakey.MasterEnv, "ein-ganz-anderer-hauptschluessel-0123456789")
	_, err := decryptSecret(h.networkKey(), enc)
	if err == nil || !strings.Contains(err.Error(), "PDH_SETTINGS_KEY") {
		t.Fatalf("klare Fehlermeldung erwartet: %v", err)
	}
	// ohne Hauptschlüssel: v2 nicht lesbar, v1 weiter
	t.Setenv(datakey.MasterEnv, "")
	if _, err := decryptSecret(h.networkKey(), enc); !errors.Is(err, datakey.ErrNoKey) {
		t.Fatalf("ohne Schlüssel: %v", err)
	}
	datakey.SetWriteV2(true) // ohne Schlüssel wirkungslos
	v1, err := encryptSecret(h.networkKey(), "x")
	if err != nil || !strings.HasPrefix(v1, "v1:") {
		t.Fatalf("ohne Schlüssel v1: %q %v", v1, err)
	}
}

// Umschreiben in beide Richtungen; unlesbare Werte bleiben unverändert und werden gezählt.
func TestRewriteValue(t *testing.T) {
	h := sealTestHandler(t)
	keys := h.rewritePurposes()
	old, _ := encryptSecret(h.pkiKey(), "pki-geheim")
	out, changed, err := h.rewriteValue(keys, old, true)
	if err != nil || !changed || !datakey.IsV2(out) {
		t.Fatalf("nach v2: %q %v %v", out, changed, err)
	}
	// der Zweck wird am passenden Schlüssel erkannt
	if got, err := datakey.OpenV2(purposePKI, out); err != nil || got != "pki-geheim" {
		t.Fatalf("Zweck pki: %q %v", got, err)
	}
	// erneut: nichts zu tun (idempotent)
	if _, changed, err := h.rewriteValue(keys, out, true); err != nil || changed {
		t.Fatalf("zweiter Lauf: %v %v", changed, err)
	}
	// zurück
	back, changed, err := h.rewriteValue(keys, out, false)
	if err != nil || !changed || !strings.HasPrefix(back, "v1:") {
		t.Fatalf("zurück: %q %v %v", back, changed, err)
	}
	if got, _ := decryptSecret(h.pkiKey(), back); got != "pki-geheim" {
		t.Fatalf("Rückweg: %q", got)
	}
	// fremder Geheimtext (anderer Anmelde-Schlüssel) bleibt unangetastet
	foreign, _ := encryptSecret((&Handler{jwtSecret: "anderer"}).pkiKey(), "x")
	same, changed, err := h.rewriteValue(keys, foreign, true)
	if !errors.Is(err, errUnreadable) || changed || same != foreign {
		t.Fatalf("unlesbar: %q %v %v", same, changed, err)
	}
	// ohne Hauptschlüssel keine Umstellung
	t.Setenv(datakey.MasterEnv, "")
	if _, _, err := h.rewriteValue(keys, old, true); !errors.Is(err, datakey.ErrNoKey) {
		t.Fatalf("ohne Schlüssel: %v", err)
	}
}

// Jede Spalte mit verschlüsseltem Inhalt (…_enc) in den Migrationen steht im Umschreiber –
// sonst bliebe ein Geheimnis im alten Format zurück und das Umschalten wäre unvollständig.
func TestSecretColumnsComplete(t *testing.T) {
	known := map[string]bool{}
	for _, c := range secretColumns {
		known[c.table+"."+c.col] = true
	}
	// bewusst nicht umgeschrieben (kein Geheimnis oder eigenes Format): siehe Handbuch/Entwurf
	skip := map[string]bool{
		"esppdh_firmware.data_enc": true,
	}
	files, _ := filepath.Glob("../../migrations/*.up.sql")
	if len(files) == 0 {
		t.Skip("keine Migrationen gefunden")
	}
	reCreate := regexp.MustCompile(`(?is)CREATE TABLE(?: IF NOT EXISTS)?\s+(\w+)\s*\((.*?)\n\);`)
	reCol := regexp.MustCompile(`(?m)^\s*(\w+_enc)\s+(?:TEXT|BYTEA|text|bytea)`)
	reAdd := regexp.MustCompile(`(?is)ALTER TABLE\s+(?:IF EXISTS\s+)?(\w+)\s+ADD COLUMN(?: IF NOT EXISTS)?\s+(\w+_enc)\s`)
	found := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, m := range reCreate.FindAllStringSubmatch(s, -1) {
			for _, c := range reCol.FindAllStringSubmatch(m[2], -1) {
				found[m[1]+"."+c[1]] = true
			}
		}
		for _, m := range reAdd.FindAllStringSubmatch(s, -1) {
			found[m[1]+"."+m[2]] = true
		}
	}
	if len(found) < 10 {
		t.Fatalf("Spaltensuche findet zu wenig (%d) – Muster prüfen", len(found))
	}
	var missing []string
	for k := range found {
		if !known[k] && !skip[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("Spalten mit …_enc, die der Umschreiber (secretColumns) nicht kennt: %v – eintragen oder mit Begründung in skip aufnehmen", missing)
	}
}

// Anmeldung am Mailserver nur über geprüftes TLS, außer ausdrücklich erlaubt oder am eigenen Rechner.
func TestSMTPNeedsVerifiedTLS(t *testing.T) {
	cases := []struct {
		c    config.MailConfig
		want bool
	}{
		{config.MailConfig{Host: "mail.firma.de", User: "u", TLSMode: "none"}, true},
		{config.MailConfig{Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: true}, false},
		{config.MailConfig{Host: "mail.firma.de", TLSMode: "none"}, false}, // ohne Anmeldung
		{config.MailConfig{Host: "127.0.0.1", User: "u", TLSMode: "none"}, false},
		{config.MailConfig{Host: "::1", User: "u", TLSMode: "none"}, false},
		{config.MailConfig{Host: "[::1]", User: "u", TLSMode: "none"}, false},
		{config.MailConfig{Host: "localhost", User: "u", TLSMode: "none"}, false},
		{config.MailConfig{Host: "192.168.1.5", User: "u", TLSMode: "none"}, true},
	}
	for i, c := range cases {
		if got := smtpNeedsVerifiedTLS(c.c); got != c.want {
			t.Errorf("Fall %d (%s): %v statt %v", i, c.c.Host, got, c.want)
		}
	}
}

func TestMailInsecureWarnings(t *testing.T) {
	h := &Handler{}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: true, From: "a@b.de"})
	if w := h.mailInsecureWarnings(); len(w) != 1 || !strings.Contains(w[0], "TLS-Prüfung ist ausgeschaltet") {
		t.Fatalf("Warnung erwartet: %v", w)
	}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "starttls", From: "a@b.de"})
	if w := h.mailInsecureWarnings(); len(w) != 0 {
		t.Fatalf("keine Warnung erwartet: %v", w)
	}
}

// Neue SQL-Server-/MySQL-Verbindungen sind verschlüsselt vorbelegt, bestehende behalten ihr Verhalten.
func TestConnFormTLSDefaults(t *testing.T) {
	for _, f := range []string{"import.gohtml", "export.gohtml"} {
		b, err := os.ReadFile("../../web/templates/" + f)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"f_mssql_use_tls", "f_mysql_use_tls"} {
			re := regexp.MustCompile(`<label[^>]*><input type="checkbox" name="` + n + `" checked> TLS-Verschlüsselung</label>\s*(<p class="conn-tls-warn"[^>]*>[^\n]*</p>\s*)?(\{\{template [^\n]*\}\}\s*)?<p[^>]*>Empfohlen: Ohne TLS`)
			if !re.Match(b) {
				t.Errorf("%s: %s nicht vorbelegt, Label nicht geschlossen oder Hinweis fehlt", f, n)
			}
		}
	}
	b, _ := os.ReadFile("../../web/templates/widgets/connection_list.gohtml")
	if !strings.Contains(string(b), "t.checked = false") {
		t.Error("Bearbeiten setzt TLS für bestehende Verbindungen nicht zurück")
	}
}
