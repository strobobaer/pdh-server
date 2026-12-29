package setup

import (
	"bytes"
	"html/template"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestSetupCode(t *testing.T) {
	w := &wizard{code: newCode()}
	if len(w.code) != 9 || w.code[4] != '-' {
		t.Fatalf("Code %q", w.code)
	}
	if err := w.checkCode(strings.ToLower(strings.ReplaceAll(w.code, "-", ""))); err != nil {
		t.Errorf("Code ohne Bindestrich/klein abgelehnt: %v", err)
	}
	for i := 0; i < 10; i++ {
		_ = w.checkCode("FALSCH")
	}
	if err := w.checkCode(w.code); err == nil {
		t.Error("nach 10 Fehlversuchen nicht gesperrt")
	}
}

func TestAdminFromForm(t *testing.T) {
	ok := url.Values{"first_name": {"Max"}, "last_name": {"Muster"}, "username": {"Admin"}, "email": {"max@firma.de"},
		"password": {"sehrgeheim1"}, "password2": {"sehrgeheim1"}}
	r := httptest.NewRequest("POST", "/setup/finish", strings.NewReader(ok.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	a, err := adminFromForm(r)
	if err != nil || a.username != "admin" {
		t.Fatalf("%v %+v", err, a)
	}
	bad := []url.Values{
		{"first_name": {"M"}, "last_name": {"M"}, "username": {"ad"}, "email": {"a@b.de"}, "password": {"sehrgeheim1"}, "password2": {"sehrgeheim1"}},
		{"first_name": {"M"}, "last_name": {"M"}, "username": {"admin"}, "email": {"kein"}, "password": {"sehrgeheim1"}, "password2": {"sehrgeheim1"}},
		{"first_name": {"M"}, "last_name": {"M"}, "username": {"admin"}, "email": {"a@b.de"}, "password": {"kurz"}, "password2": {"kurz"}},
		{"first_name": {"M"}, "last_name": {"M"}, "username": {"admin"}, "email": {"a@b.de"}, "password": {"sehrgeheim1"}, "password2": {"anders12345"}},
		{"first_name": {"M"}, "last_name": {"M"}, "username": {"pdh-system"}, "email": {"a@b.de"}, "password": {"sehrgeheim1"}, "password2": {"sehrgeheim1"}},
	}
	for _, v := range bad {
		r := httptest.NewRequest("POST", "/setup/finish", strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err := adminFromForm(r); err == nil {
			t.Errorf("akzeptiert: %v", v)
		}
	}
}

func TestSetupTemplateRenders(t *testing.T) {
	path := filepath.Join("..", "..", "web", "templates", "setup.gohtml")
	tmpl, err := template.New("setup.gohtml").Funcs(template.FuncMap{"list": func(v ...string) []string { return v }}).ParseFiles(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []pageData{
		{NeedDB: true, DBError: "connection refused", Form: map[string]string{}, EnvFile: ".env", PublicURL: "http://pdh:8090", DefaultDBHost: "localhost"},
		{NeedDB: false, Form: map[string]string{"username": "chef"}, EnvFile: ".env"},
		{Done: true, DoneNotes: []string{"Datenbank pdh angelegt"}, Form: map[string]string{}},
		{NeedDB: true, DBFromEnv: true, Form: map[string]string{}},
	} {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, "setup", d); err != nil {
			t.Fatalf("%+v: %v", d, err)
		}
		out := buf.String()
		switch {
		case d.Done:
			if !strings.Contains(out, "Einrichtung abgeschlossen") || !strings.Contains(out, "Datenbank pdh angelegt") {
				t.Error("Abschlussseite unvollständig")
			}
		case d.DBFromEnv:
			if strings.Contains(out, `name="admin_password"`) || !strings.Contains(out, "von außen vorgegeben") {
				t.Error("Docker-Hinweis fehlt / Eingaben trotzdem angeboten")
			}
		case d.NeedDB:
			for _, want := range []string{"Einrichtungscode", "Automatisch anlegen", "connection refused", `name="new_db"`, `name="password2"`, "http://pdh:8090"} {
				if !strings.Contains(out, want) {
					t.Errorf("Assistent enthält %q nicht", want)
				}
			}
		default:
			if strings.Contains(out, "Automatisch anlegen") || !strings.Contains(out, `value="chef"`) {
				t.Error("Nur-Administrator-Modus falsch")
			}
		}
	}
}

// Benutzer aus dem Assistenten müssen sich anmelden können: users.department und
// users.phone werden beim Anmelden in string gelesen – NULL ließ die Anmeldung
// mit „benutzer nicht gefunden“ scheitern.
func TestCreateAdminFillsTextColumns(t *testing.T) {
	for _, col := range []string{"department", "phone"} {
		if !strings.Contains(createAdminSQL, col) {
			t.Errorf("Administrator wird ohne %s angelegt (NULL)", col)
		}
	}
}

func TestUsersTextColumnsMigration(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", "139_users_text_defaults.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"SET department = '' WHERE department IS NULL", "SET phone = '' WHERE phone IS NULL",
		"ALTER COLUMN department SET DEFAULT ''", "ALTER COLUMN phone SET DEFAULT ''"} {
		if !strings.Contains(s, want) {
			t.Errorf("Migration ohne %q", want)
		}
	}
	// kein NOT NULL: ältere ZIP-Sicherungen mit NULL müssen sich weiter einspielen lassen
	if strings.Contains(s, "SET NOT NULL") {
		t.Error("NOT NULL bricht die Wiederherstellung alter Sicherungen")
	}
}

// Ein Neustart während der Einrichtung (z. B. durch pdh-install.sh) darf den Code nicht ändern: Er steht schon im
// Browser oder auf dem Zettel des Administrators.
func TestSetupCodeSurvivesRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "setup-code.txt")
	first := codeFor(file)
	if again := codeFor(file); again != first {
		t.Errorf("Code nach Neustart %q, vorher %q", again, first)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	renewed := codeFor(file)
	if renewed == first {
		t.Error("ein über 24 Stunden alter Code gilt weiter")
	}
	if b, _ := os.ReadFile(file); strings.TrimSpace(string(b)) != renewed {
		t.Errorf("Datei nennt %q, es gilt %q", b, renewed)
	}
	if st, err := os.Stat(file); err != nil || time.Since(st.ModTime()) > time.Hour {
		t.Error("der neue Code trägt noch das alte Datum")
	}
	for _, bad := range []string{"", "AAAA", "AAAA-AAA0", "aaaa-aaaa", "AAAA-AAAA\nBBBB-BBBB"} {
		if err := os.WriteFile(file, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := codeFor(file); got == strings.TrimSpace(bad) || len(got) != 9 {
			t.Errorf("Inhalt %q ergab den Code %q", bad, got)
		}
	}
}

// Die Code-Datei liest nur der Dienstbenutzer, auch wenn sie schon mit weiteren Rechten dalag.
func TestSetupCodeFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows kennt keine Unix-Rechte")
	}
	for name, content := range map[string]string{"übernommen": "ABCD-EFGH\n", "überschrieben": "alt\n"} {
		file := filepath.Join(t.TempDir(), "setup-code.txt")
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, 0o644); err != nil {
			t.Fatal(err)
		}
		codeFor(file)
		st, err := os.Stat(file)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s: Rechte %v (%v), erwartet 0600", name, st.Mode().Perm(), err)
		}
	}
}

func TestSetupCodeWriteErrorIsLogged(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = old })
	c := codeFor(filepath.Join(t.TempDir(), "fehlt", "setup-code.txt"))
	if len(c) != 9 {
		t.Errorf("Code %q", c)
	}
	if !strings.Contains(buf.String(), "nicht gespeichert") {
		t.Errorf("Schreibfehler nicht gemeldet: %s", buf.String())
	}
}

// /health bleibt während der Einrichtung bei 503 (Update-Agent und Verbund verlassen sich darauf) und sagt, ob schon
// jemand die Einrichtungsseite geöffnet hat.
func TestSetupHealth(t *testing.T) {
	tmpl := template.Must(template.New("setup").Parse(`{{define "setup"}}x{{end}}`))
	w := &wizard{tmpl: tmpl, code: newCode()}
	health := func() string {
		rec := httptest.NewRecorder()
		w.health(rec, httptest.NewRequest("GET", "/health", nil))
		if rec.Code != 503 {
			t.Errorf("Status %d, erwartet 503", rec.Code)
		}
		return rec.Body.String()
	}
	if got := health(); got != `{"status":"setup","needdb":true,"opened":false}` {
		t.Errorf("vorher: %s", got)
	}
	w.page(httptest.NewRecorder(), httptest.NewRequest("GET", "/setup", nil))
	if got := health(); got != `{"status":"setup","needdb":true,"opened":true}` {
		t.Errorf("nach dem Öffnen: %s", got)
	}
}
