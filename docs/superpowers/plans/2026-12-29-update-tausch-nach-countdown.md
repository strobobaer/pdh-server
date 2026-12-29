# Update am Einzelserver: Tausch erst nach Countdown und Rückfallkopie (Plan, 29.12.2026)

**Fehler:** `install_update.sh --no-restart` tauscht `bin/pdh` schon beim Bauen. Startet das PDH danach neu (Absturz,
Neustart des Rechners, Rollenwechsel), läuft die neue Version vor dem Countdown und migriert vor der Rückfallkopie.

**Regel danach:** Bis zum Einsetzen ist `bin/pdh` das bisherige Programm. Eingesetzt wird unmittelbar vor
`systemctl restart pdh`, ein Neustart ergibt also immer entweder ganz die alte oder die neue Version.

## Skript

- Bauen legt alles unter den vorhandenen Namen `*.neu` ab und schreibt zuletzt `stage/.bereit` (Commit, Prüfsummen des
  bisherigen und des neuen Programms, Prüfsumme des Bildschirmschoners). Ohne vollständigen Bau kein `.bereit`.
- `--finish` prüft die Prüfsumme von `pdh.neu`, setzt nach der letzten Freigabe von pdh-ha ein und startet neu.
  `.bereit` fällt erst am Ende: Liegt es noch da, ist der Abschluss nicht durch und darf wiederholt werden.
- `stage/.eingesetzt` (Commit, Prüfsumme) sagt, welcher Stand `bin/pdh` ist. `--rollback <bisheriger> --no-restart`
  verwirft damit nur die bereitgelegten Dateien, ohne Bau.
- Einzelserver: das bisherige Programm bleibt als `bin/pdh.rueckweg`; `--program-back <sha>` setzt es wieder ein.
- Sperre gegen zwei gleichzeitige Läufe (`flock`), auch bei einem Lauf von Hand.

## Agent (`job.go`)

| Unterbrochen | danach |
|---|---|
| Bau, Countdown, Rückfallkopie | altes Programm startet; der Auftrag macht weiter, die Kopie wird neu angelegt |
| nach der Kopie, vor dem Einsetzen | wie oben (früher: 10 min warten, dann zurücksetzen) |
| nach dem Einsetzen | neues Programm; `--finish` wird zu Ende geführt, dann geprüft |
| `--finish` lehnt ab, nichts eingesetzt | altes Programm startet, Datenbank unberührt, nicht „fehlerhaft“ |
| Zurücksetzen | altes Programm zuerst zurück, dann die Datenbank, dann der volle alte Stand; nach einem Neustart beginnt der Schritt neu |

## Übergang

- **Erstes Update auf diese Version:** Bauen mit dem alten Skript (tauscht noch sofort), Abschluss mit dem neuen. Das
  neue Skript erkennt das an `.built-commit` ohne `.bereit` und schließt wie bisher ab. Der Schutz wirkt ab dem Update danach.
- Alter Agent mit neuem Skript (Agent ließ sich nicht ersetzen): läuft, nur ohne die neuen Fortsetzungen.
- Nach dem Zurückdrehen auf einen älteren Stand räumt das alte Skript die `*.neu` selbst weg; ein altes `.bereit` zählt
  nicht, sobald `.built-commit` zum Ziel passt.

## Schritte

1. Skripttests (rot), Skript. 2. Agententests (rot), Agent. 3. Durchlauf im systemd-Container mit Attrappen.
4. Änderungsprotokoll, Version, AGENTS Punkt 30.
