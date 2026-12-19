package protocol

import (
	"bytes"
	"testing"
	"time"
)

// Eingabeobjekte werden als leere Felder gezeichnet (Vorschau der Vorlage), ohne Absturz und ohne zweite Seite.
func TestRenderInputObjects(t *testing.T) {
	in := func(typ string, i Input, y float64) Element { return Element{Type: typ, X: 0, Y: y, W: 120, H: 14, Input: &i} }
	one := 1.0
	tpl := Template{Key: "x", Kind: "form.fill", Name: "Test", Margin: 15, Body: []Element{
		in(ElInText, Input{Key: "a", Label: "Text", Required: true}, 0),
		in(ElInNumber, Input{Key: "b", Label: "Zahl", Unit: "bar", Min: &one}, 16),
		in(ElInDate, Input{Key: "c", Label: "Datum"}, 32),
		in(ElInChoice, Input{Key: "d", Label: "Auswahl", Options: []string{"Ja", "Nein"}}, 48),
		in(ElInCheck, Input{Key: "e", Label: "Haken"}, 64),
		in(ElInPhoto, Input{Key: "f", Label: "Foto", MaxPhotos: 2}, 80),
		in(ElInSign, Input{Key: "g", Label: "Unterschrift"}, 100),
		in(ElInRef, Input{Key: "h", Label: "Anlage", Ref: "asset"}, 120),
		{Type: ElInText, X: 0, Y: 140, W: 50, H: 10}, // ohne Beschreibung: wird übersprungen
	}}
	data, err := RenderWith(tpl, Data{Fields: map[string]string{}}, Stamp{Draft: true}, RenderOptions{CreationDate: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF")) || pages(data) != 1 {
		t.Fatalf("PDF unbrauchbar: %d Seiten", pages(data))
	}
	if !IsInput(ElInSign) || IsInput(ElText) {
		t.Fatal("IsInput")
	}
}