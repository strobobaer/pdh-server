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

// placeSessions setzt die Abschnitte auf die erste gedruckte Seitenart mit Unterschrift: Was unterschrieben wird, steht davor.
// Ohne Unterschrift stehen sie auf der ersten Seite. Eine Seite mit Bedingung zählt nicht – fiele sie weg, fehlten auch die Abschnitte.
func placeSessions(t *protocol.Template, width float64) {
	signed := func(body []protocol.Element) bool {
		return slices.ContainsFunc(body, func(e protocol.Element) bool { return e.Type == protocol.ElSignature })
	}
	if !signed(t.Body) {
		for i := range t.More {
			if p := &t.More[i]; p.When == "" && signed(p.Body) {
				p.Body = withSessions(p.Body, width-2*p.Margin)
				return
			}
		}
	}
	t.Body = withSessions(t.Body, width-2*t.Margin)
}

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
	t.Body = withoutBooked(t.Body)
	t.More = slices.Clone(t.More)
	for i := range t.More {
		t.More[i].Body = withoutBooked(t.More[i].Body)
	}
	return t
}

func withoutBooked(body []protocol.Element) []protocol.Element {
	body = slices.Clone(body)
	for i, e := range body {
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
		body[i].Columns = cols
	}
	return body
}

// PrintsSessions: druckt die Vorlage die Abschnitte?
func PrintsSessions(t protocol.Template) bool {
	has := func(body []protocol.Element) bool {
		return slices.ContainsFunc(body, func(e protocol.Element) bool { return e.Type == protocol.ElTable && e.Source == SessionsSource })
	}
	return has(t.Body) || slices.ContainsFunc(t.More, func(p protocol.PageSet) bool { return has(p.Body) })
}

// SampleSessions: Beispielzeilen für die Vorschau der Vorlage.
func SampleSessions() protocol.Table {
	return protocol.Table{Rows: []protocol.Row{
		{Cells: map[string]string{"who": "Tim Technik", "time": "01.02. 06:10 – 07:05\nunterbrochen", "station": "Presse 1", "note": "Filter fehlt, ist bestellt", SessionsBooked: "55min"}},
		{Cells: map[string]string{"who": "Eva Beispiel", "time": "01.02. 13:20 – 14:00\nfertig", "station": "Presse 2", SessionsBooked: "40min"}},
	}}
}
