package web

// Gerade Gelöstes (Anwender 15.12.2026): Eine gelöste Störung bzw. ein gelöstes Ticket bleibt 24 Stunden
// stehen – in den Vorgangslisten (work_board.go, seit 0.82.179), am Leitstand und am Terminal. Dort ist es
// als erledigt markiert, zählt nicht mit, hat keine Abschluss- oder Übernahme-Aktion und löst keine Alarme
// oder Ampelfarben aus. Sicht und Abteilung sind dieselben wie bei den offenen Vorgängen der Art.

// solvedRecentCond: Bedingung „in den letzten 24 Stunden gelöst“ für faults und tickets; alias ist der
// Tabellenname in der Abfrage samt Punkt ("" = ohne). Archiviertes schließt der Aufrufer selbst aus.
func solvedRecentCond(alias string) string {
	return "(" + alias + "status::text IN ('resolved','closed') AND " + alias + "resolved_at >= now() - interval '24 hours')"
}
