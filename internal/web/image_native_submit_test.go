package web

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Quelltext-Wächter (Korrekturrunde 5): Wer eine Datei per form.submit() absendet (das löst kein submit-Ereignis aus,
// also auch nicht den Wächter in pdh-image.js), prüft vorher mit pdhImage.checkForm(form) die Einzel- und
// Gesamtgrenze. Gilt für alle Vorlagen und Skripte; Absender ohne Dateifeld sind nicht betroffen.
func TestFileFormSubmitsUseCheckForm(t *testing.T) {
	for _, root := range []string{filepath.Join("..", "..", "web", "templates"), filepath.Join("..", "..", "web", "static", "ui")} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".gohtml") || strings.HasSuffix(p, ".js")) {
				return err
			}
			b, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			src := string(b)
			for i, line := range strings.Split(src, "\n") {
				if !strings.Contains(line, ".submit()") {
					continue
				}
				// Zeile mit Dateifeld und direktem Absenden (onchange="this.form.submit()")
				if strings.Contains(line, `type="file"`) && !strings.Contains(line, "checkForm") && !strings.Contains(line, "submitForm") {
					t.Errorf("%s:%d: Dateifeld sendet mit submit() ohne pdhImage.checkForm", p, i+1)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// die bekannten Absender (Avatar, Ersatzteil-Bild) und die Rückfälle im Rahmen nutzen den Helfer
	for _, f := range []string{"widgets/avatar_edit.gohtml", "inventory_detail.gohtml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		// submitForm prüft selbst mit checkForm und sendet per fetch (413 von nginx wird zum übersetzten Satz)
		if !strings.Contains(string(b), "pdhImage.submitForm(this.form)") {
			t.Errorf("%s: kein pdhImage.submitForm(this.form)", f)
		}
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-app.js"))
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, ".submit()") && !strings.Contains(line, "checkForm") && !strings.Contains(line, "requestSubmit") {
			t.Errorf("pdh-app.js:%d: form.submit() ohne checkForm", i+1)
		}
	}
}

// Verhalten von send() mit gespielten Teilen (Node): Entwurf, Antwortbezug, Erwähnungen und Dateien nach der Antwort.
func TestChatSendScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	out, err := exec.Command(node, filepath.Join("testdata", "chat_send.js"), filepath.Join("..", "..", "web", "templates", "chat.gohtml")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Verhalten von pdhImage.submitForm mit gespielten Teilen (Node): ein Upload je Formular, 413 mit HTML wird zur
// Meldung mit Dateiname, Feld geleert, Sperre wieder frei.
func TestSubmitFormScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	out, err := exec.Command(node, filepath.Join("testdata", "image_submit_form.js"), filepath.Join("..", "..", "web", "static", "ui", "pdh-image.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Der Chat (Korrekturrunde 5): beim Senden merkt er sich genau die gesendeten Dateien und den Text; die Antwort
// entfernt nur diese, leert den Text nur unverändert im selben Chat und entwertet keine laufende Aufbereitung;
// nur ein echter Chatwechsel ändert die Epoche; die Meldung nennt die Summe samt abgelehnter Datei, formatiert
// über Intl.NumberFormat.
func TestChatSendKeepsNewerFiles(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "chat.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "async function send()")
	if i < 0 {
		t.Fatal("send() nicht gefunden")
	}
	end := strings.Index(src[i:], "let lastTyping")
	send := src[i : i+end]
	for _, want := range []string{"const sentFiles = S.pendingFiles.slice()", "new Set(sentFiles)", "S.pendingFiles.filter(", "S.sendSeq === seq", "(S.rev | 0) === rev", "S.current === sentChat"} {
		if !strings.Contains(send, want) {
			t.Errorf("send(): %q fehlt", want)
		}
	}
	if strings.Contains(send, "S.epoch") {
		t.Error("send() darf die Epoche nicht ändern (laufende Aufbereitung bliebe sonst verworfen)")
	}
	if strings.Contains(send, "S.pendingFiles = []") {
		t.Error("send() leert alle wartenden Dateien statt nur der gesendeten")
	}
	j := strings.Index(src, "async function open(id)")
	if j < 0 || !strings.Contains(src[j:j+400], "if(S.current !== id) S.epoch") {
		t.Error("open(): Epoche wird nicht bei einem Chatwechsel erhöht")
	}
	if n := strings.Count(src, "S.epoch = (S.epoch | 0) + 1"); n != 1 {
		t.Errorf("S.epoch wird an %d Stellen erhöht, erwartet genau 1 (Chatwechsel)", n)
	}
	k := strings.Index(src, "function addFiles(")
	add := src[k : k+strings.Index(src[k:], "function renderPending")]
	for _, want := range []string{"Intl.NumberFormat", "all += f.size", "S.prepTail"} {
		if !strings.Contains(add, want) {
			t.Errorf("addFiles(): %q fehlt", want)
		}
	}
}
