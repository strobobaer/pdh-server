package web

import (
	"fmt"
	"html/template"

	"pdh"
)

// Seitenvorlagen kommen immer aus dem Programm selbst (pdh.Files), nie aus dem Quellordner daneben:
// Der ist während eines Updates schon weiter als das laufende Programm.
const templateDir = "web/templates/"

// parsePages liest Seitenvorlagen (Dateinamen ohne Ordner) zu t hinzu.
func parsePages(t *template.Template, names ...string) (*template.Template, error) {
	paths := make([]string, len(names))
	for i, n := range names {
		paths[i] = templateDir + n
	}
	out, err := t.ParseFS(pdh.Files(), paths...)
	if err != nil {
		return nil, fmt.Errorf("Vorlagen %s: %w", pdh.FilesSource(), err)
	}
	return out, nil
}

// LoadTemplates lädt beide Rahmen und alle gemeinsamen Bausteine – die Grundlage jeder Seite.
func LoadTemplates() (*template.Template, error) {
	t := template.New("base.gohtml").Funcs(TemplateFuncs())
	// frame.gohtml: neuer Rahmen (0.90.0 Teil 2), zweite Wurzelvorlage neben base.gohtml (ui_frame.go)
	return parsePages(t, "base.gohtml", "widgets/*.gohtml", "frame.gohtml")
}
