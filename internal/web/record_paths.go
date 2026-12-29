package web

import "regexp"

// recordPathLine: eine Zeile, die nur aus einem PDH-Pfad mit Kennung besteht („/it/<id>“). Selbst angelegte Tickets
// tragen so einen Verweis in der Beschreibung; am Bildschirm wird er zum Link, auf Papier ist er eine sinnlose Zeichenkette.
var recordPathLine = regexp.MustCompile(`(?m)^[ \t]*/[a-z][a-z0-9_-]*(?:/[a-z0-9_-]+)*/[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}[^\s]*[ \t]*\r?(?:\n|$)`)

// dropRecordPaths entfernt diese Zeilen für den Ausdruck; ein Pfad mitten im Satz bleibt stehen.
func dropRecordPaths(s string) string { return recordPathLine.ReplaceAllString(s, "") }
