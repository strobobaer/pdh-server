package web

import "regexp"

// recordPathLine: die Verweiszeilen, die das PDH selbst in die Beschreibung von Tickets schreibt – eine ganze Zeile, sonst nichts:
//   - /it/<Kennung>            Ausfall eines Netzgeräts (itNetAlarmText)
//   - /energy/meters?q=<Name>  Schwellwert einer Messstelle (alarmTicketText)
//
// Am Bildschirm werden sie zum Link, auf Papier sind sie sinnlos. Schreibt das PDH eine weitere Art, gehört sie hierher; andere
// Zeilen mit Schrägstrich sind Text des Anwenders und bleiben stehen.
var recordPathLine = regexp.MustCompile(`(?m)^(?:/it/[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}|/energy/meters\?q=[A-Za-z0-9%+._~-]+)\r?(?:\n|\z)`)

// dropRecordPaths entfernt diese Zeilen für den Ausdruck; ein Pfad mitten im Satz bleibt stehen.
func dropRecordPaths(s string) string { return recordPathLine.ReplaceAllString(s, "") }
