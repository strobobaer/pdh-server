package response

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// FieldError: eine Eingabe wird abgelehnt, Field nennt das Formularfeld (name="…"). Die Seite springt dorthin
// (X-PDH-Field, showField in web/static/ui/pdh-save.js), die Schnittstelle antwortet mit 400.
type FieldError struct{ Field, Text string }

func (e *FieldError) Error() string     { return e.Text }
func (e *FieldError) HTTPStatus() int   { return http.StatusBadRequest }
func (e *FieldError) FormField() string { return e.Field }

// Need: Pflichtangabe. Leer oder nur Leerzeichen ist eine Ablehnung, nie „unverändert“ oder ein leerer Eintrag.
func Need(field, value, text string) error {
	if strings.TrimSpace(value) == "" {
		return &FieldError{field, text}
	}
	return nil
}

// Day: Datum JJJJ-MM-TT oder leer; anderes ist eine Ablehnung, nie still „ohne Datum“.
func Day(field, value string) error {
	if _, err := time.Parse(time.DateOnly, value); value != "" && err != nil {
		return &FieldError{field, "Bitte ein gültiges Datum angeben"}
	}
	return nil
}

// Refused: err ablehnen, wenn es eine ist (mit Feld und Grund in den Kopfzeilen); false = weitermachen.
func Refused(w http.ResponseWriter, errs ...error) bool {
	for _, err := range errs {
		if err != nil {
			Fail(w, http.StatusBadRequest, err)
			return true
		}
	}
	return false
}

// setField: beanstandetes Feld in die Kopfzeile, Grund wie bei den Seiten verschlüsselt (setErrHead in internal/web).
func setField(w http.ResponseWriter, err error, text string) {
	var f interface{ FormField() string }
	if errors.As(err, &f) && f.FormField() != "" {
		w.Header().Set("X-PDH-Field", f.FormField())
		w.Header().Set("X-PDH-Error", url.PathEscape(text))
	}
}
