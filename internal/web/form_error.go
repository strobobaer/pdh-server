package web

import (
	"errors"
	"net/http"
	"slices"

	"pdh/internal/core/assignees"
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

// atToolItem: Der Kern nennt das Feld einer Ablehnung ohne Werkzeug; in Sammelmasken heißt es <Feld>_<Werkzeug-ID>.
func atToolItem(id string, err error, fields ...string) error {
	if f := errField(err); slices.Contains(fields, f) {
		return inField(f+"_"+id, err)
	}
	return err
}

// setFieldHead: Satz und Feld einer Ablehnung in die Kopfzeilen – für Formulare, die ohne Seitenwechsel senden.
func setFieldHead(w http.ResponseWriter, lang string, err error) {
	setErrHead(w, trErr(lang, err))
	if f := errField(err); f != "" {
		w.Header().Set("X-PDH-Field", f)
	}
}

// refuseForm: Formular ohne eigene Seite ablehnen – Grund und Feld in den Kopfzeilen, Satz als Text, nie Datenbanktexte.
// Der Status wie bei response.Fail: Ablehnungen sind nie ein Serverfehler.
func (h *Handler) refuseForm(w http.ResponseWriter, r *http.Request, err error) {
	code := http.StatusInternalServerError
	var own interface{ HTTPStatus() int }
	switch {
	case errors.As(err, &own):
		code = own.HTTPStatus()
	case database.IsRefusal(err):
		code = http.StatusConflict
	case errField(err) != "", errors.Is(err, assignees.ErrTooMany), errors.Is(err, assignees.ErrUnknownUser):
		code = http.StatusBadRequest
	}
	if errField(err) == "" {
		err = database.UserError(err)
	}
	lang := h.requestLang(r)
	setFieldHead(w, lang, err)
	http.Error(w, trErr(lang, err), code)
}
