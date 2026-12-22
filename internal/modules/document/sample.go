package document

import "pdh/internal/modules/protocol"

// DesignSample: Beispieldokument der Prüfseite des Designers (Paket 0) – eine Folie 16:9 mit gestaltetem Text (Absatzarten,
// Farben, Hervorhebung), einem Kasten mit Rand und Ecken, einer Linie und einem Datumsfeld. Es kommt nur aus dem
// Programm und besteht die Prüfung der Art Folie.
func DesignSample() Definition {
	return Definition{
		Schema: 1, Format: SlideFormat169, Outputs: []string{"screen"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Bg: "#101418", Fg: "#e8ecf0", Font: "system"}},
		Pages: []Page{{Master: standardMaster, Body: []protocol.Element{
			{Type: protocol.ElBox, ID: "kasten", Name: "Kasten", X: 6, Y: 8, W: 308, H: 164, Z: 0,
				Style: protocol.Style{Bg: "#1b222a", BorderW: 1, BorderColor: "#3b4856", Radius: 4}},
			{Type: protocol.ElText, ID: "titel", Name: "Titel", X: 14, Y: 16, W: 292, H: 24, Z: 2,
				Runs:  []protocol.Run{{Text: "Prüfseite des Designers", Para: "h1", Bold: true}},
				Style: protocol.Style{Size: 28, Fg: "#ffffff", Font: "system", VAlign: "middle"}},
			{Type: protocol.ElLine, ID: "linie", Name: "Linie", X: 14, Y: 46, W: 292, H: 0, Z: 1,
				Style: protocol.Style{BorderColor: "#4aa3ff", BorderW: 1}},
			{Type: protocol.ElText, ID: "text", Name: "Text", X: 14, Y: 54, W: 180, H: 90, Z: 2,
				Runs: []protocol.Run{
					{Text: "Der Kern zeichnet ", Para: "p"},
					{Text: "fett", Bold: true},
					{Text: ", "},
					{Text: "kursiv", Italic: true},
					{Text: ", "},
					{Text: "farbig", Fg: "#ffb454"},
					{Text: " und "},
					{Text: "hervorgehoben", Hl: "#35506b"},
					{Text: ".\n"},
					{Text: "Aufzählung eins", Para: "li"},
					{Text: "Aufzählung zwei", Para: "li"},
				},
				Style: protocol.Style{Size: 14, Fg: "#e8ecf0", LineH: 1.3}},
			{Type: protocol.ElDate, ID: "datum", Name: "Datum", X: 220, Y: 150, W: 86, H: 14, Z: 3,
				Style: protocol.Style{Size: 12, Align: "R", Fg: "#9aa7b5"}},
		}}},
	}
}
