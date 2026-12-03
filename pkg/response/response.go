package response

import (
	"encoding/json"
	"net/http"

	"pdh/pkg/database"
)

type Response struct {
	Success bool        `json:"success"`
	Data    interface{} `json:"data,omitempty"`
	Error   string      `json:"error,omitempty"`
	Meta    *Meta       `json:"meta,omitempty"`
}

type Meta struct {
	Page    int `json:"page,omitempty"`
	PerPage int `json:"per_page,omitempty"`
	Total   int `json:"total,omitempty"`
}

func JSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(Response{
		Success: status < 400,
		Data:    data,
	})
}

func Error(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(Response{
		Success: false,
		Error:   msg,
	})
}

func WithMeta(w http.ResponseWriter, status int, data interface{}, meta *Meta) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(Response{
		Success: true,
		Data:    data,
		Meta:    meta,
	})
}

// Fail: wie Error mit dem Text von err. Lehnt ein Datenbank-Auslöser ab (database.Refusal, z. B.
// eine laufende Inventur am Lagerort), ist es ein Konflikt (409) statt status.
func Fail(w http.ResponseWriter, status int, err error) {
	if database.IsRefusal(err) {
		status, err = http.StatusConflict, database.Refused(err)
	}
	Error(w, status, err.Error())
}
