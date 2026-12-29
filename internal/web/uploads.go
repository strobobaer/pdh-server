package web

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// UploadsHandler liefert den Ordner uploads unter /uploads/* ohne Anmeldung aus (Bilder,
// Anhänge, Logos – wie bisher). Ausgenommen ist uploads/esppdh: Dort liegt die Firmware der
// ESPPDH-Geräte (verschlüsselt, mit WLAN- und MQTT-Kennwort), die nur über die Seiten mit
// Recht herausgegeben wird; ebenso uploads/obligation und uploads/obligation_log (Dokumente und
// Nachweise der Einträge einer Anlage). Für diese Ordner antwortet /uploads immer 404 – auch für die
// Liste der Dateien, in jeder Groß-/Kleinschreibung, mit Pfad-Tricks („./“, „//“, „x/../“),
// mit Namen, die Windows wie „esppdh“ öffnet („esppdh.“, „esppdh “, „esppdh::$DATA“), und über
// einen zweiten Weg zum selben Ordner im Dateisystem (Verweis wie uploads/uploads -> uploads):
// geprüft werden der bereinigte Pfad und der echte Pfad des Ziels.
//
// Diese Fassung liefert ohne Anmeldung aus (Grundbaustein und Tests). Im Server hängt
// (*Handler).UploadsHandler (uploads_guard.go) die Prüfung von Anmeldung und Sicht davor.
func UploadsHandler(dir string) http.Handler { return newUploadsHandler(dir, nil) }

// uploadsGrant: Ergebnis der Prüfung (uploads_guard.go) für die Antwort einer Datei.
type uploadsGrant struct {
	filename string // ursprünglicher Dateiname für den Download ("" = ohne Namen)
	cache    string // Cache-Control ("" = keine Angabe)
}

// uploadsGuard prüft eine Datei vor der Auslieferung. false = die Antwort ist schon geschrieben.
type uploadsGuard func(w http.ResponseWriter, r *http.Request, rel string) (uploadsGrant, bool)

// newUploadsHandler: der Dateiserver mit den festen Sperren (Ordnerlisten, private Ordner), den Schutz-Kopfzeilen
// und – wenn gesetzt – der Prüfung guard.
func newUploadsHandler(dir string, guard uploadsGuard) http.Handler {
	files := http.StripPrefix("/uploads/", http.FileServer(http.Dir(dir)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if guard != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if guard != nil && uploadsPathTricky(r.URL.Path) {
			uploadsDeny(w)
			http.NotFound(w, r)
			return
		}
		if uploadsHidden(r.URL.Path) || uploadsInPrivate(dir, r.URL.Path) || uploadsIsDir(dir, r.URL.Path) {
			if guard != nil {
				uploadsDeny(w)
			}
			http.NotFound(w, r)
			return
		}
		var gr uploadsGrant
		if guard != nil {
			var ok bool
			if gr, ok = guard(w, r, uploadsRel(r.URL.Path)); !ok {
				return
			}
		}
		uploadsHeaders(w, r.URL.Path)
		if gr.cache != "" {
			w.Header().Set("Cache-Control", gr.cache)
		}
		if gr.filename != "" {
			disp := "attachment"
			if t, ok := uploadTypes[strings.ToLower(path.Ext(r.URL.Path))]; ok && t.inline {
				disp = "inline"
			}
			if v := mime.FormatMediaType(disp, map[string]string{"filename": gr.filename}); v != "" {
				w.Header().Set("Content-Disposition", v)
			}
		}
		files.ServeHTTP(w, r)
	})
}

// uploadsRel: der bereinigte Pfad unter uploads ("ticket/<id>/1.jpg"); "" für die Wurzel. Gebildet genau wie
// http.FileServer ihn bildet (path.Clean, kein Ersetzen von „\“) – sonst prüfte die Klassenregel eine andere Datei
// als die, die ausgeliefert wird. Pfade mit „\“ oder „..“ lässt uploadsPathTricky schon vorher abweisen.
func uploadsRel(urlPath string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(urlPath, "/uploads"), "/")
	return strings.TrimPrefix(path.Clean("/"+rest), "/")
}

// uploadsRelStored: wie uploadsRel für einen in der Datenbank gespeicherten Pfad (kann „\“ oder ein Präfix
// „uploads/“ enthalten).
func uploadsRelStored(stored string) string {
	return uploadsRel("/uploads/" + strings.TrimPrefix(strings.ReplaceAll(stored, `\`, "/"), "uploads/"))
}

// uploadsPathTricky: Pfade, die nie eine echte Datei meinen: „\“ (nach dem Dekodieren, auch aus %5C) und „..“.
func uploadsPathTricky(urlPath string) bool {
	if strings.Contains(urlPath, `\`) {
		return true
	}
	for _, seg := range strings.Split(urlPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// uploadsDirKey: der Ordnername so, wie Windows ihn öffnet (ohne Punkte und Leerzeichen am Ende, ohne „:“-Strom,
// ohne Rücksicht auf Groß-/Kleinschreibung) – für die Klassenregeln der Ordner.
func uploadsDirKey(seg string) string {
	if i := strings.IndexByte(seg, ':'); i >= 0 {
		seg = seg[:i]
	}
	return strings.ToLower(strings.TrimRight(seg, ". "))
}

// uploadType: fester Inhaltstyp je Endung und ob die Datei im Browser angezeigt werden darf (inline).
// Der Typ wird nie aus dem Inhalt geraten (Gespeichertes XSS über hochgeladene Dateien): Nur geprüfte Bilder
// und PDF werden angezeigt, alles andere – auch Textdateien, Verknüpfungen (.url, .webloc) und Unbekanntes –
// wird als Download ausgeliefert.
type uploadType struct {
	mime   string
	inline bool
}

var uploadTypes = map[string]uploadType{
	".jpg":  {"image/jpeg", true},
	".jpeg": {"image/jpeg", true},
	".png":  {"image/png", true},
	".gif":  {"image/gif", true},
	".webp": {"image/webp", true},
	".pdf":  {"application/pdf", true},
	".mp3":  {"audio/mpeg", true}, // Klänge (sounds.go)
	".ogg":  {"audio/ogg", true},
	".wav":  {"audio/wav", true},
	".txt":  {"text/plain; charset=utf-8", false},
	".csv":  {"text/plain; charset=utf-8", false},
	".doc":  {"application/msword", false},
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", false},
	".xls":  {"application/vnd.ms-excel", false},
	".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", false},
}

// uploadsHeaders setzt Typ und Schutz-Kopfzeilen einer Datei unter /uploads (vor dem Dateiserver, der den Typ
// sonst aus der Endung und dem Inhalt rät).
func uploadsHeaders(w http.ResponseWriter, urlPath string) {
	t, ok := uploadTypes[strings.ToLower(path.Ext(urlPath))]
	if !ok {
		t = uploadType{"application/octet-stream", false}
	}
	h := w.Header()
	h.Set("Content-Type", t.mime)
	h.Set("X-Content-Type-Options", "nosniff")
	if t.mime != "application/pdf" {
		// PDF bekommt keine eigene CSP: Die PDF-Betrachter der Browser zeigen bei „sandbox“ oder streng gesetzter
		// CSP nichts an. Der Typ ist fest (nosniff), ein HTML-Inhalt wird also nie als Seite geöffnet.
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox")
	}
	if !t.inline {
		h.Set("Content-Disposition", "attachment")
	}
}

// uploadsPrivateDirs: Ordner unter uploads, die /uploads nie herausgibt – die Firmware der
// ESPPDH-Geräte und die Dokumente und Nachweise der Einträge einer Anlage (refObligation,
// refObligationLog; sie liefert nur der geprüfte Weg an der Anlage) sowie die Unterlagen der Inventur
// (refStocktake, stocktake_docs.go: Preise und Namen).
var uploadsPrivateDirs = []string{"esppdh", refObligation, refObligationLog, refGaugeCalibration, refLabOrder, refStocktake, refCompanyLog}

// uploadsHidden: führt der Pfad (bereinigt, ohne Rücksicht auf Groß-/Kleinschreibung) in einen der
// Ordner uploadsPrivateDirs? Wie unter Windows zählen Punkte und Leerzeichen am Ende eines Namens nicht,
// und ab „:“ beginnt ein Datenstrom desselben Eintrags; ein Name nur aus Punkten steht für
// denselben Ordner.
func uploadsHidden(p string) bool {
	rest := strings.TrimPrefix(p, "/uploads")
	for _, part := range strings.Split(path.Clean("/"+strings.ReplaceAll(rest, `\`, "/")), "/") {
		if i := strings.IndexByte(part, ':'); i >= 0 {
			part = part[:i]
		}
		if part = strings.TrimRight(part, ". "); part != "" {
			for _, d := range uploadsPrivateDirs {
				if strings.EqualFold(part, d) {
					return true
				}
			}
			return false
		}
	}
	return false
}

// uploadsInPrivate: liegt das Ziel wirklich in einem der gesperrten Ordner (uploadsPrivateDirs) –
// auch über einen Verweis im Dateisystem? Verglichen werden die echten Pfade (filepath.EvalSymlinks)
// des Ziels und der Ordner. Lässt sich das Ziel nicht auflösen (gibt es nicht, keine Rechte), gilt es
// als gesperrt – der Dateiserver fände es dann ohnehin nicht.
func uploadsInPrivate(dir, p string) bool {
	root, err := filepath.Abs(dir)
	if err != nil {
		return true
	}
	// so, wie http.Dir den Pfad auf den Ordner abbildet
	rest := strings.TrimPrefix(strings.TrimPrefix(p, "/uploads"), "/")
	target, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(path.Clean("/"+rest))))
	if err != nil {
		return true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return true
	}
	for _, d := range uploadsPrivateDirs {
		priv := filepath.Join(realRoot, d)
		if real, err := filepath.EvalSymlinks(priv); err == nil {
			priv = real // der Ordner selbst als Verweis auf einen anderen Ordner
		}
		if uploadsWithin(target, priv) {
			return true
		}
	}
	return false
}

// uploadsIsDir: führt der Pfad auf einen Ordner (mit oder ohne „/“ am Ende)? Dann gibt es keine
// Dateiliste – wer einen Dateinamen kennt, bekommt die Datei, aber niemand kann den Inhalt eines
// Ordners auflisten. Verglichen wird wie bei http.Dir (bereinigter Pfad im Upload-Ordner).
func uploadsIsDir(dir, p string) bool {
	rest := strings.TrimPrefix(strings.TrimPrefix(p, "/uploads"), "/")
	fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(path.Clean("/"+rest))))
	return err == nil && fi.IsDir()
}

// uploadsWithin: ist p der Ordner dir oder liegt darin? Unter Windows ohne Rücksicht auf
// Groß-/Kleinschreibung.
func uploadsWithin(p, dir string) bool {
	if runtime.GOOS == "windows" {
		p, dir = strings.ToLower(p), strings.ToLower(dir)
	}
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}
