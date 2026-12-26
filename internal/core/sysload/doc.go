// Package sysload misst die Auslastung des eigenen Rechners (Linux: /proc, /sys, statfs),
// ohne root und ohne Datenbank. Gebraucht vom PDH (Seite „Serverauslastung“) und vom
// Ausfallschutz (der passive Server schickt seine Messung im Lebenszeichen).
// Ein Wert, den es nicht gibt, fehlt (nil) – er heißt nie 0.
package sysload
