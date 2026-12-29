package pdh

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Alles, was genau zum Programmstand passen muss, steckt im Programm: Seitenvorlagen, Übersetzungen und
// Migrationen. Der Quellordner daneben kann schon weiter sein – beim Update wird er umgestellt, bevor das neue
// Programm gebaut und getauscht ist. Das laufende Programm (und jeder Neustart in dieser Zeit) liest deshalb nie
// aus dem Quellordner, sondern nur über Files bzw. Migrations (Wächter: TestNoRuntimeReadsFromSourceTree).
//
//go:embed web/templates web/i18n migrations/*.up.sql
var programFiles embed.FS

// DevFilesEnv: Entwicklungsschalter. Zeigt er auf den Quellordner (z. B. „.“), liest das Programm Vorlagen,
// Übersetzungen und Migrationen von dort – Änderungen an Seiten wirken ohne neuen Bau. Nie im Betrieb setzen.
const DevFilesEnv = "PDH_DEV_FILES"

// production: Betriebsart „production“. Dort gilt der Entwicklungsschalter nie.
func production() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("PDH_SERVER_ENV")), "production")
}

// DevFilesDir liefert den Ordner des Entwicklungsschalters ("" = aus, der Normalfall; im Betrieb immer).
func DevFilesDir() string {
	if production() {
		return ""
	}
	return strings.TrimSpace(os.Getenv(DevFilesEnv))
}

// DevFilesIgnored liefert den Ordner, wenn der Schalter im Betrieb gesetzt ist und deshalb nicht wirkt.
func DevFilesIgnored() string {
	if !production() {
		return ""
	}
	return strings.TrimSpace(os.Getenv(DevFilesEnv))
}

// FilesSource nennt für Meldungen, woher Files liest.
func FilesSource() string {
	if dir := DevFilesDir(); dir != "" {
		return "Ordner " + dir + " (" + DevFilesEnv + ")"
	}
	return "im Programm"
}

// Files liefert die Dateien des Programms unter ihren Pfaden im Quellordner (z. B. "web/templates/login.gohtml").
func Files() fs.FS {
	if dir := DevFilesDir(); dir != "" {
		return os.DirFS(filepath.Clean(dir))
	}
	return programFiles
}

// Migrations liefert die Migrationen, die dieses Programm kennt.
func Migrations() fs.FS {
	sub, err := fs.Sub(Files(), "migrations")
	if err != nil { // nur bei einem ungültigen festen Pfad möglich
		panic(err)
	}
	return sub
}
