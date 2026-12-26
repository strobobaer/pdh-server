package duedate

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Header der Rückfrage (web/static/ui/pdh-duedate.js): Antwort 409 trägt die Frage im Header HeaderAsk; die
// Wiederholung derselben Anfrage nennt in HeaderAnswer „keep“ (trotzdem setzen) oder „use=JJJJ-MM-TT“.
const (
	HeaderAsk    = "X-PDH-Free-Day"
	HeaderAnswer = "X-PDH-Free-Day-Answer"
)

// Answer: Antwort der Person auf die Rückfrage.
type Answer struct {
	Keep bool
	Use  string // JJJJ-MM-TT
}

// AnswerFrom liest die Antwort aus der Anfrage; confirm ist das ausdrückliche Feld confirm_due der Schnittstelle.
func AnswerFrom(r *http.Request, confirm bool) Answer {
	v := r.Header.Get(HeaderAnswer)
	if d, ok := strings.CutPrefix(v, "use="); ok {
		return Answer{Use: d, Keep: confirm}
	}
	return Answer{Keep: confirm || v == "keep"}
}

// Ask: Inhalt der Rückfrage.
type Ask struct {
	Message string `json:"message"`
	Day     string `json:"day"`
	Suggest string `json:"suggest"`
}

// WriteFreeDay beantwortet err mit 409 und der Rückfrage; false, wenn err keine ist.
func WriteFreeDay(w http.ResponseWriter, err error) bool {
	var fe *FreeDayError
	if !errors.As(err, &fe) {
		return false
	}
	ask := Ask{Message: fe.Error(), Day: fe.Day.Format(iso), Suggest: fe.Suggest.Format(iso)}
	b, _ := json.Marshal(ask)
	w.Header().Set(HeaderAsk, url.PathEscape(string(b)))
	w.Header().Set("X-PDH-Error", url.PathEscape(ask.Message))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": ask.Message, "success": false, "free_day": ask})
	return true
}
