package web

import (
	"errors"
	"net/http"
)

// Abgelehntes Formular: Der Fehler nennt das Feld, damit die Seite dorthin springt (data-field an der Meldung,
// showField in web/static/ui/pdh-save.js). Der Text bleibt der des inneren Fehlers.
type fieldError struct {
	field string
	err   error
}

func (e *fieldError) Error() string { return e.err.Error() }
func (e *fieldError) Unwrap() error { return e.err }

// inField: err gehört zum Formularfeld field (name="…").
func inField(field string, err error) error { return &fieldError{field, err} }

// errField: Name des beanstandeten Felds, leer = keins bekannt.
func errField(err error) string {
	var f *fieldError
	if errors.As(err, &f) {
		return f.field
	}
	return ""
}

// setFieldHead: Satz und Feld einer Ablehnung in die Kopfzeilen – für Formulare, die ohne Seitenwechsel senden.
func setFieldHead(w http.ResponseWriter, lang string, err error) {
	setErrHead(w, trErr(lang, err))
	if f := errField(err); f != "" {
		w.Header().Set("X-PDH-Field", f)
	}
}
