package web

import "path/filepath"

// Pfade im Quellordner für Tests, die Vorlagen und Übersetzungen als Text prüfen. Das Programm selbst
// liest beides nur aus sich heraus (program_files.go); hier zu setzen ändert an den Seiten nichts.
var (
	i18nDir              = filepath.Join("web", "i18n")
	terminalTemplatePath = "web/templates/terminal.gohtml"
)
