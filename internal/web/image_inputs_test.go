package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Jedes <input type="file"> der Oberfläche wird entweder vom Fänger in pdh-image.js erfasst (accept leer oder
// mit Bildern/PDF) oder steht hier mit Grund; wer bewusst nicht verkleinert werden soll (data-no-shrink),
// steht ebenfalls hier. Wer ein neues Dateifeld anlegt, muss diese Listen bewusst ergänzen.
var (
	// Dateien in voller Auflösung: Wandbildschirme, Terminal-Folien, Avatar, Logo und Felder, die ihre Bilder
	// selbst aufbereiten (Auslesen von Codes, Chat, Assistenten mit eigener Verkleinerung auf 1600 px).
	noShrinkInputs = map[string]int{
		"chat.gohtml":                      1, // eigene Aufbereitung in addFiles (Summe über alle wartenden Dateien)
		"easy.gohtml":                      2, // Easy-Modus verkleinert selbst (1600 px)
		"equipment_capture.gohtml":         1, // Code scannen: wird ausgelesen, nicht gespeichert
		"inventory.gohtml":                 1, // Barcode fotografieren: wird ausgelesen, nicht gespeichert
		"inventory_scan.gohtml":            4, // Lieferschein/Teil fotografieren: eigene Aufbereitung
		"qr_approve.gohtml":                1, // QR-Code vom PC scannen: wird ausgelesen, nicht gespeichert
		"server_config.gohtml":             4, // Logo, Startbild der App, Anmelde- und Arbeitsflächen-Hintergrund (Server prüft Größe und Bildinhalt selbst)
		"terminal_slide_form.gohtml":       1, // Folie des Terminals (Wandbild, volle Auflösung)
		"tooling_change.gohtml":            2, // Code scannen (Einsatzstelle, Werkzeug): wird ausgelesen, nicht gespeichert
		"widgets/avatar_edit.gohtml":       1, // Profilbild
		"widgets/create_wizard.gohtml":     2, // Anlege-Assistent verkleinert selbst (1600 px)
		"widgets/dashboard_widgets.gohtml": 1, // Code scannen
		"widgets/doc_view.gohtml":          1, // Dateien für Infobildschirm, Bildschirmschoner und Leitstand (volle Auflösung)
	}
	// accept ohne Bilder und PDF: der Fänger fasst sie nicht an.
	uncapturedInputs = map[string]int{
		"backup.gohtml":                  1, // Sicherung .zip
		"design_import.gohtml":           3, // Designpaket (JSON) und Schriften (TTF), kein Bild
		"inventory_boms.gohtml":          2, // Stücklisten-Import (CSV/XLSX), kein Bild
		"lab_detail.gohtml":              1, // Labor: Import-Datei (CSV/Excel)
		"readings_import.gohtml":         1, // Messwerte aus Datei (CSV/Excel), kein Bild
		"m365.gohtml":                    4, // Office-Vorlagen; Signaturen übernehmen (.json, .htm)
		"server_config.gohtml":           1, // YAML
		"app_devices.gohtml":             2, // PDH-App für Android (APK) und Web-App (ZIP), kein Bild
		"tia_block.gohtml":               1, // SCL/DB-Quelle
		"widgets/internet_access.gohtml": 3, // Stammzertifikat, eigenes Zertifikat und Schlüssel, kein Bild
		"widgets/vpn.gohtml":             1, // Konfigurationsdatei
		"widgets/sounds_card.gohtml":     1, // Klangdatei (MP3/OGG/WAV), kein Bild
	}
)

var fileInputRe = regexp.MustCompile(`<input[^>]*type=\\?["']?file\\?["']?[^>]*>`)
var acceptRe = regexp.MustCompile(`accept=\\?"([^"\\]*)`)
var wantedRe = regexp.MustCompile(`image/|\.jpe?g|\.png|\.webp|\.pdf|application/pdf`)

func TestEveryFileInputIsCapturedOrListed(t *testing.T) {
	root := filepath.Join("..", "..", "web", "templates")
	noShrink, uncaptured := map[string]int{}, map[string]int{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".gohtml") {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		for _, tag := range fileInputRe.FindAllString(string(b), -1) {
			accept := ""
			if m := acceptRe.FindStringSubmatch(tag); m != nil {
				accept = strings.ToLower(m[1])
			}
			captured := accept == "" || wantedRe.MatchString(accept)
			switch {
			case !captured:
				uncaptured[rel]++
			case strings.Contains(tag, "data-no-shrink"):
				noShrink[rel]++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cmp := func(what string, got, want map[string]int) {
		keys := map[string]bool{}
		for k := range got {
			keys[k] = true
		}
		for k := range want {
			keys[k] = true
		}
		var names []string
		for k := range keys {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			if got[k] != want[k] {
				t.Errorf("%s: %s hat %d Dateifelder, die Liste in image_inputs_test.go nennt %d – bewusst ergänzen (mit Grund)", what, k, got[k], want[k])
			}
		}
	}
	cmp("data-no-shrink", noShrink, noShrinkInputs)
	cmp("vom Fänger nicht erfasst", uncaptured, uncapturedInputs)
}

// Felder ohne Verkleinern, die eigene Grenzen kennen, behalten sie (der Fänger prüft sie weiter).
func TestNoShrinkInputsKeepTheirLimits(t *testing.T) {
	for rel, max := range map[string]string{
		"terminal_slide_form.gohtml": `data-max-mb="5"`,
		"widgets/avatar_edit.gohtml": `data-max-mb="8"`,
		"server_config.gohtml":       `data-max-mb="3"`,
		"widgets/doc_view.gohtml":    `data-max-mb="20"`,
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", rel))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), max) {
			t.Errorf("%s: %s fehlt", rel, max)
		}
	}
}

// Jedes Dateifeld, das an den Anhangsdienst hochlädt (uploadFiles, pdUpload, mtUpload), trägt die Gesamtgrenze
// als Attribut (data-max-total-mb="60"); die Grenze steht nicht mehr im Skript. Ohne das Attribut gälte das
// allgemeine Formular-Limit von 63 MB und eine Auswahl über 60 MB käme erst am Server zum Scheitern.
func TestAttachmentInputsCarryTotal(t *testing.T) {
	root := filepath.Join("..", "..", "web")
	seen := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(filepath.ToSlash(p), "/vendor/") || (!strings.HasSuffix(p, ".gohtml") && !strings.HasSuffix(p, ".js")) {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		for _, tag := range fileInputRe.FindAllString(string(b), -1) {
			if !regexp.MustCompile(`uploadFiles\(|pdUpload\(|mtUpload\(`).MatchString(tag) {
				continue
			}
			seen++
			if !strings.Contains(tag, `data-max-total-mb="60"`) {
				t.Errorf("%s: Dateifeld für den Anhangsdienst ohne data-max-total-mb=\"60\": %s", p, tag)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 15 {
		t.Errorf("nur %d Dateifelder des Anhangsdienstes gefunden – Suche prüfen", seen)
	}
	// das Skript errät die Grenze nicht mehr aus dem Text des Handlers
	js := readStatic(t, "../../web/static/ui/pdh-image.js")
	if strings.Contains(js, "indexOf('uploadFiles(')") || strings.Contains(js, `'data-max-total'`) {
		t.Errorf("pdh-image.js liest die Grenze noch aus dem Handler-Text bzw. dem alten Attribut")
	}
}
