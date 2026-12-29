package web

import (
	"errors"
	"net/http"

	"pdh/pkg/database"
)

// Abgelehntes Formular: Der Fehler nennt das Feld, damit die Seite dorthin springt (data-field an der Meldung,
// showField in web/static/ui/pdh-save.js). Der Text bleibt der des inneren Fehlers.
type fieldError struct {
	field string
	err   error
}

func (e *fieldError) Error() string     { return e.err.Error() }
func (e *fieldError) Unwrap() error     { return e.err }
func (e *fieldError) FormField() string { return e.field }

// inField: err gehört zum Formularfeld field (name="…"); ohne Fehler bleibt es bei keinem.
func inField(field string, err error) error {
	if err == nil {
		return nil
	}
	return &fieldError{field, err}
}

// errField: Name des beanstandeten Felds, leer = keins bekannt.
func errField(err error) string {
	var f interface{ FormField() string } // hier fieldError, aus den Modulen response.FieldError
	if errors.As(err, &f) {
		return f.FormField()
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

// refuseForm: Formular ohne eigene Seite ablehnen – Grund und Feld in den Kopfzeilen, Satz als Text, nie Datenbanktexte.
func (h *Handler) refuseForm(w http.ResponseWriter, r *http.Request, err error) {
	code := http.StatusBadRequest
	if errField(err) == "" {
		code, err = http.StatusInternalServerError, database.UserError(err)
	}
	lang := h.requestLang(r)
	setFieldHead(w, lang, err)
	http.Error(w, trErr(lang, err), code)
}
