package document

// Abschnitte im Wartungsprotokoll: wer wann an welcher Station gearbeitet hat. Ein Schalter der Vorlage (Definition.Sessions), ab Werk
// aus. Die Tabelle steht nicht in der Zeichenfläche; sie wird beim Bilden der Druckvorlage eingefügt.

import (
	"slices"

	"pdh/internal/modules/protocol"
)

// SessionsSource: Name der Tabelle in den Protokolldaten; SessionsBooked: ihre Spalte mit der gebuchten Zeit. Die Zeit hängt von der
// ansehenden Person ab und steht deshalb nie in den gespeicherten Daten.
const (
	SessionsSource = "sessions"
	SessionsBooked = "booked"
)

// sessionsRoom: Platz für Überschrift und Tabelle; was im Entwurf darunter liegt, rückt so weit nach unten.
const sessionsRoom = 20.0

// SessionsChoice: gibt es den Schalter bei dieser Art?
func SessionsChoice(k Kind) bool { return k == KindProtocolMaintenance }

// withSessions fügt Überschrift und Tabelle vor der ersten Unterschrift ein, ohne Unterschrift am Ende. body bleibt unverändert.
func withSessions(body []protocol.Element, width float64) []protocol.Element {
	y, signed := 0.0, false
	for _, e := range body {
		if e.Type == protocol.ElSignature && (!signed || e.Y < y) {
			y, signed = e.Y, true
		}
	}
	out := slices.Clone(body)
	if signed {
		for i := range out {
			if out[i].Y >= y {
				out[i].Y += sessionsRoom
			}
		}
	} else {
		for _, e := range body {
			y = max(y, e.Y+e.H+4)
		}
	}
	cols := []protocol.Column{{Key: "who", Title: "Person", W: 34}, {Key: "time", Title: "Von – bis", W: 44}, {Key: "station", Title: "Station", W: 38},
		{Key: "note", Title: "Notiz", W: 42}, {Key: SessionsBooked, Title: "Gebucht", W: 22, Align: "R"}}
	for i := range cols {
		cols[i].W *= width / 180
	}
	return append(out,
		protocol.Element{Type: protocol.ElText, Text: "Abschnitte", X: 0, Y: y, W: width, H: 7, When: SessionsSource,
			Style: protocol.Style{Size: 11, Bold: true, Gray: 20, Underline: true, KeepWithNext: true}},
		protocol.Element{Type: protocol.ElTable, Source: SessionsSource, X: 0, Y: y + 9, W: width, H: 6, When: SessionsSource,
			Style: protocol.Style{Size: 8.5, Grid: true}, Columns: cols})
}

// WithoutBooked: dieselbe Vorlage ohne die Spalte der gebuchten Zeit; die Notiz bekommt ihren Platz.
func WithoutBooked(t protocol.Template) protocol.Template {
	t.Body = slices.Clone(t.Body)
	for i, e := range t.Body {
		if e.Type != protocol.ElTable || e.Source != SessionsSource {
			continue
		}
		var cols []protocol.Column
		free := 0.0
		for _, c := range e.Columns {
			if c.Key == SessionsBooked {
				free += c.W
				continue
			}
			cols = append(cols, c)
		}
		for j := range cols {
			if cols[j].Key == "note" {
				cols[j].W += free
			}
		}
		t.Body[i].Columns = cols
	}
	return t
}

// PrintsSessions: druckt die Vorlage die Abschnitte?
func PrintsSessions(t protocol.Template) bool {
	return slices.ContainsFunc(t.Body, func(e protocol.Element) bool { return e.Type == protocol.ElTable && e.Source == SessionsSource })
}

// SampleSessions: Beispielzeilen für die Vorschau der Vorlage.
func SampleSessions() protocol.Table {
	return protocol.Table{Rows: []protocol.Row{
		{Cells: map[string]string{"who": "Tim Technik", "time": "01.02. 06:10 – 07:05\nunterbrochen", "station": "Presse 1", "note": "Filter fehlt, ist bestellt", SessionsBooked: "55min"}},
		{Cells: map[string]string{"who": "Eva Beispiel", "time": "01.02. 13:20 – 14:00\nfertig", "station": "Presse 2", SessionsBooked: "40min"}},
	}}
}
