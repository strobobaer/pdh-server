package document

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

// formatPair: Firmenvorlage im Format from und die Abweichungen einer Ableitung (ein eigenes Objekt über die ganze Breite im
// Inhalt, im Kopf oder nirgends); dazu dieselbe Firmenvorlage im anderen Format.
func formatPair(from, to Format, where string) (base, next Definition, ov Overlay) {
	base = Reformat(clone(FromProtocolTemplate(protocol.Builtin(protocol.KindMaintenance))), from)
	def := clone(base)
	own := protocol.Element{Type: protocol.ElText, Text: "mein", W: from.W - 2*base.Masters[0].Margin, H: 5}
	switch where {
	case "body":
		def.Pages[0].Body = append(def.Pages[0].Body, own)
	case "header":
		def.Masters[0].Header = append(def.Masters[0].Header, own)
	}
	return base, Reformat(base, to), Diff(base, def, nil)
}

func findOwn(d Definition) *protocol.Element {
	for _, l := range [][]protocol.Element{d.Pages[0].Body, d.Masters[0].Header} {
		for i, e := range l {
			if e.Text == "mein" {
				return &l[i]
			}
		}
	}
	return nil
}

// Stellt die Firmenvorlage das Format um, sind eigene Objekte einer Ableitung ungeprüft – in beiden Richtungen, im Inhalt und im
// Kopf. Umgerechnet wird genau einmal.
func TestBaseFormatChangeNeedsReview(t *testing.T) {
	for _, c := range []struct {
		name     string
		from, to Format
	}{{"hoch nach quer", A4Portrait, FormatA4Landscape}, {"quer nach hoch", FormatA4Landscape, A4Portrait}} {
		for _, where := range []string{"body", "header"} {
			base, next, ov := formatPair(c.from, c.to, where)
			raw, _ := json.Marshal(ov) // wie gespeichert
			ov, err := DecodeOverlay(raw)
			if err != nil {
				t.Fatal(err)
			}
			if p := Compatible(KindProtocolMaintenance, base, ov, nil); len(p) > 0 {
				t.Fatalf("%s %s: vor dem Umstellen: %v", c.name, where, p)
			}
			p := Compatible(KindProtocolMaintenance, next, ov, nil)
			if len(p) == 0 || p[0].Path != "format" {
				t.Fatalf("%s %s: nicht zum Prüfen markiert: %v", c.name, where, p)
			}
			eff := Resolve(next, ov, nil)
			want := c.to.W - 2*base.Masters[0].Margin
			if e := findOwn(eff); e == nil || math.Abs(e.W-want) > 0.02 || OutsidePage(eff) {
				t.Fatalf("%s %s: eigenes Objekt %+v, erwartet Breite %v", c.name, where, e, want)
			}
			// So speichert der Entwurf: geprüft auf dem neuen Format, kein zweites Umrechnen.
			ov2 := Diff(next, eff, nil)
			if p := Compatible(KindProtocolMaintenance, next, ov2, nil); len(p) > 0 {
				t.Errorf("%s %s: nach dem Speichern: %v", c.name, where, p)
			}
			if !sameJSON(Resolve(next, ov2, nil), eff) {
				t.Errorf("%s %s: zweimal umgerechnet", c.name, where)
			}
		}
	}
}

// Ohne eigene Objekte gibt es nichts zu prüfen: Die Ableitung folgt der Firmenvorlage.
func TestBaseFormatChangeWithoutObjects(t *testing.T) {
	base, next, _ := formatPair(A4Portrait, FormatA4Landscape, "")
	def := clone(base)
	def.Header.Style = HeaderCompact
	ov := Diff(base, def, nil)
	if p := Compatible(KindProtocolMaintenance, next, ov, nil); len(p) > 0 {
		t.Errorf("unnötig markiert: %v", p)
	}
}

// Ein eigenes Format der Ableitung bleibt gültig; wird es gesperrt, passen ihre Objekte nicht mehr.
func TestOwnFormatThenLocked(t *testing.T) {
	base, _, _ := formatPair(FormatA4Landscape, A4Portrait, "")
	def := Reformat(base, A4Portrait)
	def.Pages[0].Body = append(def.Pages[0].Body, protocol.Element{Type: protocol.ElText, Text: "mein", W: 180, H: 5})
	ov := Diff(base, def, nil)
	if p := Compatible(KindProtocolMaintenance, base, ov, nil); len(p) > 0 {
		t.Fatalf("eigenes Format: %v", p)
	}
	if !sameJSON(Resolve(base, ov, nil).Pages, normPages(def.Pages)) {
		t.Error("eigenes Format: Objekte verändert")
	}
	base.Locked = []string{LockFormat}
	if p := Compatible(KindProtocolMaintenance, base, ov, nil); len(p) == 0 || p[0].Path != "format" {
		t.Errorf("gesperrtes Format: %v", p)
	}
}

// Auf A4 hoch bleibt die gespeicherte Form wie bisher; so gilt sie auch für Altbestand ohne Angabe (und ältere Programmstände).
func TestOverlayPortraitUnchanged(t *testing.T) {
	_, _, ov := formatPair(A4Portrait, FormatA4Landscape, "body")
	if raw, _ := json.Marshal(ov); strings.Contains(string(raw), "base_format") {
		t.Errorf("hoch: %s", raw)
	}
	_, _, ov = formatPair(FormatA4Landscape, A4Portrait, "body")
	if ov.BaseFormat == nil || *ov.BaseFormat != FormatA4Landscape {
		t.Errorf("quer: %+v", ov.BaseFormat)
	}
}
