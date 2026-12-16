package web

import (
	"bytes"
	"compress/zlib"
	"io"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// Ein Zählverlauf, der höher als eine Seite ist, läuft auf den Folgeseiten weiter – nichts steht
// unter dem Seitenrand.
func TestStocktakeProtocolSplitsLongHistory(t *testing.T) {
	d := stSample("booked")
	at := d.CreatedAt
	for i := range 600 {
		d.Rows[0].Entries = append(d.Rows[0].Entries, stDocEntry{Qty: float64(i), By: "Ștefan Țurcanu", At: at.Add(time.Duration(i) * time.Minute)})
	}
	data, err := renderStocktakeProtocol(d)
	if err != nil {
		t.Fatal(err)
	}
	// Textpositionen („BT x y Td“, Ursprung unten links)
	pos := regexp.MustCompile(`BT [-0-9.]+ ([-0-9.]+) Td`)
	lowest, found := 1e9, 0
	for rest := data; ; {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			break
		}
		rest = bytes.TrimLeft(rest[i+len("stream"):], "\r\n")
		body := rest
		if j := bytes.Index(body, []byte("endstream")); j >= 0 {
			body, rest = body[:j], body[j+len("endstream"):]
		}
		z, err := zlib.NewReader(bytes.NewReader(body))
		if err != nil {
			continue
		}
		plain, _ := io.ReadAll(z)
		for _, m := range pos.FindAllSubmatch(plain, -1) {
			y, err := strconv.ParseFloat(string(m[1]), 64)
			if err != nil {
				t.Fatal(err)
			}
			lowest, found = min(lowest, y), found+1
		}
	}
	if found == 0 {
		t.Fatal("keine Textpositionen gefunden")
	}
	if lowest < 10 {
		t.Errorf("Text bei y = %.1f pt – unter dem Seitenrand", lowest)
	}
}
