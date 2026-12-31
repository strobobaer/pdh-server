package inet

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Change: Zustandsdatei des Skripts pdh-internet (/var/lib/pdh-internet/state). Phase: applying, wait, confirmed, restored,
// restore_failed, off oder leer. Note ist ein abgelehnter Auftrag nach der letzten Änderung (eigene Datei: Eine Ablehnung
// ändert den Zustand nicht).
type Change struct {
	ID          string    `json:"id"`
	Phase       string    `json:"phase"`
	By          string    `json:"by"`
	Msg         string    `json:"msg,omitempty"`
	Warn        string    `json:"warn,omitempty"`
	Note        string    `json:"note,omitempty"`
	NoteAt      time.Time `json:"note_at,omitzero"`
	Docker      bool      `json:"docker"`
	ConfirmedBy string    `json:"confirmed_by,omitempty"`
	Started     time.Time `json:"started,omitzero"`
	Deadline    time.Time `json:"deadline,omitzero"`
	Changed     time.Time `json:"changed,omitzero"`
	UndoAt      time.Time `json:"undo_at,omitzero"` // Beginn der Rücknahme
}

// MsgTimeout: So meldet das Skript eine Rücknahme, weil niemand bestätigt hat.
const MsgTimeout = "Die Änderung wurde nicht rechtzeitig bestätigt."

// ParseChange liest Zustand und Hinweis; nil = weder das eine noch das andere.
func ParseChange(b, note []byte) *Change {
	var s Change
	var ncWarn string
	ncOpen := false
	unix := func(v string) time.Time {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return time.Unix(n, 0).UTC()
		}
		return time.Time{}
	}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\r"), "=")
		switch k {
		case "id":
			s.ID = v
		case "phase":
			s.Phase = v
		case "by":
			s.By = v
		case "msg":
			s.Msg = v
		case "warn":
			s.Warn = strings.TrimSpace(v)
		case "nc_warn":
			ncWarn = strings.TrimSpace(v)
		case "nc_open":
			ncOpen = v == "1"
		case "docker":
			s.Docker = v == "1"
		case "confirmed_by":
			s.ConfirmedBy = v
		case "started":
			s.Started = unix(v)
		case "deadline":
			s.Deadline = unix(v)
		case "changed":
			s.Changed = unix(v)
		case "undo_at":
			s.UndoAt = unix(v)
		}
	}
	if ncWarn != "" {
		if ncOpen {
			ncWarn += " Der Server versucht es noch etwa einen Tag lang weiter."
		}
		s.Warn = strings.TrimSpace(s.Warn + " " + ncWarn)
	}
	for _, line := range strings.Split(string(note), "\n") {
		switch k, v, _ := strings.Cut(strings.TrimRight(line, "\r"), "="); k {
		case "at":
			s.NoteAt = unix(v)
		case "msg":
			s.Note = v
		}
	}
	if s.NoteAt.Before(s.Changed) { // seither hat sich etwas getan
		s.Note, s.NoteAt = "", time.Time{}
	}
	if s.Phase == "" && s.Note == "" {
		return nil
	}
	return &s
}

// Open: angewendet, aber noch nicht abgeschlossen.
func (s *Change) Open() bool {
	return s != nil && (s.Phase == "applying" || s.Phase == "wait" || s.Phase == "restore_failed")
}

// Holds: Solange startet an diesem Server kein anderer Auftrag (Update, Sicherung …): Die Rücknahme startet Dienste neu. Holt der
// Wecker sie nach, gilt das höchstens 24 Stunden (dann sagt es auch die Meldung des Skripts), ohne Wecker eine halbe Stunde.
func (s *Change) Holds(root string, now time.Time) bool {
	if !s.Open() {
		return false
	}
	since := s.Started
	if !s.UndoAt.IsZero() {
		since = s.UndoAt
	}
	limit := 30 * time.Minute
	if _, err := os.Stat(rooted(root, "/etc/systemd/system/pdh-internet-wecker.timer")); err == nil {
		limit = 24 * time.Hour
	}
	return now.Sub(since) < limit
}

// Is: Der Zustand gehört zu diesem Auftrag.
func (s *Change) Is(id string) bool { return s != nil && id != "" && s.ID == id }
