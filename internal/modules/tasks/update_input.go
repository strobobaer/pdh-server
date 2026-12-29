package tasks

import (
	"encoding/json"
	"io"
	"strings"

	"pdh/pkg/response"
)

// Teiländerungen (/api/v1/tasks/{id}/edit): Die Einstellungs-Zeilen, der Zeitplan und fremde Programme senden nur
// ihre Felder. Ein fehlendes Feld bleibt, wie es ist. Ein leer gesendetes Pflichtfeld ist eine Ablehnung – es
// darf nicht still verworfen und als gespeichert gemeldet werden.
func (in *UpdateTaskInput) decode(body io.Reader) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, in); err != nil {
		return err
	}
	return json.Unmarshal(raw, &in.sent)
}

// has: das Feld kam in der Anfrage vor (null zählt wie nicht gesendet). Wie encoding/json ohne Rücksicht auf Groß- und
// Kleinschreibung: „Title“ füllt dasselbe Feld wie „title“.
func (in *UpdateTaskInput) has(field string) bool {
	for name, v := range in.sent {
		if strings.EqualFold(name, field) && string(v) != "null" {
			return true
		}
	}
	return false
}

func (in *UpdateTaskInput) refusal() error {
	if in.has("title") {
		if err := response.Need("title", in.Title, "Bitte einen Titel angeben"); err != nil {
			return err
		}
	}
	for _, d := range []struct{ field, day string }{{"due_date", in.DueDate}, {"start_date", in.StartDate}} {
		if err := response.Day(d.field, d.day); err != nil {
			return err
		}
	}
	return nil
}
