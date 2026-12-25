package extsync

import (
	"strings"
	"unicode/utf8"

	"pdh/internal/core/feedtext"
)

// Der Lösungsverlauf wird anders gekürzt als andere Felder: Das Neueste steht hinten
// (feedtext), also fallen vorn die ältesten Einträge weg (Anwender 25.12.2026).

const (
	// historyCutHint steht vorn, wenn ältere Einträge fehlen; historyCutShort, wenn
	// neben dem vollständigen neuesten Eintrag nur noch dafür Platz ist.
	historyCutHint  = "[Älteres gekürzt]" + feedtext.Sep
	historyCutShort = "… "
)

// truncateField kürzt den Wert s des PDH-Felds field auf die Fremdspalte c.
func truncateField(d Dialect, c Column, field, s string) string {
	if field == "resolution" {
		return truncateHistory(d, c, s)
	}
	return d.TruncateText(c, s)
}

// truncateHistory kürzt den Lösungsverlauf s auf die Fremdspalte c: so viele neueste
// Einträge, wie ganz passen, davor der Hinweis. Passt schon der neueste allein nicht,
// wird er am Ende gekürzt. Das Maß bestimmt allein die Datenbankart (TruncateText).
func truncateHistory(d Dialect, c Column, s string) string {
	plain := d.TruncateText(c, s)
	if plain == s {
		return s
	}
	entries := feedtext.Entries(s)
	if len(entries) < 2 {
		return plain // nichts Älteres
	}
	fits := func(x string) bool { return d.TruncateText(c, x) == x }
	for i := 1; i < len(entries); i++ {
		if x := historyCutHint + strings.Join(entries[i:], feedtext.Sep); fits(x) {
			return x
		}
	}
	newest := entries[len(entries)-1]
	if fits(newest) {
		if x := historyCutShort + newest; fits(x) {
			return x
		}
		return newest
	}
	// In sehr schmalen Spalten verdrängte der Hinweis die Lösung: dann ohne ihn.
	alone, cut := d.TruncateText(c, newest), d.TruncateText(c, historyCutHint+newest)
	if utf8.RuneCountInString(cut)-utf8.RuneCountInString(historyCutHint) >= utf8.RuneCountInString(alone)/2 {
		return cut
	}
	return alone
}
